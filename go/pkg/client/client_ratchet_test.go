package client

import (
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"nostr_bbs/pkg/crypto"
	"nostr_bbs/pkg/crypto/ratchet"
	"nostr_bbs/pkg/models"
	"nostr_bbs/pkg/storage"
	"strings"
)

type testClientPair struct {
	alice        *NostrClient
	bob          *NostrClient
	alicePriv    []byte
	alicePub     []byte
	alicePK      string
	bobPriv      []byte
	bobPub       []byte
	bobPK        string
	aliceStorage *storage.ProfileStorage
	bobStorage   *storage.ProfileStorage
	aliceDir     string
	bobDir       string
}

func setupTestPair(t *testing.T, enablePQC bool) *testClientPair {
	t.Helper()

	now := time.Now().UnixNano()
	aliceDir := filepath.Join(os.TempDir(), fmt.Sprintf("ratchet_alice_%d", now))
	bobDir := filepath.Join(os.TempDir(), fmt.Sprintf("ratchet_bob_%d", now))
	_ = os.MkdirAll(aliceDir, 0700)
	_ = os.MkdirAll(bobDir, 0700)

	alicePriv, _ := hex.DecodeString("1111111111111111111111111111111111111111111111111111111111111111")
	alicePub, _ := crypto.PubKeyGen(alicePriv)
	alicePK := hex.EncodeToString(alicePub)

	bobPriv, _ := hex.DecodeString("2222222222222222222222222222222222222222222222222222222222222222")
	bobPub, _ := crypto.PubKeyGen(bobPriv)
	bobPK := hex.EncodeToString(bobPub)

	aliceProf := fmt.Sprintf("prof_alice_%d", now)
	bobProf := fmt.Sprintf("prof_bob_%d", now)
	tempNet := fmt.Sprintf("net_ratchet_%d", now)

	aliceStorage, err := storage.NewProfileStorageWithNetwork(aliceProf, tempNet)
	if err != nil {
		t.Fatalf("failed to init alice storage: %v", err)
	}
	bobStorage, err := storage.NewProfileStorageWithNetwork(bobProf, tempNet)
	if err != nil {
		t.Fatalf("failed to init bob storage: %v", err)
	}

	// Add each other to address book / contacts so DM authorization passes
	aliceStorage.Peers["Bob"] = models.Peer{
		Nick:   "Bob",
		PubKey: bobPK,
		Source: "contact",
	}
	bobStorage.Peers["Alice"] = models.Peer{
		Nick:   "Alice",
		PubKey: alicePK,
		Source: "contact",
	}

	alice := &NostrClient{
		Running:            true,
		Nickname:           "Alice",
		PubKeyBytes:        alicePub,
		PrivKeyBytes:       alicePriv,
		NetworkKey:         models.BBS_NETWORK_TAG,
		Storage:            aliceStorage,
		AreaRawMessages:    make(map[string][]*models.Message),
		AreaThreads:        make(map[string][]*models.MessageThread),
		AreaThreadsMap:     make(map[string]map[string]*models.MessageThread),
		OnlinePeers:        make(map[string]time.Time),
		DiscoveredBBSUsers: make(map[string]models.Peer),
		AuthorNicks:        map[string]string{bobPK: "Bob"},
		ChatThreads:        make(map[string][]*models.Message),
		SeenEvents:         make(map[string]bool),
		StartTimestamp:     time.Now().Unix(),
		GiftWrapMode:       true,
		RatchetMgr:         ratchet.NewManager(),
		peerPQEncKeys:       make(map[string][]byte),
		outboxPendingEvents: make(map[string]*models.Event),
		outboxEventToMsgID:  make(map[string]string),
		outboxWakeChan:      make(chan struct{}, 1),
		confirmChans:        make(map[string][]chan struct{}),
	}

	bob := &NostrClient{
		Running:            true,
		Nickname:           "Bob",
		PubKeyBytes:        bobPub,
		PrivKeyBytes:       bobPriv,
		NetworkKey:         models.BBS_NETWORK_TAG,
		Storage:            bobStorage,
		AreaRawMessages:    make(map[string][]*models.Message),
		AreaThreads:        make(map[string][]*models.MessageThread),
		AreaThreadsMap:     make(map[string]map[string]*models.MessageThread),
		OnlinePeers:        make(map[string]time.Time),
		DiscoveredBBSUsers: make(map[string]models.Peer),
		AuthorNicks:        map[string]string{alicePK: "Alice"},
		ChatThreads:        make(map[string][]*models.Message),
		SeenEvents:         make(map[string]bool),
		StartTimestamp:     time.Now().Unix(),
		GiftWrapMode:       true,
		RatchetMgr:         ratchet.NewManager(),
		peerPQEncKeys:       make(map[string][]byte),
		outboxPendingEvents: make(map[string]*models.Event),
		outboxEventToMsgID:  make(map[string]string),
		outboxWakeChan:      make(chan struct{}, 1),
		confirmChans:        make(map[string][]chan struct{}),
	}

	// Bind storage persistence
	alice.RatchetMgr.SetStorageCallbacks(
		func(peerPK string, stateJSON string) error {
			return aliceStorage.SaveRatchetSession(peerPK, stateJSON)
		},
		func(peerPK string) (string, error) {
			return aliceStorage.LoadRatchetSession(peerPK)
		},
	)

	bob.RatchetMgr.SetStorageCallbacks(
		func(peerPK string, stateJSON string) error {
			return bobStorage.SaveRatchetSession(peerPK, stateJSON)
		},
		func(peerPK string) (string, error) {
			return bobStorage.LoadRatchetSession(peerPK)
		},
	)

	if enablePQC {
		aDecap, aEncapBytes, err := crypto.GeneratePQKeyPair()
		if err != nil {
			t.Fatalf("failed to generate alice PQC keys: %v", err)
		}
		alice.PQDecapKey = aDecap
		alice.PQEncKeyBytes = aEncapBytes

		bDecap, bEncapBytes, err := crypto.GeneratePQKeyPair()
		if err != nil {
			t.Fatalf("failed to generate bob PQC keys: %v", err)
		}
		bob.PQDecapKey = bDecap
		bob.PQEncKeyBytes = bEncapBytes

		// Pre-populate mutual PQC public keys
		alice.SetPeerPQKey(bobPK, bEncapBytes)
		bob.SetPeerPQKey(alicePK, aEncapBytes)
	}

	return &testClientPair{
		alice:        alice,
		bob:          bob,
		alicePriv:    alicePriv,
		alicePub:     alicePub,
		alicePK:      alicePK,
		bobPriv:      bobPriv,
		bobPub:       bobPub,
		bobPK:        bobPK,
		aliceStorage: aliceStorage,
		bobStorage:   bobStorage,
		aliceDir:     aliceDir,
		bobDir:       bobDir,
	}
}

