# pii-redaction Specification

## Purpose
Pre-flight detection and masking of emails, phone numbers, payment cards, SSNs and secrets in chat messages using deterministic numbered placeholders, with optional per-key restoration of the original values in JSON and streamed responses, and no persistence of raw values.
## Requirements
### Requirement: Pre-Flight PII Redaction
When a virtual key has `pii_redaction: true`, the gateway SHALL replace detected sensitive values
in `messages[].content` (plain strings and `text` content parts) with typed, numbered placeholders
before the request is cached or sent upstream.

#### Scenario: Email and phone redacted
- **WHEN** a message contains `Contact jane@acme.io or +1 415-555-0132`
- **THEN** the upstream receives `Contact [EMAIL_1] or [PHONE_1]`

#### Scenario: Redaction disabled for key
- **WHEN** a virtual key has `pii_redaction: false`
- **THEN** message content is forwarded unchanged

#### Scenario: No PII present
- **WHEN** redaction is enabled and no detector matches
- **THEN** the forwarded messages are identical to the original messages

### Requirement: Supported Sensitive Data Categories
The gateway SHALL detect email addresses (`EMAIL`), phone numbers (`PHONE`), Luhn-valid payment
card numbers (`CARD`), US Social Security numbers (`SSN`), and API keys / bearer tokens / high-entropy
secrets (`SECRET`).

#### Scenario: Luhn-valid card redacted
- **WHEN** a message contains `4111 1111 1111 1111`
- **THEN** it is replaced with `[CARD_1]`

#### Scenario: Non-Luhn digit run not treated as card
- **WHEN** a message contains the 16-digit order number `1234 5678 9012 3456` that fails Luhn
- **THEN** it is not replaced with a `CARD` placeholder

#### Scenario: Invalid SSN ignored
- **WHEN** a message contains `000-12-3456`
- **THEN** it is not replaced with an `SSN` placeholder

#### Scenario: API key redacted
- **WHEN** a message contains `sk-proj-9fJ2kLm4Qx7Rt1Vb8Nw3Zy6Ap0Hd5Gs`
- **THEN** it is replaced with `[SECRET_1]`

#### Scenario: UUID not treated as secret
- **WHEN** a message contains `550e8400-e29b-41d4-a716-446655440000`
- **THEN** it is not redacted

### Requirement: Deterministic Placeholder Numbering
Within a request, placeholders SHALL be numbered per category in order of first appearance across
all messages, and identical original values SHALL map to the same placeholder.

#### Scenario: Repeated value reuses placeholder
- **WHEN** `a@x.com` appears in message 1 and again in message 3, and `b@y.com` appears in message 2
- **THEN** both occurrences of `a@x.com` become `[EMAIL_1]` and `b@y.com` becomes `[EMAIL_2]`

#### Scenario: Overlapping detections
- **WHEN** a span matches both the card and phone detectors
- **THEN** it is redacted once as `CARD`

### Requirement: Reversible De-Anonymization
When a virtual key has `pii_restore: true`, the gateway SHALL replace placeholders in the
assistant response with the original values from the same request before returning it to the
client, for both JSON and streamed responses, including placeholders split across stream chunks.

#### Scenario: Non-streaming restore
- **WHEN** the upstream answers `I emailed [EMAIL_1].` and `[EMAIL_1]` mapped to `jane@acme.io`
- **THEN** the client receives `I emailed jane@acme.io.`

#### Scenario: Placeholder split across SSE chunks
- **WHEN** the upstream streams deltas `"Sent to [EMA"` then `"IL_1] now"`
- **THEN** the client's concatenated deltas read `Sent to jane@acme.io now`

#### Scenario: Restore disabled
- **WHEN** `pii_restore` is false or unset
- **THEN** the client receives the placeholders unchanged

### Requirement: No Persistence of Raw PII
The gateway MUST NOT write original sensitive values or the placeholder mapping to logs, the
ledger, or the response cache; only per-category redaction counts MAY be recorded.

#### Scenario: Ledger stores counts only
- **WHEN** a request with two emails and one card is processed
- **THEN** the ledger row records a redaction count of 3 and contains none of the original values

