package core

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"nostr_bbs/pkg/media"
	"nostr_bbs/pkg/tor"
)

func TestEngineInitConfiguresWritableTMPDIR(t *testing.T) {
	origTMPDIR := os.Getenv("TMPDIR")
	origHOME := os.Getenv("HOME")
	origDataDir := os.Getenv("NOSTR_BBS_DATA_DIR")
	t.Cleanup(func() {
		time.Sleep(150 * time.Millisecond)
		_ = os.Setenv("TMPDIR", origTMPDIR)
		_ = os.Setenv("HOME", origHOME)
		_ = os.Setenv("NOSTR_BBS_DATA_DIR", origDataDir)
	})

	// Simulate an unwritable OS default TMPDIR (like /data/local/tmp on Android)
	unwritable := filepath.Join(t.TempDir(), "readonly_tmp")
	if err := os.MkdirAll(unwritable, 0500); err != nil {
		t.Fatalf("mkdir readonly: %v", err)
	}
	t.Cleanup(func() { _ = os.Chmod(unwritable, 0700) })
	_ = os.Setenv("TMPDIR", unwritable)

	dataDir := filepath.Join(t.TempDir(), "data")
	cacheDir := filepath.Join(t.TempDir(), "cache")

	eng := &Engine{}
	if err := eng.Init(dataDir, cacheDir, nil); err != nil {
		t.Fatalf("Init failed: %v", err)
	}

	if got := os.TempDir(); got != cacheDir {
		t.Fatalf("expected os.TempDir() == %q, got %q", cacheDir, got)
	}

	// Verify Chunked AEAD v2 upload & download both spool inside cacheDir without hitting unwritable dir
	var uploadedBlob []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodHead:
			if strings.HasSuffix(r.URL.Path, "/upload") {
				w.WriteHeader(http.StatusOK)
				return
			}
			w.WriteHeader(http.StatusNotFound)
		case http.MethodPut:
			b, err := io.ReadAll(r.Body)
			if err != nil {
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			uploadedBlob = b
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"url":"` + "http://" + r.Host + "/blob" + `"}`))
		case http.MethodGet:
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(uploadedBlob)
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	}))
	defer srv.Close()

	srcPath := filepath.Join(dataDir, "sample.mp4")
	if err := os.MkdirAll(dataDir, 0700); err != nil {
		t.Fatalf("mkdir dataDir: %v", err)
	}
	payload := make([]byte, 256*1024)
	for i := range payload {
		payload[i] = byte(i % 251)
	}
	if err := os.WriteFile(srcPath, payload, 0600); err != nil {
		t.Fatalf("write src: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	ref, err := media.UploadEncryptedMediaFileV2(ctx, &tor.TorManager{}, srv.URL, srcPath, "sample.mp4", 64*1024, nil, "", nil)
	if err != nil {
		t.Fatalf("UploadEncryptedMediaFileV2 failed with configured cacheDir TMPDIR: %v", err)
	}
	if ref == nil || ref.URL == "" {
		t.Fatalf("expected valid MediaRef")
	}

	// Verify orphan temp files in cacheDir are cleaned by CleanupStaleTempFiles
	orphan := filepath.Join(cacheDir, ".voq-media-up-orphan")
	if err := os.WriteFile(orphan, []byte("orphan"), 0600); err != nil {
		t.Fatalf("write orphan: %v", err)
	}
	oldTime := time.Now().Add(-2 * time.Hour)
	_ = os.Chtimes(orphan, oldTime, oldTime)

	removed := media.CleanupStaleTempFiles([]string{cacheDir}, 30*time.Minute)
	if removed < 1 {
		t.Fatalf("expected orphan temp file in cacheDir to be swept, removed=%d", removed)
	}
	if _, err := os.Stat(orphan); !os.IsNotExist(err) {
		t.Fatalf("expected orphan temp file to be deleted")
	}
}

func TestEngineSetDataDirFallsBackToDataDirTmp(t *testing.T) {
	origTMPDIR := os.Getenv("TMPDIR")
	origHOME := os.Getenv("HOME")
	origDataDir := os.Getenv("NOSTR_BBS_DATA_DIR")
	t.Cleanup(func() {
		_ = os.Setenv("TMPDIR", origTMPDIR)
		_ = os.Setenv("HOME", origHOME)
		_ = os.Setenv("NOSTR_BBS_DATA_DIR", origDataDir)
	})

	dataDir := filepath.Join(t.TempDir(), "voq_data")
	_ = os.Setenv("TMPDIR", filepath.Join(t.TempDir(), "does_not_exist"))
	eng := &Engine{}
	eng.SetDataDir(dataDir)

	wantTmp := filepath.Join(dataDir, "tmp")
	if got := os.TempDir(); got != wantTmp {
		t.Fatalf("expected os.TempDir() == %q, got %q", wantTmp, got)
	}
	if fi, err := os.Stat(wantTmp); err != nil || !fi.IsDir() {
		t.Fatalf("expected fallback tmp dir %q to exist: %v", wantTmp, err)
	}
}

func TestEngineMediaTransportModePersistenceAndBlossomCheck(t *testing.T) {
	origTMPDIR := os.Getenv("TMPDIR")
	origHOME := os.Getenv("HOME")
	origDataDir := os.Getenv("NOSTR_BBS_DATA_DIR")
	origServers := media.DefaultBlossomServers
	origProbe := media.BlossomProbeTimeout
	t.Cleanup(func() {
		_ = os.Setenv("TMPDIR", origTMPDIR)
		_ = os.Setenv("HOME", origHOME)
		_ = os.Setenv("NOSTR_BBS_DATA_DIR", origDataDir)
		media.DefaultBlossomServers = origServers
		media.BlossomProbeTimeout = origProbe
	})
	media.BlossomProbeTimeout = 200 * time.Millisecond

	dataDir := filepath.Join(t.TempDir(), "data")
	cacheDir := filepath.Join(t.TempDir(), "cache")
	eng := &Engine{}
	if err := eng.Init(dataDir, cacheDir, nil); err != nil {
		t.Fatalf("Init: %v", err)
	}
	if got := eng.GetMediaTransportMode(); got != "auto" {
		t.Fatalf("expected default auto, got %q", got)
	}
	if err := eng.SetMediaTransportMode("relay_only"); err != nil {
		t.Fatalf("SetMediaTransportMode: %v", err)
	}
	// Reload in a fresh Engine pointing at the same dataDir
	eng2 := &Engine{}
	_ = eng2.Init(dataDir, cacheDir, nil)
	if got := eng2.GetMediaTransportMode(); got != "relay_only" {
		t.Fatalf("expected persisted relay_only, got %q", got)
	}

	media.DefaultBlossomServers = []string{"http://127.0.0.1:1"}
	repJSON := eng2.CheckBlossomAvailabilityJSON()
	if !strings.Contains(repJSON, `"status":"blocked"`) {
		t.Fatalf("expected blocked status JSON, got %s", repJSON)
	}
	time.Sleep(50 * time.Millisecond)
}

