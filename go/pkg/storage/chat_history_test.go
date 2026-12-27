package storage

import (
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"nostr_bbs/pkg/models"
)

func TestChatHistoryAndNickPersistence(t *testing.T) {
	tempUser := fmt.Sprintf("test_chat_hist_%d", time.Now().UnixNano())
	defer DeleteLocalProfile(tempUser)

	ps, err := NewProfileStorage(tempUser)
	if err != nil {
		t.Fatalf("Failed to create profile: %v", err)
	}

	alicePK := ps.Config.PubHex
	malloryPK := "afad9e4be93498305c0c978367f005f2b8612089b2512f4514daeb77344e1400"
	malloryNick := "mallory8"

	// 1. Add contact mallory8
	ps.SavePeer(malloryPK, malloryNick, "contact")
	if ps.Peers[malloryNick].Nick != malloryNick {
		t.Fatalf("Expected peer nick %s, got: %+v", malloryNick, ps.Peers[malloryNick])
	}

	// Verify ResolveNick returns human nickname
	if resolved := ps.ResolveNick(malloryPK); resolved != malloryNick {
		t.Fatalf("Expected ResolveNick to return %s, got %s", malloryNick, resolved)
	}

	// 2. Insert outgoing message to mallory8 where to_nick = 'mallory8' and peer_pk = alicePK (legacy bug pattern)
	outMsg := &models.Message{
		ID:       "msg_out_1",
		From:     tempUser,
		FromPK:   alicePK,
		To:       malloryNick,
		Body:     "Hello Mallory, how are you?",
		TS:       time.Now().Unix() - 100,
		IsE2E:    true,
		PeerPK:   alicePK, // legacy bug pattern
		PeerNick: malloryNick,
		Status:   "sent",
	}
	if err := ps.DB.InsertMessage(tempUser, outMsg, "NETMAIL"); err != nil {
		t.Fatalf("Insert outgoing message failed: %v", err)
	}

	// 3. Insert incoming message from mallory8
	inMsg := &models.Message{
		ID:       "msg_in_1",
		From:     malloryNick,
		FromPK:   malloryPK,
		To:       tempUser,
		Body:     "Hi Alice, I am good!",
		TS:       time.Now().Unix() - 50,
		IsE2E:    true,
		PeerPK:   malloryPK,
		PeerNick: malloryNick,
		Status:   "sent",
	}
	if err := ps.DB.InsertMessage(tempUser, inMsg, "NETMAIL"); err != nil {
		t.Fatalf("Insert incoming message failed: %v", err)
	}

	// 4. Test HasChatWithPeer using mallory's 64-character pubkey
	if !ps.DB.HasChatWithPeer(tempUser, malloryPK) {
		t.Fatalf("HasChatWithPeer returned false for %s", malloryPK)
	}

	// 5. Test LoadChatMessages using mallory's 64-character pubkey
	msgs, err := ps.DB.LoadChatMessages(tempUser, malloryPK, 100)
	if err != nil {
		t.Fatalf("LoadChatMessages failed: %v", err)
	}
	if len(msgs) != 2 {
		t.Fatalf("Expected 2 messages loaded for mallory, got %d: %+v", len(msgs), msgs)
	}

	// Verify both incoming and outgoing are present
	var hasOut, hasIn bool
	for _, m := range msgs {
		if m.ID == "msg_out_1" {
			hasOut = true
		}
		if m.ID == "msg_in_1" {
			hasIn = true
		}
	}
	if !hasOut || !hasIn {
		t.Fatalf("Missing messages: hasOut=%v hasIn=%v", hasOut, hasIn)
	}

	// 6. Test fallback when profileName differs (e.g. "default" vs user profile)
	diffProfileMsgs, err := ps.DB.LoadChatMessages("other_profile_name", malloryPK, 100)
	if err != nil {
		t.Fatalf("LoadChatMessages with different profile failed: %v", err)
	}
	if len(diffProfileMsgs) != 2 {
		t.Fatalf("Expected fallback to return 2 messages, got %d", len(diffProfileMsgs))
	}

	// 7. Verify SavePeer with 64-hex key as nick DOES NOT overwrite mallory8
	ps.SavePeer(malloryPK, malloryPK, "contact")
	if resolved := ps.ResolveNick(malloryPK); resolved != malloryNick {
		t.Fatalf("SavePeer with hex key overwrote nick! Got: %s", resolved)
	}

	// 8. Verify LoadPeers self-heals corrupted nick from SQLite messages if JSON had hex
	// Simulate corrupted peer in memory
	ps.Peers = map[string]models.Peer{
		malloryPK: {
			Nick:   malloryPK,
			PubKey: malloryPK,
		},
	}
	ps.LoadPeers()
	if resolved := ps.ResolveNick(malloryPK); resolved != malloryNick {
		t.Fatalf("Expected LoadPeers to recover nick %s from DB, got %s", malloryNick, resolved)
	}

	// 9. Verify FormatDisplayNick never outputs a 64-hex key
	formatted := ps.FormatDisplayNick(malloryPK, malloryPK)
	if formatted == malloryPK || len(formatted) == 64 || strings.HasPrefix(formatted, "npub1") {
		t.Fatalf("FormatDisplayNick returned 64-hex key: %s", formatted)
	}
	if formatted != malloryNick {
		t.Fatalf("Expected FormatDisplayNick to return %s, got %s", malloryNick, formatted)
	}
}

