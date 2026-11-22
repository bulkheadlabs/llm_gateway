# pii-redaction Specification

## Purpose
Pre-flight detection and masking of emails, phone numbers, payment cards, SSNs and secrets in chat messages using deterministic numbered placeholders, with optional per-key restoration of the original values in JSON and streamed responses, and no persistence of raw values.
## Requirements
### Requirement: Pre-Flight PII Redaction
When a virtual key has `pii_redaction: true`, the gateway SHALL replace detected sensitive values
with typed, numbered placeholders before the request is cached or sent upstream, in every request
field that carries free text: `messages[].content` (plain strings and `text` content parts), the
string values inside `messages[].tool_calls[].function.arguments` and
`messages[].function_call.arguments`, and the top-level `user` field. Tool-call arguments that are
JSON SHALL remain valid JSON after redaction.

#### Scenario: Email and phone redacted
- **WHEN** a message contains `Contact jane@acme.io or +1 415-555-0132`
- **THEN** the upstream receives `Contact [EMAIL_1] or [PHONE_1]`

#### Scenario: Tool-call arguments redacted
- **WHEN** an assistant message has a tool call with arguments `{"to":"bob@x.com"}`
- **THEN** the upstream receives arguments `{"to":"[EMAIL_1]"}`

#### Scenario: End-user identifier redacted
- **WHEN** the request has `"user": "jane@acme.io"`
- **THEN** the upstream receives `"user": "[EMAIL_1]"`

#### Scenario: Redaction disabled for key
- **WHEN** a virtual key has `pii_redaction: false`
- **THEN** message content is forwarded unchanged

#### Scenario: No PII present
- **WHEN** redaction is enabled and no detector matches
- **THEN** the forwarded messages are identical to the original messages

### Requirement: Supported Sensitive Data Categories
The gateway SHALL detect email addresses (`EMAIL`), phone numbers (`PHONE`), Luhn-valid payment
card numbers that start with a card brand digit 2-6 (`CARD`), US Social Security numbers (`SSN`),
and secrets (`SECRET`): API keys, bearer tokens of 8 or more characters, `key=value` and
`"key": "value"` secrets whose key names a credential (such as `api_key`, `password`, `token`),
Stripe keys and webhook secrets, AWS access keys (`AKIA…`, `ASIA…`), and high-entropy tokens.
Values SHALL be detected even when other numbers sit next to them. Detection SHALL use the shared
Bulkhead Labs detector (`github.com/bulkheadlabs/guardkit/pii`), so every guard finds the same
values in the same text.

#### Scenario: Luhn-valid card redacted
- **WHEN** a message contains `4111 1111 1111 1111`
- **THEN** it is replaced with `[CARD_1]`

#### Scenario: Card next to other numbers
- **WHEN** a message contains `card 4111 1111 1111 1111 123` or `order 12 4111111111111111`
- **THEN** the card number is replaced with `[CARD_1]` and the other numbers are kept

#### Scenario: Non-Luhn digit run not treated as card
- **WHEN** a message contains the 16-digit order number `1234 5678 9012 3456` that fails Luhn
- **THEN** it is not replaced with a `CARD` placeholder

#### Scenario: Luhn-valid number without a brand digit not treated as card
- **WHEN** a message contains `1700000000004`, a Luhn-valid 13-digit millisecond timestamp
- **THEN** it is not replaced with a `CARD` placeholder

#### Scenario: Invalid SSN ignored
- **WHEN** a message contains `000-12-3456`
- **THEN** it is not replaced with an `SSN` placeholder

#### Scenario: API key redacted
- **WHEN** a message contains `sk-proj-9fJ2kLm4Qx7Rt1Vb8Nw3Zy6Ap0Hd5Gs`
- **THEN** it is replaced with `[SECRET_1]`

#### Scenario: Key-value secret redacted
- **WHEN** a message contains `api_key=hunter2hunter2`
- **THEN** the value `hunter2hunter2` is replaced with `[SECRET_1]` and `api_key=` is kept

#### Scenario: Short bearer token redacted
- **WHEN** a message contains `Authorization: Bearer abcd1234`
- **THEN** `abcd1234` is replaced with `[SECRET_1]`

#### Scenario: UUID not treated as secret
- **WHEN** a message contains `550e8400-e29b-41d4-a716-446655440000`
- **THEN** it is not redacted

### Requirement: Deterministic Placeholder Numbering
Within a request, placeholders SHALL be numbered per category in order of first appearance across
all redacted fields, and identical original values SHALL map to the same placeholder. Numbers the
client already wrote as literal placeholders SHALL be skipped, so a generated placeholder never
matches text from the client.

#### Scenario: Repeated value reuses placeholder
- **WHEN** `a@x.com` appears in message 1 and again in message 3, and `b@y.com` appears in message 2
- **THEN** both occurrences of `a@x.com` become `[EMAIL_1]` and `b@y.com` becomes `[EMAIL_2]`

#### Scenario: Client-written placeholder skipped
- **WHEN** a message contains the literal text `[EMAIL_1]` and the address `jane@acme.io`
- **THEN** the address becomes `[EMAIL_2]` and the literal `[EMAIL_1]` is neither changed nor restored

#### Scenario: Overlapping detections
- **WHEN** a span matches both the card and phone detectors
- **THEN** it is redacted once as `CARD`

### Requirement: Reversible De-Anonymization
When a virtual key has `pii_restore: true`, the gateway SHALL replace placeholders in the
assistant response with the original values from the same request before returning it to the
client, in message content and tool-call arguments, for both JSON and streamed responses,
including placeholders split across stream chunks.

#### Scenario: Non-streaming restore
- **WHEN** the upstream answers `I emailed [EMAIL_1].` and `[EMAIL_1]` mapped to `jane@acme.io`
- **THEN** the client receives `I emailed jane@acme.io.`

#### Scenario: Placeholder split across SSE chunks
- **WHEN** the upstream streams deltas `"Sent to [EMA"` then `"IL_1] now"`
- **THEN** the client's concatenated deltas read `Sent to jane@acme.io now`

#### Scenario: Tool-call arguments restored
- **WHEN** the upstream returns a tool call with arguments `{"to":"[EMAIL_1]"}`, streamed or not
- **THEN** the client receives arguments `{"to":"jane@acme.io"}`

#### Scenario: Restore disabled
- **WHEN** `pii_restore` is false or unset
- **THEN** the client receives the placeholders unchanged

### Requirement: No Persistence of Raw PII
The gateway MUST NOT write original sensitive values or the placeholder mapping to logs, the
ledger, or the response cache; only per-category redaction counts MAY be recorded.

#### Scenario: Ledger stores counts only
- **WHEN** a request with two emails and one card is processed
- **THEN** the ledger row records a redaction count of 3 and contains none of the original values

