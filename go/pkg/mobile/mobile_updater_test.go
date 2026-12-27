package mobile

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
	"time"

	"nostr_bbs/pkg/crypto"
	"nostr_bbs/pkg/updater"
)

type testUpdateListener struct {
	mu             sync.Mutex
	notified       bool
	version        string
	versionCode    int
	lastPercent    int
	progressEvents int
	lastStatus     string
}

func (l *testUpdateListener) OnUpdateAvailable(manifestJSON string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.notified = true
	var m map[string]interface{}
	_ = json.Unmarshal([]byte(manifestJSON), &m)
	if v, ok := m["update_version_name"].(string); ok && v != "" {
		l.version = v
	} else if v, ok := m["version_name"].(string); ok {
		l.version = v
	}
	if c, ok := m["update_version_code"].(float64); ok {
		l.versionCode = int(c)
	}
}

func (l *testUpdateListener) OnUpdateProgress(doneBytes, totalBytes int64, percent int, statusText string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.lastPercent = percent
	l.progressEvents++
	l.lastStatus = statusText
}

func TestMobileUpdaterAPI(t *testing.T) {
	eng := GetEngine()
	if eng == nil {
		t.Fatal("GetEngine returned nil")
	}

	listener := &testUpdateListener{}
	eng.SetUpdateListener(listener)
	SetUpdateListener(listener)

	statusJSON := eng.GetUpdateStatusJSON()
	var status map[string]interface{}
	if err := json.Unmarshal([]byte(statusJSON), &status); err != nil {
		t.Fatalf("failed to parse status JSON: %v", err)
	}

	if _, ok := status["current_version_code"]; !ok {
		t.Fatalf("missing current_version_code in status: %s", statusJSON)
	}
	if _, ok := status["platform"]; !ok {
		t.Fatalf("missing platform in status: %s", statusJSON)
	}

	// Test DismissUpdate
	eng.DismissUpdate(15)
	DismissUpdate(15)

	// Test CheckForUpdates
	eng.CheckForUpdates()
	CheckForUpdates()

	// Test standalone functions
	standaloneStatus := GetUpdateStatusJSON()
	if standaloneStatus == "" {
		t.Fatalf("standalone GetUpdateStatusJSON returned empty string")
	}
}

