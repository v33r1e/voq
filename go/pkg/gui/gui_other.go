//go:build !darwin || !cgo || nogui

package gui

import (
	"fmt"
	"unsafe"

	"nostr_bbs/pkg/client"
)

func initMacMenu() {}
func initMacWebview(windowPtr unsafe.Pointer) {}
func loadHtmlSecure(windowPtr unsafe.Pointer, htmlStr string) {}

func startNativeCamera(c *client.NostrClient) error {
	return fmt.Errorf("native camera not supported on this platform")
}

func stopNativeCamera() {}
