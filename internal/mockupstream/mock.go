// Package mockupstream is an OpenAI-compatible fake provider for tests and
// benchmarks.
//
// The behaviour is selected by a path prefix in front of the usual API path,
// so a provider's base_url picks the mode:
//
//	http://host/v1                      -> ok
//	http://host/429/v1                  -> always 429
//	http://host/500/v1, /502/v1, /503/v1, /400/v1, /401/v1, /403/v1
//	http://host/slow/v1                 -> wait SlowDelay, then ok
//	http://host/no-usage/v1             -> ok, but never report usage
//	http://host/stall/v1                -> stream the first chunk, then go silent
//	http://host/strict/v1               -> 400 if the request has stream_options
//	http://host/huge/v1                 -> ok with a reply of more than 32 MiB
//	http://host/cutbody/v1              -> 200 headers, then the body breaks off
//
// 429 responses carry Retry-After: 7 and X-Ratelimit-Remaining-Requests: 0.
//
// Streaming is chosen by the request's "stream" field.
package mockupstream

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"
)

// Recorded is a request the mock received.
type Recorded struct {
	Path   string
	Header http.Header
	Body   []byte
}

// Server is the mock provider. Zero value is usable.
type Server struct {
	// ChunkInterval is the pause between streamed chunks.
	ChunkInterval time.Duration
	// SlowDelay is how long "slow" mode waits before responding (default 2s).
	SlowDelay time.Duration
	// ChunkSize, when > 0, streams the reply in pieces of this many bytes
	// instead of word by word (useful to split tokens across chunks).
	ChunkSize int

	mu    sync.Mutex
	calls int
	reqs  []Recorded
}

// Calls returns the number of chat completion requests received.
func (s *Server) Calls() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.calls
}

// Last returns the most recent request received.
func (s *Server) Last() (Recorded, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.reqs) == 0 {
		return Recorded{}, false
	}
	return s.reqs[len(s.reqs)-1], true
}

type request struct {
	Model    string `json:"model"`
	Stream   bool   `json:"stream"`
	Messages []struct {
		Role    string          `json:"role"`
		Content json.RawMessage `json:"content"`
	} `json:"messages"`
	StreamOptions *struct {
		IncludeUsage bool `json:"include_usage"`
	} `json:"stream_options"`
}

type usage struct {
	PromptTokens     int `json:"prompt_tokens"`
	CompletionTokens int `json:"completion_tokens"`
	TotalTokens      int `json:"total_tokens"`
}

