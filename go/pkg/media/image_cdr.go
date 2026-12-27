package media

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"image"
	"image/gif"
	"image/jpeg"
	"image/png"
	"strings"

	_ "golang.org/x/image/webp"
)

const (
	// MaxImagePixels caps decoded image pixel count (33 MP) to prevent OOM image bombs.
	MaxImagePixels int64 = 33_000_000
	// MaxExifSegmentBytes caps EXIF APP1 payload size.
	MaxExifSegmentBytes = 64 * 1024
	// MaxExifIFDEntries caps IFD entries per directory to prevent CPU DoS.
	MaxExifIFDEntries = 256
	// MaxExifIFDDepth caps nested IFD traversal depth.
	MaxExifIFDDepth = 4
	// MaxAnimationFrames caps GIF animation frames during CDR re-encoding.
	MaxAnimationFrames = 300
)

// SafeExifFields holds strictly whitelisted non-identifying EXIF fields.
// GPS, MakerNote, Thumbnail, ICC, and XMP are never retained.
type SafeExifFields struct {
	Make             string
	Model            string
	ImageDescription string
	DateTimeOriginal string
	ISOSpeedRatings  uint16
	FocalLengthNum   uint32
	FocalLengthDen   uint32
}

// CheckImageBounds inspects image dimensions using DecodeConfig before full allocation.
func CheckImageBounds(data []byte) (image.Config, string, error) {
	cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return cfg, "", fmt.Errorf("invalid image header: %w", err)
	}
	if cfg.Width <= 0 || cfg.Height <= 0 {
		return cfg, "", fmt.Errorf("invalid image dimensions: %dx%d", cfg.Width, cfg.Height)
	}
	pixels := int64(cfg.Width) * int64(cfg.Height)
	if pixels > MaxImagePixels || pixels/int64(cfg.Width) != int64(cfg.Height) {
		return cfg, "", fmt.Errorf("image dimensions %dx%d exceed %d pixel limit", cfg.Width, cfg.Height, MaxImagePixels)
	}
	return cfg, format, nil
}

// ParseSafeExif extracts whitelisted EXIF fields and orientation from raw image bytes
// with strict bounds against oversized segments and cyclic IFD pointer loops.
func ParseSafeExif(data []byte) (*SafeExifFields, int, error) {
	tiff, err := extractTiffFromImage(data)
	if err != nil {
		return nil, 1, err
	}
	if len(tiff) == 0 {
		return &SafeExifFields{}, 1, nil
	}
	if len(tiff) > MaxExifSegmentBytes {
		return nil, 1, fmt.Errorf("exif segment exceeds %d bytes", MaxExifSegmentBytes)
	}
	return parseTiffSafeExif(tiff)
}

func extractTiffFromImage(data []byte) ([]byte, error) {
	if len(data) < 8 {
		return nil, nil
	}
	if data[0] == 0xFF && data[1] == 0xD8 {
		i := 2
		for i < len(data)-1 {
			if data[i] != 0xFF {
				i++
				continue
			}
			for i < len(data) && data[i] == 0xFF {
				i++
			}
			if i >= len(data) {
				break
			}
			marker := data[i]
			i++
			if marker == 0xDA || marker == 0xD9 {
				break
			}
			if marker == 0x01 || (marker >= 0xD0 && marker <= 0xD7) {
				continue
			}
			if i+2 > len(data) {
				break
			}
			segLen := int(binary.BigEndian.Uint16(data[i : i+2]))
			if segLen < 2 || i+segLen > len(data) {
				break
			}
			segData := data[i+2 : i+segLen]
			i += segLen
			if marker == 0xE1 && len(segData) >= 6 && string(segData[:6]) == "Exif\x00\x00" {
				if len(segData) > MaxExifSegmentBytes {
					return nil, fmt.Errorf("exif APP1 exceeds %d bytes", MaxExifSegmentBytes)
				}
				return segData[6:], nil
			}
		}
		return nil, nil
	}
	if isTiffHeader(data) {
		return data, nil
	}
	return nil, nil
}

func parseTiffSafeExif(tiff []byte) (*SafeExifFields, int, error) {
	if len(tiff) < 8 {
		return &SafeExifFields{}, 1, nil
	}
	var order binary.ByteOrder
	if tiff[0] == 'I' && tiff[1] == 'I' {
		order = binary.LittleEndian
	} else if tiff[0] == 'M' && tiff[1] == 'M' {
		order = binary.BigEndian
	} else {
		return &SafeExifFields{}, 1, nil
	}
	if order.Uint16(tiff[2:4]) != 42 {
		return &SafeExifFields{}, 1, nil
	}

	ifd0 := int(order.Uint32(tiff[4:8]))
	fields := &SafeExifFields{}
	orientation := 1
	visited := make(map[int]bool)

	if err := walkIFD(tiff, order, ifd0, 0, visited, fields, &orientation); err != nil {
		return nil, 1, err
	}
	return fields, orientation, nil
}