func TestSyncProfileDMsFromOtherNetworks(t *testing.T) {
	tempUser := fmt.Sprintf("test_crossnet_%d", time.Now().UnixNano())
	defer DeleteLocalProfile(tempUser)

	net1 := fmt.Sprintf("net_alpha_%d", time.Now().UnixNano())
	net2 := fmt.Sprintf("net_beta_%d", time.Now().UnixNano())

	// 1. Create user natively in network 1 and store an outgoing message to Bob
	// (profiles must be created inside each network — storage never roams
	// identities across networks).
	fixedPriv := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	fixedPub := "abcdef0123456789abcdef0123456789abcdef0123456789abcdef0123456789"
	writeNativeProfileCfg(t, tempUser, net1, tempUser, fixedPriv, fixedPub)
	ps1, err := NewProfileStorageWithNetwork(tempUser, net1)
	if err != nil {
		t.Fatalf("Failed to create profile in net1: %v", err)
	}
	defer os.RemoveAll(GetNetworkStorageDir(net1))
	defer os.RemoveAll(GetNetworkStorageDir(net2))

	bobPK := "00112233445566778899aabbccddeeff00112233445566778899aabbccddeeff"
	bobNick := "bob_tester"

	msgOut := &models.Message{
		ID:       "msg_out_net1",
		From:     tempUser,
		FromPK:   ps1.Config.PubHex,
		To:       bobNick,
		Body:     "Outgoing message authored in Net 1",
		TS:       time.Now().Unix() - 200,
		IsE2E:    true,
		PeerPK:   bobPK,
		PeerNick: bobNick,
		Status:   "sent",
	}
	if err := ps1.DB.InsertMessage(tempUser, msgOut, "NETMAIL"); err != nil {
		t.Fatalf("Failed to insert outgoing message in net1: %v", err)
	}

	// 2. Create the same-named profile NATIVELY in network 2 and store an incoming message from Bob
	writeNativeProfileCfg(t, tempUser, net2, tempUser, fixedPriv, fixedPub)
	ps2, err := NewProfileStorageWithNetwork(tempUser, net2)
	if err != nil {
		t.Fatalf("Failed to create profile in net2: %v", err)
	}

	msgIn := &models.Message{
		ID:       "msg_in_net2",
		From:     bobNick,
		FromPK:   bobPK,
		To:       tempUser,
		Body:     "Incoming message received in Net 2",
		TS:       time.Now().Unix() - 100,
		IsE2E:    true,
		PeerPK:   bobPK,
		PeerNick: bobNick,
		Status:   "sent",
	}
	if err := ps2.DB.InsertMessage(tempUser, msgIn, "NETMAIL"); err != nil {
		t.Fatalf("Failed to insert incoming message in net2: %v", err)
	}

	// 3. In Network 2, load chat messages for Bob:
	// It should seamlessly contain BOTH msg_out_net1 and msg_in_net2!
	msgs, err := ps2.DB.LoadChatMessages(tempUser, bobPK, 100)
	if err != nil {
		t.Fatalf("LoadChatMessages in net2 failed: %v", err)
	}

	hasOut := false
	hasIn := false
	for _, m := range msgs {
		if m.ID == "msg_out_net1" {
			hasOut = true
		}
		if m.ID == "msg_in_net2" {
			hasIn = true
		}
	}

	if !hasOut {
		t.Fatalf("Net 2 chat history is missing outgoing message from Net 1! Loaded: %+v", msgs)
	}
	if !hasIn {
		t.Fatalf("Net 2 chat history is missing incoming message from Net 2! Loaded: %+v", msgs)
	}
	t.Logf("Successfully verified cross-network personal DM synchronization!")
}

