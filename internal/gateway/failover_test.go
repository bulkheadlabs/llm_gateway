package gateway_test

import (
	"context"
	"io"
	"log/slog"
	"math"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/velocebackend/llm_gateway/internal/config"
	"github.com/velocebackend/llm_gateway/internal/gateway"
	"github.com/velocebackend/llm_gateway/internal/mockupstream"
)

const failoverKey = "sk-gw-failover"

// droppingURL returns a base URL whose server accepts connections and closes
// them at once, so every request fails without a response. The listener
// stays open for the whole test, so its port cannot be taken by anyone else.
func droppingURL(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	go func() {
		for {
			conn, err := l.Accept()
			if err != nil {
				return
			}
			conn.Close()
		}
	}()
	return "http://" + l.Addr().String() + "/v1"
}

// failoverEnv starts a gateway whose routes chain mock modes together.
func failoverEnv(t *testing.T, logOut io.Writer) *env {
	t.Helper()
	mock := &mockupstream.Server{}
	up := httptest.NewServer(mock)
	t.Cleanup(up.Close)
	u := up.URL
	yaml := `
providers:
  ok:        { base_url: "` + u + `/v1", api_key_env: "" }
  ratelimit: { base_url: "` + u + `/429/v1", api_key_env: "" }
  down:      { base_url: "` + u + `/503/v1", api_key_env: "" }
  bad:       { base_url: "` + u + `/400/v1", api_key_env: "" }
  unauth:    { base_url: "` + u + `/401/v1", api_key_env: "" }
  slow:      { base_url: "` + u + `/slow/v1", api_key_env: "", timeout_seconds: 1 }
  stall:     { base_url: "` + u + `/stall/v1", api_key_env: "", timeout_seconds: 1 }
  refused:   { base_url: "` + droppingURL(t) + `", api_key_env: "", connect_timeout_seconds: 1 }
  cut:       { base_url: "` + u + `/cutbody/v1", api_key_env: "" }
model_routes:
  rl-then-ok:      { primary: { provider: ratelimit, model: m-rl }, fallbacks: [ { provider: ok, model: m-ok, input_cost_per_1m: 1000, output_cost_per_1m: 2000 } ] }
  down-slow-ok:    { primary: { provider: down, model: m-down }, fallbacks: [ { provider: slow, model: m-slow }, { provider: ok, model: m-ok } ] }
  refused-then-ok: { primary: { provider: refused, model: m-refused }, fallbacks: [ { provider: ok, model: m-ok } ] }
  unauth-then-ok:  { primary: { provider: unauth, model: m-unauth }, fallbacks: [ { provider: ok, model: m-ok } ] }
  bad-then-ok:     { primary: { provider: bad, model: m-bad }, fallbacks: [ { provider: ok, model: m-ok } ] }
  all-down:        { primary: { provider: down, model: a }, fallbacks: [ { provider: down, model: b }, { provider: down, model: c } ] }
  all-rl:          { primary: { provider: ratelimit, model: a }, fallbacks: [ { provider: ratelimit, model: b } ] }
  all-slow:        { primary: { provider: slow, model: a }, fallbacks: [ { provider: slow, model: b } ] }
  stall-then-ok:   { primary: { provider: stall, model: m-stall }, fallbacks: [ { provider: ok, model: m-ok } ] }
  slow-then-ok:    { primary: { provider: slow, model: m-slow }, fallbacks: [ { provider: ok, model: m-ok } ] }
  cut-then-ok:     { primary: { provider: cut, model: m-cut }, fallbacks: [ { provider: ok, model: m-ok } ] }
  cut-then-down:   { primary: { provider: cut, model: m-cut }, fallbacks: [ { provider: down, model: m-down } ] }
  only-rl:         { primary: { provider: ratelimit, model: m-rl } }
  only-slow:       { primary: { provider: slow, model: m-slow } }
virtual_keys:
  - name: failover
    key: ` + failoverKey + `
    allowed_models: [rl-then-ok, down-slow-ok, refused-then-ok, unauth-then-ok, bad-then-ok, all-down, all-rl, all-slow, stall-then-ok, slow-then-ok, cut-then-ok, cut-then-down, only-rl, only-slow]
`
	cfg, err := config.Parse([]byte(yaml), func(string) string { return "" })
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

func outcomes(c *gateway.Call) []string {
	var out []string
	for _, a := range c.Result.Attempts {
		out = append(out, a.Target.Provider+":"+a.Outcome)
	}
	return out
}

func TestFailoverOnRateLimit(t *testing.T) {
	logs := &syncBuffer{}
	e := failoverEnv(t, logs)
	resp := e.post(t, failoverKey, routeBody("rl-then-ok", "hi", false))
	body := readAll(t, resp.Body)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d: %s", resp.StatusCode, body)
	}
	h := resp.Header
	if h.Get("X-Gateway-Provider") != "ok" || h.Get("X-Gateway-Model") != "m-ok" || h.Get("X-Gateway-Attempts") != "2" {
		t.Errorf("headers provider=%q model=%q attempts=%q", h.Get("X-Gateway-Provider"), h.Get("X-Gateway-Model"), h.Get("X-Gateway-Attempts"))
	}
	last, _ := e.mock.Last()
	if !strings.Contains(string(last.Body), `"model":"m-ok"`) {
		t.Errorf("fallback request model not rewritten: %s", last.Body)
	}
	c := e.call(t)
	if got := strings.Join(outcomes(c), ","); got != "ratelimit:rate_limited,ok:served" {
		t.Errorf("attempts = %s", got)
	}
	if le := c.LedgerEntry(); le.FailoverFrom != "ratelimit" || le.Attempts != 2 || le.Provider != "ok" || le.CostUSD != c.Result.CostUSD() || le.Status != 200 {
		t.Errorf("ledger entry = %+v", le)
	}
	u := c.Result.Usage
	want := (float64(u.PromptTokens)*1000 + float64(u.CompletionTokens)*2000) / 1e6
	if u.TotalTokens == 0 || math.Abs(c.Result.CostUSD()-want) > 1e-12 {
		t.Errorf("cost = %v, want %v (usage %+v)", c.Result.CostUSD(), want, u)
	}
	log := logs.String()
	if !strings.Contains(log, `"msg":"provider failover"`) || !strings.Contains(log, `"from_provider":"ratelimit"`) ||
		!strings.Contains(log, `"to_provider":"ok"`) || !strings.Contains(log, `"reason":"rate_limited"`) ||
		!strings.Contains(log, `"request_id":"`+c.ID+`"`) {
		t.Errorf("failover log line missing or incomplete:\n%s", log)
	}
}

