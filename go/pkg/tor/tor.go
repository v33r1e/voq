package tor

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"nostr_bbs/pkg/logger"
)

var whonixSubnet = func() *net.IPNet {
	_, cidr, _ := net.ParseCIDR("10.152.152.0/18")
	return cidr
}()

func hasLocalWhonixInterface(goos string, addrs []net.Addr) bool {
	if goos == "android" || whonixSubnet == nil {
		return false
	}
	for _, a := range addrs {
		var ip net.IP
		switch v := a.(type) {
		case *net.IPNet:
			ip = v.IP
		case *net.IPAddr:
			ip = v.IP
		}
		if ip4 := ip.To4(); ip4 != nil && whonixSubnet.Contains(ip4) {
			return true
		}
	}
	return false
}

func buildProbeCandidates(goos string, ifaceAddrs []net.Addr) []string {
	var candidates []string
	if envProxy := os.Getenv("TOR_SOCKS_PROXY"); envProxy != "" {
		candidates = append(candidates, strings.TrimPrefix(envProxy, "socks5://"))
	}
	if envProxy := os.Getenv("SOCKS5_PROXY"); envProxy != "" {
		candidates = append(candidates, strings.TrimPrefix(envProxy, "socks5://"))
	}

	// 1. Standard local ports (9050 daemon/Orbot, 9150 Tor Browser, 9052 Orbot isolated)
	candidates = append(candidates, "127.0.0.1:9050", "127.0.0.1:9150", "127.0.0.1:9052")

	// 2. Whonix Gateway default SOCKS5 IPs and ports (only on non-Android hosts with a local Whonix interface)
	if hasLocalWhonixInterface(goos, ifaceAddrs) {
		candidates = append(candidates, "10.152.152.10:9105", "10.152.152.10:9050", "10.152.152.10:9150")
	}
	return candidates
}

type TorManager struct {
	mu                  sync.RWMutex
	ProxyAddr           string // e.g. "127.0.0.1:9050" or "127.0.0.1:9150"
	IsEnabled           bool
	IsTorRunning        bool
	AllowDirectFallback bool  // if Tor is not running, allow direct HTTPS connection if user approved
	StrictTorOnly       bool  // Secret mode: lock Tor ON, forbid direct fallback across all transports
	UserExplicitChoice  *bool // if set, user explicitly clicked Tor ON or OFF
	OnStateChange       func(isTorRunning, isEnabled bool)
	hasProbedOnce       bool
	lastProbedState     bool
	lowPower            bool
	stopChan            chan struct{}
	wakeChan            chan struct{}
	loopDone            chan struct{}
	dialCancelCh        chan struct{}
	closeOnce           sync.Once
	probeCount          atomic.Int64
	trackedTransports   []*http.Transport
}

func (tm *TorManager) abortInFlightDialsLocked() {
	if tm.dialCancelCh != nil {
		close(tm.dialCancelCh)
		tm.dialCancelCh = make(chan struct{})
	}
}

func NewTorManager(preferTor bool) *TorManager {
	tm := &TorManager{
		ProxyAddr:           "",
		IsEnabled:           preferTor,
		AllowDirectFallback: false, // Strict Fail-Closed Kill-Switch by default: never leak IP
		stopChan:            make(chan struct{}),
		wakeChan:            make(chan struct{}, 1),
		loopDone:            make(chan struct{}),
		dialCancelCh:        make(chan struct{}),
	}
	logger.Log("TOR", "Initializing Tor manager (preferTor=%v, Fail-Closed KillSwitch=ACTIVE)...", preferTor)
	// Synchronous probe on startup: check if Tor daemon is running on the system
	hasTor := tm.ProbeTor()
	if hasTor {
		// Priority policy: if Tor is running, automatically prioritize traffic through Tor
		tm.IsEnabled = true
		logger.Log("TOR", "🚀 Tor daemon detected (%s). Traffic priority switched to Tor", tm.ProxyAddr)
	} else if !preferTor {
		// If Tor is not running and wasn't explicitly forced, connect directly without Tor
		tm.IsEnabled = false
		logger.Log("TOR", "🌐 Tor is not running. Direct connection established")
	}
	// Background async health check
	go tm.backgroundHealthLoop()
	return tm
}

