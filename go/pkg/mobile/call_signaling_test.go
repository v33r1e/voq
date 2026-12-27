package mobile

import (
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"nostr_bbs/pkg/client"
	"nostr_bbs/pkg/crypto"
	"nostr_bbs/pkg/logger"
	"nostr_bbs/pkg/models"
)


type callSigListener struct {
	mu          sync.Mutex
	states      []string
	lastPeer    string
	incomingCh  chan string
	connectedCh chan string
	idleCh      chan string
}

func newCallSigListener() *callSigListener {
	return &callSigListener{
		incomingCh:  make(chan string, 50),
		connectedCh: make(chan string, 50),
		idleCh:      make(chan string, 50),
	}
}

func (l *callSigListener) OnNewMessage(area string, messageJSON string) {}
func (l *callSigListener) OnIncomingDM(dmJSON string)                   {}
func (l *callSigListener) OnIncomingFileOffer(offerJSON string)        {}
func (l *callSigListener) OnCallStateChanged(state string, peerNick string, duration string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.states = append(l.states, state)
	l.lastPeer = peerNick
	if state == "incoming" {
		select {
		case l.incomingCh <- peerNick:
		default:
		}
	} else if state == "connected" || state == "active" {
		select {
		case l.connectedCh <- peerNick:
		default:
		}
	} else if state == "idle" {
		select {
		case l.idleCh <- peerNick:
		default:
		}
	}
}
func (l *callSigListener) OnCallAudioActivity(isMeSpeaking bool, isPeerSpeaking bool, myLvl, peerLvl int) {}
func (l *callSigListener) OnP2PTransferUpdate(fileId string, status string, progress float64, speed string) {}
func (l *callSigListener) OnNetworkChanged(netName string, onionAddr string, torConnected bool)             {}
func (l *callSigListener) OnLogMessage(level string, message string)                                         {}

func TestBidirectionalCallSignalingRepeated(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping live relay test in short mode")
	}
	logger.Init("test_call_sig")

	tempAliceDir, err := os.MkdirTemp("", "test_call_alice_*")
	if err != nil {
		t.Fatalf("MkdirTemp failed: %v", err)
	}
	defer os.RemoveAll(tempAliceDir)

	tempBobDir, err := os.MkdirTemp("", "test_call_bob_*")
	if err != nil {
		t.Fatalf("MkdirTemp failed: %v", err)
	}
	defer os.RemoveAll(tempBobDir)

	netKey := fmt.Sprintf("call_sig_net_%d", time.Now().UnixNano())

	aliceNick := fmt.Sprintf("alice_%d", time.Now().UnixNano())
	bobNick := fmt.Sprintf("bob_%d", time.Now().UnixNano()+999)

	// 1. Setup Alice (GUI Client)
	cAlice, err := client.NewNostrClientWithNetwork(aliceNick, "EN.NOSTR.BBS", false, netKey)
	if err != nil {
		t.Fatalf("NewNostrClient Alice failed: %v", err)
	}
	alicePK := hex.EncodeToString(cAlice.PubKeyBytes)

	// 2. Setup Bob (Mobile Engine)
	engineBob := &Engine{}
	listenerBob := newCallSigListener()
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

	cAlice.Storage.SavePeer(bobPK, bobNick, "contact")
	_ = engineBob.AddContact(aliceNick, alicePK)

	cAlice.StartRelays()
	defer cAlice.Close()
	defer engineBob.Close()

	t.Logf("Waiting for relays to connect... Alice=%s, Bob=%s", alicePK[:8], bobPK[:8])
	for i := 0; i < 30; i++ {
		time.Sleep(200 * time.Millisecond)
		if len(cAlice.GetRelayLatencies()) >= 1 && engineBob.client != nil && len(engineBob.client.GetRelayLatencies()) >= 1 {
			break
		}
	}
	time.Sleep(1500 * time.Millisecond)

	// Test Part 1: GUI -> Mobile call signaling
	t.Run("GUI_Calls_Mobile", func(t *testing.T) {
		t.Logf("--- Starting GUI -> Mobile call test ---")
		ok := cAlice.StartCall(bobPK, "relay")
		if !ok {
			t.Fatalf("cAlice.StartCall failed")
		}

		// Wait for Mobile to receive incoming call signal
		select {
		case caller := <-listenerBob.incomingCh:
			t.Logf("Mobile successfully received incoming call notification from: %s", caller)
		case <-time.After(8 * time.Second):
			t.Fatalf("Mobile DID NOT receive incoming call signal from GUI within 8s!")
		}

		incJSON := engineBob.GetIncomingCallJSON()
		t.Logf("Mobile incomingCallJSON: %s", incJSON)
		if !strings.Contains(incJSON, "incoming") && !strings.Contains(incJSON, "caller_nick") {
			t.Fatalf("GetIncomingCallJSON does not report incoming call! Got: %s", incJSON)
		}

		// GUI hangs up
		cAlice.HangupCall()
		time.Sleep(1 * time.Second)
	})

	// Test Part 2: Mobile -> GUI call signaling 3 times in a row!
	t.Run("Mobile_Calls_GUI_Three_Times", func(t *testing.T) {
		for cycle := 1; cycle <= 3; cycle++ {
			t.Logf("--- Starting Mobile -> GUI cycle %d/3 ---", cycle)

			guiIncoming := make(chan string, 1)
			cAlice.OnIncomingCall = func(callerNick, callerPK, mode string) {
				t.Logf("GUI received OnIncomingCall from <%s> (%s)", callerNick, callerPK[:8])
				select {
				case guiIncoming <- callerNick:
				default:
				}
			}

			ok := engineBob.StartVoiceCall(alicePK, "relay")
			if !ok {
				t.Fatalf("Cycle %d: engineBob.StartVoiceCall failed", cycle)
			}

			select {
			case caller := <-guiIncoming:
				t.Logf("Cycle %d: GUI successfully rang from caller: %s", cycle, caller)
			case <-time.After(8 * time.Second):
				t.Fatalf("Cycle %d: GUI DID NOT ring within 8s!", cycle)
			}

			// Clean hangup from Mobile
			engineBob.EndVoiceCall()
			time.Sleep(1 * time.Second)

			// Verify GUI ActiveCall is cleaned up
			if cAlice.ActiveCall != nil {
				t.Fatalf("Cycle %d: GUI ActiveCall still non-nil after hangup!", cycle)
			}
			t.Logf("Cycle %d completed cleanly", cycle)
		}
	})
}

