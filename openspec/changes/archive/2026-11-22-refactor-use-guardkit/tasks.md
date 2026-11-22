## 1. Dependency
- [x] 1.1 Require `github.com/bulkheadlabs/guardkit v0.1.0`; record `BenchmarkRedact4KiB` before the change

## 2. PII detection
- [x] 2.1 Remove `internal/pii/detect.go` and `detect_test.go`; redact with `guardkit/pii.Detect`
- [x] 2.2 Alias `Kind` and the kind constants to guardkit's; keep `Mapping`, placeholders, restore, stream restore and `jsonwalk.go`
- [x] 2.3 Test that every kind guardkit detects is matched by the restore regex and fits the stream hold-back bound
- [x] 2.4 Tests for the behaviour changes through redaction and restore (card brand digit, `key=value`, short bearer, Stripe, AWS `ASIA`)

## 3. Virtual key lookup
- [x] 3.1 `auth.Keys` as `tokenauth.Set[*config.VirtualKey]`; `BearerToken` via `tokenauth.BearerToken`

## 4. Docs
- [x] 4.1 README: guardkit, one-time `GOPRIVATE` setup, detection changes
- [x] 4.2 `openspec/project.md`: guardkit dependency and setup

## 5. Verification
- [x] 5.1 `gofmt -l .`, `go vet ./...`, staticcheck v0.8.2, `go test -race ./...`, `go build ./...`
- [x] 5.2 Compare `BenchmarkRedact4KiB` with the baseline
- [x] 5.3 `openspec validate refactor-use-guardkit --strict`
