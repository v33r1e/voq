package tui

import (
	"bytes"
	"fmt"
	"os"
	"strconv"
	"strings"

	"nostr_bbs/pkg/media"
)

func ClearScreen() {
	fmt.Print("\033[2J\033[H\033[?25l\033[?7l")
	if appFB != nil {
		appFB.Invalidate()
	}
}

func RestoreScreen() {
	fmt.Print("\033[?25h\033[0m\033[?7h\033[2J\033[H")
}

func MoveTo(y, x int) {
	fmt.Printf("\033[%d;%dH", y+1, x+1)
}

// FrameBuffer provides atomic differential double-buffered rendering to eliminate all terminal flicker and I/O lag
type FrameBuffer struct {
	W           int
	H           int
	Lines       [][]rune
	Styles      [][]string
	Transparent [][]bool

	PrevLines   [][]rune
	PrevStyles  [][]string
	ForceRedraw bool
}

func NewFrameBuffer(w, h int) *FrameBuffer {
	if w < 10 {
		w = 80
	}
	if h < 5 {
		h = 24
	}
	fb := &FrameBuffer{
		W:           w,
		H:           h,
		Lines:       make([][]rune, h),
		Styles:      make([][]string, h),
		Transparent: make([][]bool, h),
		PrevLines:   make([][]rune, h),
		PrevStyles:  make([][]string, h),
		ForceRedraw: true,
	}
	for y := 0; y < h; y++ {
		fb.Lines[y] = make([]rune, w)
		fb.Styles[y] = make([]string, w)
		fb.Transparent[y] = make([]bool, w)
		fb.PrevLines[y] = make([]rune, w)
		fb.PrevStyles[y] = make([]string, w)
		for x := 0; x < w; x++ {
			fb.Lines[y][x] = ' '
			fb.Styles[y][x] = StyleNormal
			fb.PrevLines[y][x] = 0
			fb.PrevStyles[y][x] = ""
		}
	}
	return fb
}

func (fb *FrameBuffer) Invalidate() {
	if fb != nil {
		fb.ForceRedraw = true
	}
}

func (fb *FrameBuffer) Reset(w, h int) {
	if fb == nil || fb.W != w || fb.H != h || len(fb.Lines) != h {
		*fb = *NewFrameBuffer(w, h)
		return
	}
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			fb.Lines[y][x] = ' '
			fb.Styles[y][x] = StyleNormal
			fb.Transparent[y][x] = false
		}
	}
}

func (fb *FrameBuffer) SetTransparentRect(y1, x1, y2, x2 int) {
	for y := max(0, y1); y <= min(fb.H-1, y2); y++ {
		for x := max(0, x1); x <= min(fb.W-1, x2); x++ {
			fb.Transparent[y][x] = true
		}
	}
}

func (fb *FrameBuffer) FillRect(y1, x1, y2, x2 int, style string) {
	for y := max(0, y1); y <= min(fb.H-1, y2); y++ {
		for x := max(0, x1); x <= min(fb.W-1, x2); x++ {
			fb.Lines[y][x] = ' '
			fb.Styles[y][x] = style
		}
	}
}

func (fb *FrameBuffer) PrintAt(y, x int, text string, style string) {
	if y < 0 || y >= fb.H {
		return
	}
	col := x
	for _, r := range text {
		rw := RuneWidth(r)
		if rw == 0 {
			continue // Skip zero-width (e.g. variation selectors)
		}
		if col >= 0 && col < fb.W {
			fb.Lines[y][col] = r
			fb.Styles[y][col] = style
		}
		if rw == 2 && col+1 >= 0 && col+1 < fb.W {
			fb.Lines[y][col+1] = 0 // Marker: occupied by left half of wide rune
			fb.Styles[y][col+1] = style
		}
		col += rw
	}
}

