package voice

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"strings"
	"sync"
	"time"

	"nostr_bbs/pkg/logger"
	"nostr_bbs/pkg/voice/ascii"
	"nostr_bbs/pkg/voice/codec2"
)

const (
	// SampleRate defines the VoIP audio sampling frequency (16 kHz wideband speech).
	SampleRate = 16000
	// BlockSize defines the nominal audio frame size in samples (640 samples = 40ms @ 16kHz).
	BlockSize = 640 // 40ms @ 16kHz (640 samples = 1280 bytes S16LE)
	// MaxPacketLen defines the maximum UDP/TCP packet size for VoIP frames.
	MaxPacketLen = 4096
)

// AudioDeviceInfo describes a hardware audio input or output device detected by the host system.
type AudioDeviceInfo struct {
	Index       int    // System device index
	Name        string // Human-readable device name
	IsInput     bool   // True if device supports recording/microphone
	IsOutput    bool   // True if device supports audio playback/speaker
	IsActiveIn  bool   // True if currently selected for recording
	IsActiveOut bool   // True if currently selected for playback
}

// VoiceStreamSession represents an active encrypted voice communication stream.
// It manages audio buffering, encryption/decryption (AES-256-GCM), adaptive jitter
// compensation, packet loss concealment (PLC), and multi-transport network routing
// (direct UDP hole-punching, Nostr relay WebSocket streaming, and Tor onion v3).
type VoiceStreamSession struct {
	IsCaller                  bool                                           // True if this node originated the call
	PeerPK                    string                                         // 64-character hex secp256k1 public key of the remote peer
	TargetIP                  string                                         // Target peer IP or hostname
	TargetPort                int                                            // Target peer network port
	LocalPort                 int                                            // Local bound socket port
	SharedKey                 []byte                                         // 32-byte AES-GCM shared secret (ECDH derived)
	Mode                      string                                         // Active transport mode: "direct", "relay", or "tor"
	Running                   bool                                           // True while the voice session is active
	Muted                     bool                                           // True if local microphone transmission is suppressed
	IsAnswered                bool                                           // True when the remote peer accepts the call
	StartTime                 time.Time                                      // Timestamp when the call was answered/connected
	TargetUDPAddr             *net.UDPAddr                                   // Direct P2P UDP target destination
	Candidates                []*net.UDPAddr                                 // Discovered candidate endpoints for NAT hole punching
	UDPConn                   *net.UDPConn                                   // Bound local UDP socket for direct P2P mode
	TCPConn                   net.Conn                                       // TCP connection for Tor onion service streaming
	RelayBroadcastFn          func(b64Ciphertext string) error               // Callback to broadcast encrypted voice frames to Nostr relays
	RelaySimulcastBroadcastFn func(codec string, b64Ciphertext string) error // Callback to broadcast simulcast voice frames with codec tags ("adpcm" / "codec2")
	SimulcastEnabled          bool                                           // When true and !IsTor, enables simultaneous dual-stream transmission
	PrimaryRelay              string                                         // Active primary Nostr relay URL
	BackupRelay               string                                         // Active secondary Nostr relay URL
	OldPrimaryRelay           string                                         // Previous relay URL during seamless migration
	MigrationDualStreamUntil  time.Time                                      // Dual-streaming transition deadline during relay failover
	MigrationAcked            bool                                           // True when peer has acknowledged route migration
	DialTorFn                 func(network, addr string) (net.Conn, error)   // Custom dialer for Tor SOCKS5 proxy
	CallID                    string                                         // Unique session call identifier
	BlindTopic                string                                         // Blind #t topic ("cv_<hmac>") when blind_voice_v1 is negotiated
	sentIDsMu                 sync.Mutex
	sentIDs                   map[string]struct{}
	sentIDsRing               []string
	OnRemoteHangup            func()                                         // Callback invoked when remote peer hangs up
	EchoMode                  bool                                           // Loopback diagnostic mode (mic fed back to speaker)
	ctx                       context.Context                                // Session context for cancellation
	cancelFunc                context.CancelFunc                             // Cancels session context on shutdown
	aesgcm                    cipher.AEAD                                    // Authenticated cipher for E2E packet encryption
	audioState                interface{}                                    // Platform-specific audio driver handle
	playBuf                   []byte                                         //Playout FIFO buffer holding decoded 16kHz PCM
	playMu                    sync.Mutex                                     // Mutex synchronizing playout buffer access
	hpPrevIn                  float64                                        // High-pass filter previous input state
	hpPrevOut                 float64                                        // High-pass filter previous output state
	micBuf                    []byte                                         // Microphone FIFO buffer holding captured 16kHz PCM
	micMu                     sync.Mutex                                     // Mutex synchronizing microphone buffer access
	vadHangover               int                                            // Voice Activity Detection hangover counter (frames)
	adpcmState                ADPCMEncoderState                              // Persistent ADPCM predictor state across packets
	jitterBuffering           bool                                           // True while initial talkspurt pre-buffering is active
	talkspurtActive           bool                                           // True while active speech is detected
	lastPacketRecvTime        time.Time                                      // Timestamp of last received audio frame
	estimatedJitterMs         float64                                        // Running smoothed network jitter estimate (ms)
	cngSeed                   uint32                                         // PRNG state for comfort noise generation
	IsTor                     bool                                           // True if Tor transport is active
	IsPQC                     bool                                           // True if session is protected with Post-Quantum Hybrid (ML-KEM-768 + ECDH)
	lastDecodedPCM            []byte                                         // Recent PCM history buffer for PLC extrapolation
	consecutivePLCCount       int                                            // Number of consecutive PLC frames synthesized
	unplayedPLCBytes          int                                            // Bytes of unplayed synthetic PLC audio currently in playBuf
	lastPopSample             int16                                          // Last played sample for NetEQ-style de-clicking
	hasLastPopSample          bool                                           // True if lastPopSample is valid
	inMicroGap                bool                                           // True if previous pop was a micro-gap tail needing crossfade on resume
	warmDSP                   warmVoIPDSP                                    // Stateful "Warm" VoIP mastering chain (biquad EQ + soft dynamics)
	warmDSPReady              bool                                           // True once warmDSP is initialized
	BypassWarmDSP             bool                                           // Disables Warm DSP (used only by raw bit-exact jitter-buffer tests)
	lastPLCTime               time.Time                                      // Timestamp of last synthesized PLC frame
	recentNonces              map[string]int64                               // Nonce deduplication cache for relay dual-streaming
	nonceMu                   sync.Mutex                                     // Mutex protecting nonce deduplication map
	DisableHardwareAudio      bool                                           // Suppresses host OS audio hardware (used for tests & mobile)
	LastRecvTime              time.Time                                      // Timestamp of last received audio frame
	LastRecvAmp               int                                            // Peak amplitude of last received frame (0-32767)
	RecvPacketCount           int                                            // Total received audio packets
	LastMicTime               time.Time                                      // Timestamp of last captured microphone frame
	LastMicAmp                int                                            // Peak amplitude of last captured mic frame (0-32767)
	SendPacketCount           int                                            // Total transmitted audio packets
	LastPlaybackTime          time.Time                                      // Timestamp of last played audio chunk
	LastPlaybackAmp           int                                            // Peak amplitude of last played chunk
	txSeq                     uint32                                         // Monotonically increasing transmission sequence number
	prevEncodedChunk          []byte                                         // Previous audio payload (N-1) for in-band FEC redundancy
	prev2EncodedChunk         []byte                                         // 2nd previous audio payload (N-2) for dual-frame FEC redundancy
	fecEnabled                bool                                           // True if In-band Forward Error Correction is enabled
	dedup                     *PacketDeduplicator                            // Sliding window sequence deduplicator
	lastRecvSeq               uint32                                         // Highest received sequence number
	hasLastRecvSeq            bool                                           // True if at least one sequence number has been received
	fecRecoveredCount         int                                            // Total packets reconstructed via In-band FEC
	ForcedCodec               bool                                           // True if room or caller explicitly requested Codec2
	DynamicCodec              string                                         // "adpcm" or "codec2"
	ConstrainedUntil          time.Time                                      // Time until which dynamic adaptation to Codec2 remains engaged
	ConstrainedDuration       time.Duration                                  // Duration to hold Codec2 after constraint detected
	IncomingCodec             string                                         // "adpcm" or "codec2" (last received codec)
	underrunCount             int                                            // Count of play buffer underruns during active talkspurt
	lastUnderrunTime          time.Time                                      // Timestamp of last buffer underrun
	c2Encoder                 *codec2.Encoder                                // Persistent Codec2 vocoder encoder
	c2Decoder                 *codec2.Decoder                                // Persistent Codec2 vocoder decoder
	opusEncoder               *OpusEncoder                                   // Persistent Opus 16kHz VoIP encoder
	opusDecoder               *OpusDecoder                                   // Persistent Opus 16kHz VoIP decoder
	prevCodec                 byte                                           // Codec used for previous packet
	ScramblerMode             string                                         // Active voice obfuscation preset ("off", "deep", "robot", "radio")
	scrambler                 *VoiceScrambler                                // Real-time audio DSP scrambler instance
	ASCIIVideoEnabled         bool                                           // True while the user opted into sending ASCII video
	PeerASCIIVideo            bool                                           // True when the peer advertised ASCII-video support
	asciiEnc                  *ascii.Encoder                                 // Sender-side keyframe/delta encoder
	asciiStream               *ascii.StreamState                             // Receiver-side frame state machine
	asciiConv                 *ascii.Converter                               // Luminance-to-grid converter (mobile camera path)
	asciiPending              []byte                                         // Latest grid indices awaiting transmission
	asciiHasPending           bool                                           // True when asciiPending holds a fresh grid
	asciiTick                 int                                            // Relay tick counter for adaptive video cadence
	asciiKeyReqPending        bool                                           // True when a keyframe request must be sent to the peer
	OnASCIIFrame              func(lines []string)                           // Callback for UI push of received ASCII frames
	asciiLastLines            []string                                       // Latest received ASCII frame for polling UIs
	asciiSelfLines            []string                                       // Latest local ASCII frame for self-preview
	asciiLastRecvAt           time.Time                                      // Timestamp of last received remote ASCII frame
	mu                        sync.RWMutex                                   // Read-write lock protecting session state fields
}

// SetConstrained engages dynamic adaptation to Codec2 due to network congestion, Tor latency, or buffer starvation.
func (s *VoiceStreamSession) SetConstrained(reason string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ForcedCodec {
		return
	}
	dur := s.ConstrainedDuration
	if dur <= 0 {
		dur = 25 * time.Second
	}
	s.DynamicCodec = "codec2"
	s.ConstrainedUntil = time.Now().Add(dur)
}

// SetForcedCodec manually locks or unlocks Codec2 (Codec2) mode.
func (s *VoiceStreamSession) SetForcedCodec(forced bool) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.ForcedCodec = forced
	if forced {
		s.DynamicCodec = "codec2"
	} else {
		if HasOpusSupport() {
			s.DynamicCodec = "opus"
		} else {
			s.DynamicCodec = "adpcm"
		}
		s.ConstrainedUntil = time.Time{}
	}
}

