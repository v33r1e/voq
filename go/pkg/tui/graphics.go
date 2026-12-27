package tui

import (
	"encoding/base64"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"nostr_bbs/pkg/client"
	"nostr_bbs/pkg/models"
)

func DetectTerminalHDGraphics() string {
	termProg := strings.ToLower(os.Getenv("TERM_PROGRAM"))
	lcTerm := strings.ToLower(os.Getenv("LC_TERMINAL"))
	term := strings.ToLower(os.Getenv("TERM"))
	wtSession := os.Getenv("WT_SESSION")

	if strings.Contains(termProg, "iterm") || strings.Contains(lcTerm, "iterm") {
		return "iTerm2"
	}
	if strings.Contains(termProg, "vscode") {
		return "VS Code Terminal"
	}
	if strings.Contains(termProg, "wezterm") {
		return "WezTerm"
	}
	if strings.Contains(termProg, "ghostty") {
		return "Ghostty"
	}
	if strings.Contains(term, "kitty") || os.Getenv("KITTY_WINDOW_ID") != "" {
		return "Kitty"
	}
	if wtSession != "" {
		return "Windows Terminal"
	}
	return ""
}

func isImageBytes(b []byte) bool {
	if len(b) < 4 {
		return false
	}
	// JPEG: FF D8 FF
	if b[0] == 0xFF && b[1] == 0xD8 && b[2] == 0xFF {
		return true
	}
	// PNG: 89 50 4E 47
	if len(b) >= 8 && b[0] == 0x89 && b[1] == 'P' && b[2] == 'N' && b[3] == 'G' {
		return true
	}
	// GIF: GIF87a or GIF89a
	if len(b) >= 6 && string(b[:3]) == "GIF" {
		return true
	}
	// WebP: RIFF....WEBP
	if len(b) >= 12 && string(b[:4]) == "RIFF" && string(b[8:12]) == "WEBP" {
		return true
	}
	// BMP: BM
	if b[0] == 'B' && b[1] == 'M' {
		return true
	}
	return false
}

func RenderHDInline(rawBytes []byte, x, y, widthCells, heightCells int) {
	if len(rawBytes) == 0 || !isImageBytes(rawBytes) {
		return
	}
	b64Data := base64.StdEncoding.EncodeToString(rawBytes)
	cmd := fmt.Sprintf("\0337\033[%d;%dH\033]1337;File=inline=1;width=%dcells;height=%dcells;preserveAspectRatio=1:%s\007\0338",
		y+1, x+1, widthCells, heightCells, b64Data)
	_, _ = os.Stdout.WriteString(cmd)
}

func SaveAttachment(c *client.NostrClient, msg *models.Message) (string, string) {
	if msg == nil || msg.ImageAttachment == nil {
		return "", T("err_no_attachment")
	}

	att := msg.ImageAttachment
	name, _ := att["name"].(string)
	if name == "" {
		name = "attachment.bin"
	}

	var rawBytes []byte
	if rb, ok := att["raw_bytes"].([]byte); ok && len(rb) > 0 {
		rawBytes = rb
	} else if dataURI, ok := att["data"].(string); ok && strings.Contains(dataURI, "base64,") {
		parts := strings.SplitN(dataURI, "base64,", 2)
		if len(parts) == 2 {
			decoded, err := base64.StdEncoding.DecodeString(parts[1])
			if err == nil {
				rawBytes = decoded
			}
		}
	}

	if len(rawBytes) == 0 {
		return "", T("err_read_file")
	}

	userNick := "user"
	if c != nil && c.Nickname != "" {
		userNick = c.Nickname
	}
	downloadDir := filepath.Join(userNick, "downloads")
	_ = os.MkdirAll(downloadDir, 0755)

	destPath := filepath.Join(downloadDir, name)
	if _, err := os.Stat(destPath); err == nil {
		ext := filepath.Ext(name)
		base := strings.TrimSuffix(name, ext)
		destPath = filepath.Join(downloadDir, fmt.Sprintf("%s_%d%s", base, time.Now().Unix()%10000, ext))
	}

	err := os.WriteFile(destPath, rawBytes, 0644)
	if err != nil {
		return "", T("err_save_format", err)
	}

	return destPath, T("file_saved_format", filepath.Base(destPath), destPath)
}

func OpenFileInSystemExplorer(filePath string) {
	if filePath == "" {
		return
	}
	cleanPath := filepath.Clean(filePath)

	switch runtime.GOOS {
	case "darwin":
		_ = exec.Command("open", "-R", cleanPath).Start()
	case "windows":
		_ = exec.Command("explorer", "/select,"+cleanPath).Start()
	default:
		_ = exec.Command("xdg-open", filepath.Dir(cleanPath)).Start()
	}
}
