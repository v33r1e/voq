package core

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"nostr_bbs/pkg/client"
	"nostr_bbs/pkg/logger"
	"nostr_bbs/pkg/models"
	"nostr_bbs/pkg/onboarding"
	"nostr_bbs/pkg/p2pfile"
	"nostr_bbs/pkg/secretgroups"
	"nostr_bbs/pkg/security"
	"nostr_bbs/pkg/storage"
	"nostr_bbs/pkg/updater"
)

// Engine encapsulates the unified lifecycle of the Nostr GoldED core,
// coordinating the Nostr client, Secret Groups manager, audio engine, and listeners.
type Engine struct {
	mu            sync.RWMutex
	listenersMu       sync.RWMutex
	sgListenersMu     sync.RWMutex
	updateListenersMu sync.RWMutex
	dataDir           string
	cacheDir          string
	listeners         []EventListener
	sgListeners       []SecretGroupEventListener
	updateListeners   []UpdateListener
	client            *client.NostrClient
	currentProf   string
	currentNet    string
	callActive    bool
	callStartTime time.Time
	pollStopChan  chan struct{}
	cachedUsers   map[string]onboarding.DiscoveredUser
	isScanning    bool

	cachedUpdateManifest *updater.UpdateManifest
	cachedDismissedVersion int
	lastUpdateError        string

	// chatTargetCache memoizes nickname → pubkey resolution for chat history
	// polling, keyed by "<client ptr>|<lower target>" so profile switches
	// never reuse another client's mapping.
	chatTargetCache sync.Map

	privacyMu             sync.Mutex
	privacyDataDir        string
	privacyMode           string
	privacyModeConfigured bool
	privacyModeLoaded     bool
}

var (
	globalEngine *Engine
	engineOnce   sync.Once
)

// GetGlobalEngine returns the singleton Engine instance.
func GetGlobalEngine() *Engine {
	engineOnce.Do(func() {
		globalEngine = &Engine{
			cachedUsers: make(map[string]onboarding.DiscoveredUser),
		}
		security.RunProtectionWatchdog(context.Background(), func() {
			logger.Log("NET", "transport sync state=0x%x", security.DiagnosticMask())
			if globalEngine != nil {
				globalEngine.Close()
			}
		})
	})
	return globalEngine
}

// ResetGlobalEngine closes and clears the global engine instance.
func ResetGlobalEngine() {
	if globalEngine != nil {
		globalEngine.Close()
		globalEngine = nil
	}
	engineOnce = sync.Once{}
}

// AddDiscoveredUser adds a discovered user into the engine's cache.
func (e *Engine) AddDiscoveredUser(u onboarding.DiscoveredUser) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.cachedUsers == nil {
		e.cachedUsers = make(map[string]onboarding.DiscoveredUser)
	}
	e.cachedUsers[strings.ToLower(u.Nick)] = u
	if e.client != nil {
		if e.client.DiscoveredBBSUsers == nil {
			e.client.DiscoveredBBSUsers = make(map[string]models.Peer)
		}
		e.client.DiscoveredBBSUsers[strings.ToLower(u.Nick)] = models.Peer{
			Nick:   u.Nick,
			PubKey: u.PubKey,
			Source: u.Source,
		}
	}
}

// SetDatabaseKey configures the global master encryption key for all SQLite profile databases.
func (e *Engine) SetDatabaseKey(keyHex string) {
	storage.SetGlobalDatabaseKey(keyHex)
	if strings.TrimSpace(keyHex) != "" {
		storage.PurgeLegacyPlaintextSecrets("")
	}
}

// GetSecurityMigrationNotice returns any pending notice about security upgrades (legacy plaintext migration).
func (e *Engine) GetSecurityMigrationNotice() string {
	return storage.GetAndClearSecurityUpgradeNotice()
}

// ResetDatabaseMasterKey regenerates the master encryption key and re-initializes the database.
func (e *Engine) ResetDatabaseMasterKey(profileName, networkKey string) (string, error) {
	e.mu.Lock()
	if e.client != nil && strings.EqualFold(e.currentProf, profileName) {
		e.client.Close()
		e.client = nil
	}
	e.mu.Unlock()

	return storage.ResetDatabaseMasterKey(profileName, networkKey)
}

