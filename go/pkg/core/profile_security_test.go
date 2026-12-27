package core

import (
	"encoding/json"
	"testing"

	"nostr_bbs/pkg/models"
	"nostr_bbs/pkg/onboarding"
	"nostr_bbs/pkg/storage"
)

func TestDeferredRegistrationPerProfilePoliciesAndLockLifecycle(t *testing.T) {
	tmp := t.TempDir()
	storage.SetBaseDataDir(tmp)
	t.Cleanup(func() {
		storage.ClearAllProfileDEKs()
		storage.SetBaseDataDir("")
	})

	eng := &Engine{
		dataDir:     tmp,
		cachedUsers: make(map[string]onboarding.DiscoveredUser),
	}
	t.Cleanup(func() { eng.Close() })

	// 1. Deferred registration must NOT start client or relays yet.
	if _, err := eng.CreateAccountDeferred("alice", "", "Public", models.BBS_NETWORK_TAG); err != nil {
		t.Fatalf("CreateAccountDeferred alice: %v", err)
	}
	if eng.client != nil {
		t.Fatalf("expected eng.client to remain nil until FinalizeProfileSecuritySetup")
	}

	// 2. Finalize Alice with secret + paranoid + coverTraffic=false + passphrase + recovery
	polAlice := models.ProfileSecurityPolicy{
		PrivacyMode:         PrivacyModeSecret,
		ContentSecurity:     models.ContentSecurityPresetConfig(models.ContentSecurityPresetParanoid),
		CoverTrafficEnabled: false,
		LockMode:            models.LockModePassphrase,
		AutoLockTimeoutSec:  models.AutoLock5Min,
	}
	rawPolAlice, _ := json.Marshal(polAlice)
	if err := eng.FinalizeProfileSecuritySetup("alice", models.BBS_NETWORK_TAG, string(rawPolAlice), "pass-alice", "rec-alice"); err != nil {
		t.Fatalf("FinalizeProfileSecuritySetup alice: %v", err)
	}
	if eng.client == nil || eng.client.TorMgr == nil {
		t.Fatalf("expected active client and TorMgr after FinalizeProfileSecuritySetup")
	}
	if !eng.client.TorMgr.IsStrictTorOnly() {
		t.Fatalf("expected StrictTorOnly=true for secret profile alice")
	}
	if eng.client.IsCoverTrafficEnabled() {
		t.Fatalf("expected CoverTrafficEnabled=false for alice")
	}

	// 3. Create Bob with normal + balanced + coverTraffic=true
	if _, err := eng.CreateAccountDeferred("bob", "", "Public", models.BBS_NETWORK_TAG); err != nil {
		t.Fatalf("CreateAccountDeferred bob: %v", err)
	}
	polBob := models.ProfileSecurityPolicy{
		PrivacyMode:         PrivacyModeNormal,
		ContentSecurity:     models.ContentSecurityPresetConfig(models.ContentSecurityPresetBalanced),
		CoverTrafficEnabled: true,
		LockMode:            models.LockModeNone,
		AutoLockTimeoutSec:  models.AutoLockNever,
	}
	rawPolBob, _ := json.Marshal(polBob)
	if err := eng.FinalizeProfileSecuritySetup("bob", models.BBS_NETWORK_TAG, string(rawPolBob), "", ""); err != nil {
		t.Fatalf("FinalizeProfileSecuritySetup bob: %v", err)
	}
	if eng.client.TorMgr.IsStrictTorOnly() {
		t.Fatalf("expected StrictTorOnly=false for normal profile bob")
	}
	if !eng.client.IsCoverTrafficEnabled() {
		t.Fatalf("expected CoverTrafficEnabled=true for bob")
	}

	// 4. Lock active profile and unlock Alice with passphrase & recovery password
	eng.LockActiveProfile()
	if eng.client != nil {
		t.Fatalf("expected client nil after LockActiveProfile")
	}
	// Clear Alice DEK to simulate cold start
	storage.ClearProfileDEK(storage.ResolveProfileDBPathForNetwork("alice", models.BBS_NETWORK_TAG))
	if !eng.IsProfileLocked("alice", models.BBS_NETWORK_TAG) {
		t.Fatalf("expected alice to report locked")
	}
	if err := eng.UnlockProfileWithPassphrase("alice", models.BBS_NETWORK_TAG, "wrong"); err == nil {
		t.Fatalf("expected wrong passphrase to fail")
	}
	if err := eng.UnlockProfileWithRecovery("alice", models.BBS_NETWORK_TAG, "rec-alice"); err != nil {
		t.Fatalf("UnlockProfileWithRecovery failed: %v", err)
	}
	if eng.client == nil || !eng.client.TorMgr.IsStrictTorOnly() {
		t.Fatalf("expected alice unlocked with StrictTorOnly=true restored")
	}
}
