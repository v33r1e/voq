package crypto

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/mlkem"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"io"
)

const (
	// PQEncapsulationKeySize768 defines the byte size of an ML-KEM-768 public encapsulation key (1184 bytes).
	PQEncapsulationKeySize768 = mlkem.EncapsulationKeySize768
	// PQCiphertextSize768 defines the byte size of an ML-KEM-768 encapsulated ciphertext (1088 bytes).
	PQCiphertextSize768 = mlkem.CiphertextSize768
	// PQSharedKeySize defines the byte size of the encapsulated shared secret (32 bytes).
	PQSharedKeySize = mlkem.SharedKeySize
	// DefaultHybridInfo is the default context domain separation tag for HKDF key derivation.
	DefaultHybridInfo = "nostr-golded-hybrid-pqc-v1"
)

// GeneratePQKeyPair generates a fresh ML-KEM-768 key pair (FIPS 203).
// It returns the private DecapsulationKey768 and the public EncapsulationKey bytes (1184 bytes).
func GeneratePQKeyPair() (*mlkem.DecapsulationKey768, []byte, error) {
	dk, err := mlkem.GenerateKey768()
	if err != nil {
		return nil, nil, err
	}
	return dk, dk.EncapsulationKey().Bytes(), nil
}

// DerivePQKeyPairFromSeed deterministically expands an ML-KEM-768 key pair from a master
// private key (e.g. secp256k1 nsec/privkey) using HKDF-SHA256. This allows users to retain full PQC
// capabilities without requiring separate key files or breaking existing backup seeds.
func DerivePQKeyPairFromSeed(masterPrivKey []byte) (*mlkem.DecapsulationKey768, []byte, error) {
	if len(masterPrivKey) == 0 {
		return nil, nil, errors.New("master private key cannot be empty")
	}
	seed, err := hkdf.Key(sha256.New, masterPrivKey, nil, "nostr-golded-mlkem768-seed-v1", 64)
	if err != nil {
		return nil, nil, err
	}
	dk, err := mlkem.NewDecapsulationKey768(seed)
	if err != nil {
		return nil, nil, err
	}
	return dk, dk.EncapsulationKey().Bytes(), nil
}

// EncapsulatePQ encapsulates a 32-byte shared secret against the recipient's ML-KEM-768 public encapsulation key.
// Returns (sharedSecret, ciphertext, error).
func EncapsulatePQ(encapKeyBytes []byte) ([]byte, []byte, error) {
	if len(encapKeyBytes) != mlkem.EncapsulationKeySize768 {
		return nil, nil, errors.New("invalid ML-KEM-768 encapsulation key size")
	}
	ek, err := mlkem.NewEncapsulationKey768(encapKeyBytes)
	if err != nil {
		return nil, nil, err
	}
	sharedSecret, ciphertext := ek.Encapsulate()
	return sharedSecret, ciphertext, nil
}

// DecapsulatePQ decapsulates the shared secret using the recipient's ML-KEM-768 decapsulation key and ciphertext.
func DecapsulatePQ(dk *mlkem.DecapsulationKey768, ciphertext []byte) ([]byte, error) {
	if dk == nil {
		return nil, errors.New("decapsulation key is nil")
	}
	if len(ciphertext) != mlkem.CiphertextSize768 {
		return nil, errors.New("invalid ML-KEM-768 ciphertext size")
	}
	return dk.Decapsulate(ciphertext)
}

// DeriveHybridSecret combines a classical shared secret (e.g. secp256k1 ECDH) and a post-quantum
// ML-KEM shared secret using HKDF-SHA256 into a high-entropy 32-byte symmetric key.
// This guarantees that an adversary must break BOTH secp256k1 AND ML-KEM-768 to compromise the key.
func DeriveHybridSecret(classicSecret, pqSecret []byte, salt []byte, info string) ([]byte, error) {
	if len(classicSecret) == 0 {
		return nil, errors.New("classic secret cannot be empty")
	}
	if len(pqSecret) == 0 {
		return nil, errors.New("post-quantum secret cannot be empty")
	}
	ikm := make([]byte, 0, len(classicSecret)+len(pqSecret))
	ikm = append(ikm, classicSecret...)
	ikm = append(ikm, pqSecret...)

	if info == "" {
		info = DefaultHybridInfo
	}
	return hkdf.Key(sha256.New, ikm, salt, info, 32)
}

// EncryptPayloadGCM encrypts data using AES-256-GCM with a random 12-byte nonce.
// Returns base64(nonce + ciphertext + tag).
func EncryptPayloadGCM(key []byte, data []byte) (string, error) {
	if len(key) != 32 {
		return "", errors.New("key must be 32 bytes for AES-256-GCM")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return "", err
	}
	sealed := gcm.Seal(nonce, nonce, data, nil)
	return base64.StdEncoding.EncodeToString(sealed), nil
}

// DecryptPayloadGCM decrypts base64(nonce + ciphertext + tag) using AES-256-GCM.
func DecryptPayloadGCM(key []byte, encB64 string) ([]byte, error) {
	if len(key) != 32 {
		return nil, errors.New("key must be 32 bytes for AES-256-GCM")
	}
	raw, err := base64.StdEncoding.DecodeString(encB64)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	nonceSize := gcm.NonceSize()
	if len(raw) < nonceSize+gcm.Overhead() {
		return nil, errors.New("ciphertext too short for GCM")
	}
	nonce, ct := raw[:nonceSize], raw[nonceSize:]
	return gcm.Open(nil, nonce, ct, nil)
}