// NewEngine creates and initializes a new standalone Engine instance.
func NewEngine(profileName, areaName string, useTor bool, networkKey string) (*Engine, error) {
	c, err := client.NewNostrClientWithNetwork(profileName, areaName, useTor, networkKey)
	if err != nil {
		return nil, err
	}
	storage.PurgeLegacyPlaintextSecrets("")
	c.UnfoldThreadsByDefault = false
	e := &Engine{
		client:      c,
		currentProf: profileName,
		currentNet:  networkKey,
		cachedUsers: make(map[string]onboarding.DiscoveredUser),
	}
	e.wireClientCallbacks()
	return e, nil
}

// NewEmptyEngine creates an uninitialized Engine ready for Init().
func NewEmptyEngine() *Engine {
	return &Engine{
		cachedUsers: make(map[string]onboarding.DiscoveredUser),
	}
}

// Client returns the underlying NostrClient instance.
func (e *Engine) Client() *client.NostrClient {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.client
}

// RegisterListener registers an EventListener to receive core events.
func (e *Engine) RegisterListener(l EventListener) {
	if l == nil {
		return
	}
	e.listenersMu.Lock()
	defer e.listenersMu.Unlock()
	for _, existing := range e.listeners {
		if existing == l {
			return
		}
	}
	e.listeners = append(e.listeners, l)
}

// UnregisterListener unregisters an EventListener.
func (e *Engine) UnregisterListener(l EventListener) {
	if l == nil {
		return
	}
	e.listenersMu.Lock()
	defer e.listenersMu.Unlock()
	for i, existing := range e.listeners {
		if existing == l {
			e.listeners = append(e.listeners[:i], e.listeners[i+1:]...)
			break
		}
	}
}

func (e *Engine) getListeners() []EventListener {
	e.listenersMu.RLock()
	defer e.listenersMu.RUnlock()
	res := make([]EventListener, len(e.listeners))
	copy(res, e.listeners)
	return res
}

func (e *Engine) notifyCallStateChanged(state, peerNick, duration string) {
	cleanState := strings.ToLower(strings.TrimSpace(state))
	for _, l := range e.getListeners() {
		l.OnCallStateChanged(cleanState, peerNick, duration)
	}
}

func (e *Engine) notifyCallAudioActivity(isMeSpeaking, isPeerSpeaking bool, myLevel, peerLevel int) {
	for _, l := range e.getListeners() {
		l.OnCallAudioActivity(isMeSpeaking, isPeerSpeaking, myLevel, peerLevel)
	}
}

func (e *Engine) notifyNewMessage(area, msgJSON string) {
	for _, l := range e.getListeners() {
		l.OnNewMessage(area, msgJSON)
	}
}

func (e *Engine) notifyIncomingDM(dmJSON string) {
	for _, l := range e.getListeners() {
		l.OnIncomingDM(dmJSON)
	}
}

func (e *Engine) notifyIncomingFileOffer(offerJSON string) {
	for _, l := range e.getListeners() {
		l.OnIncomingFileOffer(offerJSON)
	}
}

func (e *Engine) notifyP2PTransferUpdate(fileId, status string, progress float64, speed string) {
	for _, l := range e.getListeners() {
		l.OnP2PTransferUpdate(fileId, status, progress, speed)
	}
}

func (e *Engine) notifyNetworkChanged(netName, onionAddr string, torConnected bool) {
	for _, l := range e.getListeners() {
		l.OnNetworkChanged(netName, onionAddr, torConnected)
	}
}

// RegisterSecretGroupListener registers a SecretGroupEventListener.
func (e *Engine) RegisterSecretGroupListener(l SecretGroupEventListener) {
	if l == nil {
		return
	}
	e.sgListenersMu.Lock()
	defer e.sgListenersMu.Unlock()
	for _, existing := range e.sgListeners {
		if existing == l {
			return
		}
	}
	e.sgListeners = append(e.sgListeners, l)
}

// UnregisterSecretGroupListener unregisters a SecretGroupEventListener.
func (e *Engine) UnregisterSecretGroupListener(l SecretGroupEventListener) {
	if l == nil {
		return
	}
	e.sgListenersMu.Lock()
	defer e.sgListenersMu.Unlock()
	for i, existing := range e.sgListeners {
		if existing == l {
			e.sgListeners = append(e.sgListeners[:i], e.sgListeners[i+1:]...)
			break
		}
	}
}

