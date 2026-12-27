//go:build !windows

package updater

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
)

func spawnDetachedPOSIX(targetExecPath string, args []string) error {
	cmd := exec.Command(targetExecPath, args...)
	if cwd, err := os.Getwd(); err == nil && cwd != "" {
		cmd.Dir = cwd
	}
	cmd.Env = os.Environ()
	cmd.SysProcAttr = &syscall.SysProcAttr{
		Setpgid: true,
	}
	if err := cmd.Start(); err == nil {
		os.Exit(0)
		return nil
	}

	fullArgs := append([]string{targetExecPath}, args...)
	return syscall.Exec(targetExecPath, fullArgs, os.Environ())
}

// shellSingleQuote wraps s in POSIX single quotes so spaces, quotes, $, backticks,
// and non-ASCII characters are treated strictly as literal data.
func shellSingleQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// appleScriptEscape escapes backslashes and double quotes for an AppleScript string literal.
func appleScriptEscape(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, `"`, `\"`)
	return s
}

// buildElevatedPOSIXCommand constructs a shell-injection-safe elevated replacement command
// and a human-readable manual fallback hint.
func buildElevatedPOSIXCommand(goos, stagedPath, targetPath string, hasPkexec, hasGUI bool) (cmdName string, args []string, manualHint string) {
	tmpInTarget := filepath.Join(filepath.Dir(targetPath), fmt.Sprintf(".voq_upd_%d.tmp", os.Getpid()))
	manualHint = fmt.Sprintf("sudo install -m 0755 %s %s", shellSingleQuote(stagedPath), shellSingleQuote(targetPath))

	if goos == "darwin" {
		shellCmd := fmt.Sprintf(
			"set -e; install -m 0755 %s %s; mv -f %s %s; xattr -d com.apple.quarantine %s >/dev/null 2>&1 || true",
			shellSingleQuote(stagedPath),
			shellSingleQuote(tmpInTarget),
			shellSingleQuote(tmpInTarget),
			shellSingleQuote(targetPath),
			shellSingleQuote(targetPath),
		)
		script := fmt.Sprintf(`do shell script "%s" with administrator privileges`, appleScriptEscape(shellCmd))
		return "osascript", []string{"-e", script}, manualHint
	}

	// Linux / other POSIX: pass paths strictly as positional parameters ($1, $2, $3) — zero shell interpolation.
	const positionalInstall = `set -e; install -m 0755 "$1" "$2"; mv -f "$2" "$3"`
	if hasGUI && hasPkexec {
		return "pkexec", []string{"/bin/sh", "-c", positionalInstall, "_", stagedPath, tmpInTarget, targetPath}, manualHint
	}
	return "sudo", []string{"/bin/sh", "-c", positionalInstall, "_", stagedPath, tmpInTarget, targetPath}, manualHint
}

func isInteractiveStdin() bool {
	fi, err := os.Stdin.Stat()
	if err != nil {
		return false
	}
	return (fi.Mode() & os.ModeCharDevice) != 0
}

func applyElevatedPOSIXReplacement(targetExecPath, stagedBinaryPath, expectedSHA256 string) error {
	if err := verifyFileSHA256(stagedBinaryPath, expectedSHA256); err != nil {
		return err
	}

	hasGUI := os.Getenv("DISPLAY") != "" || os.Getenv("WAYLAND_DISPLAY") != ""
	_, pkexecErr := exec.LookPath("pkexec")
	hasPkexec := pkexecErr == nil

	cmdName, args, manualHint := buildElevatedPOSIXCommand(runtime.GOOS, stagedBinaryPath, targetExecPath, hasPkexec, hasGUI)

	if cmdName == "sudo" && !isInteractiveStdin() {
		return fmt.Errorf("administrator privileges required to update %s (no graphical polkit/TTY available). Run manually: %s", targetExecPath, manualHint)
	}
	if _, err := exec.LookPath(cmdName); err != nil {
		return fmt.Errorf("elevation helper %q not found to update %s. Run manually: %s", cmdName, targetExecPath, manualHint)
	}

	cmd := exec.Command(cmdName, args...)
	if cmdName == "sudo" {
		cmd.Stdin = os.Stdin
		cmd.Stdout = os.Stdout
		cmd.Stderr = os.Stderr
		if err := cmd.Run(); err != nil {
			return fmt.Errorf("elevated update canceled or failed (%v). Run manually: %s", err, manualHint)
		}
	} else {
		out, err := cmd.CombinedOutput()
		if err != nil {
			msg := strings.TrimSpace(string(out))
			if msg != "" {
				return fmt.Errorf("elevated update canceled or failed (%s). Run manually: %s", msg, manualHint)
			}
			return fmt.Errorf("elevated update canceled or failed (%v). Run manually: %s", err, manualHint)
		}
	}

	_ = os.Remove(stagedBinaryPath)
	return nil
}
