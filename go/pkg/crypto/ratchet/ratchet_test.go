package ratchet

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"testing"

	"nostr_bbs/pkg/crypto"
)

func generateTestKeyPair() ([]byte, []byte) {
	priv := make([]byte, 32)
	rand.Read(priv)
	pub, _ := crypto.PubKeyGen(priv)
	return priv, pub
}

func TestDoubleRatchet_BasicPingPong(t *testing.T) {
	alicePriv, alicePub := generateTestKeyPair()
	bobPriv, bobPub := generateTestKeyPair()

	aliceMgr := NewManager()
	bobMgr := NewManager()

	// 1. Alice sends first message to Bob
	msg1 := "Hi Bob! This is the first ratchet message."
	hdr1, ct1, err := aliceMgr.EncryptForPeer(hex.EncodeToString(bobPub), alicePriv, []byte(msg1), nil)
	if err != nil {
		t.Fatalf("Alice Encrypt 1 failed: %v", err)
	}
	if hdr1.N != 0 {
		t.Fatalf("Expected N=0 for first message, got %d", hdr1.N)
	}

	// Bob decrypts message 1
	dec1, err := bobMgr.DecryptFromPeer(hex.EncodeToString(alicePub), bobPriv, nil, hdr1, ct1)
	if err != nil {
		t.Fatalf("Bob Decrypt 1 failed: %v", err)
	}
	if string(dec1) != msg1 {
		t.Fatalf("Decrypted mismatch: got %q, want %q", string(dec1), msg1)
	}

	// 2. Alice sends second message in the same chain (N=1)
	msg2 := "Second message in the same chain from Alice."
	hdr2, ct2, err := aliceMgr.EncryptForPeer(hex.EncodeToString(bobPub), alicePriv, []byte(msg2), nil)
	if err != nil {
		t.Fatalf("Alice Encrypt 2 failed: %v", err)
	}
	if hdr2.N != 1 {
		t.Fatalf("Expected N=1 for second message, got %d", hdr2.N)
	}

	dec2, err := bobMgr.DecryptFromPeer(hex.EncodeToString(alicePub), bobPriv, nil, hdr2, ct2)
	if err != nil {
		t.Fatalf("Bob Decrypt 2 failed: %v", err)
	}
	if string(dec2) != msg2 {
		t.Fatalf("Decrypted mismatch: got %q, want %q", string(dec2), msg2)
	}

	// 3. Bob sends a reply to Alice (triggers DH Ratchet step!)
	msgReply := "Hi Alice! My reply advances the asymmetric ratchet."
	hdrReply, ctReply, err := bobMgr.EncryptForPeer(hex.EncodeToString(alicePub), bobPriv, []byte(msgReply), nil)
	if err != nil {
		t.Fatalf("Bob Encrypt reply failed: %v", err)
	}
	if hdrReply.N != 0 {
		t.Fatalf("Expected N=0 for Bob's new chain, got %d", hdrReply.N)
	}

	// Alice decrypts Bob's reply
	decReply, err := aliceMgr.DecryptFromPeer(hex.EncodeToString(bobPub), alicePriv, nil, hdrReply, ctReply)
	if err != nil {
		t.Fatalf("Alice Decrypt reply failed: %v", err)
	}
	if string(decReply) != msgReply {
		t.Fatalf("Decrypted mismatch: got %q, want %q", string(decReply), msgReply)
	}

	// 4. Alice sends another reply (triggers second DH Ratchet step!)
	msg3 := "Alice replies again: ratchet turned both ways!"
	hdr3, ct3, err := aliceMgr.EncryptForPeer(hex.EncodeToString(bobPub), alicePriv, []byte(msg3), nil)
	if err != nil {
		t.Fatalf("Alice Encrypt 3 failed: %v", err)
	}

	dec3, err := bobMgr.DecryptFromPeer(hex.EncodeToString(alicePub), bobPriv, nil, hdr3, ct3)
	if err != nil {
		t.Fatalf("Bob Decrypt 3 failed: %v", err)
	}
	if string(dec3) != msg3 {
		t.Fatalf("Decrypted mismatch: got %q, want %q", string(dec3), msg3)
	}
}

