package media

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"testing"
)

func TestCheckImageBoundsRejectsBomb(t *testing.T) {
	// Craft a minimal valid PNG IHDR with 50000 x 50000 dimensions (2.5 billion pixels)
	var buf bytes.Buffer
	buf.WriteString("\x89PNG\r\n\x1a\n")
	_ = binary.Write(&buf, binary.BigEndian, uint32(13))
	buf.WriteString("IHDR")
	_ = binary.Write(&buf, binary.BigEndian, uint32(50000))
	_ = binary.Write(&buf, binary.BigEndian, uint32(50000))
	buf.Write([]byte{8, 2, 0, 0, 0})
	_ = binary.Write(&buf, binary.BigEndian, uint32(0)) // dummy CRC (DecodeConfig doesn't verify CRC)

	if _, _, err := CheckImageBounds(buf.Bytes()); err == nil {
		t.Fatalf("expected CheckImageBounds to reject 50000x50000 image bomb")
	}
}

func TestParseSafeExifRejectsCyclicIFD(t *testing.T) {
	// Craft a minimal TIFF with IFD0 pointing to itself via ExifIFDPointer (0x8769)
	var tiff bytes.Buffer
	tiff.WriteString("II")
	_ = binary.Write(&tiff, binary.LittleEndian, uint16(42))
	_ = binary.Write(&tiff, binary.LittleEndian, uint32(8)) // IFD0 at offset 8
	_ = binary.Write(&tiff, binary.LittleEndian, uint16(1)) // 1 entry
	_ = binary.Write(&tiff, binary.LittleEndian, uint16(0x8769))
	_ = binary.Write(&tiff, binary.LittleEndian, uint16(4)) // LONG
	_ = binary.Write(&tiff, binary.LittleEndian, uint32(1))
	_ = binary.Write(&tiff, binary.LittleEndian, uint32(8)) // cycle back to offset 8
	_ = binary.Write(&tiff, binary.LittleEndian, uint32(0))

	if _, _, err := parseTiffSafeExif(tiff.Bytes()); err == nil {
		t.Fatalf("expected cyclic IFD pointer error")
	}
}

