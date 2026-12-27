package core

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"nostr_bbs/pkg/models"
	"nostr_bbs/pkg/onboarding"
	"nostr_bbs/pkg/storage"
)

// TestRegression_NetworkProfileSecurityAndLegacyMatrix covers:
// 1. Legacy old-format profile (db.key without enc_dek_*.json) opening & switching
// 2. Non-main secret network -> main network switching (areas & directory isolation)
// 3. Multiple security modes in the same network (none, passphrase+recovery, keystore_biometric)
// 4. Desktop per-profile key isolation on ResetDatabaseMasterKey
func TestRegression_NetworkProfileSecurityAndLegacyMatrix(t *testing.T) {
	tmpDir, mkErr := os.MkdirTemp("", "reg_matrix_*")
	if mkErr != nil {
		t.Fatalf("MkdirTemp: %v", mkErr)
	}
	storage.SetBaseDataDir(tmpDir)
	t.Cleanup(func() {
		storage.ClearAllProfileDEKs()
		storage.SetBaseDataDir("")
		_ = os.RemoveAll(tmpDir)
	})

	origDisablePersist := storage.DisableDBKeyDiskPersistence
	t.Cleanup(func() { storage.DisableDBKeyDiskPersistence = origDisablePersist })

	eng := &Engine{
		dataDir:     tmpDir,
		cachedUsers: make(map[string]onboarding.DiscoveredUser),
	}
	t.Cleanup(func() { eng.Close() })

	// --- 1. Legacy old-format profile (shared db.key, no enc_dek_<profile>.json) ---
	storage.DisableDBKeyDiskPersistence = false
	legacyKey := make([]byte, 32)
	if _, err := rand.Read(legacyKey); err != nil {
		t.Fatalf("rand.Read: %v", err)
	}
	if err := os.WriteFile(filepath.Join(tmpDir, "db.key"), []byte(hex.EncodeToString(legacyKey)), 0600); err != nil {
		t.Fatalf("write legacy db.key: %v", err)
	}
	storage.SetGlobalDatabaseKey(hex.EncodeToString(legacyKey))

	if _, err := eng.CreateAccount("legacy_user", "VOQ.BBS", models.BBS_NETWORK_TAG); err != nil {
		t.Fatalf("CreateAccount legacy_user: %v", err)
	}
	if err := eng.SelectAccount("legacy_user", "VOQ.BBS", models.BBS_NETWORK_TAG); err != nil {
		t.Fatalf("SelectAccount legacy_user: %v", err)
	}
	if eng.IsProfileLocked("legacy_user", models.BBS_NETWORK_TAG) {
		t.Fatal("legacy_user without enc_dek should not be locked")
	}
	mainDBPath := storage.ResolveProfileDBPathForNetwork("legacy_user", models.BBS_NETWORK_TAG)
	if st, err := storage.NewProfileStorageWithNetwork("legacy_user", models.BBS_NETWORK_TAG); err == nil {
		_ = st.SaveDirectoryEntry(models.DirectoryEntry{
			PubKey:     strings.Repeat("11", 32),
			Nick:       "main_dir_peer",
			NetworkKey: models.BBS_NETWORK_TAG,
			UpdatedAt:  1700000000,
		})
		_ = st.Close()
	}

	// --- 2. Non-main secret network -> main network switching ---
	secretNet := "reg_secret_alpha_net"
	if err := eng.SwitchProfile("legacy_user", secretNet); err != nil {
		t.Fatalf("SwitchProfile to secretNet: %v", err)
	}
	if st, err := storage.NewProfileStorageWithNetwork("legacy_user", secretNet); err == nil {
		_ = st.SaveDirectoryEntry(models.DirectoryEntry{
			PubKey:     strings.Repeat("22", 32),
			Nick:       "alpha_dir_peer",
			NetworkKey: secretNet,
			UpdatedAt:  1700000001,
		})
		_ = st.Close()
	}
	alphaDir := eng.GetDirectoryJSON()
	if !strings.Contains(alphaDir, "alpha_dir_peer") || strings.Contains(alphaDir, "main_dir_peer") {
		t.Fatalf("secretNet directory isolation mismatch: %s", alphaDir)
	}

	// Switch back from non-main network to main network
	if err := eng.SwitchProfile("legacy_user", models.BBS_NETWORK_TAG); err != nil {
		t.Fatalf("SwitchProfile back to main network: %v", err)
	}
	mainAreas := eng.GetAreasJSON()
	if !strings.Contains(mainAreas, "NETMAIL") || !strings.Contains(mainAreas, "NOSTR.GENERAL") {
		t.Fatalf("expected main network default areas after switch, got: %s", mainAreas)
	}
	mainDir := eng.GetDirectoryJSON()
	if !strings.Contains(mainDir, "main_dir_peer") || strings.Contains(mainDir, "alpha_dir_peer") {
		t.Fatalf("main network directory isolation mismatch after switch: %s", mainDir)
	}

	// --- 3. Security mode: Passphrase + Recovery ---
	if _, err := eng.CreateAccountDeferred("bob_pass", "", "VOQ.BBS", models.BBS_NETWORK_TAG); err != nil {
		t.Fatalf("CreateAccountDeferred bob_pass: %v", err)
	}
	bobPol, _ := json.Marshal(models.ProfileSecurityPolicy{
		PrivacyMode:         PrivacyModeSecret,
		ContentSecurity:     models.ContentSecurityPresetConfig(models.ContentSecurityPresetParanoid),
		LockMode:            models.LockModePassphrase,
		AutoLockTimeoutSec:  models.AutoLock5Min,
		CoverTrafficEnabled: true,
	})
	if err := eng.FinalizeProfileSecuritySetupWithoutStart("bob_pass", models.BBS_NETWORK_TAG, string(bobPol), "pass1234", "rec5678"); err != nil {
		t.Fatalf("FinalizeProfileSecuritySetupWithoutStart bob_pass: %v", err)
	}
	eng.ClearProfileDEKForProfile("bob_pass", models.BBS_NETWORK_TAG)
	if !eng.IsProfileLocked("bob_pass", models.BBS_NETWORK_TAG) {
		t.Fatal("bob_pass must be locked after setup")
	}
	if err := eng.SwitchProfile("bob_pass", models.BBS_NETWORK_TAG); err == nil {
		t.Fatal("expected SwitchProfile to fail on locked bob_pass without unlock")
	}
	if err := eng.UnlockProfileWithPassphrase("bob_pass", models.BBS_NETWORK_TAG, "wrong"); err == nil {
		t.Fatal("expected wrong passphrase to fail")
	}
	if err := eng.UnlockProfileWithPassphrase("bob_pass", models.BBS_NETWORK_TAG, "pass1234"); err != nil {
		t.Fatalf("UnlockProfileWithPassphrase failed: %v", err)
	}
	if err := eng.SelectAccount("bob_pass", "VOQ.BBS", models.BBS_NETWORK_TAG); err != nil {
		t.Fatalf("SelectAccount bob_pass after unlock failed: %v", err)
	}
	gotPol := eng.GetProfileSecurityPolicy()
	if gotPol.PrivacyMode != PrivacyModeSecret || gotPol.ContentSecurity.Preset != models.ContentSecurityPresetParanoid || !gotPol.CoverTrafficEnabled {
		t.Fatalf("unexpected bob_pass policy: %+v", gotPol)
	}
	eng.LockActiveProfile()
	if err := eng.UnlockProfileWithRecovery("bob_pass", models.BBS_NETWORK_TAG, "rec5678"); err != nil {
		t.Fatalf("UnlockProfileWithRecovery failed: %v", err)
	}

	// --- 4. Security mode: Android KeyStore Biometric (no disk db.key) ---
	storage.DisableDBKeyDiskPersistence = true
	if _, err := eng.CreateAccountDeferred("carol_bio", "", "VOQ.BBS", models.BBS_NETWORK_TAG); err != nil {
		t.Fatalf("CreateAccountDeferred carol_bio: %v", err)
	}
	bioKey := make([]byte, 32)
	if _, err := rand.Read(bioKey); err != nil {
		t.Fatalf("rand.Read bioKey: %v", err)
	}
	bioKeyHex := hex.EncodeToString(bioKey)
	if err := eng.RekeyAndSetProfileDEKHex("carol_bio", models.BBS_NETWORK_TAG, bioKeyHex); err != nil {
		t.Fatalf("RekeyAndSetProfileDEKHex: %v", err)
	}
	carolPol, _ := json.Marshal(models.ProfileSecurityPolicy{
		PrivacyMode:         "standard",
		ContentSecurity:     models.ContentSecurityPresetConfig(models.ContentSecurityPresetBalanced),
		LockMode:            models.LockModeKeyStoreBiometric,
		AutoLockTimeoutSec:  models.AutoLock1Min,
		CoverTrafficEnabled: false,
	})
	if err := eng.FinalizeProfileSecuritySetupWithoutStart("carol_bio", models.BBS_NETWORK_TAG, string(carolPol), "", "bio_rec_999"); err != nil {
		t.Fatalf("FinalizeProfileSecuritySetupWithoutStart carol_bio: %v", err)
	}
	carolDBPath := storage.ResolveProfileDBPathForNetwork("carol_bio", models.BBS_NETWORK_TAG)
	if _, err := os.Stat(storage.ProfileDBKeyPath(carolDBPath)); !os.IsNotExist(err) {
		t.Fatalf("Android mode must not persist plaintext db_carol_bio.key on disk")
	}
	eng.ClearProfileDEKForProfile("carol_bio", models.BBS_NETWORK_TAG)
	if !eng.IsProfileLocked("carol_bio", models.BBS_NETWORK_TAG) {
		t.Fatal("carol_bio must report locked after DEK cleared from memory")
	}

	// --- 5. Desktop per-profile key isolation: resetting bob_pass must not break legacy_user ---
	storage.DisableDBKeyDiskPersistence = false
	if _, err := ResetDatabaseMasterKey("bob_pass", models.BBS_NETWORK_TAG); err != nil {
		t.Fatalf("ResetDatabaseMasterKey bob_pass: %v", err)
	}
	if eng.IsProfileLocked("bob_pass", models.BBS_NETWORK_TAG) {
		t.Fatal("bob_pass should not remain locked after ResetDatabaseMasterKey")
	}
	if _, err := os.Stat(mainDBPath); err != nil {
		t.Fatalf("legacy_user DB missing: %v", err)
	}
	if err := eng.SelectAccount("legacy_user", "VOQ.BBS", models.BBS_NETWORK_TAG); err != nil {
		t.Fatalf("legacy_user broken after ResetDatabaseMasterKey on bob_pass: %v", err)
	}
	eng.Close()
}

