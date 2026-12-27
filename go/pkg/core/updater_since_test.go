package core

import (
	"encoding/json"
	"os"
	"testing"
	"time"

	"nostr_bbs/pkg/client"
	"nostr_bbs/pkg/models"
	"nostr_bbs/pkg/storage"
	"nostr_bbs/pkg/updater"
)

func TestMatchingVersionSuppressionAndSinceAdvancement(t *testing.T) {
	origCode, origName := updater.GetCurrentAppVersion()
	updater.SetCurrentAppVersion(23, "1.0.23")
	defer updater.SetCurrentAppVersion(origCode, origName)

	tempProf := "test_prof_" + t.Name()
	tempNet := "test_net_" + t.Name()
	ps, err := storage.NewProfileStorageWithNetwork(tempProf, tempNet)
	if err != nil {
		t.Fatalf("failed to create storage: %v", err)
	}
	defer ps.Close()

	cli := &client.NostrClient{
		Running: true,
		Storage: ps,
	}

	eng := &Engine{
		client: cli,
	}

	// 1. Initial status has_update must be false
	stJSON, err := eng.GetUpdateStatusJSON()
	if err != nil {
		t.Fatalf("GetUpdateStatusJSON failed: %v", err)
	}
	var stMap map[string]interface{}
	if err := json.Unmarshal([]byte(stJSON), &stMap); err != nil {
		t.Fatalf("json parse failed: %v", err)
	}
	if stMap["has_update"] == true {
		t.Fatal("expected has_update=false initially")
	}

	// 2. Read manifest from file
	manifestData, err := os.ReadFile("../../../nostr_golded_manifest.json")
	if err != nil {
		t.Fatalf("failed to read nostr_golded_manifest.json: %v", err)
	}

	var parsedM updater.UpdateManifest
	if err := json.Unmarshal(manifestData, &parsedM); err != nil {
		t.Fatalf("failed to parse manifest json: %v", err)
	}
	// Dynamically set running app version to match the manifest version
	updater.SetCurrentAppVersion(parsedM.VersionCode, parsedM.VersionName)

	mockL := &mockUpdateListener{}
	eng.RegisterUpdateListener(mockL)

	// Ingest manifest with version matching current app version
	if err := eng.IngestUpdateManifest(string(manifestData)); err != nil {
		t.Fatalf("IngestUpdateManifest failed: %v", err)
	}

	// Listener must NOT have been notified
	if mockL.availableJSON != "" {
		t.Fatalf("Update listener must NOT be notified when manifest version == current app version! Got: %s", mockL.availableJSON)
	}

	// Status must still be has_update = false
	stJSON2, _ := eng.GetUpdateStatusJSON()
	var stMap2 map[string]interface{}
	_ = json.Unmarshal([]byte(stJSON2), &stMap2)
	if stMap2["has_update"] == true {
		t.Fatal("has_update must remain false when version == 23")
	}

	// Sync state since must have been advanced
	since := eng.GetUpdateSince()
	if since <= 0 {
		t.Fatalf("expected since watermark to be advanced, got %d", since)
	}

	// 3. Test incoming Nostr event via client
	cli.HandleIncomingUpdateEvent(&models.Event{
		Kind:      updater.ManifestNostrKind,
		Content:   string(manifestData),
		CreatedAt: time.Now().Unix(),
	})

	if mockL.availableJSON != "" {
		t.Fatal("Update listener must NOT be notified on HandleIncomingUpdateEvent when versions match!")
	}

	st3 := cli.GetUpdateStatus()
	if st3["has_update"] == true {
		t.Fatal("cli.GetUpdateStatus has_update must be false for matching version!")
	}
}
