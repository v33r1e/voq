package tor

import (
	"context"
	"net"
	"strings"
	"testing"
	"time"

	"nostr_bbs/pkg/logger"
)

func TestTorManagerAndOnionDetection(t *testing.T) {
	if !IsOnionAddress("http://relay777.onion:8080") {
		t.Fatalf("Failed to detect valid .onion URL")
	}
	if IsOnionAddress("wss://relay.damus.io") {
		t.Fatalf("False positive on .onion check")
	}

	tm := NewTorManager(false)
	defer tm.Close()
	if tm.CheckTorAvailability() {
		t.Logf("Tor is ACTIVE on system: proxy=%s", tm.ProxyAddr)
	} else {
		t.Logf("Tor is INACTIVE on system: proxy=%s", tm.ProxyAddr)
	}
}

func TestTorManagerDirectFallback(t *testing.T) {
	tm := NewTorManager(false)
	defer tm.Close()
	tm.SetAllowDirectFallback(false)
	if tm.IsDirectFallbackAllowed() {
		t.Fatalf("expected direct fallback to be false")
	}
	tm.SetAllowDirectFallback(true)
	if !tm.IsDirectFallbackAllowed() {
		t.Fatalf("expected direct fallback to be true")
	}
}

func TestBuildProbeCandidatesExcludesWhonixOnAndroidAndNonWhonixNetworks(t *testing.T) {
	_, homeCIDR, _ := net.ParseCIDR("192.168.1.50/24")
	homeAddrs := []net.Addr{
		&net.IPNet{IP: net.ParseIP("192.168.1.50"), Mask: homeCIDR.Mask},
	}
	_, whonixCIDR, _ := net.ParseCIDR("10.152.152.11/18")
	whonixAddrs := []net.Addr{
		&net.IPNet{IP: net.ParseIP("10.152.152.11"), Mask: whonixCIDR.Mask},
	}

	// 1. Android must never include 10.152.152.10 even if Whonix address is passed
	androidCands := buildProbeCandidates("android", whonixAddrs)
	for _, c := range androidCands {
		if strings.HasPrefix(c, "10.152.152.10:") {
			t.Fatalf("Android probe candidates must not include Whonix gateway, got %s", c)
		}
	}

	// 2. Non-Android without Whonix subnet interface must not include 10.152.152.10
	linuxHomeCands := buildProbeCandidates("linux", homeAddrs)
	for _, c := range linuxHomeCands {
		if strings.HasPrefix(c, "10.152.152.10:") {
			t.Fatalf("Non-Whonix network must not include Whonix gateway, got %s", c)
		}
	}

	// 3. Non-Android WITH Whonix subnet interface must include 10.152.152.10
	linuxWhonixCands := buildProbeCandidates("linux", whonixAddrs)
	foundWhonix := false
	for _, c := range linuxWhonixCands {
		if c == "10.152.152.10:9050" {
			foundWhonix = true
			break
		}
	}
	if !foundWhonix {
		t.Fatalf("Expected Whonix gateway candidate when local Whonix interface is present, got %v", linuxWhonixCands)
	}
}

func TestProbeTorLogsOnlyOnStateChange(t *testing.T) {
	tm := &TorManager{}
	_ = tm.ProbeTor()

	countProbeLogs := func() int {
		cnt := 0
		for _, line := range logger.GetRecentLogs() {
			if strings.Contains(line, "[TOR_PROBE") {
				cnt++
			}
		}
		return cnt
	}

	initialCount := countProbeLogs()
	// Repeated probes with unchanged state must not emit additional TOR_PROBE log lines
	_ = tm.ProbeTor()
	_ = tm.ProbeTor()
	afterCount := countProbeLogs()
	if afterCount != initialCount {
		t.Fatalf("Expected TOR_PROBE log count to stay %d on unchanged state, got %d", initialCount, afterCount)
	}
}

