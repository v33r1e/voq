package storage

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"nostr_bbs/pkg/models"
)

func TestContactsListFiltering(t *testing.T) {
	tempUser := fmt.Sprintf("test_contacts_filtering_%d", time.Now().UnixNano())
	defer DeleteLocalProfile(tempUser)

	ps, err := NewProfileStorage(tempUser)
	if err != nil {
		t.Fatalf("Failed to create profile: %v", err)
	}

	myPK := ps.Config.PubHex

	// 1. Explicit contact added by user (no messages yet) -> MUST be included
	explicitPK := "2222222222222222222222222222222222222222222222222222222222222222"
	ps.Peers["alice"] = models.Peer{
		Nick:    "alice",
		PubKey:  explicitPK,
		Source:  "contact",
		AddedAt: time.Now().Unix(),
	}

	// 2. Random echo conference peer (no messages) -> MUST BE EXCLUDED
	echoPK := "3333333333333333333333333333333333333333333333333333333333333333"
	ps.Peers["bob_echo"] = models.Peer{
		Nick:    "bob_echo",
		PubKey:  echoPK,
		Source:  "echo",
		AddedAt: time.Now().Unix(),
	}

	// 3. Random profile scan peer (no messages) -> MUST BE EXCLUDED
	profilePK := "4444444444444444444444444444444444444444444444444444444444444444"
	ps.Peers["charlie_prof"] = models.Peer{
		Nick:    "charlie_prof",
		PubKey:  profilePK,
		Source:  "profile",
		AddedAt: time.Now().Unix(),
	}

	// 4. Anonymous peer -> MUST BE EXCLUDED
	anonPK := "9212842070fcd2d2e12c4fdd648b0f968ea6c892c15d3857737a68ab03a9f1d1"
	ps.Peers["anonymous"] = models.Peer{
		Nick:    "anonymous",
		PubKey:  anonPK,
		Source:  "contact",
		AddedAt: time.Now().Unix(),
	}

	// 5. Self peer -> MUST BE EXCLUDED
	ps.Peers["me"] = models.Peer{
		Nick:    "me",
		PubKey:  myPK,
		Source:  "contact",
		AddedAt: time.Now().Unix(),
	}

	// 6. Peer originally discovered in echo conference, with whom there has been 2-way chat/correspondence!
	// -> MUST be included
	chatEchoPK := "5555555555555555555555555555555555555555555555555555555555555555"
	ps.Peers["dave_friend"] = models.Peer{
		Nick:    "dave_friend",
		PubKey:  chatEchoPK,
		Source:  "echo",
		AddedAt: time.Now().Unix(),
	}
	// Insert an incoming and outgoing message with Dave in SQLite
	daveMsgIn := &models.Message{
		ID:       "msg_dave_1",
		From:     "dave_friend",
		FromPK:   chatEchoPK,
		To:       tempUser,
		PeerPK:   chatEchoPK,
		PeerNick: "dave_friend",
		Body:     "Hi, let us chat!",
		TS:       time.Now().Unix(),
		IsE2E:    true,
	}
	if err := ps.DB.InsertMessage(tempUser, daveMsgIn, "NETMAIL"); err != nil {
		t.Fatalf("InsertMessage for Dave failed: %v", err)
	}
	daveMsgOut := &models.Message{
		ID:       "msg_dave_2",
		From:     tempUser,
		FromPK:   myPK,
		To:       "dave_friend",
		PeerPK:   chatEchoPK,
		PeerNick: "dave_friend",
		Body:     "Hi Dave, sure!",
		TS:       time.Now().Unix() + 1,
		IsE2E:    true,
	}
	if err := ps.DB.InsertMessage(tempUser, daveMsgOut, "NETMAIL"); err != nil {
		t.Fatalf("InsertMessage for Dave reply failed: %v", err)
	}

	// 7. Automated echo bot (bob_640151000) that sent 1 unsolicited incoming message where user NEVER replied!
	// -> MUST BE EXCLUDED (no correspondence from subscriber)
	botEchoPK := "7777777777777777777777777777777777777777777777777777777777777777"
	ps.Peers["bob_640151000"] = models.Peer{
		Nick:    "bob_640151000",
		PubKey:  botEchoPK,
		Source:  "echo",
		AddedAt: time.Now().Unix(),
	}
	botMsg := &models.Message{
		ID:       "msg_bot_1",
		From:     "bob_640151000",
		FromPK:   botEchoPK,
		To:       tempUser,
		PeerPK:   myPK, // legacy test echo pattern
		PeerNick: "bob_640151000",
		Body:     "Automatic ping",
		TS:       time.Now().Unix(),
		IsE2E:    true,
	}
	if err := ps.DB.InsertMessage(tempUser, botMsg, "NETMAIL"); err != nil {
		t.Fatalf("InsertMessage for bot failed: %v", err)
	}

	// 8. Peer with whom we have correspondence in SQLite, but was never saved into ps.Peers!
	// -> MUST be included via LoadRecentChatDialogs merge!
	evePK := "6666666666666666666666666666666666666666666666666666666666666666"
	eveMsg := &models.Message{
		ID:       "msg_eve_1",
		From:     tempUser,
		FromPK:   myPK,
		To:       "eve",
		PeerPK:   evePK,
		PeerNick: "eve",
		Body:     "Hi Eve!",
		TS:       time.Now().Unix(),
		IsE2E:    true,
	}
	if err := ps.DB.InsertMessage(tempUser, eveMsg, "NETMAIL"); err != nil {
		t.Fatalf("InsertMessage for Eve failed: %v", err)
	}

	// Now run GetContactsList()
	contacts := ps.GetContactsList()

	contactsByPK := make(map[string]models.Peer)
	for _, c := range contacts {
		contactsByPK[strings.ToLower(c.PubKey)] = c
	}

	// Verify 1: Alice (explicit) MUST be present
	if _, ok := contactsByPK[explicitPK]; !ok {
		t.Errorf("Expected explicit contact Alice (%s) to be present in contacts", explicitPK)
	}

	// Verify 2: Bob (echo only, no chat) MUST NOT be present
	if _, ok := contactsByPK[echoPK]; ok {
		t.Errorf("Expected echo peer Bob (%s) to be EXCLUDED from contacts", echoPK)
	}

	// Verify 3: Charlie (profile only, no chat) MUST NOT be present
	if _, ok := contactsByPK[profilePK]; ok {
		t.Errorf("Expected profile peer Charlie (%s) to be EXCLUDED from contacts", profilePK)
	}

	// Verify 4: Anonymous MUST NOT be present
	if _, ok := contactsByPK[anonPK]; ok {
		t.Errorf("Expected Anonymous (%s) to be EXCLUDED from contacts", anonPK)
	}

	// Verify 5: Self MUST NOT be present
	if _, ok := contactsByPK[myPK]; ok {
		t.Errorf("Expected Self (%s) to be EXCLUDED from contacts", myPK)
	}

	// Verify 6: Dave (echo source, but has 2-way chat history) MUST be present
	if _, ok := contactsByPK[chatEchoPK]; !ok {
		t.Errorf("Expected Dave (%s) who has chat history to be present in contacts", chatEchoPK)
	}

	// Verify 7: Echo bot bob_640151000 (1-way unreplied message) MUST NOT be present
	if _, ok := contactsByPK[botEchoPK]; ok {
		t.Errorf("Expected unreplied echo bot (%s) to be EXCLUDED from contacts", botEchoPK)
	}

	// Verify 8: Eve (not in ps.Peers, but in recent chat dialogs with outgoing message) MUST be present
	if _, ok := contactsByPK[evePK]; !ok {
		t.Errorf("Expected Eve (%s) from chat dialogs to be present in contacts", evePK)
	}

	// Total count must be exactly 3 (Alice, Dave, Eve)
	if len(contacts) != 3 {
		t.Fatalf("Expected exactly 3 contacts (Alice, Dave, Eve), but got %d: %+v", len(contacts), contacts)
	}

	// Also verify GetContactPubKeys() returns exactly those 3 keys
	pks := ps.GetContactPubKeys()
	if len(pks) != 3 {
		t.Fatalf("Expected GetContactPubKeys() to return 3 keys, got %d: %v", len(pks), pks)
	}

	fmt.Println("TestContactsListFiltering passed successfully with 3 contacts: Alice, Dave, Eve!")
}

