package crypto

import (
	"bytes"
	"strings"
	"testing"
)

func TestSecretNetworkPayloadRoundTrip(t *testing.T) {
	netKey := "ae4e4f4c3d05122faa7a59d76a03cef32118c201ce34b99d107864a2635f1a0c"
	otherKey := "1111111111111111111111111111111111111111111111111111111111111111"
	plain := []byte(`{"area":"ALPHA2-GENERAL","subject":"Top Secret","body":"Meet at 21:00"}`)

	enc, err := EncryptSecretNetworkPayload(netKey, plain)
	if err != nil {
		t.Fatalf("encrypt failed: %v", err)
	}
	if !IsSecretNetworkEncryptedPayload(enc) {
		t.Fatalf("expected encrypted prefix, got: %s", enc)
	}
	if strings.Contains(enc, "Top Secret") || strings.Contains(enc, "ALPHA2-GENERAL") {
		t.Fatalf("ciphertext leaked plaintext: %s", enc)
	}

	// Right key decrypts cleanly (case-insensitive key)
	dec, err := DecryptSecretNetworkPayload(strings.ToUpper(netKey), enc)
	if err != nil {
		t.Fatalf("decrypt with valid key failed: %v", err)
	}
	if !bytes.Equal(dec, plain) {
		t.Fatalf("decrypted mismatch: got %q want %q", dec, plain)
	}

	// Wrong key MUST fail authentication
	if _, err := DecryptSecretNetworkPayload(otherKey, enc); err == nil {
		t.Fatalf("expected decrypt with wrong key to fail")
	}

	// Routing tag is deterministic, 64-hex, and does not equal netKey
	rt := SecretNetworkRoutingTag(netKey)
	if len(rt) != 64 || strings.EqualFold(rt, netKey) {
		t.Fatalf("unexpected routing tag: %s", rt)
	}
	if rt != SecretNetworkRoutingTag(strings.ToUpper(netKey)) {
		t.Fatalf("routing tag should be case-insensitive")
	}
}
