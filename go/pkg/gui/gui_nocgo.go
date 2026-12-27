//go:build !cgo || nogui

package gui

import (
	"fmt"

	"nostr_bbs/pkg/client"
)

func IsGUISupported() bool {
	return false
}

func RunGUI(c *client.NostrClient) error {
	return RunGUIWithOptions(c, false)
}

func RunGUIWithOptions(c *client.NostrClient, startupPicker bool) error {
	return fmt.Errorf("graphical interface (GUI) requires a CGO build to access system WebView. Run in TUI mode (without -g/--gui) or build with CGO_ENABLED=1")
}
