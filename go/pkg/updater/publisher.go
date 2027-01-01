package updater

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/sha3"
	"crypto/tls"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"nostr_bbs/pkg/crypto"
	"nostr_bbs/pkg/models"
)

// MaintainerKeyFile stores a serialized maintainer keypair.
type MaintainerKeyFile struct {
	KeyID         string `json:"key_id"`
	Name          string `json:"name"`
	SeedHex       string `json:"seed_hex"`
	Ed25519PubHex string `json:"ed25519_pub_hex"`
	MLDSAPubHex   string `json:"mldsa_pub_hex"`
}

// SaveMaintainerKeyFile writes a maintainer keypair to disk with 0600 permissions.
func SaveMaintainerKeyFile(filePath, keyID, name string, priv *crypto.HybridPrivateKey) error {
	if priv == nil {
		return errors.New("nil private key")
	}
	seedHex := priv.SeedHex()
	if seedHex == "" {
		return errors.New("private key has no exportable seed")
	}
	pub := priv.Public()
	if pub == nil {
		return errors.New("failed to get public key")
	}

	kf := MaintainerKeyFile{
		KeyID:         keyID,
		Name:          name,
		SeedHex:       seedHex,
		Ed25519PubHex: pub.Ed25519Hex(),
		MLDSAPubHex:   pub.MLDSAHex(),
	}

	data, err := json.MarshalIndent(kf, "", "  ")
	if err != nil {
		return err
	}

	if err := os.MkdirAll(filepath.Dir(filePath), 0700); err != nil {
		return err
	}
	return os.WriteFile(filePath, data, 0600)
}

// LoadMaintainerKeyFile reads a maintainer keypair from disk and recreates the HybridPrivateKey.
func LoadMaintainerKeyFile(filePath string) (*crypto.HybridPrivateKey, string, error) {
	data, err := os.ReadFile(filePath)
	if err != nil {
		return nil, "", fmt.Errorf("failed to read key file %s: %w", filePath, err)
	}

	var kf MaintainerKeyFile
	if err := json.Unmarshal(data, &kf); err != nil {
		return nil, "", fmt.Errorf("failed to parse key file %s: %w", filePath, err)
	}

	seed, err := hex.DecodeString(kf.SeedHex)
	if err != nil {
		return nil, "", fmt.Errorf("invalid seed hex in %s: %w", filePath, err)
	}

	priv, pub, err := crypto.NewHybridKeyPairFromSeed(seed)
	if err != nil {
		return nil, "", fmt.Errorf("failed to derive hybrid key from seed in %s: %w", filePath, err)
	}

	// Verify public keys match if present in file
	if kf.Ed25519PubHex != "" && pub.Ed25519Hex() != kf.Ed25519PubHex {
		return nil, "", fmt.Errorf("ed25519 public key mismatch in %s", filePath)
	}
	if kf.MLDSAPubHex != "" && pub.MLDSAHex() != kf.MLDSAPubHex {
		return nil, "", fmt.Errorf("mldsa65 public key mismatch in %s", filePath)
	}

	return priv, kf.KeyID, nil
}

// BuildArtifactDescriptor reads an artifact file, computes its SHA-256 and SHA3-512 digests,
// and packages it into an ArtifactDescriptor.
func BuildArtifactDescriptor(platform, filePath string, mirrorURLs []string) (*ArtifactDescriptor, []byte, error) {
	return BuildArtifactDescriptorWithOptions(platform, filePath, mirrorURLs, false)
}

// BuildArtifactDescriptorWithOptions reads an artifact file, computes digests over the uncompressed payload,
// and optionally gzip-compresses the chunk payload if it shrinks the size by more than 10%.
func BuildArtifactDescriptorWithOptions(platform, filePath string, mirrorURLs []string, compress bool) (*ArtifactDescriptor, []byte, error) {
	rawData, err := os.ReadFile(filePath)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to read artifact %s: %w", filePath, err)
	}

	h256 := sha256.Sum256(rawData)
	sha256Hex := hex.EncodeToString(h256[:])

	h512 := sha3.Sum512(rawData)
	sha3_512Hex := hex.EncodeToString(h512[:])

	payload := rawData
	gzipped := false
	var compressedSize int64

	if compress && len(rawData) > 0 {
		var gzBuf bytes.Buffer
		gw, gzErr := gzip.NewWriterLevel(&gzBuf, gzip.DefaultCompression)
		if gzErr == nil {
			if _, wErr := gw.Write(rawData); wErr == nil && gw.Close() == nil {
				if gzBuf.Len() < (len(rawData)*9)/10 {
					payload = gzBuf.Bytes()
					gzipped = true
					compressedSize = int64(len(payload))
				}
			} else {
				_ = gw.Close()
			}
		}
	}

	desc := &ArtifactDescriptor{
		Platform:        strings.ToLower(platform),
		FileName:        filepath.Base(filePath),
		Size:            int64(len(rawData)),
		SHA256:          sha256Hex,
		SHA3_512:        sha3_512Hex,
		GzipCompressed:  gzipped,
		CompressedSize:  compressedSize,
		URLs:            mirrorURLs,
		NostrChunkSize:  DefaultChunkSize,
		NostrChunkCount: (len(payload) + DefaultChunkSize - 1) / DefaultChunkSize,
	}

	return desc, payload, nil
}

