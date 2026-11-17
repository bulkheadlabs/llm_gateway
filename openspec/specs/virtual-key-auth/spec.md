# virtual-key-auth Specification

## Purpose
Authenticating clients with gateway-issued `sk-gw-` virtual keys, enforcing each key's model allow-list, and keeping real provider credentials isolated from clients.
## Requirements
### Requirement: Virtual Key Authentication
The gateway SHALL authenticate every `/v1/*` request using a bearer token in the
`Authorization` header that matches a configured virtual key, comparing keys in constant time.

#### Scenario: Valid virtual key
- **WHEN** a request carries `Authorization: Bearer sk-gw-support-001` and that key is configured
- **THEN** the request proceeds and is attributed to the key's `name`

#### Scenario: Missing or unknown key
- **WHEN** a request has no `Authorization` header or an unknown key
- **THEN** the gateway responds `401` with an OpenAI-style error of code `invalid_api_key` and makes no upstream call

### Requirement: Model Allow-List
The gateway SHALL only permit a virtual key to call model aliases listed in its `allowed_models`.

#### Scenario: Disallowed model alias
- **WHEN** key `support-bot-prod` (allowed: `fast-classifier`) requests model `gpt-4o`
- **THEN** the gateway responds `403` with error code `model_not_allowed` and makes no upstream call

### Requirement: Upstream Credential Isolation
The gateway MUST NOT forward the client's `Authorization` header or virtual key upstream; it
SHALL replace it with the selected provider's real credential.

#### Scenario: Header replaced on forward
- **WHEN** an authenticated request is forwarded to provider `openai`
- **THEN** the upstream request carries `Authorization: Bearer <OPENAI_API_KEY value>` and no trace of the virtual key

