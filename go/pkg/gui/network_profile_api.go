package gui

import (
	"encoding/json"
	"fmt"

	"nostr_bbs/pkg/client"
	"nostr_bbs/pkg/models"
)

// GetDefaultNetworkConfig returns JSON describing the active build profile's default network and areas.
func GetDefaultNetworkConfig(lang string) string {
	defKey := models.DefaultNetworkKey()
	cfg := map[string]interface{}{
		"buildChannel": models.EffectiveBuildChannel(),
		"isTest":       models.IsTestChannel(),
		"networkKey":   defKey,
		"networkName":  models.DefaultNetworkName(),
		"defaultArea":  models.DefaultGeneralArea(lang),
		"isEncrypted":  models.IsEncryptedNetwork(defKey),
		"defaultAreas": models.DefaultEchoAreas(lang),
	}
	b, _ := json.Marshal(cfg)
	return string(b)
}

// ValidateAndBuildSecretNetworkInvite verifies sender membership and builds an ngold://secret-net URI.
func ValidateAndBuildSecretNetworkInvite(c *client.NostrClient, name, key string) (string, error) {
	if c == nil {
		return "", fmt.Errorf("client is not initialized")
	}
	return c.BuildSecretNetworkInvite(name, key)
}

// ParseSecretNetworkInvite parses and validates a ngold://secret-net URI.
func ParseSecretNetworkInvite(uri string) (*models.SecretNetworkInvite, error) {
	return models.ParseSecretNetworkInviteURI(uri)
}