func (p *testClientPair) cleanup() {
	if p.aliceStorage != nil {
		p.aliceStorage.Close()
	}
	if p.bobStorage != nil {
		p.bobStorage.Close()
	}
	_ = os.RemoveAll(p.aliceDir)
	_ = os.RemoveAll(p.bobDir)
}

func TestClient_DoubleRatchet_HandshakeAndUpgrade(t *testing.T) {
	pair := setupTestPair(t, false)
	defer pair.cleanup()

	aliceToBob := make(chan *models.Event, 10)
	bobToAlice := make(chan *models.Event, 10)

	// Intercept broadcasts to simulate relay delivery
	pair.alice.OnBroadcastEvent = func(ev *models.Event) {
		if ev.Kind == models.KIND_GIFT_WRAP {
			aliceToBob <- ev
		}
	}

	pair.bob.OnBroadcastEvent = func(ev *models.Event) {
		if ev.Kind == models.KIND_GIFT_WRAP {
			bobToAlice <- ev
		}
	}

	// Turn 1: Alice sends initial message to Bob.
	// Since Alice has no prior session or capability confirmed, this message is sent as
	// standard NIP-59 Gift Wrap with ["caps", "ratchet_v1"] in rumor tags.
	ok, msg := pair.alice.PostMessage("Bob", "", "Hello Bob, starting secure chat!", true, "", "")
	if !ok {
		t.Fatalf("Alice PostMessage failed: %s", msg)
	}

	select {
	case ev := <-aliceToBob:
		pair.bob.HandleIncomingEvent(ev)
	case <-time.After(time.Second):
		t.Fatalf("timeout waiting for Alice's initial broadcast")
	}

	// Verify Bob processed Alice's message
	pair.bob.mu.RLock()
	bobMsgs := pair.bob.ChatThreads[pair.alicePK]
	pair.bob.mu.RUnlock()
	if len(bobMsgs) == 0 {
		t.Fatalf("Bob did not receive Alice's initial message")
	}
	var aliceInitMsg *models.Message
	for _, m := range bobMsgs {
		if m.Body == "Hello Bob, starting secure chat!" {
			aliceInitMsg = m
			break
		}
	}
	if aliceInitMsg == nil {
		t.Fatalf("Bob did not find Alice's initial message")
	}

	// Verify Bob discovered Alice's ratchet_v1 capability
	if !pair.bob.RatchetMgr.IsPeerSupported(pair.alicePK) {
		t.Fatalf("Bob should have marked Alice as supporting ratchet_v1")
	}

	// Turn 2: Bob replies to Alice.
	// Since Bob now knows Alice supports ratchet_v1, Bob's reply upgrades immediately to Double Ratchet!
	ok, msg = pair.bob.PostMessage("Alice", "", "Hi Alice, Double Ratchet activated!", true, "", "")
	if !ok {
		t.Fatalf("Bob PostMessage failed: %s", msg)
	}

	select {
	case ev := <-bobToAlice:
		pair.alice.HandleIncomingEvent(ev)
	case <-time.After(time.Second):
		t.Fatalf("timeout waiting for Bob's reply broadcast")
	}

	// Verify Alice processed Bob's reply
	pair.alice.mu.RLock()
	aliceMsgs := pair.alice.ChatThreads[pair.bobPK]
	pair.alice.mu.RUnlock()

	var bobReplyMsg *models.Message
	for _, m := range aliceMsgs {
		if m.Body == "Hi Alice, Double Ratchet activated!" {
			bobReplyMsg = m
			break
		}
	}
	if bobReplyMsg == nil {
		t.Fatalf("Alice did not receive Bob's reply")
	}

	// Verify Alice's message has the PFS badge
	badge := models.DetermineSecurityBadge(bobReplyMsg)
	if badge != "🔄 PFS" {
		t.Errorf("Expected badge '🔄 PFS', got '%s'", badge)
	}

	// Verify Alice now also has an active ratchet session with Bob
	if !pair.alice.RatchetMgr.HasActiveSession(pair.bobPK) {
		t.Fatalf("Alice should have an active ratchet session with Bob")
	}
	if !pair.bob.RatchetMgr.HasActiveSession(pair.alicePK) {
		t.Fatalf("Bob should have an active ratchet session with Alice")
	}

	// Turn 3: Alice sends a follow-up message using Double Ratchet
	ok, msg = pair.alice.PostMessage("Bob", "", "Ratchet confirmed! Forward secrecy active.", true, "", "")
	if !ok {
		t.Fatalf("Alice follow-up PostMessage failed: %s", msg)
	}

	select {
	case ev := <-aliceToBob:
		pair.bob.HandleIncomingEvent(ev)
	case <-time.After(time.Second):
		t.Fatalf("timeout waiting for Alice's follow-up broadcast")
	}

	pair.bob.mu.RLock()
	bobMsgs = pair.bob.ChatThreads[pair.alicePK]
	pair.bob.mu.RUnlock()

	var aliceFollowUp *models.Message
	for _, m := range bobMsgs {
		if m.Body == "Ratchet confirmed! Forward secrecy active." {
			aliceFollowUp = m
			break
		}
	}
	if aliceFollowUp == nil {
		t.Fatalf("Bob did not find Alice's follow-up message")
	}
	bobBadge := models.DetermineSecurityBadge(aliceFollowUp)
	if bobBadge != "🔄 PFS" {
		t.Errorf("Expected Bob's message badge '🔄 PFS', got '%s'", bobBadge)
	}
}

