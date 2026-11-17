## Context
Redaction sits between auth/budget and the cache/upstream stages. It must be fast (regex only, no
ML), deterministic (so cache keys are stable), and safe to log (no raw values persisted).

## Goals / Non-Goals
- Goals: high precision on the five listed categories; deterministic numbering; streaming-safe restore.
- Non-Goals: names/addresses/free-text NER, non-English phone formats beyond E.164 and common
  NANP/European layouts, redaction inside tool-call arguments or images.

## Decisions
- **Detector order and overlap.** Run detectors in priority order SECRET → CARD → SSN → EMAIL →
  PHONE; a span claimed by an earlier detector is not re-matched. This prevents a card number from
  also being tagged as a phone number.
- **Validation beyond regex.**
  - Cards: 13–19 digits allowing spaces/dashes, must pass Luhn.
  - SSN: `AAA-GG-SSSS`, rejecting area `000`, `666`, `9xx`, group `00`, serial `0000`.
  - Secrets: known prefixes (`sk-`, `sk-ant-`, `gh[pousr]_`, `xox[abprs]-`, `AKIA`, `AIza`,
    `Bearer <token>` (only the token is redacted), JWT `eyJ...`) OR any maximal run ≥ 24 chars
    of `[A-Za-z0-9_\-]` that contains upper case, lower case and digits, has Shannon entropy
    ≥ 3.5 bits/char, and switches character class on ≥ 40% of adjacent pairs. The class-switch
    rule keeps identifiers such as `getUserByIdAndStatusV2` or `OAuth2TokenRefreshHandlerV2`
    from being treated as secrets; UUIDs and hex-only strings (git SHAs, hashes) are excluded.
- **Performance.** Class-led regexes over the whole prompt cost a regex attempt per byte, so
  emails are anchored on `@`, generic tokens are hand-scanned, `Bearer` is pre-checked
  case-insensitively, and card/SSN/phone regexes only run over short numeric segments with
  enough digits. Measured on a 4 KiB prompt: ~70 µs with PII, ~31 µs without.
- **Deterministic numbering per request.** Placeholders are numbered per category in order of first
  appearance across all messages; the same original value always maps to the same placeholder
  within a request. This makes the redacted payload — and therefore the cache key — identical for
  requests whose PII differs only in values at the same positions.
- **Mapping lives only in memory** on the `Call` struct and is discarded after the response. It is
  never written to the ledger, cache, or logs.
- **Streaming restore with a carry buffer.** A placeholder can be split across SSE deltas
  (`"[EMA"` + `"IL_1]"`). The restorer keeps a tail buffer: emit everything up to the last `[`
  that could still begin a placeholder (max placeholder length ~12 chars); flush the remainder on
  the next chunk or at stream end. Emitted chunks keep the upstream chunk JSON shape with only
  `delta.content` rewritten.
- **Restore default off.** `pii_restore` defaults to `false`; enabling it is an explicit per-key
  choice, and config validation rejects `pii_restore: true` without `pii_redaction: true`.
- **Response hooks.** Restoration plugs into the router as response hooks (`Hooks.Body` for JSON,
  `Hooks.Stream` for SSE). Usage accounting still reads the original upstream bytes; chunks
  without content pass through byte-for-byte.

## Risks / Trade-offs
- False positives on long IDs/hashes in the secret detector → entropy + mixed-class rule and an
  allow-list of patterns (UUIDs are not redacted) keep this manageable; tests encode examples.
- The model may paraphrase or alter placeholders (e.g. `[Email 1]`) → those are not restored; acceptable for PoC.
- Restore buffering adds a few characters of latency to streams → negligible.
