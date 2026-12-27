package models

import "strings"

const (
	LockModeNone              = "none"
	LockModeKeyStore          = "keystore"
	LockModeKeyStoreBiometric = "keystore_biometric"
	LockModePassphrase        = "passphrase"
	LockModeRecovery          = "recovery"

	AutoLockImmediate = 0
	AutoLock1Min      = 60
	AutoLock5Min      = 300
	AutoLock15Min     = 900
	AutoLockNever     = -1
)

// ProfileSecurityPolicy stores per-profile privacy, content security, cover traffic,
// and access lock settings inside the profile's encrypted SQLite database.
type ProfileSecurityPolicy struct {
	PrivacyMode           string                `json:"privacy_mode"`
	PrivacyModeConfigured bool                  `json:"privacy_mode_configured"`
	ContentSecurity       ContentSecurityConfig `json:"content_security"`
	CoverTrafficEnabled   bool                  `json:"cover_traffic_enabled"`
	LockMode              string                `json:"lock_mode"`
	AutoLockTimeoutSec    int                   `json:"auto_lock_timeout_sec"`
	SecurityConfigured    bool                  `json:"security_configured"`
}

// DEKSlot holds one wrapped copy of a profile's 256-bit database encryption key.
type DEKSlot struct {
	Mode          string `json:"mode"`
	SaltHex       string `json:"salt_hex,omitempty"`
	IVB64         string `json:"iv_b64,omitempty"`
	WrappedDEKB64 string `json:"wrapped_dek_b64,omitempty"`
	KeyAlias      string `json:"key_alias,omitempty"`
}

// ProfileLockMetadata is stored alongside nostr_<profile>.db as enc_dek_<profile>.json
// and contains only non-secret envelope metadata required before DB decryption.
type ProfileLockMetadata struct {
	Version            int      `json:"version"`
	ProfileName        string   `json:"profile_name"`
	LockMode           string   `json:"lock_mode"`
	AutoLockTimeoutSec int      `json:"auto_lock_timeout_sec"`
	PrimarySlot        *DEKSlot `json:"primary_slot,omitempty"`
	RecoverySlot       *DEKSlot `json:"recovery_slot,omitempty"`
}

// DefaultProfileSecurityPolicy returns safe defaults for a profile.
func DefaultProfileSecurityPolicy(secretMode bool) ProfileSecurityPolicy {
	mode := "normal"
	if secretMode {
		mode = "secret"
	}
	return ProfileSecurityPolicy{
		PrivacyMode:           mode,
		PrivacyModeConfigured: false,
		ContentSecurity:       DefaultContentSecurityConfig(secretMode),
		CoverTrafficEnabled:   true,
		LockMode:              LockModeNone,
		AutoLockTimeoutSec:    AutoLockNever,
		SecurityConfigured:    false,
	}
}

// NormalizeLockMode canonicalizes a lock mode string.
func NormalizeLockMode(mode string) string {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case LockModeKeyStore:
		return LockModeKeyStore
	case LockModeKeyStoreBiometric:
		return LockModeKeyStoreBiometric
	case LockModePassphrase:
		return LockModePassphrase
	default:
		return LockModeNone
	}
}

// NormalizeProfileSecurityPolicy clamps and normalizes all fields of a ProfileSecurityPolicy.
func NormalizeProfileSecurityPolicy(p ProfileSecurityPolicy) ProfileSecurityPolicy {
	if strings.EqualFold(strings.TrimSpace(p.PrivacyMode), "secret") {
		p.PrivacyMode = "secret"
	} else {
		p.PrivacyMode = "normal"
	}
	p.ContentSecurity = NormalizeContentSecurityConfig(p.ContentSecurity)
	p.LockMode = NormalizeLockMode(p.LockMode)
	if p.AutoLockTimeoutSec < -1 {
		p.AutoLockTimeoutSec = AutoLockNever
	}
	return p
}

// HasRecoverySlot reports whether the lock metadata includes an active recovery password slot.
func (m *ProfileLockMetadata) HasRecoverySlot() bool {
	return m != nil && m.RecoverySlot != nil && m.RecoverySlot.WrappedDEKB64 != ""
}
