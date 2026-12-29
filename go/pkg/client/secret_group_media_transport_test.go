package client

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"nostr_bbs/pkg/media"
	"nostr_bbs/pkg/models"
	"nostr_bbs/pkg/storage"
	"nostr_bbs/pkg/tor"
)

func TestSecretGroupMediaTransport_RelayFallbackAndSecretModeFailClosed(t *testing.T) {
	origServers := media.DefaultBlossomServers
	origPreflight := media.BlossomPreflightTimeout
	t.Cleanup(func() {
		media.DefaultBlossomServers = origServers
		media.BlossomPreflightTimeout = origPreflight
		media.ResetBlossomHealthCache()
	})
	media.ResetBlossomHealthCache()
	media.BlossomPreflightTimeout = 150 * time.Millisecond
	// Block Blossom to exercise NostrClient -> Kind 30101 fallback through SecretGroups.
	media.DefaultBlossomServers = []string{"http://127.0.0.1:1"}

	mockRelay := newMockMediaRelay(t)

	aliceProf := fmt.Sprintf("sg_media_alice_%d", time.Now().UnixNano()%1000000)
	bobProf := fmt.Sprintf("sg_media_bob_%d", time.Now().UnixNano()%1000000)
	t.Cleanup(func() {
		storage.DeleteLocalProfile(aliceProf)
		storage.DeleteLocalProfile(bobProf)
	})

	cAlice, err := NewNostrClient(aliceProf, "NETMAIL", false)
	if err != nil {
		t.Fatalf("init Alice: %v", err)
	}
	defer cAlice.Close()
	cBob, err := NewNostrClient(bobProf, "NETMAIL", false)
	if err != nil {
		t.Fatalf("init Bob: %v", err)
	}
	defer cBob.Close()

	// Normal mode direct fallback with connected mock media relay.
	cAlice.TorMgr = &tor.TorManager{AllowDirectFallback: true, IsTorRunning: false}
	cBob.TorMgr = &tor.TorManager{AllowDirectFallback: true, IsTorRunning: false}
	for _, c := range []*NostrClient{cAlice, cBob} {
		c.mu.Lock()
		c.ConnectedRelays[mockRelay.url] = true
		c.RelayConns[mockRelay.url] = &RelayConnection{URL: mockRelay.url}
		c.mu.Unlock()
	}

	// Route Alice's published Secret Group Kind 42 and Kind 1059 invite events directly to Bob.
	cAlice.OnBroadcastEvent = func(ev *models.Event) {
		if ev != nil {
			cBob.HandleIncomingEvent(ev)
		}
	}

	grp, err := cAlice.SecretGroups.CreateGroup("Unified Transport Group")
	if err != nil {
		t.Fatalf("CreateGroup: %v", err)
	}
	if err := cAlice.SecretGroups.InviteMember(grp.ID, cBob.Storage.Config.PubHex); err != nil {
		t.Fatalf("InviteMember: %v", err)
	}
	joinDeadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(joinDeadline) && cBob.SecretGroups.GetGroup(grp.ID) == nil {
		time.Sleep(20 * time.Millisecond)
	}
	if cBob.SecretGroups.GetGroup(grp.ID) == nil {
		t.Fatal("Bob did not receive Secret Group invite")
	}

	// 1. Alice sends a ~126 KiB text file in normal mode -> Blossom blocked -> Kind 30101 fallback succeeds!
	srcPath := filepath.Join(t.TempDir(), "group_notes.txt")
	payload := bytes.Repeat([]byte("SECRET-GROUP-UNIFIED-STREAM-"), 4500) // ~126 KiB
	if err := os.WriteFile(srcPath, payload, 0600); err != nil {
		t.Fatalf("write src: %v", err)
	}

	sentMsg, err := cAlice.SecretGroups.SendFile(grp.ID, srcPath, nil)
	if err != nil {
		t.Fatalf("SecretGroups.SendFile via NostrClient unified pipeline failed: %v", err)
	}
	if sentMsg.Attachment == nil || !media.IsNostrMediaURL(sentMsg.Attachment.MediaURL) {
		t.Fatalf("expected nostr-media:// URL via automatic Kind 30101 fallback, got %+v", sentMsg.Attachment)
	}

	// Wait briefly for OnBroadcastEvent goroutine to deliver notice to Bob.
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		found := false
		for _, m := range cBob.SecretGroups.GetMessages(grp.ID) {
			if m != nil && m.Attachment != nil && m.Attachment.StreamID == sentMsg.Attachment.StreamID {
				found = true
				break
			}
		}
		if found {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}

	// 2. Bob downloads asynchronously via NostrClient unified media pipeline -> byte-for-byte match!
	bobSaveDir := filepath.Join(t.TempDir(), "downloads")
	dlPath, err := cBob.SecretGroups.DownloadFile(grp.ID, sentMsg.Attachment.StreamID, bobSaveDir)
	if err != nil {
		t.Fatalf("Bob SecretGroups.DownloadFile failed: %v", err)
	}
	got, err := os.ReadFile(dlPath)
	if err != nil {
		t.Fatalf("read downloaded: %v", err)
	}
	if !bytes.Equal(got, payload) {
		t.Fatalf("Secret Group downloaded bytes mismatch: got %d, want %d", len(got), len(payload))
	}

	// 3. Secret mode fail-closed Tor enforcement: when StrictTorOnly is true and Tor SOCKS5 is unavailable,
	// BOTH SendFile AND DownloadFile MUST fail closed without falling back to clearnet!
	strictNoTor := &tor.TorManager{
		IsTorRunning:        false,
		AllowDirectFallback: false,
		ProxyAddr:           "127.0.0.1:1", // unreachable SOCKS5 port
	}
	strictNoTor.SetStrictTorOnly(true)
	cAlice.TorMgr = strictNoTor
	cBob.TorMgr = strictNoTor

	if _, err := cAlice.SecretGroups.SendFile(grp.ID, srcPath, nil); err == nil || !strings.Contains(strings.ToLower(err.Error()), "tor") {
		t.Fatalf("expected secret-mode SendFile without Tor to fail closed, got: %v", err)
	}
	if _, err := cBob.SecretGroups.DownloadFile(grp.ID, sentMsg.Attachment.StreamID, bobSaveDir); err == nil || !strings.Contains(strings.ToLower(err.Error()), "tor") {
		t.Fatalf("expected secret-mode DownloadFile without Tor to fail closed, got: %v", err)
	}
}
