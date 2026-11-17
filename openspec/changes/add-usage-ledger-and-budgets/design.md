## Context
The ledger is on the hot path of every request but must not add latency; the budget check must be
fast and correct enough to stop runaway loops. SQLite in WAL mode with one writer is the plan's chosen store.

## Goals / Non-Goals
- Goals: zero added latency from ledger writes; durable spend history; caps enforced pre-flight.
- Non-Goals: exact-to-the-cent enforcement under heavy concurrency; multi-instance shared budgets;
  per-request token caps; editing budgets at runtime.

## Decisions
- **Single writer goroutine + buffered channel.** Handlers enqueue a `LedgerEntry`; a writer
  goroutine batches inserts (flush every 100 rows or 250 ms, whichever first) in a transaction.
  A separate read-only `*sql.DB` pool serves dashboard and seed queries. On shutdown the channel is
  drained before exit. If the channel is full, the entry is written synchronously rather than
  dropped (accounting must not silently lose spend).
- **Schema (`request_logs`)**: `id`, `ts` (unix ms, UTC), `request_id`, `key_name`, `alias`,
  `provider`, `upstream_model`, `status_code`, `stream`, `prompt_tokens`, `completion_tokens`,
  `estimated`, `cost_usd`, `cache_status` (`HIT`/`MISS`/`BYPASS`), `saved_usd`, `latency_ms`,
  `redactions`, `attempts`, `failover_from`, `error_code`. Indexes on `(key_name, ts)` and `(ts)`.
  No prompt or completion text columns.
- **Money as float64 USD with 6-decimal rounding** at write time — adequate for a PoC dashboard;
  documented limitation.
- **In-memory spend counters for the guard.** On startup, seed per-key day and month totals from
  `request_logs` for the current UTC day/month. After each request completes, add its cost to the
  counters. Windows roll over at UTC midnight / first of month. The guard reads counters under a
  mutex — no DB query on the hot path.
- **Status `402 Payment Required` with code `budget_exceeded`.** The plan allows 429 or 402. 402 is
  chosen because OpenAI SDKs automatically retry `429`, which would hammer the gateway with requests
  that can never succeed until the window resets. The response includes `X-Gateway-Budget-Reset`
  (RFC 3339 time of the window reset).
- **Overshoot is bounded, not prevented.** The check runs before the request, and cost is known only
  after it completes, so concurrent in-flight requests can push spend slightly above the cap.
  Accepted for the PoC.

## Risks / Trade-offs
- Writer backlog under very high RPS → batch inserts and WAL keep throughput high; synchronous
  fallback bounds memory.
- Clock skew across restarts → counters reseed from the ledger on startup.

## Migration Plan
Migrations are embedded SQL files applied in order at startup and tracked in `schema_migrations`.
