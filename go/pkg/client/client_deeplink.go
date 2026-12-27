package client

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"nostr_bbs/pkg/models"
	"nostr_bbs/pkg/storage"
)

// ErrSecretNetworkAccessDenied is returned when an echo or post deep link targets
// a secret network whose key is not present in the local user's saved networks.
var ErrSecretNetworkAccessDenied = errors.New("secret network access denied: missing network key")

// DeepLinkResolution describes the validated navigation target and access status
// for a parsed VOQ deep link.
type DeepLinkResolution struct {
	DeepLink            *models.DeepLink `json:"deeplink"`
	TargetNetworkKey    string           `json:"target_network_key,omitempty"`
	TargetNetworkName   string           `json:"target_network_name,omitempty"`
	NeedsNetworkSwitch  bool             `json:"needs_network_switch,omitempty"`
	AccessDenied        bool             `json:"access_denied,omitempty"`
	IsKnownPeer         bool             `json:"is_known_peer,omitempty"`
	PostFoundLocally    bool             `json:"post_found_locally,omitempty"`
	PostFetchDispatched bool             `json:"post_fetch_dispatched,omitempty"`
}

// ActiveDeepLinkWebURL returns the single active HTTPS base URL for new web share links.
func (c *NostrClient) ActiveDeepLinkWebURL() string {
	c.mu.RLock()
	st := c.Storage
	c.mu.RUnlock()
	if st != nil {
		return st.GetActiveDeepLinkWebURL()
	}
	return models.DefaultDeepLinkWebBaseURL
}

// BuildShareableDeepLink formats a voq:// URI either as-is or wrapped in the active Nsite web-bridge URL.
func (c *NostrClient) BuildShareableDeepLink(voqURI string, asWeb bool) (string, error) {
	if !asWeb {
		dl, err := models.ParseDeepLink(voqURI)
		if err != nil {
			return "", err
		}
		return dl.Canonical, nil
	}
	return models.BuildDeepLinkWebURL(voqURI, c.ActiveDeepLinkWebURL())
}

// FindSavedNetworkByFingerprint searches the active network, profile saved networks,
// and global saved networks for one whose non-reversible SHA-256 fingerprint matches netHash.
func (c *NostrClient) FindSavedNetworkByFingerprint(netHash string) (key string, name string, found bool) {
	target := strings.ToLower(strings.TrimSpace(netHash))
	if !models.IsValidNetworkFingerprint(target) {
		return "", "", false
	}

	c.mu.RLock()
	activeKey := strings.TrimSpace(c.NetworkKey)
	st := c.Storage
	c.mu.RUnlock()

	if activeKey != "" && models.ComputeNetworkFingerprint(activeKey) == target {
		name = activeKey
		if st != nil {
			for _, sn := range st.Config.SavedNetworks {
				if strings.EqualFold(strings.TrimSpace(sn.Key), activeKey) && strings.TrimSpace(sn.Name) != "" {
					name = sn.Name
					break
				}
			}
		}
		return activeKey, name, true
	}

	if st != nil {
		for _, sn := range st.Config.SavedNetworks {
			k := strings.TrimSpace(sn.Key)
			if k != "" && models.ComputeNetworkFingerprint(k) == target {
				n := strings.TrimSpace(sn.Name)
				if n == "" {
					n = k
				}
				return k, n, true
			}
		}
	}

	for _, sn := range storage.ListSavedNetworksGlobal() {
		k := strings.TrimSpace(sn.Key)
		if k != "" && models.ComputeNetworkFingerprint(k) == target {
			n := strings.TrimSpace(sn.Name)
			if n == "" {
				n = k
			}
			return k, n, true
		}
	}

	return "", "", false
}

