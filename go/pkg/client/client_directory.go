package client

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"nostr_bbs/pkg/clock"
	"nostr_bbs/pkg/crypto"
	"nostr_bbs/pkg/logger"
	"nostr_bbs/pkg/models"
)

// DirectoryPayload represents the structured content of a Network Directory event (Kind 30382).
type DirectoryPayload struct {
	PubKey     string `json:"pubkey"`
	Nick       string `json:"nick"`
	NetworkKey string `json:"network_key"`
	About      string `json:"about,omitempty"`
	Timestamp  int64  `json:"timestamp"`
	Deleted    bool   `json:"deleted,omitempty"`
}

func getDirectoryEncryptionKey(networkKey string) [32]byte {
	sanNetKey := models.SanitizeNetworkKey(networkKey)
	return sha256.Sum256([]byte("nostr_directory_" + strings.ToLower(sanNetKey)))
}

func (c *NostrClient) notifyDirectoryUpdated() {
	if c == nil || c.OnDirectoryUpdated == nil {
		return
	}
	c.dirUpdateMu.Lock()
	if c.dirUpdateTimer != nil {
		c.dirUpdateTimer.Stop()
	}
	c.dirUpdateTimer = time.AfterFunc(500*time.Millisecond, func() {
		if c.OnDirectoryUpdated != nil {
			c.OnDirectoryUpdated()
		}
	})
	c.dirUpdateMu.Unlock()
}

// PublishToDirectory publishes the user's nickname and public key to the current Network Directory.
// In secret networks, the payload is securely encrypted with AES-256-GCM using a key derived from NetworkKey.
func (c *NostrClient) PublishToDirectory(nick, about string) (bool, string) {
	if c == nil {
		return false, "client not initialized"
	}
	if len(c.PubKeyBytes) != 32 || !c.HasPrivKey() {
		return false, "keys not initialized"
	}

	pubHex := hex.EncodeToString(c.PubKeyBytes)
	cleanNick := strings.TrimSpace(nick)
	if cleanNick == "" {
		cleanNick = strings.TrimSpace(c.Nickname)
	}
	if cleanNick == "" {
		pfx := pubHex
		if len(pfx) > 8 {
			pfx = pfx[:8]
		}
		cleanNick = "User_" + pfx
	}

	netKey := c.NetworkKey
	if netKey == "" {
		netKey = models.BBS_NETWORK_TAG
	}
	sanNetKey := models.SanitizeNetworkKey(netKey)
	isSecretNet := sanNetKey != models.BBS_NETWORK_TAG

	npub, _ := crypto.HexToNpub(pubHex)

	now := clock.Now().Unix()
	payload := DirectoryPayload{
		PubKey:     pubHex,
		Nick:       cleanNick,
		NetworkKey: sanNetKey,
		About:      strings.TrimSpace(about),
		Timestamp:  now,
		Deleted:    false,
	}

	payloadBytes, err := json.Marshal(payload)
	if err != nil {
		return false, fmt.Sprintf("failed to marshal directory payload: %v", err)
	}

	var content string
	if isSecretNet {
		encKey := getDirectoryEncryptionKey(sanNetKey)
		encContent, err := crypto.EncryptPayloadGCM(encKey[:], payloadBytes)
		if err != nil {
			return false, fmt.Sprintf("failed to encrypt directory payload: %v", err)
		}
		content = encContent
	} else {
		content = string(payloadBytes)
	}

	// Tags according to NIP-33 parameterized replaceable event
	tags := [][]string{
		{"d", models.DIRECTORY_D_TAG},
		{"t", sanNetKey},
		{"t", "directory"},
		{"net", sanNetKey},
	}
	if !isSecretNet {
		if sanNetKey != models.BBS_NETWORK_TAG {
			tags = append(tags, []string{"t", models.BBS_NETWORK_TAG})
		}
		tags = append(tags, []string{"nick", cleanNick})
	}

	ev := c.CreateEvent(models.KIND_NETWORK_DIRECTORY, content, tags)
	if ev == nil {
		return false, "failed to create directory event"
	}

	// Save to local storage immediately using ev.CreatedAt so timestamp matches the published event
	if c.Storage != nil {
		_ = c.Storage.SaveDirectoryEntry(models.DirectoryEntry{
			PubKey:     pubHex,
			Nick:       cleanNick,
			Npub:       npub,
			NetworkKey: sanNetKey,
			About:      payload.About,
			UpdatedAt:  ev.CreatedAt,
			IsSelf:     true,
			Source:     "self",
		})
	}

	// Broadcast to connected relays
	c.BroadcastEvent(ev)
	logger.Log("DIRECTORY", "Published self to directory in network '%s' (nick: %s, event: %s)", sanNetKey, cleanNick, ev.ID)
	c.notifyDirectoryUpdated()
	return true, ""
}

