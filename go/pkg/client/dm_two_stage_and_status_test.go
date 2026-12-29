package client

import (
	"bytes"
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"nostr_bbs/pkg/media"
	"nostr_bbs/pkg/models"
	"nostr_bbs/pkg/storage"
	"nostr_bbs/pkg/tor"
)

func createTestPhotoFile(t *testing.T, dir, name string, w, h int) (string, []byte) {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, color.RGBA{
				R: uint8((x*3 + y) % 256),
				G: uint8((y*5 + x*2) % 256),
				B: uint8((x ^ y) % 256),
				A: 255,
			})
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 92}); err != nil {
		t.Fatalf("jpeg encode: %v", err)
	}
	raw := buf.Bytes()
	if len(raw) <= MaxInlineImageBytes {
		t.Fatalf("test photo unexpectedly too small (%d bytes <= %d)", len(raw), MaxInlineImageBytes)
	}
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, raw, 0600); err != nil {
		t.Fatalf("write photo: %v", err)
	}
	return p, raw
}

func TestTwoStageDMImage_TripleHybridGiftWrapUnder15KiBAndCoexistence(t *testing.T) {
	origServers := media.DefaultBlossomServers
	origPreflight := media.BlossomPreflightTimeout
	t.Cleanup(func() {
		media.DefaultBlossomServers = origServers
		media.BlossomPreflightTimeout = origPreflight
		media.ResetBlossomHealthCache()
	})
	media.ResetBlossomHealthCache()
	media.BlossomPreflightTimeout = 2 * time.Second

	// In-process mock Blossom server storing uploaded encrypted blobs by SHA-256.
	var blobMu sync.Mutex
	blobs := make(map[string][]byte)
	blossomSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodHead:
			if strings.HasSuffix(r.URL.Path, "/upload") {
				w.WriteHeader(http.StatusOK)
				return
			}
			sumHex := strings.TrimPrefix(r.URL.Path, "/")
			blobMu.Lock()
			_, exists := blobs[sumHex]
			blobMu.Unlock()
			if exists {
				w.WriteHeader(http.StatusOK)
			} else {
				w.WriteHeader(http.StatusNotFound)
			}
		case http.MethodPut:
			body, _ := io.ReadAll(r.Body)
			sum := sha256.Sum256(body)
			sumHex := hex.EncodeToString(sum[:])
			blobMu.Lock()
			blobs[sumHex] = body
			blobMu.Unlock()
			resp := map[string]interface{}{
				"url":    "http://" + r.Host + "/" + sumHex,
				"sha256": sumHex,
				"size":   len(body),
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(resp)
		case http.MethodGet:
			sumHex := strings.TrimPrefix(r.URL.Path, "/")
			blobMu.Lock()
			data, ok := blobs[sumHex]
			blobMu.Unlock()
			if !ok {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(data)
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	}))
	defer blossomSrv.Close()

	runCase := func(t *testing.T, name string, useBlossom bool, enableRatchet bool) {
		t.Helper()
		t.Run(name, func(t *testing.T) {
			media.ResetBlossomHealthCache()
			mockRelay := newMockMediaRelay(t)
			if useBlossom {
				media.DefaultBlossomServers = []string{blossomSrv.URL}
			} else {
				media.DefaultBlossomServers = []string{"http://127.0.0.1:1"}
				media.BlossomPreflightTimeout = 150 * time.Millisecond
			}

			aliceNick := fmt.Sprintf("ts_alice_%d", time.Now().UnixNano()%1000000)
			bobNick := fmt.Sprintf("ts_bob_%d", time.Now().UnixNano()%1000000)
			t.Cleanup(func() {
				storage.DeleteLocalProfile(aliceNick)
				storage.DeleteLocalProfile(bobNick)
			})

			cAlice, err := NewNostrClient(aliceNick, "NETMAIL", false)
			if err != nil {
				t.Fatalf("init Alice: %v", err)
			}
			defer cAlice.Close()
			cBob, err := NewNostrClient(bobNick, "NETMAIL", false)
			if err != nil {
				t.Fatalf("init Bob: %v", err)
			}
			defer cBob.Close()

			// Use nil TorMgr for direct in-process mock Blossom HTTP server (skips SSRF loopback block in test).
			cAlice.TorMgr = nil
			cBob.TorMgr = nil

			// Connect mock Nostr relay for Kind 30101 fallback case.
			cAlice.mu.Lock()
			cAlice.ConnectedRelays[mockRelay.url] = true
			cAlice.RelayConns[mockRelay.url] = &RelayConnection{URL: mockRelay.url}
			cAlice.mu.Unlock()
			cBob.mu.Lock()
			cBob.ConnectedRelays[mockRelay.url] = true
			cBob.RelayConns[mockRelay.url] = &RelayConnection{URL: mockRelay.url}
			cBob.mu.Unlock()

			alicePK := cAlice.Storage.Config.PubHex
			bobPK := cBob.Storage.Config.PubHex
			cAlice.Storage.AddContact(bobNick, bobPK, "friend")
			cBob.Storage.AddContact(aliceNick, alicePK, "friend")

			// Exchange full triple-hybrid PQC keys (ML-KEM-768 + HQC-128).
			cAlice.SetPeerPQKey(bobPK, cBob.PQEncKeyBytes)
			cAlice.SetPeerPQ2Key(bobPK, cBob.PQ2Alg, cBob.PQ2EncKeyBytes)
			cBob.SetPeerPQKey(alicePK, cAlice.PQEncKeyBytes)
			cBob.SetPeerPQ2Key(alicePK, cAlice.PQ2Alg, cAlice.PQ2EncKeyBytes)

			var baselineRatchetWireLen int
			if enableRatchet {
				// Establish a real Double Ratchet session via init -> reply -> Alice's DH+PQ turn.
				initDelivered := make(chan *models.Event, 4)
				cAlice.OnBroadcastEvent = func(ev *models.Event) {
					if ev != nil && ev.Kind == models.KIND_GIFT_WRAP {
						initDelivered <- ev
					}
				}
				cAlice.RatchetMgr.MarkPeerSupported(bobPK, true)
				cBob.RatchetMgr.MarkPeerSupported(alicePK, true)
				if ok, msg := cAlice.PostMessage(bobPK, "", "init ratchet", true, "", ""); !ok {
					t.Fatalf("init DM failed: %s", msg)
				}
				select {
				case gw := <-initDelivered:
					cBob.HandleIncomingEvent(gw)
				case <-time.After(3 * time.Second):
					t.Fatal("timed out waiting for init ratchet Gift Wrap")
				}
				replyDelivered := make(chan *models.Event, 4)
				cBob.OnBroadcastEvent = func(ev *models.Event) {
					if ev != nil && ev.Kind == models.KIND_GIFT_WRAP {
						replyDelivered <- ev
					}
				}
				if ok, msg := cBob.PostMessage(alicePK, "", "ack ratchet", true, "", ""); !ok {
					t.Fatalf("reply DM failed: %s", msg)
				}
				select {
				case gw := <-replyDelivered:
					cAlice.HandleIncomingEvent(gw)
				case <-time.After(3 * time.Second):
					t.Fatal("timed out waiting for reply ratchet Gift Wrap")
				}
				// Alice sends a baseline short text message on the active triple-hybrid ratchet chain.
				if ok, msg := cAlice.PostMessage(bobPK, "", "sending photo next", true, "", ""); !ok {
					t.Fatalf("pre-photo DM failed: %s", msg)
				}
				select {
				case gw := <-initDelivered:
					baseWire, _ := json.Marshal([]interface{}{"EVENT", gw})
					baselineRatchetWireLen = len(baseWire)
					cBob.HandleIncomingEvent(gw)
				case <-time.After(3 * time.Second):
					t.Fatal("timed out waiting for pre-photo Gift Wrap")
				}
				if !cAlice.RatchetMgr.HasActiveSession(bobPK) {
					t.Fatal("expected Alice to have an active Double Ratchet session with Bob")
				}
			} else {
				cAlice.RatchetMgr = nil
				cBob.RatchetMgr = nil
			}

			// Create a high-res photo (> MaxInlineImageBytes = 5500 B).
			photoPath, origBytes := createTestPhotoFile(t, t.TempDir(), "mountain_photo.jpg", 640, 480)
			if len(origBytes) < 20000 {
				t.Fatalf("expected realistic test photo >= 20 KiB, got %d bytes", len(origBytes))
			}

			gwCh := make(chan *models.Event, 4)
			cAlice.OnBroadcastEvent = func(ev *models.Event) {
				if ev != nil && ev.Kind == models.KIND_GIFT_WRAP {
					gwCh <- ev
				}
			}

			ok, msg := cAlice.PostMessage(bobPK, "", "Check out this photo!", true, "", photoPath)
			if !ok {
				t.Fatalf("PostMessage with photo failed: %s", msg)
			}

			var gw *models.Event
			select {
			case gw = <-gwCh:
			case <-time.After(10 * time.Second):
				t.Fatal("timed out waiting for outbound Kind 1059 Gift Wrap")
			}

			// Verify outer Gift Wrap is genuine triple-hybrid (pq_ct + pq2_ct).
			hasPQ1Tag, hasPQ2Tag := false, false
			for _, tag := range gw.Tags {
				if len(tag) >= 2 && tag[0] == "pq_ct" {
					hasPQ1Tag = true
				}
				if len(tag) >= 3 && tag[0] == "pq2_ct" {
					hasPQ2Tag = true
				}
			}
			if !hasPQ1Tag || !hasPQ2Tag {
				t.Fatalf("expected triple-hybrid Gift Wrap tags (pq_ct=%v, pq2_ct=%v)", hasPQ1Tag, hasPQ2Tag)
			}

			// CRITICAL INVARIANT:
			// - Triple-hybrid WrapGiftPQ2 wire frame MUST be strictly < 15 KiB (15360 bytes)!
			// - When PQ2 Double Ratchet is also active (whose protocol header carries 13.5 KiB of pending
			//   ML-KEM+HQC ratchet keys inside every chain message), the two-stage image envelope must add
			//   minimal bounded overhead (<= 4 KiB) over a plain text PQ2 ratchet message instead of ~90 KiB.
			wireJSON, err := json.Marshal([]interface{}{"EVENT", gw})
			if err != nil {
				t.Fatalf("marshal wire EVENT: %v", err)
			}
			if !enableRatchet {
				t.Logf("[%s] Triple-hybrid Gift Wrap wire size = %d bytes (orig photo = %d bytes)", name, len(wireJSON), len(origBytes))
				if len(wireJSON) >= 15*1024 {
					t.Fatalf("triple-hybrid Gift Wrap wire size %d bytes >= 15 KiB (15360)", len(wireJSON))
				}
			} else {
				delta := len(wireJSON) - baselineRatchetWireLen
				t.Logf("[%s] PQ2 Ratchet Gift Wrap wire size = %d bytes (baseline text = %d, delta = %+d, orig photo = %d)",
					name, len(wireJSON), baselineRatchetWireLen, delta, len(origBytes))
				if delta > 4096 {
					t.Fatalf("expected two-stage image overhead over PQ2 ratchet baseline <= 4096 B, got %+d B", delta)
				}
			}

			// Deliver Gift Wrap to Bob and assert BOTH preview (ImageAttachment) AND full-quality media (MediaAttachment) coexist!
			cBob.HandleIncomingEvent(gw)
			bobMsgs := cBob.GetChatMessages(alicePK)
			if len(bobMsgs) == 0 {
				t.Fatal("Bob did not receive DM")
			}
			gotMsg := bobMsgs[len(bobMsgs)-1]
			if gotMsg.ImageAttachment == nil {
				t.Fatal("expected Bob's received DM to contain Stage 1 inline ImageAttachment preview")
			}
			previewURI, _ := gotMsg.ImageAttachment["data"].(string)
			if !strings.HasPrefix(previewURI, "data:image/") {
				t.Fatalf("expected data:image/* preview URI, got %q", previewURI[:min(40, len(previewURI))])
			}
			if rawPreview, ok := gotMsg.ImageAttachment["raw_bytes"].([]byte); !ok || len(rawPreview) == 0 || len(rawPreview) > MaxInlineImageBytes {
				t.Fatalf("expected decoded inline preview in (0, %d] bytes, got %d", MaxInlineImageBytes, len(rawPreview))
			}

			if gotMsg.MediaAttachment == nil || gotMsg.MediaAttachment.URL == "" {
				t.Fatal("expected Bob's received DM to ALSO contain Stage 2 MediaAttachment.URL for full-quality image")
			}
			if useBlossom && !media.IsBlossomMediaURL(gotMsg.MediaAttachment.URL) {
				t.Fatalf("expected Blossom URL in Blossom mode, got %q", gotMsg.MediaAttachment.URL)
			}
			if !useBlossom && !media.IsNostrMediaURL(gotMsg.MediaAttachment.URL) {
				t.Fatalf("expected nostr-media:// URL in relay fallback mode, got %q", gotMsg.MediaAttachment.URL)
			}

			// Verify Bob can download & decrypt the full-quality Stage 2 image!
			if useBlossom {
				dlCtx := tor.WithTrustedLocalService(context.Background())
				decBytes, _, dlErr := media.DownloadAndDecryptMedia(dlCtx, cBob.TorMgr, gotMsg.MediaAttachment.URL)
				if dlErr != nil {
					t.Fatalf("Bob failed to download Stage 2 Blossom full image: %v", dlErr)
				}
				if len(decBytes) <= MaxInlineImageBytes {
					t.Fatalf("expected Stage 2 downloaded image to be higher-quality (> %d B), got %d B", MaxInlineImageBytes, len(decBytes))
				}
			} else {
				decPath, _, dlErr := cBob.DownloadRelayMediaToFile(context.Background(), gotMsg.MediaAttachment.URL, nil)
				if dlErr != nil {
					t.Fatalf("Bob failed to download Stage 2 Kind 30101 full image: %v", dlErr)
				}
				defer os.Remove(decPath)
				decBytes, _ := os.ReadFile(decPath)
				if len(decBytes) <= MaxInlineImageBytes {
					t.Fatalf("expected Stage 2 relay image to be full-size (> %d B), got %d B", MaxInlineImageBytes, len(decBytes))
				}
			}
		})
	}

	runCase(t, "blossom_triple_hybrid_no_ratchet", true, false)
	runCase(t, "blossom_triple_hybrid_with_ratchet", true, true)
	runCase(t, "relay_fallback_triple_hybrid_no_ratchet", false, false)
}

