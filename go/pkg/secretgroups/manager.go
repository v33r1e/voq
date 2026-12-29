package secretgroups

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"nostr_bbs/pkg/clock"
	"nostr_bbs/pkg/crypto"
	"nostr_bbs/pkg/crypto/padding"
	"nostr_bbs/pkg/logger"
	"nostr_bbs/pkg/media"
	"nostr_bbs/pkg/models"
	"nostr_bbs/pkg/storage"
	"nostr_bbs/pkg/voice"
)

// Default periodic epoch rekey and grace-window thresholds for secret group PCS.
const (
	DefaultEpochMaxAge           = 24 * time.Hour
	DefaultEpochMaxMessages      = 100
	DefaultGraceWindow           = 48 * time.Hour
	DefaultFallbackGraceAge      = 1 * time.Hour
	DefaultFallbackGraceMessages = 10
	MaxSkippedKeysPerSender      = 256
	MaxTotalSkippedKeys          = 1024
)

// Manager coordinates zero-knowledge secret groups across text, files, and voice.
type Manager struct {
	mu              sync.RWMutex
	profileDir      string
	profileName     string
	storagePath     string
	leftStoragePath string
	privKeyHex      string
	pubKeyHex       string
	nickname        string
	groups          map[string]*SecretGroup
	leftGroups      map[string]int64
	seenMsgIDs      map[string]bool

	// Periodic PCS rekey configuration
	epochMaxAge           time.Duration
	epochMaxMessages      int
	graceWindow           time.Duration
	fallbackGraceAge      time.Duration
	fallbackGraceMessages int
	nowFn                 func() time.Time
	clockSyncedFn         func() bool

	// Encrypted profile storage (secret groups live in nostr_<profile>.db)
	dbMu   sync.Mutex
	db     *storage.SQLiteDB
	saveMu sync.Mutex
	activeVoice      *GroupVoiceSession
	publishEventFn   func(event *models.Event) error
	sendVoiceAudioFn func(ev *models.Event, primary, backup, dual string)
	selectRelaysFn   func() (primary, backup string)
	onMessageFn      func(msg *GroupMessage)
	onGroupUpdateFn  func()
	onVoiceStateFn   func(state VoiceRoomState)
	onInviteJoinedFn func(groupID, groupTitle, inviterPK, inviterNick string, inviteTS int64)

	disableAudioHardware bool
	forceAudioHardware   bool

	subscribeVoiceRoomFn   func(topic, primary, backup string)
	unsubscribeVoiceRoomFn func(topic string)
	getRelayLatenciesFn    func() map[string]int
	isRelayConnectedFn     func(relayURL string) bool
	resolveNickFn          func(pubkey string) string
	resolvePubKeyFn        func(target string) string
	preferredScramblerMode string
	peerPQKeyFn            func(pubkey string) []byte
	peerPQ2KeyFn           func(pubkey string) (string, []byte)
	isTorActiveFn          func() bool
	uploadMediaFn          func(ctx context.Context, sessionID, filePath, fileName string, fileSize int64, onProgress func(uploaded, total int64)) (string, error)
	downloadMediaFn        func(ctx context.Context, mediaURL, senderPK string) (savedPath string, verifiedOriginalSHA string, err error)

	roomRoutes   map[string]*VoiceRoomRoutePayload

	// File streaming buffers: streamID -> chunkIndex -> data
	streamMu     sync.Mutex
	streamChunks map[string]map[int][]byte
	streamMetas  map[string]*FileAttachmentNotice
}

// SetMediaTransport configures the unified streaming E2E media upload/download callbacks
// (Blossom with Stall Watchdog, Multi-Block v=3, Sub-12KB Range fallback, and Kind 30101 fallback).
func (m *Manager) SetMediaTransport(
	uploadFn func(ctx context.Context, sessionID, filePath, fileName string, fileSize int64, onProgress func(uploaded, total int64)) (string, error),
	downloadFn func(ctx context.Context, mediaURL, senderPK string) (savedPath string, verifiedOriginalSHA string, err error),
) {
	m.mu.Lock()
	m.uploadMediaFn = uploadFn
	m.downloadMediaFn = downloadFn
	m.mu.Unlock()
}

// SetPeerPQKeyGetter configures a callback to retrieve peer ML-KEM-768 post-quantum public keys.
func (m *Manager) SetPeerPQKeyGetter(fn func(pubkey string) []byte) {
	m.mu.Lock()
	m.peerPQKeyFn = fn
	m.mu.Unlock()
}

// SetPeerPQ2KeyGetter configures a callback to retrieve peer secondary PQ (HQC-128) algorithm and public key.
func (m *Manager) SetPeerPQ2KeyGetter(fn func(pubkey string) (string, []byte)) {
	m.mu.Lock()
	m.peerPQ2KeyFn = fn
	m.mu.Unlock()
}

// SetTorActiveResolver configures a callback to determine if the local client is routing over Tor.
func (m *Manager) SetTorActiveResolver(fn func() bool) {
	m.mu.Lock()
	m.isTorActiveFn = fn
	m.mu.Unlock()
}

// SetNickResolver configures a callback to resolve public keys to user nicknames.
func (m *Manager) SetNickResolver(fn func(pubkey string) string) {
	m.mu.Lock()
	m.resolveNickFn = fn
	m.mu.Unlock()
}

// SetOnInviteJoined configures a callback invoked whenever the user newly joins a secret group via an incoming invite.
func (m *Manager) SetOnInviteJoined(fn func(groupID, groupTitle, inviterPK, inviterNick string, inviteTS int64)) {
	m.mu.Lock()
	m.onInviteJoinedFn = fn
	m.mu.Unlock()
}

// SetPubKeyResolver configures a callback to resolve nicknames to public keys.
func (m *Manager) SetPubKeyResolver(fn func(target string) string) {
	m.mu.Lock()
	m.resolvePubKeyFn = fn
	m.mu.Unlock()
}

// SetNickname updates the local user nickname.
func (m *Manager) SetNickname(nick string) {
	m.mu.Lock()
	if nick != "" {
		m.nickname = nick
		if m.activeVoice != nil {
			m.activeVoice.mu.Lock()
			m.activeVoice.Nick = nick
			m.activeVoice.mu.Unlock()
		}
	}
	m.mu.Unlock()
}

// SetVoiceRelayTransport configures the dedicated 2-relay audio sender and route selector.
func (m *Manager) SetVoiceRelayTransport(sendFn func(ev *models.Event, primary, backup, dual string), selectRelaysFn func() (primary, backup string)) {
	m.mu.Lock()
	m.sendVoiceAudioFn = sendFn
	m.selectRelaysFn = selectRelaysFn
	m.mu.Unlock()
}

// SetVoiceRoomRelayManager configures the relay subscription, latency monitoring, and connection check handlers.
func (m *Manager) SetVoiceRoomRelayManager(
	subFn func(topic, primary, backup string),
	unsubFn func(topic string),
	latenciesFn func() map[string]int,
	isConnFn func(relayURL string) bool,
) {
	m.mu.Lock()
	m.subscribeVoiceRoomFn = subFn
	m.unsubscribeVoiceRoomFn = unsubFn
	m.getRelayLatenciesFn = latenciesFn
	m.isRelayConnectedFn = isConnFn
	m.mu.Unlock()
}


// SetAudioHardwareEnabled enables or disables physical soundcard hardware capture/playback.
// In automated tests (flag.Lookup("test.v") != nil), hardware audio is disabled by default
// to prevent OS audio threads from competing with test packet ingestion and playback verification.
func (m *Manager) SetAudioHardwareEnabled(enabled bool) {
	m.mu.Lock()
	m.disableAudioHardware = !enabled
	m.forceAudioHardware = enabled
	m.mu.Unlock()
	if !enabled {
		m.StopDesktopVoiceHardware()
	}
}

// IsAudioHardwareEnabled returns whether physical soundcard audio hardware is active.
func (m *Manager) IsAudioHardwareEnabled() bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.forceAudioHardware {
		return true
	}
	if m.disableAudioHardware || flag.Lookup("test.v") != nil {
		return false
	}
	return true
}

// NewManager initializes a new Secret Groups Manager for the given user profile.
func NewManager(profileDir, profileName, privKeyHex, pubKeyHex, nickname string, publishFn func(event *models.Event) error) *Manager {
	storagePath := filepath.Join(profileDir, fmt.Sprintf("secret_groups_%s.json", profileName))
	leftStoragePath := filepath.Join(profileDir, fmt.Sprintf("left_secret_groups_%s.json", profileName))
	m := &Manager{
		profileDir:       profileDir,
		profileName:      profileName,
		storagePath:      storagePath,
		leftStoragePath:  leftStoragePath,
		privKeyHex:       privKeyHex,
		pubKeyHex:        pubKeyHex,
		nickname:         nickname,
		groups:           make(map[string]*SecretGroup),
		leftGroups:       make(map[string]int64),
		seenMsgIDs:       make(map[string]bool),
		epochMaxAge:           DefaultEpochMaxAge,
		epochMaxMessages:      DefaultEpochMaxMessages,
		graceWindow:           DefaultGraceWindow,
		fallbackGraceAge:      DefaultFallbackGraceAge,
		fallbackGraceMessages: DefaultFallbackGraceMessages,
		nowFn:                 nil,
		publishEventFn:        publishFn,
		roomRoutes:            make(map[string]*VoiceRoomRoutePayload),
		streamChunks:          make(map[string]map[int][]byte),
		streamMetas:           make(map[string]*FileAttachmentNotice),
	}
	m.Load()
	return m
}

func (m *Manager) nowTime() time.Time {
	if m != nil && m.nowFn != nil {
		return m.nowFn()
	}
	return clock.Now()
}

func (m *Manager) isClockSyncedForTTL() bool {
	if m != nil && m.clockSyncedFn != nil {
		return m.clockSyncedFn()
	}
	if m != nil && m.nowFn != nil {
		return true
	}
	return clock.IsSynced() && !clock.RecentlyJumpedForward()
}

// SetPeriodicRekeyConfig configures the automatic epoch rotation thresholds and grace window.
// Zero or negative values leave the corresponding threshold unchanged (except graceWindow=0 which disables grace retention).
func (m *Manager) SetPeriodicRekeyConfig(maxAge time.Duration, maxMessages int, graceWindow time.Duration) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if maxAge > 0 {
		m.epochMaxAge = maxAge
	}
	if maxMessages > 0 {
		m.epochMaxMessages = maxMessages
	}
	if graceWindow >= 0 {
		m.graceWindow = graceWindow
	}
}

// GetPeriodicRekeyConfig returns the active epoch max age, message threshold, and grace window.
func (m *Manager) GetPeriodicRekeyConfig() (maxAge time.Duration, maxMessages int, graceWindow time.Duration) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.epochMaxAge, m.epochMaxMessages, m.graceWindow
}

// SetCallbacks configures event handlers for UI notifications.
func (m *Manager) SetCallbacks(onMsg func(*GroupMessage), onUpdate func(), onVoice func(VoiceRoomState)) {
	m.mu.Lock()
	m.onMessageFn = onMsg
	m.onGroupUpdateFn = onUpdate
	m.onVoiceStateFn = onVoice
	m.mu.Unlock()
}

// Load reads saved secret groups and left group tombstones from the user's profile storage.
func (m *Manager) Load() {
	m.mu.Lock()
	defer m.mu.Unlock()

	m.loadGroupsLocked()
	m.loadLeftGroupsLocked()
}

// profileDB returns the profile's encrypted SQLite database, (re)opening it if
// necessary. The handle is ref-counted by the storage package and kept for the
// lifetime of the binding so that key derivation is not repeated on each save.
func (m *Manager) profileDB() *storage.SQLiteDB {
	m.dbMu.Lock()
	defer m.dbMu.Unlock()
	if m.db != nil && m.db.IsOpen() {
		return m.db
	}
	if m.profileDir == "" {
		return nil
	}
	dbPath := storage.ResolveProfileDBPath(m.profileDir, m.profileName)
	sdb, err := storage.OpenSQLiteDB(dbPath)
	if err != nil || sdb == nil {
		return nil
	}
	m.db = sdb
	return sdb
}

// releaseDB drops the manager's reference to the current profile database.
func (m *Manager) releaseDB() {
	m.dbMu.Lock()
	defer m.dbMu.Unlock()
	if m.db != nil {
		_ = m.db.Close()
		m.db = nil
	}
}

// legacyAltPaths lists legacy plaintext locations searched as a one-time fallback.
func (m *Manager) legacyAltPaths(pattern string) []string {
	pNames := []string{m.profileName, strings.ToLower(m.profileName), strings.ReplaceAll(strings.ToLower(m.profileName), " ", "_")}
	var altPaths []string
	for _, pn := range pNames {
		altPaths = append(altPaths,
			filepath.Join(m.profileDir, "..", models.BBS_NETWORK_TAG, fmt.Sprintf(pattern, pn)),
			filepath.Join(m.profileDir, "..", "..", fmt.Sprintf(pattern, pn)),
			filepath.Join(m.profileDir, "..", "..", "networks", models.BBS_NETWORK_TAG, fmt.Sprintf(pattern, pn)),
		)
	}
	return altPaths
}

// isLegacyRootPath reports whether p lives in the pre-network legacy root
// (two levels above a network dir) — such copies may be deleted after import
// into the default network, since nothing else owns them.
func (m *Manager) isLegacyRootPath(p string) bool {
	if filepath.Base(filepath.Clean(m.profileDir)) != models.BBS_NETWORK_TAG {
		return false
	}
	root := filepath.Clean(filepath.Join(m.profileDir, "..", ".."))
	return filepath.Clean(filepath.Dir(p)) == root
}

func (m *Manager) adoptGroupLocked(g *SecretGroup) bool {
	if g == nil || g.ID == "" || g.MasterSecretHex == "" {
		return false
	}
	if g.Members == nil {
		g.Members = make(map[string]*GroupMember)
	}
	if g.Messages == nil {
		g.Messages = make([]*GroupMessage, 0)
	}
	for _, msg := range g.Messages {
		if msg != nil && msg.ID != "" {
			m.seenMsgIDs[msg.ID] = true
			if msg.Timestamp > g.LastMessageTS {
				g.LastMessageTS = msg.Timestamp
			}
		}
	}
	if g.LastMessageTS == 0 {
		g.LastMessageTS = g.CreatedAt
	}
	m.groups[g.ID] = g
	return true
}

func (m *Manager) loadGroupsLocked() {
	sdb := m.profileDB()

	// 1. Encrypted SQLite is the source of truth.
	if sdb != nil {
		if rows, err := sdb.LoadSecretGroupsJSON(m.profileName); err == nil {
			for _, gj := range rows {
				g := &SecretGroup{}
				if json.Unmarshal([]byte(gj), g) == nil {
					m.adoptGroupLocked(g)
				}
			}
		}
	}

	// 2. One-way migration of legacy plaintext JSON (storagePath + legacyAltPaths).
	candidates := append([]string{m.storagePath}, m.legacyAltPaths("secret_groups_%s.json")...)
	var legacyFiles []string
	imported := false
	for _, path := range candidates {
		if path == "" {
			continue
		}
		data, err := os.ReadFile(path)
		if err != nil || len(data) == 0 {
			continue
		}
		if path == m.storagePath || m.isLegacyRootPath(path) {
			legacyFiles = append(legacyFiles, path)
		}
		var saved []*SecretGroup
		if json.Unmarshal(data, &saved) != nil {
			continue
		}
		for _, g := range saved {
			if g == nil || g.ID == "" {
				continue
			}
			if _, exists := m.groups[g.ID]; exists {
				continue // DB copy wins
			}
			if m.adoptGroupLocked(g) {
				imported = true
			}
		}
	}
	if len(legacyFiles) == 0 {
		return
	}
	if sdb == nil {
		// Cannot reach encrypted storage: keep legacy files untouched.
		return
	}
	if imported {
		if err := sdb.SaveSecretGroupsJSON(m.profileName, m.marshalGroupsLocked()); err != nil {
			return
		}
	}
	for _, f := range legacyFiles {
		storage.ZeroizeAndRemoveFile(f)
	}
}

func (m *Manager) loadLeftGroupsLocked() {
	if m.leftGroups == nil {
		m.leftGroups = make(map[string]int64)
	}
	sdb := m.profileDB()
	if sdb != nil {
		if lm, err := sdb.LoadLeftSecretGroups(m.profileName); err == nil {
			for gid, at := range lm {
				m.leftGroups[gid] = at
			}
		}
	}

	candidates := append([]string{m.leftStoragePath}, m.legacyAltPaths("left_secret_groups_%s.json")...)
	var legacyFiles []string
	imported := false
	for _, path := range candidates {
		if path == "" {
			continue
		}
		data, err := os.ReadFile(path)
		if err != nil || len(data) == 0 {
			continue
		}
		if path == m.leftStoragePath || m.isLegacyRootPath(path) {
			legacyFiles = append(legacyFiles, path)
		}
		legacy := make(map[string]int64)
		if json.Unmarshal(data, &legacy) != nil {
			continue
		}
		for gid, at := range legacy {
			if cur, ok := m.leftGroups[gid]; !ok || at > cur {
				m.leftGroups[gid] = at
				imported = true
			}
		}
	}
	if len(legacyFiles) == 0 {
		return
	}
	if sdb == nil {
		return
	}
	if imported {
		if err := sdb.SaveLeftSecretGroups(m.profileName, m.leftGroups); err != nil {
			return
		}
	}
	for _, f := range legacyFiles {
		storage.ZeroizeAndRemoveFile(f)
	}
}

// marshalGroupsLocked serialises each group to JSON (caller holds m.mu).
func (m *Manager) marshalGroupsLocked() map[string]string {
	out := make(map[string]string, len(m.groups))
	for id, g := range m.groups {
		if g == nil {
			continue
		}
		g.mu.RLock()
		b, err := json.Marshal(g)
		g.mu.RUnlock()
		if err == nil {
			out[id] = string(b)
		}
	}
	return out
}

func (m *Manager) saveLeftGroupsLocked() error {
	if m.leftGroups == nil {
		return nil
	}
	if sdb := m.profileDB(); sdb != nil {
		if err := sdb.SaveLeftSecretGroups(m.profileName, m.leftGroups); err != nil {
			return err
		}
		_ = os.Remove(m.leftStoragePath)
		return nil
	}
	// Fallback (encrypted storage unavailable): tombstones contain no secrets.
	data, err := json.MarshalIndent(m.leftGroups, "", "  ")
	if err != nil {
		return err
	}
	tmpPath := m.leftStoragePath + ".tmp"
	if err := os.WriteFile(tmpPath, data, 0600); err != nil {
		return err
	}
	return os.Rename(tmpPath, m.leftStoragePath)
}

// Rebind re-initializes the manager for a new storage directory and profile.
func (m *Manager) Rebind(profileDir, profileName, privKeyHex, pubKeyHex, nickname string) {
	m.mu.Lock()
	if m.activeVoice != nil {
		m.activeVoice.Close()
		m.activeVoice = nil
	}
	m.releaseDB()
	m.profileDir = profileDir
	m.profileName = profileName
	m.storagePath = filepath.Join(profileDir, fmt.Sprintf("secret_groups_%s.json", profileName))
	m.leftStoragePath = filepath.Join(profileDir, fmt.Sprintf("left_secret_groups_%s.json", profileName))
	if privKeyHex != "" {
		m.privKeyHex = privKeyHex
	}
	if pubKeyHex != "" {
		m.pubKeyHex = pubKeyHex
	}
	if nickname != "" {
		m.nickname = nickname
	}
	m.groups = make(map[string]*SecretGroup)
	m.leftGroups = make(map[string]int64)
	m.seenMsgIDs = make(map[string]bool)

	m.loadGroupsLocked()
	m.loadLeftGroupsLocked()
	m.mu.Unlock()

	m.notifyGroupUpdate()
}

// HasLeftGroup checks if a group is in the tombstone list of left groups.
func (m *Manager) HasLeftGroup(groupID string) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	_, ok := m.leftGroups[groupID]
	return ok
}

// Save persists the secret groups into the profile's encrypted SQLite database.
// Group master secrets and message history are never written to disk in plaintext.
func (m *Manager) Save() error {
	m.saveMu.Lock()
	defer m.saveMu.Unlock()

	m.mu.RLock()
	for _, g := range m.groups {
		g.mu.Lock()
		if len(g.Messages) > 500 {
			g.Messages = g.Messages[len(g.Messages)-500:]
		}
		g.mu.Unlock()
	}
	snapshot := m.marshalGroupsLocked()
	profileName := m.profileName
	storagePath := m.storagePath
	m.mu.RUnlock()

	sdb := m.profileDB()
	if sdb == nil {
		return errors.New("secret groups: encrypted profile storage unavailable")
	}
	if err := sdb.SaveSecretGroupsJSON(profileName, snapshot); err != nil {
		return err
	}
	storage.ZeroizeAndRemoveFile(storagePath)
	return nil
}

