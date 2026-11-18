package ledger_test

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/velocebackend/llm_gateway/internal/ledger"
	"github.com/velocebackend/llm_gateway/internal/store"
)

func openStore(t *testing.T) *store.Store {
	t.Helper()
	s, err := store.Open(context.Background(), filepath.Join(t.TempDir(), "gw.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func count(t *testing.T, db *sql.DB) int {
	t.Helper()
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM request_logs`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func entry(i int, key string, cost float64, at time.Time) ledger.Entry {
	return ledger.Entry{
		Time: at, RequestID: fmt.Sprintf("req_%d", i), KeyName: key, Alias: "fast",
		Provider: "groq", UpstreamModel: "llama", Status: 200, PromptTokens: 10, CompletionTokens: 5,
		CostUSD: cost, Latency: 12 * time.Millisecond, Attempts: 1,
	}
}

func TestWriterRoundTrip(t *testing.T) {
	s := openStore(t)
	w := ledger.NewWriter(s.Writer)
	at := time.Date(2026, 11, 17, 15, 0, 0, 0, time.UTC)
	w.Record(ledger.Entry{
		Time: at, RequestID: "req_1", KeyName: "support-bot-prod", Alias: "fast-classifier",
		Provider: "openai", UpstreamModel: "gpt-4o-mini", Status: 200, Stream: true,
		PromptTokens: 1000, CompletionTokens: 200, Estimated: true, CostUSD: 0.00027,
		Latency: 1500 * time.Millisecond, Redactions: 2, Attempts: 2, FailoverFrom: "groq",
	})
	w.Close()

	var (
		ts                             int64
		key, alias, prov, model, cache string
		failover, code                 string
		status, prompt, compl, lat     int
		redact, attempts               int
		stream, estimated              bool
		cost, saved                    float64
	)
	err := s.Reader.QueryRow(`SELECT ts, key_name, alias, provider, upstream_model, status_code, stream,
		prompt_tokens, completion_tokens, estimated, cost_usd, cache_status, saved_usd, latency_ms,
		redactions, attempts, failover_from, error_code FROM request_logs WHERE request_id = 'req_1'`).
		Scan(&ts, &key, &alias, &prov, &model, &status, &stream, &prompt, &compl, &estimated, &cost,
			&cache, &saved, &lat, &redact, &attempts, &failover, &code)
	if err != nil {
		t.Fatal(err)
	}
	if ts != at.UnixMilli() || key != "support-bot-prod" || alias != "fast-classifier" || prov != "openai" ||
		model != "gpt-4o-mini" || status != 200 || !stream || prompt != 1000 || compl != 200 || !estimated ||
		cost != 0.00027 || cache != ledger.CacheBypass || saved != 0 || lat != 1500 || redact != 2 ||
		attempts != 2 || failover != "groq" || code != "" {
		t.Errorf("row = ts %d key %q alias %q provider %q model %q status %d stream %v tokens %d/%d est %v cost %v cache %q saved %v latency %d redactions %d attempts %d failover %q code %q",
			ts, key, alias, prov, model, status, stream, prompt, compl, estimated, cost, cache, saved, lat, redact, attempts, failover, code)
	}
}

// Entries still queued when Close is called are all written before it returns.
func TestCloseFlushesQueuedEntries(t *testing.T) {
	s := openStore(t)
	// A long interval and big batch keep everything queued until Close.
	w := ledger.NewWriter(s.Writer, ledger.WithBatch(1000, time.Hour))
	now := time.Now()
	for i := range 50 {
		w.Record(entry(i, "k", 0.01, now))
	}
	if n := count(t, s.Reader); n != 0 {
		t.Fatalf("%d rows written before Close; test expects them queued", n)
	}
	w.Close()
	if n := count(t, s.Reader); n != 50 {
		t.Errorf("rows after Close = %d, want 50", n)
	}
}

func TestBatchesFlushBySizeAndInterval(t *testing.T) {
	s := openStore(t)
	w := ledger.NewWriter(s.Writer, ledger.WithBatch(10, 50*time.Millisecond))
	defer w.Close()
	now := time.Now()
	for i := range 23 {
		w.Record(entry(i, "k", 0, now))
	}
	deadline := time.Now().Add(3 * time.Second)
	for count(t, s.Reader) != 23 {
		if time.Now().After(deadline) {
			t.Fatalf("rows = %d, want 23 after the flush interval", count(t, s.Reader))
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// With a tiny queue, concurrent records overflow it; none may be lost.
func TestFullQueueWritesSynchronously(t *testing.T) {
	s := openStore(t)
	w := ledger.NewWriter(s.Writer, ledger.WithQueueSize(1), ledger.WithBatch(100, time.Hour))
	var wg sync.WaitGroup
	now := time.Now()
	for g := range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range 25 {
				w.Record(entry(g*100+i, "k", 0.001, now))
			}
		}()
	}
	wg.Wait()
	w.Close()
	if n := count(t, s.Reader); n != 200 {
		t.Errorf("rows = %d, want 200", n)
	}
}

func TestRecordAfterCloseIsWritten(t *testing.T) {
	s := openStore(t)
	w := ledger.NewWriter(s.Writer)
	w.Close()
	w.Record(entry(1, "k", 0, time.Now()))
	w.Close() // idempotent
	if n := count(t, s.Reader); n != 1 {
		t.Errorf("rows = %d, want 1", n)
	}
}

func TestSpendQueries(t *testing.T) {
	s := openStore(t)
	w := ledger.NewWriter(s.Writer)
	day := time.Date(2026, 11, 17, 0, 0, 0, 0, time.UTC)
	rows := []ledger.Entry{
		entry(1, "a", 0.10, day.Add(time.Hour)),
		entry(2, "a", 0.20, day.Add(2*time.Hour)),
		entry(3, "b", 0.50, day.Add(3*time.Hour)),
		entry(4, "a", 9.00, day.Add(-time.Hour)), // previous day
		entry(5, "", 0, day.Add(4*time.Hour)),    // unrecognised key
	}
	rows[2].Alias = "smart"
	rows[2].SavedUSD = 0.05
	for _, e := range rows {
		w.Record(e)
	}
	w.Close()
	ctx := context.Background()
	to := day.AddDate(0, 0, 1)

	byKey, err := ledger.SpendByKey(ctx, s.Reader, day, to)
	if err != nil {
		t.Fatal(err)
	}
	if len(byKey) != 2 || byKey[0].Name != "b" || byKey[0].CostUSD != 0.5 ||
		byKey[1].Name != "a" || byKey[1].CostUSD != 0.3 || byKey[1].Requests != 2 || byKey[1].PromptTokens != 20 {
		t.Errorf("SpendByKey = %+v", byKey)
	}

	byModel, err := ledger.SpendByModel(ctx, s.Reader, day, to)
	if err != nil {
		t.Fatal(err)
	}
	if len(byModel) != 2 || byModel[0].Name != "smart" || byModel[0].SavedUSD != 0.05 ||
		byModel[1].Name != "fast" || byModel[1].Requests != 3 {
		t.Errorf("SpendByModel = %+v", byModel)
	}

	tot, err := ledger.Totals(ctx, s.Reader, day, to)
	if err != nil {
		t.Fatal(err)
	}
	if tot.Requests != 4 || tot.CostUSD != 0.8 || tot.CompletionTokens != 20 {
		t.Errorf("Totals = %+v", tot)
	}
}

// Non-positive options keep the defaults instead of panicking the writer.
func TestNonPositiveOptionsKeepDefaults(t *testing.T) {
	s := openStore(t)
	w := ledger.NewWriter(s.Writer, ledger.WithBatch(0, 0), ledger.WithQueueSize(-1))
	w.Record(entry(1, "k", 0, time.Now()))
	w.Close()
	if n := count(t, s.Reader); n != 1 {
		t.Errorf("rows = %d, want 1", n)
	}
}
