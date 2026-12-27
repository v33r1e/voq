package ratchet

import (
	"crypto/mlkem"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"nostr_bbs/pkg/crypto"
)

const (
	// SPKRotationInterval defines the 7-day rotation period for Signed Prekey bundles.
	SPKRotationInterval = 7 * 24 * time.Hour
	// SPKGracePeriod defines how long expired local SPKs are retained for in-flight messages (14 days).
	SPKGracePeriod = 14 * 24 * time.Hour
	// SPKMaxRetained is the maximum number of local SPK bundles retained in storage.
	SPKMaxRetained = 3
	// SPKProtocolVersion is the current Signed Prekey bundle format version.
	SPKProtocolVersion = 1
)

// SignedPrekeyPublicBundle is the public prekey bundle published as a replaceable Nostr event (Kind 30078).
type SignedPrekeyPublicBundle struct {
	Version   int    `json:"v"`
	SPKID     string `json:"spk_id"`
	DHPub     string `json:"dh_pub"`
	PQEncap   string `json:"pq_ek"`
	PQ2Alg    string `json:"pq2_alg"`
	PQ2Encap  string `json:"pq2_ek"`
	CreatedAt int64  `json:"created_at"`
	ExpiresAt int64  `json:"expires_at"`
	Sig       string `json:"sig"`
}

// SignedPrekeyRecord holds both public and private key material for a local Signed Prekey bundle.
type SignedPrekeyRecord struct {
	SPKID     string `json:"spk_id"`
	DHPriv    string `json:"dh_priv"`
	DHPub     string `json:"dh_pub"`
	PQsDecap  string `json:"pqs_decap"`
	PQsEncap  string `json:"pq_ek"`
	PQ2Alg    string `json:"pq2_alg"`
	PQ2sSeed  string `json:"pq2s_seed"`
	PQ2sEncap string `json:"pq2_ek"`
	CreatedAt int64  `json:"created_at"`
	ExpiresAt int64  `json:"expires_at"`
	Sig       string `json:"sig"`
}

// CanonicalSPKDigest computes the SHA-256 digest signed by the identity Schnorr key.
func CanonicalSPKDigest(b *SignedPrekeyPublicBundle) []byte {
	if b == nil {
		return nil
	}
	canonical := fmt.Sprintf("voq-spk-v%d|%s|%s|%s|%s|%s|%d|%d",
		b.Version,
		strings.ToLower(strings.TrimSpace(b.SPKID)),
		strings.ToLower(strings.TrimSpace(b.DHPub)),
		strings.ToLower(strings.TrimSpace(b.PQEncap)),
		strings.TrimSpace(b.PQ2Alg),
		strings.TrimSpace(b.PQ2Encap),
		b.CreatedAt,
		b.ExpiresAt,
	)
	sum := sha256.Sum256([]byte(canonical))
	return sum[:]
}

// GenerateSignedPrekey creates a fresh 7-day Signed Prekey bundle (secp256k1 + ML-KEM-768 + HQC-128)
// and signs it with the user's identity secp256k1 private key.
func GenerateSignedPrekey(identityPrivKey []byte, nowUnix int64) (*SignedPrekeyRecord, error) {
	if len(identityPrivKey) != 32 {
		return nil, errors.New("identity private key must be 32 bytes")
	}
	if nowUnix <= 0 {
		nowUnix = time.Now().Unix()
	}

	dhPriv, dhPub, err := GenerateEphemeralDH()
	if err != nil {
		return nil, fmt.Errorf("SPK DH keygen failed: %w", err)
	}
	pqDecap, pqEncap, err := crypto.GeneratePQKeyPair()
	if err != nil {
		return nil, fmt.Errorf("SPK ML-KEM-768 keygen failed: %w", err)
	}

	var pq2Seed [crypto.PQ2SeedSize128]byte
	if _, err := io.ReadFull(rand.Reader, pq2Seed[:]); err != nil {
		return nil, fmt.Errorf("SPK HQC-128 seed failed: %w", err)
	}
	_, pq2Encap, err := crypto.NewPQ2DecapsulationKeyFromSeed(pq2Seed[:])
	if err != nil {
		return nil, fmt.Errorf("SPK HQC-128 keygen failed: %w", err)
	}

	dhPubHex := hex.EncodeToString(dhPub)
	pqEncapHex := hex.EncodeToString(pqEncap)
	pq2EncapB64 := crypto.EncodePQ2Base64(pq2Encap)

	idHash := sha256.Sum256([]byte(dhPubHex + "|" + pqEncapHex + "|" + pq2EncapB64))
	spkID := hex.EncodeToString(idHash[:8])
	expiresAt := nowUnix + int64(SPKRotationInterval.Seconds())

	pub := &SignedPrekeyPublicBundle{
		Version:   SPKProtocolVersion,
		SPKID:     spkID,
		DHPub:     dhPubHex,
		PQEncap:   pqEncapHex,
		PQ2Alg:    crypto.PQ2AlgHQC128V5,
		PQ2Encap:  pq2EncapB64,
		CreatedAt: nowUnix,
		ExpiresAt: expiresAt,
	}
	digest := CanonicalSPKDigest(pub)
	sigBytes, err := crypto.SchnorrSign(digest, identityPrivKey, nil)
	if err != nil {
		return nil, fmt.Errorf("SPK Schnorr sign failed: %w", err)
	}

	return &SignedPrekeyRecord{
		SPKID:     spkID,
		DHPriv:    hex.EncodeToString(dhPriv),
		DHPub:     dhPubHex,
		PQsDecap:  hex.EncodeToString(pqDecap.Bytes()),
		PQsEncap:  pqEncapHex,
		PQ2Alg:    crypto.PQ2AlgHQC128V5,
		PQ2sSeed:  base64.StdEncoding.EncodeToString(pq2Seed[:]),
		PQ2sEncap: pq2EncapB64,
		CreatedAt: nowUnix,
		ExpiresAt: expiresAt,
		Sig:       hex.EncodeToString(sigBytes),
	}, nil
}

