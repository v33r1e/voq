package media

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"nostr_bbs/pkg/tor"
)

func TestMultiBlockV3_URLValidationAndManifestCrypto(t *testing.T) {
	if MultiBlockV3ThresholdBytes != 32*1024*1024 {
		t.Fatalf("expected MultiBlockV3ThresholdBytes == 32 MiB, got %d", MultiBlockV3ThresholdBytes)
	}

	masterKey := make([]byte, 32)
	masterNonce := make([]byte, 12)
	_, _ = rand.Read(masterKey)
	_, _ = rand.Read(masterNonce)

	// 1. HKDF per-block key independence
	k0, n0, err := DeriveMultiBlockKeyAndNonce(masterKey, masterNonce, 0)
	if err != nil {
		t.Fatalf("DeriveMultiBlockKeyAndNonce(0): %v", err)
	}
	k1, n1, err := DeriveMultiBlockKeyAndNonce(masterKey, masterNonce, 1)
	if err != nil {
		t.Fatalf("DeriveMultiBlockKeyAndNonce(1): %v", err)
	}
	km, nm, err := DeriveMultiBlockManifestKeyAndNonce(masterKey, masterNonce)
	if err != nil {
		t.Fatalf("DeriveMultiBlockManifestKeyAndNonce: %v", err)
	}
	if bytes.Equal(k0, k1) || bytes.Equal(n0, n1) || bytes.Equal(k0, km) || bytes.Equal(n0, nm) {
		t.Fatal("HKDF derived keys/nonces must be distinct across blocks and manifest")
	}

	origSHA := hex.EncodeToString(make([]byte, 32))
	u := ConstructMediaURLV3("https://nostr.download/abc123", hex.EncodeToString(masterKey), hex.EncodeToString(masterNonce), DefaultMultiBlockSize, 3, origSHA, "video/mp4", "clip.mp4", 10*1024*1024)
	if !IsBlossomMediaURL(u) || !IsV3MediaURL(u) {
		t.Fatalf("expected valid v3 Blossom URL, got %s", u)
	}
	ref, err := ParseMediaURLWithFragment(u)
	if err != nil {
		t.Fatalf("ParseMediaURLWithFragment(v3): %v", err)
	}
	if ref.Version != MediaVersionV3 || ref.BlockSize != DefaultMultiBlockSize || ref.BlockCount != 3 || ref.Size != 10*1024*1024 {
		t.Fatalf("unexpected parsed v3 ref: %+v", ref)
	}

	// Reject mismatched bc vs size/bs
	badBC := ConstructMediaURLV3("https://nostr.download/abc123", hex.EncodeToString(masterKey), hex.EncodeToString(masterNonce), DefaultMultiBlockSize, 5, origSHA, "video/mp4", "clip.mp4", 10*1024*1024)
	if _, err := ParseMediaURLWithFragment(badBC); err == nil {
		t.Fatal("expected mismatched block count to be rejected")
	}

	// 2. Manifest encrypt/decrypt round-trip + tamper rejection
	man := &MultiBlockManifest{
		Version:    MediaVersionV3,
		BlockSize:  DefaultMultiBlockSize,
		BlockCount: 2,
		TotalSize:  5 * 1024 * 1024,
		OrigSHA256: origSHA,
		MimeType:   "video/mp4",
		FileName:   "clip.mp4",
		Blocks: []MultiBlockEntry{
			{Index: 0, PlainSize: DefaultMultiBlockSize, ChunkSize: DefaultChunkSize, URLs: []string{"https://a.example/b0"}},
			{Index: 1, PlainSize: 1 * 1024 * 1024, ChunkSize: DefaultChunkSize, URLs: []string{"https://b.example/b1"}},
		},
	}
	ct, err := EncryptMultiBlockManifest(man, masterKey, masterNonce)
	if err != nil {
		t.Fatalf("EncryptMultiBlockManifest: %v", err)
	}
	dec, err := DecryptMultiBlockManifest(ct, masterKey, masterNonce, origSHA, 5*1024*1024, DefaultMultiBlockSize, 2)
	if err != nil || len(dec.Blocks) != 2 {
		t.Fatalf("DecryptMultiBlockManifest failed: dec=%+v err=%v", dec, err)
	}
	// Tamper 1 byte -> GCM reject
	tampered := append([]byte(nil), ct...)
	tampered[len(tampered)-1] ^= 0xFF
	if _, err := DecryptMultiBlockManifest(tampered, masterKey, masterNonce, origSHA, 5*1024*1024, DefaultMultiBlockSize, 2); err == nil {
		t.Fatal("expected tampered manifest ciphertext to fail GCM authentication")
	}
	// Wrong AAD (totalSize mismatch) -> GCM reject
	if _, err := DecryptMultiBlockManifest(ct, masterKey, masterNonce, origSHA, 5*1024*1024+1, DefaultMultiBlockSize, 2); err == nil {
		t.Fatal("expected manifest AAD size mismatch to fail authentication")
	}
}

