package crypto

import (
	"bytes"
	"crypto/rand"
	"testing"
)

func TestHybridSignAndVerify(t *testing.T) {
	priv, pub, err := GenerateHybridKeyPair()
	if err != nil {
		t.Fatalf("GenerateHybridKeyPair failed: %v", err)
	}
	if priv == nil || pub == nil {
		t.Fatal("generated nil keypair")
	}

	msg := []byte("Nostr GoldED Release v1.0.11 manifest verification test")

	sig, err := SignHybrid(priv, msg)
	if err != nil {
		t.Fatalf("SignHybrid failed: %v", err)
	}

	if len(sig.Ed25519Sig) != Ed25519SignatureSize {
		t.Fatalf("expected ed25519 sig size %d, got %d", Ed25519SignatureSize, len(sig.Ed25519Sig))
	}
	if len(sig.MLDSASig) != MLDSA65SignatureSize {
		t.Fatalf("expected mldsa65 sig size %d, got %d", MLDSA65SignatureSize, len(sig.MLDSASig))
	}

	// 1. Valid signature must verify
	if !VerifyHybrid(pub, msg, sig) {
		t.Fatal("VerifyHybrid returned false for valid signature")
	}

	// 2. Corrupted message must fail
	corruptedMsg := []byte("Nostr GoldED Release v1.0.11 manifest verification test!")
	if VerifyHybrid(pub, corruptedMsg, sig) {
		t.Fatal("VerifyHybrid returned true for corrupted message")
	}

	// 3. Corrupted Ed25519 signature must fail
	badEdSig := &HybridSignature{
		Ed25519Sig: append([]byte(nil), sig.Ed25519Sig...),
		MLDSASig:   append([]byte(nil), sig.MLDSASig...),
	}
	badEdSig.Ed25519Sig[0] ^= 0xFF
	if VerifyHybrid(pub, msg, badEdSig) {
		t.Fatal("VerifyHybrid returned true when Ed25519 signature is corrupted")
	}

	// 4. Corrupted ML-DSA-65 signature must fail
	badMLSig := &HybridSignature{
		Ed25519Sig: append([]byte(nil), sig.Ed25519Sig...),
		MLDSASig:   append([]byte(nil), sig.MLDSASig...),
	}
	badMLSig.MLDSASig[10] ^= 0xFF
	if VerifyHybrid(pub, msg, badMLSig) {
		t.Fatal("VerifyHybrid returned true when ML-DSA-65 signature is corrupted")
	}

	// 5. Different public key must fail
	_, otherPub, err := GenerateHybridKeyPair()
	if err != nil {
		t.Fatalf("GenerateHybridKeyPair 2 failed: %v", err)
	}
	if VerifyHybrid(otherPub, msg, sig) {
		t.Fatal("VerifyHybrid returned true for wrong public key")
	}
}

func TestHybridDeterministicSeedDerivation(t *testing.T) {
	seed := make([]byte, HybridSeedSize)
	for i := range seed {
		seed[i] = byte(i * 3)
	}

	priv1, pub1, err := NewHybridKeyPairFromSeed(seed)
	if err != nil {
		t.Fatalf("NewHybridKeyPairFromSeed 1 failed: %v", err)
	}

	priv2, pub2, err := NewHybridKeyPairFromSeed(seed)
	if err != nil {
		t.Fatalf("NewHybridKeyPairFromSeed 2 failed: %v", err)
	}

	if !bytes.Equal(priv1.Seed(), priv2.Seed()) {
		t.Fatal("seeds do not match")
	}
	if !bytes.Equal(pub1.Bytes(), pub2.Bytes()) {
		t.Fatal("derived public keys do not match")
	}
	if pub1.Ed25519Hex() != pub2.Ed25519Hex() {
		t.Fatal("ed25519 hex does not match")
	}
	if pub1.MLDSAHex() != pub2.MLDSAHex() {
		t.Fatal("mldsa hex does not match")
	}

	msg := []byte("Deterministic test message")
	sig1, err := SignHybrid(priv1, msg)
	if err != nil {
		t.Fatalf("SignHybrid priv1 failed: %v", err)
	}

	if !VerifyHybrid(pub2, msg, sig1) {
		t.Fatal("signature from priv1 failed to verify against pub2")
	}
}

func TestHybridKeyAndSigSerialization(t *testing.T) {
	priv, pub, err := GenerateHybridKeyPair()
	if err != nil {
		t.Fatalf("GenerateHybridKeyPair failed: %v", err)
	}

	edHex := pub.Ed25519Hex()
	mldsaHex := pub.MLDSAHex()

	parsedPub, err := ParseHybridPublicKeyHex(edHex, mldsaHex)
	if err != nil {
		t.Fatalf("ParseHybridPublicKeyHex failed: %v", err)
	}

	if !bytes.Equal(pub.Bytes(), parsedPub.Bytes()) {
		t.Fatal("parsed public key bytes do not match original")
	}

	msg := []byte("Serialization test")
	sig, err := SignHybrid(priv, msg)
	if err != nil {
		t.Fatalf("SignHybrid failed: %v", err)
	}

	parsedSig, err := ParseHybridSignatureHex(sig.Ed25519Hex(), sig.MLDSAHex())
	if err != nil {
		t.Fatalf("ParseHybridSignatureHex failed: %v", err)
	}

	if !VerifyHybrid(parsedPub, msg, parsedSig) {
		t.Fatal("VerifyHybrid failed on deserialized key and signature")
	}
}

func TestDeriveHybridKeyPairFromMasterKey(t *testing.T) {
	master := []byte("super-secret-master-seed-or-nsec")
	priv1, pub1, err := DeriveHybridKeyPairFromMasterKey(master, "test-suite-v1")
	if err != nil {
		t.Fatalf("DeriveHybridKeyPairFromMasterKey failed: %v", err)
	}
	_, pub2, err := DeriveHybridKeyPairFromMasterKey(master, "test-suite-v1")
	if err != nil {
		t.Fatalf("DeriveHybridKeyPairFromMasterKey 2 failed: %v", err)
	}

	if !bytes.Equal(pub1.Bytes(), pub2.Bytes()) {
		t.Fatal("master key derivation produced different public keys")
	}

	msg := []byte("Master key derived signature test")
	sig, err := SignHybrid(priv1, msg)
	if err != nil {
		t.Fatalf("SignHybrid failed: %v", err)
	}
	if !VerifyHybrid(pub2, msg, sig) {
		t.Fatal("signature verification failed")
	}
}

func BenchmarkHybridSign(b *testing.B) {
	priv, _, _ := GenerateHybridKeyPair()
	msg := make([]byte, 256)
	rand.Read(msg)

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, _ = SignHybrid(priv, msg)
	}
}

func BenchmarkHybridVerify(b *testing.B) {
	priv, pub, _ := GenerateHybridKeyPair()
	msg := make([]byte, 256)
	rand.Read(msg)
	sig, _ := SignHybrid(priv, msg)

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = VerifyHybrid(pub, msg, sig)
	}
}