func TestAnonymousEradicationAndChatClear(t *testing.T) {
	tempUser := fmt.Sprintf("test_anon_erad_%d", time.Now().UnixNano())
	defer DeleteLocalProfile(tempUser)

	ps, err := NewProfileStorage(tempUser)
	if err != nil {
		t.Fatalf("Failed to create profile: %v", err)
	}

	anonPK := "9212842070fcd2d2e12c4fdd648b0f968ea6c892c15d3857737a68ab03a9f1d1"

	// 1. Verify SavePeer rejects anonymous
	_ = ps.DB.SavePeer(tempUser, models.Peer{
		PubKey: anonPK,
		Nick:   "anonymous",
		Source: "profile",
	})
	peers := ps.GetPeersList()
	for _, p := range peers {
		if strings.EqualFold(p.Nick, "anonymous") || strings.EqualFold(p.PubKey, anonPK) {
			t.Fatalf("SavePeer should have rejected anonymous peer, but found: %+v", p)
		}
	}

	// 2. Verify InsertMessage rejects anonymous
	msgAnon := &models.Message{
		ID:     "msg_anon_1",
		From:   "anonymous",
		FromPK: anonPK,
		To:     tempUser,
		Body:   "Hello from anon",
		TS:     time.Now().Unix(),
		IsE2E:  true,
	}
	_ = ps.DB.InsertMessage(tempUser, msgAnon, "NETMAIL")
	loaded, _ := ps.DB.LoadChatMessages(tempUser, anonPK, 10)
	if len(loaded) != 0 {
		t.Fatalf("Expected 0 messages for anon, got %d", len(loaded))
	}

	// 3. Test ClearAllChatHistory
	bobPK := "1111111111111111111111111111111111111111111111111111111111111111"
	bobNick := "bob_test"
	msgBob := &models.Message{
		ID:       "msg_bob_1",
		From:     bobNick,
		FromPK:   bobPK,
		To:       tempUser,
		Body:     "Hello Bob",
		TS:       time.Now().Unix(),
		IsE2E:    true,
		PeerPK:   bobPK,
		PeerNick: bobNick,
	}
	_ = ps.DB.InsertMessage(tempUser, msgBob, "NETMAIL")
	msgsBefore, _ := ps.DB.LoadChatMessages(tempUser, bobPK, 10)
	if len(msgsBefore) != 1 {
		t.Fatalf("Expected 1 message for Bob before clear, got %d", len(msgsBefore))
	}

	if err := ps.ClearAllChatHistory(); err != nil {
		t.Fatalf("ClearAllChatHistory failed: %v", err)
	}
	msgsAfter, _ := ps.DB.LoadChatMessages(tempUser, bobPK, 10)
	if len(msgsAfter) != 0 {
		t.Fatalf("Expected 0 messages after ClearAllChatHistory, got %d", len(msgsAfter))
	}
}

