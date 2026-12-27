package client

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"testing"
	"time"

	"nostr_bbs/pkg/crypto"
	"nostr_bbs/pkg/models"
)

func TestClient_PQ2KeyDerivationAndCaching(t *testing.T) {
	nick := fmt.Sprintf("pq2_key_%d", time.Now().UnixNano()%100000)
	defer os.Remove(fmt.Sprintf("nostr_%s.json", nick))
	defer os.Remove(fmt.Sprintf("nostr_peers_%s.json", nick))
	defer os.Remove(fmt.Sprintf("nostr_%s.db", nick))

	c, err := NewNostrClient(nick, "NETMAIL", false)
	if err != nil {
		t.Fatalf("NewNostrClient failed: %v", err)
	}
	defer c.Close()

	if c.PQ2Alg != crypto.PQ2AlgHQC128V5 {
		t.Fatalf("expected PQ2Alg=%q, got %q", crypto.PQ2AlgHQC128V5, c.PQ2Alg)
	}
	if c.PQ2DecapKey == nil || len(c.PQ2EncKeyBytes) != crypto.PQ2EncapsulationKeySize128 {
		t.Fatalf("expected valid HQC-128 keypair, got len=%d", len(c.PQ2EncKeyBytes))
	}

	// Deterministic check against DerivePQ2KeyPairFromSeed
	var ek2 []byte
	err = c.WithPrivKey(func(priv []byte) error {
		dk2, derivedEK2, dErr := crypto.DerivePQ2KeyPairFromSeed(priv)
		if dErr != nil {
			return dErr
		}
		defer dk2.Destroy()
		ek2 = derivedEK2
		return nil
	})
	if err != nil {
		t.Fatalf("DerivePQ2KeyPairFromSeed failed: %v", err)
	}
	if !bytes.Equal(c.PQ2EncKeyBytes, ek2) {
		t.Fatal("client PQ2EncKeyBytes does not match deterministic derivation from nsec")
	}

	// Cache validation: reject bad alg / bad length, accept valid HQC-128
	peerPK := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	c.SetPeerPQ2Key(peerPK, "bad-alg", ek2)
	if _, _, ok := c.GetPeerPQ2Key(peerPK); ok {
		t.Fatal("should reject unsupported pq2 algorithm")
	}
	c.SetPeerPQ2Key(peerPK, crypto.PQ2AlgHQC128V5, ek2[:10])
	if _, _, ok := c.GetPeerPQ2Key(peerPK); ok {
		t.Fatal("should reject truncated HQC-128 key")
	}
	c.SetPeerPQ2Key(peerPK, crypto.PQ2AlgHQC128V5, ek2)
	gotAlg, gotKey, ok := c.GetPeerPQ2Key(peerPK)
	if !ok || gotAlg != crypto.PQ2AlgHQC128V5 || !bytes.Equal(gotKey, ek2) {
		t.Fatalf("GetPeerPQ2Key mismatch: ok=%v alg=%q len=%d", ok, gotAlg, len(gotKey))
	}
}

