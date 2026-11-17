# chat-proxy Specification

## Purpose
The OpenAI-compatible `POST /v1/chat/completions` endpoint: alias-to-provider routing, JSON and SSE pass-through, usage capture or estimation, request correlation, health check and request size limits.
## Requirements
### Requirement: OpenAI-Compatible Chat Completions Endpoint
The gateway SHALL expose `POST /v1/chat/completions` accepting the standard OpenAI chat
completion JSON body (`model`, `messages`, `temperature`, `response_format`, `stream`, and other
fields), forwarding unknown fields to the upstream unchanged.

#### Scenario: Unknown fields preserved
- **WHEN** a client sends `{"model":"fast-classifier","messages":[...],"top_p":0.9,"seed":7}`
- **THEN** the upstream request body contains `top_p` 0.9 and `seed` 7

#### Scenario: Invalid JSON body
- **WHEN** a client sends a body that is not valid JSON or lacks `model`/`messages`
- **THEN** the gateway responds `400` with error type `invalid_request_error` and makes no upstream call

#### Scenario: Wrong method
- **WHEN** a client sends `GET /v1/chat/completions`
- **THEN** the gateway responds `405`

### Requirement: Logical Model Routing
The gateway SHALL resolve the request's `model` as a logical alias in `model_routes`, send the
request to the alias's primary provider at `<base_url>/chat/completions`, and rewrite `model` to
the route's upstream model name.

#### Scenario: Alias rewritten to upstream model
- **WHEN** a client requests model `fast-classifier` whose primary is `{provider: groq, model: llama-3.1-8b-instant}`
- **THEN** the request is sent to `https://api.groq.com/openai/v1/chat/completions` with `"model":"llama-3.1-8b-instant"`
- **AND** the response carries headers `X-Gateway-Provider: groq` and `X-Gateway-Model: llama-3.1-8b-instant`

#### Scenario: Unknown alias
- **WHEN** a client requests a model alias not defined in `model_routes`
- **THEN** the gateway responds `404` with error code `model_not_found`

### Requirement: Non-Streaming Pass-Through
For requests without `stream: true`, the gateway SHALL return the upstream status code and JSON
body to the client and extract `usage.prompt_tokens` and `usage.completion_tokens` for accounting.

#### Scenario: Successful completion
- **WHEN** the upstream returns `200` with a completion and usage `{prompt_tokens: 12, completion_tokens: 5}`
- **THEN** the client receives the same `200` JSON body and the gateway records 12 input and 5 output tokens

### Requirement: Streaming SSE Pass-Through
For requests with `stream: true`, the gateway SHALL respond with `Content-Type: text/event-stream`
and forward each upstream SSE event to the client as it arrives, flushing after every event, and
terminate with `data: [DONE]`.

#### Scenario: Chunks forwarded incrementally
- **WHEN** the upstream emits three content chunks 100 ms apart
- **THEN** the client receives each chunk within a few milliseconds of the upstream emitting it, not buffered until the end

#### Scenario: Stream usage captured
- **WHEN** a streaming request is forwarded
- **THEN** the gateway requests `stream_options.include_usage: true` upstream and records the usage from the final usage chunk
- **AND** if the client did not itself request `include_usage`, that usage-only chunk is not forwarded to the client

### Requirement: Token Estimation Fallback
When an upstream response provides no usage data, the gateway SHALL estimate token counts as
`ceil(bytes / 4)` of the prompt message contents and the completion content, and mark the usage
as estimated.

#### Scenario: Provider omits stream usage
- **WHEN** a streaming upstream ends without any usage chunk
- **THEN** the gateway records estimated input/output token counts flagged `estimated=true`

### Requirement: Request Correlation and Health
The gateway SHALL assign each request a unique ID returned in the `X-Gateway-Request-Id` response
header and included in logs, and SHALL expose `GET /healthz` returning `200` without authentication.

#### Scenario: Health check
- **WHEN** a client calls `GET /healthz`
- **THEN** the gateway responds `200` with `{"status":"ok"}`

### Requirement: Request Body Size Limit
The gateway SHALL reject request bodies larger than a configurable limit (default 1 MiB).

#### Scenario: Oversize body
- **WHEN** a client sends a 5 MiB request body with the default limit
- **THEN** the gateway responds `413` and makes no upstream call

