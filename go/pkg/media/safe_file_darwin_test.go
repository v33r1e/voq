//go:build darwin

package media

import (
	"path/filepath"
	"testing"

	"golang.org/x/sys/unix"
)

func TestWriteSafeFileDarwinQuarantine(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "payload.bin")
	if err := WriteSafeFile(path, []byte("MZ\x90\x00")); err != nil {
		t.Fatalf("WriteSafeFile failed: %v", err)
	}
	buf := make([]byte, 128)
	n, err := unix.Getxattr(path, "com.apple.quarantine", buf)
	if err != nil || n == 0 {
		t.Fatalf("expected com.apple.quarantine xattr on macOS, err=%v n=%d", err, n)
	}
}
