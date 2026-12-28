package gui

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"nostr_bbs/pkg/client"
	"nostr_bbs/pkg/media"
	"nostr_bbs/pkg/models"
	"nostr_bbs/pkg/storage"
)

func TestExtractEncryptedMediaURL_NostrMediaAndBlossom(t *testing.T) {
	nostrURL := media.ConstructNostrMediaURL(
		strings.Repeat("a", 64),
		strings.Repeat("b", 64),
		strings.Repeat("c", 64),
		strings.Repeat("d", 16),
		32768,
		4,
		strings.Repeat("e", 64),
		"video/mp4",
		"clip.mp4",
		120000,
		[]string{"wss://relay.example.com"},
	)

	// 1. From MediaAttachment
	u, name := ExtractEncryptedMediaURL(&models.Message{
		MediaAttachment: &models.MediaAttachment{
			URL:      nostrURL,
			FileName: "clip.mp4",
		},
	})
	if u != nostrURL || name != "clip.mp4" {
		t.Fatalf("expected MediaAttachment nostr-media URL, got url=%q name=%q", u, name)
	}

	// 2. From tags
	u, name = ExtractEncryptedMediaURL(&models.Message{
		Tags: [][]string{{"attachment", nostrURL, "name:from_tag.mp4"}},
	})
	if u != nostrURL || name != "from_tag.mp4" {
		t.Fatalf("expected tag nostr-media URL, got url=%q name=%q", u, name)
	}

	// 3. From message body
	u, _ = ExtractEncryptedMediaURL(&models.Message{
		Body: "Watch this video: " + nostrURL + " thanks",
	})
	if u != nostrURL {
		t.Fatalf("expected body nostr-media URL, got %q", u)
	}

	// 4. Plain non-encrypted URL ignored
	u, _ = ExtractEncryptedMediaURL(&models.Message{
		Body: "Check https://example.com/plain.mp4",
	})
	if u != "" {
		t.Fatalf("expected plain URL to be ignored, got %q", u)
	}
}

func TestClassifyBlossomDownloadErrorAndPayload(t *testing.T) {
	blockedErr := fmt.Errorf("download failed: %w", media.ErrBlossomBlocked)

	// Eligible DM <= 50 MiB
	blocked, canReq := ClassifyBlossomDownloadError(blockedErr, &models.Message{
		Type: "NETMAIL",
		MediaAttachment: &models.MediaAttachment{
			Size: 10 * 1024 * 1024,
		},
	})
	if !blocked || !canReq {
		t.Fatalf("expected DM <= 50 MiB to be blossom_blocked=true, can_request_relay=true; got %v, %v", blocked, canReq)
	}

	rawJSON := BuildAttachmentErrorJSON(blockedErr.Error(), blocked, canReq)
	var parsed map[string]interface{}
	if err := json.Unmarshal([]byte(rawJSON), &parsed); err != nil {
		t.Fatalf("invalid JSON: %v", err)
	}
	if parsed["ok"] != false || parsed["blossom_blocked"] != true || parsed["can_request_relay"] != true {
		t.Fatalf("unexpected error JSON payload: %v", parsed)
	}

	// DM > 50 MiB: blocked=true, can_request_relay=false
	blocked, canReq = ClassifyBlossomDownloadError(blockedErr, &models.Message{
		Type: "NETMAIL",
		MediaAttachment: &models.MediaAttachment{
			Size: media.MaxRelayMediaBytes + 1,
		},
	})
	if !blocked || canReq {
		t.Fatalf("expected DM > 50 MiB to have can_request_relay=false; got %v, %v", blocked, canReq)
	}

	// Group chat: blocked=true, can_request_relay=false
	blocked, canReq = ClassifyBlossomDownloadError(blockedErr, &models.Message{
		IsGroupChat: true,
		Type:        "NETMAIL",
	})
	if !blocked || canReq {
		t.Fatalf("expected group chat to have can_request_relay=false; got %v, %v", blocked, canReq)
	}

	// Non-blocked error
	blocked, canReq = ClassifyBlossomDownloadError(fmt.Errorf("corrupt ciphertext"), &models.Message{Type: "NETMAIL"})
	if blocked || canReq {
		t.Fatalf("expected non-blocked error to return false, false; got %v, %v", blocked, canReq)
	}
}

