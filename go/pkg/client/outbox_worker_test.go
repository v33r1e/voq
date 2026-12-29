package client

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"nostr_bbs/pkg/media"
	"nostr_bbs/pkg/models"
	"nostr_bbs/pkg/p2pfile"
	"nostr_bbs/pkg/storage"
)

func TestPendingOutbox_Workflow(t *testing.T) {
	tempProf := fmt.Sprintf("test_outbox_%d", time.Now().UnixNano())
	tempNet := fmt.Sprintf("test_net_outbox_%d", time.Now().UnixNano())
	netDir := storage.GetNetworkStorageDir(tempNet)
	_ = os.MkdirAll(netDir, 0755)
	defer os.RemoveAll(netDir)
	defer storage.DeleteLocalProfile(tempProf)

	c, err := NewNostrClientWithNetwork(tempProf, "EN.NOSTR.BBS", false, models.BBS_NETWORK_TAG)
	if err != nil {
		t.Fatalf("Failed to create client: %v", err)
	}
	defer c.Close()

	// 1. Post a new Echomail message in current area
	ok, resMsg := c.PostMessage("All", "Pending Test Topic", "Hello, testing outbox pending status!", false, "", "")
	if !ok {
		t.Fatalf("PostMessage failed: %s", resMsg)
	}

	// 2. Find the posted message in AreaRawMessages
	var postedMsg *models.Message
	c.mu.RLock()
	currentArea := c.Area
	for _, m := range c.AreaRawMessages[currentArea] {
		if m != nil && m.Subj == "Pending Test Topic" {
			postedMsg = m
			break
		}
	}
	c.mu.RUnlock()

	if postedMsg == nil {
		t.Fatalf("Posted message not found in AreaRawMessages")
	}

	// 3. Verify status is 'pending' initially (not yet delivered by relay)
	if postedMsg.Status != "pending" {
		t.Fatalf("Expected posted message status to be 'pending', got: '%s'", postedMsg.Status)
	}
	if !c.IsEventPending(postedMsg.ID) {
		t.Fatalf("Expected IsEventPending(%s) to be true", postedMsg.ID)
	}

	// 4. Verify formatted tree item line displays [⏳ pending]
	vItem := &models.VisibleTreeItem{
		ItemType: "thread_reply",
		Msg:      postedMsg,
	}
	line := formatTreeItemLine(vItem)
	if !strings.Contains(line, "pending") {
		t.Fatalf("Expected formatTreeItemLine to contain 'pending', got: '%s'", line)
	}

	// 5. Simulate relay OK confirmation
	c.MarkMessageSent(postedMsg.ID)

	// 6. Verify status transitions to 'sent'
	if postedMsg.Status != "sent" {
		t.Fatalf("Expected status to become 'sent', got: '%s'", postedMsg.Status)
	}
	if c.IsEventPending(postedMsg.ID) {
		t.Fatalf("Expected IsEventPending to be false after MarkMessageSent")
	}

	// 7. Verify updated formatted line displays [✓ sent]
	lineSent := formatTreeItemLine(vItem)
	if !strings.Contains(lineSent, "sent") {
		t.Fatalf("Expected formatTreeItemLine to contain 'sent', got: '%s'", lineSent)
	}

	// 8. Verify SQLite status was updated to 'sent'
	allMsgs, err := c.Storage.LoadAllMessages()
	if err != nil {
		t.Fatalf("LoadAllMessages failed: %v", err)
	}
	var dbMsg *models.Message
	for _, m := range allMsgs[currentArea] {
		if m != nil && m.ID == postedMsg.ID {
			dbMsg = m
			break
		}
	}
	if dbMsg == nil {
		t.Fatalf("Message not found in SQLite")
	}
	if dbMsg.Status != "sent" {
		t.Fatalf("Expected SQLite message status 'sent', got: '%s'", dbMsg.Status)
	}
}

