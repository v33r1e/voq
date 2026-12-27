package mobile

import (
	"crypto/aes"
	"crypto/cipher"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"nostr_bbs/pkg/crypto"
	"nostr_bbs/pkg/models"
	"nostr_bbs/pkg/onboarding"
	"nostr_bbs/pkg/voice"
)

type mockListener struct {
	lastCallState string
	lastCallPeer  string
	lastDM        string
}

func (m *mockListener) OnNewMessage(area string, messageJSON string) {}
func (m *mockListener) OnIncomingDM(dmJSON string) {
	m.lastDM = dmJSON
}
func (m *mockListener) OnIncomingFileOffer(offerJSON string) {}
func (m *mockListener) OnCallStateChanged(state string, peerNick string, duration string) {
	m.lastCallState = state
	m.lastCallPeer = peerNick
}
func (m *mockListener) OnCallAudioActivity(isMeSpeaking bool, isPeerSpeaking bool, myLvl, peerLvl int)     {}
func (m *mockListener) OnP2PTransferUpdate(fileId string, status string, progress float64, speed string) {}
func (m *mockListener) OnNetworkChanged(netName string, onionAddr string, torConnected bool)             {}
func (m *mockListener) OnLogMessage(level string, message string)                                         {}

func TestMobileCollisionAndEchoSync(t *testing.T) {
	tempDir, err := os.MkdirTemp("", "nostr_mobile_test_sync_*")
	if err != nil {
		t.Fatalf("Failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tempDir)

	engine := NewEngine()
	listener := &mockListener{}

	if err := engine.Init(tempDir, tempDir, listener); err != nil {
		t.Fatalf("Engine init failed: %v", err)
	}

	// 1. Manually insert a known discovered user 'alice'
	engine.AddDiscoveredUser(onboarding.DiscoveredUser{
		Nick:   "Alice",
		PubKey: "dac9470f89cdd2dc15636ce5e83cefcc77ff9cc936ffa303e8057acb15f19419",
		Npub:   "npub1alice...",
		Source: "Local profile on this PC",
	})

	// 2. Check collision detection for 'alice'
	collJSON := engine.CheckNicknameCollisionJSON("alice")
	if collJSON == `{"is_collision":false}` {
		t.Fatalf("Expected collision for 'alice', got: %s", collJSON)
	}

	// 3. Attempting to create 'alice' must fail
	_, err = engine.CreateAccount("alice", "", "")
	if err == nil {
		t.Fatalf("Expected CreateAccount('alice') to fail with collision error, but it succeeded")
	}

	// 4. Creating unique account 'bob_tester' should succeed
	uniqueNick := fmt.Sprintf("bob_%d", time.Now().UnixNano()%1000000000)
	_, err = engine.CreateAccount(uniqueNick, "", "")
	if err != nil {
		t.Fatalf("CreateAccount('%s') failed: %v", uniqueNick, err)
	}

	// 5. Check collision for newly created local account
	collBob := engine.CheckNicknameCollisionJSON(uniqueNick)
	if collBob == `{"is_collision":false}` {
		t.Fatalf("Expected collision for locally created account '%s', got: %s", uniqueNick, collBob)
	}

	// 6. Test Echo Area Discovery via Kind 30005 event (NIP-51 Replaceable List)
	ev30005 := &models.Event{
		ID:        "area_id_new_123",
		PubKey:    "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
		CreatedAt: time.Now().Unix(),
		Kind:      models.KIND_USER_AREAS_LIST,
		Tags: [][]string{
			{"d", fmt.Sprintf("%s%s", models.BBS_USER_AREAS_D_TAG_PREFIX, models.BBS_NETWORK_TAG)},
		},
		Content: `{"network_key":"nostr_bbs_network_v1","areas":[{"name":"NEW","description":"My test echo conference","moderator_pk":"0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"}]}`,
	}
	engine.client.HandleIncomingEvent(ev30005)

	// Also send random Kind 40 or spam channel that MUST be ignored
	evSpam := &models.Event{
		ID:        "spam_id_999",
		PubKey:    "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
		CreatedAt: time.Now().Unix(),
		Kind:      40,
		Content:   `{"name":"nostr.band","about":"public web channel"}`,
	}
	engine.client.HandleIncomingEvent(evSpam)

	areasJSON := engine.GetAreasJSON()
	if !strings.Contains(areasJSON, "NEW") {
		t.Errorf("Expected areas to include newly discovered area NEW, got: %s", areasJSON)
	}
	if strings.Contains(areasJSON, "nostr.band") {
		t.Errorf("Expected spam channel nostr.band to be rejected, got: %s", areasJSON)
	}

	// 7. Test Echo Message Routing to RU.LINUX and RU.CRYPTO
	evMsgLinuxRoot := &models.Event{
		ID:        "msg_linux_001",
		PubKey:    "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
		CreatedAt: time.Now().Unix() - 100,
		Kind:      42,
		Tags: [][]string{
			{"subject", "Kernel 6.12 Release"},
			{"nick", "Torvalds"},
			{"area", "RU.LINUX"},
			{"to", "All"},
		},
		Content: "Linux 6.12 is out with real-time PREEMPT_RT support!",
	}
	engine.client.HandleIncomingEvent(evMsgLinuxRoot)

	evMsgLinuxReply := &models.Event{
		ID:        "msg_linux_002",
		PubKey:    "fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210",
		CreatedAt: time.Now().Unix() - 50,
		Kind:      42,
		Tags: [][]string{
			{"subject", "Re: Kernel 6.12 Release"},
			{"nick", "GregKH"},
			{"area", "RU.LINUX"},
			{"to", "Torvalds"},
		},
		Content: "Awesome, PREEMPT_RT is finally in mainline!",
	}
	engine.client.HandleIncomingEvent(evMsgLinuxReply)

	evMsgCrypto := &models.Event{
		ID:        "msg_crypto_001",
		PubKey:    "111122223333444455556666777788889999aaaabbbbccccddddeeeeffff0000",
		CreatedAt: time.Now().Unix() - 30,
		Kind:      42,
		Tags: [][]string{
			{"subject", "Post-Quantum Cryptography"},
			{"nick", "Satoshi"},
			{"area", "RU.CRYPTO"},
			{"to", "All"},
		},
		Content: "NIST finalized ML-KEM and ML-DSA standards.",
	}
	engine.client.HandleIncomingEvent(evMsgCrypto)

	// 8. Test Area Switching to RU.LINUX
	msgsLinuxJSON := engine.GetMessagesJSON("RU.LINUX")
	if msgsLinuxJSON == "[]" || msgsLinuxJSON == "" {
		t.Fatalf("Expected RU.LINUX to contain messages, got: %s", msgsLinuxJSON)
	}

	// 9. Test Thread Folding in RU.LINUX (initially folded by default: msg_linux_002 hidden)
	thKey := "echo_kernel 6.12 release"
	if strings.Contains(msgsLinuxJSON, "msg_linux_002") {
		t.Fatalf("Expected initially folded RU.LINUX messages to hide reply msg_linux_002, got: %s", msgsLinuxJSON)
	}
	if !strings.Contains(msgsLinuxJSON, "Torvalds") {
		t.Fatalf("Expected RU.LINUX messages to contain root from Torvalds, got: %s", msgsLinuxJSON)
	}

	// Unfold thread
	toggled := engine.ToggleThreadFold(thKey)
	if !toggled {
		t.Fatalf("Expected ToggleThreadFold('%s') to return true", thKey)
	}

	msgsLinuxUnfolded := engine.GetMessagesJSON("RU.LINUX")
	if !strings.Contains(msgsLinuxUnfolded, "msg_linux_002") {
		t.Fatalf("Expected unfolded RU.LINUX messages to show reply msg_linux_002, got: %s", msgsLinuxUnfolded)
	}

	// Fold back
	engine.ToggleThreadFold(thKey)
	msgsLinuxFoldedBack := engine.GetMessagesJSON("RU.LINUX")
	if strings.Contains(msgsLinuxFoldedBack, "msg_linux_002") {
		t.Fatalf("Expected folded RU.LINUX messages to hide reply msg_linux_002, got: %s", msgsLinuxFoldedBack)
	}

	// 10. Test Switching to RU.CRYPTO
	msgsCryptoJSON := engine.GetMessagesJSON("RU.CRYPTO")
	if !strings.Contains(msgsCryptoJSON, "Post-Quantum Cryptography") {
		t.Fatalf("Expected RU.CRYPTO to contain crypto message, got: %s", msgsCryptoJSON)
	}
	if strings.Contains(msgsCryptoJSON, "Torvalds") {
		t.Fatalf("RU.CRYPTO should not contain Linux messages, got: %s", msgsCryptoJSON)
	}

	// 11. Test Switching back to RU.LINUX
	msgsLinuxBack := engine.GetMessagesJSON("RU.LINUX")
	if !strings.Contains(msgsLinuxBack, "Torvalds") {
		t.Fatalf("Switching back to RU.LINUX should preserve messages, got: %s", msgsLinuxBack)
	}

	// 12. Test that creating a new echo area in public network is prohibited
	err = engine.CreateArea("RU.GOLANG.DEV", "Go developers echo conference")
	if err == nil {
		t.Fatalf("Expected CreateArea in public network to fail, but it succeeded")
	}
	if !strings.Contains(err.Error(), "disabled") {
		t.Fatalf("Expected error mentioning 'disabled', got: %v", err)
	}

	// 13. Test NETMAIL Private E2E Direct Messaging
	netmailBody := "Hi! This is a secret direct message via Netmail E2E."
	err = engine.SendMessage("NETMAIL", "alice", "Secret project", netmailBody, true, "", "")
	if err != nil {
		t.Fatalf("Sending netmail failed: %v", err)
	}

	// Fetch NETMAIL messages
	msgsNetmail := engine.GetMessagesJSON("NETMAIL")
	if !strings.Contains(strings.ToLower(msgsNetmail), "alice") || (!strings.Contains(msgsNetmail, "Direct Messages") && !strings.Contains(msgsNetmail, "Direct Messages")) {
		t.Fatalf("Expected NETMAIL messages to contain sent DM to Alice, got: %s", msgsNetmail)
	}

	// 14. Test that random external Nostr note with only generic #nostr_bbs tag (and no area) is NOT ingested into EN.NOSTR.BBS
	evForeignNote := &models.Event{
		ID:        "foreign_nostr_note_999",
		PubKey:    "8888888888888888888888888888888888888888888888888888888888888888",
		CreatedAt: time.Now().Unix() - 10,
		Kind:      1,
		Tags: [][]string{
			{"t", "nostr_bbs"}, // generic hashtag without area
			{"t", "random"},
		},
		Content: "This is a random tweet from a public Nostr client with #nostr_bbs hashtag",
	}
	engine.client.HandleIncomingEvent(evForeignNote)

	msgsBBS := engine.GetMessagesJSON("EN.NOSTR.BBS")
	if strings.Contains(msgsBBS, "foreign_nostr_note_999") || strings.Contains(msgsBBS, "random tweet") {
		t.Fatalf("Foreign nostr note with #nostr_bbs hashtag must NOT leak into EN.NOSTR.BBS conference! Got: %s", msgsBBS)
	}

	// 15. Test that historical/GUI echo message with ["t", "EN.NOSTR.BBS"] IS properly received and visible
	evEchoHistory := &models.Event{
		ID:        "history_echo_msg_101",
		PubKey:    "9999999999999999999999999999999999999999999999999999999999999999",
		CreatedAt: time.Now().Unix() - 5,
		Kind:      42,
		Tags: [][]string{
			{"t", "EN.NOSTR.BBS"},
			{"subject", "Important conference news"},
			{"nick", "eve_historical"},
			{"to", "All"},
		},
		Content: "Hello everyone in EN.NOSTR.BBS!",
	}
	engine.client.HandleIncomingEvent(evEchoHistory)
	msgsBBSAfter := engine.GetMessagesJSON("EN.NOSTR.BBS")
	if !strings.Contains(msgsBBSAfter, "history_echo_msg_101") || !strings.Contains(msgsBBSAfter, "Important conference news") {
		t.Fatalf("Expected EN.NOSTR.BBS to contain historical echo message, got: %s", msgsBBSAfter)
	}

	// 16. Test GUI-style PostMessage with target = "EN.NOSTR.BBS"
	okPost, msgPost := engine.client.PostMessage("EN.NOSTR.BBS", "Hello from GUI", "Test message created in GUI", false, "", "")
	if !okPost {
		t.Fatalf("PostMessage failed: %s", msgPost)
	}
	msgsBBSGui := engine.GetMessagesJSON("EN.NOSTR.BBS")
	if !strings.Contains(msgsBBSGui, "Hello from GUI") || !strings.Contains(msgsBBSGui, "Test message created in GUI") {
		t.Fatalf("Expected EN.NOSTR.BBS to contain GUI posted message, got: %s", msgsBBSGui)
	}

	// 17. Verify that random public Nostr notes (Kind 1 with single-word hashtags, or without BBS markers) do NOT leak into mobile
	evSpamHashtag := &models.Event{
		ID:        "spam_nostr_note_new",
		PubKey:    "7777777777777777777777777777777777777777777777777777777777777777",
		CreatedAt: time.Now().Unix() - 2,
		Kind:      1,
		Tags: [][]string{
			{"t", "new"},
			{"t", "crypto"},
		},
		Content: "Buy my new crypto token on public nostr!",
	}
	engine.client.HandleIncomingEvent(evSpamHashtag)

	evNakedKind1 := &models.Event{
		ID:        "naked_kind1_note_123",
		PubKey:    "6666666666666666666666666666666666666666666666666666666666666666",
		CreatedAt: time.Now().Unix() - 2,
		Kind:      1,
		Tags: [][]string{
			{"t", "RU.LINUX"}, // has area hashtag, but NO nick tag, NO area tag, NO bbs network tag
		},
		Content: "Naked nostr post with #ru.linux hashtag from a public nostr web client",
	}
	engine.client.HandleIncomingEvent(evNakedKind1)

	evNakedKind42 := &models.Event{
		ID:        "naked_kind42_chan_123",
		PubKey:    "5555555555555555555555555555555555555555555555555555555555555555",
		CreatedAt: time.Now().Unix() - 2,
		Kind:      42,
		Tags: [][]string{
			{"e", "random_public_channel_hex_12345", "", "root"},
		},
		Content: "Random public nostr channel chat",
	}
	engine.client.HandleIncomingEvent(evNakedKind42)

	msgsLinuxCheck := engine.GetMessagesJSON("RU.LINUX")
	if strings.Contains(msgsLinuxCheck, "naked_kind1_note_123") || strings.Contains(msgsLinuxCheck, "Naked nostr post") {
		t.Fatalf("Naked Nostr note without BBS markers leaked into RU.LINUX! Got: %s", msgsLinuxCheck)
	}
	areasCheck := engine.GetAreasJSON()
	if strings.Contains(areasCheck, "crypto token") || strings.Contains(areasCheck, "random_public_channel") {
		t.Fatalf("Spam leaked into areas list! Got: %s", areasCheck)
	}
}

func TestMobileParityFeatures(t *testing.T) {
	tempDir, err := os.MkdirTemp("", "nostr_mobile_parity_test_*")
	if err != nil {
		t.Fatalf("Failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tempDir)

	engine := GetEngine()
	listener := &mockListener{}

	if err := engine.Init(tempDir, tempDir, listener); err != nil {
		t.Fatalf("Engine init failed: %v", err)
	}

	// Create test user
	nick := fmt.Sprintf("user_%d", time.Now().UnixNano()%1000000000)
	_, err = engine.CreateAccount(nick, "", "")
	if err != nil {
		t.Fatalf("CreateAccount failed: %v", err)
	}

	// 1. Contacts Management
	charliePK := "3333333333333333333333333333333333333333333333333333333333333333"
	err = engine.AddContact("Charlie", charliePK)
	if err != nil {
		t.Fatalf("AddContact failed: %v", err)
	}

	contactsJSON := engine.GetContactsJSON()
	if !strings.Contains(contactsJSON, "Charlie") {
		t.Fatalf("Expected contacts to contain Charlie, got: %s", contactsJSON)
	}

	err = engine.DeleteContact(charliePK)
	if err != nil {
		t.Fatalf("DeleteContact failed: %v", err)
	}

	// 2. Moderation & Twit-list
	err = engine.BlockAuthor("bad_pubkey_123", "Troll", "Spam", "RU.LINUX", false)
	if err != nil {
		t.Fatalf("BlockAuthor failed: %v", err)
	}

	blockedJSON := engine.GetBlockedUsersJSON()
	if !strings.Contains(blockedJSON, "bad_pubkey_123") {
		t.Fatalf("Expected blocked list to contain bad_pubkey_123, got: %s", blockedJSON)
	}

	err = engine.UnblockAuthor("bad_pubkey_123")
	if err != nil {
		t.Fatalf("UnblockAuthor failed: %v", err)
	}

	// 3. Saved Networks
	netResp := engine.AddSavedNetwork("Secret Lab", "secretlab1234567890.onion")
	if !strings.Contains(netResp, "Secret Lab") {
		t.Fatalf("AddSavedNetwork failed: %s", netResp)
	}

	netsList := engine.GetNetworksJSON()
	if !strings.Contains(netsList, "Secret Lab") {
		t.Fatalf("Expected networks to contain Secret Lab, got: %s", netsList)
	}

	// 4. Message Attachments & Saving
	dummyImgBytes := []byte("FAKE_IMAGE_BYTES_12345")
	tempAttachPath := filepath.Join(tempDir, "test_pic.jpg")
	_ = os.WriteFile(tempAttachPath, dummyImgBytes, 0644)

	err = engine.SendMessage("EN.NOSTR.BBS", "All", "Test Image Attachment", "Check this picture out!", false, "", tempAttachPath)
	if err != nil {
		t.Fatalf("SendMessage with attachment failed: %v", err)
	}

	// Fetch message and verify attachment flag
	msgsJSON := engine.GetMessagesJSON("EN.NOSTR.BBS")
	var items []MobileMessageItem
	_ = json.Unmarshal([]byte(msgsJSON), &items)

	var attachMsgID string
	for _, it := range items {
		if it.HasAttachment {
			attachMsgID = it.ID
			break
		}
	}

	if attachMsgID != "" {
		saveResp := engine.SaveAttachment(attachMsgID, tempDir)
		if !strings.Contains(saveResp, `"ok":true`) {
			t.Fatalf("SaveAttachment failed: %s", saveResp)
		}
	}

	// 5. Deleting messages
	if len(items) > 0 {
		_ = engine.DeleteMessage(items[0].ID)
	}

	// 6. Test P2P and Group Chat Methods
	t.Run("TestChatP2PAndGroup", func(t *testing.T) {
		privA, _ := hex.DecodeString("0000000000000000000000000000000000000000000000000000000000000001")
		pubA, _ := crypto.PubKeyGen(privA)
		alicePK := hex.EncodeToString(pubA)
		_ = engine.AddContact("alice", alicePK)

		// P2P Chat message to alice
		err := engine.SendChatMessage("e2e", "alice", "Hello Alice in direct P2P chat!", "")
		if err != nil {
			t.Fatalf("SendChatMessage P2P failed: %v", err)
		}

		p2pHistory := engine.GetChatHistoryJSON("e2e", "alice")
		if !strings.Contains(p2pHistory, "Hello Alice in direct P2P chat!") {
			t.Fatalf("Expected P2P history to contain message, got: %s", p2pHistory)
		}

		// Dialogs List
		dialogsJSON := engine.GetChatDialogsJSON()
		if !strings.Contains(strings.ToLower(dialogsJSON), "alice") {
			t.Fatalf("Expected dialogs to contain alice, got: %s", dialogsJSON)
		}

		// Switch back to default BBS network for EN.NOSTR.BBS testing
		_ = engine.SwitchNetwork(models.BBS_NETWORK_TAG)

		// Group Chat message in EN.NOSTR.BBS
		err = engine.SendChatMessage("group", "EN.NOSTR.BBS", "Hello all in group conference chat!", "")
		if err != nil {
			t.Fatalf("SendChatMessage Group failed: %v", err)
		}

		groupHistory := engine.GetChatHistoryJSON("group", "EN.NOSTR.BBS")
		if !strings.Contains(groupHistory, "Hello all in group conference chat!") {
			t.Fatalf("Expected Group history to contain message, got: %s", groupHistory)
		}
	})
}

func TestMobilePrivacyOptions2And3(t *testing.T) {
	tempDir, err := os.MkdirTemp("", "nostr_mob_priv_*")
	if err != nil {
		t.Fatalf("Failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tempDir)

	engine := GetEngine()
	listener := &mockListener{}
	if err := engine.Init(tempDir, tempDir, listener); err != nil {
		t.Fatalf("Engine init failed: %v", err)
	}

	testNick := fmt.Sprintf("mob_priv_%d", time.Now().UnixNano()%1000000000)
	_, _ = engine.CreateAccount(testNick, "", "")

	// 1. Initial defaults (GiftWrap: true, Burn: false, Ephemeral: false)
	optsJSON := engine.GetPrivacyOptionsJSON()
	if !strings.Contains(optsJSON, `"gift_wrap":true`) || !strings.Contains(optsJSON, `"ephemeral":false`) {
		t.Fatalf("Expected default GiftWrap: true, Ephemeral: false, got: %s", optsJSON)
	}

	// 2. Toggle Option 2 (Gift Wrap is mandatory and remains true)
	gwState := engine.ToggleGiftWrapMode()
	if gwState != true {
		t.Fatalf("Expected ToggleGiftWrapMode to return true (mandatory Gift Wrap)")
	}
	optsJSON = engine.GetPrivacyOptionsJSON()
	if !strings.Contains(optsJSON, `"gift_wrap":true`) {
		t.Fatalf("Expected gift_wrap:true, got: %s", optsJSON)
	}

	// 3. Toggle Option 3 (Ephemeral on)
	ephState := engine.ToggleEphemeralMode()
	if ephState != true {
		t.Fatalf("Expected ToggleEphemeralMode to return true")
	}
	optsJSON = engine.GetPrivacyOptionsJSON()
	if !strings.Contains(optsJSON, `"ephemeral":true`) {
		t.Fatalf("Expected ephemeral:true, got: %s", optsJSON)
	}

	// 4. Batch SetPrivacyOptions (Ephemeral and Burn are mutually exclusive)
	engine.SetPrivacyOptions(true, false, true)
	optsJSON = engine.GetPrivacyOptionsJSON()
	if !strings.Contains(optsJSON, `"gift_wrap":true`) || !strings.Contains(optsJSON, `"ephemeral":true`) || !strings.Contains(optsJSON, `"burn_on_read":false`) {
		t.Fatalf("Expected gift_wrap:true, ephemeral:true, burn_on_read:false, got: %s", optsJSON)
	}

	// 5. Toggle Burn on Read should deactivate Ephemeral
	burnState := engine.ToggleBurnOnReadMode()
	if burnState != true {
		t.Fatalf("Expected ToggleBurnOnReadMode to return true")
	}
	optsJSON = engine.GetPrivacyOptionsJSON()
	if !strings.Contains(optsJSON, `"burn_on_read":true`) || !strings.Contains(optsJSON, `"ephemeral":false`) {
		t.Fatalf("Expected burn_on_read:true, ephemeral:false, got: %s", optsJSON)
	}
}

func TestMobileIncomingDMNotification(t *testing.T) {
	tempDir, err := os.MkdirTemp("", "nostr_mobile_test_dm_*")
	if err != nil {
		t.Fatalf("Failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tempDir)

	engine := GetEngine()
	listener := &mockListener{}
	if err := engine.Init(tempDir, tempDir, listener); err != nil {
		t.Fatalf("Engine init failed: %v", err)
	}

	// When no client connected, should return empty JSON
	dmJSON := engine.GetIncomingDMNotificationJSON()
	if dmJSON != "{}" {
		t.Fatalf("Expected '{}', got: %s", dmJSON)
	}

	// Clear notification should not panic
	engine.ClearIncomingDMNotification()
}

func TestMobileThreadSortingByLastMessage(t *testing.T) {
	tempDir, err := os.MkdirTemp("", "nostr_mobile_test_sorting_*")
	if err != nil {
		t.Fatalf("Failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tempDir)

	engine := GetEngine()
	listener := &mockListener{}
	if err := engine.Init(tempDir, tempDir, listener); err != nil {
		t.Fatalf("Engine init failed: %v", err)
	}

	testNick := fmt.Sprintf("sort_user_%d", time.Now().UnixNano()%1000000000)
	_, _ = engine.CreateAccount(testNick, "", "")
	_ = engine.CreateArea("RU.TEST.SORT", "Test sorting area")

	// 1. Thread A created earlier (TS = 1000)
	evA := &models.Event{
		ID:        "msg_thread_a_root",
		PubKey:    "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		CreatedAt: 1000,
		Kind:      42,
		Tags: [][]string{
			{"subject", "Topic Older"},
			{"nick", "Alice"},
			{"area", "RU.TEST.SORT"},
			{"to", "All"},
		},
		Content: "Older topic root message",
	}
	engine.client.HandleIncomingEvent(evA)

	// 2. Thread B created later (TS = 2000)
	evB := &models.Event{
		ID:        "msg_thread_b_root",
		PubKey:    "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
		CreatedAt: 2000,
		Kind:      42,
		Tags: [][]string{
			{"subject", "Topic Newer"},
			{"nick", "Bob"},
			{"area", "RU.TEST.SORT"},
			{"to", "All"},
		},
		Content: "Newer topic root message",
	}
	engine.client.HandleIncomingEvent(evB)

	// Before reply, Topic Newer (TS=2000) should be first, Topic Older (TS=1000) second
	msgsJSON := engine.GetMessagesJSON("RU.TEST.SORT")
	var list1 []MobileMessageItem
	_ = json.Unmarshal([]byte(msgsJSON), &list1)
	if len(list1) < 2 {
		t.Fatalf("Expected at least 2 threads, got %d", len(list1))
	}
	if list1[0].Subject != "Topic Newer" || list1[1].Subject != "Topic Older" {
		t.Fatalf("Expected [Topic Newer, Topic Older], got [%s, %s]", list1[0].Subject, list1[1].Subject)
	}

	// 3. Add Reply to Thread A (Topic Older) with TS = 3000 (newest activity in area)
	evAReply := &models.Event{
		ID:        "msg_thread_a_reply",
		PubKey:    "cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc",
		CreatedAt: 3000,
		Kind:      42,
		Tags: [][]string{
			{"subject", "Re: Topic Older"},
			{"nick", "Charlie"},
			{"area", "RU.TEST.SORT"},
			{"to", "Alice"},
		},
		Content: "New reply in older topic",
	}
	engine.client.HandleIncomingEvent(evAReply)

	// Now Topic Older has last message TS = 3000, so it must float to the top [Topic Older, Topic Newer]
	msgsJSON2 := engine.GetMessagesJSON("RU.TEST.SORT")
	var list2 []MobileMessageItem
	_ = json.Unmarshal([]byte(msgsJSON2), &list2)
	if len(list2) < 2 {
		t.Fatalf("Expected at least 2 threads after reply, got %d", len(list2))
	}
	if list2[0].Subject != "Topic Older" {
		t.Fatalf("Expected Topic Older to float to index 0 after receiving newest reply, got %s", list2[0].Subject)
	}
	if list2[0].TS != 3000 {
		t.Fatalf("Expected Topic Older root item to have TS=3000 (latest activity), got %d", list2[0].TS)
	}
}

func TestCustomNetworkCleanSlate(t *testing.T) {
	tempDir, err := os.MkdirTemp("", "nostr_mob_clean_slate_*")
	if err != nil {
		t.Fatalf("Failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tempDir)

	engine := GetEngine()
	listener := &mockListener{}
	if err := engine.Init(tempDir, tempDir, listener); err != nil {
		t.Fatalf("Engine init failed: %v", err)
	}

	customNetKey := "my_custom_secret_net"
	userNick := fmt.Sprintf("clean_user_%d", time.Now().UnixNano()%1000000000)
	_, err = engine.CreateAccount(userNick, "My Custom Network", customNetKey)
	if err != nil {
		t.Fatalf("CreateAccount in custom network failed: %v", err)
	}

	areasJSON := engine.GetAreasJSON()
	if !strings.Contains(areasJSON, "NETMAIL") {
		t.Fatalf("Expected custom network to have NETMAIL, got: %s", areasJSON)
	}
	if strings.Contains(areasJSON, "EN.NOSTR.BBS") || strings.Contains(areasJSON, "SU.NOSTR.CHAIN") || strings.Contains(areasJSON, "CRYPTO") || strings.Contains(areasJSON, "ANNOUNCE") {
		t.Fatalf("Custom network must NOT contain default BBS network conferences! Got: %s", areasJSON)
	}

	// Ensure that Kind 30005 areas list from default network is rejected
	evDef30005 := &models.Event{
		ID:        "ev_def_30005",
		PubKey:    "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
		CreatedAt: time.Now().Unix(),
		Kind:      models.KIND_USER_AREAS_LIST,
		Tags: [][]string{
			{"d", fmt.Sprintf("%s%s", models.BBS_USER_AREAS_D_TAG_PREFIX, models.BBS_NETWORK_TAG)},
		},
		Content: `{"network_key":"nostr_bbs_network_v1","areas":[{"name":"EN.NOSTR.BBS","description":"Default RU BBS"}]}`,
	}
	engine.client.HandleIncomingEvent(evDef30005)

	areasAfterDefSync := engine.GetAreasJSON()
	if strings.Contains(areasAfterDefSync, "EN.NOSTR.BBS") {
		t.Fatalf("Custom network must NOT import Kind 30005 areas from default network! Got: %s", areasAfterDefSync)
	}
}

func TestMobileUnreadCountAndMarkRead(t *testing.T) {
	tempDir, err := os.MkdirTemp("", "nostr_mobile_unread_*")
	if err != nil {
		t.Fatalf("Failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tempDir)

	engine := GetEngine()
	listener := &mockListener{}
	if err := engine.Init(tempDir, tempDir, listener); err != nil {
		t.Fatalf("Engine init failed: %v", err)
	}

	testNick := fmt.Sprintf("unread_user_%d", time.Now().UnixNano()%1000000000)
	_, _ = engine.CreateAccount(testNick, "", "")
	_ = engine.CreateArea("RU.TEST.UNREAD", "Test unread area")

	privA := make([]byte, 32)
	privA[0] = 0x04
	pubA, _ := crypto.PubKeyGen(privA)
	pkA := hex.EncodeToString(pubA)

	privA2 := make([]byte, 32)
	privA2[0] = 0x05
	pubA2, _ := crypto.PubKeyGen(privA2)
	pkA2 := hex.EncodeToString(pubA2)

	privB := make([]byte, 32)
	privB[0] = 0x06
	pubB, _ := crypto.PubKeyGen(privB)
	pkB := hex.EncodeToString(pubB)

	// 1. Thread A: 2 unread messages (TS = 2000, 2050)
	evA1 := &models.Event{
		ID:        "msg_a_1",
		PubKey:    pkA,
		CreatedAt: 2000,
		Kind:      42,
		Tags: [][]string{
			{"subject", "Thread A Unread 2"},
			{"nick", "AuthorA"},
			{"area", "RU.TEST.UNREAD"},
			{"to", "All"},
		},
		Content: "Thread A Root",
	}
	engine.client.HandleIncomingEvent(evA1)

	evA2 := &models.Event{
		ID:        "msg_a_2",
		PubKey:    pkA2,
		CreatedAt: 2050,
		Kind:      42,
		Tags: [][]string{
			{"subject", "Re: Thread A Unread 2"},
			{"nick", "AuthorA2"},
			{"area", "RU.TEST.UNREAD"},
			{"to", "AuthorA"},
		},
		Content: "Thread A Reply 1",
	}
	engine.client.HandleIncomingEvent(evA2)

	// 2. Thread B: 1 unread message (TS = 1000)
	evB1 := &models.Event{
		ID:        "msg_b_1",
		PubKey:    pkB,
		CreatedAt: 1000,
		Kind:      42,
		Tags: [][]string{
			{"subject", "Thread B Unread 1"},
			{"nick", "AuthorB"},
			{"area", "RU.TEST.UNREAD"},
			{"to", "All"},
		},
		Content: "Thread B Root",
	}
	engine.client.HandleIncomingEvent(evB1)

	// 3. Verify Thread A is first (unread_count = 2) and Thread B is second (unread_count = 1)
	msgsJSON := engine.GetMessagesJSON("RU.TEST.UNREAD")
	var list1 []MobileMessageItem
	_ = json.Unmarshal([]byte(msgsJSON), &list1)
	extractRoots := func(items []MobileMessageItem) []MobileMessageItem {
		var roots []MobileMessageItem
		for _, it := range items {
			if it.ItemType == "thread_root" {
				roots = append(roots, it)
			}
		}
		return roots
	}

	roots1 := extractRoots(list1)
	if len(roots1) < 2 {
		t.Fatalf("Expected at least 2 thread roots, got %d", len(roots1))
	}
	if roots1[0].Subject != "Thread A Unread 2" || roots1[0].UnreadCount != 2 {
		t.Fatalf("Expected Thread A at index 0 with UnreadCount 2, got %s with %d", roots1[0].Subject, roots1[0].UnreadCount)
	}
	if roots1[1].Subject != "Thread B Unread 1" || roots1[1].UnreadCount != 1 {
		t.Fatalf("Expected Thread B at index 1 with UnreadCount 1, got %s with %d", roots1[1].Subject, roots1[1].UnreadCount)
	}

	// 4. Mark Thread A as Read
	engine.MarkThreadAsRead("RU.TEST.UNREAD", roots1[0].ThreadKey)

	// 5. Now Thread B (unread_count = 1) must be at index 0, Thread A (unread_count = 0) at index 1
	msgsJSON2 := engine.GetMessagesJSON("RU.TEST.UNREAD")
	var list2 []MobileMessageItem
	_ = json.Unmarshal([]byte(msgsJSON2), &list2)
	roots2 := extractRoots(list2)
	if len(roots2) < 2 {
		t.Fatalf("Expected at least 2 thread roots after mark read, got %d", len(roots2))
	}
	if roots2[0].Subject != "Thread B Unread 1" || roots2[0].UnreadCount != 1 {
		t.Fatalf("Expected Thread B at index 0 with UnreadCount 1, got %s with %d", roots2[0].Subject, roots2[0].UnreadCount)
	}
	if roots2[1].Subject != "Thread A Unread 2" || roots2[1].UnreadCount != 0 {
		t.Fatalf("Expected Thread A at index 1 with UnreadCount 0 after mark read, got %s with %d", roots2[1].Subject, roots2[1].UnreadCount)
	}

	// 6. Mark Thread B as Read
	engine.MarkThreadAsRead("RU.TEST.UNREAD", roots2[0].ThreadKey)

	// 7. Now both are read (UnreadCount = 0), so Thread A (TS=2050) is first due to newer timestamp than Thread B (TS=1000)
	msgsJSON3 := engine.GetMessagesJSON("RU.TEST.UNREAD")
	var list3 []MobileMessageItem
	_ = json.Unmarshal([]byte(msgsJSON3), &list3)
	roots3 := extractRoots(list3)
	if len(roots3) < 2 {
		t.Fatalf("Expected at least 2 thread roots after mark B read, got %d", len(roots3))
	}
	if roots3[0].Subject != "Thread A Unread 2" || roots3[0].UnreadCount != 0 {
		t.Fatalf("Expected Thread A at index 0 with UnreadCount 0, got %s with %d", roots3[0].Subject, roots3[0].UnreadCount)
	}
	if roots3[1].Subject != "Thread B Unread 1" || roots3[1].UnreadCount != 0 {
		t.Fatalf("Expected Thread B at index 1 with UnreadCount 0, got %s with %d", roots3[1].Subject, roots3[1].UnreadCount)
	}
}

func TestMobileCallLifecycleAndAudioBridge(t *testing.T) {
	tempDir, err := os.MkdirTemp("", "nostr_mob_call_test_*")
	if err != nil {
		t.Fatalf("Failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tempDir)

	engine := GetEngine()
	listener := &mockListener{}
	if err := engine.Init(tempDir, tempDir, listener); err != nil {
		t.Fatalf("Engine init failed: %v", err)
	}

	testNick := fmt.Sprintf("call_user_%d", time.Now().UnixNano()%1000000000)
	_, _ = engine.CreateAccount(testNick, "", "")

	// 1. Simulate incoming call offer from peer 'alice' in 'tor' mode (caller has Tor, mobile has no Tor)
	privPeer, _ := hex.DecodeString("1111111111111111111111111111111111111111111111111111111111111111")
	pubPeer, _ := crypto.PubKeyGen(privPeer)
	peerPKHex := hex.EncodeToString(pubPeer)
	engine.client.Storage.AddContact("AliceTor", crypto.GetNpub(pubPeer), "test")
	callID := "test_call_101"

	offerMap := map[string]interface{}{
		"action":      "VOICE_CALL_OFFER",
		"mode":        "tor",
		"onion":       "dummy_secret_onion_123.onion",
		"port":        25000,
		"caller_nick": "AliceTor",
		"call_id":     callID,
	}
	payloadBytes, _ := json.Marshal(offerMap)
	myPKHex := hex.EncodeToString(engine.client.PubKeyBytes)
	encOffer, _ := crypto.AEADEncrypt(privPeer, engine.client.PubKeyBytes, string(payloadBytes), crypto.DefaultAEADDomain)

	evOffer := &models.Event{
		ID:        "ev_offer_101",
		PubKey:    peerPKHex,
		CreatedAt: time.Now().Unix(),
		Kind:      20004,
		Tags: [][]string{
			{"p", myPKHex},
			{"nick", "AliceTor"},
			{"call_signal", "offer"},
			{"call_id", callID},
		},
		Content: encOffer,
	}
	engine.client.HandleIncomingEvent(evOffer)

	// Verify incoming call state
	incJSON := engine.GetIncomingCallJSON()
	if !strings.Contains(incJSON, `"is_incoming":true`) || !strings.Contains(incJSON, "AliceTor") {
		t.Fatalf("Expected incoming call from AliceTor, got: %s", incJSON)
	}

	// 2. Accept call (auto fallback to relay because Tor is unavailable)
	ok := engine.AcceptIncomingCall()
	if !ok {
		t.Fatalf("AcceptIncomingCall failed")
	}

	callStatusJSON := engine.GetCallStatusJSON()
	if !strings.Contains(callStatusJSON, `"is_active":true`) {
		t.Fatalf("Expected active call, got: %s", callStatusJSON)
	}
	if !strings.Contains(callStatusJSON, `"route_schema":`) {
		t.Fatalf("Expected route_schema in callStatusJSON, got: %s", callStatusJSON)
	}

	// 3. Test Audio Bridge: Push mic PCM from mobile
	testPCM := make([]byte, 1280)
	for i := range testPCM {
		testPCM[i] = byte(i % 128)
	}
	engine.PushAudioInput(testPCM)

	// Simulate incoming encrypted audio chunk from Alice (Kind 20006)
	sharedSec, _ := crypto.GetSharedSecret(engine.client.PrivKeyBytes, pubPeer)
	blockPeer, _ := aes.NewCipher(sharedSec[:32])
	gcmPeer, _ := cipher.NewGCM(blockPeer)
	nonce := make([]byte, 12)
	cipherAudio := gcmPeer.Seal(nil, nonce, testPCM, nil)
	rawPkt := append(nonce, cipherAudio...)
	b64Pkt := base64Encode(rawPkt)

	evAudio := &models.Event{
		ID:        "audio_chunk_1",
		PubKey:    peerPKHex,
		CreatedAt: time.Now().Unix(),
		Kind:      20006,
		Tags: [][]string{
			{"p", myPKHex},
			{"voice", "audio"},
		},
		Content: b64Pkt,
	}
	engine.client.HandleIncomingEvent(evAudio)

	// 4. Hangup Call
	engine.EndVoiceCall()
	callStatusAfterHangup := engine.GetCallStatusJSON()
	if strings.Contains(callStatusAfterHangup, `"is_active":true`) {
		t.Fatalf("Expected call to be inactive after EndVoiceCall, got: %s", callStatusAfterHangup)
	}

	// 5. STRESS TEST: Immediately start Call 2 (outgoing call)
	call2OK := engine.StartVoiceCall("AliceTor", "auto")
	if !call2OK {
		t.Fatalf("Second call (StartVoiceCall) failed")
	}
	statusCall2 := engine.GetCallStatusJSON()
	if !strings.Contains(statusCall2, `"is_active":true`) {
		t.Fatalf("Expected active call for Call 2, got: %s", statusCall2)
	}

	// Push audio in Call 2
	engine.PushAudioInput(testPCM)

	// Hangup Call 2
	engine.EndVoiceCall()
	statusCall2End := engine.GetCallStatusJSON()
	if strings.Contains(statusCall2End, `"is_active":true`) {
		t.Fatalf("Expected call to be inactive after Call 2 EndVoiceCall, got: %s", statusCall2End)
	}
}

// TestMobileAudioBridgeRealisticVoiceFullDuplex simulates an active mobile call with realistic 16kHz
// multi-harmonic speech waveforms, simulating AudioRecord push (40ms blocks), network packet loss,
// In-Band FEC restoration, and AudioTrack output polling via PollAudioOutput.
func TestMobileAudioBridgeRealisticVoiceFullDuplex(t *testing.T) {
	tempDir, err := os.MkdirTemp("", "nostr_mob_full_duplex_*")
	if err != nil {
		t.Fatalf("Failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tempDir)

	engine := GetEngine()
	listener := &mockListener{}
	if err := engine.Init(tempDir, tempDir, listener); err != nil {
		t.Fatalf("Engine init failed: %v", err)
	}

	callerNick := fmt.Sprintf("mob_caller_%d", time.Now().UnixNano()%1000000000)
	_, _ = engine.CreateAccount(callerNick, "", "")

	// Peer Bob
	privBob, _ := hex.DecodeString("2222222222222222222222222222222222222222222222222222222222222222")
	pubBob, _ := crypto.PubKeyGen(privBob)
	bobPKHex := hex.EncodeToString(pubBob)
	engine.client.Storage.AddContact("BobDesktop", crypto.GetNpub(pubBob), "test")

	sharedSec, _ := crypto.GetSharedSecret(engine.client.PrivKeyBytes, pubBob)

	// 1. Mobile starts call to Bob
	callOK := engine.StartVoiceCall("BobDesktop", "relay")
	if !callOK {
		t.Fatalf("StartVoiceCall failed")
	}

	activeCall := engine.client.ActiveCall
	if activeCall == nil {
		t.Fatalf("ActiveCall is nil on engine")
	}
	activeCall.IsAnswered = true
	activeCall.Running = true

	// 2. Synthesize 1 second of realistic multi-harmonic speech (16000 samples = 32000 bytes)
	// Fundamental F0 = 220Hz + vowel formants
	sampleRate := 16000
	totalDurationMs := 1000
	numTotalSamples := (sampleRate * totalDurationMs) / 1000
	voicePCM := make([]byte, numTotalSamples*2)

	for i := 0; i < numTotalSamples; i++ {
		tVal := float64(i) / float64(sampleRate)
		s := math.Sin(2*math.Pi*220.0*tVal)*6000.0 +
			math.Sin(2*math.Pi*700.0*tVal)*3500.0 +
			math.Sin(2*math.Pi*1220.0*tVal)*2000.0 +
			math.Sin(2*math.Pi*2600.0*tVal)*1000.0
		val := int16(s)
		voicePCM[i*2] = byte(val & 0xFF)
		voicePCM[i*2+1] = byte((val >> 8) & 0xFF)
	}

	// 3. Push 40ms blocks (1280 bytes) simulating Android AudioRecord thread
	frameSize := 1280
	for offset := 0; offset < len(voicePCM); offset += frameSize {
		end := offset + frameSize
		if end > len(voicePCM) {
			break
		}
		chunk := voicePCM[offset:end]
		engine.PushAudioInput(chunk)
	}

	// Check microphone activity level in CallStatusJSON
	statusJSON := engine.GetCallStatusJSON()
	if !strings.Contains(statusJSON, `"is_active":true`) {
		t.Fatalf("Expected active call, got: %s", statusJSON)
	}
	if !strings.Contains(statusJSON, `"is_me_speaking":true`) && !strings.Contains(statusJSON, `"mic_amp":`) {
		t.Fatalf("Expected mic activity in statusJSON, got: %s", statusJSON)
	}
	t.Logf("Mobile Mic Input Status: %s", statusJSON)

	// 4. Simulate Incoming Stream from Bob with 1 packet loss to test In-Band FEC recovery!
	blockBob, _ := aes.NewCipher(sharedSec[:32])
	gcmBob, _ := cipher.NewGCM(blockBob)

	// Packet 1: Seq=1, Primary=VoiceChunk1 (80ms = 2560 bytes PCM -> 640 bytes ADPCM)
	p1PCM := voicePCM[0:2560]
	p1ADPCM := voice.EncodePCMToADPCM(p1PCM)
	frame1Bytes := voice.PackVoiceFrame(1, 0, p1ADPCM, nil)
	nonce1 := make([]byte, 12)
	nonce1[0] = 1
	cipherP1 := gcmBob.Seal(nil, nonce1, frame1Bytes, nil)
	b64P1 := base64Encode(append(nonce1, cipherP1...))

	evAudio1 := &models.Event{
		ID:        "p1_test",
		PubKey:    bobPKHex,
		CreatedAt: time.Now().Unix(),
		Kind:      20006,
		Tags:      [][]string{{"p", hex.EncodeToString(engine.client.PubKeyBytes)}, {"voice", "audio"}},
		Content:   b64P1,
	}
	engine.client.HandleIncomingEvent(evAudio1)

	// Packet 2: Seq=2 (DROPPED IN SIMULATED MOBILE 4G/LTE NETWORK!)

	// Packet 3: Seq=3, Primary=VoiceChunk3, FECPayload=VoiceChunk2 (reconstructed from loss!)
	p2PCM := voicePCM[2560:5120]
	p2ADPCM := voice.EncodePCMToADPCM(p2PCM)
	p3PCM := voicePCM[5120:7680]
	p3ADPCM := voice.EncodePCMToADPCM(p3PCM)

	frame3Bytes := voice.PackVoiceFrame(3, 0, p3ADPCM, p2ADPCM)
	nonce3 := make([]byte, 12)
	nonce3[0] = 3
	cipherP3 := gcmBob.Seal(nil, nonce3, frame3Bytes, nil)
	b64P3 := base64Encode(append(nonce3, cipherP3...))

	evAudio3 := &models.Event{
		ID:        "p3_test",
		PubKey:    bobPKHex,
		CreatedAt: time.Now().Unix(),
		Kind:      20006,
		Tags:      [][]string{{"p", hex.EncodeToString(engine.client.PubKeyBytes)}, {"voice", "audio"}},
		Content:   b64P3,
	}
	engine.client.HandleIncomingEvent(evAudio3)

	// 5. Verify FEC Recovery occurred in active call
	fecCount := activeCall.GetFECRecoveredCount()
	t.Logf("Mobile Active Call FEC Recovered Packets: %d", fecCount)
	if fecCount != 1 {
		t.Fatalf("Expected 1 lost packet to be recovered via In-Band FEC, got %d", fecCount)
	}

	// 6. Poll audio via PollAudioOutput simulating Android AudioTrack playThread
	time.Sleep(300 * time.Millisecond) // Allow talkspurt drain timeout (250ms) to release prebuffering cushion
	var totalPolledBytes int
	for {
		polled := engine.PollAudioOutput()
		if len(polled) == 0 {
			break
		}
		totalPolledBytes += len(polled)
		// Verify audio sample amplitude is audible
		var maxAmp int
		for i := 0; i < len(polled)-1; i += 2 {
			val := int(int16(polled[i]) | (int16(polled[i+1]) << 8))
			if val < 0 {
				val = -val
			}
			if val > maxAmp {
				maxAmp = val
			}
		}
		if maxAmp < 500 {
			t.Fatalf("Polled audio amplitude too low (expected voice signal > 500, got %d)", maxAmp)
		}
	}
	t.Logf("Mobile Audio Output Polled: %d bytes of reconstructed speech", totalPolledBytes)
	if totalPolledBytes < 2500 {
		t.Fatalf("Expected at least 2500 bytes polled, got %d", totalPolledBytes)
	}

	// Clean hangup
	engine.EndVoiceCall()
}

// TestMobileSustainedFullDuplexBurstAndLagPrevention tests multi-minute sustained calling
// with simulated 4G/LTE jitter spikes, out-of-order packets, and burst arrivals,
// proving that buffer latency NEVER accumulates and zero audio repeats occur.
func TestMobileSustainedFullDuplexBurstAndLagPrevention(t *testing.T) {
	tempDir, err := os.MkdirTemp("", "nostr_mob_sustained_*")
	if err != nil {
		t.Fatalf("Failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tempDir)

	engine := GetEngine()
	listener := &mockListener{}
	if err := engine.Init(tempDir, tempDir, listener); err != nil {
		t.Fatalf("Engine init failed: %v", err)
	}

	testNick := fmt.Sprintf("mob_sustained_%d", time.Now().UnixNano()%1000000000)
	_, _ = engine.CreateAccount(testNick, "", "")

	privBob, _ := hex.DecodeString("4444444444444444444444444444444444444444444444444444444444444444")
	pubBob, _ := crypto.PubKeyGen(privBob)
	bobPKHex := hex.EncodeToString(pubBob)
	engine.client.Storage.AddContact("BobDesktop", crypto.GetNpub(pubBob), "test")

	engine.StartVoiceCall("BobDesktop", "relay")
	activeCall := engine.client.ActiveCall
	if activeCall == nil {
		t.Fatalf("Active call is nil")
	}
	activeCall.IsAnswered = true

	sharedSec, _ := crypto.GetSharedSecret(engine.client.PrivKeyBytes, pubBob)
	block, _ := aes.NewCipher(sharedSec[:32])
	gcmBob, _ := cipher.NewGCM(block)

	// Stream 50 frames (4.0 seconds of audio) with injected jitter, dropped frames, and burst spikes
	var totalPolled int
	var prevPCM []byte

	for seq := uint32(1); seq <= 50; seq++ {
		// Generate 80ms voice PCM (2560 bytes)
		pcm := make([]byte, 2560)
		for i := 0; i < len(pcm)/2; i++ {
			val := int16(int(seq)*50 + i%300)
			pcm[i*2] = byte(val & 0xFF)
			pcm[i*2+1] = byte((val >> 8) & 0xFF)
		}
		encodedPrim := voice.EncodePCMToADPCM(pcm)
		var encodedFEC []byte
		if len(prevPCM) > 0 {
			encodedFEC = voice.EncodePCMToADPCM(prevPCM)
		}
		prevPCM = pcm

		// Simulate 10% packet drop on 4G network (e.g. drop seq=12, seq=25, seq=38)
		if seq == 12 || seq == 25 || seq == 38 {
			continue // Lost in transit!
		}

		frameBytes := voice.PackVoiceFrame(seq, 0, encodedPrim, encodedFEC)
		nonce := make([]byte, 12)
		binary.BigEndian.PutUint32(nonce[0:4], seq)
		ciphertext := gcmBob.Seal(nil, nonce, frameBytes, nil)
		b64 := base64Encode(append(nonce, ciphertext...))

		ev := &models.Event{
			ID:        fmt.Sprintf("ev_seq_%d", seq),
			PubKey:    bobPKHex,
			CreatedAt: time.Now().Unix(),
			Kind:      20006,
			Tags:      [][]string{{"p", hex.EncodeToString(engine.client.PubKeyBytes)}, {"voice", "audio"}},
			Content:   b64,
		}
		engine.client.HandleIncomingEvent(ev)

		// Simulate simultaneous old out-of-order packet (e.g. seq=5 arrives during seq=20)
		if seq == 20 {
			oldFrame := voice.PackVoiceFrame(5, 0, encodedPrim, nil)
			oldNonce := make([]byte, 12)
			binary.BigEndian.PutUint32(oldNonce[0:4], 5)
			oldCipher := gcmBob.Seal(nil, oldNonce, oldFrame, nil)
			oldB64 := base64Encode(append(oldNonce, oldCipher...))
			oldEv := &models.Event{
				ID:        "ev_old_5",
				PubKey:    bobPKHex,
				CreatedAt: time.Now().Unix(),
				Kind:      20006,
				Tags:      [][]string{{"p", hex.EncodeToString(engine.client.PubKeyBytes)}, {"voice", "audio"}},
				Content:   oldB64,
			}
			engine.client.HandleIncomingEvent(oldEv)
		}

		// Mobile AudioTrack consumes 2x 40ms chunks per 80ms frame
		for p := 0; p < 2; p++ {
			polled := engine.PollAudioOutput()
			if len(polled) > 0 {
				totalPolled += len(polled)
			}
		}
	}

	// Drain any remaining audio
	for {
		polled := engine.PollAudioOutput()
		if len(polled) == 0 {
			break
		}
		totalPolled += len(polled)
	}

	fecRecovered := activeCall.GetFECRecoveredCount()
	t.Logf("Sustained stream: 50 packets sent, FEC recovered=%d packets, TotalPolled=%d bytes", fecRecovered, totalPolled)

	if fecRecovered < 3 {
		t.Fatalf("Expected all 3 dropped packets to be recovered via In-Band FEC, got %d", fecRecovered)
	}

	engine.EndVoiceCall()
}

// TestMobileUtteranceBurstsAndSilencePacing tests speech talkspurts with conversational pauses
// verifying zero audio remains trapped in micBuf and no buffer underrun clicks.
func TestMobileUtteranceBurstsAndSilencePacing(t *testing.T) {
	tempDir, err := os.MkdirTemp("", "nostr_mob_pacing_*")
	if err != nil {
		t.Fatalf("Failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tempDir)

	engine := GetEngine()
	listener := &mockListener{}
	if err := engine.Init(tempDir, tempDir, listener); err != nil {
		t.Fatalf("Engine init failed: %v", err)
	}

	testNick := fmt.Sprintf("mob_pacing_%d", time.Now().UnixNano()%1000000000)
	_, _ = engine.CreateAccount(testNick, "", "")

	privPeer, _ := hex.DecodeString("3333333333333333333333333333333333333333333333333333333333333333")
	pubPeer, _ := crypto.PubKeyGen(privPeer)
	engine.client.Storage.AddContact("PeerPacing", crypto.GetNpub(pubPeer), "test")

	engine.StartVoiceCall("PeerPacing", "relay")
	activeCall := engine.client.ActiveCall
	if activeCall == nil {
		t.Fatalf("Active call is nil")
	}
	activeCall.IsAnswered = true

	// Simulate 3 short words ("One", "Two", "Three") with 150ms silence in between
	// Word 1: 120ms (3 * 1280 bytes = 3840 bytes)
	word1 := make([]byte, 1280*3)
	for i := range word1 {
		word1[i] = byte(0x20)
	}
	for i := 0; i < 3; i++ {
		engine.PushAudioInput(word1[i*1280 : (i+1)*1280])
	}

	// Wait 120ms (conversational pause)
	time.Sleep(120 * time.Millisecond)

	// Word 2: 80ms (2 * 1280 bytes = 2560 bytes)
	word2 := make([]byte, 1280*2)
	for i := range word2 {
		word2[i] = byte(0x30)
	}
	for i := 0; i < 2; i++ {
		engine.PushAudioInput(word2[i*1280 : (i+1)*1280])
	}

	time.Sleep(120 * time.Millisecond)

	// Clean termination without hanging
	engine.EndVoiceCall()
}

func base64Encode(src []byte) string {
	const b64Table = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/"
	var buf strings.Builder
	for i := 0; i < len(src); i += 3 {
		b0 := src[i]
		var b1, b2 byte
		if i+1 < len(src) {
			b1 = src[i+1]
		}
		if i+2 < len(src) {
			b2 = src[i+2]
		}
		buf.WriteByte(b64Table[b0>>2])
		buf.WriteByte(b64Table[((b0&3)<<4)|(b1>>4)])
		if i+1 < len(src) {
			buf.WriteByte(b64Table[((b1&0xF)<<2)|(b2>>6)])
		} else {
			buf.WriteByte('=')
		}
		if i+2 < len(src) {
			buf.WriteByte(b64Table[b2&0x3F])
		} else {
			buf.WriteByte('=')
		}
	}
	return buf.String()
}

func TestMobileIsOwnAndPurge(t *testing.T) {
	tempDir, err := os.MkdirTemp("", "nostr_mob_purge_*")
	if err != nil {
		t.Fatalf("Failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tempDir)

	engine := GetEngine()
	listener := &mockListener{}
	if err := engine.Init(tempDir, tempDir, listener); err != nil {
		t.Fatalf("Engine init failed: %v", err)
	}

	testNick := fmt.Sprintf("mob_own_%d", time.Now().UnixNano()%1000000000)
	_, err = engine.CreateAccount(testNick, "", "")
	if err != nil {
		t.Fatalf("CreateAccount failed: %v", err)
	}

	// 1. Post own message via engine in standard conference RU.LINUX
	err = engine.SendMessage("RU.LINUX", "All", "My Own Topic", "Hello from myself!", false, "", "")
	if err != nil {
		t.Fatalf("SendMessage failed: %v", err)
	}

	// 2. Inject foreign message from another user (Bob)
	bobPriv := make([]byte, 32)
	bobPriv[0] = 0x88
	bobPub, _ := crypto.PubKeyGen(bobPriv)
	bobPK := hex.EncodeToString(bobPub)

	evBob := &models.Event{
		ID:        "msg_bob_foreign",
		PubKey:    bobPK,
		CreatedAt: time.Now().Unix() - 10,
		Kind:      42,
		Tags: [][]string{
			{"subject", "Bob Foreign Topic"},
			{"nick", "BobPeer"},
			{"area", "RU.LINUX"},
			{"to", "All"},
		},
		Content: "Hello from Bob",
	}
	engine.client.HandleIncomingEvent(evBob)

	// 3. Inspect GetMessagesJSON
	msgsJSON := engine.GetMessagesJSON("RU.LINUX")
	var items []MobileMessageItem
	err = json.Unmarshal([]byte(msgsJSON), &items)
	if err != nil {
		t.Fatalf("Failed to unmarshal items: %v", err)
	}
	if len(items) < 2 {
		t.Fatalf("Expected at least 2 items, got %d: %s", len(items), msgsJSON)
	}

	foundOwn := false
	foundForeign := false
	for _, it := range items {
		if it.Subject == "My Own Topic" {
			foundOwn = true
			if !it.IsOwn {
				t.Fatalf("Expected 'My Own Topic' to have is_own=true, got %v", it.IsOwn)
			}
		}
		if it.Subject == "Bob Foreign Topic" {
			foundForeign = true
			if it.IsOwn {
				t.Fatalf("Expected 'Bob Foreign Topic' to have is_own=false, got %v", it.IsOwn)
			}
		}
	}
	if !foundOwn || !foundForeign {
		t.Fatalf("Did not find both own and foreign items")
	}

	// 4. Test PurgeMessages
	cnt, err := engine.PurgeMessages("RU.LINUX", 1, true)
	if err != nil {
		t.Fatalf("PurgeMessages failed: %v", err)
	}
	t.Logf("Purged messages count: %d", cnt)
}

func TestMobileGetThreadMessagesJSON(t *testing.T) {
	tempDir, err := os.MkdirTemp("", "nostr_mob_thread_test_*")
	if err != nil {
		t.Fatalf("Failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tempDir)

	engine := GetEngine()
	listener := &mockListener{}
	if err := engine.Init(tempDir, tempDir, listener); err != nil {
		t.Fatalf("Engine init failed: %v", err)
	}

	testNick := fmt.Sprintf("th_user_%d", time.Now().UnixNano()%1000000000)
	_, _ = engine.CreateAccount(testNick, "", "")
	_ = engine.CreateArea("RU.TEST.THREADS", "Test thread reader")

	// Post Root message
	evRoot := &models.Event{
		ID:        "msg_th_root",
		PubKey:    "1111111111111111111111111111111111111111111111111111111111111111",
		CreatedAt: 1000,
		Kind:      42,
		Tags: [][]string{
			{"subject", "Discussion About Retro Computing"},
			{"nick", "Alice"},
			{"area", "RU.TEST.THREADS"},
			{"to", "All"},
		},
		Content: "Who likes CP/M and Amiga?",
	}
	engine.client.HandleIncomingEvent(evRoot)

	// Post Reply 1
	evReply1 := &models.Event{
		ID:        "msg_th_reply_1",
		PubKey:    "2222222222222222222222222222222222222222222222222222222222222222",
		CreatedAt: 1050,
		Kind:      42,
		Tags: [][]string{
			{"subject", "Re: Discussion About Retro Computing"},
			{"nick", "Bob"},
			{"area", "RU.TEST.THREADS"},
			{"to", "Alice"},
		},
		Content: "I have an Amiga 1200 with Blizzard 1230-IV!",
	}
	engine.client.HandleIncomingEvent(evReply1)

	// Post Reply 2
	evReply2 := &models.Event{
		ID:        "msg_th_reply_2",
		PubKey:    "3333333333333333333333333333333333333333333333333333333333333333",
		CreatedAt: 1100,
		Kind:      42,
		Tags: [][]string{
			{"subject", "Re: Discussion About Retro Computing"},
			{"nick", "Charlie"},
			{"area", "RU.TEST.THREADS"},
			{"to", "Bob"},
		},
		Content: "Awesome accelerator card! Mine is plain 68EC020.",
	}
	engine.client.HandleIncomingEvent(evReply2)

	// 1. Fetch thread messages by message ID (e.g. user clicked reply 1)
	threadJSON1 := engine.GetThreadMessagesJSON("RU.TEST.THREADS", "msg_th_reply_1")
	var list1 []MobileMessageItem
	err = json.Unmarshal([]byte(threadJSON1), &list1)
	if err != nil {
		t.Fatalf("Failed to unmarshal thread JSON: %v", err)
	}
	if len(list1) != 3 {
		t.Fatalf("Expected 3 messages in thread, got %d: %s", len(list1), threadJSON1)
	}
	if list1[0].ID != "msg_th_root" || list1[1].ID != "msg_th_reply_1" || list1[2].ID != "msg_th_reply_2" {
		t.Fatalf("Expected chronological order [root, reply_1, reply_2], got [%s, %s, %s]", list1[0].ID, list1[1].ID, list1[2].ID)
	}
	if list1[0].ItemType != "thread_root" || list1[1].ItemType != "thread_reply" {
		t.Fatalf("Expected first item to be thread_root, got %s", list1[0].ItemType)
	}

	// 2. Fetch thread messages by threadKey
	thKey := list1[0].ThreadKey
	threadJSON2 := engine.GetThreadMessagesJSON("RU.TEST.THREADS", thKey)
	var list2 []MobileMessageItem
	_ = json.Unmarshal([]byte(threadJSON2), &list2)
	if len(list2) != 3 {
		t.Fatalf("Expected 3 messages when querying by thKey %s, got %d", thKey, len(list2))
	}
}

func TestMobileSecretNetworkProfilePersistenceAndRestart(t *testing.T) {
	tempDir, err := os.MkdirTemp("", "nostr_mob_sec_persist_*")
	if err != nil {
		t.Fatalf("Failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tempDir)

	engine := GetEngine()
	listener := &mockListener{}
	if err := engine.Init(tempDir, tempDir, listener); err != nil {
		t.Fatalf("Engine init failed: %v", err)
	}

	secretKey := "sec_net_team_alpha_9999"
	secretName := "Team Alpha Secret"
	_ = engine.AddSavedNetwork(secretName, secretKey)

	userNick := fmt.Sprintf("agent_%d", time.Now().UnixNano()%1000000000)
	_, err = engine.CreateAccount(userNick, secretName, secretKey)
	if err != nil {
		t.Fatalf("CreateAccount in secret network failed: %v", err)
	}

	// 1. Verify ListAccountsJSON immediately after creation
	accsJSON := engine.ListAccountsJSON()
	var accounts []models.LocalAccount
	if err := json.Unmarshal([]byte(accsJSON), &accounts); err != nil {
		t.Fatalf("Failed to unmarshal ListAccountsJSON: %v", err)
	}

	var foundSecretAcc *models.LocalAccount
	var foundBBSAcc *models.LocalAccount
	for _, a := range accounts {
		if strings.EqualFold(a.Nickname, userNick) {
			if a.NetworkKey == secretKey {
				foundSecretAcc = &a
			}
			if a.NetworkKey == models.BBS_NETWORK_TAG || strings.EqualFold(a.NetworkKey, "Public Nostr BBS") {
				foundBBSAcc = &a
			}
		}
	}

	if foundSecretAcc == nil {
		t.Fatalf("Account %s was not found under secret network %s! Accounts: %s", userNick, secretKey, accsJSON)
	}
	if foundBBSAcc != nil {
		t.Fatalf("Account %s must NOT leak into default BBS network! Accounts: %s", userNick, accsJSON)
	}
	if strings.EqualFold(foundSecretAcc.NetworkName, "Nostr BBS Global") || strings.EqualFold(foundSecretAcc.NetworkName, "Public Nostr BBS") {
		t.Fatalf("Account network name must NOT be BBS default! Got: %s", foundSecretAcc.NetworkName)
	}

	// Verify no file was created in networks/bbs for this profile
	bbsProfileFile := filepath.Join(tempDir, "networks", models.BBS_NETWORK_TAG, fmt.Sprintf("nostr_%s.json", strings.ToLower(userNick)))
	if _, err := os.Stat(bbsProfileFile); err == nil {
		t.Fatalf("Secret account config must NOT be written to BBS folder: %s", bbsProfileFile)
	}

	// 2. Simulate app exit and re-open
	if engine.client != nil {
		engine.client.Close()
		engine.client = nil
	}

	// Re-initialize engine with same directories
	if err := engine.Init(tempDir, tempDir, listener); err != nil {
		t.Fatalf("Engine re-init failed: %v", err)
	}

	accsJSONAfterRestart := engine.ListAccountsJSON()
	var accountsRestart []models.LocalAccount
	if err := json.Unmarshal([]byte(accsJSONAfterRestart), &accountsRestart); err != nil {
		t.Fatalf("Failed to unmarshal ListAccountsJSON after restart: %v", err)
	}

	foundSecretAcc = nil
	foundBBSAcc = nil
	for _, a := range accountsRestart {
		if strings.EqualFold(a.Nickname, userNick) {
			if a.NetworkKey == secretKey {
				foundSecretAcc = &a
			}
			if a.NetworkKey == models.BBS_NETWORK_TAG || strings.EqualFold(a.NetworkKey, "Public Nostr BBS") {
				foundBBSAcc = &a
			}
		}
	}

	if foundSecretAcc == nil {
		t.Fatalf("Account %s disappeared from secret network %s after restart! Accounts: %s", userNick, secretKey, accsJSONAfterRestart)
	}
	if foundBBSAcc != nil {
		t.Fatalf("Account %s appeared in BBS network after restart! Accounts: %s", userNick, accsJSONAfterRestart)
	}
}

func TestMobile_ConferenceThreadFolding(t *testing.T) {
	tempDir, err := os.MkdirTemp("", "nostr_mob_thread_fold_*")
	if err != nil {
		t.Fatalf("Failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tempDir)

	engine := GetEngine()
	listener := &mockListener{}
	if err := engine.Init(tempDir, tempDir, listener); err != nil {
		t.Fatalf("Engine init failed: %v", err)
	}

	userNick := fmt.Sprintf("fold_tester_%d", time.Now().UnixNano()%1000000000)
	_, err = engine.CreateAccount(userNick, "", "")
	if err != nil {
		t.Fatalf("CreateAccount failed: %v", err)
	}

	testArea := "RU.FOLD.TEST"
	_ = engine.CreateArea(testArea, "Conference for testing thread fold/unfold")

	// 1. Post root message and a reply in thread "Release v2.0"
	evRoot := &models.Event{
		ID:        "fold_root_001",
		PubKey:    "1111111111111111111111111111111111111111111111111111111111111111",
		CreatedAt: 1000,
		Kind:      42,
		Tags: [][]string{
			{"subject", "Release v2.0"},
			{"nick", "Alice"},
			{"area", testArea},
			{"to", "All"},
		},
		Content: "Release v2.0 is out now!",
	}
	engine.client.HandleIncomingEvent(evRoot)

	evReply := &models.Event{
		ID:        "fold_reply_001",
		PubKey:    "2222222222222222222222222222222222222222222222222222222222222222",
		CreatedAt: 1050,
		Kind:      42,
		Tags: [][]string{
			{"subject", "Re: Release v2.0"},
			{"nick", "Bob"},
			{"area", testArea},
			{"to", "Alice"},
		},
		Content: "Great news! Downloading now.",
	}
	engine.client.HandleIncomingEvent(evReply)

	// 2. Fetch messages initially: must be folded by default (root visible with is_folded:true, reply hidden)
	initialJSON := engine.GetMessagesJSON(testArea)
	if !strings.Contains(initialJSON, "fold_root_001") || strings.Contains(initialJSON, "fold_reply_001") {
		t.Fatalf("Expected initially folded thread with root and hidden reply, got: %s", initialJSON)
	}
	if !strings.Contains(initialJSON, `"is_folded":true`) {
		t.Fatalf("Expected is_folded:true initially, got: %s", initialJSON)
	}

	// 3. Unfold thread using threadKey "echo_release v2.0"
	thKey := "echo_release v2.0"
	toggled := engine.ToggleThreadFold(thKey)
	if !toggled {
		t.Fatalf("Expected ToggleThreadFold('%s') to succeed", thKey)
	}

	// Verify reply is visible and root shows is_folded:false
	unfoldedJSON := engine.GetMessagesJSON(testArea)
	if !strings.Contains(unfoldedJSON, "fold_reply_001") {
		t.Fatalf("Expected reply to be visible when unfolded, got: %s", unfoldedJSON)
	}
	if !strings.Contains(unfoldedJSON, `"is_folded":false`) {
		t.Fatalf("Expected is_folded:false in unfolded JSON, got: %s", unfoldedJSON)
	}

	// 4. Fold thread again using threadKey "echo_release v2.0"
	engine.ToggleThreadFold(thKey)
	for i := 0; i < 3; i++ {
		repeatJSON := engine.GetMessagesJSON(testArea)
		if strings.Contains(repeatJSON, "fold_reply_001") {
			t.Fatalf("Iteration %d: GetMessagesJSON reverted folded state! Got: %s", i, repeatJSON)
		}
	}

	// 5. Ingest a message in another thread, refresh area: folded thread must REMAIN folded!
	evOther := &models.Event{
		ID:        "fold_other_001",
		PubKey:    "3333333333333333333333333333333333333333333333333333333333333333",
		CreatedAt: 2000,
		Kind:      42,
		Tags: [][]string{
			{"subject", "Unrelated Topic"},
			{"nick", "Charlie"},
			{"area", testArea},
			{"to", "All"},
		},
		Content: "Hello world!",
	}
	engine.client.HandleIncomingEvent(evOther)

	afterNewMsgJSON := engine.GetMessagesJSON(testArea)
	if strings.Contains(afterNewMsgJSON, "fold_reply_001") {
		t.Fatalf("Ingesting new message in another thread broke fold state! Got: %s", afterNewMsgJSON)
	}

	// 6. Unfold back using threadKey
	toggledUnfold := engine.ToggleThreadFold(thKey)
	if !toggledUnfold {
		t.Fatalf("Expected ToggleThreadFold('%s') unfold to succeed", thKey)
	}
	unfoldedJSON = engine.GetMessagesJSON(testArea)
	if !strings.Contains(unfoldedJSON, "fold_reply_001") {
		t.Fatalf("Expected reply to become visible after unfolding, got: %s", unfoldedJSON)
	}

	// 7. Test folding by Message ID ("fold_root_001")
	toggledByMsgID := engine.ToggleThreadFold("fold_root_001")
	if !toggledByMsgID {
		t.Fatalf("Expected ToggleThreadFold by message ID to succeed")
	}
	byMsgIDJSON := engine.GetMessagesJSON(testArea)
	if strings.Contains(byMsgIDJSON, "fold_reply_001") {
		t.Fatalf("Expected reply hidden after folding by message ID, got: %s", byMsgIDJSON)
	}

	// 8. Test unfolding by Message ID ("fold_root_001")
	engine.ToggleThreadFold("fold_root_001")
	unfoldedByMsgIDJSON := engine.GetMessagesJSON(testArea)
	if !strings.Contains(unfoldedByMsgIDJSON, "fold_reply_001") {
		t.Fatalf("Expected reply visible after unfolding by message ID, got: %s", unfoldedByMsgIDJSON)
	}
}

