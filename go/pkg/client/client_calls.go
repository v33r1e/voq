package client

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math/rand"
	"net"
	"strconv"
	"strings"
	"time"

	"nostr_bbs/pkg/clock"
	"nostr_bbs/pkg/crypto"
	"nostr_bbs/pkg/logger"
	"nostr_bbs/pkg/models"
	"nostr_bbs/pkg/voice"
)

func (c *NostrClient) recordCallEvent(callID, peerPK, peerNick string, isCaller bool, mode, state, durationStr string, callTS int64) {
	if c == nil || peerPK == "" {
		return
	}
	if callID == "" {
		callID = fmt.Sprintf("call_%s_%d", peerPK[:min(8, len(peerPK))], callTS)
	}
	msgID := callID
	if !strings.HasPrefix(msgID, "call_") {
		msgID = "call_" + msgID
	}

	isPQC := false
	if strings.Contains(mode, "pqc") || strings.Contains(mode, "PQC") {
		isPQC = true
	}
	c.mu.RLock()
	if c.ActiveCallPeer != nil && c.ActiveCallPeer["is_pqc"] == "true" {
		isPQC = true
	} else if c.ActiveCall != nil && c.ActiveCall.IsPQC {
		isPQC = true
	}
	c.mu.RUnlock()

	modeStr := "⚡ Direct P2P"
	if mode == "relay" {
		modeStr = "🌐 Nostr Relays"
	} else if mode == "tor" {
		modeStr = "🧅 Tor Onion"
	}
	if isPQC {
		modeStr += " ⚛️ PQC"
	}

	if callTS <= 0 {
		callTS = clock.Unix()
	}
	timeFormatted := models.FormatTimestamp(callTS)

	var callDesc string
	switch state {
	case "outgoing_ringing":
		callDesc = fmt.Sprintf("📞 Outgoing call [%s]\nTime: %s\nStatus: Calling...", modeStr, timeFormatted)
	case "incoming_ringing":
		callDesc = fmt.Sprintf("📞 Incoming call [%s]\nTime: %s\nStatus: Incoming call...", modeStr, timeFormatted)
	case "connected":
		callDesc = fmt.Sprintf("🎙️ Voice call [%s]\nTime: %s\nStatus: In call...", modeStr, timeFormatted)
	case "completed":
		if durationStr == "" {
			durationStr = "00:00"
		}
		callDesc = fmt.Sprintf("📞 Voice call [%s]\nTime: %s\nDuration: %s", modeStr, timeFormatted, durationStr)
	case "rejected_by_me":
		callDesc = fmt.Sprintf("📞 Incoming call [%s]\nTime: %s\nStatus: ❌ Declined", modeStr, timeFormatted)
	case "rejected_by_peer":
		callDesc = fmt.Sprintf("📞 Outgoing call [%s]\nTime: %s\nStatus: ❌ Declined by peer", modeStr, timeFormatted)
	case "missed":
		callDesc = fmt.Sprintf("📞 Incoming call [%s]\nTime: %s\nStatus: ❌ Missed", modeStr, timeFormatted)
	case "cancelled":
		callDesc = fmt.Sprintf("📞 Outgoing call [%s]\nTime: %s\nStatus: ❌ Cancelled / No answer", modeStr, timeFormatted)
	default:
		callDesc = fmt.Sprintf("📞 Voice call [%s]\nTime: %s", modeStr, timeFormatted)
	}

	myPKHex := strings.ToLower(hex.EncodeToString(c.PubKeyBytes))
	resolvedNick := c.FormatDisplayNick(peerNick, peerPK)
	if resolvedNick == "" || resolvedNick == peerPK {
		resolvedNick = peerPK[:min(8, len(peerPK))]
	}

	fromNick := c.Nickname
	fromPK := myPKHex
	toNick := resolvedNick
	if !isCaller {
		fromNick = resolvedNick
		fromPK = peerPK
		toNick = c.Nickname
	}

	callTags := [][]string{{"p", peerPK}}
	if isPQC {
		callTags = append(callTags, []string{"pq", "1"})
	}

	msgObj := &models.Message{
		ID:       msgID,
		Type:     "📞 VOICE_CALL",
		From:     fromNick,
		FromPK:   fromPK,
		To:       toNick,
		Subj:     "Voice Call",
		DateStr:  timeFormatted,
		TS:       callTS,
		Body:     callDesc,
		IsE2E:    true,
		PeerPK:   peerPK,
		PeerNick: resolvedNick,
		Status:   "sent",
		Tags:     callTags,
	}

	c.InsertMessageIntoThreads(msgObj)
	if c.Storage != nil {
		_ = c.Storage.InsertMessage("NETMAIL", msgObj)
	}
	c.MarkSnapshotDirty()
}

// IsTorActive checks if Tor routing is enabled and running for this client.

func (c *NostrClient) GetRecommendedCallMode() string {
	return "relay"
}

// PeerVoiceCapabilities describes the discovered network/Tor transport profile of a peer.
type PeerVoiceCapabilities struct {
	Nick          string   `json:"nick"`
	PK            string   `json:"pk"`
	TorActive     bool     `json:"tor_active"`
	TorIsolated   bool     `json:"tor_isolated"`
	DirectUDP     bool     `json:"direct_udp"`
	RelayStream   bool     `json:"relay_stream"`
	PrimaryRelays []string `json:"primary_relays,omitempty"`
	LastSeen      int64    `json:"last_seen"`
}

// ModeCompatibility describes the usability of a specific calling mode for a specific peer.
type ModeCompatibility struct {
	Mode        string `json:"mode"`        // "relay", "tor", "direct"
	Available   bool   `json:"available"`   // true if viable
	Recommended bool   `json:"recommended"` // true if recommended
	StatusText  string `json:"status_text"` // short badge text
	Reason      string `json:"reason"`      // user explanation
}

// CallCompatibilityMatrix summarizes the negotiated transport options for the UI.
type CallCompatibilityMatrix struct {
	TargetNick      string                       `json:"target_nick"`
	TargetPK        string                       `json:"target_pk"`
	LocalTor        bool                         `json:"local_tor"`
	PeerTor         bool                         `json:"peer_tor"`
	PeerTorKnown    bool                         `json:"peer_tor_known"`
	RecommendedMode string                       `json:"recommended_mode"`
	Modes           map[string]ModeCompatibility `json:"modes"`
}

// RecordPeerCapabilities records or updates the transport capabilities of a peer.
func (c *NostrClient) RecordPeerCapabilities(pk, nick string, torActive, torIsolated, directUDP bool) {
	if c == nil || pk == "" {
		return
	}
	pk = strings.ToLower(pk)
	c.peerCapsMu.Lock()
	defer c.peerCapsMu.Unlock()
	if c.peerCapsMap == nil {
		c.peerCapsMap = make(map[string]*PeerVoiceCapabilities)
	}
	caps := &PeerVoiceCapabilities{
		Nick:        nick,
		PK:          pk,
		TorActive:   torActive,
		TorIsolated: torIsolated,
		DirectUDP:   directUDP,
		RelayStream: true,
		LastSeen:    clock.Unix(),
	}
	c.peerCapsMap[pk] = caps
	if nick != "" && !isSnippetOrHex(nick, pk) {
		c.peerCapsMap[strings.ToLower(nick)] = caps
		c.mu.Lock()
		if c.AuthorNicks == nil {
			c.AuthorNicks = make(map[string]string)
		}
		c.AuthorNicks[pk] = nick
		c.mu.Unlock()
	}
	logger.Log("PEER_CAPS", "Recorded capabilities for <%s> (%s): TorActive=%v TorIsolated=%v DirectUDP=%v", nick, pk[:min(8, len(pk))], torActive, torIsolated, directUDP)
}

// GetPeerCapabilities returns the last known transport capabilities of a peer.
func (c *NostrClient) GetPeerCapabilities(target string) *PeerVoiceCapabilities {
	if c == nil || target == "" {
		return nil
	}
	targetClean := strings.ToLower(strings.TrimSpace(target))
	targetPK := c.ResolveTargetPubkey(targetClean)
	if hexTarget, err := crypto.ParseNostrAddress(targetPK); err == nil {
		targetPK = hexTarget
	}
	targetPK = strings.ToLower(targetPK)

	c.peerCapsMu.RLock()
	defer c.peerCapsMu.RUnlock()
	if c.peerCapsMap == nil {
		return nil
	}
	if caps, ok := c.peerCapsMap[targetPK]; ok {
		return caps
	}
	if caps, ok := c.peerCapsMap[targetClean]; ok {
		return caps
	}
	return nil
}

