package voice

import (
	"math"
)

// CodecEModelProfile holds ITU-T G.113 / G.107 equipment impairment parameters for a speech codec.
type CodecEModelProfile struct {
	Name string
	Ie   float64 // Intrinsic equipment impairment factor under 0% loss (lower is better, G.711=0)
	Bpl  float64 // Packet Loss Robustness factor (higher is more resilient to loss)
}

var (
	// ProfileADPCM models 64 kbps ADPCM VoIP transmission
	ProfileADPCM = CodecEModelProfile{Name: "adpcm", Ie: 7.0, Bpl: 15.0}

	// ProfileCodec2 models 1200 bps Codec2 vocoder transmission (very high packet loss robustness)
	ProfileCodec2 = CodecEModelProfile{Name: "codec2", Ie: 16.0, Bpl: 32.0}

	// ProfileRawPCM models uncompressed 16-bit PCM / G.711
	ProfileRawPCM = CodecEModelProfile{Name: "pcm", Ie: 0.0, Bpl: 4.3}
)

// EModelResult holds the computed ITU-T G.107 transmission rating components.
type EModelResult struct {
	RFactor float64 // Transmission Rating factor R (0 to 100)
	MOS     float64 // Mean Opinion Score MOS_CQE (1.0 to 4.5)
	R0      float64 // Basic Signal-to-Noise ratio
	Is      float64 // Simultaneous impairment factor
	Id      float64 // Delay impairment factor (mouth-to-ear delay penalty)
	IeEff   float64 // Effective equipment impairment factor (codec + packet loss)
	A       float64 // Advantage factor (user tolerance for Tor onion routing)
	Quality string  // Qualitative user satisfaction tier
}

// ComputeEModel calculates the ITU-T G.107 R-factor and MOS score.
//
// Parameters:
//   - oneWayDelayMs: One-way mouth-to-ear latency in milliseconds (Ta)
//   - packetLossPct: Packet loss percentage (0.0 to 100.0)
//   - burstRatio: Ratio of average burst length (1.0 = random independent loss, >1.0 = bursty)
//   - codec: "adpcm", "codec2", or "pcm"
//   - isTor: True if routed over Tor (applies Advantage Factor A=10 for anonymity network)
func ComputeEModel(oneWayDelayMs float64, packetLossPct float64, burstRatio float64, codec string, isTor bool) EModelResult {
	if oneWayDelayMs < 0 {
		oneWayDelayMs = 0
	}
	if packetLossPct < 0 {
		packetLossPct = 0
	}
	if packetLossPct > 100 {
		packetLossPct = 100
	}
	if burstRatio < 1.0 {
		burstRatio = 1.0
	}

	// 1. Basic Signal-to-Noise Ratio (ITU-T G.107 default)
	r0 := 93.2

	// 2. Simultaneous Impairment (quantization noise, vocal sidetone)
	is := 1.4

	// 3. Delay Impairment factor Id (ITU-T G.107 Section 7.3)
	// For Ta <= 100ms, delay is virtually imperceptible (Idd = 0).
	// For Ta > 100ms, conversational turn-taking collision grows logarithmically.
	var id float64
	if oneWayDelayMs > 100.0 {
		x := math.Log(oneWayDelayMs/100.0) / math.Log(2.0)
		x6 := math.Pow(x, 6.0)
		term1 := math.Pow(1.0+x6, 1.0/6.0)
		term2 := 3.0 * math.Pow(1.0+math.Pow(x/3.0, 6.0), 1.0/6.0)
		idd := 25.0 * (term1 - term2 + 2.0)
		if idd < 0 {
			idd = 0
		}
		id = idd
	}

	// 4. Effective Equipment Impairment factor Ie,eff (ITU-T G.107 Section 7.4)
	profile := ProfileADPCM
	switch codec {
	case "codec2", "codec2_1200":
		profile = ProfileCodec2
	case "pcm", "raw":
		profile = ProfileRawPCM
	}

	ieEff := profile.Ie
	if packetLossPct > 0.0 {
		lossDenominator := packetLossPct + (profile.Bpl / burstRatio)
		if lossDenominator > 0 {
			lossImpact := (95.0 - profile.Ie) * (packetLossPct / lossDenominator)
			ieEff = profile.Ie + lossImpact
		}
	}
	if ieEff > 95.0 {
		ieEff = 95.0
	}

	// 5. Advantage Factor A (ITU-T G.107 Table 1)
	// Conventional wireline VoIP: A = 0
	// Tor Onion Routing (equivalent to cellular/satellite multi-hop tolerance): A = 10.0
	var a float64
	if isTor {
		a = 10.0
	}

	// 6. Overall Transmission Rating Factor R
	r := r0 - is - id - ieEff + a
	if r < 0.0 {
		r = 0.0
	}
	if r > 100.0 {
		r = 100.0
	}

	// 7. Map R to MOS_CQE (ITU-T G.107 Section 7.6)
	var mos float64
	if r <= 0.0 {
		mos = 1.0
	} else if r >= 100.0 {
		mos = 4.5
	} else {
		mos = 1.0 + 0.035*r + r*(r-60.0)*(100.0-r)*(7.0e-6)
		if mos < 1.0 {
			mos = 1.0
		}
		if mos > 4.5 {
			mos = 4.5
		}
	}

	// 8. Quality Tier Classification
	var tier string
	switch {
	case r >= 90.0:
		tier = "Very Satisfied (Toll Quality)"
	case r >= 80.0:
		tier = "Satisfied (Commercial VoIP)"
	case r >= 70.0:
		tier = "Acceptable (Some Dissatisfaction)"
	case r >= 60.0:
		tier = "Poor (Many Dissatisfied)"
	default:
		tier = "Unacceptable"
	}

	return EModelResult{
		RFactor: r,
		MOS:     mos,
		R0:      r0,
		Is:      is,
		Id:      id,
		IeEff:   ieEff,
		A:       a,
		Quality: tier,
	}
}
