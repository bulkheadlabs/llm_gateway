package pii

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/velocebackend/llm_gateway/internal/openai"
)

func parseReq(t *testing.T, s string) *openai.ChatRequest {
	t.Helper()
	var r openai.ChatRequest
	if err := json.Unmarshal([]byte(s), &r); err != nil {
		t.Fatal(err)
	}
	return &r
}

func TestRedactSpecExample(t *testing.T) {
	req := parseReq(t, `{"model":"m","messages":[{"role":"user","content":"Contact jane@acme.io or +1 415-555-0132"}]}`)
	red, m, err := RedactRequest(req)
	if err != nil {
		t.Fatal(err)
	}
	if got := red.Messages[0].ContentText(); got != "Contact [EMAIL_1] or [PHONE_1]" {
		t.Errorf("got %q", got)
	}
	if v, _ := m.Original("[EMAIL_1]"); v != "jane@acme.io" {
		t.Errorf("mapping EMAIL_1 = %q", v)
	}
	if got := req.Messages[0].ContentText(); !strings.Contains(got, "jane@acme.io") {
		t.Error("original request was modified")
	}
}

func TestRedactNumberingAcrossMessages(t *testing.T) {
	req := parseReq(t, `{"model":"m","messages":[
		{"role":"system","content":"owner a@x.com"},
		{"role":"user","content":"cc b@y.com and card 4111 1111 1111 1111"},
		{"role":"user","content":"again a@x.com"}
	]}`)
	red, m, err := RedactRequest(req)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"owner [EMAIL_1]", "cc [EMAIL_2] and card [CARD_1]", "again [EMAIL_1]"}
	for i, w := range want {
		if got := red.Messages[i].ContentText(); got != w {
			t.Errorf("message %d = %q, want %q", i, got, w)
		}
	}
	if m.Total() != 4 || m.Counts()[Email] != 3 || m.Counts()[Card] != 1 {
		t.Errorf("counts = %v total %d", m.Counts(), m.Total())
	}
}

func TestRedactContentParts(t *testing.T) {
	req := parseReq(t, `{"model":"m","messages":[{"role":"user","content":[
		{"type":"text","text":"mail jane@acme.io"},
		{"type":"image_url","image_url":{"url":"https://x/jane@acme.io.png"}},
		{"type":"text","text":"no pii here"}
	]}]}`)
	red, m, err := RedactRequest(req)
	if err != nil {
		t.Fatal(err)
	}
	var parts []map[string]any
	if err := json.Unmarshal(red.Messages[0].Content, &parts); err != nil {
		t.Fatal(err)
	}
	if parts[0]["text"] != "mail [EMAIL_1]" {
		t.Errorf("text part not redacted: %v", parts[0])
	}
	if url := parts[1]["image_url"].(map[string]any)["url"]; url != "https://x/jane@acme.io.png" {
		t.Errorf("non-text part modified: %v", url)
	}
	if parts[2]["text"] != "no pii here" {
		t.Errorf("clean part changed: %v", parts[2])
	}
	if m.Total() != 1 {
		t.Errorf("total = %d", m.Total())
	}
}

func TestRedactNoPIIIsByteIdentical(t *testing.T) {
	in := `{"model":"m","messages":[{"role":"user","content":"Hello <b>world</b> & friends"},{"role":"user","content":[{"type":"text","text":"plain"}]},{"role":"assistant","content":null}]}`
	req := parseReq(t, in)
	red, m, err := RedactRequest(req)
	if err != nil {
		t.Fatal(err)
	}
	if m.Total() != 0 {
		t.Fatalf("unexpected redactions: %v", m.Counts())
	}
	for i := range req.Messages {
		if !bytes.Equal(red.Messages[i].Content, req.Messages[i].Content) {
			t.Errorf("message %d bytes changed: %s -> %s", i, req.Messages[i].Content, red.Messages[i].Content)
		}
	}
	a, _ := json.Marshal(req)
	b, _ := json.Marshal(red)
	if !bytes.Equal(a, b) {
		t.Errorf("encoded request changed:\n%s\n%s", a, b)
	}
}

