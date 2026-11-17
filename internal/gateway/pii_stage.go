package gateway

import (
	"net/http"

	"github.com/velocebackend/llm_gateway/internal/openai"
	"github.com/velocebackend/llm_gateway/internal/pii"
	"github.com/velocebackend/llm_gateway/internal/router"
)

// RedactPII is the pre-flight PII stage. For keys with pii_redaction it
// replaces sensitive values in the request messages with placeholders before
// anything downstream (cache, upstream) sees them. For keys with pii_restore
// it also installs response hooks that put the original values back.
//
// The placeholder mapping stays in this function's scope and the response
// hooks; only per-kind counts are recorded on the Call.
func RedactPII(c *Call, next Next) error {
	if c.Key == nil || !c.Key.PIIRedaction {
		return next(c)
	}
	redacted, m, err := pii.RedactRequest(c.Req)
	if err != nil {
		return openai.NewError(http.StatusBadRequest, openai.TypeInvalidRequest, "invalid_message_content",
			"could not parse message content: "+err.Error())
	}
	c.Req = redacted
	if m.Total() == 0 {
		return next(c)
	}
	c.Redactions = m.Counts()
	if c.Key.PIIRestore {
		c.Hooks = router.Hooks{Body: m.RestoreBody, Stream: m.NewStreamRestorer()}
	}
	return next(c)
}

// RedactionTotal is the number of PII replacements made for this call.
func (c *Call) RedactionTotal() int {
	n := 0
	for _, v := range c.Redactions {
		n += v
	}
	return n
}
