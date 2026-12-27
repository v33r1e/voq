package crypto

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"testing"

	"nostr_bbs/pkg/models"
)

func TestBIP340AndBech32(t *testing.T) {
	privHex := "1111111111111111111111111111111111111111111111111111111111111111"
	privBytes, _ := hex.DecodeString(privHex)

	pubBytes, err := PubKeyGen(privBytes)
	if err != nil {
		t.Fatalf("PubKeyGen failed: %v", err)
	}
	expectedPub := "4f355bdcb7cc0af728ef3cceb9615d90684bb5b2ca5f859ab0f0b704075871aa"
	if hex.EncodeToString(pubBytes) != expectedPub {
		t.Fatalf("PubKeyGen mismatch: expected %s, got %s", expectedPub, hex.EncodeToString(pubBytes))
	}

	npub := GetNpub(pubBytes)
	parsedPub, err := ParseNostrAddress(npub)
	if err != nil {
		t.Fatalf("ParseNostrAddress failed: %v", err)
	}
	if parsedPub != expectedPub {
		t.Fatalf("Parsed pubkey mismatch: expected %s, got %s", expectedPub, parsedPub)
	}

	// Test ngold: prefix
	parsedWithScheme, err := ParseNostrAddress("ngold:" + npub)
	if err != nil {
		t.Fatalf("ParseNostrAddress with ngold: failed: %v", err)
	}
	if parsedWithScheme != expectedPub {
		t.Fatalf("Parsed ngold: pubkey mismatch: expected %s, got %s", expectedPub, parsedWithScheme)
	}

	msg := "Hello Nostr Go BBS!"
	msgHash := sha256.Sum256([]byte(msg))

	sig, err := SchnorrSign(msgHash[:], privBytes, nil)
	if err != nil {
		t.Fatalf("SchnorrSign failed: %v", err)
	}
	if len(sig) != 64 {
		t.Fatalf("Expected 64-byte signature, got %d", len(sig))
	}
}

func TestAEADEncryption(t *testing.T) {
	privAlice, _ := hex.DecodeString("1111111111111111111111111111111111111111111111111111111111111111")
	pubAlice, _ := PubKeyGen(privAlice)

	privBob, _ := hex.DecodeString("2222222222222222222222222222222222222222222222222222222222222222")
	pubBob, _ := PubKeyGen(privBob)

	secretAlice, err := GetSharedSecret(privAlice, pubBob)
	if err != nil {
		t.Fatalf("Alice ECDH failed: %v", err)
	}
	secretBob, err := GetSharedSecret(privBob, pubAlice)
	if err != nil {
		t.Fatalf("Bob ECDH failed: %v", err)
	}

	expectedSecret := "77e0510d5042e2f5e9e59c977b81eeed590cf7d20c1c51da451a8eaa9fdc45ff"
	if hex.EncodeToString(secretAlice) != expectedSecret {
		t.Fatalf("Shared secret mismatch: expected %s, got %s", expectedSecret, hex.EncodeToString(secretAlice))
	}
	if hex.EncodeToString(secretAlice) != hex.EncodeToString(secretBob) {
		t.Fatalf("Shared secrets mismatch: %s != %s", hex.EncodeToString(secretAlice), hex.EncodeToString(secretBob))
	}

	plaintext := "Secret message from Alice to Bob! 🔒"
	encText, err := AEADEncrypt(privAlice, pubBob, plaintext, "")
	if err != nil {
		t.Fatalf("AEADEncrypt failed: %v", err)
	}

	decrypted, err := AEADDecrypt(privBob, pubAlice, encText, "")
	if err != nil {
		t.Fatalf("AEADDecrypt failed: %v", err)
	}
	if decrypted != plaintext {
		t.Fatalf("Decrypted plaintext mismatch: expected '%s', got '%s'", plaintext, decrypted)
	}

	// Domain separation check
	if _, err := AEADDecrypt(privBob, pubAlice, encText, NIP59SealAEADDomain); err == nil {
		t.Fatalf("Expected domain mismatch to fail decryption")
	}

	// Tamper rejection check
	tampered := []byte(encText)
	if tampered[len(tampered)-2] == 'A' {
		tampered[len(tampered)-2] = 'B'
	} else {
		tampered[len(tampered)-2] = 'A'
	}
	if _, err := AEADDecrypt(privBob, pubAlice, string(tampered), ""); err == nil {
		t.Fatalf("Expected tampered ciphertext to fail authentication")
	}

	// Legacy NIP-04 ?iv= format rejection
	if _, err := AEADDecrypt(privBob, pubAlice, "dGVzdA==?iv=MTIzNDU2Nzg5MDEyMzQ1Ng==", ""); err == nil {
		t.Fatalf("Expected legacy ?iv= NIP-04 payload to be rejected")
	}
}

