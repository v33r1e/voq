package voice

import (
	"math"
	"sync"
)

// ScramblerMode constants define the active voice obfuscation preset.
const (
	ScramblerOff    = "off"    // Passthrough (normal unchanged voice)
	ScramblerDeep   = "deep"   // Cyber-Pitch: pitch-down by ~4.5 semitones (0.77x) for anonymous bass
	ScramblerFemale = "female" // Cyber-Femina: pitch-up by ~5.0 semitones (1.33x) + chest rumble filter for female timbre
)

// AllScramblerModes lists the available presets in cycling order.
var AllScramblerModes = []string{
	ScramblerOff,
	ScramblerDeep,
	ScramblerFemale,
}

const (
	circBufSize = 2048 // Circular buffer capacity for pitch shifter (128ms @ 16kHz)
	circBufMask = circBufSize - 1
	pitchWindow = 512  // 32ms granular window @ 16kHz
	pitchHalf   = pitchWindow / 2
	pitchDelay  = 512  // Base delay cushion (32ms)
)

// VoiceScrambler provides high-performance, real-time digital signal processing (DSP)
// to obfuscate voice timbre, preventing acoustic de-anonymization in VoIP calls.
// It operates directly on 16kHz S16LE mono PCM streams with zero allocations in Process().
type VoiceScrambler struct {
	mu   sync.RWMutex
	mode string

	// --- Pitch Shifter State (Deep & Female) ---
	circBuf  [circBufSize]int16
	writePos int
	phase    float64 // Phase within [0, pitchWindow)

	// High-pass filter for Female mode (2nd-order Butterworth, ~160 Hz @ 16kHz)
	hpX1, hpX2 float64
	hpY1, hpY2 float64

	// Precomputed Hann window table for granular crossfading
	hannTable [pitchWindow]float64
}

// NewVoiceScrambler initializes a voice scrambler instance with default mode "off".
func NewVoiceScrambler() *VoiceScrambler {
	s := &VoiceScrambler{
		mode: ScramblerOff,
	}

	// Precompute Hann window: w(i) = 0.5 * (1 - cos(2*pi*i / pitchWindow))
	for i := 0; i < pitchWindow; i++ {
		s.hannTable[i] = 0.5 * (1.0 - math.Cos(2.0*math.Pi*float64(i)/float64(pitchWindow)))
	}

	return s
}

// SetMode configures the active scrambler preset ("off", "deep", "female").
func (s *VoiceScrambler) SetMode(mode string) {
	s.mu.Lock()
	defer s.mu.Unlock()

	switch mode {
	case ScramblerDeep, ScramblerFemale:
		s.mode = mode
	default:
		s.mode = ScramblerOff
	}
	s.resetStateLocked()
}

// GetMode returns the currently active scrambler preset.
func (s *VoiceScrambler) GetMode() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.mode == "" {
		return ScramblerOff
	}
	return s.mode
}

// CycleMode advances to the next available scrambler preset and returns the new mode.
func (s *VoiceScrambler) CycleMode() string {
	s.mu.Lock()
	defer s.mu.Unlock()

	cur := s.mode
	next := ScramblerOff
	for i, m := range AllScramblerModes {
		if m == cur {
			next = AllScramblerModes[(i+1)%len(AllScramblerModes)]
			break
		}
	}
	s.mode = next
	s.resetStateLocked()
	return s.mode
}

func (s *VoiceScrambler) resetStateLocked() {
	s.circBuf = [circBufSize]int16{}
	s.writePos = 0
	s.phase = 0
	s.hpX1, s.hpX2 = 0, 0
	s.hpY1, s.hpY2 = 0, 0
}

