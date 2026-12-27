package client

import (
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"sync"
	"testing"
	"time"

	"nostr_bbs/pkg/clock"
	"nostr_bbs/pkg/crypto"
	"nostr_bbs/pkg/models"
	"nostr_bbs/pkg/storage"
	"nostr_bbs/pkg/voice"
)

func TestLiveVoiceSignalingBetweenClients(t *testing.T) {
	aliceProf := "test_alice_live"
	bobProf := "test_bob_live"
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
		t.Fatalf("Failed to create Alice client: %v", err)
	}
	cBob, err := NewNostrClient(bobProf, "EN.NOSTR.BBS", false)
	if err != nil {
		t.Fatalf("Failed to create Bob client: %v", err)
	}

	cAlice.DisableHardwareAudio = true
	cBob.DisableHardwareAudio = true
	cBob.Storage.AddContact("alice", cAlice.Storage.Config.Npub, "test")
	cAlice.Storage.AddContact("bob", cBob.Storage.Config.Npub, "test")

	// 1. Bob calls Alice
	ok := cBob.StartCall("alice", "direct")
	if !ok {
		t.Fatalf("Bob failed to StartCall to alice")
	}

	// 2. Simulate the call offer event arriving at Alice
	bobPKHex := hex.EncodeToString(cBob.PubKeyBytes)
	alicePKHex := hex.EncodeToString(cAlice.PubKeyBytes)

	callPayload, _ := json.Marshal(map[string]interface{}{
		"action":      "VOICE_CALL_OFFER",
		"mode":        "direct",
		"ip":          "127.0.0.1",
		"port":        25000,
		"caller_nick": "bob",
		"ts":          time.Now().Unix(),
	})
	encBody, err := crypto.AEADEncrypt(cBob.PrivKeyBytes, cAlice.PubKeyBytes, string(callPayload), crypto.DefaultAEADDomain)
	if err != nil {
		t.Fatalf("Encryption failed: %v", err)
	}

	offerEv := &models.Event{
		ID:        "test_offer_eid_12345",
		PubKey:    bobPKHex,
		CreatedAt: time.Now().Unix(),
		Kind:      4,
		Tags: [][]string{
			{"p", alicePKHex},
			{"nick", "bob"},
			{"call_signal", "offer"},
		},
		Content: encBody,
		Sig:     "test_sig",
	}

	cAlice.HandleIncomingEvent(offerEv)

	inc := cAlice.GetIncomingCall()
	if inc == nil {
		t.Fatalf("Alice must have incoming call set!")
	}
	if inc["caller_nick"] != "bob" {
		t.Fatalf("Expected caller 'bob', got '%v'", inc["caller_nick"])
	}
	fmt.Printf("Alice successfully received call offer: %+v\n", inc)

	// 3. Alice accepts call
	cAlice.AcceptIncomingCall()
	if cAlice.ActiveCall == nil || cAlice.ActiveCallPeer == nil {
		t.Fatalf("Alice active call session must be started!")
	}

	// 4. Bob receives ANSWER event from Alice
	answerPayload, _ := json.Marshal(map[string]interface{}{
		"action":      "VOICE_CALL_ANSWER",
		"mode":        "direct",
		"ip":          "127.0.0.1",
		"port":        26000,
		"caller_nick": "alice",
		"ts":          time.Now().Unix(),
	})
	encAns, _ := crypto.AEADEncrypt(cAlice.PrivKeyBytes, cBob.PubKeyBytes, string(answerPayload), crypto.DefaultAEADDomain)
	ansEv := &models.Event{
		ID:        "test_ans_eid_67890",
		PubKey:    alicePKHex,
		CreatedAt: time.Now().Unix(),
		Kind:      4,
		Tags: [][]string{
			{"p", bobPKHex},
			{"nick", "alice"},
			{"call_signal", "answer"},
		},
		Content: encAns,
		Sig:     "test_sig",
	}
	cBob.HandleIncomingEvent(ansEv)

	if cBob.ActiveCall.TargetIP != "127.0.0.1" || cBob.ActiveCall.TargetPort != 26000 {
		t.Fatalf("Bob must have target IP/port updated from answer! Got IP=%s Port=%d", cBob.ActiveCall.TargetIP, cBob.ActiveCall.TargetPort)
	}

	cAlice.HangupCall()
	cBob.HangupCall()
}

