package client

import (
	"strings"
	"testing"
	"time"

	"nostr_bbs/pkg/crypto"
	"nostr_bbs/pkg/models"
	"nostr_bbs/pkg/storage"
	"nostr_bbs/pkg/updater"
)

func TestClientUpdaterIntegration(t *testing.T) {
	origCh := models.BuildChannel
	models.BuildChannel = models.BuildChannelProd
	defer func() { models.BuildChannel = origCh }()

	origCode, origName := updater.GetCurrentAppVersion()
	updater.SetCurrentAppVersion(11, "1.0.10")
	defer updater.SetCurrentAppVersion(origCode, origName)

	c := &NostrClient{
		Running:      true,
		updateChunks: make(map[string]*updater.ChunkPayload),
	}

	// 1. Initial status
	st := c.GetUpdateStatus()
	if st["has_update"] == true {
		t.Fatal("expected has_update=false initially")
	}

	// 2. Create signed manifest for v1.0.11 (version code 12)
	now := time.Now().Unix()
	b := &UpdateManifestBuilder{
		VersionCode: 12,
		VersionName: "1.0.11",
		Now:         now,
	}
	m := b.Build(t)

	_, content, _, err := updater.ManifestToNostrEvent(m)
	if err != nil {
		t.Fatalf("ManifestToNostrEvent failed: %v", err)
	}

	var notifiedVersion string
	var notifiedSigners []string
	c.OnUpdateAvailable = func(manifest *updater.UpdateManifest, signers []string) {
		notifiedVersion = manifest.VersionName
		notifiedSigners = signers
	}

	ev := &models.Event{
		Kind:      updater.ManifestNostrKind,
		Content:   content,
		CreatedAt: now,
	}

	// Handle incoming event
	c.HandleIncomingUpdateEvent(ev)

	if notifiedVersion != "1.0.11" {
		t.Fatalf("expected notification for 1.0.11, got %s", notifiedVersion)
	}
	if len(notifiedSigners) < 3 {
		t.Fatalf("expected at least 3 signers, got %d", len(notifiedSigners))
	}

	// Check updated status
	st2 := c.GetUpdateStatus()
	if st2["has_update"] != true {
		t.Fatal("expected has_update=true after valid manifest event")
	}
	if st2["update_version_name"] != "1.0.11" {
		t.Fatalf("expected 1.0.11, got %v", st2["update_version_name"])
	}

	// 3. Test chunk event handling
	chunk := &updater.ChunkPayload{
		ArtifactSHA256: "testsha256",
		ChunkIndex:     0,
		TotalChunks:    1,
		ChunkSHA256:    "chunk0sha",
		DataB64:        "SGVsbG8=",
	}
	_, chunkContent, _, _ := updater.ChunkToNostrEvent(chunk)
	chunkEv := &models.Event{
		Kind:      updater.ChunkNostrKind,
		Content:   chunkContent,
		CreatedAt: now,
	}
	c.HandleIncomingUpdateEvent(chunkEv)

	c.updateChunksMu.RLock()
	cachedChunk, ok := c.updateChunks["testsha256:0"]
	c.updateChunksMu.RUnlock()

	if !ok || cachedChunk == nil || cachedChunk.DataB64 != "SGVsbG8=" {
		t.Fatalf("expected chunk to be stored in client cache, got %v", cachedChunk)
	}

	// 4. Test DismissUpdate
	c.DismissUpdate(12)
	st3 := c.GetUpdateStatus()
	if st3["dismissed_version"] != 12 {
		t.Fatalf("expected dismissed_version=12, got %v", st3["dismissed_version"])
	}

	// Subsequent event with same version should NOT trigger notification callback
	notifiedVersion = ""
	c.HandleIncomingUpdateEvent(ev)
	if notifiedVersion != "" {
		t.Fatalf("expected dismissed version to suppress popup, but callback fired: %s", notifiedVersion)
	}
}

