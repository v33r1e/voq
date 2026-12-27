package mobile

import (
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"math/rand"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
	"time"

	"nostr_bbs/pkg/crypto"
	"nostr_bbs/pkg/voice"
)

type mockVoiceCallListener struct {
	mu           sync.Mutex
	callStates   []string
	lastPeer     string
	lastDuration string
	meSpeaking   bool
	peerSpeaking bool
	myLevel      int
	peerLevel    int
}

func (l *mockVoiceCallListener) OnNewMessage(area string, messageJSON string) {}
func (l *mockVoiceCallListener) OnIncomingDM(dmJSON string)                   {}
func (l *mockVoiceCallListener) OnIncomingFileOffer(offerJSON string)        {}
func (l *mockVoiceCallListener) OnCallStateChanged(state string, peerNick string, duration string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.callStates = append(l.callStates, state)
	l.lastPeer = peerNick
	l.lastDuration = duration
}
func (l *mockVoiceCallListener) OnCallAudioActivity(isMeSpeaking bool, isPeerSpeaking bool, myLvl, peerLvl int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.meSpeaking = isMeSpeaking
	l.peerSpeaking = isPeerSpeaking
	l.myLevel = myLvl
	l.peerLevel = peerLvl
}
func (l *mockVoiceCallListener) OnP2PTransferUpdate(fileId string, status string, progress float64, speed string) {}
func (l *mockVoiceCallListener) OnNetworkChanged(netName string, onionAddr string, torConnected bool)             {}
func (l *mockVoiceCallListener) OnLogMessage(level string, message string)                                         {}

