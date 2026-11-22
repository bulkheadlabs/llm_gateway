package pii

import (
	"fmt"
	"testing"

	guardpii "github.com/bulkheadlabs/guardkit/pii"
)

// The detector's own cases run in guardkit. These tests pin what the
// gateway relies on: restore knows every detected kind, and the detection
// changes that came with guardkit (see openspec change refactor-use-guardkit)
// reach requests through redaction and come back on restore.

func TestRestoreCoversEveryKind(t *testing.T) {
	for _, k := range guardpii.Kinds {
		ph := fmt.Sprintf("[%s_999999]", k)
		if placeholderRe.FindString(ph) != ph {
			t.Errorf("restore does not match %s", ph)
		}
		if len(ph) > maxPlaceholderLen {
			t.Errorf("%s is longer than maxPlaceholderLen %d", ph, maxPlaceholderLen)
		}
		if !isPlaceholderPrefix(string(k) + "_1") {
			t.Errorf("stream restore does not hold back %s_1", k)
		}
	}
}

func TestRedactDetectionFromGuardkit(t *testing.T) {
	cases := []struct{ in, want string }{
		// Cards need a brand digit 2-6.
		{"card 4111 1111 1111 1111", "card [CARD_1]"},
		{"ts 1700000000004", "ts 1700000000004"},
		// Secret formats added by the merged detector.
		{"api_key=hunter2hunter2", "api_key=[SECRET_1]"},
		{`{"password": "correct-horse"}`, `{"password": "[SECRET_1]"}`},
		{"Authorization: Bearer abcd1234", "Authorization: Bearer [SECRET_1]"},
		{"stripe sk_live_abcdefghij12345", "stripe [SECRET_1]"},
		{"aws ASIAIOSFODNN7EXAMPLE", "aws [SECRET_1]"},
		// Unchanged: virtual keys and UUIDs are not secrets.
		{"virtual key sk-gw-support-001", "virtual key sk-gw-support-001"},
		{"id 550e8400-e29b-41d4-a716-446655440000", "id 550e8400-e29b-41d4-a716-446655440000"},
	}
	for _, tc := range cases {
		m := newMapping()
		got, _ := m.RedactString(tc.in)
		if got != tc.want {
			t.Errorf("RedactString(%q) = %q, want %q", tc.in, got, tc.want)
			continue
		}
		if back := m.RestoreString(got); back != tc.in {
			t.Errorf("RestoreString(%q) = %q, want %q", got, back, tc.in)
		}
	}
}

// TestTimestampIsLuhnValid keeps the timestamp case above meaningful: the
// old detector reported it as a card.
func TestTimestampIsLuhnValid(t *testing.T) {
	const digits = "1700000000004"
	sum := 0
	for i := range len(digits) {
		d := int(digits[len(digits)-1-i] - '0')
		if i%2 == 1 {
			if d *= 2; d > 9 {
				d -= 9
			}
		}
		sum += d
	}
	if sum%10 != 0 {
		t.Fatalf("%s fails Luhn", digits)
	}
}
