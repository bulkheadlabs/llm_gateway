package pii

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func mappingFor(t *testing.T, text string) *Mapping {
	t.Helper()
	m := newMapping()
	if _, changed := m.RedactString(text); !changed {
		t.Fatalf("nothing redacted in %q", text)
	}
	return m
}

func TestRestoreString(t *testing.T) {
	m := mappingFor(t, "jane@acme.io and 4111 1111 1111 1111")
	got := m.RestoreString("I emailed [EMAIL_1]. Card [CARD_1]. Unknown [EMAIL_9] and [NOTE_1].")
	want := "I emailed jane@acme.io. Card 4111 1111 1111 1111. Unknown [EMAIL_9] and [NOTE_1]."
	if got != want {
		t.Errorf("got %q", got)
	}
}

func TestRestoreBody(t *testing.T) {
	m := mappingFor(t, "jane@acme.io")
	body := []byte(`{"id":"c1","object":"chat.completion","choices":[{"index":0,"message":{"role":"assistant","content":"I emailed [EMAIL_1] <ok>"},"finish_reason":"stop"}],"usage":{"prompt_tokens":3,"completion_tokens":4,"total_tokens":7}}`)
	out := m.RestoreBody(body)
	var parsed struct {
		ID      string `json:"id"`
		Choices []struct {
			Message struct {
				Role    string `json:"role"`
				Content string `json:"content"`
			} `json:"message"`
			FinishReason string `json:"finish_reason"`
		} `json:"choices"`
		Usage map[string]int `json:"usage"`
	}
	if err := json.Unmarshal(out, &parsed); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if parsed.Choices[0].Message.Content != "I emailed jane@acme.io <ok>" {
		t.Errorf("content = %q", parsed.Choices[0].Message.Content)
	}
	if parsed.ID != "c1" || parsed.Choices[0].Message.Role != "assistant" || parsed.Choices[0].FinishReason != "stop" || parsed.Usage["total_tokens"] != 7 {
		t.Errorf("other fields lost: %s", out)
	}

	plain := []byte(`{"choices":[{"message":{"content":"nothing to do"}}]}`)
	if got := m.RestoreBody(plain); string(got) != string(plain) {
		t.Errorf("unchanged body rewritten: %s", got)
	}
}

// chunkPayload builds a streaming chunk with optional content and finish reason.
func chunkPayload(content *string, finish string) []byte {
	delta := map[string]any{}
	if content != nil {
		delta["content"] = *content
	}
	var fr any
	if finish != "" {
		fr = finish
	}
	b, _ := json.Marshal(map[string]any{
		"id": "c1", "object": "chat.completion.chunk", "model": "m",
		"choices": []any{map[string]any{"index": 0, "delta": delta, "finish_reason": fr}},
	})
	return b
}

func ptr(s string) *string { return &s }

// streamText runs deltas through a restorer and returns the concatenated
// client-visible content, plus the number of payloads emitted.
func streamText(t *testing.T, r *StreamRestorer, payloads [][]byte) (string, int) {
	t.Helper()
	var all [][]byte
	for _, p := range payloads {
		all = append(all, r.Chunk(p))
	}
	all = append(all, r.Final()...)
	var b strings.Builder
	for _, p := range all {
		var c struct {
			Choices []struct {
				Delta struct {
					Content string `json:"content"`
				} `json:"delta"`
			} `json:"choices"`
		}
		if err := json.Unmarshal(p, &c); err != nil {
			t.Fatalf("bad payload %s: %v", p, err)
		}
		for _, ch := range c.Choices {
			b.WriteString(ch.Delta.Content)
		}
	}
	return b.String(), len(all)
}

func TestStreamRestoreSplitPlaceholder(t *testing.T) {
	cases := [][]string{
		{"Sent to [EMA", "IL_1] now"},
		{"Sent to [", "EMAIL", "_1] now"},
		{"Sent to [EMAIL_1", "] now"},
		{"Sent to [EMAIL_1] now"},
	}
	for _, deltas := range cases {
		m := mappingFor(t, "jane@acme.io")
		r := m.NewStreamRestorer()
		var payloads [][]byte
		for _, d := range deltas {
			payloads = append(payloads, chunkPayload(ptr(d), ""))
		}
		payloads = append(payloads, chunkPayload(nil, "stop"))
		got, _ := streamText(t, r, payloads)
		if got != "Sent to jane@acme.io now" {
			t.Errorf("%q -> %q", deltas, got)
		}
	}
}

func TestStreamRestoreLeavesNonPlaceholders(t *testing.T) {
	m := mappingFor(t, "jane@acme.io")
	r := m.NewStreamRestorer()
	deltas := []string{"array[0", "] and [NOTE", "] and [EMAIL_7] and [EMAIL_1]"}
	var payloads [][]byte
	for _, d := range deltas {
		payloads = append(payloads, chunkPayload(ptr(d), ""))
	}
	got, _ := streamText(t, r, payloads)
	if got != "array[0] and [NOTE] and [EMAIL_7] and jane@acme.io" {
		t.Errorf("got %q", got)
	}
}