// TestRegression_NegativeAndChaosUserActions simulates erratic / out-of-order user clicks
// and malformed inputs (empty/traversal names, double-locks, wrong passwords, rapid network
// ping-pong, unauthenticated calls, and corrupted enc_dek metadata).
func TestRegression_NegativeAndChaosUserActions(t *testing.T) {
	tmpDir, mkErr := os.MkdirTemp("", "reg_matrix_*")
	if mkErr != nil {
		t.Fatalf("MkdirTemp: %v", mkErr)
	}
	storage.SetBaseDataDir(tmpDir)
	t.Cleanup(func() {
		storage.ClearAllProfileDEKs()
		storage.SetBaseDataDir("")
		_ = os.RemoveAll(tmpDir)
	})

	eng := &Engine{
		dataDir:     tmpDir,
		cachedUsers: make(map[string]onboarding.DiscoveredUser),
	}
	t.Cleanup(func() { eng.Close() })

	// 1. Calls before any profile is selected / after double LockActiveProfile must not panic
	eng.LockActiveProfile()
	eng.LockActiveProfile()
	_ = eng.GetAreasJSON()
	_ = eng.GetDirectoryJSON()
	_ = eng.GetProfileSecurityPolicyJSON()
	if err := eng.SetProfileSecurityPolicyJSON("{not-valid-json"); err == nil {
		t.Fatal("expected error on invalid policy JSON")
	}

	// 2. Empty and path-traversal profile names must be rejected
	for _, badName := range []string{"", "   ", "../evil", "..\\evil", "foo/bar", "default"} {
		if _, err := eng.CreateAccount(badName, "VOQ.BBS", models.BBS_NETWORK_TAG); err == nil && badName != "default" {
			t.Fatalf("expected CreateAccount(%q) to fail", badName)
		}
		if err := eng.SwitchProfile(badName, models.BBS_NETWORK_TAG); err == nil && badName != "default" {
			t.Fatalf("expected SwitchProfile(%q) to fail", badName)
		}
	}

	// 3. Create normal profile and test idempotent double-select & rapid network ping-pong
	if _, err := eng.CreateAccount("chaos_user", "VOQ.BBS", models.BBS_NETWORK_TAG); err != nil {
		t.Fatalf("CreateAccount chaos_user: %v", err)
	}
	if err := eng.SelectAccount("chaos_user", "VOQ.BBS", models.BBS_NETWORK_TAG); err != nil {
		t.Fatalf("SelectAccount chaos_user: %v", err)
	}
	// Double click same account
	if err := eng.SelectAccount("chaos_user", "VOQ.BBS", models.BBS_NETWORK_TAG); err != nil {
		t.Fatalf("idempotent SelectAccount failed: %v", err)
	}

	// Rapid network ping-pong
	nets := []string{"chaos_net_1", "chaos_net_2", models.BBS_NETWORK_TAG, "chaos_net_1", models.BBS_NETWORK_TAG}
	for _, n := range nets {
		if err := eng.SwitchProfile("chaos_user", n); err != nil {
			t.Fatalf("rapid SwitchProfile(%s) failed: %v", n, err)
		}
	}
	if !strings.Contains(eng.GetAreasJSON(), "NOSTR.GENERAL") {
		t.Fatalf("expected main network areas after rapid ping-pong, got: %s", eng.GetAreasJSON())
	}

	// 4. Passphrase setup negative cases & brute-force / recovery / corrupted enc_dek recovery
	if _, err := eng.CreateAccountDeferred("chaos_locked", "", "VOQ.BBS", models.BBS_NETWORK_TAG); err != nil {
		t.Fatalf("CreateAccountDeferred chaos_locked: %v", err)
	}
	// Malformed policy JSON must fail cleanly
	if err := eng.FinalizeProfileSecuritySetupWithoutStart("chaos_locked", models.BBS_NETWORK_TAG, "{bad", "pw", ""); err == nil {
		t.Fatal("expected FinalizeProfileSecuritySetupWithoutStart to reject malformed JSON")
	}
	// Valid passphrase mode with empty passphrase must fail cleanly
	passPol, _ := json.Marshal(models.ProfileSecurityPolicy{
		PrivacyMode:        PrivacyModeSecret,
		ContentSecurity:    models.ContentSecurityPresetConfig(models.ContentSecurityPresetParanoid),
		LockMode:           models.LockModePassphrase,
		AutoLockTimeoutSec: models.AutoLock5Min,
	})
	if err := eng.FinalizeProfileSecuritySetupWithoutStart("chaos_locked", models.BBS_NETWORK_TAG, string(passPol), "", ""); err == nil {
		t.Fatal("expected passphrase lock without passphrase to fail")
	}
	// Proper setup
	if err := eng.FinalizeProfileSecuritySetupWithoutStart("chaos_locked", models.BBS_NETWORK_TAG, string(passPol), "secret99", "rec99"); err != nil {
		t.Fatalf("FinalizeProfileSecuritySetupWithoutStart chaos_locked: %v", err)
	}
	eng.ClearProfileDEKForProfile("chaos_locked", models.BBS_NETWORK_TAG)

	// Multiple wrong passwords + empty password + wrong recovery, then valid unlock
	for _, attempt := range []string{"", "123", "wrong1", "wrong2"} {
		if err := eng.UnlockProfileWithPassphrase("chaos_locked", models.BBS_NETWORK_TAG, attempt); err == nil {
			t.Fatalf("expected wrong/empty passphrase %q to fail", attempt)
		}
		if err := eng.UnlockProfileWithRecovery("chaos_locked", models.BBS_NETWORK_TAG, attempt); err == nil {
			t.Fatalf("expected wrong/empty recovery %q to fail", attempt)
		}
	}
	if err := eng.UnlockProfileWithPassphrase("chaos_locked", models.BBS_NETWORK_TAG, "secret99"); err != nil {
		t.Fatalf("valid unlock after failed attempts failed: %v", err)
	}

	// 5. Corrupted enc_dek_<profile>.json must not panic and RecreateProfileDatabase must recover cleanly
	eng.ClearProfileDEKForProfile("chaos_locked", models.BBS_NETWORK_TAG)
	dbPath := storage.ResolveProfileDBPathForNetwork("chaos_locked", models.BBS_NETWORK_TAG)
	metaPath := storage.ProfileLockMetadataPath(dbPath)
	if err := os.WriteFile(metaPath, []byte("{corrupted_json"), 0600); err != nil {
		t.Fatalf("corrupt enc_dek: %v", err)
	}
	if err := eng.UnlockProfileWithPassphrase("chaos_locked", models.BBS_NETWORK_TAG, "secret99"); err == nil {
		t.Fatal("expected unlock on corrupted enc_dek to fail cleanly")
	}
	if err := RecreateProfileDatabase("chaos_locked", models.BBS_NETWORK_TAG); err != nil {
		t.Fatalf("RecreateProfileDatabase failed to recover corrupted profile: %v", err)
	}
	if eng.IsProfileLocked("chaos_locked", models.BBS_NETWORK_TAG) {
		t.Fatal("profile should not remain locked after RecreateProfileDatabase")
	}
	if err := eng.SelectAccount("chaos_locked", "VOQ.BBS", models.BBS_NETWORK_TAG); err != nil {
		t.Fatalf("SelectAccount after RecreateProfileDatabase failed: %v", err)
	}
	eng.Close()
}

