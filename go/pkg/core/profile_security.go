package core

import (
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"

	"nostr_bbs/pkg/logger"
	"nostr_bbs/pkg/models"
	"nostr_bbs/pkg/security"
	"nostr_bbs/pkg/storage"
)

// SetDisableDBKeyDiskPersistence disables writing plaintext db.key / db_<profile>.key files to disk (e.g. on mobile).
func SetDisableDBKeyDiskPersistence(disable bool) {
	storage.DisableDBKeyDiskPersistence = disable
}

// GetProfileSecurityPolicy returns the active profile's security policy,
// falling back to global defaults when no profile client is active.
func (e *Engine) GetProfileSecurityPolicy() models.ProfileSecurityPolicy {
	if e != nil {
		e.mu.RLock()
		c := e.client
		e.mu.RUnlock()
		if c != nil && c.Storage != nil {
			if pol, err := c.Storage.GetProfileSecurityPolicy(); err == nil {
				return pol
			}
		}
	}
	return models.DefaultProfileSecurityPolicy(e != nil && e.GetPrivacyMode() == PrivacyModeSecret)
}

// GetProfileSecurityPolicyJSON returns the active profile's security policy serialized as JSON.
func (e *Engine) GetProfileSecurityPolicyJSON() string {
	raw, err := json.Marshal(e.GetProfileSecurityPolicy())
	if err != nil {
		return "{}"
	}
	return string(raw)
}

// SetProfileSecurityPolicy persists and immediately applies an updated security policy
// to the active profile.
func (e *Engine) SetProfileSecurityPolicy(policy models.ProfileSecurityPolicy) error {
	if e == nil {
		return fmt.Errorf("engine is nil")
	}
	norm := models.NormalizeProfileSecurityPolicy(policy)
	e.mu.RLock()
	c := e.client
	e.mu.RUnlock()
	if c == nil || c.Storage == nil {
		return fmt.Errorf("no active profile")
	}
	if err := c.Storage.SaveProfileSecurityPolicy(norm); err != nil {
		return err
	}

	isSecret := normalizePrivacyMode(norm.PrivacyMode) == PrivacyModeSecret
	if c.TorMgr != nil {
		c.TorMgr.SetStrictTorOnly(isSecret)
		if isSecret {
			c.TorMgr.ProbeTor()
		}
		c.ReconnectAllRelays()
	}
	c.SetCoverTrafficEnabled(norm.CoverTrafficEnabled)

	e.privacyMu.Lock()
	e.privacyMode = normalizePrivacyMode(norm.PrivacyMode)
	e.privacyModeConfigured = norm.PrivacyModeConfigured
	e.privacyModeLoaded = true
	e.privacyMu.Unlock()
	return nil
}

// SetProfileSecurityPolicyJSON parses rawJSON and applies it to the active profile.
func (e *Engine) SetProfileSecurityPolicyJSON(rawJSON string) error {
	var pol models.ProfileSecurityPolicy
	if err := json.Unmarshal([]byte(rawJSON), &pol); err != nil {
		return err
	}
	return e.SetProfileSecurityPolicy(pol)
}

// FinalizeProfileSecuritySetup persists the initial security configuration for a newly created
// (deferred) profile, optionally enables passphrase + recovery slots, and only then activates
// the client and starts relays.
func (e *Engine) FinalizeProfileSecuritySetup(profileName, netKey, rawPolicyJSON, passphrase, recoveryPassphrase string) error {
	return e.finalizeProfileSecurityInternal(profileName, netKey, rawPolicyJSON, passphrase, recoveryPassphrase, true)
}

// FinalizeProfileSecuritySetupWithoutStart persists initial security configuration and DEK slots
// without starting a second core.Engine client (used by Desktop GUI which manages its own NostrClient).
func (e *Engine) FinalizeProfileSecuritySetupWithoutStart(profileName, netKey, rawPolicyJSON, passphrase, recoveryPassphrase string) error {
	return e.finalizeProfileSecurityInternal(profileName, netKey, rawPolicyJSON, passphrase, recoveryPassphrase, false)
}

