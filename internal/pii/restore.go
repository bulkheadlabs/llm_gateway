package pii

import (
	"encoding/json"
	"regexp"
	"strings"
)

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

// RestoreBody restores placeholders in choices[].message.content of a
// non-streaming chat completion body. Other fields are preserved; bodies that
// cannot be parsed are returned unchanged.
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
		var content string
		if json.Unmarshal(msg["content"], &content) != nil {
			continue
		}
		restored := m.RestoreString(content)
		if restored == content {
			continue
		}
		msg["content"], _ = marshalNoEscape(restored)
		ch["message"], _ = marshalNoEscape(msg)
		changed = true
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

// StreamRestorer restores placeholders in streamed chunks
// (choices[].delta.content). A placeholder may be split across chunks, so
// text that could be the start of one is held back until it completes, the
// choice finishes, or the stream ends.
type StreamRestorer struct {
	m     *Mapping
	carry map[int]string // per choice index: held-back text
	order []int          // choice indexes with pending carry, in first-seen order
	// template fields from the last chunk, used to emit leftover text at the end
	id, object, created, model json.RawMessage
}

// NewStreamRestorer returns a restorer bound to m.
func (m *Mapping) NewStreamRestorer() *StreamRestorer {
	return &StreamRestorer{m: m, carry: map[int]string{}}
}

// Chunk rewrites one SSE data payload. Payloads it cannot parse, or that
// carry no content, are returned unchanged.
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
		var idx int
		_ = json.Unmarshal(ch["index"], &idx)

		var delta map[string]json.RawMessage
		if json.Unmarshal(ch["delta"], &delta) != nil {
			delta = nil
		}
		var content string
		hasContent := delta != nil && json.Unmarshal(delta["content"], &content) == nil
		finished := len(ch["finish_reason"]) > 0 && string(ch["finish_reason"]) != "null"

		if !hasContent && !finished {
			continue
		}
		out := r.push(idx, content)
		if finished {
			out += r.flush(idx)
		}
		if hasContent && out == content {
			continue
		}
		if !hasContent && out == "" {
			continue
		}
		if delta == nil {
			delta = map[string]json.RawMessage{}
		}
		delta["content"], _ = marshalNoEscape(out)
		ch["delta"], _ = marshalNoEscape(delta)
		changed = true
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

// Final returns payloads for any text still held back when the stream ends
// without a finishing chunk for that choice.
func (r *StreamRestorer) Final() [][]byte {
	var out [][]byte
	for _, idx := range r.order {
		text := r.flush(idx)
		if text == "" {
			continue
		}
		content, _ := marshalNoEscape(text)
		chunk := map[string]any{
			"choices": []any{map[string]any{
				"index":         idx,
				"delta":         map[string]json.RawMessage{"content": content},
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
	r.order = nil
	return out
}

// push adds text for a choice and returns what can be emitted now.
func (r *StreamRestorer) push(idx int, text string) string {
	prev, had := r.carry[idx]
	buf := prev + text
	hold := heldSuffix(buf)
	emit := buf[:len(buf)-len(hold)]
	if hold != "" {
		if !had {
			r.order = append(r.order, idx)
		}
		r.carry[idx] = hold
	} else {
		delete(r.carry, idx)
	}
	return r.m.RestoreString(emit)
}

// flush releases everything held back for a choice.
func (r *StreamRestorer) flush(idx int) string {
	text, ok := r.carry[idx]
	if !ok {
		return ""
	}
	delete(r.carry, idx)
	return r.m.RestoreString(text)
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
	for _, k := range Kinds {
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
		if !isDigit(s[i]) {
			return false
		}
	}
	return true
}
