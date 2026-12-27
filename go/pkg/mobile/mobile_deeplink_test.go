package mobile

import (
	"encoding/json"
	"strings"
	"testing"

	"nostr_bbs/pkg/models"
)

func TestMobileDeepLinkBridge(t *testing.T) {
	e := NewEngine()
	// Before init, returns structured error JSON
	raw := e.ResolveDeepLinkJSON("voq://echo/RU.VOQ.GENERAL")
	var resp map[string]interface{}
	if err := json.Unmarshal([]byte(raw), &resp); err != nil {
		t.Fatalf("invalid JSON from ResolveDeepLinkJSON: %v (%s)", err, raw)
	}
	if ok, _ := resp["ok"].(bool); ok {
		t.Fatalf("expected ok=false before init, got %v", resp)
	}

	// Verify model helper round-trip for mobile secret-network denial check
	evID := strings.Repeat("d", 64)
	uri, err := models.BuildPostDeepLink(evID, "SECRET.ROOM", "unowned_secret_key")
	if err != nil {
		t.Fatalf("BuildPostDeepLink failed: %v", err)
	}
	if !strings.Contains(uri, "net=") || strings.Contains(uri, "unowned_secret_key") {
		t.Fatalf("unexpected secret post URI: %q", uri)
	}
}
