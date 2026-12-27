package ascii

import (
	"encoding/binary"
	"errors"
)

// Video message types inside the voice-frame video section.
const (
	MsgKeyframe    byte = 0x00
	MsgDelta       byte = 0x01
	MsgKeyframeReq byte = 0x02
)

const (
	keyframePayloadLen = CellCount / 2       // nibble-packed grid (4 bits/cell)
	bitmaskLen         = (CellCount + 7) / 8 // changed-cell bitmask
	msgHeaderLen       = 3                   // vseq u16 + type u8
)

var ErrBadPayload = errors.New("ascii: bad payload")

// PackMsg wraps a payload into a video wire message [vseq u16][type u8][payload].
func PackMsg(vseq uint16, typ byte, payload []byte) []byte {
	out := make([]byte, msgHeaderLen+len(payload))
	binary.BigEndian.PutUint16(out[0:2], vseq)
	out[2] = typ
	copy(out[3:], payload)
	return out
}

// UnpackMsg parses a video wire message.
func UnpackMsg(data []byte) (vseq uint16, typ byte, payload []byte, err error) {
	if len(data) < msgHeaderLen {
		return 0, 0, nil, ErrBadPayload
	}
	return binary.BigEndian.Uint16(data[0:2]), data[2], data[3:], nil
}

// PackKeyframe nibble-packs CellCount cell indices into CellCount/2 bytes.
func PackKeyframe(idxs []byte) []byte {
	out := make([]byte, keyframePayloadLen)
	for i := 0; i < keyframePayloadLen; i++ {
		hi, lo := byte(0), byte(0)
		if 2*i < len(idxs) {
			hi = idxs[2*i] & 0x0F
		}
		if 2*i+1 < len(idxs) {
			lo = idxs[2*i+1] & 0x0F
		}
		out[i] = hi<<4 | lo
	}
	return out
}

// UnpackKeyframe expands a nibble-packed keyframe into CellCount cell indices.
func UnpackKeyframe(data []byte) ([]byte, error) {
	if len(data) < keyframePayloadLen {
		return nil, ErrBadPayload
	}
	out := make([]byte, CellCount)
	for i := 0; i < keyframePayloadLen; i++ {
		out[2*i] = data[i] >> 4
		out[2*i+1] = data[i] & 0x0F
	}
	return out, nil
}

// EncodeDelta produces a delta payload (bitmask + nibble-packed changed cells)
// of cur against prev. Returns nil when nothing changed.
func EncodeDelta(prev, cur []byte) []byte {
	if len(prev) < CellCount || len(cur) < CellCount {
		return nil
	}
	changed := make([]byte, 0, CellCount/4)
	mask := make([]byte, bitmaskLen)
	for i := 0; i < CellCount; i++ {
		if prev[i] != cur[i] {
			mask[i/8] |= 1 << (7 - uint(i%8))
			changed = append(changed, cur[i]&0x0F)
		}
	}
	if len(changed) == 0 {
		return nil
	}
	out := make([]byte, bitmaskLen+(len(changed)+1)/2)
	copy(out, mask)
	for i := 0; i < len(changed); i += 2 {
		hi := changed[i]
		lo := byte(0)
		if i+1 < len(changed) {
			lo = changed[i+1]
		}
		out[bitmaskLen+i/2] = hi<<4 | lo
	}
	return out
}

// DecodeDelta applies a delta payload onto prev and returns the updated grid.
// prev is not modified.
func DecodeDelta(prev, delta []byte) ([]byte, error) {
	if len(prev) < CellCount || len(delta) < bitmaskLen {
		return nil, ErrBadPayload
	}
	nibbles := delta[bitmaskLen:]
	out := make([]byte, CellCount)
	copy(out, prev)
	nb := 0
	for i := 0; i < CellCount; i++ {
		if delta[i/8]&(1<<(7-uint(i%8))) == 0 {
			continue
		}
		var v byte
		if nb%2 == 0 {
			if nb/2 >= len(nibbles) {
				return nil, ErrBadPayload
			}
			v = nibbles[nb/2] >> 4
		} else {
			v = nibbles[nb/2] & 0x0F
		}
		out[i] = v
		nb++
	}
	return out, nil
}
