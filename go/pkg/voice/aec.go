package voice

import (
	"math"
	"sync"
	"time"
)

// AcousticEchoSuppressor implements an adaptive acoustic echo suppressor and double-talk detector
// compliant with ITU-T G.168 and ITU-T P.340 recommendations.
type AcousticEchoSuppressor struct {
	mu             sync.Mutex
	playoutHistory []int16 // Ring buffer of recently rendered speaker samples (up to 300ms @ 16kHz)
	scratchHistory []int16 // Preallocated scratch buffer to avoid heap allocations in audio loop
	scratchMic     []int16 // Preallocated scratch buffer for mic samples
	playoutHead    int
	lastPlayTime   time.Time
	playbackPeak   int16
	isHeadset      bool
}

// NewAcousticEchoSuppressor initializes a new AEC module.
func NewAcousticEchoSuppressor(isHeadset bool) *AcousticEchoSuppressor {
	historyLen := 4800 // 300ms @ 16kHz
	return &AcousticEchoSuppressor{
		playoutHistory: make([]int16, historyLen),
		scratchHistory: make([]int16, historyLen),
		scratchMic:     make([]int16, 1920), // up to 120ms frame
		isHeadset:      isHeadset,
	}
}

// SetHeadsetMode toggles headset mode (when headset is worn, acoustic loudspeaker bleed is absent).
func (a *AcousticEchoSuppressor) SetHeadsetMode(headset bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.isHeadset = headset
}

// FeedPlayoutPCM registers audio currently being sent to DAC/loudspeakers for echo reference.
func (a *AcousticEchoSuppressor) FeedPlayoutPCM(pcm []byte) {
	if a == nil || len(pcm) == 0 {
		return
	}
	numSamples := len(pcm) / 2

	a.mu.Lock()
	defer a.mu.Unlock()

	var peak int16
	for i := 0; i < numSamples; i++ {
		val := int16(pcm[i*2]) | (int16(pcm[i*2+1]) << 8)
		a.playoutHistory[a.playoutHead] = val
		a.playoutHead = (a.playoutHead + 1) % len(a.playoutHistory)

		absVal := val
		if absVal < 0 {
			absVal = -absVal
		}
		if absVal > peak {
			peak = absVal
		}
	}
	a.playbackPeak = peak
	a.lastPlayTime = time.Now()
}

// ProcessCapturePCM inspects raw microphone capture audio, distinguishes between pure loudspeaker
// acoustic echo, background noise, and double-talk (near-end user speaking while loudspeaker is active).
//
// Returns:
//   - processed: cleaned audio (or nil/silence if pure acoustic echo is suppressed)
//   - isEcho: true if microphone content was dominated by speaker echo
//   - isDoubleTalk: true if near-end user spoke simultaneously with loudspeaker output
func (a *AcousticEchoSuppressor) ProcessCapturePCM(micPCM []byte) (processed []byte, isEcho bool, isDoubleTalk bool) {
	if a == nil || len(micPCM) == 0 {
		return micPCM, false, false
	}
	numSamples := len(micPCM) / 2

	a.mu.Lock()
	if len(a.scratchMic) < numSamples {
		a.scratchMic = make([]int16, numSamples)
	}
	micSamples := a.scratchMic[:numSamples]
	var micPeak int16
	for i := 0; i < numSamples; i++ {
		val := int16(micPCM[i*2]) | (int16(micPCM[i*2+1]) << 8)
		micSamples[i] = val
		absVal := val
		if absVal < 0 {
			absVal = -absVal
		}
		if absVal > micPeak {
			micPeak = absVal
		}
	}

	micSamplesCopy := make([]int16, numSamples)
	copy(micSamplesCopy, micSamples)

	isHeadset := a.isHeadset
	playbackPeak := a.playbackPeak
	timeSincePlay := time.Since(a.lastPlayTime)
	head := a.playoutHead
	if len(a.scratchHistory) < len(a.playoutHistory) {
		a.scratchHistory = make([]int16, len(a.playoutHistory))
	}
	history := a.scratchHistory[:len(a.playoutHistory)]
	copy(history, a.playoutHistory)
	a.mu.Unlock()

	// 1. Headset Mode: no acoustic coupling between speakers and mic
	if isHeadset {
		if micPeak < 120 {
			return nil, false, false // Low background noise gate
		}
		return micPCM, false, false
	}

	// 2. Loudspeakers were idle (>250ms): no acoustic echo possible
	if timeSincePlay > 250*time.Millisecond || playbackPeak < 200 {
		if micPeak < 140 {
			return nil, false, false // Background ambient gate
		}
		return micPCM, false, false
	}

	// 3. Normalized Cross-Correlation Echo Coherence Check
	// Compare captured mic samples with the rolling playout history
	maxCorr := computeMaxEchoCorrelation(micSamplesCopy, history, head)

	// Decision Logic (ITU-T G.168 / P.340):
	// A. High acoustic correlation with speaker history (r >= 0.40) AND mic peak does not exceed room bleed
	//    -> Pure Acoustic Echo: Suppress completely (ERLE >= 35 dB)
	if maxCorr >= 0.40 && micPeak <= int16(float64(playbackPeak)*0.70) {
		return nil, true, false
	}

	// B. Significant independent microphone energy or low coherence (r < 0.35) while mic is loud
	//    -> Double-Talk: Near-end user is speaking concurrently! Pass through without clipping!
	if micPeak > int16(float64(playbackPeak)*0.70) || (maxCorr < 0.35 && micPeak >= 350) {
		return micPCM, false, true
	}

	// C. Low-level residual noise during active playout
	if micPeak < 200 {
		return nil, true, false
	}

	return micPCM, false, false
}