func TestRelayVoiceSignalingBetweenClients(t *testing.T) {
	aliceProf := "test_alice_relay"
	bobProf := "test_bob_relay"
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
		t.Fatalf("Failed to create Alice client: %v", err)
	}
	cBob, err := NewNostrClient(bobProf, "EN.NOSTR.BBS", false)
	if err != nil {
		t.Fatalf("Failed to create Bob client: %v", err)
	}

	cAlice.DisableHardwareAudio = true
	cBob.DisableHardwareAudio = true
	cBob.Storage.AddContact("alice", cAlice.Storage.Config.Npub, "test")
	cAlice.Storage.AddContact("bob", cBob.Storage.Config.Npub, "test")

	// 1. Bob calls Alice in RELAY mode
	var capturedOfferEv *models.Event
	// Intercept Bob's broadcast
	cBob.mu.Lock()
	// Mock relay connection to capture event
	cBob.mu.Unlock()

	ok := cBob.StartCall("alice", "relay")
	if !ok {
		t.Fatalf("Bob failed to StartCall in relay mode")
	}

	// 2. Build the offer event as Bob would send it
	bobPKHex := hex.EncodeToString(cBob.PubKeyBytes)
	alicePKHex := hex.EncodeToString(cAlice.PubKeyBytes)

	callPayload, _ := json.Marshal(map[string]interface{}{
		"action":      "VOICE_CALL_OFFER",
		"mode":        "relay",
		"caller_nick": "bob",
		"ts":          time.Now().Unix(),
	})
	encBody, err := crypto.AEADEncrypt(cBob.PrivKeyBytes, cAlice.PubKeyBytes, string(callPayload), crypto.DefaultAEADDomain)
	if err != nil {
		t.Fatalf("Encryption failed: %v", err)
	}

	capturedOfferEv = &models.Event{
		ID:        "test_relay_offer_eid",
		PubKey:    bobPKHex,
		CreatedAt: time.Now().Unix(),
		Kind:      4,
		Tags: [][]string{
			{"p", alicePKHex},
			{"nick", "bob"},
			{"call_signal", "offer"},
		},
		Content: encBody,
		Sig:     "test_sig",
	}

	cAlice.HandleIncomingEvent(capturedOfferEv)

	inc := cAlice.GetIncomingCall()
	if inc == nil {
		t.Fatalf("Alice must have incoming call set in relay mode!")
	}
	if inc["mode"] != "relay" {
		t.Fatalf("Expected mode 'relay', got '%v'", inc["mode"])
	}
	t.Logf("Alice successfully received relay mode incoming call: %+v", inc)

	// Simulate an old hangup from prior call arriving from Nostr relay
	oldHPayload, _ := json.Marshal(map[string]interface{}{
		"action": "VOICE_CALL_HANGUP",
		"ts":     time.Now().Unix() - 15,
	})
	encOldHangup, _ := crypto.AEADEncrypt(cBob.PrivKeyBytes, cAlice.PubKeyBytes, string(oldHPayload), crypto.DefaultAEADDomain)
	oldHangupEv := &models.Event{
		ID:        "test_old_hangup_id",
		PubKey:    bobPKHex,
		CreatedAt: time.Now().Unix() - 15,
		Kind:      4,
		Tags: [][]string{
			{"p", alicePKHex},
			{"nick", "bob"},
			{"call_signal", "hangup"},
		},
		Content: encOldHangup,
		Sig:     "test_sig_h",
	}
	cAlice.HandleIncomingEvent(oldHangupEv)

	// Incoming call MUST NOT be wiped by obsolete hangup!
	if cAlice.GetIncomingCall() == nil {
		t.Fatalf("IncomingCall was incorrectly wiped by an obsolete hangup from a prior session!")
	}

	// 3. Alice accepts call
	cAlice.AcceptIncomingCall()
	if cAlice.ActiveCall == nil || cAlice.ActiveCall.Mode != "relay" {
		t.Fatalf("Alice active call session must be started in relay mode!")
	}

	cAlice.HangupCall()
	cBob.HangupCall()
}

func TestVoiceCallRecommendedModeResolution(t *testing.T) {
	aliceProf := "test_alice_rec_mode"
	storage.DeleteLocalProfile(aliceProf)
	defer storage.DeleteLocalProfile(aliceProf)
	defer os.Remove("nostr_" + aliceProf + ".json")
	defer os.Remove("nostr_peers_" + aliceProf + ".json")
	defer os.Remove("nostr_read_" + aliceProf + ".json")

	c, err := NewNostrClient(aliceProf, "EN.NOSTR.BBS", false)
	if err != nil {
		t.Fatalf("Failed to create client: %v", err)
	}

	// Baseline recommended mode is universally "relay"
	c.TorMgr.IsTorRunning = false
	c.TorMgr.IsEnabled = false
	if rec := c.GetRecommendedCallMode(); rec != "relay" {
		t.Fatalf("Expected recommended mode 'relay' when Tor is inactive, got '%s'", rec)
	}
	if c.IsTorActive() {
		t.Fatalf("Expected IsTorActive() == false when Tor is disabled")
	}

	c.TorMgr.IsTorRunning = true
	c.TorMgr.IsEnabled = true
	if rec := c.GetRecommendedCallMode(); rec != "relay" {
		t.Fatalf("Expected recommended baseline mode 'relay' even when Tor is active, got '%s'", rec)
	}
	if !c.IsTorActive() {
		t.Fatalf("Expected IsTorActive() == true when Tor is enabled and running")
	}
}

func TestRelayMigrationStabilityAndRouteMaster(t *testing.T) {
	// Test deterministic mutual route selection
	callerRelays := map[string]int{
		"wss://relay-slow.example.com": 200,
		"wss://relay-fast.example.com": 40,
		"wss://relay-mid.example.com":  90,
	}
	calleeRelays := map[string]int{
		"wss://relay-slow.example.com": 180,
		"wss://relay-fast.example.com": 50,
		"wss://relay-mid.example.com":  120,
	}

	primary, backup := SelectBestRelayRoute(callerRelays, calleeRelays)
	if primary != "wss://relay-fast.example.com" {
		t.Fatalf("Expected fast relay as primary (total RTT 90), got %s", primary)
	}
	if backup != "wss://relay-mid.example.com" {
		t.Fatalf("Expected mid relay as backup (total RTT 210), got %s", backup)
	}

	// Test Route Master migration state
	prof := "test_route_master"
	storage.DeleteLocalProfile(prof)
	defer storage.DeleteLocalProfile(prof)
	defer os.Remove("nostr_" + prof + ".json")
	defer os.Remove("nostr_peers_" + prof + ".json")
	defer os.Remove("nostr_read_" + prof + ".json")

	c, err := NewNostrClient(prof, "EN.NOSTR.BBS", false)
	if err != nil {
		t.Fatalf("Failed to create client: %v", err)
	}

	secret := []byte("01234567890123456789012345678901")
	callerSession, _ := voice.NewVoiceStreamSession(true, "", 0, 0, secret, "relay")
	callerSession.PrimaryRelay = "wss://relay-mid.example.com"
	callerSession.BackupRelay = "wss://relay-slow.example.com"

	c.triggerRelayMigration(callerSession, "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef", "peer", "call_123", "wss://relay-fast.example.com", "wss://relay-mid.example.com")

	callerSession.RLock()
	newPri := callerSession.PrimaryRelay
	oldPri := callerSession.OldPrimaryRelay
	dualUntil := callerSession.MigrationDualStreamUntil
	callerSession.RUnlock()

	if newPri != "wss://relay-fast.example.com" {
		t.Fatalf("Expected new primary wss://relay-fast.example.com, got %s", newPri)
	}
	if oldPri != "wss://relay-mid.example.com" {
		t.Fatalf("Expected old primary wss://relay-mid.example.com, got %s", oldPri)
	}
	if time.Until(dualUntil) < 3*time.Second {
		t.Fatalf("Dual streaming window should be active for ~5 seconds, got remaining %v", time.Until(dualUntil))
	}
}

