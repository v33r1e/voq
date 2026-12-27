package voice

import (
	"testing"
)

func TestFECPackingAndUnpacking(t *testing.T) {
	primary := []byte{0x02, 0x10, 0x20, 0x30, 0x40, 0x50}
	fec := []byte{0x02, 0x01, 0x02, 0x03}
	seq := uint32(1042)
	flags := byte(0x00)

	// 1. Pack with FEC
	packed := PackVoiceFrame(seq, flags, primary, fec)
	if len(packed) == 0 {
		t.Fatalf("Packed data is empty")
	}

	frame, isFEC := UnpackVoiceFrame(packed)
	if !isFEC {
		t.Fatalf("Expected UnpackVoiceFrame to recognize FEC header")
	}
	if frame.Seq != seq {
		t.Fatalf("Expected Seq=%d, got %d", seq, frame.Seq)
	}
	if len(frame.Primary) != len(primary) {
		t.Fatalf("Expected Primary length %d, got %d", len(primary), len(frame.Primary))
	}
	if len(frame.FECPayload) != len(fec) {
		t.Fatalf("Expected FEC length %d, got %d", len(fec), len(frame.FECPayload))
	}

	// 2. Pack without FEC
	packedNoFEC := PackVoiceFrame(seq+1, flags, primary, nil)
	frameNoFEC, isFEC2 := UnpackVoiceFrame(packedNoFEC)
	if !isFEC2 {
		t.Fatalf("Expected header recognition without FEC")
	}
	if frameNoFEC.Seq != seq+1 {
		t.Fatalf("Expected Seq=%d, got %d", seq+1, frameNoFEC.Seq)
	}
	if len(frameNoFEC.FECPayload) != 0 {
		t.Fatalf("Expected empty FEC payload, got %d bytes", len(frameNoFEC.FECPayload))
	}

	// 3. Legacy Raw Fallback
	legacyData := []byte{0x02, 0xAA, 0xBB, 0xCC}
	legacyFrame, isFEC3 := UnpackVoiceFrame(legacyData)
	if isFEC3 {
		t.Fatalf("Legacy data should not be recognized as FEC frame")
	}
	if len(legacyFrame.Primary) != len(legacyData) {
		t.Fatalf("Expected raw legacy payload preserved")
	}
}

func TestPacketDeduplicator(t *testing.T) {
	dedup := NewPacketDeduplicator()

	// Initial packet
	if dedup.IsDuplicate(100) {
		t.Fatalf("Packet 100 should not be duplicate")
	}
	// Exact duplicate (from secondary relay)
	if !dedup.IsDuplicate(100) {
		t.Fatalf("Packet 100 duplicate should be detected")
	}

	// In-order packet
	if dedup.IsDuplicate(101) {
		t.Fatalf("Packet 101 should not be duplicate")
	}

	// Out-of-order previous packet (arrives late from relay B)
	if dedup.IsDuplicate(99) {
		t.Fatalf("Packet 99 should not be duplicate on first arrival")
	}
	if !dedup.IsDuplicate(99) {
		t.Fatalf("Packet 99 duplicate should be detected")
	}

	// Forward jump
	if dedup.IsDuplicate(120) {
		t.Fatalf("Packet 120 should not be duplicate")
	}
	if dedup.IsDuplicate(110) {
		t.Fatalf("Packet 110 should not be duplicate")
	}
	if !dedup.IsDuplicate(110) {
		t.Fatalf("Packet 110 duplicate should be detected")
	}
}

func TestMultiCodecInBandSignaling(t *testing.T) {
	// 1. Test ADPCM frame flags
	adpcmPayload := []byte{0x02, 0x00, 0x00, 0x00, 0x55, 0x55}
	packedADPCM := PackVoiceFrame(1, VoiceCodecADPCM|VoiceFlagSilence, adpcmPayload, nil)
	frameADPCM, ok := UnpackVoiceFrame(packedADPCM)
	if !ok {
		t.Fatalf("failed to unpack ADPCM frame")
	}
	if frameADPCM.Codec() != VoiceCodecADPCM {
		t.Fatalf("expected VoiceCodecADPCM, got 0x%02X", frameADPCM.Codec())
	}
	if frameADPCM.Flags&VoiceFlagSilence == 0 {
		t.Fatalf("expected VoiceFlagSilence preserved")
	}

	// 2. Test Codec2 frame flags
	c2Payload := []byte{0x12, 0x34, 0x56, 0x78, 0x9A, 0xBC} // 6 bytes = 40ms Codec2 1200
	packedC2 := PackVoiceFrame(2, VoiceCodecCodec2_1200, c2Payload, nil)
	frameC2, ok := UnpackVoiceFrame(packedC2)
	if !ok {
		t.Fatalf("failed to unpack Codec2 frame")
	}
	if frameC2.Codec() != VoiceCodecCodec2_1200 {
		t.Fatalf("expected VoiceCodecCodec2_1200 (0x10), got 0x%02X", frameC2.Codec())
	}

	// 3. Roundtrip decode with DecodeVoicePayload
	pcmOut := DecodeVoicePayload(frameC2.Primary, frameC2.Codec(), nil)
	// 6 bytes Codec2 1200 = 1 frame = 320 samples @ 8kHz -> 640 samples @ 16kHz = 1280 bytes!
	if len(pcmOut) != 1280 {
		t.Fatalf("expected 1280 bytes decoded PCM @ 16kHz, got %d", len(pcmOut))
	}
}