// Process transforms in-place or copies 16kHz S16LE mono PCM audio according to the active mode.
// If mode is "off" or input is empty, it returns the input slice untouched.
func (s *VoiceScrambler) Process(pcm []byte) []byte {
	if s == nil || len(pcm) < 2 {
		return pcm
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if s.mode == ScramblerOff || s.mode == "" {
		return pcm
	}

	numSamples := len(pcm) / 2
	switch s.mode {
	case ScramblerDeep:
		s.processDeep(pcm, numSamples)
	case ScramblerFemale:
		s.processFemale(pcm, numSamples)
	}

	return pcm
}

// processDeep implements dual-head rotating granular pitch shifting (Pitch down ~4.5 semitones, 0.77x).
func (s *VoiceScrambler) processDeep(pcm []byte, numSamples int) {
	const rate = 0.77
	const drift = 1.0 - rate // 0.23

	for i := 0; i < numSamples; i++ {
		idx := i * 2
		inSample := int16(pcm[idx]) | (int16(pcm[idx+1]) << 8)

		// 1. Write sample into circular delay buffer
		wpos := s.writePos
		s.circBuf[wpos] = inSample
		s.writePos = (wpos + 1) & circBufMask

		// 2. Read Head 1
		p1 := s.phase
		ip1 := int(p1)
		if ip1 >= pitchWindow {
			ip1 = pitchWindow - 1
		}
		w1 := s.hannTable[ip1]

		delay1 := float64(pitchDelay) + p1*drift
		readPos1 := float64(wpos) - delay1
		s1 := s.readInterpolated(readPos1)

		// 3. Read Head 2 (180 degrees out of phase)
		p2 := p1 + float64(pitchHalf)
		if p2 >= float64(pitchWindow) {
			p2 -= float64(pitchWindow)
		}
		ip2 := int(p2)
		if ip2 >= pitchWindow {
			ip2 = pitchWindow - 1
		}
		w2 := s.hannTable[ip2]

		delay2 := float64(pitchDelay) + p2*drift
		readPos2 := float64(wpos) - delay2
		s2 := s.readInterpolated(readPos2)

		// 4. Crossfade outputs
		outFloat := s1*w1 + s2*w2

		// 5. Advance phase
		s.phase += 1.0
		if s.phase >= float64(pitchWindow) {
			s.phase -= float64(pitchWindow)
		}

		// Clamp & pack
		if outFloat > 32767.0 {
			outFloat = 32767.0
		} else if outFloat < -32768.0 {
			outFloat = -32768.0
		}
		outVal := int16(outFloat)
		pcm[idx] = byte(outVal & 0xFF)
		pcm[idx+1] = byte((outVal >> 8) & 0xFF)
	}
}

// processFemale implements dual-head rotating pitch-up (~5.0 semitones, 1.33x)
// combined with an 160 Hz high-pass filter to remove male chest resonance.
func (s *VoiceScrambler) processFemale(pcm []byte, numSamples int) {
	// 2nd-order Butterworth High-Pass coefficients @ 160Hz cutoff, 16kHz sample rate:
	const (
		hpB0 = 0.95655
		hpB1 = -1.91310
		hpB2 = 0.95655
		hpA1 = -1.91120
		hpA2 = 0.91500
	)

	const rate = 1.33
	const drift = 1.0 - rate // -0.33

	for i := 0; i < numSamples; i++ {
		idx := i * 2
		inSample := float64(int16(pcm[idx]) | (int16(pcm[idx+1]) << 8))

		// 1. High-Pass filter: strip male chest rumble (<160 Hz)
		hpOut := hpB0*inSample + hpB1*s.hpX1 + hpB2*s.hpX2 - hpA1*s.hpY1 - hpA2*s.hpY2
		s.hpX2 = s.hpX1
		s.hpX1 = inSample
		s.hpY2 = s.hpY1
		s.hpY1 = hpOut

		// 2. Write filtered sample into circular delay buffer
		wpos := s.writePos
		if hpOut > 32767.0 {
			hpOut = 32767.0
		} else if hpOut < -32768.0 {
			hpOut = -32768.0
		}
		s.circBuf[wpos] = int16(hpOut)
		s.writePos = (wpos + 1) & circBufMask

		// 3. Read Head 1 (pitch up)
		p1 := s.phase
		ip1 := int(p1)
		if ip1 >= pitchWindow {
			ip1 = pitchWindow - 1
		}
		w1 := s.hannTable[ip1]

		delay1 := float64(pitchDelay) + p1*drift
		readPos1 := float64(wpos) - delay1
		s1 := s.readInterpolated(readPos1)

		// 4. Read Head 2 (180 degrees out of phase)
		p2 := p1 + float64(pitchHalf)
		if p2 >= float64(pitchWindow) {
			p2 -= float64(pitchWindow)
		}
		ip2 := int(p2)
		if ip2 >= pitchWindow {
			ip2 = pitchWindow - 1
		}
		w2 := s.hannTable[ip2]

		delay2 := float64(pitchDelay) + p2*drift
		readPos2 := float64(wpos) - delay2
		s2 := s.readInterpolated(readPos2)

		// 5. Crossfade outputs & slight brightness scale
		outFloat := (s1*w1 + s2*w2) * 1.05

		// 6. Advance phase
		s.phase += 1.0
		if s.phase >= float64(pitchWindow) {
			s.phase -= float64(pitchWindow)
		}

		// Clamp & pack
		if outFloat > 32767.0 {
			outFloat = 32767.0
		} else if outFloat < -32768.0 {
			outFloat = -32768.0
		}
		outVal := int16(outFloat)
		pcm[idx] = byte(outVal & 0xFF)
		pcm[idx+1] = byte((outVal >> 8) & 0xFF)
	}
}

func (s *VoiceScrambler) readInterpolated(pos float64) float64 {
	for pos < 0 {
		pos += float64(circBufSize)
	}
	baseIdx := int(pos) & circBufMask
	frac := pos - float64(int(pos))

	nextIdx := (baseIdx + 1) & circBufMask
	s0 := float64(s.circBuf[baseIdx])
	s1 := float64(s.circBuf[nextIdx])
	return s0 + frac*(s1-s0)
}
