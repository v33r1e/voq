package client

import (
	"crypto/aes"
	"crypto/cipher"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"nostr_bbs/pkg/crypto"
	"nostr_bbs/pkg/p2pfile"
)

func TestBlindFileTopicAndKind20005ChunkDecryption(t *testing.T) {
	tmpDir := t.TempDir()
	srcFile := filepath.Join(tmpDir, "secret.txt")
	if err := os.WriteFile(srcFile, []byte("hello-blind-file-chunk"), 0600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	aliceProf := filepath.Join(tmpDir, "alice")
	bobProf := filepath.Join(tmpDir, "bob")
	cAlice, err := NewNostrClient(aliceProf, "EN.NOSTR.BBS", false)
	if err != nil {
		t.Fatalf("NewNostrClient(alice): %v", err)
	}
	cBob, err := NewNostrClient(bobProf, "EN.NOSTR.BBS", false)
	if err != nil {
		t.Fatalf("NewNostrClient(bob): %v", err)
	}

	offer, keyBytes, err := p2pfile.CreateRelayFileOffer(srcFile, "alice", hex.EncodeToString(cAlice.PubKeyBytes))
	if err != nil {
		t.Fatalf("CreateRelayFileOffer: %v", err)
	}
	if !strings.HasPrefix(offer.BlindTopic, "f_") || len(offer.BlindTopic) != 34 {
		t.Fatalf("unexpected BlindTopic %q", offer.BlindTopic)
	}

	recv, err := p2pfile.NewRelayReceiverSession(offer, bobProf, nil)
	if err != nil {
		t.Fatalf("NewRelayReceiverSession: %v", err)
	}
	cBob.mu.Lock()
	cBob.RelayReceivers[offer.SessionID] = recv
	cBob.mu.Unlock()

	if topics := cBob.GetActiveFileBlindTopics(); len(topics) != 1 || topics[0] != offer.BlindTopic {
		t.Fatalf("GetActiveFileBlindTopics() = %v, want [%s]", topics, offer.BlindTopic)
	}

	// Encrypt file chunk payload with file session keyBytes (AES-GCM)
	block, err := aes.NewCipher(keyBytes)
	if err != nil {
		t.Fatalf("aes.NewCipher: %v", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		t.Fatalf("cipher.NewGCM: %v", err)
	}
	nonce := make([]byte, gcm.NonceSize())
	sealed := gcm.Seal(nil, nonce, []byte("hello-blind-file-chunk"), nil)

	// Wrap chunk JSON with DeriveRelayChunkKey + CreateEphemeralEvent(20005, ...)
	chunkPayload, _ := json.Marshal(p2pfile.ChunkPayload{
		P2PFileChunk: true,
		SessionID:    offer.SessionID,
		ChunkIndex:   0,
		TotalChunks:  1,
		DataB64:      base64.StdEncoding.EncodeToString(sealed),
		NonceHex:     hex.EncodeToString(nonce),
	})
	chunkKey := p2pfile.DeriveRelayChunkKey(keyBytes)
	encChunk, err := crypto.EncryptPayloadGCM(chunkKey, chunkPayload)
	if err != nil {
		t.Fatalf("EncryptPayloadGCM: %v", err)
	}
	ev := cAlice.CreateEphemeralEvent(20005, encChunk, [][]string{{"t", offer.BlindTopic}})
	if ev.PubKey == hex.EncodeToString(cAlice.PubKeyBytes) {
		t.Fatalf("expected ephemeral pubkey, got sender identity pubkey")
	}
	for _, tag := range ev.Tags {
		if len(tag) > 0 && (tag[0] == "p" || tag[0] == "file_signal" || tag[0] == "session_id") {
			t.Fatalf("unexpected metadata tag %q on blind Kind 20005 event", tag[0])
		}
	}

	// Deliver to Bob via HandleIncomingEvent
	cBob.HandleIncomingEvent(ev)
	if !recv.ReceivedMap[0] {
		t.Fatalf("expected Bob RelayReceiverSession to receive chunk 0 via blind topic")
	}
}