func TestClientUpdaterAlienKeyRejected(t *testing.T) {
	origCh := models.BuildChannel
	models.BuildChannel = models.BuildChannelProd
	defer func() { models.BuildChannel = origCh }()

	origCode, origName := updater.GetCurrentAppVersion()
	updater.SetCurrentAppVersion(11, "1.0.10")
	defer updater.SetCurrentAppVersion(origCode, origName)

	c := &NostrClient{
		Running:      true,
		updateChunks: make(map[string]*updater.ChunkPayload),
	}

	// 1. Setup trusted maintainers with a known key
	_, pub1, _ := crypto.GenerateHybridKeyPair()
	updater.SetTrustedMaintainers([]*updater.MaintainerKey{
		{ID: "legit-maintainer", Name: "Legit", Ed25519Hex: pub1.Ed25519Hex(), MLDSAHex: pub1.MLDSAHex(), PublicKey: pub1},
	})
	t.Cleanup(updater.ResetDefaultMaintainers)

	// 2. Generate an attacker alien key
	alienSeed := make([]byte, 32)
	for i := range alienSeed {
		alienSeed[i] = 0xEE
	}
	alienPriv, _, err := crypto.DeriveHybridKeyPairFromMasterKey(alienSeed, "attacker-key")
	if err != nil {
		t.Fatalf("failed to derive alien key: %v", err)
	}

	now := time.Now().Unix()
	m := &updater.UpdateManifest{
		Schema:       updater.ManifestSchemaVersion,
		VersionCode:  12,
		VersionName:  "1.0.11",
		ReleasedAt:   now - 60,
		ExpiresAt:    now + 86400*30,
		ReleaseNotes: "Compromised malicious update",
		Artifacts: map[string]*updater.ArtifactDescriptor{
			"darwin-arm64": {
				Platform: "darwin-arm64",
				FileName: "nostr_golded_darwin_arm64",
				Size:     1000,
				SHA256:   "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855",
			},
		},
	}

	// Sign manifest with alien key
	if err := m.Sign("attacker_key_id", alienPriv); err != nil {
		t.Fatalf("failed to sign with alien key: %v", err)
	}

	_, content, _, err := updater.ManifestToNostrEvent(m)
	if err != nil {
		t.Fatalf("ManifestToNostrEvent failed: %v", err)
	}

	callbackCalled := false
	c.OnUpdateAvailable = func(manifest *updater.UpdateManifest, signers []string) {
		callbackCalled = true
	}

	ev := &models.Event{
		Kind:      updater.ManifestNostrKind,
		Content:   content,
		CreatedAt: now,
	}

	c.HandleIncomingUpdateEvent(ev)

	if callbackCalled {
		t.Fatal("OnUpdateAvailable must NOT be called for manifest signed by untrusted alien key")
	}

	st := c.GetUpdateStatus()
	if st["has_update"] == true {
		t.Fatal("has_update must be false when signature is invalid")
	}
	lastErr, _ := st["last_update_error"].(string)
	if lastErr == "" {
		t.Fatal("expected last_update_error to be recorded in client status")
	}
	if !strings.Contains(lastErr, "untrusted signature(s) detected") {
		t.Fatalf("expected last_update_error to mention untrusted signature, got: %s", lastErr)
	}
}

func TestClientUpdaterMatchingVersionAndSinceShift(t *testing.T) {
	origCh := models.BuildChannel
	models.BuildChannel = models.BuildChannelProd
	defer func() { models.BuildChannel = origCh }()

	origCode, origName := updater.GetCurrentAppVersion()
	updater.SetCurrentAppVersion(23, "1.0.23")
	defer updater.SetCurrentAppVersion(origCode, origName)

	tempProf := "test_prof_" + t.Name()
	tempNet := "test_net_" + t.Name()
	ps, err := storage.NewProfileStorageWithNetwork(tempProf, tempNet)
	if err != nil {
		t.Fatalf("failed to create profile storage: %v", err)
	}
	defer ps.Close()

	c := &NostrClient{
		Running:      true,
		Storage:      ps,
		updateChunks: make(map[string]*updater.ChunkPayload),
	}

	// 1. Initially since watermark is 0
	if since := c.GetUpdateSince(); since != 0 {
		t.Fatalf("expected initial since to be 0, got %d", since)
	}

	// 2. AdvanceUpdateSince sets and shifts watermark
	c.AdvanceUpdateSince(1700000000)
	if since := c.GetUpdateSince(); since != 1700000000 {
		t.Fatalf("expected since=1700000000, got %d", since)
	}

	// Moving backwards must not shift backwards
	c.AdvanceUpdateSince(1600000000)
	if since := c.GetUpdateSince(); since != 1700000000 {
		t.Fatalf("expected since to stay 1700000000, got %d", since)
	}

	// 3. Manifest with MATCHING version code (23 == 23)
	now := int64(1700000500)
	b := &UpdateManifestBuilder{
		VersionCode: 23,
		VersionName: "1.0.23",
		Now:         now,
	}
	m := b.Build(t)

	_, content, _, err := updater.ManifestToNostrEvent(m)
	if err != nil {
		t.Fatalf("ManifestToNostrEvent failed: %v", err)
	}

	callbackCalled := false
	c.OnUpdateAvailable = func(manifest *updater.UpdateManifest, signers []string) {
		callbackCalled = true
	}

	ev := &models.Event{
		Kind:      updater.ManifestNostrKind,
		Content:   content,
		CreatedAt: now,
	}

	// Handle incoming event with version 23 matching current app version 23
	c.HandleIncomingUpdateEvent(ev)

	// Callback must NOT be called
	if callbackCalled {
		t.Fatal("OnUpdateAvailable must NOT be called when manifest version == current app version")
	}

	// Status must report has_update = false
	st := c.GetUpdateStatus()
	if st["has_update"] == true {
		t.Fatal("has_update must be false when manifest version matches current app version")
	}

	// Watermark must have been shifted forward to ev.CreatedAt
	if since := c.GetUpdateSince(); since != now {
		t.Fatalf("expected since to advance to %d, got %d", now, since)
	}
}

