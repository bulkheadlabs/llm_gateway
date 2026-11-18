package ledger

import (
	"context"
	"database/sql"
	"time"

	"github.com/velocebackend/llm_gateway/internal/config"
)

// Spend aggregates ledger rows over a time range.
type Spend struct {
	Name             string // key name or model alias; empty for Totals
	Requests         int
	PromptTokens     int64
	CompletionTokens int64
	CostUSD          float64
	SavedUSD         float64
}

const spendColumns = `COUNT(*), COALESCE(SUM(prompt_tokens), 0), COALESCE(SUM(completion_tokens), 0),
	COALESCE(SUM(cost_usd), 0), COALESCE(SUM(saved_usd), 0)`

// SpendByKey returns spend per virtual key for rows with from <= ts < to,
// highest cost first. Rows with an unrecognised key are left out.
func SpendByKey(ctx context.Context, db *sql.DB, from, to time.Time) ([]Spend, error) {
	return spendBy(ctx, db, "key_name", from, to)
}

// SpendByModel returns spend per model alias for rows with from <= ts < to,
// highest cost first. Requests rejected before an alias was known are left out.
func SpendByModel(ctx context.Context, db *sql.DB, from, to time.Time) ([]Spend, error) {
	return spendBy(ctx, db, "alias", from, to)
}

// spendBy groups by column, which must be a fixed column name, never input.
func spendBy(ctx context.Context, db *sql.DB, column string, from, to time.Time) ([]Spend, error) {
	rows, err := db.QueryContext(ctx,
		`SELECT `+column+`, `+spendColumns+` FROM request_logs
		 WHERE ts >= ? AND ts < ? AND `+column+` != ''
		 GROUP BY `+column+` ORDER BY 5 DESC, 1`,
		from.UnixMilli(), to.UnixMilli())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Spend
	for rows.Next() {
		var s Spend
		if err := rows.Scan(&s.Name, &s.Requests, &s.PromptTokens, &s.CompletionTokens, &s.CostUSD, &s.SavedUSD); err != nil {
			return nil, err
		}
		s.CostUSD, s.SavedUSD = config.RoundUSD(s.CostUSD), config.RoundUSD(s.SavedUSD)
		out = append(out, s)
	}
	return out, rows.Err()
}

// Totals returns spend over all rows with from <= ts < to.
func Totals(ctx context.Context, db *sql.DB, from, to time.Time) (Spend, error) {
	var s Spend
	err := db.QueryRowContext(ctx,
		`SELECT `+spendColumns+` FROM request_logs WHERE ts >= ? AND ts < ?`,
		from.UnixMilli(), to.UnixMilli(),
	).Scan(&s.Requests, &s.PromptTokens, &s.CompletionTokens, &s.CostUSD, &s.SavedUSD)
	s.CostUSD, s.SavedUSD = config.RoundUSD(s.CostUSD), config.RoundUSD(s.SavedUSD)
	return s, err
}

// KeyWindowSpend is one key's spend in a day and in the month containing it.
type KeyWindowSpend struct {
	Name     string
	DayUSD   float64
	MonthUSD float64
}

// SpendByKeyWindows returns each key's spend in the month starting at
// monthStart and in the day starting at dayStart (which lies in that month),
// reading the month's rows once.
func SpendByKeyWindows(ctx context.Context, db *sql.DB, monthStart, dayStart time.Time) ([]KeyWindowSpend, error) {
	rows, err := db.QueryContext(ctx,
		`SELECT key_name,
		        COALESCE(SUM(CASE WHEN ts >= ? AND ts < ? THEN cost_usd END), 0),
		        COALESCE(SUM(cost_usd), 0)
		 FROM request_logs
		 WHERE ts >= ? AND ts < ? AND key_name != ''
		 GROUP BY key_name`,
		dayStart.UnixMilli(), dayStart.AddDate(0, 0, 1).UnixMilli(),
		monthStart.UnixMilli(), monthStart.AddDate(0, 1, 0).UnixMilli())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []KeyWindowSpend
	for rows.Next() {
		var s KeyWindowSpend
		if err := rows.Scan(&s.Name, &s.DayUSD, &s.MonthUSD); err != nil {
			return nil, err
		}
		s.DayUSD, s.MonthUSD = config.RoundUSD(s.DayUSD), config.RoundUSD(s.MonthUSD)
		out = append(out, s)
	}
	return out, rows.Err()
}
