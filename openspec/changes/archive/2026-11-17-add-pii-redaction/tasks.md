## 1. Detectors (`internal/pii`)
- [x] 1.1 Define detectors (`func(string) []Span{Start, End, Kind}`) run in priority order
- [x] 1.2 Email detector
- [x] 1.3 Phone detector (E.164, NANP `(555) 123-4567`, common dotted/dashed/spaced forms; min 10 digits)
- [x] 1.4 Card detector with Luhn check (13–19 digits, spaces/dashes allowed)
- [x] 1.5 SSN detector with invalid area/group/serial rejection
- [x] 1.6 Secret detector: known prefixes, `Bearer` tokens, JWTs, high-entropy mixed-class tokens; UUID allow-list
- [x] 1.7 Table-driven tests per detector with positives AND negatives (dates, order IDs, UUIDs, git SHAs, non-Luhn 16-digit numbers)

## 2. Redactor
- [x] 2.1 Overlap resolution by detector priority (SECRET → CARD → SSN → EMAIL → PHONE)
- [x] 2.2 Deterministic per-request numbering; same value → same placeholder
- [x] 2.3 Apply to `messages[].content` strings and `{"type":"text"}` content parts; leave other part types untouched
- [x] 2.4 Return redacted request + in-memory mapping + per-kind counts
- [x] 2.5 Tests: multi-message numbering, repeated values, mixed content parts, no-PII passthrough is byte-identical

## 3. Restorer
- [x] 3.1 Non-streaming: replace placeholders in `choices[].message.content`
- [x] 3.2 Streaming: carry-buffer restorer over `choices[].delta.content`, flush on `[DONE]`/finish
- [x] 3.3 Tests: placeholder split across 2 and 3 chunks, unknown placeholder left as-is, stream ending mid-placeholder

## 4. Wiring & config
- [x] 4.1 Add `pii_restore` (default false) to virtual key config; honor existing `pii_redaction`
- [x] 4.2 Insert redaction stage before cache/upstream and restore stage on the response path
- [x] 4.3 Expose redaction counts on the `Call` for the ledger; never log raw values or the mapping
- [x] 4.4 Integration test against mock upstream that asserts the upstream never receives raw PII
- [x] 4.5 Micro-benchmark: redaction of a 4 KiB prompt stays well under 1 ms
