package media

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"nostr_bbs/pkg/models"
	"nostr_bbs/pkg/tor"
)

type patternReader struct {
	remaining int64
	pos       int64
}

func (p *patternReader) Read(b []byte) (int, error) {
	if p.remaining <= 0 {
		return 0, io.EOF
	}
	n := int64(len(b))
	if n > p.remaining {
		n = p.remaining
	}
	for i := int64(0); i < n; i++ {
		b[i] = byte((p.pos + i) * 31 % 251)
	}
	p.pos += n
	p.remaining -= n
	return int(n), nil
}

func TestChunkedAEAD_RoundTripAndBlossomPadding(t *testing.T) {
	cases := []struct {
		name      string
		origSize  int64
		chunkSize int64
	}{
		{"small_single_chunk", 1234, MinChunkSize},
		{"exact_multiple_3_chunks", 3 * MinChunkSize, MinChunkSize},
		{"multi_chunk_with_remainder", 3*MinChunkSize + 777, MinChunkSize},
		{"default_chunk_size_multi", 2*DefaultChunkSize + 12345, 0},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			plain := make([]byte, tc.origSize)
			if _, err := io.ReadFull(&patternReader{remaining: tc.origSize}, plain); err != nil {
				t.Fatalf("pattern fill failed: %v", err)
			}
			wantSHA := sha256.Sum256(plain)
			wantSHAHex := hex.EncodeToString(wantSHA[:])

			var encBuf bytes.Buffer
			res, err := EncryptStreamChunkedAEAD(bytes.NewReader(plain), &encBuf, tc.origSize, tc.chunkSize)
			if err != nil {
				t.Fatalf("EncryptStreamChunkedAEAD failed: %v", err)
			}
			expectedCS := tc.chunkSize
			if expectedCS == 0 {
				expectedCS = DefaultChunkSize
			}
			if res.ChunkSize != expectedCS {
				t.Fatalf("ChunkSize = %d, want %d", res.ChunkSize, expectedCS)
			}
			if res.OrigSHA256 != wantSHAHex {
				t.Fatalf("OrigSHA256 = %s, want %s", res.OrigSHA256, wantSHAHex)
			}
			numChunks := (tc.origSize + expectedCS - 1) / expectedCS
			wantBlobSize := CalculatePaddedBlobSize(tc.origSize + numChunks*gcmTagSize)
			if res.BlobSize != wantBlobSize || int64(encBuf.Len()) != wantBlobSize {
				t.Fatalf("BlobSize = %d (buf=%d), want Blossom quantum bucket %d", res.BlobSize, encBuf.Len(), wantBlobSize)
			}

			var decBuf bytes.Buffer
			nDec, err := DecryptStreamChunkedAEAD(bytes.NewReader(encBuf.Bytes()), &decBuf, res.Key, res.Nonce, res.ChunkSize, tc.origSize, res.OrigSHA256)
			if err != nil {
				t.Fatalf("DecryptStreamChunkedAEAD failed: %v", err)
			}
			if nDec != tc.origSize {
				t.Fatalf("decrypted size = %d, want %d", nDec, tc.origSize)
			}
			if !bytes.Equal(decBuf.Bytes(), plain) {
				t.Fatal("decrypted plaintext does not match original byte-for-byte")
			}
		})
	}
}

