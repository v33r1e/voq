package voice_test

import (
	"testing"

	"nostr_bbs/pkg/voice"
)

// BenchmarkVoiceScramblerDSP benchmarks the zero-allocation DSP pitch shifter
func BenchmarkVoiceScramblerDSP(b *testing.B) {
	s := voice.NewVoiceScrambler()
	s.SetMode(voice.ScramblerDeep)

	pcm := make([]byte, 640) // 20ms frame at 16kHz S16LE
	for i := range pcm {
		pcm[i] = byte(i % 256)
	}

	b.ResetTimer()
	b.ReportAllocs()

	for i := 0; i < b.N; i++ {
		_ = s.Process(pcm)
	}
}

// BenchmarkVoiceFramePacking benchmarks packing and unpacking VoIP frames with FEC
func BenchmarkVoiceFramePacking(b *testing.B) {
	primary := make([]byte, 160) // 20ms ADPCM
	fec := make([]byte, 80)

	b.ResetTimer()
	b.ReportAllocs()

	for i := 0; i < b.N; i++ {
		packet := voice.PackVoiceFrame(uint32(i), voice.VoiceCodecADPCM, primary, fec)
		_, _ = voice.UnpackVoiceFrame(packet)
	}
}
