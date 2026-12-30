package client

import (
	"context"
	"crypto/mlkem"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"nostr_bbs/pkg/clock"
	"nostr_bbs/pkg/crypto"
	"nostr_bbs/pkg/crypto/ratchet"
	"nostr_bbs/pkg/logger"
	"nostr_bbs/pkg/models"
	"nostr_bbs/pkg/p2pfile"
	"nostr_bbs/pkg/secretgroups"
	"nostr_bbs/pkg/security"
	"nostr_bbs/pkg/storage"
	"nostr_bbs/pkg/tor"
	"nostr_bbs/pkg/updater"
	"nostr_bbs/pkg/voice"
)

type pendingDMItem struct {
	ev         *models.Event
	authorPK   string
	authorNick string
	decrypted  string
	eventTime  time.Time
	receivedAt int64
}

type NostrClient struct {
	SecretGroups          *secretgroups.Manager
	Storage               *storage.ProfileStorage
	TorMgr                *tor.TorManager
	RatchetMgr            *ratchet.Manager
	PrivKeyBytes          []byte // Legacy test fallback; production keys live in privKeySplit
	privMu                sync.RWMutex
	privKeySplit          *security.SplitSecret
	PubKeyBytes           []byte
	PQDecapKey            *mlkem.DecapsulationKey768
	PQEncKeyBytes         []byte
	PQ2Alg                string
	PQ2DecapKey           *crypto.PQ2DecapsulationKey
	PQ2EncKeyBytes        []byte
	peerPQEncKeysMu       sync.RWMutex
	peerPQEncKeys         map[string][]byte
	peerPQ2KeysMu         sync.RWMutex
	peerPQ2Keys           map[string]PeerPQ2Key
	Nickname              string
	NetworkKey            string
	Area                  string
	ChannelID             string
	Running               bool
	StartTimestamp        int64
	LastNetworkSwitchTime int64
	ConnectedRelays       map[string]bool
	RelayConns            map[string]*RelayConnection
	SeenEvents            map[string]bool
	verifyBudget          *relayVerifyBudget

	Threads                 []*models.MessageThread
	ThreadsMap              map[string]*models.MessageThread
	RawMessages             []*models.Message
	AreaThreads             map[string][]*models.MessageThread
	AreaThreadsMap          map[string]map[string]*models.MessageThread
	AreaRawMessages         map[string][]*models.Message
	ChatThreads             map[string][]*models.Message // peer_pk -> messages
	AreasList               []*models.EchoArea
	AreasMap                map[string]*models.EchoArea
	AreaRetentionWatermarks map[string]int64

	SelectedRowIdx     int
	TopListScroll      int
	ReaderScroll       int
	StatusMsg          string
	StatusTime         time.Time
	PrivacyStealthMode bool
	GiftWrapMode       bool
	BurnOnReadMode     bool
	EphemeralP2PMode   bool

	// Voice calls
	ActiveCall             *voice.VoiceStreamSession
	ActiveCallPeer         map[string]string // "nick", "pk", "mode"
	ActiveCallAnswered     bool
	activeCallPQDecapKey   *mlkem.DecapsulationKey768
	activeCallPQ2DecapKey  *crypto.PQ2DecapsulationKey
	IncomingCall           map[string]interface{}
	currentCallID          string
	pendingOfferCallID     string
	pendingOfferEph        *models.Event
	pendingOfferPrimary    string
	pendingOfferBackup     string
	recentHangups          map[string]int64
	SoundTestAllowed       bool
	TrialLimiter           *crypto.TrialDecryptionLimiter
	EchoMode               bool
	DisableHardwareAudio   bool
	PreferredScramblerMode string
	OutgoingCallTimeout    time.Duration
	peerCapsMu             sync.RWMutex
	peerCapsMap            map[string]*PeerVoiceCapabilities

	// P2P File Transfers & Queue
	ActiveFileTransfer *p2pfile.FileTransferSession
	IncomingFileOffer  *p2pfile.FileOffer
	LatestFileProgress *p2pfile.FileTransferProgress
	TransfersList      []*p2pfile.FileTransferItem
	RelayReceivers     map[string]*p2pfile.RelayReceiverSession
	RelaySenders       map[string]*p2pfile.RelaySenderSession
	FileReceivedNotice *FileReceivedNotice

	// Live Chat & DM Notification Overlay
	IncomingChatReq        map[string]string
	IncomingDM             *models.IncomingDMNotification
	ActiveChatPeerPK       string
	pendingUnauthorizedDMs []*pendingDMItem

	// Blossom uploads cancellation map (sessionID -> context.CancelFunc)
	blossomUploadCancels map[string]context.CancelFunc

	// Asynchronous Nostr relay chunked media transport state
	mediaTransportMode string
	relayMediaSessions map[string]*relayMediaResumeState
	relayMediaReqDedup map[string]time.Time

	// Presence tracking (pubkey -> last activity time)
	OnlinePeers        map[string]time.Time
	AuthorNicks        map[string]string
	DiscoveredBBSUsers map[string]models.Peer

	// Moderation & Kill-list
	ApplyModeratorBans bool

	// Software Updater state
	LatestUpdateManifest   *updater.UpdateManifest
	DismissedUpdateVersion int
	LastUpdateError        string
	UpdateProgress         map[string]interface{}
	updateDownloading      atomic.Bool
	updateChunksMu         sync.RWMutex
	updateChunks            map[string]*updater.ChunkPayload
	OnUpdateAvailable       func(manifest *updater.UpdateManifest, signers []string)
	githubFallbackInFlight  atomic.Bool
	lastGitHubFallbackCheck time.Time
	endpointsApplyMu        sync.Mutex
	LatestEndpointsManifest *updater.NetworkEndpointsManifest
	signedFallbackRelays    []string


	// Performance Caching for TUI Tree
	cachedVisibleItems []*models.VisibleTreeItem
	visibleTreeValid   bool
	visibleTreeVersion int64

	// Background Snapshot Caching for Lock-Free TUI / Mobile
	IsTUIActive            atomic.Bool
	initialDMSyncDone      atomic.Bool
	cachedTUISnapshot      *TUISnapshot
	snapMu                 sync.RWMutex
	snapDirty              bool
	isLowPowerMode         bool
	modeChangeChan         chan struct{}
	lastResumeTime         time.Time
	metaPublished          atomic.Bool
	UnfoldThreadsByDefault bool
	manualRefreshUntil     time.Time
	pendingSyncMu          sync.Mutex
	pendingAreaTS          map[string]int64
	manualRefreshTimer     *time.Timer
	eosePendingRelays      map[string]bool
	eoseSubsMu             sync.RWMutex
	eoseSubs               map[string]bool

	// Mobile / UI Async Callbacks
	OnMessageReceived      func(area string, msg *models.Message)
	OnIncomingCall         func(callerNick, callerPK, mode string)
	OnCallAnswered         func(peerNick string)
	OnCallHangup           func()
	OnCallRelayChanged     func(relayURL string)
	OnIncomingDM           func(dm *models.IncomingDMNotification)
	OnIncomingFileOffer    func(offer *p2pfile.FileOffer)
	OnFileTransferProgress func(prog *p2pfile.FileTransferProgress)
	OnBroadcastEvent       func(ev *models.Event)
	OnDirectoryUpdated     func()
	dirUpdateMu            sync.Mutex
	dirUpdateTimer         *time.Timer
	lastDirFetchTime       int64
	dirPollOffset          int

	// Outbox & Pending Message Delivery
	outboxPendingEvents   map[string]*models.Event
	outboxEventToMsgID    map[string]string
	outboxLastSent        map[string]time.Time
	outboxConfirmedEvents map[string]bool
	outboxFailedEvents    map[string]bool
	recentOutboundEvents  map[string]*models.Event
	recentOutboundAcks    map[string]map[string]bool
	outboxWakeChan        chan struct{}
	outboxMu              sync.RWMutex
	confirmChans          map[string][]chan struct{}
	confirmMu             sync.Mutex

	periodicLoopsStarted   bool
	lastRelayDiscoveryTime time.Time
	relayDiscoveryFn       func() []string
	Traffic                *TrafficTracker
	isVoiceLowBandwidth  atomic.Bool

	// Cover Traffic / Decoy Messages
	CoverTrafficEnabled     bool
	CoverTrafficMinInterval time.Duration
	CoverTrafficMaxInterval time.Duration
	coverTrafficStopChan    chan struct{}
	coverTrafficMu          sync.Mutex
	isMeteredNetwork        bool

	liveEventsMu sync.Mutex
	liveEventIDs map[string]bool

	// Startup & idle blocking temporary-file cleanup (2x/day randomized)
	tempCleanupMu             sync.RWMutex
	tempCleanupActive         atomic.Bool
	activeMediaDownloads      atomic.Int32
	lastUserActivityUnix      atomic.Int64
	tempCleanupDirsMu         sync.RWMutex
	tempCleanupDirs           []string
	TempCleanupIdleThreshold  time.Duration
	TempCleanupMaxFileAge     time.Duration
	TempCleanupWindowDuration time.Duration
	TempCleanupPollInterval   time.Duration
	OnMaintenanceStateChanged func(active bool, message string)

	mu sync.RWMutex
}

// MarkEventLive marks an event ID as received after per-(relay, subID) EOSE.
func (c *NostrClient) MarkEventLive(eventID string) {
	if c == nil || eventID == "" {
		return
	}
	c.liveEventsMu.Lock()
	if c.liveEventIDs == nil {
		c.liveEventIDs = make(map[string]bool)
	}
	if len(c.liveEventIDs) > 4096 {
		c.liveEventIDs = make(map[string]bool)
	}
	c.liveEventIDs[eventID] = true
	c.liveEventsMu.Unlock()
}