// ResolveDeepLink parses rawURI, verifies secret-network access via net_hash (without
// issuing any relay requests if unauthorized), and dispatches a single-shot ids lookup
// over the active relay pool when a public or authorized post is not yet cached locally.
func (c *NostrClient) ResolveDeepLink(rawURI string) (*DeepLinkResolution, error) {
	dl, err := models.ParseDeepLink(rawURI)
	if err != nil {
		return nil, err
	}

	res := &DeepLinkResolution{
		DeepLink: dl,
	}

	switch dl.Type {
	case models.DeepLinkTypeUser:
		c.mu.RLock()
		st := c.Storage
		c.mu.RUnlock()
		if st != nil {
			res.IsKnownPeer = st.IsContactOrHasChat(dl.PubKeyHex)
		}
		return res, nil

	case models.DeepLinkTypeSecretNet:
		return res, nil

	case models.DeepLinkTypeEcho, models.DeepLinkTypePost:
		c.mu.RLock()
		activeKey := strings.TrimSpace(c.NetworkKey)
		c.mu.RUnlock()

		if dl.NetHash != "" {
			key, name, found := c.FindSavedNetworkByFingerprint(dl.NetHash)
			if !found {
				res.AccessDenied = true
				return res, ErrSecretNetworkAccessDenied
			}
			res.TargetNetworkKey = key
			res.TargetNetworkName = name
			res.NeedsNetworkSwitch = !strings.EqualFold(activeKey, key)
		} else {
			res.TargetNetworkKey = models.DefaultNetworkKey()
			res.TargetNetworkName = models.DefaultNetworkName()
			res.NeedsNetworkSwitch = !models.IsDefaultNetwork(activeKey)
		}

		if dl.Type == models.DeepLinkTypePost {
			if !res.NeedsNetworkSwitch {
				if c.hasCachedPost(dl.EventID, dl.Area) {
					res.PostFoundLocally = true
				} else {
					res.PostFetchDispatched = c.FetchPostByID(dl.EventID)
				}
			}
		}
		return res, nil

	default:
		return nil, fmt.Errorf("unsupported deep-link type %q", dl.Type)
	}
}

// FetchPostByID sends a single-shot Nostr REQ by event ID across currently connected relays
// (automatically respecting the active transport / Tor Kill-Switch).
func (c *NostrClient) FetchPostByID(eventID string) bool {
	cleanID := strings.ToLower(strings.TrimSpace(eventID))
	if len(cleanID) != 64 {
		return false
	}

	c.mu.RLock()
	conns := make([]*RelayConnection, 0, len(c.RelayConns))
	for _, rc := range c.RelayConns {
		if rc != nil {
			conns = append(conns, rc)
		}
	}
	c.mu.RUnlock()

	if len(conns) == 0 {
		return false
	}

	subID := fmt.Sprintf("dl_post_%s_%d", cleanID[:8], time.Now().Unix()%100000)
	filter := map[string]interface{}{
		"ids":   []string{cleanID},
		"limit": 1,
	}
	sent := false
	for _, rc := range conns {
		if err := rc.sendRaw([]interface{}{"REQ", subID, filter}); err == nil {
			sent = true
		}
	}
	return sent
}

// FindCachedPost looks up a cached message by event ID (optionally scoped to area first).
func (c *NostrClient) FindCachedPost(eventID, area string) *models.Message {
	cleanID := strings.ToLower(strings.TrimSpace(eventID))
	if cleanID == "" {
		return nil
	}
	c.mu.RLock()
	defer c.mu.RUnlock()

	if area != "" {
		for _, m := range c.AreaRawMessages[area] {
			if m != nil && strings.EqualFold(m.ID, cleanID) {
				cp := *m
				return &cp
			}
		}
	}
	for _, list := range c.AreaRawMessages {
		for _, m := range list {
			if m != nil && strings.EqualFold(m.ID, cleanID) {
				cp := *m
				return &cp
			}
		}
	}
	return nil
}

func (c *NostrClient) hasCachedPost(eventID, area string) bool {
	return c.FindCachedPost(eventID, area) != nil
}
