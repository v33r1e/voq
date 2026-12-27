package client

import (
	"crypto/rand"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"nostr_bbs/pkg/crypto"
	"nostr_bbs/pkg/models"
	"nostr_bbs/pkg/storage"
)

func createTestClient(t *testing.T, profileName, networkKey, nick string) (*NostrClient, func()) {
	t.Helper()
	tmpDir, err := os.MkdirTemp("", "test_dir_*")
	if err != nil {
		t.Fatalf("failed to create temp dir: %v", err)
	}

	dbPath := filepath.Join(tmpDir, "test.db")
	db, err := storage.OpenSQLiteDB(dbPath)
	if err != nil {
		_ = os.RemoveAll(tmpDir)
		t.Fatalf("failed to open sqlite db: %v", err)
	}

	ps := &storage.ProfileStorage{
		ProfileName: profileName,
		NetworkKey:  networkKey,
		DataDir:     tmpDir,
		DBPath:      dbPath,
		DB:          db,
	}

	privKeyBytes := make([]byte, 32)
	if _, err := rand.Read(privKeyBytes); err != nil {
		_ = db.Close()
		_ = os.RemoveAll(tmpDir)
		t.Fatalf("failed to read random bytes: %v", err)
	}
	pubKeyBytes, err := crypto.PubKeyGen(privKeyBytes)
	if err != nil {
		_ = db.Close()
		_ = os.RemoveAll(tmpDir)
		t.Fatalf("failed to generate pubkey: %v", err)
	}

	cli := &NostrClient{
		Storage:      ps,
		PrivKeyBytes: privKeyBytes,
		PubKeyBytes:  pubKeyBytes,
		Nickname:     nick,
		NetworkKey:   networkKey,
		Running:      true,
		RelayConns:   make(map[string]*RelayConnection),
		SeenEvents:   make(map[string]bool),
	}

	cleanup := func() {
		_ = db.Close()
		_ = os.RemoveAll(tmpDir)
	}

	return cli, cleanup
}

func TestDirectoryPublicationAndIsolation(t *testing.T) {
	// 1. Create Alice in SecretNetworkA
	alice, cleanupAlice := createTestClient(t, "alice", "SecretNetworkA", "AliceInNetA")
	defer cleanupAlice()

	// 2. Create Bob in SecretNetworkA
	bob, cleanupBob := createTestClient(t, "bob", "SecretNetworkA", "BobInNetA")
	defer cleanupBob()

	// 3. Create Eve in SecretNetworkB (foreign network)
	eve, cleanupEve := createTestClient(t, "eve", "SecretNetworkB", "EveInNetB")
	defer cleanupEve()

	capturedCh := make(chan *models.Event, 5)
	alice.OnBroadcastEvent = func(ev *models.Event) {
		capturedCh <- ev
	}

	// Alice publishes to Directory in SecretNetworkA
	ok, errMsg := alice.PublishToDirectory("AliceInNetA", "Alice bio info")
	if !ok || errMsg != "" {
		t.Fatalf("PublishToDirectory failed: %s", errMsg)
	}

	if !alice.IsSelfInDirectory() {
		t.Errorf("Alice should be in directory after publishing")
	}

	entriesAlice := alice.GetDirectoryEntries()
	if len(entriesAlice) != 1 {
		t.Fatalf("Expected 1 entry for Alice, got %d", len(entriesAlice))
	}
	if entriesAlice[0].Nick != "AliceInNetA" || !entriesAlice[0].IsSelf {
		t.Errorf("Unexpected Alice entry: %+v", entriesAlice[0])
	}

	var dirEv *models.Event
	select {
	case dirEv = <-capturedCh:
	case <-time.After(1 * time.Second):
		t.Fatalf("No event captured on broadcast")
	}
	if dirEv.Kind != models.KIND_NETWORK_DIRECTORY {
		t.Fatalf("Expected Kind %d, got %d", models.KIND_NETWORK_DIRECTORY, dirEv.Kind)
	}

	// Ensure content is encrypted and NOT plain JSON
	if dirEv.Content == "" || dirEv.Content[0] == '{' {
		t.Errorf("Content in secret network must be encrypted AES-256-GCM, got: %s", dirEv.Content)
	}

	// Bob in same network handles event
	handledBob := bob.HandleDirectoryEvent(dirEv)
	if !handledBob {
		t.Fatalf("Bob should successfully handle event in the same secret network")
	}

	entriesBob := bob.GetDirectoryEntries()
	if len(entriesBob) != 1 {
		t.Fatalf("Expected 1 entry for Bob, got %d", len(entriesBob))
	}
	if entriesBob[0].Nick != "AliceInNetA" || entriesBob[0].IsSelf {
		t.Errorf("Unexpected entry for Bob: %+v", entriesBob[0])
	}
	if entriesBob[0].PubKey != hex.EncodeToString(alice.PubKeyBytes) {
		t.Errorf("Expected Alice pubkey in Bob's directory")
	}

	// Eve in foreign network SecretNetworkB tries to handle Alice's event
	handledEve := eve.HandleDirectoryEvent(dirEv)
	if handledEve {
		t.Errorf("Eve should NOT be able to handle or decrypt event from SecretNetworkA")
	}
	entriesEve := eve.GetDirectoryEntries()
	if len(entriesEve) != 0 {
		t.Errorf("Eve directory should be empty, got %d entries", len(entriesEve))
	}

	// Alice removes herself from directory
	removeCh := make(chan *models.Event, 5)
	alice.OnBroadcastEvent = func(ev *models.Event) {
		removeCh <- ev
	}

	okRem, errRem := alice.RemoveFromDirectory()
	if !okRem || errRem != "" {
		t.Fatalf("RemoveFromDirectory failed: %s", errRem)
	}

	if alice.IsSelfInDirectory() {
		t.Errorf("Alice should NOT be in directory after removal")
	}
	if len(alice.GetDirectoryEntries()) != 0 {
		t.Errorf("Alice directory should be empty after removal")
	}

	// Bob receives Alice's removal tombstone
	var tombstoneEv *models.Event
	deadline := time.After(1 * time.Second)
	for tombstoneEv == nil {
		select {
		case ev := <-removeCh:
			if ev.Kind == models.KIND_NETWORK_DIRECTORY {
				tombstoneEv = ev
			}
		case <-deadline:
			t.Fatalf("No tombstone event found in removal events")
		}
	}

	bob.HandleDirectoryEvent(tombstoneEv)
	entriesBobAfter := bob.GetDirectoryEntries()
	if len(entriesBobAfter) != 0 {
		t.Errorf("Bob's directory should be empty after Alice removal, got %d", len(entriesBobAfter))
	}

	// Regression: a lagging relay replaying Alice's older non-deleted dirEv must NOT resurrect her
	bob.HandleDirectoryEvent(dirEv)
	if got := bob.GetDirectoryEntries(); len(got) != 0 {
		t.Errorf("Lagging relay replay of stale dirEv resurrected deleted entry: %+v", got)
	}
	alice.HandleDirectoryEvent(dirEv)
	if alice.IsSelfInDirectory() || len(alice.GetDirectoryEntries()) != 0 {
		t.Errorf("Lagging relay replay of stale dirEv resurrected Alice's own deleted entry")
	}
}

