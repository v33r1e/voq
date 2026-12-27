package p2pfile

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestP2PFileTransferDirectTCP(t *testing.T) {
	testNick := "test_bob_receiver"
	testUserDir := testNick
	defer os.RemoveAll(testUserDir)

	// 1. Create a dummy large test file (2 MB)
	testSrcFile := "test_large_payload.bin"
	payload := make([]byte, 2*1024*1024)
	_, _ = rand.Read(payload)
	_ = os.WriteFile(testSrcFile, payload, 0600)
	defer os.Remove(testSrcFile)

	hasher := sha256.New()
	hasher.Write(payload)
	expectedHash := hex.EncodeToString(hasher.Sum(nil))

	var senderProg FileTransferProgress
	var recvProg FileTransferProgress
	var wg sync.WaitGroup
	wg.Add(2)

	var senderDoneOnce sync.Once
	var recvDoneOnce sync.Once

	// 2. Start sender session
	senderSess, offer, err := StartFileSender(testSrcFile, "Alice", "alice_pk_hex", "direct", nil, func(p FileTransferProgress) {
		senderProg = p
		t.Logf("Sender prog: complete=%v err=%v msg=%s done=%d/%d", p.IsComplete, p.IsError, p.ErrorMsg, p.BytesDone, p.FileSize)
		if p.IsComplete || p.IsError {
			senderDoneOnce.Do(func() {
				wg.Done()
			})
		}
	})
	if err != nil {
		t.Fatalf("StartFileSender failed: %v", err)
	}
	defer senderSess.Cancel()

	if offer.SHA256 != expectedHash {
		t.Fatalf("Offer SHA256 mismatch: %s != %s", offer.SHA256, expectedHash)
	}

	t.Logf("Offer IP: %s, Port: %d", offer.IP, offer.Port)

	// 3. Start receiver session
	recvSess, err := StartFileReceiver(offer, testNick, nil, func(p FileTransferProgress) {
		recvProg = p
		t.Logf("Receiver prog: complete=%v err=%v msg=%s done=%d/%d", p.IsComplete, p.IsError, p.ErrorMsg, p.BytesDone, p.FileSize)
		if p.IsComplete || p.IsError {
			recvDoneOnce.Do(func() {
				wg.Done()
			})
		}
	})
	if err != nil {
		t.Fatalf("StartFileReceiver failed: %v", err)
	}
	defer recvSess.Cancel()

	// Wait for transfer to finish
	doneChan := make(chan struct{})
	go func() {
		wg.Wait()
		close(doneChan)
	}()

	select {
	case <-doneChan:
	case <-time.After(5 * time.Second):
		if recvProg.IsError && (strings.Contains(recvProg.ErrorMsg, "operation not permitted") || strings.Contains(recvProg.ErrorMsg, "permission denied")) {
			t.Skipf("Skipping direct TCP test: local socket dial blocked by sandbox (%s)", recvProg.ErrorMsg)
		}
		t.Fatalf("Timeout waiting for P2P file transfer to complete")
	}

	if recvProg.IsError {
		if strings.Contains(recvProg.ErrorMsg, "operation not permitted") || strings.Contains(recvProg.ErrorMsg, "permission denied") {
			t.Skipf("Skipping direct TCP test: local socket dial blocked by sandbox (%s)", recvProg.ErrorMsg)
		}
		t.Fatalf("Receiver reported error: %s", recvProg.ErrorMsg)
	}
	if !recvProg.IsComplete {
		t.Fatalf("Receiver transfer not marked complete")
	}
	if senderProg.BytesDone != int64(len(payload)) {
		t.Fatalf("Sender bytes done mismatch: %d != %d", senderProg.BytesDone, len(payload))
	}

	// 4. Verify saved file location: must be <nick>/downloads/<file_name>
	expectedPath := filepath.Join(testNick, "downloads", offer.FileName)
	if recvProg.SavedPath != expectedPath {
		t.Fatalf("Saved path mismatch: %s != %s", recvProg.SavedPath, expectedPath)
	}

	savedBytes, err := os.ReadFile(expectedPath)
	if err != nil {
		t.Fatalf("Failed to read saved file %s: %v", expectedPath, err)
	}

	if !bytes.Equal(savedBytes, payload) {
		t.Fatalf("Downloaded file bytes do not match original source bytes!")
	}

	t.Logf("Successfully transferred %d bytes via P2P AES-GCM stream to %s (SHA256 verified)", len(savedBytes), expectedPath)
}

