package storage

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"nostr_bbs/pkg/models"
)

// legacyPrivacyModeFile mirrors core.PrivacyModeConfig without creating an import cycle.
type legacyPrivacyModeFile struct {
	Mode       string `json:"privacy_mode"`
	Configured bool   `json:"privacy_mode_configured"`
}

// loadLegacyGlobalPrivacyMode reads privacy_mode.json from baseDir (if present).
func loadLegacyGlobalPrivacyMode(baseDir string) (mode string, configured bool) {
	if baseDir == "" {
		baseDir = getBaseDataDir()
	}
	if baseDir == "" {
		return "normal", false
	}
	data, err := os.ReadFile(filepath.Join(baseDir, "privacy_mode.json"))
	if err != nil {
		return "normal", false
	}
	var loaded legacyPrivacyModeFile
	if err := json.Unmarshal(data, &loaded); err != nil {
		return "normal", false
	}
	if strings.EqualFold(strings.TrimSpace(loaded.Mode), "secret") {
		return "secret", loaded.Configured
	}
	return "normal", loaded.Configured
}

// GetProfileSecurityPolicy loads a profile's security policy from the encrypted profile_security table.
func (s *SQLiteDB) GetProfileSecurityPolicy(profileName string) (models.ProfileSecurityPolicy, bool, error) {
	if s == nil || s.db == nil {
		return models.DefaultProfileSecurityPolicy(false), false, fmt.Errorf("database is not open")
	}
	var (
		privacyMode           string
		privacyModeConfigured int
		csJSON                string
		coverTraffic          int
		lockMode              string
		autoLockSec           int
		securityConfigured    int
	)
	err := s.db.QueryRow(`
		SELECT privacy_mode, privacy_mode_configured, content_security_json,
		       cover_traffic_enabled, lock_mode, auto_lock_timeout_sec, security_configured
		FROM profile_security
		WHERE LOWER(profile_name) = LOWER(?)
		LIMIT 1
	`, profileName).Scan(
		&privacyMode, &privacyModeConfigured, &csJSON,
		&coverTraffic, &lockMode, &autoLockSec, &securityConfigured,
	)
	if err == sql.ErrNoRows {
		return models.DefaultProfileSecurityPolicy(false), false, nil
	}
	if err != nil {
		return models.DefaultProfileSecurityPolicy(false), false, err
	}

	isSecret := strings.EqualFold(strings.TrimSpace(privacyMode), "secret")
	csCfg := models.DefaultContentSecurityConfig(isSecret)
	if strings.TrimSpace(csJSON) != "" && strings.TrimSpace(csJSON) != "{}" {
		var parsed models.ContentSecurityConfig
		if uErr := json.Unmarshal([]byte(csJSON), &parsed); uErr == nil {
			csCfg = models.NormalizeContentSecurityConfig(parsed)
		}
	}

	policy := models.NormalizeProfileSecurityPolicy(models.ProfileSecurityPolicy{
		PrivacyMode:           privacyMode,
		PrivacyModeConfigured: privacyModeConfigured != 0,
		ContentSecurity:       csCfg,
		CoverTrafficEnabled:   coverTraffic != 0,
		LockMode:              lockMode,
		AutoLockTimeoutSec:    autoLockSec,
		SecurityConfigured:    securityConfigured != 0,
	})
	return policy, true, nil
}

