//go:build windows

package main

import (
	"syscall"
	"unsafe"
)

const voqAppMutexName = "Local\\VOQ_Desktop_App_Mutex"

var (
	kernel32DLL      = syscall.NewLazyDLL("kernel32.dll")
	procCreateMutexW = kernel32DLL.NewProc("CreateMutexW")
)

// registerAppMutex creates a named Win32 mutex so the Windows Inno Setup installer
// (AppMutex=Local\VOQ_Desktop_App_Mutex) can detect a running voq.exe instance.
func registerAppMutex() func() {
	namePtr, err := syscall.UTF16PtrFromString(voqAppMutexName)
	if err != nil {
		return func() {}
	}
	handle, _, _ := procCreateMutexW.Call(0, 0, uintptr(unsafe.Pointer(namePtr)))
	if handle == 0 {
		return func() {}
	}
	return func() {
		_ = syscall.CloseHandle(syscall.Handle(handle))
	}
}
