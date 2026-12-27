package media

import (
	"bytes"
	"path/filepath"
	"strings"
	"unicode"
)

// ContentKind represents the magic-byte detected category of a payload.
type ContentKind string

const (
	KindUnknown    ContentKind = "unknown"
	KindImage      ContentKind = "image"
	KindSVG        ContentKind = "svg"
	KindHTML       ContentKind = "html"
	KindPDF        ContentKind = "pdf"
	KindVideo      ContentKind = "video"
	KindAudio      ContentKind = "audio"
	KindArchive    ContentKind = "archive"
	KindOfficeZIP  ContentKind = "office_zip"
	KindExecutable ContentKind = "executable"
)

// FileClassification describes the detected type and spoofing status of an attachment.
type FileClassification struct {
	Kind          ContentKind
	MimeType      string
	IsExecutable  bool
	IsActiveWeb   bool
	ExtensionRisk bool
	Spoofed       bool
}

var executableExtensions = map[string]bool{
	".exe": true, ".dll": true, ".scr": true, ".com": true, ".bat": true,
	".cmd": true, ".ps1": true, ".vbs": true, ".vbe": true, ".js": true,
	".jse": true, ".wsf": true, ".wsh": true, ".msi": true, ".msp": true,
	".lnk": true, ".pif": true, ".cpl": true, ".hta": true, ".jar": true,
	".apk": true, ".app": true, ".dmg": true, ".pkg": true, ".sh": true,
	".bash": true, ".zsh": true, ".command": true, ".run": true, ".bin": true,
	".elf": true, ".so": true, ".dylib": true,
}

var officeExtensions = map[string]bool{
	".docx": true, ".xlsx": true, ".pptx": true,
	".docm": true, ".xlsm": true, ".pptm": true,
}

// SanitizeFilename strips Bidi override characters (U+202A-U+202E, U+2066-U+2069),
// control characters, and path separators, returning a safe base filename.
func SanitizeFilename(name string) string {
	var b strings.Builder
	b.Grow(len(name))
	for _, r := range name {
		// Strip Bidi override/isolate controls and BOM/zero-width tricks
		if (r >= 0x202A && r <= 0x202E) ||
			(r >= 0x2066 && r <= 0x2069) ||
			r == 0x200E || r == 0x200F || r == 0x061C || r == 0xFEFF {
			continue
		}
		if unicode.IsControl(r) {
			continue
		}
		if r == '/' || r == '\\' || r == 0 {
			b.WriteRune('_')
			continue
		}
		b.WriteRune(r)
	}
	clean := strings.TrimSpace(b.String())
	clean = filepath.Base(clean)
	clean = strings.Trim(clean, ". ")
	if clean == "" || clean == "." || clean == ".." {
		return "attachment"
	}
	if len(clean) > 200 {
		ext := filepath.Ext(clean)
		if len(ext) > 20 {
			ext = ""
		}
		clean = clean[:200-len(ext)] + ext
	}
	return clean
}