func TestSanitizeImageJPEGWithOrientationExifAndTail(t *testing.T) {
	// Create a 4x2 non-square image so 90deg rotation (Orientation=6) changes dims to 2x4.
	src := image.NewRGBA(image.Rect(0, 0, 4, 2))
	for y := 0; y < 2; y++ {
		for x := 0; x < 4; x++ {
			src.Set(x, y, color.RGBA{R: 200, G: 50, B: 50, A: 255})
		}
	}
	var rawJpg bytes.Buffer
	if err := jpeg.Encode(&rawJpg, src, &jpeg.Options{Quality: 90}); err != nil {
		t.Fatal(err)
	}

	// Build a fake EXIF APP1 with Orientation=6, Make="TestCam", and a GPSInfo tag (0x8825)
	var tiff bytes.Buffer
	tiff.WriteString("II")
	_ = binary.Write(&tiff, binary.LittleEndian, uint16(42))
	_ = binary.Write(&tiff, binary.LittleEndian, uint32(8))
	_ = binary.Write(&tiff, binary.LittleEndian, uint16(3)) // 3 entries
	// Entry 1: Orientation = 6
	_ = binary.Write(&tiff, binary.LittleEndian, uint16(0x0112))
	_ = binary.Write(&tiff, binary.LittleEndian, uint16(3))
	_ = binary.Write(&tiff, binary.LittleEndian, uint32(1))
	_ = binary.Write(&tiff, binary.LittleEndian, uint32(6))
	// Entry 2: Make = "Cam\x00" (4 bytes inline)
	_ = binary.Write(&tiff, binary.LittleEndian, uint16(0x010F))
	_ = binary.Write(&tiff, binary.LittleEndian, uint16(2))
	_ = binary.Write(&tiff, binary.LittleEndian, uint32(4))
	tiff.Write([]byte{'C', 'a', 'm', 0})
	// Entry 3: GPSInfo pointer (0x8825) -> must be stripped
	_ = binary.Write(&tiff, binary.LittleEndian, uint16(0x8825))
	_ = binary.Write(&tiff, binary.LittleEndian, uint16(4))
	_ = binary.Write(&tiff, binary.LittleEndian, uint32(1))
	_ = binary.Write(&tiff, binary.LittleEndian, uint32(9999))
	_ = binary.Write(&tiff, binary.LittleEndian, uint32(0))

	exifPayload := append([]byte("Exif\x00\x00"), tiff.Bytes()...)
	var app1 bytes.Buffer
	app1.Write([]byte{0xFF, 0xE1})
	_ = binary.Write(&app1, binary.BigEndian, uint16(len(exifPayload)+2))
	app1.Write(exifPayload)

	jb := rawJpg.Bytes()
	var withTail bytes.Buffer
	withTail.Write(jb[:2])
	withTail.Write(app1.Bytes())
	withTail.Write(jb[2:])
	withTail.WriteString("TRAILING_POLYGLOT_PAYLOAD")

	// 1) Strip all EXIF
	cleanNoExif, mime, err := SanitizeImage(withTail.Bytes(), false)
	if err != nil {
		t.Fatalf("SanitizeImage(false) failed: %v", err)
	}
	if mime != "image/jpeg" {
		t.Fatalf("expected image/jpeg, got %s", mime)
	}
	if bytes.Contains(cleanNoExif, []byte("TRAILING_POLYGLOT_PAYLOAD")) {
		t.Fatalf("expected post-EOI trailing payload stripped")
	}
	if bytes.Contains(cleanNoExif, []byte("Cam")) {
		t.Fatalf("expected EXIF Make stripped when keepSafeEXIF=false")
	}
	cfg, _, err := CheckImageBounds(cleanNoExif)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Width != 2 || cfg.Height != 4 {
		t.Fatalf("expected physically rotated dimensions 2x4, got %dx%d", cfg.Width, cfg.Height)
	}

	// 2) Keep whitelisted safe EXIF
	cleanWithExif, _, err := SanitizeImage(withTail.Bytes(), true)
	if err != nil {
		t.Fatalf("SanitizeImage(true) failed: %v", err)
	}
	fields, orient, err := ParseSafeExif(cleanWithExif)
	if err != nil {
		t.Fatal(err)
	}
	if orient != 1 {
		t.Fatalf("expected reconstructed orientation=1, got %d", orient)
	}
	if fields.Make != "Cam" {
		t.Fatalf("expected whitelisted Make=Cam preserved, got %q", fields.Make)
	}
	if bytes.Contains(cleanWithExif, []byte{0x25, 0x88}) {
		t.Fatalf("expected GPS tag 0x8825 stripped")
	}
}

func TestSanitizeImagePreservesPNGAlphaAndGIFAnimation(t *testing.T) {
	// Transparent PNG
	p := image.NewNRGBA(image.Rect(0, 0, 4, 4))
	p.SetNRGBA(0, 0, color.NRGBA{R: 10, G: 20, B: 30, A: 128})
	var pngBuf bytes.Buffer
	if err := png.Encode(&pngBuf, p); err != nil {
		t.Fatal(err)
	}
	cleanPng, mime, err := SanitizeImage(pngBuf.Bytes(), false)
	if err != nil || mime != "image/png" {
		t.Fatalf("PNG sanitize failed: mime=%s err=%v", mime, err)
	}
	decoded, err := png.Decode(bytes.NewReader(cleanPng))
	if err != nil {
		t.Fatal(err)
	}
	_, _, _, a := decoded.At(0, 0).RGBA()
	if a == 0xFFFF {
		t.Fatalf("expected alpha transparency preserved")
	}

	// Animated GIF (2 frames)
	pal := color.Palette{color.Black, color.White}
	g := &gif.GIF{
		Image: []*image.Paletted{
			image.NewPaletted(image.Rect(0, 0, 2, 2), pal),
			image.NewPaletted(image.Rect(0, 0, 2, 2), pal),
		},
		Delay: []int{10, 10},
	}
	var gifBuf bytes.Buffer
	if err := gif.EncodeAll(&gifBuf, g); err != nil {
		t.Fatal(err)
	}
	cleanGif, mime, err := SanitizeImage(gifBuf.Bytes(), false)
	if err != nil || mime != "image/gif" {
		t.Fatalf("GIF sanitize failed: mime=%s err=%v", mime, err)
	}
	gOut, err := gif.DecodeAll(bytes.NewReader(cleanGif))
	if err != nil || len(gOut.Image) != 2 {
		t.Fatalf("expected 2 GIF frames preserved, got %d (err=%v)", len(gOut.Image), err)
	}
}
