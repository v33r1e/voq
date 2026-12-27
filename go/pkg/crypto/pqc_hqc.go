package crypto

import (
	"crypto/hkdf"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"

	hqc "github.com/shurlinet/go-hqc"
)

const (
	// PQ2AlgHQC128V5 identifies HQC-128 per NIST Round 4 / v5.0.0 specification.
	PQ2AlgHQC128V5 = "hqc128-v5"

	// PQ2EncapsulationKeySize128 is the byte size of an HQC-128 public encapsulation key (2241 bytes).
	PQ2EncapsulationKeySize128 = hqc.PublicKeySize128
	// PQ2CiphertextSize128 is the byte size of an HQC-128 ciphertext (4433 bytes).
	PQ2CiphertextSize128 = hqc.CiphertextSize128
	// PQ2SharedKeySize128 is the byte size of an HQC-128 shared secret (32 bytes).
	PQ2SharedKeySize128 = hqc.SharedSecretSize128
	// PQ2SeedSize128 is the byte size of an HQC-128 deterministic key generation seed (32 bytes).
	PQ2SeedSize128 = hqc.SeedSize128

	// DefaultTripleHybridInfo is the default domain separation tag for triple-hybrid HKDF derivation.
	DefaultTripleHybridInfo = "nostr-golded-triple-pqc-v2|hqc128-v5"
)

// PQ2DecapsulationKey aliases the HQC-128 decapsulation key type.
type PQ2DecapsulationKey = hqc.DecapsulationKey128

// IsSupportedPQ2Alg returns true if alg is in the supported secondary PQ KEM whitelist.
func IsSupportedPQ2Alg(alg string) bool {
	return strings.TrimSpace(alg) == PQ2AlgHQC128V5
}

// GeneratePQ2KeyPair generates a fresh random HQC-128 key pair.
// Returns (decapsulationKey, publicEncapsulationKeyBytes, error).
func GeneratePQ2KeyPair() (*PQ2DecapsulationKey, []byte, error) {
	dk, err := hqc.GenerateKey128()
	if err != nil {
		return nil, nil, err
	}
	return dk, dk.EncapsulationKey().Bytes(), nil
}

// NewPQ2DecapsulationKeyFromSeed reconstructs an HQC-128 key pair from a 32-byte seed.
func NewPQ2DecapsulationKeyFromSeed(seed []byte) (*PQ2DecapsulationKey, []byte, error) {
	if len(seed) != PQ2SeedSize128 {
		return nil, nil, fmt.Errorf("invalid HQC-128 seed size: got %d, want %d", len(seed), PQ2SeedSize128)
	}
	dk, err := hqc.NewDecapsulationKey128(seed)
	if err != nil {
		return nil, nil, err
	}
	return dk, dk.EncapsulationKey().Bytes(), nil
}

// DerivePQ2KeyPairFromSeed deterministically derives a static HQC-128 key pair from the
// user's master private key (e.g. secp256k1 nsec) via HKDF-SHA256 with a dedicated domain tag.
func DerivePQ2KeyPairFromSeed(masterPrivKey []byte) (*PQ2DecapsulationKey, []byte, error) {
	if len(masterPrivKey) == 0 {
		return nil, nil, errors.New("master private key cannot be empty")
	}
	seed, err := hkdf.Key(sha256.New, masterPrivKey, nil, "nostr-golded-hqc128-seed-v1", PQ2SeedSize128)
	if err != nil {
		return nil, nil, err
	}
	defer hqc.ZeroBytes(seed)
	return NewPQ2DecapsulationKeyFromSeed(seed)
}

// EncapsulatePQ2 encapsulates a 32-byte shared secret against a recipient's HQC-128 public key.
// Returns (sharedSecret, ciphertext, error).
func EncapsulatePQ2(alg string, encapKeyBytes []byte) ([]byte, []byte, error) {
	if !IsSupportedPQ2Alg(alg) {
		return nil, nil, fmt.Errorf("unsupported pq2 algorithm: %q", alg)
	}
	if len(encapKeyBytes) != PQ2EncapsulationKeySize128 {
		return nil, nil, fmt.Errorf("invalid HQC-128 encapsulation key size: got %d, want %d", len(encapKeyBytes), PQ2EncapsulationKeySize128)
	}
	ek, err := hqc.ParseEncapsulationKey128(encapKeyBytes)
	if err != nil {
		return nil, nil, err
	}
	ss, ct := ek.Encapsulate()
	return ss, ct, nil
}