// Close terminates the background health check goroutine cleanly.
func (tm *TorManager) Close() {
	if tm == nil {
		return
	}
	tm.closeOnce.Do(func() {
		tm.mu.Lock()
		tm.abortInFlightDialsLocked()
		tm.mu.Unlock()
		if tm.stopChan != nil {
			close(tm.stopChan)
		}
	})
}

// SetLowPowerMode pauses background Tor health polling when low is true, and wakes it immediately when false.
func (tm *TorManager) SetLowPowerMode(low bool) {
	if tm == nil {
		return
	}
	tm.mu.Lock()
	changed := tm.lowPower != low
	tm.lowPower = low
	wakeCh := tm.wakeChan
	tm.mu.Unlock()

	if changed && wakeCh != nil {
		select {
		case wakeCh <- struct{}{}:
		default:
		}
	}
}

// IsLowPowerMode reports whether the TorManager is currently in low-power mode.
func (tm *TorManager) IsLowPowerMode() bool {
	if tm == nil {
		return false
	}
	tm.mu.RLock()
	defer tm.mu.RUnlock()
	return tm.lowPower
}

func (tm *TorManager) shouldPausePolling() bool {
	tm.mu.RLock()
	defer tm.mu.RUnlock()
	if tm.lowPower {
		return true
	}
	if tm.UserExplicitChoice != nil && !*tm.UserExplicitChoice {
		return true
	}
	return false
}

func (tm *TorManager) nextPollInterval() time.Duration {
	tm.mu.RLock()
	defer tm.mu.RUnlock()
	if tm.IsTorRunning {
		return 30 * time.Second
	}
	return 60 * time.Second
}

func (tm *TorManager) backgroundHealthLoop() {
	defer func() {
		if tm.loopDone != nil {
			close(tm.loopDone)
		}
	}()

	timer := time.NewTimer(tm.nextPollInterval())
	defer timer.Stop()

	for {
		if tm.shouldPausePolling() {
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			select {
			case <-tm.stopChan:
				return
			case <-tm.wakeChan:
				if tm.shouldPausePolling() {
					continue
				}
			}
		} else {
			select {
			case <-tm.stopChan:
				return
			case <-tm.wakeChan:
				if !timer.Stop() {
					select {
					case <-timer.C:
					default:
					}
				}
				if tm.shouldPausePolling() {
					continue
				}
			case <-timer.C:
				if tm.shouldPausePolling() {
					continue
				}
			}
		}

		tm.mu.RLock()
		prevRunning := tm.IsTorRunning
		prevEnabled := tm.IsEnabled
		userChoice := tm.UserExplicitChoice
		tm.mu.RUnlock()

		currRunning := tm.ProbeTor()

		tm.mu.Lock()
		if userChoice == nil {
			// Auto-priority: if Tor is running, prioritize it; otherwise fallback
			if currRunning {
				tm.IsEnabled = true
			} else {
				tm.IsEnabled = false
			}
		} else {
			// User explicitly toggled: if Tor is not running, fallback
			if !currRunning {
				tm.IsEnabled = false
			} else {
				tm.IsEnabled = *userChoice
			}
		}
		newEnabled := tm.IsEnabled
		callback := tm.OnStateChange
		proxyAddr := tm.ProxyAddr
		tm.mu.Unlock()

		if prevRunning != currRunning || prevEnabled != newEnabled {
			logger.Log("TOR_HEALTH", "🔄 Tor status changed: running=%v, routing=%v (proxy=%s)", currRunning, newEnabled, proxyAddr)
			if callback != nil {
				callback(currRunning, newEnabled)
			}
		}

		timer.Reset(tm.nextPollInterval())
	}
}

