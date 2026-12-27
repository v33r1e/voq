package core

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"nostr_bbs/pkg/client"
	"nostr_bbs/pkg/logger"
	"nostr_bbs/pkg/storage"
)

const (
	PrivacyModeNormal = "normal"
	PrivacyModeSecret = "secret"
)

// PrivacyModeConfig persists the user's operating privacy mode choice.
type PrivacyModeConfig struct {
	Mode       string `json:"privacy_mode"`
	Configured bool   `json:"privacy_mode_configured"`
}

func normalizePrivacyMode(mode string) string {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case PrivacyModeSecret:
		return PrivacyModeSecret
	default:
		return PrivacyModeNormal
	}
}

func (e *Engine) privacyConfigPathLocked() string {
	dir := e.privacyDataDir
	if dir == "" {
		dir = storage.GetBaseDataDir()
	}
	if dir == "" {
		dir = os.Getenv("NOSTR_BBS_DATA_DIR")
	}
	if dir == "" {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			dir = filepath.Join(home, ".nostr_bbs")
		}
	}
	if dir == "" {
		return ""
	}
	return filepath.Join(dir, "privacy_mode.json")
}

func (e *Engine) savePrivacyModeToDiskLocked(cfg PrivacyModeConfig) error {
	path := e.privacyConfigPathLocked()
	if path == "" {
		return fmt.Errorf("data directory is not configured")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, raw, 0600)
}

func (e *Engine) ensurePrivacyModeLoaded() PrivacyModeConfig {
	e.privacyMu.Lock()
	defer e.privacyMu.Unlock()
	if e.privacyModeLoaded {
		return PrivacyModeConfig{
			Mode:       normalizePrivacyMode(e.privacyMode),
			Configured: e.privacyModeConfigured,
		}
	}
	path := e.privacyConfigPathLocked()
	cfg := PrivacyModeConfig{Mode: PrivacyModeNormal, Configured: false}
	if path != "" {
		if data, err := os.ReadFile(path); err == nil {
			var loaded PrivacyModeConfig
			if err := json.Unmarshal(data, &loaded); err == nil {
				cfg.Mode = normalizePrivacyMode(loaded.Mode)
				cfg.Configured = loaded.Configured
			}
		}
	}
	e.privacyMode = cfg.Mode
	e.privacyModeConfigured = cfg.Configured
	e.privacyModeLoaded = true
	return cfg
}

// GetPrivacyMode returns the active profile's operating mode ("secret" or "normal"),
// falling back to global privacy_mode.json when no profile client is active.
func (e *Engine) GetPrivacyMode() string {
	if e == nil {
		return PrivacyModeNormal
	}
	e.mu.RLock()
	c := e.client
	e.mu.RUnlock()
	if c != nil && c.Storage != nil {
		if pol, err := c.Storage.GetProfileSecurityPolicy(); err == nil {
			return normalizePrivacyMode(pol.PrivacyMode)
		}
	}
	return e.ensurePrivacyModeLoaded().Mode
}

// IsPrivacyModeConfigured reports whether the active profile (or global fallback) has an explicit mode choice.
func (e *Engine) IsPrivacyModeConfigured() bool {
	if e == nil {
		return false
	}
	e.mu.RLock()
	c := e.client
	e.mu.RUnlock()
	if c != nil && c.Storage != nil {
		if pol, err := c.Storage.GetProfileSecurityPolicy(); err == nil {
			return pol.PrivacyModeConfigured
		}
	}
	return e.ensurePrivacyModeLoaded().Configured
}

// SetPrivacyMode persists the operating mode ("secret" or "normal") for the active profile
// (or global fallback if no profile is open), marks it configured, and applies the Tor policy.
func (e *Engine) SetPrivacyMode(mode string) error {
	if e == nil {
		return fmt.Errorf("engine is nil")
	}
	trimmed := strings.ToLower(strings.TrimSpace(mode))
	if trimmed != PrivacyModeSecret && trimmed != PrivacyModeNormal {
		return fmt.Errorf("invalid privacy mode %q: expected %q or %q", mode, PrivacyModeNormal, PrivacyModeSecret)
	}

	e.mu.RLock()
	c := e.client
	e.mu.RUnlock()

	if c != nil && c.Storage != nil {
		pol, err := c.Storage.GetProfileSecurityPolicy()
		if err == nil {
			pol.PrivacyMode = trimmed
			pol.PrivacyModeConfigured = true
			if saveErr := c.Storage.SaveProfileSecurityPolicy(pol); saveErr != nil {
				return saveErr
			}
		}
	}

	cfg := PrivacyModeConfig{
		Mode:       trimmed,
		Configured: true,
	}

	e.privacyMu.Lock()
	err := e.savePrivacyModeToDiskLocked(cfg)
	if err == nil {
		e.privacyMode = cfg.Mode
		e.privacyModeConfigured = true
		e.privacyModeLoaded = true
	}
	e.privacyMu.Unlock()
	if err != nil && (c == nil || c.Storage == nil) {
		return err
	}

	e.applyPrivacyModeToClient(c, true)
	logger.Log("CORE", "Privacy mode set to %s (configured=true)", cfg.Mode)
	return nil
}

// ApplyPrivacyMode applies the persisted privacy mode to the currently active client.
func (e *Engine) ApplyPrivacyMode() {
	if e == nil {
		return
	}
	e.ensurePrivacyModeLoaded()
	e.mu.RLock()
	c := e.client
	e.mu.RUnlock()
	e.applyPrivacyModeToClient(c, false)
}

func (e *Engine) applyPrivacyModeToClient(c *client.NostrClient, reconnect bool) {
	if e == nil || c == nil || c.TorMgr == nil {
		return
	}
	mode := e.GetPrivacyMode()
	isSecret := mode == PrivacyModeSecret
	c.TorMgr.SetStrictTorOnly(isSecret)
	if isSecret {
		c.TorMgr.ProbeTor()
	}
	if reconnect {
		c.ReconnectAllRelays()
	}
}

// CanSendOverCurrentTransport reports whether outbound messaging/calls are permitted in the current mode.
// In normal mode this is always true. In secret mode this is true only when Tor is running.
func (e *Engine) CanSendOverCurrentTransport() bool {
	if e == nil {
		return true
	}
	if e.GetPrivacyMode() != PrivacyModeSecret {
		return true
	}
	e.mu.RLock()
	c := e.client
	e.mu.RUnlock()
	if c == nil || c.TorMgr == nil {
		return false
	}
	return c.TorMgr.CheckTorAvailability()
}