// DecapsulatePQ2 decapsulates the 32-byte shared secret using the recipient's HQC-128 decapsulation key.
func DecapsulatePQ2(dk *PQ2DecapsulationKey, alg string, ciphertext []byte) ([]byte, error) {
	if dk == nil {
		return nil, errors.New("HQC-128 decapsulation key is nil")
	}
	if !IsSupportedPQ2Alg(alg) {
		return nil, fmt.Errorf("unsupported pq2 algorithm: %q", alg)
	}
	if len(ciphertext) != PQ2CiphertextSize128 {
		return nil, fmt.Errorf("invalid HQC-128 ciphertext size: got %d, want %d", len(ciphertext), PQ2CiphertextSize128)
	}
	return dk.Decapsulate(ciphertext)
}

// EncodePQ2Base64 encodes raw PQ2 key/ciphertext bytes using standard base64.
func EncodePQ2Base64(data []byte) string {
	if len(data) == 0 {
		return ""
	}
	return base64.StdEncoding.EncodeToString(data)
}

// DecodePQ2KeyBase64 validates algorithm, base64 encoding, and exact byte length for a PQ2 public key.
func DecodePQ2KeyBase64(alg, b64 string) ([]byte, error) {
	if !IsSupportedPQ2Alg(alg) {
		return nil, fmt.Errorf("unsupported pq2 algorithm: %q", alg)
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(b64))
	if err != nil {
		return nil, fmt.Errorf("invalid pq2 key base64: %w", err)
	}
	if len(raw) != PQ2EncapsulationKeySize128 {
		return nil, fmt.Errorf("invalid HQC-128 encapsulation key size: got %d, want %d", len(raw), PQ2EncapsulationKeySize128)
	}
	return raw, nil
}

// DecodePQ2CiphertextBase64 validates algorithm, base64 encoding, and exact byte length for a PQ2 ciphertext.
func DecodePQ2CiphertextBase64(alg, b64 string) ([]byte, error) {
	if !IsSupportedPQ2Alg(alg) {
		return nil, fmt.Errorf("unsupported pq2 algorithm: %q", alg)
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(b64))
	if err != nil {
		return nil, fmt.Errorf("invalid pq2 ciphertext base64: %w", err)
	}
	if len(raw) != PQ2CiphertextSize128 {
		return nil, fmt.Errorf("invalid HQC-128 ciphertext size: got %d, want %d", len(raw), PQ2CiphertextSize128)
	}
	return raw, nil
}

// DeriveTripleHybridSecret combines classical ECDH, ML-KEM-768, and HQC-128 shared secrets
// using HKDF-SHA256 with transcript binding over SHA-256(ct1 || ct2) into a 32-byte symmetric key.
// An adversary must break ALL THREE primitives simultaneously to compromise the derived key.
func DeriveTripleHybridSecret(classicSecret, pq1Secret, pq2Secret, ct1, ct2, salt []byte, info string) ([]byte, error) {
	if len(classicSecret) == 0 {
		return nil, errors.New("classic secret cannot be empty")
	}
	if len(pq1Secret) == 0 {
		return nil, errors.New("primary post-quantum secret cannot be empty")
	}
	if len(pq2Secret) == 0 {
		return nil, errors.New("secondary post-quantum secret cannot be empty")
	}

	ikm := make([]byte, 0, len(classicSecret)+len(pq1Secret)+len(pq2Secret))
	ikm = append(ikm, classicSecret...)
	ikm = append(ikm, pq1Secret...)
	ikm = append(ikm, pq2Secret...)
	defer hqc.ZeroBytes(ikm)

	// Bind caller salt and ciphertexts into the HKDF salt (transcript binding).
	h := sha256.New()
	if len(salt) > 0 {
		h.Write(salt)
	}
	if len(ct1) > 0 {
		h.Write(ct1)
	}
	if len(ct2) > 0 {
		h.Write(ct2)
	}
	boundSalt := h.Sum(nil)

	if info == "" {
		info = DefaultTripleHybridInfo
	}
	return hkdf.Key(sha256.New, ikm, boundSalt, info, 32)
}
