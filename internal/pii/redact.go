package pii

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"strings"

	guardpii "github.com/bulkheadlabs/guardkit/pii"

	"github.com/bulkheadlabs/llm_gateway/internal/openai"
)

// Mapping links placeholders to the original values for one request.
// It lives only in memory and must never be logged or persisted.
type Mapping struct {
	original map[string]string          // placeholder -> original value
	byValue  map[Kind]map[string]string // kind -> original value -> placeholder
	next     map[Kind]int
	counts   map[Kind]int    // replacements made, per kind
	reserved map[string]bool // placeholder-like text already in the input
}

func newMapping() *Mapping {
	return &Mapping{
		original: map[string]string{},
		byValue:  map[Kind]map[string]string{},
		next:     map[Kind]int{},
		counts:   map[Kind]int{},
		reserved: map[string]bool{},
	}
}

// reserve marks placeholder-like text the client wrote itself (for example a
// literal "[EMAIL_1]" in a template), so generated placeholders skip those
// numbers and restore never confuses the two.
func (m *Mapping) reserve(raw []byte) {
	if !bytes.Contains(raw, []byte("_")) {
		return
	}
	for _, ph := range placeholderRe.FindAll(raw, -1) {
		m.reserved[string(ph)] = true
	}
}

// placeholder returns the placeholder for value, allocating the next free
// number for its kind on first sight.
func (m *Mapping) placeholder(k Kind, value string) string {
	vals := m.byValue[k]
	if vals == nil {
		vals = map[string]string{}
		m.byValue[k] = vals
	}
	m.counts[k]++
	if ph, ok := vals[value]; ok {
		return ph
	}
	var ph string
	for {
		m.next[k]++
		ph = fmt.Sprintf("[%s_%d]", k, m.next[k])
		if !m.reserved[ph] {
			break
		}
	}
	vals[value] = ph
	m.original[ph] = value
	return ph
}

// Counts returns the number of replacements made per kind.
func (m *Mapping) Counts() map[Kind]int {
	out := make(map[Kind]int, len(m.counts))
	for k, v := range m.counts {
		out[k] = v
	}
	return out
}

// Total returns the total number of replacements made.
func (m *Mapping) Total() int {
	n := 0
	for _, v := range m.counts {
		n += v
	}
	return n
}

// Original returns the value a placeholder stands for.
func (m *Mapping) Original(placeholder string) (string, bool) {
	v, ok := m.original[placeholder]
	return v, ok
}

// RedactString replaces every detected sensitive value in s.
func (m *Mapping) RedactString(s string) (string, bool) {
	spans := guardpii.Detect(s)
	if len(spans) == 0 {
		return s, false
	}
	var b strings.Builder
	b.Grow(len(s))
	prev := 0
	for _, sp := range spans {
		b.WriteString(s[prev:sp.Start])
		b.WriteString(m.placeholder(sp.Kind, s[sp.Start:sp.End]))
		prev = sp.End
	}
	b.WriteString(s[prev:])
	return b.String(), true
}

// RedactRequest returns a copy of req with sensitive values replaced by
// numbered placeholders in every field that carries free text: message
// contents (plain strings and "text" content parts), string values inside
// assistant tool_calls and function_call arguments, and the top-level "user"
// field. It also returns the mapping needed to restore them.
//
// Placeholders are numbered per kind in order of first appearance, a repeated
// value reuses its placeholder, and numbers the client already wrote as
// literal placeholders are skipped. req itself is not modified, and fields
// without findings keep their original bytes. Message "name" fields are left
// alone: providers restrict them to [A-Za-z0-9_-], so they cannot hold an
// email, and a placeholder would make them invalid.
func RedactRequest(req *openai.ChatRequest) (*openai.ChatRequest, *Mapping, error) {
	m := newMapping()
	for _, msg := range req.Messages {
		m.reserve(msg.Content)
		m.reserve(msg.Extra["tool_calls"])
		m.reserve(msg.Extra["function_call"])
	}
	m.reserve(req.Extra["user"])

	out := *req
	out.Messages = make([]openai.Message, len(req.Messages))
	for i, msg := range req.Messages {
		content, err := m.redactContent(msg.Content)
		if err != nil {
			return nil, nil, fmt.Errorf("message %d: %w", i, err)
		}
		msg.Content = content
		if msg.Extra, err = m.redactCalls(msg.Extra); err != nil {
			return nil, nil, fmt.Errorf("message %d: %w", i, err)
		}
		out.Messages[i] = msg
	}

	var user string
	if raw, ok := req.Extra["user"]; ok && json.Unmarshal(raw, &user) == nil {
		if red, changed := m.RedactString(user); changed {
			out.Extra = maps.Clone(req.Extra)
			out.Extra["user"], _ = marshalNoEscape(red)
		}
	}
	return &out, m, nil
}

