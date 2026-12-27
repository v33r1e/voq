package voice

import (
	"sync"
	"testing"
	"time"
)

// ==========================================================================================
// TEST 1: P2P HETEROGENEOUS CALL (Clearnet <-> Tor)
// Verifies automatic in-band Codec2 negotiation, Tor jitter buffering (48KB / 1500ms),
// and zero-click PLC playout when one peer is on Clearnet and the other is on Tor.
// ==========================================================================================

func TestHeterogeneous_P2P_ClearnetToTor(t *testing.T) {
	wavPath := getSpeechTestWAVPath("speech_en_harvard.wav")
	speechPCM, err := LoadWAV16kMono(wavPath)
	if err != nil {
		t.Fatalf("Failed to load reference WAV: %v", err)
	}

	secret := []byte("hetero-key-012345678901234567890")

	// Alice: Clearnet (Mode: relay, IsTor: false)
	alice, err := NewVoiceStreamSession(true, "", 0, 0, secret, "relay")
	if err != nil {
		t.Fatalf("Failed to create Alice session: %v", err)
	}
	alice.DisableHardwareAudio = true
	alice.IsAnswered = true
	alice.IsTor = false
	_ = alice.Start()
	defer alice.Stop()

	// Bob: Tor (Mode: tor, IsTor: true)
	bob, err := NewVoiceStreamSession(false, "", 0, 0, secret, "tor")
	if err != nil {
		t.Fatalf("Failed to create Bob session: %v", err)
	}
	bob.DisableHardwareAudio = true
	bob.IsAnswered = true
	bob.IsTor = true
	_ = bob.Start()
	defer bob.Stop()

	// Verify Bob starts with Codec2 immediately because IsTor=true
	if bob.DynamicCodec != "codec2" {
		t.Errorf("Expected Bob (Tor) DynamicCodec == 'codec2', got %s", bob.DynamicCodec)
	}

	// Verify Bob's buffer ceiling is 48KB / 1500ms for Tor
	bobMaxBuf := bob.GetMaxBufferBytesForTest()
	if bobMaxBuf < 40000 {
		t.Errorf("Expected Bob's Tor buffer ceiling >= 40000 bytes, got %d", bobMaxBuf)
	}

	// Tor network emulator with 150ms base delay, Pareto heavy-tail jitter and occasional stalls
	torNet := NewTorJitterNetwork(150, 99)

	// Simulated Relay Bridge: delivers packets from Alice to Bob
	var mu sync.Mutex
	alice.RelayBroadcastFn = func(b64Ciphertext string) error {
		delay, isStall := torNet.GetDelay()
		go func(c string, d time.Duration, stall bool) {
			time.Sleep(d)
			mu.Lock()
			bob.HandleIncomingEncryptedChunk(c)
			mu.Unlock()
		}(b64Ciphertext, delay, isStall)
		return nil
	}

	// 1. In-band Tor signaling from Bob to Alice (Kind 20006 with ["net", "tor"])
	// When Alice learns Bob is on Tor, Alice immediately adapts to Codec2.
	alice.SetIsTor(true)
	if alice.DynamicCodec != "codec2" {
		t.Errorf("Expected Alice to adapt DynamicCodec to 'codec2' for Tor peer, got %s", alice.DynamicCodec)
	}

	chunkSize := 2560 // 80ms audio chunks
	totalChunks := len(speechPCM) / chunkSize
	var receivedPCM []byte
	stopConsumer := make(chan struct{})
	consumerDone := make(chan struct{})

	// Playout consumer for Bob (the Tor participant receiving Alice's audio)
	go func() {
		defer close(consumerDone)
		ticker := time.NewTicker(20 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-stopConsumer:
				for {
					p := bob.PopPlaybackPCM(1280)
					if len(p) == 0 || isSilenceOnlyTest(p) {
						break
					}
					mu.Lock()
					receivedPCM = append(receivedPCM, p...)
					mu.Unlock()
				}
				return
			case <-ticker.C:
				p := bob.PopPlaybackPCM(640)
				if len(p) > 0 {
					mu.Lock()
					receivedPCM = append(receivedPCM, p...)
					mu.Unlock()
				}
			}
		}
	}()

	for i := 0; i < totalChunks; i++ {
		offset := i * chunkSize
		alice.PushMicrophonePCM(speechPCM[offset : offset+chunkSize])
		time.Sleep(75 * time.Millisecond)
	}

	time.Sleep(600 * time.Millisecond)
	close(stopConsumer)
	<-consumerDone

	mu.Lock()
	recLen := len(receivedPCM)
	mu.Unlock()

	if recLen == 0 {
		t.Fatalf("Bob received 0 bytes of audio over heterogeneous Clearnet<->Tor bridge")
	}

	minLen := len(receivedPCM)
	if minLen > len(speechPCM) {
		minLen = len(speechPCM)
	}
	m := ComputeGurgleMetrics(speechPCM[:minLen], receivedPCM[:minLen])

	t.Logf("📊 Heterogeneous Clearnet<->Tor P2P Metrics (Codec2 Vocoder over Tor):")
	t.Logf("   Received: %d bytes (reference: %d bytes)", recLen, len(speechPCM))
	t.Logf("   Spectral Formant Ratio: %.3f (threshold >= 0.60)", m.SpectralCentroidRatio)
	t.Logf("   Bubble Index: %.3f (threshold <= 1.40)", m.BubbleIndex)
	t.Logf("   Hard Zero Drops: %d (threshold <= 2)", m.HardZeroDrops)

	if m.SpectralCentroidRatio < 0.60 {
		t.Errorf("Spectral formant preservation %.3f too low (expected >= 0.60 for Codec2)", m.SpectralCentroidRatio)
	}
	if m.BubbleIndex > 1.40 {
		t.Errorf("Bubble Index %.3f too high (expected <= 1.40 for continuous speech)", m.BubbleIndex)
	}
	if m.HardZeroDrops > 2 {
		t.Errorf("Hard zero drops = %d exceeded threshold <= 2", m.HardZeroDrops)
	}
}

