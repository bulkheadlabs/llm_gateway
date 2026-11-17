# Change: Add exact-match response cache

## Why
Identical deterministic prompts (classifications, extractions) are often sent repeatedly. Serving
them from a local cache returns in under a millisecond at zero cost. Milestone 3 of the plan.

## What Changes
- SHA-256 cache key over the virtual key, model alias, temperature, `response_format`, and
  canonicalized (post-redaction) messages.
- Cache eligibility: non-streaming requests with `temperature == 0`; others bypass.
- SQLite `response_cache` table with per-key TTL (`cache_ttl_seconds`), plus a small in-memory LRU
  front for hot entries.
- `X-Gateway-Cache: HIT|MISS|BYPASS` header; avoided USD recorded in the ledger on hits.
- Periodic expiry sweep.

## Impact
- Affected specs: `response-cache` (new)
- Affected code: `internal/cache`, pipeline cache stage, `internal/store` migration `002_response_cache.sql`
- Depends on: `add-gateway-foundation`, `add-usage-ledger-and-budgets` (shared store + saved USD in ledger)
