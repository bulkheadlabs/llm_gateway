package pii

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/velocebackend/llm_gateway/internal/openai"
)

// Mapping links placeholders to the original values for one request.
// It lives only in memory and must never be logged or persisted.
type Mapping struct {
	original map[string]string          // placeholder -> original value
	byValue  map[Kind]map[string]string // kind -> original value -> placeholder
	next     map[Kind]int
	counts   map[Kind]int // replacements made, per kind
}

func newMapping() *Mapping {
	return &Mapping{
		original: map[string]string{},
		byValue:  map[Kind]map[string]string{},
		next:     map[Kind]int{},
		counts:   map[Kind]int{},
	}
}

// placeholder returns the placeholder for value, allocating the next number
// for its kind on first sight.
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
	m.next[k]++
	ph := fmt.Sprintf("[%s_%d]", k, m.next[k])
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
	spans := Detect(s)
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

// RedactRequest returns a copy of req whose message contents (plain strings
// and "text" content parts) have sensitive values replaced by numbered
// placeholders, plus the mapping needed to restore them. Placeholders are
// numbered per kind in order of first appearance across all messages, and a
// repeated value reuses its placeholder. req itself is not modified, and
// messages without findings keep their original bytes.
func RedactRequest(req *openai.ChatRequest) (*openai.ChatRequest, *Mapping, error) {
	m := newMapping()
	out := *req
	out.Messages = make([]openai.Message, len(req.Messages))
	for i, msg := range req.Messages {
		content, err := m.redactContent(msg.Content)
		if err != nil {
			return nil, nil, fmt.Errorf("message %d: %w", i, err)
		}
		msg.Content = content
		out.Messages[i] = msg
	}
	return &out, m, nil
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
