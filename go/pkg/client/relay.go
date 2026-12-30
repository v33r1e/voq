package client

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/tls"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"nostr_bbs/pkg/clock"
	"nostr_bbs/pkg/crypto"
	"nostr_bbs/pkg/logger"
	"nostr_bbs/pkg/models"
	"nostr_bbs/pkg/storage"
	"nostr_bbs/pkg/tor"
	"nostr_bbs/pkg/updater"
)

type WSConn struct {
	conn         net.Conn
	reader       *bufio.Reader
	lastPingTime time.Time
	lastRecvTime time.Time
	OnPong       func(rttMs int)
	readTimeout  time.Duration
	mu           sync.Mutex
}

func (w *WSConn) recordRecv() {
	if w == nil {
		return
	}
	w.mu.Lock()
	w.lastRecvTime = time.Now()
	w.mu.Unlock()
}

// GetLastRecvTime returns the timestamp of the most recent inbound frame received on this connection.
func (w *WSConn) GetLastRecvTime() time.Time {
	if w == nil {
		return time.Time{}
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.lastRecvTime
}

// NextKeepaliveDelay checks whether inbound traffic arrived within the current keepalive interval.
// If so, it refreshes the socket read deadline and returns the remaining duration to defer the outbound ping.
func (w *WSConn) NextKeepaliveDelay(interval time.Duration) (time.Duration, bool) {
	if w == nil || interval <= 0 {
		return interval, false
	}
	w.mu.Lock()
	lastRecv := w.lastRecvTime
	lastPing := w.lastPingTime
	readTimeout := w.readTimeout
	conn := w.conn
	w.mu.Unlock()

	if lastRecv.IsZero() || (!lastPing.IsZero() && !lastRecv.After(lastPing)) {
		return interval, false
	}
	elapsed := time.Since(lastRecv)
	if elapsed >= 0 && elapsed < interval {
		rem := interval - elapsed
		if conn != nil {
			if readTimeout <= 0 {
				readTimeout = 180 * time.Second
			}
			_ = conn.SetReadDeadline(time.Now().Add(readTimeout))
		}
		return rem, true
	}
	return interval, false
}

// SetReadTimeout updates the per-read deadline duration used by ReadText and WritePing.
func (w *WSConn) SetReadTimeout(d time.Duration) {
	if w == nil || d <= 0 {
		return
	}
	w.mu.Lock()
	w.readTimeout = d
	w.mu.Unlock()
}

func (w *WSConn) getReadTimeout() time.Duration {
	if w == nil {
		return 180 * time.Second
	}
	w.mu.Lock()
	d := w.readTimeout
	w.mu.Unlock()
	if d <= 0 {
		return 180 * time.Second
	}
	return d
}

const (
	// WebSocket resource guard limits (R1 security hardening)
	MaxWSStatusLineBytes      = 8 * 1024
	MaxWSHandshakeHeaderBytes = 128 * 1024
	MaxWSControlFrameBytes    = 125
	MaxWSFrameBytes           = 1024 * 1024 // 1 MiB

	DefaultWSHandshakeTimeoutClearnet = 10 * time.Second
	DefaultWSHandshakeTimeoutTor      = 30 * time.Second
)

var (
	ErrWSHandshakeTimeout = errors.New("websocket handshake timed out")
	ErrWSFrameTooLarge    = errors.New("websocket frame exceeds maximum allowed size")
)

func computeWebSocketAccept(secKey string) string {
	h := sha1.Sum([]byte(secKey + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"))
	return base64.StdEncoding.EncodeToString(h[:])
}

func isValidHTTP101StatusLine(line string) bool {
	trimmed := strings.TrimRight(line, "\r\n")
	if !strings.HasPrefix(trimmed, "HTTP/1.1 101") {
		return false
	}
	if len(trimmed) == len("HTTP/1.1 101") {
		return true // RFC 9110 allows omitted reason phrase
	}
	next := trimmed[len("HTTP/1.1 101")]
	return next == ' ' || next == '\t'
}

func readBoundedLine(br *bufio.Reader, maxBytes int) (string, error) {
	var buf []byte
	for {
		frag, err := br.ReadSlice('\n')
		if len(buf)+len(frag) > maxBytes {
			return "", fmt.Errorf("websocket handshake line exceeds %d bytes", maxBytes)
		}
		buf = append(buf, frag...)
		if err == nil {
			return string(buf), nil
		}
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		return string(buf), err
	}
}

func newWSClient(rawConn net.Conn, u *url.URL) (*WSConn, error) {
	return newWSClientWithTimeout(rawConn, u, DefaultWSHandshakeTimeoutClearnet)
}

func newWSClientWithTimeout(rawConn net.Conn, u *url.URL, handshakeTimeout time.Duration) (*WSConn, error) {
	if handshakeTimeout <= 0 {
		handshakeTimeout = DefaultWSHandshakeTimeoutClearnet
	}
	_ = rawConn.SetDeadline(time.Now().Add(handshakeTimeout))

	wrapTimeoutErr := func(err error) error {
		if err == nil {
			return nil
		}
		var netErr net.Error
		if errors.As(err, &netErr) && netErr.Timeout() {
			return fmt.Errorf("%w: %v", ErrWSHandshakeTimeout, err)
		}
		return err
	}

	keyBytes := make([]byte, 16)
	_, _ = rand.Read(keyBytes)
	secKey := base64.StdEncoding.EncodeToString(keyBytes)
	expectedAccept := computeWebSocketAccept(secKey)

	path := u.Path
	if path == "" {
		path = "/"
	}
	if u.RawQuery != "" {
		path += "?" + u.RawQuery
	}

	origin := fmt.Sprintf("https://%s", u.Hostname())
	req := fmt.Sprintf(
		"GET %s HTTP/1.1\r\n"+
			"Host: %s\r\n"+
			"User-Agent: nostr_golded/1.0\r\n"+
			"Origin: %s\r\n"+
			"Upgrade: websocket\r\n"+
			"Connection: Upgrade\r\n"+
			"Sec-WebSocket-Key: %s\r\n"+
			"Sec-WebSocket-Version: 13\r\n\r\n",
		path, u.Host, origin, secKey,
	)

	t0 := time.Now()
	if _, err := rawConn.Write([]byte(req)); err != nil {
		return nil, wrapTimeoutErr(err)
	}

	br := bufio.NewReader(rawConn)
	statusLine, err := readBoundedLine(br, MaxWSStatusLineBytes)
	if err != nil {
		return nil, wrapTimeoutErr(fmt.Errorf("websocket handshake status read failed: %w", err))
	}
	if !isValidHTTP101StatusLine(statusLine) {
		return nil, fmt.Errorf("websocket handshake failed: %s", strings.TrimSpace(statusLine))
	}

	// Read headers with 128 KiB aggregate ceiling, verify Sec-WebSocket-Accept,
	// and extract HTTP Date for Nostr-only clock synchronization.
	var relayDate time.Time
	var gotAccept string
	totalHeaderBytes := 0
	for {
		remaining := MaxWSHandshakeHeaderBytes - totalHeaderBytes
		if remaining <= 0 {
			return nil, fmt.Errorf("websocket handshake headers exceed %d bytes", MaxWSHandshakeHeaderBytes)
		}
		line, err := readBoundedLine(br, remaining)
		if err != nil {
			return nil, wrapTimeoutErr(fmt.Errorf("websocket handshake header read failed: %w", err))
		}
		totalHeaderBytes += len(line)
		if strings.TrimSpace(line) == "" {
			break
		}
		if colonIdx := strings.IndexByte(line, ':'); colonIdx > 0 {
			name := strings.TrimSpace(line[:colonIdx])
			val := strings.TrimSpace(line[colonIdx+1:])
			if strings.EqualFold(name, "Sec-WebSocket-Accept") {
				gotAccept = val
			} else if strings.EqualFold(name, "Date") {
				if parsed, parseErr := http.ParseTime(val); parseErr == nil {
					relayDate = parsed
				}
			}
		}
	}

	if gotAccept == "" || gotAccept != expectedAccept {
		return nil, fmt.Errorf("websocket handshake failed: invalid Sec-WebSocket-Accept")
	}

	_ = rawConn.SetDeadline(time.Time{})

	if !relayDate.IsZero() && u != nil {
		rtt := time.Since(t0)
		clock.ObserveRelayDate(u.Host, relayDate, rtt)
	}

	return &WSConn{conn: rawConn, reader: br}, nil
}

func (w *WSConn) WriteText(text string) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.conn == nil {
		return errors.New("nil connection")
	}

	_ = w.conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
	payload := []byte(text)
	var header []byte

	// 0x81 = FIN + Text Opcode
	header = append(header, 0x81)

	length := len(payload)
	if length < 126 {
		header = append(header, byte(length|0x80)) // Mask bit ON
	} else if length <= 65535 {
		header = append(header, byte(126|0x80))
		lenBytes := make([]byte, 2)
		binary.BigEndian.PutUint16(lenBytes, uint16(length))
		header = append(header, lenBytes...)
	} else {
		header = append(header, byte(127|0x80))
		lenBytes := make([]byte, 8)
		binary.BigEndian.PutUint64(lenBytes, uint64(length))
		header = append(header, lenBytes...)
	}

	mask := make([]byte, 4)
	_, _ = rand.Read(mask)
	header = append(header, mask...)

	maskedPayload := make([]byte, length)
	for i := 0; i < length; i++ {
		maskedPayload[i] = payload[i] ^ mask[i%4]
	}

	frame := append(header, maskedPayload...)
	_, err := w.conn.Write(frame)
	return err
}

func (w *WSConn) WritePing() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.conn == nil {
		return errors.New("nil connection")
	}
	readTimeout := w.readTimeout
	if readTimeout <= 0 {
		readTimeout = 180 * time.Second
	}
	_ = w.conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
	_ = w.conn.SetReadDeadline(time.Now().Add(readTimeout))
	w.lastPingTime = time.Now()
	// 0x89 = FIN + Ping Opcode
	// Masked with 4-byte mask, length 0
	mask := make([]byte, 4)
	_, _ = rand.Read(mask)
	frame := []byte{0x89, 0x80}
	frame = append(frame, mask...)
	_, err := w.conn.Write(frame)
	return err
}

func (w *WSConn) ReadText() (string, error) {
	var msgBuf []byte
	inFragmented := false

	for {
		_ = w.conn.SetReadDeadline(time.Now().Add(w.getReadTimeout()))
		b0, err := w.reader.ReadByte()
		if err != nil {
			return "", err
		}
		fin := (b0 & 0x80) != 0
		opcode := b0 & 0x0F

		b1, err := w.reader.ReadByte()
		if err != nil {
			return "", err
		}
		isMasked := (b1 & 0x80) != 0
		rawLen := uint64(b1 & 0x7F)

		if rawLen == 126 {
			var lenBytes [2]byte
			if _, err := io.ReadFull(w.reader, lenBytes[:]); err != nil {
				return "", err
			}
			rawLen = uint64(binary.BigEndian.Uint16(lenBytes[:]))
		} else if rawLen == 127 {
			var lenBytes [8]byte
			if _, err := io.ReadFull(w.reader, lenBytes[:]); err != nil {
				return "", err
			}
			rawLen = binary.BigEndian.Uint64(lenBytes[:])
			if (rawLen & (uint64(1) << 63)) != 0 {
				return "", fmt.Errorf("%w: invalid 64-bit length MSB set", ErrWSFrameTooLarge)
			}
		}

		isControl := (opcode & 0x08) != 0
		if isControl {
			if !fin {
				return "", errors.New("websocket control frame must not be fragmented")
			}
			if rawLen > MaxWSControlFrameBytes {
				return "", fmt.Errorf("%w: control frame length %d exceeds %d", ErrWSFrameTooLarge, rawLen, MaxWSControlFrameBytes)
			}
		} else {
			if rawLen > MaxWSFrameBytes {
				return "", fmt.Errorf("%w: frame length %d exceeds %d", ErrWSFrameTooLarge, rawLen, MaxWSFrameBytes)
			}
			if inFragmented && uint64(len(msgBuf))+rawLen > MaxWSFrameBytes {
				return "", fmt.Errorf("%w: fragmented message exceeds %d", ErrWSFrameTooLarge, MaxWSFrameBytes)
			}
		}

		var mask [4]byte
		if isMasked {
			if _, err := io.ReadFull(w.reader, mask[:]); err != nil {
				return "", err
			}
		}

		payloadLen := int(rawLen)
		data := make([]byte, payloadLen)
		if payloadLen > 0 {
			if _, err := io.ReadFull(w.reader, data); err != nil {
				return "", err
			}
			if isMasked {
				for i := 0; i < payloadLen; i++ {
					data[i] ^= mask[i%4]
				}
			}
		}

		switch opcode {
		case 0x01: // Text
			if inFragmented {
				return "", errors.New("unexpected new text frame during fragmented message")
			}
			w.recordRecv()
			if fin {
				return string(data), nil
			}
			inFragmented = true
			msgBuf = append(msgBuf[:0], data...)
		case 0x00: // Continuation
			if !inFragmented {
				return "", errors.New("unexpected continuation frame")
			}
			w.recordRecv()
			msgBuf = append(msgBuf, data...)
			if fin {
				out := string(msgBuf)
				msgBuf = nil
				inFragmented = false
				return out, nil
			}
		case 0x08: // Close
			return "", errors.New("websocket closed by peer")
		case 0x09: // Ping -> send masked Pong (0x8A)
			w.recordRecv()
			w.mu.Lock()
			_ = w.conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
			var pongMask [4]byte
			_, _ = rand.Read(pongMask[:])
			pong := make([]byte, 2+4+len(data))
			pong[0] = 0x8A
			pong[1] = byte(len(data)) | 0x80
			copy(pong[2:6], pongMask[:])
			for i := range data {
				pong[6+i] = data[i] ^ pongMask[i%4]
			}
			_, _ = w.conn.Write(pong)
			w.mu.Unlock()
		case 0x0A: // Pong response
			w.mu.Lock()
			lpt := w.lastPingTime
			onPong := w.OnPong
			w.mu.Unlock()
			if !lpt.IsZero() {
				rtt := int(time.Since(lpt).Milliseconds())
				if rtt <= 0 {
					rtt = 1
				}
				if onPong != nil {
					onPong(rtt)
				}
			}
		}
	}
}

func (w *WSConn) Close() {
	if w != nil && w.conn != nil {
		_ = w.conn.Close()
	}
}

const (
	// Bulk-stall DPI detection thresholds (e.g. ~16 KiB per-TCP-flow cutoff).
	bulkStallMinBytes  int64 = 8 * 1024
	bulkStallMaxBytes  int64 = 22 * 1024
	bulkHealthyBytes   int64 = 32 * 1024
	bulkThrottleWindow       = 30 * time.Minute
)

// Relay Connection
type RelayConnection struct {
	URL                     string
	Client                  *NostrClient
	TorMgr                  *tor.TorManager
	WS                      *WSConn
	LatencyMs               int
	RecentRejects           int
	Running                 bool
	forceImmediateReconnect bool
	lowPowerSuspended       bool
	lowPowerWakeChan        chan struct{}
	pingResetChan           chan struct{}
	catalogSynced           bool
	lastAuthChallenge       string
	lastAuthTime            time.Time
	activeSubs              map[string]bool
	eoseSubs                map[string]bool
	rxBytesSinceConnect     int64
	txBytesSinceConnect     int64
	bulkStallStreak         int
	bulkThrottledUntil      time.Time
	sendRawFunc             func(interface{}) error
	tlsConfigOverride       *tls.Config
	mu                      sync.Mutex
}

// IsBulkThrottled reports whether this relay is currently penalized for ~16 KiB per-flow bulk stalls.
func (rc *RelayConnection) IsBulkThrottled() bool {
	if rc == nil {
		return false
	}
	rc.mu.Lock()
	until := rc.bulkThrottledUntil
	rc.mu.Unlock()
	return !until.IsZero() && time.Now().Before(until)
}

// MarkBulkThrottled temporarily marks this relay as bulk-throttled for cooldown (default 30m).
func (rc *RelayConnection) MarkBulkThrottled(cooldown time.Duration) {
	if rc == nil {
		return
	}
	if cooldown <= 0 {
		cooldown = bulkThrottleWindow
	}
	rc.mu.Lock()
	rc.bulkStallStreak++
	rc.bulkThrottledUntil = time.Now().Add(cooldown)
	rc.mu.Unlock()
}

// ClearBulkThrottled resets bulk-stall penalties on this relay.
func (rc *RelayConnection) ClearBulkThrottled() {
	if rc == nil {
		return
	}
	rc.mu.Lock()
	rc.bulkStallStreak = 0
	rc.bulkThrottledUntil = time.Time{}
	rc.mu.Unlock()
}

// RecordConnBytes updates per-connection rx/tx counters and clears bulk-stall penalties
// once a connection cleanly transfers beyond bulkHealthyBytes (> 32 KiB).
func (rc *RelayConnection) RecordConnBytes(rxDelta, txDelta int64) {
	if rc == nil || (rxDelta <= 0 && txDelta <= 0) {
		return
	}
	rc.mu.Lock()
	if rxDelta > 0 {
		rc.rxBytesSinceConnect += rxDelta
	}
	if txDelta > 0 {
		rc.txBytesSinceConnect += txDelta
	}
	recovered := false
	// Only actual received bytes (> 32 KiB) prove a relay is not ~16 KiB bulk-throttled;
	// outbound writes into local OS TCP send buffers can exceed 32 KiB even on a TSPU-stalled flow.
	if rc.rxBytesSinceConnect > bulkHealthyBytes &&
		(!rc.bulkThrottledUntil.IsZero() || rc.bulkStallStreak > 0) {
		rc.bulkStallStreak = 0
		rc.bulkThrottledUntil = time.Time{}
		recovered = true
	}
	rc.mu.Unlock()
	if recovered {
		logger.Log("RELAY_BULK_STALL", "%s: cleared 16 KiB bulk-throttle penalty after receiving >32 KiB cleanly", rc.URL)
	}
}

func isTimeoutOrStallError(err error) bool {
	if err == nil {
		return false
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return true
	}
	low := strings.ToLower(err.Error())
	return strings.Contains(low, "timeout") ||
		strings.Contains(low, "deadline exceeded") ||
		strings.Contains(low, "connection reset") ||
		strings.Contains(low, "broken pipe") ||
		strings.Contains(low, "eof")
}

// isBenignRelayRejectMessage reports whether a relay OK=false info string (already lowercased)
// represents a benign/expected policy outcome (duplicate event or optional ephemeral-kind filter
// such as Kind 20004 live-companion hints rejected by persistent storage relays like wirednet.jp)
// that must NOT penalize a healthy core BBS relay in Read Pool selection.
func isBenignRelayRejectMessage(lowerMsg string) bool {
	return strings.HasPrefix(lowerMsg, "duplicate:") ||
		strings.Contains(lowerMsg, "ephemeral") ||
		strings.Contains(lowerMsg, "kind range: 200") ||
		strings.Contains(lowerMsg, "kind 200")
}

// RecordBulkStallIfApplicable checks whether a connection read/write failure matches the
// ~16 KiB per-TCP-flow DPI cutoff signature (stalled RX <= 22 KiB while EOSE or outbound ACKs remain pending).
func (rc *RelayConnection) RecordBulkStallIfApplicable(err error) bool {
	if rc == nil || !isTimeoutOrStallError(err) {
		return false
	}
	rc.mu.Lock()
	rx := rc.rxBytesSinceConnect
	tx := rc.txBytesSinceConnect
	hasPendingEOSE := false
	for sID := range rc.activeSubs {
		if !rc.eoseSubs[sID] {
			hasPendingEOSE = true
			break
		}
	}
	clientRef := rc.Client
	url := rc.URL
	rc.mu.Unlock()

	hasPendingOutbound := false
	if clientRef != nil {
		if unacked := clientRef.GetUnackedRecentOutboundEvents(url); len(unacked) > 0 {
			hasPendingOutbound = true
		}
	}

	// Under ~16 KiB per-connection DPI throttling, two failure profiles occur:
	// 1. RX delivered <= 22 KiB (including 0 B when the first >16 KiB TLS/WS burst stalls mid-frame
	//    before ReadText() returns a complete frame) while initial subscriptions still await EOSE.
	// 2. Client pushed >= 8 KiB TX (no upper cap because OS TCP send buffers absorb >22 KiB even
	//    when TSPU drops the flow at ~16 KiB) while RX stayed <= 22 KiB and EOSE/outbound ACKs stalled.
	rxStalledLow := rx <= bulkStallMaxBytes
	rxInStallBand := rx >= bulkStallMinBytes && rx <= bulkStallMaxBytes
	txTriggeredStall := tx >= bulkStallMinBytes && rxStalledLow
	firstBurstEOSEStall := hasPendingEOSE && rxStalledLow
	if (!rxInStallBand && !txTriggeredStall && !firstBurstEOSEStall) || (!hasPendingEOSE && !hasPendingOutbound) {
		return false
	}

	rc.MarkBulkThrottled(bulkThrottleWindow)
	logger.Log("RELAY_BULK_STALL", "%s: detected ~16 KiB bulk stall (rx=%dB tx=%dB pendingEOSE=%v pendingOut=%v err=%v); demoting for %v",
		url, rx, tx, hasPendingEOSE, hasPendingOutbound, err, bulkThrottleWindow)
	if clientRef != nil {
		go clientRef.PromoteReadRelaysIfNeeded()
	}
	return true
}

// SetTestTLSConfig configures a custom TLS config for mock TLS relays in automated tests.
// Ignored outside of `go test` executions.
func (rc *RelayConnection) SetTestTLSConfig(cfg *tls.Config) {
	if rc == nil || !testing.Testing() {
		return
	}
	rc.mu.Lock()
	if cfg != nil {
		rc.tlsConfigOverride = cfg.Clone()
	} else {
		rc.tlsConfigOverride = nil
	}
	rc.mu.Unlock()
}

func NewRelayConnection(relayURL string, client *NostrClient, torMgr *tor.TorManager) *RelayConnection {
	return &RelayConnection{
		URL:              relayURL,
		Client:           client,
		TorMgr:           torMgr,
		LatencyMs:        0,
		Running:          true,
		lowPowerWakeChan: make(chan struct{}, 1),
		pingResetChan:    make(chan struct{}, 1),
		activeSubs:       make(map[string]bool),
		eoseSubs:         make(map[string]bool),
	}
}

func (rc *RelayConnection) MarkSubEOSE(subID string) {
	if rc == nil || subID == "" {
		return
	}
	rc.mu.Lock()
	if rc.eoseSubs == nil {
		rc.eoseSubs = make(map[string]bool)
	}
	rc.eoseSubs[subID] = true
	rc.mu.Unlock()
}

func (rc *RelayConnection) HasSubEOSE(subID string) bool {
	if rc == nil || subID == "" {
		return false
	}
	rc.mu.Lock()
	defer rc.mu.Unlock()
	return rc.eoseSubs[subID]
}

func readTimeoutForPing(pingInterval time.Duration) time.Duration {
	if pingInterval <= 0 {
		return 120 * time.Second
	}
	if pingInterval < 10*time.Second {
		return 30 * time.Second
	}
	return pingInterval + 60*time.Second
}

func (rc *RelayConnection) computePingInterval() time.Duration {
	if rc == nil || rc.Client == nil {
		return 60 * time.Second
	}
	rc.Client.mu.RLock()
	hasActiveCall := (rc.Client.ActiveCall != nil && rc.Client.ActiveCall.Running)
	isLowPower := rc.Client.isLowPowerMode
	rc.Client.mu.RUnlock()

	if hasActiveCall {
		return 2500 * time.Millisecond
	}
	if isLowPower {
		if rc.Client.IsReadRelay(rc.URL) {
			return 240 * time.Second
		}
		return 240 * time.Second
	}
	return 60 * time.Second
}

// SignalPingReset wakes the keepalive goroutine so it recalculates its timer and read deadline immediately.
func (rc *RelayConnection) SignalPingReset() {
	if rc == nil {
		return
	}
	rc.mu.Lock()
	ws := rc.WS
	ch := rc.pingResetChan
	rc.mu.Unlock()

	if ws != nil {
		ws.SetReadTimeout(readTimeoutForPing(rc.computePingInterval()))
	}
	if ch != nil {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}

// IsLowPowerSuspended reports whether this relay is currently suspended for low-power mode.
func (rc *RelayConnection) IsLowPowerSuspended() bool {
	if rc == nil {
		return false
	}
	rc.mu.Lock()
	defer rc.mu.Unlock()
	return rc.lowPowerSuspended
}

func (rc *RelayConnection) ensureWakeChanLocked() chan struct{} {
	if rc.lowPowerWakeChan == nil {
		rc.lowPowerWakeChan = make(chan struct{}, 1)
	}
	return rc.lowPowerWakeChan
}

// SuspendForLowPower closes the active WebSocket connection and pauses reconnects until woken.
func (rc *RelayConnection) SuspendForLowPower() {
	if rc == nil {
		return
	}
	rc.mu.Lock()
	if !rc.Running || rc.lowPowerSuspended {
		rc.mu.Unlock()
		return
	}
	rc.lowPowerSuspended = true
	rc.activeSubs = make(map[string]bool)
	ws := rc.WS
	rc.WS = nil
	ch := rc.ensureWakeChanLocked()
	rc.mu.Unlock()

	if ch != nil {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
	if ws != nil {
		ws.Close()
	}
	logger.Log("RELAY_LOW_POWER", "%s: suspended non-read relay for low-power mode", rc.URL)
}

// WakeFromLowPower clears low-power suspension and signals the worker loop to reconnect immediately.
func (rc *RelayConnection) WakeFromLowPower() {
	if rc == nil {
		return
	}
	rc.mu.Lock()
	wasSuspended := rc.lowPowerSuspended
	rc.lowPowerSuspended = false
	if wasSuspended {
		rc.forceImmediateReconnect = true
	}
	ch := rc.ensureWakeChanLocked()
	rc.mu.Unlock()

	if wasSuspended && ch != nil {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}

func (rc *RelayConnection) SetLatency(rttMs int) {
	if rttMs <= 0 {
		return
	}
	rc.mu.Lock()
	wasUnmeasured := rc.LatencyMs == 0
	if rc.LatencyMs > 0 {
		// Exponential Moving Average: 0.7 * old + 0.3 * new
		rc.LatencyMs = int(0.7*float64(rc.LatencyMs) + 0.3*float64(rttMs))
	} else {
		rc.LatencyMs = rttMs
	}
	cur := rc.LatencyMs
	rc.mu.Unlock()
	logger.Log("RELAY_RTT", "%s: Latency updated: %d ms", rc.URL, cur)
	if wasUnmeasured && rc.Client != nil && rc.Client.IsRunning() {
		go rc.Client.PromoteReadRelaysIfNeeded()
	}
}

func (rc *RelayConnection) GetLatency() int {
	rc.mu.Lock()
	defer rc.mu.Unlock()
	if rc.LatencyMs > 0 {
		return rc.LatencyMs
	}
	return 150
}

func (rc *RelayConnection) Start() {
	go rc.workerLoop()
}

func isFatalRelayError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "no such host") ||
		strings.Contains(msg, "connection refused") ||
		strings.Contains(msg, "network is unreachable") ||
		strings.Contains(msg, "503 service unavailable") ||
		strings.Contains(msg, "403 forbidden") ||
		strings.Contains(msg, "404 not found") ||
		strings.Contains(msg, "handshake failed") ||
		strings.Contains(msg, "tls:") ||
		strings.Contains(msg, "certificate")
}

func (rc *RelayConnection) isRunning() bool {
	if rc == nil {
		return false
	}
	rc.mu.Lock()
	defer rc.mu.Unlock()
	return rc.Running
}

func (rc *RelayConnection) workerLoop() {
	consecutiveErrors := 0
	consecutiveShortDrops := 0
	for rc.isRunning() {
		if rc.IsLowPowerSuspended() {
			rc.mu.Lock()
			if !rc.Running {
				rc.mu.Unlock()
				return
			}
			ch := rc.ensureWakeChanLocked()
			rc.mu.Unlock()
			<-ch
			continue
		}

		if rem := GetRelaySuspensionRemaining(rc.URL); rem > 0 {
			for rem > 0 && rc.isRunning() && !rc.IsLowPowerSuspended() {
				rc.mu.Lock()
				if !rc.Running {
					rc.mu.Unlock()
					return
				}
				forced := rc.forceImmediateReconnect
				rc.forceImmediateReconnect = false
				ch := rc.ensureWakeChanLocked()
				rc.mu.Unlock()
				if forced {
					UnsuspendRelay(rc.URL)
					break
				}
				timer := time.NewTimer(rem)
				select {
				case <-timer.C:
				case <-ch:
					if !timer.Stop() {
						select {
						case <-timer.C:
						default:
						}
					}
				}
				rc.mu.Lock()
				running := rc.Running
				forced = rc.forceImmediateReconnect
				rc.forceImmediateReconnect = false
				rc.mu.Unlock()
				if !running {
					return
				}
				if forced {
					UnsuspendRelay(rc.URL)
					break
				}
				rem = GetRelaySuspensionRemaining(rc.URL)
			}
			if !rc.isRunning() {
				return
			}
			if rc.IsLowPowerSuspended() {
				continue
			}
			consecutiveErrors = 0
			consecutiveShortDrops = 0
		}

		attemptStart := time.Now()
		err := rc.connectAndServe()
		connDur := time.Since(attemptStart)

		if rc.Client != nil {
			rc.Client.mu.Lock()
			delete(rc.Client.ConnectedRelays, rc.URL)
			rc.Client.mu.Unlock()
			go rc.Client.PromoteReadRelaysIfNeeded()
		}

		rc.mu.Lock()
		running := rc.Running
		immediate := rc.forceImmediateReconnect
		rc.forceImmediateReconnect = false
		suspended := rc.lowPowerSuspended
		rc.mu.Unlock()

		if !running {
			return
		}
		if suspended {
			consecutiveErrors = 0
			consecutiveShortDrops = 0
			continue
		}

		if err == nil || connDur >= 15*time.Second {
			consecutiveErrors = 0
		} else {
			consecutiveErrors++
		}
		if connDur < 90*time.Second {
			consecutiveShortDrops++
		} else {
			consecutiveShortDrops = 0
		}

		var hasActiveCall, isLowPower, isRead bool
		if rc.Client != nil {
			rc.Client.mu.RLock()
			hasActiveCall = (rc.Client.ActiveCall != nil && rc.Client.ActiveCall.Running)
			isLowPower = rc.Client.isLowPowerMode
			rc.Client.mu.RUnlock()
			isRead = rc.Client.IsReadRelay(rc.URL)
		}

		if immediate {
			consecutiveErrors = 0
			consecutiveShortDrops = 0
			UnsuspendRelay(rc.URL)
			rc.waitBackoffOrWake(50 * time.Millisecond)
		} else if err != nil && ((isFatalRelayError(err) && consecutiveErrors >= 2) || consecutiveErrors >= 5) {
			logger.Log("RELAY_ERR", "%s: connection failed (%d consecutive): %v", rc.URL, consecutiveErrors, err)
			SuspendRelay(rc.URL, DefaultRelaySuspensionDuration, err.Error())
		} else if hasActiveCall {
			backoff := 150 * time.Millisecond
			if consecutiveErrors > 2 {
				backoff = 2 * time.Second
			}
			if err != nil {
				logger.Log("RELAY_ERR", "%s: active call running, reconnecting (%v, fails=%d): %v", rc.URL, backoff, consecutiveErrors, err)
			}
			rc.waitBackoffOrWake(backoff)
		} else {
			if err != nil {
				logger.Log("RELAY_ERR", "%s: connection failed (fails=%d): %v", rc.URL, consecutiveErrors, err)
			}
			backoff := 3 * time.Second
			if consecutiveShortDrops > 0 {
				schedule := []time.Duration{
					5 * time.Second,
					15 * time.Second,
					30 * time.Second,
					60 * time.Second,
					120 * time.Second,
				}
				idx := min(consecutiveShortDrops-1, len(schedule)-1)
				backoff = schedule[idx]
			}
			if isLowPower {
				if !isRead {
					backoff = max(backoff*2, 180*time.Second)
				} else {
					backoff = max(backoff*2, 30*time.Second)
				}
				if backoff > 300*time.Second {
					backoff = 300 * time.Second
				}
			}
			rc.waitBackoffOrWake(backoff)
		}
	}
}

func (rc *RelayConnection) waitBackoffOrWake(d time.Duration) {
	if rc == nil || d <= 0 {
		return
	}
	rc.mu.Lock()
	if !rc.Running {
		rc.mu.Unlock()
		return
	}
	wakeCh := rc.ensureWakeChanLocked()
	rc.mu.Unlock()

	timer := time.NewTimer(d)
	select {
	case <-timer.C:
	case <-wakeCh:
		if !timer.Stop() {
			select {
			case <-timer.C:
			default:
			}
		}
	}
}

func (rc *RelayConnection) connectAndServe() error {
	if !models.IsRelayAllowed(rc.URL) {
		return fmt.Errorf("relay %s is blocked by NOSTR_BBS_RELAYS policy", rc.URL)
	}

	u, err := url.Parse(rc.URL)
	if err != nil {
		return err
	}

	host := u.Host
	if !strings.Contains(host, ":") {
		if u.Scheme == "wss" {
			host += ":443"
		} else {
			host += ":80"
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	connectStart := time.Now()
	var netConn net.Conn
	if rc.TorMgr != nil {
		netConn, err = rc.TorMgr.DialContext(ctx, "tcp", host)
	} else {
		var d net.Dialer
		netConn, err = d.DialContext(ctx, "tcp", host)
	}
	if err != nil {
		return err
	}

	var rawConn net.Conn = netConn
	if u.Scheme == "wss" {
		tlsCfg := &tls.Config{
			ServerName: u.Hostname(),
			MinVersion: tls.VersionTLS12,
		}
		if testing.Testing() {
			rc.mu.Lock()
			if rc.tlsConfigOverride != nil {
				tlsCfg = rc.tlsConfigOverride.Clone()
				if tlsCfg.ServerName == "" {
					tlsCfg.ServerName = u.Hostname()
				}
				if tlsCfg.MinVersion == 0 {
					tlsCfg.MinVersion = tls.VersionTLS12
				}
			}
			rc.mu.Unlock()
		}
		tlsConn := tls.Client(netConn, tlsCfg)
		_ = tlsConn.SetDeadline(time.Now().Add(10 * time.Second))
		if err := tlsConn.Handshake(); err != nil {
			tlsConn.Close()
			logger.Log("RELAY_TLS", "%s: TLS certificate verification / handshake failed: %v", rc.URL, err)
			return fmt.Errorf("tls handshake failed: %w", err)
		}
		_ = tlsConn.SetDeadline(time.Time{})
		rawConn = tlsConn
	}

	handshakeTimeout := DefaultWSHandshakeTimeoutClearnet
	if rc.TorMgr != nil && (rc.TorMgr.StrictTorOnly || rc.TorMgr.IsTorRunning) {
		handshakeTimeout = DefaultWSHandshakeTimeoutTor
	}
	wsClient, err := newWSClientWithTimeout(rawConn, u, handshakeTimeout)
	if err != nil {
		rawConn.Close()
		if errors.Is(err, ErrWSHandshakeTimeout) && rc.Client != nil {
			hostLabel := rc.URL
			if u != nil && u.Host != "" {
				hostLabel = u.Host
			}
			rc.Client.SetStatus(fmt.Sprintf("⏱ Relay handshake timeout: %s", hostLabel))
		}
		return err
	}

	handshakeRtt := int(time.Since(connectStart).Milliseconds())
	if handshakeRtt > 0 {
		rc.SetLatency(handshakeRtt)
	}

	wsClient.OnPong = func(rttMs int) {
		rc.SetLatency(rttMs)
		clock.CheckOSJump()
		if rc.Client != nil {
			go rc.Client.PromoteReadRelaysIfNeeded()
		}
	}

	rc.mu.Lock()
	rc.WS = wsClient
	rc.catalogSynced = false
	rc.rxBytesSinceConnect = 0
	rc.txBytesSinceConnect = 0
	rc.mu.Unlock()

	if rc.Client != nil {
		rc.Client.mu.Lock()
		if rc.Client.ConnectedRelays == nil {
			rc.Client.ConnectedRelays = make(map[string]bool)
		}
		if rc.Client.RelayConns == nil {
			rc.Client.RelayConns = make(map[string]*RelayConnection)
		}
		rc.Client.ConnectedRelays[rc.URL] = true
		rc.Client.RelayConns[rc.URL] = rc
		rc.Client.mu.Unlock()
	}

	// Measure initial ping right away on connect
	go func() {
		time.Sleep(100 * time.Millisecond)
		_ = wsClient.WritePing()
	}()

	// Subscribe to current area and DMs
	rc.SubscribeArea(rc.Client.ChannelID, rc.Client.PubKeyBytes)

	// Flush any recent persistent outbound events that were published while this relay was reconnecting
	if rc.Client != nil {
		go rc.FlushRecentOutboundEvents()
		rc.Client.WakeOutboxWorker()
	}

	// Active ping keepalive goroutine: pings every 2.5s during active calls for real-time RTT quality,
	// 60s when foreground idle, and 240s in low-power background mode (with ReadDeadline = interval + 60s).
	initialInterval := rc.computePingInterval()
	wsClient.SetReadTimeout(readTimeoutForPing(initialInterval))

	pingCtx, pingCancel := context.WithCancel(context.Background())
	defer pingCancel()

	go func() {
		timer := time.NewTimer(initialInterval)
		defer timer.Stop()

		for {
			select {
			case <-pingCtx.Done():
				return
			case <-rc.pingResetChan:
				if !rc.Running {
					return
				}
				if !timer.Stop() {
					select {
					case <-timer.C:
					default:
					}
				}
				nextInterval := rc.computePingInterval()
				rc.mu.Lock()
				ws := rc.WS
				rc.mu.Unlock()
				if ws != nil {
					ws.SetReadTimeout(readTimeoutForPing(nextInterval))
				}
				timer.Reset(nextInterval)
			case <-timer.C:
				if !rc.Running {
					return
				}
				nextInterval := rc.computePingInterval()
				rc.mu.Lock()
				ws := rc.WS
				rc.mu.Unlock()
				if ws != nil {
					ws.SetReadTimeout(readTimeoutForPing(nextInterval))
					if delay, deferPing := ws.NextKeepaliveDelay(nextInterval); deferPing {
						timer.Reset(delay)
						continue
					}
					if err := ws.WritePing(); err != nil {
						logger.Log("RELAY_PING_ERR", "%s: %v, closing connection to reconnect", rc.URL, err)
						ws.Close()
						return
					}
				}
				timer.Reset(nextInterval)
			}
		}
	}()

	// Read loop
	for rc.isRunning() {
		msg, err := wsClient.ReadText()
		if err != nil {
			rc.RecordBulkStallIfApplicable(err)
			break
		}

		rawBytes := int64(len(msg))
		rc.RecordConnBytes(rawBytes, 0)
		var rawArr []json.RawMessage
		if err := json.Unmarshal([]byte(msg), &rawArr); err == nil && len(rawArr) >= 2 {
			var typeStr string
			_ = json.Unmarshal(rawArr[0], &typeStr)
			switch typeStr {
			case "EVENT":
				if len(rawArr) >= 3 {
					var ev models.Event
					if json.Unmarshal(rawArr[2], &ev) == nil {
						var subID string
						_ = json.Unmarshal(rawArr[1], &subID)
						isDup := false
						if rc.Client != nil {
							rc.Client.mu.RLock()
							isDup = rc.Client.SeenEvents[ev.ID]
							rc.Client.mu.RUnlock()
							if rc.Client.Traffic != nil {
								rc.Client.Traffic.RecordIncomingEvent(rc.URL, rawBytes, subID, ev.Kind, ev.ID, isDup)
							}
						}
						logger.Log("RELAY_RX", "%s: EVENT bytes=%d sub=%s kind=%d id=%s dup=%v author=%s", rc.URL, rawBytes, subID, ev.Kind, ev.ID[:min(8, len(ev.ID))], isDup, ev.PubKey[:min(8, len(ev.PubKey))])
						isStateEvent := ev.Kind == models.KIND_NETWORK_DIRECTORY || ev.Kind == updater.ManifestNostrKind || ev.Kind == updater.ChunkNostrKind
						if isDup && !isStateEvent {
							continue
						}
						if rc.HasSubEOSE(subID) && rc.Client != nil {
							rc.Client.MarkEventLive(ev.ID)
						}
						rc.Client.HandleIncomingEventFromRelay(&ev, rc.URL)
						if ev.Kind < 20000 || ev.Kind >= 30000 {
							rc.Client.RecordRelayEventAck(rc.URL, ev.ID)
							if rc.Client.IsTrackedOutboxEvent(ev.ID) {
								rc.Client.MarkMessageSent(ev.ID)
							}
						}
					}
				}
			case "EOSE":
				var subID string
				_ = json.Unmarshal(rawArr[1], &subID)
				rc.MarkSubEOSE(subID)
				logger.Log("RELAY_EOSE", "%s: EOSE sub=%s bytes=%d", rc.URL, subID, rawBytes)
				if rc.Client != nil && rc.Client.Traffic != nil {
					rc.Client.Traffic.RecordIncomingNonEvent(rc.URL, rawBytes, "EOSE", subID)
				}
				if strings.HasPrefix(subID, "guareas_") {
					_ = rc.CloseSubDirect(subID)
					logger.Log("RELAY_CATALOG", "%s: One-shot catalog sub %s closed after EOSE", rc.URL, subID)
				}
				if strings.HasPrefix(subID, "gprof_") {
					_ = rc.CloseSubDirect(subID)
					logger.Log("RELAY_CATALOG", "%s: One-shot profile sub %s closed after EOSE", rc.URL, subID)
				}
				if strings.HasPrefix(subID, "gdir_fetch_") {
					_ = rc.CloseSubDirect(subID)
					logger.Log("DIRECTORY", "%s: One-shot directory sub %s closed after EOSE", rc.URL, subID)
				}
				if strings.HasPrefix(subID, "upd_chk_") || strings.HasPrefix(subID, "upd_c_") {
					_ = rc.CloseSubDirect(subID)
					logger.Log("UPDATER", "%s: One-shot updater sub %s closed after EOSE", rc.URL, subID)
				}
				if rc.Client != nil {
					rc.Client.NotifyRelayEOSE(rc.URL, subID)
				}
				if rc.Client != nil && rc.Client.GetStorage() != nil {
					// Subscriptions are active; sync state is accurately maintained by incoming message processing
				}
			case "OK":
				var eid string
				_ = json.Unmarshal(rawArr[1], &eid)
				var okVal bool
				_ = json.Unmarshal(rawArr[2], &okVal)
				var msgVal string
				if len(rawArr) >= 4 {
					_ = json.Unmarshal(rawArr[3], &msgVal)
				}
				logger.Log("RELAY_OK", "%s: event=%s ok=%v info=%s bytes=%d", rc.URL, eid[:min(8, len(eid))], okVal, msgVal, rawBytes)
				if rc.Client != nil && rc.Client.Traffic != nil {
					rc.Client.Traffic.RecordIncomingNonEvent(rc.URL, rawBytes, "OK", "")
				}
				if okVal && eid != "" && rc.Client != nil {
					rc.mu.Lock()
					rc.RecentRejects = 0
					rc.mu.Unlock()
					rc.Client.RecordRelayEventAck(rc.URL, eid)
					if rc.Client.IsTrackedOutboxEvent(eid) {
						rc.Client.MarkMessageSent(eid)
					}
				} else if !okVal && rc.Client != nil {
					lower := strings.ToLower(msgVal)
					if !isBenignRelayRejectMessage(lower) {
						rc.mu.Lock()
						prevRejects := rc.RecentRejects
						if rc.RecentRejects < 10 {
							rc.RecentRejects++
						}
						newRejects := rc.RecentRejects
						rc.mu.Unlock()
						if isRateLimitOrBanMessage(msgVal) {
							rc.Client.HandleRelayRateLimit(rc.URL, msgVal)
						}
						if strings.HasPrefix(lower, "invalid:") || strings.Contains(lower, "bad signature") || strings.Contains(lower, "unexpected pubkey") {
							rc.Client.PurgeInvalidOutboxEvent(eid, msgVal)
						}
						if prevRejects == 0 || newRejects%3 == 0 {
							go rc.Client.PromoteReadRelaysIfNeeded()
						}
					}
				}
			case "AUTH":
				if rc.Client != nil && rc.Client.Traffic != nil {
					rc.Client.Traffic.RecordIncomingNonEvent(rc.URL, rawBytes, "AUTH", "")
				}
				if len(rawArr) >= 2 {
					var challenge string
					_ = json.Unmarshal(rawArr[1], &challenge)
					if challenge != "" {
						logger.Log("RELAY_AUTH", "%s: Received AUTH challenge: %s bytes=%d", rc.URL, challenge, rawBytes)
						go rc.handleAuthChallenge(challenge)
					}
				}
			case "NOTICE":
				var noticeMsg string
				_ = json.Unmarshal(rawArr[1], &noticeMsg)
				logger.Log("RELAY_NOTICE", "%s: %s bytes=%d", rc.URL, noticeMsg, rawBytes)
				if rc.Client != nil && rc.Client.Traffic != nil {
					rc.Client.Traffic.RecordIncomingNonEvent(rc.URL, rawBytes, "NOTICE", "")
				}
				if rc.Client != nil && isRateLimitOrBanMessage(noticeMsg) {
					rc.Client.HandleRelayRateLimit(rc.URL, noticeMsg)
				}
			case "CLOSED":
				var subID string
				_ = json.Unmarshal(rawArr[1], &subID)
				reason := ""
				if len(rawArr) >= 3 {
					_ = json.Unmarshal(rawArr[2], &reason)
				}
				logger.Log("RELAY_CLOSED", "%s: sub=%s reason=%s bytes=%d", rc.URL, subID, reason, rawBytes)
				if rc.Client != nil && rc.Client.Traffic != nil {
					rc.Client.Traffic.RecordIncomingNonEvent(rc.URL, rawBytes, "CLOSED", subID)
				}
				rc.mu.Lock()
				delete(rc.activeSubs, subID)
				rc.mu.Unlock()
				if rc.Client != nil {
					if isRateLimitOrBanMessage(reason) {
						rc.Client.HandleRelayRateLimit(rc.URL, reason)
					}
					if strings.HasPrefix(subID, "gvoice_") {
						rc.Client.HandleVoiceSubClosed(rc.URL, subID, reason)
					} else if strings.HasPrefix(subID, "gecho_") || strings.HasPrefix(subID, "gdm_") {
						// Recover dropped echomail/DM subscription after a brief cooldown
						time.AfterFunc(5*time.Second, func() {
							if rc != nil && rc.Running && rc.IsConnected() && rc.Client != nil && rc.Client.IsReadRelay(rc.URL) {
								rc.Client.PromoteReadRelaysIfNeeded()
							}
						})
					}
				}
			default:
				subID := ""
				if len(rawArr) >= 2 {
					_ = json.Unmarshal(rawArr[1], &subID)
				}
				if rc.Client != nil && rc.Client.Traffic != nil {
					rc.Client.Traffic.RecordIncomingNonEvent(rc.URL, rawBytes, typeStr, subID)
				}
			}
		} else {
			if rc.Client != nil && rc.Client.Traffic != nil {
				rc.Client.Traffic.RecordIncomingNonEvent(rc.URL, rawBytes, "RAW", "")
			}
		}
	}

	rc.mu.Lock()
	if rc.WS == wsClient {
		rc.WS = nil
	}
	rc.mu.Unlock()
	wsClient.Close()
	return nil
}

func (rc *RelayConnection) handleAuthChallenge(challenge string) {
	rc.mu.Lock()
	if rc.Client == nil || !rc.Client.HasPrivKey() || rc.WS == nil {
		rc.mu.Unlock()
		return
	}
	if rc.lastAuthChallenge == challenge && time.Since(rc.lastAuthTime) < 10*time.Second {
		rc.mu.Unlock()
		return
	}
	rc.lastAuthChallenge = challenge
	rc.lastAuthTime = time.Now()
	clientRef := rc.Client
	pubKey := rc.Client.PubKeyBytes
	rc.mu.Unlock()

	pubHex := fmt.Sprintf("%x", pubKey)
	now := clock.Unix()
	authEv := &models.Event{
		PubKey:    pubHex,
		CreatedAt: now,
		Kind:      22242,
		Tags: [][]string{
			{"relay", rc.URL},
			{"challenge", challenge},
		},
		Content: "",
	}
	authEv.ID = authEv.ComputeID()
	idBytes, err := hex.DecodeString(authEv.ID)
	if err != nil {
		return
	}
	var sigBytes []byte
	err = clientRef.WithPrivKey(func(priv []byte) error {
		var sErr error
		sigBytes, sErr = crypto.SchnorrSign(idBytes, priv, nil)
		return sErr
	})
	if err != nil {
		logger.Log("RELAY_AUTH_ERR", "%s: signing failed: %v", rc.URL, err)
		return
	}
	authEv.Sig = fmt.Sprintf("%x", sigBytes)

	// Send AUTH response frame
	rc.sendRaw([]interface{}{"AUTH", authEv})
	logger.Log("RELAY_AUTH_TX", "%s: Sent NIP-42 AUTH response event=%s", rc.URL, authEv.ID[:min(8, len(authEv.ID))])
}

// Reconnect closes the underlying connection to force an immediate reconnect and subscription refresh.
func (rc *RelayConnection) Reconnect() {
	rc.mu.Lock()
	rc.forceImmediateReconnect = true
	ws := rc.WS
	rc.WS = nil
	ch := rc.ensureWakeChanLocked()
	rc.mu.Unlock()
	if ch != nil {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
	if ws != nil {
		ws.Close()
	}
}

// computeDMLookbackSince calculates the `since` timestamp for gdm_ (Kind 1059) subscriptions.
// NIP-59 Gift Wraps randomize created_at up to 48h (172800s) in the past, so on initial
// startup sync or full manual refresh we look back 48h relative to dmSyncTS, while keeping
// a tight 2h (7200s) window on subsequent in-session reconnects to save battery.
func computeDMLookbackSince(dmSyncTS, nowTS, lookback7d, lookback30d int64, isFullSync, isInitialSync bool) int64 {
	if dmSyncTS <= 0 {
		return lookback7d
	}
	if isFullSync {
		return max(dmSyncTS-172800, lookback30d)
	}
	if isInitialSync {
		return max(dmSyncTS-172800, lookback7d)
	}
	return max(dmSyncTS-7200, lookback7d)
}

func (rc *RelayConnection) SubscribeArea(channelID string, pubKeyBytes []byte) {
	rc.mu.Lock()
	ws := rc.WS
	sendFn := rc.sendRawFunc
	rc.mu.Unlock()
	if ws == nil && sendFn == nil {
		return
	}

	pubHex := fmt.Sprintf("%x", pubKeyBytes)
	pfx := pubHex
	if len(pfx) > 8 {
		pfx = pfx[:8]
	}

	netKey := models.BBS_NETWORK_TAG
	if rc.Client != nil && rc.Client.NetworkKey != "" {
		netKey = rc.Client.NetworkKey
	}

	netTags := []string{netKey, strings.ToLower(netKey), strings.ToUpper(netKey)}
	if netKey == models.BBS_NETWORK_TAG || netKey == "" {
		netTags = []string{models.BBS_NETWORK_TAG, strings.ToLower(models.BBS_NETWORK_TAG), "nostr_bbs"}
	} else if !models.IsDefaultNetwork(netKey) {
		if rt := crypto.SecretNetworkRoutingTag(netKey); rt != "" {
			netTags = append([]string{rt}, netTags...)
		}
	}
	netTags = deduplicateStrings(netTags)

	// Deterministic subscription IDs per public key prefix to ensure NIP-01 in-place overwriting and prevent relay leaks
	profSubID := fmt.Sprintf("gprof_%s", pfx)
	echoSubID := fmt.Sprintf("gecho_%s", pfx)
	dmSubID := fmt.Sprintf("gdm_%s", pfx)
	voiceSubID := fmt.Sprintf("gvoice_%s", pfx)
	sentSubID := fmt.Sprintf("gsent_%s", pfx)
	presSubID := fmt.Sprintf("gpres_%s", pfx)
	presContactsSubID := fmt.Sprintf("gpres_c_%s", pfx)
	uareasSubID := fmt.Sprintf("guareas_%s", pfx)

	// Close any previously registered subscriptions on this connection to prevent leaks
	rc.mu.Lock()
	oldSubs := make([]string, 0, len(rc.activeSubs))
	for sID := range rc.activeSubs {
		oldSubs = append(oldSubs, sID)
	}
	rc.mu.Unlock()

	for _, sID := range oldSubs {
		_ = rc.sendRaw([]interface{}{"CLOSE", sID})
	}

	nowTS := clock.Unix()
	lookback30d := nowTS - (30 * 86400)
	lookback7d := nowTS - (7 * 86400)
	lookback3d := nowTS - (3 * 86400)

	// Echomail / Conferences and DM lookback windows:
	// Tracked separately per profile via sync_state.
	// If a profile was recently active, it requests ONLY the delta since last sync (minus 120s safety buffer).
	// If a profile is brand new or has no sync history, it looks back ONE WEEK only —
	// first connect must be fast; full 30-day history is fetched only on explicit manual refresh.
	var echoLookbackSince int64
	var dmLookbackSince int64
	isFullSync := false

	isSecretNet := rc.Client != nil && rc.Client.NetworkKey != models.BBS_NETWORK_TAG && rc.Client.NetworkKey != ""

	var minAreaSyncTS int64 = 0
	if rc.Client != nil {
		var areaNames []string
		rc.Client.mu.RLock()
		for _, ea := range rc.Client.AreasList {
			if ea != nil && ea.Name != "NETMAIL" {
				areaNames = append(areaNames, ea.Name)
			}
		}
		rc.Client.mu.RUnlock()

		for _, areaName := range areaNames {
			ts := rc.Client.GetAreaSyncTimestamp(areaName)
			if rc.Client != nil {
				wm := rc.Client.GetAreaWatermark(areaName)
				if wm > ts {
					ts = wm
				}
			}
			if ts > 0 {
				if minAreaSyncTS == 0 || ts < minAreaSyncTS {
					minAreaSyncTS = ts
				}
			}
		}
	}

	if rc.Client != nil {
		isFullSync = rc.Client.IsFullSyncRequested()
		echoSyncTS := rc.Client.GetFeedSyncTimestamp("echo")
		effectiveEchoTS := max(echoSyncTS, minAreaSyncTS)

		if isFullSync {
			// On manual refresh: perform deep 30-day catchup across all public conferences
			echoLookbackSince = lookback30d
		} else if effectiveEchoTS > 0 {
			echoLookbackSince = max(effectiveEchoTS-120, lookback7d)
		} else if rc.Client.IsMeteredNetwork() {
			echoLookbackSince = lookback3d
		} else {
			echoLookbackSince = lookback30d
		}

		purgedWM := rc.Client.GetAreaWatermark("*")
		if purgedWM > echoLookbackSince {
			echoLookbackSince = purgedWM
		}

		dmSyncTS := rc.Client.GetFeedSyncTimestamp("dm")
		dmLookbackSince = computeDMLookbackSince(dmSyncTS, nowTS, lookback7d, lookback30d, isFullSync, rc.Client.IsInitialDMSyncPending())
	} else {
		echoLookbackSince = lookback30d
		dmLookbackSince = lookback7d
	}

	if echoLookbackSince > nowTS-120 {
		echoLookbackSince = nowTS - 120
	}
	if dmLookbackSince > nowTS-120 {
		dmLookbackSince = nowTS - 120
	}
	lookbackSince := echoLookbackSince

	isLowPower := false
	if rc.Client != nil {
		rc.Client.mu.RLock()
		isLowPower = rc.Client.isLowPowerMode
		rc.Client.mu.RUnlock()
	}

	// Check whether this relay is selected for active reading of non-voice feeds (Read Pool: max 2 relays)
	isReadRelay := false
	isCatalogRelay := false
	if rc.Client != nil {
		isReadRelay = rc.Client.IsReadRelay(rc.URL)
		isCatalogRelay = rc.Client.IsCatalogRelay(rc.URL)
	}

	relayEchoLookback := echoLookbackSince
	relayDMLookback := dmLookbackSince

	newSubs := make(map[string]bool)
	registerSub := func(id string, req []interface{}) {
		newSubs[id] = true
		rc.mu.Lock()
		if rc.activeSubs == nil {
			rc.activeSubs = make(map[string]bool)
		}
		rc.activeSubs[id] = true
		if rc.eoseSubs != nil {
			delete(rc.eoseSubs, id)
		}
		rc.mu.Unlock()
		_ = rc.sendRaw(req)
	}

	// 1. Real-Time Ephemeral Voice Signaling (Kinds 20004, 20005)
	// Audio streaming (Kind 20006) is explicitly handled via dedicated p2pv_ and sgv_ subscriptions with #c tags and live since!
	voiceKinds := []int{20004, 20005}
	voiceFilter := map[string]interface{}{
		"kinds": voiceKinds,
		"#p":    []string{pubHex, strings.ToLower(pubHex), strings.ToUpper(pubHex)},
		"since": clock.Unix() - 25,
	}
	registerSub(voiceSubID, []interface{}{"REQ", voiceSubID, voiceFilter})
	if rc.Client != nil {
		go rc.Client.ResendPendingCallOfferToRelay(rc)
	}

	// 1.05 Software Updater Manifest & Endpoints Config (Kind 30099)
	// Kind 30099 is a NIP-33 parameterized replaceable event: relays keep only the
	// latest release/endpoints per (pubkey, d-tag). Omitting `since` prevents local
	// watermarks from hiding the stored event, and sending it ahead of heavy backfill
	// ensures compact (~10 KiB) manifests arrive before any ~16 KiB per-flow DPI cutoff.
	updDTags := []string{updater.ManifestDTag, updater.EndpointsDTag}
	if !models.IsSelfUpdaterEnabled() {
		updDTags = []string{updater.EndpointsDTag}
	}
	updFilter := map[string]interface{}{
		"kinds": []int{updater.ManifestNostrKind},
		"#d":    updDTags,
		"limit": 5,
	}

	// Standby Write/Voice-only mode for non-read relays:
	// If this relay is NOT selected in the 1-2 Read Relays pool, it accepts outbound writes (BroadcastEvent),
	// live voice streaming, and a lightweight one-shot updater check (closed on EOSE),
	// without registering heavy non-voice feeds (DMs, echomail, presence).
	if !isReadRelay {
		if !isLowPower {
			standbyUpdSubID := fmt.Sprintf("upd_chk_%s", pfx)
			registerSub(standbyUpdSubID, []interface{}{"REQ", standbyUpdSubID, updFilter})
		}
		// Also register active voice rooms or P2P calls if ongoing
		if rc.Client != nil && rc.Client.SecretGroups != nil {
			activeVoice := rc.Client.SecretGroups.GetActiveVoice()
			if activeVoice != nil && activeVoice.IsConnected && activeVoice.Topic != "" {
				sgvSubID := "sgv_" + activeVoice.Topic
				if len(sgvSubID) > 16 {
					sgvSubID = sgvSubID[:16]
				}
				sgvFilter := map[string]interface{}{
					"kinds": []int{20006},
					"#t":    []string{activeVoice.Topic},
					"since": clock.Unix() - 45,
				}
				registerSub(sgvSubID, []interface{}{"REQ", sgvSubID, sgvFilter})
			}
		}
		if rc.Client != nil {
			rc.Client.mu.RLock()
			activeCall := rc.Client.ActiveCall
			rc.Client.mu.RUnlock()
			if activeCall != nil && activeCall.Mode == "relay" && activeCall.Running {
				p2pvSubID := "p2pv_" + pubHex
				p2pvFilter := map[string]interface{}{
					"kinds": []int{20006},
					"#p":    []string{pubHex},
					"since": clock.Unix() - 15,
				}
				if bt := activeCall.GetBlindTopic(); bt != "" {
					p2pvSubID = "p2pv_" + bt
					p2pvFilter = map[string]interface{}{
						"kinds": []int{20006},
						"#t":    []string{bt},
						"since": clock.Unix() - 15,
					}
				}
				if len(p2pvSubID) > 16 {
					p2pvSubID = p2pvSubID[:16]
				}
				registerSub(p2pvSubID, []interface{}{"REQ", p2pvSubID, p2pvFilter})
			}
			for _, bt := range rc.Client.GetActiveFileBlindTopics() {
				p2pfSubID := "p2pf_" + bt
				if len(p2pfSubID) > 16 {
					p2pfSubID = p2pfSubID[:16]
				}
				registerSub(p2pfSubID, []interface{}{"REQ", p2pfSubID, map[string]interface{}{
					"kinds": []int{20005},
					"#t":    []string{bt},
					"since": clock.Unix() - 30,
				}})
			}
		}

		activeSubCount := len(newSubs)
		rc.mu.Lock()
		rc.activeSubs = newSubs
		rc.mu.Unlock()
		logger.Log("RELAY_SUB", "%s: [STANDBY_WRITE_VOICE] non-read relay, subscribed to voice/signaling (active_subs=%d)", rc.URL, activeSubCount)
		return
	}

	// 1.1 Priority Live Gift Wrap Call Signaling (Kind 1059) on Read Relays:
	// Keeps recent call offers/answers out of the heavy historical gdm_ backfill queue on cold-start Tor.
	voiceWrapSubID := fmt.Sprintf("gvoice_wrap_%s", pfx)
	voiceWrapFilter := map[string]interface{}{
		"kinds": []int{models.KIND_GIFT_WRAP},
		"#p":    []string{pubHex, strings.ToLower(pubHex), strings.ToUpper(pubHex)},
		"limit": 30,
		"since": clock.Unix() - 120,
	}
	registerSub(voiceWrapSubID, []interface{}{"REQ", voiceWrapSubID, voiceWrapFilter})

	// 1.2 Priority Software Updater Manifest & Endpoints Subscription on Read Relays:
	// Sent ahead of gdm_/gdir_/gecho_/gprof_ backfill so manifests arrive prior to any ~16 KiB flow stall.
	if !isLowPower {
		updSubID := fmt.Sprintf("gupd_%s", pfx)
		registerSub(updSubID, []interface{}{"REQ", updSubID, updFilter})
	}

	// 2. Incoming Direct Messages & Gift Wraps (Kinds 4, 5, 1059, 20059) on Read Relays
	dmFilter := map[string]interface{}{
		"kinds": []int{4, 5, models.KIND_GIFT_WRAP, models.KIND_EPHEMERAL_DM, 20059},
		"#p":    []string{pubHex, strings.ToLower(pubHex), strings.ToUpper(pubHex)},
		"limit": 250,
		"since": relayDMLookback,
	}
	registerSub(dmSubID, []interface{}{"REQ", dmSubID, dmFilter})

	// In low-power background mode (screen off), ONLY DMs and call signaling remain active on Read Relays
	if isLowPower {
		activeSubCount := len(newSubs)
		rc.mu.Lock()
		rc.activeSubs = newSubs
		rc.mu.Unlock()
		logger.Log("RELAY_SUB", "%s: [LOW_POWER] subscribed ONLY to DMs & call signaling for pub=%s (lookback_since=%d, active_subs=%d)", rc.URL, pfx, echoLookbackSince, activeSubCount)
		return
	}

	// 1.5 Network Directory Subscription (Kind 30382 - NIP-33 Parameterized Replaceable Event / Address Book)
	// Query Kind 30382 using delta watermark once synced, falling back to 180 days (30 days on low-power/metered) on initial sync.
	dirLiveSubID := fmt.Sprintf("gdir_%s", pfx)
	sanNetKey := models.SanitizeNetworkKey(netKey)
	dirLookbackSince := nowTS - (180 * 86400)
	if rc.Client != nil {
		dirSyncTS := rc.Client.GetDirectorySyncTimestamp(sanNetKey)
		if dirSyncTS > 0 && !isFullSync {
			dirLookbackSince = max(dirSyncTS-3600, nowTS-(180*86400))
		} else if !isFullSync && (isLowPower || rc.Client.IsMeteredNetwork()) {
			dirLookbackSince = nowTS - (30 * 86400)
		}
	}
	var dirFilterTags []string
	if sanNetKey == models.BBS_NETWORK_TAG || sanNetKey == "" {
		dirFilterTags = []string{models.BBS_NETWORK_TAG, "nostr_bbs", "directory"}
	} else {
		dirFilterTags = []string{sanNetKey}
	}
	reqDir := []interface{}{
		"REQ",
		dirLiveSubID,
		map[string]interface{}{
			"kinds": []int{models.KIND_NETWORK_DIRECTORY},
			"#d":    []string{models.DIRECTORY_D_TAG},
			"#t":    dirFilterTags,
			"since": dirLookbackSince,
			"limit": 500,
		},
	}
	registerSub(dirLiveSubID, reqDir)

	// 1.7 7-day Rotating Signed Prekey Bundles (Kind 30078)
	spkSubID := fmt.Sprintf("gspk_%s", pfx)
	spkFilter := map[string]interface{}{
		"kinds": []int{models.KIND_SIGNED_PREKEY},
		"#d":    []string{models.SPK_D_TAG},
		"since": nowTS - int64(14*24*3600),
		"limit": 100,
	}
	registerSub(spkSubID, []interface{}{"REQ", spkSubID, spkFilter})

	catalogSyncTS := int64(0)
	if rc.Client != nil {
		catalogSyncTS = rc.Client.GetCatalogSyncTimestamp(sanNetKey)
	}
	catalogRecent := !isFullSync && catalogSyncTS > 0 && (nowTS-catalogSyncTS) < (12*3600)
	catalogSince := lookback30d
	if !isFullSync && catalogSyncTS > 0 {
		catalogSince = max(catalogSyncTS-3600, lookback30d)
	}

	rc.mu.Lock()
	doOneShotCatalog := isCatalogRelay && !catalogRecent && (!rc.catalogSynced || isFullSync)
	if doOneShotCatalog {
		rc.catalogSynced = true
	}
	rc.mu.Unlock()

	// 0. Profile metadata for Nostr BBS users (Kind 0)
	// Query ONLY when catalog needs catchup from top catalog relays with limit 10 to conserve bandwidth
	if doOneShotCatalog {
		reqProfiles := []interface{}{
			"REQ",
			profSubID,
			map[string]interface{}{
				"kinds": []int{0},
				"#t":    netTags,
				"limit": 10,
				"since": max(catalogSince, echoLookbackSince),
			},
		}
		registerSub(profSubID, reqProfiles)
	}

	// 1. Unified BBS echo messages for this network (Kinds: 1, 5, 42, 1984, 20001)
	// For conferences with active retention watermarks (purged for this profile), we construct
	// dedicated filters with their individual since watermarks so relays NEVER return purged history!
	type areaSubInfo struct {
		name        string
		tags        []string
		hexIDs      []string
		since       int64
		hasCustomWM bool
	}

	var areaInfos []areaSubInfo
	if rc.Client != nil {
		var areasCopy []*models.EchoArea
		rc.Client.mu.RLock()
		if len(rc.Client.AreasList) > 0 {
			areasCopy = make([]*models.EchoArea, len(rc.Client.AreasList))
			copy(areasCopy, rc.Client.AreasList)
		}
		rc.Client.mu.RUnlock()

		for _, ea := range areasCopy {
			if ea == nil || ea.Name == "NETMAIL" {
				continue
			}
			canonName := storage.CanonicalAreaName(ea.Name)
			legacyDoubleDot := strings.ReplaceAll(canonName, ".", "..")

			var aTags []string
			if storage.IsLegitimateBBSArea(ea.Name, netKey, "") {
				aTags = append(aTags, ea.Name, strings.ToUpper(ea.Name), strings.ToLower(ea.Name))
				if canonName != "" {
					aTags = append(aTags, canonName, strings.ToUpper(canonName), strings.ToLower(canonName))
				}
				if legacyDoubleDot != "" {
					aTags = append(aTags, legacyDoubleDot, strings.ToUpper(legacyDoubleDot), strings.ToLower(legacyDoubleDot))
				}
			}

			var aHexIDs []string
			if ea.ID != "" {
				aHexIDs = append(aHexIDs, ea.ID)
			}
			if canonName != "" {
				hCanon := sha256.Sum256([]byte(fmt.Sprintf("%s_area_%s", netKey, strings.ToLower(canonName))))
				aHexIDs = append(aHexIDs, hex.EncodeToString(hCanon[:]))
			}
			if legacyDoubleDot != "" {
				hLegacy := sha256.Sum256([]byte(fmt.Sprintf("%s_area_%s", netKey, strings.ToLower(legacyDoubleDot))))
				aHexIDs = append(aHexIDs, hex.EncodeToString(hLegacy[:]))
			}

			// Compute individual effective since for this specific area
			areaSince := rc.Client.GetAreaSyncTimestamp(ea.Name)
			var areaWM int64
			if rc.Client != nil {
				areaWM = rc.Client.GetAreaWatermark(ea.Name)
			}

			hasCustomWM := false
			if areaWM > 0 {
				hasCustomWM = true
			}

			if isSecretNet {
				if isFullSync {
					if areaWM > 0 {
						areaSince = areaWM
					} else {
						areaSince = 0
					}
				} else {
					if areaSince > 0 {
						areaSince = max(areaSince-120, 1)
					}
					if areaWM > 0 && areaSince < areaWM {
						areaSince = areaWM
					}
				}
			} else if isFullSync {
				// User explicitly requested manual refresh: look back 30 days!
				areaSince = lookback30d
				if areaWM > 0 && areaSince < areaWM {
					areaSince = areaWM
				}
			} else {
				if areaSince <= 0 {
					areaSince = lookback7d
				} else {
					areaSince = max(areaSince-120, lookback7d)
				}
				if areaWM > 0 && areaSince < areaWM {
					areaSince = areaWM
				}
			}

			areaInfos = append(areaInfos, areaSubInfo{
				name:        ea.Name,
				tags:        deduplicateStrings(aTags),
				hexIDs:      filterHex64(aHexIDs),
				since:       areaSince,
				hasCustomWM: hasCustomWM,
			})
		}
	}

	type areaFilterGroup struct {
		since  int64
		tags   []string
		hexIDs []string
	}
	groupsBySince := make(map[int64]*areaFilterGroup)

	for _, info := range areaInfos {
		grp, ok := groupsBySince[info.since]
		if !ok {
			grp = &areaFilterGroup{since: info.since}
			groupsBySince[info.since] = grp
		}
		grp.tags = append(grp.tags, info.tags...)
		grp.hexIDs = append(grp.hexIDs, info.hexIDs...)
	}

	// Add general network tags (models.BBS_NETWORK_TAG, nostr_bbs)
	if len(netTags) > 0 || (!isSecretNet && (netKey == models.BBS_NETWORK_TAG || netKey == "")) {
		var extraNetTags []string
		extraNetTags = append(extraNetTags, netTags...)
		if !isSecretNet && (netKey == models.BBS_NETWORK_TAG || netKey == "") {
			extraNetTags = append(extraNetTags, models.BBS_NETWORK_TAG, strings.ToLower(models.BBS_NETWORK_TAG), "nostr_bbs")
		}

		targetSince := relayEchoLookback
		if isSecretNet {
			targetSince = 0
			if rc.Client != nil {
				if !isFullSync {
					if echoTS := rc.Client.GetFeedSyncTimestamp("echo"); echoTS > 0 {
						targetSince = max(echoTS-120, 1)
					}
				}
				wm := rc.Client.GetAreaWatermark("*")
				if wm > targetSince {
					targetSince = wm
				}
			}
		}
		grp, ok := groupsBySince[targetSince]
		if !ok {
			grp = &areaFilterGroup{since: targetSince}
			groupsBySince[targetSince] = grp
		}
		grp.tags = append(grp.tags, extraNetTags...)
	}

	// Build the unified echo subscription requests (combining #t and #e filters in a single REQ per NIP-01)
	// Nostr relays deduplicate events matching within a single subscription, completely preventing duplicate event deliveries!
	reqEchoT := []interface{}{"REQ", echoSubID}

	var sortedSinces []int64
	for s := range groupsBySince {
		sortedSinces = append(sortedSinces, s)
	}
	sort.Slice(sortedSinces, func(i, j int) bool {
		return sortedSinces[i] < sortedSinces[j]
	})

	for _, s := range sortedSinces {
		grp := groupsBySince[s]
		cleanTags := deduplicateStrings(grp.tags)
		if len(cleanTags) > 0 {
			f := map[string]interface{}{
				"kinds": []int{1, 5, 42, 1984, 20001},
				"#t":    cleanTags,
				"limit": 250,
			}
			if grp.since > 0 {
				f["since"] = grp.since
			}
			reqEchoT = append(reqEchoT, f)
		}

		cleanHex := filterHex64(grp.hexIDs)
		if len(cleanHex) > 0 {
			fE := map[string]interface{}{
				"kinds": []int{1, 5, 42, 1984, 20001},
				"#e":    cleanHex,
				"limit": 250,
			}
			if grp.since > 0 {
				fE["since"] = grp.since
			}
			reqEchoT = append(reqEchoT, fE)
		}
	}

	// Dedicated high-priority filter for the active selected conference
	activeArea := ""
	if rc.Client != nil {
		rc.Client.mu.RLock()
		activeArea = rc.Client.Area
		rc.Client.mu.RUnlock()
	}
	if activeArea != "" && activeArea != "NETMAIL" {
		canonActive := storage.CanonicalAreaName(activeArea)
		legacyDotActive := strings.ReplaceAll(canonActive, ".", "..")
		var activeTags []string
		activeTags = append(activeTags, activeArea, strings.ToUpper(activeArea), strings.ToLower(activeArea))
		if canonActive != "" {
			activeTags = append(activeTags, canonActive, strings.ToUpper(canonActive), strings.ToLower(canonActive))
		}
		if legacyDotActive != "" {
			activeTags = append(activeTags, legacyDotActive, strings.ToUpper(legacyDotActive), strings.ToLower(legacyDotActive))
		}
		cleanActiveTags := deduplicateStrings(activeTags)
		if len(cleanActiveTags) > 0 {
			fActive := map[string]interface{}{
				"kinds": []int{1, 5, 42, 1984, 20001},
				"#t":    cleanActiveTags,
				"limit": 250,
			}
			activeSince := rc.Client.GetAreaSyncTimestamp(activeArea)
			if isFullSync {
				fActive["since"] = lookback30d
			} else if activeSince <= 0 {
				fActive["since"] = lookback7d
			} else {
				fActive["since"] = max(activeSince-120, lookback7d)
			}
			reqEchoT = append(reqEchoT, fActive)
		}

		// Also add dedicated channel root filter in reqEchoT for NIP-28 channel indexers
		hActive := sha256.Sum256([]byte(fmt.Sprintf("%s_area_%s", netKey, strings.ToLower(canonActive))))
		var activeHexIDs []string
		activeHexIDs = append(activeHexIDs, hex.EncodeToString(hActive[:]))
		if legacyDotActive != "" && legacyDotActive != canonActive {
			hLegacy := sha256.Sum256([]byte(fmt.Sprintf("%s_area_%s", netKey, strings.ToLower(legacyDotActive))))
			activeHexIDs = append(activeHexIDs, hex.EncodeToString(hLegacy[:]))
		}
		cleanActiveHex := filterHex64(activeHexIDs)
		if len(cleanActiveHex) > 0 {
			fActiveE := map[string]interface{}{
				"kinds": []int{1, 5, 42, 1984, 20001},
				"#e":    cleanActiveHex,
				"limit": 250,
			}
			activeSince := rc.Client.GetAreaSyncTimestamp(activeArea)
			if isFullSync {
				fActiveE["since"] = lookback30d
			} else if activeSince <= 0 {
				fActiveE["since"] = lookback7d
			} else {
				fActiveE["since"] = max(activeSince-120, lookback7d)
			}
			reqEchoT = append(reqEchoT, fActiveE)
		}
	}

	if len(reqEchoT) > 2 {
		registerSub(echoSubID, reqEchoT)
	}

	// 3. Sent Direct Messages (Kind 4)
	sentFilter := map[string]interface{}{
		"kinds":   []int{4},
		"authors": []string{pubHex, strings.ToLower(pubHex), strings.ToUpper(pubHex)},
		"limit":   100,
		"since":   relayDMLookback,
	}
	registerSub(sentSubID, []interface{}{"REQ", sentSubID, sentFilter})

	// 4. Presence Heartbeats (Kind 20002) - Network Presence & Peer Capabilities
	var contactPubKeys []string
	if rc.Client != nil && rc.Client.Storage != nil {
		contactPubKeys = rc.Client.Storage.GetContactPubKeys()
	}

	// Query ONLY from top-2 lowest-latency catalog relays to eliminate ~70% duplicate presence traffic across connected relays
	if isCatalogRelay {
		presFilter := map[string]interface{}{
			"kinds": []int{20002},
			"#t":    []string{fmt.Sprintf("%s_presence", netKey), "presence"},
			"since": clock.Unix() - 180,
		}
		registerSub(presSubID, []interface{}{"REQ", presSubID, presFilter})
	}

	// 5. Secret Groups Subscription (Kinds 42, 20005, 20006 on blind #t topics and #e channel roots)
	// Secret group epoch topics (#t) are cryptographically isolated HMACs (last 7 days window).
	// We query them across all relays with the standard one-week lookback so that peer group
	// messages and recent history are retrieved reliably without heavy initial sync.
	if rc.Client != nil && rc.Client.SecretGroups != nil {
		sgTopics := rc.Client.SecretGroups.GetActiveTopics()
		if len(sgTopics) > 0 {
			sgSubID := "sg_" + rc.URL
			if len(sgSubID) > 16 {
				sgSubID = sgSubID[:16]
			}
			sgLookback := lookback7d
			isFullSync := false
			if rc.Client != nil {
				isFullSync = rc.Client.IsFullSyncRequested()
			}
			if isFullSync {
				sgLookback = lookback30d
			} else {
				latestSGTS := rc.Client.SecretGroups.GetLatestMessageTimestamp()
				if rc.Client != nil {
					if sgSyncTS := rc.Client.GetFeedSyncTimestamp("sg"); sgSyncTS > latestSGTS {
						latestSGTS = sgSyncTS
					}
				}
				if latestSGTS > 0 {
					sgLookback = max(latestSGTS-120, lookback7d)
				}
			}
			if sgLookback > nowTS-120 {
				sgLookback = nowTS - 120
			}
			sgFilterT := map[string]interface{}{
				"kinds": []int{42, 20005},
				"#t":    sgTopics,
				"limit": 250,
				"since": sgLookback,
			}
			registerSub(sgSubID, []interface{}{"REQ", sgSubID, sgFilterT})
		}

		// If a group voice conference is active, immediately register dedicated live REQ subscription for Kind 20006
		activeVoice := rc.Client.SecretGroups.GetActiveVoice()
		if activeVoice != nil && activeVoice.IsConnected && activeVoice.Topic != "" {
			sgvSubID := "sgv_" + activeVoice.Topic
			if len(sgvSubID) > 16 {
				sgvSubID = sgvSubID[:16]
			}
			sgvFilter := map[string]interface{}{
				"kinds": []int{20006},
				"#t":    []string{activeVoice.Topic},
				"since": clock.Unix() - 45,
			}
			registerSub(sgvSubID, []interface{}{"REQ", sgvSubID, sgvFilter})
		}
	}

	// 5.1 If an individual P2P voice call is active in relay mode, register dedicated live REQ subscription for Kind 20006
	if rc.Client != nil {
		rc.Client.mu.RLock()
		activeCall := rc.Client.ActiveCall
		rc.Client.mu.RUnlock()
		if activeCall != nil && activeCall.Mode == "relay" && activeCall.Running {
			p2pvSubID := "p2pv_" + pubHex
			p2pvFilter := map[string]interface{}{
				"kinds": []int{20006},
				"#p":    []string{pubHex},
				"since": clock.Unix() - 45,
			}
			if bt := activeCall.GetBlindTopic(); bt != "" {
				p2pvSubID = "p2pv_" + bt
				p2pvFilter = map[string]interface{}{
					"kinds": []int{20006},
					"#t":    []string{bt},
					"since": clock.Unix() - 45,
				}
			}
			if len(p2pvSubID) > 16 {
				p2pvSubID = p2pvSubID[:16]
			}
			registerSub(p2pvSubID, []interface{}{"REQ", p2pvSubID, p2pvFilter})
		}
		for _, bt := range rc.Client.GetActiveFileBlindTopics() {
			p2pfSubID := "p2pf_" + bt
			if len(p2pfSubID) > 16 {
				p2pfSubID = p2pfSubID[:16]
			}
			registerSub(p2pfSubID, []interface{}{"REQ", p2pfSubID, map[string]interface{}{
				"kinds": []int{20005},
				"#t":    []string{bt},
				"since": clock.Unix() - 30,
			}})
		}
	}

	if len(contactPubKeys) > 0 {
		presContactsFilter := map[string]interface{}{
			"kinds":   []int{20002},
			"authors": contactPubKeys,
			"since":   clock.Unix() - 180,
		}
		registerSub(presContactsSubID, []interface{}{"REQ", presContactsSubID, presContactsFilter})
	}

	// 5. User Subscribed Echo Areas List (Kind 30005) & Kind 40 (Channel / Echo Area Creation)
	var areaFilterTags []string
	if netKey == models.BBS_NETWORK_TAG || netKey == "" {
		areaFilterTags = []string{models.BBS_NETWORK_TAG, "nostr_bbs"}
	} else {
		areaFilterTags = []string{netKey}
	}

	// 5.1 Real-time live creation of new channels / areas (0 bytes historical overhead)
	uareasLiveSubID := fmt.Sprintf("gualive_%s", pfx)
	reqLiveAreas := []interface{}{
		"REQ",
		uareasLiveSubID,
		map[string]interface{}{
			"kinds": []int{models.KIND_USER_AREAS_LIST, 40},
			"#t":    areaFilterTags,
			"since": nowTS - 10,
		},
	}
	registerSub(uareasLiveSubID, reqLiveAreas)

	// 5.2 Initial catalog discovery query: ONLY once per connection on top catalog relays, limit 15
	if doOneShotCatalog {
		reqUserAreas := []interface{}{
			"REQ",
			uareasSubID,
			map[string]interface{}{
				"kinds": []int{models.KIND_USER_AREAS_LIST, 40},
				"#t":    areaFilterTags,
				"limit": 15,
				"since": catalogSince,
			},
			map[string]interface{}{
				"kinds": []int{models.KIND_USER_AREAS_LIST},
				"#d":    []string{fmt.Sprintf("%s%s", models.BBS_USER_AREAS_D_TAG_PREFIX, netKey)},
				"limit": 15,
				"since": catalogSince,
			},
		}
		registerSub(uareasSubID, reqUserAreas)

		// Safety timeout: close one-shot historical discovery query after 10s if relay never sends EOSE
		time.AfterFunc(10*time.Second, func() {
			if rc != nil && rc.IsConnected() {
				_ = rc.CloseSubDirect(uareasSubID)
				_ = rc.CloseSubDirect(profSubID)
			}
		})
	}

	activeSubCount := len(newSubs)
	rc.mu.Lock()
	rc.activeSubs = newSubs
	rc.mu.Unlock()

	logger.Log("RELAY_SUB", "%s: sent delta subscriptions for pub=%s (lookback_since=%d, active_subs=%d)", rc.URL, pfx, lookbackSince, activeSubCount)
}

// EnterLowPowerMode closes all non-essential subscriptions (echo conferences, presence, etc.)
// keeping ONLY incoming DMs (gdm_*) and call signaling (gvoice_*) alive on this relay.
func (rc *RelayConnection) EnterLowPowerMode() {
	if rc == nil {
		return
	}
	rc.mu.Lock()
	if !rc.Running {
		rc.mu.Unlock()
		return
	}
	toClose := make([]string, 0)
	for sID := range rc.activeSubs {
		if strings.HasPrefix(sID, "gdm_") || strings.HasPrefix(sID, "gvoice_") {
			continue
		}
		toClose = append(toClose, sID)
	}
	for _, sID := range toClose {
		delete(rc.activeSubs, sID)
	}
	hasWS := (rc.WS != nil)
	rc.mu.Unlock()

	if hasWS {
		for _, sID := range toClose {
			_ = rc.sendRaw([]interface{}{"CLOSE", sID})
		}
	}
	rc.SignalPingReset()
	logger.Log("RELAY_LOW_POWER", "%s: closed %d non-essential subscriptions for low-power mode (active: %d)", rc.URL, len(toClose), len(rc.activeSubs))
}

// ExitLowPowerMode triggers a delta resubscription to restore echo conferences and presence.
func (rc *RelayConnection) ExitLowPowerMode() {
	if rc == nil || !rc.Running {
		return
	}
	rc.WakeFromLowPower()
	rc.SignalPingReset()
	if rc.Client != nil {
		rc.SubscribeArea(rc.Client.ChannelID, rc.Client.PubKeyBytes)
	}
}

// DeactivateNonVoiceSubs closes all non-voice subscriptions (echo conferences, DMs, groups, presence, etc.)
// keeping ONLY real-time voice call signaling and audio streams active.
func (rc *RelayConnection) DeactivateNonVoiceSubs() {
	if rc == nil {
		return
	}
	rc.mu.Lock()
	if !rc.Running {
		rc.mu.Unlock()
		return
	}
	toClose := make([]string, 0)
	for sID := range rc.activeSubs {
		if strings.HasPrefix(sID, "gvoice_") || strings.HasPrefix(sID, "sgv_") || strings.HasPrefix(sID, "p2pv_") ||
			strings.HasPrefix(sID, "upd_") || strings.HasPrefix(sID, "gupd_") {
			continue
		}
		toClose = append(toClose, sID)
	}
	for _, sID := range toClose {
		delete(rc.activeSubs, sID)
	}
	hasWS := (rc.WS != nil)
	rc.mu.Unlock()

	if hasWS {
		for _, sID := range toClose {
			_ = rc.sendRaw([]interface{}{"CLOSE", sID})
		}
	}
	if len(toClose) > 0 {
		logger.Log("RELAY_READ_POOL", "%s: deactivated %d non-voice subscriptions (active: %d)", rc.URL, len(toClose), len(rc.activeSubs))
	}
}

// FlushRecentOutboundEvents sends any persistent outbound events from the last 10 minutes
// that have not yet received an OK acknowledgement from this relay.
func (rc *RelayConnection) FlushRecentOutboundEvents() {
	if rc == nil || rc.Client == nil || !rc.isRunning() {
		return
	}
	// Do not blast bulk unacknowledged events on connect into a relay penalized for ~16 KiB
	// per-flow DPI throttling — doing so immediately triggers another 16 KiB write timeout and
	// traps the standby connection in an endless reconnect storm. Healthy relays receive the outbox.
	if rc.IsBulkThrottled() {
		return
	}
	unacked := rc.Client.GetUnackedRecentOutboundEvents(rc.URL)
	if len(unacked) == 0 {
		return
	}
	logger.Log("RELAY_SYNC_OUTBOX", "%s: Flushing %d unacknowledged recent outbound event(s) on connect", rc.URL, len(unacked))
	for _, ev := range unacked {
		if ev != nil && rc.IsConnected() {
			_ = rc.SendEventDirect(ev)
		}
	}
}

func (rc *RelayConnection) SendEvent(ev *models.Event) {
	if ev == nil {
		return
	}
	payload := []interface{}{"EVENT", ev}
	maxAttempts := 12
	if ev.Kind < 20000 || ev.Kind >= 30000 {
		maxAttempts = 25 // 7.5s for persistent events so 3s reconnect + TLS handshake completes
	}
	for attempt := 0; attempt < maxAttempts; attempt++ {
		rc.mu.Lock()
		ws := rc.WS
		running := rc.Running
		rc.mu.Unlock()

		if ws != nil || rc.sendRawFunc != nil {
			logger.Log("RELAY_TX", "%s: Sending Event Kind=%d ID=%s", rc.URL, ev.Kind, ev.ID[:min(8, len(ev.ID))])
			if err := rc.sendRaw(payload); err == nil {
				return
			}
		}
		if !running {
			logger.Log("RELAY_TX_SKIP", "%s: Relay not running, skipping Event %s", rc.URL, ev.ID[:min(8, len(ev.ID))])
			return
		}
		time.Sleep(300 * time.Millisecond)
	}
	logger.Log("RELAY_TX_FAIL", "%s: Failed to send Event %s (ws == nil or write failed after %d attempts)", rc.URL, ev.ID[:min(8, len(ev.ID))], maxAttempts)
}

func (rc *RelayConnection) SendEventDirect(ev *models.Event) error {
	if ev == nil {
		return errors.New("nil event")
	}
	if ev.Kind == 20006 && !IsVoiceStreamingSupported(rc.URL) {
		return errors.New("relay does not support high-bandwidth voice streaming")
	}
	payload := []interface{}{"EVENT", ev}
	return rc.sendRaw(payload)
}

// SendReqDirect immediately registers and sends a targeted REQ subscription to the relay.
func (rc *RelayConnection) SendReqDirect(subID string, filter map[string]interface{}) error {
	rc.mu.Lock()
	if rc.WS == nil {
		rc.mu.Unlock()
		return errors.New("not connected")
	}
	rc.activeSubs[subID] = true
	rc.mu.Unlock()
	return rc.sendRaw([]interface{}{"REQ", subID, filter})
}

// CloseSubDirect closes a targeted subscription on the relay.
func (rc *RelayConnection) CloseSubDirect(subID string) error {
	rc.mu.Lock()
	if rc.WS == nil {
		rc.mu.Unlock()
		return nil
	}
	delete(rc.activeSubs, subID)
	rc.mu.Unlock()
	return rc.sendRaw([]interface{}{"CLOSE", subID})
}

// CloseEchoCatchupSubs closes any gecho_ or gechoe_ subscriptions on this connection,
// reverting a secondary relay back to economic mode (only DMs and voice signaling).
func (rc *RelayConnection) CloseEchoCatchupSubs() {
	if rc == nil {
		return
	}
	rc.mu.Lock()
	var echoSubs []string
	for subID := range rc.activeSubs {
		if strings.HasPrefix(subID, "gecho_") || strings.HasPrefix(subID, "gechoe_") {
			echoSubs = append(echoSubs, subID)
		}
	}
	for _, sID := range echoSubs {
		delete(rc.activeSubs, sID)
	}
	rc.mu.Unlock()

	for _, sID := range echoSubs {
		_ = rc.sendRaw([]interface{}{"CLOSE", sID})
		logger.Log("RELAY_SUB", "%s: [SECONDARY_OUTBOX] Closed echo catchup sub %s, returning to economic mode", rc.URL, sID)
	}
}

// ResubscribeVoice cleanly restores the voice subscription on this relay if it was closed or dropped.
func (rc *RelayConnection) ResubscribeVoice() {
	rc.mu.Lock()
	if rc.WS == nil || rc.Client == nil || len(rc.Client.PubKeyBytes) != 32 {
		rc.mu.Unlock()
		return
	}
	pubHex := fmt.Sprintf("%x", rc.Client.PubKeyBytes)
	pfx := pubHex[:min(8, len(pubHex))]
	voiceSubID := fmt.Sprintf("gvoice_%s", pfx)
	if rc.activeSubs[voiceSubID] {
		rc.mu.Unlock()
		return
	}
	rc.activeSubs[voiceSubID] = true
	rc.mu.Unlock()

	kinds := []int{20004, 20005}
	filter := map[string]interface{}{
		"kinds": kinds,
		"#p":    []string{pubHex, strings.ToLower(pubHex), strings.ToUpper(pubHex)},
		"since": clock.Unix() - 25,
	}
	_ = rc.sendRaw([]interface{}{"REQ", voiceSubID, filter})
	logger.Log("RELAY_VOICE_RESUB", "Resubscribed voice signaling on %s: sub=%s (kinds=%v)", rc.URL, voiceSubID, kinds)
}

// ForceVoiceSubscription ensures the high-priority voice subscription is actively registered and sent to the relay.
func (rc *RelayConnection) ForceVoiceSubscription() {
	go func() {
		for i := 0; i < 15; i++ {
			rc.mu.Lock()
			hasWS := (rc.WS != nil)
			hasClient := (rc.Client != nil && len(rc.Client.PubKeyBytes) == 32)
			rc.mu.Unlock()
			if hasWS && hasClient {
				rc.mu.Lock()
				pubHex := fmt.Sprintf("%x", rc.Client.PubKeyBytes)
				pfx := pubHex[:min(8, len(pubHex))]
				voiceSubID := fmt.Sprintf("gvoice_%s", pfx)
				rc.activeSubs[voiceSubID] = true
				rc.mu.Unlock()

				kinds := []int{20004, 20005}
				filter := map[string]interface{}{
					"kinds": kinds,
					"#p":    []string{pubHex, strings.ToLower(pubHex), strings.ToUpper(pubHex)},
					"since": clock.Unix() - 25,
				}
				_ = rc.sendRaw([]interface{}{"REQ", voiceSubID, filter})
				logger.Log("RELAY_VOICE_FORCE_SUB", "Force-registered voice signaling on %s: sub=%s (kinds=%v)", rc.URL, voiceSubID, kinds)
				return
			}
			time.Sleep(100 * time.Millisecond)
		}
	}()
}

func (rc *RelayConnection) SendRaw(v interface{}) {
	_ = rc.sendRaw(v)
}

func (rc *RelayConnection) sendRaw(v interface{}) error {
	rc.mu.Lock()
	fn := rc.sendRawFunc
	rc.mu.Unlock()
	if fn != nil {
		return fn(v)
	}
	data, err := models.CanonicalJSON(v)
	if err != nil {
		data, err = json.Marshal(v)
	}
	if err != nil {
		return err
	}
	rc.mu.Lock()
	ws := rc.WS
	rc.mu.Unlock()
	if ws != nil {
		rc.RecordConnBytes(0, int64(len(data)))
		if err := ws.WriteText(string(data)); err != nil {
			logger.Log("RELAY_TX_ERR", "%s: WriteText error: %v, closing socket to reconnect", rc.URL, err)
			stalled := rc.RecordBulkStallIfApplicable(err)
			bulkThrottled := stalled || rc.IsBulkThrottled()
			rc.mu.Lock()
			if !bulkThrottled {
				rc.forceImmediateReconnect = true
			}
			rc.WS = nil
			rc.mu.Unlock()
			ws.Close()
			return err
		}
		return nil
	}
	return errors.New("relay websocket is nil")
}

func (rc *RelayConnection) IsConnected() bool {
	rc.mu.Lock()
	defer rc.mu.Unlock()
	return (rc.Running && rc.WS != nil) || rc.sendRawFunc != nil
}

// Ping sends a WebSocket ping frame to test connection liveness. Returns error if connection is dead.
func (rc *RelayConnection) Ping() error {
	rc.mu.Lock()
	ws := rc.WS
	rc.mu.Unlock()
	if ws == nil {
		return errors.New("not connected")
	}
	return ws.WritePing()
}

func (rc *RelayConnection) GetActiveSubIDs() []string {
	if rc == nil {
		return nil
	}
	rc.mu.Lock()
	defer rc.mu.Unlock()
	res := make([]string, 0, len(rc.activeSubs))
	for sID := range rc.activeSubs {
		res = append(res, sID)
	}
	return res
}

// HasActiveSub checks if a subscription ID is currently active on this relay connection.
func (rc *RelayConnection) HasActiveSub(subID string) bool {
	if rc == nil {
		return false
	}
	rc.mu.Lock()
	defer rc.mu.Unlock()
	return rc.activeSubs[subID]
}

func (rc *RelayConnection) Close() {
	rc.mu.Lock()
	rc.Running = false
	rc.lowPowerSuspended = false
	subs := make([]string, 0, len(rc.activeSubs))
	for sID := range rc.activeSubs {
		subs = append(subs, sID)
	}
	rc.activeSubs = make(map[string]bool)
	ws := rc.WS
	rc.WS = nil
	wakeCh := rc.lowPowerWakeChan
	rc.mu.Unlock()

	if wakeCh != nil {
		select {
		case wakeCh <- struct{}{}:
		default:
		}
	}
	for _, sID := range subs {
		_ = rc.sendRaw([]interface{}{"CLOSE", sID})
	}
	if ws != nil {
		ws.Close()
	}
}

func deduplicateStrings(items []string) []string {
	seen := make(map[string]bool)
	var res []string
	for _, it := range items {
		clean := strings.TrimSpace(it)
		if clean != "" && !seen[clean] {
			seen[clean] = true
			res = append(res, clean)
		}
	}
	return res
}

func isHex64(s string) bool {
	if len(s) != 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') && (c < 'A' || c > 'F') {
			return false
		}
	}
	return true
}

func filterHex64(items []string) []string {
	seen := make(map[string]bool)
	var res []string
	for _, it := range items {
		clean := strings.ToLower(strings.TrimSpace(it))
		if isHex64(clean) && !seen[clean] {
			seen[clean] = true
			res = append(res, clean)
		}
	}
	return res
}

func isRateLimitOrBanMessage(msg string) bool {
	if msg == "" {
		return false
	}
	lower := strings.ToLower(msg)
	if strings.Contains(lower, "rate-limit") || strings.Contains(lower, "rate_limit") || strings.Contains(lower, "ratelimit") {
		return true
	}
	if strings.Contains(lower, "too many") {
		return true
	}
	if strings.Contains(lower, "budget exhausted") || strings.Contains(lower, "quota exceeded") {
		return true
	}
	if strings.Contains(lower, "banned") || strings.Contains(lower, "web of trust") {
		return true
	}
	if strings.HasPrefix(lower, "blocked: rate") || strings.HasPrefix(lower, "blocked: slow") || strings.HasPrefix(lower, "blocked: too many") {
		return true
	}
	return false
}



