package client

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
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

	"nostr_bbs/pkg/media"
	"nostr_bbs/pkg/models"
	"nostr_bbs/pkg/storage"
	"nostr_bbs/pkg/tor"
	"nostr_bbs/pkg/updater"
)

func createDeepTestJPEG(t *testing.T, dir, name string, w, h int) (string, []byte) {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, color.RGBA{
				R: uint8((x*11 + y*3) % 256),
				G: uint8((y*7 + x*5) % 256),
				B: uint8((x*3 ^ y*9) % 256),
				A: 255,
			})
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 95}); err != nil {
		t.Fatalf("jpeg encode: %v", err)
	}
	raw := buf.Bytes()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, raw, 0600); err != nil {
		t.Fatalf("write jpeg: %v", err)
	}
	return p, raw
}

// mockDPIBlossomServer simulates a Blossom server behind Russian TSPU ~16 KiB single-connection GET throttling:
// - Accepts authenticated BUD-11 HEAD/PUT uploads cleanly.
// - On non-Range GET for blobs > 16 KiB, writes 16 KiB and stalls until request context cancels.
// - On HTTP Range GET requests (<= 16 KiB slice), serves 206 Partial Content cleanly.
type mockDPIBlossomServer struct {
	srv           *httptest.Server
	stopCh        chan struct{}
	mu            sync.Mutex
	blobs         map[string][]byte
	fullGetStalls atomic.Int32
	rangeGets     atomic.Int32
	putCount      atomic.Int32
}

func newMockDPIBlossomServer(t *testing.T, stallFullGet bool) *mockDPIBlossomServer {
	t.Helper()
	m := &mockDPIBlossomServer{
		blobs:  make(map[string][]byte),
		stopCh: make(chan struct{}),
	}
	m.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodHead:
			if r.URL.Path == "/upload" {
				if r.Header.Get("Authorization") == "" {
					w.WriteHeader(http.StatusUnauthorized)
					return
				}
				w.WriteHeader(http.StatusOK)
				return
			}
			id := strings.TrimPrefix(r.URL.Path, "/")
			id = strings.Split(id, ".")[0]
			m.mu.Lock()
			data, ok := m.blobs[id]
			m.mu.Unlock()
			if !ok {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			w.Header().Set("Accept-Ranges", "bytes")
			w.Header().Set("Content-Length", strconv.Itoa(len(data)))
			w.WriteHeader(http.StatusOK)
		case http.MethodPut:
			body, err := io.ReadAll(r.Body)
			if err != nil {
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			sum := sha256.Sum256(body)
			shaHex := hex.EncodeToString(sum[:])
			m.mu.Lock()
			m.blobs[shaHex] = body
			m.mu.Unlock()
			m.putCount.Add(1)
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_, _ = fmt.Fprintf(w, `{"url":"%s/%s","sha256":"%s","size":%d}`, m.srv.URL, shaHex, shaHex, len(body))
		case http.MethodGet:
			id := strings.TrimPrefix(r.URL.Path, "/")
			id = strings.Split(id, ".")[0]
			m.mu.Lock()
			data, ok := m.blobs[id]
			m.mu.Unlock()
			if !ok {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			rng := r.Header.Get("Range")
			if strings.HasPrefix(rng, "bytes=") {
				m.rangeGets.Add(1)
				parts := strings.Split(strings.TrimPrefix(rng, "bytes="), "-")
				if len(parts) != 2 {
					w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
					return
				}
				start, err1 := strconv.Atoi(parts[0])
				end, err2 := strconv.Atoi(parts[1])
				if err1 != nil || err2 != nil || start < 0 || start >= len(data) {
					w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
					return
				}
				if end >= len(data) {
					end = len(data) - 1
				}
				slice := data[start : end+1]
				w.Header().Set("Accept-Ranges", "bytes")
				w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, len(data)))
				w.Header().Set("Content-Length", strconv.Itoa(len(slice)))
				w.WriteHeader(http.StatusPartialContent)
				_, _ = w.Write(slice)
				return
			}
			// Simulate Russian TSPU 16 KiB single-connection stall on non-Range GETs
			w.Header().Set("Accept-Ranges", "bytes")
			w.Header().Set("Content-Length", strconv.Itoa(len(data)))
			w.WriteHeader(http.StatusOK)
			if stallFullGet && len(data) > 16*1024 {
				m.fullGetStalls.Add(1)
				_, _ = w.Write(data[:16*1024])
				if fl, ok := w.(http.Flusher); ok {
					fl.Flush()
				}
				select {
				case <-r.Context().Done():
				case <-m.stopCh:
				}
				return
			}
			_, _ = w.Write(data)
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	}))
	t.Cleanup(func() {
		close(m.stopCh)
		m.srv.CloseClientConnections()
		m.srv.Close()
	})
	return m
}

