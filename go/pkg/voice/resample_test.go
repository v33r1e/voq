package voice

import (
	"math"
	"testing"
)

func generateSine16k(durationMs int, freqHz float64) []byte {
	numSamples := (durationMs * 16000) / 1000
	pcm := make([]byte, numSamples*2)
	for i := 0; i < numSamples; i++ {
		t := float64(i) / 16000.0
		val := int16(math.Sin(2.0*math.Pi*freqHz*t) * 16000.0)
		pcm[i*2] = byte(val & 0xFF)
		pcm[i*2+1] = byte((val >> 8) & 0xFF)
	}
	return pcm
}

func TestResampleExactFrameSizes(t *testing.T) {
	// 40ms frame: 640 samples @ 16kHz -> 320 samples @ 8kHz -> 640 samples @ 16kHz
	pcm40ms := generateSine16k(40, 500.0)
	if len(pcm40ms) != 1280 { // 640 samples * 2 bytes
		t.Fatalf("expected 1280 bytes, got %d", len(pcm40ms))
	}
	s8k_40 := Downsample16kTo8k(pcm40ms)
	if len(s8k_40) != 320 {
		t.Fatalf("expected 320 samples at 8kHz, got %d", len(s8k_40))
	}
	pcm16k_40 := Upsample8kTo16k(s8k_40)
	if len(pcm16k_40) != 1280 {
		t.Fatalf("expected 1280 bytes after upsample, got %d", len(pcm16k_40))
	}

	// 120ms frame: 1920 samples @ 16kHz -> 960 samples @ 8kHz -> 1920 samples @ 16kHz
	pcm120ms := generateSine16k(120, 1000.0)
	if len(pcm120ms) != 3840 {
		t.Fatalf("expected 3840 bytes, got %d", len(pcm120ms))
	}
	s8k_120 := Downsample16kTo8k(pcm120ms)
	if len(s8k_120) != 960 {
		t.Fatalf("expected 960 samples at 8kHz, got %d", len(s8k_120))
	}
	pcm16k_120 := Upsample8kTo16k(s8k_120)
	if len(pcm16k_120) != 3840 {
		t.Fatalf("expected 3840 bytes after upsample, got %d", len(pcm16k_120))
	}
}

func TestResampleSignalFidelity(t *testing.T) {
	// Generate 100ms 440 Hz test tone
	orig := generateSine16k(100, 440.0)
	down := Downsample16kTo8k(orig)
	up := Upsample8kTo16k(down)

	origSamples := PCMBytesToInt16(orig)
	upSamples := PCMBytesToInt16(up)

	// Measure cross-correlation between original and resampled signal (ignoring edge filter transients)
	var sumProd, sumOrigSq, sumUpSq float64
	for i := 20; i < len(origSamples)-20; i++ {
		s1 := float64(origSamples[i])
		s2 := float64(upSamples[i])
		sumProd += s1 * s2
		sumOrigSq += s1 * s1
		sumUpSq += s2 * s2
	}

	corr := sumProd / (math.Sqrt(sumOrigSq) * math.Sqrt(sumUpSq))
	if corr < 0.98 {
		t.Fatalf("resampling signal correlation too low: %f (expected >= 0.98)", corr)
	}
}
