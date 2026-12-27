package media

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"image"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

func stagedImagesDir() string {
	return filepath.Join(os.TempDir(), "voq_staged_img")
}

// CleanupStagedImages removes any leftover temporary staged images from prior runs.
func CleanupStagedImages() {
	dir := stagedImagesDir()
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, ent := range entries {
		if !ent.IsDir() {
			_ = os.Remove(filepath.Join(dir, ent.Name()))
		}
	}
}

// DiscardStagedImage deletes a staged image file if it resides inside the private staging directory.
func DiscardStagedImage(path string) {
	if strings.TrimSpace(path) == "" {
		return
	}
	clean := filepath.Clean(path)
	dir := filepath.Clean(stagedImagesDir())
	if strings.HasPrefix(clean, dir+string(filepath.Separator)) {
		_ = os.Remove(clean)
	}
}

// StageOutboundImageBytes validates, strips EXIF/metadata, auto-compresses oversized images,
// writes the prepared image to a 0600 file in the private staging directory, and returns
// its path, a base64 preview data URL, MIME type, and whether compression was applied.
func StageOutboundImageBytes(raw []byte, origName string) (stagedPath, fileName, previewDataURL, mimeType string, compressed bool, outSize int, err error) {
	prepared, mime, ext, wasComp, err := PrepareOutboundImage(raw, OutboundImageOptions{})
	if err != nil {
		return "", "", "", "", false, 0, err
	}

	dir := stagedImagesDir()
	if err := os.MkdirAll(dir, 0700); err != nil {
		return "", "", "", "", false, 0, fmt.Errorf("create staging dir: %w", err)
	}

	var rnd [8]byte
	_, _ = rand.Read(rnd[:])
	base := strings.TrimSpace(origName)
	if base == "" {
		base = "clipboard_" + hex.EncodeToString(rnd[:4]) + ext
	} else {
		base = filepath.Base(base)
		base = strings.TrimSuffix(base, filepath.Ext(base)) + ext
	}
	stagedPath = filepath.Join(dir, hex.EncodeToString(rnd[:])+"_"+base)
	if err := os.WriteFile(stagedPath, prepared, 0600); err != nil {
		return "", "", "", "", false, 0, fmt.Errorf("write staged image: %w", err)
	}

	// Build a lightweight preview data URL (using prepared bytes if <= 256KB, else downscaled thumbnail)
	prevBytes := prepared
	prevMime := mime
	if len(prepared) > 256*1024 {
		if thumb, tMime, _, _, tErr := PrepareOutboundImage(prepared, OutboundImageOptions{
			MaxDimension:   320,
			TargetMaxBytes: 64 * 1024,
			JPEGQuality:    75,
		}); tErr == nil && len(thumb) > 0 {
			prevBytes = thumb
			prevMime = tMime
		}
	}
	previewDataURL = fmt.Sprintf("data:%s;base64,%s", prevMime, base64.StdEncoding.EncodeToString(prevBytes))
	return stagedPath, base, previewDataURL, mime, wasComp, len(prepared), nil
}

