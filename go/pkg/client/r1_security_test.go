package client

import (
	"bufio"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strings"
	"testing"
	"time"

	"nostr_bbs/pkg/crypto"
	"nostr_bbs/pkg/models"
	"nostr_bbs/pkg/voice"
)

func TestOuterEventAuth_RejectsForgedWithoutSeenEventsPoisoning(t *testing.T) {
	nick := fmt.Sprintf("r1_outer_%d", time.Now().UnixNano()%1000000)
	c, err := NewNostrClient(nick, "EN.NOSTR.BBS", false)
	if err != nil {
		t.Fatalf("NewNostrClient: %v", err)
	}
	defer c.Close()

	senderPriv, _ := crypto.DeriveDeterministicTestKeypair("r1-sender-outer")
	realEv := crypto.MustSignEventForTest(&models.Event{
		CreatedAt: time.Now().Unix(),
		Kind:      1,
		Tags: [][]string{
			{"t", "r1_test"},
			{"nick", "LegitSender"},
		},
		Content: "Authentic message body",
	}, senderPriv)

	// 1. Send forged event bearing the EXACT SAME ID as realEv -> must be rejected AND must NOT poison SeenEvents
	forged := *realEv
	forged.Sig = strings.Repeat("ff", 64)
	c.HandleIncomingEventFromRelay(&forged, "wss://evil.relay")

	c.mu.RLock()
	poisoned := c.SeenEvents[realEv.ID]
	c.mu.RUnlock()
	if poisoned {
		t.Fatal("forged event poisoned SeenEvents before signature verification")
	}

	// 2. Deliver the genuine signed event with the same ID -> must be accepted
	c.HandleIncomingEventFromRelay(realEv, "wss://good.relay")

	c.mu.RLock()
	seen := c.SeenEvents[realEv.ID]
	c.mu.RUnlock()
	if !seen {
		t.Fatal("genuine signed event was not recorded in SeenEvents after verification")
	}
}

func TestPerRelayVerificationBudget_IsolatesFloodAndPreFiltersVoice(t *testing.T) {
	nick := fmt.Sprintf("r1_budget_%d", time.Now().UnixNano()%1000000)
	c, err := NewNostrClient(nick, "EN.NOSTR.BBS", false)
	if err != nil {
		t.Fatalf("NewNostrClient: %v", err)
	}
	defer c.Close()

	// Configure tight budget to exercise throttling deterministically
	now := time.Now()
	rb := &relayVerifyBudget{
		relays:        make(map[string]*relayBucketPair),
		generalBurst:  3,
		generalRefill: 0.01,
		voiceBurst:    2,
		voiceRefill:   0.01,
		nowFn:         func() time.Time { return now },
	}
	c.verifyBudget = rb

	priv, _ := crypto.DeriveDeterministicTestKeypair("r1-budget-signer")

	// Flood malicious relay with 10 events -> first 3 consume budget, rest throttled
	for i := 0; i < 10; i++ {
		ev := crypto.MustSignEventForTest(&models.Event{
			CreatedAt: now.Unix() + int64(i),
			Kind:      1,
			Tags:      [][]string{},
			Content:   fmt.Sprintf("flood %d", i),
		}, priv)
		c.HandleIncomingEventFromRelay(ev, "wss://flood.relay")
	}

	// Healthy relay must still accept events immediately
	healthyEv := crypto.MustSignEventForTest(&models.Event{
		CreatedAt: now.Unix() + 100,
		Kind:      1,
		Tags:      [][]string{},
		Content:   "healthy relay event",
	}, priv)
	c.HandleIncomingEventFromRelay(healthyEv, "wss://healthy.relay")

	c.mu.RLock()
	healthySeen := c.SeenEvents[healthyEv.ID]
	c.mu.RUnlock()
	if !healthySeen {
		t.Fatal("healthy relay was starved by malicious relay flood")
	}

	// Unrelated Kind 20006 flood must be pre-filtered BEFORE consuming voice budget
	c.mu.Lock()
	c.ActiveCall = &voice.VoiceStreamSession{}
	c.ActiveCall.SetBlindTopic("cv_active_topic_1234567890123456")
	c.mu.Unlock()

	for i := 0; i < 20; i++ {
		unrelatedVoice := crypto.MustSignEventForTest(&models.Event{
			CreatedAt: now.Unix() + int64(i),
			Kind:      20006,
			Tags:      [][]string{{"t", "cv_unrelated_other_call_00000000"}},
			Content:   "junk",
		}, priv)
		c.HandleIncomingEventFromRelay(unrelatedVoice, "wss://voice.relay")
	}

	// Voice bucket on wss://voice.relay must still have full capacity for matching active-call packets
	if !rb.allow("wss://voice.relay", true) {
		t.Fatal("unrelated Kind 20006 flood consumed active-call voice verification budget")
	}
}

