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

func TestAuthorizedDMSenderCriteria(t *testing.T) {
	tempProf := fmt.Sprintf("test_dm_auth_%d", time.Now().UnixNano())
	tempNet := fmt.Sprintf("test_net_auth_%d", time.Now().UnixNano())
	netDir := storage.GetNetworkStorageDir(tempNet)
	_ = os.MkdirAll(netDir, 0755)
	defer os.RemoveAll(netDir)
	defer storage.DeleteLocalProfile(tempProf)

	myPriv, _ := hex.DecodeString("1111111111111111111111111111111111111111111111111111111111111111")
	myPub, _ := crypto.PubKeyGen(myPriv)
	myPKHex := hex.EncodeToString(myPub)

	ps, err := storage.NewProfileStorageWithNetwork(tempProf, tempNet)
	if err != nil {
		t.Fatalf("failed to create storage: %v", err)
	}
	defer ps.Close()

	c := &NostrClient{
		Running:            true,
		Nickname:           "Alice",
		PubKeyBytes:        myPub,
		PrivKeyBytes:       myPriv,
		NetworkKey:         models.BBS_NETWORK_TAG,
		Storage:            ps,
		AreaRawMessages:    make(map[string][]*models.Message),
		OnlinePeers:        make(map[string]time.Time),
		DiscoveredBBSUsers: make(map[string]models.Peer),
		AuthorNicks:        make(map[string]string),
	}

	strangerPK := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

	c.mu.RLock()
	// Case 0: Unknown stranger pubkey -> Must be rejected
	if c.isAuthorizedDMSenderLocked(strangerPK, nil) {
		t.Fatalf("expected unknown stranger to be rejected")
	}
	c.mu.RUnlock()

	// Case 4: Category 4 - User added to address book / contacts
	contactPK := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	ps.Peers["bob"] = models.Peer{
		Nick:   "bob",
		PubKey: contactPK,
		Source: "contact",
	}

	c.mu.RLock()
	if !c.isAuthorizedDMSenderLocked(contactPK, nil) {
		t.Fatalf("expected contact in address book to be authorized")
	}
	c.mu.RUnlock()

	// Case 1: Category 1 - User wrote into echo area in memory
	echoAuthorPK := "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	c.AreaRawMessages["RU.LINUX"] = []*models.Message{
		{
			ID:     "msg_1",
			From:   "charlie",
			FromPK: echoAuthorPK,
			Body:   "Hello linux",
		},
	}

	c.mu.RLock()
	if !c.isAuthorizedDMSenderLocked(echoAuthorPK, nil) {
		t.Fatalf("expected echomail author in memory to be authorized")
	}
	c.mu.RUnlock()

	// Case 1.1: Category 1 - User wrote into echo area in SQLite
	dbEchoAuthorPK := "cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc"
	_ = ps.InsertMessage("RU.TEST", &models.Message{
		ID:     "msg_db_1",
		From:   "dave",
		FromPK: dbEchoAuthorPK,
		Body:   "Hello from DB",
		TS:     time.Now().Unix(),
	})

	c.mu.RLock()
	if !c.isAuthorizedDMSenderLocked(dbEchoAuthorPK, nil) {
		t.Fatalf("expected echomail author in SQLite to be authorized")
	}
	c.mu.RUnlock()

	// Case 2: Category 2 - User with active presence heartbeat (within 30 mins)
	presencePK := "dddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddd"
	c.OnlinePeers[presencePK] = time.Now().Add(-5 * time.Minute)

	c.mu.RLock()
	if !c.isAuthorizedDMSenderLocked(presencePK, nil) {
		t.Fatalf("expected active presence peer to be authorized")
	}
	c.mu.RUnlock()

	// Case 2.1: Category 2 - Stale presence (>30 mins)
	stalePK := "eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee"
	c.OnlinePeers[stalePK] = time.Now().Add(-35 * time.Minute)

	c.mu.RLock()
	if c.isAuthorizedDMSenderLocked(stalePK, nil) {
		t.Fatalf("expected stale presence peer (>30m) to be rejected")
	}
	c.mu.RUnlock()

	// Case 3: Category 3 - Discovered BBS profile catalog
	profilePK := "ffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff"
	c.DiscoveredBBSUsers["frank"] = models.Peer{
		Nick:   "frank",
		PubKey: profilePK,
		Source: "Nostr BBS network",
	}

	c.mu.RLock()
	if !c.isAuthorizedDMSenderLocked(profilePK, nil) {
		t.Fatalf("expected discovered BBS profile user to be authorized")
	}
	c.mu.RUnlock()

	// Case 0: Self-sent message
	c.mu.RLock()
	if !c.isAuthorizedDMSenderLocked(myPKHex, nil) {
		t.Fatalf("expected self-sent message to be authorized")
	}
	c.mu.RUnlock()

	// Case Secret Network: Valid network tag vs Invalid network tag
	c.NetworkKey = "snet_top_secret_xyz"
	secretPeerPK := "9999999999999999999999999999999999999999999999999999999999999999"

	c.mu.RLock()
	// Without tag -> rejected
	if c.isAuthorizedDMSenderLocked(secretPeerPK, [][]string{{"p", myPKHex}}) {
		t.Fatalf("expected peer without secret network tag to be rejected in secret net")
	}
	// With matching net tag -> authorized!
	if !c.isAuthorizedDMSenderLocked(secretPeerPK, [][]string{{"p", myPKHex}, {"net", "snet_top_secret_xyz"}}) {
		t.Fatalf("expected peer with matching secret network tag to be authorized")
	}
	// With matching t tag -> authorized!
	if !c.isAuthorizedDMSenderLocked(secretPeerPK, [][]string{{"p", myPKHex}, {"t", "snet_top_secret_xyz"}}) {
		t.Fatalf("expected peer with matching secret network t tag to be authorized")
	}
	c.mu.RUnlock()
}

