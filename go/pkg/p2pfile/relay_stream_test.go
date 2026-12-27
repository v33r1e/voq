package p2pfile

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func TestNostrRelayChunkTransfer(t *testing.T) {
	testNick := "test_relay_user"
	defer os.RemoveAll(testNick)

	// Create 200 KB test payload
	testSrc := "test_relay_src.bin"
	payload := make([]byte, 200*1024)
	_, _ = rand.Read(payload)
	_ = os.WriteFile(testSrc, payload, 0600)
	defer os.Remove(testSrc)

	hasher := sha256.New()
	hasher.Write(payload)
	shaStr := hex.EncodeToString(hasher.Sum(nil))

	keyBytes := make([]byte, 32)
	_, _ = rand.Read(keyBytes)
	keyHex := hex.EncodeToString(keyBytes)

	offer := &FileOffer{
		SessionID:  "test_sess_123",
		SenderNick: "Alice",
		FileName:   "test_relay_src.bin",
		FileSize:   int64(len(payload)),
		SHA256:     shaStr,
		KeyHex:     keyHex,
		Mode:       "relay",
	}

	var wg sync.WaitGroup
	wg.Add(1)

	var recvProg FileTransferProgress
	receiver, err := NewRelayReceiverSession(offer, testNick, func(p FileTransferProgress) {
		recvProg = p
		if p.IsComplete || p.IsError {
			wg.Done()
		}
	})
	if err != nil {
		t.Fatalf("NewRelayReceiverSession failed: %v", err)
	}
	defer receiver.Cancel()

	// Broadcast callback forwards directly into receiver
	broadcastFn := func(payloadJSON string) error {
		var chunk ChunkPayload
		if err := json.Unmarshal([]byte(payloadJSON), &chunk); err != nil {
			return err
		}
		return receiver.HandleChunk(chunk.ChunkIndex, chunk.TotalChunks, chunk.DataB64, chunk.NonceHex)
	}

	sender, err := NewRelaySenderSession(testSrc, offer, keyBytes, broadcastFn, func(p FileTransferProgress) {})
	if err != nil {
		t.Fatalf("NewRelaySenderSession failed: %v", err)
	}
	defer sender.Cancel()

	sender.Start()

	doneChan := make(chan struct{})
	go func() {
		wg.Wait()
		close(doneChan)
	}()

	select {
	case <-doneChan:
	case <-time.After(5 * time.Second):
		t.Fatalf("Timeout waiting for relay chunk transfer")
	}

	if recvProg.IsError {
		t.Fatalf("Receiver error: %s", recvProg.ErrorMsg)
	}
	if !recvProg.IsComplete {
		t.Fatalf("Receiver transfer not complete")
	}

	savedP := filepath.Join(testNick, "downloads", offer.FileName)
	savedBytes, err := os.ReadFile(savedP)
	if err != nil || !bytes.Equal(savedBytes, payload) {
		t.Fatalf("Downloaded file does not match original file!")
	}

	t.Logf("Successfully transferred %d bytes via Nostr Relay Chunk Streaming (SHA256: %s)", len(savedBytes), shaStr)
}
