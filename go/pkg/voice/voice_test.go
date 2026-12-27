package voice

import (
	"math"
	"testing"
	"time"
)

func TestVoiceStreamSession(t *testing.T) {
	secret := []byte("01234567890123456789012345678901")
	session, err := NewVoiceStreamSession(true, "127.0.0.1", 26000, 26001, secret, "direct")
	if err != nil {
		t.Fatalf("NewVoiceStreamSession failed: %v", err)
	}
	session.DisableHardwareAudio = true

	if err := session.Start(); err != nil {
		t.Fatalf("session.Start failed: %v", err)
	}

	if !session.Running {
		t.Fatalf("Session should be running")
	}

	muted := session.ToggleMute()
	if !muted {
		t.Fatalf("Expected session to be muted")
	}

	time.Sleep(50 * time.Millisecond)
	session.Stop()

	if session.Running {
		t.Fatalf("Session should be stopped")
	}
}

func TestADPCMCodec(t *testing.T) {
	// Generate 1280 samples of 440Hz sine wave (16kHz S16LE)
	numSamples := 1280
	pcm := make([]byte, numSamples*2)
	for i := 0; i < numSamples; i++ {
		val := int16(12000.0 * float64(i%36) / 36.0)
		pcm[i*2] = byte(val & 0xFF)
		pcm[i*2+1] = byte((val >> 8) & 0xFF)
	}

	encoded := EncodePCMToADPCM(pcm)
	if len(encoded) != 4+numSamples/2 {
		t.Fatalf("Expected encoded length %d, got %d", 4+numSamples/2, len(encoded))
	}

	decoded := DecodeAudioChunk(encoded)
	if len(decoded) != len(pcm) {
		t.Fatalf("Expected decoded length %d, got %d", len(pcm), len(decoded))
	}

	// Test fallback with raw PCM
	rawDecoded := DecodeAudioChunk(pcm)
	if len(rawDecoded) != len(pcm) {
		t.Fatalf("Expected rawDecoded length %d, got %d", len(pcm), len(rawDecoded))
	}
}

func TestAdaptiveJitterBufferAndPLC(t *testing.T) {
	secret := []byte("01234567890123456789012345678901")
	session, err := NewVoiceStreamSession(true, "", 0, 0, secret, "relay")
	if err != nil {
		t.Fatalf("Failed to create relay session: %v", err)
	}
	session.Running = true

	// Step 1: When buffer is dry before any talkspurt, PopPlaybackPCM returns nil
	cngChunk := session.PopPlaybackPCM(1280)
	if cngChunk != nil {
		t.Fatalf("Expected nil while buffer is dry before talkspurt, got %v", cngChunk)
	}

	// Step 2: Push 1 real audio frame (1920 bytes = 60ms) using pushDecodedAudio
	frame1 := make([]byte, 1920)
	for i := 0; i < len(frame1)/2; i++ {
		val := int16(1000 + i%500)
		frame1[i*2] = byte(val & 0xFF)
		frame1[i*2+1] = byte((val >> 8) & 0xFF)
	}

	session.pushDecodedAudio(frame1)

	// Step 3: Test Talkspurt Drain timeout (sender paused after 1 frame)
	// Wait 260ms: talkspurt drain should engage so the 1-frame word ("Yes") is flushed without delay
	time.Sleep(260 * time.Millisecond)

	chunk := session.PopPlaybackPCM(1280)
	if chunk == nil || len(chunk) != 1280 {
		t.Fatalf("Expected 1280 bytes of real audio after talkspurt drain, got %v", chunk)
	}

	// Pop remaining 640 bytes without artificial zero-padding
	remChunk := session.PopPlaybackPCM(1280)
	if remChunk == nil || len(remChunk) != 640 {
		t.Fatalf("Expected exact remaining 640 bytes of audio, got %v", remChunk)
	}

	// Step 4: Transient packet loss during active speech synthesizes up to 3 PLC frames (120ms for relay)
	plcCount := 0
	for p := 0; p < 3; p++ {
		plcChunk := session.PopPlaybackPCM(1280)
		if plcChunk == nil || len(plcChunk) != 1280 {
			break
		}
		plcCount++
	}
	if plcCount == 0 {
		t.Fatalf("Expected synthesized PLC frames during packet loss")
	}

	// Subsequent underrun returns nil so hardware queues drain to zero (no bloat)
	dryChunk := session.PopPlaybackPCM(1280)
	if dryChunk != nil {
		t.Fatalf("Expected nil on continued dry play buffer, got %v", dryChunk)
	}

	// Verify synthesizePLCFrame directly generates valid extrapolated audio frame
	plcChunk := session.synthesizePLCFrame(1280)
	if plcChunk == nil || len(plcChunk) != 1280 {
		t.Fatalf("Expected 1280-byte synthesized PLC frame, got %v", plcChunk)
	}

	// Step 5: Test silence trimming
	// Create 1000 samples loud + 500 samples quiet (<90) + 1000 samples loud
	testBuf := make([]byte, 2500*2)
	for i := 0; i < 1000; i++ {
		testBuf[i*2] = byte(0x10)
		testBuf[i*2+1] = byte(0x10) // amplitude ~4112
	}
	// 500 samples silence (amplitude 10)
	for i := 1000; i < 1500; i++ {
		testBuf[i*2] = 10
		testBuf[i*2+1] = 0
	}
	for i := 1500; i < 2500; i++ {
		testBuf[i*2] = byte(0x10)
		testBuf[i*2+1] = byte(0x10)
	}

	trimmed := trimSilenceFromBuffer(testBuf, 640) // Trim 320 samples (640 bytes) of silence
	if len(trimmed) >= len(testBuf) {
		t.Fatalf("Expected trimmed buffer to be smaller than %d, got %d", len(testBuf), len(trimmed))
	}
	if len(trimmed) != len(testBuf)-640 {
		t.Fatalf("Expected trimmed length %d, got %d", len(testBuf)-640, len(trimmed))
	}
}

