package client

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"nostr_bbs/pkg/media"
	"nostr_bbs/pkg/models"
	"nostr_bbs/pkg/secretgroups"
	"nostr_bbs/pkg/storage"
	"nostr_bbs/pkg/tor"
	"nostr_bbs/pkg/updater"
)

// TestOCR_H4_H3_SecretGroupsKillSwitchAndUnencryptedSHA verifies:
// - H4: wireSecretGroupsMediaTransport in non-strict mode does NOT flip allowDirect=true when Tor stops
//   while AllowDirectFallback=false (Kill-Switch remains fail-closed!).
func TestOCR_H4_H3_SecretGroupsKillSwitchAndUnencryptedSHA(t *testing.T) {
	priv := make([]byte, 32)
	_, _ = rand.Read(priv)
	pubHex := strings.Repeat("1", 64)

	// Configure Tor enabled with AllowDirectFallback=false (fail-closed Kill-Switch) and Tor STOPPED.
	tm := &tor.TorManager{
		IsEnabled:           true,
		IsTorRunning:        false,
		AllowDirectFallback: false,
		ProxyAddr:           "127.0.0.1:1",
	}

	c := &NostrClient{
		TorMgr:       tm,
		SecretGroups: secretgroups.NewManager(t.TempDir(), "alice", hex.EncodeToString(priv), pubHex, "Alice", nil),
	}
	c.wireSecretGroupsMediaTransport()

	grp, err := c.SecretGroups.CreateGroup("KillSwitch Test")
	if err != nil {
		t.Fatalf("CreateGroup: %v", err)
	}

	// Point at a public-style non-loopback Blossom URL: because Tor is enabled & stopped with
	// AllowDirectFallback==false, DownloadFile MUST fail closed via Tor Kill-Switch without direct connect!
	v2URL := media.ConstructMediaURLV2(
		"https://198.51.100.10/deadbeef",
		strings.Repeat("a", 64),
		strings.Repeat("b", 24),
		media.DefaultChunkSize,
		strings.Repeat("c", 64),
		"text/plain",
		"secret.txt",
		16,
	)
	grp.Messages = append(grp.Messages, &secretgroups.GroupMessage{
		ID:       "msg_ks",
		GroupID:  grp.ID,
		SenderPK: pubHex,
		Attachment: &secretgroups.FileAttachmentNotice{
			StreamID: "stream_ks",
			FileName: "secret.txt",
			FileSize: 16,
			SHA256:   strings.Repeat("c", 64),
			MediaURL: v2URL,
		},
	})

	_, dlErr := c.SecretGroups.DownloadFile(grp.ID, "stream_ks", t.TempDir())
	if dlErr == nil {
		t.Fatal("H4: expected fail-closed Tor kill-switch error when Tor is stopped with AllowDirectFallback=false")
	}
	if !strings.Contains(strings.ToLower(dlErr.Error()), "tor") && !strings.Contains(strings.ToLower(dlErr.Error()), "kill-switch") {
		t.Fatalf("H4: expected Tor kill-switch error, got: %v", dlErr)
	}
}

