package tui

import (
	"fmt"
	"strings"

	"nostr_bbs/pkg/client"
	"nostr_bbs/pkg/core"
	"nostr_bbs/pkg/media"
	"nostr_bbs/pkg/models"
)

// PasteClipboardImageForTUI reads an image from the OS clipboard, strips EXIF/auto-compresses it,
// and writes it to a private staged file ready to be attached in TUI DM or Secret Group chat.
func PasteClipboardImageForTUI() (string, error) {
	raw, err := media.ReadSystemClipboardImage()
	if err != nil {
		return "", err
	}
	stagedPath, _, _, _, _, _, err := media.StageOutboundImageBytes(raw, "tui_clipboard.png")
	if err != nil {
		return "", err
	}
	return stagedPath, nil
}

// tuiPromptLine renders a compact inline prompt box and reads a line from keyChan.
func tuiPromptLine(keyChan <-chan KeyEvent, title, label string) string {
	var buf []rune
	for {
		w, h := GetTermSize()
		bw := min(64, max(36, w-8))
		bx := max(1, (w-bw)/2)
		by := max(2, h/2-2)
		fmt.Printf("\033[%d;%dH\033[44;97m┌─ %s %s┐\033[0m", by, bx, title, strings.Repeat("─", max(0, bw-len(title)-5)))
		fmt.Printf("\033[%d;%dH\033[44;97m│ %-*s │\033[0m", by+1, bx, bw-4, label)
		val := string(buf)
		if len([]rune(val)) > bw-6 {
			r := []rune(val)
			val = string(r[len(r)-(bw-6):])
		}
		fmt.Printf("\033[%d;%dH\033[44;93m│ %-*s │\033[0m", by+2, bx, bw-4, val+"_")
		fmt.Printf("\033[%d;%dH\033[44;97m└%s┘\033[0m", by+3, bx, strings.Repeat("─", max(0, bw-2)))

		ev, ok := <-keyChan
		if !ok || ev.Type == KeyEsc {
			return ""
		}
		if ev.Type == KeyEnter {
			return string(buf)
		}
		if ev.Type == KeyBackspace {
			if len(buf) > 0 {
				buf = buf[:len(buf)-1]
			}
		} else if ev.Type == KeyRune && ev.Rune >= 32 {
			buf = append(buf, ev.Rune)
		}
	}
}

// ForwardEchoToDMDialog lets a TUI user forward an echo conference post to a DM contact with optional commentary.
func ForwardEchoToDMDialog(c *client.NostrClient, keyChan <-chan KeyEvent, msg *models.Message) {
	if c == nil || msg == nil {
		return
	}
	target := strings.TrimSpace(tuiPromptLine(keyChan, "Forward to DM", "Recipient (nick / npub / hex):"))
	if target == "" {
		return
	}
	commentary := strings.TrimSpace(tuiPromptLine(keyChan, "Forward to DM", "Commentary (optional):"))
	attachRef := ""
	if msg.MediaAttachment != nil && msg.MediaAttachment.URL != "" {
		attachRef = msg.MediaAttachment.URL
	}
	eng := core.NewEngineWithClient(c)
	if err := eng.ForwardEchoMessageToDM(target, c.Area, msg.ID, msg.From, msg.Subj, msg.Body, commentary, attachRef); err != nil {
		c.SetStatus(fmt.Sprintf("Forward error: %v", err))
		return
	}
	c.SetStatus(fmt.Sprintf("↪ Forwarded to %s", target))
}
