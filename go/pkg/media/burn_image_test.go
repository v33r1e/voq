package media

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"strings"
	"testing"
)

func makeSamplePNG(w, h int) []byte {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetRGBA(x, y, color.RGBA{R: uint8(x % 256), G: uint8(y % 256), B: 180, A: 255})
		}
	}
	var buf bytes.Buffer
	_ = png.Encode(&buf, img)
	return buf.Bytes()
}

func TestBurnImage_EncryptDecryptAndTamperRejection(t *testing.T) {
	raw := makeSamplePNG(160, 120)

	// Invalid TTL rejected
	if _, err := EncryptBurnImage(raw, 0); err == nil {
		t.Fatalf("expected error for TTL=0")
	}
	if _, err := EncryptBurnImage(raw, 301); err == nil {
		t.Fatalf("expected error for TTL=301")
	}
	// SVG rejected
	if _, err := EncryptBurnImage([]byte(`<svg xmlns="http://www.w3.org/2000/svg"></svg>`), 5); err == nil {
		t.Fatalf("expected SVG rejection")
	}

	bundle, err := EncryptBurnImage(raw, 5)
	if err != nil {
		t.Fatalf("EncryptBurnImage failed: %v", err)
	}
	if bundle.BurnID == "" || bundle.KeyB64 == "" || bundle.NonceB64 == "" || bundle.CipherB64 == "" {
		t.Fatalf("incomplete bundle: %+v", bundle)
	}
	if !strings.HasPrefix(bundle.ThumbBlurB64, "data:image/jpeg;base64,") {
		t.Fatalf("expected irreversible blur JPEG data URL, got %q", bundle.ThumbBlurB64[:min(30, len(bundle.ThumbBlurB64))])
	}

	plain, err := DecryptBurnImage(bundle.BurnID, bundle.KeyB64, bundle.NonceB64, bundle.CiphertextSHA256, bundle.CipherB64)
	if err != nil {
		t.Fatalf("DecryptBurnImage failed: %v", err)
	}
	if len(plain) == 0 {
		t.Fatalf("expected non-empty decrypted image")
	}
	clear(plain)

	// Wrong BurnID (AAD mismatch) must fail
	if _, err := DecryptBurnImage("deadbeef", bundle.KeyB64, bundle.NonceB64, bundle.CiphertextSHA256, bundle.CipherB64); err == nil {
		t.Fatalf("expected AAD mismatch failure for wrong burn ID")
	}
	// Wrong SHA256 must fail
	if _, err := DecryptBurnImage(bundle.BurnID, bundle.KeyB64, bundle.NonceB64, "0000", bundle.CipherB64); err == nil {
		t.Fatalf("expected SHA256 mismatch failure")
	}
}
