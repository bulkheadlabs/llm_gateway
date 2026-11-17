package gateway_test

import (
	"bytes"
	"encoding/json"
	"strings"
	"sync"
	"testing"

	"github.com/velocebackend/llm_gateway/internal/mockupstream"
	"github.com/velocebackend/llm_gateway/internal/pii"
)

// syncBuffer is a goroutine-safe log sink.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

var rawPII = []string{
	"jane@acme.io",
	"4111 1111 1111 1111",
	"+1 415-555-0132",
	"sk-proj-9fJ2kLm4Qx7Rt1Vb8Nw3Zy6Ap0Hd5Gs",
	"123-45-6789",
}

func chatBody(t *testing.T, stream bool, msgs ...string) string {
	t.Helper()
	var messages []map[string]string
	for i, m := range msgs {
		role := "user"
		if i == 0 && len(msgs) > 1 {
			role = "system"
		}
		messages = append(messages, map[string]string{"role": role, "content": m})
	}
	b, _ := json.Marshal(map[string]any{"model": "fast", "stream": stream, "messages": messages})
	return string(b)
}

func TestPIINeverReachesUpstream(t *testing.T) {
	logs := &syncBuffer{}
	e := setupWithLog(t, nil, logs)
	resp := e.post(t, piiRedactKey, chatBody(t, false,
		"Customer jane@acme.io, card 4111 1111 1111 1111",
		"Call +1 415-555-0132, key sk-proj-9fJ2kLm4Qx7Rt1Vb8Nw3Zy6Ap0Hd5Gs, ssn 123-45-6789, cc jane@acme.io",
	))
	body := readAll(t, resp.Body)
	if resp.StatusCode != 200 {
		t.Fatalf("status %d: %s", resp.StatusCode, body)
	}

	rec, _ := e.mock.Last()
	up := string(rec.Body)
	for _, v := range rawPII {
		if strings.Contains(up, v) {
			t.Errorf("raw value %q reached upstream: %s", v, up)
		}
	}
	for _, ph := range []string{"[EMAIL_1]", "[CARD_1]", "[PHONE_1]", "[SECRET_1]", "[SSN_1]"} {
		if !strings.Contains(up, ph) {
			t.Errorf("placeholder %s missing upstream: %s", ph, up)
		}
	}
	if strings.Contains(up, "[EMAIL_2]") {
		t.Errorf("repeated email got a new placeholder: %s", up)
	}

	// Without pii_restore the client sees placeholders, not originals.
	if strings.Contains(body, "jane@acme.io") || !strings.Contains(body, "[PHONE_1]") {
		t.Errorf("client body: %s", body)
	}

	c := e.call(t)
	want := map[pii.Kind]int{pii.Email: 2, pii.Card: 1, pii.Phone: 1, pii.Secret: 1, pii.SSN: 1}
	for k, n := range want {
		if c.Redactions[k] != n {
			t.Errorf("redactions[%s] = %d, want %d (all %v)", k, c.Redactions[k], n, c.Redactions)
		}
	}

	out := logs.String()
	for _, v := range rawPII {
		if strings.Contains(out, v) {
			t.Errorf("raw value %q in logs", v)
		}
	}
	if !strings.Contains(out, `"redactions":6`) {
		t.Errorf("redaction count not logged: %s", out)
	}
}

func TestPIIRestoreNonStreaming(t *testing.T) {
	e := setup(t, nil)
	resp := e.post(t, piiRestoreKey, chatBody(t, false, "mail jane@acme.io"))
	body := readAll(t, resp.Body)
	var parsed struct {
		Choices []struct {
			Message struct{ Content string } `json:"message"`
		} `json:"choices"`
		Usage map[string]int `json:"usage"`
	}
	if err := json.Unmarshal([]byte(body), &parsed); err != nil {
		t.Fatalf("%v: %s", err, body)
	}
	if got := parsed.Choices[0].Message.Content; got != "mock reply to: mail jane@acme.io" {
		t.Errorf("client content %q", got)
	}
	if parsed.Usage["total_tokens"] == 0 {
		t.Errorf("usage lost while restoring: %s", body)
	}
	rec, _ := e.mock.Last()
	if strings.Contains(string(rec.Body), "jane@acme.io") {
		t.Error("restore key leaked PII upstream")
	}
}

func TestPIIRestoreStreamingSplitAcrossChunks(t *testing.T) {
	// 3-byte chunks split "[EMAIL_1]" across several SSE events.
	e := setup(t, &mockupstream.Server{ChunkSize: 3})
	resp := e.post(t, piiRestoreKey, chatBody(t, true, "to jane@acme.io now"))
	events := sseEvents(t, resp.Body)
	if events[len(events)-1] != "[DONE]" {
		t.Fatalf("stream not terminated: %v", events)
	}
	var text strings.Builder
	for _, ev := range events[:len(events)-1] {
		var chunk struct {
			Choices []struct {
				Delta struct{ Content string } `json:"delta"`
			} `json:"choices"`
		}
		if err := json.Unmarshal([]byte(ev), &chunk); err != nil {
			t.Fatalf("bad chunk %q", ev)
		}
		for _, c := range chunk.Choices {
			text.WriteString(c.Delta.Content)
		}
	}
	if got := text.String(); got != "mock reply to: to jane@acme.io now" {
		t.Errorf("reassembled %q", got)
	}
	c := e.call(t)
	if c.Result.Estimated || c.Result.Usage.CompletionTokens == 0 {
		t.Errorf("usage not captured with restore hook: %+v", c.Result.Usage)
	}
}

func TestPIIDisabledKeyForwardsUnchanged(t *testing.T) {
	e := setup(t, nil)
	e.post(t, clientKey, chatBody(t, false, "mail jane@acme.io"))
	rec, _ := e.mock.Last()
	if !strings.Contains(string(rec.Body), "jane@acme.io") {
		t.Errorf("key without pii_redaction was redacted: %s", rec.Body)
	}
	if c := e.call(t); c.RedactionTotal() != 0 {
		t.Errorf("redactions recorded: %v", c.Redactions)
	}
}

func TestPIIRedactionWithoutFindingsIsTransparent(t *testing.T) {
	e := setup(t, nil)
	body := `{"model":"fast","messages":[{"role":"user","content":"Hello <b>world</b> & friends"}],"seed":7}`
	e.post(t, piiRedactKey, body)
	rec, _ := e.mock.Last()
	var got, want map[string]any
	_ = json.Unmarshal(rec.Body, &got)
	_ = json.Unmarshal([]byte(body), &want)
	want["model"] = "up-model-a"
	if g, w := mustJSON(got), mustJSON(want); g != w {
		t.Errorf("clean request altered:\n got %s\nwant %s", g, w)
	}
}

func mustJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}