// ServeHTTP implements http.Handler.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !strings.HasSuffix(r.URL.Path, "/chat/completions") {
		http.NotFound(w, r)
		return
	}
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	mode := strings.TrimSuffix(r.URL.Path, "/chat/completions")
	mode = strings.Trim(strings.TrimSuffix(mode, "/v1"), "/")
	if mode == "" {
		mode = "ok"
	}

	body, _ := io.ReadAll(r.Body)
	s.mu.Lock()
	s.calls++
	s.reqs = append(s.reqs, Recorded{Path: r.URL.Path, Header: r.Header.Clone(), Body: body})
	if len(s.reqs) > 100 {
		s.reqs = s.reqs[len(s.reqs)-100:]
	}
	s.mu.Unlock()

	switch mode {
	case "400", "401", "403", "429", "500", "502", "503":
		code := map[string]int{"400": 400, "401": 401, "403": 403, "429": 429, "500": 500, "502": 502, "503": 503}[mode]
		w.Header().Set("X-Request-Id", "mock-err-"+mode)
		if code == http.StatusTooManyRequests {
			w.Header().Set("Retry-After", "7")
			w.Header().Set("X-Ratelimit-Remaining-Requests", "0")
		}
		writeJSON(w, code, map[string]any{"error": map[string]any{
			"message": fmt.Sprintf("mock %d", code), "type": "mock_error", "code": mode,
		}})
		return
	case "slow":
		delay := s.SlowDelay
		if delay == 0 {
			delay = 2 * time.Second
		}
		select {
		case <-time.After(delay):
		case <-r.Context().Done():
			return
		}
	case "strict":
		if strings.Contains(string(body), `"stream_options"`) {
			writeJSON(w, 400, map[string]any{"error": map[string]any{
				"message": "Unrecognized request argument supplied: stream_options", "type": "invalid_request_error",
			}})
			return
		}
	case "cutbody":
		// Declare more body than is sent; the server then drops the
		// connection and the client sees an unexpected EOF.
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Request-Id", "mock-cut")
		w.Header().Set("Content-Length", "1000")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, `{"id":"chatcmpl-cut",`)
		return
	case "ok", "no-usage", "stall", "huge":
	default:
		http.Error(w, "unknown mock mode "+mode, http.StatusNotFound)
		return
	}

	var req request
	if err := json.Unmarshal(body, &req); err != nil {
		writeJSON(w, 400, map[string]any{"error": map[string]any{"message": "bad json", "type": "invalid_request_error"}})
		return
	}

	prompt, last := 0, ""
	for _, m := range req.Messages {
		var text string
		if json.Unmarshal(m.Content, &text) == nil {
			prompt += len(text)
			if m.Role == "user" {
				last = text
			}
		}
	}
	if len(last) > 40 {
		last = last[:40]
	}
	reply := "mock reply to: " + last
	if mode == "huge" {
		reply = strings.Repeat("a", 33<<20)
	}
	u := usage{PromptTokens: (prompt + 3) / 4, CompletionTokens: (len(reply) + 3) / 4}
	u.TotalTokens = u.PromptTokens + u.CompletionTokens
	reportUsage := mode != "no-usage"

	w.Header().Set("X-Request-Id", "mock-req-1")
	if !req.Stream {
		resp := map[string]any{
			"id":      "chatcmpl-mock",
			"object":  "chat.completion",
			"created": time.Now().Unix(),
			"model":   req.Model,
			"choices": []any{map[string]any{
				"index":         0,
				"message":       map[string]any{"role": "assistant", "content": reply},
				"finish_reason": "stop",
			}},
		}
		if reportUsage {
			resp["usage"] = u
		}
		writeJSON(w, 200, resp)
		return
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.WriteHeader(200)
	flusher, _ := w.(http.Flusher)
	send := func(v any) bool {
		b, _ := json.Marshal(v)
		if _, err := fmt.Fprintf(w, "data: %s\n\n", b); err != nil {
			return false
		}
		if flusher != nil {
			flusher.Flush()
		}
		return true
	}
	chunk := func(delta map[string]any, finish any) map[string]any {
		return map[string]any{
			"id": "chatcmpl-mock", "object": "chat.completion.chunk", "model": req.Model,
			"choices": []any{map[string]any{"index": 0, "delta": delta, "finish_reason": finish}},
		}
	}

	words := strings.SplitAfter(reply, " ")
	if s.ChunkSize > 0 {
		words = nil
		for rest := reply; rest != ""; {
			n := min(s.ChunkSize, len(rest))
			words = append(words, rest[:n])
			rest = rest[n:]
		}
	}
	for i, word := range words {
		if i == 1 && mode == "stall" {
			<-r.Context().Done()
			return
		}
		if i > 0 && s.ChunkInterval > 0 {
			select {
			case <-time.After(s.ChunkInterval):
			case <-r.Context().Done():
				return
			}
		}
		delta := map[string]any{"content": word}
		if i == 0 {
			delta["role"] = "assistant"
		}
		if !send(chunk(delta, nil)) {
			return
		}
	}
	send(chunk(map[string]any{}, "stop"))
	if reportUsage && req.StreamOptions != nil && req.StreamOptions.IncludeUsage {
		send(map[string]any{"id": "chatcmpl-mock", "object": "chat.completion.chunk", "model": req.Model, "choices": []any{}, "usage": u})
	}
	_, _ = io.WriteString(w, "data: [DONE]\n\n")
	if flusher != nil {
		flusher.Flush()
	}
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
