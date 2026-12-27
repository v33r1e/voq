package voice_test

import (
	"bytes"
	"testing"

	"nostr_bbs/pkg/voice"
)

// FuzzUnpackVoiceFrame tests deserialization of VoIP packets with arbitrary binary inputs.
func FuzzUnpackVoiceFrame(f *testing.F) {
	// Seed corpus with valid and invalid packets
	f.Add([]byte{})
	f.Add([]byte{voice.VoiceFrameMagic0, voice.VoiceFrameMagic1, 0x00, 0x00, 0x00, 0x00, 0x01, 0x00, 0x04, 'p', 'c', 'm', '1'})
	f.Add(voice.PackVoiceFrame(42, voice.VoiceCodecADPCM, []byte("primary_audio"), []byte("redundant_fec")))
	f.Add(make([]byte, 1024))

	f.Fuzz(func(t *testing.T, data []byte) {
		frame, ok := voice.UnpackVoiceFrame(data)
		if frame == nil {
			t.Fatalf("UnpackVoiceFrame must never return nil frame")
		}

		if ok {
			_ = frame.Codec()
			// Verify roundtrip if validly formatted
			packed := voice.PackVoiceFrame(frame.Seq, frame.Flags, frame.Primary, frame.FECPayload)
			reparsed, repOk := voice.UnpackVoiceFrame(packed)
			if !repOk {
				t.Fatalf("Repacked frame failed to unpack")
			}
			if !bytes.Equal(reparsed.Primary, frame.Primary) {
				t.Fatalf("Primary audio mismatch after repack")
			}
		}
	})
}