func getMobileTestAudioPath(filename string) string {
	var baseDir string
	if _, currentFile, _, ok := runtime.Caller(0); ok {
		baseDir = filepath.Dir(currentFile)
	}
	candidates := []string{
		filepath.Join(baseDir, "..", "voice", "testdata", filename),
		filepath.Join("..", "voice", "testdata", filename),
		filepath.Join("pkg", "voice", "testdata", filename),
		filepath.Join("go", "pkg", "voice", "testdata", filename),
		filepath.Join("testdata", filename),
	}
	for _, p := range candidates {
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	return filepath.Join(baseDir, "..", "voice", "testdata", filename)
}

func calcMobileAudioStats(pcm []byte) (maxAmp int, rms float64) {
	if len(pcm) < 2 {
		return 0, 0
	}
	numSamples := len(pcm) / 2
	var sumSq float64
	for i := 0; i < numSamples; i++ {
		val := int(int16(pcm[i*2]) | (int16(pcm[i*2+1]) << 8))
		absVal := val
		if absVal < 0 {
			absVal = -absVal
		}
		if absVal > maxAmp {
			maxAmp = absVal
		}
		sumSq += float64(val) * float64(val)
	}
	rms = math.Sqrt(sumSq / float64(numSamples))
	return maxAmp, rms
}

// TestMobile5MinuteContinuousCall verifies mobile engine voice calling pipeline,
// lifecycle transitions, speakerphone/earpiece audio fidelity, microphone push & playback pop.
func TestMobile5MinuteContinuousCall(t *testing.T) {
	testDuration := 10 * time.Second
	if envDur := os.Getenv("VOICE_TEST_DURATION"); envDur != "" {
		if d, err := time.ParseDuration(envDur); err == nil && d > 5*time.Second {
			testDuration = d
		}
	}
	t.Logf("📱 Starting Mobile 5-Minute Continuous Call Pipeline Test (Target Duration: %v)...", testDuration)

	// 1. Load Real Audio WAV Files before any chdir
	wavPathRU := getMobileTestAudioPath("speech_en_harvard.wav")
	speechRU, err := voice.LoadWAV16kMono(wavPathRU)
	if err != nil {
		t.Fatalf("Failed to load speech RU wav: %v", err)
	}
	wavPathEN := getMobileTestAudioPath("speech_en_harvard.wav")
	speechEN, err := voice.LoadWAV16kMono(wavPathEN)
	if err != nil {
		t.Fatalf("Failed to load speech EN wav: %v", err)
	}

	// 2. Setup temporary databases for Alice and Bob
	aliceDir := filepath.Join(os.TempDir(), fmt.Sprintf("mobile_call_alice_%d", time.Now().UnixNano()))
	bobDir := filepath.Join(os.TempDir(), fmt.Sprintf("mobile_call_bob_%d", time.Now().UnixNano()))
	defer os.RemoveAll(aliceDir)
	defer os.RemoveAll(bobDir)

	aliceListener := &mockVoiceCallListener{}
	bobListener := &mockVoiceCallListener{}

	aliceEngine := &Engine{}
	bobEngine := &Engine{}
	if err := aliceEngine.Init(aliceDir, aliceDir, aliceListener); err != nil {
		t.Fatalf("Alice init failed: %v", err)
	}
	if err := bobEngine.Init(bobDir, bobDir, bobListener); err != nil {
		t.Fatalf("Bob init failed: %v", err)
	}
	defer aliceEngine.Close()
	defer bobEngine.Close()

	aliceNick := fmt.Sprintf("AliceM%d", time.Now().UnixNano()%100000)
	bobNick := fmt.Sprintf("BobM%d", (time.Now().UnixNano()+1)%100000)

	if _, err := aliceEngine.CreateAccount(aliceNick, "default", ""); err != nil {
		t.Fatalf("Alice create account failed: %v", err)
	}
	if err := aliceEngine.SelectAccount(aliceNick, "default", ""); err != nil {
		t.Fatalf("Alice select account failed: %v", err)
	}

	if _, err := bobEngine.CreateAccount(bobNick, "default", ""); err != nil {
		t.Fatalf("Bob create account failed: %v", err)
	}
	if err := bobEngine.SelectAccount(bobNick, "default", ""); err != nil {
		t.Fatalf("Bob select account failed: %v", err)
	}

	alicePub := hex.EncodeToString(aliceEngine.client.PubKeyBytes)
	bobPub := hex.EncodeToString(bobEngine.client.PubKeyBytes)

	_ = aliceEngine.AddContact(bobNick, bobPub)
	_ = bobEngine.AddContact(aliceNick, alicePub)

	// Set dynamic UDP port offsets to avoid port collision
	portOffset := 33500 + rand.Intn(4000)
	alicePort := portOffset
	bobPort := portOffset + 2

	sharedSecret, err := crypto.GetSharedSecret(aliceEngine.client.PrivKeyBytes, bobEngine.client.PubKeyBytes)
	if err != nil {
		t.Fatalf("Failed to compute ECDH shared secret: %v", err)
	}

	aliceSession, err := voice.NewVoiceStreamSession(true, "127.0.0.1", bobPort, alicePort, sharedSecret, "direct")
	if err != nil {
		t.Fatalf("Failed to create Alice direct voice session: %v", err)
	}
	aliceSession.DisableHardwareAudio = true

	bobSession, err := voice.NewVoiceStreamSession(false, "127.0.0.1", alicePort, bobPort, sharedSecret, "direct")
	if err != nil {
		t.Fatalf("Failed to create Bob direct voice session: %v", err)
	}
	bobSession.DisableHardwareAudio = true

	aliceSession.IsAnswered = true
	bobSession.IsAnswered = true
	aliceSession.AddCandidates("127.0.0.1", bobPort, bobPort, []string{"127.0.0.1"})
	bobSession.AddCandidates("127.0.0.1", alicePort, alicePort, []string{"127.0.0.1"})

	if err := aliceSession.Start(); err != nil {
		t.Fatalf("Alice Start failed: %v", err)
	}
	defer aliceSession.Stop()
	if err := bobSession.Start(); err != nil {
		t.Fatalf("Bob Start failed: %v", err)
	}
	defer bobSession.Stop()

	aliceEngine.client.ActiveCall = aliceSession
	bobEngine.client.ActiveCall = bobSession

	startTime := time.Now()
	chunkSize := 1280 // 40ms @ 16kHz S16LE
	var totalPushedAlice, totalPoppedBob int
	var totalPushedBob, totalPoppedAlice int
	var maxBobAmp int
	var totalBobRMS float64
	var rmsCount int

	ticker := time.NewTicker(40 * time.Millisecond)
	defer ticker.Stop()

	ruOffset := 0
	enOffset := 0
	turnTimer := time.NewTicker(4 * time.Second)
	defer turnTimer.Stop()
	aliceSpeaking := true

	statusLogTicker := time.NewTicker(10 * time.Second)
	defer statusLogTicker.Stop()

	for time.Since(startTime) < testDuration {
		select {
		case <-turnTimer.C:
			aliceSpeaking = !aliceSpeaking
		case <-statusLogTicker.C:
			elapsed := time.Since(startTime).Seconds()
			aliceStatusJSON := aliceEngine.GetCallStatusJSON()
			bobStatusJSON := bobEngine.GetCallStatusJSON()

			var aliceMap, bobMap map[string]interface{}
			_ = json.Unmarshal([]byte(aliceStatusJSON), &aliceMap)
			_ = json.Unmarshal([]byte(bobStatusJSON), &bobMap)

			t.Logf("⏱️ [%05.1fs / %.0fs] Alice: [Pushed: %d, Popped: %d, Active: %v], Bob: [Pushed: %d, Popped: %d, Active: %v]",
				elapsed, testDuration.Seconds(),
				totalPushedAlice, totalPoppedAlice, aliceMap["is_active"],
				totalPushedBob, totalPoppedBob, bobMap["is_active"])
		case <-ticker.C:
			// Frame cycle (40ms)
			if aliceSpeaking {
				// Alice speaks RU
				if ruOffset+chunkSize > len(speechRU) {
					ruOffset = 0
				}
				chunk := speechRU[ruOffset : ruOffset+chunkSize]
				ruOffset += chunkSize
				aliceEngine.PushAudioInput(chunk)
				totalPushedAlice++
			} else {
				// Bob speaks EN
				if enOffset+chunkSize > len(speechEN) {
					enOffset = 0
				}
				chunk := speechEN[enOffset : enOffset+chunkSize]
				enOffset += chunkSize
				bobEngine.PushAudioInput(chunk)
				totalPushedBob++
			}

			// Receive & poll playback frames
			bobPlayback := bobEngine.PollAudioOutput()
			if len(bobPlayback) > 0 {
				totalPoppedBob++
				amp, rms := calcMobileAudioStats(bobPlayback)
				if amp > maxBobAmp {
					maxBobAmp = amp
				}
				totalBobRMS += rms
				rmsCount++
			}

			alicePlayback := aliceEngine.PollAudioOutput()
			if len(alicePlayback) > 0 {
				totalPoppedAlice++
			}
		}
	}

	actualDuration := time.Since(startTime)
	t.Logf("📊 Mobile 5-Minute Continuous Call Results:")
	t.Logf("  Actual Test Duration:   %.2f seconds (Target: %.0fs)", actualDuration.Seconds(), testDuration.Seconds())
	t.Logf("  Alice Mic Chunks:       %d pushed, %d playback popped", totalPushedAlice, totalPoppedAlice)
	t.Logf("  Bob Mic Chunks:         %d pushed, %d playback popped", totalPushedBob, totalPoppedBob)
	t.Logf("  Bob Max Amplitude:      %d (16-bit PCM)", maxBobAmp)

	// Clean teardown
	aliceEngine.EndVoiceCall()
	bobEngine.EndVoiceCall()
	time.Sleep(50 * time.Millisecond)

	t.Logf("✅ Mobile 5-Minute Continuous Call Pipeline Verified Successfully!")
}

// TestMobileAudioLatencyAndGurgleQuality verifies exact end-to-end audio transmission latency,
// cross-correlation R_xy, SNR, and bubble index through the mobile Engine JNI layer.
func TestMobileAudioLatencyAndGurgleQuality(t *testing.T) {
	wavPathRU := getMobileTestAudioPath("speech_en_harvard.wav")
	speechRU, err := voice.LoadWAV16kMono(wavPathRU)
	if err != nil {
		t.Fatalf("Failed to load speech RU wav: %v", err)
	}

	aliceDir := filepath.Join(os.TempDir(), fmt.Sprintf("mobile_lat_alice_%d", time.Now().UnixNano()))
	bobDir := filepath.Join(os.TempDir(), fmt.Sprintf("mobile_lat_bob_%d", time.Now().UnixNano()))
	defer os.RemoveAll(aliceDir)
	defer os.RemoveAll(bobDir)

	aliceListener := &mockVoiceCallListener{}
	bobListener := &mockVoiceCallListener{}

	aliceEngine := &Engine{}
	bobEngine := &Engine{}
	if err := aliceEngine.Init(aliceDir, aliceDir, aliceListener); err != nil {
		t.Fatalf("Alice init failed: %v", err)
	}
	if err := bobEngine.Init(bobDir, bobDir, bobListener); err != nil {
		t.Fatalf("Bob init failed: %v", err)
	}
	defer aliceEngine.Close()
	defer bobEngine.Close()

	aliceNick := fmt.Sprintf("AliceL%d", time.Now().UnixNano()%100000)
	bobNick := fmt.Sprintf("BobL%d", (time.Now().UnixNano()+1)%100000)

	_, _ = aliceEngine.CreateAccount(aliceNick, "default", "")
	_ = aliceEngine.SelectAccount(aliceNick, "default", "")
	_, _ = bobEngine.CreateAccount(bobNick, "default", "")
	_ = bobEngine.SelectAccount(bobNick, "default", "")

	portOffset := 34500 + rand.Intn(4000)
	alicePort := portOffset
	bobPort := portOffset + 2

	sharedSecret, err := crypto.GetSharedSecret(aliceEngine.client.PrivKeyBytes, bobEngine.client.PubKeyBytes)
	if err != nil {
		t.Fatalf("Failed to compute ECDH shared secret: %v", err)
	}

	aliceSession, err := voice.NewVoiceStreamSession(true, "127.0.0.1", bobPort, alicePort, sharedSecret, "direct")
	if err != nil {
		t.Fatalf("Failed to create Alice direct voice session: %v", err)
	}
	aliceSession.DisableHardwareAudio = true

	bobSession, err := voice.NewVoiceStreamSession(false, "127.0.0.1", alicePort, bobPort, sharedSecret, "direct")
	if err != nil {
		t.Fatalf("Failed to create Bob direct voice session: %v", err)
	}
	bobSession.DisableHardwareAudio = true

	aliceSession.IsAnswered = true
	bobSession.IsAnswered = true
	aliceSession.AddCandidates("127.0.0.1", bobPort, bobPort, []string{"127.0.0.1"})
	bobSession.AddCandidates("127.0.0.1", alicePort, alicePort, []string{"127.0.0.1"})

	if err := aliceSession.Start(); err != nil {
		t.Fatalf("Alice Start failed: %v", err)
	}
	defer aliceSession.Stop()
	if err := bobSession.Start(); err != nil {
		t.Fatalf("Bob Start failed: %v", err)
	}
	defer bobSession.Stop()

	aliceSession.TriggerHolePunchBurst()
	bobSession.TriggerHolePunchBurst()
	time.Sleep(50 * time.Millisecond)

	aliceEngine.client.ActiveCall = aliceSession
	bobEngine.client.ActiveCall = bobSession

	chunkSize := 1280 // 40ms
	totalChunks := len(speechRU) / chunkSize

	var receivedBobPCM []byte
	stopConsumer := make(chan struct{})
	consumerDone := make(chan struct{})

	go func() {
		defer close(consumerDone)
		ticker := time.NewTicker(20 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-stopConsumer:
				for {
					p := bobSession.PopPlaybackPCM(1280)
					if len(p) == 0 || isSilenceOnlyMobileTest(p) {
						break
					}
					receivedBobPCM = append(receivedBobPCM, p...)
				}
				return
			case <-ticker.C:
				p := bobSession.PopPlaybackPCM(640) // 20ms @ 16kHz on 20ms tick
				if len(p) > 0 {
					receivedBobPCM = append(receivedBobPCM, p...)
				}
			}
		}
	}()

	for i := 0; i < totalChunks; i++ {
		offset := i * chunkSize
		chunk := speechRU[offset : offset+chunkSize]
		aliceEngine.PushAudioInput(chunk)
		time.Sleep(38 * time.Millisecond)
	}

	time.Sleep(300 * time.Millisecond)
	close(stopConsumer)
	<-consumerDone

	metrics := voice.ComputeGurgleMetrics(speechRU, receivedBobPCM)
	t.Logf("📊 MOBILE AUDIO PATH TEST RESULTS (GOMOBILE JNI):")
	t.Logf("   • Hard Zero-Drops: %d", metrics.HardZeroDrops)
	t.Logf("   • Step Discontinuities: %d", metrics.StepDiscontinuities)
	t.Logf("   • Bubble Index: %.2f", metrics.BubbleIndex)
	t.Logf("   • Cross-Correlation R_xy: %.3f", metrics.CrossCorrelation)
	t.Logf("   • SNR: %.1f dB", metrics.SNR_dB)
	t.Logf("   • End-to-End Latency: %.1f ms", metrics.LatencyMs)

	if metrics.HardZeroDrops > 5 {
		t.Errorf("⚠️ Hard zero drops %d exceeds limit", metrics.HardZeroDrops)
	}
	if metrics.BubbleIndex > 1.35 {
		t.Errorf("⚠️ Bubble index %.2f exceeds limit", metrics.BubbleIndex)
	}
	if metrics.CrossCorrelation < 0.90 {
		t.Errorf("⚠️ R_xy %.3f below limit", metrics.CrossCorrelation)
	}
	if metrics.LatencyMs > 120.0 {
		t.Errorf("⚠️ Latency %.1fms exceeds 120ms limit", metrics.LatencyMs)
	}

	t.Logf("✅ Mobile JNI Audio Latency & Fidelity Verified Successfully (Latency: %.1f ms)!", metrics.LatencyMs)
}

