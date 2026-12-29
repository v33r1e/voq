package media

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"image"
	_ "image/gif"
	"image/jpeg"
	_ "image/png"

	_ "golang.org/x/image/webp"
)

// GetExifOrientation parses EXIF metadata from raw image bytes (JPEG, PNG, WebP, TIFF)
// and returns the EXIF Orientation tag (1-8). Returns 1 if not found or normal.
func GetExifOrientation(data []byte) int {
	if len(data) < 8 {
		return 1
	}

	// 1. JPEG: starts with 0xFF, 0xD8
	if data[0] == 0xFF && data[1] == 0xD8 {
		return parseJpegExifOrientation(data)
	}

	// 2. PNG: starts with \x89PNG\r\n\x1a\n
	if len(data) > 8 && string(data[:8]) == "\x89PNG\r\n\x1a\n" {
		return parsePngExifOrientation(data)
	}

	// 3. WebP: starts with RIFF....WEBP
	if len(data) > 12 && string(data[:4]) == "RIFF" && string(data[8:12]) == "WEBP" {
		return parseWebpExifOrientation(data)
	}

	// 4. Raw TIFF: "II*\x00" (little endian) or "MM\x00*" (big endian)
	if isTiffHeader(data) {
		return readExifOrientationFromTiff(data)
	}

	return 1
}

func parseJpegExifOrientation(data []byte) int {
	i := 2
	for i < len(data)-1 {
		if data[i] != 0xFF {
			i++
			continue
		}
		// Skip fill bytes (0xFF)
		for i < len(data) && data[i] == 0xFF {
			i++
		}
		if i >= len(data) {
			break
		}
		marker := data[i]
		i++

		// SOS (Start of Scan) or EOI (End of Image) -> stop reading markers
		if marker == 0xDA || marker == 0xD9 {
			break
		}
		// RST or stand-alone markers without payload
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

		// APP1 marker contains EXIF
		if marker == 0xE1 {
			if len(segData) >= 6 && string(segData[:6]) == "Exif\x00\x00" {
				return readExifOrientationFromTiff(segData[6:])
			}
		}
	}
	return 1
}

func parsePngExifOrientation(data []byte) int {
	offset := 8
	for offset+8 <= len(data) {
		chunkLen := int(binary.BigEndian.Uint32(data[offset : offset+4]))
		chunkType := string(data[offset+4 : offset+8])
		offset += 8
		if chunkLen < 0 || offset+chunkLen > len(data) {
			break
		}
		if chunkType == "eXIf" {
			return readExifOrientationFromTiff(data[offset : offset+chunkLen])
		}
		if chunkType == "IEND" {
			break
		}
		offset += chunkLen + 4 // +4 for CRC
	}
	return 1
}

func parseWebpExifOrientation(data []byte) int {
	offset := 12
	for offset+8 <= len(data) {
		fourCC := string(data[offset : offset+4])
		chunkLen := int(binary.LittleEndian.Uint32(data[offset+4 : offset+8]))
		offset += 8
		if chunkLen < 0 || offset+chunkLen > len(data) {
			break
		}
		if fourCC == "EXIF" {
			exifData := data[offset : offset+chunkLen]
			if len(exifData) >= 6 && string(exifData[:6]) == "Exif\x00\x00" {
				return readExifOrientationFromTiff(exifData[6:])
			}
			return readExifOrientationFromTiff(exifData)
		}
		offset += chunkLen
		if chunkLen%2 != 0 {
			offset++ // WebP chunks are padded to even size
		}
	}
	return 1
}

func isTiffHeader(data []byte) bool {
	if len(data) < 4 {
		return false
	}
	return (data[0] == 'I' && data[1] == 'I' && data[2] == 0x2A && data[3] == 0x00) ||
		(data[0] == 'M' && data[1] == 'M' && data[2] == 0x00 && data[3] == 0x2A)
}

func readExifOrientationFromTiff(tiff []byte) int {
	if len(tiff) < 8 {
		return 1
	}

	var order binary.ByteOrder
	if tiff[0] == 'I' && tiff[1] == 'I' {
		order = binary.LittleEndian
	} else if tiff[0] == 'M' && tiff[1] == 'M' {
		order = binary.BigEndian
	} else {
		return 1
	}

	magic := order.Uint16(tiff[2:4])
	if magic != 42 {
		return 1
	}

	ifdOffset := int(order.Uint32(tiff[4:8]))
	if ifdOffset < 8 || ifdOffset+2 > len(tiff) {
		return 1
	}

	numEntries := int(order.Uint16(tiff[ifdOffset : ifdOffset+2]))
	entriesStart := ifdOffset + 2

	for i := 0; i < numEntries; i++ {
		offset := entriesStart + i*12
		if offset+12 > len(tiff) {
			break
		}
		tag := order.Uint16(tiff[offset : offset+2])
		if tag == 0x0112 { // TagOrientation
			tagType := order.Uint16(tiff[offset+2 : offset+4])
			count := order.Uint32(tiff[offset+4 : offset+8])
			// Type 3 = SHORT (uint16), Type 4 = LONG (uint32)
			if (tagType == 3 || tagType == 4 || tagType == 1) && count >= 1 {
				val := int(order.Uint16(tiff[offset+8 : offset+10]))
				if val >= 1 && val <= 8 {
					return val
				}
			}
		}
	}
	return 1
}