func TestNIP59GiftWrap(t *testing.T) {
	privAlice, _ := hex.DecodeString("1111111111111111111111111111111111111111111111111111111111111111")
	pubAlice, _ := PubKeyGen(privAlice)
	pubAliceHex := hex.EncodeToString(pubAlice)

	privBob, _ := hex.DecodeString("2222222222222222222222222222222222222222222222222222222222222222")
	pubBob, _ := PubKeyGen(privBob)
	pubBobHex := hex.EncodeToString(pubBob)

	messageContent := "Hi Bob! This is a secret Gift Wrap with full metadata hiding 🎁"
	giftWrapEv, err := WrapGift(privAlice, pubBob, 14, messageContent, [][]string{{"p", pubBobHex}, {"subject", "Secret subject"}})
	if err != nil {
		t.Fatalf("WrapGift failed: %v", err)
	}

	// Verify that the outer gift wrap has a random throwaway pubkey NOT equal to Alice's pubkey
	if giftWrapEv.PubKey == pubAliceHex {
		t.Fatalf("GiftWrap outer pubkey must be an ephemeral random key, but matched Alice's real pubkey!")
	}
	if giftWrapEv.Kind != 1059 {
		t.Fatalf("Expected GiftWrap kind 1059, got %d", giftWrapEv.Kind)
	}

	// Verify recipient tag
	hasRecipientTag := false
	for _, tag := range giftWrapEv.Tags {
		if len(tag) >= 2 && tag[0] == "p" && tag[1] == pubBobHex {
			hasRecipientTag = true
			break
		}
	}
	if !hasRecipientTag {
		t.Fatalf("GiftWrap missing recipient ['p', bobPubHex] tag")
	}

	// Bob opens and unwraps the gift wrap
	senderPK, rumor, err := UnwrapGift(privBob, giftWrapEv)
	if err != nil {
		t.Fatalf("UnwrapGift failed: %v", err)
	}

	if senderPK != pubAliceHex {
		t.Fatalf("UnwrapGift sender mismatch: expected Alice %s, got %s", pubAliceHex, senderPK)
	}
	if rumor.Content != messageContent {
		t.Fatalf("UnwrapGift content mismatch: expected '%s', got '%s'", messageContent, rumor.Content)
	}
}

