package client

import (
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"nostr_bbs/pkg/crypto"
	"nostr_bbs/pkg/storage"
)

// TestP2PImmediateAuthorizationFromStranger tests that an incoming encrypted P2P DM
// from a new peer (not in contacts, no prior threads) is immediately authorized and
// delivered to chat threads and NETMAIL, without being blocked or queued.
func TestP2PImmediateAuthorizationFromStranger(t *testing.T) {
	tempMallory := fmt.Sprintf("test_mallory_stranger_%d", time.Now().UnixNano())
	tempAlice := fmt.Sprintf("test_alice_stranger_%d", time.Now().UnixNano())

	storage.DeleteLocalProfile(tempMallory)
	storage.DeleteLocalProfile(tempAlice)
	defer storage.DeleteLocalProfile(tempMallory)
	defer storage.DeleteLocalProfile(tempAlice)
	defer os.Remove(fmt.Sprintf("nostr_%s.json", tempMallory))
	defer os.Remove(fmt.Sprintf("nostr_peers_%s.json", tempMallory))
	defer os.Remove(fmt.Sprintf("nostr_read_%s.json", tempMallory))
	defer os.Remove(fmt.Sprintf("nostr_%s.json", tempAlice))
	defer os.Remove(fmt.Sprintf("nostr_peers_%s.json", tempAlice))
	defer os.Remove(fmt.Sprintf("nostr_read_%s.json", tempAlice))

	// Mallory starts on BBS.GENERAL (public echo area)
	cMallory, err := NewNostrClient(tempMallory, "BBS.GENERAL", false)
	if err != nil {
		t.Fatalf("Init Mallory failed: %v", err)
	}
	defer cMallory.Close()

	cAlice, err := NewNostrClient(tempAlice, "NETMAIL", false)
	if err != nil {
		t.Fatalf("Init Alice failed: %v", err)
	}
	defer cAlice.Close()

	alicePK := cAlice.Storage.Config.PubHex
	malloryPK := cMallory.Storage.Config.PubHex
	malloryPKBytes, _ := hex.DecodeString(malloryPK)

	// Alice prepares a P2P chat message with the standard JSON envelope
	pMap := map[string]interface{}{
		"p2p_chat":  true,
		"text":      "yy",
		"from_nick": "alice",
		"from_pk":   alicePK,
		"ts":        time.Now().Unix(),
	}
	pBytes, _ := json.Marshal(pMap)
	encBody, err := crypto.AEADEncrypt(cAlice.PrivKeyBytes, malloryPKBytes, string(pBytes), crypto.DefaultAEADDomain)
	if err != nil {
		t.Fatalf("AEADEncrypt failed: %v", err)
	}

	ev := cAlice.CreateEvent(4, encBody, [][]string{
		{"p", malloryPK},
		{"nick", "alice"},
		{"chat_thread", malloryPK},
	})

	// Mallory receives Alice's event
	cMallory.HandleIncomingEvent(ev)

	// Verify Mallory's pendingUnauthorizedDMs is empty (message was NOT queued as unauthorized)
	cMallory.mu.RLock()
	pendingCount := len(cMallory.pendingUnauthorizedDMs)
	cMallory.mu.RUnlock()
	if pendingCount > 0 {
		t.Fatalf("Message from Alice was queued into pendingUnauthorizedDMs (%d items) instead of being delivered immediately!", pendingCount)
	}

	// Verify Mallory has the message in ChatMessages for Alice
	malloryMsgs := cMallory.GetChatMessages(alicePK)
	if len(malloryMsgs) == 0 {
		t.Fatalf("Mallory's GetChatMessages(%s) returned 0 messages! Immediate delivery failed.", alicePK)
	}

	// Verify the body is unwrapped text "yy", NOT the raw JSON envelope
	msg := malloryMsgs[0]
	if strings.Contains(msg.Body, "p2p_chat") {
		t.Fatalf("Raw JSON leaked into message body: %s", msg.Body)
	}
	if msg.Body != "yy" {
		t.Fatalf("Expected message body 'yy', got: %s", msg.Body)
	}

	// Verify PeerPK on Mallory's side is Alice, NOT Mallory itself
	if strings.EqualFold(msg.PeerPK, malloryPK) {
		t.Fatalf("FATAL: Message PeerPK was set to Mallory's own pubkey (%s)!", malloryPK)
	}
	if !strings.EqualFold(msg.PeerPK, alicePK) {
		t.Fatalf("Expected PeerPK to be Alice (%s), got: %s", alicePK, msg.PeerPK)
	}
}

