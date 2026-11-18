package pii

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
)

// rewriteJSONStrings re-encodes one JSON document with fn applied to every
// string value (object keys are kept). Numbers keep their original text.
// It reports whether any value changed, and fails on anything but exactly
// one well-formed document. Values are visited in document order, so
// placeholder numbering stays deterministic.
func rewriteJSONStrings(data []byte, fn func(string) (string, bool)) ([]byte, bool, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	type frame struct {
		object bool
		n      int // tokens seen in this container (keys and values)
	}
	var (
		out     bytes.Buffer
		stack   []frame
		changed bool
		done    bool
	)
	for {
		tok, err := dec.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, false, err
		}
		if done {
			return nil, false, errors.New("trailing data after JSON document")
		}
		if d, ok := tok.(json.Delim); ok && (d == '}' || d == ']') {
			stack = stack[:len(stack)-1]
			out.WriteByte(byte(d))
			done = len(stack) == 0
			continue
		}
		isKey := false
		if len(stack) > 0 {
			f := &stack[len(stack)-1]
			switch {
			case f.object && f.n%2 == 0:
				isKey = true
				if f.n > 0 {
					out.WriteByte(',')
				}
			case f.object:
				out.WriteByte(':')
			case f.n > 0:
				out.WriteByte(',')
			}
			f.n++
		}
		switch v := tok.(type) {
		case json.Delim:
			out.WriteByte(byte(v))
			stack = append(stack, frame{object: v == '{'})
		case string:
			if !isKey {
				if r, ok := fn(v); ok {
					v, changed = r, true
				}
			}
			enc, err := marshalNoEscape(v)
			if err != nil {
				return nil, false, err
			}
			out.Write(enc)
		case json.Number:
			out.WriteString(v.String())
		case bool:
			if v {
				out.WriteString("true")
			} else {
				out.WriteString("false")
			}
		case nil:
			out.WriteString("null")
		}
		if len(stack) == 0 {
			done = true
		}
	}
	if !done {
		return nil, false, errors.New("incomplete JSON document")
	}
	return out.Bytes(), changed, nil
}
