package core

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"nostr_bbs/pkg/voice"
)

// GetCallStatus returns the active call status or nil if no call is active.
func (e *Engine) GetCallStatus() *CallInfoItem {
	if e == nil {
		return nil
	}
	e.mu.RLock()
	defer e.mu.RUnlock()

	if e.client == nil {
		return nil
	}

	activeCall, callPeer, callAnswered := e.client.GetActiveCallInfo()
	if activeCall == nil {
		return nil
	}

	dur := 0
	if callAnswered && !e.callStartTime.IsZero() {
		dur = int(time.Since(e.callStartTime).Seconds())
	}

	peerNick := ""
	peerPK := ""
	if callPeer != nil {
		peerNick = callPeer["nick"]
		peerPK = callPeer["pk"]
		if peerPK == "" {
			peerPK = callPeer["pubkey"]
		}
		if peerNick == "" {
			peerNick = peerPK
		}
		if peerPK != "" {
			peerNick = e.client.FormatDisplayNick(peerNick, peerPK)
		}
	}
	if peerPK == "" && activeCall != nil {
		activeCall.RLock()
		peerPK = activeCall.PeerPK
		activeCall.RUnlock()
	}

	isCaller := false
	if activeCall != nil {
		isCaller = activeCall.IsCaller
	}

	status := &CallInfoItem{
		IsActive:      true,
		IsCaller:      isCaller,
		CallAnswered:  callAnswered,
		MyNick:        e.client.Nickname,
		PeerNick:      peerNick,
		PeerPK:        peerPK,
		PeerNpub:      e.client.GetNpubForPK(peerPK),
		Mode:          "P2P Direct · Opus 24kbps",
		RouteSchema:   e.client.GetCallRouteSchema(),
		Duration:      dur,
		ScramblerMode: e.client.GetVoiceScrambler(),
	}

	if callPeer != nil {
		status.Relay = callPeer["primary_relay"]
	}
	if status.Relay == "" && activeCall != nil {
		activeCall.RLock()
		status.Relay = activeCall.PrimaryRelay
		activeCall.RUnlock()
	}

	if activeCall != nil {
		if activeCall.Mode == "relay" {
			status.Mode = "Relay E2E · Opus 24kbps"
		} else if activeCall.Mode == "tor" {
			status.Mode = "Tor Onion · Opus 24kbps"
		}
		status.IsMuted = activeCall.Muted
		isMeSpeaking, myLevel, micAmp := activeCall.GetMicActivity()
		isPeerSpeaking, peerLevel, _ := activeCall.GetIncomingActivity()
		if activeCall.Muted || (activeCall.IsCaller && !callAnswered) {
			isMeSpeaking = false
			myLevel = 0
		}
		if activeCall.IsCaller && !callAnswered {
			isPeerSpeaking = false
			peerLevel = 0
		}
		status.IsMeSpeaking = isMeSpeaking
		status.IsPeerSpeaking = isPeerSpeaking
		status.MyLevel = myLevel
		status.PeerLevel = peerLevel
		status.MicAmp = micAmp
		if activeCall.ScramblerMode != "" {
			status.ScramblerMode = activeCall.ScramblerMode
		}
		status.IsPQC = activeCall.IsPQC
		status.TxCodec = activeCall.GetCodecMode()
		status.RxCodec = activeCall.GetIncomingCodec()
		activeCall.RLock()
		status.ForcedCodec = activeCall.ForcedCodec
		activeCall.RUnlock()
	}
	if callPeer != nil && (callPeer["is_pqc"] == "true" || callPeer["is_pqc"] == "1") {
		status.IsPQC = true
	}

	return status
}

// GetCallStatusJSON returns live call state and audio levels in JSON format.
func (e *Engine) GetCallStatusJSON() string {
	st := e.GetCallStatus()
	if st == nil {
		return `{"is_active":false}`
	}
	data, err := json.Marshal(st)
	if err != nil {
		return `{"is_active":false}`
	}
	return string(data)
}

