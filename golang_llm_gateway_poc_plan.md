# Proof-of-Concept Specification: `llm-gateway` (AI Cost, Cache & PII Reverse Proxy)

## 1. Objective & Business Context

Companies integrating LLMs into production workflows face three immediate operational bottlenecks:
1. **Unpredictable Token Spend:** Runaway loops, redundant identical prompts, and lack of per-team/per-client hard budget caps lead to surprise API bills.
2. **Data Privacy & Compliance Leakage:** Sending raw customer payloads (emails, phone numbers, SSNs, API keys) directly to third-party LLM endpoints violates HIPAA, GDPR, or internal enterprise security policies.
3. **Provider Outages & Rate Limits (`429`/`5xx`):** Single-provider setups fail during traffic spikes or upstream degradations.

`llm-gateway` is a **single, zero-dependency Go binary** (~15 MiB) that acts as a drop-in OpenAI-compatible reverse proxy (`POST /v1/chat/completions`). Any existing application or SDK can route through it simply by changing its `BASE_URL`—gaining deterministic PII redaction, exact-match response caching, hard SQLite-backed dollar/token budgets, automatic multi-provider failover, and an embedded real-time spend dashboard.

## 2. Core Architecture

```text
[Client App / AI Agent / webhook-relay]
               │
               ▼  POST /v1/chat/completions (Bearer Virtual Key)
     ┌───────────────────┐
     │  Auth & Budget    │ ──► Rejects (429/402) if daily/monthly cap exceeded
     │  Guard (SQLite)   │
     └─────────┬─────────┘
               │
               ▼
     ┌───────────────────┐
     │  PII Redactor     │ ──► Masks Emails, Phones, SSNs, Secret Keys
     │  (Pre-Flight)     │     (Optional reversible placeholder tokens)
     └─────────┬─────────┘
               │
               ▼
     ┌───────────────────┐     Cache Hit (SHA-256 of normalized request)
     │  Response Cache   │ ──► Return cached JSON immediately (<1ms, $0 cost)
     │  (SQLite / LRU)   │
     └─────────┬─────────┘
               │ (Cache Miss)
               ▼
     ┌───────────────────┐     On 429 / 5xx / Timeout
     │  Provider Router  │ ──► Automatic Failover to Secondary Model/Provider
     │  & Failover Pool  │     (e.g., OpenAI -> Anthropic/Groq/Ollama)
     └─────────┬─────────┘
               │
               ▼
     ┌───────────────────┐
     │  Async Ledger &   │ ──► Logs prompt/completion tokens, USD cost, latency
     │  Admin Dashboard  │     (Inspect via GET /admin)
     └───────────────────┘
```

## 3. Functional Scope (Strictly Minimal)

### A. Drop-In OpenAI-Compatible Proxy (`POST /v1/chat/completions`)
* **Zero SDK Lock-In:** Accepts standard OpenAI chat completion JSON payloads (`model`, `messages`, `temperature`, `response_format`, `stream`).
* **Virtual API Keys:** Clients authenticate with gateway-issued virtual keys (`sk-gw-...`) mapped in `config.yaml` or SQLite, keeping real upstream provider keys isolated on the server.
* **Streaming & Non-Streaming Support:** Pass through `text/event-stream` (SSE) chunks cleanly while counting tokens/usage from the final stream event (or estimating via byte/token heuristics when providers omit stream usage).

### B. Pre-Flight PII Redaction & Secret Scrubber
* **Deterministic Regex + Luhn/Checksum Filters:** Automatically detects and masks high-risk patterns in `messages[].content` before bytes leave the server:
  * Email addresses (`[EMAIL_1]`)
  * Phone numbers (`[PHONE_1]`)
  * Credit card numbers (Luhn-validated `[CARD_1]`) and SSNs (`[SSN_1]`)
  * High-entropy API keys / Bearer tokens (`[SECRET_1]`)
* **Reversible De-Anonymization (Optional):** Optionally restore original PII tokens in the assistant's response stream before returning to the internal caller so downstream UX remains seamless while external logs stay clean.

### C. Exact-Match Response Cache
* **Deterministic Cache Key:** Compute `SHA-256(model + temperature + canonical_messages)` for deterministic requests (`temperature == 0` or explicitly cacheable routes).
* **TTL & Instant Savings:** Serve cached completions directly from SQLite in `<1ms` with an `X-Gateway-Cache: HIT` header, recording avoided USD spend in the ledger.

