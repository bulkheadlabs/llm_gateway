// Package router resolves model aliases to upstream targets and forwards
// chat completion requests to OpenAI-compatible providers.
package router

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"time"

	"github.com/velocebackend/llm_gateway/internal/config"
	"github.com/velocebackend/llm_gateway/internal/openai"
)

// maxUpstreamBody caps how much of a non-streaming upstream body is buffered.
const maxUpstreamBody = 32 << 20

// Response headers copied from the upstream to the client.
var forwardedHeaders = []string{"Content-Type", "X-Request-Id", "Openai-Processing-Ms"}

// Router owns the route table, provider settings and a shared HTTP client.
type Router struct {
	routes    map[string]config.Route
	providers map[string]config.Provider
	client    *http.Client
}

// New builds a Router from a validated config.
func New(cfg *config.Config) *Router {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.DialContext = (&net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}).DialContext
	transport.MaxIdleConns = 256
	transport.MaxIdleConnsPerHost = 64
	transport.IdleConnTimeout = 90 * time.Second
	return &Router{
		routes:    cfg.ModelRoutes,
		providers: cfg.Providers,
		client:    &http.Client{Transport: transport},
	}
}

// Route returns the route for a model alias.
func (r *Router) Route(alias string) (config.Route, bool) {
	route, ok := r.routes[alias]
	return route, ok
}

// Result describes the outcome of forwarding one request to one target.
type Result struct {
	Target    config.Target
	Status    int
	Usage     openai.Usage
	Estimated bool
	// Committed is true once response headers were written to the client;
	// after that no error envelope (or failover) is possible.
	Committed bool
}

// StreamHook rewrites streamed chunks on their way to the client.
type StreamHook interface {
	// Chunk returns the payload to send in place of an SSE data payload.
	Chunk(payload []byte) []byte
	// Final returns extra payloads to send before the stream terminates.
	Final() [][]byte
}

// Hooks transform successful upstream responses before the client sees
// them. Usage accounting always reads the original upstream bytes.
type Hooks struct {
	Body   func([]byte) []byte // non-streaming 200 response body
	Stream StreamHook          // streaming 200 response chunks
}

// Options tune one Forward call.
type Options struct {
	// ClientWantsUsage keeps the final usage-only stream chunk; otherwise the
	// gateway consumes it (it always asks the upstream for usage).
	ClientWantsUsage bool
	Hooks            Hooks
}

// Forward sends req to target and writes the upstream response to w.
//
// If the returned error is an *openai.APIError and Result.Committed is false,
// the caller should write it to the client. Errors after commit (for example a
// stream interrupted mid-way) are informational only.
func (r *Router) Forward(ctx context.Context, w http.ResponseWriter, req *openai.ChatRequest, target config.Target, opts Options) (Result, error) {
	res := Result{Target: target}
	p, ok := r.providers[target.Provider]
	if !ok {
		return res, openai.NewError(http.StatusInternalServerError, openai.TypeServer, "unknown_provider",
			fmt.Sprintf("route references unknown provider %q", target.Provider))
	}

	up := *req
	up.Model = target.Model
	if up.Stream {
		so := openai.StreamOptions{}
		if req.StreamOptions != nil {
			so = *req.StreamOptions
		}
		so.IncludeUsage = true
		up.StreamOptions = &so
	}
	body, err := json.Marshal(up)
	if err != nil {
		return res, fmt.Errorf("encode upstream request: %w", err)
	}

	ctx, cancel := context.WithTimeout(ctx, p.Timeout())
	defer cancel()

	hreq, err := http.NewRequestWithContext(ctx, http.MethodPost, p.BaseURL+"/chat/completions", bytes.NewReader(body))
	if err != nil {
		return res, fmt.Errorf("build upstream request: %w", err)
	}
	hreq.Header.Set("Content-Type", "application/json")
	if up.Stream {
		hreq.Header.Set("Accept", "text/event-stream")
	} else {
		hreq.Header.Set("Accept", "application/json")
	}
	if p.APIKey != "" {
		hreq.Header.Set("Authorization", "Bearer "+p.APIKey)
	}

	resp, err := r.client.Do(hreq)
	if err != nil {
		return res, transportError(ctx, target, err)
	}
	defer resp.Body.Close()
	res.Status = resp.StatusCode

	h := w.Header()
	for _, k := range forwardedHeaders {
		if v := resp.Header.Get(k); v != "" {
			h.Set(k, v)
		}
	}
	h.Set("X-Gateway-Provider", target.Provider)
	h.Set("X-Gateway-Model", target.Model)

	if !up.Stream || resp.StatusCode != http.StatusOK {
		return r.forwardBuffered(ctx, w, req, resp, res, opts.Hooks.Body)
	}
	return r.forwardStream(w, req, resp, res, opts)
}

