//go:build linux || android

package security

import (
	"strconv"
	"strings"
	"syscall"

	"nostr_bbs/pkg/models"
)

const prSetDumpable = 4

// EnableAntiDebug disables ptrace attachment and core dumps on Linux/Android in prod builds.
func EnableAntiDebug() {
	if models.BuildChannel == "test" {
		return
	}
	_, _, _ = syscall.Syscall6(syscall.SYS_PRCTL, uintptr(prSetDumpable), 0, 0, 0, 0, 0)
	_ = syscall.Setrlimit(syscall.RLIMIT_CORE, &syscall.Rlimit{Cur: 0, Max: 0})
}

// IsDebuggerAttached checks /proc/self/status TracerPid using zygote-safe syscalls.
func IsDebuggerAttached() bool {
	if models.BuildChannel == "test" {
		return false
	}
	data, err := readFileDirect("/proc/self/status")
	if err != nil {
		return false
	}
	return parseTracerPid(string(data)) > 0
}

func parseTracerPid(statusContent string) int {
	for _, line := range strings.Split(statusContent, "\n") {
		if strings.HasPrefix(line, "TracerPid:") {
			val := strings.TrimSpace(strings.TrimPrefix(line, "TracerPid:"))
			pid, err := strconv.Atoi(val)
			if err == nil {
				return pid
			}
			return 0
		}
	}
	return 0
}