func TestChunkedAEAD_RejectsTamperingAndInvalidParams(t *testing.T) {
	cs := MinChunkSize // 64 KiB
	origSize := 3*cs + 500
	plain := make([]byte, origSize)
	_, _ = io.ReadFull(&patternReader{remaining: origSize}, plain)

	var encBuf bytes.Buffer
	res, err := EncryptStreamChunkedAEAD(bytes.NewReader(plain), &encBuf, origSize, cs)
	if err != nil {
		t.Fatalf("EncryptStreamChunkedAEAD failed: %v", err)
	}
	ct := encBuf.Bytes()
	chunkEncLen := int(cs + gcmTagSize)

	// 1. Swapped chunks 0 and 1
	swapped := append([]byte(nil), ct...)
	copy(swapped[0:chunkEncLen], ct[chunkEncLen:2*chunkEncLen])
	copy(swapped[chunkEncLen:2*chunkEncLen], ct[0:chunkEncLen])
	if _, err := DecryptStreamChunkedAEAD(bytes.NewReader(swapped), io.Discard, res.Key, res.Nonce, cs, origSize, res.OrigSHA256); err == nil {
		t.Fatal("expected swapped chunks to fail authentication")
	}

	// 2. Duplicated chunk 0 into chunk 1
	duped := append([]byte(nil), ct...)
	copy(duped[chunkEncLen:2*chunkEncLen], ct[0:chunkEncLen])
	if _, err := DecryptStreamChunkedAEAD(bytes.NewReader(duped), io.Discard, res.Key, res.Nonce, cs, origSize, res.OrigSHA256); err == nil {
		t.Fatal("expected duplicated chunk to fail authentication")
	}

	// 3. Truncated stream (missing final chunk)
	truncated := ct[:2*chunkEncLen]
	if _, err := DecryptStreamChunkedAEAD(bytes.NewReader(truncated), io.Discard, res.Key, res.Nonce, cs, origSize, res.OrigSHA256); err == nil {
		t.Fatal("expected truncated stream to fail")
	}

	// 4. Size-tampered origSize (both smaller and larger)
	if _, err := DecryptStreamChunkedAEAD(bytes.NewReader(ct), io.Discard, res.Key, res.Nonce, cs, origSize-1, res.OrigSHA256); err == nil {
		t.Fatal("expected tampered origSize-1 to fail final chunk AAD")
	}
	if _, err := DecryptStreamChunkedAEAD(bytes.NewReader(ct), io.Discard, res.Key, res.Nonce, cs, origSize+1, res.OrigSHA256); err == nil {
		t.Fatal("expected tampered origSize+1 to fail final chunk AAD")
	}

	// 5. Trailing garbage after final chunk (1 byte and 5 MiB)
	with1Byte := append(append([]byte(nil), ct...), 0xFF)
	if _, err := DecryptStreamChunkedAEAD(bytes.NewReader(with1Byte), io.Discard, res.Key, res.Nonce, cs, origSize, res.OrigSHA256); err == nil {
		t.Fatal("expected 1 trailing garbage byte to fail")
	}
	withHugeTail := io.MultiReader(bytes.NewReader(ct), &patternReader{remaining: 5 * 1024 * 1024})
	if _, err := DecryptStreamChunkedAEAD(withHugeTail, io.Discard, res.Key, res.Nonce, cs, origSize, res.OrigSHA256); err == nil {
		t.Fatal("expected 5 MiB trailing garbage to fail")
	}

	// 6. Out-of-range chunk sizes rejected before allocation
	for _, badCS := range []int64{-1, 0, 4 * 1024, MinChunkSize - 1, MaxChunkSize + 1, 100 * 1024 * 1024} {
		if _, err := DecryptStreamChunkedAEAD(bytes.NewReader(ct), io.Discard, res.Key, res.Nonce, badCS, origSize, res.OrigSHA256); err == nil {
			t.Fatalf("expected out-of-range cs=%d to be rejected", badCS)
		}
		if badCS != 0 {
			if _, err := EncryptStreamChunkedAEAD(bytes.NewReader(plain), io.Discard, origSize, badCS); err == nil {
				t.Fatalf("expected encrypt with out-of-range cs=%d to be rejected", badCS)
			}
		}
	}

	// 7. Missing or mismatched SHA-256 rejected
	if _, err := DecryptStreamChunkedAEAD(bytes.NewReader(ct), io.Discard, res.Key, res.Nonce, cs, origSize, ""); err == nil {
		t.Fatal("expected missing x= SHA-256 to be rejected")
	}
	if _, err := DecryptStreamChunkedAEAD(bytes.NewReader(ct), io.Discard, res.Key, res.Nonce, cs, origSize, "0000000000000000000000000000000000000000000000000000000000000000"); err == nil {
		t.Fatal("expected mismatched x= SHA-256 to be rejected")
	}
}