func BenchmarkVerifyNostrEvent(b *testing.B) {
	priv, _ := crypto.DeriveDeterministicTestKeypair("r1-bench")
	ev := crypto.MustSignEventForTest(&models.Event{
		CreatedAt: time.Now().Unix(),
		Kind:      20006,
		Tags:      [][]string{{"t", "cv_bench_topic_12345678901234567"}},
		Content:   strings.Repeat("A", 120),
	}, priv)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := crypto.VerifyNostrEvent(ev); err != nil {
			b.Fatal(err)
		}
	}
}

func TestWSHandshake_ValidationAndSlowlorisTimeout(t *testing.T) {
	u, _ := url.Parse("wss://relay.example.com/")

	// 1. Valid proxy-style 101 without reason phrase and lowercase sec-websocket-accept
	t.Run("ProxyStyle101Accepted", func(t *testing.T) {
		cConn, sConn := net.Pipe()
		defer cConn.Close()
		defer sConn.Close()

		go func() {
			br := bufio.NewReader(sConn)
			var key string
			for {
				line, err := br.ReadString('\n')
				if err != nil || strings.TrimSpace(line) == "" {
					break
				}
				if idx := strings.IndexByte(line, ':'); idx > 0 {
					if strings.EqualFold(strings.TrimSpace(line[:idx]), "Sec-WebSocket-Key") {
						key = strings.TrimSpace(line[idx+1:])
					}
				}
			}
			resp := fmt.Sprintf("HTTP/1.1 101\r\nupgrade: websocket\r\nconnection: Upgrade\r\nsec-websocket-accept: %s\r\n\r\n", computeWebSocketAccept(key))
			_, _ = sConn.Write([]byte(resp))
		}()

		ws, err := newWSClientWithTimeout(cConn, u, 2*time.Second)
		if err != nil || ws == nil {
			t.Fatalf("expected proxy-style 101 to succeed, got err=%v", err)
		}
	})

	// 2. Wrong Sec-WebSocket-Accept rejected
	t.Run("WrongAcceptRejected", func(t *testing.T) {
		cConn, sConn := net.Pipe()
		defer cConn.Close()
		defer sConn.Close()

		go func() {
			br := bufio.NewReader(sConn)
			for {
				line, err := br.ReadString('\n')
				if err != nil || strings.TrimSpace(line) == "" {
					break
				}
			}
			_, _ = sConn.Write([]byte("HTTP/1.1 101 Switching Protocols\r\nSec-WebSocket-Accept: invalid==\r\n\r\n"))
		}()

		if _, err := newWSClientWithTimeout(cConn, u, 2*time.Second); err == nil {
			t.Fatal("expected invalid Sec-WebSocket-Accept to be rejected")
		}
	})

	// 3. Oversized status line (>8 KiB) rejected
	t.Run("OversizedStatusLineRejected", func(t *testing.T) {
		cConn, sConn := net.Pipe()
		defer cConn.Close()
		defer sConn.Close()

		go func() {
			br := bufio.NewReader(sConn)
			for {
				line, err := br.ReadString('\n')
				if err != nil || strings.TrimSpace(line) == "" {
					break
				}
			}
			_, _ = sConn.Write([]byte("HTTP/1.1 101 " + strings.Repeat("X", MaxWSStatusLineBytes+100) + "\r\n\r\n"))
		}()

		if _, err := newWSClientWithTimeout(cConn, u, 2*time.Second); err == nil {
			t.Fatal("expected >8 KiB status line to be rejected")
		}
	})

	// 4. Slowloris stall triggers ErrWSHandshakeTimeout
	t.Run("SlowlorisTimeout", func(t *testing.T) {
		cConn, sConn := net.Pipe()
		defer cConn.Close()
		defer sConn.Close()

		go func() {
			br := bufio.NewReader(sConn)
			for {
				line, err := br.ReadString('\n')
				if err != nil || strings.TrimSpace(line) == "" {
					break
				}
			}
			_, _ = sConn.Write([]byte("HTTP/1.1 101 Switching Protocols\r\n"))
			// Stall without sending rest of headers
			time.Sleep(500 * time.Millisecond)
		}()

		_, err := newWSClientWithTimeout(cConn, u, 80*time.Millisecond)
		if !errors.Is(err, ErrWSHandshakeTimeout) {
			t.Fatalf("expected ErrWSHandshakeTimeout, got: %v", err)
		}
	})
}

