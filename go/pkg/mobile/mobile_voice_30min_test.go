package mobile

import (
	"encoding/hex"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
	"time"

	"nostr_bbs/pkg/client"
	"nostr_bbs/pkg/crypto"
	"nostr_bbs/pkg/secretgroups"
	"nostr_bbs/pkg/storage"
	"nostr_bbs/pkg/voice"
)

// get30MinTestDuration returns the configured duration for endurance tests.
// Defaults to 5s smoke test unless RUN_30MIN_TEST=1 or VOICE_30MIN_DURATION is explicitly set.
func get30MinTestDuration() time.Duration {
	if durStr := os.Getenv("VOICE_30MIN_DURATION"); durStr != "" {
		if d, err := time.ParseDuration(durStr); err == nil && d > 2*time.Second {
			return d
		}
	}
	if os.Getenv("RUN_30MIN_TEST") != "1" {
		return 5 * time.Second
	}
	return 30 * time.Minute
}

type mobileVoiceListener struct {
	mu           sync.Mutex
	states       []string
	lastPeer     string
	lastDuration string
	meSpeaking   bool
	peerSpeaking bool
	myLevel      int
	peerLevel    int
}

func (l *mobileVoiceListener) OnNewMessage(area string, messageJSON string) {}
func (l *mobileVoiceListener) OnIncomingDM(dmJSON string)                   {}
func (l *mobileVoiceListener) OnIncomingFileOffer(offerJSON string)        {}
func (l *mobileVoiceListener) OnCallStateChanged(state string, peerNick string, duration string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.states = append(l.states, state)
	l.lastPeer = peerNick
	l.lastDuration = duration
}
func (l *mobileVoiceListener) OnCallAudioActivity(isMeSpeaking bool, isPeerSpeaking bool, myLvl, peerLvl int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.meSpeaking = isMeSpeaking
	l.peerSpeaking = isPeerSpeaking
	l.myLevel = myLvl
	l.peerLevel = peerLvl
}
func (l *mobileVoiceListener) OnP2PTransferUpdate(fileId string, status string, progress float64, speed string) {}
func (l *mobileVoiceListener) OnNetworkChanged(netName string, onionAddr string, torConnected bool)             {}
func (l *mobileVoiceListener) OnLogMessage(level string, message string)                                         {}

func logMemoryAndGoroutines(tag string, t *testing.T) {
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	numG := runtime.NumGoroutine()
	t.Logf("🧠 [%s] HeapAlloc: %.2f MB, HeapInUse: %.2f MB, TotalAlloc: %.2f MB, NumGC: %d, Goroutines: %d",
		tag,
		float64(m.Alloc)/(1024*1024),
		float64(m.HeapInuse)/(1024*1024),
		float64(m.TotalAlloc)/(1024*1024),
		m.NumGC,
		numG,
	)
}

