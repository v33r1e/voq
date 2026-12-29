package client

import (
	"strings"
	"sync"
	"testing"
	"time"

	"nostr_bbs/pkg/models"
)

// TestReadPool_NonVoiceRestricted verifies that non-read relays receive ONLY voice/signaling
// subscriptions and ZERO text/DM/echo/group/presence subscriptions, while Read Relays (top 1-2)
// receive both non-voice and voice subscriptions.
func TestReadPool_NonVoiceRestricted(t *testing.T) {
	c := &NostrClient{
		Running:         true,
		ChannelID:       "channel_test_123",
		PubKeyBytes:     []byte{0x01, 0x02, 0x03, 0x04, 0x05, 0x06, 0x07, 0x08, 0x01, 0x02, 0x03, 0x04, 0x05, 0x06, 0x07, 0x08, 0x01, 0x02, 0x03, 0x04, 0x05, 0x06, 0x07, 0x08, 0x01, 0x02, 0x03, 0x04, 0x05, 0x06, 0x07, 0x08},
		RelayConns:      make(map[string]*RelayConnection),
		ConnectedRelays: make(map[string]bool),
		NetworkKey:      models.BBS_NETWORK_TAG,
	}

	// Create 4 simulated relays with different latencies
	// r1: 50ms (Read Relay #1)
	// r2: 80ms (Read Relay #2)
	// r3: 150ms (Standby Write/Voice relay)
	// r4: 200ms (Standby Write/Voice relay)
	r1 := NewRelayConnection("wss://fast1.relay", c, nil)
	r1.LatencyMs = 50
	r2 := NewRelayConnection("wss://fast2.relay", c, nil)
	r2.LatencyMs = 80
	r3 := NewRelayConnection("wss://slow3.relay", c, nil)
	r3.LatencyMs = 150
	r4 := NewRelayConnection("wss://slow4.relay", c, nil)
	r4.LatencyMs = 200

	c.RelayConns[r1.URL] = r1
	c.RelayConns[r2.URL] = r2
	c.RelayConns[r3.URL] = r3
	c.RelayConns[r4.URL] = r4

	c.ConnectedRelays[r1.URL] = true
	c.ConnectedRelays[r2.URL] = true
	c.ConnectedRelays[r3.URL] = true
	c.ConnectedRelays[r4.URL] = true

	// Verify SelectReadRelays picks exactly the top 2 lowest-latency relays
	readPool := c.SelectReadRelays(2)
	if len(readPool) != 2 {
		t.Fatalf("expected 2 read relays, got %d", len(readPool))
	}
	if readPool[0] != r1.URL || readPool[1] != r2.URL {
		t.Fatalf("expected read pool [%s, %s], got %v", r1.URL, r2.URL, readPool)
	}

	if !c.IsReadRelay(r1.URL) || !c.IsReadRelay(r2.URL) {
		t.Fatalf("expected r1 and r2 to be recognized as Read Relays")
	}
	if c.IsReadRelay(r3.URL) || c.IsReadRelay(r4.URL) {
		t.Fatalf("expected r3 and r4 to NOT be in the Read Relay pool")
	}

	// Capture requests sent to each relay during SubscribeArea
	var r1Reqs, r2Reqs, r3Reqs, r4Reqs [][]interface{}
	r1.sendRawFunc = func(msg interface{}) error {
		if arr, ok := msg.([]interface{}); ok {
			r1Reqs = append(r1Reqs, arr)
		}
		return nil
	}
	r2.sendRawFunc = func(msg interface{}) error {
		if arr, ok := msg.([]interface{}); ok {
			r2Reqs = append(r2Reqs, arr)
		}
		return nil
	}
	r3.sendRawFunc = func(msg interface{}) error {
		if arr, ok := msg.([]interface{}); ok {
			r3Reqs = append(r3Reqs, arr)
		}
		return nil
	}
	r4.sendRawFunc = func(msg interface{}) error {
		if arr, ok := msg.([]interface{}); ok {
			r4Reqs = append(r4Reqs, arr)
		}
		return nil
	}

	// Run SubscribeArea on all relays
	r1.SubscribeArea(c.ChannelID, c.PubKeyBytes)
	r2.SubscribeArea(c.ChannelID, c.PubKeyBytes)
	r3.SubscribeArea(c.ChannelID, c.PubKeyBytes)
	r4.SubscribeArea(c.ChannelID, c.PubKeyBytes)

	// Verify r3 (standby relay) receives ONLY gvoice_ + one-shot upd_chk_ and ZERO heavy non-voice subscriptions
	for _, req := range r3Reqs {
		if len(req) >= 2 && req[0] == "REQ" {
			subID, _ := req[1].(string)
			if !strings.HasPrefix(subID, "gvoice_") && !strings.HasPrefix(subID, "upd_chk_") {
				t.Fatalf("unexpected non-voice subscription %s sent to standby relay r3: %v", subID, req)
			}
		}
	}
	for _, req := range r4Reqs {
		if len(req) >= 2 && req[0] == "REQ" {
			subID, _ := req[1].(string)
			if !strings.HasPrefix(subID, "gvoice_") && !strings.HasPrefix(subID, "upd_chk_") {
				t.Fatalf("unexpected non-voice subscription %s sent to standby relay r4: %v", subID, req)
			}
		}
	}

	// Verify r3 has only voice + one-shot updater check subs (gvoice_ + upd_chk_)
	r3.mu.Lock()
	if len(r3.activeSubs) != 2 {
		t.Fatalf("expected r3 to have exactly 2 active subs (gvoice_ + upd_chk_), got %d: %v", len(r3.activeSubs), r3.activeSubs)
	}
	for sID := range r3.activeSubs {
		if !strings.HasPrefix(sID, "gvoice_") && !strings.HasPrefix(sID, "upd_chk_") {
			t.Fatalf("expected r3 sub to be gvoice_ or upd_chk_, got %s", sID)
		}
	}
	r3.mu.Unlock()

	// Verify r1 (Read Relay) received DMs (gdm_), echo conferences (gecho_), and voice (gvoice_)
	var r1HasDM, r1HasEcho, r1HasVoice bool
	for _, req := range r1Reqs {
		if len(req) >= 2 && req[0] == "REQ" {
			subID, _ := req[1].(string)
			if strings.HasPrefix(subID, "gdm_") {
				r1HasDM = true
			}
			if strings.HasPrefix(subID, "gecho_") {
				r1HasEcho = true
			}
			if strings.HasPrefix(subID, "gvoice_") {
				r1HasVoice = true
			}
		}
	}
	if !r1HasDM || !r1HasEcho || !r1HasVoice {
		t.Fatalf("expected Read Relay r1 to receive DM (%v), Echo (%v), and Voice (%v)", r1HasDM, r1HasEcho, r1HasVoice)
	}
}

