# Change: Add SQLite cost ledger and hard budget caps

## Why
Unpredictable token spend is the first operational pain point. Every request needs a durable cost
record, and each virtual key needs hard daily/monthly USD caps enforced before any upstream spend
happens. Milestone 3 of the plan.

## What Changes
- Embedded pure-Go SQLite store (`modernc.org/sqlite`, WAL, single writer connection) with schema
  migrations; shared by the ledger and the response cache.
- Asynchronous `request_logs` ledger: key, alias, provider, upstream model, tokens, USD cost,
  latency, status, cache status, avoided cost, redaction count, failover attempts, estimated flag.
- USD cost computation from route per-1M input/output prices.
- Pre-flight budget guard rejecting requests with `402` once `max_daily_usd` or `max_monthly_usd`
  is reached (UTC windows), backed by an in-memory spend counter seeded from the ledger.

## Impact
- Affected specs: `usage-ledger` (new), `budget-enforcement` (new)
- Affected code: `internal/store`, `internal/ledger`, budget stage in the pipeline, `internal/config`
  (`max_monthly_usd`)
- Depends on: `add-gateway-foundation`. Consumes data from `add-pii-redaction` and
  `add-provider-failover` when present.