// RemoveFromDirectory removes the user from the current Network Directory.
// It broadcasts a NIP-33 parameterized replaceable deletion tombstone (Kind 30382, Deleted: true)
// and persists the tombstone timestamp locally so older events on lagging relays cannot resurrect it.
func (c *NostrClient) RemoveFromDirectory() (bool, string) {
	if c == nil {
		return false, "client not initialized"
	}
	if len(c.PubKeyBytes) != 32 || !c.HasPrivKey() {
		return false, "keys not initialized"
	}

	pubHex := hex.EncodeToString(c.PubKeyBytes)
	netKey := c.NetworkKey
	if netKey == "" {
		netKey = models.BBS_NETWORK_TAG
	}
	sanNetKey := models.SanitizeNetworkKey(netKey)
	isSecretNet := sanNetKey != models.BBS_NETWORK_TAG

	now := clock.Now().Unix()
	payload := DirectoryPayload{
		PubKey:     pubHex,
		Nick:       c.Nickname,
		NetworkKey: sanNetKey,
		Timestamp:  now,
		Deleted:    true,
	}

	payloadBytes, _ := json.Marshal(payload)
	var content string
	if isSecretNet {
		encKey := getDirectoryEncryptionKey(sanNetKey)
		encContent, _ := crypto.EncryptPayloadGCM(encKey[:], payloadBytes)
		content = encContent
	} else {
		content = string(payloadBytes)
	}

	// Parameterized replaceable event tombstone (Kind 30382).
	// Do NOT follow with a Kind 5 NIP-09 deletion for the same 'a' tag: relays supporting NIP-09
	// would erase the tombstone itself, causing late-connecting clients to miss the deletion and
	// lagging relays to resurrect the old non-deleted entry.
	tags := [][]string{
		{"d", models.DIRECTORY_D_TAG},
		{"t", sanNetKey},
		{"t", "directory"},
		{"action", "delete"},
		{"net", sanNetKey},
	}

	deletedAt := now
	evTombstone := c.CreateEvent(models.KIND_NETWORK_DIRECTORY, content, tags)
	if evTombstone != nil {
		deletedAt = evTombstone.CreatedAt
		c.BroadcastEvent(evTombstone)
	}

	// Persist deletion tombstone timestamp locally so lagging relays cannot resurrect the entry
	if c.Storage != nil {
		_ = c.Storage.MarkDirectoryEntryDeleted(pubHex, deletedAt, sanNetKey)
	}

	logger.Log("DIRECTORY", "Removed self from directory in network '%s' (tombstone ts=%d)", sanNetKey, deletedAt)
	c.notifyDirectoryUpdated()
	return true, ""
}