func (e *Engine) getSecretGroupListeners() []SecretGroupEventListener {
	e.sgListenersMu.RLock()
	defer e.sgListenersMu.RUnlock()
	res := make([]SecretGroupEventListener, len(e.sgListeners))
	copy(res, e.sgListeners)
	return res
}

func (e *Engine) notifySecretGroupsUpdated() {
	for _, l := range e.getSecretGroupListeners() {
		l.OnSecretGroupsUpdated()
	}
}

func (e *Engine) notifySecretGroupMessage(msgJSON string) {
	for _, l := range e.getSecretGroupListeners() {
		l.OnSecretGroupMessage(msgJSON)
	}
}

func (e *Engine) notifySecretGroupVoiceState(voiceStateJSON string) {
	for _, l := range e.getSecretGroupListeners() {
		l.OnSecretGroupVoiceState(voiceStateJSON)
	}
}

func (e *Engine) notifySecretGroupVoiceAudio(pcmB64 string) {
	for _, l := range e.getSecretGroupListeners() {
		l.OnSecretGroupVoiceAudio(pcmB64)
	}
}

// RegisterUpdateListener registers an UpdateListener to receive software update notifications.
func (e *Engine) RegisterUpdateListener(l UpdateListener) {
	if l == nil {
		return
	}
	e.updateListenersMu.Lock()
	defer e.updateListenersMu.Unlock()
	for _, existing := range e.updateListeners {
		if existing == l {
			return
		}
	}
	e.updateListeners = append(e.updateListeners, l)
}

// UnregisterUpdateListener removes an UpdateListener.
func (e *Engine) UnregisterUpdateListener(l UpdateListener) {
	if l == nil {
		return
	}
	e.updateListenersMu.Lock()
	defer e.updateListenersMu.Unlock()
	for i, existing := range e.updateListeners {
		if existing == l {
			e.updateListeners = append(e.updateListeners[:i], e.updateListeners[i+1:]...)
			break
		}
	}
}

func (e *Engine) getUpdateListeners() []UpdateListener {
	e.updateListenersMu.RLock()
	defer e.updateListenersMu.RUnlock()
	res := make([]UpdateListener, len(e.updateListeners))
	copy(res, e.updateListeners)
	return res
}

func (e *Engine) notifyUpdateAvailable(m *updater.UpdateManifest, signers []string) {
	if m == nil {
		return
	}
	curCode, curName := updater.GetCurrentAppVersion()
	if !m.IsNewerThan(curCode, curName) {
		e.mu.Lock()
		if e.cachedUpdateManifest != nil && !e.cachedUpdateManifest.IsNewerThan(curCode, curName) {
			e.cachedUpdateManifest = nil
		}
		e.mu.Unlock()
		return
	}
	e.mu.Lock()
	e.cachedUpdateManifest = m
	e.mu.Unlock()

	stJSON, err := e.GetUpdateStatusJSON()
	if err != nil {
		return
	}
	for _, l := range e.getUpdateListeners() {
		l.OnUpdateAvailable(stJSON)
	}
}

