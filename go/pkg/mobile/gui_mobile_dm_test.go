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

type testMobileListener struct {
	dmReceived  chan *models.IncomingDMNotification
	msgReceived chan *models.Message
}

func (l *testMobileListener) OnNewMessage(area string, messageJSON string) {
	var m models.Message
	if json.Unmarshal([]byte(messageJSON), &m) == nil {
		select {
		case l.msgReceived <- &m:
		default:
		}
	}
}

func (l *testMobileListener) OnIncomingDM(dmJSON string) {
	var dm models.IncomingDMNotification
	if json.Unmarshal([]byte(dmJSON), &dm) == nil {
		select {
		case l.dmReceived <- &dm:
		default:
		}
	}
}

func (l *testMobileListener) OnIncomingFileOffer(offerJSON string) {}
func (l *testMobileListener) OnCallStateChanged(state string, peerNick string, duration string) {}
func (l *testMobileListener) OnCallAudioActivity(isMeSpeaking bool, isPeerSpeaking bool, myLvl, peerLvl int) {}
func (l *testMobileListener) OnP2PTransferUpdate(fileId string, status string, progress float64, speed string) {}
func (l *testMobileListener) OnNetworkChanged(netName string, onionAddr string, torConnected bool) {}
func (l *testMobileListener) OnLogMessage(level string, message string) {}

