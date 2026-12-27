package voice

import "nostr_bbs/pkg/voice/codec2"

// IMA / DVI4 ADPCM Audio Codec (ITU Standard)
// Compresses 16-bit 16kHz Linear PCM (32 kB/s) to 4-bit ADPCM (8 kB/s) - 4x bandwidth reduction.

const (
	// CodecRawPCM specifies uncompressed 16-bit 16kHz Linear PCM payload.
	CodecRawPCM byte = 0x01
	// CodecADPCM specifies 4-bit IMA/DVI4 ADPCM compressed payload.
	CodecADPCM byte = 0x02
	// CodecCodec2 specifies Codec2 compressed payload.
	CodecCodec2 byte = 0x03
)

// indexTable provides step index adjustment deltas based on 4-bit ADPCM nibbles.
var indexTable = [16]int{
	-1, -1, -1, -1, 2, 4, 6, 8,
	-1, -1, -1, -1, 2, 4, 6, 8,
}

// stepTable contains the standard 89 quantizer step sizes for IMA ADPCM.
var stepTable = [89]int{
	7, 8, 9, 10, 11, 12, 13, 14, 16, 17,
	19, 21, 23, 25, 28, 31, 34, 37, 41, 45,
	50, 55, 60, 66, 73, 80, 88, 97, 107, 118,
	130, 143, 157, 173, 190, 209, 230, 253, 279, 307,
	337, 371, 408, 449, 494, 544, 598, 658, 724, 796,
	876, 963, 1060, 1166, 1282, 1411, 1552, 1707, 1878, 2066,
	2272, 2499, 2749, 3024, 3327, 3660, 4026, 4428, 4871, 5358,
	5894, 6484, 7132, 7845, 8630, 9493, 10442, 11487, 12635, 13899,
	15289, 16818, 18500, 20350, 22385, 24623, 27086, 29794, 32767,
}

// encodeADPCMSample encodes a single 16-bit PCM sample into a 4-bit ADPCM nibble,
// updating the predictor and step index in place.
func encodeADPCMSample(sample int16, predicted *int, index *int) byte {
	pred := *predicted
	idx := *index
	if idx < 0 {
		idx = 0
	} else if idx > 88 {
		idx = 88
	}
	step := stepTable[idx]
	diff := int(sample) - pred
	sign := 0
	if diff < 0 {
		sign = 8
		diff = -diff
	}
	delta := 0
	vpdiff := step >> 3
	if diff >= step {
		delta |= 4
		diff -= step
		vpdiff += step
	}
	step >>= 1
	if diff >= step {
		delta |= 2
		diff -= step
		vpdiff += step
	}
	step >>= 1
	if diff >= step {
		delta |= 1
		vpdiff += step
	}
	if sign != 0 {
		pred -= vpdiff
	} else {
		pred += vpdiff
	}
	if pred > 32767 {
		pred = 32767
	} else if pred < -32768 {
		pred = -32768
	}
	idx += indexTable[(delta|sign)&0x0F]
	if idx < 0 {
		idx = 0
	} else if idx > 88 {
		idx = 88
	}
	*predicted = pred
	*index = idx
	return byte(delta | sign)
}

// decodeADPCMSample reconstructs a 16-bit PCM sample from a 4-bit ADPCM nibble,
// updating the predictor and step index in place.
func decodeADPCMSample(delta byte, predicted *int, index *int) int16 {
	pred := *predicted
	idx := *index
	if idx < 0 {
		idx = 0
	} else if idx > 88 {
		idx = 88
	}
	step := stepTable[idx]
	vpdiff := step >> 3
	if (delta & 4) != 0 {
		vpdiff += step
	}
	if (delta & 2) != 0 {
		vpdiff += (step >> 1)
	}
	if (delta & 1) != 0 {
		vpdiff += (step >> 2)
	}
	if (delta & 8) != 0 {
		pred -= vpdiff
	} else {
		pred += vpdiff
	}
	if pred > 32767 {
		pred = 32767
	} else if pred < -32768 {
		pred = -32768
	}
	idx += indexTable[delta&0x0F]
	if idx < 0 {
		idx = 0
	} else if idx > 88 {
		idx = 88
	}
	*predicted = pred
	*index = idx
	return int16(pred)
}

