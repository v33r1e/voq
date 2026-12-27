package storage

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// InitializedMarkerFile prevents automatic legacy migration from resurrecting
// stale legacy data after a user explicitly wiped the target data directory.
const InitializedMarkerFile = ".initialized"

// HasUserData reports whether dir contains recognizable VOQ/NostrGoldED user data.
func HasUserData(dir string) bool {
	if strings.TrimSpace(dir) == "" {
		return false
	}
	if fi, err := os.Stat(filepath.Join(dir, "networks")); err == nil && fi.IsDir() {
		return true
	}
	if fi, err := os.Stat(filepath.Join(dir, "db.key")); err == nil && !fi.IsDir() {
		return true
	}
	if fi, err := os.Stat(filepath.Join(dir, "profiles.json")); err == nil && !fi.IsDir() {
		return true
	}
	return false
}

// IsDataDirInitialized reports whether targetDir already contains user data or an
// explicit initialization marker.
func IsDataDirInitialized(dir string) bool {
	if strings.TrimSpace(dir) == "" {
		return false
	}
	if HasUserData(dir) {
		return true
	}
	if _, err := os.Stat(filepath.Join(dir, InitializedMarkerFile)); err == nil {
		return true
	}
	return false
}

// MarkDataDirInitialized writes the .initialized marker inside dir.
func MarkDataDirInitialized(dir string) error {
	if err := EnsureDesktopDataDir(dir); err != nil {
		return err
	}
	marker := filepath.Join(dir, InitializedMarkerFile)
	return os.WriteFile(marker, []byte("initialized\n"), 0600)
}

func isInsideGitRepo(dir string) bool {
	cur := filepath.Clean(dir)
	for i := 0; i < 4; i++ {
		if _, err := os.Stat(filepath.Join(cur, ".git")); err == nil {
			return true
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			break
		}
		cur = parent
	}
	return false
}

// FindLegacyDesktopSourceDir locates a candidate legacy data directory for automatic
// migration when the target desktop data directory is still uninitialized.
func FindLegacyDesktopSourceDir(goos, exePath string) string {
	if goos == "windows" {
		if homeDir, err := os.UserHomeDir(); err == nil && homeDir != "" {
			legacyWin := filepath.Join(homeDir, "NostrGoldED")
			if HasUserData(legacyWin) {
				return legacyWin
			}
		}
	}

	if exePath != "" {
		if resolved, err := filepath.EvalSymlinks(exePath); err == nil && resolved != "" {
			exePath = resolved
		}
		exeDir := filepath.Dir(exePath)
		if exeDir != "" && !isInsideGitRepo(exeDir) && HasUserData(exeDir) {
			return exeDir
		}
	}

	return ""
}

// MigrateLegacyDataDir atomically copies legacy user data (including db.key, networks/
// with SQLite WAL/SHM files, registries, and downloads/) from sourceDir into targetDir
// using a <targetDir>.migrating staging directory.
//
// It returns (true, nil) if migration occurred, (false, nil) if skipped because targetDir
// is already initialized or sourceDir has no user data, and never deletes sourceDir.
func MigrateLegacyDataDir(sourceDir, targetDir string) (bool, error) {
	sourceDir = strings.TrimSpace(sourceDir)
	targetDir = strings.TrimSpace(targetDir)
	if sourceDir == "" || targetDir == "" {
		return false, nil
	}
	cleanSrc := filepath.Clean(sourceDir)
	cleanDst := filepath.Clean(targetDir)
	if cleanSrc == cleanDst {
		return false, nil
	}
	if IsDataDirInitialized(cleanDst) {
		return false, nil
	}
	if !HasUserData(cleanSrc) {
		return false, nil
	}

	if err := os.MkdirAll(filepath.Dir(cleanDst), 0700); err != nil {
		return false, fmt.Errorf("create parent dir for %s: %w", cleanDst, err)
	}

	stagingDir := cleanDst + ".migrating"
	_ = os.RemoveAll(stagingDir)
	if err := os.MkdirAll(stagingDir, 0700); err != nil {
		return false, fmt.Errorf("create staging dir %s: %w", stagingDir, err)
	}
	cleanupStaging := true
	defer func() {
		if cleanupStaging {
			_ = os.RemoveAll(stagingDir)
		}
	}()

	copyItems := []string{
		"db.key",
		"profiles.json",
		"networks.json",
		"last_session.json",
		"privacy_mode.json",
		"networks",
		"downloads",
		"backups",
	}

	copiedAny := false
	for _, item := range copyItems {
		srcPath := filepath.Join(cleanSrc, item)
		fi, err := os.Stat(srcPath)
		if err != nil {
			continue
		}
		dstPath := filepath.Join(stagingDir, item)
		if fi.IsDir() {
			if err := copyDirRecursive(srcPath, dstPath); err != nil {
				return false, fmt.Errorf("copy legacy dir %s: %w", item, err)
			}
		} else {
			mode := os.FileMode(0600)
			if item != "db.key" {
				mode = 0644
			}
			if err := copyFileVerified(srcPath, dstPath, mode); err != nil {
				return false, fmt.Errorf("copy legacy file %s: %w", item, err)
			}
		}
		copiedAny = true
	}

	if !copiedAny {
		return false, nil
	}

	if err := os.WriteFile(filepath.Join(stagingDir, InitializedMarkerFile), []byte("migrated\n"), 0600); err != nil {
		return false, fmt.Errorf("write initialized marker: %w", err)
	}
	if runtime.GOOS != "windows" {
		_ = os.Chmod(stagingDir, 0700)
	}

	// If targetDir exists as an empty directory, remove it so atomic rename succeeds.
	if fi, err := os.Stat(cleanDst); err == nil && fi.IsDir() {
		entries, rErr := os.ReadDir(cleanDst)
		if rErr == nil && len(entries) == 0 {
			_ = os.Remove(cleanDst)
		}
	}

	if err := os.Rename(stagingDir, cleanDst); err != nil {
		return false, fmt.Errorf("promote migrated data dir %s -> %s: %w", stagingDir, cleanDst, err)
	}
	cleanupStaging = false
	return true, nil
}

func copyDirRecursive(srcDir, dstDir string) error {
	if err := os.MkdirAll(dstDir, 0700); err != nil {
		return err
	}
	entries, err := os.ReadDir(srcDir)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		srcPath := filepath.Join(srcDir, entry.Name())
		dstPath := filepath.Join(dstDir, entry.Name())
		if entry.IsDir() {
			if err := copyDirRecursive(srcPath, dstPath); err != nil {
				return err
			}
			continue
		}
		mode := os.FileMode(0644)
		if entry.Name() == "db.key" {
			mode = 0600
		}
		if err := copyFileVerified(srcPath, dstPath, mode); err != nil {
			return err
		}
	}
	return nil
}

func copyFileVerified(src, dst string, mode os.FileMode) error {
	srcInfo, err := os.Stat(src)
	if err != nil {
		return err
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()

	out, err := os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, mode)
	if err != nil {
		return err
	}
	written, copyErr := io.Copy(out, in)
	syncErr := out.Sync()
	closeErr := out.Close()
	if copyErr != nil {
		return copyErr
	}
	if syncErr != nil {
		return syncErr
	}
	if closeErr != nil {
		return closeErr
	}
	if written != srcInfo.Size() {
		return fmt.Errorf("short copy for %s: wrote %d of %d bytes", src, written, srcInfo.Size())
	}
	if runtime.GOOS != "windows" {
		_ = os.Chmod(dst, mode)
	}
	return nil
}
