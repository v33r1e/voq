package client

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"runtime"
	"strings"
	"time"

	"nostr_bbs/pkg/clock"
	"nostr_bbs/pkg/logger"
	"nostr_bbs/pkg/media"
	"nostr_bbs/pkg/models"
	"nostr_bbs/pkg/tor"
	"nostr_bbs/pkg/updater"
)

func isEndpointsKind30099Event(ev *models.Event) bool {
	if ev == nil || ev.Kind != updater.ManifestNostrKind {
		return false
	}
	for _, tag := range ev.Tags {
		if len(tag) >= 2 && tag[0] == "d" {
			if tag[1] == updater.EndpointsDTag {
				return true
			}
			if tag[1] == updater.ManifestDTag {
				return false
			}
		}
	}
	var peek struct {
		Schema string `json:"schema"`
	}
	if err := json.Unmarshal([]byte(ev.Content), &peek); err == nil {
		return peek.Schema == updater.EndpointsSchemaVersion
	}
	return false
}

// HandleIncomingUpdateEvent handles Kind 30099 (Manifest & Signed Endpoints) and Kind 30100 (Chunk).
func (c *NostrClient) HandleIncomingUpdateEvent(ev *models.Event) {
	if ev == nil || c == nil {
		return
	}

	if ev.Kind == updater.ManifestNostrKind {
		if isEndpointsKind30099Event(ev) {
			c.handleNetworkEndpointsEvent(ev)
			return
		}
		if !models.IsSelfUpdaterEnabled() {
			return
		}
		c.handleUpdateManifestEvent(ev)
		return
	}

	if ev.Kind == updater.ChunkNostrKind {
		if !models.IsSelfUpdaterEnabled() {
			return
		}
		c.handleUpdateChunkEvent(ev)
		return
	}
}

const (
	SyncFeedSoftwareUpdate    = "software_update_manifest"
	SyncFeedDismissedUpdate   = "dismissed_update_version"
	SyncFeedCachedManifest    = "software_update_manifest_json"
	SyncFeedEndpointsRevision = "network_endpoints_revision"
	SyncFeedCachedEndpoints   = "network_endpoints_json"
)

// GetUpdateSince returns the last synced timestamp for software update manifests.
func (c *NostrClient) GetUpdateSince() int64 {
	if c == nil || c.Storage == nil {
		return 0
	}
	return c.Storage.GetSyncState(SyncFeedSoftwareUpdate)
}

// AdvanceUpdateSince updates the software update manifest watermark in storage.
func (c *NostrClient) AdvanceUpdateSince(ts int64) {
	if c == nil || c.Storage == nil {
		return
	}
	if ts <= 0 {
		ts = clock.Unix()
	}
	cur := c.Storage.GetSyncState(SyncFeedSoftwareUpdate)
	if ts > cur {
		_ = c.Storage.SaveSyncState(SyncFeedSoftwareUpdate, ts)
	}
}

