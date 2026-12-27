package client

import (
	"os"
	"strings"
	"testing"
	"time"

	"nostr_bbs/pkg/storage"
)

func TestOutgoingCallTimeout(t *testing.T) {
	prof := "test_call_timeout_user"
	storage.DeleteLocalProfile(prof)
	defer storage.DeleteLocalProfile(prof)
	defer os.Remove("nostr_" + prof + ".json")
	defer os.Remove("nostr_peers_" + prof + ".json")
	defer os.Remove("nostr_read_" + prof + ".json")

	c, err := NewNostrClient(prof, "NETMAIL", false)
	if err != nil {
		t.Fatalf("Failed to create client: %v", err)
	}

	c.DisableHardwareAudio = true
	c.OutgoingCallTimeout = 200 * time.Millisecond

	peerPK := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	c.Storage.SavePeer(peerPK, "offline_peer", "contact")
	c.mu.Lock()
	if c.AuthorNicks == nil {
		c.AuthorNicks = make(map[string]string)
	}
	c.AuthorNicks[peerPK] = "offline_peer"
	c.mu.Unlock()

	hungUp := make(chan struct{}, 1)
	c.OnCallHangup = func() {
		select {
		case hungUp <- struct{}{}:
		default:
		}
	}

	started := c.StartCall(peerPK, "relay")
	if !started {
		t.Fatalf("StartCall returned false")
	}

	c.mu.RLock()
	ac := c.ActiveCall
	ans := c.ActiveCallAnswered
	c.mu.RUnlock()

	if ac == nil {
		t.Fatalf("Expected ActiveCall to be initialized")
	}
	if ans {
		t.Fatalf("Expected ActiveCallAnswered to be false")
	}

	// Wait for the timeout to fire (configured to 200ms)
	select {
	case <-hungUp:
		// success
	case <-time.After(1 * time.Second):
		t.Fatalf("OnCallHangup was not triggered within 1s")
	}

	c.mu.RLock()
	acAfter := c.ActiveCall
	c.mu.RUnlock()

	if acAfter != nil {
		t.Fatalf("Expected ActiveCall to be nil after timeout")
	}

	// Verify that recorded message has cancelled status
	msgs := c.GetChatMessages(peerPK)
	var callRecordFound bool
	for _, m := range msgs {
		if strings.Contains(m.Body, "Cancelled") || strings.Contains(m.Body, "No answer") {
			callRecordFound = true
			break
		}
	}
	if !callRecordFound {
		t.Fatalf("Expected call record to reflect cancelled/no answer status, got: %+v", msgs)
	}
}