func TestHandleIncomingEventRejectsStrangerDM(t *testing.T) {
	tempProf := fmt.Sprintf("test_dm_drop_%d", time.Now().UnixNano())
	tempNet := fmt.Sprintf("test_net_drop_%d", time.Now().UnixNano())
	netDir := storage.GetNetworkStorageDir(tempNet)
	_ = os.MkdirAll(netDir, 0755)
	defer os.RemoveAll(netDir)
	defer storage.DeleteLocalProfile(tempProf)

	myPriv, _ := hex.DecodeString("1111111111111111111111111111111111111111111111111111111111111111")
	myPub, _ := crypto.PubKeyGen(myPriv)
	myPKHex := hex.EncodeToString(myPub)

	strangerPriv, _ := hex.DecodeString("2222222222222222222222222222222222222222222222222222222222222222")
	strangerPub, _ := crypto.PubKeyGen(strangerPriv)
	strangerPKHex := hex.EncodeToString(strangerPub)

	ps, err := storage.NewProfileStorageWithNetwork(tempProf, tempNet)
	if err != nil {
		t.Fatalf("failed to create storage: %v", err)
	}
	defer ps.Close()

	c := &NostrClient{
		Running:            true,
		Nickname:           "Alice",
		PubKeyBytes:        myPub,
		PrivKeyBytes:       myPriv,
		NetworkKey:         models.BBS_NETWORK_TAG,
		Storage:            ps,
		AreaRawMessages:    make(map[string][]*models.Message),
		OnlinePeers:        make(map[string]time.Time),
		DiscoveredBBSUsers: make(map[string]models.Peer),
		AuthorNicks:        make(map[string]string),
		ChatThreads:        make(map[string][]*models.Message),
		SeenEvents:         make(map[string]bool),
		StartTimestamp:     time.Now().Unix(),
	}

	// Encrypt a DM from stranger to me
	encBody, err := crypto.AEADEncrypt(strangerPriv, myPub, "Spam crypto offer!", crypto.DefaultAEADDomain)
	if err != nil {
		t.Fatalf("failed to encrypt: %v", err)
	}

	ev := &models.Event{
		ID:        "stranger_event_id_123",
		PubKey:    strangerPKHex,
		CreatedAt: time.Now().Unix(),
		Kind:      4,
		Tags:      [][]string{{"p", myPKHex}, {"nick", "SpamBot"}},
		Content:   encBody,
	}

	c.HandleIncomingEvent(ev)

	// Verify stranger was NOT added to peers
	if _, exists := ps.Peers["SpamBot"]; exists {
		t.Errorf("SpamBot must NOT be saved into peers")
	}
	for _, p := range ps.Peers {
		if p.PubKey == strangerPKHex {
			t.Errorf("Stranger pubkey must NOT be saved into peers")
		}
	}

	// Verify stranger was NOT added to chat threads
	c.mu.RLock()
	if msgs, exists := c.ChatThreads[strangerPKHex]; exists && len(msgs) > 0 {
		t.Errorf("Stranger must NOT have a chat thread created")
	}
	// Verify stranger is NOT in OnlinePeers
	if _, online := c.OnlinePeers[strangerPKHex]; online {
		t.Errorf("Stranger must NOT be in OnlinePeers")
	}
	c.mu.RUnlock()
}

