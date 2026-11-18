package router

import (
	"net/http"
	"testing"
	"time"
)

func TestParseRetryAfter(t *testing.T) {
	now := time.Date(2026, 11, 18, 12, 0, 0, 0, time.UTC)
	for in, want := range map[string]int{
		"":                              0,
		"7":                             7,
		" 30 ":                          30,
		"-3":                            0,
		"soon":                          0,
		"Wed, 18 Nov 2026 12:00:20 GMT": 20,
		"Wed, 18 Nov 2026 11:59:00 GMT": 0, // in the past
	} {
		if got := parseRetryAfter(in, now); got != want {
			t.Errorf("parseRetryAfter(%q) = %d, want %d", in, got, want)
		}
	}
}

func TestMayBeBilled(t *testing.T) {
	for _, tc := range []struct {
		a    Attempt
		want bool
	}{
		{Attempt{Sent: true, Outcome: OutcomeTimeout}, true},                            // no answer yet
		{Attempt{Sent: true, Status: http.StatusOK, Outcome: OutcomeUnavailable}, true}, // body broke off
		{Attempt{Sent: true, Status: http.StatusTooManyRequests, Outcome: OutcomeRateLimited}, false},
		{Attempt{Sent: true, Status: http.StatusServiceUnavailable, Outcome: OutcomeUpstream}, false},
		{Attempt{Sent: false, Outcome: OutcomeTimeout}, false}, // never reached the provider
		{Attempt{Sent: true, Status: http.StatusOK, Outcome: OutcomeServed}, false},
	} {
		if got := tc.a.MayBeBilled(); got != tc.want {
			t.Errorf("%+v: MayBeBilled = %v, want %v", tc.a, got, tc.want)
		}
	}
}

func TestShortestRetryAfter(t *testing.T) {
	if got := shortestRetryAfter([]Attempt{{RetryAfter: 0}, {RetryAfter: 9}, {RetryAfter: 4}}); got != 4 {
		t.Errorf("got %d, want 4", got)
	}
	if got := shortestRetryAfter([]Attempt{{}, {}}); got != 0 {
		t.Errorf("got %d, want 0", got)
	}
}
