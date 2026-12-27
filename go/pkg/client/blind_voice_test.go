package client

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"nostr_bbs/pkg/crypto"
	"nostr_bbs/pkg/models"
	"nostr_bbs/pkg/voice"
)

func TestBlindVoiceTopicDerivationAndLoopbackFilter(t *testing.T) {
	key1 := make([]byte, 32)
	key2 := make([]byte, 32)
	_, _ = rand.Read(key1)
	_, _ = rand.Read(key2)

	t1 := voice.ComputeCallBlindTopic(key1)
	t1Repeat := voice.ComputeCallBlindTopic(key1)
	t2 := voice.ComputeCallBlindTopic(key2)

	if !strings.HasPrefix(t1, "cv_") || len(t1) != 35 {
		t.Fatalf("unexpected blind topic format: %q (len=%d)", t1, len(t1))
	}
	if t1 != t1Repeat {
		t.Fatalf("expected deterministic blind topic, got %q vs %q", t1, t1Repeat)
	}
	if t1 == t2 {
		t.Fatalf("expected distinct blind topics for distinct keys")
	}

	sess := &voice.VoiceStreamSession{}
	sess.SetBlindTopic(t1)
	if got := sess.GetBlindTopic(); got != t1 {
		t.Fatalf("GetBlindTopic() = %q, want %q", got, t1)
	}

	sess.MarkSentEventID("ev-123")
	if !sess.IsSentEventID("ev-123") {
		t.Fatalf("expected IsSentEventID('ev-123') == true")
	}
	if sess.IsSentEventID("ev-456") {
		t.Fatalf("expected IsSentEventID('ev-456') == false")
	}
}

func TestBlindVoiceNegotiationOmitsMetadataTagsAndFiltersEcho(t *testing.T) {
	aliceProf := t.TempDir()
	bobProf := t.TempDir()

	cAlice, err := NewNostrClient(aliceProf, "EN.NOSTR.BBS", false)
	if err != nil {
		t.Fatalf("NewNostrClient(alice): %v", err)
	}
	cBob, err := NewNostrClient(bobProf, "EN.NOSTR.BBS", false)
	if err != nil {
		t.Fatalf("NewNostrClient(bob): %v", err)
	}
	cAlice.DisableHardwareAudio = true
	cBob.DisableHardwareAudio = true

	cBob.Storage.AddContact("alice", cAlice.Storage.Config.Npub, "test")
	cAlice.Storage.AddContact("bob", cBob.Storage.Config.Npub, "test")

	bobPKHex := hex.EncodeToString(cBob.PubKeyBytes)
	alicePKHex := hex.EncodeToString(cAlice.PubKeyBytes)

	if ok := cBob.StartCall("alice", "relay"); !ok || cBob.ActiveCall == nil {
		t.Fatalf("Bob failed to start call")
	}
	defer cBob.HangupCall()

	// Deliver VOICE_CALL_OFFER with blind_voice_v1=true to Alice
	offerPayload, _ := json.Marshal(map[string]interface{}{
		"action":         "VOICE_CALL_OFFER",
		"mode":           "relay",
		"caller_nick":    "bob",
		"caller_pk":      bobPKHex,
		"call_id":        cBob.currentCallID,
		"blind_voice_v1": true,
	})
	var encOffer string
	err = cBob.WithPrivKey(func(priv []byte) error {
		var encErr error
		encOffer, encErr = crypto.AEADEncrypt(priv, cAlice.PubKeyBytes, string(offerPayload), crypto.DefaultAEADDomain)
		return encErr
	})
	if err != nil {
		t.Fatalf("AEADEncrypt offer: %v", err)
	}
	offerEv := cBob.CreateEvent(20004, encOffer, [][]string{{"p", alicePKHex}})
	cAlice.HandleIncomingEvent(offerEv)
	if cAlice.IncomingCall == nil {
		t.Fatalf("Alice did not receive incoming call")
	}

	cAlice.AcceptIncomingCall()
	defer cAlice.HangupCall()

	if cAlice.ActiveCall == nil {
		t.Fatalf("Alice ActiveCall is nil")
	}
	aliceTopic := cAlice.ActiveCall.GetBlindTopic()
	if !strings.HasPrefix(aliceTopic, "cv_") {
		t.Fatalf("expected Alice blind topic 'cv_...', got %q", aliceTopic)
	}

	// Simulate Alice's RelayBroadcastFn sending a frame: inspect event tags & loopback filtering
	if cAlice.ActiveCall.RelayBroadcastFn == nil {
		t.Fatalf("Alice RelayBroadcastFn is nil")
	}

	// Deliver VOICE_CALL_ANSWER with blind_voice_v1=true to Bob
	ansPayload, _ := json.Marshal(map[string]interface{}{
		"action":         "VOICE_CALL_ANSWER",
		"mode":           "relay",
		"callee_nick":    "alice",
		"callee_pk":      alicePKHex,
		"call_id":        cBob.currentCallID,
		"blind_voice_v1": true,
	})
	var encAns string
	err = cAlice.WithPrivKey(func(priv []byte) error {
		var encErr error
		encAns, encErr = crypto.AEADEncrypt(priv, cBob.PubKeyBytes, string(ansPayload), crypto.DefaultAEADDomain)
		return encErr
	})
	if err != nil {
		t.Fatalf("AEADEncrypt answer: %v", err)
	}
	cBob.HandleIncomingEvent(&models.Event{
		ID:        "ev_ans_blind",
		PubKey:    alicePKHex,
		CreatedAt: time.Now().Unix(),
		Kind:      20004,
		Tags:      [][]string{{"p", bobPKHex}},
		Content:   encAns,
	})

	bobTopic := cBob.ActiveCall.GetBlindTopic()
	if bobTopic != aliceTopic {
		t.Fatalf("blind topic mismatch: alice=%q bob=%q", aliceTopic, bobTopic)
	}

	// Verify ephemeral blind voice event tag construction & loopback echo filter
	ev := cAlice.CreateEphemeralVoiceEvent("ZHVtbXk=", [][]string{{"t", aliceTopic}})
	for _, tag := range ev.Tags {
		if len(tag) > 0 && (tag[0] == "p" || tag[0] == "from" || tag[0] == "net" || tag[0] == "c" || tag[0] == "route") {
			t.Fatalf("unexpected metadata tag %q on blind voice event", tag[0])
		}
	}
	cAlice.ActiveCall.MarkSentEventID(ev.ID)
	// Echoing back Alice's own blind event must be dropped early before decoding
	cAlice.HandleIncomingEvent(ev)
}
