package gateway_test

import (
	"bufio"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/velocebackend/llm_gateway/internal/config"
	"github.com/velocebackend/llm_gateway/internal/gateway"
	"github.com/velocebackend/llm_gateway/internal/mockupstream"
	"github.com/velocebackend/llm_gateway/internal/openai"
)

const (
	clientKey     = "sk-gw-test-001"
	piiRedactKey  = "sk-gw-pii-redact"
	piiRestoreKey = "sk-gw-pii-restore"
	upstreamKey   = "sk-upstream-secret"
)

type env struct {
	gw    *httptest.Server
	mock  *mockupstream.Server
	calls chan *gateway.Call
}

func setup(t *testing.T, mock *mockupstream.Server) *env {
	t.Helper()
	return setupWithLog(t, mock, io.Discard)
}

func setupWithLog(t *testing.T, mock *mockupstream.Server, logOut io.Writer) *env {
	t.Helper()
	if mock == nil {
		mock = &mockupstream.Server{}
	}
	up := httptest.NewServer(mock)
	t.Cleanup(up.Close)

	yaml := `
server:
  max_body_bytes: 4096
providers:
  main:     { base_url: "` + up.URL + `/v1", api_key_env: "MOCK_KEY" }
  keyless:  { base_url: "` + up.URL + `/v1", api_key_env: "" }
  slow:     { base_url: "` + up.URL + `/slow/v1", api_key_env: "", timeout_seconds: 1 }
  down:     { base_url: "` + up.URL + `/503/v1", api_key_env: "" }
  nousage:  { base_url: "` + up.URL + `/no-usage/v1", api_key_env: "" }
  unauth:   { base_url: "` + up.URL + `/401/v1", api_key_env: "" }
  stall:    { base_url: "` + up.URL + `/stall/v1", api_key_env: "", timeout_seconds: 1 }
  paced:    { base_url: "` + up.URL + `/v1", api_key_env: "", timeout_seconds: 1 }
  strict:   { base_url: "` + up.URL + `/strict/v1", api_key_env: "", stream_usage: false }
  huge:     { base_url: "` + up.URL + `/huge/v1", api_key_env: "" }
model_routes:
  fast:       { primary: { provider: main, model: up-model-a, input_cost_per_1m: 1, output_cost_per_1m: 2 } }
  local:      { primary: { provider: keyless, model: up-local } }
  slow-route: { primary: { provider: slow, model: up-slow } }
  down-route: { primary: { provider: down, model: up-down } }
  nousage:    { primary: { provider: nousage, model: up-nousage } }
  restricted: { primary: { provider: main, model: up-restricted } }
  unauth-route: { primary: { provider: unauth, model: up-unauth } }
  stall-route:  { primary: { provider: stall, model: up-stall } }
  paced-route:  { primary: { provider: paced, model: up-paced } }
  strict-route: { primary: { provider: strict, model: up-strict } }
  huge-route:   { primary: { provider: huge, model: up-huge } }
virtual_keys:
  - name: test-key
    key: ` + clientKey + `
    allowed_models: [fast, local, slow-route, down-route, nousage, unauth-route, stall-route, paced-route, strict-route, huge-route]
  - name: pii-redact
    key: ` + piiRedactKey + `
    allowed_models: [fast, nousage]
    pii_redaction: true
  - name: pii-restore
    key: ` + piiRestoreKey + `
    allowed_models: [fast]
    pii_redaction: true
    pii_restore: true
`
	cfg, err := config.Parse([]byte(yaml), func(k string) string {
		if k == "MOCK_KEY" {
			return upstreamKey
		}
		return ""
	})
	if err != nil {
		t.Fatal(err)
	}
	calls := make(chan *gateway.Call, 16)
	srv := gateway.New(cfg,
		gateway.WithLogger(slog.New(slog.NewJSONHandler(logOut, nil))),
		gateway.WithObserver(func(c *gateway.Call) { calls <- c }),
	)
	gw := httptest.NewServer(srv.Handler())
	t.Cleanup(gw.Close)
	return &env{gw: gw, mock: mock, calls: calls}
}

func (e *env) post(t *testing.T, key, body string) *http.Response {
	t.Helper()
	req, _ := http.NewRequest(http.MethodPost, e.gw.URL+"/v1/chat/completions", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { resp.Body.Close() })
	return resp
}

func (e *env) call(t *testing.T) *gateway.Call {
	t.Helper()
	select {
	case c := <-e.calls:
		return c
	case <-time.After(3 * time.Second):
		t.Fatal("observer was not called")
		return nil
	}
}