func TestWSFrameGuards_RejectsOversizedOverflowAndLargeControl(t *testing.T) {
	// 1. Declared payload > 1 MiB rejected before allocation
	t.Run("OversizedDataFrameRejected", func(t *testing.T) {
		cConn, sConn := net.Pipe()
		defer cConn.Close()
		defer sConn.Close()
		ws := &WSConn{conn: cConn, reader: bufio.NewReader(cConn)}

		go func() {
			var hdr [10]byte
			hdr[0] = 0x81 // FIN + Text
			hdr[1] = 127  // 64-bit length
			binary.BigEndian.PutUint64(hdr[2:10], uint64(MaxWSFrameBytes+1))
			_, _ = sConn.Write(hdr[:])
		}()

		_, err := ws.ReadText()
		if !errors.Is(err, ErrWSFrameTooLarge) {
			t.Fatalf("expected ErrWSFrameTooLarge, got: %v", err)
		}
	})

	// 2. 64-bit MSB-set overflowing length rejected without panic
	t.Run("Overflowing64BitLengthRejected", func(t *testing.T) {
		cConn, sConn := net.Pipe()
		defer cConn.Close()
		defer sConn.Close()
		ws := &WSConn{conn: cConn, reader: bufio.NewReader(cConn)}

		go func() {
			var hdr [10]byte
			hdr[0] = 0x81
			hdr[1] = 127
			binary.BigEndian.PutUint64(hdr[2:10], uint64(1)<<63|42)
			_, _ = sConn.Write(hdr[:])
		}()

		_, err := ws.ReadText()
		if !errors.Is(err, ErrWSFrameTooLarge) {
			t.Fatalf("expected ErrWSFrameTooLarge on MSB-set 64-bit length, got: %v", err)
		}
	})

	// 3. Control frame (Ping) > 125 bytes rejected per RFC 6455
	t.Run("OversizedControlFrameRejected", func(t *testing.T) {
		cConn, sConn := net.Pipe()
		defer cConn.Close()
		defer sConn.Close()
		ws := &WSConn{conn: cConn, reader: bufio.NewReader(cConn)}

		go func() {
			var hdr [4]byte
			hdr[0] = 0x89 // FIN + Ping
			hdr[1] = 126  // 16-bit length (>125)
			binary.BigEndian.PutUint16(hdr[2:4], 200)
			_, _ = sConn.Write(hdr[:])
		}()

		_, err := ws.ReadText()
		if !errors.Is(err, ErrWSFrameTooLarge) {
			t.Fatalf("expected ErrWSFrameTooLarge for >125B control frame, got: %v", err)
		}
	})

	// 4. Valid fragmented text message reassembled cleanly
	t.Run("ValidFragmentedTextAccepted", func(t *testing.T) {
		cConn, sConn := net.Pipe()
		defer cConn.Close()
		defer sConn.Close()
		ws := &WSConn{conn: cConn, reader: bufio.NewReader(cConn)}

		go func() {
			p1 := []byte("hello ")
			p2 := []byte("world")
			_, _ = sConn.Write(append([]byte{0x01, byte(len(p1))}, p1...)) // FIN=0, Text
			_, _ = sConn.Write(append([]byte{0x80, byte(len(p2))}, p2...)) // FIN=1, Continuation
		}()

		got, err := ws.ReadText()
		if err != nil || got != "hello world" {
			t.Fatalf("expected 'hello world', got %q (err=%v)", got, err)
		}
	})
}

func TestLegacyKind4ReadOnlyAndOuterAuth(t *testing.T) {
	nick := fmt.Sprintf("r1_k4_%d", time.Now().UnixNano()%1000000)
	c, err := NewNostrClient(nick, "NETMAIL", false)
	if err != nil {
		t.Fatalf("NewNostrClient: %v", err)
	}
	defer c.Close()

	peerPriv, peerPK := crypto.DeriveDeterministicTestKeypair("r1-legacy-k4-peer")
	c.Storage.SavePeer(peerPK, "LegacyPeer", "contact")

	enc, err := crypto.AEADEncrypt(peerPriv, c.PubKeyBytes, "legacy hello", crypto.DefaultAEADDomain)
	if err != nil {
		t.Fatalf("AEADEncrypt: %v", err)
	}

	// Forged Kind 4 rejected
	forgedK4 := &models.Event{
		ID:        strings.Repeat("ab", 32),
		PubKey:    peerPK,
		CreatedAt: time.Now().Unix(),
		Kind:      4,
		Tags:      [][]string{{"p", hex.EncodeToString(c.PubKeyBytes)}},
		Content:   enc,
		Sig:       strings.Repeat("cd", 64),
	}
	c.HandleIncomingEvent(forgedK4)
	if len(c.GetChatMessages(peerPK)) != 0 {
		t.Fatal("forged Kind 4 should not be accepted")
	}

	// Signed Kind 4 accepted for read-only backward compatibility
	validK4 := crypto.MustSignEventForTest(&models.Event{
		CreatedAt: time.Now().Unix(),
		Kind:      4,
		Tags:      [][]string{{"p", hex.EncodeToString(c.PubKeyBytes)}},
		Content:   enc,
	}, peerPriv)
	c.HandleIncomingEvent(validK4)
	if msgs := c.GetChatMessages(peerPK); len(msgs) != 1 {
		t.Fatalf("expected 1 message from signed legacy Kind 4, got %d", len(msgs))
	}
}