func TestFailoverThroughErrorAndTimeout(t *testing.T) {
	e := failoverEnv(t, io.Discard)
	resp := e.post(t, failoverKey, routeBody("down-slow-ok", "hi", false))
	body := readAll(t, resp.Body)
	if resp.StatusCode != http.StatusOK || resp.Header.Get("X-Gateway-Provider") != "ok" || resp.Header.Get("X-Gateway-Attempts") != "3" {
		t.Fatalf("status %d provider %q attempts %q: %s", resp.StatusCode, resp.Header.Get("X-Gateway-Provider"), resp.Header.Get("X-Gateway-Attempts"), body)
	}
	if got := strings.Join(outcomes(e.call(t)), ","); got != "down:upstream_error,slow:timeout,ok:served" {
		t.Errorf("attempts = %s", got)
	}
}

func TestFailoverOnConnectionRefusedAndAuth(t *testing.T) {
	e := failoverEnv(t, io.Discard)
	for route, first := range map[string]string{"refused-then-ok": "refused:unavailable", "unauth-then-ok": "unauth:auth_failed"} {
		resp := e.post(t, failoverKey, routeBody(route, "hi", false))
		body := readAll(t, resp.Body)
		if resp.StatusCode != http.StatusOK || resp.Header.Get("X-Gateway-Provider") != "ok" {
			t.Errorf("%s: status %d provider %q: %s", route, resp.StatusCode, resp.Header.Get("X-Gateway-Provider"), body)
		}
		if got := strings.Join(outcomes(e.call(t)), ","); got != first+",ok:served" {
			t.Errorf("%s: attempts = %s", route, got)
		}
	}
}

