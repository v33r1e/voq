package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"nostr_bbs/pkg/logger"
	"nostr_bbs/pkg/models"
	"nostr_bbs/pkg/tor"
	"nostr_bbs/pkg/updater"
)

// UpdateListener receives asynchronous software update notifications and progress updates.
type UpdateListener interface {
	OnUpdateAvailable(updateJSON string)
	OnUpdateProgress(doneBytes, totalBytes int64, percent int, status string)
}

// GetUpdateStatusJSON returns the current version and available update metadata as JSON.
func (e *Engine) GetUpdateStatusJSON() (string, error) {
	e.mu.RLock()
	c := e.client
	cachedManifest := e.cachedUpdateManifest
	cachedDismissed := e.cachedDismissedVersion
	lastErr := e.lastUpdateError
	e.mu.RUnlock()

	curCode, curName := updater.GetCurrentAppVersion()

	if !models.IsSelfUpdaterEnabled() {
		platform := fmt.Sprintf("%s-%s", runtime.GOOS, runtime.GOARCH)
		if runtime.GOOS == "android" {
			platform = "android-universal"
		}
		b, err := json.Marshal(map[string]interface{}{
			"current_version_code": curCode,
			"current_version_name": curName,
			"platform":             platform,
			"has_update":           false,
			"self_updater_enabled": false,
			"dismissed_version":    cachedDismissed,
		})
		if err != nil {
			return "", err
		}
		return string(b), nil
	}

	if c == nil {
		platform := fmt.Sprintf("%s-%s", runtime.GOOS, runtime.GOARCH)
		if runtime.GOOS == "android" {
			platform = "android-universal"
		}
		status := map[string]interface{}{
			"current_version_code": curCode,
			"current_version_name": curName,
			"platform":             platform,
			"has_update":           false,
			"dismissed_version":    cachedDismissed,
		}
		if lastErr != "" {
			status["last_error"] = lastErr
		}
		if cachedManifest != nil && cachedManifest.IsNewerThan(curCode, curName) {
			res := cachedManifest.Verify(curCode, time.Now().Unix(), nil)
			if res.Valid {
				status["has_update"] = true
				status["update_version_code"] = cachedManifest.VersionCode
				status["update_version_name"] = cachedManifest.VersionName
				status["released_at"] = cachedManifest.ReleasedAt
				status["release_notes"] = cachedManifest.ReleaseNotes
				status["valid_signer_count"] = res.ValidSignerCount
				status["signer_ids"] = res.SignerIDs

				art := cachedManifest.FindArtifact(platform)
				if art != nil {
					status["artifact_file_name"] = art.FileName
					status["artifact_size"] = art.Size
					status["artifact_sha256"] = art.SHA256
					status["artifact_sha3_512"] = art.SHA3_512
				}
			}
		}
		b, _ := json.Marshal(status)
		return string(b), nil
	}

	st := c.GetUpdateStatus()
	if lastErr != "" && (st["last_error"] == nil || st["last_error"] == "") {
		st["last_error"] = lastErr
	}
	if cachedManifest != nil && (st["has_update"] == false || st["has_update"] == nil) {
		if cachedManifest.IsNewerThan(curCode, curName) {
			res := cachedManifest.Verify(curCode, time.Now().Unix(), nil)
			if res.Valid {
				st["has_update"] = true
				st["update_version_code"] = cachedManifest.VersionCode
				st["update_version_name"] = cachedManifest.VersionName
				st["released_at"] = cachedManifest.ReleasedAt
				st["release_notes"] = cachedManifest.ReleaseNotes
				st["valid_signer_count"] = res.ValidSignerCount
				st["signer_ids"] = res.SignerIDs

				art := cachedManifest.FindArtifact(c.GetTargetPlatform())
				if art != nil {
					st["artifact_file_name"] = art.FileName
					st["artifact_size"] = art.Size
					st["artifact_sha256"] = art.SHA256
					st["artifact_sha3_512"] = art.SHA3_512
				}
			}
		}
	}
	b, err := json.Marshal(st)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// CheckForUpdates triggers an explicit query to connected external Nostr relays for new release manifests.
func (e *Engine) CheckForUpdates() {
	if !models.IsSelfUpdaterEnabled() {
		return
	}
	e.mu.RLock()
	c := e.client
	e.mu.RUnlock()

	if c != nil {
		c.CheckForUpdates()
	}
}

// DismissUpdate marks an update version as dismissed so popups are suppressed.
func (e *Engine) DismissUpdate(versionCode int) {
	e.mu.Lock()
	e.cachedDismissedVersion = versionCode
	c := e.client
	e.mu.Unlock()

	if c != nil {
		c.DismissUpdate(versionCode)
	}
}

// IngestUpdateManifest parses, verifies, and stores an update manifest JSON string directly into the engine.
func (e *Engine) IngestUpdateManifest(manifestJSON string) error {
	if !models.IsSelfUpdaterEnabled() {
		return errors.New("binary self-updater disabled in this build")
	}
	m, err := updater.ParseManifestFromNostrEvent(manifestJSON)
	if err != nil {
		return err
	}
	curCode, curName := updater.GetCurrentAppVersion()

	if !m.IsNewerThan(curCode, curName) {
		e.mu.Lock()
		if e.cachedUpdateManifest != nil && !e.cachedUpdateManifest.IsNewerThan(curCode, curName) {
			e.cachedUpdateManifest = nil
		}
		e.mu.Unlock()
		logger.Log("UPDATER", "Ingested update manifest v%s (code %d) matches or is <= current version (v%s, code %d); advancing since and skipping prompt",
			m.VersionName, m.VersionCode, curName, curCode)
		if m.ReleasedAt > 0 {
			e.AdvanceUpdateSince(m.ReleasedAt)
		} else {
			e.AdvanceUpdateSince(time.Now().Unix())
		}
		return nil
	}

	res := m.Verify(curCode, time.Now().Unix(), nil)
	if !res.Valid {
		e.mu.Lock()
		e.lastUpdateError = fmt.Sprintf("Untrusted update v%s rejected: %s", m.VersionName, res.Error)
		e.mu.Unlock()
		return fmt.Errorf("invalid manifest: %s", res.Error)
	}

	e.mu.Lock()
	e.lastUpdateError = ""
	e.cachedUpdateManifest = m
	c := e.client
	e.mu.Unlock()

	if c != nil {
		c.HandleIncomingUpdateEvent(&models.Event{
			Kind:    updater.ManifestNostrKind,
			Content: manifestJSON,
		})
	}
	e.notifyUpdateAvailable(m, res.SignerIDs)
	return nil
}

// DownloadAndInstallUpdate downloads the target platform artifact, verifies it against the signed manifest,
// and installs it. On Desktop, it atomically replaces the binary and restarts.
// On Android, it stages the verified APK in destDir and returns the staged APK path.
func (e *Engine) DownloadAndInstallUpdate(destDir string, onProgress func(done, total int64, percent int, status string)) (string, error) {
	if !models.IsSelfUpdaterEnabled() {
		return "", errors.New("binary self-updater disabled in this build")
	}
	e.mu.RLock()
	c := e.client
	cachedManifest := e.cachedUpdateManifest
	e.mu.RUnlock()

	var manifest *updater.UpdateManifest
	if c != nil {
		manifest = c.GetLatestUpdateManifest()
	}
	if manifest == nil {
		manifest = cachedManifest
	}

	if manifest == nil {
		return "", errors.New("no update manifest available")
	}

	platform := fmt.Sprintf("%s-%s", runtime.GOOS, runtime.GOARCH)
	if runtime.GOOS == "android" {
		platform = "android-universal"
	} else if c != nil {
		platform = c.GetTargetPlatform()
	}

	art := manifest.FindArtifact(platform)
	if art == nil {
		return "", fmt.Errorf("no artifact found for current platform %s", platform)
	}

	if destDir == "" {
		if runtime.GOOS != "android" {
			if stagedDir, err := updater.DesktopUpdatesStagingDir(GetBaseDataDir()); err == nil && stagedDir != "" {
				destDir = stagedDir
			} else {
				destDir = os.TempDir()
			}
		} else {
			destDir = os.TempDir()
		}
	}

	downloadDest := filepath.Join(destDir, art.FileName)

	progressWrapper := func(done, total int64) {
		percent := 0
		if total > 0 {
			percent = int((done * 100) / total)
		}
		if onProgress != nil {
			onProgress(done, total, percent, fmt.Sprintf("Downloading %s (%d%%)", art.FileName, percent))
		}
	}

	var chunkFetcher func(chunkIdx int) (*updater.ChunkPayload, error)
	if c != nil {
		chunkFetcher = c.NewRelayChunkFetcher(art.SHA256, art.NostrChunkCount, 20)
	} else {
		chunkFetcher = func(chunkIdx int) (*updater.ChunkPayload, error) {
			return nil, errors.New("relay client not available for chunk fetching")
		}
	}

	if c != nil {
		c.SetUpdateDownloading(true)
		defer c.SetUpdateDownloading(false)
		if c.IsLowPowerMode() {
			c.ExitLowPowerMode()
		}
	}

	if onProgress != nil {
		onProgress(0, art.Size, 0, "Starting download...")
	}

	ctx := context.Background()
	var httpClient *http.Client
	var dlOpts updater.DownloadOptions
	if c != nil {
		dlOpts = c.BuildUpdateDownloadOptions(manifest, art)
		if c.TorMgr != nil {
			httpClient = c.TorMgr.GetUntrustedHTTPClient(0)
		}
	} else {
		dlOpts.ExtraMirrorURLs = updater.GitHubReleaseArtifactFallbackURLs(models.EffectiveBuildChannel(), manifest.VersionName, art)
	}
	if httpClient == nil {
		if e.GetPrivacyMode() == PrivacyModeSecret {
			return "", errors.New("secret mode requires Tor for update downloads (fail-closed)")
		}
		httpClient = (&tor.TorManager{}).GetUntrustedHTTPClient(0)
	}
	if err := updater.DownloadArtifactToFileWithOptions(ctx, art, downloadDest, httpClient, dlOpts, chunkFetcher, progressWrapper); err != nil {
		return "", fmt.Errorf("update download failed: %w", err)
	}

	if onProgress != nil {
		onProgress(art.Size, art.Size, 100, "Verifying cryptographic signatures and digests...")
	}

	// Staging or Atomic Replacement
	if runtime.GOOS == "android" {
		stagedPath, err := updater.StageAndroidAPK(destDir, downloadDest)
		if err != nil {
			return "", err
		}
		if onProgress != nil {
			onProgress(art.Size, art.Size, 100, "APK verified and ready for installation")
		}
		return stagedPath, nil
	}

	// Desktop OS
	if err := updater.ApplyDesktopBinaryReplacementWithHash("", downloadDest, art.SHA256); err != nil {
		return "", fmt.Errorf("failed to replace desktop binary: %w", err)
	}
	if manifest.ReleasedAt > 0 {
		e.AdvanceUpdateSince(manifest.ReleasedAt)
	} else {
		e.AdvanceUpdateSince(time.Now().Unix())
	}

	if onProgress != nil {
		onProgress(art.Size, art.Size, 100, "Update installed! Restarting application...")
	}

	logger.Log("UPDATER", "Desktop binary replaced successfully with %s, scheduling restart in 800ms...", downloadDest)

	go func() {
		time.Sleep(800 * time.Millisecond)
		if err := updater.RestartDesktopApplication("", os.Args[1:]); err != nil {
			logger.Log("UPDATER", "Failed to restart desktop application: %v", err)
		}
	}()

	return downloadDest, nil
}

// AdvanceUpdateSince shifts the software update watermark timestamp.
func (e *Engine) AdvanceUpdateSince(ts int64) {
	e.mu.RLock()
	c := e.client
	e.mu.RUnlock()

	if c != nil {
		c.AdvanceUpdateSince(ts)
	}
}

// GetUpdateSince returns the software update watermark timestamp.
func (e *Engine) GetUpdateSince() int64 {
	e.mu.RLock()
	c := e.client
	e.mu.RUnlock()

	if c != nil {
		return c.GetUpdateSince()
	}
	return 0
}
