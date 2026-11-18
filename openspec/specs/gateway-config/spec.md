# gateway-config Specification

## Purpose
Loading, defaulting and validating `config.yaml` (server, providers, model routes, virtual keys) at startup, with provider credentials taken only from the environment.
## Requirements
### Requirement: YAML Configuration Loading
The gateway SHALL load its configuration from a YAML file whose path is given by the `-config`
flag (default `./config.yaml`), containing `server`, `providers`, `model_routes`, and
`virtual_keys` sections.

#### Scenario: Valid configuration starts the server
- **WHEN** the gateway starts with a valid config file
- **THEN** it listens on `server.port` and logs the number of providers, routes, and virtual keys loaded

#### Scenario: Missing config file
- **WHEN** the config path does not exist
- **THEN** the process exits with a non-zero status and an error naming the missing path

### Requirement: Configuration Defaults
The gateway SHALL apply defaults for omitted optional values: `server.port` 8081,
`server.db_path` `./gateway.db`, and provider `timeout_seconds` 30.

#### Scenario: Port omitted
- **WHEN** `server.port` is not set
- **THEN** the gateway listens on port 8081

### Requirement: Provider Credentials From Environment
Provider API keys SHALL be read only from the environment variable named by `api_key_env`; an
empty `api_key_env` SHALL mean the provider is called without an `Authorization` header.
Provider keys MUST NOT be written to logs.

#### Scenario: Required key variable unset
- **WHEN** a provider declares `api_key_env: "OPENAI_API_KEY"` and that variable is unset or empty
- **THEN** startup fails with an error naming the provider and the variable

#### Scenario: Keyless local provider
- **WHEN** a provider declares `api_key_env: ""`
- **THEN** requests to that provider are sent without an `Authorization` header

### Requirement: Startup Validation
The gateway SHALL validate the configuration at startup and refuse to start if any route
references an unknown provider, any route lacks a primary target, any cost is negative, any
virtual key is duplicated or lacks the `sk-gw-` prefix, or any `allowed_models` entry references
an unknown route.

#### Scenario: Route references unknown provider
- **WHEN** a route's primary or fallback uses provider `foo` that is not defined under `providers`
- **THEN** startup fails with an error naming the route and the unknown provider

#### Scenario: Duplicate virtual key
- **WHEN** two `virtual_keys` entries share the same `key`
- **THEN** startup fails with an error naming both entries

### Requirement: Provider Timeout and Stream Usage Settings
A provider's `connect_timeout_seconds` (default 5) SHALL bound establishing the connection to it.
A provider's `timeout_seconds` SHALL bound how long the gateway waits for the response headers
and then for each further piece of the response body; it SHALL NOT bound the total duration of a
response that keeps arriving. A provider's optional `stream_usage` (default `true`) SHALL control
whether streaming requests to it are sent with `stream_options.include_usage: true`.

#### Scenario: Slow first byte
- **WHEN** a provider with `timeout_seconds: 1` sends no response headers within 1 s
- **THEN** the client receives `504` with error code `upstream_timeout`

#### Scenario: Connect timeout default
- **WHEN** a provider omits `connect_timeout_seconds`
- **THEN** connecting to it times out after 5 s

#### Scenario: Stream usage disabled
- **WHEN** a provider declares `stream_usage: false`
- **THEN** streaming requests to it carry only the client's own `stream_options`, if any

