package updater

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"crypto/sha3"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestChunkCreationAndEventParsing(t *testing.T) {
	data := []byte("Hello Nostr GoldED chunked world! This payload will be sliced into multiple pieces.")
	h256 := sha256.Sum256(data)
	artSHA := hex.EncodeToString(h256[:])

	chunks, err := CreateChunksFromBytes(data, 16, artSHA)
	if err != nil {
		t.Fatalf("CreateChunksFromBytes failed: %v", err)
	}

	if len(chunks) < 2 {
		t.Fatalf("expected multiple chunks, got %d", len(chunks))
	}

	for _, c := range chunks {
		kind, content, tags, err := ChunkToNostrEvent(c)
		if err != nil {
			t.Fatalf("ChunkToNostrEvent failed for chunk %d: %v", c.ChunkIndex, err)
		}
		if kind != ChunkNostrKind {
			t.Fatalf("expected kind %d, got %d", ChunkNostrKind, kind)
		}
		if len(tags) < 4 {
			t.Fatalf("expected at least 4 tags, got %d", len(tags))
		}

		parsed, err := ParseChunkFromNostrEvent(content)
		if err != nil {
			t.Fatalf("ParseChunkFromNostrEvent failed: %v", err)
		}
		if parsed.ChunkIndex != c.ChunkIndex || parsed.ChunkSHA256 != c.ChunkSHA256 {
			t.Fatalf("parsed chunk mismatch: expected %d/%s, got %d/%s", c.ChunkIndex, c.ChunkSHA256, parsed.ChunkIndex, parsed.ChunkSHA256)
		}
	}
}

func TestDownloadArtifactViaNostrChunks(t *testing.T) {
	testDir := t.TempDir()
	destFile := filepath.Join(testDir, "test_binary")

	data := make([]byte, 100*1024) // 100 KB test payload
	for i := range data {
		data[i] = byte((i * 7) % 256)
	}

	h256 := sha256.Sum256(data)
	h512 := sha3.Sum512(data)
	sha256Hex := hex.EncodeToString(h256[:])
	sha512Hex := hex.EncodeToString(h512[:])

	chunks, err := CreateChunksFromBytes(data, 32*1024, sha256Hex)
	if err != nil {
		t.Fatalf("CreateChunksFromBytes failed: %v", err)
	}

	art := &ArtifactDescriptor{
		Platform:        "darwin-arm64",
		FileName:        "test_binary",
		Size:            int64(len(data)),
		SHA256:          sha256Hex,
		SHA3_512:        sha512Hex,
		NostrChunkCount: len(chunks),
		NostrChunkSize:  32 * 1024,
	}

	chunkFetcher := func(idx int) (*ChunkPayload, error) {
		if idx < 0 || idx >= len(chunks) {
			return nil, fmt.Errorf("chunk index out of bounds: %d", idx)
		}
		return chunks[idx], nil
	}

	var progressReports int
	onProgress := func(done, total int64) {
		progressReports++
	}

	ctx := context.Background()
	err = DownloadArtifactToFile(ctx, art, destFile, chunkFetcher, onProgress)
	if err != nil {
		t.Fatalf("DownloadArtifactToFile failed: %v", err)
	}

	if progressReports == 0 {
		t.Fatal("expected progress reports during chunk download")
	}

	downloadedBytes, err := os.ReadFile(destFile)
	if err != nil {
		t.Fatalf("failed to read downloaded file: %v", err)
	}

	if !bytes.Equal(downloadedBytes, data) {
		t.Fatal("downloaded bytes do not match original payload")
	}

	// Tampered chunk test: modify chunk 0 hash and verify it fails
	corruptedChunks := make([]*ChunkPayload, len(chunks))
	copy(corruptedChunks, chunks)
	corruptedChunks[0] = &ChunkPayload{
		ArtifactSHA256: chunks[0].ArtifactSHA256,
		ChunkIndex:     chunks[0].ChunkIndex,
		TotalChunks:    chunks[0].TotalChunks,
		ChunkSHA256:    "badhash000000000000000000000000000000000000000000000000000000000",
		DataB64:        chunks[0].DataB64,
	}

	badDest := filepath.Join(testDir, "bad_binary")
	err = DownloadArtifactToFile(ctx, art, badDest, func(idx int) (*ChunkPayload, error) {
		return corruptedChunks[idx], nil
	}, nil)

	if err == nil {
		t.Fatal("expected error on tampered chunk hash, got nil")
	}
}

