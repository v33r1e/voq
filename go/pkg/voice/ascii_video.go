package voice

import (
	"time"

	"nostr_bbs/pkg/voice/ascii"
)

// SetASCIIVideoEnabled toggles sender-side ASCII video for this session.
func (s *VoiceStreamSession) SetASCIIVideoEnabled(enabled bool) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if enabled && s.asciiEnc == nil {
		s.asciiEnc = ascii.NewEncoder()
		s.asciiConv = ascii.NewConverter()
	}
	if enabled && s.asciiStream == nil {
		s.asciiStream = ascii.NewStreamState()
	}
	s.ASCIIVideoEnabled = enabled
	if !enabled {
		s.asciiPending = nil
		s.asciiHasPending = false
		s.asciiSelfLines = nil
	}
}

// SetPeerASCIIVideo records whether the peer advertised ASCII-video support.
func (s *VoiceStreamSession) SetPeerASCIIVideo(supported bool) {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.PeerASCIIVideo = supported
	s.mu.Unlock()
}

// GetASCIIVideoState reports local toggle state and peer capability.
func (s *VoiceStreamSession) GetASCIIVideoState() (enabled, peerSupported bool) {
	if s == nil {
		return false, false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.ASCIIVideoEnabled, s.PeerASCIIVideo
}

func (s *VoiceStreamSession) isASCIIVideoSendingActive() bool {
	if s == nil {
		return false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.ASCIIVideoEnabled && s.PeerASCIIVideo
}

// PushASCIICameraFrame converts a camera Y-plane (luminance) into a grid for transmission.
func (s *VoiceStreamSession) PushASCIICameraFrame(y []byte, w, h, rowStride int) {
	if s == nil {
		return
	}
	s.mu.RLock()
	conv := s.asciiConv
	enabled := s.ASCIIVideoEnabled
	s.mu.RUnlock()
	if !enabled || conv == nil {
		return
	}
	idxs := conv.ConvertYPlane(y, w, h, rowStride)
	lines := ascii.Lines(idxs)
	s.mu.Lock()
	s.asciiPending = idxs
	s.asciiHasPending = true
	s.asciiSelfLines = lines
	s.mu.Unlock()
}

// PushASCIILines accepts a pre-converted grid (desktop webview JS pushes text lines).
func (s *VoiceStreamSession) PushASCIILines(lines []string) {
	if s == nil {
		return
	}
	s.mu.RLock()
	enabled := s.ASCIIVideoEnabled
	s.mu.RUnlock()
	if !enabled {
		return
	}
	idxs := ascii.IndicesFromLines(lines)
	selfCopy := make([]string, len(lines))
	copy(selfCopy, lines)
	s.mu.Lock()
	s.asciiPending = idxs
	s.asciiHasPending = true
	s.asciiSelfLines = selfCopy
	s.mu.Unlock()
}

// popASCIIVideoMsg builds the next outgoing video message for the 120 ms relay
// tick, or nil when nothing should be attached. Applies adaptive cadence:
// half rate while constrained, full pause under heavy jitter.
func (s *VoiceStreamSession) popASCIIVideoMsg() []byte {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.popASCIIVideoMsgLocked()
}

// popASCIIVideoMsgLocked must be called with s.mu held.
func (s *VoiceStreamSession) popASCIIVideoMsgLocked() []byte {
	if s == nil {
		return nil
	}

	// Keyframe requests are honored even when local sending is off (we only watch).
	if s.asciiKeyReqPending {
		s.asciiKeyReqPending = false
		if s.PeerASCIIVideo {
			return ascii.PackMsg(0, ascii.MsgKeyframeReq, nil)
		}
	}

	if !s.ASCIIVideoEnabled || !s.PeerASCIIVideo || s.asciiEnc == nil || !s.asciiHasPending {
		return nil
	}

	s.asciiTick++
	constrained := !s.ConstrainedUntil.IsZero() && time.Now().Before(s.ConstrainedUntil)
	if constrained {
		if s.estimatedJitterMs > 250 {
			return nil // video paused; audio keeps the budget
		}
		if s.asciiTick%2 != 0 {
			return nil // half rate (4.17 fps)
		}
	}

	send, vseq, typ, payload := s.asciiEnc.Encode(s.asciiPending)
	if !send {
		return nil
	}
	return ascii.PackMsg(vseq, typ, payload)
}

// handleASCIIVideoPayload processes the incoming video section of a voice frame.
func (s *VoiceStreamSession) handleASCIIVideoPayload(video []byte) {
	if s == nil || len(video) == 0 {
		return
	}
	vseq, typ, payload, err := ascii.UnpackMsg(video)
	if err != nil {
		return
	}
	if typ == ascii.MsgKeyframeReq {
		s.mu.Lock()
		if s.asciiEnc != nil {
			s.asciiEnc.ForceKeyframe()
		}
		s.mu.Unlock()
		return
	}

	s.mu.Lock()
	if s.asciiStream == nil {
		s.asciiStream = ascii.NewStreamState()
	}
	stream := s.asciiStream
	s.mu.Unlock()

	idxs, keyReq := stream.Apply(vseq, typ, payload)
	if keyReq {
		s.mu.Lock()
		s.asciiKeyReqPending = true
		s.mu.Unlock()
	}
	if idxs != nil {
		lines := ascii.Lines(idxs)
		s.mu.Lock()
		s.asciiLastLines = lines
		s.asciiLastRecvAt = time.Now()
		cb := s.OnASCIIFrame
		s.mu.Unlock()
		if cb != nil {
			go cb(lines)
		}
	}
}

// PopASCIIVideoMsgForTest exposes popASCIIVideoMsg for cross-package tests.
func (s *VoiceStreamSession) PopASCIIVideoMsgForTest() []byte {
	return s.popASCIIVideoMsg()
}

const asciiVideoTimeout = 3 * time.Second

// GetASCIIFrame returns the latest received ASCII frame for polling UIs,
// or nil if no frame has arrived within the active timeout window.
func (s *VoiceStreamSession) GetASCIIFrame() []string {
	if s == nil {
		return nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.asciiLastLines == nil || s.asciiLastRecvAt.IsZero() || time.Since(s.asciiLastRecvAt) >= asciiVideoTimeout {
		return nil
	}
	return s.asciiLastLines
}

// GetASCIISelfFrame returns the latest locally captured ASCII frame for self-preview.
func (s *VoiceStreamSession) GetASCIISelfFrame() []string {
	if s == nil {
		return nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if !s.ASCIIVideoEnabled {
		return nil
	}
	return s.asciiSelfLines
}

// HasASCIIVideoTraffic reports whether remote video frames are actively arriving.
func (s *VoiceStreamSession) HasASCIIVideoTraffic() bool {
	if s == nil {
		return false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.asciiLastLines != nil && !s.asciiLastRecvAt.IsZero() && time.Since(s.asciiLastRecvAt) < asciiVideoTimeout
}
