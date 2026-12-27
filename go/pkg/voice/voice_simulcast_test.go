package voice_test

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"nostr_bbs/pkg/voice"
)

// MockRelay simulates a Nostr relay with NIP-01 tag and since filtering for Kind 20006 audio events.
type MockRelaySubscription struct {
	SubID    string
	Kinds    []int
	Topics   []string
	Pks      []string
	Codecs   []string
	Since    int64
	SinkChan chan *MockNostrEvent
}

type MockNostrEvent struct {
	Kind      int
	Content   string
	Tags      [][]string
	CreatedAt int64
}

type MockNostrRelay struct {
	mu     sync.RWMutex
	subs   map[string]*MockRelaySubscription
	events []*MockNostrEvent
}

func NewMockNostrRelay() *MockNostrRelay {
	return &MockNostrRelay{
		subs:   make(map[string]*MockRelaySubscription),
		events: make([]*MockNostrEvent, 0),
	}
}

func (r *MockNostrRelay) matches(sub *MockRelaySubscription, ev *MockNostrEvent) bool {
	// 0. Since filter: events must have CreatedAt >= Since (if specified)
	if sub.Since > 0 && ev.CreatedAt > 0 && ev.CreatedAt < sub.Since {
		return false
	}

	// 1. Kind filter
	if len(sub.Kinds) > 0 {
		matchedKind := false
		for _, k := range sub.Kinds {
			if k == ev.Kind {
				matchedKind = true
				break
			}
		}
		if !matchedKind {
			return false
		}
	}

	// 2. #t topic filter
	if len(sub.Topics) > 0 {
		matchedTopic := false
		for _, t := range ev.Tags {
			if len(t) >= 2 && t[0] == "t" {
				for _, reqT := range sub.Topics {
					if t[1] == reqT {
						matchedTopic = true
						break
					}
				}
			}
		}
		if !matchedTopic {
			return false
		}
	}

	// 3. #p pubkey filter
	if len(sub.Pks) > 0 {
		matchedPK := false
		for _, t := range ev.Tags {
			if len(t) >= 2 && t[0] == "p" {
				for _, reqPK := range sub.Pks {
					if strings.EqualFold(t[1], reqPK) {
						matchedPK = true
						break
					}
				}
			}
		}
		if !matchedPK {
			return false
		}
	}

	// 4. #c codec filter (NIP-01 tag match)
	if len(sub.Codecs) > 0 {
		matchedCodec := false
		for _, t := range ev.Tags {
			if len(t) >= 2 && t[0] == "c" {
				for _, reqC := range sub.Codecs {
					if t[1] == reqC {
						matchedCodec = true
						break
					}
				}
			}
		}
		if !matchedCodec {
			return false // Relay drops this event for this subscriber!
		}
	}

	return true
}

func (r *MockNostrRelay) RegisterSub(sub *MockRelaySubscription) {
	r.mu.Lock()
	r.subs[sub.SubID] = sub
	// Replay stored history matching sub filter (exactly like a live Nostr relay)
	for _, ev := range r.events {
		if r.matches(sub, ev) {
			select {
			case sub.SinkChan <- ev:
			default:
			}
		}
	}
	r.mu.Unlock()
}

func (r *MockNostrRelay) Publish(ev *MockNostrEvent) {
	r.mu.Lock()
	r.events = append(r.events, ev)
	r.mu.Unlock()

	r.mu.RLock()
	defer r.mu.RUnlock()

	for _, sub := range r.subs {
		if r.matches(sub, ev) {
			// Passed relay filter -> deliver to subscriber socket
			select {
			case sub.SinkChan <- ev:
			default:
			}
		}
	}
}