func TestVoiceCallAsymmetricTorFallback(t *testing.T) {
	aliceProf := "test_alice_asym"
	bobProf := "test_bob_asym"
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

	cBob.Storage.AddContact("alice", cAlice.Storage.Config.Npub, "test")
	cAlice.Storage.AddContact("bob", cBob.Storage.Config.Npub, "test")

	// Bob has Tor enabled and has an active Tor call session
	cBob.TorMgr.IsTorRunning = true
	// Alice does NOT have Tor enabled
	cAlice.TorMgr.IsTorRunning = false

	bobPKHex := hex.EncodeToString(cBob.PubKeyBytes)
	alicePKHex := hex.EncodeToString(cAlice.PubKeyBytes)

	callID := "call_asym_123"
	sharedSecret, _ := crypto.GetSharedSecret(cBob.PrivKeyBytes, cAlice.PubKeyBytes)
	bobTorSession, _ := voice.NewVoiceStreamSession(true, "", 0, 26001, sharedSecret, "tor")
	bobTorSession.DisableHardwareAudio = true
	_ = bobTorSession.Start()
	cBob.ActiveCall = bobTorSession
	cBob.currentCallID = callID
	cBob.ActiveCallPeer = map[string]string{
		"nick":      "alice",
		"pk":        alicePKHex,
		"mode":      "tor",
		"is_caller": "true",
		"call_id":   callID,
	}
	defer cBob.HangupCall()

	if cBob.ActiveCall == nil || cBob.ActiveCall.Mode != "tor" {
		t.Fatalf("Expected Bob active call mode 'tor', got %v", cBob.ActiveCall)
	}

	// Deliver offer to Alice
	offerPayload, _ := json.Marshal(map[string]interface{}{
		"action":      "VOICE_CALL_OFFER",
		"mode":        "tor",
		"onion":       "testtoraddress33.onion",
		"port":        26000,
		"caller_nick": "bob",
		"call_id":     callID,
		"ts":          time.Now().Unix(),
		"relays": map[string]int{
			"wss://relay1.example.com": 60,
			"wss://relay2.example.com": 120,
		},
	})
	encOffer, _ := crypto.AEADEncrypt(cBob.PrivKeyBytes, cAlice.PubKeyBytes, string(offerPayload), crypto.DefaultAEADDomain)
	evOffer := &models.Event{
		ID:        "ev_offer_asym",
		PubKey:    bobPKHex,
		CreatedAt: time.Now().Unix(),
		Kind:      20004,
		Tags:      [][]string{{"p", alicePKHex}},
		Content:   encOffer,
	}
	cAlice.HandleIncomingEvent(evOffer)

	if cAlice.IncomingCall == nil {
		t.Fatalf("Alice should have an incoming call")
	}

	// Alice accepts the call. Because Alice has no Tor, she should fall back to "relay"
	cAlice.AcceptIncomingCall()
	defer cAlice.HangupCall()

	if cAlice.ActiveCall == nil {
		t.Fatalf("Alice ActiveCall should not be nil after accept")
	}
	if cAlice.ActiveCall.Mode != "relay" {
		t.Fatalf("Expected Alice to fall back to 'relay' mode due to lack of Tor, got '%s'", cAlice.ActiveCall.Mode)
	}

	// Deliver Alice's answer back to Bob with mode "relay"
	ansPayload, _ := json.Marshal(map[string]interface{}{
		"action":        "VOICE_CALL_ANSWER",
		"mode":          "relay",
		"call_id":       callID,
		"ts":            time.Now().Unix(),
		"primary_relay": "wss://relay1.example.com",
		"backup_relay":  "wss://relay2.example.com",
	})
	encAns, _ := crypto.AEADEncrypt(cAlice.PrivKeyBytes, cBob.PubKeyBytes, string(ansPayload), crypto.DefaultAEADDomain)
	evAns := &models.Event{
		ID:        "ev_ans_asym",
		PubKey:    alicePKHex,
		CreatedAt: time.Now().Unix(),
		Kind:      20004,
		Tags:      [][]string{{"p", bobPKHex}},
		Content:   encAns,
	}
	cBob.HandleIncomingEvent(evAns)

	// Bob should have adapted his session to "relay"
	if cBob.ActiveCall == nil {
		t.Fatalf("Bob ActiveCall should not be nil after answer")
	}
	if cBob.ActiveCall.Mode != "relay" {
		t.Fatalf("Expected Bob to switch active session to 'relay' mode following Callee answer, got '%s'", cBob.ActiveCall.Mode)
	}
	if !cBob.ActiveCall.IsAnswered {
		t.Fatalf("Bob ActiveCall should be marked as answered")
	}
	if cAlice.ActiveCall.DynamicCodec != "opus" {
		t.Fatalf("Expected Alice (Clearnet receiving Tor call) to use 'opus', got '%s'", cAlice.ActiveCall.DynamicCodec)
	}
	if cBob.ActiveCall.DynamicCodec != "opus" {
		t.Fatalf("Expected Bob (Tor calling Clearnet) to use 'opus', got '%s'", cBob.ActiveCall.DynamicCodec)
	}
	if !cAlice.ActiveCall.IsTor || !cBob.ActiveCall.IsTor {
		t.Fatalf("Expected IsTor=true on sessions for Tor jitter buffer cushion")
	}
}

