package padding

import (
	"bytes"
	"crypto/rand"
	"testing"
)

func TestTargetBucketSize(t *testing.T) {
	tests := []struct {
		payloadLen int
		wantBucket int
	}{
		{0, 512},
		{10, 512},
		{507, 512}, // 507 + 5 = 512
		{508, 1024}, // 508 + 5 = 513 -> 1024
		{1019, 1024},
		{1020, 2048},
		{2043, 2048},
		{2044, 4096},
		{4091, 4096},
		{4092, 8192},
		{8187, 8192},
		{8188, 16384},
		{16379, 16384},
		{16380, 18432}, // 16380 + 5 = 16385 -> 18432 (step 2048)
		{24570, 24576},
		{32760, 32768},
		{32764, 34816}, // 32764 + 5 = 32769 -> 34816
		{65531, 65536},
		{65532, 65536 + LargeBucketStep},
	}

	for _, tt := range tests {
		got := TargetBucketSize(tt.payloadLen)
		if got != tt.wantBucket {
			t.Errorf("TargetBucketSize(%d) = %d; want %d", tt.payloadLen, got, tt.wantBucket)
		}
	}
}

func TestPadAndUnpad(t *testing.T) {
	testSizes := []int{0, 1, 10, 100, 507, 508, 1000, 2000, 4000, 8000, 16000, 32000, 65000, 70000}

	for _, sz := range testSizes {
		data := make([]byte, sz)
		if sz > 0 {
			_, _ = rand.Read(data)
		}

		padded, err := PadPayload(data)
		if err != nil {
			t.Fatalf("PadPayload failed for size %d: %v", sz, err)
		}

		expectedSize := TargetBucketSize(sz)
		if len(padded) != expectedSize {
			t.Errorf("len(padded) = %d; want %d for payload size %d", len(padded), expectedSize, sz)
		}

		if !IsPadded(padded) {
			t.Errorf("IsPadded(padded) = false for size %d", sz)
		}

		unpadded, err := UnpadPayload(padded)
		if err != nil {
			t.Fatalf("UnpadPayload failed for size %d: %v", sz, err)
		}

		if !bytes.Equal(unpadded, data) {
			t.Fatalf("Unpadded data mismatch for size %d", sz)
		}

		strictUnpadded, err := UnpadPayloadStrict(padded)
		if err != nil {
			t.Fatalf("UnpadPayloadStrict failed for size %d: %v", sz, err)
		}
		if !bytes.Equal(strictUnpadded, data) {
			t.Fatalf("Strict unpadded data mismatch for size %d", sz)
		}
	}
}

func TestLegacyUnpaddedFallback(t *testing.T) {
	legacy := []byte("{\"type\":\"chat\",\"text\":\"hello world without padding!\"}")

	// Should not be recognized as padded
	if IsPadded(legacy) {
		t.Errorf("IsPadded should be false for legacy JSON")
	}

	// UnpadPayload should return legacy data as-is without error
	got, err := UnpadPayload(legacy)
	if err != nil {
		t.Fatalf("UnpadPayload on legacy data returned error: %v", err)
	}
	if !bytes.Equal(got, legacy) {
		t.Fatalf("UnpadPayload corrupted legacy data: got %q, want %q", string(got), string(legacy))
	}

	// UnpadPayloadStrict should report error
	_, err = UnpadPayloadStrict(legacy)
	if err == nil {
		t.Fatalf("UnpadPayloadStrict should return error for legacy unpadded data")
	}
}

func TestCorruptedPaddingEnvelope(t *testing.T) {
	// 1. Buffer too short
	short := []byte{PaddingMagicByte, 0x00, 0x00}
	if IsPadded(short) {
		t.Errorf("IsPadded should be false for short buffer")
	}
	res, _ := UnpadPayload(short)
	if !bytes.Equal(res, short) {
		t.Errorf("UnpadPayload should return short buffer unchanged")
	}

	// 2. Length field claims more bytes than buffer contains
	corrupted := []byte{PaddingMagicByte, 0x00, 0x01, 0x00, 0x00, 0x01, 0x02} // claims 65536 bytes
	if IsPadded(corrupted) {
		t.Errorf("IsPadded should be false for corrupted length")
	}
	res, _ = UnpadPayload(corrupted)
	if !bytes.Equal(res, corrupted) {
		t.Errorf("UnpadPayload should return corrupted buffer unchanged")
	}
}