// IsEventLive reports whether eventID was delivered after EOSE without consuming it.
func (c *NostrClient) IsEventLive(eventID string) bool {
	if c == nil || eventID == "" {
		return false
	}
	c.liveEventsMu.Lock()
	defer c.liveEventsMu.Unlock()
	return c.liveEventIDs[eventID]
}

// ConsumeEventLive returns whether eventID was marked live and removes it from the transient set.
func (c *NostrClient) ConsumeEventLive(eventID string) bool {
	if c == nil || eventID == "" {
		return false
	}
	c.liveEventsMu.Lock()
	defer c.liveEventsMu.Unlock()
	live := c.liveEventIDs[eventID]
	if live {
		delete(c.liveEventIDs, eventID)
	}
	return live
}

// GetClockStatus returns the current Nostr application clock diagnostics snapshot.
func (c *NostrClient) GetClockStatus() clock.ClockStatus {
	return clock.Status()
}

func (c *NostrClient) findMessageByIDLocked(msgID string) *models.Message {
	for _, m := range c.RawMessages {
		if m != nil && m.ID == msgID {
			return m
		}
	}
	for _, msgs := range c.ChatThreads {
		for _, m := range msgs {
			if m != nil && m.ID == msgID {
				return m
			}
		}
	}
	for _, th := range c.ThreadsMap {
		if th != nil {
			for _, m := range th.GetMessages() {
				if m != nil && m.ID == msgID {
					return m
				}
			}
		}
	}
	for _, rawList := range c.AreaRawMessages {
		for _, m := range rawList {
			if m != nil && m.ID == msgID {
				return m
			}
		}
	}
	for _, threadMap := range c.AreaThreadsMap {
		for _, th := range threadMap {
			if th != nil {
				for _, m := range th.GetMessages() {
					if m != nil && m.ID == msgID {
						return m
					}
				}
			}
		}
	}
	return nil
}

// UpdateMessageAttachmentLocalPath safely updates a message's local attachment path under c.mu.Lock
// and persists it to SQLite without racing against concurrent map readers.
func (c *NostrClient) UpdateMessageAttachmentLocalPath(msgID, finalPath, fileName string) {
	if c == nil || msgID == "" || finalPath == "" {
		return
	}
	c.mu.Lock()
	if m := c.findMessageByIDLocked(msgID); m != nil {
		newAtt := make(map[string]interface{}, len(m.ImageAttachment)+2)
		for k, v := range m.ImageAttachment {
			newAtt[k] = v
		}
		newAtt["path"] = finalPath
		if fileName != "" {
			newAtt["name"] = fileName
		}
		m.ImageAttachment = newAtt
	}
	st := c.Storage
	c.mu.Unlock()
	if st != nil {
		_ = st.UpdateMessageAttachmentPath(st.ProfileName, msgID, finalPath)
	}
	c.MarkSnapshotDirty()
}

// RefreshClockFromRelays probes up to 3 configured Nostr relays via Tor-aware HTTP HEAD
// to refresh HTTP Date samples (e.g. after an OS wall-clock jump while relays remain connected).
func (c *NostrClient) RefreshClockFromRelays() {
	if c == nil || !c.Running {
		return
	}
	var relayURLs []string
	if c.Storage != nil {
		relayURLs = append(relayURLs, c.Storage.Config.Relays...)
	}
	if len(relayURLs) == 0 {
		return
	}
	var httpClient *http.Client
	if c.TorMgr != nil {
		httpClient = c.TorMgr.GetHTTPClient(3500 * time.Millisecond)
	} else {
		httpClient = &http.Client{Timeout: 3500 * time.Millisecond}
	}
	probed := 0
	for _, raw := range relayURLs {
		trimmed := strings.TrimSpace(raw)
		var httpURL string
		if strings.HasPrefix(trimmed, "wss://") {
			httpURL = "https://" + strings.TrimPrefix(trimmed, "wss://")
		} else if strings.HasPrefix(trimmed, "ws://") {
			httpURL = "http://" + strings.TrimPrefix(trimmed, "ws://")
		} else {
			continue
		}
		req, err := http.NewRequest(http.MethodHead, httpURL, nil)
		if err != nil {
			continue
		}
		t0 := time.Now()
		resp, err := httpClient.Do(req)
		if err != nil {
			continue
		}
		dateHdr := resp.Header.Get("Date")
		_ = resp.Body.Close()
		if dateHdr == "" {
			continue
		}
		serverT, err := http.ParseTime(dateHdr)
		if err != nil {
			continue
		}
		if u, uErr := url.Parse(httpURL); uErr == nil && u.Host != "" {
			if clock.ObserveRelayDate(u.Host, serverT, time.Since(t0)) {
				probed++
			}
		}
		if probed >= 3 {
			break
		}
	}
}

func (c *NostrClient) getNpubLocked() string {
	if len(c.PubKeyBytes) == 0 {
		return ""
	}
	return crypto.GetNpub(c.PubKeyBytes)
}

func (c *NostrClient) getPubKeyHexLocked() string {
	if len(c.PubKeyBytes) == 0 {
		return ""
	}
	return hex.EncodeToString(c.PubKeyBytes)
}

func (c *NostrClient) GetNpub() string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.getNpubLocked()
}

func (c *NostrClient) GetPubKeyHex() string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.getPubKeyHexLocked()
}

// SetPeerPQKey records an ML-KEM-768 public encapsulation key for a peer.
func (c *NostrClient) SetPeerPQKey(peerPK string, encKeyBytes []byte) {
	if c == nil || peerPK == "" || len(encKeyBytes) != crypto.PQEncapsulationKeySize768 {
		return
	}
	c.peerPQEncKeysMu.Lock()
	if c.peerPQEncKeys == nil {
		c.peerPQEncKeys = make(map[string][]byte)
	}
	c.peerPQEncKeys[strings.ToLower(strings.TrimSpace(peerPK))] = encKeyBytes
	c.peerPQEncKeysMu.Unlock()
}

// GetPeerPQKey retrieves the cached ML-KEM-768 public encapsulation key for a peer.
func (c *NostrClient) GetPeerPQKey(peerPK string) ([]byte, bool) {
	if c == nil || peerPK == "" {
		return nil, false
	}
	c.peerPQEncKeysMu.RLock()
	defer c.peerPQEncKeysMu.RUnlock()
	if c.peerPQEncKeys == nil {
		return nil, false
	}
	key, ok := c.peerPQEncKeys[strings.ToLower(strings.TrimSpace(peerPK))]
	return key, ok
}

// PeerPQ2Key caches a peer's secondary post-quantum KEM algorithm and public encapsulation key.
type PeerPQ2Key struct {
	Alg string
	Key []byte
}

// SetPeerPQ2Key records a validated secondary PQ public key (e.g. HQC-128) for a peer.
func (c *NostrClient) SetPeerPQ2Key(peerPK, alg string, encKeyBytes []byte) {
	if c == nil || peerPK == "" || !crypto.IsSupportedPQ2Alg(alg) || len(encKeyBytes) != crypto.PQ2EncapsulationKeySize128 {
		return
	}
	c.peerPQ2KeysMu.Lock()
	if c.peerPQ2Keys == nil {
		c.peerPQ2Keys = make(map[string]PeerPQ2Key)
	}
	c.peerPQ2Keys[strings.ToLower(strings.TrimSpace(peerPK))] = PeerPQ2Key{
		Alg: alg,
		Key: append([]byte(nil), encKeyBytes...),
	}
	c.peerPQ2KeysMu.Unlock()
}

// GetPeerPQ2Key retrieves the cached secondary PQ algorithm and public encapsulation key for a peer.
func (c *NostrClient) GetPeerPQ2Key(peerPK string) (string, []byte, bool) {
	if c == nil || peerPK == "" {
		return "", nil, false
	}
	c.peerPQ2KeysMu.RLock()
	defer c.peerPQ2KeysMu.RUnlock()
	if c.peerPQ2Keys == nil {
		return "", nil, false
	}
	entry, ok := c.peerPQ2Keys[strings.ToLower(strings.TrimSpace(peerPK))]
	if !ok || !crypto.IsSupportedPQ2Alg(entry.Alg) || len(entry.Key) != crypto.PQ2EncapsulationKeySize128 {
		return "", nil, false
	}
	return entry.Alg, entry.Key, true
}

// NewUnauthenticatedClient returns an in-memory NostrClient shell with no on-disk
// profile storage, database, or keys. Used by Desktop GUI startup when no valid user
// profile exists yet so the user must create or select an account before connecting.
func NewUnauthenticatedClient(networkKey string, useTor bool) *NostrClient {
	netKey := models.SanitizeNetworkKey(networkKey)
	if netKey == "" {
		netKey = models.BBS_NETWORK_TAG
	}
	torMgr := tor.NewTorManager(useTor)
	c := &NostrClient{
		Storage:                 nil,
		NetworkKey:              netKey,
		TorMgr:                  torMgr,
		Nickname:                "",
		Area:                    "",
		Running:                 true,
		StartTimestamp:          clock.Unix(),
		ConnectedRelays:         make(map[string]bool),
		RelayConns:              make(map[string]*RelayConnection),
		SeenEvents:              make(map[string]bool),
		Threads:                 make([]*models.MessageThread, 0),
		ThreadsMap:              make(map[string]*models.MessageThread),
		RawMessages:             make([]*models.Message, 0),
		AreaThreads:             make(map[string][]*models.MessageThread),
		AreaThreadsMap:          make(map[string]map[string]*models.MessageThread),
		AreaRawMessages:         make(map[string][]*models.Message),
		ChatThreads:             make(map[string][]*models.Message),
		AreasList:               make([]*models.EchoArea, 0),
		AreasMap:                make(map[string]*models.EchoArea),
		AreaRetentionWatermarks: make(map[string]int64),
		RelayReceivers:          make(map[string]*p2pfile.RelayReceiverSession),
		RelaySenders:            make(map[string]*p2pfile.RelaySenderSession),
		OnlinePeers:             make(map[string]time.Time),
		GiftWrapMode:            true,
		ApplyModeratorBans:      true,
		recentHangups:           make(map[string]int64),
		peerCapsMap:             make(map[string]*PeerVoiceCapabilities),
		peerPQEncKeys:           make(map[string][]byte),
		outboxPendingEvents:     make(map[string]*models.Event),
		outboxEventToMsgID:      make(map[string]string),
		outboxLastSent:          make(map[string]time.Time),
		outboxWakeChan:          make(chan struct{}, 1),
		confirmChans:            make(map[string][]chan struct{}),
		blossomUploadCancels:    make(map[string]context.CancelFunc),
		Traffic:                 NewTrafficTracker(),
		TrialLimiter:            crypto.NewDefaultTrialDecryptionLimiter(),
		CoverTrafficEnabled:     true,
		CoverTrafficMinInterval: 60 * time.Second,
		CoverTrafficMaxInterval: 180 * time.Second,
		pendingAreaTS:           make(map[string]int64),
		eosePendingRelays:       make(map[string]bool),
		eoseSubs:                make(map[string]bool),
		updateChunks:            make(map[string]*updater.ChunkPayload),
		RatchetMgr:              ratchet.NewManager(),
	}
	c.TrialLimiter.SetPerRelayPolicy(crypto.DefaultPerRelayTrialLimiterCapacity, crypto.DefaultPerRelayTrialLimiterRefillRate)
	return c
}