type mockMultiBlockBlossom struct {
	srv           *httptest.Server
	mu            sync.Mutex
	blobs         map[string][]byte
	putCount      atomic.Int32
	authPubKeys   map[string]bool
	failAfterPuts int32 // if > 0, return 500 once putCount >= failAfterPuts
	stallFullGET  bool  // if true, stall single GET at 16 KiB and serve 206 Range slices
}

func newMockMultiBlockBlossom(t *testing.T, failAfterPuts int32, stallFullGET bool) *mockMultiBlockBlossom {
	t.Helper()
	m := &mockMultiBlockBlossom{
		blobs:         make(map[string][]byte),
		authPubKeys:   make(map[string]bool),
		failAfterPuts: failAfterPuts,
		stallFullGET:  stallFullGET,
	}
	m.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodHead:
			if strings.HasSuffix(r.URL.Path, "/upload") {
				m.mu.Lock()
				limit := m.failAfterPuts
				m.mu.Unlock()
				if limit > 0 && m.putCount.Load() >= limit {
					w.WriteHeader(http.StatusInternalServerError)
					return
				}
				w.WriteHeader(http.StatusOK)
				return
			}
			sha := strings.TrimPrefix(r.URL.Path, "/")
			m.mu.Lock()
			_, exists := m.blobs[sha]
			m.mu.Unlock()
			if exists {
				w.WriteHeader(http.StatusOK)
			} else {
				w.WriteHeader(http.StatusNotFound)
			}
		case http.MethodPut:
			m.mu.Lock()
			limit := m.failAfterPuts
			m.mu.Unlock()
			if limit > 0 && m.putCount.Load() >= limit {
				_, _ = io.Copy(io.Discard, r.Body)
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			body, err := io.ReadAll(r.Body)
			if err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			sum := sha256.Sum256(body)
			sha := hex.EncodeToString(sum[:])

			// Record ephemeral BUD-11 pubkey for unlinkability check
			if auth := r.Header.Get("Authorization"); strings.HasPrefix(auth, "Nostr ") {
				if rawEv, dErr := base64.StdEncoding.DecodeString(strings.TrimPrefix(auth, "Nostr ")); dErr == nil {
					var ev struct {
						PubKey string `json:"pubkey"`
					}
					if json.Unmarshal(rawEv, &ev) == nil && ev.PubKey != "" {
						m.mu.Lock()
						m.authPubKeys[ev.PubKey] = true
						m.mu.Unlock()
					}
				}
			}

			m.putCount.Add(1)
			m.mu.Lock()
			m.blobs[sha] = body
			m.mu.Unlock()

			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(fmt.Sprintf(`{"url":"http://%s/%s","sha256":"%s"}`, r.Host, sha, sha)))
		case http.MethodGet:
			sha := strings.TrimPrefix(r.URL.Path, "/")
			m.mu.Lock()
			blob, exists := m.blobs[sha]
			m.mu.Unlock()
			if !exists {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			rng := r.Header.Get("Range")
			if rng == "" && m.stallFullGET && len(blob) > 16*1024 {
				w.Header().Set("Content-Length", strconv.Itoa(len(blob)))
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write(blob[:16*1024])
				if f, ok := w.(http.Flusher); ok {
					f.Flush()
				}
				<-r.Context().Done()
				return
			}
			if rng != "" {
				spec := strings.TrimPrefix(rng, "bytes=")
				parts := strings.SplitN(spec, "-", 2)
				start, _ := strconv.ParseInt(parts[0], 10, 64)
				end, _ := strconv.ParseInt(parts[1], 10, 64)
				if end >= int64(len(blob)) {
					end = int64(len(blob)) - 1
				}
				slice := blob[start : end+1]
				w.Header().Set("Accept-Ranges", "bytes")
				w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, len(blob)))
				w.Header().Set("Content-Length", strconv.Itoa(len(slice)))
				w.WriteHeader(http.StatusPartialContent)
				_, _ = w.Write(slice)
				return
			}
			w.Header().Set("Content-Length", strconv.Itoa(len(blob)))
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(blob)
		}
	}))
	t.Cleanup(m.srv.Close)
	return m
}