func TestMultipleFileTransfersInboxOutbox(t *testing.T) {
	testNick := "test_receiver_multi"
	defer os.RemoveAll(testNick)

	// Create 2 test files
	f1 := "test_file_1.txt"
	f2 := "test_file_2.txt"
	data1 := []byte("Hello from file 1! This is test content.")
	data2 := []byte("Hello from file 2! Multi-transfer stream testing.")
	_ = os.WriteFile(f1, data1, 0600)
	_ = os.WriteFile(f2, data2, 0600)
	defer os.Remove(f1)
	defer os.Remove(f2)

	// Start 2 sender sessions
	var wg sync.WaitGroup
	wg.Add(4) // 2 senders + 2 receivers

	s1, offer1, err1 := StartFileSender(f1, "Alice", "pk1", "direct", nil, func(p FileTransferProgress) {
		if p.IsComplete || p.IsError {
			wg.Done()
		}
	})
	if err1 != nil {
		t.Fatalf("Sender 1 failed: %v", err1)
	}
	defer s1.Cancel()

	s2, offer2, err2 := StartFileSender(f2, "Alice", "pk1", "direct", nil, func(p FileTransferProgress) {
		if p.IsComplete || p.IsError {
			wg.Done()
		}
	})
	if err2 != nil {
		t.Fatalf("Sender 2 failed: %v", err2)
	}
	defer s2.Cancel()

	// Outbox items check
	outItem1 := &FileTransferItem{
		ID:        offer1.SessionID,
		Direction: DirOutgoing,
		Status:    StatusTransferring,
		FileName:  offer1.FileName,
		FileSize:  offer1.FileSize,
		Offer:     offer1,
	}
	outItem2 := &FileTransferItem{
		ID:        offer2.SessionID,
		Direction: DirOutgoing,
		Status:    StatusTransferring,
		FileName:  offer2.FileName,
		FileSize:  offer2.FileSize,
		Offer:     offer2,
	}
	if outItem1.Direction != DirOutgoing || outItem2.Direction != DirOutgoing {
		t.Fatalf("Outbox direction mismatch")
	}

	// Start 2 receivers (Inbox items)
	var recvProg1, recvProg2 FileTransferProgress
	r1, err := StartFileReceiver(offer1, testNick, nil, func(p FileTransferProgress) {
		recvProg1 = p
		if p.IsComplete || p.IsError {
			wg.Done()
		}
	})
	if err != nil {
		t.Fatalf("Receiver 1 failed: %v", err)
	}
	defer r1.Cancel()

	r2, err := StartFileReceiver(offer2, testNick, nil, func(p FileTransferProgress) {
		recvProg2 = p
		if p.IsComplete || p.IsError {
			wg.Done()
		}
	})
	if err != nil {
		t.Fatalf("Receiver 2 failed: %v", err)
	}
	defer r2.Cancel()

	doneChan := make(chan struct{})
	go func() {
		wg.Wait()
		close(doneChan)
	}()

	select {
	case <-doneChan:
	case <-time.After(5 * time.Second):
		if (recvProg1.IsError && (strings.Contains(recvProg1.ErrorMsg, "operation not permitted") || strings.Contains(recvProg1.ErrorMsg, "permission denied"))) ||
			(recvProg2.IsError && (strings.Contains(recvProg2.ErrorMsg, "operation not permitted") || strings.Contains(recvProg2.ErrorMsg, "permission denied"))) {
			t.Skipf("Skipping direct TCP multi-transfer test: local socket dial blocked by sandbox")
		}
		t.Fatalf("Timeout on multi-transfer test")
	}

	if !recvProg1.IsComplete || !recvProg2.IsComplete {
		t.Fatalf("Transfers not completed: r1=%v, r2=%v", recvProg1.IsComplete, recvProg2.IsComplete)
	}

	// Verify both downloaded files
	p1 := filepath.Join(testNick, "downloads", offer1.FileName)
	p2 := filepath.Join(testNick, "downloads", offer2.FileName)

	b1, err := os.ReadFile(p1)
	if err != nil || !bytes.Equal(b1, data1) {
		t.Fatalf("File 1 mismatch")
	}
	b2, err := os.ReadFile(p2)
	if err != nil || !bytes.Equal(b2, data2) {
		t.Fatalf("File 2 mismatch")
	}

	t.Logf("Successfully transferred 2 files concurrently via P2P stream to %s/downloads/", testNick)
}

func TestCreateRelayFileOffer(t *testing.T) {
	testFile := "test_relay_offer.txt"
	content := []byte("Relay file offer anonymous test content without IP exposure")
	_ = os.WriteFile(testFile, content, 0600)
	defer os.Remove(testFile)

	offer, keyBytes, err := CreateRelayFileOffer(testFile, "Alice", "alice_pk_hex_123")
	if err != nil {
		t.Fatalf("CreateRelayFileOffer failed: %v", err)
	}

	if len(keyBytes) != 32 {
		t.Fatalf("Expected 32-byte key, got %d", len(keyBytes))
	}

	if offer.Mode != "relay" {
		t.Fatalf("Expected mode 'relay', got '%s'", offer.Mode)
	}
	if offer.IP != "" {
		t.Fatalf("Expected empty IP (no IP leakage!), got '%s'", offer.IP)
	}
	if offer.Port != 0 {
		t.Fatalf("Expected port 0 (no open ports!), got %d", offer.Port)
	}
	if offer.FileSize != int64(len(content)) {
		t.Fatalf("Expected file size %d, got %d", len(content), offer.FileSize)
	}

	h := sha256.Sum256(content)
	expectedSHA := hex.EncodeToString(h[:])
	if offer.SHA256 != expectedSHA {
		t.Fatalf("Expected SHA %s, got %s", expectedSHA, offer.SHA256)
	}
	t.Logf("CreateRelayFileOffer successfully created anonymous offer (IP/Port hidden, AES-GCM key generated)")
}