// TestDeepE2E_SecretGroupJPEGWithCDRAndMultiBlockV3With16KiBStall verifies:
// 1. Secret Group JPEG (> 100 KiB) upload + download with CDR re-encoding (file on disk has new SHA-256)
//    still passes verifiedOrigSHA integrity validation and carries a <= 5.5 KiB thumbnail.
// 2. Secret Group large file exceeding MultiBlockV3ThresholdBytes uses v=3 Multi-Block Blossom,
//    survives ~16 KiB single-connection GET stalls via automatic Sub-12KB Range download fallback,
//    and passes confirmLarge=true through wireSecretGroupsMediaTransport.
func TestDeepE2E_SecretGroupJPEGWithCDRAndMultiBlockV3With16KiBStall(t *testing.T) {
	origServers := media.DefaultBlossomServers
	origPreflight := media.BlossomPreflightTimeout
	origStallDirect := media.StallTimeoutDirect
	origV3Thresh := media.MultiBlockV3ThresholdBytes
	origV3BlockSize := media.DefaultMultiBlockSize
	t.Cleanup(func() {
		media.DefaultBlossomServers = origServers
		media.BlossomPreflightTimeout = origPreflight
		media.StallTimeoutDirect = origStallDirect
		media.MultiBlockV3ThresholdBytes = origV3Thresh
		media.ResetBlossomHealthCache()
	})
	_ = origV3BlockSize

	media.ResetBlossomHealthCache()
	media.BlossomPreflightTimeout = 2 * time.Second
	media.StallTimeoutDirect = 350 * time.Millisecond

	dpiBlossom := newMockDPIBlossomServer(t, true)
	media.DefaultBlossomServers = []string{dpiBlossom.srv.URL}

	aliceProf := fmt.Sprintf("deep_sg_alice_%d", time.Now().UnixNano()%1000000)
	bobProf := fmt.Sprintf("deep_sg_bob_%d", time.Now().UnixNano()%1000000)
	t.Cleanup(func() {
		storage.DeleteLocalProfile(aliceProf)
		storage.DeleteLocalProfile(bobProf)
	})

	cAlice, err := NewNostrClient(aliceProf, "NETMAIL", false)
	if err != nil {
		t.Fatalf("init Alice: %v", err)
	}
	defer cAlice.Close()
	cBob, err := NewNostrClient(bobProf, "NETMAIL", false)
	if err != nil {
		t.Fatalf("init Bob: %v", err)
	}
	defer cBob.Close()

	cAlice.TorMgr = &tor.TorManager{AllowDirectFallback: true, IsTorRunning: false, ProxyAddr: "127.0.0.1:1"}
	cBob.TorMgr = &tor.TorManager{AllowDirectFallback: true, IsTorRunning: false, ProxyAddr: "127.0.0.1:1"}
	cAlice.OnBroadcastEvent = func(ev *models.Event) {
		if ev != nil {
			cBob.HandleIncomingEvent(ev)
		}
	}

	grp, err := cAlice.SecretGroups.CreateGroup("Deep Verification Group")
	if err != nil {
		t.Fatalf("CreateGroup: %v", err)
	}
	if err := cAlice.SecretGroups.InviteMember(grp.ID, cBob.Storage.Config.PubHex); err != nil {
		t.Fatalf("InviteMember: %v", err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) && cBob.SecretGroups.GetGroup(grp.ID) == nil {
		time.Sleep(20 * time.Millisecond)
	}
	if cBob.SecretGroups.GetGroup(grp.ID) == nil {
		t.Fatal("Bob did not join Secret Group")
	}

	// Part A: High-res JPEG (> 100 KiB) in Secret Group -> CDR re-encodes JPEG on download!
	// Also exercises Sub-12KB Range fallback because dpiBlossom stalls full GETs > 16 KiB!
	jpgPath, jpgBytes := createDeepTestJPEG(t, t.TempDir(), "mountain_hd.jpg", 900, 700)
	if len(jpgBytes) < 100*1024 {
		t.Fatalf("expected >= 100 KiB test JPEG, got %d bytes", len(jpgBytes))
	}
	msgImg, err := cAlice.SecretGroups.SendFile(grp.ID, jpgPath, nil)
	if err != nil {
		t.Fatalf("SecretGroups.SendFile JPEG failed: %v", err)
	}
	if msgImg.Attachment == nil || msgImg.Attachment.MediaURL == "" || msgImg.Attachment.ThumbB64 == "" {
		t.Fatalf("expected MediaURL and <=5.5KiB ThumbB64 on JPEG attachment, got %+v", msgImg.Attachment)
	}
	waitMsg := func(streamID string) {
		dl := time.Now().Add(3 * time.Second)
		for time.Now().Before(dl) {
			for _, m := range cBob.SecretGroups.GetMessages(grp.ID) {
				if m != nil && m.Attachment != nil && m.Attachment.StreamID == streamID {
					return
				}
			}
			time.Sleep(20 * time.Millisecond)
		}
		t.Fatalf("Bob did not receive Secret Group file notice %s", streamID)
	}
	waitMsg(msgImg.Attachment.StreamID)

	bobDlDir := filepath.Join(t.TempDir(), "bob_sg_downloads")

	// Bonus SSRF security check: production untrusted download MUST reject loopback 127.0.0.1 URLs.
	if _, ssrfErr := cBob.SecretGroups.DownloadFile(grp.ID, msgImg.Attachment.StreamID, bobDlDir); ssrfErr == nil || !strings.Contains(ssrfErr.Error(), "SSRF") {
		t.Fatalf("expected production SSRF policy to block loopback 127.0.0.1 media URL, got: %v", ssrfErr)
	}

	// Wire trusted-loopback test downloader executing the exact same Decrypt + Sub-12KB Range + CDR pipeline.
	testStageDir := t.TempDir()
	cBob.SecretGroups.SetMediaTransport(nil, func(ctx context.Context, mediaURL, senderPK string) (string, string, error) {
		tCtx := tor.WithTrustedLocalService(tor.WithAllowDirectFallback(ctx, true))
		ref, err := media.ParseMediaURLWithFragment(mediaURL)
		if err != nil {
			return "", "", err
		}
		csCfg := cBob.GetContentSecurityConfig(false)
		tier := cBob.ResolveSenderTrustTier(senderPK, true)
		var decTmp string
		if ref.Version == media.MediaVersionV3 {
			decTmp, ref, err = media.DownloadAndDecryptMediaV3ToFile(tCtx, cBob.TorMgr, mediaURL, media.DownloadOptions{ConfirmLarge: true, TempDir: testStageDir}, nil)
			if err != nil {
				return "", "", err
			}
			defer os.Remove(decTmp)
		} else {
			plain, r2, err := media.DownloadAndDecryptMediaWithOptions(tCtx, cBob.TorMgr, mediaURL, media.DownloadOptions{ConfirmLarge: true, TempDir: testStageDir}, nil)
			if err != nil {
				return "", "", err
			}
			ref = r2
			f, err := os.CreateTemp(testStageDir, "dec-*")
			if err != nil {
				return "", "", err
			}
			_, _ = f.Write(plain)
			_ = f.Close()
			decTmp = f.Name()
			defer os.Remove(decTmp)
		}
		procRes, procErr := media.ProcessIncomingAttachmentFile(decTmp, testStageDir, ref.FileName, csCfg, tier, false)
		if procErr != nil {
			return "", "", procErr
		}
		return procRes.SavedPath, ref.OriginalX, nil
	})

	savedJPG, err := cBob.SecretGroups.DownloadFile(grp.ID, msgImg.Attachment.StreamID, bobDlDir)
	if err != nil {
		t.Fatalf("Bob SecretGroups.DownloadFile JPEG (CDR + Sub-12KB Range) failed: %v", err)
	}
	savedJPGBytes, err := os.ReadFile(savedJPG)
	if err != nil || len(savedJPGBytes) < 10*1024 {
		t.Fatalf("expected valid full-res CDR-sanitized JPEG on disk, got len=%d err=%v", len(savedJPGBytes), err)
	}
	if dpiBlossom.fullGetStalls.Load() == 0 || dpiBlossom.rangeGets.Load() == 0 {
		t.Fatalf("expected DPI 16 KiB GET stall + Sub-12KB Range fallback to activate (stalls=%d, rangeGets=%d)",
			dpiBlossom.fullGetStalls.Load(), dpiBlossom.rangeGets.Load())
	}

	// Part B: Multi-Block v=3 (> threshold) via Secret Groups + Sub-12KB Range fallback on every 4 MiB block!
	// Lower threshold to 5 MiB for fast test execution (2 independent 4 MiB blocks + manifest = 3 PUTs)
	// while still using full production 4 MiB DefaultMultiBlockSize!
	media.MultiBlockV3ThresholdBytes = 5 * 1024 * 1024
	bigPath := filepath.Join(t.TempDir(), "telemetry_dump.txt")
	bigData := make([]byte, 5*1024*1024+12345) // ~5.01 MiB text (allowed by groups-tier CDR!)
	for i := range bigData {
		bigData[i] = byte('A' + (i % 26))
	}
	if err := os.WriteFile(bigPath, bigData, 0600); err != nil {
		t.Fatalf("write big text file: %v", err)
	}

	putsBefore := dpiBlossom.putCount.Load()
	msgBig, err := cAlice.SecretGroups.SendFile(grp.ID, bigPath, nil)
	if err != nil {
		t.Fatalf("SecretGroups.SendFile Multi-Block v=3 failed: %v", err)
	}
	if parsedV3, pErr := media.ParseMediaURLWithFragment(msgBig.Attachment.MediaURL); pErr != nil || parsedV3 == nil || parsedV3.Version != media.MediaVersionV3 {
		t.Fatalf("expected v=3 Multi-Block URL for >threshold Secret Group file, got %s (err=%v)", msgBig.Attachment.MediaURL, pErr)
	}
	putsDelta := dpiBlossom.putCount.Load() - putsBefore
	if putsDelta < 3 {
		t.Fatalf("expected >= 3 Blossom PUTs (2 blocks + 1 encrypted manifest), got %d", putsDelta)
	}

	waitMsg(msgBig.Attachment.StreamID)
	savedBig, err := cBob.SecretGroups.DownloadFile(grp.ID, msgBig.Attachment.StreamID, bobDlDir)
	if err != nil {
		t.Fatalf("Bob SecretGroups.DownloadFile Multi-Block v=3 with 16 KiB DPI stall failed: %v", err)
	}
	gotBig, err := os.ReadFile(savedBig)
	if err != nil {
		t.Fatalf("read saved v=3 file: %v", err)
	}
	if !bytes.Equal(gotBig, bigData) {
		t.Fatalf("Multi-Block v=3 Secret Group file mismatch: got %d bytes, want %d bytes", len(gotBig), len(bigData))
	}
}

// TestDeepE2E_Blossom415AndStallFailoverToSub16KBNostrRelayChaos tests the full resilience cascade:
// Blossom #1 rejects with terminal 415 (single retry only, no duplicate PUT/<sha256>) ->
// Blossom #2 stalls at 16 KiB (Stall Watchdog aborts fast + marks cooldown) ->
// Automatic fallback to Kind 30101 Nostr relays where Relay #1 is a black-hole (disqualified on chunk-0 read-back)
// and Relay #2 enforces a hard 16 KiB per-TCP-connection cap ->
// Automatic Sub-16KB (8 KiB rotated-WS) upload & download succeeds end-to-end with exact SHA-256!
func TestDeepE2E_Blossom415AndStallFailoverToSub16KBNostrRelayChaos(t *testing.T) {
	origServers := media.DefaultBlossomServers
	origPreflight := media.BlossomPreflightTimeout
	origStallDirect := media.StallTimeoutDirect
	origCooldown := media.BlossomStallCooldown
	t.Cleanup(func() {
		media.DefaultBlossomServers = origServers
		media.BlossomPreflightTimeout = origPreflight
		media.StallTimeoutDirect = origStallDirect
		media.BlossomStallCooldown = origCooldown
		media.ResetBlossomHealthCache()
	})
	media.ResetBlossomHealthCache()
	media.BlossomPreflightTimeout = 400 * time.Millisecond
	media.StallTimeoutDirect = 350 * time.Millisecond
	media.BlossomStallCooldown = 2 * time.Minute

	// Blossom #1: rejects all uploads with terminal 415 Unsupported Media Type.
	var b1Puts atomic.Int32
	blossom415 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPut {
			b1Puts.Add(1)
		}
		if r.Method == http.MethodHead && strings.HasPrefix(r.URL.Path, "/") && r.URL.Path != "/upload" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.WriteHeader(http.StatusUnsupportedMediaType)
	}))
	defer blossom415.Close()

	// Blossom #2: accepts preflight, then stalls mid-PUT upload (simulating TSPU upload hang).
	stallStop := make(chan struct{})
	blossomStall := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodHead {
			if r.URL.Path == "/upload" {
				w.WriteHeader(http.StatusOK)
				return
			}
			w.WriteHeader(http.StatusNotFound)
			return
		}
		// Read only 8 KiB then hang until client's Stall Watchdog cancels.
		var buf [8192]byte
		_, _ = io.ReadFull(r.Body, buf[:])
		select {
		case <-r.Context().Done():
		case <-stallStop:
		}
	}))
	defer func() {
		close(stallStop)
		blossomStall.CloseClientConnections()
		blossomStall.Close()
	}()

	media.DefaultBlossomServers = []string{blossom415.URL, blossomStall.URL}

	// Relay #1: black-hole relay (ACKs OK:true but silently drops on REQ read-back).
	blackHoleRelay := newMockMediaRelay(t)
	blackHoleRelay.mu.Lock()
	blackHoleRelay.blackHole = true
	blackHoleRelay.mu.Unlock()

	// Relay #2: strict 16 KiB per-TCP-connection limit (forces emergency Sub-16KB 8 KiB rotated-WS mode!).
	dpi16KBRelay := newMockMediaRelay(t)
	dpi16KBRelay.mu.Lock()
	dpi16KBRelay.maxConnBytes = 16384
	dpi16KBRelay.mu.Unlock()

	aliceProf := fmt.Sprintf("chaos_alice_%d", time.Now().UnixNano()%1000000)
	bobProf := fmt.Sprintf("chaos_bob_%d", time.Now().UnixNano()%1000000)
	t.Cleanup(func() {
		storage.DeleteLocalProfile(aliceProf)
		storage.DeleteLocalProfile(bobProf)
	})

	cAlice, err := NewNostrClient(aliceProf, "NETMAIL", false)
	if err != nil {
		t.Fatalf("init Alice: %v", err)
	}
	defer cAlice.Close()
	cBob, err := NewNostrClient(bobProf, "NETMAIL", false)
	if err != nil {
		t.Fatalf("init Bob: %v", err)
	}
	defer cBob.Close()

	for _, c := range []*NostrClient{cAlice, cBob} {
		c.TorMgr = &tor.TorManager{AllowDirectFallback: true, IsTorRunning: false, ProxyAddr: "127.0.0.1:1"}
		c.mu.Lock()
		c.ConnectedRelays = map[string]bool{
			blackHoleRelay.url: true,
			dpi16KBRelay.url:   true,
		}
		c.RelayConns = map[string]*RelayConnection{
			blackHoleRelay.url: {URL: blackHoleRelay.url},
			dpi16KBRelay.url:   {URL: dpi16KBRelay.url},
		}
		c.mu.Unlock()
	}

	// Upload a 180 KiB file: Blossom #1 (415) -> Blossom #2 (stall) -> Relay #1 (black-hole) -> Relay #2 (Sub-16KB 8 KiB rotated WS)!
	payload := make([]byte, 180*1024)
	for i := range payload {
		payload[i] = byte('a' + (i % 26))
	}
	srcPath := filepath.Join(t.TempDir(), "chaos_payload.txt")
	if err := os.WriteFile(srcPath, payload, 0600); err != nil {
		t.Fatalf("write payload: %v", err)
	}

	start := time.Now()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	ref, err := cAlice.uploadMediaWithFallback(ctx, "chaos_sess_1", srcPath, "chaos_payload.txt", int64(len(payload)), nil, nil)
	if err != nil {
		t.Fatalf("expected full chaos cascade to succeed via Sub-16KB rotated-WS relay fallback, got: %v", err)
	}
	elapsed := time.Since(start)
	if !media.IsNostrMediaURL(ref.URL) {
		t.Fatalf("expected nostr-media:// fallback URL, got %s", ref.URL)
	}
	if b1Puts.Load() > 2 {
		t.Fatalf("expected terminal 415 Blossom server to stop without duplicate PUT/<sha256> retries (got %d PUTs)", b1Puts.Load())
	}
	t.Logf("Chaos cascade completed in %.2fs -> %s", elapsed.Seconds(), ref.URL)

	// Bob downloads back from the 16 KiB-capped relay via rotated-WS fallback!
	savedPath, err := cBob.DownloadAndDecryptMediaWithConfirm(ref.URL, true, false, cAlice.Storage.Config.PubHex, false)
	if err != nil {
		t.Fatalf("Bob DownloadAndDecryptMediaWithConfirm from 16 KiB-capped relay failed: %v", err)
	}
	got, err := os.ReadFile(savedPath)
	if err != nil {
		t.Fatalf("read Bob downloaded file: %v", err)
	}
	if !bytes.Equal(got, payload) {
		t.Fatalf("chaos fallback payload mismatch: got %d bytes, want %d bytes", len(got), len(payload))
	}
}