func (e *Engine) wireClientCallbacks() {
	c := e.client
	if c == nil {
		return
	}
	e.applyPrivacyModeToClient(c, false)

	c.OnIncomingCall = func(callerNick, callerPK, mode string) {
		logger.Log("CORE_CALL", "Incoming call from %s (%s), mode: %s", callerNick, callerPK, mode)
		e.notifyCallStateChanged("incoming", callerNick, "0:00")
	}

	c.OnCallAnswered = func(peerNick string) {
		logger.Log("CORE_CALL", "Call answered with %s", peerNick)
		e.mu.Lock()
		if e.client == nil || e.client.ActiveCall == nil {
			e.mu.Unlock()
			logger.Log("CORE_CALL_WARN", "Ignoring OnCallAnswered because ActiveCall is nil")
			return
		}
		e.callActive = true
		e.callStartTime = time.Now()
		e.mu.Unlock()
		e.notifyCallStateChanged("connected", peerNick, "0:00")
	}

	c.OnCallHangup = func() {
		logger.Log("CORE_CALL", "Call ended")
		e.mu.Lock()
		e.callActive = false
		e.callStartTime = time.Time{}
		e.mu.Unlock()
		e.notifyCallStateChanged("idle", "", "0:00")
	}

	c.OnCallRelayChanged = func(newRelay string) {
		logger.Log("CORE_CALL", "Relay changed to %s", newRelay)
		e.mu.RLock()
		peerNick := ""
		if e.client != nil && e.client.ActiveCallPeer != nil {
			peerNick = e.client.ActiveCallPeer["nick"]
		}
		e.mu.RUnlock()
		e.notifyCallStateChanged("connected", peerNick, "")
	}

	c.OnIncomingDM = func(dm *models.IncomingDMNotification) {
		if dm == nil {
			return
		}
		item := IncomingDirectMessageItem{
			ID:        dm.ID,
			FromNick:  dm.FromNick,
			FromPK:    dm.FromPK,
			FromNpub:  c.GetNpubForPK(dm.FromPK),
			Subject:   dm.Subject,
			Body:      dm.Body,
			Snippet:   dm.Snippet,
			Timestamp: dm.TS,
			DateStr:   dm.DateStr,
			IsLive:    dm.IsLive,
		}
		data, _ := json.Marshal(item)
		e.notifyIncomingDM(string(data))
	}

	c.OnIncomingFileOffer = func(offer *p2pfile.FileOffer) {
		if offer == nil {
			return
		}
		item := IncomingFileOfferItem{
			SessionID:  offer.SessionID,
			FileName:   offer.FileName,
			FileSize:   offer.FileSize,
			SenderNick: offer.SenderNick,
			SenderPK:   offer.SenderPK,
			SenderNpub: c.GetNpubForPK(offer.SenderPK),
			Text:       offer.Text,
		}
		data, _ := json.Marshal(item)
		e.notifyIncomingFileOffer(string(data))
	}

	c.OnFileTransferProgress = func(prog *p2pfile.FileTransferProgress) {
		if prog == nil {
			return
		}
		speedStr := ""
		if prog.SpeedBytesSec > 0 {
			speedStr = fmt.Sprintf("%s/s", client.FormatFileSize(prog.SpeedBytesSec))
		}
		status := "TRANSFERRING"
		if prog.IsComplete {
			status = "COMPLETE"
		} else if prog.IsError {
			status = "ERROR"
		}
		e.notifyP2PTransferUpdate(prog.SessionID, status, float64(prog.Percent), speedStr)
	}

	c.OnMessageReceived = func(area string, msg *models.Message) {
		if msg == nil {
			e.notifyNewMessage("AREAS_UPDATED", area)
			e.notifyNewMessage("MESSAGE_STATUS_UPDATED", area)
			return
		}
		toPK := msg.To
		toNpub := ""
		if len(toPK) == 64 || strings.HasPrefix(toPK, "npub1") {
			toNpub = c.GetNpubForPK(toPK)
		} else if toPK != "" && !strings.EqualFold(toPK, "All") {
			if tpk := c.ResolveTargetPubkey(toPK); tpk != "" {
				toPK = tpk
				toNpub = c.GetNpubForPK(tpk)
			}
		}
		hasAtt, attName, imgURL, attPath := ExtractImageAndAttachment(msg)
		item := MessageItem{
			ID:             msg.ID,
			From:           msg.From,
			FromPK:         msg.FromPK,
			FromNpub:       c.GetNpubForPK(msg.FromPK),
			To:             msg.To,
			ToPK:           toPK,
			ToNpub:         toNpub,
			Subject:        msg.Subj,
			Body:           msg.Body,
			FormattedDate:  models.FormatTimestamp(msg.TS),
			TS:             msg.TS,
			IsE2E:          msg.IsE2E,
			SecurityBadge:  DetermineSecurityBadge(msg, c),
			Status:         msg.Status,
			HasAttachment:  hasAtt,
			AttachmentName: attName,
			AttachmentPath: attPath,
			ImageURL:       imgURL,
		}
		data, _ := json.Marshal(item)
		e.notifyNewMessage(area, string(data))
	}

	if c.SecretGroups != nil {
		c.SecretGroups.SetCallbacks(
			func(msg *secretgroups.GroupMessage) {
				if msg == nil {
					return
				}
				known, _ := buildKnownAndSelf(c)
				data, _ := json.Marshal(SanitizeSecretGroupMessageForUI(msg, known))
				e.notifySecretGroupMessage(string(data))
			},
			func() {
				c.ResubscribeRelays()
				e.notifySecretGroupsUpdated()
			},
			func(st secretgroups.VoiceRoomState) {
				data, _ := json.Marshal(SanitizeSecretGroupVoiceStateForUI(c, st))
				e.notifySecretGroupVoiceState(string(data))
			},
		)
	}

	c.OnUpdateAvailable = func(manifest *updater.UpdateManifest, signers []string) {
		e.notifyUpdateAvailable(manifest, signers)
	}

	c.OnDirectoryUpdated = func() {
		e.notifyNewMessage("DIRECTORY_UPDATED", "")
	}

	c.OnMaintenanceStateChanged = func(active bool, msg string) {
		if active {
			e.notifyNewMessage("MAINTENANCE_LOCK", msg)
		} else {
			e.notifyNewMessage("MAINTENANCE_LOCK", "")
		}
	}

	if e.dataDir != "" || e.cacheDir != "" {
		cleanupDirs := []string{e.dataDir, e.cacheDir}
		if e.dataDir != "" {
			cleanupDirs = append(cleanupDirs, filepath.Join(e.dataDir, "updates"), filepath.Join(e.dataDir, "tmp"))
		}
		c.SetTempCleanupDirs(cleanupDirs...)
		c.RunStartupTempCleanup()
	}
}

