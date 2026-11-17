## Context
The plan specifies `SHA-256(model + temperature + canonical_messages)` for deterministic requests.
Two refinements are needed for correctness and tenant safety.

## Goals / Non-Goals
- Goals: sub-millisecond hits, zero cross-key leakage, no raw PII on disk.
- Non-Goals: semantic/embedding similarity caching; caching streamed responses; cache sharing across keys.

## Decisions
- **Key includes the virtual key name.** Sharing cached completions across keys could leak one
  tenant's content to another. Savings are lower but isolation is guaranteed.
- **Key includes `response_format`** (and `tools`/`tool_choice` if present) because they change the
  output for identical messages.
- **Key computed on the redacted messages.** Redaction runs before the cache stage, so cached
  bodies contain placeholders, never raw PII. Thanks to deterministic numbering, requests that
  differ only in PII values at the same positions share an entry; restoration is applied per
  request using that request's own mapping. This is safe because the upstream only ever saw the
  redacted text.
- **Canonicalization.** Messages re-marshaled with `encoding/json` from typed structs (stable field
  order), content parts preserved in order, temperature formatted as a fixed decimal, alias used
  rather than upstream model (so failover does not fragment the cache).
- **Eligibility.** `stream != true` AND `temperature == 0` (explicit). Missing temperature defaults
  upstream to 1, so it is not cacheable. Keys with `cache_ttl_seconds: 0` bypass entirely. Only
  `200` responses are stored.
- **Storage.** `response_cache(key_hash TEXT PK, key_name, alias, body BLOB, prompt_tokens,
  completion_tokens, cost_usd, created_at, expires_at)`. Writes go through the single writer.
  An in-memory LRU (default 1,000 entries) fronts SQLite to keep hits sub-millisecond.
- **Hit response.** Return the body exactly as stored (original `id`/`created`) to keep it
  byte-stable; set `X-Gateway-Cache: HIT` and `X-Gateway-Cache-Age`.
  The ledger row records cost 0 and `saved_usd` = the original cost.

## Risks / Trade-offs
- Stale responses up to TTL → TTL is per key and opt-in.
- Cache growth → expiry sweep every minute plus LRU bound in memory; DB growth bounded by TTL.
