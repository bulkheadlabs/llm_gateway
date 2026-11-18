# Change: Add ordered multi-provider failover

## Why
Single-provider setups fail during rate-limit spikes and upstream outages. Model routes already
declare ordered fallbacks; the gateway must use them automatically. Milestone 2 of the plan.

## What Changes
- Ordered attempt across a route's `primary` then `fallbacks` on upstream `429`, `500`, `502`,
  `503`, connect timeout, or first-byte timeout.
- No failover on other `4xx` (client errors are returned as-is) and no failover once response bytes
  have been sent to the client.
- Per-attempt `model` rewrite and credential injection; final serving target reported in headers.
- Failover attempts recorded on the `Call` for the ledger/dashboard.
- Gateway returns `502`/`503`/`504` with an OpenAI error envelope when all targets fail.

## Impact
- Affected specs: `provider-failover` (new), `gateway-config` (`connect_timeout_seconds`)
- Affected code: `internal/router`, `internal/gateway`, `internal/config`
- Depends on: `add-gateway-foundation`