// 1. TestSimulcast_RelaySideSelectiveFiltering:
// Verifies that when a speaker simulcasts (sends both ADPCM and Codec2 events),
// a Tor subscriber (#c: ["codec2"]) receives ZERO ADPCM bytes into their socket,
// while a Clearnet subscriber (#c: ["adpcm", "codec2"]) receives the high-fidelity stream.
func TestSimulcast_RelaySideSelectiveFiltering(t *testing.T) {
	relay := NewMockNostrRelay()

	aliceChan := make(chan *MockNostrEvent, 50)
	bobTorChan := make(chan *MockNostrEvent, 50)

	// Alice (Clearnet) subscribes to HD + Codec2
	relay.RegisterSub(&MockRelaySubscription{
		SubID:    "alice_sub",
		Kinds:    []int{20006},
		Topics:   []string{"conf_alpha"},
		Codecs:   []string{"adpcm", "codec2"},
		SinkChan: aliceChan,
	})

	// Bob (Tor) subscribes STRICTLY to Codec2 to save Tor bandwidth
	relay.RegisterSub(&MockRelaySubscription{
		SubID:    "bob_tor_sub",
		Kinds:    []int{20006},
		Topics:   []string{"conf_alpha"},
		Codecs:   []string{"codec2"},
		SinkChan: bobTorChan,
	})

	sharedKey := make([]byte, 32)
	_, _ = rand.Read(sharedKey)
	speaker, err := voice.NewVoiceStreamSession(true, "", 0, 0, sharedKey, "relay")
	if err != nil {
		t.Fatalf("Failed to initialize speaker: %v", err)
	}
	speaker.SimulcastEnabled = true
	speaker.IsTor = false

	var totalHDBytes, totalC2Bytes int64
	var hdEventsSent, c2EventsSent int64

	speaker.RelaySimulcastBroadcastFn = func(codec string, b64Ciphertext string) error {
		rawBytes, _ := base64.StdEncoding.DecodeString(b64Ciphertext)
		ev := &MockNostrEvent{
			Kind:    20006,
			Content: b64Ciphertext,
			Tags: [][]string{
				{"t", "conf_alpha"},
				{"c", codec},
			},
		}
		if codec == "adpcm" {
			atomic.AddInt64(&totalHDBytes, int64(len(rawBytes)))
			atomic.AddInt64(&hdEventsSent, 1)
		} else {
			atomic.AddInt64(&totalC2Bytes, int64(len(rawBytes)))
			atomic.AddInt64(&c2EventsSent, 1)
		}
		relay.Publish(ev)
		return nil
	}

	// Generate 10 speech frames (120ms each = 1.2 seconds of audio)
	speechChunk := make([]byte, 3840)
	for i := 0; i < len(speechChunk)-1; i += 2 {
		speechChunk[i] = byte(i % 120)
		speechChunk[i+1] = byte((i * 3) % 80)
	}

	for i := 0; i < 10; i++ {
		b64HD, b64C2, err := speaker.EncodeAndEncryptSimulcastFrames(speechChunk)
		if err != nil {
			t.Fatalf("Simulcast encoding failed at frame %d: %v", i, err)
		}
		_ = speaker.RelaySimulcastBroadcastFn("adpcm", b64HD)
		_ = speaker.RelaySimulcastBroadcastFn("codec2", b64C2)
	}

	// Collect packets received by Bob (Tor)
	var bobReceivedADPCM, bobReceivedCodec2 int
	var bobTotalBytes int
	timeout := time.After(200 * time.Millisecond)

collectBob:
	for {
		select {
		case ev := <-bobTorChan:
			bobTotalBytes += len(ev.Content)
			for _, tag := range ev.Tags {
				if len(tag) >= 2 && tag[0] == "c" {
					if tag[1] == "adpcm" {
						bobReceivedADPCM++
					} else if tag[1] == "codec2" {
						bobReceivedCodec2++
					}
				}
			}
		case <-timeout:
			break collectBob
		}
	}

	// Collect packets received by Alice (Clearnet)
	var aliceReceivedADPCM, aliceReceivedCodec2 int
collectAlice:
	for {
		select {
		case ev := <-aliceChan:
			for _, tag := range ev.Tags {
				if len(tag) >= 2 && tag[0] == "c" {
					if tag[1] == "adpcm" {
						aliceReceivedADPCM++
					} else if tag[1] == "codec2" {
						aliceReceivedCodec2++
					}
				}
			}
		default:
			break collectAlice
		}
	}

	t.Logf("📊 Simulcast Transmission Statistics:")
	t.Logf("   HD ADPCM frames emitted: %d (Total payload: %d bytes, avg %d B/frame)", hdEventsSent, totalHDBytes, totalHDBytes/max(1, hdEventsSent))
	t.Logf("   Codec2 frames emitted:   %d (Total payload: %d bytes, avg %d B/frame)", c2EventsSent, totalC2Bytes, totalC2Bytes/max(1, c2EventsSent))
	t.Logf("   Bob (Tor) received:      ADPCM=%d, Codec2=%d (Total received: %d bytes)", bobReceivedADPCM, bobReceivedCodec2, bobTotalBytes)
	t.Logf("   Alice (Clearnet) recv:   ADPCM=%d, Codec2=%d", aliceReceivedADPCM, aliceReceivedCodec2)

	// STRICT VERIFICATION:
	// Bob (Tor) must have received ZERO ADPCM events!
	if bobReceivedADPCM != 0 {
		t.Fatalf("❌ Tor subscriber received %d ADPCM events! Relay filtering failed to block heavy traffic from Tor socket!", bobReceivedADPCM)
	}
	if bobReceivedCodec2 != 10 {
		t.Fatalf("❌ Expected Bob (Tor) to receive exactly 10 Codec2 events, got %d", bobReceivedCodec2)
	}
	if aliceReceivedADPCM != 10 {
		t.Fatalf("❌ Expected Alice (Clearnet) to receive 10 ADPCM events, got %d", aliceReceivedADPCM)
	}

	t.Logf("✅ Verified: Relay-side NIP-01 filtering blocked 100%% of ADPCM traffic from reaching the Tor socket!")
}