func TestNIP59GiftWrapPQ(t *testing.T) {
	privAlice, _ := hex.DecodeString("1111111111111111111111111111111111111111111111111111111111111111")
	pubAlice, _ := PubKeyGen(privAlice)
	pubAliceHex := hex.EncodeToString(pubAlice)

	privBob, _ := hex.DecodeString("2222222222222222222222222222222222222222222222222222222222222222")
	pubBob, _ := PubKeyGen(privBob)
	pubBobHex := hex.EncodeToString(pubBob)

	// Bob generates ML-KEM-768 post-quantum key pair
	bobPQDecapKey, bobPQEncKeyBytes, err := GeneratePQKeyPair()
	if err != nil {
		t.Fatalf("GeneratePQKeyPair failed: %v", err)
	}

	messageContent := "Hi Bob! This is a hybrid post-quantum message (ML-KEM-768 + secp256k1) ⚛️"

	// 1. Alice wraps the gift with Bob's PQ key
	giftWrapEv, err := WrapGiftPQ(privAlice, pubBob, bobPQEncKeyBytes, 14, messageContent, [][]string{
		{"p", pubBobHex},
		{"subject", "Quantum-resistant message"},
	})
	if err != nil {
		t.Fatalf("WrapGiftPQ failed: %v", err)
	}

	// Verify ephemeral outer pubkey
	if giftWrapEv.PubKey == pubAliceHex {
		t.Fatalf("GiftWrap outer pubkey must be throwaway, not Alice's real pubkey")
	}

	// Verify presence of pq_ct tag
	var pqCTTag string
	for _, tag := range giftWrapEv.Tags {
		if len(tag) >= 2 && tag[0] == "pq_ct" {
			pqCTTag = tag[1]
			break
		}
	}
	if pqCTTag == "" {
		t.Fatalf("GiftWrap missing 'pq_ct' tag")
	}
	if len(pqCTTag) != PQCiphertextSize768*2 { // 1088 bytes = 2176 hex chars
		t.Fatalf("Expected pq_ct length %d, got %d", PQCiphertextSize768*2, len(pqCTTag))
	}

	// 2. Bob unwraps with his private decapsulation key
	senderPK, rumor, isPQC, err := UnwrapGiftPQ(privBob, bobPQDecapKey, giftWrapEv)
	if err != nil {
		t.Fatalf("UnwrapGiftPQ failed: %v", err)
	}
	if !isPQC {
		t.Fatalf("Expected isPQC = true")
	}
	if senderPK != pubAliceHex {
		t.Fatalf("Sender mismatch: expected %s, got %s", pubAliceHex, senderPK)
	}
	if rumor.Content != messageContent {
		t.Fatalf("Content mismatch: expected '%s', got '%s'", messageContent, rumor.Content)
	}

	// 3. Negative test: unwrap without decapsulation key fails gracefully
	_, _, _, err = UnwrapGiftPQ(privBob, nil, giftWrapEv)
	if err == nil {
		t.Fatalf("Expected error when unwrapping PQC event without decapsulation key")
	}

	// 4. Test Ephemeral outer kind (Kind 20004)
	ephGiftWrapEv, err := WrapGiftPQWithOuterKind(privAlice, pubBob, bobPQEncKeyBytes, 14, models.KIND_EPHEMERAL_DM, messageContent, [][]string{
		{"p", pubBobHex},
	})
	if err != nil {
		t.Fatalf("WrapGiftPQWithOuterKind failed: %v", err)
	}
	if ephGiftWrapEv.Kind != models.KIND_EPHEMERAL_DM {
		t.Fatalf("Expected kind %d, got %d", models.KIND_EPHEMERAL_DM, ephGiftWrapEv.Kind)
	}

	senderPKEph, rumorEph, isPQCEph, err := UnwrapGiftPQ(privBob, bobPQDecapKey, ephGiftWrapEv)
	if err != nil || !isPQCEph || senderPKEph != pubAliceHex || rumorEph.Content != messageContent {
		t.Fatalf("Failed to unwrap ephemeral PQC gift wrap: %v", err)
	}
}