func (c *NostrClient) handleUpdateManifestEvent(ev *models.Event) {
	if !models.IsSelfUpdaterEnabled() {
		return
	}
	m, err := updater.ParseManifestFromNostrEvent(ev.Content)
	if err != nil {
		logger.Log("UPDATER", "Failed to parse update manifest: %v", err)
		return
	}

	if !updater.IsManifestAllowedForBuildChannel(models.EffectiveBuildChannel(), m.Channel) {
		logger.Log("UPDATER", "Skipping update manifest v%s (channel=%q) in %s build channel", m.VersionName, m.Channel, models.EffectiveBuildChannel())
		return
	}

	curCode, curName := updater.GetCurrentAppVersion()
	dismissed := c.GetDismissedUpdateVersion()

	// If manifest version is <= curCode or matches curName, do NOT show or notify, and advance since
	if !m.IsNewerThan(curCode, curName) {
		c.mu.Lock()
		if c.LatestUpdateManifest != nil && !c.LatestUpdateManifest.IsNewerThan(curCode, curName) {
			c.LatestUpdateManifest = nil
		}
		c.mu.Unlock()
		logger.Log("UPDATER", "Received update manifest v%s (code %d) matches or is <= current version (v%s, code %d); advancing since and skipping all notifications",
			m.VersionName, m.VersionCode, curName, curCode)
		if ev.CreatedAt > 0 {
			c.AdvanceUpdateSince(ev.CreatedAt)
		} else if m.ReleasedAt > 0 {
			c.AdvanceUpdateSince(m.ReleasedAt)
		}
		return
	}

	// Verify using current app version code and quorum
	res := m.Verify(curCode, clock.Unix(), nil)
	c.mu.Lock()
	if !res.Valid {
		c.LastUpdateError = fmt.Sprintf("Untrusted update v%s rejected: %s", m.VersionName, res.Error)
		c.mu.Unlock()
		logger.Log("UPDATER", "Received update manifest is invalid or untrusted: %s", res.Error)
		return
	}
	c.LastUpdateError = ""

	// Without a `since` filter every relay may return its stored copy; never let an
	// older (but still newer-than-installed) manifest replace a higher one.
	if prev := c.LatestUpdateManifest; prev != nil && prev.VersionCode > m.VersionCode {
		c.mu.Unlock()
		return
	}
	c.LatestUpdateManifest = m
	notifyCb := c.OnUpdateAvailable
	c.mu.Unlock()

	c.persistUpdateManifest(ev.Content)
	if strings.TrimSpace(m.DeepLinkWebURL) != "" && c.Storage != nil {
		if _, err := c.Storage.SetActiveDeepLinkWebURL(m.DeepLinkWebURL); err != nil {
			logger.Log("UPDATER", "Failed to save active deep-link web URL from manifest: %v", err)
		}
	}

	logger.Log("UPDATER", "Verified valid update manifest v%s (code %d) signed by %d/10 maintainers: %v",
		m.VersionName, m.VersionCode, res.ValidSignerCount, res.SignerIDs)

	c.MarkSnapshotDirty()

	if m.IsNewerThan(curCode, curName) && (dismissed == 0 || m.VersionCode > dismissed) && notifyCb != nil {
		notifyCb(m, res.SignerIDs)
	}
}

// persistUpdateManifest stores the raw verified manifest JSON in sync_state so an
// available update stays visible after an app restart or failed download, even
// before any relay answers.
func (c *NostrClient) persistUpdateManifest(raw string) {
	if c == nil || c.Storage == nil || raw == "" {
		return
	}
	if err := c.Storage.SaveSyncStateText(SyncFeedCachedManifest, raw); err != nil {
		logger.Log("UPDATER", "Failed to persist update manifest cache: %v", err)
	}
}

