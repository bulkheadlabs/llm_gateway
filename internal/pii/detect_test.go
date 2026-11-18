package pii

import (
	"testing"
)

// found returns the matched substrings of the given kind.
func found(s string, k Kind) []string {
	var out []string
	for _, sp := range Detect(s) {
		if sp.Kind == k {
			out = append(out, s[sp.Start:sp.End])
		}
	}
	return out
}

func kinds(s string) map[Kind][]string {
	out := map[Kind][]string{}
	for _, sp := range Detect(s) {
		out[sp.Kind] = append(out[sp.Kind], s[sp.Start:sp.End])
	}
	return out
}

type detCase struct {
	in   string
	want []string // expected matches of the kind under test, in order
}

func runCases(t *testing.T, k Kind, cases []detCase) {
	t.Helper()
	for _, tc := range cases {
		got := found(tc.in, k)
		if len(got) != len(tc.want) {
			t.Errorf("%s in %q: got %q, want %q (all: %v)", k, tc.in, got, tc.want, kinds(tc.in))
			continue
		}
		for i := range got {
			if got[i] != tc.want[i] {
				t.Errorf("%s in %q: got %q, want %q", k, tc.in, got, tc.want)
			}
		}
	}
}

func TestEmail(t *testing.T) {
	runCases(t, Email, []detCase{
		{"Contact jane@acme.io or bob", []string{"jane@acme.io"}},
		{"mail: first.last+tag@sub.example.co.uk.", []string{"first.last+tag@sub.example.co.uk"}},
		{"a@x.com, b@y.org", []string{"a@x.com", "b@y.org"}},
		// negatives
		{"twitter handle @jane and user@localhost", nil},
		{"version 1.2.3@build", nil},
	})
}

func TestPhone(t *testing.T) {
	runCases(t, Phone, []detCase{
		{"call +1 415-555-0132 now", []string{"+1 415-555-0132"}},
		{"uk +44 20 7946 0958", []string{"+44 20 7946 0958"}},
		{"e164 +14155550132.", []string{"+14155550132"}},
		{"office (415) 555-0132", []string{"(415) 555-0132"}},
		{"dial 415.555.0132 or 415 555 0132", []string{"415.555.0132", "415 555 0132"}},
		{"london 020 7946 0958", []string{"020 7946 0958"}},
		// negatives
		{"date 2024-01-15 at 10:30", nil},
		{"order 1234567890 shipped", nil},
		{"ip 192.168.100.200", nil},
		{"version 10.2.3", nil},
		{"short +1 555-0132", nil},
	})
}

func TestCard(t *testing.T) {
	runCases(t, Card, []detCase{
		{"card 4111 1111 1111 1111 exp 12/29", []string{"4111 1111 1111 1111"}},
		{"amex 378282246310005", []string{"378282246310005"}},
		{"mc 5555-5555-5555-4444.", []string{"5555-5555-5555-4444"}},
		// negatives: fails Luhn, too short, glued to letters
		{"order 1234 5678 9012 3456", nil},
		{"id 411111111111", nil},
		{"ref X4111111111111111", nil},
	})
	// The non-Luhn 16-digit order number must not be tagged as anything.
	if k := kinds("order 1234 5678 9012 3456"); len(k) != 0 {
		t.Errorf("non-Luhn order number detected as %v", k)
	}
}

func TestSSN(t *testing.T) {
	runCases(t, SSN, []detCase{
		{"ssn 123-45-6789", []string{"123-45-6789"}},
		{"ssn 123 45 6789.", []string{"123 45 6789"}},
		// negatives: invalid area / group / serial, glued
		{"000-12-3456", nil},
		{"666-12-3456", nil},
		{"912-34-5678", nil},
		{"123-00-4567", nil},
		{"123-45-0000", nil},
		{"A123-45-6789", nil},
	})
}

func TestSecret(t *testing.T) {
	runCases(t, Secret, []detCase{
		{"key sk-proj-9fJ2kLm4Qx7Rt1Vb8Nw3Zy6Ap0Hd5Gs ok", []string{"sk-proj-9fJ2kLm4Qx7Rt1Vb8Nw3Zy6Ap0Hd5Gs"}},
		{"anthropic sk-ant-api03-AbCdEfGhIjKlMnOpQrSt", []string{"sk-ant-api03-AbCdEfGhIjKlMnOpQrSt"}},
		{"gh ghp_1234567890abcdefghijABCDEFGHIJ", []string{"ghp_1234567890abcdefghijABCDEFGHIJ"}},
		{"slack xoxb-12345-67890-AbCdEfGh", []string{"xoxb-12345-67890-AbCdEfGh"}},
		{"aws AKIAIOSFODNN7EXAMPLE", []string{"AKIAIOSFODNN7EXAMPLE"}},
		{"jwt eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjM0In0.dBjftJeZ4CVPmB92K27uhbUJU1p1r_wW1gFWFOEjXk", []string{"eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjM0In0.dBjftJeZ4CVPmB92K27uhbUJU1p1r_wW1gFWFOEjXk"}},
		{"Authorization: Bearer abc.DEF-123_456.xyz789token", []string{"abc.DEF-123_456.xyz789token"}},
		{"random 9fJ2kLm4Qx7Rt1Vb8Nw3Zy6Ap0Hd5GsXq end", []string{"9fJ2kLm4Qx7Rt1Vb8Nw3Zy6Ap0Hd5GsXq"}},
		// negatives
		{"uuid 550e8400-e29b-41d4-a716-446655440000", nil},
		{"commit 3f786850e387550fdab836ed7e6dc881de23001b", nil},
		{"func getUserByIdAndStatusV2 or OAuth2TokenRefreshHandlerV2", nil},
		{"snake internationalization_localization_2024", nil},
		{"task-management-dashboard-v2 and mask-everything-quickly-now", nil},
		{"virtual key sk-gw-support-001", nil},
	})
}

func TestPriorityResolvesOverlap(t *testing.T) {
	// A Luhn-valid number is also shaped like a phone number; it must be a card.
	s := "pay with 4111-1111-1111-1111 today"
	got := kinds(s)
	if len(got[Card]) != 1 || len(got[Phone]) != 0 {
		t.Errorf("overlap not resolved by priority: %v", got)
	}
}

func TestLuhn(t *testing.T) {
	for d, want := range map[string]bool{
		"4111111111111111": true,
		"378282246310005":  true,
		"1234567890123456": false,
		"411111111111":     false,
	} {
		if luhn(d) != want {
			t.Errorf("luhn(%s) != %v", d, want)
		}
	}
}

func TestCardNextToOtherNumbers(t *testing.T) {
	runCases(t, Card, []detCase{
		{"card 4111 1111 1111 1111 123", []string{"4111 1111 1111 1111"}},
		{"order 12 4111111111111111", []string{"4111111111111111"}},
		{"card 4111111111111111 0525", []string{"4111111111111111"}},
		{"4111-1111-1111-1111 exp 05/25", []string{"4111-1111-1111-1111"}},
		{"amex 3782 822463 10005, cvv 1234", []string{"3782 822463 10005"}},
		// negatives: lists of short numbers must not pass Luhn by chance
		{"scores 10 20 30 40 50 60 70 80 90", nil},
		{"ids 4111111111111111999", nil},
	})
}

func TestPhoneFollowedByNumber(t *testing.T) {
	runCases(t, Phone, []detCase{
		{"call +1 415 555 0132 12345", []string{"+1 415 555 0132"}},
		{"+44 20 7946 0958 12345", []string{"+44 20 7946 0958"}},
	})
}
