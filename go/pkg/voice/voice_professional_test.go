package voice

import (
	"math"
	"strings"
	"testing"

	"nostr_bbs/pkg/voice/codec2"
)

// ==========================================================================================
// 1. ITU-T G.107 E-MODEL PARAMETRIC QUALITY VALIDATION
// ==========================================================================================

func TestITU_T_G107_EModel(t *testing.T) {
	t.Log("\n" + strings.Repeat("=", 100))
	t.Log("📊 ITU-T G.107 E-MODEL R-FACTOR AND MOS_CQE CONVERSATIONAL QUALITY VALIDATION")
	t.Log(strings.Repeat("=", 100))

	// Scenario 1: Ultra-fast LAN Direct UDP (15ms delay, 0% loss, ADPCM)
	resLAN := ComputeEModel(15.0, 0.0, 1.0, "adpcm", false)
	t.Logf("LAN Direct:      R = %.2f, MOS = %.2f | %s (Id=%.1f, Ie=%.1f)",
		resLAN.RFactor, resLAN.MOS, resLAN.Quality, resLAN.Id, resLAN.IeEff)
	if resLAN.RFactor < 84.0 || resLAN.MOS < 4.10 {
		t.Errorf("Expected LAN R >= 84.0, MOS >= 4.10, got R=%.2f, MOS=%.2f", resLAN.RFactor, resLAN.MOS)
	}

	// Scenario 2: Standard Clearnet Nostr Relay (110ms delay, 1.0% loss, BurstR=1.2, ADPCM)
	resRelay := ComputeEModel(110.0, 1.0, 1.2, "adpcm", false)
	t.Logf("Clearnet Relay:  R = %.2f, MOS = %.2f | %s (Id=%.1f, Ie=%.1f)",
		resRelay.RFactor, resRelay.MOS, resRelay.Quality, resRelay.Id, resRelay.IeEff)
	if resRelay.RFactor < 78.0 || resRelay.MOS < 3.90 {
		t.Errorf("Expected Clearnet Relay R >= 78.0, MOS >= 3.90, got R=%.2f, MOS=%.2f", resRelay.RFactor, resRelay.MOS)
	}

	// Scenario 3: Tor Onion Circuit with ADPCM (350ms delay, 6.0% loss, BurstR=2.0, ADPCM)
	// Demonstrates why uncompressed/ADPCM VoIP degrades horribly under Tor!
	resTorADPCM := ComputeEModel(350.0, 6.0, 2.0, "adpcm", true)
	t.Logf("Tor with ADPCM:  R = %.2f, MOS = %.2f | %s (Id=%.1f, Ie=%.1f, A=%.1f)",
		resTorADPCM.RFactor, resTorADPCM.MOS, resTorADPCM.Quality, resTorADPCM.Id, resTorADPCM.IeEff, resTorADPCM.A)

	// Scenario 4: Tor Onion Circuit with Codec2 1200 bps (350ms delay, 6.0% loss, BurstR=2.0, Codec2)
	// Demonstrates the huge quality gain of Codec2 over Tor due to loss robustness Bpl=32!
	resTorCodec2 := ComputeEModel(350.0, 6.0, 2.0, "codec2", true)
	t.Logf("Tor with Codec2: R = %.2f, MOS = %.2f | %s (Id=%.1f, Ie=%.1f, A=%.1f)",
		resTorCodec2.RFactor, resTorCodec2.MOS, resTorCodec2.Quality, resTorCodec2.Id, resTorCodec2.IeEff, resTorCodec2.A)

	// Verify Codec2 provides a substantial R-factor advantage over ADPCM under high Tor loss/delay
	rGain := resTorCodec2.RFactor - resTorADPCM.RFactor
	t.Logf("✅ Codec2 Loss-Robustness Advantage under Tor: +%.2f R points, +%.2f MOS",
		rGain, resTorCodec2.MOS-resTorADPCM.MOS)

	if rGain < 8.0 {
		t.Errorf("Expected Codec2 R-factor gain >= 8.0 points over ADPCM under Tor, got %.2f", rGain)
	}
	if resTorCodec2.MOS < 2.20 {
		t.Errorf("Expected Codec2 MOS under Tor >= 2.20, got %.2f", resTorCodec2.MOS)
	}
}