// ImportGroup directly imports or syncs a secret group into local manager state (useful for test harnesses and profile restores).
func (m *Manager) ImportGroup(g *SecretGroup) {
	if g == nil || g.ID == "" {
		return
	}
	m.mu.Lock()
	m.groups[g.ID] = g
	m.mu.Unlock()
	_ = m.Save()
}

// ListGroups returns a list of all secret groups deterministically sorted.
func (m *Manager) ListGroups() []*SecretGroup {
	m.mu.RLock()
	defer m.mu.RUnlock()

	res := make([]*SecretGroup, 0, len(m.groups))
	for _, g := range m.groups {
		res = append(res, g)
	}

	sort.Slice(res, func(i, j int) bool {
		// 1. Groups with active voice room first
		if res[i].IsActiveVoice != res[j].IsActiveVoice {
			return res[i].IsActiveVoice
		}
		// 2. Groups with unread messages next
		if (res[i].UnreadCount > 0) != (res[j].UnreadCount > 0) {
			return res[i].UnreadCount > 0
		}
		// 3. Most recent message timestamp or CreatedAt (newest first)
		tI := res[i].LastMessageTS
		if tI == 0 {
			tI = res[i].CreatedAt
		}
		tJ := res[j].LastMessageTS
		if tJ == 0 {
			tJ = res[j].CreatedAt
		}
		if tI != tJ {
			return tI > tJ
		}
		// 4. Stable tie-breaker by Title (case-insensitive)
		if !strings.EqualFold(res[i].Title, res[j].Title) {
			return strings.ToLower(res[i].Title) < strings.ToLower(res[j].Title)
		}
		// 5. Ultimate tie-breaker by ID
		return res[i].ID < res[j].ID
	})

	return res
}

// GetLatestMessageTimestamp returns the latest message timestamp across all active secret groups.
func (m *Manager) GetLatestMessageTimestamp() int64 {
	if m == nil {
		return 0
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	var latest int64 = 0
	for _, g := range m.groups {
		if g != nil && g.LastMessageTS > latest {
			latest = g.LastMessageTS
		}
	}
	return latest
}

// GetGroup retrieves a group by ID.
func (m *Manager) GetGroup(groupID string) *SecretGroup {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.groups[groupID]
}

// ErrLastAdminHandoverRequired is returned by LeaveGroup when the sole remaining admin
// attempts to leave a Rules v2 group that still has other active members.
var ErrLastAdminHandoverRequired = errors.New("you are the last admin in this Rules v2 group; promote another admin before leaving")

// CreateGroup creates a new zero-knowledge secret group with a fresh master secret (Rules v1).
func (m *Manager) CreateGroup(title string) (*SecretGroup, error) {
	return m.createGroupWithRules(title, RulesVersionV1)
}

// CreateGroupV2 creates a new admin-governed zero-knowledge secret group (Rules v2).
func (m *Manager) CreateGroupV2(title string) (*SecretGroup, error) {
	return m.createGroupWithRules(title, RulesVersionV2)
}

func (m *Manager) createGroupWithRules(title string, rulesVersion int) (*SecretGroup, error) {
	title = strings.TrimSpace(title)
	if title == "" {
		title = "Secret Group"
	}

	secret, err := GenerateMasterSecret()
	if err != nil {
		return nil, err
	}

	groupID := DeriveGroupID(secret)
	now := m.nowTime().Unix()
	storedRulesVer := 0
	if rulesVersion >= RulesVersionV2 {
		storedRulesVer = rulesVersion
	}

	g := &SecretGroup{
		ID:             groupID,
		Title:          title,
		CreatedAt:      now,
		CreatedBy:      m.pubKeyHex,
		RulesVersion:   storedRulesVer,
		RequireEnvSig:  storedRulesVer >= RulesVersionV2,
		LastMessageTS:  now,
		EpochStartedAt: now,
		Members: map[string]*GroupMember{
			m.pubKeyHex: {
				PubKey:   m.pubKeyHex,
				Nick:     m.nickname,
				JoinedAt: now,
				Role:     "admin",
			},
		},
		Messages: make([]*GroupMessage, 0),
	}
	initEpochRatchetLocked(g, secret)
	MemZero(secret)

	m.mu.Lock()
	if m.leftGroups != nil {
		delete(m.leftGroups, groupID)
		_ = m.saveLeftGroupsLocked()
	}
	m.groups[groupID] = g
	m.mu.Unlock()

	_ = m.Save()
	m.notifyGroupUpdate()

	return g, nil
}

// IsLastAdmin reports whether the local user is the sole remaining admin in a Rules v2 group
// that still has other active members.
func (m *Manager) IsLastAdmin(groupID string) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	g, ok := m.groups[groupID]
	if !ok || g == nil || g.EffectiveRulesVersion() < RulesVersionV2 {
		return false
	}
	if !isMemberAdminLocked(g, m.pubKeyHex) {
		return false
	}
	norm := normalizeLocalMembersLocked(g)
	return len(norm) > 1 && countAdmins(norm) == 1
}

// LeaveGroup removes the user from the secret group, broadcasts an encrypted departure envelope,
// and records a tombstone to prevent resurrection. In Rules v2 groups, if the local user is the
// sole remaining admin and other members exist, it returns ErrLastAdminHandoverRequired.
func (m *Manager) LeaveGroup(groupID string) error {
	return m.leaveGroupInternal(groupID, false)
}

// ForceLeaveGroup removes the user from the secret group even if they are the last admin
// (used after explicit UI confirmation of the last-admin handover warning).
func (m *Manager) ForceLeaveGroup(groupID string) error {
	return m.leaveGroupInternal(groupID, true)
}

func (m *Manager) leaveGroupInternal(groupID string, force bool) error {
	m.mu.Lock()
	g, ok := m.groups[groupID]
	if !ok {
		m.mu.Unlock()
		return errors.New("group not found")
	}

	if !force && g.EffectiveRulesVersion() >= RulesVersionV2 && isMemberAdminLocked(g, m.pubKeyHex) {
		norm := normalizeLocalMembersLocked(g)
		if len(norm) > 1 && countAdmins(norm) == 1 {
			m.mu.Unlock()
			return ErrLastAdminHandoverRequired
		}
	}

	if m.activeVoice != nil && m.activeVoice.GroupID == groupID {
		m.activeVoice.Close()
		m.activeVoice = nil
	}

	nowTime := m.nowTime()
	leftTS := nowTime.Unix()
	if g.CreatedAt > leftTS {
		leftTS = g.CreatedAt
	}
	if m.leftGroups == nil {
		m.leftGroups = make(map[string]int64)
	}
	m.leftGroups[groupID] = leftTS
	_ = m.saveLeftGroupsLocked()

	envelope := EncryptedGroupEnvelope{
		Version:    1,
		GroupID:    groupID,
		SenderPK:   m.pubKeyHex,
		SenderNick: m.nickname,
		Seq:        uint64(nowTime.UnixNano()),
		Timestamp:  leftTS,
		Type:       "leave",
		Content:    "Member left group",
	}
	var leaveEnc []byte
	var leaveTopic string
	leaveEnc, leaveTopic, _ = signAndEncryptGroupEnvelopeLocked(g, m.pubKeyHex, m.privKeyHex, &envelope, nowTime)

	delete(m.groups, groupID)
	m.mu.Unlock()

	// Broadcast encrypted departure envelope to remaining group members
	if len(leaveEnc) > 0 && leaveTopic != "" {
		contentB64 := base64.StdEncoding.EncodeToString(leaveEnc)
		if ev, err := createSignedEphemeralEventAt(KindSecretGroupMessage, [][]string{
			{"t", leaveTopic},
		}, contentB64, nowTime.Unix()); err == nil {
			m.mu.RLock()
			pubFn := m.publishEventFn
			m.mu.RUnlock()
			if pubFn != nil {
				_ = pubFn(ev)
			}
		}
	}

	_ = m.Save()
	m.notifyGroupUpdate()
	return nil
}

// RekeyGroupOnMemberLeave rotates the group's master secret, archives the old secret,
// increments the generation counter, and distributes the new secret to all remaining members
// via 1:1 NIP-59 PQC Gift Wraps, excluding excludedPK.
func (m *Manager) RekeyGroupOnMemberLeave(groupID, excludedPK string) error {
	excludedPK = strings.TrimSpace(excludedPK)
	if parsed, err := crypto.ParseNostrAddress(excludedPK); err == nil {
		excludedPK = parsed
	}
	excludedPK = strings.ToLower(excludedPK)

	myPrivBytes, err := hex.DecodeString(m.privKeyHex)
	if err != nil || len(myPrivBytes) != 32 {
		return errors.New("invalid local user private key")
	}
	defer MemZero(myPrivBytes)

	m.mu.Lock()
	g, ok := m.groups[groupID]
	if !ok {
		m.mu.Unlock()
		return errors.New("group not found")
	}

	if g.EffectiveRulesVersion() >= RulesVersionV2 {
		if !isMemberAdminLocked(g, m.pubKeyHex) {
			m.mu.Unlock()
			return errors.New("only group admins can remove members in Rules v2 groups")
		}
		normLocal := normalizeLocalMembersLocked(g)
		delete(normLocal, excludedPK)
		if countAdmins(normLocal) < 1 {
			m.mu.Unlock()
			return errors.New("cannot remove the last remaining admin in a Rules v2 group")
		}
	}

	// Generate fresh 32-byte secret
	newSecret := make([]byte, 32)
	if _, err := rand.Read(newSecret); err != nil {
		m.mu.Unlock()
		return fmt.Errorf("failed to generate new secret: %w", err)
	}
	newSecretHex := hex.EncodeToString(newSecret)

	nowUnix := m.nowTime().Unix()
	// Archive old secret + its sender chains with timestamp for bounded grace-window retention
	archiveSecretLocked(g, g.MasterSecretHex, nowUnix)
	g.Generation++
	g.EpochStartedAt = nowUnix
	g.EpochMsgCount = 0
	g.EpochRekeyCreatedAt = nowUnix
	g.EpochRekeySenderPK = strings.ToLower(m.pubKeyHex)

	// Remove excluded member before initializing new epoch sender chains
	for k := range g.Members {
		if strings.EqualFold(strings.TrimSpace(k), excludedPK) {
			delete(g.Members, k)
		}
	}
	initEpochRatchetLocked(g, newSecret)
	MemZero(newSecret)

	recipients := collectRekeyRecipientsLocked(g, m.pubKeyHex, excludedPK)

	rekeyPayload := newGroupRekeyPayloadLocked(g, newSecretHex, excludedPK, m.pubKeyHex, m.nickname, nowUnix)
	m.mu.Unlock()

	_ = m.Save()
	m.notifyGroupUpdate()

	if err := m.distributeRekeyPayload(myPrivBytes, recipients, rekeyPayload); err != nil {
		return err
	}

	logger.Log("SECRET_GROUP_REKEY", "Group %s rekeyed to Generation %d after member %s left/was excluded", groupID, rekeyPayload.Generation, excludedPK)
	return nil
}

// initEpochRatchetLocked derives TopicSecret (stored as MasterSecretHex for blind topic routing)
// and step-0 per-sender ChainKeys from epochRoot. Callers must MemZero(epochRoot) afterwards.
func initEpochRatchetLocked(g *SecretGroup, epochRoot []byte) {
	if g == nil || len(epochRoot) != 32 {
		return
	}
	topicSec := DeriveTopicSecret(epochRoot)
	g.MasterSecretHex = hex.EncodeToString(topicSec)
	MemZero(topicSec)

	chains := make(map[string]*SenderChainState, len(g.Members)+1)
	addMemberChain := func(pk string) {
		lowPK := strings.ToLower(strings.TrimSpace(pk))
		if lowPK == "" {
			return
		}
		if _, exists := chains[lowPK]; exists {
			return
		}
		ck := DeriveInitialSenderChain(epochRoot, lowPK)
		chains[lowPK] = &SenderChainState{
			Generation:  g.Generation,
			Step:        0,
			ChainKeyHex: hex.EncodeToString(ck),
		}
		MemZero(ck)
	}
	if len(g.Members) == 0 && g.CreatedBy != "" {
		addMemberChain(g.CreatedBy)
	}
	for pk := range g.Members {
		addMemberChain(pk)
	}
	g.SenderChains = chains
}

func cloneSenderChainsLocked(src map[string]*SenderChainState) map[string]*SenderChainState {
	if len(src) == 0 {
		return nil
	}
	out := make(map[string]*SenderChainState, len(src))
	for k, v := range src {
		if v == nil {
			continue
		}
		cp := *v
		out[k] = &cp
	}
	return out
}

// signAndEncryptGroupEnvelopeLocked signs env with privKeyHex bound to the exact
// (Generation, Step) that encryptGroupEnvelopeLocked will place into the ratchet header
// (or (0, 0) for legacy unratcheted groups), marshals it, and encrypts it under the lock.
func signAndEncryptGroupEnvelopeLocked(g *SecretGroup, selfPK, privKeyHex string, env *EncryptedGroupEnvelope, now time.Time) (encrypted []byte, epochTopic string, err error) {
	if g == nil || env == nil {
		return nil, "", errors.New("group or envelope is nil")
	}
	gen := 0
	var step uint32
	if len(g.SenderChains) > 0 {
		lowPK := strings.ToLower(strings.TrimSpace(selfPK))
		gen = g.Generation
		if chain, exists := g.SenderChains[lowPK]; exists && chain != nil && chain.ChainKeyHex != "" {
			step = chain.Step
		}
	}
	if strings.TrimSpace(privKeyHex) != "" {
		if err := SignGroupEnvelope(env, gen, step, privKeyHex); err != nil {
			return nil, "", fmt.Errorf("sign group envelope: %w", err)
		}
	}
	envJSON, err := json.Marshal(env)
	if err != nil {
		return nil, "", err
	}
	return encryptGroupEnvelopeLocked(g, selfPK, envJSON, now)
}

// encryptGroupEnvelopeLocked encrypts envJSON using the local sender's symmetric hash ratchet
// (Version 2) when SenderChains are initialized, or falls back to legacy Version 1 encryption.
func encryptGroupEnvelopeLocked(g *SecretGroup, selfPK string, envJSON []byte, now time.Time) (encrypted []byte, epochTopic string, err error) {
	if g == nil {
		return nil, "", errors.New("group is nil")
	}
	topicBytes, err := hex.DecodeString(g.MasterSecretHex)
	if err != nil || len(topicBytes) != 32 {
		return nil, "", errors.New("corrupt group master secret")
	}
	defer MemZero(topicBytes)

	epochTopic = ComputeEpochTopic(topicBytes, now.UTC().Format("2006-01-02"))

	if len(g.SenderChains) > 0 {
		lowPK := strings.ToLower(strings.TrimSpace(selfPK))
		chain, exists := g.SenderChains[lowPK]
		if !exists || chain == nil || chain.ChainKeyHex == "" {
			ck := make([]byte, 32)
			if _, err := rand.Read(ck); err != nil {
				return nil, "", err
			}
			chain = &SenderChainState{
				Generation:  g.Generation,
				Step:        0,
				ChainKeyHex: hex.EncodeToString(ck),
			}
			MemZero(ck)
			g.SenderChains[lowPK] = chain
		}
		ckBytes, err := hex.DecodeString(chain.ChainKeyHex)
		if err != nil || len(ckBytes) != 32 {
			return nil, "", errors.New("corrupt sender chain key")
		}
		msgKey, nextCK, err := RatchetSenderChain(ckBytes)
		MemZero(ckBytes)
		if err != nil {
			return nil, "", err
		}
		defer MemZero(msgKey)

		step := chain.Step
		chain.Step++
		chain.ChainKeyHex = hex.EncodeToString(nextCK)
		MemZero(nextCK)

		hdrKey := DeriveHeaderKey(topicBytes)
		defer MemZero(hdrKey)

		encrypted, err = SealRatchetedPayload(hdrKey, msgKey, RatchetMessageHeader{
			Version:    2,
			Generation: g.Generation,
			SenderPK:   lowPK,
			Step:       step,
		}, envJSON)
		if err != nil {
			return nil, "", err
		}
		return encrypted, epochTopic, nil
	}

	msgKey := DeriveGroupEncryptionKey(topicBytes, "msg")
	defer MemZero(msgKey)
	encrypted, err = EncryptGroupPayload(msgKey, envJSON)
	return encrypted, epochTopic, err
}

func enforceSkippedKeyBoundsLocked(g *SecretGroup) {
	if g == nil {
		return
	}
	// Evict oldest per-sender entries beyond MaxSkippedKeysPerSender
	counts := make(map[string]int)
	for i := len(g.SkippedMsgKeys) - 1; i >= 0; i-- {
		k := g.SkippedMsgKeys[i].SenderPK
		counts[k]++
		if counts[k] > MaxSkippedKeysPerSender {
			g.SkippedMsgKeys[i].MsgKeyHex = ""
			g.SkippedMsgKeys = append(g.SkippedMsgKeys[:i], g.SkippedMsgKeys[i+1:]...)
		}
	}
	// Evict oldest entries overall beyond MaxTotalSkippedKeys
	if len(g.SkippedMsgKeys) > MaxTotalSkippedKeys {
		excess := len(g.SkippedMsgKeys) - MaxTotalSkippedKeys
		for i := 0; i < excess; i++ {
			g.SkippedMsgKeys[i].MsgKeyHex = ""
		}
		g.SkippedMsgKeys = g.SkippedMsgKeys[excess:]
	}
}

// decryptGroupEnvelopeLocked decrypts rawEnc using Version 2 ratcheting (with bounded skipped-key cache)
// or falls back to legacy Version 1 decryption. Returns (plaintext, authSenderPK, decGen, decStep, stateChanged, error).
// authSenderPK is non-empty for ratcheted Version 2 envelopes (bound to hdr.SenderPK) and empty for legacy Version 1.
func decryptGroupEnvelopeLocked(g *SecretGroup, targetSec []byte, rawEnc []byte) ([]byte, string, int, uint32, bool, error) {
	if g == nil || len(targetSec) != 32 {
		return nil, "", 0, 0, false, errors.New("invalid group or key")
	}
	hdrKey := DeriveHeaderKey(targetSec)
	defer MemZero(hdrKey)

	if hdr, encBody, ok := OpenRatchetedHeader(hdrKey, rawEnc); ok {
		lowPK := strings.ToLower(strings.TrimSpace(hdr.SenderPK))
		// 1. Check skipped-key cache first
		for i := range g.SkippedMsgKeys {
			e := g.SkippedMsgKeys[i]
			if e.Generation == hdr.Generation && e.SenderPK == lowPK && e.Step == hdr.Step {
				mk, err := hex.DecodeString(e.MsgKeyHex)
				if err != nil || len(mk) != 32 {
					return nil, "", 0, 0, false, errors.New("corrupt skipped message key")
				}
				defer MemZero(mk)
				plain, err := DecryptGroupPayload(mk, encBody)
				if err != nil {
					return nil, "", 0, 0, false, err
				}
				g.SkippedMsgKeys[i].MsgKeyHex = ""
				g.SkippedMsgKeys = append(g.SkippedMsgKeys[:i], g.SkippedMsgKeys[i+1:]...)
				return plain, lowPK, hdr.Generation, hdr.Step, true, nil
			}
		}

		// 2. Locate SenderChainState for (hdr.Generation, lowPK)
		var chain *SenderChainState
		if hdr.Generation == g.Generation && g.SenderChains != nil {
			chain = g.SenderChains[lowPK]
		} else {
			targetHex := hex.EncodeToString(targetSec)
			for i := range g.GraceSecrets {
				if g.GraceSecrets[i].SecretHex == targetHex && g.GraceSecrets[i].SenderChains != nil {
					if sc := g.GraceSecrets[i].SenderChains[lowPK]; sc != nil && sc.Generation == hdr.Generation {
						chain = sc
						break
					}
				}
			}
		}
		if chain == nil || chain.ChainKeyHex == "" {
			return nil, "", 0, 0, false, errors.New("sender chain not found")
		}
		if hdr.Step < chain.Step {
			return nil, "", 0, 0, false, errors.New("ratchet step already consumed")
		}
		if hdr.Step-chain.Step > MaxSkippedKeysPerSender {
			return nil, "", 0, 0, false, errors.New("ratchet skip limit exceeded")
		}

		curCK, err := hex.DecodeString(chain.ChainKeyHex)
		if err != nil || len(curCK) != 32 {
			return nil, "", 0, 0, false, errors.New("corrupt sender chain key")
		}
		defer MemZero(curCK)

		var targetMsgKey []byte
		var newSkipped []SkippedMsgKeyEntry
		curStep := chain.Step
		for curStep <= hdr.Step {
			mk, nextCK, err := RatchetSenderChain(curCK)
			if err != nil {
				return nil, "", 0, 0, false, err
			}
			MemZero(curCK)
			curCK = nextCK
			if curStep == hdr.Step {
				targetMsgKey = mk
			} else {
				newSkipped = append(newSkipped, SkippedMsgKeyEntry{
					Generation: hdr.Generation,
					SenderPK:   lowPK,
					Step:       curStep,
					MsgKeyHex:  hex.EncodeToString(mk),
				})
				MemZero(mk)
			}
			curStep++
		}
		defer MemZero(targetMsgKey)

		plain, err := DecryptGroupPayload(targetMsgKey, encBody)
		if err != nil {
			return nil, "", 0, 0, false, err
		}
		chain.Step = hdr.Step + 1
		chain.ChainKeyHex = hex.EncodeToString(curCK)
		if len(newSkipped) > 0 {
			g.SkippedMsgKeys = append(g.SkippedMsgKeys, newSkipped...)
			enforceSkippedKeyBoundsLocked(g)
		}
		return plain, lowPK, hdr.Generation, hdr.Step, true, nil
	}

	// Legacy Version 1 fallback
	msgKey := DeriveGroupEncryptionKey(targetSec, "msg")
	defer MemZero(msgKey)
	plain, err := DecryptGroupPayload(msgKey, rawEnc)
	return plain, "", 0, 0, false, err
}

