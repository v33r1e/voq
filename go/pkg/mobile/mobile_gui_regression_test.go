package mobile

import (
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"nostr_bbs/pkg/client"
	"nostr_bbs/pkg/logger"
	"nostr_bbs/pkg/models"
	"nostr_bbs/pkg/storage"
)

type regCallListener struct {
	incomingCh  chan string
	connectedCh chan string
	hangupCh    chan struct{}
}

func newRegCallListener() *regCallListener {
	return &regCallListener{
		incomingCh:  make(chan string, 10),
		connectedCh: make(chan string, 10),
		hangupCh:    make(chan struct{}, 10),
	}
}

func (l *regCallListener) OnNewMessage(area string, messageJSON string)               {}
func (l *regCallListener) OnIncomingDM(dmJSON string)                                 {}
func (l *regCallListener) OnIncomingFileOffer(offerJSON string)                       {}
func (l *regCallListener) OnCallAudioActivity(me, peer bool, myLvl, peerLvl int)     {}
func (l *regCallListener) OnP2PTransferUpdate(fid, st string, pr float64, sp string) {}
func (l *regCallListener) OnNetworkChanged(net, onion string, tor bool)               {}
func (l *regCallListener) OnLogMessage(level string, message string)                  {}

func (l *regCallListener) OnCallStateChanged(state, peerNick, duration string) {
	switch strings.ToLower(state) {
	case "incoming":
		select {
		case l.incomingCh <- peerNick:
		default:
		}
	case "connected", "active":
		select {
		case l.connectedCh <- peerNick:
		default:
		}
	case "idle", "completed":
		select {
		case l.hangupCh <- struct{}{}:
		default:
		}
	}
}