func (e *Engine) finalizeProfileSecurityInternal(profileName, netKey, rawPolicyJSON, passphrase, recoveryPassphrase string, activateClient bool) error {
	if e == nil {
		return fmt.Errorf("engine is nil")
	}
	sanKey := models.SanitizeNetworkKey(netKey)
	if sanKey == "" {
		sanKey = models.BBS_NETWORK_TAG
	}

	var pol models.ProfileSecurityPolicy
	if strings.TrimSpace(rawPolicyJSON) != "" {
		if err := json.Unmarshal([]byte(rawPolicyJSON), &pol); err != nil {
			return fmt.Errorf("invalid security policy JSON: %w", err)
		}
	} else {
		pol = models.DefaultProfileSecurityPolicy(false)
	}
	pol.SecurityConfigured = true
	pol.PrivacyModeConfigured = true
	if strings.TrimSpace(passphrase) != "" && pol.LockMode == models.LockModeNone {
		pol.LockMode = models.LockModePassphrase
	}
	pol = models.NormalizeProfileSecurityPolicy(pol)
	if pol.LockMode == models.LockModePassphrase && strings.TrimSpace(passphrase) == "" {
		return fmt.Errorf("passphrase cannot be empty when passphrase lock mode is selected")
	}

	st, err := storage.NewProfileStorageWithNetwork(profileName, sanKey)
	if err != nil {
		return fmt.Errorf("failed to open profile storage: %w", err)
	}
	dbPath := st.DBPath
	if err := st.SaveProfileSecurityPolicy(pol); err != nil {
		_ = st.Close()
		return err
	}
	_ = st.Close()

	if pol.LockMode == models.LockModeKeyStoreBiometric {
		meta, _ := storage.LoadProfileLockMetadata(dbPath)
		if meta == nil {
			meta = &models.ProfileLockMetadata{ProfileName: profileName}
		}
		meta.LockMode = models.LockModeKeyStoreBiometric
		meta.AutoLockTimeoutSec = pol.AutoLockTimeoutSec
		meta.PrimarySlot = &models.DEKSlot{Mode: models.LockModeKeyStoreBiometric}
		if err := storage.SaveProfileLockMetadata(dbPath, meta); err != nil {
			return err
		}
	} else if strings.TrimSpace(passphrase) != "" {
		if err := storage.SetProfilePassphraseLock(dbPath, profileName, passphrase, pol.AutoLockTimeoutSec); err != nil {
			return err
		}
	}
	if strings.TrimSpace(recoveryPassphrase) != "" {
		if err := storage.SetProfileRecoverySlot(dbPath, profileName, recoveryPassphrase); err != nil {
			return err
		}
	}

	if !activateClient {
		return nil
	}
	return e.SelectAccount(profileName, "", sanKey)
}

// LockActiveProfile stops the active client, destroys in-memory keys/DEK, and clears the active session.
func (e *Engine) LockActiveProfile() {
	if e == nil {
		return
	}
	e.mu.Lock()
	c := e.client
	prof := e.currentProf
	net := e.currentNet
	e.client = nil
	e.currentProf = ""
	e.currentNet = ""
	e.mu.Unlock()

	var dbPath string
	if c != nil {
		if c.Storage != nil {
			dbPath = c.Storage.DBPath
		}
		c.Close()
	}
	if dbPath == "" && prof != "" {
		dbPath = storage.ResolveProfileDBPathForNetwork(prof, net)
	}
	if dbPath != "" {
		storage.ClearProfileDEK(dbPath)
	}
	logger.Log("CORE", "Locked active profile %s", prof)
}

// UnlockProfileDEKWithPassphrase unwraps a passphrase-protected profile DEK into memory without starting a client.
func (e *Engine) UnlockProfileDEKWithPassphrase(profileName, netKey, passphrase string) error {
	if e == nil {
		return fmt.Errorf("engine is nil")
	}
	sanKey := models.SanitizeNetworkKey(netKey)
	if sanKey == "" {
		sanKey = models.BBS_NETWORK_TAG
	}
	dbPath := storage.ResolveProfileDBPathForNetwork(profileName, sanKey)
	_, err := storage.UnwrapProfileWithPassphrase(dbPath, passphrase)
	return err
}

// UnlockProfileWithPassphrase unwraps a passphrase-protected profile DEK and activates the profile.
func (e *Engine) UnlockProfileWithPassphrase(profileName, netKey, passphrase string) error {
	if err := e.UnlockProfileDEKWithPassphrase(profileName, netKey, passphrase); err != nil {
		return err
	}
	sanKey := models.SanitizeNetworkKey(netKey)
	if sanKey == "" {
		sanKey = models.BBS_NETWORK_TAG
	}
	return e.SelectAccount(profileName, "", sanKey)
}

// UnlockProfileDEKWithRecovery unwraps a profile DEK using its Recovery Password slot without starting a client.
func (e *Engine) UnlockProfileDEKWithRecovery(profileName, netKey, recoveryPassphrase string) error {
	if e == nil {
		return fmt.Errorf("engine is nil")
	}
	sanKey := models.SanitizeNetworkKey(netKey)
	if sanKey == "" {
		sanKey = models.BBS_NETWORK_TAG
	}
	dbPath := storage.ResolveProfileDBPathForNetwork(profileName, sanKey)
	_, err := storage.UnwrapProfileWithRecovery(dbPath, recoveryPassphrase)
	return err
}