// LoadCachedUpdateManifest restores the persisted manifest into
// LatestUpdateManifest when nothing newer is held in memory and it is still a
// verified, unexpired update over the running version. It never deletes the
// cache: the running version may not be known yet (Android injects it after
// engine init), and GetUpdateStatus re-checks IsNewerThan on every call.
func (c *NostrClient) LoadCachedUpdateManifest() *updater.UpdateManifest {
	if c == nil || c.Storage == nil || !models.IsSelfUpdaterEnabled() {
		return nil
	}
	raw := c.Storage.GetSyncStateText(SyncFeedCachedManifest)
	if raw == "" {
		return nil
	}
	m, err := updater.ParseManifestFromNostrEvent(raw)
	if err != nil || m == nil {
		return nil
	}
	if !updater.IsManifestAllowedForBuildChannel(models.EffectiveBuildChannel(), m.Channel) {
		return nil
	}
	curCode, curName := updater.GetCurrentAppVersion()
	if !m.IsNewerThan(curCode, curName) {
		return nil
	}
	if res := m.Verify(curCode, clock.Unix(), nil); !res.Valid {
		return nil
	}
	if strings.TrimSpace(m.DeepLinkWebURL) != "" {
		_, _ = c.Storage.SetActiveDeepLinkWebURL(m.DeepLinkWebURL)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.LatestUpdateManifest == nil || c.LatestUpdateManifest.VersionCode < m.VersionCode {
		c.LatestUpdateManifest = m
	}
	return c.LatestUpdateManifest
}

// GetStoredEndpointsRevision returns the highest verified NetworkEndpointsManifest revision
// held in memory or persisted in SQLite sync_state.
func (c *NostrClient) GetStoredEndpointsRevision() int {
	if c == nil {
		return 0
	}
	c.mu.RLock()
	rev := 0
	if c.LatestEndpointsManifest != nil {
		rev = c.LatestEndpointsManifest.Revision
	}
	st := c.Storage
	c.mu.RUnlock()
	if st != nil {
		if stored := int(st.GetSyncState(SyncFeedEndpointsRevision)); stored > rev {
			rev = stored
		}
	}
	return rev
}

// GetLatestEndpointsManifest returns the active verified NetworkEndpointsManifest thread-safely.
func (c *NostrClient) GetLatestEndpointsManifest() *updater.NetworkEndpointsManifest {
	if c == nil {
		return nil
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.LatestEndpointsManifest
}

// handleNetworkEndpointsEvent verifies and applies a signed Kind 30099 (#d: "nostr-golded-endpoints") event.
func (c *NostrClient) handleNetworkEndpointsEvent(ev *models.Event) {
	if c == nil || ev == nil {
		return
	}
	ep, err := updater.ParseEndpointsFromNostrEvent(ev.Content)
	if err != nil {
		logger.Log("UPDATER", "Failed to parse network endpoints event: %v", err)
		return
	}
	if !updater.IsManifestAllowedForBuildChannel(models.EffectiveBuildChannel(), ep.Channel) {
		logger.Log("UPDATER", "Skipping endpoints rev %d (channel=%q) in %s build channel", ep.Revision, ep.Channel, models.EffectiveBuildChannel())
		return
	}
	currentRev := c.GetStoredEndpointsRevision()
	res := ep.Verify(currentRev, clock.Unix(), nil)
	if !res.Valid {
		logger.Log("UPDATER", "Rejected network endpoints rev %d: %s", ep.Revision, res.Error)
		return
	}

	c.endpointsApplyMu.Lock()
	defer c.endpointsApplyMu.Unlock()

	c.mu.Lock()
	if c.LatestEndpointsManifest != nil && c.LatestEndpointsManifest.Revision >= ep.Revision {
		c.mu.Unlock()
		return
	}
	c.LatestEndpointsManifest = ep
	st := c.Storage
	c.mu.Unlock()

	if st != nil {
		if err := st.SaveSyncStateText(SyncFeedCachedEndpoints, ev.Content); err != nil {
			logger.Log("UPDATER", "Failed to persist network endpoints JSON: %v", err)
		}
		if err := st.SaveSyncState(SyncFeedEndpointsRevision, int64(ep.Revision)); err != nil {
			logger.Log("UPDATER", "Failed to persist network endpoints revision: %v", err)
		}
	}

	c.applySignedEndpoints(ep)
	logger.Log("UPDATER", "Adopted signed network endpoints rev %d (%d relays, %d blossom servers, signers=%v)",
		ep.Revision, len(ep.Relays), len(ep.BlossomServers), res.SignerIDs)
}

// LoadCachedNetworkEndpoints restores and verifies a persisted NetworkEndpointsManifest from SQLite sync_state.
func (c *NostrClient) LoadCachedNetworkEndpoints() *updater.NetworkEndpointsManifest {
	if c == nil {
		return nil
	}
	c.endpointsApplyMu.Lock()
	defer c.endpointsApplyMu.Unlock()

	c.mu.RLock()
	st := c.Storage
	c.mu.RUnlock()
	if st == nil {
		return nil
	}
	raw := st.GetSyncStateText(SyncFeedCachedEndpoints)
	if raw == "" {
		return nil
	}
	ep, err := updater.ParseEndpointsFromNostrEvent(raw)
	if err != nil || ep == nil {
		return nil
	}
	if !updater.IsManifestAllowedForBuildChannel(models.EffectiveBuildChannel(), ep.Channel) {
		return nil
	}
	// Verify against revision 0 so a cached valid unexpired revision restores cleanly,
	// then enforce the persisted SyncFeedEndpointsRevision watermark against rollback.
	if res := ep.Verify(0, clock.Unix(), nil); !res.Valid {
		return nil
	}
	storedRev := int(st.GetSyncState(SyncFeedEndpointsRevision))
	if storedRev > 0 && ep.Revision < storedRev {
		logger.Log("UPDATER", "Rejected cached network endpoints rev %d (< persisted watermark %d)", ep.Revision, storedRev)
		return nil
	}
	c.mu.Lock()
	if c.LatestEndpointsManifest == nil || c.LatestEndpointsManifest.Revision < ep.Revision {
		c.LatestEndpointsManifest = ep
	}
	active := c.LatestEndpointsManifest
	c.mu.Unlock()
	if active != nil {
		c.applySignedEndpoints(active)
	}
	return active
}

// applySignedEndpoints merges signed rotated relays and Blossom servers into runtime candidate pools
// WITHOUT modifying or overwriting manual user configuration in Storage.Config.Relays.
func (c *NostrClient) applySignedEndpoints(ep *updater.NetworkEndpointsManifest) {
	if c == nil || ep == nil {
		return
	}
	if len(ep.BlossomServers) > 0 {
		media.SetSignedBlossomServers(ep.BlossomServers)
	}

	var validRelays []string
	for _, r := range ep.Relays {
		if clean, err := updater.ValidateRelayEndpointURL(r); err == nil {
			validRelays = append(validRelays, clean)
		}
	}
	if len(validRelays) == 0 {
		return
	}

	// Honor explicit environment relay isolation (e.g. local test harness).
	if os.Getenv("NOSTR_BBS_RELAYS") != "" {
		return
	}

	var toStart []*RelayConnection
	c.mu.Lock()
	c.signedFallbackRelays = validRelays
	running := c.Running
	if c.RelayConns == nil {
		c.RelayConns = make(map[string]*RelayConnection)
	}
	existingNorm := make(map[string]bool, len(c.RelayConns))
	for existingURL := range c.RelayConns {
		existingNorm[normalizeRelayURL(existingURL)] = true
	}
	if running {
		for _, r := range validRelays {
			norm := normalizeRelayURL(r)
			if existingNorm[norm] || IsRelaySuspended(r) {
				continue
			}
			rc := NewRelayConnection(r, c, c.TorMgr)
			c.RelayConns[r] = rc
			existingNorm[norm] = true
			toStart = append(toStart, rc)
		}
	}
	c.mu.Unlock()

	for _, rc := range toStart {
		rc.Start()
	}
}

func (c *NostrClient) handleUpdateChunkEvent(ev *models.Event) {
	cp, err := updater.ParseChunkFromNostrEvent(ev.Content)
	if err != nil {
		return
	}

	key := fmt.Sprintf("%s:%d", cp.ArtifactSHA256, cp.ChunkIndex)
	c.updateChunksMu.Lock()
	if c.updateChunks == nil {
		c.updateChunks = make(map[string]*updater.ChunkPayload)
	}
	c.updateChunks[key] = cp
	c.updateChunksMu.Unlock()
}

// GetTargetPlatform returns the current OS/Arch descriptor string.
func (c *NostrClient) GetTargetPlatform() string {
	if runtime.GOOS == "android" {
		return "android-universal"
	}
	return fmt.Sprintf("%s-%s", runtime.GOOS, runtime.GOARCH)
}

// GetUpdateStatus returns the current version, available update status, signers, etc.
func (c *NostrClient) GetUpdateStatus() map[string]interface{} {
	c.mu.RLock()
	m := c.LatestUpdateManifest
	prog := c.UpdateProgress
	lastErr := c.LastUpdateError
	c.mu.RUnlock()

	dismissed := c.GetDismissedUpdateVersion()
	curCode, curName := updater.GetCurrentAppVersion()
	status := map[string]interface{}{
		"current_version_code": curCode,
		"current_version_name": curName,
		"platform":             c.GetTargetPlatform(),
		"has_update":           false,
		"self_updater_enabled": models.IsSelfUpdaterEnabled(),
		"dismissed_version":    dismissed,
	}

	if !models.IsSelfUpdaterEnabled() {
		return status
	}

	if lastErr != "" {
		status["last_error"] = lastErr
		status["last_update_error"] = lastErr
	}

	if prog != nil {
		status["progress"] = prog
	}

	if m == nil {
		m = c.LoadCachedUpdateManifest()
	}

	if m != nil {
		if m.IsNewerThan(curCode, curName) {
			res := m.Verify(curCode, clock.Unix(), nil)
			if res.Valid {
				status["has_update"] = true
				status["update_version_code"] = m.VersionCode
				status["update_version_name"] = m.VersionName
				status["released_at"] = m.ReleasedAt
				status["release_notes"] = m.ReleaseNotes
				status["valid_signer_count"] = res.ValidSignerCount
				status["signer_ids"] = res.SignerIDs

				art := m.FindArtifact(c.GetTargetPlatform())
				if art != nil {
					status["artifact_file_name"] = art.FileName
					status["artifact_size"] = art.Size
					status["artifact_sha256"] = art.SHA256
					status["artifact_sha3_512"] = art.SHA3_512
				}
			}
		}
	}

	return status
}

// DismissUpdate marks an update version as dismissed to prevent intrusive popups while keeping it in Settings.
func (c *NostrClient) DismissUpdate(versionCode int) {
	c.mu.Lock()
	if versionCode > c.DismissedUpdateVersion {
		c.DismissedUpdateVersion = versionCode
	}
	c.mu.Unlock()
	if c.Storage != nil && versionCode > 0 {
		_ = c.Storage.SaveSyncState(SyncFeedDismissedUpdate, int64(versionCode))
	}
	logger.Log("UPDATER", "Update version %d marked as dismissed", versionCode)
}

// GetDismissedUpdateVersion returns the highest dismissed version code, checking persistent storage if needed.
func (c *NostrClient) GetDismissedUpdateVersion() int {
	c.mu.RLock()
	d := c.DismissedUpdateVersion
	c.mu.RUnlock()
	if d > 0 {
		return d
	}
	if c.Storage != nil {
		stored := int(c.Storage.GetSyncState(SyncFeedDismissedUpdate))
		if stored > 0 {
			c.mu.Lock()
			if stored > c.DismissedUpdateVersion {
				c.DismissedUpdateVersion = stored
			}
			c.mu.Unlock()
			return stored
		}
	}
	return 0
}

// GetLatestUpdateManifest returns the latest verified update manifest thread-safely.
func (c *NostrClient) GetLatestUpdateManifest() *updater.UpdateManifest {
	if !models.IsSelfUpdaterEnabled() {
		return nil
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.LatestUpdateManifest
}

var githubFallbackGraceDelay = 6 * time.Second

// BuildUpdateDownloadOptions constructs DownloadOptions including prod-only deterministic
// GitHub Releases fallback mirror URLs and Tor-aware inactivity Stall Watchdog timeouts.
func (c *NostrClient) BuildUpdateDownloadOptions(manifest *updater.UpdateManifest, art *updater.ArtifactDescriptor) updater.DownloadOptions {
	opts := updater.DownloadOptions{
		IsTor: c != nil && c.isTorActiveForUpdater(),
	}
	if manifest != nil && art != nil {
		opts.ExtraMirrorURLs = updater.GitHubReleaseArtifactFallbackURLs(models.EffectiveBuildChannel(), manifest.VersionName, art)
	}
	return opts
}

func (c *NostrClient) updaterHTTPClient(timeout time.Duration) (*http.Client, error) {
	if c == nil {
		return nil, fmt.Errorf("nil client for updater HTTP request")
	}
	if c.TorMgr != nil {
		return c.TorMgr.GetUntrustedHTTPClient(timeout), nil
	}
	c.mu.RLock()
	st := c.Storage
	c.mu.RUnlock()
	if st == nil {
		return nil, fmt.Errorf("updater HTTP requires TorManager or initialized storage policy")
	}
	pol, pErr := st.GetProfileSecurityPolicy()
	if pErr != nil {
		return nil, fmt.Errorf("failed to read profile security policy for updater HTTP: %w", pErr)
	}
	if strings.EqualFold(pol.PrivacyMode, "secret") {
		return nil, fmt.Errorf("secret mode requires TorManager for update HTTP requests")
	}
	return (&tor.TorManager{}).GetUntrustedHTTPClient(timeout), nil
}

// CheckForUpdatesViaGitHubFallback fetches the signed voq-manifest-v<ver>.json asset from the
// latest GitHub Release (prod builds only), routing strictly through TorManager (fail-closed in
// secret mode), and verifies it via the standard 1-of-10 Ed25519 + ML-DSA-65 pipeline.
func (c *NostrClient) CheckForUpdatesViaGitHubFallback(ctx context.Context) (*updater.UpdateManifest, error) {
	return c.checkForUpdatesViaGitHubFallbackWithClient(ctx, nil)
}

func (c *NostrClient) checkForUpdatesViaGitHubFallbackWithClient(ctx context.Context, overrideClient *http.Client) (*updater.UpdateManifest, error) {
	if c == nil {
		return nil, fmt.Errorf("nil client")
	}
	if !models.IsSelfUpdaterEnabled() {
		return nil, fmt.Errorf("binary self-updater disabled in this build")
	}
	if models.IsTestChannel() {
		return nil, fmt.Errorf("github releases manifest fallback disabled in test channel")
	}

	httpClient := overrideClient
	if httpClient == nil {
		timeout := 25 * time.Second
		if c.isTorActiveForUpdater() || (c.TorMgr != nil && c.TorMgr.IsStrictTorOnly()) {
			timeout = 45 * time.Second
		}
		var err error
		httpClient, err = c.updaterHTTPClient(timeout)
		if err != nil {
			return nil, err
		}
	}

	rawJSON, parsed, err := updater.FetchLatestGitHubSignedManifest(ctx, httpClient, models.EffectiveBuildChannel())
	if err != nil {
		logger.Log("UPDATER", "GitHub Releases fallback manifest discovery failed: %v", err)
		return nil, err
	}

	c.handleUpdateManifestEvent(&models.Event{
		Kind:      updater.ManifestNostrKind,
		Content:   rawJSON,
		CreatedAt: parsed.ReleasedAt,
	})

	latest := c.GetLatestUpdateManifest()
	if latest != nil && latest.VersionCode >= parsed.VersionCode {
		logger.Log("UPDATER", "GitHub Releases fallback discovered verified update v%s (code %d)", latest.VersionName, latest.VersionCode)
		return latest, nil
	}
	c.mu.RLock()
	lastErr := c.LastUpdateError
	c.mu.RUnlock()
	if lastErr != "" {
		return nil, fmt.Errorf("%s", lastErr)
	}
	return nil, nil
}

func (c *NostrClient) scheduleGitHubManifestFallback(delay time.Duration, force bool) {
	if c == nil || !models.IsSelfUpdaterEnabled() || models.IsTestChannel() || c.TorMgr == nil {
		return
	}
	if !c.githubFallbackInFlight.CompareAndSwap(false, true) {
		return
	}
	go func() {
		defer c.githubFallbackInFlight.Store(false)
		if delay > 0 {
			timer := time.NewTimer(delay)
			defer timer.Stop()
			<-timer.C
		}
		if !c.IsRunning() {
			return
		}
		if !force && c.GetLatestUpdateManifest() != nil {
			return
		}
		c.mu.Lock()
		if !force && !c.lastGitHubFallbackCheck.IsZero() && time.Since(c.lastGitHubFallbackCheck) < 2*time.Minute {
			c.mu.Unlock()
			return
		}
		c.lastGitHubFallbackCheck = time.Now()
		c.mu.Unlock()

		timeout := 25 * time.Second
		if c.isTorActiveForUpdater() || (c.TorMgr != nil && c.TorMgr.IsStrictTorOnly()) {
			timeout = 45 * time.Second
		}
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()
		_, _ = c.CheckForUpdatesViaGitHubFallback(ctx)
	}()
}

// CheckForUpdates explicitly publishes a REQ filter for Kind 30099 to discover release manifests on connected relays,
// and falls back to GitHub Releases signed manifest discovery in prod builds if relays do not yield a newer manifest.
func (c *NostrClient) CheckForUpdates() {
	if models.IsTestChannel() {
		logger.Log("UPDATER", "Skipping CheckForUpdates relay query in test build channel")
		return
	}
	if !models.IsSelfUpdaterEnabled() {
		logger.Log("UPDATER", "Binary self-updater disabled; querying dynamic endpoints only")
	}
	if c.IsLowPowerMode() {
		c.ExitLowPowerMode()
	}
	// No `since`: Kind 30099 is replaceable (see SubscribeArea), so the relay
	// returns at most the current release event per publisher.
	dTags := []string{updater.ManifestDTag, updater.EndpointsDTag}
	if !models.IsSelfUpdaterEnabled() {
		dTags = []string{updater.EndpointsDTag}
	}
	filter := map[string]interface{}{
		"kinds": []int{updater.ManifestNostrKind},
		"#d":    dTags,
		"limit": 5,
	}

	c.mu.RLock()
	conns := make([]*RelayConnection, 0, len(c.RelayConns))
	for _, rc := range c.RelayConns {
		if rc != nil && rc.IsConnected() && !IsRelaySuspended(rc.URL) {
			conns = append(conns, rc)
		}
	}
	c.mu.RUnlock()

	subID := fmt.Sprintf("upd_chk_%d", time.Now().UnixNano()%1000000)
	for _, rc := range conns {
		_ = rc.sendRaw([]interface{}{"REQ", subID, filter})
	}

	if !models.IsSelfUpdaterEnabled() {
		return
	}

	delay := githubFallbackGraceDelay
	if len(conns) == 0 {
		delay = 500 * time.Millisecond
	}
	c.scheduleGitHubManifestFallback(delay, true)
}

func (c *NostrClient) activeConnectedRelays() []*RelayConnection {
	c.mu.RLock()
	defer c.mu.RUnlock()
	conns := make([]*RelayConnection, 0, len(c.RelayConns))
	for _, rc := range c.RelayConns {
		if rc != nil && rc.IsConnected() && !IsRelaySuspended(rc.URL) {
			conns = append(conns, rc)
		}
	}
	return conns
}

func (c *NostrClient) waitForConnectedRelays(ctx context.Context, maxWait time.Duration) []*RelayConnection {
	conns := c.activeConnectedRelays()
	if len(conns) > 0 || maxWait <= 0 {
		return conns
	}
	deadline := time.Now().Add(maxWait)
	ticker := time.NewTicker(300 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			conns = c.activeConnectedRelays()
			if len(conns) > 0 || time.Now().After(deadline) {
				return conns
			}
		}
	}
}

func (c *NostrClient) isTorActiveForUpdater() bool {
	return c != nil && c.TorMgr != nil && c.TorMgr.IsActive()
}

// FetchChunkBatchFromRelays prefetches a batch of chunks in a single Nostr REQ filter (`#d`) across connected relays.
func (c *NostrClient) FetchChunkBatchFromRelays(ctx context.Context, artifactSHA256 string, indices []int) error {
	if c == nil || len(indices) == 0 {
		return nil
	}

	var missingKeys []string
	var missingDTags []string
	c.updateChunksMu.RLock()
	for _, idx := range indices {
		key := fmt.Sprintf("%s:%d", artifactSHA256, idx)
		if _, ok := c.updateChunks[key]; !ok {
			missingKeys = append(missingKeys, key)
			missingDTags = append(missingDTags, key)
		}
	}
	c.updateChunksMu.RUnlock()

	if len(missingDTags) == 0 {
		return nil
	}

	waitConnect := 6 * time.Second
	batchTimeout := 15 * time.Second
	if c.isTorActiveForUpdater() {
		waitConnect = 15 * time.Second
		batchTimeout = 30 * time.Second
	}

	conns := c.waitForConnectedRelays(ctx, waitConnect)
	if len(conns) == 0 {
		return fmt.Errorf("no connected relays available for update chunk batch (%d chunks)", len(missingDTags))
	}

	filter := map[string]interface{}{
		"kinds": []int{updater.ChunkNostrKind},
		"#d":    missingDTags,
		"limit": len(missingDTags),
	}

	subID := fmt.Sprintf("upd_c_b_%d_%d", indices[0], time.Now().UnixNano()%1000000)
	for _, rc := range conns {
		_ = rc.sendRaw([]interface{}{"REQ", subID, filter})
	}
	defer func() {
		for _, rc := range conns {
			_ = rc.CloseSubDirect(subID)
		}
	}()

	deadline := time.Now().Add(batchTimeout)
	ticker := time.NewTicker(40 * time.Millisecond)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
			allFound := true
			c.updateChunksMu.RLock()
			for _, k := range missingKeys {
				if _, ok := c.updateChunks[k]; !ok {
					allFound = false
					break
				}
			}
			c.updateChunksMu.RUnlock()
			if allFound {
				return nil
			}
			if time.Now().After(deadline) {
				return fmt.Errorf("timeout waiting for chunk batch starting at %d", indices[0])
			}
		}
	}
}

