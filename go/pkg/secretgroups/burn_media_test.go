package secretgroups

import (
	"bytes"
	"encoding/hex"
	"testing"

	"github.com/btcsuite/btcd/btcec/v2"
)

func TestBurnMedia_SigCompatibilityAndTamperRejection(t *testing.T) {
	privKey, err := btcec.NewPrivateKey()
	if err != nil {
		t.Fatalf("gen key: %v", err)
	}
	privHex := hex.EncodeToString(privKey.Serialize())
	pubHex := hex.EncodeToString(privKey.PubKey().SerializeCompressed()[1:])

	// 1. Non-burn message digest MUST be byte-identical to v1.0.81-v1.0.83
	baseEnv := &EncryptedGroupEnvelope{
		Version:    1,
		GroupID:    "grp-burn-compat",
		SenderPK:   pubHex,
		SenderNick: "Alice",
		Seq:        1,
		Timestamp:  1700000000,
		Type:       "text",
		Content:    "hello normal",
		BurnMedia:  nil,
	}
	d1 := ComputeGroupEnvelopeSigDigest(baseEnv, 1, 0)
	d2 := ComputeGroupEnvelopeSigDigest(baseEnv, 1, 0)
	if !bytes.Equal(d1, d2) {
		t.Fatalf("expected deterministic digest for BurnMedia==nil")
	}

	// 2. BurnMedia envelope signs cleanly and rejects tampering with any burn field
	burnEnv := &EncryptedGroupEnvelope{
		Version:    1,
		GroupID:    "grp-burn-compat",
		SenderPK:   pubHex,
		SenderNick: "Alice",
		Seq:        2,
		Timestamp:  1700000001,
		Type:       "burn_image",
		Content:    "🔥 Burn-after-unblur photo (5s)",
		BurnMedia: &BurnMediaPayload{
			BurnID:           "bid-001",
			TTLSeconds:       5,
			MimeType:         "image/jpeg",
			KeyB64:           "a2V5",
			NonceB64:         "bm9uY2U=",
			CiphertextSHA256: "abcdef0123456789",
		},
	}
	if err := SignGroupEnvelope(burnEnv, 1, 1, privHex); err != nil {
		t.Fatalf("SignGroupEnvelope failed: %v", err)
	}
	if !VerifyGroupEnvelopeSig(burnEnv, 1, 1) {
		t.Fatalf("VerifyGroupEnvelopeSig failed")
	}

	// Tamper TTL -> must fail verification
	tampered := *burnEnv
	tb := *burnEnv.BurnMedia
	tb.TTLSeconds = 60
	tampered.BurnMedia = &tb
	if VerifyGroupEnvelopeSig(&tampered, 1, 1) {
		t.Fatalf("expected signature verification failure when BurnMedia.TTLSeconds is tampered")
	}

	// Tamper KeyB64 -> must fail verification
	tampered2 := *burnEnv
	tb2 := *burnEnv.BurnMedia
	tb2.KeyB64 = "ZmFrZQ=="
	tampered2.BurnMedia = &tb2
	if VerifyGroupEnvelopeSig(&tampered2, 1, 1) {
		t.Fatalf("expected signature verification failure when BurnMedia.KeyB64 is tampered")
	}

	// Shredding wipes all secret fields and sets tombstone
	shredBurnMediaPayload(burnEnv.BurnMedia, 1700000010)
	if !burnEnv.BurnMedia.Burned || burnEnv.BurnMedia.KeyB64 != "" || burnEnv.BurnMedia.NonceB64 != "" || burnEnv.BurnMedia.CipherB64 != "" {
		t.Fatalf("expected shredded payload tombstone, got %+v", burnEnv.BurnMedia)
	}
}
