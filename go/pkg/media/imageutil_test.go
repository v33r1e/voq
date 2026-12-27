package media

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"image"
	"image/color"
	"image/jpeg"
	"testing"
)

// makeTestJpegWithExifOrientation creates a minimal JPEG containing an APP1 EXIF segment with orientation.
func makeTestJpegWithExifOrientation(w, h int, orientation uint16) []byte {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	// Draw top-left red, bottom-right blue
	for y := 0; y < h/2; y++ {
		for x := 0; x < w/2; x++ {
			img.Set(x, y, color.RGBA{R: 255, A: 255})
		}
	}
	for y := h / 2; y < h; y++ {
		for x := w / 2; x < w; x++ {
			img.Set(x, y, color.RGBA{B: 255, A: 255})
		}
	}

	var rawJpeg bytes.Buffer
	_ = jpeg.Encode(&rawJpeg, img, &jpeg.Options{Quality: 90})
	b := rawJpeg.Bytes()

	// Build APP1 segment:
	// "Exif\x00\x00" + TIFF header ("II*\x00" + offset 8 + 1 entry: TagOrientation = orientation)
	var tiff bytes.Buffer
	tiff.Write([]byte("II*\x00")) // Little-endian, magic 42
	_ = binary.Write(&tiff, binary.LittleEndian, uint32(8)) // IFD offset 8
	_ = binary.Write(&tiff, binary.LittleEndian, uint16(1)) // 1 entry
	// Entry: Tag 0x0112 (Orientation), Type 3 (SHORT), Count 1, Value
	_ = binary.Write(&tiff, binary.LittleEndian, uint16(0x0112))
	_ = binary.Write(&tiff, binary.LittleEndian, uint16(3))
	_ = binary.Write(&tiff, binary.LittleEndian, uint32(1))
	_ = binary.Write(&tiff, binary.LittleEndian, orientation)
	_ = binary.Write(&tiff, binary.LittleEndian, uint16(0)) // pad to 4 bytes for value offset
	_ = binary.Write(&tiff, binary.LittleEndian, uint32(0)) // Next IFD offset 0

	app1Payload := append([]byte("Exif\x00\x00"), tiff.Bytes()...)
	segLen := uint16(len(app1Payload) + 2)

	var result bytes.Buffer
	result.Write(b[:2]) // SOI (0xFF, 0xD8)
	result.WriteByte(0xFF)
	result.WriteByte(0xE1) // APP1 marker
	_ = binary.Write(&result, binary.BigEndian, segLen)
	result.Write(app1Payload)
	result.Write(b[2:]) // Rest of original JPEG

	return result.Bytes()
}

func TestGetExifOrientation(t *testing.T) {
	for _, expectedOri := range []uint16{1, 3, 6, 8} {
		jpegBytes := makeTestJpegWithExifOrientation(100, 50, expectedOri)
		detected := GetExifOrientation(jpegBytes)
		if detected != int(expectedOri) {
			t.Errorf("expected orientation %d, got %d", expectedOri, detected)
		}
	}
}

func TestApplyExifOrientation(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 100, 50))
	img.Set(0, 0, color.RGBA{R: 255, A: 255})

	// Orientation 6: 90 CW rotation -> width and height swapped
	rot := ApplyExifOrientation(img, 6)
	bounds := rot.Bounds()
	if bounds.Dx() != 50 || bounds.Dy() != 100 {
		t.Errorf("expected 50x100 after 90 deg rotation, got %dx%d", bounds.Dx(), bounds.Dy())
	}

	// Orientation 8: 270 CW rotation -> width and height swapped
	rot8 := ApplyExifOrientation(img, 8)
	bounds8 := rot8.Bounds()
	if bounds8.Dx() != 50 || bounds8.Dy() != 100 {
		t.Errorf("expected 50x100 after 270 deg rotation, got %dx%d", bounds8.Dx(), bounds8.Dy())
	}

	// Orientation 3: 180 rotation -> dimensions same
	rot3 := ApplyExifOrientation(img, 3)
	bounds3 := rot3.Bounds()
	if bounds3.Dx() != 100 || bounds3.Dy() != 50 {
		t.Errorf("expected 100x50 after 180 deg rotation, got %dx%d", bounds3.Dx(), bounds3.Dy())
	}
}

func TestGenerateImageThumbnailWithOrientation(t *testing.T) {
	// Create landscape image (400x200) with orientation 6 (phone portrait)
	jpegBytes := makeTestJpegWithExifOrientation(400, 200, 6)

	// Make sure file size > 32KB so it triggers thumbnail downscaling
	padding := make([]byte, 35000)
	jpegPadded := append(jpegBytes, padding...)

	thumbB64 := GenerateImageThumbnail(jpegPadded, "photo.jpg")
	if thumbB64 == "" {
		t.Fatalf("expected non-empty thumbnail")
	}

	decoded, err := base64.StdEncoding.DecodeString(thumbB64)
	if err != nil {
		t.Fatalf("failed to decode thumbnail base64: %v", err)
	}

	thumbImg, _, err := image.Decode(bytes.NewReader(decoded))
	if err != nil {
		t.Fatalf("failed to decode thumbnail image: %v", err)
	}

	b := thumbImg.Bounds()
	// Because raw was 400x200 (2:1) and orientation 6 rotates 90 deg CW,
	// the final thumbnail should be portrait (taller than it is wide):
	// width 120, height 240!
	if b.Dx() >= b.Dy() {
		t.Errorf("expected portrait thumbnail (height > width) for orientation 6, got %dx%d", b.Dx(), b.Dy())
	}
	if b.Dy() != 240 {
		t.Errorf("expected height 240, got %d", b.Dy())
	}
	if b.Dx() != 120 {
		t.Errorf("expected width 120, got %d", b.Dx())
	}
}