// FetchChunkFromRelays retrieves a chunk by artifact SHA256 and index from cache or queries connected relays.
func (c *NostrClient) FetchChunkFromRelays(ctx context.Context, artifactSHA256 string, chunkIdx int) (*updater.ChunkPayload, error) {
	key := fmt.Sprintf("%s:%d", artifactSHA256, chunkIdx)

	// 1. Check local in-memory cache
	c.updateChunksMu.RLock()
	if cp, ok := c.updateChunks[key]; ok {
		c.updateChunksMu.RUnlock()
		return cp, nil
	}
	c.updateChunksMu.RUnlock()

	waitConnect := 6 * time.Second
	chunkTimeout := 10 * time.Second
	if c.isTorActiveForUpdater() {
		waitConnect = 15 * time.Second
		chunkTimeout = 20 * time.Second
	}

	// 2. Query connected relays (wait briefly for reconnect if temporarily 0)
	conns := c.waitForConnectedRelays(ctx, waitConnect)
	if len(conns) == 0 {
		return nil, fmt.Errorf("no connected relays available for chunk %d", chunkIdx)
	}

	filter := map[string]interface{}{
		"kinds": []int{updater.ChunkNostrKind},
		"#d":    []string{key},
		"limit": 1,
	}

	subID := fmt.Sprintf("upd_c_%d_%d", chunkIdx, time.Now().UnixNano()%100000)
	for _, rc := range conns {
		_ = rc.sendRaw([]interface{}{"REQ", subID, filter})
	}
	defer func() {
		for _, rc := range conns {
			_ = rc.CloseSubDirect(subID)
		}
	}()

	// Poll cache with timeout
	deadline := time.Now().Add(chunkTimeout)
	ticker := time.NewTicker(40 * time.Millisecond)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-ticker.C:
			c.updateChunksMu.RLock()
			if cp, ok := c.updateChunks[key]; ok {
				c.updateChunksMu.RUnlock()
				return cp, nil
			}
			c.updateChunksMu.RUnlock()

			if time.Now().After(deadline) {
				return nil, fmt.Errorf("timeout waiting for chunk %d from relays", chunkIdx)
			}
		}
	}
}

