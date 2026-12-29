package client

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"nostr_bbs/pkg/crypto"
	"nostr_bbs/pkg/media"
	"nostr_bbs/pkg/models"
	"nostr_bbs/pkg/tor"
)

// mockMediaRelay is a deterministic in-process Nostr relay for testing Kind 30101 chunk publishing,
// capability probing, rate-limit backoff, mid-upload disconnects, and batch REQ fetching.
type mockMediaRelay struct {
	srv          *httptest.Server
	url          string
	mu           sync.Mutex
	events       map[string]*models.Event // d-tag -> event
	receivedIDs  []string
	rejectAll    bool
	rejectMsg    string
	blackHole    bool  // if true, ACK OK:true on EVENT without storing so REQ returns empty EOSE
	maxConnBytes int64 // if >0, drop TCP connection once RX+TX exceeds this many bytes (simulates 16 KiB DPI stall)
	// optional custom hook called per EVENT before storing; return (ok, reason, dropConn)
	onEvent func(ev *models.Event, seq int) (bool, string, bool)
	seq     int
}

type byteLimitConn struct {
	net.Conn
	limit int64
	used  atomic.Int64
}

func (c *byteLimitConn) account(n int) error {
	if c.limit > 0 && n > 0 && c.used.Add(int64(n)) > c.limit {
		_ = c.Conn.Close()
		return io.ErrUnexpectedEOF
	}
	return nil
}

func (c *byteLimitConn) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p)
	if aErr := c.account(n); aErr != nil {
		return n, aErr
	}
	return n, err
}

func (c *byteLimitConn) Write(p []byte) (int, error) {
	if c.limit > 0 && c.used.Add(int64(len(p))) > c.limit {
		_ = c.Conn.Close()
		return 0, io.ErrClosedPipe
	}
	return c.Conn.Write(p)
}

func newMockMediaRelay(t *testing.T) *mockMediaRelay {
	t.Helper()
	mr := &mockMediaRelay{
		events: make(map[string]*models.Event),
	}
	mr.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := r.Header.Get("Sec-WebSocket-Key")
		if key == "" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		hj, ok := w.(http.Hijacker)
		if !ok {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		conn, rw, err := hj.Hijack()
		if err != nil {
			return
		}
		defer conn.Close()

		mr.mu.Lock()
		maxB := mr.maxConnBytes
		mr.mu.Unlock()

		var activeConn net.Conn = conn
		var br *bufio.Reader = rw.Reader
		if maxB > 0 {
			lc := &byteLimitConn{Conn: conn, limit: maxB}
			// Account for approximate HTTP upgrade request bytes already read by net/http.
			lc.used.Store(320)
			activeConn = lc
			br = bufio.NewReader(activeConn)
		}

		h := sha1.Sum([]byte(key + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"))
		accept := base64.StdEncoding.EncodeToString(h[:])
		upgradeResp := "HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: " + accept + "\r\n\r\n"
		if _, err := activeConn.Write([]byte(upgradeResp)); err != nil {
			return
		}

		mr.serveConn(activeConn, br)
	}))
	mr.url = "ws://" + strings.TrimPrefix(mr.srv.URL, "http://")
	t.Cleanup(mr.srv.Close)
	return mr
}