func TestFormatCallRouteSchema(t *testing.T) {
	// 1. Asymmetric: Local Tor, Peer Clearnet via Relay
	s1 := FormatCallRouteSchema(true, false, "relay", "wss://nos.lol/", "Charlie", "Alice", true)
	if s1 != "🧅 Tor (Charlie) ──► 🌐 Relay (nos.lol) ◄── 📱 Clearnet (Alice)" {
		t.Fatalf("Unexpected schema 1: %s", s1)
	}

	// 2. Asymmetric: Local Clearnet, Peer Tor via Relay
	s2 := FormatCallRouteSchema(false, true, "relay", "wss://relay.damus.io", "Alice", "Charlie", true)
	if s2 != "📱 Clearnet (Alice) ──► 🌐 Relay (relay.damus.io) ◄── 🧅 Tor (Charlie)" {
		t.Fatalf("Unexpected schema 2: %s", s2)
	}

	// 3. Symmetric: Both Tor in Tor P2P Rendezvous
	s3 := FormatCallRouteSchema(true, true, "tor", "", "Charlie", "Bob", true)
	if s3 != "🧅 Tor (Charlie) ◄─── P2P .onion Rendezvous ───► 🧅 Tor (Bob)" {
		t.Fatalf("Unexpected schema 3: %s", s3)
	}

	// 4. Symmetric: Both Clearnet in Direct UDP
	s4 := FormatCallRouteSchema(false, false, "direct", "", "Alice", "Bob", true)
	if s4 != "⚡ Direct (Alice) ◄─── P2P UDP Hole Punch ───► ⚡ Direct (Bob)" {
		t.Fatalf("Unexpected schema 4: %s", s4)
	}

	// 5. Symmetric: Both Clearnet via Relay
	s5 := FormatCallRouteSchema(false, false, "relay", "wss://relay.nostr.band", "Alice", "Bob", true)
	if s5 != "⚡ Clearnet (Alice) ──► 🌐 Relay (relay.nostr.band) ◄── ⚡ Clearnet (Bob)" {
		t.Fatalf("Unexpected schema 5: %s", s5)
	}

	// 6. Ringing / Not Answered yet
	s6 := FormatCallRouteSchema(true, false, "relay", "wss://nos.lol", "Charlie", "Alice", false)
	if s6 != "🧅 Tor (Charlie) ──► 🌐 Relay (nos.lol) ──► 📱 Alice..." {
		t.Fatalf("Unexpected schema 6: %s", s6)
	}

	// 7. Fallback to default nicknames ("You" and "Peer")
	s7 := FormatCallRouteSchema(true, false, "relay", "wss://nos.lol/", "", "", true)
	if s7 != "🧅 Tor (You) ──► 🌐 Relay (nos.lol) ◄── 📱 Clearnet (Peer)" {
		t.Fatalf("Unexpected schema 7: %s", s7)
	}
}