func TestPendingOutbox_SQLiteResend(t *testing.T) {
	tempProf := fmt.Sprintf("test_resend_%d", time.Now().UnixNano())
	tempNet := fmt.Sprintf("test_net_resend_%d", time.Now().UnixNano())
	netDir := storage.GetNetworkStorageDir(tempNet)
	_ = os.MkdirAll(netDir, 0755)
	defer os.RemoveAll(netDir)
	defer storage.DeleteLocalProfile(tempProf)

	c, err := NewNostrClientWithNetwork(tempProf, "EN.NOSTR.BBS", false, tempNet)
	if err != nil {
		t.Fatalf("Failed to create client: %v", err)
	}
	defer c.Close()

	myPK := hex.EncodeToString(c.PubKeyBytes)
	ev := c.CreateEvent(42, "Test pending replay", [][]string{{"t", "EN.NOSTR.BBS"}})
	evJSON, _ := json.Marshal(ev)

	// Store directly as pending in SQLite
	pendingMsg := &models.Message{
		ID:           ev.ID,
		From:         c.Nickname,
		FromPK:       myPK,
		To:           "All",
		Subj:         "Pending Replay",
		Body:         "Test pending replay",
		TS:           time.Now().Unix(),
		Status:       "pending",
		RawEventJSON: string(evJSON),
	}
	if err := c.Storage.InsertMessage("EN.NOSTR.BBS", pendingMsg); err != nil {
		t.Fatalf("Failed to insert pending message: %v", err)
	}

	// Clear memory outbox
	c.outboxMu.Lock()
	c.outboxPendingEvents = make(map[string]*models.Event)
	c.outboxEventToMsgID = make(map[string]string)
	c.outboxMu.Unlock()

	// Query pending from SQLite and verify signed Nostr event JSON was preserved intact
	pendingList, err := c.Storage.GetPendingMessages()
	if err != nil {
		t.Fatalf("GetPendingMessages failed: %v", err)
	}
	if len(pendingList) == 0 {
		t.Fatalf("Expected at least 1 pending message in SQLite")
	}
	var reloadedEv models.Event
	if err := json.Unmarshal([]byte(pendingList[0].RawEventJSON), &reloadedEv); err != nil {
		t.Fatalf("Failed to decode reloaded RawEventJSON: %v", err)
	}
	if reloadedEv.Kind != 42 || len(reloadedEv.PubKey) != 64 || len(reloadedEv.Sig) != 128 || reloadedEv.ID != ev.ID {
		t.Fatalf("Corrupted pending event reloaded from SQLite: kind=%d pubkeyLen=%d sigLen=%d id=%s (want kind=42 pubkey=64 sig=128 id=%s)",
			reloadedEv.Kind, len(reloadedEv.PubKey), len(reloadedEv.Sig), reloadedEv.ID, ev.ID)
	}

	// Simulate connected relay so RetryPendingOutbox actually reloads from SQLite and broadcasts
	c.mu.Lock()
	c.ConnectedRelays["wss://mock.outbox.relay"] = true
	c.mu.Unlock()
	c.RetryPendingOutbox()

	c.outboxMu.RLock()
	queuedEv := c.outboxPendingEvents[strings.ToLower(ev.ID)]
	c.outboxMu.RUnlock()
	if queuedEv == nil || queuedEv.Kind != 42 || len(queuedEv.PubKey) != 64 || len(queuedEv.Sig) != 128 {
		t.Fatalf("Expected RetryPendingOutbox to load valid signed Kind=42 event, got: %+v", queuedEv)
	}

	// MarkMessageSent on it
	c.MarkMessageSent(ev.ID)

	// Verify updated in SQLite to 'sent'
	pendingListAfter, _ := c.Storage.GetPendingMessages()
	for _, pm := range pendingListAfter {
		if pm.ID == ev.ID {
			t.Fatalf("Message %s should no longer be pending in SQLite", ev.ID)
		}
	}

	// Verify PurgeInvalidOutboxEvent clears recentOutboundEvents too
	badEv := c.CreateEvent(1, "invalid test", nil)
	c.RegisterPendingEvent(badEv, badEv.ID)
	c.recordRecentOutboundEvent(badEv)
	c.PurgeInvalidOutboxEvent(badEv.ID, "invalid: bad signature")
	if unacked := c.GetUnackedRecentOutboundEvents("wss://mock.outbox.relay"); len(unacked) > 0 {
		for _, u := range unacked {
			if strings.EqualFold(u.ID, badEv.ID) {
				t.Fatalf("Expected PurgeInvalidOutboxEvent to remove %s from recentOutboundEvents", badEv.ID)
			}
		}
	}
}