// ProbeTor performs a network check and updates the cached Tor running state
func (tm *TorManager) ProbeTor() bool {
	if tm != nil {
		tm.probeCount.Add(1)
	}
	var ifaceAddrs []net.Addr
	if runtime.GOOS != "android" {
		ifaceAddrs, _ = net.InterfaceAddrs()
	}
	candidates := buildProbeCandidates(runtime.GOOS, ifaceAddrs)

	for _, addr := range candidates {
		conn, err := net.DialTimeout("tcp", addr, 250*time.Millisecond)
		if err == nil {
			_ = conn.SetDeadline(time.Now().Add(350 * time.Millisecond))
			// SOCKS5 Handshake verification: Greeting [0x05 (version), 0x01 (1 method), 0x00 (no auth)]
			if _, wErr := conn.Write([]byte{0x05, 0x01, 0x00}); wErr == nil {
				resp := make([]byte, 2)
				if _, rErr := io.ReadFull(conn, resp); rErr == nil {
					if resp[0] == 0x05 && resp[1] == 0x00 {
						conn.Close()
						tm.mu.Lock()
						shouldLog := !tm.hasProbedOnce || !tm.lastProbedState || tm.ProxyAddr != addr
						tm.ProxyAddr = addr
						tm.IsTorRunning = true
						tm.hasProbedOnce = true
						tm.lastProbedState = true
						tm.mu.Unlock()
						if shouldLog {
							logger.Log("TOR_PROBE", "✅ Tor SOCKS5 verified on %s", addr)
						}
						return true
					}
				}
			}
			conn.Close()
		}
	}
	tm.mu.Lock()
	shouldLog := !tm.hasProbedOnce || tm.lastProbedState
	tm.IsTorRunning = false
	tm.ProxyAddr = ""
	tm.hasProbedOnce = true
	tm.lastProbedState = false
	tm.mu.Unlock()
	if shouldLog {
		logger.Log("TOR_PROBE", "❌ Tor daemon not found on standard ports (9050, 9150)")
	}
	return false
}

// CheckTorAvailability returns the cached Tor status instantly without blocking
func (tm *TorManager) CheckTorAvailability() bool {
	tm.mu.RLock()
	defer tm.mu.RUnlock()
	return tm.IsTorRunning
}

// IsActive returns whether Tor is both enabled and currently running
func (tm *TorManager) IsActive() bool {
	tm.mu.RLock()
	defer tm.mu.RUnlock()
	return tm.IsEnabled && tm.IsTorRunning
}

// GetProxyAddr returns the detected Tor SOCKS5 proxy address
func (tm *TorManager) GetProxyAddr() string {
	tm.mu.RLock()
	defer tm.mu.RUnlock()
	if !tm.IsTorRunning {
		return ""
	}
	return tm.ProxyAddr
}

// SetOnStateChange registers a thread-safe callback invoked when Tor running or enabled state changes.
func (tm *TorManager) SetOnStateChange(fn func(isTorRunning, isEnabled bool)) {
	if tm == nil {
		return
	}
	tm.mu.Lock()
	tm.OnStateChange = fn
	tm.mu.Unlock()
}

// SetStrictTorOnly enables or disables Secret-mode strict Tor-only enforcement.
// When strict is true, Tor is locked enabled, AllowDirectFallback is forced false,
// and direct clearnet connections are blocked.
func (tm *TorManager) SetStrictTorOnly(strict bool) {
	if tm == nil {
		return
	}
	tm.mu.Lock()
	tm.StrictTorOnly = strict
	if strict {
		tm.IsEnabled = true
		tm.AllowDirectFallback = false
		t := true
		tm.UserExplicitChoice = &t
	}
	wakeCh := tm.wakeChan
	var transports []*http.Transport
	if strict && len(tm.trackedTransports) > 0 {
		transports = append(transports, tm.trackedTransports...)
	}
	tm.mu.Unlock()
	for _, tr := range transports {
		if tr != nil {
			tr.CloseIdleConnections()
		}
	}
	if strict && wakeCh != nil {
		select {
		case wakeCh <- struct{}{}:
		default:
		}
	}
	logger.Log("TOR", "StrictTorOnly set to %v", strict)
}

// CloseIdleConnections closes idle pooled HTTP connections across all transports
// created by this TorManager (used when switching normal -> secret mode).
func (tm *TorManager) CloseIdleConnections() {
	if tm == nil {
		return
	}
	tm.mu.RLock()
	transports := append([]*http.Transport(nil), tm.trackedTransports...)
	tm.mu.RUnlock()
	for _, tr := range transports {
		if tr != nil {
			tr.CloseIdleConnections()
		}
	}
}

// IsStrictTorOnly reports whether strict Secret-mode Tor-only enforcement is active.
func (tm *TorManager) IsStrictTorOnly() bool {
	if tm == nil {
		return false
	}
	tm.mu.RLock()
	defer tm.mu.RUnlock()
	return tm.StrictTorOnly
}