func TestCleanupContactsWithoutChat(t *testing.T) {
	tempUser := fmt.Sprintf("test_cleanup_contacts_%d", time.Now().UnixNano())
	defer DeleteLocalProfile(tempUser)

	ps, err := NewProfileStorage(tempUser)
	if err != nil {
		t.Fatalf("Failed to create profile: %v", err)
	}

	// 1. Peer with correspondence (user replied to them)
	chatUserPK := "1111111111111111111111111111111111111111111111111111111111111111"
	ps.Peers["partner_with_chat"] = models.Peer{
		Nick:    "partner_with_chat",
		PubKey:  chatUserPK,
		Source:  "contact",
		AddedAt: time.Now().Unix(),
	}
	msgIn := &models.Message{
		ID:       "msg_chat_1",
		From:     "partner_with_chat",
		FromPK:   chatUserPK,
		To:       tempUser,
		PeerPK:   chatUserPK,
		PeerNick: "partner_with_chat",
		Body:     "Hi! How are you?",
		TS:       time.Now().Unix(),
		IsE2E:    true,
	}
	if err := ps.DB.InsertMessage(tempUser, msgIn, "NETMAIL"); err != nil {
		t.Fatalf("InsertMessage failed: %v", err)
	}
	myPK := ps.Config.PubHex
	msgOut := &models.Message{
		ID:       "msg_chat_reply",
		From:     tempUser,
		FromPK:   myPK,
		To:       "partner_with_chat",
		PeerPK:   chatUserPK,
		PeerNick: "partner_with_chat",
		Body:     "Everything is great!",
		TS:       time.Now().Unix() + 1,
		IsE2E:    true,
	}
	if err := ps.DB.InsertMessage(tempUser, msgOut, "NETMAIL"); err != nil {
		t.Fatalf("InsertMessage reply failed: %v", err)
	}

	// 2. Peer without correspondence (manually added contact, 0 messages)
	noChatUser1PK := "2222222222222222222222222222222222222222222222222222222222222222"
	ps.Peers["contact_no_chat"] = models.Peer{
		Nick:    "contact_no_chat",
		PubKey:  noChatUser1PK,
		Source:  "contact",
		AddedAt: time.Now().Unix(),
	}

	// 3. Peer without correspondence (echo peer, 0 messages)
	noChatUser2PK := "3333333333333333333333333333333333333333333333333333333333333333"
	ps.Peers["echo_no_chat"] = models.Peer{
		Nick:    "echo_no_chat",
		PubKey:  noChatUser2PK,
		Source:  "echo",
		AddedAt: time.Now().Unix(),
	}

	// 4. Test bot with 1-way unsolicited message (bob_640151000)
	botPK := "4444444444444444444444444444444444444444444444444444444444444444"
	ps.Peers["bob_640151000"] = models.Peer{
		Nick:    "bob_640151000",
		PubKey:  botPK,
		Source:  "echo",
		AddedAt: time.Now().Unix(),
	}
	botMsg := &models.Message{
		ID:       "msg_bot_cleanup",
		From:     "bob_640151000",
		FromPK:   botPK,
		To:       tempUser,
		PeerPK:   botPK,
		PeerNick: "bob_640151000",
		Body:     "Spam",
		TS:       time.Now().Unix(),
		IsE2E:    true,
	}
	if err := ps.DB.InsertMessage(tempUser, botMsg, "NETMAIL"); err != nil {
		t.Fatalf("InsertMessage bot failed: %v", err)
	}

	// Save peers to disk and SQLite
	_ = ps.SavePeers()
	if ps.DB != nil {
		for _, p := range ps.Peers {
			_ = ps.DB.SavePeer(tempUser, p)
		}
	}

	// Verify before cleanup: 4 peers exist
	if len(ps.Peers) != 4 {
		t.Fatalf("Expected 4 peers before cleanup, got %d", len(ps.Peers))
	}

	// Run CleanupContactsWithoutChat()
	deleted := ps.CleanupContactsWithoutChat()

	// Exactly 3 contacts had no correspondence (contact_no_chat, echo_no_chat, bob_640151000)
	if deleted != 3 {
		t.Errorf("Expected 3 contacts deleted, got %d", deleted)
	}

	// Verify in-memory peers: only partner_with_chat must remain
	if len(ps.Peers) != 1 {
		t.Fatalf("Expected 1 peer remaining in memory, got %d: %+v", len(ps.Peers), ps.Peers)
	}
	if _, ok := ps.Peers["partner_with_chat"]; !ok {
		t.Errorf("Expected partner_with_chat to be kept in ps.Peers")
	}
	if _, ok := ps.Peers["contact_no_chat"]; ok {
		t.Errorf("Expected contact_no_chat to be deleted from ps.Peers")
	}
	if _, ok := ps.Peers["echo_no_chat"]; ok {
		t.Errorf("Expected echo_no_chat to be deleted from ps.Peers")
	}
	if _, ok := ps.Peers["bob_640151000"]; ok {
		t.Errorf("Expected bob_640151000 to be deleted from ps.Peers")
	}

	// Verify SQLite peers table: contact_no_chat, echo_no_chat, bob_640151000 must be deleted
	if ps.DB != nil {
		dbPeers, err := ps.DB.LoadPeers(tempUser)
		if err != nil {
			t.Fatalf("LoadPeers error: %v", err)
		}
		if len(dbPeers) != 1 {
			t.Fatalf("Expected 1 peer in SQLite, got %d: %+v", len(dbPeers), dbPeers)
		}
		if _, ok := dbPeers["partner_with_chat"]; !ok {
			t.Errorf("Expected partner_with_chat in SQLite peers")
		}
	}

	// Also verify GetContactsList() returns only partner_with_chat
	contacts := ps.GetContactsList()
	if len(contacts) != 1 || !strings.EqualFold(contacts[0].PubKey, chatUserPK) {
		t.Fatalf("Expected GetContactsList() to have only partner_with_chat, got: %+v", contacts)
	}

	fmt.Printf("TestCleanupContactsWithoutChat passed! Deleted %d contacts successfully, kept chat partner.\n", deleted)
}

