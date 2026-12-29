package media

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"nostr_bbs/pkg/tor"
)

func TestUploadV1UnifiedPreflight415RetryStallFailoverAndCooldownRanking(t *testing.T) {
	origServers := DefaultBlossomServers
	origPreflight := BlossomPreflightTimeout
	origStall := StallTimeoutDirect
	origRespHdr := tor.ResponseHeaderTimeoutDirect
	t.Cleanup(func() {
		DefaultBlossomServers = origServers
		BlossomPreflightTimeout = origPreflight
		StallTimeoutDirect = origStall
		tor.ResponseHeaderTimeoutDirect = origRespHdr
		ResetBlossomHealthCache()
	})
	BlossomPreflightTimeout = 400 * time.Millisecond
	StallTimeoutDirect = 180 * time.Millisecond
	tor.ResponseHeaderTimeoutDirect = 200 * time.Millisecond
	ResetBlossomHealthCache()

	// 1. Stalled server accepts HEAD preflight, then hangs during PUT body response -> StallWatchdog fails over fast and penalizes it!
	var stallHits atomic.Int32
	stallRelease := make(chan struct{})
	stallingSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodHead:
			if strings.HasSuffix(r.URL.Path, "/upload") {
				w.WriteHeader(http.StatusOK)
				return
			}
			w.WriteHeader(http.StatusNotFound)
		case http.MethodPut:
			stallHits.Add(1)
			// Read 16 KiB then stall without sending response headers.
			buf := make([]byte, 16*1024)
			_, _ = io.ReadFull(r.Body, buf)
			select {
			case <-stallRelease:
			case <-r.Context().Done():
			}
		}
	}))
	defer func() {
		close(stallRelease)
		stallingSrv.Close()
	}()

	// 2. Healthy server rejects image/jpeg with 415 on PUT /upload, then succeeds on the single application/octet-stream retry!
	var okPutCount atomic.Int32
	var sawOctetStream atomic.Bool
	okSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodHead:
			if strings.HasSuffix(r.URL.Path, "/upload") {
				w.WriteHeader(http.StatusMethodNotAllowed)
				return
			}
			w.WriteHeader(http.StatusNotFound)
		case http.MethodPut:
			okPutCount.Add(1)
			_, _ = io.Copy(io.Discard, r.Body)
			if r.Header.Get("Content-Type") != "application/octet-stream" {
				w.WriteHeader(http.StatusUnsupportedMediaType)
				return
			}
			sawOctetStream.Store(true)
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"url":"http://` + r.Host + `/recovered"}`))
		}
	}))
	defer okSrv.Close()

	DefaultBlossomServers = []string{stallingSrv.URL, okSrv.URL}
	payload := append([]byte{0xFF, 0xD8, 0xFF, 0xE0}, bytes.Repeat([]byte("J"), 64*1024)...)

	start := time.Now()
	ref, err := UploadEncryptedMediaWithProgress(context.Background(), &tor.TorManager{}, "", payload, "photo.jpg", nil, "", nil)
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("expected v1 upload to fail over past stalled server and succeed on 415 octet-stream retry: %v", err)
	}
	if !sawOctetStream.Load() || okPutCount.Load() != 2 {
		t.Fatalf("expected 415 retry with application/octet-stream (okPutCount=%d, sawOctetStream=%v)", okPutCount.Load(), sawOctetStream.Load())
	}
	if ref == nil || !strings.Contains(ref.DownloadURL, "/recovered") {
		t.Fatalf("unexpected ref: %+v", ref)
	}
	if elapsed > 2*time.Second {
		t.Fatalf("expected fast failover < 2s, took %v", elapsed)
	}

	// 3. Verify cooldown ranking: on a second upload, okSrv is tried FIRST without hitting stallingSrv again!
	prevStallHits := stallHits.Load()
	payload2 := append([]byte{0xFF, 0xD8, 0xFF, 0xE0}, bytes.Repeat([]byte("K"), 40*1024)...)
	ref2, err := UploadEncryptedMediaWithProgress(context.Background(), &tor.TorManager{}, "", payload2, "photo2.jpg", nil, "", nil)
	if err != nil || ref2 == nil {
		t.Fatalf("expected second upload to succeed immediately via ranked healthy server, err=%v", err)
	}
	if stallHits.Load() != prevStallHits {
		t.Fatalf("expected penalized stallingSrv to be ranked behind healthy okSrv (hits before=%d after=%d)", prevStallHits, stallHits.Load())
	}
}

func start16KBStallingRangeServer(t *testing.T, blob []byte, supportRange bool) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var rangeReqs atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rng := r.Header.Get("Range")
		if rng == "" || !supportRange {
			// Single-connection GET (or Range-unsupported server): send first 16 KiB and stall until client aborts!
			w.Header().Set("Content-Length", strconv.Itoa(len(blob)))
			w.WriteHeader(http.StatusOK)
			cutoff := 16 * 1024
			if cutoff > len(blob) {
				cutoff = len(blob)
			}
			_, _ = w.Write(blob[:cutoff])
			if f, ok := w.(http.Flusher); ok {
				f.Flush()
			}
			<-r.Context().Done()
			return
		}

		// Parse Range: bytes=start-end
		rangeReqs.Add(1)
		spec := strings.TrimPrefix(rng, "bytes=")
		parts := strings.SplitN(spec, "-", 2)
		if len(parts) != 2 {
			w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
			return
		}
		start, err1 := strconv.ParseInt(parts[0], 10, 64)
		end, err2 := strconv.ParseInt(parts[1], 10, 64)
		if err1 != nil || err2 != nil || start < 0 || start >= int64(len(blob)) || end < start {
			w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
			return
		}
		if end >= int64(len(blob)) {
			end = int64(len(blob)) - 1
		}
		// Enforce simulated 16 KiB per-connection DPI wall even on Range requests if slice > 12 KiB!
		if end-start+1 > 12*1024 {
			<-r.Context().Done()
			return
		}
		slice := blob[start : end+1]
		w.Header().Set("Accept-Ranges", "bytes")
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, len(blob)))
		w.Header().Set("Content-Length", strconv.Itoa(len(slice)))
		w.WriteHeader(http.StatusPartialContent)
		_, _ = w.Write(slice)
	}))
	t.Cleanup(srv.Close)
	return srv, &rangeReqs
}

func TestSub12KBRangeFallback_V1AndV2RecoverAndUnsupportedReturnsErrBlossomBlocked(t *testing.T) {
	origStall := StallTimeoutDirect
	origSliceTimeout := Sub12KBRangeSliceTimeout
	t.Cleanup(func() {
		StallTimeoutDirect = origStall
		Sub12KBRangeSliceTimeout = origSliceTimeout
		ResetBlossomHealthCache()
	})
	StallTimeoutDirect = 150 * time.Millisecond
	Sub12KBRangeSliceTimeout = 2 * time.Second
	ResetBlossomHealthCache()

	plain := make([]byte, 96*1024+123) // > 6x 16 KiB stall cutoff
	if _, err := rand.Read(plain); err != nil {
		t.Fatalf("rand.Read: %v", err)
	}
	ctx := tor.WithTrustedLocalService(context.Background())

	// 1. V1 encrypted blob recovers end-to-end via Sub-12KB Range slices on a 16 KiB-stalling server.
	v1CT, v1Key, v1Nonce, v1OrigSHA, err := EncryptFileAESGCM(plain)
	if err != nil {
		t.Fatalf("EncryptFileAESGCM: %v", err)
	}
	srvV1, v1RangeReqs := start16KBStallingRangeServer(t, v1CT, true)
	v1URL := ConstructMediaURL(srvV1.URL+"/blobv1", hex.EncodeToString(v1Key), hex.EncodeToString(v1Nonce), v1OrigSHA, "application/octet-stream", "test.bin", int64(len(plain)))

	gotV1, _, err := DownloadAndDecryptMediaWithOptions(ctx, &tor.TorManager{}, v1URL, DownloadOptions{TempDir: t.TempDir()}, nil)
	if err != nil {
		t.Fatalf("expected v1 Sub-12KB Range fallback to recover stalled download, got: %v", err)
	}
	if !bytes.Equal(gotV1, plain) {
		t.Fatal("v1 decrypted payload mismatch after Sub-12KB Range recovery")
	}
	if v1RangeReqs.Load() < 5 {
		t.Fatalf("expected multiple <=11 KiB Range requests, got %d", v1RangeReqs.Load())
	}

	// 2. V2 Chunked AEAD blob recovers end-to-end via Sub-12KB Range slices on a 16 KiB-stalling server.
	var v2Buf bytes.Buffer
	v2Enc, err := EncryptStreamChunkedAEAD(bytes.NewReader(plain), &v2Buf, int64(len(plain)), MinChunkSize)
	if err != nil {
		t.Fatalf("EncryptStreamChunkedAEAD: %v", err)
	}
	srvV2, v2RangeReqs := start16KBStallingRangeServer(t, v2Buf.Bytes(), true)
	v2URL := ConstructMediaURLV2(srvV2.URL+"/blobv2", hex.EncodeToString(v2Enc.Key), hex.EncodeToString(v2Enc.Nonce), v2Enc.ChunkSize, v2Enc.OrigSHA256, "application/octet-stream", "test_v2.bin", int64(len(plain)))

	decPath, _, err := DownloadAndDecryptMediaV2ToFile(ctx, &tor.TorManager{}, v2URL, DownloadOptions{TempDir: t.TempDir()}, nil)
	if err != nil {
		t.Fatalf("expected v2 Sub-12KB Range fallback to recover stalled download, got: %v", err)
	}
	defer os.Remove(decPath)
	gotV2, err := os.ReadFile(decPath)
	if err != nil || !bytes.Equal(gotV2, plain) {
		t.Fatalf("v2 decrypted payload mismatch after Sub-12KB Range recovery (err=%v)", err)
	}
	if v2RangeReqs.Load() < 5 {
		t.Fatalf("expected multiple <=11 KiB Range requests for v2, got %d", v2RangeReqs.Load())
	}

	// 3. Server stalling at 16 KiB WITHOUT Range support returns ErrBlossomBlocked cleanly.
	noRangeSrv, _ := start16KBStallingRangeServer(t, v1CT, false)
	noRangeURL := ConstructMediaURL(noRangeSrv.URL+"/norng", hex.EncodeToString(v1Key), hex.EncodeToString(v1Nonce), v1OrigSHA, "application/octet-stream", "test.bin", int64(len(plain)))
	_, _, err = DownloadAndDecryptMediaWithOptions(ctx, &tor.TorManager{}, noRangeURL, DownloadOptions{TempDir: t.TempDir()}, nil)
	if !errors.Is(err, ErrBlossomBlocked) {
		t.Fatalf("expected ErrBlossomBlocked when stalled server does not support Range, got: %v", err)
	}

	// 4. Secret mode MUST NEVER attempt clearnet Sub-12KB Range fallback.
	strictTor := &tor.TorManager{ProxyAddr: "127.0.0.1:1", IsEnabled: true, IsTorRunning: false}
	strictTor.SetStrictTorOnly(true)
	if canUseSub12KBRangeFallback(strictTor) {
		t.Fatal("Sub-12KB Range fallback MUST be disabled in secret mode")
	}
	_ = filepath.Join(t.TempDir(), "unused")
}

type stubRoundTripper struct{}

func (stubRoundTripper) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, errors.New("stub")
}

func TestMediaOCRHardening_ThumbnailsURLParsingCancelAndRange(t *testing.T) {
	// M1: GenerateImageThumbnailBounded MUST strip EXIF/GPS from small JPEGs and re-encode small PNGs as JPEG.
	smallImg := image.NewRGBA(image.Rect(0, 0, 16, 16))
	for y := 0; y < 16; y++ {
		for x := 0; x < 16; x++ {
			smallImg.Set(x, y, color.RGBA{R: 120, G: 80, B: 200, A: 255})
		}
	}
	var jpgBuf bytes.Buffer
	if err := jpeg.Encode(&jpgBuf, smallImg, &jpeg.Options{Quality: 75}); err != nil {
		t.Fatalf("jpeg.Encode: %v", err)
	}
	rawJpg := jpgBuf.Bytes()
	// Inject an APP1 EXIF segment containing sensitive GPS marker right after SOI (FF D8).
	exifPayload := []byte("Exif\x00\x00GPS_SECRET_COORD_55.7558N")
	segLen := len(exifPayload) + 2
	jpgWithExif := make([]byte, 0, len(rawJpg)+len(exifPayload)+4)
	jpgWithExif = append(jpgWithExif, 0xFF, 0xD8, 0xFF, 0xE1, byte(segLen>>8), byte(segLen&0xFF))
	jpgWithExif = append(jpgWithExif, exifPayload...)
	jpgWithExif = append(jpgWithExif, rawJpg[2:]...)

	thumbB64 := GenerateImageThumbnailBounded(jpgWithExif, "small.jpg", 32*1024)
	if thumbB64 == "" {
		t.Fatal("M1: expected non-empty JPEG thumbnail")
	}
	thumbBytes, err := base64.StdEncoding.DecodeString(thumbB64)
	if err != nil {
		t.Fatalf("decode thumb: %v", err)
	}
	if len(thumbBytes) < 2 || thumbBytes[0] != 0xFF || thumbBytes[1] != 0xD8 {
		t.Fatal("M1: expected valid JPEG SOI header")
	}
	if bytes.Contains(thumbBytes, []byte("GPS_SECRET_COORD")) || bytes.Contains(thumbBytes, []byte("Exif")) {
		t.Fatal("M1: EXIF/GPS metadata leaked into generated thumbnail!")
	}

	var pngBuf bytes.Buffer
	if err := png.Encode(&pngBuf, smallImg); err != nil {
		t.Fatalf("png.Encode: %v", err)
	}
	pngThumbB64 := GenerateImageThumbnailBounded(pngBuf.Bytes(), "small.png", 32*1024)
	if pngThumbB64 == "" {
		t.Fatal("M1: expected non-empty thumbnail from small PNG")
	}
	pngThumbBytes, _ := base64.StdEncoding.DecodeString(pngThumbB64)
	if len(pngThumbBytes) < 2 || pngThumbBytes[0] != 0xFF || pngThumbBytes[1] != 0xD8 {
		t.Fatal("M1: expected small PNG thumbnail to be re-encoded as JPEG, not raw PNG bytes")
	}

	// M2: ParseMediaURLWithFragment MUST reject trailing garbage in numeric fields (v1/v2/v3).
	kHex := strings.Repeat("a", 64)
	nHex := strings.Repeat("b", 24)
	xHex := strings.Repeat("c", 64)
	malformedURLs := []string{
		fmt.Sprintf("https://blossom.example/b#v=3&k3=%s&n3=%s&bs=65536abc&bc=1&size=1024&x=%s", kHex, nHex, xHex),
		fmt.Sprintf("https://blossom.example/b#v=3&k3=%s&n3=%s&bs=65536&bc=1xyz&size=1024&x=%s", kHex, nHex, xHex),
		fmt.Sprintf("https://blossom.example/b#v=2&k2=%s&n2=%s&cs=65536junk&size=1024&x=%s", kHex, nHex, xHex),
		fmt.Sprintf("https://blossom.example/b#key=%s&nonce=%s&size=1024bad", kHex, nHex),
	}
	for _, u := range malformedURLs {
		if _, err := ParseMediaURLWithFragment(u); err == nil {
			t.Fatalf("M2: expected malformed numeric URL to fail parsing: %s", u)
		}
	}

	// M4: Server returning malicious/fragment-injected blossomResp.URL MUST fall back to targetBlobURL.
	ResetBlossomHealthCache()
	badURLSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodHead {
			if strings.HasSuffix(r.URL.Path, "/upload") {
				w.WriteHeader(http.StatusOK)
				return
			}
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_, _ = io.Copy(io.Discard, r.Body)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"url":"https://evil.example/blob#v=2&injected=1"}`))
	}))
	defer badURLSrv.Close()
	gotURL, _, err := uploadBlobToBlossomServers(
		context.Background(), &tor.TorManager{}, []string{badURLSrv.URL},
		"application/octet-stream", xHex, 4,
		func() (io.Reader, error) { return bytes.NewReader([]byte("test")), nil },
		nil, "", nil,
	)
	if err != nil {
		t.Fatalf("M4 upload failed: %v", err)
	}
	if strings.Contains(gotURL, "#") || !strings.HasPrefix(gotURL, badURLSrv.URL+"/") {
		t.Fatalf("M4: expected fallback to targetBlobURL without fragment, got %q", gotURL)
	}

	// M5: Caller context cancellation MUST NOT poison a healthy Blossom server into cooldown.
	ResetBlossomHealthCache()
	slowHeadRelease := make(chan struct{})
	slowSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-slowHeadRelease:
		case <-r.Context().Done():
		}
	}))
	defer func() {
		close(slowHeadRelease)
		slowSrv.Close()
	}()
	cancelCtx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(40 * time.Millisecond)
		cancel()
	}()
	_, _, err = uploadBlobToBlossomServers(
		cancelCtx, &tor.TorManager{}, []string{slowSrv.URL},
		"application/octet-stream", xHex, 4,
		func() (io.Reader, error) { return bytes.NewReader([]byte("test")), nil },
		nil, "", nil,
	)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("M5: expected context.Canceled, got %v", err)
	}
	if penalized, reason := IsBlossomInCooldown(slowSrv.URL); penalized {
		t.Fatalf("M5: caller cancellation poisoned server into cooldown (reason=%q)", reason)
	}

	// M7: buildRangeHTTPClient MUST fail closed on nil client or non-*http.Transport.
	if _, err := buildRangeHTTPClient(nil, time.Second); err == nil {
		t.Fatal("M7: expected buildRangeHTTPClient(nil) to fail closed")
	}
	if _, err := buildRangeHTTPClient(&http.Client{Transport: stubRoundTripper{}}, time.Second); err == nil {
		t.Fatal("M7: expected buildRangeHTTPClient(non-*http.Transport) to fail closed")
	}

	// M6: Step 2 Content-Range total/end mismatch MUST be rejected.
	mismatchSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rng := r.Header.Get("Range")
		if strings.HasPrefix(rng, "bytes=0-") {
			data := bytes.Repeat([]byte("A"), 11*1024)
			w.Header().Set("Content-Range", fmt.Sprintf("bytes 0-%d/%d", len(data)-1, 30*1024))
			w.WriteHeader(http.StatusPartialContent)
			_, _ = w.Write(data)
			return
		}
		short := bytes.Repeat([]byte("B"), 1024)
		w.Header().Set("Content-Range", "bytes 11264-12287/99999")
		w.WriteHeader(http.StatusPartialContent)
		_, _ = w.Write(short)
	}))
	defer mismatchSrv.Close()
	spoolF, _ := os.CreateTemp(t.TempDir(), "rng-mismatch-*")
	defer spoolF.Close()
	baseClient := (&tor.TorManager{}).GetUntrustedHTTPClient(0)
	if _, err := downloadBlobViaSub12KBRange(tor.WithTrustedLocalService(context.Background()), baseClient, mismatchSrv.URL+"/blob", spoolF, 1024*1024, 1024*1024, 1024*1024, true, nil); !errors.Is(err, ErrBlossomBlocked) {
		t.Fatalf("M6: expected ErrBlossomBlocked on mismatched Content-Range, got %v", err)
	}

	// L1: StallWatchdog.Reset() after trip does not re-arm; EOF is not wrapped as ErrTransferStalled.
	var trippedCalls atomic.Int32
	wd := NewStallWatchdog(25*time.Millisecond, nil, func() { trippedCalls.Add(1) })
	defer wd.Stop()
	time.Sleep(60 * time.Millisecond)
	if !wd.Tripped() {
		t.Fatal("L1: expected watchdog to trip")
	}
	wd.Reset()
	time.Sleep(60 * time.Millisecond)
	if trippedCalls.Load() != 1 {
		t.Fatalf("L1: expected Reset after trip not to re-arm timer (calls=%d)", trippedCalls.Load())
	}
	_, eofErr := wd.WrapReader(bytes.NewReader(nil)).Read(make([]byte, 8))
	if eofErr != io.EOF {
		t.Fatalf("L1: expected raw io.EOF on empty reader, got %v", eofErr)
	}

	// L2: Clean TCP FIN truncation at 16 KiB on v2 stream MUST trigger Sub-12KB Range fallback and recover!
	plainV2 := make([]byte, 48*1024+77)
	_, _ = rand.Read(plainV2)
	var v2EncBuf bytes.Buffer
	v2Enc, err := EncryptStreamChunkedAEAD(bytes.NewReader(plainV2), &v2EncBuf, int64(len(plainV2)), MinChunkSize)
	if err != nil {
		t.Fatalf("EncryptStreamChunkedAEAD: %v", err)
	}
	v2CT := v2EncBuf.Bytes()
	var finRangeHits atomic.Int32
	finSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rng := r.Header.Get("Range")
		if rng == "" {
			w.Header().Set("Content-Length", strconv.Itoa(len(v2CT)))
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(v2CT[:16*1024])
			return
		}
		finRangeHits.Add(1)
		spec := strings.TrimPrefix(rng, "bytes=")
		parts := strings.SplitN(spec, "-", 2)
		start, _ := strconv.ParseInt(parts[0], 10, 64)
		end, _ := strconv.ParseInt(parts[1], 10, 64)
		if end >= int64(len(v2CT)) {
			end = int64(len(v2CT)) - 1
		}
		slice := v2CT[start : end+1]
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, len(v2CT)))
		w.Header().Set("Content-Length", strconv.Itoa(len(slice)))
		w.WriteHeader(http.StatusPartialContent)
		_, _ = w.Write(slice)
	}))
	defer finSrv.Close()
	v2FinURL := ConstructMediaURLV2(finSrv.URL+"/v2fin", hex.EncodeToString(v2Enc.Key), hex.EncodeToString(v2Enc.Nonce), v2Enc.ChunkSize, v2Enc.OrigSHA256, "application/octet-stream", "v2fin.bin", int64(len(plainV2)))
	decV2Path, _, err := DownloadAndDecryptMediaV2ToFile(tor.WithTrustedLocalService(context.Background()), &tor.TorManager{}, v2FinURL, DownloadOptions{TempDir: t.TempDir()}, nil)
	if err != nil {
		t.Fatalf("L2: expected clean-FIN truncated v2 stream to recover via Range fallback, got: %v", err)
	}
	defer os.Remove(decV2Path)
	if finRangeHits.Load() < 3 {
		t.Fatalf("L2: expected Range fallback hits after clean-FIN truncation, got %d", finRangeHits.Load())
	}
	gotFin, _ := os.ReadFile(decV2Path)
	if !bytes.Equal(gotFin, plainV2) {
		t.Fatal("L2: recovered v2 payload mismatch")
	}
}