func TestMobile_ReleasePublishAndStageInstallE2E(t *testing.T) {
	eng := NewEngine()
	defer eng.Close()

	origCode, origName := updater.GetCurrentAppVersion()
	eng.SetCurrentAppVersion(17, "1.0.16")
	defer updater.SetCurrentAppVersion(origCode, origName)
	defer updater.ResetDefaultMaintainers()

	listener := &testUpdateListener{}
	eng.SetUpdateListener(listener)

	// 1. Load real dev-1.key or generate temporary hybrid maintainer key
	var priv *crypto.HybridPrivateKey
	keyID := "dev-1"
	if loadedPriv, loadedID, err := updater.LoadMaintainerKeyFile("../../../.keys/maintainers/dev-1.key"); err == nil {
		priv = loadedPriv
		keyID = loadedID
	} else {
		genPriv, genPub, gErr := crypto.GenerateHybridKeyPair()
		if gErr != nil {
			t.Fatalf("GenerateHybridKeyPair failed: %v", gErr)
		}
		priv = genPriv
		updater.SetTrustedMaintainers([]*updater.MaintainerKey{
			{
				ID:         keyID,
				Name:       "Test Maintainer 1",
				Ed25519Hex: genPub.Ed25519Hex(),
				MLDSAHex:   genPub.MLDSAHex(),
				PublicKey:  genPub,
			},
		})
	}

	// 2. Build simulated APK + host binary payload and serve via HTTP mirror
	tmpDir := t.TempDir()
	apkPayload := bytes.Repeat([]byte("PK\x03\x04_NOSTR_GOLDED_ANDROID_APK_V1.0.17_CODE_18_"), 2048)
	apkSourcePath := filepath.Join(tmpDir, "nostr_golded.apk")
	if err := os.WriteFile(apkSourcePath, apkPayload, 0644); err != nil {
		t.Fatalf("failed to write dummy APK: %v", err)
	}

	mirrorSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/nostr_golded.apk" {
			w.Header().Set("Content-Type", "application/vnd.android.package-archive")
			_, _ = w.Write(apkPayload)
			return
		}
		http.NotFound(w, r)
	}))
	defer mirrorSrv.Close()

	apkDesc, _, err := updater.BuildArtifactDescriptor("android-universal", apkSourcePath, []string{mirrorSrv.URL + "/nostr_golded.apk"})
	if err != nil {
		t.Fatalf("BuildArtifactDescriptor for android-universal failed: %v", err)
	}

	hostPlatform := fmt.Sprintf("%s-%s", runtime.GOOS, runtime.GOARCH)
	hostDesc, _, err := updater.BuildArtifactDescriptor(hostPlatform, apkSourcePath, []string{mirrorSrv.URL + "/nostr_golded.apk"})
	if err != nil {
		t.Fatalf("BuildArtifactDescriptor for %s failed: %v", hostPlatform, err)
	}

	now := time.Now().Unix()
	manifest := &updater.UpdateManifest{
		Schema:       updater.ManifestSchemaVersion,
		VersionCode:  18,
		VersionName:  "1.0.17",
		ReleasedAt:   now,
		ExpiresAt:    now + 86400*30,
		ReleaseNotes: "Mobile E2E automated release, verification, and APK staging test",
		Artifacts: map[string]*updater.ArtifactDescriptor{
			"android-universal": apkDesc,
			hostPlatform:        hostDesc,
		},
	}
	if err := manifest.Sign(keyID, priv); err != nil {
		t.Fatalf("manifest.Sign failed: %v", err)
	}

	_, mContent, _, err := updater.ManifestToNostrEvent(manifest)
	if err != nil {
		t.Fatalf("ManifestToNostrEvent failed: %v", err)
	}

	// 3. Ingest manifest while Engine has NO active NostrClient (simulates cold start on Android!)
	if err := eng.IngestUpdateManifest(mContent); err != nil {
		t.Fatalf("IngestUpdateManifest on cold-start engine failed: %v", err)
	}

	listener.mu.Lock()
	notified := listener.notified
	verName := listener.version
	verCode := listener.versionCode
	listener.mu.Unlock()

	if !notified || verName != "1.0.17" || verCode != 18 {
		t.Fatalf("expected UpdateListener notification for v1.0.17 (18), got notified=%v version=%s code=%d", notified, verName, verCode)
	}

	// 4. Verify StageAndroidAPK directly (passing filesDir/updates as MainViewModel.kt does)
	updatesDir := filepath.Join(tmpDir, "files", "updates")
	downloadedAPK := filepath.Join(updatesDir, "nostr_golded.apk")
	if err := os.MkdirAll(updatesDir, 0755); err != nil {
		t.Fatalf("MkdirAll updatesDir failed: %v", err)
	}
	if err := updater.DownloadArtifactToFile(t.Context(), apkDesc, downloadedAPK, nil, func(done, total int64) {
		pct := 0
		if total > 0 {
			pct = int((done * 100) / total)
		}
		listener.OnUpdateProgress(done, total, pct, "Downloading APK")
	}); err != nil {
		t.Fatalf("DownloadArtifactToFile for APK failed: %v", err)
	}

	stagedAPKPath, err := updater.StageAndroidAPK(updatesDir, downloadedAPK)
	if err != nil {
		t.Fatalf("StageAndroidAPK failed: %v", err)
	}

	// Ensure StageAndroidAPK did NOT nest /updates/updates when passed .../files/updates
	expectedStagedPath := filepath.Join(updatesDir, "nostr_golded_update.apk")
	if stagedAPKPath != expectedStagedPath {
		t.Fatalf("expected staged path %s (no nested /updates/updates), got %s", expectedStagedPath, stagedAPKPath)
	}

	stagedBytes, err := os.ReadFile(stagedAPKPath)
	if err != nil {
		t.Fatalf("failed to read staged APK: %v", err)
	}
	if !bytes.Equal(stagedBytes, apkPayload) {
		t.Fatalf("staged APK payload mismatch")
	}

	listener.mu.Lock()
	finalPct := listener.lastPercent
	progCount := listener.progressEvents
	listener.mu.Unlock()
	if progCount == 0 || finalPct != 100 {
		t.Fatalf("expected progress listener to reach 100%%, got %d%% (%d events)", finalPct, progCount)
	}
}