func TestHandleIncomingEventAcceptsAuthorizedPeerDM(t *testing.T) {
	tempProf := fmt.Sprintf("test_dm_accept_%d", time.Now().UnixNano())
	tempNet := fmt.Sprintf("test_net_accept_%d", time.Now().UnixNano())
	netDir := storage.GetNetworkStorageDir(tempNet)
	_ = os.MkdirAll(netDir, 0755)
	defer os.RemoveAll(netDir)
	defer storage.DeleteLocalProfile(tempProf)

	myPriv, _ := hex.DecodeString("1111111111111111111111111111111111111111111111111111111111111111")
	myPub, _ := crypto.PubKeyGen(myPriv)
	myPKHex := hex.EncodeToString(myPub)

	friendPriv, _ := hex.DecodeString("3333333333333333333333333333333333333333333333333333333333333333")
	friendPub, _ := crypto.PubKeyGen(friendPriv)
	friendPKHex := hex.EncodeToString(friendPub)

	ps, err := storage.NewProfileStorageWithNetwork(tempProf, tempNet)
	if err != nil {
		t.Fatalf("failed to create storage: %v", err)
	}
	defer ps.Close()

	// Friend is added to contacts (Category 4)
	ps.Peers["BobFriend"] = models.Peer{
		Nick:   "BobFriend",
		PubKey: friendPKHex,
		Source: "contact",
	}

	c := &NostrClient{
		Running:            true,
		Nickname:           "Alice",
		PubKeyBytes:        myPub,
		PrivKeyBytes:       myPriv,
		NetworkKey:         models.BBS_NETWORK_TAG,
		Storage:            ps,
		AreaRawMessages:    make(map[string][]*models.Message),
		AreaThreads:        make(map[string][]*models.MessageThread),
		AreaThreadsMap:     make(map[string]map[string]*models.MessageThread),
		OnlinePeers:        make(map[string]time.Time),
		DiscoveredBBSUsers: make(map[string]models.Peer),
		AuthorNicks:        make(map[string]string),
		ChatThreads:        make(map[string][]*models.Message),
		SeenEvents:         make(map[string]bool),
		StartTimestamp:     time.Now().Unix(),
	}

	encBody, err := crypto.AEADEncrypt(friendPriv, myPub, "Hi Alice! This is Bob.", crypto.DefaultAEADDomain)
	if err != nil {
		t.Fatalf("failed to encrypt: %v", err)
	}

	ev := &models.Event{
		ID:        "friend_event_id_456",
		PubKey:    friendPKHex,
		CreatedAt: time.Now().Unix(),
		Kind:      4,
		Tags:      [][]string{{"p", myPKHex}, {"nick", "BobFriend"}},
		Content:   encBody,
	}

	c.HandleIncomingEvent(ev)

	// Verify friend message was successfully inserted into ChatThreads
	c.mu.RLock()
	msgs, exists := c.ChatThreads[friendPKHex]
	if !exists || len(msgs) == 0 {
		t.Fatalf("Authorized friend's DM should be accepted and added to ChatThreads")
	}
	if msgs[0].Body != "Hi Alice! This is Bob." {
		t.Errorf("Unexpected message body: %s", msgs[0].Body)
	}
	c.mu.RUnlock()
}