func TestClientErrorNotRetried(t *testing.T) {
	e := failoverEnv(t, io.Discard)
	resp := e.post(t, failoverKey, routeBody("bad-then-ok", "hi", false))
	body := readAll(t, resp.Body)
	if resp.StatusCode != http.StatusBadRequest || errorCode(t, body) != "400" {
		t.Fatalf("status %d: %s", resp.StatusCode, body)
	}
	if n := e.mock.Calls(); n != 1 {
		t.Errorf("upstream calls = %d, want 1", n)
	}
	if resp.Header.Get("X-Gateway-Provider") != "bad" || resp.Header.Get("X-Gateway-Attempts") != "1" {
		t.Errorf("headers provider=%q attempts=%q", resp.Header.Get("X-Gateway-Provider"), resp.Header.Get("X-Gateway-Attempts"))
	}
	// The provider's own error reached the client, so it is the serving provider.
	if le := e.call(t).LedgerEntry(); le.Provider != "bad" || le.Status != 400 || le.CostUSD != 0 {
		t.Errorf("ledger entry = %+v", le)
	}
}

func TestAllProvidersFailed(t *testing.T) {
	e := failoverEnv(t, io.Discard)
	for route, want := range map[string]int{"all-down": 502, "all-rl": 429, "all-slow": 504} {
		resp := e.post(t, failoverKey, routeBody(route, "hi", false))
		body := readAll(t, resp.Body)
		if resp.StatusCode != want || errorCode(t, body) != "all_providers_failed" {
			t.Errorf("%s: status %d, want %d: %s", route, resp.StatusCode, want, body)
		}
		c := e.call(t)
		if got := resp.Header.Get("X-Gateway-Attempts"); c.ErrorCode != "all_providers_failed" || got != strconv.Itoa(len(c.Result.Attempts)) {
			t.Errorf("%s: call code %q, attempts header %q for %d attempts", route, c.ErrorCode, got, len(c.Result.Attempts))
		}
	}
	if n := e.mock.Calls(); n != 3+2+2 {
		t.Errorf("upstream calls = %d, want 7", n)
	}
}

func TestStreamingFailoverBeforeFirstByte(t *testing.T) {
	e := failoverEnv(t, io.Discard)
	resp := e.post(t, failoverKey, routeBody("rl-then-ok", "hi", true))
	events := sseEvents(t, resp.Body)
	if resp.StatusCode != http.StatusOK || resp.Header.Get("X-Gateway-Provider") != "ok" {
		t.Fatalf("status %d provider %q", resp.StatusCode, resp.Header.Get("X-Gateway-Provider"))
	}
	if len(events) < 2 || events[len(events)-1] != "[DONE]" {
		t.Fatalf("events = %q", events)
	}
	if got := strings.Join(outcomes(e.call(t)), ","); got != "ratelimit:rate_limited,ok:served" {
		t.Errorf("attempts = %s", got)
	}
}

func TestNoFailoverAfterStreamStarted(t *testing.T) {
	e := failoverEnv(t, io.Discard)
	resp := e.post(t, failoverKey, routeBody("stall-then-ok", "hello there", true))
	events := sseEvents(t, resp.Body)
	if len(events) == 0 || errorCode(t, events[len(events)-1]) != "upstream_timeout" {
		t.Fatalf("events = %q", events)
	}
	c := e.call(t)
	if n := e.mock.Calls(); n != 1 {
		t.Errorf("upstream calls = %d, want 1 (no failover after commit)", n)
	}
	if c.Err == nil || len(c.Result.Attempts) != 1 || c.Result.Target.Provider != "stall" {
		t.Errorf("err=%v attempts=%v", c.Err, outcomes(c))
	}
}

func TestClientCancelStopsFailover(t *testing.T) {
	e := failoverEnv(t, io.Discard)
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, e.gw.URL+"/v1/chat/completions",
		strings.NewReader(routeBody("slow-then-ok", "hi", false)))
	req.Header.Set("Authorization", "Bearer "+failoverKey)
	if resp, err := http.DefaultClient.Do(req); err == nil {
		resp.Body.Close()
		t.Fatal("expected the client request to be cancelled")
	}
	// The observer runs after Forward returned, so no later attempt can start.
	c := e.call(t)
	if n := e.mock.Calls(); n != 1 {
		t.Errorf("upstream calls = %d, want 1", n)
	}
	if got := strings.Join(outcomes(c), ","); got != "slow:canceled" || c.Status != 499 {
		t.Errorf("attempts = %s, status = %d", got, c.Status)
	}
}

