package client

import (
	"bufio"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"nostr_bbs/pkg/crypto"
	"nostr_bbs/pkg/models"
	"nostr_bbs/pkg/updater"
)

func TestBulkStallDetectionDemotesAndRecovers(t *testing.T) {
	c := &NostrClient{
		Running:         true,
		ChannelID:       "chan_bulk_stall",
		PubKeyBytes:     make([]byte, 32),
		RelayConns:      make(map[string]*RelayConnection),
		ConnectedRelays: make(map[string]bool),
		NetworkKey:      models.BBS_NETWORK_TAG,
	}

	rCF := NewRelayConnection("wss://relay.primal.net", c, nil)
	rCF.LatencyMs = 40
	rHetzner := NewRelayConnection("wss://nostr.data.haus", c, nil)
	rHetzner.LatencyMs = 50
	rClean1 := NewRelayConnection("wss://relay.notoshi.win", c, nil)
	rClean1.LatencyMs = 120
	rClean2 := NewRelayConnection("wss://relay.nostr.wirednet.jp", c, nil)
	rClean2.LatencyMs = 130

	for _, rc := range []*RelayConnection{rCF, rHetzner, rClean1, rClean2} {
		c.RelayConns[rc.URL] = rc
		c.ConnectedRelays[rc.URL] = true
	}

	// Initially, lowest RTT Tier 0 relays (primal & data.haus) are selected.
	initial := c.SelectReadRelays(2)
	if len(initial) != 2 || initial[0] != rCF.URL || initial[1] != rHetzner.URL {
		t.Fatalf("expected initial read pool [%s, %s], got %v", rCF.URL, rHetzner.URL, initial)
	}

	// Simulate ~16 KiB DPI stall on rCF and rHetzner while subscriptions await EOSE.
	for _, stalled := range []*RelayConnection{rCF, rHetzner} {
		stalled.mu.Lock()
		stalled.activeSubs["gecho_00000000"] = true
		stalled.mu.Unlock()
		stalled.RecordConnBytes(16197, 512)
		if !stalled.RecordBulkStallIfApplicable(errors.New("i/o timeout")) {
			t.Fatalf("expected RecordBulkStallIfApplicable to detect ~16 KiB stall on %s", stalled.URL)
		}
		if !stalled.IsBulkThrottled() {
			t.Fatalf("expected %s to be marked bulkThrottled", stalled.URL)
		}
	}

	// SelectReadRelays must immediately demote throttled relays and promote clean non-throttled relays.
	afterStall := c.SelectReadRelays(2)
	if len(afterStall) != 2 || afterStall[0] != rClean1.URL || afterStall[1] != rClean2.URL {
		t.Fatalf("expected read pool to migrate to clean relays [%s, %s], got %v", rClean1.URL, rClean2.URL, afterStall)
	}

	// Verify mid-frame 0-RX / high-TX (OS TCP send buffer > 22 KiB) stall also triggers demotion.
	rMidFrame := NewRelayConnection("wss://nostr.oxtr.dev", c, nil)
	rMidFrame.mu.Lock()
	rMidFrame.activeSubs["gdm_00000000"] = true
	rMidFrame.mu.Unlock()
	rMidFrame.RecordConnBytes(0, 48*1024)
	if !rMidFrame.RecordBulkStallIfApplicable(errors.New("i/o timeout")) || !rMidFrame.IsBulkThrottled() {
		t.Fatalf("expected 0-RX / high-TX EOSE timeout stall on %s to mark bulkThrottled", rMidFrame.URL)
	}

	// Outbound TX > 32 KiB alone MUST NOT clear bulk-throttle (local TCP send buffer absorbs writes on dead flows).
	rCF.RecordConnBytes(0, 64*1024)
	if !rCF.IsBulkThrottled() {
		t.Fatalf("expected TX-only >32 KiB NOT to clear bulk throttle penalty on %s", rCF.URL)
	}

	// Once a previously throttled relay cleanly receives > 32 KiB, penalty clears and normal RTT scoring resumes.
	rCF.RecordConnBytes(40*1024, 0)
	if rCF.IsBulkThrottled() {
		t.Fatalf("expected %s bulk throttle penalty to clear after >32 KiB clean RX transfer", rCF.URL)
	}
	afterRecovery := c.SelectReadRelays(2)
	if afterRecovery[0] != rCF.URL {
		t.Fatalf("expected recovered low-RTT core relay %s to return to read pool, got %v", rCF.URL, afterRecovery)
	}
}

