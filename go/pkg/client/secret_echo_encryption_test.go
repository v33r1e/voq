package client

import (
	"encoding/json"
	"strings"
	"testing"

	"nostr_bbs/pkg/crypto"
	"nostr_bbs/pkg/models"
)

func newTestClientForNetwork(t *testing.T, profileName, netKey string) *NostrClient {
	t.Helper()
	t.Setenv("NOSTR_BBS_HOME", t.TempDir())
	c, err := NewNostrClient(profileName, "NETMAIL", false)
	if err != nil {
		t.Fatalf("NewNostrClient(%s): %v", profileName, err)
	}
	t.Cleanup(func() {
		if c.Storage != nil {
			c.Storage.Close()
		}
	})
	c.Running = true
	c.NetworkKey = netKey
	c.Nickname = profileName
	c.InitDefaultAreas()
	return c
}

func TestSecretNetworkEchoEncryptionAndAccessControl(t *testing.T) {
	secretKeyA := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	secretKeyB := "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"

	sender := newTestClientForNetwork(t, "alice", secretKeyA)
	member := newTestClientForNetwork(t, "bob", secretKeyA)
	outsider := newTestClientForNetwork(t, "mallory", secretKeyB)
	publicClient := newTestClientForNetwork(t, "pubuser", models.DefaultNetworkKey())

	// Create encrypted echo area in secretKeyA (broadcasts encrypted Kind 40 + Kind 30005)
	ea, err := sender.CreateEchoArea("OPS-ALPHA", "Secret ops")
	if err != nil {
		t.Fatalf("CreateEchoArea: %v", err)
	}
	var sentKind40 *models.Event
	for _, ev := range sender.GetUnackedRecentOutboundEvents("wss://test.relay") {
		if ev != nil && ev.Kind == 40 {
			sentKind40 = ev
		}
	}
	if sentKind40 == nil || !crypto.IsSecretNetworkEncryptedPayload(sentKind40.Content) {
		t.Fatalf("expected encrypted Kind 40 event, got: %+v", sentKind40)
	}
	// Deliver encrypted Kind 40 to member (must decrypt & discover area) and to outsider (must ignore)
	member.HandleIncomingEvent(sentKind40)
	outsider.HandleIncomingEvent(sentKind40)
	sender.SwitchArea(ea.Name)

	ok, msg := sender.PostMessage("All", "Launch Plan", "Top secret coordinates 42.123", false, "", "")
	if !ok {
		t.Fatalf("PostMessage failed: %s", msg)
	}

	var sentEv *models.Event
	for _, ev := range sender.GetUnackedRecentOutboundEvents("wss://test.relay") {
		if ev != nil && ev.Kind == 42 {
			sentEv = ev
		}
	}
	if sentEv == nil {
		t.Fatalf("expected outbound Kind 42 event to be recorded")
	}

	// 1. Wire payload MUST be encrypted and leak ZERO plaintext metadata or secret key
	if !crypto.IsSecretNetworkEncryptedPayload(sentEv.Content) {
		t.Fatalf("expected voq-secnet-v1 encrypted content, got: %s", sentEv.Content)
	}
	rawWire, _ := json.Marshal(sentEv)
	wireStr := string(rawWire)
	for _, forbidden := range []string{"Launch Plan", "Top secret coordinates", "OPS-ALPHA", "alice", secretKeyA} {
		if strings.Contains(wireStr, forbidden) {
			t.Fatalf("wire Kind 42 event leaked %q: %s", forbidden, wireStr)
		}
	}
	expectedRoutingTag := crypto.SecretNetworkRoutingTag(secretKeyA)
	if !strings.Contains(wireStr, expectedRoutingTag) {
		t.Fatalf("wire Kind 42 event missing non-reversible routing tag %s", expectedRoutingTag)
	}

	// 2. Member holding secretKeyA MUST decrypt and see the message
	member.HandleIncomingEvent(sentEv)
	member.mu.RLock()
	memberMsgs := member.AreaRawMessages[ea.Name]
	member.mu.RUnlock()
	if len(memberMsgs) != 1 {
		t.Fatalf("expected member to receive 1 decrypted message, got %d", len(memberMsgs))
	}
	if memberMsgs[0].Subj != "Launch Plan" || !strings.Contains(memberMsgs[0].Body, "Top secret coordinates 42.123") || memberMsgs[0].From != "alice" {
		t.Fatalf("decrypted message mismatch: subj=%q body=%q from=%q", memberMsgs[0].Subj, memberMsgs[0].Body, memberMsgs[0].From)
	}

	// 3. Outsider holding secretKeyB MUST NOT decrypt or ingest the message
	outsider.HandleIncomingEvent(sentEv)
	outsider.mu.RLock()
	for a, list := range outsider.AreaRawMessages {
		if len(list) > 0 {
			outsider.mu.RUnlock()
			t.Fatalf("outsider with wrong key ingested %d message(s) in area %s", len(list), a)
		}
	}
	outsider.mu.RUnlock()

	// 4. Public network client MUST NOT ingest the encrypted message
	publicClient.HandleIncomingEvent(sentEv)
	publicClient.mu.RLock()
	for a, list := range publicClient.AreaRawMessages {
		if len(list) > 0 {
			publicClient.mu.RUnlock()
			t.Fatalf("public client ingested %d encrypted secret message(s) in area %s", len(list), a)
		}
	}
	publicClient.mu.RUnlock()
}

func TestSecretNetworkDeepLinkRestrictionsAndSnippet(t *testing.T) {
	secretKey := "cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc"

	// 1. Web-bridge MUST refuse wrapping secret network echo/post links
	postURI, err := models.BuildPostDeepLink("0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef", "OPS-GENERAL", secretKey)
	if err != nil {
		t.Fatalf("BuildPostDeepLink: %v", err)
	}
	if _, err := models.BuildDeepLinkWebURL(postURI, models.DefaultDeepLinkWebBaseURL); err == nil {
		t.Fatalf("expected BuildDeepLinkWebURL to reject secret network post link")
	}

	// 2. BuildSecretShareText returns excerpt + plain download URL (no #fragment, no voq://)
	snippet := models.BuildSecretShareText("Secret Subj", "Hello team!\n--- GhostED\n * Origin: OPS", models.DefaultDeepLinkWebBaseURL)
	if !strings.Contains(snippet, "Secret Subj") || !strings.Contains(snippet, "Hello team!") {
		t.Fatalf("snippet missing expected excerpt: %q", snippet)
	}
	if strings.Contains(snippet, "GhostED") || strings.Contains(snippet, "#") || strings.Contains(snippet, "voq://") {
		t.Fatalf("snippet leaked tearline or redirect: %q", snippet)
	}
	if !strings.HasSuffix(snippet, models.DefaultDeepLinkWebBaseURL) {
		t.Fatalf("snippet should end with plain download URL, got: %q", snippet)
	}

	// 3. Public echo posting rejects voq://post/...?net=...
	pubClient := newTestClientForNetwork(t, "pub2", models.DefaultNetworkKey())
	if err := pubClient.validateOutgoingSecretNetworkLinks("Subj", "Check "+postURI, false); err == nil {
		t.Fatalf("expected validateOutgoingSecretNetworkLinks to reject secret post deep link in public echo")
	}
}