// SetEnabled updates Tor enabled state and optionally marks it as explicit user choice
func (tm *TorManager) SetEnabled(enabled bool, explicit bool) {
	tm.mu.Lock()
	if tm.StrictTorOnly {
		enabled = true
	}
	tm.IsEnabled = enabled
	if !enabled {
		tm.abortInFlightDialsLocked()
	}
	if explicit {
		tm.UserExplicitChoice = &enabled
	}
	proxyAddr := tm.ProxyAddr
	wakeCh := tm.wakeChan
	tm.mu.Unlock()
	if explicit && wakeCh != nil {
		select {
		case wakeCh <- struct{}{}:
		default:
		}
	}
	logger.Log("TOR", "Tor routing set: enabled=%v (proxy=%s)", enabled, proxyAddr)
}

// Toggle flips the Tor enabled state and marks it as explicit user choice
func (tm *TorManager) Toggle() bool {
	tm.mu.Lock()
	if tm.StrictTorOnly {
		tm.IsEnabled = true
		tm.mu.Unlock()
		return true
	}
	newState := !tm.IsEnabled
	tm.IsEnabled = newState
	if !newState {
		tm.abortInFlightDialsLocked()
	}
	tm.UserExplicitChoice = &newState
	proxyAddr := tm.ProxyAddr
	wakeCh := tm.wakeChan
	tm.mu.Unlock()
	if wakeCh != nil {
		select {
		case wakeCh <- struct{}{}:
		default:
		}
	}
	logger.Log("TOR", "Tor routing switched by user: enabled=%v (proxy=%s)", newState, proxyAddr)
	return newState
}

// SetAllowDirectFallback enables or disables direct fallback when Tor is unavailable.
func (tm *TorManager) SetAllowDirectFallback(allow bool) {
	if tm == nil {
		return
	}
	tm.mu.Lock()
	if tm.StrictTorOnly {
		tm.AllowDirectFallback = false
	} else {
		tm.AllowDirectFallback = allow
	}
	tm.mu.Unlock()
}

// IsDirectFallbackAllowed checks whether direct fallback is permitted.
func (tm *TorManager) IsDirectFallbackAllowed() bool {
	if tm == nil {
		return true
	}
	tm.mu.RLock()
	defer tm.mu.RUnlock()
	if tm.StrictTorOnly {
		return false
	}
	return tm.AllowDirectFallback
}

