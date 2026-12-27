package media

import (
	"archive/zip"
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestWriteSafeFilePermissionsAndQuarantine(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "payload.bin")

	// Pre-create with 0755 to ensure WriteSafeFile strips +x bits.
	if err := os.WriteFile(path, []byte("old"), 0755); err != nil {
		t.Fatal(err)
	}

	if err := WriteSafeFile(path, []byte("MZ\x90\x00")); err != nil {
		t.Fatalf("WriteSafeFile failed: %v", err)
	}

	fi, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm()&0111 != 0 {
		t.Fatalf("expected no execute bits, got mode %o", fi.Mode().Perm())
	}
}

func TestArchiveZipSlipAndBombGuards(t *testing.T) {
	if _, err := ValidateArchiveEntryPath("/tmp/out", "../../.ssh/authorized_keys"); err == nil {
		t.Fatalf("expected Zip Slip error for ../../ path")
	}
	if _, err := ValidateArchiveEntryPath("/tmp/out", "/etc/passwd"); err == nil {
		t.Fatalf("expected Zip Slip error for absolute path")
	}

	// Build a ZIP with a Zip Slip entry
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	fw, err := zw.Create("../evil.txt")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = fw.Write([]byte("pwn"))
	_ = zw.Close()

	if err := ValidateZipArchive(buf.Bytes(), 1024*1024); err == nil {
		t.Fatalf("expected ValidateZipArchive to reject Zip Slip entry")
	}

	// Build a clean ZIP exceeding maxTotalBytes
	var bomb bytes.Buffer
	zw2 := zip.NewWriter(&bomb)
	fw2, err := zw2.Create("big.txt")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = fw2.Write(bytes.Repeat([]byte("A"), 2048))
	_ = zw2.Close()

	if err := ValidateZipArchive(bomb.Bytes(), 1024); err == nil {
		t.Fatalf("expected ValidateZipArchive to reject oversized payload")
	}
}