// TestReadPool_EchoUnifiedSubscription verifies that echo conferences use a single REQ (gecho_<pfx>)
// combining #t and #e filters, and NEVER sends a separate gechoe_<pfx> subscription.
func TestReadPool_EchoUnifiedSubscription(t *testing.T) {
	c := &NostrClient{
		Running:         true,
		ChannelID:       "chan_root_id",
		PubKeyBytes:     []byte{0x01, 0x02, 0x03, 0x04, 0x05, 0x06, 0x07, 0x08, 0x01, 0x02, 0x03, 0x04, 0x05, 0x06, 0x07, 0x08, 0x01, 0x02, 0x03, 0x04, 0x05, 0x06, 0x07, 0x08, 0x01, 0x02, 0x03, 0x04, 0x05, 0x06, 0x07, 0x08},
		RelayConns:      make(map[string]*RelayConnection),
		ConnectedRelays: make(map[string]bool),
		NetworkKey:      models.BBS_NETWORK_TAG,
		Area:            "EN.NOSTR.BBS",
	}

	r1 := NewRelayConnection("wss://read.relay", c, nil)
	r1.LatencyMs = 40
	c.RelayConns[r1.URL] = r1
	c.ConnectedRelays[r1.URL] = true

	var reqs [][]interface{}
	r1.sendRawFunc = func(msg interface{}) error {
		if arr, ok := msg.([]interface{}); ok {
			reqs = append(reqs, arr)
		}
		return nil
	}

	r1.SubscribeArea(c.ChannelID, c.PubKeyBytes)

	var gechoSubCount int
	var gechoeSubCount int
	for _, req := range reqs {
		if len(req) >= 2 && req[0] == "REQ" {
			subID, _ := req[1].(string)
			if strings.HasPrefix(subID, "gecho_") {
				gechoSubCount++
				// Verify it has multiple filters combining #t and #e per NIP-01
				hasTFilter := false
				hasEFilter := false
				for i := 2; i < len(req); i++ {
					if fm, ok := req[i].(map[string]interface{}); ok {
						if fm["#t"] != nil {
							hasTFilter = true
						}
						if fm["#e"] != nil {
							hasEFilter = true
						}
					}
				}
				if !hasTFilter || !hasEFilter {
					t.Fatalf("expected gecho subscription to contain both #t and #e filters in unified REQ, got #t=%v, #e=%v", hasTFilter, hasEFilter)
				}
			}
			if strings.HasPrefix(subID, "gechoe_") {
				gechoeSubCount++
			}
		}
	}

	if gechoSubCount != 1 {
		t.Fatalf("expected exactly 1 gecho_ subscription, got %d", gechoSubCount)
	}
	if gechoeSubCount != 0 {
		t.Fatalf("expected 0 gechoe_ subscriptions (double-subscription eliminated), got %d", gechoeSubCount)
	}
}