// BuildSignedNostrEvent builds and signs a standard NIP-01 models.Event using a 32-byte Schnorr private key.
func BuildSignedNostrEvent(kind int, content string, tags [][]string, schnorrPrivKey []byte) (*models.Event, error) {
	if len(schnorrPrivKey) != 32 {
		return nil, errors.New("schnorr private key must be 32 bytes")
	}

	pubBytes, err := crypto.PubKeyGen(schnorrPrivKey)
	if err != nil {
		return nil, fmt.Errorf("failed to generate pubkey: %w", err)
	}
	pubHex := hex.EncodeToString(pubBytes)

	ev := &models.Event{
		PubKey:    pubHex,
		CreatedAt: time.Now().Unix(),
		Kind:      kind,
		Tags:      tags,
		Content:   content,
	}

	ev.ID = ev.ComputeID()
	idBytes, err := hex.DecodeString(ev.ID)
	if err != nil {
		return nil, err
	}

	sigBytes, err := crypto.SchnorrSign(idBytes, schnorrPrivKey, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to sign event: %w", err)
	}
	ev.Sig = hex.EncodeToString(sigBytes)

	return ev, nil
}

// SimpleRelayClient provides lightweight WebSocket publish capability for release events.
type SimpleRelayClient struct {
	URL      string
	conn     net.Conn
	br       *bufio.Reader
	mu       sync.Mutex
	viaProxy bool
}

// resolveSOCKS5ProxyAddr returns a configured SOCKS5 proxy host:port from the environment,
// or "" if direct dialing should be used. Supported env vars (in priority order):
// NOSTR_SOCKS5_PROXY, SOCKS5_PROXY, ALL_PROXY, all_proxy.
func resolveSOCKS5ProxyAddr() string {
	for _, key := range []string{"NOSTR_SOCKS5_PROXY", "SOCKS5_PROXY", "ALL_PROXY", "all_proxy"} {
		val := strings.TrimSpace(os.Getenv(key))
		if val == "" {
			continue
		}
		if strings.Contains(val, "://") {
			u, err := url.Parse(val)
			if err != nil {
				// Return raw trimmed value so dialViaSOCKS5 fails closed instead of falling back to clearnet.
				return val
			}
			scheme := strings.ToLower(u.Scheme)
			if scheme != "socks5" && scheme != "socks5h" {
				// Non-SOCKS5 proxy scheme configured explicitly — still fail closed rather than bypassing.
				return val
			}
			return u.Host
		}
		return val
	}
	return ""
}

// dialViaSOCKS5 establishes a TCP tunnel through an RFC 1928 SOCKS5 proxy using ATYP=0x03
// (DOMAINNAME) so DNS resolution is performed remotely by the proxy (zero local DNS leak).
// Fails closed on any error; never falls back to direct clearnet connections.
func dialViaSOCKS5(ctx context.Context, proxyAddr, targetAddr string, timeout time.Duration) (net.Conn, error) {
	targetHost, targetPortStr, err := net.SplitHostPort(targetAddr)
	if err != nil {
		return nil, fmt.Errorf("socks5 invalid target %q: %w", targetAddr, err)
	}
	portNum, err := strconv.Atoi(targetPortStr)
	if err != nil || portNum < 1 || portNum > 65535 {
		return nil, fmt.Errorf("socks5 invalid target port %q", targetPortStr)
	}
	if len(targetHost) == 0 || len(targetHost) > 255 {
		return nil, fmt.Errorf("socks5 target host length invalid: %d", len(targetHost))
	}

	d := net.Dialer{Timeout: timeout}
	conn, err := d.DialContext(ctx, "tcp", proxyAddr)
	if err != nil {
		return nil, fmt.Errorf("socks5 proxy dial %s failed: %w", proxyAddr, err)
	}

	deadline := time.Now().Add(timeout)
	if ctxDeadline, ok := ctx.Deadline(); ok && ctxDeadline.Before(deadline) {
		deadline = ctxDeadline
	}
	_ = conn.SetDeadline(deadline)

	// 1. Greeting: VER=0x05, NMETHODS=1, METHOD=0x00 (No Authentication)
	if _, err := conn.Write([]byte{0x05, 0x01, 0x00}); err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("socks5 greeting write failed: %w", err)
	}
	var authResp [2]byte
	if _, err := io.ReadFull(conn, authResp[:]); err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("socks5 greeting read failed: %w", err)
	}
	if authResp[0] != 0x05 || authResp[1] != 0x00 {
		_ = conn.Close()
		return nil, fmt.Errorf("socks5 authentication rejected: ver=0x%02x method=0x%02x", authResp[0], authResp[1])
	}

	// 2. CONNECT request: VER=0x05, CMD=0x01 (CONNECT), RSV=0x00, ATYP=0x03 (DOMAINNAME)
	req := make([]byte, 0, 7+len(targetHost))
	req = append(req, 0x05, 0x01, 0x00, 0x03, byte(len(targetHost)))
	req = append(req, targetHost...)
	req = append(req, byte(portNum>>8), byte(portNum&0xff))
	if _, err := conn.Write(req); err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("socks5 connect write failed: %w", err)
	}

	// 3. CONNECT reply: VER, REP, RSV, ATYP, BND.ADDR, BND.PORT
	var hdr [4]byte
	if _, err := io.ReadFull(conn, hdr[:]); err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("socks5 connect reply read failed: %w", err)
	}
	if hdr[0] != 0x05 || hdr[1] != 0x00 {
		_ = conn.Close()
		return nil, fmt.Errorf("socks5 connect to %s failed: reply code 0x%02x", targetAddr, hdr[1])
	}

	var drainLen int
	switch hdr[3] {
	case 0x01: // IPv4 + 2-byte port
		drainLen = 4 + 2
	case 0x04: // IPv6 + 2-byte port
		drainLen = 16 + 2
	case 0x03: // DOMAINNAME: 1-byte length + domain + 2-byte port
		var lenBuf [1]byte
		if _, err := io.ReadFull(conn, lenBuf[:]); err != nil {
			_ = conn.Close()
			return nil, fmt.Errorf("socks5 bind domain length read failed: %w", err)
		}
		drainLen = int(lenBuf[0]) + 2
	default:
		_ = conn.Close()
		return nil, fmt.Errorf("socks5 unsupported bind atyp 0x%02x", hdr[3])
	}
	if _, err := io.CopyN(io.Discard, conn, int64(drainLen)); err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("socks5 bind addr drain failed: %w", err)
	}

	_ = conn.SetDeadline(time.Time{})
	return conn, nil
}