// NewRelayChunkFetcher returns a batched Nostr chunk fetcher callback compatible with updater.DownloadArtifactToFile.
func (c *NostrClient) NewRelayChunkFetcher(artifactSHA256 string, totalChunks int, batchSize int) func(chunkIdx int) (*updater.ChunkPayload, error) {
	if batchSize <= 0 {
		batchSize = 20
	}
	return func(chunkIdx int) (*updater.ChunkPayload, error) {
		key := fmt.Sprintf("%s:%d", artifactSHA256, chunkIdx)

		// Fast path: already prefetched in memory cache
		c.updateChunksMu.RLock()
		if cp, ok := c.updateChunks[key]; ok {
			c.updateChunksMu.RUnlock()
			return cp, nil
		}
		c.updateChunksMu.RUnlock()

		effectiveBatch := batchSize
		batchCtxTimeout := 18 * time.Second
		retryCtxTimeout := 12 * time.Second
		if c.isTorActiveForUpdater() {
			if effectiveBatch > 10 {
				effectiveBatch = 10
			}
			batchCtxTimeout = 35 * time.Second
			retryCtxTimeout = 25 * time.Second
		}

		// Prefetch a batch window starting at chunkIdx
		end := chunkIdx + effectiveBatch
		if totalChunks > 0 && end > totalChunks {
			end = totalChunks
		}
		if end <= chunkIdx {
			end = chunkIdx + 1
		}
		indices := make([]int, 0, end-chunkIdx)
		for i := chunkIdx; i < end; i++ {
			indices = append(indices, i)
		}

		batchCtx, batchCancel := context.WithTimeout(context.Background(), batchCtxTimeout)
		_ = c.FetchChunkBatchFromRelays(batchCtx, artifactSHA256, indices)
		batchCancel()

		c.updateChunksMu.RLock()
		if cp, ok := c.updateChunks[key]; ok {
			c.updateChunksMu.RUnlock()
			return cp, nil
		}
		c.updateChunksMu.RUnlock()

		// Fallback single-chunk retry if the target index was missed in the batch
		retryCtx, retryCancel := context.WithTimeout(context.Background(), retryCtxTimeout)
		defer retryCancel()
		return c.FetchChunkFromRelays(retryCtx, artifactSHA256, chunkIdx)
	}
}