func TestDownloadArtifactViaHTTPMirrorWithFallback(t *testing.T) {
	testDir := t.TempDir()
	destFile := filepath.Join(testDir, "http_binary")

	data := []byte("HTTP mirror streaming download test payload with dual hash verification!")
	h256 := sha256.Sum256(data)
	h512 := sha3.Sum512(data)
	sha256Hex := hex.EncodeToString(h256[:])
	sha512Hex := hex.EncodeToString(h512[:])

	// Mock HTTP server
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/octet-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(data)
	}))
	defer server.Close()

	art := &ArtifactDescriptor{
		Platform: "linux-amd64",
		FileName: "http_binary",
		Size:     int64(len(data)),
		SHA256:   sha256Hex,
		SHA3_512: sha512Hex,
		URLs:     []string{"http://bad-mirror-url.invalid/notfound", server.URL},
	}

	ctx := context.Background()
	err := DownloadArtifactToFile(ctx, art, destFile, nil, nil)
	if err != nil {
		t.Fatalf("DownloadArtifactToFile via HTTP mirror failed: %v", err)
	}

	downloaded, err := os.ReadFile(destFile)
	if err != nil {
		t.Fatalf("failed to read destFile: %v", err)
	}
	if !bytes.Equal(downloaded, data) {
		t.Fatal("downloaded bytes mismatch")
	}
}

func TestDownloadArtifactGzipCompressed(t *testing.T) {
	testDir := t.TempDir()
	destFile := filepath.Join(testDir, "gzip_binary")

	raw := []byte("Repeated uncompressed data string that compresses well! " +
		"Repeated uncompressed data string that compresses well! " +
		"Repeated uncompressed data string that compresses well!")

	h256 := sha256.Sum256(raw)
	h512 := sha3.Sum512(raw)

	var gzBuf bytes.Buffer
	gw := gzip.NewWriter(&gzBuf)
	_, _ = gw.Write(raw)
	_ = gw.Close()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(gzBuf.Bytes())
	}))
	defer server.Close()

	art := &ArtifactDescriptor{
		Platform:       "windows-amd64",
		FileName:       "gzip_binary",
		Size:           int64(len(raw)),
		SHA256:         hex.EncodeToString(h256[:]),
		SHA3_512:       hex.EncodeToString(h512[:]),
		GzipCompressed: true,
		CompressedSize: int64(gzBuf.Len()),
		URLs:           []string{server.URL},
	}

	ctx := context.Background()
	err := DownloadArtifactToFile(ctx, art, destFile, nil, nil)
	if err != nil {
		t.Fatalf("failed to download gzip compressed artifact: %v", err)
	}

	downloaded, _ := os.ReadFile(destFile)
	if !bytes.Equal(downloaded, raw) {
		t.Fatal("uncompressed downloaded data does not match original")
	}
}

func TestDownloadArtifactSkipsBlossomWhenURLsEmptyAndChunksPresent(t *testing.T) {
	httpCalls := 0
	blossomSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		httpCalls++
		w.WriteHeader(http.StatusNotFound)
	}))
	defer blossomSrv.Close()

	origMirrors := DefaultBlossomMirrors
	DefaultBlossomMirrors = []string{blossomSrv.URL}
	defer func() { DefaultBlossomMirrors = origMirrors }()

	data := []byte("nostr-first-chunk-payload-without-blossom-urls")
	h256 := sha256.Sum256(data)
	h512 := sha3.Sum512(data)
	sha256Hex := hex.EncodeToString(h256[:])
	sha512Hex := hex.EncodeToString(h512[:])

	chunks, err := CreateChunksFromBytes(data, 16, sha256Hex)
	if err != nil {
		t.Fatalf("CreateChunksFromBytes failed: %v", err)
	}

	art := &ArtifactDescriptor{
		Platform:        "android-universal",
		FileName:        "nostr_golded.apk",
		Size:            int64(len(data)),
		SHA256:          sha256Hex,
		SHA3_512:        sha512Hex,
		NostrChunkCount: len(chunks),
		NostrChunkSize:  16,
	}

	destFile := filepath.Join(t.TempDir(), "nostr_golded.apk")
	err = DownloadArtifactToFile(context.Background(), art, destFile, func(idx int) (*ChunkPayload, error) {
		return chunks[idx], nil
	}, nil)
	if err != nil {
		t.Fatalf("DownloadArtifactToFile failed: %v", err)
	}
	if httpCalls != 0 {
		t.Fatalf("expected 0 Blossom HTTP calls when URLs is empty and Nostr chunks succeed, got %d", httpCalls)
	}
}