// StartVoiceCall initiates an encrypted audio call to a contact.
func (e *Engine) StartVoiceCall(nick, mode string) bool {
	e.mu.Lock()
	if e.client == nil {
		e.mu.Unlock()
		return false
	}
	if mode == "" || strings.EqualFold(mode, "auto") {
		mode = e.client.GetRecommendedCallMode()
	}

	ok := e.client.StartCall(nick, mode)
	displayNick := nick
	if ok {
		e.callActive = true
		e.callStartTime = time.Now()
		e.startCallPollingLocked()
		if r := e.client.ResolveNick(nick); r != "" && len(r) != 64 && !strings.HasPrefix(r, "npub1") {
			displayNick = r
		}
	}
	e.mu.Unlock()

	if ok {
		e.notifyCallStateChanged("calling", displayNick, "00:00")
	}
	return ok
}

// AcceptIncomingCall answers an incoming call.
func (e *Engine) AcceptIncomingCall() bool {
	e.mu.Lock()
	if e.client == nil {
		e.mu.Unlock()
		return false
	}

	inc := e.client.GetIncomingCall()
	caller := "Peer"
	if inc != nil {
		if n, ok := inc["caller_nick"].(string); ok && n != "" {
			caller = n
		} else if n, ok := inc["from_nick"].(string); ok && n != "" {
			caller = n
		}
		callerPK := ""
		if pk, ok := inc["caller_pk"].(string); ok && pk != "" {
			callerPK = pk
		} else if pk, ok := inc["from_pk"].(string); ok && pk != "" {
			callerPK = pk
		}
		if callerPK != "" {
			caller = e.client.FormatDisplayNick(caller, callerPK)
		}
	}

	e.client.AcceptIncomingCall()
	e.callActive = true
	e.callStartTime = time.Now()
	e.startCallPollingLocked()
	e.mu.Unlock()

	e.notifyCallStateChanged("connected", caller, "00:01")
	return true
}

// EndVoiceCall hangs up the current call.
func (e *Engine) EndVoiceCall() {
	e.mu.Lock()
	if e.pollStopChan != nil {
		close(e.pollStopChan)
		e.pollStopChan = nil
	}

	if e.client != nil {
		e.client.HangupCall()
	}

	e.callActive = false
	e.callStartTime = time.Time{}
	e.mu.Unlock()

	e.notifyCallStateChanged("idle", "", "00:00")
}

// GetIncomingCallJSON returns incoming call information if active.
func (e *Engine) GetIncomingCallJSON() string {
	e.mu.RLock()
	c := e.client
	e.mu.RUnlock()

	if c == nil {
		return `{"is_incoming": false}`
	}

	inc := c.GetIncomingCall()
	if inc == nil {
		return `{"is_incoming": false}`
	}

	caller := "Unknown"
	if n, ok := inc["caller_nick"].(string); ok && n != "" {
		caller = n
	} else if n, ok := inc["from_nick"].(string); ok && n != "" {
		caller = n
	}
	callerPK := ""
	if pk, ok := inc["caller_pk"].(string); ok && pk != "" {
		callerPK = pk
	} else if pk, ok := inc["from_pk"].(string); ok && pk != "" {
		callerPK = pk
	}
	if callerPK != "" {
		caller = c.FormatDisplayNick(caller, callerPK)
	}

	mode := "relay"
	if m, ok := inc["mode"].(string); ok && m != "" {
		mode = m
	}

	resp := map[string]interface{}{
		"is_incoming": true,
		"caller":      caller,
		"caller_pk":   callerPK,
		"caller_npub": c.GetNpubForPK(callerPK),
		"mode":        mode,
		"is_pqc":      (inc["pq_ek"] != nil && inc["pq_ek"] != ""),
	}
	data, _ := json.Marshal(resp)
	return string(data)
}

// SetMute toggles or sets microphone mute state.
func (e *Engine) SetMute(muted bool) {
	e.mu.RLock()
	defer e.mu.RUnlock()

	if e.client != nil {
		activeCall, _, _ := e.client.GetActiveCallInfo()
		if activeCall != nil {
			activeCall.Muted = muted
		}
	}
}

// SetDeafen sets playback mute state (reserved for future audio output control).
func (e *Engine) SetDeafen(deafened bool) {
	// Not supported by current audio backend, placeholder
}

