package budget_test

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/velocebackend/llm_gateway/internal/budget"
	"github.com/velocebackend/llm_gateway/internal/config"
	"github.com/velocebackend/llm_gateway/internal/ledger"
	"github.com/velocebackend/llm_gateway/internal/store"
)

type clock struct{ t time.Time }

func (c *clock) now() time.Time { return c.t }

func at(s string) time.Time {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		panic(err)
	}
	return t
}

var daily = &config.VirtualKey{Name: "support-bot-prod", MaxDailyUSD: 5}

func TestUnderCapPasses(t *testing.T) {
	c := &clock{at("2026-11-17T15:00:00Z")}
	g := budget.NewGuard(c.now)
	g.Add(daily.Name, 4.99, c.t)
	if ex, over := g.Check(daily); over {
		t.Errorf("rejected at 4.99 of 5: %+v", ex)
	}
}

func TestDailyCapRejects(t *testing.T) {
	c := &clock{at("2026-11-17T15:00:00Z")}
	g := budget.NewGuard(c.now)
	// Many small additions must still reach the cap exactly (no float drift).
	for range 500 {
		g.Add(daily.Name, 0.01, c.t)
	}
	ex, over := g.Check(daily)
	if !over {
		t.Fatal("not rejected at 5.00 of 5")
	}
	if ex.Window != budget.Daily || !ex.Reset.Equal(at("2026-11-18T00:00:00Z")) {
		t.Errorf("exceeded = %+v, want daily resetting 2026-11-18T00:00Z", ex)
	}
	if _, over := g.Check(&config.VirtualKey{Name: "other", MaxDailyUSD: 5}); over {
		t.Error("another key's spend was counted")
	}
}

func TestMonthlyCapRejects(t *testing.T) {
	k := &config.VirtualKey{Name: "k", MaxMonthlyUSD: 50}
	c := &clock{at("2026-11-03T10:00:00Z")}
	g := budget.NewGuard(c.now)
	g.Add(k.Name, 30, c.t)
	c.t = at("2026-11-20T10:00:00Z")
	g.Add(k.Name, 20, c.t)
	ex, over := g.Check(k)
	if !over || ex.Window != budget.Monthly || !ex.Reset.Equal(at("2026-12-01T00:00:00Z")) {
		t.Errorf("Check = %+v, %v; want monthly resetting 2026-12-01", ex, over)
	}
}

func TestBothCapsReportMonthly(t *testing.T) {
	k := &config.VirtualKey{Name: "k", MaxDailyUSD: 1, MaxMonthlyUSD: 1}
	c := &clock{at("2026-11-17T15:00:00Z")}
	g := budget.NewGuard(c.now)
	g.Add(k.Name, 1, c.t)
	if ex, _ := g.Check(k); ex.Window != budget.Monthly {
		t.Errorf("window = %q, want monthly (its reset is the one that restores access)", ex.Window)
	}
}

func TestUnlimitedKey(t *testing.T) {
	k := &config.VirtualKey{Name: "k"}
	g := budget.NewGuard(nil)
	g.Add(k.Name, 1e9, time.Now())
	if _, over := g.Check(k); over {
		t.Error("key without caps rejected")
	}
}

func TestRollover(t *testing.T) {
	k := &config.VirtualKey{Name: "k", MaxDailyUSD: 5, MaxMonthlyUSD: 8}
	c := &clock{at("2026-11-30T23:00:00Z")}
	g := budget.NewGuard(c.now)
	g.Add(k.Name, 5, c.t)
	if _, over := g.Check(k); !over {
		t.Fatal("daily cap not enforced")
	}

	c.t = at("2026-12-01T00:00:01Z") // new day and new month
	if ex, over := g.Check(k); over {
		t.Fatalf("still rejected after rollover: %+v", ex)
	}
	if d, m := g.Spent(k.Name); d != 0 || m != 0 {
		t.Errorf("spent after rollover = %v/%v, want 0/0", d, m)
	}

	// A request that started before midnight and finished after it counts
	// toward neither new window, as the ledger (stamped with start time)
	// would be read back.
	g.Add(k.Name, 3, at("2026-11-30T23:59:59Z"))
	if d, m := g.Spent(k.Name); d != 0 || m != 0 {
		t.Errorf("late spend counted in new window: %v/%v", d, m)
	}

	c.t = at("2026-12-02T09:00:00Z") // new day, same month
	g.Add(k.Name, 5, c.t)
	c.t = at("2026-12-03T09:00:00Z")
	g.Add(k.Name, 3, c.t)
	ex, over := g.Check(k)
	if !over || ex.Window != budget.Monthly {
		t.Errorf("monthly spend not kept across days: %+v %v", ex, over)
	}
}

// Spend Survives Restart: a new guard seeded from the ledger sees today's
// and this month's spend.
func TestSeedFromLedger(t *testing.T) {
	ctx := context.Background()
	s, err := store.Open(ctx, filepath.Join(t.TempDir(), "gw.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	w := ledger.NewWriter(s.Writer)
	now := at("2026-11-17T15:00:00Z")
	for _, e := range []ledger.Entry{
		{Time: now.Add(-time.Hour), RequestID: "1", KeyName: daily.Name, Status: 200, CostUSD: 3},
		{Time: now.Add(-2 * time.Hour), RequestID: "2", KeyName: daily.Name, Status: 200, CostUSD: 2},
		{Time: now.AddDate(0, 0, -3), RequestID: "3", KeyName: daily.Name, Status: 200, CostUSD: 10},
		{Time: now.AddDate(0, -1, 0), RequestID: "4", KeyName: daily.Name, Status: 200, CostUSD: 100},
		{Time: now, RequestID: "5", KeyName: "other", Status: 200, CostUSD: 1},
	} {
		w.Record(e)
	}
	w.Close()

	g := budget.NewGuard(func() time.Time { return now })
	if err := g.Seed(ctx, s.Reader); err != nil {
		t.Fatal(err)
	}
	if d, m := g.Spent(daily.Name); d != 5 || m != 15 {
		t.Errorf("seeded spend = %v/%v, want 5/15", d, m)
	}
	if _, over := g.Check(daily); !over {
		t.Error("key at its daily cap before restart is accepted after it")
	}
}

// A clock stepping back across midnight must not restart the windows and
// forget the spend.
func TestClockSteppingBackKeepsSpend(t *testing.T) {
	c := &clock{at("2026-12-01T00:00:02Z")}
	g := budget.NewGuard(c.now)
	g.Add(daily.Name, 5, c.t)

	c.t = at("2026-11-30T23:59:58Z") // stepped back into the previous day and month
	if _, over := g.Check(daily); !over {
		t.Error("spend forgotten after the clock stepped back")
	}
	c.t = at("2026-12-01T00:00:05Z") // and forward again
	if _, over := g.Check(daily); !over {
		t.Error("spend forgotten after the clock came back")
	}
	if d, m := g.Spent(daily.Name); d != 5 || m != 5 {
		t.Errorf("spent = %v/%v, want 5/5", d, m)
	}
}