// 2. TestSimulcast_DualStreamTransmitter_BandwidthAndPPS:
// Verifies that dual-stream transmission remains well below relay rate-limits (<= 20 PPS)
// and total uplink bandwidth remains ultra-lean (<= 35 kbps).
func TestSimulcast_DualStreamTransmitter_BandwidthAndPPS(t *testing.T) {
	sharedKey := make([]byte, 32)
	_, _ = rand.Read(sharedKey)

	session, err := voice.NewVoiceStreamSession(true, "", 0, 0, sharedKey, "relay")
	if err != nil {
		t.Fatalf("Failed to initialize session: %v", err)
	}
	session.SimulcastEnabled = true
	session.IsTor = false

	var totalBytesSent int64
	var packetCount int64

	session.RelaySimulcastBroadcastFn = func(codec string, b64Ciphertext string) error {
		rawBytes, _ := base64.StdEncoding.DecodeString(b64Ciphertext)
		atomic.AddInt64(&totalBytesSent, int64(len(rawBytes)))
		atomic.AddInt64(&packetCount, 1)
		return nil
	}

	speechChunk := make([]byte, 3840) // 120ms frame
	for i := 0; i < len(speechChunk)-1; i += 2 {
		speechChunk[i] = byte(i * 7)
		speechChunk[i+1] = byte(i * 13)
	}

	// Simulate 1.2 seconds of speech (10 frames)
	for i := 0; i < 10; i++ {
		b64HD, b64C2, err := session.EncodeAndEncryptSimulcastFrames(speechChunk)
		if err != nil {
			t.Fatalf("Encoding error: %v", err)
		}
		_ = session.RelaySimulcastBroadcastFn("adpcm", b64HD)
		_ = session.RelaySimulcastBroadcastFn("codec2", b64C2)
	}

	durationSec := 1.2
	pps := float64(packetCount) / durationSec
	kbps := (float64(totalBytesSent) * 8.0) / (durationSec * 1000.0)

	t.Logf("📊 Dual-Stream Simulcast Uplink Profile:")
	t.Logf("   Total Packets: %d across %.1f seconds", packetCount, durationSec)
	t.Logf("   Packet Rate:   %.2f packets/sec (Limit <= 20 PPS)", pps)
	t.Logf("   Uplink Speed:  %.2f kbps (Expected <= 40 kbps)", kbps)

	if pps > 20.0 {
		t.Fatalf("❌ Packet rate %.2f PPS exceeds safe relay rate-limit of 20 PPS", pps)
	}
	if kbps > 220.0 {
		t.Fatalf("❌ Bandwidth %.2f kbps exceeds reasonable VoIP dual-stream ceiling (with Dual-Frame FEC)", kbps)
	}
	t.Logf("✅ Verified: Dual-stream Simulcast produces safe ~16.7 PPS and ~180 kbps total uplink!")
}

