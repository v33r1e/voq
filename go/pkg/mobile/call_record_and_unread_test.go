package mobile

import (
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"nostr_bbs/pkg/core"
	"nostr_bbs/pkg/crypto"
	"nostr_bbs/pkg/models"
	"nostr_bbs/pkg/onboarding"
)

func parseHistoryItems(t *testing.T, rawJSON string) []MobileChatItem {
	t.Helper()
	var items []MobileChatItem
	if err := json.Unmarshal([]byte(rawJSON), &items); err == nil {
		return items
	}
	var res core.ChatHistoryResponse
	if err := json.Unmarshal([]byte(rawJSON), &res); err == nil {
		return res.Messages
	}
	return nil
}

func TestChatDialogsUnreadSortingAndReadReset(t *testing.T) {
	tempDir, err := os.MkdirTemp("", "nostr_dialogs_unread_*")
	if err != nil {
		t.Fatalf("Failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tempDir)

	engine := GetEngine()
	listener := &mockListener{}

	if err := engine.Init(tempDir, tempDir, listener); err != nil {
		t.Fatalf("Engine init failed: %v", err)
	}

	uniqueNick := fmt.Sprintf("u_unr_%d", time.Now().UnixNano()%10000000)
	_, err = engine.CreateAccount(uniqueNick, "", "")
	if err != nil {
		t.Fatalf("CreateAccount failed: %v", err)
	}

	privA := make([]byte, 32)
	privA[0] = 0x01
	pubA, _ := crypto.PubKeyGen(privA)
	alicePK := hex.EncodeToString(pubA)

	privB := make([]byte, 32)
	privB[0] = 0x02
	pubB, _ := crypto.PubKeyGen(privB)
	bobPK := hex.EncodeToString(pubB)

	engine.mu.Lock()
	if engine.cachedUsers == nil {
		engine.cachedUsers = make(map[string]onboarding.DiscoveredUser)
	}
	engine.cachedUsers["alice"] = onboarding.DiscoveredUser{Nick: "Alice", PubKey: alicePK}
	engine.cachedUsers["bob"] = onboarding.DiscoveredUser{Nick: "Bob", PubKey: bobPK}
	c := engine.client
	engine.mu.Unlock()

	// Bob has a read message with a newer timestamp (TS = 2000)
	c.InsertMessageIntoThreads(&models.Message{
		ID:       "msg_bob_1",
		From:     "Bob",
		FromPK:   bobPK,
		To:       c.Nickname,
		Body:     "Hello from Bob",
		TS:       2000,
		IsE2E:    true,
		PeerPK:   bobPK,
		PeerNick: "Bob",
	})
	c.Storage.MarkAsRead("msg_bob_1")

	// Alice has 2 unread messages with older timestamp (TS = 1000)
	c.InsertMessageIntoThreads(&models.Message{
		ID:       "msg_alice_1",
		From:     "Alice",
		FromPK:   alicePK,
		To:       c.Nickname,
		Body:     "Unread message 1 from Alice",
		TS:       1000,
		IsE2E:    true,
		PeerPK:   alicePK,
		PeerNick: "Alice",
	})
	c.InsertMessageIntoThreads(&models.Message{
		ID:       "msg_alice_2",
		From:     "Alice",
		FromPK:   alicePK,
		To:       c.Nickname,
		Body:     "Unread message 2 from Alice",
		TS:       1001,
		IsE2E:    true,
		PeerPK:   alicePK,
		PeerNick: "Alice",
	})

	// 1. Get dialogs: Alice MUST be first because she has UnreadCount=2, even though Bob has TS=2000
	dialogsJSON := engine.GetChatDialogsJSON()
	var dialogs []MobileChatDialogItem
	if err := json.Unmarshal([]byte(dialogsJSON), &dialogs); err != nil {
		t.Fatalf("Failed to unmarshal dialogs: %v", err)
	}

	if len(dialogs) < 2 {
		t.Fatalf("Expected at least 2 dialogs, got %d", len(dialogs))
	}

	if !strings.EqualFold(dialogs[0].PeerPK, alicePK) {
		t.Fatalf("Expected Alice to be first in dialogs (unread first), got %s (%s)", dialogs[0].PeerNick, dialogs[0].PeerPK)
	}
	if dialogs[0].UnreadCount != 2 {
		t.Fatalf("Expected Alice unread_count=2, got %d", dialogs[0].UnreadCount)
	}

	// 2. Open Alice's chat history -> marks messages as read
	historyJSON := engine.GetChatHistoryJSON("e2e", alicePK)
	history := parseHistoryItems(t, historyJSON)
	if len(history) != 2 {
		t.Fatalf("Expected 2 messages in Alice's history, got %d", len(history))
	}

	// 3. Get dialogs again: Alice's unread count should be 0, and Bob (TS=2000) should now be first
	dialogsAfterJSON := engine.GetChatDialogsJSON()
	var dialogsAfter []MobileChatDialogItem
	if err := json.Unmarshal([]byte(dialogsAfterJSON), &dialogsAfter); err != nil {
		t.Fatalf("Failed to unmarshal dialogsAfter: %v", err)
	}

	if dialogsAfter[0].UnreadCount != 0 {
		t.Fatalf("Expected 0 unread for first dialog, got %d", dialogsAfter[0].UnreadCount)
	}
	// Bob should now be first because Bob has newer timestamp (2000 vs 1001)
	if !strings.EqualFold(dialogsAfter[0].PeerPK, bobPK) {
		t.Fatalf("Expected Bob to be first after Alice is read (sorted by TS), got %s", dialogsAfter[0].PeerNick)
	}
}

func TestSingleConsolidatedCallRecord(t *testing.T) {
	tempDir, err := os.MkdirTemp("", "nostr_call_single_*")
	if err != nil {
		t.Fatalf("Failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tempDir)

	engine := GetEngine()
	listener := &mockListener{}

	if err := engine.Init(tempDir, tempDir, listener); err != nil {
		t.Fatalf("Engine init failed: %v", err)
	}

	uniqueNick := fmt.Sprintf("u_call_%d", time.Now().UnixNano()%10000000)
	_, err = engine.CreateAccount(uniqueNick, "", "")
	if err != nil {
		t.Fatalf("CreateAccount failed: %v", err)
	}

	c := engine.client
	c.DisableHardwareAudio = true
	privPeer := make([]byte, 32)
	privPeer[0] = 0x03
	peerPub, _ := crypto.PubKeyGen(privPeer)
	peerPK := hex.EncodeToString(peerPub)
	c.Storage.SavePeer(peerPK, "Charlie", "contact")
	callID := "call_test_12345"
	startTS := time.Now().Unix()

	// Initial check: no messages
	history0JSON := engine.GetChatHistoryJSON("e2e", peerPK)
	hist0 := parseHistoryItems(t, history0JSON)
	if len(hist0) != 0 {
		t.Fatalf("Expected 0 call messages initially, got %d", len(hist0))
	}

	// Let's test the full sequence via simulated signaling events:
	// 1. Offer
	myPKHex := hex.EncodeToString(c.PubKeyBytes)
	peerPKBytes, _ := hex.DecodeString(peerPK)
	offerPayload := fmt.Sprintf(`{"action":"VOICE_CALL_OFFER","call_id":"%s","mode":"relay","caller_nick":"Charlie"}`, callID)
	var encContent string
	_ = c.WithPrivKey(func(priv []byte) error {
		var encErr error
		encContent, encErr = crypto.AEADEncrypt(priv, peerPKBytes, offerPayload, crypto.DefaultAEADDomain)
		return encErr
	})

	c.HandleIncomingEvent(crypto.MustSignEventForTest(&models.Event{
		CreatedAt: startTS,
		Kind:      4,
		Tags:      [][]string{{"p", myPKHex}, {"call_id", callID}, {"net", c.NetworkKey}},
		Content:   encContent,
	}, privPeer))

	// Check history: should have exactly 1 record with "Incoming call..."
	history1JSON := engine.GetChatHistoryJSON("e2e", peerPK)
	hist1 := parseHistoryItems(t, history1JSON)
	if len(hist1) != 1 {
		t.Fatalf("Expected exactly 1 call record after offer, got %d", len(hist1))
	}
	if (!strings.Contains(hist1[0].Body, "Incoming") && !strings.Contains(hist1[0].Body, "Incoming call")) ||
		(!strings.Contains(hist1[0].Body, "Nostr Relays") && !strings.Contains(hist1[0].Body, "Nostr Relays")) {
		t.Fatalf("Expected body to contain 'Incoming call'/'Incoming', got: %s", hist1[0].Body)
	}

	// 2. Accept / Answer
	c.AcceptIncomingCall()

	history2JSON := engine.GetChatHistoryJSON("e2e", peerPK)
	hist2 := parseHistoryItems(t, history2JSON)
	if len(hist2) != 1 {
		t.Fatalf("Expected still exactly 1 call record after answer (in-place update), got %d", len(hist2))
	}
	if !strings.Contains(hist2[0].Body, "In call") && !strings.Contains(hist2[0].Body, "In call") {
		t.Fatalf("Expected body to contain 'In call'/'In call', got: %s", hist2[0].Body)
	}

	// 3. Hangup
	c.HangupCall()

	history3JSON := engine.GetChatHistoryJSON("e2e", peerPK)
	hist3 := parseHistoryItems(t, history3JSON)
	if len(hist3) != 1 {
		t.Fatalf("Expected still strictly 1 call record after hangup, got %d", len(hist3))
	}
	if !strings.Contains(hist3[0].Body, "Duration") && !strings.Contains(hist3[0].Body, "Duration") {
		t.Fatalf("Expected body to contain 'Duration'/'Duration', got: %s", hist3[0].Body)
	}
	if hist3[0].ID != "call_"+callID && hist3[0].ID != callID {
		t.Fatalf("Expected ID to be call_%s, got %s", callID, hist3[0].ID)
	}
}
