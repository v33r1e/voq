//go:build windows

package security

import (
	"syscall"
	"unsafe"

	"nostr_bbs/pkg/models"
)

var (
	kernel32DLL         = syscall.NewLazyDLL("kernel32.dll")
	procSetDllDirectory = kernel32DLL.NewProc("SetDllDirectoryW")
)

// InitStartupHardening applies Windows-specific process hardening in prod builds.
func InitStartupHardening() {
	if models.BuildChannel == "test" {
		return
	}
	// Remove CWD from DLL search order to mitigate DLL hijacking.
	empty, _ := syscall.UTF16PtrFromString("")
	_, _, _ = procSetDllDirectory.Call(uintptr(unsafe.Pointer(empty)))
}