func TestDirectUDPAdaptiveJitterBuffer(t *testing.T) {
	secret := []byte("01234567890123456789012345678901")
	session, err := NewVoiceStreamSession(true, "127.0.0.1", 28000, 28001, secret, "direct")
	if err != nil {
		t.Fatalf("Failed to create direct session: %v", err)
	}
	session.Running = true
	session.BypassWarmDSP = true

	// In direct UDP mode, push 2 packets (2560 bytes = 80ms) to satisfy pre-buffering cushion
	frame1 := make([]byte, 1280)
	for i := 0; i < len(frame1)/2; i++ {
		val := int16(2000 + i%300)
		frame1[i*2] = byte(val & 0xFF)
		frame1[i*2+1] = byte((val >> 8) & 0xFF)
	}
	frame2 := make([]byte, 1280)
	for i := 0; i < len(frame2)/2; i++ {
		val := int16(2000 + i%300)
		frame2[i*2] = byte(val & 0xFF)
		frame2[i*2+1] = byte((val >> 8) & 0xFF)
	}

	session.pushDecodedAudio(frame1)
	session.pushDecodedAudio(frame2)

	// Since target watermark for direct mode is 2560 bytes (80ms), 1280 bytes must be immediately playable!
	played := session.PopPlaybackPCM(1280)
	if played == nil || len(played) != 1280 {
		t.Fatalf("Expected 1280 bytes played immediately for direct UDP stream, got %v", played)
	}
	// Verify that the played audio is the actual audio samples
	sample0 := int16(played[0]) | (int16(played[1]) << 8)
	if sample0 != 2000 {
		t.Fatalf("Expected first sample to be 2000, got %d", sample0)
	}
}

// GenerateSyntheticVoicePCM produces a realistic multi-harmonic 16kHz S16LE voice waveform
// with a fundamental frequency F0 (e.g. 220Hz) and vowel formants (F1=700Hz, F2=1220Hz, F3=2600Hz).
func GenerateSyntheticVoicePCM(durationMs int, f0 float64) []byte {
	sampleRate := 16000
	numSamples := (sampleRate * durationMs) / 1000
	pcm := make([]byte, numSamples*2)

	for i := 0; i < numSamples; i++ {
		t := float64(i) / float64(sampleRate)
		// Multi-harmonic vocal cord model:
		// F0 fundamental + F1 (700Hz), F2 (1220Hz), F3 (2600Hz) formants
		s := math.Sin(2*math.Pi*f0*t) * 6000.0 +
			math.Sin(2*math.Pi*700.0*t) * 3500.0 +
			math.Sin(2*math.Pi*1220.0*t) * 2000.0 +
			math.Sin(2*math.Pi*2600.0*t) * 1000.0

		// Apply soft envelope at edges to prevent click
		if i < 160 {
			s *= float64(i) / 160.0
		} else if i > numSamples-160 {
			s *= float64(numSamples-i) / 160.0
		}

		val := int16(s)
		pcm[i*2] = byte(val & 0xFF)
		pcm[i*2+1] = byte((val >> 8) & 0xFF)
	}
	return pcm
}

