package gui_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"nostr_bbs/pkg/client"
	"nostr_bbs/pkg/crypto"
	"nostr_bbs/pkg/models"
	"nostr_bbs/pkg/testenv"
	"nostr_bbs/pkg/updater"
)

func TestGUI_UpdateCheckAndStatus(t *testing.T) {
	sb := testenv.NewSandbox(t)
	user := sb.NewIdentity("guiupdater")

	c, err := client.NewNostrClient(user.Nick, "EN.NOSTR.BBS", false)
	if err != nil {
		t.Fatalf("Failed to create client: %v", err)
	}
	defer c.Close()

	// Ensure current version is lower than published release so discovery always triggers
	origCode, origName := updater.GetCurrentAppVersion()
	updater.SetCurrentAppVersion(11, "1.0.10")
	defer updater.SetCurrentAppVersion(origCode, origName)
	defer updater.ResetDefaultMaintainers()

	origCh := models.BuildChannel
	models.BuildChannel = models.BuildChannelProd
	defer func() { models.BuildChannel = origCh }()

	genPriv, genPub, gErr := crypto.GenerateHybridKeyPair()
	if gErr != nil {
		t.Fatalf("GenerateHybridKeyPair failed: %v", gErr)
	}
	updater.SetTrustedMaintainers([]*updater.MaintainerKey{
		{
			ID:         "dev-1",
			Name:       "Test Maintainer 1",
			Ed25519Hex: genPub.Ed25519Hex(),
			MLDSAHex:   genPub.MLDSAHex(),
			PublicKey:  genPub,
		},
	})

	now := time.Now().Unix()
	targetPlatform := fmt.Sprintf("%s-%s", runtime.GOOS, runtime.GOARCH)
	manifest := &updater.UpdateManifest{
		Schema:       updater.ManifestSchemaVersion,
		VersionCode:  28,
		VersionName:  "1.0.28",
		ReleasedAt:   now,
		ExpiresAt:    now + 86400*30,
		ReleaseNotes: "Relay-distributed test update",
		Artifacts: map[string]*updater.ArtifactDescriptor{
			targetPlatform: {
				Platform:        targetPlatform,
				FileName:        "nostr_golded",
				Size:            1024,
				SHA256:          "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855",
				NostrChunkSize:  updater.DefaultChunkSize,
				NostrChunkCount: 1,
			},
		},
	}
	if err := manifest.Sign("dev-1", genPriv); err != nil {
		t.Fatalf("manifest.Sign failed: %v", err)
	}
	mKind, mContent, mTags, err := updater.ManifestToNostrEvent(manifest)
	if err != nil {
		t.Fatalf("ManifestToNostrEvent failed: %v", err)
	}
	schnorrPriv := make([]byte, 32)
	for i := range schnorrPriv {
		schnorrPriv[i] = byte(i + 1)
	}
	manifestEv, err := updater.BuildSignedNostrEvent(mKind, mContent, mTags, schnorrPriv)
	if err != nil {
		t.Fatalf("BuildSignedNostrEvent failed: %v", err)
	}
	pool := updater.NewRelayPublisherPool([]string{sb.Relay.URL})
	defer pool.Close()
	pubRes := pool.PublishEvent(context.Background(), manifestEv)
	if res := pubRes[sb.Relay.URL]; len(res) < 2 || res[:2] != "OK" {
		t.Fatalf("Failed to publish test manifest to sandbox relay: %v", pubRes)
	}

	updateCh := make(chan *updater.UpdateManifest, 1)
	c.OnUpdateAvailable = func(m *updater.UpdateManifest, signers []string) {
		select {
		case updateCh <- m:
		default:
		}
	}

	// Start Nostr relays (sandbox FakeRelay) and check for updates
	c.StartRelays()
	time.Sleep(500 * time.Millisecond)
	c.CheckForUpdates()

	// Wait up to 10s for update discovery from relay
	select {
	case m := <-updateCh:
		if m.VersionCode < 12 {
			t.Errorf("expected versionCode >= 12, got %d", m.VersionCode)
		}
		if m.VersionName == "" {
			t.Errorf("expected non-empty versionName")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for OnUpdateAvailable callback from Nostr relay")
	}

	// Verify GetUpdateStatus
	st := c.GetUpdateStatus()
	if st["has_update"] != true {
		t.Fatalf("expected has_update=true, got %v", st["has_update"])
	}
	if vCode, ok := st["update_version_code"].(int); !ok || vCode < 12 {
		t.Errorf("expected update_version_code >= 12, got %v", st["update_version_code"])
	}
	if vName, ok := st["update_version_name"].(string); !ok || vName == "" {
		t.Errorf("expected non-empty update_version_name, got %v", st["update_version_name"])
	}
	if count, ok := st["valid_signer_count"].(int); !ok || count < 1 {
		t.Errorf("expected valid_signer_count >= 1, got %v", st["valid_signer_count"])
	}

	b, err := json.Marshal(st)
	if err != nil {
		t.Fatalf("failed to marshal status JSON: %v", err)
	}
	t.Logf("GUI update status: %s", string(b))
}

func TestGUI_ReleasePublishAndInstallUpdateE2E(t *testing.T) {
	sb := testenv.NewSandbox(t)
	user := sb.NewIdentity("guie2einstaller")

	origCode, origName := updater.GetCurrentAppVersion()
	updater.SetCurrentAppVersion(17, "1.0.16")
	defer updater.SetCurrentAppVersion(origCode, origName)
	defer updater.ResetDefaultMaintainers()

	// 1. Setup maintainer key (real dev-1.key if available, otherwise temporary hybrid key)
	var priv *crypto.HybridPrivateKey
	keyID := "dev-1"
	if loadedPriv, loadedID, err := updater.LoadMaintainerKeyFile("../../../.keys/maintainers/dev-1.key"); err == nil {
		priv = loadedPriv
		keyID = loadedID
	} else {
		genPriv, genPub, gErr := crypto.GenerateHybridKeyPair()
		if gErr != nil {
			t.Fatalf("GenerateHybridKeyPair failed: %v", gErr)
		}
		priv = genPriv
		updater.SetTrustedMaintainers([]*updater.MaintainerKey{
			{
				ID:         keyID,
				Name:       "Test Maintainer 1",
				Ed25519Hex: genPub.Ed25519Hex(),
				MLDSAHex:   genPub.MLDSAHex(),
				PublicKey:  genPub,
			},
		})
	}

	// 2. Create simulated running desktop binary (v1.0.16) and new release binary (v1.0.17)
	tmpDir := t.TempDir()
	runningBinPath := filepath.Join(tmpDir, "nostr_golded_running")
	oldBinaryBytes := []byte("#!/bin/sh\necho 'Nostr GoldED Desktop v1.0.16 (code 17)'\n")
	if err := os.WriteFile(runningBinPath, oldBinaryBytes, 0755); err != nil {
		t.Fatalf("failed to write running binary: %v", err)
	}

	newBinSourcePath := filepath.Join(tmpDir, "nostr_golded")
	newBinaryBytes := bytes.Repeat([]byte("NOSTR_GOLDED_DESKTOP_RELEASE_V1.0.17_BUILD_18_PAYLOAD_"), 2048)
	if err := os.WriteFile(newBinSourcePath, newBinaryBytes, 0755); err != nil {
		t.Fatalf("failed to write new release binary: %v", err)
	}

	// 3. Host artifact & manifest on an HTTP mirror server
	var manifestJSONBytes []byte
	mirrorSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/nostr_golded":
			w.Header().Set("Content-Type", "application/octet-stream")
			_, _ = w.Write(newBinaryBytes)
		case "/nostr_golded_manifest.json":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(manifestJSONBytes)
		default:
			http.NotFound(w, r)
		}
	}))
	defer mirrorSrv.Close()

	targetPlatform := fmt.Sprintf("%s-%s", runtime.GOOS, runtime.GOARCH)
	artDesc, _, err := updater.BuildArtifactDescriptor(targetPlatform, newBinSourcePath, []string{mirrorSrv.URL + "/nostr_golded"})
	if err != nil {
		t.Fatalf("BuildArtifactDescriptor failed: %v", err)
	}

	now := time.Now().Unix()
	manifest := &updater.UpdateManifest{
		Schema:       updater.ManifestSchemaVersion,
		VersionCode:  18,
		VersionName:  "1.0.17",
		ReleasedAt:   now,
		ExpiresAt:    now + 86400*30,
		ReleaseNotes: "GUI E2E automated release and atomic binary installation test",
		Artifacts: map[string]*updater.ArtifactDescriptor{
			targetPlatform: artDesc,
		},
	}
	if err := manifest.Sign(keyID, priv); err != nil {
		t.Fatalf("manifest.Sign failed: %v", err)
	}

	mKind, mContent, mTags, err := updater.ManifestToNostrEvent(manifest)
	if err != nil {
		t.Fatalf("ManifestToNostrEvent failed: %v", err)
	}
	manifestJSONBytes = []byte(mContent)

	// 4. Create GUI client and deliver signed Kind 30099 release event
	c, err := client.NewNostrClient(user.Nick, "EN.NOSTR.BBS", false)
	if err != nil {
		t.Fatalf("Failed to create client: %v", err)
	}
	defer c.Close()

	updateCh := make(chan *updater.UpdateManifest, 1)
	c.OnUpdateAvailable = func(m *updater.UpdateManifest, signers []string) {
		select {
		case updateCh <- m:
		default:
		}
	}

	origCh := models.BuildChannel
	models.BuildChannel = models.BuildChannelProd
	defer func() { models.BuildChannel = origCh }()

	c.HandleIncomingUpdateEvent(&models.Event{
		Kind:    mKind,
		Tags:    mTags,
		Content: mContent,
	})

	select {
	case discovered := <-updateCh:
		if discovered.VersionCode != 18 || discovered.VersionName != "1.0.17" {
			t.Fatalf("unexpected discovered version: %s (%d)", discovered.VersionName, discovered.VersionCode)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for OnUpdateAvailable after receiving Kind 30099")
	}

	// 5. Execute GUI goInstallUpdate flow: download artifact with progress + verify SHA-256/SHA3-512 + atomic binary replacement
	latestManifest := c.GetLatestUpdateManifest()
	if latestManifest == nil {
		t.Fatal("GetLatestUpdateManifest returned nil")
	}
	art := latestManifest.FindArtifact(c.GetTargetPlatform())
	if art == nil {
		t.Fatalf("no artifact found for platform %s", c.GetTargetPlatform())
	}

	downloadDest := filepath.Join(tmpDir, "downloaded_"+art.FileName)
	var lastPct int
	progressCalls := 0
	err = updater.DownloadArtifactToFile(context.Background(), art, downloadDest, nil, func(done, total int64) {
		progressCalls++
		if total > 0 {
			lastPct = int((done * 100) / total)
		}
	})
	if err != nil {
		t.Fatalf("DownloadArtifactToFile failed: %v", err)
	}
	if progressCalls == 0 || lastPct != 100 {
		t.Fatalf("expected download progress to reach 100%%, got %d%% (%d calls)", lastPct, progressCalls)
	}

	if err := updater.ApplyDesktopBinaryReplacement(runningBinPath, downloadDest); err != nil {
		t.Fatalf("ApplyDesktopBinaryReplacement failed: %v", err)
	}

	// 6. Verify running binary was atomically replaced with the new release binary
	replacedBytes, err := os.ReadFile(runningBinPath)
	if err != nil {
		t.Fatalf("failed to read replaced binary: %v", err)
	}
	if !bytes.Equal(replacedBytes, newBinaryBytes) {
		t.Fatalf("replaced binary content does not match new release payload (got %d bytes, want %d)", len(replacedBytes), len(newBinaryBytes))
	}
	info, err := os.Stat(runningBinPath)
	if err != nil {
		t.Fatalf("stat replaced binary failed: %v", err)
	}
	if info.Mode()&0111 == 0 {
		t.Fatalf("expected replaced binary to be executable, mode=%v", info.Mode())
	}
}

