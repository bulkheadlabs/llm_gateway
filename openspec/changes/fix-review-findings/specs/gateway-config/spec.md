## ADDED Requirements
### Requirement: Provider Timeout and Stream Usage Settings
A provider's `timeout_seconds` SHALL bound how long the gateway waits for the response headers
and then for each further piece of the response body; it SHALL NOT bound the total duration of a
response that keeps arriving. A provider's optional `stream_usage` (default `true`) SHALL control
whether streaming requests to it are sent with `stream_options.include_usage: true`.

#### Scenario: Slow first byte
- **WHEN** a provider with `timeout_seconds: 1` sends no response headers within 1 s
- **THEN** the client receives `504` with error code `upstream_timeout`

#### Scenario: Stream usage disabled
- **WHEN** a provider declares `stream_usage: false`
- **THEN** streaming requests to it carry only the client's own `stream_options`, if any
