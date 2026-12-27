package models

import "testing"

func TestNormalizeProfileSecurityPolicy(t *testing.T) {
	def := DefaultProfileSecurityPolicy(true)
	if def.PrivacyMode != "secret" {
		t.Fatalf("expected secret mode, got %q", def.PrivacyMode)
	}
	if def.ContentSecurity.Preset != ContentSecurityPresetParanoid {
		t.Fatalf("expected paranoid preset in secret mode, got %q", def.ContentSecurity.Preset)
	}
	if !def.CoverTrafficEnabled {
		t.Fatalf("expected cover traffic enabled by default")
	}

	raw := ProfileSecurityPolicy{
		PrivacyMode:        "SECRET",
		LockMode:           "KEYSTORE_BIOMETRIC",
		AutoLockTimeoutSec: -99,
		ContentSecurity: ContentSecurityConfig{
			Preset: "balanced",
		},
	}
	norm := NormalizeProfileSecurityPolicy(raw)
	if norm.PrivacyMode != "secret" {
		t.Fatalf("expected normalized secret, got %q", norm.PrivacyMode)
	}
	if norm.LockMode != LockModeKeyStoreBiometric {
		t.Fatalf("expected normalized keystore_biometric, got %q", norm.LockMode)
	}
	if norm.AutoLockTimeoutSec != AutoLockNever {
		t.Fatalf("expected AutoLockNever (-1) for invalid negative timeout, got %d", norm.AutoLockTimeoutSec)
	}

	meta := &ProfileLockMetadata{
		Version:      1,
		ProfileName:  "alice",
		LockMode:     LockModeKeyStoreBiometric,
		RecoverySlot: &DEKSlot{Mode: LockModeRecovery, WrappedDEKB64: "abc"},
	}
	if !meta.HasRecoverySlot() {
		t.Fatalf("expected HasRecoverySlot() true")
	}
}