func TestDirectoryPublicBBSNetwork(t *testing.T) {
	alice, cleanupAlice := createTestClient(t, "alice", models.BBS_NETWORK_TAG, "AlicePublic")
	defer cleanupAlice()

	bob, cleanupBob := createTestClient(t, "bob", models.BBS_NETWORK_TAG, "BobPublic")
	defer cleanupBob()

	eventCh := make(chan *models.Event, 5)
	alice.OnBroadcastEvent = func(ev *models.Event) {
		eventCh <- ev
	}

	ok, errMsg := alice.PublishToDirectory("AlicePublic", "Hello BBS")
	if !ok || errMsg != "" {
		t.Fatalf("PublishToDirectory failed: %s", errMsg)
	}

	var dirEv *models.Event
	select {
	case dirEv = <-eventCh:
	case <-time.After(1 * time.Second):
		t.Fatalf("Timed out waiting for directory event broadcast")
	}

	if dirEv.Content == "" || dirEv.Content[0] != '{' {
		t.Errorf("Content in public BBS network should be plain JSON, got: %s", dirEv.Content)
	}

	handled := bob.HandleDirectoryEvent(dirEv)
	if !handled {
		t.Fatalf("Bob failed to handle public directory event")
	}

	entries := bob.GetDirectoryEntries()
	if len(entries) != 1 || entries[0].Nick != "AlicePublic" {
		t.Errorf("Unexpected entries for Bob: %+v", entries)
	}
}

