package updater

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"nostr_bbs/pkg/crypto"
)

func TestNetworkEndpointsManifest_VerifyAndRejections(t *testing.T) {
	priv1, pub1, err := crypto.GenerateHybridKeyPair()
	if err != nil {
		t.Fatalf("GenerateHybridKeyPair: %v", err)
	}
	alienPriv, _, err := crypto.GenerateHybridKeyPair()
	if err != nil {
		t.Fatalf("GenerateHybridKeyPair(alien): %v", err)
	}
	maintainers := []*MaintainerKey{
		{ID: "dev-1", Name: "Test Dev 1", PublicKey: pub1},
	}

	now := time.Now().Unix()
	makeValid := func(rev int) *NetworkEndpointsManifest {
		ep := &NetworkEndpointsManifest{
			Schema:         EndpointsSchemaVersion,
			Channel:        "prod",
			Revision:       rev,
			PublishedAt:    now,
			ExpiresAt:      now + 3600,
			Relays:         []string{"wss://relay.notoshi.win", "wss://relay.nostr.wirednet.jp"},
			BlossomServers: []string{"https://nostr.download"},
			Notes:          "rotation test",
		}
		if err := ep.Sign("dev-1", priv1); err != nil {
			t.Fatalf("Sign failed: %v", err)
		}
		return ep
	}

	// 1. Valid 1-of-10 signed endpoints event passes and round-trips through Nostr event encoding.
	ep1 := makeValid(1)
	if res := ep1.Verify(0, now, maintainers); !res.Valid || res.ValidSignerCount != 1 {
		t.Fatalf("expected valid rev 1 endpoints, got %+v", res)
	}
	kind, content, tags, err := EndpointsToNostrEvent(ep1)
	if err != nil || kind != ManifestNostrKind {
		t.Fatalf("EndpointsToNostrEvent failed: kind=%d err=%v", kind, err)
	}
	if len(tags) == 0 || tags[0][0] != "d" || tags[0][1] != EndpointsDTag {
		t.Fatalf("expected #d=%q tag, got %v", EndpointsDTag, tags)
	}
	parsed, err := ParseEndpointsFromNostrEvent(content)
	if err != nil || parsed.Revision != 1 {
		t.Fatalf("ParseEndpointsFromNostrEvent failed: parsed=%+v err=%v", parsed, err)
	}

	// 2. Downgrade / same revision rejected.
	if res := ep1.Verify(1, now, maintainers); res.Valid {
		t.Fatal("expected revision <= stored revision to be rejected")
	}
	if res := ep1.Verify(2, now, maintainers); res.Valid {
		t.Fatal("expected downgraded revision to be rejected")
	}

	// 3. Expired endpoints rejected.
	if res := ep1.Verify(0, now+7200, maintainers); res.Valid {
		t.Fatal("expected expired endpoints manifest to be rejected")
	}

	// 4. Unsigned / alien-signed / tampered payload rejected.
	unsigned := makeValid(2)
	unsigned.Signatures = nil
	if res := unsigned.Verify(0, now, maintainers); res.Valid {
		t.Fatal("expected unsigned endpoints manifest to be rejected")
	}
	alien := &NetworkEndpointsManifest{
		Schema:         EndpointsSchemaVersion,
		Revision:       2,
		PublishedAt:    now,
		ExpiresAt:      now + 3600,
		Relays:         []string{"wss://relay.notoshi.win"},
		BlossomServers: []string{"https://nostr.download"},
	}
	_ = alien.Sign("dev-1", alienPriv)
	if res := alien.Verify(0, now, maintainers); res.Valid {
		t.Fatal("expected alien-signed endpoints manifest to be rejected")
	}
	tampered := makeValid(2)
	tampered.Relays = append(tampered.Relays, "wss://evil.example.com")
	if res := tampered.Verify(0, now, maintainers); res.Valid {
		t.Fatal("expected tampered endpoints manifest to be rejected")
	}

	// 5. Non-WSS relay or non-HTTPS / loopback Blossom URL rejected even if signed.
	badRelay := &NetworkEndpointsManifest{
		Schema:      EndpointsSchemaVersion,
		Revision:    3,
		PublishedAt: now,
		ExpiresAt:   now + 3600,
		Relays:      []string{"ws://plaintext.example.com"},
	}
	_ = badRelay.Sign("dev-1", priv1)
	if res := badRelay.Verify(0, now, maintainers); res.Valid {
		t.Fatal("expected ws:// relay URL to be rejected")
	}

	badBlossom := &NetworkEndpointsManifest{
		Schema:         EndpointsSchemaVersion,
		Revision:       4,
		PublishedAt:    now,
		ExpiresAt:      now + 3600,
		BlossomServers: []string{"http://127.0.0.1:8080"},
	}
	_ = badBlossom.Sign("dev-1", priv1)
	if res := badBlossom.Verify(0, now, maintainers); res.Valid {
		t.Fatal("expected http/loopback blossom URL to be rejected")
	}
}

