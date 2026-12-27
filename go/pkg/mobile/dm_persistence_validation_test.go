package mobile

import (
	"encoding/hex"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"nostr_bbs/pkg/crypto"
	"nostr_bbs/pkg/models"
)

// TestDirectChatBothDirectionsPersistAndNeverVanish verifies that:
// 1. Peer incoming messages ("peer messages") are accepted and saved with peer_pk = peerPubkey.
// 2. User outgoing messages to peer are saved with peer_pk = peerPubkey (not user's own pubkey).
// 3. Both messages are returned in GetChatMessages / GetChatHistoryJSON.
// 4. Chat dialogs list both active dialogs with unread count and latest message snippet.
// 5. After engine restart, all messages remain intact in SQLite and are restored.
func TestDirectChatBothDirectionsPersistAndNeverVanish(t *testing.T) {
	tempDir, err := os.MkdirTemp("", "nostr_dm_persist_test_*")
	if err != nil {
		t.Fatalf("Failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tempDir)

	engine := GetEngine()
	listener := &mockListener{}

	if err := engine.Init(tempDir, tempDir, listener); err != nil {
		t.Fatalf("Engine init failed: %v", err)
	}

	// 1. Create user account
	myNick := fmt.Sprintf("me_%d", time.Now().UnixNano()%1000000)
	_, err = engine.CreateAccount(myNick, "", "")
	if err != nil {
		t.Fatalf("CreateAccount failed: %v", err)
	}
	myPK := strings.ToLower(engine.GetMyPubKey())

	// 2. Generate peer keys
	peerPriv := make([]byte, 32)
	peerPriv[0] = 0x42
	peerPriv[31] = 0x01
	peerPub, _ := crypto.PubKeyGen(peerPriv)
	peerPK := strings.ToLower(hex.EncodeToString(peerPub))
	peerNick := "AliceContact"

	// Add peer as contact
	if err := engine.AddContact(peerNick, peerPK); err != nil {
		t.Fatalf("AddContact failed: %v", err)
	}

	// 3. Simulate incoming message from peer
	myPKBytes, _ := hex.DecodeString(myPK)
	encContent, err := crypto.AEADEncrypt(peerPriv, myPKBytes, "Hi! This is an incoming message from peer Alice.", crypto.DefaultAEADDomain)
	if err != nil {
		t.Fatalf("AEADEncrypt failed: %v", err)
	}

	incomingEv := crypto.MustSignEventForTest(&models.Event{
		CreatedAt: time.Now().Unix() - 100,
		Kind:      4,
		Tags: [][]string{
			{"p", myPK},
			{"nick", peerNick},
		},
		Content: encContent,
	}, peerPriv)
	engine.client.HandleIncomingEvent(incomingEv)

	// 4. Send outgoing message from user to peer
	outgoingBody := "Hi Alice! This is my DM reply to you."
	err = engine.SendChatMessage("e2e", peerPK, outgoingBody, "")
	if err != nil {
		t.Fatalf("SendChatMessage failed: %v", err)
	}

	// 5. Verify GetChatHistoryJSON contains BOTH messages
	historyJSON := engine.GetChatHistoryJSON("e2e", peerPK)
	if !strings.Contains(historyJSON, "Hi! This is an incoming message from peer Alice.") {
		t.Fatalf("GetChatHistoryJSON missing peer's incoming message: %s", historyJSON)
	}
	if !strings.Contains(historyJSON, outgoingBody) {
		t.Fatalf("GetChatHistoryJSON missing user's outgoing message: %s", historyJSON)
	}

	// 6. Verify GetChatDialogsJSON shows the dialog with peer
	dialogsJSON := engine.GetChatDialogsJSON()
	if !strings.Contains(strings.ToLower(dialogsJSON), peerPK) && !strings.Contains(dialogsJSON, peerNick) {
		t.Fatalf("GetChatDialogsJSON does not list peer dialog: %s", dialogsJSON)
	}

	// 7. Restart engine with same storage dir and re-verify everything persists
	engine.Close()
	engine.client = nil

	engine2 := GetEngine()
	listener2 := &mockListener{}
	if err := engine2.Init(tempDir, tempDir, listener2); err != nil {
		t.Fatalf("Engine2 init failed: %v", err)
	}
	err = engine2.SelectAccount(myNick, "", "")
	if err != nil {
		t.Fatalf("SelectAccount failed after restart: %v", err)
	}

	// Verify chat history restored from SQLite after restart
	historyAfterRestart := engine2.GetChatHistoryJSON("e2e", peerPK)
	if !strings.Contains(historyAfterRestart, "Hi! This is an incoming message from peer Alice.") {
		t.Fatalf("Peer incoming message vanished after restart! History: %s", historyAfterRestart)
	}
	if !strings.Contains(historyAfterRestart, outgoingBody) {
		t.Fatalf("Outgoing user message vanished after restart! History: %s", historyAfterRestart)
	}

	// Verify dialogs restored
	dialogsAfterRestart := engine2.GetChatDialogsJSON()
	if !strings.Contains(strings.ToLower(dialogsAfterRestart), peerPK) && !strings.Contains(dialogsAfterRestart, peerNick) {
		t.Fatalf("Chat dialog vanished after restart! Dialogs: %s", dialogsAfterRestart)
	}
}

// TestChatDeduplicationAndNickVsPubkeyHistory tests:
// 1. Querying by nickname returns the same chat history as querying by pubkey.
// 2. Local outgoing message + relay echoed Kind 4 within 15 seconds does NOT produce duplicate messages.
// 3. Repeated polling does NOT accumulate duplicates.
func TestChatDeduplicationAndNickVsPubkeyHistory(t *testing.T) {
	tempDir, err := os.MkdirTemp("", "nostr_dm_dedup_test_*")
	if err != nil {
		t.Fatalf("Failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tempDir)

	engine := GetEngine()
	listener := &mockListener{}

	if err := engine.Init(tempDir, tempDir, listener); err != nil {
		t.Fatalf("Engine init failed: %v", err)
	}

	myNick := fmt.Sprintf("dedup_user_%d", time.Now().UnixNano()%1000000)
	_, err = engine.CreateAccount(myNick, "", "")
	if err != nil {
		t.Fatalf("CreateAccount failed: %v", err)
	}
	myPK := strings.ToLower(engine.GetMyPubKey())

	peerPriv := make([]byte, 32)
	peerPriv[0] = 0x55
	peerPriv[31] = 0x99
	peerPub, _ := crypto.PubKeyGen(peerPriv)
	peerPK := strings.ToLower(hex.EncodeToString(peerPub))
	peerNick := "BobDedup"

	if err := engine.AddContact(peerNick, peerPK); err != nil {
		t.Fatalf("AddContact failed: %v", err)
	}

	// 1. Send outgoing message
	outMsg := "Message deduplication test!"
	err = engine.SendChatMessage("e2e", peerPK, outMsg, "")
	if err != nil {
		t.Fatalf("SendChatMessage failed: %v", err)
	}

	// 2. Simulate relay echoing back Kind 4 event for our own sent message (with slight timestamp difference 2 sec)
	peerPKBytes, _ := hex.DecodeString(peerPK)
	encEcho, _ := crypto.AEADEncrypt(engine.client.PrivKeyBytes, peerPKBytes, outMsg, crypto.DefaultAEADDomain)
	echoEv := &models.Event{
		ID:        "relay_echo_event_12345",
		PubKey:    myPK,
		CreatedAt: time.Now().Unix() + 2,
		Kind:      4,
		Tags: [][]string{
			{"p", peerPK},
		},
		Content: encEcho,
	}
	engine.client.HandleIncomingEvent(echoEv)

	// 3. Repeated polling (simulate poller running 10 times)
	for i := 0; i < 10; i++ {
		_ = engine.GetChatHistoryJSON("e2e", peerPK)
		_ = engine.GetChatHistoryJSON("e2e", peerNick)
	}

	// 4. Verify history by pubkey
	historyByPK := engine.GetChatHistoryJSON("e2e", peerPK)
	countPK := strings.Count(historyByPK, outMsg)
	if countPK != 1 {
		t.Fatalf("Expected exactly 1 occurrence of outgoing message when queried by pubkey, got %d. JSON: %s", countPK, historyByPK)
	}

	// 5. Verify history by nickname
	historyByNick := engine.GetChatHistoryJSON("e2e", peerNick)
	countNick := strings.Count(historyByNick, outMsg)
	if countNick != 1 {
		t.Fatalf("Expected exactly 1 occurrence of outgoing message when queried by nick, got %d. JSON: %s", countNick, historyByNick)
	}
}

// TestSequentialSentMessagesNeverDuplicate verifies that sending multiple sequential messages
// (message 1, message 2, message 3) with polling and echoes maintains exact message count (3 messages, 0 duplicates).
func TestSequentialSentMessagesNeverDuplicate(t *testing.T) {
	tempDir, err := os.MkdirTemp("", "nostr_dm_seq_test_*")
	if err != nil {
		t.Fatalf("Failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tempDir)

	engine := GetEngine()
	listener := &mockListener{}

	if err := engine.Init(tempDir, tempDir, listener); err != nil {
		t.Fatalf("Engine init failed: %v", err)
	}

	myNick := fmt.Sprintf("seq_user_%d", time.Now().UnixNano()%1000000)
	_, err = engine.CreateAccount(myNick, "", "")
	if err != nil {
		t.Fatalf("CreateAccount failed: %v", err)
	}
	myPK := strings.ToLower(engine.GetMyPubKey())

	peerPriv := make([]byte, 32)
	peerPriv[0] = 0x66
	peerPriv[31] = 0x88
	peerPub, _ := crypto.PubKeyGen(peerPriv)
	peerPK := strings.ToLower(hex.EncodeToString(peerPub))
	peerNick := "BobSeq"

	if err := engine.AddContact(peerNick, peerPK); err != nil {
		t.Fatalf("AddContact failed: %v", err)
	}

	messages := []string{
		"Message #1",
		"Message #2",
		"Message #3",
	}

	peerPKBytes, _ := hex.DecodeString(peerPK)

	for i, msgText := range messages {
		time.Sleep(20 * time.Millisecond)
		// Send message
		if err := engine.SendChatMessage("e2e", peerPK, msgText, ""); err != nil {
			t.Fatalf("SendChatMessage failed for msg %d: %v", i+1, err)
		}

		// Relay echo arrived
		encEcho, _ := crypto.AEADEncrypt(engine.client.PrivKeyBytes, peerPKBytes, msgText, crypto.DefaultAEADDomain)
		echoEv := &models.Event{
			ID:        fmt.Sprintf("relay_echo_%d_%d", i+1, time.Now().UnixNano()),
			PubKey:    myPK,
			CreatedAt: time.Now().Unix(),
			Kind:      4,
			Tags: [][]string{
				{"p", peerPK},
			},
			Content: encEcho,
		}
		engine.client.HandleIncomingEvent(echoEv)

		// Poll history
		hist := engine.core.GetChatHistoryResponse("e2e", peerPK)
		if !hist.OK {
			t.Fatalf("GetChatHistoryResponse failed: %s", hist.Error)
		}
		if len(hist.Messages) != i+1 {
			t.Fatalf("Step %d: Expected exactly %d messages in history, got %d", i+1, i+1, len(hist.Messages))
		}
	}

	finalHist := engine.core.GetChatHistoryResponse("e2e", peerPK)
	if len(finalHist.Messages) != 3 {
		t.Fatalf("Final history expected 3 messages, got %d", len(finalHist.Messages))
	}
	for i, m := range finalHist.Messages {
		if m.Body != messages[i] {
			t.Errorf("Message %d body expected '%s', got '%s'", i+1, messages[i], m.Body)
		}
	}
}

// TestChatTwoIdenticalMessagesDisplayedBoth verifies that sending two identical messages
// consecutively (e.g. "Hello", "Hello" or "?", "?") results in BOTH messages displaying in the chat.
func TestChatTwoIdenticalMessagesDisplayedBoth(t *testing.T) {
	tempDir, err := os.MkdirTemp("", "nostr_dm_identical_test_*")
	if err != nil {
		t.Fatalf("Failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tempDir)

	engine := GetEngine()
	listener := &mockListener{}

	if err := engine.Init(tempDir, tempDir, listener); err != nil {
		t.Fatalf("Engine init failed: %v", err)
	}

	myNick := fmt.Sprintf("repeat_sender_%d", time.Now().UnixNano()%1000000)
	_, err = engine.CreateAccount(myNick, "", "")
	if err != nil {
		t.Fatalf("CreateAccount failed: %v", err)
	}
	myPK := strings.ToLower(engine.GetMyPubKey())

	peerPriv := make([]byte, 32)
	peerPriv[0] = 0x55
	peerPriv[31] = 0x99
	peerPub, _ := crypto.PubKeyGen(peerPriv)
	peerPK := strings.ToLower(hex.EncodeToString(peerPub))
	peerNick := "BobPeer"

	_ = engine.AddContact(peerNick, peerPK)
	peerPKBytes, _ := hex.DecodeString(peerPK)

	// Send message 1: "Hello"
	if err := engine.SendChatMessage("e2e", peerPK, "Hello", ""); err != nil {
		t.Fatalf("Send message 1 failed: %v", err)
	}
	msgs1 := engine.client.ChatThreads[peerPK]
	sentID1 := msgs1[len(msgs1)-1].ID

	// Relay echo for message 1
	encEcho1, _ := crypto.AEADEncrypt(engine.client.PrivKeyBytes, peerPKBytes, "Hello", crypto.DefaultAEADDomain)
	echoEv1 := &models.Event{
		ID:        sentID1,
		PubKey:    myPK,
		CreatedAt: time.Now().Unix(),
		Kind:      4,
		Tags: [][]string{
			{"p", peerPK},
		},
		Content: encEcho1,
	}
	engine.client.HandleIncomingEvent(echoEv1)

	// Send message 2: "Hello" (IDENTICAL text, sent right after message 1)
	if err := engine.SendChatMessage("e2e", peerPK, "Hello", ""); err != nil {
		t.Fatalf("Send message 2 failed: %v", err)
	}
	msgs2 := engine.client.ChatThreads[peerPK]
	sentID2 := msgs2[len(msgs2)-1].ID

	// Relay echo for message 2
	encEcho2, _ := crypto.AEADEncrypt(engine.client.PrivKeyBytes, peerPKBytes, "Hello", crypto.DefaultAEADDomain)
	echoEv2 := &models.Event{
		ID:        sentID2,
		PubKey:    myPK,
		CreatedAt: time.Now().Unix(),
		Kind:      4,
		Tags: [][]string{
			{"p", peerPK},
		},
		Content: encEcho2,
	}
	engine.client.HandleIncomingEvent(echoEv2)

	// Verify both messages are in history
	hist := engine.core.GetChatHistoryResponse("e2e", peerPK)
	if !hist.OK {
		t.Fatalf("GetChatHistoryResponse failed: %s", hist.Error)
	}
	if len(hist.Messages) != 2 {
		t.Fatalf("Expected exactly 2 messages in chat history for consecutive identical texts, got %d", len(hist.Messages))
	}
	for i, m := range hist.Messages {
		if m.Body != "Hello" {
			t.Errorf("Message %d expected body 'Hello', got '%s'", i+1, m.Body)
		}
	}

	// Now send "?" and "?" consecutively
	if err := engine.SendChatMessage("e2e", peerPK, "?", ""); err != nil {
		t.Fatalf("Send message 3 failed: %v", err)
	}
	msgs3 := engine.client.ChatThreads[peerPK]
	sentID3 := msgs3[len(msgs3)-1].ID

	encEcho3, _ := crypto.AEADEncrypt(engine.client.PrivKeyBytes, peerPKBytes, "?", crypto.DefaultAEADDomain)
	echoEv3 := &models.Event{
		ID:        sentID3,
		PubKey:    myPK,
		CreatedAt: time.Now().Unix(),
		Kind:      4,
		Tags: [][]string{
			{"p", peerPK},
		},
		Content: encEcho3,
	}
	engine.client.HandleIncomingEvent(echoEv3)

	if err := engine.SendChatMessage("e2e", peerPK, "?", ""); err != nil {
		t.Fatalf("Send message 4 failed: %v", err)
	}
	msgs4 := engine.client.ChatThreads[peerPK]
	sentID4 := msgs4[len(msgs4)-1].ID

	encEcho4, _ := crypto.AEADEncrypt(engine.client.PrivKeyBytes, peerPKBytes, "?", crypto.DefaultAEADDomain)
	echoEv4 := &models.Event{
		ID:        sentID4,
		PubKey:    myPK,
		CreatedAt: time.Now().Unix(),
		Kind:      4,
		Tags: [][]string{
			{"p", peerPK},
		},
		Content: encEcho4,
	}
	engine.client.HandleIncomingEvent(echoEv4)

	hist2 := engine.core.GetChatHistoryResponse("e2e", peerPK)
	if len(hist2.Messages) != 4 {
		t.Fatalf("Expected 4 total messages, got %d", len(hist2.Messages))
	}
	if hist2.Messages[2].Body != "?" || hist2.Messages[3].Body != "?" {
		t.Errorf("Expected last two messages to be '?' and '?', got '%s' and '%s'", hist2.Messages[2].Body, hist2.Messages[3].Body)
	}
}

// TestChatHistoryPersistenceAfterCloseAndReopen verifies that messages survive app shutdown and restart.
func TestChatHistoryPersistenceAfterCloseAndReopen(t *testing.T) {
	tempDir, err := os.MkdirTemp("", "nostr_dm_reopen_test_*")
	if err != nil {
		t.Fatalf("Failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tempDir)

	engine := GetEngine()
	listener := &mockListener{}

	if err := engine.Init(tempDir, tempDir, listener); err != nil {
		t.Fatalf("Engine init failed: %v", err)
	}

	myNick := fmt.Sprintf("persist_user_%d", time.Now().UnixNano()%1000000)
	_, err = engine.CreateAccount(myNick, "", "")
	if err != nil {
		t.Fatalf("CreateAccount failed: %v", err)
	}

	peerPriv := make([]byte, 32)
	peerPriv[0] = 0x77
	peerPriv[31] = 0x88
	peerPub, _ := crypto.PubKeyGen(peerPriv)
	peerPK := strings.ToLower(hex.EncodeToString(peerPub))
	_ = engine.AddContact("Charlie", peerPK)

	msgText1 := "First saved message"
	msgText2 := "Second saved message"

	if err := engine.SendChatMessage("e2e", peerPK, msgText1, ""); err != nil {
		t.Fatalf("Send msg 1 failed: %v", err)
	}
	if err := engine.SendChatMessage("e2e", peerPK, msgText2, ""); err != nil {
		t.Fatalf("Send msg 2 failed: %v", err)
	}

	// Verify before closing
	histBefore := engine.core.GetChatHistoryResponse("e2e", peerPK)
	if len(histBefore.Messages) < 2 {
		t.Fatalf("Expected at least 2 messages before closing, got %d", len(histBefore.Messages))
	}

	// Close engine (simulates app exit / kill)
	engine.Close()
	engine.client = nil

	// Reopen engine with same data directory
	engineRestarted := GetEngine()
	listenerRestarted := &mockListener{}
	if err := engineRestarted.Init(tempDir, tempDir, listenerRestarted); err != nil {
		t.Fatalf("Restarted engine init failed: %v", err)
	}

	if err := engineRestarted.SelectAccount(myNick, "", ""); err != nil {
		t.Fatalf("SelectAccount after restart failed: %v", err)
	}

	// Check chat history from SQLite
	histAfter := engineRestarted.core.GetChatHistoryResponse("e2e", peerPK)
	if !histAfter.OK {
		t.Fatalf("GetChatHistoryResponse after restart failed: %s", histAfter.Error)
	}
	if len(histAfter.Messages) < 2 {
		t.Fatalf("History lost after restart! Expected >= 2 messages, got %d", len(histAfter.Messages))
	}
	found1, found2 := false, false
	for _, m := range histAfter.Messages {
		if strings.Contains(m.Body, msgText1) {
			found1 = true
		}
		if strings.Contains(m.Body, msgText2) {
			found2 = true
		}
	}
	if !found1 || !found2 {
		t.Fatalf("Messages did not persist across restart: found1=%v, found2=%v", found1, found2)
	}
}

// TestImageSendingNoDuplicates verifies that sending an image does not create duplicate entries.
func TestImageSendingNoDuplicates(t *testing.T) {
	tempDir, err := os.MkdirTemp("", "nostr_dm_img_test_*")
	if err != nil {
		t.Fatalf("Failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tempDir)

	engine := GetEngine()
	listener := &mockListener{}

	if err := engine.Init(tempDir, tempDir, listener); err != nil {
		t.Fatalf("Engine init failed: %v", err)
	}

	myNick := fmt.Sprintf("img_sender_%d", time.Now().UnixNano()%1000000)
	_, err = engine.CreateAccount(myNick, "", "")
	if err != nil {
		t.Fatalf("CreateAccount failed: %v", err)
	}

	peerPK := "fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210"
	_ = engine.AddContact("Dana", peerPK)

	// Create dummy test image file
	imgFile := fmt.Sprintf("%s/test_pic.jpg", tempDir)
	_ = os.WriteFile(imgFile, []byte("fake_jpeg_binary_content_12345678"), 0644)

	if err := engine.SendChatMessage("e2e", peerPK, "", imgFile); err != nil {
		t.Fatalf("Send image failed: %v", err)
	}

	hist := engine.core.GetChatHistoryResponse("e2e", peerPK)
	if !hist.OK {
		t.Fatalf("GetChatHistoryResponse failed: %s", hist.Error)
	}
	if len(hist.Messages) != 1 {
		t.Fatalf("Expected exactly 1 message for image attachment, got %d", len(hist.Messages))
	}
}



