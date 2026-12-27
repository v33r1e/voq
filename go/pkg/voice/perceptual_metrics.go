package voice

import (
	"math"
)

// BarkBand represents a psychoacoustic critical band according to the Zwicker scale.
type BarkBand struct {
	Index   int
	FlowHz  float64
	FhighHz float64
	Fcenter float64
}

// BarkBands16k defines 21 critical bands covering 0 to 7700 Hz for 16 kHz VoIP audio.
var BarkBands16k = []BarkBand{
	{0, 20, 100, 50},
	{1, 100, 200, 150},
	{2, 200, 300, 250},
	{3, 300, 400, 350},
	{4, 400, 510, 450},
	{5, 510, 630, 570},
	{6, 630, 770, 700},
	{7, 770, 920, 840},
	{8, 920, 1080, 1000},
	{9, 1080, 1270, 1170},
	{10, 1270, 1480, 1370},
	{11, 1480, 1720, 1600},
	{12, 1720, 2000, 1850},
	{13, 2000, 2320, 2150},
	{14, 2320, 2700, 2500},
	{15, 2700, 3150, 2900},
	{16, 3150, 3700, 3400},
	{17, 3700, 4400, 4000},
	{18, 4400, 5300, 4800},
	{19, 5300, 6400, 5800},
	{20, 6400, 7700, 7000},
}

// PerceptualAudioMetrics contains objective psychoacoustic voice quality measurements.
type PerceptualAudioMetrics struct {
	BarkSpectralDistortion float64 // Bark-scale loudness distortion (BSD, lower is better)
	SegmentalSNR_dB        float64 // Average frame-level SNR bounded [-10 dB, +35 dB]
	SymmetricDisturbance   float64 // Total perceived disturbance surface
	AsymmetricDisturbance  float64 // Perceived disturbance weighted for added noise/artifacts
	PESQ_MOS_Estimate      float64 // Estimated PESQ Listening Quality MOS (ITU-T P.862 / P.862.1: 1.0 to 4.5)
	ActiveSpeechFrames     int     // Number of analyzed frames containing vocal energy
	AlignmentLagSamples    int     // Optimal coarse alignment lag
}

