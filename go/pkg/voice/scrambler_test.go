package voice

import (
	"bytes"
	"math"
	"testing"
)

func generateTestSineWave(freqHz float64, durationMs int, amp int16) []byte {
	numSamples := 16000 * durationMs / 1000
	buf := make([]byte, numSamples*2)
	for i := 0; i < numSamples; i++ {
		t := float64(i) / 16000.0
		val := int16(float64(amp) * math.Sin(2.0*math.Pi*freqHz*t))
		buf[i*2] = byte(val & 0xFF)
		buf[i*2+1] = byte((val >> 8) & 0xFF)
	}
	return buf
}

func measureRMS(pcm []byte) float64 {
	numSamples := len(pcm) / 2
	if numSamples == 0 {
		return 0
	}
	var sumSq float64
	for i := 0; i < numSamples; i++ {
		val := float64(int16(pcm[i*2]) | (int16(pcm[i*2+1]) << 8))
		sumSq += val * val
	}
	return math.Sqrt(sumSq / float64(numSamples))
}

func TestVoiceScramblerCycleMode(t *testing.T) {
	s := NewVoiceScrambler()
	if s.GetMode() != ScramblerOff {
		t.Fatalf("Expected initial mode 'off', got %s", s.GetMode())
	}

	expected := []string{ScramblerDeep, ScramblerFemale, ScramblerOff}
	for _, exp := range expected {
		got := s.CycleMode()
		if got != exp {
			t.Fatalf("CycleMode mismatch: expected %s, got %s", exp, got)
		}
		if s.GetMode() != exp {
			t.Fatalf("GetMode mismatch: expected %s, got %s", exp, s.GetMode())
		}
	}
}

func TestVoiceScramblerOffPassthrough(t *testing.T) {
	s := NewVoiceScrambler()
	orig := generateTestSineWave(440, 40, 10000)
	copyBuf := make([]byte, len(orig))
	copy(copyBuf, orig)

	res := s.Process(copyBuf)
	if !bytes.Equal(orig, res) {
		t.Fatal("Scrambler in 'off' mode must not modify audio bytes")
	}
}

func TestVoiceScramblerDeep(t *testing.T) {
	s := NewVoiceScrambler()
	s.SetMode(ScramblerDeep)

	orig := generateTestSineWave(500, 120, 15000) // 120ms of 500Hz
	copyBuf := make([]byte, len(orig))
	copy(copyBuf, orig)

	res := s.Process(copyBuf)
	if bytes.Equal(orig, res) {
		t.Fatal("Scrambler in 'deep' mode must transform waveform")
	}

	// Verify audio is not silent and preserves healthy energy
	rmsOrig := measureRMS(orig)
	rmsRes := measureRMS(res)
	if rmsRes < rmsOrig*0.3 {
		t.Fatalf("Energy dropped too much: orig RMS=%.1f, res RMS=%.1f", rmsOrig, rmsRes)
	}

	hasNonZero := false
	for _, b := range res {
		if b != 0 {
			hasNonZero = true
			break
		}
	}
	if !hasNonZero {
		t.Fatal("Result is all zeros")
	}
}

func TestVoiceScramblerFemale(t *testing.T) {
	s := NewVoiceScrambler()
	s.SetMode(ScramblerFemale)

	orig := generateTestSineWave(500, 120, 15000)
	copyBuf := make([]byte, len(orig))
	copy(copyBuf, orig)

	res := s.Process(copyBuf)
	if bytes.Equal(orig, res) {
		t.Fatal("Scrambler in 'female' mode must transform waveform")
	}

	rmsRes := measureRMS(res)
	if rmsRes < 1000 {
		t.Fatalf("Female mode RMS too low: %.1f", rmsRes)
	}

	// Verify HP filter attenuates low male rumble (<80Hz)
	s2 := NewVoiceScrambler()
	s2.SetMode(ScramblerFemale)
	lowRumble := generateTestSineWave(70, 120, 10000)
	lowRumbleProc := make([]byte, len(lowRumble))
	copy(lowRumbleProc, lowRumble)
	s2.Process(lowRumbleProc)
	rmsLow := measureRMS(lowRumbleProc)

	s3 := NewVoiceScrambler()
	s3.SetMode(ScramblerFemale)
	midVocal := generateTestSineWave(800, 120, 10000)
	midVocalProc := make([]byte, len(midVocal))
	copy(midVocalProc, midVocal)
	s3.Process(midVocalProc)
	rmsMid := measureRMS(midVocalProc)

	if rmsLow > rmsMid*0.40 {
		t.Fatalf("Chest rumble (<80Hz) not sufficiently attenuated by HP filter: low=%.1f vs mid=%.1f", rmsLow, rmsMid)
	}
}

func BenchmarkVoiceScrambler(b *testing.B) {
	s := NewVoiceScrambler()
	s.SetMode(ScramblerDeep)

	pcm := generateTestSineWave(440, 40, 12000) // 40ms frame (1280 bytes)
	buf := make([]byte, len(pcm))

	b.ResetTimer()
	b.ReportAllocs()

	for b.Loop() {
		copy(buf, pcm)
		s.Process(buf)
	}
}

func TestVoiceStreamSessionScrambler(t *testing.T) {
	key := make([]byte, 32)
	sess, err := NewVoiceStreamSession(true, "", 0, 0, key, "relay")
	if err != nil {
		t.Fatalf("Failed to create session: %v", err)
	}
	sess.Running = true

	// 1. Initial mode off
	if sess.GetScramblerMode() != ScramblerOff {
		t.Fatalf("Expected initial mode 'off', got %s", sess.GetScramblerMode())
	}

	// 2. Cycle mode to deep
	next := sess.CycleScramblerMode()
	if next != ScramblerDeep || sess.GetScramblerMode() != ScramblerDeep {
		t.Fatalf("Expected cycle to 'deep', got %s", next)
	}

	// 3. Push audio into session
	orig := generateTestSineWave(500, 40, 12000)
	sess.PushMicrophonePCM(orig)

	popped := sess.popMicrophonePCM(len(orig))
	if len(popped) != len(orig) {
		t.Fatalf("Expected %d bytes popped, got %d", len(orig), len(popped))
	}
	if bytes.Equal(orig, popped) {
		t.Fatal("Audio in session should be scrambled by 'deep' preset")
	}

	// 4. Cycle to female
	sess.CycleScramblerMode()
	if sess.GetScramblerMode() != ScramblerFemale {
		t.Fatalf("Expected mode 'female', got %s", sess.GetScramblerMode())
	}

	// 5. Cycle to off
	sess.CycleScramblerMode()
	if sess.GetScramblerMode() != ScramblerOff {
		t.Fatalf("Expected mode 'off', got %s", sess.GetScramblerMode())
	}
}