// DialRelay connects to a Nostr relay via ws:// or wss://.
// When a SOCKS5 proxy is configured via NOSTR_SOCKS5_PROXY / SOCKS5_PROXY / ALL_PROXY,
// all relay connections are routed strictly through SOCKS5 with remote DNS resolution (fail-closed).
func DialRelay(ctx context.Context, relayURL string) (*SimpleRelayClient, error) {
	u, err := url.Parse(relayURL)
	if err != nil {
		return nil, err
	}

	host := u.Host
	if !strings.Contains(host, ":") {
		if u.Scheme == "wss" {
			host += ":443"
		} else {
			host += ":80"
		}
	}

	proxyAddr := resolveSOCKS5ProxyAddr()
	viaProxy := proxyAddr != ""
	handshakeTimeout := 10 * time.Second
	var netConn net.Conn
	if viaProxy {
		handshakeTimeout = 20 * time.Second
		netConn, err = dialViaSOCKS5(ctx, proxyAddr, host, 25*time.Second)
	} else {
		d := net.Dialer{Timeout: 10 * time.Second}
		netConn, err = d.DialContext(ctx, "tcp", host)
	}
	if err != nil {
		return nil, err
	}

	var rawConn net.Conn = netConn
	if u.Scheme == "wss" {
		tlsConn := tls.Client(netConn, &tls.Config{
			ServerName: u.Hostname(),
		})
		_ = tlsConn.SetDeadline(time.Now().Add(handshakeTimeout))
		if err := tlsConn.Handshake(); err != nil {
			_ = tlsConn.Close()
			return nil, fmt.Errorf("TLS handshake failed: %w", err)
		}
		rawConn = tlsConn
	}

	// WebSocket handshake
	keyBytes := make([]byte, 16)
	_, _ = rand.Read(keyBytes)
	secKey := base64.StdEncoding.EncodeToString(keyBytes)

	path := u.Path
	if path == "" {
		path = "/"
	}
	if u.RawQuery != "" {
		path += "?" + u.RawQuery
	}

	req := fmt.Sprintf(
		"GET %s HTTP/1.1\r\n"+
			"Host: %s\r\n"+
			"User-Agent: nostr_golded_release_tool/1.0\r\n"+
			"Upgrade: websocket\r\n"+
			"Connection: Upgrade\r\n"+
			"Sec-WebSocket-Key: %s\r\n"+
			"Sec-WebSocket-Version: 13\r\n\r\n",
		path, u.Host, secKey,
	)

	_ = rawConn.SetDeadline(time.Now().Add(handshakeTimeout))
	if _, err := rawConn.Write([]byte(req)); err != nil {
		_ = rawConn.Close()
		return nil, err
	}

	br := bufio.NewReader(rawConn)
	statusLine, err := br.ReadString('\n')
	if err != nil || !strings.Contains(statusLine, "101") {
		_ = rawConn.Close()
		return nil, fmt.Errorf("websocket handshake failed: %s", strings.TrimSpace(statusLine))
	}

	// Drain response headers
	for {
		line, err := br.ReadString('\n')
		if err != nil || strings.TrimSpace(line) == "" {
			break
		}
	}
	_ = rawConn.SetDeadline(time.Time{})

	return &SimpleRelayClient{
		URL:      relayURL,
		conn:     rawConn,
		br:       br,
		viaProxy: viaProxy,
	}, nil
}