func TestUpdaterSubscriptionUniversalAndPrioritized(t *testing.T) {
	c := &NostrClient{
		Running:         true,
		ChannelID:       "chan_upd_prio",
		PubKeyBytes:     []byte{0xaa, 0xbb, 0xcc, 0xdd, 0x01, 0x02, 0x03, 0x04, 0x05, 0x06, 0x07, 0x08, 0x09, 0x0a, 0x0b, 0x0c, 0x0d, 0x0e, 0x0f, 0x10, 0x11, 0x12, 0x13, 0x14, 0x15, 0x16, 0x17, 0x18, 0x19, 0x1a, 0x1b, 0x1c},
		RelayConns:      make(map[string]*RelayConnection),
		ConnectedRelays: make(map[string]bool),
		NetworkKey:      models.BBS_NETWORK_TAG,
	}

	rRead1 := NewRelayConnection("wss://relay.notoshi.win", c, nil)
	rRead1.LatencyMs = 40
	rRead2 := NewRelayConnection("wss://relay.nostr.wirednet.jp", c, nil)
	rRead2.LatencyMs = 50
	rStandby := NewRelayConnection("wss://relay.snort.social", c, nil)
	rStandby.LatencyMs = 20 // Tier 2 standby relay

	for _, rc := range []*RelayConnection{rRead1, rRead2, rStandby} {
		c.RelayConns[rc.URL] = rc
		c.ConnectedRelays[rc.URL] = true
	}

	var readReqs [][]interface{}
	rRead1.sendRawFunc = func(msg interface{}) error {
		if arr, ok := msg.([]interface{}); ok {
			readReqs = append(readReqs, arr)
		}
		return nil
	}
	var standbyReqs [][]interface{}
	rStandby.sendRawFunc = func(msg interface{}) error {
		if arr, ok := msg.([]interface{}); ok {
			standbyReqs = append(standbyReqs, arr)
		}
		return nil
	}

	rRead1.SubscribeArea(c.ChannelID, c.PubKeyBytes)
	rStandby.SubscribeArea(c.ChannelID, c.PubKeyBytes)

	// 1. Verify Read Relay sends gupd_ BEFORE gdm_, gdir_, gecho_, gprof_, and includes both ManifestDTag and EndpointsDTag.
	updPos, dmPos, dirPos, echoPos := -1, -1, -1, -1
	var sawManifestDTag, sawEndpointsDTag bool
	for idx, req := range readReqs {
		if len(req) < 3 || req[0] != "REQ" {
			continue
		}
		subID, _ := req[1].(string)
		switch {
		case strings.HasPrefix(subID, "gupd_"):
			updPos = idx
			if fm, ok := req[2].(map[string]interface{}); ok {
				if dTags, ok := fm["#d"].([]string); ok {
					for _, dt := range dTags {
						if dt == updater.ManifestDTag {
							sawManifestDTag = true
						}
						if dt == updater.EndpointsDTag {
							sawEndpointsDTag = true
						}
					}
				}
			}
		case strings.HasPrefix(subID, "gdm_"):
			dmPos = idx
		case strings.HasPrefix(subID, "gdir_"):
			dirPos = idx
		case strings.HasPrefix(subID, "gecho_"):
			echoPos = idx
		}
	}
	if updPos < 0 {
		t.Fatalf("expected gupd_ subscription on read relay")
	}
	if !sawManifestDTag || !sawEndpointsDTag {
		t.Fatalf("expected gupd_ #d to include both %q and %q", updater.ManifestDTag, updater.EndpointsDTag)
	}
	if (dmPos >= 0 && updPos > dmPos) || (dirPos >= 0 && updPos > dirPos) || (echoPos >= 0 && updPos > echoPos) {
		t.Fatalf("expected gupd_ (pos=%d) before gdm_(%d), gdir_(%d), gecho_(%d)", updPos, dmPos, dirPos, echoPos)
	}

	// 2. Verify Standby Relay issues one-shot upd_chk_ for Kind 30099 (ManifestDTag + EndpointsDTag).
	sawStandbyUpd := false
	for _, req := range standbyReqs {
		if len(req) >= 3 && req[0] == "REQ" {
			subID, _ := req[1].(string)
			if strings.HasPrefix(subID, "upd_chk_") {
				sawStandbyUpd = true
			}
		}
	}
	if !sawStandbyUpd {
		t.Fatalf("expected standby relay to issue one-shot upd_chk_ Kind 30099 query, got reqs: %v", standbyReqs)
	}

	// 3. Verify cooldown expiry recovers bulk-throttled relay automatically.
	rRead1.MarkBulkThrottled(50 * time.Millisecond)
	if !rRead1.IsBulkThrottled() {
		t.Fatalf("expected rRead1 to be bulk throttled immediately after mark")
	}
	time.Sleep(70 * time.Millisecond)
	if rRead1.IsBulkThrottled() {
		t.Fatalf("expected rRead1 bulk throttle to expire after cooldown")
	}
}

