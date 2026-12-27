package storage

import (
	"path/filepath"
	"testing"

	"nostr_bbs/pkg/models"
)

func TestActiveDeepLinkWebURLOverwriteOnlyLatest(t *testing.T) {
	tmpDir := t.TempDir()
	db, err := OpenSQLiteDB(filepath.Join(tmpDir, "test_deeplink_url.db"))
	if err != nil {
		t.Fatalf("OpenSQLiteDB failed: %v", err)
	}
	defer db.Close()

	ps := &ProfileStorage{
		ProfileName: "alice",
		NetworkKey:  models.VOQNetworkKey,
		DB:          db,
	}

	if got := ps.GetActiveDeepLinkWebURL(); got != models.DefaultDeepLinkWebBaseURL {
		t.Fatalf("expected default URL %q, got %q", models.DefaultDeepLinkWebBaseURL, got)
	}

	if _, err := ps.SetActiveDeepLinkWebURL("http://insecure.example.com"); err == nil {
		t.Fatal("expected http:// to be rejected")
	}

	got1, err := ps.SetActiveDeepLinkWebURL("https://v2.nsite.run/")
	if err != nil || got1 != "https://v2.nsite.run" {
		t.Fatalf("SetActiveDeepLinkWebURL v2 failed: %v (%q)", err, got1)
	}

	got2, err := ps.SetActiveDeepLinkWebURL("https://v3.nsite.to")
	if err != nil || got2 != "https://v3.nsite.to" {
		t.Fatalf("SetActiveDeepLinkWebURL v3 failed: %v (%q)", err, got2)
	}

	if active := ps.GetActiveDeepLinkWebURL(); active != "https://v3.nsite.to" {
		t.Fatalf("expected only latest URL v3 persisted, got %q", active)
	}

	// Legacy *.nsite.lol cached URLs (blocked in RU) must fall back to DefaultDeepLinkWebBaseURL
	if _, err := ps.SetActiveDeepLinkWebURL("https://npub1aqf9jqwx5l8aahfhhn7xvp5v8mdyrl4750hes6wze0ptuzvxk3dsed3gud.nsite.lol"); err != nil {
		t.Fatalf("SetActiveDeepLinkWebURL nsite.lol failed: %v", err)
	}
	if active := ps.GetActiveDeepLinkWebURL(); active != models.DefaultDeepLinkWebBaseURL {
		t.Fatalf("expected legacy nsite.lol to fall back to %q, got %q", models.DefaultDeepLinkWebBaseURL, active)
	}
}
