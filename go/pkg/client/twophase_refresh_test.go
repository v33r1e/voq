package client

import (
	"testing"

	"nostr_bbs/pkg/models"
)

func TestDefaultRelaysContainsPrimal(t *testing.T) {
	found := false
	for _, r := range models.DEFAULT_RELAYS {
		if r == "wss://relay.primal.net" {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("Expected wss://relay.primal.net in models.DEFAULT_RELAYS, got: %v", models.DEFAULT_RELAYS)
	}
}

func TestDeferredSyncTimestamps(t *testing.T) {
	c := &NostrClient{
		pendingAreaTS: make(map[string]int64),
	}

	// Initial state: empty
	c.RecordPendingSyncTS("RU.SELFIE", 100)
	c.RecordPendingSyncTS("RU.SELFIE", 250)
	c.RecordPendingSyncTS("RU.SELFIE", 180) // Older timestamp shouldn't lower max
	c.RecordPendingSyncTS("GENERAL", 500)

	c.pendingSyncMu.Lock()
	selfieTS := c.pendingAreaTS["RU.SELFIE"]
	generalTS := c.pendingAreaTS["GENERAL"]
	c.pendingSyncMu.Unlock()

	if selfieTS != 250 {
		t.Errorf("Expected RU.SELFIE pending TS to be 250, got %d", selfieTS)
	}
	if generalTS != 500 {
		t.Errorf("Expected GENERAL pending TS to be 500, got %d", generalTS)
	}
}

func TestSecondaryRelayClosesEchoOnEOSE(t *testing.T) {
	c := &NostrClient{
		Running:         true,
		ConnectedRelays: make(map[string]bool),
		RelayConns:      make(map[string]*RelayConnection),
	}

	catRelayURL := "wss://cat1.relay"
	secRelayURL := "wss://sec2.relay"

	var closedSubs []string

	mockSend := func(payload interface{}) error {
		arr, ok := payload.([]interface{})
		if ok && len(arr) >= 2 && arr[0] == "CLOSE" {
			subID, _ := arr[1].(string)
			closedSubs = append(closedSubs, subID)
		}
		return nil
	}

	catConn := &RelayConnection{
		URL:         catRelayURL,
		Client:      c,
		activeSubs:  map[string]bool{"gecho_123": true, "gdm_123": true},
		sendRawFunc: mockSend,
	}
	secConn := &RelayConnection{
		URL:         secRelayURL,
		Client:      c,
		activeSubs:  map[string]bool{"gecho_123": true, "gdm_123": true},
		sendRawFunc: mockSend,
	}

	c.RelayConns[catRelayURL] = catConn
	c.RelayConns[secRelayURL] = secConn
	c.ConnectedRelays[catRelayURL] = true
	c.ConnectedRelays[secRelayURL] = true

	// Simulate secondary relay: CloseEchoCatchupSubs()
	secConn.CloseEchoCatchupSubs()

	// Verify gecho_ was closed on secondary relay
	if secConn.activeSubs["gecho_123"] {
		t.Errorf("Expected gecho_123 to be removed from secConn activeSubs")
	}
	// DM sub should remain open on secondary relay
	if !secConn.activeSubs["gdm_123"] {
		t.Errorf("Expected gdm_123 to remain active on secConn")
	}

	// Verify CLOSE message was sent
	foundClose := false
	for _, s := range closedSubs {
		if s == "gecho_123" {
			foundClose = true
			break
		}
	}
	if !foundClose {
		t.Errorf("Expected CLOSE gecho_123 to be sent, sent: %v", closedSubs)
	}
}

func TestManualRefreshLifecycle(t *testing.T) {
	c := &NostrClient{
		Running:         true,
		ConnectedRelays: make(map[string]bool),
		RelayConns:      make(map[string]*RelayConnection),
		pendingAreaTS:   make(map[string]int64),
	}

	rURL := "wss://test.relay"
	conn := &RelayConnection{
		URL:         rURL,
		Client:      c,
		activeSubs:  map[string]bool{"gecho_abc": true},
		sendRawFunc: func(p interface{}) error { return nil },
	}
	c.RelayConns[rURL] = conn
	c.ConnectedRelays[rURL] = true

	c.TriggerManualRefresh()

	if !c.IsFullSyncRequested() {
		t.Errorf("Expected IsFullSyncRequested() to be true right after TriggerManualRefresh")
	}

	c.RecordPendingSyncTS("RU.SELFIE", 1700000000)

	// Finish manual refresh
	c.FinishManualRefresh()

	// After manual refresh is finished, full sync should be false
	if c.IsFullSyncRequested() {
		t.Errorf("Expected IsFullSyncRequested() to be false after FinishManualRefresh")
	}
}