func TestClient_TripleHybridDMAndTrialLimiter(t *testing.T) {
	aliceNick := fmt.Sprintf("pq2_alice_%d", time.Now().UnixNano()%100000)
	bobNick := fmt.Sprintf("pq2_bob_%d", time.Now().UnixNano()%100000)
	for _, n := range []string{aliceNick, bobNick} {
		defer os.Remove(fmt.Sprintf("nostr_%s.json", n))
		defer os.Remove(fmt.Sprintf("nostr_peers_%s.json", n))
		defer os.Remove(fmt.Sprintf("nostr_%s.db", n))
	}

	cAlice, err := NewNostrClient(aliceNick, "NETMAIL", false)
	if err != nil {
		t.Fatalf("Alice init failed: %v", err)
	}
	defer cAlice.Close()

	cBob, err := NewNostrClient(bobNick, "NETMAIL", false)
	if err != nil {
		t.Fatalf("Bob init failed: %v", err)
	}
	defer cBob.Close()

	alicePK := cAlice.Storage.Config.PubHex
	bobPK := cBob.Storage.Config.PubHex
	cAlice.Storage.AddContact(bobNick, bobPK, "friend")
	cBob.Storage.AddContact(aliceNick, alicePK, "friend")
	cAlice.SetPrivacyOptions(true, false, false)
	cBob.SetPrivacyOptions(true, false, false)

	// 1. Alice sends initial DM carrying pq_ek + pq2_ek -> Bob caches both
	initTags := [][]string{
		{"p", bobPK},
		{"nick", aliceNick},
		{"pq_ek", hex.EncodeToString(cAlice.PQEncKeyBytes)},
		{"pq2_ek", cAlice.PQ2Alg, crypto.EncodePQ2Base64(cAlice.PQ2EncKeyBytes)},
	}
	var gw1 *models.Event
	err = cAlice.WithPrivKey(func(priv []byte) error {
		var wErr error
		gw1, wErr = crypto.WrapGift(priv, cBob.PubKeyBytes, models.KIND_RUMOR, "hello pq2", initTags)
		return wErr
	})
	if err != nil {
		t.Fatalf("WrapGift failed: %v", err)
	}
	cBob.HandleIncomingEvent(gw1)

	gotAlg, gotKey, ok := cBob.GetPeerPQ2Key(alicePK)
	if !ok || gotAlg != crypto.PQ2AlgHQC128V5 || !bytes.Equal(gotKey, cAlice.PQ2EncKeyBytes) {
		t.Fatalf("Bob failed to cache Alice's pq2_ek: ok=%v alg=%q", ok, gotAlg)
	}

	// 2. Bob replies with triple-hybrid WrapGiftPQ2 -> Alice unwraps via HandleIncomingEvent
	replyTags := [][]string{
		{"p", alicePK},
		{"nick", bobNick},
		{"pq_ek", hex.EncodeToString(cBob.PQEncKeyBytes)},
		{"pq2_ek", cBob.PQ2Alg, crypto.EncodePQ2Base64(cBob.PQ2EncKeyBytes)},
	}
	var gw2 *models.Event
	err = cBob.WithPrivKey(func(priv []byte) error {
		var wErr error
		gw2, wErr = crypto.WrapGiftPQ2(priv, cAlice.PubKeyBytes, cAlice.PQEncKeyBytes, cAlice.PQ2Alg, cAlice.PQ2EncKeyBytes, models.KIND_RUMOR, "triple-hybrid reply!", replyTags)
		return wErr
	})
	if err != nil {
		t.Fatalf("WrapGiftPQ2 failed: %v", err)
	}
	cAlice.HandleIncomingEvent(gw2)

	if _, _, ok := cAlice.GetPeerPQ2Key(bobPK); !ok {
		t.Fatal("Alice failed to cache Bob's pq2_ek from triple-hybrid reply")
	}

	// 3. Spam flood with signed bogus pq2_ct must be rate-limited by TrialLimiter without panic
	cBob.TrialLimiter = crypto.NewTrialDecryptionLimiter(2, 0.01, 1.0)
	for i := 0; i < 10; i++ {
		bogus := crypto.MustSignEventForTest(&models.Event{
			CreatedAt: time.Now().Unix() + int64(i),
			Kind:      models.KIND_GIFT_WRAP,
			Tags: [][]string{
				{"p", bobPK},
				{"pq_ct", hex.EncodeToString(make([]byte, crypto.PQCiphertextSize768))},
				{"pq2_ct", crypto.PQ2AlgHQC128V5, crypto.EncodePQ2Base64(make([]byte, crypto.PQ2CiphertextSize128))},
			},
			Content: "not-valid-gcm",
		}, nil)
		cBob.HandleIncomingEventFromRelay(bogus, "wss://spam.relay")
	}
	if cBob.TrialLimiter.Allow("wss://spam.relay") {
		t.Fatal("expected TrialLimiter to throttle spam relay after bogus pq2_ct flood")
	}
}

