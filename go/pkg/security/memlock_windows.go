//go:build windows

package security

import (
	"os"
	"unsafe"
)

const (
	memCommit  = 0x1000
	memReserve = 0x2000
	memRelease = 0x8000
	pageRW     = 0x04
)

var (
	procVirtualAlloc  = kernel32DLL.NewProc("VirtualAlloc")
	procVirtualFree   = kernel32DLL.NewProc("VirtualFree")
	procVirtualLock   = kernel32DLL.NewProc("VirtualLock")
	procVirtualUnlock = kernel32DLL.NewProc("VirtualUnlock")
)

func allocLockedBytes(n int) ([]byte, bool, error) {
	pageSize := os.Getpagesize()
	if pageSize <= 0 {
		pageSize = 4096
	}
	allocLen := ((n + pageSize - 1) / pageSize) * pageSize
	addr, _, err := procVirtualAlloc.Call(0, uintptr(allocLen), memCommit|memReserve, pageRW)
	if addr == 0 {
		return nil, false, err
	}
	buf := unsafe.Slice((*byte)(unsafe.Pointer(addr)), allocLen)
	r1, _, _ := procVirtualLock.Call(addr, uintptr(allocLen))
	return buf, r1 != 0, nil
}

func freeLockedBytes(buf []byte, locked bool) {
	if len(buf) == 0 {
		return
	}
	addr := uintptr(unsafe.Pointer(&buf[0]))
	ZeroBytes(buf)
	if locked {
		_, _, _ = procVirtualUnlock.Call(addr, uintptr(len(buf)))
	}
	_, _, _ = procVirtualFree.Call(addr, 0, memRelease)
}