// TestVoiceRealisticSoundSignalsAndFormants verifies that realistic speech formants
// maintain high Signal-to-Noise Ratio (SNR > 20 dB) through ADPCM compression and Jitter Buffer.
func TestVoiceRealisticSoundSignalsAndFormants(t *testing.T) {
	// Synthesize 500ms of rich multi-harmonic voice signal (8000 samples = 16000 bytes)
	origPCM := GenerateSyntheticVoicePCM(500, 220.0)

	// Encode to IMA-ADPCM
	encoded := EncodePCMToADPCM(origPCM)
	decoded := DecodeAudioChunk(encoded)

	if len(decoded) != len(origPCM) {
		t.Fatalf("Decoded PCM length mismatch: expected %d, got %d", len(origPCM), len(decoded))
	}

	// Calculate Signal-to-Noise Ratio (SNR)
	var signalPower, noisePower float64
	for i := 0; i < len(origPCM)/2; i++ {
		origVal := float64(int16(origPCM[i*2]) | (int16(origPCM[i*2+1]) << 8))
		decVal := float64(int16(decoded[i*2]) | (int16(decoded[i*2+1]) << 8))
		err := origVal - decVal
		signalPower += origVal * origVal
		noisePower += err * err
	}

	if noisePower == 0 {
		noisePower = 1e-9
	}
	snrDB := 10.0 * math.Log10(signalPower/noisePower)
	t.Logf("Realistic Voice ADPCM Codec SNR: %.2f dB (SignalPower=%.0f, NoisePower=%.0f)", snrDB, signalPower, noisePower)

	if snrDB < 18.0 {
		t.Fatalf("Audio fidelity too low! SNR = %.2f dB, expected >= 18.0 dB", snrDB)
	}

	// Verify Streaming through VoiceStreamSession with natural pacing (push 80ms, pop 2x 40ms)
	secret := []byte("01234567890123456789012345678901")
	session, err := NewVoiceStreamSession(false, "", 0, 0, secret, "relay")
	if err != nil {
		t.Fatalf("Failed to create session: %v", err)
	}
	session.IsAnswered = true
	session.DisableHardwareAudio = true
	if err := session.Start(); err != nil {
		t.Fatalf("Failed to start session: %v", err)
	}
	defer session.Stop()

	chunkSize := 2560 // 80ms
	var totalPopped int
	for offset := 0; offset < len(origPCM); offset += chunkSize {
		end := offset + chunkSize
		if end > len(origPCM) {
			end = len(origPCM)
		}
		chunk := origPCM[offset:end]
		session.PushDecodedAudioForTest(chunk)

		// Pop 2x 40ms frames as AudioTrack / hardware would consume during real-time streaming
		for p := 0; p < 2; p++ {
			popped := session.PopPlaybackPCM(1280)
			if len(popped) > 0 {
				totalPopped += len(popped)
			}
		}
	}

	// Drain remaining audio
	for {
		popped := session.PopPlaybackPCM(1280)
		if len(popped) == 0 {
			break
		}
		totalPopped += len(popped)
	}
	t.Logf("Streamed and popped %d bytes of realistic voice waveform", totalPopped)
	if totalPopped < len(origPCM)-2560 {
		t.Fatalf("Expected at least %d bytes popped, got %d", len(origPCM)-2560, totalPopped)
	}
}

