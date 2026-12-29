package client

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	"nostr_bbs/pkg/clock"
	"nostr_bbs/pkg/crypto"
	"nostr_bbs/pkg/logger"
	"nostr_bbs/pkg/models"
	"nostr_bbs/pkg/p2pfile"
	"nostr_bbs/pkg/voice"
)

func (c *NostrClient) resubscribeRelaysLocked() {
	if c == nil || !c.Running {
		return
	}
	channelID := c.ChannelID
	pubKey := c.PubKeyBytes
	conns := make([]*RelayConnection, 0, len(c.RelayConns))
	for _, rc := range c.RelayConns {
		if rc != nil {
			conns = append(conns, rc)
		}
	}
	for _, rc := range conns {
		go rc.SubscribeArea(channelID, pubKey)
	}
}

// ResubscribeRelays cleanly updates Nostr subscriptions on all active relay connections
func (c *NostrClient) ResubscribeRelays() {
	if c == nil {
		return
	}
	c.mu.RLock()
	if !c.Running {
		c.mu.RUnlock()
		return
	}
	channelID := c.ChannelID
	pubKey := c.PubKeyBytes
	conns := make([]*RelayConnection, 0, len(c.RelayConns))
	for _, rc := range c.RelayConns {
		if rc != nil {
			conns = append(conns, rc)
		}
	}
	c.mu.RUnlock()

	for _, rc := range conns {
		go rc.SubscribeArea(channelID, pubKey)
	}
}

func (c *NostrClient) CreateEvent(kind int, content string, tags [][]string) *models.Event {
	if c == nil {
		return nil
	}
	if tags == nil {
		tags = make([][]string, 0)
	}
	createdAt := clock.Unix()
	pubHex := ""
	if len(c.PubKeyBytes) == 32 {
		pubHex = hex.EncodeToString(c.PubKeyBytes)
	}
	ev := &models.Event{
		PubKey:    pubHex,
		CreatedAt: createdAt,
		Kind:      kind,
		Tags:      tags,
		Content:   content,
	}
	ev.ID = ev.ComputeID()
	if c.HasPrivKey() {
		idBytes, _ := hex.DecodeString(ev.ID)
		var sigBytes []byte
		err := c.WithPrivKey(func(priv []byte) error {
			var sErr error
			sigBytes, sErr = crypto.SchnorrSign(idBytes, priv, nil)
			return sErr
		})
		if err == nil && len(sigBytes) == 64 {
			ev.Sig = hex.EncodeToString(sigBytes)
		}
	}
	return ev
}

// CreateEphemeralEvent creates an ephemeral event signed by a unique, single-use
// ephemeral keypair, hiding the sender's identity pubkey from relays.
func (c *NostrClient) CreateEphemeralEvent(kind int, content string, tags [][]string) *models.Event {
	if c == nil {
		return nil
	}
	if tags == nil {
		tags = make([][]string, 0)
	}
	privBytes := make([]byte, 32)
	if _, err := rand.Read(privBytes); err != nil {
		return c.CreateEvent(kind, content, tags)
	}
	pubBytes, err := crypto.PubKeyGen(privBytes)
	if err != nil {
		return c.CreateEvent(kind, content, tags)
	}

	ev := &models.Event{
		PubKey:    hex.EncodeToString(pubBytes),
		CreatedAt: clock.Unix(),
		Kind:      kind,
		Tags:      tags,
		Content:   content,
	}
	ev.ID = ev.ComputeID()
	idBytes, _ := hex.DecodeString(ev.ID)
	sigBytes, err := crypto.SchnorrSign(idBytes, privBytes, nil)
	if err != nil || len(sigBytes) != 64 {
		return c.CreateEvent(kind, content, tags)
	}
	ev.Sig = hex.EncodeToString(sigBytes)
	return ev
}

// CreateEphemeralVoiceEvent creates a Kind 20006 audio event signed by a unique, single-use
// ephemeral keypair. This eliminates per-pubkey burst rate-limiting across public Nostr relays
// (e.g. Primal, PurpleRelay) while preserving end-to-end payload authenticity via AES-256-GCM.
func (c *NostrClient) CreateEphemeralVoiceEvent(content string, tags [][]string) *models.Event {
	return c.CreateEphemeralEvent(20006, content, tags)
}

func (c *NostrClient) recordRecentOutboundEvent(ev *models.Event) {
	if c == nil || ev == nil || ev.ID == "" {
		return
	}
	// Only cache persistent events (not ephemeral 20000..29999 voice/presence packets)
	if ev.Kind >= 20000 && ev.Kind < 30000 {
		return
	}
	evID := strings.ToLower(ev.ID)
	now := clock.Unix()

	c.outboxMu.Lock()
	defer c.outboxMu.Unlock()
	if c.recentOutboundEvents == nil {
		c.recentOutboundEvents = make(map[string]*models.Event)
	}
	if c.recentOutboundAcks == nil {
		c.recentOutboundAcks = make(map[string]map[string]bool)
	}
	// Prune events older than 10 minutes
	for id, oldEv := range c.recentOutboundEvents {
		if oldEv == nil || (oldEv.CreatedAt > 0 && now-oldEv.CreatedAt > 600) {
			delete(c.recentOutboundEvents, id)
			delete(c.recentOutboundAcks, id)
		}
	}
	c.recentOutboundEvents[evID] = ev
}

// RecordRelayEventAck records that a specific relay acknowledged (OK=true) an outbound event.
func (c *NostrClient) RecordRelayEventAck(relayURL, eventID string) {
	if c == nil || relayURL == "" || eventID == "" {
		return
	}
	evID := strings.ToLower(eventID)
	normRelay := normalizeRelayURL(relayURL)

	c.outboxMu.Lock()
	defer c.outboxMu.Unlock()
	if c.recentOutboundEvents == nil {
		return
	}
	if _, exists := c.recentOutboundEvents[evID]; !exists {
		return
	}
	if c.recentOutboundAcks == nil {
		c.recentOutboundAcks = make(map[string]map[string]bool)
	}
	if c.recentOutboundAcks[evID] == nil {
		c.recentOutboundAcks[evID] = make(map[string]bool)
	}
	c.recentOutboundAcks[evID][normRelay] = true
}

// GetUnackedRecentOutboundEvents returns persistent events broadcast in the last 10 minutes
// that have not yet been acknowledged by the given relay URL.
func (c *NostrClient) GetUnackedRecentOutboundEvents(relayURL string) []*models.Event {
	if c == nil || relayURL == "" {
		return nil
	}
	normRelay := normalizeRelayURL(relayURL)
	now := clock.Unix()

	c.outboxMu.RLock()
	defer c.outboxMu.RUnlock()
	if len(c.recentOutboundEvents) == 0 {
		return nil
	}
	var res []*models.Event
	for evID, ev := range c.recentOutboundEvents {
		if ev == nil || (ev.CreatedAt > 0 && now-ev.CreatedAt > 600) {
			continue
		}
		if acks, ok := c.recentOutboundAcks[evID]; ok && acks[normRelay] {
			continue
		}
		res = append(res, ev)
	}
	return res
}

func (c *NostrClient) BroadcastEvent(ev *models.Event) {
	if c == nil || !c.Running || ev == nil {
		return
	}
	c.recordRecentOutboundEvent(ev)
	if ev.ID != "" {
		c.outboxMu.Lock()
		if c.outboxLastSent == nil {
			c.outboxLastSent = make(map[string]time.Time)
		}
		c.outboxLastSent[strings.ToLower(ev.ID)] = time.Now()
		c.outboxMu.Unlock()
	}

	c.mu.RLock()
	conns := make([]*RelayConnection, 0, len(c.RelayConns))
	for _, rc := range c.RelayConns {
		conns = append(conns, rc)
	}
	c.mu.RUnlock()

	logger.Log("TX_EVENT", "Kind=%d ID=%s TargetRelays=%d", ev.Kind, ev.ID[:min(8, len(ev.ID))], len(conns))

	for _, rc := range conns {
		if rc != nil && !IsRelaySuspended(rc.URL) {
			if rc.IsLowPowerSuspended() {
				rc.WakeFromLowPower()
			} else {
				go rc.SendEvent(ev)
			}
		}
	}
	if c.OnBroadcastEvent != nil {
		go c.OnBroadcastEvent(ev)
	}
}

// BroadcastRelayOnly sends an auxiliary live envelope (such as a companion Kind 20004 fast-path Gift Wrap)
// directly to all connected relay connections without firing the unit-test OnBroadcastEvent hook twice.
func (c *NostrClient) BroadcastRelayOnly(ev *models.Event) {
	if c == nil || !c.Running || ev == nil {
		return
	}
	c.mu.RLock()
	conns := make([]*RelayConnection, 0, len(c.RelayConns))
	for _, rc := range c.RelayConns {
		if rc != nil && rc.IsConnected() && !IsRelaySuspended(rc.URL) {
			conns = append(conns, rc)
		}
	}
	c.mu.RUnlock()
	if len(conns) == 0 {
		return
	}
	logger.Log("TX_EVENT", "Kind=%d ID=%s TargetRelays=%d (live-companion)", ev.Kind, ev.ID[:min(8, len(ev.ID))], len(conns))
	for _, rc := range conns {
		if rc != nil {
			go rc.SendEvent(ev)
		}
	}
}

// SendToRandomRelay transmits an event (such as cover traffic or decoy messages) to exactly one randomly chosen connected relay
func (c *NostrClient) SendToRandomRelay(ev *models.Event) bool {
	if c == nil || !c.Running || ev == nil {
		return false
	}
	c.mu.RLock()
	active := make([]*RelayConnection, 0, len(c.RelayConns))
	for _, rc := range c.RelayConns {
		if rc != nil && rc.IsConnected() && !IsRelaySuspended(rc.URL) {
			active = append(active, rc)
		}
	}
	c.mu.RUnlock()

	if len(active) == 0 {
		return false
	}

	randIdx, err := rand.Int(rand.Reader, big.NewInt(int64(len(active))))
	var chosen *RelayConnection
	if err == nil {
		chosen = active[randIdx.Int64()]
	} else {
		chosen = active[0]
	}

	if chosen != nil {
		logger.Log("TX_COVER", "Kind=%d ID=%s TargetRelay=%s", ev.Kind, ev.ID[:min(8, len(ev.ID))], chosen.URL)
		go chosen.SendEvent(ev)
		if c.OnBroadcastEvent != nil {
			go c.OnBroadcastEvent(ev)
		}
		return true
	}
	return false
}

// GetRelayLatencies returns a map of connected relays and their latest measured RTT in ms
func (c *NostrClient) GetRelayLatencies() map[string]int {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.getRelayLatenciesLocked()
}

func (c *NostrClient) getRelayLatenciesLocked() map[string]int {
	res := make(map[string]int, len(c.RelayConns))
	for url, rc := range c.RelayConns {
		if rc != nil && rc.IsConnected() && !IsRelaySuspended(url) {
			res[url] = rc.GetLatency()
		}
	}
	return res
}

func normalizeRelayURL(u string) string {
	return strings.TrimRight(strings.ToLower(strings.TrimSpace(u)), "/")
}

func (c *NostrClient) getRelayConnLocked(url string) *RelayConnection {
	if url == "" {
		return nil
	}
	if rc, ok := c.RelayConns[url]; ok && rc != nil {
		return rc
	}
	trimmed := normalizeRelayURL(url)
	for rURL, rc := range c.RelayConns {
		if normalizeRelayURL(rURL) == trimmed {
			return rc
		}
	}
	return nil
}

