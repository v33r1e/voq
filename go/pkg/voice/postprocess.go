package voice

import "math"

const (
	warmDSPSampleRate = 16000.0
	warmDSPKneeStart  = 26214.0 // 0.80 of full-scale int16 (32768)
	warmDSPKneeRange  = 6200.0  // Soft-limiting headroom below 32767
)

// biquadFilter implements a Direct Form II Transposed 2nd-order IIR filter.
type biquadFilter struct {
	b0, b1, b2 float64
	a1, a2     float64
	z1, z2     float64
}

func (f *biquadFilter) Reset() {
	f.z1 = 0
	f.z2 = 0
}

func (f *biquadFilter) Process(x float64) float64 {
	y := f.b0*x + f.z1
	f.z1 = f.b1*x - f.a1*y + f.z2
	f.z2 = f.b2*x - f.a2*y
	return y
}

// newBiquadHPF creates a 2nd-order high-pass filter using Audio EQ Cookbook coefficients.
func newBiquadHPF(sampleRate, freq, q float64) biquadFilter {
	w0 := 2.0 * math.Pi * freq / sampleRate
	cosW0 := math.Cos(w0)
	alpha := math.Sin(w0) / (2.0 * q)
	a0 := 1.0 + alpha

	return biquadFilter{
		b0: ((1.0 + cosW0) / 2.0) / a0,
		b1: (-(1.0 + cosW0)) / a0,
		b2: ((1.0 + cosW0) / 2.0) / a0,
		a1: (-2.0 * cosW0) / a0,
		a2: (1.0 - alpha) / a0,
	}
}

// newBiquadHPF1stOrder creates a 1st-order high-pass filter with minimal phase shift in the speech band.
func newBiquadHPF1stOrder(sampleRate, freq float64) biquadFilter {
	rc := 1.0 / (2.0 * math.Pi * freq)
	dt := 1.0 / sampleRate
	alpha := rc / (rc + dt)
	return biquadFilter{
		b0: alpha,
		b1: -alpha,
		a1: -alpha,
	}
}

// newBiquadPeaking creates a 2nd-order peaking EQ filter.
func newBiquadPeaking(sampleRate, freq, q, gainDB float64) biquadFilter {
	A := math.Pow(10.0, gainDB/40.0)
	w0 := 2.0 * math.Pi * freq / sampleRate
	cosW0 := math.Cos(w0)
	alpha := math.Sin(w0) / (2.0 * q)

	b0 := 1.0 + alpha*A
	b1 := -2.0 * cosW0
	b2 := 1.0 - alpha*A
	a0 := 1.0 + alpha/A
	a1 := -2.0 * cosW0
	a2 := 1.0 - alpha/A

	return biquadFilter{
		b0: b0 / a0,
		b1: b1 / a0,
		b2: b2 / a0,
		a1: a1 / a0,
		a2: a2 / a0,
	}
}

// newBiquadHighShelf creates a 2nd-order high-shelf filter.
func newBiquadHighShelf(sampleRate, freq, q, gainDB float64) biquadFilter {
	A := math.Pow(10.0, gainDB/40.0)
	w0 := 2.0 * math.Pi * freq / sampleRate
	cosW0 := math.Cos(w0)
	sinW0 := math.Sin(w0)
	alpha := sinW0 / (2.0 * q)
	twoSqrtAAlpha := 2.0 * math.Sqrt(A) * alpha

	b0 := A * ((A + 1.0) + (A-1.0)*cosW0 + twoSqrtAAlpha)
	b1 := -2.0 * A * ((A - 1.0) + (A+1.0)*cosW0)
	b2 := A * ((A + 1.0) + (A-1.0)*cosW0 - twoSqrtAAlpha)
	a0 := (A + 1.0) - (A-1.0)*cosW0 + twoSqrtAAlpha
	a1 := 2.0 * ((A - 1.0) - (A+1.0)*cosW0)
	a2 := (A + 1.0) - (A-1.0)*cosW0 - twoSqrtAAlpha

	return biquadFilter{
		b0: b0 / a0,
		b1: b1 / a0,
		b2: b2 / a0,
		a1: a1 / a0,
		a2: a2 / a0,
	}
}

