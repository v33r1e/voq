package updater

import (
	"bufio"
	"context"
	"encoding/binary"
	"io"
	"net"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestDialRelay_SOCKS5RemoteDNS(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen mock socks5: %v", err)
	}
	defer ln.Close()

	var capturedATYP byte
	var capturedHost string
	var capturedPort uint16
	done := make(chan error, 1)

	go func() {
		conn, aErr := ln.Accept()
		if aErr != nil {
			done <- aErr
			return
		}
		defer conn.Close()
		_ = conn.SetDeadline(time.Now().Add(5 * time.Second))

		// 1. Read SOCKS5 greeting
		var greet [3]byte
		if _, rErr := io.ReadFull(conn, greet[:]); rErr != nil {
			done <- rErr
			return
		}
		if greet[0] != 0x05 || greet[1] != 0x01 || greet[2] != 0x00 {
			done <- io.ErrUnexpectedEOF
			return
		}
		if _, wErr := conn.Write([]byte{0x05, 0x00}); wErr != nil {
			done <- wErr
			return
		}

		// 2. Read CONNECT request header
		var hdr [4]byte
		if _, rErr := io.ReadFull(conn, hdr[:]); rErr != nil {
			done <- rErr
			return
		}
		capturedATYP = hdr[3]
		if hdr[3] != 0x03 {
			done <- io.ErrUnexpectedEOF
			return
		}
		var hostLen [1]byte
		if _, rErr := io.ReadFull(conn, hostLen[:]); rErr != nil {
			done <- rErr
			return
		}
		hostBuf := make([]byte, hostLen[0])
		if _, rErr := io.ReadFull(conn, hostBuf); rErr != nil {
			done <- rErr
			return
		}
		capturedHost = string(hostBuf)
		var portBuf [2]byte
		if _, rErr := io.ReadFull(conn, portBuf[:]); rErr != nil {
			done <- rErr
			return
		}
		capturedPort = binary.BigEndian.Uint16(portBuf[:])

		// 3. Reply success (IPv4 0.0.0.0:0)
		if _, wErr := conn.Write([]byte{0x05, 0x00, 0x00, 0x01, 0, 0, 0, 0, 0, 0}); wErr != nil {
			done <- wErr
			return
		}

		// 4. Read WebSocket HTTP Upgrade request and respond with 101 Switching Protocols
		br := bufio.NewReader(conn)
		for {
			line, rErr := br.ReadString('\n')
			if rErr != nil {
				done <- rErr
				return
			}
			if strings.TrimSpace(line) == "" {
				break
			}
		}
		_, wErr := conn.Write([]byte("HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\n\r\n"))
		done <- wErr
	}()

	t.Setenv("NOSTR_SOCKS5_PROXY", "socks5h://"+ln.Addr().String())
	t.Setenv("SOCKS5_PROXY", "")
	t.Setenv("ALL_PROXY", "")
	t.Setenv("all_proxy", "")

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// Use RFC 2606 .invalid TLD so any accidental local DNS lookup would fail.
	cli, err := DialRelay(ctx, "ws://relay.nostr.invalid:8080/ws")
	if err != nil {
		t.Fatalf("DialRelay via SOCKS5 failed: %v", err)
	}
	defer cli.Close()

	if err := <-done; err != nil {
		t.Fatalf("mock SOCKS5 server error: %v", err)
	}
	if !cli.viaProxy {
		t.Fatalf("expected SimpleRelayClient.viaProxy=true")
	}
	if capturedATYP != 0x03 {
		t.Fatalf("expected ATYP=0x03 (DOMAINNAME), got 0x%02x", capturedATYP)
	}
	if capturedHost != "relay.nostr.invalid" || capturedPort != 8080 {
		t.Fatalf("unexpected SOCKS5 target: host=%q port=%d", capturedHost, capturedPort)
	}
}

func TestDialRelay_SOCKS5FailClosedNoClearnetFallback(t *testing.T) {
	// Start a real local canary server that MUST NOT receive any direct connection.
	canary, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen canary: %v", err)
	}
	defer canary.Close()

	var canaryHits atomic.Int32
	go func() {
		for {
			c, aErr := canary.Accept()
			if aErr != nil {
				return
			}
			canaryHits.Add(1)
			_ = c.Close()
		}
	}()

	// Point SOCKS5 proxy at a closed local port to verify strict fail-closed behavior.
	closedLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("reserve closed port: %v", err)
	}
	closedAddr := closedLn.Addr().String()
	_ = closedLn.Close()

	t.Setenv("NOSTR_SOCKS5_PROXY", "socks5h://"+closedAddr)
	t.Setenv("SOCKS5_PROXY", "")
	t.Setenv("ALL_PROXY", "")
	t.Setenv("all_proxy", "")

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	if cli, err := DialRelay(ctx, "ws://"+canary.Addr().String()); err == nil {
		cli.Close()
		t.Fatalf("expected fail-closed error when SOCKS5 proxy is unreachable, got success")
	}
	if hits := canaryHits.Load(); hits != 0 {
		t.Fatalf("OPSEC VIOLATION: DialRelay fell back to direct connection (%d hit(s) on canary)", hits)
	}
}
