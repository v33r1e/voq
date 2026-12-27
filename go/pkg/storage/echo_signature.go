package storage

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"nostr_bbs/pkg/models"
)

var echoSigMu sync.Mutex

func echoSignatureConfigPath() string {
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
	return filepath.Join(dir, "echo_signature.json")
}

// LoadEchoSignatureConfig returns the persisted Echo signature settings,
// defaulting to random slogan enabled with no custom text.
func LoadEchoSignatureConfig() models.EchoSignatureConfig {
	echoSigMu.Lock()
	defer echoSigMu.Unlock()

	cfg := models.EchoSignatureConfig{
		RandomEnabled: false,
		CustomText:    "",
	}
	path := echoSignatureConfigPath()
	if path == "" {
		return cfg
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return cfg
	}
	var loaded models.EchoSignatureConfig
	if err := json.Unmarshal(data, &loaded); err == nil {
		cfg.RandomEnabled = loaded.RandomEnabled
		cfg.CustomText = strings.TrimSpace(loaded.CustomText)
	}
	return cfg
}

// SaveEchoSignatureConfig persists the Echo signature settings to disk.
func SaveEchoSignatureConfig(randomEnabled bool, customText string) error {
	echoSigMu.Lock()
	defer echoSigMu.Unlock()

	path := echoSignatureConfigPath()
	if path == "" {
		return fmt.Errorf("data directory is not configured")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	cfg := models.EchoSignatureConfig{
		RandomEnabled: randomEnabled,
		CustomText:    strings.TrimSpace(customText),
	}
	raw, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, raw, 0600)
}