// redactCalls redacts the arguments of a message's tool_calls and legacy
// function_call. It returns extra itself when nothing changed, else a copy.
func (m *Mapping) redactCalls(extra map[string]json.RawMessage) (map[string]json.RawMessage, error) {
	out, cloned := extra, false
	set := func(k string, v json.RawMessage) {
		if !cloned {
			out, cloned = maps.Clone(extra), true
		}
		out[k] = v
	}
	if raw := extra["tool_calls"]; !isJSONNull(raw) {
		var calls []map[string]json.RawMessage
		if err := json.Unmarshal(raw, &calls); err != nil {
			return nil, fmt.Errorf("tool_calls: %w", err)
		}
		changed := false
		for i, call := range calls {
			fn, ok, err := m.redactFunction(call["function"])
			if err != nil {
				return nil, fmt.Errorf("tool_calls[%d].function: %w", i, err)
			}
			if ok {
				call["function"] = fn
				changed = true
			}
		}
		if changed {
			enc, err := marshalNoEscape(calls)
			if err != nil {
				return nil, err
			}
			set("tool_calls", enc)
		}
	}
	if raw := extra["function_call"]; !isJSONNull(raw) {
		fn, ok, err := m.redactFunction(raw)
		if err != nil {
			return nil, fmt.Errorf("function_call: %w", err)
		}
		if ok {
			set("function_call", fn)
		}
	}
	return out, nil
}

// redactFunction redacts the "arguments" string of a {"name", "arguments"}
// object, reporting whether it changed.
func (m *Mapping) redactFunction(raw json.RawMessage) (json.RawMessage, bool, error) {
	if isJSONNull(raw) {
		return raw, false, nil
	}
	var fn map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fn); err != nil {
		return nil, false, err
	}
	var args string
	if json.Unmarshal(fn["arguments"], &args) != nil {
		return raw, false, nil
	}
	red, changed := m.redactArguments(args)
	if !changed {
		return raw, false, nil
	}
	fn["arguments"], _ = marshalNoEscape(red)
	enc, err := marshalNoEscape(fn)
	return enc, err == nil, err
}

// redactArguments redacts the string values of JSON-encoded tool arguments,
// keeping keys, numbers and escapes valid. Arguments that are not a JSON
// document are redacted as plain text. Validity is checked first so a failed
// rewrite never leaves half-counted replacements in the mapping.
func (m *Mapping) redactArguments(args string) (string, bool) {
	if !json.Valid([]byte(args)) {
		return m.RedactString(args)
	}
	out, changed, err := rewriteJSONStrings([]byte(args), m.RedactString)
	if err != nil {
		return m.RedactString(args)
	}
	if !changed {
		return args, false
	}
	return string(out), true
}

func isJSONNull(raw json.RawMessage) bool {
	t := bytes.TrimSpace(raw)
	return len(t) == 0 || bytes.Equal(t, []byte("null"))
}

func (m *Mapping) redactContent(raw json.RawMessage) (json.RawMessage, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return raw, nil
	}
	switch trimmed[0] {
	case '"':
		var s string
		if err := json.Unmarshal(trimmed, &s); err != nil {
			return nil, err
		}
		red, changed := m.RedactString(s)
		if !changed {
			return raw, nil
		}
		return marshalNoEscape(red)
	case '[':
		var parts []map[string]json.RawMessage
		if err := json.Unmarshal(trimmed, &parts); err != nil {
			return nil, err
		}
		changed := false
		for _, part := range parts {
			var typ string
			if json.Unmarshal(part["type"], &typ) != nil || typ != "text" {
				continue
			}
			var text string
			if json.Unmarshal(part["text"], &text) != nil {
				continue
			}
			red, ok := m.RedactString(text)
			if !ok {
				continue
			}
			enc, err := marshalNoEscape(red)
			if err != nil {
				return nil, err
			}
			part["text"] = enc
			changed = true
		}
		if !changed {
			return raw, nil
		}
		return marshalNoEscape(parts)
	default:
		return raw, nil // null or unexpected shape: leave untouched
	}
}

// marshalNoEscape encodes v without HTML escaping (<, >, & stay literal).
func marshalNoEscape(v any) (json.RawMessage, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimRight(buf.Bytes(), "\n"), nil
}