func TestVoiceCallBothInTorEngagesCodec2(t *testing.T) {
	aliceProf := "test_alice_tor_e2e"
	bobProf := "test_bob_tor_e2e"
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

	cBob.Storage.AddContact("alice", cAlice.Storage.Config.Npub, "test")
	cAlice.Storage.AddContact("bob", cBob.Storage.Config.Npub, "test")

	// BOTH participants have Tor active
	cBob.TorMgr.IsEnabled = true
	cBob.TorMgr.IsTorRunning = true
	cAlice.TorMgr.IsEnabled = true
	cAlice.TorMgr.IsTorRunning = true

	bobPKHex := hex.EncodeToString(cBob.PubKeyBytes)
	alicePKHex := hex.EncodeToString(cAlice.PubKeyBytes)

	// Bob starts call to Alice
	ok := cBob.StartCall("alice", "relay")
	if !ok || cBob.ActiveCall == nil {
		t.Fatalf("Bob failed to start call to Alice")
	}
	defer cBob.HangupCall()

	// Since peerIsTor is not known yet at offer creation time (unless contact marked as onion),
	// but when Alice receives offer with caller_is_tor=true:
	offerEv := &models.Event{
		ID:        "ev_offer_both_tor",
		PubKey:    bobPKHex,
		CreatedAt: time.Now().Unix(),
		Kind:      20004,
		Tags:      [][]string{{"p", alicePKHex}},
	}
	offerPayload, _ := json.Marshal(map[string]interface{}{
		"action":        "VOICE_CALL_OFFER",
		"mode":          "relay",
		"caller_nick":   "bob",
		"caller_pk":     bobPKHex,
		"caller_is_tor": true,
		"call_id":       cBob.currentCallID,
		"primary_relay": "wss://relay1.example.com",
		"backup_relay":  "wss://relay2.example.com",
	})
	encOffer, _ := crypto.AEADEncrypt(cBob.PrivKeyBytes, cAlice.PubKeyBytes, string(offerPayload), crypto.DefaultAEADDomain)
	offerEv.Content = encOffer
	cAlice.HandleIncomingEvent(offerEv)

	if cAlice.IncomingCall == nil {
		t.Fatalf("Alice should have incoming call")
	}

	// Alice accepts: both are on Tor -> must engage Codec2
	cAlice.AcceptIncomingCall()
	defer cAlice.HangupCall()

	if cAlice.ActiveCall == nil {
		t.Fatalf("Alice ActiveCall should not be nil")
	}
	if cAlice.ActiveCall.DynamicCodec != "codec2" {
		t.Fatalf("Expected Alice (Both on Tor) to engage Codec2 1200 bps, got '%s'", cAlice.ActiveCall.DynamicCodec)
	}

	// Deliver answer to Bob with callee_is_tor=true
	ansEv := &models.Event{
		ID:        "ev_ans_both_tor",
		PubKey:    alicePKHex,
		CreatedAt: time.Now().Unix(),
		Kind:      20004,
		Tags:      [][]string{{"p", bobPKHex}},
	}
	ansPayload, _ := json.Marshal(map[string]interface{}{
		"action":        "VOICE_CALL_ANSWER",
		"mode":          "relay",
		"callee_nick":   "alice",
		"callee_pk":     alicePKHex,
		"callee_is_tor": true,
		"call_id":       cBob.currentCallID,
		"primary_relay": "wss://relay1.example.com",
		"backup_relay":  "wss://relay2.example.com",
	})
	encAns, _ := crypto.AEADEncrypt(cAlice.PrivKeyBytes, cBob.PubKeyBytes, string(ansPayload), crypto.DefaultAEADDomain)
	ansEv.Content = encAns
	cBob.HandleIncomingEvent(ansEv)

	if cBob.ActiveCall.DynamicCodec != "codec2" {
		t.Fatalf("Expected Bob (Both on Tor) to switch to Codec2 1200 bps, got '%s'", cBob.ActiveCall.DynamicCodec)
	}
}