// PrintAtPadded prints text starting at (y, x) up to totalW cells, and pads any remaining width with spaces.
// It avoids any string allocations and handles multi-byte/wide Unicode runes accurately.
func (fb *FrameBuffer) PrintAtPadded(y, x int, text string, totalW int, style string) {
	if y < 0 || y >= fb.H || totalW <= 0 {
		return
	}
	col := x
	maxCol := min(fb.W, x+totalW)
	for _, r := range text {
		rw := RuneWidth(r)
		if rw == 0 {
			continue
		}
		if col+rw > maxCol {
			break
		}
		if col >= 0 && col < fb.W {
			fb.Lines[y][col] = r
			fb.Styles[y][col] = style
		}
		if rw == 2 && col+1 >= 0 && col+1 < fb.W {
			fb.Lines[y][col+1] = 0
			fb.Styles[y][col+1] = style
		}
		col += rw
	}
	for ; col < maxCol; col++ {
		if col >= 0 && col < fb.W {
			fb.Lines[y][col] = ' '
			fb.Styles[y][col] = style
		}
	}
}

func (fb *FrameBuffer) DrawBox(y1, x1, y2, x2 int, title, style string) {
	if y1 < 0 || y2 >= fb.H || x1 < 0 || x2 >= fb.W || x2-x1 < 1 || y2-y1 < 1 {
		return
	}

	w := x2 - x1 + 1

	// Top line
	top := "┌" + strings.Repeat("─", w-2) + "┐"
	if title != "" && len([]rune(title))+4 < w {
		titlePadded := fmt.Sprintf("┤ %s ├", title)
		startIdx := (w - len([]rune(titlePadded))) / 2
		runes := []rune(top)
		copy(runes[startIdx:], []rune(titlePadded))
		top = string(runes)
	}
	fb.PrintAt(y1, x1, top, style)

	// Middle lines
	for y := y1 + 1; y < y2; y++ {
		fb.PrintAt(y, x1, "│", style)
		fb.PrintAt(y, x2, "│", style)
	}

	// Bottom line
	bottom := "└" + strings.Repeat("─", w-2) + "┘"
	fb.PrintAt(y2, x1, bottom, style)
}

func (fb *FrameBuffer) Flush() {
	if fb == nil || fb.W <= 0 || fb.H <= 0 {
		return
	}

	var buf bytes.Buffer
	buf.Grow(fb.W * fb.H * 4)
	buf.WriteString("\033[?25l\033[?7l") // Hide cursor, ensure auto-wrap is disabled

	hasChanges := false
	for y := 0; y < fb.H; y++ {
		maxX := fb.W
		if y == fb.H-1 {
			maxX = fb.W - 1 // Never touch bottom-right cell
		}

		// Differential check: skip lines that did not change
		if !fb.ForceRedraw && fb.PrevLines != nil && len(fb.PrevLines) > y && fb.PrevStyles != nil && len(fb.PrevStyles) > y {
			lineChanged := false
			for x := 0; x < maxX; x++ {
				if fb.Lines[y][x] != fb.PrevLines[y][x] || fb.Styles[y][x] != fb.PrevStyles[y][x] {
					lineChanged = true
					break
				}
			}
			if !lineChanged {
				continue
			}
		}

		hasChanges = true
		curStyle := ""
		inTransparent := false
		lineStarted := false

		for x := 0; x < maxX; x++ {
			if fb.Transparent != nil && len(fb.Transparent) > y && len(fb.Transparent[y]) > x && fb.Transparent[y][x] {
				inTransparent = true
				continue
			}

			// Marker for right half of a wide rune -> skip printing (terminal already drew it)
			if fb.Lines[y][x] == 0 {
				continue
			}

			if inTransparent || !lineStarted {
				buf.WriteString("\033[")
				buf.WriteString(strconv.Itoa(y + 1))
				buf.WriteString(";")
				buf.WriteString(strconv.Itoa(x + 1))
				buf.WriteString("H")
				curStyle = ""
				inTransparent = false
				lineStarted = true
			}

			st := fb.Styles[y][x]
			if st != curStyle {
				buf.WriteString(Reset)
				buf.WriteString(st)
				curStyle = st
			}
			buf.WriteRune(fb.Lines[y][x])
		}
		if lineStarted {
			buf.WriteString(Reset)
		}

		// Update previous frame line buffer
		if fb.PrevLines != nil && len(fb.PrevLines) > y {
			copy(fb.PrevLines[y], fb.Lines[y])
		}
		if fb.PrevStyles != nil && len(fb.PrevStyles) > y {
			copy(fb.PrevStyles[y], fb.Styles[y])
		}
	}

	fb.ForceRedraw = false

	if !hasChanges {
		return // Zero I/O overhead on identical frames
	}

	// Park cursor at top-left so no stray output scrolls bottom line
	buf.WriteString("\033[1;1H")
	_, _ = os.Stdout.Write(buf.Bytes())
}

