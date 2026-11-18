package openai

import (
	"encoding/json"
	"net/http"
)

// Error types used in the OpenAI error envelope.
const (
	TypeInvalidRequest = "invalid_request_error"
	TypeAuthentication = "authentication_error"
	TypePermission     = "permission_error"
	TypeNotFound       = "not_found_error"
	TypeUpstream       = "upstream_error"
	TypeServer         = "server_error"
	// TypeInsufficientQuota is OpenAI's type for exhausted spend limits.
	TypeInsufficientQuota = "insufficient_quota"
)

// ErrorBody is the OpenAI-compatible error envelope.
type ErrorBody struct {
	Error ErrorDetail `json:"error"`
}

// ErrorDetail is the inner error object.
type ErrorDetail struct {
	Message string  `json:"message"`
	Type    string  `json:"type"`
	Code    *string `json:"code"`
}

// APIError is a gateway-originated error destined for the client.
type APIError struct {
	Status  int
	Type    string
	Code    string
	Message string
}

// NewError builds an APIError.
func NewError(status int, typ, code, msg string) *APIError {
	return &APIError{Status: status, Type: typ, Code: code, Message: msg}
}

func (e *APIError) Error() string { return e.Code + ": " + e.Message }

// Write sends the error to the client in the OpenAI envelope.
func (e *APIError) Write(w http.ResponseWriter) {
	WriteError(w, e.Status, e.Type, e.Code, e.Message)
}

// Envelope returns the error as an OpenAI JSON error envelope, as also sent
// in a `data:` event when a stream fails after it started.
func (e *APIError) Envelope() []byte {
	body := ErrorBody{Error: ErrorDetail{Message: e.Message, Type: e.Type}}
	if e.Code != "" {
		code := e.Code
		body.Error.Code = &code
	}
	b, _ := json.Marshal(body)
	return b
}

// WriteError writes an OpenAI-style JSON error response.
func WriteError(w http.ResponseWriter, status int, typ, code, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(append(NewError(status, typ, code, msg).Envelope(), '\n'))
}