// HandleDirectoryEvent processes an incoming Kind 30382 event, verifies its integrity and network isolation,
// decrypts if necessary, and updates the local directory database.
func (c *NostrClient) HandleDirectoryEvent(ev *models.Event) bool {
	if c == nil || ev == nil || ev.Kind != models.KIND_NETWORK_DIRECTORY {
		return false
	}

	// 1. Verify signature
	if !crypto.SchnorrVerifyHex(ev.ID, ev.PubKey, ev.Sig) {
		return false
	}

	// 2. Check d-tag
	dTag := ""
	for _, t := range ev.Tags {
		if len(t) >= 2 && t[0] == "d" {
			dTag = t[1]
			break
		}
	}
	if dTag != models.DIRECTORY_D_TAG {
		return false
	}

	// 3. Network isolation check
	currentNet := c.NetworkKey
	if currentNet == "" {
		currentNet = models.BBS_NETWORK_TAG
	}
	sanCurrentNet := models.SanitizeNetworkKey(currentNet)
	isSecretNet := sanCurrentNet != models.BBS_NETWORK_TAG

	hasNetTag := false
	for _, t := range ev.Tags {
		if len(t) >= 2 && (t[0] == "net" || t[0] == "t") {
			tagVal := strings.ToLower(strings.TrimSpace(t[1]))
			if isSecretNet {
				if strings.EqualFold(models.SanitizeNetworkKey(tagVal), sanCurrentNet) {
					hasNetTag = true
					break
				}
			} else {
				if tagVal == "nostr_bbs_network_v1" || tagVal == "nostr_bbs" || tagVal == "directory" ||
					tagVal == "public nostr bbs" || tagVal == "default" ||
					strings.EqualFold(models.SanitizeNetworkKey(tagVal), models.BBS_NETWORK_TAG) {
					hasNetTag = true
					break
				}
			}
		}
	}
	if !hasNetTag {
		return false
	}

	// 4. Decrypt / Unmarshal payload
	var rawJSON []byte
	if isSecretNet {
		encKey := getDirectoryEncryptionKey(sanCurrentNet)
		decBytes, err := crypto.DecryptPayloadGCM(encKey[:], ev.Content)
		if err != nil {
			// Cannot decrypt: likely belonging to another secret network with matching hash collision
			return false
		}
		rawJSON = decBytes
	} else {
		rawJSON = []byte(ev.Content)
	}

	var payload DirectoryPayload
	if err := json.Unmarshal(rawJSON, &payload); err != nil {
		return false
	}

	// Verify author public key matches event.PubKey
	if !strings.EqualFold(payload.PubKey, ev.PubKey) {
		return false
	}

	// Verify payload network key
	if isSecretNet {
		if payload.NetworkKey != "" && !strings.EqualFold(models.SanitizeNetworkKey(payload.NetworkKey), sanCurrentNet) {
			return false
		}
	} else {
		if payload.NetworkKey != "" && !strings.EqualFold(models.SanitizeNetworkKey(payload.NetworkKey), models.BBS_NETWORK_TAG) {
			return false
		}
	}

	// Check if this is a deletion tombstone
	isDeleted := payload.Deleted
	if !isDeleted {
		for _, t := range ev.Tags {
			if len(t) >= 2 && t[0] == "action" && strings.EqualFold(t[1], "delete") {
				isDeleted = true
				break
			}
		}
	}

	myPubHex := ""
	if len(c.PubKeyBytes) == 32 {
		myPubHex = hex.EncodeToString(c.PubKeyBytes)
	}
	isSelf := strings.EqualFold(payload.PubKey, myPubHex)

	if isDeleted {
		if c.Storage != nil {
			_ = c.Storage.MarkDirectoryEntryDeleted(payload.PubKey, ev.CreatedAt, sanCurrentNet)
			if ev.CreatedAt > 0 && ev.CreatedAt <= clock.Now().Unix() {
				_ = c.Storage.SaveSyncState(directorySyncFeedKey(sanCurrentNet), ev.CreatedAt)
			}
		}
		pfx := payload.PubKey
		if len(pfx) > 8 {
			pfx = pfx[:8]
		}
		logger.Log("DIRECTORY", "Directory entry removed: %s (nick: %s, net: %s, ts=%d)", pfx, payload.Nick, sanCurrentNet, ev.CreatedAt)
		c.notifyDirectoryUpdated()
		return true
	}

	// Save or update entry
	cleanNick := strings.TrimSpace(payload.Nick)
	if cleanNick == "" {
		pfx := payload.PubKey
		if len(pfx) > 8 {
			pfx = pfx[:8]
		}
		cleanNick = "User_" + pfx
	}
	npub, _ := crypto.HexToNpub(payload.PubKey)

	entry := models.DirectoryEntry{
		PubKey:     strings.ToLower(payload.PubKey),
		Nick:       cleanNick,
		Npub:       npub,
		NetworkKey: sanCurrentNet,
		About:      payload.About,
		UpdatedAt:  ev.CreatedAt,
		IsSelf:     isSelf,
		Source:     "network",
	}

	if c.Storage != nil {
		_ = c.Storage.SaveDirectoryEntry(entry)
		if ev.CreatedAt > 0 && ev.CreatedAt <= clock.Now().Unix() {
			_ = c.Storage.SaveSyncState(directorySyncFeedKey(sanCurrentNet), ev.CreatedAt)
		}
	}
	pfx := payload.PubKey
	if len(pfx) > 8 {
		pfx = pfx[:8]
	}
	logger.Log("DIRECTORY", "Saved directory entry: %s (nick: %s, net: %s)", pfx, cleanNick, sanCurrentNet)
	c.notifyDirectoryUpdated()
	return true
}

