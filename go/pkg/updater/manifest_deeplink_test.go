package updater

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"nostr_bbs/pkg/crypto"
)

func TestManifestDeepLinkWebURLSignedAndBackwardCompatible(t *testing.T) {
	now := time.Now().Unix()

	// 1. Omitting DeepLinkWebURL must not include the field in CanonicalBytes
	mOld := &UpdateManifest{
		Schema:       ManifestSchemaVersion,
		Channel:      "prod",
		VersionCode:  999,
		VersionName:  "1.9.99",
		ReleasedAt:   now,
		ExpiresAt:    now + 3600,
		ReleaseNotes: "legacy manifest",
		Artifacts:    map[string]*ArtifactDescriptor{},
	}
	canonOld, err := mOld.CanonicalBytes()
	if err != nil {
		t.Fatalf("CanonicalBytes old failed: %v", err)
	}
	if bytes.Contains(canonOld, []byte("deeplink_web_url")) {
		t.Fatalf("expected deeplink_web_url omitted when empty, got %s", string(canonOld))
	}

	// 2. Including DeepLinkWebURL must be covered by the hybrid signature
	var roster []*MaintainerKey
	var privs []*crypto.HybridPrivateKey
	for i := 0; i < 3; i++ {
		priv, pub, err := crypto.GenerateHybridKeyPair()
		if err != nil {
			t.Fatalf("GenerateHybridKeyPair failed: %v", err)
		}
		id := "dev-" + string(rune('1'+i))
		roster = append(roster, &MaintainerKey{
			ID:         id,
			Ed25519Hex: pub.Ed25519Hex(),
			MLDSAHex:   pub.MLDSAHex(),
			PublicKey:  pub,
		})
		privs = append(privs, priv)
	}

	mNew := &UpdateManifest{
		Schema:         ManifestSchemaVersion,
		Channel:        "prod",
		VersionCode:    999,
		VersionName:    "1.9.99",
		ReleasedAt:     now,
		ExpiresAt:      now + 3600,
		ReleaseNotes:   "with latest deeplink url",
		DeepLinkWebURL: "https://latest.nsite.lol",
		Artifacts: map[string]*ArtifactDescriptor{
			"darwin-arm64": {
				Platform: "darwin-arm64",
				FileName: "voq",
				Size:     1024,
				SHA256:   strings.Repeat("a", 64),
				SHA3_512: strings.Repeat("b", 128),
			},
		},
	}
	for i, priv := range privs {
		if err := mNew.Sign(roster[i].ID, priv); err != nil {
			t.Fatalf("Sign failed: %v", err)
		}
	}

	res := mNew.Verify(1, now, roster)
	if !res.Valid || res.ValidSignerCount != 3 {
		t.Fatalf("expected valid 3-of-3 signature, got %+v", res)
	}

	// Tampering with DeepLinkWebURL must invalidate signatures
	mNew.DeepLinkWebURL = "https://evil.example.com"
	resTampered := mNew.Verify(1, now, roster)
	if resTampered.Valid {
		t.Fatalf("expected tampered DeepLinkWebURL to fail verification, got %+v", resTampered)
	}
}
