package core

import (
	"testing"

	"nostr_bbs/pkg/models"
	"nostr_bbs/pkg/secretgroups"
)

func TestBurnMedia_ExtractMetaAndSanitization(t *testing.T) {
	msg := &models.Message{
		ID: "ev-burn-1",
		Tags: [][]string{
			{"burn-media", "1"},
			{"burn-id", "bid-xyz-123"},
			{"burn-ttl", "15"},
			{"burn-mime", "image/jpeg"},
			{"burn-key", "SECRET_KEY_B64"},
			{"burn-nonce", "SECRET_NONCE_B64"},
			{"burn-cipher", "SECRET_CIPHER_B64"},
			{"burn-thumb", "BLUR_THUMB_B64"},
		},
	}

	meta := ExtractBurnMediaMeta(msg, func(id string) bool { return false })
	if meta == nil {
		t.Fatal("expected non-nil BurnMediaItem")
	}
	if meta.BurnID != "bid-xyz-123" || meta.TTLSeconds != 15 || meta.MimeType != "image/jpeg" {
		t.Fatalf("unexpected meta: %+v", meta)
	}
	if meta.Burned {
		t.Fatalf("expected Burned=false before tombstone")
	}
	if meta.ThumbBlurB64 != "BLUR_THUMB_B64" {
		t.Fatalf("expected ThumbBlurB64 preserved before burn")
	}

	// Once tombstone exists in DB, ExtractBurnMediaMeta must return Burned=true and clear thumb.
	burnedMeta := ExtractBurnMediaMeta(msg, func(id string) bool { return id == "bid-xyz-123" })
	if burnedMeta == nil || !burnedMeta.Burned || burnedMeta.ThumbBlurB64 != "" {
		t.Fatalf("expected burned tombstone with empty thumb, got %+v", burnedMeta)
	}

	// Secret group UI sanitization must strip all secret fields from BurnMediaPayload.
	sgMsg := &secretgroups.GroupMessage{
		ID:       "sg-ev-1",
		SenderPK: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		BurnMedia: &secretgroups.BurnMediaPayload{
			BurnID:           "sg-bid-1",
			TTLSeconds:       10,
			MimeType:         "image/jpeg",
			KeyB64:           "TOP_SECRET_KEY",
			NonceB64:         "TOP_SECRET_NONCE",
			CipherB64:        "TOP_SECRET_CIPHER",
			CiphertextSHA256: "deadbeef",
			ThumbBlurB64:     "SG_THUMB",
		},
	}
	sanitized := SanitizeSecretGroupMessageForUI(sgMsg, map[string]bool{})
	if sanitized == nil || sanitized.BurnMedia == nil {
		t.Fatal("expected sanitized BurnMedia")
	}
	if sanitized.BurnMedia.KeyB64 != "" || sanitized.BurnMedia.NonceB64 != "" || sanitized.BurnMedia.CipherB64 != "" || sanitized.BurnMedia.CiphertextSHA256 != "" {
		t.Fatalf("secret fields leaked into UI DTO: %+v", sanitized.BurnMedia)
	}
	if sanitized.BurnMedia.ThumbBlurB64 != "SG_THUMB" || sanitized.BurnMedia.BurnID != "sg-bid-1" {
		t.Fatalf("expected safe metadata preserved, got %+v", sanitized.BurnMedia)
	}
}

func TestBurnMedia_RejectsEchoTargetsAndInvalidTTL(t *testing.T) {
	eng := &Engine{}

	if err := eng.SendBurnImageDM("GENERAL", "/tmp/nonexistent.jpg", 10); err == nil {
		t.Fatal("expected error when sending burn image to echo conference GENERAL")
	}
	if err := eng.SendBurnImageDM("NETMAIL", "/tmp/nonexistent.jpg", 10); err == nil {
		t.Fatal("expected error when sending burn image to NETMAIL")
	}
	if err := eng.SendBurnImageDM("", "/tmp/nonexistent.jpg", 10); err == nil {
		t.Fatal("expected error when sending burn image to empty target")
	}
	if err := eng.SendBurnImageDM("aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "/tmp/nonexistent.jpg", 0); err == nil {
		t.Fatal("expected error for TTL=0")
	}
	if err := eng.SendBurnImageDM("aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "/tmp/nonexistent.jpg", 301); err == nil {
		t.Fatal("expected error for TTL=301")
	}
}
