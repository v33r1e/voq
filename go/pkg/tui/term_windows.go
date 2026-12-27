//go:build windows

package tui

import (
	"syscall"
	"unsafe"
)

var (
	kernel32                       = syscall.NewLazyDLL("kernel32.dll")
	procGetConsoleScreenBufferInfo = kernel32.NewProc("GetConsoleScreenBufferInfo")
	procSetConsoleMode             = kernel32.NewProc("SetConsoleMode")
	procGetConsoleMode             = kernel32.NewProc("GetConsoleMode")
)

type coord struct {
	X int16
	Y int16
}

type smallRect struct {
	Left   int16
	Top    int16
	Right  int16
	Bottom int16
}

type consoleScreenBufferInfo struct {
	Size              coord
	CursorPosition    coord
	Attributes        uint16
	Window            smallRect
	MaximumWindowSize coord
}

func MakeRaw() (*TermState, error) {
	hIn, err := syscall.GetStdHandle(syscall.STD_INPUT_HANDLE)
	if err == nil {
		var mode uint32
		r, _, _ := procGetConsoleMode.Call(uintptr(hIn), uintptr(unsafe.Pointer(&mode)))
		if r != 0 {
			// ENABLE_VIRTUAL_TERMINAL_INPUT = 0x0200
			// ENABLE_PROCESSED_INPUT = 0x0001
			rawMode := uint32(0x0200)
			procSetConsoleMode.Call(uintptr(hIn), uintptr(rawMode))
		}
	}
	return &TermState{raw: true}, nil
}

func (s *TermState) Restore() {
	if s != nil && s.raw {
		hIn, err := syscall.GetStdHandle(syscall.STD_INPUT_HANDLE)
		if err == nil {
			// ENABLE_PROCESSED_INPUT (1) | ENABLE_LINE_INPUT (2) | ENABLE_ECHO_INPUT (4)
			defaultMode := uint32(1 | 2 | 4)
			procSetConsoleMode.Call(uintptr(hIn), uintptr(defaultMode))
		}
		s.raw = false
	}
}

func GetTermSize() (int, int) {
	hOut, err := syscall.GetStdHandle(syscall.STD_OUTPUT_HANDLE)
	if err != nil {
		return 80, 24
	}
	var csbi consoleScreenBufferInfo
	r, _, _ := procGetConsoleScreenBufferInfo.Call(uintptr(hOut), uintptr(unsafe.Pointer(&csbi)))
	if r != 0 {
		w := int(csbi.Window.Right - csbi.Window.Left + 1)
		h := int(csbi.Window.Bottom - csbi.Window.Top + 1)
		if w > 0 && h > 0 {
			return w, h
		}
	}
	return 80, 24
}