func TestRedactKeepsHTMLUnescaped(t *testing.T) {
	req := parseReq(t, `{"model":"m","messages":[{"role":"user","content":"<p>jane@acme.io & co</p>"}]}`)
	red, _, err := RedactRequest(req)
	if err != nil {
		t.Fatal(err)
	}
	if got := string(red.Messages[0].Content); got != `"<p>[EMAIL_1] & co</p>"` {
		t.Errorf("content = %s", got)
	}
}

func TestRedactToolCallsAndUser(t *testing.T) {
	req := parseReq(t, `{"model":"m","user":"jane@acme.io","messages":[
		{"role":"user","content":"email bob"},
		{"role":"assistant","content":null,"tool_calls":[{"id":"c1","type":"function","function":{"name":"send","arguments":"{\"to\":\"bob@x.com\",\"note\":\"line\\n4111 1111 1111 1111\",\"n\":1.50,\"ok\":true,\"tags\":[\"a\",null]}"}}]},
		{"role":"assistant","function_call":{"name":"legacy","arguments":"not json bob@x.com"}}]}`)
	red, m, err := RedactRequest(req)
	if err != nil {
		t.Fatal(err)
	}
	out, _ := json.Marshal(red)
	for _, raw := range []string{"jane@acme.io", "bob@x.com", "4111 1111"} {
		if bytes.Contains(out, []byte(raw)) {
			t.Errorf("raw %q forwarded: %s", raw, out)
		}
	}
	if m.Total() != 4 {
		t.Errorf("total = %d, want 4 (email in each of the two calls, card, user)", m.Total())
	}
	if got := red.Extra["user"]; string(got) != `"[EMAIL_2]"` {
		t.Errorf("user = %s", got)
	}
	var calls []struct {
		Function struct{ Arguments string } `json:"function"`
	}
	if err := json.Unmarshal(red.Messages[1].Extra["tool_calls"], &calls); err != nil {
		t.Fatal(err)
	}
	var args map[string]any
	if err := json.Unmarshal([]byte(calls[0].Function.Arguments), &args); err != nil {
		t.Fatalf("arguments no longer JSON: %v: %s", err, calls[0].Function.Arguments)
	}
	if args["to"] != "[EMAIL_1]" || args["note"] != "line\n[CARD_1]" || args["n"] != 1.5 || args["ok"] != true {
		t.Errorf("arguments = %v", args)
	}
	if !strings.Contains(calls[0].Function.Arguments, `"n":1.50`) {
		t.Errorf("number text not preserved: %s", calls[0].Function.Arguments)
	}
	if !bytes.Contains(req.Messages[1].Extra["tool_calls"], []byte("bob@x.com")) || !bytes.Contains(req.Extra["user"], []byte("jane")) {
		t.Error("original request was modified")
	}
}

func TestRedactSkipsUserWrittenPlaceholders(t *testing.T) {
	req := parseReq(t, `{"model":"m","messages":[{"role":"user","content":"Fill [EMAIL_1] and [EMAIL_3] in the template, then send it to jane@acme.io and bob@x.com"}]}`)
	red, m, err := RedactRequest(req)
	if err != nil {
		t.Fatal(err)
	}
	want := "Fill [EMAIL_1] and [EMAIL_3] in the template, then send it to [EMAIL_2] and [EMAIL_4]"
	if got := red.Messages[0].ContentText(); got != want {
		t.Errorf("got  %q\nwant %q", got, want)
	}
	if got := m.RestoreString("[EMAIL_1] [EMAIL_2]"); got != "[EMAIL_1] jane@acme.io" {
		t.Errorf("restore = %q", got)
	}
}

func TestRewriteJSONStringsRejectsNonDocuments(t *testing.T) {
	for _, in := range []string{`{} {}`, `{"a":1`, `not json`, ``} {
		if _, _, err := rewriteJSONStrings([]byte(in), func(s string) (string, bool) { return s, false }); err == nil {
			t.Errorf("%q: expected error", in)
		}
	}
}