// SendCallSignal sends a call signaling payload wrapped in NIP-59 Gift Wrap (PQC hybrid ML-KEM-768 if peer has PQ key, otherwise classical Gift Wrap).
// It broadcasts both an ephemeral Kind 20004 Gift Wrap (for zero-latency real-time delivery without relay storage)
// and a Kind 1059 Gift Wrap (with NIP-40 expiration tag for reliability during mobile backgrounding).
func (c *NostrClient) SendCallSignal(targetPK string, targetPKBytes []byte, payloadJSON []byte, signalType string, callID string, expSeconds int64, relays ...string) (*models.Event, *models.Event, error) {
	if expSeconds <= 0 {
		expSeconds = 180
	}
	expTs := fmt.Sprintf("%d", clock.Unix()+expSeconds)

	rumorTags := [][]string{
		{"p", targetPK},
		{"nick", c.Nickname},
		{"call_signal", signalType},
		{"expiration", expTs},
	}
	if callID != "" {
		rumorTags = append(rumorTags, []string{"call_id", callID})
	}
	if len(c.PQEncKeyBytes) > 0 {
		rumorTags = append(rumorTags, []string{"pq_ek", hex.EncodeToString(c.PQEncKeyBytes)})
	}
	if len(c.PQ2EncKeyBytes) > 0 && c.PQ2Alg != "" {
		rumorTags = append(rumorTags, []string{"pq2_ek", c.PQ2Alg, crypto.EncodePQ2Base64(c.PQ2EncKeyBytes)})
	}

	outerTags := [][]string{
		{"p", targetPK},
		{"expiration", expTs},
	}

	peerPQKey, hasPQ := c.GetPeerPQKey(targetPK)
	isPQC := hasPQ && len(peerPQKey) == crypto.PQEncapsulationKeySize768
	peerPQ2Alg, peerPQ2Key, _ := c.GetPeerPQ2Key(targetPK)
	if isPQC {
		rumorTags = append(rumorTags, []string{"pq", "1"})
	}

	rumorContent := string(payloadJSON)
	var evEph *models.Event
	var evWrap *models.Event
	var err error

	_ = c.WithPrivKey(func(priv []byte) error {
		if isPQC {
			evEph, err = crypto.WrapGiftPQ2WithOuterTags(priv, targetPKBytes, peerPQKey, peerPQ2Alg, peerPQ2Key, models.KIND_RUMOR, models.KIND_EPHEMERAL_DM, rumorContent, rumorTags, outerTags)
			evWrap, _ = crypto.WrapGiftPQ2WithOuterTags(priv, targetPKBytes, peerPQKey, peerPQ2Alg, peerPQ2Key, models.KIND_RUMOR, models.KIND_GIFT_WRAP, rumorContent, rumorTags, outerTags)
		} else {
			evEph, err = crypto.WrapGiftWithOuterTags(priv, targetPKBytes, models.KIND_RUMOR, models.KIND_EPHEMERAL_DM, rumorContent, rumorTags, outerTags)
			evWrap, _ = crypto.WrapGiftWithOuterTags(priv, targetPKBytes, models.KIND_RUMOR, models.KIND_GIFT_WRAP, rumorContent, rumorTags, outerTags)
		}
		return err
	})

	if err != nil {
		return nil, nil, err
	}

	if evEph != nil {
		c.BroadcastEvent(evEph)
		for _, r := range relays {
			if r != "" {
				c.SendAudioEvent(evEph, r, "")
			}
		}
	}
	if evWrap != nil {
		c.BroadcastEvent(evWrap)
	}

	return evEph, evWrap, nil
}

func (c *NostrClient) ProbePeerCapabilities(targetNick string) {
	targetPK := c.ResolveTargetPubkey(targetNick)
	if targetPK == "" {
		return
	}
	if hexTarget, err := crypto.ParseNostrAddress(targetPK); err == nil {
		targetPK = hexTarget
	}
	targetPKBytes, err := hex.DecodeString(targetPK)
	if err != nil || len(targetPKBytes) != 32 {
		return
	}

	isLocalTor := c.IsTorActive()
	probeMap := map[string]interface{}{
		"action":       "VOICE_CAPS_PROBE",
		"caller_nick":  c.Nickname,
		"is_tor":       isLocalTor,
		"tor_isolated": isLocalTor,
		"direct_udp":   !isLocalTor,
		"ts":           clock.Unix(),
	}

	payloadBytes, _ := json.Marshal(probeMap)
	_, _, err = c.SendCallSignal(targetPK, targetPKBytes, payloadBytes, "caps_probe", "", 30)
	if err != nil {
		logger.Log("PEER_CAPS_PROBE_ERR", "Failed to send capability probe to <%s>: %v", targetNick, err)
		return
	}
	logger.Log("PEER_CAPS_PROBE", "Sent PQC Gift Wrap capability probe to <%s> (%s)", targetNick, targetPK[:min(8, len(targetPK))])
}

// buildVoiceFrameTags constructs Kind 20006 tags, using a metadata-free blind #t topic
// when blind_voice_v1 is negotiated, or legacy #p/#from/#net/#c tags otherwise.
func (c *NostrClient) buildVoiceFrameTags(session *voice.VoiceStreamSession, peerPKHex, codec, primary, backup string) [][]string {
	if bt := session.GetBlindTopic(); bt != "" {
		return [][]string{{"t", bt}}
	}
	netType := "clearnet"
	if c.IsTorActive() || session.IsTor {
		netType = "tor"
	}
	myPKHex := ""
	if len(c.PubKeyBytes) == 32 {
		myPKHex = hex.EncodeToString(c.PubKeyBytes)
	}
	tags := [][]string{
		{"p", peerPKHex},
		{"from", myPKHex},
		{"net", netType},
		{"c", codec},
	}
	if primary != "" && backup != "" {
		tags = append(tags, []string{"route", primary, backup})
	}
	return tags
}

// GetCallCompatibilityMatrix returns the negotiated transport options between local and remote endpoints.
func (c *NostrClient) GetCallCompatibilityMatrix(targetNick string) CallCompatibilityMatrix {
	localTor := c.IsTorActive()
	targetPK := c.ResolveTargetPubkey(targetNick)
	if hexTarget, err := crypto.ParseNostrAddress(targetPK); err == nil {
		targetPK = hexTarget
	}
	caps := c.GetPeerCapabilities(targetNick)
	peerTor := false
	peerKnown := false
	if caps != nil {
		peerTor = caps.TorActive
		peerKnown = true
	}

	isOnionTarget := strings.Contains(strings.ToLower(targetNick), ".onion") || strings.Contains(strings.ToLower(targetPK), ".onion")
	if isOnionTarget {
		peerTor = true
		peerKnown = true
	}

	matrix := CallCompatibilityMatrix{
		TargetNick:   targetNick,
		TargetPK:     targetPK,
		LocalTor:     localTor,
		PeerTor:      peerTor,
		PeerTorKnown: peerKnown,
		Modes:        make(map[string]ModeCompatibility),
	}

	// 1. Relay Stream (Universal cross-network bridge via Nostr relays for Clearnet and Tor)
	matrix.Modes["relay"] = ModeCompatibility{
		Mode:        "relay",
		Available:   true,
		Recommended: true,
		StatusText:  "Compatible (Recommended)",
		Reason:      "100% connectivity through any networks, NAT, firewalls and Tor bridges (E2E)",
	}
	matrix.RecommendedMode = "relay"

	// 3. Direct UDP (strictly disabled when either party is in Tor or target is an onion destination, or when peer Clearnet status is unverified)
	if localTor || (c.TorMgr != nil && c.TorMgr.IsEnabled) {
		matrix.Modes["direct"] = ModeCompatibility{
			Mode:        "direct",
			Available:   false,
			Recommended: false,
			StatusText:  "Unavailable (Tor enabled)",
			Reason:      "Direct UDP is blocked while Tor is enabled to protect your IP address.",
		}
	} else if peerTor || isOnionTarget {
		matrix.Modes["direct"] = ModeCompatibility{
			Mode:        "direct",
			Available:   false,
			Recommended: false,
			StatusText:  "Unavailable (Peer on Tor)",
			Reason:      "The peer is on the Tor network (direct UDP is blocked to protect IP addresses).",
		}
	} else if !peerKnown {
		matrix.Modes["direct"] = ModeCompatibility{
			Mode:        "direct",
			Available:   false,
			Recommended: false,
			StatusText:  "Awaiting Clearnet verification",
			Reason:      "Peer network status is not confirmed yet. Direct UDP requires confirmed Clearnet on both sides.",
		}
	} else if caps != nil && !caps.DirectUDP {
		matrix.Modes["direct"] = ModeCompatibility{
			Mode:        "direct",
			Available:   false,
			Recommended: false,
			StatusText:  "Unavailable (UDP disabled)",
			Reason:      "The peer has direct UDP disabled or its ports are closed.",
		}
	} else {
		matrix.Modes["direct"] = ModeCompatibility{
			Mode:        "direct",
			Available:   true,
			Recommended: false,
			StatusText:  "Compatible (Clearnet P2P)",
			Reason:      "Direct P2P UDP stream (minimal latency ~20ms, Clearnet without relay limits).",
		}
	}

	matrix.RecommendedMode = "relay"
	return matrix
}

// GetCallCompatibilityMatrixJSON returns JSON formatted compatibility matrix for UI layers.
func (c *NostrClient) GetCallCompatibilityMatrixJSON(targetNick string) string {
	matrix := c.GetCallCompatibilityMatrix(targetNick)
	b, _ := json.Marshal(matrix)
	return string(b)
}

