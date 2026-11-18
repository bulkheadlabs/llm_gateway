# provider-failover Specification

## Purpose
Ordered failover across a model route's primary and fallback providers on rate limits, upstream errors, credential rejections, connection failures and timeouts, without switching once a response has started, plus per-attempt recording, response headers and pricing by the serving provider.
## Requirements
### Requirement: Ordered Provider Fallback Chain
For a model alias, the gateway SHALL attempt the route's `primary` target first and then each
entry in `fallbacks` in configured order, rewriting `model` and credentials for each target.

#### Scenario: Primary rate-limited
- **WHEN** `fast-classifier`'s primary (`groq`) returns `429`
- **THEN** the gateway retries the same request against `openai` with `"model":"gpt-4o-mini"`
- **AND** the client receives the OpenAI response with `X-Gateway-Provider: openai` and `X-Gateway-Attempts: 2`

#### Scenario: Two failures then success
- **WHEN** the primary returns `503` and fallback 1 exceeds its connect timeout
- **THEN** fallback 2 (`local_ollama`) is called and its response is returned to the client

### Requirement: Failover Trigger Conditions
The gateway SHALL fail over only on upstream status `429`, `500`, `502`, or `503`, when the
provider rejects the gateway's credentials (`401`/`403`), on connection failure or connect timeout
(provider `connect_timeout_seconds`, default 5), or when no response headers arrive within the
provider's `timeout_seconds`. Other upstream responses SHALL be returned to the client without
failover.

#### Scenario: Client error not retried
- **WHEN** the primary returns `400` (e.g. invalid `response_format`)
- **THEN** the `400` response is returned to the client and no fallback is called

#### Scenario: Provider unreachable
- **WHEN** the primary refuses the connection
- **THEN** the next fallback serves the request

### Requirement: No Failover After Response Commit
Once the gateway has written response headers or body bytes to the client, it MUST NOT fail over
to another target for that request.

#### Scenario: Stream interrupted mid-way
- **WHEN** a streaming upstream disconnects after some chunks were forwarded
- **THEN** the gateway ends the client stream without calling a fallback and records the request as errored

#### Scenario: Streaming failover before first byte
- **WHEN** a streaming request's primary returns `429` before any chunk is sent
- **THEN** the gateway streams the response from the next fallback

### Requirement: All Targets Exhausted
When every target in the chain fails with a failover-eligible condition, the gateway SHALL respond
with an OpenAI-style error of code `all_providers_failed`, using status `429` if every attempt was
rate-limited, `504` if every attempt timed out, and `502` otherwise. When every attempt was
rate-limited, the response SHALL carry the shortest `Retry-After` any provider sent. A route with
no fallbacks SHALL keep returning its single target's own response or error unchanged.

#### Scenario: All providers down
- **WHEN** all three targets return `503`
- **THEN** the client receives `502` with error code `all_providers_failed`

#### Scenario: All providers rate-limited
- **WHEN** both targets return `429`, one with `Retry-After: 7` and one with `Retry-After: 20`
- **THEN** the client receives `429` with error code `all_providers_failed` and `Retry-After: 7`

#### Scenario: Single-target route
- **WHEN** a route has no fallbacks and its primary returns `503`
- **THEN** the client receives that `503` response as sent by the provider

### Requirement: Client Cancellation Stops Failover
If the client disconnects or cancels the request, the gateway SHALL stop the in-flight attempt
and SHALL NOT start further fallback attempts.

#### Scenario: Client disconnects during primary attempt
- **WHEN** the client closes the connection while the primary is still pending
- **THEN** the upstream request is cancelled and no fallback is attempted

### Requirement: Failover Attempt Recording
The gateway SHALL record, for each request, the ordered list of attempts (provider, upstream
model, outcome, latency, whether the request reached the provider) and price the request using
the target that served it. An abandoned attempt that reached the provider and got no answer, or
got a `200` whose body never arrived, SHALL be flagged as possibly billed by that provider.

#### Scenario: Cost uses serving target
- **WHEN** a request fails over from `groq` to `openai` and `openai` serves it
- **THEN** its cost is computed with `openai`/`gpt-4o-mini` input and output per-1M prices and the failover is recorded

#### Scenario: Timed-out attempt flagged
- **WHEN** the primary receives the request but sends no headers within its timeout, and a fallback serves it
- **THEN** the primary attempt is recorded as possibly billed, and the failover log line says so

### Requirement: Failover Response Headers
Every response SHALL carry `X-Gateway-Attempts` with the number of targets tried. A response
relayed from a provider SHALL also carry `X-Gateway-Provider` and `X-Gateway-Model` for that
provider, plus its `X-Request-Id`, `Retry-After` and `X-Ratelimit-*` headers when present. Headers
from an attempt that failed before anything was sent to the client MUST NOT appear on the response.

#### Scenario: Gateway error on a single-target route
- **WHEN** a route's only target times out
- **THEN** the client receives `504` with `X-Gateway-Attempts: 1` and no `X-Gateway-Provider`

#### Scenario: Failed attempt leaves no headers
- **WHEN** the primary sends `200` headers but its body breaks off, and the fallback then fails too
- **THEN** the `all_providers_failed` response carries no `X-Gateway-Provider`, `X-Gateway-Model` or provider `X-Request-Id`

#### Scenario: Provider rate-limit headers relayed
- **WHEN** a single-target route's provider returns `429` with `Retry-After: 7`
- **THEN** the client receives that `429` with `Retry-After: 7`

