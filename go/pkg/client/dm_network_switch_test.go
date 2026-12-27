package client

import (
	"encoding/hex"
	"fmt"
	"os"
	"testing"
	"time"

	"nostr_bbs/pkg/crypto"
	"nostr_bbs/pkg/models"
	"nostr_bbs/pkg/storage"
)

func TestDMNetworkSwitchIsolationAndNoRepetition(t *testing.T) {
	tempProf := fmt.Sprintf("test_sw_prof_%d", time.Now().UnixNano())
	netA := fmt.Sprintf("secret_net_A_%d", time.Now().UnixNano())
	netB := fmt.Sprintf("secret_net_B_%d", time.Now().UnixNano())

	defer os.RemoveAll(storage.GetNetworkStorageDir(netA))
	defer os.RemoveAll(storage.GetNetworkStorageDir(netB))
	defer storage.DeleteLocalProfile(tempProf)

	myPriv, _ := hex.DecodeString("1111111111111111111111111111111111111111111111111111111111111111")
	myPub, _ := crypto.PubKeyGen(myPriv)
	myPKHex := hex.EncodeToString(myPub)

	bobPriv, _ := hex.DecodeString("2222222222222222222222222222222222222222222222222222222222222222")
	bobPub, _ := crypto.PubKeyGen(bobPriv)
	bobPKHex := hex.EncodeToString(bobPub)

	psA, err := storage.NewProfileStorageWithNetwork(tempProf, netA)
	if err != nil {
		t.Fatalf("failed to create storage A: %v", err)
	}
	defer psA.Close()

	// Bob is in contacts in Net A
	psA.Peers["Bob"] = models.Peer{
		Nick:   "Bob",
		PubKey: bobPKHex,
		Source: "contact",
	}

	c := &NostrClient{
		Running:            true,
		Nickname:           "Alice",
		PubKeyBytes:        myPub,
		PrivKeyBytes:       myPriv,
		NetworkKey:         netA,
		Storage:            psA,
		AreaRawMessages:    make(map[string][]*models.Message),
		AreaThreads:        make(map[string][]*models.MessageThread),
		AreaThreadsMap:     make(map[string]map[string]*models.MessageThread),
		OnlinePeers:        make(map[string]time.Time),
		DiscoveredBBSUsers: make(map[string]models.Peer),
		AuthorNicks:        make(map[string]string),
		ChatThreads:        make(map[string][]*models.Message),
		SeenEvents:         make(map[string]bool),
		RelayConns:         make(map[string]*RelayConnection),
		ConnectedRelays:    make(map[string]bool),
		StartTimestamp:     time.Now().Unix(),
	}

	dmChan := make(chan *models.IncomingDMNotification, 10)
	c.OnIncomingDM = func(dm *models.IncomingDMNotification) {
		dmChan <- dm
	}

	// 1. Bob sends DM in Net A
	msgTextA := "Secret message for network A"
	encA, _ := crypto.AEADEncrypt(bobPriv, myPub, msgTextA, crypto.DefaultAEADDomain)
	evA := &models.Event{
		ID:        "ev_dm_net_a_1",
		PubKey:    bobPKHex,
		CreatedAt: time.Now().Unix(),
		Kind:      4,
		Tags: [][]string{
			{"p", myPKHex},
			{"nick", "Bob"},
			{"net", netA},
		},
		Content: encA,
	}

	c.HandleIncomingEvent(evA)

	if len(c.ChatThreads[bobPKHex]) != 1 {
		t.Fatalf("Expected 1 message in ChatThreads for Bob in Net A, got %d", len(c.ChatThreads[bobPKHex]))
	}
	select {
	case dm := <-dmChan:
		if dm.Body != msgTextA {
			t.Fatalf("Expected msgTextA notification, got %s", dm.Body)
		}
	case <-time.After(500 * time.Millisecond):
		t.Fatalf("Expected 1 notification for genuine new message in Net A, timed out")
	}
	if c.IncomingDM == nil || c.IncomingDM.Body != msgTextA {
		t.Fatalf("Expected IncomingDM set for msgTextA, got %+v", c.IncomingDM)
	}

	// Clear incoming DM notification as if user dismissed/read it
	c.ClearIncomingDMNotification()

	// 2. Now switch to Net B
	// Make sure past switch timestamp is updated
	time.Sleep(10 * time.Millisecond)
	err = c.SwitchNetwork(netB)
	if err != nil {
		t.Fatalf("SwitchNetwork to netB failed: %v", err)
	}

	// Ensure IncomingDM was cleared on network switch
	if c.IncomingDM != nil {
		t.Fatalf("IncomingDM should be nil after SwitchNetwork, got %+v", c.IncomingDM)
	}

	// 3. Relay replays evA (which was tagged for netA) while client is in netB
	c.HandleIncomingEvent(evA)

	// Since evA is tagged for netA, it MUST be rejected in netB!
	if len(c.ChatThreads[bobPKHex]) != 0 {
		t.Fatalf("netA message leaked into netB ChatThreads! Got %d messages", len(c.ChatThreads[bobPKHex]))
	}
	select {
	case unexp := <-dmChan:
		t.Fatalf("netA message triggered incoming notification in netB: %+v", unexp)
	case <-time.After(50 * time.Millisecond):
		// Expected: no notification
	}
	if c.IncomingDM != nil {
		t.Fatalf("IncomingDM should NOT be set in netB for netA message, got %+v", c.IncomingDM)
	}

	// 4. Switch back to Net A
	time.Sleep(10 * time.Millisecond)
	err = c.SwitchNetwork(netA)
	if err != nil {
		t.Fatalf("SwitchNetwork back to netA failed: %v", err)
	}

	// Since we switched back to Net A, evA is loaded from storage
	if len(c.ChatThreads[bobPKHex]) != 1 {
		t.Fatalf("Expected 1 persisted message restored in netA, got %d", len(c.ChatThreads[bobPKHex]))
	}

	// Relay replays evA again upon subscription
	c.HandleIncomingEvent(evA)

	// Must NOT duplicate message or trigger popup/notification!
	if len(c.ChatThreads[bobPKHex]) != 1 {
		t.Fatalf("Expected exactly 1 message in netA ChatThreads (no duplicates), got %d", len(c.ChatThreads[bobPKHex]))
	}
	select {
	case unexp := <-dmChan:
		t.Fatalf("Replaying existing message triggered notification in netA: %+v", unexp)
	case <-time.After(50 * time.Millisecond):
		// Expected: no notification
	}
	if c.IncomingDM != nil {
		t.Fatalf("IncomingDM must NOT be set on replaying existing message, got %+v", c.IncomingDM)
	}

	// 5. Test fallback Kind 4 duplicate with different event ID but same content & author
	evAFallback := &models.Event{
		ID:        "ev_dm_net_a_fallback_kind4",
		PubKey:    bobPKHex,
		CreatedAt: evA.CreatedAt + 1, // 1 second later
		Kind:      4,
		Tags: [][]string{
			{"p", myPKHex},
			{"nick", "Bob"},
			{"net", netA},
		},
		Content: encA,
	}

	c.HandleIncomingEvent(evAFallback)

	if len(c.ChatThreads[bobPKHex]) != 1 {
		t.Fatalf("Fallback event duplicated in ChatThreads! Count = %d", len(c.ChatThreads[bobPKHex]))
	}
	select {
	case unexp := <-dmChan:
		t.Fatalf("Fallback duplicate event triggered notification: %+v", unexp)
	case <-time.After(50 * time.Millisecond):
		// Expected: no notification
	}
	if c.IncomingDM != nil {
		t.Fatalf("IncomingDM must NOT be set for fallback duplicate event, got %+v", c.IncomingDM)
	}
}
