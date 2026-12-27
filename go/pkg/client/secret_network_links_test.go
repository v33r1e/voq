package client

import (
	"encoding/hex"
	"strings"
	"testing"

	"nostr_bbs/pkg/models"
	"nostr_bbs/pkg/storage"
)

func TestSecretNetworkInviteGuards(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	memberKey := "1111111111111111111111111111111111111111111111111111111111111111"
	nonMemberKey := "2222222222222222222222222222222222222222222222222222222222222222"

	ps, err := storage.NewProfileStorageWithNetwork("invite_tester", memberKey)
	if err != nil {
		t.Fatalf("NewProfileStorageWithNetwork failed: %v", err)
	}
	if ps.DB != nil {
		t.Cleanup(func() { _ = ps.DB.Close() })
	}
	ps.AddSavedNetworkWithDetails("Inner Circle", memberKey)

	c := &NostrClient{
		NetworkKey: memberKey,
		Area:       "GENERAL",
		Storage:    ps,
	}

	// 1. Member can build invite URI
	uri, err := c.BuildSecretNetworkInvite("Inner Circle", memberKey)
	if err != nil {
		t.Fatalf("expected member BuildSecretNetworkInvite to succeed, got: %v", err)
	}
	if !strings.HasPrefix(uri, "voq://secret-net?") {
		t.Fatalf("unexpected URI: %s", uri)
	}

	// 2. Non-member cannot build invite URI
	if _, err := c.BuildSecretNetworkInvite("Other Net", nonMemberKey); err == nil {
		t.Fatalf("expected non-member BuildSecretNetworkInvite to fail")
	}

	// 3. Public conference send MUST block voq://secret-net and legacy ngold://secret-net even for a member
	ok, msg := c.PostMessage("EN.NOSTR.BBS", "Invite", "Join "+uri, false, "", "")
	if ok {
		t.Fatalf("expected PostMessage to public conference with voq://secret-net to be blocked")
	}
	if !strings.Contains(msg, "direct messages") {
		t.Fatalf("expected DM-only error message, got: %s", msg)
	}
	legacyURI := strings.Replace(uri, "voq://", "ngold://", 1)
	if okLegacy, _ := c.PostMessage("EN.NOSTR.BBS", "Invite", "Join "+legacyURI, false, "", ""); okLegacy {
		t.Fatalf("expected PostMessage to public conference with legacy ngold://secret-net to be blocked")
	}

	// 4. Non-member sending a DM containing someone else's ngold://secret-net MUST be blocked
	foreignURI, err := models.BuildSecretNetworkInviteURI("Foreign Net", nonMemberKey)
	if err != nil {
		t.Fatalf("BuildSecretNetworkInviteURI failed: %v", err)
	}
	ok, msg = c.PostMessage("npub1somebody", "Invite", "Join "+foreignURI, true, "", "")
	if ok {
		t.Fatalf("expected PostMessage DM with non-member secret link to be blocked")
	}
	if !strings.Contains(msg, "not a member") {
		t.Fatalf("expected membership error message, got: %s", msg)
	}

	// 5. Valid 1-on-1 DM send passes outgoing secret-link validation
	if err := c.validateOutgoingSecretNetworkLinks("Invite", "Join "+uri, true); err != nil {
		t.Fatalf("expected valid 1-on-1 DM send to pass validation, got: %v", err)
	}
}

func TestCrossNetworkDMInviteAndSubsequentMessages(t *testing.T) {
	pair := setupTestPair(t, true)
	defer pair.cleanup()

	secretKey := "ae4e4f4c3d05122faa7a59d76a03cef32118c201ce34b99d107864a2635f1a0c"
	pair.alice.NetworkKey = secretKey
	if pair.aliceStorage != nil {
		pair.aliceStorage.AddSavedNetworkWithDetails("Alpha2", secretKey)
	}
	// Bob remains on a different network (default)
	pair.bob.NetworkKey = models.DefaultNetworkKey()

	aliceToBob := make(chan *models.Event, 16)
	pair.alice.OnBroadcastEvent = func(ev *models.Event) {
		if ev.Kind == models.KIND_GIFT_WRAP {
			aliceToBob <- ev
		}
	}

	uri, err := pair.alice.BuildSecretNetworkInvite("Alpha2", secretKey)
	if err != nil {
		t.Fatalf("BuildSecretNetworkInvite failed: %v", err)
	}

	// 1. Alice (in Alpha2) sends secret network invite DM to Bob (in default network)
	if ok, msg := pair.alice.PostMessage("Bob", "Direct Message (E2E)", uri, true, "", ""); !ok {
		t.Fatalf("Alice PostMessage invite failed: %s", msg)
	}
	ev1 := <-aliceToBob
	pair.bob.HandleIncomingEvent(ev1)

	// 2. Alice sends a subsequent normal DM while still in Alpha2
	followUp := "Follow-up after secret invite"
	if ok, msg := pair.alice.PostMessage("Bob", "Direct Message (E2E)", followUp, true, "", ""); !ok {
		t.Fatalf("Alice PostMessage follow-up failed: %s", msg)
	}
	ev2 := <-aliceToBob
	pair.bob.HandleIncomingEvent(ev2)

	alicePK := hex.EncodeToString(pair.alice.PubKeyBytes)
	bobMsgs := pair.bob.GetChatMessages(alicePK)
	if len(bobMsgs) < 2 {
		t.Fatalf("expected Bob to receive both invite and follow-up DMs across networks, got %d messages", len(bobMsgs))
	}
	var gotInvite, gotFollowUp bool
	for _, m := range bobMsgs {
		if strings.Contains(m.Body, uri) {
			gotInvite = true
		}
		if strings.Contains(m.Body, followUp) {
			gotFollowUp = true
		}
	}
	if !gotInvite || !gotFollowUp {
		t.Fatalf("missing expected messages on Bob side: gotInvite=%v gotFollowUp=%v", gotInvite, gotFollowUp)
	}
}