func TestGUI_MatchingVersionSuppression(t *testing.T) {
	sb := testenv.NewSandbox(t)
	user := sb.NewIdentity("guimatchingver")

	c, err := client.NewNostrClient(user.Nick, "EN.NOSTR.BBS", false)
	if err != nil {
		t.Fatalf("Failed to create client: %v", err)
	}
	defer c.Close()

	// Ensure running version matches the published version (origCode, origName)
	origCode, origName := updater.GetCurrentAppVersion()
	updater.SetCurrentAppVersion(origCode, origName)
	defer updater.SetCurrentAppVersion(origCode, origName)
	defer updater.ResetDefaultMaintainers()

	genPriv, genPub, gErr := crypto.GenerateHybridKeyPair()
	if gErr != nil {
		t.Fatalf("GenerateHybridKeyPair failed: %v", gErr)
	}
	updater.SetTrustedMaintainers([]*updater.MaintainerKey{
		{
			ID:         "dev-1",
			Name:       "Test Maintainer 1",
			Ed25519Hex: genPub.Ed25519Hex(),
			MLDSAHex:   genPub.MLDSAHex(),
			PublicKey:  genPub,
		},
	})

	now := time.Now().Unix()
	manifest := &updater.UpdateManifest{
		Schema:       updater.ManifestSchemaVersion,
		VersionCode:  origCode,
		VersionName:  origName,
		ReleasedAt:   now,
		ExpiresAt:    now + 86400*30,
		ReleaseNotes: "Matching version test",
		Artifacts:    map[string]*updater.ArtifactDescriptor{},
	}
	if err := manifest.Sign("dev-1", genPriv); err != nil {
		t.Fatalf("manifest.Sign failed: %v", err)
	}
	mKind, mContent, mTags, err := updater.ManifestToNostrEvent(manifest)
	if err != nil {
		t.Fatalf("ManifestToNostrEvent failed: %v", err)
	}
	schnorrPriv := make([]byte, 32)
	for i := range schnorrPriv {
		schnorrPriv[i] = byte(i + 3)
	}
	manifestEv, err := updater.BuildSignedNostrEvent(mKind, mContent, mTags, schnorrPriv)
	if err != nil {
		t.Fatalf("BuildSignedNostrEvent failed: %v", err)
	}
	pool := updater.NewRelayPublisherPool([]string{sb.Relay.URL})
	defer pool.Close()
	_ = pool.PublishEvent(context.Background(), manifestEv)

	updateCalled := false
	c.OnUpdateAvailable = func(m *updater.UpdateManifest, signers []string) {
		updateCalled = true
	}

	c.StartRelays()
	time.Sleep(300 * time.Millisecond)
	c.CheckForUpdates()

	// Wait 1.5 seconds to allow relay responses
	time.Sleep(1500 * time.Millisecond)

	if updateCalled {
		t.Fatal("c.OnUpdateAvailable must NOT be called when versions match")
	}

	st := c.GetUpdateStatus()
	if st["has_update"] == true {
		t.Fatalf("expected has_update=false when versions match, got %v", st["has_update"])
	}
}

