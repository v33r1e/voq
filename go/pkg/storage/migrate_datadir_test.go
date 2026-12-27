package storage

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestMigrateLegacyDataDir_FullAtomicCopy(t *testing.T) {
	root := t.TempDir()
	src := filepath.Join(root, "NostrGoldED")
	dst := filepath.Join(root, "VOQ")

	netDir := filepath.Join(src, "networks", "nostr_bbs_network_v1")
	if err := os.MkdirAll(netDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(src, "downloads"), 0700); err != nil {
		t.Fatal(err)
	}

	files := map[string]string{
		filepath.Join(src, "db.key"):                       "0123456789abcdef0123456789abcdef",
		filepath.Join(src, "profiles.json"):                `[{"profile_name":"alice"}]`,
		filepath.Join(src, "networks.json"):                `[]`,
		filepath.Join(src, "last_session.json"):            `{"profile":"alice"}`,
		filepath.Join(src, "privacy_mode.json"):            `{"mode":"direct"}`,
		filepath.Join(netDir, "db.key"):                    "fedcba9876543210fedcba9876543210",
		filepath.Join(netDir, "nostr_alice.db"):            "encrypted-db-bytes",
		filepath.Join(netDir, "nostr_alice.db-wal"):        "wal-bytes",
		filepath.Join(netDir, "nostr_alice.db-shm"):        "shm-bytes",
		filepath.Join(src, "downloads", "attachment.bin"):  "payload",
	}
	for p, content := range files {
		if err := os.WriteFile(p, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}

	migrated, err := MigrateLegacyDataDir(src, dst)
	if err != nil {
		t.Fatalf("MigrateLegacyDataDir error: %v", err)
	}
	if !migrated {
		t.Fatalf("expected migrated=true")
	}

	// Verify all files including db.key and WAL/SHM were copied
	for p, want := range files {
		rel, _ := filepath.Rel(src, p)
		gotBytes, err := os.ReadFile(filepath.Join(dst, rel))
		if err != nil {
			t.Fatalf("missing migrated file %s: %v", rel, err)
		}
		if string(gotBytes) != want {
			t.Fatalf("file %s content=%q, want %q", rel, string(gotBytes), want)
		}
	}

	// Verify .initialized marker created and staging dir removed
	if _, err := os.Stat(filepath.Join(dst, InitializedMarkerFile)); err != nil {
		t.Fatalf("expected .initialized marker in dst: %v", err)
	}
	if _, err := os.Stat(dst + ".migrating"); !os.IsNotExist(err) {
		t.Fatalf("expected staging dir to be removed")
	}

	// Verify source was NOT deleted
	if _, err := os.Stat(filepath.Join(src, "db.key")); err != nil {
		t.Fatalf("legacy source db.key must not be deleted automatically: %v", err)
	}

	// Verify 0600 permissions on db.key on POSIX
	if runtime.GOOS != "windows" {
		fi, err := os.Stat(filepath.Join(dst, "db.key"))
		if err != nil {
			t.Fatal(err)
		}
		if fi.Mode().Perm() != 0600 {
			t.Fatalf("db.key mode = %o, want 0600", fi.Mode().Perm())
		}
	}
}

func TestMigrateLegacyDataDir_SkipsPopulatedTarget(t *testing.T) {
	root := t.TempDir()
	src := filepath.Join(root, "legacy")
	dst := filepath.Join(root, "target")
	_ = os.MkdirAll(src, 0700)
	_ = os.MkdirAll(dst, 0700)
	_ = os.WriteFile(filepath.Join(src, "db.key"), []byte("old-key"), 0600)
	_ = os.WriteFile(filepath.Join(dst, "db.key"), []byte("new-key"), 0600)

	migrated, err := MigrateLegacyDataDir(src, dst)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if migrated {
		t.Fatalf("expected migration skipped when target already has db.key")
	}
	got, _ := os.ReadFile(filepath.Join(dst, "db.key"))
	if string(got) != "new-key" {
		t.Fatalf("target db.key was overwritten: got %q", string(got))
	}
}

func TestMigrateLegacyDataDir_RespectsInitializedWipeMarker(t *testing.T) {
	root := t.TempDir()
	src := filepath.Join(root, "legacy")
	dst := filepath.Join(root, "target")
	_ = os.MkdirAll(src, 0700)
	_ = os.WriteFile(filepath.Join(src, "db.key"), []byte("stale-old-key"), 0600)

	if err := MarkDataDirInitialized(dst); err != nil {
		t.Fatal(err)
	}

	migrated, err := MigrateLegacyDataDir(src, dst)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if migrated {
		t.Fatalf("expected migration skipped when .initialized marker exists")
	}
	if _, err := os.Stat(filepath.Join(dst, "db.key")); !os.IsNotExist(err) {
		t.Fatalf("stale legacy db.key was resurrected despite .initialized marker")
	}
}