func TestDoubleRatchet_OutOfOrderDelivery(t *testing.T) {
	alicePriv, alicePub := generateTestKeyPair()
	bobPriv, bobPub := generateTestKeyPair()

	aliceMgr := NewManager()
	bobMgr := NewManager()

	type packet struct {
		hdr *RatchetHeader
		ct  string
		msg string
	}

	var packets []packet
	for i := 0; i < 5; i++ {
		text := fmt.Sprintf("Message index #%d", i)
		hdr, ct, err := aliceMgr.EncryptForPeer(hex.EncodeToString(bobPub), alicePriv, []byte(text), nil)
		if err != nil {
			t.Fatalf("Encrypt #%d failed: %v", i, err)
		}
		packets = append(packets, packet{hdr: hdr, ct: ct, msg: text})
	}

	// Deliver in scrambled order: 2, 0, 4, 1, 3
	deliveryOrder := []int{2, 0, 4, 1, 3}

	for _, idx := range deliveryOrder {
		p := packets[idx]
		dec, err := bobMgr.DecryptFromPeer(hex.EncodeToString(alicePub), bobPriv, nil, p.hdr, p.ct)
		if err != nil {
			t.Fatalf("Failed to decrypt out-of-order message #%d: %v", idx, err)
		}
		if string(dec) != p.msg {
			t.Fatalf("Content mismatch for #%d: got %q, want %q", idx, string(dec), p.msg)
		}
	}
}

func TestDoubleRatchet_PostQuantumHybrid(t *testing.T) {
	alicePriv, alicePub := generateTestKeyPair()
	bobPriv, bobPub := generateTestKeyPair()

	// Generate ML-KEM-768 keys for Bob and Alice
	bobPQDecap, bobPQEncap, err := crypto.GeneratePQKeyPair()
	if err != nil {
		t.Fatalf("Generate Bob PQ key failed: %v", err)
	}
	alicePQDecap, _, err := crypto.GeneratePQKeyPair()
	if err != nil {
		t.Fatalf("Generate Alice PQ key failed: %v", err)
	}

	aliceMgr := NewManager()
	bobMgr := NewManager()

	// Alice initiates with Bob's PQ key
	msg1 := "Quantum-protected first message via ML-KEM-768!"
	hdr1, ct1, err := aliceMgr.EncryptForPeer(hex.EncodeToString(bobPub), alicePriv, []byte(msg1), bobPQEncap)
	if err != nil {
		t.Fatalf("Alice Encrypt with PQC failed: %v", err)
	}
	if hdr1.PQCT == "" {
		t.Fatalf("Expected non-empty PQCT in header 1")
	}

	// Bob decrypts using his PQ decapsulation key
	dec1, err := bobMgr.DecryptFromPeer(hex.EncodeToString(alicePub), bobPriv, bobPQDecap, hdr1, ct1)
	if err != nil {
		t.Fatalf("Bob Decrypt with PQC failed: %v", err)
	}
	if string(dec1) != msg1 {
		t.Fatalf("Decrypted mismatch: got %q, want %q", string(dec1), msg1)
	}

	// Bob replies with PQC ratchet
	msg2 := "Bob reply with quantum ratchet update."
	hdr2, ct2, err := bobMgr.EncryptForPeer(hex.EncodeToString(alicePub), bobPriv, []byte(msg2), nil)
	if err != nil {
		t.Fatalf("Bob Encrypt reply failed: %v", err)
	}

	dec2, err := aliceMgr.DecryptFromPeer(hex.EncodeToString(bobPub), alicePriv, alicePQDecap, hdr2, ct2)
	if err != nil {
		t.Fatalf("Alice Decrypt reply failed: %v", err)
	}
	if string(dec2) != msg2 {
		t.Fatalf("Decrypted mismatch: got %q, want %q", string(dec2), msg2)
	}
}

func TestDoubleRatchet_PersistenceExportImport(t *testing.T) {
	alicePriv, alicePub := generateTestKeyPair()
	bobPriv, bobPub := generateTestKeyPair()

	aliceMgr := NewManager()
	msg1 := "First message before saving session."
	hdr1, ct1, err := aliceMgr.EncryptForPeer(hex.EncodeToString(bobPub), alicePriv, []byte(msg1), nil)
	if err != nil {
		t.Fatalf("Encrypt 1 failed: %v", err)
	}

	// Export session
	sess, err := aliceMgr.GetOrCreateSession(hex.EncodeToString(bobPub), alicePriv, nil)
	if err != nil {
		t.Fatalf("GetOrCreateSession failed: %v", err)
	}
	export, err := sess.Export()
	if err != nil {
		t.Fatalf("Export failed: %v", err)
	}

	// Import into brand new session instance
	restoredSess, err := Import(export)
	if err != nil {
		t.Fatalf("Import failed: %v", err)
	}

	if restoredSess.Ns != sess.Ns || !bytes.Equal(restoredSess.RK, sess.RK) {
		t.Fatalf("Restored session state mismatch")
	}

	// Encrypt next message with restored session
	msg2 := "Second message after restoring from database."
	hdr2, ct2, err := restoredSess.RatchetEncrypt([]byte(msg2))
	if err != nil {
		t.Fatalf("RatchetEncrypt after restore failed: %v", err)
	}
	if hdr2.N != 1 {
		t.Fatalf("Expected N=1 on restored session, got %d", hdr2.N)
	}

	// Verify Bob can decrypt both messages
	bobMgr := NewManager()
	alicePKHex := hex.EncodeToString(alicePub)
	dec1, err := bobMgr.DecryptFromPeer(alicePKHex, bobPriv, nil, hdr1, ct1)
	if err != nil {
		t.Fatalf("Bob decrypt 1 failed: %v", err)
	}
	if string(dec1) != msg1 {
		t.Fatalf("Decrypted mismatch: got %q, want %q", string(dec1), msg1)
	}

	dec2, err := bobMgr.DecryptFromPeer(alicePKHex, bobPriv, nil, hdr2, ct2)
	if err != nil {
		t.Fatalf("Bob decrypt 2 failed: %v", err)
	}
	if string(dec2) != msg2 {
		t.Fatalf("Decrypted mismatch: got %q, want %q", string(dec2), msg2)
	}
}

