## 1. Auth & routing
- [ ] 1.1 Basic Auth middleware for `/admin` and `/admin/*` with `subtle.ConstantTimeCompare`; `401` + `WWW-Authenticate`
- [ ] 1.2 Startup warning when `admin_password` is `changeme` or empty
- [ ] 1.3 Security headers: `Content-Security-Policy: default-src 'self'`, `X-Frame-Options: DENY`, `Cache-Control: no-store`

## 2. Queries (`internal/ledger`)
- [ ] 2.1 Totals for range: requests, cache hits, hit rate, cost, saved USD, redactions, failovers, errors
- [ ] 2.2 Group by virtual key: requests, tokens, cost, budget used vs `max_daily_usd`/`max_monthly_usd`
- [ ] 2.3 Group by upstream provider/model: requests, tokens, cost
- [ ] 2.4 Recent failover events (last 50): time, key, alias, from → to, reason
- [ ] 2.5 Tests against a seeded temp database

## 3. UI (`internal/admin`)
- [ ] 3.1 `templates/dashboard.html` + embedded CSS; KPI tiles, two tables, failover log
- [ ] 3.2 Range selector (`?range=today|7d|30d`, default today)
- [ ] 3.3 `GET /admin/api/stats?range=` JSON with the same data
- [ ] 3.4 Auto-refresh every 10 s via a small inline script calling the JSON endpoint (works without JS too)
- [ ] 3.5 Handler tests: unauthorized → 401, authorized → 200 with expected numbers, JSON shape