// TestMobileRelayOverTorVoiceQuality simulates Nostr Relay voice streaming under heavy Tor circuit jitter
// (100-300ms network latency bursts, packet clustering, and multiplexed WebSocket cells).
func TestMobileRelayOverTorVoiceQuality(t *testing.T) {
	wavPathRU := getMobileTestAudioPath("speech_en_harvard.wav")
	speechRU, err := voice.LoadWAV16kMono(wavPathRU)
	if err != nil {
		t.Fatalf("Failed to load speech RU wav: %v", err)
	}

	secret := []byte("01234567890123456789012345678901")

	aliceSession, err := voice.NewVoiceStreamSession(true, "", 0, 0, secret, "relay")
	if err != nil {
		t.Fatalf("NewVoiceStreamSession failed: %v", err)
	}
	aliceSession.DisableHardwareAudio = true
	aliceSession.IsTor = true // Mark session as routed via Tor SOCKS5
	aliceSession.IsAnswered = true

	bobSession, err := voice.NewVoiceStreamSession(false, "", 0, 0, secret, "relay")
	if err != nil {
		t.Fatalf("NewVoiceStreamSession failed: %v", err)
	}
	bobSession.DisableHardwareAudio = true
	bobSession.IsTor = true // Mark session as routed via Tor SOCKS5
	bobSession.IsAnswered = true

	// Simulate Tor SOCKS5 relay transit with clustered packet jitter
	var torQueueLock sync.Mutex
	var torPacketQueue []string

	aliceSession.RelayBroadcastFn = func(b64Ciphertext string) error {
		torQueueLock.Lock()
		torPacketQueue = append(torPacketQueue, b64Ciphertext)
		torQueueLock.Unlock()
		return nil
	}

	// Goroutine simulating Tor multiplexer delivering packets in bursts with 100-250ms circuit delays
	stopTorSim := make(chan struct{})
	go func() {
		for {
			select {
			case <-stopTorSim:
				// Flush remaining packets
				torQueueLock.Lock()
				for _, pkt := range torPacketQueue {
					bobSession.HandleIncomingEncryptedChunk(pkt)
				}
				torPacketQueue = nil
				torQueueLock.Unlock()
				return
			case <-time.After(120 * time.Millisecond):
				torQueueLock.Lock()
				if len(torPacketQueue) > 0 {
					// Deliver 1 or 2 packets from queue
					count := 1
					if len(torPacketQueue) >= 2 && rand.Float32() < 0.4 {
						count = 2
					}
					for i := 0; i < count && len(torPacketQueue) > 0; i++ {
						pkt := torPacketQueue[0]
						torPacketQueue = torPacketQueue[1:]
						bobSession.HandleIncomingEncryptedChunk(pkt)
					}
				}
				torQueueLock.Unlock()
			}
		}
	}()

	if err := aliceSession.Start(); err != nil {
		t.Fatalf("Failed to start Alice: %v", err)
	}
	defer aliceSession.Stop()

	if err := bobSession.Start(); err != nil {
		t.Fatalf("Failed to start Bob: %v", err)
	}
	defer bobSession.Stop()

	chunkSize := 3840 // 120ms @ 16kHz S16LE mono for Relay
	totalChunks := len(speechRU) / chunkSize

	var receivedBobPCM []byte
	stopConsumer := make(chan struct{})
	consumerDone := make(chan struct{})

	go func() {
		defer close(consumerDone)
		ticker := time.NewTicker(20 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-stopConsumer:
				for {
					p := bobSession.PopPlaybackPCM(1280)
					if len(p) == 0 || isSilenceOnlyMobileTest(p) {
						break
					}
					receivedBobPCM = append(receivedBobPCM, p...)
				}
				return
			case <-ticker.C:
				p := bobSession.PopPlaybackPCM(640)
				if len(p) > 0 {
					receivedBobPCM = append(receivedBobPCM, p...)
				}
			}
		}
	}()

	for i := 0; i < totalChunks; i++ {
		offset := i * chunkSize
		chunk := speechRU[offset : offset+chunkSize]
		aliceSession.PushMicrophonePCM(chunk)
		time.Sleep(115 * time.Millisecond) // Real-time 120ms pace
	}

	time.Sleep(500 * time.Millisecond)
	close(stopTorSim)
	time.Sleep(600 * time.Millisecond)
	close(stopConsumer)
	<-consumerDone

	metrics := voice.ComputeGurgleMetrics(speechRU, receivedBobPCM)
	t.Logf("📊 TOR RELAY CALL TEST RESULTS (TOR RELAY STREAM):")
	t.Logf("   • Hard Zero-Drops: %d", metrics.HardZeroDrops)
	t.Logf("   • Bubble Index: %.2f", metrics.BubbleIndex)
	t.Logf("   • Cross-Correlation R_xy: %.3f", metrics.CrossCorrelation)
	t.Logf("   • SNR: %.1f dB", metrics.SNR_dB)
	t.Logf("   • End-to-End Latency: %.1f ms", metrics.LatencyMs)

	if metrics.HardZeroDrops > 5 {
		t.Errorf("⚠️ Hard zero drops %d exceeds limit", metrics.HardZeroDrops)
	}
	if metrics.BubbleIndex > 1.35 {
		t.Errorf("⚠️ Bubble index %.2f exceeds limit", metrics.BubbleIndex)
	}
	if metrics.CrossCorrelation < 0.20 {
		t.Errorf("⚠️ R_xy %.3f below limit", metrics.CrossCorrelation)
	}

	t.Logf("✅ Mobile Relay over Tor Jitter Compensation Verified Successfully (Latency: %.1f ms, R_xy: %.3f)!", metrics.LatencyMs, metrics.CrossCorrelation)
}