func TestRejectEchoAndPurgeNonManualPeers(t *testing.T) {
	tempUser := fmt.Sprintf("test_reject_echo_%d", time.Now().UnixNano())
	defer DeleteLocalProfile(tempUser)

	ps, err := NewProfileStorage(tempUser)
	if err != nil {
		t.Fatalf("Failed to create profile: %v", err)
	}

	echoPK := "1111111111111111111111111111111111111111111111111111111111111111"
	profilePK := "2222222222222222222222222222222222222222222222222222222222222222"
	bbsPK := "3333333333333333333333333333333333333333333333333333333333333333"
	manualPK := "4444444444444444444444444444444444444444444444444444444444444444"

	// 1. Attempt SavePeer with echo, profile, bbs -> all must be rejected
	ps.SavePeer(echoPK, "echo_user", "echo")
	ps.SavePeer(profilePK, "profile_user", "profile")
	ps.SavePeer(bbsPK, "bbs_user", "bbs")

	if len(ps.Peers) != 0 {
		t.Fatalf("Expected 0 peers after echo/profile/bbs SavePeer, got: %+v", ps.Peers)
	}

	// 2. SavePeer with manual or contact -> must succeed
	ps.SavePeer(manualPK, "manual_user", "manual")
	if len(ps.Peers) != 1 {
		t.Fatalf("Expected 1 peer after manual SavePeer, got: %+v", ps.Peers)
	}

	// 3. Directly force legacy non-manual peers into ps.Peers and test PurgeNonManualPeers
	ps.Peers["legacy_echo"] = models.Peer{
		Nick:   "legacy_echo",
		PubKey: echoPK,
		Source: "echo",
	}
	ps.Peers["legacy_profile"] = models.Peer{
		Nick:   "legacy_profile",
		PubKey: profilePK,
		Source: "profile",
	}
	if len(ps.Peers) != 3 {
		t.Fatalf("Expected 3 peers before purge, got %d", len(ps.Peers))
	}

	ps.PurgeNonManualPeers()

	if len(ps.Peers) != 1 {
		t.Fatalf("Expected exactly 1 peer after PurgeNonManualPeers, got %d: %+v", len(ps.Peers), ps.Peers)
	}
	if _, ok := ps.Peers["manual_user"]; !ok {
		t.Fatalf("Expected manual_user to remain after PurgeNonManualPeers")
	}

	// 4. Verify GetContactsList returns ONLY manual_user
	contacts := ps.GetContactsList()
	if len(contacts) != 1 || contacts[0].PubKey != manualPK {
		t.Fatalf("Expected GetContactsList to have only manual_user, got: %+v", contacts)
	}
}