func TestGuiToMobileDirectMessaging(t *testing.T) {
	logger.Init("test_dm")

	tempAliceDir, err := os.MkdirTemp("", "test_gui_alice_*")
	if err != nil {
		t.Fatalf("MkdirTemp failed: %v", err)
	}
	defer os.RemoveAll(tempAliceDir)

	tempBobDir, err := os.MkdirTemp("", "test_mob_bob_*")
	if err != nil {
		t.Fatalf("MkdirTemp failed: %v", err)
	}
	defer os.RemoveAll(tempBobDir)

	netKey := fmt.Sprintf("nostr_bbs_test_net_%d", time.Now().UnixNano()%1000000)

	aliceNick := fmt.Sprintf("ag_%d_%d", time.Now().UnixNano()%10000000, os.Getpid())
	bobNick := fmt.Sprintf("bm_%d_%d", (time.Now().UnixNano()+777)%10000000, os.Getpid())

	// 1. Setup Alice (GUI client)
	cAlice, err := client.NewNostrClientWithNetwork(aliceNick, "EN.NOSTR.BBS", false, netKey)
	if err != nil {
		t.Fatalf("NewNostrClient Alice failed: %v", err)
	}
	alicePK := hex.EncodeToString(cAlice.PubKeyBytes)

	// 2. Setup Bob (Mobile Engine)
	engineBob := GetEngine()
	listenerBob := &testMobileListener{
		dmReceived:  make(chan *models.IncomingDMNotification, 10),
		msgReceived: make(chan *models.Message, 10),
	}
	if err := engineBob.Init(tempBobDir, tempBobDir, listenerBob); err != nil {
		t.Fatalf("EngineBob Init failed: %v", err)
	}
	accJSON, err := engineBob.CreateAccount(bobNick, "Public Nostr BBS", netKey)
	if err != nil {
		t.Fatalf("EngineBob CreateAccount failed: %v", err)
	}
	var accMap map[string]interface{}
	_ = json.Unmarshal([]byte(accJSON), &accMap)
	bobPK, _ := accMap["pubkey"].(string)
	if bobPK == "" && engineBob.client != nil {
		bobPK = hex.EncodeToString(engineBob.client.PubKeyBytes)
	}

	// Add contacts to each other
	cAlice.Storage.SavePeer(bobPK, bobNick, "contact")
	_ = engineBob.AddContact(aliceNick, alicePK)

	cAlice.StartRelays()
	defer cAlice.Close()

	t.Logf("Waiting 3s for relays to connect... Alice=%s, Bob=%s", alicePK[:8], bobPK[:8])
	time.Sleep(3 * time.Second)

	// ----------------------------------------------------
	// Test Case A: Alice (GUI) sends E2E DM to Bob (Mobile)
	// ----------------------------------------------------
	t.Run("Alice_GUI_Sends_DM_To_Bob_Mobile", func(t *testing.T) {
		msgText := fmt.Sprintf("Hello Bob from GUI at %d", time.Now().UnixNano())
		ok, msg := cAlice.PostMessage(bobPK, "Direct Message (E2E)", msgText, true, "", "")
		if !ok {
			t.Fatalf("Alice PostMessage failed: %s", msg)
		}

		// Wait up to 8s for relay reception
		received := false
		for i := 0; i < 16; i++ {
			time.Sleep(500 * time.Millisecond)
			historyBob := engineBob.GetChatHistoryJSON("e2e", alicePK)
			if strings.Contains(historyBob, msgText) {
				received = true
				t.Logf("Bob Chat History successfully contains message: %s", historyBob)
				break
			}
		}
		if !received {
			historyBob := engineBob.GetChatHistoryJSON("e2e", alicePK)
			t.Fatalf("Bob (Mobile) did not receive message via relays! Got history: %s", historyBob)
		}

		// Bob checks chat dialogs
		dialogsBob := engineBob.GetChatDialogsJSON()
		t.Logf("Bob Dialogs: %s", dialogsBob)
		if !strings.Contains(strings.ToLower(dialogsBob), "alice_gui") && !strings.Contains(dialogsBob, alicePK[:8]) {
			t.Fatalf("Bob does not have alice in dialogs! Got: %s", dialogsBob)
		}
	})

	// ----------------------------------------------------
	// Test Case B: Bob (Mobile) replies to Alice (GUI)
	// ----------------------------------------------------
	t.Run("Bob_Mobile_Replies_To_Alice_GUI", func(t *testing.T) {
		replyText := fmt.Sprintf("Hello Alice from Mobile at %d", time.Now().UnixNano())
		err := engineBob.SendChatMessage("e2e", alicePK, replyText, "")
		if err != nil {
			t.Fatalf("Bob SendChatMessage failed: %v", err)
		}

		// Wait up to 8s for Alice (GUI) to receive
		received := false
		for i := 0; i < 16; i++ {
			time.Sleep(500 * time.Millisecond)
			aliceMsgs := cAlice.GetChatMessages(bobPK)
			for _, m := range aliceMsgs {
				if m != nil && strings.Contains(m.Body, replyText) {
					received = true
					break
				}
			}
			if received {
				break
			}
		}
		if !received {
			aliceMsgs := cAlice.GetChatMessages(bobPK)
			t.Fatalf("Alice (GUI) did not receive Bob's reply! Msgs count: %d", len(aliceMsgs))
		}
	})

	// ----------------------------------------------------
	// Test Case C: Pure Kind 4 DM (GiftWrap = false)
	// ----------------------------------------------------
	t.Run("GiftWrap_Off_Direct_NIP04", func(t *testing.T) {
		cAlice.GiftWrapMode = false
		engineBob.SetPrivacyOptions(false, false, false)

		msgText := fmt.Sprintf("Pure NIP-04 DM from Alice at %d", time.Now().UnixNano())
		ok, msg := cAlice.PostMessage(bobPK, "Direct Message (E2E)", msgText, true, "", "")
		if !ok {
			t.Fatalf("Alice PostMessage NIP04 failed: %s", msg)
		}

		received := false
		for i := 0; i < 16; i++ {
			time.Sleep(500 * time.Millisecond)
			historyBob := engineBob.GetChatHistoryJSON("e2e", alicePK)
			if strings.Contains(historyBob, msgText) {
				received = true
				break
			}
		}
		if !received {
			t.Fatalf("Bob did not receive pure NIP-04 DM!")
		}

		// Bob replies with NIP-04
		replyText := fmt.Sprintf("Pure NIP-04 reply from Bob at %d", time.Now().UnixNano())
		err := engineBob.SendChatMessage("e2e", alicePK, replyText, "")
		if err != nil {
			t.Fatalf("Bob SendChatMessage NIP04 failed: %v", err)
		}

		receivedAlice := false
		for i := 0; i < 16; i++ {
			time.Sleep(500 * time.Millisecond)
			aliceMsgs := cAlice.GetChatMessages(bobPK)
			for _, m := range aliceMsgs {
				if m != nil && strings.Contains(m.Body, replyText) {
					receivedAlice = true
					break
				}
			}
			if receivedAlice {
				break
			}
		}
		if !receivedAlice {
			t.Fatalf("Alice did not receive pure NIP-04 reply!")
		}
	})

	// ----------------------------------------------------
	// Test Case D: Ephemeral DM
	// ----------------------------------------------------
	t.Run("Ephemeral_DM", func(t *testing.T) {
		cAlice.EphemeralP2PMode = true
		cAlice.GiftWrapMode = true
		engineBob.SetPrivacyOptions(true, false, true)

		ephText := fmt.Sprintf("Ephemeral secret from Alice at %d", time.Now().UnixNano())
		ok, msg := cAlice.PostMessage(bobPK, "", ephText, true, "", "")
		if !ok {
			t.Fatalf("Alice Ephemeral PostMessage failed: %s", msg)
		}

		received := false
		for i := 0; i < 24; i++ {
			time.Sleep(500 * time.Millisecond)
			historyBob := engineBob.GetChatHistoryJSON("e2e", alicePK)
			if strings.Contains(historyBob, ephText) {
				received = true
				break
			}
		}
		if !received {
			t.Fatalf("Bob did not receive ephemeral DM!")
		}

		// Restore privacy options
		cAlice.EphemeralP2PMode = false
		cAlice.GiftWrapMode = true
		engineBob.SetPrivacyOptions(true, false, false)
		time.Sleep(500 * time.Millisecond)
	})

	// ----------------------------------------------------
	// Test Case E: Image Attachment from Mobile to GUI
	// ----------------------------------------------------
	t.Run("Image_Attachment_Mobile_To_GUI", func(t *testing.T) {
		tempMobImg := filepath.Join(tempBobDir, "test_bob.jpg")
		_ = os.WriteFile(tempMobImg, []byte("\xFF\xD8\xFF\xE0\x00\x10JFIF\x00\x01\x01\x00\x00\x01\x00\x01\x00\x00\xFF\xDB\x00C\x00\xFF\xC0\x00\x11\x08\x00\x10\x00\x10\x03\x01\x22\x00\x02\x11\x01\x03\x11\x01\xFF\xC4\x00\x1F\x00\x00\x01\x05\x01\x01\x01\x01\x01\x01\x00\x00\x00\x00\x00\x00\x00\x00\x01\x02\x03\x04\x05\x06\x07\x08\x09\x0A\x0B\xFF\xDA\x00\x0C\x03\x01\x00\x02\x11\x03\x11\x00?\x00\xBF\x00\xFF\xD9"), 0644)

		imgCaption := fmt.Sprintf("Photo from mobile at %d", time.Now().UnixNano())
		err := engineBob.SendChatMessage("e2e", alicePK, imgCaption, tempMobImg)
		if err != nil {
			t.Fatalf("Bob SendChatMessage with image failed: %v", err)
		}

		received := false
		for i := 0; i < 16; i++ {
			time.Sleep(500 * time.Millisecond)
			aliceMsgs := cAlice.GetChatMessages(bobPK)
			for _, m := range aliceMsgs {
				if m != nil && strings.Contains(m.Body, imgCaption) && m.ImageAttachment != nil {
					received = true
					break
				}
			}
			if received {
				break
			}
		}
		if !received {
			aliceMsgs := cAlice.GetChatMessages(bobPK)
			t.Fatalf("Alice (GUI) did not receive image attachment message! Count: %d", len(aliceMsgs))
		}
	})
}