func TestChunkedAEAD_StreamingBoundedMemory(t *testing.T) {
	// Stream 40 MiB through EncryptStreamChunkedAEAD -> pipe -> DecryptStreamChunkedAEAD
	// concurrently with 1 MiB chunks and verify heap stays strictly bounded (O(cs)).
	const totalSize int64 = 40 * 1024 * 1024
	const cs int64 = DefaultChunkSize

	pr, pw := io.Pipe()
	type encOut struct {
		res *ChunkedAEADEncryptResult
		err error
	}
	encCh := make(chan encOut, 1)

	// Precompute expected SHA in streaming fashion
	h := sha256.New()
	_, _ = io.Copy(h, &patternReader{remaining: totalSize})
	wantSHA := hex.EncodeToString(h.Sum(nil))

	// Encrypt into a temp file (file-backed O(1) RAM)
	tmpFile, err := osCreateTemp0600(t.TempDir(), ".voq-media-test-*")
	if err != nil {
		t.Fatalf("CreateTemp failed: %v", err)
	}
	defer tmpFile.Close()

	runtime.GC()
	var mBefore, mAfter runtime.MemStats
	runtime.ReadMemStats(&mBefore)

	go func() {
		res, e := EncryptStreamChunkedAEAD(&patternReader{remaining: totalSize}, pw, totalSize, cs)
		_ = pw.CloseWithError(e)
		encCh <- encOut{res: res, err: e}
	}()

	if _, err := io.Copy(tmpFile, pr); err != nil {
		t.Fatalf("pipe copy failed: %v", err)
	}
	eo := <-encCh
	if eo.err != nil {
		t.Fatalf("EncryptStreamChunkedAEAD failed: %v", eo.err)
	}
	if eo.res.OrigSHA256 != wantSHA {
		t.Fatalf("OrigSHA256 mismatch: got %s, want %s", eo.res.OrigSHA256, wantSHA)
	}

	if _, err := tmpFile.Seek(0, io.SeekStart); err != nil {
		t.Fatalf("Seek failed: %v", err)
	}
	nDec, err := DecryptStreamChunkedAEAD(tmpFile, io.Discard, eo.res.Key, eo.res.Nonce, cs, totalSize, eo.res.OrigSHA256)
	if err != nil {
		t.Fatalf("DecryptStreamChunkedAEAD failed: %v", err)
	}
	if nDec != totalSize {
		t.Fatalf("decrypted %d bytes, want %d", nDec, totalSize)
	}

	runtime.GC()
	runtime.ReadMemStats(&mAfter)
	// HeapInuse after streaming 40 MiB must be far below 40 MiB (proving no full-file buffering).
	if mAfter.HeapInuse > 25*1024*1024 {
		t.Fatalf("HeapInuse too high (%d bytes) for O(cs) streaming of 40 MiB", mAfter.HeapInuse)
	}
}

func TestMediaV2_URLParsingAndDetection(t *testing.T) {
	keyHex := strings.Repeat("11", 32)
	nonceHex := strings.Repeat("22", 12)
	shaHex := strings.Repeat("ab", 32)

	// 1. ConstructMediaURLV2 omits bare key= and nonce= so legacy v1.0.79 does not treat it as v1
	v2URL := ConstructMediaURLV2("https://blossom.example/blob", keyHex, nonceHex, DefaultChunkSize, shaHex, "video/mp4", "movie.mp4", 105*1024*1024)
	if !IsBlossomMediaURL(v2URL) {
		t.Fatalf("IsBlossomMediaURL returned false for valid v2 URL: %s", v2URL)
	}
	if strings.Contains(v2URL, "key=") || strings.Contains(v2URL, "nonce=") {
		t.Fatalf("v2 URL must not contain bare key= or nonce= (legacy v1 collision): %s", v2URL)
	}

	ref, err := ParseMediaURLWithFragment(v2URL)
	if err != nil {
		t.Fatalf("ParseMediaURLWithFragment failed on valid v2 URL: %v", err)
	}
	if ref.Version != MediaVersionV2 || ref.ChunkSize != DefaultChunkSize || ref.KeyHex != keyHex || ref.NonceHex != nonceHex || ref.OriginalX != shaHex || ref.Size != 105*1024*1024 {
		t.Fatalf("unexpected parsed v2 MediaRef: %+v", ref)
	}

	// 2. v1 URL detection & parsing still works unchanged
	v1URL := ConstructMediaURL("https://blossom.example/blob1", keyHex, nonceHex, shaHex, "image/png", "pic.png", 4096)
	if !IsBlossomMediaURL(v1URL) {
		t.Fatalf("IsBlossomMediaURL returned false for valid v1 URL: %s", v1URL)
	}
	refV1, err := ParseMediaURLWithFragment(v1URL)
	if err != nil {
		t.Fatalf("ParseMediaURLWithFragment failed on valid v1 URL: %v", err)
	}
	if refV1.Version != MediaVersionV1 {
		t.Fatalf("v1 URL parsed with Version=%d, want 1", refV1.Version)
	}

	// 3. Non-Blossom URLs return false
	if IsBlossomMediaURL("https://example.com/plain.mp4") {
		t.Fatal("expected plain URL to return false from IsBlossomMediaURL")
	}
	if IsBlossomMediaURL("https://example.com/file#foo=bar") {
		t.Fatal("expected unrelated fragment URL to return false from IsBlossomMediaURL")
	}

	// 4. Malformed v2 fragments are rejected strictly by ParseMediaURLWithFragment
	badURLs := []string{
		// cs too small
		fmt.Sprintf("https://blossom.example/b#v=2&k2=%s&n2=%s&cs=1024&x=%s&size=1024", keyHex, nonceHex, shaHex),
		// cs too large
		fmt.Sprintf("https://blossom.example/b#v=2&k2=%s&n2=%s&cs=%d&x=%s&size=1024", keyHex, nonceHex, MaxChunkSize+1, shaHex),
		// missing x=
		fmt.Sprintf("https://blossom.example/b#v=2&k2=%s&n2=%s&cs=%d&size=1024", keyHex, nonceHex, DefaultChunkSize),
		// invalid x= length
		fmt.Sprintf("https://blossom.example/b#v=2&k2=%s&n2=%s&cs=%d&x=deadbeef&size=1024", keyHex, nonceHex, DefaultChunkSize),
		// missing / zero size
		fmt.Sprintf("https://blossom.example/b#v=2&k2=%s&n2=%s&cs=%d&x=%s&size=0", keyHex, nonceHex, DefaultChunkSize, shaHex),
		// bad key length
		fmt.Sprintf("https://blossom.example/b#v=2&k2=abcd&n2=%s&cs=%d&x=%s&size=1024", nonceHex, DefaultChunkSize, shaHex),
		// bad nonce length
		fmt.Sprintf("https://blossom.example/b#v=2&k2=%s&n2=abcd&cs=%d&x=%s&size=1024", keyHex, DefaultChunkSize, shaHex),
	}
	for _, u := range badURLs {
		if _, err := ParseMediaURLWithFragment(u); err == nil {
			t.Fatalf("expected malformed v2 URL to fail parsing: %s", u)
		}
	}
}