// Voice Calling
func (c *NostrClient) StartCall(targetNick, mode string) bool {
	c.mu.Lock()
	if c.ActiveCall != nil {
		c.ActiveCall.Stop()
		c.ActiveCall = nil
	}
	c.ActiveCallAnswered = false
	c.ActiveCallPeer = nil
	c.activeCallPQDecapKey = nil
	if c.activeCallPQ2DecapKey != nil {
		c.activeCallPQ2DecapKey.Destroy()
		c.activeCallPQ2DecapKey = nil
	}
	c.mu.Unlock()

	callerPQDecapKey, callerPQEncKeyBytes, pqErr := crypto.GeneratePQKeyPair()
	if pqErr == nil {
		c.mu.Lock()
		c.activeCallPQDecapKey = callerPQDecapKey
		c.mu.Unlock()
	}
	callerPQ2DecapKey, callerPQ2EncKeyBytes, pq2Err := crypto.GeneratePQ2KeyPair()
	if pq2Err == nil {
		c.mu.Lock()
		c.activeCallPQ2DecapKey = callerPQ2DecapKey
		c.mu.Unlock()
	}

	if c.SecretGroups != nil {
		c.SecretGroups.LeaveVoice()
	}

	targetPK := c.ResolveTargetPubkey(targetNick)
	if targetPK == "" {
		c.SetStatus(fmt.Sprintf("Peer '%s' not found", targetNick))
		return false
	}

	if hexTarget, err := crypto.ParseNostrAddress(targetPK); err == nil {
		targetPK = hexTarget
	}
	targetPKBytes, err := hex.DecodeString(targetPK)
	if err != nil || len(targetPKBytes) != 32 {
		c.SetStatus("Invalid peer key")
		return false
	}

	var sharedSecret []byte
	_ = c.WithPrivKey(func(priv []byte) error {
		sharedSecret, _ = crypto.GetSharedSecret(priv, targetPKBytes)
		return nil
	})

	isStrictTor := c.TorMgr != nil && c.TorMgr.IsStrictTorOnly()
	isLocalTor := c.IsTorActive()
	if isStrictTor && !isLocalTor {
		logger.Log("TOR_CALL", "Blocked outbound call in Secret mode: Tor is not running")
		c.SetStatus("Secret mode: Tor/Orbot is required for calls")
		return false
	}

	// Mode resolution: if empty or auto, use recommended mode from compatibility matrix
	if mode == "" || strings.EqualFold(mode, "auto") {
		matrix := c.GetCallCompatibilityMatrix(targetNick)
		if matrix.RecommendedMode != "" {
			mode = matrix.RecommendedMode
		} else {
			mode = "relay"
		}
	}

	var session *voice.VoiceStreamSession
	var onionAddr string
	myPort := 20000 + rand.Intn(10000)

	peerCaps := c.GetPeerCapabilities(targetPK)
	if peerCaps == nil && targetNick != "" {
		peerCaps = c.GetPeerCapabilities(targetNick)
	}
	peerIsTor := peerCaps != nil && peerCaps.TorActive
	isOnionPeer := strings.Contains(strings.ToLower(targetNick), ".onion") || strings.Contains(strings.ToLower(targetPK), ".onion")

	if mode == "tor" {
		mode = "relay"
	}

	if mode == "direct" && (isStrictTor || isLocalTor || peerIsTor || isOnionPeer) {
		logger.Log("TOR_CALL", "Direct UDP impossible (strictTor=%v, localTor=%v, peerIsTor=%v, onion=%v). Switching call mode to Relay.", isStrictTor, isLocalTor, peerIsTor, isOnionPeer)
		if isLocalTor || isStrictTor {
			c.SetStatus("🧅 Tor active locally (UDP unavailable) -> switched to Nostr relays")
		} else {
			c.SetStatus("🧅 Peer is on Tor (UDP unavailable) -> switched to Nostr relays")
		}
		mode = "relay"
	}

	if mode == "relay" {
		var err error
		session, err = voice.NewVoiceStreamSession(true, "", 0, 0, sharedSecret, "relay")
		if err != nil {
			c.SetStatus("Audio initialization error")
			return false
		}
		targetPKCopy := targetPK
		// In 1-on-1 P2P relay calls, simulcast is NEVER needed (there is only 1 peer).
		// By default, Opus 16kHz Wideband CBR 32 kbps (Studio Quality) is used for pure Clearnet and asymmetric Clearnet <-> Tor calls.
		// Codec2 1200 bps is engaged ONLY via the manual toggle (Codec2 button), synchronized to both peers.
		session.SimulcastEnabled = false
		session.DynamicCodec = "opus"
		session.ForcedCodec = false
		if isLocalTor || peerIsTor || c.IsTorActive() {
			session.IsTor = true
		} else {
			session.IsTor = false
		}
		session.RelaySimulcastBroadcastFn = func(codec string, b64Ciphertext string) error {
			session.RLock()
			primary := session.PrimaryRelay
			backup := session.BackupRelay
			dual := ""
			if time.Now().Before(session.MigrationDualStreamUntil) {
				dual = session.OldPrimaryRelay
			}
			session.RUnlock()

			tags := c.buildVoiceFrameTags(session, targetPKCopy, codec, primary, backup)
			ev := c.CreateEphemeralVoiceEvent(b64Ciphertext, tags)
			session.MarkSentEventID(ev.ID)

			c.SendAudioEvent(ev, primary, backup, dual)
			return nil
		}
		session.RelayBroadcastFn = func(b64Ciphertext string) error {
			cName := "opus"
			if session.DynamicCodec == "adpcm" {
				cName = "adpcm"
			} else if session.DynamicCodec == "codec2" {
				cName = "codec2"
			} else if session.DynamicCodec == "pcm" {
				cName = "pcm"
			}
			return session.RelaySimulcastBroadcastFn(cName, b64Ciphertext)
		}
	} else if mode != "tor" {
		mode = "direct"
		var err error
		session, err = voice.NewVoiceStreamSession(true, "", 0, myPort, sharedSecret, "direct")
		if err != nil {
			c.SetStatus("Audio initialization error")
			return false
		}
	}

	var offerPrimary, offerBackup string
	if mode == "relay" {
		offerPrimary, offerBackup = c.SelectBestStreamingVoiceRelays()
		if offerPrimary == "" {
			vRelays := models.GetDefaultVoiceRelays()
			if len(vRelays) >= 2 {
				offerPrimary, offerBackup = vRelays[0], vRelays[1]
			} else if len(vRelays) == 1 {
				offerPrimary = vRelays[0]
			} else {
				offerPrimary = "wss://relay.snort.social"
				offerBackup = "wss://purplerelay.com"
			}
		}
		session.PrimaryRelay = offerPrimary
		session.BackupRelay = offerBackup
		go c.EnsureRelayConnected(offerPrimary)
		go c.EnsureRelayConnected(offerBackup)
		myPKHex := strings.ToLower(hex.EncodeToString(c.PubKeyBytes))
		go c.SubscribeVoiceP2P(myPKHex, offerPrimary, offerBackup)
		logger.Log("CALL_ROUTE", "Caller selected fast streaming relay route: Primary=%s Backup=%s", offerPrimary, offerBackup)
	}

	if !voice.HasOpusSupport() {
		session.DynamicCodec = "adpcm"
		if isLocalTor || peerIsTor || isOnionPeer || c.IsTorActive() {
			session.IsTor = true
		}
		logger.Log("CALL_CODEC", "Opus unavailable locally (Mobile/Android) -> initialized session with ADPCM")
	} else if isLocalTor || peerIsTor || isOnionPeer || c.IsTorActive() {
		session.IsTor = true
		session.DynamicCodec = "opus"
		logger.Log("TOR_CALL", "Heterogeneous Clearnet<->Tor call (localTor=%v, peerTor=%v) -> using Opus 16kHz Wideband with Tor jitter cushion", isLocalTor, peerIsTor)
	} else {
		session.IsTor = false
		session.DynamicCodec = "opus"
	}
	if c.DisableHardwareAudio {
		session.DisableHardwareAudio = true
	}

	session.PeerPK = targetPK
	callID := fmt.Sprintf("call_%s_%d", targetPK[:min(8, len(targetPK))], time.Now().UnixNano())
	c.currentCallID = callID
	session.CallID = callID

	timeoutDur := 35 * time.Second
	if isLocalTor || c.IsTorActive() {
		timeoutDur = 45 * time.Second
	}
	c.mu.RLock()
	if c.OutgoingCallTimeout > 0 {
		timeoutDur = c.OutgoingCallTimeout
	}
	c.mu.RUnlock()
	offerTTL := int64(timeoutDur.Seconds()) + 15
	if offerTTL < 15 {
		offerTTL = 15
	}

	myPKHex := strings.ToLower(hex.EncodeToString(c.PubKeyBytes))
	offerMap := map[string]interface{}{
		"action":         "VOICE_CALL_OFFER",
		"mode":           mode,
		"caller_nick":    c.Nickname,
		"caller_pk":      myPKHex,
		"callee_pk":      targetPK,
		"call_id":        callID,
		"ts":             clock.Unix(),
		"offer_ttl":      offerTTL,
		"is_tor":         isLocalTor,
		"caller_is_tor":  isLocalTor,
		"has_opus":       voice.HasOpusSupport(),
		"codec":          session.DynamicCodec,
		"ascii_video":    true,
		"blind_voice_v1": true,
		"relays":         c.GetRelayLatencies(),
		"primary_relay":  offerPrimary,
		"backup_relay":   offerBackup,
	}
	if callerPQEncKeyBytes != nil {
		offerMap["pq_ek"] = hex.EncodeToString(callerPQEncKeyBytes)
	}
	if callerPQ2EncKeyBytes != nil {
		offerMap["pq2_alg"] = crypto.PQ2AlgHQC128V5
		offerMap["pq2_ek"] = crypto.EncodePQ2Base64(callerPQ2EncKeyBytes)
	}
	if mode == "direct" {
		myPort = session.LocalPort
		pubIP, pubPort := voice.GetPublicDirectEndpoint(session.UDPConn, myPort)
		offerMap["ip"] = pubIP
		offerMap["port"] = pubPort
		offerMap["lan_ips"] = voice.GetLocalIPs()
		offerMap["lan_port"] = myPort
		logger.Log("CALL_OFFER_UDP", "Caller endpoint: %s:%d, LAN: %v:%d", pubIP, pubPort, offerMap["lan_ips"], myPort)
	} else if mode == "tor" {
		offerMap["onion"] = onionAddr
		offerMap["port"] = myPort
		offerMap["lan_ips"] = voice.GetLocalIPs()
		offerMap["lan_port"] = myPort
	}

	if err := session.Start(); err != nil {
		c.SetStatus("Failed to start audio")
		return false
	}

	session.OnRemoteHangup = func() {
		myPKHex := strings.ToLower(hex.EncodeToString(c.PubKeyBytes))
		go c.UnsubscribeVoiceP2P(myPKHex)
		c.mu.Lock()
		wasAnswered := c.ActiveCallAnswered || (c.ActiveCall != nil && c.ActiveCall.IsAnswered)
		durStr := ""
		if c.ActiveCall != nil {
			durStr = c.ActiveCall.GetDurationStr()
			c.ActiveCall.Stop()
			c.ActiveCall = nil
		}
		c.ActiveCallAnswered = false
		peer := c.ActiveCallPeer
		c.ActiveCallPeer = nil
		c.mu.Unlock()

		nick := ""
		if peer != nil {
			nick = peer["nick"]
			peerPK := peer["pk"]
			callID := peer["call_id"]
			modeStr := peer["mode"]
			if peer["is_pqc"] == "true" {
				modeStr += " pqc"
			}
			isCaller := (peer["is_caller"] == "true")
			startTS, _ := strconv.ParseInt(peer["start_ts"], 10, 64)
			if startTS == 0 {
				startTS = clock.Unix()
			}
			if wasAnswered {
				c.recordCallEvent(callID, peerPK, nick, isCaller, modeStr, "completed", durStr, startTS)
			} else {
				if isCaller {
					c.recordCallEvent(callID, peerPK, nick, isCaller, modeStr, "rejected_by_peer", "", startTS)
				} else {
					c.recordCallEvent(callID, peerPK, nick, isCaller, modeStr, "missed", "", startTS)
				}
			}
		}
		c.SetStatus(fmt.Sprintf("📞 Peer <%s> ended the call", nick))
		if c.OnCallHangup != nil {
			c.OnCallHangup()
		}
	}

	session.EchoMode = c.EchoMode
	if c.PreferredScramblerMode != "" && c.PreferredScramblerMode != voice.ScramblerOff {
		session.SetScramblerMode(c.PreferredScramblerMode)
	}
	nowTS := clock.Unix()
	targetNickResolved := c.FormatDisplayNick(targetNick, targetPK)
	c.mu.Lock()
	c.IncomingCall = nil
	c.ActiveCall = session
	c.ActiveCallPeer = map[string]string{
		"nick":          targetNickResolved,
		"pk":            targetPK,
		"mode":          mode,
		"call_id":       callID,
		"start_ts":      fmt.Sprintf("%d", nowTS),
		"is_caller":     "true",
		"is_local_tor":  fmt.Sprintf("%v", isLocalTor),
		"is_peer_tor":   fmt.Sprintf("%v", mode == "tor"),
		"primary_relay": offerPrimary,
		"backup_relay":  offerBackup,
	}
	c.ActiveCallAnswered = false
	c.mu.Unlock()

	c.recordCallEvent(callID, targetPK, targetNickResolved, true, mode, "outgoing_ringing", "", nowTS)

	callPayload, _ := json.Marshal(offerMap)
	evEph, evWrap, err := c.SendCallSignal(targetPK, targetPKBytes, callPayload, "offer", callID, 180, offerPrimary, offerBackup)
	if err != nil {
		logger.Log("START_CALL_ERR", "Failed to wrap call offer in Gift Wrap: %v", err)
	}

	c.mu.Lock()
	if c.currentCallID == callID && !c.ActiveCallAnswered {
		c.pendingOfferCallID = callID
		c.pendingOfferEph = evEph
		c.pendingOfferPrimary = offerPrimary
		c.pendingOfferBackup = offerBackup
	}
	c.mu.Unlock()

	ephID := ""
	if evEph != nil {
		ephID = evEph.ID[:min(8, len(evEph.ID))]
	}
	wrapID := ""
	if evWrap != nil {
		wrapID = evWrap.ID[:min(8, len(evWrap.ID))]
	}
	logger.Log("START_CALL", "Target=<%s> CallID=%s Mode=%s TargetPK=%s EvEph=%s EvWrap=%s Relays=%d Timeout=%v", targetNick, callID, mode, targetPK[:min(8, len(targetPK))], ephID, wrapID, c.GetConnectedRelaysCount(), timeoutDur)

	// Safe Signaling Burst Retry: retry up to 18s for Tor cold-start relay connections
	go func(targetCallID string, ephEv, wrapEv *models.Event) {
		retries := []time.Duration{
			350 * time.Millisecond,
			1000 * time.Millisecond,
			2500 * time.Millisecond,
			5000 * time.Millisecond,
			10000 * time.Millisecond,
			18000 * time.Millisecond,
		}
		for i, waitDur := range retries {
			time.Sleep(waitDur)
			c.mu.RLock()
			ac := c.ActiveCall
			ans := c.ActiveCallAnswered
			curID := c.currentCallID
			c.mu.RUnlock()
			if ac != nil && !ans && curID == targetCallID {
				logger.Log("CALL_BURST_RETRY", "Retrying offer for CallID=%s (waiting for answer)", targetCallID)
				if ephEv != nil {
					c.BroadcastEvent(ephEv)
					if offerPrimary != "" || offerBackup != "" {
						c.SendAudioEvent(ephEv, offerPrimary, offerBackup)
					}
				}
				if wrapEv != nil && i < 4 {
					c.BroadcastEvent(wrapEv)
				}
			} else {
				break
			}
		}
	}(callID, evEph, evWrap)

	// Outgoing Call Unanswered Ringing Timeout: if peer does not answer within timeoutDur,
	// automatically cancel the call, send VOICE_CALL_HANGUP, stop audio session, record event, and notify UI listeners.
	go func(targetCallID string, tPK string, tPKBytes []byte, targetNick, modeStr, pRelay, bRelay string, startTS int64, sess *voice.VoiceStreamSession, waitDur time.Duration) {
		timer := time.NewTimer(waitDur)
		defer timer.Stop()

		sessCtx := context.Background()
		if sess != nil {
			sessCtx = sess.Context()
		}

		select {
		case <-timer.C:
		case <-sessCtx.Done():
			// Call was answered or ended early; exit goroutine immediately
			return
		}

		c.mu.Lock()
		if c.ActiveCall != nil && !c.ActiveCallAnswered && c.currentCallID == targetCallID {
			logger.Log("CALL_OUTGOING_TIMEOUT", "Outgoing call %s to <%s> timed out after %v (peer offline or unanswered)", targetCallID, targetNick, waitDur)
			if c.ActiveCall != nil {
				c.ActiveCall.Stop()
				c.ActiveCall = nil
			}
			c.ActiveCallPeer = nil
			c.ActiveCallAnswered = false
			c.currentCallID = ""
			if c.pendingOfferCallID == targetCallID {
				c.pendingOfferCallID = ""
				c.pendingOfferEph = nil
				c.pendingOfferPrimary = ""
				c.pendingOfferBackup = ""
			}
			if c.recentHangups == nil {
				c.recentHangups = make(map[string]int64)
			}
			c.recentHangups[targetCallID] = clock.Unix()
			c.mu.Unlock()

			myPKHex := strings.ToLower(hex.EncodeToString(c.PubKeyBytes))
			go c.UnsubscribeVoiceP2P(myPKHex)
			hPayload, _ := json.Marshal(map[string]interface{}{
				"action":    "VOICE_CALL_HANGUP",
				"call_id":   targetCallID,
				"peer_pk":   tPK,
				"sender_pk": myPKHex,
				"ts":        clock.Unix(),
			})
			_, _, _ = c.SendCallSignal(tPK, tPKBytes, hPayload, "hangup", targetCallID, 180, pRelay, bRelay)

			c.recordCallEvent(targetCallID, tPK, targetNick, true, modeStr, "cancelled", "", startTS)
			c.SetStatus(fmt.Sprintf("📞 Peer <%s> is not answering (timeout)", targetNick))
			if c.OnCallHangup != nil {
				c.OnCallHangup()
			}
		} else {
			c.mu.Unlock()
		}
	}(callID, targetPK, targetPKBytes, targetNickResolved, mode, offerPrimary, offerBackup, nowTS, session, timeoutDur)

	modeLabel := "⚡ Direct P2P"
	if mode == "relay" {
		modeLabel = "🌐 Nostr Relays"
	} else if mode == "tor" {
		modeLabel = "🧅 Tor Onion"
	}
	c.SetStatus(fmt.Sprintf("📞 Calling <%s> [%s] (%d relays)... Waiting for answer...", targetNick, modeLabel, c.GetConnectedRelaysCount()))
	return true
}