func TestDoubleCallAcceptanceLifecycle(t *testing.T) {
	aliceProf := "test_alice_double"
	bobProf := "test_bob_double"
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

	cBob.Storage.AddContact("alice", cAlice.Storage.Config.Npub, "test")
	cAlice.Storage.AddContact("bob", cBob.Storage.Config.Npub, "test")

	bobPKHex := hex.EncodeToString(cBob.PubKeyBytes)
	alicePKHex := hex.EncodeToString(cAlice.PubKeyBytes)

	// === CALL 1 ===
	cBob.StartCall("alice", "relay")
	callID1 := cBob.currentCallID

	callPayload1, _ := json.Marshal(map[string]interface{}{
		"action":      "VOICE_CALL_OFFER",
		"mode":        "relay",
		"caller_nick": "bob",
		"call_id":     callID1,
		"ts":          time.Now().Unix(),
	})
	encOffer1, _ := crypto.AEADEncrypt(cBob.PrivKeyBytes, cAlice.PubKeyBytes, string(callPayload1), crypto.DefaultAEADDomain)
	cAlice.HandleIncomingEvent(&models.Event{
		ID:        "ev_offer_1",
		PubKey:    bobPKHex,
		CreatedAt: time.Now().Unix(),
		Kind:      20004,
		Tags:      [][]string{{"p", alicePKHex}},
		Content:   encOffer1,
	})
	cAlice.AcceptIncomingCall()

	if cAlice.ActiveCall == nil || !cAlice.ActiveCall.IsAnswered {
		t.Fatalf("Call 1: Alice should have answered active call")
	}

	// Hangup Call 1
	cBob.HangupCall()
	cAlice.HangupCall()

	if cAlice.ActiveCall != nil || cBob.ActiveCall != nil {
		t.Fatalf("Call 1: Both sessions should be cleared after hangup")
	}

	// === CALL 2 ===
	cBob.StartCall("alice", "relay")
	callID2 := cBob.currentCallID

	callPayload2, _ := json.Marshal(map[string]interface{}{
		"action":      "VOICE_CALL_OFFER",
		"mode":        "relay",
		"caller_nick": "bob",
		"call_id":     callID2,
		"ts":          time.Now().Unix(),
	})
	encOffer2, _ := crypto.AEADEncrypt(cBob.PrivKeyBytes, cAlice.PubKeyBytes, string(callPayload2), crypto.DefaultAEADDomain)
	cAlice.HandleIncomingEvent(&models.Event{
		ID:        "ev_offer_2",
		PubKey:    bobPKHex,
		CreatedAt: time.Now().Unix(),
		Kind:      20004,
		Tags:      [][]string{{"p", alicePKHex}},
		Content:   encOffer2,
	})
	cAlice.AcceptIncomingCall()

	if cAlice.ActiveCall == nil || !cAlice.ActiveCall.IsAnswered {
		t.Fatalf("Call 2: Alice should successfully answer second call without error or crash")
	}

	cBob.HangupCall()
	cAlice.HangupCall()
}

func TestStaleCallOfferSuppressionAndCancellation(t *testing.T) {
	aliceProf := "test_alice_stale"
	bobProf := "test_bob_stale"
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

	cBob.Storage.AddContact("alice", cAlice.Storage.Config.Npub, "test")
	cAlice.Storage.AddContact("bob", cBob.Storage.Config.Npub, "test")

	bobPKHex := hex.EncodeToString(cBob.PubKeyBytes)
	alicePKHex := hex.EncodeToString(cAlice.PubKeyBytes)

	hangupNotified := false
	cAlice.OnCallHangup = func() {
		hangupNotified = true
	}

	// 1. Stale offer test: Kind 4 event created 30 seconds ago
	callIDStale := "call_stale_123"
	stalePayload, _ := json.Marshal(map[string]interface{}{
		"action":      "VOICE_CALL_OFFER",
		"mode":        "relay",
		"caller_nick": "bob",
		"call_id":     callIDStale,
		"ts":          time.Now().Unix() - 30,
	})
	encStale, _ := crypto.AEADEncrypt(cBob.PrivKeyBytes, cAlice.PubKeyBytes, string(stalePayload), crypto.DefaultAEADDomain)
	evStale := &models.Event{
		ID:        "ev_offer_stale",
		PubKey:    bobPKHex,
		CreatedAt: time.Now().Unix() - 30,
		Kind:      4,
		Tags:      [][]string{{"p", alicePKHex}},
		Content:   encStale,
	}
	cAlice.HandleIncomingEvent(evStale)

	if cAlice.GetIncomingCall() != nil {
		t.Fatalf("Stale call offer (30s old) should NOT trigger incoming call ringing modal!")
	}

	// 2. Fresh offer arrives: Kind 4 event created now
	callIDFresh := "call_fresh_456"
	freshPayload, _ := json.Marshal(map[string]interface{}{
		"action":      "VOICE_CALL_OFFER",
		"mode":        "relay",
		"caller_nick": "bob",
		"call_id":     callIDFresh,
		"ts":          time.Now().Unix(),
	})
	encFresh, _ := crypto.AEADEncrypt(cBob.PrivKeyBytes, cAlice.PubKeyBytes, string(freshPayload), crypto.DefaultAEADDomain)
	evFresh := &models.Event{
		ID:        "ev_offer_fresh",
		PubKey:    bobPKHex,
		CreatedAt: time.Now().Unix(),
		Kind:      4,
		Tags:      [][]string{{"p", alicePKHex}},
		Content:   encFresh,
	}
	cAlice.HandleIncomingEvent(evFresh)

	if cAlice.GetIncomingCall() == nil {
		t.Fatalf("Fresh call offer should trigger incoming call ringing modal!")
	}

	// 3. Caller cancels call before answer -> Bob sends VOICE_CALL_HANGUP
	hangupPayload, _ := json.Marshal(map[string]interface{}{
		"action":  "VOICE_CALL_HANGUP",
		"call_id": callIDFresh,
		"ts":      time.Now().Unix(),
	})
	encHangup, _ := crypto.AEADEncrypt(cBob.PrivKeyBytes, cAlice.PubKeyBytes, string(hangupPayload), crypto.DefaultAEADDomain)
	evHangup := &models.Event{
		ID:        "ev_hangup_fresh",
		PubKey:    bobPKHex,
		CreatedAt: time.Now().Unix(),
		Kind:      4,
		Tags:      [][]string{{"p", alicePKHex}},
		Content:   encHangup,
	}
	cAlice.HandleIncomingEvent(evHangup)

	if cAlice.GetIncomingCall() != nil {
		t.Fatalf("Incoming call modal should be dismissed immediately upon caller hangup/cancel!")
	}
	if !hangupNotified {
		t.Fatalf("OnCallHangup callback should be triggered to dismiss UI ringtone and modal!")
	}

	// 4. Delayed duplicate offer for the cancelled call arrives from another slow relay
	cAlice.HandleIncomingEvent(evFresh)
	if cAlice.GetIncomingCall() != nil {
		t.Fatalf("Delayed duplicate offer for cancelled call must be suppressed by recentHangups cache!")
	}

	cAlice.HangupCall()
	cBob.HangupCall()
}

