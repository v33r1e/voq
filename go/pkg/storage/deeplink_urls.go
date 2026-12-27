package storage

import (
	"strings"

	"nostr_bbs/pkg/models"
)

// SyncStateKeyDeepLinkWebURL stores ONLY the latest active Nostr/Nsite
// deep-link web-bridge base URL (no historical list needed).
const SyncStateKeyDeepLinkWebURL = "deeplink_web_url"

// GetActiveDeepLinkWebURL returns the currently active HTTPS base URL for
// generating new shareable deep-link web-bridge URLs, falling back to DefaultDeepLinkWebBaseURL.
func (ps *ProfileStorage) GetActiveDeepLinkWebURL() string {
	if ps != nil && ps.DB != nil {
		raw := strings.TrimSpace(ps.GetSyncStateText(SyncStateKeyDeepLinkWebURL))
		if norm, err := models.NormalizeDeepLinkWebBaseURL(raw); err == nil && norm != "" {
			lower := strings.ToLower(norm)
			if !strings.HasSuffix(lower, ".nsite.lol") && lower != "https://nsite.lol" {
				return norm
			}
		}
	}
	return models.DefaultDeepLinkWebBaseURL
}

// SetActiveDeepLinkWebURL validates and overwrites the active HTTPS web-bridge URL
// with the latest URL (e.g. from a verified Kind 30099 manifest).
func (ps *ProfileStorage) SetActiveDeepLinkWebURL(incoming string) (string, error) {
	norm, err := models.NormalizeDeepLinkWebBaseURL(incoming)
	if err != nil {
		return ps.GetActiveDeepLinkWebURL(), err
	}
	if ps != nil && ps.DB != nil {
		if err := ps.SaveSyncStateText(SyncStateKeyDeepLinkWebURL, norm); err != nil {
			return norm, err
		}
	}
	return norm, nil
}