// ResendPendingCallOfferToRelay re-broadcasts an active unanswered ephemeral offer
// to a relay that just finished connecting/subscribing (e.g. during Tor cold-start).
func (c *NostrClient) ResendPendingCallOfferToRelay(rc *RelayConnection) {
	if c == nil || rc == nil || !rc.IsConnected() {
		return
	}
	c.mu.RLock()
	active := c.ActiveCall != nil && !c.ActiveCallAnswered && c.pendingOfferEph != nil && c.pendingOfferCallID != "" && c.pendingOfferCallID == c.currentCallID
	ev := c.pendingOfferEph
	callID := c.pendingOfferCallID
	c.mu.RUnlock()
	if !active || ev == nil {
		return
	}
	logger.Log("CALL_RELAY_REBROADCAST", "Re-sending pending offer CallID=%s to newly ready relay %s", callID, rc.URL)
	_ = rc.SendEventDirect(ev)
}

func (c *NostrClient) AcceptIncomingCall() {
	c.mu.Lock()
	inc := c.IncomingCall
	if inc == nil {
		c.mu.Unlock()
		return
	}
	c.IncomingCall = nil
	oldCall := c.ActiveCall
	c.ActiveCall = nil
	c.ActiveCallAnswered = false
	c.mu.Unlock()

	if oldCall != nil {
		logger.Log("CALL_CLEANUP", "Stopping previous dangling call session before accepting new call")
		oldCall.Stop()
	}
	if c.SecretGroups != nil {
		c.SecretGroups.LeaveVoice()
	}

	callerPK, _ := inc["caller_pk"].(string)
	callerIP, _ := inc["ip"].(string)
	callerOnion, _ := inc["onion"].(string)
	var callerPort int
	if pt, ok := inc["port"].(float64); ok {
		callerPort = int(pt)
	} else if pt, ok := inc["port"].(int); ok {
		callerPort = pt
	}
	var callerLANPort int
	if pt, ok := inc["lan_port"].(float64); ok {
		callerLANPort = int(pt)
	} else if pt, ok := inc["lan_port"].(int); ok {
		callerLANPort = pt
	}
	var callerLANIPs []string
	if rawList, ok := inc["lan_ips"].([]interface{}); ok {
		for _, item := range rawList {
			if s, ok := item.(string); ok && s != "" {
				callerLANIPs = append(callerLANIPs, s)
			}
		}
	} else if strList, ok := inc["lan_ips"].([]string); ok {
		callerLANIPs = append(callerLANIPs, strList...)
	}
	isStrictTor := c.TorMgr != nil && c.TorMgr.IsStrictTorOnly()
	isLocalTor := c.IsTorActive()
	if isStrictTor && !isLocalTor {
		logger.Log("TOR_CALL", "Blocked incoming call acceptance in Secret mode: Tor is not running")
		c.SetStatus("Secret mode: Tor/Orbot is required for calls")
		return
	}
	mode, _ := inc["mode"].(string)
	if mode == "" {
		mode = "relay"
	}
	if mode == "tor" {
		if !isLocalTor {
			logger.Log("CALL_MODE_FALLBACK", "Peer requested Tor mode, but local Tor is unavailable. Falling back to relay mode.")
			c.SetStatus("🧅 Tor is not running -> switched to Nostr relays")
			mode = "relay"
		}
	}
	callerIsTor, _ := inc["caller_is_tor"].(bool)
	if !callerIsTor {
		callerIsTor, _ = inc["is_tor"].(bool)
	}
	if mode == "direct" && (isStrictTor || isLocalTor || callerIsTor) {
		logger.Log("CALL_MODE_FALLBACK", "Direct UDP impossible (strictTor=%v, localTor=%v, callerIsTor=%v). Falling back to relay mode.", isStrictTor, isLocalTor, callerIsTor)
		if isLocalTor || isStrictTor {
			c.SetStatus("🧅 Tor active locally (UDP unavailable) -> switched to Nostr relays")
		} else {
			c.SetStatus("🧅 Peer is in Tor (UDP unavailable) -> switched to Nostr relays")
		}
		mode = "relay"
	}
	callerNick, _ := inc["caller_nick"].(string)
	if callerNick == "" {
		callerNick = callerPK[:min(8, len(callerPK))]
	}
	callID, _ := inc["call_id"].(string)

	callerPKBytes, _ := hex.DecodeString(callerPK)
	var sharedSecret []byte
	_ = c.WithPrivKey(func(priv []byte) error {
		sharedSecret, _ = crypto.GetSharedSecret(priv, callerPKBytes)
		return nil
	})

	// Post-Quantum Handshake (v1 ML-KEM-768 or v2 Triple-Hybrid ML-KEM-768 + HQC-128)
	callerPQ_EKHex, _ := inc["pq_ek"].(string)
	callerPQ2Alg, _ := inc["pq2_alg"].(string)
	callerPQ2_EKB64, _ := inc["pq2_ek"].(string)
	var pqCiphertext []byte
	var pq2Ciphertext []byte
	var pq2UsedAlg string
	isPQC := false
	if callerPQ_EKHex != "" {
		if ekBytes, err := hex.DecodeString(callerPQ_EKHex); err == nil && len(ekBytes) == crypto.PQEncapsulationKeySize768 {
			if pqSec, pqCT, err := crypto.EncapsulatePQ(ekBytes); err == nil {
				usedTriple := false
				if callerPQ2_EKB64 != "" && crypto.IsSupportedPQ2Alg(callerPQ2Alg) {
					if ek2Bytes, err2 := crypto.DecodePQ2KeyBase64(callerPQ2Alg, callerPQ2_EKB64); err2 == nil {
						if pq2Sec, pq2CT, err2 := crypto.EncapsulatePQ2(callerPQ2Alg, ek2Bytes); err2 == nil {
							if tripleSecret, err2 := crypto.DeriveTripleHybridSecret(sharedSecret, pqSec, pq2Sec, pqCT, pq2CT, nil, "nostr-golded-voice-pqc-v2|"+callerPQ2Alg); err2 == nil {
								sharedSecret = tripleSecret
								pqCiphertext = pqCT
								pq2Ciphertext = pq2CT
								pq2UsedAlg = callerPQ2Alg
								isPQC = true
								usedTriple = true
								logger.Log("CALL_PQC", "Callee successfully encapsulated ML-KEM-768 + HQC-128 triple-hybrid secret for CallID=%s", callID)
							}
						}
					}
				}
				if !usedTriple {
					if hybridSecret, err := crypto.DeriveHybridSecret(sharedSecret, pqSec, nil, "nostr-golded-voice-pqc-v1"); err == nil {
						sharedSecret = hybridSecret
						pqCiphertext = pqCT
						isPQC = true
						logger.Log("CALL_PQC", "Callee successfully encapsulated ML-KEM-768 and derived Post-Quantum hybrid secret for CallID=%s", callID)
					}
				}
			}
		}
	}

	var session *voice.VoiceStreamSession
	var primaryRelay, backupRelay string
	myPort := 20000 + rand.Intn(10000)
	if mode == "relay" {
		var err error
		session, err = voice.NewVoiceStreamSession(false, "", 0, 0, sharedSecret, "relay")
		if err != nil {
			c.SetStatus("Failed to start voice session")
			return
		}

		offeredPrimary, _ := inc["primary_relay"].(string)
		offeredBackup, _ := inc["backup_relay"].(string)
		if offeredPrimary != "" && IsVoiceStreamingSupported(offeredPrimary) && !IsVoiceRelayBanned(offeredPrimary) {
			primaryRelay = offeredPrimary
			backupRelay = offeredBackup
		} else {
			callerRelays := make(map[string]int)
			if rawRelays, ok := inc["relays"].(map[string]interface{}); ok {
				for url, rawRTT := range rawRelays {
					if rttFloat, ok := rawRTT.(float64); ok {
						callerRelays[url] = int(rttFloat)
					} else if rttInt, ok := rawRTT.(int); ok {
						callerRelays[url] = rttInt
					}
				}
			}
			myRelays := c.GetRelayLatencies()
			primaryRelay, backupRelay = SelectBestRelayRoute(callerRelays, myRelays)
		}
		if primaryRelay == "" || !IsVoiceStreamingSupported(primaryRelay) || IsVoiceRelayBanned(primaryRelay) {
			p, b := c.SelectBestStreamingVoiceRelays()
			if p != "" {
				primaryRelay = p
				backupRelay = b
			} else {
				vRelays := models.GetDefaultVoiceRelays()
				if len(vRelays) >= 2 {
					primaryRelay, backupRelay = vRelays[0], vRelays[1]
				} else if len(vRelays) == 1 {
					primaryRelay = vRelays[0]
				} else {
					primaryRelay = "wss://relay.snort.social"
					backupRelay = "wss://purplerelay.com"
				}
			}
		}
		if backupRelay == "" || !IsVoiceStreamingSupported(backupRelay) || IsVoiceRelayBanned(backupRelay) {
			vRelays := models.GetDefaultVoiceRelays()
			if len(vRelays) >= 2 && vRelays[1] != primaryRelay {
				backupRelay = vRelays[1]
			} else if len(vRelays) >= 1 && vRelays[0] != primaryRelay {
				backupRelay = vRelays[0]
			} else {
				backupRelay = "wss://purplerelay.com"
			}
		}
		session.PrimaryRelay = primaryRelay
		session.BackupRelay = backupRelay
		go c.EnsureRelayConnected(primaryRelay)
		go c.EnsureRelayConnected(backupRelay)
		logger.Log("CALL_ROUTE", "Callee selected fast streaming relay route: Primary=%s Backup=%s", primaryRelay, backupRelay)

		callerPKCopy := callerPK
		// In 1-on-1 P2P relay calls, simulcast is NEVER needed (there is only 1 peer).
		// By default, Opus 16kHz Wideband CBR 32 kbps (Studio Quality) is used for pure Clearnet and asymmetric Clearnet <-> Tor calls.
		// Codec2 1200 bps is engaged ONLY via the manual toggle (Codec2 button), synchronized to both peers.
		session.SimulcastEnabled = false
		session.DynamicCodec = "opus"
		session.ForcedCodec = false
		if isLocalTor || callerIsTor || c.IsTorActive() {
			session.IsTor = true
		} else {
			session.IsTor = false
		}
		session.RelaySimulcastBroadcastFn = func(codec string, b64Ciphertext string) error {
			session.RLock()
			primary := session.PrimaryRelay
			backup := session.BackupRelay
			dual := ""
			if time.Now().Before(session.MigrationDualStreamUntil) {
				dual = session.OldPrimaryRelay
			}
			session.RUnlock()

			tags := c.buildVoiceFrameTags(session, callerPKCopy, codec, primary, backup)
			ev := c.CreateEphemeralVoiceEvent(b64Ciphertext, tags)
			session.MarkSentEventID(ev.ID)

			c.SendAudioEvent(ev, primary, backup, dual)
			return nil
		}
		session.RelayBroadcastFn = func(b64Ciphertext string) error {
			cName := "opus"
			if session.DynamicCodec == "adpcm" {
				cName = "adpcm"
			} else if session.DynamicCodec == "codec2" {
				cName = "codec2"
			} else if session.DynamicCodec == "pcm" {
				cName = "pcm"
			}
			return session.RelaySimulcastBroadcastFn(cName, b64Ciphertext)
		}
	} else if mode == "tor" {
		targetAddr := callerOnion
		if targetAddr == "" {
			targetAddr = callerIP
		}
		var err error
		session, err = voice.NewVoiceStreamSession(false, targetAddr, callerPort, 0, sharedSecret, "tor")
		if err != nil {
			c.SetStatus("Failed to start voice session")
			return
		}
		if c.TorMgr != nil {
			session.DialTorFn = func(network, addr string) (net.Conn, error) {
				ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
				defer cancel()
				return c.TorMgr.DialContext(ctx, network, addr)
			}
		}
	} else {
		mode = "direct"
		if callerIP == "" {
			callerIP = "127.0.0.1"
		}
		var err error
		session, err = voice.NewVoiceStreamSession(false, callerIP, callerPort, myPort, sharedSecret, "direct")
		if err != nil {
			c.SetStatus("Failed to start voice session")
			return
		}
		session.AddCandidates(callerIP, callerPort, callerLANPort, callerLANIPs)
	}

	callerIsTor, _ = inc["caller_is_tor"].(bool)
	if !callerIsTor {
		callerIsTor, _ = inc["is_tor"].(bool)
	}
	callerHasOpus := true
	if ho, ok := inc["caller_has_opus"].(bool); ok {
		callerHasOpus = ho
	} else if cdc, ok := inc["caller_codec"].(string); ok && cdc == "adpcm" {
		callerHasOpus = false
	}
	if !callerHasOpus || !voice.HasOpusSupport() {
		session.DynamicCodec = "adpcm"
		if isLocalTor || callerIsTor || c.IsTorActive() {
			session.IsTor = true
		}
		logger.Log("CALL_CODEC", "Opus not mutually supported (callerHasOpus=%v, localHasOpus=%v) -> initialized session with ADPCM", callerHasOpus, voice.HasOpusSupport())
	} else if isLocalTor || callerIsTor || c.IsTorActive() {
		session.IsTor = true
		session.DynamicCodec = "opus"
		logger.Log("TOR_CALL", "Heterogeneous Clearnet<->Tor call (localTor=%v, callerTor=%v) -> using Opus 16kHz Wideband with Tor jitter cushion", isLocalTor, callerIsTor)
	} else {
		session.IsTor = false
		session.DynamicCodec = "opus"
	}
	session.IsPQC = isPQC
	if c.DisableHardwareAudio {
		session.DisableHardwareAudio = true
	}

	session.PeerPK = callerPK
	session.CallID = callID
	session.IsAnswered = true
	peerASCII, _ := inc["ascii_video"].(bool)
	session.SetPeerASCIIVideo(peerASCII)

	peerBlindVoice, _ := inc["blind_voice_v1"].(bool)
	if peerBlindVoice && mode == "relay" {
		session.RLock()
		sk := append([]byte(nil), session.SharedKey...)
		session.RUnlock()
		session.SetBlindTopic(voice.ComputeCallBlindTopic(sk))
	}

	myPKHex := strings.ToLower(hex.EncodeToString(c.PubKeyBytes))
	ansMap := map[string]interface{}{
		"action":         "VOICE_CALL_ANSWER",
		"mode":           mode,
		"call_id":        callID,
		"caller_pk":      callerPK,
		"callee_pk":      myPKHex,
		"callee_nick":    c.Nickname,
		"ts":             clock.Unix(),
		"is_tor":         isLocalTor,
		"callee_is_tor":  isLocalTor,
		"has_opus":       voice.HasOpusSupport(),
		"codec":          session.DynamicCodec,
		"ascii_video":    true,
		"blind_voice_v1": true,
	}
	if isPQC {
		ansMap["pq_ct"] = hex.EncodeToString(pqCiphertext)
		if len(pq2Ciphertext) > 0 && pq2UsedAlg != "" {
			ansMap["pq2_alg"] = pq2UsedAlg
			ansMap["pq2_ct"] = crypto.EncodePQ2Base64(pq2Ciphertext)
		}
	}
	if mode == "relay" {
		ansMap["primary_relay"] = primaryRelay
		ansMap["backup_relay"] = backupRelay
		ansMap["relays"] = c.GetRelayLatencies()
		go c.SubscribeVoiceP2P(myPKHex, primaryRelay, backupRelay)
	}
	if mode == "direct" {
		myPort = session.LocalPort
		pubIP, pubPort := voice.GetPublicDirectEndpoint(session.UDPConn, myPort)
		ansMap["ip"] = pubIP
		ansMap["port"] = pubPort
		ansMap["lan_ips"] = voice.GetLocalIPs()
		ansMap["lan_port"] = myPort
		session.TriggerHolePunchBurst()
		logger.Log("ACCEPT_CALL_UDP", "Callee endpoint: %s:%d, LAN: %v:%d, Caller target: %s:%d", pubIP, pubPort, ansMap["lan_ips"], myPort, callerIP, callerPort)
	}

	if err := session.Start(); err != nil {
		c.SetStatus("Failed to start audio devices")
		return
	}

	if mode == "relay" {
		callerRelays := make(map[string]int)
		if rawRelays, ok := inc["relays"].(map[string]interface{}); ok {
			for url, rawRTT := range rawRelays {
				if rttFloat, ok := rawRTT.(float64); ok {
					callerRelays[url] = int(rttFloat)
				} else if rttInt, ok := rawRTT.(int); ok {
					callerRelays[url] = rttInt
				}
			}
		}
		go c.startDynamicRelayEvaluator(session, callerPK, callerNick, callID, callerRelays)
	}

	createdTs, _ := inc["created_at"].(int64)
	if createdTs == 0 {
		createdTs = clock.Unix()
	}

	session.OnRemoteHangup = func() {
		go c.UnsubscribeVoiceP2P(myPKHex)
		c.mu.Lock()
		wasAnswered := c.ActiveCallAnswered || (c.ActiveCall != nil && c.ActiveCall.IsAnswered)
		durStr := ""
		if c.ActiveCall != nil {
			durStr = c.ActiveCall.GetDurationStr()
			c.ActiveCall.Stop()
			c.ActiveCall = nil
		}
		c.ActiveCallAnswered = false
		peer := c.ActiveCallPeer
		c.ActiveCallPeer = nil
		c.mu.Unlock()

		nick := ""
		if peer != nil {
			nick = peer["nick"]
			peerPK := peer["pk"]
			callID := peer["call_id"]
			modeStr := peer["mode"]
			if peer["is_pqc"] == "true" {
				modeStr += " pqc"
			}
			isCaller := (peer["is_caller"] == "true")
			startTS, _ := strconv.ParseInt(peer["start_ts"], 10, 64)
			if startTS == 0 {
				startTS = clock.Unix()
			}
			if wasAnswered {
				c.recordCallEvent(callID, peerPK, nick, isCaller, modeStr, "completed", durStr, startTS)
			} else {
				if isCaller {
					c.recordCallEvent(callID, peerPK, nick, isCaller, modeStr, "rejected_by_peer", "", startTS)
				} else {
					c.recordCallEvent(callID, peerPK, nick, isCaller, modeStr, "missed", "", startTS)
				}
			}
		}
		c.SetStatus(fmt.Sprintf("📞 Peer <%s> ended the call", nick))
		if c.OnCallHangup != nil {
			c.OnCallHangup()
		}
	}

	session.EchoMode = c.EchoMode
	session.IsAnswered = true
	session.StartTime = time.Now()
	session.FlushBuffersOnAnswer()
	if c.PreferredScramblerMode != "" && c.PreferredScramblerMode != voice.ScramblerOff {
		session.SetScramblerMode(c.PreferredScramblerMode)
	}
	callerNickResolved := c.FormatDisplayNick(callerNick, callerPK)
	c.mu.Lock()
	c.ActiveCall = session
	c.ActiveCallPeer = map[string]string{
		"nick":          callerNickResolved,
		"pk":            callerPK,
		"mode":          mode,
		"primary_relay": primaryRelay,
		"backup_relay":  backupRelay,
		"call_id":       callID,
		"start_ts":      fmt.Sprintf("%d", createdTs),
		"is_caller":     "false",
		"is_local_tor":  fmt.Sprintf("%v", isLocalTor),
		"is_peer_tor":   fmt.Sprintf("%v", callerIsTor),
		"is_pqc":        fmt.Sprintf("%v", isPQC),
		"pq_ct":         hex.EncodeToString(pqCiphertext),
		"pq2_alg":       pq2UsedAlg,
		"pq2_ct":        crypto.EncodePQ2Base64(pq2Ciphertext),
		"ascii_video":   fmt.Sprintf("%v", peerASCII),
	}
	c.ActiveCallAnswered = true
	c.mu.Unlock()

	c.recordCallEvent(callID, callerPK, callerNickResolved, false, mode, "connected", "", createdTs)

	ansPayload, _ := json.Marshal(ansMap)
	evEph, evWrap, _ := c.SendCallSignal(callerPK, callerPKBytes, ansPayload, "answer", callID, 180, primaryRelay, backupRelay)

	ephID := ""
	if evEph != nil {
		ephID = evEph.ID[:min(8, len(evEph.ID))]
	}
	logger.Log("ACCEPT_CALL", "Caller=<%s> Mode=%s CallID=%s CallerPK=%s PrimaryRelay=%s BackupRelay=%s EvEph=%s EchoMode=%v", callerNick, mode, callID, callerPK[:min(8, len(callerPK))], primaryRelay, backupRelay, ephID, session.EchoMode)

	go func(ephEv, wrapEv *models.Event) {
		retries := []time.Duration{350 * time.Millisecond, 1000 * time.Millisecond, 2500 * time.Millisecond}
		for _, waitDur := range retries {
			time.Sleep(waitDur)
			c.mu.RLock()
			ac := c.ActiveCall
			c.mu.RUnlock()
			if ac != nil {
				if ephEv != nil {
					c.BroadcastEvent(ephEv)
					if primaryRelay != "" || backupRelay != "" {
						c.SendAudioEvent(ephEv, primaryRelay, backupRelay)
					}
				}
				if wrapEv != nil {
					c.BroadcastEvent(wrapEv)
				}
			} else {
				break
			}
		}
	}(evEph, evWrap)

	modeDesc := "⚡ Direct P2P"
	if mode == "relay" {
		if primaryRelay != "" {
			modeDesc = fmt.Sprintf("🌐 Relay: %s", primaryRelay)
		} else {
			modeDesc = "🌐 Relays: Broadcast"
		}
	} else if mode == "tor" {
		modeDesc = "🧅 Tor Onion"
	}
	c.SetStatus(fmt.Sprintf("🎙️ Connection [%s] established with <%s>!", modeDesc, callerNick))
}