// archiveSecretLocked records a superseded master secret (and its current SenderChains) in GraceSecrets and OldSecrets.
func archiveSecretLocked(g *SecretGroup, secretHex string, supersededAt int64) {
	if g == nil || secretHex == "" {
		return
	}
	for _, s := range g.OldSecrets {
		if s == secretHex {
			return
		}
	}
	g.OldSecrets = append(g.OldSecrets, secretHex)
	g.GraceSecrets = append(g.GraceSecrets, GraceSecretEntry{
		SecretHex:    secretHex,
		SupersededAt: supersededAt,
		SenderChains: cloneSenderChainsLocked(g.SenderChains),
	})
}

func collectRekeyRecipientsLocked(g *SecretGroup, selfPK, excludedPK string) []string {
	recipients := make([]string, 0, len(g.Members))
	for pk := range g.Members {
		if !strings.EqualFold(pk, selfPK) && (excludedPK == "" || !strings.EqualFold(pk, excludedPK)) {
			recipients = append(recipients, pk)
		}
	}
	return recipients
}

// cloneMembersLocked returns a shallow-safe copy of the group's Members map so callers can serialize it outside m.mu.
func cloneMembersLocked(members map[string]*GroupMember) map[string]*GroupMember {
	if members == nil {
		return nil
	}
	cloned := make(map[string]*GroupMember, len(members))
	for k, v := range members {
		if v != nil {
			cp := *v
			cloned[k] = &cp
		} else {
			cloned[k] = nil
		}
	}
	return cloned
}

func isValidHexPubKey(pk string) bool {
	if len(pk) != 64 {
		return false
	}
	b, err := hex.DecodeString(pk)
	return err == nil && len(b) == 32
}

// normalizeAndValidateMembers canonicalizes member map keys (lowercase, trimmed 64-hex),
// rejects duplicate normalized keys, nil entries, or roles outside {"admin", "member"}.
func normalizeAndValidateMembers(raw map[string]*GroupMember) (map[string]*GroupMember, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	out := make(map[string]*GroupMember, len(raw))
	for k, mem := range raw {
		if mem == nil {
			return nil, errors.New("nil member entry")
		}
		normK := strings.ToLower(strings.TrimSpace(k))
		if !isValidHexPubKey(normK) {
			return nil, fmt.Errorf("invalid member pubkey: %q", k)
		}
		if _, dup := out[normK]; dup {
			return nil, fmt.Errorf("duplicate normalized member pubkey: %s", normK)
		}
		role := strings.ToLower(strings.TrimSpace(mem.Role))
		if role != "admin" && role != "member" {
			return nil, fmt.Errorf("invalid member role %q for %s", mem.Role, normK)
		}
		cp := *mem
		cp.PubKey = normK
		cp.Role = role
		out[normK] = &cp
	}
	return out, nil
}

func normalizeLocalMembersLocked(g *SecretGroup) map[string]*GroupMember {
	if g == nil || len(g.Members) == 0 {
		return nil
	}
	out := make(map[string]*GroupMember, len(g.Members))
	for k, mem := range g.Members {
		if mem == nil {
			continue
		}
		normK := strings.ToLower(strings.TrimSpace(k))
		if normK == "" {
			continue
		}
		cp := *mem
		cp.PubKey = normK
		role := strings.ToLower(strings.TrimSpace(cp.Role))
		if role != "admin" {
			role = "member"
		}
		cp.Role = role
		out[normK] = &cp
	}
	return out
}

func isActiveMemberInRosterLocked(g *SecretGroup, pk string) bool {
	if g == nil {
		return false
	}
	normPK := strings.ToLower(strings.TrimSpace(pk))
	if normPK == "" {
		return false
	}
	for k, mem := range g.Members {
		if mem != nil && strings.EqualFold(strings.TrimSpace(k), normPK) {
			return true
		}
	}
	return false
}

func isMemberAdminLocked(g *SecretGroup, pk string) bool {
	if g == nil {
		return false
	}
	normPK := strings.ToLower(strings.TrimSpace(pk))
	if normPK == "" {
		return false
	}
	for k, mem := range g.Members {
		if mem != nil && strings.EqualFold(strings.TrimSpace(k), normPK) {
			return strings.EqualFold(strings.TrimSpace(mem.Role), "admin")
		}
	}
	return false
}

func countAdmins(members map[string]*GroupMember) int {
	n := 0
	for _, mem := range members {
		if mem != nil && strings.EqualFold(strings.TrimSpace(mem.Role), "admin") {
			n++
		}
	}
	return n
}

func isPurePCSRekeyLocked(g *SecretGroup, payload *GroupRekeyPayload, normPayloadMembers map[string]*GroupMember) bool {
	if g == nil || payload == nil {
		return false
	}
	if payload.ExcludedPK != "" {
		return false
	}
	if payload.RequireEnvSig != g.RequireEnvSig {
		return false
	}
	if pTitle := strings.TrimSpace(payload.Title); pTitle != "" && pTitle != strings.TrimSpace(g.Title) {
		return false
	}
	if len(normPayloadMembers) == 0 {
		return true
	}
	normLocal := normalizeLocalMembersLocked(g)
	if len(normPayloadMembers) != len(normLocal) {
		return false
	}
	for pk, localMem := range normLocal {
		incMem, ok := normPayloadMembers[pk]
		if !ok || incMem == nil {
			return false
		}
		if localMem.Role != incMem.Role {
			return false
		}
	}
	return true
}

func newGroupRekeyPayloadLocked(g *SecretGroup, newSecretHex, excludedPK, senderPK, senderNick string, createdAt int64) GroupRekeyPayload {
	rulesVer := 0
	if g.EffectiveRulesVersion() >= RulesVersionV2 {
		rulesVer = g.EffectiveRulesVersion()
	}
	return GroupRekeyPayload{
		Type:               RekeyPayloadType,
		GroupID:            g.ID,
		Title:              g.Title,
		NewMasterSecretHex: newSecretHex,
		Generation:         g.Generation,
		RulesVersion:       rulesVer,
		RequireEnvSig:      g.RequireEnvSig,
		ExcludedPK:         excludedPK,
		SenderPK:           senderPK,
		SenderNick:         senderNick,
		CreatedAt:          createdAt,
		Members:            cloneMembersLocked(g.Members),
		IsPQC:              g.IsPQC,
	}
}

func (m *Manager) distributeRekeyPayload(myPrivBytes []byte, recipients []string, rekeyPayload GroupRekeyPayload) error {
	payloadJSON, err := json.Marshal(rekeyPayload)
	if err != nil {
		return err
	}

	m.mu.RLock()
	pqKeyFn := m.peerPQKeyFn
	pq2KeyFn := m.peerPQ2KeyFn
	publishFn := m.publishEventFn
	m.mu.RUnlock()

	for _, recPK := range recipients {
		recipBytes, err := hex.DecodeString(recPK)
		if err != nil || len(recipBytes) != 32 {
			continue
		}

		var giftWrapEvent *models.Event
		if pqKeyFn != nil {
			if pqKey := pqKeyFn(recPK); len(pqKey) == crypto.PQEncapsulationKeySize768 {
				var pq2Alg string
				var pq2Key []byte
				if pq2KeyFn != nil {
					pq2Alg, pq2Key = pq2KeyFn(recPK)
				}
				p := rekeyPayload
				p.IsPQC = true
				pJSON, _ := json.Marshal(p)
				giftWrapEvent, _ = crypto.WrapGiftPQ2(myPrivBytes, recipBytes, pqKey, pq2Alg, pq2Key, models.KIND_RUMOR, string(pJSON), nil)
			}
		}
		if giftWrapEvent == nil {
			giftWrapEvent, _ = crypto.WrapGift(myPrivBytes, recipBytes, models.KIND_RUMOR, string(payloadJSON), nil)
		}

		if giftWrapEvent != nil && publishFn != nil {
			_ = publishFn(giftWrapEvent)
		}
	}
	return nil
}

// isPeriodicRekeyInitiatorLocked determines deterministically which active member initiates periodic PCS rekeys.
// If the group creator is still an active member (or CreatedBy matches self), the creator initiates;
// otherwise the lexicographically lowest active member pubkey initiates.
func (m *Manager) isPeriodicRekeyInitiatorLocked(g *SecretGroup) bool {
	if g == nil || m.pubKeyHex == "" {
		return false
	}
	if g.CreatedBy != "" {
		if _, creatorActive := g.Members[strings.ToLower(g.CreatedBy)]; creatorActive || strings.EqualFold(g.CreatedBy, m.pubKeyHex) {
			return strings.EqualFold(g.CreatedBy, m.pubKeyHex)
		}
		// Also check case-insensitive match in Members
		for pk := range g.Members {
			if strings.EqualFold(pk, g.CreatedBy) {
				return strings.EqualFold(g.CreatedBy, m.pubKeyHex)
			}
		}
	}
	lowest := ""
	for pk := range g.Members {
		low := strings.ToLower(pk)
		if lowest == "" || low < lowest {
			lowest = low
		}
	}
	return lowest != "" && strings.EqualFold(lowest, m.pubKeyHex)
}

func (m *Manager) isActiveMemberLocked(g *SecretGroup) bool {
	if g == nil || m.pubKeyHex == "" {
		return false
	}
	return isActiveMemberInRosterLocked(g, m.pubKeyHex)
}

// MaybePeriodicRekey checks whether groupID has exceeded its epoch age or message count threshold
// and, if the local user is the primary initiator (or fallback active member after the grace buffer),
// rotates MasterSecret for PCS. Returns (true, nil) if a rotation occurred.
func (m *Manager) MaybePeriodicRekey(groupID string) (bool, error) {
	myPrivBytes, err := hex.DecodeString(m.privKeyHex)
	if err != nil || len(myPrivBytes) != 32 {
		return false, errors.New("invalid local user private key")
	}
	defer MemZero(myPrivBytes)

	now := m.nowTime()
	nowUnix := now.Unix()

	m.mu.Lock()
	g, ok := m.groups[groupID]
	if !ok {
		m.mu.Unlock()
		return false, errors.New("group not found")
	}

	if g.EpochStartedAt == 0 {
		if g.CreatedAt > 0 {
			g.EpochStartedAt = g.CreatedAt
		} else {
			g.EpochStartedAt = nowUnix
		}
	}

	isPrimary := m.isPeriodicRekeyInitiatorLocked(g)
	if !isPrimary && !m.isActiveMemberLocked(g) {
		m.mu.Unlock()
		return false, nil
	}

	clockSynced := m.isClockSyncedForTTL()
	var ageExceeded, msgsExceeded bool
	if isPrimary {
		ageExceeded = clockSynced && m.epochMaxAge > 0 && (nowUnix-g.EpochStartedAt) >= int64(m.epochMaxAge.Seconds())
		msgsExceeded = m.epochMaxMessages > 0 && g.EpochMsgCount >= m.epochMaxMessages
	} else {
		fallbackAge := m.epochMaxAge + m.fallbackGraceAge
		fallbackMsgs := m.epochMaxMessages + m.fallbackGraceMessages
		ageExceeded = clockSynced && m.epochMaxAge > 0 && (nowUnix-g.EpochStartedAt) > int64(fallbackAge.Seconds())
		msgsExceeded = m.epochMaxMessages > 0 && g.EpochMsgCount > fallbackMsgs
	}
	if !ageExceeded && !msgsExceeded {
		m.mu.Unlock()
		return false, nil
	}

	newSecret := make([]byte, 32)
	if _, err := rand.Read(newSecret); err != nil {
		m.mu.Unlock()
		return false, fmt.Errorf("failed to generate new secret: %w", err)
	}
	newSecretHex := hex.EncodeToString(newSecret)

	archiveSecretLocked(g, g.MasterSecretHex, nowUnix)
	g.Generation++
	g.EpochStartedAt = nowUnix
	g.EpochMsgCount = 0
	g.EpochRekeyCreatedAt = nowUnix
	g.EpochRekeySenderPK = strings.ToLower(m.pubKeyHex)
	initEpochRatchetLocked(g, newSecret)
	MemZero(newSecret)

	recipients := collectRekeyRecipientsLocked(g, m.pubKeyHex, "")
	rekeyPayload := newGroupRekeyPayloadLocked(g, newSecretHex, "", m.pubKeyHex, m.nickname, nowUnix)
	m.mu.Unlock()

	_ = m.Save()
	m.notifyGroupUpdate()

	if err := m.distributeRekeyPayload(myPrivBytes, recipients, rekeyPayload); err != nil {
		return false, err
	}

	logger.Log("SECRET_GROUP_PCS_REKEY", "Group %s periodically rekeyed to Generation %d (primary=%v, ageExceeded=%v, msgsExceeded=%v)", groupID, rekeyPayload.Generation, isPrimary, ageExceeded, msgsExceeded)
	return true, nil
}

// TickPeriodicRekeys runs periodic PCS rekey checks and grace-window secret zeroization across all groups.
// Note: This is intentionally not wired to a background ticker to save battery on mobile and idle devices;
// epoch rekeys are triggered lazily on send/receive instead.
func (m *Manager) TickPeriodicRekeys() {
	m.mu.RLock()
	ids := make([]string, 0, len(m.groups))
	for id := range m.groups {
		ids = append(ids, id)
	}
	m.mu.RUnlock()

	for _, id := range ids {
		_, _ = m.MaybePeriodicRekey(id)
	}
	m.PurgeExpiredGraceSecrets()
}

// PurgeExpiredGraceSecrets removes superseded epoch secrets older than graceWindow and clears references.
func (m *Manager) PurgeExpiredGraceSecrets() int {
	if !m.isClockSyncedForTTL() {
		return 0
	}
	nowUnix := m.nowTime().Unix()
	purgedCount := 0
	backfilled := false

	m.mu.Lock()
	graceSec := int64(m.graceWindow.Seconds())
	for _, g := range m.groups {
		if len(g.GraceSecrets) == 0 && len(g.OldSecrets) == 0 {
			continue
		}
		// Backfill GraceSecrets for legacy OldSecrets entries if needed
		if len(g.GraceSecrets) == 0 && len(g.OldSecrets) > 0 {
			for _, s := range g.OldSecrets {
				g.GraceSecrets = append(g.GraceSecrets, GraceSecretEntry{
					SecretHex:    s,
					SupersededAt: nowUnix,
				})
			}
			backfilled = true
			continue
		}

		keptGrace := make([]GraceSecretEntry, 0, len(g.GraceSecrets))
		keptOld := make([]string, 0, len(g.GraceSecrets))
		groupChanged := false

		for i := range g.GraceSecrets {
			entry := g.GraceSecrets[i]
			expired := (graceSec == 0 && nowUnix >= entry.SupersededAt) || (graceSec > 0 && nowUnix-entry.SupersededAt > graceSec)
			if expired {
				g.GraceSecrets[i].SecretHex = ""
				for k, sc := range g.GraceSecrets[i].SenderChains {
					if sc != nil {
						sc.ChainKeyHex = ""
					}
					delete(g.GraceSecrets[i].SenderChains, k)
				}
				purgedCount++
				groupChanged = true
				continue
			}
			keptGrace = append(keptGrace, entry)
			keptOld = append(keptOld, entry.SecretHex)
		}

		if groupChanged {
			for i := range g.OldSecrets {
				g.OldSecrets[i] = ""
			}
			g.GraceSecrets = keptGrace
			g.OldSecrets = keptOld

			// Prune skipped message keys belonging to expired generations
			activeGens := map[int]bool{g.Generation: true}
			for _, ge := range keptGrace {
				for _, sc := range ge.SenderChains {
					if sc != nil {
						activeGens[sc.Generation] = true
					}
				}
			}
			if len(g.SkippedMsgKeys) > 0 {
				keptSkipped := make([]SkippedMsgKeyEntry, 0, len(g.SkippedMsgKeys))
				for i := range g.SkippedMsgKeys {
					if activeGens[g.SkippedMsgKeys[i].Generation] {
						keptSkipped = append(keptSkipped, g.SkippedMsgKeys[i])
					} else {
						g.SkippedMsgKeys[i].MsgKeyHex = ""
					}
				}
				g.SkippedMsgKeys = keptSkipped
			}
		}
	}
	m.mu.Unlock()

	if purgedCount > 0 || backfilled {
		_ = m.Save()
		if purgedCount > 0 {
			logger.Log("SECRET_GROUP_GRACE_PURGE", "Purged %d expired grace-window epoch secrets", purgedCount)
		}
	}
	return purgedCount
}

// RemoveMember removes a member from the secret group and immediately executes RekeyOnMemberLeave.
func (m *Manager) RemoveMember(groupID, memberPK string) error {
	return m.RekeyGroupOnMemberLeave(groupID, memberPK)
}

// PromoteAdmin promotes an active member to "admin" in a Rules v2 group and distributes a governance rekey.
func (m *Manager) PromoteAdmin(groupID, memberPK string) error {
	return m.setMemberRoleV2(groupID, memberPK, "admin")
}

// DemoteAdmin demotes an active admin to "member" in a Rules v2 group (rejecting demotion of the last admin)
// and distributes a governance rekey.
func (m *Manager) DemoteAdmin(groupID, memberPK string) error {
	return m.setMemberRoleV2(groupID, memberPK, "member")
}