func TestV1088ReleaseManifestCanonicalBytesUnchanged(t *testing.T) {
	// Ensures #d: "nostr-golded-release" canonical schema was NOT altered by adding #d: "nostr-golded-endpoints".
	m := &UpdateManifest{
		Schema:       ManifestSchemaVersion,
		VersionCode:  88,
		VersionName:  "1.0.88",
		ReleasedAt:   1700000000,
		ExpiresAt:    1731536000,
		ReleaseNotes: "VOQ v1.0.88",
		Artifacts: map[string]*ArtifactDescriptor{
			"android-universal": {
				Platform: "android-universal",
				FileName: "voq.apk",
				Size:     123456,
				SHA256:   "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
				SHA3_512: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
			},
		},
	}
	got, err := m.CanonicalBytes()
	if err != nil {
		t.Fatalf("CanonicalBytes: %v", err)
	}
	expectedJSON := `{"schema":"nostr-golded-update-v1","version_code":88,"version_name":"1.0.88","released_at":1700000000,"expires_at":1731536000,"release_notes":"VOQ v1.0.88","artifacts":{"android-universal":{"platform":"android-universal","file_name":"voq.apk","size":123456,"sha256":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","sha3_512":"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"}}}`
	var gotObj, expObj map[string]interface{}
	_ = json.Unmarshal(got, &gotObj)
	_ = json.Unmarshal([]byte(expectedJSON), &expObj)
	if !bytes.Equal(got, []byte(expectedJSON)) {
		t.Fatalf("v1.0.88 canonical manifest bytes drifted!\nwant: %s\ngot:  %s", expectedJSON, string(got))
	}
}

func TestEndpointsSSRFAndGitHubRedirectHardening_OCR(t *testing.T) {
	// M13: Trailing FQDN dots, *.localhost, IPv6 zone IDs, IPv4-mapped loopback, and RFC 6598 CGNAT MUST be rejected.
	badRelays := []string{
		"wss://localhost./",
		"wss://sub.localhost/",
		"wss://[::1%25lo0]/",
		"wss://[::ffff:127.0.0.1]/",
		"wss://100.64.0.1/",
		"wss://100.127.255.254/",
	}
	for _, r := range badRelays {
		if _, err := ValidateRelayEndpointURL(r); err == nil {
			t.Fatalf("M13: expected disallowed relay URL %q to be rejected", r)
		}
	}
	badBlossoms := []string{
		"https://localhost.",
		"https://api.localhost",
		"https://[::1%25en0]",
		"https://100.64.10.20",
	}
	for _, b := range badBlossoms {
		if _, err := ValidateBlossomEndpointURL(b); err == nil {
			t.Fatalf("M13: expected disallowed blossom URL %q to be rejected", b)
		}
	}

	// L6: GitHubReleaseArtifactFallbackURLs MUST reject path/query/fragment injection in versionName or fileName.
	if urls := GitHubReleaseArtifactFallbackURLs("prod", "1.0.90/../evil", &ArtifactDescriptor{Platform: "darwin-arm64", FileName: "voq"}); len(urls) != 0 {
		t.Fatalf("L6: expected traversal versionName to return nil, got %v", urls)
	}
	if urls := GitHubReleaseArtifactFallbackURLs("prod", "1.0.90?foo=bar", &ArtifactDescriptor{Platform: "darwin-arm64", FileName: "voq"}); len(urls) != 0 {
		t.Fatalf("L6: expected query-injected versionName to return nil, got %v", urls)
	}
	if urls := GitHubReleaseArtifactFallbackURLs("prod", "1.0.90", &ArtifactDescriptor{Platform: "darwin-arm64", FileName: "voq#frag"}); len(urls) != 0 {
		t.Fatalf("L6: expected fragment-injected fileName to return nil, got %v", urls)
	}

	// M14: FetchLatestGitHubSignedManifest MUST reject HTTP redirects off the GitHub allowlist.
	origAPI := GitHubReleasesLatestAPIURL
	defer func() { GitHubReleasesLatestAPIURL = origAPI }()

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/latest" {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"tag_name":"v1.0.90","draft":false,"assets":[{"name":"voq-manifest-v1.0.90.json","browser_download_url":"` + srv.URL + `/asset","size":256}]}`))
			return
		}
		if r.URL.Path == "/asset" {
			http.Redirect(w, r, "https://evil.example.org/manifest.json", http.StatusFound)
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	GitHubReleasesLatestAPIURL = srv.URL + "/latest"
	if _, _, err := FetchLatestGitHubSignedManifest(context.Background(), srv.Client(), "prod"); err == nil {
		t.Fatal("M14: expected HTTP redirect off GitHub allowlist to be rejected")
	}
}