func TestStreamEndingMidPlaceholder(t *testing.T) {
	m := mappingFor(t, "jane@acme.io")
	r := m.NewStreamRestorer()
	// No finish chunk: the held "[EMA" must still reach the client via Final.
	got, n := streamText(t, r, [][]byte{chunkPayload(ptr("cut off [EMA"), "")})
	if got != "cut off [EMA" {
		t.Errorf("got %q", got)
	}
	if n != 2 {
		t.Errorf("expected Final to emit 1 extra payload, got %d total", n)
	}
}

func TestStreamUnchangedPayloadsPassThrough(t *testing.T) {
	m := mappingFor(t, "jane@acme.io")
	r := m.NewStreamRestorer()
	for _, p := range [][]byte{
		chunkPayload(ptr("plain text"), ""),
		[]byte(`{"id":"c1","choices":[],"usage":{"prompt_tokens":1}}`),
		[]byte(`not json`),
	} {
		if got := r.Chunk(p); string(got) != string(p) {
			t.Errorf("payload rewritten:\n in %s\nout %s", p, got)
		}
	}
}

func TestStreamMultipleChoices(t *testing.T) {
	m := mappingFor(t, "jane@acme.io")
	r := m.NewStreamRestorer()
	mk := func(idx int, content string) []byte {
		b, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"index": idx, "delta": map[string]any{"content": content}}}})
		return b
	}
	var texts [2]strings.Builder
	collect := func(p []byte) {
		var c struct {
			Choices []struct {
				Index int `json:"index"`
				Delta struct {
					Content string `json:"content"`
				} `json:"delta"`
			} `json:"choices"`
		}
		_ = json.Unmarshal(p, &c)
		for _, ch := range c.Choices {
			texts[ch.Index].WriteString(ch.Delta.Content)
		}
	}
	for _, p := range [][]byte{mk(0, "a [EM"), mk(1, "b [EMAIL"), mk(0, "AIL_1]"), mk(1, "_1]")} {
		collect(r.Chunk(p))
	}
	for _, p := range r.Final() {
		collect(p)
	}
	for i, want := range []string{"a jane@acme.io", "b jane@acme.io"} {
		if texts[i].String() != want {
			t.Errorf("choice %d = %q", i, texts[i].String())
		}
	}
}

func TestHeldSuffix(t *testing.T) {
	for s, want := range map[string]string{
		"abc":           "",
		"abc [":         "[",
		"abc [EM":       "[EM",
		"abc [EMAIL_":   "[EMAIL_",
		"abc [EMAIL_12": "[EMAIL_12",
		"abc [EMAIL_1]": "",
		"abc [NOTE":     "",
		"abc [email":    "",
		"abc [EMAIL_1x": "",
		"[" + fmt.Sprint(strings.Repeat("9", 20)): "",
	} {
		if got := heldSuffix(s); got != want {
			t.Errorf("heldSuffix(%q) = %q, want %q", s, got, want)
		}
	}
}

func TestRestoreBodyToolCalls(t *testing.T) {
	m := mappingFor(t, "jane@acme.io")
	body := []byte(`{"choices":[{"message":{"role":"assistant","content":null,"tool_calls":[{"id":"c1","type":"function","function":{"name":"send","arguments":"{\"to\":\"[EMAIL_1]\"}"}}]}}]}`)
	var parsed struct {
		Choices []struct {
			Message struct {
				ToolCalls []struct {
					ID       string `json:"id"`
					Function struct{ Name, Arguments string }
				} `json:"tool_calls"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(m.RestoreBody(body), &parsed); err != nil {
		t.Fatal(err)
	}
	tc := parsed.Choices[0].Message.ToolCalls[0]
	if tc.Function.Arguments != `{"to":"jane@acme.io"}` || tc.ID != "c1" || tc.Function.Name != "send" {
		t.Errorf("tool call = %+v", tc)
	}
}

func TestStreamRestoreToolCallArguments(t *testing.T) {
	m := mappingFor(t, "jane@acme.io")
	r := m.NewStreamRestorer()
	mk := func(args string, finish string) []byte {
		ch := map[string]any{"index": 0, "delta": map[string]any{"tool_calls": []any{map[string]any{"index": 0, "function": map[string]any{"arguments": args}}}}}
		if finish != "" {
			ch = map[string]any{"index": 0, "delta": map[string]any{}, "finish_reason": finish}
		}
		b, _ := json.Marshal(map[string]any{"choices": []any{ch}})
		return b
	}
	var args strings.Builder
	collect := func(p []byte) {
		var c struct {
			Choices []struct {
				Delta struct {
					ToolCalls []struct {
						Function struct{ Arguments string }
					} `json:"tool_calls"`
				} `json:"delta"`
			} `json:"choices"`
		}
		if err := json.Unmarshal(p, &c); err != nil {
			t.Fatalf("%v: %s", err, p)
		}
		for _, ch := range c.Choices {
			for _, tc := range ch.Delta.ToolCalls {
				args.WriteString(tc.Function.Arguments)
			}
		}
	}
	for _, p := range [][]byte{mk(`{"to":"[EM`, ""), mk(`AIL_1]","cc":"[EMAIL`, ""), mk("", "tool_calls")} {
		collect(r.Chunk(p))
	}
	for _, p := range r.Final() {
		collect(p)
	}
	if got := args.String(); got != `{"to":"jane@acme.io","cc":"[EMAIL` {
		t.Errorf("arguments = %q", got)
	}
}