// TestOCR_H8_Sub16KBUploadCancelReturnsError verifies that canceling context during
// uploadFileViaNostrRelaysSub16KB never silently returns (ref, nil) with missing chunks.
func TestOCR_H8_Sub16KBUploadCancelReturnsError(t *testing.T) {
	mr := newMockMediaRelay(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// Confirm chunk 0 (seq==1) so probe + read-back passes, then cancel caller ctx on chunk 1!
	mr.onEvent = func(ev *models.Event, seq int) (bool, string, bool) {
		if seq == 1 {
			return true, "", false
		}
		cancel()
		return false, "canceled", true
	}

	// 40 KiB file -> 5 Sub-16KB chunks (8 KiB each)
	tmpFile := filepath.Join(t.TempDir(), "sub16.bin")
	payload := bytes.Repeat([]byte("Z"), 40*1024)
	if err := os.WriteFile(tmpFile, payload, 0600); err != nil {
		t.Fatalf("write sub16.bin: %v", err)
	}

	c := &NostrClient{
		TorMgr: &tor.TorManager{},
	}
	if _, err := c.uploadFileViaNostrRelaysSub16KB(ctx, "sess_sub16_cancel", tmpFile, "sub16.bin", []string{mr.url}, nil); err == nil {
		t.Fatal("H8: expected canceled uploadFileViaNostrRelaysSub16KB to return error, got nil")
	}
}

// TestOCR_M9_OutboxPurgeDoesNotConfirm verifies that PurgeInvalidOutboxEvent wakes WaitForConfirmation
// and returns false (never falsely marking rejected events as "sent").
func TestOCR_M9_OutboxPurgeDoesNotConfirm(t *testing.T) {
	c := &NostrClient{
		outboxPendingEvents: make(map[string]*models.Event),
		outboxEventToMsgID:  make(map[string]string),
		outboxLastSent:      make(map[string]time.Time),
		ConnectedRelays:     map[string]bool{"wss://mock.local": true},
	}

	badEv := &models.Event{ID: strings.Repeat("d", 64), Kind: 1059}
	c.RegisterPendingEvent(badEv, "local_msg_bad")

	go func() {
		time.Sleep(30 * time.Millisecond)
		c.PurgeInvalidOutboxEvent(badEv.ID, "invalid: malformed event")
	}()

	if confirmed := c.WaitForConfirmation("local_msg_bad", 500*time.Millisecond); confirmed {
		t.Fatal("M9: expected WaitForConfirmation to return false after PurgeInvalidOutboxEvent")
	}
	if c.IsEventConfirmed("local_msg_bad") || !c.IsEventFailed("local_msg_bad") {
		t.Fatalf("M9: unexpected state confirmed=%v failed=%v", c.IsEventConfirmed("local_msg_bad"), c.IsEventFailed("local_msg_bad"))
	}

	goodEv := &models.Event{ID: strings.Repeat("e", 64), Kind: 1059}
	c.RegisterPendingEvent(goodEv, "local_msg_good")
	go func() {
		time.Sleep(30 * time.Millisecond)
		c.MarkMessageSent(goodEv.ID)
	}()
	if confirmed := c.WaitForConfirmation("local_msg_good", 500*time.Millisecond); !confirmed {
		t.Fatal("M9: expected WaitForConfirmation to return true after MarkMessageSent")
	}
	if !c.IsEventConfirmed("local_msg_good") || c.IsEventFailed("local_msg_good") {
		t.Fatalf("M9: unexpected confirmed state confirmed=%v failed=%v", c.IsEventConfirmed("local_msg_good"), c.IsEventFailed("local_msg_good"))
	}
}

// TestOCR_H11_M13_M12_EndpointsConcurrencyWatermarkAndUpdaterHTTP verifies:
// - H11: concurrent handleNetworkEndpointsEvent racing rev 2 vs rev 3 never downgrades SQLite or pools.
// - M13: LoadCachedNetworkEndpoints rejects cached rev 2 when persisted SyncFeedEndpointsRevision is 5.
// - M12: updaterHTTPClient fails closed when TorMgr == nil and Storage == nil or policy == secret.
func TestOCR_H11_M13_M12_EndpointsConcurrencyWatermarkAndUpdaterHTTP(t *testing.T) {
	origCh := models.BuildChannel
	models.BuildChannel = models.BuildChannelProd
	defer func() { models.BuildChannel = origCh }()
	defer media.SetSignedBlossomServers(nil)

	priv1 := setupEndpointsTestSigner(t)
	st, err := storage.NewProfileStorageWithNetwork("test_ocr_ep_"+t.Name(), "test_ocr_net_"+t.Name())
	if err != nil {
		t.Fatalf("NewProfileStorageWithNetwork: %v", err)
	}
	defer st.Close()

	c := &NostrClient{
		Storage:      st,
		RelayConns:   make(map[string]*RelayConnection),
		updateChunks: make(map[string]*updater.ChunkPayload),
	}

	now := time.Now().Unix()
	ep2 := &updater.NetworkEndpointsManifest{
		Schema:         updater.EndpointsSchemaVersion,
		Channel:        "prod",
		Revision:       2,
		PublishedAt:    now,
		ExpiresAt:      now + 86400,
		Relays:         []string{"wss://rev2.example.net"},
		BlossomServers: []string{"https://rev2-blossom.example.net"},
	}
	ep3 := &updater.NetworkEndpointsManifest{
		Schema:         updater.EndpointsSchemaVersion,
		Channel:        "prod",
		Revision:       3,
		PublishedAt:    now,
		ExpiresAt:      now + 86400,
		Relays:         []string{"wss://rev3.example.net"},
		BlossomServers: []string{"https://rev3-blossom.example.net"},
	}
	ev2 := signEndpointsEvent(t, priv1, ep2)
	ev3 := signEndpointsEvent(t, priv1, ep3)

	// H11: Race rev 2 and rev 3 concurrently across multiple goroutines.
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(2)
		go func() {
			defer wg.Done()
			c.HandleIncomingUpdateEvent(ev2)
		}()
		go func() {
			defer wg.Done()
			c.HandleIncomingUpdateEvent(ev3)
		}()
	}
	wg.Wait()

	if got := c.GetLatestEndpointsManifest(); got == nil || got.Revision != 3 {
		t.Fatalf("H11: expected final revision 3, got %+v", got)
	}
	if rev := st.GetSyncState(SyncFeedEndpointsRevision); rev != 3 {
		t.Fatalf("H11: expected persisted SyncFeedEndpointsRevision == 3, got %d", rev)
	}
	if bl := media.GetEffectiveBlossomServers(); len(bl) == 0 || bl[0] != "https://rev3-blossom.example.net" {
		t.Fatalf("H11: expected rev 3 Blossom pool to win race, got %v", bl)
	}

	// M13: Persisted watermark (5) > cached JSON (rev 2) MUST be rejected by LoadCachedNetworkEndpoints.
	_ = st.SaveSyncStateText(SyncFeedCachedEndpoints, ev2.Content)
	_ = st.SaveSyncState(SyncFeedEndpointsRevision, 5)
	c2 := &NostrClient{
		Storage:      st,
		RelayConns:   make(map[string]*RelayConnection),
		updateChunks: make(map[string]*updater.ChunkPayload),
	}
	if restored := c2.LoadCachedNetworkEndpoints(); restored != nil {
		t.Fatalf("M13: expected cached rev 2 below watermark 5 to be rejected, got %+v", restored)
	}

	// M12: updaterHTTPClient MUST fail closed when TorMgr == nil and Storage == nil or policy == secret.
	cNoStorage := &NostrClient{}
	if _, err := cNoStorage.updaterHTTPClient(2 * time.Second); err == nil {
		t.Fatal("M12: expected updaterHTTPClient with nil TorMgr and nil Storage to fail closed")
	}
	_ = st.SaveProfileSecurityPolicy(models.DefaultProfileSecurityPolicy(true))
	cSecretNoTor := &NostrClient{Storage: st}
	if _, err := cSecretNoTor.updaterHTTPClient(2 * time.Second); err == nil {
		t.Fatal("M12: expected updaterHTTPClient in secret mode without TorMgr to fail closed")
	}
}
