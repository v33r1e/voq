//go:build !darwin && !windows

package media

import (
	"errors"
	"os"
	"os/exec"
	"strings"
)

func readSystemClipboardText() (string, error) {
	env := withUTF8Locale(os.Environ())

	tryWlPaste := func() (string, bool) {
		if _, err := exec.LookPath("wl-paste"); err != nil {
			return "", false
		}
		cmd := exec.Command("wl-paste", "--no-newline")
		cmd.Env = env
		out, err := cmd.Output()
		if err != nil {
			return "", false
		}
		return string(out), true
	}

	tryXclip := func() (string, bool) {
		if _, err := exec.LookPath("xclip"); err != nil {
			return "", false
		}
		for _, args := range [][]string{
			{"-selection", "clipboard", "-o", "-t", "UTF8_STRING"},
			{"-selection", "clipboard", "-o"},
		} {
			cmd := exec.Command("xclip", args...)
			cmd.Env = env
			out, err := cmd.Output()
			if err == nil {
				return string(out), true
			}
		}
		return "", false
	}

	tryXsel := func() (string, bool) {
		if _, err := exec.LookPath("xsel"); err != nil {
			return "", false
		}
		cmd := exec.Command("xsel", "--clipboard", "--output")
		cmd.Env = env
		out, err := cmd.Output()
		if err != nil {
			return "", false
		}
		return string(out), true
	}

	if os.Getenv("WAYLAND_DISPLAY") != "" {
		if text, ok := tryWlPaste(); ok {
			return text, nil
		}
		if text, ok := tryXclip(); ok {
			return text, nil
		}
		if text, ok := tryXsel(); ok {
			return text, nil
		}
	} else {
		if text, ok := tryXclip(); ok {
			return text, nil
		}
		if text, ok := tryXsel(); ok {
			return text, nil
		}
		if text, ok := tryWlPaste(); ok {
			return text, nil
		}
	}

	return "", errors.New("no clipboard utility available (requires wl-paste, xclip, or xsel)")
}

func writeSystemClipboardText(text string) error {
	env := withUTF8Locale(os.Environ())

	tryWlCopy := func() bool {
		if _, err := exec.LookPath("wl-copy"); err != nil {
			return false
		}
		cmd := exec.Command("wl-copy")
		cmd.Env = env
		cmd.Stdin = strings.NewReader(text)
		return cmd.Run() == nil
	}

	tryXclip := func() bool {
		if _, err := exec.LookPath("xclip"); err != nil {
			return false
		}
		cmd := exec.Command("xclip", "-selection", "clipboard", "-i", "-t", "UTF8_STRING")
		cmd.Env = env
		cmd.Stdin = strings.NewReader(text)
		return cmd.Run() == nil
	}

	tryXsel := func() bool {
		if _, err := exec.LookPath("xsel"); err != nil {
			return false
		}
		cmd := exec.Command("xsel", "--clipboard", "--input")
		cmd.Env = env
		cmd.Stdin = strings.NewReader(text)
		return cmd.Run() == nil
	}

	if os.Getenv("WAYLAND_DISPLAY") != "" {
		if tryWlCopy() || tryXclip() || tryXsel() {
			return nil
		}
	} else {
		if tryXclip() || tryXsel() || tryWlCopy() {
			return nil
		}
	}

	return errors.New("no clipboard utility available (requires wl-copy, xclip, or xsel)")
}