// Publish sends an EVENT message to the relay and waits for an explicit NIP-20 OK confirmation.
func (rc *SimpleRelayClient) Publish(ctx context.Context, ev *models.Event) (bool, string, error) {
	rc.mu.Lock()
	defer rc.mu.Unlock()

	if rc.conn == nil {
		return false, "", errors.New("connection closed")
	}

	payload, err := json.Marshal([]interface{}{"EVENT", ev})
	if err != nil {
		return false, "", err
	}

	writeTimeout := 8 * time.Second
	readTimeout := 5 * time.Second
	if rc.viaProxy {
		writeTimeout = 20 * time.Second
		readTimeout = 15 * time.Second
	}

	_ = rc.conn.SetWriteDeadline(time.Now().Add(writeTimeout))
	if err := rc.writeTextFrame(string(payload)); err != nil {
		return false, "", err
	}
	_ = rc.conn.SetWriteDeadline(time.Time{})

	// Wait for explicit OK response
	deadline := time.Now().Add(readTimeout)
	_ = rc.conn.SetReadDeadline(deadline)
	defer func() { _ = rc.conn.SetReadDeadline(time.Time{}) }()

	var lastNotice string
	for {
		if ctx.Err() != nil {
			return false, "", ctx.Err()
		}
		op, rawPayload, err := rc.readFrame()
		if err != nil {
			if lastNotice != "" {
				return false, lastNotice, fmt.Errorf("no OK received (%s): %w", lastNotice, err)
			}
			return false, "", fmt.Errorf("no OK received: %w", err)
		}

		if op == 0x9 { // Ping -> Pong
			_ = rc.writeControlFrame(0xA, rawPayload)
			continue
		}
		if op == 0xA { // Pong
			continue
		}
		if op == 0x8 { // Close
			return false, "connection closed by relay", errors.New("websocket close frame")
		}

		var raw []json.RawMessage
		if err := json.Unmarshal(rawPayload, &raw); err == nil && len(raw) >= 2 {
			var cmd string
			_ = json.Unmarshal(raw[0], &cmd)
			switch cmd {
			case "OK":
				if len(raw) >= 3 {
					var eventID string
					var accepted bool
					_ = json.Unmarshal(raw[1], &eventID)
					_ = json.Unmarshal(raw[2], &accepted)
					var reason string
					if len(raw) >= 4 {
						_ = json.Unmarshal(raw[3], &reason)
					}
					if eventID == ev.ID {
						return accepted, reason, nil
					}
				}
			case "NOTICE":
				var notice string
				_ = json.Unmarshal(raw[1], &notice)
				lastNotice = notice
			}
		}
	}
}

// PublishBatch sends multiple EVENT messages over an open connection and collects NIP-20 OK results keyed by event ID.
func (rc *SimpleRelayClient) PublishBatch(ctx context.Context, events []*models.Event) (accepted map[string]bool, rejectedReasons map[string]string, err error) {
	rc.mu.Lock()
	defer rc.mu.Unlock()

	accepted = make(map[string]bool, len(events))
	rejectedReasons = make(map[string]string)
	if rc.conn == nil {
		return accepted, rejectedReasons, errors.New("connection closed")
	}
	if len(events) == 0 {
		return accepted, rejectedReasons, nil
	}

	pending := make(map[string]bool, len(events))
	writeTimeout := 15 * time.Second
	if rc.viaProxy {
		writeTimeout = 35 * time.Second
	}
	_ = rc.conn.SetWriteDeadline(time.Now().Add(writeTimeout))
	for _, ev := range events {
		if ev == nil {
			continue
		}
		payload, mErr := json.Marshal([]interface{}{"EVENT", ev})
		if mErr != nil {
			continue
		}
		if wErr := rc.writeTextFrame(string(payload)); wErr != nil {
			_ = rc.conn.SetWriteDeadline(time.Time{})
			return accepted, rejectedReasons, wErr
		}
		pending[ev.ID] = true
	}
	_ = rc.conn.SetWriteDeadline(time.Time{})

	waitDur := 6*time.Second + time.Duration(len(events))*250*time.Millisecond
	maxWait := 20 * time.Second
	if rc.viaProxy {
		waitDur = 14*time.Second + time.Duration(len(events))*600*time.Millisecond
		maxWait = 45 * time.Second
	}
	if waitDur > maxWait {
		waitDur = maxWait
	}
	deadline := time.Now().Add(waitDur)
	defer func() { _ = rc.conn.SetReadDeadline(time.Time{}) }()

	for len(pending) > 0 {
		if ctx.Err() != nil {
			return accepted, rejectedReasons, ctx.Err()
		}
		if time.Now().After(deadline) {
			return accepted, rejectedReasons, fmt.Errorf("timeout waiting for %d/%d OK confirmations", len(pending), len(events))
		}
		_ = rc.conn.SetReadDeadline(deadline)
		op, rawPayload, rErr := rc.readFrame()
		if rErr != nil {
			return accepted, rejectedReasons, rErr
		}
		if op == 0x9 {
			_ = rc.writeControlFrame(0xA, rawPayload)
			continue
		}
		if op == 0xA {
			continue
		}
		if op == 0x8 {
			return accepted, rejectedReasons, errors.New("websocket closed by relay")
		}

		var raw []json.RawMessage
		if json.Unmarshal(rawPayload, &raw) == nil && len(raw) >= 3 {
			var cmd string
			_ = json.Unmarshal(raw[0], &cmd)
			if cmd == "OK" {
				var eventID string
				var okVal bool
				_ = json.Unmarshal(raw[1], &eventID)
				_ = json.Unmarshal(raw[2], &okVal)
				var reason string
				if len(raw) >= 4 {
					_ = json.Unmarshal(raw[3], &reason)
				}
				if pending[eventID] {
					delete(pending, eventID)
					if okVal {
						accepted[eventID] = true
					} else {
						rejectedReasons[eventID] = reason
					}
				}
			}
		}
	}

	return accepted, rejectedReasons, nil
}

