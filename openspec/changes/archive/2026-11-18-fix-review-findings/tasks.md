## 1. PII detection and redaction
- [x] 1.1 Card detector over digit groups (longest Luhn-valid run per starting group; groups of 3+ digits when joined)
- [x] 1.2 Phone matches trimmed when the regex swallowed following digits
- [x] 1.3 Numeric segments computed once per string and shared by card, SSN and phone detectors
- [x] 1.4 Redact string values in `tool_calls[].function.arguments` and `function_call.arguments` (JSON-aware, document order), and the top-level `user` field
- [x] 1.5 Reserve placeholder numbers already present in the client's text
- [x] 1.6 Restore placeholders in tool-call arguments (non-streaming and streamed, split across chunks)

## 2. Upstream forwarding
- [x] 2.1 Watchdog timeout: response headers and each body read within `timeout_seconds`
- [x] 2.2 Mid-stream failure ends with a `data: {"error": ...}` event, not a silent end
- [x] 2.3 Upstream `401`/`403` mapped to `502 upstream_auth_failed`
- [x] 2.4 Upstream bodies over 32 MiB rejected with `502 upstream_response_too_large`
- [x] 2.5 Provider `stream_usage: false` skips `stream_options` injection

## 3. Cleanup and tests
- [x] 3.1 `Call.RedactionTotal` stored once instead of re-summed
- [x] 3.2 Mock upstream modes `401`, `403`, `stall`, `strict`, `huge`
- [x] 3.3 Unit and integration tests for each fix
