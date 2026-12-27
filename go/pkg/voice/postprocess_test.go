package voice

import (
	"math"
	"testing"
)

func genSinePCM(freqHz, amp float64, numSamples int) []byte {
	pcm := make([]byte, numSamples*2)
	for i := 0; i < numSamples; i++ {
		val := int16(amp * math.Sin(2.0*math.Pi*freqHz*float64(i)/warmDSPSampleRate))
		pcm[i*2] = byte(val & 0xFF)
		pcm[i*2+1] = byte((val >> 8) & 0xFF)
	}
	return pcm
}

func postprocessRMS(pcm []byte) float64 {
	n := len(pcm) / 2
	if n == 0 {
		return 0
	}
	var sumSq float64
	for i := 0; i < n; i++ {
		s := float64(int16(pcm[i*2]) | (int16(pcm[i*2+1]) << 8))
		sumSq += s * s
	}
	return math.Sqrt(sumSq / float64(n))
}

func TestWarmVoIPDSP_HPFAttenuatesDCAndSubBass(t *testing.T) {
	dsp := newWarmVoIPDSP()

	// Constant DC offset (+4000) should settle close to 0 after HPF
	dc := make([]byte, 3200*2) // 200ms
	for i := 0; i < 3200; i++ {
		val := int16(4000)
		dc[i*2] = byte(val & 0xFF)
		dc[i*2+1] = byte((val >> 8) & 0xFF)
	}
	dsp.ProcessPCM(dc)
	tailRMS := postprocessRMS(dc[len(dc)-640:]) // last 20ms
	if tailRMS > 50.0 {
		t.Fatalf("expected DC offset to be attenuated below 50 RMS, got %.2f", tailRMS)
	}

	// 15 Hz sub-bass rumble should be attenuated vs 300 Hz speech fundamental
	dsp.Reset()
	sub := genSinePCM(15.0, 4000.0, 3200)
	dsp.ProcessPCM(sub)
	subRMS := postprocessRMS(sub[len(sub)-1600:])

	dsp.Reset()
	mid := genSinePCM(300.0, 4000.0, 3200)
	dsp.ProcessPCM(mid)
	midRMS := postprocessRMS(mid[len(mid)-1600:])

	if subRMS >= midRMS*0.70 {
		t.Fatalf("expected 15 Hz sub-bass (%.1f RMS) to be attenuated vs 300 Hz (%.1f RMS)", subRMS, midRMS)
	}
}

func TestWarmVoIPDSP_FrequencyResponseSanity(t *testing.T) {
	measureSteady := func(freq float64) float64 {
		dsp := newWarmVoIPDSP()
		pcm := genSinePCM(freq, 2000.0, 4800) // below compressor threshold
		dsp.ProcessPCM(pcm)
		return postprocessRMS(pcm[len(pcm)-1600:])
	}

	rms1k := measureSteady(1000.0)
	rms185 := measureSteady(185.0)
	rms450 := measureSteady(450.0)
	rms3k := measureSteady(3000.0)
	rms7k := measureSteady(7000.0)

	if rms185 <= rms1k {
		t.Errorf("expected warmth boost @ 185 Hz (%.1f) > 1 kHz (%.1f)", rms185, rms1k)
	}
	if rms450 >= rms1k {
		t.Errorf("expected boxiness cut @ 450 Hz (%.1f) < 1 kHz (%.1f)", rms450, rms1k)
	}
	if rms3k <= rms1k {
		t.Errorf("expected presence boost @ 3 kHz (%.1f) > 1 kHz (%.1f)", rms3k, rms1k)
	}
	if rms7k >= rms1k {
		t.Errorf("expected high-shelf attenuation @ 7 kHz (%.1f) < 1 kHz (%.1f)", rms7k, rms1k)
	}
}

