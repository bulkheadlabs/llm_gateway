package openai

import (
	"encoding/json"
	"net/http/httptest"
	"reflect"
	"testing"
)

func TestRequestRoundTripPreservesUnknownFields(t *testing.T) {
	in := `{
		"model": "fast-classifier",
		"messages": [
			{"role": "system", "content": "be brief"},
			{"role": "user", "name": "bob", "content": [{"type":"text","text":"hi"},{"type":"image_url","image_url":{"url":"x"}}]},
			{"role": "assistant", "content": null, "tool_calls": [{"id":"c1","type":"function","function":{"name":"f","arguments":"{}"}}]}
		],
		"temperature": 0,
		"top_p": 0.9,
		"seed": 7,
		"stream": true,
		"stream_options": {"include_usage": false, "future_flag": 1},
		"response_format": {"type": "json_object"},
		"tools": [{"type":"function","function":{"name":"f"}}]
	}`
	var req ChatRequest
	if err := json.Unmarshal([]byte(in), &req); err != nil {
		t.Fatal(err)
	}
	if req.Model != "fast-classifier" || !req.Stream || req.Temperature == nil || *req.Temperature != 0 {
		t.Fatalf("known fields not parsed: %+v", req)
	}
	if req.StreamOptions == nil || req.StreamOptions.IncludeUsage {
		t.Fatalf("stream_options not parsed: %+v", req.StreamOptions)
	}

	req.Model = "llama-3.1-8b-instant"
	out, err := json.Marshal(req)
	if err != nil {
		t.Fatal(err)
	}

	var got, want map[string]any
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(in), &want); err != nil {
		t.Fatal(err)
	}
	want["model"] = "llama-3.1-8b-instant"
	if !reflect.DeepEqual(got, want) {
		t.Errorf("round trip mismatch\n got: %v\nwant: %v", got, want)
	}
}

func TestValidate(t *testing.T) {
	for _, in := range []string{`{"messages":[{"role":"user","content":"x"}]}`, `{"model":"m","messages":[]}`, `{"model":"m"}`} {
		var r ChatRequest
		if err := json.Unmarshal([]byte(in), &r); err != nil {
			t.Fatal(err)
		}
		if r.Validate() == nil {
			t.Errorf("expected validation error for %s", in)
		}
	}
}

func TestUnmarshalRejectsNonObject(t *testing.T) {
	var r ChatRequest
	if err := json.Unmarshal([]byte(`null`), &r); err == nil {
		t.Error("expected error for null body")
	}
	if err := json.Unmarshal([]byte(`{"model": 5, "messages": []}`), &r); err == nil {
		t.Error("expected error for numeric model")
	}
}

func TestContentText(t *testing.T) {
	cases := map[string]string{
		`{"role":"user","content":"hello"}`: "hello",
		`{"role":"user","content":[{"type":"text","text":"a"},{"type":"image_url"},{"type":"text","text":"b"}]}`: "ab",
		`{"role":"assistant","content":null}`: "",
	}
	for in, want := range cases {
		var m Message
		if err := json.Unmarshal([]byte(in), &m); err != nil {
			t.Fatal(err)
		}
		if got := m.ContentText(); got != want {
			t.Errorf("%s: got %q want %q", in, got, want)
		}
	}
}

func TestWriteError(t *testing.T) {
	rec := httptest.NewRecorder()
	WriteError(rec, 403, TypePermission, "model_not_allowed", "nope")
	if rec.Code != 403 {
		t.Fatalf("status %d", rec.Code)
	}
	var body ErrorBody
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.Error.Code == nil || *body.Error.Code != "model_not_allowed" || body.Error.Type != TypePermission {
		t.Errorf("bad body %s", rec.Body.String())
	}
}