// EncodePCMToRawPCM wraps 16-bit little-endian mono PCM samples with CodecRawPCM header for lossless fidelity.
func EncodePCMToRawPCM(pcm []byte) []byte {
	if len(pcm) == 0 {
		return nil
	}
	out := make([]byte, 1+len(pcm))
	out[0] = CodecRawPCM
	copy(out[1:], pcm)
	return out
}

// EncodePCMToADPCM encodes 16-bit little-endian mono PCM samples to 4-bit ADPCM with header.
func EncodePCMToADPCM(pcm []byte) []byte {
	return EncodePCMToADPCMWithState(pcm, nil, nil)
}

// EncodePCMToADPCMWithState encodes PCM to 4-bit ADPCM, optionally continuing from previous predictor state.
func EncodePCMToADPCMWithState(pcm []byte, statePred *int, stateIndex *int) []byte {
	numSamples := len(pcm) / 2
	if numSamples == 0 {
		return nil
	}
	firstSample := int16(pcm[0]) | (int16(pcm[1]) << 8)

	predicted := int(firstSample)
	index := 0

	if statePred != nil && stateIndex != nil && *stateIndex >= 0 && *stateIndex <= 88 {
		predicted = *statePred
		index = *stateIndex
	} else {
		// Calculate optimal initial step index based on signal amplitude to prevent boundary distortion
		absSamp := int(firstSample)
		if absSamp < 0 {
			absSamp = -absSamp
		}
		for index < 88 && stepTable[index] < absSamp/6 {
			index++
		}
	}

	// Header: 1 byte codec ID, 2 bytes initial sample, 1 byte initial index
	out := make([]byte, 4+numSamples/2)
	out[0] = CodecADPCM
	out[1] = byte(predicted & 0xFF)
	out[2] = byte((predicted >> 8) & 0xFF)
	out[3] = byte(index & 0xFF)

	outPos := 4
	for i := 0; i < numSamples-1; i += 2 {
		s1 := int16(pcm[(i)*2]) | (int16(pcm[(i)*2+1]) << 8)
		nibble1 := encodeADPCMSample(s1, &predicted, &index)

		s2 := int16(pcm[(i+1)*2]) | (int16(pcm[(i+1)*2+1]) << 8)
		nibble2 := encodeADPCMSample(s2, &predicted, &index)

		out[outPos] = (nibble2 << 4) | (nibble1 & 0x0F)
		outPos++
	}

	if statePred != nil && stateIndex != nil {
		*statePred = predicted
		*stateIndex = index
	}

	return out
}

// ADPCMEncoderState maintains continuous predictor and step index state
// across successive audio packets to eliminate boundary distortion and popping.
type ADPCMEncoderState struct {
	hasState  bool
	predicted int
	index     int
}

// Encode encodes PCM samples into ADPCM using the persistent predictor state.
func (s *ADPCMEncoderState) Encode(pcm []byte) []byte {
	if !s.hasState {
		out := EncodePCMToADPCMWithState(pcm, &s.predicted, &s.index)
		s.hasState = true
		return out
	}
	return EncodePCMToADPCMWithState(pcm, &s.predicted, &s.index)
}

// Reset clears the predictor and step index state back to initial.
func (s *ADPCMEncoderState) Reset() {
	s.hasState = false
	s.predicted = 0
	s.index = 0
}