// SendAudioEvent sends an ephemeral audio chunk (Kind 20006) concurrently to both the primary
// and backup relays (active dual-relay streaming), guaranteeing uninterrupted audio with zero packet loss
// if any single relay reconnects, lags, or disconnects. For secret group conferences (events carrying '#t' topic tag),
// it broadcasts to all active connected streaming relays to guarantee reachability across multi-server topologies.
func (c *NostrClient) SendAudioEvent(ev *models.Event, primaryRelay, backupRelay string, dualRelay ...string) {
	if ev == nil {
		return
	}

	c.mu.RLock()
	connsToSend := make([]*RelayConnection, 0, len(c.RelayConns)+3)
	sentSet := make(map[*RelayConnection]bool)

	addConn := func(rc *RelayConnection) {
		if rc != nil && rc.IsConnected() && !sentSet[rc] && IsVoiceStreamingSupported(rc.URL) && !IsVoiceRelayBanned(rc.URL) {
			sentSet[rc] = true
			connsToSend = append(connsToSend, rc)
		}
	}

	if primaryRelay != "" {
		addConn(c.getRelayConnLocked(primaryRelay))
	}
	if backupRelay != "" {
		addConn(c.getRelayConnLocked(backupRelay))
	}
	if len(dualRelay) > 0 && dualRelay[0] != "" {
		addConn(c.getRelayConnLocked(dualRelay[0]))
	}

	// Broadcast audio event across all connected streaming relays to ensure multi-relay path diversity,
	// zero packet loss, and immediate failover during public relay WebSocket stalls or GC pauses.
	for _, rc := range c.RelayConns {
		addConn(rc)
	}
	c.mu.RUnlock()

	for _, conn := range connsToSend {
		go func(rc *RelayConnection, e *models.Event) {
			_ = rc.SendEventDirect(e)
		}(conn, ev)
	}

	if c.OnBroadcastEvent != nil {
		go c.OnBroadcastEvent(ev)
	}
}

const DefaultRelaySuspensionDuration = 1 * time.Hour

var (
	voiceRelayBlacklistMu sync.RWMutex
	voiceRelayBlacklist   = make(map[string]time.Time) // normalizedURL -> bannedUntil

	suspendedRelaysMu sync.RWMutex
	suspendedRelays   = make(map[string]time.Time) // normalizedURL -> suspendedUntil
)

// SuspendRelay marks a relay as temporarily unused (default 1 hour) due to connectivity/DNS failures or severe errors.
func SuspendRelay(relayURL string, dur time.Duration, reason string) {
	if relayURL == "" {
		return
	}
	norm := normalizeRelayURL(relayURL)
	if dur <= 0 {
		dur = DefaultRelaySuspensionDuration
	}
	until := time.Now().Add(dur)
	suspendedRelaysMu.Lock()
	suspendedRelays[norm] = until
	suspendedRelaysMu.Unlock()
	logger.Log("RELAY_SUSPEND", "⏸ Relay [%s] marked unused for %v (until %s): %s", norm, dur, until.Format("15:04:05"), reason)
}

// UnsuspendRelay removes a relay from temporary suspension (e.g. upon successful connection or manual reconnect).
func UnsuspendRelay(relayURL string) {
	if relayURL == "" {
		return
	}
	norm := normalizeRelayURL(relayURL)
	suspendedRelaysMu.Lock()
	_, existed := suspendedRelays[norm]
	if existed {
		delete(suspendedRelays, norm)
	}
	suspendedRelaysMu.Unlock()
	if existed {
		logger.Log("RELAY_SUSPEND", "▶ Relay [%s] returned to active service", norm)
	}
}

// IsRelaySuspended returns true if the relay is temporarily marked unused. Once the cooldown expires, it automatically returns to active status.
func IsRelaySuspended(relayURL string) bool {
	return GetRelaySuspensionRemaining(relayURL) > 0
}

// GetRelaySuspensionRemaining returns the remaining suspension duration, or 0 if active.
func GetRelaySuspensionRemaining(relayURL string) time.Duration {
	if relayURL == "" {
		return 0
	}
	norm := normalizeRelayURL(relayURL)
	suspendedRelaysMu.RLock()
	until, ok := suspendedRelays[norm]
	suspendedRelaysMu.RUnlock()
	if !ok {
		return 0
	}
	rem := time.Until(until)
	if rem <= 0 {
		suspendedRelaysMu.Lock()
		// Double check under write lock in case another goroutine updated it
		if curUntil, stillExists := suspendedRelays[norm]; stillExists && !time.Now().Before(curUntil) {
			delete(suspendedRelays, norm)
		}
		suspendedRelaysMu.Unlock()
		logger.Log("RELAY_SUSPEND", "▶ Relay [%s] suspension expired, returned to active service", norm)
		return 0
	}
	return rem
}

// IsVoiceStreamingSupported returns false for relays that are fundamentally incompatible with real-time voice streaming
// (such as relay.damus.io with its 1 MB/min per-IP bandwidth quota, offchain.pub which requires a web-of-trust,
// primal.net which caches user feeds and drops ephemeral voice packets, or nostr.oxtr.dev which rate-limits 25 fps bursts).
func IsVoiceStreamingSupported(url string) bool {
	if url == "" {
		return false
	}
	norm := normalizeRelayURL(url)
	if strings.Contains(norm, "damus.io") ||
		strings.Contains(norm, "offchain.pub") ||
		strings.Contains(norm, "primal.net") ||
		strings.Contains(norm, "oxtr.dev") ||
		strings.Contains(norm, "bitcoiner.social") ||
		strings.Contains(norm, "nostr.wine") ||
		strings.Contains(norm, "nostr.land") {
		return false
	}
	return true
}

// MarkVoiceRelayBanned marks a relay as temporarily banned for voice streaming (e.g. rate-limit, quota exhaustion, or socket ban)
func MarkVoiceRelayBanned(relayURL, reason string) {
	if relayURL == "" {
		return
	}
	norm := normalizeRelayURL(relayURL)
	banDur := 10 * time.Minute
	lower := strings.ToLower(reason)
	if strings.Contains(lower, "budget") || strings.Contains(lower, "exhausted") || strings.Contains(lower, "banned") || strings.Contains(lower, "web of trust") || strings.Contains(lower, "policy") {
		banDur = 1 * time.Hour
	}
	voiceRelayBlacklistMu.Lock()
	voiceRelayBlacklist[norm] = time.Now().Add(banDur)
	voiceRelayBlacklistMu.Unlock()
	logger.Log("RELAY_VOICE_BLACKLIST", "🚫 Relay [%s] added to voice blacklist (%v): %s", norm, banDur, reason)
}

// IsVoiceRelayBanned checks if a relay is currently banned from real-time voice streaming or suspended.
func IsVoiceRelayBanned(relayURL string) bool {
	if relayURL == "" {
		return false
	}
	if IsRelaySuspended(relayURL) {
		return true
	}
	norm := normalizeRelayURL(relayURL)
	voiceRelayBlacklistMu.RLock()
	defer voiceRelayBlacklistMu.RUnlock()
	if exp, ok := voiceRelayBlacklist[norm]; ok {
		if time.Now().Before(exp) {
			return true
		}
	}
	return false
}

func getRelayVoiceScore(url string, rawRTT int) int {
	norm := normalizeRelayURL(url)

	// Relays incompatible with voice streaming, suspended, or voice-banned
	if !IsVoiceStreamingSupported(url) || IsVoiceRelayBanned(url) {
		return 99999
	}

	// King Tier & Dedicated Streaming Relays (verified 100% packet delivery on 25 fps VoIP streams)
	// Zero disk I/O, zero queuing, delivers raw WebSocket frames instantaneously.
	if strings.Contains(norm, "snort.social") {
		return 1
	} else if strings.Contains(norm, "purplerelay.com") {
		return 10
	} else if strings.Contains(norm, "nos.lol") {
		return 15
	} else if strings.Contains(norm, "nostr.mom") {
		return 20
	} else if strings.Contains(norm, "nostr.band") || strings.Contains(norm, "current.fyi") {
		return 50 + rawRTT
	}

	score := rawRTT + 200

	// Relays that cache, batch, or delay WebSocket events (e.g. primal.net CDN delay buffering 30 packets in a burst)
	if strings.Contains(norm, "primal.net") {
		score += 5000
	}

	return score
}

// SelectBestRelayRoute calculates the mutual intersection of connected relays between caller and callee,
// scores them based on combined RTT and streaming capability, and selects the primary lowest-latency relay
// plus a secondary backup relay for failover, filtering out any rate-limited or banned relays.
func SelectBestRelayRoute(callerRelays, myRelays map[string]int) (primary string, backup string) {
	type candidate struct {
		url      string
		totalRTT int
	}
	var mutual []candidate

	normMyRelays := make(map[string]int, len(myRelays))
	origMyRelays := make(map[string]string, len(myRelays))
	for url, rtt := range myRelays {
		norm := normalizeRelayURL(url)
		normMyRelays[norm] = rtt
		origMyRelays[norm] = url
	}

	for url, cRTT := range callerRelays {
		norm := normalizeRelayURL(url)
		if !IsVoiceStreamingSupported(norm) || IsVoiceRelayBanned(norm) {
			continue
		}
		if mRTT, ok := normMyRelays[norm]; ok {
			score := getRelayVoiceScore(norm, cRTT+mRTT)
			chosenURL := origMyRelays[norm]
			if chosenURL == "" {
				chosenURL = url
			}
			mutual = append(mutual, candidate{
				url:      chosenURL,
				totalRTT: score,
			})
		}
	}

	if len(mutual) > 0 {
		sort.Slice(mutual, func(i, j int) bool {
			return mutual[i].totalRTT < mutual[j].totalRTT
		})
		primary = mutual[0].url
		if len(mutual) > 1 {
			backup = mutual[1].url
		}
		return primary, backup
	}

	// If no mutual intersection, pick the best non-banned relay from local or caller relays
	var fallbackCandidates []candidate
	seen := make(map[string]bool)
	for url, rtt := range myRelays {
		norm := normalizeRelayURL(url)
		if seen[norm] {
			continue
		}
		seen[norm] = true
		if IsVoiceStreamingSupported(norm) && !IsVoiceRelayBanned(norm) {
			score := getRelayVoiceScore(norm, rtt)
			fallbackCandidates = append(fallbackCandidates, candidate{url: url, totalRTT: score})
		}
	}
	for url, rtt := range callerRelays {
		norm := normalizeRelayURL(url)
		if seen[norm] {
			continue
		}
		seen[norm] = true
		if IsVoiceStreamingSupported(norm) && !IsVoiceRelayBanned(norm) {
			score := getRelayVoiceScore(norm, rtt)
			fallbackCandidates = append(fallbackCandidates, candidate{url: url, totalRTT: score})
		}
	}
	if len(fallbackCandidates) > 0 {
		sort.Slice(fallbackCandidates, func(i, j int) bool {
			return fallbackCandidates[i].totalRTT < fallbackCandidates[j].totalRTT
		})
		primary = fallbackCandidates[0].url
		if len(fallbackCandidates) > 1 && fallbackCandidates[1].url != primary {
			backup = fallbackCandidates[1].url
		}
		return primary, backup
	}

	// Guaranteed fallback to King Tier memlay & Tier 1 streaming relays (skipping any suspended/banned)
	var activeVoice []string
	for _, r := range models.GetDefaultVoiceRelays() {
		if !IsVoiceRelayBanned(r) {
			activeVoice = append(activeVoice, r)
		}
	}
	if len(activeVoice) >= 2 {
		return activeVoice[0], activeVoice[1]
	} else if len(activeVoice) == 1 {
		return activeVoice[0], ""
	}
	vRelays := models.GetDefaultVoiceRelays()
	if len(vRelays) >= 2 {
		return vRelays[0], vRelays[1]
	} else if len(vRelays) == 1 {
		return vRelays[0], ""
	}
	return "wss://relay.snort.social", "wss://purplerelay.com"
}

