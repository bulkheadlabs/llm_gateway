package auth

import (
	"net/http/httptest"
	"testing"

	"github.com/velocebackend/llm_gateway/internal/config"
)

func TestBearerToken(t *testing.T) {
	cases := []struct {
		header string
		want   string
		ok     bool
	}{
		{"", "", false},
		{"Bearer", "", false},
		{"Bearer ", "", false},
		{"Basic abc", "", false},
		{"Bearer sk-gw-1", "sk-gw-1", true},
		{"bearer sk-gw-1", "sk-gw-1", true},
		{"Bearer   sk-gw-1  ", "sk-gw-1", true},
	}
	for _, tc := range cases {
		r := httptest.NewRequest("POST", "/", nil)
		if tc.header != "" {
			r.Header.Set("Authorization", tc.header)
		}
		got, ok := BearerToken(r)
		if got != tc.want || ok != tc.ok {
			t.Errorf("%q: got (%q,%v) want (%q,%v)", tc.header, got, ok, tc.want, tc.ok)
		}
	}
}

func TestLookup(t *testing.T) {
	keys := NewKeys([]config.VirtualKey{
		{Name: "a", Key: "sk-gw-a", AllowedModels: []string{"m1"}},
		{Name: "b", Key: "sk-gw-b"},
	})
	if k, ok := keys.Lookup("sk-gw-a"); !ok || k.Name != "a" {
		t.Errorf("valid key a: %v %v", k, ok)
	}
	if k, ok := keys.Lookup("sk-gw-b"); !ok || k.Name != "b" {
		t.Errorf("valid key b: %v %v", k, ok)
	}
	for _, bad := range []string{"", "sk-gw-", "sk-gw-c", "sk-gw-a "} {
		if _, ok := keys.Lookup(bad); ok {
			t.Errorf("unknown key %q accepted", bad)
		}
	}
}
