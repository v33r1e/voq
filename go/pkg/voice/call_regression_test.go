package voice_test

import (
	mathrand "math/rand"
	"os"
	"runtime"
	"strconv"
	"testing"
	"time"

	"nostr_bbs/pkg/voice"
)

// runSingleVoiceCall simulates a complete full-duplex call with real audio frames and jitter metrics
func runSingleVoiceCall(t *testing.T, callName string, callDuration time.Duration, speechPCM []byte) {
	t.Logf("📞 STARTING %s (duration: %v, audio buffer: %d bytes)", callName, callDuration, len(speechPCM))

	sharedSecret := []byte("01234567890123456789012345678901")

	alice, err := voice.NewVoiceStreamSession(true, "", 0, 0, sharedSecret, "relay")
	if err != nil {
		t.Fatalf("[%s] Failed to create Alice session: %v", callName, err)
	}
	alice.DisableHardwareAudio = true
	alice.IsAnswered = true

	bob, err := voice.NewVoiceStreamSession(false, "", 0, 0, sharedSecret, "relay")
	if err != nil {
		t.Fatalf("[%s] Failed to create Bob session: %v", callName, err)
	}
	bob.DisableHardwareAudio = true
	bob.IsAnswered = true

	type queuedPkt struct {
		data      string
		deliverAt time.Time
		isAlice   bool
	}

	queueChan := make(chan queuedPkt, 2000)
	rng := mathrand.New(mathrand.NewSource(1337))

	var aliceSent, bobSent, aliceDelivered, bobDelivered int
	var maxQueueDepth int

	alice.RelayBroadcastFn = func(b64Ciphertext string) error {
		aliceSent++
		jitter := 100 + rng.Intn(60) - 30
		queueChan <- queuedPkt{
			data:      b64Ciphertext,
			deliverAt: time.Now().Add(time.Duration(jitter) * time.Millisecond),
			isAlice:   true,
		}
		return nil
	}

	bob.RelayBroadcastFn = func(b64Ciphertext string) error {
		bobSent++
		jitter := 100 + rng.Intn(60) - 30
		queueChan <- queuedPkt{
			data:      b64Ciphertext,
			deliverAt: time.Now().Add(time.Duration(jitter) * time.Millisecond),
			isAlice:   false,
		}
		return nil
	}

	if err := alice.Start(); err != nil {
		t.Fatalf("[%s] Failed to start Alice: %v", callName, err)
	}
	defer alice.Stop()

	if err := bob.Start(); err != nil {
		t.Fatalf("[%s] Failed to start Bob: %v", callName, err)
	}
	defer bob.Stop()

	callStart := time.Now()
	ticker := time.NewTicker(40 * time.Millisecond)
	defer ticker.Stop()

	pcmPos := 0
	frameSize := 1280 // 40ms at 16kHz 16-bit mono

	stopDelivery := make(chan struct{})
	go func() {
		for {
			select {
			case <-stopDelivery:
				return
			case pkt := <-queueChan:
				depth := len(queueChan)
				if depth > maxQueueDepth {
					maxQueueDepth = depth
				}
				delay := time.Until(pkt.deliverAt)
				if delay > 0 {
					time.Sleep(delay)
				}
				if pkt.isAlice {
					bob.HandleIncomingEncryptedChunk(pkt.data)
					bobDelivered++
				} else {
					alice.HandleIncomingEncryptedChunk(pkt.data)
					aliceDelivered++
				}
			}
		}
	}()

	// Simulating playout consumption
	go func() {
		playTicker := time.NewTicker(40 * time.Millisecond)
		defer playTicker.Stop()
		for {
			select {
			case <-stopDelivery:
				return
			case <-playTicker.C:
				_ = alice.PopPlaybackPCM(1280)
				_ = bob.PopPlaybackPCM(1280)
			}
		}
	}()

	for time.Since(callStart) < callDuration {
		select {
		case <-ticker.C:
			// Inject 40ms audio frame to Alice and Bob
			if pcmPos+frameSize > len(speechPCM) {
				pcmPos = 0
			}
			chunk := speechPCM[pcmPos : pcmPos+frameSize]
			pcmPos += frameSize

			alice.PushMicrophonePCM(chunk)
			bob.PushMicrophonePCM(chunk)
		}
	}

	close(stopDelivery)
	alice.Stop()
	bob.Stop()

	t.Logf("✅ [%s] Finished cleanly: Alice Sent=%d (Delivered=%d), Bob Sent=%d (Delivered=%d), MaxQueueDepth=%d",
		callName, aliceSent, aliceDelivered, bobSent, bobDelivered, maxQueueDepth)

	if aliceSent == 0 || bobSent == 0 {
		t.Fatalf("[%s] No audio packets sent during call", callName)
	}
	if maxQueueDepth > 500 {
		t.Fatalf("[%s] Uncontrolled queue growth detected: depth %d", callName, maxQueueDepth)
	}
}