func TestTorManagerCloseAndLowPowerMode(t *testing.T) {
	tm := NewTorManager(false)

	// Verify foreground intervals (30s when running, 60s when not running)
	tm.mu.Lock()
	tm.IsTorRunning = false
	tm.mu.Unlock()
	if got := tm.nextPollInterval(); got != 60*time.Second {
		t.Fatalf("expected 60s poll interval when Tor is not running, got %v", got)
	}
	tm.mu.Lock()
	tm.IsTorRunning = true
	tm.mu.Unlock()
	if got := tm.nextPollInterval(); got != 30*time.Second {
		t.Fatalf("expected 30s poll interval when Tor is running, got %v", got)
	}

	// Entering low-power mode must pause polling without triggering extra probes
	beforeLowPowerProbes := tm.probeCount.Load()
	tm.SetLowPowerMode(true)
	if !tm.IsLowPowerMode() || !tm.shouldPausePolling() {
		t.Fatalf("expected TorManager to pause polling in low-power mode")
	}
	time.Sleep(30 * time.Millisecond)
	if got := tm.probeCount.Load(); got != beforeLowPowerProbes {
		t.Fatalf("expected zero probes while in low-power mode, before=%d after=%d", beforeLowPowerProbes, got)
	}

	// Exiting low-power mode must immediately resume and trigger a health probe
	tm.SetLowPowerMode(false)
	deadline := time.Now().Add(500 * time.Millisecond)
	for time.Now().Before(deadline) && tm.probeCount.Load() == beforeLowPowerProbes {
		time.Sleep(5 * time.Millisecond)
	}
	if tm.probeCount.Load() <= beforeLowPowerProbes {
		t.Fatalf("expected immediate probe upon exiting low-power mode")
	}

	// Explicit user disable must also pause polling
	tm.SetEnabled(false, true)
	if !tm.shouldPausePolling() {
		t.Fatalf("expected polling to pause when Tor is explicitly disabled by user")
	}

	// Close() must terminate backgroundHealthLoop goroutine promptly and be idempotent
	tm.Close()
	tm.Close()
	select {
	case <-tm.loopDone:
	case <-time.After(500 * time.Millisecond):
		t.Fatalf("expected backgroundHealthLoop to exit after Close()")
	}
}

func TestTorManagerStrictTorOnly(t *testing.T) {
	tm := NewTorManager(false)
	defer tm.Close()

	// Normal mode allows toggling and direct fallback
	tm.SetAllowDirectFallback(true)
	if !tm.IsDirectFallbackAllowed() {
		t.Fatalf("expected direct fallback allowed in normal mode")
	}

	// Secret mode locks Tor ON and blocks AllowDirectFallback overrides
	tm.SetStrictTorOnly(true)
	if !tm.IsStrictTorOnly() {
		t.Fatalf("expected StrictTorOnly to be true")
	}
	if !tm.IsEnabled {
		t.Fatalf("expected IsEnabled locked true in StrictTorOnly")
	}
	if tm.IsDirectFallbackAllowed() {
		t.Fatalf("expected IsDirectFallbackAllowed to be false in StrictTorOnly")
	}

	tm.SetAllowDirectFallback(true)
	if tm.IsDirectFallbackAllowed() {
		t.Fatalf("expected SetAllowDirectFallback(true) to be ignored in StrictTorOnly")
	}

	tm.SetEnabled(false, true)
	if !tm.IsEnabled {
		t.Fatalf("expected SetEnabled(false) to be ignored in StrictTorOnly")
	}
	if !tm.Toggle() {
		t.Fatalf("expected Toggle() to remain true in StrictTorOnly")
	}

	// Simulate Tor daemon unreachable -> DialContext to non-loopback must fail closed
	tm.mu.Lock()
	tm.IsTorRunning = false
	tm.ProxyAddr = "127.0.0.1:59999"
	tm.mu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	if _, err := tm.DialContext(ctx, "tcp", "example.com:443"); err == nil {
		t.Fatalf("expected DialContext to fail closed in StrictTorOnly when Tor is unavailable")
	}
	httpClient := tm.GetHTTPClient(200 * time.Millisecond)
	if _, err := httpClient.Get("https://example.com"); err == nil {
		t.Fatalf("expected GetHTTPClient to fail closed in StrictTorOnly when Tor is unavailable")
	}

	// Switching back to normal mode restores configurability
	tm.SetStrictTorOnly(false)
	if tm.IsStrictTorOnly() {
		t.Fatalf("expected StrictTorOnly to be false")
	}
	tm.SetAllowDirectFallback(true)
	if !tm.IsDirectFallbackAllowed() {
		t.Fatalf("expected direct fallback allowed again after exiting StrictTorOnly")
	}
}