// TestRegression_CancelAndCrashMidProcess simulates user cancellations, mid-flow aborts,
// power-off during rekey/metadata write, and process restarts on the same data directory.
func TestRegression_CancelAndCrashMidProcess(t *testing.T) {
	tmpDir, mkErr := os.MkdirTemp("", "reg_matrix_*")
	if mkErr != nil {
		t.Fatalf("MkdirTemp: %v", mkErr)
	}
	storage.SetBaseDataDir(tmpDir)
	t.Cleanup(func() {
		storage.ClearAllProfileDEKs()
		storage.SetBaseDataDir("")
		_ = os.RemoveAll(tmpDir)
	})

	eng := &Engine{
		dataDir:     tmpDir,
		cachedUsers: make(map[string]onboarding.DiscoveredUser),
	}

	// 1. User starts deferred registration, then cancels / kills app before FinalizeProfileSecuritySetup
	if _, err := eng.CreateAccountDeferred("aborted_reg", "", "VOQ.BBS", models.BBS_NETWORK_TAG); err != nil {
		t.Fatalf("CreateAccountDeferred aborted_reg: %v", err)
	}
	// Cancel / close without finalizing: client must remain nil, profile not locked
	if eng.client != nil {
		t.Fatal("deferred registration must not start client before Finalize")
	}
	if eng.IsProfileLocked("aborted_reg", models.BBS_NETWORK_TAG) {
		t.Fatal("aborted deferred profile without enc_dek should not report locked")
	}
	eng.Close()

	// 2. Simulate phone reboot / fresh Engine instance after aborted registration
	eng2 := &Engine{
		dataDir:     tmpDir,
		cachedUsers: make(map[string]onboarding.DiscoveredUser),
	}
	if err := eng2.SelectAccount("aborted_reg", "VOQ.BBS", models.BBS_NETWORK_TAG); err != nil {
		t.Fatalf("SelectAccount on previously aborted profile after restart failed: %v", err)
	}

	// 3. Setup passphrase lock, then simulate power-off (new Engine + cleared in-memory DEKs)
	passPol, _ := json.Marshal(models.ProfileSecurityPolicy{
		PrivacyMode:        PrivacyModeSecret,
		ContentSecurity:    models.ContentSecurityPresetConfig(models.ContentSecurityPresetParanoid),
		LockMode:           models.LockModePassphrase,
		AutoLockTimeoutSec: models.AutoLockImmediate,
	})
	if err := eng2.FinalizeProfileSecuritySetupWithoutStart("aborted_reg", models.BBS_NETWORK_TAG, string(passPol), "reboot_pw", "reboot_rec"); err != nil {
		t.Fatalf("FinalizeProfileSecuritySetupWithoutStart: %v", err)
	}
	eng2.Close()
	storage.ClearAllProfileDEKs()

	// 4. Fresh Engine after "phone turned off" while locked: must stay locked and reject direct open
	eng3 := &Engine{
		dataDir:     tmpDir,
		cachedUsers: make(map[string]onboarding.DiscoveredUser),
	}
	defer eng3.Close()
	if !eng3.IsProfileLocked("aborted_reg", models.BBS_NETWORK_TAG) {
		t.Fatal("profile must remain locked after process restart")
	}
	if err := eng3.SwitchProfile("aborted_reg", models.BBS_NETWORK_TAG); err == nil {
		t.Fatal("SwitchProfile must fail on locked profile after restart")
	}
	// User cancels unlock twice (no-op), then unlocks with recovery
	if err := eng3.UnlockProfileWithRecovery("aborted_reg", models.BBS_NETWORK_TAG, "reboot_rec"); err != nil {
		t.Fatalf("UnlockProfileWithRecovery after restart failed: %v", err)
	}

	// 5. Simulate power-off mid-rekey: .rekey.bak left behind while primary DB was removed/partial
	dbPath := storage.ResolveProfileDBPathForNetwork("aborted_reg", models.BBS_NETWORK_TAG)
	dek, ok := storage.GetProfileDEK(dbPath)
	if !ok || len(dek) == 0 {
		t.Fatal("expected unlocked DEK in memory")
	}
	bakPath := dbPath + ".rekey.bak"
	rawDB, err := os.ReadFile(dbPath)
	if err != nil {
		t.Fatalf("read dbPath: %v", err)
	}
	if err := os.WriteFile(bakPath, rawDB, 0600); err != nil {
		t.Fatalf("write .rekey.bak: %v", err)
	}
	// Simulate primary DB missing/deleted mid-rekey
	_ = os.Remove(dbPath)
	if err := storage.RecoverFromRekeyBackupIfNeeded(dbPath, dek); err != nil {
		t.Fatalf("RecoverFromRekeyBackupIfNeeded failed: %v", err)
	}
	if _, err := os.Stat(dbPath); err != nil {
		t.Fatalf("expected dbPath restored from .rekey.bak: %v", err)
	}
	if err := eng3.SelectAccount("aborted_reg", "VOQ.BBS", models.BBS_NETWORK_TAG); err != nil {
		t.Fatalf("SelectAccount after rekey backup recovery failed: %v", err)
	}
	eng3.Close()
}


