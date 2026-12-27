package client

import (
	"fmt"
	"strings"

	"nostr_bbs/pkg/models"
	"nostr_bbs/pkg/storage"
)

// SavedNetworkKeys returns all network keys known to the current client/profile,
// including the active NetworkKey, profile SavedNetworks, and global saved networks.
func (c *NostrClient) SavedNetworkKeys() []string {
	c.mu.RLock()
	activeKey := c.NetworkKey
	st := c.Storage
	c.mu.RUnlock()

	seen := make(map[string]bool)
	var keys []string
	addKey := func(k string) {
		k = strings.TrimSpace(k)
		if k == "" {
			return
		}
		lower := strings.ToLower(k)
		if !seen[lower] {
			seen[lower] = true
			keys = append(keys, k)
		}
	}

	addKey(activeKey)
	if st != nil {
		for _, sn := range st.Config.SavedNetworks {
			addKey(sn.Key)
		}
	}
	for _, sn := range storage.ListSavedNetworksGlobal() {
		addKey(sn.Key)
	}
	return keys
}

// BuildSecretNetworkInvite validates that the user belongs to the target secret network
// and constructs a canonical voq://secret-net invite URI.
func (c *NostrClient) BuildSecretNetworkInvite(name, key string) (string, error) {
	if err := models.ValidateSecretNetworkInvite(c.SavedNetworkKeys(), key); err != nil {
		return "", err
	}
	return models.BuildSecretNetworkInviteURI(name, key)
}

func (c *NostrClient) validateOutgoingSecretNetworkLinks(subj, body string, isPrivate bool) error {
	combined := subj + "\n" + body
	if !isPrivate && models.IsDefaultNetwork(c.NetworkKey) && models.ContainsSecretNetworkDeepLink(combined) {
		return fmt.Errorf("secret network links cannot be published in public conferences")
	}
	if !models.ContainsSecretNetworkInvite(combined) {
		return nil
	}
	if !isPrivate {
		return fmt.Errorf("secret network links (voq://secret-net) can only be sent in direct messages")
	}
	invites := models.ExtractSecretNetworkInvites(combined)
	if len(invites) == 0 {
		return fmt.Errorf("invalid secret network link (voq://secret-net)")
	}
	saved := c.SavedNetworkKeys()
	for _, inv := range invites {
		if err := models.ValidateSecretNetworkInvite(saved, inv.Key); err != nil {
			return err
		}
	}
	return nil
}
