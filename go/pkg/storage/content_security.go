package storage

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"

	"nostr_bbs/pkg/models"
)

var contentSecMu sync.Mutex

func contentSecurityConfigPath() string {
	dir := GetBaseDataDir()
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
	return filepath.Join(dir, "content_security.json")
}

// LoadContentSecurityConfig returns the persisted Content Security settings,
// or defaults based on whether secret (Tor) mode is active.
func LoadContentSecurityConfig(secretMode bool) models.ContentSecurityConfig {
	contentSecMu.Lock()
	defer contentSecMu.Unlock()

	cfg := models.DefaultContentSecurityConfig(secretMode)
	path := contentSecurityConfigPath()
	if path == "" {
		return cfg
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return cfg
	}
	var loaded models.ContentSecurityConfig
	if err := json.Unmarshal(data, &loaded); err == nil {
		return models.NormalizeContentSecurityConfig(loaded)
	}
	return cfg
}

// SaveContentSecurityConfig persists Content Security settings to disk.
func SaveContentSecurityConfig(cfg models.ContentSecurityConfig) error {
	contentSecMu.Lock()
	defer contentSecMu.Unlock()

	path := contentSecurityConfigPath()
	if path == "" {
		return fmt.Errorf("data directory is not configured")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	normalized := models.NormalizeContentSecurityConfig(cfg)
	raw, err := json.MarshalIndent(normalized, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, raw, 0600)
}