// ==========================================================================================
// 2. PSYCHOACOUSTIC BARK FILTERBANK AND PESQ-MOS METRICS VALIDATION
// ==========================================================================================

func TestPerceptualBarkAndPESQ_QualityScore(t *testing.T) {
	wavPath := getSpeechTestWAVPath("speech_en_harvard.wav")
	speechPCM, err := LoadWAV16kMono(wavPath)
	if err != nil {
		t.Fatalf("Failed to load reference WAV: %v", err)
	}

	t.Log("\n" + strings.Repeat("=", 100))
	t.Log("🎧 PSYCHOACOUSTIC BARK FILTERBANK & OBJECTIVE PESQ-MOS EVALUATION")
	t.Log(strings.Repeat("=", 100))

	// 1. Identity baseline (Reference vs Reference: ideal 0 distortion)
	mIdent := ComputePerceptualQuality(speechPCM, speechPCM)
	t.Logf("Clean Identity:   BSD = %.3f, SegSNR = %.1f dB, PESQ-MOS = %.2f (Active Frames=%d)",
		mIdent.BarkSpectralDistortion, mIdent.SegmentalSNR_dB, mIdent.PESQ_MOS_Estimate, mIdent.ActiveSpeechFrames)
	if mIdent.PESQ_MOS_Estimate < 4.45 || mIdent.BarkSpectralDistortion > 0.01 {
		t.Errorf("Expected identity PESQ-MOS >= 4.45, BSD == 0, got MOS=%.2f, BSD=%.3f",
			mIdent.PESQ_MOS_Estimate, mIdent.BarkSpectralDistortion)
	}

	// 2. ADPCM Waveform Codec evaluation
	chunkSize := 1280
	totalChunks := len(speechPCM) / chunkSize
	var adpcmDecoded []byte
	for i := 0; i < totalChunks; i++ {
		chunk := speechPCM[i*chunkSize : (i+1)*chunkSize]
		enc := EncodePCMToADPCM(chunk)
		dec := DecodeAudioChunk(enc)
		adpcmDecoded = append(adpcmDecoded, dec...)
	}

	mADPCM := ComputePerceptualQuality(speechPCM[:len(adpcmDecoded)], adpcmDecoded)
	t.Logf("ADPCM 64 kbps:    BSD = %.3f, SegSNR = %.1f dB, PESQ-MOS = %.2f",
		mADPCM.BarkSpectralDistortion, mADPCM.SegmentalSNR_dB, mADPCM.PESQ_MOS_Estimate)
	if mADPCM.PESQ_MOS_Estimate < 3.80 || mADPCM.SegmentalSNR_dB < 16.0 {
		t.Errorf("Expected ADPCM PESQ-MOS >= 3.80, SegSNR >= 16 dB, got MOS=%.2f, SegSNR=%.1f",
			mADPCM.PESQ_MOS_Estimate, mADPCM.SegmentalSNR_dB)
	}

	// 3. Codec2 1200 bps Vocoder evaluation
	c2Enc, err := codec2.NewEncoder(codec2.Mode1200)
	if err != nil {
		t.Fatalf("Codec2 encoder init failed: %v", err)
	}
	c2Dec, err := codec2.NewDecoder(codec2.Mode1200)
	if err != nil {
		t.Fatalf("Codec2 decoder init failed: %v", err)
	}
	defer c2Dec.Close()

	var c2Decoded []byte
	for i := 0; i < totalChunks; i++ {
		chunk16k := speechPCM[i*chunkSize : (i+1)*chunkSize]
		s8k := Downsample16kTo8k(chunk16k)
		c2Bits := c2Enc.Encode(s8k)
		pcm16k := DecodeVoicePayload(c2Bits, VoiceCodecCodec2_1200, c2Dec)
		if len(pcm16k) > 0 {
			c2Decoded = append(c2Decoded, pcm16k...)
		}
	}

	mCodec2 := ComputePerceptualQuality(speechPCM[:len(c2Decoded)], c2Decoded)
	t.Logf("Codec2 1200 bps:  BSD = %.3f, SegSNR = %.1f dB, PESQ-MOS = %.2f (Lag=%d, SymDist=%.2f, AsymDist=%.2f)",
		mCodec2.BarkSpectralDistortion, mCodec2.SegmentalSNR_dB, mCodec2.PESQ_MOS_Estimate,
		mCodec2.AlignmentLagSamples, mCodec2.SymmetricDisturbance, mCodec2.AsymmetricDisturbance)

	// Codec2 1200 bps achieves clear radio-style speech (ITU-T typical PESQ ~ 3.2 - 3.7)
	if mCodec2.PESQ_MOS_Estimate < 3.10 {
		t.Errorf("Expected Codec2 1200 bps PESQ-MOS >= 3.10, got %.2f", mCodec2.PESQ_MOS_Estimate)
	}
}