### D. Hard Budget Caps & Multi-Provider Failover
* **Pre-Flight Quota Check:** Reject requests with `HTTP 429` or `HTTP 402` if a virtual key exceeds its configured `max_daily_usd` or `max_monthly_usd` spend limit.
* **Ordered Provider Fallback Chain:** Define fallback rules per logical model alias (e.g., `gpt-4o-mini` → primary: OpenAI, fallback 1: Groq/Llama, fallback 2: local Ollama). Trigger immediate failover on upstream `429`, `500`, `502`, `503`, or connect timeout.

### E. Embedded Usage & Savings Dashboard (`GET /admin`)
* **Zero External Assets:** Served directly from the Go binary via `embed` and `html/template` behind Basic Auth.
* **Metrics Tracked:**
  * Total requests, cache hit rate (%), and estimated USD saved via caching.
  * Token usage and USD spend broken down by Virtual Key and upstream Model.
  * PII redaction event counter and upstream failover log.

## 4. Configuration Schema (`config.yaml`)

```yaml
server:
  port: 8081
  admin_user: "admin"
  admin_password: "changeme"
  db_path: "./gateway.db"

providers:
  openai:
    base_url: "https://api.openai.com/v1"
    api_key_env: "OPENAI_API_KEY"
    timeout_seconds: 30
  groq:
    base_url: "https://api.groq.com/openai/v1"
    api_key_env: "GROQ_API_KEY"
    timeout_seconds: 15
  local_ollama:
    base_url: "http://localhost:11434/v1"
    api_key_env: ""
    timeout_seconds: 60

model_routes:
  fast-classifier:
    primary: { provider: "groq", model: "llama-3.1-8b-instant", input_cost_per_1m: 0.05, output_cost_per_1m: 0.08 }
    fallbacks:
      - { provider: "openai", model: "gpt-4o-mini", input_cost_per_1m: 0.15, output_cost_per_1m: 0.60 }
      - { provider: "local_ollama", model: "qwen2.5:7b", input_cost_per_1m: 0.00, output_cost_per_1m: 0.00 }

virtual_keys:
  - name: "support-bot-prod"
    key: "sk-gw-support-001"
    allowed_models: ["fast-classifier"]
    max_daily_usd: 5.00
    pii_redaction: true
    cache_ttl_seconds: 3600
```

## 5. Weekend Execution Plan (6–8 Hours Total)

1. **Milestone 1: Reverse Proxy & Virtual Key Auth (Hours 1–2)**
   * Set up `POST /v1/chat/completions` using Go's `net/http` and `httputil.ReverseProxy` (or clean streaming HTTP client) with virtual key validation.
   * Implement logical model routing (`fast-classifier` → upstream provider URL + model name rewrite).
2. **Milestone 2: PII Scrubber & Failover Chain (Hours 3–4)**
   * Build the pre-flight PII masking middleware with unit tests covering emails, phones, cards, and secrets.
   * Implement ordered failover across providers when upstream returns `429`/`5xx` or exceeds connect/first-byte timeout.
3. **Milestone 3: SQLite Cost Ledger, Cache & Admin UI (Hours 5–7)**
   * Configure pure-Go SQLite (`modernc.org/sqlite` in WAL mode with a single-connection writer pool) for `request_logs` and `response_cache`.
   * Add pre-flight daily spend checks and build the embedded `/admin` HTML dashboard showing spend per key, cache hit savings, and failover counts.
4. **Milestone 4: Benchmark & Portfolio README (Hour 8)**
   * Benchmark proxy overhead against a local mock upstream server using `hey`/`vegeta` (measuring added proxy latency p50/p99, cache-hit throughput, and RSS memory).

## 6. How It Pairs With `webhook-relay` (Full-Stack Pitch)

Together, `webhook-relay` + `llm-gateway` give you a complete, self-hosted AI automation stack on a single \$5–\$10/month VPS:
* **`webhook-relay`** ingests high-volume events durably, handles retries/DLQ, and points its `llm_enrichment.provider_url` at **`http://localhost:8081/v1/chat/completions`**.
* **`llm-gateway`** strips customer PII before it leaves the client's server, caches repeated classifications, enforces hard daily spend caps, and fails over automatically if an AI provider goes down.