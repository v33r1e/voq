package core

import (
	"encoding/hex"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"nostr_bbs/pkg/crypto"
	"nostr_bbs/pkg/models"
	"nostr_bbs/pkg/onboarding"
	"nostr_bbs/pkg/voice"
)

type testCoreListener struct {
	lastCallState string
	lastPeerNick  string
}

func (l *testCoreListener) OnNewMessage(area string, messageJSON string) {}
func (l *testCoreListener) OnIncomingDM(dmJSON string)                   {}
func (l *testCoreListener) OnIncomingFileOffer(offerJSON string)        {}
func (l *testCoreListener) OnCallStateChanged(state string, peerNick string, duration string) {
	l.lastCallState = state
	l.lastPeerNick = peerNick
}
func (l *testCoreListener) OnCallAudioActivity(isMeSpeaking bool, isPeerSpeaking bool, myLevel int, peerLevel int) {
}
func (l *testCoreListener) OnP2PTransferUpdate(fileId string, status string, progress float64, speed string) {
}
func (l *testCoreListener) OnNetworkChanged(netName string, onionAddr string, torConnected bool) {}
func (l *testCoreListener) OnLogMessage(level string, message string)                             {}

func TestCoreEngineLifecycle(t *testing.T) {
	tmpDir, err := os.MkdirTemp("", "core_test_*")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(tmpDir)

	eng := NewEmptyEngine()
	listener := &testCoreListener{}
	if err := eng.Init(tmpDir, tmpDir, listener); err != nil {
		t.Fatalf("Engine Init failed: %v", err)
	}
	defer eng.Close()

	// 1. Account Creation
	accJSON, err := eng.CreateAccount("CoreUser", "DefaultNet", "")
	if err != nil {
		t.Fatalf("CreateAccount error: %v", err)
	}
	if !strings.Contains(accJSON, "CoreUser") {
		t.Fatalf("CreateAccount unexpected output: %s", accJSON)
	}

	// 2. Profile List
	profs := eng.ListAccountsJSON()
	if !strings.Contains(profs, "CoreUser") {
		t.Fatalf("Accounts JSON must contain CoreUser: %s", profs)
	}

	// 3. Info JSON
	infoJSON := eng.GetAppInfoJSON(0)
	var appInfo AppInfo
	if err := json.Unmarshal([]byte(infoJSON), &appInfo); err != nil {
		t.Fatalf("GetAppInfoJSON invalid JSON: %v", err)
	}
	if appInfo.Nickname != "CoreUser" {
		t.Fatalf("Expected appInfo nick CoreUser, got %s", appInfo.Nickname)
	}

	// 4. Conferences / Areas
	areasJSON := eng.GetAreasJSON()
	if !strings.Contains(areasJSON, "NOSTR.GENERAL") {
		t.Fatalf("Areas JSON must contain default area: %s", areasJSON)
	}

	// 5. Contacts
	_, _ = eng.AddContact("PeerBob", "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef")
	contactsJSON := eng.GetContactsJSON()
	if !strings.Contains(contactsJSON, "PeerBob") {
		t.Fatalf("Contacts JSON must contain PeerBob: %s", contactsJSON)
	}

	// 6. Voice Scrambler
	mode := eng.GetVoiceScrambler()
	if mode != voice.ScramblerOff {
		t.Fatalf("Expected initial scrambler off, got %s", mode)
	}
	nextMode := eng.CycleVoiceScrambler()
	if nextMode != voice.ScramblerDeep {
		t.Fatalf("Expected cycle to deep, got %s", nextMode)
	}

	// 7. Secret Groups API
	createSG := eng.SecretGroupCreate("Core Secret Ops")
	if strings.Contains(createSG, "error") {
		t.Fatalf("SecretGroupCreate failed: %s", createSG)
	}
	sgList := eng.SecretGroupsListJSON()
	if !strings.Contains(sgList, "Core Secret Ops") {
		t.Fatalf("SecretGroupsListJSON must contain group: %s", sgList)
	}

	// Extract group ID
	var grpMap map[string]interface{}
	_ = json.Unmarshal([]byte(createSG), &grpMap)
	groupID, _ := grpMap["id"].(string)

	joinRes := eng.SecretGroupJoinVoice(groupID)
	if !strings.Contains(joinRes, `"is_connected":true`) {
		t.Fatalf("SecretGroupJoinVoice failed: %s", joinRes)
	}

	stJSON := eng.SecretGroupVoiceStateJSON()
	if !strings.Contains(stJSON, `"is_connected":true`) {
		t.Fatalf("SecretGroupVoiceStateJSON must report is_connected=true: %s", stJSON)
	}

	leaveRes := eng.SecretGroupLeaveVoice()
	if !strings.Contains(leaveRes, "ok") {
		t.Fatalf("SecretGroupLeaveVoice failed: %s", leaveRes)
	}
}

func TestCoreAudioBuffering(t *testing.T) {
	eng := NewEmptyEngine()
	// When client is nil
	eng.PushAudioInput([]byte{0, 1, 2, 3})
	out := eng.PollAudioOutput()
	if out != nil {
		t.Fatalf("Expected nil audio output when no call active, got %d bytes", len(out))
	}
}