// ApplyExifOrientation transforms an image based on its EXIF orientation tag (1-8).
func ApplyExifOrientation(img image.Image, orientation int) image.Image {
	if img == nil || orientation <= 1 || orientation > 8 {
		return img
	}

	bounds := img.Bounds()
	w := bounds.Dx()
	h := bounds.Dy()
	if w <= 0 || h <= 0 {
		return img
	}

	switch orientation {
	case 2: // Flip horizontal
		dst := image.NewRGBA(image.Rect(0, 0, w, h))
		for y := 0; y < h; y++ {
			for x := 0; x < w; x++ {
				dst.Set(x, y, img.At(bounds.Min.X+(w-1-x), bounds.Min.Y+y))
			}
		}
		return dst

	case 3: // Rotate 180°
		dst := image.NewRGBA(image.Rect(0, 0, w, h))
		for y := 0; y < h; y++ {
			for x := 0; x < w; x++ {
				dst.Set(x, y, img.At(bounds.Min.X+(w-1-x), bounds.Min.Y+(h-1-y)))
			}
		}
		return dst

	case 4: // Flip vertical
		dst := image.NewRGBA(image.Rect(0, 0, w, h))
		for y := 0; y < h; y++ {
			for x := 0; x < w; x++ {
				dst.Set(x, y, img.At(bounds.Min.X+x, bounds.Min.Y+(h-1-y)))
			}
		}
		return dst

	case 5: // Transpose: flip horizontal & rotate 270° CW
		dst := image.NewRGBA(image.Rect(0, 0, h, w))
		for y := 0; y < w; y++ {
			for x := 0; x < h; x++ {
				dst.Set(x, y, img.At(bounds.Min.X+y, bounds.Min.Y+x))
			}
		}
		return dst

	case 6: // Rotate 90° CW (standard smartphone portrait photo)
		dst := image.NewRGBA(image.Rect(0, 0, h, w))
		for y := 0; y < w; y++ {
			for x := 0; x < h; x++ {
				dst.Set(x, y, img.At(bounds.Min.X+y, bounds.Min.Y+(h-1-x)))
			}
		}
		return dst

	case 7: // Transverse: flip horizontal & rotate 90° CW
		dst := image.NewRGBA(image.Rect(0, 0, h, w))
		for y := 0; y < w; y++ {
			for x := 0; x < h; x++ {
				dst.Set(x, y, img.At(bounds.Min.X+(w-1-y), bounds.Min.Y+(h-1-x)))
			}
		}
		return dst

	case 8: // Rotate 270° CW (90° CCW)
		dst := image.NewRGBA(image.Rect(0, 0, h, w))
		for y := 0; y < w; y++ {
			for x := 0; x < h; x++ {
				dst.Set(x, y, img.At(bounds.Min.X+(w-1-y), bounds.Min.Y+x))
			}
		}
		return dst

	default:
		return img
	}
}

// MaxSecretGroupThumbnailBytes bounds inline Secret Group image preview thumbnails
// so encrypted Kind 42 file notices stay strictly under ~14 KiB (clearing 16 KiB DPI walls).
const MaxSecretGroupThumbnailBytes = 5500

// GenerateImageThumbnail generates a lightweight, correctly-oriented JPEG thumbnail base64 string.
func GenerateImageThumbnail(fileData []byte, fileName string) string {
	return GenerateImageThumbnailBounded(fileData, fileName, 32*1024)
}

// GenerateImageThumbnailBounded generates a lightweight, EXIF-oriented JPEG thumbnail base64 string
// whose raw decoded bytes are guaranteed to be <= maxBytes.
func GenerateImageThumbnailBounded(fileData []byte, fileName string, maxBytes int) string {
	if len(fileData) == 0 {
		return ""
	}
	if maxBytes <= 0 {
		maxBytes = MaxSecretGroupThumbnailBytes
	}
	cls := ClassifyBytes(fileData, fileName)
	if cls.Kind != KindImage || cls.Spoofed {
		return ""
	}
	if _, _, err := CheckImageBounds(fileData); err != nil {
		return ""
	}

	orientation := GetExifOrientation(fileData)

	// Always decode and re-encode via jpeg.Encode so EXIF/GPS/XMP metadata is stripped
	// and output is guaranteed to be valid JPEG for data:image/jpeg;base64, URIs.
	img, _, err := image.Decode(bytes.NewReader(fileData))
	if err != nil {
		return ""
	}

	bounds := img.Bounds()
	w := bounds.Dx()
	h := bounds.Dy()
	if w <= 0 || h <= 0 {
		return ""
	}

	scaleTo := func(maxDim int) image.Image {
		var newW, newH int
		if w <= maxDim && h <= maxDim {
			newW, newH = w, h
		} else if w > h {
			newW = maxDim
			newH = (h * maxDim) / w
		} else {
			newH = maxDim
			newW = (w * maxDim) / h
		}
		if newW < 1 {
			newW = 1
		}
		if newH < 1 {
			newH = 1
		}
		dst := image.NewRGBA(image.Rect(0, 0, newW, newH))
		for y := 0; y < newH; y++ {
			srcY := bounds.Min.Y + (y*h)/newH
			for x := 0; x < newW; x++ {
				srcX := bounds.Min.X + (x*w)/newW
				dst.Set(x, y, img.At(srcX, srcY))
			}
		}
		var finalImg image.Image = dst
		if orientation > 1 && orientation <= 8 {
			finalImg = ApplyExifOrientation(dst, orientation)
		}
		return finalImg
	}

	for _, maxDim := range []int{240, 180, 140, 110, 84, 64, 48} {
		finalImg := scaleTo(maxDim)
		for _, q := range []int{65, 50, 35, 25, 15, 10, 5} {
			var buf bytes.Buffer
			if err := jpeg.Encode(&buf, finalImg, &jpeg.Options{Quality: q}); err == nil && buf.Len() > 0 && buf.Len() <= maxBytes {
				return base64.StdEncoding.EncodeToString(buf.Bytes())
			}
		}
	}
	return ""
}
