## MODIFIED Requirements
### Requirement: Supported Sensitive Data Categories
The gateway SHALL detect email addresses (`EMAIL`), phone numbers (`PHONE`), Luhn-valid payment
card numbers that start with a card brand digit 2-6 (`CARD`), US Social Security numbers (`SSN`),
and secrets (`SECRET`): API keys, bearer tokens of 8 or more characters, `key=value` and
`"key": "value"` secrets whose key names a credential (such as `api_key`, `password`, `token`),
Stripe keys and webhook secrets, AWS access keys (`AKIA…`, `ASIA…`), and high-entropy tokens.
Values SHALL be detected even when other numbers sit next to them. Detection SHALL use the shared
Bulkhead Labs detector (`github.com/bulkheadlabs/guardkit/pii`), so every guard finds the same
values in the same text.

#### Scenario: Luhn-valid card redacted
- **WHEN** a message contains `4111 1111 1111 1111`
- **THEN** it is replaced with `[CARD_1]`

#### Scenario: Card next to other numbers
- **WHEN** a message contains `card 4111 1111 1111 1111 123` or `order 12 4111111111111111`
- **THEN** the card number is replaced with `[CARD_1]` and the other numbers are kept

#### Scenario: Non-Luhn digit run not treated as card
- **WHEN** a message contains the 16-digit order number `1234 5678 9012 3456` that fails Luhn
- **THEN** it is not replaced with a `CARD` placeholder

#### Scenario: Luhn-valid number without a brand digit not treated as card
- **WHEN** a message contains `1700000000004`, a Luhn-valid 13-digit millisecond timestamp
- **THEN** it is not replaced with a `CARD` placeholder

#### Scenario: Invalid SSN ignored
- **WHEN** a message contains `000-12-3456`
- **THEN** it is not replaced with an `SSN` placeholder

#### Scenario: API key redacted
- **WHEN** a message contains `sk-proj-9fJ2kLm4Qx7Rt1Vb8Nw3Zy6Ap0Hd5Gs`
- **THEN** it is replaced with `[SECRET_1]`

#### Scenario: Key-value secret redacted
- **WHEN** a message contains `api_key=hunter2hunter2`
- **THEN** the value `hunter2hunter2` is replaced with `[SECRET_1]` and `api_key=` is kept

#### Scenario: Short bearer token redacted
- **WHEN** a message contains `Authorization: Bearer abcd1234`
- **THEN** `abcd1234` is replaced with `[SECRET_1]`

#### Scenario: UUID not treated as secret
- **WHEN** a message contains `550e8400-e29b-41d4-a716-446655440000`
- **THEN** it is not redacted
