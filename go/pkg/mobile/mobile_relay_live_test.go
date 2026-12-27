package mobile

import (
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"nostr_bbs/pkg/client"
	"nostr_bbs/pkg/logger"
	"nostr_bbs/pkg/models"
)

func TestMobileToGUIConferenceAndDirectMessage(t *testing.T) {
	logger.Init("test_mob_gui")

	tempAliceDir, err := os.MkdirTemp("", "test_gui_alice_*")
	if err != nil {
		t.Fatalf("MkdirTemp failed: %v", err)
	}
	defer os.RemoveAll(tempAliceDir)

	tempMalloryDir, err := os.MkdirTemp("", "test_mob_mal_*")
	if err != nil {
		t.Fatalf("MkdirTemp failed: %v", err)
	}
	defer os.RemoveAll(tempMalloryDir)

	netKey := models.BBS_NETWORK_TAG

	aliceNick := fmt.Sprintf("alice_%d", time.Now().UnixNano())
	malloryNick := fmt.Sprintf("mallory8_%d", time.Now().UnixNano()+333)

	// 1. Setup Alice (GUI)
	cAlice, err := client.NewNostrClientWithNetwork(aliceNick, "EN.NOSTR.BBS", false, netKey)
	if err != nil {
		t.Fatalf("NewNostrClient Alice failed: %v", err)
	}
	alicePK := hex.EncodeToString(cAlice.PubKeyBytes)

	// 2. Setup Mallory (Mobile)
	engineMallory := GetEngine()
	defer engineMallory.Close()
	listenerMallory := &testMobileListener{
		dmReceived:  make(chan *models.IncomingDMNotification, 10),
		msgReceived: make(chan *models.Message, 10),
	}
	if err := engineMallory.Init(tempMalloryDir, tempMalloryDir, listenerMallory); err != nil {
		t.Fatalf("EngineMallory Init failed: %v", err)
	}
	accJSON, err := engineMallory.CreateAccount(malloryNick, "Public Nostr BBS", netKey)
	if err != nil {
		t.Fatalf("EngineMallory CreateAccount failed: %v", err)
	}
	var accMap map[string]interface{}
	_ = json.Unmarshal([]byte(accJSON), &accMap)
	malloryPK, _ := accMap["pubkey"].(string)
	if malloryPK == "" && engineMallory.client != nil {
		malloryPK = hex.EncodeToString(engineMallory.client.PubKeyBytes)
	}

	cAlice.StartRelays()
	defer cAlice.Close()

	t.Logf("Alice=%s (%s), Mallory=%s (%s)", aliceNick, alicePK[:8], malloryNick, malloryPK[:8])
	time.Sleep(3 * time.Second)

	// Simulate Mobile background sync: Android calls getMessagesJSON("NETMAIL") during refresh
	_ = engineMallory.GetMessagesJSON("NETMAIL")

	// Test 1: Mobile sends conference message to EN.NOSTR.BBS
	confBody := fmt.Sprintf("Hello Conference from Mallory8 mobile at %d", time.Now().UnixNano())
	confSubj := "Mobile test"
	// On Android, MainActivity / ViewModel now passes:
	// eng.sendMessage("EN.NOSTR.BBS", "All", "Mobile test", confBody, false, "", "")
	err = engineMallory.SendMessage("EN.NOSTR.BBS", "All", confSubj, confBody, false, "", "")
	if err != nil {
		t.Fatalf("Mallory SendMessage conference failed: %v", err)
	}

	// Verify Alice on GUI receives the conference message
	receivedConf := false
	for i := 0; i < 30; i++ {
		time.Sleep(500 * time.Millisecond)
		for _, m := range cAlice.GetAreaMessages("EN.NOSTR.BBS") {
			if m != nil && strings.Contains(m.Body, confBody) {
				receivedConf = true
				t.Logf("Alice successfully received conference message in AreaRawMessages: ID=%s, Subj=%s", m.ID, m.Subj)
				break
			}
		}
		if receivedConf {
			break
		}
	}
	if !receivedConf {
		t.Fatalf("Alice (GUI) DID NOT receive conference message from Mallory8 (Mobile)!")
	}

	// Test 2: Mobile sends Netmail (DM) to Alice by nickname
	dmBody := fmt.Sprintf("Hello Alice private netmail from Mallory8 at %d", time.Now().UnixNano())
	// Save contact first so mallory knows alice
	err = engineMallory.AddContact(aliceNick, alicePK)
	t.Logf("AddContact Alice to Mallory err=%v", err)
	cAlice.Storage.SavePeer(malloryPK, malloryNick, "contact")

	cAlice.OnIncomingDM = func(dm *models.IncomingDMNotification) {
		t.Logf("[Alice OnIncomingDM] From=%s (%s), Body=%s", dm.FromNick, dm.FromPK, dm.Body)
	}
	cAlice.OnMessageReceived = func(area string, msg *models.Message) {
		if msg != nil {
			t.Logf("[Alice OnMessageReceived] Area=%s, From=%s, Body=%s", area, msg.From, msg.Body)
		} else {
			t.Logf("[Alice OnMessageReceived] Area=%s, Area List Updated", area)
		}
	}

	err = engineMallory.SendMessage("NETMAIL", aliceNick, "Direct mail", dmBody, true, "", "")
	if err != nil {
		t.Fatalf("Mallory SendMessage Netmail failed: %v", err)
	}
	t.Logf("Mallory SendMessage Netmail succeeded, now waiting for Alice to receive...")

	// Verify Alice on GUI receives the Netmail message
	receivedDM := false
	for i := 0; i < 50; i++ {
		time.Sleep(500 * time.Millisecond)
		aliceDMs := cAlice.GetChatMessages(malloryPK)
		for _, m := range aliceDMs {
			if m != nil && strings.Contains(m.Body, dmBody) {
				receivedDM = true
				t.Logf("Alice successfully received Netmail DM: ID=%s, Body=%s", m.ID, m.Body)
				break
			}
		}
		if receivedDM {
			break
		}
		if i%10 == 0 {
			t.Logf("Waiting for Alice Netmail DM... i=%d, DMs count=%d", i, len(aliceDMs))
		}
	}
	if !receivedDM {
		aliceDMs := cAlice.GetChatMessages(malloryPK)
		t.Fatalf("Alice (GUI) DID NOT receive Netmail DM from Mallory8 (Mobile)! Count: %d, DMs: %+v", len(aliceDMs), aliceDMs)
	}
}