func (rc *SimpleRelayClient) writeTextFrame(text string) error {
	return rc.writeWSFrame(0x81, []byte(text))
}

func (rc *SimpleRelayClient) writeControlFrame(opcode byte, payload []byte) error {
	if len(payload) > 125 {
		payload = payload[:125]
	}
	return rc.writeWSFrame(0x80|opcode, payload)
}

func (rc *SimpleRelayClient) writeWSFrame(firstByte byte, payload []byte) error {
	var header []byte
	header = append(header, firstByte)

	length := len(payload)
	if length < 126 {
		header = append(header, byte(length|0x80))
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
	total := 0
	for total < len(frame) {
		n, err := rc.conn.Write(frame[total:])
		total += n
		if err != nil {
			return err
		}
	}
	return nil
}

func (rc *SimpleRelayClient) readFrame() (byte, []byte, error) {
	b0, err := rc.br.ReadByte()
	if err != nil {
		return 0, nil, err
	}
	b1, err := rc.br.ReadByte()
	if err != nil {
		return 0, nil, err
	}

	opcode := b0 & 0x0F
	isMasked := (b1 & 0x80) != 0
	var payloadLen int64 = int64(b1 & 0x7F)
	if payloadLen == 126 {
		lenBytes := make([]byte, 2)
		if _, err := io.ReadFull(rc.br, lenBytes); err != nil {
			return 0, nil, err
		}
		payloadLen = int64(binary.BigEndian.Uint16(lenBytes))
	} else if payloadLen == 127 {
		lenBytes := make([]byte, 8)
		if _, err := io.ReadFull(rc.br, lenBytes); err != nil {
			return 0, nil, err
		}
		payloadLen = int64(binary.BigEndian.Uint64(lenBytes))
	}

	var mask []byte
	if isMasked {
		mask = make([]byte, 4)
		if _, err := io.ReadFull(rc.br, mask); err != nil {
			return 0, nil, err
		}
	}

	payload := make([]byte, payloadLen)
	if _, err := io.ReadFull(rc.br, payload); err != nil {
		return 0, nil, err
	}

	if isMasked {
		for i := int64(0); i < payloadLen; i++ {
			payload[i] ^= mask[i%4]
		}
	}

	return opcode, payload, nil
}

// Close closes the relay connection.
func (rc *SimpleRelayClient) Close() {
	if rc != nil && rc.conn != nil {
		_ = rc.conn.Close()
		rc.conn = nil
	}
}

// RelayPublisherPool maintains persistent WebSocket connections across multiple Nostr relays
// so multi-hundred-chunk releases can be published reliably without re-handshaking on every chunk.
type RelayPublisherPool struct {
	urls        []string
	mu          sync.Mutex
	conns       map[string]*SimpleRelayClient
	failStreaks map[string]int
	disabled    map[string]string
}

// NewRelayPublisherPool creates a persistent relay publisher pool for the given relay URLs.
func NewRelayPublisherPool(relayURLs []string) *RelayPublisherPool {
	seen := make(map[string]bool)
	var clean []string
	for _, u := range relayURLs {
		u = strings.TrimSpace(u)
		if u != "" && !seen[u] {
			seen[u] = true
			clean = append(clean, u)
		}
	}
	return &RelayPublisherPool{
		urls:        clean,
		conns:       make(map[string]*SimpleRelayClient),
		failStreaks: make(map[string]int),
		disabled:    make(map[string]string),
	}
}

// Connect dials all relays in the pool concurrently.
func (p *RelayPublisherPool) Connect(ctx context.Context) map[string]error {
	errs := make(map[string]error)
	var wg sync.WaitGroup
	var mu sync.Mutex

	for _, u := range p.urls {
		wg.Add(1)
		go func(relayURL string) {
			defer wg.Done()
			cli, err := DialRelay(ctx, relayURL)
			mu.Lock()
			if err != nil {
				errs[relayURL] = err
			} else {
				p.mu.Lock()
				if old := p.conns[relayURL]; old != nil {
					old.Close()
				}
				p.conns[relayURL] = cli
				p.mu.Unlock()
			}
			mu.Unlock()
		}(u)
	}
	wg.Wait()
	return errs
}

// Close closes all open relay connections in the pool.
func (p *RelayPublisherPool) Close() {
	p.mu.Lock()
	defer p.mu.Unlock()
	for u, c := range p.conns {
		if c != nil {
			c.Close()
		}
		delete(p.conns, u)
	}
}

func (p *RelayPublisherPool) getOrDial(ctx context.Context, relayURL string) (*SimpleRelayClient, error) {
	p.mu.Lock()
	c := p.conns[relayURL]
	p.mu.Unlock()
	if c != nil && c.conn != nil {
		return c, nil
	}
	cli, err := DialRelay(ctx, relayURL)
	if err != nil {
		return nil, err
	}
	p.mu.Lock()
	if old := p.conns[relayURL]; old != nil {
		old.Close()
	}
	p.conns[relayURL] = cli
	p.mu.Unlock()
	return cli, nil
}

func (p *RelayPublisherPool) reconnect(ctx context.Context, relayURL string) (*SimpleRelayClient, error) {
	p.mu.Lock()
	if old := p.conns[relayURL]; old != nil {
		old.Close()
		delete(p.conns, relayURL)
	}
	p.mu.Unlock()
	return p.getOrDial(ctx, relayURL)
}

// VerifyEventStored queries the relay via REQ and checks whether ev is actually persisted and readable back.
// This catches "black-hole" relays (such as relay.snort.social for Kind 30100) that return OK=true without storing events.
func (rc *SimpleRelayClient) VerifyEventStored(ctx context.Context, ev *models.Event) (bool, error) {
	if rc == nil || rc.conn == nil || ev == nil {
		return false, errors.New("not connected")
	}
	subID := fmt.Sprintf("vfy_%s", ev.ID[:min(8, len(ev.ID))])
	filter := map[string]interface{}{
		"kinds":   []int{ev.Kind},
		"authors": []string{ev.PubKey},
		"limit":   5,
	}
	var dTag string
	for _, t := range ev.Tags {
		if len(t) >= 2 && t[0] == "d" {
			dTag = t[1]
			break
		}
	}
	if dTag != "" {
		filter["#d"] = []string{dTag}
	} else {
		filter["ids"] = []string{ev.ID}
	}

	reqPayload, err := json.Marshal([]interface{}{"REQ", subID, filter})
	if err != nil {
		return false, err
	}
	writeTimeout := 8 * time.Second
	readTimeout := 8 * time.Second
	if rc.viaProxy {
		writeTimeout = 15 * time.Second
		readTimeout = 20 * time.Second
	}
	_ = rc.conn.SetWriteDeadline(time.Now().Add(writeTimeout))
	if err := rc.writeTextFrame(string(reqPayload)); err != nil {
		_ = rc.conn.SetWriteDeadline(time.Time{})
		return false, err
	}
	_ = rc.conn.SetWriteDeadline(time.Time{})

	defer func() {
		if rc.conn != nil {
			closePayload, _ := json.Marshal([]interface{}{"CLOSE", subID})
			_ = rc.conn.SetWriteDeadline(time.Now().Add(2 * time.Second))
			_ = rc.writeTextFrame(string(closePayload))
			_ = rc.conn.SetWriteDeadline(time.Time{})
			_ = rc.conn.SetReadDeadline(time.Time{})
		}
	}()

	deadline := time.Now().Add(readTimeout)
	found := false
	for {
		if ctx.Err() != nil {
			return found, ctx.Err()
		}
		if time.Now().After(deadline) {
			return found, fmt.Errorf("timeout verifying event %s", ev.ID[:min(8, len(ev.ID))])
		}
		_ = rc.conn.SetReadDeadline(deadline)
		op, rawPayload, rErr := rc.readFrame()
		if rErr != nil {
			return found, rErr
		}
		if op == 0x9 {
			_ = rc.writeControlFrame(0xA, rawPayload)
			continue
		}
		if op == 0xA {
			continue
		}
		if op == 0x8 {
			return found, errors.New("websocket closed by relay")
		}

		var raw []json.RawMessage
		if json.Unmarshal(rawPayload, &raw) != nil || len(raw) < 2 {
			continue
		}
		var cmd, gotSub string
		_ = json.Unmarshal(raw[0], &cmd)
		_ = json.Unmarshal(raw[1], &gotSub)
		if gotSub != subID {
			continue
		}
		if cmd == "EVENT" && len(raw) >= 3 {
			var gotEv struct {
				ID string `json:"id"`
			}
			if json.Unmarshal(raw[2], &gotEv) == nil && gotEv.ID == ev.ID {
				found = true
			}
		} else if cmd == "EOSE" || cmd == "CLOSED" {
			return found, nil
		}
	}
}

func isRateLimitedReason(reason string) bool {
	low := strings.ToLower(reason)
	return strings.Contains(low, "rate-limit") ||
		strings.Contains(low, "rate limit") ||
		strings.Contains(low, "slow down") ||
		strings.Contains(low, "too many") ||
		strings.Contains(low, "throttle")
}

// PublishEvent publishes a single event to all relays in the pool using persistent connections
// (with reconnect retry on socket drop and backoff retry on transient rate-limiting).
func (p *RelayPublisherPool) PublishEvent(ctx context.Context, ev *models.Event) map[string]string {
	results := make(map[string]string, len(p.urls))
	var wg sync.WaitGroup
	var mu sync.Mutex

	for _, u := range p.urls {
		wg.Add(1)
		go func(relayURL string) {
			defer wg.Done()
			cli, err := p.getOrDial(ctx, relayURL)
			if err != nil {
				mu.Lock()
				results[relayURL] = fmt.Sprintf("dial error: %v", err)
				mu.Unlock()
				return
			}
			ok, reason, pErr := cli.Publish(ctx, ev)
			if pErr != nil {
				// Retry once with fresh connection in case relay closed idle socket
				if cli2, dErr := p.reconnect(ctx, relayURL); dErr == nil {
					cli = cli2
					ok, reason, pErr = cli.Publish(ctx, ev)
				}
			}
			// If rejected due to rate-limiting right after chunk uploads, wait and retry up to 2 times.
			for attempt := 0; pErr == nil && !ok && isRateLimitedReason(reason) && attempt < 2; attempt++ {
				wait := time.Duration(3*(attempt+1)) * time.Second
				select {
				case <-ctx.Done():
					pErr = ctx.Err()
				case <-time.After(wait):
					ok, reason, pErr = cli.Publish(ctx, ev)
				}
			}

			mu.Lock()
			if pErr != nil {
				results[relayURL] = fmt.Sprintf("publish error: %v", pErr)
			} else if ok {
				results[relayURL] = "OK: " + reason
			} else {
				results[relayURL] = "REJECTED: " + reason
			}
			mu.Unlock()
		}(u)
	}
	wg.Wait()
	return results
}

// VerifyEventStoredOnAny checks which relays among candidateURLs actually return ev on a REQ read-back.
func (p *RelayPublisherPool) VerifyEventStoredOnAny(ctx context.Context, ev *models.Event, candidateURLs []string) []string {
	var storedOn []string
	var wg sync.WaitGroup
	var mu sync.Mutex

	for _, u := range candidateURLs {
		wg.Add(1)
		go func(relayURL string) {
			defer wg.Done()
			cli, err := p.getOrDial(ctx, relayURL)
			if err != nil {
				return
			}
			ok, vErr := cli.VerifyEventStored(ctx, ev)
			if vErr != nil {
				if cli2, dErr := p.reconnect(ctx, relayURL); dErr == nil {
					ok, _ = cli2.VerifyEventStored(ctx, ev)
				}
			}
			if ok {
				mu.Lock()
				storedOn = append(storedOn, relayURL)
				mu.Unlock()
			}
		}(u)
	}
	wg.Wait()
	return storedOn
}

// PublishChunkEvents uploads chunk events in pipelined batches over persistent relay connections,
// tracking per-relay OK confirmations, backing off on rate-limits instead of dropping relays,
// and probing chunk 0 via read-back to disqualify black-hole relays that return OK without storing.
func (p *RelayPublisherPool) PublishChunkEvents(
	ctx context.Context,
	events []*models.Event,
	batchSize int,
	pacing time.Duration,
	onProgress func(done, total, activeRelays int),
) (relayAcceptedCounts map[string]int, unconfirmedIndices []int) {
	relayAcceptedCounts = make(map[string]int, len(p.urls))
	if len(events) == 0 {
		return relayAcceptedCounts, nil
	}
	if batchSize <= 0 {
		batchSize = 6
	}

	chunkAckCount := make([]int, len(events))
	evIdxByID := make(map[string]int, len(events))
	for i, ev := range events {
		if ev != nil {
			evIdxByID[ev.ID] = i
		}
	}

	// Reset chunk streak tracking
	p.mu.Lock()
	p.failStreaks = make(map[string]int, len(p.urls))
	p.disabled = make(map[string]string, len(p.urls))
	p.mu.Unlock()

	rateBackoff := make(map[string]time.Duration, len(p.urls))
	var rateMu sync.Mutex

	for start := 0; start < len(events); start += batchSize {
		if ctx.Err() != nil {
			break
		}
		end := start + batchSize
		if end > len(events) {
			end = len(events)
		}
		batch := events[start:end]

		var activeURLs []string
		p.mu.Lock()
		for _, u := range p.urls {
			if _, off := p.disabled[u]; !off {
				activeURLs = append(activeURLs, u)
			}
		}
		p.mu.Unlock()

		if len(activeURLs) == 0 {
			break
		}

		// Track per-relay accepted event IDs for the first batch so we can undo fake ACKs from black-hole relays.
		firstBatchAccepted := make(map[string][]string)

		var wg sync.WaitGroup
		var resMu sync.Mutex
		for _, u := range activeURLs {
			wg.Add(1)
			go func(relayURL string) {
				defer wg.Done()
				cli, err := p.getOrDial(ctx, relayURL)
				if err != nil {
					p.mu.Lock()
					p.failStreaks[relayURL]++
					if p.failStreaks[relayURL] >= 2 {
						p.disabled[relayURL] = err.Error()
					}
					p.mu.Unlock()
					return
				}

				pendingBatch := batch
				totalAcc := make(map[string]bool, len(batch))
				var lastRej map[string]string
				var lastErr error

				for attempt := 0; attempt <= 1 && len(pendingBatch) > 0; attempt++ {
					acc, rej, bErr := cli.PublishBatch(ctx, pendingBatch)
					if bErr != nil && len(acc) == 0 {
						if cli2, dErr := p.reconnect(ctx, relayURL); dErr == nil {
							cli = cli2
							acc, rej, bErr = cli.PublishBatch(ctx, pendingBatch)
						}
					}
					for eid := range acc {
						totalAcc[eid] = true
					}
					lastRej = rej
					lastErr = bErr

					// Collect any rate-limited events from this batch for backoff retry
					var rateLimited []*models.Event
					for _, ev := range pendingBatch {
						if ev == nil || totalAcc[ev.ID] {
							continue
						}
						if reason, wasRej := rej[ev.ID]; wasRej && isRateLimitedReason(reason) {
							rateLimited = append(rateLimited, ev)
						}
					}
					if len(rateLimited) == 0 {
						break
					}

					rateMu.Lock()
					wait := rateBackoff[relayURL]
					if wait < 2*time.Second {
						wait = 2 * time.Second
					} else {
						wait *= 2
						if wait > 3*time.Second {
							wait = 3 * time.Second
						}
					}
					rateBackoff[relayURL] = wait
					rateMu.Unlock()

					select {
					case <-ctx.Done():
						lastErr = ctx.Err()
						pendingBatch = nil
					case <-time.After(wait):
						pendingBatch = rateLimited
					}
				}

				if len(totalAcc) == len(batch) {
					rateMu.Lock()
					if cur := rateBackoff[relayURL]; cur > 2*time.Second {
						rateBackoff[relayURL] = cur / 2
					}
					rateMu.Unlock()
				}

				resMu.Lock()
				for eid := range totalAcc {
					if idx, ok := evIdxByID[eid]; ok {
						chunkAckCount[idx]++
						relayAcceptedCounts[relayURL]++
						if start == 0 {
							firstBatchAccepted[relayURL] = append(firstBatchAccepted[relayURL], eid)
						}
					}
				}
				resMu.Unlock()

				p.mu.Lock()
				if len(totalAcc) > 0 {
					p.failStreaks[relayURL] = 0
				} else {
					p.failStreaks[relayURL]++
					if p.failStreaks[relayURL] >= 2 {
						reason := "no OKs received"
						if lastErr != nil {
							reason = lastErr.Error()
						} else if len(lastRej) > 0 {
							for _, r := range lastRej {
								reason = "rejected: " + r
								break
							}
						}
						p.disabled[relayURL] = reason
					}
				}
				p.mu.Unlock()
			}(u)
		}
		wg.Wait()

		// After the very first batch, verify chunk 0 can actually be read back from every relay that ACKed it.
		// Relays that return OK=true without storing Kind 30100 are disqualified immediately and their fake ACKs revoked.
		if start == 0 && len(firstBatchAccepted) > 0 && events[0] != nil {
			select {
			case <-ctx.Done():
			case <-time.After(250 * time.Millisecond):
			}
			var vwg sync.WaitGroup
			for rURL, accIDs := range firstBatchAccepted {
				vwg.Add(1)
				go func(relayURL string, acceptedIDs []string) {
					defer vwg.Done()
					cli, err := p.getOrDial(ctx, relayURL)
					if err != nil {
						return
					}
					stored, vErr := cli.VerifyEventStored(ctx, events[0])
					if vErr != nil {
						if cli2, dErr := p.reconnect(ctx, relayURL); dErr == nil {
							stored, vErr = cli2.VerifyEventStored(ctx, events[0])
						}
					}
					if vErr == nil && !stored {
						p.mu.Lock()
						p.disabled[relayURL] = "black-hole: returned OK on chunk 0 but event not readable back"
						p.mu.Unlock()
						resMu.Lock()
						for _, eid := range acceptedIDs {
							if idx, ok := evIdxByID[eid]; ok && chunkAckCount[idx] > 0 {
								chunkAckCount[idx]--
							}
						}
						delete(relayAcceptedCounts, relayURL)
						resMu.Unlock()
					}
				}(rURL, accIDs)
			}
			vwg.Wait()
		}

		if onProgress != nil {
			p.mu.Lock()
			activeCnt := len(p.urls) - len(p.disabled)
			p.mu.Unlock()
			onProgress(end, len(events), activeCnt)
		}

		if pacing > 0 && end < len(events) {
			select {
			case <-ctx.Done():
			case <-time.After(pacing):
			}
		}
	}

	for i, cnt := range chunkAckCount {
		if cnt == 0 {
			unconfirmedIndices = append(unconfirmedIndices, i)
		}
	}
	return relayAcceptedCounts, unconfirmedIndices
}

// DisabledRelays returns a copy of relays skipped during chunk publishing and their reasons.
func (p *RelayPublisherPool) DisabledRelays() map[string]string {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := make(map[string]string, len(p.disabled))
	for k, v := range p.disabled {
		out[k] = v
	}
	return out
}

// BroadcastEvent publishes an event to all provided relay URLs concurrently.
func BroadcastEvent(ctx context.Context, relayURLs []string, ev *models.Event) map[string]string {
	if len(relayURLs) == 0 {
		return map[string]string{}
	}
	pool := NewRelayPublisherPool(relayURLs)
	defer pool.Close()
	return pool.PublishEvent(ctx, ev)
}