func TestMatchingVersionNameSuppression(t *testing.T) {
	origCode, origName := updater.GetCurrentAppVersion()
	updater.SetCurrentAppVersion(24, "1.0.24")
	defer updater.SetCurrentAppVersion(origCode, origName)

	now := time.Now().Unix()
	tempProf := "test_prof_" + t.Name()
	tempNet := "test_net_" + t.Name()
	ps, err := storage.NewProfileStorageWithNetwork(tempProf, tempNet)
	if err != nil {
		t.Fatalf("failed to create profile storage: %v", err)
	}
	defer ps.Close()

	c := &NostrClient{
		Running:      true,
		Storage:      ps,
		updateChunks: make(map[string]*updater.ChunkPayload),
	}

	// Manifest with higher code but same version name "v1.0.24" vs "1.0.24"
	b := &UpdateManifestBuilder{
		VersionCode: 999,
		VersionName: "v1.0.24",
		Now:         now,
	}
	m := b.Build(t)

	_, content, _, err := updater.ManifestToNostrEvent(m)
	if err != nil {
		t.Fatalf("ManifestToNostrEvent failed: %v", err)
	}

	callbackCalled := false
	c.OnUpdateAvailable = func(manifest *updater.UpdateManifest, signers []string) {
		callbackCalled = true
	}

	ev := &models.Event{
		Kind:      updater.ManifestNostrKind,
		Content:   content,
		CreatedAt: now,
	}

	c.HandleIncomingUpdateEvent(ev)

	// Callback must NOT be called because version names match
	if callbackCalled {
		t.Fatal("OnUpdateAvailable must NOT be called when manifest version name matches current app version name")
	}

	// Status must report has_update = false
	st := c.GetUpdateStatus()
	if st["has_update"] == true {
		t.Fatal("has_update must be false when manifest version name matches current app version name")
	}

	// TUI snapshot must also report UpdateAvailable = false
	snap := c.RefreshSnapshotNow()
	if snap.UpdateAvailable {
		t.Fatal("snap.UpdateAvailable must be false when manifest version name matches current app version name")
	}
}

type UpdateManifestBuilder struct {
	VersionCode int
	VersionName string
	Now         int64
}

func (b *UpdateManifestBuilder) Build(t *testing.T) *updater.UpdateManifest {
	priv1, pub1, _ := crypto.GenerateHybridKeyPair()
	priv2, pub2, _ := crypto.GenerateHybridKeyPair()
	priv3, pub3, _ := crypto.GenerateHybridKeyPair()

	updater.SetTrustedMaintainers([]*updater.MaintainerKey{
		{ID: "dev-1", Name: "Mock Dev 1", Ed25519Hex: pub1.Ed25519Hex(), MLDSAHex: pub1.MLDSAHex(), PublicKey: pub1},
		{ID: "dev-2", Name: "Mock Dev 2", Ed25519Hex: pub2.Ed25519Hex(), MLDSAHex: pub2.MLDSAHex(), PublicKey: pub2},
		{ID: "dev-3", Name: "Mock Dev 3", Ed25519Hex: pub3.Ed25519Hex(), MLDSAHex: pub3.MLDSAHex(), PublicKey: pub3},
	})
	t.Cleanup(updater.ResetDefaultMaintainers)

	m := &updater.UpdateManifest{
		Schema:       updater.ManifestSchemaVersion,
		VersionCode:  b.VersionCode,
		VersionName:  b.VersionName,
		ReleasedAt:   b.Now - 60,
		ExpiresAt:    b.Now + 86400*30,
		ReleaseNotes: "Test release notes",
		Artifacts: map[string]*updater.ArtifactDescriptor{
			"darwin-arm64": {
				Platform: "darwin-arm64",
				FileName: "nostr_golded_darwin_arm64",
				Size:     1000,
				SHA256:   "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855",
			},
			"android-universal": {
				Platform: "android-universal",
				FileName: "nostr_golded.apk",
				Size:     1000,
				SHA256:   "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855",
			},
		},
	}

	_ = m.Sign("dev-1", priv1)
	_ = m.Sign("dev-2", priv2)
	_ = m.Sign("dev-3", priv3)

	return m
}