func TestCoreDuplicateContactsDisambiguationAndResolution(t *testing.T) {
	tmpDir, err := os.MkdirTemp("", "core_dupe_test_*")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(tmpDir)

	eng := NewEmptyEngine()
	listener := &testCoreListener{}
	if err := eng.Init(tmpDir, tmpDir, listener); err != nil {
		t.Fatalf("Engine Init failed: %v", err)
	}
	defer eng.Close()

	_, err = eng.CreateAccount("HostAlice", "DefaultNet", "")
	if err != nil {
		t.Fatalf("CreateAccount error: %v", err)
	}

	pk1 := "1111111111111111111111111111111111111111111111111111111111111111"
	pk2 := "2222222222222222222222222222222222222222222222222222222222222222"

	eng.client.Storage.SavePeer(pk1, "mal", "contact")
	eng.client.Storage.SavePeer(pk2, "mal", "contact")

	contacts := eng.GetContacts()
	if len(contacts) != 2 {
		t.Fatalf("Expected 2 contacts, got %d", len(contacts))
	}

	// Verify both contacts have disambiguated suffixes
	has1 := false
	has2 := false
	for _, c := range contacts {
		if strings.Contains(c.Nick, "111111") {
			has1 = true
		}
		if strings.Contains(c.Nick, "222222") {
			has2 = true
		}
	}
	if !has1 || !has2 {
		t.Errorf("Expected both duplicate contacts to be disambiguated with pubkey prefixes: %+v", contacts)
	}

	// Make pk2 online
	eng.client.TouchPeerActivity(pk2)
	resolved := eng.ResolveTargetPubkey("mal")
	if resolved != pk2 {
		t.Errorf("Expected ResolveTargetPubkey to prioritize ONLINE peer %s, got %s", pk2, resolved)
	}

	// Test suffix resolution
	resolvedWithSuffix := eng.ResolveTargetPubkey("mal (111111)")
	if resolvedWithSuffix != pk1 {
		t.Errorf("Expected ResolveTargetPubkey with suffix to resolve to %s, got %s", pk1, resolvedWithSuffix)
	}

	// Delete pk1
	ok, msg := eng.DeleteContact(pk1)
	if !ok {
		t.Fatalf("DeleteContact failed: %s", msg)
	}
	contactsAfter := eng.GetContacts()
	if len(contactsAfter) != 1 {
		t.Fatalf("Expected 1 contact remaining after delete, got %d", len(contactsAfter))
	}
	if contactsAfter[0].PubKey != pk2 {
		t.Errorf("Expected remaining contact to be pk2, got %s", contactsAfter[0].PubKey)
	}
}

func TestCreateAccountWithCollisionAndImportKey(t *testing.T) {
	tmpDir, err := os.MkdirTemp("", "core_collision_test_*")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(tmpDir)

	eng := NewEmptyEngine()
	listener := &testCoreListener{}
	if err := eng.Init(tmpDir, tmpDir, listener); err != nil {
		t.Fatalf("Engine Init failed: %v", err)
	}
	defer eng.Close()

	// Simulate existing discovered user 'mallory' on Nostr BBS mesh
	eng.cachedUsers["mallory"] = onboarding.DiscoveredUser{
		Nick:   "mallory",
		PubKey: "3333333333333333333333333333333333333333333333333333333333333333",
		Npub:   "npub1mallorytest",
		Source: "Nostr BBS network",
	}

	// 1. Re-registering 'mallory' MUST NOT fail even though it exists on the mesh
	accJSON, err := eng.CreateAccount("mallory", "DefaultNet", "")
	if err != nil {
		t.Fatalf("CreateAccount should succeed even when nickname exists on mesh, got error: %v", err)
	}
	if !strings.Contains(accJSON, "mallory") {
		t.Fatalf("CreateAccount output must contain mallory, got: %s", accJSON)
	}

	// 2. Importing a profile with custom private key (both hex and nsec1)
	testPrivBytes := make([]byte, 32)
	for i := range testPrivBytes {
		testPrivBytes[i] = byte(i + 1)
	}
	validNsec := crypto.GetNsec(testPrivBytes)
	accWithKeyJSON, err := eng.CreateAccountWithKey("bob_restored", validNsec, "DefaultNet", "")
	if err != nil {
		t.Fatalf("CreateAccountWithKey failed: %v", err)
	}
	if !strings.Contains(accWithKeyJSON, "bob_restored") {
		t.Fatalf("Expected bob_restored in account JSON: %s", accWithKeyJSON)
	}
	if !strings.Contains(accWithKeyJSON, "npub1") {
		t.Fatalf("Expected npub1 in account JSON: %s", accWithKeyJSON)
	}
}

