package gui

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"nostr_bbs/pkg/client"
	"nostr_bbs/pkg/core"
	"nostr_bbs/pkg/models"
)

// ExtractEncryptedMediaURL locates either a Blossom encrypted media URL or a
// nostr-media:// relay-chunked media URL from a message's MediaAttachment, tags, or body.
func ExtractEncryptedMediaURL(msg *models.Message) (rawURL string, fileName string) {
	if msg == nil {
		return "", ""
	}
	if msg.MediaAttachment != nil && msg.MediaAttachment.URL != "" {
		rawURL = msg.MediaAttachment.URL
		fileName = msg.MediaAttachment.FileName
		return rawURL, fileName
	}
	if msg.Tags != nil {
		for _, t := range msg.Tags {
			if len(t) >= 2 && (t[0] == "url" || t[0] == "attachment" || t[0] == "image" || t[0] == "imeta") && core.IsEncryptedMediaURL(t[1]) {
				rawURL = t[1]
				if len(t) >= 3 && t[2] != "" {
					fileName = strings.TrimPrefix(t[2], "name:")
				}
				return rawURL, fileName
			}
		}
	}
	for _, word := range strings.Fields(msg.Body) {
		if core.IsEncryptedMediaURL(word) {
			return word, fileName
		}
	}
	return "", fileName
}

// BuildAttachmentErrorJSON builds the structured JSON error response returned by
// goSaveAttachment when a background download fails, including blossom_blocked
// and can_request_relay metadata when Blossom is unreachable.
func BuildAttachmentErrorJSON(errMsg string, blossomBlocked bool, canRequestRelay bool) string {
	payload := map[string]interface{}{
		"ok":    false,
		"error": errMsg,
	}
	if blossomBlocked {
		payload["blossom_blocked"] = true
		payload["can_request_relay"] = canRequestRelay
	}
	b, _ := json.Marshal(payload)
	return string(b)
}

// ClassifyBlossomDownloadError reports whether err indicates Blossom is blocked
// and whether the recipient is eligible to request relay re-delivery (DM <= 50 MiB).
func ClassifyBlossomDownloadError(err error, msg *models.Message) (blossomBlocked bool, canRequestRelay bool) {
	if err == nil || !errors.Is(err, core.ErrBlossomBlocked) {
		return false, false
	}
	blossomBlocked = true
	if msg == nil {
		return true, false
	}
	isGroupOrEcho := msg.IsGroupChat || strings.EqualFold(msg.Type, "ECHOMAIL")
	if isGroupOrEcho {
		return true, false
	}
	if msg.MediaAttachment != nil && msg.MediaAttachment.Size > core.MaxRelayMediaBytes {
		return true, false
	}
	return true, true
}

// CheckBlossomAvailabilityJSON runs a bounded parallel Blossom reachability check
// and returns the JSON payload for the Desktop GUI.
func CheckBlossomAvailabilityJSON(c *client.NostrClient, serversOverride ...string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	status := c.CheckBlossomAvailabilityWithServers(ctx, serversOverride)
	b, _ := json.Marshal(status)
	return string(b)
}

// GetMediaTransportModeJSON returns the current media transport mode ("auto" or "relay_only") as JSON.
func GetMediaTransportModeJSON(c *client.NostrClient) string {
	mode := "auto"
	if c != nil {
		if c.Storage != nil && c.Storage.DataDir != "" {
			if raw, err := os.ReadFile(filepath.Join(c.Storage.DataDir, "media_transport_mode.json")); err == nil {
				var cfg struct {
					Mode string `json:"mode"`
				}
				if json.Unmarshal(raw, &cfg) == nil && (cfg.Mode == "auto" || cfg.Mode == "relay_only") {
					c.SetMediaTransportMode(cfg.Mode)
					mode = cfg.Mode
				}
			}
		}
		if mode == "auto" {
			mode = c.GetMediaTransportMode()
		}
	}
	b, _ := json.Marshal(map[string]interface{}{
		"ok":   true,
		"mode": mode,
	})
	return string(b)
}

// SetMediaTransportModeJSON updates and persists the media transport mode ("auto" or "relay_only").
func SetMediaTransportModeJSON(c *client.NostrClient, mode string) string {
	if c == nil {
		return `{"ok": false, "error": "client is not initialized"}`
	}
	norm := strings.ToLower(strings.TrimSpace(mode))
	if norm != "auto" && norm != "relay_only" {
		return `{"ok": false, "error": "invalid media transport mode; expected 'auto' or 'relay_only'"}`
	}
	c.SetMediaTransportMode(norm)
	if c.Storage != nil && c.Storage.DataDir != "" {
		_ = os.MkdirAll(c.Storage.DataDir, 0700)
		raw, _ := json.Marshal(map[string]string{"mode": norm})
		_ = os.WriteFile(filepath.Join(c.Storage.DataDir, "media_transport_mode.json"), raw, 0600)
	}
	b, _ := json.Marshal(map[string]interface{}{
		"ok":   true,
		"mode": c.GetMediaTransportMode(),
	})
	return string(b)
}

// RequestMediaViaRelaysJSON sends an authenticated E2E media_relay_request to the sender of msgID.
func RequestMediaViaRelaysJSON(c *client.NostrClient, msgID string) string {
	if c == nil {
		return `{"ok": false, "error": "client is not initialized"}`
	}
	if err := c.RequestMediaViaRelays(msgID); err != nil {
		b, _ := json.Marshal(map[string]interface{}{
			"ok":    false,
			"error": err.Error(),
		})
		return string(b)
	}
	return `{"ok": true}`
}

// isKnownClientAttachmentPath reports whether targetPath matches an attachment path
// already referenced by a message or transfer owned by this client session.
func isKnownClientAttachmentPath(c *client.NostrClient, targetPath string) bool {
	if c == nil {
		return false
	}
	return c.HasAttachmentPath(targetPath)
}