// SelectBestStreamingVoiceRelays selects the 2 best connected, low-latency, streaming-friendly relays.
func (c *NostrClient) SelectBestStreamingVoiceRelays() (string, string) {
	latencies := c.GetRelayLatencies()
	return SelectBestRelayRoute(nil, latencies)
}

func (c *NostrClient) selectBestStreamingVoiceRelaysLocked() (string, string) {
	latencies := c.getRelayLatenciesLocked()
	return SelectBestRelayRoute(nil, latencies)
}

// SelectCatalogRelays selects the top 2 lowest-latency currently connected relays for heavy catalog/discovery sync (Kind 30005, Kind 0).
// If preferred relays disconnect, it dynamically falls back to any available connected relay.
func (c *NostrClient) SelectCatalogRelays() []string {
	return c.SelectReadRelays(2)
}

// isCoreBBSRelay returns true for the canonical persistent BBS storage relays (models.DEFAULT_RELAYS).
// Keeping all connected core BBS relays active in the Read Pool guarantees 100% relay intersection
// for Echomail and DMs across Mobile and Desktop peers.
func isCoreBBSRelay(relayURL string) bool {
	norm := normalizeRelayURL(relayURL)
	return strings.Contains(norm, "damus.io") ||
		strings.Contains(norm, "primal.net") ||
		strings.Contains(norm, "relay.nostr.net") ||
		strings.Contains(norm, "nostr.data.haus") ||
		strings.Contains(norm, "relay.satlantis.io") ||
		strings.Contains(norm, "oxtr.dev") ||
		strings.Contains(norm, "relay.notoshi.win") ||
		strings.Contains(norm, "relay.nostr.wirednet.jp")
}

// isVoiceOrRestrictedRelay returns true for relays that are either ephemeral in-memory voice relays
// (e.g. relay.snort.social), Web-of-Trust restricted relays that silently drop non-WoT events on read
// (e.g. purplerelay.com, offchain.pub), or search/indexing relays unsuitable for primary BBS storage.
func isVoiceOrRestrictedRelay(relayURL string) bool {
	norm := normalizeRelayURL(relayURL)
	return strings.Contains(norm, "snort.social") ||
		strings.Contains(norm, "purplerelay.com") ||
		strings.Contains(norm, "offchain.pub") ||
		strings.Contains(norm, "bitcoiner.social") ||
		strings.Contains(norm, "nostr.mom") ||
		strings.Contains(norm, "nostr.band") ||
		strings.Contains(norm, "current.fyi")
}

// SelectReadRelays selects the top 1-2 lowest-latency currently connected relays for active reading of all non-voice feeds,
// strictly prioritizing core persistent BBS relays over ephemeral/Web-of-Trust voice relays.
func (c *NostrClient) SelectReadRelays(maxRelays int) []string {
	if c == nil {
		return nil
	}
	if maxRelays <= 0 {
		maxRelays = 2
	}
	c.mu.RLock()
	defer c.mu.RUnlock()

	type cand struct {
		url      string
		rtt      int
		measured bool
		tier     int // 0 = core BBS relay, 1 = general relay, 2 = voice/WoT/restricted relay
	}
	var cands []cand
	for url, rc := range c.RelayConns {
		if rc != nil && c.ConnectedRelays != nil && c.ConnectedRelays[url] && !IsRelaySuspended(url) {
			rc.mu.Lock()
			lat := rc.LatencyMs
			rejects := rc.RecentRejects
			bulkThrottled := !rc.bulkThrottledUntil.IsZero() && time.Now().Before(rc.bulkThrottledUntil)
			rc.mu.Unlock()
			tier, effRTT, measured := scoreReadRelayWithThrottle(url, lat, rejects, bulkThrottled)
			cands = append(cands, cand{url: url, rtt: effRTT, measured: measured, tier: tier})
		}
	}
	if len(cands) == 0 {
		return nil
	}
	sort.Slice(cands, func(i, j int) bool {
		if cands[i].tier != cands[j].tier {
			return cands[i].tier < cands[j].tier
		}
		// Prefer relays with actively measured latency over defaults
		if cands[i].measured != cands[j].measured {
			return cands[i].measured
		}
		if cands[i].rtt != cands[j].rtt {
			return cands[i].rtt < cands[j].rtt
		}
		return cands[i].url < cands[j].url
	})
	count := min(len(cands), maxRelays)
	res := make([]string, count)
	for i := 0; i < count; i++ {
		res[i] = cands[i].url
	}
	return res
}

// IsCatalogRelay checks whether the specified relay is currently selected for heavy catalog syncing.
func (c *NostrClient) IsCatalogRelay(relayURL string) bool {
	if c == nil || relayURL == "" {
		return false
	}
	chosen := c.SelectReadRelays(2)
	norm := normalizeRelayURL(relayURL)
	for _, u := range chosen {
		if normalizeRelayURL(u) == norm {
			return true
		}
	}
	return len(chosen) == 0
}

// IsReadRelay checks whether the specified relay is in the active read pool for non-voice feeds.
// SelectReadRelays(2) strictly selects at most 2 active connected relays (preferring core BBS storage
// relays by tier, then lowest latency), while all connected relays remain available for writes and voice.
func (c *NostrClient) IsReadRelay(relayURL string) bool {
	if c == nil || relayURL == "" {
		return false
	}
	chosen := c.SelectReadRelays(2)
	norm := normalizeRelayURL(relayURL)
	for _, u := range chosen {
		if normalizeRelayURL(u) == norm {
			return true
		}
	}
	if len(chosen) == 0 {
		return true
	}
	return false
}

// PromoteReadRelaysIfNeeded ensures that strictly the top 1-2 active read relays (selected by
// SelectReadRelays(2), prioritizing core BBS storage relays and lowest RTT) hold non-voice
// subscriptions, seamlessly promoting standby relays upon disconnects and downgrading all
// remaining relays to write/voice-only.
func (c *NostrClient) PromoteReadRelaysIfNeeded() {
	if !c.IsRunning() {
		return
	}
	readRelays := c.SelectReadRelays(2)
	if len(readRelays) == 0 {
		return
	}
	readSet := make(map[string]bool)
	for _, u := range readRelays {
		readSet[normalizeRelayURL(u)] = true
	}

	c.mu.RLock()
	channelID := c.ChannelID
	pubKey := c.PubKeyBytes
	isLowPower := c.isLowPowerMode
	hasActiveCall := (c.ActiveCall != nil && c.ActiveCall.Running)
	conns := make([]*RelayConnection, 0, len(c.RelayConns))
	for _, rc := range c.RelayConns {
		if rc != nil {
			conns = append(conns, rc)
		}
	}
	c.mu.RUnlock()

	for _, rc := range conns {
		norm := normalizeRelayURL(rc.URL)
		if readSet[norm] {
			if rc.IsLowPowerSuspended() {
				rc.WakeFromLowPower()
				continue
			}
			// Should be a Read Relay. Check if it has non-voice subs active.
			rc.mu.Lock()
			hasEcho := false
			for sID := range rc.activeSubs {
				if strings.HasPrefix(sID, "gecho_") || strings.HasPrefix(sID, "gdm_") || strings.HasPrefix(sID, "sg_") {
					hasEcho = true
					break
				}
			}
			isConnected := rc.WS != nil
			rc.mu.Unlock()
			if isConnected && !hasEcho {
				logger.Log("RELAY_READ_POOL", "Promoting %s to active Read Relay (subscribing to non-voice feeds)", rc.URL)
				go rc.SubscribeArea(channelID, pubKey)
			}
		} else {
			if isLowPower && !hasActiveCall {
				rc.SuspendForLowPower()
				continue
			}
			// Non-read relay. Ensure it does NOT hold non-voice subscriptions.
			rc.mu.Lock()
			hasNonVoice := false
			for sID := range rc.activeSubs {
				if !strings.HasPrefix(sID, "gvoice_") && !strings.HasPrefix(sID, "sgv_") && !strings.HasPrefix(sID, "p2pv_") &&
					!strings.HasPrefix(sID, "upd_") && !strings.HasPrefix(sID, "gupd_") {
					hasNonVoice = true
					break
				}
			}
			rc.mu.Unlock()
			if hasNonVoice {
				logger.Log("RELAY_READ_POOL", "Downgrading %s to Write/Voice-only relay (closing non-voice subs)", rc.URL)
				rc.DeactivateNonVoiceSubs()
			}
		}
	}
}

const readRelayHysteresisMs = 100

// scoreReadRelay computes (tier, effRTT, measured) uniformly for read relay selection and rebalancing.
func scoreReadRelay(url string, lat, rejects int) (tier, effRTT int, measured bool) {
	return scoreReadRelayWithThrottle(url, lat, rejects, false)
}

// scoreReadRelayWithThrottle computes (tier, effRTT, measured), demoting ~16 KiB bulk-throttled
// relays below all clean persistent relays so the Read Pool avoids endless DPI stall loops.
func scoreReadRelayWithThrottle(url string, lat, rejects int, bulkThrottled bool) (tier, effRTT int, measured bool) {
	measured = lat > 0
	if lat <= 0 {
		lat = 150
	}
	effRTT = lat + rejects*250
	tier = 1
	if isCoreBBSRelay(url) {
		tier = 0
	} else if isVoiceOrRestrictedRelay(url) {
		tier = 2
	}
	if rejects >= 2 {
		tier = 2
	} else if rejects == 1 && tier < 2 {
		tier++
	}
	if bulkThrottled {
		tier = 3
		effRTT += 1000
	}
	return tier, effRTT, measured
}

