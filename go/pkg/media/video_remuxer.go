package media

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"strings"
)

var (
	// ErrUnsupportedVideoCodec indicates the video container uses a codec outside the allowlist.
	ErrUnsupportedVideoCodec = errors.New("video contains unsupported or disallowed codec")
	// ErrInvalidVideoContainer indicates the video container structure is malformed.
	ErrInvalidVideoContainer = errors.New("invalid or unsupported video container")
)

var allowedMP4VideoCodecs = map[string]bool{
	"avc1": true, "avc3": true, // H.264
	"hvc1": true, "hev1": true, // HEVC (if present)
	"vp09": true,               // VP9
	"av01": true,               // AV1
}

var allowedMP4AudioCodecs = map[string]bool{
	"mp4a": true, // AAC
	"Opus": true, // Opus
}

var allowedWebMCodecs = map[string]bool{
	"V_VP8":    true,
	"V_VP9":    true,
	"V_AV1":    true,
	"A_OPUS":   true,
	"A_VORBIS": true,
}

type mp4Box struct {
	typ     string
	payload []byte // contents after 8-byte (or 16-byte) header
	raw     []byte // full original box bytes
}

// SanitizeVideoContainer validates codecs against an allowlist and remuxes MP4/WebM
// containers without re-encoding frames, stripping subtitle tracks, chapters,
// cover art, and non-media metadata atoms.
func SanitizeVideoContainer(data []byte) ([]byte, string, error) {
	cls := ClassifyBytes(data, "")
	if cls.Kind != KindVideo {
		return nil, "", ErrInvalidVideoContainer
	}
	if len(data) >= 12 && string(data[4:8]) == "ftyp" {
		out, err := sanitizeMP4(data)
		return out, "video/mp4", err
	}
	if len(data) >= 4 && string(data[:4]) == "\x1a\x45\xdf\xa3" {
		out, err := sanitizeWebM(data)
		return out, "video/webm", err
	}
	return nil, "", ErrInvalidVideoContainer
}

func parseMP4Boxes(data []byte) ([]mp4Box, error) {
	var boxes []mp4Box
	off := 0
	for off < len(data) {
		if off+8 > len(data) {
			return nil, ErrInvalidVideoContainer
		}
		size32 := binary.BigEndian.Uint32(data[off : off+4])
		typ := string(data[off+4 : off+8])
		hdrSize := 8
		var size int64
		if size32 == 1 {
			if off+16 > len(data) {
				return nil, ErrInvalidVideoContainer
			}
			size = int64(binary.BigEndian.Uint64(data[off+8 : off+16]))
			hdrSize = 16
		} else if size32 == 0 {
			size = int64(len(data) - off)
		} else {
			size = int64(size32)
		}
		if size < int64(hdrSize) || int64(off)+size > int64(len(data)) {
			return nil, ErrInvalidVideoContainer
		}
		end := off + int(size)
		boxes = append(boxes, mp4Box{
			typ:     typ,
			payload: data[off+hdrSize : end],
			raw:     data[off:end],
		})
		off = end
	}
	return boxes, nil
}

func buildMP4Box(typ string, payload []byte) []byte {
	var buf bytes.Buffer
	_ = binary.Write(&buf, binary.BigEndian, uint32(8+len(payload)))
	buf.WriteString(typ)
	buf.Write(payload)
	return buf.Bytes()
}

