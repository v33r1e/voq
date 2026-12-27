package secretgroups

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strings"
	"sync"
	"time"

	"nostr_bbs/pkg/voice"
	"nostr_bbs/pkg/voice/codec2"
)

// GroupVoiceSession coordinates audio encoding, deduplication, echo suppression,
// and speaker tracking for a secret group conference.
type GroupVoiceSession struct {
	mu                       sync.RWMutex
	GroupID                  string
	GroupTitle               string
	Topic                    string
	VoiceKey                 []byte
	SpeakerID                string
	Nick                     string
	PubKey                   string
	IsMuted                  bool
	PTTMode                  bool
	IsPTT                    bool
	ActivePlaybackUntil      time.Time
	IsConnected              bool
	IsPQC                    bool
	Seq                      uint32
	EncoderState             voice.ADPCMEncoderState
	PrevFrame                []byte
	Prev2Frame               []byte
	PrevOpusFrame            []byte
	Deduplicator             *voice.PacketDeduplicator
	Speakers                 map[string]*VoiceSpeaker
	OnAudioChunk             func(pcm []byte)
	OnStateChange            func(state VoiceRoomState)
	OnTransmitVoiceEvent     func(encryptedPayload []byte, primary, backup, dual string) error
	OnTransmitSimulcastVoiceEvent func(codec string, encryptedPayload []byte, primary, backup, dual string) error
	SimulcastEnabled         bool
	OnConstrained            func(reason string)
	PrimaryRelay             string
	BackupRelay              string
	OldPrimaryRelay          string
	MigrationDualStreamUntil time.Time
	IsHost                   bool
	IsTor                    bool
	ForcedCodec              bool
	InitialForcedCodec       bool
	DynamicCodec             string
	ConstrainedUntil         time.Time
	ConstrainedDuration      time.Duration
	c2Encoder                *codec2.Encoder
	opusEncoder              *voice.OpusEncoder
	PrevCodec                byte
	IncomingCodec            string
	LastIncomingCodecTime    time.Time
	micBuf                   []byte
	micMu                    sync.Mutex
	vadHangover              int
	localSpeakingUntil       time.Time
	lastActiveSpeaker        string
	lastCodecMode            string
	ScramblerMode            string
	scrambler                *voice.VoiceScrambler
	closeChan                chan struct{}
	closeOnce                sync.Once
	simulcastOpusSeen        map[string]time.Time // speaker -> last time an Opus simulcast twin was seen
	simulcastADPCMSeen       map[string]time.Time // speaker -> last time an ADPCM simulcast twin was seen
	mixMu                    sync.Mutex
	mixPrevGain              map[string]float64 // speaker -> mixer gain applied at the end of the previous block
}

// prefersCodec2Locked reports whether this listener is in explicit Codec2 / constrained Codec2 mode.
// Caller MUST hold s.mu.
func (s *GroupVoiceSession) prefersCodec2Locked() bool {
	return s.ForcedCodec || s.InitialForcedCodec || (s.DynamicCodec == "codec2" && time.Now().Before(s.ConstrainedUntil))
}

// ShouldDropCodecFrame decides whether an incoming frame is a redundant simulcast twin.
// Opus (the default group codec) is always accepted, for Clearnet and Tor listeners alike.
// Only when a speaker simulcasts the same sequence as ADPCM + Codec2 do we keep exactly one twin:
// Codec2 for listeners in explicit Codec2, ADPCM for everyone else.
// A speaker who sends Codec2 alone (Codec2 sender) is never dropped.
func (s *GroupVoiceSession) ShouldDropCodecFrame(speakerKey, codecTag string) bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.simulcastOpusSeen == nil {
		s.simulcastOpusSeen = make(map[string]time.Time)
	}
	if s.simulcastADPCMSeen == nil {
		s.simulcastADPCMSeen = make(map[string]time.Time)
	}
	switch codecTag {
	case "opus":
		if !voice.HasOpusSupport() {
			return true // Local platform has no Opus decoder (Android/gomobile) -> drop unparseable Opus frame to avoid silence/errors
		}
		s.simulcastOpusSeen[speakerKey] = time.Now()
		return s.prefersCodec2Locked()
	case "adpcm":
		if voice.HasOpusSupport() {
			// On desktop with Opus, only drop redundant ADPCM twin if an OPUS twin was received recently (< 2s)
			if t, ok := s.simulcastOpusSeen[speakerKey]; ok && time.Since(t) < 2*time.Second {
				return true
			}
		}
		s.simulcastADPCMSeen[speakerKey] = time.Now()
		return s.prefersCodec2Locked()
	case "codec2":
		if s.prefersCodec2Locked() {
			return false
		}
		if t, ok := s.simulcastOpusSeen[speakerKey]; ok && time.Since(t) < 2*time.Second {
			return true // Opus twin of this exact stream is arriving; avoid duplicate sequence conflicts
		}
		if t, ok := s.simulcastADPCMSeen[speakerKey]; ok && time.Since(t) < 2*time.Second {
			return true // ADPCM twin of this exact stream is arriving; avoid duplicate sequence conflicts
		}
		return false
	}
	return false
}

// currentTxCodecLocked returns the codec name this session transmits with. Caller MUST hold s.mu.
func (s *GroupVoiceSession) currentTxCodecLocked() string {
	if s.ForcedCodec || (s.DynamicCodec == "codec2" && time.Now().Before(s.ConstrainedUntil)) {
		return "codec2"
	}
	if !voice.HasOpusSupport() || s.DynamicCodec == "adpcm" {
		return "adpcm"
	}
	return "opus"
}

// NewGroupVoiceSession creates an isolated group voice session.
func NewGroupVoiceSession(groupID, groupTitle string, masterSecret []byte, localNick, localPK string) (*GroupVoiceSession, error) {
	if len(masterSecret) == 0 {
		return nil, errors.New("master secret is empty")
	}

	randID := make([]byte, 8)
	_, _ = rand.Read(randID)
	speakerID := hex.EncodeToString(randID)

	voiceKey := DeriveGroupEncryptionKey(masterSecret, "voice")
	topic := ComputeVoiceTopic(masterSecret)

	if localNick == "" {
		if len(localPK) >= 8 {
			localNick = localPK[:8]
		} else {
			localNick = "User"
		}
	}

	sess := &GroupVoiceSession{
		GroupID:      groupID,
		GroupTitle:   groupTitle,
		Topic:        topic,
		VoiceKey:     voiceKey,
		SpeakerID:    speakerID,
		Nick:         localNick,
		PubKey:       localPK,
		IsConnected:      true,
		IsMuted:          false,
		SimulcastEnabled: true,
		Deduplicator:     voice.NewPacketDeduplicator(),
		Speakers:      make(map[string]*VoiceSpeaker),
		ScramblerMode: voice.ScramblerOff,
		scrambler:     voice.NewVoiceScrambler(),
		closeChan:     make(chan struct{}),
	}
	if !voice.HasOpusSupport() {
		sess.DynamicCodec = "adpcm"
	}
	go sess.activeSpeakerLoop()
	go sess.sendLoop()
	return sess, nil
}

// SetMute updates the local microphone mute state.
func (s *GroupVoiceSession) SetMute(muted bool) {
	s.mu.Lock()
	s.IsMuted = muted
	s.mu.Unlock()
	s.notifyState()
}

// SetRelayRoute updates the active primary and backup streaming relays with Make-Before-Break dual streaming.
func (s *GroupVoiceSession) SetRelayRoute(primary, backup string) {
	s.mu.Lock()
	if s.PrimaryRelay != "" && s.PrimaryRelay != primary {
		s.OldPrimaryRelay = s.PrimaryRelay
		s.MigrationDualStreamUntil = time.Now().Add(5 * time.Second)
	}
	s.PrimaryRelay = primary
	s.BackupRelay = backup
	s.mu.Unlock()
	s.notifyState()
}

// SetHost marks whether this participant is the room host/coordinator.
func (s *GroupVoiceSession) SetHost(isHost bool) {
	s.mu.Lock()
	s.IsHost = isHost
	s.mu.Unlock()
	s.notifyState()
}

// SetTor marks this participant as connected via Tor. It only enables the deeper Tor jitter cushion
// and the net=tor tag; the codec stays Opus (Codec2 requires explicit Codec2 via SetForcedCodec).
func (s *GroupVoiceSession) SetTor(isTor bool) {
	s.mu.Lock()
	s.IsTor = isTor
	for _, spk := range s.Speakers {
		if spk != nil && spk.Pipeline != nil && isTor {
			spk.Pipeline.mu.Lock()
			spk.Pipeline.IsTor = true
			spk.Pipeline.mu.Unlock()
		}
	}
	s.mu.Unlock()
	s.notifyState()
}

// SetForcedCodec configures whether the room is locked into Codec2 vocoder.
func (s *GroupVoiceSession) SetForcedCodec(forced bool) {
	s.mu.Lock()
	if s.InitialForcedCodec && !forced {
		// Locked: when Codec2 is established, switching to high quality sound is strictly prohibited.
		s.mu.Unlock()
		return
	}
	s.ForcedCodec = forced
	if !forced {
		s.DynamicCodec = ""
		s.ConstrainedUntil = time.Time{}
	}
	s.mu.Unlock()
	s.notifyState()
}