// warmVoIPDSP implements the default always-on "Warm" VoIP mastering chain for 16 kHz mono S16LE PCM:
//  1. Subtle even-harmonic (2nd-order) warmth micro-saturation (pre-HPF)
//  2. 25 Hz 1st-order HPF (DC offset & sub-bass rumble removal with minimal speech-band phase shift)
//  3. +1.2 dB @ 185 Hz peaking EQ (vocal chest/warmth)
//  4. -1.2 dB @ 450 Hz peaking EQ (boxiness/nasal mid-range cut)
//  5. +1.2 dB @ 3000 Hz peaking EQ (consonant clarity/presence)
//  6. -1.2 dB @ 6500 Hz high-shelf (tames 16 kHz Nyquist harshness/sibilance)
//  7. Intimate soft compressor (ratio 2.2:1 above -16 dBFS with noise-floor gate) + tanh soft limiter
type warmVoIPDSP struct {
	hpf      biquadFilter
	warmth   biquadFilter
	boxCut   biquadFilter
	presence biquadFilter
	deharsh  biquadFilter

	env          float64
	attackCoeff  float64
	releaseCoeff float64
}

func newWarmVoIPDSP() warmVoIPDSP {
	return warmVoIPDSP{
		hpf:          newBiquadHPF1stOrder(warmDSPSampleRate, 25.0),
		warmth:       newBiquadPeaking(warmDSPSampleRate, 185.0, 0.7, 1.2),
		boxCut:       newBiquadPeaking(warmDSPSampleRate, 450.0, 1.2, -1.2),
		presence:     newBiquadPeaking(warmDSPSampleRate, 3000.0, 1.0, 1.2),
		deharsh:      newBiquadHighShelf(warmDSPSampleRate, 6500.0, 0.7, -1.2),
		attackCoeff:  math.Exp(-1.0 / (0.008 * warmDSPSampleRate)), // 8 ms attack
		releaseCoeff: math.Exp(-1.0 / (0.100 * warmDSPSampleRate)), // 100 ms release
	}
}

func (d *warmVoIPDSP) Reset() {
	d.hpf.Reset()
	d.warmth.Reset()
	d.boxCut.Reset()
	d.presence.Reset()
	d.deharsh.Reset()
	d.env = 0
}

// ProcessPCM applies the "Warm" VoIP mastering chain in-place to 16 kHz S16LE mono PCM bytes
// and returns the peak absolute sample amplitude of the processed chunk.
func (d *warmVoIPDSP) ProcessPCM(pcm []byte) int {
	numSamples := len(pcm) / 2
	if numSamples == 0 {
		return 0
	}

	const (
		compThreshold = 5200.0 // ~ -16 dBFS (intimate vocal leveling)
		noiseFloor    = 184.0  // ~ -45 dBFS
		compRatio     = 2.2
		makeupGain    = 1.05
		warmSatCoeff  = 0.025
	)

	var maxAmp int
	for i := 0; i < numSamples; i++ {
		raw := float64(int16(pcm[i*2]) | (int16(pcm[i*2+1]) << 8))

		// 1. Subtle even-harmonic warmth micro-saturation (pre-HPF so HPF removes DC component)
		norm := raw / 32768.0
		saturated := (norm + warmSatCoeff*norm*norm) * 32768.0

		// 2. Biquad tonal shaping cascade
		y := d.hpf.Process(saturated)
		y = d.warmth.Process(y)
		y = d.boxCut.Process(y)
		y = d.presence.Process(y)
		y = d.deharsh.Process(y)

		// 2. Envelope follower for soft dynamics
		absY := math.Abs(y)
		if absY > d.env {
			d.env = d.attackCoeff*d.env + (1.0-d.attackCoeff)*absY
		} else {
			d.env = d.releaseCoeff*d.env + (1.0-d.releaseCoeff)*absY
		}

		// 3. Soft compressor with noise-floor gate (do not boost silence/background hiss)
		gain := 1.0
		if d.env > noiseFloor {
			gain = makeupGain
			if d.env > compThreshold {
				// Gain reduction in linear domain: (env / thresh)^(1/ratio - 1)
				over := d.env / compThreshold
				gain *= math.Pow(over, (1.0/compRatio)-1.0)
			}
		}
		y *= gain

		// 4. Soft limiter (tanh knee above 0.80 FS) to avoid hard clipping
		y = softLimitSample(y)

		sOut := int16(math.Round(y))
		pcm[i*2] = byte(sOut & 0xFF)
		pcm[i*2+1] = byte((sOut >> 8) & 0xFF)

		absOut := int(sOut)
		if absOut < 0 {
			absOut = -absOut
		}
		if absOut > maxAmp {
			maxAmp = absOut
		}
	}
	return maxAmp
}

