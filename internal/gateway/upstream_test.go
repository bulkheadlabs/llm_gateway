package gateway_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/velocebackend/llm_gateway/internal/mockupstream"
)

func TestUpstreamAuthFailureIsNotClientAuthError(t *testing.T) {
	e := setup(t, nil)
	resp := e.post(t, clientKey, routeBody("unauth-route", "hi", false))
	body := readAll(t, resp.Body)
	if resp.StatusCode != http.StatusBadGateway {
		t.Fatalf("status = %d, want 502: %s", resp.StatusCode, body)
	}
	if code := errorCode(t, body); code != "upstream_auth_failed" {
		t.Errorf("code = %q", code)
	}
	if c := e.call(t); c.Status != http.StatusBadGateway || c.ErrorCode != "upstream_auth_failed" {
		t.Errorf("call status=%d code=%q", c.Status, c.ErrorCode)
	}
}

func TestLongStreamNotCutByProviderTimeout(t *testing.T) {
	// Provider timeout is 1 s; the reply takes about 1.5 s but a chunk
	// arrives every 150 ms, so the stream must complete.
	e := setup(t, &mockupstream.Server{ChunkInterval: 150 * time.Millisecond})
	resp := e.post(t, clientKey, routeBody("paced-route", "one two three four five six seven eight", true))
	start := time.Now()
	events := sseEvents(t, resp.Body)
	if time.Since(start) < time.Second {
		t.Fatalf("stream finished too fast to prove anything (%v)", time.Since(start))
	}
	if len(events) == 0 || events[len(events)-1] != "[DONE]" {
		t.Fatalf("stream did not complete: %q", events)
	}
	if c := e.call(t); c.Err != nil {
		t.Errorf("unexpected error: %v", c.Err)
	}
}

func TestStalledStreamEndsWithErrorEvent(t *testing.T) {
	e := setup(t, nil)
	resp := e.post(t, clientKey, routeBody("stall-route", "hello there", true))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	events := sseEvents(t, resp.Body)
	if len(events) < 2 {
		t.Fatalf("events = %q", events)
	}
	last := events[len(events)-1]
	if last == "[DONE]" {
		t.Fatalf("stalled stream ended with [DONE]: %q", events)
	}
	if code := errorCode(t, last); code != "upstream_timeout" {
		t.Errorf("error event code = %q in %s", code, last)
	}
	if c := e.call(t); c.Err == nil || !strings.Contains(c.Err.Error(), "upstream_timeout") {
		t.Errorf("call error = %v", c.Err)
	}
}

func TestStreamUsageOptOut(t *testing.T) {
	e := setup(t, nil)
	resp := e.post(t, clientKey, routeBody("strict-route", "hi", true))
	events := sseEvents(t, resp.Body)
	if resp.StatusCode != http.StatusOK || len(events) == 0 || events[len(events)-1] != "[DONE]" {
		t.Fatalf("status %d, events %q", resp.StatusCode, events)
	}
	last, _ := e.mock.Last()
	if strings.Contains(string(last.Body), "stream_options") {
		t.Errorf("stream_options sent to a stream_usage: false provider: %s", last.Body)
	}
	if c := e.call(t); !c.Result.Estimated {
		t.Error("usage should be estimated when the provider is not asked for it")
	}
}

func TestOversizeUpstreamBodyRejected(t *testing.T) {
	e := setup(t, nil)
	resp := e.post(t, clientKey, routeBody("huge-route", "hi", false))
	body := readAll(t, resp.Body)
	if resp.StatusCode != http.StatusBadGateway {
		t.Fatalf("status = %d, want 502 (%d bytes)", resp.StatusCode, len(body))
	}
	if code := errorCode(t, body); code != "upstream_response_too_large" {
		t.Errorf("code = %q", code)
	}
	if !json.Valid([]byte(body)) {
		t.Error("error body is not JSON")
	}
}

// routeBody is a one-message request for the given model alias.
func routeBody(model, content string, stream bool) string {
	b, _ := json.Marshal(map[string]any{"model": model, "stream": stream,
		"messages": []map[string]string{{"role": "user", "content": content}}})
	return string(b)
}