func (mr *mockMediaRelay) serveConn(conn net.Conn, br *bufio.Reader) {
	writeFrame := func(text string) error {
		b := []byte(text)
		var hdr []byte
		hdr = append(hdr, 0x81)
		switch {
		case len(b) < 126:
			hdr = append(hdr, byte(len(b)))
		case len(b) < 65536:
			hdr = append(hdr, 126, byte(len(b)>>8), byte(len(b)))
		default:
			hdr = append(hdr, 127)
			var l8 [8]byte
			binary.BigEndian.PutUint64(l8[:], uint64(len(b)))
			hdr = append(hdr, l8[:]...)
		}
		if _, err := conn.Write(hdr); err != nil {
			return err
		}
		_, err := conn.Write(b)
		return err
	}

	for {
		_ = conn.SetReadDeadline(time.Now().Add(10 * time.Second))
		b0, err := br.ReadByte()
		if err != nil {
			return
		}
		b1, err := br.ReadByte()
		if err != nil {
			return
		}
		opcode := b0 & 0x0F
		masked := (b1 & 0x80) != 0
		pLen := uint64(b1 & 0x7F)
		if pLen == 126 {
			var u16 [2]byte
			if _, err := io.ReadFull(br, u16[:]); err != nil {
				return
			}
			pLen = uint64(binary.BigEndian.Uint16(u16[:]))
		} else if pLen == 127 {
			var u64 [8]byte
			if _, err := io.ReadFull(br, u64[:]); err != nil {
				return
			}
			pLen = binary.BigEndian.Uint64(u64[:])
		}
		var maskKey [4]byte
		if masked {
			if _, err := io.ReadFull(br, maskKey[:]); err != nil {
				return
			}
		}
		payload := make([]byte, pLen)
		if _, err := io.ReadFull(br, payload); err != nil {
			return
		}
		if masked {
			for i := range payload {
				payload[i] ^= maskKey[i%4]
			}
		}
		if opcode == 0x8 {
			return
		}
		if opcode == 0x9 {
			continue
		}

		var raw []json.RawMessage
		if err := json.Unmarshal(payload, &raw); err != nil || len(raw) < 2 {
			continue
		}
		var cmd string
		_ = json.Unmarshal(raw[0], &cmd)
		switch cmd {
		case "EVENT":
			var ev models.Event
			if err := json.Unmarshal(raw[1], &ev); err != nil {
				continue
			}
			mr.mu.Lock()
			mr.seq++
			seq := mr.seq
			mr.receivedIDs = append(mr.receivedIDs, ev.ID)
			rejectAll := mr.rejectAll
			rejectMsg := mr.rejectMsg
			hook := mr.onEvent
			mr.mu.Unlock()

			if rejectAll {
				resp, _ := json.Marshal([]interface{}{"OK", ev.ID, false, rejectMsg})
				_ = writeFrame(string(resp))
				continue
			}
			if hook != nil {
				ok, reason, drop := hook(&ev, seq)
				if drop {
					return
				}
				if !ok {
					resp, _ := json.Marshal([]interface{}{"OK", ev.ID, false, reason})
					_ = writeFrame(string(resp))
					continue
				}
			}
			var dTag string
			for _, tag := range ev.Tags {
				if len(tag) >= 2 && tag[0] == "d" {
					dTag = tag[1]
					break
				}
			}
			if dTag != "" {
				mr.mu.Lock()
				if !mr.blackHole {
					evCopy := ev
					mr.events[dTag] = &evCopy
				}
				mr.mu.Unlock()
			}
			resp, _ := json.Marshal([]interface{}{"OK", ev.ID, true, ""})
			_ = writeFrame(string(resp))

		case "REQ":
			if len(raw) < 3 {
				continue
			}
			var subID string
			_ = json.Unmarshal(raw[1], &subID)
			var filter struct {
				Authors []string `json:"authors"`
				Kinds   []int    `json:"kinds"`
				DTags   []string `json:"#d"`
			}
			_ = json.Unmarshal(raw[2], &filter)

			mr.mu.Lock()
			var matched []*models.Event
			for _, d := range filter.DTags {
				if ev, ok := mr.events[d]; ok {
					matched = append(matched, ev)
				}
			}
			mr.mu.Unlock()

			for _, ev := range matched {
				out, _ := json.Marshal([]interface{}{"EVENT", subID, ev})
				_ = writeFrame(string(out))
			}
			eose, _ := json.Marshal([]interface{}{"EOSE", subID})
			_ = writeFrame(string(eose))
		}
	}
}

func makeTestClientWithRelay(t *testing.T, relayURLs ...string) *NostrClient {
	t.Helper()
	priv, pub, err := media.GenerateEphemeralBlossomKey()
	if err != nil {
		t.Fatalf("keygen: %v", err)
	}
	pubBytes, _ := hex.DecodeString(pub)
	c := &NostrClient{
		Nickname:             "tester",
		Running:              true,
		PubKeyBytes:          pubBytes,
		TorMgr:               &tor.TorManager{AllowDirectFallback: true},
		RelayConns:           make(map[string]*RelayConnection),
		ConnectedRelays:      make(map[string]bool),
		ChatThreads:          make(map[string][]*models.Message),
		blossomUploadCancels: make(map[string]context.CancelFunc),
		relayMediaSessions:   make(map[string]*relayMediaResumeState),
		relayMediaReqDedup:   make(map[string]time.Time),
	}
	c.SetPrivKey(priv)
	for _, u := range relayURLs {
		c.ConnectedRelays[u] = true
		c.RelayConns[u] = &RelayConnection{URL: u}
	}
	return c
}