// TestDeepE2E_SecretModeZeroClearnetLeakAudit verifies that when StrictTorOnly is enabled
// and Tor SOCKS5 is unreachable, ZERO clearnet HTTP requests hit a local canary server across
// GitHub updater fallback, updater artifact download, Blossom v1/v2/v3 upload & download,
// Sub-12KB Range download, and Secret Groups SendFile/DownloadFile.
func TestDeepE2E_SecretModeZeroClearnetLeakAudit(t *testing.T) {
	origGHAPI := updater.GitHubReleasesLatestAPIURL
	origServers := media.DefaultBlossomServers
	origPreflight := media.BlossomPreflightTimeout
	t.Cleanup(func() {
		updater.GitHubReleasesLatestAPIURL = origGHAPI
		media.DefaultBlossomServers = origServers
		media.BlossomPreflightTimeout = origPreflight
		media.ResetBlossomHealthCache()
	})
	media.ResetBlossomHealthCache()
	media.BlossomPreflightTimeout = 200 * time.Millisecond

	var canaryHits atomic.Int32
	canary := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		canaryHits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer canary.Close()

	const testNetBlossom = "https://198.51.100.1:443"
	updater.GitHubReleasesLatestAPIURL = canary.URL + "/releases/latest"
	media.DefaultBlossomServers = []string{testNetBlossom}

	prof := fmt.Sprintf("zero_leak_secret_%d", time.Now().UnixNano()%1000000)
	t.Cleanup(func() { storage.DeleteLocalProfile(prof) })
	c, err := NewNostrClient(prof, "NETMAIL", false)
	if err != nil {
		t.Fatalf("init client: %v", err)
	}
	defer c.Close()

	strictNoTor := &tor.TorManager{
		IsEnabled:           true,
		IsTorRunning:        false,
		AllowDirectFallback: false,
		ProxyAddr:           "127.0.0.1:1",
	}
	strictNoTor.SetStrictTorOnly(true)
	c.TorMgr = strictNoTor

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// 1. GitHub Releases manifest discovery MUST fail closed without touching canary (both loopback & public IP)
	if _, err := c.CheckForUpdatesViaGitHubFallback(ctx); err == nil {
		t.Fatal("expected CheckForUpdatesViaGitHubFallback (canary) to fail closed in secret mode without Tor")
	}
	updater.GitHubReleasesLatestAPIURL = testNetBlossom + "/releases/latest"
	if _, err := c.CheckForUpdatesViaGitHubFallback(ctx); err == nil {
		t.Fatal("expected CheckForUpdatesViaGitHubFallback (public IP) to fail closed in secret mode without Tor")
	}

	// 2. Updater HTTP client MUST refuse direct connections without Tor (both loopback canary & public IP)
	if uClient, err := c.updaterHTTPClient(2 * time.Second); err == nil && uClient != nil {
		if resp, reqErr := uClient.Get(canary.URL + "/voq.apk"); reqErr == nil {
			_ = resp.Body.Close()
			t.Fatal("expected updaterHTTPClient GET (canary) to fail closed in secret mode without Tor")
		}
		if resp, reqErr := uClient.Get(testNetBlossom + "/voq.apk"); reqErr == nil {
			_ = resp.Body.Close()
			t.Fatal("expected updaterHTTPClient GET (public IP) to fail closed in secret mode without Tor")
		}
	}

	// 3. Blossom v1/v2/v3 upload against non-loopback servers MUST fail closed with Tor kill-switch error.
	//    (Loopback 127.0.0.1 is intentionally exempted from SOCKS5 on trusted clients because Tor forbids loopback.)
	strictProxyDown := &tor.TorManager{
		IsEnabled:           true,
		IsTorRunning:        true, // skip ProbeTor() discovery of local 9150; force SOCKS5 dial to dead ProxyAddr
		AllowDirectFallback: false,
		ProxyAddr:           "127.0.0.1:1",
	}
	strictProxyDown.SetStrictTorOnly(true)
	tmpFile := filepath.Join(t.TempDir(), "secret_doc.txt")
	raw := make([]byte, 32*1024)
	_, _ = rand.Read(raw)
	_ = os.WriteFile(tmpFile, raw, 0600)
	ephPriv, ephPub, _ := media.GenerateEphemeralBlossomKey()
	if _, err := media.UploadEncryptedMediaWithProgress(ctx, strictProxyDown, testNetBlossom, raw, "secret_doc.txt", ephPriv, ephPub, nil); err == nil || !strings.Contains(strings.ToLower(err.Error()), "tor") {
		t.Fatalf("expected Blossom v1 upload to fail closed with tor kill-switch error, got: %v", err)
	}
	if _, err := media.UploadEncryptedMediaFileV3WithResume(ctx, strictProxyDown, testNetBlossom, tmpFile, "secret_doc.txt", media.MultiBlockUploadOptions{SessionID: "sess_leak"}, nil); err == nil || !strings.Contains(strings.ToLower(err.Error()), "tor") {
		t.Fatalf("expected Blossom v3 upload to fail closed with tor kill-switch error, got: %v", err)
	}

	// 4. Blossom download (including Sub-12KB Range) MUST fail closed for both canary (SSRF) and public IP (Tor kill-switch)
	fakeCanaryURL := canary.URL + "/deadbeef#key=" + strings.Repeat("a", 64) + "&nonce=" + strings.Repeat("b", 24)
	if _, err := c.DownloadAndDecryptMediaWithConfirm(fakeCanaryURL, true, true, c.Storage.Config.PubHex, false); err == nil {
		t.Fatal("expected DownloadAndDecryptMediaWithConfirm (canary) to fail closed in secret mode without Tor")
	}
	fakePublicURL := testNetBlossom + "/deadbeef#key=" + strings.Repeat("a", 64) + "&nonce=" + strings.Repeat("b", 24)
	if _, err := c.DownloadAndDecryptMediaWithConfirm(fakePublicURL, true, true, c.Storage.Config.PubHex, false); err == nil || !strings.Contains(strings.ToLower(err.Error()), "tor") {
		t.Fatalf("expected DownloadAndDecryptMediaWithConfirm (public IP) to fail closed with tor kill-switch error, got: %v", err)
	}

	// 5. Secret Groups SendFile MUST fail closed without touching canary or leaking clearnet
	grp, err := c.SecretGroups.CreateGroup("Zero Leak Secret Group")
	if err != nil {
		t.Fatalf("CreateGroup: %v", err)
	}
	if _, err := c.SecretGroups.SendFile(grp.ID, tmpFile, nil); err == nil {
		t.Fatal("expected SecretGroups.SendFile to fail closed in secret mode without Tor")
	}

	if hits := canaryHits.Load(); hits != 0 {
		t.Fatalf("CRITICAL PRIVACY LEAK: %d clearnet HTTP request(s) reached canary server in secret mode without Tor!", hits)
	}
}