// ModalBuffer provides atomic buffered rendering for modal dialogues to eliminate flicker and syscall overhead
type ModalBuffer struct {
	buf bytes.Buffer
}

func NewModalBuffer() *ModalBuffer {
	return &ModalBuffer{}
}

func (mb *ModalBuffer) MoveTo(y, x int) {
	fmt.Fprintf(&mb.buf, "\033[%d;%dH", y+1, x+1)
}

func (mb *ModalBuffer) PrintAt(y, x int, text string, style string) {
	mb.MoveTo(y, x)
	mb.buf.WriteString(style)
	mb.buf.WriteString(text)
	mb.buf.WriteString(Reset)
}

func (mb *ModalBuffer) FillRect(y1, x1, y2, x2 int, style string) {
	var spaces string
	for y := y1; y <= y2; y++ {
		mb.MoveTo(y, x1)
		w := x2 - x1 + 1
		if w > 0 {
			if len(spaces) != w {
				spaces = strings.Repeat(" ", w)
			}
			mb.buf.WriteString(style)
			mb.buf.WriteString(spaces)
			mb.buf.WriteString(Reset)
		}
	}
}

func (mb *ModalBuffer) DrawBox(y1, x1, y2, x2 int, title, style string) {
	w := x2 - x1 + 1
	h := y2 - y1 + 1
	if w < 2 || h < 2 {
		return
	}

	top := "┌" + strings.Repeat("─", w-2) + "┐"
	if title != "" && len([]rune(title))+4 < w {
		titlePadded := fmt.Sprintf("┤ %s ├", title)
		startIdx := (w - len([]rune(titlePadded))) / 2
		runes := []rune(top)
		copy(runes[startIdx:], []rune(titlePadded))
		top = string(runes)
	}
	mb.PrintAt(y1, x1, top, style)

	for y := y1 + 1; y < y2; y++ {
		mb.PrintAt(y, x1, "│", style)
		mb.PrintAt(y, x2, "│", style)
	}

	bottom := "└" + strings.Repeat("─", w-2) + "┘"
	mb.PrintAt(y2, x1, bottom, style)
}

func (mb *ModalBuffer) Flush() {
	mb.buf.WriteString("\033[1;1H")
	_, _ = os.Stdout.Write(mb.buf.Bytes())
}

// PrintAt direct for modal dialogues
func PrintAt(y, x int, text string, style string) {
	MoveTo(y, x)
	fmt.Print(style + text + Reset)
}

func FillRect(y1, x1, y2, x2 int, style string) {
	for y := y1; y <= y2; y++ {
		MoveTo(y, x1)
		w := x2 - x1 + 1
		if w > 0 {
			fmt.Print(style + strings.Repeat(" ", w) + Reset)
		}
	}
}

