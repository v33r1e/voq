package updater

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestApplyDesktopBinaryReplacement(t *testing.T) {
	tmpDir := t.TempDir()

	targetBin := filepath.Join(tmpDir, "nostr_golded")
	oldContent := []byte("ORIGINAL_APP_BINARY_V1.0.10")
	if err := os.WriteFile(targetBin, oldContent, 0755); err != nil {
		t.Fatalf("failed to create target binary: %v", err)
	}

	newBin := filepath.Join(tmpDir, "downloaded_new_binary.tmp")
	newContent := []byte("NEW_AUTHENTICATED_APP_BINARY_V1.0.11")
	if err := os.WriteFile(newBin, newContent, 0644); err != nil {
		t.Fatalf("failed to create new binary: %v", err)
	}

	// Apply replacement
	if err := ApplyDesktopBinaryReplacement(targetBin, newBin); err != nil {
		t.Fatalf("ApplyDesktopBinaryReplacement failed: %v", err)
	}

	// Verify targetBin contains new content
	replacedContent, err := os.ReadFile(targetBin)
	if err != nil {
		t.Fatalf("failed to read replaced binary: %v", err)
	}
	if !bytes.Equal(replacedContent, newContent) {
		t.Fatalf("replaced binary content mismatch: expected %s, got %s", newContent, replacedContent)
	}

	// Verify permissions (on unix executable bit should be set)
	info, err := os.Stat(targetBin)
	if err != nil {
		t.Fatalf("failed to stat target: %v", err)
	}
	if info.Mode()&0111 == 0 {
		t.Fatalf("executable permissions not set on target: %v", info.Mode())
	}
}

func TestStageAndroidAPK(t *testing.T) {
	tmpDir := t.TempDir()
	sourceAPK := filepath.Join(tmpDir, "downloaded_app.apk")
	apkBytes := []byte("FAKE_APK_ZIP_CONTAINER_PAYLOAD")
	if err := os.WriteFile(sourceAPK, apkBytes, 0644); err != nil {
		t.Fatalf("failed to create source APK: %v", err)
	}

	internalDir := filepath.Join(tmpDir, "android_internal_files")

	stagedPath, err := StageAndroidAPK(internalDir, sourceAPK)
	if err != nil {
		t.Fatalf("StageAndroidAPK failed: %v", err)
	}

	expectedStaged := filepath.Join(internalDir, "updates", "nostr_golded_update.apk")
	if stagedPath != expectedStaged {
		t.Fatalf("expected staged path %s, got %s", expectedStaged, stagedPath)
	}

	content, err := os.ReadFile(stagedPath)
	if err != nil {
		t.Fatalf("failed to read staged APK: %v", err)
	}
	if !bytes.Equal(content, apkBytes) {
		t.Fatal("staged APK content mismatch")
	}
}

func TestCleanupLegacyUpdateFiles(t *testing.T) {
	tmpDir := t.TempDir()

	oldFile := filepath.Join(tmpDir, "voq.exe.old")
	tmpFile := filepath.Join(tmpDir, ".nostr_golded_12345.tmp")
	voqTmpFile := filepath.Join(tmpDir, ".voq_upd_999.tmp")
	validFile := filepath.Join(tmpDir, "voq")

	_ = os.WriteFile(oldFile, []byte("old"), 0644)
	_ = os.WriteFile(tmpFile, []byte("tmp"), 0644)
	_ = os.WriteFile(voqTmpFile, []byte("tmp"), 0644)
	_ = os.WriteFile(validFile, []byte("valid"), 0755)

	CleanupLegacyUpdateFiles(tmpDir)

	if _, err := os.Stat(oldFile); !os.IsNotExist(err) {
		t.Fatal("expected oldFile to be cleaned up")
	}
	if _, err := os.Stat(tmpFile); !os.IsNotExist(err) {
		t.Fatal("expected tmpFile to be cleaned up")
	}
	if _, err := os.Stat(voqTmpFile); !os.IsNotExist(err) {
		t.Fatal("expected voqTmpFile to be cleaned up")
	}
	if _, err := os.Stat(validFile); err != nil {
		t.Fatal("validFile should not be cleaned up")
	}
}

func TestDesktopUpdatesStagingDirAndCleanup(t *testing.T) {
	baseDir := t.TempDir()
	stagedDir, err := DesktopUpdatesStagingDir(baseDir)
	if err != nil {
		t.Fatalf("DesktopUpdatesStagingDir failed: %v", err)
	}
	wantDir := filepath.Join(baseDir, "updates")
	if stagedDir != wantDir {
		t.Fatalf("stagedDir = %q, want %q", stagedDir, wantDir)
	}

	stale1 := filepath.Join(stagedDir, "voq_upd_12_voq_darwin_arm64")
	stale2 := filepath.Join(stagedDir, "nostr_golded_upd_11.tmp")
	keep := filepath.Join(stagedDir, "README.txt")
	_ = os.WriteFile(stale1, []byte("bin1"), 0700)
	_ = os.WriteFile(stale2, []byte("bin2"), 0700)
	_ = os.WriteFile(keep, []byte("keep"), 0600)

	CleanupStagedUpdates(baseDir)

	if _, err := os.Stat(stale1); !os.IsNotExist(err) {
		t.Fatal("expected stale1 to be removed")
	}
	if _, err := os.Stat(stale2); !os.IsNotExist(err) {
		t.Fatal("expected stale2 to be removed")
	}
	if _, err := os.Stat(keep); err != nil {
		t.Fatal("non-update file should not be removed")
	}
}

func TestVerifyFileSHA256(t *testing.T) {
	tmp := filepath.Join(t.TempDir(), "payload")
	_ = os.WriteFile(tmp, []byte("hello voq"), 0600)
	// sha256("hello voq") = 71a16220e028496915685f4b3214596f1379277f70e1063167002b249e27646b -> test mismatch first
	if err := verifyFileSHA256(tmp, "0000000000000000000000000000000000000000000000000000000000000000"); err == nil {
		t.Fatal("expected error on SHA-256 mismatch")
	}
	if err := verifyFileSHA256(tmp, ""); err != nil {
		t.Fatalf("empty expected hash should pass, got: %v", err)
	}
}