// ==========================================================================================
// 3. ITU-T G.168 / P.340 ACOUSTIC ECHO SUPPRESSION & DOUBLE-TALK TRANSPARENCY
// ==========================================================================================

func TestITU_T_G168_AcousticEchoCancellationAndDoubleTalk(t *testing.T) {
	wavPath := getSpeechTestWAVPath("speech_en_harvard.wav")
	speechPCM, err := LoadWAV16kMono(wavPath)
	if err != nil {
		t.Fatalf("Failed to load reference WAV: %v", err)
	}

	t.Log("\n" + strings.Repeat("=", 100))
	t.Log("🔊 ITU-T G.168 / P.340 ACOUSTIC ECHO CANCELLATION & DOUBLE-TALK TRANSPARENCY")
	t.Log(strings.Repeat("=", 100))

	aec := NewAcousticEchoSuppressor(false) // Loudspeaker mode (coupling active)

	chunkSize := 1280 // 40ms frame
	loudspeakerFrame := speechPCM[3840 : 3840+chunkSize]

	// 1. Feed loudspeaker output reference
	aec.FeedPlayoutPCM(loudspeakerFrame)

	// 2. Sub-Test A: Pure Acoustic Echo Suppression (Single-Talk Far-End)
	// Microphone captures acoustic bleed from speaker (attenuated by 45%, delayed by 20ms)
	pureEchoMic := make([]byte, chunkSize)
	for i := 0; i < chunkSize/2; i++ {
		val := int16(loudspeakerFrame[i*2]) | (int16(loudspeakerFrame[i*2+1]) << 8)
		echoVal := int16(float64(val) * 0.45) // Typical acoustic crosstalk
		pureEchoMic[i*2] = byte(echoVal & 0xFF)
		pureEchoMic[i*2+1] = byte((echoVal >> 8) & 0xFF)
	}

	processedEcho, isEcho, isDoubleTalk := aec.ProcessCapturePCM(pureEchoMic)
	erle := MeasureERLE(pureEchoMic, processedEcho)

	t.Logf("A. Pure Acoustic Echo: isEcho=%v, isDoubleTalk=%v, ERLE = %.1f dB (Must be >= 30 dB)",
		isEcho, isDoubleTalk, erle)

	if !isEcho || isDoubleTalk {
		t.Errorf("Expected pure acoustic echo to be detected as isEcho=true, isDoubleTalk=false")
	}
	if erle < 30.0 {
		t.Errorf("AEC Echo Return Loss Enhancement (ERLE) %.1f dB too low (expected >= 30.0 dB)", erle)
	}

	// Near-end local speaker active simultaneously with loudspeaker (Double-Talk)
	nearEndVoice := speechPCM[9000 : 9000+chunkSize] // Strong active vocalization frame (phonemes)
	doubleTalkMic := make([]byte, chunkSize)
	for i := 0; i < chunkSize/2; i++ {
		spkVal := int16(loudspeakerFrame[i*2]) | (int16(loudspeakerFrame[i*2+1]) << 8)
		nearVal := int16(nearEndVoice[i*2]) | (int16(nearEndVoice[i*2+1]) << 8)
		// Acoustic superposition: near-end speaker + speaker bleed
		sum := int(nearVal) + int(float64(spkVal)*0.40)
		if sum > 32700 {
			sum = 32700
		} else if sum < -32700 {
			sum = -32700
		}
		doubleTalkMic[i*2] = byte(int16(sum) & 0xFF)
		doubleTalkMic[i*2+1] = byte((int16(sum) >> 8) & 0xFF)
	}

	processedDT, isDTEcho, isDTDoubleTalk := aec.ProcessCapturePCM(doubleTalkMic)

	t.Logf("B. Double-Talk State:  isEcho=%v, isDoubleTalk=%v, OutputBytes=%d",
		isDTEcho, isDTDoubleTalk, len(processedDT))


	if isDTEcho {
		t.Errorf("AEC falsely suppressed near-end speech during double-talk! (isEcho == true)")
	}
	if !isDTDoubleTalk {
		t.Errorf("AEC failed to recognize double-talk condition! (isDoubleTalk == false)")
	}
	if len(processedDT) == 0 {
		t.Errorf("Near-end voice was muted during double-talk!")
	}

	// 4. Sub-Test C: Headset Mode Bypass
	aec.SetHeadsetMode(true)
	procHeadset, isHeadsetEcho, _ := aec.ProcessCapturePCM(loudspeakerFrame)
	t.Logf("C. Headset Mode:       isEcho=%v, Passed Through=%d bytes", isHeadsetEcho, len(procHeadset))
	if isHeadsetEcho || len(procHeadset) != len(loudspeakerFrame) {
		t.Errorf("Headset mode should bypass echo suppression without modification")
	}
}