// TestMobileToMobileRelayCallSignaling3Minutes tests mutual relay signaling between two mobile engines
// (Mallory8 and Mal) running bidirectional call cycles repeatedly for 3 minutes.
func TestMobileToMobileRelayCallSignaling3Minutes(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping live relay test in short mode")
	}
	logger.Init("test_mob_mob_3min")

	tempMalloryDir, err := os.MkdirTemp("", "test_mob_mallory_*")
	if err != nil {
		t.Fatalf("MkdirTemp failed: %v", err)
	}
	defer os.RemoveAll(tempMalloryDir)

	tempMalDir, err := os.MkdirTemp("", "test_mob_mal_*")
	if err != nil {
		t.Fatalf("MkdirTemp failed: %v", err)
	}
	defer os.RemoveAll(tempMalDir)

	netKey := fmt.Sprintf("mob_mob_net_%d", time.Now().UnixNano())
	malloryNick := fmt.Sprintf("mallory8_%d", time.Now().UnixNano())
	malNick := fmt.Sprintf("mal_%d", time.Now().UnixNano()+777)

	// 1. Setup Mallory (Mobile Engine 1)
	engineMallory := &Engine{}
	listenerMallory := newCallSigListener()
	if err := engineMallory.Init(tempMalloryDir, tempMalloryDir, listenerMallory); err != nil {
		t.Fatalf("EngineMallory Init failed: %v", err)
	}
	accMalloryJSON, err := engineMallory.CreateAccount(malloryNick, "Public Nostr BBS", netKey)
	if err != nil {
		t.Fatalf("EngineMallory CreateAccount failed: %v", err)
	}
	var accMalloryMap map[string]interface{}
	_ = json.Unmarshal([]byte(accMalloryJSON), &accMalloryMap)
	malloryPK, _ := accMalloryMap["pubkey"].(string)
	if malloryPK == "" && engineMallory.client != nil {
		malloryPK = hex.EncodeToString(engineMallory.client.PubKeyBytes)
	}

	// 2. Setup Mal (Mobile Engine 2)
	engineMal := &Engine{}
	listenerMal := newCallSigListener()
	if err := engineMal.Init(tempMalDir, tempMalDir, listenerMal); err != nil {
		t.Fatalf("EngineMal Init failed: %v", err)
	}
	accMalJSON, err := engineMal.CreateAccount(malNick, "Public Nostr BBS", netKey)
	if err != nil {
		t.Fatalf("EngineMal CreateAccount failed: %v", err)
	}
	var accMalMap map[string]interface{}
	_ = json.Unmarshal([]byte(accMalJSON), &accMalMap)
	malPK, _ := accMalMap["pubkey"].(string)
	if malPK == "" && engineMal.client != nil {
		malPK = hex.EncodeToString(engineMal.client.PubKeyBytes)
	}

	// Add contacts mutually
	_ = engineMallory.AddContact(malNick, malPK)
	_ = engineMal.AddContact(malloryNick, malloryPK)

	defer engineMallory.Close()
	defer engineMal.Close()

	t.Logf("Waiting for relays to connect... Mallory=%s (%s), Mal=%s (%s)", malloryNick, malloryPK[:8], malNick, malPK[:8])
	for i := 0; i < 40; i++ {
		time.Sleep(200 * time.Millisecond)
		if engineMallory.client != nil && len(engineMallory.client.GetRelayLatencies()) >= 1 &&
			engineMal.client != nil && len(engineMal.client.GetRelayLatencies()) >= 1 {
			break
		}
	}
	time.Sleep(2 * time.Second)

	// Target duration: default 15 seconds (smoke test), or configurable via env / endurance flag
	targetDuration := 15 * time.Second
	if envDur := os.Getenv("MOBILE_CALL_TEST_DURATION"); envDur != "" {
		if d, err := time.ParseDuration(envDur); err == nil && d > 5*time.Second {
			targetDuration = d
		}
	} else if os.Getenv("RUN_30MIN_TEST") == "1" {
		targetDuration = 180 * time.Second
	}

	t.Logf("⏱️ Starting Mobile-to-Mobile Relay Call Signaling Endurance Test (Target: %v)...", targetDuration)
	startTime := time.Now()
	cycle := 0
	totalSuccess := 0

	for time.Since(startTime) < targetDuration {
		cycle++
		elapsed := time.Since(startTime).Round(time.Second)
		t.Logf("━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━")
		t.Logf("📞 [Cycle %d | Elapsed: %v / %v] Direction: Mallory -> Mal via Relays", cycle, elapsed, targetDuration)

		// Step A: Mallory calls Mal via Relay
		ok := engineMallory.StartVoiceCall(malNick, "relay")
		if !ok {
			t.Fatalf("Cycle %d: engineMallory.StartVoiceCall failed", cycle)
		}

		select {
		case caller := <-listenerMal.incomingCh:
			t.Logf("Cycle %d: Mal received incoming call notification from: %s", cycle, caller)
		case <-time.After(10 * time.Second):
			t.Fatalf("Cycle %d: Mal DID NOT receive incoming call signal from Mallory within 10s!", cycle)
		}

		incJSON := engineMal.GetIncomingCallJSON()
		t.Logf("Cycle %d: Mal incoming call JSON: %s", cycle, incJSON)

		accepted := engineMal.AcceptIncomingCall()
		if !accepted {
			t.Fatalf("Cycle %d: engineMal.AcceptIncomingCall returned false", cycle)
		}

		select {
		case peer := <-listenerMallory.connectedCh:
			t.Logf("Cycle %d: Mallory received connected callback: %s", cycle, peer)
		case <-time.After(10 * time.Second):
			t.Fatalf("Cycle %d: Mallory DID NOT receive call connected signal within 10s!", cycle)
		}

		// Exchange live audio frames
		dummyPCM := make([]byte, 1280)
		for s := 0; s < len(dummyPCM)/2; s++ {
			dummyPCM[s*2] = byte((s * 3) & 0xff)
			dummyPCM[s*2+1] = byte(((s * 3) >> 8) & 0xff)
		}
		for f := 0; f < 5; f++ {
			engineMallory.PushAudioInput(dummyPCM)
			engineMal.PushAudioInput(dummyPCM)
			time.Sleep(40 * time.Millisecond)
		}

		// Hangup call
		engineMal.EndVoiceCall()
		for w := 0; w < 30; w++ {
			if (engineMallory.client.ActiveCall == nil || !engineMallory.client.ActiveCall.Running) &&
				(engineMal.client.ActiveCall == nil || !engineMal.client.ActiveCall.Running) {
				break
			}
			time.Sleep(100 * time.Millisecond)
		}
		if engineMallory.client.ActiveCall != nil && engineMallory.client.ActiveCall.Running {
			engineMallory.EndVoiceCall()
		}
		t.Logf("Cycle %d (Mallory -> Mal) SUCCESS", cycle)
		totalSuccess++
		time.Sleep(500 * time.Millisecond)

		if time.Since(startTime) >= targetDuration {
			break
		}

		// Step B: Mal calls Mallory via Relay
		t.Logf("📞 [Cycle %d | Elapsed: %v / %v] Direction: Mal -> Mallory via Relays", cycle, time.Since(startTime).Round(time.Second), targetDuration)
		ok = engineMal.StartVoiceCall(malloryNick, "relay")
		if !ok {
			t.Fatalf("Cycle %d: engineMal.StartVoiceCall failed", cycle)
		}

		select {
		case caller := <-listenerMallory.incomingCh:
			t.Logf("Cycle %d: Mallory received incoming call notification from: %s", cycle, caller)
		case <-time.After(10 * time.Second):
			t.Fatalf("Cycle %d: Mallory DID NOT receive incoming call signal from Mal within 10s!", cycle)
		}

		accepted = engineMallory.AcceptIncomingCall()
		if !accepted {
			t.Fatalf("Cycle %d: engineMallory.AcceptIncomingCall returned false", cycle)
		}

		select {
		case peer := <-listenerMal.connectedCh:
			t.Logf("Cycle %d: Mal received connected callback: %s", cycle, peer)
		case <-time.After(10 * time.Second):
			t.Fatalf("Cycle %d: Mal DID NOT receive call connected signal within 10s!", cycle)
		}

		for f := 0; f < 5; f++ {
			engineMallory.PushAudioInput(dummyPCM)
			engineMal.PushAudioInput(dummyPCM)
			time.Sleep(40 * time.Millisecond)
		}

		engineMallory.EndVoiceCall()
		for w := 0; w < 50; w++ {
			if (engineMallory.client.ActiveCall == nil || !engineMallory.client.ActiveCall.Running) &&
				(engineMal.client.ActiveCall == nil || !engineMal.client.ActiveCall.Running) {
				break
			}
			time.Sleep(100 * time.Millisecond)
		}

		if engineMal.client.ActiveCall != nil && engineMal.client.ActiveCall.Running {
			engineMal.EndVoiceCall()
		}
		t.Logf("Cycle %d (Mal -> Mallory) SUCCESS", cycle)
		totalSuccess++

		time.Sleep(1 * time.Second)
	}

	t.Logf("════════════════════════════════════════════════════════════")
	t.Logf("🎉 Mobile-to-Mobile Relay Call Signaling Endurance Test PASSED!")
	t.Logf("   Total Test Time: %v", time.Since(startTime).Round(time.Second))
	t.Logf("   Successful Calls Completed: %d across %d cycles (100%% success)", totalSuccess, cycle)
	t.Logf("════════════════════════════════════════════════════════════")
}

