## ADDED Requirements

### Requirement: Pre-Flight Spend Cap Check
Before any upstream call or cache lookup, the gateway SHALL reject a request when the virtual
key's accumulated spend for the current UTC day has reached `max_daily_usd`, or for the current
UTC month has reached `max_monthly_usd`. An absent or zero cap SHALL mean unlimited.

#### Scenario: Daily cap reached
- **WHEN** `support-bot-prod` (`max_daily_usd: 5.00`) has spent 5.00 USD today and sends another request
- **THEN** the gateway responds `402` with error code `budget_exceeded` and makes no upstream call

#### Scenario: Under cap
- **WHEN** the same key has spent 4.99 USD today
- **THEN** the request proceeds normally

#### Scenario: Monthly cap reached
- **WHEN** a key with `max_monthly_usd: 50` has spent 50 USD this UTC month
- **THEN** the gateway responds `402` with error code `budget_exceeded`

### Requirement: Budget Reset Information
Budget rejections SHALL include an `X-Gateway-Budget-Reset` header giving the RFC 3339 UTC time at
which the exhausted window resets, and an error message naming the exceeded window.

#### Scenario: Daily reset header
- **WHEN** a request is rejected for the daily cap at 2026-11-17T15:00Z
- **THEN** the response carries `X-Gateway-Budget-Reset: 2026-11-18T00:00:00Z`

### Requirement: Spend Window Rollover
Spend windows SHALL reset at UTC midnight (daily) and at 00:00 UTC on the first day of the month
(monthly).

#### Scenario: New day restores access
- **WHEN** a key exhausted its daily cap yesterday and has no spend today
- **THEN** its requests are accepted again

### Requirement: Spend Survives Restart
The gateway SHALL restore each key's current-day and current-month spend from the ledger at startup.

#### Scenario: Restart does not reset budget
- **WHEN** a key has spent 5.00 USD today and the gateway restarts
- **THEN** the key's next request is still rejected with `402`
