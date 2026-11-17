# Change: Add pre-flight PII redaction and reversible de-anonymization

## Why
Sending raw customer data (emails, phone numbers, card numbers, SSNs, API keys) to third-party
LLM APIs violates HIPAA/GDPR and internal security policies. The gateway must scrub these before
bytes leave the server, while keeping the caller's UX intact. Milestone 2 of the plan.

## What Changes
- Deterministic detectors for emails, phone numbers, Luhn-validated card numbers, SSNs, and
  high-entropy secrets / bearer tokens.
- Pre-flight redaction of `messages[].content` (string and text content parts) into numbered
  placeholders (`[EMAIL_1]`, `[PHONE_1]`, `[CARD_1]`, `[SSN_1]`, `[SECRET_1]`).
- Optional per-key reversible restore of placeholders in the response (JSON and SSE, handling
  placeholders split across stream chunks).
- Per-key `pii_redaction` toggle and new `pii_restore` toggle; redaction counts exposed to the ledger.

## Impact
- Affected specs: `pii-redaction` (new)
- Affected code: `internal/pii`, pipeline wiring in the chat handler, `internal/config` (new key field)
- Depends on: `add-gateway-foundation`