// SetConstrained engages dynamic adaptation to Codec2 due to network congestion or packet loss.
func (s *GroupVoiceSession) SetConstrained(reason string) {
	s.mu.Lock()
	if s.ForcedCodec || s.InitialForcedCodec {
		s.mu.Unlock()
		return // Locked in Codec2; no testing, probing, or dynamic degradation timer
	}
	dur := s.ConstrainedDuration
	if dur <= 0 {
		dur = 20 * time.Second
	}
	s.DynamicCodec = "codec2"
	s.ConstrainedUntil = time.Now().Add(dur)
	s.mu.Unlock()
	s.notifyState()
}

// SetScramblerMode updates the active voice scrambler preset for the group voice room.
func (s *GroupVoiceSession) SetScramblerMode(mode string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	if s.scrambler == nil {
		s.scrambler = voice.NewVoiceScrambler()
	}
	s.scrambler.SetMode(mode)
	s.ScramblerMode = s.scrambler.GetMode()
	s.mu.Unlock()
	s.micMu.Lock()
	s.micBuf = nil // Flush old scrambled microphone buffer immediately
	s.micMu.Unlock()
	s.notifyState()
}

// GetScramblerMode returns the active voice scrambler preset.
func (s *GroupVoiceSession) GetScramblerMode() string {
	if s == nil {
		return voice.ScramblerOff
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.scrambler == nil {
		return voice.ScramblerOff
	}
	return s.scrambler.GetMode()
}

// CycleScramblerMode advances to the next scrambler preset and returns the new mode.
func (s *GroupVoiceSession) CycleScramblerMode() string {
	if s == nil {
		return voice.ScramblerOff
	}
	s.mu.Lock()
	if s.scrambler == nil {
		s.scrambler = voice.NewVoiceScrambler()
	}
	s.ScramblerMode = s.scrambler.CycleMode()
	s.mu.Unlock()
	s.micMu.Lock()
	s.micBuf = nil // Flush old scrambled microphone buffer immediately
	s.micMu.Unlock()
	s.notifyState()
	return s.ScramblerMode
}

// PushMicrophonePCM adds captured 16kHz S16LE PCM samples to the FIFO queue.
// It applies the voice scrambler (if active), absorbs arbitrary hardware capture chunk sizes,
// and buffers for 120ms framing.
func (s *GroupVoiceSession) PushMicrophonePCM(pcm []byte) {
	if s == nil || len(pcm) == 0 {
		return
	}
	s.mu.RLock()
	connected := s.IsConnected
	muted := s.IsMuted
	s.mu.RUnlock()
	if !connected || muted {
		return
	}

	chunk := make([]byte, len(pcm))
	copy(chunk, pcm)

	s.mu.Lock()
	if s.scrambler != nil && s.ScramblerMode != voice.ScramblerOff && s.ScramblerMode != "" {
		chunk = s.scrambler.Process(chunk)
	}
	s.mu.Unlock()

	if !voice.IsSilencePCM(chunk) {
		s.mu.Lock()
		s.localSpeakingUntil = time.Now().Add(600 * time.Millisecond)
		s.mu.Unlock()
	}

	s.micMu.Lock()
	s.micBuf = append(s.micBuf, chunk...)
	// Microphone capture FIFO buffer: 1.5s capacity (48000 bytes @ 16kHz S16LE) absorbs OS scheduling & hardware burst timings without dropping captured voice
	if len(s.micBuf) > 48000 {
		s.micBuf = s.micBuf[len(s.micBuf)-48000:]
	}
	s.micMu.Unlock()
}

// hasTorParticipantsLocked checks if any participant in the conference room is connected via Tor.
// Caller MUST hold s.mu (RLock or Lock).
func (s *GroupVoiceSession) hasTorParticipantsLocked() bool {
	if s == nil {
		return false
	}
	for _, spk := range s.Speakers {
		if spk != nil && spk.Pipeline != nil && spk.Pipeline.IsTor {
			return true
		}
	}
	return false
}

// HasTorParticipants checks if any participant in the conference room is connected via Tor.
func (s *GroupVoiceSession) HasTorParticipants() bool {
	if s == nil {
		return false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.hasTorParticipantsLocked()
}

func (s *GroupVoiceSession) popMicrophonePCM(numBytes int) []byte {
	if s == nil || numBytes <= 0 {
		return nil
	}
	s.micMu.Lock()
	defer s.micMu.Unlock()

	if len(s.micBuf) == 0 {
		return nil
	}

	avail := len(s.micBuf)
	if avail > numBytes {
		avail = numBytes
	}
	avail = avail &^ 1 // Ensure 16-bit 2-byte alignment
	if avail == 0 || avail > len(s.micBuf) {
		return nil
	}

	chunk := make([]byte, avail)
	copy(chunk, s.micBuf[:avail])
	s.micBuf = s.micBuf[avail:]
	return chunk
}

// sendLoop runs at 120ms intervals (8.33 pkts/sec) to encode, encrypt, and broadcast audio
// strictly below Nostr relay rate limits, with Voice Activity Detection (VAD) and silence heartbeat.
func (s *GroupVoiceSession) sendLoop() {
	frameDurationMs := 120
	frameBytes := 3840 // 120ms @ 16kHz S16LE mono (1920 samples) -> 8.33 pkts/sec!
	maxHangover := 6   // 6 * 120ms = 720ms

	ticker := time.NewTicker(time.Duration(frameDurationMs) * time.Millisecond)
	defer ticker.Stop()
	lastHeartbeat := time.Now()
	var lastRealAudioTime time.Time

	for {
		select {
		case <-s.closeChan:
			return
		case <-ticker.C:
			s.mu.RLock()
			connected := s.IsConnected
			muted := s.IsMuted
			pttMode := s.PTTMode
			isPTT := s.IsPTT
			activePlaybackUntil := s.ActivePlaybackUntil
			transmitFn := s.OnTransmitVoiceEvent
			simulcastTransmitFn := s.OnTransmitSimulcastVoiceEvent
			primary := s.PrimaryRelay
			backup := s.BackupRelay
			dual := ""
			if time.Now().Before(s.MigrationDualStreamUntil) {
				dual = s.OldPrimaryRelay
			}
			s.mu.RUnlock()

			if !connected || (transmitFn == nil && simulcastTransmitFn == nil) {
				continue
			}

			if muted || (pttMode && !isPTT) {
				_ = s.popMicrophonePCM(frameBytes)
				continue
			}

			s.micMu.Lock()
			micLen := len(s.micBuf)
			s.micMu.Unlock()

			var pcmChunk []byte
			if micLen == 0 {
				// During speech pause, send silence keepalive heartbeat every 360ms
				if time.Since(lastHeartbeat) >= 360*time.Millisecond {
					pcmChunk = make([]byte, frameBytes)
					lastHeartbeat = time.Now()
				} else {
					continue
				}
			} else if micLen < frameBytes {
				// Less than 1 full 120ms frame in buffer:
				// If speech ended or paused (>160ms since last speech): pad tail with silence and transmit final frame
				// Otherwise wait for next callback to accumulate the full 120ms frame smoothly without dropping speech!
				if !lastRealAudioTime.IsZero() && time.Since(lastRealAudioTime) > 160*time.Millisecond {
					partial := s.popMicrophonePCM(frameBytes)
					pcmChunk = make([]byte, frameBytes)
					copy(pcmChunk, partial)
				} else {
					continue
				}
			} else {
				pcmChunk = s.popMicrophonePCM(frameBytes)
			}

			// Voice Activity Detection (VAD) with Acoustic Echo Ducking (AEDS):
			// When remote speakers are actively playing sound through local speaker/loudspeaker,
			// elevate the VAD threshold from 30 to 350 to suppress acoustic feedback/howling (Larsen effect).
			var isSilence bool
			if time.Now().Before(activePlaybackUntil) {
				isSilence = voice.IsSilencePCMThreshold(pcmChunk, 350)
			} else {
				isSilence = voice.IsSilencePCM(pcmChunk)
			}
			s.mu.Lock()
			if !isSilence {
				lastRealAudioTime = time.Now()
				s.vadHangover = maxHangover
				s.localSpeakingUntil = time.Now().Add(600 * time.Millisecond)
			} else {
				if s.vadHangover > 0 {
					s.vadHangover--
					s.localSpeakingUntil = time.Now().Add(600 * time.Millisecond)
				} else {
					// Silence suppression: send only heartbeat packet every 360ms
					if time.Since(lastHeartbeat) < 360*time.Millisecond {
						s.mu.Unlock()
						continue
					}
				}
			}
			lastHeartbeat = time.Now()

			// 1. Encode: default single-stream Opus 16kHz for every participant (Clearnet and Tor).
			// Codec2 only in explicit Codec2 / constrained mode; legacy ADPCM+Codec2 simulcast only if explicitly enabled.
			useCodec2 := s.ForcedCodec || (s.DynamicCodec == "codec2" && time.Now().Before(s.ConstrainedUntil))
			isSimulcast := s.SimulcastEnabled && !s.IsTor && simulcastTransmitFn != nil

			if isSimulcast && !useCodec2 {
				// HD ADPCM (for Android and non-Opus peers)
				if s.PrevCodec != voice.VoiceCodecADPCM {
					s.EncoderState.Reset()
				}
				adpcmEncoded := s.EncoderState.Encode(pcmChunk)
				s.Seq++
				seq := s.Seq
				var fecADPCM []byte
				if len(s.PrevFrame) > 0 && s.PrevCodec == voice.VoiceCodecADPCM {
					fecADPCM = s.PrevFrame
				}
				s.Prev2Frame = s.PrevFrame
				s.PrevFrame = adpcmEncoded
				s.PrevCodec = voice.VoiceCodecADPCM

				// Opus 16kHz Wideband (if supported on this platform e.g. Desktop)
				var opusEncoded []byte
				var fecOpus []byte
				if voice.HasOpusSupport() && s.DynamicCodec != "adpcm" {
					if s.opusEncoder == nil {
						s.opusEncoder, _ = voice.NewOpusEncoder(16000, 1, 32000)
					}
					if s.opusEncoder != nil {
						opusEncoded, _ = s.opusEncoder.Encode(pcmChunk)
						if len(opusEncoded) > 0 {
							fecOpus = s.PrevOpusFrame
							s.PrevOpusFrame = opusEncoded
						}
					}
				}

				// Codec2 1200 bps (120ms = 960 samples @ 8kHz = 18 bytes)
				if s.c2Encoder == nil {
					s.c2Encoder, _ = codec2.NewEncoder(codec2.Mode1200)
				}
				var c2Encoded []byte
				if s.c2Encoder != nil {
					s8k := voice.Downsample16kTo8k(pcmChunk)
					c2Encoded = s.c2Encoder.Encode(s8k)
				}
				voiceKey := s.VoiceKey
				s.mu.Unlock()

				// Transmit Opus frame FIRST (for Desktop & Opus-capable peers so simulcastOpusSeen is registered before ADPCM/Codec2 twins arrive)
				if len(opusEncoded) > 0 {
					flagsOpus := voice.VoiceCodecOpus
					if len(fecOpus) > 0 {
						flagsOpus |= voice.VoiceFlagHasFEC
					}
					packedOpus := voice.PackVoiceFrame(seq, flagsOpus, opusEncoded, fecOpus)
					if encOpus, err := EncryptGroupPayload(voiceKey, packedOpus); err == nil {
						_ = simulcastTransmitFn("opus", encOpus, primary, backup, dual)
					}
				}

				// Transmit HD ADPCM frame (for non-Opus fallback peers)
				flagsADPCM := voice.VoiceCodecADPCM
				if len(fecADPCM) > 0 {
					flagsADPCM |= voice.VoiceFlagHasFEC
				}
				packedHD := voice.PackVoiceFrame(seq, flagsADPCM, adpcmEncoded, fecADPCM)
				if encHD, err := EncryptGroupPayload(voiceKey, packedHD); err == nil {
					_ = simulcastTransmitFn("adpcm", encHD, primary, backup, dual)
				}

				// Transmit Codec2 1200 bps frame (for Tor/Constrained peers)
				if len(c2Encoded) > 0 {
					packedC2 := voice.PackVoiceFrame(seq, voice.VoiceCodecCodec2_1200, c2Encoded, nil)
					if encC2, err := EncryptGroupPayload(voiceKey, packedC2); err == nil {
						_ = simulcastTransmitFn("codec2", encC2, primary, backup, dual)
					}
				}
				continue
			}

			var encoded []byte
			var frameCodec byte

			if useCodec2 {
				mode := codec2.Mode2400
				frameCodec = voice.VoiceCodecCodec2_2400
				if s.DynamicCodec == "codec2_1200" {
					mode = codec2.Mode1200
					frameCodec = voice.VoiceCodecCodec2_1200
				}
				if s.PrevCodec != frameCodec {
					if s.c2Encoder != nil {
						s.c2Encoder.Close()
						s.c2Encoder = nil
					}
					s.c2Encoder, _ = codec2.NewEncoder(mode)
				} else if s.c2Encoder == nil {
					s.c2Encoder, _ = codec2.NewEncoder(mode)
				}
				if s.c2Encoder != nil {
					s8k := voice.Downsample16kTo8k(pcmChunk)
					encoded = s.c2Encoder.Encode(s8k)
				}
			} else if s.DynamicCodec == "adpcm" {
				frameCodec = voice.VoiceCodecADPCM
				if s.PrevCodec != voice.VoiceCodecADPCM {
					s.EncoderState.Reset()
				}
				encoded = s.EncoderState.Encode(pcmChunk)
			} else {
				// Default: Opus 16kHz Wideband VoIP (32 kbps CBR with SILK LBRR in-band FEC)
				frameCodec = voice.VoiceCodecOpus
				if s.opusEncoder == nil {
					s.opusEncoder, _ = voice.NewOpusEncoder(16000, 1, 32000)
				}
				if s.opusEncoder != nil {
					encoded, _ = s.opusEncoder.Encode(pcmChunk)
				}
				if len(encoded) == 0 {
					frameCodec = voice.VoiceCodecADPCM
					if s.PrevCodec != voice.VoiceCodecADPCM {
						s.EncoderState.Reset()
					}
					encoded = s.EncoderState.Encode(pcmChunk)
				}
			}

			if len(encoded) == 0 {
				s.mu.Unlock()
				continue
			}

			// 2. Pack structured VoIP frame with sequence number and in-band FEC
			s.Seq++
			seq := s.Seq
			var fec []byte
			flags := frameCodec
			if len(s.PrevFrame) > 0 && s.PrevCodec == frameCodec {
				fec = s.PrevFrame
				flags |= voice.VoiceFlagHasFEC
			}

			packed := voice.PackVoiceFrame(seq, flags, encoded, fec)
			s.Prev2Frame = s.PrevFrame
			s.PrevFrame = encoded
			s.PrevCodec = frameCodec
			voiceKey := s.VoiceKey
			s.mu.Unlock()

			// 3. Encrypt packed VoIP frame with symmetric group voice key
			encrypted, err := EncryptGroupPayload(voiceKey, packed)
			if err != nil {
				continue
			}

			// 4. Transmit concurrently to primary and backup relays
			if simulcastTransmitFn != nil {
				cName := "opus"
				if frameCodec == voice.VoiceCodecCodec2_1200 || frameCodec == voice.VoiceCodecCodec2_2400 {
					cName = "codec2"
				} else if frameCodec == voice.VoiceCodecADPCM {
					cName = "adpcm"
				}
				_ = simulcastTransmitFn(cName, encrypted, primary, backup, dual)
			} else if transmitFn != nil {
				_ = transmitFn(encrypted, primary, backup, dual)
			}
		}
	}
}


// GetSpeakerPipelineForTest returns the SpeakerAudioPipeline for a speaker for testing.
func (s *GroupVoiceSession) GetSpeakerPipelineForTest(speakerID string) *SpeakerAudioPipeline {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if spk, ok := s.Speakers[speakerID]; ok {
		return spk.Pipeline
	}
	return nil
}

// ToggleMute toggles mute and returns the new value.
func (s *GroupVoiceSession) ToggleMute() bool {
	s.mu.Lock()
	s.IsMuted = !s.IsMuted
	m := s.IsMuted
	s.mu.Unlock()
	s.notifyState()
	return m
}

// SetPTT updates the Push-to-Talk active state.
func (s *GroupVoiceSession) SetPTT(active bool) {
	s.mu.Lock()
	s.IsPTT = active
	s.mu.Unlock()
	s.notifyState()
}

// SetPTTMode enables or disables Push-to-Talk gating mode.
func (s *GroupVoiceSession) SetPTTMode(enabled bool) {
	s.mu.Lock()
	s.PTTMode = enabled
	s.mu.Unlock()
	s.notifyState()
}

// TogglePTTMode toggles Push-to-Talk mode and returns the new state.
func (s *GroupVoiceSession) TogglePTTMode() bool {
	s.mu.Lock()
	s.PTTMode = !s.PTTMode
	m := s.PTTMode
	s.mu.Unlock()
	s.notifyState()
	return m
}

// Close disconnects the voice session.
func (s *GroupVoiceSession) Close() {
	s.closeOnce.Do(func() {
		close(s.closeChan)
	})
	s.mu.Lock()
	s.IsConnected = false
	if s.c2Encoder != nil {
		s.c2Encoder.Close()
		s.c2Encoder = nil
	}
	if s.opusEncoder != nil {
		s.opusEncoder.Close()
		s.opusEncoder = nil
	}
	for _, spk := range s.Speakers {
		if spk.Pipeline != nil {
			spk.Pipeline.Close()
		}
	}
	s.Speakers = make(map[string]*VoiceSpeaker)
	s.mu.Unlock()
	s.notifyState()
}

// ResetDecodersAndBuffers resets local encoder state and all remote speaker pipelines upon epoch changes.
func (s *GroupVoiceSession) ResetDecodersAndBuffers() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.opusEncoder != nil {
		s.opusEncoder.Reset()
	}
	for _, spk := range s.Speakers {
		if spk.Pipeline != nil {
			spk.Pipeline.Reset()
		}
	}
}

// UpdateMasterSecret updates the voice encryption key and resets decoders and buffers for the new epoch.
func (s *GroupVoiceSession) UpdateMasterSecret(newMasterSecret []byte) error {
	if len(newMasterSecret) == 0 {
		return errors.New("new master secret is empty")
	}
	newVoiceKey := DeriveGroupEncryptionKey(newMasterSecret, "voice")
	newTopic := ComputeVoiceTopic(newMasterSecret)

	s.mu.Lock()
	s.VoiceKey = newVoiceKey
	s.Topic = newTopic
	s.mu.Unlock()

	s.ResetDecodersAndBuffers()
	return nil
}

// EncodeOutgoingFrame encodes local 16-bit 16kHz PCM samples into an encrypted voice packet.
// Returns encrypted packet payload, or nil if muted.
func (s *GroupVoiceSession) EncodeOutgoingFrame(pcm []byte) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if !s.IsConnected || s.IsMuted {
		return nil, nil
	}

	if len(pcm) == 0 {
		return nil, nil
	}

	level := computeRMSLevel(pcm)
	if level > 0.04 {
		s.localSpeakingUntil = time.Now().Add(600 * time.Millisecond)
	}

	// 1. Encode with either Codec2 2400/1200 bps or IMA ADPCM based on room mode & link health
	useCodec2 := s.ForcedCodec || (s.DynamicCodec == "codec2" && time.Now().Before(s.ConstrainedUntil))
	var encoded []byte
	var frameCodec byte

	if useCodec2 {
		mode := codec2.Mode2400
		frameCodec = voice.VoiceCodecCodec2_2400
		if s.DynamicCodec == "codec2_1200" {
			mode = codec2.Mode1200
			frameCodec = voice.VoiceCodecCodec2_1200
		}
		if s.PrevCodec != frameCodec {
			if s.c2Encoder != nil {
				s.c2Encoder.Close()
				s.c2Encoder = nil
			}
			s.c2Encoder, _ = codec2.NewEncoder(mode)
		} else if s.c2Encoder == nil {
			s.c2Encoder, _ = codec2.NewEncoder(mode)
		}
		if s.c2Encoder != nil {
			s8k := voice.Downsample16kTo8k(pcm)
			encoded = s.c2Encoder.Encode(s8k)
		}
	} else if s.DynamicCodec == "adpcm" {
		frameCodec = voice.VoiceCodecADPCM
		if s.PrevCodec != voice.VoiceCodecADPCM {
			s.EncoderState.Reset()
		}
		encoded = s.EncoderState.Encode(pcm)
	} else {
		// Default: Opus 16kHz Wideband VoIP (32 kbps CBR with SILK LBRR in-band FEC)
		frameCodec = voice.VoiceCodecOpus
		if s.opusEncoder == nil {
			s.opusEncoder, _ = voice.NewOpusEncoder(16000, 1, 32000)
		}
		if s.opusEncoder != nil {
			encoded, _ = s.opusEncoder.Encode(pcm)
		}
		if len(encoded) == 0 {
			frameCodec = voice.VoiceCodecADPCM
			if s.PrevCodec != voice.VoiceCodecADPCM {
				s.EncoderState.Reset()
			}
			encoded = s.EncoderState.Encode(pcm)
		}
	}

	if len(encoded) == 0 {
		return nil, nil
	}

	// 2. Pack structured VoIP frame with sequence number and in-band FEC
	s.Seq++
	seq := s.Seq
	var fec []byte
	flags := frameCodec
	if len(s.PrevFrame) > 0 && s.PrevCodec == frameCodec {
		fec = s.PrevFrame
		flags |= voice.VoiceFlagHasFEC
	}

	packed := voice.PackVoiceFrame(seq, flags, encoded, fec)
	s.Prev2Frame = s.PrevFrame
	s.PrevFrame = encoded
	s.PrevCodec = frameCodec

	// 3. Encrypt packed VoIP frame with symmetric group voice key
	encrypted, err := EncryptGroupPayload(s.VoiceKey, packed)
	if err != nil {
		return nil, err
	}

	return encrypted, nil
}