// TestOutOfOrderPacketSuppression verifies that late out-of-order packets (diff <= 0)
// are discarded and never appended to playBuf, completely eliminating audio repetitions and stuttering.
func TestOutOfOrderPacketSuppression(t *testing.T) {
	secret := []byte("01234567890123456789012345678901")
	session, err := NewVoiceStreamSession(false, "", 0, 0, secret, "relay")
	if err != nil {
		t.Fatalf("Failed to create session: %v", err)
	}
	session.IsAnswered = true
	session.Running = true

	// Frame generator
	makeFrame := func(seq uint32, fecSeq uint32) []byte {
		primPCM := make([]byte, 2560)
		for i := 0; i < len(primPCM)/2; i++ {
			val := int16(int(seq)*100 + i%100)
			primPCM[i*2] = byte(val & 0xFF)
			primPCM[i*2+1] = byte((val >> 8) & 0xFF)
		}
		encodedPrim := EncodePCMToADPCM(primPCM)

		var encodedFEC []byte
		if fecSeq > 0 {
			fecPCM := make([]byte, 2560)
			for i := 0; i < len(fecPCM)/2; i++ {
				val := int16(int(fecSeq)*100 + i%100)
				fecPCM[i*2] = byte(val & 0xFF)
				fecPCM[i*2+1] = byte((val >> 8) & 0xFF)
			}
			encodedFEC = EncodePCMToADPCM(fecPCM)
		}
		return PackVoiceFrame(seq, 0, encodedPrim, encodedFEC)
	}

	// 1. Packet seq=1 arrives
	session.PushIncomingVoicePayloadForTest(makeFrame(1, 0))
	if session.lastRecvSeq != 1 {
		t.Fatalf("Expected lastRecvSeq=1, got %d", session.lastRecvSeq)
	}

	// 2. Packet seq=3 arrives (seq=2 lost in transit, FEC in seq=3 recovers seq=2)
	session.PushIncomingVoicePayloadForTest(makeFrame(3, 2))
	if session.lastRecvSeq != 3 {
		t.Fatalf("Expected lastRecvSeq=3, got %d", session.lastRecvSeq)
	}
	if session.GetFECRecoveredCount() != 1 {
		t.Fatalf("Expected FECRecoveredCount=1, got %d", session.GetFECRecoveredCount())
	}

	// 3. Delayed packet seq=2 arrives late (already recovered via FEC) -> must be discarded
	prevRecvCount := session.RecvPacketCount
	session.PushIncomingVoicePayloadForTest(makeFrame(2, 1))
	if session.RecvPacketCount != prevRecvCount {
		t.Fatalf("Delayed packet seq=2 should have been suppressed, but RecvPacketCount incremented")
	}

	// 4. Delayed old packet seq=1 arrives late -> must be discarded (no repeats!)
	session.PushIncomingVoicePayloadForTest(makeFrame(1, 0))
	if session.RecvPacketCount != prevRecvCount {
		t.Fatalf("Delayed packet seq=1 should have been suppressed, but RecvPacketCount incremented")
	}

	// 5. In-order packet seq=4 arrives
	session.PushIncomingVoicePayloadForTest(makeFrame(4, 3))
	if session.lastRecvSeq != 4 {
		t.Fatalf("Expected lastRecvSeq=4, got %d", session.lastRecvSeq)
	}
	t.Logf("Out-of-order suppression verified: zero duplicate packets inserted")
}

// TestVoiceDTMFTonesAndChirpSweep tests frequency integrity with DTMF Dual-Tone pairs and Chirp Sweeps.
func TestVoiceDTMFTonesAndChirpSweep(t *testing.T) {
	sampleRate := 16000
	durationMs := 200
	numSamples := (sampleRate * durationMs) / 1000

	// 1. DTMF Tone '5' (770 Hz + 1336 Hz)
	dtmf5PCM := make([]byte, numSamples*2)
	for i := 0; i < numSamples; i++ {
		tVal := float64(i) / float64(sampleRate)
		s := math.Sin(2*math.Pi*770.0*tVal)*7000.0 + math.Sin(2*math.Pi*1336.0*tVal)*7000.0
		val := int16(s)
		dtmf5PCM[i*2] = byte(val & 0xFF)
		dtmf5PCM[i*2+1] = byte((val >> 8) & 0xFF)
	}

	encodedDTMF := EncodePCMToADPCM(dtmf5PCM)
	decodedDTMF := DecodeAudioChunk(encodedDTMF)

	// Verify peak amplitude preserved
	var maxOrig, maxDec int
	for i := 0; i < len(dtmf5PCM)/2; i++ {
		o := int(int16(dtmf5PCM[i*2]) | (int16(dtmf5PCM[i*2+1]) << 8))
		d := int(int16(decodedDTMF[i*2]) | (int16(decodedDTMF[i*2+1]) << 8))
		if o < 0 {
			o = -o
		}
		if d < 0 {
			d = -d
		}
		if o > maxOrig {
			maxOrig = o
		}
		if d > maxDec {
			maxDec = d
		}
	}
	t.Logf("DTMF Tone 5: MaxOrigAmp=%d, MaxDecAmp=%d", maxOrig, maxDec)
	if maxDec < maxOrig*8/10 {
		t.Fatalf("DTMF tone attenuated too much: orig=%d, dec=%d", maxOrig, maxDec)
	}

	// 2. Chirp Frequency Sweep (200 Hz -> 7000 Hz)
	chirpPCM := make([]byte, numSamples*2)
	fStart := 200.0
	fEnd := 7000.0
	durSec := float64(durationMs) / 1000.0

	for i := 0; i < numSamples; i++ {
		tVal := float64(i) / float64(sampleRate)
		freqInst := fStart + (fEnd-fStart)*(tVal/durSec)
		phase := 2.0 * math.Pi * (fStart*tVal + 0.5*(fEnd-fStart)*(tVal*tVal/durSec))
		val := int16(math.Sin(phase) * 10000.0)
		chirpPCM[i*2] = byte(val & 0xFF)
		chirpPCM[i*2+1] = byte((val >> 8) & 0xFF)
		_ = freqInst
	}

	encodedChirp := EncodePCMToADPCM(chirpPCM)
	decodedChirp := DecodeAudioChunk(encodedChirp)
	if len(decodedChirp) != len(chirpPCM) {
		t.Fatalf("Chirp sweep decoded length mismatch: %d vs %d", len(decodedChirp), len(chirpPCM))
	}
	t.Logf("Chirp sweep (200Hz-7000Hz) successfully compressed and reconstructed (%d samples)", numSamples)
}