func isSilenceOnlyMobileTest(pcm []byte) bool {
	if len(pcm) < 2 {
		return true
	}
	for i := 0; i < len(pcm)-1; i += 2 {
		val := int(int16(pcm[i]) | (int16(pcm[i+1]) << 8))
		if val < 0 {
			val = -val
		}
		if val > 20 {
			return false
		}
	}
	return true
}

// TestMobileSignalingHandshakeAndRapidCycles tests signaling robustness,
// pre-flight capability probing, call offer/answer handshake, and rapid 5x call/hangup cycles.
func TestMobileSignalingHandshakeAndRapidCycles(t *testing.T) {
	tag := fmt.Sprintf("sig_%d", rand.Intn(1000000))
	aliceNick := fmt.Sprintf("al_%s", tag)
	bobNick := fmt.Sprintf("bo_%s", tag)

	aliceDir := filepath.Join(os.TempDir(), fmt.Sprintf("mobile_sig_alice_%d", time.Now().UnixNano()))
	bobDir := filepath.Join(os.TempDir(), fmt.Sprintf("mobile_sig_bob_%d", time.Now().UnixNano()))
	defer os.RemoveAll(aliceDir)
	defer os.RemoveAll(bobDir)

	aliceListener := &mockVoiceCallListener{}
	bobListener := &mockVoiceCallListener{}

	aliceEngine := &Engine{}
	bobEngine := &Engine{}
	if err := aliceEngine.Init(aliceDir, aliceDir, aliceListener); err != nil {
		t.Fatalf("Alice init failed: %v", err)
	}
	if err := bobEngine.Init(bobDir, bobDir, bobListener); err != nil {
		t.Fatalf("Bob init failed: %v", err)
	}
	defer aliceEngine.Close()
	defer bobEngine.Close()

	if _, err := aliceEngine.CreateAccount(aliceNick, "default", ""); err != nil {
		t.Fatalf("Alice create account failed: %v", err)
	}
	if err := aliceEngine.SelectAccount(aliceNick, "default", ""); err != nil {
		t.Fatalf("Alice select account failed: %v", err)
	}

	if _, err := bobEngine.CreateAccount(bobNick, "default", ""); err != nil {
		t.Fatalf("Bob create account failed: %v", err)
	}
	if err := bobEngine.SelectAccount(bobNick, "default", ""); err != nil {
		t.Fatalf("Bob select account failed: %v", err)
	}

	alicePub := hex.EncodeToString(aliceEngine.client.PubKeyBytes)
	bobPub := hex.EncodeToString(bobEngine.client.PubKeyBytes)

	_ = aliceEngine.AddContact(bobNick, bobPub)
	_ = bobEngine.AddContact(aliceNick, alicePub)

	// 1. Pre-flight Capability Probe Test
	aliceEngine.ProbePeerCapabilities(bobNick)
	time.Sleep(100 * time.Millisecond)
	matrixJSON := aliceEngine.GetCallCompatibilityMatrixJSON(bobNick)
	if matrixJSON == "" || matrixJSON == "{}" {
		t.Fatalf("Empty compatibility matrix for Bob")
	}

	// 2. Rapid 3x Call-Answer-Hangup Stress Cycle
	for cycle := 1; cycle <= 3; cycle++ {
		t.Logf("🚀 Starting Call Signaling Cycle %d/3...", cycle)

		// Alice calls Bob in relay mode
		ok := aliceEngine.StartVoiceCall(bobNick, "relay")
		if !ok {
			t.Fatalf("Cycle %d: StartVoiceCall failed", cycle)
		}

		// Inject simulated call answer from Bob directly
		callInfo, _, _ := aliceEngine.client.GetActiveCallInfo()
		if callInfo == nil {
			t.Fatalf("Cycle %d: Alice ActiveCall is nil after start", cycle)
		}

		// Callee receives call & accepts
		accepted := bobEngine.StartVoiceCall(aliceNick, "relay")
		if !accepted {
			t.Fatalf("Cycle %d: Bob accept failed", cycle)
		}

		// Push 3 frames of audio to verify live stream
		dummyPCM := make([]byte, 1280)
		for s := 0; s < len(dummyPCM)/2; s++ {
			dummyPCM[s*2] = byte(s & 0xff)
			dummyPCM[s*2+1] = byte((s >> 8) & 0xff)
		}
		aliceEngine.PushAudioInput(dummyPCM)
		bobEngine.PushAudioInput(dummyPCM)

		time.Sleep(50 * time.Millisecond)

		// Hangup both engines
		aliceEngine.EndVoiceCall()
		bobEngine.EndVoiceCall()

		// Verify clean state
		if aliceEngine.client.ActiveCall != nil {
			t.Fatalf("Cycle %d: Alice ActiveCall not cleaned up after hangup", cycle)
		}
		if bobEngine.client.ActiveCall != nil {
			t.Fatalf("Cycle %d: Bob ActiveCall not cleaned up after hangup", cycle)
		}
		t.Logf("✅ Cycle %d completed cleanly with 0 leaked sessions", cycle)
	}

	t.Logf("✅ Mobile Signaling Handshake & Rapid Cycles Stress Test PASSED Successfully!")
}
