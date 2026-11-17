## Context
Greenfield Go service. The gateway must look exactly like the OpenAI Chat Completions API to
clients (any SDK should work by changing `BASE_URL`) while hiding real provider credentials.
Later changes insert pipeline stages (budget, PII, cache, failover, ledger) between auth and the
upstream call, so the request flow must be composable from the start.

## Goals / Non-Goals
- Goals:
  - Single static binary, no CGO.
  - Exact OpenAI request/response compatibility for `/v1/chat/completions` (JSON + SSE).
  - A pipeline structure that later changes can extend without rewrites.
- Non-Goals:
  - Other OpenAI endpoints (`/v1/embeddings`, `/v1/models`, assistants, files).
  - Non-OpenAI-compatible provider protocols (native Anthropic API). Providers that expose an
    OpenAI-compatible endpoint are supported as-is.
  - Managing virtual keys at runtime (keys come from `config.yaml` for the PoC).
  - Hot config reload.

## Decisions
- **Custom streaming HTTP client instead of `httputil.ReverseProxy`.** We must rewrite the request
  body (`model`, later PII redaction, `stream_options`), inspect status codes for failover, and
  parse the response for usage/cache. `ReverseProxy` hides most of that. A plain `http.Client`
  with a tuned `http.Transport` and manual copy loop is simpler to reason about.
- **Typed request envelope with pass-through of unknown fields.** Decode into a struct holding the
  fields the gateway acts on (`model`, `messages`, `temperature`, `stream`, `response_format`,
  `stream_options`) plus a `map[string]json.RawMessage` of everything else, so unknown fields are
  forwarded unchanged.
- **SSE forwarding line-by-line with flush per event.** Use `bufio.Reader` on the upstream body,
  write each `data:` event to the client and call `http.Flusher.Flush()`. Track the last event
  carrying `usage` for accounting.
- **Ask for stream usage.** When the client sets `stream: true`, the gateway adds
  `stream_options.include_usage: true` upstream (if not already set). If the client did not ask
  for it, the final usage-only chunk is consumed by the gateway and not forwarded, so clients see
  a byte-identical stream to what they requested.
- **Token estimation fallback.** If no usage is returned, estimate tokens as
  `ceil(bytes / 4)` of the prompt text and completion text, and mark the ledger row `estimated=true`.
- **Pipeline as an ordered list of stages over a request context struct** (`*gateway.Call`) rather
  than nested `http.Handler` middleware, because later stages (cache, PII restore, ledger) need to
  act on both request and response.
- **Error envelope.** All gateway-originated errors use the OpenAI shape
  `{"error":{"message","type","code"}}` so SDKs surface them cleanly.
- **Config validation at startup.** Unknown provider references, empty routes, duplicate keys,
  missing required env vars, and keys without the `sk-gw-` prefix abort startup with a clear error.

## Risks / Trade-offs
- Clients that rely on upstream-specific headers may see differences → forward a safe allow-list
  of response headers (`content-type`, `x-request-id`, `openai-processing-ms`) plus gateway headers.
- Byte/4 estimation is coarse → it only applies when providers omit usage and is flagged in the ledger.

## Open Questions
- None blocking. `/v1/models` listing allowed aliases may be added later if an SDK requires it.
