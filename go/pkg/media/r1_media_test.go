package media

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"nostr_bbs/pkg/tor"
)

func TestBoundedMediaDownload_PreDownloadWarningBoundaryAndEndlessStream(t *testing.T) {
	tmpDir := t.TempDir()

	// 1. Pre-download ref.Size check returns ErrMediaSizeConfirmationRequired WITHOUT hitting the server
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("should-not-be-fetched"))
	}))
	defer srv.Close()

	oversizedURL := ConstructMediaURL(srv.URL+"/blob", strings.Repeat("aa", 32), strings.Repeat("bb", 12), "", "video/mp4", "big.mp4", 100*1024*1024)
	ctx := tor.WithTrustedLocalService(context.Background())
	_, _, err := DownloadAndDecryptMediaWithOptions(ctx, &tor.TorManager{}, oversizedURL, DownloadOptions{
		MaxPlaintextBytes: 64 * 1024 * 1024, // Android default
		AbsoluteMaxBytes:  256 * 1024 * 1024,
		ConfirmLarge:      false,
		TempDir:           tmpDir,
	}, nil)
	if !errors.Is(err, ErrMediaSizeConfirmationRequired) {
		t.Fatalf("expected ErrMediaSizeConfirmationRequired, got: %v", err)
	}
	if hits.Load() != 0 {
		t.Fatalf("expected 0 HTTP requests before user confirmation, got %d", hits.Load())
	}

	// 2. Exceeding absolute ceiling returns ErrMediaExceedsAbsoluteLimit
	hugeURL := ConstructMediaURL(srv.URL+"/blob", strings.Repeat("aa", 32), strings.Repeat("bb", 12), "", "video/mp4", "huge.mp4", 600*1024*1024)
	_, _, err = DownloadAndDecryptMediaWithOptions(ctx, &tor.TorManager{}, hugeURL, DownloadOptions{
		MaxPlaintextBytes: 64 * 1024 * 1024,
		AbsoluteMaxBytes:  512 * 1024 * 1024,
		ConfirmLarge:      true,
		TempDir:           tmpDir,
	}, nil)
	if !errors.Is(err, ErrMediaExceedsAbsoluteLimit) {
		t.Fatalf("expected ErrMediaExceedsAbsoluteLimit, got: %v", err)
	}

	// 3. Valid encrypted file right at MaxPlaintextBytes succeeds despite Blossom padding + GCM tag overhead
	plain := bytes.Repeat([]byte("M"), 128*1024) // 128 KiB
	ct, key, nonce, origSHA, err := EncryptFileAESGCM(plain)
	if err != nil {
		t.Fatalf("EncryptFileAESGCM: %v", err)
	}
	validSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(ct)
	}))
	defer validSrv.Close()

	validURL := ConstructMediaURL(validSrv.URL+"/ok", hex.EncodeToString(key), hex.EncodeToString(nonce), origSHA, "application/octet-stream", "ok.bin", int64(len(plain)))
	got, _, err := DownloadAndDecryptMediaWithOptions(ctx, &tor.TorManager{}, validURL, DownloadOptions{
		MaxPlaintextBytes: int64(len(plain)), // exact boundary!
		AbsoluteMaxBytes:  int64(len(plain)) * 2,
		TempDir:           tmpDir,
	}, nil)
	if err != nil {
		t.Fatalf("expected boundary-size encrypted media to succeed, got: %v", err)
	}
	if !bytes.Equal(got, plain) {
		t.Fatal("decrypted plaintext mismatch")
	}

	// 4. Endless chunked response aborted safely with temp file cleaned up
	endlessSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		flusher, _ := w.(http.Flusher)
		chunk := bytes.Repeat([]byte("Z"), 64*1024)
		for i := 0; i < 200; i++ { // ~12.8 MiB chunked
			if _, wErr := w.Write(chunk); wErr != nil {
				return
			}
			if flusher != nil {
				flusher.Flush()
			}
		}
	}))
	defer endlessSrv.Close()

	_, _, err = DownloadAndDecryptMediaWithOptions(ctx, &tor.TorManager{}, endlessSrv.URL+"/endless", DownloadOptions{
		MaxPlaintextBytes: 64 * 1024,
		AbsoluteMaxBytes:  64 * 1024,
		TempDir:           tmpDir,
	}, nil)
	if !errors.Is(err, ErrMediaExceedsAbsoluteLimit) {
		t.Fatalf("expected endless stream to fail with ErrMediaExceedsAbsoluteLimit, got: %v", err)
	}

	// Verify no orphaned .voq-media-* temp files remain
	entries, _ := os.ReadDir(tmpDir)
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".voq-media-") {
			t.Fatalf("orphaned spool temp file remained: %s", e.Name())
		}
	}

	// 5. Untrusted loopback URL without WithTrustedLocalService is blocked by SSRF policy
	_, _, err = DownloadAndDecryptMediaWithOptions(context.Background(), &tor.TorManager{}, validURL, DownloadOptions{TempDir: tmpDir}, nil)
	if !errors.Is(err, tor.ErrNonPublicTargetBlocked) {
		t.Fatalf("expected SSRF block on untrusted loopback media URL, got: %v", err)
	}

	// 6. CleanupStaleMediaTempFiles removes stale .voq-media-* files
	stalePath := filepath.Join(tmpDir, ".voq-media-stale-test")
	_ = os.WriteFile(stalePath, []byte("old"), 0600)
	oldTime := time.Now().Add(-48 * time.Hour)
	_ = os.Chtimes(stalePath, oldTime, oldTime)
	CleanupStaleMediaTempFiles(tmpDir, 24*time.Hour)
	if _, statErr := os.Stat(stalePath); !os.IsNotExist(statErr) {
		t.Fatal("expected CleanupStaleMediaTempFiles to remove stale temp file")
	}
}