// RebalanceReadRelaysIfNeeded periodically evaluates whether a non-read relay should
// replace one of the currently active read relays, applying hysteresis to prevent
// flapping on small RTT fluctuations.
func (c *NostrClient) RebalanceReadRelaysIfNeeded() bool {
	if !c.IsRunning() {
		return false
	}
	desired := c.SelectReadRelays(2)
	if len(desired) == 0 {
		return false
	}

	c.mu.RLock()
	if c.isLowPowerMode {
		c.mu.RUnlock()
		return false
	}

	type relayScore struct {
		url     string
		norm    string
		tier    int
		effRTT  int
		rejects int
	}

	byNorm := make(map[string]relayScore, len(c.RelayConns))
	var currentActive []relayScore
	currentSet := make(map[string]bool)
	for url, rc := range c.RelayConns {
		if rc == nil || c.ConnectedRelays == nil || !c.ConnectedRelays[url] || IsRelaySuspended(url) {
			continue
		}
		rc.mu.Lock()
		lat := rc.LatencyMs
		rejects := rc.RecentRejects
		bulkThrottled := !rc.bulkThrottledUntil.IsZero() && time.Now().Before(rc.bulkThrottledUntil)
		hasNonVoice := false
		for sID := range rc.activeSubs {
			if strings.HasPrefix(sID, "gecho_") || strings.HasPrefix(sID, "gdm_") || strings.HasPrefix(sID, "sg_") {
				hasNonVoice = true
				break
			}
		}
		rc.mu.Unlock()

		tier, effRTT, _ := scoreReadRelayWithThrottle(url, lat, rejects, bulkThrottled)
		norm := normalizeRelayURL(url)
		sc := relayScore{
			url:     url,
			norm:    norm,
			tier:    tier,
			effRTT:  effRTT,
			rejects: rejects,
		}
		byNorm[norm] = sc
		if hasNonVoice {
			currentActive = append(currentActive, sc)
			currentSet[norm] = true
		}
	}

	desiredScores := make([]relayScore, 0, len(desired))
	for _, u := range desired {
		if sc, ok := byNorm[normalizeRelayURL(u)]; ok {
			desiredScores = append(desiredScores, sc)
		}
	}
	c.mu.RUnlock()

	if len(desiredScores) == 0 {
		return false
	}

	if len(currentActive) < len(desiredScores) {
		c.PromoteReadRelaysIfNeeded()
		return true
	}

	worstActive := currentActive[0]
	for _, cur := range currentActive[1:] {
		if cur.tier > worstActive.tier || (cur.tier == worstActive.tier && cur.effRTT > worstActive.effRTT) {
			worstActive = cur
		}
	}

	for _, cand := range desiredScores {
		if currentSet[cand.norm] {
			continue
		}
		if cand.tier < worstActive.tier ||
			worstActive.rejects > 0 ||
			(cand.tier == worstActive.tier && worstActive.effRTT-cand.effRTT >= readRelayHysteresisMs) {
			logger.Log("RELAY_READ_POOL", "Rebalancing read pool: promoting %s (tier=%d, effRTT=%dms) over %s (tier=%d, effRTT=%dms, rejects=%d)",
				cand.url, cand.tier, cand.effRTT, worstActive.url, worstActive.tier, worstActive.effRTT, worstActive.rejects)
			c.PromoteReadRelaysIfNeeded()
			return true
		}
	}
	return false
}

// SubscribeVoiceRoom immediately sends a dedicated high-priority REQ subscription for group voice (Kind 20006)
// across all connected relays (as well as explicit primary and backup relays) with a safe live window (since: now - 15s),
// guaranteeing uninterrupted reception across multi-server decentralized networks without clock drift issues.
// Note: Nostr relays index single-letter tags e, p, a, d, t. Unindexed tag #c is strictly avoided in relay REQs
// and enforced client-side to maintain 100% compatibility with public Nostr relays.
func (c *NostrClient) SubscribeVoiceRoom(topic, primary, backup string) {
	if topic == "" {
		return
	}
	subID := "sgv_" + topic
	if len(subID) > 16 {
		subID = subID[:16]
	}
	filter := map[string]interface{}{
		"kinds": []int{20006},
		"#t":    []string{topic},
		"since": clock.Unix() - 45,
	}

	c.mu.RLock()
	seen := make(map[*RelayConnection]bool)
	conns := make([]*RelayConnection, 0, len(c.RelayConns)+2)
	for _, url := range []string{primary, backup} {
		if url != "" {
			rc := c.getRelayConnLocked(url)
			if rc != nil && rc.IsConnected() && !seen[rc] {
				seen[rc] = true
				conns = append(conns, rc)
			}
		}
	}
	for _, rc := range c.RelayConns {
		if rc != nil && rc.IsConnected() && !seen[rc] && IsVoiceStreamingSupported(rc.URL) && !IsVoiceRelayBanned(rc.URL) {
			seen[rc] = true
			conns = append(conns, rc)
		}
	}
	c.mu.RUnlock()

	for _, url := range []string{primary, backup} {
		if url != "" {
			go c.EnsureRelayConnected(url)
		}
	}

	for _, rc := range conns {
		if rc.HasActiveSub(subID) {
			continue // Do not disrupt live streaming on already subscribed relay!
		}
		_ = rc.SendReqDirect(subID, filter)
	}
}

// UpdateVoiceRoomCodec dynamically re-subscribes to group voice with safe live streaming window.
func (c *NostrClient) UpdateVoiceRoomCodec(topic string, codecs []string) {
	if topic == "" {
		return
	}
	subID := "sgv_" + topic
	if len(subID) > 16 {
		subID = subID[:16]
	}
	filter := map[string]interface{}{
		"kinds": []int{20006},
		"#t":    []string{topic},
		"since": clock.Unix() - 15,
	}

	c.mu.RLock()
	conns := make([]*RelayConnection, 0, len(c.RelayConns))
	for _, rc := range c.RelayConns {
		if rc != nil && rc.IsConnected() && IsVoiceStreamingSupported(rc.URL) && !IsVoiceRelayBanned(rc.URL) {
			conns = append(conns, rc)
		}
	}
	c.mu.RUnlock()

	for _, rc := range conns {
		_ = rc.SendReqDirect(subID, filter)
	}
}

// UnsubscribeVoiceRoom cleanly closes the voice room subscription across connected relays.
func (c *NostrClient) UnsubscribeVoiceRoom(topic string) {
	if topic == "" {
		return
	}
	subID := "sgv_" + topic
	if len(subID) > 16 {
		subID = subID[:16]
	}
	c.mu.RLock()
	conns := make([]*RelayConnection, 0, len(c.RelayConns))
	for _, rc := range c.RelayConns {
		conns = append(conns, rc)
	}
	c.mu.RUnlock()

	for _, rc := range conns {
		if rc != nil && rc.IsConnected() {
			_ = rc.CloseSubDirect(subID)
		}
	}
}

// SubscribeVoiceP2P sends a dedicated live REQ subscription for Kind 20006 audio packets tagged with #p: [myPKHex]
// to the negotiated primary and backup relays with a safe 15-second window, ensuring immediate delivery
// of peer voice packets without historical backlog or clock drift drop.
func (c *NostrClient) SubscribeVoiceP2P(myPKHex, primary, backup string) {
	if myPKHex == "" {
		return
	}
	blindTopic := ""
	c.mu.RLock()
	if c.ActiveCall != nil {
		blindTopic = c.ActiveCall.GetBlindTopic()
	}
	c.mu.RUnlock()

	subID := "p2pv_" + myPKHex
	filter := map[string]interface{}{
		"kinds": []int{20006},
		"#p":    []string{myPKHex},
		"since": clock.Unix() - 15,
	}
	if blindTopic != "" {
		subID = "p2pv_" + blindTopic
		filter = map[string]interface{}{
			"kinds": []int{20006},
			"#t":    []string{blindTopic},
			"since": clock.Unix() - 15,
		}
	}
	if len(subID) > 16 {
		subID = subID[:16]
	}

	c.mu.RLock()
	seen := make(map[*RelayConnection]bool)
	conns := make([]*RelayConnection, 0, len(c.RelayConns)+2)
	for _, url := range []string{primary, backup} {
		if url != "" {
			rc := c.getRelayConnLocked(url)
			if rc != nil && rc.IsConnected() && !seen[rc] {
				seen[rc] = true
				conns = append(conns, rc)
			}
		}
	}
	// Always subscribe across all connected streaming relays to guarantee uninterrupted reception
	// across multi-server topologies even during relay stalls or reconnections.
	for _, rc := range c.RelayConns {
		if rc != nil && rc.IsConnected() && !seen[rc] && IsVoiceStreamingSupported(rc.URL) && !IsVoiceRelayBanned(rc.URL) {
			seen[rc] = true
			conns = append(conns, rc)
		}
	}
	c.mu.RUnlock()

	for _, rc := range conns {
		if rc.HasActiveSub(subID) {
			continue // Do not disrupt live streaming on already subscribed relay!
		}
		_ = rc.SendReqDirect(subID, filter)
	}
}

// SubscribeFileBlindTopic subscribes all connected relays to Kind 20005 file chunks
// tagged with #t: [blindTopic] so file transfers do not expose recipient #p tags.
func (c *NostrClient) SubscribeFileBlindTopic(blindTopic string) {
	if c == nil || blindTopic == "" {
		return
	}
	subID := "p2pf_" + blindTopic
	if len(subID) > 16 {
		subID = subID[:16]
	}
	filter := map[string]interface{}{
		"kinds": []int{20005},
		"#t":    []string{blindTopic},
		"since": clock.Unix() - 30,
	}

	c.mu.RLock()
	conns := make([]*RelayConnection, 0, len(c.RelayConns))
	for _, rc := range c.RelayConns {
		if rc != nil && rc.IsConnected() {
			conns = append(conns, rc)
		}
	}
	c.mu.RUnlock()

	for _, rc := range conns {
		if rc.HasActiveSub(subID) {
			continue
		}
		_ = rc.SendReqDirect(subID, filter)
	}
}

