package client

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"nostr_bbs/pkg/crypto"
	"nostr_bbs/pkg/p2pfile"
)

func TestAutonomousFileTransferViaNostrRelay(t *testing.T) {
	aliceNick := "test_alice_relay"
	bobNick := "test_bob_relay"
	defer os.RemoveAll(aliceNick)
	defer os.RemoveAll(bobNick)
	defer os.Remove(fmt.Sprintf("nostr_%s.json", aliceNick))
	defer os.Remove(fmt.Sprintf("nostr_%s.json", bobNick))
	defer os.Remove(fmt.Sprintf("nostr_peers_%s.json", aliceNick))
	defer os.Remove(fmt.Sprintf("nostr_peers_%s.json", bobNick))
	defer os.Remove(fmt.Sprintf("nostr_read_%s.json", aliceNick))
	defer os.Remove(fmt.Sprintf("nostr_read_%s.json", bobNick))

	aliceClient, err := NewNostrClient(aliceNick, "EN.NOSTR.BBS", false)
	if err != nil {
		t.Fatalf("Alice init failed: %v", err)
	}
	bobClient, err := NewNostrClient(bobNick, "EN.NOSTR.BBS", false)
	if err != nil {
		t.Fatalf("Bob init failed: %v", err)
	}

	// Create test file (150 KB)
	testFile := "test_auto_payload.bin"
	payload := make([]byte, 150*1024)
	_, _ = rand.Read(payload)
	_ = os.WriteFile(testFile, payload, 0600)
	defer os.Remove(testFile)

	hasher := sha256.New()
	hasher.Write(payload)
	expectedHash := hex.EncodeToString(hasher.Sum(nil))

	alicePKHex := fmt.Sprintf("%x", aliceClient.PubKeyBytes)
	bobPKHex := fmt.Sprintf("%x", bobClient.PubKeyBytes)
	bobClient.Storage.AddContact(aliceNick, alicePKHex, aliceNick)
	aliceClient.Storage.AddContact(bobNick, bobPKHex, bobNick)

	var wg sync.WaitGroup
	wg.Add(1)

	// 1. Alice sends file offer to Bob
	success, msg := aliceClient.SendFileOffer(bobPKHex, testFile, "")
	if !success {
		t.Fatalf("SendFileOffer failed: %s", msg)
	}

	sessID := aliceClient.TransfersList[0].ID
	offer := aliceClient.TransfersList[0].Offer

	// Emulate Nostr network event delivery for the offer
	offerMap := map[string]interface{}{
		"p2p_file_offer": true,
		"session_id":     sessID,
		"sender_nick":    "Alice",
		"sender_pk":      alicePKHex,
		"file_name":      offer.FileName,
		"file_size":      offer.FileSize,
		"sha256":         offer.SHA256,
		"mode":           "relay",
		"key_hex":        offer.KeyHex,
		"ts":             time.Now().Unix(),
	}
	offerJSON, _ := json.Marshal(offerMap)
	bobPKBytes, _ := hex.DecodeString(bobPKHex)
	encOffer, _ := crypto.AEADEncrypt(aliceClient.PrivKeyBytes, bobPKBytes, string(offerJSON), crypto.DefaultAEADDomain)
	evOffer := aliceClient.CreateEvent(20004, encOffer, [][]string{{"p", bobPKHex}})

	// Deliver offer to Bob
	bobClient.HandleIncomingEvent(evOffer)

	// 2. Bob accepts transfer in Inbox
	if err := bobClient.AcceptTransfer(sessID); err != nil {
		t.Fatalf("Bob AcceptTransfer failed: %v", err)
	}

	// Deliver Bob's accept signal back to Alice
	acceptMap := map[string]interface{}{
		"p2p_file_accept": true,
		"session_id":      sessID,
		"receiver_nick":   "Bob",
	}
	acceptJSON, _ := json.Marshal(acceptMap)
	alicePKBytes, _ := hex.DecodeString(alicePKHex)
	encAccept, _ := crypto.AEADEncrypt(bobClient.PrivKeyBytes, alicePKBytes, string(acceptJSON), crypto.DefaultAEADDomain)
	evAccept := bobClient.CreateEvent(20004, encAccept, [][]string{{"p", alicePKHex}})
	aliceClient.HandleIncomingEvent(evAccept)

	// Hook Bob completion
	go func() {
		for {
			transfers := bobClient.GetTransfers(p2pfile.DirIncoming)
			for _, tr := range transfers {
				if tr.ID == sessID && tr.Status == p2pfile.StatusCompleted {
					wg.Done()
					return
				}
			}
			time.Sleep(10 * time.Millisecond)
		}
	}()

	// Now Alice's RelaySender starts streaming chunks. Hook chunk forwarding to Bob!
	aliceSender := aliceClient.RelaySenders[sessID]
	if aliceSender == nil {
		t.Fatalf("Alice RelaySenderSession not created")
	}

	// Update Alice broadcastFn to forward chunks directly to Bob
	aliceSender.BroadcastFn = func(chunkJSON string) error {
		encChunk, _ := crypto.AEADEncrypt(aliceClient.PrivKeyBytes, bobPKBytes, chunkJSON, crypto.DefaultAEADDomain)
		evChunk := aliceClient.CreateEvent(20005, encChunk, [][]string{{"p", bobPKHex}})
		bobClient.HandleIncomingEvent(evChunk)
		return nil
	}

	aliceSender.Start()

	// Wait for transfer completion
	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatalf("Timeout waiting for autonomous file transfer to complete")
	}

	destFile := filepath.Join(bobNick, "downloads", offer.FileName)
	downloaded, err := os.ReadFile(destFile)
	if err != nil || !bytes.Equal(downloaded, payload) {
		t.Fatalf("Downloaded file corrupted or missing!")
	}

	t.Logf("Successfully transferred %d bytes completely autonomously via Nostr Relays! (SHA256 verified: %s)", len(downloaded), expectedHash)
}

