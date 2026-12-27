package client

import (
	"nostr_bbs/pkg/models"
	"nostr_bbs/pkg/storage"
)

// GetContentSecurityConfig returns the active profile's content security policy,
// falling back to global config or Paranoid defaults in secret mode.
func (c *NostrClient) GetContentSecurityConfig(secretMode bool) models.ContentSecurityConfig {
	if c != nil && c.Storage != nil {
		if pol, err := c.Storage.GetProfileSecurityPolicy(); err == nil {
			return pol.ContentSecurity
		}
	}
	return storage.LoadContentSecurityConfig(secretMode)
}

// SetContentSecurityConfig persists updated content security settings for the active profile.
func (c *NostrClient) SetContentSecurityConfig(cfg models.ContentSecurityConfig) error {
	if c != nil && c.Storage != nil {
		if pol, err := c.Storage.GetProfileSecurityPolicy(); err == nil {
			pol.ContentSecurity = models.NormalizeContentSecurityConfig(cfg)
			return c.Storage.SaveProfileSecurityPolicy(pol)
		}
	}
	return storage.SaveContentSecurityConfig(cfg)
}

// ResolveSenderTrustTier determines the trust tier for an incoming message or attachment.
func (c *NostrClient) ResolveSenderTrustTier(senderPubkey string, isGroupOrEcho bool) string {
	if c != nil && c.Storage != nil && senderPubkey != "" {
		if c.Storage.IsContactOrHasChat(senderPubkey) {
			return models.TrustTierTrusted
		}
	}
	if isGroupOrEcho {
		return models.TrustTierGroups
	}
	return models.TrustTierStrangers
}