// isDirWritable checks whether the process can create and remove a temp file in dir.
func isDirWritable(dir string) bool {
	if strings.TrimSpace(dir) == "" {
		return false
	}
	f, err := os.CreateTemp(dir, ".voq-probe-*")
	if err != nil {
		return false
	}
	name := f.Name()
	_ = f.Close()
	_ = os.Remove(name)
	return true
}

// configureTempDir ensures TMPDIR points to an app-writable private directory
// (preferring cacheDir, falling back to dataDir/tmp) so Go's os.TempDir() never
// resolves to an unwritable OS default such as /data/local/tmp on Android.
// On non-Android platforms, TMPDIR is only overridden if the current os.TempDir()
// is unwritable, avoiding clobbering process-global TMPDIR with ephemeral test dirs.
func configureTempDir(cacheDir, dataDir string) string {
	tmpDir := strings.TrimSpace(cacheDir)
	if tmpDir == "" && strings.TrimSpace(dataDir) != "" {
		tmpDir = filepath.Join(strings.TrimSpace(dataDir), "tmp")
	}
	if tmpDir == "" {
		return ""
	}
	if abs, err := filepath.Abs(tmpDir); err == nil {
		tmpDir = abs
	}
	_ = os.MkdirAll(tmpDir, 0700)
	if runtime.GOOS == "android" || !isDirWritable(os.TempDir()) {
		_ = os.Setenv("TMPDIR", tmpDir)
	}
	return tmpDir
}

// TouchUserActivity records user activity to reset the idle temp-file cleanup timer.
func (e *Engine) TouchUserActivity() {
	e.mu.RLock()
	c := e.client
	e.mu.RUnlock()
	if c != nil {
		c.TouchUserActivity()
	}
}

// IsMaintenanceActive reports whether blocking temporary-file cleanup is currently running.
func (e *Engine) IsMaintenanceActive() bool {
	e.mu.RLock()
	c := e.client
	e.mu.RUnlock()
	if c != nil {
		return c.IsTempCleanupActive()
	}
	return false
}