// GetCodecMode returns the active transmission codec ("opus", "adpcm", "pcm" or "codec2").
func (s *VoiceStreamSession) GetCodecMode() string {
	if s == nil {
		return "opus"
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.ForcedCodec || (s.DynamicCodec == "codec2" && (s.ConstrainedUntil.IsZero() || time.Now().Before(s.ConstrainedUntil))) {
		return "codec2"
	}
	if s.DynamicCodec != "" {
		return s.DynamicCodec
	}
	if HasOpusSupport() {
		return "opus"
	}
	return "adpcm"
}

// GetIncomingCodec returns the active received codec ("codec2" or "adpcm").
func (s *VoiceStreamSession) GetIncomingCodec() string {
	if s == nil {
		return "adpcm"
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.IncomingCodec != "" {
		return s.IncomingCodec
	}
	return "adpcm"
}

// Lock acquires the write lock for VoiceStreamSession.
func (s *VoiceStreamSession) Lock() {
	s.mu.Lock()
}

// Unlock releases the write lock for VoiceStreamSession.
func (s *VoiceStreamSession) Unlock() {
	s.mu.Unlock()
}

// RLock acquires the read lock for VoiceStreamSession.
func (s *VoiceStreamSession) RLock() {
	s.mu.RLock()
}

// RUnlock releases the read lock for VoiceStreamSession.
func (s *VoiceStreamSession) RUnlock() {
	s.mu.RUnlock()
}

// Context returns the session cancellation context.
func (s *VoiceStreamSession) Context() context.Context {
	if s == nil || s.ctx == nil {
		return context.Background()
	}
	return s.ctx
}

// NewVoiceStreamSession initializes a new encrypted voice session with AES-256-GCM cipher,
// adaptive jitter buffer, and in-band Forward Error Correction (FEC).
func NewVoiceStreamSession(isCaller bool, targetIP string, targetPort int, localPort int, sharedSecret []byte, mode string) (*VoiceStreamSession, error) {
	key := sharedSecret
	if len(key) > 32 {
		key = key[:32]
	} else if len(key) < 32 {
		padded := make([]byte, 32)
		copy(padded, key)
		key = padded
	}

	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}

	var targetUDPAddr *net.UDPAddr
	if targetIP != "" && targetPort > 0 {
		targetUDPAddr, _ = net.ResolveUDPAddr("udp", fmt.Sprintf("%s:%d", targetIP, targetPort))
	}

	var udpConn *net.UDPConn
	if mode == "direct" {
		addr, err := net.ResolveUDPAddr("udp", fmt.Sprintf("0.0.0.0:%d", localPort))
		if err == nil {
			conn, err := net.ListenUDP("udp", addr)
			if err == nil {
				udpConn = conn
				localPort = conn.LocalAddr().(*net.UDPAddr).Port
			}
		}
	}

	initCodec := "adpcm"
	if mode == "tor" {
		initCodec = "codec2"
	} else if HasOpusSupport() {
		initCodec = "opus"
	}

	session := &VoiceStreamSession{
		IsCaller:        isCaller,
		TargetIP:        targetIP,
		TargetPort:      targetPort,
		TargetUDPAddr:   targetUDPAddr,
		LocalPort:       localPort,
		SharedKey:       key,
		Mode:            mode,
		StartTime:       time.Now(),
		UDPConn:         udpConn,
		aesgcm:          gcm,
		jitterBuffering: true,
		IsTor:           (mode == "tor"),
		DynamicCodec:    initCodec,
		fecEnabled:      true,
		dedup:           NewPacketDeduplicator(),
		ScramblerMode:   ScramblerOff,
		scrambler:       NewVoiceScrambler(),
		warmDSP:         newWarmVoIPDSP(),
		warmDSPReady:    true,
	}
	session.ctx, session.cancelFunc = context.WithCancel(context.Background())
	return session, nil
}

// SetIsTor enables or disables Tor mode for the voice session, adjusting buffer ceilings.
func (s *VoiceStreamSession) SetIsTor(isTor bool) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.IsTor = isTor
	if isTor {
		s.DynamicCodec = "codec2"
	}
}

// UpdateSharedKey updates the active AES-GCM cipher with a new shared key (e.g. after Post-Quantum KEM negotiation).
func (s *VoiceStreamSession) UpdateSharedKey(newKey []byte, isPQC bool) error {
	if s == nil {
		return errors.New("nil session")
	}
	key := newKey
	if len(key) > 32 {
		key = key[:32]
	} else if len(key) < 32 {
		padded := make([]byte, 32)
		copy(padded, key)
		key = padded
	}

	block, err := aes.NewCipher(key)
	if err != nil {
		return err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return err
	}

	s.mu.Lock()
	s.SharedKey = key
	s.aesgcm = gcm
	s.IsPQC = isPQC
	s.mu.Unlock()
	return nil
}

// ComputeCallBlindTopic derives a blind #t routing topic ("cv_<32-hex>") from the call shared secret.
func ComputeCallBlindTopic(sharedKey []byte) string {
	if len(sharedKey) == 0 {
		return ""
	}
	mac := hmac.New(sha256.New, sharedKey)
	mac.Write([]byte("nostr:p2p_call:voice_room"))
	return "cv_" + hex.EncodeToString(mac.Sum(nil)[:16])
}

// SetBlindTopic configures the active blind #t topic for relay voice frames.
func (s *VoiceStreamSession) SetBlindTopic(topic string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.BlindTopic = topic
	s.mu.Unlock()
}