func TestStartCallTimeoutSendsHangupAndOfferTTL(t *testing.T) {
	aliceProf := "test_alice_timeout_hangup_" + time.Now().Format("150405.000000")
	bobProf := "test_bob_timeout_hangup_" + time.Now().Format("150405.000000")
	storage.DeleteLocalProfile(aliceProf)
	storage.DeleteLocalProfile(bobProf)
	defer storage.DeleteLocalProfile(aliceProf)
	defer storage.DeleteLocalProfile(bobProf)
	defer os.Remove("nostr_" + aliceProf + ".json")
	defer os.Remove("nostr_peers_" + aliceProf + ".json")
	defer os.Remove("nostr_" + bobProf + ".json")
	defer os.Remove("nostr_peers_" + bobProf + ".json")

	cAlice, err := NewNostrClient(aliceProf, "", false)
	if err != nil {
		t.Fatalf("NewNostrClient Alice failed: %v", err)
	}
	defer cAlice.Close()
	cAlice.DisableHardwareAudio = true
	cAlice.OutgoingCallTimeout = 150 * time.Millisecond

	cBob, err := NewNostrClient(bobProf, "", false)
	if err != nil {
		t.Fatalf("NewNostrClient Bob failed: %v", err)
	}
	defer cBob.Close()
	cBob.DisableHardwareAudio = true

	cAlice.Storage.AddContact("bob", cBob.Storage.Config.Npub, "test")

	var mu sync.Mutex
	var broadcasted []*models.Event
	cAlice.OnBroadcastEvent = func(ev *models.Event) {
		mu.Lock()
		broadcasted = append(broadcasted, ev)
		mu.Unlock()
	}

	if !cAlice.StartCall("bob", "relay") {
		t.Fatalf("StartCall failed")
	}

	// Wait past OutgoingCallTimeout (150ms)
	time.Sleep(350 * time.Millisecond)

	mu.Lock()
	evs := append([]*models.Event{}, broadcasted...)
	mu.Unlock()

	var sawOfferTTL bool
	var offerCallID string
	var sawTimeoutHangup bool

	for _, ev := range evs {
		if ev == nil || (ev.Kind != models.KIND_EPHEMERAL_DM && ev.Kind != models.KIND_GIFT_WRAP) {
			continue
		}
		_, rumor, _, err := crypto.UnwrapGiftPQ2(cBob.PrivKeyBytes, cBob.PQDecapKey, cBob.PQ2DecapKey, ev)
		if err != nil || rumor == nil {
			continue
		}
		var sig map[string]interface{}
		if json.Unmarshal([]byte(rumor.Content), &sig) != nil {
			continue
		}
		switch sig["action"] {
		case "VOICE_CALL_OFFER":
			if ttl, ok := sig["offer_ttl"].(float64); ok && ttl >= 15 {
				sawOfferTTL = true
			}
			if cid, ok := sig["call_id"].(string); ok {
				offerCallID = cid
			}
		case "VOICE_CALL_HANGUP":
			if cid, ok := sig["call_id"].(string); ok && offerCallID != "" && cid == offerCallID {
				sawTimeoutHangup = true
			}
		}
	}

	if !sawOfferTTL {
		t.Fatalf("expected VOICE_CALL_OFFER to include offer_ttl >= 15")
	}
	if !sawTimeoutHangup {
		t.Fatalf("expected StartCall timeout to publish VOICE_CALL_HANGUP for call_id=%s", offerCallID)
	}
}

func TestResendPendingCallOfferToRelay(t *testing.T) {
	aliceProf := "test_alice_resend_relay_" + time.Now().Format("150405.000000")
	bobProf := "test_bob_resend_relay_" + time.Now().Format("150405.000000")
	storage.DeleteLocalProfile(aliceProf)
	storage.DeleteLocalProfile(bobProf)
	defer storage.DeleteLocalProfile(aliceProf)
	defer storage.DeleteLocalProfile(bobProf)
	defer os.Remove("nostr_" + aliceProf + ".json")
	defer os.Remove("nostr_peers_" + aliceProf + ".json")
	defer os.Remove("nostr_" + bobProf + ".json")
	defer os.Remove("nostr_peers_" + bobProf + ".json")

	cAlice, err := NewNostrClient(aliceProf, "", false)
	if err != nil {
		t.Fatalf("NewNostrClient Alice failed: %v", err)
	}
	defer cAlice.Close()
	cAlice.DisableHardwareAudio = true
	cAlice.OutgoingCallTimeout = 3 * time.Second

	cBob, err := NewNostrClient(bobProf, "", false)
	if err != nil {
		t.Fatalf("NewNostrClient Bob failed: %v", err)
	}
	defer cBob.Close()
	cBob.DisableHardwareAudio = true

	cAlice.Storage.AddContact("bob", cBob.Storage.Config.Npub, "test")

	if !cAlice.StartCall("bob", "relay") {
		t.Fatalf("StartCall failed")
	}
	defer cAlice.HangupCall()

	rc := NewRelayConnection("wss://late-tor-relay.invalid", cAlice, nil)
	rc.Running = true

	var mu sync.Mutex
	var sentEvents int
	rc.sendRawFunc = func(msg interface{}) error {
		if arr, ok := msg.([]interface{}); ok && len(arr) >= 2 && arr[0] == "EVENT" {
			mu.Lock()
			sentEvents++
			mu.Unlock()
		}
		return nil
	}

	cAlice.ResendPendingCallOfferToRelay(rc)

	mu.Lock()
	got := sentEvents
	mu.Unlock()
	if got != 1 {
		t.Fatalf("expected ResendPendingCallOfferToRelay to send 1 EVENT, got %d", got)
	}
}