func TestDoubleRatchet_PaddingBucketAndLegacyCompat(t *testing.T) {
	alicePriv, alicePub := generateTestKeyPair()
	bobPriv, bobPub := generateTestKeyPair()

	aliceMgr := NewManager()
	bobMgr := NewManager()

	// 1. Short message (5 bytes)
	shortMsg := "hello"
	hdr, ctB64, err := aliceMgr.EncryptForPeer(hex.EncodeToString(bobPub), alicePriv, []byte(shortMsg), nil)
	if err != nil {
		t.Fatalf("Encrypt failed: %v", err)
	}

	rawCiphertext, err := base64.StdEncoding.DecodeString(ctB64)
	if err != nil {
		t.Fatalf("Base64 decode failed: %v", err)
	}

	// In AES-256-GCM: payload is 512 bytes (padded) + 12 bytes IV + 16 bytes GCM tag = 540 bytes
	expectedCTLen := 512 + 12 + 16
	if len(rawCiphertext) != expectedCTLen {
		t.Errorf("Ciphertext length = %d; want %d (bucket 512 + IV 12 + Tag 16)", len(rawCiphertext), expectedCTLen)
	}

	// Decrypt on Bob's side
	dec, err := bobMgr.DecryptFromPeer(hex.EncodeToString(alicePub), bobPriv, nil, hdr, ctB64)
	if err != nil {
		t.Fatalf("Bob decrypt failed: %v", err)
	}
	if string(dec) != shortMsg {
		t.Errorf("Decrypted message mismatch: got %q, want %q", string(dec), shortMsg)
	}

	// 2. Legacy unpadded message compatibility test:
	// Alice manually encrypts an UNPADDED payload directly with AES-GCM and sends to Bob
	aliceSess, err := aliceMgr.GetOrCreateSession(hex.EncodeToString(bobPub), alicePriv, nil)
	if err != nil {
		t.Fatalf("Alice GetOrCreateSession failed: %v", err)
	}

	// Deriving sending message key without padding
	newCKs, mk, err := KDF_CK(aliceSess.CKs)
	if err != nil {
		t.Fatalf("KDF_CK failed: %v", err)
	}
	aliceSess.CKs = newCKs

	legacyPayload := []byte("unpadded legacy message from old client")
	legacyEncB64, err := crypto.EncryptPayloadGCM(mk, legacyPayload)
	MemZero(mk)
	if err != nil {
		t.Fatalf("EncryptPayloadGCM failed: %v", err)
	}

	hdrLegacy := &RatchetHeader{
		DHPub: hex.EncodeToString(aliceSess.DHsPub),
		N:     aliceSess.Ns,
		PN:    aliceSess.PN,
	}
	aliceSess.Ns++

	// Bob decrypts the legacy unpadded message:
	decLegacy, err := bobMgr.DecryptFromPeer(hex.EncodeToString(alicePub), bobPriv, nil, hdrLegacy, legacyEncB64)
	if err != nil {
		t.Fatalf("Bob decrypt of legacy unpadded message failed: %v", err)
	}
	if !bytes.Equal(decLegacy, legacyPayload) {
		t.Errorf("Legacy payload mismatch: got %q, want %q", string(decLegacy), string(legacyPayload))
	}
}

