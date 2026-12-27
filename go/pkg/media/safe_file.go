package media

import (
	"archive/zip"
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

const (
	// DefaultMaxArchiveUncompressedBytes caps total decompressed bytes to guard against zip bombs.
	DefaultMaxArchiveUncompressedBytes = 128 * 1024 * 1024 // 128 MB
	// DefaultMaxArchiveEntries caps total files inside an archive.
	DefaultMaxArchiveEntries = 4096
)

// WriteSafeFile writes data to targetPath without execute bits (0644) and attaches
// OS internet-quarantine attributes (com.apple.quarantine on macOS, Zone.Identifier on Windows).
func WriteSafeFile(targetPath string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(targetPath), 0755); err != nil {
		return err
	}
	if err := os.WriteFile(targetPath, data, 0644); err != nil {
		return err
	}
	// Explicitly ensure no execute bits remain even if umask/file existed before.
	if err := os.Chmod(targetPath, 0644); err != nil {
		return err
	}
	_ = applyOSQuarantine(targetPath)
	return nil
}

// ValidateArchiveEntryPath ensures an archive entry path cannot escape destDir (Zip Slip guard).
func ValidateArchiveEntryPath(destDir, entryName string) (string, error) {
	if entryName == "" {
		return "", fmt.Errorf("empty archive entry name")
	}
	if strings.ContainsRune(entryName, 0) {
		return "", fmt.Errorf("null byte in archive entry name")
	}
	cleanRel := filepath.Clean(strings.ReplaceAll(entryName, "\\", "/"))
	if filepath.IsAbs(cleanRel) || cleanRel == ".." || strings.HasPrefix(cleanRel, ".."+string(filepath.Separator)) || strings.HasPrefix(cleanRel, "../") {
		return "", fmt.Errorf("zip slip detected: %q", entryName)
	}
	absDest, err := filepath.Abs(destDir)
	if err != nil {
		return "", err
	}
	joined := filepath.Join(absDest, cleanRel)
	if joined != absDest && !strings.HasPrefix(joined, absDest+string(filepath.Separator)) {
		return "", fmt.Errorf("archive entry escapes destination: %q", entryName)
	}
	return joined, nil
}

// ValidateZipArchive verifies that a ZIP archive has no Zip Slip paths and stays within
// total decompressed size and entry count limits (Zip bomb guard).
func ValidateZipArchive(data []byte, maxTotalBytes int64) error {
	if maxTotalBytes <= 0 {
		maxTotalBytes = DefaultMaxArchiveUncompressedBytes
	}
	r, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return fmt.Errorf("invalid zip archive: %w", err)
	}
	if len(r.File) > DefaultMaxArchiveEntries {
		return fmt.Errorf("too many archive entries: %d", len(r.File))
	}
	var totalRead int64
	for _, f := range r.File {
		if _, err := ValidateArchiveEntryPath("/safe_root", f.Name); err != nil {
			return err
		}
		if f.FileInfo().IsDir() {
			continue
		}
		if int64(f.UncompressedSize64) > maxTotalBytes || totalRead+int64(f.UncompressedSize64) > maxTotalBytes {
			return fmt.Errorf("zip bomb guard: declared uncompressed size exceeds %d bytes", maxTotalBytes)
		}
		rc, err := f.Open()
		if err != nil {
			return err
		}
		remaining := maxTotalBytes - totalRead + 1
		n, copyErr := io.Copy(io.Discard, io.LimitReader(rc, remaining))
		_ = rc.Close()
		if copyErr != nil {
			return copyErr
		}
		totalRead += n
		if totalRead > maxTotalBytes {
			return fmt.Errorf("zip bomb guard: decompressed size exceeds %d bytes", maxTotalBytes)
		}
	}
	return nil
}