func DrawBox(y1, x1, y2, x2 int, title, style string) {
	w := x2 - x1 + 1
	h := y2 - y1 + 1
	if w < 2 || h < 2 {
		return
	}

	top := "┌" + strings.Repeat("─", w-2) + "┐"
	if title != "" && len([]rune(title))+4 < w {
		titlePadded := fmt.Sprintf("┤ %s ├", title)
		startIdx := (w - len([]rune(titlePadded))) / 2
		runes := []rune(top)
		copy(runes[startIdx:], []rune(titlePadded))
		top = string(runes)
	}
	PrintAt(y1, x1, top, style)

	for y := y1 + 1; y < y2; y++ {
		PrintAt(y, x1, "│", style)
		PrintAt(y, x2, "│", style)
	}

	bottom := "└" + strings.Repeat("─", w-2) + "┘"
	PrintAt(y2, x1, bottom, style)
}

// InputBox prompts the user for text input in a modal box
func InputBox(keyChan <-chan KeyEvent, title, prompt, defaultVal string) string {
	w, h := GetTermSize()
	bw, bh := min(68, w-4), 7
	bx, by := (w-bw)/2, (h-bh)/2

	FillRect(by, bx, by+bh-1, bx+bw-1, StyleDialogBox)
	DrawBox(by, bx, by+bh-1, bx+bw-1, title, StyleDialogHeader)

	PrintAt(by+2, bx+3, prompt, StyleDialogBox)
	inputBoxWidth := bw - 6

	val := defaultVal

	for {
		PrintAt(by+3, bx+3, PadRight(val, inputBoxWidth), BgBlack+BrightWhite+Underline)
		cursorCol := bx + 3 + min(len([]rune(val)), inputBoxWidth-1)
		MoveTo(by+3, cursorCol)
		fmt.Print("\033[?25h") // Show cursor

		ev := <-keyChan

		if ev.Type == KeyEsc {
			fmt.Print("\033[?25l")
			return ""
		} else if ev.Type == KeyEnter {
			fmt.Print("\033[?25l")
			return strings.TrimSpace(val)
		} else if ev.Type == KeyBackspace {
			runes := []rune(val)
			if len(runes) > 0 {
				val = string(runes[:len(runes)-1])
			}
		} else if ev.Type == KeyRune && ev.Rune >= 32 {
			val += string(ev.Rune)
		}
	}
}

// ConfirmBox prompts the user for Yes/No confirmation in a modal box
func ConfirmBox(keyChan <-chan KeyEvent, title, prompt string) bool {
	w, h := GetTermSize()
	bw, bh := min(60, w-4), 7
	bx, by := (w-bw)/2, (h-bh)/2

	FillRect(by, bx, by+bh-1, bx+bw-1, StyleDialogBox)
	DrawBox(by, bx, by+bh-1, bx+bw-1, title, StyleDialogHeader)

	PrintAt(by+2, bx+3, TruncateStr(prompt, bw-6), StyleDialogBox+Bold)
	PrintAt(by+4, bx+3, T("confirm_dialog_btns"), StyleDialogHeader)

	for {
		ev := <-keyChan
		if ev.Type == KeyEsc {
			return false
		} else if ev.Type == KeyRune {
			if ev.Rune == 'y' || ev.Rune == 'Y' {
				return true
			} else if ev.Rune == 'n' || ev.Rune == 'N' {
				return false
			}
		} else if ev.Type == KeyEnter {
			return true
		}
	}
}

// InfoBox displays a modal informational dialog with multi-line wrapping and waits for any key press.
func InfoBox(keyChan <-chan KeyEvent, title, message string) {
	w, h := GetTermSize()
	bw := min(72, w-4)
	wrapped := WrapText(message, bw-6)
	bh := min(h-4, len(wrapped)+6)
	bx, by := (w-bw)/2, (h-bh)/2

	FillRect(by, bx, by+bh-1, bx+bw-1, StyleDialogBox)
	DrawBox(by, bx, by+bh-1, bx+bw-1, title, StyleDialogHeader)

	for i, line := range wrapped {
		if by+2+i >= by+bh-2 {
			break
		}
		PrintAt(by+2+i, bx+3, line, StyleDialogBox)
	}

	btnText := "[ Press Enter or Esc to Continue ]"
	PrintAt(by+bh-2, bx+(bw-len(btnText))/2, btnText, BgCyan+Black+Bold)

	for {
		ev := <-keyChan
		if ev.Type == KeyEnter || ev.Type == KeyEsc || (ev.Type == KeyRune && ev.Rune == ' ') {
			return
		}
	}
}