// TestReadPool_FailoverPromotion verifies that when Primary Read Relay disconnects,
// the standby relay is promoted to Read Relay and non-voice subscriptions are registered.
func TestReadPool_FailoverPromotion(t *testing.T) {
	c := &NostrClient{
		Running:         true,
		ChannelID:       "chan_root_id",
		PubKeyBytes:     []byte{0x01, 0x02, 0x03, 0x04, 0x05, 0x06, 0x07, 0x08, 0x01, 0x02, 0x03, 0x04, 0x05, 0x06, 0x07, 0x08, 0x01, 0x02, 0x03, 0x04, 0x05, 0x06, 0x07, 0x08, 0x01, 0x02, 0x03, 0x04, 0x05, 0x06, 0x07, 0x08},
		RelayConns:      make(map[string]*RelayConnection),
		ConnectedRelays: make(map[string]bool),
		NetworkKey:      models.BBS_NETWORK_TAG,
	}

	r1 := NewRelayConnection("wss://fast.primary.relay", c, nil)
	r1.LatencyMs = 30
	r2 := NewRelayConnection("wss://fast.secondary.relay", c, nil)
	r2.LatencyMs = 60
	r3 := NewRelayConnection("wss://standby.relay", c, nil)
	r3.LatencyMs = 120

	c.RelayConns[r1.URL] = r1
	c.RelayConns[r2.URL] = r2
	c.RelayConns[r3.URL] = r3

	c.ConnectedRelays[r1.URL] = true
	c.ConnectedRelays[r2.URL] = true
	c.ConnectedRelays[r3.URL] = true

	// Simulate mock WebSocket connections so WS != nil
	r1.WS = &WSConn{}
	r2.WS = &WSConn{}
	r3.WS = &WSConn{}

	var r3ReqsMu sync.Mutex
	var r3Reqs [][]interface{}
	r3.sendRawFunc = func(msg interface{}) error {
		if arr, ok := msg.([]interface{}); ok {
			r3ReqsMu.Lock()
			r3Reqs = append(r3Reqs, arr)
			r3ReqsMu.Unlock()
		}
		return nil
	}

	// Initially r3 is standby
	r3.SubscribeArea(c.ChannelID, c.PubKeyBytes)
	r3ReqsMu.Lock()
	for _, req := range r3Reqs {
		if len(req) >= 2 && req[0] == "REQ" {
			subID, _ := req[1].(string)
			if !strings.HasPrefix(subID, "gvoice_") && !strings.HasPrefix(subID, "upd_chk_") {
				r3ReqsMu.Unlock()
				t.Fatalf("r3 should initially be standby, got %s", subID)
			}
		}
	}
	r3ReqsMu.Unlock()

	// Now simulate r1 disconnecting
	c.mu.Lock()
	delete(c.ConnectedRelays, r1.URL)
	c.mu.Unlock()

	// Trigger read relay promotion
	c.PromoteReadRelaysIfNeeded()

	// Allow goroutines to execute
	time.Sleep(50 * time.Millisecond)

	// r3 should now be promoted! It must have received gecho_ and gdm_
	var r3PromotedEcho, r3PromotedDM bool
	r3ReqsMu.Lock()
	for _, req := range r3Reqs {
		if len(req) >= 2 && req[0] == "REQ" {
			subID, _ := req[1].(string)
			if strings.HasPrefix(subID, "gecho_") {
				r3PromotedEcho = true
			}
			if strings.HasPrefix(subID, "gdm_") {
				r3PromotedDM = true
			}
		}
	}
	r3ReqsMu.Unlock()

	if !r3PromotedEcho || !r3PromotedDM {
		t.Fatalf("expected r3 to be promoted to Read Relay with Echo=%v and DM=%v", r3PromotedEcho, r3PromotedDM)
	}
}

// TestReadPool_MeteredNetworkSinceWindow verifies that on a metered network (mobile cellular data),
// fresh profiles look back only 3 days (lookback3d) instead of 30 days.
func TestReadPool_MeteredNetworkSinceWindow(t *testing.T) {
	c := &NostrClient{
		Running:          true,
		ChannelID:        "chan_root_id",
		PubKeyBytes:      []byte{0x01, 0x02, 0x03, 0x04, 0x05, 0x06, 0x07, 0x08, 0x01, 0x02, 0x03, 0x04, 0x05, 0x06, 0x07, 0x08, 0x01, 0x02, 0x03, 0x04, 0x05, 0x06, 0x07, 0x08, 0x01, 0x02, 0x03, 0x04, 0x05, 0x06, 0x07, 0x08},
		RelayConns:       make(map[string]*RelayConnection),
		ConnectedRelays:  make(map[string]bool),
		NetworkKey:       models.BBS_NETWORK_TAG,
		isMeteredNetwork: true, // Metered cellular data mode!
	}

	r1 := NewRelayConnection("wss://read.relay", c, nil)
	r1.LatencyMs = 40
	c.RelayConns[r1.URL] = r1
	c.ConnectedRelays[r1.URL] = true

	var reqs [][]interface{}
	r1.sendRawFunc = func(msg interface{}) error {
		if arr, ok := msg.([]interface{}); ok {
			reqs = append(reqs, arr)
		}
		return nil
	}

	r1.SubscribeArea(c.ChannelID, c.PubKeyBytes)

	nowTS := time.Now().Unix()
	expected3d := nowTS - (3 * 86400)

	var foundEchoSince bool
	for _, req := range reqs {
		if len(req) >= 3 && req[0] == "REQ" {
			subID, _ := req[1].(string)
			if strings.HasPrefix(subID, "gecho_") {
				for i := 2; i < len(req); i++ {
					if fm, ok := req[i].(map[string]interface{}); ok {
						if sinceVal, ok := fm["since"].(int64); ok {
							foundEchoSince = true
							// Must be around 3 days (within 60s), NOT 30 days!
							diff := sinceVal - expected3d
							if diff < -120 || diff > 120 {
								t.Fatalf("expected since in metered mode to be ~3 days ago (%d), got %d (diff=%d)", expected3d, sinceVal, diff)
							}
						}
					}
				}
			}
		}
	}
	if !foundEchoSince {
		t.Fatalf("did not find since in gecho_ filter")
	}
}

