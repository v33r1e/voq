package client

import (
	"testing"
	"time"

	"nostr_bbs/pkg/models"
)

func TestRelaySuspensionCooldownAndRecovery(t *testing.T) {
	testURL := "wss://dead-relay-test.invalid/"
	UnsuspendRelay(testURL)
	defer UnsuspendRelay(testURL)

	if IsRelaySuspended(testURL) {
		t.Fatalf("expected relay %s not to be suspended initially", testURL)
	}

	// 1. Mark relay suspended for a short cooldown (120ms) simulating failure
	SuspendRelay(testURL, 120*time.Millisecond, "dial tcp: lookup dead-relay-test.invalid: no such host")

	if !IsRelaySuspended(testURL) {
		t.Fatalf("expected relay %s to be marked suspended", testURL)
	}
	if !IsVoiceRelayBanned(testURL) {
		t.Fatalf("expected suspended relay %s to be rejected for voice streaming", testURL)
	}
	if sc := getRelayVoiceScore(testURL, 10); sc < 99999 {
		t.Fatalf("expected suspended relay to have penalty score >= 99999, got %d", sc)
	}

	// 2. Verify SelectReadRelays & EnsureRelayConnected skip suspended relay
	c := &NostrClient{
		RelayConns:      make(map[string]*RelayConnection),
		ConnectedRelays: make(map[string]bool),
	}
	goodURL := "wss://relay.damus.io"
	UnsuspendRelay(goodURL)
	c.RelayConns[testURL] = &RelayConnection{URL: testURL, LatencyMs: 5}
	c.RelayConns[goodURL] = &RelayConnection{URL: goodURL, LatencyMs: 50}
	c.ConnectedRelays[testURL] = true
	c.ConnectedRelays[goodURL] = true

	selected := c.SelectReadRelays(2)
	for _, s := range selected {
		if normalizeRelayURL(s) == normalizeRelayURL(testURL) {
			t.Fatalf("SelectReadRelays should exclude suspended relay %s, got %v", testURL, selected)
		}
	}
	if rc := c.EnsureRelayConnected(testURL); rc != nil {
		t.Fatalf("EnsureRelayConnected should return nil while relay is suspended")
	}

	// 3. Wait for cooldown expiry -> relay returns to active service (back online)
	time.Sleep(150 * time.Millisecond)
	if IsRelaySuspended(testURL) {
		t.Fatalf("expected relay %s to automatically recover after cooldown expiration", testURL)
	}
	if rem := GetRelaySuspensionRemaining(testURL); rem != 0 {
		t.Fatalf("expected 0 remaining suspension duration, got %v", rem)
	}

	// 4. Verify nostr.mom is preserved in DEFAULT_VOICE_RELAYS and handled dynamically if unreachable
	hasMom := false
	for _, r := range models.DEFAULT_VOICE_RELAYS {
		if r == "wss://nostr.mom" {
			hasMom = true
			break
		}
	}
	if !hasMom {
		t.Fatalf("expected wss://nostr.mom to remain in DEFAULT_VOICE_RELAYS and use 1h suspension when offline")
	}
}