func (c *NostrClient) RejectIncomingCall() {
	c.mu.Lock()
	inc := c.IncomingCall
	if inc == nil {
		c.mu.Unlock()
		return
	}
	c.IncomingCall = nil
	c.mu.Unlock()

	callerPK := inc["caller_pk"].(string)
	callerNick := inc["caller_nick"].(string)
	callID, _ := inc["call_id"].(string)
	modeStr, _ := inc["mode"].(string)
	startTS, _ := inc["created_at"].(int64)
	if startTS == 0 {
		startTS = clock.Unix()
	}
	callerPKBytes, _ := hex.DecodeString(callerPK)

	c.recordCallEvent(callID, callerPK, callerNick, false, modeStr, "rejected_by_me", "", startTS)

	c.mu.Lock()
	if c.recentHangups == nil {
		c.recentHangups = make(map[string]int64)
	}
	if callID != "" {
		c.recentHangups[callID] = clock.Unix()
	}
	if callerPK != "" {
		c.recentHangups["pk_"+callerPK] = clock.Unix()
	}
	c.mu.Unlock()

	myPKHex := strings.ToLower(hex.EncodeToString(c.PubKeyBytes))
	rejPayload, _ := json.Marshal(map[string]interface{}{
		"action":      "VOICE_CALL_REJECT",
		"call_id":     callID,
		"caller_pk":   callerPK,
		"rejecter_pk": myPKHex,
		"ts":          clock.Unix(),
	})
	_, _, _ = c.SendCallSignal(callerPK, callerPKBytes, rejPayload, "reject", callID, 180)

	c.SetStatus(fmt.Sprintf("Call from <%s> declined", callerNick))
}