func walkIFD(tiff []byte, order binary.ByteOrder, offset int, depth int, visited map[int]bool, fields *SafeExifFields, orientation *int) error {
	if offset == 0 {
		return nil
	}
	if depth >= MaxExifIFDDepth {
		return fmt.Errorf("exif IFD depth limit exceeded")
	}
	if offset < 8 || offset+2 > len(tiff) {
		return fmt.Errorf("exif IFD offset out of bounds: %d", offset)
	}
	if visited[offset] {
		return fmt.Errorf("cyclic exif IFD pointer detected at %d", offset)
	}
	visited[offset] = true

	numEntries := int(order.Uint16(tiff[offset : offset+2]))
	if numEntries > MaxExifIFDEntries {
		return fmt.Errorf("exif IFD entries exceed limit: %d", numEntries)
	}
	entriesStart := offset + 2
	if entriesStart+numEntries*12 > len(tiff) {
		return fmt.Errorf("exif IFD truncated")
	}

	for i := 0; i < numEntries; i++ {
		off := entriesStart + i*12
		tag := order.Uint16(tiff[off : off+2])
		typ := order.Uint16(tiff[off+2 : off+4])
		count := order.Uint32(tiff[off+4 : off+8])
		valField := tiff[off+8 : off+12]

		switch tag {
		case 0x0112: // Orientation
			if (typ == 3 || typ == 4 || typ == 1) && count >= 1 {
				v := int(order.Uint16(valField[:2]))
				if v >= 1 && v <= 8 {
					*orientation = v
				}
			}
		case 0x010F: // Make
			fields.Make = readExifASCII(tiff, order, typ, count, valField)
		case 0x0110: // Model
			fields.Model = readExifASCII(tiff, order, typ, count, valField)
		case 0x010E: // ImageDescription
			fields.ImageDescription = readExifASCII(tiff, order, typ, count, valField)
		case 0x9003: // DateTimeOriginal
			fields.DateTimeOriginal = readExifASCII(tiff, order, typ, count, valField)
		case 0x8827: // ISOSpeedRatings
			if typ == 3 && count >= 1 {
				fields.ISOSpeedRatings = order.Uint16(valField[:2])
			}
		case 0x920A: // FocalLength (RATIONAL = 5)
			if typ == 5 && count >= 1 {
				ratOff := int(order.Uint32(valField))
				if ratOff >= 8 && ratOff+8 <= len(tiff) {
					fields.FocalLengthNum = order.Uint32(tiff[ratOff : ratOff+4])
					fields.FocalLengthDen = order.Uint32(tiff[ratOff+4 : ratOff+8])
				}
			}
		case 0x8769: // ExifIFDPointer
			if typ == 4 && count >= 1 {
				subOff := int(order.Uint32(valField))
				if err := walkIFD(tiff, order, subOff, depth+1, visited, fields, orientation); err != nil {
					return err
				}
			}
		}
		// Note: 0x8825 (GPSInfoIFDPointer), 0x927C (MakerNote), and nextIFD (Thumbnail) are intentionally skipped.
	}

	nextOffPos := entriesStart + numEntries*12
	if nextOffPos+4 <= len(tiff) {
		nextOff := int(order.Uint32(tiff[nextOffPos : nextOffPos+4]))
		if nextOff != 0 && visited[nextOff] {
			return fmt.Errorf("cyclic exif next-IFD pointer detected at %d", nextOff)
		}
	}
	return nil
}

func readExifASCII(tiff []byte, order binary.ByteOrder, typ uint16, count uint32, valField []byte) string {
	if typ != 2 || count == 0 || count > 256 {
		return ""
	}
	var raw []byte
	if count <= 4 {
		raw = valField[:count]
	} else {
		off := int(order.Uint32(valField))
		if off < 8 || off+int(count) > len(tiff) {
			return ""
		}
		raw = tiff[off : off+int(count)]
	}
	s := strings.TrimRight(string(raw), "\x00 ")
	return strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7F {
			return -1
		}
		return r
	}, s)
}