func sanitizeMP4(data []byte) ([]byte, error) {
	topBoxes, err := parseMP4Boxes(data)
	if err != nil {
		return nil, err
	}

	var ftypBox, moovBox, mdatBox *mp4Box
	var preMdatOrigLen int
	seenMdat := false
	moovBeforeMdat := false

	for i := range topBoxes {
		b := &topBoxes[i]
		if !seenMdat {
			if b.typ == "mdat" {
				seenMdat = true
			} else {
				preMdatOrigLen += len(b.raw)
			}
		}
		switch b.typ {
		case "ftyp":
			ftypBox = b
		case "moov":
			if !seenMdat {
				moovBeforeMdat = true
			}
			moovBox = b
		case "mdat":
			mdatBox = b
		}
	}
	if ftypBox == nil || moovBox == nil || mdatBox == nil {
		return nil, ErrInvalidVideoContainer
	}

	moovChildren, err := parseMP4Boxes(moovBox.payload)
	if err != nil {
		return nil, err
	}

	var keptMoovChildren [][]byte
	keptTracks := 0
	for _, child := range moovChildren {
		switch child.typ {
		case "udta", "meta", "chpl":
			// Strip arbitrary metadata, chapters, cover art, GPS tags
			continue
		case "trak":
			hdlrType, codecs, err := inspectMP4Track(child.payload)
			if err != nil {
				return nil, err
			}
			if hdlrType != "vide" && hdlrType != "soun" {
				// Strip subtitle (sbtl/subt/text), timecode, metadata tracks
				continue
			}
			for _, codec := range codecs {
				if hdlrType == "vide" && !allowedMP4VideoCodecs[codec] {
					return nil, fmt.Errorf("%w: %s", ErrUnsupportedVideoCodec, codec)
				}
				if hdlrType == "soun" && !allowedMP4AudioCodecs[codec] {
					return nil, fmt.Errorf("%w: %s", ErrUnsupportedVideoCodec, codec)
				}
			}
			keptTracks++
			keptMoovChildren = append(keptMoovChildren, child.raw)
		default:
			keptMoovChildren = append(keptMoovChildren, child.raw)
		}
	}
	if keptTracks == 0 {
		return nil, ErrInvalidVideoContainer
	}

	var moovPayload bytes.Buffer
	for _, c := range keptMoovChildren {
		moovPayload.Write(c)
	}
	newMoov := buildMP4Box("moov", moovPayload.Bytes())

	// Calculate chunk offset delta if mdat position shifts
	var newPreMdatLen int
	if moovBeforeMdat {
		newPreMdatLen = len(ftypBox.raw) + len(newMoov)
	} else {
		newPreMdatLen = len(ftypBox.raw)
	}
	delta := int64(newPreMdatLen) - int64(preMdatOrigLen)
	if delta != 0 {
		newMoov = adjustMP4ChunkOffsets(newMoov, delta)
	}

	var out bytes.Buffer
	out.Write(ftypBox.raw)
	if moovBeforeMdat {
		out.Write(newMoov)
		out.Write(mdatBox.raw)
	} else {
		out.Write(mdatBox.raw)
		out.Write(newMoov)
	}
	return out.Bytes(), nil
}

func inspectMP4Track(trakPayload []byte) (string, []string, error) {
	children, err := parseMP4Boxes(trakPayload)
	if err != nil {
		return "", nil, err
	}
	for _, c := range children {
		if c.typ == "mdia" {
			return inspectMP4Mdia(c.payload)
		}
	}
	return "", nil, ErrInvalidVideoContainer
}

func inspectMP4Mdia(mdiaPayload []byte) (string, []string, error) {
	children, err := parseMP4Boxes(mdiaPayload)
	if err != nil {
		return "", nil, err
	}
	hdlrType := ""
	var codecs []string
	for _, c := range children {
		if c.typ == "hdlr" && len(c.payload) >= 12 {
			hdlrType = string(c.payload[8:12])
		}
		if c.typ == "minf" {
			minfKids, err := parseMP4Boxes(c.payload)
			if err != nil {
				return "", nil, err
			}
			for _, mk := range minfKids {
				if mk.typ == "stbl" {
					stblKids, err := parseMP4Boxes(mk.payload)
					if err != nil {
						return "", nil, err
					}
					for _, sk := range stblKids {
						if sk.typ == "stsd" && len(sk.payload) >= 16 {
							// FullBox (4 bytes) + entry_count (4 bytes) + first entry (4 size + 4 fourCC)
							entryCount := binary.BigEndian.Uint32(sk.payload[4:8])
							pos := 8
							for e := uint32(0); e < entryCount && pos+8 <= len(sk.payload); e++ {
								eSize := int(binary.BigEndian.Uint32(sk.payload[pos : pos+4]))
								if eSize < 8 || pos+eSize > len(sk.payload) {
									break
								}
								codecs = append(codecs, string(sk.payload[pos+4:pos+8]))
								pos += eSize
							}
						}
					}
				}
			}
		}
	}
	return hdlrType, codecs, nil
}