func TestMediaV2_EndToEnd105MiBStreamingAndMirrorRetry(t *testing.T) {
	tmpDir := t.TempDir()
	blobDir := filepath.Join(tmpDir, "blossom_store")
	if err := os.MkdirAll(blobDir, 0700); err != nil {
		t.Fatalf("mkdir blobDir: %v", err)
	}

	// Mock Blossom server: rejects PUT /upload with 405 on first attempt to force Seek(0) rewind + PUT /<sha256> retry,
	// streams uploaded body straight to disk while checking X-SHA-256, and serves GET /<sha> from disk.
	var putUploadAttempts atomic.Int32
	var putBlobAttempts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodHead:
			w.WriteHeader(http.StatusNotFound)
			return
		case r.Method == http.MethodPut && r.URL.Path == "/upload":
			putUploadAttempts.Add(1)
			// Drain part of the body before rejecting so Seek(0) rewind is genuinely exercised!
			_, _ = io.CopyN(io.Discard, r.Body, 128*1024)
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		case r.Method == http.MethodPut && strings.HasPrefix(r.URL.Path, "/") && len(strings.TrimPrefix(r.URL.Path, "/")) == 64:
			putBlobAttempts.Add(1)
			wantSHA := r.Header.Get("X-SHA-256")
			if len(wantSHA) != 64 {
				wantSHA = strings.TrimPrefix(r.URL.Path, "/")
			}
			dstPath := filepath.Join(blobDir, wantSHA)
			f, err := os.Create(dstPath)
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			h := sha256.New()
			n, copyErr := io.Copy(io.MultiWriter(f, h), r.Body)
			_ = f.Close()
			if copyErr != nil {
				http.Error(w, copyErr.Error(), http.StatusInternalServerError)
				return
			}
			gotSHA := hex.EncodeToString(h.Sum(nil))
			if gotSHA != wantSHA {
				http.Error(w, fmt.Sprintf("sha mismatch: got %s want %s", gotSHA, wantSHA), http.StatusBadRequest)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_, _ = fmt.Fprintf(w, `{"url":"http://%s/%s","sha256":"%s","size":%d}`, r.Host, gotSHA, gotSHA, n)
			return
		case r.Method == http.MethodGet:
			shaName := strings.TrimPrefix(r.URL.Path, "/")
			p := filepath.Join(blobDir, shaName)
			http.ServeFile(w, r, p)
			return
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	ctx := tor.WithTrustedLocalService(context.Background())

	// 1. Small file (<= 32 MiB) defaults to v1
	smallPath := filepath.Join(tmpDir, "small.bin")
	smallData := bytes.Repeat([]byte("S"), 128*1024)
	if err := os.WriteFile(smallPath, smallData, 0600); err != nil {
		t.Fatalf("write small file: %v", err)
	}
	smallRef, err := UploadEncryptedMediaFile(ctx, &tor.TorManager{}, srv.URL, smallPath, "small.bin", nil, "", nil)
	if err != nil {
		t.Fatalf("UploadEncryptedMediaFile(small) failed: %v", err)
	}
	if smallRef.Version != 0 && smallRef.Version != MediaVersionV1 {
		t.Fatalf("small file (<= 32 MiB) got Version=%d, want v1 (0 or 1)", smallRef.Version)
	}
	if !strings.Contains(smallRef.URL, "#key=") {
		t.Fatalf("small file URL should use v1 #key= fragment, got: %s", smallRef.URL)
	}

	// 2. Large file (105 MiB > 32 MiB) streams as v2 in O(cs) RAM
	const largeSize int64 = 105 * 1024 * 1024
	largePath := filepath.Join(tmpDir, "large_105mib.mp4")
	lf, err := os.Create(largePath)
	if err != nil {
		t.Fatalf("create large file: %v", err)
	}
	origHasher := sha256.New()
	if _, err := io.Copy(io.MultiWriter(lf, origHasher), &patternReader{remaining: largeSize}); err != nil {
		_ = lf.Close()
		t.Fatalf("generate 105 MiB file: %v", err)
	}
	_ = lf.Close()
	wantOrigSHA := hex.EncodeToString(origHasher.Sum(nil))

	putUploadAttempts.Store(0)
	putBlobAttempts.Store(0)

	ref, err := UploadEncryptedMediaFile(ctx, &tor.TorManager{}, srv.URL, largePath, "large_105mib.mp4", nil, "", nil)
	if err != nil {
		t.Fatalf("UploadEncryptedMediaFile(105 MiB) failed: %v", err)
	}
	if ref.Version != MediaVersionV2 {
		t.Fatalf("105 MiB upload got Version=%d, want v2 (2)", ref.Version)
	}
	if ref.ChunkSize != DefaultChunkSize {
		t.Fatalf("105 MiB upload got ChunkSize=%d, want %d", ref.ChunkSize, DefaultChunkSize)
	}
	if ref.OriginalX != wantOrigSHA {
		t.Fatalf("OriginalX mismatch: got %s, want %s", ref.OriginalX, wantOrigSHA)
	}
	if putUploadAttempts.Load() < 1 || putBlobAttempts.Load() < 1 {
		t.Fatalf("expected PUT /upload -> Seek(0) -> PUT /<sha256> rewind, got putUpload=%d putBlob=%d", putUploadAttempts.Load(), putBlobAttempts.Load())
	}

	// Stream download + decrypt directly to a 0600 temp file
	decTmpDir := filepath.Join(tmpDir, "dec_tmp")
	decPath, decRef, err := DownloadAndDecryptMediaV2ToFile(ctx, &tor.TorManager{}, ref.URL, DownloadOptions{
		MaxPlaintextBytes: DefaultAndroidV2ConfirmLimit,
		AbsoluteMaxBytes:  HardAndroidV2DiskCeiling,
		TempDir:           decTmpDir,
	}, nil)
	if err != nil {
		t.Fatalf("DownloadAndDecryptMediaV2ToFile(105 MiB) failed: %v", err)
	}
	defer os.Remove(decPath)

	if decRef.Version != MediaVersionV2 || decRef.Size != largeSize {
		t.Fatalf("unexpected decrypted MediaRef: %+v", decRef)
	}
	if st, err := os.Stat(decPath); err != nil {
		t.Fatalf("stat decrypted temp file: %v", err)
	} else if st.Mode().Perm() != 0600 {
		t.Fatalf("decrypted temp file mode = %o, want 0600", st.Mode().Perm())
	}

	// Verify bounded heap after 105 MiB upload + 105 MiB download
	runtime.GC()
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	if ms.HeapInuse > 45*1024*1024 {
		t.Fatalf("HeapInuse too high (%d bytes) after 105 MiB v2 streaming round-trip", ms.HeapInuse)
	}

	// Process through ProcessIncomingAttachmentFile (> 64 MiB bypasses CDR and streams/moves directly)
	finalDir := filepath.Join(tmpDir, "downloads")
	procRes, err := ProcessIncomingAttachmentFile(decPath, finalDir, "large_105mib.mp4", models.DefaultContentSecurityConfig(false), "unknown", false)
	if err != nil {
		t.Fatalf("ProcessIncomingAttachmentFile(105 MiB) failed: %v", err)
	}
	if procRes.Blocked {
		t.Fatalf("ProcessIncomingAttachmentFile unexpectedly blocked mp4: %s", procRes.BlockedReason)
	}
	if procRes.SavedPath == "" {
		t.Fatal("ProcessIncomingAttachmentFile returned empty SavedPath")
	}
	if procRes.Sanitized {
		t.Fatal("105 MiB file (> 64 MiB) should skip in-memory CDR")
	}
	if procRes.FileSize != largeSize {
		t.Fatalf("processed file size = %d, want %d", procRes.FileSize, largeSize)
	}

	// Verify exact byte-for-byte SHA-256 of the final file on disk
	finalFile, err := os.Open(procRes.SavedPath)
	if err != nil {
		t.Fatalf("open final file: %v", err)
	}
	defer finalFile.Close()
	finalH := sha256.New()
	if _, err := io.Copy(finalH, finalFile); err != nil {
		t.Fatalf("hash final file: %v", err)
	}
	if gotFinalSHA := hex.EncodeToString(finalH.Sum(nil)); gotFinalSHA != wantOrigSHA {
		t.Fatalf("final file SHA-256 mismatch: got %s, want %s", gotFinalSHA, wantOrigSHA)
	}
}

func TestMediaV2_LimitsSSRFAndExecutableGuard(t *testing.T) {
	tmpDir := t.TempDir()
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	keyHex := strings.Repeat("aa", 32)
	nonceHex := strings.Repeat("bb", 12)
	shaHex := strings.Repeat("cc", 32)
	ctx := tor.WithTrustedLocalService(context.Background())

	// 1. Confirmation threshold (e.g. 300 MiB > 256 MiB Android threshold) blocks BEFORE HTTP fetch
	overConfirmURL := ConstructMediaURLV2(srv.URL+"/blob", keyHex, nonceHex, DefaultChunkSize, shaHex, "video/mp4", "big.mp4", 300*1024*1024)
	_, _, err := DownloadAndDecryptMediaV2ToFile(ctx, &tor.TorManager{}, overConfirmURL, DownloadOptions{
		MaxPlaintextBytes: DefaultAndroidV2ConfirmLimit,
		AbsoluteMaxBytes:  HardAndroidV2DiskCeiling,
		ConfirmLarge:      false,
		TempDir:           tmpDir,
	}, nil)
	if !errors.Is(err, ErrMediaSizeConfirmationRequired) {
		t.Fatalf("expected ErrMediaSizeConfirmationRequired, got: %v", err)
	}
	if hits.Load() != 0 {
		t.Fatalf("expected 0 HTTP requests before confirmation, got %d", hits.Load())
	}

	// 2. Hard disk ceiling (e.g. 1.1 GiB > 1 GiB Android hard cap) rejected even with ConfirmLarge=true
	overHardCapURL := ConstructMediaURLV2(srv.URL+"/blob", keyHex, nonceHex, DefaultChunkSize, shaHex, "video/mp4", "huge.mp4", 1100*1024*1024)
	_, _, err = DownloadAndDecryptMediaV2ToFile(ctx, &tor.TorManager{}, overHardCapURL, DownloadOptions{
		MaxPlaintextBytes: DefaultAndroidV2ConfirmLimit,
		AbsoluteMaxBytes:  HardAndroidV2DiskCeiling,
		ConfirmLarge:      true,
		TempDir:           tmpDir,
	}, nil)
	if !errors.Is(err, ErrMediaExceedsAbsoluteLimit) {
		t.Fatalf("expected ErrMediaExceedsAbsoluteLimit, got: %v", err)
	}
	if hits.Load() != 0 {
		t.Fatalf("expected 0 HTTP requests when exceeding hard cap, got %d", hits.Load())
	}

	// 3. SSRF protection blocks untrusted loopback URL without WithTrustedLocalService
	smallV2URL := ConstructMediaURLV2(srv.URL+"/blob", keyHex, nonceHex, DefaultChunkSize, shaHex, "application/octet-stream", "a.bin", 1024)
	_, _, err = DownloadAndDecryptMediaV2ToFile(context.Background(), &tor.TorManager{}, smallV2URL, DownloadOptions{
		TempDir: tmpDir,
	}, nil)
	if !errors.Is(err, tor.ErrNonPublicTargetBlocked) {
		t.Fatalf("expected tor.ErrNonPublicTargetBlocked on untrusted loopback v2 URL, got: %v", err)
	}

	// 4. ProcessIncomingAttachmentFile blocks executable magic bytes from 512-byte header even on large files
	elfPath := filepath.Join(tmpDir, "disguised.mp4")
	elfHeader := append([]byte{0x7f, 'E', 'L', 'F', 2, 1, 1, 0}, bytes.Repeat([]byte{0}, 1024)...)
	if err := os.WriteFile(elfPath, elfHeader, 0600); err != nil {
		t.Fatalf("write elf file: %v", err)
	}
	if res, err := ProcessIncomingAttachmentFile(elfPath, filepath.Join(tmpDir, "out"), "disguised.mp4", models.DefaultContentSecurityConfig(false), "unknown", false); err == nil && (res == nil || !res.Blocked) {
		t.Fatal("expected ELF executable disguised as .mp4 to be blocked by 512-byte magic-byte guard")
	}

	// 5. Verify no orphaned .voq-media-* temp files remain
	entries, _ := os.ReadDir(tmpDir)
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".voq-media-") {
			t.Fatalf("orphaned temp file remained: %s", e.Name())
		}
	}
}

