package pii

import (
	"encoding/json"
	"regexp"
	"strings"

	guardpii "github.com/bulkheadlabs/guardkit/pii"
)

// placeholderRe lists every kind guardpii.Kinds holds (TestRestoreCoversEveryKind).
var placeholderRe = regexp.MustCompile(`\[(?:EMAIL|PHONE|CARD|SSN|SECRET)_\d+\]`)

// maxPlaceholderLen bounds how much text the stream restorer may hold back
// while waiting for the rest of a possible placeholder ("[SECRET_999999]").
const maxPlaceholderLen = len("[SECRET_") + 6 + 1

// RestoreString replaces known placeholders in s with their original values.
// Unknown placeholders are left as they are.
func (m *Mapping) RestoreString(s string) string {
	if !strings.Contains(s, "[") {
		return s
	}
	return placeholderRe.ReplaceAllStringFunc(s, func(ph string) string {
		if v, ok := m.original[ph]; ok {
			return v
		}
		return ph
	})
}

// RestoreBody restores placeholders in a non-streaming chat completion body:
// choices[].message.content and the arguments of the message's tool_calls
// and function_call. Other fields are preserved; bodies that cannot be parsed
// are returned unchanged.
func (m *Mapping) RestoreBody(body []byte) []byte {
	var root map[string]json.RawMessage
	if json.Unmarshal(body, &root) != nil {
		return body
	}
	var choices []map[string]json.RawMessage
	if json.Unmarshal(root["choices"], &choices) != nil {
		return body
	}
	changed := false
	for _, ch := range choices {
		var msg map[string]json.RawMessage
		if json.Unmarshal(ch["message"], &msg) != nil {
			continue
		}
		msgChanged := false
		var content string
		if json.Unmarshal(msg["content"], &content) == nil {
			if restored := m.RestoreString(content); restored != content {
				msg["content"], _ = marshalNoEscape(restored)
				msgChanged = true
			}
		}
		if raw, ok := m.restoreCalls(msg["tool_calls"]); ok {
			msg["tool_calls"] = raw
			msgChanged = true
		}
		if raw, ok := m.restoreFunction(msg["function_call"]); ok {
			msg["function_call"] = raw
			msgChanged = true
		}
		if msgChanged {
			ch["message"], _ = marshalNoEscape(msg)
			changed = true
		}
	}
	if !changed {
		return body
	}
	root["choices"], _ = marshalNoEscape(choices)
	out, err := marshalNoEscape(root)
	if err != nil {
		return body
	}
	return out
}

// restoreCalls restores placeholders in the arguments of a tool_calls array.
func (m *Mapping) restoreCalls(raw json.RawMessage) (json.RawMessage, bool) {
	var calls []map[string]json.RawMessage
	if isJSONNull(raw) || json.Unmarshal(raw, &calls) != nil {
		return raw, false
	}
	changed := false
	for _, call := range calls {
		if fn, ok := m.restoreFunction(call["function"]); ok {
			call["function"] = fn
			changed = true
		}
	}
	if !changed {
		return raw, false
	}
	enc, err := marshalNoEscape(calls)
	if err != nil {
		return raw, false
	}
	return enc, true
}

// restoreFunction restores placeholders in the "arguments" string of a
// function object. Detected values only contain characters that need no JSON
// escaping (letters, digits, space and . _ % + - ( ) / ~ = @), so substituting
// them inside JSON-encoded arguments keeps the arguments valid JSON.
func (m *Mapping) restoreFunction(raw json.RawMessage) (json.RawMessage, bool) {
	var fn map[string]json.RawMessage
	if isJSONNull(raw) || json.Unmarshal(raw, &fn) != nil {
		return raw, false
	}
	var args string
	if json.Unmarshal(fn["arguments"], &args) != nil {
		return raw, false
	}
	restored := m.RestoreString(args)
	if restored == args {
		return raw, false
	}
	fn["arguments"], _ = marshalNoEscape(restored)
	enc, err := marshalNoEscape(fn)
	if err != nil {
		return raw, false
	}
	return enc, true
}

// slot identifies one streamed text field: a choice's content (tool < 0) or
// the arguments of one of its tool calls.
type slot struct{ choice, tool int }

// StreamRestorer restores placeholders in streamed chunks
// (choices[].delta.content and choices[].delta.tool_calls[].function.arguments).
// A placeholder may be split across chunks, so text that could be the start
// of one is held back until it completes, the choice finishes, or the stream
// ends.
type StreamRestorer struct {
	m     *Mapping
	carry map[slot]string // held-back text per slot
	order []slot          // slots with pending carry, in first-seen order
	// template fields from the last chunk, used to emit leftover text at the end
	id, object, created, model json.RawMessage
}

// NewStreamRestorer returns a restorer bound to m.
func (m *Mapping) NewStreamRestorer() *StreamRestorer {
	return &StreamRestorer{m: m, carry: map[slot]string{}}
}

// Chunk rewrites one SSE data payload. Payloads it cannot parse, or that
// carry no text, are returned unchanged.
func (r *StreamRestorer) Chunk(payload []byte) []byte {
	var root map[string]json.RawMessage
	if json.Unmarshal(payload, &root) != nil {
		return payload
	}
	r.id, r.object, r.created, r.model = root["id"], root["object"], root["created"], root["model"]

	var choices []map[string]json.RawMessage
	if json.Unmarshal(root["choices"], &choices) != nil || len(choices) == 0 {
		return payload
	}
	changed := false
	for _, ch := range choices {
		if r.choice(ch) {
			changed = true
		}
	}
	if !changed {
		return payload
	}
	root["choices"], _ = marshalNoEscape(choices)
	out, err := marshalNoEscape(root)
	if err != nil {
		return payload
	}
	return out
}

