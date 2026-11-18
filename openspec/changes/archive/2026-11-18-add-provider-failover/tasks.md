## 1. Failover engine (`internal/router`)
- [x] 1.1 Build ordered target list `[primary, fallbacks...]` per alias
- [x] 1.2 Classify outcomes: retryable (`429`, `500`, `502`, `503`, `upstream_auth_failed` from a provider `401`/`403`, dial/connect timeout, first-byte timeout) vs terminal (2xx, other 4xx/5xx)
- [x] 1.3 Separate connect timeout and first-byte (response header) timeout per provider; after the first byte `timeout_seconds` bounds each gap between body reads, not the total response time (see `fix-review-findings`)
- [x] 1.4 Re-encode body per attempt with the target's upstream `model`; inject that provider's credential
- [x] 1.5 Drain/close failed upstream bodies; respect client cancellation (stop trying when the client disconnects)
- [x] 1.6 Commit point: once headers are written to the client, never fail over
- [x] 1.7 All-failed handling with error code `all_providers_failed`: `429` if every attempt was rate-limited, `504` if every attempt timed out, else `502`

## 2. Observability
- [x] 2.1 Record each attempt (provider, model, status/err, latency) on the `Call`
- [x] 2.2 Set `X-Gateway-Provider`, `X-Gateway-Model`, `X-Gateway-Attempts` on the response
- [x] 2.3 `slog` warn line per failover with request ID, from/to provider, reason
- [x] 2.4 Cost for the request uses the serving target's per-1M prices

## 3. Tests
- [x] 3.1 Primary 429 → fallback 1 serves; headers report fallback
- [x] 3.2 Primary 503, fallback 1 timeout, fallback 2 serves
- [x] 3.3 Primary 400 → returned to client, no failover
- [x] 3.4 All targets 503 → 502 `all_providers_failed`
- [x] 3.5 Streaming: primary 429 before any bytes → fallback stream served
- [x] 3.6 Streaming: upstream drops mid-stream → no failover, stream terminates, ledger marks error
- [x] 3.7 Client cancels during failover → no further attempts

## 4. Review follow-ups
- [x] 4.1 Response headers applied only when an attempt commits; `X-Gateway-Attempts` on gateway errors too
- [x] 4.2 Relay `Retry-After` and `X-Ratelimit-*`; shortest `Retry-After` on an all-rate-limited `429`
- [x] 4.3 Record whether each attempt reached the provider and flag possibly billed abandoned attempts
- [x] 4.4 TLS handshake bounded by `connect_timeout_seconds`; one failure classifier for both paths
- [x] 4.5 Tests: no port reuse, no fixed sleeps; header leak, `Retry-After`, single-target error headers