func directorySyncFeedKey(netKey string) string {
	san := models.SanitizeNetworkKey(netKey)
	if san == "" || san == "default" {
		san = models.BBS_NETWORK_TAG
	}
	return fmt.Sprintf("dir:%s", san)
}

// GetDirectorySyncTimestamp returns the last synced timestamp for the network directory.
// If the persisted watermark is in the future (e.g. after fixing a forward-skewed system clock),
// it returns 0 so the next subscription performs a full lookback instead of missing events.
func (c *NostrClient) GetDirectorySyncTimestamp(netKey string) int64 {
	if c == nil || c.Storage == nil {
		return 0
	}
	ts := c.Storage.GetSyncState(directorySyncFeedKey(netKey))
	if ts > clock.Now().Unix()+60 {
		return 0
	}
	return ts
}

// AdvanceDirectorySyncTimestamp updates the network directory sync watermark monotonically.
func (c *NostrClient) AdvanceDirectorySyncTimestamp(netKey string, ts int64) {
	if c == nil || c.Storage == nil || ts <= 0 {
		return
	}
	_ = c.Storage.SaveSyncState(directorySyncFeedKey(netKey), ts)
}

// GetDirectoryEntries returns all cached directory entries for the current network.
func (c *NostrClient) GetDirectoryEntries() []models.DirectoryEntry {
	if c == nil || c.Storage == nil {
		return nil
	}
	netKey := c.NetworkKey
	if netKey == "" {
		netKey = models.BBS_NETWORK_TAG
	}
	entries := c.Storage.GetDirectoryEntries(netKey)

	myPK := ""
	if len(c.PubKeyBytes) == 32 {
		myPK = strings.ToLower(hex.EncodeToString(c.PubKeyBytes))
	}
	if myPK != "" {
		for i := range entries {
			if strings.EqualFold(entries[i].PubKey, myPK) {
				entries[i].IsSelf = true
			}
		}
	}
	return entries
}

const (
	// DirectoryPollBatchSize limits each directory poll to 2 relays at a time to preserve battery and radio wakeups.
	DirectoryPollBatchSize = 2
	// DirectoryPollInterval is the cadence between consecutive 2-relay round-robin directory batches.
	DirectoryPollInterval = 30 * time.Second
)

// FetchDirectory triggers an on-demand directory query for the next batch of 2 connected relays
// (throttled to avoid redundant bursts). Background round-robin polling advances through the
// remaining relays in pairs every 30 seconds.
func (c *NostrClient) FetchDirectory() {
	if c == nil {
		return
	}
	nowTS := time.Now().Unix()
	c.dirUpdateMu.Lock()
	if nowTS-c.lastDirFetchTime < 15 {
		c.dirUpdateMu.Unlock()
		logger.Log("DIRECTORY", "FetchDirectory: throttled (last fetch %ds ago)", nowTS-c.lastDirFetchTime)
		return
	}
	c.lastDirFetchTime = nowTS
	c.dirUpdateMu.Unlock()

	c.PollNextDirectoryBatch(DirectoryPollBatchSize)
}

