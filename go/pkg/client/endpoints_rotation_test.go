package client

import (
	"testing"
	"time"

	"nostr_bbs/pkg/crypto"
	"nostr_bbs/pkg/media"
	"nostr_bbs/pkg/models"
	"nostr_bbs/pkg/storage"
	"nostr_bbs/pkg/updater"
)

func setupEndpointsTestSigner(t *testing.T) *crypto.HybridPrivateKey {
	t.Helper()
	priv1, pub1, err := crypto.GenerateHybridKeyPair()
	if err != nil {
		t.Fatalf("GenerateHybridKeyPair: %v", err)
	}
	updater.SetTrustedMaintainers([]*updater.MaintainerKey{
		{ID: "dev-1", Name: "Test Dev 1", Ed25519Hex: pub1.Ed25519Hex(), MLDSAHex: pub1.MLDSAHex(), PublicKey: pub1},
	})
	t.Cleanup(updater.ResetDefaultMaintainers)
	return priv1
}

func signEndpointsEvent(t *testing.T, priv *crypto.HybridPrivateKey, ep *updater.NetworkEndpointsManifest) *models.Event {
	t.Helper()
	if err := ep.Sign("dev-1", priv); err != nil {
		t.Fatalf("ep.Sign: %v", err)
	}
	kind, content, tags, err := updater.EndpointsToNostrEvent(ep)
	if err != nil {
		t.Fatalf("EndpointsToNostrEvent: %v", err)
	}
	return &models.Event{
		Kind:      kind,
		CreatedAt: ep.PublishedAt,
		Tags:      tags,
		Content:   content,
	}
}

func TestClientEndpointsRotation_PersistMergeAndPreserveManualConfig(t *testing.T) {
	origCh := models.BuildChannel
	models.BuildChannel = models.BuildChannelProd
	defer func() { models.BuildChannel = origCh }()

	defer media.SetSignedBlossomServers(nil)
	priv1 := setupEndpointsTestSigner(t)

	st, err := storage.NewProfileStorageWithNetwork("test_ep_"+t.Name(), "test_ep_net_"+t.Name())
	if err != nil {
		t.Fatalf("NewProfileStorageWithNetwork: %v", err)
	}
	defer st.Close()

	manualRelays := []string{"wss://manual.example.org"}
	st.Config.Relays = append([]string(nil), manualRelays...)
	_ = st.SaveConfig()

	c := &NostrClient{
		Running:      false, // keep sockets stopped during unit test
		Storage:      st,
		RelayConns:   make(map[string]*RelayConnection),
		updateChunks: make(map[string]*updater.ChunkPayload),
	}

	now := time.Now().Unix()
	epRev2 := &updater.NetworkEndpointsManifest{
		Schema:         updater.EndpointsSchemaVersion,
		Channel:        "prod",
		Revision:       2,
		PublishedAt:    now,
		ExpiresAt:      now + 86400,
		Relays:         []string{"wss://rotated-relay.example.net"},
		BlossomServers: []string{"https://rotated-blossom.example.net"},
	}
	evRev2 := signEndpointsEvent(t, priv1, epRev2)
	c.HandleIncomingUpdateEvent(evRev2)

	// 1. Adopted in memory + persisted in SQLite sync_state + merged into Blossom pool.
	if got := c.GetLatestEndpointsManifest(); got == nil || got.Revision != 2 {
		t.Fatalf("expected rev 2 endpoints adopted, got %+v", got)
	}
	if rev := c.GetStoredEndpointsRevision(); rev != 2 {
		t.Fatalf("expected stored endpoints revision 2, got %d", rev)
	}
	blossom := media.GetEffectiveBlossomServers()
	if len(blossom) == 0 || blossom[0] != "https://rotated-blossom.example.net" {
		t.Fatalf("expected rotated Blossom server merged first, got %v", blossom)
	}

	// 2. Manual user Storage.Config.Relays MUST remain untouched!
	if len(st.Config.Relays) != 1 || st.Config.Relays[0] != "wss://manual.example.org" {
		t.Fatalf("expected manual user relays untouched, got %v", st.Config.Relays)
	}

	// 3. Downgrade (rev 1) and expired (rev 3 with past ExpiresAt) MUST be rejected.
	epRev1 := &updater.NetworkEndpointsManifest{
		Schema:      updater.EndpointsSchemaVersion,
		Channel:     "prod",
		Revision:    1,
		PublishedAt: now,
		ExpiresAt:   now + 86400,
		Relays:      []string{"wss://downgrade.example.net"},
	}
	c.HandleIncomingUpdateEvent(signEndpointsEvent(t, priv1, epRev1))
	if got := c.GetLatestEndpointsManifest(); got == nil || got.Revision != 2 {
		t.Fatalf("expected downgrade rev 1 rejected, still rev 2; got %+v", got)
	}

	epExpired := &updater.NetworkEndpointsManifest{
		Schema:      updater.EndpointsSchemaVersion,
		Channel:     "prod",
		Revision:    3,
		PublishedAt: now - 7200,
		ExpiresAt:   now - 60,
		Relays:      []string{"wss://expired.example.net"},
	}
	c.HandleIncomingUpdateEvent(signEndpointsEvent(t, priv1, epExpired))
	if got := c.GetLatestEndpointsManifest(); got == nil || got.Revision != 2 {
		t.Fatalf("expected expired rev 3 rejected, still rev 2; got %+v", got)
	}

	// 4. Fresh client instance restores rev 2 from SQLite sync_state cleanly.
	media.SetSignedBlossomServers(nil)
	c2 := &NostrClient{
		Running:      false,
		Storage:      st,
		RelayConns:   make(map[string]*RelayConnection),
		updateChunks: make(map[string]*updater.ChunkPayload),
	}
	restored := c2.LoadCachedNetworkEndpoints()
	if restored == nil || restored.Revision != 2 {
		t.Fatalf("expected restored endpoints rev 2 from SQLite sync_state, got %+v", restored)
	}
	if bl := media.GetEffectiveBlossomServers(); len(bl) == 0 || bl[0] != "https://rotated-blossom.example.net" {
		t.Fatalf("expected restored Blossom server in effective pool, got %v", bl)
	}
}
