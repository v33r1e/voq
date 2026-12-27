package client

import (
	"encoding/hex"
	"encoding/json"
	"os"
	"testing"
	"time"

	"nostr_bbs/pkg/crypto"
	"nostr_bbs/pkg/models"
	"nostr_bbs/pkg/storage"
)

func TestPeerCapabilitiesAndCompatibilityMatrix(t *testing.T) {
	aliceProf := "test_caps_alice"
	bobProf := "test_caps_bob"
	storage.DeleteLocalProfile(aliceProf)
	storage.DeleteLocalProfile(bobProf)
	defer storage.DeleteLocalProfile(aliceProf)
	defer storage.DeleteLocalProfile(bobProf)
	defer os.Remove("nostr_" + aliceProf + ".json")
	defer os.Remove("nostr_peers_" + aliceProf + ".json")
	defer os.Remove("nostr_read_" + aliceProf + ".json")
	defer os.Remove("nostr_" + bobProf + ".json")
	defer os.Remove("nostr_peers_" + bobProf + ".json")
	defer os.Remove("nostr_read_" + bobProf + ".json")

	cAlice, err := NewNostrClient(aliceProf, "EN.NOSTR.BBS", false)
	if err != nil {
		t.Fatalf("Failed to create Alice: %v", err)
	}
	cBob, err := NewNostrClient(bobProf, "EN.NOSTR.BBS", false)
	if err != nil {
		t.Fatalf("Failed to create Bob: %v", err)
	}

	bobPKHex := hex.EncodeToString(cBob.PubKeyBytes)
	alicePKHex := hex.EncodeToString(cAlice.PubKeyBytes)

	cAlice.Storage.AddContact("bob", cBob.Storage.Config.Npub, "test")
	cBob.Storage.AddContact("alice", cAlice.Storage.Config.Npub, "test")

	// SCENARIO 1: User A (Alice) is Clearnet (Tor OFF). User B (Bob) is in Tor (Tor ON, TorIsolated ON).
	cAlice.TorMgr.IsTorRunning = false
	cAlice.TorMgr.IsEnabled = false
	cBob.TorMgr.IsTorRunning = true
	cBob.TorMgr.IsEnabled = true

	// Record Bob's presence capabilities on Alice's client
	cAlice.RecordPeerCapabilities(bobPKHex, "bob", true, true, false)

	matrix := cAlice.GetCallCompatibilityMatrix("bob")
	if matrix.Modes["relay"].Available != true {
		t.Fatalf("Relay mode MUST be available for Clearnet -> Tor call")
	}
	if matrix.Modes["relay"].Recommended != true {
		t.Fatalf("Relay mode MUST be recommended when peer is in isolated Tor")
	}
	if tm, ok := matrix.Modes["tor"]; ok && tm.Available {
		t.Fatalf("Tor mode MUST NOT be available")
	}
	if matrix.Modes["direct"].Available != false {
		t.Fatalf("Direct UDP MUST NOT be available when callee is isolated in Tor")
	}
	t.Logf("Scenario 1 (Clearnet -> Tor) matrix validated: %+v", matrix.Modes)

	// SCENARIO 2: Both Alice and Bob have Tor ON (all calls route via Nostr relays)
	cAlice.TorMgr.IsTorRunning = true
	cAlice.TorMgr.IsEnabled = true
	matrix2 := cAlice.GetCallCompatibilityMatrix("bob")
	if matrix2.Modes["relay"].Available != true || matrix2.Modes["relay"].Recommended != true {
		t.Fatalf("Relay mode MUST be available and recommended when nodes are in Tor")
	}
	if matrix2.Modes["direct"].Available != false {
		t.Fatalf("Direct UDP MUST be disabled when local node is in Tor")
	}
	t.Logf("Scenario 2 (Tor -> Tor) matrix validated: %+v", matrix2.Modes)

	// SCENARIO 3: Active Pre-flight Probe via Kind 20004
	// Reset Alice back to Clearnet
	cAlice.TorMgr.IsTorRunning = false
	cAlice.TorMgr.IsEnabled = false

	// Bob receives VOICE_CAPS_PROBE from Alice
	probeMap := map[string]interface{}{
		"action":       "VOICE_CAPS_PROBE",
		"caller_nick":  "alice",
		"is_tor":       false,
		"tor_isolated": false,
		"direct_udp":   true,
		"ts":           time.Now().Unix(),
	}
	probeBody, _ := json.Marshal(probeMap)
	encProbe, _ := crypto.AEADEncrypt(cAlice.PrivKeyBytes, cBob.PubKeyBytes, string(probeBody), crypto.DefaultAEADDomain)
	probeEv := &models.Event{
		ID:        "test_probe_eid",
		PubKey:    alicePKHex,
		CreatedAt: time.Now().Unix(),
		Kind:      20004,
		Tags:      [][]string{{"p", bobPKHex}, {"call_signal", "caps_probe"}},
		Content:   encProbe,
	}

	cBob.HandleIncomingEvent(probeEv)
	// Bob should have recorded Alice's capabilities
	capsAlice := cBob.GetPeerCapabilities("alice")
	if capsAlice == nil || capsAlice.TorActive != false || capsAlice.DirectUDP != true {
		t.Fatalf("Bob failed to record Alice caps from probe! Got: %+v", capsAlice)
	}

	// Alice receives VOICE_CAPS_REPLY from Bob
	replyMap := map[string]interface{}{
		"action":       "VOICE_CAPS_REPLY",
		"peer_nick":    "bob",
		"is_tor":       true,
		"tor_isolated": true,
		"direct_udp":   false,
		"relay_stream": true,
		"ts":           time.Now().Unix(),
	}
	replyBody, _ := json.Marshal(replyMap)
	encReply, _ := crypto.AEADEncrypt(cBob.PrivKeyBytes, cAlice.PubKeyBytes, string(replyBody), crypto.DefaultAEADDomain)
	replyEv := &models.Event{
		ID:        "test_reply_eid",
		PubKey:    bobPKHex,
		CreatedAt: time.Now().Unix(),
		Kind:      20004,
		Tags:      [][]string{{"p", alicePKHex}, {"call_signal", "caps_reply"}},
		Content:   encReply,
	}
	cAlice.HandleIncomingEvent(replyEv)

	capsBob := cAlice.GetPeerCapabilities("bob")
	if capsBob == nil || capsBob.TorActive != true || capsBob.DirectUDP != false {
		t.Fatalf("Alice failed to record Bob caps from reply! Got: %+v", capsBob)
	}
	t.Logf("Active pre-flight probe and reply cycle verified successfully!")
}
