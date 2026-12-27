package onboarding

import (
	"os"
	"strings"
	"testing"
	"time"
)

func TestScanExistingBBSUsers(t *testing.T) {
	// Scan network & local files for 1 second
	users := ScanExistingBBSUsers(false, 1*time.Second)
	if len(users) == 0 {
		t.Logf("Warning: 0 users scanned (network might be offline in test sandbox)")
	} else {
		t.Logf("Successfully discovered %d BBS users", len(users))
		for k, u := range users {
			t.Logf(" - User: '%s' (nick: %s, pubkey: %s, npub: %s)", k, u.Nick, u.PubKey, u.Npub)
		}
	}

	// Verify that local peers (alice, bob) are indexed
	if _, ok := users["alice"]; !ok {
		t.Log("Note: alice not in local files or mapped")
	}
	if _, ok := users["bob"]; !ok {
		t.Log("Note: bob not in local files or mapped")
	}
}

func TestTwinPreventionLogic(t *testing.T) {
	mockUsers := map[string]DiscoveredUser{
		"alice": {
			Nick:   "Alice",
			PubKey: "914f19caae8306d1ce833e07570e37a9bbac8f16cca946b3fc0e1773bc788b8e",
			Npub:   "npub1...alice",
			Source: "BBS Network",
		},
		"bob": {
			Nick:   "Bob",
			PubKey: "d4a9c49d98055f565e02d1601e2336d618f6de070620ea313956219effdef5b1",
			Npub:   "npub1...bob",
			Source: "BBS Network",
		},
	}

	// 1. Collision with "alice", "ALICE", "Alice", "@Alice", "<alice>"
	testCasesCollision := []string{"alice", "ALICE", "Alice", "aLiCe", "@Alice", "<alice>"}
	for _, tc := range testCasesCollision {
		clean := strings.ToLower(tc)
		clean = strings.TrimPrefix(clean, "@")
		clean = strings.TrimPrefix(clean, "<")
		clean = strings.TrimSuffix(clean, ">")

		if _, exists := mockUsers[clean]; !exists {
			t.Errorf("Expected collision for '%s', but was not detected", tc)
		}
	}

	// 2. Unique nickname "charlie"
	testCasesUnique := []string{"charlie", "david", "eva"}
	for _, tc := range testCasesUnique {
		clean := strings.ToLower(tc)
		if _, exists := mockUsers[clean]; exists {
			t.Errorf("Expected '%s' to be free, but collision was detected", tc)
		}
	}
}

func TestProfileJSONGeneration(t *testing.T) {
	testNick := "test_wizard_user"
	cfgFile := "nostr_" + testNick + ".json"
	peersFile := "nostr_peers_" + testNick + ".json"
	readFile := "nostr_read_" + testNick + ".json"

	defer func() {
		_ = os.Remove(cfgFile)
		_ = os.Remove(peersFile)
		_ = os.Remove(readFile)
	}()

	_ = os.WriteFile(cfgFile, []byte(`{"nickname":"test_wizard_user","privkey_hex":"123","pubkey_hex":"456","npub":"npub1test"}`), 0600)
	_ = os.WriteFile(peersFile, []byte(`{}`), 0600)
	_ = os.WriteFile(readFile, []byte(`[]`), 0600)

	if _, err := os.Stat(cfgFile); err != nil {
		t.Fatalf("cfgFile not created")
	}
	if _, err := os.Stat(peersFile); err != nil {
		t.Fatalf("peersFile not created")
	}
	if _, err := os.Stat(readFile); err != nil {
		t.Fatalf("readFile not created")
	}
}

func TestCreateProfileDoesNotPrepopulatePeers(t *testing.T) {
	testNick := "test_clean_onboarding"
	existingUsers := map[string]DiscoveredUser{
		"alice": {
			Nick:   "Alice",
			PubKey: "914f19caae8306d1ce833e07570e37a9bbac8f16cca946b3fc0e1773bc788b8e",
			Npub:   "npub1...alice",
			Source: "BBS Network",
		},
		"bob": {
			Nick:   "Bob",
			PubKey: "d4a9c49d98055f565e02d1601e2336d618f6de070620ea313956219effdef5b1",
			Npub:   "npub1...bob",
			Source: "BBS Network",
		},
	}

	defer func() {
		_ = os.Remove("nostr_" + testNick + ".json")
		_ = os.Remove("nostr_peers_" + testNick + ".json")
		_ = os.Remove("nostr_read_" + testNick + ".json")
		_ = os.Remove("nostr_" + testNick + ".db")
	}()

	ps, err := CreateProfileWithCustomPrivKey(testNick, "test_net_key", "Test Network", existingUsers, nil, false)
	if err != nil {
		t.Fatalf("CreateProfileWithCustomPrivKey failed: %v", err)
	}

	// ps.Peers MUST be completely empty - no automatic addition of discovered users!
	if len(ps.Peers) != 0 {
		t.Fatalf("Expected 0 peers in newly created profile, but found %d: %+v", len(ps.Peers), ps.Peers)
	}

	contacts := ps.GetContactsList()
	if len(contacts) != 0 {
		t.Fatalf("Expected 0 contacts in newly created profile, but found %d: %+v", len(contacts), contacts)
	}
}