// adjustMP4ChunkOffsets updates stco (32-bit) and co64 (64-bit) offsets inside moov.
func adjustMP4ChunkOffsets(boxBytes []byte, delta int64) []byte {
	out := append([]byte(nil), boxBytes...)
	adjustBoxRecursive(out, delta)
	return out
}

func adjustBoxRecursive(b []byte, delta int64) {
	if len(b) < 8 {
		return
	}
	typ := string(b[4:8])
	switch typ {
	case "stco":
		if len(b) >= 16 {
			count := int(binary.BigEndian.Uint32(b[12:16]))
			for i := 0; i < count && 16+(i+1)*4 <= len(b); i++ {
				pos := 16 + i*4
				oldVal := int64(binary.BigEndian.Uint32(b[pos : pos+4]))
				newVal := oldVal + delta
				if newVal >= 0 {
					binary.BigEndian.PutUint32(b[pos:pos+4], uint32(newVal))
				}
			}
		}
		return
	case "co64":
		if len(b) >= 16 {
			count := int(binary.BigEndian.Uint32(b[12:16]))
			for i := 0; i < count && 16+(i+1)*8 <= len(b); i++ {
				pos := 16 + i*8
				oldVal := int64(binary.BigEndian.Uint64(b[pos : pos+8]))
				newVal := oldVal + delta
				if newVal >= 0 {
					binary.BigEndian.PutUint64(b[pos:pos+8], uint64(newVal))
				}
			}
		}
		return
	case "moov", "trak", "mdia", "minf", "stbl":
		off := 8
		for off+8 <= len(b) {
			sz := int(binary.BigEndian.Uint32(b[off : off+4]))
			if sz < 8 || off+sz > len(b) {
				break
			}
			adjustBoxRecursive(b[off:off+sz], delta)
			off += sz
		}
	}
}

// sanitizeWebM validates EBML header, checks WebM TrackEntry CodecIDs against
// the allowlist (rejecting subtitles and disallowed codecs), and strips
// top-level Chapters, Tags, and Attachments elements inside Segment.
func sanitizeWebM(data []byte) ([]byte, error) {
	// Read EBML header element (0x1A45DFA3)
	id, idLen := readEBMLID(data, 0)
	if id != 0x1A45DFA3 || idLen == 0 {
		return nil, ErrInvalidVideoContainer
	}
	ebmlSize, szLen := readEBMLSize(data, idLen)
	if szLen == 0 || idLen+szLen+int(ebmlSize) > len(data) {
		return nil, ErrInvalidVideoContainer
	}
	ebmlEnd := idLen + szLen + int(ebmlSize)
	if !bytes.Contains(bytes.ToLower(data[idLen+szLen:ebmlEnd]), []byte("webm")) {
		return nil, ErrInvalidVideoContainer
	}

	// Segment element (0x18538067)
	segID, segIDLen := readEBMLID(data, ebmlEnd)
	if segID != 0x18538067 || segIDLen == 0 {
		return nil, ErrInvalidVideoContainer
	}
	segSize, segSzLen := readEBMLSize(data, ebmlEnd+segIDLen)
	if segSzLen == 0 {
		return nil, ErrInvalidVideoContainer
	}
	segBodyStart := ebmlEnd + segIDLen + segSzLen
	segBodyEnd := len(data)
	if segSize > 0 && segBodyStart+int(segSize) <= len(data) {
		segBodyEnd = segBodyStart + int(segSize)
	}

	var keptSegmentBody bytes.Buffer
	pos := segBodyStart
	foundTracks := false
	for pos < segBodyEnd {
		elID, elIDLen := readEBMLID(data, pos)
		if elIDLen == 0 {
			break
		}
		elSize, elSzLen := readEBMLSize(data, pos+elIDLen)
		if elSzLen == 0 || pos+elIDLen+elSzLen+int(elSize) > segBodyEnd {
			return nil, ErrInvalidVideoContainer
		}
		elEnd := pos + elIDLen + elSzLen + int(elSize)
		elPayload := data[pos+elIDLen+elSzLen : elEnd]

		switch elID {
		case 0x1043A770, 0x1254C367, 0x1941A469: // Chapters, Tags, Attachments -> strip
			pos = elEnd
			continue
		case 0x1654AE6B: // Tracks
			foundTracks = true
			cleanTracks, err := validateAndCleanWebMTracks(elPayload)
			if err != nil {
				return nil, err
			}
			keptSegmentBody.Write(data[pos : pos+elIDLen])
			keptSegmentBody.Write(encodeEBMLSize(uint64(len(cleanTracks))))
			keptSegmentBody.Write(cleanTracks)
		default:
			keptSegmentBody.Write(data[pos:elEnd])
		}
		pos = elEnd
	}
	if !foundTracks {
		return nil, ErrInvalidVideoContainer
	}

	var out bytes.Buffer
	out.Write(data[:ebmlEnd])
	out.Write(data[ebmlEnd : ebmlEnd+segIDLen])
	out.Write(encodeEBMLSize(uint64(keptSegmentBody.Len())))
	out.Write(keptSegmentBody.Bytes())
	return out.Bytes(), nil
}