func startMockUpdaterRelay(t *testing.T, manifestEv *models.Event, stallAtBytes int, onClose func(subID string)) string {
	t.Helper()
	writeWSFrame := func(conn net.Conn, text string) (int, error) {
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
			return 0, err
		}
		n, err := conn.Write(b)
		return len(hdr) + n, err
	}

	readWSFrame := func(br *bufio.Reader) (string, error) {
		b0, err := br.ReadByte()
		if err != nil {
			return "", err
		}
		b1, err := br.ReadByte()
		if err != nil {
			return "", err
		}
		opcode := b0 & 0x0F
		masked := (b1 & 0x80) != 0
		pLen := uint64(b1 & 0x7F)
		switch pLen {
		case 126:
			var ext [2]byte
			if _, err := io.ReadFull(br, ext[:]); err != nil {
				return "", err
			}
			pLen = uint64(binary.BigEndian.Uint16(ext[:]))
		case 127:
			var ext [8]byte
			if _, err := io.ReadFull(br, ext[:]); err != nil {
				return "", err
			}
			pLen = binary.BigEndian.Uint64(ext[:])
		}
		var mask [4]byte
		if masked {
			if _, err := io.ReadFull(br, mask[:]); err != nil {
				return "", err
			}
		}
		payload := make([]byte, pLen)
		if _, err := io.ReadFull(br, payload); err != nil {
			return "", err
		}
		if masked {
			for i := range payload {
				payload[i] ^= mask[i%4]
			}
		}
		if opcode == 8 {
			return "", io.EOF
		}
		return string(payload), nil
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := r.Header.Get("Sec-WebSocket-Key")
		hj, ok := w.(http.Hijacker)
		if !ok || key == "" {
			w.WriteHeader(http.StatusBadRequest)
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

		testPriv := []byte{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16, 17, 18, 19, 20, 21, 22, 23, 24, 25, 26, 27, 28, 29, 30, 31, 32}
		bytesSent := 0
		for {
			_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
			msg, err := readWSFrame(rw.Reader)
			if err != nil {
				return
			}
			var arr []json.RawMessage
			if err := json.Unmarshal([]byte(msg), &arr); err != nil || len(arr) < 2 {
				continue
			}
			var verb string
			_ = json.Unmarshal(arr[0], &verb)
			switch verb {
			case "CLOSE":
				var subID string
				_ = json.Unmarshal(arr[1], &subID)
				if onClose != nil {
					onClose(subID)
				}
			case "REQ":
				var subID string
				_ = json.Unmarshal(arr[1], &subID)
				if strings.HasPrefix(subID, "upd_chk_") || strings.HasPrefix(subID, "gupd_") {
					evJSON, _ := json.Marshal([]interface{}{"EVENT", subID, manifestEv})
					n, _ := writeWSFrame(conn, string(evJSON))
					bytesSent += n
					eoseJSON, _ := json.Marshal([]interface{}{"EOSE", subID})
					n, _ = writeWSFrame(conn, string(eoseJSON))
					bytesSent += n
				} else if strings.HasPrefix(subID, "gecho_") && stallAtBytes > 0 {
					// Stream backfill events until hitting ~16 KiB DPI cutoff, then drop connection before EOSE.
					for bytesSent < stallAtBytes {
						filler := crypto.MustSignEventForTest(&models.Event{
							Kind:      42,
							CreatedAt: time.Now().Unix(),
							Content:   strings.Repeat("A", 2048),
						}, testPriv)
						evJSON, _ := json.Marshal([]interface{}{"EVENT", subID, filler})
						n, err := writeWSFrame(conn, string(evJSON))
						if err != nil {
							return
						}
						bytesSent += n
					}
					// Simulate ~16 KiB DPI flow stall / abrupt close while gecho_ still awaits EOSE.
					return
				}
			}
		}
	}))
	t.Cleanup(srv.Close)
	return "ws://" + strings.TrimPrefix(srv.URL, "http://")
}