// DialContext creates a TCP connection through Tor SOCKS5 proxy
func (tm *TorManager) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	host, _, _ := net.SplitHostPort(addr)
	blockNonPublic := blockNonPublicTargetsFromContext(ctx) && !trustedLocalServiceFromContext(ctx)

	if blockNonPublic && IsNonPublicHost(host) {
		return nil, fmt.Errorf("%w: %s", ErrNonPublicTargetBlocked, host)
	}

	dialDirect := func() (net.Conn, error) {
		if blockNonPublic {
			return dialVerifiedPublicTCP(ctx, network, addr)
		}
		var d net.Dialer
		return d.DialContext(ctx, network, addr)
	}

	// Direct loopback bypassing SOCKS5 (Tor SOCKS5 daemon strictly forbids 127.0.0.1/localhost loopback).
	// Blocked above when blockNonPublic is set on untrusted remote URLs/offers.
	if host == "127.0.0.1" || host == "localhost" || host == "::1" {
		return dialDirect()
	}

	if tm == nil {
		return dialDirect()
	}

	tm.mu.RLock()
	strict := tm.StrictTorOnly
	isEnabled := tm.IsEnabled || strict
	isTorRunning := tm.IsTorRunning
	allowDirect := tm.AllowDirectFallback && !strict
	proxyAddr := tm.ProxyAddr
	dialCancelCh := tm.dialCancelCh
	tm.mu.RUnlock()

	if ctxAllow, hasOverride := allowDirectFallbackFromContext(ctx); hasOverride {
		allowDirect = ctxAllow && !strict
	}

	if !isEnabled && !strings.Contains(addr, ".onion") {
		return dialDirect()
	}

	if !isTorRunning && !tm.CheckTorAvailability() {
		if allowDirect && !strings.Contains(addr, ".onion") {
			logger.Log("TOR_DIAL", "⚠️ Tor is not running, fallback to direct connection with %s", addr)
			return dialDirect()
		}
		return nil, errors.New("tor kill-switch active: daemon is not running and direct fallback is disabled to prevent IP leak")
	}

	// SOCKS5 Handshake over TCP (respecting ctx deadline & Tor toggle cancellation)
	proxyDialer := net.Dialer{Timeout: 3 * time.Second}
	proxyConn, err := proxyDialer.DialContext(ctx, "tcp", proxyAddr)
	if err != nil {
		if allowDirect && !strings.Contains(addr, ".onion") && ctx.Err() == nil {
			logger.Log("TOR_DIAL", "⚠️ Tor connection failed %s (%v) -> direct connection with %s", proxyAddr, err, addr)
			return dialDirect()
		}
		return nil, fmt.Errorf("tor kill-switch active: failed to connect to tor proxy %s: %w", proxyAddr, err)
	}

	host, portStr, err := net.SplitHostPort(addr)
	if err != nil {
		proxyConn.Close()
		return nil, err
	}
	var port int
	fmt.Sscanf(portStr, "%d", &port)

	// Bound the entire SOCKS5 handshake to ctx.Deadline() (capped at 20s default) so an
	// unbootstrapped or DisableNetwork=1 Tor daemon (e.g. idle Tor Browser on 127.0.0.1:9150)
	// can never hang relay/HTTP goroutines indefinitely.
	hsDeadline := time.Now().Add(20 * time.Second)
	if d, ok := ctx.Deadline(); ok && d.Before(hsDeadline) {
		hsDeadline = d
	}
	_ = proxyConn.SetDeadline(hsDeadline)

	hsDone := make(chan struct{})
	watcherDone := make(chan struct{})
	var abortedBySignal atomic.Bool
	go func() {
		defer close(watcherDone)
		select {
		case <-hsDone:
		case <-ctx.Done():
			abortedBySignal.Store(true)
			_ = proxyConn.Close()
		case <-dialCancelCh:
			abortedBySignal.Store(true)
			_ = proxyConn.Close()
		}
	}()
	finishHandshake := func() {
		close(hsDone)
		<-watcherDone
	}
	canDirectFallback := func() bool {
		return allowDirect && !strings.Contains(addr, ".onion") && ctx.Err() == nil && !abortedBySignal.Load()
	}

	// 1. SOCKS5 Auth negotiation (No authentication: 0x05, 0x01, 0x00)
	if _, err := proxyConn.Write([]byte{0x05, 0x01, 0x00}); err != nil {
		finishHandshake()
		proxyConn.Close()
		if canDirectFallback() {
			logger.Log("TOR_DIAL", "⚠️ Tor auth failure -> direct connection with %s", addr)
			return dialDirect()
		}
		return nil, fmt.Errorf("tor kill-switch active: proxy write auth error: %w", err)
	}
	authResp := make([]byte, 2)
	if _, err := io.ReadFull(proxyConn, authResp); err != nil || authResp[0] != 0x05 || authResp[1] != 0x00 {
		finishHandshake()
		proxyConn.Close()
		if canDirectFallback() {
			logger.Log("TOR_DIAL", "⚠️ Invalid Tor auth response -> direct connection with %s", addr)
			return dialDirect()
		}
		return nil, errors.New("tor kill-switch active: tor socks5 authentication failed")
	}

	// 2. SOCKS5 Connect request (0x05, 0x01: CONNECT, 0x00: RSV, 0x03: DOMAINNAME)
	req := []byte{0x05, 0x01, 0x00, 0x03, byte(len(host))}
	req = append(req, []byte(host)...)
	req = append(req, byte(port>>8), byte(port&0xff))

	if _, err := proxyConn.Write(req); err != nil {
		finishHandshake()
		proxyConn.Close()
		if canDirectFallback() {
			logger.Log("TOR_DIAL", "⚠️ Tor SOCKS5 request error -> direct connection with %s", addr)
			return dialDirect()
		}
		return nil, fmt.Errorf("tor kill-switch active: proxy write connect error: %w", err)
	}

	// 3. SOCKS5 Response (RFC 1928: VER, REP, RSV, ATYP, BND.ADDR, BND.PORT)
	hdr := make([]byte, 4)
	if _, err := io.ReadFull(proxyConn, hdr); err != nil || hdr[0] != 0x05 || hdr[1] != 0x00 {
		finishHandshake()
		proxyConn.Close()
		if canDirectFallback() {
			logger.Log("TOR_DIAL", "⚠️ Tor SOCKS5 error (code=0x%02x err=%v) -> direct connection with %s", hdr[1], err, addr)
			return dialDirect()
		}
		if err != nil {
			return nil, fmt.Errorf("tor kill-switch active: tor socks5 connect to %s failed: %w", addr, err)
		}
		return nil, fmt.Errorf("tor kill-switch active: tor connection to %s failed with code 0x%02x", addr, hdr[1])
	}
	var tailLen int
	switch hdr[3] {
	case 0x01: // IPv4
		tailLen = 4 + 2
	case 0x03: // Domain
		lenBuf := make([]byte, 1)
		if _, err := io.ReadFull(proxyConn, lenBuf); err != nil {
			finishHandshake()
			proxyConn.Close()
			return nil, fmt.Errorf("tor kill-switch active: tor socks5 domain length read failed: %w", err)
		}
		tailLen = int(lenBuf[0]) + 2
	case 0x04: // IPv6
		tailLen = 16 + 2
	default:
		finishHandshake()
		proxyConn.Close()
		return nil, fmt.Errorf("tor kill-switch active: unsupported socks5 atyp 0x%02x", hdr[3])
	}
	tail := make([]byte, tailLen)
	if _, err := io.ReadFull(proxyConn, tail); err != nil {
		finishHandshake()
		proxyConn.Close()
		return nil, fmt.Errorf("tor kill-switch active: tor socks5 bind addr read failed: %w", err)
	}

	finishHandshake()
	if abortedBySignal.Load() || ctx.Err() != nil {
		proxyConn.Close()
		if ctx.Err() != nil {
			return nil, fmt.Errorf("tor kill-switch active: tor dial canceled: %w", ctx.Err())
		}
		return nil, errors.New("tor kill-switch active: tor dial aborted by mode switch")
	}
	_ = proxyConn.SetDeadline(time.Time{})

	return proxyConn, nil
}

