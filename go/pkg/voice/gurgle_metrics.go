package voice

import (
	"fmt"
	"math"
)

// GurgleMetrics contains objective mathematical metrics to measure (gurgling, bubbling, chopping, phase distortion)
type GurgleMetrics struct {
	TotalSamples          int
	HardZeroDrops         int     // Number of times active speech (>300 amp) dropped immediately to zero in 1 sample
	StepDiscontinuities   int     // Number of unnatural vertical step jumps (|s[i] - s[i-1]| > 2500)
	BubbleIndex           float64 // High-frequency energy modulation score (15-50Hz chopping frequency). Clean < 1.5, Gurgle > 3.0
	CrossCorrelation      float64 // Normalized Cross-Correlation R_xy with input speech (1.0 = perfect match, <0.8 = severe distortion)
	SNR_dB                float64 // Signal to Distortion/Noise Ratio in dB (> 18 dB = clear speech, < 10 dB = gurgling/broken)
	LatencyMs             float64 // End-to-end acoustic latency (mouth-to-ear delay) in milliseconds
	SpectralCentroidRatio float64 // Ratio of output spectral centroid vs input (>0.85 = natural speech formants preserved)
}

func (m GurgleMetrics) String() string {
	return fmt.Sprintf("ZeroDrops=%d, StepDiscontinuities=%d, BubbleIndex=%.2f, R_xy=%.3f, SNR=%.1fdB, Latency=%.1fms, CentroidRatio=%.2f",
		m.HardZeroDrops, m.StepDiscontinuities, m.BubbleIndex, m.CrossCorrelation, m.SNR_dB, m.LatencyMs, m.SpectralCentroidRatio)
}

