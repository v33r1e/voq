package client

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/sha3"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"nostr_bbs/pkg/models"
	"nostr_bbs/pkg/tor"
	"nostr_bbs/pkg/updater"
)

func TestGitHubReleasesArtifactMirrorAndFallbackToNostrChunks(t *testing.T) {
	origCh := models.BuildChannel
	defer func() { models.BuildChannel = origCh }()

	origBase := updater.GitHubReleasesDownloadBase
	defer func() { updater.GitHubReleasesDownloadBase = origBase }()

	rawAPK := bytes.Repeat([]byte("PK\x03\x04VOQ-SIGNED-APK-DATA-"), 1200)
	h256 := sha256.Sum256(rawAPK)
	h512 := sha3.Sum512(rawAPK)
	sha256Hex := hex.EncodeToString(h256[:])
	sha512Hex := hex.EncodeToString(h512[:])

	chunks, err := updater.CreateChunksFromBytes(rawAPK, 16*1024, sha256Hex)
	if err != nil {
		t.Fatalf("CreateChunksFromBytes: %v", err)
	}

	art := &updater.ArtifactDescriptor{
		Platform:        "android-universal",
		FileName:        "voq.apk",
		Size:            int64(len(rawAPK)),
		SHA256:          sha256Hex,
		SHA3_512:        sha512Hex,
		NostrChunkCount: len(chunks),
		NostrChunkSize:  16 * 1024,
	}

	// 1. Test channel must NEVER emit GitHub Releases fallback URLs.
	models.BuildChannel = models.BuildChannelTest
	if urls := updater.GitHubReleaseArtifactFallbackURLs(models.EffectiveBuildChannel(), "1.0.89", art); len(urls) != 0 {
		t.Fatalf("expected 0 GitHub fallback URLs in test channel, got %v", urls)
	}

	// 2. Prod channel downloads verified APK from GitHub Releases fallback mirror without touching Nostr chunks.
	models.BuildChannel = models.BuildChannelProd
	var serve404 bool
	ghSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if serve404 || r.URL.Path != "/v1.0.89/voq.apk" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(rawAPK)
	}))
	defer ghSrv.Close()
	updater.GitHubReleasesDownloadBase = ghSrv.URL

	c := &NostrClient{Running: true}
	manifest := &updater.UpdateManifest{VersionCode: 89, VersionName: "1.0.89"}
	opts := c.BuildUpdateDownloadOptions(manifest, art)
	if len(opts.ExtraMirrorURLs) == 0 || !strings.HasSuffix(opts.ExtraMirrorURLs[0], "/v1.0.89/voq.apk") {
		t.Fatalf("expected GitHub fallback URL ending in /v1.0.89/voq.apk, got %v", opts.ExtraMirrorURLs)
	}

	nostrCalls := 0
	destGH := filepath.Join(t.TempDir(), "voq_gh.apk")
	err = updater.DownloadArtifactToFileWithOptions(context.Background(), art, destGH, ghSrv.Client(), opts, func(idx int) (*updater.ChunkPayload, error) {
		nostrCalls++
		return chunks[idx], nil
	}, nil)
	if err != nil {
		t.Fatalf("expected GitHub fallback download to succeed, got: %v", err)
	}
	if nostrCalls != 0 {
		t.Fatalf("expected 0 Nostr chunk calls when GitHub mirror succeeded, got %d", nostrCalls)
	}
	got, _ := os.ReadFile(destGH)
	if !bytes.Equal(got, rawAPK) {
		t.Fatal("downloaded GitHub APK bytes mismatch")
	}

	// 3. When GitHub mirror fails (404), seamlessly falls back to Nostr Kind 30100 chunks.
	serve404 = true
	destNostr := filepath.Join(t.TempDir(), "voq_nostr.apk")
	err = updater.DownloadArtifactToFileWithOptions(context.Background(), art, destNostr, ghSrv.Client(), opts, func(idx int) (*updater.ChunkPayload, error) {
		nostrCalls++
		return chunks[idx], nil
	}, nil)
	if err != nil {
		t.Fatalf("expected fallback to Nostr chunks to succeed when GitHub 404s, got: %v", err)
	}
	if nostrCalls != len(chunks) {
		t.Fatalf("expected %d Nostr chunk fetches on GitHub fallback, got %d", len(chunks), nostrCalls)
	}
}

