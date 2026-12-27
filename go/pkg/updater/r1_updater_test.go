package updater

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"crypto/sha3"
	"encoding/base64"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"nostr_bbs/pkg/tor"
)

func gzipBytes(t *testing.T, raw []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	if _, err := gz.Write(raw); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestUpdater_DecompressionBombPoisonedChunkAndSecretModeFailClosed(t *testing.T) {
	if RequiredSignerQuorum != 1 {
		t.Fatalf("expected RequiredSignerQuorum == 1 (1-of-10 policy), got %d", RequiredSignerQuorum)
	}

	tmpDir := t.TempDir()

	// 1. Gzip decompression bomb on Nostr chunk path: compressed payload is tiny,
	// uncompressed output is 2 MiB while declared artifact.Size is 1 KiB -> MUST abort cleanly
	bombRaw := bytes.Repeat([]byte("A"), 2*1024*1024)
	bombGz := gzipBytes(t, bombRaw)
	h256 := sha256.Sum256(bombRaw[:1024])
	h512 := sha3.Sum512(bombRaw[:1024])
	artSHA := hex.EncodeToString(h256[:])

	chunks, err := CreateChunksFromBytes(bombGz, DefaultChunkSize, artSHA)
	if err != nil {
		t.Fatalf("CreateChunksFromBytes: %v", err)
	}

	artBomb := &ArtifactDescriptor{
		Platform:        "linux-amd64",
		FileName:        "voq_bomb",
		Size:            1024, // declared 1 KiB, bomb expands to 2 MiB!
		SHA256:          artSHA,
		SHA3_512:        hex.EncodeToString(h512[:]),
		GzipCompressed:  true,
		CompressedSize:  int64(len(bombGz)),
		NostrChunkCount: len(chunks),
		NostrChunkSize:  DefaultChunkSize,
	}
	bombDest := filepath.Join(tmpDir, "voq_bomb")
	err = DownloadArtifactToFileWithClient(context.Background(), artBomb, bombDest, nil, func(idx int) (*ChunkPayload, error) {
		return chunks[idx], nil
	}, nil)
	if err == nil {
		t.Fatal("expected gzip decompression bomb on Nostr path to be rejected")
	}
	if _, statErr := os.Stat(bombDest); !os.IsNotExist(statErr) {
		t.Fatal("install candidate must not remain after decompression overflow")
	}

	// 2. Poisoned Nostr chunk (wrong ArtifactSHA256) rejected immediately
	badChunk := &ChunkPayload{
		ArtifactSHA256: "deadbeef",
		ChunkIndex:     0,
		TotalChunks:    1,
		ChunkSHA256:    chunks[0].ChunkSHA256,
		DataB64:        chunks[0].DataB64,
	}
	err = DownloadArtifactToFileWithClient(context.Background(), artBomb, bombDest, nil, func(idx int) (*ChunkPayload, error) {
		return badChunk, nil
	}, nil)
	if err == nil {
		t.Fatal("expected poisoned chunk with mismatched ArtifactSHA256 to be rejected")
	}

	// 3. Legacy gzip manifest omitting CompressedSize (CompressedSize == 0) still succeeds for valid payload
	legitRaw := bytes.Repeat([]byte("VOQ-UPDATE-OK-"), 2000)
	legitGz := gzipBytes(t, legitRaw)
	lh256 := sha256.Sum256(legitRaw)
	lh512 := sha3.Sum512(legitRaw)
	legitSHA := hex.EncodeToString(lh256[:])
	legitChunks, err := CreateChunksFromBytes(legitGz, DefaultChunkSize, legitSHA)
	if err != nil {
		t.Fatalf("CreateChunksFromBytes(legit): %v", err)
	}
	legitArt := &ArtifactDescriptor{
		Platform:        "linux-amd64",
		FileName:        "voq_legit",
		Size:            int64(len(legitRaw)),
		SHA256:          legitSHA,
		SHA3_512:        hex.EncodeToString(lh512[:]),
		GzipCompressed:  true,
		CompressedSize:  0, // legacy manifest!
		NostrChunkCount: len(legitChunks),
		NostrChunkSize:  DefaultChunkSize,
	}
	legitDest := filepath.Join(tmpDir, "voq_legit")
	if err := DownloadArtifactToFileWithClient(context.Background(), legitArt, legitDest, nil, func(idx int) (*ChunkPayload, error) {
		return legitChunks[idx], nil
	}, nil); err != nil {
		t.Fatalf("expected legacy gzip manifest with CompressedSize==0 to succeed, got: %v", err)
	}

	// 4. Secret mode with unavailable Tor fails closed without clearnet HTTP download
	mirrorSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(legitRaw)
	}))
	defer mirrorSrv.Close()

	strictTor := &tor.TorManager{
		ProxyAddr:    "127.0.0.1:1",
		IsEnabled:    true,
		IsTorRunning: false,
	}
	strictTor.SetStrictTorOnly(true)
	secretArt := &ArtifactDescriptor{
		Platform: "linux-amd64",
		FileName: "voq_secret",
		Size:     int64(len(legitRaw)),
		SHA256:   legitSHA,
		SHA3_512: hex.EncodeToString(lh512[:]),
		URLs:     []string{"https://example.com/voq_secret"},
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := DownloadArtifactToFileWithClient(ctx, secretArt, filepath.Join(tmpDir, "voq_secret"), strictTor.GetUntrustedHTTPClient(2*time.Second), nil, nil); err == nil {
		t.Fatal("expected secret-mode update download to fail closed when Tor is unavailable")
	}

	// 5. Oversized chunk base64 rejected before decode
	hugeChunk := &ChunkPayload{
		ArtifactSHA256: legitSHA,
		ChunkIndex:     0,
		TotalChunks:    1,
		ChunkSHA256:    "00",
		DataB64:        base64.StdEncoding.EncodeToString(make([]byte, 200*1024)),
	}
	if err := DownloadArtifactToFileWithClient(context.Background(), legitArt, filepath.Join(tmpDir, "voq_huge_chunk"), nil, func(idx int) (*ChunkPayload, error) {
		return hugeChunk, nil
	}, nil); err == nil {
		t.Fatal("expected oversized Nostr chunk to be rejected")
	}
}