func TestNIP59TripleHybridPQ2RoundTripAndCompat(t *testing.T) {
	privAlice, _ := hex.DecodeString("1111111111111111111111111111111111111111111111111111111111111111")
	pubAlice, _ := PubKeyGen(privAlice)
	pubAliceHex := hex.EncodeToString(pubAlice)

	privBob, _ := hex.DecodeString("2222222222222222222222222222222222222222222222222222222222222222")
	pubBob, _ := PubKeyGen(privBob)
	pubBobHex := hex.EncodeToString(pubBob)

	bobPQ1Decap, bobPQ1Enc, err := DerivePQKeyPairFromSeed(privBob)
	if err != nil {
		t.Fatalf("DerivePQKeyPairFromSeed failed: %v", err)
	}
	bobPQ2Decap, bobPQ2Enc, err := DerivePQ2KeyPairFromSeed(privBob)
	if err != nil {
		t.Fatalf("DerivePQ2KeyPairFromSeed failed: %v", err)
	}
	defer bobPQ2Decap.Destroy()

	msg := "Triple-hybrid secp256k1 + ML-KEM-768 + HQC-128 message!"

	// 1. v2 <-> v2 round-trip
	evV2, err := WrapGiftPQ2(privAlice, pubBob, bobPQ1Enc, PQ2AlgHQC128V5, bobPQ2Enc, 14, msg, [][]string{
		{"p", pubBobHex},
	})
	if err != nil {
		t.Fatalf("WrapGiftPQ2 failed: %v", err)
	}

	// Verify serialized event fits comfortably under 64 KB Nostr relay limit
	rawJSON, err := json.Marshal(evV2)
	if err != nil {
		t.Fatalf("json.Marshal failed: %v", err)
	}
	if len(rawJSON) >= 64*1024 {
		t.Fatalf("serialized v2 GiftWrap exceeds 64 KB relay limit: %d bytes", len(rawJSON))
	}

	// Verify pq2_ct tag presence
	hasPQ2CT := false
	for _, tag := range evV2.Tags {
		if len(tag) >= 3 && tag[0] == "pq2_ct" && tag[1] == PQ2AlgHQC128V5 && len(tag[2]) > 0 {
			hasPQ2CT = true
		}
	}
	if !hasPQ2CT {
		t.Fatal("v2 GiftWrap missing pq2_ct tag")
	}

	senderPK, rumor, isPQC, err := UnwrapGiftPQ2(privBob, bobPQ1Decap, bobPQ2Decap, evV2)
	if err != nil {
		t.Fatalf("UnwrapGiftPQ2 failed: %v", err)
	}
	if !isPQC || senderPK != pubAliceHex || rumor.Content != msg {
		t.Fatalf("v2 unwrap mismatch: isPQC=%v sender=%s content=%q", isPQC, senderPK, rumor.Content)
	}

	// 2. Downgrade attack: relay strips pq2_ct tag from v2 event -> MUST fail AES-GCM auth
	stripped := *evV2
	stripped.Tags = nil
	for _, tag := range evV2.Tags {
		if len(tag) > 0 && tag[0] == "pq2_ct" {
			continue
		}
		stripped.Tags = append(stripped.Tags, tag)
	}
	if _, _, _, err := UnwrapGiftPQ2(privBob, bobPQ1Decap, bobPQ2Decap, &stripped); err == nil {
		t.Fatal("expected AES-GCM auth failure when pq2_ct is stripped from v2 event")
	}

	// 3. Unknown pq2_alg in pq2_ct -> MUST fail cleanly without panic
	badAlgEv := *evV2
	badAlgEv.Tags = nil
	for _, tag := range evV2.Tags {
		if len(tag) >= 3 && tag[0] == "pq2_ct" {
			badAlgEv.Tags = append(badAlgEv.Tags, []string{"pq2_ct", "unknown-kem-999", tag[2]})
		} else {
			badAlgEv.Tags = append(badAlgEv.Tags, tag)
		}
	}
	if _, _, _, err := UnwrapGiftPQ2(privBob, bobPQ1Decap, bobPQ2Decap, &badAlgEv); err == nil {
		t.Fatal("expected error for unknown pq2_alg")
	}

	// 4. v2 -> v1 fallback when peerPQ2Enc is empty
	evV1Fallback, err := WrapGiftPQ2(privAlice, pubBob, bobPQ1Enc, "", nil, 14, msg, [][]string{{"p", pubBobHex}})
	if err != nil {
		t.Fatalf("WrapGiftPQ2 v1 fallback failed: %v", err)
	}
	// v1 client (UnwrapGiftPQ without HQC key) and v2 client (UnwrapGiftPQ2) must both unwrap it
	if sPK, r, pqc, err := UnwrapGiftPQ(privBob, bobPQ1Decap, evV1Fallback); err != nil || !pqc || sPK != pubAliceHex || r.Content != msg {
		t.Fatalf("v1 client failed to unwrap v2 fallback event: %v", err)
	}
	if sPK, r, pqc, err := UnwrapGiftPQ2(privBob, bobPQ1Decap, bobPQ2Decap, evV1Fallback); err != nil || !pqc || sPK != pubAliceHex || r.Content != msg {
		t.Fatalf("v2 client failed to unwrap v1 event: %v", err)
	}
}