func TestClient_DoubleRatchet_OutOfOrderRelayDelivery(t *testing.T) {
	pair := setupTestPair(t, false)
	defer pair.cleanup()

	// Initial handshake so both peers have active ratchet sessions
	pair.bob.RatchetMgr.MarkPeerSupported(pair.alicePK, true)
	pair.alice.RatchetMgr.MarkPeerSupported(pair.bobPK, true)

	var interceptedEvents []*models.Event
	var mu sync.Mutex

	pair.alice.OnBroadcastEvent = func(ev *models.Event) {
		mu.Lock()
		defer mu.Unlock()
		if ev.Kind == models.KIND_GIFT_WRAP {
			interceptedEvents = append(interceptedEvents, ev)
		}
	}

	// Alice sends Msg 0, Msg 1, Msg 2
	for i := 0; i < 3; i++ {
		text := fmt.Sprintf("Alice message sequence #%d", i)
		ok, msg := pair.alice.PostMessage("Bob", "", text, true, "", "")
		if !ok {
			t.Fatalf("Failed to post message #%d: %s", i, msg)
		}
	}

	mu.Lock()
	if len(interceptedEvents) != 3 {
		t.Fatalf("Expected 3 intercepted events, got %d", len(interceptedEvents))
	}
	ev0 := interceptedEvents[0]
	ev1 := interceptedEvents[1]
	ev2 := interceptedEvents[2]
	mu.Unlock()

	// Simulate relays delivering Msg 2 FIRST, then Msg 0, then Msg 1
	pair.bob.HandleIncomingEvent(ev2)
	pair.bob.HandleIncomingEvent(ev0)
	pair.bob.HandleIncomingEvent(ev1)

	pair.bob.mu.RLock()
	bobMsgs := pair.bob.ChatThreads[pair.alicePK]
	pair.bob.mu.RUnlock()

	if len(bobMsgs) != 3 {
		t.Fatalf("Bob should have successfully decrypted all 3 out-of-order messages, got %d", len(bobMsgs))
	}

	// Verify all 3 plaintexts were recovered without any decryption failure
	receivedBodies := make(map[string]bool)
	for _, m := range bobMsgs {
		receivedBodies[m.Body] = true
	}

	for i := 0; i < 3; i++ {
		expected := fmt.Sprintf("Alice message sequence #%d", i)
		if !receivedBodies[expected] {
			t.Errorf("Missing decrypted message: %s", expected)
		}
	}
}