// ClassifyBytes inspects magic bytes first and compares with the filename extension
// to detect spoofed extensions (e.g. HTML or EXE disguised as .jpg).
func ClassifyBytes(data []byte, filename string) FileClassification {
	ext := strings.ToLower(filepath.Ext(SanitizeFilename(filename)))
	res := FileClassification{
		Kind:          KindUnknown,
		MimeType:      "application/octet-stream",
		ExtensionRisk: executableExtensions[ext],
	}

	if len(data) == 0 {
		if res.ExtensionRisk {
			res.Kind = KindExecutable
			res.IsExecutable = true
		}
		return res
	}

	trimmed := bytes.TrimSpace(data)
	if len(trimmed) > 512 {
		trimmed = trimmed[:512]
	}
	lowerHead := bytes.ToLower(trimmed)

	switch {
	// Executables & Scripts
	case len(data) >= 2 && data[0] == 'M' && data[1] == 'Z':
		res.Kind = KindExecutable
		res.MimeType = "application/vnd.microsoft.portable-executable"
		res.IsExecutable = true
	case len(data) >= 4 && string(data[:4]) == "\x7fELF":
		res.Kind = KindExecutable
		res.MimeType = "application/x-elf"
		res.IsExecutable = true
	case len(data) >= 4 && isMachOMagic(data[:4]):
		res.Kind = KindExecutable
		res.MimeType = "application/x-mach-binary"
		res.IsExecutable = true
	case len(data) >= 4 && string(data[:4]) == "L\x00\x00\x00" && ext == ".lnk":
		res.Kind = KindExecutable
		res.MimeType = "application/x-ms-shortcut"
		res.IsExecutable = true
	case bytes.HasPrefix(trimmed, []byte("#!")):
		res.Kind = KindExecutable
		res.MimeType = "text/x-shellscript"
		res.IsExecutable = true

	// Active Web / SVG / HTML
	case bytes.Contains(lowerHead, []byte("<svg")):
		res.Kind = KindSVG
		res.MimeType = "image/svg+xml"
		res.IsActiveWeb = true
	case bytes.HasPrefix(lowerHead, []byte("<!doctype html")) ||
		bytes.HasPrefix(lowerHead, []byte("<html")) ||
		bytes.Contains(lowerHead, []byte("<script")):
		res.Kind = KindHTML
		res.MimeType = "text/html"
		res.IsActiveWeb = true

	// PDF
	case bytes.HasPrefix(bytes.TrimLeft(data, "\xef\xbb\xbf \t\r\n"), []byte("%PDF-")):
		res.Kind = KindPDF
		res.MimeType = "application/pdf"

	// Raster Images
	case len(data) >= 3 && data[0] == 0xFF && data[1] == 0xD8 && data[2] == 0xFF:
		res.Kind = KindImage
		res.MimeType = "image/jpeg"
	case len(data) >= 8 && string(data[:8]) == "\x89PNG\r\n\x1a\n":
		res.Kind = KindImage
		res.MimeType = "image/png"
	case len(data) >= 6 && (string(data[:6]) == "GIF87a" || string(data[:6]) == "GIF89a"):
		res.Kind = KindImage
		res.MimeType = "image/gif"
	case len(data) >= 12 && string(data[:4]) == "RIFF" && string(data[8:12]) == "WEBP":
		res.Kind = KindImage
		res.MimeType = "image/webp"

	// Video / Audio Containers
	case len(data) >= 12 && string(data[4:8]) == "ftyp":
		res.Kind = KindVideo
		res.MimeType = "video/mp4"
	case len(data) >= 4 && string(data[:4]) == "\x1a\x45\xdf\xa3":
		res.Kind = KindVideo
		res.MimeType = "video/webm"
	case len(data) >= 4 && string(data[:4]) == "OggS":
		res.Kind = KindAudio
		res.MimeType = "audio/ogg"
	case len(data) >= 12 && string(data[:4]) == "RIFF" && string(data[8:12]) == "WAVE":
		res.Kind = KindAudio
		res.MimeType = "audio/wav"
	case len(data) >= 3 && string(data[:3]) == "ID3" || (len(data) >= 2 && data[0] == 0xFF && (data[1]&0xE0) == 0xE0):
		res.Kind = KindAudio
		res.MimeType = "audio/mpeg"

	// ZIP-based (APK, Office, regular ZIP)
	case len(data) >= 4 && string(data[:4]) == "PK\x03\x04":
		if ext == ".apk" || bytes.Contains(data[:minInt(len(data), 4096)], []byte("AndroidManifest.xml")) {
			res.Kind = KindExecutable
			res.MimeType = "application/vnd.android.package-archive"
			res.IsExecutable = true
		} else if officeExtensions[ext] {
			res.Kind = KindOfficeZIP
			res.MimeType = "application/vnd.openxmlformats-officedocument"
		} else {
			res.Kind = KindArchive
			res.MimeType = "application/zip"
		}
	}

	// If extension is executable even when magic bytes are text/unknown, mark executable.
	if res.ExtensionRisk && res.Kind == KindUnknown {
		res.Kind = KindExecutable
		res.IsExecutable = true
	}

	// Detect spoofing: extension claims image/video/pdf while payload is executable or active web.
	if isMediaOrDocExtension(ext) && (res.IsExecutable || res.IsActiveWeb) {
		res.Spoofed = true
	}
	if isImageExtension(ext) && res.Kind != KindUnknown && res.Kind != KindImage {
		res.Spoofed = true
	}

	return res
}

func isMachOMagic(b []byte) bool {
	if len(b) < 4 {
		return false
	}
	m := string(b[:4])
	return m == "\xfe\xed\xfa\xce" || m == "\xce\xfa\xed\xfe" ||
		m == "\xfe\xed\xfa\xcf" || m == "\xcf\xfa\xed\xfe" ||
		m == "\xca\xfe\xba\xbe"
}

func isImageExtension(ext string) bool {
	switch ext {
	case ".jpg", ".jpeg", ".png", ".gif", ".webp", ".bmp":
		return true
	default:
		return false
	}
}

func isMediaOrDocExtension(ext string) bool {
	if isImageExtension(ext) {
		return true
	}
	switch ext {
	case ".mp4", ".m4v", ".webm", ".mov", ".mkv", ".mp3", ".ogg", ".opus", ".wav", ".pdf", ".docx", ".xlsx", ".pptx", ".txt":
		return true
	default:
		return false
	}
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}
