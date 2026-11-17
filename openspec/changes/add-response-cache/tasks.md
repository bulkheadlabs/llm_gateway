## 1. Cache key (`internal/cache`)
- [ ] 1.1 Canonical encoding of (key name, alias, temperature, response_format, tools/tool_choice, redacted messages)
- [ ] 1.2 SHA-256 hex key; tests: field-order independence, whitespace in JSON input irrelevant, any message change → different key, different virtual key → different key
- [ ] 1.3 Eligibility function: non-streaming, explicit `temperature == 0`, key TTL > 0

## 2. Storage
- [ ] 2.1 Migration `002_response_cache.sql` with `expires_at` index
- [ ] 2.2 Get (ignores expired), Put (only 200 responses) via the single writer
- [ ] 2.3 In-memory LRU front (bounded entries), populated on put and on DB hit
- [ ] 2.4 Background sweeper deleting expired rows every 60 s; stops on shutdown

## 3. Pipeline integration
- [ ] 3.1 Cache stage after PII redaction and budget guard, before the router
- [ ] 3.2 On hit: return stored body, `X-Gateway-Cache: HIT`, `X-Gateway-Cache-Age`; apply PII restore if enabled
- [ ] 3.3 On miss: forward, then store the (redacted) body with cost and tokens; `X-Gateway-Cache: MISS`
- [ ] 3.4 Ineligible: `X-Gateway-Cache: BYPASS`
- [ ] 3.5 Ledger: hit rows have cost 0 and `saved_usd` = stored cost

## 4. Tests
- [ ] 4.1 Second identical `temperature: 0` request is a HIT and does not reach the mock upstream
- [ ] 4.2 `temperature: 0.7` and `stream: true` requests are BYPASS
- [ ] 4.3 Entry expires after TTL
- [ ] 4.4 Same prompt from two virtual keys does not share an entry
- [ ] 4.5 Cached body on disk contains placeholders, not raw PII
- [ ] 4.6 Benchmark: cache-hit handler path p50 < 1 ms
