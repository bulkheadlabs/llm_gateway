# Change: Add benchmark suite and portfolio README

## Why
The project's pitch rests on "low overhead, sub-millisecond cache hits, small footprint". Those
claims need reproducible numbers and clear documentation. Milestone 4 of the plan.

## What Changes
- Reproducible benchmark harness: gateway + `cmd/mock-upstream` (fixed-latency mode) driven by
  `vegeta` (or `hey`), measuring added proxy latency p50/p99 on cache miss, cache-hit throughput,
  streaming time-to-first-byte overhead, and peak RSS.
- `bench/` scripts and a results file committed with machine/Go version metadata.
- `README.md`: pitch, architecture diagram, quick start, config reference, SDK examples, curl
  examples for each feature, benchmark table, security notes, `webhook-relay` pairing.
- Release build: static binaries for linux/amd64, linux/arm64, darwin/arm64, windows/amd64 with
  size reported; optional minimal Dockerfile.

## Impact
- Affected specs: `performance-benchmarks` (new)
- Affected code: `bench/`, `cmd/mock-upstream` (latency/size knobs), `README.md`, `Makefile`, `Dockerfile`
- Depends on: all previous changes