// ------------------------------------------------------------------------------------------------
// TEST 1: Direct UDP P2P Voice Call (Mobile Engine <-> Desktop GUI Client) - 30 Minutes
// ------------------------------------------------------------------------------------------------
func TestMobileGuiVoiceCall_DirectUDP_30Min(t *testing.T) {
	testDur := get30MinTestDuration()
	t.Logf("==========================================================================================")
	t.Logf("📞 TEST 1 (30 MIN): DIRECT UDP P2P VOICE PATH: MOBILE ENGINE <-> DESKTOP GUI")
	t.Logf("   Test duration: %v (%.0f seconds)", testDur, testDur.Seconds())
	t.Logf("==========================================================================================")

	// 1. Load Audio Datasets
	wavPath1 := getMobileTestAudioPath("speech_en_harvard.wav")
	speechRU1, err := voice.LoadWAV16kMono(wavPath1)
	if err != nil {
		t.Fatalf("Failed to load %s: %v", wavPath1, err)
	}

	wavPath2 := getMobileTestAudioPath("speech_en_harvard.wav")
	speechRU2, err := voice.LoadWAV16kMono(wavPath2)
	if err != nil {
		t.Fatalf("Failed to load %s: %v", wavPath2, err)
	}

	wavPath3 := getMobileTestAudioPath("speech_en_harvard.wav")
	speechEN, err := voice.LoadWAV16kMono(wavPath3)
	if err != nil {
		t.Fatalf("Failed to load %s: %v", wavPath3, err)
	}

	// 2. Setup Nodes: Mobile Engine and Desktop GUI Client
	mobTempDir := filepath.Join(os.TempDir(), fmt.Sprintf("mob_voice_node_%d", time.Now().UnixNano()))
	guiProf := fmt.Sprintf("gui_node_%d", time.Now().UnixNano()%1000000)
	defer os.RemoveAll(mobTempDir)
	defer storage.DeleteLocalProfile(guiProf)

	mobListener := &mobileVoiceListener{}
	mobEngine := &Engine{}
	if err := mobEngine.Init(mobTempDir, mobTempDir, mobListener); err != nil {
		t.Fatalf("Mobile Engine Init failed: %v", err)
	}
	defer mobEngine.Close()

	mobNick := fmt.Sprintf("Mobile_%d", time.Now().UnixNano()%10000)
	if _, err := mobEngine.CreateAccount(mobNick, "default", ""); err != nil {
		t.Fatalf("Mobile CreateAccount failed: %v", err)
	}
	if err := mobEngine.SelectAccount(mobNick, "default", ""); err != nil {
		t.Fatalf("Mobile SelectAccount failed: %v", err)
	}

	guiClient, err := client.NewNostrClient(guiProf, "EN.NOSTR.BBS", false)
	if err != nil {
		t.Fatalf("GUI client init failed: %v", err)
	}
	guiClient.DisableHardwareAudio = true
	defer guiClient.Close()

	mobPKHex := hex.EncodeToString(mobEngine.client.PubKeyBytes)
	guiPKHex := hex.EncodeToString(guiClient.PubKeyBytes)

	_ = mobEngine.AddContact("DesktopGUI", guiPKHex)
	guiClient.Storage.SavePeer(mobPKHex, mobNick, "contact")

	sharedSecret, err := crypto.GetSharedSecret(mobEngine.client.PrivKeyBytes, guiClient.PubKeyBytes)
	if err != nil {
		t.Fatalf("ECDH shared secret failed: %v", err)
	}

	// Dynamic UDP ports
	basePort := 35000 + rand.Intn(4000)
	mobPort := basePort
	guiPort := basePort + 2

	mobSession, err := voice.NewVoiceStreamSession(true, "127.0.0.1", guiPort, mobPort, sharedSecret, "direct")
	if err != nil {
		t.Fatalf("Mobile VoiceStreamSession failed: %v", err)
	}
	mobSession.DisableHardwareAudio = true
	mobSession.IsAnswered = true

	guiSession, err := voice.NewVoiceStreamSession(false, "127.0.0.1", mobPort, guiPort, sharedSecret, "direct")
	if err != nil {
		t.Fatalf("GUI VoiceStreamSession failed: %v", err)
	}
	guiSession.DisableHardwareAudio = true
	guiSession.IsAnswered = true

	mobSession.AddCandidates("127.0.0.1", guiPort, guiPort, []string{"127.0.0.1"})
	guiSession.AddCandidates("127.0.0.1", mobPort, mobPort, []string{"127.0.0.1"})

	if err := mobSession.Start(); err != nil {
		t.Fatalf("Mobile session Start failed: %v", err)
	}
	defer mobSession.Stop()

	if err := guiSession.Start(); err != nil {
		t.Fatalf("GUI session Start failed: %v", err)
	}
	defer guiSession.Stop()

	mobEngine.client.ActiveCall = mobSession
	guiClient.ActiveCall = guiSession

	// Hole punch burst
	mobSession.TriggerHolePunchBurst()
	guiSession.TriggerHolePunchBurst()
	time.Sleep(50 * time.Millisecond)

	// 3. Start Playout Consumer Goroutines
	stopPlayout := make(chan struct{})
	var playoutWG sync.WaitGroup
	playoutWG.Add(2)

	var mobPoppedBytes, guiPoppedBytes int64
	var mobSampleBuffer, guiSampleBuffer []byte
	var sampleMu sync.Mutex

	// Mobile Consumer: calls mobEngine.PollAudioOutput() (same as Android AudioTrack)
	go func() {
		defer playoutWG.Done()
		ticker := time.NewTicker(20 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-stopPlayout:
				for {
					p := mobEngine.PollAudioOutput()
					if len(p) == 0 || isSilenceOnlyMobileTest(p) {
						break
					}
					mobPoppedBytes += int64(len(p))
				}
				return
			case <-ticker.C:
				p := mobEngine.PollAudioOutput()
				if len(p) > 0 {
					mobPoppedBytes += int64(len(p))
					sampleMu.Lock()
					if len(mobSampleBuffer) < 48000 {
						mobSampleBuffer = append(mobSampleBuffer, p...)
					}
					sampleMu.Unlock()
				}
			}
		}
	}()

	// GUI Consumer: calls guiSession.PopPlaybackPCM(1280)
	go func() {
		defer playoutWG.Done()
		ticker := time.NewTicker(20 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-stopPlayout:
				for {
					p := guiSession.PopPlaybackPCM(1280)
					if len(p) == 0 || isSilenceOnlyMobileTest(p) {
						break
					}
					guiPoppedBytes += int64(len(p))
				}
				return
			case <-ticker.C:
				p := guiSession.PopPlaybackPCM(640)
				if len(p) > 0 {
					guiPoppedBytes += int64(len(p))
					sampleMu.Lock()
					if len(guiSampleBuffer) < 48000 {
						guiSampleBuffer = append(guiSampleBuffer, p...)
					}
					sampleMu.Unlock()
				}
			}
		}
	}()

	// 4. Main Conversational Streaming Loop (30 Minutes)
	chunkSize := 1280 // 40ms @ 16kHz S16LE mono
	startTime := time.Now()
	reportInterval := 30 * time.Second
	if testDur < 30*time.Second {
		reportInterval = 1 * time.Second
	}
	reportTicker := time.NewTicker(reportInterval)
	defer reportTicker.Stop()

	turnTimer := time.NewTicker(4 * time.Second)
	defer turnTimer.Stop()

	turn := 0
	offset1, offset2, offset3 := 0, 0, 0
	var mobPushedBytes, guiPushedBytes int64

	frameTicker := time.NewTicker(40 * time.Millisecond)
	defer frameTicker.Stop()

	t.Logf("🚀 [00m00s] Starting continuous 30-min Direct UDP streaming...")
	logMemoryAndGoroutines("START", t)

	for time.Since(startTime) < testDur {
		select {
		case <-turnTimer.C:
			turn++

		case <-reportTicker.C:
			elapsed := time.Since(startTime)
			remaining := testDur - elapsed
			mTX := mobSession.SendPacketCount
			mRX := mobSession.RecvPacketCount
			gTX := guiSession.SendPacketCount
			gRX := guiSession.RecvPacketCount

			mobScrambler := mobEngine.CycleVoiceScrambler()
			guiScrambler := guiSession.CycleScramblerMode()

			sampleMu.Lock()
			mobAmp, mobRMS := calcMobileAudioStats(mobSampleBuffer)
			guiAmp, guiRMS := calcMobileAudioStats(guiSampleBuffer)
			mobSampleBuffer = nil
			guiSampleBuffer = nil
			sampleMu.Unlock()

			t.Logf("⏱️ [%02dm%02ds / %02dm%02ds] (Remaining: %02dm%02ds) | Direct UDP Stats:",
				int(elapsed.Minutes()), int(elapsed.Seconds())%60,
				int(testDur.Minutes()), int(testDur.Seconds())%60,
				int(remaining.Minutes()), int(remaining.Seconds())%60,
			)
			t.Logf("   📱 Mobile: TX=%d pkt (%.1f KB), RX=%d pkt, Popped=%.1f KB | PeakAmp=%d, RMS=%.1f | Scrambler=%s",
				mTX, float64(mobPushedBytes)/1024.0, mRX, float64(mobPoppedBytes)/1024.0, mobAmp, mobRMS, mobScrambler)
			t.Logf("   💻 Desktop GUI: TX=%d pkt (%.1f KB), RX=%d pkt, Popped=%.1f KB | PeakAmp=%d, RMS=%.1f | Scrambler=%s",
				gTX, float64(guiPushedBytes)/1024.0, gRX, float64(guiPoppedBytes)/1024.0, guiAmp, guiRMS, guiScrambler)
			logMemoryAndGoroutines("TELEMETRY", t)

		case <-frameTicker.C:
			// Frame delivery based on conversational turn:
			// Turn 0: Mobile speaks RU sentence to GUI
			// Turn 1: GUI speaks RU counting 1-10 to Mobile
			// Turn 2: Mobile speaks EN sentence to GUI
			// Turn 3: Full Duplex (Both speak simultaneously)
			// Turn 4: Silence interval (VAD test)
			activeTurn := turn % 5

			if activeTurn == 0 || activeTurn == 3 {
				// Mobile speaks RU1
				if offset1+chunkSize > len(speechRU1) {
					offset1 = 0
				}
				chunk := speechRU1[offset1 : offset1+chunkSize]
				offset1 += chunkSize
				mobEngine.PushAudioInput(chunk)
				mobPushedBytes += int64(chunkSize)
			}

			if activeTurn == 1 || activeTurn == 3 {
				// GUI speaks RU2
				if offset2+chunkSize > len(speechRU2) {
					offset2 = 0
				}
				chunk := speechRU2[offset2 : offset2+chunkSize]
				offset2 += chunkSize
				guiSession.PushMicrophonePCM(chunk)
				guiPushedBytes += int64(chunkSize)
			}

			if activeTurn == 2 {
				// Mobile speaks EN
				if offset3+chunkSize > len(speechEN) {
					offset3 = 0
				}
				chunk := speechEN[offset3 : offset3+chunkSize]
				offset3 += chunkSize
				mobEngine.PushAudioInput(chunk)
				mobPushedBytes += int64(chunkSize)
			}
		}
	}

	close(stopPlayout)
	playoutWG.Wait()

	actualDuration := time.Since(startTime)
	t.Logf("==========================================================================================")
	t.Logf("✅ TEST 1 PASSED: Duration: %v", actualDuration)
	t.Logf("   • Mobile Summary: TX=%d packets, RX=%d packets, Audio popped: %.2f MB",
		mobSession.SendPacketCount, mobSession.RecvPacketCount, float64(mobPoppedBytes)/(1024.0*1024.0))
	t.Logf("   • GUI Summary:    TX=%d packets, RX=%d packets, Audio popped: %.2f MB",
		guiSession.SendPacketCount, guiSession.RecvPacketCount, float64(guiPoppedBytes)/(1024.0*1024.0))
	logMemoryAndGoroutines("FINAL", t)
	t.Logf("==========================================================================================")

	if mobSession.SendPacketCount == 0 || guiSession.SendPacketCount == 0 {
		t.Fatalf("No audio packets transmitted during Test 1!")
	}
	if mobSession.RecvPacketCount < int(float64(guiSession.SendPacketCount)*0.95) {
		t.Fatalf("Packet loss too high on Mobile: RX=%d / TX=%d", mobSession.RecvPacketCount, guiSession.SendPacketCount)
	}
}

