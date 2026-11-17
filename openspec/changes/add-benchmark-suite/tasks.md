## 1. Benchmark harness
- [ ] 1.1 Add mock-upstream knobs: fixed latency (`-latency`), response size, SSE chunk count/interval
- [ ] 1.2 `bench/config.bench.yaml`: providers pointing at the mock, one cacheable and one non-cacheable key, PII on/off
- [ ] 1.3 Baseline: load test the mock directly (no gateway) to get reference p50/p99
- [ ] 1.4 Cache-miss scenario through the gateway (PII on and off) at fixed RPS; compute added latency = gateway − baseline
- [ ] 1.5 Cache-hit scenario: max sustainable RPS and p50/p99
- [ ] 1.6 Streaming scenario: time-to-first-byte overhead vs direct
- [ ] 1.7 Record peak RSS of the gateway process during each run
- [ ] 1.8 `bench/run.sh` (and `run.ps1`) producing `bench/RESULTS.md` with CPU, OS, Go version, commit SHA

## 2. Go micro-benchmarks
- [ ] 2.1 `BenchmarkRedact4KiB`, `BenchmarkCacheKey`, `BenchmarkCacheHitHandler`, `BenchmarkSSEForward`
- [ ] 2.2 Add `make bench` running `go test -bench . -benchmem ./...`

## 3. Release build
- [ ] 3.1 `make release`: `CGO_ENABLED=0`, `-trimpath -ldflags "-s -w"`, four OS/arch targets; print sizes
- [ ] 3.2 Minimal `Dockerfile` (distroless/static) with `/data` volume for the DB
- [ ] 3.3 Version info via `-ldflags -X` and `--version` flag

## 4. README
- [ ] 4.1 Pitch & the three problems solved; architecture diagram
- [ ] 4.2 Quick start (build, `config.example.yaml`, env vars, run) and OpenAI SDK snippets (Python, JS, curl)
- [ ] 4.3 Feature walkthroughs with curl: PII redaction, cache HIT header, budget 402, failover headers, dashboard
- [ ] 4.4 Config reference table for every field
- [ ] 4.5 Benchmark results table linked to `bench/RESULTS.md`
- [ ] 4.6 Security notes (no raw PII persisted, keys from env, change admin password) and limitations (budget overshoot, regex PII scope)
- [ ] 4.7 "Pairs with webhook-relay" section
