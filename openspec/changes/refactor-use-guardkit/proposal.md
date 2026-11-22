# Change: Use guardkit for PII detection and virtual key lookup

## Why
Bulkhead Labs' three guards (`llm-gateway`, `mcp-sqlite-guard`, `mcp-docs-guard`) each carried
their own copy of the PII detector and the constant-time token lookup, and the detectors
disagreed at the edges. The shared parts now live in the private module
`github.com/bulkheadlabs/guardkit` (v0.1.0), whose detector merges this gateway's detector with
`mcp-sqlite-guard`'s. Using it here means one detector to fix and test, and the same answer from
every guard for the same text.

## What Changes
- `internal/pii/detect.go` and its detector tests are removed; redaction calls
  `guardkit/pii.Detect`, which returns the same spans and kind strings (`SECRET`, `CARD`, `SSN`,
  `EMAIL`, `PHONE`). The gateway keeps its own numbered placeholders (`[EMAIL_1]`), `Mapping`,
  restore, stream restore and JSON walking. The detector test cases run in guardkit unchanged.
- **Detection behaviour changes** (from the merged detector):
  - A Luhn-valid number is a card only if it starts with a brand digit 2-6; numbers starting
    with 0, 1, 7, 8 or 9 (timestamps, ids) are no longer redacted as `CARD`.
  - Newly detected as `SECRET`: `key=value` secrets (`api_key=…`, `"password": "…"`), bearer
    tokens from 8 characters (was 16), Stripe keys and webhook secrets, AWS `ASIA…` keys.
- `internal/auth` stores virtual keys in a `tokenauth.Set[*config.VirtualKey]` (same SHA-256
  digest comparison in constant time) and parses `Authorization` with `tokenauth.BearerToken`.
- The cost ledger is unchanged: it has no hash chain, so `guardkit/audit` does not apply.
- Building the gateway needs one-time Go setup for the private module (`GOPRIVATE` and an SSH
  `insteadOf` rewrite); README and `openspec/project.md` describe it.

## Impact
- Affected specs: `pii-redaction`
- Affected code: `internal/pii`, `internal/auth`, `go.mod`, README, `openspec/project.md`
- No config, API or ledger schema changes. Clients may see more `[SECRET_n]` placeholders and
  fewer `[CARD_n]` placeholders than before for the inputs listed above.