func (m *Manager) setMemberRoleV2(groupID, memberPK, newRole string) error {
	memberPK = strings.TrimSpace(memberPK)
	if parsed, err := crypto.ParseNostrAddress(memberPK); err == nil {
		memberPK = parsed
	}
	memberPK = strings.ToLower(memberPK)
	if !isValidHexPubKey(memberPK) {
		return errors.New("invalid member public key")
	}

	myPrivBytes, err := hex.DecodeString(m.privKeyHex)
	if err != nil || len(myPrivBytes) != 32 {
		return errors.New("invalid local user private key")
	}
	defer MemZero(myPrivBytes)

	m.mu.Lock()
	g, ok := m.groups[groupID]
	if !ok {
		m.mu.Unlock()
		return errors.New("group not found")
	}
	if g.EffectiveRulesVersion() < RulesVersionV2 {
		m.mu.Unlock()
		return errors.New("admin role management requires Rules v2")
	}
	if !isMemberAdminLocked(g, m.pubKeyHex) {
		m.mu.Unlock()
		return errors.New("only group admins can change member roles in Rules v2 groups")
	}

	var targetKey string
	var targetMem *GroupMember
	for k, mem := range g.Members {
		if mem != nil && strings.EqualFold(strings.TrimSpace(k), memberPK) {
			targetKey = k
			targetMem = mem
			break
		}
	}
	if targetMem == nil {
		m.mu.Unlock()
		return errors.New("member not found in group")
	}
	if strings.EqualFold(strings.TrimSpace(targetMem.Role), newRole) {
		m.mu.Unlock()
		return nil
	}
	if newRole == "member" {
		norm := normalizeLocalMembersLocked(g)
		if t, ok := norm[memberPK]; ok && t != nil {
			t.Role = "member"
		}
		if countAdmins(norm) < 1 {
			m.mu.Unlock()
			return errors.New("cannot demote the last remaining admin in a Rules v2 group")
		}
	}

	newSecret := make([]byte, 32)
	if _, err := rand.Read(newSecret); err != nil {
		m.mu.Unlock()
		return fmt.Errorf("failed to generate new secret: %w", err)
	}
	newSecretHex := hex.EncodeToString(newSecret)

	nowUnix := m.nowTime().Unix()
	archiveSecretLocked(g, g.MasterSecretHex, nowUnix)
	g.Members[targetKey].Role = newRole
	g.Generation++
	g.EpochStartedAt = nowUnix
	g.EpochMsgCount = 0
	g.EpochRekeyCreatedAt = nowUnix
	g.EpochRekeySenderPK = strings.ToLower(m.pubKeyHex)
	initEpochRatchetLocked(g, newSecret)
	MemZero(newSecret)

	recipients := collectRekeyRecipientsLocked(g, m.pubKeyHex, "")
	rekeyPayload := newGroupRekeyPayloadLocked(g, newSecretHex, "", m.pubKeyHex, m.nickname, nowUnix)
	m.mu.Unlock()

	_ = m.Save()
	m.notifyGroupUpdate()

	if err := m.distributeRekeyPayload(myPrivBytes, recipients, rekeyPayload); err != nil {
		return err
	}
	logger.Log("SECRET_GROUP_ROLE", "Group %s updated role of %s to %s (Gen %d)", groupID, memberPK[:min(8, len(memberPK))], newRole, rekeyPayload.Generation)
	return nil
}

// UpgradeGroupToV2 irreversibly upgrades an existing Rules v1 group to Rules v2.
// Authorized strictly by local Members[m.pubKeyHex].Role == "admin" (never CreatedBy alone).
func (m *Manager) UpgradeGroupToV2(groupID string) error {
	myPrivBytes, err := hex.DecodeString(m.privKeyHex)
	if err != nil || len(myPrivBytes) != 32 {
		return errors.New("invalid local user private key")
	}
	defer MemZero(myPrivBytes)

	m.mu.Lock()
	g, ok := m.groups[groupID]
	if !ok {
		m.mu.Unlock()
		return errors.New("group not found")
	}
	if g.EffectiveRulesVersion() >= RulesVersionV2 {
		m.mu.Unlock()
		return nil
	}
	if !isMemberAdminLocked(g, m.pubKeyHex) {
		m.mu.Unlock()
		return errors.New("only group admins can upgrade a group to Rules v2")
	}
	normLocal := normalizeLocalMembersLocked(g)
	if countAdmins(normLocal) < 1 {
		m.mu.Unlock()
		return errors.New("cannot upgrade group without an active admin")
	}

	newSecret := make([]byte, 32)
	if _, err := rand.Read(newSecret); err != nil {
		m.mu.Unlock()
		return fmt.Errorf("failed to generate new secret: %w", err)
	}
	newSecretHex := hex.EncodeToString(newSecret)

	nowUnix := m.nowTime().Unix()
	archiveSecretLocked(g, g.MasterSecretHex, nowUnix)
	g.Members = normLocal
	g.RulesVersion = RulesVersionV2
	g.Generation++
	g.EpochStartedAt = nowUnix
	g.EpochMsgCount = 0
	g.EpochRekeyCreatedAt = nowUnix
	g.EpochRekeySenderPK = strings.ToLower(m.pubKeyHex)
	initEpochRatchetLocked(g, newSecret)
	MemZero(newSecret)

	recipients := collectRekeyRecipientsLocked(g, m.pubKeyHex, "")
	rekeyPayload := newGroupRekeyPayloadLocked(g, newSecretHex, "", m.pubKeyHex, m.nickname, nowUnix)
	m.mu.Unlock()

	_ = m.Save()
	m.notifyGroupUpdate()

	if err := m.distributeRekeyPayload(myPrivBytes, recipients, rekeyPayload); err != nil {
		return err
	}
	logger.Log("SECRET_GROUP_UPGRADE", "Group %s upgraded to Rules v2 (Gen %d)", groupID, rekeyPayload.Generation)
	return nil
}

// EnableGroupEnvSig enables mandatory inner author signatures (require_env_sig: true) on an
// existing Rules v2 secret group. Only an active group admin may enable it, and once enabled
// it cannot be downgraded back to false. Triggers a rekey epoch so all members converge atomically.
func (m *Manager) EnableGroupEnvSig(groupID string) error {
	myPrivBytes, err := hex.DecodeString(m.privKeyHex)
	if err != nil || len(myPrivBytes) != 32 {
		return errors.New("invalid local private key")
	}
	defer MemZero(myPrivBytes)

	m.mu.Lock()
	g, ok := m.groups[groupID]
	if !ok {
		m.mu.Unlock()
		return errors.New("group not found")
	}
	if g.EffectiveRulesVersion() < RulesVersionV2 {
		m.mu.Unlock()
		return errors.New("strict envelope signatures require Rules v2 (upgrade group to Rules v2 first)")
	}
	if !isMemberAdminLocked(g, m.pubKeyHex) {
		m.mu.Unlock()
		return errors.New("only group admins can enable strict envelope signatures")
	}
	if g.RequireEnvSig {
		m.mu.Unlock()
		return nil
	}

	newSecret := make([]byte, 32)
	if _, err := rand.Read(newSecret); err != nil {
		m.mu.Unlock()
		return fmt.Errorf("failed to generate new secret: %w", err)
	}
	newSecretHex := hex.EncodeToString(newSecret)

	nowUnix := m.nowTime().Unix()
	archiveSecretLocked(g, g.MasterSecretHex, nowUnix)
	g.RequireEnvSig = true
	g.Generation++
	g.EpochStartedAt = nowUnix
	g.EpochMsgCount = 0
	g.EpochRekeyCreatedAt = nowUnix
	g.EpochRekeySenderPK = strings.ToLower(m.pubKeyHex)
	initEpochRatchetLocked(g, newSecret)
	MemZero(newSecret)

	recipients := collectRekeyRecipientsLocked(g, m.pubKeyHex, "")
	rekeyPayload := newGroupRekeyPayloadLocked(g, newSecretHex, "", m.pubKeyHex, m.nickname, nowUnix)
	m.mu.Unlock()

	_ = m.Save()
	m.notifyGroupUpdate()

	if err := m.distributeRekeyPayload(myPrivBytes, recipients, rekeyPayload); err != nil {
		return err
	}
	logger.Log("SECRET_GROUP_ENV_SIG", "Group %s enabled strict inner envelope signatures (Gen %d)", groupID, rekeyPayload.Generation)
	return nil
}

// InviteMember wraps group keys and sends an invitation via NIP-59 Gift Wrap.
func (m *Manager) InviteMember(groupID, recipientPK string) error {
	recipientPK = strings.TrimSpace(recipientPK)
	if parsed, err := crypto.ParseNostrAddress(recipientPK); err == nil {
		recipientPK = parsed
	}
	recipientPK = strings.ToLower(recipientPK)
	if len(recipientPK) != 64 {
		m.mu.RLock()
		pubResolver := m.resolvePubKeyFn
		m.mu.RUnlock()
		if pubResolver != nil {
			if resolved := pubResolver(recipientPK); resolved != "" {
				recipientPK = strings.ToLower(resolved)
			}
		}
	}
	recipBytes, err := hex.DecodeString(recipientPK)
	if err != nil || len(recipBytes) != 32 {
		return errors.New("invalid recipient public key or nickname (user not found)")
	}

	myPrivBytes, err := hex.DecodeString(m.privKeyHex)
	if err != nil || len(myPrivBytes) != 32 {
		return errors.New("invalid local user private key")
	}

	// Resolve member nick outside lock
	memNick := recipientPK[:min(8, len(recipientPK))]
	m.mu.RLock()
	resolveFn2 := m.resolveNickFn
	m.mu.RUnlock()
	if resolveFn2 != nil {
		if r := resolveFn2(recipientPK); r != "" && r != recipientPK && !strings.HasPrefix(r, "npub1") {
			memNick = r
		}
	}

	m.mu.Lock()
	g, ok := m.groups[groupID]
	if !ok {
		m.mu.Unlock()
		return errors.New("group not found")
	}
	if g.EffectiveRulesVersion() >= RulesVersionV2 && !isMemberAdminLocked(g, m.pubKeyHex) {
		m.mu.Unlock()
		MemZero(myPrivBytes)
		return errors.New("only group admins can invite members in Rules v2 groups")
	}
	if len(g.SenderChains) > 0 {
		lowRecip := strings.ToLower(strings.TrimSpace(recipientPK))
		if _, exists := g.SenderChains[lowRecip]; !exists {
			ck := make([]byte, 32)
			if _, err := rand.Read(ck); err == nil {
				g.SenderChains[lowRecip] = &SenderChainState{
					Generation:  g.Generation,
					Step:        0,
					ChainKeyHex: hex.EncodeToString(ck),
				}
				MemZero(ck)
			}
		}
	}
	title := g.Title
	secHex := g.MasterSecretHex
	gen := g.Generation
	rulesVer := g.EffectiveRulesVersion()
	requireEnvSig := g.RequireEnvSig
	createdBy := strings.ToLower(strings.TrimSpace(g.CreatedBy))
	if createdBy == "" {
		createdBy = strings.ToLower(strings.TrimSpace(m.pubKeyHex))
	}
	senderChains := cloneSenderChainsLocked(g.SenderChains)
	inviteMembers := cloneMembersLocked(g.Members)
	if inviteMembers == nil {
		inviteMembers = make(map[string]*GroupMember)
	}
	inviteMembers[recipientPK] = &GroupMember{
		PubKey:   recipientPK,
		Nick:     memNick,
		JoinedAt: m.nowTime().Unix(),
		Role:     "member",
	}
	hasOtherMembers := false
	for pk := range g.Members {
		if !strings.EqualFold(pk, m.pubKeyHex) && !strings.EqualFold(pk, recipientPK) {
			hasOtherMembers = true
			break
		}
	}
	invNick := m.nickname
	resolveFn := m.resolveNickFn
	myPubHex := m.pubKeyHex
	m.mu.Unlock()

	if invNick == "" && resolveFn != nil {
		invNick = resolveFn(myPubHex)
	}
	if invNick == "" {
		if len(myPubHex) >= 8 {
			invNick = myPubHex[:8]
		} else {
			invNick = "Member"
		}
	}

	inviteType := InvitePayloadType
	inviteRulesVer := 0
	if rulesVer >= RulesVersionV2 {
		inviteType = InvitePayloadTypeV2
		inviteRulesVer = rulesVer
	}

	payload := GroupInvitePayload{
		Type:            inviteType,
		GroupID:         groupID,
		Title:           title,
		MasterSecretHex: secHex,
		Generation:      gen,
		RulesVersion:    inviteRulesVer,
		RequireEnvSig:   requireEnvSig,
		SenderChains:    senderChains,
		InviterNick:     invNick,
		InviterPK:       m.pubKeyHex,
		CreatedBy:       createdBy,
		CreatedAt:       m.nowTime().Unix(),
		Members:         inviteMembers,
	}

	payloadJSON, err := json.Marshal(payload)
	if err != nil {
		return err
	}

	m.mu.RLock()
	pqKeyFn := m.peerPQKeyFn
	pq2KeyFn := m.peerPQ2KeyFn
	m.mu.RUnlock()

	var giftWrapEvent *models.Event
	isPQInvite := false

	if pqKeyFn != nil {
		if pqKey := pqKeyFn(recipientPK); len(pqKey) == crypto.PQEncapsulationKeySize768 {
			var pq2Alg string
			var pq2Key []byte
			if pq2KeyFn != nil {
				pq2Alg, pq2Key = pq2KeyFn(recipientPK)
			}
			payload.IsPQC = true
			if pJSON, err := json.Marshal(payload); err == nil {
				payloadJSON = pJSON
			}
			var errPQ error
			giftWrapEvent, errPQ = crypto.WrapGiftPQ2(myPrivBytes, recipBytes, pqKey, pq2Alg, pq2Key, models.KIND_RUMOR, string(payloadJSON), nil)
			if errPQ == nil {
				isPQInvite = true
			}
		}
	}

	if giftWrapEvent == nil {
		var errClassic error
		giftWrapEvent, errClassic = crypto.WrapGift(myPrivBytes, recipBytes, models.KIND_RUMOR, string(payloadJSON), nil)
		if errClassic != nil {
			return fmt.Errorf("failed to wrap group invite gift: %w", errClassic)
		}
	}

	if m.publishEventFn != nil {
		if err := m.publishEventFn(giftWrapEvent); err != nil {
			return fmt.Errorf("failed to broadcast invite: %w", err)
		}
	}

	// Add recipient to local group members as invited; if other members already exist,
	// rotate the epoch so all members synchronize the updated roster and SenderChains.
	var rekeyRecipients []string
	var rekeyPayload GroupRekeyPayload
	needRekey := false

	m.mu.Lock()
	if g, ok := m.groups[groupID]; ok {
		if isPQInvite {
			g.IsPQC = true
		}
		g.Members[recipientPK] = &GroupMember{
			PubKey:   recipientPK,
			Nick:     memNick,
			JoinedAt: m.nowTime().Unix(),
			Role:     "member",
		}
		if hasOtherMembers {
			newSecret := make([]byte, 32)
			if _, err := rand.Read(newSecret); err == nil {
				nowUnix := m.nowTime().Unix()
				archiveSecretLocked(g, g.MasterSecretHex, nowUnix)
				g.Generation++
				g.EpochStartedAt = nowUnix
				g.EpochMsgCount = 0
				g.EpochRekeyCreatedAt = nowUnix
				g.EpochRekeySenderPK = strings.ToLower(m.pubKeyHex)
				initEpochRatchetLocked(g, newSecret)
				rekeyRecipients = collectRekeyRecipientsLocked(g, m.pubKeyHex, "")
				rekeyPayload = newGroupRekeyPayloadLocked(g, hex.EncodeToString(newSecret), "", m.pubKeyHex, invNick, nowUnix)
				MemZero(newSecret)
				needRekey = true
			}
		}
	}
	m.mu.Unlock()
	_ = m.Save()
	m.notifyGroupUpdate()

	if needRekey {
		_ = m.distributeRekeyPayload(myPrivBytes, rekeyRecipients, rekeyPayload)
	}
	MemZero(myPrivBytes)

	return nil
}