// UnlockProfileWithRecovery unwraps a profile DEK using its Recovery Password slot and activates the profile.
func (e *Engine) UnlockProfileWithRecovery(profileName, netKey, recoveryPassphrase string) error {
	if err := e.UnlockProfileDEKWithRecovery(profileName, netKey, recoveryPassphrase); err != nil {
		return err
	}
	sanKey := models.SanitizeNetworkKey(netKey)
	if sanKey == "" {
		sanKey = models.BBS_NETWORK_TAG
	}
	return e.SelectAccount(profileName, "", sanKey)
}

// SetProfileRecoveryPassword adds or updates the recovery_slot for an unlocked profile.
func (e *Engine) SetProfileRecoveryPassword(profileName, netKey, recoveryPassphrase string) error {
	if e == nil {
		return fmt.Errorf("engine is nil")
	}
	if strings.TrimSpace(recoveryPassphrase) == "" {
		return nil
	}
	dbPath := e.ResolveProfileDBPath(profileName, netKey)
	return storage.SetProfileRecoverySlot(dbPath, profileName, recoveryPassphrase)
}

// IsProfileLocked reports whether the specified profile requires unlock before opening.
func (e *Engine) IsProfileLocked(profileName, netKey string) bool {
	sanKey := models.SanitizeNetworkKey(netKey)
	if sanKey == "" {
		sanKey = models.BBS_NETWORK_TAG
	}
	return storage.IsProfileLocked(storage.ResolveProfileDBPathForNetwork(profileName, sanKey))
}

// GetProfileLockInfoJSON returns JSON describing lock_mode, auto_lock_timeout_sec, locked, and has_recovery.
func (e *Engine) GetProfileLockInfoJSON(profileName, netKey string) string {
	sanKey := models.SanitizeNetworkKey(netKey)
	if sanKey == "" {
		sanKey = models.BBS_NETWORK_TAG
	}
	dbPath := storage.ResolveProfileDBPathForNetwork(profileName, sanKey)
	meta, _ := storage.LoadProfileLockMetadata(dbPath)
	lockMode := models.LockModeNone
	autoLock := models.AutoLockNever
	hasRecovery := false
	if meta != nil {
		lockMode = meta.LockMode
		autoLock = meta.AutoLockTimeoutSec
		hasRecovery = meta.HasRecoverySlot()
	}
	out, _ := json.Marshal(map[string]interface{}{
		"lock_mode":             lockMode,
		"auto_lock_timeout_sec": autoLock,
		"locked":                storage.IsProfileLocked(dbPath),
		"has_recovery":          hasRecovery,
	})
	return string(out)
}

// ResolveProfileDBPath returns the resolved SQLite path for a profile and network.
func (e *Engine) ResolveProfileDBPath(profileName, netKey string) string {
	sanKey := models.SanitizeNetworkKey(netKey)
	if sanKey == "" {
		sanKey = models.BBS_NETWORK_TAG
	}
	return storage.ResolveProfileDBPathForNetwork(profileName, sanKey)
}

// SetProfileDEKHex decodes a hex DEK (e.g. unwrapped by Android KeyStore) and stores it in off-heap SplitSecret memory.
func (e *Engine) SetProfileDEKHex(profileName, netKey, keyHex string) error {
	raw, err := hex.DecodeString(strings.TrimSpace(keyHex))
	if err != nil || len(raw) < 16 {
		return fmt.Errorf("invalid profile DEK hex")
	}
	defer security.ZeroBytes(raw)
	dbPath := e.ResolveProfileDBPath(profileName, netKey)
	return storage.SetProfileDEK(dbPath, raw)
}

// RekeyAndSetProfileDEKHex safely rekeys an existing profile DB onto a fresh DEK (e.g., when enabling
// Android KeyStore biometric protection on an existing profile) and registers it in SplitSecret memory.
func (e *Engine) RekeyAndSetProfileDEKHex(profileName, netKey, keyHex string) error {
	raw, err := hex.DecodeString(strings.TrimSpace(keyHex))
	if err != nil || len(raw) < 16 {
		return fmt.Errorf("invalid profile DEK hex")
	}
	defer security.ZeroBytes(raw)
	dbPath := e.ResolveProfileDBPath(profileName, netKey)

	// Close active client if it currently holds this profile DB open.
	if e != nil {
		e.mu.RLock()
		isActive := e.client != nil && strings.EqualFold(e.currentProf, profileName)
		e.mu.RUnlock()
		if isActive {
			e.LockActiveProfile()
		}
	}
	return storage.SetProfileKeyStoreLock(dbPath, profileName, raw, models.AutoLock5Min)
}

// ClearProfileDEKForProfile destroys the in-memory DEK for a specific profile.
func (e *Engine) ClearProfileDEKForProfile(profileName, netKey string) {
	dbPath := e.ResolveProfileDBPath(profileName, netKey)
	storage.ClearProfileDEK(dbPath)
}