func TestCallSignalingDuplicateNickDisambiguation(t *testing.T) {
	logger.Init("test_call_sig_disambig")

	tempAliceDir, err := os.MkdirTemp("", "test_sig_alice_*")
	if err != nil {
		t.Fatalf("MkdirTemp failed: %v", err)
	}
	defer os.RemoveAll(tempAliceDir)

	tempMal1Dir, err := os.MkdirTemp("", "test_sig_mal1_*")
	if err != nil {
		t.Fatalf("MkdirTemp failed: %v", err)
	}
	defer os.RemoveAll(tempMal1Dir)

	tempMal2Dir, err := os.MkdirTemp("", "test_sig_mal2_*")
	if err != nil {
		t.Fatalf("MkdirTemp failed: %v", err)
	}
	defer os.RemoveAll(tempMal2Dir)

	netKey := fmt.Sprintf("call_sig_net_%d", time.Now().UnixNano())
	aliceNick := fmt.Sprintf("Alice_%d", time.Now().UnixNano())
	malBase := fmt.Sprintf("Mallory_%d", time.Now().UnixNano())

	// Alice
	engineAlice := &Engine{}
	listenerAlice := newCallSigListener()
	if err := engineAlice.Init(tempAliceDir, tempAliceDir, listenerAlice); err != nil {
		t.Fatalf("EngineAlice Init failed: %v", err)
	}
	accAliceJSON, err := engineAlice.CreateAccount(aliceNick, "Public Nostr BBS", netKey)
	if err != nil {
		t.Fatalf("EngineAlice CreateAccount failed: %v", err)
	}
	var accAliceMap map[string]interface{}
	_ = json.Unmarshal([]byte(accAliceJSON), &accAliceMap)
	alicePK, _ := accAliceMap["pubkey_hex"].(string)
	if alicePK == "" && engineAlice.client != nil {
		alicePK = hex.EncodeToString(engineAlice.client.PubKeyBytes)
	}

	// Mallory 1
	engineMal1 := &Engine{}
	listenerMal1 := newCallSigListener()
	if err := engineMal1.Init(tempMal1Dir, tempMal1Dir, listenerMal1); err != nil {
		t.Fatalf("EngineMal1 Init failed: %v", err)
	}
	accMal1JSON, err := engineMal1.CreateAccount(malBase, "Public Nostr BBS", netKey)
	if err != nil {
		t.Fatalf("EngineMal1 CreateAccount failed: %v", err)
	}
	var accMal1Map map[string]interface{}
	_ = json.Unmarshal([]byte(accMal1JSON), &accMal1Map)
	mal1PK, _ := accMal1Map["pubkey_hex"].(string)
	if mal1PK == "" && engineMal1.client != nil {
		mal1PK = hex.EncodeToString(engineMal1.client.PubKeyBytes)
	}

	// Mallory 2
	engineMal2 := &Engine{}
	listenerMal2 := newCallSigListener()
	if err := engineMal2.Init(tempMal2Dir, tempMal2Dir, listenerMal2); err != nil {
		t.Fatalf("EngineMal2 Init failed: %v", err)
	}
	priv2 := make([]byte, 32)
	for i := range priv2 {
		priv2[i] = byte(i + 42)
	}
	pub2, err := crypto.PubKeyGen(priv2)
	if err != nil {
		t.Fatalf("PubKeyGen Mal2 failed: %v", err)
	}
	mal2PK := hex.EncodeToString(pub2)
	priv2Hex := hex.EncodeToString(priv2)
	npub2 := crypto.GetNpub(pub2)

	cfg2 := models.ProfileConfig{
		Nickname:   malBase,
		PrivHex:    priv2Hex,
		PubHex:     mal2PK,
		Npub:       npub2,
		Area:       "EN.NOSTR.BBS",
		Relays:     models.DEFAULT_RELAYS,
		NetworkKey: netKey,
		SavedNetworks: models.SavedNetworkList{
			{Name: "Public Nostr BBS", Key: netKey},
			{Name: "Nostr BBS Global", Key: models.BBS_NETWORK_TAG},
		},
	}
	cfg2Data, _ := json.MarshalIndent(cfg2, "", "  ")
	netDir := filepath.Join(tempMal2Dir, "networks", netKey)
	_ = os.MkdirAll(netDir, 0755)
	if err := os.WriteFile(filepath.Join(netDir, fmt.Sprintf("nostr_%s.json", strings.ToLower(malBase))), cfg2Data, 0600); err != nil {
		t.Fatalf("WriteFile Mal2 config failed: %v", err)
	}
	if err := os.WriteFile(filepath.Join(tempMal2Dir, fmt.Sprintf("nostr_%s.json", strings.ToLower(malBase))), cfg2Data, 0600); err != nil {
		t.Fatalf("WriteFile Mal2 root config failed: %v", err)
	}
	if err := engineMal2.SelectAccount(malBase, "Public Nostr BBS", netKey); err != nil {
		t.Fatalf("SelectAccount Mal2 failed: %v", err)
	}

	defer engineAlice.Close()
	defer engineMal1.Close()
	defer engineMal2.Close()

	// Alice adds both Mallorys to contacts
	_ = engineAlice.AddContact(malBase, mal1PK)
	_ = engineAlice.AddContact(malBase, mal2PK)

	// Mallory2 adds Alice
	_ = engineMal2.AddContact(aliceNick, alicePK)

	t.Logf("Alice PK: %s", alicePK[:8])
	t.Logf("Mal1  PK: %s", mal1PK[:8])
	t.Logf("Mal2  PK: %s", mal2PK[:8])

	// Verify Alice's storage disambiguates both Mallorys with pubkey prefixes
	mal1Resolved := engineAlice.client.Storage.ResolveNick(mal1PK)
	mal2Resolved := engineAlice.client.Storage.ResolveNick(mal2PK)
	expectedMal1 := fmt.Sprintf("%s (%s)", malBase, mal1PK[:6])
	expectedMal2 := fmt.Sprintf("%s (%s)", malBase, mal2PK[:6])

	t.Logf("Alice resolved Mal1: %q (expected %q)", mal1Resolved, expectedMal1)
	t.Logf("Alice resolved Mal2: %q (expected %q)", mal2Resolved, expectedMal2)

	if mal1Resolved != expectedMal1 {
		t.Fatalf("Expected Alice to resolve Mal1 as %q, got %q", expectedMal1, mal1Resolved)
	}
	if mal2Resolved != expectedMal2 {
		t.Fatalf("Expected Alice to resolve Mal2 as %q, got %q", expectedMal2, mal2Resolved)
	}

	// Wait for relays
	for i := 0; i < 40; i++ {
		time.Sleep(200 * time.Millisecond)
		if engineAlice.client != nil && len(engineAlice.client.GetRelayLatencies()) >= 1 &&
			engineMal2.client != nil && len(engineMal2.client.GetRelayLatencies()) >= 1 {
			break
		}
	}
	time.Sleep(1 * time.Second)

	// Test Part 1: Alice dials Mallory2 by pubkey
	t.Run("Alice_Calls_Mallory2_By_Key", func(t *testing.T) {
		ok := engineAlice.StartVoiceCall(mal2PK, "relay")
		if !ok {
			t.Fatalf("StartVoiceCall to Mal2 by pubkey failed")
		}

		// Alice's active call status must report the disambiguated nick
		callSt := engineAlice.core.GetCallStatus()
		if callSt == nil {
			t.Fatalf("Alice CallStatus is nil")
		}
		if callSt.PeerNick != expectedMal2 {
			t.Fatalf("Alice CallStatus PeerNick expected %q, got %q", expectedMal2, callSt.PeerNick)
		}
		if !strings.EqualFold(callSt.PeerPK, mal2PK) {
			t.Fatalf("Alice CallStatus PeerPK expected %s, got %s", mal2PK, callSt.PeerPK)
		}

		// Mal2 receives incoming call
		select {
		case caller := <-listenerMal2.incomingCh:
			t.Logf("Mal2 received call from: %s", caller)
		case <-time.After(8 * time.Second):
			t.Fatalf("Mal2 did not receive incoming call from Alice within 8s")
		}

		// Mal1 MUST NOT receive any incoming call!
		select {
		case c := <-listenerMal1.incomingCh:
			t.Fatalf("Mal1 received unexpected call meant for Mal2: %s", c)
		default:
			t.Logf("Verified Mal1 did not receive call meant for Mal2")
		}

		engineAlice.EndVoiceCall()
		time.Sleep(1 * time.Second)
	})

	// Test Part 2: Mallory2 calls Alice, Alice receives incoming notification with disambiguated nick!
	t.Run("Mallory2_Calls_Alice_Shows_Disambiguated_Nick", func(t *testing.T) {
		ok := engineMal2.StartVoiceCall(alicePK, "relay")
		if !ok {
			t.Fatalf("Mal2 StartVoiceCall failed")
		}

		select {
		case caller := <-listenerAlice.incomingCh:
			t.Logf("Alice received incoming call notification: %s", caller)
			if caller != expectedMal2 {
				t.Fatalf("Alice incoming listener expected caller %q, got %q", expectedMal2, caller)
			}
		case <-time.After(8 * time.Second):
			t.Fatalf("Alice did not receive incoming call from Mal2 within 8s")
		}

		incJSON := engineAlice.GetIncomingCallJSON()
		t.Logf("Alice IncomingCallJSON: %s", incJSON)
		if !strings.Contains(incJSON, expectedMal2) {
			t.Fatalf("GetIncomingCallJSON must contain disambiguated caller %q, got: %s", expectedMal2, incJSON)
		}

		accepted := engineAlice.AcceptIncomingCall()
		if !accepted {
			t.Fatalf("Alice AcceptIncomingCall failed")
		}

		select {
		case peer := <-listenerMal2.connectedCh:
			t.Logf("Mal2 received connected: %s", peer)
		case <-time.After(8 * time.Second):
			t.Fatalf("Mal2 did not receive connected within 8s")
		}

		activeSt := engineAlice.core.GetCallStatus()
		if activeSt == nil || activeSt.PeerNick != expectedMal2 {
			t.Fatalf("Alice active call peer nick expected %q, got %+v", expectedMal2, activeSt)
		}

		engineAlice.EndVoiceCall()
		time.Sleep(1 * time.Second)
	})
}