// authenticateControlPort tries null auth, then tries reading auth cookies from standard paths
func authenticateControlPort(conn net.Conn) error {
	// Try empty auth first
	if _, err := io.WriteString(conn, "AUTHENTICATE \"\"\r\n"); err != nil {
		return err
	}
	buf := make([]byte, 1024)
	n, err := conn.Read(buf)
	if err == nil && strings.HasPrefix(string(buf[:n]), "250") {
		return nil // Success!
	}

	// Try common cookie locations across OSes
	home, _ := os.UserHomeDir()
	candidatePaths := []string{
		filepath.Join(home, "Library/Application Support/TorBrowser-Data/Tor/control_auth_cookie"),
		"/opt/homebrew/var/lib/tor/control_auth_cookie",
		"/usr/local/var/lib/tor/control_auth_cookie",
		"/var/run/tor/control_auth_cookie",
		"/var/lib/tor/control_auth_cookie",
		filepath.Join(home, ".tor/control_auth_cookie"),
	}

	for _, p := range candidatePaths {
		if cookieBytes, err := os.ReadFile(p); err == nil && len(cookieBytes) > 0 {
			cookieHex := hex.EncodeToString(cookieBytes)
			cmd := fmt.Sprintf("AUTHENTICATE %s\r\n", cookieHex)
			if _, err := io.WriteString(conn, cmd); err == nil {
				n, err := conn.Read(buf)
				if err == nil && strings.HasPrefix(string(buf[:n]), "250") {
					return nil
				}
			}
		}
	}

	return fmt.Errorf("tor control authentication failed: %s", strings.TrimSpace(string(buf[:n])))
}

