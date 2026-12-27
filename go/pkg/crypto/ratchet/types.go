package ratchet

import (
	"encoding/json"
	"time"
)

const (
	// MaxSkippedKeys prevents denial-of-service by limiting unread skipped message keys per session.
	MaxSkippedKeys = 2000
	// SkippedKeyTTL is the retention time for skipped message keys (14 days).
	SkippedKeyTTL = 14 * 24 * time.Hour
	// ProtocolVersion is the current Double Ratchet implementation identifier.
	ProtocolVersion = "ratchet_pqc_v1"
)

// RatchetHeader is attached to each encrypted ratchet message.
type RatchetHeader struct {
	DHPub  string `json:"dh"`               // Hex-encoded 32-byte ephemeral public key on secp256k1
	PQCT   string `json:"pq_ct,omitempty"`  // Hex-encoded 1088-byte ML-KEM-768 ciphertext (if PQ ratchet step)
	PQEK   string `json:"pq_ek,omitempty"`  // Hex-encoded 1184-byte ML-KEM-768 public encapsulation key for next step
	PQ2Alg string `json:"pq2_alg,omitempty"` // Secondary PQ KEM algorithm ID (e.g. "hqc128-v5")
	PQ2CT  string `json:"pq2_ct,omitempty"` // Base64-encoded HQC-128 ciphertext
	PQ2EK  string `json:"pq2_ek,omitempty"` // Base64-encoded HQC-128 public encapsulation key for next step
	SPKID  string `json:"spk_id,omitempty"` // Recipient Signed Prekey ID used for initial session setup
	N      int    `json:"n"`                // Message index in current sending chain
	PN     int    `json:"pn"`               // Length of previous sending chain
}

// ToJSON serializes RatchetHeader to string.
func (h *RatchetHeader) ToJSON() (string, error) {
	b, err := json.Marshal(h)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// HeaderFromJSON parses a RatchetHeader from string.
func HeaderFromJSON(s string) (*RatchetHeader, error) {
	var h RatchetHeader
	if err := json.Unmarshal([]byte(s), &h); err != nil {
		return nil, err
	}
	return &h, nil
}

// RatchetPayload represents the full wire format transmitted inside the inner NIP-59 envelope.
type RatchetPayload struct {
	Version string         `json:"v"`   // Protocol version
	Header  *RatchetHeader `json:"hdr"` // Ephemeral public keys and chain counters
	CT      string         `json:"ct"`  // Base64-encoded AES-256-GCM ciphertext (nonce + ct + tag)
}

// SkippedKey holds an unused MessageKey for an out-of-order delayed message.
type SkippedKey struct {
	Key       []byte `json:"k"`
	CreatedAt int64  `json:"t"`
}

// SessionExport represents serializable state of a Double Ratchet session for SQLite persistence.
type SessionExport struct {
	PeerPK       string                `json:"peer_pk"`
	DHsPriv      string                `json:"dhs_priv"`
	DHsPub       string                `json:"dhs_pub"`
	DHrPub       string                `json:"dhr_pub"`
	PQsDecap     string                `json:"pqs_decap,omitempty"`
	PQrEncap     string                `json:"pqr_encap,omitempty"`
	PendingPQCT  string                `json:"pending_pq_ct,omitempty"`
	PQ2Alg       string                `json:"pq2_alg,omitempty"`
	PQ2sSeed     string                `json:"pq2s_seed,omitempty"`
	PQ2rEncap    string                `json:"pq2r_encap,omitempty"`
	PendingPQ2CT string                `json:"pending_pq2_ct,omitempty"`
	PendingSPKID string                `json:"pending_spk_id,omitempty"`
	RK           string                `json:"rk"`
	CKs          string                `json:"cks"`
	CKr          string                `json:"ckr"`
	Ns           int                   `json:"ns"`
	Nr           int                   `json:"nr"`
	PN           int                   `json:"pn"`
	SkippedKeys  map[string]SkippedKey `json:"skipped_keys"`
	CreatedAt    int64                 `json:"created_at,omitempty"`
	UpdatedAt    int64                 `json:"updated_at"`
}
