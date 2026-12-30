package core

import (
	"encoding/json"
	"testing"

	"nostr_bbs/pkg/models"
	"nostr_bbs/pkg/updater"
)

type mockUpdateListener struct {
	availableJSON string
	progressCalls int
}

func (m *mockUpdateListener) OnUpdateAvailable(updateJSON string) {
	m.availableJSON = updateJSON
}

func (m *mockUpdateListener) OnUpdateProgress(doneBytes, totalBytes int64, percent int, status string) {
	m.progressCalls++
}

func TestCoreUpdaterAPI(t *testing.T) {
	engine := &Engine{}

	// 1. Initial status with uninitialized client
	stJSON, err := engine.GetUpdateStatusJSON()
	if err != nil {
		t.Fatalf("GetUpdateStatusJSON failed: %v", err)
	}

	var st map[string]interface{}
	if err := json.Unmarshal([]byte(stJSON), &st); err != nil {
		t.Fatalf("Failed to parse status JSON: %v", err)
	}

	if st["has_update"] != false {
		t.Errorf("Expected has_update=false initially, got %v", st["has_update"])
	}

	curCode, _ := st["current_version_code"].(float64)
	if int(curCode) != updater.CurrentAppVersionCode {
		t.Errorf("Expected current_version_code %d, got %v", updater.CurrentAppVersionCode, curCode)
	}

	// 2. Register listener and dismiss updates
	listener := &mockUpdateListener{}
	engine.RegisterUpdateListener(listener)
	engine.DismissUpdate(12)
	engine.CheckForUpdates()
	engine.UnregisterUpdateListener(listener)
}

func TestCoreUpdaterAPIDisabledInFDroid(t *testing.T) {
	orig := models.SelfUpdaterEnabled
	models.SelfUpdaterEnabled = "false"
	t.Cleanup(func() { models.SelfUpdaterEnabled = orig })

	engine := &Engine{}
	stJSON, err := engine.GetUpdateStatusJSON()
	if err != nil {
		t.Fatalf("GetUpdateStatusJSON failed: %v", err)
	}
	var st map[string]interface{}
	if err := json.Unmarshal([]byte(stJSON), &st); err != nil {
		t.Fatalf("Unmarshal failed: %v", err)
	}
	if st["has_update"] != false || st["self_updater_enabled"] != false {
		t.Fatalf("expected has_update=false and self_updater_enabled=false, got %v", st)
	}
	if err := engine.IngestUpdateManifest(`{}`); err == nil {
		t.Fatal("expected IngestUpdateManifest to fail when self-updater is disabled")
	}
	if _, err := engine.DownloadAndInstallUpdate(t.TempDir(), nil); err == nil {
		t.Fatal("expected DownloadAndInstallUpdate to fail when self-updater is disabled")
	}
}