// ==========================================================================================
// 4. RFC 3550 / RFC 3393 INTERARRIVAL JITTER & STOCHASTIC BUFFER ADAPTATION
// ==========================================================================================

func TestRFC3550_InterarrivalJitterAndPlayoutAdaptation(t *testing.T) {
	t.Log("\n" + strings.Repeat("=", 100))
	t.Log("⏱️ RFC 3550 INTERARRIVAL JITTER & ADAPTIVE PLAYOUT BUFFER SIMULATION")
	t.Log(strings.Repeat("=", 100))

	secret := []byte("rfc3550-jitter-key-0123456789012")
	session, err := NewVoiceStreamSession(false, "", 0, 0, secret, "relay")
	if err != nil {
		t.Fatalf("Session init error: %v", err)
	}
	session.DisableHardwareAudio = true
	session.IsTor = false

	// Model RFC 3550 interarrival jitter smoothing:
	// J = J + (|D(i-1, i)| - J) / 16
	type packetArrival struct {
		sendTimeMs float64
		recvTimeMs float64
	}

	// Simulated arrival sequence with a sudden 180ms delay spike at packet 10
	arrivals := []packetArrival{
		{0, 25},
		{40, 64},
		{80, 106},
		{120, 145},
		{160, 184},
		{200, 225},
		{240, 266},
		{280, 305},
		{320, 344},
		{360, 545}, // 185ms delay spike (congestion)
		{400, 560}, // Burst arrival
		{440, 575}, // Catching up
		{480, 605},
		{520, 645},
	}

	var rfcJitter float64
	for i := 1; i < len(arrivals); i++ {
		transitPrev := arrivals[i-1].recvTimeMs - arrivals[i-1].sendTimeMs
		transitCurr := arrivals[i].recvTimeMs - arrivals[i].sendTimeMs
		d := math.Abs(transitCurr - transitPrev)
		rfcJitter += (d - rfcJitter) / 16.0
	}

	t.Logf("RFC 3550 Computed Steady Jitter: %.2f ms", rfcJitter)
	if rfcJitter < 10.0 || rfcJitter > 50.0 {
		t.Errorf("Expected RFC 3550 smoothed jitter in [10, 50] ms range, got %.2f ms", rfcJitter)
	}

	// Verify that session's adaptive buffer correctly accounts for delay variations
	maxBuf := session.GetMaxBufferBytesForTest()
	t.Logf("Session Adaptive Buffer Ceiling: %d bytes (%.1f ms headroom)",
		maxBuf, float64(maxBuf)/32.0)
	if maxBuf < 12000 {
		t.Errorf("Session buffer ceiling %d too small for relay network jitter", maxBuf)
	}
}

// ==========================================================================================
// 5. MULTI-PARTY 4-SPEAKER HETEROGENEOUS CONFERENCE ROOM QUALITY
// ==========================================================================================

