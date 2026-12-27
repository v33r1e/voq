package models

import (
	"strings"
	"testing"
)

func TestTopicNormalizationAndThreading(t *testing.T) {
	if NormalizeTopicKey("Re: Re: Test topic") != "Test topic" {
		t.Fatalf("Topic normalization failed: expected 'Test topic', got '%s'", NormalizeTopicKey("Re: Re: Test topic"))
	}

	th := NewMessageThread("echo_test", "echomail", "Test")
	th.AddMessage(&Message{ID: "1", Subj: "Test", TS: 100})
	th.AddMessage(&Message{ID: "2", Subj: "Re: Test", TS: 105})

	if th.Count() != 2 {
		t.Fatalf("Expected thread count 2, got %d", th.Count())
	}

	readMap := map[string]bool{"1": true}
	if !th.HasUnread(readMap) {
		t.Fatalf("Expected thread to have unread messages")
	}

	readMap["2"] = true
	if th.HasUnread(readMap) {
		t.Fatalf("Expected all messages to be read")
	}
}

func TestGhostEDSignatureAndTaglines(t *testing.T) {
	tag := GetRandomTagline()
	if tag == "" {
		t.Fatalf("Expected non-empty tagline")
	}

	sig := FormatGhostEDSignature("EN.NOSTR.BBS", "npub1800500123456789abcdef", tag)
	if sig != "... "+tag {
		t.Fatalf("Expected slogan-only signature '... %s', got: %s", tag, sig)
	}
	if strings.Contains(sig, "--- GhostED") || strings.Contains(sig, " * Origin:") {
		t.Fatalf("Did not expect tearline or Origin in slogan-only signature, got: %s", sig)
	}

	body := "Hello World"
	signedBody := AppendGhostEDSignature(body, "EN.NOSTR.BBS", "npub1800500123456789abcdef", tag)
	if signedBody != "Hello World\n\n... "+tag {
		t.Fatalf("Expected signed body format, got: %s", signedBody)
	}

	// Double append should not duplicate
	doubleSigned := AppendGhostEDSignature(signedBody, "EN.NOSTR.BBS", "npub1800500123456789abcdef", tag)
	if doubleSigned != signedBody {
		t.Fatalf("AppendGhostEDSignature should be idempotent and not duplicate")
	}

	// Configured helper: disabled + empty -> no signature
	noSig := AppendConfiguredEchoSignature(body, "EN.NOSTR.BBS", "npub1800500123456789abcdef", false, "")
	if noSig != body {
		t.Fatalf("Expected no signature when disabled and custom empty, got: %q", noSig)
	}

	// Configured helper: custom overrides disabled random
	customSig := AppendConfiguredEchoSignature(body, "EN.NOSTR.BBS", "npub1800500123456789abcdef", false, "My Custom Slogan")
	if customSig != "Hello World\n\n... My Custom Slogan" {
		t.Fatalf("Expected custom signature, got: %q", customSig)
	}

	// Configured helper: random enabled + empty custom
	randSig := AppendConfiguredEchoSignature(body, "EN.NOSTR.BBS", "npub1800500123456789abcdef", true, "")
	if !strings.HasPrefix(randSig, "Hello World\n\n... ") {
		t.Fatalf("Expected random signature when enabled, got: %q", randSig)
	}
}

func TestSanitizeNetworkKey(t *testing.T) {
	// 1. Non-ASCII short key "\u00e41"
	sanY1 := SanitizeNetworkKey("\u00e41")
	if sanY1 == "1" || sanY1 == "_1" || !strings.HasPrefix(sanY1, "net_") {
		t.Fatalf("Expected non-ASCII key to be safely hashed to net_..., got: %s", sanY1)
	}

	// 2. Public network aliases
	if SanitizeNetworkKey("") != BBS_NETWORK_TAG {
		t.Fatalf("Expected empty key to be BBS_NETWORK_TAG, got: %s", SanitizeNetworkKey(""))
	}
	if SanitizeNetworkKey("default") != BBS_NETWORK_TAG {
		t.Fatalf("Expected default key to be BBS_NETWORK_TAG, got: %s", SanitizeNetworkKey("default"))
	}
	if SanitizeNetworkKey("Public Nostr BBS") != BBS_NETWORK_TAG {
		t.Fatalf("Expected Public Nostr BBS to be BBS_NETWORK_TAG, got: %s", SanitizeNetworkKey("Public Nostr BBS"))
	}

	// 3. Single-digit or short keys must NOT collide with hashtags like #1, #2
	sanShort := SanitizeNetworkKey("1")
	if sanShort == "1" || !strings.HasPrefix(sanShort, "net_") {
		t.Fatalf("Expected '1' to be safely hashed with net_ prefix, got: %s", sanShort)
	}

	// 4. Valid normal ASCII key
	sanValid := SanitizeNetworkKey("alpha_secret_team")
	if sanValid != "alpha_secret_team" {
		t.Fatalf("Expected 'alpha_secret_team', got: %s", sanValid)
	}
}

