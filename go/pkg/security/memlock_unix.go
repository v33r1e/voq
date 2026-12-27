//go:build darwin || linux || android || freebsd || openbsd || netbsd

package security

import (
	"os"
	"syscall"
)

func allocLockedBytes(n int) ([]byte, bool, error) {
	pageSize := os.Getpagesize()
	if pageSize <= 0 {
		pageSize = 4096
	}
	allocLen := ((n + pageSize - 1) / pageSize) * pageSize
	buf, err := syscall.Mmap(-1, 0, allocLen, syscall.PROT_READ|syscall.PROT_WRITE, syscall.MAP_ANON|syscall.MAP_PRIVATE)
	if err != nil {
		return nil, false, err
	}
	locked := syscall.Mlock(buf) == nil
	return buf, locked, nil
}

func freeLockedBytes(buf []byte, locked bool) {
	if len(buf) == 0 {
		return
	}
	ZeroBytes(buf)
	if locked {
		_ = syscall.Munlock(buf)
	}
	_ = syscall.Munmap(buf)
}
