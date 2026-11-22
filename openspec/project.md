# Project Context

## Purpose
`llm-gateway` is a single, self-contained Go binary that acts as a drop-in, OpenAI-compatible
reverse proxy (`POST /v1/chat/completions`). Applications route through it by changing their
`BASE_URL` and gain:

- **Cost control** – hard per-key daily/monthly USD budgets and a per-request cost ledger.
- **Privacy** – deterministic pre-flight PII / secret redaction before bytes leave the server,
  with optional reversible de-anonymization of the response.
- **Savings** – exact-match response caching for deterministic requests.
- **Resilience** – ordered multi-provider failover on `429` / `5xx` / timeouts.
- **Visibility** – an embedded `/admin` dashboard for spend, cache savings, redactions and failovers.

This is a proof-of-concept / portfolio project (target: 6–8 hours of build time). It pairs with
`webhook-relay`, which points its `llm_enrichment.provider_url` at `http://localhost:8081/v1/chat/completions`.
Source plan: `golang_llm_gateway_poc_plan.md`.

## Tech Stack
- Go (standard library first: `net/http`, `html/template`, `embed`, `crypto/sha256`, `log/slog`)
- SQLite via pure-Go `modernc.org/sqlite` (no CGO), WAL mode, single writer connection
- `gopkg.in/yaml.v3` for `config.yaml`
- `github.com/bulkheadlabs/guardkit` (private, shared by the Bulkhead Labs guards): `pii.Detect` for
  PII/secret detection, `tokenauth.Set` for constant-time virtual key lookup
- Benchmarks: `hey` or `vegeta` against an in-repo mock upstream server
- Module path: `github.com/bulkheadlabs/llm_gateway`
- One-time setup per machine, so Go fetches the private guardkit module over SSH:
  `go env -w GOPRIVATE='github.com/bulkheadlabs/*'` and
  `git config --global url."git@github.com:bulkheadlabs/".insteadOf "https://github.com/bulkheadlabs/"`

## Project Conventions

### Code Style
- `gofmt` / `go vet` clean; `staticcheck` where available.
- Small packages under `internal/`; no exported API outside the binary.
- Errors wrapped with `fmt.Errorf("...: %w", err)`; structured logs via `log/slog`.
- Client-facing errors use the OpenAI error envelope:
  `{"error": {"message": "...", "type": "...", "code": "..."}}`.
- No third-party web framework; no global mutable state except the config snapshot loaded at startup.

### Architecture Patterns
Request pipeline (in order), each stage a plain function/middleware over `http.Handler`:

1. Auth (virtual key) → 2. Budget guard → 3. PII redactor → 4. Response cache →
5. Provider router & failover → 6. (response) PII restore → 7. Async ledger write

Proposed layout:

```
cmd/llm-gateway/main.go      # wiring, flags, graceful shutdown
cmd/mock-upstream/main.go    # OpenAI-compatible mock for tests & benchmarks
internal/config/             # YAML load, env expansion, validation
internal/auth/               # virtual key lookup (guardkit/tokenauth)
internal/openai/             # request/response/SSE types
internal/pii/                # redactor, restorer (detection: guardkit/pii)
internal/cache/              # key derivation, SQLite-backed store
internal/router/             # model routes, upstream client, failover
internal/ledger/             # async request log writer, spend queries
internal/store/              # SQLite open, migrations
internal/admin/              # dashboard handler + embedded templates
```

### Testing Strategy
- Table-driven unit tests for PII redaction and restore, cache key derivation, cost math, config
  validation. The detector's own cases live in guardkit; a detection change goes there first.
- `httptest`-based integration tests using a mock upstream (success, 429, 5xx, slow, SSE).
- `go test -race ./...` must pass.
- Benchmarks (Milestone 4) measure added proxy latency p50/p99, cache-hit throughput and RSS.

### Git Workflow
- Remote: `git@github.com:bulkheadlabs/llm_gateway.git`, default branch `main`.
- One OpenSpec change per feature branch (`feat/<change-id>`), merged via PR.
- Conventional commit prefixes (`feat:`, `fix:`, `test:`, `docs:`, `chore:`).
- Archive the OpenSpec change (`openspec archive <id> --yes`) after it merges.

## Change Roadmap
Implement the OpenSpec changes in this order (each maps to a plan milestone):

| # | Change | Milestone | Depends on |
|---|--------|-----------|------------|
| 1 | `add-gateway-foundation` | M1 – proxy & virtual key auth | – |
| 2 | `add-pii-redaction` | M2 – PII scrubber | 1 |
| 3 | `add-provider-failover` | M2 – failover chain | 1 |
| 4 | `add-usage-ledger-and-budgets` | M3 – SQLite ledger & caps | 1 |
| 5 | `add-response-cache` | M3 – exact-match cache | 1, 4 |
| 6 | `add-admin-dashboard` | M3 – `/admin` UI | 4 |
| 7 | `add-benchmark-suite` | M4 – benchmarks & README | all |

Changes 2, 3 and 4 are independent of each other once 1 is merged.

## Domain Context
- **Virtual key** – gateway-issued bearer token (`sk-gw-...`) mapped to a named client with
  allowed model aliases, budget caps, PII and cache settings. Real provider keys never leave the server.
- **Model alias / route** – logical model name (e.g. `fast-classifier`) mapped to an ordered list of
  `(provider, upstream model, input $/1M, output $/1M)` targets: one primary plus fallbacks.
- **Provider** – any OpenAI-compatible upstream (OpenAI, Groq, Ollama, …) with base URL, key env var, timeout.
- **Ledger** – append-only record of each request: key, alias, provider, model, tokens, USD cost,
  latency, cache status, redaction count, failover attempts.

## Important Constraints
- Single static binary, no CGO, no external runtime services.
- Raw PII and prompt/completion content MUST NOT be persisted (ledger stores metadata only;
  cache stores redacted payloads only).
- Upstream provider API keys only come from environment variables, never from config literals or logs.
- Proxy overhead target: low single-digit milliseconds p50 on cache miss; sub-millisecond cache hit.

## External Dependencies
- OpenAI-compatible chat completion APIs: OpenAI, Groq, local Ollama (`/v1`).
- `modernc.org/sqlite`, `gopkg.in/yaml.v3`.
- `github.com/bulkheadlabs/guardkit` (private repository; needs the GOPRIVATE setup above).
