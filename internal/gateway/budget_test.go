package gateway_test

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/velocebackend/llm_gateway/internal/budget"
	"github.com/velocebackend/llm_gateway/internal/config"
	"github.com/velocebackend/llm_gateway/internal/gateway"
	"github.com/velocebackend/llm_gateway/internal/ledger"
	"github.com/velocebackend/llm_gateway/internal/mockupstream"
	"github.com/velocebackend/llm_gateway/internal/store"
)

const (
	cappedKey   = "sk-gw-capped"
	uncappedKey = "sk-gw-uncapped"
	capUSD      = 1.0
)

// budgetEnv is a gateway wired the way main wires it: a guard seeded from
// the store's ledger, and a ledger writer on the same store.
type budgetEnv struct {
	*env
	ledger *ledger.Writer
	srv    *gateway.Server
}

func newBudgetEnv(t *testing.T, mock *mockupstream.Server, st *store.Store) *budgetEnv {
	t.Helper()
	up := httptest.NewServer(mock)
	t.Cleanup(up.Close)
	// 0.01 USD per token, so a short request costs a few cents.
	yaml := `
providers:
  ok: { base_url: "` + up.URL + `/v1", api_key_env: "" }
model_routes:
  pricey: { primary: { provider: ok, model: m-pricey, input_cost_per_1m: 10000, output_cost_per_1m: 10000 } }
virtual_keys:
  - name: capped
    key: ` + cappedKey + `
    allowed_models: [pricey]
    max_daily_usd: 1.0
  - name: uncapped
    key: ` + uncappedKey + `
    allowed_models: [pricey]
`
	cfg, err := config.Parse([]byte(yaml), func(string) string { return "" })
	if err != nil {
		t.Fatal(err)
	}
	guard := budget.NewGuard(nil)
	if err := guard.Seed(context.Background(), st.Reader); err != nil {
		t.Fatal(err)
	}
	lw := ledger.NewWriter(st.Writer)
	t.Cleanup(lw.Close)
	calls := make(chan *gateway.Call, 16)
	srv := gateway.New(cfg,
		gateway.WithLogger(slog.New(slog.NewJSONHandler(io.Discard, nil))),
		gateway.WithBudget(guard),
		gateway.WithLedger(lw),
		gateway.WithObserver(func(c *gateway.Call) { calls <- c }),
	)
	gw := httptest.NewServer(srv.Handler())
	t.Cleanup(gw.Close)
	return &budgetEnv{env: &env{gw: gw, mock: mock, calls: calls}, ledger: lw, srv: srv}
}

func openStore(t *testing.T) *store.Store {
	t.Helper()
	st, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "gw.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st
}