// TestReadPool_CoreBBSRelaysNeverDisplacedByVoiceRelays verifies that low-latency ephemeral/WoT
// voice relays (e.g. snort.social, purplerelay.com) never displace core BBS storage relays
// (damus.io, primal.net, nostr.oxtr.dev) in the strict max-2 Read Pool, and that unacked outbound
// events are flushed when a relay reconnects.
func TestReadPool_CoreBBSRelaysNeverDisplacedByVoiceRelays(t *testing.T) {
	c := &NostrClient{
		Running:         true,
		ChannelID:       "chan_root_id",
		PubKeyBytes:     []byte{0x01, 0x02, 0x03, 0x04, 0x05, 0x06, 0x07, 0x08, 0x01, 0x02, 0x03, 0x04, 0x05, 0x06, 0x07, 0x08, 0x01, 0x02, 0x03, 0x04, 0x05, 0x06, 0x07, 0x08, 0x01, 0x02, 0x03, 0x04, 0x05, 0x06, 0x07, 0x08},
		RelayConns:      make(map[string]*RelayConnection),
		ConnectedRelays: make(map[string]bool),
		NetworkKey:      models.BBS_NETWORK_TAG,
		Area:            "EN.NOSTR.BBS",
	}

	// Voice/WoT relays with very low RTT
	rSnort := NewRelayConnection("wss://relay.snort.social", c, nil)
	rSnort.LatencyMs = 40
	rPurple := NewRelayConnection("wss://purplerelay.com", c, nil)
	rPurple.LatencyMs = 50

	// Core BBS storage relays with higher RTT
	rDamus := NewRelayConnection("wss://relay.damus.io", c, nil)
	rDamus.LatencyMs = 220
	rPrimal := NewRelayConnection("wss://relay.primal.net", c, nil)
	rPrimal.LatencyMs = 190
	rOxtr := NewRelayConnection("wss://nostr.oxtr.dev", c, nil)
	rOxtr.LatencyMs = 260

	for _, rc := range []*RelayConnection{rSnort, rPurple, rDamus, rPrimal, rOxtr} {
		rc.WS = &WSConn{}
		c.RelayConns[rc.URL] = rc
		c.ConnectedRelays[rc.URL] = true
	}

	// Verify strictly 2 core BBS relays (lowest RTT: primal 190ms, damus 220ms) are active Read Relays,
	// while the 3rd core relay (oxtr 260ms) is hot standby and voice relays (snort, purple) are excluded.
	activeRead := 0
	for _, rc := range []*RelayConnection{rSnort, rPurple, rDamus, rPrimal, rOxtr} {
		if c.IsReadRelay(rc.URL) {
			activeRead++
		}
	}
	if activeRead != 2 {
		t.Fatalf("expected strictly 2 active Read Relays, got %d", activeRead)
	}
	if !c.IsReadRelay(rPrimal.URL) || !c.IsReadRelay(rDamus.URL) {
		t.Fatalf("expected fastest 2 core BBS relays (primal, damus) to be active Read Relays")
	}
	if c.IsReadRelay(rOxtr.URL) {
		t.Fatalf("expected 3rd core relay (oxtr) to stay standby until failover when primal+damus are online")
	}
	if c.IsReadRelay(rSnort.URL) || c.IsReadRelay(rPurple.URL) {
		t.Fatalf("expected voice/WoT relays (snort, purple) to NOT displace core BBS relays in Read Pool")
	}

	// Simulate primal disconnecting: oxtr (core tier 0) must take slot #2, still never snort/purple
	c.mu.Lock()
	delete(c.ConnectedRelays, rPrimal.URL)
	c.mu.Unlock()
	if !c.IsReadRelay(rDamus.URL) || !c.IsReadRelay(rOxtr.URL) {
		t.Fatalf("expected failover to promote 3rd core relay oxtr alongside damus")
	}
	if c.IsReadRelay(rSnort.URL) || c.IsReadRelay(rPurple.URL) {
		t.Fatalf("expected voice relays to remain excluded even after 1 core relay drops")
	}

	// Verify recent outbound event flush on reconnect for unacknowledged relays
	ev := &models.Event{
		ID:        "abcd1234abcd1234abcd1234abcd1234abcd1234abcd1234abcd1234abcd1234",
		Kind:      42,
		CreatedAt: time.Now().Unix(),
		Content:   "test echomail",
	}
	c.recordRecentOutboundEvent(ev)
	c.RecordRelayEventAck(rPrimal.URL, ev.ID)

	if len(c.GetUnackedRecentOutboundEvents(rPrimal.URL)) != 0 {
		t.Fatalf("expected 0 unacked events for already-acked primal relay")
	}
	if len(c.GetUnackedRecentOutboundEvents(rOxtr.URL)) != 1 {
		t.Fatalf("expected 1 unacked event for reconnecting oxtr relay")
	}

	var flushedCount int
	rOxtr.sendRawFunc = func(msg interface{}) error {
		if arr, ok := msg.([]interface{}); ok && len(arr) >= 2 && arr[0] == "EVENT" {
			flushedCount++
		}
		return nil
	}
	rOxtr.FlushRecentOutboundEvents()
	if flushedCount != 1 {
		t.Fatalf("expected FlushRecentOutboundEvents to send 1 unacked event to oxtr, got %d", flushedCount)
	}
}