func TestApiChatHistoryByNicknameFallback(t *testing.T) {
	tmpDir, err := os.MkdirTemp("", "core_chat_nick_test_*")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(tmpDir)

	eng := NewEmptyEngine()
	listener := &testCoreListener{}
	if err := eng.Init(tmpDir, tmpDir, listener); err != nil {
		t.Fatalf("Engine Init failed: %v", err)
	}
	defer eng.Close()

	_, err = eng.CreateAccount("HostMallory", "DefaultNet", "")
	if err != nil {
		t.Fatalf("CreateAccount error: %v", err)
	}

	alicePK := "914f19caae8306d1ce833e07570e37a9bbac8f16cca946b3fc0e1773bc788b8e"
	aliceNick := "alice"

	// 1. Save an incoming message from Alice
	inMsg := &models.Message{
		ID:       "msg_in_alice_nick_1",
		From:     aliceNick,
		FromPK:   alicePK,
		To:       "HostMallory",
		Body:     "Hello Mallory by nick!",
		TS:       1790000000,
		IsE2E:    true,
		PeerPK:   alicePK,
		PeerNick: aliceNick,
		Status:   "sent",
	}
	eng.client.InsertMessageIntoThreads(inMsg)

	// 2. Open chat using nickname ONLY ("alice")
	res := eng.GetChatHistoryResponse("e2e", "alice")
	if !res.OK {
		t.Fatalf("Expected res.OK=true, got error: %s", res.Error)
	}
	if res.Error != "" {
		t.Fatalf("Expected no error, got: %s", res.Error)
	}
	if len(res.Messages) != 1 {
		t.Fatalf("Expected 1 message returned, got %d", len(res.Messages))
	}
	if res.Messages[0].Body != "Hello Mallory by nick!" {
		t.Fatalf("Expected 'Hello Mallory by nick!', got: %s", res.Messages[0].Body)
	}
	if res.TargetPK != alicePK {
		t.Fatalf("Expected TargetPK to be derived as %s, got: %s", alicePK, res.TargetPK)
	}

	// 3. Send reply using nickname ONLY ("alice")
	if err := eng.SendChatMessage("e2e", "alice", "Reply back to alice", ""); err != nil {
		t.Fatalf("SendChatMessage by nick failed: %v", err)
	}

	// 4. Reload history by nickname
	resAfter := eng.GetChatHistoryResponse("e2e", "alice")
	if len(resAfter.Messages) != 2 {
		t.Fatalf("Expected 2 messages after reply, got %d", len(resAfter.Messages))
	}
}

func TestGroupChatSendAndReceiveHistory(t *testing.T) {
	tmpDir, err := os.MkdirTemp("", "core_group_chat_test_*")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(tmpDir)

	eng := NewEmptyEngine()
	listener := &testCoreListener{}
	if err := eng.Init(tmpDir, tmpDir, listener); err != nil {
		t.Fatalf("Engine Init failed: %v", err)
	}
	defer eng.Close()

	_, err = eng.CreateAccount("GroupChatUser", "DefaultNet", "")
	if err != nil {
		t.Fatalf("CreateAccount error: %v", err)
	}

	area := "NOSTR.GENERAL"
	chatText := "Hello to all conference members!"

	// 1. Send group chat message via SendChatMessage
	if err := eng.SendChatMessage("group", area, chatText, ""); err != nil {
		t.Fatalf("SendChatMessage failed: %v", err)
	}

	// 2. Query chat history via GetChatHistoryResponse
	hist := eng.GetChatHistoryResponse("group", area)
	if !hist.OK {
		t.Fatalf("Expected hist.OK=true, got error: %s", hist.Error)
	}
	if len(hist.Messages) == 0 {
		t.Fatalf("Expected at least 1 group chat message in history, got 0")
	}

	found := false
	for _, m := range hist.Messages {
		if strings.Contains(m.Body, "Hello to all conference members!") {
			found = true
			if !m.IsMe {
				t.Errorf("Expected IsMe=true for sent group chat message")
			}
			break
		}
	}
	if !found {
		t.Fatalf("Sent message was not found in group chat history!")
	}

	// 3. Receive an incoming message with subject="Chat" from a peer
	peerPriv := make([]byte, 32)
	peerPriv[30] = 0x11
	peerPriv[31] = 0x22
	peerPub, _ := crypto.PubKeyGen(peerPriv)
	peerPK := hex.EncodeToString(peerPub)

	ev := &models.Event{
		PubKey:    peerPK,
		CreatedAt: 1793766000,
		Kind:      42,
		Tags: [][]string{
			{"subject", "Chat"},
			{"nick", "RemotePeer"},
			{"area", area},
			{"to", "All"},
		},
		Content: "Reply from remote participant",
	}
	crypto.MustSignEventForTest(ev, peerPriv)

	eng.client.HandleIncomingEvent(ev)

	// 4. Verify that the incoming message is recognized as group chat and appears in history
	hist2 := eng.GetChatHistoryResponse("group", area)
	peerFound := false
	for _, m := range hist2.Messages {
		if strings.Contains(m.Body, "Reply from remote participant") {
			peerFound = true
			if m.IsMe {
				t.Errorf("Expected IsMe=false for peer group chat message")
			}
			if m.From != "RemotePeer" {
				t.Errorf("Expected From='RemotePeer', got: %s", m.From)
			}
			break
		}
	}
	if !peerFound {
		t.Fatalf("Incoming message with subject='Chat' was not recognized in group chat history!")
	}
}


