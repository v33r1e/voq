package client

import (
	"bufio"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	"nostr_bbs/pkg/models"
)

func TestLowPowerModeSubscriptions(t *testing.T) {
	c := &NostrClient{
		Running:        true,
		ChannelID:      "test_channel_id",
		PubKeyBytes:    []byte{0x01, 0x02, 0x03, 0x04, 0x05, 0x06, 0x07, 0x08, 0x01, 0x02, 0x03, 0x04, 0x05, 0x06, 0x07, 0x08, 0x01, 0x02, 0x03, 0x04, 0x05, 0x06, 0x07, 0x08, 0x01, 0x02, 0x03, 0x04, 0x05, 0x06, 0x07, 0x08},
		RelayConns:     make(map[string]*RelayConnection),
		isLowPowerMode: false,
	}

	rc := NewRelayConnection("wss://test.relay", c, nil)
	c.RelayConns[rc.URL] = rc

	// Simulate active subscriptions in normal mode
	rc.activeSubs["gecho_sub1"] = true
	rc.activeSubs["gechoe_sub2"] = true
	rc.activeSubs["gpres_sub3"] = true
	rc.activeSubs["guareas_sub4"] = true
	rc.activeSubs["gprof_sub5"] = true
	rc.activeSubs["gsent_sub6"] = true
	rc.activeSubs["gdm_sub7"] = true
	rc.activeSubs["gvoice_sub8"] = true

	if len(rc.activeSubs) != 8 {
		t.Fatalf("expected 8 active subs, got %d", len(rc.activeSubs))
	}

	// 1. Enter Low Power Mode
	c.EnterLowPowerMode()

	if !c.IsLowPowerMode() {
		t.Fatalf("expected c.IsLowPowerMode() == true")
	}

	// Verify only gdm_* and gvoice_* remain
	rc.mu.Lock()
	for sID := range rc.activeSubs {
		if !strings.HasPrefix(sID, "gdm_") && !strings.HasPrefix(sID, "gvoice_") {
			t.Errorf("unexpected non-DM/voice subscription in low power mode: %s", sID)
		}
	}
	if len(rc.activeSubs) != 2 {
		t.Errorf("expected exactly 2 active subs (dm & voice), got %d", len(rc.activeSubs))
	}
	rc.mu.Unlock()

	// 2. Exit Low Power Mode
	c.ExitLowPowerMode()

	if c.IsLowPowerMode() {
		t.Fatalf("expected c.IsLowPowerMode() == false")
	}
}

func TestLowPowerReadDeadlineAndPingReset(t *testing.T) {
	if got := readTimeoutForPing(240 * time.Second); got < 300*time.Second {
		t.Fatalf("expected low-power readTimeout >= 300s, got %v", got)
	}
	if got := readTimeoutForPing(60 * time.Second); got <= 60*time.Second {
		t.Fatalf("expected foreground readTimeout > 60s, got %v", got)
	}

	c := &NostrClient{
		Running:         true,
		RelayConns:      make(map[string]*RelayConnection),
		ConnectedRelays: map[string]bool{"wss://read.relay": true},
		isLowPowerMode:  false,
	}
	rc := NewRelayConnection("wss://read.relay", c, nil)
	c.RelayConns[rc.URL] = rc

	serverConn, clientConn := net.Pipe()
	defer serverConn.Close()
	defer clientConn.Close()
	go io.Copy(io.Discard, serverConn)

	ws := &WSConn{conn: clientConn, reader: bufio.NewReader(clientConn)}
	rc.WS = ws

	// Entering low-power mode must update WSConn readTimeout to >= 300s and signal pingResetChan
	c.EnterLowPowerMode()
	if got := ws.getReadTimeout(); got < 300*time.Second {
		t.Fatalf("expected WSConn readTimeout >= 300s after EnterLowPowerMode, got %v", got)
	}
	select {
	case <-rc.pingResetChan:
	default:
		t.Fatalf("expected pingResetChan to be signaled on EnterLowPowerMode")
	}

	// Verify ReadText respects dynamic SetReadTimeout (no spurious timeout when custom timeout is set)
	ws.SetReadTimeout(120 * time.Millisecond)
	errCh := make(chan error, 1)
	go func() {
		_, err := ws.ReadText()
		errCh <- err
	}()
	select {
	case err := <-errCh:
		t.Fatalf("ReadText returned early before 120ms deadline: %v", err)
	case <-time.After(40 * time.Millisecond):
	}

	// Exiting low-power mode must reset readTimeout back to foreground (< 300s) and signal pingResetChan
	c.ExitLowPowerMode()
	if got := ws.getReadTimeout(); got >= 300*time.Second {
		t.Fatalf("expected foreground WSConn readTimeout < 300s after ExitLowPowerMode, got %v", got)
	}
	select {
	case <-rc.pingResetChan:
	default:
		t.Fatalf("expected pingResetChan to be signaled on ExitLowPowerMode")
	}
}

