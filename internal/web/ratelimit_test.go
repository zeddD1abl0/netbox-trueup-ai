package web

import (
	"testing"
	"time"
)

func TestLimiterBurstAndRefill(t *testing.T) {
	t.Parallel()

	now := time.Unix(0, 0)
	l := NewLimiter(map[string]Limit{"route": {Rate: 1, Burst: 2}}, func() time.Time { return now })

	for i := range 2 {
		if ok, _ := l.Allow("route", "ip"); !ok {
			t.Fatalf("request %d refused within burst", i+1)
		}
	}
	ok, retry := l.Allow("route", "ip")
	if ok {
		t.Fatal("request beyond burst allowed")
	}
	if retry != time.Second {
		t.Errorf("retry after = %v, want 1s", retry)
	}

	now = now.Add(500 * time.Millisecond)
	if ok, _ := l.Allow("route", "ip"); ok {
		t.Fatal("request allowed before a token refilled")
	}
	now = now.Add(500 * time.Millisecond)
	if ok, _ := l.Allow("route", "ip"); !ok {
		t.Fatal("request refused after a token refilled")
	}
}

func TestLimiterSeparateSubjectsAndRoutes(t *testing.T) {
	t.Parallel()

	now := time.Unix(0, 0)
	l := NewLimiter(map[string]Limit{
		"a": {Rate: 1, Burst: 1},
		"b": {Rate: 1, Burst: 1},
	}, func() time.Time { return now })

	if ok, _ := l.Allow("a", "one"); !ok {
		t.Fatal("first request refused")
	}
	if ok, _ := l.Allow("a", "one"); ok {
		t.Fatal("second request for the same subject allowed")
	}
	if ok, _ := l.Allow("a", "two"); !ok {
		t.Fatal("another subject was limited")
	}
	if ok, _ := l.Allow("b", "one"); !ok {
		t.Fatal("another route was limited")
	}
	if ok, _ := l.Allow("unknown", "one"); !ok {
		t.Fatal("a route without a limit was limited")
	}
}

func TestLimiterCleanupAndCap(t *testing.T) {
	t.Parallel()

	now := time.Unix(0, 0)
	l := NewLimiter(map[string]Limit{"route": {Rate: 1, Burst: 1}}, func() time.Time { return now })
	l.max = 2
	l.ttl = time.Minute

	l.Allow("route", "one")
	now = now.Add(2 * time.Second)
	l.Allow("route", "two")
	now = now.Add(2 * time.Second)
	l.Allow("route", "three")
	if len(l.buckets) > 2 {
		t.Errorf("buckets = %d, want at most 2", len(l.buckets))
	}

	// After the TTL and a minute since the last cleanup, idle buckets go.
	now = now.Add(2 * time.Minute)
	l.Allow("route", "four")
	if len(l.buckets) != 1 {
		t.Errorf("buckets after cleanup = %d, want 1", len(l.buckets))
	}
}

func TestRateLimitSubject(t *testing.T) {
	t.Parallel()

	tests := map[string]string{
		"192.0.2.10":        "192.0.2.10",
		"2001:db8::1":       "2001:db8::/64",
		"2001:db8::2":       "2001:db8::/64",
		"2001:db8:1::1":     "2001:db8:1::/64",
		"not-an-address":    "not-an-address",
		"::ffff:192.0.2.10": "192.0.2.10",
	}
	for in, want := range tests {
		if got := rateLimitSubject(in); got != want {
			t.Errorf("rateLimitSubject(%q) = %q, want %q", in, got, want)
		}
	}
}