func NewNostrClient(profileName, areaName string, useTor bool) (*NostrClient, error) {
	return NewNostrClientWithNetwork(profileName, areaName, useTor, "")
}

func NewNostrClientWithNetwork(profileName, areaName string, useTor bool, networkKey string) (*NostrClient, error) {
	if err := models.ValidateProfileName(profileName); err != nil {
		return nil, err
	}
	ps, err := storage.NewProfileStorageWithNetwork(profileName, networkKey)
	if err != nil {
		netDisp := storage.GetNetworkDisplayName(networkKey)
		ps, err = storage.EnsureNativeProfile(profileName, networkKey, netDisp, nil)
		if err != nil {
			return nil, err
		}
	}

	netKey := ps.NetworkKey
	if netKey == "" {
		netKey = models.BBS_NETWORK_TAG
	}

	privBytes, _ := hex.DecodeString(ps.Config.PrivHex)
	pubBytes, _ := hex.DecodeString(ps.Config.PubHex)

	if areaName == "" {
		areaName = ps.Config.Area
	}

	torMgr := tor.NewTorManager(useTor)

	c := &NostrClient{
		Storage:                 ps,
		NetworkKey:              netKey,
		TorMgr:                  torMgr,
		PubKeyBytes:             pubBytes,
		Nickname:                ps.Config.Nickname,
		Area:                    "",
		Running:                 true,
		StartTimestamp:          clock.Unix(),
		ConnectedRelays:         make(map[string]bool),
		RelayConns:              make(map[string]*RelayConnection),
		SeenEvents:              make(map[string]bool),
		Threads:                 make([]*models.MessageThread, 0),
		ThreadsMap:              make(map[string]*models.MessageThread),
		RawMessages:             make([]*models.Message, 0),
		AreaThreads:             make(map[string][]*models.MessageThread),
		AreaThreadsMap:          make(map[string]map[string]*models.MessageThread),
		AreaRawMessages:         make(map[string][]*models.Message),
		ChatThreads:             make(map[string][]*models.Message),
		AreasList:               make([]*models.EchoArea, 0),
		AreasMap:                make(map[string]*models.EchoArea),
		AreaRetentionWatermarks: make(map[string]int64),
		RelayReceivers:          make(map[string]*p2pfile.RelayReceiverSession),
		RelaySenders:            make(map[string]*p2pfile.RelaySenderSession),
		OnlinePeers:             make(map[string]time.Time),
		PrivacyStealthMode:      false, // Stealth OFF by default (messages visible)
		GiftWrapMode:            true,  // NIP-59 Gift Wrap ON by default for private messages
		BurnOnReadMode:          false,
		EphemeralP2PMode:        false,
		ApplyModeratorBans:      true, // Echo moderation bans ON by default
		recentHangups:           make(map[string]int64),
		peerCapsMap:             make(map[string]*PeerVoiceCapabilities),
		peerPQEncKeys:           make(map[string][]byte),
		outboxPendingEvents:     make(map[string]*models.Event),
		outboxEventToMsgID:      make(map[string]string),
		outboxLastSent:          make(map[string]time.Time),
		outboxWakeChan:          make(chan struct{}, 1),
		confirmChans:            make(map[string][]chan struct{}),
		blossomUploadCancels:    make(map[string]context.CancelFunc),
		Traffic:                 NewTrafficTracker(),
		TrialLimiter:            crypto.NewDefaultTrialDecryptionLimiter(),
		CoverTrafficEnabled:     true,
		CoverTrafficMinInterval: 60 * time.Second,
		CoverTrafficMaxInterval: 180 * time.Second,
		pendingAreaTS:           make(map[string]int64),
		eosePendingRelays:       make(map[string]bool),
		eoseSubs:                make(map[string]bool),
		updateChunks:            make(map[string]*updater.ChunkPayload),
	}
	if err := c.SetPrivKey(privBytes); err != nil {
		return nil, fmt.Errorf("failed to lock private key in off-heap memory: %w", err)
	}
	security.ZeroBytes(privBytes)
	// Note: Periodic traffic reporting to disk is disabled to conserve mobile battery and reduce flash wear
	c.TrialLimiter.SetPerRelayPolicy(crypto.DefaultPerRelayTrialLimiterCapacity, crypto.DefaultPerRelayTrialLimiterRefillRate)

	c.RatchetMgr = ratchet.NewManager()
	if c.Storage != nil {
		c.RatchetMgr.SetStorageCallbacks(
			func(peerPK string, stateJSON string) error {
				return c.Storage.SaveRatchetSession(peerPK, stateJSON)
			},
			func(peerPK string) (string, error) {
				return c.Storage.LoadRatchetSession(peerPK)
			},
			func(peerPK string) error {
				return c.Storage.DeleteRatchetSession(peerPK)
			},
		)
	}

	if len(privBytes) == 32 {
		if dk, ekBytes, err := crypto.DerivePQKeyPairFromSeed(privBytes); err == nil {
			c.PQDecapKey = dk
			c.PQEncKeyBytes = ekBytes
		}
		if dk2, ek2Bytes, err := crypto.DerivePQ2KeyPairFromSeed(privBytes); err == nil {
			c.PQ2Alg = crypto.PQ2AlgHQC128V5
			c.PQ2DecapKey = dk2
			c.PQ2EncKeyBytes = ek2Bytes
		}
	}

	c.UnfoldThreadsByDefault = false
	c.InitDefaultAreas()
	c.loadAreaRetentionWatermarks()
	c.loadPersistedMessages()
	c.loadPersistedFileTransfers()

	if c.Storage != nil {
		if cachedOff, cachedUTC, ok := c.Storage.LoadClockState(); ok {
			clock.RestoreCached(cachedOff, cachedUTC)
		}
		clock.SetOnPersist(func(offsetSec, lastKnownUTC int64) {
			if c.Storage != nil {
				_ = c.Storage.SaveClockState(offsetSec, lastKnownUTC)
			}
		})
	}
	clock.SetOnLargeShift(func(oldOffset, newOffset time.Duration) {
		logger.Log("CLOCK_SYNC", "Nostr clock shifted significantly (%v -> %v); triggering relay resubscription", oldOffset.Round(time.Second), newOffset.Round(time.Second))
		go c.ResubscribeRelays()
	})
	clock.SetOnOSJump(func() {
		logger.Log("CLOCK_SYNC", "OS wall-clock jump detected; refreshing Nostr relay Date samples")
		go c.RefreshClockFromRelays()
	})

	if netKey != models.BBS_NETWORK_TAG && c.CanCreateArea() {
		meta := storage.GetNetworkMeta(netKey)
		netName := ""
		if meta != nil {
			netName = meta.Name
		}
		_, _ = c.EnsureNetworkGeneralArea(netName)
	}

	if areaName == "" || (netKey != models.BBS_NETWORK_TAG && (areaName == "RU.NOSTR.BBS" || areaName == "NETMAIL")) {
		if len(c.AreasList) > 1 {
			areaName = c.AreasList[1].Name
		} else {
			areaName = "NETMAIL"
		}
	}
	if areaName != "NETMAIL" {
		areaName = storage.CanonicalAreaName(areaName)
	}
	c.SwitchArea(areaName)
	logger.Init(c.Nickname)

	c.SecretGroups = secretgroups.NewManager(
		ps.DataDir,
		profileName,
		ps.Config.PrivHex,
		ps.Config.PubHex,
		c.Nickname,
		func(ev *models.Event) error {
			go c.BroadcastEvent(ev)
			return nil
		},
	)
	c.SecretGroups.SetPeerPQKeyGetter(func(pk string) []byte {
		key, ok := c.GetPeerPQKey(pk)
		if ok {
			return key
		}
		return nil
	})
	c.SecretGroups.SetPeerPQ2KeyGetter(func(pk string) (string, []byte) {
		alg, key, ok := c.GetPeerPQ2Key(pk)
		if ok {
			return alg, key
		}
		return "", nil
	})
	c.wireSecretGroupsMediaTransport()
	c.SecretGroups.SetCallbacks(
		func(msg *secretgroups.GroupMessage) {
			// On incoming or outgoing secret group message
		},
		func() {
			// On group update
			c.ResubscribeRelays()
		},
		func(st secretgroups.VoiceRoomState) {
			// On voice state update
		},
	)
	c.SecretGroups.SetVoiceRelayTransport(
		func(ev *models.Event, primary, backup, dual string) {
			c.SendAudioEvent(ev, primary, backup, dual)
		},
		func() (string, string) {
			return c.SelectBestStreamingVoiceRelays()
		},
	)
	c.SecretGroups.SetVoiceRoomRelayManager(
		func(topic, primary, backup string) {
			c.SubscribeVoiceRoom(topic, primary, backup)
		},
		func(topic string) {
			c.UnsubscribeVoiceRoom(topic)
		},
		func() map[string]int {
			return c.GetRelayLatencies()
		},
		func(relayURL string) bool {
			c.mu.RLock()
			rc := c.getRelayConnLocked(relayURL)
			c.mu.RUnlock()
			return rc != nil && rc.IsConnected()
		},
	)
	c.SecretGroups.SetNickResolver(c.ResolveNick)
	c.SecretGroups.SetPubKeyResolver(c.ResolveTargetPubkey)
	c.SecretGroups.SetTorActiveResolver(c.IsTorActive)
	c.SecretGroups.SetOnInviteJoined(c.recordGroupInviteInPrivateChat)

	if c.TorMgr != nil {
		c.TorMgr.SetOnStateChange(func(isTorRunning, isEnabled bool) {
			c.ReconnectAllRelays()
		})
	}
	c.TouchUserActivity()
	c.RunStartupTempCleanup()
	c.LoadCachedUpdateManifest()
	go c.startOutboxWorker()
	return c, nil
}

