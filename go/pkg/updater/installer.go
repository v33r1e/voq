package updater

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

// DesktopUpdatesStagingDir returns (and creates with 0700 on POSIX) the private
// updates staging directory inside baseDataDir (<baseDataDir>/updates).
// Falls back to os.TempDir() only when baseDataDir is empty.
func DesktopUpdatesStagingDir(baseDataDir string) (string, error) {
	baseDataDir = strings.TrimSpace(baseDataDir)
	if baseDataDir == "" {
		return os.TempDir(), nil
	}
	dir := filepath.Join(baseDataDir, "updates")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return "", fmt.Errorf("failed to create private updates staging dir %s: %w", dir, err)
	}
	if runtime.GOOS != "windows" {
		_ = os.Chmod(dir, 0700)
	}
	return dir, nil
}

// CleanupStagedUpdates removes stale staged update payloads from <baseDataDir>/updates.
func CleanupStagedUpdates(baseDataDir string) {
	baseDataDir = strings.TrimSpace(baseDataDir)
	if baseDataDir == "" {
		return
	}
	dir := filepath.Join(baseDataDir, "updates")
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if strings.HasPrefix(name, "voq") ||
			strings.HasPrefix(name, "nostr_golded") ||
			strings.HasSuffix(name, ".tmp") ||
			strings.HasSuffix(name, ".part") {
			_ = os.Remove(filepath.Join(dir, name))
		}
	}
}

// ApplyDesktopBinaryReplacement replaces the running desktop binary at targetExecPath
// with the verified binary at newBinaryPath using an atomic rename operation.
func ApplyDesktopBinaryReplacement(targetExecPath, newBinaryPath string) error {
	return ApplyDesktopBinaryReplacementWithHash(targetExecPath, newBinaryPath, "")
}

// ApplyDesktopBinaryReplacementWithHash replaces targetExecPath with newBinaryPath,
// falling back to POSIX privilege elevation (osascript / pkexec / sudo) on EACCES
// after re-verifying expectedSHA256 when provided.
func ApplyDesktopBinaryReplacementWithHash(targetExecPath, newBinaryPath, expectedSHA256 string) error {
	if targetExecPath == "" {
		current, err := os.Executable()
		if err != nil {
			return fmt.Errorf("failed to determine executable path: %w", err)
		}
		targetExecPath = current
	}

	// Resolve symlinks to operate on the actual target file
	resolvedTarget, err := filepath.EvalSymlinks(targetExecPath)
	if err == nil && resolvedTarget != "" {
		targetExecPath = resolvedTarget
	}

	if _, err := os.Stat(newBinaryPath); err != nil {
		return fmt.Errorf("new binary does not exist at %s: %w", newBinaryPath, err)
	}

	// 1. Set executable permissions on POSIX
	if runtime.GOOS != "windows" {
		if err := os.Chmod(newBinaryPath, 0755); err != nil {
			return fmt.Errorf("failed to chmod 0755 on new binary: %w", err)
		}
	}

	// 2. Perform atomic replacement
	if runtime.GOOS == "windows" {
		// Windows file-locking workaround:
		// Windows locks running .exe from being overwritten or deleted, but allows renaming!
		oldPath := targetExecPath + ".old"
		_ = os.Remove(oldPath) // remove previous leftover if any

		if err := os.Rename(targetExecPath, oldPath); err != nil {
			return fmt.Errorf("failed to rename running executable to .old on Windows: %w", err)
		}

		if err := os.Rename(newBinaryPath, targetExecPath); err != nil {
			// Rollback on failure
			_ = os.Rename(oldPath, targetExecPath)
			return fmt.Errorf("failed to move new binary to target on Windows: %w", err)
		}
	} else {
		// POSIX: atomic directory-local rename replaces the file inode even if currently running
		if err := os.Rename(newBinaryPath, targetExecPath); err != nil {
			// Fallback: copy to a temporary file located in target directory, then atomic rename
			tmpInTargetDir := filepath.Join(filepath.Dir(targetExecPath), fmt.Sprintf(".voq_upd_%d.tmp", os.Getpid()))
			copyErr := copyFile(newBinaryPath, tmpInTargetDir, 0755)
			if copyErr != nil {
				if isPermissionError(copyErr) || isPermissionError(err) {
					return applyElevatedPOSIXReplacement(targetExecPath, newBinaryPath, expectedSHA256)
				}
				return fmt.Errorf("failed to copy new binary to target directory (%s): %w", tmpInTargetDir, copyErr)
			}
			if renameErr := os.Rename(tmpInTargetDir, targetExecPath); renameErr != nil {
				_ = os.Remove(tmpInTargetDir)
				if isPermissionError(renameErr) {
					return applyElevatedPOSIXReplacement(targetExecPath, newBinaryPath, expectedSHA256)
				}
				return fmt.Errorf("failed to rename staged binary over %s: %w", targetExecPath, renameErr)
			}
			_ = os.Remove(newBinaryPath)
		}
	}

	// 3. Ensure replaced binary has executable permissions on POSIX
	if runtime.GOOS != "windows" {
		_ = os.Chmod(targetExecPath, 0755)
		if runtime.GOOS == "darwin" {
			_ = exec.Command("xattr", "-d", "com.apple.quarantine", targetExecPath).Run()
		}
	}

	return nil
}

