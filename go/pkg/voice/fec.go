package voice

import (
	"encoding/binary"
	"sync"
)

const (
	VoiceFrameMagic0   byte = 0xFD
	VoiceFrameMagic1   byte = 0x01
	VoiceFlagHasFEC    byte = 0x01
	VoiceFlagDuplicate byte = 0x02
	VoiceFlagSilence   byte = 0x04
	// VoiceFlagHasVideo marks an optional trailing video payload section
	// ([vidLen u16][vidPayload]) appended after the FEC section.
	VoiceFlagHasVideo byte = 0x80

	// VoiceCodecMask isolates bits 4, 5, 6 (0x70) for audio codec identification.
	VoiceCodecMask        byte = 0x70
	VoiceCodecADPCM       byte = 0x00 // Default HD Voice 64 kbps (16kHz IMA ADPCM)
	VoiceCodecCodec2_1200 byte = 0x10 // Ultra-low bitrate 1.2 kbps speech vocoder (8kHz)
	VoiceCodecCodec2_2400 byte = 0x20 // Codec2 2.4 kbps speech vocoder (8kHz)
	VoiceCodecPCM16       byte = 0x30 // Raw 16-bit 16kHz Linear PCM (256 kbps Studio Quality)
	VoiceCodecOpus        byte = 0x40 // Opus Interactive Audio (RFC 6716, 16kHz Wideband VoIP, 24 kbps)
)

// VoiceFrame represents a structured VoIP frame with sequence number, primary audio, and redundant FEC copy.
type VoiceFrame struct {
	Seq        uint32
	Flags      byte
	Primary    []byte
	FECPayload []byte
	Video      []byte // optional trailing video section (VoiceFlagHasVideo)
}

// Codec returns the codec identifier embedded in the frame flags (VoiceCodecADPCM, VoiceCodecCodec2_1200, etc.).
func (f *VoiceFrame) Codec() byte {
	if f == nil {
		return VoiceCodecADPCM
	}
	return f.Flags & VoiceCodecMask
}

// PackVoiceFrame serializes sequence number, flags, primary audio, and redundant FEC copy into a binary packet.
func PackVoiceFrame(seq uint32, flags byte, primary []byte, fecPayload []byte) []byte {
	return PackVoiceFrameVideo(seq, flags, primary, fecPayload, nil)
}

// PackVoiceFrameVideo serializes a voice frame with an optional trailing video
// payload section. Audio fields keep the exact PackVoiceFrame layout.
func PackVoiceFrameVideo(seq uint32, flags byte, primary []byte, fecPayload []byte, video []byte) []byte {
	hasFEC := len(fecPayload) > 0
	if hasFEC {
		flags |= VoiceFlagHasFEC
	} else {
		flags &^= VoiceFlagHasFEC
	}
	hasVideo := len(video) > 0
	if hasVideo {
		flags |= VoiceFlagHasVideo
	} else {
		flags &^= VoiceFlagHasVideo
	}

	primaryLen := len(primary)
	totalLen := 2 + 1 + 4 + 2 + primaryLen // Magic(2) + Flags(1) + Seq(4) + PrimLen(2) + Primary
	if hasFEC {
		totalLen += 2 + len(fecPayload) // FECLen(2) + FECPayload
	}
	if hasVideo {
		totalLen += 2 + len(video) // VidLen(2) + VidPayload
	}

	buf := make([]byte, totalLen)
	buf[0] = VoiceFrameMagic0
	buf[1] = VoiceFrameMagic1
	buf[2] = flags
	binary.BigEndian.PutUint32(buf[3:7], seq)
	binary.BigEndian.PutUint16(buf[7:9], uint16(primaryLen))
	copy(buf[9:9+primaryLen], primary)

	offset := 9 + primaryLen
	if hasFEC {
		binary.BigEndian.PutUint16(buf[offset:offset+2], uint16(len(fecPayload)))
		copy(buf[offset+2:], fecPayload)
		offset += 2 + len(fecPayload)
	}
	if hasVideo {
		binary.BigEndian.PutUint16(buf[offset:offset+2], uint16(len(video)))
		copy(buf[offset+2:], video)
	}

	return buf
}

// UnpackVoiceFrame deserializes binary packet data into a VoiceFrame.
// If data does not start with VoiceFrameMagic0/1, it returns a VoiceFrame wrapping raw legacy audio.
func UnpackVoiceFrame(data []byte) (*VoiceFrame, bool) {
	if len(data) >= 9 && data[0] == VoiceFrameMagic0 && data[1] == VoiceFrameMagic1 {
		flags := data[2]
		seq := binary.BigEndian.Uint32(data[3:7])
		primLen := int(binary.BigEndian.Uint16(data[7:9]))

		if len(data) < 9+primLen {
			return &VoiceFrame{Primary: data}, false
		}

		primary := data[9 : 9+primLen]
		var fecPayload []byte
		var video []byte

		offset := 9 + primLen
		if (flags&VoiceFlagHasFEC != 0) && len(data) >= offset+2 {
			fecLen := int(binary.BigEndian.Uint16(data[offset : offset+2]))
			if len(data) >= offset+2+fecLen {
				fecPayload = data[offset+2 : offset+2+fecLen]
				offset += 2 + fecLen
			}
		}
		if (flags&VoiceFlagHasVideo != 0) && len(data) >= offset+2 {
			vidLen := int(binary.BigEndian.Uint16(data[offset : offset+2]))
			if len(data) >= offset+2+vidLen {
				video = data[offset+2 : offset+2+vidLen]
			}
		}

		return &VoiceFrame{
			Seq:        seq,
			Flags:      flags,
			Primary:    primary,
			FECPayload: fecPayload,
			Video:      video,
		}, true
	}

	return &VoiceFrame{
		Primary: data,
	}, false
}

// PacketDeduplicator provides high-performance O(1) duplicate packet detection
// across multiple network paths (Dual Relays, Multipath UDP) using a sliding sequence window.
type PacketDeduplicator struct {
	mu         sync.Mutex
	highestSeq uint32
	hasHighest bool
	window     [256]bool
}

// NewPacketDeduplicator creates a new packet deduplication filter.
func NewPacketDeduplicator() *PacketDeduplicator {
	return &PacketDeduplicator{}
}

// IsDuplicate returns true if the packet with seq has already been processed.
// If new, it registers the packet in the sliding window and returns false.
func (d *PacketDeduplicator) IsDuplicate(seq uint32) bool {
	d.mu.Lock()
	defer d.mu.Unlock()

	if !d.hasHighest {
		d.highestSeq = seq
		d.hasHighest = true
		d.window[seq%256] = true
		return false
	}

	diff := int32(seq - d.highestSeq)
	if diff == 0 {
		return true // Already processed highest sequence
	}

	if diff > 0 {
		// Newer packet than current highest
		if diff >= 256 {
			// Window jumped ahead completely
			for i := range d.window {
				d.window[i] = false
			}
		} else {
			// Clear slots between old highest and new highest
			for s := d.highestSeq + 1; s <= seq; s++ {
				d.window[s%256] = false
			}
		}
		d.highestSeq = seq
		d.window[seq%256] = true
		return false
	}

	// Older packet (diff < 0)
	if diff < -250 {
		return true // Too old (outside sliding window), drop
	}

	slot := seq % 256
	if d.window[slot] {
		return true // Already received via another path/relay
	}
	d.window[slot] = true
	return false
}