func TestDoubleRatchet_PQC_Persistence(t *testing.T) {
	alicePriv, alicePub := generateTestKeyPair()
	bobPriv, bobPub := generateTestKeyPair()

	bobPQDecap, bobPQEncap, err := crypto.GeneratePQKeyPair()
	if err != nil {
		t.Fatalf("Generate Bob PQ key failed: %v", err)
	}
	alicePQDecap, _, err := crypto.GeneratePQKeyPair()
	if err != nil {
		t.Fatalf("Generate Alice PQ key failed: %v", err)
	}

	aliceMgr := NewManager()
	bobStorageState := make(map[string]string)
	bobMgr := NewManager()
	bobMgr.SetStorageCallbacks(
		func(peerPK string, stateJSON string) error {
			bobStorageState[peerPK] = stateJSON
			return nil
		},
		func(peerPK string) (string, error) {
			return bobStorageState[peerPK], nil
		},
	)

	// 1. Alice sends first message with Bob's PQ encapsulation key
	msg1 := "Hello Bob with PQC!"
	hdr1, ct1, err := aliceMgr.EncryptForPeer(hex.EncodeToString(bobPub), alicePriv, []byte(msg1), bobPQEncap)
	if err != nil {
		t.Fatalf("Alice Encrypt failed: %v", err)
	}

	// 2. Bob decrypts message 1 -> this generates Bob's PendingPQCT for his reply
	dec1, err := bobMgr.DecryptFromPeer(hex.EncodeToString(alicePub), bobPriv, bobPQDecap, hdr1, ct1)
	if err != nil {
		t.Fatalf("Bob Decrypt failed: %v", err)
	}
	if string(dec1) != msg1 {
		t.Fatalf("Mismatch: %s", string(dec1))
	}

	// 3. Simulate Bob restarting / recreating manager from SQLite
	bobMgr2 := NewManager()
	bobMgr2.SetStorageCallbacks(
		func(peerPK string, stateJSON string) error {
			bobStorageState[peerPK] = stateJSON
			return nil
		},
		func(peerPK string) (string, error) {
			return bobStorageState[peerPK], nil
		},
	)

	// 4. Bob sends reply using restored session
	msg2 := "Hello Alice from restarted Bob!"
	hdr2, ct2, err := bobMgr2.EncryptForPeer(hex.EncodeToString(alicePub), bobPriv, []byte(msg2), nil)
	if err != nil {
		t.Fatalf("Bob Encrypt reply failed: %v", err)
	}
	if hdr2.PQCT == "" {
		t.Fatalf("Expected Bob's reply to include serialized PendingPQCT across restart!")
	}

	// 5. Alice decrypts Bob's reply
	dec2, err := aliceMgr.DecryptFromPeer(hex.EncodeToString(bobPub), alicePriv, alicePQDecap, hdr2, ct2)
	if err != nil {
		t.Fatalf("Alice Decrypt failed (PQC desync bug reproduced!): %v", err)
	}
	if string(dec2) != msg2 {
		t.Fatalf("Mismatch: got %q, want %q", string(dec2), msg2)
	}
}

func TestDoubleRatchet_SelfHealing(t *testing.T) {
	alicePriv, alicePub := generateTestKeyPair()
	bobPriv, bobPub := generateTestKeyPair()

	aliceMgr := NewManager()
	bobMgr := NewManager()

	// Initial exchange
	msg1 := "Old session message 1"
	hdr1, ct1, err := aliceMgr.EncryptForPeer(hex.EncodeToString(bobPub), alicePriv, []byte(msg1), nil)
	if err != nil {
		t.Fatalf("Encrypt 1 failed: %v", err)
	}
	dec1, err := bobMgr.DecryptFromPeer(hex.EncodeToString(alicePub), bobPriv, nil, hdr1, ct1)
	if err != nil || string(dec1) != msg1 {
		t.Fatalf("Initial decrypt failed: %v", err)
	}

	// Now Alice resets her session (brand new manager / reinstalled client)
	aliceMgrFresh := NewManager()
	msg2 := "New fresh session message after Alice reset"
	hdr2, ct2, err := aliceMgrFresh.EncryptForPeer(hex.EncodeToString(bobPub), alicePriv, []byte(msg2), nil)
	if err != nil {
		t.Fatalf("Fresh encrypt failed: %v", err)
	}
	if hdr2.N != 0 || hdr2.PN != 0 {
		t.Fatalf("Expected fresh session N=0, PN=0, got N=%d, PN=%d", hdr2.N, hdr2.PN)
	}

	// Bob still has the OLD session in bobMgr. Decrypt should self-heal!
	dec2, err := bobMgr.DecryptFromPeer(hex.EncodeToString(alicePub), bobPriv, nil, hdr2, ct2)
	if err != nil {
		t.Fatalf("Bob self-healing failed: %v", err)
	}
	if string(dec2) != msg2 {
		t.Fatalf("Decrypted mismatch after healing: got %q, want %q", string(dec2), msg2)
	}

	// Subsequent message in fresh session works smoothly
	msg3 := "Follow-up message in fresh session"
	hdr3, ct3, err := aliceMgrFresh.EncryptForPeer(hex.EncodeToString(bobPub), alicePriv, []byte(msg3), nil)
	if err != nil {
		t.Fatalf("Encrypt 3 failed: %v", err)
	}
	dec3, err := bobMgr.DecryptFromPeer(hex.EncodeToString(alicePub), bobPriv, nil, hdr3, ct3)
	if err != nil || string(dec3) != msg3 {
		t.Fatalf("Follow-up decrypt failed: %v", err)
	}
}