func TestIsContactOrHasChat(t *testing.T) {
	tempUser := fmt.Sprintf("test_is_contact_or_chat_%d", time.Now().UnixNano())
	defer DeleteLocalProfile(tempUser)

	ps, err := NewProfileStorage(tempUser)
	if err != nil {
		t.Fatalf("Failed to create profile: %v", err)
	}

	explicitPK := "2222222222222222222222222222222222222222222222222222222222222222"
	echoOnlyPK := "3333333333333333333333333333333333333333333333333333333333333333"
	echoChatPK := "5555555555555555555555555555555555555555555555555555555555555555"

	ps.Peers["alice"] = models.Peer{Nick: "alice", PubKey: explicitPK, Source: "contact"}
	ps.Peers["bob_echo"] = models.Peer{Nick: "bob_echo", PubKey: echoOnlyPK, Source: "echo"}
	ps.Peers["dave_echo"] = models.Peer{Nick: "dave_echo", PubKey: echoChatPK, Source: "echo"}

	if err := ps.DB.InsertMessage(tempUser, &models.Message{
		ID:       "msg_dave_dm_in",
		From:     "dave_echo",
		FromPK:   echoChatPK,
		To:       tempUser,
		PeerPK:   echoChatPK,
		PeerNick: "dave_echo",
		Body:     "Hi!",
		TS:       time.Now().Unix(),
		IsE2E:    true,
	}, "NETMAIL"); err != nil {
		t.Fatalf("InsertMessage in failed: %v", err)
	}
	if err := ps.DB.InsertMessage(tempUser, &models.Message{
		ID:       "msg_dave_dm_out",
		From:     tempUser,
		FromPK:   ps.Config.PubHex,
		To:       "dave_echo",
		PeerPK:   echoChatPK,
		PeerNick: "dave_echo",
		Body:     "Hello back!",
		TS:       time.Now().Unix() + 1,
		IsE2E:    true,
	}, "NETMAIL"); err != nil {
		t.Fatalf("InsertMessage out failed: %v", err)
	}

	unsolicitedPK := "6666666666666666666666666666666666666666666666666666666666666666"
	if err := ps.DB.InsertMessage(tempUser, &models.Message{
		ID:       "msg_spam_in",
		From:     "spammer",
		FromPK:   unsolicitedPK,
		To:       tempUser,
		PeerPK:   unsolicitedPK,
		PeerNick: "spammer",
		Body:     "Unsolicited",
		TS:       time.Now().Unix(),
		IsE2E:    true,
	}, "NETMAIL"); err != nil {
		t.Fatalf("InsertMessage spam failed: %v", err)
	}

	if !ps.IsContactOrHasChat(strings.ToUpper(explicitPK)) {
		t.Fatalf("expected explicit contact to return true")
	}
	if ps.IsContactOrHasChat(echoOnlyPK) {
		t.Fatalf("expected echo-only peer without chat to return false")
	}
	if ps.IsContactOrHasChat(unsolicitedPK) {
		t.Fatalf("expected 1-way unsolicited incoming DM to return false")
	}
	if !ps.IsContactOrHasChat(echoChatPK) {
		t.Fatalf("expected echo peer with DM history to return true")
	}
	if ps.IsContactOrHasChat(ps.Config.PubHex) {
		t.Fatalf("expected own pubkey to return false")
	}
	if ps.IsContactOrHasChat("9212842070fcd2d2e12c4fdd648b0f968ea6c892c15d3857737a68ab03a9f1d1") {
		t.Fatalf("expected anonymous pubkey to return false")
	}
	if ps.IsContactOrHasChat("") {
		t.Fatalf("expected empty pubkey to return false")
	}

	set := ps.KnownContactOrChatSet()
	if !set[explicitPK] || !set[echoChatPK] || set[echoOnlyPK] {
		t.Fatalf("unexpected KnownContactOrChatSet: %+v", set)
	}
}