// Loop requests against the mock until the daily cap trips, then check the
// rejection, the ledger, and that a restarted gateway still rejects.
func TestBudgetCapTripsAndSurvivesRestart(t *testing.T) {
	st := openStore(t)
	mock := &mockupstream.Server{}
	e := newBudgetEnv(t, mock, st)

	var spent float64
	served := 0
	var rejected *http.Response
	for range 100 {
		resp := e.post(t, cappedKey, routeBody("pricey", "hello", false))
		body := readAll(t, resp.Body)
		c := e.call(t)
		if resp.StatusCode == http.StatusPaymentRequired {
			rejected = resp
			if code := errorCode(t, body); code != "budget_exceeded" {
				t.Errorf("error code = %q, want budget_exceeded", code)
			}
			if c.Result.Target.Provider != "" || len(c.Result.Attempts) != 0 {
				t.Errorf("rejected request reached the router: %+v", c.Result)
			}
			break
		}
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status = %d: %s", resp.StatusCode, body)
		}
		if spent >= capUSD {
			t.Fatalf("request accepted with %.6f spent of a %.2f cap", spent, capUSD)
		}
		cost := c.Result.CostUSD()
		if cost <= 0 {
			t.Fatalf("request cost = %v; test needs a priced route", cost)
		}
		spent += cost
		served++
	}
	if rejected == nil {
		t.Fatalf("cap never tripped after %d requests (%.6f spent)", served, spent)
	}
	if spent < capUSD {
		t.Errorf("rejected at %.6f spent, below the %.2f cap", spent, capUSD)
	}
	if mock.Calls() != served {
		t.Errorf("upstream calls = %d, want %d (none for the rejected request)", mock.Calls(), served)
	}
	wantReset := budget.DayStart(time.Now()).AddDate(0, 0, 1).Format(time.RFC3339)
	if got := rejected.Header.Get("X-Gateway-Budget-Reset"); got != wantReset {
		t.Errorf("X-Gateway-Budget-Reset = %q, want %q", got, wantReset)
	}

	// Another key is unaffected.
	if resp := e.post(t, uncappedKey, routeBody("pricey", "hello", false)); resp.StatusCode != http.StatusOK {
		t.Errorf("uncapped key status = %d", resp.StatusCode)
	}
	e.call(t)

	// Every request is in the ledger once the writer has drained.
	e.ledger.Close()
	var rows, rejectedRows int
	var ledgerSpend float64
	if err := st.Reader.QueryRow(`SELECT COUNT(*), COALESCE(SUM(cost_usd), 0) FROM request_logs WHERE key_name = 'capped'`).
		Scan(&rows, &ledgerSpend); err != nil {
		t.Fatal(err)
	}
	if err := st.Reader.QueryRow(`SELECT COUNT(*) FROM request_logs
		WHERE key_name = 'capped' AND status_code = 402 AND cost_usd = 0 AND error_code = 'budget_exceeded' AND alias = 'pricey'`).
		Scan(&rejectedRows); err != nil {
		t.Fatal(err)
	}
	if rows != served+1 || rejectedRows != 1 || config.RoundUSD(ledgerSpend) != config.RoundUSD(spent) {
		t.Errorf("ledger: %d rows (%d rejected), %.6f USD; want %d rows (1 rejected), %.6f USD",
			rows, rejectedRows, ledgerSpend, served+1, spent)
	}

	// Restart: a new gateway on the same database still rejects the key.
	restarted := newBudgetEnv(t, mock, st)
	resp := restarted.post(t, cappedKey, routeBody("pricey", "hello", false))
	if resp.StatusCode != http.StatusPaymentRequired {
		t.Errorf("after restart status = %d, want 402", resp.StatusCode)
	}
	restarted.call(t)
	if mock.Calls() != served+1 {
		t.Errorf("upstream calls after restart = %d, want %d", mock.Calls(), served+1)
	}
}

// Requests that fail before a key is known are still logged, with no key.
func TestLedgerRecordsRejectedAuth(t *testing.T) {
	st := openStore(t)
	e := newBudgetEnv(t, &mockupstream.Server{}, st)
	resp := e.post(t, "sk-gw-nope", routeBody("pricey", "hello", false))
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	e.call(t)
	e.ledger.Close()
	var key, code string
	var status int
	var cost float64
	if err := st.Reader.QueryRow(`SELECT key_name, status_code, error_code, cost_usd FROM request_logs`).
		Scan(&key, &status, &code, &cost); err != nil {
		t.Fatal(err)
	}
	if key != "" || status != 401 || code != "invalid_api_key" || cost != 0 {
		t.Errorf("row = key %q status %d code %q cost %v", key, status, code, cost)
	}
}

// Drain waits for a running request to finish and record its ledger entry.
func TestDrainWaitsForInFlightRequests(t *testing.T) {
	st := openStore(t)
	mock := &mockupstream.Server{ChunkInterval: 150 * time.Millisecond}
	e := newBudgetEnv(t, mock, st)

	done := make(chan int)
	go func() {
		req, _ := http.NewRequest(http.MethodPost, e.gw.URL+"/v1/chat/completions",
			strings.NewReader(routeBody("pricey", "one two three four", true)))
		req.Header.Set("Authorization", "Bearer "+uncappedKey)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			done <- 0
			return
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		done <- resp.StatusCode
	}()
	for mock.Calls() == 0 {
		time.Sleep(5 * time.Millisecond)
	}

	short, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if err := e.srv.Drain(short); err == nil {
		t.Fatal("Drain returned while a stream was still running")
	}
	long, cancel2 := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel2()
	if err := e.srv.Drain(long); err != nil {
		t.Fatal(err)
	}
	// The observer runs after the ledger entry is recorded, so it has fired.
	select {
	case c := <-e.calls:
		if c.Status != http.StatusOK || !c.Result.Committed {
			t.Errorf("drained call status %d committed %v", c.Status, c.Result.Committed)
		}
	default:
		t.Error("Drain returned before the request finished")
	}
	if code := <-done; code != http.StatusOK {
		t.Errorf("client status = %d", code)
	}
}