// ToggleASCIIVideo enables or disables sending ASCII video in the active call.
// Enabling fails when the peer did not advertise ASCII-video support.
func (c *NostrClient) ToggleASCIIVideo(enabled bool) (bool, error) {
	c.mu.RLock()
	session := c.ActiveCall
	peer := c.ActiveCallPeer
	c.mu.RUnlock()
	if session == nil {
		return false, fmt.Errorf("no active call")
	}
	_, peerSupports := session.GetASCIIVideoState()
	if peer != nil && peer["ascii_video"] == "true" {
		peerSupports = true
	}
	if enabled && !peerSupports {
		return false, fmt.Errorf("peer does not support ASCII video")
	}
	session.SetASCIIVideoEnabled(enabled)
	return enabled, nil
}

// GetASCIIVideoState reports local toggle state, peer capability, and inbound video activity.
func (c *NostrClient) GetASCIIVideoState() (enabled, peerSupported, receiving bool) {
	c.mu.RLock()
	session := c.ActiveCall
	c.mu.RUnlock()
	if session == nil {
		return false, false, false
	}
	enabled, peerSupported = session.GetASCIIVideoState()
	return enabled, peerSupported, session.HasASCIIVideoTraffic()
}

// PushASCIILines accepts an ASCII grid from the local UI camera path (desktop webview).
func (c *NostrClient) PushASCIILines(lines []string) {
	c.mu.RLock()
	session := c.ActiveCall
	c.mu.RUnlock()
	if session == nil {
		return
	}
	session.PushASCIILines(lines)
}

