package padding_test

import (
	"bytes"
	"testing"

	"nostr_bbs/pkg/crypto/padding"
)

// FuzzUnpadPayload fuzzes the envelope unpadding logic with arbitrary random input
// to ensure it never panics, leaks memory or exceeds slice bounds.
func FuzzUnpadPayload(f *testing.F) {
	// Seed corpus with valid and edge cases
	seeds := [][]byte{
		{},
		{0x50, 0x00, 0x00, 0x00, 0x00},
		{0x50, 0x00, 0x00, 0x00, 0x04, 't', 'e', 's', 't'},
		[]byte("plain unpadded text"),
		make([]byte, 512),
	}
	for _, seed := range seeds {
		f.Add(seed)
	}

	// Also add a roundtrip seed
	valid, err := padding.PadPayload([]byte("hello fuzzing world"))
	if err == nil {
		f.Add(valid)
	}

	f.Fuzz(func(t *testing.T, data []byte) {
		// UnpadPayload must never panic
		unpadded, err := padding.UnpadPayload(data)
		if err == nil {
			if len(unpadded) > len(data) {
				t.Fatalf("Unpadded data larger than input: %d > %d", len(unpadded), len(data))
			}
		}

		// Also verify roundtrip for arbitrary payload
		if len(data) < 32768 {
			padded, err := padding.PadPayload(data)
			if err == nil {
				res, err := padding.UnpadPayload(padded)
				if err != nil {
					t.Fatalf("Failed to unpad validly padded payload: %v", err)
				}
				if !bytes.Equal(res, data) {
					t.Fatalf("Roundtrip payload mismatch: got %v, want %v", res, data)
				}
			}
		}
	})
}