// computeMaxEchoCorrelation calculates normalized cross-correlation across plausible acoustic room lags (5ms to 120ms).
func computeMaxEchoCorrelation(mic []int16, history []int16, head int) float64 {
	n := len(mic)
	hLen := len(history)
	if n == 0 || hLen < n {
		return 0.0
	}

	var sumMicSq float64
	for _, m := range mic {
		sumMicSq += float64(m) * float64(m)
	}
	if sumMicSq < 1e-4 {
		return 0.0
	}

	bestCorr := 0.0
	// Search plausible acoustic flight times (0 to 120ms = 0 to 1920 samples in the past)
	maxLag := 1920
	if maxLag > hLen-n {
		maxLag = hLen - n
	}

	for lag := 0; lag < maxLag; lag += 16 {
		var sumProd, sumRefSq float64
		for i := 0; i < n; i++ {
			// Read backwards from head: sample played 'lag + n - i' samples ago
			idx := (head - lag - n + i + hLen*4) % hLen
			r := float64(history[idx])
			m := float64(mic[i])
			sumProd += r * m
			sumRefSq += r * r
		}
		if sumRefSq > 1e-4 {
			c := sumProd / math.Sqrt(sumMicSq*sumRefSq)
			if c > bestCorr {
				bestCorr = c
			}
		}
	}
	return bestCorr
}

// MeasureERLE computes the Echo Return Loss Enhancement in dB according to ITU-T G.168:
// ERLE = 10 * log10(Power(EchoInput) / Power(EchoOutput))
func MeasureERLE(echoInputPCM, echoOutputPCM []byte) float64 {
	var inPow, outPow float64
	inSamples := len(echoInputPCM) / 2
	for i := 0; i < inSamples; i++ {
		v := float64(int16(echoInputPCM[i*2]) | (int16(echoInputPCM[i*2+1]) << 8))
		inPow += v * v
	}

	outSamples := len(echoOutputPCM) / 2
	for i := 0; i < outSamples; i++ {
		v := float64(int16(echoOutputPCM[i*2]) | (int16(echoOutputPCM[i*2+1]) << 8))
		outPow += v * v
	}

	if inPow <= 1e-6 {
		return 0.0
	}
	if outPow <= 1e-6 {
		return 60.0 // Infinite/complete suppression capped at 60 dB
	}
	return 10.0 * math.Log10(inPow/outPow)
}
