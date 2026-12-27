package core

import "testing"

func TestRelayWStoHTTP(t *testing.T) {
	if got := relayWStoHTTP("wss://relay.example.com"); got != "https://relay.example.com" {
		t.Fatalf("got %q, want https://relay.example.com", got)
	}
	if got := relayWStoHTTP("ws://127.0.0.1:8080"); got != "http://127.0.0.1:8080" {
		t.Fatalf("got %q, want http://127.0.0.1:8080", got)
	}
	if got := relayWStoHTTP("invalid://x"); got != "" {
		t.Fatalf("expected empty for unsupported scheme, got %q", got)
	}
}

func TestComputeMedianInt64(t *testing.T) {
	if got := computeMedianInt64([]int64{300, 10, 20}); got != 20 {
		t.Fatalf("odd median = %d, want 20", got)
	}
	if got := computeMedianInt64([]int64{10, 20, 30, 40}); got != 25 {
		t.Fatalf("even median = %d, want 25", got)
	}
}

func TestFormatClockSkewDuration(t *testing.T) {
	if got := formatClockSkewDuration(-12891); got != "3h 34m" {
		t.Fatalf("got %q, want 3h 34m", got)
	}
	if got := formatClockSkewDuration(360); got != "6m" {
		t.Fatalf("got %q, want 6m", got)
	}
}