func TestRelayMedia_BlossomBlockedAutoFallbackAndOfflineDownload(t *testing.T) {
	origServers := media.DefaultBlossomServers
	origPreflight := media.BlossomPreflightTimeout
	t.Cleanup(func() {
		media.DefaultBlossomServers = origServers
		media.BlossomPreflightTimeout = origPreflight
	})
	media.BlossomPreflightTimeout = 200 * time.Millisecond
	// Point Blossom to an unreachable port so all Blossom attempts fail
	media.DefaultBlossomServers = []string{"http://127.0.0.1:1"}

	relay := newMockMediaRelay(t)
	sender := makeTestClientWithRelay(t, relay.url)

	tmpDir := t.TempDir()
	srcPath := filepath.Join(tmpDir, "compressed_720p.mp4")
	plain := bytes.Repeat([]byte("MP4-VIDEO-FRAME-DATA-"), 8000) // ~168 KiB (6 chunks)
	if err := os.WriteFile(srcPath, plain, 0600); err != nil {
		t.Fatalf("write src: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	// Sender uploads in auto mode -> Blossom fails -> automatic fallback to Nostr relay chunks
	ref, err := sender.uploadMediaWithFallback(ctx, "sess_auto_1", srcPath, "compressed_720p.mp4", int64(len(plain)), nil, nil)
	if err != nil {
		t.Fatalf("expected automatic relay fallback to succeed, got: %v", err)
	}
	if !media.IsNostrMediaURL(ref.URL) {
		t.Fatalf("expected nostr-media:// URL, got %q", ref.URL)
	}

	// Sender is now offline; independent recipient downloads asynchronously from the relay
	receiver := makeTestClientWithRelay(t, relay.url)
	decPath, decRef, err := receiver.DownloadRelayMediaToFile(ctx, ref.URL, nil)
	if err != nil {
		t.Fatalf("DownloadRelayMediaToFile failed: %v", err)
	}
	defer os.Remove(decPath)

	got, err := os.ReadFile(decPath)
	if err != nil {
		t.Fatalf("read decrypted: %v", err)
	}
	if !bytes.Equal(got, plain) {
		t.Fatalf("decrypted bytes mismatch: got %d bytes, want %d bytes", len(got), len(plain))
	}
	if decRef.OriginalX != ref.OriginalX {
		t.Fatalf("SHA mismatch: %s vs %s", decRef.OriginalX, ref.OriginalX)
	}
}

func TestRelayMedia_CapabilityProbingSkipsRejectingRelay(t *testing.T) {
	relayA := newMockMediaRelay(t)
	relayA.rejectAll = true
	relayA.rejectMsg = "blocked: kind 30101 not allowed"

	relayB := newMockMediaRelay(t)

	sender := makeTestClientWithRelay(t, relayA.url, relayB.url)
	tmpDir := t.TempDir()
	srcPath := filepath.Join(tmpDir, "clip.mp4")
	plain := bytes.Repeat([]byte("PROBE-"), 12000) // ~72 KiB (3 chunks)
	if err := os.WriteFile(srcPath, plain, 0600); err != nil {
		t.Fatalf("write src: %v", err)
	}

	ref, err := sender.UploadFileViaNostrRelays(context.Background(), "sess_probe", srcPath, "clip.mp4", nil)
	if err != nil {
		t.Fatalf("expected probe to skip relayA and use relayB, got: %v", err)
	}
	parsed, err := media.ParseNostrMediaURL(ref.URL)
	if err != nil {
		t.Fatalf("ParseNostrMediaURL: %v", err)
	}
	if len(parsed.Relays) != 1 || parsed.Relays[0] != relayB.url {
		t.Fatalf("expected only relayB (%q) in parsed relays, got %v", relayB.url, parsed.Relays)
	}
	relayA.mu.Lock()
	aCount := len(relayA.receivedIDs)
	relayA.mu.Unlock()
	if aCount != 1 {
		t.Fatalf("expected only 1 probe event sent to rejecting relayA, got %d", aCount)
	}
}

func TestRelayMedia_RateLimitBackoffAndResumeOnlyMissingChunks(t *testing.T) {
	relay := newMockMediaRelay(t)
	var rateLimitTriggered atomic.Bool
	var dropTriggered atomic.Bool
	var storedBeforeDrop atomic.Int32

	relay.onEvent = func(ev *models.Event, seq int) (bool, string, bool) {
		// On seq == 2, simulate rate-limit once -> publisher should backoff and retry
		if seq == 2 && !rateLimitTriggered.Swap(true) {
			return false, "rate-limited: slow down", false
		}
		// From seq >= 4, simulate persistent mid-upload outage until fault injection is cleared,
		// exhausting mid-batch reconnects so session-level Retry resumes only missing chunks.
		if seq >= 4 {
			dropTriggered.Store(true)
			return false, "", true
		}
		storedBeforeDrop.Add(1)
		return true, "", false
	}

	sender := makeTestClientWithRelay(t, relay.url)
	tmpDir := t.TempDir()
	srcPath := filepath.Join(tmpDir, "resume.mp4")
	plain := bytes.Repeat([]byte("RESUME-TEST-"), 12000) // ~144 KiB (5 chunks)
	if err := os.WriteFile(srcPath, plain, 0600); err != nil {
		t.Fatalf("write src: %v", err)
	}

	// First attempt hits disconnect after partial chunks confirmed
	_, err := sender.UploadFileViaNostrRelays(context.Background(), "sess_resume", srcPath, "resume.mp4", nil)
	if err == nil {
		t.Fatalf("expected first attempt to fail on simulated mid-upload disconnect")
	}
	if !rateLimitTriggered.Load() || !dropTriggered.Load() {
		t.Fatalf("expected both rate-limit and disconnect hooks to fire")
	}

	// Clear fault injection and retry with the same sessionID
	relay.mu.Lock()
	relay.onEvent = nil
	eventsBeforeRetry := len(relay.receivedIDs)
	relay.mu.Unlock()

	ref, err := sender.UploadFileViaNostrRelays(context.Background(), "sess_resume", srcPath, "resume.mp4", nil)
	if err != nil {
		t.Fatalf("expected retry to resume missing chunks and succeed, got: %v", err)
	}

	relay.mu.Lock()
	retrySent := len(relay.receivedIDs) - eventsBeforeRetry
	relay.mu.Unlock()
	// Total chunks = 5; at least 2 were confirmed before drop, so retry must send fewer than 5 chunks
	if retrySent >= 5 {
		t.Fatalf("expected retry to upload only missing chunks (< 5), but sent %d", retrySent)
	}

	// Verify full reassembly works cleanly
	receiver := makeTestClientWithRelay(t, relay.url)
	decPath, _, err := receiver.DownloadRelayMediaToFile(context.Background(), ref.URL, nil)
	if err != nil {
		t.Fatalf("download after resumed upload failed: %v", err)
	}
	defer os.Remove(decPath)
	got, _ := os.ReadFile(decPath)
	if !bytes.Equal(got, plain) {
		t.Fatalf("reassembled file mismatch after resume")
	}
}

func TestRelayMedia_Over50MiBWithBlossomBlockedPublishesZeroChunks(t *testing.T) {
	origServers := media.DefaultBlossomServers
	origPreflight := media.BlossomPreflightTimeout
	t.Cleanup(func() {
		media.DefaultBlossomServers = origServers
		media.BlossomPreflightTimeout = origPreflight
	})
	media.BlossomPreflightTimeout = 150 * time.Millisecond
	media.DefaultBlossomServers = []string{"http://127.0.0.1:1"}

	relay := newMockMediaRelay(t)
	sender := makeTestClientWithRelay(t, relay.url)

	tmpDir := t.TempDir()
	overPath := filepath.Join(tmpDir, "oversized.mp4")
	f, err := os.Create(overPath)
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	_ = f.Truncate(media.MaxRelayMediaBytes + 1)
	f.Close()

	_, err = sender.uploadMediaWithFallback(context.Background(), "sess_over50", overPath, "oversized.mp4", media.MaxRelayMediaBytes+1, nil, nil)
	if !errors.Is(err, media.ErrRelayMediaSizeLimitExceeded) {
		t.Fatalf("expected ErrRelayMediaSizeLimitExceeded, got: %v", err)
	}
	relay.mu.Lock()
	sentCount := len(relay.receivedIDs)
	relay.mu.Unlock()
	if sentCount != 0 {
		t.Fatalf("expected 0 chunks published to relay for >50 MiB file, got %d", sentCount)
	}
}

func TestRelayMedia_RelayOnlyModeZeroBlossomRequests(t *testing.T) {
	origServers := media.DefaultBlossomServers
	t.Cleanup(func() { media.DefaultBlossomServers = origServers })

	var blossomHits atomic.Int32
	blossomSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		blossomHits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer blossomSrv.Close()
	media.DefaultBlossomServers = []string{blossomSrv.URL}

	relay := newMockMediaRelay(t)
	sender := makeTestClientWithRelay(t, relay.url)
	sender.SetMediaTransportMode(MediaTransportRelayOnly)

	tmpDir := t.TempDir()
	srcPath := filepath.Join(tmpDir, "direct_relay.mp4")
	plain := bytes.Repeat([]byte("RELAY-ONLY-"), 4000)
	_ = os.WriteFile(srcPath, plain, 0600)

	ref, err := sender.uploadMediaWithFallback(context.Background(), "sess_ronly", srcPath, "direct_relay.mp4", int64(len(plain)), plain, nil)
	if err != nil {
		t.Fatalf("relay_only upload failed: %v", err)
	}
	if !media.IsNostrMediaURL(ref.URL) {
		t.Fatalf("expected nostr-media:// URL in relay_only mode, got %q", ref.URL)
	}
	if blossomHits.Load() != 0 {
		t.Fatalf("expected 0 HTTP requests to Blossom in relay_only mode, got %d", blossomHits.Load())
	}
}

func TestRelayMedia_RecipientRecoveryAuthorizedAndNegativeSecurity(t *testing.T) {
	relay := newMockMediaRelay(t)
	alice := makeTestClientWithRelay(t, relay.url)
	bob := makeTestClientWithRelay(t, relay.url)
	charlie := makeTestClientWithRelay(t, relay.url)

	alicePK := hex.EncodeToString(alice.PubKeyBytes)
	bobPK := hex.EncodeToString(bob.PubKeyBytes)
	charliePK := hex.EncodeToString(charlie.PubKeyBytes)

	tmpDir := t.TempDir()
	srcPath := filepath.Join(tmpDir, "alice_clip.mp4")
	plain := bytes.Repeat([]byte("ALICE-TO-BOB-VIDEO-"), 3000) // ~57 KiB
	_ = os.WriteFile(srcPath, plain, 0600)

	msgID := "msg_alice_to_bob_1"
	origBlossomURL := "https://blocked-blossom.invalid/deadbeef#key=" + strings.Repeat("1", 64) + "&nonce=" + strings.Repeat("2", 24) + "&size=57000"

	// Record original outgoing message on Alice's side (sent to Bob)
	alice.ChatThreads[bobPK] = []*models.Message{
		{
			ID:     msgID,
			FromPK: alicePK,
			PeerPK: bobPK,
			IsE2E:  true,
			ImageAttachment: map[string]interface{}{
				"path": srcPath,
				"name": "alice_clip.mp4",
			},
			MediaAttachment: &models.MediaAttachment{
				URL:  origBlossomURL,
				Size: int64(len(plain)),
			},
		},
	}

	// Record incoming message on Bob's side (from Alice)
	bob.ChatThreads[alicePK] = []*models.Message{
		{
			ID:     msgID,
			FromPK: alicePK,
			PeerPK: alicePK,
			IsE2E:  true,
			MediaAttachment: &models.MediaAttachment{
				URL:  origBlossomURL,
				Size: int64(len(plain)),
			},
		},
	}

	// Capture Alice's outbound media_relay_ready signal and deliver it to Bob
	readyDelivered := make(chan struct{}, 1)
	alice.OnBroadcastEvent = func(ev *models.Event) {
		if ev == nil || ev.Kind != 4 {
			return
		}
		var plainJSON string
		var decErr error
		_ = bob.WithPrivKey(func(priv []byte) error {
			plainJSON, decErr = crypto.AEADDecrypt(priv, alice.PubKeyBytes, ev.Content, crypto.DefaultAEADDomain)
			return decErr
		})
		if decErr != nil {
			return
		}
		var pMap map[string]interface{}
		if json.Unmarshal([]byte(plainJSON), &pMap) == nil && pMap["media_relay_ready"] == true {
			bob.handleMediaRelayReady(alicePK, pMap)
			select {
			case readyDelivered <- struct{}{}:
			default:
			}
		}
	}

	// 1. Negative security test: unauthorized third-party Charlie requests Alice's file -> MUST be ignored!
	alice.handleMediaRelayRequest(charliePK, map[string]interface{}{
		"media_relay_request": true,
		"msg_id":              msgID,
	})
	time.Sleep(150 * time.Millisecond)
	relay.mu.Lock()
	charlieSent := len(relay.receivedIDs)
	relay.mu.Unlock()
	if charlieSent != 0 {
		t.Fatalf("unauthorized requester Charlie triggered %d chunk uploads (expected 0)", charlieSent)
	}

	// 2. Authorized request from Bob -> Alice uploads Kind 30101 chunks and sends media_relay_ready
	alice.handleMediaRelayRequest(bobPK, map[string]interface{}{
		"media_relay_request": true,
		"msg_id":              msgID,
	})

	select {
	case <-readyDelivered:
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for Alice's media_relay_ready signal")
	}

	// Verify Bob's message URL updated to nostr-media:// and Bob can download byte-for-byte
	updatedURL := bob.ChatThreads[alicePK][0].MediaAttachment.URL
	if !media.IsNostrMediaURL(updatedURL) {
		t.Fatalf("expected Bob's message URL to update to nostr-media://, got %q", updatedURL)
	}
	decPath, _, err := bob.DownloadRelayMediaToFile(context.Background(), updatedURL, nil)
	if err != nil {
		t.Fatalf("Bob failed to download recovered relay media: %v", err)
	}
	defer os.Remove(decPath)
	got, _ := os.ReadFile(decPath)
	if !bytes.Equal(got, plain) {
		t.Fatalf("Bob's recovered video does not match Alice's original file")
	}

	// 3. Deduplication test: immediate duplicate request from Bob must be ignored
	relay.mu.Lock()
	countAfterFirst := len(relay.receivedIDs)
	relay.mu.Unlock()
	alice.handleMediaRelayRequest(bobPK, map[string]interface{}{
		"media_relay_request": true,
		"msg_id":              msgID,
	})
	time.Sleep(150 * time.Millisecond)
	relay.mu.Lock()
	countAfterDup := len(relay.receivedIDs)
	relay.mu.Unlock()
	if countAfterDup != countAfterFirst {
		t.Fatalf("duplicate rapid request was not deduplicated: %d -> %d", countAfterFirst, countAfterDup)
	}
}

func TestRelayMedia_BlossomDownloadBlockedReturnsErrBlossomBlocked(t *testing.T) {
	c := makeTestClientWithRelay(t)
	c.TorMgr = &tor.TorManager{AllowDirectFallback: true, IsTorRunning: false}
	// Construct a valid Blossom v1 URL pointing to an unreachable host
	blockedURL := "http://127.0.0.1:1/deadbeef#key=" + strings.Repeat("a", 64) + "&nonce=" + strings.Repeat("b", 24) + "&size=1024&name=test.mp4"
	_, err := c.DownloadAndDecryptMediaWithConfirm(blockedURL, true, false, "", false)
	if !errors.Is(err, media.ErrBlossomBlocked) {
		t.Fatalf("expected media.ErrBlossomBlocked when Blossom is unreachable, got: %v", err)
	}
}

func TestRelayMedia_SortOrderAndBlackHoleReadBackDisqualification(t *testing.T) {
	// 1. Verify collectRelayURLsForMedia sorts: clean persistent < bulkThrottled persistent < ephemeral/restricted
	c := makeTestClientWithRelay(t)
	cleanURL := "wss://relay.notoshi.win"
	throttledURL := "wss://relay.damus.io"
	ephemeralURL := "wss://relay.snort.social"
	c.RelayConns[ephemeralURL] = &RelayConnection{URL: ephemeralURL}
	c.ConnectedRelays[ephemeralURL] = true
	c.RelayConns[throttledURL] = &RelayConnection{URL: throttledURL, bulkThrottledUntil: time.Now().Add(5 * time.Minute)}
	c.ConnectedRelays[throttledURL] = true
	c.RelayConns[cleanURL] = &RelayConnection{URL: cleanURL}
	c.ConnectedRelays[cleanURL] = true

	ordered := c.collectRelayURLsForMedia([]string{ephemeralURL, throttledURL, cleanURL})
	if len(ordered) != 3 {
		t.Fatalf("expected 3 relays, got %v", ordered)
	}
	if ordered[0] != cleanURL || ordered[1] != throttledURL || ordered[2] != ephemeralURL {
		t.Fatalf("unexpected relay priority order: got %v, want [%s, %s, %s]", ordered, cleanURL, throttledURL, ephemeralURL)
	}

	// 2. Verify a black-hole relay (ACKs OK:true without storing) fails chunk-0 REQ read-back and is disqualified.
	blackHoleRelay := newMockMediaRelay(t)
	blackHoleRelay.blackHole = true
	persistentRelay := newMockMediaRelay(t)

	sender := makeTestClientWithRelay(t, blackHoleRelay.url, persistentRelay.url)
	tmpDir := t.TempDir()
	srcPath := filepath.Join(tmpDir, "readback.bin")
	plain := bytes.Repeat([]byte("READBACK-VERIFY-"), 5000) // ~80 KiB (3 chunks)
	if err := os.WriteFile(srcPath, plain, 0600); err != nil {
		t.Fatalf("write src: %v", err)
	}

	ref, err := sender.UploadFileViaNostrRelays(context.Background(), "sess_readback", srcPath, "readback.bin", nil)
	if err != nil {
		t.Fatalf("UploadFileViaNostrRelays failed: %v", err)
	}
	parsed, err := media.ParseNostrMediaURL(ref.URL)
	if err != nil {
		t.Fatalf("ParseNostrMediaURL: %v", err)
	}
	for _, r := range parsed.Relays {
		if r == blackHoleRelay.url {
			t.Fatalf("black-hole relay %s should have been disqualified by chunk-0 read-back, got relays=%v", blackHoleRelay.url, parsed.Relays)
		}
	}
	if len(parsed.Relays) != 1 || parsed.Relays[0] != persistentRelay.url {
		t.Fatalf("expected only persistent relay %s in URL, got %v", persistentRelay.url, parsed.Relays)
	}

	receiver := makeTestClientWithRelay(t, persistentRelay.url)
	decPath, _, err := receiver.DownloadRelayMediaToFile(context.Background(), ref.URL, nil)
	if err != nil {
		t.Fatalf("download failed: %v", err)
	}
	defer os.Remove(decPath)
	got, _ := os.ReadFile(decPath)
	if !bytes.Equal(got, plain) {
		t.Fatalf("decrypted content mismatch after black-hole disqualification")
	}
}

func TestRelayMedia_MidBatchReconnectAndFailoverWithoutLosingConfirmed(t *testing.T) {
	// Subcase A: Single transient drop on sole relay -> automatic mid-batch reconnect succeeds in 1 call.
	t.Run("transient_drop_auto_reconnect", func(t *testing.T) {
		relay := newMockMediaRelay(t)
		var droppedOnce atomic.Bool
		relay.onEvent = func(ev *models.Event, seq int) (bool, string, bool) {
			if seq == 4 && !droppedOnce.Swap(true) {
				return false, "", true
			}
			return true, "", false
		}

		sender := makeTestClientWithRelay(t, relay.url)
		tmpDir := t.TempDir()
		srcPath := filepath.Join(tmpDir, "reconnect.bin")
		plain := bytes.Repeat([]byte("RECONNECT-MID-BATCH-"), 10000) // ~200 KiB (7 chunks)
		if err := os.WriteFile(srcPath, plain, 0600); err != nil {
			t.Fatalf("write src: %v", err)
		}

		ref, err := sender.UploadFileViaNostrRelays(context.Background(), "sess_reconn", srcPath, "reconnect.bin", nil)
		if err != nil {
			t.Fatalf("expected mid-batch reconnect to succeed automatically, got: %v", err)
		}
		if !droppedOnce.Load() {
			t.Fatalf("expected mid-batch disconnect hook to trigger")
		}

		receiver := makeTestClientWithRelay(t, relay.url)
		decPath, _, err := receiver.DownloadRelayMediaToFile(context.Background(), ref.URL, nil)
		if err != nil {
			t.Fatalf("download failed: %v", err)
		}
		defer os.Remove(decPath)
		got, _ := os.ReadFile(decPath)
		if !bytes.Equal(got, plain) {
			t.Fatalf("reassembled payload mismatch after mid-batch reconnect")
		}
	})

	// Subcase B: Relay 1 dies permanently mid-batch while relay 2..4 fill initial replica cap (3),
	// and backup relay 4 (unused during initial probe) is promoted mid-batch without losing confirmed chunks.
	t.Run("permanent_drop_promotes_unused_candidate", func(t *testing.T) {
		r1 := newMockMediaRelay(t)
		r2 := newMockMediaRelay(t)
		r3 := newMockMediaRelay(t)
		r4 := newMockMediaRelay(t) // 4th candidate, unused during initial probe (max replicas = 3)

		// r1, r2, r3 accept chunk 0..2 then die permanently mid-upload, forcing promotion of r4.
		killAfter2 := func(ev *models.Event, seq int) (bool, string, bool) {
			if seq > 2 {
				return false, "", true
			}
			return true, "", false
		}
		r1.onEvent = killAfter2
		r2.onEvent = killAfter2
		r3.onEvent = killAfter2

		sender := makeTestClientWithRelay(t)
		// Force deterministic candidate order: r1, r2, r3 first, r4 marked bulkThrottled so it stays 4th (unprobed initially).
		for _, u := range []string{r1.url, r2.url, r3.url} {
			sender.ConnectedRelays[u] = true
			sender.RelayConns[u] = &RelayConnection{URL: u}
		}
		sender.ConnectedRelays[r4.url] = true
		sender.RelayConns[r4.url] = &RelayConnection{URL: r4.url, bulkThrottledUntil: time.Now().Add(5 * time.Minute)}

		tmpDir := t.TempDir()
		srcPath := filepath.Join(tmpDir, "failover.bin")
		plain := bytes.Repeat([]byte("FAILOVER-CANDIDATE-"), 12000) // ~228 KiB (8 chunks)
		if err := os.WriteFile(srcPath, plain, 0600); err != nil {
			t.Fatalf("write src: %v", err)
		}

		ref, err := sender.UploadFileViaNostrRelays(context.Background(), "sess_failover", srcPath, "failover.bin", nil)
		if err != nil {
			t.Fatalf("expected mid-batch failover to unused candidate r4 to succeed, got: %v", err)
		}
		parsed, err := media.ParseNostrMediaURL(ref.URL)
		if err != nil {
			t.Fatalf("ParseNostrMediaURL: %v", err)
		}
		hasR4 := false
		for _, u := range parsed.Relays {
			if u == r4.url {
				hasR4 = true
			}
		}
		if !hasR4 {
			t.Fatalf("expected promoted failover relay r4 (%s) in final URL relays=%v", r4.url, parsed.Relays)
		}

		// Recipient fetches chunks split across initial relays and promoted failover relay r4
		receiver := makeTestClientWithRelay(t, r1.url, r2.url, r3.url, r4.url)
		decPath, _, err := receiver.DownloadRelayMediaToFile(context.Background(), ref.URL, nil)
		if err != nil {
			t.Fatalf("download across initial + failover relays failed: %v", err)
		}
		defer os.Remove(decPath)
		got, _ := os.ReadFile(decPath)
		if !bytes.Equal(got, plain) {
			t.Fatalf("decrypted payload mismatch after mid-batch relay failover")
		}
	})
}

func TestRelayMedia_EmergencySub16KBRotatedWSUploadAndDownload(t *testing.T) {
	// Simulate Russian TSPU DPI enforcing a strict 16 KiB (16384-byte) per-TCP-connection cap!
	relay := newMockMediaRelay(t)
	relay.maxConnBytes = 16 * 1024

	sender := makeTestClientWithRelay(t, relay.url)
	tmpDir := t.TempDir()
	srcPath := filepath.Join(tmpDir, "sub16kb_doc.bin")
	plain := bytes.Repeat([]byte("SUB16KB-DPI-BYPASS-PAYLOAD-"), 8000) // ~216 KiB (27 x 8 KiB chunks)
	if err := os.WriteFile(srcPath, plain, 0600); err != nil {
		t.Fatalf("write src: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	// 32 KiB probe (~44 KiB frame) gets immediately severed at 16 KiB -> auto-fallback to 8 KiB Sub-16KB rotated-WS mode.
	ref, err := sender.UploadFileViaNostrRelays(ctx, "sess_sub16", srcPath, "sub16kb_doc.bin", nil)
	if err != nil {
		t.Fatalf("expected emergency Sub-16KB upload to bypass 16 KiB per-connection cap, got: %v", err)
	}
	parsed, err := media.ParseNostrMediaURL(ref.URL)
	if err != nil {
		t.Fatalf("ParseNostrMediaURL: %v", err)
	}
	if parsed.ChunkSize != media.RelayMediaSub16KBChunkSize {
		t.Fatalf("expected Sub-16KB chunk size %d, got %d", media.RelayMediaSub16KBChunkSize, parsed.ChunkSize)
	}
	if parsed.TotalChunks < 20 {
		t.Fatalf("expected >= 20 chunks for ~216 KiB file at 8 KiB chunk size, got %d", parsed.TotalChunks)
	}

	// Recipient downloads end-to-end from the SAME 16 KiB-capped relay using single-chunk rotated-WS fetches.
	receiver := makeTestClientWithRelay(t, relay.url)
	decPath, decRef, err := receiver.DownloadRelayMediaToFile(ctx, ref.URL, nil)
	if err != nil {
		t.Fatalf("expected Sub-16KB rotated-WS download to bypass 16 KiB per-connection cap, got: %v", err)
	}
	defer os.Remove(decPath)

	got, err := os.ReadFile(decPath)
	if err != nil {
		t.Fatalf("read decrypted: %v", err)
	}
	if !bytes.Equal(got, plain) {
		t.Fatalf("decrypted Sub-16KB payload mismatch: got %d bytes, want %d bytes", len(got), len(plain))
	}
	if decRef.OriginalX != ref.OriginalX {
		t.Fatalf("SHA-256 mismatch: got %s, want %s", decRef.OriginalX, ref.OriginalX)
	}
}


