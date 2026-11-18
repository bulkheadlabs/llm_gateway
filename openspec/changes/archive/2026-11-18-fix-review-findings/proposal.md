# Change: Fix code review findings in PII redaction and upstream forwarding

## Why
A review of the foundation and PII redaction changes found PII that still reached providers
(cards next to other numbers, tool-call arguments, the `user` field), placeholders that collide
with text the client wrote, streams cut off by the provider timeout, and upstream responses that
mislead clients (provider 401/403 relayed as client auth errors, oversized bodies truncated into
invalid JSON). Some OpenAI-compatible providers also reject `stream_options`.

## What Changes
- Card detection tries every digit-group boundary, so a card next to other numbers is redacted.
  Phone matches drop trailing groups the regex swallowed.
- Redaction also covers string values in assistant `tool_calls` / `function_call` arguments and
  the top-level `user` field. Restore also covers tool-call arguments (JSON and streamed).
- Placeholder numbers the client already wrote literally (`[EMAIL_1]`) are skipped.
- `timeout_seconds` bounds the wait for response headers and each gap between body reads, not the
  total response time. A stream that fails mid-way ends with an OpenAI error event.
- Upstream `401`/`403` become `502 upstream_auth_failed`; bodies over 32 MiB become
  `502 upstream_response_too_large`.
- New provider option `stream_usage` (default `true`) to stop adding `stream_options`.
- Numeric segments are found once per string and shared by the digit detectors.

## Impact
- Affected specs: `pii-redaction`, `chat-proxy`, `gateway-config`
- Affected code: `internal/pii`, `internal/router`, `internal/openai`, `internal/config`,
  `internal/gateway`, `internal/mockupstream`
- `add-provider-failover` task 1.3 updated: the overall request is no longer bounded by
  `timeout_seconds`.