func TestWarmVoIPDSP_EvenHarmonicWarmthAndDCRemoval(t *testing.T) {
	dsp := newWarmVoIPDSP()
	pcm := genSinePCM(200.0, 12000.0, 3200) // 200ms @ 16kHz
	dsp.ProcessPCM(pcm)

	// Measure steady-state tail (last 1600 samples = 100ms = exact 20 cycles of 200Hz / 40 cycles of 400Hz)
	tail := pcm[len(pcm)-3200:]
	n := len(tail) / 2
	var dcSum, re400, im400 float64
	for i := 0; i < n; i++ {
		s := float64(int16(tail[i*2]) | (int16(tail[i*2+1]) << 8))
		dcSum += s
		angle := 2.0 * math.Pi * 400.0 * float64(i) / warmDSPSampleRate
		re400 += s * math.Cos(angle)
		im400 -= s * math.Sin(angle)
	}
	dcMean := math.Abs(dcSum / float64(n))
	mag400 := math.Hypot(re400, im400) / (float64(n) / 2.0)

	if dcMean > 15.0 {
		t.Fatalf("expected 25 Hz HPF to remove saturation DC offset (<15), got %.2f", dcMean)
	}
	if mag400 < 30.0 {
		t.Fatalf("expected subtle 2nd harmonic @ 400 Hz (>30), got %.2f", mag400)
	}
}

func TestWarmVoIPDSP_StateContinuityAcrossChunks(t *testing.T) {
	full := genSinePCM(440.0, 8000.0, 1280)
	chunked := make([]byte, len(full))
	copy(chunked, full)

	dspFull := newWarmVoIPDSP()
	dspFull.ProcessPCM(full)

	dspChunked := newWarmVoIPDSP()
	for off := 0; off < len(chunked); off += 640 {
		dspChunked.ProcessPCM(chunked[off : off+640])
	}

	for i := range full {
		if full[i] != chunked[i] {
			t.Fatalf("chunked processing diverged from continuous processing at byte %d: got %d, want %d", i, chunked[i], full[i])
		}
	}
}

func TestWarmVoIPDSP_SoftLimiterPreventsHardClipping(t *testing.T) {
	dsp := newWarmVoIPDSP()
	hot := genSinePCM(1000.0, 32700.0, 3200)
	maxAmp := dsp.ProcessPCM(hot)

	if maxAmp >= 32767 {
		t.Fatalf("expected soft limiter to keep peak strictly below 32767, got %d", maxAmp)
	}
	if maxAmp < 26000 {
		t.Fatalf("expected hot signal to remain loud (>26000), got %d", maxAmp)
	}
}

func TestMicroGapTail_DecayAndLowCNGAmplitude(t *testing.T) {
	var seed uint32 = 42
	// Start from a loud previous sample (8000) to verify smooth decay without step click
	tail1, last1 := synthesizeMicroGapTail(8000, &seed, 1280) // 40ms
	if len(tail1) != 1280 {
		t.Fatalf("expected 1280 bytes, got %d", len(tail1))
	}
	first := int16(tail1[0]) | (int16(tail1[1]) << 8)
	if first < 7000 {
		t.Fatalf("expected first sample to start near prevSample (8000), got %d", first)
	}
	if last1 > 15 || last1 < -15 {
		t.Fatalf("expected tail to decay to CNG range [-15, 15], got %d", last1)
	}

	// Second consecutive micro-gap chunk must be pure CNG <= 15 (strictly below ducking threshold 50)
	tail2, _ := synthesizeMicroGapTail(last1, &seed, 1280)
	for i := 0; i < len(tail2)/2; i++ {
		s := int(int16(tail2[i*2]) | (int16(tail2[i*2+1]) << 8))
		if s < 0 {
			s = -s
		}
		if s > 15 {
			t.Fatalf("CNG sample %d exceeded <= 15 threshold: %d", i, s)
		}
	}
}

func TestCrossfadeBoundary_SmoothsDiscontinuity(t *testing.T) {
	// Chunk starting at +10000 after prevSample = -10000 (delta = 20000, below old 24000 threshold)
	chunk := make([]byte, 160) // 80 samples = 5ms
	for i := 0; i < 80; i++ {
		val := int16(10000)
		chunk[i*2] = byte(val & 0xFF)
		chunk[i*2+1] = byte((val >> 8) & 0xFF)
	}

	last := crossfadeBoundary(chunk, -10000, false)
	if last != 10000 {
		t.Fatalf("expected last sample 10000, got %d", last)
	}

	// First sample should be close to -10000, not jumping directly to +10000
	first := int16(chunk[0]) | (int16(chunk[1]) << 8)
	if first > -9000 {
		t.Fatalf("expected smooth cosine ramp starting near -10000, got %d", first)
	}
	// Sample at midpoint (~20) should be near 0
	mid := int16(chunk[19*2]) | (int16(chunk[19*2+1]) << 8)
	if mid < -1500 || mid > 1500 {
		t.Fatalf("expected cosine ramp midpoint near 0, got %d", mid)
	}
}

