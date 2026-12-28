package media

import (
	"bytes"
	"encoding/base64"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"nostr_bbs/pkg/models"
)

func TestRelayMediaRoundTripAndBoundaries(t *testing.T) {
	sizes := []struct {
		name string
		size int64
	}{
		{"1B", 1},
		{"32KiB_minus_1", RelayMediaChunkSize - 1},
		{"exact_32KiB", RelayMediaChunkSize},
		{"32KiB_plus_1", RelayMediaChunkSize + 1},
		{"1MiB", 1024 * 1024},
	}

	for _, tc := range sizes {
		t.Run(tc.name, func(t *testing.T) {
			tmpDir := t.TempDir()
			srcPath := filepath.Join(tmpDir, "video.mp4")
			plain := make([]byte, tc.size)
			for i := range plain {
				plain[i] = byte((i*31 + 17) % 251)
			}
			if err := os.WriteFile(srcPath, plain, 0600); err != nil {
				t.Fatalf("write src: %v", err)
			}

			ref, events, err := EncryptFileToRelayMediaChunks(srcPath, "video.mp4", []string{"wss://relay.example.com"})
			if err != nil {
				t.Fatalf("EncryptFileToRelayMediaChunks(%d) failed: %v", tc.size, err)
			}
			if !IsNostrMediaURL(ref.URL) || !IsAnyEncryptedMediaURL(ref.URL) {
				t.Fatalf("expected IsNostrMediaURL true for %q", ref.URL)
			}
			if len(events) != ref.TotalChunks {
				t.Fatalf("expected %d events, got %d", ref.TotalChunks, len(events))
			}

			// Verify NIP-40 expiration tag present and events fit under 64 KiB
			for i, ev := range events {
				if ev.Kind != RelayMediaChunkKind {
					t.Fatalf("chunk %d kind=%d, want %d", i, ev.Kind, RelayMediaChunkKind)
				}
				if len(ev.Content) > 60*1024 {
					t.Fatalf("chunk %d content too large: %d bytes", i, len(ev.Content))
				}
				hasExp := false
				for _, tag := range ev.Tags {
					if len(tag) >= 2 && tag[0] == "expiration" && tag[1] != "" {
						hasExp = true
					}
				}
				if !hasExp {
					t.Fatalf("chunk %d missing NIP-40 expiration tag", i)
				}
			}

			parsed, err := ParseNostrMediaURL(ref.URL)
			if err != nil {
				t.Fatalf("ParseNostrMediaURL failed: %v", err)
			}
			if parsed.OriginalX != ref.OriginalX || parsed.Size != tc.size || parsed.TotalChunks != len(events) {
				t.Fatalf("parsed ref mismatch: %+v vs %+v", parsed, ref)
			}

			chunkMap := make(map[int]*models.Event, len(events))
			for i, ev := range events {
				chunkMap[i] = ev
			}
			outPath, err := AssembleAndDecryptRelayMediaToFile(parsed, chunkMap, tmpDir)
			if err != nil {
				t.Fatalf("AssembleAndDecryptRelayMediaToFile failed: %v", err)
			}
			defer os.Remove(outPath)

			got, err := os.ReadFile(outPath)
			if err != nil {
				t.Fatalf("read decrypted: %v", err)
			}
			if !bytes.Equal(got, plain) {
				t.Fatalf("decrypted content mismatch for size %d", tc.size)
			}
		})
	}
}

func TestRelayMediaRejectsOver50MiB(t *testing.T) {
	tmpDir := t.TempDir()
	overPath := filepath.Join(tmpDir, "huge.mp4")
	f, err := os.Create(overPath)
	if err != nil {
		t.Fatalf("create huge: %v", err)
	}
	if err := f.Truncate(MaxRelayMediaBytes + 1); err != nil {
		f.Close()
		t.Fatalf("truncate: %v", err)
	}
	f.Close()

	_, _, err = EncryptFileToRelayMediaChunks(overPath, "huge.mp4", nil)
	if !errors.Is(err, ErrRelayMediaSizeLimitExceeded) {
		t.Fatalf("expected ErrRelayMediaSizeLimitExceeded for 50 MiB + 1 B, got: %v", err)
	}
	if !IsPermanentUploadError(err) {
		t.Fatalf("expected ErrRelayMediaSizeLimitExceeded to be classified as permanent")
	}
}