func TestDownloadArtifact_StallWatchdogFailsFastAndSlowActiveStreamSucceeds(t *testing.T) {
	data := bytes.Repeat([]byte("VOQ-ACTIVE-STREAM-DATA-"), 2048) // ~46 KiB
	h256 := sha256.Sum256(data)
	h512 := sha3.Sum512(data)

	// 1. Stalled mirror: sends first 4 KiB then hangs indefinitely; must fail at ~150ms watchdog and fall over to healthy mirror.
	stalledSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", fmt.Sprintf("%d", len(data)))
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(data[:4096])
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		<-r.Context().Done()
	}))
	defer stalledSrv.Close()

	// 2. Slow active mirror: streams small slices every 40ms for ~320ms total (> 2x watchdog timeout of 150ms).
	slowActiveSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", fmt.Sprintf("%d", len(data)))
		w.WriteHeader(http.StatusOK)
		flusher, _ := w.(http.Flusher)
		chunk := len(data) / 8
		for off := 0; off < len(data); off += chunk {
			end := off + chunk
			if end > len(data) {
				end = len(data)
			}
			_, _ = w.Write(data[off:end])
			if flusher != nil {
				flusher.Flush()
			}
			time.Sleep(40 * time.Millisecond)
		}
	}))
	defer slowActiveSrv.Close()

	art := &ArtifactDescriptor{
		Platform: "linux-amd64",
		FileName: "voq_linux_amd64",
		Size:     int64(len(data)),
		SHA256:   hex.EncodeToString(h256[:]),
		SHA3_512: hex.EncodeToString(h512[:]),
		URLs:     []string{stalledSrv.URL, slowActiveSrv.URL},
	}

	dest := filepath.Join(t.TempDir(), "voq_linux_amd64")
	start := time.Now()
	err := DownloadArtifactToFileWithOptions(context.Background(), art, dest, nil, DownloadOptions{
		MirrorStallTimeout: 150 * time.Millisecond,
		MirrorMaxDuration:  5 * time.Second,
	}, nil, nil)
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("expected stalled mirror to fail over to slow active mirror, got error: %v", err)
	}
	if elapsed > 3*time.Second {
		t.Fatalf("stalled mirror took too long to fail over: %v", elapsed)
	}
	got, err := os.ReadFile(dest)
	if err != nil || !bytes.Equal(got, data) {
		t.Fatalf("downloaded bytes mismatch after stall failover (err=%v)", err)
	}
}

func TestDownloadArtifact_RawUncompressedMirrorWhenManifestGzippedAndOversizedRejected(t *testing.T) {
	// Highly compressible binary where gzip CompressedSize << raw uncompressed Size (mirrors GitHub Releases raw desktop binary).
	raw := bytes.Repeat([]byte("VOQ-DESKTOP-ELF-PAYLOAD-0123456789-"), 1500) // ~52.5 KiB
	var gzBuf bytes.Buffer
	gw := gzip.NewWriter(&gzBuf)
	_, _ = gw.Write(raw)
	_ = gw.Close()
	if gzBuf.Len() >= len(raw)/2 {
		t.Fatalf("expected compressed size (%d) << raw size (%d)", gzBuf.Len(), len(raw))
	}

	h256 := sha256.Sum256(raw)
	h512 := sha3.Sum512(raw)

	rawMirror := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", fmt.Sprintf("%d", len(raw)))
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(raw)
	}))
	defer rawMirror.Close()

	art := &ArtifactDescriptor{
		Platform:       "darwin-arm64",
		FileName:       "voq_darwin_arm64",
		Size:           int64(len(raw)),
		SHA256:         hex.EncodeToString(h256[:]),
		SHA3_512:       hex.EncodeToString(h512[:]),
		GzipCompressed: true,
		CompressedSize: int64(gzBuf.Len()),
		URLs:           []string{rawMirror.URL},
	}

	dest := filepath.Join(t.TempDir(), "voq_darwin_arm64")
	if err := DownloadArtifactToFile(context.Background(), art, dest, nil, nil); err != nil {
		t.Fatalf("expected raw uncompressed HTTP mirror to succeed when manifest has GzipCompressed=true, got: %v", err)
	}
	got, err := os.ReadFile(dest)
	if err != nil || !bytes.Equal(got, raw) {
		t.Fatalf("raw mirror bytes mismatch (err=%v)", err)
	}

	// Oversized raw payload (1 byte larger than signed Size) MUST be rejected.
	oversizedRaw := append(append([]byte{}, raw...), byte('X'))
	oversizedRawSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(oversizedRaw)
	}))
	defer oversizedRawSrv.Close()

	// Oversized gzipped payload (larger than signed CompressedSize) MUST be rejected.
	oversizedGz := append(append([]byte{}, gzBuf.Bytes()...), bytes.Repeat([]byte{0x00}, 2048)...)
	oversizedGzSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(oversizedGz)
	}))
	defer oversizedGzSrv.Close()

	origMirrors := DefaultBlossomMirrors
	DefaultBlossomMirrors = nil
	defer func() { DefaultBlossomMirrors = origMirrors }()

	for _, tc := range []struct {
		name string
		url  string
	}{
		{"oversized_raw", oversizedRawSrv.URL},
		{"oversized_gzip", oversizedGzSrv.URL},
	} {
		badArt := *art
		badArt.URLs = []string{tc.url}
		badDest := filepath.Join(t.TempDir(), tc.name)
		if err := DownloadArtifactToFile(context.Background(), &badArt, badDest, nil, nil); err == nil {
			t.Fatalf("expected %s mirror to be rejected", tc.name)
		}
		if _, statErr := os.Stat(badDest); !os.IsNotExist(statErr) {
			t.Fatalf("expected no retained file for rejected %s mirror", tc.name)
		}
	}
}


