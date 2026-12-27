package gui

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"nostr_bbs/pkg/media"
)

func TestBurnMediaEndpoint_OneShotNoStoreAndOriginChecks(t *testing.T) {
	handler := newMediaHTTPHandler("session-tok", func() []string { return nil })

	payload := []byte{0xFF, 0xD8, 0xFF, 0xE0, 0x00, 0x10, 'J', 'F', 'I', 'F', 0x00, 0x01}
	burnID := "test-burn-endpoint-1"
	token, _, err := media.DefaultBurnVault.StoreForViewing(burnID, "image/jpeg", append([]byte(nil), payload...), 10, nil)
	if err != nil {
		t.Fatalf("StoreForViewing failed: %v", err)
	}
	defer media.DefaultBurnVault.BurnNow(burnID)

	targetURL := "/burn-media?id=" + url.QueryEscape(burnID) + "&token=" + url.QueryEscape(token)

	// 1. Untrusted external origin must be rejected with 403 and NOT consume the token.
	reqEvil := httptest.NewRequest(http.MethodGet, targetURL, nil)
	reqEvil.Header.Set("Origin", "https://evil.example")
	recEvil := httptest.NewRecorder()
	handler.ServeHTTP(recEvil, reqEvil)
	if recEvil.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for untrusted origin, got %d", recEvil.Code)
	}

	// 2. HEAD method must be rejected with 405 and NOT consume the token.
	reqHead := httptest.NewRequest(http.MethodHead, targetURL, nil)
	recHead := httptest.NewRecorder()
	handler.ServeHTTP(recHead, reqHead)
	if recHead.Code != http.StatusMethodNotAllowed {
		t.Fatalf("expected 405 for HEAD, got %d", recHead.Code)
	}

	// 3. First valid GET with Origin: null (WebView SetHtml) must return 200 OK with strict no-store headers.
	req1 := httptest.NewRequest(http.MethodGet, targetURL, nil)
	req1.Header.Set("Origin", "null")
	rec1 := httptest.NewRecorder()
	handler.ServeHTTP(rec1, req1)
	if rec1.Code != http.StatusOK {
		t.Fatalf("expected 200 OK on first fetch, got %d (%s)", rec1.Code, rec1.Body.String())
	}
	if !bytes.Equal(rec1.Body.Bytes(), payload) {
		t.Fatalf("payload mismatch: got %x want %x", rec1.Body.Bytes(), payload)
	}
	if cc := rec1.Header().Get("Cache-Control"); !strings.Contains(cc, "no-store") {
		t.Fatalf("expected Cache-Control to include no-store, got %q", cc)
	}
	if nosniff := rec1.Header().Get("X-Content-Type-Options"); nosniff != "nosniff" {
		t.Fatalf("expected X-Content-Type-Options=nosniff, got %q", nosniff)
	}
	if acao := rec1.Header().Get("Access-Control-Allow-Origin"); acao != "null" {
		t.Fatalf("expected Access-Control-Allow-Origin=null, got %q", acao)
	}

	// 4. Second GET with the exact same one-shot token MUST return 410 Gone.
	req2 := httptest.NewRequest(http.MethodGet, targetURL, nil)
	rec2 := httptest.NewRecorder()
	handler.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusGone {
		t.Fatalf("expected 410 Gone on replay, got %d", rec2.Code)
	}
}
