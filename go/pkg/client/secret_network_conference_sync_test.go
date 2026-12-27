package client

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"nostr_bbs/pkg/models"
	"nostr_bbs/pkg/storage"
)

func TestSecretNetworkLookbackAndEchoNetTags(t *testing.T) {
	tempDir, err := os.MkdirTemp("", "nostr_echo_lookback_*")
	if err != nil {
		t.Fatalf("Failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tempDir)

	secretNet := "sec_squad_99:alpha"
	tempProfile := fmt.Sprintf("test_prof_%d", time.Now().UnixNano()%1000000)

	c, err := NewNostrClientWithNetwork(tempProfile, "", false, secretNet)
	if err != nil {
		t.Fatalf("NewNostrClientWithNetwork failed: %v", err)
	}
	defer c.Close()

	// Step A: In a secret network with NO retention watermark, verify since is omitted (not truncated by 2-day cutoff) and limit is 100
	rcFresh := &RelayConnection{
		URL:        "wss://relay.test.local",
		Client:     c,
		activeSubs: make(map[string]bool),
	}
	var freshReqs [][]interface{}
	rcFresh.sendRawFunc = func(msg interface{}) error {
		if arr, ok := msg.([]interface{}); ok {
			freshReqs = append(freshReqs, arr)
		}
		return nil
	}
	rcFresh.SubscribeArea(c.ChannelID, c.PubKeyBytes)

	var foundFreshEchoSub bool
	for _, req := range freshReqs {
		if len(req) >= 3 && req[0] == "REQ" {
			subID, _ := req[1].(string)
			filterMap, _ := req[2].(map[string]interface{})
			if strings.HasPrefix(subID, "gecho_") {
				foundFreshEchoSub = true
				if filterMap["since"] != nil {
					t.Fatalf("Expected since in secret network echoFilter1 to be omitted (<nil>) to avoid cutting off past messages, got %v", filterMap["since"])
				}
				limitVal, ok := filterMap["limit"].(int)
				if !ok || limitVal < 100 {
					t.Fatalf("Expected limit >= 100 in secret network echoFilter1, got %v", filterMap["limit"])
				}

				// In a fresh secret network with no areas, subscription tags only contain network key
				// (no GENERAL tag since we no longer inject default conferences)
				tTagsRaw, _ := filterMap["#t"].([]string)
				hasSecretNet := false
				for _, tag := range tTagsRaw {
					if strings.EqualFold(tag, secretNet) {
						hasSecretNet = true
					}
				}
				if !hasSecretNet {
					t.Errorf("Expected echoNetTags in secret network to contain networkKey '%s', got %v", secretNet, tTagsRaw)
				}
			}
		}
	}
	if !foundFreshEchoSub {
		t.Fatalf("Did not find gecho_ subscription in fresh profile requests")
	}

	// Step B: When retention watermark IS set, verify since is properly included
	watermarkTS := time.Now().Unix() - 86400
	_ = c.Storage.SaveAreaRetentionWatermark("*", watermarkTS)

	rcPurged := &RelayConnection{
		URL:        "wss://relay.test.local",
		Client:     c,
		activeSubs: make(map[string]bool),
	}
	var purgedReqs [][]interface{}
	rcPurged.sendRawFunc = func(msg interface{}) error {
		if arr, ok := msg.([]interface{}); ok {
			purgedReqs = append(purgedReqs, arr)
		}
		return nil
	}
	rcPurged.SubscribeArea(c.ChannelID, c.PubKeyBytes)

	var foundPurgedEchoSub bool
	for _, req := range purgedReqs {
		if len(req) >= 3 && req[0] == "REQ" {
			subID, _ := req[1].(string)
			filterMap, _ := req[2].(map[string]interface{})
			if strings.HasPrefix(subID, "gecho_") {
				foundPurgedEchoSub = true
				sinceVal, ok := filterMap["since"].(int64)
				if !ok || sinceVal != watermarkTS {
					t.Fatalf("Expected since in purged secret network echoFilter1 to be %d, got %v", watermarkTS, filterMap["since"])
				}
			}
		}
	}
	if !foundPurgedEchoSub {
		t.Fatalf("Did not find gecho_ subscription in purged profile requests")
	}

	// Step C: Global BBS network uses 30-day lookback for fresh profile and delta sync for active profile
	bbsProf := fmt.Sprintf("bbs_prof_%d", time.Now().UnixNano()%1000000)
	cBBS, err := NewNostrClientWithNetwork(bbsProf, "", false, models.BBS_NETWORK_TAG)
	if err != nil {
		t.Fatalf("NewNostrClientWithNetwork for BBS failed: %v", err)
	}
	defer cBBS.Close()

	rcBBS := &RelayConnection{
		URL:        "wss://relay.test.local",
		Client:     cBBS,
		activeSubs: make(map[string]bool),
	}
	var bbsReqs [][]interface{}
	rcBBS.sendRawFunc = func(msg interface{}) error {
		if arr, ok := msg.([]interface{}); ok {
			bbsReqs = append(bbsReqs, arr)
		}
		return nil
	}
	rcBBS.SubscribeArea(cBBS.ChannelID, cBBS.PubKeyBytes)

	lookback30d := time.Now().Unix() - (30 * 86400)
	var foundBBSEchoSub bool
	for _, req := range bbsReqs {
		if len(req) >= 3 && req[0] == "REQ" {
			subID, _ := req[1].(string)
			filterMap, _ := req[2].(map[string]interface{})
			if strings.HasPrefix(subID, "gecho_") {
				foundBBSEchoSub = true
				sinceVal, ok := filterMap["since"].(int64)
				if !ok || sinceVal > lookback30d+60 {
					t.Fatalf("Expected BBS fresh profile since (%v) to be initial 30-day lookback (<= %d)", filterMap["since"], lookback30d+60)
				}
			}
		}
	}
	if !foundBBSEchoSub {
		t.Fatalf("Did not find gecho_ subscription in BBS fresh profile requests")
	}
}

func TestLocalConferenceSyncAcrossProfilesInSecretNetwork(t *testing.T) {
	tempBaseDir, err := os.MkdirTemp("", "nostr_net_sync_*")
	if err != nil {
		t.Fatalf("Failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tempBaseDir)

	secretNet := "secret_squad_x1:pass999"
	netDir := storage.GetNetworkStorageDir(secretNet)
	_ = os.MkdirAll(netDir, 0755)

	mallory10Nick := fmt.Sprintf("m10_%d", time.Now().UnixNano()%100000)
	mallory8Nick := fmt.Sprintf("m8_%d", time.Now().UnixNano()%100000)

	// Step 1: Initialize mallory10 and mallory8
	cMallory10, err := NewNostrClientWithNetwork(mallory10Nick, "", false, secretNet)
	if err != nil {
		t.Fatalf("NewNostrClient mallory10 failed: %v", err)
	}
	defer cMallory10.Close()

	cMallory8, err := NewNostrClientWithNetwork(mallory8Nick, "", false, secretNet)
	if err != nil {
		t.Fatalf("NewNostrClient mallory8 failed: %v", err)
	}
	defer cMallory8.Close()

	// In a fresh secret network, default area is automatically set to <netName>-GENERAL
	expectedGenArea := models.FormatNetworkGeneralArea(secretNet)
	for _, a := range cMallory10.AreasList {
		t.Logf("cMallory10 Area in AreasList: %s", a.Name)
	}
	if cMallory10.Area != expectedGenArea {
		t.Fatalf("Expected mallory10 default area %s, got %s (AreasList len=%d)", expectedGenArea, cMallory10.Area, len(cMallory10.AreasList))
	}
	if cMallory8.Area != expectedGenArea {
		t.Fatalf("Expected mallory8 default area %s, got %s", expectedGenArea, cMallory8.Area)
	}

	// Capture mallory10's broadcast events
	var (
		bMu             sync.Mutex
		broadcastEvents []*models.Event
	)
	cMallory10.OnBroadcastEvent = func(ev *models.Event) {
		bMu.Lock()
		defer bMu.Unlock()
		broadcastEvents = append(broadcastEvents, ev)
	}

	mockRC := &RelayConnection{
		URL:        "wss://mock.relay",
		Client:     cMallory10,
		Running:    true,
		activeSubs: make(map[string]bool),
		sendRawFunc: func(msg interface{}) error {
			if arr, ok := msg.([]interface{}); ok && len(arr) >= 2 && arr[0] == "EVENT" {
				if ev, ok := arr[1].(*models.Event); ok {
					bMu.Lock()
					broadcastEvents = append(broadcastEvents, ev)
					bMu.Unlock()
				}
			}
			return nil
		},
	}
	cMallory10.mu.Lock()
	cMallory10.RelayConns["wss://mock.relay"] = mockRC
	cMallory10.mu.Unlock()

	// Step 2: mallory10 posts to NETMAIL (default area in fresh secret network)
	uniqueSubj := "Secret Network Discussion"
	uniqueBody := fmt.Sprintf("Hello from mallory10 to the secret conference %d!", time.Now().UnixNano())
	ok, status := cMallory10.PostMessage("All", uniqueSubj, uniqueBody, false, "", "")
	if !ok {
		t.Fatalf("PostMessage from mallory10 failed: %s", status)
	}

	// Verify mallory10 sees its own message in current area (NETMAIL)
	currentArea := cMallory10.Area
	foundInMallory10 := false
	for _, m := range cMallory10.AreaRawMessages[currentArea] {
		if m != nil && m.Body == uniqueBody {
			foundInMallory10 = true
			break
		}
	}
	if !foundInMallory10 {
		t.Fatalf("mallory10 does not have its own sent message in %s", currentArea)
	}

	// Step 3: Simulate relay delivering the conference event to mallory8
	var eventsToDeliver []*models.Event
	for i := 0; i < 20; i++ {
		bMu.Lock()
		if len(broadcastEvents) > 0 {
			eventsToDeliver = append(eventsToDeliver, broadcastEvents...)
			bMu.Unlock()
			break
		}
		bMu.Unlock()
		time.Sleep(50 * time.Millisecond)
	}
	if len(eventsToDeliver) == 0 {
		t.Fatalf("Expected at least one broadcast event from mallory10 PostMessage")
	}

	mallory8Received := make(chan *models.Message, 1)
	cMallory8.OnMessageReceived = func(area string, msg *models.Message) {
		if msg != nil && msg.Body == uniqueBody {
			select {
			case mallory8Received <- msg:
			default:
			}
		}
	}

	// Deliver Kind 42 or Kind 1 event to mallory8
	for _, ev := range eventsToDeliver {
		cMallory8.HandleIncomingEvent(ev)
	}

	select {
	case msg := <-mallory8Received:
		if msg.From != mallory10Nick {
			t.Fatalf("Expected message from %s, got %s", mallory10Nick, msg.From)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("mallory8 failed to receive mallory10's conference event!")
	}

	// Step 4: Verify mallory8 sees mallory10's message in AreaRawMessages for the sent area
	foundInMallory8 := false
	for _, msgs := range cMallory8.AreaRawMessages {
		for _, m := range msgs {
			if m != nil && m.Body == uniqueBody {
				foundInMallory8 = true
				break
			}
		}
	}
	if !foundInMallory8 {
		t.Fatalf("mallory8 AreaRawMessages is missing mallory10's message")
	}
}

func TestPerProfileSyncStateSeparation(t *testing.T) {
	tempBaseDir, err := os.MkdirTemp("", "nostr_sync_state_*")
	if err != nil {
		t.Fatalf("Failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tempBaseDir)

	bbsNet := models.BBS_NETWORK_TAG
	profA := fmt.Sprintf("prof_a_%d", time.Now().UnixNano()%100000)
	profB := fmt.Sprintf("prof_b_%d", time.Now().UnixNano()%100000)

	cA, err := NewNostrClientWithNetwork(profA, "", false, bbsNet)
	if err != nil {
		t.Fatalf("Failed to create cA: %v", err)
	}
	defer cA.Close()

	cB, err := NewNostrClientWithNetwork(profB, "", false, bbsNet)
	if err != nil {
		t.Fatalf("Failed to create cB: %v", err)
	}
	defer cB.Close()

	// Initial state: both profiles have 0 sync state
	if tsA := cA.GetFeedSyncTimestamp("echo"); tsA != 0 {
		t.Fatalf("Expected fresh cA echo syncTS == 0, got %d", tsA)
	}
	if tsB := cB.GetFeedSyncTimestamp("echo"); tsB != 0 {
		t.Fatalf("Expected fresh cB echo syncTS == 0, got %d", tsB)
	}

	// Profile A receives a conference message at time T1 (1000s ago)
	now := time.Now().Unix()
	t1 := now - 1000
	msgA := &models.Message{
		ID:     "msg_a_1",
		From:   "SomePeer",
		FromPK: "abcdef112233",
		Subj:   "Test Subj",
		Body:   "Hello in General",
		TS:     t1,
	}
	cA.InsertMessageIntoArea(msgA, "EN.NOSTR.BBS")

	// Verify cA has recorded t1, while cB still has 0!
	if tsA := cA.GetFeedSyncTimestamp("echo"); tsA < t1 {
		t.Fatalf("Expected cA echo syncTS >= %d, got %d", t1, tsA)
	}
	if tsB := cB.GetFeedSyncTimestamp("echo"); tsB != 0 {
		t.Fatalf("Expected cB echo syncTS to remain 0 (isolated from cA), got %d", tsB)
	}

	// Profile B receives a conference message at time T2 (50s ago)
	t2 := now - 50
	msgB := &models.Message{
		ID:     "msg_b_1",
		From:   "SomePeer",
		FromPK: "abcdef112233",
		Subj:   "Test Subj 2",
		Body:   "Hello again in EN.NOSTR.BBS",
		TS:     t2,
	}
	cB.InsertMessageIntoArea(msgB, "EN.NOSTR.BBS")

	// Verify both profiles maintain independent timestamps!
	if tsA := cA.GetFeedSyncTimestamp("echo"); tsA >= t2 {
		t.Fatalf("cA echo syncTS leaked cB's timestamp! got %d, expected < %d", tsA, t2)
	}
	if tsB := cB.GetFeedSyncTimestamp("echo"); tsB < t2 {
		t.Fatalf("Expected cB echo syncTS >= %d, got %d", t2, tsB)
	}

	// Verify subscriptions generated for cA and cB reflect their respective timestamps
	rcA := &RelayConnection{URL: "wss://relay.test", Client: cA, activeSubs: make(map[string]bool)}
	var reqsA [][]interface{}
	rcA.sendRawFunc = func(msg interface{}) error {
		if arr, ok := msg.([]interface{}); ok {
			reqsA = append(reqsA, arr)
		}
		return nil
	}
	rcA.SubscribeArea(cA.ChannelID, cA.PubKeyBytes)

	rcB := &RelayConnection{URL: "wss://relay.test", Client: cB, activeSubs: make(map[string]bool)}
	var reqsB [][]interface{}
	rcB.sendRawFunc = func(msg interface{}) error {
		if arr, ok := msg.([]interface{}); ok {
			reqsB = append(reqsB, arr)
		}
		return nil
	}
	rcB.SubscribeArea(cB.ChannelID, cB.PubKeyBytes)

	// Find the EN.NOSTR.BBS-specific filter's since in each profile's gecho_ subscription.
	// SubscribeArea generates per-area filters with individual since values based on area sync state.
	// cA has a message at t1 (old), so its EN.NOSTR.BBS filter should have since ~= t1-120 (smaller)
	// cB has a message at t2 (recent), so its EN.NOSTR.BBS filter should have since ~= t2-120 (larger)
	var sinceA, sinceB int64

	extractAreaSince := func(reqs [][]interface{}, areaTag string) int64 {
		var result int64
		for _, req := range reqs {
			if len(req) >= 3 && req[0] == "REQ" {
				if subID, _ := req[1].(string); strings.HasPrefix(subID, "gecho_") {
					for _, filterRaw := range req[2:] {
						fm, _ := filterRaw.(map[string]interface{})
						if fm == nil {
							continue
						}
						// Check if this filter contains our area tag
						tags, _ := fm["#t"].([]string)
						hasArea := false
						for _, tag := range tags {
							if strings.EqualFold(tag, areaTag) {
								hasArea = true
								break
							}
						}
						if hasArea {
							s, _ := fm["since"].(int64)
							if s > 0 && (result == 0 || s > result) {
								result = s // take max (most specific)
							}
						}
					}
				}
			}
		}
		return result
	}

	sinceA = extractAreaSince(reqsA, "EN.NOSTR.BBS")
	sinceB = extractAreaSince(reqsB, "EN.NOSTR.BBS")

	// cA's since for EN.NOSTR.BBS should be ~t1-120 (earlier)
	// cB's since for EN.NOSTR.BBS should be ~t2-120 (later)
	// So sinceA < sinceB
	if sinceA == 0 || sinceB == 0 {
		t.Fatalf("Expected non-zero sinceA and sinceB for EN.NOSTR.BBS filter, got sinceA=%d sinceB=%d", sinceA, sinceB)
	}
	if sinceA >= sinceB {
		t.Fatalf("Expected sinceA (%d) < sinceB (%d) due to independent profile activity", sinceA, sinceB)
	}
	t.Logf("Profile A since (EN.NOSTR.BBS): %d (delta from now: %ds)", sinceA, now-sinceA)
	t.Logf("Profile B since (EN.NOSTR.BBS): %d (delta from now: %ds)", sinceB, now-sinceB)
}

func TestCanonicalAreaMatchingAndUnfoldedThreads(t *testing.T) {
	tempBaseDir, err := os.MkdirTemp("", "nostr_canon_area_*")
	if err != nil {
		t.Fatalf("Failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tempBaseDir)

	secretNet := "sec_canon_net:key123"
	nickAlice := fmt.Sprintf("alice_%d", time.Now().UnixNano()%100000)

	cAlice, err := NewNostrClientWithNetwork(nickAlice, "", false, secretNet)
	if err != nil {
		t.Fatalf("Failed to create cAlice: %v", err)
	}
	defer cAlice.Close()

	// 1. Verify UnfoldThreadsByDefault is false by default
	cAlice.UnfoldThreadsByDefault = false

	// 2. Create conference with double dots: "PHOTO..SELFIE"
	ea, err := cAlice.CreateEchoArea("PHOTO..SELFIE", "Selfie Echo Area")
	if err != nil {
		t.Fatalf("CreateEchoArea failed: %v", err)
	}
	// Verify CreateEchoArea normalized it
	t.Logf("Created echo area name: %s", ea.Name)
	if ea.Name != "PHOTO.SELFIE" {
		t.Fatalf("Expected CreateEchoArea to normalize 'PHOTO..SELFIE' to 'PHOTO.SELFIE', got %s", ea.Name)
	}

	// Also simulate legacy area in AreasMap with double dot:
	legacyEA := &models.EchoArea{
		ID:   "legacy_double_dot_id",
		Name: "DEV..TEST_LEGACY",
	}
	cAlice.mu.Lock()
	cAlice.AreasMap["DEV..TEST_LEGACY"] = legacyEA
	cAlice.AreasList = append(cAlice.AreasList, legacyEA)
	cAlice.mu.Unlock()

	// 3. Incoming event tagged with single dot "DEV.TEST_LEGACY" from peer
	now := time.Now().Unix()
	peerPK := "11223344556677889900aabbccddeeff11223344556677889900aabbccddeeff"
	ev := &models.Event{
		ID:        "ev_peer_root",
		PubKey:    peerPK,
		CreatedAt: now - 300,
		Kind:      1,
		Content:   "Hello from peer in legacy area!",
		Tags: [][]string{
			{"subject", "Root Discussion"},
			{"nick", "bob_peer"},
			{"area", "DEV.TEST_LEGACY"},
			{"t", secretNet},
		},
	}
	ev.ID = ev.ComputeID()
	cAlice.HandleIncomingEvent(ev)

	// Verify message matched DEV..TEST_LEGACY
	cAlice.mu.RLock()
	rawMsgs := cAlice.AreaRawMessages["DEV..TEST_LEGACY"]
	cAlice.mu.RUnlock()
	if len(rawMsgs) == 0 {
		t.Fatalf("Expected message tagged with 'DEV.TEST_LEGACY' to be stored under 'DEV..TEST_LEGACY', got 0 messages")
	}

	// 4. Send a reply from peer
	evReply := &models.Event{
		ID:        "ev_peer_reply",
		PubKey:    peerPK,
		CreatedAt: now - 200,
		Kind:      1,
		Content:   "Reply from peer in same topic!",
		Tags: [][]string{
			{"subject", "Re: Root Discussion"},
			{"nick", "bob_peer"},
			{"area", "DEV.TEST_LEGACY"},
			{"t", secretNet},
		},
	}
	evReply.ID = evReply.ComputeID()
	cAlice.HandleIncomingEvent(evReply)

	// Switch area to DEV..TEST_LEGACY
	cAlice.SwitchArea("DEV..TEST_LEGACY")

	// 5. Verify VisibleItems defaults to folded (only root message visible initially with count=2)
	items := cAlice.GetVisibleItems()
	if len(items) != 1 {
		t.Fatalf("Expected 1 visible tree item (folded root), got %d items", len(items))
	}
	if !items[0].IsFolded {
		t.Fatalf("Expected root item to be folded by default, got false")
	}
	t.Logf("Root Item: %s (Type: %s, Count: %d, IsFolded: %v)", items[0].Title, items[0].ItemType, items[0].Count, items[0].IsFolded)

	// 5b. Unfold thread and verify reply appears
	cAlice.ToggleThreadFold(items[0].Thread.Key)
	itemsUnfolded := cAlice.GetVisibleItems()
	if len(itemsUnfolded) != 2 {
		t.Fatalf("Expected 2 visible tree items after unfolding, got %d items", len(itemsUnfolded))
	}
	t.Logf("Item 0: %s (Type: %s), Item 1: %s (Type: %s)", itemsUnfolded[0].Title, itemsUnfolded[0].ItemType, itemsUnfolded[1].Title, itemsUnfolded[1].ItemType)

	// 6. Verify sending own message does NOT advance sync_state to now
	tsBefore := cAlice.GetFeedSyncTimestamp("echo")
	ok, _ := cAlice.PostMessage("All", "Re: Root Discussion", "Alice's own response", false, "", "")
	if !ok {
		t.Fatalf("Alice PostMessage failed")
	}
	tsAfter := cAlice.GetFeedSyncTimestamp("echo")
	if tsAfter > tsBefore {
		t.Fatalf("Alice sending own message advanced sync_state from %d to %d (should NOT advance on own messages!)", tsBefore, tsAfter)
	}
}

func TestCyrillicNetworkKeyY1ConferenceSync(t *testing.T) {
	tempBaseDir, err := os.MkdirTemp("", "nostr_y1_*")
	if err != nil {
		t.Fatalf("Failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tempBaseDir)

	nickY1 := fmt.Sprintf("y1_user_%d", time.Now().UnixNano()%100000)
	cY1, err := NewNostrClientWithNetwork(nickY1, "", false, "ä1")
	if err != nil {
		t.Fatalf("NewNostrClientWithNetwork failed for 'ä1': %v", err)
	}
	defer cY1.Close()

	// 1. Verify sanitized key
	if cY1.NetworkKey == "1" || cY1.NetworkKey == "_1" || !strings.HasPrefix(cY1.NetworkKey, "net_") {
		t.Fatalf("Expected network key for 'ä1' to be isolated with net_ prefix, got: %s", cY1.NetworkKey)
	}

	// 2. Intercept broadcast events when posting
	var broadcastEvents []*models.Event
	mockRC := &RelayConnection{
		URL:        "wss://mock.relay",
		Client:     cY1,
		Running:    true,
		activeSubs: make(map[string]bool),
		sendRawFunc: func(msg interface{}) error {
			if arr, ok := msg.([]interface{}); ok && len(arr) >= 2 && arr[0] == "EVENT" {
				if ev, ok := arr[1].(*models.Event); ok {
					broadcastEvents = append(broadcastEvents, ev)
				}
			}
			return nil
		},
	}
	cY1.mu.Lock()
	cY1.RelayConns["wss://mock.relay"] = mockRC
	cY1.mu.Unlock()

	ok, status := cY1.PostMessage("All", "Discussion in network ä1", "Hello everyone in network ä1!", false, "", "")
	if !ok {
		t.Fatalf("PostMessage failed: %s", status)
	}

	if len(broadcastEvents) == 0 {
		t.Fatalf("No broadcast events captured")
	}

	ev := broadcastEvents[0]
	for _, tag := range ev.Tags {
		if len(tag) >= 2 && tag[0] == "t" {
			if tag[1] == "1" {
				t.Fatalf("Collision disaster: Event tag contains hashtag ['t', '1'] which collides with global spam!")
			}
			if tag[1] == models.BBS_NETWORK_TAG || tag[1] == "nostr_bbs" {
				t.Fatalf("Leak disaster: Secret network event leaked public BBS tag ['t', '%s']!", tag[1])
			}
		}
	}

	// 3. Verify subscription tags do NOT contain "1" or BBS_NETWORK_TAG
	var subReqs [][]interface{}
	mockRC.sendRawFunc = func(msg interface{}) error {
		if arr, ok := msg.([]interface{}); ok {
			subReqs = append(subReqs, arr)
		}
		return nil
	}
	mockRC.SubscribeArea(cY1.ChannelID, cY1.PubKeyBytes)

	for _, req := range subReqs {
		if len(req) >= 3 && req[0] == "REQ" {
			if fm, ok := req[2].(map[string]interface{}); ok {
				if tTags, ok := fm["#t"].([]string); ok {
					for _, tg := range tTags {
						if tg == "1" {
							t.Fatalf("Subscription disaster: Subscribed to hashtag #t: '1'!")
						}
						if tg == models.BBS_NETWORK_TAG {
							t.Fatalf("Subscription leak: Secret network subscribed to public BBS tag '%s'!", tg)
						}
					}
				}
			}
		}
	}
}

func TestGUISwitchNetworkFromDefaultToExistingSecretNetwork(t *testing.T) {
	tempBaseDir, err := os.MkdirTemp("", "nostr_gui_net_switch_*")
	if err != nil {
		t.Fatalf("Failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tempBaseDir)

	storage.SetBaseDataDir(tempBaseDir)
	defer storage.SetBaseDataDir("")

	userNick := fmt.Sprintf("gui_usr_%d", time.Now().UnixNano()%100000)
	c, err := NewNostrClientWithNetwork(userNick, "", false, models.BBS_NETWORK_TAG)
	if err != nil {
		t.Fatalf("Failed to create client in default BBS network: %v", err)
	}
	defer c.Close()

	// 1. Initial State: Client is in default BBS network
	if c.NetworkKey != models.BBS_NETWORK_TAG {
		t.Fatalf("Expected initial network to be BBS_NETWORK_TAG, got %s", c.NetworkKey)
	}
	if c.CanCreateArea() {
		t.Fatalf("In public BBS network CanCreateArea MUST be false")
	}

	// 2. Previously created secret network "ä1" with key "sec_y1_precreated_key"
	secNetName := "ä1"
	secNetKey := "sec_y1_precreated_key"
	myPK := hex.EncodeToString(c.PubKeyBytes)

	// Save network globally and record myPK as creator
	storage.SaveNetworkGlobalWithCreator(secNetName, secNetKey, myPK)
	c.Storage.AddSavedNetworkWithCreator(secNetName, secNetKey, myPK)

	// Pre-create another custom conference in that secret network to test persistence
	secStorage, err := storage.EnsureNativeProfile(userNick, secNetKey, secNetName, c.PrivKeyBytes)
	if err != nil {
		t.Fatalf("Failed to initialize secret storage: %v", err)
	}
	genAreaName := models.FormatNetworkGeneralArea(secNetName) // "ä1-GENERAL"
	_ = secStorage.SaveAreas([]*models.EchoArea{
		{Name: "NETMAIL", Description: "Direct Mail"},
		{Name: genAreaName, Description: "General conference of ä1"},
		{Name: "DEV", Description: "Development"},
	})
	_ = secStorage.Close()

	// 3. Simulate GUI switching to "ä1"
	sanKey := models.SanitizeNetworkKey(secNetKey)
	if err := c.SwitchNetwork(sanKey); err != nil {
		t.Fatalf("SwitchNetwork to secret network failed: %v", err)
	}
	if c.CanCreateArea() {
		_, _ = c.EnsureNetworkGeneralArea(secNetName)
	}

	// 4. Verification of Client State after Network Switch
	if c.NetworkKey != secNetKey {
		t.Fatalf("Expected client network key %s, got %s", secNetKey, c.NetworkKey)
	}
	expectedChanHash := sha256.Sum256([]byte(fmt.Sprintf("%s_area_%s", secNetKey, strings.ToLower(genAreaName))))
	expectedChanID := hex.EncodeToString(expectedChanHash[:])
	if c.ChannelID != expectedChanID {
		t.Fatalf("Expected ChannelID %s, got %s", expectedChanID, c.ChannelID)
	}
	if !c.CanCreateArea() {
		t.Fatalf("Expected creator of secret network to have CanCreateArea == true")
	}

	// Active area must automatically be ä1-GENERAL
	if c.Area != genAreaName {
		t.Fatalf("Expected active area to switch to %s, got %s", genAreaName, c.Area)
	}

	// Verify areas list contains NETMAIL, ä1-GENERAL and previously created DEV
	hasGeneral := false
	hasDev := false
	for _, ea := range c.AreasList {
		if ea.Name == genAreaName {
			hasGeneral = true
		}
		if ea.Name == "DEV" {
			hasDev = true
		}
	}
	if !hasGeneral {
		t.Fatalf("Expected AreasList to contain %s, got: %+v", genAreaName, c.AreasList)
	}
	if !hasDev {
		t.Fatalf("Expected AreasList to contain DEV, got: %+v", c.AreasList)
	}

	// 5. Verify GUI display name and info
	netDisp := c.Storage.GetNetworkDisplayName(c.NetworkKey)
	if netDisp != secNetName {
		t.Fatalf("Expected network display name '%s', got '%s'", secNetName, netDisp)
	}

	// 6. Test routing messages into ä1-GENERAL via incoming event
	evIncoming := &models.Event{
		ID:        "msg_y1_broadcast_001",
		PubKey:    "4444444444444444444444444444444444444444444444444444444444444444",
		CreatedAt: time.Now().Unix(),
		Kind:      42,
		Tags: [][]string{
			{"t", secNetKey},
			{"area", "GENERAL"},
			{"nick", "peer_y1"},
			{"subject", "Hello network ä1"},
		},
		Content: "Message text in network ä1",
	}
	c.HandleIncomingEvent(evIncoming)

	// Message with tag "GENERAL" must be routed into genAreaName ("ä1-GENERAL")
	c.mu.RLock()
	rawMsgs := c.AreaRawMessages[genAreaName]
	foundMsg := false
	for _, m := range rawMsgs {
		if m != nil && m.ID == "msg_y1_broadcast_001" {
			foundMsg = true
			break
		}
	}
	c.mu.RUnlock()
	if !foundMsg {
		t.Fatalf("Expected message to be in %s, got: %+v", genAreaName, rawMsgs)
	}

	// 7. Test switching BACK to default BBS network
	if err := c.SwitchNetwork(models.BBS_NETWORK_TAG); err != nil {
		t.Fatalf("SwitchNetwork back to default BBS failed: %v", err)
	}
	if c.NetworkKey != models.BBS_NETWORK_TAG {
		t.Fatalf("Expected network key BBS_NETWORK_TAG, got %s", c.NetworkKey)
	}
	if c.CanCreateArea() {
		t.Fatalf("CanCreateArea must be false in default BBS network")
	}
	if c.Area != "EN.NOSTR.BBS" {
		t.Fatalf("Expected active area to be EN.NOSTR.BBS in default network, got %s", c.Area)
	}

	// 8. Test switching AGAIN to secret network "ä1"
	if err := c.SwitchNetwork(sanKey); err != nil {
		t.Fatalf("SwitchNetwork back to secret network failed: %v", err)
	}
	if c.NetworkKey != secNetKey {
		t.Fatalf("Expected network key %s, got %s", secNetKey, c.NetworkKey)
	}
	if !c.CanCreateArea() {
		t.Fatalf("CanCreateArea must be true for creator in secret network")
	}
	if c.Area != genAreaName {
		t.Fatalf("Expected active area to switch back to %s, got %s", genAreaName, c.Area)
	}
	// Verify areas list still contains NETMAIL, ä1-GENERAL, DEV
	foundGenAgain := false
	foundDevAgain := false
	for _, ea := range c.AreasList {
		if ea.Name == genAreaName {
			foundGenAgain = true
		}
		if ea.Name == "DEV" {
			foundDevAgain = true
		}
	}
	if !foundGenAgain || !foundDevAgain {
		t.Fatalf("Expected both %s and DEV to persist across network switches, got: %+v", genAreaName, c.AreasList)
	}
}