// PushASCIICameraFrame queues a camera Y-plane frame for ASCII video transmission (Android path).
func (c *NostrClient) PushASCIICameraFrame(y []byte, w, h, rowStride int) {
	c.mu.RLock()
	session := c.ActiveCall
	c.mu.RUnlock()
	if session == nil {
		return
	}
	session.PushASCIICameraFrame(y, w, h, rowStride)
}

// GetASCIIFrame returns the latest received ASCII video frame lines, or nil.
func (c *NostrClient) GetASCIIFrame() []string {
	c.mu.RLock()
	session := c.ActiveCall
	c.mu.RUnlock()
	if session == nil {
		return nil
	}
	return session.GetASCIIFrame()
}

// GetASCIISelfFrame returns the latest locally captured ASCII video frame lines, or nil.
func (c *NostrClient) GetASCIISelfFrame() []string {
	c.mu.RLock()
	session := c.ActiveCall
	c.mu.RUnlock()
	if session == nil {
		return nil
	}
	return session.GetASCIISelfFrame()
}

func (c *NostrClient) HangupCall() {
	myPKHex := strings.ToLower(hex.EncodeToString(c.PubKeyBytes))
	go c.UnsubscribeVoiceP2P(myPKHex)
	c.mu.Lock()
	c.currentCallID = ""
	c.pendingOfferCallID = ""
	c.pendingOfferEph = nil
	c.pendingOfferPrimary = ""
	c.pendingOfferBackup = ""
	c.activeCallPQDecapKey = nil
	if c.ActiveCall == nil && c.IncomingCall != nil {
		c.mu.Unlock()
		c.RejectIncomingCall()
		return
	}
	c.IncomingCall = nil
	activeCall := c.ActiveCall
	c.ActiveCall = nil
	wasAnswered := c.ActiveCallAnswered || (activeCall != nil && activeCall.IsAnswered)
	c.ActiveCallAnswered = false
	peer := c.ActiveCallPeer
	c.ActiveCallPeer = nil
	c.mu.Unlock()

	durStr := ""
	if activeCall != nil {
		durStr = activeCall.GetDurationStr()
		activeCall.SendHangup()
		activeCall.Stop()
	}

	if peer != nil {
		peerPK := peer["pk"]
		peerNick := peer["nick"]
		callID := peer["call_id"]
		modeStr := peer["mode"]
		if peer["is_pqc"] == "true" {
			modeStr += " pqc"
		}
		isCaller := (peer["is_caller"] == "true")
		startTS, _ := strconv.ParseInt(peer["start_ts"], 10, 64)
		if startTS == 0 {
			startTS = clock.Unix()
		}

		if wasAnswered {
			c.recordCallEvent(callID, peerPK, peerNick, isCaller, modeStr, "completed", durStr, startTS)
		} else {
			if isCaller {
				c.recordCallEvent(callID, peerPK, peerNick, isCaller, modeStr, "cancelled", "", startTS)
			} else {
				c.recordCallEvent(callID, peerPK, peerNick, isCaller, modeStr, "missed", "", startTS)
			}
		}

		peerPKBytes, _ := hex.DecodeString(peerPK)

		c.mu.Lock()
		if c.recentHangups == nil {
			c.recentHangups = make(map[string]int64)
		}
		if callID != "" {
			c.recentHangups[callID] = clock.Unix()
		}
		if peerPK != "" {
			c.recentHangups["pk_"+peerPK] = clock.Unix()
		}
		c.mu.Unlock()

		myPKHex := strings.ToLower(hex.EncodeToString(c.PubKeyBytes))
		hPayload, _ := json.Marshal(map[string]interface{}{
			"action":    "VOICE_CALL_HANGUP",
			"call_id":   callID,
			"peer_pk":   peerPK,
			"sender_pk": myPKHex,
			"ts":        clock.Unix(),
		})
		_, _, _ = c.SendCallSignal(peerPK, peerPKBytes, hPayload, "hangup", callID, 180, peer["primary_relay"], peer["backup_relay"])

		c.SetStatus(fmt.Sprintf("Call with <%s> ended", peerNick))
	}
}