func TestMultiBlockV3_InterruptedUploadResumeCrossServerFailoverAndDownload(t *testing.T) {
	origServers := DefaultBlossomServers
	origStall := StallTimeoutDirect
	t.Cleanup(func() {
		DefaultBlossomServers = origServers
		StallTimeoutDirect = origStall
		ResetBlossomHealthCache()
	})
	StallTimeoutDirect = 150 * time.Millisecond
	ResetBlossomHealthCache()

	tmpDir := t.TempDir()
	resumeDir := filepath.Join(tmpDir, "resume")

	// Create a 5-block file (5 * 64 KiB + 777 bytes = 328,457 bytes) using 64 KiB blocks for fast CI execution.
	plain := make([]byte, 5*64*1024+777)
	if _, err := rand.Read(plain); err != nil {
		t.Fatalf("rand.Read: %v", err)
	}
	srcPath := filepath.Join(tmpDir, "big_video.mp4")
	if err := os.WriteFile(srcPath, plain, 0600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	// Attempt 1: Only Server A is available and fails after accepting 2 blocks -> upload interrupts mid-way!
	srvA := newMockMultiBlockBlossom(t, 2, true) // Also stalls full GETs at 16 KiB to exercise Range recovery on download!
	DefaultBlossomServers = []string{srvA.srv.URL}

	opts := MultiBlockUploadOptions{
		SessionID: "sess-mb3-resume-1",
		ResumeDir: resumeDir,
		BlockSize: 64 * 1024,
		Workers:   1, // deterministic 2-block cut
	}
	_, err := UploadEncryptedMediaFileV3WithResume(context.Background(), &tor.TorManager{}, "", srcPath, "big_video.mp4", opts, nil)
	if err == nil {
		t.Fatal("expected first upload attempt to fail after 2 blocks when only srvA is configured")
	}
	if srvA.putCount.Load() != 2 {
		t.Fatalf("expected exactly 2 confirmed block PUTs on srvA before interruption, got %d", srvA.putCount.Load())
	}

	// Verify persisted resume state exists on disk with 2 confirmed blocks.
	resPath := resumeStatePath(resumeDir, opts.SessionID)
	fi, statErr := os.Stat(resPath)
	if statErr != nil {
		t.Fatalf("expected persisted resume state at %s, err=%v", resPath, statErr)
	}
	if fi.Mode().Perm() != 0600 {
		t.Fatalf("expected 0600 permissions on resume state, got %o", fi.Mode().Perm())
	}

	// Attempt 2: Resume with Server A (still failing new PUTs) + healthy Server B.
	// Must NOT re-upload the 2 blocks already on Server A; must upload ONLY the remaining 4 blocks + 1 manifest (5 PUTs) to Server B!
	srvB := newMockMultiBlockBlossom(t, 0, false)
	DefaultBlossomServers = []string{srvA.srv.URL, srvB.srv.URL}
	opts.Workers = 3

	ref, err := UploadEncryptedMediaFileV3WithResume(context.Background(), &tor.TorManager{}, "", srcPath, "big_video.mp4", opts, nil)
	if err != nil {
		t.Fatalf("expected resumed v3 upload to succeed via cross-server failover to srvB, got: %v", err)
	}
	if ref.Version != MediaVersionV3 || ref.BlockCount != 6 || ref.Size != int64(len(plain)) {
		t.Fatalf("unexpected v3 ref: %+v", ref)
	}
	if srvA.putCount.Load() != 2 {
		t.Fatalf("expected srvA to retain exactly 2 blocks without re-upload, got %d", srvA.putCount.Load())
	}
	// Remaining 4 blocks + 1 manifest blob = 5 PUTs on srvB!
	if srvB.putCount.Load() != 5 {
		t.Fatalf("expected exactly 5 PUTs on srvB (4 remaining blocks + 1 manifest), got %d", srvB.putCount.Load())
	}
	// Verify distinct ephemeral BUD-11 pubkeys per block/manifest upload!
	srvB.mu.Lock()
	distinctPubs := len(srvB.authPubKeys)
	srvB.mu.Unlock()
	if distinctPubs != 5 {
		t.Fatalf("expected 5 distinct ephemeral BUD-11 pubkeys for 5 uploads on srvB, got %d", distinctPubs)
	}
	// Resume state file must be cleaned up upon completion.
	if _, err := os.Stat(resPath); !os.IsNotExist(err) {
		t.Fatalf("expected resume state file %s to be deleted after upload completed", resPath)
	}

	// Attempt 3: Concurrent streaming v3 download reassembling blocks spanning srvA (16 KiB stalling -> Range fallback!) and srvB!
	ctx := tor.WithTrustedLocalService(context.Background())
	decPath, decRef, err := DownloadAndDecryptMediaV3ToFile(ctx, &tor.TorManager{}, ref.URL, DownloadOptions{TempDir: tmpDir}, nil)
	if err != nil {
		t.Fatalf("DownloadAndDecryptMediaV3ToFile failed across srvA(stalling)+srvB: %v", err)
	}
	defer os.Remove(decPath)

	got, err := os.ReadFile(decPath)
	if err != nil {
		t.Fatalf("ReadFile(decPath): %v", err)
	}
	if !bytes.Equal(got, plain) {
		t.Fatalf("v3 reassembled plaintext mismatch (got %d bytes, want %d)", len(got), len(plain))
	}
	if decRef.OriginalX != ref.OriginalX {
		t.Fatalf("v3 ref SHA mismatch: got %s, want %s", decRef.OriginalX, ref.OriginalX)
	}

	// Attempt 4: Flip 1 byte in one stored block on srvB -> download MUST reject tampered ciphertext cleanly!
	srvB.mu.Lock()
	for k, b := range srvB.blobs {
		if len(b) >= 64*1024 { // block blob (manifest is < 2 KiB)
			b[100] ^= 0xFF
			srvB.blobs[k] = b
			break
		}
	}
	srvB.mu.Unlock()

	if badPath, _, err := DownloadAndDecryptMediaV3ToFile(ctx, &tor.TorManager{}, ref.URL, DownloadOptions{TempDir: tmpDir}, nil); err == nil {
		_ = os.Remove(badPath)
		t.Fatal("expected tampered v3 block to fail AEAD authentication")
	}
}

func TestMultiBlockV3_OCRSecurityHardening(t *testing.T) {
	// H5: 64-bit / 32-bit integer overflow in ValidateMultiBlockParams MUST be rejected.
	if err := ValidateMultiBlockParams(65536, 1, (int64(1)<<32+1)*65536); err == nil {
		t.Fatal("H5: expected 32-bit truncation overflow totalSize to be rejected")
	}
	if err := ValidateMultiBlockParams(65536, 1, (1<<63)-1); err == nil {
		t.Fatal("H5: expected MaxInt64 totalSize overflow to be rejected")
	}

	masterKey := make([]byte, 32)
	masterNonce := make([]byte, 12)
	_, _ = rand.Read(masterKey)
	_, _ = rand.Read(masterNonce)
	origSHA := strings.Repeat("aa", 32)

	// H6: Untrusted huge entry.CipherSize MUST be rejected by DecryptMultiBlockManifest.
	inflatedMan := &MultiBlockManifest{
		Version:    MediaVersionV3,
		BlockSize:  MinMultiBlockSize,
		BlockCount: 1,
		TotalSize:  1024,
		OrigSHA256: origSHA,
		Blocks: []MultiBlockEntry{
			{
				Index:      0,
				PlainSize:  1024,
				CipherSize: 100 << 30, // 100 GiB DoS attempt
				ChunkSize:  MinChunkSize,
				URLs:       []string{"https://blossom.example/b0"},
			},
		},
	}
	ctInflated, err := EncryptMultiBlockManifest(inflatedMan, masterKey, masterNonce)
	if err != nil {
		t.Fatalf("EncryptMultiBlockManifest(inflated): %v", err)
	}
	if _, err := DecryptMultiBlockManifest(ctInflated, masterKey, masterNonce, origSHA, 1024, MinMultiBlockSize, 1); err == nil {
		t.Fatal("H6: expected inflated entry.CipherSize to be rejected")
	}

	// M3: Excessive mirror URLs (> MaxMultiBlockURLsPerBlock) and non-HTTP schemes MUST be rejected.
	tooManyURLs := make([]string, MaxMultiBlockURLsPerBlock+1)
	for i := range tooManyURLs {
		tooManyURLs[i] = fmt.Sprintf("https://m%d.example/b0", i)
	}
	ampMan := &MultiBlockManifest{
		Version:    MediaVersionV3,
		BlockSize:  MinMultiBlockSize,
		BlockCount: 1,
		TotalSize:  1024,
		OrigSHA256: origSHA,
		Blocks: []MultiBlockEntry{
			{Index: 0, PlainSize: 1024, ChunkSize: MinChunkSize, URLs: tooManyURLs},
		},
	}
	ctAmp, _ := EncryptMultiBlockManifest(ampMan, masterKey, masterNonce)
	if _, err := DecryptMultiBlockManifest(ctAmp, masterKey, masterNonce, origSHA, 1024, MinMultiBlockSize, 1); err == nil {
		t.Fatal("M3: expected >MaxMultiBlockURLsPerBlock mirror list to be rejected")
	}
	badSchemeMan := &MultiBlockManifest{
		Version:    MediaVersionV3,
		BlockSize:  MinMultiBlockSize,
		BlockCount: 1,
		TotalSize:  1024,
		OrigSHA256: origSHA,
		Blocks: []MultiBlockEntry{
			{Index: 0, PlainSize: 1024, ChunkSize: MinChunkSize, URLs: []string{"file:///etc/passwd"}},
		},
	}
	ctBadScheme, _ := EncryptMultiBlockManifest(badSchemeMan, masterKey, masterNonce)
	if _, err := DecryptMultiBlockManifest(ctBadScheme, masterKey, masterNonce, origSHA, 1024, MinMultiBlockSize, 1); err == nil {
		t.Fatal("M3: expected non-http(s) mirror URL to be rejected")
	}

	// M3: Corrupted first mirror (HTTP 200 with tampered ciphertext) MUST fail over to healthy second mirror.
	plain := make([]byte, MinMultiBlockSize+512)
	_, _ = rand.Read(plain)
	plainSum := sha256.Sum256(plain)
	plainSHAHex := hex.EncodeToString(plainSum[:])

	b0Key, b0Nonce, _ := DeriveMultiBlockKeyAndNonce(masterKey, masterNonce, 0)
	b1Key, b1Nonce, _ := DeriveMultiBlockKeyAndNonce(masterKey, masterNonce, 1)
	var b0CT, b1CT bytes.Buffer
	r0, err := encryptStreamChunkedAEADWithKeys(bytes.NewReader(plain[:MinMultiBlockSize]), &b0CT, MinMultiBlockSize, MinChunkSize, b0Key, b0Nonce)
	if err != nil {
		t.Fatalf("encrypt b0: %v", err)
	}
	r1, err := encryptStreamChunkedAEADWithKeys(bytes.NewReader(plain[MinMultiBlockSize:]), &b1CT, 512, MinChunkSize, b1Key, b1Nonce)
	if err != nil {
		t.Fatalf("encrypt b1: %v", err)
	}
	corruptB0 := append([]byte(nil), b0CT.Bytes()...)
	corruptB0[32] ^= 0xFF

	mirrorSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/bad_b0":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(corruptB0)
		case "/good_b0":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(b0CT.Bytes())
		case "/good_b1":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(b1CT.Bytes())
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer mirrorSrv.Close()

	failoverMan := &MultiBlockManifest{
		Version:    MediaVersionV3,
		BlockSize:  MinMultiBlockSize,
		BlockCount: 2,
		TotalSize:  int64(len(plain)),
		OrigSHA256: plainSHAHex,
		Blocks: []MultiBlockEntry{
			{
				Index: 0, PlainSize: MinMultiBlockSize, CipherSize: r0.BlobSize,
				CipherSHA: r0.BlobSHA256, PlainSHA: r0.OrigSHA256, ChunkSize: MinChunkSize,
				URLs: []string{mirrorSrv.URL + "/bad_b0", mirrorSrv.URL + "/good_b0"},
			},
			{
				Index: 1, PlainSize: 512, CipherSize: r1.BlobSize,
				CipherSHA: r1.BlobSHA256, PlainSHA: r1.OrigSHA256, ChunkSize: MinChunkSize,
				URLs: []string{mirrorSrv.URL + "/good_b1"},
			},
		},
	}
	manCT, err := EncryptMultiBlockManifest(failoverMan, masterKey, masterNonce)
	if err != nil {
		t.Fatalf("EncryptMultiBlockManifest(failover): %v", err)
	}
	manSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(manCT)
	}))
	defer manSrv.Close()

	v3URL := ConstructMediaURLV3(manSrv.URL+"/manifest", hex.EncodeToString(masterKey), hex.EncodeToString(masterNonce), MinMultiBlockSize, 2, plainSHAHex, "application/octet-stream", "failover.bin", int64(len(plain)))
	ctx := tor.WithTrustedLocalService(context.Background())

	var lastProg int64
	var progRegressed bool
	decPath, _, err := DownloadAndDecryptMediaV3ToFile(ctx, &tor.TorManager{}, v3URL, DownloadOptions{TempDir: t.TempDir()}, func(done, total int64) {
		if done < lastProg {
			progRegressed = true
		}
		lastProg = done
	})
	if err != nil {
		t.Fatalf("M3: expected corrupted mirror #1 to fail over to healthy mirror #2, got: %v", err)
	}
	defer os.Remove(decPath)
	if progRegressed {
		t.Fatal("M8: download onProgress jumped backwards across concurrent workers")
	}
	got, _ := os.ReadFile(decPath)
	if !bytes.Equal(got, plain) {
		t.Fatal("M3: failover reassembled payload mismatch")
	}

	// M8: Corrupted resume state entry MUST be rejected by isValidResumedBlockEntry and re-uploaded cleanly.
	if isValidResumedBlockEntry(MultiBlockEntry{Index: 99, PlainSize: MinMultiBlockSize, ChunkSize: MinChunkSize, PlainSHA: plainSHAHex, URLs: []string{"https://a.example/x"}}, 0, MinMultiBlockSize) {
		t.Fatal("M8: expected wrong index resume entry to be invalid")
	}
	if isValidResumedBlockEntry(MultiBlockEntry{Index: 0, PlainSize: 123, ChunkSize: MinChunkSize, PlainSHA: plainSHAHex, URLs: []string{"https://a.example/x"}}, 0, MinMultiBlockSize) {
		t.Fatal("M8: expected wrong plainSize resume entry to be invalid")
	}
	if isValidResumedBlockEntry(MultiBlockEntry{Index: 0, PlainSize: MinMultiBlockSize, ChunkSize: MinChunkSize, PlainSHA: "not-hex", URLs: []string{"https://a.example/x"}}, 0, MinMultiBlockSize) {
		t.Fatal("M8: expected invalid PlainSHA resume entry to be invalid")
	}
	if isValidResumedBlockEntry(MultiBlockEntry{Index: 0, PlainSize: MinMultiBlockSize, ChunkSize: MinChunkSize, PlainSHA: plainSHAHex, URLs: []string{"javascript:alert(1)"}}, 0, MinMultiBlockSize) {
		t.Fatal("M8: expected invalid URL scheme resume entry to be invalid")
	}
}