// SpeakerAudioPipeline manages packet deduplication, in-band FEC recovery,
// jitter estimation, adaptive buffering, and packet loss concealment (PLC) for a single speaker.
type SpeakerAudioPipeline struct {
	mu                  sync.Mutex
	SpeakerID           string
	Deduplicator        *voice.PacketDeduplicator
	LastSeq             uint32
	HasLastSeq          bool
	LastPacketRecvTime  time.Time
	IsTor               bool // True if remote speaker is connected via Tor
	EstimatedJitterMs   float64
	JitterBuffering     bool
	TalkspurtActive     bool
	ConsecutivePLCCount int
	UnplayedPLCBytes    int
	lastPopSample       int16
	hasLastPopSample    bool
	LastDecodedPCM      []byte
	PlayBuf             []byte
	LastAmp             int
	c2Decoder           *codec2.Decoder
	opusDecoder         *voice.OpusDecoder
	prevCodec           byte
	lostCount           int
	recvCount           int
	fecRecoveredCount   int
	VirtualNow          time.Time // Virtual clock for deterministic test simulations
	OnConstrained       func(reason string)
}

// SetVirtualTime updates the virtual clock used during simulation tests.
func (p *SpeakerAudioPipeline) SetVirtualTime(t time.Time) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.VirtualNow = t
}

