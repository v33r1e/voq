package client

import (
	"encoding/hex"
	"strings"
	"testing"
	"time"

	"nostr_bbs/pkg/models"
	"nostr_bbs/pkg/secretgroups"
)

func TestSecretGroupInviteRecordedInPrivateChat(t *testing.T) {
	alice, cleanupAlice := createTestClient(t, "sg_inv_alice", models.BBS_NETWORK_TAG, "Alice")
	defer cleanupAlice()
	bob, cleanupBob := createTestClient(t, "sg_inv_bob", models.BBS_NETWORK_TAG, "Bob")
	defer cleanupBob()
	bob.AreaRawMessages = make(map[string][]*models.Message)
	bob.ChatThreads = make(map[string][]*models.Message)
	bob.Storage = nil

	alicePK := hex.EncodeToString(alice.PubKeyBytes)
	bobPK := hex.EncodeToString(bob.PubKeyBytes)

	inviteCh := make(chan *models.Event, 4)
	alice.SecretGroups = secretgroups.NewManager("sg_inv_alice", models.BBS_NETWORK_TAG, hex.EncodeToString(alice.PrivKeyBytes), alicePK, "Alice", func(ev *models.Event) error {
		if ev != nil && ev.Kind == models.KIND_GIFT_WRAP {
			inviteCh <- ev
		}
		return nil
	})
	bob.SecretGroups = secretgroups.NewManager("sg_inv_bob", models.BBS_NETWORK_TAG, hex.EncodeToString(bob.PrivKeyBytes), bobPK, "Bob", func(ev *models.Event) error {
		return nil
	})
	bob.SecretGroups.SetOnInviteJoined(bob.recordGroupInviteInPrivateChat)

	g, err := alice.SecretGroups.CreateGroup("Alpha Squad")
	if err != nil {
		t.Fatalf("CreateGroup failed: %v", err)
	}
	if err := alice.SecretGroups.InviteMember(g.ID, bobPK); err != nil {
		t.Fatalf("InviteMember failed: %v", err)
	}

	var inviteEv *models.Event
	select {
	case inviteEv = <-inviteCh:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for group invite GiftWrap event")
	}

	dmNotified := make(chan *models.Message, 2)
	bob.OnMessageReceived = func(area string, msg *models.Message) {
		if area == "NETMAIL" && msg != nil {
			dmNotified <- msg
		}
	}

	bob.HandleIncomingEvent(inviteEv)

	var dmMsg *models.Message
	select {
	case dmMsg = <-dmNotified:
	case <-time.After(2 * time.Second):
		t.Fatal("expected NETMAIL private chat notification upon receiving group invite")
	}

	if !strings.EqualFold(dmMsg.FromPK, alicePK) {
		t.Fatalf("expected DM FromPK=%s, got %s", alicePK, dmMsg.FromPK)
	}
	if !strings.Contains(dmMsg.Body, "voq://secret-group?id="+g.ID) {
		t.Fatalf("expected DM body to contain voq://secret-group?id=%s, got %q", g.ID, dmMsg.Body)
	}
	if !strings.Contains(dmMsg.Body, "Alpha Squad") {
		t.Fatalf("expected DM body to mention group title, got %q", dmMsg.Body)
	}

	// Verify it is stored in Bob's ChatThreads[alicePK]
	bob.mu.RLock()
	thread := bob.ChatThreads[strings.ToLower(alicePK)]
	bob.mu.RUnlock()
	if len(thread) != 1 || thread[0].ID != dmMsg.ID {
		t.Fatalf("expected 1 invite DM in ChatThreads[alicePK], got %d", len(thread))
	}
}

func TestSecretGroupV2InviteHandledWithoutLeakingRawJSONToDM(t *testing.T) {
	alice, cleanupAlice := createTestClient(t, "sg_inv2_alice", models.BBS_NETWORK_TAG, "Alice")
	defer cleanupAlice()
	bob, cleanupBob := createTestClient(t, "sg_inv2_bob", models.BBS_NETWORK_TAG, "Bob")
	defer cleanupBob()
	bob.AreaRawMessages = make(map[string][]*models.Message)
	bob.ChatThreads = make(map[string][]*models.Message)
	bob.Storage = nil

	alicePK := hex.EncodeToString(alice.PubKeyBytes)
	bobPK := hex.EncodeToString(bob.PubKeyBytes)

	inviteCh := make(chan *models.Event, 4)
	alice.SecretGroups = secretgroups.NewManager("sg_inv2_alice", models.BBS_NETWORK_TAG, hex.EncodeToString(alice.PrivKeyBytes), alicePK, "Alice", func(ev *models.Event) error {
		if ev != nil && ev.Kind == models.KIND_GIFT_WRAP {
			inviteCh <- ev
		}
		return nil
	})
	bob.SecretGroups = secretgroups.NewManager("sg_inv2_bob", models.BBS_NETWORK_TAG, hex.EncodeToString(bob.PrivKeyBytes), bobPK, "Bob", func(ev *models.Event) error {
		return nil
	})
	bob.SecretGroups.SetOnInviteJoined(bob.recordGroupInviteInPrivateChat)

	g, err := alice.SecretGroups.CreateGroupV2("Secretv2")
	if err != nil {
		t.Fatalf("CreateGroupV2 failed: %v", err)
	}
	if err := alice.SecretGroups.InviteMember(g.ID, bobPK); err != nil {
		t.Fatalf("InviteMember failed: %v", err)
	}

	var inviteEv *models.Event
	select {
	case inviteEv = <-inviteCh:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for v2 group invite GiftWrap event")
	}

	dmNotified := make(chan *models.Message, 2)
	bob.OnMessageReceived = func(area string, msg *models.Message) {
		if area == "NETMAIL" && msg != nil {
			dmNotified <- msg
		}
	}

	bob.HandleIncomingEvent(inviteEv)

	// 1. Bob must have joined the v2 group automatically
	joined := bob.SecretGroups.GetGroup(g.ID)
	if joined == nil {
		t.Fatal("expected Bob to automatically join v2 secret group on receiving invite GiftWrap")
	}
	if joined.EffectiveRulesVersion() != secretgroups.RulesVersionV2 {
		t.Fatalf("expected joined group RulesVersion=2, got %d", joined.EffectiveRulesVersion())
	}

	// 2. DM chat must NEVER contain raw nostr_secret_group_invite_v2 JSON or master_secret_hex
	var dmMsg *models.Message
	select {
	case dmMsg = <-dmNotified:
	case <-time.After(2 * time.Second):
		t.Fatal("expected NETMAIL private chat notification upon receiving v2 group invite")
	}
	if strings.Contains(dmMsg.Body, "nostr_secret_group_invite_v2") || strings.Contains(dmMsg.Body, "master_secret_hex") {
		t.Fatalf("raw v2 invite JSON leaked into DM chat: %q", dmMsg.Body)
	}
	if !strings.Contains(dmMsg.Body, "voq://secret-group?id="+g.ID) {
		t.Fatalf("expected DM body to contain voq://secret-group?id=%s, got %q", g.ID, dmMsg.Body)
	}
}