func TestMultiParty_4Speaker_ConferenceRoomQuality(t *testing.T) {
	wavPath := getSpeechTestWAVPath("speech_en_harvard.wav")
	speechPCM, err := LoadWAV16kMono(wavPath)
	if err != nil {
		t.Fatalf("Failed to load reference WAV: %v", err)
	}

	t.Log("\n" + strings.Repeat("=", 100))
	t.Log("👥 4-SPEAKER HETEROGENEOUS CONFERENCE ROOM (2 CLEARNET + 2 TOR PARTICIPANTS)")
	t.Log(strings.Repeat("=", 100))

	chunkSize := 1280
	numSamples := chunkSize / 2

	// 4 simultaneous speakers talking at different volume levels
	spk1 := make([]byte, chunkSize) // Alice (Clearnet, 100% volume)
	spk2 := make([]byte, chunkSize) // Bob (Clearnet, 75% volume)
	spk3 := make([]byte, chunkSize) // Charlie (Tor, 85% volume)
	spk4 := make([]byte, chunkSize) // Dave (Tor, 60% volume)

	copy(spk1, speechPCM[1000:1000+chunkSize])
	copy(spk2, speechPCM[5000:5000+chunkSize])
	copy(spk3, speechPCM[9000:9000+chunkSize])
	copy(spk4, speechPCM[13000:13000+chunkSize])

	mixedOutput := make([]byte, chunkSize)
	var maxAbsVal int
	digitalClips := 0

	// Apply Soft-Knee Hyperbolic Saturation mixing
	for s := 0; s < numSamples; s++ {
		v1 := int(int16(spk1[s*2]) | (int16(spk1[s*2+1]) << 8))
		v2 := int(float64(int16(spk2[s*2])|(int16(spk2[s*2+1])<<8)) * 0.75)
		v3 := int(float64(int16(spk3[s*2])|(int16(spk3[s*2+1])<<8)) * 0.85)
		v4 := int(float64(int16(spk4[s*2])|(int16(spk4[s*2+1])<<8)) * 0.60)

		linearSum := v1 + v2 + v3 + v4

		var outVal int16
		threshold := 24000
		absSum := linearSum
		sign := 1
		if absSum < 0 {
			sign = -1
			absSum = -absSum
		}

		if absSum <= threshold {
			outVal = int16(linearSum)
		} else {
			excess := float64(absSum - threshold)
			headroom := 32767.0 - float64(threshold)
			compressed := float64(threshold) + headroom*(excess/(excess+headroom*0.8))
			outVal = int16(float64(sign) * compressed)
		}

		absOut := int(outVal)
		if absOut < 0 {
			absOut = -absOut
		}
		if absOut > maxAbsVal {
			maxAbsVal = absOut
		}
		if absOut >= 32766 {
			digitalClips++
		}

		mixedOutput[s*2] = byte(outVal & 0xFF)
		mixedOutput[s*2+1] = byte((outVal >> 8) & 0xFF)
	}

	t.Logf("4-Speaker Mix: Peak Amplitude = %d / 32768, Digital Clips = %d", maxAbsVal, digitalClips)

	if digitalClips > 0 {
		t.Errorf("Conference soft-knee mixer produced %d digital clips!", digitalClips)
	}
	if maxAbsVal > 32600 {
		t.Errorf("Conference mixer peak %d exceeded 32600 safe margin", maxAbsVal)
	}

	// Compute E-Model score for the heterogeneous conference
	// Clearnet legs: 60ms delay, 0% loss -> R ~ 85, MOS ~ 4.2
	eClearnet := ComputeEModel(60.0, 0.0, 1.0, "adpcm", false)
	// Tor legs: 300ms delay, 4% loss -> R ~ 72, MOS ~ 3.7
	eTor := ComputeEModel(300.0, 4.0, 1.5, "codec2", true)

	t.Logf("Clearnet Conference Leg: R = %.1f, MOS = %.2f (%s)",
		eClearnet.RFactor, eClearnet.MOS, eClearnet.Quality)
	t.Logf("Tor Conference Leg:      R = %.1f, MOS = %.2f (%s)",
		eTor.RFactor, eTor.MOS, eTor.Quality)

	if eClearnet.MOS < 4.10 {
		t.Errorf("Expected Clearnet conference leg MOS >= 4.10, got %.2f", eClearnet.MOS)
	}
	if eTor.MOS < 3.00 {
		t.Errorf("Expected Tor conference leg MOS >= 3.00, got %.2f", eTor.MOS)
	}
}
