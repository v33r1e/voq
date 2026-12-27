package client

import (
	"bufio"
	"crypto/sha1"
	"encoding/base64"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"nostr_bbs/pkg/clock"
)

func mockWSHandshakeWithDate(t *testing.T, relayURL string, date time.Time) {
	t.Helper()
	clientConn, serverConn := net.Pipe()
	defer clientConn.Close()
	defer serverConn.Close()

	go func() {
		br := bufio.NewReader(serverConn)
		var secKey string
		for {
			line, err := br.ReadString('\n')
			if err != nil || strings.TrimSpace(line) == "" {
				break
			}
			if idx := strings.IndexByte(line, ':'); idx > 0 {
				if strings.EqualFold(strings.TrimSpace(line[:idx]), "Sec-WebSocket-Key") {
					secKey = strings.TrimSpace(line[idx+1:])
				}
			}
		}
		sum := sha1.Sum([]byte(secKey + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"))
		accept := base64.StdEncoding.EncodeToString(sum[:])
		resp := fmt.Sprintf(
			"HTTP/1.1 101 Switching Protocols\r\n"+
				"Upgrade: websocket\r\n"+
				"Connection: Upgrade\r\n"+
				"Sec-WebSocket-Accept: %s\r\n"+
				"Date: %s\r\n\r\n",
			accept,
			date.UTC().Format(http.TimeFormat),
		)
		_, _ = serverConn.Write([]byte(resp))
	}()

	u, err := url.Parse(relayURL)
	if err != nil {
		t.Fatalf("parse url: %v", err)
	}
	ws, err := newWSClient(clientConn, u)
	if err != nil {
		t.Fatalf("newWSClient failed: %v", err)
	}
	if ws == nil {
		t.Fatal("expected non-nil WSConn")
	}
}

func TestRelayClockSyncFromWSDateHeader(t *testing.T) {
	clock.ResetForTest()
	defer clock.ResetForTest()

	shifted := make(chan time.Duration, 1)
	clock.SetOnLargeShift(func(_, newOff time.Duration) {
		select {
		case shifted <- newOff:
		default:
		}
	})

	// Simulate relays 15 minutes ahead of local wall clock, plus one malicious +5y outlier.
	targetDate := time.Now().UTC().Add(15 * time.Minute)
	mockWSHandshakeWithDate(t, "wss://evil.clock.test/ws", targetDate.AddDate(5, 0, 0))
	if clock.IsSynced() {
		t.Fatal("single malicious relay should not mark clock synced")
	}

	mockWSHandshakeWithDate(t, "wss://relay1.clock.test/ws", targetDate)
	mockWSHandshakeWithDate(t, "wss://relay2.clock.test/ws", targetDate)

	if !clock.IsSynced() {
		t.Fatal("expected clock to be synced after 2 agreeing relays + 1 outlier")
	}
	off := clock.Offset()
	if off < 14*time.Minute || off > 16*time.Minute {
		t.Fatalf("expected offset ~+15m, got %v", off)
	}
	select {
	case got := <-shifted:
		if got < 14*time.Minute || got > 16*time.Minute {
			t.Fatalf("unexpected OnLargeShift offset: %v", got)
		}
	case <-time.After(time.Second):
		t.Fatal("expected OnLargeShift callback to fire")
	}
}