func TestClient_DoubleRatchet_PostQuantumHybrid(t *testing.T) {
	pair := setupTestPair(t, true) // enablePQC = true
	defer pair.cleanup()

	aliceToBob := make(chan *models.Event, 10)
	bobToAlice := make(chan *models.Event, 10)

	pair.alice.OnBroadcastEvent = func(ev *models.Event) {
		if ev.Kind == models.KIND_GIFT_WRAP {
			aliceToBob <- ev
		}
	}
	pair.bob.OnBroadcastEvent = func(ev *models.Event) {
		if ev.Kind == models.KIND_GIFT_WRAP {
			bobToAlice <- ev
		}
	}

	// Pre-mark ratchet capability
	pair.alice.RatchetMgr.MarkPeerSupported(pair.bobPK, true)
	pair.bob.RatchetMgr.MarkPeerSupported(pair.alicePK, true)

	// Alice sends message to Bob with PQ hybrid ratchet
	ok, msg := pair.alice.PostMessage("Bob", "", "Quantum-resistant message with ML-KEM-768!", true, "", "")
	if !ok {
		t.Fatalf("Alice post failed: %s", msg)
	}

	select {
	case ev := <-aliceToBob:
		pair.bob.HandleIncomingEvent(ev)
	case <-time.After(time.Second):
		t.Fatalf("timeout waiting for Alice's broadcast")
	}

	pair.bob.mu.RLock()
	bobMsgs := pair.bob.ChatThreads[pair.alicePK]
	pair.bob.mu.RUnlock()

	if len(bobMsgs) == 0 {
		t.Fatalf("Bob did not receive PQ ratchet message")
	}
	lastBobMsg := bobMsgs[len(bobMsgs)-1]
	if lastBobMsg.Body != "Quantum-resistant message with ML-KEM-768!" {
		t.Errorf("Unexpected body: %s", lastBobMsg.Body)
	}

	// Verify post-quantum badge: "🔄 ⚛️ PFS"
	badge := models.DetermineSecurityBadge(lastBobMsg)
	if badge != "🔄 ⚛️ PFS" {
		t.Errorf("Expected badge '🔄 ⚛️ PFS', got '%s'", badge)
	}

	// Bob replies to Alice
	ok, msg = pair.bob.PostMessage("Alice", "", "PQ reply received and ratified!", true, "", "")
	if !ok {
		t.Fatalf("Bob reply failed: %s", msg)
	}

	select {
	case ev := <-bobToAlice:
		pair.alice.HandleIncomingEvent(ev)
	case <-time.After(time.Second):
		t.Fatalf("timeout waiting for Bob's broadcast")
	}

	pair.alice.mu.RLock()
	aliceMsgs := pair.alice.ChatThreads[pair.bobPK]
	t.Logf("Alice has %d messages in thread with Bob", len(aliceMsgs))
	for idx, m := range aliceMsgs {
		t.Logf("  [%d] From=%s Body=%s Tags=%v", idx, m.From, m.Body, m.Tags)
	}
	pair.alice.mu.RUnlock()

	var bobReplyMsg *models.Message
	for _, m := range aliceMsgs {
		if m.From == "Bob" || m.Body == "PQ reply received and ratified!" {
			bobReplyMsg = m
			break
		}
	}
	if bobReplyMsg == nil {
		t.Fatalf("Alice did not receive Bob's reply")
	}
	if bobReplyMsg.Body != "PQ reply received and ratified!" {
		t.Errorf("Unexpected body: %s", bobReplyMsg.Body)
	}
	aliceBadge := models.DetermineSecurityBadge(bobReplyMsg)
	if aliceBadge != "🔄 ⚛️ PFS" {
		t.Errorf("Expected Alice badge '🔄 ⚛️ PFS', got '%s'", aliceBadge)
	}
}

