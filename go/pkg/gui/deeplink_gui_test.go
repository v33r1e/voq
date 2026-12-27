package gui

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func TestDeepLinkQueueAndLocaleKeys(t *testing.T) {
	// 1. Verify pending queue behavior
	SetDeepLinkHandler(nil)
	EnqueueDeepLink("voq://echo/RU.VOQ.GENERAL")
	if got := PeekPendingDeepLink(); got != "voq://echo/RU.VOQ.GENERAL" {
		t.Fatalf("expected queued URI, got %q", got)
	}
	if got := ConsumePendingDeepLink(); got != "voq://echo/RU.VOQ.GENERAL" {
		t.Fatalf("expected consumed URI, got %q", got)
	}
	if got := ConsumePendingDeepLink(); got != "" {
		t.Fatalf("expected empty queue after consume, got %q", got)
	}

	// 2. Verify live handler receives queued and subsequent URIs
	EnqueueDeepLink("voq://user/npub1test")
	var received []string
	SetDeepLinkHandler(func(uri string) {
		received = append(received, uri)
	})
	defer SetDeepLinkHandler(nil)
	EnqueueDeepLink("voq://post/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa")
	if len(received) != 2 {
		t.Fatalf("expected 2 dispatched URIs, got %v", received)
	}

	// 3. Verify all 7 GUI locale JSON files contain required deep-link keys
	langs := []string{"ru", "en", "de", "es", "zh", "pt", "fa"}
	reqKeys := []string{
		"deeplink_secret_access_denied",
		"deeplink_invalid",
		"deeplink_copied_voq",
		"deeplink_copied_web",
		"deeplink_share_btn",
	}
	for _, lang := range langs {
		p := filepath.Join("web", "locales", lang+".json")
		raw, err := os.ReadFile(p)
		if err != nil {
			t.Fatalf("failed reading locale %s: %v", p, err)
		}
		var m map[string]string
		if err := json.Unmarshal(raw, &m); err != nil {
			t.Fatalf("invalid JSON in locale %s: %v", p, err)
		}
		for _, k := range reqKeys {
			if m[k] == "" {
				t.Fatalf("locale %s missing key %q", lang, k)
			}
		}
	}
}

func TestBundledI18nKeyParity(t *testing.T) {
	i18nRaw, err := os.ReadFile(filepath.Join("web", "i18n.js"))
	if err != nil {
		t.Fatalf("failed reading i18n.js: %v", err)
	}
	i18nStr := string(i18nRaw)

	htmlRaw, err := os.ReadFile(filepath.Join("web", "index.html"))
	if err != nil {
		t.Fatalf("failed reading index.html: %v", err)
	}
	htmlStr := string(htmlRaw)

	// Extract all data-i18n* attribute values
	reAttr := regexp.MustCompile(`data-i18n(?:-\w+)?="([^"]+)"`)
	for _, match := range reAttr.FindAllStringSubmatch(htmlStr, -1) {
		key := match[1]
		if !strings.Contains(i18nStr, `"`+key+`":`) && !strings.Contains(i18nStr, key+":") {
			t.Errorf("index.html key %q is missing from web/i18n.js", key)
		}
	}

	appRaw, err := os.ReadFile(filepath.Join("web", "app.js"))
	if err != nil {
		t.Fatalf("failed reading app.js: %v", err)
	}
	reCall := regexp.MustCompile(`\bt\(["']([a-zA-Z0-9_]+)["']`)
	for _, match := range reCall.FindAllStringSubmatch(string(appRaw), -1) {
		key := match[1]
		if !strings.Contains(i18nStr, `"`+key+`":`) && !strings.Contains(i18nStr, key+":") {
			t.Errorf("app.js t(%q) key is missing from web/i18n.js", key)
		}
	}
}