// HandleIncomingGiftWrap checks if an unwrapped NIP-59 gift wrap contains a secret group invite or rekey notification.
func (m *Manager) HandleIncomingGiftWrap(senderPK string, rumor *models.Event, isPQC ...bool) bool {
	if rumor == nil || rumor.Content == "" {
		return false
	}

	authSenderPK := strings.ToLower(strings.TrimSpace(senderPK))
	rumorAuthorPK := strings.ToLower(strings.TrimSpace(rumor.PubKey))

	rawContent := []byte(rumor.Content)
	if unpadded, err := padding.UnpadPayload(rawContent); err == nil {
		rawContent = unpadded
	}
	contentStr := string(rawContent)

	if strings.Contains(contentStr, RekeyPayloadType) {
		var payload GroupRekeyPayload
		if err := json.Unmarshal(rawContent, &payload); err == nil && payload.Type == RekeyPayloadType {
			payload.GroupID = strings.ToLower(strings.TrimSpace(payload.GroupID))
			payload.SenderPK = strings.ToLower(strings.TrimSpace(payload.SenderPK))
			payload.ExcludedPK = strings.ToLower(strings.TrimSpace(payload.ExcludedPK))
			payload.NewMasterSecretHex = strings.ToLower(strings.TrimSpace(payload.NewMasterSecretHex))

			if authSenderPK == "" || rumorAuthorPK == "" || authSenderPK != rumorAuthorPK || payload.SenderPK == "" || payload.SenderPK != authSenderPK {
				logger.Log("SECRET_GROUP_REKEY_REJECT", "Rekey sender mismatch for group %s (auth=%s rumor=%s payload=%s)", payload.GroupID, authSenderPK, rumorAuthorPK, payload.SenderPK)
				return true
			}

			newRootBytes, decErr := hex.DecodeString(payload.NewMasterSecretHex)
			if decErr != nil || len(newRootBytes) != 32 {
				logger.Log("SECRET_GROUP_REKEY_REJECT", "Invalid rekey master secret for group %s", payload.GroupID)
				return true
			}

			normMembers, normErr := normalizeAndValidateMembers(payload.Members)
			if normErr != nil {
				MemZero(newRootBytes)
				logger.Log("SECRET_GROUP_REKEY_REJECT", "Invalid rekey members for group %s: %v", payload.GroupID, normErr)
				return true
			}
			if payload.ExcludedPK != "" {
				if !isValidHexPubKey(payload.ExcludedPK) {
					MemZero(newRootBytes)
					logger.Log("SECRET_GROUP_REKEY_REJECT", "Invalid excluded_pk %q for group %s", payload.ExcludedPK, payload.GroupID)
					return true
				}
				if _, stillInMembers := normMembers[payload.ExcludedPK]; stillInMembers {
					MemZero(newRootBytes)
					logger.Log("SECRET_GROUP_REKEY_REJECT", "ExcludedPK %s still present in payload.Members for group %s", payload.ExcludedPK, payload.GroupID)
					return true
				}
			}

			m.mu.Lock()
			g, exists := m.groups[payload.GroupID]
			if !exists {
				MemZero(newRootBytes)
				m.mu.Unlock()
				return true
			}
			senderClean := authSenderPK
			// Require active membership in g.Members (no legacy g.CreatedBy bypass for removed founders).
			if !isActiveMemberInRosterLocked(g, senderClean) {
				MemZero(newRootBytes)
				m.mu.Unlock()
				logger.Log("SECRET_GROUP_REKEY_REJECT", "Sender %s not an active member of group %s", payload.SenderPK, payload.GroupID)
				return true
			}
			nowUnix := m.nowTime().Unix()
			if payload.Generation < g.Generation {
				MemZero(newRootBytes)
				m.mu.Unlock()
				return true
			}

			localVer := g.EffectiveRulesVersion()
			incomingVer := NormalizeRulesVersion(payload.RulesVersion)

			// 1. Reject rules_version 2 -> 1 downgrade before tie-breaking or any state mutation.
			if localVer >= RulesVersionV2 && incomingVer < RulesVersionV2 {
				MemZero(newRootBytes)
				m.mu.Unlock()
				logger.Log("SECRET_GROUP_REKEY_REJECT", "Rejected rules_version downgrade (%d -> %d) for group %s", localVer, incomingVer, payload.GroupID)
				return true
			}

			// 1b. Reject require_env_sig true -> false downgrade before tie-breaking or any state mutation.
			if g.RequireEnvSig && !payload.RequireEnvSig {
				MemZero(newRootBytes)
				m.mu.Unlock()
				logger.Log("SECRET_GROUP_REKEY_REJECT", "Rejected require_env_sig downgrade (true -> false) for group %s", payload.GroupID)
				return true
			}

			// 1c. Reject require_env_sig false -> true unless group is v2 (or upgrading to v2) and sender is local admin.
			if !g.RequireEnvSig && payload.RequireEnvSig {
				if incomingVer < RulesVersionV2 || !isMemberAdminLocked(g, senderClean) {
					MemZero(newRootBytes)
					m.mu.Unlock()
					logger.Log("SECRET_GROUP_REKEY_REJECT", "Rejected unauthorized require_env_sig enable from %s on group %s (rules_v=%d)", senderClean, payload.GroupID, incomingVer)
					return true
				}
			}

			// 2. Validate v1 -> v2 upgrade before tie-breaking.
			isV1ToV2Upgrade := localVer == RulesVersionV1 && incomingVer >= RulesVersionV2
			if isV1ToV2Upgrade {
				if !isMemberAdminLocked(g, senderClean) {
					MemZero(newRootBytes)
					m.mu.Unlock()
					logger.Log("SECRET_GROUP_REKEY_REJECT", "Non-admin %s attempted v1->v2 upgrade on group %s", senderClean, payload.GroupID)
					return true
				}
				resulting := normMembers
				if len(resulting) == 0 {
					resulting = normalizeLocalMembersLocked(g)
					if payload.ExcludedPK != "" {
						delete(resulting, payload.ExcludedPK)
					}
				}
				if countAdmins(resulting) < 1 {
					MemZero(newRootBytes)
					m.mu.Unlock()
					logger.Log("SECRET_GROUP_REKEY_REJECT", "Rejected v1->v2 upgrade leaving zero admins on group %s", payload.GroupID)
					return true
				}
			}

			// 3. Validate v2 governance rules BEFORE tie-breaking / losing-secret archiving / healRekey.
			purePCS := isPurePCSRekeyLocked(g, &payload, normMembers)
			if localVer >= RulesVersionV2 {
				if !purePCS {
					if !isMemberAdminLocked(g, senderClean) {
						MemZero(newRootBytes)
						m.mu.Unlock()
						logger.Log("SECRET_GROUP_REKEY_REJECT", "Non-admin %s attempted governance mutation on v2 group %s", senderClean, payload.GroupID)
						return true
					}
					resulting := normMembers
					if len(resulting) == 0 {
						resulting = normalizeLocalMembersLocked(g)
						if payload.ExcludedPK != "" {
							delete(resulting, payload.ExcludedPK)
						}
					}
					if countAdmins(resulting) < 1 {
						MemZero(newRootBytes)
						m.mu.Unlock()
						logger.Log("SECRET_GROUP_REKEY_REJECT", "Rejected v2 rekey leaving zero active admins on group %s", payload.GroupID)
						return true
					}
				}
			}

			newTopicBytes := DeriveTopicSecret(newRootBytes)
			newTopicHex := hex.EncodeToString(newTopicBytes)
			MemZero(newTopicBytes)

			if payload.Generation == g.Generation {
				if newTopicHex == g.MasterSecretHex || payload.NewMasterSecretHex == g.MasterSecretHex {
					MemZero(newRootBytes)
					m.mu.Unlock()
					return true
				}
				curTS := g.EpochRekeyCreatedAt
				if curTS == 0 {
					curTS = g.EpochStartedAt
				}
				curPK := strings.ToLower(strings.TrimSpace(g.EpochRekeySenderPK))
				// Valid admin v1 -> v2 upgrade preempts same-generation v1 PCS rekeys regardless of CreatedAt.
				incomingWins := isV1ToV2Upgrade ||
					curPK == "" ||
					payload.CreatedAt < curTS ||
					(payload.CreatedAt == curTS && senderClean < curPK)
				if !incomingWins {
					if strings.EqualFold(payload.ExcludedPK, m.pubKeyHex) {
						// Losing concurrent rekey cannot force local departure or mutate state.
						MemZero(newRootBytes)
						m.mu.Unlock()
						return true
					}
					// Archive losing secret + its initial sender chains for grace-window decryption
					// across both local members and incoming payload members.
					losingChains := make(map[string]*SenderChainState, len(g.Members)+len(normMembers)+1)
					addLosingChain := func(pk string) {
						lowPK := strings.ToLower(strings.TrimSpace(pk))
						if lowPK == "" {
							return
						}
						if _, ok := losingChains[lowPK]; ok {
							return
						}
						ck := DeriveInitialSenderChain(newRootBytes, lowPK)
						losingChains[lowPK] = &SenderChainState{
							Generation:  payload.Generation,
							Step:        0,
							ChainKeyHex: hex.EncodeToString(ck),
						}
						MemZero(ck)
					}
					for pk := range g.Members {
						addLosingChain(pk)
					}
					for pk := range normMembers {
						addLosingChain(pk)
					}
					addLosingChain(senderClean)
					MemZero(newRootBytes)
					g.OldSecrets = append(g.OldSecrets, newTopicHex)
					g.GraceSecrets = append(g.GraceSecrets, GraceSecretEntry{
						SecretHex:    newTopicHex,
						SupersededAt: nowUnix,
						SenderChains: losingChains,
					})
					var healRecipients []string
					var healPayload GroupRekeyPayload
					needHealRekey := false
					canMergeAndHeal := localVer < RulesVersionV2 || isMemberAdminLocked(g, m.pubKeyHex)
					if canMergeAndHeal && payload.ExcludedPK == "" && len(normMembers) > 0 {
						addedNewMember := false
						for pk, mem := range normMembers {
							if _, exists := g.Members[pk]; !exists && mem != nil {
								cp := *mem
								g.Members[pk] = &cp
								addedNewMember = true
							}
						}
						if addedNewMember && strings.EqualFold(g.EpochRekeySenderPK, m.pubKeyHex) {
							newSecret := make([]byte, 32)
							if _, err := rand.Read(newSecret); err == nil {
								archiveSecretLocked(g, g.MasterSecretHex, nowUnix)
								g.Generation++
								g.EpochStartedAt = nowUnix
								g.EpochMsgCount = 0
								g.EpochRekeyCreatedAt = nowUnix
								g.EpochRekeySenderPK = strings.ToLower(m.pubKeyHex)
								initEpochRatchetLocked(g, newSecret)
								healRecipients = collectRekeyRecipientsLocked(g, m.pubKeyHex, "")
								healPayload = newGroupRekeyPayloadLocked(g, hex.EncodeToString(newSecret), "", m.pubKeyHex, m.nickname, nowUnix)
								MemZero(newSecret)
								needHealRekey = true
							}
						}
					}
					m.mu.Unlock()
					_ = m.Save()
					if needHealRekey {
						m.notifyGroupUpdate()
						if myPrivBytes, err := hex.DecodeString(m.privKeyHex); err == nil && len(myPrivBytes) == 32 {
							_ = m.distributeRekeyPayload(myPrivBytes, healRecipients, healPayload)
							MemZero(myPrivBytes)
						}
					}
					logger.Log("SECRET_GROUP_REKEY_TIEBREAK_LOSE", "Group %s kept Gen %d from %s over %s", payload.GroupID, g.Generation, curPK, senderClean)
					return true
				}
			}
			if strings.EqualFold(payload.ExcludedPK, m.pubKeyHex) {
				MemZero(newRootBytes)
				m.mu.Unlock()
				_ = m.leaveGroupInternal(payload.GroupID, true)
				return true
			}
			if g.MasterSecretHex != "" && g.MasterSecretHex != newTopicHex {
				archiveSecretLocked(g, g.MasterSecretHex, nowUnix)
			}
			g.Generation = payload.Generation
			if incomingVer >= RulesVersionV2 && g.EffectiveRulesVersion() < incomingVer {
				g.RulesVersion = incomingVer
			}
			if payload.RequireEnvSig && !g.RequireEnvSig {
				g.RequireEnvSig = true
			}
			epochStart := nowUnix
			if payload.CreatedAt > 0 && payload.CreatedAt < epochStart {
				epochStart = payload.CreatedAt
			}
			g.EpochStartedAt = epochStart
			g.EpochMsgCount = 0
			g.EpochRekeyCreatedAt = payload.CreatedAt
			g.EpochRekeySenderPK = senderClean

			if pTitle := strings.TrimSpace(payload.Title); pTitle != "" {
				if g.EffectiveRulesVersion() < RulesVersionV2 || isMemberAdminLocked(g, senderClean) {
					g.Title = pTitle
				}
			}

			hasLocalOnlyMember := false
			if g.EffectiveRulesVersion() >= RulesVersionV2 {
				if len(normMembers) > 0 {
					if !purePCS || isV1ToV2Upgrade {
						g.Members = normMembers
					}
				} else if payload.ExcludedPK != "" {
					delete(g.Members, payload.ExcludedPK)
				}
			} else if payload.ExcludedPK != "" {
				delete(g.Members, payload.ExcludedPK)
				if len(normMembers) > 0 {
					g.Members = normMembers
				}
			} else if len(normMembers) > 0 {
				for pk := range g.Members {
					if _, inPayload := normMembers[strings.ToLower(strings.TrimSpace(pk))]; !inPayload {
						hasLocalOnlyMember = true
						break
					}
				}
				for pk, mem := range normMembers {
					if mem != nil {
						cp := *mem
						g.Members[pk] = &cp
					}
				}
			}
			initEpochRatchetLocked(g, newRootBytes)
			MemZero(newRootBytes)
			if payload.IsPQC {
				g.IsPQC = true
			}
			var healRecipients []string
			var healPayload GroupRekeyPayload
			needHealRekey := false
			if hasLocalOnlyMember && (g.EffectiveRulesVersion() < RulesVersionV2 || isMemberAdminLocked(g, m.pubKeyHex)) {
				newSecret := make([]byte, 32)
				if _, err := rand.Read(newSecret); err == nil {
					archiveSecretLocked(g, g.MasterSecretHex, nowUnix)
					g.Generation++
					g.EpochStartedAt = nowUnix
					g.EpochMsgCount = 0
					g.EpochRekeyCreatedAt = nowUnix
					g.EpochRekeySenderPK = strings.ToLower(m.pubKeyHex)
					initEpochRatchetLocked(g, newSecret)
					healRecipients = collectRekeyRecipientsLocked(g, m.pubKeyHex, "")
					healPayload = newGroupRekeyPayloadLocked(g, hex.EncodeToString(newSecret), "", m.pubKeyHex, m.nickname, nowUnix)
					MemZero(newSecret)
					needHealRekey = true
				}
			}
			m.mu.Unlock()

			_ = m.Save()
			m.notifyGroupUpdate()
			if needHealRekey {
				if myPrivBytes, err := hex.DecodeString(m.privKeyHex); err == nil && len(myPrivBytes) == 32 {
					_ = m.distributeRekeyPayload(myPrivBytes, healRecipients, healPayload)
					MemZero(myPrivBytes)
				}
			}
			logger.Log("SECRET_GROUP_REKEY", "Group %s received rekey to Generation %d (excluded %s, rules_v=%d)", payload.GroupID, payload.Generation, payload.ExcludedPK, incomingVer)
			return true
		}
	}

	if !strings.Contains(contentStr, InvitePayloadType) && !strings.Contains(contentStr, InvitePayloadTypeV2) {
		return false
	}

	var payload GroupInvitePayload
	if err := json.Unmarshal(rawContent, &payload); err != nil {
		logger.Log("SECRET_GROUP_INVITE_ERR", "Failed to unmarshal GroupInvitePayload: %v", err)
		return false
	}

	payload.GroupID = strings.ToLower(strings.TrimSpace(payload.GroupID))
	payload.InviterPK = strings.ToLower(strings.TrimSpace(payload.InviterPK))
	payload.CreatedBy = strings.ToLower(strings.TrimSpace(payload.CreatedBy))
	payload.MasterSecretHex = strings.ToLower(strings.TrimSpace(payload.MasterSecretHex))

	if (payload.Type != InvitePayloadType && payload.Type != InvitePayloadTypeV2) || payload.GroupID == "" || payload.MasterSecretHex == "" {
		logger.Log("SECRET_GROUP_INVITE_ERR", "Malformed invite payload: type=%s, group_id=%s, secret_len=%d", payload.Type, payload.GroupID, len(payload.MasterSecretHex))
		return false
	}

	inviteRulesVer := RulesVersionV1
	if payload.Type == InvitePayloadTypeV2 {
		if payload.RulesVersion != 0 && payload.RulesVersion < RulesVersionV2 {
			logger.Log("SECRET_GROUP_INVITE_REJECT", "Invalid v2 invite rules_version %d for group %s", payload.RulesVersion, payload.GroupID)
			return true
		}
		inviteRulesVer = RulesVersionV2
		if payload.RulesVersion > RulesVersionV2 {
			inviteRulesVer = payload.RulesVersion
		}
	} else if payload.RulesVersion >= RulesVersionV2 {
		inviteRulesVer = payload.RulesVersion
	}

	if authSenderPK == "" || rumorAuthorPK == "" || authSenderPK != rumorAuthorPK || payload.InviterPK == "" || payload.InviterPK != authSenderPK {
		logger.Log("SECRET_GROUP_INVITE_REJECT", "Invite sender mismatch for group %s (auth=%s rumor=%s inviter=%s)", payload.GroupID, authSenderPK, rumorAuthorPK, payload.InviterPK)
		return true
	}

	if decodedSecret, decErr := hex.DecodeString(payload.MasterSecretHex); decErr != nil || len(decodedSecret) != 32 {
		logger.Log("SECRET_GROUP_INVITE_REJECT", "Invalid invite master secret for group %s", payload.GroupID)
		return true
	}

	normInviteMembers, normInvErr := normalizeAndValidateMembers(payload.Members)
	if normInvErr != nil {
		logger.Log("SECRET_GROUP_INVITE_REJECT", "Invalid invite members for group %s: %v", payload.GroupID, normInvErr)
		return true
	}
	if inviteRulesVer >= RulesVersionV2 {
		if len(normInviteMembers) == 0 {
			logger.Log("SECRET_GROUP_INVITE_REJECT", "v2 invite missing members for group %s", payload.GroupID)
			return true
		}
		invMem, ok := normInviteMembers[payload.InviterPK]
		if !ok || invMem == nil || invMem.Role != "admin" {
			logger.Log("SECRET_GROUP_INVITE_REJECT", "v2 invite inviter %s is not an admin for group %s", payload.InviterPK, payload.GroupID)
			return true
		}
		if countAdmins(normInviteMembers) < 1 {
			logger.Log("SECRET_GROUP_INVITE_REJECT", "v2 invite has no admins for group %s", payload.GroupID)
			return true
		}
	}

	isPQCGroup := payload.IsPQC || (len(isPQC) > 0 && isPQC[0])

	inviteTS := payload.CreatedAt
	if inviteTS <= 0 {
		inviteTS = rumor.CreatedAt
	}

	// Resolve inviter display name BEFORE acquiring m.mu.Lock to avoid AB-BA deadlock with client contacts
	m.mu.RLock()
	resolveFn := m.resolveNickFn
	m.mu.RUnlock()

	inviterDisplay := strings.TrimSpace(payload.InviterNick)
	if inviterDisplay == "" && resolveFn != nil && payload.InviterPK != "" {
		inviterDisplay = resolveFn(payload.InviterPK)
	}
	if inviterDisplay == "" || strings.EqualFold(inviterDisplay, payload.InviterPK) {
		if len(payload.InviterPK) >= 8 {
			inviterDisplay = payload.InviterPK[:8]
		} else {
			inviterDisplay = "Member"
		}
	}

	groupTitle := strings.TrimSpace(payload.Title)
	if groupTitle == "" {
		groupTitle = "Secret Group"
	}

	now := m.nowTime().Unix()
	welcomeTS := inviteTS
	if welcomeTS <= 0 {
		welcomeTS = now
	}
	if welcomeTS > 0 {
		welcomeTS--
	}
	welcomeMsg := &GroupMessage{
		ID:         fmt.Sprintf("invite_%s_%d", payload.GroupID, now),
		GroupID:    payload.GroupID,
		SenderPK:   payload.InviterPK,
		SenderNick: inviterDisplay,
		Text:       fmt.Sprintf("✉️ Invitation to secret group '%s' from %s", groupTitle, inviterDisplay),
		Timestamp:  welcomeTS,
		IsSelf:     false,
	}

	m.mu.Lock()
	if leftTS, wasLeft := m.leftGroups[payload.GroupID]; wasLeft {
		if inviteTS <= leftTS {
			m.mu.Unlock()
			logger.Log("SECRET_GROUP_INVITE", "Suppressing replayed invite for left group %s (invite created=%d <= left=%d)", payload.GroupID, inviteTS, leftTS)
			return true // Handled and suppressed
		}
		// Fresh invite created after leaving
		delete(m.leftGroups, payload.GroupID)
		_ = m.saveLeftGroupsLocked()
	}

	if g, exists := m.groups[payload.GroupID]; exists {
		if g.EffectiveRulesVersion() >= RulesVersionV2 && inviteRulesVer < RulesVersionV2 {
			m.mu.Unlock()
			logger.Log("SECRET_GROUP_INVITE_REJECT", "Rejected downgrade invite (rules_version=%d) for v2 group %s", inviteRulesVer, payload.GroupID)
			return true
		}
		if g.RequireEnvSig && !payload.RequireEnvSig {
			m.mu.Unlock()
			logger.Log("SECRET_GROUP_INVITE_REJECT", "Rejected require_env_sig downgrade invite for group %s", payload.GroupID)
			return true
		}
		if isPQCGroup && !g.IsPQC {
			g.IsPQC = true
			m.mu.Unlock()
			_ = m.Save()
			m.notifyGroupUpdate()
			return true
		}
		m.mu.Unlock()
		return true // already joined
	}

	members := cloneMembersLocked(normInviteMembers)
	if members == nil {
		members = make(map[string]*GroupMember)
	}
	if _, ok := members[payload.InviterPK]; !ok && payload.InviterPK != "" {
		members[payload.InviterPK] = &GroupMember{
			PubKey:   payload.InviterPK,
			Nick:     inviterDisplay,
			JoinedAt: payload.CreatedAt,
			Role:     "admin",
		}
	}
	lowSelfPK := strings.ToLower(strings.TrimSpace(m.pubKeyHex))
	if _, ok := members[lowSelfPK]; !ok && lowSelfPK != "" {
		members[lowSelfPK] = &GroupMember{
			PubKey:   lowSelfPK,
			Nick:     m.nickname,
			JoinedAt: now,
			Role:     "member",
		}
	}

	createdBy := payload.CreatedBy
	if createdBy == "" {
		createdBy = payload.InviterPK
	}
	storedRulesVer := 0
	if inviteRulesVer >= RulesVersionV2 {
		storedRulesVer = inviteRulesVer
	}

	g := &SecretGroup{
		ID:              payload.GroupID,
		Title:           groupTitle,
		MasterSecretHex: payload.MasterSecretHex,
		Generation:      payload.Generation,
		RulesVersion:    storedRulesVer,
		RequireEnvSig:   inviteRulesVer >= RulesVersionV2 && payload.RequireEnvSig,
		SenderChains:    cloneSenderChainsLocked(payload.SenderChains),
		CreatedAt:       payload.CreatedAt,
		CreatedBy:       createdBy,
		IsPQC:           isPQCGroup,
		LastMessageTS:   now,
		UnreadCount:     1,
		Members:         members,
		Messages:        []*GroupMessage{welcomeMsg},
	}
	m.groups[payload.GroupID] = g
	onInv := m.onInviteJoinedFn
	m.mu.Unlock()

	_ = m.Save()
	m.notifyGroupUpdate()
	m.notifyMessage(welcomeMsg)
	if onInv != nil {
		ts := inviteTS
		if ts <= 0 {
			ts = now
		}
		go onInv(payload.GroupID, groupTitle, payload.InviterPK, inviterDisplay, ts)
	}
	logger.Log("SECRET_GROUP_JOIN", "Joined secret group %s (%q) via invite from %s", payload.GroupID, groupTitle, payload.InviterPK[:min(8, len(payload.InviterPK))])
	return true
}

// SendMessage encrypts and publishes a text message to the secret group's current epoch topic.
func (m *Manager) SendMessage(groupID, text string) (*GroupMessage, error) {
	return m.SendMessageWithReply(groupID, text, nil)
}

// SendMessageWithReply encrypts and publishes a text message with an optional authenticated ReplyQuote.
func (m *Manager) SendMessageWithReply(groupID, text string, replyTo *ReplyQuote) (*GroupMessage, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return nil, errors.New("message cannot be empty")
	}

	nowTime := m.nowTime()
	now := nowTime.Unix()

	m.mu.Lock()
	g, ok := m.groups[groupID]
	if !ok {
		m.mu.Unlock()
		return nil, errors.New("group not found")
	}

	var wireReply *ReplyQuote
	if replyTo != nil {
		verified := VerifyReplyQuoteAgainstLocal(replyTo, g.Messages)
		if verified != nil {
			verified.Mismatch = false // never send local-only flag on wire
			wireReply = verified
		}
	}

	envelope := EncryptedGroupEnvelope{
		Version:    1,
		GroupID:    groupID,
		SenderPK:   m.pubKeyHex,
		SenderNick: m.nickname,
		Seq:        uint64(nowTime.UnixNano()),
		Timestamp:  now,
		Type:       "text",
		Content:    text,
		ReplyTo:    wireReply,
	}

	encrypted, epochTopic, err := signAndEncryptGroupEnvelopeLocked(g, m.pubKeyHex, m.privKeyHex, &envelope, nowTime)
	m.mu.Unlock()
	if err != nil {
		return nil, fmt.Errorf("encryption error: %w", err)
	}

	contentB64 := base64.StdEncoding.EncodeToString(encrypted)

	ev, err := createSignedEphemeralEventAt(KindSecretGroupMessage, [][]string{
		{"t", epochTopic},
	}, contentB64, now)
	if err != nil {
		return nil, fmt.Errorf("failed to create ephemeral event: %w", err)
	}

	if m.publishEventFn != nil {
		if err := m.publishEventFn(ev); err != nil {
			return nil, fmt.Errorf("failed to broadcast message: %w", err)
		}
	}

	msg := &GroupMessage{
		ID:         ev.ID,
		GroupID:    groupID,
		SenderPK:   m.pubKeyHex,
		SenderNick: m.nickname,
		Text:       text,
		Timestamp:  now,
		ReplyTo:    wireReply,
		IsSelf:     true,
	}

	m.mu.Lock()
	m.seenMsgIDs[ev.ID] = true
	alreadyPresent := false
	for _, existing := range g.Messages {
		if existing.ID == msg.ID {
			alreadyPresent = true
			break
		}
	}
	if !alreadyPresent {
		g.Messages = append(g.Messages, msg)
		g.LastMessageTS = msg.Timestamp
		g.EpochMsgCount++
	}
	m.mu.Unlock()

	m.notifyMessage(msg)
	if !alreadyPresent {
		_ = m.Save()
		_, _ = m.MaybePeriodicRekey(groupID)
	}
	return msg, nil
}

