package gui

import (
	"encoding/base64"
	"fmt"
	"net/url"
	"os"
	"strings"

	"nostr_bbs/pkg/media"
)

func cleanClipboardText(text string) string {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")
	text = strings.ReplaceAll(text, "\u00a0", " ")
	return text
}

func getSystemClipboard() string {
	out, err := media.ReadSystemClipboardText()
	if err != nil {
		return ""
	}
	return cleanClipboardText(out)
}

func setSystemClipboard(text string) {
	_ = media.WriteSystemClipboardText(text)
}

func isBurnMediaSource(source string, isBurn bool) bool {
	if isBurn {
		return true
	}
	lower := strings.ToLower(strings.TrimSpace(source))
	return strings.Contains(lower, "/burn-media") || strings.Contains(lower, "burn_image") || strings.Contains(lower, "burn_after_unblur")
}

func decodeDataURLBytes(dataURL string) ([]byte, error) {
	trimmed := strings.TrimSpace(dataURL)
	if !strings.HasPrefix(trimmed, "data:") {
		return nil, fmt.Errorf("not a data URL")
	}
	comma := strings.IndexByte(trimmed, ',')
	if comma < 0 {
		return nil, fmt.Errorf("malformed data URL")
	}
	meta := strings.ToLower(trimmed[5:comma])
	if !strings.Contains(meta, ";base64") {
		return nil, fmt.Errorf("only base64 data URLs are supported")
	}
	return base64.StdEncoding.DecodeString(trimmed[comma+1:])
}

type stagedImageResult struct {
	OK         bool   `json:"ok"`
	Error      string `json:"error,omitempty"`
	Path       string `json:"path,omitempty"`
	Name       string `json:"name,omitempty"`
	PreviewURL string `json:"preview_url,omitempty"`
	MimeType   string `json:"mime_type,omitempty"`
	Compressed bool   `json:"compressed,omitempty"`
	Size       int    `json:"size,omitempty"`
}

func stageImageFromDataURL(dataURL, fileName string) stagedImageResult {
	raw, err := decodeDataURLBytes(dataURL)
	if err != nil {
		return stagedImageResult{OK: false, Error: err.Error()}
	}
	path, name, previewURL, mime, comp, sz, err := media.StageOutboundImageBytes(raw, fileName)
	if err != nil {
		return stagedImageResult{OK: false, Error: err.Error()}
	}
	return stagedImageResult{
		OK:         true,
		Path:       path,
		Name:       name,
		PreviewURL: previewURL,
		MimeType:   mime,
		Compressed: comp,
		Size:       sz,
	}
}

func stageImageFromSystemClipboard() stagedImageResult {
	raw, err := media.ReadSystemClipboardImage()
	if err != nil {
		return stagedImageResult{OK: false, Error: err.Error()}
	}
	path, name, previewURL, mime, comp, sz, err := media.StageOutboundImageBytes(raw, "")
	if err != nil {
		return stagedImageResult{OK: false, Error: err.Error()}
	}
	return stagedImageResult{
		OK:         true,
		Path:       path,
		Name:       name,
		PreviewURL: previewURL,
		MimeType:   mime,
		Compressed: comp,
		Size:       sz,
	}
}

func copyImageSourceToClipboard(source string, isBurn bool, allowedRoots []string) error {
	if isBurnMediaSource(source, isBurn) {
		return fmt.Errorf("copying burn-after-unblur media is prohibited")
	}
	trimmed := strings.TrimSpace(source)
	if trimmed == "" {
		return fmt.Errorf("empty image source")
	}
	var raw []byte
	var err error
	if strings.HasPrefix(trimmed, "data:") {
		raw, err = decodeDataURLBytes(trimmed)
	} else {
		// Support /media?path=...&token=... URLs as well as direct allowed download paths
		filePath := trimmed
		if strings.Contains(trimmed, "/media?") {
			if u, uErr := url.Parse(trimmed); uErr == nil {
				if p := u.Query().Get("path"); p != "" {
					filePath = p
				}
			}
		}
		resolved, _, rErr := resolveAllowedDownloadFile(filePath, allowedRoots)
		if rErr != nil {
			return rErr
		}
		raw, err = os.ReadFile(resolved)
	}
	if err != nil {
		return err
	}
	return media.WriteSystemClipboardImage(raw)
}