func TestCheckBlossomAvailabilityJSON_Reachable(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	raw := CheckBlossomAvailabilityJSON(nil, srv.URL)
	var res media.BlossomAvailabilityReport
	if err := json.Unmarshal([]byte(raw), &res); err != nil {
		t.Fatalf("unmarshal CheckBlossomAvailabilityJSON: %v", err)
	}
	if res.Status != "reachable" || res.ReachableCount != 1 || res.TotalCount != 1 {
		t.Fatalf("expected reachable 1/1, got %+v", res)
	}
}

func TestMediaTransportModeJSONPersistence(t *testing.T) {
	tmpDir := t.TempDir()
	storage.SetBaseDataDir(tmpDir)
	st, err := storage.NewProfileStorage("gui_test_profile")
	if err != nil {
		t.Fatalf("NewProfileStorage: %v", err)
	}
	defer st.Close()

	c := &client.NostrClient{Storage: st}

	// Default should be auto
	var getRes map[string]interface{}
	if err := json.Unmarshal([]byte(GetMediaTransportModeJSON(c)), &getRes); err != nil {
		t.Fatalf("unmarshal get: %v", err)
	}
	if getRes["mode"] != "auto" {
		t.Fatalf("expected default auto, got %v", getRes["mode"])
	}

	// Set to relay_only
	var setRes map[string]interface{}
	if err := json.Unmarshal([]byte(SetMediaTransportModeJSON(c, "relay_only")), &setRes); err != nil {
		t.Fatalf("unmarshal set: %v", err)
	}
	if setRes["ok"] != true || setRes["mode"] != "relay_only" {
		t.Fatalf("expected ok relay_only, got %v", setRes)
	}

	// Verify persistence across new client instance sharing the same storage
	c2 := &client.NostrClient{Storage: st}
	if err := json.Unmarshal([]byte(GetMediaTransportModeJSON(c2)), &getRes); err != nil {
		t.Fatalf("unmarshal get2: %v", err)
	}
	if getRes["mode"] != "relay_only" {
		t.Fatalf("expected persisted relay_only, got %v", getRes["mode"])
	}

	// Reject invalid mode
	if err := json.Unmarshal([]byte(SetMediaTransportModeJSON(c, "invalid_mode")), &setRes); err != nil {
		t.Fatalf("unmarshal invalid: %v", err)
	}
	if setRes["ok"] != false {
		t.Fatalf("expected invalid mode to fail, got %v", setRes)
	}
}

func TestRequestMediaViaRelaysJSON_Guards(t *testing.T) {
	var res map[string]interface{}
	if err := json.Unmarshal([]byte(RequestMediaViaRelaysJSON(nil, "msg-1")), &res); err != nil {
		t.Fatalf("unmarshal nil client: %v", err)
	}
	if res["ok"] != false {
		t.Fatalf("expected error on nil client, got %v", res)
	}

	c := &client.NostrClient{}
	if err := json.Unmarshal([]byte(RequestMediaViaRelaysJSON(c, "nonexistent")), &res); err != nil {
		t.Fatalf("unmarshal missing msg: %v", err)
	}
	if res["ok"] != false {
		t.Fatalf("expected error on nonexistent message, got %v", res)
	}
}

func TestDesktopLocaleParityForMediaFallbackKeys(t *testing.T) {
	requiredKeys := []string{
		"video_quality_dialog_title",
		"video_quality_720p",
		"video_quality_480p",
		"video_quality_original",
		"video_quality_est_size",
		"video_compressing_progress",
		"video_compress_fallback_notice",
		"video_send_via_relays_toggle",
		"blossom_status_title",
		"blossom_status_checking",
		"blossom_status_reachable",
		"blossom_status_degraded",
		"blossom_status_blocked",
		"blossom_status_advice_reachable",
		"blossom_status_advice_blocked",
		"blossom_check_btn",
		"media_transport_title",
		"media_transport_auto",
		"media_transport_relay_only",
		"blossom_blocked_dialog_title",
		"blossom_blocked_dialog_desc_relay",
		"blossom_blocked_dialog_desc_large",
		"blossom_request_via_relays_btn",
		"relay_media_size_limit_error",
	}

	locales := []string{"en", "ru", "de", "es", "fa", "pt", "zh"}
	for _, loc := range locales {
		data, err := os.ReadFile(filepath.Join("web", "locales", loc+".json"))
		if err != nil {
			t.Fatalf("read locale %s: %v", loc, err)
		}
		var dict map[string]string
		if err := json.Unmarshal(data, &dict); err != nil {
			t.Fatalf("parse locale %s: %v", loc, err)
		}
		for _, k := range requiredKeys {
			if strings.TrimSpace(dict[k]) == "" {
				t.Errorf("locale %s missing or empty key %q", loc, k)
			}
		}
	}
}
