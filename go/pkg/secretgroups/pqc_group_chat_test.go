package secretgroups

import (
	"encoding/hex"
	"os"
	"sync"
	"testing"
	"time"

	"nostr_bbs/pkg/crypto"
	"nostr_bbs/pkg/models"
)

// TestSecretGroups_PQC_FullChatAndVoice verifies end-to-end secret group chat messaging
// and group voice calls using ML-KEM-768 Post-Quantum cryptography.
func TestSecretGroups_PQC_FullChatAndVoice(t *testing.T) {
	tmpDir, err := os.MkdirTemp("", "sg_pqc_full_*")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(tmpDir)

	// 1. Generate keys for Alice (Admin), Bob, and Charlie
	alicePrivHex, alicePubHex := generateTestKeyPair()
	bobPrivHex, bobPubHex := generateTestKeyPair()
	charliePrivHex, charliePubHex := generateTestKeyPair()

	alicePrivBytes, _ := hex.DecodeString(alicePrivHex)
	bobPrivBytes, _ := hex.DecodeString(bobPrivHex)
	charliePrivBytes, _ := hex.DecodeString(charliePrivHex)

	_, alicePQEnc, err := crypto.DerivePQKeyPairFromSeed(alicePrivBytes)
	if err != nil {
		t.Fatalf("Alice PQ keygen failed: %v", err)
	}
	bobPQDecap, bobPQEnc, err := crypto.DerivePQKeyPairFromSeed(bobPrivBytes)
	if err != nil {
		t.Fatalf("Bob PQ keygen failed: %v", err)
	}
	charliePQDecap, charliePQEnc, err := crypto.DerivePQKeyPairFromSeed(charliePrivBytes)
	if err != nil {
		t.Fatalf("Charlie PQ keygen failed: %v", err)
	}

	var busMu sync.Mutex
	var eventBus []*models.Event
	publishFn := func(ev *models.Event) error {
		busMu.Lock()
		defer busMu.Unlock()
		eventBus = append(eventBus, ev)
		return nil
	}

	aliceMgr := NewManager(tmpDir, "alice", alicePrivHex, alicePubHex, "Alice", publishFn)
	bobMgr := NewManager(tmpDir, "bob", bobPrivHex, bobPubHex, "Bob", publishFn)
	charlieMgr := NewManager(tmpDir, "charlie", charliePrivHex, charliePubHex, "Charlie", publishFn)

	aliceMgr.SetPeerPQKeyGetter(func(pk string) []byte {
		if pk == bobPubHex {
			return bobPQEnc
		}
		if pk == charliePubHex {
			return charliePQEnc
		}
		return nil
	})
	bobMgr.SetPeerPQKeyGetter(func(pk string) []byte {
		if pk == alicePubHex {
			return alicePQEnc
		}
		return nil
	})
	charlieMgr.SetPeerPQKeyGetter(func(pk string) []byte {
		if pk == alicePubHex {
			return alicePQEnc
		}
		return nil
	})

	// 2. Alice creates group
	group, err := aliceMgr.CreateGroup("Quantum Council 33°")
	if err != nil {
		t.Fatalf("failed to create group: %v", err)
	}
	t.Logf("Created Secret Group: ID=%s, Title='%s'", group.ID, group.Title)

	// 3. Alice invites Bob using PQC Gift Wrap
	busMu.Lock()
	eventBus = nil
	busMu.Unlock()

	err = aliceMgr.InviteMember(group.ID, bobPubHex)
	if err != nil {
		t.Fatalf("failed to invite Bob: %v", err)
	}

	busMu.Lock()
	if len(eventBus) == 0 {
		busMu.Unlock()
		t.Fatalf("expected invite event on eventBus")
	}
	inviteEvBob := eventBus[len(eventBus)-1]
	busMu.Unlock()

	// Verify Bob's invite contains pq_ct tag
	hasPQCtTag := false
	for _, tag := range inviteEvBob.Tags {
		if len(tag) >= 2 && tag[0] == "pq_ct" && len(tag[1]) > 0 {
			hasPQCtTag = true
			break
		}
	}
	if !hasPQCtTag {
		t.Fatalf("expected invite event to have pq_ct tag for ML-KEM-768 hybrid encryption")
	}

	// Bob unwraps with UnwrapGiftPQ
	senderPK, rumorBob, isPQCBob, err := crypto.UnwrapGiftPQ(bobPrivBytes, bobPQDecap, inviteEvBob)
	if err != nil {
		t.Fatalf("Bob failed to unwrap PQC gift: %v", err)
	}
	if !isPQCBob {
		t.Fatalf("expected isPQCBob == true")
	}
	if senderPK != alicePubHex {
		t.Fatalf("sender mismatch: expected %s, got %s", alicePubHex, senderPK)
	}

	joinedBob := bobMgr.HandleIncomingGiftWrap(senderPK, rumorBob, isPQCBob)
	if !joinedBob {
		t.Fatalf("Bob failed to join group via PQC invite")
	}

	bobGroup := bobMgr.GetGroup(group.ID)
	if bobGroup == nil || !bobGroup.IsPQC {
		t.Fatalf("Bob group should have IsPQC=true")
	}
	t.Logf("Bob joined group successfully! IsPQC=%v, Members=%d", bobGroup.IsPQC, len(bobGroup.Members))

	// 4. Alice invites Charlie using PQC Gift Wrap
	busMu.Lock()
	eventBus = nil
	busMu.Unlock()

	err = aliceMgr.InviteMember(group.ID, charliePubHex)
	if err != nil {
		t.Fatalf("failed to invite Charlie: %v", err)
	}

	busMu.Lock()
	if len(eventBus) == 0 {
		busMu.Unlock()
		t.Fatalf("expected invite event on eventBus")
	}
	eventsCopy := append([]*models.Event(nil), eventBus...)
	busMu.Unlock()

	joinedCharlie := false
	for _, ev := range eventsCopy {
		if senderPK, rumorCharlie, isPQCCharlie, err := crypto.UnwrapGiftPQ(charliePrivBytes, charliePQDecap, ev); err == nil {
			if !isPQCCharlie {
				t.Fatalf("expected isPQCCharlie == true")
			}
			if charlieMgr.HandleIncomingGiftWrap(senderPK, rumorCharlie, isPQCCharlie) {
				joinedCharlie = true
			}
		}
		if senderPK, rumorBob, isPQCBob, err := crypto.UnwrapGiftPQ(bobPrivBytes, bobPQDecap, ev); err == nil {
			bobMgr.HandleIncomingGiftWrap(senderPK, rumorBob, isPQCBob)
		}
	}
	if !joinedCharlie {
		t.Fatalf("Charlie failed to join group via PQC invite")
	}

	charlieGroup := charlieMgr.GetGroup(group.ID)
	if charlieGroup == nil || !charlieGroup.IsPQC {
		t.Fatalf("Charlie group should have IsPQC=true")
	}
	t.Logf("Charlie joined group successfully! IsPQC=%v, Members=%d", charlieGroup.IsPQC, len(charlieGroup.Members))

	// 5. Test Group Chat Messaging with Ratchet / Epoch Symmetric Encryption
	busMu.Lock()
	eventBus = nil
	busMu.Unlock()

	chatMsg1 := "Attention: quantum-resistant secret council ML-KEM-768 activated."
	aliceMsg, err := aliceMgr.SendMessage(group.ID, chatMsg1)
	if err != nil {
		t.Fatalf("Alice failed to send message: %v", err)
	}
	if aliceMsg.Text != chatMsg1 {
		t.Fatalf("Alice message text mismatch")
	}

	busMu.Lock()
	if len(eventBus) == 0 {
		busMu.Unlock()
		t.Fatalf("expected group chat message event on eventBus")
	}
	msgEvent1 := eventBus[len(eventBus)-1]
	busMu.Unlock()

	// Bob receives and decrypts message
	bobMsgChan := make(chan *GroupMessage, 1)
	bobMgr.SetCallbacks(func(m *GroupMessage) {
		bobMsgChan <- m
	}, nil, nil)

	processedBob := bobMgr.HandleIncomingEvent(msgEvent1)
	if !processedBob {
		t.Fatalf("Bob failed to process Alice's message event")
	}

	select {
	case m := <-bobMsgChan:
		if m.Text != chatMsg1 {
			t.Fatalf("Bob received text mismatch: '%s'", m.Text)
		}
		if m.SenderNick != "Alice" {
			t.Fatalf("Bob received sender nick mismatch: '%s'", m.SenderNick)
		}
		t.Logf("Bob successfully decrypted Alice's message: '%s'", m.Text)
	case <-time.After(2 * time.Second):
		t.Fatalf("Bob did not receive message callback in time")
	}

	// Charlie receives and decrypts message
	charlieMsgChan := make(chan *GroupMessage, 1)
	charlieMgr.SetCallbacks(func(m *GroupMessage) {
		charlieMsgChan <- m
	}, nil, nil)

	processedCharlie := charlieMgr.HandleIncomingEvent(msgEvent1)
	if !processedCharlie {
		t.Fatalf("Charlie failed to process Alice's message event")
	}

	select {
	case m := <-charlieMsgChan:
		if m.Text != chatMsg1 {
			t.Fatalf("Charlie received text mismatch: '%s'", m.Text)
		}
		t.Logf("Charlie successfully decrypted Alice's message: '%s'", m.Text)
	case <-time.After(2 * time.Second):
		t.Fatalf("Charlie did not receive message callback in time")
	}

	// Bob replies in the group
	busMu.Lock()
	eventBus = nil
	busMu.Unlock()

	chatMsg2 := "Acknowledged! Post-quantum FIPS 203 protection confirmed."
	bobReply, err := bobMgr.SendMessage(group.ID, chatMsg2)
	if err != nil {
		t.Fatalf("Bob failed to send reply: %v", err)
	}
	if bobReply.Text != chatMsg2 {
		t.Fatalf("Bob reply text mismatch")
	}

	busMu.Lock()
	msgEvent2 := eventBus[len(eventBus)-1]
	busMu.Unlock()

	// Alice receives Bob's reply
	aliceMsgChan := make(chan *GroupMessage, 1)
	aliceMgr.SetCallbacks(func(m *GroupMessage) {
		aliceMsgChan <- m
	}, nil, nil)

	processedAlice := aliceMgr.HandleIncomingEvent(msgEvent2)
	if !processedAlice {
		t.Fatalf("Alice failed to process Bob's message event")
	}

	select {
	case m := <-aliceMsgChan:
		if m.Text != chatMsg2 {
			t.Fatalf("Alice received text mismatch: '%s'", m.Text)
		}
		if m.SenderNick != "Bob" {
			t.Fatalf("Alice received sender nick mismatch: '%s'", m.SenderNick)
		}
		t.Logf("Alice successfully decrypted Bob's reply: '%s'", m.Text)
	case <-time.After(2 * time.Second):
		t.Fatalf("Alice did not receive message callback in time")
	}

	// 6. Test Group Voice Call with PQC
	aliceVoiceSess, err := aliceMgr.JoinVoice(group.ID)
	if err != nil {
		t.Fatalf("Alice failed to join voice: %v", err)
	}
	defer aliceVoiceSess.Close()

	if !aliceVoiceSess.IsPQC {
		t.Fatalf("Alice voice session should have IsPQC=true")
	}
	aliceState := aliceVoiceSess.GetState()
	if !aliceState.IsPQC {
		t.Fatalf("Alice voice state should have IsPQC=true")
	}

	bobVoiceSess, err := bobMgr.JoinVoice(group.ID)
	if err != nil {
		t.Fatalf("Bob failed to join voice: %v", err)
	}
	defer bobVoiceSess.Close()

	if !bobVoiceSess.IsPQC {
		t.Fatalf("Bob voice session should have IsPQC=true")
	}
	bobState := bobVoiceSess.GetState()
	if !bobState.IsPQC {
		t.Fatalf("Bob voice state should have IsPQC=true")
	}

	t.Logf("Group Voice Sessions initialized with IsPQC=true on all members!")
	t.Logf("✅ All Secret Group Chat and Voice PQC assertions PASSED!")
}