func TestClient_DoubleRatchet_PersistenceReboot(t *testing.T) {
	pair := setupTestPair(t, false)
	defer pair.cleanup()

	pair.alice.RatchetMgr.MarkPeerSupported(pair.bobPK, true)
	pair.bob.RatchetMgr.MarkPeerSupported(pair.alicePK, true)

	aliceToBob := make(chan *models.Event, 10)
	bobToAlice := make(chan *models.Event, 10)

	pair.alice.OnBroadcastEvent = func(ev *models.Event) {
		if ev.Kind == models.KIND_GIFT_WRAP {
			aliceToBob <- ev
		}
	}

	// 1. Initial exchange
	ok, _ := pair.alice.PostMessage("Bob", "", "Session init message", true, "", "")
	if !ok {
		t.Fatalf("PostMessage failed")
	}

	select {
	case ev := <-aliceToBob:
		pair.bob.HandleIncomingEvent(ev)
	case <-time.After(time.Second):
		t.Fatalf("timeout waiting for Alice's broadcast")
	}

	// Verify session was persisted in Alice's and Bob's SQLite DB
	aliceSaved, err := pair.aliceStorage.LoadRatchetSession(pair.bobPK)
	if err != nil || aliceSaved == "" {
		t.Fatalf("Alice ratchet session was not saved to SQLite: %v", err)
	}
	bobSaved, err := pair.bobStorage.LoadRatchetSession(pair.alicePK)
	if err != nil || bobSaved == "" {
		t.Fatalf("Bob ratchet session was not saved to SQLite: %v", err)
	}

	// 2. Simulate complete restart: create fresh managers with same storage
	newAliceMgr := ratchet.NewManager()
	newAliceMgr.SetStorageCallbacks(
		func(peerPK string, stateJSON string) error {
			return pair.aliceStorage.SaveRatchetSession(peerPK, stateJSON)
		},
		func(peerPK string) (string, error) {
			return pair.aliceStorage.LoadRatchetSession(peerPK)
		},
	)
	pair.alice.RatchetMgr = newAliceMgr

	newBobMgr := ratchet.NewManager()
	newBobMgr.SetStorageCallbacks(
		func(peerPK string, stateJSON string) error {
			return pair.bobStorage.SaveRatchetSession(peerPK, stateJSON)
		},
		func(peerPK string) (string, error) {
			return pair.bobStorage.LoadRatchetSession(peerPK)
		},
	)
	pair.bob.RatchetMgr = newBobMgr

	// 3. Bob sends message to Alice using the restored session
	pair.bob.OnBroadcastEvent = func(ev *models.Event) {
		if ev.Kind == models.KIND_GIFT_WRAP {
			bobToAlice <- ev
		}
	}

	ok, msg := pair.bob.PostMessage("Alice", "", "Restored session message across reboot!", true, "", "")
	if !ok {
		t.Fatalf("Bob post failed after reboot: %s", msg)
	}

	select {
	case ev := <-bobToAlice:
		pair.alice.HandleIncomingEvent(ev)
	case <-time.After(time.Second):
		t.Fatalf("timeout waiting for Bob's broadcast after reboot")
	}

	pair.alice.mu.RLock()
	aliceMsgs := pair.alice.ChatThreads[pair.bobPK]
	pair.alice.mu.RUnlock()

	found := false
	for _, m := range aliceMsgs {
		if m.Body == "Restored session message across reboot!" {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("Alice failed to decrypt message using session restored from SQLite")
	}
}

func TestClient_DoubleRatchet_BackwardCompatibilityWithLegacyClient(t *testing.T) {
	pair := setupTestPair(t, false)
	defer pair.cleanup()

	// Bob is a LEGACY client: no RatchetMgr initialized (nil)
	pair.bob.RatchetMgr = nil

	aliceToBob := make(chan *models.Event, 10)
	bobToAlice := make(chan *models.Event, 10)

	pair.alice.OnBroadcastEvent = func(ev *models.Event) {
		if ev.Kind == models.KIND_GIFT_WRAP {
			aliceToBob <- ev
		}
	}
	pair.bob.OnBroadcastEvent = func(ev *models.Event) {
		if ev.Kind == models.KIND_GIFT_WRAP {
			bobToAlice <- ev
		}
	}

	// Alice sends message to legacy Bob.
	// Since Bob has not confirmed ratchet support, Alice sends standard NIP-59 GiftWrap.
	ok, msg := pair.alice.PostMessage("Bob", "", "Hello legacy Bob!", true, "", "")
	if !ok {
		t.Fatalf("Alice post failed: %s", msg)
	}

	select {
	case ev := <-aliceToBob:
		pair.bob.HandleIncomingEvent(ev)
	case <-time.After(time.Second):
		t.Fatalf("timeout waiting for Alice's broadcast to legacy Bob")
	}

	// Legacy Bob unrolls GiftWrap and sees plaintext
	pair.bob.mu.RLock()
	bobMsgs := pair.bob.ChatThreads[pair.alicePK]
	pair.bob.mu.RUnlock()

	if len(bobMsgs) == 0 {
		t.Fatalf("Legacy Bob did not receive Alice's message")
	}
	var legacyReceivedMsg *models.Message
	for _, m := range bobMsgs {
		if m.Body == "Hello legacy Bob!" {
			legacyReceivedMsg = m
			break
		}
	}
	if legacyReceivedMsg == nil {
		t.Fatalf("Legacy Bob did not find Alice's message")
	}

	// Legacy Bob replies using standard NIP-59
	ok, msg = pair.bob.PostMessage("Alice", "", "Hello modern Alice, I am legacy!", true, "", "")
	if !ok {
		t.Fatalf("Legacy Bob post failed: %s", msg)
	}

	select {
	case ev := <-bobToAlice:
		pair.alice.HandleIncomingEvent(ev)
	case <-time.After(time.Second):
		t.Fatalf("timeout waiting for legacy Bob's reply")
	}

	pair.alice.mu.RLock()
	aliceMsgs := pair.alice.ChatThreads[pair.bobPK]
	pair.alice.mu.RUnlock()

	var aliceFromLegacyMsg *models.Message
	for _, m := range aliceMsgs {
		if m.Body == "Hello modern Alice, I am legacy!" {
			aliceFromLegacyMsg = m
			break
		}
	}
	if aliceFromLegacyMsg == nil {
		t.Fatalf("Alice did not receive legacy Bob's reply")
	}

	// Verify Alice displays standard Wrap badge, not PFS
	badge := models.DetermineSecurityBadge(aliceFromLegacyMsg)
	if badge != "🛡️ Wrap" {
		t.Errorf("Expected badge '🛡️ Wrap' for legacy peer, got '%s'", badge)
	}
}

func TestClient_DoubleRatchet_AutoRecoveryAndManualReset(t *testing.T) {
	pair := setupTestPair(t, false)
	defer pair.cleanup()

	aliceToBob := make(chan *models.Event, 20)
	bobToAlice := make(chan *models.Event, 20)

	pair.alice.OnBroadcastEvent = func(ev *models.Event) {
		aliceToBob <- ev
	}
	pair.bob.OnBroadcastEvent = func(ev *models.Event) {
		bobToAlice <- ev
	}

	// Pre-mark capability so both use Double Ratchet from message 1 without legacy unratcheted Kind 4 fallback
	pair.alice.RatchetMgr.MarkPeerSupported(pair.bobPK, true)
	pair.bob.RatchetMgr.MarkPeerSupported(pair.alicePK, true)

	// 1. Initial exchange to establish active ratchet session
	ok, msg := pair.alice.PostMessage("Bob", "", "First message from Alice", true, "", "")
	if !ok {
		t.Fatalf("Alice post failed: %s", msg)
	}
	select {
	case ev := <-aliceToBob:
		pair.bob.HandleIncomingEvent(ev)
	case <-time.After(time.Second):
		t.Fatalf("timeout waiting for Alice's first event")
	}

	ok, msg = pair.bob.PostMessage("Alice", "", "First reply from Bob", true, "", "")
	if !ok {
		t.Fatalf("Bob post failed: %s", msg)
	}
	select {
	case ev := <-bobToAlice:
		pair.alice.HandleIncomingEvent(ev)
	case <-time.After(time.Second):
		t.Fatalf("timeout waiting for Bob's first event")
	}

	if !pair.alice.RatchetMgr.HasActiveSession(pair.bobPK) || !pair.bob.RatchetMgr.HasActiveSession(pair.alicePK) {
		t.Fatalf("Expected active sessions on both peers")
	}

	// 2. Simulate Bob's session being wiped (e.g. mobile app reinstalled or local DB cleared)
	pair.bob.RatchetMgr.DeleteSession(pair.alicePK)
	if pair.bob.Storage != nil {
		_ = pair.bob.Storage.DeleteRatchetSession(pair.alicePK)
	}

	// 3. Alice sends a message (Alice's ratchet advances N > 0, which Bob cannot decrypt)
	ok, msg = pair.alice.PostMessage("Bob", "", "Message Alice sent while Bob desynced", true, "", "")
	if !ok {
		t.Fatalf("Alice post failed: %s", msg)
	}

	// Bob receives Alice's message, decryption fails authentication, Bob triggers ratchet_reset signal
	select {
	case ev := <-aliceToBob:
		pair.bob.HandleIncomingEvent(ev)
	case <-time.After(time.Second):
		t.Fatalf("timeout waiting for Alice's event")
	}

	// Bob sent ratchet_reset signal to Alice (gift wrap or ephemeral 20004)
	select {
	case resetEv := <-bobToAlice:
		pair.alice.HandleIncomingEvent(resetEv)
	case <-time.After(2 * time.Second):
		t.Fatalf("timeout waiting for Bob's reset signal to Alice")
	}

	// 4. Verify Alice's session was automatically cleared upon receiving reset signal
	if pair.alice.RatchetMgr.HasActiveSession(pair.bobPK) {
		t.Fatalf("Expected Alice's session to be cleared by reset signal")
	}

	// 5. Alice sends the next message: clean handshake should occur automatically!
	ok, msg = pair.alice.PostMessage("Bob", "", "Recovered Hello!", true, "", "")
	if !ok {
		t.Fatalf("Alice post recovered message failed: %s", msg)
	}
	select {
	case ev := <-aliceToBob:
		pair.bob.HandleIncomingEvent(ev)
	case <-time.After(time.Second):
		t.Fatalf("timeout waiting for Alice's recovered event")
	}

	// Verify Bob successfully decrypted the recovered message
	pair.bob.mu.RLock()
	bobMsgs := pair.bob.ChatThreads[pair.alicePK]
	pair.bob.mu.RUnlock()

	foundRecovered := false
	for _, m := range bobMsgs {
		if m.Body == "Recovered Hello!" {
			foundRecovered = true
			break
		}
	}
	if !foundRecovered {
		t.Fatalf("Bob failed to decrypt recovered message from Alice")
	}

	// 6. Test manual /reset command
	ok, msg = pair.bob.PostMessage("Alice", "", "/reset", true, "", "")
	if !ok {
		t.Fatalf("Bob /reset failed: %s", msg)
	}
	if !strings.Contains(msg, "reset") {
		t.Errorf("Unexpected /reset response: %s", msg)
	}
}

func TestClient_DoubleRatchet_PQCReverseOrderAndStaleReset(t *testing.T) {
	pair := setupTestPair(t, true)
	defer pair.cleanup()

	aliceToBob := make(chan *models.Event, 20)
	pair.alice.OnBroadcastEvent = func(ev *models.Event) {
		aliceToBob <- ev
	}

	// Pre-share PQ keys and ratchet capability (simulating Mobile -> Desktop where both know each other's pq_ek)
	pair.alice.SetPeerPQKey(pair.bobPK, pair.bob.PQEncKeyBytes)
	pair.bob.SetPeerPQKey(pair.alicePK, pair.alice.PQEncKeyBytes)
	pair.alice.RatchetMgr.MarkPeerSupported(pair.bobPK, true)
	pair.bob.RatchetMgr.MarkPeerSupported(pair.alicePK, true)

	// 1. Alice sends 2 PQC-ratcheted messages (N=0 and N=1) before Bob receives either
	if ok, st := pair.alice.PostMessage("Bob", "", "Mobile Msg N=0", true, "", ""); !ok {
		t.Fatalf("Alice N=0 post failed: %s", st)
	}
	ev0 := <-aliceToBob

	if ok, st := pair.alice.PostMessage("Bob", "", "Mobile Msg N=1", true, "", ""); !ok {
		t.Fatalf("Alice N=1 post failed: %s", st)
	}
	ev1 := <-aliceToBob

	// 2. Relay delivers N=1 BEFORE N=0 (newest-first relay REQ response)
	pair.bob.HandleIncomingEvent(ev1)
	pair.bob.HandleIncomingEvent(ev0)

	pair.bob.mu.RLock()
	bobMsgs := append([]*models.Message{}, pair.bob.ChatThreads[pair.alicePK]...)
	pair.bob.mu.RUnlock()

	if len(bobMsgs) != 2 {
		t.Fatalf("Expected Bob to decrypt both N=1 and N=0 out-of-order PQC messages, got %d", len(bobMsgs))
	}

	// 3. Verify that a stale ratchet_reset (with timestamp older than the established session) is ignored
	staleSig := `{"p2p_chat_signal":"ratchet_reset","reset_id":"rr_stale_1","reason":"session_resync","ts":1000}`
	staleGW, err := crypto.WrapGift(pair.alice.PrivKeyBytes, pair.bob.PubKeyBytes, models.KIND_RUMOR, staleSig, [][]string{{"p", pair.bobPK}, {"signal", "ratchet_reset"}})
	if err != nil {
		t.Fatalf("WrapGift failed: %v", err)
	}
	pair.bob.HandleIncomingEvent(staleGW)

	if !pair.bob.RatchetMgr.HasActiveSession(pair.alicePK) {
		t.Fatalf("Expected Bob's active ratchet session to survive stale ratchet_reset")
	}

	// 4. Alice sends N=2 and Bob still decrypts it cleanly!
	if ok, st := pair.alice.PostMessage("Bob", "", "Mobile Msg N=2 after stale reset", true, "", ""); !ok {
		t.Fatalf("Alice N=2 post failed: %s", st)
	}
	ev2 := <-aliceToBob
	pair.bob.HandleIncomingEvent(ev2)

	pair.bob.mu.RLock()
	bobMsgs = append([]*models.Message{}, pair.bob.ChatThreads[pair.alicePK]...)
	pair.bob.mu.RUnlock()
	if len(bobMsgs) != 3 {
		t.Fatalf("Expected 3 messages in Bob's thread, got %d", len(bobMsgs))
	}
}


