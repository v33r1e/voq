package core

import (
	"encoding/json"

	"nostr_bbs/pkg/models"
	"nostr_bbs/pkg/storage"
)

// GetEchoSignatureSettings returns the persisted Echo auto-signature preferences.
func (e *Engine) GetEchoSignatureSettings() models.EchoSignatureConfig {
	return storage.LoadEchoSignatureConfig()
}

// GetEchoSignatureSettingsJSON returns the Echo auto-signature preferences as JSON.
func (e *Engine) GetEchoSignatureSettingsJSON() string {
	cfg := storage.LoadEchoSignatureConfig()
	raw, err := json.Marshal(cfg)
	if err != nil {
		return `{"echo_sig_random_enabled":false,"echo_sig_custom_text":""}`
	}
	return string(raw)
}

// SetEchoSignatureSettings persists the Echo auto-signature preferences.
func (e *Engine) SetEchoSignatureSettings(randomEnabled bool, customText string) error {
	return storage.SaveEchoSignatureConfig(randomEnabled, customText)
}