func TestDirectorySubscriptionAndFetchWithSince(t *testing.T) {
	cli, cleanup := createTestClient(t, "mallory", models.BBS_NETWORK_TAG, "Mallory")
	defer cleanup()

	var sentReqs [][]interface{}
	fakeConn := &RelayConnection{
		URL:        "wss://fake.relay",
		Client:     cli,
		Running:    true,
		activeSubs: make(map[string]bool),
		sendRawFunc: func(msg interface{}) error {
			if arr, ok := msg.([]interface{}); ok {
				sentReqs = append(sentReqs, arr)
			}
			return nil
		},
	}
	cli.RelayConns["wss://fake.relay"] = fakeConn

	// 1. Test SubscribeArea (which registers directory on all connected relays)
	fakeConn.SubscribeArea("", cli.PubKeyBytes)

	foundDirSub := false
	for _, req := range sentReqs {
		if len(req) >= 3 && req[0] == "REQ" {
			subID, _ := req[1].(string)
			if strings.HasPrefix(subID, "gdir_") {
				foundDirSub = true
				filter, ok := req[2].(map[string]interface{})
				if !ok {
					t.Fatalf("Expected filter map in directory subscription")
				}
				if _, hasNet := filter["#net"]; hasNet {
					t.Errorf("NIP-01 violation: filter must not contain multi-character tag #net")
				}
				sinceVal, hasSince := filter["since"].(int64)
				if !hasSince || sinceVal <= 0 {
					t.Errorf("Directory subscription must have a valid since lookback timestamp, got %v", filter["since"])
				}
				kinds, _ := filter["kinds"].([]int)
				if len(kinds) != 1 || kinds[0] != models.KIND_NETWORK_DIRECTORY {
					t.Errorf("Expected kinds [30382], got %v", kinds)
				}
			}
		}
	}
	if !foundDirSub {
		t.Fatalf("Expected gdir_ subscription to be registered on relay")
	}

	// 2. Test FetchDirectory
	sentReqs = nil
	cli.FetchDirectory()
	foundFetchReq := false
	for _, req := range sentReqs {
		if len(req) >= 3 && req[0] == "REQ" {
			subID, _ := req[1].(string)
			if strings.HasPrefix(subID, "gdir_fetch_") {
				foundFetchReq = true
				filter, ok := req[2].(map[string]interface{})
				if !ok {
					t.Fatalf("Expected filter map in FetchDirectory")
				}
				if _, hasNet := filter["#net"]; hasNet {
					t.Errorf("NIP-01 violation: FetchDirectory must not contain #net")
				}
				sinceVal, hasSince := filter["since"].(int64)
				if !hasSince || sinceVal <= 0 {
					t.Errorf("FetchDirectory must include a valid since timestamp, got %v", filter["since"])
				}
			}
		}
	}
	if !foundFetchReq {
		t.Fatalf("Expected FetchDirectory to send REQ to connected relay")
	}
}

func TestDirectoryReplaceableEventNotDeduplicatedBySeenEvents(t *testing.T) {
	alice, cleanupAlice := createTestClient(t, "alice", models.BBS_NETWORK_TAG, "Alice")
	defer cleanupAlice()

	bob, cleanupBob := createTestClient(t, "bob", models.BBS_NETWORK_TAG, "Bob")
	defer cleanupBob()

	eventCh := make(chan *models.Event, 10)
	alice.OnBroadcastEvent = func(ev *models.Event) {
		eventCh <- ev
	}

	// 1. Alice publishes to directory
	ok, msg := alice.PublishToDirectory("Alice", "Hello from Alice")
	if !ok || msg != "" {
		t.Fatalf("PublishToDirectory failed: %s", msg)
	}

	var ev *models.Event
	select {
	case ev = <-eventCh:
	case <-time.After(2 * time.Second):
		t.Fatalf("Timed out waiting for directory event from Alice")
	}

	// 2. Bob handles event
	bob.HandleIncomingEvent(ev)

	// Check Bob's directory was updated
	entries := bob.GetDirectoryEntries()
	if len(entries) != 1 || entries[0].Nick != "Alice" {
		t.Fatalf("Expected 1 directory entry for Alice, got %v", entries)
	}

	// Verify that Kind 30382 was NOT placed into persistent SeenEvents
	bob.mu.RLock()
	seenInMemory := bob.SeenEvents[ev.ID]
	bob.mu.RUnlock()
	if seenInMemory {
		t.Errorf("Replaceable state event (Kind 30382) must not be stored in in-memory SeenEvents map")
	}

	persistedSeen := bob.Storage.LoadSeenEvents(100)
	if persistedSeen[ev.ID] {
		t.Errorf("Replaceable state event (Kind 30382) must not be persisted into SQLite seen_events table")
	}

	// 3. Alice publishes an update
	ok, msg = alice.PublishToDirectory("Alice Updated", "Updated bio")
	if !ok || msg != "" {
		t.Fatalf("PublishToDirectory failed: %s", msg)
	}

	var ev2 *models.Event
	select {
	case ev2 = <-eventCh:
	case <-time.After(2 * time.Second):
		t.Fatalf("Timed out waiting for updated directory event from Alice")
	}

	// Bob receives update
	bob.HandleIncomingEvent(ev2)

	entriesUpdated := bob.GetDirectoryEntries()
	if len(entriesUpdated) != 1 || entriesUpdated[0].Nick != "Alice Updated" {
		t.Fatalf("Expected directory to be updated to Alice Updated, got %v", entriesUpdated)
	}
}

