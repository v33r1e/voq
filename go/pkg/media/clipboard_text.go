package media

import "strings"

// ReadSystemClipboardText reads plain UTF-8 text from the OS clipboard
// across macOS, Windows, and Linux without locale/codepage corruption.
func ReadSystemClipboardText() (string, error) {
	return readSystemClipboardText()
}

// WriteSystemClipboardText writes plain UTF-8 text to the OS clipboard
// across macOS, Windows, and Linux without locale/codepage corruption
// or shell/PowerShell argument interpretation.
func WriteSystemClipboardText(text string) error {
	return writeSystemClipboardText(text)
}

// withUTF8Locale returns a copy of env with any existing LC_ALL, LC_CTYPE,
// or LANG entries removed and UTF-8 locale variables appended so CLI
// clipboard utilities (pbpaste/pbcopy/xclip/wl-paste) always use UTF-8.
func withUTF8Locale(env []string) []string {
	out := make([]string, 0, len(env)+2)
	for _, entry := range env {
		if strings.HasPrefix(entry, "LC_ALL=") ||
			strings.HasPrefix(entry, "LC_CTYPE=") ||
			strings.HasPrefix(entry, "LANG=") {
			continue
		}
		out = append(out, entry)
	}
	out = append(out, "LC_CTYPE=UTF-8", "LANG=en_US.UTF-8")
	return out
}
