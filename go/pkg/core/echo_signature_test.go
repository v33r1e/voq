package core

import (
	"os"
	"testing"

	"nostr_bbs/pkg/storage"
)

func TestEchoSignatureSettingsPersistence(t *testing.T) {
	tmpDir := t.TempDir()
	oldEnv := os.Getenv("NOSTR_BBS_DATA_DIR")
	oldBase := storage.GetBaseDataDir()
	t.Cleanup(func() {
		_ = os.Setenv("NOSTR_BBS_DATA_DIR", oldEnv)
		storage.SetBaseDataDir(oldBase)
	})
	_ = os.Setenv("NOSTR_BBS_DATA_DIR", tmpDir)
	storage.SetBaseDataDir(tmpDir)

	eng := &Engine{}
	defCfg := eng.GetEchoSignatureSettings()
	if defCfg.RandomEnabled || defCfg.CustomText != "" {
		t.Fatalf("expected default random=false, custom='', got %+v", defCfg)
	}

	if err := eng.SetEchoSignatureSettings(true, "  No logs, no masters  "); err != nil {
		t.Fatalf("SetEchoSignatureSettings failed: %v", err)
	}

	got := eng.GetEchoSignatureSettings()
	if !got.RandomEnabled {
		t.Fatalf("expected RandomEnabled=true, got false")
	}
	if got.CustomText != "No logs, no masters" {
		t.Fatalf("expected trimmed custom text, got %q", got.CustomText)
	}
}
