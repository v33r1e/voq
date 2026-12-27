package voice

// 21-tap low-pass FIR anti-aliasing filter (Kaiser window beta=5.0, cutoff 3.6 kHz @ 16 kHz sample rate).
// Provides >60 dB stopband rejection above 5 kHz to eliminate aliased sibilants and metallic buzzing.
var decimateFIR = [21]int{
	5, 2, -28, -24, 73, 102, -132, -316, 184, 1260, 1844, 1260, 184, -316, -132, 102, 73, -24, -28, 2, 5,
}

// PCMBytesToInt16 converts little-endian 16-bit PCM bytes to int16 slice.
func PCMBytesToInt16(pcm []byte) []int16 {
	numSamples := len(pcm) / 2
	if numSamples == 0 {
		return nil
	}
	out := make([]int16, numSamples)
	for i := 0; i < numSamples; i++ {
		out[i] = int16(pcm[i*2]) | (int16(pcm[i*2+1]) << 8)
	}
	return out
}

// Int16ToPCMBytes converts int16 slice to little-endian 16-bit PCM bytes.
func Int16ToPCMBytes(samples []int16) []byte {
	out := make([]byte, len(samples)*2)
	for i, s := range samples {
		out[i*2] = byte(s & 0xFF)
		out[i*2+1] = byte((s >> 8) & 0xFF)
	}
	return out
}

// Downsample16kTo8k converts 16kHz S16LE PCM bytes to 8kHz int16 samples
// using an anti-aliasing half-band FIR low-pass filter.
func Downsample16kTo8k(pcm16k []byte) []int16 {
	inSamples := PCMBytesToInt16(pcm16k)
	return Downsample16kTo8kSamples(inSamples)
}

// Downsample16kTo8kSamples decimates 16kHz int16 samples to 8kHz int16 samples.
func Downsample16kTo8kSamples(in []int16) []int16 {
	nIn := len(in)
	if nIn < 2 {
		return nil
	}
	nOut := nIn / 2
	out := make([]int16, nOut)

	for i := 0; i < nOut; i++ {
		center := i * 2
		sum := 0
		for tap := -10; tap <= 10; tap++ {
			coeff := decimateFIR[tap+10]
			idx := center + tap
			if idx < 0 {
				idx = 0
			} else if idx >= nIn {
				idx = nIn - 1
			}
			sum += int(in[idx]) * coeff
		}
		val := (sum + 2048) >> 12
		if val > 32767 {
			val = 32767
		} else if val < -32768 {
			val = -32768
		}
		out[i] = int16(val)
	}
	return out
}

// Upsample8kTo16k interpolates 8kHz int16 samples to 16kHz S16LE PCM bytes
// using a 4-tap cubic FIR reconstruction filter to preserve speech harmonics.
func Upsample8kTo16k(pcm8k []int16) []byte {
	outSamples := Upsample8kTo16kSamples(pcm8k)
	return Int16ToPCMBytes(outSamples)
}

// Upsample8kTo16kSamples interpolates 8kHz int16 samples to 16kHz int16 samples.
func Upsample8kTo16kSamples(in []int16) []int16 {
	nIn := len(in)
	if nIn == 0 {
		return nil
	}
	out := make([]int16, nIn*2)

	for i := 0; i < nIn; i++ {
		// Even sample: original sample preserved
		out[i*2] = in[i]

		// Odd sample: 4-tap FIR interpolation [-1, 9, 9, -1] / 16
		im1 := i - 1
		if im1 < 0 {
			im1 = 0
		}
		ip1 := i + 1
		if ip1 >= nIn {
			ip1 = nIn - 1
		}
		ip2 := i + 2
		if ip2 >= nIn {
			ip2 = nIn - 1
		}

		s0 := int(in[im1])
		s1 := int(in[i])
		s2 := int(in[ip1])
		s3 := int(in[ip2])

		val := (-s0 + 9*s1 + 9*s2 - s3 + 8) >> 4
		if val > 32767 {
			val = 32767
		} else if val < -32768 {
			val = -32768
		}
		out[i*2+1] = int16(val)
	}
	return out
}
