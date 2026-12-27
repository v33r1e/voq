package crypto

import (
	"crypto/ed25519"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"

	"github.com/cloudflare/circl/sign/mldsa/mldsa65"
)

const (
	// UpdateSigDomain is the domain separation context tag for update code-signing.
	UpdateSigDomain = "nostr-golded-update-sig-v1"

	// Ed25519PublicKeySize is the byte size of an Ed25519 public key.
	Ed25519PublicKeySize = ed25519.PublicKeySize // 32
	// Ed25519PrivateKeySize is the byte size of an Ed25519 private key.
	Ed25519PrivateKeySize = ed25519.PrivateKeySize // 64
	// Ed25519SignatureSize is the byte size of an Ed25519 signature.
	Ed25519SignatureSize = ed25519.SignatureSize // 64

	// MLDSA65PublicKeySize is the byte size of an ML-DSA-65 public key (1952 bytes).
	MLDSA65PublicKeySize = mldsa65.PublicKeySize
	// MLDSA65SignatureSize is the byte size of an ML-DSA-65 signature (3309 bytes).
	MLDSA65SignatureSize = mldsa65.SignatureSize
	// HybridSeedSize is the size of a hybrid key seed (64 bytes: 32 Ed25519 + 32 ML-DSA-65).
	HybridSeedSize = 64
)

// HybridPublicKey contains both classical (Ed25519) and post-quantum (ML-DSA-65) public keys.
type HybridPublicKey struct {
	Ed25519Pub ed25519.PublicKey
	MLDSAPub   *mldsa65.PublicKey
}

// Ed25519Hex returns the lowercase hex representation of the Ed25519 public key.
func (pk *HybridPublicKey) Ed25519Hex() string {
	if pk == nil || len(pk.Ed25519Pub) == 0 {
		return ""
	}
	return hex.EncodeToString(pk.Ed25519Pub)
}

// MLDSAHex returns the lowercase hex representation of the ML-DSA-65 public key.
func (pk *HybridPublicKey) MLDSAHex() string {
	if pk == nil || pk.MLDSAPub == nil {
		return ""
	}
	return hex.EncodeToString(pk.MLDSAPub.Bytes())
}

// Bytes serializes the hybrid public key (32 bytes Ed25519 + 1952 bytes ML-DSA-65 = 1984 bytes).
func (pk *HybridPublicKey) Bytes() []byte {
	if pk == nil || len(pk.Ed25519Pub) != Ed25519PublicKeySize || pk.MLDSAPub == nil {
		return nil
	}
	mldsaBytes := pk.MLDSAPub.Bytes()
	out := make([]byte, 0, Ed25519PublicKeySize+len(mldsaBytes))
	out = append(out, pk.Ed25519Pub...)
	out = append(out, mldsaBytes...)
	return out
}

// ParseHybridPublicKey parses a hybrid public key from raw bytes.
func ParseHybridPublicKey(edPubBytes, mldsaPubBytes []byte) (*HybridPublicKey, error) {
	if len(edPubBytes) != Ed25519PublicKeySize {
		return nil, fmt.Errorf("invalid ed25519 public key length: expected %d, got %d", Ed25519PublicKeySize, len(edPubBytes))
	}
	if len(mldsaPubBytes) != MLDSA65PublicKeySize {
		return nil, fmt.Errorf("invalid mldsa65 public key length: expected %d, got %d", MLDSA65PublicKeySize, len(mldsaPubBytes))
	}

	mldsaPub := new(mldsa65.PublicKey)
	if err := mldsaPub.UnmarshalBinary(mldsaPubBytes); err != nil {
		return nil, fmt.Errorf("failed to unmarshal mldsa65 public key: %w", err)
	}

	edPub := make(ed25519.PublicKey, Ed25519PublicKeySize)
	copy(edPub, edPubBytes)

	return &HybridPublicKey{
		Ed25519Pub: edPub,
		MLDSAPub:   mldsaPub,
	}, nil
}

// ParseHybridPublicKeyHex parses a hybrid public key from hex strings.
func ParseHybridPublicKeyHex(edPubHex, mldsaPubHex string) (*HybridPublicKey, error) {
	edBytes, err := hex.DecodeString(edPubHex)
	if err != nil {
		return nil, fmt.Errorf("invalid ed25519 hex: %w", err)
	}
	mldsaBytes, err := hex.DecodeString(mldsaPubHex)
	if err != nil {
		return nil, fmt.Errorf("invalid mldsa65 hex: %w", err)
	}
	return ParseHybridPublicKey(edBytes, mldsaBytes)
}