func TestRetryTransfer(t *testing.T) {
	testNick := "test_retry_user"
	bobNick := "test_retry_bob"
	defer os.RemoveAll(testNick)
	defer os.RemoveAll(bobNick)
	defer os.Remove(fmt.Sprintf("nostr_%s.json", testNick))
	defer os.Remove(fmt.Sprintf("nostr_%s.json", bobNick))
	defer os.Remove(fmt.Sprintf("nostr_peers_%s.json", testNick))
	defer os.Remove(fmt.Sprintf("nostr_peers_%s.json", bobNick))
	defer os.Remove(fmt.Sprintf("nostr_read_%s.json", testNick))
	defer os.Remove(fmt.Sprintf("nostr_read_%s.json", bobNick))

	c, err := NewNostrClient(testNick, "EN.NOSTR.BBS", false)
	if err != nil {
		t.Fatalf("Init client failed: %v", err)
	}
	bobClient, err := NewNostrClient(bobNick, "EN.NOSTR.BBS", false)
	if err != nil {
		t.Fatalf("Init bob client failed: %v", err)
	}
	targetPK := fmt.Sprintf("%x", bobClient.PubKeyBytes)
	testFile := "test_retry_payload.bin"
	_ = os.WriteFile(testFile, []byte("Hello Nostr Retry Transfer!"), 0600)
	defer os.Remove(testFile)

	// 1. First send attempt
	ok, msg := c.SendFileOffer(targetPK, testFile, "Initial attempt")
	if !ok {
		t.Fatalf("SendFileOffer failed: %s", msg)
	}
	if len(c.TransfersList) != 1 {
		t.Fatalf("Expected 1 transfer item, got %d", len(c.TransfersList))
	}

	firstID := c.TransfersList[0].ID

	// 2. Retry with exact ID
	err = c.RetryTransfer(firstID)
	if err != nil {
		t.Fatalf("RetryTransfer with exact ID failed: %v", err)
	}
	if len(c.TransfersList) != 2 {
		t.Fatalf("Expected 2 transfer items after retry, got %d", len(c.TransfersList))
	}

	// 3. Retry with 'file_sess_' prefix (as sent from chat message ID)
	sessPrefixed := fmt.Sprintf("file_sess_%s", c.TransfersList[1].ID)
	err = c.RetryTransfer(sessPrefixed)
	if err != nil {
		t.Fatalf("RetryTransfer with file_sess_ prefix failed: %v", err)
	}
	if len(c.TransfersList) != 3 {
		t.Fatalf("Expected 3 transfer items after retry with prefix, got %d", len(c.TransfersList))
	}

	// 4. Retry with empty ID (should fallback to latest outgoing transfer)
	err = c.RetryTransfer("")
	if err != nil {
		t.Fatalf("RetryTransfer with empty ID fallback failed: %v", err)
	}
	if len(c.TransfersList) != 4 {
		t.Fatalf("Expected 4 transfer items after fallback retry, got %d", len(c.TransfersList))
	}

	// 5. Verify chat thread messages were NOT dropped within 30 seconds
	chatMsgs := c.GetChatMessages(targetPK)
	if len(chatMsgs) != 4 {
		t.Fatalf("Expected 4 chat thread messages, got %d (check deduplication in appendChatThreadMessage)", len(chatMsgs))
	}

	t.Logf("All RetryTransfer tests passed successfully!")
}

