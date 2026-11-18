## 1. Store (`internal/store`)
- [x] 1.1 Add `modernc.org/sqlite`; open writer DB (`MaxOpenConns=1`) and reader pool
- [x] 1.2 PRAGMAs: `journal_mode=WAL`, `synchronous=NORMAL`, `busy_timeout=5000`, `foreign_keys=ON`
- [x] 1.3 Embedded migrations + `schema_migrations` table; migration `001_request_logs.sql` with indexes
- [x] 1.4 Tests on a temp-dir database (migrations idempotent, WAL enabled)

## 2. Cost & ledger (`internal/ledger`)
- [x] 2.1 Cost from per-1M prices (`config.Target.CostUSD`) rounded to 6 decimals, with tests
- [x] 2.2 `LedgerEntry` type populated from the `Call` (tokens, cost, cache, redactions, attempts, errors)
- [x] 2.3 Async writer: buffered channel, batched transactional inserts (100 rows / 250 ms), synchronous fallback when full
- [x] 2.4 Drain on graceful shutdown; test that no entries are lost on shutdown
- [x] 2.5 Ledger rows written for every outcome: success, upstream error, auth/budget rejections (cost 0)
- [x] 2.6 Query helpers: spend by key/model, totals for a time range (used by dashboard)

## 3. Budget guard
- [x] 3.1 Add optional `max_monthly_usd` to virtual key config (0/absent = unlimited); validate non-negative
- [x] 3.2 In-memory per-key day/month counters seeded from `request_logs` at startup
- [x] 3.3 Update counters after each completed request; roll windows at UTC day/month boundary
- [x] 3.4 Pre-flight check: reject with `402` `budget_exceeded`, `X-Gateway-Budget-Reset` header, no upstream call
- [x] 3.5 Tests: under cap passes, at/over daily cap rejected, monthly cap rejected, rollover resets, restart reseeds from ledger
- [x] 3.6 Integration test: loop requests against mock upstream until the cap trips