// HybridPrivateKey contains both classical (Ed25519) and post-quantum (ML-DSA-65) private keys.
type HybridPrivateKey struct {
	Ed25519Priv ed25519.PrivateKey
	MLDSAPriv   *mldsa65.PrivateKey
	seed        [HybridSeedSize]byte
	hasSeed     bool
}

// Public returns the corresponding HybridPublicKey.
func (sk *HybridPrivateKey) Public() *HybridPublicKey {
	if sk == nil {
		return nil
	}
	var edPub ed25519.PublicKey
	if len(sk.Ed25519Priv) == Ed25519PrivateKeySize {
		edPub = sk.Ed25519Priv.Public().(ed25519.PublicKey)
	}
	var mldsaPub *mldsa65.PublicKey
	if sk.MLDSAPriv != nil {
		mldsaPub = sk.MLDSAPriv.Public().(*mldsa65.PublicKey)
	}
	return &HybridPublicKey{
		Ed25519Pub: edPub,
		MLDSAPub:   mldsaPub,
	}
}

// Seed returns the 64-byte master seed if key was generated from seed.
func (sk *HybridPrivateKey) Seed() []byte {
	if sk == nil || !sk.hasSeed {
		return nil
	}
	s := sk.seed
	return s[:]
}

// SeedHex returns the lowercase hex representation of the 64-byte seed.
func (sk *HybridPrivateKey) SeedHex() string {
	seed := sk.Seed()
	if len(seed) == 0 {
		return ""
	}
	return hex.EncodeToString(seed)
}

// HybridSignature contains both classical and post-quantum signatures.
type HybridSignature struct {
	Ed25519Sig []byte // 64 bytes
	MLDSASig   []byte // 3309 bytes
}

// Ed25519Hex returns the lowercase hex of the Ed25519 signature.
func (sig *HybridSignature) Ed25519Hex() string {
	if sig == nil || len(sig.Ed25519Sig) == 0 {
		return ""
	}
	return hex.EncodeToString(sig.Ed25519Sig)
}

// MLDSAHex returns the lowercase hex of the ML-DSA-65 signature.
func (sig *HybridSignature) MLDSAHex() string {
	if sig == nil || len(sig.MLDSASig) == 0 {
		return ""
	}
	return hex.EncodeToString(sig.MLDSASig)
}

// ParseHybridSignature parses a hybrid signature from raw byte slices.
func ParseHybridSignature(edSigBytes, mldsaSigBytes []byte) (*HybridSignature, error) {
	if len(edSigBytes) != Ed25519SignatureSize {
		return nil, fmt.Errorf("invalid ed25519 signature length: expected %d, got %d", Ed25519SignatureSize, len(edSigBytes))
	}
	if len(mldsaSigBytes) != MLDSA65SignatureSize {
		return nil, fmt.Errorf("invalid mldsa65 signature length: expected %d, got %d", MLDSA65SignatureSize, len(mldsaSigBytes))
	}
	return &HybridSignature{
		Ed25519Sig: append([]byte(nil), edSigBytes...),
		MLDSASig:   append([]byte(nil), mldsaSigBytes...),
	}, nil
}

// ParseHybridSignatureHex parses a hybrid signature from hex strings.
func ParseHybridSignatureHex(edSigHex, mldsaSigHex string) (*HybridSignature, error) {
	edBytes, err := hex.DecodeString(edSigHex)
	if err != nil {
		return nil, fmt.Errorf("invalid ed25519 sig hex: %w", err)
	}
	mldsaBytes, err := hex.DecodeString(mldsaSigHex)
	if err != nil {
		return nil, fmt.Errorf("invalid mldsa65 sig hex: %w", err)
	}
	return ParseHybridSignature(edBytes, mldsaBytes)
}

// GenerateHybridKeyPair generates a fresh hybrid Ed25519 + ML-DSA-65 keypair.
func GenerateHybridKeyPair() (*HybridPrivateKey, *HybridPublicKey, error) {
	var seed [HybridSeedSize]byte
	if _, err := io.ReadFull(rand.Reader, seed[:]); err != nil {
		return nil, nil, fmt.Errorf("failed to read random seed: %w", err)
	}
	return NewHybridKeyPairFromSeed(seed[:])
}