// ReadSystemClipboardImage reads a raster image from the OS clipboard (macOS, Windows, Linux).
func ReadSystemClipboardImage() ([]byte, error) {
	switch runtime.GOOS {
	case "darwin":
		return readDarwinClipboardImage()

	case "windows":
		tmp, err := os.CreateTemp("", "voq_clip_in_*.png")
		if err != nil {
			return nil, err
		}
		tmpPath := tmp.Name()
		_ = tmp.Close()
		defer os.Remove(tmpPath)

		ps := fmt.Sprintf(`Add-Type -AssemblyName System.Windows.Forms; Add-Type -AssemblyName System.Drawing;
$img = [System.Windows.Forms.Clipboard]::GetImage();
if ($null -ne $img) {
  $img.Save(%q, [System.Drawing.Imaging.ImageFormat]::Png);
  $img.Dispose();
  exit 0;
}
$files = [System.Windows.Forms.Clipboard]::GetFileDropList();
if ($null -ne $files -and $files.Count -gt 0) {
  $f = $files[0];
  if ($f -match '\.(png|jpe?g|gif|webp)$' -and (Test-Path -LiteralPath $f)) {
    Copy-Item -LiteralPath $f -Destination %q -Force;
    exit 0;
  }
}
exit 2`, tmpPath, tmpPath)
		cmd := exec.Command("powershell", "-NoProfile", "-WindowStyle", "Hidden", "-STA", "-Command", ps)
		HideExecWindow(cmd)
		if err := cmd.Run(); err != nil {
			return nil, errors.New("no image in clipboard")
		}
		data, err := os.ReadFile(tmpPath)
		if err != nil || len(data) == 0 {
			return nil, errors.New("clipboard image empty")
		}
		return data, nil

	case "linux":
		mimes := []string{"image/png", "image/jpeg", "image/webp", "image/gif"}
		if _, err := exec.LookPath("wl-paste"); err == nil {
			for _, m := range mimes {
				out, err := exec.Command("wl-paste", "--no-newline", "--type", m).Output()
				if err == nil && len(out) > 0 {
					return out, nil
				}
			}
		}
		if _, err := exec.LookPath("xclip"); err == nil {
			for _, m := range mimes {
				out, err := exec.Command("xclip", "-selection", "clipboard", "-t", m, "-o").Output()
				if err == nil && len(out) > 0 {
					return out, nil
				}
			}
		}
		return nil, errors.New("no image in clipboard (requires wl-paste or xclip on Linux)")
	default:
		return nil, errors.New("image clipboard not supported on this OS")
	}
}

// WriteSystemClipboardImage writes a validated raster image (converted to PNG) to the OS clipboard.
func WriteSystemClipboardImage(raw []byte) error {
	if _, _, _, err := DetectAllowedRasterFormat(raw); err != nil {
		return err
	}
	if _, _, err := CheckImageBounds(raw); err != nil {
		return err
	}
	img, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		return fmt.Errorf("decode image for clipboard: %w", err)
	}
	var pngBuf bytes.Buffer
	if err := png.Encode(&pngBuf, img); err != nil {
		return fmt.Errorf("encode png for clipboard: %w", err)
	}
	pngBytes := pngBuf.Bytes()

	switch runtime.GOOS {
	case "darwin":
		tmp, err := os.CreateTemp("", "voq_clip_out_*.png")
		if err != nil {
			return err
		}
		tmpPath := tmp.Name()
		_, wErr := tmp.Write(pngBytes)
		_ = tmp.Close()
		defer os.Remove(tmpPath)
		if wErr != nil {
			return wErr
		}
		script := fmt.Sprintf(`set the clipboard to (read (POSIX file %q) as «class PNGf»)`, tmpPath)
		return exec.Command("osascript", "-e", script).Run()

	case "windows":
		tmp, err := os.CreateTemp("", "voq_clip_out_*.png")
		if err != nil {
			return err
		}
		tmpPath := tmp.Name()
		_, wErr := tmp.Write(pngBytes)
		_ = tmp.Close()
		defer os.Remove(tmpPath)
		if wErr != nil {
			return wErr
		}
		ps := fmt.Sprintf(`Add-Type -AssemblyName System.Windows.Forms; Add-Type -AssemblyName System.Drawing; $img = [System.Drawing.Image]::FromFile(%q); [System.Windows.Forms.Clipboard]::SetImage($img); $img.Dispose()`, tmpPath)
		cmd := exec.Command("powershell", "-NoProfile", "-WindowStyle", "Hidden", "-STA", "-Command", ps)
		HideExecWindow(cmd)
		return cmd.Run()

	case "linux":
		if _, err := exec.LookPath("wl-copy"); err == nil {
			cmd := exec.Command("wl-copy", "--type", "image/png")
			cmd.Stdin = bytes.NewReader(pngBytes)
			if err := cmd.Run(); err == nil {
				return nil
			}
		}
		if _, err := exec.LookPath("xclip"); err == nil {
			cmd := exec.Command("xclip", "-selection", "clipboard", "-t", "image/png", "-i")
			cmd.Stdin = bytes.NewReader(pngBytes)
			return cmd.Run()
		}
		return errors.New("clipboard image copy requires wl-copy or xclip on Linux")
	default:
		return errors.New("image clipboard not supported on this OS")
	}
}
