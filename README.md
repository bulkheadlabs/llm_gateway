# llm-gateway

An OpenAI-compatible proxy that sits between your apps and your LLM providers, shipped as one Go binary.
Change your app's base URL and every request is checked against a virtual key, scrubbed of PII before
it leaves your network, held to a dollar budget, logged with its cost, and failed over to another
provider when the first one is rate-limited or down.

> **Status: work in progress.** Everything under [What works today](#what-works-today) is built and tested.
> The response cache, the `/admin` dashboard and the benchmark suite are specified in
> [`openspec/changes/`](openspec/changes) but not built yet; see [Roadmap](#roadmap).

```text
 your app ──Bearer sk-gw-…──▶ llm-gateway ─────────────────────────────▶ provider A (primary)
 (OpenAI SDK,                 │ 1. virtual key + model allowlist      ╲  provider B (fallback)
  curl, agents)               │ 2. daily / monthly $ budget             ╲ provider C (fallback)
                              │ 3. PII redaction  (jane@acme.io → [EMAIL_1])
                              │ 4. route alias → provider, fail over on 429 / 5xx / timeout
                              │ 5. optional restore ([EMAIL_1] → jane@acme.io) in the reply
                              └─ 6. cost ledger ─────────────────────▶ gateway.db (SQLite, no prompt text)
```

## What works today

- **Drop-in endpoint.** `POST /v1/chat/completions`, JSON and SSE streaming, unknown request fields passed
  through untouched. Errors use OpenAI's `{"error": {...}}` envelope, so SDKs handle them normally.
- **Virtual keys.** Clients get `sk-gw-…` keys; the real provider keys stay in the gateway's environment and
  are never sent back. Each key has a model allowlist.
- **Model aliases.** Clients ask for `fast-classifier`; the config decides which provider and model serve it.
- **PII redaction.** Emails, phone numbers, Luhn-valid card numbers, US SSNs and common secrets (OpenAI and
  Anthropic-style keys, GitHub, Slack, AWS, Google keys, JWTs, bearer tokens) are replaced with numbered
  placeholders in messages, tool-call arguments and the `user` field before the request leaves.
  Detection is pattern-based (regular expressions plus checks such as Luhn), not a language model; names and
  street addresses are not detected.
- **Optional restore.** With `pii_restore: true`, placeholders in the reply are swapped back for the original
  values, including placeholders split across streamed chunks.
- **Budgets.** Hard per-key caps per UTC day and per UTC month. Over the cap, the request gets `402
  budget_exceeded` with an `X-Gateway-Budget-Reset` header and never reaches a provider. Spend survives restarts.
- **Failover.** Ordered fallbacks per alias, on `429`, `500`, `502`, `503`, a provider rejecting the gateway's
  own key (`401`/`403`), connection errors and timeouts, but never after the first byte of a reply has reached
  the client. Client errors such as `400` are returned
  as they are.
- **Cost ledger.** One SQLite row per request: key, alias, provider, model, tokens (estimated when the
  provider sends no usage), cost, latency, redaction count, attempts, error code. No prompt or completion text
  is stored.
- **One binary.** Pure Go, no CGO, embedded SQLite (WAL). ~18 MiB on Windows/amd64.

## Quickstart (no API keys needed)

The repo includes a mock OpenAI-compatible upstream and a config that uses it.
It answers `mock reply to: <your last message>`, so you can see exactly what the provider received.

Build with Go 1.27+:

```bash
make build            # or: go build -o bin/llm-gateway ./cmd/llm-gateway && go build -o bin/mock-upstream ./cmd/mock-upstream
```

Start the mock and the gateway in two terminals:

```bash
./bin/mock-upstream -addr :9000
```

```bash
./bin/llm-gateway -config examples/mock.yaml
```

**Redaction.** The provider only ever sees placeholders:

```bash
curl -s localhost:8081/v1/chat/completions \
  -H "Authorization: Bearer sk-gw-demo-redact" -H "Content-Type: application/json" \
  -d '{"model":"demo","messages":[{"role":"user","content":"Email jane@acme.io or call +1 415-555-0132"}]}'
```

```json
{"choices":[{"message":{"role":"assistant","content":"mock reply to: Email [EMAIL_1] or call [PHONE_1]"}, …}], …}
```

**Restore.** The same request with the `sk-gw-demo-restore` key: the provider still saw placeholders, but your
app gets the original values back:

```json
{"choices":[{"message":{"role":"assistant","content":"mock reply to: Email jane@acme.io or call +1 415-555-0132"}, …}], …}
```

**Failover.** `demo-failover`'s primary always answers `429`, so the fallback serves it:

```bash
curl -si localhost:8081/v1/chat/completions \
  -H "Authorization: Bearer sk-gw-demo-redact" -H "Content-Type: application/json" \
  -d '{"model":"demo-failover","messages":[{"role":"user","content":"hi"}]}' | grep -i x-gateway
```

```text
X-Gateway-Attempts: 2
X-Gateway-Model: mock-large
X-Gateway-Provider: mock
X-Gateway-Request-Id: req_a9c1cb7c2f926993cae3860c
```

**Budget.** The `sk-gw-demo-budget` key has a tiny daily cap. Its first request goes through; the next one is
refused before any provider is called:

```text
HTTP/1.1 402 Payment Required
X-Gateway-Budget-Reset: 2026-11-20T00:00:00Z

{"error":{"message":"daily budget … for key 'tiny-budget' is used up …","type":"insufficient_quota","code":"budget_exceeded"}}
```

Every one of those requests is now a row in `mock-gateway.db`:

```text
key_name            alias          provider  upstream_model  status  cost_usd    redactions  attempts  failover_from  error_code
redact-only         demo           mock      mock-small      200     0.00000900  2           1
redact-only         demo-failover  mock      mock-large      200     0.00005300  0           2         flaky
tiny-budget         demo                                     402     0           0           0                        budget_exceeded
```

## Use it from your app

Point any OpenAI client at the gateway and use a virtual key. The `model` is a route alias from your config.

Python:

```python
from openai import OpenAI

client = OpenAI(base_url="http://localhost:8081/v1", api_key="sk-gw-support-001")
reply = client.chat.completions.create(
    model="fast-classifier",
    messages=[{"role": "user", "content": "Classify: refund request from jane@acme.io"}],
)
print(reply.choices[0].message.content)
```

Node:

```js
import OpenAI from "openai";

const client = new OpenAI({ baseURL: "http://localhost:8081/v1", apiKey: "sk-gw-support-001" });
const reply = await client.chat.completions.create({
  model: "fast-classifier",
  messages: [{ role: "user", content: "Classify: refund request from jane@acme.io" }],
});
```

Streaming works the same way (`stream: true`).

## Run against real providers

Copy [`config.example.yaml`](config.example.yaml) to `config.yaml`, put provider keys in the environment
(never in the file), and start the gateway:

```bash
export OPENAI_API_KEY=sk-...
export GROQ_API_KEY=gsk_...
./bin/llm-gateway -config config.yaml
```

The gateway refuses to start if the config has unknown keys, a route names a missing provider, two virtual keys
collide, or a provider's `api_key_env` variable is unset. It logs JSON to stdout and shuts down gracefully on
SIGINT/SIGTERM, writing every queued ledger row before it exits.

## Configuration

| Key | Default | Meaning |
|---|---|---|
| `server.port` | `8081` | Listen port. |
| `server.db_path` | `./gateway.db` | SQLite ledger, created with its schema on first start. |
| `server.max_body_bytes` | `1048576` | Request body limit; larger requests get `413`. |
| `server.admin_user`, `admin_password` | | Reserved for the `/admin` dashboard (not built yet). |
| `providers.<name>.base_url` | required | OpenAI-compatible base URL, e.g. `https://api.openai.com/v1`. |
| `providers.<name>.api_key_env` | | Environment variable holding the provider key. Empty: no `Authorization` header (local models). |
| `providers.<name>.timeout_seconds` | `30` | Longest wait for the first byte, and between streamed chunks; not a limit on the whole reply. |
| `providers.<name>.connect_timeout_seconds` | `5` | Connection timeout; keep it short so failover is quick. |
| `providers.<name>.stream_usage` | `true` | Ask for usage on streams (`stream_options.include_usage`). Set `false` for providers that reject it; usage is then estimated. |
| `model_routes.<alias>.primary` | required | `{provider, model, input_cost_per_1m, output_cost_per_1m}`. Prices are USD per 1M tokens. |
| `model_routes.<alias>.fallbacks` | `[]` | Same shape, tried in order. |
| `virtual_keys[].name` / `key` | required | Name used in logs and the ledger; key must start with `sk-gw-`. |
| `virtual_keys[].allowed_models` | `[]` | Route aliases this key may call. |
| `virtual_keys[].max_daily_usd` / `max_monthly_usd` | unlimited | Spend caps per UTC day and UTC calendar month. `0` = unlimited. |
| `virtual_keys[].pii_redaction` | `false` | Redact PII and secrets before forwarding. |
| `virtual_keys[].pii_restore` | `false` | Put original values back into the reply (needs `pii_redaction`). |
| `virtual_keys[].cache_ttl_seconds` | `0` | Accepted but has no effect until the response cache is built. |

## API

| Endpoint | Purpose |
|---|---|
| `POST /v1/chat/completions` | Chat completions, JSON or SSE. Needs `Authorization: Bearer sk-gw-…`. |
| `GET /healthz` | Liveness: `{"status":"ok"}`. |

Response headers: `X-Gateway-Request-Id` on every response; `X-Gateway-Provider`, `X-Gateway-Model` and
`X-Gateway-Attempts` when a provider answered; `X-Gateway-Budget-Reset` on a `402`.

| Status | `error.code` | When |
|---|---|---|
| `400` | `invalid_json`, `invalid_request` | Bad body, or `model` / `messages` missing. |
| `401` | `invalid_api_key` | Missing or unknown virtual key. |
| `402` | `budget_exceeded` | Daily or monthly cap reached. |
| `403` | `model_not_allowed` | Alias not in the key's `allowed_models`. |
| `404` | `model_not_found`, `unknown_endpoint` | Unknown alias, or a `/v1` path other than chat completions. |
| `413` | `request_too_large` | Body over `server.max_body_bytes`. |
| `429` / `504` / `502` | `all_providers_failed` | Every target in a route with fallbacks failed: `429` (with the shortest `Retry-After`) if all were rate-limited, `504` if all timed out, otherwise `502`. |
| `502` | `upstream_auth_failed`, `upstream_response_too_large` | The provider rejected the gateway's key, or replied with more than 32 MiB. |
| `504` | `upstream_timeout` | A route's only target timed out. |

On a route with no fallbacks, a provider's own `429` or `5xx` response is passed through as it is.

## Ledger

`request_logs` in `server.db_path` holds one row per request. Query it with any SQLite client, or expose it
read-only to an AI assistant with [`mcp-sqlite-guard`](https://github.com/velocebackend/mcp_sqlite_guard),
which ships a preset for this database ("what did we spend today?").

```sql
SELECT key_name, ROUND(SUM(cost_usd), 4) AS usd, COUNT(*) AS requests
FROM request_logs
WHERE ts >= (unixepoch('now', 'start of day') * 1000)
GROUP BY key_name;
```

## Security notes and limitations

- **No content at rest.** The ledger stores counts, costs and codes, never prompts, completions or the
  values that were redacted. The placeholder-to-value map for `pii_restore` lives only in memory for the
  duration of one request.
- **Keys stay in the environment.** Provider keys are read from the variables named in `api_key_env` and
  replace the client's `Authorization` header on the way out; virtual keys never reach a provider.
- **Redaction is pattern-based.** It catches well-formed emails, phones, cards, SSNs and known secret formats.
  It does not catch names, addresses or free-text identifiers; don't treat it as a guarantee.
- **Budgets can overshoot slightly.** A request is checked before it is sent, and its cost is known only after
  it finishes, so requests already in flight when a key reaches its cap can push spend a little over it.
- **No TLS or rate limiting yet.** Run it on a private network or behind a reverse proxy that terminates TLS.
- **Change `admin_password`** from the example's `changeme` before the dashboard ships.

## Development

```bash
make test     # go test ./...
make race     # race detector (needs CGO and a C compiler)
make lint     # gofmt, go vet, staticcheck if installed
```

Specs live in [`openspec/specs/`](openspec/specs); planned work in [`openspec/changes/`](openspec/changes).

## Roadmap

- **Response cache**: exact-match caching for deterministic requests, with `cache_ttl_seconds` per key and
  the savings recorded in the ledger.
- **Admin dashboard**: `/admin` page for spend, cache savings, redactions and failovers.
- **Benchmarks**: the gateway's added latency and its throughput against the mock upstream, plus a Dockerfile.

## Related

- [`webhook-relay`](https://github.com/velocebackend/webhook-relay): webhook ingestion with retries and a
  dead-letter queue; its optional LLM step can point at this gateway.
- [`mcp-sqlite-guard`](https://github.com/velocebackend/mcp_sqlite_guard): read-only, audited MCP access to
  this gateway's ledger and the relay's job database.
