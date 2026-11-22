## Context
guardkit v0.1.0 holds the detector merged from this gateway's `internal/pii/detect.go` (ported as
is) and `mcp-sqlite-guard`'s extra secret formats and card brand rule, with prefilters that keep
the 4 KiB cost at about this gateway's own (44 µs in guardkit's `BenchmarkDetect4KiB`). It also
holds `tokenauth.Set[T]`, the same SHA-256 + `subtle.ConstantTimeCompare` lookup `internal/auth`
used.

## Decisions
- **Spans only from guardkit.** The gateway calls `pii.Detect` and keeps its own replacement
  scheme: per-request numbered placeholders that the response is restored from. guardkit's
  `Scrubber` (fixed `[EMAIL]` or HMAC pseudonyms) does not fit reversible restore.
- **Type aliases keep the product API.** `internal/pii` declares `Kind = guardkit pii.Kind` and
  the five kind constants as aliases, so `Mapping.Counts`, `gateway.Call.Redactions` and their
  tests are unchanged.
- **Restore stays tied to the detected kinds.** The restore regex lists the five kinds; a test
  checks every kind guardkit detects is matched and fits the stream hold-back bound, so a new
  kind in a later guardkit version fails the build's tests instead of going unrestored.
- **Virtual keys.** `auth.Keys` is `tokenauth.Set[*config.VirtualKey]`. `Add` rejects empty and
  duplicate tokens, which `config.Validate` already rejects, so `NewKeys` panics on that error
  (an unvalidated config is a programming error) and names the key, never its token.
- **Ledger untouched.** It records costs without a hash chain; `guardkit/audit` is for chained
  audit ledgers.

## Risks / Trade-offs
- **Slower redaction.** `BenchmarkRedact4KiB` went from 45-47 µs to 59-61 µs per op (+28%), the
  PII-free variant from 27 µs to 39 µs; allocations from 19.5 KB to 24.6 KB per op (Windows 10,
  i5-8500, 6 runs each, old and new interleaved). guardkit's 44 µs `BenchmarkDetect4KiB` is the
  detector alone, while the 45 µs baseline included redaction. A CPU profile puts the difference
  in guardkit's `findKeyedSecrets` (about a quarter of the time): it lower-cases the whole text
  with `strings.ToLower` and scans the copy for needles on every call. That is a guardkit fix;
  60 µs per 4 KiB is still far below the proxy's low-millisecond overhead target.
- The detection changes above alter what upstreams see; they are listed in the README.
- Building needs SSH access to the private guardkit repository and the one-time `GOPRIVATE`
  setup; a machine without it fails at `go mod download`.
