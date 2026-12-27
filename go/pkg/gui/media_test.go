//go:build cgo

package gui

import (
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestMediaHttpServer(t *testing.T) {
	port := startMediaHttpServer()
	if port == 0 {
		t.Fatalf("expected non-zero port")
	}

	testVideoPath := filepath.Join("..", "..", "..", "networks", "nostr_bbs_network_v1", "downloads", "VID_20261102_222343.mp4")
	absPath, err := filepath.Abs(testVideoPath)
	if err != nil {
		t.Fatalf("abs path err: %v", err)
	}
	if _, err := os.Stat(absPath); err != nil {
		t.Fatalf("test video not found at %s: %v", absPath, err)
	}

	testPaths := []string{
		absPath,
		"file://" + absPath,
		filepath.Base(absPath), // VID_20261102_222343.mp4
	}

	for i, p := range testPaths {
		mediaUrl := fmt.Sprintf("http://127.0.0.1:%d/media?path=%s", port, url.QueryEscape(p))
		req, _ := http.NewRequest("GET", mediaUrl, nil)
		req.Header.Set("Range", "bytes=0-1")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("[%d] Range GET failed for path %q: %v", i, p, err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusPartialContent {
			t.Fatalf("[%d] Expected 206 Partial Content for path %q, got %d", i, p, resp.StatusCode)
		}
		if ctype := resp.Header.Get("Content-Type"); ctype != "video/mp4" {
			t.Fatalf("[%d] Expected Content-Type video/mp4, got %s", i, ctype)
		}
	}

	// Full GET speed test
	mediaUrl := fmt.Sprintf("http://127.0.0.1:%d/media?path=%s", port, url.QueryEscape(absPath))
	start := time.Now()
	req, _ := http.NewRequest("GET", mediaUrl, nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET failed: %v", err)
	}
	defer resp.Body.Close()

	n, err := io.Copy(io.Discard, resp.Body)
	if err != nil {
		t.Fatalf("failed to read body: %v", err)
	}
	elapsed := time.Since(start)
	t.Logf("Full GET read %d bytes in %v (speed: %.2f MB/s)", n, elapsed, float64(n)/(1024*1024*elapsed.Seconds()))
}