func TestUploadV2PreflightAndTerminalStatusShortCircuit(t *testing.T) {
	origServers := DefaultBlossomServers
	origPreflight := BlossomPreflightTimeout
	t.Cleanup(func() {
		DefaultBlossomServers = origServers
		BlossomPreflightTimeout = origPreflight
	})
	BlossomPreflightTimeout = 2 * time.Second

	tmpDir := t.TempDir()
	srcPath := filepath.Join(tmpDir, "clip.mp4")
	if err := os.WriteFile(srcPath, bytes.Repeat([]byte("V"), 96*1024), 0600); err != nil {
		t.Fatalf("write src: %v", err)
	}

	terminalStatuses := []int{
		http.StatusRequestEntityTooLarge, // 413
		http.StatusUnauthorized,          // 401
		http.StatusPaymentRequired,       // 402
		http.StatusForbidden,             // 403
		http.StatusUnsupportedMediaType,  // 415
	}

	for _, status := range terminalStatuses {
		t.Run(fmt.Sprintf("preflight_reject_%d", status), func(t *testing.T) {
			ResetBlossomHealthCache()
			var putCount atomic.Int32
			var headUploadCount atomic.Int32
			rejectSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.Method {
				case http.MethodHead:
					if strings.HasSuffix(r.URL.Path, "/upload") {
						headUploadCount.Add(1)
						w.Header().Set("X-Reason", "rejected in preflight")
						w.WriteHeader(status)
						return
					}
					w.WriteHeader(http.StatusNotFound)
				case http.MethodPut:
					putCount.Add(1)
					w.WriteHeader(status)
				}
			}))
			defer rejectSrv.Close()

			var okPutCount atomic.Int32
			okSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.Method {
				case http.MethodHead:
					if strings.HasSuffix(r.URL.Path, "/upload") {
						w.WriteHeader(http.StatusOK)
						return
					}
					w.WriteHeader(http.StatusNotFound)
				case http.MethodPut:
					okPutCount.Add(1)
					_, _ = io.Copy(io.Discard, r.Body)
					w.WriteHeader(http.StatusOK)
					_, _ = w.Write([]byte(`{"url":"` + "http://" + r.Host + "/okblob" + `"}`))
				}
			}))
			defer okSrv.Close()

			DefaultBlossomServers = []string{rejectSrv.URL, okSrv.URL}
			ref, err := UploadEncryptedMediaFileV2(context.Background(), &tor.TorManager{}, "", srcPath, "clip.mp4", MinChunkSize, nil, "", nil)
			if err != nil {
				t.Fatalf("expected failover to okSrv, got err: %v", err)
			}
			if ref == nil || !strings.Contains(ref.DownloadURL, "/okblob") {
				t.Fatalf("expected okSrv URL, got %+v", ref)
			}
			expectedHeads := int32(1)
			if status == http.StatusUnsupportedMediaType {
				expectedHeads = 2 // initial video/mp4 + single application/octet-stream retry
			}
			if headUploadCount.Load() != expectedHeads {
				t.Fatalf("expected %d HEAD /upload on rejectSrv (status=%d), got %d", expectedHeads, status, headUploadCount.Load())
			}
			if putCount.Load() != 0 {
				t.Fatalf("expected 0 PUTs on rejectSrv after preflight %d, got %d", status, putCount.Load())
			}
			if okPutCount.Load() != 1 {
				t.Fatalf("expected 1 PUT on okSrv, got %d", okPutCount.Load())
			}
		})

		t.Run(fmt.Sprintf("put_reject_%d_no_duplicate_put", status), func(t *testing.T) {
			ResetBlossomHealthCache()
			var putUploadCount atomic.Int32
			var putShaCount atomic.Int32
			rejectSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.Method {
				case http.MethodHead:
					// Server does not implement BUD-06 HEAD /upload (returns 405), so client tries PUT /upload
					if strings.HasSuffix(r.URL.Path, "/upload") {
						w.WriteHeader(http.StatusMethodNotAllowed)
						return
					}
					w.WriteHeader(http.StatusNotFound)
				case http.MethodPut:
					if strings.HasSuffix(r.URL.Path, "/upload") {
						putUploadCount.Add(1)
					} else {
						putShaCount.Add(1)
					}
					_, _ = io.Copy(io.Discard, r.Body)
					w.WriteHeader(status)
				}
			}))
			defer rejectSrv.Close()

			DefaultBlossomServers = []string{rejectSrv.URL}
			_, err := UploadEncryptedMediaFileV2(context.Background(), &tor.TorManager{}, "", srcPath, "clip.mp4", MinChunkSize, nil, "", nil)
			if err == nil {
				t.Fatalf("expected error on terminal PUT status %d", status)
			}
			if putShaCount.Load() != 0 {
				t.Fatalf("expected 0 duplicate PUT /<sha256> on terminal status %d, got %d", status, putShaCount.Load())
			}
			expectedPuts := int32(1)
			if status == http.StatusUnsupportedMediaType {
				expectedPuts = 2 // video/mp4 + single application/octet-stream retry on PUT /upload
			}
			if putUploadCount.Load() != expectedPuts {
				t.Fatalf("expected %d PUT /upload on status %d, got %d", expectedPuts, status, putUploadCount.Load())
			}
		})
	}
}

