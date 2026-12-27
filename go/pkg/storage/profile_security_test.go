package storage

import (
	"os"
	"path/filepath"
	"testing"

	"nostr_bbs/pkg/models"
)

func TestProfileSecurityInheritanceAndIsolation(t *testing.T) {
	tmp := t.TempDir()
	SetBaseDataDir(tmp)
	t.Cleanup(func() { SetBaseDataDir("") })

	// Write legacy global privacy_mode.json = secret and content_security.json = paranoid
	if err := os.WriteFile(filepath.Join(tmp, "privacy_mode.json"), []byte(`{"privacy_mode":"secret","privacy_mode_configured":true}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := SaveContentSecurityConfig(models.ContentSecurityPresetConfig(models.ContentSecurityPresetParanoid)); err != nil {
		t.Fatal(err)
	}

	// Open Profile A: should inherit global secret + paranoid
	psA, err := NewProfileStorage("alice")
	if err != nil {
		t.Fatalf("NewProfileStorage alice: %v", err)
	}
	defer psA.Close()

	polA, err := psA.GetProfileSecurityPolicy()
	if err != nil {
		t.Fatalf("GetProfileSecurityPolicy alice: %v", err)
	}
	if polA.PrivacyMode != "secret" || !polA.PrivacyModeConfigured {
		t.Fatalf("expected alice to inherit secret mode, got %+v", polA)
	}
	if polA.ContentSecurity.Preset != models.ContentSecurityPresetParanoid {
		t.Fatalf("expected alice to inherit paranoid preset, got %q", polA.ContentSecurity.Preset)
	}

	// Open Profile B and override it to normal + balanced + coverTraffic=false
	psB, err := NewProfileStorage("bob")
	if err != nil {
		t.Fatalf("NewProfileStorage bob: %v", err)
	}
	defer psB.Close()

	polB := models.ProfileSecurityPolicy{
		PrivacyMode:           "normal",
		PrivacyModeConfigured: true,
		ContentSecurity:       models.ContentSecurityPresetConfig(models.ContentSecurityPresetBalanced),
		CoverTrafficEnabled:   false,
		LockMode:              models.LockModePassphrase,
		AutoLockTimeoutSec:    models.AutoLock5Min,
		SecurityConfigured:    true,
	}
	if err := psB.SaveProfileSecurityPolicy(polB); err != nil {
		t.Fatalf("SaveProfileSecurityPolicy bob: %v", err)
	}

	// Verify Profile A remains secret + paranoid and Profile B remains normal + balanced
	gotA, err := psA.GetProfileSecurityPolicy()
	if err != nil {
		t.Fatal(err)
	}
	gotB, err := psB.GetProfileSecurityPolicy()
	if err != nil {
		t.Fatal(err)
	}
	if gotA.PrivacyMode != "secret" || gotA.ContentSecurity.Preset != models.ContentSecurityPresetParanoid {
		t.Fatalf("alice policy mutated unexpectedly: %+v", gotA)
	}
	if gotB.PrivacyMode != "normal" || gotB.ContentSecurity.Preset != models.ContentSecurityPresetBalanced || gotB.CoverTrafficEnabled {
		t.Fatalf("bob policy mismatch: %+v", gotB)
	}
	if gotB.LockMode != models.LockModePassphrase || gotB.AutoLockTimeoutSec != models.AutoLock5Min {
		t.Fatalf("bob lock policy mismatch: %+v", gotB)
	}
}