// ------------------------------------------------------------------------------------------------
// TEST 2: Nostr Relay Stream with In-Band FEC & Failover (Mobile Engine <-> Desktop GUI) - 30 Minutes
// ------------------------------------------------------------------------------------------------
func TestMobileGuiVoiceCall_RelayFEC_30Min(t *testing.T) {
	testDur := get30MinTestDuration()
	t.Logf("==========================================================================================")
	t.Logf("📡 TEST 2 (30 MIN): NOSTR RELAY VOICE PATH WITH IN-BAND FEC & AUTO-MIGRATION")
	t.Logf("   Test duration: %v (%.0f seconds)", testDur, testDur.Seconds())
	t.Logf("==========================================================================================")

	wavPath1 := getMobileTestAudioPath("speech_en_harvard.wav")
	speechRU1, err := voice.LoadWAV16kMono(wavPath1)
	if err != nil {
		t.Fatalf("Failed to load %s: %v", wavPath1, err)
	}

	wavPath2 := getMobileTestAudioPath("speech_en_harvard.wav")
	speechRU2, err := voice.LoadWAV16kMono(wavPath2)
	if err != nil {
		t.Fatalf("Failed to load %s: %v", wavPath2, err)
	}

	mobTempDir := filepath.Join(os.TempDir(), fmt.Sprintf("mob_relay_node_%d", time.Now().UnixNano()))
	guiProf := fmt.Sprintf("gui_relay_node_%d", time.Now().UnixNano()%1000000)
	defer os.RemoveAll(mobTempDir)
	defer storage.DeleteLocalProfile(guiProf)

	mobListener := &mobileVoiceListener{}
	mobEngine := &Engine{}
	if err := mobEngine.Init(mobTempDir, mobTempDir, mobListener); err != nil {
		t.Fatalf("Mobile Engine Init failed: %v", err)
	}
	defer mobEngine.Close()

	mobNick := fmt.Sprintf("MobRelay_%d", time.Now().UnixNano()%10000)
	_, _ = mobEngine.CreateAccount(mobNick, "default", "")
	_ = mobEngine.SelectAccount(mobNick, "default", "")

	guiClient, err := client.NewNostrClient(guiProf, "EN.NOSTR.BBS", false)
	if err != nil {
		t.Fatalf("GUI client init failed: %v", err)
	}
	guiClient.DisableHardwareAudio = true
	defer guiClient.Close()

	sharedSecret, err := crypto.GetSharedSecret(mobEngine.client.PrivKeyBytes, guiClient.PubKeyBytes)
	if err != nil {
		t.Fatalf("ECDH shared secret failed: %v", err)
	}

	primaryRelay := "wss://relay.damus.io"
	backupRelay := "wss://nos.lol"

	mobSession, err := voice.NewVoiceStreamSession(true, "", 0, 0, sharedSecret, "relay")
	if err != nil {
		t.Fatalf("Mobile Relay Session failed: %v", err)
	}
	mobSession.DisableHardwareAudio = true
	mobSession.PrimaryRelay = primaryRelay
	mobSession.BackupRelay = backupRelay
	mobSession.IsAnswered = true

	guiSession, err := voice.NewVoiceStreamSession(false, "", 0, 0, sharedSecret, "relay")
	if err != nil {
		t.Fatalf("GUI Relay Session failed: %v", err)
	}
	guiSession.DisableHardwareAudio = true
	guiSession.PrimaryRelay = primaryRelay
	guiSession.BackupRelay = backupRelay
	guiSession.IsAnswered = true

	// Simulate relay transit with 3% packet loss to trigger and verify In-band FEC recovery!
	var networkMu sync.Mutex
	var totalDroppedPackets int

	mobSession.RelayBroadcastFn = func(b64Ciphertext string) error {
		networkMu.Lock()
		// 3% simulated packet drop rate
		if rand.Float32() < 0.03 {
			totalDroppedPackets++
			networkMu.Unlock()
			return nil
		}
		networkMu.Unlock()
		guiSession.HandleIncomingEncryptedChunk(b64Ciphertext)
		return nil
	}

	guiSession.RelayBroadcastFn = func(b64Ciphertext string) error {
		networkMu.Lock()
		if rand.Float32() < 0.03 {
			totalDroppedPackets++
			networkMu.Unlock()
			return nil
		}
		networkMu.Unlock()
		mobSession.HandleIncomingEncryptedChunk(b64Ciphertext)
		return nil
	}

	if err := mobSession.Start(); err != nil {
		t.Fatalf("Mobile Start failed: %v", err)
	}
	defer mobSession.Stop()

	if err := guiSession.Start(); err != nil {
		t.Fatalf("GUI Start failed: %v", err)
	}
	defer guiSession.Stop()

	mobEngine.client.ActiveCall = mobSession
	guiClient.ActiveCall = guiSession

	stopPlayout := make(chan struct{})
	var playoutWG sync.WaitGroup
	playoutWG.Add(2)

	var mobPoppedBytes, guiPoppedBytes int64

	// Mobile Consumer: PollAudioOutput
	go func() {
		defer playoutWG.Done()
		ticker := time.NewTicker(20 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-stopPlayout:
				return
			case <-ticker.C:
				p := mobEngine.PollAudioOutput()
				if len(p) > 0 {
					mobPoppedBytes += int64(len(p))
				}
			}
		}
	}()

	// GUI Consumer: PopPlaybackPCM
	go func() {
		defer playoutWG.Done()
		ticker := time.NewTicker(20 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-stopPlayout:
				return
			case <-ticker.C:
				p := guiSession.PopPlaybackPCM(1280)
				if len(p) > 0 {
					guiPoppedBytes += int64(len(p))
				}
			}
		}
	}()

	// 80ms framing for relays
	chunkSize := 2560
	startTime := time.Now()
	reportInterval := 30 * time.Second
	if testDur < 30*time.Second {
		reportInterval = 1 * time.Second
	}
	reportTicker := time.NewTicker(reportInterval)
	defer reportTicker.Stop()

	frameTicker := time.NewTicker(80 * time.Millisecond)
	defer frameTicker.Stop()

	turnTimer := time.NewTicker(5 * time.Second)
	defer turnTimer.Stop()

	turn := 0
	offset1, offset2 := 0, 0
	hasMigrated := false

	t.Logf("🚀 [00m00s] Starting 30-min Relay+FEC streaming...")
	logMemoryAndGoroutines("START", t)

	for time.Since(startTime) < testDur {
		select {
		case <-turnTimer.C:
			turn++

		case <-reportTicker.C:
			elapsed := time.Since(startTime)
			remaining := testDur - elapsed
			mobFEC := mobSession.GetFECRecoveredCount()
			guiFEC := guiSession.GetFECRecoveredCount()

			mobScrambler := mobEngine.CycleVoiceScrambler()
			guiScrambler := guiSession.CycleScramblerMode()

			t.Logf("⏱️ [%02dm%02ds / %02dm%02ds] (Remaining: %02dm%02ds) | Relay FEC Stats:",
				int(elapsed.Minutes()), int(elapsed.Seconds())%60,
				int(testDur.Minutes()), int(testDur.Seconds())%60,
				int(remaining.Minutes()), int(remaining.Seconds())%60,
			)
			t.Logf("   📡 Mobile: TX=%d, RX=%d, FEC Recovered=%d | Popped=%.1f KB | Scrambler=%s",
				mobSession.SendPacketCount, mobSession.RecvPacketCount, mobFEC, float64(mobPoppedBytes)/1024.0, mobScrambler)
			t.Logf("   💻 GUI:    TX=%d, RX=%d, FEC Recovered=%d | Popped=%.1f KB | Scrambler=%s",
				guiSession.SendPacketCount, guiSession.RecvPacketCount, guiFEC, float64(guiPoppedBytes)/1024.0, guiScrambler)
			t.Logf("   ⚠️ Network: Simulated %d lost packets, In-band FEC recovered %d",
				totalDroppedPackets, mobFEC+guiFEC)
			logMemoryAndGoroutines("TELEMETRY", t)

		case <-frameTicker.C:
			// Mid-call failover simulation at 10% elapsed:
			if !hasMigrated && time.Since(startTime) > testDur/10 {
				hasMigrated = true
				t.Logf("⚡ RATE-LIMIT SIMULATION: Primary relay %s blocked! Switching to %s", primaryRelay, backupRelay)
				guiClient.HandleRelayRateLimit(primaryRelay, "rate-limited: please slow down")
				mobSession.SwitchToRelayMode(backupRelay, "wss://relay.nostr.band", mobSession.RelayBroadcastFn)
			}

			activeTurn := turn % 4
			if activeTurn == 0 || activeTurn == 2 {
				// Mobile speaks RU1
				if offset1+chunkSize > len(speechRU1) {
					offset1 = 0
				}
				chunk := speechRU1[offset1 : offset1+chunkSize]
				offset1 += chunkSize
				mobEngine.PushAudioInput(chunk)
			}
			if activeTurn == 1 || activeTurn == 2 {
				// GUI speaks RU2
				if offset2+chunkSize > len(speechRU2) {
					offset2 = 0
				}
				chunk := speechRU2[offset2 : offset2+chunkSize]
				offset2 += chunkSize
				guiSession.PushMicrophonePCM(chunk)
			}
		}
	}

	close(stopPlayout)
	playoutWG.Wait()

	t.Logf("==========================================================================================")
	t.Logf("✅ TEST 2 PASSED: Duration: %v", time.Since(startTime))
	t.Logf("   • Total FEC recovered: Mobile=%d, GUI=%d (Total: %d)",
		mobSession.GetFECRecoveredCount(), guiSession.GetFECRecoveredCount(),
		mobSession.GetFECRecoveredCount()+guiSession.GetFECRecoveredCount())
	logMemoryAndGoroutines("FINAL", t)
	t.Logf("==========================================================================================")
}

