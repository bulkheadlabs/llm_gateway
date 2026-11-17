## ADDED Requirements

### Requirement: Protected Admin Dashboard
The gateway SHALL serve an HTML dashboard at `GET /admin` protected by HTTP Basic Auth using
`server.admin_user` and `server.admin_password`, compared in constant time.

#### Scenario: Unauthenticated access
- **WHEN** a client requests `/admin` without valid credentials
- **THEN** the gateway responds `401` with a `WWW-Authenticate: Basic` header

#### Scenario: Authenticated access
- **WHEN** a client requests `/admin` with the configured credentials
- **THEN** the gateway responds `200` with the dashboard HTML

#### Scenario: Default password warning
- **WHEN** the gateway starts with `admin_password: "changeme"`
- **THEN** it logs a warning that the default admin password is in use

### Requirement: Self-Contained Assets
The dashboard SHALL be rendered from templates and styles embedded in the binary and MUST NOT load
any external scripts, styles, or fonts.

#### Scenario: Offline rendering
- **WHEN** the dashboard is opened on a machine without internet access
- **THEN** it renders completely, and its responses carry `Content-Security-Policy: default-src 'self'`

### Requirement: Usage and Savings Metrics
For a selected time range (`today`, `7d`, `30d`; default `today`), the dashboard SHALL show total
requests, cache hit rate, USD spent, estimated USD saved by caching, total PII redactions, and
failover count; token usage and spend per virtual key (with budget consumption against its caps);
token usage and spend per upstream provider and model; and the 50 most recent failover events.

#### Scenario: Cache savings shown
- **WHEN** today's ledger has 100 requests of which 40 were cache hits saving 0.12 USD
- **THEN** the dashboard shows 100 requests, a 40% hit rate, and 0.12 USD saved

#### Scenario: Budget consumption per key
- **WHEN** `support-bot-prod` has spent 3.75 USD today with `max_daily_usd: 5.00`
- **THEN** its row shows 3.75 / 5.00 (75%)

#### Scenario: Failover log
- **WHEN** a request failed over from `groq` to `openai` due to a `429`
- **THEN** the failover log lists the time, key, alias, `groq → openai`, and reason `429`

### Requirement: Stats JSON Endpoint
The gateway SHALL expose `GET /admin/api/stats?range=<range>` behind the same Basic Auth,
returning the dashboard metrics as JSON.

#### Scenario: JSON stats
- **WHEN** an authenticated client calls `/admin/api/stats?range=7d`
- **THEN** it receives `200` JSON containing totals, per-key, per-model, and failover sections for the last 7 days
