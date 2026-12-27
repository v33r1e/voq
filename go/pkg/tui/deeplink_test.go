package tui

import (
	"testing"

	"nostr_bbs/pkg/client"
	"nostr_bbs/pkg/models"
)

func TestTUIDeepLinkLocalizedDenialAndQueue(t *testing.T) {
	SetInitialDeepLink("voq://echo/RU.VOQ.GENERAL")
	if got := ConsumeInitialDeepLink(); got != "voq://echo/RU.VOQ.GENERAL" {
		t.Fatalf("expected initial TUI deep link, got %q", got)
	}
	if got := ConsumeInitialDeepLink(); got != "" {
		t.Fatalf("expected empty after consume, got %q", got)
	}

	// Verify all 7 supported languages return non-empty localized access-denied messages
	langs := []string{"ru", "en", "de", "es", "zh", "pt", "fa"}
	for _, lang := range langs {
		if msg := DeepLinkAccessDeniedMessage(lang); msg == "" {
			t.Fatalf("expected non-empty localized message for %q", lang)
		}
	}

	// Unauthorized secret-network post returns localized Russian denial
	c := &client.NostrClient{
		NetworkKey: models.DefaultNetworkKey(),
	}
	evID := "cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc"
	secretURI, _ := models.BuildPostDeepLink(evID, "VAULT.OPS", "secret_key_not_owned")
	res, errMsg := ResolveTUIDeepLink(c, secretURI, "ru")
	if res == nil || !res.AccessDenied {
		t.Fatalf("expected AccessDenied=true, got %+v", res)
	}
	if errMsg != DeepLinkAccessDeniedMessage("ru") {
		t.Fatalf("expected localized ru denial, got %q", errMsg)
	}
}