// CreateHiddenService attempts to create an ephemeral Tor Onion v3 service via Tor Control Port (9051/9151)
func (tm *TorManager) CreateHiddenService(localPort int) (string, error) {
	controlCandidates := []string{"127.0.0.1:9051", "127.0.0.1:9151"}
	var conn net.Conn
	var err error

	for _, cAddr := range controlCandidates {
		conn, err = net.DialTimeout("tcp", cAddr, 400*time.Millisecond)
		if err == nil {
			break
		}
	}
	if err != nil || conn == nil {
		return "", errors.New("tor control port is not available")
	}
	defer conn.Close()

	if err := authenticateControlPort(conn); err != nil {
		return "", err
	}

	// 2. ADD_ONION
	cmd := fmt.Sprintf("ADD_ONION NEW:ED25519-V3 Flags=DiscardPK,Detach Port=%d,127.0.0.1:%d\r\n", localPort, localPort)
	if _, err := io.WriteString(conn, cmd); err != nil {
		return "", err
	}
	buf := make([]byte, 1024)
	n, err := conn.Read(buf)
	if err != nil {
		return "", err
	}
	resp := string(buf[:n])
	for _, line := range strings.Split(resp, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "250-ServiceID=") {
			serviceID := strings.TrimPrefix(line, "250-ServiceID=")
			return fmt.Sprintf("%s.onion:%d", serviceID, localPort), nil
		}
	}

	return "", fmt.Errorf("unexpected ADD_ONION response: %s", resp)
}

// IsOnionAddress checks if a URL or host is a .onion address
func IsOnionAddress(target string) bool {
	if u, err := url.Parse(target); err == nil && u.Hostname() != "" {
		return strings.HasSuffix(strings.ToLower(u.Hostname()), ".onion")
	}
	return strings.Contains(strings.ToLower(target), ".onion")
}

// GetHTTPClient returns an http.Client configured to route requests through Tor SOCKS5 proxy.
// If timeout is 0, no client-level timeout is set, allowing request Context deadlines to govern.
func (tm *TorManager) GetHTTPClient(timeout time.Duration) *http.Client {
	return tm.buildHTTPClient(timeout, false)
}

// GetUntrustedHTTPClient returns an http.Client routed through TorManager that enforces
// non-public IP SSRF blocking on both HTTP redirects and resolved dial targets.
func (tm *TorManager) GetUntrustedHTTPClient(timeout time.Duration) *http.Client {
	return tm.buildHTTPClient(timeout, true)
}

var (
	// ResponseHeaderTimeoutDirect bounds waiting for HTTP response headers on direct connections.
	ResponseHeaderTimeoutDirect = 15 * time.Second
	// ResponseHeaderTimeoutTor bounds waiting for HTTP response headers over Tor SOCKS5 circuits.
	ResponseHeaderTimeoutTor = 35 * time.Second
)

func (tm *TorManager) buildHTTPClient(timeout time.Duration, blockNonPublic bool) *http.Client {
	if timeout < 0 {
		timeout = 45 * time.Second
	}
	respHeaderTimeout := ResponseHeaderTimeoutDirect
	if tm != nil && (tm.IsActive() || tm.IsStrictTorOnly()) {
		respHeaderTimeout = ResponseHeaderTimeoutTor
	}
	transport := &http.Transport{
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			if blockNonPublic && !trustedLocalServiceFromContext(ctx) {
				ctx = WithBlockNonPublicTargets(ctx)
			}
			if tm != nil {
				return tm.DialContext(ctx, network, addr)
			}
			if blockNonPublic && !trustedLocalServiceFromContext(ctx) {
				return dialVerifiedPublicTCP(ctx, network, addr)
			}
			var d net.Dialer
			return d.DialContext(ctx, network, addr)
		},
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          10,
		IdleConnTimeout:       30 * time.Second,
		TLSHandshakeTimeout:   15 * time.Second,
		ResponseHeaderTimeout: respHeaderTimeout,
		ExpectContinueTimeout: 2 * time.Second,
	}
	if tm != nil {
		tm.mu.Lock()
		if len(tm.trackedTransports) >= 32 {
			// Prune oldest entries to keep bounded memory
			tm.trackedTransports = tm.trackedTransports[16:]
		}
		tm.trackedTransports = append(tm.trackedTransports, transport)
		tm.mu.Unlock()
	}
	client := &http.Client{
		Transport: transport,
		Timeout:   timeout,
	}
	if blockNonPublic {
		client.CheckRedirect = checkUntrustedRedirect
	}
	return client
}
