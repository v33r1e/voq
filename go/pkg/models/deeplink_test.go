package models

import (
	"strings"
	"testing"
)

func TestComputeNetworkFingerprint(t *testing.T) {
	if fp := ComputeNetworkFingerprint(""); fp != "" {
		t.Fatalf("expected empty fingerprint for empty key, got %q", fp)
	}
	if fp := ComputeNetworkFingerprint(VOQNetworkKey); fp != "" {
		t.Fatalf("expected empty fingerprint for default VOQ network, got %q", fp)
	}
	if fp := ComputeNetworkFingerprint(BBS_NETWORK_TAG); fp != "" {
		t.Fatalf("expected empty fingerprint for default test network, got %q", fp)
	}
	fp1 := ComputeNetworkFingerprint("my-super-secret-network-key-123")
	fp2 := ComputeNetworkFingerprint("my-super-secret-network-key-123")
	fp3 := ComputeNetworkFingerprint("other-secret-network-key-456")
	if len(fp1) != NetworkFingerprintHexLen {
		t.Fatalf("expected %d hex chars, got %d (%q)", NetworkFingerprintHexLen, len(fp1), fp1)
	}
	if fp1 != fp2 {
		t.Fatalf("fingerprint not deterministic: %q vs %q", fp1, fp2)
	}
	if fp1 == fp3 {
		t.Fatalf("distinct keys collided: %q", fp1)
	}
	if strings.Contains(fp1, "secret") {
		t.Fatalf("fingerprint leaked raw key material: %q", fp1)
	}
}

func TestBuildAndParseUserDeepLink(t *testing.T) {
	hexPK := "3bf0c63fcb93463407af97a5e5ee64fa883d107ef9e558472c4eb9aaaefa459d"
	uri, err := BuildUserDeepLink(hexPK, "Alice Ops")
	if err != nil {
		t.Fatalf("BuildUserDeepLink failed: %v", err)
	}
	if !strings.HasPrefix(uri, "voq://user/npub1") {
		t.Fatalf("expected voq://user/npub1..., got %q", uri)
	}
	dl, err := ParseDeepLink(uri)
	if err != nil {
		t.Fatalf("ParseDeepLink failed: %v", err)
	}
	if dl.Type != DeepLinkTypeUser || dl.PubKeyHex != hexPK || dl.NameHint != "Alice Ops" {
		t.Fatalf("unexpected parsed user deeplink: %+v", dl)
	}
	if !strings.HasPrefix(dl.Npub, "npub1") {
		t.Fatalf("expected npub, got %q", dl.Npub)
	}
}

func TestBuildAndParseEchoAndPostDeepLinks(t *testing.T) {
	// Public echo (no net hash)
	pubEcho, err := BuildEchoDeepLink("RU.VOQ.GENERAL", VOQNetworkKey)
	if err != nil {
		t.Fatalf("BuildEchoDeepLink public failed: %v", err)
	}
	if pubEcho != "voq://echo/RU.VOQ.GENERAL" {
		t.Fatalf("unexpected public echo URI: %q", pubEcho)
	}

	// Secret echo (has net hash, never raw key)
	secretKey := "top_secret_alpha_network_999"
	secEcho, err := BuildEchoDeepLink("ALPHA.OPS", secretKey)
	if err != nil {
		t.Fatalf("BuildEchoDeepLink secret failed: %v", err)
	}
	if strings.Contains(secEcho, secretKey) {
		t.Fatalf("secret key leaked in echo URI: %q", secEcho)
	}
	dlEcho, err := ParseDeepLink(secEcho)
	if err != nil {
		t.Fatalf("ParseDeepLink secret echo failed: %v", err)
	}
	if dlEcho.Type != DeepLinkTypeEcho || dlEcho.Area != "ALPHA.OPS" || dlEcho.NetHash != ComputeNetworkFingerprint(secretKey) {
		t.Fatalf("unexpected parsed echo: %+v", dlEcho)
	}

	// Secret post (has area + net hash, strips untrusted relay param)
	evID := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	secPost, err := BuildPostDeepLink(evID, "ALPHA.OPS", secretKey)
	if err != nil {
		t.Fatalf("BuildPostDeepLink secret failed: %v", err)
	}
	if strings.Contains(secPost, secretKey) {
		t.Fatalf("secret key leaked in post URI: %q", secPost)
	}
	dlPost, err := ParseDeepLink(secPost + "&relay=wss://evil.example.com")
	if err != nil {
		t.Fatalf("ParseDeepLink post with relay failed: %v", err)
	}
	if dlPost.Type != DeepLinkTypePost || dlPost.EventID != evID || dlPost.Area != "ALPHA.OPS" || dlPost.NetHash != ComputeNetworkFingerprint(secretKey) {
		t.Fatalf("unexpected parsed post: %+v", dlPost)
	}
	if strings.Contains(dlPost.Canonical, "evil.example.com") || strings.Contains(dlPost.Canonical, "relay=") {
		t.Fatalf("untrusted relay param was not stripped: %q", dlPost.Canonical)
	}
}

func TestWebBridgeWrappingAndSecretNetBlocking(t *testing.T) {
	hexPK := "3bf0c63fcb93463407af97a5e5ee64fa883d107ef9e558472c4eb9aaaefa459d"
	userURI, _ := BuildUserDeepLink(hexPK, "Bob")

	webURL, err := BuildDeepLinkWebURL(userURI, "https://old-gw.nsite.run/")
	if err != nil {
		t.Fatalf("BuildDeepLinkWebURL failed: %v", err)
	}
	if !strings.HasPrefix(webURL, "https://old-gw.nsite.run/#user/npub1") {
		t.Fatalf("unexpected web-bridge URL: %q", webURL)
	}

	// Unwrap directly by #fragment without needing any historical gateway list
	dl, err := ParseDeepLink("https://any-new-or-old-gateway.nsite.lol/#user/" + dlExpectedNpub(hexPK) + "?name=Bob")
	if err != nil {
		t.Fatalf("ParseDeepLink web-bridge failed: %v", err)
	}
	if !dl.SourceIsWeb || dl.Type != DeepLinkTypeUser || dl.PubKeyHex != hexPK || dl.NameHint != "Bob" {
		t.Fatalf("unexpected unwrapped web deeplink: %+v", dl)
	}

	// Non-VOQ https URL without #(user|echo|post)/... must be rejected
	if _, err := ParseDeepLink("https://example.com/#section-intro"); err == nil {
		t.Fatal("expected non-VOQ fragment to be rejected")
	}

	// Secret-net links MUST NEVER be wrapped in web-bridge URLs
	secInvite, err := BuildSecretNetworkInviteURI("Vault", "super_secret_key_xyz")
	if err != nil {
		t.Fatalf("BuildSecretNetworkInviteURI failed: %v", err)
	}
	if _, err := BuildDeepLinkWebURL(secInvite, "https://voq.nsite.lol"); err == nil {
		t.Fatal("expected BuildDeepLinkWebURL to reject voq://secret-net")
	}
	if _, err := ParseDeepLink("https://voq.nsite.lol/#secret-net?name=Vault&key=super_secret_key_xyz"); err == nil {
		t.Fatal("expected ParseDeepLink to reject secret-net inside web-bridge URL")
	}
}

func dlExpectedNpub(hexPK string) string {
	_, npub, _ := normalizeUserPubKey(hexPK)
	return npub
}
