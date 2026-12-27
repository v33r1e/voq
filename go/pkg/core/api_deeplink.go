package core

import (
	"encoding/json"
	"fmt"
	"strings"

	"nostr_bbs/pkg/models"
)

// ResolveDeepLinkJSON parses and resolves a voq:// or known Nsite web-bridge URI
// against the active client and saved secret networks, returning JSON suitable for
// both Desktop and Android/gomobile callers.
func (e *Engine) ResolveDeepLinkJSON(rawURI string) string {
	e.mu.RLock()
	c := e.client
	e.mu.RUnlock()
	if c == nil {
		return `{"ok":false,"error":"client not initialized"}`
	}
	res, err := c.ResolveDeepLink(rawURI)
	if err != nil {
		payload := map[string]interface{}{
			"ok":            false,
			"error":         err.Error(),
			"access_denied": res != nil && res.AccessDenied,
		}
		if res != nil {
			payload["resolution"] = res
		}
		b, _ := json.Marshal(payload)
		return string(b)
	}
	b, _ := json.Marshal(map[string]interface{}{
		"ok":         true,
		"resolution": res,
	})
	return string(b)
}

// BuildShareDeepLinkJSON builds both canonical voq:// and active Nsite web-bridge URLs
// for a user, echo conference, or post. Never wraps secret-net keys.
func (e *Engine) BuildShareDeepLinkJSON(kind, targetID, areaOrHint string) string {
	e.mu.RLock()
	c := e.client
	e.mu.RUnlock()
	if c == nil {
		return `{"ok":false,"error":"client not initialized"}`
	}

	kindNorm := strings.ToLower(strings.TrimSpace(kind))
	if (kindNorm == models.DeepLinkTypeEcho || kindNorm == models.DeepLinkTypePost) && !models.IsDefaultNetwork(c.NetworkKey) {
		var subj, body string
		if kindNorm == models.DeepLinkTypePost {
			if msg := c.FindCachedPost(targetID, areaOrHint); msg != nil {
				subj = msg.Subj
				body = msg.Body
			}
		}
		shareText := models.BuildSecretShareText(subj, body, c.ActiveDeepLinkWebURL())
		b, _ := json.Marshal(map[string]interface{}{
			"ok":                      true,
			"voq_uri":                 "",
			"web_url":                 shareText,
			"share_text":              shareText,
			"secret_network_redacted": true,
		})
		return string(b)
	}

	var voqURI string
	var err error
	switch kindNorm {
	case models.DeepLinkTypeUser:
		voqURI, err = models.BuildUserDeepLink(targetID, areaOrHint)
	case models.DeepLinkTypeEcho:
		voqURI, err = models.BuildEchoDeepLink(targetID, c.NetworkKey)
	case models.DeepLinkTypePost:
		voqURI, err = models.BuildPostDeepLink(targetID, areaOrHint, c.NetworkKey)
	default:
		err = fmt.Errorf("unsupported share link type: %s", kind)
	}
	if err != nil {
		b, _ := json.Marshal(map[string]interface{}{"ok": false, "error": err.Error()})
		return string(b)
	}

	webURL, _ := c.BuildShareableDeepLink(voqURI, true)
	b, _ := json.Marshal(map[string]interface{}{
		"ok":      true,
		"voq_uri": voqURI,
		"web_url": webURL,
	})
	return string(b)
}

// FetchPostByID dispatches a single-shot Nostr REQ by event ID over the active transport/Tor.
func (e *Engine) FetchPostByID(eventID string) bool {
	e.mu.RLock()
	c := e.client
	e.mu.RUnlock()
	if c == nil {
		return false
	}
	return c.FetchPostByID(eventID)
}
