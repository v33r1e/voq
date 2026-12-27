//go:build (!darwin && !windows) || !cgo || nogui

package gui

import "unsafe"

// setBurnCaptureProtection is a no-op on platforms without a standard window capture exclusion API (e.g., Linux X11/Wayland).
func setBurnCaptureProtection(_ unsafe.Pointer, _ bool) bool {
	return false
}
