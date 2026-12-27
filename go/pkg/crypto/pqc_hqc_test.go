package crypto

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"testing"

	hqc "github.com/shurlinet/go-hqc"
)

func TestHQC128DeterministicDerivationAndRoundTrip(t *testing.T) {
	masterKey := bytes.Repeat([]byte{0x42}, 32)

	dk1, ek1, err := DerivePQ2KeyPairFromSeed(masterKey)
	if err != nil {
		t.Fatalf("DerivePQ2KeyPairFromSeed failed: %v", err)
	}
	defer dk1.Destroy()

	dk2, ek2, err := DerivePQ2KeyPairFromSeed(masterKey)
	if err != nil {
		t.Fatalf("second DerivePQ2KeyPairFromSeed failed: %v", err)
	}
	defer dk2.Destroy()

	if len(ek1) != PQ2EncapsulationKeySize128 {
		t.Fatalf("unexpected ek size: got %d, want %d", len(ek1), PQ2EncapsulationKeySize128)
	}
	if !bytes.Equal(ek1, ek2) {
		t.Fatal("deterministic HQC-128 derivation produced different public keys")
	}
	if !bytes.Equal(dk1.Seed(), dk2.Seed()) {
		t.Fatal("deterministic HQC-128 derivation produced different seeds")
	}

	// Empty master key must fail.
	if _, _, err := DerivePQ2KeyPairFromSeed(nil); err == nil {
		t.Fatal("expected error for empty master private key")
	}

	// Encapsulate / Decapsulate round-trip.
	ssEnc, ct, err := EncapsulatePQ2(PQ2AlgHQC128V5, ek1)
	if err != nil {
		t.Fatalf("EncapsulatePQ2 failed: %v", err)
	}
	if len(ct) != PQ2CiphertextSize128 {
		t.Fatalf("unexpected ct size: got %d, want %d", len(ct), PQ2CiphertextSize128)
	}
	if len(ssEnc) != PQ2SharedKeySize128 {
		t.Fatalf("unexpected shared secret size: got %d, want %d", len(ssEnc), PQ2SharedKeySize128)
	}

	ssDec, err := DecapsulatePQ2(dk2, PQ2AlgHQC128V5, ct)
	if err != nil {
		t.Fatalf("DecapsulatePQ2 failed: %v", err)
	}
	if !bytes.Equal(ssEnc, ssDec) {
		t.Fatal("encapsulated and decapsulated HQC-128 shared secrets do not match")
	}

	// Base64 helpers round-trip.
	ekB64 := EncodePQ2Base64(ek1)
	decodedEK, err := DecodePQ2KeyBase64(PQ2AlgHQC128V5, ekB64)
	if err != nil || !bytes.Equal(decodedEK, ek1) {
		t.Fatalf("DecodePQ2KeyBase64 failed: %v", err)
	}
	ctB64 := EncodePQ2Base64(ct)
	decodedCT, err := DecodePQ2CiphertextBase64(PQ2AlgHQC128V5, ctB64)
	if err != nil || !bytes.Equal(decodedCT, ct) {
		t.Fatalf("DecodePQ2CiphertextBase64 failed: %v", err)
	}
}

func TestHQC128ValidationErrors(t *testing.T) {
	dk, ek, err := GeneratePQ2KeyPair()
	if err != nil {
		t.Fatalf("GeneratePQ2KeyPair failed: %v", err)
	}
	defer dk.Destroy()

	if _, _, err := EncapsulatePQ2("unknown-alg", ek); err == nil {
		t.Fatal("expected error for unsupported alg on EncapsulatePQ2")
	}
	if _, _, err := EncapsulatePQ2(PQ2AlgHQC128V5, ek[:10]); err == nil {
		t.Fatal("expected error for truncated ek on EncapsulatePQ2")
	}
	if _, err := DecapsulatePQ2(nil, PQ2AlgHQC128V5, make([]byte, PQ2CiphertextSize128)); err == nil {
		t.Fatal("expected error for nil dk")
	}
	if _, err := DecapsulatePQ2(dk, "bad-alg", make([]byte, PQ2CiphertextSize128)); err == nil {
		t.Fatal("expected error for unsupported alg on DecapsulatePQ2")
	}
	if _, err := DecapsulatePQ2(dk, PQ2AlgHQC128V5, make([]byte, 16)); err == nil {
		t.Fatal("expected error for wrong ct size")
	}
	if _, err := DecodePQ2KeyBase64("bad", "AAAA"); err == nil {
		t.Fatal("expected error for unsupported alg in DecodePQ2KeyBase64")
	}
	if _, err := DecodePQ2KeyBase64(PQ2AlgHQC128V5, "!!!not-base64!!!"); err == nil {
		t.Fatal("expected error for invalid base64 in DecodePQ2KeyBase64")
	}
	if _, err := DecodePQ2CiphertextBase64(PQ2AlgHQC128V5, EncodePQ2Base64([]byte("short"))); err == nil {
		t.Fatal("expected error for short ct in DecodePQ2CiphertextBase64")
	}
}