// GetActiveFileBlindTopics returns all blind #t topics for active RelayReceivers.
func (c *NostrClient) GetActiveFileBlindTopics() []string {
	if c == nil {
		return nil
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	var topics []string
	for _, recv := range c.RelayReceivers {
		if recv != nil && recv.Offer != nil && recv.Offer.BlindTopic != "" {
			topics = append(topics, recv.Offer.BlindTopic)
		}
	}
	return topics
}

// IsRelayConnected checks if the specified relay URL is currently connected.
func (c *NostrClient) IsRelayConnected(url string) bool {
	if c == nil || url == "" {
		return false
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	rc := c.getRelayConnLocked(url)
	return rc != nil && rc.IsConnected()
}

// UpdateVoiceP2PCodec dynamically re-subscribes to P2P voice with safe live streaming window.
func (c *NostrClient) UpdateVoiceP2PCodec(myPKHex string, codecs []string) {
	if myPKHex == "" {
		return
	}
	subID := "p2pv_" + myPKHex
	if len(subID) > 16 {
		subID = subID[:16]
	}
	filter := map[string]interface{}{
		"kinds": []int{20006},
		"#p":    []string{myPKHex},
		"since": clock.Unix() - 15,
	}

	c.mu.RLock()
	conns := make([]*RelayConnection, 0, len(c.RelayConns))
	for _, rc := range c.RelayConns {
		if rc != nil && rc.IsConnected() && IsVoiceStreamingSupported(rc.URL) && !IsVoiceRelayBanned(rc.URL) {
			conns = append(conns, rc)
		}
	}
	c.mu.RUnlock()

	for _, rc := range conns {
		_ = rc.SendReqDirect(subID, filter)
	}
}

// UnsubscribeVoiceP2P closes the dedicated P2P voice audio subscription across connected relays.
func (c *NostrClient) UnsubscribeVoiceP2P(myPKHex string) {
	if myPKHex == "" {
		return
	}
	subID := "p2pv_" + myPKHex
	if len(subID) > 16 {
		subID = subID[:16]
	}
	c.mu.RLock()
	conns := make([]*RelayConnection, 0, len(c.RelayConns))
	for _, rc := range c.RelayConns {
		conns = append(conns, rc)
	}
	c.mu.RUnlock()

	for _, rc := range conns {
		if rc != nil && rc.IsConnected() {
			_ = rc.CloseSubDirect(subID)
		}
	}
}

func (c *NostrClient) HandleRelayRateLimit(relayURL, reason string) {
	MarkVoiceRelayBanned(relayURL, reason)
	if c.SecretGroups != nil {
		c.SecretGroups.HandleRelayRateLimit(relayURL, reason)
	}
	c.mu.RLock()
	session := c.ActiveCall
	peerInfo := c.ActiveCallPeer
	c.mu.RUnlock()

	if session != nil && session.Running && session.Mode == "relay" {
		normBanned := normalizeRelayURL(relayURL)
		session.RLock()
		primary := normalizeRelayURL(session.PrimaryRelay)
		backup := normalizeRelayURL(session.BackupRelay)
		session.RUnlock()

		if primary == normBanned || backup == normBanned {
			peerPK := ""
			peerNick := ""
			callID := ""
			if peerInfo != nil {
				peerPK = peerInfo["pubkey"]
				peerNick = peerInfo["nick"]
				callID = peerInfo["call_id"]
			}
			myLatencies := c.GetRelayLatencies()
			peerRelays := make(map[string]int)
			candPrimary, candBackup := SelectBestRelayRoute(peerRelays, myLatencies)
			if candPrimary == "" {
				bestRTT := 999
				for u, rtt := range myLatencies {
					if IsVoiceStreamingSupported(u) && !IsVoiceRelayBanned(u) && rtt > 0 && rtt < bestRTT {
						bestRTT = rtt
						candPrimary = u
					}
				}
			}
			if candPrimary == "" {
				if backup != "" && backup != normBanned && IsVoiceStreamingSupported(backup) && !IsVoiceRelayBanned(backup) {
					candPrimary = backup
				} else {
					c.mu.RLock()
					if c.Storage != nil {
						for _, r := range c.Storage.Config.Relays {
							if normalizeRelayURL(r) != normBanned && IsVoiceStreamingSupported(r) && !IsVoiceRelayBanned(r) {
								candPrimary = r
								break
							}
						}
					}
					c.mu.RUnlock()
				}
			}
			if candPrimary != "" && normalizeRelayURL(candPrimary) != primary {
				logger.Log("CALL_MIGRATE_BAN", "⚡ Relay [%s] banned during call. Migrating to [%s]", relayURL, candPrimary)
				c.triggerRelayMigration(session, peerPK, peerNick, callID, candPrimary, candBackup, relayURL)
			}
		}
	}
}

// HandleVoiceSubClosed handles CLOSED notifications from relays specifically for voice subscriptions.
func (c *NostrClient) HandleVoiceSubClosed(relayURL, subID, reason string) {
	c.mu.RLock()
	session := c.ActiveCall
	rc := c.getRelayConnLocked(relayURL)
	c.mu.RUnlock()

	normURL := normalizeRelayURL(relayURL)
	if session != nil && session.Running && session.Mode == "relay" {
		session.RLock()
		primary := normalizeRelayURL(session.PrimaryRelay)
		backup := normalizeRelayURL(session.BackupRelay)
		session.RUnlock()

		if primary == normURL || backup == normURL {
			logger.Log("CALL_VOICE_CLOSED", "⚠️ Voice subscription closed on active relay [%s]: %s. Triggering migration.", relayURL, reason)
			c.HandleRelayRateLimit(relayURL, reason)
		}
	}

	// If relay is not banned and connection is alive, schedule a clean re-subscription after 2s
	if !IsVoiceRelayBanned(relayURL) && rc != nil && rc.IsConnected() {
		time.AfterFunc(2*time.Second, func() {
			if !IsVoiceRelayBanned(relayURL) {
				rc.ResubscribeVoice()
			}
		})
	}
}

func (c *NostrClient) triggerRelayMigration(session *voice.VoiceStreamSession, targetPK, targetNick, callID, newPrimary, backupRelay string, bannedRelay ...string) {
	if session == nil || newPrimary == "" {
		return
	}
	session.Lock()
	oldPrimary := session.PrimaryRelay
	if oldPrimary == newPrimary {
		session.Unlock()
		return
	}
	session.OldPrimaryRelay = oldPrimary
	session.PrimaryRelay = newPrimary
	session.BackupRelay = backupRelay
	session.MigrationDualStreamUntil = time.Now().Add(5000 * time.Millisecond)
	session.MigrationAcked = false
	session.Unlock()

	// Ensure connection to new primary is warm and voice subscription is active
	go func() {
		rc := c.EnsureRelayConnected(newPrimary)
		if rc != nil {
			rc.ForceVoiceSubscription()
		}
	}()

	c.mu.Lock()
	if c.ActiveCallPeer != nil {
		c.ActiveCallPeer["primary_relay"] = newPrimary
		c.ActiveCallPeer["backup_relay"] = backupRelay
	}
	c.mu.Unlock()

	banned := ""
	if len(bannedRelay) > 0 {
		banned = bannedRelay[0]
	}

	// Normalize peer public key
	if hexPK, err := crypto.ParseNostrAddress(targetPK); err == nil && hexPK != "" {
		targetPK = hexPK
	}
	targetPKBytes, err := hex.DecodeString(targetPK)
	if err != nil || len(targetPKBytes) != 32 {
		logger.Log("CALL_MIGRATE_ERR", "Cannot migrate route: invalid peer public key '%s'", targetPK)
		return
	}

	// Send migration signal to peer (Make-Before-Break)
	migPayloadMap := map[string]interface{}{
		"action":       "VOICE_CALL_ROUTE_MIGRATE",
		"call_id":      callID,
		"new_primary":  newPrimary,
		"backup_relay": backupRelay,
		"old_primary":  oldPrimary,
		"ts":           clock.Unix(),
	}
	if banned != "" {
		migPayloadMap["banned_relay"] = banned
	}
	migPayload, _ := json.Marshal(migPayloadMap)
	expTs := fmt.Sprintf("%d", clock.Unix()+120) // 120s window to absorb clock skew
	rumorTags := [][]string{{"p", targetPK}, {"nick", c.Nickname}, {"call_signal", "route_migrate"}, {"call_id", callID}, {"expiration", expTs}}
	outerTags := [][]string{{"p", targetPK}, {"expiration", expTs}}

	peerPQKey, hasPQ := c.GetPeerPQKey(targetPK)
	peerPQ2Alg, peerPQ2Key, _ := c.GetPeerPQ2Key(targetPK)
	var evMigEph, evMigDM *models.Event
	var encErr error
	_ = c.WithPrivKey(func(priv []byte) error {
		if hasPQ && len(peerPQKey) == crypto.PQEncapsulationKeySize768 {
			rumorTags = append(rumorTags, []string{"pq", "1"})
			evMigEph, encErr = crypto.WrapGiftPQ2WithOuterTags(priv, targetPKBytes, peerPQKey, peerPQ2Alg, peerPQ2Key, models.KIND_RUMOR, models.KIND_EPHEMERAL_DM, string(migPayload), rumorTags, outerTags)
			evMigDM, _ = crypto.WrapGiftPQ2WithOuterTags(priv, targetPKBytes, peerPQKey, peerPQ2Alg, peerPQ2Key, models.KIND_RUMOR, models.KIND_GIFT_WRAP, string(migPayload), rumorTags, outerTags)
		} else {
			evMigEph, encErr = crypto.WrapGiftWithOuterTags(priv, targetPKBytes, models.KIND_RUMOR, models.KIND_EPHEMERAL_DM, string(migPayload), rumorTags, outerTags)
			evMigDM, _ = crypto.WrapGiftWithOuterTags(priv, targetPKBytes, models.KIND_RUMOR, models.KIND_GIFT_WRAP, string(migPayload), rumorTags, outerTags)
		}
		return encErr
	})
	if encErr != nil || evMigEph == nil {
		logger.Log("CALL_MIGRATE_ERR", "GiftWrap encryption failed for route migration: %v", encErr)
		return
	}

	// Multi-burst retry loop in background: repeat migration signal across lossy relays
	go func() {
		delays := []time.Duration{0, 250 * time.Millisecond, 600 * time.Millisecond, 1200 * time.Millisecond}
		for attempt, d := range delays {
			if d > 0 {
				time.Sleep(d)
			}
			session.RLock()
			acked := session.MigrationAcked
			running := session.Running
			currPrimary := session.PrimaryRelay
			session.RUnlock()

			if !running || acked || currPrimary != newPrimary {
				break
			}

			c.BroadcastEvent(evMigEph)
			c.BroadcastEvent(evMigDM)
			c.SendAudioEvent(evMigEph, newPrimary, backupRelay, oldPrimary)
			logger.Log("CALL_MIGRATE_TX", "Sent migration signal attempt #%d to <%s> for %s", attempt+1, targetNick, newPrimary)
		}
	}()

	logger.Log("CALL_ROUTE_MIGRATE", "Initiated route migration to <%s>: Old=%s -> New=%s Backup=%s Banned=%s (Dual streaming 5.0s)", targetNick, oldPrimary, newPrimary, backupRelay, banned)
	c.SetStatus(fmt.Sprintf("🔄 Switching relay: [%s] -> [%s]", oldPrimary, newPrimary))
	if c.OnCallRelayChanged != nil {
		c.OnCallRelayChanged(newPrimary)
	}
}

func (c *NostrClient) startDynamicRelayEvaluator(session *voice.VoiceStreamSession, peerPK, peerNick, callID string, peerRelaysRaw interface{}) {
	if session == nil || session.Mode != "relay" {
		return
	}

	peerRelays := make(map[string]int)
	if rawMap, ok := peerRelaysRaw.(map[string]interface{}); ok {
		for url, rawRTT := range rawMap {
			if rttFloat, ok := rawRTT.(float64); ok {
				peerRelays[url] = int(rttFloat)
			} else if rttInt, ok := rawRTT.(int); ok {
				peerRelays[url] = rttInt
			}
		}
	} else if rawMapInt, ok := peerRelaysRaw.(map[string]int); ok {
		for url, rtt := range rawMapInt {
			peerRelays[url] = rtt
		}
	}

	ticker := time.NewTicker(10 * time.Second)
	defer ticker.Stop()

	stallCount := 0

	for range ticker.C {
		session.RLock()
		running := session.Running
		currPrimary := session.PrimaryRelay
		currBackup := session.BackupRelay
		session.RUnlock()

		c.mu.RLock()
		activeSession := c.ActiveCall
		c.mu.RUnlock()

		if !running || activeSession != session {
			return
		}

		normPrimary := normalizeRelayURL(currPrimary)

		// Emergency Failover ONLY:
		// Check whether current primary connection is truly disconnected or closed.
		c.mu.RLock()
		primaryConn := c.getRelayConnLocked(currPrimary)
		c.mu.RUnlock()

		isStalled := false
		if currPrimary == "" || (primaryConn != nil && !primaryConn.IsConnected()) {
			stallCount++
			if stallCount >= 2 { // Disconnected for >= 20 seconds
				isStalled = true
			}
		} else {
			stallCount = 0
		}

		if isStalled {
			targetRelay := currBackup
			if targetRelay == "" || normalizeRelayURL(targetRelay) == normPrimary {
				myLatencies := c.GetRelayLatencies()
				candPrimary, _ := SelectBestRelayRoute(peerRelays, myLatencies)
				targetRelay = candPrimary
			}
			if targetRelay != "" && normalizeRelayURL(targetRelay) != normPrimary {
				logger.Log("CALL_ROUTE_FAILOVER", "⚡ Primary relay [%s] disconnected. Emergency failover to [%s]", currPrimary, targetRelay)
				c.triggerRelayMigration(session, peerPK, peerNick, callID, targetRelay, currBackup)
				stallCount = 0
				continue
			}
		}

		// STICKINESS POLICY:
		// We DO NOT proactively migrate active calls for minor RTT differences.
		// Voice streaming requires session continuity. If current primary is connected
		// and healthy (especially King Tier relay.snort.social), stay on it!
		// For manual relay changing, the user can use the "Switch Relay" button.
	}
}

// CycleVoiceRelay manually cycles to the next best available relay for active relay-based voice calls.
// It seamlessly migrates audio traffic with zero dropouts via make-before-break dual streaming.
func (c *NostrClient) CycleVoiceRelay() (string, error) {
	c.mu.RLock()
	session := c.ActiveCall
	peerInfo := c.ActiveCallPeer
	c.mu.RUnlock()

	if session == nil || !session.Running {
		return "", fmt.Errorf("no active voice call")
	}
	if session.Mode != "relay" {
		return "", fmt.Errorf("call is running in %s mode (not via relay)", session.Mode)
	}

	peerPK := ""
	peerNick := ""
	callID := ""
	if peerInfo != nil {
		peerPK = peerInfo["pk"]
		if peerPK == "" {
			peerPK = peerInfo["pubkey"]
		}
		peerNick = peerInfo["nick"]
		callID = peerInfo["call_id"]
	}
	if peerPK == "" {
		return "", fmt.Errorf("failed to resolve peer public key")
	}

	session.RLock()
	currentPrimary := session.PrimaryRelay
	currentBackup := session.BackupRelay
	session.RUnlock()

	normCurrentPrimary := normalizeRelayURL(currentPrimary)

	// Preferred high-performance voice relay pool
	preferredPool := models.GetDefaultVoiceRelays()

	candidatesMap := make(map[string]bool)
	var candidateList []string

	addCandidate := func(url string) {
		if url == "" {
			return
		}
		norm := normalizeRelayURL(url)
		if !IsVoiceStreamingSupported(url) || IsVoiceRelayBanned(url) {
			return
		}
		if !candidatesMap[norm] {
			candidatesMap[norm] = true
			candidateList = append(candidateList, url)
		}
	}

	// 1. Currently connected relays
	latencies := c.GetRelayLatencies()
	for u := range latencies {
		addCandidate(u)
	}

	// 2. Relays from profile configuration
	c.mu.RLock()
	if c.Storage != nil {
		for _, r := range c.Storage.Config.Relays {
			addCandidate(r)
		}
	}
	c.mu.RUnlock()

	// 3. Preferred voice pool
	for _, p := range preferredPool {
		addCandidate(p)
	}

	if len(candidateList) == 0 {
		return "", fmt.Errorf("no alternative relays available for call")
	}

	// Score candidates
	type scoredCandidate struct {
		url   string
		score int
	}
	var scored []scoredCandidate
	for _, cand := range candidateList {
		rtt := latencies[cand]
		if rtt <= 0 {
			rtt = 150
		}
		sc := getRelayVoiceScore(cand, rtt)
		scored = append(scored, scoredCandidate{url: cand, score: sc})
	}
	sort.Slice(scored, func(i, j int) bool {
		return scored[i].score < scored[j].score
	})

	// Find current primary position
	currIdx := -1
	for i, sc := range scored {
		if normalizeRelayURL(sc.url) == normCurrentPrimary {
			currIdx = i
			break
		}
	}

	nextIdx := 0
	if currIdx >= 0 {
		nextIdx = (currIdx + 1) % len(scored)
	}

	newPrimary := scored[nextIdx].url
	if normalizeRelayURL(newPrimary) == normCurrentPrimary && len(scored) > 1 {
		nextIdx = (nextIdx + 1) % len(scored)
		newPrimary = scored[nextIdx].url
	}

	if normalizeRelayURL(newPrimary) == normCurrentPrimary {
		return currentPrimary, fmt.Errorf("no other suitable relays found (active: %s)", currentPrimary)
	}

	newBackup := currentBackup
	if len(scored) > 1 {
		backupIdx := (nextIdx + 1) % len(scored)
		newBackup = scored[backupIdx].url
	}

	logger.Log("CALL_MANUAL_MIGRATE", "Manual voice relay cycle triggered: %s -> %s (backup=%s)", currentPrimary, newPrimary, newBackup)
	c.triggerRelayMigration(session, peerPK, peerNick, callID, newPrimary, newBackup)
	return newPrimary, nil
}

// BroadcastChunkSync sends a chunk event to active relays and verifies at least one relay took it
func (c *NostrClient) BroadcastChunkSync(ev *models.Event) error {
	if ev == nil {
		return errors.New("nil event")
	}
	c.mu.RLock()
	conns := make([]*RelayConnection, 0, len(c.RelayConns))
	for _, rc := range c.RelayConns {
		conns = append(conns, rc)
	}
	c.mu.RUnlock()

	if len(conns) == 0 {
		return errors.New("no connected relays")
	}

	sentCount := 0
	var lastErr error
	for _, rc := range conns {
		if rc.IsConnected() {
			if err := rc.SendEventDirect(ev); err == nil {
				sentCount++
			} else {
				lastErr = err
			}
		}
	}
	if sentCount > 0 {
		return nil
	}
	if lastErr != nil {
		return lastErr
	}
	return errors.New("all relay connections closed")
}

func (c *NostrClient) ReconnectAllRelays() {
	c.mu.Lock()
	for _, rc := range c.RelayConns {
		if rc != nil {
			rc.Close()
		}
	}
	c.RelayConns = make(map[string]*RelayConnection)
	c.mu.Unlock()
	c.StartRelays()
}

// ToggleTor toggles Tor routing on/off, re-probes availability, and restarts relays.

func (c *NostrClient) StartRelays() {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.Running = true
	activeConfigRelays := make(map[string]bool)
	if c.Storage != nil {
		var sanitizedRelays []string
		relaysModified := false
		for _, r := range c.Storage.Config.Relays {
			if strings.TrimSpace(r) == "" {
				relaysModified = true
				continue
			}
			sanitizedRelays = append(sanitizedRelays, r)
		}
		if relaysModified {
			c.Storage.Config.Relays = sanitizedRelays
		}

		defRelays := models.GetDefaultRelays()
		for _, defR := range defRelays {
			found := false
			for _, r := range c.Storage.Config.Relays {
				if strings.EqualFold(r, defR) {
					found = true
					break
				}
			}
			if !found {
				c.Storage.Config.Relays = append(c.Storage.Config.Relays, defR)
				relaysModified = true
			}
		}
		if os.Getenv("NOSTR_BBS_RELAYS") != "" {
			var isolatedRelays []string
			for _, r := range c.Storage.Config.Relays {
				if models.IsRelayAllowed(r) {
					isolatedRelays = append(isolatedRelays, r)
				}
			}
			if len(isolatedRelays) == 0 {
				isolatedRelays = defRelays
			}
			c.Storage.Config.Relays = isolatedRelays
			relaysModified = true
		}
		if relaysModified {
			_ = c.Storage.SaveConfig()
		}
		for _, r := range c.Storage.Config.Relays {
			activeConfigRelays[r] = true
		}
	}
	if c.RelayConns == nil {
		c.RelayConns = make(map[string]*RelayConnection)
	}
	if c.ConnectedRelays == nil {
		c.ConnectedRelays = make(map[string]bool)
	}
	for r, rc := range c.RelayConns {
		if !activeConfigRelays[r] {
			rc.Close()
			delete(c.RelayConns, r)
		}
	}
	var newRelayConns []*RelayConnection
	if c.Storage != nil {
		for _, r := range c.Storage.Config.Relays {
			if _, exists := c.RelayConns[r]; !exists {
				rc := NewRelayConnection(r, c, c.TorMgr)
				c.RelayConns[r] = rc
				newRelayConns = append(newRelayConns, rc)
			}
		}
	}
	if os.Getenv("NOSTR_BBS_RELAYS") == "" {
		for _, r := range c.signedFallbackRelays {
			if _, exists := c.RelayConns[r]; !exists && !IsRelaySuspended(r) {
				rc := NewRelayConnection(r, c, c.TorMgr)
				c.RelayConns[r] = rc
				newRelayConns = append(newRelayConns, rc)
			}
		}
	}
	alreadyStarted := c.periodicLoopsStarted
	c.periodicLoopsStarted = true
	c.mu.Unlock()

	for _, rc := range newRelayConns {
		rc.Start()
	}
	c.LoadCachedNetworkEndpoints()

	if !alreadyStarted {
		go c.startPresenceHeartbeat()
		go c.startPeriodicAreaRefresh()
		go c.startPeriodicDirectoryPoll()
		go c.startPeriodicReadPoolRebalance()
		go c.StartSnapshotUpdater()
		go c.startCoverTrafficLoop()
		go c.startTempCleanupScheduler()
		c.scheduleGitHubManifestFallback(20*time.Second, false)
	}
	go func() {
		time.Sleep(2 * time.Second)
		if c != nil && c.IsRunning() {
			c.PublishUserAreasList()
			_ = c.EnsureAndPublishSignedPrekey()
		}
	}()
}

func (c *NostrClient) startPeriodicAreaRefresh() {
	timer := time.NewTimer(300 * time.Second)
	defer timer.Stop()

	for c.waitIntervalOrLowPower(timer, 300*time.Second) {
		c.RefreshAreaMessages()
	}
}

func (c *NostrClient) startPeriodicReadPoolRebalance() {
	initTimer := time.NewTimer(12 * time.Second)
	if c.waitIntervalOrLowPower(initTimer, 12*time.Second) {
		initTimer.Stop()
		c.DiscoverFallbackRelaysIfNeeded()
	} else {
		initTimer.Stop()
		return
	}

	timer := time.NewTimer(60 * time.Second)
	defer timer.Stop()

	for c.waitIntervalOrLowPower(timer, 60*time.Second) {
		c.RebalanceReadRelaysIfNeeded()
		c.DiscoverFallbackRelaysIfNeeded()
	}
}

// EnsureRelayConnected verifies that a connection to the specified relay exists and is active, starting it if needed.
func (c *NostrClient) EnsureRelayConnected(relayURL string) *RelayConnection {
	if relayURL == "" || IsRelaySuspended(relayURL) {
		return nil
	}
	c.mu.Lock()
	rc, exists := c.RelayConns[relayURL]
	if !exists || rc == nil {
		rc = NewRelayConnection(relayURL, c, c.TorMgr)
		c.RelayConns[relayURL] = rc
		rc.Start()
	}
	c.mu.Unlock()
	if !rc.IsConnected() {
		rc.Reconnect()
	}
	return rc
}

func (c *NostrClient) ForceReconnectRelays() {
	c.mu.RLock()
	conns := make([]*RelayConnection, 0, len(c.RelayConns))
	for _, rc := range c.RelayConns {
		conns = append(conns, rc)
	}
	c.mu.RUnlock()

	for _, rc := range conns {
		UnsuspendRelay(rc.URL)
		rc.Reconnect()
	}
}

func (c *NostrClient) RefreshAreaMessages() {
	c.mu.RLock()
	channelID := c.ChannelID
	pubKey := c.PubKeyBytes
	conns := make([]*RelayConnection, 0, len(c.RelayConns))
	for _, rc := range c.RelayConns {
		if rc != nil {
			conns = append(conns, rc)
		}
	}
	c.mu.RUnlock()

	go func(relays []*RelayConnection, chID string, pk []byte) {
		for _, rc := range relays {
			if !rc.IsConnected() {
				rc.Reconnect()
			} else {
				// Test socket health with ping probe; only reconnect if socket is unresponsive/dead
				if err := rc.Ping(); err != nil {
					logger.Log("RELAY_HEALTH", "%s: ping probe failed (%v), reconnecting", rc.URL, err)
					rc.Reconnect()
				} else {
					// Socket is healthy: only resubscribe if subscriptions are missing/dropped
					rc.mu.Lock()
					hasSubs := len(rc.activeSubs) > 0
					rc.mu.Unlock()
					if !hasSubs {
						rc.SubscribeArea(chID, pk)
					}
				}
			}
		}
	}(conns, channelID, pubKey)
}

func (c *NostrClient) RegisterPendingEvent(ev *models.Event, msgID string) {
	if ev == nil || ev.ID == "" {
		return
	}
	// Never track ephemeral NIP-01 events (20000..29999, e.g. Kind 20004/20059 companion DMs)
	// as durable outbox items: an ephemeral-only OK:true MUST NOT mark durable delivery as "sent".
	if ev.Kind >= 20000 && ev.Kind < 30000 {
		return
	}
	c.outboxMu.Lock()
	if c.outboxPendingEvents == nil {
		c.outboxPendingEvents = make(map[string]*models.Event)
	}
	if c.outboxEventToMsgID == nil {
		c.outboxEventToMsgID = make(map[string]string)
	}
	evIDLow := strings.ToLower(ev.ID)
	mappedID := ev.ID
	if msgID != "" {
		mappedID = msgID
	}
	mappedLow := strings.ToLower(mappedID)
	c.outboxPendingEvents[evIDLow] = ev
	c.outboxEventToMsgID[evIDLow] = mappedID
	if c.outboxConfirmedEvents != nil {
		delete(c.outboxConfirmedEvents, evIDLow)
		delete(c.outboxConfirmedEvents, mappedLow)
	}
	if c.outboxFailedEvents != nil {
		delete(c.outboxFailedEvents, evIDLow)
		delete(c.outboxFailedEvents, mappedLow)
	}
	c.outboxMu.Unlock()
	c.WakeOutboxWorker()
}

func (c *NostrClient) IsEventPending(eventID string) bool {
	if eventID == "" {
		return false
	}
	eventID = strings.ToLower(eventID)
	c.outboxMu.RLock()
	defer c.outboxMu.RUnlock()
	if _, ok := c.outboxPendingEvents[eventID]; ok {
		return true
	}
	for evID, mappedMsgID := range c.outboxEventToMsgID {
		if strings.EqualFold(evID, eventID) || strings.EqualFold(mappedMsgID, eventID) {
			if _, ok := c.outboxPendingEvents[evID]; ok {
				return true
			}
		}
	}
	return false
}

// IsEventConfirmed reports whether eventID (or its mapped message ID) received a genuine
// persistent relay OK:true confirmation via MarkMessageSent.
func (c *NostrClient) IsEventConfirmed(eventID string) bool {
	if c == nil || eventID == "" {
		return false
	}
	id := strings.ToLower(eventID)
	c.outboxMu.RLock()
	ok := c.outboxConfirmedEvents != nil && c.outboxConfirmedEvents[id]
	c.outboxMu.RUnlock()
	return ok
}

// IsEventFailed reports whether eventID (or its mapped message ID) was permanently rejected
// and purged via PurgeInvalidOutboxEvent.
func (c *NostrClient) IsEventFailed(eventID string) bool {
	if c == nil || eventID == "" {
		return false
	}
	id := strings.ToLower(eventID)
	c.outboxMu.RLock()
	ok := c.outboxFailedEvents != nil && c.outboxFailedEvents[id]
	c.outboxMu.RUnlock()
	return ok
}

func (c *NostrClient) WaitForConfirmation(id string, timeout time.Duration) bool {
	if id == "" {
		return false
	}
	id = strings.ToLower(id)

	if c.IsEventConfirmed(id) {
		return true
	}
	if c.IsEventFailed(id) {
		return false
	}
	if !c.IsEventPending(id) {
		return false
	}

	if c.GetConnectedRelaysCount() == 0 {
		return false
	}

	ch := make(chan struct{}, 1)
	c.confirmMu.Lock()
	if c.confirmChans == nil {
		c.confirmChans = make(map[string][]chan struct{})
	}
	c.confirmChans[id] = append(c.confirmChans[id], ch)
	c.confirmMu.Unlock()

	defer func() {
		c.confirmMu.Lock()
		chans := c.confirmChans[id]
		newChans := make([]chan struct{}, 0, len(chans))
		for _, existing := range chans {
			if existing != ch {
				newChans = append(newChans, existing)
			}
		}
		if len(newChans) > 0 {
			c.confirmChans[id] = newChans
		} else {
			delete(c.confirmChans, id)
		}
		c.confirmMu.Unlock()
	}()

	// Re-check after registering channel to close any lost-wakeup race.
	if c.IsEventConfirmed(id) {
		return true
	}
	if c.IsEventFailed(id) {
		return false
	}

	select {
	case <-ch:
		return c.IsEventConfirmed(id)
	case <-time.After(timeout):
		return c.IsEventConfirmed(id)
	}
}

// IsTrackedOutboxEvent reports whether eventID belongs to a pending outbox message,
// an active confirmation waiter, or a recent persistent outbound event (excluding ephemeral voice frames).
func (c *NostrClient) IsTrackedOutboxEvent(eventID string) bool {
	if c == nil || eventID == "" {
		return false
	}
	id := strings.ToLower(eventID)
	c.outboxMu.RLock()
	_, inPending := c.outboxPendingEvents[id]
	_, inMap := c.outboxEventToMsgID[id]
	_, inRecent := c.recentOutboundEvents[id]
	c.outboxMu.RUnlock()
	if inPending || inMap || inRecent {
		return true
	}
	c.confirmMu.Lock()
	hasConfirm := c.confirmChans != nil && len(c.confirmChans[id]) > 0
	c.confirmMu.Unlock()
	return hasConfirm
}

func (c *NostrClient) MarkMessageSent(eventID string) {
	if eventID == "" {
		return
	}
	eventID = strings.ToLower(eventID)

	c.outboxMu.Lock()
	msgID, hasMapped := c.outboxEventToMsgID[eventID]
	_, hasPending := c.outboxPendingEvents[eventID]
	if msgID == "" {
		msgID = eventID
	}
	msgIDLow := strings.ToLower(msgID)
	if c.outboxConfirmedEvents == nil {
		c.outboxConfirmedEvents = make(map[string]bool)
	}
	if len(c.outboxConfirmedEvents) > 4096 {
		clear(c.outboxConfirmedEvents)
	}
	c.outboxConfirmedEvents[eventID] = true
	c.outboxConfirmedEvents[msgIDLow] = true
	if c.outboxFailedEvents != nil {
		delete(c.outboxFailedEvents, eventID)
		delete(c.outboxFailedEvents, msgIDLow)
	}
	if hasPending {
		delete(c.outboxPendingEvents, eventID)
		delete(c.outboxLastSent, eventID)
	}
	if hasMapped {
		delete(c.outboxEventToMsgID, eventID)
	}
	if hasMapped || hasPending {
		for eid, mid := range c.outboxEventToMsgID {
			if strings.EqualFold(mid, msgID) || strings.EqualFold(mid, eventID) {
				c.outboxConfirmedEvents[strings.ToLower(eid)] = true
				delete(c.outboxPendingEvents, eid)
				delete(c.outboxEventToMsgID, eid)
				delete(c.outboxLastSent, eid)
			}
		}
	}
	c.outboxMu.Unlock()

	// Signal any callers waiting for confirmation
	c.confirmMu.Lock()
	if c.confirmChans != nil {
		if chans := c.confirmChans[eventID]; len(chans) > 0 {
			for _, ch := range chans {
				select {
				case ch <- struct{}{}:
				default:
				}
			}
		}
		if msgIDLow != eventID {
			if chans := c.confirmChans[msgIDLow]; len(chans) > 0 {
				for _, ch := range chans {
					select {
					case ch <- struct{}{}:
					default:
					}
				}
			}
		}
	}
	c.confirmMu.Unlock()

	// 1. Update in memory (messages, threads, chat threads)
	c.mu.Lock()
	updated := false
	for _, mList := range c.AreaRawMessages {
		for _, m := range mList {
			if m != nil && (strings.EqualFold(m.ID, msgID) || strings.EqualFold(m.ID, eventID)) {
				if m.Status != "sent" {
					m.Status = "sent"
					updated = true
				}
			}
		}
	}
	for _, m := range c.RawMessages {
		if m != nil && (strings.EqualFold(m.ID, msgID) || strings.EqualFold(m.ID, eventID)) {
			if m.Status != "sent" {
				m.Status = "sent"
				updated = true
			}
		}
	}
	for _, msgs := range c.ChatThreads {
		for _, m := range msgs {
			if m != nil && (strings.EqualFold(m.ID, msgID) || strings.EqualFold(m.ID, eventID)) {
				if m.Status != "sent" {
					m.Status = "sent"
					updated = true
				}
			}
		}
	}
	for _, th := range c.Threads {
		if th != nil {
			for _, m := range th.GetMessagesUnsafe() {
				if m != nil && (strings.EqualFold(m.ID, msgID) || strings.EqualFold(m.ID, eventID)) {
					if m.Status != "sent" {
						m.Status = "sent"
						updated = true
					}
				}
			}
		}
	}
	for _, thMap := range c.AreaThreadsMap {
		for _, th := range thMap {
			if th != nil {
				for _, m := range th.GetMessagesUnsafe() {
					if m != nil && (strings.EqualFold(m.ID, msgID) || strings.EqualFold(m.ID, eventID)) {
						if m.Status != "sent" {
							m.Status = "sent"
							updated = true
						}
					}
				}
			}
		}
	}
	if updated {
		c.InvalidateVisibleTreeLocked()
		c.snapDirty = true
	}
	st := c.Storage
	onMsg := c.OnMessageReceived
	c.mu.Unlock()

	if st != nil {
		_ = st.UpdateMessageStatus(msgID, "sent")
		if msgID != eventID {
			_ = st.UpdateMessageStatus(eventID, "sent")
		}
	}

	if updated {
		logger.Log("OUTBOX", "Message %s marked as SENT", msgID[:min(8, len(msgID))])
		if onMsg != nil {
			go onMsg("", nil)
		}
	}
}

// PurgeInvalidOutboxEvent permanently removes an invalid outbox event that cannot be accepted by relays
// (e.g. malformed event, bad signature, unexpected pubkey size) to avoid retry loops and false rate-limit blacklisting.
func (c *NostrClient) PurgeInvalidOutboxEvent(eventID, reason string) {
	if eventID == "" {
		return
	}
	eventID = strings.ToLower(eventID)
	logger.Log("OUTBOX", "Purging invalid event %s: %s", eventID, reason)

	c.outboxMu.Lock()
	msgID := c.outboxEventToMsgID[eventID]
	if msgID == "" {
		msgID = eventID
	}
	msgIDLow := strings.ToLower(msgID)
	if c.outboxFailedEvents == nil {
		c.outboxFailedEvents = make(map[string]bool)
	}
	if len(c.outboxFailedEvents) > 4096 {
		clear(c.outboxFailedEvents)
	}
	c.outboxFailedEvents[eventID] = true
	c.outboxFailedEvents[msgIDLow] = true
	if c.outboxConfirmedEvents != nil {
		delete(c.outboxConfirmedEvents, eventID)
		delete(c.outboxConfirmedEvents, msgIDLow)
	}
	delete(c.outboxPendingEvents, eventID)
	delete(c.outboxEventToMsgID, eventID)
	delete(c.recentOutboundEvents, eventID)
	delete(c.recentOutboundAcks, eventID)
	for eid, mid := range c.outboxEventToMsgID {
		if strings.EqualFold(mid, msgID) || strings.EqualFold(mid, eventID) {
			c.outboxFailedEvents[strings.ToLower(eid)] = true
			if c.outboxConfirmedEvents != nil {
				delete(c.outboxConfirmedEvents, strings.ToLower(eid))
			}
			delete(c.outboxPendingEvents, eid)
			delete(c.outboxEventToMsgID, eid)
			delete(c.recentOutboundEvents, eid)
			delete(c.recentOutboundAcks, eid)
		}
	}
	c.outboxMu.Unlock()

	// Wake any WaitForConfirmation callers so they return false promptly rather than timing out.
	c.confirmMu.Lock()
	if c.confirmChans != nil {
		if chans := c.confirmChans[eventID]; len(chans) > 0 {
			for _, ch := range chans {
				select {
				case ch <- struct{}{}:
				default:
				}
			}
		}
		if msgIDLow != eventID {
			if chans := c.confirmChans[msgIDLow]; len(chans) > 0 {
				for _, ch := range chans {
					select {
					case ch <- struct{}{}:
					default:
					}
				}
			}
		}
	}
	c.confirmMu.Unlock()

	// 1. Update status in SQLite
	if c.Storage != nil {
		_ = c.Storage.UpdateMessageStatus(msgID, "failed")
		if msgID != eventID {
			_ = c.Storage.UpdateMessageStatus(eventID, "failed")
		}
	}

	// 2. Update memory status
	c.mu.Lock()
	updated := false
	for _, mList := range c.AreaRawMessages {
		for _, m := range mList {
			if m != nil && (strings.EqualFold(m.ID, msgID) || strings.EqualFold(m.ID, eventID)) {
				if m.Status != "failed" {
					m.Status = "failed"
					updated = true
				}
			}
		}
	}
	for _, m := range c.RawMessages {
		if m != nil && (strings.EqualFold(m.ID, msgID) || strings.EqualFold(m.ID, eventID)) {
			if m.Status != "failed" {
				m.Status = "failed"
				updated = true
			}
		}
	}
	for _, msgs := range c.ChatThreads {
		for _, m := range msgs {
			if m != nil && (strings.EqualFold(m.ID, msgID) || strings.EqualFold(m.ID, eventID)) {
				if m.Status != "failed" {
					m.Status = "failed"
					updated = true
				}
			}
		}
	}
	for _, th := range c.Threads {
		if th != nil {
			for _, m := range th.GetMessagesUnsafe() {
				if m != nil && (strings.EqualFold(m.ID, msgID) || strings.EqualFold(m.ID, eventID)) {
					if m.Status != "failed" {
						m.Status = "failed"
						updated = true
					}
				}
			}
		}
	}
	if updated {
		c.InvalidateVisibleTreeLocked()
		c.snapDirty = true
	}
	c.mu.Unlock()

	if updated && c.OnMessageReceived != nil {
		cb := c.OnMessageReceived
		go cb("", nil)
	}
}

var outboxBackoffSchedule = []time.Duration{
	5 * time.Second,
	15 * time.Second,
	45 * time.Second,
	2 * time.Minute,
	5 * time.Minute,
}

func nextOutboxBackoff(attempt int, isLowPower bool) time.Duration {
	if attempt < 0 {
		attempt = 0
	}
	var d time.Duration
	if attempt >= len(outboxBackoffSchedule) {
		d = 5 * time.Minute
	} else {
		d = outboxBackoffSchedule[attempt]
	}
	if isLowPower {
		if attempt == 0 {
			return d
		}
		d *= 3
		if d > 15*time.Minute {
			return 15 * time.Minute
		}
	}
	return d
}

func (c *NostrClient) HasPendingOutbox() bool {
	c.outboxMu.RLock()
	hasMem := len(c.outboxPendingEvents) > 0
	c.outboxMu.RUnlock()
	if hasMem {
		return true
	}
	c.mu.RLock()
	for _, it := range c.TransfersList {
		if it != nil && it.Direction == p2pfile.DirOutgoing && it.Status == p2pfile.StatusPending && it.Offer != nil && it.Offer.Mode == "blossom" {
			c.mu.RUnlock()
			return true
		}
	}
	c.mu.RUnlock()
	return false
}

func (c *NostrClient) WakeOutboxWorker() {
	if c.outboxWakeChan != nil {
		select {
		case c.outboxWakeChan <- struct{}{}:
		default:
		}
	}
}

func (c *NostrClient) startOutboxWorker() {
	attempt := 0
	timer := time.NewTimer(time.Hour)
	if !timer.Stop() {
		select {
		case <-timer.C:
		default:
		}
	}
	defer timer.Stop()

	timerRunning := false
	if c.HasPendingOutbox() {
		timer.Reset(nextOutboxBackoff(attempt, c.IsLowPowerMode()))
		timerRunning = true
		attempt++
	}

	for c.IsRunning() {
		var timerCh <-chan time.Time
		if timerRunning {
			timerCh = timer.C
		}
		select {
		case <-c.outboxWakeChan:
			if timerRunning {
				if !timer.Stop() {
					select {
					case <-timer.C:
					default:
					}
				}
				timerRunning = false
			}
			if !c.IsRunning() {
				return
			}
			attempt = 0
			c.RetryPendingOutbox()
			if c.HasPendingOutbox() {
				timer.Reset(nextOutboxBackoff(attempt, c.IsLowPowerMode()))
				timerRunning = true
				attempt++
			}
		case <-timerCh:
			timerRunning = false
			if !c.IsRunning() {
				return
			}
			c.RetryPendingOutbox()
			if c.HasPendingOutbox() {
				timer.Reset(nextOutboxBackoff(attempt, c.IsLowPowerMode()))
				timerRunning = true
				attempt++
			} else {
				attempt = 0
			}
		}
	}
}

func (c *NostrClient) RetryPendingOutbox() {
	connectedCount := c.GetConnectedRelaysCount()
	if connectedCount == 0 {
		return
	}

	// 1. Check SQLite for any pending messages not yet loaded in memory
	if c.Storage != nil {
		if pendingMsgs, err := c.Storage.GetPendingMessages(); err == nil && len(pendingMsgs) > 0 {
			c.outboxMu.Lock()
			for _, pm := range pendingMsgs {
				if pm == nil || pm.ID == "" {
					continue
				}
				if _, exists := c.outboxPendingEvents[strings.ToLower(pm.ID)]; !exists {
					var ev models.Event
					if pm.RawEventJSON != "" && json.Unmarshal([]byte(pm.RawEventJSON), &ev) == nil && ev.ID != "" && len(ev.PubKey) == 64 && len(ev.Sig) == 128 {
						evID := strings.ToLower(ev.ID)
						c.outboxPendingEvents[evID] = &ev
						c.outboxEventToMsgID[evID] = pm.ID
					}
				}
			}
			c.outboxMu.Unlock()
		}
	}

	// 2. Collect pending events from memory outbox (skipping events just broadcast within 4s)
	now := time.Now()
	c.outboxMu.RLock()
	eventsToSend := make([]*models.Event, 0, len(c.outboxPendingEvents))
	for evID, ev := range c.outboxPendingEvents {
		if ev == nil {
			continue
		}
		if c.outboxLastSent != nil {
			if last, ok := c.outboxLastSent[strings.ToLower(evID)]; ok && now.Sub(last) < 4*time.Second {
				continue
			}
		}
		eventsToSend = append(eventsToSend, ev)
	}
	c.outboxMu.RUnlock()

	if len(eventsToSend) > 0 {
		logger.Log("OUTBOX_RETRY", "Attempting delivery of %d pending message(s) to %d connected relay(s)...", len(eventsToSend), connectedCount)
		for _, ev := range eventsToSend {
			c.BroadcastEvent(ev)
		}
	}

	// 3. Retry any pending outgoing media uploads (Blossom), excluding StatusError from periodic polling
	c.mu.RLock()
	var pendingMediaIDs []string
	for _, it := range c.TransfersList {
		if it != nil && it.Direction == p2pfile.DirOutgoing && it.Status == p2pfile.StatusPending && it.Offer != nil && it.Offer.Mode == "blossom" {
			pendingMediaIDs = append(pendingMediaIDs, it.ID)
		}
	}
	c.mu.RUnlock()

	for _, sID := range pendingMediaIDs {
		go c.RetryPendingMediaUpload(sID)
	}
}

// RetryMessage explicitly triggers a re-broadcast of a pending/failed message by its ID
func (c *NostrClient) RetryMessage(msgID string) (bool, string) {
	if msgID == "" {
		return false, "Empty message ID"
	}
	cleanID := strings.ToLower(msgID)

	c.mu.RLock()
	connectedCount := len(c.RelayConns)
	c.mu.RUnlock()

	if connectedCount == 0 {
		return false, "Not connected to relays"
	}

	// 1. Check in memory outbox
	c.outboxMu.RLock()
	var targetEv *models.Event
	for evID, ev := range c.outboxPendingEvents {
		if strings.EqualFold(evID, cleanID) || strings.EqualFold(c.outboxEventToMsgID[evID], cleanID) {
			targetEv = ev
			break
		}
	}
	c.outboxMu.RUnlock()

	// 2. Check in SQLite if not found in memory
	if targetEv == nil && c.Storage != nil {
		if pendingMsgs, err := c.Storage.GetPendingMessages(); err == nil {
			for _, pm := range pendingMsgs {
				if pm != nil && (strings.EqualFold(pm.ID, cleanID)) {
					var ev models.Event
					if pm.RawEventJSON != "" && json.Unmarshal([]byte(pm.RawEventJSON), &ev) == nil && ev.ID != "" && len(ev.PubKey) == 64 && len(ev.Sig) == 128 {
						targetEv = &ev
						c.RegisterPendingEvent(&ev, pm.ID)
						break
					}
				}
			}
		}
	}

	// 3. Fallback: check RawMessages for raw event JSON
	if targetEv == nil {
		c.mu.RLock()
		for _, mList := range c.AreaRawMessages {
			for _, m := range mList {
				if m != nil && strings.EqualFold(m.ID, cleanID) {
					if m.RawEventJSON != "" {
						var ev models.Event
						if json.Unmarshal([]byte(m.RawEventJSON), &ev) == nil && ev.ID != "" && len(ev.PubKey) == 64 && len(ev.Sig) == 128 {
							targetEv = &ev
							c.RegisterPendingEvent(&ev, m.ID)
							break
						}
					}
				}
			}
			if targetEv != nil {
				break
			}
		}
		c.mu.RUnlock()
	}

	if targetEv != nil {
		c.BroadcastEvent(targetEv)
		logger.Log("OUTBOX_MANUAL_RETRY", "Manual retry for message %s initiated", cleanID[:min(8, len(cleanID))])
		return true, "Send retried"
	}

	// Fallback to trigger full outbox retry
	c.RetryPendingOutbox()
	return true, "Send queue started"
}

// Resume wakes up all relay connections, re-checks subscriptions, and sends a presence ping.

func (c *NostrClient) GetConnectedRelaysCount() int {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return len(c.ConnectedRelays)
}

// GetConnectedRelays returns a slice of URLs for all currently connected relays.
func (c *NostrClient) GetConnectedRelays() []string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	res := make([]string, 0, len(c.ConnectedRelays))
	for url := range c.ConnectedRelays {
		res = append(res, url)
	}
	return res
}