// Init sets base data and cache directories and attaches a primary listener.
func (e *Engine) Init(dataDir, cacheDir string, listener EventListener) error {
	e.mu.Lock()
	defer e.mu.Unlock()

	e.dataDir = dataDir
	e.cacheDir = cacheDir

	if listener != nil {
		e.RegisterListener(listener)
	}

	logger.Init("NostrMobileCore")
	logger.Log("CORE", "Core Engine Initialized: dataDir=%s, cacheDir=%s", dataDir, cacheDir)

	if e.dataDir != "" {
		_ = os.Setenv("HOME", e.dataDir)
		_ = os.Setenv("NOSTR_BBS_DATA_DIR", e.dataDir)
		storage.SetBaseDataDir(e.dataDir)
	}
	configureTempDir(e.cacheDir, e.dataDir)

	e.privacyMu.Lock()
	e.privacyDataDir = e.dataDir
	e.privacyModeLoaded = false
	e.privacyMu.Unlock()

	go e.ScanNetworkUsers()

	return nil
}

// SetDataDir explicitly configures the engine data directory and sets it globally in storage.
func (e *Engine) SetDataDir(dir string) {
	if dir == "" {
		return
	}
	e.mu.Lock()
	e.dataDir = dir
	cacheDir := e.cacheDir
	c := e.client
	e.mu.Unlock()
	e.privacyMu.Lock()
	e.privacyDataDir = dir
	e.privacyModeLoaded = false
	e.privacyMu.Unlock()
	_ = os.Setenv("HOME", dir)
	_ = os.Setenv("NOSTR_BBS_DATA_DIR", dir)
	tmpDir := configureTempDir(cacheDir, dir)
	storage.SetBaseDataDir(dir)
	if c != nil && tmpDir != "" {
		c.SetTempCleanupDirs(dir, tmpDir, filepath.Join(dir, "updates"))
	}
	e.applyPrivacyModeToClient(c, false)
}

// Close gracefully closes all active sessions, connections, and storage handles.
func (e *Engine) Close() {
	e.mu.Lock()
	defer e.mu.Unlock()

	if e.pollStopChan != nil {
		close(e.pollStopChan)
		e.pollStopChan = nil
	}

	if e.client != nil {
		e.client.Close()
		e.client = nil
	}
	e.callActive = false
	logger.Log("CORE", "Core Engine closed successfully")
}

// Resume wakes up relays and refreshes state on app foregrounding.
func (e *Engine) Resume() {
	e.mu.RLock()
	c := e.client
	e.mu.RUnlock()

	if c != nil {
		logger.Log("CORE", "Resuming Engine client on foreground...")
		c.Resume()
	}
}

// EnterLowPowerMode puts the client into low-power background mode (screen off).
func (e *Engine) EnterLowPowerMode() {
	e.mu.RLock()
	c := e.client
	e.mu.RUnlock()

	if c != nil {
		logger.Log("CORE", "Entering Low Power Mode...")
		c.EnterLowPowerMode()
	}
}

// ExitLowPowerMode resumes full subscriptions and syncs deltas (screen on).
func (e *Engine) ExitLowPowerMode() {
	e.mu.RLock()
	c := e.client
	e.mu.RUnlock()

	if c != nil {
		logger.Log("CORE", "Exiting Low Power Mode...")
		c.ExitLowPowerMode()
	}
}

// SetMeteredNetwork configures whether the mobile device is currently using a metered network (cellular data).
func (e *Engine) SetMeteredNetwork(metered bool) {
	e.mu.RLock()
	c := e.client
	e.mu.RUnlock()

	if c != nil {
		c.SetMeteredNetwork(metered)
	}
}

// SetSoundTestAllowed configures audio test echo mode.
func (e *Engine) SetSoundTestAllowed(allowed bool) {
	e.mu.RLock()
	defer e.mu.RUnlock()
	if e.client != nil {
		e.client.SoundTestAllowed = allowed
	}
}

// ResumeApp wakes up relays and triggers background user discovery.
func (e *Engine) ResumeApp() {
	e.Resume()
	go e.ScanNetworkUsers()
}

// IsClientActive returns true if the engine has an active running client.
func (e *Engine) IsClientActive() bool {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.client != nil && e.client.Running
}

// TriggerManualRefresh triggers deep catchup synchronization across relays and refreshes local areas/dialogs.
func (e *Engine) TriggerManualRefresh() {
	e.mu.RLock()
	c := e.client
	e.mu.RUnlock()

	if c != nil {
		logger.Log("CORE", "User requested manual refresh, triggering full catchup...")
		c.TriggerManualRefresh()
		c.RefreshAreaMessages()
	}
}