func softLimitSample(x float64) float64 {
	if x > warmDSPKneeStart {
		return warmDSPKneeStart + warmDSPKneeRange*math.Tanh((x-warmDSPKneeStart)/warmDSPKneeRange)
	}
	if x < -warmDSPKneeStart {
		return -warmDSPKneeStart - warmDSPKneeRange*math.Tanh((-x-warmDSPKneeStart)/warmDSPKneeRange)
	}
	return x
}

// synthesizeMicroGapTail generates a smoothly decaying micro-tail from prevSample
// blended with low-level comfort noise (CNG, peak <= 12) so transient <220ms jitter gaps
// do not starve hardware playout or falsely trigger acoustic ducking (maxAmp > 50).
func synthesizeMicroGapTail(prevSample int16, cngSeed *uint32, numBytes int) ([]byte, int16) {
	numBytes = numBytes &^ 1
	if numBytes <= 0 {
		return nil, prevSample
	}
	numSamples := numBytes / 2
	out := make([]byte, numBytes)

	var seed uint32 = 0x12345678
	if cngSeed != nil {
		if *cngSeed == 0 {
			*cngSeed = 0x12345678
		}
		seed = *cngSeed
	}

	var lastOut int16
	tail := float64(prevSample)
	if prevSample >= -15 && prevSample <= 15 {
		tail *= 0.5
	}
	const tailDecay = 0.968 // ~2 ms time constant at 16 kHz -> <1% after 9 ms

	for i := 0; i < numSamples; i++ {
		tail *= tailDecay

		// LCG uniform noise in [-8, +8]
		seed = seed*1664525 + 1013904223
		noise := float64(int32((seed>>16)%17) - 8)

		val := math.Round(tail + noise)
		if val > 32767.0 {
			val = 32767.0
		} else if val < -32768.0 {
			val = -32768.0
		}
		sOut := int16(val)
		out[i*2] = byte(sOut & 0xFF)
		out[i*2+1] = byte((sOut >> 8) & 0xFF)
		lastOut = sOut
	}

	if cngSeed != nil {
		*cngSeed = seed
	}
	return out, lastOut
}

// crossfadeBoundary applies a 2.5 ms (40-sample) cosine blend between prevSample and
// the start of chunk when a discontinuous jump (> 4000) or forced transition occurs.
func crossfadeBoundary(chunk []byte, prevSample int16, forceBlend bool) int16 {
	numSamples := len(chunk) / 2
	if numSamples == 0 {
		return prevSample
	}

	firstSample := int16(chunk[0]) | (int16(chunk[1]) << 8)
	diff := int(firstSample) - int(prevSample)
	if diff < 0 {
		diff = -diff
	}

	if forceBlend || diff > 4000 {
		rampLen := 40 // 2.5 ms @ 16 kHz
		if rampLen > numSamples {
			rampLen = numSamples
		}
		prevF := float64(prevSample)
		for i := 0; i < rampLen; i++ {
			cur := float64(int16(chunk[i*2]) | (int16(chunk[i*2+1]) << 8))
			w := 0.5 * (1.0 - math.Cos(math.Pi*float64(i+1)/float64(rampLen)))
			blended := int16(math.Round(prevF*(1.0-w) + cur*w))
			chunk[i*2] = byte(blended & 0xFF)
			chunk[i*2+1] = byte((blended >> 8) & 0xFF)
		}
	}

	return int16(chunk[(numSamples-1)*2]) | (int16(chunk[(numSamples-1)*2+1]) << 8)
}