// TestReadPool_StrictMaxTwoAndWriteAll verifies that non-voice subscriptions run on at most 2 relays,
// whereas BroadcastEvent sends outbound writes to ALL connected relays (read + standby).
func TestReadPool_StrictMaxTwoAndWriteAll(t *testing.T) {
	c := &NostrClient{
		Running:         true,
		ChannelID:       "chan_root_id",
		PubKeyBytes:     []byte{0x01, 0x02, 0x03, 0x04, 0x05, 0x06, 0x07, 0x08, 0x01, 0x02, 0x03, 0x04, 0x05, 0x06, 0x07, 0x08, 0x01, 0x02, 0x03, 0x04, 0x05, 0x06, 0x07, 0x08, 0x01, 0x02, 0x03, 0x04, 0x05, 0x06, 0x07, 0x08},
		RelayConns:      make(map[string]*RelayConnection),
		ConnectedRelays: make(map[string]bool),
		NetworkKey:      models.BBS_NETWORK_TAG,
		Area:            "EN.NOSTR.BBS",
	}

	urls := []string{
		"wss://relay.damus.io",
		"wss://relay.primal.net",
		"wss://nostr.oxtr.dev",
		"wss://nos.lol",
		"wss://relay.nostr.band",
	}
	rtts := []int{60, 90, 120, 40, 50}

	txCh := make(chan string, 10)
	var conns []*RelayConnection
	for i, u := range urls {
		rc := NewRelayConnection(u, c, nil)
		rc.Running = true
		rc.WS = &WSConn{}
		rc.LatencyMs = rtts[i]
		relayURL := u
		rc.sendRawFunc = func(msg interface{}) error {
			if arr, ok := msg.([]interface{}); ok && len(arr) >= 2 && arr[0] == "EVENT" {
				txCh <- relayURL
			}
			return nil
		}
		c.RelayConns[u] = rc
		c.ConnectedRelays[u] = true
		conns = append(conns, rc)
	}

	readRelaysCount := 0
	for _, rc := range conns {
		rc.SubscribeArea(c.ChannelID, c.PubKeyBytes)
		rc.mu.Lock()
		hasNonVoice := false
		for sID := range rc.activeSubs {
			if !strings.HasPrefix(sID, "gvoice_") && !strings.HasPrefix(sID, "sgv_") && !strings.HasPrefix(sID, "p2pv_") && !strings.HasPrefix(sID, "upd_chk_") {
				hasNonVoice = true
				break
			}
		}
		rc.mu.Unlock()
		if hasNonVoice {
			readRelaysCount++
		}
	}
	if readRelaysCount != 2 {
		t.Fatalf("expected strictly 2 relays with non-voice subscriptions, got %d", readRelaysCount)
	}

	// BroadcastEvent must write to ALL 5 connected relays
	ev := &models.Event{
		ID:        "1111222233334444555566667777888811112222333344445555666677778888",
		Kind:      42,
		CreatedAt: time.Now().Unix(),
		Content:   "write to all test",
	}
	c.BroadcastEvent(ev)

	seenWrite := make(map[string]bool)
	timeout := time.After(2 * time.Second)
	for len(seenWrite) < len(urls) {
		select {
		case u := <-txCh:
			seenWrite[u] = true
		case <-timeout:
			t.Fatalf("expected BroadcastEvent to write to all %d relays, only wrote to %d: %v", len(urls), len(seenWrite), seenWrite)
		}
	}
}

// TestSinceWatermarks_AdvanceOnEOSE verifies that EOSE advances persistent sync watermarks for
// echo, dm, directory, and catalog feeds so subsequent reconnects ask only for recent deltas.
func TestSinceWatermarks_AdvanceOnEOSE(t *testing.T) {
	prof := "eose_since_test_" + time.Now().Format("150405.000000")
	c, err := NewNostrClientWithNetwork(prof, "", false, models.BBS_NETWORK_TAG)
	if err != nil {
		t.Fatalf("NewNostrClientWithNetwork failed: %v", err)
	}
	defer c.Close()

	// Seed an empty subscribed conference + a known updater timestamp
	c.mu.Lock()
	c.AreasList = append(c.AreasList, &models.EchoArea{Name: "QUIET.AREA"})
	c.Area = "QUIET.AREA"
	c.mu.Unlock()

	updTS := time.Now().Unix() - 500
	c.AdvanceUpdateSince(updTS)

	rc := NewRelayConnection("wss://relay.damus.io", c, nil)
	rc.Running = true
	c.RelayConns[rc.URL] = rc
	c.ConnectedRelays[rc.URL] = true

	var reqs [][]interface{}
	rc.sendRawFunc = func(msg interface{}) error {
		if arr, ok := msg.([]interface{}); ok {
			reqs = append(reqs, arr)
		}
		return nil
	}

	// 1. Initial SubscribeArea records subscriptions; simulate EOSE arriving for each
	rc.SubscribeArea(c.ChannelID, c.PubKeyBytes)
	c.NotifyRelayEOSE(rc.URL, "gecho_01020304")
	c.NotifyRelayEOSE(rc.URL, "gdm_01020304")
	c.NotifyRelayEOSE(rc.URL, "gdir_01020304")
	c.NotifyRelayEOSE(rc.URL, "guareas_01020304")

	// 2. Reconnect (reset per-connection flag like connectAndServe does) and re-run SubscribeArea
	reqs = nil
	rc.mu.Lock()
	rc.catalogSynced = false
	rc.mu.Unlock()
	rc.SubscribeArea(c.ChannelID, c.PubKeyBytes)

	nowTS := time.Now().Unix()
	var sawEcho, sawDM, sawDir, sawUpd, sawCatalog bool
	for _, req := range reqs {
		if len(req) < 3 || req[0] != "REQ" {
			continue
		}
		subID, _ := req[1].(string)
		fm, _ := req[2].(map[string]interface{})
		switch {
		case strings.HasPrefix(subID, "gecho_"):
			sawEcho = true
			if s, ok := fm["since"].(int64); !ok || s < nowTS-600 {
				t.Fatalf("expected gecho_ since after EOSE to be within 10m of now (%d), got %v", nowTS, fm["since"])
			}
		case strings.HasPrefix(subID, "gdm_"):
			sawDM = true
			if s, ok := fm["since"].(int64); !ok || s < nowTS-15000 {
				t.Fatalf("expected gdm_ since after EOSE to be ~4h ago (not 7d!), got %v", fm["since"])
			}
		case strings.HasPrefix(subID, "gdir_"):
			sawDir = true
			if s, ok := fm["since"].(int64); !ok || s < nowTS-8000 {
				t.Fatalf("expected gdir_ since after EOSE to be ~2h ago (not 180d!), got %v", fm["since"])
			}
		case strings.HasPrefix(subID, "gupd_"):
			sawUpd = true
			// Kind 30099 is replaceable: a `since` derived from the local watermark
			// (updTS) could hide the only stored release manifest.
			if _, has := fm["since"]; has {
				t.Fatalf("expected gupd_ manifest REQ without since (watermark=%d), got %v", updTS, fm["since"])
			}
		case strings.HasPrefix(subID, "guareas_"):
			sawCatalog = true
		}
	}

	if !sawEcho || !sawDM || !sawDir || !sawUpd {
		t.Fatalf("missing expected REQs on reconnect: echo=%v dm=%v dir=%v upd=%v", sawEcho, sawDM, sawDir, sawUpd)
	}
	if sawCatalog {
		t.Fatalf("expected one-shot guareas_ catalog query to be skipped on reconnect within 12h of EOSE")
	}
}

