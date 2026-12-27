//go:build linux || android

package security

import (
	"bytes"
	"path/filepath"
	"syscall"
	"unsafe"

	"nostr_bbs/pkg/models"
)

func readFileDirect(path string) ([]byte, error) {
	pathBytes, err := syscall.ByteSliceFromString(path)
	if err != nil {
		return nil, err
	}
	atFdcwd := ^uintptr(99) // -100 without 32-bit constant overflow
	fd, _, errno := syscall.Syscall6(
		syscall.SYS_OPENAT,
		atFdcwd,
		uintptr(unsafe.Pointer(&pathBytes[0])),
		uintptr(syscall.O_RDONLY),
		0, 0, 0,
	)
	if errno != 0 {
		return nil, errno
	}
	defer func() {
		_, _, _ = syscall.Syscall(syscall.SYS_CLOSE, fd, 0, 0)
	}()

	var out bytes.Buffer
	buf := make([]byte, 4096)
	for {
		n, _, rErr := syscall.Syscall(syscall.SYS_READ, fd, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
		if rErr != 0 {
			if rErr == syscall.EINTR {
				continue
			}
			return out.Bytes(), rErr
		}
		if n == 0 {
			break
		}
		out.Write(buf[:n])
		if out.Len() > 8*1024*1024 {
			break
		}
	}
	return out.Bytes(), nil
}

// DetectFrida scans /proc/self/maps and /proc/self/task/*/comm using zygote-safe syscalls.
func DetectFrida() bool {
	if models.BuildChannel == "test" {
		return false
	}
	if mapsData, err := readFileDirect("/proc/self/maps"); err == nil {
		if ScanMapsForFrida(string(mapsData)) {
			return true
		}
	}
	commPaths, err := filepath.Glob("/proc/self/task/*/comm")
	if err == nil {
		for _, p := range commPaths {
			if commData, err := readFileDirect(p); err == nil {
				if ScanCommForFrida(string(commData)) {
					return true
				}
			}
		}
	}
	return false
}