// SaveProfileSecurityPolicy persists a profile's security policy into the encrypted profile_security table.
func (s *SQLiteDB) SaveProfileSecurityPolicy(profileName string, policy models.ProfileSecurityPolicy) error {
	if s == nil || s.db == nil {
		return fmt.Errorf("database is not open")
	}
	cleanName := strings.TrimSpace(profileName)
	if cleanName == "" {
		return fmt.Errorf("profile name is required")
	}
	norm := models.NormalizeProfileSecurityPolicy(policy)
	csRaw, err := json.Marshal(norm.ContentSecurity)
	if err != nil {
		return err
	}
	boolToInt := func(b bool) int {
		if b {
			return 1
		}
		return 0
	}

	// Preserve existing casing if a row already exists case-insensitively.
	var existingName string
	if err := s.db.QueryRow(`SELECT profile_name FROM profile_security WHERE LOWER(profile_name) = LOWER(?) LIMIT 1`, cleanName).Scan(&existingName); err == nil && existingName != "" {
		cleanName = existingName
	}

	_, err = s.db.Exec(`
		INSERT INTO profile_security (
			profile_name, privacy_mode, privacy_mode_configured, content_security_json,
			cover_traffic_enabled, lock_mode, auto_lock_timeout_sec, security_configured, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(profile_name) DO UPDATE SET
			privacy_mode = excluded.privacy_mode,
			privacy_mode_configured = excluded.privacy_mode_configured,
			content_security_json = excluded.content_security_json,
			cover_traffic_enabled = excluded.cover_traffic_enabled,
			lock_mode = excluded.lock_mode,
			auto_lock_timeout_sec = excluded.auto_lock_timeout_sec,
			security_configured = excluded.security_configured,
			updated_at = excluded.updated_at
	`,
		cleanName,
		norm.PrivacyMode,
		boolToInt(norm.PrivacyModeConfigured),
		string(csRaw),
		boolToInt(norm.CoverTrafficEnabled),
		norm.LockMode,
		norm.AutoLockTimeoutSec,
		boolToInt(norm.SecurityConfigured),
		time.Now().Unix(),
	)
	return err
}

// LoadOrInheritProfileSecurityPolicy returns the profile's persisted security policy,
// or inherits legacy global privacy_mode.json + content_security.json on first open.
func (s *SQLiteDB) LoadOrInheritProfileSecurityPolicy(profileName, baseDataDir string) (models.ProfileSecurityPolicy, error) {
	policy, found, err := s.GetProfileSecurityPolicy(profileName)
	if err != nil {
		return policy, err
	}
	if found {
		return policy, nil
	}

	// Legacy profile: inherit current global settings once and persist into the profile DB.
	mode, configured := loadLegacyGlobalPrivacyMode(baseDataDir)
	isSecret := mode == "secret"
	csCfg := LoadContentSecurityConfig(isSecret)
	inherited := models.NormalizeProfileSecurityPolicy(models.ProfileSecurityPolicy{
		PrivacyMode:           mode,
		PrivacyModeConfigured: configured,
		ContentSecurity:       csCfg,
		CoverTrafficEnabled:   true,
		LockMode:              models.LockModeNone,
		AutoLockTimeoutSec:    models.AutoLockNever,
		SecurityConfigured:    configured,
	})
	if saveErr := s.SaveProfileSecurityPolicy(profileName, inherited); saveErr != nil {
		return inherited, saveErr
	}
	return inherited, nil
}

// GetProfileSecurityPolicy returns the active profile's security policy (inheriting global defaults if needed).
func (ps *ProfileStorage) GetProfileSecurityPolicy() (models.ProfileSecurityPolicy, error) {
	if ps == nil || ps.DB == nil {
		return models.DefaultProfileSecurityPolicy(false), fmt.Errorf("profile storage is not open")
	}
	return ps.DB.LoadOrInheritProfileSecurityPolicy(ps.ProfileName, getBaseDataDir())
}

// SaveProfileSecurityPolicy persists updated security policies for this profile.
func (ps *ProfileStorage) SaveProfileSecurityPolicy(policy models.ProfileSecurityPolicy) error {
	if ps == nil || ps.DB == nil {
		return fmt.Errorf("profile storage is not open")
	}
	return ps.DB.SaveProfileSecurityPolicy(ps.ProfileName, policy)
}

// ResolveProfileDBPathForNetwork returns the SQLite DB path for profileName in netKey.
func ResolveProfileDBPathForNetwork(profileName, netKey string) string {
	dataDir := GetNetworkStorageDir(netKey)
	return ResolveProfileDBPath(dataDir, profileName)
}
