package client

import (
	"fmt"
	"strconv"
	"strings"
	"testing"
	"time"

	"nostr_bbs/pkg/crypto"
	"nostr_bbs/pkg/crypto/padding"
	"nostr_bbs/pkg/models"
	"nostr_bbs/pkg/storage"
)

func TestCoverTrafficEventGeneration(t *testing.T) {
	tempProf := fmt.Sprintf("test_cover_gen_%d", time.Now().UnixNano())
	defer storage.DeleteLocalProfile(tempProf)

	c, err := NewNostrClient(tempProf, "", false)
	if err != nil {
		t.Fatalf("Failed to create test client: %v", err)
	}
	defer c.Close()

	ev, err := c.SendCoverTrafficEvent()
	if err != nil {
		t.Fatalf("SendCoverTrafficEvent failed: %v", err)
	}
	if ev == nil {
		t.Fatalf("Expected non-nil event")
	}

	// 1. Verify Kind 1059
	if ev.Kind != models.KIND_GIFT_WRAP {
		t.Errorf("Expected Kind 1059 (Gift Wrap), got %d", ev.Kind)
	}

	// 2. Verify Valid Ephemeral Key & Signature
	if len(ev.PubKey) != 64 {
		t.Errorf("Expected 64-hex ephemeral pubkey, got %s", ev.PubKey)
	}
	if len(ev.Sig) != 128 {
		t.Errorf("Expected 128-hex Schnorr signature, got %s", ev.Sig)
	}

	// 3. Verify NIP-40 Expiration Tag
	foundP := false
	foundExpiration := false
	now := time.Now().Unix()
	for _, tag := range ev.Tags {
		if len(tag) >= 2 {
			if strings.EqualFold(tag[0], "p") && len(tag[1]) == 64 {
				foundP = true
			}
			if strings.EqualFold(tag[0], "expiration") {
				foundExpiration = true
				expVal, err := strconv.ParseInt(tag[1], 10, 64)
				if err != nil {
					t.Errorf("Invalid expiration timestamp: %v", err)
				} else if expVal < now+1000 || expVal > now+3600 {
					t.Errorf("Expiration timestamp out of expected range (now+1800): got %d", expVal)
				}
			}
		}
	}

	if !foundP {
		t.Errorf("Expected 'p' tag with phantom pubkey in Gift Wrap")
	}
	if !foundExpiration {
		t.Errorf("Expected NIP-40 'expiration' tag in Gift Wrap")
	}

	// 4. Verify Content length matches padded envelope (512 or 1024 bucket + overhead)
	if len(ev.Content) < 512 {
		t.Errorf("Expected padded content length >= 512, got %d", len(ev.Content))
	}
}

func TestCoverTrafficSilentDrop(t *testing.T) {
	tempAlice := fmt.Sprintf("test_cover_alice_%d", time.Now().UnixNano())
	tempBob := fmt.Sprintf("test_cover_bob_%d", time.Now().UnixNano())
	defer storage.DeleteLocalProfile(tempAlice)
	defer storage.DeleteLocalProfile(tempBob)

	cAlice, err := NewNostrClient(tempAlice, "", false)
	if err != nil {
		t.Fatalf("Failed to create Alice client: %v", err)
	}
	defer cAlice.Close()

	cBob, err := NewNostrClient(tempBob, "", false)
	if err != nil {
		t.Fatalf("Failed to create Bob client: %v", err)
	}
	defer cBob.Close()

	// Ensure Bob authorizes Alice
	cBob.Storage.AddContact(cAlice.Nickname, cAlice.Storage.Config.Npub, "test")

	// Set up notification listener on Bob
	bobNotified := make(chan bool, 5)
	cBob.OnMessageReceived = func(area string, msg *models.Message) {
		bobNotified <- true
	}

	// Alice crafts a dummy NIP-59 message to Bob
	dummyPayload := []byte("{\"type\":\"dummy\",\"noise\":\"random_chaff_bytes\"}")
	padded, _ := padding.PadPayload(dummyPayload)

	rumorTags := [][]string{
		{"p", cBob.Storage.Config.PubHex},
		{"dummy", "1"},
	}
	outerTags := [][]string{
		{"expiration", fmt.Sprintf("%d", time.Now().Unix()+1800)},
	}

	var gwEv *models.Event
	if err := cAlice.WithPrivKey(func(sk []byte) error {
		var wrapErr error
		gwEv, wrapErr = crypto.WrapGiftWithOuterTags(
			sk,
			cBob.PubKeyBytes,
			models.KIND_RUMOR,
			models.KIND_GIFT_WRAP,
			string(padded),
			rumorTags,
			outerTags,
		)
		return wrapErr
	}); err != nil {
		t.Fatalf("WrapGiftWithOuterTags failed: %v", err)
	}

	// Bob processes the incoming decoy event
	cBob.HandleIncomingEvent(gwEv)

	// Bob should NOT be notified
	select {
	case <-bobNotified:
		t.Fatalf("Bob should NOT be notified of dummy/chaff cover traffic!")
	case <-time.After(150 * time.Millisecond):
		// OK - silent drop!
	}

	// Bob's message lists must be completely empty
	cBob.mu.RLock()
	netmailMsgs := len(cBob.AreaRawMessages["NETMAIL"])
	cBob.mu.RUnlock()

	if netmailMsgs > 0 {
		t.Fatalf("Bob's NETMAIL contains %d messages; expected 0 (decoy should be dropped silently)", netmailMsgs)
	}
}

func TestCoverTrafficLifecycleAndConfiguration(t *testing.T) {
	tempProf := fmt.Sprintf("test_cover_life_%d", time.Now().UnixNano())
	defer storage.DeleteLocalProfile(tempProf)

	c, err := NewNostrClient(tempProf, "", false)
	if err != nil {
		t.Fatalf("Failed to create test client: %v", err)
	}
	defer c.Close()

	if !c.IsCoverTrafficEnabled() {
		t.Errorf("Expected CoverTrafficEnabled to be true by default")
	}

	c.SetCoverTrafficEnabled(false)
	if c.IsCoverTrafficEnabled() {
		t.Errorf("Expected CoverTrafficEnabled to be false after disable")
	}

	c.SetCoverTrafficEnabled(true)
	if !c.IsCoverTrafficEnabled() {
		t.Errorf("Expected CoverTrafficEnabled to be true after re-enable")
	}

	c.SetCoverTrafficIntervals(10*time.Second, 20*time.Second)
	if c.CoverTrafficMinInterval != 10*time.Second || c.CoverTrafficMaxInterval != 20*time.Second {
		t.Errorf("Failed to update cover traffic intervals: min=%v, max=%v", c.CoverTrafficMinInterval, c.CoverTrafficMaxInterval)
	}

	// Test Metered Network toggle
	if c.IsMeteredNetwork() {
		t.Errorf("Expected IsMeteredNetwork to be false by default")
	}
	c.SetMeteredNetwork(true)
	if !c.IsMeteredNetwork() {
		t.Errorf("Expected IsMeteredNetwork to be true after SetMeteredNetwork(true)")
	}
	c.SetMeteredNetwork(false)
	if c.IsMeteredNetwork() {
		t.Errorf("Expected IsMeteredNetwork to be false after SetMeteredNetwork(false)")
	}

	// Test StopCoverTraffic safely closes and doesn't panic on multiple calls
	c.StopCoverTraffic()
	c.StopCoverTraffic()
}