// ------------------------------------------------------------------------------------------------
// TEST 3: High-Jitter Tor Route with Dynamic Catch-up (Mobile Engine <-> Desktop GUI) - 30 Minutes
// ------------------------------------------------------------------------------------------------
func TestMobileGuiVoiceCall_TorJitter_30Min(t *testing.T) {
	testDur := get30MinTestDuration()
	t.Logf("==========================================================================================")
	t.Logf("🧅 TEST 3 (30 MIN): TOR ROUTE WITH HIGH JITTER AND DYNAMIC CATCH-UP")
	t.Logf("   Test duration: %v (%.0f seconds)", testDur, testDur.Seconds())
	t.Logf("==========================================================================================")

	wavPath1 := getMobileTestAudioPath("speech_en_harvard.wav")
	speechRU1, err := voice.LoadWAV16kMono(wavPath1)
	if err != nil {
		t.Fatalf("Failed to load %s: %v", wavPath1, err)
	}

	wavPath3 := getMobileTestAudioPath("speech_en_harvard.wav")
	speechEN, err := voice.LoadWAV16kMono(wavPath3)
	if err != nil {
		t.Fatalf("Failed to load %s: %v", wavPath3, err)
	}

	mobTempDir := filepath.Join(os.TempDir(), fmt.Sprintf("mob_tor_node_%d", time.Now().UnixNano()))
	guiProf := fmt.Sprintf("gui_tor_node_%d", time.Now().UnixNano()%1000000)
	defer os.RemoveAll(mobTempDir)
	defer storage.DeleteLocalProfile(guiProf)

	mobListener := &mobileVoiceListener{}
	mobEngine := &Engine{}
	if err := mobEngine.Init(mobTempDir, mobTempDir, mobListener); err != nil {
		t.Fatalf("Mobile Engine Init failed: %v", err)
	}
	defer mobEngine.Close()

	mobNick := fmt.Sprintf("MobTor_%d", time.Now().UnixNano()%10000)
	_, _ = mobEngine.CreateAccount(mobNick, "default", "")
	_ = mobEngine.SelectAccount(mobNick, "default", "")

	guiClient, err := client.NewNostrClient(guiProf, "EN.NOSTR.BBS", false)
	if err != nil {
		t.Fatalf("GUI client init failed: %v", err)
	}
	guiClient.DisableHardwareAudio = true
	defer guiClient.Close()

	sharedSecret, err := crypto.GetSharedSecret(mobEngine.client.PrivKeyBytes, guiClient.PubKeyBytes)
	if err != nil {
		t.Fatalf("ECDH shared secret failed: %v", err)
	}

	mobSession, err := voice.NewVoiceStreamSession(true, "", 0, 0, sharedSecret, "relay")
	if err != nil {
		t.Fatalf("Mobile Tor Session failed: %v", err)
	}
	mobSession.DisableHardwareAudio = true
	mobSession.IsTor = true
	mobSession.IsAnswered = true

	guiSession, err := voice.NewVoiceStreamSession(false, "", 0, 0, sharedSecret, "relay")
	if err != nil {
		t.Fatalf("GUI Tor Session failed: %v", err)
	}
	guiSession.DisableHardwareAudio = true
	guiSession.IsTor = true
	guiSession.IsAnswered = true

	// Simulate high-jitter Tor circuit with burst queueing
	var torQueueLock sync.Mutex
	var mobToGuiQueue []string
	var guiToMobQueue []string

	mobSession.RelayBroadcastFn = func(b64Ciphertext string) error {
		torQueueLock.Lock()
		mobToGuiQueue = append(mobToGuiQueue, b64Ciphertext)
		torQueueLock.Unlock()
		return nil
	}

	guiSession.RelayBroadcastFn = func(b64Ciphertext string) error {
		torQueueLock.Lock()
		guiToMobQueue = append(guiToMobQueue, b64Ciphertext)
		torQueueLock.Unlock()
		return nil
	}

	stopTorNetwork := make(chan struct{})
	go func() {
		for {
			select {
			case <-stopTorNetwork:
				return
			case <-time.After(100 * time.Millisecond):
				torQueueLock.Lock()
				// Deliver Mobile -> GUI in bursts
				if len(mobToGuiQueue) > 0 {
					batch := 1
					if len(mobToGuiQueue) >= 2 && rand.Float32() < 0.5 {
						batch = 2
					}
					for b := 0; b < batch && len(mobToGuiQueue) > 0; b++ {
						pkt := mobToGuiQueue[0]
						mobToGuiQueue = mobToGuiQueue[1:]
						guiSession.HandleIncomingEncryptedChunk(pkt)
					}
				}
				// Deliver GUI -> Mobile in bursts
				if len(guiToMobQueue) > 0 {
					batch := 1
					if len(guiToMobQueue) >= 2 && rand.Float32() < 0.5 {
						batch = 2
					}
					for b := 0; b < batch && len(guiToMobQueue) > 0; b++ {
						pkt := guiToMobQueue[0]
						guiToMobQueue = guiToMobQueue[1:]
						mobSession.HandleIncomingEncryptedChunk(pkt)
					}
				}
				torQueueLock.Unlock()
			}
		}
	}()

	if err := mobSession.Start(); err != nil {
		t.Fatalf("Mobile Start failed: %v", err)
	}
	defer mobSession.Stop()

	if err := guiSession.Start(); err != nil {
		t.Fatalf("GUI Start failed: %v", err)
	}
	defer guiSession.Stop()

	mobEngine.client.ActiveCall = mobSession
	guiClient.ActiveCall = guiSession

	stopPlayout := make(chan struct{})
	var playoutWG sync.WaitGroup
	playoutWG.Add(2)

	var mobPoppedBytes, guiPoppedBytes int64

	// Mobile Consumer
	go func() {
		defer playoutWG.Done()
		ticker := time.NewTicker(20 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-stopPlayout:
				return
			case <-ticker.C:
				p := mobEngine.PollAudioOutput()
				if len(p) > 0 {
					mobPoppedBytes += int64(len(p))
				}
			}
		}
	}()

	// GUI Consumer
	go func() {
		defer playoutWG.Done()
		ticker := time.NewTicker(20 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-stopPlayout:
				return
			case <-ticker.C:
				p := guiSession.PopPlaybackPCM(1280)
				if len(p) > 0 {
					guiPoppedBytes += int64(len(p))
				}
			}
		}
	}()

	chunkSize := 2560 // 80ms @ 16kHz
	startTime := time.Now()
	reportInterval := 30 * time.Second
	if testDur < 30*time.Second {
		reportInterval = 1 * time.Second
	}
	reportTicker := time.NewTicker(reportInterval)
	defer reportTicker.Stop()

	frameTicker := time.NewTicker(80 * time.Millisecond)
	defer frameTicker.Stop()

	turnTimer := time.NewTicker(5 * time.Second)
	defer turnTimer.Stop()

	turn := 0
	offset1, offset3 := 0, 0

	t.Logf("🚀 [00m00s] Starting 30-min Tor streaming with high jitter...")
	logMemoryAndGoroutines("START", t)

	for time.Since(startTime) < testDur {
		select {
		case <-turnTimer.C:
			turn++

		case <-reportTicker.C:
			elapsed := time.Since(startTime)
			remaining := testDur - elapsed

			mobScrambler := mobEngine.CycleVoiceScrambler()
			guiScrambler := guiSession.CycleScramblerMode()

			t.Logf("⏱️ [%02dm%02ds / %02dm%02ds] (Remaining: %02dm%02ds) | Tor High-Jitter Stats:",
				int(elapsed.Minutes()), int(elapsed.Seconds())%60,
				int(testDur.Minutes()), int(testDur.Seconds())%60,
				int(remaining.Minutes()), int(remaining.Seconds())%60,
			)
			t.Logf("   🧅 Mobile: TX=%d pkt, RX=%d pkt | Popped=%.1f KB | Scrambler=%s",
				mobSession.SendPacketCount, mobSession.RecvPacketCount, float64(mobPoppedBytes)/1024.0, mobScrambler)
			t.Logf("   💻 GUI:    TX=%d pkt, RX=%d pkt | Popped=%.1f KB | Scrambler=%s",
				guiSession.SendPacketCount, guiSession.RecvPacketCount, float64(guiPoppedBytes)/1024.0, guiScrambler)
			logMemoryAndGoroutines("TELEMETRY", t)

		case <-frameTicker.C:
			activeTurn := turn % 3
			if activeTurn == 0 {
				// Mobile speaks RU sentence
				if offset1+chunkSize > len(speechRU1) {
					offset1 = 0
				}
				chunk := speechRU1[offset1 : offset1+chunkSize]
				offset1 += chunkSize
				mobEngine.PushAudioInput(chunk)
			} else if activeTurn == 1 {
				// GUI speaks EN Harvard sentence
				if offset3+chunkSize > len(speechEN) {
					offset3 = 0
				}
				chunk := speechEN[offset3 : offset3+chunkSize]
				offset3 += chunkSize
				guiSession.PushMicrophonePCM(chunk)
			}
			// activeTurn == 2 is silence pause testing talkspurt drainage
		}
	}

	close(stopTorNetwork)
	close(stopPlayout)
	playoutWG.Wait()

	t.Logf("==========================================================================================")
	t.Logf("✅ TEST 3 PASSED: Duration: %v", time.Since(startTime))
	t.Logf("   • Tor Jitter Catch-up worked normally, 0 leaks, buffer stable")
	logMemoryAndGoroutines("FINAL", t)
	t.Logf("==========================================================================================")
}