func TestHQC128DeterministicKATVector(t *testing.T) {
	if got := hqc.Version(); got != "v5.0.0" {
		t.Fatalf("expected HQC spec version v5.0.0, got %q", got)
	}

	// Deterministic seed and encapsulation entropy verify reproducible HQC-128 v5.0.0 behavior.
	seed := make([]byte, PQ2SeedSize128)
	for i := range seed {
		seed[i] = byte(i)
	}
	entropy := make([]byte, 32)
	for i := range entropy {
		entropy[i] = byte(0xA0 + i)
	}

	dk, err := hqc.NewDecapsulationKey128(seed)
	if err != nil {
		t.Fatalf("NewDecapsulationKey128 failed: %v", err)
	}
	defer dk.Destroy()

	ek := dk.EncapsulationKey()
	ss1, ct1 := ek.EncapsulateWithEntropy(bytes.NewReader(entropy))
	ss2, ct2 := ek.EncapsulateWithEntropy(bytes.NewReader(entropy))

	if !bytes.Equal(ct1, ct2) || !bytes.Equal(ss1, ss2) {
		t.Fatal("EncapsulateWithEntropy is not deterministic")
	}

	recovered, err := dk.Decapsulate(ct1)
	if err != nil {
		t.Fatalf("Decapsulate failed: %v", err)
	}
	if !bytes.Equal(ss1, recovered) {
		t.Fatalf("KAT decapsulation mismatch: got %x, want %x", recovered, ss1)
	}

	// Tampering a single bit in ciphertext must trigger FO implicit rejection (different shared secret).
	tampered := append([]byte(nil), ct1...)
	tampered[0] ^= 0x01
	rejectedSS, err := dk.Decapsulate(tampered)
	if err != nil {
		t.Fatalf("implicit rejection should return pseudorandom secret without error, got: %v", err)
	}
	if bytes.Equal(rejectedSS, ss1) {
		t.Fatal("tampered ciphertext must not recover the original shared secret")
	}

	// Pin SHA-256 digest of public key & shared secret so any silent upstream drift is caught immediately.
	ekSum := sha256.Sum256(ek.Bytes())
	ssSum := sha256.Sum256(ss1)
	const wantEKSum = "738adcf8a7e8783c87f672d4bd6bf58054180c4ce6569eca2f73adb01982593d"
	const wantSSSum = "3d20b229cf49b7cd1a29249ba2902e319c7cc9913aa158161aa779c6a681ef23"
	if got := hex.EncodeToString(ekSum[:]); got != wantEKSum {
		t.Fatalf("HQC-128 v5.0.0 KAT ek_sha256 drift: got %s, want %s", got, wantEKSum)
	}
	if got := hex.EncodeToString(ssSum[:]); got != wantSSSum {
		t.Fatalf("HQC-128 v5.0.0 KAT ss_sha256 drift: got %s, want %s", got, wantSSSum)
	}
}

func TestDeriveTripleHybridSecretTranscriptBinding(t *testing.T) {
	classic := bytes.Repeat([]byte{0x11}, 32)
	pq1 := bytes.Repeat([]byte{0x22}, 32)
	pq2 := bytes.Repeat([]byte{0x33}, 32)
	ct1 := bytes.Repeat([]byte{0x44}, 64)
	ct2 := bytes.Repeat([]byte{0x55}, 64)

	k1, err := DeriveTripleHybridSecret(classic, pq1, pq2, ct1, ct2, nil, DefaultTripleHybridInfo)
	if err != nil {
		t.Fatalf("DeriveTripleHybridSecret failed: %v", err)
	}
	k2, err := DeriveTripleHybridSecret(classic, pq1, pq2, ct1, ct2, nil, DefaultTripleHybridInfo)
	if err != nil {
		t.Fatalf("DeriveTripleHybridSecret repeat failed: %v", err)
	}
	if !bytes.Equal(k1, k2) {
		t.Fatal("DeriveTripleHybridSecret not deterministic")
	}

	// Changing ct2 must change the derived key (transcript binding).
	ct2Alt := append([]byte(nil), ct2...)
	ct2Alt[0] ^= 0xFF
	kAlt, err := DeriveTripleHybridSecret(classic, pq1, pq2, ct1, ct2Alt, nil, DefaultTripleHybridInfo)
	if err != nil {
		t.Fatalf("DeriveTripleHybridSecret alt failed: %v", err)
	}
	if bytes.Equal(k1, kAlt) {
		t.Fatal("changing ct2 must alter derived triple-hybrid key")
	}

	// Changing pq2 secret must change the derived key.
	pq2Alt := bytes.Repeat([]byte{0x99}, 32)
	kPQ2Alt, err := DeriveTripleHybridSecret(classic, pq1, pq2Alt, ct1, ct2, nil, DefaultTripleHybridInfo)
	if err != nil {
		t.Fatalf("DeriveTripleHybridSecret pq2Alt failed: %v", err)
	}
	if bytes.Equal(k1, kPQ2Alt) {
		t.Fatal("changing pq2Secret must alter derived triple-hybrid key")
	}
}

func FuzzDecapsulatePQ2(f *testing.F) {
	dk, ek, err := GeneratePQ2KeyPair()
	if err != nil {
		f.Fatalf("GeneratePQ2KeyPair failed: %v", err)
	}
	defer dk.Destroy()

	_, validCT, err := EncapsulatePQ2(PQ2AlgHQC128V5, ek)
	if err != nil {
		f.Fatalf("EncapsulatePQ2 failed: %v", err)
	}
	f.Add(validCT)
	f.Add([]byte{})
	f.Add(make([]byte, PQ2CiphertextSize128))

	f.Fuzz(func(t *testing.T, data []byte) {
		_, _ = DecapsulatePQ2(dk, PQ2AlgHQC128V5, data)
	})
}

func FuzzParsePQ2Key(f *testing.F) {
	_, ek, err := GeneratePQ2KeyPair()
	if err != nil {
		f.Fatalf("GeneratePQ2KeyPair failed: %v", err)
	}
	f.Add(PQ2AlgHQC128V5, EncodePQ2Base64(ek))
	f.Add("unknown", "AAAA")
	f.Add(PQ2AlgHQC128V5, "!!!invalid!!!")

	f.Fuzz(func(t *testing.T, alg, b64 string) {
		raw, err := DecodePQ2KeyBase64(alg, b64)
		if err == nil {
			_, _, _ = EncapsulatePQ2(alg, raw)
		}
	})
}