// choice rewrites one streamed choice in place and reports whether it changed.
func (r *StreamRestorer) choice(ch map[string]json.RawMessage) bool {
	var idx int
	_ = json.Unmarshal(ch["index"], &idx)
	var delta map[string]json.RawMessage
	if json.Unmarshal(ch["delta"], &delta) != nil || delta == nil {
		delta = map[string]json.RawMessage{}
	}
	finished := len(ch["finish_reason"]) > 0 && string(ch["finish_reason"]) != "null"
	changed := false

	var content string
	if json.Unmarshal(delta["content"], &content) == nil {
		if out := r.push(slot{idx, -1}, content); out != content {
			content = out
			delta["content"], _ = marshalNoEscape(out)
			changed = true
		}
	}

	var calls []map[string]json.RawMessage
	if !isJSONNull(delta["tool_calls"]) && json.Unmarshal(delta["tool_calls"], &calls) == nil {
		callsChanged := false
		for _, call := range calls {
			var ti int
			_ = json.Unmarshal(call["index"], &ti)
			var fn map[string]json.RawMessage
			var args string
			if json.Unmarshal(call["function"], &fn) != nil || json.Unmarshal(fn["arguments"], &args) != nil {
				continue
			}
			if out := r.push(slot{idx, ti}, args); out != args {
				fn["arguments"], _ = marshalNoEscape(out)
				call["function"], _ = marshalNoEscape(fn)
				callsChanged = true
			}
		}
		if callsChanged {
			delta["tool_calls"], _ = marshalNoEscape(calls)
			changed = true
		}
	}

	if finished {
		for _, s := range r.pending(idx) {
			text := r.flush(s)
			if text == "" {
				continue
			}
			if s.tool < 0 {
				content += text
				delta["content"], _ = marshalNoEscape(content)
			} else {
				calls = append(calls, toolArgsDelta(s.tool, text))
				delta["tool_calls"], _ = marshalNoEscape(calls)
			}
			changed = true
		}
	}
	if changed {
		ch["delta"], _ = marshalNoEscape(delta)
	}
	return changed
}

// toolArgsDelta is a tool_calls delta entry carrying only argument text.
func toolArgsDelta(tool int, args string) map[string]json.RawMessage {
	idx, _ := json.Marshal(tool)
	a, _ := marshalNoEscape(args)
	fn, _ := marshalNoEscape(map[string]json.RawMessage{"arguments": a})
	return map[string]json.RawMessage{"index": idx, "function": fn}
}

// Final returns payloads for any text still held back when the stream ends
// without a finishing chunk for that choice.
func (r *StreamRestorer) Final() [][]byte {
	var out [][]byte
	for _, s := range append([]slot(nil), r.order...) {
		text := r.flush(s)
		if text == "" {
			continue
		}
		delta := map[string]any{}
		if s.tool < 0 {
			delta["content"] = text
		} else {
			delta["tool_calls"] = []any{toolArgsDelta(s.tool, text)}
		}
		chunk := map[string]any{
			"choices": []any{map[string]any{
				"index":         s.choice,
				"delta":         delta,
				"finish_reason": nil,
			}},
		}
		for k, v := range map[string]json.RawMessage{"id": r.id, "object": r.object, "created": r.created, "model": r.model} {
			if len(v) > 0 {
				chunk[k] = v
			}
		}
		if b, err := marshalNoEscape(chunk); err == nil {
			out = append(out, b)
		}
	}
	return out
}

// push adds text for a slot and returns what can be emitted now.
func (r *StreamRestorer) push(s slot, text string) string {
	prev, had := r.carry[s]
	buf := prev + text
	hold := heldSuffix(buf)
	emit := buf[:len(buf)-len(hold)]
	switch {
	case hold != "":
		if !had {
			r.order = append(r.order, s)
		}
		r.carry[s] = hold
	case had:
		r.drop(s)
	}
	return r.m.RestoreString(emit)
}

// pending returns the slots of a choice that hold text, in first-seen order.
func (r *StreamRestorer) pending(choice int) []slot {
	var out []slot
	for _, s := range r.order {
		if s.choice == choice {
			out = append(out, s)
		}
	}
	return out
}

// flush releases everything held back for a slot.
func (r *StreamRestorer) flush(s slot) string {
	text, ok := r.carry[s]
	if !ok {
		return ""
	}
	r.drop(s)
	return r.m.RestoreString(text)
}

func (r *StreamRestorer) drop(s slot) {
	delete(r.carry, s)
	for i, o := range r.order {
		if o == s {
			r.order = append(r.order[:i], r.order[i+1:]...)
			break
		}
	}
}

// heldSuffix returns the trailing part of s that could still become a
// placeholder once more text arrives ("", "[", "[EMA", "[EMAIL_1", ...).
func heldSuffix(s string) string {
	i := strings.LastIndexByte(s, '[')
	if i < 0 {
		return ""
	}
	tail := s[i:]
	if len(tail) > maxPlaceholderLen || strings.IndexByte(tail, ']') >= 0 {
		return ""
	}
	if isPlaceholderPrefix(tail[1:]) {
		return tail
	}
	return ""
}

// isPlaceholderPrefix reports whether s could be the start of
// "KIND_<digits>" for a known kind.
func isPlaceholderPrefix(s string) bool {
	name, num, hasUnderscore := strings.Cut(s, "_")
	for _, k := range guardpii.Kinds {
		kind := string(k)
		if hasUnderscore {
			if name == kind {
				return isDigits(num)
			}
		} else if strings.HasPrefix(kind, name) {
			return true
		}
	}
	return false
}

func isDigits(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}