func TestLowPowerOptionBNonReadRelaySuspension(t *testing.T) {
	c := &NostrClient{
		Running:    true,
		RelayConns: make(map[string]*RelayConnection),
		ConnectedRelays: map[string]bool{
			"wss://relay.damus.io":     true,
			"wss://relay.primal.net":   true,
			"wss://custom.write.relay": true,
		},
		isLowPowerMode: false,
	}

	readRC1 := NewRelayConnection("wss://relay.damus.io", c, nil)
	readRC2 := NewRelayConnection("wss://relay.primal.net", c, nil)
	writeRC := NewRelayConnection("wss://custom.write.relay", c, nil)
	readRC1.LatencyMs = 20
	readRC2.LatencyMs = 30
	writeRC.LatencyMs = 200
	c.RelayConns[readRC1.URL] = readRC1
	c.RelayConns[readRC2.URL] = readRC2
	c.RelayConns[writeRC.URL] = writeRC

	s1, c1 := net.Pipe()
	defer s1.Close()
	defer c1.Close()
	go io.Copy(io.Discard, s1)
	s2, c2 := net.Pipe()
	defer s2.Close()
	defer c2.Close()
	go io.Copy(io.Discard, s2)
	s3, c3 := net.Pipe()
	defer s3.Close()
	defer c3.Close()
	go io.Copy(io.Discard, s3)

	readRC1.WS = &WSConn{conn: c1, reader: bufio.NewReader(c1)}
	readRC2.WS = &WSConn{conn: c2, reader: bufio.NewReader(c2)}
	writeRC.WS = &WSConn{conn: c3, reader: bufio.NewReader(c3)}

	c.EnterLowPowerMode()

	if readRC1.IsLowPowerSuspended() || readRC2.IsLowPowerSuspended() {
		t.Fatalf("expected read relays NOT to be suspended in low-power mode")
	}
	if !writeRC.IsLowPowerSuspended() {
		t.Fatalf("expected non-read relay to be suspended in low-power mode")
	}
	writeRC.mu.Lock()
	writeWS := writeRC.WS
	writeRC.mu.Unlock()
	if writeWS != nil {
		t.Fatalf("expected non-read relay WS to be closed (nil) in low-power mode")
	}

	// On-demand BroadcastEvent must wake suspended non-read relay
	ev := &models.Event{ID: "0123456789abcdef", Kind: 1, Content: "hello"}
	c.BroadcastEvent(ev)
	if writeRC.IsLowPowerSuspended() {
		t.Fatalf("expected BroadcastEvent to wake suspended non-read relay")
	}

	// Re-suspend via low-power, then ExitLowPowerMode must wake it too
	writeRC.SuspendForLowPower()
	if !writeRC.IsLowPowerSuspended() {
		t.Fatalf("expected writeRC to be suspended")
	}
	c.ExitLowPowerMode()
	if writeRC.IsLowPowerSuspended() {
		t.Fatalf("expected ExitLowPowerMode to wake suspended non-read relay")
	}
}

func TestWorkerLoopSuspendedEventDrivenWakeup(t *testing.T) {
	url := "wss://suspended-worker-test.invalid"
	UnsuspendRelay(url)
	defer UnsuspendRelay(url)

	rc := NewRelayConnection(url, nil, nil)
	rc.SuspendForLowPower()

	done := make(chan struct{})
	go func() {
		rc.workerLoop()
		close(done)
	}()

	// 1. Put relay in 1-hour suspension and wake from low-power -> it should enter the single-timer wait
	SuspendRelay(url, 1*time.Hour, "test suspension")
	rc.WakeFromLowPower()
	time.Sleep(25 * time.Millisecond)

	// 2. Calling Reconnect() must immediately wake the 1-hour suspension timer and unsuspend the relay
	rc.Reconnect()
	deadline := time.Now().Add(300 * time.Millisecond)
	for time.Now().Before(deadline) && IsRelaySuspended(url) {
		time.Sleep(5 * time.Millisecond)
	}
	if IsRelaySuspended(url) {
		t.Fatalf("expected Reconnect() to immediately wake and clear relay suspension without 5s polling delay")
	}

	// 3. Re-suspend for low power and verify Close() exits workerLoop immediately
	rc.SuspendForLowPower()
	rc.Close()
	select {
	case <-done:
	case <-time.After(500 * time.Millisecond):
		t.Fatalf("expected workerLoop to exit immediately upon Close()")
	}
}

