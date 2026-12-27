package core

import (
	"encoding/json"
	"path/filepath"

	"nostr_bbs/pkg/media"
	"nostr_bbs/pkg/models"
	"nostr_bbs/pkg/storage"
)

// GetAllowedDownloadRoots returns resolved download root directories for media serving and file open checks.
func GetAllowedDownloadRoots() []string {
	var candidates []string
	if base := storage.GetBaseDataDir(); base != "" {
		candidates = append(candidates,
			filepath.Join(base, models.DOWNLOAD_DIR),
		)
		if matches, err := filepath.Glob(filepath.Join(base, "networks", "*", models.DOWNLOAD_DIR)); err == nil {
			candidates = append(candidates, matches...)
		}
	}
	for _, prefix := range []string{".", "..", filepath.Join("..", ".."), filepath.Join("..", "..", "..")} {
		candidates = append(candidates, filepath.Join(prefix, models.DOWNLOAD_DIR))
		if matches, err := filepath.Glob(filepath.Join(prefix, "networks", "*", models.DOWNLOAD_DIR)); err == nil {
			candidates = append(candidates, matches...)
		}
	}

	seen := make(map[string]bool)
	var roots []string
	for _, c := range candidates {
		abs, err := filepath.Abs(c)
		if err != nil {
			continue
		}
		if eval, err := filepath.EvalSymlinks(abs); err == nil {
			abs = eval
		}
		if !seen[abs] {
			seen[abs] = true
			roots = append(roots, abs)
		}
	}
	return roots
}

// ClassifyAttachmentHead inspects leading bytes and filename via pkg/media without exposing pkg/media to GUI.
func ClassifyAttachmentHead(head []byte, filename string) (isExec bool, isActiveWeb bool, spoofed bool, mimeType string) {
	cls := media.ClassifyBytes(head, filename)
	return cls.IsExecutable, cls.IsActiveWeb, cls.Spoofed, cls.MimeType
}

// SanitizeAttachmentFilename strips Bidi/control characters from attachment filenames.
func SanitizeAttachmentFilename(name string) string {
	return media.SanitizeFilename(name)
}

// GetContentSecuritySettings returns the active profile's Content Security configuration,
// falling back to global config if no profile client is active.
func (e *Engine) GetContentSecuritySettings() models.ContentSecurityConfig {
	if e != nil {
		e.mu.RLock()
		c := e.client
		e.mu.RUnlock()
		if c != nil && c.Storage != nil {
			if pol, err := c.Storage.GetProfileSecurityPolicy(); err == nil {
				return pol.ContentSecurity
			}
		}
	}
	secret := e != nil && e.GetPrivacyMode() == PrivacyModeSecret
	return storage.LoadContentSecurityConfig(secret)
}

// GetContentSecuritySettingsJSON returns Content Security settings serialized as JSON.
func (e *Engine) GetContentSecuritySettingsJSON() string {
	cfg := e.GetContentSecuritySettings()
	raw, err := json.Marshal(cfg)
	if err != nil {
		return "{}"
	}
	return string(raw)
}

// SetContentSecuritySettingsJSON parses and persists updated Content Security settings for the active profile.
func (e *Engine) SetContentSecuritySettingsJSON(rawJSON string) error {
	var cfg models.ContentSecurityConfig
	if err := json.Unmarshal([]byte(rawJSON), &cfg); err != nil {
		return err
	}
	norm := models.NormalizeContentSecurityConfig(cfg)
	if e != nil {
		e.mu.RLock()
		c := e.client
		e.mu.RUnlock()
		if c != nil && c.Storage != nil {
			pol, err := c.Storage.GetProfileSecurityPolicy()
			if err != nil {
				pol = models.DefaultProfileSecurityPolicy(e.GetPrivacyMode() == PrivacyModeSecret)
			}
			pol.ContentSecurity = norm
			return c.Storage.SaveProfileSecurityPolicy(pol)
		}
	}
	return storage.SaveContentSecurityConfig(norm)
}

// ApplyContentSecurityPreset applies a named preset (paranoid, balanced, permissive) to the active profile.
func (e *Engine) ApplyContentSecurityPreset(preset string) (models.ContentSecurityConfig, error) {
	cfg := models.ContentSecurityPresetConfig(preset)
	if e != nil {
		e.mu.RLock()
		c := e.client
		e.mu.RUnlock()
		if c != nil && c.Storage != nil {
			pol, err := c.Storage.GetProfileSecurityPolicy()
			if err != nil {
				pol = models.DefaultProfileSecurityPolicy(e.GetPrivacyMode() == PrivacyModeSecret)
			}
			pol.ContentSecurity = cfg
			return cfg, c.Storage.SaveProfileSecurityPolicy(pol)
		}
	}
	err := storage.SaveContentSecurityConfig(cfg)
	return cfg, err
}
