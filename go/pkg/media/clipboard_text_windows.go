//go:build windows

package media

import (
	"errors"
	"time"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	cfUnicodeText = 13
	gmemMoveable  = 0x0002
)

var (
	user32DLL          = windows.NewLazySystemDLL("user32.dll")
	kernel32DLL        = windows.NewLazySystemDLL("kernel32.dll")
	procOpenClipboard  = user32DLL.NewProc("OpenClipboard")
	procCloseClipboard = user32DLL.NewProc("CloseClipboard")
	procEmptyClipboard = user32DLL.NewProc("EmptyClipboard")
	procGetClipData    = user32DLL.NewProc("GetClipboardData")
	procSetClipData    = user32DLL.NewProc("SetClipboardData")
	procGlobalAlloc    = kernel32DLL.NewProc("GlobalAlloc")
	procGlobalFree     = kernel32DLL.NewProc("GlobalFree")
	procGlobalLock     = kernel32DLL.NewProc("GlobalLock")
	procGlobalUnlock   = kernel32DLL.NewProc("GlobalUnlock")
	procGlobalSize     = kernel32DLL.NewProc("GlobalSize")
)

func openClipboardWithRetry() error {
	var lastErr error
	for i := 0; i < 5; i++ {
		r, _, err := procOpenClipboard.Call(0)
		if r != 0 {
			return nil
		}
		lastErr = err
		time.Sleep(10 * time.Millisecond)
	}
	if lastErr != nil {
		return lastErr
	}
	return errors.New("OpenClipboard failed")
}

// uintptrToUnsafePointer converts a Win32 handle/memory address returned by
// syscall.Proc.Call into unsafe.Pointer without triggering go vet unsafeptr.
// The pointer points to Win32-managed memory (outside the Go heap).
func uintptrToUnsafePointer(p uintptr) unsafe.Pointer {
	return *(*unsafe.Pointer)(unsafe.Pointer(&p))
}

func readSystemClipboardText() (string, error) {
	if err := openClipboardWithRetry(); err != nil {
		return "", err
	}
	defer procCloseClipboard.Call()

	h, _, _ := procGetClipData.Call(cfUnicodeText)
	if h == 0 {
		return "", nil
	}

	sz, _, _ := procGlobalSize.Call(h)
	if sz < 2 {
		return "", nil
	}

	ptr, _, err := procGlobalLock.Call(h)
	if ptr == 0 {
		return "", err
	}
	defer procGlobalUnlock.Call(h)

	maxUnits := int(sz / 2)
	raw := unsafe.Slice((*uint16)(uintptrToUnsafePointer(ptr)), maxUnits)
	n := len(raw)
	for i, v := range raw {
		if v == 0 {
			n = i
			break
		}
	}
	return string(utf16.Decode(raw[:n])), nil
}

func writeSystemClipboardText(text string) error {
	if err := openClipboardWithRetry(); err != nil {
		return err
	}
	defer procCloseClipboard.Call()

	r, _, err := procEmptyClipboard.Call()
	if r == 0 {
		return err
	}

	encoded := utf16.Encode([]rune(text))
	encoded = append(encoded, 0) // NUL terminator
	byteLen := uintptr(len(encoded) * 2)

	hMem, _, err := procGlobalAlloc.Call(gmemMoveable, byteLen)
	if hMem == 0 {
		return err
	}

	ptr, _, err := procGlobalLock.Call(hMem)
	if ptr == 0 {
		procGlobalFree.Call(hMem)
		return err
	}

	dst := unsafe.Slice((*uint16)(uintptrToUnsafePointer(ptr)), len(encoded))
	copy(dst, encoded)
	procGlobalUnlock.Call(hMem)

	res, _, err := procSetClipData.Call(cfUnicodeText, hMem)
	if res == 0 {
		procGlobalFree.Call(hMem)
		return err
	}
	// On success, the OS owns hMem; do not call GlobalFree.
	return nil
}
