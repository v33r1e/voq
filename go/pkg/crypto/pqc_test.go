package crypto

import (
	"bytes"
	"crypto/rand"
	"testing"
)

func TestPQCKEM_RoundTrip(t *testing.T) {
	// 1. Bob generates ML-KEM-768 key pair
	bobDK, bobEKBytes, err := GeneratePQKeyPair()
	if err != nil {
		t.Fatalf("GeneratePQKeyPair failed: %v", err)
	}
	if len(bobEKBytes) != PQEncapsulationKeySize768 {
		t.Fatalf("Expected EK size %d, got %d", PQEncapsulationKeySize768, len(bobEKBytes))
	}

	// 2. Alice encapsulates a shared secret against Bob's public EK
	aliceSharedSecret, ciphertext, err := EncapsulatePQ(bobEKBytes)
	if err != nil {
		t.Fatalf("EncapsulatePQ failed: %v", err)
	}
	if len(ciphertext) != PQCiphertextSize768 {
		t.Fatalf("Expected ciphertext size %d, got %d", PQCiphertextSize768, len(ciphertext))
	}
	if len(aliceSharedSecret) != PQSharedKeySize {
		t.Fatalf("Expected shared secret size %d, got %d", PQSharedKeySize, len(aliceSharedSecret))
	}

	// 3. Bob decapsulates the shared secret using his private DK
	bobSharedSecret, err := DecapsulatePQ(bobDK, ciphertext)
	if err != nil {
		t.Fatalf("DecapsulatePQ failed: %v", err)
	}

	// 4. Verify Alice and Bob derived the exact same shared secret
	if !bytes.Equal(aliceSharedSecret, bobSharedSecret) {
		t.Fatalf("Shared secrets do not match!\nAlice: %x\nBob:   %x", aliceSharedSecret, bobSharedSecret)
	}
}

func TestDerivePQKeyPairFromSeed(t *testing.T) {
	masterKey := []byte("0123456789abcdef0123456789abcdef") // 32-byte simulated nsec

	dk1, ekBytes1, err := DerivePQKeyPairFromSeed(masterKey)
	if err != nil {
		t.Fatalf("DerivePQKeyPairFromSeed failed: %v", err)
	}
	dk2, ekBytes2, err := DerivePQKeyPairFromSeed(masterKey)
	if err != nil {
		t.Fatalf("DerivePQKeyPairFromSeed failed: %v", err)
	}

	// Verify deterministic reproducibility
	if !bytes.Equal(ekBytes1, ekBytes2) {
		t.Fatalf("Derived encapsulation keys do not match across calls with same master key!")
	}
	if !bytes.Equal(dk1.Bytes(), dk2.Bytes()) {
		t.Fatalf("Derived decapsulation keys do not match across calls with same master key!")
	}

	// Verify encryption & decryption works with derived keys
	ss, ct, err := EncapsulatePQ(ekBytes1)
	if err != nil {
		t.Fatalf("EncapsulatePQ failed: %v", err)
	}
	decappedSS, err := DecapsulatePQ(dk1, ct)
	if err != nil {
		t.Fatalf("DecapsulatePQ failed: %v", err)
	}
	if !bytes.Equal(ss, decappedSS) {
		t.Fatalf("Derived key decapsulation mismatch: %x != %x", ss, decappedSS)
	}
}

func TestPQCKEM_TamperedCiphertext(t *testing.T) {
	bobDK, bobEKBytes, err := GeneratePQKeyPair()
	if err != nil {
		t.Fatalf("GeneratePQKeyPair failed: %v", err)
	}

	aliceSharedSecret, ciphertext, err := EncapsulatePQ(bobEKBytes)
	if err != nil {
		t.Fatalf("EncapsulatePQ failed: %v", err)
	}

	// Tamper with one byte in the ciphertext
	tamperedCT := make([]byte, len(ciphertext))
	copy(tamperedCT, ciphertext)
	tamperedCT[42] ^= 0xFF

	// In ML-KEM (Fujisaki-Okamoto transform), decapsulating tampered ciphertext
	// either returns an error or produces a pseudorandom distinct key (implicit rejection).
	bobSharedSecret, err := DecapsulatePQ(bobDK, tamperedCT)
	if err == nil && bytes.Equal(aliceSharedSecret, bobSharedSecret) {
		t.Fatalf("Security failure: Tampered ciphertext produced the same shared secret!")
	}
}

func TestPQCKEM_InvalidSizes(t *testing.T) {
	// Test short EK
	_, _, err := EncapsulatePQ([]byte("too-short"))
	if err == nil {
		t.Fatalf("Expected error for short EK")
	}

	bobDK, _, _ := GeneratePQKeyPair()
	// Test short ciphertext
	_, err = DecapsulatePQ(bobDK, []byte("short-ct"))
	if err == nil {
		t.Fatalf("Expected error for short ciphertext")
	}
	// Test nil DK
	_, err = DecapsulatePQ(nil, make([]byte, PQCiphertextSize768))
	if err == nil {
		t.Fatalf("Expected error for nil DK")
	}
}

func TestDeriveHybridSecret(t *testing.T) {
	classicSecret := make([]byte, 32)
	pqSecret := make([]byte, 32)
	rand.Read(classicSecret)
	rand.Read(pqSecret)

	key1, err := DeriveHybridSecret(classicSecret, pqSecret, nil, "test-info")
	if err != nil {
		t.Fatalf("DeriveHybridSecret failed: %v", err)
	}
	if len(key1) != 32 {
		t.Fatalf("Expected 32-byte key, got %d", len(key1))
	}

	// Determinism test
	key2, _ := DeriveHybridSecret(classicSecret, pqSecret, nil, "test-info")
	if !bytes.Equal(key1, key2) {
		t.Fatalf("DeriveHybridSecret is not deterministic!")
	}

	// Changing classical secret changes derived key
	otherClassic := make([]byte, 32)
	copy(otherClassic, classicSecret)
	otherClassic[0] ^= 0x01
	keyOtherClassic, _ := DeriveHybridSecret(otherClassic, pqSecret, nil, "test-info")
	if bytes.Equal(key1, keyOtherClassic) {
		t.Fatalf("Key did not change when classical secret changed!")
	}

	// Changing PQ secret changes derived key
	otherPQ := make([]byte, 32)
	copy(otherPQ, pqSecret)
	otherPQ[0] ^= 0x01
	keyOtherPQ, _ := DeriveHybridSecret(classicSecret, otherPQ, nil, "test-info")
	if bytes.Equal(key1, keyOtherPQ) {
		t.Fatalf("Key did not change when PQ secret changed!")
	}
}

func BenchmarkPQCKEM_KeyGen(b *testing.B) {
	for i := 0; i < b.N; i++ {
		_, _, _ = GeneratePQKeyPair()
	}
}

func BenchmarkPQCKEM_Encapsulate(b *testing.B) {
	_, ekBytes, _ := GeneratePQKeyPair()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, _, _ = EncapsulatePQ(ekBytes)
	}
}

func BenchmarkPQCKEM_Decapsulate(b *testing.B) {
	dk, ekBytes, _ := GeneratePQKeyPair()
	_, ct, _ := EncapsulatePQ(ekBytes)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, _ = DecapsulatePQ(dk, ct)
	}
}