func validateAndCleanWebMTracks(tracksPayload []byte) ([]byte, error) {
	var clean bytes.Buffer
	pos := 0
	kept := 0
	for pos < len(tracksPayload) {
		elID, elIDLen := readEBMLID(tracksPayload, pos)
		if elIDLen == 0 {
			break
		}
		elSize, elSzLen := readEBMLSize(tracksPayload, pos+elIDLen)
		if elSzLen == 0 || pos+elIDLen+elSzLen+int(elSize) > len(tracksPayload) {
			return nil, ErrInvalidVideoContainer
		}
		elEnd := pos + elIDLen + elSzLen + int(elSize)
		if elID == 0xAE { // TrackEntry
			codecID := extractWebMCodecID(tracksPayload[pos+elIDLen+elSzLen : elEnd])
			if strings.HasPrefix(codecID, "S_") {
				// Strip subtitle tracks
				pos = elEnd
				continue
			}
			if !allowedWebMCodecs[codecID] {
				return nil, fmt.Errorf("%w: %s", ErrUnsupportedVideoCodec, codecID)
			}
			kept++
		}
		clean.Write(tracksPayload[pos:elEnd])
		pos = elEnd
	}
	if kept == 0 {
		return nil, ErrInvalidVideoContainer
	}
	return clean.Bytes(), nil
}

func extractWebMCodecID(entryPayload []byte) string {
	pos := 0
	for pos < len(entryPayload) {
		elID, elIDLen := readEBMLID(entryPayload, pos)
		if elIDLen == 0 {
			break
		}
		elSize, elSzLen := readEBMLSize(entryPayload, pos+elIDLen)
		if elSzLen == 0 || pos+elIDLen+elSzLen+int(elSize) > len(entryPayload) {
			break
		}
		elEnd := pos + elIDLen + elSzLen + int(elSize)
		if elID == 0x86 { // CodecID
			return strings.TrimRight(string(entryPayload[pos+elIDLen+elSzLen:elEnd]), "\x00")
		}
		pos = elEnd
	}
	return ""
}

func readEBMLID(b []byte, off int) (uint32, int) {
	if off >= len(b) || b[off] == 0 {
		return 0, 0
	}
	first := b[off]
	length := 1
	mask := byte(0x80)
	for (first & mask) == 0 {
		mask >>= 1
		length++
		if length > 4 {
			return 0, 0
		}
	}
	if off+length > len(b) {
		return 0, 0
	}
	var val uint32
	for i := 0; i < length; i++ {
		val = (val << 8) | uint32(b[off+i])
	}
	return val, length
}

func readEBMLSize(b []byte, off int) (uint64, int) {
	if off >= len(b) || b[off] == 0 {
		return 0, 0
	}
	first := b[off]
	length := 1
	mask := byte(0x80)
	for (first & mask) == 0 {
		mask >>= 1
		length++
		if length > 8 {
			return 0, 0
		}
	}
	if off+length > len(b) {
		return 0, 0
	}
	val := uint64(first & ^mask)
	for i := 1; i < length; i++ {
		val = (val << 8) | uint64(b[off+i])
	}
	return val, length
}

func encodeEBMLSize(v uint64) []byte {
	// Use 8-byte VINT for simplicity and guaranteed fit
	out := make([]byte, 8)
	for i := 7; i >= 0; i-- {
		out[i] = byte(v & 0xFF)
		v >>= 8
	}
	out[0] |= 0x01
	return out
}
