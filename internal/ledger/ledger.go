// Package ledger records one cost row per chat request in SQLite without
// slowing the request down, and answers spend queries over those rows.
package ledger

import (
	"context"
	"database/sql"
	"log/slog"
	"sync"
	"time"

	"github.com/velocebackend/llm_gateway/internal/config"
)

// Cache statuses.
const (
	CacheHit    = "HIT"
	CacheMiss   = "MISS"
	CacheBypass = "BYPASS"
)

// Entry is one request_logs row. It holds no prompt or completion text.
type Entry struct {
	Time             time.Time // request start
	RequestID        string
	KeyName          string // empty when the key was not recognised
	Alias            string
	Provider         string // target that served the response, if any
	UpstreamModel    string
	Status           int
	Stream           bool
	PromptTokens     int
	CompletionTokens int
	Estimated        bool
	CostUSD          float64
	CacheStatus      string // HIT, MISS or BYPASS; empty is stored as BYPASS
	SavedUSD         float64
	Latency          time.Duration
	Redactions       int
	Attempts         int
	FailoverFrom     string // provider of the first failed attempt when another one served
	ErrorCode        string
}

const insertSQL = `INSERT INTO request_logs (
	ts, request_id, key_name, alias, provider, upstream_model, status_code, stream,
	prompt_tokens, completion_tokens, estimated, cost_usd, cache_status, saved_usd,
	latency_ms, redactions, attempts, failover_from, error_code
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`

func (e Entry) args() []any {
	cache := e.CacheStatus
	if cache == "" {
		cache = CacheBypass
	}
	return []any{
		e.Time.UTC().UnixMilli(), e.RequestID, e.KeyName, e.Alias, e.Provider, e.UpstreamModel,
		e.Status, e.Stream, e.PromptTokens, e.CompletionTokens, e.Estimated,
		config.RoundUSD(e.CostUSD), cache, config.RoundUSD(e.SavedUSD), e.Latency.Milliseconds(),
		e.Redactions, e.Attempts, e.FailoverFrom, e.ErrorCode,
	}
}

// Writer defaults.
const (
	DefaultBatchSize     = 100
	DefaultFlushInterval = 250 * time.Millisecond
	DefaultQueueSize     = 4096
)

// Writer inserts entries from a single goroutine in batched transactions.
// Record never blocks on the database unless the queue is full, in which case
// the entry is written synchronously rather than dropped.
type Writer struct {
	db            *sql.DB
	log           *slog.Logger
	batchSize     int
	flushInterval time.Duration

	mu     sync.RWMutex // guards closed and sends on ch against Close
	closed bool
	ch     chan Entry
	done   chan struct{}
}

// WriterOption configures a Writer.
type WriterOption func(*Writer)

// WithBatch sets the batch size and the longest an entry waits in a batch.
// Non-positive values keep the defaults.
func WithBatch(size int, interval time.Duration) WriterOption {
	return func(w *Writer) {
		if size > 0 {
			w.batchSize = size
		}
		if interval > 0 {
			w.flushInterval = interval
		}
	}
}

// WithQueueSize sets how many entries can wait before Record writes
// synchronously. A negative n is treated as 0.
func WithQueueSize(n int) WriterOption {
	return func(w *Writer) { w.ch = make(chan Entry, max(n, 0)) }
}

// WithWriterLogger sets the logger for write failures.
func WithWriterLogger(l *slog.Logger) WriterOption { return func(w *Writer) { w.log = l } }

// NewWriter starts a writer on db, which should be the store's single
// writer connection.
func NewWriter(db *sql.DB, opts ...WriterOption) *Writer {
	w := &Writer{
		db:            db,
		log:           slog.Default(),
		batchSize:     DefaultBatchSize,
		flushInterval: DefaultFlushInterval,
		ch:            make(chan Entry, DefaultQueueSize),
		done:          make(chan struct{}),
	}
	for _, o := range opts {
		o(w)
	}
	go w.run()
	return w
}

// Record queues an entry. If the queue is full, or the writer is closed, it
// writes the entry before returning.
func (w *Writer) Record(e Entry) {
	w.mu.RLock()
	if !w.closed {
		select {
		case w.ch <- e:
			w.mu.RUnlock()
			return
		default:
		}
	}
	w.mu.RUnlock()
	w.flush([]Entry{e})
}

// Close stops accepting queued entries and waits until every queued entry
// has been written.
func (w *Writer) Close() {
	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		<-w.done
		return
	}
	w.closed = true
	close(w.ch)
	w.mu.Unlock()
	<-w.done
}

func (w *Writer) run() {
	defer close(w.done)
	batch := make([]Entry, 0, w.batchSize)
	tick := time.NewTicker(w.flushInterval)
	defer tick.Stop()
	for {
		select {
		case e, ok := <-w.ch:
			if !ok {
				w.flush(batch)
				return
			}
			batch = append(batch, e)
			if len(batch) >= w.batchSize {
				w.flush(batch)
				batch = batch[:0]
			}
		case <-tick.C:
			if len(batch) > 0 {
				w.flush(batch)
				batch = batch[:0]
			}
		}
	}
}

// flush inserts entries in one transaction. On failure each entry is retried
// on its own, so one bad row cannot lose the batch; rows that still fail are
// logged with everything but the error so the spend is not lost silently.
func (w *Writer) flush(entries []Entry) {
	if len(entries) == 0 {
		return
	}
	err := w.insert(entries)
	if err == nil {
		return
	}
	if len(entries) > 1 {
		for _, e := range entries {
			w.flush([]Entry{e})
		}
		return
	}
	e := entries[0]
	w.log.Error("ledger write failed",
		"error", err,
		"request_id", e.RequestID,
		"key", e.KeyName,
		"alias", e.Alias,
		"provider", e.Provider,
		"status", e.Status,
		"cost_usd", e.CostUSD,
	)
}

func (w *Writer) insert(entries []Entry) error {
	ctx := context.Background()
	tx, err := w.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	stmt, err := tx.PrepareContext(ctx, insertSQL)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for _, e := range entries {
		if _, err := stmt.ExecContext(ctx, e.args()...); err != nil {
			return err
		}
	}
	return tx.Commit()
}
