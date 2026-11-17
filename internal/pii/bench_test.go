package pii

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/velocebackend/llm_gateway/internal/openai"
)

// prompt4KiB builds a ~4 KiB support-ticket style prompt with a few PII values.
func prompt4KiB(withPII bool) string {
	para := "The customer reports that the dashboard export fails intermittently after the last release. " +
		"They tried clearing the cache, re-authenticating and switching browsers without success. "
	var b strings.Builder
	for b.Len() < 4096 {
		b.WriteString(para)
	}
	if withPII {
		b.WriteString("Contact jane@acme.io or +1 415-555-0132. Card 4111 1111 1111 1111. Key sk-proj-9fJ2kLm4Qx7Rt1Vb8Nw3Zy6Ap0Hd5Gs.")
	}
	return b.String()
}

func benchReq(b *testing.B, content string) *openai.ChatRequest {
	raw, _ := json.Marshal(map[string]any{
		"model":    "m",
		"messages": []any{map[string]string{"role": "user", "content": content}},
	})
	var req openai.ChatRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		b.Fatal(err)
	}
	return &req
}

func BenchmarkRedact4KiB(b *testing.B) {
	req := benchReq(b, prompt4KiB(true))
	b.SetBytes(int64(len(req.Messages[0].Content)))
	b.ReportAllocs()
	for b.Loop() {
		if _, m, err := RedactRequest(req); err != nil || m.Total() != 4 {
			b.Fatalf("total=%d err=%v", m.Total(), err)
		}
	}
}

func BenchmarkRedact4KiBClean(b *testing.B) {
	req := benchReq(b, prompt4KiB(false))
	b.SetBytes(int64(len(req.Messages[0].Content)))
	b.ReportAllocs()
	for b.Loop() {
		if _, _, err := RedactRequest(req); err != nil {
			b.Fatal(err)
		}
	}
}