// DecodeAudioChunk decodes an audio payload (either ADPCM or raw PCM) to 16-bit little-endian PCM.
func DecodeAudioChunk(payload []byte) []byte {
	if len(payload) == 0 {
		return nil
	}
	if payload[0] == CodecADPCM && len(payload) >= 4 {
		initSample := int16(payload[1]) | (int16(payload[2]) << 8)
		initIndex := int(payload[3])
		if initIndex > 88 {
			initIndex = 88
		}
		if initIndex < 0 {
			initIndex = 0
		}
		predicted := int(initSample)
		index := initIndex

		encodedData := payload[4:]
		numSamples := len(encodedData) * 2
		out := make([]byte, numSamples*2)

		outPos := 0

		for _, b := range encodedData {
			nibble1 := b & 0x0F
			nibble2 := (b >> 4) & 0x0F

			s1 := decodeADPCMSample(nibble1, &predicted, &index)
			out[outPos] = byte(s1 & 0xFF)
			out[outPos+1] = byte((s1 >> 8) & 0xFF)
			outPos += 2

			s2 := decodeADPCMSample(nibble2, &predicted, &index)
			out[outPos] = byte(s2 & 0xFF)
			out[outPos+1] = byte((s2 >> 8) & 0xFF)
			outPos += 2
		}
		return out
	} else if payload[0] == CodecRawPCM && len(payload) > 1 {
		return payload[1:]
	}
	// Fallback for legacy uncompressed PCM without header
	return payload
}

// DecodeVoicePayload decodes an audio payload based on the in-band codec flag
// (VoiceCodecPCM16, VoiceCodecCodec2_2400, VoiceCodecCodec2_1200 or VoiceCodecADPCM).
// If decoded from Codec2 (8kHz), it is automatically upsampled to 16kHz S16LE PCM.
func DecodeVoicePayload(payload []byte, codecType byte, c2Dec *codec2.Decoder, opusDec ...*OpusDecoder) []byte {
	if len(payload) == 0 {
		return nil
	}
	if codecType == VoiceCodecOpus {
		var dec *OpusDecoder
		if len(opusDec) > 0 && opusDec[0] != nil {
			dec = opusDec[0]
		} else {
			dec, _ = NewOpusDecoder(16000, 1)
			if dec != nil {
				defer dec.Close()
			}
		}
		if dec != nil {
			samples, err := dec.Decode(payload, 1920)
			if err == nil && len(samples) > 0 {
				return samples
			}
		}
		return nil
	}
	if codecType == VoiceCodecPCM16 {
		res := make([]byte, len(payload))
		copy(res, payload)
		return res
	}
	if codecType == VoiceCodecCodec2_1200 || codecType == VoiceCodecCodec2_2400 {
		mode := codec2.Mode1200
		if codecType == VoiceCodecCodec2_2400 {
			mode = codec2.Mode2400
		}
		if c2Dec != nil {
			samples8k := c2Dec.Decode(payload)
			if len(samples8k) > 0 {
				return Upsample8kTo16k(samples8k)
			}
			return nil
		}
		tmpDec, err := codec2.NewDecoder(mode)
		if err == nil {
			defer tmpDec.Close()
			samples8k := tmpDec.Decode(payload)
			if len(samples8k) > 0 {
				return Upsample8kTo16k(samples8k)
			}
		}
		return nil
	}
	return DecodeAudioChunk(payload)
}

// NewCodec2Encoder initializes a Codec2 speech encoder for the specified codec mode.
func NewCodec2Encoder(codecType byte) (*codec2.Encoder, error) {
	mode := codec2.Mode1200
	if codecType == VoiceCodecCodec2_2400 {
		mode = codec2.Mode2400
	}
	return codec2.NewEncoder(mode)
}

// NewCodec2Decoder initializes a Codec2 speech decoder for the specified codec mode.
func NewCodec2Decoder(codecType byte) (*codec2.Decoder, error) {
	mode := codec2.Mode1200
	if codecType == VoiceCodecCodec2_2400 {
		mode = codec2.Mode2400
	}
	return codec2.NewDecoder(mode)
}