func TestMobileToGUIAfterRestart(t *testing.T) {
	logger.Init("test_mob_restart")

	tempAliceDir, err := os.MkdirTemp("", "test_gui_alice_rst_*")
	if err != nil {
		t.Fatalf("MkdirTemp failed: %v", err)
	}
	defer os.RemoveAll(tempAliceDir)

	tempMalloryDir, err := os.MkdirTemp("", "test_mob_mal_rst_*")
	if err != nil {
		t.Fatalf("MkdirTemp failed: %v", err)
	}
	defer os.RemoveAll(tempMalloryDir)

	netKey := models.BBS_NETWORK_TAG
	aliceNick := fmt.Sprintf("alice_r_%d", time.Now().UnixNano())
	malloryNick := fmt.Sprintf("mal_r_%d", time.Now().UnixNano()+777)

	// 1. First Mallory (Mobile) sends conference & Netmail message to relays BEFORE Alice even starts
	engineMallory := GetEngine()
	defer engineMallory.Close()
	if err := engineMallory.Init(tempMalloryDir, tempMalloryDir, nil); err != nil {
		t.Fatalf("EngineMallory Init failed: %v", err)
	}
	accJSON, err := engineMallory.CreateAccount(malloryNick, "Public Nostr BBS", netKey)
	if err != nil {
		t.Fatalf("EngineMallory CreateAccount failed: %v", err)
	}
	var accMap map[string]interface{}
	_ = json.Unmarshal([]byte(accJSON), &accMap)
	malloryPK, _ := accMap["pubkey_hex"].(string)
	if malloryPK == "" {
		malloryPK, _ = accMap["pubkey"].(string)
	}
	if malloryPK == "" && engineMallory.client != nil {
		malloryPK = hex.EncodeToString(engineMallory.client.PubKeyBytes)
	}

	time.Sleep(2 * time.Second)

	// Pre-create Alice key so Mallory can send DM to Alice's pubkey
	cAliceTemp, err := client.NewNostrClientWithNetwork(aliceNick, "EN.NOSTR.BBS", false, netKey)
	if err != nil {
		t.Fatalf("Temp Alice failed: %v", err)
	}
	alicePK := hex.EncodeToString(cAliceTemp.PubKeyBytes)
	alicePrivKeyHex := hex.EncodeToString(cAliceTemp.PrivKeyBytes)
	cAliceTemp.Close()

	_ = engineMallory.AddContact(aliceNick, alicePK)

	confBody := fmt.Sprintf("Conference post from mobile before GUI restart at %d", time.Now().UnixNano())
	dmBody := fmt.Sprintf("Netmail DM from mobile before GUI restart at %d", time.Now().UnixNano())

	err = engineMallory.SendMessage("EN.NOSTR.BBS", "All", "Offline delivery test", confBody, false, "", "")
	if err != nil {
		t.Fatalf("Mallory SendMessage conference failed: %v", err)
	}
	err = engineMallory.SendMessage("NETMAIL", aliceNick, "Direct offline", dmBody, true, "", "")
	if err != nil {
		t.Fatalf("Mallory SendMessage netmail failed: %v", err)
	}

	t.Logf("Mallory posted messages to relays. Now starting Alice (GUI) with fresh instance...")
	time.Sleep(2 * time.Second)

	// 2. Alice starts up (simulating restart / fresh login)
	cAliceReal, err := client.NewNostrClientWithNetwork(aliceNick, "EN.NOSTR.BBS", false, netKey)
	if err != nil {
		t.Fatalf("NewNostrClient Alice real failed: %v", err)
	}
	// Restore Alice's private key
	alicePrivBytes, _ := hex.DecodeString(alicePrivKeyHex)
	cAliceReal.PrivKeyBytes = alicePrivBytes
	cAliceReal.PubKeyBytes, _ = hex.DecodeString(alicePK)

	cAliceReal.StartRelays()
	defer cAliceReal.Close()

	// 3. Verify Alice receives both conference and DM on restart via 7-day lookback subscription
	receivedConf := false
	receivedDM := false
	for i := 0; i < 25; i++ {
		time.Sleep(500 * time.Millisecond)
		if !receivedConf {
			for _, m := range cAliceReal.GetAreaMessages("EN.NOSTR.BBS") {
				if m != nil && strings.Contains(m.Body, confBody) {
					receivedConf = true
					t.Logf("Alice received conference post after restart: ID=%s", m.ID)
					break
				}
			}
		}
		if !receivedDM {
			for _, m := range cAliceReal.GetChatMessages(malloryPK) {
				if m != nil && strings.Contains(m.Body, dmBody) {
					receivedDM = true
					t.Logf("Alice received Netmail DM after restart: ID=%s", m.ID)
					break
				}
			}
		}
		if receivedConf && receivedDM {
			break
		}
	}

	if !receivedConf {
		t.Fatalf("Alice DID NOT receive conference message after restart!")
	}
	if !receivedDM {
		t.Fatalf("Alice DID NOT receive Netmail DM after restart!")
	}
	t.Logf("SUCCESS: Both conference and Netmail DM were received after restart!")
}