func TestUploadV2TarpitFastFailover(t *testing.T) {
	origServers := DefaultBlossomServers
	origPreflight := BlossomPreflightTimeout
	t.Cleanup(func() {
		DefaultBlossomServers = origServers
		BlossomPreflightTimeout = origPreflight
	})
	BlossomPreflightTimeout = 250 * time.Millisecond

	tmpDir := t.TempDir()
	srcPath := filepath.Join(tmpDir, "clip.mp4")
	if err := os.WriteFile(srcPath, bytes.Repeat([]byte("T"), 96*1024), 0600); err != nil {
		t.Fatalf("write src: %v", err)
	}

	tarpitRelease := make(chan struct{})
	tarpitSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-tarpitRelease:
		case <-r.Context().Done():
		}
	}))
	defer func() {
		close(tarpitRelease)
		tarpitSrv.Close()
	}()

	okSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodHead:
			if strings.HasSuffix(r.URL.Path, "/upload") {
				w.WriteHeader(http.StatusOK)
				return
			}
			w.WriteHeader(http.StatusNotFound)
		case http.MethodPut:
			_, _ = io.Copy(io.Discard, r.Body)
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"url":"` + "http://" + r.Host + "/fastok" + `"}`))
		}
	}))
	defer okSrv.Close()

	DefaultBlossomServers = []string{tarpitSrv.URL, okSrv.URL}
	start := time.Now()
	ref, err := UploadEncryptedMediaFileV2(context.Background(), &tor.TorManager{}, "", srcPath, "clip.mp4", MinChunkSize, nil, "", nil)
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("expected fast failover past tarpit server, got: %v", err)
	}
	if ref == nil || !strings.Contains(ref.DownloadURL, "/fastok") {
		t.Fatalf("expected okSrv URL, got %+v", ref)
	}
	if elapsed > 2*time.Second {
		t.Fatalf("expected fast failover under 2s, took %v", elapsed)
	}
}

