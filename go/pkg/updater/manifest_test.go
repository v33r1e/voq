package updater

import (
	"strings"
	"testing"
	"time"

	"nostr_bbs/pkg/crypto"
)

func TestManifestQuorumAndVerification(t *testing.T) {
	// Initialize default 10 maintainers
	roster := GetTrustedMaintainers()
	if len(roster) != TotalMaintainerSlots {
		t.Fatalf("expected %d maintainers, got %d", TotalMaintainerSlots, len(roster))
	}

	// Derive private keys for slot 1, 2, and 3
	priv1, _, err := DeriveSlotKeypair(1)
	if err != nil {
		t.Fatalf("failed to derive slot 1: %v", err)
	}
	priv2, _, err := DeriveSlotKeypair(2)
	if err != nil {
		t.Fatalf("failed to derive slot 2: %v", err)
	}
	priv3, _, err := DeriveSlotKeypair(3)
	if err != nil {
		t.Fatalf("failed to derive slot 3: %v", err)
	}

	now := time.Now().Unix()
	manifest := &UpdateManifest{
		Schema:       ManifestSchemaVersion,
		VersionCode:  12,
		VersionName:  "1.0.11",
		ReleasedAt:   now - 100,
		ExpiresAt:    now + 86400*30,
		ReleaseNotes: "Test release notes with PQC",
		Artifacts: map[string]*ArtifactDescriptor{
			"darwin-arm64": {
				Platform: "darwin-arm64",
				FileName: "nostr_golded_darwin_arm64",
				Size:     18500000,
				SHA256:   "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855",
				SHA3_512: "a69f73cca23a9ac5c8b567dc185a756e97c982164fe25859e0d1dcc1475c80a615b212320153dd4389b59d1834b663a45b104f2967f24ecb1ff3306947182999",
				URLs:     []string{"https://example.com/bin"},
			},
			"android-universal": {
				Platform: "android-universal",
				FileName: "nostr_golded.apk",
				Size:     17500000,
				SHA256:   "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855",
				SHA3_512: "a69f73cca23a9ac5c8b567dc185a756e97c982164fe25859e0d1dcc1475c80a615b212320153dd4389b59d1834b663a45b104f2967f24ecb1ff3306947182999",
			},
		},
	}

	// 1. Unsigned manifest must fail verification
	res := manifest.Verify(11, now, roster)
	if res.Valid {
		t.Fatal("unsigned manifest must not verify")
	}

	// 2. Unknown key signature fails verification
	unknownPriv, _, _ := DeriveSlotKeypair(1)
	fakeManifest := &UpdateManifest{
		Schema:      ManifestSchemaVersion,
		VersionCode: 12,
		ReleasedAt:  now - 10,
		ExpiresAt:   now + 86400,
	}
	_ = fakeManifest.Sign("dev-99", unknownPriv)
	resUnknown := fakeManifest.Verify(11, now, roster)
	if resUnknown.Valid {
		t.Fatal("manifest with unknown key must not verify")
	}

	// 3. Sign with key 1 only -> 1/10 (PASSES QUORUM!)
	if err := manifest.Sign("dev-1", priv1); err != nil {
		t.Fatalf("failed to sign with dev-1: %v", err)
	}
	res = manifest.Verify(11, now, roster)
	if !res.Valid || res.ValidSignerCount != 1 {
		t.Fatalf("expected 1 valid signer to pass quorum, got count=%d valid=%v (err=%s)", res.ValidSignerCount, res.Valid, res.Error)
	}

	// 4. Duplicate key attack: add same dev-1 signature twice -> must be deduplicated to 1
	manifest.Signatures = append(manifest.Signatures, manifest.Signatures[0])
	res = manifest.Verify(11, now, roster)
	if !res.Valid || res.ValidSignerCount != 1 {
		t.Fatalf("duplicate signature must be deduplicated to count=1, got %d", res.ValidSignerCount)
	}

	// 5. Sign with key 2 and key 3 as well -> count increases cleanly
	if err := manifest.Sign("dev-2", priv2); err != nil {
		t.Fatalf("failed to sign with dev-2: %v", err)
	}
	if err := manifest.Sign("dev-3", priv3); err != nil {
		t.Fatalf("failed to sign with dev-3: %v", err)
	}
	res = manifest.Verify(11, now, roster)
	if !res.Valid || res.ValidSignerCount != 3 {
		t.Fatalf("expected 3 valid signers, got count=%d valid=%v", res.ValidSignerCount, res.Valid)
	}

	// 6. Anti-downgrade test: current version is 12, manifest is 12 -> must be rejected
	resDowngrade := manifest.Verify(12, now, roster)
	if resDowngrade.Valid {
		t.Fatal("manifest with version <= currentVersionCode must be rejected")
	}

	// 7. Anti-expiration test: expired manifest -> must be rejected
	resExpired := manifest.Verify(11, manifest.ExpiresAt+10, roster)
	if resExpired.Valid {
		t.Fatal("expired manifest must be rejected")
	}

	// 8. Tamper resistance: modify release notes -> signatures must fail
	manifest.ReleaseNotes = "Tampered notes!"
	resTampered := manifest.Verify(11, now, roster)
	if resTampered.Valid {
		t.Fatal("tampered manifest must fail signature verification")
	}

	// Restore notes
	manifest.ReleaseNotes = "Test release notes with PQC"
	resRestored := manifest.Verify(11, now, roster)
	if !resRestored.Valid {
		t.Fatal("restored manifest should pass verification")
	}

	// 9. FindArtifact test
	artDarwin := manifest.FindArtifact("darwin-arm64")
	if artDarwin == nil || artDarwin.FileName != "nostr_golded_darwin_arm64" {
		t.Fatalf("failed to find darwin artifact: %v", artDarwin)
	}
	artAndroid := manifest.FindArtifact("android")
	if artAndroid == nil || artAndroid.FileName != "nostr_golded.apk" {
		t.Fatalf("failed to find android artifact: %v", artAndroid)
	}
}

