package gui

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestMediaHTTPServerAuthScopeAndRangeSeek(t *testing.T) {
	dlDir := t.TempDir()
	outsideDir := t.TempDir()

	videoPath := filepath.Join(dlDir, "clip.mp4")
	// Minimal ftyp header + dummy payload for Range test
	videoBytes := append([]byte("\x00\x00\x00\x14ftypisom\x00\x00\x02\x00isom"), []byte("0123456789ABCDEF")...)
	if err := os.WriteFile(videoPath, videoBytes, 0644); err != nil {
		t.Fatal(err)
	}

	htmlAsJpg := filepath.Join(dlDir, "evil.jpg")
	if err := os.WriteFile(htmlAsJpg, []byte("<html><script>alert(1)</script></html>"), 0644); err != nil {
		t.Fatal(err)
	}

	secretFile := filepath.Join(outsideDir, "id_rsa")
	if err := os.WriteFile(secretFile, []byte("PRIVATE_KEY"), 0644); err != nil {
		t.Fatal(err)
	}

	const tok = "test-session-token-123"
	h := newMediaHTTPHandler(tok, func() []string { return []string{dlDir} })

	// 1. Missing token -> 401
	req := httptest.NewRequest(http.MethodGet, "/media?path="+url.QueryEscape(videoPath), nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 without token, got %d", rec.Code)
	}

	// 2. Untrusted CORS origin -> 403
	reqCors := httptest.NewRequest(http.MethodGet, "/media?path="+url.QueryEscape(videoPath)+"&token="+tok, nil)
	reqCors.Header.Set("Origin", "https://evil.example")
	recCors := httptest.NewRecorder()
	h.ServeHTTP(recCors, reqCors)
	if recCors.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for untrusted origin, got %d", recCors.Code)
	}

	// 3. Out-of-scope file -> 403
	reqOut := httptest.NewRequest(http.MethodGet, "/media?path="+url.QueryEscape(secretFile)+"&token="+tok, nil)
	recOut := httptest.NewRecorder()
	h.ServeHTTP(recOut, reqOut)
	if recOut.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for out-of-scope path, got %d", recOut.Code)
	}

	// 4. Valid video with Range seek -> 206 + nosniff + no wildcard CORS
	reqSeek := httptest.NewRequest(http.MethodGet, "/media?path="+url.QueryEscape(videoPath)+"&token="+tok, nil)
	reqSeek.Header.Set("Range", "bytes=0-7")
	recSeek := httptest.NewRecorder()
	h.ServeHTTP(recSeek, reqSeek)
	if recSeek.Code != http.StatusPartialContent {
		t.Fatalf("expected 206 Partial Content for video seek, got %d", recSeek.Code)
	}
	if recSeek.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("expected X-Content-Type-Options: nosniff")
	}
	if recSeek.Header().Get("Access-Control-Allow-Origin") == "*" {
		t.Fatalf("expected wildcard CORS removed")
	}

	// 5. Spoofed HTML disguised as .jpg -> forced attachment & octet-stream
	reqEvil := httptest.NewRequest(http.MethodGet, "/media?path="+url.QueryEscape(htmlAsJpg)+"&token="+tok, nil)
	recEvil := httptest.NewRecorder()
	h.ServeHTTP(recEvil, reqEvil)
	if recEvil.Code != http.StatusOK {
		t.Fatalf("expected 200 attachment download, got %d", recEvil.Code)
	}
	if !strings.Contains(recEvil.Header().Get("Content-Disposition"), "attachment") {
		t.Fatalf("expected Content-Disposition: attachment for spoofed HTML, got %q", recEvil.Header().Get("Content-Disposition"))
	}
}

func TestValidateOpenFileTarget(t *testing.T) {
	dlDir := t.TempDir()
	outsideDir := t.TempDir()

	exePath := filepath.Join(dlDir, "invoice.jpg")
	if err := os.WriteFile(exePath, []byte("MZ\x90\x00"), 0644); err != nil {
		t.Fatal(err)
	}
	txtPath := filepath.Join(dlDir, "notes.txt")
	if err := os.WriteFile(txtPath, []byte("hello world"), 0644); err != nil {
		t.Fatal(err)
	}
	outsidePath := filepath.Join(outsideDir, "secret.txt")
	if err := os.WriteFile(outsidePath, []byte("nope"), 0644); err != nil {
		t.Fatal(err)
	}

	rootsFn := func() []string { return []string{dlDir} }

	if _, err := validateOpenFileTarget(outsidePath, rootsFn, false); err == nil {
		t.Fatalf("expected error for out-of-scope file")
	}
	if _, err := validateOpenFileTarget(exePath, rootsFn, false); err == nil {
		t.Fatalf("expected error for spoofed executable")
	}
	if _, err := validateOpenFileTarget(txtPath, rootsFn, false); err != nil {
		t.Fatalf("expected safe text file allowed, got %v", err)
	}
}

func TestMediaHTTPServer_WebViewNullOriginAndRegisteredOutgoingAttachment(t *testing.T) {
	dlDir := t.TempDir()
	desktopDir := t.TempDir()

	outgoingVideo := filepath.Join(desktopDir, "video_2026-12-28.mp4")
	videoBytes := append([]byte("\x00\x00\x00\x14ftypisom\x00\x00\x02\x00isom"), []byte("0123456789ABCDEF")...)
	if err := os.WriteFile(outgoingVideo, videoBytes, 0644); err != nil {
		t.Fatal(err)
	}
	siblingSecret := filepath.Join(desktopDir, "secret.txt")
	if err := os.WriteFile(siblingSecret, []byte("SECRET"), 0644); err != nil {
		t.Fatal(err)
	}

	const tok = "webview-tok"
	h := newMediaHTTPHandler(tok, func() []string { return []string{dlDir} })

	// Before registration: outside file is 403
	reqBefore := httptest.NewRequest(http.MethodGet, "/media?path="+url.QueryEscape(outgoingVideo)+"&token="+tok, nil)
	recBefore := httptest.NewRecorder()
	h.ServeHTTP(recBefore, reqBefore)
	if recBefore.Code != http.StatusForbidden {
		t.Fatalf("expected 403 before registering outgoing video, got %d", recBefore.Code)
	}

	// Register only the exact outgoing video file
	registerAllowedLocalMediaFile(outgoingVideo)

	// WKWebView SetHtml sends Origin: null -> must succeed with Access-Control-Allow-Origin: null
	reqNull := httptest.NewRequest(http.MethodGet, "/media?path="+url.QueryEscape(outgoingVideo)+"&token="+tok, nil)
	reqNull.Header.Set("Origin", "null")
	recNull := httptest.NewRecorder()
	h.ServeHTTP(recNull, reqNull)
	if recNull.Code != http.StatusOK {
		t.Fatalf("expected 200 for registered outgoing video with Origin: null, got %d", recNull.Code)
	}
	if recNull.Header().Get("Access-Control-Allow-Origin") != "null" {
		t.Fatalf("expected Access-Control-Allow-Origin: null, got %q", recNull.Header().Get("Access-Control-Allow-Origin"))
	}

	// Unregistered sibling in same Desktop dir MUST remain 403 Forbidden
	reqSib := httptest.NewRequest(http.MethodGet, "/media?path="+url.QueryEscape(siblingSecret)+"&token="+tok, nil)
	reqSib.Header.Set("Origin", "null")
	recSib := httptest.NewRecorder()
	h.ServeHTTP(recSib, reqSib)
	if recSib.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for unregistered sibling file, got %d", recSib.Code)
	}
}