// BuildCleanExifAPP1 builds a fresh, minimal JPEG APP1 EXIF segment containing only
// Orientation=1 and whitelisted SafeExifFields. Returns nil if no safe fields are present.
func BuildCleanExifAPP1(fields *SafeExifFields) []byte {
	if fields == nil {
		return nil
	}
	type ifdItem struct {
		tag   uint16
		typ   uint16
		count uint32
		val   [4]byte
		extra []byte
	}

	var ifd0Items []ifdItem
	addASCII := func(list *[]ifdItem, tag uint16, s string) {
		if s == "" {
			return
		}
		b := append([]byte(s), 0)
		item := ifdItem{tag: tag, typ: 2, count: uint32(len(b))}
		if len(b) <= 4 {
			copy(item.val[:], b)
		} else {
			item.extra = b
		}
		*list = append(*list, item)
	}

	var orient [4]byte
	binary.LittleEndian.PutUint16(orient[:2], 1)
	ifd0Items = append(ifd0Items, ifdItem{tag: 0x0112, typ: 3, count: 1, val: orient})
	addASCII(&ifd0Items, 0x010E, fields.ImageDescription)
	addASCII(&ifd0Items, 0x010F, fields.Make)
	addASCII(&ifd0Items, 0x0110, fields.Model)

	var subItems []ifdItem
	addASCII(&subItems, 0x9003, fields.DateTimeOriginal)
	if fields.ISOSpeedRatings > 0 {
		var iso [4]byte
		binary.LittleEndian.PutUint16(iso[:2], fields.ISOSpeedRatings)
		subItems = append(subItems, ifdItem{tag: 0x8827, typ: 3, count: 1, val: iso})
	}
	if fields.FocalLengthDen > 0 && fields.FocalLengthNum > 0 {
		rat := make([]byte, 8)
		binary.LittleEndian.PutUint32(rat[0:4], fields.FocalLengthNum)
		binary.LittleEndian.PutUint32(rat[4:8], fields.FocalLengthDen)
		subItems = append(subItems, ifdItem{tag: 0x920A, typ: 5, count: 1, extra: rat})
	}

	if len(ifd0Items) == 1 && len(subItems) == 0 {
		// Only Orientation=1; no extra metadata needed
		return nil
	}

	if len(subItems) > 0 {
		ifd0Items = append(ifd0Items, ifdItem{tag: 0x8769, typ: 4, count: 1})
	}

	var tiff bytes.Buffer
	tiff.WriteString("II")
	_ = binary.Write(&tiff, binary.LittleEndian, uint16(42))
	_ = binary.Write(&tiff, binary.LittleEndian, uint32(8))

	ifd0Size := 2 + len(ifd0Items)*12 + 4
	dataCursor := 8 + ifd0Size

	var subIFDOffset uint32
	var subDataCursor int
	if len(subItems) > 0 {
		for i := range ifd0Items {
			if ifd0Items[i].tag != 0x8769 {
				dataCursor += len(ifd0Items[i].extra)
			}
		}
		subIFDOffset = uint32(dataCursor)
		subDataCursor = dataCursor + 2 + len(subItems)*12 + 4
		// Reset dataCursor for IFD0 extra writing
		dataCursor = 8 + ifd0Size
	}

	// Write IFD0
	_ = binary.Write(&tiff, binary.LittleEndian, uint16(len(ifd0Items)))
	var ifd0Extra bytes.Buffer
	for _, it := range ifd0Items {
		_ = binary.Write(&tiff, binary.LittleEndian, it.tag)
		_ = binary.Write(&tiff, binary.LittleEndian, it.typ)
		_ = binary.Write(&tiff, binary.LittleEndian, it.count)
		if it.tag == 0x8769 {
			_ = binary.Write(&tiff, binary.LittleEndian, subIFDOffset)
		} else if len(it.extra) > 0 {
			_ = binary.Write(&tiff, binary.LittleEndian, uint32(dataCursor))
			dataCursor += len(it.extra)
			ifd0Extra.Write(it.extra)
		} else {
			tiff.Write(it.val[:])
		}
	}
	_ = binary.Write(&tiff, binary.LittleEndian, uint32(0)) // nextIFD = 0
	tiff.Write(ifd0Extra.Bytes())

	// Write ExifSubIFD
	if len(subItems) > 0 {
		_ = binary.Write(&tiff, binary.LittleEndian, uint16(len(subItems)))
		var subExtra bytes.Buffer
		for _, it := range subItems {
			_ = binary.Write(&tiff, binary.LittleEndian, it.tag)
			_ = binary.Write(&tiff, binary.LittleEndian, it.typ)
			_ = binary.Write(&tiff, binary.LittleEndian, it.count)
			if len(it.extra) > 0 {
				_ = binary.Write(&tiff, binary.LittleEndian, uint32(subDataCursor))
				subDataCursor += len(it.extra)
				subExtra.Write(it.extra)
			} else {
				tiff.Write(it.val[:])
			}
		}
		_ = binary.Write(&tiff, binary.LittleEndian, uint32(0))
		tiff.Write(subExtra.Bytes())
	}

	payload := append([]byte("Exif\x00\x00"), tiff.Bytes()...)
	segLen := uint16(len(payload) + 2)
	var app1 bytes.Buffer
	app1.Write([]byte{0xFF, 0xE1})
	_ = binary.Write(&app1, binary.BigEndian, segLen)
	app1.Write(payload)
	return app1.Bytes()
}