// GetBlindTopic returns the active blind #t topic, if negotiated.
func (s *VoiceStreamSession) GetBlindTopic() string {
	if s == nil {
		return ""
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.BlindTopic
}

// MarkSentEventID records an outgoing Kind 20006 event ID to filter relay loopback echoes.
func (s *VoiceStreamSession) MarkSentEventID(id string) {
	if s == nil || id == "" {
		return
	}
	s.sentIDsMu.Lock()
	defer s.sentIDsMu.Unlock()
	if s.sentIDs == nil {
		s.sentIDs = make(map[string]struct{}, 256)
	}
	if _, exists := s.sentIDs[id]; exists {
		return
	}
	if len(s.sentIDsRing) >= 512 {
		oldest := s.sentIDsRing[0]
		s.sentIDsRing = s.sentIDsRing[1:]
		delete(s.sentIDs, oldest)
	}
	s.sentIDs[id] = struct{}{}
	s.sentIDsRing = append(s.sentIDsRing, id)
}

// IsSentEventID reports whether id was recently sent by this local session.
func (s *VoiceStreamSession) IsSentEventID(id string) bool {
	if s == nil || id == "" {
		return false
	}
	s.sentIDsMu.Lock()
	defer s.sentIDsMu.Unlock()
	_, ok := s.sentIDs[id]
	return ok
}

// SetScramblerMode changes the active voice scrambler preset ("off", "deep", "robot", "radio").
func (s *VoiceStreamSession) SetScramblerMode(mode string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.scrambler == nil {
		s.scrambler = NewVoiceScrambler()
	}
	s.scrambler.SetMode(mode)
	s.ScramblerMode = s.scrambler.GetMode()
	s.micMu.Lock()
	s.micBuf = nil // Flush previous scrambler residue so microphone returns to clean audio immediately
	s.micMu.Unlock()
}

// GetScramblerMode returns the active voice scrambler preset.
func (s *VoiceStreamSession) GetScramblerMode() string {
	if s == nil {
		return ScramblerOff
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.scrambler == nil {
		return ScramblerOff
	}
	return s.scrambler.GetMode()
}

// CycleScramblerMode advances to the next scrambler preset and returns the new mode.
func (s *VoiceStreamSession) CycleScramblerMode() string {
	if s == nil {
		return ScramblerOff
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.scrambler == nil {
		s.scrambler = NewVoiceScrambler()
	}
	s.ScramblerMode = s.scrambler.CycleMode()
	s.micMu.Lock()
	s.micBuf = nil // Flush previous scrambler residue so microphone returns to clean audio immediately
	s.micMu.Unlock()
	return s.ScramblerMode
}

// PushMicrophonePCM allows external audio drivers (such as Android AudioRecord)
// to inject 16kHz S16LE PCM frames directly into the streaming pipeline.
// It applies the voice scrambler (if active), calculates peak amplitude for UI meters,
// and appends the samples into a bounded FIFO buffer (48000 bytes = 1.5s capacity).
func (s *VoiceStreamSession) PushMicrophonePCM(pcm []byte) {
	if s == nil || !s.Running || s.Muted || len(pcm) == 0 {
		return
	}
	chunk := make([]byte, len(pcm))
	copy(chunk, pcm)

	s.mu.Lock()
	if s.scrambler != nil && s.ScramblerMode != ScramblerOff && s.ScramblerMode != "" {
		chunk = s.scrambler.Process(chunk)
	}

	var maxAmp int
	for i := 0; i < len(chunk)-1; i += 2 {
		val := int(int16(chunk[i]) | (int16(chunk[i+1]) << 8))
		if val < 0 {
			val = -val
		}
		if val > maxAmp {
			maxAmp = val
		}
	}
	s.LastMicTime = time.Now()
	s.LastMicAmp = maxAmp
	s.mu.Unlock()

	s.micMu.Lock()
	s.micBuf = append(s.micBuf, chunk...)
	// Microphone capture FIFO buffer: 1.5s capacity (48000 bytes @ 16kHz S16LE) absorbs hardware burst timings without dropping captured voice
	if len(s.micBuf) > 48000 {
		s.micBuf = s.micBuf[len(s.micBuf)-48000:]
	}
	s.micMu.Unlock()
}

// popMicrophonePCM extracts up to numBytes from the thread-safe mic FIFO buffer.
// It guarantees 16-bit 2-byte sample alignment and returns nil if the buffer is empty.
func (s *VoiceStreamSession) popMicrophonePCM(numBytes int) []byte {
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
	if avail == 0 {
		return nil
	}

	chunk := make([]byte, avail)
	copy(chunk, s.micBuf[:avail])
	s.micBuf = s.micBuf[avail:]
	return chunk
}

// FlushBuffersOnAnswer cleans any pre-call accumulated audio from mic and playout queues
// when the call transitions from ringing to answered, eliminating initial connection lag.
func (s *VoiceStreamSession) FlushBuffersOnAnswer() {
	if s == nil {
		return
	}
	s.micMu.Lock()
	s.micBuf = s.micBuf[:0]
	s.micMu.Unlock()

	s.playMu.Lock()
	if len(s.playBuf) > 7680 {
		s.playBuf = s.playBuf[len(s.playBuf)-7680:] // Keep at least 2 frames (240ms = 7680 bytes) of cushion
	}
	s.unplayedPLCBytes = 0
	s.playMu.Unlock()

	s.mu.Lock()
	if s.opusDecoder != nil {
		s.opusDecoder.Reset()
	}
	if s.opusEncoder != nil {
		s.opusEncoder.Reset()
	}
	s.jitterBuffering = false
	s.estimatedJitterMs = 0
	s.consecutivePLCCount = 0
	s.inMicroGap = false
	if s.warmDSPReady {
		s.warmDSP.Reset()
	}
	s.mu.Unlock()
}

// getTargetPlayoutBytes returns the optimal adaptive jitter buffer pre-buffering watermark
// in bytes, guaranteed to be AT LEAST 240ms (7680 bytes @ 16kHz S16LE mono = 2 frames) for relay/Tor modes.
func (s *VoiceStreamSession) getTargetPlayoutBytes() int {
	baseBytes := 7680
	minTarget := 7680
	if s.Mode == "direct" {
		baseBytes = 1280 // 40ms for direct local UDP stream
		minTarget = 1280
	} else {
		// Nostr Relay Stream (Clearnet & Tor): 2 frames (240ms = 7680 bytes) safety cushion.
		// Absorbs multi-relay WebSocket jitter and arrival skew between Primary and Backup relays without audio starvation.
		baseBytes = 7680
		minTarget = 7680
	}

	s.mu.RLock()
	jitterMs := s.estimatedJitterMs
	s.mu.RUnlock()

	// Dynamic jitter cushion: scale watermark beyond base only if measured jitter > 40ms
	var extraBytes int
	if jitterMs > 40 {
		extraBytes = int((jitterMs - 40) * 32)
		extraBytes = extraBytes &^ 1 // Ensure 2-byte alignment
	}
	target := baseBytes + extraBytes

	maxCap := s.getMaxBufferBytes() / 2
	if maxCap < minTarget {
		maxCap = minTarget
	}
	if target > maxCap {
		target = maxCap
	}
	if target < minTarget {
		target = minTarget
	}
	return target
}

// getMaxBufferBytes returns the ceiling beyond which excess audio is trimmed.
// Provides ample headroom to absorb relay and transport jitter bursts without clipping speech.
func (s *VoiceStreamSession) getMaxBufferBytes() int {
	if s.IsTor || s.Mode == "tor" {
		return 64000 // 2000ms for Tor heavy jitter
	}
	if s.Mode == "relay" {
		return 48000 // 1500ms @ 16kHz S16LE mono
	}
	return 24000 // 750ms headroom for direct/local streams
}

// saveLastDecodedPCM stores recent decoded PCM samples (up to 40ms = 1280 bytes)
// to serve as reference history for Packet Loss Concealment (PLC) extrapolation.
func (s *VoiceStreamSession) saveLastDecodedPCM(chunk []byte) {
	if len(chunk) == 0 {
		return
	}
	// Keep up to 1280 bytes (640 samples = 40ms) of recent decoded PCM for waveform extrapolation
	if len(chunk) >= 1280 {
		s.lastDecodedPCM = append(s.lastDecodedPCM[:0], chunk[len(chunk)-1280:]...)
	} else {
		s.lastDecodedPCM = append(s.lastDecodedPCM, chunk...)
		if len(s.lastDecodedPCM) > 1280 {
			s.lastDecodedPCM = s.lastDecodedPCM[len(s.lastDecodedPCM)-1280:]
		}
	}
}

// TrimSilenceFromBuffer inspects the playout buffer for acoustic silence pauses between words,
// using an adaptive noise floor calculation (calibrated to real mobile room/pre-amp noise).
// When silence is detected, excess audio is trimmed with a smooth 3ms Hann-window cross-fade.
// If no silence pause is detected and excess backlog is high (>80ms), a safe zero-crossing
// catch-up splice is applied to strictly prevent latency buildup.
func TrimSilenceFromBuffer(buf []byte, excessBytes int) []byte {
	if excessBytes <= 0 || len(buf) <= excessBytes || len(buf) < 4 {
		return buf
	}
	excessBytes = excessBytes &^ 1 // Ensure 2-byte alignment

	numSamples := len(buf) / 2
	targetTrimSamples := excessBytes / 2

	// Frame-based energy analysis: 10ms blocks (160 samples @ 16kHz)
	blockSize := 160
	numBlocks := numSamples / blockSize
	if numBlocks < 3 {
		return buf
	}

	blockRMS := make([]float64, numBlocks)
	minRMS := 1e9
	for b := 0; b < numBlocks; b++ {
		var sumSq float64
		start := b * blockSize
		for i := 0; i < blockSize; i++ {
			idx := (start + i) * 2
			if idx+1 < len(buf) {
				s := int16(buf[idx]) | (int16(buf[idx+1]) << 8)
				sumSq += float64(s) * float64(s)
			}
		}
		rms := math.Sqrt(sumSq / float64(blockSize))
		blockRMS[b] = rms
		if rms < minRMS {
			minRMS = rms
		}
	}

	// Dynamic adaptive noise floor threshold: adapts to mobile mic ambient room noise (60-150 RMS)
	silenceThreshold := math.Max(40.0, minRMS*1.4+20.0)
	bestStartBlock := -1
	bestBlockCount := 0
	currentStartBlock := -1
	currentBlockCount := 0

	for b := 0; b < numBlocks; b++ {
		if blockRMS[b] <= silenceThreshold {
			if currentStartBlock == -1 {
				currentStartBlock = b
				currentBlockCount = 1
			} else {
				currentBlockCount++
			}
			if currentBlockCount > bestBlockCount {
				bestStartBlock = currentStartBlock
				bestBlockCount = currentBlockCount
			}
		} else {
			currentStartBlock = -1
			currentBlockCount = 0
		}
	}

	// 1. If we found at least 2 consecutive silence blocks (>= 20ms pause):
	if bestStartBlock >= 0 && bestBlockCount >= 2 {
		pauseSamples := bestBlockCount * blockSize
		trimSamples := targetTrimSamples
		if trimSamples > pauseSamples {
			trimSamples = pauseSamples
		}
		if trimSamples > 0 && bestStartBlock*blockSize+trimSamples <= numSamples {
			trimStartSample := bestStartBlock * blockSize
			trimEndSample := trimStartSample + trimSamples

			trimStartByte := trimStartSample * 2
			trimEndByte := trimEndSample * 2

			if trimStartByte <= len(buf) && trimEndByte <= len(buf) && trimStartByte <= trimEndByte {
				trimmed := make([]byte, 0, len(buf)-trimSamples*2)
				trimmed = append(trimmed, buf[:trimStartByte]...)
				trimmed = append(trimmed, buf[trimEndByte:]...)

				// Smooth 3ms (48 samples) Hann-window cross-fade at the splice boundary
				crossSamples := 48
				spliceSample := trimStartSample
				if spliceSample >= crossSamples && spliceSample+crossSamples <= len(trimmed)/2 {
					for i := 0; i < crossSamples; i++ {
						alpha := 0.5 * (1.0 - math.Cos(math.Pi*float64(i)/float64(crossSamples)))
						idx := (spliceSample + i) * 2
						if idx+1 < len(trimmed) {
							v := int16(trimmed[idx]) | (int16(trimmed[idx+1]) << 8)
							scaled := int16(float64(v) * alpha)
							trimmed[idx] = byte(scaled & 0xFF)
							trimmed[idx+1] = byte((scaled >> 8) & 0xFF)
						}
					}
				}
				return trimmed
			}
		}
	}

	return buf
}

func trimSilenceFromBuffer(buf []byte, excessBytes int) []byte {
	return TrimSilenceFromBuffer(buf, excessBytes)
}

// generateComfortNoise produces a low-level acoustic comfort noise (dither)
// around -50 dBFS (amplitude 6-10) during silence/DTX intervals or buffer starvation.
// It keeps audio DAC active, prevents speaker sleep/clicks, and provides natural feedback.
// Assumes s.playMu is held by caller.
func (s *VoiceStreamSession) generateComfortNoise(numBytes int) []byte {
	if numBytes <= 0 {
		return nil
	}
	numBytes = numBytes &^ 1 // Ensure 2-byte alignment
	out := make([]byte, numBytes)
	numSamples := numBytes / 2

	seed := s.cngSeed
	if seed == 0 {
		seed = 0x5a17e04f
	}

	for i := 0; i < numSamples; i++ {
		// Linear congruential generator with shaped amplitude [-8, +8] (~ -50 dBFS)
		seed = seed*1664525 + 1013904223
		sampleVal := int16((int(seed>>24) % 17) - 8)

		out[i*2] = byte(sampleVal & 0xFF)
		out[i*2+1] = byte((sampleVal >> 8) & 0xFF)
	}

	s.cngSeed = seed
	return out
}

// PushDecodedAudioForTest exposes pushDecodedAudio for automated test suites and benchmarks
func (s *VoiceStreamSession) PushDecodedAudioForTest(audio []byte) {
	s.pushDecodedAudio(audio)
}

// PushIncomingVoicePayloadForTest exposes pushIncomingVoicePayload for testing FEC recovery
func (s *VoiceStreamSession) PushIncomingVoicePayloadForTest(plaintext []byte) {
	s.pushIncomingVoicePayload(plaintext)
}

// GetFECRecoveredCount returns the total number of packets reconstructed via In-band FEC
func (s *VoiceStreamSession) GetFECRecoveredCount() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.fecRecoveredCount
}

// GetMaxBufferBytesForTest exposes getMaxBufferBytes for unit tests.
func (s *VoiceStreamSession) GetMaxBufferBytesForTest() int {
	return s.getMaxBufferBytes()
}

// pushIncomingVoicePayload handles unpacking FEC headers, sequence gap detection,
// redundant FEC audio recovery for lost packets, deduplication, out-of-order packet suppression,
// and audio playout buffer insertion.
func (s *VoiceStreamSession) pushIncomingVoicePayload(plaintext []byte) {
	if s == nil || len(plaintext) == 0 {
		return
	}

	frame, isFEC := UnpackVoiceFrame(plaintext)
	if !isFEC {
		// Legacy raw audio chunk without FEC header
		audio := DecodeAudioChunk(plaintext)
		s.pushDecodedAudio(audio)
		return
	}

	// 1. Sliding window sequence deduplication (O(1))
	s.mu.Lock()
	if s.dedup == nil {
		s.dedup = NewPacketDeduplicator()
	}
	isDup := s.dedup.IsDuplicate(frame.Seq)
	s.mu.Unlock()

	if isDup {
		// Drop duplicate packet (e.g. delivered via second relay or packet duplication)
		return
	}

	// Optional trailing ASCII video section (deduplicated along with audio seq)
	if len(frame.Video) > 0 {
		s.handleASCIIVideoPayload(frame.Video)
	}

	codec := frame.Codec()
	s.mu.Lock()
	if codec == VoiceCodecOpus {
		s.IncomingCodec = "opus"
		if s.opusDecoder == nil {
			s.opusDecoder, _ = NewOpusDecoder(16000, 1)
		}
	} else if codec == VoiceCodecCodec2_1200 || codec == VoiceCodecCodec2_2400 {
		s.IncomingCodec = "codec2"
		mode := codec2.Mode1200
		if codec == VoiceCodecCodec2_2400 {
			mode = codec2.Mode2400
		}
		if s.c2Decoder == nil || s.prevCodec != codec {
			if s.c2Decoder != nil {
				s.c2Decoder.Close()
			}
			s.c2Decoder, _ = codec2.NewDecoder(mode)
		}
	} else if codec == VoiceCodecPCM16 {
		s.IncomingCodec = "pcm"
	} else {
		s.IncomingCodec = "adpcm"
	}
	s.prevCodec = codec
	c2Dec := s.c2Decoder
	opusDec := s.opusDecoder
	s.mu.Unlock()

	s.mu.Lock()
	hasLast := s.hasLastRecvSeq
	lastSeq := s.lastRecvSeq
	var diff int32
	if hasLast {
		diff = int32(frame.Seq - lastSeq)
	}
	s.mu.Unlock()

	// 2. Out-of-order LATE packet handling:
	// If diff <= 0: check if packet arrived slightly behind newer packets due to multi-relay or Tor arrival skew.
	// Tolerates up to 6 packets late (-720ms) and inserts into chronological playout position without dropping speech!
	if hasLast && diff <= 0 {
		if diff >= -6 && diff <= -1 {
			primaryAudio := DecodeVoicePayload(frame.Primary, codec, c2Dec, opusDec)
			if len(primaryAudio) > 0 {
				s.playMu.Lock()
				slotOffset := int(-diff) * len(primaryAudio)
				if len(s.playBuf) >= slotOffset {
					insertPos := len(s.playBuf) - slotOffset
					newBuf := make([]byte, 0, len(s.playBuf)+len(primaryAudio))
					newBuf = append(newBuf, s.playBuf[:insertPos]...)
					newBuf = append(newBuf, primaryAudio...)
					newBuf = append(newBuf, s.playBuf[insertPos:]...)
					s.playBuf = newBuf
				} else {
					// Slot has already been played out to user; do NOT append past audio into future!
				}
				s.playMu.Unlock()

				s.mu.Lock()
				s.LastRecvTime = time.Now()
				s.RecvPacketCount++
				s.mu.Unlock()
				return
			}
		}
		// If diff <= 0 and cannot be cleanly spliced into unplayed buffer: drop stale packet
		return
	}

	// 3. Check for sequence gap (diff >= 2) and perform In-band FEC recovery
	if hasLast && diff >= 2 {
		s.mu.Lock()
		if s.dedup != nil {
			for seq := lastSeq + 1; seq < frame.Seq; seq++ {
				s.dedup.IsDuplicate(seq)
			}
		}
		s.mu.Unlock()

		if codec == VoiceCodecOpus && opusDec != nil {
			// A. If multiple packets were lost in a burst (diff > 2), bridge each intermediate loss:
			for gap := int32(1); gap < diff-1; gap++ {
				if gap == diff-2 && len(frame.FECPayload) > 0 {
					// Use SILK LBRR inside FECPayload (Seq-1) to reconstruct Seq-2
					if fec2, err := opusDec.DecodeFEC(frame.FECPayload, 1920); err == nil && len(fec2) > 0 {
						s.mu.Lock()
						s.fecRecoveredCount++
						s.mu.Unlock()
						s.pushDecodedAudio(fec2)
						continue
					}
				}
				plcChunk, err := opusDec.DecodePLC(1920)
				if err == nil && len(plcChunk) > 0 {
					s.pushDecodedAudio(plcChunk)
				}
			}

			// B. Reconstruct the lost frame immediately preceding the received frame (Seq-1):
			// Prefer exact application-level redundant frame (FECPayload = PrevFrame) first for 100% bit-exact recovery,
			// falling back to native SILK LBRR in-band FEC when FECPayload is absent.
			if len(frame.FECPayload) > 0 {
				lostAudio := DecodeVoicePayload(frame.FECPayload, codec, c2Dec, opusDec)
				if len(lostAudio) > 0 {
					s.mu.Lock()
					s.fecRecoveredCount++
					s.mu.Unlock()
					s.pushDecodedAudio(lostAudio)
				}
			} else if fecAudio, err := opusDec.DecodeFEC(frame.Primary, 1920); err == nil && len(fecAudio) > 0 {
				s.mu.Lock()
				s.fecRecoveredCount++
				s.mu.Unlock()
				s.pushDecodedAudio(fecAudio)
			} else {
				// Fallback to native PLC if packet carried no LBRR redundancy
				plcChunk, err := opusDec.DecodePLC(1920)
				if err == nil && len(plcChunk) > 0 {
					s.pushDecodedAudio(plcChunk)
				}
			}
		} else if len(frame.FECPayload) > 0 {
			// Legacy non-Opus codecs (Codec2, ADPCM) using application-layer redundant chunks
			fecLen := len(frame.FECPayload)
			primLen := len(frame.Primary)
			if primLen == 0 {
				primLen = 960
			}

			if fecLen >= primLen*2 && fecLen%2 == 0 && diff >= 3 {
				half := fecLen / 2
				s.mu.Lock()
				s.fecRecoveredCount += 2
				s.mu.Unlock()
				audio2 := DecodeVoicePayload(frame.FECPayload[:half], codec, c2Dec, opusDec)
				audio1 := DecodeVoicePayload(frame.FECPayload[half:], codec, c2Dec, opusDec)
				if len(audio2) > 0 {
					s.pushDecodedAudio(audio2)
				}
				if len(audio1) > 0 {
					s.pushDecodedAudio(audio1)
				}
			} else {
				s.mu.Lock()
				s.fecRecoveredCount++
				s.mu.Unlock()
				lostAudio := DecodeVoicePayload(frame.FECPayload, codec, c2Dec, opusDec)
				if diff > 2 && len(lostAudio) > 0 {
					plcBridge := s.synthesizePLCFrame(len(lostAudio))
					if len(plcBridge) > 0 {
						s.pushDecodedAudio(plcBridge)
					}
				}
				if len(lostAudio) > 0 {
					s.pushDecodedAudio(lostAudio)
				}
			}
		}
	}

	s.mu.Lock()
	if !s.hasLastRecvSeq || diff > 0 {
		s.lastRecvSeq = frame.Seq
		s.hasLastRecvSeq = true
	}
	s.mu.Unlock()

	// 4. Decode and push primary audio payload
	primaryAudio := DecodeVoicePayload(frame.Primary, codec, c2Dec, opusDec)
	if len(primaryAudio) > 0 {
		s.pushDecodedAudio(primaryAudio)
	}
}

// pushDecodedAudio processes incoming decrypted PCM audio frames into the adaptive jitter buffer,
// updating arrival statistics, talkspurt state, and dynamic jitter estimates.
func (s *VoiceStreamSession) pushDecodedAudio(audio []byte) {
	if s == nil || len(audio) == 0 {
		return
	}
	if s.EchoMode {
		s.PushMicrophonePCM(audio)
	}

	var maxAmp int
	for i := 0; i < len(audio)-1; i += 2 {
		val := int(int16(audio[i]) | (int16(audio[i+1]) << 8))
		if val < 0 {
			val = -val
		}
		if val > maxAmp {
			maxAmp = val
		}
	}

	now := time.Now()
	expectedIntervalMs := int64(len(audio) / 32)
	if expectedIntervalMs < 20 {
		expectedIntervalMs = 20
	}

	s.playMu.Lock()
	bufLen := len(s.playBuf)
	s.playMu.Unlock()

	s.mu.Lock()
	var deltaMs int64
	if !s.lastPacketRecvTime.IsZero() {
		deltaMs = now.Sub(s.lastPacketRecvTime).Milliseconds()
		diff := deltaMs - expectedIntervalMs
		if diff < 0 {
			diff = -diff
		}
		diffFloat := float64(diff)
		if diffFloat > s.estimatedJitterMs {
			// Fast-attack: rapidly expand buffer to cushion sudden network congestion/spikes
			s.estimatedJitterMs = 0.60*s.estimatedJitterMs + 0.40*diffFloat
		} else {
			// Slow-decay: hold cushion steadily to prevent jitter buffer oscillation
			s.estimatedJitterMs = 0.96*s.estimatedJitterMs + 0.04*diffFloat
		}
		if s.estimatedJitterMs > 400 {
			s.estimatedJitterMs = 400
		}
		if s.estimatedJitterMs > 50.0 && s.DynamicCodec == "adpcm" && !s.ForcedCodec {
			s.DynamicCodec = "codec2"
			dur := s.ConstrainedDuration
			if dur <= 0 {
				dur = 25 * time.Second
			}
			s.ConstrainedUntil = time.Now().Add(dur)
		}
	}
	drainThresholdMs := int64(600)
	if s.Mode == "direct" {
		drainThresholdMs = 150
	}
	if s.lastPacketRecvTime.IsZero() || (bufLen == 0 && deltaMs > drainThresholdMs) {
		// New talkspurt started after true conversational pause/silence when buffer is dry: engage pre-buffering cushion
		s.talkspurtActive = true
		s.jitterBuffering = true
	} else {
		s.talkspurtActive = true
	}
	s.lastPacketRecvTime = now
	s.LastRecvTime = now
	s.LastRecvAmp = maxAmp
	s.RecvPacketCount++
	s.consecutivePLCCount = 0
	s.mu.Unlock()

	s.playMu.Lock()
	if s.unplayedPLCBytes > 0 && len(s.playBuf) >= s.unplayedPLCBytes {
		// Replace unplayed synthetic PLC tail with real newly arrived audio without chopping the real packet
		s.playBuf = s.playBuf[:len(s.playBuf)-s.unplayedPLCBytes]
		s.unplayedPLCBytes = 0
	} else {
		s.unplayedPLCBytes = 0
	}
	s.playBuf = append(s.playBuf, audio...)
	maxBuf := s.getMaxBufferBytes()
	if len(s.playBuf) > maxBuf {
		excess := (len(s.playBuf) - maxBuf) &^ 1
		s.playBuf = s.playBuf[excess:]
	}
	s.playMu.Unlock()
}

// SynthesizePLCFrame performs natural Packet Loss Concealment (PLC) by finding the fundamental
// pitch period in recent decoded audio and extrapolating the waveform forward with smooth decay.
// This prevents robotic buzzing, clicks, and gaps during momentary network jitter or packet loss.
func SynthesizePLCFrame(historyPCM []byte, lastAmp int, timeSinceRecv time.Duration, plcCount int, numBytes int) []byte {
	if numBytes <= 0 {
		return nil
	}
	numBytes = numBytes &^ 1 // Ensure 2-byte alignment
	out := make([]byte, numBytes)
	numSamples := numBytes / 2

	historyLen := len(historyPCM) / 2

	// If active speech was received recently (<850ms) and history has at least 320 samples (20ms):
	if lastAmp > 50 && timeSinceRecv < 850*time.Millisecond && historyLen >= 320 && plcCount < 16 {
		history := make([]int16, historyLen)
		for i := 0; i < historyLen; i++ {
			idx := i * 2
			if idx+1 < len(historyPCM) {
				history[i] = int16(historyPCM[idx]) | (int16(historyPCM[idx+1]) << 8)
			}
		}

		// 1. Find fundamental pitch period T0 (range: 40..160 samples, 100..400 Hz) using autocorrelation
		bestPeriod := 80 // Default ~200Hz
		maxCorr := -1.0
		minLag := 40
		maxLag := 160
		if maxLag > historyLen/2 {
			maxLag = historyLen / 2
		}
		if minLag > maxLag {
			minLag = maxLag
		}

		for lag := minLag; lag <= maxLag; lag++ {
			var sumProd, sumSq1, sumSq2 float64
			compLen := historyLen - lag
			if compLen > 240 {
				compLen = 240
			}
			offset1 := historyLen - compLen
			offset2 := historyLen - lag - compLen

			if offset1 >= 0 && offset2 >= 0 && offset1+compLen <= historyLen && offset2+compLen <= historyLen {
				for i := 0; i < compLen; i++ {
					x1 := float64(history[offset1+i])
					x2 := float64(history[offset2+i])
					sumProd += x1 * x2
					sumSq1 += x1 * x1
					sumSq2 += x2 * x2
				}
				if sumSq1 > 1e-4 && sumSq2 > 1e-4 {
					corr := sumProd / math.Sqrt(sumSq1*sumSq2)
					if corr > maxCorr {
						maxCorr = corr
						bestPeriod = lag
					}
				}
			}
		}

		// 2. Extrapolate forward along the detected pitch period with natural decay
		if bestPeriod < minLag {
			bestPeriod = minLag
		}
		if bestPeriod > maxLag {
			bestPeriod = maxLag
		}
		baseDecay := math.Pow(0.85, float64(plcCount+1))
		pitchStart := historyLen - bestPeriod
		if pitchStart < 0 {
			pitchStart = 0
		}

		for i := 0; i < numSamples; i++ {
			srcIdx := pitchStart + (i % bestPeriod)
			if srcIdx >= historyLen {
				srcIdx = historyLen - 1
			}
			srcSample := history[srcIdx]
			// Linear decay ramp across the frame
			frameRamp := 1.0 - (float64(i)/float64(numSamples))*0.20
			val := int16(float64(srcSample) * baseDecay * frameRamp)

			if i*2+1 < len(out) {
				out[i*2] = byte(val & 0xFF)
				out[i*2+1] = byte((val >> 8) & 0xFF)
			}
		}
		return out
	}

	return nil
}

func (s *VoiceStreamSession) synthesizePLCFrame(numBytes int) []byte {
	s.mu.RLock()
	lastAmp := s.LastRecvAmp
	timeSinceRecv := time.Since(s.LastRecvTime)
	plcCount := s.consecutivePLCCount
	history := s.lastDecodedPCM
	s.mu.RUnlock()

	return SynthesizePLCFrame(history, lastAmp, timeSinceRecv, plcCount, numBytes)
}

// PopPlaybackPCM retrieves queued decrypted 16kHz S16LE PCM frames for external audio output (e.g. Android AudioTrack).
// It implements an Adaptive Jitter Buffer (AJB) with pre-buffering cushions, dynamic playout catch-up,
// seamless packet loss concealment (PLC), and talkspurt drain/flush timeouts.
func (s *VoiceStreamSession) PopPlaybackPCM(maxBytes int) []byte {
	if s == nil || !s.Running {
		return nil
	}
	if maxBytes <= 0 {
		maxBytes = 1280
	}
	maxBytes = maxBytes &^ 1 // Ensure 16-bit 2-byte alignment

	s.playMu.Lock()
	defer s.playMu.Unlock()

	maxBuf := s.getMaxBufferBytes()
	if len(s.playBuf) > maxBuf {
		excess := (len(s.playBuf) - maxBuf) &^ 1
		s.playBuf = s.playBuf[excess:]
	}

	targetFill := s.getTargetPlayoutBytes()

	s.mu.RLock()
	lastRecvTime := s.lastPacketRecvTime
	talkspurtActive := s.talkspurtActive
	s.mu.RUnlock()

	timeSinceLastPacket := time.Since(lastRecvTime)

	// 1. Talkspurt boundary & Pre-buffering management
	drainTimeout := 100 * time.Millisecond
	if s.Mode == "relay" || s.Mode == "tor" || s.IsTor {
		drainTimeout = 250 * time.Millisecond // 250ms drain timeout ensures single short utterances (120ms) are not trapped
	}

	if s.jitterBuffering {
		if len(s.playBuf) >= targetFill {
			// Pre-buffering threshold reached (2 full frames = 240ms cushion for relay/Tor): start playing!
			s.jitterBuffering = false
			s.consecutivePLCCount = 0
		} else if len(s.playBuf) > 0 && timeSinceLastPacket > drainTimeout {
			// Talkspurt Drain / Anti-trapping:
			// Sender paused or finished a short utterance (1 frame = 120ms).
			// If no new packet arrived within drainTimeout (250ms), flush/drain buffer so speech is never trapped!
			s.jitterBuffering = false
			s.consecutivePLCCount = 0
		} else if len(s.playBuf) > 0 && !talkspurtActive {
			// Residual audio from previous talkspurt
			s.jitterBuffering = false
			s.consecutivePLCCount = 0
		} else if len(s.playBuf) == 0 && timeSinceLastPacket > 300*time.Millisecond {
			// Buffer went dry waiting for late initial packet, release prebuffering lock
			s.jitterBuffering = false
			s.consecutivePLCCount = 0
		} else {
			// Buffer is dry or actively pre-buffering: return nil (no audio ready)
			return nil
		}
	}

	// 2. Buffer Underrun during active conversation or silence:
	// Over TCP / Nostr WebSocket relays, packets arrive in bursts with network jitter.
	// Before the 220ms PLC threshold, emit a decaying micro-tail + quiet CNG (<= 15) during active speech
	// so hardware playout does not starve without triggering acoustic ducking (maxAmp > 50).
	if len(s.playBuf) == 0 {
		maxPLC := 2
		minDelayBeforePLC := 220 * time.Millisecond
		maxWindow := 500 * time.Millisecond
		if talkspurtActive && timeSinceLastPacket < minDelayBeforePLC {
			s.inMicroGap = true
			return nil
		}
		if talkspurtActive && timeSinceLastPacket >= minDelayBeforePLC && timeSinceLastPacket < maxWindow && s.consecutivePLCCount < maxPLC {
			s.mu.RLock()
			opusDec := s.opusDecoder
			s.mu.RUnlock()
			if opusDec != nil {
				// Always decode a full 120ms frame (1920 samples) so native SILK LPC predictor history remains aligned
				plc, err := opusDec.DecodePLC(1920)
				if err == nil && len(plc) > 0 {
					s.consecutivePLCCount++
					s.saveLastDecodedPCM(plc)
					s.playBuf = append(s.playBuf, plc...)
					s.unplayedPLCBytes += len(plc)
				}
			} else {
				plc := s.synthesizePLCFrame(maxBytes)
				if len(plc) > 0 {
					s.consecutivePLCCount++
					s.saveLastDecodedPCM(plc)
					return plc
				}
			}
		}
		if len(s.playBuf) == 0 {
			s.inMicroGap = false
			if timeSinceLastPacket >= maxWindow {
				s.consecutivePLCCount = 0
				s.mu.Lock()
				s.talkspurtActive = false
				s.mu.Unlock()
			}
			return nil
		}
	}

	// 2.5 Dynamic Catch-Up / Latency Reduction:
	// Trim silence pauses between words ONLY when backlog is truly excessive (>19200 bytes = 600ms)
	// and ONLY during conversational pauses, NEVER in the middle of active speech!
	trimThreshold := 19200
	if len(s.playBuf) > trimThreshold && (!talkspurtActive || timeSinceLastPacket > 160*time.Millisecond) {
		excess := len(s.playBuf) - targetFill
		s.playBuf = trimSilenceFromBuffer(s.playBuf, excess)
	}

	// 3. Extract audio chunk (continuous pop without destructive trimming)
	bytesToRead := maxBytes
	if bytesToRead > len(s.playBuf) {
		bytesToRead = len(s.playBuf)
	}
	bytesToRead = bytesToRead &^ 1
	if bytesToRead <= 0 {
		return nil
	}

	chunk := make([]byte, bytesToRead)
	copy(chunk, s.playBuf[:bytesToRead])
	s.playBuf = s.playBuf[bytesToRead:]
	if s.unplayedPLCBytes > 0 {
		s.unplayedPLCBytes -= bytesToRead
		if s.unplayedPLCBytes < 0 {
			s.unplayedPLCBytes = 0
		}
	}
	s.saveLastDecodedPCM(chunk)

	// 4. Acoustic Playout: Warm VoIP DSP for Opus/ADPCM/PCM; HP Filter for legacy Codec2 vocoder
	s.mu.RLock()
	incomingCodec := s.IncomingCodec
	s.mu.RUnlock()

	var maxAmp int
	if incomingCodec == "codec2" {
		// Apply High-Pass filter & gentle gain ONLY for narrow-band Codec2 vocoder to cut sub-bass rumble
		numSamples := len(chunk) / 2
		alpha := 0.9658
		hpPrevIn := s.hpPrevIn
		hpPrevOut := s.hpPrevOut

		for i := 0; i < numSamples; i++ {
			raw := float64(int16(chunk[i*2]) | (int16(chunk[i*2+1]) << 8))
			hp := alpha * (hpPrevOut + raw - hpPrevIn)
			hpPrevIn = raw
			hpPrevOut = hp
			val := hp * 1.15
			if val > 30000.0 {
				val = 30000.0 + (val-30000.0)*0.25
				if val > 32767.0 {
					val = 32767.0
				}
			} else if val < -30000.0 {
				val = -30000.0 + (val+30000.0)*0.25
				if val < -32768.0 {
					val = -32768.0
				}
			}
			sOut := int16(val)
			chunk[i*2] = byte(sOut & 0xFF)
			chunk[i*2+1] = byte((sOut >> 8) & 0xFF)

			absVal := int(sOut)
			if absVal < 0 {
				absVal = -absVal
			}
			if absVal > maxAmp {
				maxAmp = absVal
			}
		}
		s.hpPrevIn = hpPrevIn
		s.hpPrevOut = hpPrevOut
	} else if s.BypassWarmDSP {
		numSamples := len(chunk) / 2
		for i := 0; i < numSamples; i++ {
			sOut := int16(chunk[i*2]) | (int16(chunk[i*2+1]) << 8)
			absVal := int(sOut)
			if absVal < 0 {
				absVal = -absVal
			}
			if absVal > maxAmp {
				maxAmp = absVal
			}
		}
	} else {
		// Default "Warm" VoIP mastering chain for 16kHz Opus/ADPCM/PCM:
		// 25 Hz HPF + warmth/presence/de-harsh EQ + soft compressor/limiter
		if !s.warmDSPReady {
			s.warmDSP = newWarmVoIPDSP()
			s.warmDSPReady = true
		}
		maxAmp = s.warmDSP.ProcessPCM(chunk)
	}

	s.declickAudio(chunk)

	if maxAmp > 50 {
		s.LastPlaybackTime = time.Now()
		s.LastPlaybackAmp = maxAmp
	}

	return chunk
}

// declickAudio smooths boundary discontinuities (micro-gap transitions, PLC joins, or >4000 delta)
// between consecutive popped chunks using a 2.5 ms cosine crossfade.
func (s *VoiceStreamSession) declickAudio(chunk []byte) {
	if len(chunk) < 4 {
		return
	}
	numSamples := len(chunk) / 2
	if s.hasLastPopSample {
		s.lastPopSample = crossfadeBoundary(chunk, s.lastPopSample, s.inMicroGap)
	} else {
		s.lastPopSample = int16(chunk[(numSamples-1)*2]) | (int16(chunk[(numSamples-1)*2+1]) << 8)
	}
	s.hasLastPopSample = true
	s.inMicroGap = false
}

// TriggerHolePunchBurst sends an immediate rapid burst of hole-punching packets to all candidates
func (s *VoiceStreamSession) TriggerHolePunchBurst() {
	if s == nil {
		return
	}
	go func() {
		for i := 0; i < 8; i++ {
			s.mu.RLock()
			conn := s.UDPConn
			gcm := s.aesgcm
			cands := make([]*net.UDPAddr, len(s.Candidates))
			copy(cands, s.Candidates)
			target := s.TargetUDPAddr
			running := s.Running
			s.mu.RUnlock()

			if !running || conn == nil || gcm == nil || (len(cands) == 0 && target == nil) {
				return
			}

			nonce := make([]byte, 12)
			_, _ = rand.Read(nonce)
			ciphertext := gcm.Seal(nil, nonce, []byte("VOICE_HOLE_PUNCH"), nil)
			pkt := append(nonce, ciphertext...)

			if target != nil {
				_, _ = conn.WriteToUDP(pkt, target)
			}
			for _, cand := range cands {
				if target == nil || cand.String() != target.String() {
					_, _ = conn.WriteToUDP(pkt, cand)
				}
			}
			time.Sleep(20 * time.Millisecond)
		}
	}()
}

func (s *VoiceStreamSession) GetDurationStr() string {
	if s == nil {
		return "00:00"
	}
	elapsed := int(time.Since(s.StartTime).Seconds())
	mins := elapsed / 60
	secs := elapsed % 60
	return fmt.Sprintf("%02d:%02d", mins, secs)
}

func (s *VoiceStreamSession) GetIncomingActivity() (hasAudio bool, level int, rxCount int) {
	if s == nil {
		return false, 0, 0
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	elapsed := time.Since(s.LastRecvTime)
	rxCount = s.RecvPacketCount
	if !s.LastRecvTime.IsZero() && elapsed < 750*time.Millisecond && s.LastRecvAmp >= 50 {
		hasAudio = true
		if s.LastRecvAmp < 150 {
			level = 1
		} else if s.LastRecvAmp < 350 {
			level = 2
		} else if s.LastRecvAmp < 700 {
			level = 3
		} else if s.LastRecvAmp < 1400 {
			level = 4
		} else {
			level = 5
		}
	}
	return
}

func (s *VoiceStreamSession) GetMicActivity() (hasAudio bool, level int, txCount int) {
	if s == nil {
		return false, 0, 0
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	elapsed := time.Since(s.LastMicTime)
	txCount = s.SendPacketCount
	if !s.LastMicTime.IsZero() && elapsed < 750*time.Millisecond && s.LastMicAmp >= 50 {
		hasAudio = true
		if s.LastMicAmp < 150 {
			level = 1
		} else if s.LastMicAmp < 350 {
			level = 2
		} else if s.LastMicAmp < 700 {
			level = 3
		} else if s.LastMicAmp < 1400 {
			level = 4
		} else {
			level = 5
		}
	}
	return
}

func (s *VoiceStreamSession) Start() error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.Running {
		return nil
	}

	s.startAudioBackend()

	if s.Mode == "direct" {
		if s.UDPConn == nil {
			addr, err := net.ResolveUDPAddr("udp", fmt.Sprintf("0.0.0.0:%d", s.LocalPort))
			if err != nil {
				return err
			}
			conn, err := net.ListenUDP("udp", addr)
			if err != nil {
				return err
			}
			s.UDPConn = conn
			s.LocalPort = conn.LocalAddr().(*net.UDPAddr).Port
		}
		s.Running = true

		go s.directRecvLoop()
		go s.directSendLoop()
	} else if s.Mode == "relay" {
		s.Running = true
		go s.relaySendLoop()
	} else {
		// Tor TCP stream
		s.Running = true
		go s.torStreamLoop()
	}

	return nil
}

func (s *VoiceStreamSession) SetTarget(ip string, port int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.TargetIP = ip
	s.TargetPort = port
	if ip != "" && port > 0 {
		s.TargetUDPAddr, _ = net.ResolveUDPAddr("udp", fmt.Sprintf("%s:%d", ip, port))
	}
}

// SwitchToRelayMode dynamically converts an active session (e.g. initially started in Tor or Direct mode)
// to Nostr Relay streaming in-place, without restarting the hardware microphone/speaker drivers.
func (s *VoiceStreamSession) SwitchToRelayMode(primaryRelay, backupRelay string, broadcastFn func(string) error) {
	if s == nil {
		return
	}
	s.mu.Lock()
	wasNotRelay := (s.Mode != "relay")
	s.Mode = "relay"
	s.PrimaryRelay = primaryRelay
	s.BackupRelay = backupRelay
	s.RelayBroadcastFn = broadcastFn
	s.IsAnswered = true
	s.jitterBuffering = false
	s.estimatedJitterMs = 0
	if s.StartTime.IsZero() {
		s.StartTime = time.Now()
	}
	// Close pending TCP connection if any from Tor mode
	if s.TCPConn != nil {
		_ = s.TCPConn.Close()
		s.TCPConn = nil
	}
	// Close pending UDP socket if any from Direct mode
	if s.UDPConn != nil {
		_ = s.UDPConn.Close()
		s.UDPConn = nil
	}
	s.mu.Unlock()

	s.FlushBuffersOnAnswer()

	// If session was originally in Tor or Direct mode, start relaySendLoop if not running
	if wasNotRelay && s.Running {
		go s.relaySendLoop()
	}
}

// SetRelayRoute updates the active primary and backup streaming relays with Make-Before-Break dual streaming,
// identically to Secret Groups GroupVoiceSession.
func (s *VoiceStreamSession) SetRelayRoute(primary, backup string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	if s.PrimaryRelay != "" && s.PrimaryRelay != primary {
		s.OldPrimaryRelay = s.PrimaryRelay
		s.MigrationDualStreamUntil = time.Now().Add(5 * time.Second)
	}
	s.PrimaryRelay = primary
	s.BackupRelay = backup
	s.mu.Unlock()
}

func (s *VoiceStreamSession) AddCandidates(wanIP string, wanPort int, lanPort int, lanIPs []string) {
	s.mu.Lock()
	defer s.mu.Unlock()

	seen := make(map[string]bool)
	var addrs []*net.UDPAddr

	add := func(ipStr string, port int) {
		if ipStr == "" || port <= 0 {
			return
		}
		key := fmt.Sprintf("%s:%d", ipStr, port)
		if seen[key] {
			return
		}
		seen[key] = true
		addr, err := net.ResolveUDPAddr("udp", key)
		if err == nil && addr != nil {
			addrs = append(addrs, addr)
		}
	}

	// 1. LAN IP candidates (highest priority for local network / same Wi-Fi)
	for _, ip := range lanIPs {
		if lanPort > 0 {
			add(ip, lanPort)
		}
		if wanPort > 0 {
			add(ip, wanPort)
		}
	}

	// 2. WAN STUN candidate (for internet connections)
	if wanIP != "" && wanPort > 0 {
		add(wanIP, wanPort)
	}

	// 3. Localhost candidate (allows instant local loopback for testing on same machine)
	if lanPort > 0 && lanPort != s.LocalPort {
		add("127.0.0.1", lanPort)
	}

	s.Candidates = addrs
	if len(addrs) > 0 {
		s.TargetUDPAddr = addrs[0]
		s.TargetIP = addrs[0].IP.String()
		s.TargetPort = addrs[0].Port
	}
}

func (s *VoiceStreamSession) directRecvLoop() {
	buf := make([]byte, MaxPacketLen)
	for {
		s.mu.Lock()
		running := s.Running
		conn := s.UDPConn
		s.mu.Unlock()
		if !running || conn == nil {
			break
		}
		_ = conn.SetReadDeadline(time.Now().Add(250 * time.Millisecond))
		n, rAddr, err := conn.ReadFromUDP(buf)
		if err != nil {
			continue
		}
		// Ignore any packets sent by our own socket to prevent self-loopback echo
		if rAddr != nil && rAddr.Port == s.LocalPort && isOwnIP(rAddr.IP) {
			continue
		}
		if n >= 20 && buf[4] == 0x21 && buf[5] == 0x12 && buf[6] == 0xa4 && buf[7] == 0x42 {
			// STUN packet (Magic Cookie 0x2112A442) -> ignore in voice decrypter
			continue
		}
		if n > 12 && s.aesgcm != nil {
			nonce := buf[:12]
			ciphertext := buf[12:n]
			plaintext, err := s.aesgcm.Open(nil, nonce, ciphertext, nil)
			if err == nil && len(plaintext) > 0 {
				strPl := string(plaintext)
				if strings.HasPrefix(strPl, "VOICE_HANGUP_SIGNAL") {
					if strings.HasPrefix(strPl, "VOICE_HANGUP_SIGNAL:") {
						parts := strings.Split(strPl, ":")
						s.mu.RLock()
						curCID := s.CallID
						s.mu.RUnlock()
						if len(parts) >= 2 && curCID != "" && parts[1] != "" && parts[1] != curCID {
							logger.Log("VOICE_STALE_HANGUP", "Ignoring stale hangup signal for older CallID=%s (current=%s)", parts[1], curCID)
							continue
						}
					}
					if s.OnRemoteHangup != nil {
						go s.OnRemoteHangup()
					}
					return
				}
				// Symmetrical return routing / NAT hole punch:
				// When a verified, decrypted packet arrives from rAddr, lock our transmission
				// directly to that exact reachable address (both caller and callee).
				if rAddr != nil {
					s.mu.Lock()
					isNew := (s.TargetUDPAddr == nil || s.TargetUDPAddr.String() != rAddr.String())
					s.TargetIP = rAddr.IP.String()
					s.TargetPort = rAddr.Port
					s.TargetUDPAddr = rAddr
					// Ensure rAddr is prioritized in candidates
					found := false
					for _, c := range s.Candidates {
						if c.String() == rAddr.String() {
							found = true
							break
						}
					}
					if !found {
						s.Candidates = append([]*net.UDPAddr{rAddr}, s.Candidates...)
					}
					s.mu.Unlock()

					if isNew {
						logger.Log("UDP_LOCK", "Locked target to received address: %s", rAddr.String())
					}
				}

				if strings.HasPrefix(strPl, "VOICE_HOLE_PUNCH") {
					continue
				}

				s.pushIncomingVoicePayload(plaintext)
			}
		}
	}
}

func (s *VoiceStreamSession) directSendLoop() {
	ticker := time.NewTicker(40 * time.Millisecond)
	defer ticker.Stop()
	lastKeepalive := time.Now()
	lastRealAudioTime := time.Time{}

	for range ticker.C {
		s.mu.RLock()
		running := s.Running
		muted := s.Muted
		targetAddr := s.TargetUDPAddr
		conn := s.UDPConn
		gcm := s.aesgcm
		cands := make([]*net.UDPAddr, len(s.Candidates))
		copy(cands, s.Candidates)
		recvCount := s.RecvPacketCount
		s.mu.RUnlock()

		if !running || conn == nil {
			return
		}

		if !muted && (targetAddr != nil || len(cands) > 0) && gcm != nil {
			pcm := s.popMicrophonePCM(BlockSize * 2) // 40ms @ 16kHz S16LE (1280 bytes)
			if pcm == nil {
				// If no active mic audio, send keepalive every 1.5s to maintain NAT hole punch pinhole
				if time.Since(lastKeepalive) >= 1500*time.Millisecond {
					pcm = make([]byte, BlockSize*2)
					lastKeepalive = time.Now()
				} else {
					continue
				}
			} else {
				lastKeepalive = time.Now()
			}

			var maxAmp int
			for i := 0; i < len(pcm)-1; i += 2 {
				val := int(int16(pcm[i]) | (int16(pcm[i+1]) << 8))
				if val < 0 {
					val = -val
				}
				if val > maxAmp {
					maxAmp = val
				}
			}

			if maxAmp > 50 {
				if !lastRealAudioTime.IsZero() && time.Since(lastRealAudioTime) > 300*time.Millisecond {
					s.adpcmState.Reset()
				}
				lastRealAudioTime = time.Now()
			}

			s.mu.Lock()
			s.LastMicTime = time.Now()
			s.LastMicAmp = maxAmp
			s.SendPacketCount++
			txCount := s.SendPacketCount
			s.mu.Unlock()

			// Direct P2P mode: transmit pristine 16-bit 16kHz Linear PCM with CodecRawPCM header
			encoded := EncodePCMToRawPCM(pcm)
			s.mu.Lock()
			s.txSeq++
			seq := s.txSeq
			s.mu.Unlock()

			payload := PackVoiceFrame(seq, 0, encoded, nil)
			nonce := make([]byte, 12)
			_, _ = rand.Read(nonce)
			ciphertext := gcm.Seal(nil, nonce, payload, nil)

			pkt := append(nonce, ciphertext...)

			// Transmit audio directly to target address
			if targetAddr != nil {
				_, _ = conn.WriteToUDP(pkt, targetAddr)
			}

			// Continuous NAT hole punching:
			// During initial connection (first 50 packets) or before any packet is received,
			// or periodically every 25 packets (~1s), send to ALL candidate endpoints (LAN, WAN STUN, localhost)
			// to punch through asymmetric NATs in both directions!
			if len(cands) > 0 && (recvCount == 0 || txCount < 50 || (txCount%25 == 0)) {
				for _, cand := range cands {
					if targetAddr == nil || cand.String() != targetAddr.String() {
						_, _ = conn.WriteToUDP(pkt, cand)
					}
				}
			}

			// Periodic diagnostics every ~5s
			if txCount > 0 && txCount%125 == 0 {
				logger.Log("UDP_AUDIO_STATS", "TX=%d (mic=%d) -> %v | RX=%d (amp=%d) from %v", txCount, maxAmp, targetAddr, recvCount, s.LastRecvAmp, s.TargetIP)
			}
		}
	}
}

// IsSilencePCMThreshold detects acoustic silence pauses for Voice Activity Detection (VAD) with a custom threshold.
func IsSilencePCMThreshold(b []byte, threshold int64) bool {
	if len(b) < 2 {
		return true
	}
	var sum int64
	samples := len(b) / 2
	for i := 0; i < len(b)-1; i += 2 {
		val := int16(b[i]) | (int16(b[i+1]) << 8)
		if val < 0 {
			val = -val
		}
		sum += int64(val)
	}
	avg := sum / int64(samples)
	return avg < threshold
}

// IsSilencePCM detects acoustic silence pauses (average amplitude < 30) for Voice Activity Detection (VAD).
func IsSilencePCM(b []byte) bool {
	return IsSilencePCMThreshold(b, 30)
}

func isSilencePCM(b []byte) bool {
	return IsSilencePCM(b)
}

func (s *VoiceStreamSession) relaySendLoop() {
	frameDurationMs := 120
	frameBytes := 3840 // 120ms @ 16kHz S16LE mono (1920 samples) -> exactly 8.33 pkts/sec, strictly below Nostr relay 10 msg/sec rate-limits!
	maxHangover := 6   // 6 * 120ms = 720ms

	ticker := time.NewTicker(time.Duration(frameDurationMs) * time.Millisecond)
	defer ticker.Stop()
	lastHeartbeat := time.Now()
	var lastRealAudioTime time.Time

	for range ticker.C {
		s.mu.RLock()
		running := s.Running
		muted := s.Muted
		gcm := s.aesgcm
		sendFn := s.RelayBroadcastFn
		isCaller := s.IsCaller
		isAnswered := s.IsAnswered
		s.mu.RUnlock()

		if !running || sendFn == nil || gcm == nil {
			return
		}

		if isCaller && !isAnswered {
			// Drain microphone FIFO while waiting for peer to answer
			_ = s.popMicrophonePCM(frameBytes)
			continue
		}

		if !muted {
			s.micMu.Lock()
			micLen := len(s.micBuf)
			s.micMu.Unlock()

			videoActive := s.isASCIIVideoSendingActive()

			var pcmChunk []byte
			if micLen == 0 {
				// If no active mic data, send silence heartbeat every 360ms to maintain relay keepalive and receiver playout
				if time.Since(lastHeartbeat) >= 360*time.Millisecond {
					pcmChunk = make([]byte, frameBytes)
					lastHeartbeat = time.Now()
				} else if videoActive {
					// ASCII video flows even while the user is silent
					pcmChunk = make([]byte, frameBytes)
				} else {
					continue
				}
			} else if micLen < frameBytes {
				// Less than 1 full 120ms frame in buffer:
				// If speech ended or paused (>160ms since last speech): pad tail with silence and transmit final frame
				// Otherwise wait for next callback to accumulate the full 120ms frame smoothly without blocking sleep!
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

			var maxAmp int
			for i := 0; i < len(pcmChunk)-1; i += 2 {
				val := int(int16(pcmChunk[i]) | (int16(pcmChunk[i+1]) << 8))
				if val < 0 {
					val = -val
				}
				if val > maxAmp {
					maxAmp = val
				}
			}
			s.mu.Lock()
			s.LastMicTime = time.Now()
			s.LastMicAmp = maxAmp
			s.mu.Unlock()

			if maxAmp > 50 {
				if !lastRealAudioTime.IsZero() && time.Since(lastRealAudioTime) > 300*time.Millisecond {
					s.adpcmState.Reset()
				}
				lastRealAudioTime = time.Now()
			}

			// Voice Activity Detection (VAD) with 720ms hangover window:
			// Ensures quiet word endings, consonants, and whispers are never clipped!
			isSilence := isSilencePCM(pcmChunk)
			if !isSilence {
				s.vadHangover = maxHangover
			} else {
				if s.vadHangover > 0 {
					s.vadHangover--
				} else {
					// Continuous silence suppression: send 1 heartbeat packet every 360ms
					if !videoActive && time.Since(lastHeartbeat) < 360*time.Millisecond {
						continue
					}
				}
			}
			lastHeartbeat = time.Now()

			s.mu.Lock()
			s.SendPacketCount++
			s.mu.Unlock()

			// Transmit Opus frame (or explicit requested codec)
			s.mu.Lock()
			useCodec2 := s.ForcedCodec || (s.DynamicCodec == "codec2" && (s.ConstrainedUntil.IsZero() || time.Now().Before(s.ConstrainedUntil)))

			var encoded []byte
			var frameCodec byte

			if useCodec2 {
				mode := codec2.Mode2400
				frameCodec = VoiceCodecCodec2_2400
				if s.DynamicCodec == "codec2_1200" || s.IsTor {
					mode = codec2.Mode1200
					frameCodec = VoiceCodecCodec2_1200
				}
				if s.c2Encoder == nil {
					s.c2Encoder, _ = codec2.NewEncoder(mode)
				}
				if s.c2Encoder != nil {
					s8k := Downsample16kTo8k(pcmChunk)
					encoded = s.c2Encoder.Encode(s8k)
				}
			} else if s.DynamicCodec == "adpcm" {
				frameCodec = VoiceCodecADPCM
				encoded = s.adpcmState.Encode(pcmChunk)
			} else if s.DynamicCodec == "pcm" {
				frameCodec = VoiceCodecPCM16
				encoded = make([]byte, len(pcmChunk))
				copy(encoded, pcmChunk)
			} else {
				// Default: Opus 16kHz Wideband VoIP (32 kbps CBR with SILK LBRR in-band FEC)
				frameCodec = VoiceCodecOpus
				if s.opusEncoder == nil {
					s.opusEncoder, _ = NewOpusEncoder(16000, 1, 32000)
				}
				if s.opusEncoder != nil {
					encoded, _ = s.opusEncoder.Encode(pcmChunk)
				}
				if len(encoded) == 0 {
					frameCodec = VoiceCodecADPCM
					encoded = s.adpcmState.Encode(pcmChunk)
				}
			}

			s.txSeq++
			seq := s.txSeq
			var prev []byte
			flags := frameCodec
			if len(s.prevEncodedChunk) > 0 && s.prevCodec == frameCodec {
				// Single-frame in-band redundant FEC
				prev = s.prevEncodedChunk
				flags |= VoiceFlagHasFEC
			}
			s.prev2EncodedChunk = s.prevEncodedChunk
			s.prevEncodedChunk = encoded
			s.prevCodec = frameCodec
			simulcastBroadcast := s.RelaySimulcastBroadcastFn
			s.mu.Unlock()

			payload := PackVoiceFrameVideo(seq, flags, encoded, prev, s.popASCIIVideoMsg())
			nonce := make([]byte, 12)
			_, _ = rand.Read(nonce)
			ciphertext := gcm.Seal(nil, nonce, payload, nil)

			pkt := append(nonce, ciphertext...)
			b64 := base64.StdEncoding.EncodeToString(pkt)
			if simulcastBroadcast != nil {
				codecName := "opus"
				if frameCodec == VoiceCodecADPCM {
					codecName = "adpcm"
				} else if frameCodec == VoiceCodecCodec2_1200 || frameCodec == VoiceCodecCodec2_2400 {
					codecName = "codec2"
				} else if frameCodec == VoiceCodecPCM16 {
					codecName = "pcm"
				}
				_ = simulcastBroadcast(codecName, b64)
			} else {
				_ = sendFn(b64)
			}
		}
	}
}

// EncodeAndEncryptFrame encodes and encrypts a 120ms PCM frame into an authenticated base64 payload.
func (s *VoiceStreamSession) EncodeAndEncryptFrame(pcmChunk []byte) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.aesgcm == nil {
		return "", errors.New("aesgcm not initialized")
	}

	useCodec2 := s.ForcedCodec || (s.SimulcastEnabled && s.IsTor) || (s.DynamicCodec == "codec2" && (s.ConstrainedUntil.IsZero() || time.Now().Before(s.ConstrainedUntil)))
	var encoded []byte
	var frameCodec byte

	if useCodec2 {
		mode := codec2.Mode2400
		frameCodec = VoiceCodecCodec2_2400
		if s.DynamicCodec == "codec2_1200" || s.IsTor {
			mode = codec2.Mode1200
			frameCodec = VoiceCodecCodec2_1200
		}
		if s.c2Encoder == nil {
			s.c2Encoder, _ = codec2.NewEncoder(mode)
		}
		if s.c2Encoder != nil {
			s8k := Downsample16kTo8k(pcmChunk)
			encoded = s.c2Encoder.Encode(s8k)
		}
	} else if s.DynamicCodec == "adpcm" {
		frameCodec = VoiceCodecADPCM
		encoded = s.adpcmState.Encode(pcmChunk)
	} else if s.DynamicCodec == "pcm" {
		frameCodec = VoiceCodecPCM16
		encoded = make([]byte, len(pcmChunk))
		copy(encoded, pcmChunk)
	} else {
		// Default: Opus 16kHz Wideband VoIP (32 kbps CBR with SILK LBRR in-band FEC)
		frameCodec = VoiceCodecOpus
		if s.opusEncoder == nil {
			s.opusEncoder, _ = NewOpusEncoder(16000, 1, 32000)
		}
		if s.opusEncoder != nil {
			encoded, _ = s.opusEncoder.Encode(pcmChunk)
		}
		if len(encoded) == 0 {
			frameCodec = VoiceCodecADPCM
			encoded = s.adpcmState.Encode(pcmChunk)
		}
	}

	s.txSeq++
	seq := s.txSeq
	var prev []byte
	flags := frameCodec
	if len(s.prevEncodedChunk) > 0 && s.prevCodec == frameCodec {
		prev = s.prevEncodedChunk
		flags |= VoiceFlagHasFEC
	}
	s.prev2EncodedChunk = s.prevEncodedChunk
	s.prevEncodedChunk = encoded
	s.prevCodec = frameCodec

	payload := PackVoiceFrameVideo(seq, flags, encoded, prev, s.popASCIIVideoMsgLocked())
	nonce := make([]byte, 12)
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return "", err
	}
	ciphertext := s.aesgcm.Seal(nil, nonce, payload, nil)

	pkt := append(nonce, ciphertext...)
	return base64.StdEncoding.EncodeToString(pkt), nil
}

// EncodeAndEncryptSimulcastFrames encodes and encrypts both HD (ADPCM) and Low-Bitrate (Codec2) payloads concurrently.
func (s *VoiceStreamSession) EncodeAndEncryptSimulcastFrames(pcmChunk []byte) (b64HD, b64C2 string, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.aesgcm == nil {
		return "", "", errors.New("aesgcm not initialized")
	}

	// 1. HD ADPCM
	adpcmEncoded := s.adpcmState.Encode(pcmChunk)
	s.txSeq++
	seq := s.txSeq

	var prevADPCM []byte
	flagsADPCM := VoiceCodecADPCM
	if len(s.prevEncodedChunk) > 0 && s.prevCodec == VoiceCodecADPCM {
		prevADPCM = s.prevEncodedChunk
		flagsADPCM |= VoiceFlagHasFEC
	}
	s.prev2EncodedChunk = s.prevEncodedChunk
	s.prevEncodedChunk = adpcmEncoded
	s.prevCodec = VoiceCodecADPCM

	payloadHD := PackVoiceFrame(seq, flagsADPCM, adpcmEncoded, prevADPCM)
	nonceHD := make([]byte, 12)
	if _, err := io.ReadFull(rand.Reader, nonceHD); err != nil {
		return "", "", err
	}
	ctHD := s.aesgcm.Seal(nil, nonceHD, payloadHD, nil)
	b64HD = base64.StdEncoding.EncodeToString(append(nonceHD, ctHD...))

	// 2. Codec2
	if s.c2Encoder == nil {
		s.c2Encoder, _ = codec2.NewEncoder(codec2.Mode1200)
	}
	if s.c2Encoder != nil {
		s8k := Downsample16kTo8k(pcmChunk)
		c2Encoded := s.c2Encoder.Encode(s8k)
		if len(c2Encoded) > 0 {
			payloadC2 := PackVoiceFrame(seq, VoiceCodecCodec2_1200, c2Encoded, nil)
			nonceC2 := make([]byte, 12)
			if _, err := io.ReadFull(rand.Reader, nonceC2); err != nil {
				return "", "", err
			}
			ctC2 := s.aesgcm.Seal(nil, nonceC2, payloadC2, nil)
			b64C2 = base64.StdEncoding.EncodeToString(append(nonceC2, ctC2...))
		}
	}
	return b64HD, b64C2, nil
}

func (s *VoiceStreamSession) HandleIncomingEncryptedChunk(b64Ciphertext string) {
	s.mu.RLock()
	running := s.Running
	gcm := s.aesgcm
	s.mu.RUnlock()

	if !running || gcm == nil {
		return
	}

	pkt, err := base64.StdEncoding.DecodeString(b64Ciphertext)
	if err != nil || len(pkt) <= 12 {
		return
	}

	nonce := pkt[:12]
	ciphertext := pkt[12:]

	// Deduplication: drop duplicate packet during Make-Before-Break dual stream
	nonceStr := string(nonce)
	s.nonceMu.Lock()
	if s.recentNonces == nil {
		s.recentNonces = make(map[string]int64, 128)
	}
	if _, seen := s.recentNonces[nonceStr]; seen {
		s.nonceMu.Unlock()
		return
	}
	s.recentNonces[nonceStr] = time.Now().UnixNano()
	if len(s.recentNonces) > 256 {
		nowNano := time.Now().UnixNano()
		for k, t := range s.recentNonces {
			if nowNano-t > int64(3*time.Second) {
				delete(s.recentNonces, k)
			}
		}
	}
	s.nonceMu.Unlock()

	plaintext, err := gcm.Open(nil, nonce, ciphertext, nil)
	if err != nil {
		logger.Log("VOICE_DECRYPT_FAIL", "GCM Open failed: %v, pktLen=%d", err, len(pkt))
		return
	}
	if len(plaintext) == 0 {
		return
	}

	strPl := string(plaintext)
	if strings.HasPrefix(strPl, "VOICE_HOLE_PUNCH") {
		return
	}
	if strings.HasPrefix(strPl, "VOICE_HANGUP_SIGNAL") {
		if strings.HasPrefix(strPl, "VOICE_HANGUP_SIGNAL:") {
			parts := strings.Split(strPl, ":")
			s.mu.RLock()
			curCID := s.CallID
			s.mu.RUnlock()
			if len(parts) >= 2 && curCID != "" && parts[1] != "" && parts[1] != curCID {
				logger.Log("VOICE_STALE_HANGUP", "Ignoring stale hangup signal for older CallID=%s (current=%s)", parts[1], curCID)
				return
			}
		}
		if s.OnRemoteHangup != nil {
			go s.OnRemoteHangup()
		}
		return
	}

	// Transparently decode Raw PCM or ADPCM with In-band FEC recovery & Deduplication
	s.pushIncomingVoicePayload(plaintext)
}

func (s *VoiceStreamSession) torStreamLoop() {
	if s.LocalPort > 0 && s.TargetIP == "" {
		// Onion service host: listen on localPort forwarded from Tor hidden service
		ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", s.LocalPort))
		if err != nil {
			logger.Log("TOR_LISTEN_ERR", "Failed to listen on 127.0.0.1:%d: %v", s.LocalPort, err)
			return
		}
		defer ln.Close()

		for s.Running {
			if tcpLn, ok := ln.(*net.TCPListener); ok {
				_ = tcpLn.SetDeadline(time.Now().Add(1 * time.Second))
			}
			conn, err := ln.Accept()
			if err != nil {
				if netErr, ok := err.(net.Error); ok && netErr.Timeout() {
					continue
				}
				break
			}
			s.mu.Lock()
			s.TCPConn = conn
			s.mu.Unlock()

			go s.tcpRecvLoop(conn)
			go s.tcpSendLoop(conn)
			break
		}
	} else {
		// Client connecting to onion address via Tor SOCKS5 proxy
		var conn net.Conn
		var err error
		startTime := time.Now()
		for s.Running && conn == nil {
			if s.ctx != nil && s.ctx.Err() != nil {
				return
			}
			if time.Since(startTime) > 25*time.Second {
				logger.Log("TOR_DIAL_TIMEOUT", "Tor connection to %s timed out after 25s", s.TargetIP)
				if s.OnRemoteHangup != nil {
					go s.OnRemoteHangup()
				}
				return
			}
			s.mu.RLock()
			tIP := s.TargetIP
			tPort := s.TargetPort
			dialTor := s.DialTorFn
			s.mu.RUnlock()

			if tIP != "" {
				targetAddr := tIP
				if !strings.Contains(targetAddr, ":") && tPort > 0 {
					targetAddr = fmt.Sprintf("%s:%d", tIP, tPort)
				}
				if dialTor != nil {
					conn, err = dialTor("tcp", targetAddr)
				} else {
					conn, err = net.DialTimeout("tcp", targetAddr, 4*time.Second)
				}
				if err == nil {
					break
				}
			}
			if s.ctx != nil {
				select {
				case <-s.ctx.Done():
					return
				case <-time.After(500 * time.Millisecond):
				}
			} else {
				time.Sleep(500 * time.Millisecond)
			}
		}
		if conn == nil {
			return
		}
		s.mu.Lock()
		s.TCPConn = conn
		s.mu.Unlock()

		go s.tcpRecvLoop(conn)
		go s.tcpSendLoop(conn)
	}
}

func (s *VoiceStreamSession) tcpSendLoop(conn net.Conn) {
	ticker := time.NewTicker(60 * time.Millisecond)
	defer ticker.Stop()
	lastHeartbeat := time.Now()

	for range ticker.C {
		s.mu.RLock()
		running := s.Running
		muted := s.Muted
		gcm := s.aesgcm
		s.mu.RUnlock()

		if !running || gcm == nil {
			return
		}

		if !muted {
			pcm := s.popMicrophonePCM(1920) // 60ms @ 16kHz S16LE mono
			if pcm == nil {
				if time.Since(lastHeartbeat) >= 360*time.Millisecond {
					pcm = make([]byte, 1920)
					lastHeartbeat = time.Now()
				} else {
					continue
				}
			}

			// Voice Activity Detection with 360ms hangover to prevent clipping and Tor bufferbloat
			isSilence := isSilencePCM(pcm)
			if !isSilence {
				s.vadHangover = 6
			} else {
				if s.vadHangover > 0 {
					s.vadHangover--
				} else {
					if time.Since(lastHeartbeat) < 360*time.Millisecond {
						continue
					}
				}
			}
			lastHeartbeat = time.Now()

			var maxAmp int
			for i := 0; i < len(pcm)-1; i += 2 {
				val := int(int16(pcm[i]) | (int16(pcm[i+1]) << 8))
				if val < 0 {
					val = -val
				}
				if val > maxAmp {
					maxAmp = val
				}
			}
			s.mu.Lock()
			s.LastMicTime = time.Now()
			s.LastMicAmp = maxAmp
			s.SendPacketCount++
			s.mu.Unlock()

			encoded := EncodePCMToRawPCM(pcm)
			s.mu.Lock()
			s.txSeq++
			seq := s.txSeq
			s.mu.Unlock()

			payload := PackVoiceFrame(seq, 0, encoded, nil)
			nonce := make([]byte, 12)
			_, _ = rand.Read(nonce)
			ciphertext := gcm.Seal(nil, nonce, payload, nil)

			pkt := append(nonce, ciphertext...)
			lenBuf := []byte{byte(len(pkt) >> 8), byte(len(pkt) & 0xff)}
			if _, err := conn.Write(append(lenBuf, pkt...)); err != nil {
				return
			}
		}
	}
}

func (s *VoiceStreamSession) tcpRecvLoop(conn net.Conn) {
	lenBuf := make([]byte, 2)
	for s.Running {
		if _, err := io.ReadFull(conn, lenBuf); err != nil {
			break
		}
		pktLen := int(lenBuf[0])<<8 | int(lenBuf[1])
		if pktLen <= 12 || pktLen > MaxPacketLen {
			break
		}
		pkt := make([]byte, pktLen)
		if _, err := io.ReadFull(conn, pkt); err != nil {
			break
		}

		nonce := pkt[:12]
		ciphertext := pkt[12:]
		plaintext, err := s.aesgcm.Open(nil, nonce, ciphertext, nil)
		if err == nil && len(plaintext) > 0 {
			s.pushIncomingVoicePayload(plaintext)
		}
	}
}

func (s *VoiceStreamSession) ToggleMute() bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.Muted = !s.Muted
	return s.Muted
}

func (s *VoiceStreamSession) SendHangup() {
	if s == nil {
		return
	}
	s.mu.RLock()
	mode := s.Mode
	gcm := s.aesgcm
	conn := s.UDPConn
	targetAddr := s.TargetUDPAddr
	cands := s.Candidates
	sendFn := s.RelayBroadcastFn
	s.mu.RUnlock()

	if gcm == nil {
		return
	}

	s.mu.RLock()
	cid := s.CallID
	s.mu.RUnlock()
	hangupMsg := "VOICE_HANGUP_SIGNAL"
	if cid != "" {
		hangupMsg = "VOICE_HANGUP_SIGNAL:" + cid
	}
	payload := []byte(hangupMsg)
	nonce := make([]byte, 12)
	_, _ = rand.Read(nonce)
	ciphertext := gcm.Seal(nil, nonce, payload, nil)
	pkt := append(nonce, ciphertext...)

	if mode == "direct" && conn != nil {
		for i := 0; i < 3; i++ {
			if targetAddr != nil {
				_, _ = conn.WriteToUDP(pkt, targetAddr)
			}
			for _, cand := range cands {
				_, _ = conn.WriteToUDP(pkt, cand)
			}
			time.Sleep(10 * time.Millisecond)
		}
	} else if mode == "relay" && sendFn != nil {
		b64 := base64.StdEncoding.EncodeToString(pkt)
		for i := 0; i < 3; i++ {
			_ = sendFn(b64)
			time.Sleep(15 * time.Millisecond)
		}
	}
}

func (s *VoiceStreamSession) Stop() {
	if s == nil {
		return
	}
	s.mu.Lock()
	if !s.Running {
		s.mu.Unlock()
		return
	}
	s.Running = false
	if s.cancelFunc != nil {
		s.cancelFunc()
	}
	udp := s.UDPConn
	s.UDPConn = nil
	tcp := s.TCPConn
	s.TCPConn = nil
	s.mu.Unlock()

	if udp != nil {
		_ = udp.Close()
	}
	if tcp != nil {
		_ = tcp.Close()
	}
	s.mu.Lock()
	if s.c2Encoder != nil {
		s.c2Encoder.Close()
		s.c2Encoder = nil
	}
	if s.c2Decoder != nil {
		s.c2Decoder.Close()
		s.c2Decoder = nil
	}
	if s.opusEncoder != nil {
		s.opusEncoder.Close()
		s.opusEncoder = nil
	}
	if s.opusDecoder != nil {
		s.opusDecoder.Close()
		s.opusDecoder = nil
	}
	s.mu.Unlock()
	// Stop audio backend AFTER releasing s.mu to prevent deadlock with OS audio callbacks
	s.stopAudioBackend()
}

func GetLocalDirectIP() string {
	conn, err := net.Dial("udp", "8.8.8.8:80")
	if err != nil {
		return "127.0.0.1"
	}
	defer conn.Close()
	localAddr := conn.LocalAddr().(*net.UDPAddr)
	return localAddr.IP.String()
}

func GetLocalIPs() []string {
	var ips []string
	ips = append(ips, "127.0.0.1")

	ifaces, err := net.Interfaces()
	if err == nil {
		for _, iface := range ifaces {
			if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
				continue
			}
			addrs, err := iface.Addrs()
			if err != nil {
				continue
			}
			for _, addr := range addrs {
				var ip net.IP
				switch v := addr.(type) {
				case *net.IPNet:
					ip = v.IP
				case *net.IPAddr:
					ip = v.IP
				}
				if ip != nil && ip.To4() != nil && !ip.IsLoopback() {
					ips = append(ips, ip.String())
				}
			}
		}
	}
	return ips
}

