package client

import (
	"encoding/hex"
	"fmt"
	"testing"
	"time"

	"nostr_bbs/pkg/crypto"
	"nostr_bbs/pkg/models"
)

func TestTrialLimiter_ClientInitializationAndSpamFloodProtection(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	now := time.Unix(1700000000, 0)
	cBob, err := NewNostrClient(fmt.Sprintf("bob_trial_%d", time.Now().UnixNano()), "NETMAIL", false)
	if err != nil {
		t.Fatalf("NewNostrClient bob failed: %v", err)
	}
	defer cBob.Close()

	cAlice, err := NewNostrClient(fmt.Sprintf("alice_trial_%d", time.Now().UnixNano()), "NETMAIL", false)
	if err != nil {
		t.Fatalf("NewNostrClient alice failed: %v", err)
	}
	defer cAlice.Close()

	if cBob.TrialLimiter == nil {
		t.Fatalf("expected NostrClient.TrialLimiter to be initialized")
	}
	cBob.TrialLimiter.SetNowFunc(func() time.Time { return now })

	alicePubHex := hex.EncodeToString(cAlice.PubKeyBytes)
	cBob.Storage.AddContact("Alice", alicePubHex, "friend")

	// 1. Burst flood: 100 malformed Kind 1059 Gift Wraps at t=0 (global bucket drops >90% without decryption)
	rogueRelay := "wss://rogue.spam.relay"
	for i := 0; i < 100; i++ {
		spamEv := &models.Event{
			ID:        fmt.Sprintf("%064x", i+1),
			PubKey:    alicePubHex,
			CreatedAt: now.Unix(),
			Kind:      models.KIND_GIFT_WRAP,
			Tags:      [][]string{{"p", hex.EncodeToString(cBob.PubKeyBytes)}},
			Content:   "malformed-pqc-ciphertext-payload",
		}
		cBob.HandleIncomingEventFromRelay(spamEv, rogueRelay)
	}

	// 2. Sustained trickle over 6 seconds accumulates >=10 failures under the 10-token per-relay cap and triggers rogue relay quarantine
	for sec := 1; sec <= 6; sec++ {
		now = now.Add(1 * time.Second)
		for j := 0; j < 2; j++ {
			spamEv := &models.Event{
				ID:        fmt.Sprintf("%064x", 200+sec*10+j),
				PubKey:    alicePubHex,
				CreatedAt: now.Unix(),
				Kind:      models.KIND_GIFT_WRAP,
				Tags:      [][]string{{"p", hex.EncodeToString(cBob.PubKeyBytes)}},
				Content:   "malformed-pqc-ciphertext-payload",
			}
			cBob.HandleIncomingEventFromRelay(spamEv, rogueRelay)
		}
	}

	if !cBob.TrialLimiter.IsQuarantined(rogueRelay) {
		t.Fatalf("expected rogue relay to be quarantined after sustained malformed Kind 1059 spam flood")
	}

	// Verify rogue relay events are dropped immediately while quarantined
	availBefore, _ := cBob.TrialLimiter.Stats()
	extraSpam := &models.Event{
		ID:        fmt.Sprintf("%064x", 999),
		PubKey:    alicePubHex,
		CreatedAt: now.Unix(),
		Kind:      models.KIND_GIFT_WRAP,
		Tags:      [][]string{{"p", hex.EncodeToString(cBob.PubKeyBytes)}},
		Content:   "extra-spam-while-quarantined",
	}
	cBob.HandleIncomingEventFromRelay(extraSpam, rogueRelay)
	availAfter, _ := cBob.TrialLimiter.Stats()
	if availAfter != availBefore {
		t.Fatalf("expected quarantined relay event to be dropped before consuming tokens (before=%.2f, after=%.2f)", availBefore, availAfter)
	}

	// Advance clock by 2 seconds so global bucket refills for legitimate traffic on a healthy relay
	now = now.Add(2 * time.Second)
	_, bobPQPub, err := crypto.DerivePQKeyPairFromSeed(cBob.PrivKeyBytes)
	if err != nil {
		t.Fatalf("DerivePQKeyPairFromSeed failed: %v", err)
	}
	legitGW, err := crypto.WrapGiftPQ(cAlice.PrivKeyBytes, cBob.PubKeyBytes, bobPQPub, models.KIND_RUMOR, "Legitimate PQC message after spam flood", nil)
	if err != nil {
		t.Fatalf("WrapGiftPQ failed: %v", err)
	}

	goodRelay := "wss://healthy.relay"
	cBob.HandleIncomingEventFromRelay(legitGW, goodRelay)

	cBob.mu.RLock()
	msgs := cBob.ChatThreads[alicePubHex]
	cBob.mu.RUnlock()

	found := false
	for _, m := range msgs {
		if m.Body == "Legitimate PQC message after spam flood" {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("expected legitimate PQC Gift Wrap from healthy relay to decrypt and arrive in ChatThreads, got %d messages", len(msgs))
	}
}

func TestTrialLimiter_Kind20005AndSharedRelayAndSeenPersistence(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	now := time.Unix(1700001000, 0)
	cBob, err := NewNostrClient(fmt.Sprintf("bob_harden_%d", time.Now().UnixNano()), "NETMAIL", false)
	if err != nil {
		t.Fatalf("NewNostrClient bob failed: %v", err)
	}
	defer cBob.Close()

	cAlice, err := NewNostrClient(fmt.Sprintf("alice_harden_%d", time.Now().UnixNano()), "NETMAIL", false)
	if err != nil {
		t.Fatalf("NewNostrClient alice failed: %v", err)
	}
	defer cAlice.Close()

	cMallory, err := NewNostrClient(fmt.Sprintf("mallory_harden_%d", time.Now().UnixNano()), "NETMAIL", false)
	if err != nil {
		t.Fatalf("NewNostrClient mallory failed: %v", err)
	}
	defer cMallory.Close()

	cBob.TrialLimiter.SetNowFunc(func() time.Time { return now })
	alicePubHex := hex.EncodeToString(cAlice.PubKeyBytes)
	malloryPubHex := hex.EncodeToString(cMallory.PubKeyBytes)
	bobPubHex := hex.EncodeToString(cBob.PubKeyBytes)
	cBob.Storage.AddContact("Alice", alicePubHex, "friend")

	sharedRelay := "wss://shared.public.relay"

	// 1. Kind 20005 without active RelayReceivers must drop immediately without consuming tokens or persisting to SQLite.
	availBefore, _ := cBob.TrialLimiter.Stats()
	dropped20005ID := fmt.Sprintf("%064x", 5001)
	cBob.HandleIncomingEventFromRelay(&models.Event{
		ID:        dropped20005ID,
		PubKey:    malloryPubHex,
		CreatedAt: now.Unix(),
		Kind:      20005,
		Tags:      [][]string{{"p", bobPubHex}},
		Content:   "malformed-chunk-no-session",
	}, sharedRelay)
	availAfter, _ := cBob.TrialLimiter.Stats()
	if availAfter != availBefore {
		t.Fatalf("expected Kind 20005 without active RelayReceivers to skip TrialLimiter (before=%.2f, after=%.2f)", availBefore, availAfter)
	}
	seenDB := cBob.Storage.LoadSeenEvents(1000)
	if seenDB[dropped20005ID] {
		t.Fatalf("expected dropped Kind 20005 event %s not to be persisted to SQLite seen_events", dropped20005ID)
	}

	// 2. Mallory spams malformed Kind 4 on sharedRelay -> Mallory gets quarantined, Alice on same relay still works.
	for i := 0; i < 5; i++ {
		if i > 0 {
			now = now.Add(2 * time.Second)
		}
		for j := 0; j < 2; j++ {
			cBob.HandleIncomingEventFromRelay(&models.Event{
				ID:        fmt.Sprintf("%064x", 6000+i*10+j),
				PubKey:    malloryPubHex,
				CreatedAt: now.Unix(),
				Kind:      4,
				Tags:      [][]string{{"p", bobPubHex}},
				Content:   "bad-aead-ciphertext",
			}, sharedRelay)
		}
	}
	if !cBob.TrialLimiter.IsQuarantinedFor(sharedRelay, malloryPubHex) {
		t.Fatalf("expected mallory on sharedRelay to be quarantined")
	}
	if cBob.TrialLimiter.IsQuarantined(sharedRelay) {
		t.Fatalf("expected sharedRelay itself not to be quarantined by fixed-author Kind 4 spam")
	}

	// Quarantined spam from Mallory must not be persisted to SQLite seen_events.
	quarantinedID := fmt.Sprintf("%064x", 7777)
	cBob.HandleIncomingEventFromRelay(&models.Event{
		ID:        quarantinedID,
		PubKey:    malloryPubHex,
		CreatedAt: now.Unix(),
		Kind:      4,
		Tags:      [][]string{{"p", bobPubHex}},
		Content:   "dropped-while-quarantined",
	}, sharedRelay)
	seenDB = cBob.Storage.LoadSeenEvents(1000)
	if seenDB[quarantinedID] {
		t.Fatalf("expected quarantined Kind 4 event %s not to be persisted to SQLite seen_events", quarantinedID)
	}

	// Refill tokens and send a legitimate Kind 4 from Alice on the SAME sharedRelay.
	now = now.Add(5 * time.Second)
	encMsg, err := crypto.AEADEncrypt(cAlice.PrivKeyBytes, cBob.PubKeyBytes, "Hello from Alice on shared relay", crypto.DefaultAEADDomain)
	if err != nil {
		t.Fatalf("AEADEncrypt failed: %v", err)
	}
	legitID := fmt.Sprintf("%064x", 8888)
	cBob.HandleIncomingEventFromRelay(&models.Event{
		ID:        legitID,
		PubKey:    alicePubHex,
		CreatedAt: now.Unix(),
		Kind:      4,
		Tags:      [][]string{{"p", bobPubHex}},
		Content:   encMsg,
	}, sharedRelay)

	cBob.mu.RLock()
	msgs := cBob.ChatThreads[alicePubHex]
	cBob.mu.RUnlock()
	found := false
	for _, m := range msgs {
		if m.Body == "Hello from Alice on shared relay" {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("expected legitimate Kind 4 from Alice on sharedRelay to succeed despite Mallory quarantine")
	}
}
