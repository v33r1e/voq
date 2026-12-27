package models

import (
	"strings"
	"testing"
)

func TestBuildAndParseSecretNetworkInviteURI(t *testing.T) {
	secretKey := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	uri, err := BuildSecretNetworkInviteURI("Shadow Ops", secretKey)
	if err != nil {
		t.Fatalf("BuildSecretNetworkInviteURI failed: %v", err)
	}
	if !strings.HasPrefix(uri, "voq://secret-net?") {
		t.Fatalf("expected voq://secret-net URI, got %s", uri)
	}
	parsed, err := ParseSecretNetworkInviteURI(uri)
	if err != nil {
		t.Fatalf("ParseSecretNetworkInviteURI failed: %v", err)
	}
	if parsed.Name != "Shadow Ops" || parsed.Key != secretKey {
		t.Fatalf("unexpected parsed invite: %+v", parsed)
	}

	// Legacy ngold://secret-net links must remain parseable and detectable
	legacyURI := "ngold://secret-net?name=Shadow+Ops&key=" + secretKey
	if !ContainsSecretNetworkInvite(legacyURI) {
		t.Fatalf("expected ContainsSecretNetworkInvite to detect legacy ngold:// link")
	}
	parsedLegacy, err := ParseSecretNetworkInviteURI(legacyURI)
	if err != nil {
		t.Fatalf("expected legacy ngold:// link to parse, got: %v", err)
	}
	if parsedLegacy.Key != secretKey || !strings.HasPrefix(parsedLegacy.URI, "voq://secret-net?") {
		t.Fatalf("unexpected legacy parsed invite: %+v", parsedLegacy)
	}

	// Default public networks must be rejected
	if _, err := BuildSecretNetworkInviteURI("NOSTR.BBS", BBS_NETWORK_TAG); err == nil {
		t.Fatalf("expected BBS_NETWORK_TAG to be rejected")
	}
	if _, err := BuildSecretNetworkInviteURI("VOQ.BBS", VOQNetworkKey); err == nil {
		t.Fatalf("expected VOQNetworkKey to be rejected")
	}
	if _, err := ParseSecretNetworkInviteURI("voq://secret-net?name=Test&key=" + VOQNetworkKey); err == nil {
		t.Fatalf("expected parsing VOQNetworkKey in voq://secret-net to fail")
	}
	if _, err := ParseSecretNetworkInviteURI("ngold://secret-net?name=Test&key=" + VOQNetworkKey); err == nil {
		t.Fatalf("expected parsing VOQNetworkKey in ngold://secret-net to fail")
	}
}

func TestValidateSecretNetworkInviteMembership(t *testing.T) {
	memberKey := "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	otherKey := "cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc"

	if err := ValidateSecretNetworkInvite([]string{BBS_NETWORK_TAG, memberKey}, memberKey); err != nil {
		t.Fatalf("expected member to pass validation, got: %v", err)
	}
	if err := ValidateSecretNetworkInvite([]string{BBS_NETWORK_TAG, memberKey}, otherKey); err == nil {
		t.Fatalf("expected non-member to be rejected")
	}
	if err := ValidateSecretNetworkInvite([]string{VOQNetworkKey}, VOQNetworkKey); err == nil {
		t.Fatalf("expected default VOQ network to be rejected even if in savedKeys")
	}
}
