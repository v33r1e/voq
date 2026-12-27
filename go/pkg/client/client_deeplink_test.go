package client

import (
	"errors"
	"testing"

	"nostr_bbs/pkg/models"
	"nostr_bbs/pkg/storage"
)

func TestResolveDeepLinkPublicAndSecretNetworkAccess(t *testing.T) {
	secretKey := "snet_alpha_vault_key_42"
	otherSecretKey := "snet_omega_denied_key_99"
	evID := "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"

	c := &NostrClient{
		NetworkKey: models.DefaultNetworkKey(),
		Storage: &storage.ProfileStorage{
			Config: models.ProfileConfig{
				SavedNetworks: []models.SavedNetwork{
					{Name: "Alpha Vault", Key: secretKey},
				},
			},
		},
		AreaRawMessages: map[string][]*models.Message{
			"RU.VOQ.GENERAL": {
				{ID: evID},
			},
		},
	}

	// 1. Public echo link -> allowed, no switch needed
	pubEchoURI, err := models.BuildEchoDeepLink("RU.VOQ.GENERAL", models.DefaultNetworkKey())
	if err != nil {
		t.Fatalf("BuildEchoDeepLink failed: %v", err)
	}
	resPubEcho, err := c.ResolveDeepLink(pubEchoURI)
	if err != nil {
		t.Fatalf("ResolveDeepLink public echo failed: %v", err)
	}
	if resPubEcho.AccessDenied || resPubEcho.NeedsNetworkSwitch || resPubEcho.DeepLink.Area != "RU.VOQ.GENERAL" {
		t.Fatalf("unexpected public echo resolution: %+v", resPubEcho)
	}

	// 2. Public post already cached locally
	pubPostURI, err := models.BuildPostDeepLink(evID, "RU.VOQ.GENERAL", models.DefaultNetworkKey())
	if err != nil {
		t.Fatalf("BuildPostDeepLink failed: %v", err)
	}
	resPubPost, err := c.ResolveDeepLink(pubPostURI)
	if err != nil {
		t.Fatalf("ResolveDeepLink public post failed: %v", err)
	}
	if !resPubPost.PostFoundLocally || resPubPost.AccessDenied {
		t.Fatalf("expected cached public post, got %+v", resPubPost)
	}

	// 3. Authorized secret-network post -> resolves to Alpha Vault and marks NeedsNetworkSwitch
	authPostURI, err := models.BuildPostDeepLink(evID, "ALPHA.OPS", secretKey)
	if err != nil {
		t.Fatalf("BuildPostDeepLink secret failed: %v", err)
	}
	resAuth, err := c.ResolveDeepLink(authPostURI)
	if err != nil {
		t.Fatalf("ResolveDeepLink authorized secret post failed: %v", err)
	}
	if resAuth.AccessDenied || !resAuth.NeedsNetworkSwitch || resAuth.TargetNetworkKey != secretKey || resAuth.TargetNetworkName != "Alpha Vault" {
		t.Fatalf("unexpected authorized secret resolution: %+v", resAuth)
	}

	// 4. Unauthorized secret-network post -> returns ErrSecretNetworkAccessDenied with zero relay fetch
	deniedPostURI, err := models.BuildPostDeepLink(evID, "OMEGA.OPS", otherSecretKey)
	if err != nil {
		t.Fatalf("BuildPostDeepLink denied secret failed: %v", err)
	}
	resDenied, err := c.ResolveDeepLink(deniedPostURI)
	if !errors.Is(err, ErrSecretNetworkAccessDenied) {
		t.Fatalf("expected ErrSecretNetworkAccessDenied, got %v", err)
	}
	if resDenied == nil || !resDenied.AccessDenied || resDenied.PostFetchDispatched {
		t.Fatalf("expected AccessDenied=true and PostFetchDispatched=false, got %+v", resDenied)
	}

	// 5. Unauthorized secret-network echo -> returns ErrSecretNetworkAccessDenied
	deniedEchoURI, err := models.BuildEchoDeepLink("OMEGA.OPS", otherSecretKey)
	if err != nil {
		t.Fatalf("BuildEchoDeepLink denied secret failed: %v", err)
	}
	resDeniedEcho, err := c.ResolveDeepLink(deniedEchoURI)
	if !errors.Is(err, ErrSecretNetworkAccessDenied) || resDeniedEcho == nil || !resDeniedEcho.AccessDenied {
		t.Fatalf("expected ErrSecretNetworkAccessDenied for echo, got res=%+v err=%v", resDeniedEcho, err)
	}
}