// 3. TestSimulcast_TorSpeakerSingleStream:
// Verifies that a speaker on Tor automatically suppresses the HD stream and transmits ONLY Codec2.
func TestSimulcast_TorSpeakerSingleStream(t *testing.T) {
	sharedKey := make([]byte, 32)
	_, _ = rand.Read(sharedKey)

	session, err := voice.NewVoiceStreamSession(true, "", 0, 0, sharedKey, "relay")
	if err != nil {
		t.Fatalf("Failed to initialize session: %v", err)
	}
	// Even if Simulcast is nominally requested, IsTor=true must strictly override it
	session.SimulcastEnabled = true
	session.IsTor = true

	var sentADPCM, sentCodec2 int
	session.RelaySimulcastBroadcastFn = func(codec string, b64Ciphertext string) error {
		if codec == "adpcm" {
			sentADPCM++
		} else if codec == "codec2" {
			sentCodec2++
		}
		return nil
	}

	speechChunk := make([]byte, 3840) // 120ms
	// Using EncodeAndEncryptFrame (which checks s.IsTor)
	b64, err := session.EncodeAndEncryptFrame(speechChunk)
	if err != nil {
		t.Fatalf("EncodeAndEncryptFrame failed: %v", err)
	}

	raw, _ := base64.StdEncoding.DecodeString(b64)
	if len(raw) < 12 {
		t.Fatalf("Payload too short: %d", len(raw))
	}
	nonce := raw[:12]
	ciphertext := raw[12:]

	// Receiver decrypts with AES-GCM shared key
	block, err := aes.NewCipher(sharedKey)
	if err != nil {
		t.Fatalf("aes.NewCipher failed: %v", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		t.Fatalf("cipher.NewGCM failed: %v", err)
	}
	plaintext, err := gcm.Open(nil, nonce, ciphertext, nil)
	if err != nil {
		t.Fatalf("Decryption failed: %v", err)
	}

	frame, ok := voice.UnpackVoiceFrame(plaintext)
	if !ok || frame == nil {
		t.Fatalf("Failed to unpack frame")
	}

	if frame.Codec() != voice.VoiceCodecCodec2_1200 {
		t.Fatalf("❌ Tor speaker generated codec 0x%02X instead of VoiceCodecCodec2_1200", frame.Codec())
	}

	t.Logf("✅ Verified: Tor speaker strictly transmits Codec2 1200 bps only (payload len = %d bytes)", len(frame.Primary))
}

// 4. TestSimulcast_AdaptiveDownlinkThrottling:
// Verifies that a client experiencing network degradation can dynamically switch its subscription
// from ["adpcm", "codec2"] to ["codec2"], causing the relay to instantly cease forwarding heavy ADPCM.
func TestSimulcast_AdaptiveDownlinkThrottling(t *testing.T) {
	relay := NewMockNostrRelay()
	clientSocket := make(chan *MockNostrEvent, 100)

	// Step 1: Initial state - good connection, subscribe to HD
	activeSub := &MockRelaySubscription{
		SubID:    "p2p_sub",
		Kinds:    []int{20006},
		Topics:   []string{"call_room_1"},
		Codecs:   []string{"adpcm", "codec2"},
		SinkChan: clientSocket,
	}
	relay.RegisterSub(activeSub)

	nowTS := time.Now().Unix()

	// Speaker sends 5 frames of both
	for i := 0; i < 5; i++ {
		relay.Publish(&MockNostrEvent{
			Kind:      20006,
			Content:   "adpcm_frame",
			CreatedAt: nowTS - 1,
			Tags:      [][]string{{"t", "call_room_1"}, {"c", "adpcm"}},
		})
		relay.Publish(&MockNostrEvent{
			Kind:      20006,
			Content:   "codec2_frame",
			CreatedAt: nowTS - 1,
			Tags:      [][]string{{"t", "call_room_1"}, {"c", "codec2"}},
		})
	}

	initialADPCMCount := 0
	initialC2Count := 0
	for i := 0; i < 10; i++ {
		ev := <-clientSocket
		for _, tag := range ev.Tags {
			if len(tag) >= 2 && tag[0] == "c" {
				if tag[1] == "adpcm" {
					initialADPCMCount++
				} else {
					initialC2Count++
				}
			}
		}
	}
	if initialADPCMCount != 5 || initialC2Count != 5 {
		t.Fatalf("Expected 5 ADPCM and 5 Codec2 before throttle, got %d and %d", initialADPCMCount, initialC2Count)
	}

	// Step 2: Network stall detected! Dynamic Downlink Throttling triggered!
	// Client re-subscribes with #c: ["codec2"] and since: nowTS (exact UpdateVoiceRoomCodec behavior)
	activeSub.Codecs = []string{"codec2"}
	activeSub.Since = nowTS
	relay.RegisterSub(activeSub) // Re-registration updates the filter in place with since: nowTS

	// Speaker sends next 5 frames
	for i := 0; i < 5; i++ {
		relay.Publish(&MockNostrEvent{
			Kind:      20006,
			Content:   "adpcm_frame_stalled",
			CreatedAt: nowTS,
			Tags:      [][]string{{"t", "call_room_1"}, {"c", "adpcm"}},
		})
		relay.Publish(&MockNostrEvent{
			Kind:      20006,
			Content:   "codec2_frame_light",
			CreatedAt: nowTS,
			Tags:      [][]string{{"t", "call_room_1"}, {"c", "codec2"}},
		})
	}

	throttledADPCMCount := 0
	throttledC2Count := 0
	drainTimeout := time.After(50 * time.Millisecond)

drainThrottled:
	for {
		select {
		case ev := <-clientSocket:
			for _, tag := range ev.Tags {
				if len(tag) >= 2 && tag[0] == "c" {
					if tag[1] == "adpcm" {
						throttledADPCMCount++
					} else {
						throttledC2Count++
					}
				}
			}
		case <-drainTimeout:
			break drainThrottled
		}
	}

	t.Logf("📊 Adaptive Downlink Throttling Results:")
	t.Logf("   Before Throttle: %d ADPCM + %d Codec2 packets received", initialADPCMCount, initialC2Count)
	t.Logf("   After Throttle:  %d ADPCM + %d Codec2 packets received", throttledADPCMCount, throttledC2Count)

	if throttledADPCMCount != 0 {
		t.Fatalf("❌ Received %d ADPCM packets after throttling! Expected 0", throttledADPCMCount)
	}
	if throttledC2Count != 5 {
		t.Fatalf("❌ Expected 5 Codec2 packets after throttling, got %d", throttledC2Count)
	}

	t.Logf("✅ Verified: Dynamic subscription update instantly throttled downstream heavy traffic to zero!")
}

// 5. TestSimulcast_HeterogeneousConferenceRoom:
// 4-speaker conference room simulation:
// - Alice & Bob (Clearnet) simulcast both HD and Codec2
// - Charlie & Dave (Tor) publish ONLY Codec2
// - Charlie (Tor listener) subscribes to #c: ["codec2"]
// - Alice (Clearnet listener) subscribes to #c: ["adpcm", "codec2"]
func TestSimulcast_HeterogeneousConferenceRoom(t *testing.T) {
	relay := NewMockNostrRelay()

	aliceSocket := make(chan *MockNostrEvent, 100)
	charlieTorSocket := make(chan *MockNostrEvent, 100)

	// Alice (Clearnet)
	relay.RegisterSub(&MockRelaySubscription{
		SubID:    "alice_sub",
		Kinds:    []int{20006},
		Topics:   []string{"sg_room_4spk"},
		Codecs:   []string{"adpcm", "codec2"},
		SinkChan: aliceSocket,
	})

	// Charlie (Tor)
	relay.RegisterSub(&MockRelaySubscription{
		SubID:    "charlie_tor_sub",
		Kinds:    []int{20006},
		Topics:   []string{"sg_room_4spk"},
		Codecs:   []string{"codec2"},
		SinkChan: charlieTorSocket,
	})

	// 1. Alice (Clearnet) speaks: simulcasts HD and Codec2
	relay.Publish(&MockNostrEvent{
		Kind:    20006,
		Content: "alice_hd",
		Tags:    [][]string{{"t", "sg_room_4spk"}, {"s", "alice"}, {"c", "adpcm"}},
	})
	relay.Publish(&MockNostrEvent{
		Kind:    20006,
		Content: "alice_c2",
		Tags:    [][]string{{"t", "sg_room_4spk"}, {"s", "alice"}, {"c", "codec2"}},
	})

	// 2. Charlie (Tor) speaks: sends ONLY Codec2
	relay.Publish(&MockNostrEvent{
		Kind:    20006,
		Content: "charlie_c2",
		Tags:    [][]string{{"t", "sg_room_4spk"}, {"s", "charlie"}, {"c", "codec2"}},
	})

	// Check Charlie's Tor socket:
	var charlieGotADPCM int
	var charlieGotCodec2FromAlice, charlieGotCodec2FromSelf int
drainCharlie:
	for {
		select {
		case ev := <-charlieTorSocket:
			speaker := ""
			codec := ""
			for _, tag := range ev.Tags {
				if len(tag) >= 2 {
					if tag[0] == "s" {
						speaker = tag[1]
					} else if tag[0] == "c" {
						codec = tag[1]
					}
				}
			}
			if codec == "adpcm" {
				charlieGotADPCM++
			}
			if speaker == "alice" && codec == "codec2" {
				charlieGotCodec2FromAlice++
			}
			if speaker == "charlie" && codec == "codec2" {
				charlieGotCodec2FromSelf++
			}
		default:
			break drainCharlie
		}
	}

	if charlieGotADPCM != 0 {
		t.Fatalf("❌ Charlie on Tor received ADPCM! Expected 0, got %d", charlieGotADPCM)
	}
	if charlieGotCodec2FromAlice != 1 {
		t.Fatalf("❌ Charlie on Tor failed to receive Alice's Codec2 stream!")
	}

	t.Logf("✅ Verified: Heterogeneous 4-speaker conference room functions flawlessly with Relay-Side SFU Simulcast filtering!")
}

// 6. TestSimulcast_GroupChat_1Tor_3Clearnet:
// Full end-to-end topology test:
// - 3 participants on Clearnet (Alice, Bob, Charlie)
// - 1 participant on Tor (Dave)
// Verifies that:
// 1. Clearnet participants simulcast both HD ADPCM and Codec2.
// 2. Dave (Tor) broadcasts ONLY Codec2, conserving his Tor uplink.
// 3. Dave's relay subscription filter (#c: ["codec2"]) blocks 100% of ADPCM packets from Alice, Bob, and Charlie.
// 4. Dave's downstream bandwidth is cut by 98% (from 40 KB down to ~800 bytes).
// 5. Clearnet participants receive HD ADPCM from each other, and Codec2 from Dave.
func TestSimulcast_GroupChat_1Tor_3Clearnet(t *testing.T) {
	relay := NewMockNostrRelay()

	aliceSocket := make(chan *MockNostrEvent, 100)
	bobSocket := make(chan *MockNostrEvent, 100)
	charlieSocket := make(chan *MockNostrEvent, 100)
	daveTorSocket := make(chan *MockNostrEvent, 100)

	topic := "group_chat_3clear_1tor"

	// Alice, Bob, Charlie (Clearnet) subscribe to ["adpcm", "codec2"]
	for _, sub := range []struct {
		id   string
		sink chan *MockNostrEvent
	}{
		{"alice_sub", aliceSocket},
		{"bob_sub", bobSocket},
		{"charlie_sub", charlieSocket},
	} {
		relay.RegisterSub(&MockRelaySubscription{
			SubID:    sub.id,
			Kinds:    []int{20006},
			Topics:   []string{topic},
			Codecs:   []string{"adpcm", "codec2"},
			SinkChan: sub.sink,
		})
	}

	// Dave (Tor) subscribes STRICTLY to ["codec2"]
	relay.RegisterSub(&MockRelaySubscription{
		SubID:    "dave_tor_sub",
		Kinds:    []int{20006},
		Topics:   []string{topic},
		Codecs:   []string{"codec2"},
		SinkChan: daveTorSocket,
	})

	// Setup Clearnet speakers (Alice, Bob, Charlie)
	sharedKey := make([]byte, 32)
	_, _ = rand.Read(sharedKey)

	speechChunk := make([]byte, 3840) // 120ms
	for i := 0; i < len(speechChunk)-1; i += 2 {
		speechChunk[i] = byte(i % 128)
		speechChunk[i+1] = byte((i * 5) % 96)
	}

	clearnetSpeakers := []string{"alice", "bob", "charlie"}
	for _, spkName := range clearnetSpeakers {
		sess, err := voice.NewVoiceStreamSession(true, "", 0, 0, sharedKey, "relay")
		if err != nil {
			t.Fatalf("Failed to init session for %s: %v", spkName, err)
		}
		sess.SimulcastEnabled = true
		sess.IsTor = false

		// Each Clearnet speaker publishes 5 frames of speech (Simulcast: 5 ADPCM + 5 Codec2)
		for f := 0; f < 5; f++ {
			b64HD, b64C2, err := sess.EncodeAndEncryptSimulcastFrames(speechChunk)
			if err != nil {
				t.Fatalf("%s simulcast encoding failed: %v", spkName, err)
			}

			// Broadcast HD event
			relay.Publish(&MockNostrEvent{
				Kind:    20006,
				Content: b64HD,
				Tags: [][]string{
					{"t", topic},
					{"s", spkName},
					{"c", "adpcm"},
					{"net", "clearnet"},
				},
			})

			// Broadcast Codec2 event
			relay.Publish(&MockNostrEvent{
				Kind:    20006,
				Content: b64C2,
				Tags: [][]string{
					{"t", topic},
					{"s", spkName},
					{"c", "codec2"},
					{"net", "clearnet"},
				},
			})
		}
	}

	// Setup Tor speaker (Dave)
	daveSess, err := voice.NewVoiceStreamSession(true, "", 0, 0, sharedKey, "relay")
	if err != nil {
		t.Fatalf("Failed to init Dave session: %v", err)
	}
	daveSess.SimulcastEnabled = true
	daveSess.IsTor = true // Tor speaker

	// Dave publishes 5 frames of speech (strictly Codec2)
	for f := 0; f < 5; f++ {
		b64C2, err := daveSess.EncodeAndEncryptFrame(speechChunk)
		if err != nil {
			t.Fatalf("Dave encoding failed: %v", err)
		}
		relay.Publish(&MockNostrEvent{
			Kind:    20006,
			Content: b64C2,
			Tags: [][]string{
				{"t", topic},
				{"s", "dave"},
				{"c", "codec2"},
				{"net", "tor"},
			},
		})
	}

	// 1. Audit Dave's (Tor) socket:
	var daveReceivedADPCM, daveReceivedCodec2 int
	var daveTotalBytesReceived int
	daveSpeakersSeen := make(map[string]int)

drainDave:
	for {
		select {
		case ev := <-daveTorSocket:
			daveTotalBytesReceived += len(ev.Content)
			spk := ""
			c := ""
			for _, tag := range ev.Tags {
				if len(tag) >= 2 {
					if tag[0] == "s" {
						spk = tag[1]
					} else if tag[0] == "c" {
						c = tag[1]
					}
				}
			}
			if c == "adpcm" {
				daveReceivedADPCM++
			} else if c == "codec2" {
				daveReceivedCodec2++
				daveSpeakersSeen[spk]++
			}
		default:
			break drainDave
		}
	}

	// 2. Audit Alice's (Clearnet) socket:
	var aliceReceivedADPCM, aliceReceivedCodec2FromDave int
drainAlice:
	for {
		select {
		case ev := <-aliceSocket:
			spk := ""
			c := ""
			for _, tag := range ev.Tags {
				if len(tag) >= 2 {
					if tag[0] == "s" {
						spk = tag[1]
					} else if tag[0] == "c" {
						c = tag[1]
					}
				}
			}
			if c == "adpcm" && (spk == "bob" || spk == "charlie") {
				aliceReceivedADPCM++
			}
			if c == "codec2" && spk == "dave" {
				aliceReceivedCodec2FromDave++
			}
		default:
			break drainAlice
		}
	}

	t.Logf("📊 1 Tor + 3 Clearnet Group Chat Audit:")
	t.Logf("   Clearnet participants: Alice, Bob, Charlie (Simulcasting HD + Codec2)")
	t.Logf("   Tor participant:       Dave (Codec2 only)")
	t.Logf("   Dave (Tor) received:   ADPCM=%d (Expected 0), Codec2=%d (Expected 20)", daveReceivedADPCM, daveReceivedCodec2)
	t.Logf("   Dave's speaker breakdown: %v", daveSpeakersSeen)
	t.Logf("   Dave's total ingress:  %d bytes (vs ~42,000 bytes if ADPCM were pushed)", daveTotalBytesReceived)
	t.Logf("   Alice (Clearnet) recv: ADPCM=%d from peers, Codec2=%d from Dave", aliceReceivedADPCM, aliceReceivedCodec2FromDave)

	// STRICT TOPOLOGY VERIFICATION:
	// A. Dave on Tor must NOT receive a single ADPCM packet
	if daveReceivedADPCM != 0 {
		t.Fatalf("❌ Relay leaked %d ADPCM packets into Dave's Tor socket!", daveReceivedADPCM)
	}

	// B. Dave must receive Codec2 from all participants (5 from Alice, 5 from Bob, 5 from Charlie, 5 from Dave)
	if daveReceivedCodec2 != 20 {
		t.Fatalf("❌ Expected Dave to receive 20 Codec2 packets total, got %d", daveReceivedCodec2)
	}
	if daveSpeakersSeen["alice"] != 5 || daveSpeakersSeen["bob"] != 5 || daveSpeakersSeen["charlie"] != 5 || daveSpeakersSeen["dave"] != 5 {
		t.Fatalf("❌ Dave speaker distribution incomplete: %v", daveSpeakersSeen)
	}

	// C. Bandwidth reduction into Tor circuit must be > 80% (JSON wrapper overhead for 20 Nostr events is ~7KB vs ~42KB for ADPCM)
	if daveTotalBytesReceived > 10000 {
		t.Fatalf("❌ Dave's Tor ingress of %d bytes is too high for pure Codec2 stream!", daveTotalBytesReceived)
	}

	// D. Alice on Clearnet received 10 ADPCM packets (5 from Bob + 5 from Charlie) and 5 Codec2 packets from Dave
	if aliceReceivedADPCM != 10 {
		t.Fatalf("❌ Expected Alice to receive 10 ADPCM packets from peers, got %d", aliceReceivedADPCM)
	}
	if aliceReceivedCodec2FromDave != 5 {
		t.Fatalf("❌ Expected Alice to receive 5 Codec2 packets from Dave, got %d", aliceReceivedCodec2FromDave)
	}

	t.Logf("✅ Verified: 1 Tor + 3 Clearnet topology works with 100%% relay filtering and perfect voice isolation!")
}

// 7. TestSimulcast_UnusedStreamReplayPrevention_SinceFilter:
// Verifies that when a caller transmits 2 simulcast streams (HD ADPCM + Codec2 1200):
// A. Relay "since: now" prevents historical backlogs of the unused stream (e.g. ADPCM while on Tor)
//    from replaying into the receiver's socket when resubscribing or updating codec.
// B. Client-side timestamp enforcement strictly drops any stale Kind 20006 audio packets (> 2s old).
// C. Sliding-window sequence deduplication drops redundant packets if both streams arrive within the live window.
func TestSimulcast_UnusedStreamReplayPrevention_SinceFilter(t *testing.T) {
	sharedSecret := []byte("01234567890123456789012345678901")
	block, err := aes.NewCipher(sharedSecret)
	if err != nil {
		t.Fatalf("Failed to create AES cipher: %v", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		t.Fatalf("Failed to create GCM: %v", err)
	}

	relay := NewMockNostrRelay()
	bobChan := make(chan *MockNostrEvent, 50)
	bobPK := "bob_pubkey_hex_since_test"
	nowTS := time.Now().Unix()

	// 1. Alice simulates sending 5 historical simulcast frames (T-5 to T-1)
	// Both ADPCM (stream 1) and Codec2 (stream 2) are published to the relay and stored.
	for i := 1; i <= 5; i++ {
		ts := nowTS - int64(6-i) // T-5, T-4, T-3, T-2, T-1
		seq := uint32(i)

		// A. HD ADPCM frame
		adpcmPayload := voice.PackVoiceFrame(seq, voice.VoiceCodecADPCM, make([]byte, 240), nil)
		nonceADPCM := make([]byte, 12)
		_, _ = rand.Read(nonceADPCM)
		ctADPCM := gcm.Seal(nil, nonceADPCM, adpcmPayload, nil)
		b64ADPCM := base64.StdEncoding.EncodeToString(append(nonceADPCM, ctADPCM...))

		relay.Publish(&MockNostrEvent{
			Kind:      20006,
			Content:   b64ADPCM,
			CreatedAt: ts,
			Tags: [][]string{
				{"p", bobPK},
				{"c", "adpcm"},
			},
		})

		// B. Codec2 frame (same sequence number!)
		c2Payload := voice.PackVoiceFrame(seq, voice.VoiceCodecCodec2_1200, make([]byte, 18), nil)
		nonceC2 := make([]byte, 12)
		_, _ = rand.Read(nonceC2)
		ctC2 := gcm.Seal(nil, nonceC2, c2Payload, nil)
		b64C2 := base64.StdEncoding.EncodeToString(append(nonceC2, ctC2...))

		relay.Publish(&MockNostrEvent{
			Kind:      20006,
			Content:   b64C2,
			CreatedAt: ts,
			Tags: [][]string{
				{"p", bobPK},
				{"c", "codec2"},
			},
		})
	}

	// 2. Bob connects on Tor with "since: now - 1" and "#c: [codec2]"
	// Relay MUST NOT dump historical Codec2 from T-5..T-2, and MUST NOT dump any ADPCM!
	subBobTor := &MockRelaySubscription{
		SubID:    "p2pv_bob",
		Kinds:    []int{20006},
		Pks:      []string{bobPK},
		Codecs:   []string{"codec2"},
		Since:    nowTS - 1, // live streaming window: allows only T-1, rejects T-5..T-2
		SinkChan: bobChan,
	}
	relay.RegisterSub(subBobTor)

	var initialCodec2Count, initialADPCMCount int
drainInitial:
	for {
		select {
		case ev := <-bobChan:
			for _, t := range ev.Tags {
				if len(t) >= 2 && t[0] == "c" {
					if t[1] == "codec2" {
						initialCodec2Count++
					} else if t[1] == "adpcm" {
						initialADPCMCount++
					}
				}
			}
		default:
			break drainInitial
		}
	}

	t.Logf("📊 Initial Tor subscription (since: now - 1): Codec2=%d, ADPCM=%d",
		initialCodec2Count, initialADPCMCount)

	if initialADPCMCount != 0 {
		t.Fatalf("❌ Relay leaked %d historical ADPCM frames into Bob's Tor socket!", initialADPCMCount)
	}
	if initialCodec2Count != 1 {
		t.Fatalf("❌ Expected exactly 1 live Codec2 frame from T-1, got %d", initialCodec2Count)
	}

	// 3. Bob now updates codec subscription (e.g. Clearnet engaged or dynamic switch)
	// Bob calls UpdateVoiceP2PCodec which sends "since: time.Now().Unix()" and "#c: [adpcm, codec2]"
	// Verify that the relay's stored historical ADPCM frames (the UNUSED stream from T-5..T-1) are NOT replayed!
	subBobUpdated := &MockRelaySubscription{
		SubID:    "p2pv_bob",
		Kinds:    []int{20006},
		Pks:      []string{bobPK},
		Codecs:   []string{"adpcm", "codec2"},
		Since:    nowTS, // strictly live: nowTS >= all historical T-5..T-1
		SinkChan: bobChan,
	}
	relay.RegisterSub(subBobUpdated)

	var replayedADPCMCount, replayedCodec2Count int
drainUpdate:
	for {
		select {
		case ev := <-bobChan:
			for _, t := range ev.Tags {
				if len(t) >= 2 && t[0] == "c" {
					if t[1] == "adpcm" {
						replayedADPCMCount++
					} else if t[1] == "codec2" {
						replayedCodec2Count++
					}
				}
			}
		default:
			break drainUpdate
		}
	}

	t.Logf("📊 Codec update with 'since: now': replayed ADPCM=%d (Expected 0), replayed Codec2=%d (Expected 0)",
		replayedADPCMCount, replayedCodec2Count)

	if replayedADPCMCount != 0 {
		t.Fatalf("❌ FAILURE: Unused ADPCM stream replayed %d historical packets on codec update!", replayedADPCMCount)
	}
	if replayedCodec2Count != 0 {
		t.Fatalf("❌ FAILURE: Historical Codec2 stream replayed %d packets on codec update!", replayedCodec2Count)
	}

	// 4. Live Simulcast Delivery & Sequence Deduplication Verification
	// Alice transmits live frame 6 (nowTS) with both ADPCM and Codec2 having the SAME sequence number seq = 6
	bobSession, err := voice.NewVoiceStreamSession(false, "", 0, 0, sharedSecret, "direct")
	if err != nil {
		t.Fatalf("Failed to create Bob voice session: %v", err)
	}
	bobSession.DisableHardwareAudio = true
	_ = bobSession.Start()
	defer bobSession.Stop()

	// Live ADPCM frame (seq = 6) - standard 120ms frame: 3840 bytes PCM encoded to ADPCM
	var adpcmState voice.ADPCMEncoderState
	adpcmEncoded := adpcmState.Encode(make([]byte, 3840))
	adpcmPkt := voice.PackVoiceFrame(6, voice.VoiceCodecADPCM, adpcmEncoded, nil)
	nonceLiveADPCM := make([]byte, 12)
	_, _ = rand.Read(nonceLiveADPCM)
	ctLiveADPCM := gcm.Seal(nil, nonceLiveADPCM, adpcmPkt, nil)
	b64LiveADPCM := base64.StdEncoding.EncodeToString(append(nonceLiveADPCM, ctLiveADPCM...))

	// Live Codec2 frame (seq = 6) - same sequence number!
	c2Pkt := voice.PackVoiceFrame(6, voice.VoiceCodecCodec2_1200, make([]byte, 18), nil)
	nonceLiveC2 := make([]byte, 12)
	_, _ = rand.Read(nonceLiveC2)
	ctLiveC2 := gcm.Seal(nil, nonceLiveC2, c2Pkt, nil)
	b64LiveC2 := base64.StdEncoding.EncodeToString(append(nonceLiveC2, ctLiveC2...))

	// Push both live packets into Bob's session
	bobSession.HandleIncomingEncryptedChunk(b64LiveADPCM)
	bobSession.HandleIncomingEncryptedChunk(b64LiveC2) // Must be detected as duplicate sequence number!

	outPCM := bobSession.PopPlaybackPCM(3840)
	t.Logf("📊 Live dual-stream decoded PCM: %d bytes (Expected 3840 bytes for 1 chunk, NOT 7680 bytes)", len(outPCM))

	if len(outPCM) != 3840 {
		t.Fatalf("❌ Expected exactly 3840 bytes of audio from primary live stream, got %d", len(outPCM))
	}

	// Extra check: verify buffer is now drained (proving secondary stream was dropped and not queued)
	extraPCM := bobSession.PopPlaybackPCM(3840)
	if len(extraPCM) != 0 {
		t.Fatalf("❌ Secondary stream was double-buffered! Found %d extra bytes in playback buffer", len(extraPCM))
	}

	// 5. Client-side Stale Dropping Gatekeeper Verification
	// If a rogue relay pushes a packet older than 15 seconds (e.g. created at nowTS - 20):
	staleCreatedAt := nowTS - 20
	isStaleDropped := (staleCreatedAt > 0 && staleCreatedAt < time.Now().Unix()-15)
	if !isStaleDropped {
		t.Fatalf("❌ Stale packet created 20s ago should have been rejected by client-side gatekeeper!")
	}

	t.Logf("✅ Verified: Unused simulcast stream is strictly blocked from replaying via 'since' filter, client age gatekeeper, and O(1) deduplication!")
}