func (r *Router) forwardBuffered(ctx context.Context, w http.ResponseWriter, req *openai.ChatRequest, resp *http.Response, res Result, transform func([]byte) []byte) (Result, error) {
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxUpstreamBody))
	if err != nil {
		return res, transportError(ctx, res.Target, err)
	}
	if resp.StatusCode == http.StatusOK {
		var parsed openai.ChatResponse
		if json.Unmarshal(data, &parsed) == nil && parsed.Usage != nil {
			res.Usage = *parsed.Usage
		} else {
			completion := 0
			for _, c := range parsed.Choices {
				completion += len(c.Message.Content)
			}
			res.Usage = estimate(req, completion)
			res.Estimated = true
		}
		if transform != nil {
			data = transform(data)
		}
	}
	w.WriteHeader(resp.StatusCode)
	res.Committed = true
	_, err = w.Write(data)
	return res, err
}

func (r *Router) forwardStream(w http.ResponseWriter, req *openai.ChatRequest, resp *http.Response, res Result, opts Options) (Result, error) {
	hook := opts.Hooks.Stream
	flusher, _ := w.(http.Flusher)
	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-cache")
	h.Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	res.Committed = true
	if flusher != nil {
		flusher.Flush()
	}

	var (
		completionBytes int
		gotUsage        bool
		event           [][]byte
		writeErr        error
		finalized       bool
	)
	write := func(b []byte) {
		if writeErr == nil {
			_, writeErr = w.Write(b)
		}
	}
	// finalize sends the hook's held-back payloads, once, before the stream ends.
	finalize := func() {
		if hook == nil || finalized {
			return
		}
		finalized = true
		for _, p := range hook.Final() {
			write([]byte("data: "))
			write(p)
			write([]byte("\n\n"))
		}
	}
	emit := func() {
		if len(event) == 0 {
			return
		}
		lines := event
		event = nil
		suppress, done := false, false
		for _, line := range lines {
			payload, ok := dataPayload(line)
			if !ok {
				continue
			}
			if bytes.Equal(payload, []byte("[DONE]")) {
				done = true
				continue
			}
			var chunk openai.ChatChunk
			if json.Unmarshal(payload, &chunk) != nil {
				continue
			}
			for _, c := range chunk.Choices {
				completionBytes += len(c.Delta.Content)
			}
			if chunk.Usage != nil {
				res.Usage = *chunk.Usage
				gotUsage = true
				if !opts.ClientWantsUsage && len(chunk.Choices) == 0 {
					suppress = true
				}
			}
		}
		if done {
			finalize()
		}
		if suppress || writeErr != nil {
			return
		}
		for _, line := range lines {
			if payload, ok := dataPayload(line); ok && hook != nil && !bytes.Equal(payload, []byte("[DONE]")) {
				write([]byte("data: "))
				write(hook.Chunk(payload))
				write([]byte("\n"))
				continue
			}
			write(line)
		}
		write([]byte("\n"))
		if writeErr == nil && flusher != nil {
			flusher.Flush()
		}
	}

	br := bufio.NewReaderSize(resp.Body, 64<<10)
	var readErr error
	for {
		line, err := br.ReadBytes('\n')
		if len(line) > 0 {
			if len(bytes.TrimRight(line, "\r\n")) == 0 {
				emit()
			} else {
				if line[len(line)-1] != '\n' {
					line = append(line, '\n')
				}
				event = append(event, line)
			}
		}
		if err != nil {
			if !errors.Is(err, io.EOF) {
				readErr = err
			}
			break
		}
		if writeErr != nil {
			break
		}
	}
	emit()
	finalize()
	if writeErr == nil && flusher != nil {
		flusher.Flush()
	}

	if !gotUsage {
		res.Usage = estimate(req, completionBytes)
		res.Estimated = true
	}
	if readErr != nil {
		return res, fmt.Errorf("upstream stream interrupted: %w", readErr)
	}
	if writeErr != nil {
		return res, fmt.Errorf("client stream write: %w", writeErr)
	}
	return res, nil
}

// dataPayload returns the payload of an SSE `data:` line.
func dataPayload(line []byte) ([]byte, bool) {
	line = bytes.TrimRight(line, "\r\n")
	rest, ok := bytes.CutPrefix(line, []byte("data:"))
	if !ok {
		return nil, false
	}
	return bytes.TrimSpace(rest), true
}

// estimate approximates usage as ceil(bytes/4) when a provider omits it.
func estimate(req *openai.ChatRequest, completionBytes int) openai.Usage {
	promptBytes := 0
	for _, m := range req.Messages {
		promptBytes += len(m.ContentText())
	}
	u := openai.Usage{
		PromptTokens:     ceilDiv(promptBytes, 4),
		CompletionTokens: ceilDiv(completionBytes, 4),
	}
	u.TotalTokens = u.PromptTokens + u.CompletionTokens
	return u
}

func ceilDiv(n, d int) int { return (n + d - 1) / d }

// transportError maps a failed upstream round trip to a client-facing error.
func transportError(ctx context.Context, target config.Target, err error) error {
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return openai.NewError(http.StatusGatewayTimeout, openai.TypeUpstream, "upstream_timeout",
			fmt.Sprintf("provider %q timed out", target.Provider))
	}
	if errors.Is(ctx.Err(), context.Canceled) {
		return err // client went away; nothing to report to it
	}
	return openai.NewError(http.StatusBadGateway, openai.TypeUpstream, "upstream_unavailable",
		fmt.Sprintf("provider %q is unreachable", target.Provider))
}