func TestImmediateSend_WhenRelayConfirms(t *testing.T) {
	tempProf := fmt.Sprintf("test_imm_%d", time.Now().UnixNano())
	tempNet := fmt.Sprintf("test_net_imm_%d", time.Now().UnixNano())
	netDir := storage.GetNetworkStorageDir(tempNet)
	_ = os.MkdirAll(netDir, 0755)
	defer os.RemoveAll(netDir)
	defer storage.DeleteLocalProfile(tempProf)

	c, err := NewNostrClientWithNetwork(tempProf, "EN.NOSTR.BBS", false, models.BBS_NETWORK_TAG)
	if err != nil {
		t.Fatalf("Failed to create client: %v", err)
	}
	defer c.Close()

	// Simulate an active relay connection so GetConnectedRelaysCount() > 0
	c.mu.Lock()
	c.ConnectedRelays["wss://mock.relay"] = true
	c.mu.Unlock()

	// Spawn a background watcher to immediately confirm any pending events as soon as they appear in outbox
	stopWatcher := make(chan struct{})
	go func() {
		for {
			select {
			case <-stopWatcher:
				return
			default:
				c.outboxMu.Lock()
				var toConfirm []string
				for id := range c.outboxPendingEvents {
					toConfirm = append(toConfirm, id)
				}
				c.outboxMu.Unlock()

				for _, id := range toConfirm {
					c.MarkMessageSent(id)
				}
				time.Sleep(5 * time.Millisecond)
			}
		}
	}()
	defer close(stopWatcher)

	// Post message
	ok, resMsg := c.PostMessage("All", "Immediate Test Topic", "Testing immediate delivery", false, "", "")
	if !ok {
		t.Fatalf("PostMessage failed: %s", resMsg)
	}

	// Verify the message in memory has Status == "sent" IMMEDIATELY
	var postedMsg *models.Message
	c.mu.RLock()
	for _, m := range c.AreaRawMessages[c.Area] {
		if m != nil && m.Subj == "Immediate Test Topic" {
			postedMsg = m
			break
		}
	}
	c.mu.RUnlock()

	if postedMsg == nil {
		t.Fatalf("Message not found in AreaRawMessages")
	}

	if postedMsg.Status != "sent" {
		t.Fatalf("Expected immediate status 'sent', got: '%s'", postedMsg.Status)
	}

	// Verify not in outbox
	if c.IsEventPending(postedMsg.ID) {
		t.Fatalf("Expected event to not be pending")
	}

	// Verify in DB as 'sent'
	var dbMsg *models.Message
	for i := 0; i < 20; i++ {
		allMsgs, err := c.Storage.LoadAllMessages()
		if err == nil {
			for _, m := range allMsgs[c.Area] {
				if m != nil && m.ID == postedMsg.ID {
					dbMsg = m
					break
				}
			}
		}
		if dbMsg != nil {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if dbMsg == nil {
		t.Fatalf("Message not found in DB")
	}
	if dbMsg.Status != "sent" {
		t.Fatalf("Expected DB status 'sent', got: '%s'", dbMsg.Status)
	}
}

func TestOutboxWorker_StatusErrorExcludedAndConnectedGuard(t *testing.T) {
	c := &NostrClient{
		Running:             true,
		RelayConns:          map[string]*RelayConnection{"wss://offline.relay": {}},
		ConnectedRelays:     make(map[string]bool),
		outboxPendingEvents: make(map[string]*models.Event),
		TransfersList: []*p2pfile.FileTransferItem{
			{
				ID:        "err-blossom-1",
				Direction: p2pfile.DirOutgoing,
				Status:    p2pfile.StatusError,
				Offer:     &p2pfile.FileOffer{Mode: "blossom"},
			},
		},
	}

	// StatusError Blossom transfer must NOT trigger HasPendingOutbox()
	if c.HasPendingOutbox() {
		t.Fatalf("expected HasPendingOutbox() == false when only StatusError blossom transfer exists")
	}

	// StatusPending Blossom transfer MUST trigger HasPendingOutbox()
	c.TransfersList = append(c.TransfersList, &p2pfile.FileTransferItem{
		ID:        "pending-blossom-2",
		Direction: p2pfile.DirOutgoing,
		Status:    p2pfile.StatusPending,
		Offer:     &p2pfile.FileOffer{Mode: "blossom"},
	})
	if !c.HasPendingOutbox() {
		t.Fatalf("expected HasPendingOutbox() == true when StatusPending blossom transfer exists")
	}

	// RetryPendingOutbox must skip broadcasting when 0 relays are connected (even if RelayConns is non-empty)
	broadcastCalled := false
	c.OnBroadcastEvent = func(ev *models.Event) {
		broadcastCalled = true
	}
	c.outboxPendingEvents["ev1"] = &models.Event{ID: "ev1"}
	c.RetryPendingOutbox()
	time.Sleep(20 * time.Millisecond)
	if broadcastCalled {
		t.Fatalf("expected RetryPendingOutbox() to skip broadcast when ConnectedRelays is empty")
	}
}

func TestOutboxWorker_ExponentialBackoff(t *testing.T) {
	fgExpected := []time.Duration{
		5 * time.Second,
		15 * time.Second,
		45 * time.Second,
		2 * time.Minute,
		5 * time.Minute,
		5 * time.Minute,
	}
	for i, want := range fgExpected {
		if got := nextOutboxBackoff(i, false); got != want {
			t.Fatalf("foreground attempt %d: expected %v, got %v", i, want, got)
		}
	}

	lpExpected := []time.Duration{
		5 * time.Second,
		45 * time.Second,
		135 * time.Second,
		6 * time.Minute,
		15 * time.Minute,
		15 * time.Minute,
	}
	for i, want := range lpExpected {
		if got := nextOutboxBackoff(i, true); got != want {
			t.Fatalf("low-power attempt %d: expected %v, got %v", i, want, got)
		}
	}
}

func TestOutboxWorker_PermanentUploadErrorClassification(t *testing.T) {
	permanent := []error{
		media.ErrRelayMediaSizeLimitExceeded,
		fmt.Errorf("wrapped: %w", media.ErrRelayMediaSizeLimitExceeded),
		os.ErrPermission,
		os.ErrNotExist,
		errors.New("open /data/local/tmp/.voq-media-up-123: permission denied"),
		errors.New("write failed: no space left on device"),
	}
	for _, err := range permanent {
		if !media.IsPermanentUploadError(err) {
			t.Fatalf("expected IsPermanentUploadError(%v) == true", err)
		}
	}

	transient := []error{
		errors.New("dial tcp: i/o timeout"),
		errors.New("connection reset by peer"),
		errors.New("all Blossom v2 upload attempts failed: 503 Service Unavailable"),
	}
	for _, err := range transient {
		if media.IsPermanentUploadError(err) {
			t.Fatalf("expected IsPermanentUploadError(%v) == false", err)
		}
	}
}



