//go:build darwin && !cgo

package media

import (
	"os"
	"os/exec"
	"strings"
)

func readSystemClipboardText() (string, error) {
	cmd := exec.Command("pbpaste")
	cmd.Env = withUTF8Locale(os.Environ())
	out, err := cmd.Output()
	if err != nil {
		return "", err
	}
	return string(out), nil
}

func writeSystemClipboardText(text string) error {
	cmd := exec.Command("pbcopy")
	cmd.Env = withUTF8Locale(os.Environ())
	cmd.Stdin = strings.NewReader(text)
	return cmd.Run()
}