// NewHybridKeyPairFromSeed deterministically derives a hybrid keypair from a 64-byte seed.
// The first 32 bytes derive the Ed25519 key, and the second 32 bytes derive the ML-DSA-65 key.
func NewHybridKeyPairFromSeed(seed []byte) (*HybridPrivateKey, *HybridPublicKey, error) {
	if len(seed) != HybridSeedSize {
		return nil, nil, fmt.Errorf("seed must be exactly %d bytes, got %d", HybridSeedSize, len(seed))
	}

	// 1. Ed25519 from first 32 bytes
	edPriv := ed25519.NewKeyFromSeed(seed[:32])

	// 2. ML-DSA-65 from second 32 bytes
	var mldsaSeed [32]byte
	copy(mldsaSeed[:], seed[32:64])
	_, mldsaPriv := mldsa65.NewKeyFromSeed(&mldsaSeed)

	priv := &HybridPrivateKey{
		Ed25519Priv: edPriv,
		MLDSAPriv:   mldsaPriv,
		hasSeed:     true,
	}
	copy(priv.seed[:], seed)

	return priv, priv.Public(), nil
}

// DeriveHybridKeyPairFromMasterKey derives a 64-byte hybrid seed from an arbitrary master key
// (e.g. secp256k1 nsec or passphrase) using HKDF-SHA256 with domain separation.
func DeriveHybridKeyPairFromMasterKey(masterKey []byte, info string) (*HybridPrivateKey, *HybridPublicKey, error) {
	if len(masterKey) == 0 {
		return nil, nil, errors.New("master key cannot be empty")
	}
	if info == "" {
		info = "nostr-golded-hybrid-sign-v1"
	}
	seed, err := hkdf.Key(sha256.New, masterKey, nil, info, HybridSeedSize)
	if err != nil {
		return nil, nil, err
	}
	return NewHybridKeyPairFromSeed(seed)
}

// SignHybrid signs a message with both Ed25519 and ML-DSA-65 using domain separation.
func SignHybrid(priv *HybridPrivateKey, msg []byte) (*HybridSignature, error) {
	if priv == nil || len(priv.Ed25519Priv) != Ed25519PrivateKeySize || priv.MLDSAPriv == nil {
		return nil, errors.New("invalid hybrid private key")
	}

	// 1. Classical Ed25519 signature over domain-prefixed message
	domainMsg := make([]byte, 0, len(UpdateSigDomain)+1+len(msg))
	domainMsg = append(domainMsg, []byte(UpdateSigDomain+":")...)
	domainMsg = append(domainMsg, msg...)
	edSig := ed25519.Sign(priv.Ed25519Priv, domainMsg)

	// 2. Post-quantum ML-DSA-65 signature with context string
	mldsaSig := make([]byte, mldsa65.SignatureSize)
	if err := mldsa65.SignTo(priv.MLDSAPriv, msg, []byte(UpdateSigDomain), true, mldsaSig); err != nil {
		return nil, fmt.Errorf("mldsa65 sign failed: %w", err)
	}

	return &HybridSignature{
		Ed25519Sig: edSig,
		MLDSASig:   mldsaSig,
	}, nil
}

// VerifyHybrid verifies that BOTH the Ed25519 and ML-DSA-65 signatures are valid.
// Returns true ONLY if both signatures pass cryptographic verification.
func VerifyHybrid(pub *HybridPublicKey, msg []byte, sig *HybridSignature) bool {
	if pub == nil || len(pub.Ed25519Pub) != Ed25519PublicKeySize || pub.MLDSAPub == nil {
		return false
	}
	if sig == nil || len(sig.Ed25519Sig) != Ed25519SignatureSize || len(sig.MLDSASig) != MLDSA65SignatureSize {
		return false
	}

	// 1. Verify Ed25519
	domainMsg := make([]byte, 0, len(UpdateSigDomain)+1+len(msg))
	domainMsg = append(domainMsg, []byte(UpdateSigDomain+":")...)
	domainMsg = append(domainMsg, msg...)
	if !ed25519.Verify(pub.Ed25519Pub, domainMsg, sig.Ed25519Sig) {
		return false
	}

	// 2. Verify ML-DSA-65
	if !mldsa65.Verify(pub.MLDSAPub, msg, []byte(UpdateSigDomain), sig.MLDSASig) {
		return false
	}

	return true
}
