//go:build darwin

package security

import (
	"syscall"

	"nostr_bbs/pkg/models"
)

const ptDenyAttach = 31

// EnableAntiDebug prevents debugger attachment on macOS in prod builds.
func EnableAntiDebug() {
	if models.BuildChannel == "test" {
		return
	}
	_, _, _ = syscall.Syscall(syscall.SYS_PTRACE, uintptr(ptDenyAttach), 0, 0)
}

// IsDebuggerAttached reports whether a debugger is unambiguously attached.
// On macOS prod builds PT_DENY_ATTACH blocks attachment at kernel level.
func IsDebuggerAttached() bool {
	return false
}