func TestLateOfferRespectsOfferTTLAndLegacyKind1059Window(t *testing.T) {
	aliceProf := "test_alice_ttl_" + time.Now().Format("150405.000000")
	bobProf := "test_bob_ttl_" + time.Now().Format("150405.000000")
	storage.DeleteLocalProfile(aliceProf)
	storage.DeleteLocalProfile(bobProf)
	defer storage.DeleteLocalProfile(aliceProf)
	defer storage.DeleteLocalProfile(bobProf)
	defer os.Remove("nostr_" + aliceProf + ".json")
	defer os.Remove("nostr_peers_" + aliceProf + ".json")
	defer os.Remove("nostr_" + bobProf + ".json")
	defer os.Remove("nostr_peers_" + bobProf + ".json")

	cAlice, _ := NewNostrClient(aliceProf, "", false)
	defer cAlice.Close()
	cAlice.DisableHardwareAudio = true

	cBob, _ := NewNostrClient(bobProf, "", false)
	defer cBob.Close()
	cBob.DisableHardwareAudio = true

	alicePKHex := hex.EncodeToString(cAlice.PubKeyBytes)
	bobPKHex := hex.EncodeToString(cBob.PubKeyBytes)
	cBob.Storage.AddContact("alice", cAlice.Storage.Config.Npub, "test")

	now := time.Now().Unix()
	defer clock.ResetForTest()

	wrapAtAge := func(ageSec int64, payload map[string]interface{}) *models.Event {
		pBytes, _ := json.Marshal(payload)
		clock.ResetForTest()
		clock.RestoreCached(-ageSec, now-ageSec)
		ev, wrapErr := crypto.WrapGiftWithOuterTags(cAlice.PrivKeyBytes, cBob.PubKeyBytes, models.KIND_RUMOR, models.KIND_GIFT_WRAP, string(pBytes), [][]string{{"p", bobPKHex}}, [][]string{{"p", bobPKHex}})
		clock.ResetForTest()
		if wrapErr != nil || ev == nil {
			t.Fatalf("WrapGiftWithOuterTags failed: %v", wrapErr)
		}
		return ev
	}

	// 1. Gift Wrap offer with offer_ttl=20 that is 25s old -> MUST be rejected as missed
	evExpiredTTL := wrapAtAge(25, map[string]interface{}{
		"action":      "VOICE_CALL_OFFER",
		"mode":        "relay",
		"caller_nick": "alice",
		"caller_pk":   alicePKHex,
		"callee_pk":   bobPKHex,
		"call_id":     "call_expired_ttl",
		"offer_ttl":   20,
		"ts":          now - 25,
	})
	cBob.HandleIncomingEvent(evExpiredTTL)
	if cBob.GetIncomingCall() != nil {
		t.Fatalf("expected offer exceeding offer_ttl (25s > 20s) not to trigger IncomingCall")
	}

	// 2. Legacy Kind 1059 offer without offer_ttl that is 55s old -> MUST be rejected (> 50s legacy window)
	evLegacyStale := wrapAtAge(55, map[string]interface{}{
		"action":      "VOICE_CALL_OFFER",
		"mode":        "relay",
		"caller_nick": "alice",
		"caller_pk":   alicePKHex,
		"callee_pk":   bobPKHex,
		"call_id":     "call_legacy_stale",
		"ts":          now - 55,
	})
	cBob.HandleIncomingEvent(evLegacyStale)
	if cBob.GetIncomingCall() != nil {
		t.Fatalf("expected legacy Kind 1059 offer (55s > 50s) not to trigger IncomingCall")
	}

	// 3. Tor offer with offer_ttl=60 that is 40s old -> MUST be accepted
	evValidTor := wrapAtAge(40, map[string]interface{}{
		"action":      "VOICE_CALL_OFFER",
		"mode":        "relay",
		"caller_nick": "alice",
		"caller_pk":   alicePKHex,
		"callee_pk":   bobPKHex,
		"call_id":     "call_valid_tor_ttl",
		"offer_ttl":   60,
		"ts":          now - 40,
	})
	cBob.HandleIncomingEvent(evValidTor)
	inc := cBob.GetIncomingCall()
	if inc == nil || inc["call_id"] != "call_valid_tor_ttl" {
		t.Fatalf("expected Tor offer within offer_ttl (40s <= 60s) to trigger IncomingCall, got %v", inc)
	}
	cBob.HangupCall()
}

