package client

import (
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"nostr_bbs/pkg/models"
	"nostr_bbs/pkg/storage"
)

func TestPinMessageAndThreadSorting(t *testing.T) {
	tempBaseDir, err := os.MkdirTemp("", "nostr_pin_test_*")
	if err != nil {
		t.Fatalf("Failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tempBaseDir)

	secretNet := "sec_pin_net:key777"
	moderatorNick := fmt.Sprintf("mod_%d", time.Now().UnixNano()%100000)

	c, err := NewNostrClientWithNetwork(moderatorNick, "", false, secretNet)
	if err != nil {
		t.Fatalf("Failed to create client: %v", err)
	}
	defer c.Close()

	now := time.Now().Unix()

	// 1. Create area and post two different topics in GENERAL
	_, _ = c.CreateEchoArea("GENERAL", "General discussions")
	// Older topic (t1)
	t1 := now - 500
	msg1 := &models.Message{
		ID:     "msg_pinned_root",
		From:   "alice",
		FromPK: "alice_pk_123",
		Subj:   "Important Announcement",
		Body:   "This is a rules post that must be pinned to the top",
		TS:     t1,
	}
	c.InsertMessageIntoArea(msg1, "GENERAL")

	// Newer topic (t2)
	t2 := now - 100
	msg2 := &models.Message{
		ID:     "msg_regular_root",
		From:   "bob",
		FromPK: "bob_pk_456",
		Subj:   "Casual Chat",
		Body:   "What's the weather today?",
		TS:     t2,
	}
	c.InsertMessageIntoArea(msg2, "GENERAL")

	c.SwitchArea("GENERAL")

	// Initially, msg2 (Casual Chat) is on top because it has a newer timestamp (t2 > t1)
	itemsBefore := c.GetVisibleItems()
	if len(itemsBefore) < 2 {
		t.Fatalf("Expected at least 2 items, got %d", len(itemsBefore))
	}
	if itemsBefore[0].Msg.ID != "msg_regular_root" {
		t.Fatalf("Expected newer topic on top before pin, got %s", itemsBefore[0].Msg.ID)
	}

	// 2. Moderator pins msg1 (Important Announcement)
	err = c.PinMessage("GENERAL", "msg_pinned_root")
	if err != nil {
		t.Fatalf("PinMessage failed: %v", err)
	}

	// 3. Verify msg1 is marked IsPinned and its thread floats to the VERY TOP
	itemsAfter := c.GetVisibleItems()
	if len(itemsAfter) < 2 {
		t.Fatalf("Expected at least 2 items after pin, got %d", len(itemsAfter))
	}
	if itemsAfter[0].Msg.ID != "msg_pinned_root" {
		t.Fatalf("Expected pinned message to float to the top, got %s", itemsAfter[0].Msg.ID)
	}
	if !itemsAfter[0].IsPinned {
		t.Fatalf("Expected top item to have IsPinned=true, got false")
	}
	if !itemsAfter[0].Thread.IsPinned {
		t.Fatalf("Expected thread to have IsPinned=true, got false")
	}

	// 4. Moderator unpins the message
	err = c.UnpinMessage("GENERAL")
	if err != nil {
		t.Fatalf("UnpinMessage failed: %v", err)
	}

	itemsUnpinned := c.GetVisibleItems()
	if itemsUnpinned[0].Msg.ID != "msg_regular_root" {
		t.Fatalf("Expected newer regular message to return to top after unpin, got %s", itemsUnpinned[0].Msg.ID)
	}
	if itemsUnpinned[0].IsPinned {
		t.Fatalf("Expected item to not be pinned after unpin, got true")
	}
}

func TestPurgeWatermarkDropsOldIncomingEvents(t *testing.T) {
	tempBaseDir, err := os.MkdirTemp("", "nostr_purge_test_*")
	if err != nil {
		t.Fatalf("Failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tempBaseDir)

	secretNet := "sec_purge_net:key888"
	userNick := fmt.Sprintf("user_%d", time.Now().UnixNano()%100000)

	c, err := NewNostrClientWithNetwork(userNick, "", false, secretNet)
	if err != nil {
		t.Fatalf("Failed to create client: %v", err)
	}
	defer c.Close()

	now := time.Now().Unix()
	cutoffTS := now - 86400 // Purge cutoff: 1 day ago

	// Set retention watermark in storage
	err = c.Storage.SaveAreaRetentionWatermark("GENERAL", cutoffTS)
	if err != nil {
		t.Fatalf("SaveAreaRetentionWatermark failed: %v", err)
	}

	// 1. Simulate relay sending an old event (2 days ago, older than cutoff)
	oldEv := &models.Event{
		ID:        "ev_purged_old",
		PubKey:    "11223344556677889900aabbccddeeff11223344556677889900aabbccddeeff",
		CreatedAt: now - (2 * 86400),
		Kind:      1,
		Content:   "I should be dropped by the retention watermark filter!",
		Tags: [][]string{
			{"subject", "Old Purged Post"},
			{"nick", "peer_old"},
			{"area", "GENERAL"},
			{"t", secretNet},
		},
	}
	oldEv.ID = oldEv.ComputeID()
	c.HandleIncomingEvent(oldEv)

	// Verify old message was DROPPED
	c.mu.RLock()
	rawOld := c.AreaRawMessages["GENERAL"]
	c.mu.RUnlock()
	for _, m := range rawOld {
		if m != nil && m.ID == oldEv.ID {
			t.Fatalf("Old event %s older than watermark was NOT dropped!", oldEv.ID)
		}
	}

	// 2. Simulate relay sending a fresh event (10 minutes ago, newer than cutoff)
	newEv := &models.Event{
		ID:        "ev_fresh_allowed",
		PubKey:    "11223344556677889900aabbccddeeff11223344556677889900aabbccddeeff",
		CreatedAt: now - 600,
		Kind:      1,
		Content:   "I am fresh and should be retained!",
		Tags: [][]string{
			{"subject", "Fresh Post"},
			{"nick", "peer_fresh"},
			{"area", "GENERAL"},
			{"t", secretNet},
		},
	}
	newEv.ID = newEv.ComputeID()
	c.HandleIncomingEvent(newEv)

	// Verify new message was ACCEPTED
	c.mu.RLock()
	rawNew := c.AreaRawMessages["GENERAL"]
	c.mu.RUnlock()
	foundNew := false
	for _, m := range rawNew {
		if m != nil && m.ID == newEv.ID {
			foundNew = true
			break
		}
	}
	if !foundNew {
		t.Fatalf("Fresh event %s newer than watermark was unexpectedly dropped!", newEv.ID)
	}
}

func TestPurgeMessagesZeroDaysAllCutoff(t *testing.T) {
	tempBaseDir, err := os.MkdirTemp("", "nostr_purge_zero_*")
	if err != nil {
		t.Fatalf("Failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tempBaseDir)

	secretNet := "sec_purge_zero:key999"
	userNick := fmt.Sprintf("user_%d", time.Now().UnixNano()%100000)

	c, err := NewNostrClientWithNetwork(userNick, "", false, secretNet)
	if err != nil {
		t.Fatalf("Failed to create client: %v", err)
	}
	defer c.Close()

	now := time.Now().Unix()

	// Insert test message created right now
	msg := &models.Message{
		ID:     "msg_test_to_wipe",
		From:   userNick,
		FromPK: fmt.Sprintf("%x", c.PubKeyBytes),
		Subj:   "Test Spam",
		Body:   "This is a test message that should be wiped by days=0 purge",
		TS:     now,
	}
	c.InsertMessageIntoArea(msg, "GENERAL")

	c.mu.RLock()
	countBefore := len(c.AreaRawMessages["GENERAL"])
	c.mu.RUnlock()
	if countBefore == 0 {
		t.Fatalf("Expected message to be in AreaRawMessages")
	}

	// Purge with days=0 and keepOwn=false (clean all test messages)
	deleted, err := c.PurgeMessages("GENERAL", 0, false)
	if err != nil {
		t.Fatalf("PurgeMessages(0) failed: %v", err)
	}
	if deleted < 1 {
		t.Fatalf("Expected at least 1 deleted message, got %d", deleted)
	}

	c.mu.RLock()
	countAfter := len(c.AreaRawMessages["GENERAL"])
	c.mu.RUnlock()
	if countAfter != 0 {
		t.Fatalf("Expected 0 messages remaining after days=0 purge, got %d", countAfter)
	}

	// Verify retention watermark was updated to >= now
	wm := c.Storage.GetAreaRetentionWatermark("GENERAL")
	if wm < now {
		t.Fatalf("Expected retention watermark >= %d, got %d", now, wm)
	}
}

func TestPinPersistenceAcrossNetworkSwitchAndRestartAndAreaSwitch(t *testing.T) {
	tempBaseDir, err := os.MkdirTemp("", "nostr_pin_switch_test_*")
	if err != nil {
		t.Fatalf("Failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tempBaseDir)

	net1 := "nostr_bbs_network_v1"
	net2 := "isolated_sec_net:key123"
	prof := fmt.Sprintf("mod_user_%d", time.Now().UnixNano()%100000)

	// 1. Start client on net1
	c1, err := NewNostrClientWithNetwork(prof, "", false, net1)
	if err != nil {
		t.Fatalf("Failed to create client c1: %v", err)
	}
	now := time.Now().Unix()

	// Post two messages in NOSTR.GENERAL
	msgOld := &models.Message{
		ID:     "msg_pinned_target",
		From:   "moderator",
		FromPK: fmt.Sprintf("%x", c1.PubKeyBytes),
		Subj:   "Persistent Rules Topic",
		Body:   "Must stay pinned forever across all switches!",
		TS:     now - 300,
	}
	msgNew := &models.Message{
		ID:     "msg_newer_normal",
		From:   "bob",
		FromPK: "bob_pk_999",
		Subj:   "New Chat",
		Body:   "Just another message",
		TS:     now - 50,
	}
	c1.InsertMessageIntoArea(msgOld, "NOSTR.GENERAL")
	c1.InsertMessageIntoArea(msgNew, "NOSTR.GENERAL")

	// Pin the older message
	if err := c1.PinMessage("NOSTR.GENERAL", "msg_pinned_target"); err != nil {
		t.Fatalf("PinMessage failed: %v", err)
	}

	// Verify it's pinned and on top
	items := c1.GetVisibleItemsForArea("NOSTR.GENERAL")
	if len(items) < 2 {
		t.Fatalf("Expected at least 2 items, got %d", len(items))
	}
	if items[0].Msg.ID != "msg_pinned_target" || !items[0].IsPinned {
		t.Fatalf("Expected msg_pinned_target to be pinned on top, got %s (isPinned=%v)", items[0].Msg.ID, items[0].IsPinned)
	}

	// --- 2. SWITCH CONFERENCES ---
	// Switch to NETMAIL
	c1.SwitchArea("NETMAIL")
	if c1.Area != "NETMAIL" {
		t.Fatalf("Expected area to be NETMAIL, got %s", c1.Area)
	}
	// Switch back to NOSTR.GENERAL
	c1.SwitchArea("NOSTR.GENERAL")
	itemsAfterAreaSwitch := c1.GetVisibleItemsForArea("NOSTR.GENERAL")
	if len(itemsAfterAreaSwitch) < 2 {
		t.Fatalf("Expected at least 2 items after area switch, got %d", len(itemsAfterAreaSwitch))
	}
	if itemsAfterAreaSwitch[0].Msg.ID != "msg_pinned_target" || !itemsAfterAreaSwitch[0].IsPinned {
		t.Fatalf("Pinned message lost top/pinned status after switching conferences! Got id=%s isPinned=%v",
			itemsAfterAreaSwitch[0].Msg.ID, itemsAfterAreaSwitch[0].IsPinned)
	}

	c1.Close()

	// --- 3. SWITCH NETWORKS ---
	// Connect to net2
	c2, err := NewNostrClientWithNetwork(prof, "", false, net2)
	if err != nil {
		t.Fatalf("Failed to create client on net2: %v", err)
	}
	c2.Close()

	// Switch BACK to net1
	c3, err := NewNostrClientWithNetwork(prof, "", false, net1)
	if err != nil {
		t.Fatalf("Failed to reconnect client to net1: %v", err)
	}
	defer c3.Close()

	// Check if pinned status is intact after network switch & restart
	itemsAfterNetSwitch := c3.GetVisibleItemsForArea("NOSTR.GENERAL")
	if len(itemsAfterNetSwitch) < 2 {
		t.Fatalf("Expected at least 2 items after network switch, got %d", len(itemsAfterNetSwitch))
	}
	if itemsAfterNetSwitch[0].Msg.ID != "msg_pinned_target" || !itemsAfterNetSwitch[0].IsPinned {
		t.Fatalf("Pinned message lost status after network switch and restart! Got id=%s isPinned=%v",
			itemsAfterNetSwitch[0].Msg.ID, itemsAfterNetSwitch[0].IsPinned)
	}

	// --- 4. VERIFY CONTACT ALIAS PRESERVATION ---
	contactPK := "aabbccddeeff00112233445566778899aabbccddeeff00112233445566778899"
	c3.Storage.SavePeer(contactPK, "My Friend Boris", "contact")

	// Simulate event/message arriving with raw pubkey or auto-nick
	c3.Storage.SavePeer(contactPK, contactPK, "echo")
	c3.Storage.UpdatePeerNickIfPresent(contactPK, "npub1somethingrandom")

	resolved := c3.Storage.ResolveNick(contactPK)
	if resolved != "My Friend Boris" {
		t.Fatalf("Expected contact alias 'My Friend Boris' to be preserved, got %q", resolved)
	}
}

func TestDirectMessagesHistoryNotLost(t *testing.T) {
	tempBaseDir, err := os.MkdirTemp("", "nostr_dm_history_test_*")
	if err != nil {
		t.Fatalf("Failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tempBaseDir)

	prof := fmt.Sprintf("dm_user_%d", time.Now().UnixNano()%100000)
	c, err := NewNostrClientWithNetwork(prof, "", false, "nostr_bbs_network_v1")
	if err != nil {
		t.Fatalf("Failed to create client: %v", err)
	}
	defer c.Close()

	peerPK := "1234567890abcdef1234567890abcdef1234567890abcdef1234567890abcdef"
	now := time.Now().Unix()

	// 1. Insert NETMAIL message without explicit PeerPK (e.g. from relay or legacy DB row)
	dm1 := &models.Message{
		ID:     "dm_msg_1",
		From:   "alice",
		FromPK: peerPK,
		To:     c.Nickname,
		Subj:   "Direct",
		Body:   "Yes",
		TS:     now - 30,
	}
	c.InsertMessageIntoArea(dm1, "NETMAIL")

	// 2. Insert another message shortly after with IDENTICAL body ("Yes") but 10 seconds later
	dm2 := &models.Message{
		ID:     "dm_msg_2",
		From:   "alice",
		FromPK: peerPK,
		To:     c.Nickname,
		Subj:   "Direct",
		Body:   "Yes",
		TS:     now - 20,
	}
	c.InsertMessageIntoArea(dm2, "NETMAIL")

	// Verify both messages are in NETMAIL tree and not dropped as duplicates
	items := c.GetVisibleItemsForArea("NETMAIL")
	if len(items) == 0 {
		t.Fatalf("Expected NETMAIL tree to contain peer thread, got 0 items")
	}

	// Peer thread should have both messages
	var peerThread *models.MessageThread
	for _, th := range c.AreaThreads["NETMAIL"] {
		if th != nil && th.ThreadType == "peer_chat" {
			peerThread = th
			break
		}
	}
	if peerThread == nil {
		t.Fatalf("Expected peer_chat thread in NETMAIL, none found")
	}
	if peerThread.Count() != 2 {
		t.Fatalf("Expected 2 messages in peer_chat thread (identical reply 'Yes' within 2 min should NOT be dropped), got %d", peerThread.Count())
	}
}

func TestPurgeAndReopenConferenceScenario(t *testing.T) {
	tempBaseDir, err := os.MkdirTemp("", "nostr_purge_reopen_*")
	if err != nil {
		t.Fatalf("Failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tempBaseDir)

	net1 := "nostr_bbs_network_v1"
	prof := fmt.Sprintf("purge_usr_%d", time.Now().UnixNano()%100000)

	c, err := NewNostrClientWithNetwork(prof, "NOSTR.GENERAL", false, net1)
	if err != nil {
		t.Fatalf("Failed to create client: %v", err)
	}
	defer c.Close()

	now := time.Now().Unix()

	// 1. Message from peer, 5 days ago
	oldPeerEv := &models.Event{
		ID:        "ev_peer_old_5d",
		PubKey:    "1111111111111111111111111111111111111111111111111111111111111111",
		CreatedAt: now - (5 * 86400),
		Kind:      1,
		Content:   "Old peer message from 5 days ago",
		Tags: [][]string{
			{"subject", "Old Topic"},
			{"nick", "peer_old"},
			{"area", "NOSTR.GENERAL"},
			{"t", "nostr_bbs_network_v1"},
			{"t", "NOSTR.GENERAL"},
		},
	}
	oldPeerEv.ID = oldPeerEv.ComputeID()
	c.HandleIncomingEvent(oldPeerEv)

	// 2. Message from peer, 1 hour ago
	freshPeerEv := &models.Event{
		ID:        "ev_peer_fresh_1h",
		PubKey:    "1111111111111111111111111111111111111111111111111111111111111111",
		CreatedAt: now - 3600,
		Kind:      1,
		Content:   "Fresh peer message from 1 hour ago",
		Tags: [][]string{
			{"subject", "Fresh Topic"},
			{"nick", "peer_fresh"},
			{"area", "NOSTR.GENERAL"},
			{"t", "nostr_bbs_network_v1"},
			{"t", "NOSTR.GENERAL"},
		},
	}
	freshPeerEv.ID = freshPeerEv.ComputeID()
	c.HandleIncomingEvent(freshPeerEv)

	// Verify both messages are in NOSTR.GENERAL
	c.mu.RLock()
	countBefore := len(c.AreaRawMessages["NOSTR.GENERAL"])
	c.mu.RUnlock()
	if countBefore < 2 {
		t.Fatalf("Expected at least 2 messages before purge, got %d", countBefore)
	}

	// 3. User purges messages older than 2 days, keepOwn=true
	deleted, err := c.PurgeMessages("NOSTR.GENERAL", 2, true)
	if err != nil {
		t.Fatalf("PurgeMessages failed: %v", err)
	}
	if deleted < 1 {
		t.Fatalf("Expected at least 1 deleted message, got %d", deleted)
	}

	c.mu.RLock()
	rawAfter := c.AreaRawMessages["NOSTR.GENERAL"]
	c.mu.RUnlock()
	for _, m := range rawAfter {
		if m != nil && m.ID == oldPeerEv.ID {
			t.Fatalf("oldPeerEv was NOT removed from AreaRawMessages after purge!")
		}
	}

	// 4. User switches area to NETMAIL, then switches back to NOSTR.GENERAL
	c.SwitchArea("NETMAIL")
	c.SwitchArea("NOSTR.GENERAL")

	// 5. In real life, RefreshAreaMessages reconnects or resubscribes to relays.
	// Relay sends oldPeerEv again!
	c.HandleIncomingEvent(oldPeerEv)

	// Check if oldPeerEv was rejected or re-inserted!
	c.mu.RLock()
	rawReopened := c.AreaRawMessages["NOSTR.GENERAL"]
	c.mu.RUnlock()
	for _, m := range rawReopened {
		if m != nil && m.ID == oldPeerEv.ID {
			t.Fatalf("BUG REPRODUCED: oldPeerEv reappeared in AreaRawMessages after conference reopen!")
		}
	}
}

func TestIndividualSincePerPurgedArea(t *testing.T) {
	tempBaseDir, err := os.MkdirTemp("", "nostr_indiv_since_*")
	if err != nil {
		t.Fatalf("Failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tempBaseDir)

	net1 := "nostr_bbs_network_v1"
	prof := fmt.Sprintf("indiv_usr_%d", time.Now().UnixNano()%100000)

	c, err := NewNostrClientWithNetwork(prof, "NOSTR.GENERAL", false, net1)
	if err != nil {
		t.Fatalf("Failed to create client: %v", err)
	}
	defer c.Close()

	now := time.Now().Unix()

	// Ensure GENERAL area exists
	c.mu.Lock()
	c.AreasMap["GENERAL"] = &models.EchoArea{Name: "GENERAL", CreatedAt: now}
	c.AreasList = append(c.AreasList, c.AreasMap["GENERAL"])
	c.mu.Unlock()

	// 1. Purge ONLY NOSTR.GENERAL messages older than 2 days
	deleted, err := c.PurgeMessages("NOSTR.GENERAL", 2, true)
	if err != nil {
		t.Fatalf("PurgeMessages failed: %v", err)
	}
	_ = deleted

	// 2. Verify retention watermarks: NOSTR.GENERAL must have a cutoff, GENERAL must have 0
	wmBBS := c.Storage.GetAreaRetentionWatermark("NOSTR.GENERAL")
	wmGen := c.Storage.GetAreaRetentionWatermark("GENERAL")

	cutoffExpected := now - (2 * 86400)
	if wmBBS < cutoffExpected-10 || wmBBS > cutoffExpected+10 {
		t.Fatalf("Expected NOSTR.GENERAL watermark near %d, got %d", cutoffExpected, wmBBS)
	}
	if wmGen != 0 {
		t.Fatalf("Expected GENERAL watermark to be 0 (untouched), got %d", wmGen)
	}

	// 3. Verify sync timestamps
	syncBBS := c.GetAreaSyncTimestamp("NOSTR.GENERAL")
	if syncBBS < wmBBS {
		t.Fatalf("Expected BBS sync timestamp to be at least watermark %d, got %d", wmBBS, syncBBS)
	}

	// 4. Send old event to NOSTR.GENERAL (5 days ago)
	oldEv := &models.Event{
		ID:        "ev_old_ru_bbs",
		PubKey:    "2222222222222222222222222222222222222222222222222222222222222222",
		CreatedAt: now - (5 * 86400),
		Kind:      1,
		Content:   "Old BBS post",
		Tags: [][]string{
			{"subject", "Old BBS"},
			{"nick", "peer_old"},
			{"area", "NOSTR.GENERAL"},
			{"t", "nostr_bbs_network_v1"},
			{"t", "NOSTR.GENERAL"},
		},
	}
	oldEv.ID = oldEv.ComputeID()
	c.HandleIncomingEvent(oldEv)

	// Verify old event was rejected and marked in SeenEvents / Storage
	c.mu.RLock()
	seen := c.SeenEvents[oldEv.ID]
	c.mu.RUnlock()
	if !seen {
		t.Fatalf("Expected oldEv to be permanently marked as seen in SeenEvents, but it was not!")
	}
	if !c.Storage.IsDeleted(oldEv.ID) {
		t.Fatalf("Expected oldEv to be marked as deleted in storage tombstone!")
	}

	// Verify old event is NOT in AreaRawMessages
	c.mu.RLock()
	for _, m := range c.AreaRawMessages["NOSTR.GENERAL"] {
		if m != nil && m.ID == oldEv.ID {
			t.Fatalf("oldEv was inserted into AreaRawMessages despite being older than cutoff!")
		}
	}
	c.mu.RUnlock()

	// 5. Send fresh event to NOSTR.GENERAL (10 min ago)
	freshEv := &models.Event{
		ID:        "ev_fresh_ru_bbs",
		PubKey:    "2222222222222222222222222222222222222222222222222222222222222222",
		CreatedAt: now - 600,
		Kind:      1,
		Content:   "Fresh BBS post",
		Tags: [][]string{
			{"subject", "Fresh BBS"},
			{"nick", "peer_fresh"},
			{"area", "NOSTR.GENERAL"},
			{"t", "nostr_bbs_network_v1"},
			{"t", "NOSTR.GENERAL"},
		},
	}
	freshEv.ID = freshEv.ComputeID()
	c.HandleIncomingEvent(freshEv)

	// Verify fresh event IS present in AreaRawMessages
	foundFresh := false
	c.mu.RLock()
	for _, m := range c.AreaRawMessages["NOSTR.GENERAL"] {
		if m != nil && m.ID == freshEv.ID {
			foundFresh = true
			break
		}
	}
	c.mu.RUnlock()
	if !foundFresh {
		t.Fatalf("freshEv was NOT inserted into AreaRawMessages!")
	}

	// 6. Switch areas back and forth and verify oldEv never reappears
	c.SwitchArea("GENERAL")
	c.SwitchArea("NOSTR.GENERAL")

	c.mu.RLock()
	for _, m := range c.AreaRawMessages["NOSTR.GENERAL"] {
		if m != nil && m.ID == oldEv.ID {
			t.Fatalf("oldEv reappeared in AreaRawMessages after SwitchArea!")
		}
	}
	c.mu.RUnlock()
}

func TestPurgeReentry(t *testing.T) {
	tempBaseDir, err := os.MkdirTemp("", "nostr_reentry_*")
	if err != nil {
		t.Fatalf("Failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tempBaseDir)

	storage.BaseDataDir = tempBaseDir
	defer func() { storage.BaseDataDir = "" }()

	net1 := "nostr_bbs_network_v1"
	prof := "alice"

	c, err := NewNostrClientWithNetwork(prof, "NOSTR.GENERAL", false, net1)
	if err != nil {
		t.Fatalf("Failed to create client: %v", err)
	}

	now := time.Now().Unix()

	// Peer sends old event (5 days ago)
	oldEv := &models.Event{
		ID:        "ev_old_peer_msg",
		PubKey:    "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
		CreatedAt: now - (5 * 86400),
		Kind:      1,
		Content:   "Old peer post",
		Tags: [][]string{
			{"subject", "Old BBS Topic"},
			{"nick", "peer_bob"},
			{"area", "NOSTR.GENERAL"},
			{"t", "nostr_bbs_network_v1"},
			{"t", "NOSTR.GENERAL"},
		},
	}
	oldEv.ID = oldEv.ComputeID()
	c.HandleIncomingEvent(oldEv)

	// Save to DB via InsertMessageIntoArea
	c.mu.RLock()
	count := len(c.AreaRawMessages["NOSTR.GENERAL"])
	c.mu.RUnlock()
	if count == 0 {
		t.Fatalf("Expected old message in AreaRawMessages")
	}

	// Purge messages older than 2 days
	deleted, err := c.PurgeMessages("NOSTR.GENERAL", 2, true)
	if err != nil {
		t.Fatalf("PurgeMessages failed: %v", err)
	}
	t.Logf("PurgeMessages returned deleted = %d", deleted)

	c.mu.RLock()
	countAfter := len(c.AreaRawMessages["NOSTR.GENERAL"])
	c.mu.RUnlock()
	if countAfter != 0 {
		t.Fatalf("Expected 0 messages after purge, got %d", countAfter)
	}

	// Close first client session
	c.Close()

	// Reopen second client session (user enters second time)
	c2, err := NewNostrClientWithNetwork(prof, "NOSTR.GENERAL", false, net1)
	if err != nil {
		t.Fatalf("Failed to reopen client: %v", err)
	}
	defer c2.Close()

	c2.mu.RLock()
	countReopened := len(c2.AreaRawMessages["NOSTR.GENERAL"])
	c2.mu.RUnlock()
	if countReopened != 0 {
		t.Fatalf("BUG REPRODUCED on startup: AreaRawMessages has %d messages from SQLite!", countReopened)
	}

	// Now simulate relay sending oldEv again upon connection
	c2.HandleIncomingEvent(oldEv)

	c2.mu.RLock()
	countAfterRelay := len(c2.AreaRawMessages["NOSTR.GENERAL"])
	c2.mu.RUnlock()
	if countAfterRelay != 0 {
		t.Fatalf("BUG REPRODUCED on relay stream: oldEv reappeared in AreaRawMessages after second entry!")
	}
}

func TestInspectAliceActualDB(t *testing.T) {
	dbPath := "../../../networks/nostr_bbs_network_v1/nostr_alice.db"
	if _, err := os.Stat(dbPath); err != nil {
		t.Skip("Real alice db not found at", dbPath)
	}

	db, err := storage.OpenSQLiteDB(dbPath)
	if err != nil {
		t.Fatalf("Failed to open alice db: %v", err)
	}
	defer db.Close()

	wm := db.GetAreaRetentionWatermark("alice", "NOSTR.GENERAL")
	t.Logf("alice NOSTR.GENERAL watermark = %d (%s)", wm, time.Unix(wm, 0).Format(time.RFC3339))

	allMsgs, err := db.LoadAllMessages("alice")
	if err != nil {
		t.Fatalf("LoadAllMessages error: %v", err)
	}
	for area, msgs := range allMsgs {
		t.Logf("Area %s: %d messages", area, len(msgs))
		for i, m := range msgs {
			if i < 5 {
				t.Logf("  [%d] id=%s from=%s ts=%d (%s) isOwn=%v", i, m.ID[:min(8, len(m.ID))], m.From, m.TS, time.Unix(m.TS, 0).Format(time.RFC3339), m.From == "alice")
			}
		}
	}
}

func TestRealRelayEventHandlingOnAliceDB(t *testing.T) {
	dbPath := "../../../networks/nostr_bbs_network_v1/nostr_alice.db"
	if _, err := os.Stat(dbPath); err != nil {
		t.Skip("Real alice db not found at", dbPath)
	}

	absWorkDir, _ := filepath.Abs("../../..")
	storage.BaseDataDir = absWorkDir
	defer func() { storage.BaseDataDir = "" }()

	c, err := NewNostrClientWithNetwork("alice", "NOSTR.GENERAL", false, "nostr_bbs_network_v1")
	if err != nil {
		t.Fatalf("Failed to create client: %v", err)
	}
	defer c.Close()

	t.Logf("c.Storage: ProfileName=%q, NetworkKey=%q, DataDir=%q, DBPath=%q", c.Storage.ProfileName, c.Storage.NetworkKey, c.Storage.DataDir, c.Storage.DBPath)
	wm := c.Storage.GetAreaRetentionWatermark("NOSTR.GENERAL")
	t.Logf("c.Storage watermark for NOSTR.GENERAL = %d", wm)
	if wm == 0 {
		// Also check direct DB query
		rawWM := c.Storage.DB.GetAreaRetentionWatermark(c.Storage.ProfileName, "NOSTR.GENERAL")
		t.Logf("c.Storage.DB.GetAreaRetentionWatermark(%q, 'NOSTR.GENERAL') = %d", c.Storage.ProfileName, rawWM)
		rawWMNoProf := c.Storage.DB.GetAreaRetentionWatermark("", "NOSTR.GENERAL")
		t.Logf("c.Storage.DB.GetAreaRetentionWatermark('', 'NOSTR.GENERAL') = %d", rawWMNoProf)
		t.Fatalf("Watermark is 0! Expected 1792710438")
	}

	// Real event from October 19 (timestamp 1792360717)
	realOldEv := &models.Event{
		ID:        "e7b6f448902a896b505e949377f09cf055ac88c5436816cdb9a2ad83c47071dd",
		PubKey:    "d4a9c49d98055f565e02d1601e2336d618f6de070620ea313956219effdef5b1",
		CreatedAt: 1792360717,
		Kind:      1,
		Content:   "Hello everyone in NOSTR.GENERAL!",
		Tags: [][]string{
			{"subject", "Echo test"},
			{"nick", "bob"},
			{"t", "nostr_bbs_network_v1"},
			{"t", "NOSTR.GENERAL"},
		},
	}

	c.HandleIncomingEvent(realOldEv)

	c.mu.RLock()
	raw := c.AreaRawMessages["NOSTR.GENERAL"]
	c.mu.RUnlock()

	for _, m := range raw {
		if m != nil && m.ID == realOldEv.ID {
			t.Fatalf("BUG CONFIRMED: realOldEv was accepted into AreaRawMessages!")
		}
	}
	t.Logf("Success: realOldEv was correctly rejected (AreaRawMessages len=%d)", len(raw))
}

func TestGUIExactPurgeReentryScenarios(t *testing.T) {
	tempBaseDir, err := os.MkdirTemp("", "nostr_gui_test_*")
	if err != nil {
		t.Fatalf("Failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tempBaseDir)

	storage.BaseDataDir = tempBaseDir
	defer func() { storage.BaseDataDir = "" }()

	netKey := "nostr_bbs_network_v1"
	prof := "alice"

	c, err := NewNostrClientWithNetwork(prof, "NOSTR.GENERAL", false, netKey)
	if err != nil {
		t.Fatalf("Failed to create client: %v", err)
	}
	defer c.Close()

	now := time.Now().Unix()
	oldTS := now - (5 * 86400) // 5 days ago

	// Scenario A: Message from bob (other peer)
	bobEv := &models.Event{
		ID:        "msg_bob_old",
		PubKey:    "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
		CreatedAt: oldTS,
		Kind:      1,
		Content:   "Hello from bob 5 days ago",
		Tags: [][]string{
			{"subject", "Bob Subject"},
			{"nick", "bob"},
			{"area", "NOSTR.GENERAL"},
			{"t", "nostr_bbs_network_v1"},
			{"t", "NOSTR.GENERAL"},
		},
	}
	bobEv.ID = bobEv.ComputeID()
	c.HandleIncomingEvent(bobEv)

	// Scenario B: Message from alice herself (own message)
	alicePKHex := hex.EncodeToString(c.PubKeyBytes)
	aliceEv := &models.Event{
		ID:        "msg_alice_old",
		PubKey:    alicePKHex,
		CreatedAt: oldTS,
		Kind:      1,
		Content:   "My own post 5 days ago",
		Tags: [][]string{
			{"subject", "Alice Subject"},
			{"nick", "alice"},
			{"area", "NOSTR.GENERAL"},
			{"t", "nostr_bbs_network_v1"},
			{"t", "NOSTR.GENERAL"},
		},
	}
	aliceEv.ID = aliceEv.ComputeID()
	c.HandleIncomingEvent(aliceEv)

	c.mu.RLock()
	prePurgeCount := len(c.AreaRawMessages["NOSTR.GENERAL"])
	c.mu.RUnlock()
	t.Logf("Before purge: %d messages in NOSTR.GENERAL", prePurgeCount)

	// User purges messages older than 2 days in GUI with keepOwn = false (wants clean conference)
	purgedCnt, err := c.PurgeMessages("NOSTR.GENERAL", 2, false)
	if err != nil {
		t.Fatalf("PurgeMessages failed: %v", err)
	}
	t.Logf("PurgeMessages with keepOwn=false purged %d messages", purgedCnt)

	c.mu.RLock()
	postPurgeCount := len(c.AreaRawMessages["NOSTR.GENERAL"])
	c.mu.RUnlock()
	if postPurgeCount != 0 {
		t.Fatalf("Expected 0 messages in AreaRawMessages after purge, got %d", postPurgeCount)
	}

	// 1. User switches area to NETMAIL, then switches back to NOSTR.GENERAL
	c.SwitchArea("NETMAIL")
	c.SwitchArea("NOSTR.GENERAL")

	c.mu.RLock()
	afterSwitchCount := len(c.AreaRawMessages["NOSTR.GENERAL"])
	c.mu.RUnlock()
	if afterSwitchCount != 0 {
		t.Fatalf("BUG REPRODUCED: SwitchArea resurrected %d messages in NOSTR.GENERAL!", afterSwitchCount)
	}

	// 2. User clicks Refresh / ReloadAreaFromStorage
	c.ReloadAreaFromStorage("NOSTR.GENERAL")

	c.mu.RLock()
	afterReloadCount := len(c.AreaRawMessages["NOSTR.GENERAL"])
	c.mu.RUnlock()
	if afterReloadCount != 0 {
		t.Fatalf("BUG REPRODUCED: ReloadAreaFromStorage resurrected %d messages in NOSTR.GENERAL!", afterReloadCount)
	}

	// 3. Relay attempts to stream old events again
	c.HandleIncomingEvent(bobEv)
	c.HandleIncomingEvent(aliceEv)

	c.mu.RLock()
	afterRelayCount := len(c.AreaRawMessages["NOSTR.GENERAL"])
	c.mu.RUnlock()
	if afterRelayCount != 0 {
		t.Fatalf("BUG REPRODUCED: Relay re-stream resurrected %d messages in NOSTR.GENERAL!", afterRelayCount)
	}
}

func TestExactAliceEvent8c0b7c5e(t *testing.T) {
	absWorkDir, _ := filepath.Abs("../../..")
	storage.SetBaseDataDir(absWorkDir)

	c, err := NewNostrClientWithNetwork("alice", "NOSTR.GENERAL", false, "nostr_bbs_network_v1")
	if err != nil {
		t.Fatalf("err: %v", err)
	}
	defer c.Close()

	wm := int64(0)
	if c.Storage != nil {
		wm = c.Storage.GetAreaRetentionWatermark("NOSTR.GENERAL")
	}
	t.Logf("Storage dbPath=%s prof=%s, Watermark for NOSTR.GENERAL: %d", c.Storage.DBPath, c.Storage.ProfileName, wm)

	ev := &models.Event{
		ID:        "8c0b7c5e3112e8a23b2ba013644257ae7dac8dd961217fdb08026e51a50c9483",
		Kind:      42,
		PubKey:    "afad9e4b",
		CreatedAt: 1792316497,
		Tags: [][]string{
			{"e", "87ab8c3e3112e8a23b2ba013644257ae7dac8dd961217fdb08026e51a50c9483", "", "root"},
			{"area", "NOSTR.GENERAL"},
			{"subject", "eee"},
		},
	}
	c.HandleIncomingEvent(ev)

	c.mu.RLock()
	msgs := c.AreaRawMessages["NOSTR.GENERAL"]
	c.mu.RUnlock()
	t.Logf("AreaRawMessages count: %d", len(msgs))
	for _, m := range msgs {
		if m != nil && m.ID == ev.ID {
			t.Fatalf("BUG CONFIRMED: Event %s was inserted despite watermark %d (event ts: %d)!", ev.ID, wm, ev.CreatedAt)
		}
	}
}