func TestTorDialContextRespectsDeadlineAndCancelOnDisable(t *testing.T) {
	// Start a mock SOCKS5 proxy that completes auth (05 00) and then stalls forever
	// on CONNECT — reproducing idle Tor Browser (DisableNetwork 1) on 127.0.0.1:9150.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen mock socks5: %v", err)
	}
	defer ln.Close()

	stopProxy := make(chan struct{})
	defer close(stopProxy)
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				buf := make([]byte, 3)
				if _, err := conn.Read(buf); err != nil {
					return
				}
				_, _ = conn.Write([]byte{0x05, 0x00})
				// Read CONNECT request then stall until peer closes or test ends
				req := make([]byte, 256)
				_, _ = conn.Read(req)
				<-stopProxy
			}(c)
		}
	}()

	tm := &TorManager{
		ProxyAddr:           ln.Addr().String(),
		IsEnabled:           true,
		IsTorRunning:        true,
		AllowDirectFallback: false,
		dialCancelCh:        make(chan struct{}),
	}

	// 1. DialContext MUST honor ctx timeout and fail promptly instead of hanging forever.
	start := time.Now()
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	if _, err := tm.DialContext(ctx, "tcp", "198.51.100.1:443"); err == nil {
		t.Fatalf("expected stalled SOCKS5 CONNECT to fail on ctx deadline")
	}
	if elapsed := time.Since(start); elapsed > 1500*time.Millisecond {
		t.Fatalf("DialContext hung for %v instead of honoring 200ms ctx deadline", elapsed)
	}

	// 2. Calling SetEnabled(false, true) MUST abort an in-flight stalled SOCKS5 handshake immediately.
	ctx2, cancel2 := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel2()
	errCh := make(chan error, 1)
	t0 := time.Now()
	go func() {
		_, err := tm.DialContext(ctx2, "tcp", "198.51.100.1:443")
		errCh <- err
	}()
	time.Sleep(80 * time.Millisecond)
	tm.SetEnabled(false, true)
	select {
	case err := <-errCh:
		if err == nil {
			t.Fatalf("expected in-flight SOCKS5 dial to abort with error when Tor disabled")
		}
		if elapsed := time.Since(t0); elapsed > 1500*time.Millisecond {
			t.Fatalf("in-flight SOCKS5 dial took %v to abort after SetEnabled(false)", elapsed)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("in-flight SOCKS5 dial did not abort after SetEnabled(false, true)")
	}
}

func TestTorDialContextImmediateCancelNoRaceWithReturnedConn(t *testing.T) {
	// Mock SOCKS5 proxy that completes handshake immediately and then echoes 4 bytes.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()

	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				auth := make([]byte, 3)
				if _, err := conn.Read(auth); err != nil {
					return
				}
				_, _ = conn.Write([]byte{0x05, 0x00})
				hdr := make([]byte, 5)
				if _, err := conn.Read(hdr); err != nil {
					return
				}
				domLen := int(hdr[4])
				rest := make([]byte, domLen+2)
				if _, err := conn.Read(rest); err != nil {
					return
				}
				// Reply succeeded with IPv4 0.0.0.0:0
				_, _ = conn.Write([]byte{0x05, 0x00, 0x00, 0x01, 0, 0, 0, 0, 0, 0})
				// Echo payload back to prove returned conn was NOT closed by watcher race.
				buf := make([]byte, 4)
				if n, err := conn.Read(buf); err == nil && n > 0 {
					_, _ = conn.Write(buf[:n])
				}
			}(c)
		}
	}()

	tm := &TorManager{
		ProxyAddr:           ln.Addr().String(),
		IsEnabled:           true,
		IsTorRunning:        true,
		AllowDirectFallback: false,
		dialCancelCh:        make(chan struct{}),
	}

	for i := 0; i < 40; i++ {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		conn, err := tm.DialContext(ctx, "tcp", "example.com:443")
		// Immediately cancel the dial-scoped context (matching dialRelayMediaWS / dialDiscoveryTLS).
		cancel()
		if err != nil {
			t.Fatalf("iter %d: DialContext failed: %v", i, err)
		}
		_ = conn.SetDeadline(time.Now().Add(time.Second))
		if _, err := conn.Write([]byte("PING")); err != nil {
			conn.Close()
			t.Fatalf("H7 iter %d: returned live conn write failed after immediate cancel(): %v", i, err)
		}
		resp := make([]byte, 4)
		if _, err := conn.Read(resp); err != nil || string(resp) != "PING" {
			conn.Close()
			t.Fatalf("H7 iter %d: returned live conn echo failed after immediate cancel(): resp=%q err=%v", i, string(resp), err)
		}
		_ = conn.Close()
	}
}



