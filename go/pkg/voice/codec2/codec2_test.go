package codec2

import (
	"math"
	"testing"
)

func generateSine8k(durationMs int, freqHz float64) []int16 {
	numSamples := (durationMs * 8000) / 1000
	samples := make([]int16, numSamples)
	for i := 0; i < numSamples; i++ {
		t := float64(i) / 8000.0
		val := math.Sin(2.0*math.Pi*freqHz*t) * 12000.0
		samples[i] = int16(val)
	}
	return samples
}

func TestCodec2Roundtrip1200(t *testing.T) {
	enc, err := NewEncoder(Mode1200)
	if err != nil {
		t.Fatalf("failed to create encoder: %v", err)
	}
	defer enc.Close()

	dec, err := NewDecoder(Mode1200)
	if err != nil {
		t.Fatalf("failed to create decoder: %v", err)
	}
	defer dec.Close()

	if enc.SamplesPerFrame() != 320 {
		t.Fatalf("expected 320 samples per frame, got %d", enc.SamplesPerFrame())
	}
	if enc.BytesPerFrame() != 6 {
		t.Fatalf("expected 6 bytes per frame, got %d", enc.BytesPerFrame())
	}

	// 120ms of audio = 3 frames = 960 samples @ 8kHz
	sine := generateSine8k(120, 440.0)
	if len(sine) != 960 {
		t.Fatalf("expected 960 samples, got %d", len(sine))
	}

	bits := enc.Encode(sine)
	if len(bits) != 18 { // 3 frames * 6 bytes = 18 bytes!
		t.Fatalf("expected 18 bytes for 120ms Codec2 1200, got %d", len(bits))
	}

	decoded := dec.Decode(bits)
	if len(decoded) != 960 {
		t.Fatalf("expected 960 decoded samples, got %d", len(decoded))
	}
}

func TestCodec2Roundtrip2400(t *testing.T) {
	enc, err := NewEncoder(Mode2400)
	if err != nil {
		t.Fatalf("failed to create encoder: %v", err)
	}
	defer enc.Close()

	dec, err := NewDecoder(Mode2400)
	if err != nil {
		t.Fatalf("failed to create decoder: %v", err)
	}
	defer dec.Close()

	// 120ms of audio = 6 frames of 160 samples = 960 samples @ 8kHz
	sine := generateSine8k(120, 800.0)
	bits := enc.Encode(sine)
	if len(bits) == 0 {
		t.Fatalf("failed to encode")
	}

	decoded := dec.Decode(bits)
	if len(decoded) != len(sine) {
		t.Fatalf("decoded length mismatch: %d vs %d", len(decoded), len(sine))
	}
}