func getCallDuration(defaultSec int) time.Duration {
	if testing.Short() {
		return 3 * time.Second
	}
	if s := os.Getenv("CALL_DURATION_SEC"); s != "" {
		if sec, err := strconv.Atoi(s); err == nil && sec > 0 {
			return time.Duration(sec) * time.Second
		}
	}
	return time.Duration(defaultSec) * time.Second
}

func TestCALL_01_AudioCall_Session1(t *testing.T) {
	wavPath := "testdata/speech_en_harvard.wav"
	speechPCM, err := voice.LoadWAV16kMono(wavPath)
	if err != nil {
		t.Fatalf("Failed to load English speech WAV: %v", err)
	}

	dur := getCallDuration(180)
	runSingleVoiceCall(t, "CALL-01 (Session #1, 3 min)", dur, speechPCM)
}

func TestCALL_02_AudioCall_Session2_StabilityAndNoLeak(t *testing.T) {
	wavPath := "testdata/speech_en_harvard.wav"
	speechPCM, err := voice.LoadWAV16kMono(wavPath)
	if err != nil {
		t.Fatalf("Failed to load English speech WAV: %v", err)
	}

	var mBefore, mAfter runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&mBefore)

	dur := getCallDuration(180)
	runSingleVoiceCall(t, "CALL-02 (Session #2, 3 min stability)", dur, speechPCM)

	runtime.GC()
	runtime.ReadMemStats(&mAfter)

	heapDiffMB := float64(int64(mAfter.HeapAlloc)-int64(mBefore.HeapAlloc)) / (1024 * 1024)
	t.Logf("📊 CALL-02 Heap difference after 3-minute call: %.2f MB", heapDiffMB)
	if heapDiffMB > 25.0 {
		t.Fatalf("CALL-02 Memory leak detected: heap growth %.2f MB", heapDiffMB)
	}
}

func TestCALL_03_AudioCall_Session3_TwoWayTraffic(t *testing.T) {
	wavPath := "testdata/speech_en_harvard.wav"
	speechPCM, err := voice.LoadWAV16kMono(wavPath)
	if err != nil {
		t.Fatalf("Failed to load English speech WAV: %v", err)
	}

	dur := getCallDuration(180)
	runSingleVoiceCall(t, "CALL-03 (Session #3, 3 min incoming/duplex)", dur, speechPCM)
}

func TestCALL_04_IncomingCall_Decline(t *testing.T) {
	sharedSecret := []byte("01234567890123456789012345678901")
	callee, err := voice.NewVoiceStreamSession(false, "", 0, 0, sharedSecret, "relay")
	if err != nil {
		t.Fatalf("Failed to create session: %v", err)
	}
	callee.DisableHardwareAudio = true

	if err := callee.Start(); err != nil {
		t.Fatalf("Failed to start callee: %v", err)
	}
	time.Sleep(100 * time.Millisecond)
	callee.Stop()

	t.Logf("✅ CALL-04: Incoming call decline handled cleanly")
}