func (p *SpeakerAudioPipeline) currentTime() time.Time {
	if !p.VirtualNow.IsZero() {
		return p.VirtualNow
	}
	return time.Now()
}

// NewSpeakerAudioPipeline creates a fresh pipeline for a remote speaker.
func NewSpeakerAudioPipeline(speakerID string) *SpeakerAudioPipeline {
	return &SpeakerAudioPipeline{
		SpeakerID:       speakerID,
		Deduplicator:    voice.NewPacketDeduplicator(),
		JitterBuffering: true,
	}
}

// Close frees any allocated decoder resources.
func (p *SpeakerAudioPipeline) Close() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.c2Decoder != nil {
		p.c2Decoder.Close()
		p.c2Decoder = nil
	}
	if p.opusDecoder != nil {
		p.opusDecoder.Close()
		p.opusDecoder = nil
	}
}

// Reset clears decoder history, LPC predictors, and jitter buffers upon key/epoch changes or reconnection.
func (p *SpeakerAudioPipeline) Reset() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.opusDecoder != nil {
		p.opusDecoder.Reset()
	}
	p.PlayBuf = nil
	p.LastDecodedPCM = nil
	p.ConsecutivePLCCount = 0
	p.JitterBuffering = true
	p.TalkspurtActive = false
	p.HasLastSeq = false
}