// recordGroupInviteInPrivateChat inserts a private NETMAIL message from the inviter containing a
// clickable voq://secret-group link so the user sees the group invitation directly in their 1-on-1 chat.
func (c *NostrClient) recordGroupInviteInPrivateChat(groupID, groupTitle, inviterPK, inviterNick string, inviteTS int64) {
	if c == nil || groupID == "" {
		return
	}
	inviterPK = strings.ToLower(strings.TrimSpace(inviterPK))
	if inviterPK == "" {
		return
	}
	myPKHex := ""
	if len(c.PubKeyBytes) == 32 {
		myPKHex = strings.ToLower(hex.EncodeToString(c.PubKeyBytes))
	}
	if myPKHex != "" && strings.EqualFold(inviterPK, myPKHex) {
		return
	}

	title := strings.TrimSpace(groupTitle)
	if title == "" {
		title = "Secret Group"
	}
	nick := strings.TrimSpace(inviterNick)
	if nick == "" {
		nick = c.ResolveNick(inviterPK)
	}
	if nick == "" {
		nick = inviterPK[:min(8, len(inviterPK))]
	}
	if inviteTS <= 0 {
		inviteTS = clock.Unix()
	}

	msgID := fmt.Sprintf("sg_invite_dm_%s_%s", groupID, inviterPK[:min(12, len(inviterPK))])

	// Deduplicate against existing NETMAIL / ChatThreads entries
	c.mu.RLock()
	for _, m := range c.ChatThreads[inviterPK] {
		if m != nil && m.ID == msgID {
			c.mu.RUnlock()
			return
		}
	}
	for _, m := range c.AreaRawMessages["NETMAIL"] {
		if m != nil && m.ID == msgID {
			c.mu.RUnlock()
			return
		}
	}
	myNick := c.Nickname
	c.mu.RUnlock()

	inviteURI := fmt.Sprintf("voq://secret-group?id=%s&title=%s", url.QueryEscape(groupID), url.QueryEscape(title))
	msgBody := fmt.Sprintf("🔐 Invitation to secret group \"%s\"\n%s", title, inviteURI)

	msgObj := &models.Message{
		ID:       msgID,
		Type:     "🔒 NETMAIL (E2E)",
		From:     nick,
		FromPK:   inviterPK,
		To:       myNick,
		Subj:     fmt.Sprintf("Group invitation: %s", title),
		DateStr:  models.FormatTimestamp(inviteTS),
		TS:       inviteTS,
		Body:     msgBody,
		IsE2E:    true,
		PeerPK:   inviterPK,
		PeerNick: nick,
		Status:   "sent",
	}

	c.mu.Lock()
	c.appendChatThreadMessage(inviterPK, msgObj)
	c.mu.Unlock()

	c.InsertMessageIntoThreads(msgObj)
	if c.Storage != nil {
		c.Storage.SavePeer(inviterPK, nick, "netmail")
	}
	if c.OnMessageReceived != nil {
		cb := c.OnMessageReceived
		go cb("NETMAIL", msgObj)
	}
	if c.OnIncomingDM != nil {
		cb := c.OnIncomingDM
		snippet := fmt.Sprintf("🔐 Group invitation \"%s\"", title)
		go cb(&models.IncomingDMNotification{
			ID:       msgID,
			FromNick: nick,
			FromPK:   inviterPK,
			Subject:  msgObj.Subj,
			Body:     msgBody,
			Snippet:  snippet,
			DateStr:  msgObj.DateStr,
			TS:       inviteTS,
			IsLive:   true,
		})
	}
	logger.Log("SECRET_GROUP_INVITE_DM", "Recorded secret group invite '%s' (%s) in private chat with %s", title, groupID, nick)
}

// IsConnected reports whether at least one relay connection is currently active and healthy.
func (c *NostrClient) IsConnected() bool {
	if c == nil {
		return false
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	for _, rc := range c.RelayConns {
		if rc != nil && rc.IsConnected() {
			return true
		}
	}
	return false
}

func (c *NostrClient) SetPrivacyOptions(_ bool, burnOnRead, ephemeral bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.GiftWrapMode = true
	if ephemeral {
		c.EphemeralP2PMode = true
		c.BurnOnReadMode = false
	} else if burnOnRead {
		c.EphemeralP2PMode = false
		c.BurnOnReadMode = true
	} else {
		c.EphemeralP2PMode = false
		c.BurnOnReadMode = false
	}
	c.MarkSnapshotDirty()
}

func (c *NostrClient) GetPrivacyOptions() (bool, bool, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return true, c.BurnOnReadMode, c.EphemeralP2PMode
}

func (c *NostrClient) ToggleGiftWrapMode() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.GiftWrapMode = true
	c.MarkSnapshotDirty()
	return true
}

func (c *NostrClient) ToggleEphemeralMode() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.EphemeralP2PMode = !c.EphemeralP2PMode
	if c.EphemeralP2PMode {
		c.BurnOnReadMode = false
	}
	c.MarkSnapshotDirty()
	return c.EphemeralP2PMode
}

func (c *NostrClient) ToggleBurnOnReadMode() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.BurnOnReadMode = !c.BurnOnReadMode
	if c.BurnOnReadMode {
		c.EphemeralP2PMode = false
	}
	c.MarkSnapshotDirty()
	return c.BurnOnReadMode
}

func (c *NostrClient) SetStatus(msg string) {
	c.mu.Lock()
	c.StatusMsg = msg
	c.StatusTime = time.Now()
	c.mu.Unlock()
	c.MarkSnapshotDirty()
}

func (c *NostrClient) GetStatus() string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if time.Since(c.StatusTime) > 8*time.Second {
		return ""
	}
	return c.StatusMsg
}