func (c *NostrClient) ToggleEchoMode() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.EchoMode = !c.EchoMode
	if c.ActiveCall != nil {
		c.ActiveCall.EchoMode = c.EchoMode
	}
	logger.Log("ECHO_MODE", "Echo mode toggled: %v", c.EchoMode)
	return c.EchoMode
}

func (c *NostrClient) GetIncomingCall() map[string]interface{} {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.IncomingCall != nil {
		now := clock.Unix()
		if t, ok := c.IncomingCall["time"].(int64); ok && t > 0 {
			if now-t > 45 {
				c.IncomingCall = nil
			}
		}
	}
	return c.IncomingCall
}

func (c *NostrClient) GetActiveCallInfo() (*voice.VoiceStreamSession, map[string]string, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	ans := c.ActiveCallAnswered
	if c.ActiveCall != nil && c.ActiveCall.IsAnswered {
		ans = true
	}
	return c.ActiveCall, c.ActiveCallPeer, ans
}

// SetVoiceScrambler sets the active voice scrambler preset for current and future calls/rooms.
func (c *NostrClient) SetVoiceScrambler(mode string) {
	c.mu.Lock()
	c.PreferredScramblerMode = mode
	call := c.ActiveCall
	sg := c.SecretGroups
	c.mu.Unlock()

	if call != nil {
		call.SetScramblerMode(mode)
	}
	if sg != nil {
		sg.SetVoiceScrambler(mode)
	}
}

// GetVoiceScrambler returns the current voice scrambler preset.
func (c *NostrClient) GetVoiceScrambler() string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if c.ActiveCall != nil {
		return c.ActiveCall.GetScramblerMode()
	}
	if c.SecretGroups != nil {
		if sess := c.SecretGroups.GetActiveVoice(); sess != nil {
			return sess.GetScramblerMode()
		}
	}
	if c.PreferredScramblerMode != "" {
		return c.PreferredScramblerMode
	}
	return voice.ScramblerOff
}

// CycleVoiceScrambler advances the scrambler preset and returns the new mode.
func (c *NostrClient) CycleVoiceScrambler() string {
	c.mu.Lock()
	cur := c.PreferredScramblerMode
	if c.ActiveCall != nil {
		cur = c.ActiveCall.GetScramblerMode()
	} else if c.SecretGroups != nil {
		if sess := c.SecretGroups.GetActiveVoice(); sess != nil {
			cur = sess.GetScramblerMode()
		}
	}
	if cur == "" {
		cur = voice.ScramblerOff
	}

	next := voice.ScramblerOff
	for i, m := range voice.AllScramblerModes {
		if m == cur {
			next = voice.AllScramblerModes[(i+1)%len(voice.AllScramblerModes)]
			break
		}
	}

	c.PreferredScramblerMode = next
	activeCall := c.ActiveCall
	sg := c.SecretGroups
	c.mu.Unlock()

	if activeCall != nil {
		activeCall.SetScramblerMode(next)
	}
	if sg != nil {
		sg.SetVoiceScrambler(next)
	}
	return next
}

// GetCallRouteSchema returns a human-readable diagram of real-time audio traffic routing.
func (c *NostrClient) GetCallRouteSchema() string {
	c.mu.RLock()
	defer c.mu.RUnlock()

	if c.ActiveCall == nil && c.IncomingCall == nil {
		return ""
	}

	isLocalTor := (c.TorMgr != nil && c.TorMgr.CheckTorAvailability())
	mode := "direct"
	relayURL := ""
	isPeerTor := false
	isAnswered := false
	peerNick := ""
	myNick := c.Nickname

	if c.ActiveCall != nil {
		mode = c.ActiveCall.Mode
		relayURL = c.ActiveCall.PrimaryRelay
		isAnswered = c.ActiveCallAnswered || c.ActiveCall.IsAnswered
		if c.ActiveCallPeer != nil {
			if n, ok := c.ActiveCallPeer["nick"]; ok && n != "" {
				peerNick = n
			}
			if pk, ok := c.ActiveCallPeer["pk"]; ok && pk != "" {
				if r := c.resolveNickLocked(pk); r != "" && len(r) != 64 && !strings.HasPrefix(r, "npub1") && (len(peerNick) == 64 || peerNick == "" || peerNick == "Peer" || peerNick == "Unknown" || peerNick == pk[:min(8, len(pk))]) {
					peerNick = r
				}
			}
			if pr, ok := c.ActiveCallPeer["primary_relay"]; ok && pr != "" {
				relayURL = pr
			}
			if pt, ok := c.ActiveCallPeer["is_peer_tor"]; ok && pt == "true" {
				isPeerTor = true
			}
			if lt, ok := c.ActiveCallPeer["is_local_tor"]; ok {
				isLocalTor = (lt == "true")
			}
		}
	} else if c.IncomingCall != nil {
		if n, ok := c.IncomingCall["caller_nick"].(string); ok && n != "" {
			peerNick = n
		}
		if pk, ok := c.IncomingCall["caller_pk"].(string); ok && pk != "" {
			if r := c.resolveNickLocked(pk); r != "" && len(r) != 64 && !strings.HasPrefix(r, "npub1") && (len(peerNick) == 64 || peerNick == "" || peerNick == "Unknown" || peerNick == "Peer" || peerNick == pk[:min(8, len(pk))]) {
				peerNick = r
			}
		}
		if m, ok := c.IncomingCall["mode"].(string); ok && m != "" {
			mode = m
		}
		if pt, ok := c.IncomingCall["caller_is_tor"].(bool); ok && pt {
			isPeerTor = true
		}
	}

	return voice.FormatCallRouteSchema(isLocalTor, isPeerTor, mode, relayURL, myNick, peerNick, isAnswered)
}

// ToggleCallForcedCodec toggles manual forcing of Codec2 1200bps for the active call.
// The toggle is synchronized to the remote peer via a VOICE_CALL_CODEC control signal,
// so both parties always transmit and receive the same codec (and it can be turned back off).
func (c *NostrClient) ToggleCallForcedCodec() (bool, error) {
	c.mu.Lock()
	activeCall := c.ActiveCall
	peer := c.ActiveCallPeer
	c.mu.Unlock()
	if activeCall == nil {
		return false, fmt.Errorf("no active call")
	}
	newVal := !activeCall.ForcedCodec
	activeCall.SetForcedCodec(newVal)
	logger.Log("VOICE_CODEC", "Manual Codec2 toggle: forced=%v", newVal)

	codecName := "opus"
	if newVal {
		codecName = "codec2"
	} else if !voice.HasOpusSupport() {
		codecName = "adpcm"
	}

	peerPK := ""
	callID := ""
	primaryRelay := ""
	backupRelay := ""
	if peer != nil {
		peerPK = peer["pk"]
		if peerPK == "" {
			peerPK = peer["pubkey"]
		}
		callID = peer["call_id"]
		primaryRelay = peer["primary_relay"]
		backupRelay = peer["backup_relay"]
	}
	if peerPK == "" {
		peerPK = activeCall.PeerPK
	}
	if callID == "" {
		callID = activeCall.CallID
	}
	if peerPK != "" {
		if peerPKBytes, err := hex.DecodeString(peerPK); err == nil && len(peerPKBytes) == 32 {
			myPKHex := strings.ToLower(hex.EncodeToString(c.PubKeyBytes))
			payload, _ := json.Marshal(map[string]interface{}{
				"action":    "VOICE_CALL_CODEC",
				"call_id":   callID,
				"peer_pk":   peerPK,
				"sender_pk": myPKHex,
				"codec":     codecName,
				"forced":    newVal,
				"ts":        clock.Unix(),
			})
			_, _, _ = c.SendCallSignal(peerPK, peerPKBytes, payload, "codec", callID, 30, primaryRelay, backupRelay)
		}
	}
	return newVal, nil
}