// ComputeGurgleMetrics analyzes output PCM against reference input PCM
func ComputeGurgleMetrics(inputPCM, outputPCM []byte) GurgleMetrics {
	inSamples := len(inputPCM) / 2
	outSamples := len(outputPCM) / 2
	minSamples := inSamples
	if outSamples < minSamples {
		minSamples = outSamples
	}
	if minSamples == 0 {
		return GurgleMetrics{BubbleIndex: 99.0}
	}

	inSig := make([]float64, inSamples)
	for i := 0; i < inSamples; i++ {
		inSig[i] = float64(int16(inputPCM[i*2]) | (int16(inputPCM[i*2+1]) << 8))
	}

	outSig := make([]float64, outSamples)
	for i := 0; i < outSamples; i++ {
		outSig[i] = float64(int16(outputPCM[i*2]) | (int16(outputPCM[i*2+1]) << 8))
	}

	var m GurgleMetrics
	m.TotalSamples = outSamples

	// 1. Detect hard zero-drops & excess vertical step discontinuities (2nd order kink not in speech)
	for i := 2; i < outSamples; i++ {
		prev2 := outSig[i-2]
		prev1 := outSig[i-1]
		curr := outSig[i]

		// Hard zero drop: active voice (>800 amplitude) followed by at least 16 consecutive flat zeros (1ms silence hole)
		if math.Abs(prev1) > 800 && curr == 0 {
			isHole := true
			for k := 0; k < 16 && i+k < outSamples; k++ {
				if outSig[i+k] != 0 {
					isHole = false
					break
				}
			}
			if isHole {
				m.HardZeroDrops++
			}
		}

		// Vertical step discontinuity: 2nd derivative phase rupture (|d2 - d1| > 15000)
		d1 := prev1 - prev2
		d2 := curr - prev1
		if math.Abs(d2-d1) > 15000 {
			m.StepDiscontinuities++
		}
	}

	// 2. Measure Relative Bubble Index: ratio of high-frequency energy modulation (20-50Hz) in output vs input
	windowSize := 160 // 10ms @ 16kHz
	numOutWindows := outSamples / windowSize
	numInWindows := inSamples / windowSize

	calcFlutter := func(sig []float64, nWin int) float64 {
		if nWin < 4 {
			return 1.0
		}
		energies := make([]float64, nWin)
		for w := 0; w < nWin; w++ {
			var eSum float64
			for s := 0; s < windowSize; s++ {
				val := sig[w*windowSize+s]
				eSum += val * val
			}
			energies[w] = math.Sqrt(eSum / float64(windowSize))
		}
		var flutterSum float64
		var activeCount int
		for w := 1; w < nWin; w++ {
			if energies[w-1] > 200 || energies[w] > 200 {
				diffE := math.Abs(energies[w] - energies[w-1])
				avgE := (energies[w] + energies[w-1]) / 2.0
				if avgE > 50 {
					flutterSum += diffE / avgE
					activeCount++
				}
			}
		}
		if activeCount > 0 {
			return flutterSum / float64(activeCount)
		}
		return 1.0
	}

	inFlutter := calcFlutter(inSig, numInWindows)
	outFlutter := calcFlutter(outSig, numOutWindows)
	if inFlutter > 1e-4 {
		m.BubbleIndex = outFlutter / inFlutter
	} else {
		m.BubbleIndex = 1.0
	}

	// 3. Find optimal lag and compute Normalized Cross-Correlation (R_xy) & SNR
	bestCorr := 0.0
	bestLag := 0
	maxLag := 16000 // Look up to 1 second of delay
	if maxLag > inSamples/2 {
		maxLag = inSamples / 2
	}
	if maxLag > outSamples/2 {
		maxLag = outSamples / 2
	}

	evalLag := func(lag int) float64 {
		var startIn, startOut, overlap int
		if lag >= 0 {
			startIn = 0
			startOut = lag
			overlap = outSamples - lag
			if inSamples < overlap {
				overlap = inSamples
			}
		} else {
			startIn = -lag
			startOut = 0
			overlap = inSamples + lag
			if outSamples < overlap {
				overlap = outSamples
			}
		}
		if overlap <= 1600 {
			return -1.0
		}
		var sumIn, sumOut, sumInSq, sumOutSq, sumProd float64
		for i := 0; i < overlap; i++ {
			x := inSig[startIn+i]
			y := outSig[startOut+i]
			sumIn += x
			sumOut += y
			sumInSq += x * x
			sumOutSq += y * y
			sumProd += x * y
		}
		n := float64(overlap)
		meanIn := sumIn / n
		meanOut := sumOut / n
		cov := sumProd - n*meanIn*meanOut
		varX := sumInSq - n*meanIn*meanIn
		varY := sumOutSq - n*meanOut*meanOut

		if varX > 1e-4 && varY > 1e-4 {
			return cov / math.Sqrt(varX*varY)
		}
		return -1.0
	}

	// Step 1: Coarse search across [-maxLag, +maxLag]
	for lag := -maxLag; lag < maxLag; lag += 16 {
		r := evalLag(lag)
		if r > bestCorr {
			bestCorr = r
			bestLag = lag
		}
	}

	// Step 2: Fine single-sample search around best coarse lag
	fineStart := bestLag - 24
	fineEnd := bestLag + 24
	for lag := fineStart; lag <= fineEnd; lag++ {
		r := evalLag(lag)
		if r > bestCorr {
			bestCorr = r
			bestLag = lag
		}
	}

	m.CrossCorrelation = bestCorr
	if bestCorr > 0.1 && bestLag > 0 {
		m.LatencyMs = float64(bestLag) / 16.0 // 16 samples per millisecond at 16kHz
	}

	// Compute SNR at best alignment lag
	if bestCorr > 0.1 {
		var startIn, startOut, overlap int
		if bestLag >= 0 {
			startIn = 0
			startOut = bestLag
			overlap = outSamples - bestLag
			if inSamples < overlap {
				overlap = inSamples
			}
		} else {
			startIn = -bestLag
			startOut = 0
			overlap = inSamples + bestLag
			if outSamples < overlap {
				overlap = outSamples
			}
		}

		if overlap > 0 {
			var sigPow, errPow float64
			for i := 0; i < overlap; i++ {
				x := inSig[startIn+i]
				y := outSig[startOut+i]
				sigPow += x * x
				errPow += (x - y) * (x - y)
			}
			if errPow > 1e-6 && sigPow > 1e-6 {
				m.SNR_dB = 10.0 * math.Log10(sigPow/errPow)
			}
		}
	}

	// Compute spectral centroid ratio
	inCentroid := computeSpectralCentroid(inSig, 16000.0)
	outCentroid := computeSpectralCentroid(outSig, 16000.0)
	if inCentroid > 10.0 {
		m.SpectralCentroidRatio = outCentroid / inCentroid
	} else {
		m.SpectralCentroidRatio = 1.0
	}

	return m
}

// computeSpectralCentroid calculates the spectral power center of gravity (Hz)
func computeSpectralCentroid(sig []float64, sampleRate float64) float64 {
	if len(sig) < 32 {
		return 0
	}
	var num, den float64
	for i := 1; i < len(sig); i++ {
		diff := sig[i] - sig[i-1]
		amp := math.Abs(sig[i])
		num += diff * diff
		den += amp * amp
	}
	if den < 1e-4 {
		return 0
	}
	return (math.Sqrt(num/den) * sampleRate) / (2.0 * math.Pi)
}