// mockStatusRelay is an in-process Nostr WS relay whose OK behavior can be toggled
// dynamically per event kind to test honest pending -> sent transitions.
type mockStatusRelay struct {
	srv      *httptest.Server
	url      string
	mu       sync.Mutex
	onEvent  func(ev *models.Event) (sendOK bool, okVal bool, msg string)
	seenEvs  []*models.Event
}

func newMockStatusRelay(t *testing.T, handler func(ev *models.Event) (sendOK bool, okVal bool, msg string)) *mockStatusRelay {
	t.Helper()
	sr := &mockStatusRelay{onEvent: handler}
	sr.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := r.Header.Get("Sec-WebSocket-Key")
		if key == "" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		hj, ok := w.(http.Hijacker)
		if !ok {
			return
		}
		conn, rw, err := hj.Hijack()
		if err != nil {
			return
		}
		defer conn.Close()

		h := sha1.Sum([]byte(key + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"))
		accept := base64.StdEncoding.EncodeToString(h[:])
		_, _ = rw.WriteString("HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: " + accept + "\r\n\r\n")
		_ = rw.Flush()

		writeText := func(s string) error {
			b := []byte(s)
			var hdr []byte
			hdr = append(hdr, 0x81)
			if len(b) < 126 {
				hdr = append(hdr, byte(len(b)))
			} else {
				hdr = append(hdr, 126, byte(len(b)>>8), byte(len(b)))
			}
			if _, err := conn.Write(hdr); err != nil {
				return err
			}
			_, err := conn.Write(b)
			return err
		}

		br := rw.Reader
		for {
			_ = conn.SetReadDeadline(time.Now().Add(15 * time.Second))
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
				// Reply PONG
				_, _ = conn.Write([]byte{0x8A, 0x00})
				continue
			}

			var raw []json.RawMessage
			if json.Unmarshal(payload, &raw) != nil || len(raw) < 2 {
				continue
			}
			var cmd string
			_ = json.Unmarshal(raw[0], &cmd)
			switch cmd {
			case "REQ":
				var subID string
				_ = json.Unmarshal(raw[1], &subID)
				eose, _ := json.Marshal([]interface{}{"EOSE", subID})
				_ = writeText(string(eose))
			case "EVENT":
				var ev models.Event
				if json.Unmarshal(raw[1], &ev) != nil {
					continue
				}
				sr.mu.Lock()
				evCopy := ev
				sr.seenEvs = append(sr.seenEvs, &evCopy)
				fn := sr.onEvent
				sr.mu.Unlock()
				if fn != nil {
					sendOK, okVal, msg := fn(&evCopy)
					if sendOK {
						resp, _ := json.Marshal([]interface{}{"OK", ev.ID, okVal, msg})
						_ = writeText(string(resp))
					}
				}
			}
		}
	}))
	sr.url = "ws://" + strings.TrimPrefix(sr.srv.URL, "http://")
	t.Cleanup(sr.srv.Close)
	return sr
}