func readAll(t *testing.T, r io.Reader) string {
	t.Helper()
	b, err := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func errorCode(t *testing.T, body string) string {
	t.Helper()
	var e struct {
		Error struct {
			Code *string `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal([]byte(body), &e); err != nil {
		t.Fatalf("not an error envelope: %s", body)
	}
	if e.Error.Code == nil {
		return ""
	}
	return *e.Error.Code
}

func TestNonStreamingHappyPath(t *testing.T) {
	e := setup(t, nil)
	resp := e.post(t, clientKey, `{"model":"fast","messages":[{"role":"user","content":"hello there"}],"top_p":0.9,"seed":7}`)
	body := readAll(t, resp.Body)

	if resp.StatusCode != 200 {
		t.Fatalf("status %d: %s", resp.StatusCode, body)
	}
	if !strings.Contains(body, "mock reply to: hello there") {
		t.Errorf("unexpected body: %s", body)
	}
	for h, want := range map[string]string{
		"X-Gateway-Provider": "main",
		"X-Gateway-Model":    "up-model-a",
		"X-Request-Id":       "mock-req-1",
		"Content-Type":       "application/json",
	} {
		if got := resp.Header.Get(h); got != want {
			t.Errorf("header %s = %q, want %q", h, got, want)
		}
	}
	if resp.Header.Get("X-Gateway-Request-Id") == "" {
		t.Error("missing X-Gateway-Request-Id")
	}

	rec, _ := e.mock.Last()
	if rec.Path != "/v1/chat/completions" {
		t.Errorf("upstream path %q", rec.Path)
	}
	var up map[string]any
	if err := json.Unmarshal(rec.Body, &up); err != nil {
		t.Fatal(err)
	}
	if up["model"] != "up-model-a" {
		t.Errorf("model not rewritten: %v", up["model"])
	}
	if up["top_p"] != 0.9 || up["seed"] != float64(7) {
		t.Errorf("unknown fields not preserved: %v", up)
	}

	c := e.call(t)
	if c.Status != 200 || c.Key.Name != "test-key" || c.Alias != "fast" {
		t.Errorf("call = status %d key %v alias %q", c.Status, c.Key, c.Alias)
	}
	if c.Result.Estimated || c.Result.Usage.PromptTokens != 3 || c.Result.Usage.CompletionTokens == 0 {
		t.Errorf("usage = %+v estimated=%v", c.Result.Usage, c.Result.Estimated)
	}
}

func TestUpstreamCredentialIsolation(t *testing.T) {
	e := setup(t, nil)
	e.post(t, clientKey, `{"model":"fast","messages":[{"role":"user","content":"x"}]}`)
	rec, _ := e.mock.Last()
	if got := rec.Header.Get("Authorization"); got != "Bearer "+upstreamKey {
		t.Errorf("upstream Authorization = %q", got)
	}
	for k, vs := range rec.Header {
		for _, v := range vs {
			if strings.Contains(v, clientKey) {
				t.Errorf("virtual key leaked upstream in header %s", k)
			}
		}
	}
	if strings.Contains(string(rec.Body), clientKey) {
		t.Error("virtual key leaked upstream in body")
	}

	e.post(t, clientKey, `{"model":"local","messages":[{"role":"user","content":"x"}]}`)
	rec, _ = e.mock.Last()
	if got := rec.Header.Get("Authorization"); got != "" {
		t.Errorf("keyless provider got Authorization %q", got)
	}
}

// sseEvents reads data payloads from an SSE stream.
func sseEvents(t *testing.T, r io.Reader) []string {
	t.Helper()
	var out []string
	sc := bufio.NewScanner(r)
	for sc.Scan() {
		if p, ok := strings.CutPrefix(sc.Text(), "data: "); ok {
			out = append(out, p)
		}
	}
	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestStreamingHappyPath(t *testing.T) {
	e := setup(t, nil)
	resp := e.post(t, clientKey, `{"model":"fast","stream":true,"messages":[{"role":"user","content":"stream please"}]}`)
	if resp.StatusCode != 200 {
		t.Fatalf("status %d", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "text/event-stream" {
		t.Errorf("content-type %q", ct)
	}
	events := sseEvents(t, resp.Body)
	if len(events) < 3 || events[len(events)-1] != "[DONE]" {
		t.Fatalf("events = %v", events)
	}
	var text strings.Builder
	for _, ev := range events[:len(events)-1] {
		var chunk struct {
			Choices []struct {
				Delta struct{ Content string } `json:"delta"`
			} `json:"choices"`
			Usage any `json:"usage"`
		}
		if err := json.Unmarshal([]byte(ev), &chunk); err != nil {
			t.Fatalf("bad chunk %q: %v", ev, err)
		}
		if chunk.Usage != nil {
			t.Errorf("usage chunk forwarded although client did not ask: %s", ev)
		}
		for _, c := range chunk.Choices {
			text.WriteString(c.Delta.Content)
		}
	}
	if text.String() != "mock reply to: stream please" {
		t.Errorf("reassembled text %q", text.String())
	}

	rec, _ := e.mock.Last()
	if !strings.Contains(string(rec.Body), `"include_usage":true`) {
		t.Errorf("gateway did not request stream usage: %s", rec.Body)
	}

	c := e.call(t)
	if c.Result.Estimated || c.Result.Usage.CompletionTokens == 0 {
		t.Errorf("stream usage not captured: %+v estimated=%v", c.Result.Usage, c.Result.Estimated)
	}
}

func TestStreamingUsageForwardedWhenRequested(t *testing.T) {
	e := setup(t, nil)
	resp := e.post(t, clientKey, `{"model":"fast","stream":true,"stream_options":{"include_usage":true},"messages":[{"role":"user","content":"x"}]}`)
	events := sseEvents(t, resp.Body)
	found := false
	for _, ev := range events {
		if strings.Contains(ev, `"usage":{`) {
			found = true
		}
	}
	if !found {
		t.Errorf("usage chunk missing: %v", events)
	}
}

func TestStreamingIsIncremental(t *testing.T) {
	e := setup(t, &mockupstream.Server{ChunkInterval: 150 * time.Millisecond})
	start := time.Now()
	resp := e.post(t, clientKey, `{"model":"fast","stream":true,"messages":[{"role":"user","content":"one two three"}]}`)
	br := bufio.NewReader(resp.Body)
	for {
		line, err := br.ReadString('\n')
		if err != nil {
			t.Fatal(err)
		}
		if strings.HasPrefix(line, "data: ") {
			break
		}
	}
	first := time.Since(start)
	_, _ = io.Copy(io.Discard, br)
	total := time.Since(start)
	// Reply has 6 words -> 5 pauses of 150ms; the first chunk must not wait for them.
	if total < 600*time.Millisecond {
		t.Fatalf("stream finished too fast (%v); test is not measuring anything", total)
	}
	if first > total/2 {
		t.Errorf("first chunk after %v of %v total: stream is buffered", first, total)
	}
}

func TestUsageEstimatedWhenMissing(t *testing.T) {
	for _, stream := range []bool{false, true} {
		e := setup(t, nil)
		body := `{"model":"nousage","messages":[{"role":"user","content":"12345678"}]}`
		if stream {
			body = `{"model":"nousage","stream":true,"messages":[{"role":"user","content":"12345678"}]}`
		}
		resp := e.post(t, clientKey, body)
		_ = readAll(t, resp.Body)
		c := e.call(t)
		if !c.Result.Estimated {
			t.Errorf("stream=%v: usage not flagged estimated", stream)
		}
		// prompt "12345678" = 8 bytes -> 2 tokens; reply "mock reply to: 12345678" = 23 bytes -> 6 tokens
		if c.Result.Usage.PromptTokens != 2 || c.Result.Usage.CompletionTokens != 6 {
			t.Errorf("stream=%v: estimated usage %+v", stream, c.Result.Usage)
		}
	}
}

func TestRequestRejections(t *testing.T) {
	big := `{"model":"fast","messages":[{"role":"user","content":"` + strings.Repeat("a", 5000) + `"}]}`
	cases := []struct {
		name   string
		method string
		key    string
		body   string
		status int
		code   string
	}{
		{"wrong method", http.MethodGet, clientKey, "", 405, "method_not_allowed"},
		{"missing key", http.MethodPost, "", `{"model":"fast","messages":[{"role":"user","content":"x"}]}`, 401, "invalid_api_key"},
		{"unknown key", http.MethodPost, "sk-gw-nope", `{"model":"fast","messages":[{"role":"user","content":"x"}]}`, 401, "invalid_api_key"},
		{"invalid json", http.MethodPost, clientKey, `{"model":`, 400, "invalid_json"},
		{"missing messages", http.MethodPost, clientKey, `{"model":"fast"}`, 400, "invalid_request"},
		{"missing model", http.MethodPost, clientKey, `{"messages":[{"role":"user","content":"x"}]}`, 400, "invalid_request"},
		{"unknown alias", http.MethodPost, clientKey, `{"model":"gpt-9","messages":[{"role":"user","content":"x"}]}`, 404, "model_not_found"},
		{"disallowed alias", http.MethodPost, clientKey, `{"model":"restricted","messages":[{"role":"user","content":"x"}]}`, 403, "model_not_allowed"},
		{"oversize body", http.MethodPost, clientKey, big, 413, "request_too_large"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := setup(t, nil)
			req, _ := http.NewRequest(tc.method, e.gw.URL+"/v1/chat/completions", strings.NewReader(tc.body))
			if tc.key != "" {
				req.Header.Set("Authorization", "Bearer "+tc.key)
			}
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			body := readAll(t, resp.Body)
			if resp.StatusCode != tc.status {
				t.Fatalf("status %d, want %d: %s", resp.StatusCode, tc.status, body)
			}
			if got := errorCode(t, body); got != tc.code {
				t.Errorf("code %q, want %q", got, tc.code)
			}
			if e.mock.Calls() != 0 {
				t.Errorf("upstream called %d times", e.mock.Calls())
			}
			if c := e.call(t); c.Status != tc.status || c.ErrorCode != tc.code {
				t.Errorf("call status %d code %q", c.Status, c.ErrorCode)
			}
		})
	}
}

func TestUpstreamErrorPassedThrough(t *testing.T) {
	e := setup(t, nil)
	resp := e.post(t, clientKey, `{"model":"down-route","messages":[{"role":"user","content":"x"}]}`)
	body := readAll(t, resp.Body)
	if resp.StatusCode != 503 || errorCode(t, body) != "503" {
		t.Errorf("status %d body %s", resp.StatusCode, body)
	}
}

func TestUpstreamTimeout(t *testing.T) {
	e := setup(t, &mockupstream.Server{SlowDelay: 3 * time.Second})
	start := time.Now()
	resp := e.post(t, clientKey, `{"model":"slow-route","messages":[{"role":"user","content":"x"}]}`)
	body := readAll(t, resp.Body)
	if resp.StatusCode != 504 || errorCode(t, body) != "upstream_timeout" {
		t.Errorf("status %d body %s", resp.StatusCode, body)
	}
	if d := time.Since(start); d > 2500*time.Millisecond {
		t.Errorf("timeout took %v, want ~1s", d)
	}
}

func TestPipelineStages(t *testing.T) {
	mock := &mockupstream.Server{}
	up := httptest.NewServer(mock)
	defer up.Close()
	cfg, err := config.Parse([]byte(`
providers:
  main: { base_url: "`+up.URL+`/v1", api_key_env: "" }
model_routes:
  fast: { primary: { provider: main, model: up } }
virtual_keys:
  - { name: k, key: `+clientKey+`, allowed_models: [fast] }
`), func(string) string { return "" })
	if err != nil {
		t.Fatal(err)
	}

	var order []string
	block := false
	srv := gateway.New(cfg,
		gateway.WithLogger(slog.New(slog.NewTextHandler(io.Discard, nil))),
		gateway.WithStages(
			func(c *gateway.Call, next gateway.Next) error {
				order = append(order, "a-before")
				err := next(c)
				order = append(order, "a-after")
				return err
			},
			func(c *gateway.Call, next gateway.Next) error {
				if block {
					return openaiErr(402, "budget_exceeded")
				}
				order = append(order, "b")
				return next(c)
			},
		),
	)
	gw := httptest.NewServer(srv.Handler())
	defer gw.Close()
	e := &env{gw: gw, mock: mock}

	resp := e.post(t, clientKey, `{"model":"fast","messages":[{"role":"user","content":"x"}]}`)
	_ = readAll(t, resp.Body)
	if got := strings.Join(order, ","); got != "a-before,b,a-after" {
		t.Errorf("stage order %q", got)
	}

	block = true
	resp = e.post(t, clientKey, `{"model":"fast","messages":[{"role":"user","content":"x"}]}`)
	body := readAll(t, resp.Body)
	if resp.StatusCode != 402 || errorCode(t, body) != "budget_exceeded" {
		t.Errorf("short-circuit: %d %s", resp.StatusCode, body)
	}
	if mock.Calls() != 1 {
		t.Errorf("upstream calls = %d, want 1", mock.Calls())
	}
}

func openaiErr(status int, code string) error {
	return openai.NewError(status, openai.TypePermission, code, code)
}

func TestHealthAndUnknownEndpoints(t *testing.T) {
	e := setup(t, nil)
	resp, err := http.Get(e.gw.URL + "/healthz")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if body := readAll(t, resp.Body); resp.StatusCode != 200 || body != `{"status":"ok"}` {
		t.Errorf("healthz %d %s", resp.StatusCode, body)
	}

	resp2, err := http.Get(e.gw.URL + "/v1/models")
	if err != nil {
		t.Fatal(err)
	}
	defer resp2.Body.Close()
	if resp2.StatusCode != 401 {
		t.Errorf("unauthenticated /v1/models = %d, want 401", resp2.StatusCode)
	}

	req, _ := http.NewRequest(http.MethodGet, e.gw.URL+"/v1/models", nil)
	req.Header.Set("Authorization", "Bearer "+clientKey)
	resp3, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp3.Body.Close()
	if resp3.StatusCode != 404 {
		t.Errorf("authenticated /v1/models = %d, want 404", resp3.StatusCode)
	}
}
