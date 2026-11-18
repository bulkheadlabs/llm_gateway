// Package budget enforces per-key daily and monthly USD caps from in-memory
// spend counters, so the check costs no database query.
package budget

import (
	"context"
	"database/sql"
	"fmt"
	"sync"
	"time"

	"github.com/velocebackend/llm_gateway/internal/config"
	"github.com/velocebackend/llm_gateway/internal/ledger"
)

// Window names.
const (
	Daily   = "daily"
	Monthly = "monthly"
)

// Exceeded describes an exhausted spend window.
type Exceeded struct {
	Window   string // Daily or Monthly
	LimitUSD float64
	SpentUSD float64
	Reset    time.Time // when the window starts over (UTC)
}

// Guard tracks each key's spend in the current UTC day and month.
type Guard struct {
	now func() time.Time

	mu         sync.Mutex
	dayStart   time.Time
	monthStart time.Time
	day        map[string]float64
	month      map[string]float64
}

// NewGuard returns a guard with no recorded spend. now defaults to time.Now.
func NewGuard(now func() time.Time) *Guard {
	if now == nil {
		now = time.Now
	}
	g := &Guard{now: now}
	g.roll(now())
	return g
}

// DayStart returns 00:00 UTC of t's day.
func DayStart(t time.Time) time.Time {
	y, m, d := t.UTC().Date()
	return time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
}

// MonthStart returns 00:00 UTC on the first of t's month.
func MonthStart(t time.Time) time.Time {
	y, m, _ := t.UTC().Date()
	return time.Date(y, m, 1, 0, 0, 0, 0, time.UTC)
}

// roll resets the counters of any window that t has moved past. Windows only
// move forward: if the clock steps back, the current windows and their spend
// are kept rather than restarted. Callers hold g.mu (or own g exclusively).
func (g *Guard) roll(t time.Time) {
	if d := DayStart(t); d.After(g.dayStart) {
		g.dayStart, g.day = d, map[string]float64{}
	}
	if m := MonthStart(t); m.After(g.monthStart) {
		g.monthStart, g.month = m, map[string]float64{}
	}
}

// Seed loads the current day's and month's spend per key from the ledger.
func (g *Guard) Seed(ctx context.Context, db *sql.DB) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.roll(g.now())
	spend, err := ledger.SpendByKeyWindows(ctx, db, g.monthStart, g.dayStart)
	if err != nil {
		return fmt.Errorf("seed spend: %w", err)
	}
	for _, s := range spend {
		g.day[s.Name], g.month[s.Name] = s.DayUSD, s.MonthUSD
	}
	return nil
}

// Add records spend for key by a request that started at at. Spend from a
// request that started in an earlier window does not count toward the
// current one, matching how the ledger is read back by Seed.
func (g *Guard) Add(key string, usd float64, at time.Time) {
	if usd <= 0 || key == "" {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	g.roll(g.now())
	if !at.Before(g.dayStart) {
		g.day[key] += usd
	}
	if !at.Before(g.monthStart) {
		g.month[key] += usd
	}
}

// Check reports whether k has used up a cap. When both are used up it
// returns the monthly window, whose reset is the one that restores access.
func (g *Guard) Check(k *config.VirtualKey) (Exceeded, bool) {
	if k.MaxDailyUSD <= 0 && k.MaxMonthlyUSD <= 0 {
		return Exceeded{}, false
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	g.roll(g.now())
	if k.MaxMonthlyUSD > 0 {
		if spent := g.month[k.Name]; config.RoundUSD(spent) >= k.MaxMonthlyUSD {
			return Exceeded{Window: Monthly, LimitUSD: k.MaxMonthlyUSD, SpentUSD: spent, Reset: g.monthStart.AddDate(0, 1, 0)}, true
		}
	}
	if k.MaxDailyUSD > 0 {
		if spent := g.day[k.Name]; config.RoundUSD(spent) >= k.MaxDailyUSD {
			return Exceeded{Window: Daily, LimitUSD: k.MaxDailyUSD, SpentUSD: spent, Reset: g.dayStart.AddDate(0, 0, 1)}, true
		}
	}
	return Exceeded{}, false
}

// Spent returns k's spend in the current day and month.
func (g *Guard) Spent(key string) (day, month float64) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.roll(g.now())
	return g.day[key], g.month[key]
}