// SetVoiceScrambler sets the active voice scrambler preset for current and future calls/rooms.
func (e *Engine) SetVoiceScrambler(mode string) {
	if e == nil {
		return
	}
	e.mu.RLock()
	c := e.client
	e.mu.RUnlock()
	if c != nil {
		c.SetVoiceScrambler(mode)
	}
}

// GetVoiceScrambler returns the active voice scrambler preset.
func (e *Engine) GetVoiceScrambler() string {
	if e == nil {
		return voice.ScramblerOff
	}
	e.mu.RLock()
	c := e.client
	e.mu.RUnlock()
	if c != nil {
		return c.GetVoiceScrambler()
	}
	return voice.ScramblerOff
}

// CycleVoiceScrambler advances the scrambler preset and returns the new mode.
func (e *Engine) CycleVoiceScrambler() string {
	if e == nil {
		return voice.ScramblerOff
	}
	e.mu.RLock()
	c := e.client
	e.mu.RUnlock()
	if c != nil {
		return c.CycleVoiceScrambler()
	}
	return voice.ScramblerOff
}

// ToggleEchoMode toggles local loopback echo mode for sound testing.
func (e *Engine) ToggleEchoMode() bool {
	e.mu.RLock()
	c := e.client
	e.mu.RUnlock()
	if c != nil {
		return c.ToggleEchoMode()
	}
	return false
}

// CycleVoiceRelay manually migrates active relay-based voice calls to the next best relay.
// Returns a JSON string {"ok": true, "relay": newRelay} or {"ok": false, "error": msg}.
func (e *Engine) CycleVoiceRelay() string {
	if e == nil {
		b, _ := json.Marshal(map[string]interface{}{"ok": false, "error": "engine not initialized"})
		return string(b)
	}
	e.mu.RLock()
	c := e.client
	e.mu.RUnlock()
	if c == nil {
		b, _ := json.Marshal(map[string]interface{}{"ok": false, "error": "client not connected"})
		return string(b)
	}
	newRelay, err := c.CycleVoiceRelay()
	if err != nil {
		b, _ := json.Marshal(map[string]interface{}{"ok": false, "error": err.Error()})
		return string(b)
	}
	b, _ := json.Marshal(map[string]interface{}{"ok": true, "relay": newRelay})
	return string(b)
}

// ToggleCallForcedCodec manually toggles Codec2 (1200bps) mode for active 1-on-1 call.
// Returns a JSON string {"ok": true, "forced_codec": bool} or {"ok": false, "error": msg}.
func (e *Engine) ToggleCallForcedCodec() string {
	if e == nil {
		b, _ := json.Marshal(map[string]interface{}{"ok": false, "error": "engine not initialized"})
		return string(b)
	}
	e.mu.RLock()
	c := e.client
	e.mu.RUnlock()
	if c == nil {
		b, _ := json.Marshal(map[string]interface{}{"ok": false, "error": "client not connected"})
		return string(b)
	}
	forced, err := c.ToggleCallForcedCodec()
	if err != nil {
		b, _ := json.Marshal(map[string]interface{}{"ok": false, "error": err.Error()})
		return string(b)
	}
	b, _ := json.Marshal(map[string]interface{}{"ok": true, "forced_codec": forced})
	return string(b)
}

// ToggleASCIIVideo enables or disables sending ASCII video in the active call.
// Returns a JSON string {"ok": true, "ascii_video": bool} or {"ok": false, "error": msg}.
func (e *Engine) ToggleASCIIVideo(enabled bool) string {
	if e == nil {
		b, _ := json.Marshal(map[string]interface{}{"ok": false, "error": "engine not initialized"})
		return string(b)
	}
	e.mu.RLock()
	c := e.client
	e.mu.RUnlock()
	if c == nil {
		b, _ := json.Marshal(map[string]interface{}{"ok": false, "error": "client not connected"})
		return string(b)
	}
	on, err := c.ToggleASCIIVideo(enabled)
	if err != nil {
		b, _ := json.Marshal(map[string]interface{}{"ok": false, "error": err.Error()})
		return string(b)
	}
	b, _ := json.Marshal(map[string]interface{}{"ok": true, "ascii_video": on})
	return string(b)
}