func TestDirectoryFetchFullLookbackAndFutureWatermarkGuard(t *testing.T) {
	cli, cleanup := createTestClient(t, "dir_guard", models.BBS_NETWORK_TAG, "DirGuard")
	defer cleanup()

	// 1. Future-skewed watermark (e.g. VM clock was +3h ahead) must be ignored by GetDirectorySyncTimestamp.
	futureTS := time.Now().Unix() + 3*3600
	cli.AdvanceDirectorySyncTimestamp(models.BBS_NETWORK_TAG, futureTS)
	if got := cli.GetDirectorySyncTimestamp(models.BBS_NETWORK_TAG); got != 0 {
		t.Fatalf("expected future-skewed dirSyncTS to be clamped to 0, got %d", got)
	}

	// 2. Even when a valid recent watermark exists, on-demand FetchDirectory must query ALL connected relays
	// with the full 180-day lookback so older contacts on other relays are discovered.
	cli.AdvanceDirectorySyncTimestamp(models.BBS_NETWORK_TAG, time.Now().Unix()-30)

	var reqsR1, reqsR2 [][]interface{}
	r1 := &RelayConnection{
		URL:        "wss://relay1.test",
		Client:     cli,
		Running:    true,
		activeSubs: make(map[string]bool),
		sendRawFunc: func(msg interface{}) error {
			if arr, ok := msg.([]interface{}); ok {
				reqsR1 = append(reqsR1, arr)
			}
			return nil
		},
	}
	r2 := &RelayConnection{
		URL:        "wss://relay2.test",
		Client:     cli,
		Running:    true,
		activeSubs: make(map[string]bool),
		sendRawFunc: func(msg interface{}) error {
			if arr, ok := msg.([]interface{}); ok {
				reqsR2 = append(reqsR2, arr)
			}
			return nil
		},
	}
	cli.RelayConns[r1.URL] = r1
	cli.RelayConns[r2.URL] = r2

	cli.FetchDirectory()

	if len(reqsR1) == 0 || len(reqsR2) == 0 {
		t.Fatalf("expected FetchDirectory to query all connected relays, got r1=%d r2=%d", len(reqsR1), len(reqsR2))
	}
	filter, _ := reqsR1[0][2].(map[string]interface{})
	sinceVal, _ := filter["since"].(int64)
	expectedMaxSince := time.Now().Unix() - (179 * 86400)
	if sinceVal > expectedMaxSince {
		t.Fatalf("expected FetchDirectory to use ~180d lookback, got since=%d (too recent)", sinceVal)
	}
}

func TestDirectoryRoundRobinBatchPolling(t *testing.T) {
	cli, cleanup := createTestClient(t, "dir_rr", models.BBS_NETWORK_TAG, "DirRR")
	defer cleanup()

	urls := []string{
		"wss://relay1.test",
		"wss://relay2.test",
		"wss://relay3.test",
		"wss://relay4.test",
		"wss://relay5.test",
	}
	hitCount := make(map[string]int, len(urls))
	for _, u := range urls {
		relayURL := u
		cli.RelayConns[relayURL] = &RelayConnection{
			URL:        relayURL,
			Client:     cli,
			Running:    true,
			activeSubs: make(map[string]bool),
			sendRawFunc: func(msg interface{}) error {
				if arr, ok := msg.([]interface{}); ok && len(arr) >= 2 && arr[0] == "REQ" {
					hitCount[relayURL]++
				}
				return nil
			},
		}
	}

	b1 := cli.PollNextDirectoryBatch(2)
	if len(b1) != 2 || b1[0] != "wss://relay1.test" || b1[1] != "wss://relay2.test" {
		t.Fatalf("batch 1 expected [relay1, relay2], got %v", b1)
	}
	b2 := cli.PollNextDirectoryBatch(2)
	if len(b2) != 2 || b2[0] != "wss://relay3.test" || b2[1] != "wss://relay4.test" {
		t.Fatalf("batch 2 expected [relay3, relay4], got %v", b2)
	}
	b3 := cli.PollNextDirectoryBatch(2)
	if len(b3) != 2 || b3[0] != "wss://relay5.test" || b3[1] != "wss://relay1.test" {
		t.Fatalf("batch 3 expected [relay5, relay1], got %v", b3)
	}

	// Verify every relay was hit at least once across 3 batches, and never all 5 in a single batch
	for _, u := range urls {
		if hitCount[u] == 0 {
			t.Fatalf("expected relay %s to be queried across 3 round-robin batches, hits=%v", u, hitCount)
		}
	}
	if hitCount["wss://relay1.test"] != 2 || hitCount["wss://relay2.test"] != 1 || hitCount["wss://relay5.test"] != 1 {
		t.Fatalf("unexpected hit distribution across 3 batches of 2: %v", hitCount)
	}
}