// PollNextDirectoryBatch queries the next batchSize (default 2) connected relays in deterministic
// round-robin order using a one-shot Kind 30382 REQ (auto-closed on EOSE) with a full 180-day lookback.
// Returns the relay URLs queried in this batch.
func (c *NostrClient) PollNextDirectoryBatch(batchSize int) []string {
	if c == nil {
		return nil
	}
	if batchSize <= 0 {
		batchSize = DirectoryPollBatchSize
	}

	c.mu.RLock()
	var relays []*RelayConnection
	for _, rc := range c.RelayConns {
		if rc != nil && rc.IsConnected() && !IsRelaySuspended(rc.URL) {
			relays = append(relays, rc)
		}
	}
	netKey := c.NetworkKey
	if netKey == "" {
		netKey = models.BBS_NETWORK_TAG
	}
	sanNetKey := models.SanitizeNetworkKey(netKey)
	pubHex := hex.EncodeToString(c.PubKeyBytes)
	c.mu.RUnlock()

	if len(relays) == 0 {
		return nil
	}

	// Deterministic ordering so consecutive 30s batches walk cleanly through the entire relay list
	sort.Slice(relays, func(i, j int) bool {
		return relays[i].URL < relays[j].URL
	})

	count := batchSize
	if count > len(relays) {
		count = len(relays)
	}

	c.dirUpdateMu.Lock()
	start := c.dirPollOffset % len(relays)
	selected := make([]*RelayConnection, 0, count)
	queriedURLs := make([]string, 0, count)
	for i := 0; i < count; i++ {
		rc := relays[(start+i)%len(relays)]
		selected = append(selected, rc)
		queriedURLs = append(queriedURLs, rc.URL)
	}
	c.dirPollOffset = (start + count) % len(relays)
	c.dirUpdateMu.Unlock()

	nowTS := time.Now().Unix()
	pfx := pubHex
	if len(pfx) > 8 {
		pfx = pfx[:8]
	}

	// Kind 30382 is a NIP-33 parameterized replaceable event (1 latest record per user).
	// Use the full 180-day window so newly rotated relays or earlier watermarks never hide contacts.
	dirLookbackSince := nowTS - (180 * 86400)
	var areaFilterTags []string
	if sanNetKey == models.BBS_NETWORK_TAG || sanNetKey == "" {
		areaFilterTags = []string{models.BBS_NETWORK_TAG, "nostr_bbs", "directory"}
	} else {
		areaFilterTags = []string{sanNetKey}
	}

	reqID := fmt.Sprintf("gdir_fetch_%s_%d", pfx, time.Now().UnixNano()%100000)
	req := []interface{}{
		"REQ",
		reqID,
		map[string]interface{}{
			"kinds": []int{models.KIND_NETWORK_DIRECTORY},
			"#d":    []string{models.DIRECTORY_D_TAG},
			"#t":    areaFilterTags,
			"since": dirLookbackSince,
			"limit": 500,
		},
	}

	logger.Log("DIRECTORY", "PollNextDirectoryBatch: querying %d/%d relays %v with reqID=%s (net=%s, since=%d)",
		len(selected), len(relays), queriedURLs, reqID, sanNetKey, dirLookbackSince)
	for _, rc := range selected {
		_ = rc.sendRaw(req)
	}

	// Safety CLOSE after 10 seconds in case a relay never emits EOSE (normal path closes immediately on EOSE).
	time.AfterFunc(10*time.Second, func() {
		for _, rc := range selected {
			_ = rc.sendRaw([]interface{}{"CLOSE", reqID})
		}
	})

	return queriedURLs
}

// startPeriodicDirectoryPoll rotates through connected relays in batches of 2 every 30 seconds
// while active (paused automatically during LowPowerMode to save battery).
func (c *NostrClient) startPeriodicDirectoryPoll() {
	timer := time.NewTimer(DirectoryPollInterval)
	defer timer.Stop()

	for c.waitIntervalOrLowPower(timer, DirectoryPollInterval) {
		c.PollNextDirectoryBatch(DirectoryPollBatchSize)
	}
}

// IsSelfInDirectory returns true if the current user is listed in the directory of the current network.
func (c *NostrClient) IsSelfInDirectory() bool {
	if c == nil || c.Storage == nil || len(c.PubKeyBytes) != 32 {
		return false
	}
	pubHex := hex.EncodeToString(c.PubKeyBytes)
	netKey := c.NetworkKey
	if netKey == "" {
		netKey = models.BBS_NETWORK_TAG
	}
	return c.Storage.IsSelfInDirectory(pubHex, netKey)
}