func (c *NostrClient) SwitchNetwork(newNetworkKey string) error {
	newNetKey := models.SanitizeNetworkKey(newNetworkKey)
	if newNetKey == c.NetworkKey {
		return nil
	}

	profName := "default"
	if c.Storage != nil && c.Storage.ProfileName != "" {
		profName = c.Storage.ProfileName
	} else if c.Nickname != "" {
		profName = c.Nickname
	}

	// 1. Load or create storage for new network
	newStorage, err := storage.NewProfileStorageWithNetwork(profName, newNetKey)
	if err != nil {
		netDisp := storage.GetNetworkDisplayName(newNetKey)
		_ = c.WithPrivKey(func(priv []byte) error {
			newStorage, err = storage.EnsureNativeProfile(profName, newNetKey, netDisp, priv)
			return err
		})
		if err != nil {
			return err
		}
	}

	c.mu.Lock()
	oldStorage := c.Storage
	if newNetKey != models.BBS_NETWORK_TAG {
		myPK := hex.EncodeToString(c.PubKeyBytes)
		if storage.GetNetworkCreatorPK(newNetKey) == "" && myPK != "" {
			_ = storage.SetNetworkCreatorPK(newNetKey, myPK)
		}
		newStorage.AddSavedNetworkWithCreator("", newNetKey, storage.GetNetworkCreatorPK(newNetKey))
	}
	c.Storage = newStorage
	if c.RatchetMgr != nil {
		c.RatchetMgr.SetStorageCallbacks(
			func(peerPK string, stateJSON string) error {
				return newStorage.SaveRatchetSession(peerPK, stateJSON)
			},
			func(peerPK string) (string, error) {
				return newStorage.LoadRatchetSession(peerPK)
			},
			func(peerPK string) error {
				return newStorage.DeleteRatchetSession(peerPK)
			},
		)
	}
	c.NetworkKey = newNetKey
	c.ChannelID = models.BBS_NETWORK_TAG
	if newNetKey != models.BBS_NETWORK_TAG {
		c.ChannelID = newNetKey
	}
	var newPrivToLock []byte
	if newStorage.Config.PrivHex != "" {
		if privB, err := hex.DecodeString(newStorage.Config.PrivHex); err == nil {
			newPrivToLock = privB
			if dk, ekBytes, err := crypto.DerivePQKeyPairFromSeed(privB); err == nil {
				c.PQDecapKey = dk
				c.PQEncKeyBytes = ekBytes
			}
			if dk2, ek2Bytes, err := crypto.DerivePQ2KeyPairFromSeed(privB); err == nil {
				if c.PQ2DecapKey != nil {
					c.PQ2DecapKey.Destroy()
				}
				c.PQ2Alg = crypto.PQ2AlgHQC128V5
				c.PQ2DecapKey = dk2
				c.PQ2EncKeyBytes = ek2Bytes
			}
		}
	}
	if newStorage.Config.PubHex != "" {
		if pubB, err := hex.DecodeString(newStorage.Config.PubHex); err == nil {
			c.PubKeyBytes = pubB
		}
	}
	if newStorage.Config.Nickname != "" {
		c.Nickname = newStorage.Config.Nickname
	}

	// 2. Clear threads, messages and state for old network
	c.Threads = make([]*models.MessageThread, 0)
	c.ThreadsMap = make(map[string]*models.MessageThread)
	c.RawMessages = make([]*models.Message, 0)
	c.AreaThreads = make(map[string][]*models.MessageThread)
	c.AreaThreadsMap = make(map[string]map[string]*models.MessageThread)
	c.AreaRawMessages = make(map[string][]*models.Message)
	c.ChatThreads = make(map[string][]*models.Message)
	c.AreasList = make([]*models.EchoArea, 0)
	c.AreasMap = make(map[string]*models.EchoArea)
	c.AreaRetentionWatermarks = make(map[string]int64)
	c.OnlinePeers = make(map[string]time.Time)
	c.SeenEvents = make(map[string]bool)
	c.LastNetworkSwitchTime = clock.Unix()
	c.IncomingCall = nil
	c.IncomingDM = nil
	c.pendingUnauthorizedDMs = nil
	if c.ActiveCall != nil {
		c.ActiveCall.Stop()
		c.ActiveCall = nil
		c.ActiveCallAnswered = false
		c.ActiveCallPeer = nil
	}

	c.InitDefaultAreas()
	c.mu.Unlock()
	if len(newPrivToLock) > 0 {
		_ = c.SetPrivKey(newPrivToLock)
		security.ZeroBytes(newPrivToLock)
	}

	c.eoseSubsMu.Lock()
	c.eoseSubs = make(map[string]bool)
	c.eoseSubsMu.Unlock()

	if oldStorage != nil && oldStorage != newStorage {
		go func(st *storage.ProfileStorage) {
			_ = st.Close()
		}(oldStorage)
	}

	// Load stored messages for the newly selected network
	c.loadAreaRetentionWatermarks()
	c.loadPersistedMessages()
	c.loadPersistedFileTransfers()

	if newNetKey != models.BBS_NETWORK_TAG && c.CanCreateArea() {
		meta := storage.GetNetworkMeta(newNetKey)
		netName := ""
		if meta != nil {
			netName = meta.Name
		}
		_, _ = c.EnsureNetworkGeneralArea(netName)
	}

	c.mu.RLock()
	curArea := "NETMAIL"
	if len(c.AreasList) > 1 {
		curArea = c.AreasList[1].Name
	}
	c.mu.RUnlock()

	c.SwitchArea(curArea)

	c.initialDMSyncDone.Store(false)
	if c.SecretGroups != nil {
		c.SecretGroups.Rebind(
			newStorage.DataDir,
			profName,
			newStorage.Config.PrivHex,
			newStorage.Config.PubHex,
			c.Nickname,
		)
	}

	// 3. Start/reconcile relays according to new network config and resubscribe
	go c.StartRelays()
	c.ResubscribeRelays()

	go func() {
		time.Sleep(1 * time.Second)
		if c != nil && c.Running {
			c.PublishUserAreasList()
		}
	}()

	if c.Storage != nil && c.Storage.ProfileName != "" {
		storage.SaveLastSession(c.Storage.ProfileName, newNetKey)
	}
	c.SetStatus(fmt.Sprintf("🌐 Network: %s", newNetKey))
	return nil
}

func (c *NostrClient) SwitchProfile(profileName, networkKey string) error {
	cleanProfile := strings.TrimSpace(profileName)
	if err := models.ValidateProfileName(cleanProfile); err != nil {
		return err
	}

	netKey := models.SanitizeNetworkKey(networkKey)
	if netKey == "" {
		if c.NetworkKey != "" {
			netKey = c.NetworkKey
		} else {
			netKey = models.BBS_NETWORK_TAG
		}
	}

	// 1. Load or create storage for requested profile & network
	newStorage, err := storage.NewProfileStorageWithNetwork(cleanProfile, netKey)
	if err != nil {
		netDisp := storage.GetNetworkDisplayName(netKey)
		_ = c.WithPrivKey(func(priv []byte) error {
			newStorage, err = storage.EnsureNativeProfile(cleanProfile, netKey, netDisp, priv)
			return err
		})
		if err != nil {
			return err
		}
	}

	c.mu.Lock()
	oldStorage := c.Storage
	if netKey != models.BBS_NETWORK_TAG {
		newStorage.AddSavedNetwork(netKey)
	}
	c.Storage = newStorage
	c.RatchetMgr = ratchet.NewManager()
	c.RatchetMgr.SetStorageCallbacks(
		func(peerPK string, stateJSON string) error {
			return newStorage.SaveRatchetSession(peerPK, stateJSON)
		},
		func(peerPK string) (string, error) {
			return newStorage.LoadRatchetSession(peerPK)
		},
		func(peerPK string) error {
			return newStorage.DeleteRatchetSession(peerPK)
		},
	)
	c.NetworkKey = netKey
	c.ChannelID = models.BBS_NETWORK_TAG
	if netKey != models.BBS_NETWORK_TAG {
		c.ChannelID = netKey
	}

	var newPrivToLock []byte
	if newStorage.Config.PrivHex != "" {
		if privB, err := hex.DecodeString(newStorage.Config.PrivHex); err == nil {
			newPrivToLock = privB
			if dk, ekBytes, err := crypto.DerivePQKeyPairFromSeed(privB); err == nil {
				c.PQDecapKey = dk
				c.PQEncKeyBytes = ekBytes
			}
			if dk2, ek2Bytes, err := crypto.DerivePQ2KeyPairFromSeed(privB); err == nil {
				if c.PQ2DecapKey != nil {
					c.PQ2DecapKey.Destroy()
				}
				c.PQ2Alg = crypto.PQ2AlgHQC128V5
				c.PQ2DecapKey = dk2
				c.PQ2EncKeyBytes = ek2Bytes
			}
		}
	}
	if newStorage.Config.PubHex != "" {
		if pubB, err := hex.DecodeString(newStorage.Config.PubHex); err == nil {
			c.PubKeyBytes = pubB
		}
	}
	if newStorage.Config.Nickname != "" {
		c.Nickname = newStorage.Config.Nickname
	} else {
		c.Nickname = cleanProfile
	}

	// 2. Clear threads, messages and state for new profile session
	c.Area = ""
	c.Threads = make([]*models.MessageThread, 0)
	c.ThreadsMap = make(map[string]*models.MessageThread)
	c.RawMessages = make([]*models.Message, 0)
	c.AreaThreads = make(map[string][]*models.MessageThread)
	c.AreaThreadsMap = make(map[string]map[string]*models.MessageThread)
	c.AreaRawMessages = make(map[string][]*models.Message)
	c.ChatThreads = make(map[string][]*models.Message)
	c.AreasList = make([]*models.EchoArea, 0)
	c.AreasMap = make(map[string]*models.EchoArea)
	c.AreaRetentionWatermarks = make(map[string]int64)
	c.OnlinePeers = make(map[string]time.Time)
	c.SeenEvents = make(map[string]bool)
	c.LastNetworkSwitchTime = clock.Unix()
	c.IncomingCall = nil
	c.IncomingDM = nil
	c.pendingUnauthorizedDMs = nil
	if c.ActiveCall != nil {
		c.ActiveCall.Stop()
		c.ActiveCall = nil
		c.ActiveCallAnswered = false
		c.ActiveCallPeer = nil
	}

	c.InitDefaultAreas()
	curArea := newStorage.Config.Area
	if curArea == "" {
		if len(c.AreasList) > 1 {
			curArea = c.AreasList[1].Name
		} else {
			curArea = "NETMAIL"
		}
	}
	curArea = strings.ToUpper(strings.TrimSpace(curArea))
	c.Area = curArea
	c.mu.Unlock()
	if len(newPrivToLock) > 0 {
		_ = c.SetPrivKey(newPrivToLock)
		security.ZeroBytes(newPrivToLock)
	}
	if pol, pErr := newStorage.GetProfileSecurityPolicy(); pErr == nil {
		isSecret := strings.EqualFold(pol.PrivacyMode, "secret")
		if c.TorMgr != nil {
			c.TorMgr.SetStrictTorOnly(isSecret)
			if isSecret {
				c.TorMgr.ProbeTor()
			}
		}
		c.SetCoverTrafficEnabled(pol.CoverTrafficEnabled)
	}

	if oldStorage != nil && oldStorage != newStorage {
		_ = oldStorage.Close()
	}

	c.loadAreaRetentionWatermarks()
	c.loadPersistedMessages()
	c.loadPersistedFileTransfers()

	c.SwitchArea(curArea)

	c.initialDMSyncDone.Store(false)
	if c.SecretGroups != nil {
		c.SecretGroups.Rebind(
			newStorage.DataDir,
			cleanProfile,
			newStorage.Config.PrivHex,
			newStorage.Config.PubHex,
			c.Nickname,
		)
	} else {
		c.SecretGroups = secretgroups.NewManager(
			newStorage.DataDir,
			cleanProfile,
			newStorage.Config.PrivHex,
			newStorage.Config.PubHex,
			c.Nickname,
			func(ev *models.Event) error {
				go c.BroadcastEvent(ev)
				return nil
			},
		)
		c.SecretGroups.SetPeerPQKeyGetter(func(pk string) []byte {
			key, ok := c.GetPeerPQKey(pk)
			if ok {
				return key
			}
			return nil
		})
		c.SecretGroups.SetPeerPQ2KeyGetter(func(pk string) (string, []byte) {
			alg, key, ok := c.GetPeerPQ2Key(pk)
			if ok {
				return alg, key
			}
			return "", nil
		})
		c.SecretGroups.SetCallbacks(
			func(msg *secretgroups.GroupMessage) {},
			func() { c.ResubscribeRelays() },
			func(st secretgroups.VoiceRoomState) {},
		)
	}
	c.wireSecretGroupsMediaTransport()

	// 3. Start/reconcile relays according to new profile config
	go c.StartRelays()

	// 4. Force clean reconnect on all relays so the new profile starts with fresh subscriptions and no leaked state
	c.mu.RLock()
	conns := make([]*RelayConnection, 0, len(c.RelayConns))
	for _, rc := range c.RelayConns {
		conns = append(conns, rc)
	}
	c.mu.RUnlock()

	go func() {
		for _, rc := range conns {
			rc.Reconnect()
		}
	}()

	storage.SaveLastSession(cleanProfile, netKey)
	c.SetStatus(fmt.Sprintf("👤 Profile: %s (%s)", c.Nickname, netKey))
	return nil
}