func TestClientUpdaterSkipsProdManifestInTestChannel(t *testing.T) {
	origCh := models.BuildChannel
	models.BuildChannel = models.BuildChannelTest
	defer func() { models.BuildChannel = origCh }()

	origCode, origName := updater.GetCurrentAppVersion()
	updater.SetCurrentAppVersion(11, "1.0.10")
	defer updater.SetCurrentAppVersion(origCode, origName)

	c := &NostrClient{
		Running:      true,
		updateChunks: make(map[string]*updater.ChunkPayload),
	}

	now := time.Now().Unix()
	m := (&UpdateManifestBuilder{
		VersionCode: 99,
		VersionName: "9.9.9",
		Now:         now,
	}).Build(t)

	_, content, _, err := updater.ManifestToNostrEvent(m)
	if err != nil {
		t.Fatalf("ManifestToNostrEvent failed: %v", err)
	}

	notified := false
	c.OnUpdateAvailable = func(manifest *updater.UpdateManifest, signers []string) {
		notified = true
	}

	c.HandleIncomingUpdateEvent(&models.Event{
		Kind:      updater.ManifestNostrKind,
		Content:   content,
		CreatedAt: now,
	})

	if notified {
		t.Fatal("test build channel MUST skip prod manifest notifications")
	}
	if c.GetLatestUpdateManifest() != nil {
		t.Fatal("test build channel MUST NOT store prod update manifest")
	}
}

func TestCachedUpdateManifestPersistenceAcrossRestart(t *testing.T) {
	origCh := models.BuildChannel
	models.BuildChannel = models.BuildChannelProd
	defer func() { models.BuildChannel = origCh }()

	origCode, origName := updater.GetCurrentAppVersion()
	updater.SetCurrentAppVersion(42, "1.0.42")
	defer updater.SetCurrentAppVersion(origCode, origName)

	ps, err := storage.NewProfileStorageWithNetwork("test_prof_"+t.Name(), "test_net_"+t.Name())
	if err != nil {
		t.Fatalf("failed to create profile storage: %v", err)
	}
	defer ps.Close()

	c1 := &NostrClient{
		Running:      true,
		Storage:      ps,
		updateChunks: make(map[string]*updater.ChunkPayload),
	}

	now := time.Now().Unix()
	m := (&UpdateManifestBuilder{
		VersionCode: 43,
		VersionName: "1.0.43",
		Now:         now,
	}).Build(t)

	_, content, _, err := updater.ManifestToNostrEvent(m)
	if err != nil {
		t.Fatalf("ManifestToNostrEvent failed: %v", err)
	}

	c1.HandleIncomingUpdateEvent(&models.Event{
		Kind:      updater.ManifestNostrKind,
		Content:   content,
		CreatedAt: now,
	})

	// Simulate app restart with a fresh NostrClient pointing at the same SQLite storage.
	c2 := &NostrClient{
		Running:      true,
		Storage:      ps,
		updateChunks: make(map[string]*updater.ChunkPayload),
	}
	st := c2.GetUpdateStatus()
	if st["has_update"] != true {
		t.Fatalf("expected cached update manifest to be restored after restart, got status=%+v", st)
	}
	if st["update_version_code"] != 43 {
		t.Fatalf("expected restored version code 43, got %v", st["update_version_code"])
	}

	// Once upgraded to >= 43, cached manifest must no longer report an update.
	updater.SetCurrentAppVersion(43, "1.0.43")
	stUpgraded := c2.GetUpdateStatus()
	if stUpgraded["has_update"] == true {
		t.Fatalf("expected has_update=false after upgrading to 43, got %+v", stUpgraded)
	}
}

func TestLowPowerModeSkippedDuringUpdateDownload(t *testing.T) {
	origCh := models.BuildChannel
	models.BuildChannel = models.BuildChannelProd
	defer func() { models.BuildChannel = origCh }()

	c := &NostrClient{
		Running: true,
	}
	c.SetUpdateDownloading(true)
	c.EnterLowPowerMode()
	if c.IsLowPowerMode() {
		t.Fatal("expected EnterLowPowerMode to be skipped while SetUpdateDownloading(true)")
	}

	c.SetUpdateDownloading(false)
	c.EnterLowPowerMode()
	if !c.IsLowPowerMode() {
		t.Fatal("expected EnterLowPowerMode to succeed after SetUpdateDownloading(false)")
	}

	c.CheckForUpdates()
	if c.IsLowPowerMode() {
		t.Fatal("expected CheckForUpdates to exit low-power mode")
	}
}

