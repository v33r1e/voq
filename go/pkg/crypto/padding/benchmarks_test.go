package padding_test

import (
	"testing"

	"nostr_bbs/pkg/crypto/padding"
)

// BenchmarkPaddingPackUnpack measures throughput and memory allocations of envelope padding
func BenchmarkPaddingPackUnpack(b *testing.B) {
	msg := []byte("Standard encrypted P2P chat message with some meaningful content inside")

	b.ResetTimer()
	b.ReportAllocs()

	for i := 0; i < b.N; i++ {
		padded, err := padding.PadPayload(msg)
		if err != nil {
			b.Fatalf("PadPayload failed: %v", err)
		}
		_, err = padding.UnpadPayload(padded)
		if err != nil {
			b.Fatalf("UnpadPayload failed: %v", err)
		}
	}
}