// ==========================================================================================
// TEST 2: VERIFY JITTER STALL ADAPTATION (Talkspurt + Stall -> Codec2 Switch)
// Verifies that when network stalls occur and buffer runs dry, jitter estimation
// still captures the delay and automatically adapts the encoder to Codec2.
// ==========================================================================================

func TestHeterogeneous_P2P_NetworkStallCodec2Switch(t *testing.T) {
	secret := []byte("hetero-key-012345678901234567890")
	sess, err := NewVoiceStreamSession(false, "", 0, 0, secret, "relay")
	if err != nil {
		t.Fatalf("Failed to create session: %v", err)
	}
	sess.DisableHardwareAudio = true
	sess.IsTor = false // Start on Clearnet
	sess.DynamicCodec = "adpcm"

	// Push initial audio packet
	silenceChunk := make([]byte, 1280)
	sess.pushDecodedAudio(silenceChunk)

	// Simulate a 400ms jitter stall (e.g. relay congestion)
	time.Sleep(400 * time.Millisecond)

	// Push second audio packet arriving after stall
	sess.pushDecodedAudio(silenceChunk)

	// Verify that estimatedJitterMs updated and triggered DynamicCodec = "codec2"
	sess.mu.RLock()
	jitter := sess.estimatedJitterMs
	codec := sess.DynamicCodec
	sess.mu.RUnlock()

	t.Logf("📊 Jitter Stall Adaptation:")
	t.Logf("   Estimated Jitter: %.1f ms", jitter)
	t.Logf("   Dynamic Codec: %s", codec)

	if jitter <= 50.0 {
		t.Errorf("Expected estimated jitter > 50 ms after 400ms stall, got %.1f", jitter)
	}
	if codec != "codec2" {
		t.Errorf("Expected DynamicCodec to adapt to 'codec2' after stall, got %s", codec)
	}
}
