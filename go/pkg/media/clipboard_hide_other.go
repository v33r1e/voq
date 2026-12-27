//go:build !windows

package media

import "os/exec"

// HideExecWindow is a no-op on non-Windows platforms.
func HideExecWindow(_ *exec.Cmd) {}
