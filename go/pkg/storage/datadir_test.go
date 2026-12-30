package storage

import (
	"path/filepath"
	"testing"
)

func TestResolveDesktopDataDir(t *testing.T) {
	t.Run("env NOSTR_BBS_DATA_DIR wins on all platforms", func(t *testing.T) {
		t.Setenv("NOSTR_BBS_DATA_DIR", "/custom/voq/data")
		t.Setenv("NOSTR_GOLDED_HOME", "/legacy/win")

		for _, goos := range []string{"linux", "darwin", "windows"} {
			got, err := ResolveDesktopDataDir(goos, false)
			if err != nil {
				t.Fatalf("ResolveDesktopDataDir(%s) error: %v", goos, err)
			}
			if got != filepath.Clean("/custom/voq/data") {
				t.Fatalf("ResolveDesktopDataDir(%s) = %q, want /custom/voq/data", goos, got)
			}
		}
	})

	t.Run("linux and darwin prod and test isolation", func(t *testing.T) {
		tmpHome := t.TempDir()
		t.Setenv("NOSTR_BBS_DATA_DIR", "")
		t.Setenv("HOME", tmpHome)

		for _, goos := range []string{"linux", "darwin"} {
			prodDir, err := ResolveDesktopDataDir(goos, false)
			if err != nil {
				t.Fatalf("prod %s error: %v", goos, err)
			}
			wantProd := filepath.Join(tmpHome, ".voq")
			if prodDir != wantProd {
				t.Fatalf("prod %s = %q, want %q", goos, prodDir, wantProd)
			}

			testDir, err := ResolveDesktopDataDir(goos, true)
			if err != nil {
				t.Fatalf("test %s error: %v", goos, err)
			}
			wantTest := filepath.Join(tmpHome, ".voq-test")
			if testDir != wantTest {
				t.Fatalf("test %s = %q, want %q", goos, testDir, wantTest)
			}
		}
	})

	t.Run("windows LOCALAPPDATA prod and test isolation", func(t *testing.T) {
		tmpLocal := t.TempDir()
		t.Setenv("NOSTR_BBS_DATA_DIR", "")
		t.Setenv("NOSTR_GOLDED_HOME", "")
		t.Setenv("LOCALAPPDATA", tmpLocal)

		prodDir, err := ResolveDesktopDataDir("windows", false)
		if err != nil {
			t.Fatalf("windows prod error: %v", err)
		}
		if prodDir != filepath.Join(tmpLocal, "VOQ") {
			t.Fatalf("windows prod = %q, want %q", prodDir, filepath.Join(tmpLocal, "VOQ"))
		}

		testDir, err := ResolveDesktopDataDir("windows", true)
		if err != nil {
			t.Fatalf("windows test error: %v", err)
		}
		if testDir != filepath.Join(tmpLocal, "VOQ-Test") {
			t.Fatalf("windows test = %q, want %q", testDir, filepath.Join(tmpLocal, "VOQ-Test"))
		}
	})

	t.Run("windows NOSTR_GOLDED_HOME override", func(t *testing.T) {
		t.Setenv("NOSTR_BBS_DATA_DIR", "")
		t.Setenv("NOSTR_GOLDED_HOME", "/win/custom/home")
		got, err := ResolveDesktopDataDir("windows", false)
		if err != nil {
			t.Fatalf("windows override error: %v", err)
		}
		if got != filepath.Clean("/win/custom/home") {
			t.Fatalf("windows override = %q, want /win/custom/home", got)
		}
	})
}

func TestAndroidStoragePackagePaths(t *testing.T) {
	if !isAndroidAppHome("/data/user/0/io.github.v33r1e.voq/files") {
		t.Fatal("expected prod Android HOME to match io.github.v33r1e.voq")
	}
	if !isAndroidAppHome("/data/user/0/io.github.v33r1e.voq.test/files") {
		t.Fatal("expected devtest Android HOME to match io.github.v33r1e.voq prefix")
	}
	if isAndroidAppHome("/data/user/0/org.nostr.golded/files") {
		t.Fatal("legacy org.nostr.golded path must not match new Android applicationId")
	}

	known := androidKnownDataDirs()
	if len(known) != 2 || known[0] != "/data/user/0/io.github.v33r1e.voq/files" || known[1] != "/data/data/io.github.v33r1e.voq/files" {
		t.Fatalf("unexpected androidKnownDataDirs: %v", known)
	}

	cands := androidSearchBaseCandidates()
	foundUserFiles := false
	for _, c := range cands {
		if c == "/data/user/0/io.github.v33r1e.voq/files" {
			foundUserFiles = true
		}
		if filepath.Base(c) == "org.nostr.golded" {
			t.Fatalf("legacy package path leaked into androidSearchBaseCandidates: %q", c)
		}
	}
	if !foundUserFiles {
		t.Fatalf("expected /data/user/0/io.github.v33r1e.voq/files in %v", cands)
	}
}