// TestP2PRoundTripBetweenAliceAndMallory tests a full two-way chat exchange
// where neither user has raw JSON and both see consistent chat history.
func TestP2PRoundTripBetweenAliceAndMallory(t *testing.T) {
	tempMallory := fmt.Sprintf("test_mallory_rt_%d", time.Now().UnixNano())
	tempAlice := fmt.Sprintf("test_alice_rt_%d", time.Now().UnixNano())

	storage.DeleteLocalProfile(tempMallory)
	storage.DeleteLocalProfile(tempAlice)
	defer storage.DeleteLocalProfile(tempMallory)
	defer storage.DeleteLocalProfile(tempAlice)
	defer os.Remove(fmt.Sprintf("nostr_%s.json", tempMallory))
	defer os.Remove(fmt.Sprintf("nostr_peers_%s.json", tempMallory))
	defer os.Remove(fmt.Sprintf("nostr_read_%s.json", tempMallory))
	defer os.Remove(fmt.Sprintf("nostr_%s.json", tempAlice))
	defer os.Remove(fmt.Sprintf("nostr_peers_%s.json", tempAlice))
	defer os.Remove(fmt.Sprintf("nostr_read_%s.json", tempAlice))

	cMallory, err := NewNostrClient(tempMallory, "EN.NOSTR.BBS", false)
	if err != nil {
		t.Fatalf("Init Mallory failed: %v", err)
	}
	defer cMallory.Close()

	cAlice, err := NewNostrClient(tempAlice, "EN.NOSTR.BBS", false)
	if err != nil {
		t.Fatalf("Init Alice failed: %v", err)
	}
	defer cAlice.Close()

	alicePK := cAlice.Storage.Config.PubHex
	malloryPK := cMallory.Storage.Config.PubHex

	// 1. Alice sends message "yy" to Mallory
	ok, sendMsg := cAlice.PostMessage(malloryPK, "", "yy", true, "", "")
	if !ok {
		t.Fatalf("Alice failed to send message: %s", sendMsg)
	}

	// Verify Alice's sent message in chat thread does NOT contain raw JSON
	aliceSentMsgs := cAlice.GetChatMessages(malloryPK)
	if len(aliceSentMsgs) == 0 {
		t.Fatalf("Alice should have 1 sent message in chat with Mallory")
	}
	if strings.Contains(aliceSentMsgs[0].Body, "p2p_chat") {
		t.Fatalf("Alice's outgoing message body contains raw JSON envelope: %s", aliceSentMsgs[0].Body)
	}
	if aliceSentMsgs[0].Body != "yy" {
		t.Fatalf("Alice's outgoing message body expected 'yy', got: %s", aliceSentMsgs[0].Body)
	}

	// 2. Deliver Alice's event to Mallory
	malloryPKBytes, _ := hex.DecodeString(malloryPK)
	pMap := map[string]interface{}{
		"p2p_chat":  true,
		"text":      "yy",
		"from_nick": "alice",
		"from_pk":   alicePK,
		"ts":        time.Now().Unix(),
	}
	pBytes, _ := json.Marshal(pMap)
	encBody, _ := crypto.AEADEncrypt(cAlice.PrivKeyBytes, malloryPKBytes, string(pBytes), crypto.DefaultAEADDomain)
	evFromAlice := cAlice.CreateEvent(4, encBody, [][]string{
		{"p", malloryPK},
		{"nick", "alice"},
		{"chat_thread", malloryPK},
	})
	cMallory.HandleIncomingEvent(evFromAlice)

	// Mallory now sees Alice's message
	malloryMsgs1 := cMallory.GetChatMessages(alicePK)
	if len(malloryMsgs1) != 1 {
		t.Fatalf("Mallory should have 1 message from Alice, got: %d", len(malloryMsgs1))
	}
	if malloryMsgs1[0].Body != "yy" {
		t.Fatalf("Mallory message body mismatch: %s", malloryMsgs1[0].Body)
	}

	// 3. Mallory replies to Alice: "hello alice from mallory"
	ok2, sendMsg2 := cMallory.PostMessage(alicePK, "", "hello alice from mallory", true, "", "")
	if !ok2 {
		t.Fatalf("Mallory failed to reply: %s", sendMsg2)
	}

	// Mallory now has 2 messages
	malloryMsgs2 := cMallory.GetChatMessages(alicePK)
	if len(malloryMsgs2) != 2 {
		t.Fatalf("Mallory should have 2 messages in chat, got: %d", len(malloryMsgs2))
	}

	// 4. Deliver Mallory's reply event to Alice
	alicePKBytes, _ := hex.DecodeString(alicePK)
	pMap2 := map[string]interface{}{
		"p2p_chat":  true,
		"text":      "hello alice from mallory",
		"from_nick": "mallory8",
		"from_pk":   malloryPK,
		"ts":        time.Now().Unix(),
	}
	pBytes2, _ := json.Marshal(pMap2)
	encBody2, _ := crypto.AEADEncrypt(cMallory.PrivKeyBytes, alicePKBytes, string(pBytes2), crypto.DefaultAEADDomain)
	evFromMallory := cMallory.CreateEvent(4, encBody2, [][]string{
		{"p", alicePK},
		{"nick", "mallory8"},
		{"chat_thread", alicePK},
	})
	cAlice.HandleIncomingEvent(evFromMallory)

	// Alice now has 2 messages
	aliceMsgs2 := cAlice.GetChatMessages(malloryPK)
	if len(aliceMsgs2) != 2 {
		t.Fatalf("Alice should have 2 messages in chat, got: %d", len(aliceMsgs2))
	}

	// Verify all messages on both sides have NO raw JSON
	for i, m := range malloryMsgs2 {
		if strings.Contains(m.Body, "p2p_chat") {
			t.Fatalf("Mallory message %d contains raw JSON: %s", i, m.Body)
		}
	}
	for i, m := range aliceMsgs2 {
		if strings.Contains(m.Body, "p2p_chat") {
			t.Fatalf("Alice message %d contains raw JSON: %s", i, m.Body)
		}
	}
}