func TestWSConnKeepaliveDefersPingOnInboundTraffic(t *testing.T) {
	serverConn, clientConn := net.Pipe()
	defer serverConn.Close()
	defer clientConn.Close()
	go io.Copy(io.Discard, clientConn)

	ws := &WSConn{conn: clientConn, reader: bufio.NewReader(clientConn)}
	interval := 240 * time.Second

	// 1. With no inbound frames, NextKeepaliveDelay must not defer ping
	if delay, deferred := ws.NextKeepaliveDelay(interval); deferred || delay != interval {
		t.Fatalf("expected no deferral before any inbound frame, got delay=%v deferred=%v", delay, deferred)
	}

	// 2. Send an unmasked WebSocket text frame from server -> ReadText records lastRecvTime
	payload := `["EOSE","gdm_1234"]`
	frame := append([]byte{0x81, byte(len(payload))}, []byte(payload)...)
	go func() {
		_, _ = serverConn.Write(frame)
	}()
	msg, err := ws.ReadText()
	if err != nil || msg != payload {
		t.Fatalf("ReadText failed: msg=%q err=%v", msg, err)
	}
	if ws.GetLastRecvTime().IsZero() {
		t.Fatalf("expected ReadText to record non-zero lastRecvTime")
	}

	// 3. Simulate inbound frame received 100s ago within a 240s interval -> must defer by ~140s
	ws.mu.Lock()
	ws.lastRecvTime = time.Now().Add(-100 * time.Second)
	ws.mu.Unlock()
	delay, deferred := ws.NextKeepaliveDelay(interval)
	if !deferred {
		t.Fatalf("expected NextKeepaliveDelay to defer ping when inbound traffic arrived 100s ago")
	}
	if delay < 135*time.Second || delay > 145*time.Second {
		t.Fatalf("expected deferred delay around 140s, got %v", delay)
	}

	// 4. Simulate inbound frame older than interval (250s ago) -> must not defer
	ws.mu.Lock()
	ws.lastRecvTime = time.Now().Add(-250 * time.Second)
	ws.mu.Unlock()
	if _, deferred2 := ws.NextKeepaliveDelay(interval); deferred2 {
		t.Fatalf("expected NextKeepaliveDelay NOT to defer when last inbound frame is older than interval")
	}
}

func TestLowPowerWaitIntervalAndIdleWorkers(t *testing.T) {
	c := &NostrClient{
		Running:             true,
		RelayConns:          make(map[string]*RelayConnection),
		ConnectedRelays:     make(map[string]bool),
		outboxPendingEvents: make(map[string]*models.Event),
		outboxWakeChan:      make(chan struct{}, 1),
	}

	// 1. In low-power mode, waitIntervalOrLowPower must pause timer and block on modeChangeChan
	c.EnterLowPowerMode()
	timer := time.NewTimer(20 * time.Millisecond)
	defer timer.Stop()

	fired := make(chan bool, 1)
	go func() {
		fired <- c.waitIntervalOrLowPower(timer, 20*time.Millisecond)
	}()

	select {
	case res := <-fired:
		t.Fatalf("waitIntervalOrLowPower fired while in low-power mode: %v", res)
	case <-time.After(60 * time.Millisecond):
	}

	// 2. Exiting low-power mode resumes timer and fires after interval
	c.ExitLowPowerMode()
	select {
	case res := <-fired:
		if !res {
			t.Fatalf("expected waitIntervalOrLowPower to return true after ExitLowPowerMode")
		}
	case <-time.After(300 * time.Millisecond):
		t.Fatalf("expected waitIntervalOrLowPower to fire after ExitLowPowerMode")
	}

	// 3. startOutboxWorker blocks on outboxWakeChan when idle and exits cleanly on Close()
	outboxDone := make(chan struct{})
	go func() {
		c.startOutboxWorker()
		close(outboxDone)
	}()
	c.WakeOutboxWorker()
	time.Sleep(20 * time.Millisecond)

	c.Close()
	select {
	case <-outboxDone:
	case <-time.After(300 * time.Millisecond):
		t.Fatalf("expected startOutboxWorker to exit cleanly on Close()")
	}
}