// streamFileSHA256 computes the hex SHA-256 digest and byte size of filePath via streaming I/O
// without loading the whole file into memory.
func streamFileSHA256(filePath string) (string, int64, error) {
	f, err := os.Open(filePath)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()

	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return "", 0, err
	}
	return hex.EncodeToString(h.Sum(nil)), n, nil
}

// streamCopyFile copies srcPath to dstPath via streaming I/O with bounded memory,
// using os.SameFile + atomic temp-rename to prevent self-truncation on symlinks or
// case-insensitive filesystems, and preserves OS quarantine attributes on dstPath.
func streamCopyFile(srcPath, dstPath string, perm os.FileMode) error {
	srcInfo, err := os.Stat(srcPath)
	if err != nil {
		return err
	}
	if dstInfo, statErr := os.Stat(dstPath); statErr == nil && os.SameFile(srcInfo, dstInfo) {
		_ = media.ApplyOSQuarantine(dstPath)
		return nil
	}
	in, err := os.Open(srcPath)
	if err != nil {
		return err
	}
	defer in.Close()

	dstDir := filepath.Dir(dstPath)
	tmpFile, err := os.CreateTemp(dstDir, ".voq-sg-copy-*")
	if err != nil {
		return err
	}
	tmpPath := tmpFile.Name()
	cleanupTmp := true
	defer func() {
		if cleanupTmp {
			_ = os.Remove(tmpPath)
		}
	}()

	if _, err := io.Copy(tmpFile, in); err != nil {
		_ = tmpFile.Close()
		return err
	}
	if err := tmpFile.Chmod(perm); err != nil {
		_ = tmpFile.Close()
		return err
	}
	if err := tmpFile.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, dstPath); err != nil {
		return err
	}
	cleanupTmp = false
	_ = media.ApplyOSQuarantine(dstPath)
	return nil
}

// SendFile uploads a file through the unified E2E streaming media pipeline (Blossom with
// Stall Watchdog, Multi-Block v=3, and Kind 30101 relay fallback) when configured, then publishes
// an encrypted, Schnorr-signed Kind 42 file notice carrying MediaURL and a <= 5.5 KiB preview thumbnail.
// When no unified media transport is configured (legacy standalone tests), falls back to legacy stream chunks.
func (m *Manager) SendFile(groupID, filePath string, onProgress func(sent, total int64)) (*GroupMessage, error) {
	fi, err := os.Stat(filePath)
	if err != nil {
		return nil, fmt.Errorf("cannot stat file: %w", err)
	}
	if fi.IsDir() {
		return nil, errors.New("cannot send directory")
	}
	fileSize := fi.Size()
	if fileSize <= 0 {
		return nil, errors.New("cannot send empty file")
	}

	m.mu.RLock()
	g, ok := m.groups[groupID]
	if !ok {
		m.mu.RUnlock()
		return nil, errors.New("group not found")
	}
	secBytes, _ := hex.DecodeString(g.MasterSecretHex)
	uploadFn := m.uploadMediaFn
	m.mu.RUnlock()

	// 1. Streaming SHA-256 digest without buffering whole file into RAM.
	shaHex, hashedSize, err := streamFileSHA256(filePath)
	if err != nil {
		return nil, fmt.Errorf("cannot hash file: %w", err)
	}
	if hashedSize > 0 {
		fileSize = hashedSize
	}

	randID := make([]byte, 16)
	_, _ = rand.Read(randID)
	streamID := hex.EncodeToString(randID)
	fileName := filepath.Base(filePath)

	// Generate bounded <= 5.5 KiB thumbnail preview only for reasonable image files.
	thumbB64 := generateImageThumbnailFromFile(filePath, fileName, fileSize)

	var streamKeyHex string
	var mediaURL string

	if uploadFn != nil {
		// Unified streaming E2E media pipeline (Blossom / Multi-Block v=3 / Kind 30101 fallback).
		upTimeout := media.CalculateUploadTimeout(fileSize) * 3
		if upTimeout < 2*time.Minute {
			upTimeout = 2 * time.Minute
		}
		ctx, cancel := context.WithTimeout(context.Background(), upTimeout)
		uploadedURL, upErr := uploadFn(ctx, "sg_"+streamID, filePath, fileName, fileSize, onProgress)
		cancel()
		if upErr != nil {
			return nil, fmt.Errorf("media upload failed: %w", upErr)
		}
		if strings.TrimSpace(uploadedURL) == "" {
			return nil, errors.New("media upload returned empty URL")
		}
		mediaURL = strings.TrimSpace(uploadedURL)
	} else {
		// Legacy standalone path (only when no unified media transport is injected).
		fileData, readErr := os.ReadFile(filePath)
		if readErr != nil {
			return nil, fmt.Errorf("cannot read file: %w", readErr)
		}
		streamKeyBytes := make([]byte, 32)
		_, _ = rand.Read(streamKeyBytes)
		streamKeyHex = hex.EncodeToString(streamKeyBytes)

		streamTopic := ComputeStreamTopic(secBytes, streamID)
		epochTopic := ComputeCurrentEpochTopic(secBytes)

		const chunkSize = 16 * 1024
		totalChunks := (len(fileData) + chunkSize - 1) / chunkSize

		m.streamMu.Lock()
		if _, ok := m.streamChunks[streamID]; !ok {
			m.streamChunks[streamID] = make(map[int][]byte)
		}
		m.streamMu.Unlock()

		for i := 0; i < totalChunks; i++ {
			start := i * chunkSize
			end := start + chunkSize
			if end > len(fileData) {
				end = len(fileData)
			}
			chunk := fileData[start:end]

			encChunk, err := EncryptGroupPayload(streamKeyBytes, chunk)
			if err != nil {
				return nil, err
			}

			m.streamMu.Lock()
			m.streamChunks[streamID][i] = encChunk
			m.streamMu.Unlock()

			b64Data := base64.StdEncoding.EncodeToString(encChunk)
			tags := [][]string{
				{"t", epochTopic},
				{"t", streamTopic},
				{"stream_id", streamID},
				{"idx", strconv.Itoa(i)},
				{"total", strconv.Itoa(totalChunks)},
			}

			ev, err := createSignedEphemeralEvent(KindSecretGroupMessage, tags, b64Data)
			if err == nil && m.publishEventFn != nil {
				_ = m.publishEventFn(ev)
			}

			if onProgress != nil {
				onProgress(int64(end), fileSize)
			}
			time.Sleep(10 * time.Millisecond) // smooth flow to avoid flooding
		}
	}

	// 3. Announce file notice in group chat
	fileNotice := &FileAttachmentNotice{
		StreamID:     streamID,
		FileName:     fileName,
		FileSize:     fileSize,
		SHA256:       shaHex,
		StreamKeyHex: streamKeyHex,
		LocalPath:    filePath,
		ThumbB64:     thumbB64,
		MediaURL:     mediaURL,
	}

	// Network envelope sent to peers: omit LocalPath so sender's local path is not leaked
	netNotice := &FileAttachmentNotice{
		StreamID:     streamID,
		FileName:     fileName,
		FileSize:     fileSize,
		SHA256:       shaHex,
		StreamKeyHex: streamKeyHex,
		ThumbB64:     thumbB64,
		MediaURL:     mediaURL,
	}

	fileNoticeCopy := *fileNotice
	m.streamMu.Lock()
	m.streamMetas[streamID] = &fileNoticeCopy
	m.streamMu.Unlock()

	nowTime := m.nowTime()
	now := nowTime.Unix()

	envelope := EncryptedGroupEnvelope{
		Version:    1,
		GroupID:    groupID,
		SenderPK:   m.pubKeyHex,
		SenderNick: m.nickname,
		Seq:        uint64(nowTime.UnixNano()),
		Timestamp:  now,
		Type:       "file",
		Content:    fmt.Sprintf("📎 File sent: %s (%s)", fileName, FormatFileSize(fileSize)),
		File:       netNotice,
	}

	m.mu.Lock()
	g2, ok2 := m.groups[groupID]
	if !ok2 {
		m.mu.Unlock()
		return nil, errors.New("group not found")
	}
	encrypted, epochTopic, err := signAndEncryptGroupEnvelopeLocked(g2, m.pubKeyHex, m.privKeyHex, &envelope, nowTime)
	m.mu.Unlock()
	if err != nil {
		return nil, fmt.Errorf("encryption error: %w", err)
	}
	contentB64 := base64.StdEncoding.EncodeToString(encrypted)

	ev, err := createSignedEphemeralEventAt(KindSecretGroupMessage, [][]string{
		{"t", epochTopic},
	}, contentB64, now)
	if err != nil {
		return nil, err
	}
	if m.publishEventFn != nil {
		_ = m.publishEventFn(ev)
	}

	msg := &GroupMessage{
		ID:         ev.ID,
		GroupID:    groupID,
		SenderPK:   m.pubKeyHex,
		SenderNick: m.nickname,
		Text:       envelope.Content,
		Timestamp:  now,
		Attachment: fileNotice,
		IsSelf:     true,
	}

	m.mu.Lock()
	m.seenMsgIDs[ev.ID] = true
	alreadyPresent := false
	for _, existing := range g2.Messages {
		if existing.ID == msg.ID {
			alreadyPresent = true
			break
		}
	}
	if !alreadyPresent {
		g2.Messages = append(g2.Messages, msg)
		g2.LastMessageTS = msg.Timestamp
	}
	m.mu.Unlock()

	if !alreadyPresent {
		_ = m.Save()
	}

	m.notifyMessage(msg)
	return msg, nil
}

// DownloadFile downloads a unified MediaURL attachment (or reassembles a legacy stream-chunk file)
// and saves it to saveDir after SHA-256 verification.
func (m *Manager) DownloadFile(groupID, streamID, saveDir string) (string, error) {
	var (
		metaCopy     FileAttachmentNotice
		hasMeta      bool
		senderPK     string
		matchedMsgID string
	)

	// 1. Resolve attachment metadata and authenticated senderPK together from the target group's
	//    messages FIRST so an untrusted member in another group (or reusing a StreamID in global
	//    streamMetas) cannot hijack a trusted contact's attachment or elevate trust tier.
	m.mu.RLock()
	downloadFn := m.downloadMediaFn
	if g, ok := m.groups[groupID]; ok && g != nil {
		for _, msg := range g.Messages {
			if msg != nil && msg.Attachment != nil && msg.Attachment.StreamID == streamID {
				metaCopy = *msg.Attachment
				hasMeta = true
				senderPK = msg.SenderPK
				matchedMsgID = msg.ID
				break
			}
		}
	}
	m.mu.RUnlock()

	m.streamMu.Lock()
	chunks, hasChunks := m.streamChunks[streamID]
	if !hasMeta {
		if sm, ok := m.streamMetas[streamID]; ok && sm != nil {
			metaCopy = *sm
			hasMeta = true
		}
	}
	m.streamMu.Unlock()

	if !hasMeta {
		return "", errors.New("stream data not ready or incomplete")
	}

	absSaveDir, err := filepath.Abs(saveDir)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(absSaveDir, 0755); err != nil {
		return "", err
	}

	safeName := media.SanitizeFilename(metaCopy.FileName)
	if strings.TrimSpace(metaCopy.FileName) == "" || safeName == "attachment" {
		safeStream := media.SanitizeFilename(streamID)
		if safeStream == "" || safeStream == "attachment" {
			safeStream = "download"
		}
		safeName = "file_" + safeStream
	}
	outPath := filepath.Join(absSaveDir, safeName)
	absOut, err := filepath.Abs(outPath)
	if err != nil {
		return "", err
	}
	rel, err := filepath.Rel(absSaveDir, absOut)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return "", errors.New("unsafe output path")
	}
	outPath = absOut

	// Unified streaming E2E media path (Blossom / Multi-Block v=3 / Sub-12KB Range / Kind 30101).
	if strings.TrimSpace(metaCopy.MediaURL) != "" {
		if downloadFn == nil {
			return "", errors.New("media download transport not configured")
		}
		mediaURL := strings.TrimSpace(metaCopy.MediaURL)
		if !media.IsNostrMediaURL(mediaURL) && !media.IsBlossomMediaURL(mediaURL) {
			return "", errors.New("unencrypted or unsupported media URL rejected")
		}

		// If URL fragment embeds original SHA-256 (`x`), verify it matches the signed FileAttachmentNotice.SHA256.
		if metaCopy.SHA256 != "" {
			var urlOrigSHA string
			if media.IsNostrMediaURL(mediaURL) {
				if rRef, pErr := media.ParseNostrMediaURL(mediaURL); pErr == nil && rRef != nil {
					urlOrigSHA = rRef.OriginalX
				}
			} else if mRef, pErr := media.ParseMediaURLWithFragment(mediaURL); pErr == nil && mRef != nil {
				urlOrigSHA = mRef.OriginalX
			}
			if urlOrigSHA != "" && !strings.EqualFold(urlOrigSHA, metaCopy.SHA256) {
				return "", errors.New("file checksum mismatch between signed notice and media URL")
			}
		}

		dlTimeout := media.CalculateUploadTimeout(metaCopy.FileSize)
		if dlTimeout < 2*time.Minute {
			dlTimeout = 2 * time.Minute
		}
		ctx, cancel := context.WithTimeout(context.Background(), dlTimeout)
		dlPath, verifiedOrigSHA, err := downloadFn(ctx, mediaURL, senderPK)
		cancel()
		if err != nil {
			return "", err
		}

		if metaCopy.SHA256 != "" {
			if verifiedOrigSHA != "" {
				if !strings.EqualFold(verifiedOrigSHA, metaCopy.SHA256) {
					return "", errors.New("file checksum mismatch, download corrupted")
				}
			} else {
				actualSHA, _, hashErr := streamFileSHA256(dlPath)
				if hashErr != nil {
					return "", fmt.Errorf("failed to verify downloaded file checksum: %w", hashErr)
				}
				if !strings.EqualFold(actualSHA, metaCopy.SHA256) {
					return "", errors.New("file checksum mismatch, download corrupted")
				}
			}
		}

		// Enforce CDR/extension alignment: prevent a malicious notice from pairing a benign
		// MediaURL#name=notes.txt (which passed CDR) with a dangerous FileAttachmentNotice.FileName
		// (e.g. update.command, macro.docm, payload.html, spoofed image extension).
		if fHead, openErr := os.Open(dlPath); openErr == nil {
			headBuf := make([]byte, 8192)
			nHead, _ := io.ReadFull(fHead, headBuf)
			_ = fHead.Close()
			cls := media.ClassifyBytes(headBuf[:nHead], safeName)
			dlExt := strings.ToLower(filepath.Ext(dlPath))
			outExt := strings.ToLower(filepath.Ext(safeName))
			if cls.ExtensionRisk || cls.IsExecutable || cls.IsActiveWeb || cls.Spoofed ||
				(cls.Kind == media.KindOfficeZIP && dlExt != outExt) {
				if dlExt == "" || dlExt != outExt {
					return "", fmt.Errorf("attachment filename %q rejected by content security policy", safeName)
				}
			}
		}

		if err := streamCopyFile(dlPath, outPath, 0644); err != nil {
			return "", err
		}

		m.mu.Lock()
		if g, ok := m.groups[groupID]; ok {
			for _, msg := range g.Messages {
				if msg != nil && msg.Attachment != nil && msg.Attachment.StreamID == streamID &&
					(matchedMsgID == "" || msg.ID == matchedMsgID) {
					msg.Attachment.FileName = safeName
					msg.Attachment.LocalPath = outPath
				}
			}
		}
		m.mu.Unlock()
		m.streamMu.Lock()
		if sm, ok := m.streamMetas[streamID]; ok && sm != nil && sm.MediaURL == metaCopy.MediaURL {
			sm.FileName = safeName
			sm.LocalPath = outPath
		}
		m.streamMu.Unlock()
		_ = m.Save()
		return outPath, nil
	}

	// Legacy streamChunks reassembly path for older Secret Group file notices without MediaURL.
	if !hasChunks {
		return "", errors.New("stream data not ready or incomplete")
	}

	keyBytes, err := hex.DecodeString(metaCopy.StreamKeyHex)
	if err != nil {
		return "", errors.New("invalid stream key")
	}

	const chunkSize = 16 * 1024
	if metaCopy.FileSize <= 0 {
		return "", errors.New("invalid stream file size")
	}
	totalChunks := int((metaCopy.FileSize + chunkSize - 1) / chunkSize)
	if len(chunks) < totalChunks {
		return "", fmt.Errorf("download in progress (%d of %d chunks)", len(chunks), totalChunks)
	}

	var assembled []byte
	for i := 0; i < totalChunks; i++ {
		encChunk, ok := chunks[i]
		if !ok {
			return "", fmt.Errorf("missing chunk %d", i)
		}
		plain, err := DecryptGroupPayload(keyBytes, encChunk)
		if err != nil {
			return "", fmt.Errorf("failed to decrypt chunk %d: %w", i, err)
		}
		assembled = append(assembled, plain...)
	}

	// Verify SHA256
	h := sha256.Sum256(assembled)
	actualSHA := hex.EncodeToString(h[:])
	if !strings.EqualFold(actualSHA, metaCopy.SHA256) {
		return "", errors.New("file checksum mismatch, download corrupted")
	}

	if err := os.WriteFile(outPath, assembled, 0644); err != nil {
		return "", err
	}
	_ = media.ApplyOSQuarantine(outPath)

	m.mu.Lock()
	if g, ok := m.groups[groupID]; ok {
		for _, msg := range g.Messages {
			if msg != nil && msg.Attachment != nil && msg.Attachment.StreamID == streamID &&
				(matchedMsgID == "" || msg.ID == matchedMsgID) {
				msg.Attachment.FileName = safeName
				msg.Attachment.LocalPath = outPath
			}
		}
	}
	m.mu.Unlock()
	m.streamMu.Lock()
	if sm, ok := m.streamMetas[streamID]; ok && sm != nil && sm.SHA256 == metaCopy.SHA256 {
		sm.FileName = safeName
		sm.LocalPath = outPath
	}
	m.streamMu.Unlock()
	_ = m.Save()
	return outPath, nil
}

// PublishVoicePacket pushes local microphone PCM audio into the 120ms FIFO send buffer.
func (m *Manager) PublishVoicePacket(pcm []byte) error {
	m.mu.RLock()
	sess := m.activeVoice
	m.mu.RUnlock()
	if sess == nil || !sess.IsConnected || sess.IsMuted {
		return nil
	}

	sess.PushMicrophonePCM(pcm)
	return nil
}

// JoinVoice starts or switches to a secret group voice session.
// JoinVoice connects the user to the secret group's voice room.
func (m *Manager) JoinVoice(groupID string) (*GroupVoiceSession, error) {
	return m.JoinVoiceWithOptions(groupID, false)
}

