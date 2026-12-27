package gui

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/color"
	"image/png"
	"os"
	"testing"

	"nostr_bbs/pkg/media"
)

func makeTinyPNGDataURL(t *testing.T) string {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 16, 16))
	img.SetRGBA(4, 4, color.RGBA{R: 20, G: 180, B: 90, A: 255})
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("png.Encode: %v", err)
	}
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(buf.Bytes())
}

func TestStageImageFromDataURL_AndDiscard(t *testing.T) {
	dataURL := makeTinyPNGDataURL(t)
	res := stageImageFromDataURL(dataURL, "screenshot.png")
	if !res.OK || res.Path == "" || res.PreviewURL == "" {
		t.Fatalf("expected successful staging, got: %+v", res)
	}
	if _, err := os.Stat(res.Path); err != nil {
		t.Fatalf("expected staged file to exist at %s: %v", res.Path, err)
	}

	media.DiscardStagedImage(res.Path)
	if _, err := os.Stat(res.Path); !os.IsNotExist(err) {
		t.Fatalf("expected staged file to be removed after DiscardStagedImage")
	}

	// Reject SVG data URL
	svgDataURL := "data:image/svg+xml;base64," + base64.StdEncoding.EncodeToString([]byte(`<svg xmlns="http://www.w3.org/2000/svg"></svg>`))
	svgRes := stageImageFromDataURL(svgDataURL, "evil.svg")
	if svgRes.OK {
		t.Fatalf("expected SVG data URL to be rejected, got: %+v", svgRes)
	}
}

func TestCopyImageSourceToClipboard_RejectsBurnMedia(t *testing.T) {
	dataURL := makeTinyPNGDataURL(t)
	if err := copyImageSourceToClipboard(dataURL, true, nil); err == nil {
		t.Fatal("expected copyImageSourceToClipboard to reject isBurn=true")
	}
	if err := copyImageSourceToClipboard("http://127.0.0.1:9999/burn-media?oneshot=abc", false, nil); err == nil {
		t.Fatal("expected copyImageSourceToClipboard to reject /burn-media URL")
	}
}
