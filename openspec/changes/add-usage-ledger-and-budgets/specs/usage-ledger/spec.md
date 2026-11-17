## ADDED Requirements

### Requirement: Embedded SQLite Storage
The gateway SHALL persist data in a single SQLite database file at `server.db_path` using a
pure-Go driver, WAL journal mode, and a single writer connection, applying embedded schema
migrations at startup.

#### Scenario: First start creates database
- **WHEN** the gateway starts and `server.db_path` does not exist
- **THEN** the database file is created, migrations are applied, and WAL mode is enabled

#### Scenario: Restart is idempotent
- **WHEN** the gateway restarts against an existing database
- **THEN** already-applied migrations are not re-run and existing ledger rows are preserved

### Requirement: Per-Request Cost Ledger
The gateway SHALL record one ledger row per `/v1/chat/completions` request containing timestamp,
request ID, virtual key name, model alias, serving provider and upstream model, HTTP status,
stream flag, prompt and completion tokens, estimated flag, USD cost, cache status, avoided USD,
latency, redaction count, and failover attempt count.

#### Scenario: Successful request logged
- **WHEN** a request through `support-bot-prod` completes with 1,000 input and 200 output tokens on a route priced 0.15/0.60 per 1M
- **THEN** a ledger row is stored with `cost_usd` 0.00027 and the request's key, alias, provider, and latency

#### Scenario: Rejected request logged
- **WHEN** a request is rejected by the budget guard
- **THEN** a ledger row is stored with status `402`, cost 0, and error code `budget_exceeded`

### Requirement: Cost Calculation
The gateway SHALL compute request cost as
`prompt_tokens × input_cost_per_1m / 1e6 + completion_tokens × output_cost_per_1m / 1e6`
using the prices of the target that served the request, rounded to 6 decimal places.

#### Scenario: Free local model
- **WHEN** a request is served by `local_ollama` priced 0.00/0.00
- **THEN** its `cost_usd` is 0

### Requirement: Non-Blocking Ledger Writes
Ledger writes SHALL NOT block the client response; entries SHALL be written asynchronously in
batches, and pending entries SHALL be flushed before the process exits on graceful shutdown.
Ledger entries MUST NOT be silently dropped.

#### Scenario: Shutdown flushes pending entries
- **WHEN** the gateway receives SIGTERM with 50 ledger entries queued
- **THEN** all 50 rows are present in the database after the process exits

### Requirement: Ledger Excludes Content
The ledger MUST NOT store prompt or completion text.

#### Scenario: Schema has no content columns
- **WHEN** the `request_logs` schema is inspected
- **THEN** it contains no column holding message or completion content
