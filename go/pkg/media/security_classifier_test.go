package media

import "testing"

func TestSanitizeFilename(t *testing.T) {
	// U+202E (RLO) spoofing: invoice_<RLO>gpj.exe -> displays as invoice_exe.jpg
	spoofed := "invoice_\u202Egpj.exe"
	got := SanitizeFilename(spoofed)
	if got != "invoice_gpj.exe" {
		t.Fatalf("expected RLO stripped to invoice_gpj.exe, got %q", got)
	}

	// Path traversal and control chars
	tricky := "../../etc/\x00passwd\n.txt"
	got2 := SanitizeFilename(tricky)
	if got2 != "_.._etc_passwd.txt" {
		t.Fatalf("unexpected sanitized path-like name: %q", got2)
	}

	if empty := SanitizeFilename("\u202E\x00   "); empty != "attachment" {
		t.Fatalf("expected fallback attachment, got %q", empty)
	}
}

func TestClassifyBytesSpoofDetection(t *testing.T) {
	// HTML disguised as .jpg
	htmlAsJpg := ClassifyBytes([]byte("<html><script>alert(1)</script></html>"), "photo.jpg")
	if htmlAsJpg.Kind != KindHTML || !htmlAsJpg.IsActiveWeb || !htmlAsJpg.Spoofed {
		t.Fatalf("expected HTML spoofed as jpg, got %+v", htmlAsJpg)
	}

	// PE/EXE disguised as .jpg
	exeAsJpg := ClassifyBytes([]byte("MZ\x90\x00\x03\x00\x00\x00"), "avatar.jpg")
	if exeAsJpg.Kind != KindExecutable || !exeAsJpg.IsExecutable || !exeAsJpg.Spoofed {
		t.Fatalf("expected EXE spoofed as jpg, got %+v", exeAsJpg)
	}

	// ELF binary without extension
	elf := ClassifyBytes([]byte("\x7fELF\x02\x01\x01\x00"), "readme")
	if elf.Kind != KindExecutable || !elf.IsExecutable {
		t.Fatalf("expected ELF executable, got %+v", elf)
	}

	// SVG disguised as .png
	svgAsPng := ClassifyBytes([]byte(`<svg xmlns="http://www.w3.org/2000/svg"><script/></svg>`), "icon.png")
	if svgAsPng.Kind != KindSVG || !svgAsPng.IsActiveWeb || !svgAsPng.Spoofed {
		t.Fatalf("expected SVG spoofed as png, got %+v", svgAsPng)
	}

	// Valid JPEG
	jpg := ClassifyBytes([]byte{0xFF, 0xD8, 0xFF, 0xE0, 0x00, 0x10}, "photo.jpg")
	if jpg.Kind != KindImage || jpg.Spoofed || jpg.IsExecutable {
		t.Fatalf("expected valid image, got %+v", jpg)
	}
}