func TestFailedAttemptLeavesNoHeaders(t *testing.T) {
	e := failoverEnv(t, io.Discard)

	resp := e.post(t, failoverKey, routeBody("cut-then-down", "hi", false))
	body := readAll(t, resp.Body)
	if resp.StatusCode != http.StatusBadGateway || errorCode(t, body) != "all_providers_failed" {
		t.Fatalf("status %d: %s", resp.StatusCode, body)
	}
	for _, k := range []string{"X-Gateway-Provider", "X-Gateway-Model", "X-Request-Id"} {
		if v := resp.Header.Get(k); v != "" {
			t.Errorf("%s = %q leaked from a failed attempt", k, v)
		}
	}
	if got := resp.Header.Get("X-Gateway-Attempts"); got != "2" {
		t.Errorf("X-Gateway-Attempts = %q", got)
	}
	c := e.call(t)
	if got := strings.Join(outcomes(c), ","); got != "cut:unavailable,down:upstream_error" {
		t.Errorf("attempts = %s", got)
	}
	if a := c.Result.Attempts; !a[0].MayBeBilled() || a[1].MayBeBilled() {
		t.Errorf("may be billed: cut=%v down=%v (want true, false)", a[0].MayBeBilled(), a[1].MayBeBilled())
	}

	resp = e.post(t, failoverKey, routeBody("cut-then-ok", "hi", false))
	readAll(t, resp.Body)
	if resp.StatusCode != http.StatusOK || resp.Header.Get("X-Gateway-Provider") != "ok" || resp.Header.Get("X-Request-Id") != "mock-req-1" {
		t.Errorf("status %d provider %q request id %q", resp.StatusCode, resp.Header.Get("X-Gateway-Provider"), resp.Header.Get("X-Request-Id"))
	}
	e.call(t)
}

func TestRetryAfterForwarded(t *testing.T) {
	e := failoverEnv(t, io.Discard)

	// Single-target route: the provider's 429 passes through with its headers.
	resp := e.post(t, failoverKey, routeBody("only-rl", "hi", false))
	readAll(t, resp.Body)
	if resp.StatusCode != http.StatusTooManyRequests || resp.Header.Get("Retry-After") != "7" ||
		resp.Header.Get("X-Ratelimit-Remaining-Requests") != "0" {
		t.Errorf("single: status %d, Retry-After %q, X-Ratelimit-Remaining-Requests %q",
			resp.StatusCode, resp.Header.Get("Retry-After"), resp.Header.Get("X-Ratelimit-Remaining-Requests"))
	}
	e.call(t)

	// Every target rate-limited: the gateway's 429 carries the shortest Retry-After.
	resp = e.post(t, failoverKey, routeBody("all-rl", "hi", false))
	body := readAll(t, resp.Body)
	if resp.StatusCode != http.StatusTooManyRequests || errorCode(t, body) != "all_providers_failed" || resp.Header.Get("Retry-After") != "7" {
		t.Errorf("all-rl: status %d, Retry-After %q: %s", resp.StatusCode, resp.Header.Get("Retry-After"), body)
	}
	e.call(t)
}

func TestSingleTargetErrorReportsAttempts(t *testing.T) {
	e := failoverEnv(t, io.Discard)
	resp := e.post(t, failoverKey, routeBody("only-slow", "hi", false))
	body := readAll(t, resp.Body)
	if resp.StatusCode != http.StatusGatewayTimeout || errorCode(t, body) != "upstream_timeout" {
		t.Fatalf("status %d: %s", resp.StatusCode, body)
	}
	if resp.Header.Get("X-Gateway-Attempts") != "1" || resp.Header.Get("X-Gateway-Provider") != "" {
		t.Errorf("attempts %q provider %q", resp.Header.Get("X-Gateway-Attempts"), resp.Header.Get("X-Gateway-Provider"))
	}
	c := e.call(t)
	if !c.Result.Attempts[0].Sent || !c.Result.Attempts[0].MayBeBilled() {
		t.Errorf("timed-out attempt should be sent and possibly billed: %+v", c.Result.Attempts[0])
	}
	// No provider served the request, so the ledger names none.
	if le := c.LedgerEntry(); le.Provider != "" || le.UpstreamModel != "" || le.CostUSD != 0 || le.Status != 504 || le.ErrorCode != "upstream_timeout" || le.Attempts != 1 {
		t.Errorf("ledger entry = %+v", le)
	}
}