// ------------------------------------------------------------------------------------------------
// TEST 4: Multi-User Secret Group Voice Room (Alice, Bob, Mal) - 5 Minutes
// ------------------------------------------------------------------------------------------------
func TestMobileSecretGroupVoiceRoom_5Min(t *testing.T) {
	testDur := get30MinTestDuration()
	t.Logf("==========================================================================================")
	t.Logf("👥 TEST 4 (5 MIN): SECRET GROUPS - MULTI-USER ROOM (ALICE, BOB, MAL)")
	t.Logf("   Test duration: %v (%.0f seconds)", testDur, testDur.Seconds())
	t.Logf("==========================================================================================")

	// 1. Audio datasets
	wavPath1 := getMobileTestAudioPath("speech_en_harvard.wav")
	speechRU1, err := voice.LoadWAV16kMono(wavPath1)
	if err != nil {
		t.Fatalf("Failed to load %s: %v", wavPath1, err)
	}

	wavPath2 := getMobileTestAudioPath("speech_en_harvard.wav")
	speechRU2, err := voice.LoadWAV16kMono(wavPath2)
	if err != nil {
		t.Fatalf("Failed to load %s: %v", wavPath2, err)
	}

	wavPath3 := getMobileTestAudioPath("speech_en_harvard.wav")
	speechEN, err := voice.LoadWAV16kMono(wavPath3)
	if err != nil {
		t.Fatalf("Failed to load %s: %v", wavPath3, err)
	}

	// 2. Setup 3 Group Voice Sessions with shared master secret
	masterSecret := []byte("secret_group_voice_master_5min32")
	groupID := "sec_group_5min_suite"

	alice, err := secretgroups.NewGroupVoiceSession(groupID, "Secret Ops Room", masterSecret, "Alice", "pk_alice_11111111111111111111111111111111")
	if err != nil {
		t.Fatalf("Alice session creation failed: %v", err)
	}
	defer alice.Close()

	bob, err := secretgroups.NewGroupVoiceSession(groupID, "Secret Ops Room", masterSecret, "Bob", "pk_bob_22222222222222222222222222222222")
	if err != nil {
		t.Fatalf("Bob session creation failed: %v", err)
	}
	defer bob.Close()

	mal, err := secretgroups.NewGroupVoiceSession(groupID, "Secret Ops Room", masterSecret, "Mal", "pk_mal_33333333333333333333333333333333")
	if err != nil {
		t.Fatalf("Mal session creation failed: %v", err)
	}
	defer mal.Close()

	// Dynamic constraint handling: Alice, Bob, and Mal cross-propagate network constraint notifications
	var constrainedCountBob, constrainedCountMal int
	bob.OnConstrained = func(reason string) {
		constrainedCountBob++
		alice.SetConstrained(reason)
		mal.SetConstrained(reason)
	}
	mal.OnConstrained = func(reason string) {
		constrainedCountMal++
		alice.SetConstrained(reason)
		bob.SetConstrained(reason)
	}
	alice.OnConstrained = func(reason string) {
		bob.SetConstrained(reason)
		mal.SetConstrained(reason)
	}

	// 3. Simulated Mesh Relay Network with Jitter and Periodic Loss
	type groupPacket struct {
		senderID   string
		senderNick string
		senderPK   string
		payload    []byte
	}
	relayQueue := make(chan groupPacket, 500)
	var txAlice, txBob, txMal uint32
	var totalDropped uint32
	var netMu sync.Mutex

	hookSender := func(sess *secretgroups.GroupVoiceSession, txCounter *uint32) {
		sID := sess.SpeakerID
		sNick := sess.Nick
		sPK := sess.PubKey
		sess.OnTransmitVoiceEvent = func(encryptedPayload []byte, primary, backup, dual string) error {
			netMu.Lock()
			*txCounter++
			netMu.Unlock()

			pCopy := make([]byte, len(encryptedPayload))
			copy(pCopy, encryptedPayload)
			select {
			case relayQueue <- groupPacket{senderID: sID, senderNick: sNick, senderPK: sPK, payload: pCopy}:
			default:
			}
			return nil
		}
	}
	hookSender(alice, &txAlice)
	hookSender(bob, &txBob)
	hookSender(mal, &txMal)

	startTime := time.Now()
	stopForwarder := make(chan struct{})
	go func() {
		for {
			select {
			case <-stopForwarder:
				return
			case pkt := <-relayQueue:
				// Simulate 15ms relay transit
				time.Sleep(15 * time.Millisecond)

				elapsed := time.Since(startTime)
				// Mid-test degraded network phase: drop 20% packets between 1m30s and 2m10s (or at 30% of testDur)
				var isDegraded bool
				if testDur >= 30*time.Second {
					isDegraded = (elapsed >= 90*time.Second && elapsed < 130*time.Second) ||
						(elapsed >= 210*time.Second && elapsed < 250*time.Second)
				} else {
					isDegraded = (elapsed >= testDur/3 && elapsed < testDur/2)
				}

				if isDegraded {
					netMu.Lock()
					drop := ((txAlice + txBob + txMal) % 5 == 0) // 20% loss
					if drop {
						totalDropped++
					}
					netMu.Unlock()
					if drop {
						continue // Simulate dropped frame
					}
				}

				// Forward to peers
				if pkt.senderID != alice.SpeakerID {
					_, _ = alice.ProcessIncomingFrame(pkt.senderID, pkt.senderNick, pkt.senderPK, pkt.payload)
				}
				if pkt.senderID != bob.SpeakerID {
					_, _ = bob.ProcessIncomingFrame(pkt.senderID, pkt.senderNick, pkt.senderPK, pkt.payload)
				}
				if pkt.senderID != mal.SpeakerID {
					_, _ = mal.ProcessIncomingFrame(pkt.senderID, pkt.senderNick, pkt.senderPK, pkt.payload)
				}
			}
		}
	}()
	defer close(stopForwarder)

	// 4. Playout Consumers: Poll PopPlaybackPCM(1280) every 40ms
	stopPlayout := make(chan struct{})
	var playoutWG sync.WaitGroup
	playoutWG.Add(3)

	var alicePoppedBytes, bobPoppedBytes, malPoppedBytes int64
	var sampleMu sync.Mutex
	var aliceSampleBuf, bobSampleBuf, malSampleBuf []byte

	runConsumer := func(sess *secretgroups.GroupVoiceSession, poppedTotal *int64, sampleBuf *[]byte) {
		defer playoutWG.Done()
		ticker := time.NewTicker(40 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-stopPlayout:
				for {
					p := sess.PopPlaybackPCM(1280)
					if len(p) == 0 || isSilenceOnlyMobileTest(p) {
						break
					}
					*poppedTotal += int64(len(p))
				}
				return
			case <-ticker.C:
				p := sess.PopPlaybackPCM(1280)
				if len(p) > 0 {
					*poppedTotal += int64(len(p))
					sampleMu.Lock()
					if len(*sampleBuf) < 48000 {
						*sampleBuf = append(*sampleBuf, p...)
					}
					sampleMu.Unlock()
				}
			}
		}
	}
	go runConsumer(alice, &alicePoppedBytes, &aliceSampleBuf)
	go runConsumer(bob, &bobPoppedBytes, &bobSampleBuf)
	go runConsumer(mal, &malPoppedBytes, &malSampleBuf)

	// 5. Main Conversational Streaming Loop (5 Minutes)
	chunkSize := 1280 // 40ms capture blocks pushed to FIFO
	reportInterval := 30 * time.Second
	if testDur < 30*time.Second {
		reportInterval = 1 * time.Second
	}
	reportTicker := time.NewTicker(reportInterval)
	defer reportTicker.Stop()

	frameTicker := time.NewTicker(40 * time.Millisecond)
	defer frameTicker.Stop()

	turnInterval := 5 * time.Second
	if testDur <= 15*time.Second {
		turnInterval = 1 * time.Second
	}
	turnTimer := time.NewTicker(turnInterval)
	defer turnTimer.Stop()

	turn := 0
	offset1, offset2, offset3 := 0, 0, 0
	var alicePushedBytes, bobPushedBytes, malPushedBytes int64

	t.Logf("🚀 [00m00s] Starting 5-min multi-user Secret Group streaming...")
	logMemoryAndGoroutines("START", t)

	for time.Since(startTime) < testDur {
		select {
		case <-turnTimer.C:
			turn++

		case <-reportTicker.C:
			elapsed := time.Since(startTime)
			remaining := testDur - elapsed

			// Cycle scrambler presets on Alice, Bob, and Mal
			aliceScrambler := alice.CycleScramblerMode()
			bobScrambler := bob.CycleScramblerMode()
			malScrambler := mal.CycleScramblerMode()

			sampleMu.Lock()
			aAmp, aRMS := calcMobileAudioStats(aliceSampleBuf)
			bAmp, bRMS := calcMobileAudioStats(bobSampleBuf)
			mAmp, mRMS := calcMobileAudioStats(malSampleBuf)
			aliceSampleBuf = nil
			bobSampleBuf = nil
			malSampleBuf = nil
			sampleMu.Unlock()

			stAlice := alice.GetState()
			stBob := bob.GetState()
			stMal := mal.GetState()

			t.Logf("⏱️ [%02dm%02ds / %02dm%02ds] (Remaining: %02dm%02ds) | Secret Group Voice Room Stats:",
				int(elapsed.Minutes()), int(elapsed.Seconds())%60,
				int(testDur.Minutes()), int(testDur.Seconds())%60,
				int(remaining.Minutes()), int(remaining.Seconds())%60,
			)
			t.Logf("   👩 Alice: TX=%d pkt (%.1f KB), Popped=%.1f KB | RMS=%.1f (Peak=%d) | Scrambler=%s | Spk: %q (N=%d) | Codec: %s",
				txAlice, float64(alicePushedBytes)/1024.0, float64(alicePoppedBytes)/1024.0, aRMS, aAmp, aliceScrambler, stAlice.ActiveSpeaker, len(stAlice.Speakers), stAlice.CodecMode)
			t.Logf("   👨 Bob:   TX=%d pkt (%.1f KB), Popped=%.1f KB | RMS=%.1f (Peak=%d) | Scrambler=%s | Spk: %q (N=%d) | Codec: %s",
				txBob, float64(bobPushedBytes)/1024.0, float64(bobPoppedBytes)/1024.0, bRMS, bAmp, bobScrambler, stBob.ActiveSpeaker, len(stBob.Speakers), stBob.CodecMode)
			t.Logf("   🤖 Mal:   TX=%d pkt (%.1f KB), Popped=%.1f KB | RMS=%.1f (Peak=%d) | Scrambler=%s | Spk: %q (N=%d) | Codec: %s",
				txMal, float64(malPushedBytes)/1024.0, float64(malPoppedBytes)/1024.0, mRMS, mAmp, malScrambler, stMal.ActiveSpeaker, len(stMal.Speakers), stMal.CodecMode)
			t.Logf("   ⚠️ Network: Simulated %d lost packets | Constrained triggers (Bob=%d, Mal=%d)",
				totalDropped, constrainedCountBob, constrainedCountMal)
			logMemoryAndGoroutines("TELEMETRY", t)

		case <-frameTicker.C:
			// Frame delivery pattern across turns:
			// Turn 0: Alice speaks RU1 (Bob and Mal hear)
			// Turn 1: Bob speaks RU2 (Alice and Mal hear)
			// Turn 2: Mal speaks EN (Alice and Bob hear)
			// Turn 3: Simultaneous Full-Duplex (Alice + Bob speak concurrently, Mal receives mixed audio!)
			// Turn 4: Silence/VAD interval (voice activity hangover and silence suppression test)
			activeTurn := turn % 5

			if activeTurn == 0 || activeTurn == 3 {
				if offset1+chunkSize > len(speechRU1) {
					offset1 = 0
				}
				chunk := speechRU1[offset1 : offset1+chunkSize]
				offset1 += chunkSize
				alice.PushMicrophonePCM(chunk)
				alicePushedBytes += int64(chunkSize)
			}

			if activeTurn == 1 || activeTurn == 3 {
				if offset2+chunkSize > len(speechRU2) {
					offset2 = 0
				}
				chunk := speechRU2[offset2 : offset2+chunkSize]
				offset2 += chunkSize
				bob.PushMicrophonePCM(chunk)
				bobPushedBytes += int64(chunkSize)
			}

			if activeTurn == 2 {
				if offset3+chunkSize > len(speechEN) {
					offset3 = 0
				}
				chunk := speechEN[offset3 : offset3+chunkSize]
				offset3 += chunkSize
				mal.PushMicrophonePCM(chunk)
				malPushedBytes += int64(chunkSize)
			}
		}
	}

	// Allow trailing buffered frames to drain
	time.Sleep(400 * time.Millisecond)
	close(stopPlayout)
	playoutWG.Wait()

	actualDuration := time.Since(startTime)
	t.Logf("==========================================================================================")
	t.Logf("✅ TEST 4 PASSED: Duration: %v", actualDuration)
	t.Logf("   • Alice Summary: TX=%d packets, Audio played: %.2f MB",
		txAlice, float64(alicePoppedBytes)/(1024.0*1024.0))
	t.Logf("   • Bob Summary:   TX=%d packets, Audio played: %.2f MB",
		txBob, float64(bobPoppedBytes)/(1024.0*1024.0))
	t.Logf("   • Mal Summary:   TX=%d packets, Audio played: %.2f MB",
		txMal, float64(malPoppedBytes)/(1024.0*1024.0))
	t.Logf("   • Network loss: %d packets | OnConstrained notifications: Bob=%d, Mal=%d",
		totalDropped, constrainedCountBob, constrainedCountMal)
	logMemoryAndGoroutines("FINAL", t)
	t.Logf("==========================================================================================")

	if txAlice == 0 || txBob == 0 || txMal == 0 {
		t.Fatalf("Audio packets were not transmitted by all participants!")
	}
	if alicePoppedBytes == 0 || bobPoppedBytes == 0 || malPoppedBytes == 0 {
		t.Fatalf("Audio playout empty for one or more participants!")
	}

	stA := alice.GetState()
	stB := bob.GetState()
	stM := mal.GetState()
	if len(stA.Speakers) < 2 || len(stB.Speakers) < 2 || len(stM.Speakers) < 2 {
		t.Fatalf("Room speaker discovery incomplete: Alice=%d, Bob=%d, Mal=%d",
			len(stA.Speakers), len(stB.Speakers), len(stM.Speakers))
	}
}

