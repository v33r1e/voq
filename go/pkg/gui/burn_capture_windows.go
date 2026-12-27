//go:build windows && cgo && !nogui

package gui

import (
	"syscall"
	"unsafe"
)

const (
	wdaNone               uintptr = 0x00000000
	wdaMonitor            uintptr = 0x00000001
	wdaExcludeFromCapture uintptr = 0x00000011
)

var (
	user32BurnDLL                 = syscall.NewLazyDLL("user32.dll")
	procSetWindowDisplayAffinity  = user32BurnDLL.NewProc("SetWindowDisplayAffinity")
)

// setBurnCaptureProtection toggles OS-level window capture exclusion on Windows
// strictly while the burn-after-unblur viewer modal is open.
func setBurnCaptureProtection(windowPtr unsafe.Pointer, enabled bool) bool {
	if windowPtr == nil {
		return false
	}
	hwnd := uintptr(windowPtr)
	if enabled {
		r1, _, _ := procSetWindowDisplayAffinity.Call(hwnd, wdaExcludeFromCapture)
		if r1 == 0 {
			// Fallback for pre-2004 Windows 10 builds
			r1, _, _ = procSetWindowDisplayAffinity.Call(hwnd, wdaMonitor)
		}
		return r1 != 0
	}
	r1, _, _ := procSetWindowDisplayAffinity.Call(hwnd, wdaNone)
	return r1 != 0
}
