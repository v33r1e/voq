package client

import (
	"context"
	"testing"
	"time"

	"nostr_bbs/pkg/media"
	"nostr_bbs/pkg/models"
	"nostr_bbs/pkg/storage"
	"nostr_bbs/pkg/updater"
)

func TestFDroidSelfUpdaterDisabledPreservesEndpointsRotation(t *testing.T) {
	origCh := models.BuildChannel
	origSelfUpd := models.SelfUpdaterEnabled
	models.BuildChannel = models.BuildChannelProd
	models.SelfUpdaterEnabled = "false"
	t.Cleanup(func() {
		models.BuildChannel = origCh
		models.SelfUpdaterEnabled = origSelfUpd
		media.SetSignedBlossomServers(nil)
	})

	if models.IsSelfUpdaterEnabled() {
		t.Fatal("expected models.IsSelfUpdaterEnabled() == false when SelfUpdaterEnabled=\"false\"")
	}

	origCode, origName := updater.GetCurrentAppVersion()
	updater.SetCurrentAppVersion(11, "1.0.10")
	t.Cleanup(func() { updater.SetCurrentAppVersion(origCode, origName) })

	priv1 := setupEndpointsTestSigner(t)

	st, err := storage.NewProfileStorageWithNetwork("test_fdroid_upd_"+t.Name(), "test_fdroid_net_"+t.Name())
	if err != nil {
		t.Fatalf("NewProfileStorageWithNetwork: %v", err)
	}
	defer st.Close()

	c := &NostrClient{
		Running:      false,
		Storage:      st,
		RelayConns:   make(map[string]*RelayConnection),
		updateChunks: make(map[string]*updater.ChunkPayload),
	}

	notified := false
	c.OnUpdateAvailable = func(_ *updater.UpdateManifest, _ []string) {
		notified = true
	}

	now := time.Now().Unix()

	// 1. Signed binary release manifest MUST be ignored when self-updater is disabled.
	m := &updater.UpdateManifest{
		Channel:     "prod",
		VersionCode: 99,
		VersionName: "2.0.0",
		ReleasedAt:  now,
		ExpiresAt:   now + 86400,
	}
	if err := m.Sign("dev-1", priv1); err != nil {
		t.Fatalf("m.Sign: %v", err)
	}
	kind, content, tags, err := updater.ManifestToNostrEvent(m)
	if err != nil {
		t.Fatalf("ManifestToNostrEvent: %v", err)
	}
	c.HandleIncomingUpdateEvent(&models.Event{
		Kind:      kind,
		CreatedAt: now,
		Tags:      tags,
		Content:   content,
	})

	if notified {
		t.Fatal("expected OnUpdateAvailable NOT to fire when binary self-updater is disabled")
	}
	if c.GetLatestUpdateManifest() != nil {
		t.Fatal("expected GetLatestUpdateManifest() == nil when binary self-updater is disabled")
	}
	stMap := c.GetUpdateStatus()
	if stMap["has_update"] == true {
		t.Fatalf("expected has_update=false when self-updater is disabled, got %v", stMap)
	}
	if stMap["self_updater_enabled"] != false {
		t.Fatalf("expected self_updater_enabled=false, got %v", stMap["self_updater_enabled"])
	}

	// 2. Binary chunks MUST be ignored.
	chunk := &updater.ChunkPayload{
		ArtifactSHA256: "fdroidsha",
		ChunkIndex:     0,
		TotalChunks:    1,
		ChunkSHA256:    "chunksha",
		DataB64:        "SGVsbG8=",
	}
	_, chunkContent, _, _ := updater.ChunkToNostrEvent(chunk)
	c.HandleIncomingUpdateEvent(&models.Event{
		Kind:      updater.ChunkNostrKind,
		CreatedAt: now,
		Content:   chunkContent,
	})
	c.updateChunksMu.RLock()
	_, chunkStored := c.updateChunks["fdroidsha:0"]
	c.updateChunksMu.RUnlock()
	if chunkStored {
		t.Fatal("expected binary update chunks to be ignored when self-updater is disabled")
	}

	// 3. GitHub Releases fallback MUST fail closed without HTTP requests.
	if got, err := c.CheckForUpdatesViaGitHubFallback(context.Background()); err == nil || got != nil {
		t.Fatalf("expected CheckForUpdatesViaGitHubFallback error when self-updater disabled, got (%v, %v)", got, err)
	}

	// 4. Signed dynamic endpoints rotation (Kind 30099 #d: nostr-golded-endpoints) MUST STILL WORK.
	epRev2 := &updater.NetworkEndpointsManifest{
		Schema:         updater.EndpointsSchemaVersion,
		Channel:        "prod",
		Revision:       2,
		PublishedAt:    now,
		ExpiresAt:      now + 86400,
		Relays:         []string{"wss://fdroid-rotated-relay.example.net"},
		BlossomServers: []string{"https://fdroid-rotated-blossom.example.net"},
	}
	c.HandleIncomingUpdateEvent(signEndpointsEvent(t, priv1, epRev2))

	if rev := c.GetStoredEndpointsRevision(); rev != 2 {
		t.Fatalf("expected signed endpoints revision 2 to be adopted in fdroid build, got %d", rev)
	}
	if ep := c.GetLatestEndpointsManifest(); ep == nil || len(ep.Relays) != 1 || ep.Relays[0] != "wss://fdroid-rotated-relay.example.net" {
		t.Fatalf("expected latest endpoints manifest to be adopted in fdroid build, got %+v", ep)
	}
}
