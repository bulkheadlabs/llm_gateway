## ADDED Requirements

### Requirement: Cache Eligibility
The gateway SHALL consider a request cacheable only when it is non-streaming, sets `temperature`
explicitly to `0`, and its virtual key has `cache_ttl_seconds` greater than 0. All other requests
SHALL bypass the cache.

#### Scenario: Deterministic request eligible
- **WHEN** key `support-bot-prod` (`cache_ttl_seconds: 3600`) sends a non-streaming request with `temperature: 0`
- **THEN** the request is looked up in the cache

#### Scenario: Non-deterministic request bypasses
- **WHEN** a request has `temperature: 0.7`, omits `temperature`, or sets `stream: true`
- **THEN** the cache is not consulted and the response carries `X-Gateway-Cache: BYPASS`

### Requirement: Deterministic Cache Key
The cache key SHALL be the SHA-256 of a canonical encoding of the virtual key name, model alias,
temperature, `response_format`, tool definitions, and the post-redaction messages, so that
semantically identical JSON produces the same key regardless of field order or whitespace.

#### Scenario: Formatting differences ignored
- **WHEN** two requests differ only in JSON whitespace and object field order
- **THEN** they produce the same cache key

#### Scenario: Different tenants isolated
- **WHEN** two different virtual keys send identical requests
- **THEN** they produce different cache keys and never share cached responses

### Requirement: Cache Hit Serving
On a cache hit, the gateway SHALL return the stored response body without calling any upstream,
with header `X-Gateway-Cache: HIT`, and record a ledger row with cost 0 and `saved_usd` equal to
the original request's cost.

#### Scenario: Repeated classification
- **WHEN** an identical cacheable request is sent twice within the TTL
- **THEN** the second response carries `X-Gateway-Cache: HIT`, the mock upstream receives only one call, and the ledger shows the avoided cost

### Requirement: Cache Population and Expiry
On a cache miss for an eligible request, the gateway SHALL store successful (`200`) responses with
an expiry of `cache_ttl_seconds` and respond with `X-Gateway-Cache: MISS`. Expired entries SHALL NOT
be served and SHALL be periodically deleted.

#### Scenario: Entry expires
- **WHEN** a cached entry is older than the key's `cache_ttl_seconds`
- **THEN** the next identical request is a `MISS` and goes upstream

#### Scenario: Upstream error not cached
- **WHEN** an eligible request receives a `400` from upstream
- **THEN** nothing is stored in the cache

### Requirement: Cache Stores Redacted Content Only
The cache MUST store only post-redaction response bodies; when `pii_restore` is enabled,
restoration SHALL be applied per request after a cache hit using that request's own mapping.

#### Scenario: Hit restores current request's values
- **WHEN** request A with `a@x.com` populates the cache and request B with `b@y.com` in the same position hits it
- **THEN** request B's response contains `b@y.com` (if restore is enabled) and the stored entry contains only `[EMAIL_1]`