// verifyFileSHA256 verifies a file's SHA-256 hex digest before elevated installation.
func verifyFileSHA256(path, expectedHex string) error {
	expectedHex = strings.ToLower(strings.TrimSpace(expectedHex))
	if expectedHex == "" {
		return nil
	}
	f, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("failed to open staged binary for SHA-256 verification: %w", err)
	}
	defer f.Close()

	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return fmt.Errorf("failed to hash staged binary: %w", err)
	}
	actual := hex.EncodeToString(h.Sum(nil))
	if actual != expectedHex {
		return fmt.Errorf("staged binary SHA-256 mismatch before elevation: got %s, expected %s", actual, expectedHex)
	}
	return nil
}

func isPermissionError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, os.ErrPermission) {
		return true
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "permission denied") || strings.Contains(msg, "operation not permitted")
}

// StageAndroidAPK copies and sets permissions for the verified APK inside the application's
// private internal storage directory to prevent TOCTOU tampering.
// Returns the staged APK absolute path ready for FileProvider.
func StageAndroidAPK(internalDir, sourceAPKPath string) (string, error) {
	if internalDir == "" {
		return "", errors.New("empty internal storage directory")
	}
	updatesDir := internalDir
	if filepath.Base(filepath.Clean(internalDir)) != "updates" {
		updatesDir = filepath.Join(internalDir, "updates")
	}
	if err := os.MkdirAll(updatesDir, 0755); err != nil {
		return "", fmt.Errorf("failed to create internal updates directory: %w", err)
	}
	_ = os.Chmod(updatesDir, 0755)

	stagedPath := filepath.Join(updatesDir, "nostr_golded_update.apk")
	if filepath.Clean(sourceAPKPath) != filepath.Clean(stagedPath) {
		if err := copyFile(sourceAPKPath, stagedPath, 0644); err != nil {
			return "", fmt.Errorf("failed to stage APK inside internal storage: %w", err)
		}
		_ = os.Remove(sourceAPKPath)
	} else {
		_ = os.Chmod(stagedPath, 0644)
	}

	return stagedPath, nil
}

// CleanupLegacyUpdateFiles removes leftover update temporary files or .old executables.
func CleanupLegacyUpdateFiles(dir string) {
	if dir == "" {
		if exe, err := os.Executable(); err == nil {
			dir = filepath.Dir(exe)
		} else {
			return
		}
	}

	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}

	for _, entry := range entries {
		name := entry.Name()
		if strings.HasSuffix(name, ".old") ||
			((strings.HasPrefix(name, ".nostr_golded_") || strings.HasPrefix(name, ".voq_")) && strings.HasSuffix(name, ".tmp")) {
			_ = os.Remove(filepath.Join(dir, name))
		}
	}
}

// RestartDesktopApplication spawns the newly installed executable and terminates the current process.
func RestartDesktopApplication(targetExecPath string, args []string) error {
	if targetExecPath == "" {
		current, err := os.Executable()
		if err != nil {
			return err
		}
		targetExecPath = current
	}

	if resolved, err := filepath.EvalSymlinks(targetExecPath); err == nil && resolved != "" {
		targetExecPath = resolved
	}

	if runtime.GOOS != "windows" {
		_ = os.Chmod(targetExecPath, 0755)
		if runtime.GOOS == "darwin" {
			_ = exec.Command("xattr", "-d", "com.apple.quarantine", targetExecPath).Run()
		}
	}

	// On POSIX (macOS, Linux), spawn detached process in its own process group
	if runtime.GOOS != "windows" {
		return spawnDetachedPOSIX(targetExecPath, args)
	}

	cmd := exec.Command(targetExecPath, args...)
	cmd.Dir = filepath.Dir(targetExecPath)
	cmd.Env = os.Environ()
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("failed to start updated binary: %w", err)
	}

	// Terminate existing process gracefully
	os.Exit(0)
	return nil
}

func copyFile(src, dst string, mode os.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()

	out, err := os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, mode)
	if err != nil {
		return err
	}
	defer out.Close()

	if _, err := io.Copy(out, in); err != nil {
		return err
	}
	return out.Sync()
}

func isCrossDeviceError(err error) bool {
	if err == nil {
		return false
	}
	return strings.Contains(err.Error(), "cross-device") || strings.Contains(err.Error(), "EXDEV")
}
