package client

import (
	"os"
	"testing"

	"nostr_bbs/pkg/storage"
	"nostr_bbs/pkg/voice"
)

func newASCIITestClient(t *testing.T, prof string) *NostrClient {
	t.Helper()
	storage.DeleteLocalProfile(prof)
	t.Cleanup(func() {
		storage.DeleteLocalProfile(prof)
		os.Remove("nostr_" + prof + ".json")
		os.Remove("nostr_peers_" + prof + ".json")
		os.Remove("nostr_read_" + prof + ".json")
	})
	c, err := NewNostrClient(prof, "NETMAIL", false)
	if err != nil {
		t.Fatalf("Failed to create client: %v", err)
	}
	c.DisableHardwareAudio = true
	return c
}

func TestToggleASCIIVideoRequiresPeerSupport(t *testing.T) {
	c := newASCIITestClient(t, "test_ascii_toggle")

	peerPK := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	c.Storage.SavePeer(peerPK, "peer_noascii", "contact")
	c.mu.Lock()
	if c.AuthorNicks == nil {
		c.AuthorNicks = make(map[string]string)
	}
	c.AuthorNicks[peerPK] = "peer_noascii"
	c.mu.Unlock()

	if !c.StartCall(peerPK, "relay") {
		t.Fatal("StartCall returned false")
	}
	defer c.HangupCall()

	// No peer capability negotiated yet -> enabling must fail.
	if _, err := c.ToggleASCIIVideo(true); err == nil {
		t.Fatal("expected error enabling ASCII video without peer support")
	}

	// Negotiate support -> enabling works and the sender attaches video.
	c.mu.RLock()
	session := c.ActiveCall
	c.mu.RUnlock()
	if session == nil {
		t.Fatal("no active session")
	}
	session.SetPeerASCIIVideo(true)
	on, err := c.ToggleASCIIVideo(true)
	if err != nil || !on {
		t.Fatalf("ToggleASCIIVideo failed: on=%v err=%v", on, err)
	}

	enabled, peerSupported, _ := c.GetASCIIVideoState()
	if !enabled || !peerSupported {
		t.Fatalf("state mismatch: enabled=%v peer=%v", enabled, peerSupported)
	}

	// Disabling always works.
	off, err := c.ToggleASCIIVideo(false)
	if err != nil || off {
		t.Fatalf("disable failed: off=%v err=%v", off, err)
	}
}

func TestASCIIVideoGateBlocksFramesWithoutPeerFlag(t *testing.T) {
	s, err := voice.NewVoiceStreamSession(true, "", 0, 0, make([]byte, 32), "relay")
	if err != nil {
		t.Fatal(err)
	}
	s.SetASCIIVideoEnabled(true)
	// Peer never advertised support -> no video section must be produced.
	s.PushASCIILines(make([]string, 40))
	if got := testPopVideoMsg(s); got != nil {
		t.Fatal("video message produced without peer capability")
	}
	s.SetPeerASCIIVideo(true)
	if got := testPopVideoMsg(s); got == nil {
		t.Fatal("expected keyframe once peer capability is set")
	}
}

// testPopVideoMsg exposes the session video message builder for gating tests.
func testPopVideoMsg(s *voice.VoiceStreamSession) []byte {
	return s.PopASCIIVideoMsgForTest()
}