// GetNetworkCreatorPK returns the Nostr hex public key of the network creator / coordinator
func (c *NostrClient) GetNetworkCreatorPK() string {
	if c == nil {
		return ""
	}
	netKey := c.NetworkKey
	if netKey == models.BBS_NETWORK_TAG || netKey == "" {
		return ""
	}
	return storage.GetNetworkCreatorPK(netKey)
}

// SetNetworkCreatorPK stores/locks the creator public key for the current network
func (c *NostrClient) SetNetworkCreatorPK(creatorPK string) {
	if c == nil {
		return
	}
	netKey := c.NetworkKey
	if netKey == models.BBS_NETWORK_TAG || netKey == "" {
		return
	}
	_ = storage.SetNetworkCreatorPK(netKey, creatorPK)
}

// CanCreateArea checks if the current user profile has permissions to create echo conferences on the active network
func (c *NostrClient) CanCreateArea() bool {
	if c == nil {
		return false
	}
	netKey := c.NetworkKey
	pubKey := hex.EncodeToString(c.PubKeyBytes)

	// In the public BBS network, nobody can create conferences for now
	if netKey == models.BBS_NETWORK_TAG || netKey == "" {
		return false
	}

	// In secret networks, only the network creator can create conferences
	creatorPK := storage.GetNetworkCreatorPK(netKey)
	if creatorPK == "" {
		return false
	}
	return strings.EqualFold(creatorPK, pubKey)
}

func (c *NostrClient) IsTorActive() bool {
	if c == nil || c.TorMgr == nil {
		return false
	}
	return c.TorMgr.IsActive()
}

// SetVoiceLowBandwidth forces low-bandwidth mode (Codec2-only downstream subscription)
func (c *NostrClient) SetVoiceLowBandwidth(low bool) {
	if c != nil {
		c.isVoiceLowBandwidth.Store(low)
	}
}

// IsVoiceLowBandwidth returns true if low-bandwidth mode is active
func (c *NostrClient) IsVoiceLowBandwidth() bool {
	if c == nil {
		return false
	}
	return c.isVoiceLowBandwidth.Load()
}

// GetRecommendedCallMode returns the default recommended calling mode.

func (c *NostrClient) ToggleTor() bool {
	if c.TorMgr == nil {
		return false
	}
	c.TorMgr.ProbeTor()
	newState := c.TorMgr.Toggle()
	c.ReconnectAllRelays()
	return newState
}

// SetTorEnabled enables or disables Tor routing.
func (c *NostrClient) SetTorEnabled(enabled bool) {
	if c.TorMgr == nil {
		return
	}
	c.TorMgr.ProbeTor()
	c.TorMgr.SetEnabled(enabled, true)
	c.ReconnectAllRelays()
}

// DownloadAndDecryptMedia downloads an encrypted media blob over Tor (or direct if user approved), decrypts it, and saves it to downloads directory.

