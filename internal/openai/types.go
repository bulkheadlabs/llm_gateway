// Package openai holds the subset of the OpenAI Chat Completions wire format
// the gateway acts on. Fields it does not understand are preserved verbatim.
package openai

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
)

// ChatRequest is a chat completion request. Known fields are typed; every
// other top-level field is kept in Extra and re-emitted unchanged.
type ChatRequest struct {
	Model          string
	Messages       []Message
	Temperature    *float64
	Stream         bool
	StreamOptions  *StreamOptions
	ResponseFormat json.RawMessage
	Extra          map[string]json.RawMessage
}

// StreamOptions mirrors the `stream_options` request field.
type StreamOptions struct {
	IncludeUsage bool                       `json:"include_usage"`
	Extra        map[string]json.RawMessage `json:"-"`
}

// Message is one chat message. Content is kept raw because it may be a string
// or an array of content parts; other fields (name, tool_calls, ...) go to Extra.
type Message struct {
	Role    string
	Content json.RawMessage
	Extra   map[string]json.RawMessage
}

var requestKnown = []string{"model", "messages", "temperature", "stream", "stream_options", "response_format"}

// UnmarshalJSON implements json.Unmarshaler.
func (r *ChatRequest) UnmarshalJSON(data []byte) error {
	fields, err := splitObject(data)
	if err != nil {
		return err
	}
	*r = ChatRequest{}
	if err := take(fields, "model", &r.Model); err != nil {
		return err
	}
	if err := take(fields, "messages", &r.Messages); err != nil {
		return err
	}
	if err := take(fields, "temperature", &r.Temperature); err != nil {
		return err
	}
	if err := take(fields, "stream", &r.Stream); err != nil {
		return err
	}
	if err := take(fields, "stream_options", &r.StreamOptions); err != nil {
		return err
	}
	if raw, ok := fields["response_format"]; ok && !isNull(raw) {
		r.ResponseFormat = raw
	}
	for _, k := range requestKnown {
		delete(fields, k)
	}
	if len(fields) > 0 {
		r.Extra = fields
	}
	return nil
}

// MarshalJSON implements json.Marshaler.
func (r ChatRequest) MarshalJSON() ([]byte, error) {
	out := make(map[string]any, len(r.Extra)+6)
	for k, v := range r.Extra {
		out[k] = v
	}
	out["model"] = r.Model
	out["messages"] = r.Messages
	if r.Temperature != nil {
		out["temperature"] = *r.Temperature
	}
	if r.Stream {
		out["stream"] = true
	}
	if r.StreamOptions != nil {
		out["stream_options"] = r.StreamOptions
	}
	if len(r.ResponseFormat) > 0 {
		out["response_format"] = r.ResponseFormat
	}
	return json.Marshal(out)
}

// Validate checks the minimum the gateway needs to route a request.
func (r *ChatRequest) Validate() error {
	if r.Model == "" {
		return errors.New("'model' is required")
	}
	if len(r.Messages) == 0 {
		return errors.New("'messages' must be a non-empty array")
	}
	return nil
}

// UnmarshalJSON implements json.Unmarshaler.
func (o *StreamOptions) UnmarshalJSON(data []byte) error {
	fields, err := splitObject(data)
	if err != nil {
		return err
	}
	*o = StreamOptions{}
	if err := take(fields, "include_usage", &o.IncludeUsage); err != nil {
		return err
	}
	delete(fields, "include_usage")
	if len(fields) > 0 {
		o.Extra = fields
	}
	return nil
}

// MarshalJSON implements json.Marshaler.
func (o StreamOptions) MarshalJSON() ([]byte, error) {
	out := make(map[string]any, len(o.Extra)+1)
	for k, v := range o.Extra {
		out[k] = v
	}
	out["include_usage"] = o.IncludeUsage
	return json.Marshal(out)
}

// UnmarshalJSON implements json.Unmarshaler.
func (m *Message) UnmarshalJSON(data []byte) error {
	fields, err := splitObject(data)
	if err != nil {
		return err
	}
	*m = Message{}
	if err := take(fields, "role", &m.Role); err != nil {
		return err
	}
	if raw, ok := fields["content"]; ok {
		m.Content = raw
	}
	delete(fields, "role")
	delete(fields, "content")
	if len(fields) > 0 {
		m.Extra = fields
	}
	return nil
}

// MarshalJSON implements json.Marshaler.
func (m Message) MarshalJSON() ([]byte, error) {
	out := make(map[string]any, len(m.Extra)+2)
	for k, v := range m.Extra {
		out[k] = v
	}
	out["role"] = m.Role
	if m.Content != nil {
		out["content"] = m.Content
	}
	return json.Marshal(out)
}

// ContentText returns the textual content of a message: the string itself, or
// the concatenation of all `text` parts when content is an array.
func (m Message) ContentText() string {
	if len(m.Content) == 0 || isNull(m.Content) {
		return ""
	}
	var s string
	if err := json.Unmarshal(m.Content, &s); err == nil {
		return s
	}
	var parts []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if err := json.Unmarshal(m.Content, &parts); err != nil {
		return ""
	}
	var buf bytes.Buffer
	for _, p := range parts {
		if p.Type == "text" {
			buf.WriteString(p.Text)
		}
	}
	return buf.String()
}

// Usage is the token accounting block of a response or final stream chunk.
type Usage struct {
	PromptTokens     int `json:"prompt_tokens"`
	CompletionTokens int `json:"completion_tokens"`
	TotalTokens      int `json:"total_tokens"`
}

// ChatResponse is the subset of a non-streaming response the gateway reads.
type ChatResponse struct {
	Choices []struct {
		Message struct {
			Content string `json:"content"`
		} `json:"message"`
	} `json:"choices"`
	Usage *Usage `json:"usage"`
}

// ChatChunk is the subset of a streaming chunk the gateway reads.
type ChatChunk struct {
	Choices []struct {
		Delta struct {
			Content string `json:"content"`
		} `json:"delta"`
	} `json:"choices"`
	Usage *Usage `json:"usage"`
}

func splitObject(data []byte) (map[string]json.RawMessage, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return nil, err
	}
	if fields == nil {
		return nil, errors.New("expected a JSON object")
	}
	return fields, nil
}

func take(fields map[string]json.RawMessage, key string, dst any) error {
	raw, ok := fields[key]
	if !ok || isNull(raw) {
		return nil
	}
	if err := json.Unmarshal(raw, dst); err != nil {
		return fmt.Errorf("field %q: %w", key, err)
	}
	return nil
}

func isNull(raw json.RawMessage) bool {
	return bytes.Equal(bytes.TrimSpace(raw), []byte("null"))
}