func TestGitHubFallbackManifestDiscovery_VerifiedForgedAndSecretModeFailClosed(t *testing.T) {
	origCh := models.BuildChannel
	models.BuildChannel = models.BuildChannelProd
	defer func() { models.BuildChannel = origCh }()

	origCode, origName := updater.GetCurrentAppVersion()
	updater.SetCurrentAppVersion(88, "1.0.88")
	defer updater.SetCurrentAppVersion(origCode, origName)

	origAPI := updater.GitHubReleasesLatestAPIURL
	defer func() { updater.GitHubReleasesLatestAPIURL = origAPI }()

	now := time.Now().Unix()
	validManifest := (&UpdateManifestBuilder{
		VersionCode: 89,
		VersionName: "1.0.89",
		Now:         now,
	}).Build(t)
	validJSON, _ := json.Marshal(validManifest)

	// Forged manifest with invalid signature
	forgedManifest := *validManifest
	forgedManifest.ReleaseNotes = "TAMPERED"
	forgedJSON, _ := json.Marshal(&forgedManifest)

	serveForged := false
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/v33r1e/voq/releases/latest":
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"tag_name": "v1.0.89",
				"draft":    false,
				"assets": []map[string]interface{}{
					{
						"name":                 "voq-manifest-v1.0.89.json",
						"browser_download_url": srv.URL + "/assets/voq-manifest-v1.0.89.json",
						"size":                 len(validJSON),
					},
				},
			})
		case "/assets/voq-manifest-v1.0.89.json":
			w.WriteHeader(http.StatusOK)
			if serveForged {
				_, _ = w.Write(forgedJSON)
			} else {
				_, _ = w.Write(validJSON)
			}
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	updater.GitHubReleasesLatestAPIURL = srv.URL + "/repos/v33r1e/voq/releases/latest"

	// 1. Valid 1-of-10 Ed25519+ML-DSA-65 signed manifest is accepted and fires OnUpdateAvailable.
	c := &NostrClient{
		Running:      true,
		updateChunks: make(map[string]*updater.ChunkPayload),
	}
	notifiedVer := ""
	c.OnUpdateAvailable = func(m *updater.UpdateManifest, signers []string) {
		notifiedVer = m.VersionName
	}
	gotM, err := c.checkForUpdatesViaGitHubFallbackWithClient(context.Background(), srv.Client())
	if err != nil {
		t.Fatalf("expected valid GitHub fallback manifest to verify, got err: %v", err)
	}
	if gotM == nil || gotM.VersionCode != 89 || notifiedVer != "1.0.89" {
		t.Fatalf("expected v1.0.89 notification, got manifest=%+v notified=%q", gotM, notifiedVer)
	}

	// 2. Tampered manifest is rejected by 1-of-10 hybrid signature verification.
	serveForged = true
	cForged := &NostrClient{
		Running:      true,
		updateChunks: make(map[string]*updater.ChunkPayload),
	}
	if m, err := cForged.checkForUpdatesViaGitHubFallbackWithClient(context.Background(), srv.Client()); err == nil || m != nil {
		t.Fatalf("expected tampered GitHub manifest to be rejected, got m=%+v err=%v", m, err)
	}

	// 3. Secret mode with unavailable Tor MUST fail closed without opening any clearnet connection.
	updater.GitHubReleasesLatestAPIURL = "https://api.github.com/repos/v33r1e/voq/releases/latest"
	strictTor := &tor.TorManager{
		ProxyAddr:    "127.0.0.1:1",
		IsEnabled:    true,
		IsTorRunning: false,
	}
	strictTor.SetStrictTorOnly(true)
	cSecret := &NostrClient{
		Running:      true,
		TorMgr:       strictTor,
		updateChunks: make(map[string]*updater.ChunkPayload),
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if m, err := cSecret.CheckForUpdatesViaGitHubFallback(ctx); err == nil || m != nil {
		t.Fatalf("expected secret-mode GitHub fallback to fail closed without Tor, got m=%+v err=%v", m, err)
	}
}
