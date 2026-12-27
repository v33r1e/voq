package mobile

import (
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"nostr_bbs/pkg/client"
	"nostr_bbs/pkg/logger"
	"nostr_bbs/pkg/models"
)

func TestSecretNetworkConferenceMobileReceivesPeerMessages(t *testing.T) {
	logger.Init("test_conf_sec")

	tempAliceDir, err := os.MkdirTemp("", "test_sec_alice_*")
	if err != nil {
		t.Fatalf("MkdirTemp failed: %v", err)
	}
	defer os.RemoveAll(tempAliceDir)

	tempBobDir, err := os.MkdirTemp("", "test_sec_bob_*")
	if err != nil {
		t.Fatalf("MkdirTemp failed: %v", err)
	}
	defer os.RemoveAll(tempBobDir)

	secretNet := "sec_mesh_alpha_99"

	aliceNick := fmt.Sprintf("test_alice_%d", time.Now().UnixNano())
	bobNick := fmt.Sprintf("test_bob_%d", time.Now().UnixNano()+333)

	// 1. Setup Alice (GUI client) in secretNet
	cAlice, err := client.NewNostrClientWithNetwork(aliceNick, "", false, secretNet)
	if err != nil {
		t.Fatalf("NewNostrClient Alice failed: %v", err)
	}
	defer cAlice.Close()
	_, _ = cAlice.EnsureNetworkGeneralArea("Secret Squad Net")

	// 2. Setup Bob (Mobile Engine) in secretNet
	engineBob := NewEngine()
	listenerBob := &testMobileListener{
		dmReceived:  make(chan *models.IncomingDMNotification, 10),
		msgReceived: make(chan *models.Message, 10),
	}
	if err := engineBob.Init(tempBobDir, tempBobDir, listenerBob); err != nil {
		t.Fatalf("EngineBob Init failed: %v", err)
	}

	accJSON, err := engineBob.CreateAccount(bobNick, "Secret Squad Net", secretNet)
	if err != nil {
		t.Fatalf("EngineBob CreateAccount failed: %v", err)
	}
	t.Logf("Bob account created: %s", accJSON)

	// Verify Bob's engine areas
	areasJSON := engineBob.GetAreasJSON()
	t.Logf("Bob areas JSON: %s", areasJSON)

	// Capture broadcast events from Alice
	var broadcastEvents []*models.Event

	cAlice.OnBroadcastEvent = func(ev *models.Event) {
		broadcastEvents = append(broadcastEvents, ev)
	}

	// Alice posts to conference GENERAL
	uniqueSubj := "Top Secret Briefing"
	uniqueBody := fmt.Sprintf("Hello Bob, this is a secret broadcast in GENERAL at %d", time.Now().UnixNano())
	ok, msgStatus := cAlice.PostMessage("All", uniqueSubj, uniqueBody, false, "", "")
	if !ok {
		t.Fatalf("Alice PostMessage failed: %s", msgStatus)
	}

	if len(broadcastEvents) == 0 {
		t.Fatalf("No broadcast events captured from Alice!")
	}

	t.Logf("Captured %d broadcast events from Alice", len(broadcastEvents))
	for _, ev := range broadcastEvents {
		t.Logf("Event kind=%d id=%s tags=%v", ev.Kind, ev.ID, ev.Tags)
	}

	// Deliver all broadcast events to Bob's client
	for _, ev := range broadcastEvents {
		engineBob.client.HandleIncomingEvent(ev)
	}

	// Now check Bob's GetMessagesJSON("GENERAL")
	msgsGeneral := engineBob.GetMessagesJSON("GENERAL")
	t.Logf("Bob GetMessagesJSON('GENERAL'): %s", msgsGeneral)

	if !strings.Contains(msgsGeneral, uniqueBody) {
		t.Errorf("FAIL: Bob (Mobile Engine) GetMessagesJSON('GENERAL') does NOT contain Alice's message! Output: %s", msgsGeneral)
	} else {
		t.Logf("SUCCESS: Bob GetMessagesJSON('GENERAL') contains Alice's message!")
	}

	// Also check Bob's own message in GENERAL
	bobBody := fmt.Sprintf("Bob replying to briefing at %d", time.Now().UnixNano())
	err = engineBob.SendMessage("GENERAL", "All", "Bob Independent Announcement", bobBody, false, "", "")
	if err != nil {
		t.Fatalf("Bob SendMessage failed: %v", err)
	}

	msgsGeneralAfterBob := engineBob.GetMessagesJSON("GENERAL")
	t.Logf("Bob GetMessagesJSON('GENERAL') after Bob post: %s", msgsGeneralAfterBob)

	if !strings.Contains(msgsGeneralAfterBob, bobBody) {
		t.Errorf("FAIL: Bob does not even see his OWN message in GENERAL!")
	}
	if !strings.Contains(msgsGeneralAfterBob, uniqueBody) {
		t.Errorf("FAIL: After Bob posted, Alice's message disappeared from Bob's GENERAL feed!")
	}

	// Verify that calling GetMessagesJSON with legacy/default "EN.NOSTR.BBS" in a secret network
	// automatically sanitizes and redirects to GENERAL instead of returning empty/stranded list
	msgsLegacyArea := engineBob.GetMessagesJSON("EN.NOSTR.BBS")
	if !strings.Contains(msgsLegacyArea, uniqueBody) || !strings.Contains(msgsLegacyArea, bobBody) {
		t.Errorf("FAIL: GetMessagesJSON('EN.NOSTR.BBS') in secret network failed to redirect to GENERAL! Output: %s", msgsLegacyArea)
	} else {
		t.Logf("SUCCESS: GetMessagesJSON('EN.NOSTR.BBS') in secret network safely redirected to GENERAL!")
	}

	// Verify incoming event from peer that only has ["t", secretNet] and ["t", "GENERAL"] (no BBS tag, no nick tag)
	minimalBody := fmt.Sprintf("Minimal tag message at %d", time.Now().UnixNano())
	minEv := cAlice.CreateEvent(42, minimalBody, [][]string{
		{"t", secretNet},
		{"t", "GENERAL"},
		{"subject", "Minimal Tag Broadcast"},
	})
	engineBob.client.HandleIncomingEvent(minEv)

	msgsAfterMin := engineBob.GetMessagesJSON("GENERAL")
	if !strings.Contains(msgsAfterMin, minimalBody) {
		t.Errorf("FAIL: Bob did not receive message with minimal secret network tags! Output: %s", msgsAfterMin)
	} else {
		t.Logf("SUCCESS: Minimal tag message in secret network accepted and routed into GENERAL!")
	}
}
