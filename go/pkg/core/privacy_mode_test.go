package core

import (
	"testing"
)

func TestPrivacyModePersistenceAndStrictEnforcement(t *testing.T) {
	tmpDir := t.TempDir()
	eng := NewEmptyEngine()
	eng.SetDataDir(tmpDir)

	if eng.IsPrivacyModeConfigured() {
		t.Fatalf("expected IsPrivacyModeConfigured() to be false on fresh data dir")
	}
	if got := eng.GetPrivacyMode(); got != PrivacyModeNormal {
		t.Fatalf("expected default mode %q, got %q", PrivacyModeNormal, got)
	}
	if !eng.CanSendOverCurrentTransport() {
		t.Fatalf("expected CanSendOverCurrentTransport() true in normal mode")
	}

	if err := eng.SetPrivacyMode(PrivacyModeSecret); err != nil {
		t.Fatalf("SetPrivacyMode(secret) failed: %v", err)
	}
	if !eng.IsPrivacyModeConfigured() {
		t.Fatalf("expected IsPrivacyModeConfigured() true after SetPrivacyMode")
	}
	if got := eng.GetPrivacyMode(); got != PrivacyModeSecret {
		t.Fatalf("expected mode %q, got %q", PrivacyModeSecret, got)
	}

	// Verify persistence across a new Engine instance pointing at the same dataDir
	eng2 := NewEmptyEngine()
	eng2.SetDataDir(tmpDir)
	if !eng2.IsPrivacyModeConfigured() {
		t.Fatalf("expected reloaded engine to preserve configured=true")
	}
	if got := eng2.GetPrivacyMode(); got != PrivacyModeSecret {
		t.Fatalf("expected reloaded engine mode %q, got %q", PrivacyModeSecret, got)
	}

	// Invalid mode must be rejected
	if err := eng2.SetPrivacyMode("invalid"); err == nil {
		t.Fatalf("expected SetPrivacyMode(invalid) to fail")
	}

	// Switching back to normal
	if err := eng2.SetPrivacyMode(PrivacyModeNormal); err != nil {
		t.Fatalf("SetPrivacyMode(normal) failed: %v", err)
	}
	if got := eng2.GetPrivacyMode(); got != PrivacyModeNormal {
		t.Fatalf("expected mode %q, got %q", PrivacyModeNormal, got)
	}
}
