package core

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"nostr_bbs/pkg/client"
	"nostr_bbs/pkg/media"
	"nostr_bbs/pkg/secretgroups"
	"nostr_bbs/pkg/updater"
)

// TestOCR_H9_SecretGroupDownloadFileJSONContract verifies SecretGroupDownloadFile returns valid
// json.Marshal JSON with boolean "ok" AND "status":"ok" on success, and "ok":false on errors.
func TestOCR_H9_SecretGroupDownloadFileJSONContract(t *testing.T) {
	dataDir := t.TempDir()
	eng := NewEmptyEngine()
	eng.SetDataDir(dataDir)

	// 1. Uninitialized client returns valid JSON with ok:false.
	resErr := eng.SecretGroupDownloadFile("grp1", "stream1")
	var errObj map[string]interface{}
	if err := json.Unmarshal([]byte(resErr), &errObj); err != nil {
		t.Fatalf("H9: expected valid JSON on error, got %q: %v", resErr, err)
	}
	if okVal, present := errObj["ok"].(bool); !present || okVal {
		t.Fatalf("H9: expected ok:false on error response, got %v", errObj)
	}
	if errStr, _ := errObj["error"].(string); errStr == "" {
		t.Fatalf("H9: expected non-empty error string, got %v", errObj)
	}

	// 2. Success path returns valid JSON with ok:true, status:"ok", and properly escaped path.
	priv := make([]byte, 32)
	_, _ = rand.Read(priv)
	pubHex := strings.Repeat("2", 64)
	sgMgr := secretgroups.NewManager(dataDir, "alice", hex.EncodeToString(priv), pubHex, "Alice", nil)
	grp, err := sgMgr.CreateGroup("H9 Contract Group")
	if err != nil {
		t.Fatalf("CreateGroup: %v", err)
	}
	payload := []byte("h9 json contract payload")
	sum := sha256.Sum256(payload)
	shaHex := hex.EncodeToString(sum[:])
	srcFile := filepath.Join(t.TempDir(), "notes.txt")
	if err := os.WriteFile(srcFile, payload, 0600); err != nil {
		t.Fatalf("write srcFile: %v", err)
	}
	sgMgr.SetMediaTransport(nil, func(ctx context.Context, mediaURL, senderPK string) (string, string, error) {
		return srcFile, shaHex, nil
	})
	grp.Messages = append(grp.Messages, &secretgroups.GroupMessage{
		ID:       "msg_h9",
		GroupID:  grp.ID,
		SenderPK: pubHex,
		Attachment: &secretgroups.FileAttachmentNotice{
			StreamID: "stream_h9",
			FileName: `report "v1".txt`,
			FileSize: int64(len(payload)),
			SHA256:   shaHex,
			MediaURL: media.ConstructMediaURLV2("https://blossom.example/"+shaHex, strings.Repeat("a", 64), strings.Repeat("b", 24), media.DefaultChunkSize, shaHex, "text/plain", "notes.txt", int64(len(payload))),
		},
	})
	eng.mu.Lock()
	eng.client = &client.NostrClient{SecretGroups: sgMgr}
	eng.mu.Unlock()

	resOK := eng.SecretGroupDownloadFile(grp.ID, "stream_h9")
	var okObj map[string]interface{}
	if err := json.Unmarshal([]byte(resOK), &okObj); err != nil {
		t.Fatalf("H9: expected valid JSON on success, got %q: %v", resOK, err)
	}
	if okVal, _ := okObj["ok"].(bool); !okVal {
		t.Fatalf("H9: expected ok:true on success, got %v", okObj)
	}
	if stVal, _ := okObj["status"].(string); stVal != "ok" {
		t.Fatalf("H9: expected status:\"ok\" on success, got %v", okObj)
	}
	if pVal, _ := okObj["path"].(string); pVal == "" {
		t.Fatalf("H9: expected non-empty path on success, got %v", okObj)
	}
}

// TestOCR_M12_DownloadAndInstallUpdateFailClosedInSecretModeWhenClientNil verifies that
// DownloadAndInstallUpdate refuses to fall back to clearnet HTTP when e.client == nil in Secret Mode.
func TestOCR_M12_DownloadAndInstallUpdateFailClosedInSecretModeWhenClientNil(t *testing.T) {
	dataDir := t.TempDir()
	eng := NewEmptyEngine()
	eng.SetDataDir(dataDir)
	if err := eng.SetPrivacyMode(PrivacyModeSecret); err != nil {
		t.Fatalf("SetPrivacyMode(secret): %v", err)
	}

	platform := runtime.GOOS + "-" + runtime.GOARCH
	dummy := []byte("dummy-binary")
	sum := sha256.Sum256(dummy)

	eng.mu.Lock()
	eng.client = nil
	eng.cachedUpdateManifest = &updater.UpdateManifest{
		Schema:      updater.ManifestSchemaVersion,
		Channel:     "prod",
		VersionCode: 9999,
		VersionName: "9.9.99",
		ReleasedAt:  time.Now().Unix(),
		ExpiresAt:   time.Now().Unix() + 86400,
		Artifacts: map[string]*updater.ArtifactDescriptor{
			platform: {
				Platform: platform,
				FileName: "voq-test-bin",
				Size:     int64(len(dummy)),
				SHA256:   hex.EncodeToString(sum[:]),
				URLs:     []string{"https://198.51.100.55/voq-test-bin"},
			},
		},
	}
	eng.mu.Unlock()

	_, err := eng.DownloadAndInstallUpdate(filepath.Join(dataDir, "upd"), nil)
	if err == nil {
		t.Fatal("M12: expected DownloadAndInstallUpdate to fail closed in Secret Mode when e.client == nil")
	}
	if !strings.Contains(strings.ToLower(err.Error()), "secret mode requires tor") {
		t.Fatalf("M12: expected fail-closed secret mode Tor error, got: %v", err)
	}

	// Ensure no partial file was left behind from any clearnet attempt.
	if entries, _ := os.ReadDir(filepath.Join(dataDir, "upd")); len(entries) != 0 {
		t.Fatalf("M12: expected zero downloaded files in fail-closed secret mode, found %d", len(entries))
	}
}
