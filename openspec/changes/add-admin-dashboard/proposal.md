# Change: Add embedded admin usage & savings dashboard

## Why
Operators need to see spend, cache savings, redactions, and failovers at a glance without
deploying a separate monitoring stack. Milestone 3 of the plan.

## What Changes
- `GET /admin` HTML dashboard rendered with `html/template`, assets embedded via `embed`, no
  external CDN or JS frameworks.
- HTTP Basic Auth using `server.admin_user` / `server.admin_password` (constant-time compare);
  warning logged when the default `changeme` password is used.
- Metrics over a selectable time range (today / 7 days / 30 days): total requests, cache hit rate,
  USD saved, token usage and spend by virtual key and by upstream model, PII redaction count,
  failover log, budget consumption per key.
- `GET /admin/api/stats` JSON endpoint backing the page.

## Impact
- Affected specs: `admin-dashboard` (new)
- Affected code: `internal/admin` (handler, templates, embedded CSS), ledger query helpers
- Depends on: `add-usage-ledger-and-budgets`; shows cache/PII/failover data from
  `add-response-cache`, `add-pii-redaction`, `add-provider-failover`
