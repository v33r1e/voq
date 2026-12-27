package media

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"testing"
)

func TestPrepareOutboundImage_RejectsSVGAndNonRaster(t *testing.T) {
	svg := []byte(`<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>`)
	if _, _, _, _, err := PrepareOutboundImage(svg, OutboundImageOptions{}); err == nil {
		t.Fatal("expected SVG payload to be rejected")
	}
	if _, _, _, _, err := PrepareOutboundImage([]byte("MZ\x90\x00not an image"), OutboundImageOptions{}); err == nil {
		t.Fatal("expected non-raster payload to be rejected")
	}
}

func TestPrepareOutboundImage_DownscalesAndCompressesLargePNG(t *testing.T) {
	// Create a photo-like 2400x1600 PNG exceeding DefaultOutboundMaxDimension (1920)
	src := image.NewRGBA(image.Rect(0, 0, 2400, 1600))
	var seed uint32 = 0x12345678
	for y := 0; y < 1600; y++ {
		for x := 0; x < 2400; x++ {
			seed = seed*1664525 + 1013904223
			src.SetRGBA(x, y, color.RGBA{
				R: uint8(seed >> 24),
				G: uint8(seed >> 16),
				B: uint8(seed >> 8),
				A: 255,
			})
		}
	}
	var rawBuf bytes.Buffer
	if err := png.Encode(&rawBuf, src); err != nil {
		t.Fatalf("png.Encode: %v", err)
	}

	out, mime, ext, compressed, err := PrepareOutboundImage(rawBuf.Bytes(), OutboundImageOptions{
		MaxDimension:   1280,
		TargetMaxBytes: 512 * 1024,
		JPEGQuality:    82,
	})
	if err != nil {
		t.Fatalf("PrepareOutboundImage failed: %v", err)
	}
	if !compressed {
		t.Fatal("expected oversized PNG to be marked compressed")
	}
	if mime != "image/jpeg" || ext != ".jpg" {
		t.Fatalf("expected image/jpeg (.jpg), got %s (%s)", mime, ext)
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(out))
	if err != nil {
		t.Fatalf("DecodeConfig on output failed: %v", err)
	}
	if cfg.Width != 1280 || cfg.Height != 853 {
		t.Fatalf("expected downscaled 1280x853, got %dx%d", cfg.Width, cfg.Height)
	}
	if len(out) >= rawBuf.Len() {
		t.Fatalf("expected compressed output (%d) smaller than raw PNG (%d)", len(out), rawBuf.Len())
	}
}

func TestPrepareOutboundImage_PreservesSmallTransparentPNG(t *testing.T) {
	src := image.NewNRGBA(image.Rect(0, 0, 128, 128))
	src.SetNRGBA(10, 10, color.NRGBA{R: 255, G: 0, B: 0, A: 128})
	var rawBuf bytes.Buffer
	if err := png.Encode(&rawBuf, src); err != nil {
		t.Fatalf("png.Encode: %v", err)
	}

	out, mime, ext, _, err := PrepareOutboundImage(rawBuf.Bytes(), OutboundImageOptions{})
	if err != nil {
		t.Fatalf("PrepareOutboundImage failed: %v", err)
	}
	if mime != "image/png" || ext != ".png" {
		t.Fatalf("expected small transparent PNG to remain image/png, got %s (%s)", mime, ext)
	}
	if len(out) == 0 {
		t.Fatal("expected non-empty PNG output")
	}
}