func TestGUI_NostrRelayChunkDownloadE2E(t *testing.T) {
	sb := testenv.NewSandbox(t)
	user := sb.NewIdentity("guinostrchunks")

	origCode, origName := updater.GetCurrentAppVersion()
	updater.SetCurrentAppVersion(26, "1.0.26")
	defer updater.SetCurrentAppVersion(origCode, origName)
	defer updater.ResetDefaultMaintainers()

	genPriv, genPub, gErr := crypto.GenerateHybridKeyPair()
	if gErr != nil {
		t.Fatalf("GenerateHybridKeyPair failed: %v", gErr)
	}
	origCh := models.BuildChannel
	models.BuildChannel = models.BuildChannelProd
	defer func() { models.BuildChannel = origCh }()

	updater.SetTrustedMaintainers([]*updater.MaintainerKey{
		{
			ID:         "dev-1",
			Name:       "Test Maintainer 1",
			Ed25519Hex: genPub.Ed25519Hex(),
			MLDSAHex:   genPub.MLDSAHex(),
			PublicKey:  genPub,
		},
	})

	tmpDir := t.TempDir()
	runningBinPath := filepath.Join(tmpDir, "nostr_golded_running")
	if err := os.WriteFile(runningBinPath, []byte("old-binary"), 0755); err != nil {
		t.Fatalf("WriteFile running binary failed: %v", err)
	}

	newBinSourcePath := filepath.Join(tmpDir, "nostr_golded")
	// Repetitive + structured bytes (~350KB) that gzip-compress well (>10% savings) and split into multiple chunks
	var payloadBuf bytes.Buffer
	for i := 0; i < 4000; i++ {
		payloadBuf.WriteString(fmt.Sprintf("NOSTR_GOLDED_V1.0.28_CHUNK_LINE_%06d_AABBCCDDEEFFGGHHIIJJKKLLMMNNOOPP\n", i))
	}
	newBinaryBytes := payloadBuf.Bytes()
	if err := os.WriteFile(newBinSourcePath, newBinaryBytes, 0755); err != nil {
		t.Fatalf("WriteFile new binary failed: %v", err)
	}

	targetPlatform := fmt.Sprintf("%s-%s", runtime.GOOS, runtime.GOARCH)
	artDesc, payloadBytes, err := updater.BuildArtifactDescriptorWithOptions(targetPlatform, newBinSourcePath, nil, true)
	if err != nil {
		t.Fatalf("BuildArtifactDescriptorWithOptions failed: %v", err)
	}
	if !artDesc.GzipCompressed || artDesc.CompressedSize <= 0 {
		t.Fatalf("expected gzip compression to engage for compressible binary")
	}

	chunks, err := updater.CreateChunksFromBytes(payloadBytes, artDesc.NostrChunkSize, artDesc.SHA256)
	if err != nil {
		t.Fatalf("CreateChunksFromBytes failed: %v", err)
	}

	schnorrPriv := make([]byte, 32)
	for i := range schnorrPriv {
		schnorrPriv[i] = byte(i + 7)
	}

	var chunkEvents []*models.Event
	for _, chunk := range chunks {
		cKind, cContent, cTags, err := updater.ChunkToNostrEvent(chunk)
		if err != nil {
			t.Fatalf("ChunkToNostrEvent failed: %v", err)
		}
		ev, err := updater.BuildSignedNostrEvent(cKind, cContent, cTags, schnorrPriv)
		if err != nil {
			t.Fatalf("BuildSignedNostrEvent chunk failed: %v", err)
		}
		chunkEvents = append(chunkEvents, ev)
	}

	pool := updater.NewRelayPublisherPool([]string{sb.Relay.URL})
	defer pool.Close()
	if errs := pool.Connect(context.Background()); len(errs) > 0 {
		t.Fatalf("pool.Connect failed: %v", errs)
	}

	accCounts, unconfirmed := pool.PublishChunkEvents(context.Background(), chunkEvents, 6, 0, nil)
	if len(unconfirmed) > 0 || accCounts[sb.Relay.URL] != len(chunkEvents) {
		t.Fatalf("expected all %d chunks accepted by relay, got acc=%v unconfirmed=%v", len(chunkEvents), accCounts, unconfirmed)
	}

	now := time.Now().Unix()
	manifest := &updater.UpdateManifest{
		Schema:       updater.ManifestSchemaVersion,
		VersionCode:  28,
		VersionName:  "1.0.28",
		ReleasedAt:   now,
		ExpiresAt:    now + 86400*30,
		ReleaseNotes: "Pure Nostr chunk release test",
		Artifacts: map[string]*updater.ArtifactDescriptor{
			targetPlatform: artDesc,
		},
	}
	if err := manifest.Sign("dev-1", genPriv); err != nil {
		t.Fatalf("manifest.Sign failed: %v", err)
	}
	mKind, mContent, mTags, err := updater.ManifestToNostrEvent(manifest)
	if err != nil {
		t.Fatalf("ManifestToNostrEvent failed: %v", err)
	}
	manifestEv, err := updater.BuildSignedNostrEvent(mKind, mContent, mTags, schnorrPriv)
	if err != nil {
		t.Fatalf("BuildSignedNostrEvent manifest failed: %v", err)
	}
	pubRes := pool.PublishEvent(context.Background(), manifestEv)
	if res := pubRes[sb.Relay.URL]; len(res) < 2 || res[:2] != "OK" {
		t.Fatalf("Failed to publish manifest to relay: %v", pubRes)
	}

	c, err := client.NewNostrClient(user.Nick, "EN.NOSTR.BBS", false)
	if err != nil {
		t.Fatalf("Failed to create client: %v", err)
	}
	defer c.Close()

	updateCh := make(chan *updater.UpdateManifest, 1)
	c.OnUpdateAvailable = func(m *updater.UpdateManifest, signers []string) {
		select {
		case updateCh <- m:
		default:
		}
	}

	c.StartRelays()
	time.Sleep(400 * time.Millisecond)
	c.CheckForUpdates()

	select {
	case discovered := <-updateCh:
		if discovered.VersionCode != 28 {
			t.Fatalf("expected version 28, got %d", discovered.VersionCode)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for manifest from Nostr relay")
	}

	latestManifest := c.GetLatestUpdateManifest()
	art := latestManifest.FindArtifact(c.GetTargetPlatform())
	if art == nil {
		t.Fatalf("missing artifact for %s", c.GetTargetPlatform())
	}
	if len(art.URLs) != 0 {
		t.Fatalf("expected no HTTP URLs, got %v", art.URLs)
	}

	downloadDest := filepath.Join(tmpDir, "downloaded_nostr_only")
	var lastPct int
	chunkFetcher := c.NewRelayChunkFetcher(art.SHA256, art.NostrChunkCount, 20)
	err = updater.DownloadArtifactToFile(context.Background(), art, downloadDest, chunkFetcher, func(done, total int64) {
		if total > 0 {
			lastPct = int((done * 100) / total)
		}
	})
	if err != nil {
		t.Fatalf("DownloadArtifactToFile via pure Nostr chunks failed: %v", err)
	}
	if lastPct != 100 {
		t.Fatalf("expected 100%% progress, got %d%%", lastPct)
	}

	if err := updater.ApplyDesktopBinaryReplacement(runningBinPath, downloadDest); err != nil {
		t.Fatalf("ApplyDesktopBinaryReplacement failed: %v", err)
	}
	replacedBytes, err := os.ReadFile(runningBinPath)
	if err != nil {
		t.Fatalf("ReadFile replaced binary failed: %v", err)
	}
	if !bytes.Equal(replacedBytes, newBinaryBytes) {
		t.Fatalf("decompressed replaced binary mismatch: got %d bytes, want %d", len(replacedBytes), len(newBinaryBytes))
	}
}


