package media

import (
	"bytes"
	"image"
	"image/color"
	"image/jpeg"
	"testing"

	"nostr_bbs/pkg/models"
)

func TestPipelineTrustedSaveOriginalAndStrangerBlocking(t *testing.T) {
	cfg := models.DefaultContentSecurityConfig(false) // Balanced

	// 1. Executable from stranger must be blocked
	_, err := ProcessIncomingAttachment([]byte("MZ\x90\x00"), "photo.jpg", cfg, models.TrustTierStrangers, false)
	if err == nil {
		t.Fatalf("expected executable from stranger to be blocked")
	}

	// 2. Trusted Contact with saveOriginal=true keeps raw image bytes untouched
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	img.Set(0, 0, color.RGBA{R: 10, G: 20, B: 30, A: 255})
	var raw bytes.Buffer
	_ = jpeg.Encode(&raw, img, &jpeg.Options{Quality: 90})
	rawWithComment := append(raw.Bytes(), []byte("ORIGINAL_TAIL")...)

	origRes, err := ProcessIncomingAttachment(rawWithComment, "pic.jpg", cfg, models.TrustTierTrusted, true)
	if err != nil {
		t.Fatalf("expected Trusted saveOriginal allowed, got %v", err)
	}
	if !bytes.Equal(origRes.Data, rawWithComment) || origRes.Sanitized {
		t.Fatalf("expected raw original bytes untouched when saveOriginal=true")
	}

	// 3. Trusted Contact without saveOriginal runs CDR and strips tail
	cdrRes, err := ProcessIncomingAttachment(rawWithComment, "pic.jpg", cfg, models.TrustTierTrusted, false)
	if err != nil {
		t.Fatalf("expected CDR to succeed, got %v", err)
	}
	if !cdrRes.Sanitized || bytes.Contains(cdrRes.Data, []byte("ORIGINAL_TAIL")) {
		t.Fatalf("expected CDR to sanitize and strip tail")
	}

	// 4. Outbound metadata stripping
	outBytes, outName := ProcessOutboundAttachment(rawWithComment, "my\u202Epic.jpg", cfg)
	if outName != "mypic.jpg" {
		t.Fatalf("expected outbound filename sanitized, got %q", outName)
	}
	if bytes.Contains(outBytes, []byte("ORIGINAL_TAIL")) {
		t.Fatalf("expected outbound sanitizer to strip tail/metadata")
	}
}