// SanitizeImage performs Content Disarm & Reconstruction (CDR) on raster images:
// checks magic bytes & DecodeConfig bounds, applies EXIF orientation to pixels,
// strips GPS/MakerNote/thumbnails/post-EOI tails, preserves PNG alpha and GIF animation,
// and optionally reconstructs a clean whitelist-only EXIF segment for JPEGs.
func SanitizeImage(data []byte, keepSafeEXIF bool) ([]byte, string, error) {
	cls := ClassifyBytes(data, "")
	if cls.Kind != KindImage {
		return nil, "", fmt.Errorf("not a supported raster image (detected: %s)", cls.Kind)
	}
	_, format, err := CheckImageBounds(data)
	if err != nil {
		return nil, "", err
	}

	safeFields, orientation, exifErr := ParseSafeExif(data)
	if exifErr != nil {
		// Reject cyclic/malformed EXIF bombs rather than trusting them, or fall back to safe defaults
		return nil, "", fmt.Errorf("unsafe EXIF metadata: %w", exifErr)
	}
	if orientation <= 1 {
		orientation = GetExifOrientation(data)
	}

	// Preserve animated GIFs up to MaxAnimationFrames
	if format == "gif" {
		g, err := gif.DecodeAll(bytes.NewReader(data))
		if err != nil {
			return nil, "", fmt.Errorf("gif decode failed: %w", err)
		}
		if len(g.Image) > MaxAnimationFrames {
			g.Image = g.Image[:MaxAnimationFrames]
			g.Delay = g.Delay[:MaxAnimationFrames]
			if len(g.Disposal) > MaxAnimationFrames {
				g.Disposal = g.Disposal[:MaxAnimationFrames]
			}
		}
		var out bytes.Buffer
		if err := gif.EncodeAll(&out, g); err != nil {
			return nil, "", fmt.Errorf("gif encode failed: %w", err)
		}
		return out.Bytes(), "image/gif", nil
	}

	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, "", fmt.Errorf("image decode failed: %w", err)
	}
	if orientation > 1 && orientation <= 8 {
		img = ApplyExifOrientation(img, orientation)
	}

	// Preserve alpha transparency for PNG or WebP images with alpha
	if format == "png" || (format == "webp" && imageHasAlpha(img)) {
		var out bytes.Buffer
		if err := png.Encode(&out, img); err != nil {
			return nil, "", fmt.Errorf("png encode failed: %w", err)
		}
		return out.Bytes(), "image/png", nil
	}

	var out bytes.Buffer
	if err := jpeg.Encode(&out, img, &jpeg.Options{Quality: 92}); err != nil {
		return nil, "", fmt.Errorf("jpeg encode failed: %w", err)
	}
	rawOut := out.Bytes()
	if keepSafeEXIF && safeFields != nil {
		if app1 := BuildCleanExifAPP1(safeFields); len(app1) > 0 && len(rawOut) > 2 && rawOut[0] == 0xFF && rawOut[1] == 0xD8 {
			var withExif bytes.Buffer
			withExif.Write(rawOut[:2])
			withExif.Write(app1)
			withExif.Write(rawOut[2:])
			rawOut = withExif.Bytes()
		}
	}
	return rawOut, "image/jpeg", nil
}

func imageHasAlpha(img image.Image) bool {
	b := img.Bounds()
	// Sample grid to detect non-opaque pixels quickly
	stepX := maxInt(1, b.Dx()/32)
	stepY := maxInt(1, b.Dy()/32)
	for y := b.Min.Y; y < b.Max.Y; y += stepY {
		for x := b.Min.X; x < b.Max.X; x += stepX {
			_, _, _, a := img.At(x, y).RGBA()
			if a != 0xFFFF {
				return true
			}
		}
	}
	return false
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