func TestMockRelay_StandbyDeliversUpdateAndReadRelay16KBStallDeliversPrioritizedManifest(t *testing.T) {
	origCh := models.BuildChannel
	models.BuildChannel = models.BuildChannelProd
	defer func() { models.BuildChannel = origCh }()

	origCode, origName := updater.GetCurrentAppVersion()
	updater.SetCurrentAppVersion(80, "1.0.80")
	defer updater.SetCurrentAppVersion(origCode, origName)

	now := time.Now().Unix()
	manifest := (&UpdateManifestBuilder{
		VersionCode: 89,
		VersionName: "1.0.89",
		Now:         now,
	}).Build(t)
	_, manifestContent, manifestTags, err := updater.ManifestToNostrEvent(manifest)
	if err != nil {
		t.Fatalf("ManifestToNostrEvent failed: %v", err)
	}
	testPriv := []byte{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16, 17, 18, 19, 20, 21, 22, 23, 24, 25, 26, 27, 28, 29, 30, 31, 32}
	manifestEv := crypto.MustSignEventForTest(&models.Event{
		Kind:      updater.ManifestNostrKind,
		CreatedAt: now,
		Tags:      manifestTags,
		Content:   manifestContent,
	}, testPriv)

	// Part A: Standby relay delivers Kind 30099 on upd_chk_ and receives CLOSE on EOSE.
	var standbyClosedMu sync.Mutex
	standbyClosedSub := ""
	standbyURL := startMockUpdaterRelay(t, manifestEv, 0, func(subID string) {
		if strings.HasPrefix(subID, "upd_chk_") {
			standbyClosedMu.Lock()
			standbyClosedSub = subID
			standbyClosedMu.Unlock()
		}
	})

	cStandby := &NostrClient{
		Running:         true,
		ChannelID:       "chan_standby_upd",
		PubKeyBytes:     make([]byte, 32),
		RelayConns:      make(map[string]*RelayConnection),
		ConnectedRelays: make(map[string]bool),
		NetworkKey:      models.VOQNetworkKey,
		updateChunks:    make(map[string]*updater.ChunkPayload),
	}
	// Put two faster dummy core relays in ConnectedRelays so standbyURL is NOT a Read Relay.
	dummy1 := NewRelayConnection("wss://relay.notoshi.win", cStandby, nil)
	dummy1.LatencyMs = 10
	dummy2 := NewRelayConnection("wss://relay.nostr.wirednet.jp", cStandby, nil)
	dummy2.LatencyMs = 15
	cStandby.RelayConns[dummy1.URL] = dummy1
	cStandby.ConnectedRelays[dummy1.URL] = true
	cStandby.RelayConns[dummy2.URL] = dummy2
	cStandby.ConnectedRelays[dummy2.URL] = true

	rcStandby := NewRelayConnection(standbyURL, cStandby, nil)
	rcStandby.LatencyMs = 200
	cStandby.RelayConns[standbyURL] = rcStandby
	rcStandby.Start()
	defer rcStandby.Close()

	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		m := cStandby.GetLatestUpdateManifest()
		standbyClosedMu.Lock()
		closed := standbyClosedSub
		standbyClosedMu.Unlock()
		if m != nil && m.VersionCode == 89 && closed != "" {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if m := cStandby.GetLatestUpdateManifest(); m == nil || m.VersionCode != 89 {
		t.Fatalf("expected standby relay to deliver Kind 30099 v1.0.89 manifest, got %+v", m)
	}
	standbyClosedMu.Lock()
	closedSub := standbyClosedSub
	standbyClosedMu.Unlock()
	if !strings.HasPrefix(closedSub, "upd_chk_") {
		t.Fatalf("expected standby relay to CLOSE one-shot upd_chk_ after EOSE, got %q", closedSub)
	}

	// Part B: Read Relay stalling at ~16 KiB still delivers prioritized Kind 30099 BEFORE stall
	// and gets marked bulk-throttled so SelectReadRelays demotes it.
	// Use a stall cutoff slightly above the manifest frame size (~16-20 KiB band) to verify both delivery and stall detection.
	stallCutoff := len(manifestContent) + 2500
	if stallCutoff < 12000 {
		stallCutoff = 16000
	}
	if stallCutoff > 21000 {
		stallCutoff = 21000
	}
	stallingReadURL := startMockUpdaterRelay(t, manifestEv, stallCutoff, nil)
	cRead := &NostrClient{
		Running:         true,
		ChannelID:       "chan_read_stall_upd",
		PubKeyBytes:     make([]byte, 32),
		RelayConns:      make(map[string]*RelayConnection),
		ConnectedRelays: make(map[string]bool),
		NetworkKey:      models.VOQNetworkKey,
		updateChunks:    make(map[string]*updater.ChunkPayload),
	}
	rcStall := NewRelayConnection(stallingReadURL, cRead, nil)
	rcStall.LatencyMs = 20
	cRead.RelayConns[stallingReadURL] = rcStall
	rcStall.Start()
	defer rcStall.Close()

	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		m := cRead.GetLatestUpdateManifest()
		if m != nil && m.VersionCode == 89 && rcStall.IsBulkThrottled() {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if m := cRead.GetLatestUpdateManifest(); m == nil || m.VersionCode != 89 {
		t.Fatalf("expected 16 KiB-stalling Read Relay to still deliver prioritized Kind 30099 manifest, got %+v", m)
	}
	if !rcStall.IsBulkThrottled() {
		t.Fatalf("expected Read Relay that dropped at ~16 KiB during gecho_ backfill to be marked bulkThrottled")
	}
}

func TestBulkStall_SkipOutboxFlushAndIgnoreEphemeralReject(t *testing.T) {
	// 1. Benign ephemeral-kind rejections (like wirednet.jp blocking Kind 20004 live-companion)
	//    must NOT be treated as relay failures that increment RecentRejects.
	benign := []string{
		"duplicate: have this event",
		"blocked: blocked event by ephemeral kind range: 20004",
		"ephemeral: will not be stored",
		"blocked: kind 20002 not supported",
	}
	for _, msg := range benign {
		if !isBenignRelayRejectMessage(strings.ToLower(msg)) {
			t.Fatalf("expected %q to be classified as benign reject", msg)
		}
	}
	realRejects := []string{
		"rate-limited: slow down",
		"restricted: auth required",
		"invalid: bad signature",
		"blocked: pubkey banned",
	}
	for _, msg := range realRejects {
		if isBenignRelayRejectMessage(strings.ToLower(msg)) {
			t.Fatalf("expected %q NOT to be classified as benign reject", msg)
		}
	}

	// 2. Bulk-throttled relays MUST skip FlushRecentOutboundEvents on reconnect so they
	//    do not blast >16 KiB bursts into a fresh DPI-throttled TCP socket every 10s.
	c := &NostrClient{
		Running:         true,
		RelayConns:      make(map[string]*RelayConnection),
		ConnectedRelays: make(map[string]bool),
	}
	ev := &models.Event{
		ID:        strings.Repeat("a", 64),
		Kind:      1059,
		CreatedAt: time.Now().Unix(),
		Content:   strings.Repeat("x", 32*1024),
	}
	c.recordRecentOutboundEvent(ev)

	rc := NewRelayConnection("wss://nostr.oxtr.dev", c, nil)
	rc.Running = true
	var flushed int
	rc.sendRawFunc = func(v interface{}) error {
		flushed++
		return nil
	}
	rc.MarkBulkThrottled(30 * time.Minute)
	rc.FlushRecentOutboundEvents()
	if flushed != 0 {
		t.Fatalf("expected bulk-throttled relay to skip FlushRecentOutboundEvents, got %d flushed events", flushed)
	}

	// Once penalty clears, flush works normally again.
	rc.ClearBulkThrottled()
	rc.FlushRecentOutboundEvents()
	if flushed != 1 {
		t.Fatalf("expected non-throttled relay to flush 1 unacked event, got %d", flushed)
	}

	// 3. sendRaw write error on a bulk-throttled relay MUST NOT set forceImmediateReconnect.
	c1, c2 := net.Pipe()
	_ = c1.Close() // force immediate write error
	_ = c2.Close()
	rcWrite := NewRelayConnection("wss://nostr.data.haus", c, nil)
	rcWrite.Running = true
	rcWrite.MarkBulkThrottled(30 * time.Minute)
	rcWrite.WS = &WSConn{conn: c1}
	_ = rcWrite.sendRaw([]interface{}{"EVENT", ev})
	rcWrite.mu.Lock()
	forced := rcWrite.forceImmediateReconnect
	rcWrite.mu.Unlock()
	if forced {
		t.Fatalf("expected bulk-throttled write error NOT to set forceImmediateReconnect")
	}
}


