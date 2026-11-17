## ADDED Requirements

### Requirement: Reproducible Benchmark Harness
The repository SHALL include a scripted benchmark that starts the mock upstream and the gateway
with a benchmark config, runs load scenarios, and writes results (including CPU, OS, Go version,
and commit SHA) to `bench/RESULTS.md`.

#### Scenario: One-command benchmark run
- **WHEN** a developer runs `bench/run.sh` on a machine with Go and the load tool installed
- **THEN** `bench/RESULTS.md` is regenerated with every scenario's results and environment metadata

### Requirement: Measured Proxy Overhead
The benchmark SHALL report added latency p50 and p99 for cache-miss requests (with PII redaction
on and off) relative to calling the mock upstream directly, streaming time-to-first-byte overhead,
cache-hit throughput and latency, and peak gateway RSS.

#### Scenario: Overhead computed against baseline
- **WHEN** the cache-miss scenario completes
- **THEN** the results list gateway p50/p99, direct-to-mock p50/p99, and their difference

### Requirement: Performance Targets
The gateway SHALL meet these targets on a typical developer machine at moderate load: added p50
latency on cache miss under 2 ms, cache-hit p50 under 1 ms, and peak RSS under 64 MiB.

#### Scenario: Targets reported
- **WHEN** benchmark results are generated
- **THEN** each target is shown as met or not met next to the measured value

### Requirement: Static Release Binaries
The build SHALL produce static, CGO-free binaries for linux/amd64, linux/arm64, darwin/arm64, and
windows/amd64 that run with only a config file and environment variables.

#### Scenario: Release build
- **WHEN** a developer runs `make release`
- **THEN** four binaries are produced and their sizes are printed

### Requirement: Project README
The repository SHALL include a README covering purpose, architecture, quick start, OpenAI SDK
usage, a configuration reference, feature examples, benchmark results, security notes, and
known limitations.

#### Scenario: New user quick start
- **WHEN** a new user follows the README quick start with an OpenAI key
- **THEN** they can send a chat completion through the gateway using an unmodified OpenAI SDK with only `base_url` and API key changed
