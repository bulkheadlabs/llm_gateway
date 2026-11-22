// Package pii redacts sensitive values in chat requests with numbered
// placeholders and restores them in responses. Detection is guardkit's
// shared detector (github.com/bulkheadlabs/guardkit/pii), the same one the
// other Bulkhead Labs guards use.
package pii

import guardpii "github.com/bulkheadlabs/guardkit/pii"

// Kind is a category of sensitive data. Its string form is used in placeholders.
type Kind = guardpii.Kind

// Detected kinds.
const (
	Secret = guardpii.Secret
	Card   = guardpii.Card
	SSN    = guardpii.SSN
	Email  = guardpii.Email
	Phone  = guardpii.Phone
)