func TestManifestUntrustedAlienKeyRejected(t *testing.T) {
	roster := GetTrustedMaintainers()

	// 1. Generate an alien / foreign hybrid keypair completely outside the trusted roster
	alienSeed := make([]byte, 32)
	for i := range alienSeed {
		alienSeed[i] = 0xAA
	}
	alienPriv, _, err := crypto.DeriveHybridKeyPairFromMasterKey(alienSeed, "alien-test-manifest")
	if err != nil {
		t.Fatalf("failed to derive alien key: %v", err)
	}

	now := time.Now().Unix()
	manifest := &UpdateManifest{
		Schema:       ManifestSchemaVersion,
		VersionCode:  20,
		VersionName:  "1.0.20",
		ReleasedAt:   now,
		ExpiresAt:    now + 86400*30,
		ReleaseNotes: "Malicious / untrusted release",
		Artifacts: map[string]*ArtifactDescriptor{
			"darwin-arm64": {
				Platform: "darwin-arm64",
				FileName: "nostr_golded_darwin_arm64",
				Size:     1000,
				SHA256:   "0000000000000000000000000000000000000000000000000000000000000000",
			},
		},
	}

	// 2. Sign with foreign key ID
	if err := manifest.Sign("alien_attacker_key", alienPriv); err != nil {
		t.Fatalf("failed to sign with alien key: %v", err)
	}

	res := manifest.Verify(11, now, roster)
	if res.Valid {
		t.Fatal("manifest signed by foreign untrusted key MUST NOT be valid")
	}
	if res.ValidSignerCount != 0 {
		t.Fatalf("expected 0 valid signers, got %d", res.ValidSignerCount)
	}
	if !strings.Contains(res.Error, "untrusted signature(s) detected") {
		t.Fatalf("expected error mentioning untrusted signatures, got: %s", res.Error)
	}

	// 3. Sign claiming a valid keyID ("key_01") but using an alien private key
	manifest.Signatures = nil
	if err := manifest.Sign("key_01", alienPriv); err != nil {
		t.Fatalf("failed to sign: %v", err)
	}

	resForged := manifest.Verify(11, now, roster)
	if resForged.Valid {
		t.Fatal("manifest with forged signature for key_01 MUST NOT be valid")
	}
	if resForged.ValidSignerCount != 0 {
		t.Fatalf("expected 0 valid signers for forged key_01 signature, got %d", resForged.ValidSignerCount)
	}
}

func TestIsManifestAllowedForBuildChannel(t *testing.T) {
	if !IsManifestAllowedForBuildChannel("prod", "") {
		t.Fatal("prod build should accept legacy manifest without explicit channel")
	}
	if !IsManifestAllowedForBuildChannel("prod", "prod") {
		t.Fatal("prod build should accept prod manifest")
	}
	if IsManifestAllowedForBuildChannel("prod", "test") {
		t.Fatal("prod build MUST reject test manifest")
	}
	if IsManifestAllowedForBuildChannel("test", "") {
		t.Fatal("test build MUST skip prod/empty-channel manifest")
	}
	if IsManifestAllowedForBuildChannel("test", "prod") {
		t.Fatal("test build MUST skip prod manifest")
	}
	if !IsManifestAllowedForBuildChannel("test", "test") {
		t.Fatal("test build should allow explicit test manifest")
	}
}