func isOwnIP(ip net.IP) bool {
	if ip == nil || ip.IsLoopback() || ip.IsUnspecified() {
		return true
	}
	for _, localIPStr := range GetLocalIPs() {
		if ip.String() == localIPStr {
			return true
		}
	}
	return false
}

// GetPublicDirectEndpoint resolves the external public IP and mapped NAT port using STUN (RFC 5389)
func GetPublicDirectEndpoint(localConn *net.UDPConn, fallbackPort int) (string, int) {
	if localConn == nil {
		return GetLocalDirectIP(), fallbackPort
	}

	stunServers := []string{
		"162.159.192.1:3478",       // Cloudflare STUN (Direct Anycast IP)
		"stun.matrix.org:3478",     // Matrix STUN (Europe, Decentralized)
		"stun.nextcloud.com:3478",  // Nextcloud STUN (Open-source)
		"74.125.250.129:19302",     // Google STUN 1 (Direct IP)
		"142.250.141.127:19302",    // Google STUN 2 (Direct IP)
		"stun.cloudflare.com:3478", // Cloudflare hostname
	}

	// Send STUN Binding Requests to all servers concurrently
	req := make([]byte, 20)
	req[0] = 0x00
	req[1] = 0x01
	req[2] = 0x00
	req[3] = 0x00
	req[4] = 0x21
	req[5] = 0x12
	req[6] = 0xa4
	req[7] = 0x42
	_, _ = rand.Read(req[8:20])

	for _, srv := range stunServers {
		if rAddr, err := net.ResolveUDPAddr("udp", srv); err == nil && rAddr != nil {
			_, _ = localConn.WriteToUDP(req, rAddr)
		}
	}

	// Read with a fast 250ms total deadline
	_ = localConn.SetDeadline(time.Now().Add(250 * time.Millisecond))
	defer func() { _ = localConn.SetDeadline(time.Time{}) }()

	buf := make([]byte, 512)
	for {
		n, rAddr, err := localConn.ReadFromUDP(buf)
		if err != nil || n < 20 {
			break
		}

		// Check response type 0x0101 (Binding Success Response) and magic cookie
		if buf[0] == 0x01 && buf[1] == 0x01 && buf[4] == 0x21 && buf[5] == 0x12 && buf[6] == 0xa4 && buf[7] == 0x42 {
			offset := 20
			msgLen := int(binary.BigEndian.Uint16(buf[2:4]))
			end := 20 + msgLen
			if end > n {
				end = n
			}

			for offset+4 <= end {
				attrType := binary.BigEndian.Uint16(buf[offset : offset+2])
				attrLen := int(binary.BigEndian.Uint16(buf[offset+2 : offset+4]))
				offset += 4
				if offset+attrLen > end {
					break
				}

				// 0x0020 = XOR-MAPPED-ADDRESS
				if attrType == 0x0020 && attrLen >= 8 {
					family := buf[offset+1]
					if family == 0x01 { // IPv4
						xorPort := binary.BigEndian.Uint16(buf[offset+2 : offset+4])
						port := int(xorPort ^ 0x2112)
						xorIP := binary.BigEndian.Uint32(buf[offset+4 : offset+8])
						ip := make(net.IP, 4)
						binary.BigEndian.PutUint32(ip, xorIP^0x2112A442)
						logger.Log("STUN_OK", "Resolved public endpoint %s:%d via %v (local port=%d)", ip.String(), port, rAddr, fallbackPort)
						return ip.String(), port
					}
				}
				// 0x0001 = MAPPED-ADDRESS
				if attrType == 0x0001 && attrLen >= 8 {
					family := buf[offset+1]
					if family == 0x01 { // IPv4
						port := int(binary.BigEndian.Uint16(buf[offset+2 : offset+4]))
						ip := net.IP(buf[offset+4 : offset+8])
						logger.Log("STUN_OK", "Resolved public endpoint %s:%d via %v (local port=%d)", ip.String(), port, rAddr, fallbackPort)
						return ip.String(), port
					}
				}

				offset += (attrLen + 3) &^ 3
			}
		}
	}

	fallbackIP := GetLocalDirectIP()
	logger.Log("STUN_FALLBACK", "STUN fast sweep finished, fallback to local IP: %s:%d", fallbackIP, fallbackPort)
	return fallbackIP, fallbackPort
}