func TestClient_VoiceCallTripleHybridHandshake(t *testing.T) {
	aliceNick := fmt.Sprintf("pq2_call_a_%d", time.Now().UnixNano()%100000)
	bobNick := fmt.Sprintf("pq2_call_b_%d", time.Now().UnixNano()%100000)
	for _, n := range []string{aliceNick, bobNick} {
		defer os.Remove(fmt.Sprintf("nostr_%s.json", n))
		defer os.Remove(fmt.Sprintf("nostr_peers_%s.json", n))
		defer os.Remove(fmt.Sprintf("nostr_%s.db", n))
	}

	cAlice, err := NewNostrClient(aliceNick, "NETMAIL", false)
	if err != nil {
		t.Fatalf("Alice init failed: %v", err)
	}
	defer cAlice.Close()

	cBob, err := NewNostrClient(bobNick, "NETMAIL", false)
	if err != nil {
		t.Fatalf("Bob init failed: %v", err)
	}
	defer cBob.Close()

	cAlice.DisableHardwareAudio = true
	cBob.DisableHardwareAudio = true

	alicePK := cAlice.Storage.Config.PubHex
	bobPK := cBob.Storage.Config.PubHex
	alicePKBytes, _ := hex.DecodeString(alicePK)
	bobPKBytes, _ := hex.DecodeString(bobPK)
	cAlice.Storage.AddContact(bobNick, bobPK, "friend")
	cBob.Storage.AddContact(aliceNick, alicePK, "friend")

	// 1. Alice starts call -> generates both ML-KEM-768 and HQC-128 ephemeral keys
	if !cAlice.StartCall(bobNick, "relay") {
		t.Fatal("Alice StartCall failed")
	}
	defer cAlice.HangupCall()

	if cAlice.activeCallPQDecapKey == nil || cAlice.activeCallPQ2DecapKey == nil {
		t.Fatal("Alice must generate both ML-KEM-768 and HQC-128 ephemeral keys on StartCall")
	}

	// 2. Deliver VOICE_CALL_OFFER with pq_ek + pq2_alg + pq2_ek to Bob
	offerPayload, _ := json.Marshal(map[string]interface{}{
		"action":        "VOICE_CALL_OFFER",
		"mode":          "relay",
		"caller_nick":   aliceNick,
		"caller_pk":     alicePK,
		"callee_pk":     bobPK,
		"call_id":       cAlice.currentCallID,
		"primary_relay": "wss://relay.snort.social",
		"backup_relay":  "wss://purplerelay.com",
		"pq_ek":         hex.EncodeToString(cAlice.activeCallPQDecapKey.EncapsulationKey().Bytes()),
		"pq2_alg":       crypto.PQ2AlgHQC128V5,
		"pq2_ek":        crypto.EncodePQ2Base64(cAlice.activeCallPQ2DecapKey.EncapsulationKey().Bytes()),
		"ts":            time.Now().Unix(),
	})
	var encOffer string
	_ = cAlice.WithPrivKey(func(priv []byte) error {
		encOffer, _ = crypto.AEADEncrypt(priv, bobPKBytes, string(offerPayload), crypto.DefaultAEADDomain)
		return nil
	})
	evOffer := cAlice.CreateEvent(20004, encOffer, [][]string{
		{"p", bobPK},
		{"nick", aliceNick},
		{"call_signal", "offer"},
		{"call_id", cAlice.currentCallID},
	})
	cBob.HandleIncomingEvent(evOffer)

	if cBob.IncomingCall == nil || cBob.IncomingCall["pq2_ek"] == nil || cBob.IncomingCall["pq2_alg"] != crypto.PQ2AlgHQC128V5 {
		t.Fatal("Bob IncomingCall must carry caller's pq2_alg and pq2_ek")
	}

	// 3. Bob accepts -> encapsulates ML-KEM-768 + HQC-128
	cBob.AcceptIncomingCall()
	defer cBob.HangupCall()

	if cBob.ActiveCall == nil || !cBob.ActiveCall.IsPQC {
		t.Fatal("Bob ActiveCall must be PQC")
	}
	if cBob.ActiveCallPeer["pq2_alg"] != crypto.PQ2AlgHQC128V5 || cBob.ActiveCallPeer["pq2_ct"] == "" {
		t.Fatal("Bob ActiveCallPeer must contain pq2_alg and pq2_ct")
	}

	// 4. Deliver VOICE_CALL_ANSWER with pq_ct + pq2_alg + pq2_ct to Alice
	ansPayload, _ := json.Marshal(map[string]interface{}{
		"action":        "VOICE_CALL_ANSWER",
		"mode":          "relay",
		"caller_pk":     alicePK,
		"callee_pk":     bobPK,
		"callee_nick":   bobNick,
		"call_id":       cAlice.currentCallID,
		"primary_relay": "wss://relay.snort.social",
		"backup_relay":  "wss://purplerelay.com",
		"pq_ct":         cBob.ActiveCallPeer["pq_ct"],
		"pq2_alg":       cBob.ActiveCallPeer["pq2_alg"],
		"pq2_ct":        cBob.ActiveCallPeer["pq2_ct"],
		"ts":            time.Now().Unix(),
	})
	var encAns string
	_ = cBob.WithPrivKey(func(priv []byte) error {
		encAns, _ = crypto.AEADEncrypt(priv, alicePKBytes, string(ansPayload), crypto.DefaultAEADDomain)
		return nil
	})
	evAns := cBob.CreateEvent(20004, encAns, [][]string{
		{"p", alicePK},
		{"nick", bobNick},
		{"call_signal", "answer"},
		{"call_id", cAlice.currentCallID},
	})
	cAlice.HandleIncomingEvent(evAns)

	if !cAlice.ActiveCall.IsPQC || cAlice.ActiveCallPeer["pq2_alg"] != crypto.PQ2AlgHQC128V5 {
		t.Fatalf("Alice must upgrade call to triple-hybrid pq2_alg=%q", cAlice.ActiveCallPeer["pq2_alg"])
	}
	if cAlice.activeCallPQ2DecapKey != nil {
		t.Fatal("Alice activeCallPQ2DecapKey should be destroyed and cleared after answer decapsulation")
	}
	if !bytes.Equal(cAlice.ActiveCall.SharedKey, cBob.ActiveCall.SharedKey) {
		t.Fatalf("Triple-hybrid voice call key mismatch: Alice=%x Bob=%x", cAlice.ActiveCall.SharedKey, cBob.ActiveCall.SharedKey)
	}
}