func TestRelayMediaRejectsTamperingAndSecurityAttacks(t *testing.T) {
	tmpDir := t.TempDir()
	srcPath := filepath.Join(tmpDir, "secret.mp4")
	plain := bytes.Repeat([]byte("VOQ-RELAY-SECRET-"), 5000) // ~85 KiB (3 chunks)
	if err := os.WriteFile(srcPath, plain, 0600); err != nil {
		t.Fatalf("write src: %v", err)
	}

	ref, events, err := EncryptFileToRelayMediaChunks(srcPath, "secret.mp4", nil)
	if err != nil {
		t.Fatalf("encrypt: %v", err)
	}
	if len(events) < 3 {
		t.Fatalf("expected >= 3 chunks, got %d", len(events))
	}

	makeMap := func() map[int]*models.Event {
		m := make(map[int]*models.Event, len(events))
		for i, ev := range events {
			cp := *ev
			m[i] = &cp
		}
		return m
	}

	// 1. Chunk swap (reorder chunk 0 and chunk 1)
	swapped := makeMap()
	swapped[0], swapped[1] = swapped[1], swapped[0]
	if _, err := AssembleAndDecryptRelayMediaToFile(ref, swapped, tmpDir); err == nil {
		t.Fatal("expected swapped chunks to fail GCM AAD authentication")
	}

	// 2. Duplicate chunk (chunk 0 used as chunk 1)
	dup := makeMap()
	dup[1] = dup[0]
	if _, err := AssembleAndDecryptRelayMediaToFile(ref, dup, tmpDir); err == nil {
		t.Fatal("expected duplicated chunk to fail GCM AAD authentication")
	}

	// 3. Truncated stream (missing final chunk)
	trunc := makeMap()
	delete(trunc, len(events)-1)
	if _, err := AssembleAndDecryptRelayMediaToFile(ref, trunc, tmpDir); err == nil {
		t.Fatal("expected truncated chunk map to fail")
	}

	// 4. Tampered origSize in ref
	badSizeRef := *ref
	badSizeRef.Size = ref.Size - 1
	if _, err := AssembleAndDecryptRelayMediaToFile(&badSizeRef, makeMap(), tmpDir); err == nil {
		t.Fatal("expected tampered origSize to fail final-chunk AAD")
	}

	// 5. Corrupted GCM tag in chunk 0
	corrupt := makeMap()
	rawCT, _ := base64.StdEncoding.DecodeString(corrupt[0].Content)
	rawCT[len(rawCT)-1] ^= 0xFF
	corrupt[0].Content = base64.StdEncoding.EncodeToString(rawCT)
	if _, err := AssembleAndDecryptRelayMediaToFile(ref, corrupt, tmpDir); err == nil {
		t.Fatal("expected corrupted GCM tag / invalid signature to fail")
	}

	// 6. Wrong ephemeral pubkey in ref
	wrongPKRef := *ref
	wrongPKRef.PubKeyHex = strings.Repeat("a", 64)
	if _, err := AssembleAndDecryptRelayMediaToFile(&wrongPKRef, makeMap(), tmpDir); err == nil {
		t.Fatal("expected wrong ephemeral pubkey to fail")
	}

	// 7. Invalid SHA-256 in ref
	badSHARef := *ref
	badSHARef.OriginalX = strings.Repeat("0", 64)
	if _, err := AssembleAndDecryptRelayMediaToFile(&badSHARef, makeMap(), tmpDir); err == nil {
		t.Fatal("expected mismatched SHA-256 to fail")
	}

	// 8. Verify no leaked temp files in tmpDir
	entries, _ := os.ReadDir(tmpDir)
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".voq-media-dec-") {
			t.Fatalf("leaked temp file after failed decrypt: %s", e.Name())
		}
	}
}

func TestParseNostrMediaURL_RejectsOver50MiB(t *testing.T) {
	overSize := MaxRelayMediaBytes + 1
	totalChunks := int((overSize + RelayMediaChunkSize - 1) / RelayMediaChunkSize)
	rawURL := ConstructNostrMediaURL(
		strings.Repeat("a", 32),
		strings.Repeat("b", 64),
		strings.Repeat("c", 64),
		strings.Repeat("d", 24),
		RelayMediaChunkSize,
		totalChunks,
		strings.Repeat("e", 64),
		"video/mp4",
		"huge.mp4",
		overSize,
		[]string{"wss://relay.example.com"},
	)
	if _, err := ParseNostrMediaURL(rawURL); !errors.Is(err, ErrRelayMediaSizeLimitExceeded) {
		t.Fatalf("expected ErrRelayMediaSizeLimitExceeded for >50 MiB nostr-media URL, got: %v", err)
	}
}