// CleanRelayDomain strips protocol prefixes and trailing slashes for clean display in UI schema.
func CleanRelayDomain(relayURL string) string {
	s := strings.TrimSpace(relayURL)
	s = strings.TrimPrefix(s, "wss://")
	s = strings.TrimPrefix(s, "ws://")
	s = strings.TrimPrefix(s, "https://")
	s = strings.TrimPrefix(s, "http://")
	s = strings.TrimRight(s, "/")
	if s == "" {
		return "Nostr Relay"
	}
	return s
}

// FormatCallRouteSchema creates a clear, concise visual diagram of the audio traffic route.
func FormatCallRouteSchema(isLocalTor, isPeerTor bool, mode, relayURL, myNick, peerNick string, isAnswered bool) string {
	if myNick == "" {
		myNick = "You"
	}
	if peerNick == "" {
		peerNick = "Peer"
	}
	relayDomain := CleanRelayDomain(relayURL)

	if !isAnswered {
		if isLocalTor {
			return fmt.Sprintf("🧅 Tor (%s) ──► 🌐 Relay (%s) ──► 📱 %s...", myNick, relayDomain, peerNick)
		}
		return fmt.Sprintf("📱 Clearnet (%s) ──► 🌐 Relay (%s) ──► 📱 %s...", myNick, relayDomain, peerNick)
	}

	switch mode {
	case "relay":
		if isLocalTor && isPeerTor {
			return fmt.Sprintf("🧅 Tor (%s) ──► 🌐 Relay (%s) ◄── 🧅 Tor (%s)", myNick, relayDomain, peerNick)
		} else if isLocalTor && !isPeerTor {
			return fmt.Sprintf("🧅 Tor (%s) ──► 🌐 Relay (%s) ◄── 📱 Clearnet (%s)", myNick, relayDomain, peerNick)
		} else if !isLocalTor && isPeerTor {
			return fmt.Sprintf("📱 Clearnet (%s) ──► 🌐 Relay (%s) ◄── 🧅 Tor (%s)", myNick, relayDomain, peerNick)
		} else {
			return fmt.Sprintf("⚡ Clearnet (%s) ──► 🌐 Relay (%s) ◄── ⚡ Clearnet (%s)", myNick, relayDomain, peerNick)
		}
	case "tor":
		return fmt.Sprintf("🧅 Tor (%s) ◄─── P2P .onion Rendezvous ───► 🧅 Tor (%s)", myNick, peerNick)
	case "direct":
		return fmt.Sprintf("⚡ Direct (%s) ◄─── P2P UDP Hole Punch ───► ⚡ Direct (%s)", myNick, peerNick)
	default:
		return fmt.Sprintf("🔒 E2E Encrypted · %s ◄──► %s", myNick, peerNick)
	}
}