// JoinVoiceWithOptions connects the user to the voice room with optional forced Codec2.
func (m *Manager) JoinVoiceWithOptions(groupID string, forceCodec2 bool) (*GroupVoiceSession, error) {
	m.mu.Lock()
	g, ok := m.groups[groupID]
	if !ok {
		m.mu.Unlock()
		return nil, errors.New("group not found")
	}

	// Disconnect existing voice if active
	if m.activeVoice != nil {
		m.activeVoice.Close()
		m.activeVoice = nil
	}

	secBytes, err := hex.DecodeString(g.MasterSecretHex)
	if err != nil {
		m.mu.Unlock()
		return nil, errors.New("invalid master secret")
	}

	sess, err := NewGroupVoiceSession(g.ID, g.Title, secBytes, m.nickname, m.pubKeyHex)
	if err != nil {
		m.mu.Unlock()
		return nil, err
	}
	sess.IsPQC = g.IsPQC
	if m.isTorActiveFn != nil && m.isTorActiveFn() {
		// Tor participant: same Opus 16kHz stream as everyone else, only a deeper Tor jitter cushion.
		sess.IsTor = true
	}
	if forceCodec2 {
		// Explicit Codec2 requested by the user: lock into Codec2 vocoder.
		sess.SetForcedCodec(true)
		sess.InitialForcedCodec = true
	}
	if m.preferredScramblerMode != "" && m.preferredScramblerMode != voice.ScramblerOff {
		sess.SetScramblerMode(m.preferredScramblerMode)
	}

	sess.OnConstrained = func(reason string) {
		m.BroadcastVoiceRoomConstrained(g.ID, reason)
	}

	sess.OnStateChange = func(st VoiceRoomState) {
		if m.onVoiceStateFn != nil {
			m.onVoiceStateFn(st)
		}
	}

	// Enable multi-platform simulcast on Clearnet so Android/mobile (ADPCM) and Desktop (Opus)
	// and Tor (Codec2) seamlessly hear each other without silence or codec incompatibility.
	sess.SimulcastEnabled = true
	sess.OnTransmitSimulcastVoiceEvent = func(codec string, encryptedPayload []byte, primary, backup, dual string) error {
		tags := [][]string{
			{"t", sess.Topic},
			{"s", sess.SpeakerID},
			{"c", codec},
		}
		if sess.Nick != "" {
			tags = append(tags, []string{"nick", sess.Nick})
		}
		if sess.PubKey != "" {
			tags = append(tags, []string{"p", sess.PubKey})
		}
		netTag := "clearnet"
		if sess.IsTor || (m.isTorActiveFn != nil && m.isTorActiveFn()) {
			netTag = "tor"
		}
		tags = append(tags, []string{"net", netTag})
		if primary != "" && backup != "" {
			tags = append(tags, []string{"route", primary, backup})
		}
		contentB64 := base64.StdEncoding.EncodeToString(encryptedPayload)
		ev, err := createSignedEphemeralEvent(KindSecretGroupVoice, tags, contentB64)
		if err != nil {
			return err
		}

		if m.sendVoiceAudioFn != nil {
			m.sendVoiceAudioFn(ev, primary, backup, dual)
			return nil
		}
		if m.publishEventFn != nil {
			return m.publishEventFn(ev)
		}
		return nil
	}

	sess.OnTransmitVoiceEvent = func(encryptedPayload []byte, primary, backup, dual string) error {
		sess.mu.RLock()
		cName := sess.currentTxCodecLocked()
		sess.mu.RUnlock()
		return sess.OnTransmitSimulcastVoiceEvent(cName, encryptedPayload, primary, backup, dual)
	}

	var initialRoutePrimary, initialRouteBackup string
	isHost := (g.CreatedBy == "" || strings.EqualFold(g.CreatedBy, m.pubKeyHex))
	if !isHost && m.roomRoutes != nil && m.roomRoutes[g.ID] != nil {
		cachedRoute := m.roomRoutes[g.ID]
		sess.SetRelayRoute(cachedRoute.PrimaryRelay, cachedRoute.BackupRelay)
		sess.SetHost(false)
		if !sess.InitialForcedCodec && cachedRoute.ForcedCodec == "codec2_1200" {
			sess.SetForcedCodec(true)
		}
	} else if m.selectRelaysFn != nil {
		p, b := m.selectRelaysFn()
		if p != "" {
			sess.SetRelayRoute(p, b)
			sess.SetHost(isHost)
			if isHost {
				initialRoutePrimary = p
				initialRouteBackup = b
			}
		}
	}

	m.activeVoice = sess
	g.IsActiveVoice = true
	m.mu.Unlock()

	if isHost && initialRoutePrimary != "" {
		forced := ""
		if forceCodec2 {
			forced = "codec2_1200"
		}
		m.BroadcastVoiceRoomRoute(g.ID, initialRoutePrimary, initialRouteBackup, false, "", forced)
		if m.subscribeVoiceRoomFn != nil {
			go m.subscribeVoiceRoomFn(sess.Topic, initialRoutePrimary, initialRouteBackup)
		}
		go m.monitorGroupVoiceRelayQualityLoop(sess)
	} else if !isHost {
		if m.subscribeVoiceRoomFn != nil && sess.Topic != "" {
			go m.subscribeVoiceRoomFn(sess.Topic, sess.PrimaryRelay, sess.BackupRelay)
		}
	}

	_ = m.StartDesktopVoiceHardware()

	m.notifyGroupUpdate()
	if m.onVoiceStateFn != nil {
		m.onVoiceStateFn(sess.GetState())
	}
	return sess, nil
}

// LeaveVoice disconnects from the currently active group voice session.
func (m *Manager) LeaveVoice() {
	m.StopDesktopVoiceHardware()

	m.mu.Lock()
	if m.activeVoice != nil {
		if g, ok := m.groups[m.activeVoice.GroupID]; ok {
			g.IsActiveVoice = false
		}
		topic := m.activeVoice.Topic
		m.activeVoice.Close()
		m.activeVoice = nil
		if m.unsubscribeVoiceRoomFn != nil && topic != "" {
			go m.unsubscribeVoiceRoomFn(topic)
		}
	}
	m.mu.Unlock()

	m.notifyGroupUpdate()
	if m.onVoiceStateFn != nil {
		m.onVoiceStateFn(VoiceRoomState{IsConnected: false})
	}
}

// GetActiveVoice returns the current active voice session, if any.
func (m *Manager) GetActiveVoice() *GroupVoiceSession {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.activeVoice
}

// SetVoiceScrambler sets the voice scrambler preset for the active voice session and saves it as preferred.
func (m *Manager) SetVoiceScrambler(mode string) {
	m.mu.Lock()
	m.preferredScramblerMode = mode
	sess := m.activeVoice
	m.mu.Unlock()
	if sess != nil {
		sess.SetScramblerMode(mode)
	}
}

// GetVoiceScrambler returns the active voice scrambler preset.
func (m *Manager) GetVoiceScrambler() string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.activeVoice != nil {
		return m.activeVoice.GetScramblerMode()
	}
	if m.preferredScramblerMode != "" {
		return m.preferredScramblerMode
	}
	return voice.ScramblerOff
}

// CycleVoiceScrambler advances to the next scrambler preset and returns the new mode.
func (m *Manager) CycleVoiceScrambler() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	cur := m.preferredScramblerMode
	if m.activeVoice != nil {
		cur = m.activeVoice.GetScramblerMode()
	}
	if cur == "" {
		cur = voice.ScramblerOff
	}
	next := voice.ScramblerOff
	for i, preset := range voice.AllScramblerModes {
		if preset == cur {
			next = voice.AllScramblerModes[(i+1)%len(voice.AllScramblerModes)]
			break
		}
	}
	m.preferredScramblerMode = next
	if m.activeVoice != nil {
		m.activeVoice.SetScramblerMode(next)
	}
	return next
}

// BroadcastVoiceRoomRoute broadcasts a route negotiation or migration signal to the group.
func (m *Manager) BroadcastVoiceRoomRoute(groupID, primary, backup string, isMigrate bool, oldPrimary string, forcedCodec ...string) {
	m.mu.RLock()
	g, ok := m.groups[groupID]
	secHex := ""
	if ok {
		secHex = g.MasterSecretHex
	}
	m.mu.RUnlock()
	if secHex == "" || primary == "" {
		return
	}

	secBytes, err := hex.DecodeString(secHex)
	if err != nil {
		return
	}

	action := "VOICE_ROOM_ROUTE"
	if isMigrate {
		action = "VOICE_ROOM_MIGRATE"
	}

	fc := ""
	if len(forcedCodec) > 0 {
		fc = forcedCodec[0]
	} else {
		m.mu.RLock()
		if m.activeVoice != nil && m.activeVoice.ForcedCodec {
			fc = "codec2_1200"
		}
		m.mu.RUnlock()
	}

	payload := VoiceRoomRoutePayload{
		Action:       action,
		GroupID:      groupID,
		PrimaryRelay: primary,
		BackupRelay:  backup,
		OldPrimary:   oldPrimary,
		HostPubKey:   m.pubKeyHex,
		Timestamp:    m.nowTime().Unix(),
		ForcedCodec:  fc,
	}
	payloadJSON, err := json.Marshal(payload)
	if err != nil {
		return
	}

	msgKey := DeriveGroupEncryptionKey(secBytes, "msg")
	envelope := &EncryptedGroupEnvelope{
		Version:    1,
		GroupID:    groupID,
		SenderPK:   m.pubKeyHex,
		SenderNick: m.nickname,
		Seq:        uint64(m.nowTime().UnixNano()),
		Timestamp:  m.nowTime().Unix(),
		Type:       "voice_room_route",
		Content:    string(payloadJSON),
	}
	if strings.TrimSpace(m.privKeyHex) != "" {
		_ = SignGroupEnvelope(envelope, 0, 0, m.privKeyHex)
	}
	envJSON, err := json.Marshal(envelope)
	if err != nil {
		return
	}
	encrypted, err := EncryptGroupPayload(msgKey, envJSON)
	if err != nil {
		return
	}

	epochTopic := ComputeCurrentEpochTopic(secBytes)
	contentB64 := base64.StdEncoding.EncodeToString(encrypted)
	ev, err := createSignedEphemeralEvent(KindSecretGroupMessage, [][]string{
		{"t", epochTopic},
	}, contentB64)
	if err == nil && m.publishEventFn != nil {
		_ = m.publishEventFn(ev)
	}
}

// BroadcastVoiceRoomConstrained notifies group participants that this device has bad network conditions.
func (m *Manager) BroadcastVoiceRoomConstrained(groupID, reason string) {
	m.mu.RLock()
	sess := m.activeVoice
	if sess != nil && (sess.ForcedCodec || sess.InitialForcedCodec) {
		m.mu.RUnlock()
		return // No probing or switching when already locked in Codec2
	}
	g, ok := m.groups[groupID]
	secHex := ""
	if ok {
		secHex = g.MasterSecretHex
	}
	m.mu.RUnlock()

	if secHex == "" {
		return
	}
	secBytes, err := hex.DecodeString(secHex)
	if err != nil {
		return
	}

	payload := VoiceRoomConstrainedPayload{
		Action:    "VOICE_ROOM_CONSTRAINED",
		GroupID:   groupID,
		SpeakerID: m.pubKeyHex,
		Reason:    reason,
		Timestamp: m.nowTime().Unix(),
	}
	payloadJSON, err := json.Marshal(payload)
	if err != nil {
		return
	}

	msgKey := DeriveGroupEncryptionKey(secBytes, "msg")
	envelope := &EncryptedGroupEnvelope{
		Version:    1,
		GroupID:    groupID,
		SenderPK:   m.pubKeyHex,
		SenderNick: m.nickname,
		Seq:        uint64(m.nowTime().UnixNano()),
		Timestamp:  m.nowTime().Unix(),
		Type:       "voice_room_constrained",
		Content:    string(payloadJSON),
	}
	if strings.TrimSpace(m.privKeyHex) != "" {
		_ = SignGroupEnvelope(envelope, 0, 0, m.privKeyHex)
	}
	envJSON, err := json.Marshal(envelope)
	if err != nil {
		return
	}
	encrypted, err := EncryptGroupPayload(msgKey, envJSON)
	if err != nil {
		return
	}

	epochTopic := ComputeCurrentEpochTopic(secBytes)
	contentB64 := base64.StdEncoding.EncodeToString(encrypted)
	ev, err := createSignedEphemeralEvent(KindSecretGroupMessage, [][]string{
		{"t", epochTopic},
	}, contentB64)
	if err == nil && m.publishEventFn != nil {
		_ = m.publishEventFn(ev)
	}
}

func (m *Manager) handleVoiceRoomRoute(route *VoiceRoomRoutePayload) {
	if route == nil || route.PrimaryRelay == "" {
		return
	}
	m.mu.Lock()
	if m.roomRoutes == nil {
		m.roomRoutes = make(map[string]*VoiceRoomRoutePayload)
	}
	m.roomRoutes[route.GroupID] = route
	sess := m.activeVoice
	m.mu.Unlock()
	if sess != nil && sess.GroupID == route.GroupID {
		if !sess.InitialForcedCodec {
			if route.ForcedCodec == "codec2_1200" {
				sess.SetForcedCodec(true)
			} else if route.ForcedCodec == "" {
				sess.SetForcedCodec(false)
			}
		}
		if route.HostPubKey != "" && route.HostPubKey != m.pubKeyHex {
			sess.SetHost(false)
			sess.SetRelayRoute(route.PrimaryRelay, route.BackupRelay)
		} else if route.HostPubKey == "" {
			sess.SetRelayRoute(route.PrimaryRelay, route.BackupRelay)
		}
		if m.subscribeVoiceRoomFn != nil && sess.Topic != "" {
			go m.subscribeVoiceRoomFn(sess.Topic, route.PrimaryRelay, route.BackupRelay)
		}
	}
}

// HandleRelayRateLimit notifies the active voice session if its primary relay is throttled or banned.
func (m *Manager) HandleRelayRateLimit(relayURL, reason string) {
	m.mu.RLock()
	sess := m.activeVoice
	m.mu.RUnlock()
	if sess == nil || !sess.IsConnected || !sess.IsHost {
		return
	}

	normURL := strings.TrimRight(strings.ToLower(strings.TrimSpace(relayURL)), "/")
	normPrimary := strings.TrimRight(strings.ToLower(strings.TrimSpace(sess.PrimaryRelay)), "/")
	if normPrimary == normURL {
		if m.selectRelaysFn != nil {
			newP, newB := m.selectRelaysFn()
			if newP != "" && strings.TrimRight(strings.ToLower(strings.TrimSpace(newP)), "/") != normURL {
				oldP := sess.PrimaryRelay
				sess.SetRelayRoute(newP, newB)
				go m.BroadcastVoiceRoomRoute(sess.GroupID, newP, newB, true, oldP)
				if m.subscribeVoiceRoomFn != nil && sess.Topic != "" {
					go m.subscribeVoiceRoomFn(sess.Topic, newP, newB)
				}
			}
		}
	}
}

// monitorGroupVoiceRelayQualityLoop periodically verifies primary relay health and proactively
// optimizes room routing to the fastest unbuffered streaming relay (Route Master on Room Host).
func (m *Manager) monitorGroupVoiceRelayQualityLoop(sess *GroupVoiceSession) {
	if sess == nil {
		return
	}
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()

	consecutiveCycles := 0
	lastCandidate := ""
	var lastMigrationTime time.Time

	for range ticker.C {
		sess.mu.RLock()
		running := sess.IsConnected
		currPrimary := sess.PrimaryRelay
		currBackup := sess.BackupRelay
		isHost := sess.IsHost
		sess.mu.RUnlock()

		m.mu.RLock()
		activeSess := m.activeVoice
		m.mu.RUnlock()

		if !running || activeSess != sess || !isHost {
			return
		}

		isStalled := false
		if m.isRelayConnectedFn != nil && currPrimary != "" {
			if !m.isRelayConnectedFn(currPrimary) {
				isStalled = true
			}
		}

		// Condition A: Immediate emergency failover if current primary disconnected
		if isStalled && currBackup != "" && currBackup != currPrimary {
			logger.Log("GROUP_VOICE_ROUTE_FAILOVER", "Primary relay %s disconnected. Rapid failover to %s", currPrimary, currBackup)
			newBackup := ""
			if m.selectRelaysFn != nil {
				_, b := m.selectRelaysFn()
				if b != currBackup && b != currPrimary {
					newBackup = b
				}
			}
			sess.SetRelayRoute(currBackup, newBackup)
			m.BroadcastVoiceRoomRoute(sess.GroupID, currBackup, newBackup, true, currPrimary)
			if m.subscribeVoiceRoomFn != nil && sess.Topic != "" {
				go m.subscribeVoiceRoomFn(sess.Topic, currBackup, newBackup)
			}
			consecutiveCycles = 0
			lastCandidate = ""
			lastMigrationTime = time.Now()
			continue
		}

		// Condition B: Route Master proactive optimization (25s cooldown between migrations)
		if !lastMigrationTime.IsZero() && time.Since(lastMigrationTime) < 25*time.Second {
			consecutiveCycles = 0
			lastCandidate = ""
			continue
		}

		if m.selectRelaysFn == nil || m.getRelayLatenciesFn == nil {
			continue
		}

		candPrimary, candBackup := m.selectRelaysFn()
		if candPrimary == "" || candPrimary == currPrimary {
			consecutiveCycles = 0
			lastCandidate = ""
			continue
		}

		latencies := m.getRelayLatenciesFn()
		currRTT := 999
		if rtt, ok := latencies[currPrimary]; ok && rtt > 0 {
			currRTT = rtt
		}
		candRTT := 999
		if rtt, ok := latencies[candPrimary]; ok && rtt > 0 {
			candRTT = rtt
		}

		// Sticky King: If current primary is a designated King tier relay (e.g. snort.social)
		// and its latency is healthy (< 250ms), DO NOT migrate away to a non-King relay just based on raw ping!
		isCurrentKing := strings.Contains(strings.ToLower(currPrimary), "snort.social")
		isCandidateKing := strings.Contains(strings.ToLower(candPrimary), "snort.social")
		if isCurrentKing && !isCandidateKing && currRTT < 250 {
			consecutiveCycles = 0
			lastCandidate = ""
			continue
		}

		// Require >= 35% lower RTT AND at least 40ms improvement
		significantImprovement := candRTT < int(float64(currRTT)*0.65)-40
		if significantImprovement {
			if candPrimary == lastCandidate {
				consecutiveCycles++
			} else {
				lastCandidate = candPrimary
				consecutiveCycles = 1
			}

			// Require 3 consecutive cycles (>= 15 seconds of continuous superior performance)
			if consecutiveCycles >= 3 {
				logger.Log("GROUP_VOICE_ROUTE_OPTIMIZE", "Candidate relay %s is consistently faster (%dms vs %dms over 15s). Migrating room.", candPrimary, candRTT, currRTT)
				sess.SetRelayRoute(candPrimary, candBackup)
				m.BroadcastVoiceRoomRoute(sess.GroupID, candPrimary, candBackup, true, currPrimary)
				if m.subscribeVoiceRoomFn != nil && sess.Topic != "" {
					go m.subscribeVoiceRoomFn(sess.Topic, candPrimary, candBackup)
				}
				consecutiveCycles = 0
				lastCandidate = ""
				lastMigrationTime = time.Now()
			}
		} else {
			consecutiveCycles = 0
			lastCandidate = ""
		}
	}
}


// GetActiveTopics returns all blind epoch topics, active voice topics, and stream topics
// to subscribe to on Nostr relays.
func (m *Manager) GetActiveTopics() []string {
	m.mu.RLock()
	defer m.mu.RUnlock()

	now := m.nowTime()
	topicSet := make(map[string]bool)

	for _, g := range m.groups {
		secretsToUse := []string{g.MasterSecretHex}
		if len(g.OldSecrets) > 0 {
			secretsToUse = append(secretsToUse, g.OldSecrets...)
		}
		for _, secHex := range secretsToUse {
			secBytes, err := hex.DecodeString(secHex)
			if err != nil {
				continue
			}
			epochs := ComputeEpochTopics(secBytes, now)
			for _, ep := range epochs {
				topicSet[ep] = true
			}
			// Pre-warm group voice room topic on all connected relays
			topicSet[ComputeVoiceTopic(secBytes)] = true
		}
	}

	if m.activeVoice != nil && m.activeVoice.IsConnected {
		topicSet[m.activeVoice.Topic] = true
	}

	m.streamMu.Lock()
	for sID := range m.streamMetas {
		for _, g := range m.groups {
			secBytes, _ := hex.DecodeString(g.MasterSecretHex)
			topicSet[ComputeStreamTopic(secBytes, sID)] = true
		}
	}
	m.streamMu.Unlock()

	res := make([]string, 0, len(topicSet))
	for t := range topicSet {
		res = append(res, t)
	}
	return res
}