func TestMobileToGuiVoiceCall_DetailedRegression(t *testing.T) {
	logger.Init("mob_gui_regression")
	logger.EnableConsole(true)

	tempDir := filepath.Join(os.TempDir(), fmt.Sprintf("mob_gui_reg_%d", time.Now().UnixNano()))
	guiProf := fmt.Sprintf("gui_reg_%d", time.Now().UnixNano()%1000000)
	defer os.RemoveAll(tempDir)
	defer storage.DeleteLocalProfile(guiProf)

	mobListener := newRegCallListener()
	mobEngine := &Engine{}
	if err := mobEngine.Init(tempDir, tempDir, mobListener); err != nil {
		t.Fatalf("Mobile Engine Init failed: %v", err)
	}
	defer mobEngine.Close()

	mobNick := "MobileUser"
	accJSON, err := mobEngine.CreateAccount(mobNick, "default", "")
	if err != nil {
		t.Fatalf("CreateAccount failed: %v", err)
	}
	var accMap map[string]interface{}
	_ = json.Unmarshal([]byte(accJSON), &accMap)
	mobPK, _ := accMap["pubkey"].(string)

	guiClient, err := client.NewNostrClient(guiProf, "EN.NOSTR.BBS", false)
	if err != nil {
		t.Fatalf("GUI client init failed: %v", err)
	}
	guiClient.DisableHardwareAudio = true
	guiClient.Nickname = "DesktopGUI"
	guiClient.Running = true
	defer guiClient.Close()

	guiPKHex := hex.EncodeToString(guiClient.PubKeyBytes)

	// Add mutual contacts
	_ = mobEngine.AddContact("DesktopGUI", guiPKHex)
	if guiClient.Storage != nil {
		guiClient.Storage.SavePeer(mobPK, mobNick, "contact")
	}

	t.Logf("Mobile PK: %s, GUI PK: %s", mobPK, guiPKHex)

	// Intercept and route events directly between mobEngine.client and guiClient
	mobClient := mobEngine.client
	mobClient.Running = true

	routeEvent := func(fromName string, to *client.NostrClient, ev *models.Event) {
		t.Logf("[ROUTER from %s] Event Kind=%d, from=%s, tags=%v", fromName, ev.Kind, ev.PubKey[:min(8, len(ev.PubKey))], ev.Tags)
		to.HandleIncomingEvent(ev)
	}

	mobClient.OnBroadcastEvent = func(ev *models.Event) {
		routeEvent("Mobile", guiClient, ev)
	}
	guiClient.OnBroadcastEvent = func(ev *models.Event) {
		routeEvent("GUI", mobClient, ev)
	}

	// Case A: Mobile calls GUI
	t.Log("=== Step 1: Mobile initiates call to GUI ===")
	ok := mobEngine.StartVoiceCall("DesktopGUI", "relay")
	if !ok {
		t.Fatalf("StartVoiceCall failed")
	}

	// Wait briefly for signaling event to reach GUI
	time.Sleep(200 * time.Millisecond)

	// GUI should have incoming call
	inc := guiClient.GetIncomingCall()
	if inc == nil {
		t.Fatalf("GUI did not receive incoming call!")
	}
	t.Logf("GUI incoming call: %v", inc)

	t.Log("=== Step 2: GUI accepts call ===")
	guiClient.AcceptIncomingCall()

	// Wait for call connected on Mobile
	select {
	case peer := <-mobListener.connectedCh:
		t.Logf("Mobile connected with %s", peer)
	case <-time.After(3 * time.Second):
		t.Fatalf("Mobile did not transition to connected!")
	}

	time.Sleep(300 * time.Millisecond)

	// Verify both have ActiveCall running
	if mobClient.ActiveCall == nil || !mobClient.ActiveCall.Running {
		t.Fatalf("Mobile ActiveCall is not running!")
	}
	if guiClient.ActiveCall == nil || !guiClient.ActiveCall.Running {
		t.Fatalf("GUI ActiveCall is not running!")
	}

	t.Logf("Mobile ActiveCall: Mode=%s, DynamicCodec=%s, IsAnswered=%v, Running=%v",
		mobClient.ActiveCall.Mode, mobClient.ActiveCall.DynamicCodec, mobClient.ActiveCall.IsAnswered, mobClient.ActiveCall.Running)
	t.Logf("GUI ActiveCall: Mode=%s, DynamicCodec=%s, IsAnswered=%v, Running=%v",
		guiClient.ActiveCall.Mode, guiClient.ActiveCall.DynamicCodec, guiClient.ActiveCall.IsAnswered, guiClient.ActiveCall.Running)

	// Simulate Android environment: DynamicCodec is adpcm (or fallback to adpcm)
	mobClient.ActiveCall.Lock()
	mobClient.ActiveCall.DynamicCodec = "adpcm"
	mobClient.ActiveCall.Unlock()

	t.Log("=== Step 3: Mobile sends 10 frames of audio to GUI (using ADPCM like Android) ===")
	// Generate speech-like PCM (16kHz S16LE mono, 120ms = 3840 bytes)
	speechFrame := make([]byte, 3840)
	for i := 0; i < len(speechFrame)/2; i++ {
		val := int16(10000.0 * math.Sin(float64(i)*0.1))
		speechFrame[i*2] = byte(val & 0xff)
		speechFrame[i*2+1] = byte((val >> 8) & 0xff)
	}

	for f := 0; f < 10; f++ {
		mobEngine.PushAudioInput(speechFrame)
		time.Sleep(120 * time.Millisecond)
	}

	t.Log("=== Step 4: Check if GUI receives and decodes audio ===")
	time.Sleep(500 * time.Millisecond)

	var totalGuiAudioPopped int
	for p := 0; p < 20; p++ {
		chunk := guiClient.ActiveCall.PopPlaybackPCM(1280)
		if len(chunk) > 0 {
			totalGuiAudioPopped += len(chunk)
		}
	}

	t.Logf("Total GUI Audio Bytes Popped (Mobile -> GUI): %d", totalGuiAudioPopped)
	if totalGuiAudioPopped == 0 {
		t.Fatalf("FAILURE: Complete silence on GUI! 0 bytes popped from GUI playback buffer!")
	}

	t.Log("=== Step 4b: GUI sends audio to Mobile (GUI -> Mobile) ===")
	for f := 0; f < 10; f++ {
		guiClient.ActiveCall.PushMicrophonePCM(speechFrame)
		time.Sleep(120 * time.Millisecond)
	}
	time.Sleep(500 * time.Millisecond)

	var totalMobAudioPopped int
	for p := 0; p < 20; p++ {
		chunk := mobEngine.PollAudioOutput()
		if len(chunk) > 0 {
			totalMobAudioPopped += len(chunk)
		}
	}
	t.Logf("Total Mobile Audio Bytes Popped (GUI -> Mobile): %d", totalMobAudioPopped)
	if totalMobAudioPopped == 0 {
		t.Fatalf("FAILURE: Complete silence on Mobile! 0 bytes popped from Mobile playback buffer!")
	}

	// Hangup call
	t.Log("=== Step 5: Hangup active call ===")
	mobEngine.EndVoiceCall()
	time.Sleep(300 * time.Millisecond)

	// Case B: GUI calls Mobile (GUI is Caller, Mobile is Callee)
	t.Log("=== Case B: GUI calls Mobile ===")
	guiCallsMobile := guiClient.StartCall(mobNick, "relay")
	if !guiCallsMobile {
		t.Fatalf("guiClient.StartCall failed")
	}

	// Wait for Mobile incoming call
	select {
	case caller := <-mobListener.incomingCh:
		t.Logf("Mobile incoming call from %s", caller)
	case <-time.After(3 * time.Second):
		t.Fatalf("Mobile did not receive incoming call from GUI!")
	}

	// Mobile accepts call
	t.Log("=== Mobile accepts incoming call ===")
	if !mobEngine.AcceptIncomingCall() {
		t.Fatalf("mobEngine.AcceptIncomingCall failed")
	}

	time.Sleep(300 * time.Millisecond)

	if mobClient.ActiveCall == nil || !mobClient.ActiveCall.Running {
		t.Fatalf("Mobile ActiveCall is not running after accepting!")
	}
	if guiClient.ActiveCall == nil || !guiClient.ActiveCall.Running {
		t.Fatalf("GUI ActiveCall is not running after Mobile accepted!")
	}

	t.Log("=== Mobile sends audio to GUI (Mobile is Callee) ===")
	mobClient.ActiveCall.Lock()
	mobClient.ActiveCall.DynamicCodec = "adpcm"
	mobClient.ActiveCall.Unlock()

	for f := 0; f < 10; f++ {
		mobEngine.PushAudioInput(speechFrame)
		time.Sleep(120 * time.Millisecond)
	}

	time.Sleep(500 * time.Millisecond)

	var totalGuiAudioPoppedB int
	for p := 0; p < 20; p++ {
		chunk := guiClient.ActiveCall.PopPlaybackPCM(1280)
		if len(chunk) > 0 {
			totalGuiAudioPoppedB += len(chunk)
		}
	}

	t.Logf("Case B (GUI caller, Mobile callee) Total GUI Audio Bytes Popped (Mobile -> GUI): %d", totalGuiAudioPoppedB)
	if totalGuiAudioPoppedB == 0 {
		t.Fatalf("FAILURE Case B: Complete silence on GUI when Mobile is callee! 0 bytes popped!")
	}

	t.Log("=== Case B: GUI sends audio to Mobile (GUI -> Mobile) ===")
	for f := 0; f < 10; f++ {
		guiClient.ActiveCall.PushMicrophonePCM(speechFrame)
		time.Sleep(120 * time.Millisecond)
	}
	time.Sleep(500 * time.Millisecond)

	var totalMobAudioPoppedB int
	for p := 0; p < 20; p++ {
		chunk := mobEngine.PollAudioOutput()
		if len(chunk) > 0 {
			totalMobAudioPoppedB += len(chunk)
		}
	}
	t.Logf("Case B Total Mobile Audio Bytes Popped (GUI -> Mobile): %d", totalMobAudioPoppedB)
	if totalMobAudioPoppedB == 0 {
		t.Fatalf("FAILURE Case B: Complete silence on Mobile when GUI is caller! 0 bytes popped!")
	}
}