func TestFresherOfferPreemptsStaleIncomingCall(t *testing.T) {
	aliceProf := "test_alice_preempt_" + time.Now().Format("150405.000000")
	bobProf := "test_bob_preempt_" + time.Now().Format("150405.000000")
	storage.DeleteLocalProfile(aliceProf)
	storage.DeleteLocalProfile(bobProf)
	defer storage.DeleteLocalProfile(aliceProf)
	defer storage.DeleteLocalProfile(bobProf)
	defer os.Remove("nostr_" + aliceProf + ".json")
	defer os.Remove("nostr_peers_" + aliceProf + ".json")
	defer os.Remove("nostr_" + bobProf + ".json")
	defer os.Remove("nostr_peers_" + bobProf + ".json")

	cAlice, _ := NewNostrClient(aliceProf, "", false)
	defer cAlice.Close()
	cAlice.DisableHardwareAudio = true

	cBob, _ := NewNostrClient(bobProf, "", false)
	defer cBob.Close()
	cBob.DisableHardwareAudio = true

	alicePKHex := hex.EncodeToString(cAlice.PubKeyBytes)
	bobPKHex := hex.EncodeToString(cBob.PubKeyBytes)
	cAlice.Storage.AddContact("bob", cBob.Storage.Config.Npub, "test")

	now := time.Now().Unix()

	p1, _ := json.Marshal(map[string]interface{}{
		"action":      "VOICE_CALL_OFFER",
		"mode":        "relay",
		"caller_nick": "bob",
		"caller_pk":   bobPKHex,
		"callee_pk":   alicePKHex,
		"call_id":     "call_old_1",
		"ts":          now - 10,
	})
	enc1, _ := crypto.AEADEncrypt(cBob.PrivKeyBytes, cAlice.PubKeyBytes, string(p1), crypto.DefaultAEADDomain)
	cAlice.HandleIncomingEvent(&models.Event{
		ID:        "ev_preempt_1",
		PubKey:    bobPKHex,
		CreatedAt: now - 10,
		Kind:      20004,
		Tags:      [][]string{{"p", alicePKHex}},
		Content:   enc1,
	})

	p2, _ := json.Marshal(map[string]interface{}{
		"action":      "VOICE_CALL_OFFER",
		"mode":        "relay",
		"caller_nick": "bob",
		"caller_pk":   bobPKHex,
		"callee_pk":   alicePKHex,
		"call_id":     "call_new_2",
		"ts":          now,
	})
	enc2, _ := crypto.AEADEncrypt(cBob.PrivKeyBytes, cAlice.PubKeyBytes, string(p2), crypto.DefaultAEADDomain)
	cAlice.HandleIncomingEvent(&models.Event{
		ID:        "ev_preempt_2",
		PubKey:    bobPKHex,
		CreatedAt: now,
		Kind:      20004,
		Tags:      [][]string{{"p", alicePKHex}},
		Content:   enc2,
	})

	inc := cAlice.GetIncomingCall()
	if inc == nil || inc["call_id"] != "call_new_2" {
		t.Fatalf("expected fresher offer call_new_2 to preempt call_old_1, got %v", inc)
	}
	cAlice.HangupCall()
}

func TestStaleAnswerTriggersAutoHangup(t *testing.T) {
	aliceProf := "test_alice_stale_ans_" + time.Now().Format("150405.000000")
	bobProf := "test_bob_stale_ans_" + time.Now().Format("150405.000000")
	storage.DeleteLocalProfile(aliceProf)
	storage.DeleteLocalProfile(bobProf)
	defer storage.DeleteLocalProfile(aliceProf)
	defer storage.DeleteLocalProfile(bobProf)
	defer os.Remove("nostr_" + aliceProf + ".json")
	defer os.Remove("nostr_peers_" + aliceProf + ".json")
	defer os.Remove("nostr_" + bobProf + ".json")
	defer os.Remove("nostr_peers_" + bobProf + ".json")

	cAlice, _ := NewNostrClient(aliceProf, "", false)
	defer cAlice.Close()
	cAlice.DisableHardwareAudio = true

	cBob, _ := NewNostrClient(bobProf, "", false)
	defer cBob.Close()
	cBob.DisableHardwareAudio = true

	alicePKHex := hex.EncodeToString(cAlice.PubKeyBytes)
	bobPKHex := hex.EncodeToString(cBob.PubKeyBytes)
	cAlice.Storage.AddContact("bob", cBob.Storage.Config.Npub, "test")

	var mu sync.Mutex
	var hangupCount int
	var lastHangupCallID string
	cAlice.OnBroadcastEvent = func(ev *models.Event) {
		if ev == nil || ev.Kind != models.KIND_EPHEMERAL_DM {
			return
		}
		_, rumor, _, err := crypto.UnwrapGiftPQ2(cBob.PrivKeyBytes, cBob.PQDecapKey, cBob.PQ2DecapKey, ev)
		if err != nil || rumor == nil {
			return
		}
		var sig map[string]interface{}
		if json.Unmarshal([]byte(rumor.Content), &sig) == nil && sig["action"] == "VOICE_CALL_HANGUP" {
			mu.Lock()
			hangupCount++
			lastHangupCallID, _ = sig["call_id"].(string)
			mu.Unlock()
		}
	}

	now := time.Now().Unix()
	ansPayload, _ := json.Marshal(map[string]interface{}{
		"action":    "VOICE_CALL_ANSWER",
		"call_id":   "call_orphan_1",
		"caller_pk": alicePKHex,
		"callee_pk": bobPKHex,
		"ts":        now,
	})
	encAns, _ := crypto.AEADEncrypt(cBob.PrivKeyBytes, cAlice.PubKeyBytes, string(ansPayload), crypto.DefaultAEADDomain)
	cAlice.HandleIncomingEvent(&models.Event{
		ID:        "ev_stale_ans_1",
		PubKey:    bobPKHex,
		CreatedAt: now,
		Kind:      20004,
		Tags:      [][]string{{"p", alicePKHex}},
		Content:   encAns,
	})
	// Duplicate stale answer with different event ID must not loop auto-hangups
	cAlice.HandleIncomingEvent(&models.Event{
		ID:        "ev_stale_ans_2",
		PubKey:    bobPKHex,
		CreatedAt: now,
		Kind:      20004,
		Tags:      [][]string{{"p", alicePKHex}},
		Content:   encAns,
	})

	time.Sleep(150 * time.Millisecond)

	mu.Lock()
	gotCount := hangupCount
	gotID := lastHangupCallID
	mu.Unlock()
	if gotCount != 1 || gotID != "call_orphan_1" {
		t.Fatalf("expected exactly 1 auto-hangup for call_orphan_1, got count=%d id=%s", gotCount, gotID)
	}
}