// KeyMismatchDialog presents choices when database encryption key mismatch occurs:
// Returns "recreate", "new_key", or "exit"
func KeyMismatchDialog(keyChan <-chan KeyEvent, profileName string, err error) string {
	w, h := GetTermSize()
	bw := min(74, w-4)
	bh := 14
	bx, by := (w-bw)/2, (h-bh)/2

	FillRect(by, bx, by+bh-1, bx+bw-1, StyleDialogBox)
	DrawBox(by, bx, by+bh-1, bx+bw-1, " ⚠️ DATABASE KEY MISMATCH ", BgRed+BrightWhite+Bold)

	msg1 := fmt.Sprintf("Failed to unlock database for profile '%s'.", profileName)
	msg2 := "Key mismatch or database encrypted with another master key."
	PrintAt(by+2, bx+3, msg1, StyleDialogBox+Bold)
	PrintAt(by+3, bx+3, msg2, StyleDialogBox)

	PrintAt(by+5, bx+3, "Select an action (No silent data loss):", StyleDialogBox+Underline)
	PrintAt(by+7, bx+3, " [1] 🔄 Delete & Recreate database (preserves config & contacts)", BgBlack+BrightWhite)
	PrintAt(by+8, bx+3, " [2] 🔑 Generate new master key & start fresh", BgBlack+BrightWhite)
	PrintAt(by+9, bx+3, " [Esc / Q] Cancel and Exit", BgBlack+BrightWhite)

	for {
		ev := <-keyChan
		if ev.Type == KeyEsc || (ev.Type == KeyRune && (ev.Rune == 'q' || ev.Rune == 'Q')) {
			return "exit"
		} else if ev.Type == KeyRune {
			if ev.Rune == '1' {
				return "recreate"
			} else if ev.Rune == '2' {
				return "new_key"
			}
		}
	}
}

func RuneWidth(r rune) int {
	// Control characters & zero-width
	if r < 32 || (r >= 0x7f && r < 0xa0) {
		return 0
	}
	// Zero-width joiners, variation selectors, combining marks
	if r == 0x200B || r == 0x200C || r == 0x200D || r == 0xFEFF {
		return 0
	}
	if r >= 0xFE00 && r <= 0xFE0F { // Variation Selectors
		return 0
	}
	if r >= 0x0300 && r <= 0x036F { // Combining Diacritical Marks
		return 0
	}

	// ASCII printable
	if r < 128 {
		return 1
	}

	// Wide East Asian and Emoji ranges
	if (r >= 0x1100 && r <= 0x115F) || // Hangul Jamo
		r == 0x2329 || r == 0x232A ||
		(r >= 0x2E80 && r <= 0xA4CF && r != 0x303F) || // CJK Radicals, Kangxi, CJK ideographs
		(r >= 0xAC00 && r <= 0xD7A3) || // Hangul Syllables
		(r >= 0xF900 && r <= 0xFAFF) || // CJK Compatibility Ideographs
		(r >= 0xFE10 && r <= 0xFE19) || // Vertical forms
		(r >= 0xFE30 && r <= 0xFE6F) || // CJK Compatibility Forms
		(r >= 0xFF00 && r <= 0xFF60) || // Fullwidth Forms
		(r >= 0xFFE0 && r <= 0xFFE6) ||
		(r >= 0x1F000 && r <= 0x1F9FF) || // Miscellaneous Symbols and Pictographs, Emoticons, Supplemental Symbols
		(r >= 0x2600 && r <= 0x27BF) || // Miscellaneous Symbols, Dingbats (e.g. ✉, ⚡, ☕, ⌛, ⏳)
		(r >= 0x2300 && r <= 0x23FF) || // Miscellaneous Technical (e.g. ⌚, ⌛)
		r == 0x2B50 || r == 0x2139 { // Star, Information symbol
		return 2
	}

	return 1
}