// TestReadPool_SetLatencyFirstMeasurementPromotes verifies that when a newly connected
// faster relay records its first RTT measurement via SetLatency, it triggers promotion
// into the top-2 read relay pool and downgrades the slowest active read relay.
func TestReadPool_SetLatencyFirstMeasurementPromotes(t *testing.T) {
	c := &NostrClient{
		Running:         true,
		ChannelID:       "chan_root_id",
		PubKeyBytes:     make([]byte, 32),
		RelayConns:      make(map[string]*RelayConnection),
		ConnectedRelays: make(map[string]bool),
		NetworkKey:      models.BBS_NETWORK_TAG,
	}

	r1 := NewRelayConnection("wss://slow.relay", c, nil)
	r1.LatencyMs = 400
	r1.WS = &WSConn{}
	r1.sendRawFunc = func(interface{}) error { return nil }
	r1.activeSubs["gecho_chan_root"] = true

	r2 := NewRelayConnection("wss://med.relay", c, nil)
	r2.LatencyMs = 200
	r2.WS = &WSConn{}
	r2.sendRawFunc = func(interface{}) error { return nil }
	r2.activeSubs["gecho_chan_root"] = true

	r3 := NewRelayConnection("wss://fast.new.relay", c, nil)
	r3.WS = &WSConn{}
	var r3Mu sync.Mutex
	var r3Promoted bool
	r3.sendRawFunc = func(msg interface{}) error {
		if arr, ok := msg.([]interface{}); ok && len(arr) >= 2 && arr[0] == "REQ" {
			if subID, _ := arr[1].(string); strings.HasPrefix(subID, "gecho_") {
				r3Mu.Lock()
				r3Promoted = true
				r3Mu.Unlock()
			}
		}
		return nil
	}

	c.RelayConns[r1.URL] = r1
	c.RelayConns[r2.URL] = r2
	c.RelayConns[r3.URL] = r3
	c.ConnectedRelays[r1.URL] = true
	c.ConnectedRelays[r2.URL] = true
	c.ConnectedRelays[r3.URL] = true

	// First RTT sample on r3 should trigger promotion in background.
	r3.SetLatency(25)

	deadline := time.Now().Add(1 * time.Second)
	for time.Now().Before(deadline) {
		r3Mu.Lock()
		done := r3Promoted
		r3Mu.Unlock()
		if done {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	r3Mu.Lock()
	promoted := r3Promoted
	r3Mu.Unlock()
	if !promoted {
		t.Fatalf("expected r3 to be promoted to active read relay after first SetLatency")
	}

	r1.mu.Lock()
	r1StillEcho := r1.activeSubs["gecho_chan_root"]
	r1.mu.Unlock()
	if r1StillEcho {
		t.Fatalf("expected slow r1 to be downgraded from gecho_ after r3 promotion")
	}
}

// TestReadPool_RecentRejectsDemotesRelay verifies that consecutive OK:false rejections
// penalize a relay's effective score in SelectReadRelays so a healthy relay replaces it.
func TestReadPool_RecentRejectsDemotesRelay(t *testing.T) {
	c := &NostrClient{
		Running:         true,
		RelayConns:      make(map[string]*RelayConnection),
		ConnectedRelays: make(map[string]bool),
	}

	r1 := NewRelayConnection("wss://rejecting.relay", c, nil)
	r1.LatencyMs = 30
	r1.RecentRejects = 2 // +500ms penalty -> effective 530ms

	r2 := NewRelayConnection("wss://healthy1.relay", c, nil)
	r2.LatencyMs = 40

	r3 := NewRelayConnection("wss://healthy2.relay", c, nil)
	r3.LatencyMs = 100

	c.RelayConns[r1.URL] = r1
	c.RelayConns[r2.URL] = r2
	c.RelayConns[r3.URL] = r3
	c.ConnectedRelays[r1.URL] = true
	c.ConnectedRelays[r2.URL] = true
	c.ConnectedRelays[r3.URL] = true

	selected := c.SelectReadRelays(2)
	if len(selected) != 2 {
		t.Fatalf("expected 2 selected relays, got %d", len(selected))
	}
	if selected[0] != r2.URL || selected[1] != r3.URL {
		t.Fatalf("expected rejecting relay to be demoted in favor of [%s, %s], got %v", r2.URL, r3.URL, selected)
	}
}

// TestReadPool_RebalanceHysteresis verifies that small RTT differences (<100ms) do not
// cause flapping, while a significant improvement (>=100ms) triggers rebalancing.
func TestReadPool_RebalanceHysteresis(t *testing.T) {
	c := &NostrClient{
		Running:         true,
		ChannelID:       "chan_root_id",
		PubKeyBytes:     make([]byte, 32),
		RelayConns:      make(map[string]*RelayConnection),
		ConnectedRelays: make(map[string]bool),
		NetworkKey:      models.BBS_NETWORK_TAG,
	}

	r1 := NewRelayConnection("wss://active1.relay", c, nil)
	r1.LatencyMs = 100
	r1.WS = &WSConn{}
	r1.sendRawFunc = func(interface{}) error { return nil }
	r1.activeSubs["sg_group1"] = true

	r2 := NewRelayConnection("wss://active2.relay", c, nil)
	r2.LatencyMs = 120
	r2.WS = &WSConn{}
	r2.sendRawFunc = func(interface{}) error { return nil }
	r2.activeSubs["sg_group1"] = true

	r3 := NewRelayConnection("wss://standby.relay", c, nil)
	r3.LatencyMs = 50 // 70ms faster than r2 (< 100ms hysteresis)
	r3.WS = &WSConn{}
	r3.sendRawFunc = func(interface{}) error { return nil }

	c.RelayConns[r1.URL] = r1
	c.RelayConns[r2.URL] = r2
	c.RelayConns[r3.URL] = r3
	c.ConnectedRelays[r1.URL] = true
	c.ConnectedRelays[r2.URL] = true
	c.ConnectedRelays[r3.URL] = true

	if c.RebalanceReadRelaysIfNeeded() {
		t.Fatalf("expected no rebalance when RTT improvement is 70ms (<100ms hysteresis)")
	}

	// Degrade r2 so r3 is now 110ms faster (>= 100ms hysteresis).
	r2.mu.Lock()
	r2.LatencyMs = 160
	r2.mu.Unlock()

	if !c.RebalanceReadRelaysIfNeeded() {
		t.Fatalf("expected rebalance when RTT improvement is 110ms (>=100ms hysteresis)")
	}

	r2.mu.Lock()
	r2StillSG := r2.activeSubs["sg_group1"]
	r2.mu.Unlock()
	if r2StillSG {
		t.Fatalf("expected degraded r2 to be downgraded from sg_group1 after rebalance")
	}
}

func TestRelayDiscovery_ParseNIP11Document(t *testing.T) {
	validJSON := []byte(`{"supported_nips":[1,11,28,59],"limitation":{"payment_required":false,"auth_required":false,"restricted_writes":false}}`)
	if ok, err := ParseNIP11Document(validJSON); !ok || err != nil {
		t.Fatalf("expected valid NIP-11 document to pass, got ok=%v err=%v", ok, err)
	}

	restrictedCases := []struct {
		name string
		body string
	}{
		{"payment_required", `{"supported_nips":[1,28,59],"limitation":{"payment_required":true}}`},
		{"auth_required", `{"supported_nips":[1,28,59],"limitation":{"auth_required":true}}`},
		{"restricted_writes", `{"supported_nips":[1,28,59],"limitation":{"restricted_writes":true}}`},
		{"missing_nip28", `{"supported_nips":[1,59],"limitation":{}}`},
		{"missing_nip59", `{"supported_nips":[1,28],"limitation":{}}`},
		{"invalid_json", `{not-json`},
	}
	for _, tc := range restrictedCases {
		if ok, _ := ParseNIP11Document([]byte(tc.body)); ok {
			t.Fatalf("expected %s to fail NIP-11 validation", tc.name)
		}
	}
}

func TestRelayDiscovery_FallbackAndCooldown(t *testing.T) {
	c := &NostrClient{
		Running:         true,
		RelayConns:      make(map[string]*RelayConnection),
		ConnectedRelays: make(map[string]bool),
		relayDiscoveryFn: func() []string {
			return []string{
				"wss://127.0.0.1:9999", // must be rejected
				"wss://onion.onion",    // must be rejected
				"wss://fallback1.invalid",
				"wss://fallback2.invalid",
				"wss://fallback3.invalid",
			}
		},
	}

	// 1 healthy + 1 rejecting (>=2 rejects) -> HealthyReadRelayCount() == 1 (< 2)
	rHealthy := NewRelayConnection("wss://healthy.invalid", c, nil)
	rHealthy.LatencyMs = 80
	rRejecting := NewRelayConnection("wss://rejecting.invalid", c, nil)
	rRejecting.LatencyMs = 40
	rRejecting.RecentRejects = 2

	c.RelayConns[rHealthy.URL] = rHealthy
	c.RelayConns[rRejecting.URL] = rRejecting
	c.ConnectedRelays[rHealthy.URL] = true
	c.ConnectedRelays[rRejecting.URL] = true

	if got := c.HealthyReadRelayCount(); got != 1 {
		t.Fatalf("expected HealthyReadRelayCount=1, got %d", got)
	}

	added := c.DiscoverFallbackRelaysIfNeeded()
	// Stop spawned RelayConnections right away so test cleans up cleanly.
	for _, u := range added {
		c.mu.RLock()
		rc := c.RelayConns[u]
		c.mu.RUnlock()
		if rc != nil {
			rc.mu.Lock()
			rc.Running = false
			rc.mu.Unlock()
		}
	}

	if len(added) != 2 {
		t.Fatalf("expected 2 fallback relays added (3 - 1 healthy), got %d: %v", len(added), added)
	}
	if added[0] != "wss://fallback1.invalid" || added[1] != "wss://fallback2.invalid" {
		t.Fatalf("unexpected fallback relays order/filtering: %v", added)
	}

	// Second call within cooldown must return nil immediately.
	if again := c.DiscoverFallbackRelaysIfNeeded(); len(again) != 0 {
		t.Fatalf("expected cooldown to suppress immediate re-discovery, got %v", again)
	}
}

func TestDMLookbackSince_StartupVsReconnect(t *testing.T) {
	nowTS := int64(1_800_000_000)
	lookback7d := nowTS - 7*86400
	lookback30d := nowTS - 30*86400
	dmSyncTS := nowTS - 3600 // 1h ago

	// Startup initial sync (not full sync): 48h window (172800s) relative to dmSyncTS
	gotInitial := computeDMLookbackSince(dmSyncTS, nowTS, lookback7d, lookback30d, false, true)
	wantInitial := dmSyncTS - 172800
	if gotInitial != wantInitial {
		t.Fatalf("initial startup dmLookbackSince = %d, want %d", gotInitial, wantInitial)
	}

	// Subsequent in-session reconnect: 2h window (7200s) relative to dmSyncTS
	gotReconnect := computeDMLookbackSince(dmSyncTS, nowTS, lookback7d, lookback30d, false, false)
	wantReconnect := dmSyncTS - 7200
	if gotReconnect != wantReconnect {
		t.Fatalf("reconnect dmLookbackSince = %d, want %d", gotReconnect, wantReconnect)
	}

	// Full sync: 48h window floored at lookback30d
	oldSyncTS := nowTS - 29*86400
	gotFull := computeDMLookbackSince(oldSyncTS, nowTS, lookback7d, lookback30d, true, false)
	if gotFull != lookback30d {
		t.Fatalf("full sync dmLookbackSince = %d, want lookback30d=%d", gotFull, lookback30d)
	}

	// NostrClient initialDMSyncDone transitions on gdm_ EOSE
	c := &NostrClient{}
	if !c.IsInitialDMSyncPending() {
		t.Fatalf("expected new client to have IsInitialDMSyncPending() == true")
	}
	c.NotifyRelayEOSE("wss://relay.example", "gecho_01020304")
	if !c.IsInitialDMSyncPending() {
		t.Fatalf("expected gecho_ EOSE not to mark initial DM sync done")
	}
	c.NotifyRelayEOSE("wss://relay.example", "gdm_01020304")
	if c.IsInitialDMSyncPending() {
		t.Fatalf("expected gdm_ EOSE to mark initial DM sync done")
	}
}

func TestReadRelaySubscribesPriorityLiveKind1059(t *testing.T) {
	prof := "priority_1059_test_" + time.Now().Format("150405.000000")
	c, err := NewNostrClientWithNetwork(prof, "", false, models.BBS_NETWORK_TAG)
	if err != nil {
		t.Fatalf("NewNostrClientWithNetwork failed: %v", err)
	}
	defer c.Close()

	rc := NewRelayConnection("wss://relay.damus.io", c, nil)
	rc.Running = true
	c.RelayConns[rc.URL] = rc
	c.ConnectedRelays[rc.URL] = true

	var reqs [][]interface{}
	rc.sendRawFunc = func(msg interface{}) error {
		if arr, ok := msg.([]interface{}); ok {
			reqs = append(reqs, arr)
		}
		return nil
	}

	rc.SubscribeArea(c.ChannelID, c.PubKeyBytes)

	nowTS := time.Now().Unix()
	wrapIdx, dmIdx := -1, -1
	for i, req := range reqs {
		if len(req) < 3 || req[0] != "REQ" {
			continue
		}
		subID, _ := req[1].(string)
		fm, _ := req[2].(map[string]interface{})
		if strings.HasPrefix(subID, "gvoice_wrap_") {
			wrapIdx = i
			kinds, _ := fm["kinds"].([]int)
			if len(kinds) != 1 || kinds[0] != models.KIND_GIFT_WRAP {
				t.Fatalf("expected gvoice_wrap_ kinds=[1059], got %v", fm["kinds"])
			}
			if lim, ok := fm["limit"].(int); !ok || lim != 30 {
				t.Fatalf("expected gvoice_wrap_ limit=30, got %v", fm["limit"])
			}
			if s, ok := fm["since"].(int64); !ok || s < nowTS-180 || s > nowTS-60 {
				t.Fatalf("expected gvoice_wrap_ since ~now-120 (%d), got %v", nowTS-120, fm["since"])
			}
		} else if strings.HasPrefix(subID, "gdm_") {
			dmIdx = i
		}
	}

	if wrapIdx == -1 {
		t.Fatalf("expected gvoice_wrap_ subscription to be registered on read relay")
	}
	if dmIdx == -1 || wrapIdx > dmIdx {
		t.Fatalf("expected gvoice_wrap_ (idx=%d) to be registered before gdm_ (idx=%d)", wrapIdx, dmIdx)
	}
}