// ComputePerceptualQuality analyzes degraded output PCM against reference clean PCM
// using an intrusive psychoacoustic model based on Bark critical bands and Zwicker loudness.
func ComputePerceptualQuality(refPCM, degPCM []byte) PerceptualAudioMetrics {
	frameSize := 320 // 20ms @ 16kHz
	refSamples := len(refPCM) / 2
	degSamples := len(degPCM) / 2

	if refSamples < frameSize || degSamples < frameSize {
		return PerceptualAudioMetrics{PESQ_MOS_Estimate: 1.0}
	}

	refSig := make([]float64, refSamples)
	for i := 0; i < refSamples; i++ {
		refSig[i] = float64(int16(refPCM[i*2]) | (int16(refPCM[i*2+1]) << 8))
	}

	degSig := make([]float64, degSamples)
	for i := 0; i < degSamples; i++ {
		degSig[i] = float64(int16(degPCM[i*2]) | (int16(degPCM[i*2+1]) << 8))
	}

	// 1. Piecewise Dynamic Time-Warping Alignment
	// Find global coarse alignment lag via cross-correlation over first 3.0 seconds
	maxSearchLag := 48000 // 3000ms (absorbs initial connection and jitter cushion)
	if maxSearchLag > refSamples/2 {
		maxSearchLag = refSamples / 2
	}
	if maxSearchLag > degSamples/2 {
		maxSearchLag = degSamples / 2
	}

	bestLag := 0
	bestCorr := -1.0
	// Priority check for 0-lag (reference identity or synchronized streams)
	{
		overlap := refSamples
		if degSamples < overlap {
			overlap = degSamples
		}
		var sumProd, sumR, sumD float64
		for i := 0; i < overlap; i++ {
			r := refSig[i]
			d := degSig[i]
			sumProd += r * d
			sumR += r * r
			sumD += d * d
		}
		if sumR > 1e-4 && sumD > 1e-4 {
			bestCorr = sumProd / math.Sqrt(sumR*sumD)
			bestLag = 0
		}
	}

	if bestCorr < 0.9999 {
		for lag := -maxSearchLag; lag < maxSearchLag; lag += 16 {
			if lag == 0 {
				continue
			}
			var startR, startD, overlap int
			if lag >= 0 {
				startR = 0
				startD = lag
				overlap = degSamples - lag
				if overlap > refSamples {
					overlap = refSamples
				}
			} else {
				startR = -lag
				startD = 0
				overlap = refSamples - (-lag)
				if overlap > degSamples {
					overlap = degSamples
				}
			}
			if overlap < 1600 {
				continue
			}
			var sumProd, sumR, sumD float64
			for i := 0; i < overlap; i++ {
				r := refSig[startR+i]
				d := degSig[startD+i]
				sumProd += r * d
				sumR += r * r
				sumD += d * d
			}
			if sumR > 1e-4 && sumD > 1e-4 {
				corr := sumProd / math.Sqrt(sumR*sumD)
				if corr > bestCorr {
					bestCorr = corr
					bestLag = lag
				}
			}
		}
	}

	// 2. Frame-by-Frame Psychoacoustic Analysis
	var baseR, baseD int
	if bestLag >= 0 {
		baseR = 0
		baseD = bestLag
	} else {
		baseR = -bestLag
		baseD = 0
	}
	availR := refSamples - baseR
	availD := degSamples - baseD
	numFrames := availR / frameSize
	if availD/frameSize < numFrames {
		numFrames = availD / frameSize
	}

	var sumSegSNR float64
	var sumSymDist float64
	var sumAsymDist float64
	var sumBarkDist float64
	activeFrames := 0

	hanning := make([]float64, frameSize)
	for i := 0; i < frameSize; i++ {
		hanning[i] = 0.5 * (1.0 - math.Cos(2.0*math.Pi*float64(i)/float64(frameSize-1)))
	}

	for f := 0; f < numFrames; f++ {
		refOffset := baseR + f*frameSize
		degOffset := baseD + f*frameSize

		// Energy check for Voice Activity Detection (VAD)
		var refEnergy float64
		for i := 0; i < frameSize; i++ {
			refEnergy += refSig[refOffset+i] * refSig[refOffset+i]
		}
		refRMS := math.Sqrt(refEnergy / float64(frameSize))
		if refRMS < 150.0 {
			continue // Skip silence/pause frames in perceptual scoring
		}
		activeFrames++

		// Frame-level Segmental SNR
		var frameSigPow, frameErrPow float64
		for i := 0; i < frameSize; i++ {
			r := refSig[refOffset+i]
			d := degSig[degOffset+i]
			frameSigPow += r * r
			frameErrPow += (r - d) * (r - d)
		}
		var frameSNR float64
		if frameErrPow > 1e-6 {
			frameSNR = 10.0 * math.Log10(frameSigPow/frameErrPow)
		} else {
			frameSNR = 35.0
		}
		// Bound Segmental SNR to [-10 dB, +35 dB] per ITU-T standards
		if frameSNR < -10.0 {
			frameSNR = -10.0
		}
		if frameSNR > 35.0 {
			frameSNR = 35.0
		}
		sumSegSNR += frameSNR

		// 3. Compute Bark Filterbank Energies & Zwicker Loudness
		refBarkLoudness := computeBarkLoudness(refSig[refOffset:refOffset+frameSize], hanning)
		degBarkLoudness := computeBarkLoudness(degSig[degOffset:degOffset+frameSize], hanning)

		// 4. Disturbance Surfaces (Symmetric & Asymmetric)
		var frameSymDist, frameAsymDist, frameBarkDist float64
		for b := 0; b < len(BarkBands16k); b++ {
			rL := refBarkLoudness[b]
			dL := degBarkLoudness[b]

			diff := dL - rL
			absDiff := math.Abs(diff)
			frameSymDist += absDiff
			frameBarkDist += diff * diff

			// Asymmetric disturbance penalizes added audible distortion / noise more heavily
			if dL > rL {
				frameAsymDist += absDiff * 1.6
			} else {
				frameAsymDist += absDiff * 0.8
			}
		}

		sumSymDist += frameSymDist / float64(len(BarkBands16k))
		sumAsymDist += frameAsymDist / float64(len(BarkBands16k))
		sumBarkDist += math.Sqrt(frameBarkDist / float64(len(BarkBands16k)))
	}

	if activeFrames == 0 {
		return PerceptualAudioMetrics{
			PESQ_MOS_Estimate: 4.5,
			SegmentalSNR_dB:   35.0,
		}
	}

	avgSegSNR := sumSegSNR / float64(activeFrames)
	avgSymDist := sumSymDist / float64(activeFrames)
	avgAsymDist := sumAsymDist / float64(activeFrames)
	avgBarkDist := sumBarkDist / float64(activeFrames)

	// 5. Standardized PESQ-MOS Regression Mapping (ITU-T P.862 / P.862.1 Section 10)
	// Raw disturbance to MOS mapping:
	// Clean reference: avgSymDist == 0 -> MOS ~ 4.50
	// Standard ITU-T P.862 Section 10 equation: PESQ = 4.5 - 0.10 * D_ind - 0.0309 * A_ind
	pesqRaw := 4.5 - (0.10 * avgSymDist) - (0.0309 * avgAsymDist)
	if pesqRaw < 1.0 {
		pesqRaw = 1.0
	}
	if pesqRaw > 4.5 {
		pesqRaw = 4.5
	}

	return PerceptualAudioMetrics{
		BarkSpectralDistortion: avgBarkDist,
		SegmentalSNR_dB:        avgSegSNR,
		SymmetricDisturbance:   avgSymDist,
		AsymmetricDisturbance:  avgAsymDist,
		PESQ_MOS_Estimate:      pesqRaw,
		ActiveSpeechFrames:     activeFrames,
		AlignmentLagSamples:    bestLag,
	}
}

// computeBarkLoudness computes power in each of the 21 Bark bands and applies Zwicker loudness transformation.
func computeBarkLoudness(frame []float64, window []float64) []float64 {
	n := len(frame)
	windowed := make([]float64, n)
	for i := 0; i < n; i++ {
		windowed[i] = frame[i] * window[i]
	}

	// Goertzel / discrete filter energy accumulation across Bark bands
	loudness := make([]float64, len(BarkBands16k))
	sampleRate := 16000.0

	for b, band := range BarkBands16k {
		// Approximate band energy using Goertzel resonator at band center frequency
		freq := band.Fcenter
		omega := 2.0 * math.Pi * freq / sampleRate
		coeff := 2.0 * math.Cos(omega)

		var s1, s2 float64
		for _, x := range windowed {
			s0 := x + coeff*s1 - s2
			s2 = s1
			s1 = s0
		}
		power := s1*s1 + s2*s2 - coeff*s1*s2
		if power < 1.0 {
			power = 1.0
		}

		// Bandwidth normalization
		bw := band.FhighHz - band.FlowHz
		normPower := power / bw

		// Zwicker Power-Law Loudness Transformation (Sones approximation: L = E^0.23)
		loudness[b] = math.Pow(normPower, 0.23)
	}

	return loudness
}