func TestBlockedSenderDoesNotAdvanceRatchet(t *testing.T) {
	pair := setupTestPair(t, true)
	defer pair.cleanup()

	aliceToBob := make(chan *models.Event, 10)
	bobToAlice := make(chan *models.Event, 10)
	pair.alice.OnBroadcastEvent = func(ev *models.Event) {
		if ev.Kind == models.KIND_GIFT_WRAP {
			aliceToBob <- ev
		}
	}
	pair.bob.OnBroadcastEvent = func(ev *models.Event) {
		if ev.Kind == models.KIND_GIFT_WRAP {
			bobToAlice <- ev
		}
	}

	// Establish active ratchet session
	if ok, msg := pair.alice.PostMessage("Bob", "", "msg1", true, "", ""); !ok {
		t.Fatalf("alice msg1 failed: %s", msg)
	}
	pair.bob.HandleIncomingEvent(<-aliceToBob)

	if ok, msg := pair.bob.PostMessage("Alice", "", "reply1", true, "", ""); !ok {
		t.Fatalf("bob reply1 failed: %s", msg)
	}
	pair.alice.HandleIncomingEvent(<-bobToAlice)

	// Alice sends a ratcheted message so Bob's inbound PQ ratchet session is established
	if ok, msg := pair.alice.PostMessage("Bob", "", "msg2_ratcheted", true, "", ""); !ok {
		t.Fatalf("alice msg2 failed: %s", msg)
	}
	pair.bob.HandleIncomingEvent(<-aliceToBob)

	alicePK := hex.EncodeToString(pair.alice.PubKeyBytes)
	beforeCount := len(pair.bob.GetChatMessages(alicePK))

	// Bob blocks Alice
	pair.bob.mu.Lock()
	if pair.bobStorage.BlockedUsers == nil {
		pair.bobStorage.BlockedUsers = make(map[string]models.BlockedUser)
	}
	pair.bobStorage.BlockedUsers[strings.ToLower(alicePK)] = models.BlockedUser{
		PubKey: strings.ToLower(alicePK),
		Nick:   "Alice",
	}
	pair.bob.mu.Unlock()

	// Alice sends ratcheted message while blocked
	if ok, msg := pair.alice.PostMessage("Bob", "", "blocked ratcheted msg", true, "", ""); !ok {
		t.Fatalf("alice blocked msg failed: %s", msg)
	}
	pair.bob.HandleIncomingEvent(<-aliceToBob)

	if afterCount := len(pair.bob.GetChatMessages(alicePK)); afterCount != beforeCount {
		t.Fatalf("expected blocked DM to be dropped (before=%d, after=%d)", beforeCount, afterCount)
	}

	// Unblock Alice and send another message: ratchet must still decrypt cleanly!
	pair.bob.mu.Lock()
	delete(pair.bobStorage.BlockedUsers, strings.ToLower(alicePK))
	pair.bob.mu.Unlock()

	if ok, msg := pair.alice.PostMessage("Bob", "", "after unblock", true, "", ""); !ok {
		t.Fatalf("alice post-unblock msg failed: %s", msg)
	}
	pair.bob.HandleIncomingEvent(<-aliceToBob)

	var gotAfterUnblock bool
	for _, m := range pair.bob.GetChatMessages(alicePK) {
		if strings.Contains(m.Body, "after unblock") {
			gotAfterUnblock = true
		}
	}
	if !gotAfterUnblock {
		t.Fatalf("expected Bob to decrypt message after unblocking without ratchet desync")
	}
}