func (c *NostrClient) GetSeenEventsCount() int {
	if c == nil {
		return 0
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	return len(c.SeenEvents)
}

func (c *NostrClient) ForEachRelay(fn func(rc *RelayConnection)) {
	if c == nil || fn == nil {
		return
	}
	c.mu.RLock()
	conns := make([]*RelayConnection, 0, len(c.RelayConns))
	for _, rc := range c.RelayConns {
		if rc != nil {
			conns = append(conns, rc)
		}
	}
	c.mu.RUnlock()
	for _, rc := range conns {
		fn(rc)
	}
}

func (c *NostrClient) notifyModeChangeLocked() {
	if c.modeChangeChan != nil {
		close(c.modeChangeChan)
		c.modeChangeChan = make(chan struct{})
	}
}

// waitIntervalOrLowPower waits for interval when in foreground mode, or blocks on modeChangeChan
// without any running timer when in low-power mode. Returns false when the client stops running.
func (c *NostrClient) waitIntervalOrLowPower(timer *time.Timer, interval time.Duration) bool {
	if c == nil {
		return false
	}
	for {
		c.mu.Lock()
		if !c.Running {
			c.mu.Unlock()
			return false
		}
		if c.modeChangeChan == nil {
			c.modeChangeChan = make(chan struct{})
		}
		mCh := c.modeChangeChan
		lowPower := c.isLowPowerMode
		c.mu.Unlock()

		if lowPower {
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			<-mCh
			continue
		}

		if !timer.Stop() {
			select {
			case <-timer.C:
			default:
			}
		}
		timer.Reset(interval)

		select {
		case <-timer.C:
			if !c.IsRunning() {
				return false
			}
			if c.IsLowPowerMode() {
				continue
			}
			return true
		case <-mCh:
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
		}
	}
}

func (c *NostrClient) IsLowPowerMode() bool {
	if c == nil {
		return false
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.isLowPowerMode
}

func (c *NostrClient) SetUpdateDownloading(active bool) {
	if c == nil {
		return
	}
	c.updateDownloading.Store(active)
}

func (c *NostrClient) IsUpdateDownloading() bool {
	if c == nil {
		return false
	}
	return c.updateDownloading.Load()
}

func (c *NostrClient) EnterLowPowerMode() {
	if c == nil || !c.Running {
		return
	}
	c.mu.Lock()
	if c.isLowPowerMode {
		c.mu.Unlock()
		return
	}
	hasActiveCall := (c.ActiveCall != nil && c.ActiveCall.Running)
	hasActiveTransfer := false
	for _, tr := range c.TransfersList {
		if tr != nil && tr.Status == p2pfile.StatusTransferring {
			hasActiveTransfer = true
			break
		}
	}
	hasActiveUpdate := c.IsUpdateDownloading()
	if hasActiveCall || hasActiveTransfer || hasActiveUpdate {
		c.mu.Unlock()
		logger.Log("LOW_POWER", "Skipping low-power mode: active call=%v, active transfer=%v, active update=%v", hasActiveCall, hasActiveTransfer, hasActiveUpdate)
		return
	}
	c.isLowPowerMode = true
	c.notifyModeChangeLocked()
	torMgr := c.TorMgr
	conns := make([]*RelayConnection, 0, len(c.RelayConns))
	for _, rc := range c.RelayConns {
		if rc != nil {
			conns = append(conns, rc)
		}
	}
	c.mu.Unlock()

	if torMgr != nil {
		torMgr.SetLowPowerMode(true)
	}

	logger.Log("LOW_POWER", "Entering low-power background mode: keeping Read Relays (DMs & call signaling), suspending non-read relays")
	for _, rc := range conns {
		if c.IsReadRelay(rc.URL) {
			rc.EnterLowPowerMode()
		} else {
			rc.SuspendForLowPower()
		}
	}
}

func (c *NostrClient) ExitLowPowerMode() {
	if c == nil || !c.Running {
		return
	}
	c.mu.RLock()
	wasLowPower := c.isLowPowerMode
	c.mu.RUnlock()

	if wasLowPower {
		logger.Log("LOW_POWER", "Exiting low-power background mode: waking suspended relays & syncing delta")
		c.Resume()
	}
}

func (c *NostrClient) Resume() {
	if c == nil || !c.Running {
		return
	}
	c.mu.Lock()
	wasLowPower := c.isLowPowerMode
	if !wasLowPower && !c.lastResumeTime.IsZero() && time.Since(c.lastResumeTime) < 3*time.Second {
		c.mu.Unlock()
		return
	}
	c.isLowPowerMode = false
	c.notifyModeChangeLocked()
	c.lastResumeTime = time.Now()
	torMgr := c.TorMgr
	conns := make([]*RelayConnection, 0, len(c.RelayConns))
	for _, rc := range c.RelayConns {
		if rc != nil {
			conns = append(conns, rc)
		}
	}
	hasActiveTransfer := false
	for _, tr := range c.TransfersList {
		if tr != nil && tr.Status == p2pfile.StatusTransferring {
			hasActiveTransfer = true
			break
		}
	}
	channelID := c.ChannelID
	pubKey := c.PubKeyBytes
	c.mu.Unlock()

	if torMgr != nil {
		torMgr.SetLowPowerMode(false)
	}

	var healthyLive []*RelayConnection
	for _, rc := range conns {
		if rc.IsLowPowerSuspended() {
			rc.WakeFromLowPower()
			continue
		}
		// If transfer is actively running and socket is connected, keep it intact
		if hasActiveTransfer && rc.IsConnected() {
			rc.SignalPingReset()
			healthyLive = append(healthyLive, rc)
			continue
		}
		// Probe existing connection: if still alive and responding to ping, do not tear down
		if rc.IsConnected() {
			if err := rc.Ping(); err == nil {
				// Healthy active socket, keep running without disruption
				rc.SignalPingReset()
				healthyLive = append(healthyLive, rc)
				continue
			}
			logger.Log("RESUME", "%s: zombie/stale socket detected on resume, reconnecting", rc.URL)
		}
		// Reconnect disconnected or unresponsive sockets (SubscribeArea runs on connect)
		rc.Reconnect()
	}

	if wasLowPower {
		for _, rc := range healthyLive {
			if c.IsReadRelay(rc.URL) {
				go rc.SubscribeArea(channelID, pubKey)
			}
		}
	}

	go func() {
		time.Sleep(300 * time.Millisecond)
		c.sendPresencePing()
		c.RetryPendingOutbox()
	}()
}

type TUISnapshot struct {
	Nickname           string
	Area               string
	DisplayArea        string
	NetworkKey         string
	NetworkDisplayName string
	PrivacyStealthMode bool
	GiftWrapMode       bool
	BurnOnReadMode     bool
	EphemeralP2PMode   bool
	ConnectedRelays    int
	InboxPending       int
	FileProgress       *p2pfile.FileTransferProgress
	Status             string
	VisibleItems       []*models.VisibleTreeItem
	ActiveCall         *voice.VoiceStreamSession
	ActivePeer         map[string]string
	CallAnswered       bool
	IncomingCall       map[string]interface{}
	IncomingFileOffer  *p2pfile.FileOffer
	HasFileNotice      bool
	IncomingChatReq    map[string]string
	IncomingDM         *models.IncomingDMNotification
	UpdateAvailable    bool
	UpdateVersionName  string
	UpdateVersionCode  int
	UpdateSignerCount  int
}

func (c *NostrClient) MarkSnapshotDirty() {
	c.snapMu.Lock()
	c.snapDirty = true
	c.snapMu.Unlock()
}

func (c *NostrClient) GetTUISnapshotFast() TUISnapshot {
	c.snapMu.RLock()
	if c.cachedTUISnapshot != nil {
		snap := *c.cachedTUISnapshot
		c.snapMu.RUnlock()
		return snap
	}
	c.snapMu.RUnlock()
	return c.RefreshSnapshotNow()
}

func (c *NostrClient) RefreshSnapshotNow() TUISnapshot {
	c.mu.Lock()
	snap := c.buildTUISnapshotLocked()
	c.mu.Unlock()

	c.snapMu.Lock()
	c.cachedTUISnapshot = &snap
	c.snapDirty = false
	c.snapMu.Unlock()
	return snap
}

func (c *NostrClient) buildTUISnapshotLocked() TUISnapshot {
	visible := c.getVisibleItemsLocked()
	dispArea := c.Area
	if c.Area != "NETMAIL" && c.Area != "" {
		dispArea = models.FormatDisplayArea(c.Area, c.NetworkKey)
	}

	netDisplayName := ""
	if c.Storage != nil {
		netDisplayName = c.Storage.GetNetworkDisplayName(c.NetworkKey)
	}

	snap := TUISnapshot{
		Nickname:           c.Nickname,
		Area:               c.Area,
		DisplayArea:        dispArea,
		NetworkKey:         c.NetworkKey,
		NetworkDisplayName: netDisplayName,
		PrivacyStealthMode: c.PrivacyStealthMode,
		GiftWrapMode:       c.GiftWrapMode,
		BurnOnReadMode:     c.BurnOnReadMode,
		EphemeralP2PMode:   c.EphemeralP2PMode,
		ConnectedRelays:    len(c.ConnectedRelays),
		Status:             c.StatusMsg,
		VisibleItems:       visible,
		ActiveCall:         c.ActiveCall,
		ActivePeer:         c.ActiveCallPeer,
		CallAnswered:       c.ActiveCallAnswered,
		IncomingCall:       c.IncomingCall,
		IncomingFileOffer:  c.IncomingFileOffer,
		HasFileNotice:      (c.FileReceivedNotice != nil),
		IncomingChatReq:    c.IncomingChatReq,
		IncomingDM:         c.IncomingDM,
		FileProgress:       c.LatestFileProgress,
	}

	inboxCount := 0
	for _, item := range c.TransfersList {
		if item != nil && item.Direction == p2pfile.DirIncoming && (item.Status == p2pfile.StatusPending || item.Status == p2pfile.StatusTransferring) {
			inboxCount++
		}
	}
	snap.InboxPending = inboxCount

	if models.IsSelfUpdaterEnabled() && c.LatestUpdateManifest != nil {
		curCode, curName := updater.GetCurrentAppVersion()
		if c.LatestUpdateManifest.IsNewerThan(curCode, curName) {
			res := c.LatestUpdateManifest.Verify(curCode, clock.Unix(), nil)
			if res.Valid {
				snap.UpdateAvailable = true
				snap.UpdateVersionName = c.LatestUpdateManifest.VersionName
				snap.UpdateVersionCode = c.LatestUpdateManifest.VersionCode
				snap.UpdateSignerCount = res.ValidSignerCount
			}
		}
	}

	return snap
}

func (c *NostrClient) GetTUISnapshot() TUISnapshot {
	return c.GetTUISnapshotFast()
}

// IsRunning returns whether the client is currently active in a thread-safe manner
func (c *NostrClient) IsRunning() bool {
	if c == nil {
		return false
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.Running
}

// GetStorage returns the storage instance under read lock
func (c *NostrClient) GetStorage() *storage.ProfileStorage {
	if c == nil {
		return nil
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.Storage
}

func (c *NostrClient) StartSnapshotUpdater() {
	go func() {
		for c.IsRunning() {
			if !c.IsTUIActive.Load() {
				// Avoid waking CPU on mobile/GUI where TUI is inactive
				return
			}
			c.snapMu.RLock()
			isDirty := c.snapDirty || c.cachedTUISnapshot == nil
			c.snapMu.RUnlock()

			if isDirty && c.IsRunning() {
				c.RefreshSnapshotNow()
			}
			time.Sleep(250 * time.Millisecond)
		}
	}()
}

func (c *NostrClient) isFullSyncRequestedLocked() bool {
	if c == nil {
		return false
	}
	return time.Now().Before(c.manualRefreshUntil)
}

// IsFullSyncRequested returns true if a manual deep catchup sync is active.
func (c *NostrClient) IsFullSyncRequested() bool {
	if c == nil {
		return false
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.isFullSyncRequestedLocked()
}

// TriggerManualRefresh activates deep lookback catchup mode across catalog relays.
func (c *NostrClient) TriggerManualRefresh() {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.manualRefreshUntil = time.Now().Add(10 * time.Second)
	if c.manualRefreshTimer != nil {
		c.manualRefreshTimer.Stop()
	}
	relays := make([]*RelayConnection, 0, len(c.RelayConns))
	for _, rc := range c.RelayConns {
		if rc != nil && rc.IsConnected() {
			relays = append(relays, rc)
		}
	}
	c.manualRefreshTimer = time.AfterFunc(10*time.Second, func() {
		c.FinishManualRefresh()
	})
	c.mu.Unlock()

	logger.Log("SYNC_CATCHUP", "TriggerManualRefresh initiated across %d connected relays", len(relays))
	for _, rc := range relays {
		go func(conn *RelayConnection) {
			conn.SubscribeArea(c.ChannelID, c.PubKeyBytes)
		}(rc)
	}
}

// FinishManualRefresh commits all deferred sync timestamps and returns non-catalog relays to standby mode.
func (c *NostrClient) FinishManualRefresh() {
	if c == nil {
		return
	}
	c.mu.Lock()
	if c.manualRefreshTimer != nil {
		c.manualRefreshTimer.Stop()
		c.manualRefreshTimer = nil
	}
	c.manualRefreshUntil = time.Time{}
	c.eosePendingRelays = nil

	// Gather non-catalog secondary relays to revert them to low-traffic standby (DMs only)
	secondaryRelays := make([]*RelayConnection, 0, len(c.RelayConns))
	for _, rc := range c.RelayConns {
		if rc != nil && rc.IsConnected() && !c.IsCatalogRelay(rc.URL) {
			secondaryRelays = append(secondaryRelays, rc)
		}
	}
	c.mu.Unlock()

	c.CommitPendingSyncTS()

	for _, rc := range secondaryRelays {
		go func(conn *RelayConnection) {
			conn.SubscribeArea(c.ChannelID, c.PubKeyBytes)
		}(rc)
	}
}

func catalogSyncFeedKey(netKey string) string {
	san := models.SanitizeNetworkKey(netKey)
	if san == "" || san == "default" {
		san = models.BBS_NETWORK_TAG
	}
	return fmt.Sprintf("catalog:%s", san)
}

// GetCatalogSyncTimestamp returns the last time catalog discovery (Kind 30005/40) completed EOSE.
func (c *NostrClient) GetCatalogSyncTimestamp(netKey string) int64 {
	if c == nil || c.Storage == nil {
		return 0
	}
	return c.Storage.GetSyncState(catalogSyncFeedKey(netKey))
}

// IsInitialDMSyncPending reports whether the client has not yet completed its
// initial gdm_ (Kind 1059) EOSE sync in the current session.
func (c *NostrClient) IsInitialDMSyncPending() bool {
	if c == nil {
		return false
	}
	return !c.initialDMSyncDone.Load()
}

// MarkInitialDMSyncDone records that the initial gdm_ EOSE sync has completed.
func (c *NostrClient) MarkInitialDMSyncDone() {
	if c != nil {
		c.initialDMSyncDone.Store(true)
	}
}

// NotifyRelayEOSE records an EOSE notification from a relay during manual refresh or live subscription sync,
// advancing feed sync watermarks so subsequent reconnects only fetch incremental deltas.
func (c *NostrClient) NotifyRelayEOSE(relayURL, subID string) {
	if c == nil {
		return
	}
	c.eoseSubsMu.Lock()
	if c.eoseSubs == nil {
		c.eoseSubs = make(map[string]bool)
	}
	c.eoseSubs[subID] = true
	c.eoseSubs[relayURL+":"+subID] = true
	c.eoseSubsMu.Unlock()

	if strings.HasPrefix(subID, "gdm_") {
		c.MarkInitialDMSyncDone()
	}

	if c.Storage == nil || c.IsFullSyncRequested() {
		return
	}

	nowTS := clock.Unix()
	switch {
	case strings.HasPrefix(subID, "gecho_"):
		wm := nowTS - 120
		if wm > 0 {
			c.mu.RLock()
			netKey := c.NetworkKey
			var areaNames []string
			for _, ea := range c.AreasList {
				if ea != nil && ea.Name != "" && ea.Name != "NETMAIL" {
					areaNames = append(areaNames, ea.Name)
				}
			}
			if c.Area != "" && c.Area != "NETMAIL" {
				areaNames = append(areaNames, c.Area)
			}
			c.mu.RUnlock()
			if netKey == "" {
				netKey = models.BBS_NETWORK_TAG
			}
			_ = c.Storage.SaveSyncState("echo", wm)
			for _, aName := range areaNames {
				_ = c.Storage.SaveAreaSyncStateForNet(netKey, aName, wm)
			}
		}
	case strings.HasPrefix(subID, "gdm_"):
		wm := nowTS - 7200
		if wm > 0 {
			_ = c.Storage.SaveSyncState("dm", wm)
		}
	case strings.HasPrefix(subID, "gdir_"):
		wm := nowTS - 3600
		if wm > 0 {
			c.mu.RLock()
			netKey := c.NetworkKey
			c.mu.RUnlock()
			if netKey == "" {
				netKey = models.BBS_NETWORK_TAG
			}
			c.AdvanceDirectorySyncTimestamp(netKey, wm)
		}
	case strings.HasPrefix(subID, "guareas_"):
		c.mu.RLock()
		netKey := c.NetworkKey
		c.mu.RUnlock()
		if netKey == "" {
			netKey = models.BBS_NETWORK_TAG
		}
		_ = c.Storage.SaveSyncState(catalogSyncFeedKey(netKey), nowTS)
	case strings.HasPrefix(subID, "sg_"):
		wm := nowTS - 120
		if wm > 0 {
			_ = c.Storage.SaveSyncState("sg", wm)
		}
	}
}

// AreSubscriptionsReady reports whether at least one relay has established active subscriptions
// and confirmed them via EOSE or successful registration.
func (c *NostrClient) AreSubscriptionsReady() bool {
	if c == nil || !c.IsConnected() {
		return false
	}
	c.mu.RLock()
	defer c.mu.RUnlock()

	for _, rc := range c.RelayConns {
		if rc != nil && rc.IsConnected() {
			rc.mu.Lock()
			hasDMSub := false
			for sID := range rc.activeSubs {
				if strings.HasPrefix(sID, "gdm_") {
					hasDMSub = true
					break
				}
			}
			rc.mu.Unlock()

			if hasDMSub {
				c.eoseSubsMu.RLock()
				for sID := range c.eoseSubs {
					if strings.HasPrefix(sID, "gdm_") {
						c.eoseSubsMu.RUnlock()
						return true
					}
				}
				c.eoseSubsMu.RUnlock()
			}
		}
	}
	return false
}

// WaitForSubscriptionsReady waits up to timeout for relay connections and active subscriptions
// to be confirmed via EOSE before returning.
func (c *NostrClient) WaitForSubscriptionsReady(timeout time.Duration) bool {
	if c == nil {
		return false
	}
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if c.AreSubscriptionsReady() {
			return true
		}
		// Fallback: if connected and subscriptions are sent, after half the timeout accept active connection as ready
		if time.Now().After(deadline.Add(-timeout/2)) && c.IsConnected() {
			c.mu.RLock()
			for _, rc := range c.RelayConns {
				if rc != nil && rc.IsConnected() {
					rc.mu.Lock()
					hasSubs := len(rc.activeSubs) > 0
					rc.mu.Unlock()
					if hasSubs {
						c.mu.RUnlock()
						return true
					}
				}
			}
			c.mu.RUnlock()
		}
		time.Sleep(20 * time.Millisecond)
	}
	return c.AreSubscriptionsReady()
}

// RecordPendingSyncTS stores the maximum timestamp encountered during a full sync sweep
// without prematurely advancing the database sync watermark.
func (c *NostrClient) RecordPendingSyncTS(area string, ts int64) {
	if c == nil || area == "" || ts <= 0 {
		return
	}
	c.pendingSyncMu.Lock()
	defer c.pendingSyncMu.Unlock()
	if c.pendingAreaTS == nil {
		c.pendingAreaTS = make(map[string]int64)
	}
	if ts > c.pendingAreaTS[area] {
		c.pendingAreaTS[area] = ts
	}
}

// CommitPendingSyncTS commits the deferred sync timestamps to database storage and clears the buffer.
func (c *NostrClient) CommitPendingSyncTS() {
	if c == nil || c.Storage == nil {
		return
	}
	c.pendingSyncMu.Lock()
	toCommit := make(map[string]int64, len(c.pendingAreaTS))
	for a, ts := range c.pendingAreaTS {
		toCommit[a] = ts
	}
	c.pendingAreaTS = make(map[string]int64)
	c.pendingSyncMu.Unlock()

	var maxTS int64
	for area, ts := range toCommit {
		if ts > 0 {
			_ = c.Storage.SaveAreaSyncStateForNet(c.NetworkKey, area, ts)
			if ts > maxTS {
				maxTS = ts
			}
			logger.Log("SYNC_CATCHUP", "Committed pending sync TS for area %s (net=%s): %d", area, c.NetworkKey, ts)
		}
	}
	if maxTS > 0 {
		_ = c.Storage.SaveSyncState("echo", maxTS)
	}
}

// RevertSecondaryRelaysToEconomic closes echo catchup subscriptions on secondary relays,
// returning the client to economic standby mode (listening only via top-2 read relays).
func (c *NostrClient) RevertSecondaryRelaysToEconomic() {
	if c == nil {
		return
	}
	c.mu.RLock()
	relays := make([]*RelayConnection, 0, len(c.RelayConns))
	for _, rc := range c.RelayConns {
		if rc != nil && rc.IsConnected() {
			relays = append(relays, rc)
		}
	}
	c.mu.RUnlock()

	for _, rc := range relays {
		if !c.IsCatalogRelay(rc.URL) {
			rc.CloseEchoCatchupSubs()
		}
	}
}

func (c *NostrClient) Close() {
	if c == nil {
		return
	}
	c.mu.Lock()
	if !c.Running {
		c.mu.Unlock()
		return
	}
	c.Running = false
	c.notifyModeChangeLocked()
	if c.manualRefreshTimer != nil {
		c.manualRefreshTimer.Stop()
		c.manualRefreshTimer = nil
	}
	if c.ActiveCall != nil {
		c.ActiveCall.Stop()
	}
	conns := c.RelayConns
	c.RelayConns = make(map[string]*RelayConnection)
	st := c.Storage
	c.Storage = nil
	torMgr := c.TorMgr
	c.mu.Unlock()

	c.WakeOutboxWorker()
	if torMgr != nil {
		torMgr.Close()
	}

	go func() {
		for _, rc := range conns {
			if rc != nil {
				rc.Close()
			}
		}

		c.StopCoverTraffic()

		if c.Traffic != nil {
			c.Traffic.Stop()
		}

		if st != nil {
			_ = st.Close()
		}
		c.DestroyPrivKey()
	}()
}

func (c *NostrClient) loadAreaRetentionWatermarks() {
	if c == nil || c.Storage == nil {
		return
	}
	wms := c.Storage.GetAllAreaRetentionWatermarks()
	c.mu.Lock()
	if c.AreaRetentionWatermarks == nil {
		c.AreaRetentionWatermarks = make(map[string]int64)
	}
	for a, ts := range wms {
		canon := storage.CanonicalAreaName(a)
		if ts > c.AreaRetentionWatermarks[canon] {
			c.AreaRetentionWatermarks[canon] = ts
		}
		if a == "*" && ts > c.AreaRetentionWatermarks["*"] {
			c.AreaRetentionWatermarks["*"] = ts
		}
	}
	c.mu.Unlock()
}

func (c *NostrClient) getAreaWatermarkLocked(area string) int64 {
	if c == nil {
		return 0
	}
	canon := storage.CanonicalAreaName(area)
	if c.AreaRetentionWatermarks != nil {
		if wm, ok := c.AreaRetentionWatermarks[canon]; ok && wm > 0 {
			return wm
		}
		if wm, ok := c.AreaRetentionWatermarks["*"]; ok && wm > 0 {
			return wm
		}
	}
	if c.Storage != nil {
		wm := c.Storage.GetAreaRetentionWatermark(canon)
		if wm == 0 && canon != "*" {
			wm = c.Storage.GetAreaRetentionWatermark("*")
		}
		if wm == 0 && c.NetworkKey != models.BBS_NETWORK_TAG && c.NetworkKey != "" {
			if strings.HasSuffix(canon, "-GENERAL") {
				wm = c.Storage.GetAreaRetentionWatermark("GENERAL")
			} else if canon == "GENERAL" {
				for _, a := range c.AreasList {
					if a != nil && strings.HasSuffix(storage.CanonicalAreaName(a.Name), "-GENERAL") {
						if w := c.Storage.GetAreaRetentionWatermark(a.Name); w > 0 {
							wm = w
							break
						}
					}
				}
			}
		}
		if wm > 0 {
			if c.AreaRetentionWatermarks == nil {
				c.AreaRetentionWatermarks = make(map[string]int64)
			}
			if wm > c.AreaRetentionWatermarks[canon] {
				c.AreaRetentionWatermarks[canon] = wm
			}
			return wm
		}
	}
	return 0
}

func (c *NostrClient) GetAreaWatermark(area string) int64 {
	if c == nil {
		return 0
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.getAreaWatermarkLocked(area)
}