// GetFECRecoveredCount returns the total number of packets successfully recovered via in-band FEC.
func (p *SpeakerAudioPipeline) GetFECRecoveredCount() int {
	if p == nil {
		return 0
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.fecRecoveredCount
}

// PushFrame processes an incoming VoIP frame: deduplicates, recovers missing packets via FEC,
// decodes audio, and inserts into adaptive jitter buffer.
func (p *SpeakerAudioPipeline) PushFrame(frame *voice.VoiceFrame) []byte {
	if p == nil || frame == nil {
		return nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()

	// 1. Deduplicate (protects against redundant copies from dual/multi-relays)
	if p.Deduplicator.IsDuplicate(frame.Seq) {
		return nil
	}

	var diff int32
	if p.HasLastSeq {
		diff = int32(frame.Seq - p.LastSeq)
	}

	// 2. Out-of-order LATE packet handling:
	codec := frame.Codec()
	if codec == voice.VoiceCodecOpus {
		if p.opusDecoder == nil {
			p.opusDecoder, _ = voice.NewOpusDecoder(16000, 1)
		}
	} else if codec == voice.VoiceCodecCodec2_1200 || codec == voice.VoiceCodecCodec2_2400 {
		mode := codec2.Mode2400
		if codec == voice.VoiceCodecCodec2_1200 {
			mode = codec2.Mode1200
		}
		if p.prevCodec != codec {
			if p.c2Decoder != nil {
				p.c2Decoder.Close()
				p.c2Decoder = nil
			}
			p.c2Decoder, _ = codec2.NewDecoder(mode)
		} else if p.c2Decoder == nil {
			p.c2Decoder, _ = codec2.NewDecoder(mode)
		}
	}
	p.prevCodec = codec

	if p.HasLastSeq && diff <= 0 {
		if diff >= -8 && diff <= -1 {
			pcm := voice.DecodeVoicePayload(frame.Primary, codec, p.c2Decoder, p.opusDecoder)
			if len(pcm) > 0 {
				slotOffset := int(-diff) * len(pcm)
				if len(p.PlayBuf) >= slotOffset {
					insertPos := len(p.PlayBuf) - slotOffset
					newBuf := make([]byte, 0, len(p.PlayBuf)+len(pcm))
					newBuf = append(newBuf, p.PlayBuf[:insertPos]...)
					newBuf = append(newBuf, pcm...)
					newBuf = append(newBuf, p.PlayBuf[insertPos:]...)
					p.PlayBuf = newBuf
				} else {
					// Slot has already been played out to user; do NOT append past audio into future!
				}
				p.LastDecodedPCM = pcm
				p.LastAmp = computePeakAmplitude(pcm)
				p.LastPacketRecvTime = p.currentTime()
				p.TalkspurtActive = true
				if len(p.PlayBuf) >= 7680 {
					p.JitterBuffering = false
				}
				return pcm
			}
		}
		// Dropped older late packet; never regress p.LastSeq backwards!
		return nil
	}

	var recoveredFEC []byte
	// 3. In-band FEC packet loss recovery:
	// If sequence jumped (diff >= 2, e.g. exactly one packet lost on primary relay), and this frame carries FEC:
	if p.HasLastSeq && diff >= 2 {
		fecLen := len(frame.FECPayload)
		primLen := len(frame.Primary)
		if primLen == 0 {
			primLen = 960
		}

		if codec == voice.VoiceCodecOpus && p.opusDecoder != nil {
			// Mark all intermediate lost sequences in Deduplicator so delayed duplicate packets
			// from the 2nd relay do not re-enter the stateful Opus decoder out-of-order or get double-inserted!
			for seq := p.LastSeq + 1; seq < frame.Seq; seq++ {
				p.Deduplicator.IsDuplicate(seq)
			}

			// A. If multiple packets were lost in a burst (diff > 2), recover (Seq-2) via LBRR inside FECPayload (if present) or native PLC
			for gap := int32(1); gap < diff-1; gap++ {
				if gap == diff-2 && fecLen > 0 {
					fecAudio2, err := p.opusDecoder.DecodeFEC(frame.FECPayload, 1920)
					if err == nil && len(fecAudio2) > 0 {
						p.fecRecoveredCount++
						p.pushPCMInternal(fecAudio2)
						continue
					}
				}
				plcChunk, err := p.opusDecoder.DecodePLC(1920)
				if err == nil && len(plcChunk) > 0 {
					p.pushPCMInternal(plcChunk)
				}
			}
			// B. Reconstruct the lost frame (Seq-1) immediately preceding the received frame:
			// Prefer the bit-exact piggybacked previous Opus packet (frame.FECPayload) when available!
			if fecLen > 0 {
				lostAudio := voice.DecodeVoicePayload(frame.FECPayload, codec, p.c2Decoder, p.opusDecoder)
				if len(lostAudio) > 0 {
					p.fecRecoveredCount++
					p.pushPCMInternal(lostAudio)
					recoveredFEC = lostAudio
				}
			} else if fecAudio, err := p.opusDecoder.DecodeFEC(frame.Primary, 1920); err == nil && len(fecAudio) > 0 {
				p.fecRecoveredCount++
				p.pushPCMInternal(fecAudio)
				recoveredFEC = fecAudio
			} else {
				plcChunk, err := p.opusDecoder.DecodePLC(1920)
				if err == nil && len(plcChunk) > 0 {
					p.pushPCMInternal(plcChunk)
				}
			}
		} else if fecLen >= primLen*2 && fecLen%2 == 0 {
			// Dual-frame FEC payload
			half := fecLen / 2
			if diff >= 3 {
				// Burst loss: recover both frame (Seq-2) and frame (Seq-1)
				lostSeq2 := frame.Seq - 2
				lostSeq1 := frame.Seq - 1
				if diff > 3 && len(p.LastDecodedPCM) > 0 {
					bridgeLen := half * 320 / 18 // approximate PCM len
					if bridgeLen > 1280 {
						bridgeLen = 1280
					}
					if bridgeLen < 320 {
						bridgeLen = 320
					}
					plcBridge := voice.SynthesizePLCFrame(p.LastDecodedPCM, p.LastAmp, 120*time.Millisecond, 1, bridgeLen)
					if len(plcBridge) > 0 {
						p.pushPCMInternal(plcBridge)
					}
				}
				if !p.Deduplicator.IsDuplicate(lostSeq2) {
					pcm2 := voice.DecodeVoicePayload(frame.FECPayload[:half], codec, p.c2Decoder, p.opusDecoder)
					if len(pcm2) > 0 {
						p.pushPCMInternal(pcm2)
						p.fecRecoveredCount++
					}
				}
				if !p.Deduplicator.IsDuplicate(lostSeq1) {
					pcm1 := voice.DecodeVoicePayload(frame.FECPayload[half:], codec, p.c2Decoder, p.opusDecoder)
					if len(pcm1) > 0 {
						p.pushPCMInternal(pcm1)
						p.fecRecoveredCount++
						recoveredFEC = pcm1
					}
				}
			} else {
				// Single packet loss (diff == 2): recover lost frame (Seq-1) from second half
				lostSeq := frame.Seq - 1
				if !p.Deduplicator.IsDuplicate(lostSeq) {
					pcm1 := voice.DecodeVoicePayload(frame.FECPayload[half:], codec, p.c2Decoder, p.opusDecoder)
					if len(pcm1) > 0 {
						p.pushPCMInternal(pcm1)
						p.fecRecoveredCount++
						recoveredFEC = pcm1
					}
				}
			}
		} else if fecLen > 0 {
			lostSeq := frame.Seq - 1
			if !p.Deduplicator.IsDuplicate(lostSeq) {
				fecPCM := voice.DecodeVoicePayload(frame.FECPayload, codec, p.c2Decoder, p.opusDecoder)
				if len(fecPCM) > 0 {
					if diff > 2 && len(p.LastDecodedPCM) > 0 {
						plcBridge := voice.SynthesizePLCFrame(p.LastDecodedPCM, p.LastAmp, 120*time.Millisecond, 1, len(fecPCM))
						if len(plcBridge) > 0 {
							p.pushPCMInternal(plcBridge)
						}
					}
					p.pushPCMInternal(fecPCM)
					recoveredFEC = fecPCM
					p.fecRecoveredCount++
				}
			}
		}

		if codec != voice.VoiceCodecCodec2_1200 && codec != voice.VoiceCodecCodec2_2400 {
			p.lostCount += int(diff - 1)
		}
	}

	if codec != voice.VoiceCodecCodec2_1200 && codec != voice.VoiceCodecCodec2_2400 {
		p.recvCount++
		if p.recvCount >= 15 {
			if p.lostCount*100/p.recvCount > 15 && p.OnConstrained != nil {
				p.OnConstrained("loss>15%")
			}
			p.lostCount = 0
			p.recvCount = 0
		}
	}

	p.LastSeq = frame.Seq
	p.HasLastSeq = true

	// 4. Decode primary audio payload (Opus, ADPCM or Codec2)
	pcm := voice.DecodeVoicePayload(frame.Primary, codec, p.c2Decoder, p.opusDecoder)
	if len(pcm) == 0 {
		if len(recoveredFEC) > 0 {
			return recoveredFEC
		}
		return nil
	}

	p.pushPCMInternal(pcm)
	if len(recoveredFEC) > 0 {
		out := make([]byte, 0, len(recoveredFEC)+len(pcm))
		out = append(out, recoveredFEC...)
		out = append(out, pcm...)
		return out
	}
	return pcm
}

func (p *SpeakerAudioPipeline) pushPCMInternal(pcm []byte) {
	maxAmp := 0
	for i := 0; i < len(pcm)-1; i += 2 {
		val := int(int16(pcm[i]) | (int16(pcm[i+1]) << 8))
		if val < 0 {
			val = -val
		}
		if val > maxAmp {
			maxAmp = val
		}
	}
	p.LastAmp = maxAmp

	now := p.currentTime()
	var deltaMs int64
	if !p.LastPacketRecvTime.IsZero() {
		deltaMs = now.Sub(p.LastPacketRecvTime).Milliseconds()
	}

	expectedIntervalMs := int64(len(pcm) / 32) // Dynamic packet interval from PCM duration (e.g. 40ms for ADPCM, 120ms for Opus)
	if expectedIntervalMs < 20 {
		expectedIntervalMs = 20
	}
	drainThresholdMs := int64(600) // 600ms conversational pause threshold
	if p.LastPacketRecvTime.IsZero() || (len(p.PlayBuf) == 0 && deltaMs > drainThresholdMs) {
		// Engage pre-buffering cushion at the beginning of a new talkspurt after silence
		p.TalkspurtActive = true
		p.JitterBuffering = true
	} else {
		p.TalkspurtActive = true
		diff := deltaMs - expectedIntervalMs
		if diff < 0 {
			diff = -diff
		}
		diffFloat := float64(diff)
		if diffFloat > p.EstimatedJitterMs {
			p.EstimatedJitterMs = 0.60*p.EstimatedJitterMs + 0.40*diffFloat
		} else {
			p.EstimatedJitterMs = 0.96*p.EstimatedJitterMs + 0.04*diffFloat
		}
		if p.EstimatedJitterMs > 250 {
			p.EstimatedJitterMs = 250
		}
	}
	p.LastPacketRecvTime = now
	p.ConsecutivePLCCount = 0

	// If any unplayed synthetic PLC bytes remain in PlayBuf, discard them cleanly before appending
	// the complete real frame (never chop the beginning off a real speech packet).
	if p.UnplayedPLCBytes > 0 && len(p.PlayBuf) >= p.UnplayedPLCBytes {
		p.PlayBuf = p.PlayBuf[:len(p.PlayBuf)-p.UnplayedPLCBytes]
		p.UnplayedPLCBytes = 0
	} else {
		p.UnplayedPLCBytes = 0
	}
	p.PlayBuf = append(p.PlayBuf, pcm...)
	maxBuf := 64000 // 2.0s headroom for multi-relay public internet jitter (same robust headroom for Clearnet and Tor)
	if len(p.PlayBuf) > maxBuf {
		excess := (len(p.PlayBuf) - maxBuf) &^ 1
		p.PlayBuf = p.PlayBuf[excess:]
	}

	if len(pcm) >= 1280 {
		p.LastDecodedPCM = append(p.LastDecodedPCM[:0], pcm[len(pcm)-1280:]...)
	} else {
		p.LastDecodedPCM = append(p.LastDecodedPCM, pcm...)
		if len(p.LastDecodedPCM) > 1280 {
			p.LastDecodedPCM = p.LastDecodedPCM[len(p.LastDecodedPCM)-1280:]
		}
	}
}

// PopAudio extracts up to maxBytes of 16kHz S16LE PCM, applying pre-buffering cushions,
// natural pitch-period Packet Loss Concealment (PLC), and silence trimming.
func (p *SpeakerAudioPipeline) PopAudio(maxBytes int) []byte {
	if p == nil {
		return nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()

	if maxBytes <= 0 {
		maxBytes = 1280
	}
	maxBytes = maxBytes &^ 1

	maxBuf := 64000 // 2.0s @ 16kHz for multi-relay buffering (same robust headroom for Clearnet and Tor)
	if len(p.PlayBuf) > maxBuf {
		excess := (len(p.PlayBuf) - maxBuf) &^ 1
		p.PlayBuf = p.PlayBuf[excess:]
	}

	targetFill := 3840 // 120ms baseline for low-latency Clearnet
	if p.IsTor {
		targetFill = 15360 // 480ms for Tor
	} else if p.EstimatedJitterMs > 20 {
		// On public relays with network jitter (>20ms), scale cushion to >= 240ms (7680 bytes)
		targetFill = 7680 + int((p.EstimatedJitterMs-20)*32)
		if targetFill > 15360 {
			targetFill = 15360
		}
	}

	now := p.currentTime()
	var timeSinceLastPacket time.Duration
	if !p.LastPacketRecvTime.IsZero() {
		timeSinceLastPacket = now.Sub(p.LastPacketRecvTime)
	}

	// 1. Talkspurt boundary & Pre-buffering management
	drainTimeout := 250 * time.Millisecond // 250ms drain timeout for both Clearnet and Tor

	if p.JitterBuffering {
		if len(p.PlayBuf) >= targetFill {
			// Pre-buffering threshold reached (strictly >= 240ms = 7680 bytes): start playing!
			p.JitterBuffering = false
			p.ConsecutivePLCCount = 0
		} else if len(p.PlayBuf) > 0 && timeSinceLastPacket > drainTimeout {
			// Talkspurt Drain / Anti-trapping:
			// Sender paused or finished a short utterance (e.g. 1 frame = 120ms).
			// If no new packet arrived within drainTimeout, flush/drain buffer so speech is never trapped!
			p.JitterBuffering = false
			p.ConsecutivePLCCount = 0
		} else if len(p.PlayBuf) > 0 && !p.TalkspurtActive {
			// Residual audio from previous talkspurt
			p.JitterBuffering = false
			p.ConsecutivePLCCount = 0
		} else if len(p.PlayBuf) == 0 && timeSinceLastPacket > 300*time.Millisecond {
			// Buffer went dry waiting for late initial packet, release prebuffering lock
			p.JitterBuffering = false
			p.ConsecutivePLCCount = 0
		} else {
			// Actively pre-buffering: return nil (no audio ready)
			return nil
		}
	}

	// 2. Buffer Underrun during active conversation or momentary network jitter:
	// Use native libopus PLC when Opus decoder is active, or smooth extrapolation
	if len(p.PlayBuf) == 0 {
		maxPLC := 2
		minDelayBeforePLC := 220 * time.Millisecond // Wait nearly 2 frame intervals before synthesizing PLC so 2nd-relay backup frames arrive cleanly
		maxWindow := 500 * time.Millisecond
		if p.TalkspurtActive && timeSinceLastPacket >= minDelayBeforePLC && timeSinceLastPacket < maxWindow && p.ConsecutivePLCCount < maxPLC {
			if p.opusDecoder != nil {
				// Always decode a full 120ms frame (1920 samples) so native SILK LPC predictor history remains aligned
				plc, err := p.opusDecoder.DecodePLC(1920)
				if err == nil && len(plc) > 0 {
					p.ConsecutivePLCCount++
					if len(plc) >= 1280 {
						p.LastDecodedPCM = append(p.LastDecodedPCM[:0], plc[len(plc)-1280:]...)
					} else {
						p.LastDecodedPCM = append(p.LastDecodedPCM, plc...)
						if len(p.LastDecodedPCM) > 1280 {
							p.LastDecodedPCM = p.LastDecodedPCM[len(p.LastDecodedPCM)-1280:]
						}
					}
					p.PlayBuf = append(p.PlayBuf, plc...)
					p.UnplayedPLCBytes += len(plc)
				}
			} else {
				plc := voice.SynthesizePLCFrame(p.LastDecodedPCM, p.LastAmp, timeSinceLastPacket, p.ConsecutivePLCCount, maxBytes)
				if len(plc) > 0 {
					p.ConsecutivePLCCount++
					if len(plc) >= 1280 {
						p.LastDecodedPCM = append(p.LastDecodedPCM[:0], plc[len(plc)-1280:]...)
					} else {
						p.LastDecodedPCM = append(p.LastDecodedPCM, plc...)
						if len(p.LastDecodedPCM) > 1280 {
							p.LastDecodedPCM = p.LastDecodedPCM[len(p.LastDecodedPCM)-1280:]
						}
					}
					return plc
				}
			}
		}
		if len(p.PlayBuf) == 0 {
			if timeSinceLastPacket >= maxWindow {
				p.ConsecutivePLCCount = 0
				p.TalkspurtActive = false
			}
			return nil
		}
	}

	// 3. Dynamic Catch-Up / Latency Reduction via silence trimming
	// Trim only when backlog is truly excessive (>19200 bytes = 600ms) and during conversational silence pauses
	trimThreshold := 19200
	if len(p.PlayBuf) > trimThreshold && (!p.TalkspurtActive || timeSinceLastPacket > 160*time.Millisecond) {
		excess := len(p.PlayBuf) - targetFill
		p.PlayBuf = voice.TrimSilenceFromBuffer(p.PlayBuf, excess)
	}

	// 4. Pop up to maxBytes
	popLen := maxBytes
	if popLen > len(p.PlayBuf) {
		popLen = len(p.PlayBuf)
	}
	popLen = popLen &^ 1
	if popLen <= 0 {
		return nil
	}

	chunk := make([]byte, popLen)
	copy(chunk, p.PlayBuf[:popLen])
	p.PlayBuf = p.PlayBuf[popLen:]
	if p.UnplayedPLCBytes > 0 {
		p.UnplayedPLCBytes -= popLen
		if p.UnplayedPLCBytes < 0 {
			p.UnplayedPLCBytes = 0
		}
	}
	if len(chunk) >= 1280 {
		p.LastDecodedPCM = append(p.LastDecodedPCM[:0], chunk[len(chunk)-1280:]...)
	} else {
		p.LastDecodedPCM = append(p.LastDecodedPCM, chunk...)
		if len(p.LastDecodedPCM) > 1280 {
			p.LastDecodedPCM = p.LastDecodedPCM[len(p.LastDecodedPCM)-1280:]
		}
	}
	p.declickAudio(chunk)
	return chunk
}

// declickAudio performs a short 8-sample (0.5ms) boundary blend ONLY at the start of a popped chunk
// when there is an extreme full-scale discontinuity (>24000 delta) against the previous chunk's last sample.
// It never modifies intra-chunk samples so normal high-frequency speech formants and sibilants remain pristine.
func (p *SpeakerAudioPipeline) declickAudio(chunk []byte) {
	if len(chunk) < 4 {
		return
	}
	numSamples := len(chunk) / 2
	rampLen := 8 // 0.5ms @ 16kHz

	if p.hasLastPopSample {
		firstSample := int16(chunk[0]) | (int16(chunk[1]) << 8)
		diff := int(firstSample) - int(p.lastPopSample)
		if diff > 24000 || diff < -24000 {
			steps := rampLen
			if steps > numSamples {
				steps = numSamples
			}
			startVal := float64(p.lastPopSample)
			targetVal := float64(int16(chunk[(steps-1)*2]) | (int16(chunk[(steps-1)*2+1]) << 8))
			for i := 0; i < steps; i++ {
				alpha := float64(i+1) / float64(steps)
				val := int16(startVal + alpha*(targetVal-startVal))
				chunk[i*2] = byte(val & 0xFF)
				chunk[i*2+1] = byte((val >> 8) & 0xFF)
			}
		}
	}

	p.lastPopSample = int16(chunk[(numSamples-1)*2]) | (int16(chunk[(numSamples-1)*2+1]) << 8)
	p.hasLastPopSample = true
}

// ProcessIncomingFrame decrypts, deduplicates, and decodes an incoming voice packet.
func (s *GroupVoiceSession) ProcessIncomingFrame(remoteSpeakerID string, remoteNick string, remotePubKey string, encryptedPayload []byte) ([]byte, error) {
	return s.ProcessIncomingFrameWithNet(remoteSpeakerID, remoteNick, remotePubKey, "", encryptedPayload)
}

// ProcessIncomingFrameWithNet decrypts, deduplicates, and decodes an incoming voice packet with network type hint.
func (s *GroupVoiceSession) ProcessIncomingFrameWithNet(remoteSpeakerID string, remoteNick string, remotePubKey string, netType string, encryptedPayload []byte) ([]byte, error) {
	s.mu.RLock()
	connected := s.IsConnected
	mySpeakerID := s.SpeakerID
	voiceKey := s.VoiceKey
	s.mu.RUnlock()

	if !connected {
		return nil, nil
	}

	// Strict Echo Suppression: Never play back own packets!
	if remoteSpeakerID != "" && remoteSpeakerID == mySpeakerID {
		return nil, nil
	}
	if remotePubKey != "" && s.PubKey != "" && strings.EqualFold(remotePubKey, s.PubKey) {
		return nil, nil
	}
	if remoteSpeakerID == "" {
		if remotePubKey != "" {
			remoteSpeakerID = remotePubKey
		} else {
			remoteSpeakerID = "spk_" + hex.EncodeToString(voiceKey[:4])
		}
	}

	// 1. Decrypt packet
	decrypted, err := DecryptGroupPayload(voiceKey, encryptedPayload)
	if err != nil {
		return nil, err
	}

	// 2. Unpack VoIP frame
	frame, ok := voice.UnpackVoiceFrame(decrypted)
	if !ok || frame == nil {
		return nil, errors.New("invalid voice frame format")
	}

	// 3. Find or register speaker with dedicated jitter pipeline
	s.mu.Lock()
	spk, exists := s.Speakers[remoteSpeakerID]
	if !exists {
		pipe := NewSpeakerAudioPipeline(remoteSpeakerID)
		pipe.OnConstrained = func(reason string) {
			go func() {
				s.mu.RLock()
				isForced := s.ForcedCodec || s.InitialForcedCodec
				s.mu.RUnlock()
				if isForced {
					return // No probing or switching when already locked in Codec2
				}
				s.SetConstrained(reason)
				if s.OnConstrained != nil {
					s.OnConstrained(reason)
				}
			}()
		}
		spk = &VoiceSpeaker{
			SpeakerID: remoteSpeakerID,
			Nick:      remoteNick,
			PubKey:    remotePubKey,
			Pipeline:  pipe,
		}
		s.Speakers[remoteSpeakerID] = spk
	} else {
		if remoteNick != "" && (spk.Nick == "" || (remoteNick != "Member" && spk.Nick != remoteNick)) {
			spk.Nick = remoteNick
		}
		if remotePubKey != "" && spk.PubKey == "" {
			spk.PubKey = remotePubKey
		}
	}

	if spk != nil {
		if spk.Pipeline == nil {
			pipe := NewSpeakerAudioPipeline(remoteSpeakerID)
			pipe.OnConstrained = func(reason string) {
				go func() {
					s.mu.RLock()
					isForced := s.ForcedCodec || s.InitialForcedCodec
					s.mu.RUnlock()
					if isForced {
						return // No probing or switching when already locked in Codec2
					}
					s.SetConstrained(reason)
					if s.OnConstrained != nil {
						s.OnConstrained(reason)
					}
				}()
			}
			spk.Pipeline = pipe
		}
		if netType == "tor" || s.IsTor || s.ForcedCodec {
			spk.Pipeline.IsTor = true
		}
		spk.LastActive = time.Now()
	}

	pipe := spk.Pipeline
	s.mu.Unlock()

	// 4. Feed frame to speaker pipeline for deduplication, FEC recovery, and jitter buffering
	// (Executed outside s.mu lock so decoding does not block other threads!)
	pcm := pipe.PushFrame(frame)
	codec := frame.Codec()

	s.mu.Lock()
	codecChanged := false
	if codec == voice.VoiceCodecOpus {
		if spk.CodecMode != "opus" || s.IncomingCodec != "opus" {
			codecChanged = true
		}
		spk.CodecMode = "opus"
		s.IncomingCodec = "opus"
		s.LastIncomingCodecTime = time.Now()
	} else if codec == voice.VoiceCodecCodec2_1200 || codec == voice.VoiceCodecCodec2_2400 {
		if spk.CodecMode != "codec2" || s.IncomingCodec != "codec2" {
			codecChanged = true
		}
		spk.CodecMode = "codec2"
		s.IncomingCodec = "codec2"
		s.LastIncomingCodecTime = time.Now()
	} else if codec == voice.VoiceCodecADPCM {
		if spk.CodecMode != "adpcm" || s.IncomingCodec != "adpcm" {
			codecChanged = true
		}
		spk.CodecMode = "adpcm"
		s.IncomingCodec = "adpcm"
		s.LastIncomingCodecTime = time.Now()
	} else if codec == voice.VoiceCodecPCM16 {
		if spk.CodecMode != "pcm" || s.IncomingCodec != "pcm" {
			codecChanged = true
		}
		spk.CodecMode = "pcm"
		s.IncomingCodec = "pcm"
		s.LastIncomingCodecTime = time.Now()
	}

	if len(pcm) > 0 {
		level := computeRMSLevel(pcm)
		spk.AudioLevel = level
		if level > 0.04 {
			spk.IsSpeaking = true
			spk.LastSpeaking = time.Now()
		}
	}
	s.mu.Unlock()

	if codecChanged {
		s.notifyState()
	}
	return pcm, nil
}

// GetFECRecoveredCount returns the sum of all packets recovered via FEC across all speakers.
func (s *GroupVoiceSession) GetFECRecoveredCount() int {
	if s == nil {
		return 0
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	total := 0
	for _, spk := range s.Speakers {
		if spk.Pipeline != nil {
			total += spk.Pipeline.GetFECRecoveredCount()
		}
	}
	return total
}

// PopPlaybackPCM retrieves mixed, jitter-buffered 16kHz S16LE PCM frames for audio output.
// It combines active speakers with saturation protection and updates speaker visualizer levels.
func (s *GroupVoiceSession) PopPlaybackPCM(maxBytes int) []byte {
	if s == nil {
		return nil
	}
	s.mu.RLock()
	if !s.IsConnected {
		s.mu.RUnlock()
		return nil
	}
	spkList := make([]*VoiceSpeaker, 0, len(s.Speakers))
	for _, spk := range s.Speakers {
		spkList = append(spkList, spk)
	}
	s.mu.RUnlock()

	var activeChunks [][]byte
	var activeKeys []string
	for _, spk := range spkList {
		if spk.Pipeline == nil {
			continue
		}
		chunk := spk.Pipeline.PopAudio(maxBytes)
		if len(chunk) > 0 {
			level := computeRMSLevel(chunk)
			spk.AudioLevel = level
			if level > 0.04 {
				spk.IsSpeaking = true
				spk.LastSpeaking = time.Now()
			}
			spk.LastActive = time.Now()
			activeChunks = append(activeChunks, chunk)
			activeKeys = append(activeKeys, spk.SpeakerID)
		}
	}

	if len(activeChunks) == 0 {
		return nil
	}

	s.mixMu.Lock()
	defer s.mixMu.Unlock()
	if s.mixPrevGain == nil {
		s.mixPrevGain = make(map[string]float64)
	}
	// Forget gains of speakers that are silent in this block (they re-enter at their target gain)
	activeSet := make(map[string]bool, len(activeKeys))
	for _, k := range activeKeys {
		activeSet[k] = true
	}
	for k := range s.mixPrevGain {
		if !activeSet[k] {
			delete(s.mixPrevGain, k)
		}
	}

	var outputPCM []byte
	if prev, ok := s.mixPrevGain[activeKeys[0]]; len(activeChunks) == 1 && (!ok || prev == 1.0) {
		// Single speaker at unity gain: bit-exact passthrough
		outputPCM = activeChunks[0]
		s.mixPrevGain[activeKeys[0]] = 1.0
	} else {
		maxLen := 0
		for _, c := range activeChunks {
			if len(c) > maxLen {
				maxLen = len(c)
			}
		}
		maxLen = maxLen &^ 1
		outputPCM = make([]byte, maxLen)
		numSamples := maxLen / 2

		// Compute RMS energy of each active speaker chunk to determine mixing weights
		nChunks := len(activeChunks)
		rms := make([]float64, nChunks)
		for k, c := range activeChunks {
			var sumSq float64
			samples := len(c) / 2
			for i := 0; i < samples; i++ {
				val := float64(int16(c[i*2]) | (int16(c[i*2+1]) << 8))
				sumSq += val * val
			}
			if samples > 0 {
				rms[k] = math.Sqrt(sumSq / float64(samples))
			}
		}

		// Calculate Equal-Power target weights with dynamic ducking
		weights := make([]float64, nChunks)
		if nChunks == 1 {
			weights[0] = 1.0
		} else if nChunks == 2 {
			r0, r1 := rms[0], rms[1]
			if r0 > 3.0*r1 && r0 > 800 {
				// Speaker 0 strongly dominates
				weights[0] = 0.85
				weights[1] = 0.50
			} else if r1 > 3.0*r0 && r1 > 800 {
				// Speaker 1 strongly dominates
				weights[0] = 0.50
				weights[1] = 0.85
			} else {
				// True equal-power 1/sqrt(2) = 0.7071 without flutter/pumping
				weights[0] = 0.7071
				weights[1] = 0.7071
			}
		} else {
			// N-speaker equal power distribution
			eqWeight := 1.0 / math.Sqrt(float64(nChunks))
			for k := 0; k < nChunks; k++ {
				weights[k] = eqWeight
			}
		}

		// Gain ramp: interpolate from the gain used at the end of the previous block to the new target,
		// so speaker join/leave and ducking flips never produce a step discontinuity (audible click).
		startW := make([]float64, nChunks)
		for k := range activeChunks {
			if prev, ok := s.mixPrevGain[activeKeys[k]]; ok {
				startW[k] = prev
			} else {
				startW[k] = weights[k]
			}
			s.mixPrevGain[activeKeys[k]] = weights[k]
		}

		for i := 0; i < numSamples; i++ {
			t := float64(i+1) / float64(numSamples)
			var sum float64
			for k, c := range activeChunks {
				if i*2+1 < len(c) {
					sample := float64(int16(c[i*2]) | (int16(c[i*2+1]) << 8))
					w := startW[k] + (weights[k]-startW[k])*t
					sum += sample * w
				}
			}

			// Clean, linear reproduction: soft knee limiter only for rare extreme transients > 30000
			if sum > 30000.0 {
				sum = 30000.0 + (sum-30000.0)*0.25
				if sum > 32767.0 {
					sum = 32767.0
				}
			} else if sum < -30000.0 {
				sum = -30000.0 + (sum+30000.0)*0.25
				if sum < -32768.0 {
					sum = -32768.0
				}
			}
			sOut := int16(sum)
			outputPCM[i*2] = byte(sOut & 0xFF)
			outputPCM[i*2+1] = byte((sOut >> 8) & 0xFF)
		}
	}

	if len(outputPCM) > 0 {
		s.mu.Lock()
		s.ActivePlaybackUntil = time.Now().Add(250 * time.Millisecond)
		s.mu.Unlock()
	}

	if s.OnAudioChunk != nil {
		s.OnAudioChunk(outputPCM)
	}

	return outputPCM
}

// PruneInactiveSpeakers removes speakers that haven't sent audio for over 5 seconds.
func (s *GroupVoiceSession) PruneInactiveSpeakers() {
	s.mu.Lock()
	defer s.mu.Unlock()

	now := time.Now()
	changed := false
	for id, spk := range s.Speakers {
		if now.Sub(spk.LastActive) > 5*time.Second {
			delete(s.Speakers, id)
			changed = true
		} else if now.Sub(spk.LastActive) > 800*time.Millisecond {
			if spk.IsSpeaking {
				spk.IsSpeaking = false
				spk.AudioLevel = 0
				changed = true
			}
		}
	}
	if changed {
		s.notifyStateLocked()
	}
}

// GetState returns the current UI state snapshot.
func (s *GroupVoiceSession) GetState() VoiceRoomState {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.getStateLocked()
}

func (s *GroupVoiceSession) getStateLocked() VoiceRoomState {
	now := time.Now()
	var activeNames []string

	isLocalSpeaking := !s.IsMuted && now.Before(s.localSpeakingUntil)
	if isLocalSpeaking {
		myNick := s.Nick
		if myNick == "" {
			if len(s.PubKey) >= 8 {
				myNick = s.PubKey[:8]
			} else {
				myNick = "You"
			}
		}
		activeNames = append(activeNames, myNick)
	}

	spkList := make([]*VoiceSpeaker, 0, len(s.Speakers)+1)

	// Always include local participant in room members list
	localNick := s.Nick
	if localNick == "" {
		if len(s.PubKey) >= 8 {
			localNick = s.PubKey[:8]
		} else {
			localNick = "You"
		}
	}
	localCodec := s.currentTxCodecLocked()
	spkList = append(spkList, &VoiceSpeaker{
		SpeakerID:  s.SpeakerID,
		Nick:       localNick + " (You)",
		PubKey:     s.PubKey,
		IsSpeaking: isLocalSpeaking,
		IsMuted:    s.IsMuted,
		CodecMode:  localCodec,
	})

	for _, spk := range s.Speakers {
		isSpk := now.Sub(spk.LastSpeaking) < 800*time.Millisecond
		spk.IsSpeaking = isSpk
		spkNick := spk.Nick
		if spkNick == "" || spkNick == "Member" {
			if len(spk.PubKey) >= 8 {
				spkNick = spk.PubKey[:8]
			} else {
				spkNick = "Member"
			}
		}
		spkList = append(spkList, &VoiceSpeaker{
			SpeakerID:  spk.SpeakerID,
			Nick:       spkNick,
			PubKey:     spk.PubKey,
			AudioLevel: spk.AudioLevel,
			IsSpeaking: isSpk,
			IsMuted:    spk.IsMuted,
			CodecMode:  spk.CodecMode,
		})
	}

	// Disambiguate duplicate nicknames in room participants list
	nickCounts := make(map[string]int)
	for _, spk := range spkList {
		base := spk.Nick
		if idx := strings.Index(base, " ("); idx != -1 {
			base = base[:idx]
		}
		nickCounts[strings.ToLower(strings.TrimSpace(base))]++
	}

	for _, spk := range spkList {
		base := spk.Nick
		if idx := strings.Index(base, " ("); idx != -1 {
			base = base[:idx]
		}
		base = strings.TrimSpace(base)
		if nickCounts[strings.ToLower(base)] > 1 && len(spk.PubKey) >= 6 && !strings.Contains(spk.Nick, "(") {
			spk.Nick = fmt.Sprintf("%s (%s)", base, spk.PubKey[:6])
		}
		if spk.IsSpeaking {
			activeNames = append(activeNames, spk.Nick)
		}
	}

	activeSpeakerStr := strings.Join(activeNames, ", ")

	codecMode := s.currentTxCodecLocked()
	isConstrained := false
	if s.ForcedCodec || s.InitialForcedCodec {
		codecMode = "codec2"
	} else if s.DynamicCodec == "codec2" && time.Now().Before(s.ConstrainedUntil) {
		codecMode = "codec2"
		isConstrained = true
	} else if s.IncomingCodec == "codec2" {
		codecMode = "codec2"
	}

	rxCodec := s.IncomingCodec
	txCodec := s.currentTxCodecLocked()

	return VoiceRoomState{
		GroupID:            s.GroupID,
		GroupTitle:         s.GroupTitle,
		IsConnected:        s.IsConnected,
		IsMuted:            s.IsMuted,
		PTTMode:            s.PTTMode,
		IsPTT:              s.IsPTT,
		SpeakerCount:       len(spkList),
		Speakers:           spkList,
		ActiveSpeaker:      activeSpeakerStr,
		PrimaryRelay:       s.PrimaryRelay,
		BackupRelay:        s.BackupRelay,
		IsHost:             s.IsHost,
		CodecMode:          codecMode,
		ForcedCodec:        s.ForcedCodec,
		InitialForcedCodec: s.InitialForcedCodec,
		IsConstrained:      isConstrained,
		RxCodec:            rxCodec,
		TxCodec:            txCodec,
		ScramblerMode:      s.ScramblerMode,
		IsPQC:              s.IsPQC,
	}
}

func (s *GroupVoiceSession) activeSpeakerLoop() {
	ticker := time.NewTicker(200 * time.Millisecond)
	defer ticker.Stop()

	for {
		select {
		case <-s.closeChan:
			return
		case <-ticker.C:
			s.mu.Lock()
			if !s.IsConnected {
				s.mu.Unlock()
				return
			}
			now := time.Now()
			changed := false
			for id, spk := range s.Speakers {
				if now.Sub(spk.LastActive) > 5*time.Second {
					delete(s.Speakers, id)
					changed = true
				}
			}
			st := s.getStateLocked()
			if changed || st.ActiveSpeaker != s.lastActiveSpeaker || st.CodecMode != s.lastCodecMode {
				s.lastActiveSpeaker = st.ActiveSpeaker
				s.lastCodecMode = st.CodecMode
				s.mu.Unlock()
				if s.OnStateChange != nil {
					s.OnStateChange(st)
				}
			} else {
				s.mu.Unlock()
			}
		}
	}
}

func (s *GroupVoiceSession) notifyState() {
	s.mu.RLock()
	st := s.getStateLocked()
	s.mu.RUnlock()
	if s.OnStateChange != nil {
		s.OnStateChange(st)
	}
}

func (s *GroupVoiceSession) notifyStateLocked() {
	st := s.getStateLocked()
	if s.OnStateChange != nil {
		go s.OnStateChange(st)
	}
}

func computeRMSLevel(pcm []byte) float32 {
	if len(pcm) < 2 {
		return 0
	}
	var sumSquares float64
	numSamples := len(pcm) / 2
	for i := 0; i < numSamples; i++ {
		s := int16(pcm[i*2]) | (int16(pcm[i*2+1]) << 8)
		norm := float64(s) / 32768.0
		sumSquares += norm * norm
	}
	rms := math.Sqrt(sumSquares / float64(numSamples))
	// Logarithmic scale normalization
	lvl := float32(rms * 4.0)
	if lvl > 1.0 {
		lvl = 1.0
	}
	return lvl
}

func computePeakAmplitude(pcm []byte) int {
	maxAmp := 0
	for i := 0; i < len(pcm)-1; i += 2 {
		val := int(int16(pcm[i]) | (int16(pcm[i+1]) << 8))
		if val < 0 {
			val = -val
		}
		if val > maxAmp {
			maxAmp = val
		}
	}
	return maxAmp
}