// IsRelevantVoiceEvent checks cheaply whether a Kind 20006 event matches the currently
// connected secret-group voice room topic before spending verification budget.
func (m *Manager) IsRelevantVoiceEvent(ev *models.Event) bool {
	if m == nil || ev == nil || ev.Kind != KindSecretGroupVoice {
		return false
	}
	m.mu.RLock()
	voiceSess := m.activeVoice
	m.mu.RUnlock()
	if voiceSess == nil || !voiceSess.IsConnected || voiceSess.Topic == "" {
		return false
	}
	for _, tag := range ev.Tags {
		if len(tag) >= 2 && tag[0] == "t" && tag[1] == voiceSess.Topic {
			return true
		}
	}
	return false
}

// HandleIncomingEvent processes incoming events from relays and matches them against secret group topics.
func (m *Manager) HandleIncomingEvent(ev *models.Event) bool {
	if ev == nil {
		return false
	}

	m.mu.Lock()
	if m.seenMsgIDs[ev.ID] {
		m.mu.Unlock()
		return true
	}
	m.mu.Unlock()

	// 1. Check Voice Room Packets (Kind 20006)
	if ev.Kind == KindSecretGroupVoice {
		m.mu.RLock()
		voiceSess := m.activeVoice
		m.mu.RUnlock()

		if voiceSess != nil && voiceSess.IsConnected {
			// 1. Stale audio protection: drop historical backlogs (> 45s old) to prevent replay while tolerating Tor delay and clock drift
			nowTS := m.nowTime().Unix()
			if ev.CreatedAt > 0 && ev.CreatedAt < nowTS-45 {
				return true
			}
			for _, tag := range ev.Tags {
				if len(tag) >= 2 && tag[0] == "t" && tag[1] == voiceSess.Topic {
					speakerID := ""
					speakerNick := ""
					speakerPubKey := ""
					netType := "clearnet"
					codecTag := ""
					for _, t := range ev.Tags {
						if len(t) >= 2 {
							switch t[0] {
							case "s":
								speakerID = t[1]
							case "nick":
								speakerNick = t[1]
							case "p":
								speakerPubKey = t[1]
							case "net":
								netType = t[1]
							case "c":
								codecTag = t[1]
							case "route":
								if len(t) >= 3 {
									m.handleVoiceRoomRoute(&VoiceRoomRoutePayload{
										GroupID:      voiceSess.GroupID,
										PrimaryRelay: t[1],
										BackupRelay:  t[2],
									})
								}
							}
						}
					}

					// 2. Client-side codec filter enforcement:
					// Opus (default group codec) is accepted by every listener, Clearnet and Tor.
					// Only redundant simulcast twins (same seq as ADPCM + Codec2) are filtered per speaker,
					// so a lone Codec2 sender in Codec2 is still heard by everyone.
					filterKey := speakerID
					if filterKey == "" {
						filterKey = speakerPubKey
					}
					if filterKey == "" {
						filterKey = ev.PubKey
					}
					if voiceSess.ShouldDropCodecFrame(filterKey, codecTag) {
						return true
					}

					// 1. If resolveNickFn is configured, resolve from client's contact book
					if speakerPubKey != "" && m.resolveNickFn != nil {
						if r := m.resolveNickFn(speakerPubKey); r != "" && r != speakerPubKey && !strings.HasPrefix(r, "npub1") {
							speakerNick = r
						}
					}
					// 2. If still empty, check secret group members
					if (speakerNick == "" || speakerNick == "Member") && speakerPubKey != "" {
						m.mu.RLock()
						if g, ok := m.groups[voiceSess.GroupID]; ok && g != nil {
							if mem, ok := g.Members[speakerPubKey]; ok && mem != nil && mem.Nick != "" {
								speakerNick = mem.Nick
							}
						}
						m.mu.RUnlock()
					}
					// 3. Fallback to short pubkey or speakerID
					if speakerPubKey == "" && ev.PubKey != "" {
						speakerPubKey = ev.PubKey
					}
					if (speakerNick == "" || speakerNick == "Member") && len(speakerPubKey) >= 8 {
						speakerNick = speakerPubKey[:8]
					}
					if speakerNick == "" {
						if len(speakerID) >= 8 {
							speakerNick = speakerID[:8]
						} else {
							speakerNick = "Member"
						}
					}
					if speakerID == "" {
						speakerID = speakerPubKey
						if speakerID == "" {
							if len(ev.ID) >= 8 {
								speakerID = "spk_" + ev.ID[:8]
							} else {
								speakerID = "spk_" + time.Now().Format("150405.000")
							}
						}
					}

					rawEnc, err := base64.StdEncoding.DecodeString(ev.Content)
					if err != nil {
						logger.Log("SGV_RX_ERR", "Base64 decode error for voice frame: %v", err)
						return true
					}
					pcm, decErr := voiceSess.ProcessIncomingFrameWithNet(speakerID, speakerNick, speakerPubKey, netType, rawEnc)
					if decErr != nil {
						logger.Log("SGV_RX_DEC_ERR", "Frame decrypt error: %v", decErr)
					} else if len(pcm) > 0 {
						logger.Log("SGV_RX_OK", "Decoded audio frame: spk=%s, pcmBytes=%d", speakerID, len(pcm))
					}
					return true
				}
			}
		}
		return false
	}

	// 2. Check File Stream Chunks (Kind 20005 or Kind 42 with stream_id tag)
	isChunk := false
	if ev.Kind == KindSecretGroupFileChunk {
		isChunk = true
	} else if ev.Kind == KindSecretGroupMessage {
		for _, tag := range ev.Tags {
			if len(tag) >= 2 && tag[0] == "stream_id" {
				isChunk = true
				break
			}
		}
	}
	if isChunk {
		var streamID string
		var chunkIdx, totalChunks int
		for _, tag := range ev.Tags {
			if len(tag) >= 2 {
				switch tag[0] {
				case "stream_id":
					streamID = tag[1]
				case "idx":
					chunkIdx, _ = strconv.Atoi(tag[1])
				case "total":
					totalChunks, _ = strconv.Atoi(tag[1])
				}
			}
		}
		if streamID != "" {
			encData, err := base64.StdEncoding.DecodeString(ev.Content)
			if err == nil {
				m.streamMu.Lock()
				if _, ok := m.streamChunks[streamID]; !ok {
					m.streamChunks[streamID] = make(map[int][]byte)
				}
				m.streamChunks[streamID][chunkIdx] = encData
				m.streamMu.Unlock()
				_ = totalChunks
				return true
			}
		}
		return false
	}

	// 3. Check Encrypted Group Messages (Kind 42)
	if ev.Kind == KindSecretGroupMessage {
		for _, tag := range ev.Tags {
			if len(tag) >= 2 && (tag[0] == "t" || tag[0] == "e") {
				topic := tag[1]
				// Match against any known group sliding epochs
				m.mu.RLock()
				var targetGroup *SecretGroup
				var targetSec []byte
				usedCurrentSecret := false
				for _, g := range m.groups {
					secretsToTry := []string{g.MasterSecretHex}
					if len(g.OldSecrets) > 0 {
						secretsToTry = append(secretsToTry, g.OldSecrets...)
					}
					for idx, secHex := range secretsToTry {
						sec, err := hex.DecodeString(secHex)
						if err != nil {
							continue
						}
						// 1. Direct check against exact creation date of the event
						if ev.CreatedAt > 0 {
							evDate := time.Unix(ev.CreatedAt, 0).UTC().Format("2006-01-02")
							if ComputeEpochTopic(sec, evDate) == topic {
								targetGroup = g
								targetSec = sec
								usedCurrentSecret = idx == 0
								break
							}
						}
						// 2. Sliding window check
						epochs := ComputeEpochTopics(sec, m.nowTime())
						for _, ep := range epochs {
							if ep == topic {
								targetGroup = g
								targetSec = sec
								usedCurrentSecret = idx == 0
								break
							}
						}
						if targetGroup != nil {
							break
						}
					}
					if targetGroup != nil {
						break
					}
				}
				m.mu.RUnlock()

				if targetGroup != nil {
					rawEnc, err := base64.StdEncoding.DecodeString(ev.Content)
					if err != nil {
						return false
					}
					m.mu.Lock()
					decrypted, authSenderPK, decGen, decStep, stateChanged, err := decryptGroupEnvelopeLocked(targetGroup, targetSec, rawEnc)
					targetGroupID := targetGroup.ID
					requireEnvSig := targetGroup.RequireEnvSig
					m.mu.Unlock()
					if err != nil {
						return false
					}
					if stateChanged {
						_ = m.Save()
					}

					var env EncryptedGroupEnvelope
					if err := json.Unmarshal(decrypted, &env); err != nil {
						return false
					}

					// Bind ratcheted Kind 42 outer hdr.SenderPK == inner env.SenderPK (blocking spoofed authors and spoofed "leave").
					if authSenderPK != "" && !strings.EqualFold(authSenderPK, strings.TrimSpace(env.SenderPK)) {
						logger.Log("SECRET_GROUP_SPOOF_REJECT", "Rejected Kind 42 envelope in group %s: hdr.SenderPK=%s != env.SenderPK=%s (type=%s)", targetGroupID, authSenderPK, env.SenderPK, env.Type)
						return true
					}

					// Verify inner author signature (BIP-340 Schnorr) when present, and enforce when require_env_sig is enabled.
					if strings.TrimSpace(env.AuthorSig) != "" {
						if env.GroupID != targetGroupID || !VerifyGroupEnvelopeSig(&env, decGen, decStep) {
							logger.Log("SECRET_GROUP_SIG_REJECT", "Rejected Kind 42 envelope with invalid inner sig in group %s (env_group=%s, sender=%s, type=%s, gen=%d, step=%d)", targetGroupID, env.GroupID, env.SenderPK, env.Type, decGen, decStep)
							return true
						}
					} else if requireEnvSig {
						logger.Log("SECRET_GROUP_SIG_REQUIRED", "Rejected unsigned Kind 42 envelope in strict-sig group %s (sender=%s, type=%s, gen=%d, step=%d)", targetGroupID, env.SenderPK, env.Type, decGen, decStep)
						return true
					}

					if env.Type == "leave" {
						leftPK := strings.ToLower(strings.TrimSpace(env.SenderPK))
						if authSenderPK != "" {
							leftPK = authSenderPK
						}
						shouldRekey := false
						localRemoved := false
						m.mu.Lock()
						m.seenMsgIDs[ev.ID] = true
						if leftPK != "" && !strings.EqualFold(leftPK, m.pubKeyHex) {
							if targetGroup.EffectiveRulesVersion() >= RulesVersionV2 {
								if isMemberAdminLocked(targetGroup, m.pubKeyHex) {
									// Only auto-rekey if removing leftPK leaves at least one active admin.
									normLocal := normalizeLocalMembersLocked(targetGroup)
									delete(normLocal, leftPK)
									if countAdmins(normLocal) >= 1 {
										shouldRekey = true
									}
								} else {
									// Non-admin removes departed peer locally without issuing unauthorized ExcludedPK rekey.
									for k := range targetGroup.Members {
										if strings.EqualFold(strings.TrimSpace(k), leftPK) {
											delete(targetGroup.Members, k)
											localRemoved = true
										}
									}
								}
							} else {
								shouldRekey = true
							}
						}
						m.mu.Unlock()
						if localRemoved {
							_ = m.Save()
							m.notifyGroupUpdate()
						}
						if shouldRekey {
							go func(gID, pk string) {
								_ = m.RekeyGroupOnMemberLeave(gID, pk)
							}(targetGroup.ID, leftPK)
						}
						return true
					}

					if env.Type == "voice_room_route" || strings.Contains(env.Content, `"VOICE_ROOM_ROUTE"`) {
						var route VoiceRoomRoutePayload
						if err := json.Unmarshal([]byte(env.Content), &route); err == nil {
							m.handleVoiceRoomRoute(&route)
						}
						m.mu.Lock()
						m.seenMsgIDs[ev.ID] = true
						m.mu.Unlock()
						return true
					}

					if env.Type == "voice_room_constrained" || strings.Contains(env.Content, `"VOICE_ROOM_CONSTRAINED"`) {
						var c VoiceRoomConstrainedPayload
						if err := json.Unmarshal([]byte(env.Content), &c); err == nil {
							m.mu.RLock()
							sess := m.activeVoice
							m.mu.RUnlock()
							if sess != nil && sess.GroupID == c.GroupID && !sess.ForcedCodec && !sess.InitialForcedCodec {
								sess.SetConstrained(c.Reason)
							}
						}
						m.mu.Lock()
						m.seenMsgIDs[ev.ID] = true
						m.mu.Unlock()
						return true
					}

					isSelf := env.SenderPK == m.pubKeyHex
					if !isSelf && env.File != nil {
						env.File.LocalPath = ""
					}
					msgSenderNick := env.SenderNick
					if m.resolveNickFn != nil && env.SenderPK != "" {
						if r := m.resolveNickFn(env.SenderPK); r != "" && r != env.SenderPK && !strings.HasPrefix(r, "npub1") {
							msgSenderNick = r
						}
					}
					msg := &GroupMessage{
						ID:         ev.ID,
						GroupID:    targetGroup.ID,
						SenderPK:   env.SenderPK,
						SenderNick: msgSenderNick,
						Text:       env.Content,
						Timestamp:  env.Timestamp,
						Attachment: env.File,
						BurnMedia:  env.BurnMedia,
						IsSelf:     isSelf,
					}
					if msg.BurnMedia != nil && (isSelf || m.isBurnedLocal(msg.BurnMedia.BurnID)) {
						shredBurnMediaPayload(msg.BurnMedia, m.nowTime().Unix())
						msg.Text = "🔥 Photo burned"
					}

					m.mu.Lock()
					m.seenMsgIDs[ev.ID] = true
					if env.ReplyTo != nil {
						msg.ReplyTo = VerifyReplyQuoteAgainstLocal(env.ReplyTo, targetGroup.Messages)
					}
					alreadyPresent := false
					hasStreamConflict := false
					for _, existing := range targetGroup.Messages {
						if existing.ID == msg.ID {
							alreadyPresent = true
						}
						if env.File != nil && env.File.StreamID != "" &&
							existing.Attachment != nil && existing.Attachment.StreamID == env.File.StreamID &&
							!strings.EqualFold(existing.SenderPK, msg.SenderPK) {
							hasStreamConflict = true
						}
					}
					if !alreadyPresent {
						targetGroup.Messages = append(targetGroup.Messages, msg)
						if msg.Timestamp > targetGroup.LastMessageTS {
							targetGroup.LastMessageTS = msg.Timestamp
						}
						if !isSelf {
							targetGroup.UnreadCount++
						}
						if usedCurrentSecret && (targetGroup.EpochStartedAt == 0 || msg.Timestamp >= targetGroup.EpochStartedAt) {
							targetGroup.EpochMsgCount++
						}
					}
					m.mu.Unlock()

					if env.File != nil && env.File.StreamID != "" && !hasStreamConflict {
						fileCopy := *env.File
						m.streamMu.Lock()
						if _, exists := m.streamMetas[env.File.StreamID]; !exists {
							m.streamMetas[env.File.StreamID] = &fileCopy
						}
						m.streamMu.Unlock()
					}

					if !alreadyPresent {
						m.notifyMessage(msg)
						_ = m.Save()
						if usedCurrentSecret {
							_, _ = m.MaybePeriodicRekey(targetGroup.ID)
						}
					}
					return true
				}
			}
		}
	}

	return false
}

// GetMessages returns in-memory messages for a group sorted chronologically.
// Validates whether attached local files actually exist on disk; if missing, returns local_path as empty.
func (m *Manager) GetMessages(groupID string) []*GroupMessage {
	m.mu.RLock()
	defer m.mu.RUnlock()
	g, ok := m.groups[groupID]
	if !ok {
		return nil
	}
	res := make([]*GroupMessage, len(g.Messages))
	for i, orig := range g.Messages {
		cp := *orig
		if cp.Attachment != nil {
			attCp := *cp.Attachment
			if attCp.LocalPath != "" {
				if _, err := os.Stat(attCp.LocalPath); err != nil {
					attCp.LocalPath = ""
				}
			}
			cp.Attachment = &attCp
		}
		res[i] = &cp
	}
	sort.SliceStable(res, func(i, j int) bool {
		return res[i].Timestamp < res[j].Timestamp
	})
	return res
}

// MarkAsRead clears unread count for a group.
func (m *Manager) MarkAsRead(groupID string) {
	m.mu.Lock()
	changed := false
	if g, ok := m.groups[groupID]; ok {
		if g.UnreadCount > 0 {
			g.UnreadCount = 0
			changed = true
		}
		g.LastReadTS = m.nowTime().Unix()
	}
	m.mu.Unlock()
	if changed {
		m.notifyGroupUpdate()
	}
}

func (m *Manager) notifyMessage(msg *GroupMessage) {
	m.mu.RLock()
	cb := m.onMessageFn
	m.mu.RUnlock()
	if cb != nil {
		go cb(msg)
	}
}

func (m *Manager) notifyGroupUpdate() {
	m.mu.RLock()
	cb := m.onGroupUpdateFn
	m.mu.RUnlock()
	if cb != nil {
		go cb()
	}
}

// sanitizeFixedSizeTags removes "e"/"p" tags whose value is not a 32-byte hex string.
// Strict relays (strfry: damus.io, primal.net, nos.lol, ...) reject the ENTIRE event with
// "invalid: unexpected size for fixed-size tag: e" otherwise, silently breaking delivery.
func sanitizeFixedSizeTags(tags [][]string) [][]string {
	out := make([][]string, 0, len(tags))
	for _, t := range tags {
		if len(t) >= 2 && (t[0] == "e" || t[0] == "p") {
			if b, err := hex.DecodeString(t[1]); err != nil || len(b) != 32 {
				continue
			}
		}
		out = append(out, t)
	}
	return out
}

func createSignedEphemeralEvent(kind int, tags [][]string, content string) (*models.Event, error) {
	return createSignedEphemeralEventAt(kind, tags, content, clock.Unix())
}

func createSignedEphemeralEventAt(kind int, tags [][]string, content string, createdAt int64) (*models.Event, error) {
	privBytes := make([]byte, 32)
	if _, err := io.ReadFull(rand.Reader, privBytes); err != nil {
		return nil, err
	}
	pubBytes, err := crypto.PubKeyGen(privBytes)
	if err != nil {
		return nil, err
	}

	tags = sanitizeFixedSizeTags(tags)

	ev := &models.Event{
		PubKey:    hex.EncodeToString(pubBytes),
		CreatedAt: createdAt,
		Kind:      kind,
		Tags:      tags,
		Content:   content,
	}
	ev.ID = ev.ComputeID()
	idBytes, _ := hex.DecodeString(ev.ID)
	sigBytes, err := crypto.SchnorrSign(idBytes, privBytes, nil)
	if err != nil {
		return nil, err
	}
	ev.Sig = hex.EncodeToString(sigBytes)
	return ev, nil
}

func FormatFileSize(bytes int64) string {
	const unit = 1024
	if bytes < unit {
		return fmt.Sprintf("%d B", bytes)
	}
	div, exp := int64(unit), 0
	for n := bytes / unit; n >= unit; n /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %cB", float64(bytes)/float64(div), "KMGTPE"[exp])
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}

// generateImageThumbnail generates a lightweight JPEG thumbnail base64 string for images,
// properly oriented according to EXIF metadata and strictly bounded to <= 5.5 KiB so encrypted
// Kind 42 file notices stay well below ~16 KiB per-connection DPI cutoffs.
func generateImageThumbnail(fileData []byte, fileName string) string {
	return media.GenerateImageThumbnailBounded(fileData, fileName, media.MaxSecretGroupThumbnailBytes)
}

// generateImageThumbnailFromFile generates a bounded <= 5.5 KiB thumbnail preview only for
// reasonable raster image files (<= 32 MiB) so large videos/archives are never buffered into RAM.
func generateImageThumbnailFromFile(filePath, fileName string, fileSize int64) string {
	if fileSize <= 0 || fileSize > media.MediaV2ThresholdBytes {
		return ""
	}
	ext := strings.ToLower(filepath.Ext(fileName))
	switch ext {
	case ".jpg", ".jpeg", ".png", ".gif", ".webp", ".bmp", ".tiff", ".tif":
	default:
		// Peek first 512 bytes to detect image magic even if extension is absent
		f, err := os.Open(filePath)
		if err != nil {
			return ""
		}
		var sniff [512]byte
		n, _ := f.Read(sniff[:])
		_ = f.Close()
		if n <= 0 {
			return ""
		}
		cls := media.ClassifyBytes(sniff[:n], fileName)
		if cls.Kind != media.KindImage {
			return ""
		}
	}
	raw, err := os.ReadFile(filePath)
	if err != nil || len(raw) == 0 {
		return ""
	}
	return generateImageThumbnail(raw, fileName)
}