func StringWidth(s string) int {
	w := 0
	for _, r := range s {
		w += RuneWidth(r)
	}
	return w
}

func TruncateStr(s string, maxLen int) string {
	if maxLen <= 0 {
		return ""
	}
	totalW := StringWidth(s)
	if totalW <= maxLen {
		return s
	}

	if maxLen > 3 {
		targetW := maxLen - 3
		curW := 0
		var buf []rune
		for _, r := range s {
			rw := RuneWidth(r)
			if curW+rw > targetW {
				break
			}
			buf = append(buf, r)
			curW += rw
		}
		return string(buf) + "..."
	}

	curW := 0
	var buf []rune
	for _, r := range s {
		rw := RuneWidth(r)
		if curW+rw > maxLen {
			break
		}
		buf = append(buf, r)
		curW += rw
	}
	return string(buf)
}

func PadRight(s string, width int) string {
	if width <= 0 {
		return ""
	}
	curW := StringWidth(s)
	if curW >= width {
		return TruncateStr(s, width)
	}
	return s + strings.Repeat(" ", width-curW)
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func max(a, b int) int {
	if a > b {
		return a
	}
	return b
}

// WrapText wraps text into lines such that each line's visual StringWidth does not exceed maxW.
// It preserves manual newlines, wraps on word boundaries, and hard-breaks words that exceed maxW.
func WrapText(text string, maxW int) []string {
	if maxW <= 0 {
		return []string{""}
	}
	if len(text) > 80000 {
		text = text[:80000] + "\n... [text truncated for fast display] ..."
	}
	clean := strings.ReplaceAll(text, "\r\n", "\n")
	clean = strings.ReplaceAll(clean, "\r", "\n")
	rawLines := strings.Split(clean, "\n")
	result := make([]string, 0, len(rawLines))

	for _, rawLine := range rawLines {
		if len(rawLine) == 0 {
			result = append(result, "")
			continue
		}
		if StringWidth(rawLine) <= maxW {
			result = append(result, rawLine)
			continue
		}

		words := strings.Fields(rawLine)
		if len(words) == 0 {
			result = append(result, "")
			continue
		}

		var curLine strings.Builder
		curW := 0

		for _, word := range words {
			wLen := StringWidth(word)
			if curW == 0 {
				if wLen <= maxW {
					curLine.WriteString(word)
					curW = wLen
				} else {
					for _, r := range word {
						rw := RuneWidth(r)
						if curW+rw > maxW && curW > 0 {
							result = append(result, curLine.String())
							curLine.Reset()
							curW = 0
						}
						curLine.WriteRune(r)
						curW += rw
					}
				}
			} else if curW+1+wLen <= maxW {
				curLine.WriteByte(' ')
				curLine.WriteString(word)
				curW += 1 + wLen
			} else {
				result = append(result, curLine.String())
				curLine.Reset()
				curW = 0

				if wLen <= maxW {
					curLine.WriteString(word)
					curW = wLen
				} else {
					for _, r := range word {
						rw := RuneWidth(r)
						if curW+rw > maxW && curW > 0 {
							result = append(result, curLine.String())
							curLine.Reset()
							curW = 0
						}
						curLine.WriteRune(r)
						curW += rw
					}
				}
			}
		}
		if curLine.Len() > 0 {
			result = append(result, curLine.String())
		}
	}
	if len(result) == 0 {
		return []string{""}
	}
	return result
}

// CopyToClipboard copies text into the system clipboard across macOS, Linux, and Windows
func CopyToClipboard(text string) bool {
	if text == "" {
		return false
	}
	return media.WriteSystemClipboardText(text) == nil
}