func TestLiveIncomingDMNotification_Bidirectional(t *testing.T) {
	logger.Init("test_live_dm")
	logger.EnableConsole(true)
	defer logger.EnableConsole(false)
	tempAliceDir, err := os.MkdirTemp("", "test_live_dm_alice_*")
	if err != nil {
		t.Fatalf("MkdirTemp failed: %v", err)
	}
	defer os.RemoveAll(tempAliceDir)

	tempBobDir, err := os.MkdirTemp("", "test_live_dm_bob_*")
	if err != nil {
		t.Fatalf("MkdirTemp failed: %v", err)
	}
	defer os.RemoveAll(tempBobDir)

	netKey := fmt.Sprintf("nostr_bbs_live_dm_%d", time.Now().UnixNano()%1000000)

	aliceNick := fmt.Sprintf("live_alice_%d", time.Now().UnixNano()%100000)
	bobNick := fmt.Sprintf("live_bob_%d", (time.Now().UnixNano()+888)%100000)

	cAlice, err := client.NewNostrClientWithNetwork(aliceNick, "EN.NOSTR.BBS", false, netKey)
	if err != nil {
		t.Fatalf("NewNostrClient Alice failed: %v", err)
	}
	alicePK := hex.EncodeToString(cAlice.PubKeyBytes)

	engineBob := GetEngine()
	listenerBob := &testMobileListener{
		dmReceived:  make(chan *models.IncomingDMNotification, 10),
		msgReceived: make(chan *models.Message, 10),
	}
	if err := engineBob.Init(tempBobDir, tempBobDir, listenerBob); err != nil {
		t.Fatalf("EngineBob Init failed: %v", err)
	}
	defer engineBob.Close()

	accJSON, err := engineBob.CreateAccount(bobNick, "Public Nostr BBS", netKey)
	if err != nil {
		t.Fatalf("EngineBob CreateAccount failed: %v", err)
	}
	var accMap map[string]interface{}
	_ = json.Unmarshal([]byte(accJSON), &accMap)
	bobPK, _ := accMap["pubkey"].(string)
	if bobPK == "" && engineBob.client != nil {
		bobPK = hex.EncodeToString(engineBob.client.PubKeyBytes)
	}

	// Add contacts to each other so PostMessage resolves peer
	cAlice.Storage.SavePeer(bobPK, bobNick, "contact")
	_ = engineBob.AddContact(aliceNick, alicePK)

	cAlice.StartRelays()
	defer cAlice.Close()

	aliceDMChan := make(chan *models.IncomingDMNotification, 10)
	cAlice.OnIncomingDM = func(dm *models.IncomingDMNotification) {
		aliceDMChan <- dm
	}
	for i := 0; i < 30; i++ {
		if cAlice.GetConnectedRelaysCount() > 0 && engineBob.client != nil && engineBob.client.GetConnectedRelaysCount() > 0 {
			break
		}
		time.Sleep(300 * time.Millisecond)
	}
	time.Sleep(1 * time.Second)

	// Step 1: Mobile (Bob) sends E2E to Alice (Desktop)
	mobileText := fmt.Sprintf("Mobile to Desktop Live at %d", time.Now().UnixNano())
	if err := engineBob.SendChatMessage("e2e", alicePK, mobileText, ""); err != nil {
		t.Fatalf("Mobile SendChatMessage failed: %v", err)
	}

	select {
	case dm := <-aliceDMChan:
		t.Logf("✅ Alice successfully received live OnIncomingDM: From=%s, Snippet=%s, IsLive=%v", dm.FromNick, dm.Snippet, dm.IsLive)
		if !strings.Contains(dm.Body, mobileText) && !strings.Contains(dm.Snippet, mobileText) {
			t.Errorf("Unexpected body in Alice DM: got %q, expected containing %q", dm.Body, mobileText)
		}
	case <-time.After(10 * time.Second):
		t.Fatalf("Alice (Desktop) did NOT receive live OnIncomingDM notification from Mobile within 10s!")
	}

	// Step 2: Alice (Desktop) replies to Bob (Mobile)
	desktopText := fmt.Sprintf("Desktop to Mobile Live at %d", time.Now().UnixNano())
	ok, sendErr := cAlice.PostMessage(bobPK, "Direct Message (E2E)", desktopText, true, "", "")
	if !ok {
		t.Fatalf("Alice PostMessage failed: %s", sendErr)
	}

	select {
	case dm := <-listenerBob.dmReceived:
		t.Logf("✅ Bob successfully received live OnIncomingDM: From=%s, Snippet=%s, IsLive=%v", dm.FromNick, dm.Snippet, dm.IsLive)
		if !strings.Contains(dm.Body, desktopText) && !strings.Contains(dm.Snippet, desktopText) {
			t.Errorf("Unexpected body in Bob DM: got %q, expected containing %q", dm.Body, desktopText)
		}
	case <-time.After(10 * time.Second):
		t.Fatalf("Bob (Mobile) did NOT receive live OnIncomingDM notification from Desktop within 10s!")
	}
}
