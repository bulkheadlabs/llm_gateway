## 1. Failover engine (`internal/router`)
- [ ] 1.1 Build ordered target list `[primary, fallbacks...]` per alias
- [ ] 1.2 Classify outcomes: retryable (`429`, `500`, `502`, `503`, `upstream_auth_failed` from a provider `401`/`403`, dial/connect timeout, first-byte timeout) vs terminal (2xx, other 4xx/5xx)
- [ ] 1.3 Separate connect timeout and first-byte (response header) timeout per provider; after the first byte `timeout_seconds` bounds each gap between body reads, not the total response time (see `fix-review-findings`)
- [ ] 1.4 Re-encode body per attempt with the target's upstream `model`; inject that provider's credential
- [ ] 1.5 Drain/close failed upstream bodies; respect client cancellation (stop trying when the client disconnects)
- [ ] 1.6 Commit point: once headers are written to the client, never fail over
- [ ] 1.7 All-failed handling with error code `all_providers_failed`: `429` if every attempt was rate-limited, `504` if every attempt timed out, else `502`

## 2. Observability
- [ ] 2.1 Record each attempt (provider, model, status/err, latency) on the `Call`
- [ ] 2.2 Set `X-Gateway-Provider`, `X-Gateway-Model`, `X-Gateway-Attempts` on the response
- [ ] 2.3 `slog` warn line per failover with request ID, from/to provider, reason
- [ ] 2.4 Cost for the request uses the serving target's per-1M prices

## 3. Tests
- [ ] 3.1 Primary 429 → fallback 1 serves; headers report fallback
- [ ] 3.2 Primary 503, fallback 1 timeout, fallback 2 serves
- [ ] 3.3 Primary 400 → returned to client, no failover
- [ ] 3.4 All targets 503 → 502 `all_providers_failed`
- [ ] 3.5 Streaming: primary 429 before any bytes → fallback stream served
- [ ] 3.6 Streaming: upstream drops mid-stream → no failover, stream terminates, ledger marks error
- [ ] 3.7 Client cancels during failover → no further attempts
