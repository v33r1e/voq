//go:build windows

package media

import (
	"os/exec"
	"syscall"
)

// HideExecWindow prevents Windows subprocesses (e.g. PowerShell clipboard helpers) from flashing a console window.
func HideExecWindow(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
}
