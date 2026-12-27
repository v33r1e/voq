//go:build !windows

package tui

import (
	"os"
	"os/exec"
	"syscall"
	"unsafe"
)

func MakeRaw() (*TermState, error) {
	cmd := exec.Command("stty", "raw", "-echo", "cbreak", "-ixon", "-ixoff")
	cmd.Stdin = os.Stdin
	_ = cmd.Run()
	return &TermState{raw: true}, nil
}

func (s *TermState) Restore() {
	if s != nil && s.raw {
		cmd := exec.Command("stty", "-raw", "echo", "-cbreak")
		cmd.Stdin = os.Stdin
		_ = cmd.Run()
		s.raw = false
	}
}

type winsize struct {
	Row    uint16
	Col    uint16
	Xpixel uint16
	Ypixel uint16
}

var (
	cachedTermW int = 80
	cachedTermH int = 24
)

func GetTermSize() (int, int) {
	var ws winsize
	// Direct kernel ioctl query for terminal size across stdout, stdin, stderr
	for _, fd := range []uintptr{uintptr(syscall.Stdout), uintptr(syscall.Stdin), uintptr(syscall.Stderr)} {
		_, _, err := syscall.Syscall(syscall.SYS_IOCTL,
			fd,
			uintptr(syscall.TIOCGWINSZ),
			uintptr(unsafe.Pointer(&ws)),
		)
		if err == 0 && ws.Col > 0 && ws.Row > 0 {
			cachedTermW = int(ws.Col)
			cachedTermH = int(ws.Row)
			return cachedTermW, cachedTermH
		}
	}
	return cachedTermW, cachedTermH
}