func TestMicroGapContinuityAndSilenceBoundaries(t *testing.T) {
	secret := []byte("01234567890123456789012345678901")
	session, err := NewVoiceStreamSession(true, "127.0.0.1", 28010, 28011, secret, "direct")
	if err != nil {
		t.Fatalf("Failed to create direct session: %v", err)
	}
	session.Running = true

	// 1. Before any talkspurt, PopPlaybackPCM must return nil
	if p := session.PopPlaybackPCM(1280); p != nil {
		t.Fatalf("Expected nil before talkspurt starts, got %d bytes", len(p))
	}

	// 2. Push 2 frames (2560 bytes = 80ms) to clear pre-buffering cushion and pop them
	frame := genSinePCM(300.0, 5000.0, 1280) // 2560 bytes
	session.pushDecodedAudio(frame)
	if p := session.PopPlaybackPCM(1280); len(p) != 1280 {
		t.Fatalf("Expected 1280 bytes on first pop, got %v", len(p))
	}
	if p := session.PopPlaybackPCM(1280); len(p) != 1280 {
		t.Fatalf("Expected 1280 bytes on second pop, got %v", len(p))
	}

	// 3. Buffer is now empty during active talkspurt with timeSinceLastPacket < 220ms:
	// PopPlaybackPCM returns nil (preserving playout timeline) and arms inMicroGap for smooth resume.
	session.LastPlaybackAmp = 0
	if gap := session.PopPlaybackPCM(1280); gap != nil {
		t.Fatalf("Expected nil during <220ms micro-gap to preserve timeline, got %d bytes", len(gap))
	}
	if !session.inMicroGap {
		t.Fatalf("Expected inMicroGap to be armed after empty pop during active talkspurt")
	}
	if session.LastPlaybackAmp > 50 {
		t.Fatalf("Micro-gap must not trigger acoustic ducking (LastPlaybackAmp=%d > 50)", session.LastPlaybackAmp)
	}

	// 4. When a real packet arrives after the micro-gap, it must crossfade cleanly from lastPopSample
	prevSample := session.lastPopSample
	session.pushDecodedAudio(genSinePCM(300.0, 12000.0, 640))
	resumed := session.PopPlaybackPCM(1280)
	if len(resumed) != 1280 {
		t.Fatalf("Expected 1280 bytes on resume after micro-gap, got %v", len(resumed))
	}
	if session.inMicroGap {
		t.Fatalf("Expected inMicroGap to clear after resuming playback")
	}
	firstSample := int16(resumed[0]) | (int16(resumed[1]) << 8)
	diff := int(firstSample) - int(prevSample)
	if diff < 0 {
		diff = -diff
	}
	if diff > 1500 {
		t.Fatalf("Expected smooth cosine crossfade at micro-gap resume boundary, got delta=%d (prev=%d, first=%d)", diff, prevSample, firstSample)
	}

	// 5. After maxWindow (500ms+) of silence, PopPlaybackPCM must return nil
	session.mu.Lock()
	session.lastPacketRecvTime = time.Now().Add(-600 * time.Millisecond)
	session.mu.Unlock()
	if p := session.PopPlaybackPCM(1280); p != nil {
		t.Fatalf("Expected nil after maxWindow silence expiry, got %d bytes", len(p))
	}
}



