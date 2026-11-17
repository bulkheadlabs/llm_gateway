## 1. Project skeleton
- [x] 1.1 `go mod init github.com/xjj1/llm_gateway`; add `.gitignore` (binaries, `*.db*`, `.env`)
- [x] 1.2 Create `cmd/llm-gateway/main.go` with `-config` flag, `slog` JSON logger, graceful shutdown on SIGINT/SIGTERM
- [x] 1.3 Add `Makefile` (or `justfile`) targets: `build`, `test`, `lint`, `run`
- [x] 1.4 Add `config.example.yaml` matching the schema in the plan

## 2. Configuration (`internal/config`)
- [x] 2.1 Define config structs: `server`, `providers`, `model_routes`, `virtual_keys`
- [x] 2.2 Load YAML; resolve `api_key_env` from the environment (empty name = no auth header)
- [x] 2.3 Apply defaults (port 8081, provider timeout 30s, db path `./gateway.db`)
- [x] 2.4 Validate: route providers exist, each route has a primary, virtual keys unique and `sk-gw-` prefixed, `allowed_models` reference existing routes, required env vars set, costs non-negative
- [x] 2.5 Table-driven tests for valid config and each validation failure

## 3. OpenAI types (`internal/openai`)
- [x] 3.1 Chat completion request envelope with typed known fields and raw pass-through of unknown fields
- [x] 3.2 Response, usage, SSE chunk types; error envelope helper `WriteError(w, status, type, code, msg)`
- [x] 3.3 Round-trip test: unknown request fields survive decode → re-encode

## 4. Virtual key auth (`internal/auth`)
- [x] 4.1 Parse `Authorization: Bearer <key>`; constant-time lookup against configured keys
- [x] 4.2 Return 401 `invalid_api_key` for missing/unknown keys
- [x] 4.3 Return 403 `model_not_allowed` when the requested alias is not in `allowed_models`
- [x] 4.4 Ensure the client's `Authorization` header is never forwarded upstream
- [x] 4.5 Tests for missing, malformed, unknown, valid, and disallowed-model cases

## 5. Proxy & routing (`internal/router`, handler)
- [x] 5.1 Define the `Call` context struct and ordered stage pipeline
- [x] 5.2 Resolve alias → primary target; rewrite `model`; build upstream URL `<base_url>/chat/completions`
- [x] 5.3 Shared `http.Transport` with per-provider timeout; inject provider `Authorization`
- [x] 5.4 Non-streaming: forward status/body, extract `usage`
- [x] 5.5 Streaming: set `stream_options.include_usage`, forward SSE line-by-line with flush, capture final usage, suppress usage-only chunk if client did not request it
- [x] 5.6 Token estimation fallback (`ceil(bytes/4)`) when usage is absent
- [x] 5.7 Gateway response headers: `X-Gateway-Request-Id`, `X-Gateway-Provider`, `X-Gateway-Model`
- [x] 5.8 Reject non-POST (405), bad JSON (400 `invalid_request_error`), oversize bodies (413, configurable limit)
- [x] 5.9 `GET /healthz` returns 200 `{"status":"ok"}`

## 6. Mock upstream & integration tests
- [x] 6.1 `cmd/mock-upstream`: OpenAI-compatible server with modes selected by base-URL path prefix (`/v1`, `/429/v1`, `/500/v1`, `/502/v1`, `/503/v1`, `/400/v1`, `/slow/v1`, `/no-usage/v1`); streaming follows the request `stream` flag
- [x] 6.2 `httptest` integration tests: non-streaming happy path, streaming happy path, model rewrite, header isolation
- [x] 6.3 Manual smoke test with the official OpenAI JS SDK (openai@4) pointed at the gateway: non-streaming, streaming, stream usage, 401/404 errors
- [x] 6.4 `go vet ./... && go test -race ./...` green