func TestIncomingRetryTransferResume(t *testing.T) {
	aliceNick := "test_resume_alice"
	bobNick := "test_resume_bob"
	defer os.RemoveAll(aliceNick)
	defer os.RemoveAll(bobNick)

	// Create test file with multiple chunks
	testFile := "test_resume_file.bin"
	payload := make([]byte, 80*1024) // 5 chunks (16 KB each)
	_, _ = rand.Read(payload)
	_ = os.WriteFile(testFile, payload, 0600)
	defer os.Remove(testFile)

	aliceClient, err := NewNostrClient(aliceNick, aliceNick, false)
	if err != nil {
		t.Fatalf("Failed to create Alice: %v", err)
	}
	defer aliceClient.Close()

	bobClient, err := NewNostrClient(bobNick, bobNick, false)
	if err != nil {
		t.Fatalf("Failed to create Bob: %v", err)
	}
	defer bobClient.Close()

	alicePKHex := fmt.Sprintf("%x", aliceClient.PubKeyBytes)
	bobPKHex := fmt.Sprintf("%x", bobClient.PubKeyBytes)
	bobPKBytes, _ := hex.DecodeString(bobPKHex)
	alicePKBytes, _ := hex.DecodeString(alicePKHex)
	bobClient.Storage.AddContact(aliceNick, alicePKHex, aliceNick)
	aliceClient.Storage.AddContact(bobNick, bobPKHex, bobNick)

	success, msg := aliceClient.SendFileOffer(bobPKHex, testFile, "Resume test")
	if !success {
		t.Fatalf("SendFileOffer failed: %s", msg)
	}

	aliceSenderItem := aliceClient.TransfersList[0]
	sessID := aliceSenderItem.ID

	// Deliver offer to Bob
	offerJSON, _ := json.Marshal(map[string]interface{}{
		"p2p_file_offer": true,
		"session_id":     sessID,
		"sender_nick":    "Alice",
		"sender_pk":      alicePKHex,
		"file_name":      aliceSenderItem.FileName,
		"file_size":      aliceSenderItem.FileSize,
		"sha256":         aliceSenderItem.Offer.SHA256,
		"mode":           "relay",
		"key_hex":        aliceSenderItem.Offer.KeyHex,
		"ts":             aliceSenderItem.CreatedAt,
	})
	encOffer, _ := crypto.AEADEncrypt(aliceClient.PrivKeyBytes, bobPKBytes, string(offerJSON), crypto.DefaultAEADDomain)
	evOffer := aliceClient.CreateEvent(20004, encOffer, [][]string{{"p", bobPKHex}})
	bobClient.HandleIncomingEvent(evOffer)

	// Bob accepts (or is already auto-accepted)
	if err := bobClient.AcceptTransfer(sessID); err != nil {
		t.Fatalf("Bob AcceptTransfer failed: %v", err)
	}

	aliceSender := aliceClient.RelaySenders[sessID]
	if aliceSender == nil {
		t.Fatalf("Alice RelaySenderSession not found")
	}

	// Deliver Bob's accept signal to Alice
	acceptJSON, _ := json.Marshal(map[string]interface{}{
		"p2p_file_accept": true,
		"session_id":      sessID,
		"receiver_nick":   "Bob",
	})
	encAccept, _ := crypto.AEADEncrypt(bobClient.PrivKeyBytes, alicePKBytes, string(acceptJSON), crypto.DefaultAEADDomain)
	evAccept := bobClient.CreateEvent(20004, encAccept, [][]string{{"p", alicePKHex}})
	aliceClient.HandleIncomingEvent(evAccept)

	// Simulate screen off on Bob: deliver ONLY chunk 0, 1, 2 (drop chunks 3, 4)
	chunkCount := 0
	aliceSender.BroadcastFn = func(chunkJSON string) error {
		chunkCount++
		if chunkCount <= 3 {
			encChunk, _ := crypto.AEADEncrypt(aliceClient.PrivKeyBytes, bobPKBytes, chunkJSON, crypto.DefaultAEADDomain)
			evChunk := aliceClient.CreateEvent(20005, encChunk, [][]string{{"p", bobPKHex}})
			bobClient.HandleIncomingEvent(evChunk)
		}
		// Chunks > 3 dropped!
		return nil
	}

	aliceSender.Start()
	time.Sleep(200 * time.Millisecond)

	// Verify Bob is incomplete (only 3 of 5 chunks)
	bobTransfers := bobClient.GetTransfers(p2pfile.DirIncoming)
	if len(bobTransfers) == 0 {
		t.Fatalf("Bob incoming transfer not found")
	}
	bobItem := bobTransfers[0]
	if bobItem.Status == p2pfile.StatusCompleted {
		t.Fatalf("Bob should not be completed yet")
	}

	// Now Bob calls RetryTransfer!
	var retryWg sync.WaitGroup
	retryWg.Add(1)
	go func() {
		for {
			trs := bobClient.GetTransfers(p2pfile.DirIncoming)
			for _, tr := range trs {
				if tr.ID == sessID && tr.Status == p2pfile.StatusCompleted {
					retryWg.Done()
					return
				}
			}
			time.Sleep(10 * time.Millisecond)
		}
	}()

	// Hook Alice to deliver all requested retransmitted chunks to Bob
	aliceSender.BroadcastFn = func(chunkJSON string) error {
		encChunk, _ := crypto.AEADEncrypt(aliceClient.PrivKeyBytes, bobPKBytes, chunkJSON, crypto.DefaultAEADDomain)
		evChunk := aliceClient.CreateEvent(20005, encChunk, [][]string{{"p", bobPKHex}})
		bobClient.HandleIncomingEvent(evChunk)
		return nil
	}

	// Bob retries!
	err = bobClient.RetryTransfer(sessID)
	if err != nil {
		t.Fatalf("Bob RetryTransfer failed: %v", err)
	}

	// Deliver Bob's retry request signal to Alice
	missing := bobClient.RelayReceivers[sessID].GetMissingChunks()
	retryJSON, _ := json.Marshal(map[string]interface{}{
		"p2p_file_retry_request": true,
		"session_id":             sessID,
		"receiver_nick":          "Bob",
		"missing_chunks":         missing,
	})
	encRetry, _ := crypto.AEADEncrypt(bobClient.PrivKeyBytes, alicePKBytes, string(retryJSON), crypto.DefaultAEADDomain)
	evRetry := bobClient.CreateEvent(20004, encRetry, [][]string{{"p", alicePKHex}})
	aliceClient.HandleIncomingEvent(evRetry)

	done := make(chan struct{})
	go func() {
		retryWg.Wait()
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatalf("Timeout waiting for resumed file transfer to complete")
	}

	destFile := filepath.Join(bobNick, "downloads", aliceSenderItem.FileName)
	downloaded, err := os.ReadFile(destFile)
	if err != nil || !bytes.Equal(downloaded, payload) {
		t.Fatalf("Downloaded file after resume corrupted or missing!")
	}

	t.Logf("Successfully resumed and completed transfer after missing chunks! File verified: %d bytes", len(downloaded))
}