// PublicBundle extracts the publishable SignedPrekeyPublicBundle from a local SignedPrekeyRecord.
func (r *SignedPrekeyRecord) PublicBundle() *SignedPrekeyPublicBundle {
	if r == nil {
		return nil
	}
	return &SignedPrekeyPublicBundle{
		Version:   SPKProtocolVersion,
		SPKID:     r.SPKID,
		DHPub:     r.DHPub,
		PQEncap:   r.PQsEncap,
		PQ2Alg:    r.PQ2Alg,
		PQ2Encap:  r.PQ2sEncap,
		CreatedAt: r.CreatedAt,
		ExpiresAt: r.ExpiresAt,
		Sig:       r.Sig,
	}
}

// PrivateKeys decodes the private key material from a SignedPrekeyRecord.
func (r *SignedPrekeyRecord) PrivateKeys() (dhPriv []byte, pqDecap *mlkem.DecapsulationKey768, pq2Decap *crypto.PQ2DecapsulationKey, err error) {
	if r == nil {
		return nil, nil, nil, errors.New("nil SPK record")
	}
	dhPriv, err = hex.DecodeString(r.DHPriv)
	if err != nil || len(dhPriv) != 32 {
		return nil, nil, nil, errors.New("invalid SPK DH private key")
	}
	pqBytes, err := hex.DecodeString(r.PQsDecap)
	if err != nil || len(pqBytes) == 0 {
		return nil, nil, nil, errors.New("invalid SPK ML-KEM decapsulation key")
	}
	pqDecap, err = mlkem.NewDecapsulationKey768(pqBytes)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("invalid SPK ML-KEM key: %w", err)
	}
	if r.PQ2sSeed != "" && crypto.IsSupportedPQ2Alg(r.PQ2Alg) {
		seed, err := base64.StdEncoding.DecodeString(r.PQ2sSeed)
		if err != nil || len(seed) != crypto.PQ2SeedSize128 {
			return nil, nil, nil, errors.New("invalid SPK HQC-128 seed")
		}
		pq2Decap, _, err = crypto.NewPQ2DecapsulationKeyFromSeed(seed)
		if err != nil {
			return nil, nil, nil, fmt.Errorf("invalid SPK HQC-128 key: %w", err)
		}
	}
	return dhPriv, pqDecap, pq2Decap, nil
}

// VerifySignedPrekeyBundle validates key sizes, algorithm support, and the identity Schnorr signature.
func VerifySignedPrekeyBundle(b *SignedPrekeyPublicBundle, identityPubKeyHex string) bool {
	if b == nil || b.Version != SPKProtocolVersion || b.SPKID == "" {
		return false
	}
	pubBytes, err := hex.DecodeString(strings.TrimSpace(identityPubKeyHex))
	if err != nil || len(pubBytes) != 32 {
		return false
	}
	dhBytes, err := hex.DecodeString(strings.TrimSpace(b.DHPub))
	if err != nil || len(dhBytes) != 32 {
		return false
	}
	pqBytes, err := hex.DecodeString(strings.TrimSpace(b.PQEncap))
	if err != nil || len(pqBytes) != crypto.PQEncapsulationKeySize768 {
		return false
	}
	if b.PQ2Alg != "" {
		if _, err := crypto.DecodePQ2KeyBase64(b.PQ2Alg, b.PQ2Encap); err != nil {
			return false
		}
	}
	sigBytes, err := hex.DecodeString(strings.TrimSpace(b.Sig))
	if err != nil || len(sigBytes) != 64 {
		return false
	}
	digest := CanonicalSPKDigest(b)
	return crypto.SchnorrVerify(digest, pubBytes, sigBytes)
}

// IsExpired reports whether the Signed Prekey bundle has passed its expiration timestamp.
func (b *SignedPrekeyPublicBundle) IsExpired(nowUnix int64) bool {
	if b == nil {
		return true
	}
	if b.ExpiresAt <= 0 {
		return false
	}
	return nowUnix >= b.ExpiresAt
}

// NeedsRotation reports whether a local SPK record should be rotated (>= 7 days old).
func (r *SignedPrekeyRecord) NeedsRotation(nowUnix int64) bool {
	if r == nil {
		return true
	}
	if nowUnix <= 0 {
		nowUnix = time.Now().Unix()
	}
	if r.ExpiresAt > 0 {
		return nowUnix >= r.ExpiresAt
	}
	return nowUnix-r.CreatedAt >= int64(SPKRotationInterval.Seconds())
}

// MarshalJSONString serializes the record to JSON.
func (r *SignedPrekeyRecord) MarshalJSONString() (string, error) {
	b, err := json.Marshal(r)
	if err != nil {
		return "", err
	}
	return string(b), nil
}
