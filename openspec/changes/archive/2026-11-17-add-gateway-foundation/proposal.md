# Change: Add gateway foundation (config, virtual keys, OpenAI-compatible proxy)

## Why
Every other gateway feature (PII redaction, caching, budgets, failover, dashboard) needs a working
OpenAI-compatible entry point, a validated configuration, and client authentication. This is
Milestone 1 of `golang_llm_gateway_poc_plan.md`.

## What Changes
- Go module skeleton (`github.com/xjj1/llm_gateway`), `cmd/llm-gateway` binary, `internal/` packages.
- `config.yaml` loading with schema validation, env-var resolution for provider keys, fail-fast startup.
- Virtual API key (`sk-gw-...`) authentication with per-key allowed model aliases.
- `POST /v1/chat/completions` that resolves a model alias to its primary provider route, rewrites
  the `model` field, injects the real provider key, and proxies the request.
- Non-streaming JSON and streaming SSE (`text/event-stream`) pass-through with usage extraction
  (or estimation when the provider omits usage).
- `GET /healthz` liveness endpoint, structured logging, graceful shutdown.
- A small in-repo mock upstream (`cmd/mock-upstream`) used by tests and later benchmarks.

## Impact
- Affected specs: `gateway-config` (new), `virtual-key-auth` (new), `chat-proxy` (new)
- Affected code: `cmd/llm-gateway`, `cmd/mock-upstream`, `internal/config`, `internal/auth`,
  `internal/openai`, `internal/router` (single-target forwarding only; failover comes in
  `add-provider-failover`)
- Prerequisite for: all other changes