func connectTestClientToMockStatusRelay(t *testing.T, c *NostrClient, relayURL string) {
	t.Helper()
	c.TorMgr = &tor.TorManager{AllowDirectFallback: true, IsTorRunning: false}
	rc := NewRelayConnection(relayURL, c, c.TorMgr)
	c.mu.Lock()
	c.RelayConns[relayURL] = rc
	c.mu.Unlock()
	rc.Start()
	t.Cleanup(func() { rc.Close() })

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if c.GetConnectedRelaysCount() > 0 && rc.IsConnected() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("client failed to connect to mock relay %s within 5s", relayURL)
}

func TestHonestPendingToSentStatus_DMAndPublicPosts(t *testing.T) {
	t.Run("dm_rejected_or_dropped_stays_pending_then_flips_sent_on_retry", func(t *testing.T) {
		var allowPersistent atomic.Bool
		sr := newMockStatusRelay(t, func(ev *models.Event) (bool, bool, string) {
			if ev.Kind == models.KIND_GIFT_WRAP {
				if allowPersistent.Load() {
					return true, true, ""
				}
				// Connected relay rejects with transient error (no OK:true).
				return true, false, "blocked: temporary storage error"
			}
			// Ignore ephemeral Kind 20004 as well here.
			return false, false, ""
		})

		prof := fmt.Sprintf("honest_dm_%d", time.Now().UnixNano())
		t.Cleanup(func() { storage.DeleteLocalProfile(prof) })
		c, err := NewNostrClient(prof, "NETMAIL", false)
		if err != nil {
			t.Fatalf("init client: %v", err)
		}
		defer c.Close()

		connectTestClientToMockStatusRelay(t, c, sr.url)
		if c.GetConnectedRelaysCount() == 0 {
			t.Fatal("expected connected relay count > 0")
		}

		_, peerPK, err := media.GenerateEphemeralBlossomKey()
		if err != nil {
			t.Fatalf("keygen: %v", err)
		}
		c.Storage.AddContact("Bob", peerPK, "friend")

		ok, msg := c.PostMessage(peerPK, "", "Must stay pending until persistent OK:true", true, "", "")
		if !ok {
			t.Fatalf("PostMessage failed: %s", msg)
		}

		msgs := c.GetChatMessages(peerPK)
		if len(msgs) != 1 {
			t.Fatalf("expected 1 DM in thread, got %d", len(msgs))
		}
		if msgs[0].Status != "pending" {
			t.Fatalf("expected DM status 'pending' when connected relay rejected event, got %q", msgs[0].Status)
		}
		if !c.IsEventPending(msgs[0].ID) {
			t.Fatalf("expected IsEventPending(%s) == true", msgs[0].ID)
		}

		// Now relay begins accepting Kind 1059 -> clear 4s throttle and retry outbox -> MUST transition status to "sent"!
		allowPersistent.Store(true)
		c.outboxMu.Lock()
		c.outboxLastSent = make(map[string]time.Time)
		c.outboxMu.Unlock()
		c.RetryPendingOutbox()

		deadline := time.Now().Add(4 * time.Second)
		for time.Now().Before(deadline) {
			cur := c.GetChatMessages(peerPK)
			c.mu.RLock()
			st, id := "", ""
			if len(cur) == 1 && cur[0] != nil {
				st, id = cur[0].Status, cur[0].ID
			}
			c.mu.RUnlock()
			if st == "sent" && !c.IsEventPending(id) {
				break
			}
			time.Sleep(25 * time.Millisecond)
		}
		cur := c.GetChatMessages(peerPK)
		c.mu.RLock()
		finalSt := cur[0].Status
		c.mu.RUnlock()
		if finalSt != "sent" {
			t.Fatalf("expected DM status to transition from 'pending' to 'sent' after persistent OK:true, got %q", finalSt)
		}

		// Verify SQLite also persisted status == "sent".
		allMsgs, err := c.Storage.LoadAllMessages()
		if err != nil {
			t.Fatalf("LoadAllMessages: %v", err)
		}
		foundDB := false
		for _, m := range allMsgs["NETMAIL"] {
			if m != nil && m.ID == cur[0].ID {
				foundDB = true
				if m.Status != "sent" {
					t.Fatalf("expected SQLite DM status 'sent', got %q", m.Status)
				}
			}
		}
		if !foundDB {
			t.Fatal("sent DM not found in SQLite NETMAIL area")
		}
	})

	t.Run("dm_ephemeral_only_ack_does_not_mark_durable_sent", func(t *testing.T) {
		var sawEphemeralAck atomic.Bool
		var allowPersistent atomic.Bool
		sr := newMockStatusRelay(t, func(ev *models.Event) (bool, bool, string) {
			if ev.Kind == models.KIND_EPHEMERAL_DM {
				sawEphemeralAck.Store(true)
				return true, true, ""
			}
			if ev.Kind == models.KIND_GIFT_WRAP {
				if allowPersistent.Load() {
					return true, true, ""
				}
				// Drop persistent Kind 1059 silently (simulating 16 KiB stall / black-hole).
				return false, false, ""
			}
			return false, false, ""
		})

		prof := fmt.Sprintf("honest_eph_%d", time.Now().UnixNano())
		t.Cleanup(func() { storage.DeleteLocalProfile(prof) })
		c, err := NewNostrClient(prof, "NETMAIL", false)
		if err != nil {
			t.Fatalf("init client: %v", err)
		}
		defer c.Close()

		connectTestClientToMockStatusRelay(t, c, sr.url)
		_, peerPK, err := media.GenerateEphemeralBlossomKey()
		if err != nil {
			t.Fatalf("keygen: %v", err)
		}
		c.Storage.AddContact("Carol", peerPK, "friend")

		ok, msg := c.PostMessage(peerPK, "", "Ephemeral OK must NOT lie as sent", true, "", "")
		if !ok {
			t.Fatalf("PostMessage failed: %s", msg)
		}

		// Wait briefly to confirm relay actually sent OK:true for Kind 20004.
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) && !sawEphemeralAck.Load() {
			time.Sleep(15 * time.Millisecond)
		}
		if !sawEphemeralAck.Load() {
			t.Fatal("expected mock relay to receive and ACK companion Kind 20004 event")
		}

		msgs := c.GetChatMessages(peerPK)
		if len(msgs) != 1 {
			t.Fatalf("expected 1 DM, got %d", len(msgs))
		}
		if msgs[0].Status != "pending" {
			t.Fatalf("ephemeral Kind 20004 OK:true MUST NOT mark durable DM as 'sent', got %q", msgs[0].Status)
		}
		if !c.IsEventPending(msgs[0].ID) {
			t.Fatal("durable Kind 1059 event must remain pending in outbox after ephemeral-only ACK")
		}

		// Once persistent Kind 1059 gets OK:true on retry, it transitions to "sent".
		allowPersistent.Store(true)
		c.outboxMu.Lock()
		c.outboxLastSent = make(map[string]time.Time)
		c.outboxMu.Unlock()
		c.RetryPendingOutbox()
		deadline = time.Now().Add(4 * time.Second)
		for time.Now().Before(deadline) {
			cur := c.GetChatMessages(peerPK)
			c.mu.RLock()
			st := ""
			if len(cur) == 1 && cur[0] != nil {
				st = cur[0].Status
			}
			c.mu.RUnlock()
			if st == "sent" {
				return
			}
			time.Sleep(25 * time.Millisecond)
		}
		c.mu.RLock()
		gotSt := c.GetChatMessages(peerPK)[0].Status
		c.mu.RUnlock()
		t.Fatalf("expected DM to become 'sent' once persistent Kind 1059 was confirmed, got %q", gotSt)
	})

	t.Run("public_post_connected_relay_drops_stays_pending_then_flips_sent", func(t *testing.T) {
		var allowPost atomic.Bool
		sr := newMockStatusRelay(t, func(ev *models.Event) (bool, bool, string) {
			if ev.Kind == 42 || ev.Kind == 1 {
				if allowPost.Load() {
					return true, true, ""
				}
				return false, false, "" // silent drop / stall
			}
			return false, false, ""
		})

		prof := fmt.Sprintf("honest_pub_%d", time.Now().UnixNano())
		t.Cleanup(func() { storage.DeleteLocalProfile(prof) })
		c, err := NewNostrClientWithNetwork(prof, models.TestDefaultArea, false, models.BBS_NETWORK_TAG)
		if err != nil {
			t.Fatalf("init client: %v", err)
		}
		defer c.Close()

		connectTestClientToMockStatusRelay(t, c, sr.url)

		ok, res := c.PostMessage("All", "Honest Public Topic", "Hello stalled relay", false, "", "")
		if !ok {
			t.Fatalf("PostMessage failed: %s", res)
		}

		findPostInfo := func() (string, string, bool) {
			c.mu.RLock()
			defer c.mu.RUnlock()
			for _, m := range c.AreaRawMessages[c.Area] {
				if m != nil && m.Subj == "Honest Public Topic" {
					return m.ID, m.Status, true
				}
			}
			return "", "", false
		}

		_, postStatus, found := findPostInfo()
		if !found {
			t.Fatal("posted public message not found")
		}
		if postStatus != "pending" {
			t.Fatalf("expected public post status 'pending' when connected relay stalled without OK, got %q", postStatus)
		}

		allowPost.Store(true)
		c.outboxMu.Lock()
		c.outboxLastSent = make(map[string]time.Time)
		c.outboxMu.Unlock()
		c.RetryPendingOutbox()

		deadline := time.Now().Add(4 * time.Second)
		for time.Now().Before(deadline) {
			if id, st, ok := findPostInfo(); ok && st == "sent" && !c.IsEventPending(id) {
				return
			}
			time.Sleep(25 * time.Millisecond)
		}
		_, finalSt, _ := findPostInfo()
		t.Fatalf("expected public post to transition to 'sent' after retry OK:true, got %q", finalSt)
	})
}
