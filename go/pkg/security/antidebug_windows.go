//go:build windows

package security

import (
	"unsafe"

	"nostr_bbs/pkg/models"
)

var (
	procIsDebuggerPresent          = kernel32DLL.NewProc("IsDebuggerPresent")
	procGetCurrentProcess          = kernel32DLL.NewProc("GetCurrentProcess")
	procCheckRemoteDebuggerPresent = kernel32DLL.NewProc("CheckRemoteDebuggerPresent")
)

// EnableAntiDebug applies Windows startup hardening in prod builds.
func EnableAntiDebug() {
	InitStartupHardening()
}

// IsDebuggerAttached checks Windows user-mode debugger flags in prod builds.
func IsDebuggerAttached() bool {
	if models.BuildChannel == "test" {
		return false
	}
	r1, _, _ := procIsDebuggerPresent.Call()
	if r1 != 0 {
		return true
	}
	hProc, _, _ := procGetCurrentProcess.Call()
	var remote int32
	ok, _, _ := procCheckRemoteDebuggerPresent.Call(hProc, uintptr(unsafe.Pointer(&remote)))
	return ok != 0 && remote != 0
}