func TestMobileToGUIConferenceWithImageAttachment(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping live relay test in short mode")
	}

	logger.Init("test_mob_gui_img")

	tempAliceDir, err := os.MkdirTemp("", "test_gui_alice_img_*")
	if err != nil {
		t.Fatalf("MkdirTemp failed: %v", err)
	}
	defer os.RemoveAll(tempAliceDir)

	tempMalloryDir, err := os.MkdirTemp("", "test_mob_mal_img_*")
	if err != nil {
		t.Fatalf("MkdirTemp failed: %v", err)
	}
	defer os.RemoveAll(tempMalloryDir)

	netKey := models.BBS_NETWORK_TAG
	aliceNick := fmt.Sprintf("alice_img_%d", time.Now().UnixNano())
	malloryNick := fmt.Sprintf("mallory8_img_%d", time.Now().UnixNano()+888)

	// Create test image in Mallory's dir
	testImgPath := filepath.Join(tempMalloryDir, "test_pic.png")
	imgBytes := []byte{
		0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a,
		0x00, 0x00, 0x00, 0x0d, 0x49, 0x48, 0x44, 0x52,
		0x00, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00, 0x01,
		0x08, 0x06, 0x00, 0x00, 0x00, 0x1f, 0x15, 0xc4,
		0x89, 0x00, 0x00, 0x00, 0x0a, 0x49, 0x44, 0x41,
		0x54, 0x78, 0x9c, 0x63, 0x00, 0x01, 0x00, 0x00,
		0x05, 0x00, 0x01, 0x0d, 0x0a, 0x2d, 0xb4, 0x00,
		0x00, 0x00, 0x00, 0x49, 0x45, 0x4e, 0x44, 0xae,
		0x42, 0x60, 0x82,
	}
	if err := os.WriteFile(testImgPath, imgBytes, 0644); err != nil {
		t.Fatalf("WriteFile failed: %v", err)
	}

	// 1. Setup Alice (GUI)
	cAlice, err := client.NewNostrClientWithNetwork(aliceNick, "EN.NOSTR.BBS", false, netKey)
	if err != nil {
		t.Fatalf("NewNostrClient Alice failed: %v", err)
	}
	// 2. Setup Mallory (Mobile)
	engineMallory := GetEngine()
	defer engineMallory.Close()
	if err := engineMallory.Init(tempMalloryDir, tempMalloryDir, nil); err != nil {
		t.Fatalf("EngineMallory Init failed: %v", err)
	}
	accJSON, err := engineMallory.CreateAccount(malloryNick, "Public Nostr BBS", netKey)
	if err != nil {
		t.Fatalf("EngineMallory CreateAccount failed: %v", err)
	}
	_ = accJSON

	cAlice.StartRelays()
	defer cAlice.Close()

	time.Sleep(3 * time.Second)

	// Send message with image attachment to conference
	confBody := fmt.Sprintf("Hello with image from Mallory8 mobile at %d", time.Now().UnixNano())
	confSubj := "Mobile image"
	err = engineMallory.SendMessage("EN.NOSTR.BBS", "All", confSubj, confBody, false, "", testImgPath)
	if err != nil {
		t.Fatalf("Mallory SendMessage with image failed: %v", err)
	}
	t.Logf("Mallory SendMessage succeeded! Alice relays=%d, Mallory relays=%d",
		cAlice.GetConnectedRelaysCount(), engineMallory.client.GetConnectedRelaysCount())

	receivedConf := false
	for i := 0; i < 50; i++ {
		time.Sleep(500 * time.Millisecond)
		msgs := cAlice.GetAreaMessages("EN.NOSTR.BBS")
		for _, m := range msgs {
			if m != nil && strings.Contains(m.Body, confBody) {
				receivedConf = true
				hasImg := m.ImageAttachment != nil
				t.Logf("Alice received conference post with image! ID=%s, Subj=%s, HasImage=%v", m.ID, m.Subj, hasImg)
				if !hasImg {
					t.Errorf("Expected ImageAttachment on Alice's received message, got nil")
				}
				break
			}
		}
		if receivedConf {
			break
		}
		if i%4 == 0 {
			t.Logf("Waiting... i=%d, Alice msgs count in EN.NOSTR.BBS=%d, Alice relays=%d, Mallory relays=%d",
				i, len(msgs), cAlice.GetConnectedRelaysCount(), engineMallory.client.GetConnectedRelaysCount())
		}
	}

	if !receivedConf {
		msgs := cAlice.GetAreaMessages("EN.NOSTR.BBS")
		t.Fatalf("Alice (GUI) DID NOT receive conference message with image from Mallory8 (Mobile)! Count=%d", len(msgs))
	}
}