// GetASCIIVideoStateJSON reports toggle state, peer capability, and inbound video activity.
func (e *Engine) GetASCIIVideoStateJSON() string {
	if e == nil {
		return `{"enabled":false,"peer_supported":false,"receiving":false}`
	}
	e.mu.RLock()
	c := e.client
	e.mu.RUnlock()
	if c == nil {
		return `{"enabled":false,"peer_supported":false,"receiving":false}`
	}
	enabled, peerSupported, receiving := c.GetASCIIVideoState()
	b, _ := json.Marshal(map[string]interface{}{
		"enabled":        enabled,
		"peer_supported": peerSupported,
		"receiving":      receiving,
	})
	return string(b)
}

// PushASCIICameraFrame queues a camera Y-plane frame for ASCII video transmission (Android path).
func (e *Engine) PushASCIICameraFrame(y []byte, w, h, rowStride int) {
	if e == nil {
		return
	}
	e.mu.RLock()
	c := e.client
	e.mu.RUnlock()
	if c != nil {
		c.PushASCIICameraFrame(y, w, h, rowStride)
	}
}

// GetASCIIFrameJSON returns the latest received and local self-preview ASCII video frames.
func (e *Engine) GetASCIIFrameJSON() string {
	if e == nil {
		return `{"lines":null,"self_lines":null}`
	}
	e.mu.RLock()
	c := e.client
	e.mu.RUnlock()
	if c == nil {
		return `{"lines":null,"self_lines":null}`
	}
	b, _ := json.Marshal(map[string]interface{}{
		"lines":      c.GetASCIIFrame(),
		"self_lines": c.GetASCIISelfFrame(),
	})
	return string(b)
}

func (e *Engine) startCallPollingLocked() {
	if e.pollStopChan != nil {
		close(e.pollStopChan)
	}
	e.pollStopChan = make(chan struct{})
	stopChan := e.pollStopChan

	go func() {
		ticker := time.NewTicker(200 * time.Millisecond)
		defer ticker.Stop()

		for {
			select {
			case <-stopChan:
				return
			case <-ticker.C:
				e.mu.RLock()
				c := e.client
				active := e.callActive
				callStart := e.callStartTime
				e.mu.RUnlock()

				if !active || c == nil {
					return
				}

				activeCall, callPeer, callAnswered := c.GetActiveCallInfo()
				if activeCall == nil {
					e.mu.Lock()
					e.callActive = false
					e.callStartTime = time.Time{}
					e.mu.Unlock()
					e.notifyCallStateChanged("idle", "", "00:00")
					return
				}

				durStr := "00:00"
				if callAnswered && !callStart.IsZero() {
					secs := int(time.Since(callStart).Seconds())
					durStr = fmt.Sprintf("%02d:%02d", secs/60, secs%60)
				}

				peerNick := ""
				if callPeer != nil {
					peerNick = callPeer["nick"]
					if peerNick == "" {
						peerNick = callPeer["pubkey"]
					}
					if pk := callPeer["pk"]; pk != "" {
						peerNick = c.FormatDisplayNick(peerNick, pk)
					}
				}

				state := "connected"
				if !callAnswered {
					state = "calling"
				}

				e.notifyCallStateChanged(state, peerNick, durStr)

				if activeCall != nil {
					if activeCall.IsCaller && !callAnswered {
						e.notifyCallAudioActivity(false, false, 0, 0)
					} else {
						mySpk, myLvl, _ := activeCall.GetMicActivity()
						peerSpk, peerLvl, _ := activeCall.GetIncomingActivity()
						if activeCall.Muted {
							mySpk = false
							myLvl = 0
						}
						e.notifyCallAudioActivity(mySpk, peerSpk, myLvl, peerLvl)
					}
				}
			}
		}
	}()
}

// GetRecommendedCallMode returns "tor" if Tor daemon is reachable, otherwise "relay".
func (e *Engine) GetRecommendedCallMode() string {
	e.mu.RLock()
	defer e.mu.RUnlock()
	if e.client == nil {
		return "relay"
	}
	return e.client.GetRecommendedCallMode()
}

