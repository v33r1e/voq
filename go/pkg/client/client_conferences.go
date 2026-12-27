package client

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strings"
	"time"

	"nostr_bbs/pkg/clock"
	"nostr_bbs/pkg/crypto"
	"nostr_bbs/pkg/logger"
	"nostr_bbs/pkg/models"
	"nostr_bbs/pkg/storage"
)

func (c *NostrClient) GetLatestMessageTimestamp(area string) int64 {
	c.mu.RLock()
	defer c.mu.RUnlock()
	var maxTS int64
	cleanArea := strings.ToUpper(strings.TrimSpace(area))
	if cleanArea == "" || cleanArea == "ALL" {
		for _, msgs := range c.AreaRawMessages {
			for _, m := range msgs {
				if m != nil && m.TS > maxTS {
					maxTS = m.TS
				}
			}
		}
		for _, m := range c.RawMessages {
			if m != nil && m.TS > maxTS {
				maxTS = m.TS
			}
		}
	} else {
		if msgs, ok := c.AreaRawMessages[cleanArea]; ok {
			for _, m := range msgs {
				if m != nil && m.TS > maxTS {
					maxTS = m.TS
				}
			}
		}
	}
	return maxTS
}

// GetLatestSyncTimestamp returns the latest valid message timestamp across memory and SQLite,
// bounded to current time to prevent future-clock skew anomalies.
func (c *NostrClient) GetLatestSyncTimestamp() int64 {
	if c == nil {
		return 0
	}
	now := clock.Unix()
	var maxTS int64

	c.mu.RLock()
	for _, msgs := range c.AreaRawMessages {
		for _, m := range msgs {
			if m != nil && m.TS > maxTS && m.TS <= now {
				maxTS = m.TS
			}
		}
	}
	for _, m := range c.RawMessages {
		if m != nil && m.TS > maxTS && m.TS <= now {
			maxTS = m.TS
		}
	}
	c.mu.RUnlock()

	if c.Storage != nil {
		dbTS := c.Storage.GetLatestGlobalTimestamp()
		if dbTS > maxTS && dbTS <= now {
			maxTS = dbTS
		}
	}
	return maxTS
}

// GetFeedSyncTimestamp returns the latest sync timestamp for a specific feed ("echo" or "dm")
// tracked explicitly per profile in sync_state, falling back to message timestamps.
func (c *NostrClient) GetFeedSyncTimestamp(feedKey string) int64 {
	if c == nil {
		return 0
	}
	now := clock.Unix()
	var dbTS int64
	if c.Storage != nil {
		dbTS = c.Storage.GetFeedSyncTimestamp(feedKey)
	}

	myPKHex := ""
	if len(c.PubKeyBytes) == 32 {
		myPKHex = fmt.Sprintf("%x", c.PubKeyBytes)
	}

	c.mu.RLock()
	var memTS int64
	if feedKey == "echo" {
		for aName, msgs := range c.AreaRawMessages {
			if !strings.EqualFold(aName, "NETMAIL") {
				for _, m := range msgs {
					if m == nil {
						continue
					}
					isOwn := (myPKHex != "" && strings.EqualFold(m.FromPK, myPKHex)) || (c.Nickname != "" && strings.EqualFold(m.From, c.Nickname))
					if !isOwn && m.TS > memTS && m.TS <= now {
						memTS = m.TS
					}
				}
			}
		}
	} else if feedKey == "dm" {
		for _, m := range c.AreaRawMessages["NETMAIL"] {
			if m == nil {
				continue
			}
			isOwn := (myPKHex != "" && strings.EqualFold(m.FromPK, myPKHex)) || (c.Nickname != "" && strings.EqualFold(m.From, c.Nickname))
			if !isOwn && m.TS > memTS && m.TS <= now {
				memTS = m.TS
			}
		}
	}
	c.mu.RUnlock()

	res := dbTS
	if memTS > res && memTS <= now {
		res = memTS
	}
	if res > now {
		res = now
	}
	return res
}

// GetAreaSyncTimestamp returns the latest sync timestamp for a specific echo area,
// combining the stored sync_state watermark and memory message timestamps.
func (c *NostrClient) GetAreaSyncTimestamp(area string) int64 {
	if c == nil {
		return 0
	}
	area = storage.CanonicalAreaName(area)
	now := clock.Unix()
	var dbTS int64
	if c.Storage != nil {
		dbTS = c.Storage.GetAreaSyncTimestampForNet(c.NetworkKey, area)
		wm := c.GetAreaWatermark(area)
		if wm > dbTS {
			dbTS = wm
		}
	}

	myPKHex := ""
	if len(c.PubKeyBytes) == 32 {
		myPKHex = fmt.Sprintf("%x", c.PubKeyBytes)
	}

	c.mu.RLock()
	defer c.mu.RUnlock()
	var memTS int64
	for _, m := range c.AreaRawMessages[area] {
		if m == nil {
			continue
		}
		isOwn := (myPKHex != "" && strings.EqualFold(m.FromPK, myPKHex)) || (c.Nickname != "" && strings.EqualFold(m.From, c.Nickname))
		if !isOwn && m.TS > memTS && m.TS <= now {
			memTS = m.TS
		}
	}
	return max(dbTS, memTS)
}

func (c *NostrClient) GetAreasSnapshot() ([]*models.EchoArea, string, string) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	res := make([]*models.EchoArea, len(c.AreasList))
	copy(res, c.AreasList)
	return res, c.Area, c.NetworkKey
}

func (c *NostrClient) InitDefaultAreas() {
	if c.Storage == nil {
		return
	}
	areas := c.Storage.LoadAreas()
	c.AreasList = make([]*models.EchoArea, 0, len(areas))
	c.AreasMap = make(map[string]*models.EchoArea)
	for _, a := range areas {
		if a == nil {
			continue
		}
		a.Name = storage.CanonicalAreaName(a.Name)
		c.AreasList = append(c.AreasList, a)
		c.AreasMap[a.Name] = a
		c.AreasMap[storage.CanonicalAreaName(a.Name)] = a
		c.AreasMap[strings.ToUpper(a.Name)] = a
		if strings.Contains(a.Name, ".") {
			c.AreasMap[strings.ReplaceAll(a.Name, ".", "..")] = a
		}
		if !models.IsDefaultNetwork(c.NetworkKey) && strings.HasSuffix(a.Name, "-GENERAL") {
			c.AreasMap["GENERAL"] = a
		}
	}

	hasOtherArea := false
	for _, a := range c.AreasList {
		if a != nil && storage.CanonicalAreaName(a.Name) != "NETMAIL" {
			hasOtherArea = true
			break
		}
	}
	if models.IsDefaultNetwork(c.NetworkKey) {
		added := false
		for _, def := range models.DefaultEchoAreas(os.Getenv("NOSTR_BBS_LANG")) {
			if def != "NETMAIL" && c.AreasMap[def] == nil {
				idHash := sha256.Sum256([]byte(fmt.Sprintf("%s_area_%s", c.NetworkKey, strings.ToLower(def))))
				ea := &models.EchoArea{
					ID:          hex.EncodeToString(idHash[:]),
					Name:        def,
					Description: fmt.Sprintf("Nostr BBS EchoArea %s", def),
					CreatedAt:   clock.Unix(),
				}
				c.AreasList = append(c.AreasList, ea)
				c.AreasMap[def] = ea
				c.AreasMap[storage.CanonicalAreaName(def)] = ea
				c.AreasMap[strings.ToUpper(def)] = ea
				added = true
			}
		}
		if (added || !hasOtherArea) && c.Storage != nil {
			_ = c.Storage.SaveAreas(c.AreasList)
		}
	}
}

func (c *NostrClient) GetDisplayArea(areaName string) string {
	return models.FormatDisplayArea(areaName, c.NetworkKey)
}

func (c *NostrClient) CreateEchoArea(name, description string) (*models.EchoArea, error) {
	name = strings.TrimSpace(strings.ToUpper(name))
	name = strings.ReplaceAll(name, " ", ".")
	for strings.Contains(name, "..") {
		name = strings.ReplaceAll(name, "..", ".")
	}
	name = strings.Trim(name, ".")
	if !models.IsDefaultNetwork(c.NetworkKey) {
		name = models.FormatDisplayArea(name, c.NetworkKey)
	}
	for strings.Contains(name, "..") {
		name = strings.ReplaceAll(name, "..", ".")
	}
	name = strings.Trim(name, ".")
	if name == "" {
		return nil, fmt.Errorf("echo conference name cannot be empty")
	}
	if !storage.IsValidAreaName(name) {
		return nil, fmt.Errorf("invalid echo conference name: use letters, digits, dots, and hyphens")
	}
	if !storage.IsLegitimateBBSArea(name, c.NetworkKey, description) {
		return nil, fmt.Errorf("conference name is not allowed for this network")
	}
	c.mu.Lock()
	if c.AreasMap == nil {
		c.AreasMap = make(map[string]*models.EchoArea)
	}

	if ea, exists := c.AreasMap[name]; exists {
		c.mu.Unlock()
		return ea, nil
	}
	if ea, exists := c.AreasMap[storage.CanonicalAreaName(name)]; exists {
		c.mu.Unlock()
		return ea, nil
	}

	// Permission checks for creating NEW echo areas:
	// 1. In the public BBS network: only default and legitimate BBS conferences can be created
	if models.IsDefaultNetwork(c.NetworkKey) {
		isAllowed := models.IsVOQAllowedArea(name)
		for _, def := range models.DefaultEchoAreas(os.Getenv("NOSTR_BBS_LANG")) {
			if strings.EqualFold(name, def) {
				isAllowed = true
				break
			}
		}
		if name == "NETMAIL" {
			isAllowed = true
		}
		if !isAllowed {
			c.mu.Unlock()
			return nil, fmt.Errorf("creating new conferences in public network %s is disabled (only standard conferences are allowed)", models.DefaultNetworkName())
		}
	} else {
		// 2. In a secret network: only the user who created the secret network can create conferences
		creatorPK := storage.GetNetworkCreatorPK(c.NetworkKey)
		myPK := hex.EncodeToString(c.PubKeyBytes)
		if creatorPK != "" && !strings.EqualFold(creatorPK, myPK) {
			c.mu.Unlock()
			return nil, fmt.Errorf("creating conferences in this secret network is allowed only for its creator (%s)", creatorPK[:min(8, len(creatorPK))])
		}
		if creatorPK == "" && myPK != "" {
			_ = storage.SetNetworkCreatorPK(c.NetworkKey, myPK)
		}
	}

	idHash := sha256.Sum256([]byte(fmt.Sprintf("%s_area_%s", c.NetworkKey, strings.ToLower(name))))
	if description == "" {
		description = fmt.Sprintf("Conference %s", name)
	}
	ea := &models.EchoArea{
		ID:          hex.EncodeToString(idHash[:]),
		Name:        name,
		Description: description,
		CreatedAt:   clock.Unix(),
		ModeratorPK: fmt.Sprintf("%x", c.PubKeyBytes),
	}
	c.AreasList = append(c.AreasList, ea)
	c.AreasMap[name] = ea
	c.AreasMap[storage.CanonicalAreaName(name)] = ea
	if strings.Contains(name, ".") {
		c.AreasMap[strings.ReplaceAll(name, ".", "..")] = ea
	}
	if !models.IsDefaultNetwork(c.NetworkKey) && strings.HasSuffix(name, "-GENERAL") {
		c.AreasMap["GENERAL"] = ea
	}

	_ = c.Storage.SaveAreas(c.AreasList)
	c.mu.Unlock()

	// Broadcast Kind 40 (Channel / Echo Area Creation) across relays for discovery
	contentMap := map[string]string{
		"name":  name,
		"about": description,
	}
	contentJSON, _ := json.Marshal(contentMap)
	var ev *models.Event
	if !models.IsDefaultNetwork(c.NetworkKey) {
		if enc, err := crypto.EncryptSecretNetworkPayload(c.NetworkKey, contentJSON); err == nil {
			routingTag := crypto.SecretNetworkRoutingTag(c.NetworkKey)
			tags := [][]string{
				{"t", routingTag},
				{"enc", "voq-secnet-v1"},
			}
			ev = c.CreateEvent(40, enc, tags)
		}
	} else {
		tags := [][]string{
			{"name", name},
			{"about", description},
			{"t", c.NetworkKey},
		}
		if !models.IsEncryptedNetwork(c.NetworkKey) {
			tags = append(tags, []string{"t", models.BBS_NETWORK_TAG}, []string{"t", "nostr_bbs"})
		}
		tags = append(tags, []string{"t", name}, []string{"area", name})
		ev = c.CreateEvent(40, string(contentJSON), tags)
	}
	if ev != nil {
		c.BroadcastEvent(ev)
	}

	if c.OnMessageReceived != nil {
		cb := c.OnMessageReceived
		go cb(name, nil)
	}

	c.PublishUserAreasList()
	c.ResubscribeRelays()

	return ea, nil
}

// EnsureNetworkGeneralArea ensures the initial conference "<NET_NAME>-GENERAL" exists
// in the active secret network, creating and announcing it if this client is the network creator.
func (c *NostrClient) EnsureNetworkGeneralArea(netName string) (*models.EchoArea, error) {
	if c == nil || models.IsDefaultNetwork(c.NetworkKey) {
		return nil, nil
	}
	if strings.TrimSpace(netName) == "" {
		meta := storage.GetNetworkMeta(c.NetworkKey)
		if meta != nil && meta.Name != "" {
			netName = meta.Name
		}
	}
	genAreaName := models.FormatNetworkGeneralArea(netName)
	genDesc := fmt.Sprintf("📢 General conference of %s", strings.TrimSpace(netName))
	if strings.TrimSpace(netName) == "" {
		genDesc = "📢 General network conference"
	}

	c.mu.Lock()
	if ea, ok := c.AreasMap[genAreaName]; ok {
		c.AreasMap["GENERAL"] = ea
		c.mu.Unlock()
		if c.Area == "NETMAIL" || c.Area == "" {
			c.SwitchArea(genAreaName)
		}
		return ea, nil
	}
	if ea, ok := c.AreasMap[storage.CanonicalAreaName(genAreaName)]; ok {
		c.AreasMap["GENERAL"] = ea
		c.mu.Unlock()
		if c.Area == "NETMAIL" || c.Area == "" {
			c.SwitchArea(genAreaName)
		}
		return ea, nil
	}
	c.mu.Unlock()

	// If client can create areas in this network, create and broadcast it
	if c.CanCreateArea() {
		ea, err := c.CreateEchoArea(genAreaName, genDesc)
		if err == nil {
			c.SwitchArea(genAreaName)
		}
		return ea, err
	}
	return nil, nil
}

// PublishUserAreasList publishes a NIP-51 Parameterized Replaceable Event (Kind 30005)
// storing the user's subscribed/created echo areas list directly on Nostr relays.
func (c *NostrClient) PublishUserAreasList() *models.Event {
	if c == nil || !c.Running || !c.HasPrivKey() {
		return nil
	}
	c.mu.RLock()
	areasCopy := make([]*models.EchoArea, 0, len(c.AreasList))
	for _, a := range c.AreasList {
		if a != nil && storage.IsLegitimateBBSArea(a.Name, c.NetworkKey, a.Description) {
			isDefault := false
			if models.IsDefaultNetwork(c.NetworkKey) {
				for _, def := range models.DefaultEchoAreas(os.Getenv("NOSTR_BBS_LANG")) {
					if strings.EqualFold(a.Name, def) {
						isDefault = true
						break
					}
				}
			} else {
				if a.Name == "NETMAIL" {
					isDefault = true
				}
			}
			if isDefault || strings.TrimSpace(a.ModeratorPK) != "" {
				cp := *a
				areasCopy = append(areasCopy, &cp)
			}
		}
	}
	netKey := c.NetworkKey
	c.mu.RUnlock()

	payload := models.UserAreasPayload{
		Version:    1,
		NetworkKey: netKey,
		UpdatedAt:  clock.Unix(),
		Areas:      areasCopy,
	}
	contentJSON, _ := json.Marshal(payload)

	var ev *models.Event
	if !models.IsDefaultNetwork(netKey) {
		routingTag := crypto.SecretNetworkRoutingTag(netKey)
		encContent, err := crypto.EncryptSecretNetworkPayload(netKey, contentJSON)
		if err != nil {
			return nil
		}
		dTag := fmt.Sprintf("%s%s", models.BBS_USER_AREAS_D_TAG_PREFIX, routingTag)
		tags := [][]string{
			{"d", dTag},
			{"t", routingTag},
			{"enc", "voq-secnet-v1"},
		}
		ev = c.CreateEvent(models.KIND_USER_AREAS_LIST, encContent, tags)
	} else {
		dTag := fmt.Sprintf("%s%s", models.BBS_USER_AREAS_D_TAG_PREFIX, netKey)
		tags := [][]string{
			{"d", dTag},
			{"t", netKey},
		}
		if netKey == models.BBS_NETWORK_TAG || netKey == "" {
			tags = append(tags, []string{"t", models.BBS_NETWORK_TAG}, []string{"t", "nostr_bbs"})
		}
		for _, a := range areasCopy {
			tags = append(tags, []string{"area", a.Name})
		}
		ev = c.CreateEvent(models.KIND_USER_AREAS_LIST, string(contentJSON), tags)
	}
	if ev != nil {
		c.BroadcastEvent(ev)
		logger.Log("USER_AREAS", "Published Kind %d areas list for %s (%d areas)", models.KIND_USER_AREAS_LIST, netKey, len(areasCopy))
	}
	return ev
}

func (c *NostrClient) GetEchoAreasWithCounts() []*models.EchoArea {
	c.mu.RLock()
	defer c.mu.RUnlock()

	myPKHex := c.getPubKeyHexLocked()
	myNpub := c.getNpubLocked()
	myNick := c.Nickname
	var readMap map[string]bool
	if c.Storage != nil {
		readMap = c.Storage.ReadEvents
	}

	result := make([]*models.EchoArea, 0, len(c.AreasList))
	now := time.Now()
	nowY, nowM, nowD := now.Date()
	for _, a := range c.AreasList {
		total := 0
		unread := 0
		unreadToMe := 0
		var latestMsg *models.Message
		if ths, ok := c.AreaThreads[a.Name]; ok {
			for _, th := range ths {
				if th != nil {
					total += th.Count()
					if c.Storage != nil {
						unread += th.GetUnreadCount(readMap, myPKHex)
						uToMe, _, _ := th.GetUnreadReplyToMeCount(readMap, myPKHex, myNpub, myNick)
						unreadToMe += uToMe
					}
					if lm := th.GetLastMessage(); lm != nil && (latestMsg == nil || lm.TS > latestMsg.TS) {
						latestMsg = lm
					}
				}
			}
		}
		eaCopy := *a
		eaCopy.UnreadCount = unread
		eaCopy.UnreadReplyToMeCount = unreadToMe
		eaCopy.TotalCount = total
		if latestMsg != nil {
			eaCopy.LastTS = latestMsg.TS
			if latestMsg.TS > 0 {
				mt := time.Unix(latestMsg.TS, 0)
				my, mm, md := mt.Date()
				if my == nowY && mm == nowM && md == nowD {
					eaCopy.LastTime = mt.Format("15:04")
				} else if my == nowY {
					eaCopy.LastTime = mt.Format("02.01 15:04")
				} else {
					eaCopy.LastTime = mt.Format("02.01.06")
				}
			}
			snippet := strings.Join(strings.Fields(latestMsg.Body), " ")
			if snippet == "" {
				snippet = strings.Join(strings.Fields(latestMsg.Subj), " ")
			}
			if latestMsg.From != "" && snippet != "" {
				snippet = latestMsg.From + ": " + snippet
			}
			runes := []rune(snippet)
			if len(runes) > 72 {
				snippet = string(runes[:71]) + "…"
			}
			eaCopy.LastMessage = snippet
		}
		result = append(result, &eaCopy)
	}
	return result
}

func (c *NostrClient) SwitchArea(newArea string) {
	norm := storage.CanonicalAreaName(newArea)
	if norm != "" && norm != "NETMAIL" {
		newArea = norm
	} else {
		newArea = strings.ToUpper(strings.TrimSpace(newArea))
	}
	c.mu.Lock()
	defer c.mu.Unlock()

	if newArea == "" || (!models.IsDefaultNetwork(c.NetworkKey) && (newArea == "RU.NOSTR.BBS" || newArea == "GENERAL") && c.AreasMap[newArea] == nil) {
		if len(c.AreasList) > 1 {
			newArea = c.AreasList[1].Name
		} else if len(c.AreasList) > 0 {
			newArea = c.AreasList[0].Name
		} else {
			newArea = "NETMAIL"
		}
	} else if ea, exists := c.AreasMap[newArea]; exists && ea != nil {
		newArea = ea.Name
	} else {
		for aName, ea := range c.AreasMap {
			if strings.EqualFold(storage.CanonicalAreaName(aName), norm) && ea != nil {
				newArea = ea.Name
				break
			}
		}
	}
	if newArea != "NETMAIL" {
		newArea = storage.CanonicalAreaName(newArea)
	}

	// 1. Save current area threads/messages into cache
	if c.Area != "" {
		c.AreaThreads[c.Area] = c.Threads
		c.AreaThreadsMap[c.Area] = c.ThreadsMap
		c.AreaRawMessages[c.Area] = c.RawMessages
	}

	c.Area = newArea
	h := sha256.Sum256([]byte(fmt.Sprintf("%s_area_%s", c.NetworkKey, strings.ToLower(newArea))))
	c.ChannelID = hex.EncodeToString(h[:])

	// 2. Ensure initialized structures for newArea
	if c.AreaThreadsMap[newArea] == nil {
		c.AreaThreadsMap[newArea] = make(map[string]*models.MessageThread)
	}
	if c.AreaThreads[newArea] == nil {
		c.AreaThreads[newArea] = make([]*models.MessageThread, 0)
	}
	if c.AreaRawMessages[newArea] == nil {
		c.AreaRawMessages[newArea] = make([]*models.Message, 0)
	}

	var areaWM int64
	if newArea != "NETMAIL" && c.Storage != nil {
		areaWM = c.Storage.GetAreaRetentionWatermark(newArea)
		if areaWM <= 0 {
			areaWM = c.Storage.GetAreaRetentionWatermark("*")
		}
	}

	// If AreaRawMessages is empty for newArea, check if any raw messages exist under case-variants or canonical names
	if len(c.AreaRawMessages[newArea]) == 0 {
		for aName, rawMsgs := range c.AreaRawMessages {
			if (strings.EqualFold(aName, newArea) || strings.EqualFold(storage.CanonicalAreaName(aName), norm)) && len(rawMsgs) > 0 {
				for _, m := range rawMsgs {
					if m != nil && m.ID != "" && (areaWM <= 0 || (m.TS > areaWM && (m.TS <= 1000000000000 || m.TS > areaWM*1000))) {
						c.AreaRawMessages[newArea] = append(c.AreaRawMessages[newArea], m)
					}
				}
			}
		}
	}

	c.Threads = c.AreaThreads[newArea]
	c.ThreadsMap = c.AreaThreadsMap[newArea]
	c.RawMessages = c.AreaRawMessages[newArea]

	if len(c.Threads) == 0 && len(c.RawMessages) > 0 {
		c.rebuildAreaThreadsLocked(newArea)
	} else if len(c.Threads) == 0 && c.Storage != nil && len(c.AreaRawMessages[newArea]) == 0 {
		var matchingMsgs []*models.Message
		if msgs, err := c.Storage.LoadMessagesByArea(newArea, 500); err == nil && len(msgs) > 0 {
			matchingMsgs = msgs
		} else if dbMsgs, err := c.Storage.LoadAllMessages(); err == nil {
			for aName, msgs := range dbMsgs {
				if strings.EqualFold(aName, newArea) || strings.EqualFold(storage.CanonicalAreaName(aName), norm) {
					matchingMsgs = append(matchingMsgs, msgs...)
				}
			}
		}
		if len(matchingMsgs) > 0 {
			var areaWM int64
			if newArea != "NETMAIL" {
				areaWM = c.Storage.GetAreaRetentionWatermark(newArea)
				if areaWM <= 0 {
					areaWM = c.Storage.GetAreaRetentionWatermark("*")
				}
			}
			c.AreaRawMessages[newArea] = make([]*models.Message, 0, len(matchingMsgs))
			for _, m := range matchingMsgs {
				if m != nil && m.ID != "" && !c.Storage.IsDeleted(m.ID) {
					if areaWM > 0 && (m.TS <= areaWM || (m.TS > 1000000000000 && m.TS <= areaWM*1000)) {
						c.SeenEvents[m.ID] = true
						continue
					}
					c.AreaRawMessages[newArea] = append(c.AreaRawMessages[newArea], m)
				}
			}
			c.RawMessages = c.AreaRawMessages[newArea]
			c.rebuildAreaThreadsLocked(newArea)
		}
	}

	if strings.Contains(newArea, ".") {
		legacyArea := strings.ReplaceAll(newArea, ".", "..")
		if legacyArea != newArea {
			c.AreaThreads[legacyArea] = c.AreaThreads[newArea]
			c.AreaThreadsMap[legacyArea] = c.AreaThreadsMap[newArea]
			c.AreaRawMessages[legacyArea] = c.AreaRawMessages[newArea]
		}
	}

	c.SelectedRowIdx = 0
	c.TopListScroll = 0
	c.ReaderScroll = 0
	c.InvalidateVisibleTreeLocked()
	c.snapDirty = true

	// Save to config in background to eliminate disk I/O latency
	if c.Storage != nil {
		c.Storage.Config.Area = newArea
		st := c.Storage
		go func() {
			if st != nil {
				_ = st.SaveConfig()
			}
		}()
	}
}

func (c *NostrClient) NextArea() string {
	c.mu.RLock()
	areas := c.AreasList
	cur := c.Area
	c.mu.RUnlock()

	if len(areas) == 0 {
		return cur
	}
	curIdx := 0
	for i, a := range areas {
		if strings.EqualFold(a.Name, cur) {
			curIdx = i
			break
		}
	}
	nextIdx := (curIdx + 1) % len(areas)
	target := areas[nextIdx].Name
	c.SwitchArea(target)
	return target
}

func (c *NostrClient) PrevArea() string {
	c.mu.RLock()
	areas := c.AreasList
	cur := c.Area
	c.mu.RUnlock()

	if len(areas) == 0 {
		return cur
	}
	curIdx := 0
	for i, a := range areas {
		if strings.EqualFold(a.Name, cur) {
			curIdx = i
			break
		}
	}
	prevIdx := (curIdx - 1 + len(areas)) % len(areas)
	target := areas[prevIdx].Name
	c.SwitchArea(target)
	return target
}

func (c *NostrClient) IsAuthorBlocked(authorPK, authorNick, area string) bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.isAuthorBlockedLocked(authorPK, authorNick, area)
}

// GetBlockedAuthorsFilter returns a fast O(1) predicate function func(authorPK, authorNick string) bool
// evaluated under a single read-lock snapshot, ideal for batch filtering of message collections without lock contention.
func (c *NostrClient) GetBlockedAuthorsFilter(area string) func(authorPK, authorNick string) bool {
	if c == nil {
		return func(authorPK, authorNick string) bool { return false }
	}
	c.mu.RLock()
	myPKHex := fmt.Sprintf("%x", c.PubKeyBytes)
	applyMod := c.ApplyModeratorBans
	c.mu.RUnlock()

	if c.Storage == nil {
		return func(authorPK, authorNick string) bool { return false }
	}

	blockedList := c.Storage.GetBlockedUsers()
	if len(blockedList) == 0 {
		return func(authorPK, authorNick string) bool { return false }
	}

	blockedPKs := make(map[string]bool, len(blockedList))
	for _, u := range blockedList {
		if !applyMod && u.IsModeratorBan {
			continue
		}
		if u.Area == "" || area == "" || strings.EqualFold(u.Area, area) {
			blockedPKs[strings.ToLower(u.PubKey)] = true
		}
	}

	return func(authorPK, authorNick string) bool {
		if authorPK == "" {
			return false
		}
		if strings.EqualFold(authorPK, myPKHex) {
			return false
		}
		return blockedPKs[strings.ToLower(authorPK)]
	}
}

func (c *NostrClient) isAuthorBlockedLocked(authorPK, authorNick, area string) bool {
	if authorPK == "" {
		return false
	}
	myPKHex := fmt.Sprintf("%x", c.PubKeyBytes)
	if strings.EqualFold(authorPK, myPKHex) {
		return false
	}
	if !c.ApplyModeratorBans {
		// Only check personal bans
		if c.Storage != nil {
			u, exists := c.Storage.BlockedUsers[strings.ToLower(authorPK)]
			if exists && !u.IsModeratorBan {
				if u.Area == "" || area == "" || strings.EqualFold(u.Area, area) {
					return true
				}
			}
		}
		return false
	}
	if c.Storage != nil {
		return c.Storage.IsBlocked(authorPK, area)
	}
	return false
}

func (c *NostrClient) isAreaModeratorLocked(area string) bool {
	if area == "" {
		area = c.Area
	}
	canon := storage.CanonicalAreaName(area)
	if !models.IsDefaultNetwork(c.NetworkKey) && (canon == "GENERAL" || strings.HasSuffix(canon, "-GENERAL")) && len(c.AreasList) > 1 {
		canon = c.AreasList[1].Name
		area = canon
	}
	ea, exists := c.AreasMap[canon]
	if !exists || ea == nil {
		ea = c.AreasMap[area]
	}
	if ea == nil {
		return false
	}
	myPKHex := fmt.Sprintf("%x", c.PubKeyBytes)
	if ea.ModeratorPK != "" && strings.EqualFold(ea.ModeratorPK, myPKHex) {
		return true
	}
	if !models.IsDefaultNetwork(c.NetworkKey) {
		creatorPK := c.GetNetworkCreatorPK()
		if creatorPK == "" && myPKHex != "" {
			_ = storage.SetNetworkCreatorPK(c.NetworkKey, myPKHex)
			creatorPK = myPKHex
		}
		if creatorPK != "" && strings.EqualFold(creatorPK, myPKHex) {
			return true
		}
	}
	return false
}

func (c *NostrClient) isPKAreaModeratorLocked(pk, area string) bool {
	if pk == "" {
		return false
	}
	if area == "" {
		area = c.Area
	}
	canon := storage.CanonicalAreaName(area)
	ea, exists := c.AreasMap[canon]
	if !exists || ea == nil {
		ea = c.AreasMap[area]
	}
	if ea == nil {
		return false
	}
	if ea.ModeratorPK != "" && strings.EqualFold(ea.ModeratorPK, pk) {
		return true
	}
	return false
}

func (c *NostrClient) IsAreaModerator(area string) bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.isAreaModeratorLocked(area)
}

func (c *NostrClient) PinMessage(area, msgID string) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	if area == "" {
		area = c.Area
	}
	canon := storage.CanonicalAreaName(area)
	if !models.IsDefaultNetwork(c.NetworkKey) && (canon == "GENERAL" || strings.HasSuffix(canon, "-GENERAL")) && len(c.AreasList) > 1 {
		canon = c.AreasList[1].Name
		area = canon
	}
	if canon == "" || canon == "NETMAIL" {
		return fmt.Errorf("cannot pin message in this area")
	}

	ea := c.AreasMap[canon]
	if ea == nil {
		ea = c.AreasMap[area]
	}
	if ea == nil {
		return fmt.Errorf("conference %s not found", area)
	}

	// Verify msgID exists in area
	var targetMsg *models.Message
	for _, m := range c.AreaRawMessages[canon] {
		if m != nil && m.ID == msgID {
			targetMsg = m
			break
		}
	}
	if targetMsg == nil {
		for _, m := range c.AreaRawMessages[area] {
			if m != nil && m.ID == msgID {
				targetMsg = m
				break
			}
		}
	}
	if targetMsg == nil {
		return fmt.Errorf("message %s not found in conference", msgID)
	}

	myPKHex := fmt.Sprintf("%x", c.PubKeyBytes)
	isAuthor := targetMsg.FromPK != "" && strings.EqualFold(targetMsg.FromPK, myPKHex)
	if !isAuthor && !c.isAreaModeratorLocked(canon) {
		return fmt.Errorf("only the author or conference moderator can pin messages")
	}

	ea.PinnedMsgID = msgID
	c.AreasMap[canon] = ea
	c.AreasMap[area] = ea
	if c.Storage != nil {
		_ = c.Storage.SetAreaPinnedMessage(canon, msgID)
	}

	c.rebuildAreaThreadsLocked(canon)
	c.InvalidateVisibleTreeLocked()

	go c.PublishUserAreasList()

	return nil
}

func (c *NostrClient) UnpinMessage(area string) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	if area == "" {
		area = c.Area
	}
	canon := storage.CanonicalAreaName(area)
	if !models.IsDefaultNetwork(c.NetworkKey) && (canon == "GENERAL" || strings.HasSuffix(canon, "-GENERAL")) && len(c.AreasList) > 1 {
		canon = c.AreasList[1].Name
		area = canon
	}
	if canon == "" || canon == "NETMAIL" {
		return fmt.Errorf("invalid area")
	}

	ea := c.AreasMap[canon]
	if ea == nil {
		ea = c.AreasMap[area]
	}
	if ea == nil {
		return fmt.Errorf("conference %s not found", area)
	}

	if !c.isAreaModeratorLocked(canon) {
		return fmt.Errorf("only the author or conference moderator can unpin messages")
	}

	ea.PinnedMsgID = ""
	c.AreasMap[canon] = ea
	c.AreasMap[area] = ea
	if c.Storage != nil {
		_ = c.Storage.SetAreaPinnedMessage(canon, "")
	}

	c.rebuildAreaThreadsLocked(canon)
	c.InvalidateVisibleTreeLocked()

	go c.PublishUserAreasList()

	return nil
}

func (c *NostrClient) BlockAuthor(pubkey, nick, reason, area string, asModerator bool) error {
	pubkey = strings.ToLower(strings.TrimSpace(pubkey))
	if pubkey == "" {
		return fmt.Errorf("empty public key")
	}
	if cleanPK, err := crypto.ParseNostrAddress(pubkey); err == nil && cleanPK != "" {
		pubkey = cleanPK
	}
	myPKHex := fmt.Sprintf("%x", c.PubKeyBytes)
	if strings.EqualFold(pubkey, myPKHex) {
		return fmt.Errorf("cannot block yourself")
	}

	u := models.BlockedUser{
		PubKey:         pubkey,
		Nick:           nick,
		Reason:         reason,
		BlockedAt:      clock.Unix(),
		IsModeratorBan: asModerator,
		Area:           area,
	}

	if err := c.Storage.AddBlockedUser(u); err != nil {
		return err
	}

	if asModerator && area != "" {
		tags := [][]string{
			{"p", pubkey},
			{"area", area},
			{"action", "ban"},
		}
		if reason != "" {
			tags = append(tags, []string{"reason", reason})
		}
		ev := c.CreateEvent(1984, fmt.Sprintf("MODERATOR_BAN:%s", pubkey), tags)
		c.BroadcastEvent(ev)
	}

	c.RebuildThreadsForArea(c.Area)
	c.SetStatus(fmt.Sprintf("🚫 Author <%s> blocked", nick))
	return nil
}

func (c *NostrClient) UnblockAuthor(pubkey string) error {
	pubkey = strings.ToLower(strings.TrimSpace(pubkey))
	if pubkey == "" {
		return fmt.Errorf("empty public key")
	}
	if cleanPK, err := crypto.ParseNostrAddress(pubkey); err == nil && cleanPK != "" {
		pubkey = cleanPK
	}

	if err := c.Storage.RemoveBlockedUser(pubkey); err != nil {
		return err
	}

	c.RebuildThreadsForArea(c.Area)
	c.SetStatus("✓ Author unblocked, messages restored")
	return nil
}

func (c *NostrClient) GetBlockedUsers() []models.BlockedUser {
	if c.Storage == nil {
		return nil
	}
	return c.Storage.GetBlockedUsers()
}

func (c *NostrClient) ToggleApplyModeratorBans() bool {
	c.mu.Lock()
	c.ApplyModeratorBans = !c.ApplyModeratorBans
	res := c.ApplyModeratorBans
	c.mu.Unlock()
	c.RebuildThreadsForArea(c.Area)
	return res
}

func (c *NostrClient) RebuildThreadsForArea(area string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.rebuildAreaThreadsLocked(area)
}

func (c *NostrClient) ReloadAreaFromStorage(area string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if area == "" {
		area = c.Area
	}
	normArea := storage.CanonicalAreaName(area)
	if normArea != "" && normArea != "NETMAIL" {
		area = normArea
	}
	if c.AreaRawMessages[area] == nil {
		c.AreaRawMessages[area] = make([]*models.Message, 0)
	}

	var areaWM int64
	if normArea != "NETMAIL" && c.Storage != nil {
		areaWM = c.Storage.GetAreaRetentionWatermark(normArea)
		if areaWM <= 0 {
			areaWM = c.Storage.GetAreaRetentionWatermark("*")
		}
	}

	// Prune any existing in-memory messages older than retention watermark
	if areaWM > 0 || c.Storage != nil {
		filteredRaw := make([]*models.Message, 0, len(c.AreaRawMessages[area]))
		for _, m := range c.AreaRawMessages[area] {
			if m == nil || m.ID == "" {
				continue
			}
			if c.Storage != nil && c.Storage.IsDeleted(m.ID) {
				continue
			}
			if areaWM > 0 && (m.TS <= areaWM || (m.TS > 1000000000000 && m.TS <= areaWM*1000)) {
				continue
			}
			filteredRaw = append(filteredRaw, m)
		}
		c.AreaRawMessages[area] = filteredRaw
	}

	if c.Storage != nil {
		if allMsgs, err := c.Storage.LoadAllMessages(); err == nil {
			for aName, msgs := range allMsgs {
				if strings.EqualFold(storage.CanonicalAreaName(aName), normArea) {
					for _, m := range msgs {
						if m == nil || m.ID == "" || c.Storage.IsDeleted(m.ID) {
							continue
						}
						if areaWM > 0 && (m.TS <= areaWM || (m.TS > 1000000000000 && m.TS <= areaWM*1000)) {
							continue
						}
						exists := false
						for _, em := range c.AreaRawMessages[area] {
							if em.ID == m.ID {
								exists = true
								break
							}
						}
						if !exists {
							c.AreaRawMessages[area] = append(c.AreaRawMessages[area], m)
						}
					}
				}
			}
		}
	}
	c.rebuildAreaThreadsLocked(area)
}

func (c *NostrClient) rebuildAreaThreadsLocked(area string) {
	if area == "" {
		area = c.Area
	}
	normArea := storage.CanonicalAreaName(area)
	if !models.IsDefaultNetwork(c.NetworkKey) && (normArea == "GENERAL" || strings.HasSuffix(normArea, "-GENERAL")) && len(c.AreasList) > 1 {
		normArea = c.AreasList[1].Name
		area = normArea
	} else if normArea != "" && normArea != "NETMAIL" {
		area = normArea
	}

	var areaWM int64
	if normArea != "NETMAIL" && c.Storage != nil {
		areaWM = c.Storage.GetAreaRetentionWatermark(normArea)
		if areaWM <= 0 {
			areaWM = c.Storage.GetAreaRetentionWatermark("*")
		}
	}

	rawMsgs := c.AreaRawMessages[area]
	if len(rawMsgs) == 0 {
		for aName, msgs := range c.AreaRawMessages {
			if strings.EqualFold(storage.CanonicalAreaName(aName), normArea) && len(msgs) > 0 {
				rawMsgs = msgs
				c.AreaRawMessages[area] = msgs
				break
			}
		}
	}
	if len(rawMsgs) == 0 && strings.EqualFold(storage.CanonicalAreaName(area), storage.CanonicalAreaName(c.Area)) {
		rawMsgs = c.RawMessages
		c.AreaRawMessages[area] = rawMsgs
	}
	if len(rawMsgs) == 0 && c.Storage != nil {
		if allMsgs, err := c.Storage.LoadAllMessages(); err == nil {
			for aName, msgs := range allMsgs {
				if strings.EqualFold(storage.CanonicalAreaName(aName), normArea) {
					for _, m := range msgs {
						if m != nil && m.ID != "" && !c.Storage.IsDeleted(m.ID) {
							if areaWM > 0 && (m.TS <= areaWM || (m.TS > 1000000000000 && m.TS <= areaWM*1000)) {
								continue
							}
							c.AreaRawMessages[area] = append(c.AreaRawMessages[area], m)
						}
					}
				}
			}
			rawMsgs = c.AreaRawMessages[area]
		}
	}
	if rawMsgs != nil && areaWM > 0 {
		var filtered []*models.Message
		for _, m := range rawMsgs {
			if m != nil && m.ID != "" && !c.Storage.IsDeleted(m.ID) {
				if m.TS <= areaWM || (m.TS > 1000000000000 && m.TS <= areaWM*1000) {
					continue
				}
				filtered = append(filtered, m)
			}
		}
		rawMsgs = filtered
		c.AreaRawMessages[area] = rawMsgs
	}
	if rawMsgs == nil {
		return
	}

	savedFoldStates := make(map[string]bool)
	if existingThreads := c.AreaThreadsMap[area]; existingThreads != nil {
		for k, th := range existingThreads {
			if th != nil {
				savedFoldStates[k] = th.IsFolded
			}
		}
	}

	c.AreaThreads[area] = make([]*models.MessageThread, 0)
	c.AreaThreadsMap[area] = make(map[string]*models.MessageThread)
	if strings.EqualFold(storage.CanonicalAreaName(area), storage.CanonicalAreaName(c.Area)) {
		c.Threads = make([]*models.MessageThread, 0)
		c.ThreadsMap = make(map[string]*models.MessageThread)
		c.RawMessages = rawMsgs
		c.InvalidateVisibleTreeLocked()
	}

	canon := storage.CanonicalAreaName(area)
	ea := c.AreasMap[canon]
	if ea == nil {
		ea = c.AreasMap[area]
	}
	pinnedMsgID := ""
	if ea != nil {
		pinnedMsgID = ea.PinnedMsgID
	}
	if pinnedMsgID == "" && c.Storage != nil {
		pinnedMsgID = c.Storage.GetAreaPinnedMessage(canon)
		if pinnedMsgID == "" {
			pinnedMsgID = c.Storage.GetAreaPinnedMessage(area)
		}
	}
	if pinnedMsgID != "" && ea != nil && ea.PinnedMsgID == "" {
		ea.PinnedMsgID = pinnedMsgID
	}

	for _, m := range rawMsgs {
		if c.Storage != nil && c.Storage.IsDeleted(m.ID) {
			continue
		}
		if pinnedMsgID != "" && m.ID == pinnedMsgID {
			m.IsPinned = true
		} else {
			m.IsPinned = false
		}
		c.insertMessageIntoThreadsLocked(m, area)
	}

	for k, th := range c.AreaThreadsMap[area] {
		if th == nil {
			continue
		}
		th.IsPinned = false
		if pinnedMsgID != "" {
			for _, m := range th.GetMessagesUnsafe() {
				if m.ID == pinnedMsgID {
					m.IsPinned = true
					th.IsPinned = true
					break
				}
			}
		}
		if folded, ok := savedFoldStates[k]; ok {
			th.IsFolded = folded
		} else if c.UnfoldThreadsByDefault {
			th.IsFolded = false
		} else {
			th.IsFolded = (th.ThreadType != "peer_chat")
		}
	}

	if strings.Contains(area, ".") {
		legacyArea := strings.ReplaceAll(area, ".", "..")
		if legacyArea != area {
			c.AreaThreads[legacyArea] = c.AreaThreads[area]
			c.AreaThreadsMap[legacyArea] = c.AreaThreadsMap[area]
			c.AreaRawMessages[legacyArea] = c.AreaRawMessages[area]
		}
	}

	if strings.EqualFold(storage.CanonicalAreaName(area), storage.CanonicalAreaName(c.Area)) {
		c.InvalidateVisibleTreeLocked()
		if len(c.Threads) == 0 {
			c.SelectedRowIdx = 0
		}
	}
}

func (c *NostrClient) InsertMessageIntoArea(msg *models.Message, targetArea string) {
	if msg == nil || msg.ID == "" || c == nil || !c.Running {
		return
	}
	if c.Storage != nil && c.Storage.IsDeleted(msg.ID) {
		return
	}

	canonTarget := storage.CanonicalAreaName(targetArea)
	if !msg.IsE2E && !strings.EqualFold(canonTarget, "NETMAIL") {
		wm := c.GetAreaWatermark(canonTarget)
		if wm > 0 && (msg.TS <= wm || (msg.TS > 1000000000000 && msg.TS <= wm*1000)) {
			c.mu.Lock()
			if c.SeenEvents != nil {
				c.SeenEvents[msg.ID] = true
			}
			c.mu.Unlock()
			if c.Running && c.Storage != nil {
				c.Storage.AddSeenEvent(msg.ID)
			}
			return
		}
	}

	c.mu.Lock()
	if !c.Running {
		c.mu.Unlock()
		return
	}

	if msg.IsE2E {
		targetArea = "NETMAIL"
	} else {
		targetArea = storage.CanonicalAreaName(targetArea)
	}
	if !models.IsDefaultNetwork(c.NetworkKey) && targetArea == "GENERAL" && len(c.AreasList) > 1 {
		targetArea = c.AreasList[1].Name
	}
	if targetArea == "" {
		if msg.IsE2E {
			targetArea = "NETMAIL"
		} else {
			targetArea = storage.CanonicalAreaName(c.Area)
		}
	}
	if targetArea == "" {
		targetArea = "NETMAIL"
	}

	// Always retain in AreaRawMessages for complete unblock restoration
	if c.AreaRawMessages[targetArea] == nil {
		c.AreaRawMessages[targetArea] = make([]*models.Message, 0)
	}

	exists := false
	for _, m := range c.AreaRawMessages[targetArea] {
		if m.ID == msg.ID && msg.ID != "" {
			if strings.HasPrefix(msg.ID, "call_") || msg.Type == "📞 VOICE CALL" || strings.Contains(msg.Type, "VOICE_CALL") {
				m.Body = msg.Body
				m.DateStr = msg.DateStr
				m.TS = msg.TS
				m.Status = msg.Status
				m.Type = msg.Type
				m.Tags = msg.Tags
				for _, rm := range c.RawMessages {
					if rm != nil && rm.ID == msg.ID {
						rm.Body = msg.Body
						rm.DateStr = msg.DateStr
						rm.TS = msg.TS
						rm.Status = msg.Status
						rm.Type = msg.Type
						rm.Tags = msg.Tags
						break
					}
				}
				for _, ms := range c.ChatThreads {
					for _, cm := range ms {
						if cm != nil && cm.ID == msg.ID {
							cm.Body = msg.Body
							cm.DateStr = msg.DateStr
							cm.TS = msg.TS
							cm.Status = msg.Status
							cm.Type = msg.Type
							cm.Tags = msg.Tags
							break
						}
					}
				}
				if c.Storage != nil {
					_ = c.Storage.InsertMessage(targetArea, m)
				}
				c.InvalidateVisibleTreeLocked()
			}
			exists = true
			break
		}
		sameAuthor := (m.FromPK != "" && strings.EqualFold(m.FromPK, msg.FromPK)) || (m.From != "" && strings.EqualFold(m.From, msg.From))
		diff := m.TS - msg.TS
		if diff < 0 {
			diff = -diff
		}
		isPendingMatch := ((strings.HasPrefix(m.ID, "pending_") || strings.HasPrefix(m.ID, "eph_sent_") || strings.HasPrefix(m.ID, "relay_echo_")) && !strings.HasPrefix(msg.ID, "pending_") && !strings.HasPrefix(msg.ID, "eph_sent_") && !strings.HasPrefix(msg.ID, "relay_echo_") && msg.ID != "") ||
			((strings.HasPrefix(msg.ID, "pending_") || strings.HasPrefix(msg.ID, "eph_sent_") || strings.HasPrefix(msg.ID, "relay_echo_")) && !strings.HasPrefix(m.ID, "pending_") && !strings.HasPrefix(m.ID, "eph_sent_") && !strings.HasPrefix(m.ID, "relay_echo_") && m.ID != "") ||
			(m.ID == "" || msg.ID == "")
		isDuplicate := (isPendingMatch && diff <= 30) || (!strings.EqualFold(targetArea, "NETMAIL") && !msg.IsE2E && diff <= 10)
		if isDuplicate && sameAuthor && diff <= 30 && m.Body == msg.Body && m.Body != "" {
			if msg.Status == "sent" && m.Status != "sent" {
				m.Status = "sent"
			}
			exists = true
			break
		}
	}

	var msgCopy models.Message
	shouldPersist := false
	var st *storage.ProfileStorage
	var netKey string
	var isFullSync bool
	var isOwn bool

	if !exists {
		c.AreaRawMessages[targetArea] = append(c.AreaRawMessages[targetArea], msg)
		if strings.Contains(targetArea, ".") {
			legacyArea := strings.ReplaceAll(targetArea, ".", "..")
			if legacyArea != targetArea {
				c.AreaRawMessages[legacyArea] = c.AreaRawMessages[targetArea]
			}
		}
		if !models.IsDefaultNetwork(c.NetworkKey) {
			if strings.HasSuffix(targetArea, "-GENERAL") {
				c.AreaRawMessages["GENERAL"] = c.AreaRawMessages[targetArea]
			} else if targetArea == "GENERAL" {
				for aName := range c.AreasMap {
					if strings.HasSuffix(aName, "-GENERAL") {
						c.AreaRawMessages[aName] = c.AreaRawMessages[targetArea]
						break
					}
				}
			}
		}
		isCurrentArea := strings.EqualFold(storage.CanonicalAreaName(targetArea), storage.CanonicalAreaName(c.Area)) ||
			(!models.IsDefaultNetwork(c.NetworkKey) &&
				((strings.HasSuffix(targetArea, "-GENERAL") && (c.Area == "GENERAL" || strings.HasSuffix(c.Area, "-GENERAL"))) ||
					(targetArea == "GENERAL" && (c.Area == "GENERAL" || strings.HasSuffix(c.Area, "-GENERAL")))))
		if isCurrentArea {
			c.RawMessages = append(c.RawMessages, msg)
		}
		if c.Storage != nil {
			shouldPersist = true
			st = c.Storage
			netKey = c.NetworkKey
			isFullSync = c.isFullSyncRequestedLocked()
			msgCopy = *msg
			if strings.EqualFold(targetArea, "NETMAIL") || msgCopy.IsE2E {
				myPKHex := strings.ToLower(fmt.Sprintf("%x", c.PubKeyBytes))
				if msgCopy.FromPK != "" && !strings.EqualFold(msgCopy.FromPK, myPKHex) {
					msgCopy.PeerPK = msgCopy.FromPK
				} else if msgCopy.PeerPK == "" || strings.EqualFold(msgCopy.PeerPK, myPKHex) {
					if msgCopy.To != "" && !strings.EqualFold(msgCopy.To, "All") {
						if len(msgCopy.To) == 64 {
							msgCopy.PeerPK = msgCopy.To
						} else if cleanPK, err := crypto.ParseNostrAddress(msgCopy.To); err == nil && cleanPK != "" {
							msgCopy.PeerPK = cleanPK
						} else {
							msgCopy.PeerPK = c.resolveTargetPubkeyLocked(msgCopy.To)
							if msgCopy.PeerPK == "" && c.Storage != nil {
								msgCopy.PeerPK = c.Storage.ResolveNickToPubkey(msgCopy.To)
							}
						}
					}
				}
				if msgCopy.PeerPK != "" {
					msgCopy.PeerPK = strings.ToLower(msgCopy.PeerPK)
				}
				if msgCopy.PeerPK != "" && (msgCopy.PeerNick == "" || msgCopy.PeerNick == msgCopy.PeerPK) {
					msgCopy.PeerNick = c.resolveNickLocked(msgCopy.PeerPK)
				}
				msg.PeerPK = msgCopy.PeerPK
				msg.PeerNick = msgCopy.PeerNick
			}
			if msg.ImageAttachment != nil {
				newMap := make(map[string]interface{}, len(msg.ImageAttachment))
				for k, v := range msg.ImageAttachment {
					newMap[k] = v
				}
				msgCopy.ImageAttachment = newMap
			}
			myPKHex := ""
			if len(c.PubKeyBytes) == 32 {
				myPKHex = fmt.Sprintf("%x", c.PubKeyBytes)
			}
			isOwn = (myPKHex != "" && strings.EqualFold(msg.FromPK, myPKHex)) || (c.Nickname != "" && strings.EqualFold(msg.From, c.Nickname))
		}
	}

	if msg.From != "" && msg.FromPK != "" {
		if c.DiscoveredBBSUsers == nil {
			c.DiscoveredBBSUsers = make(map[string]models.Peer)
		}
		c.DiscoveredBBSUsers[strings.ToLower(msg.From)] = models.Peer{
			Nick:    msg.From,
			PubKey:  msg.FromPK,
			Source:  "BBS Conference",
			AddedAt: msg.TS,
		}
	}
	if msg.PeerNick != "" && msg.PeerPK != "" {
		if c.DiscoveredBBSUsers == nil {
			c.DiscoveredBBSUsers = make(map[string]models.Peer)
		}
		c.DiscoveredBBSUsers[strings.ToLower(msg.PeerNick)] = models.Peer{
			Nick:    msg.PeerNick,
			PubKey:  msg.PeerPK,
			Source:  "BBS Contacts",
			AddedAt: msg.TS,
		}
	}

	if !exists {
		c.insertMessageIntoThreadsLocked(msg, targetArea)
	}
	c.mu.Unlock()
	c.MarkSnapshotDirty()

	// Perform disk I/O outside of c.mu lock!
	if shouldPersist && st != nil && c.Running {
		msgCopy.IsLive = isOwn || c.ConsumeEventLive(msg.ID)
		_ = st.InsertMessage(targetArea, &msgCopy)
		// Only update sync state for incoming peer messages, NEVER for locally sent outgoing messages
		if !isOwn && msg.TS > 0 && msg.TS <= clock.Unix() {
			if msg.IsE2E || strings.EqualFold(targetArea, "NETMAIL") {
				_ = st.SaveSyncState("dm", msg.TS)
			} else {
				if isFullSync {
					c.RecordPendingSyncTS(targetArea, msg.TS)
				} else {
					_ = st.SaveAreaSyncStateForNet(netKey, targetArea, msg.TS)
					_ = st.SaveSyncState("echo", msg.TS)
				}
			}
		}
	}

	if !exists && c.OnMessageReceived != nil && c.Running {
		cb := c.OnMessageReceived
		go cb(targetArea, msg)
	}
}

func (c *NostrClient) loadPersistedMessages() {
	if c.Storage == nil {
		return
	}
	if c.Storage.DB != nil && c.Nickname != "" {
		_ = c.Storage.DB.SyncProfileDMsFromOtherNetworks(c.Nickname)
	}
	c.mu.Lock()
	if c.SeenEvents == nil {
		c.SeenEvents = make(map[string]bool)
	}
	persistedSeen := c.Storage.LoadSeenEvents(30000)
	for eid := range persistedSeen {
		c.SeenEvents[eid] = true
	}
	_ = c.Storage.PurgeOldSeenEvents(14 * 86400)
	c.mu.Unlock()

	allMsgs, err := c.Storage.LoadAllMessages()
	if err != nil || len(allMsgs) == 0 {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()

	for area, msgs := range allMsgs {
		targetArea := strings.ToUpper(strings.TrimSpace(area))
		if targetArea != "NETMAIL" {
			targetArea = storage.CanonicalAreaName(targetArea)
		}
		if targetArea == "" {
			targetArea = storage.CanonicalAreaName(c.Area)
		}
		if targetArea == "" {
			targetArea = "NETMAIL"
		}
		if c.AreaRawMessages[targetArea] == nil {
			c.AreaRawMessages[targetArea] = make([]*models.Message, 0, len(msgs))
		}
		var areaWM int64
		if targetArea != "NETMAIL" {
			areaWM = c.getAreaWatermarkLocked(targetArea)
		}
		for _, msg := range msgs {
			if msg == nil || msg.ID == "" || c.Storage.IsDeleted(msg.ID) {
				continue
			}
			if areaWM > 0 && (msg.TS <= areaWM || (msg.TS > 1000000000000 && msg.TS <= areaWM*1000)) {
				myPK := hex.EncodeToString(c.PubKeyBytes)
				if myPK == "" || !strings.EqualFold(msg.FromPK, myPK) {
					c.SeenEvents[msg.ID] = true
					continue
				}
			}
			c.SeenEvents[msg.ID] = true
			c.AreaRawMessages[targetArea] = append(c.AreaRawMessages[targetArea], msg)
			if targetArea != "NETMAIL" {
				if _, exists := c.AreasMap[targetArea]; !exists {
					idHash := sha256.Sum256([]byte(fmt.Sprintf("%s_area_%s", c.NetworkKey, strings.ToLower(targetArea))))
					ea := &models.EchoArea{
						ID:          hex.EncodeToString(idHash[:]),
						Name:        targetArea,
						Description: fmt.Sprintf("Conference %s", targetArea),
						CreatedAt:   msg.TS,
					}
					c.AreasMap[targetArea] = ea
					c.AreasMap[storage.CanonicalAreaName(targetArea)] = ea
					if strings.Contains(targetArea, ".") {
						c.AreasMap[strings.ReplaceAll(targetArea, ".", "..")] = ea
					}
					c.AreasList = append(c.AreasList, ea)
				}
			}
			if strings.Contains(targetArea, ".") {
				legacyArea := strings.ReplaceAll(targetArea, ".", "..")
				if legacyArea != targetArea {
					c.AreaRawMessages[legacyArea] = c.AreaRawMessages[targetArea]
				}
			}
			if strings.EqualFold(storage.CanonicalAreaName(targetArea), storage.CanonicalAreaName(c.Area)) {
				c.RawMessages = append(c.RawMessages, msg)
			}
			if msg.From != "" && msg.FromPK != "" {
				if c.DiscoveredBBSUsers == nil {
					c.DiscoveredBBSUsers = make(map[string]models.Peer)
				}
				c.DiscoveredBBSUsers[strings.ToLower(msg.From)] = models.Peer{
					Nick:    msg.From,
					PubKey:  msg.FromPK,
					Source:  "BBS Conference",
					AddedAt: msg.TS,
				}
			}
			if msg.PeerNick != "" && msg.PeerPK != "" {
				if c.DiscoveredBBSUsers == nil {
					c.DiscoveredBBSUsers = make(map[string]models.Peer)
				}
				c.DiscoveredBBSUsers[strings.ToLower(msg.PeerNick)] = models.Peer{
					Nick:    msg.PeerNick,
					PubKey:  msg.PeerPK,
					Source:  "BBS Contacts",
					AddedAt: msg.TS,
				}
			}
			c.insertMessageIntoThreadsLocked(msg, targetArea)
		}
	}

	if c.Area != "" {
		c.rebuildAreaThreadsLocked(c.Area)
	}
}

func (c *NostrClient) InsertMessageIntoThreads(msg *models.Message) {
	targetArea := c.Area
	if msg != nil && (msg.IsE2E || strings.Contains(msg.Type, "NETMAIL") || msg.PeerPK != "") {
		targetArea = "NETMAIL"
	}
	c.InsertMessageIntoArea(msg, targetArea)
}

func (c *NostrClient) insertMessageIntoThreadsLocked(msg *models.Message, area string) {
	if msg == nil || msg.ID == "" {
		return
	}
	if c.Storage != nil && c.Storage.IsDeleted(msg.ID) {
		return
	}
	area = strings.ToUpper(strings.TrimSpace(area))
	if area != "NETMAIL" {
		area = storage.CanonicalAreaName(area)
	}
	if area == "" {
		area = storage.CanonicalAreaName(c.Area)
	}
	if area == "" {
		area = "NETMAIL"
	}
	if c.isAuthorBlockedLocked(msg.FromPK, msg.From, area) {
		return
	}

	if msg.From == "" || len(msg.From) == 64 || strings.HasPrefix(msg.From, "npub1") || msg.From == msg.FromPK || (len(msg.FromPK) >= 8 && msg.From == msg.FromPK[:8]) {
		if r := c.resolveNickLocked(msg.FromPK); r != "" && len(r) != 64 && !strings.HasPrefix(r, "npub1") && (len(msg.FromPK) < 8 || r != msg.FromPK[:8]) {
			msg.From = r
		}
	}

	if strings.EqualFold(area, "NETMAIL") || msg.IsE2E {
		msg.IsE2E = true
		myPKHex := strings.ToLower(fmt.Sprintf("%x", c.PubKeyBytes))
		if msg.FromPK != "" && !strings.EqualFold(msg.FromPK, myPKHex) {
			msg.PeerPK = msg.FromPK
		} else if msg.PeerPK == "" || strings.EqualFold(msg.PeerPK, myPKHex) {
			if msg.To != "" && !strings.EqualFold(msg.To, "All") {
				if len(msg.To) == 64 {
					msg.PeerPK = msg.To
				} else if cleanPK, err := crypto.ParseNostrAddress(msg.To); err == nil && cleanPK != "" {
					msg.PeerPK = cleanPK
				} else {
					msg.PeerPK = c.resolveTargetPubkeyLocked(msg.To)
					if msg.PeerPK == "" && c.Storage != nil {
						msg.PeerPK = c.Storage.ResolveNickToPubkey(msg.To)
					}
				}
			}
		}
		if msg.PeerPK != "" {
			msg.PeerPK = strings.ToLower(msg.PeerPK)
		}
	}

	if c.AreaThreadsMap == nil {
		c.AreaThreadsMap = make(map[string]map[string]*models.MessageThread)
	}
	if c.AreaThreads == nil {
		c.AreaThreads = make(map[string][]*models.MessageThread)
	}

	var threadKey, threadType, threadTitle string

	if msg.IsE2E || strings.EqualFold(area, "NETMAIL") {
		peerKey := strings.ToLower(msg.PeerPK)
		myPKHex := strings.ToLower(fmt.Sprintf("%x", c.PubKeyBytes))
		if peerKey == "" || strings.EqualFold(peerKey, myPKHex) {
			if msg.FromPK != "" && !strings.EqualFold(msg.FromPK, myPKHex) {
				peerKey = strings.ToLower(msg.FromPK)
			} else if msg.To != "" && !strings.EqualFold(msg.To, "All") {
				if len(msg.To) == 64 {
					peerKey = strings.ToLower(msg.To)
				} else if cleanPK, err := crypto.ParseNostrAddress(msg.To); err == nil && cleanPK != "" {
					peerKey = cleanPK
				} else {
					peerKey = c.resolveTargetPubkeyLocked(msg.To)
					if peerKey == "" && c.Storage != nil {
						peerKey = c.Storage.ResolveNickToPubkey(msg.To)
					}
					if peerKey == "" {
						peerKey = strings.ToLower(msg.To)
					}
				}
			}
		}
		if peerKey != "" {
			msg.PeerPK = peerKey
			msg.IsE2E = true
			threadKey = fmt.Sprintf("peer_%s", peerKey)
			threadType = "peer_chat"
			peerNick := msg.PeerNick
			if peerNick == "" || peerNick == peerKey || len(peerNick) == 64 || strings.HasPrefix(peerNick, "npub1") || (len(peerKey) >= 8 && peerNick == peerKey[:8]) {
				if r := c.resolveNickLocked(peerKey); r != "" && len(r) != 64 && !strings.HasPrefix(r, "npub1") && (len(peerKey) < 8 || r != peerKey[:8]) {
					peerNick = r
				} else if peerNick == "" || peerNick == peerKey {
					peerNick = peerKey[:min(8, len(peerKey))]
				}
			}
			threadTitle = peerNick

			if c.AreaThreads["NETMAIL"] == nil {
				c.AreaThreads["NETMAIL"] = make([]*models.MessageThread, 0)
			}
			if c.AreaThreadsMap["NETMAIL"] == nil {
				c.AreaThreadsMap["NETMAIL"] = make(map[string]*models.MessageThread)
			}

			th, exists := c.AreaThreadsMap["NETMAIL"][threadKey]
			if !exists {
				th = models.NewMessageThread(threadKey, threadType, threadTitle)
				th.PeerPK = peerKey
				c.AreaThreadsMap["NETMAIL"][threadKey] = th
				c.AreaThreads["NETMAIL"] = append(c.AreaThreads["NETMAIL"], th)
			} else {
				if th.PeerPK == "" {
					th.PeerPK = peerKey
				}
				if th.Title == "" || strings.HasPrefix(th.Title, "P2P") || (len(peerKey) >= 8 && th.Title == peerKey[:8]) {
					if peerNick != "" && (len(peerKey) < 8 || peerNick != peerKey[:8]) {
						th.Title = peerNick
					}
				}
			}

			added := th.AddMessage(msg)
			if added {
				th.IsFolded = false
			}
			c.appendChatThreadMessage(peerKey, msg)

			if strings.EqualFold(c.Area, "NETMAIL") && (added || !exists) {
				c.Threads = c.AreaThreads["NETMAIL"]
				c.ThreadsMap = c.AreaThreadsMap["NETMAIL"]
				c.InvalidateVisibleTreeLocked()
			}
			return
		}
	}

	normSubj := models.NormalizeTopicKey(msg.Subj)
	threadKey = fmt.Sprintf("echo_%s", strings.ToLower(normSubj))
	if msg.IsGroupChat {
		threadType = "group_chat"
	} else {
		threadType = "echomail"
	}
	threadTitle = normSubj

	if c.AreaThreadsMap[area] == nil {
		c.AreaThreadsMap[area] = make(map[string]*models.MessageThread)
	}
	if c.AreaThreads[area] == nil {
		c.AreaThreads[area] = make([]*models.MessageThread, 0)
	}
	targetThreadsMap := c.AreaThreadsMap[area]

	th, exists := targetThreadsMap[threadKey]
	if !exists {
		th = models.NewMessageThread(threadKey, threadType, threadTitle)
		if c.UnfoldThreadsByDefault {
			th.IsFolded = false
		} else {
			th.IsFolded = (threadType != "peer_chat")
		}
		targetThreadsMap[threadKey] = th
		c.AreaThreads[area] = append(c.AreaThreads[area], th)
		if strings.EqualFold(storage.CanonicalAreaName(area), storage.CanonicalAreaName(c.Area)) {
			c.Threads = c.AreaThreads[area]
			c.ThreadsMap = targetThreadsMap
		}
	} else if msg.IsGroupChat {
		th.ThreadType = "group_chat"
	}

	added := th.AddMessage(msg)

	canonArea := storage.CanonicalAreaName(area)
	eaArea := c.AreasMap[canonArea]
	if eaArea == nil {
		eaArea = c.AreasMap[area]
	}
	pinnedMsgID := ""
	if eaArea != nil {
		pinnedMsgID = eaArea.PinnedMsgID
	}
	if pinnedMsgID == "" && c.Storage != nil {
		pinnedMsgID = c.Storage.GetAreaPinnedMessage(canonArea)
		if pinnedMsgID == "" {
			pinnedMsgID = c.Storage.GetAreaPinnedMessage(area)
		}
	}
	if pinnedMsgID != "" && eaArea != nil && eaArea.PinnedMsgID == "" {
		eaArea.PinnedMsgID = pinnedMsgID
	}
	if pinnedMsgID != "" && msg.ID == pinnedMsgID {
		msg.IsPinned = true
		th.IsPinned = true
	}
	if strings.Contains(area, ".") {
		legacyArea := strings.ReplaceAll(area, ".", "..")
		if legacyArea != area {
			c.AreaThreads[legacyArea] = c.AreaThreads[area]
			c.AreaThreadsMap[legacyArea] = targetThreadsMap
		}
	}
	if (strings.EqualFold(storage.CanonicalAreaName(area), storage.CanonicalAreaName(c.Area)) || c.Area == "" || area == "") && (added || !exists) {
		c.Threads = c.AreaThreads[area]
		c.ThreadsMap = targetThreadsMap
		c.InvalidateVisibleTreeLocked()
	}
}

func (c *NostrClient) InvalidateVisibleTreeLocked() {
	c.visibleTreeValid = false
	c.cachedVisibleItems = nil
	c.visibleTreeVersion++
}

func (c *NostrClient) InvalidateVisibleTree() {
	c.mu.Lock()
	c.InvalidateVisibleTreeLocked()
	c.mu.Unlock()
	c.MarkSnapshotDirty()
}

func (c *NostrClient) GetVisibleTreeVersion() int64 {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.visibleTreeVersion
}

func (c *NostrClient) GetVisibleItems() []*models.VisibleTreeItem {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.getVisibleItemsLocked()
}

func (c *NostrClient) GetVisibleCount() int {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if c.visibleTreeValid && c.cachedVisibleItems != nil {
		return len(c.cachedVisibleItems)
	}
	return len(c.getVisibleItemsLocked())
}

func formatTreeItemLine(item *models.VisibleTreeItem) string {
	if item == nil {
		return ""
	}
	prefix := "  "
	if item.ItemType == "thread_root" {
		if item.Count > 1 {
			if item.IsFolded {
				prefix = "[+] "
			} else {
				prefix = "[-] "
			}
		} else {
			prefix = " •  "
		}
	} else if item.ItemType == "peer_root" {
		if item.IsFolded {
			prefix = "[+] "
		} else {
			prefix = "[-] "
		}
	} else if item.ItemType == "subthread_root" {
		if item.IsFolded {
			prefix = "  [+] "
		} else {
			prefix = "  [-] "
		}
	} else {
		if item.Depth == 2 {
			if item.IsLastReply {
				prefix = "      └─ "
			} else {
				prefix = "      ├─ "
			}
		} else {
			if item.IsLastReply {
				prefix = " └─ "
			} else {
				prefix = " ├─ "
			}
		}
	}

	dateStr := ""
	fromStr := ""
	subjStr := ""
	secTag := ""
	if item.Msg != nil {
		dateStr = item.Msg.DateStr
		fromStr = item.Msg.From
		subjStr = item.Msg.Subj
		if item.Msg.IsE2E && item.ItemType != "peer_root" {
			b := models.DetermineSecurityBadge(item.Msg)
			if b != "" {
				secTag = fmt.Sprintf("[%s] ", b)
			}
		}
	}

	pinTag := ""
	if item.IsPinned {
		pinTag = "[📌] "
	}

	countStr := ""
	if item.ItemType == "peer_root" {
		fromStr = item.Title
		nSubs := 0
		if item.Thread != nil {
			nSubs = len(item.Thread.SubThreadKeys)
		}
		subjStr = fmt.Sprintf("🔒 Chat with <%s>", item.Title)
		if nSubs > 1 {
			countStr = fmt.Sprintf(" (%d msgs in %d topics)", item.Count, nSubs)
		} else {
			countStr = fmt.Sprintf(" (%d msgs)", item.Count)
		}
	} else if item.ItemType == "subthread_root" {
		subjStr = pinTag + secTag + item.Title
		if item.Count > 0 {
			countStr = fmt.Sprintf(" (%d)", item.Count)
		}
	} else if item.ItemType == "thread_root" {
		if item.Thread != nil && item.Thread.Title != "" {
			subjStr = item.Thread.Title
		}
		if item.Count > 1 {
			subjStr = pinTag + secTag + subjStr
			countStr = fmt.Sprintf(" (%d)", item.Count)
		} else {
			subjStr = pinTag + secTag + subjStr
		}
	} else {
		subjStr = pinTag + secTag + subjStr
	}

	fromRunes := []rune(fromStr)
	if len(fromRunes) > 12 {
		fromStr = string(fromRunes[:9]) + "..."
	}

	statusTag := ""
	if item.Msg != nil && item.Msg.Status != "" {
		if item.Msg.Status == "pending" {
			statusTag = " [⏳ pending]"
		} else if item.Msg.Status == "sent" {
			statusTag = " [✓ sent]"
		}
	}

	return fmt.Sprintf("%s%-13s %-12s %s%s%s", prefix, dateStr, fromStr, subjStr, countStr, statusTag)
}

func (c *NostrClient) buildVisibleItemsFromThreadsLocked(area string, threads []*models.MessageThread) []*models.VisibleTreeItem {
	var readMap map[string]bool
	if c.Storage != nil {
		readMap = c.Storage.ReadEvents
	}

	myPKHex := c.getPubKeyHexLocked()
	myNpub := c.getNpubLocked()
	myNick := c.Nickname

	sortedThreads := make([]*models.MessageThread, 0, len(threads))
	for _, th := range threads {
		if th.Count() > 0 {
			sortedThreads = append(sortedThreads, th)
		}
	}
	sort.SliceStable(sortedThreads, func(i, j int) bool {
		// Pinned threads always float to the top!
		if sortedThreads[i].IsPinned != sortedThreads[j].IsPinned {
			return sortedThreads[i].IsPinned
		}
		// Threads with unread replies-to-me float above regular unread threads
		unrToMeI, _, _ := sortedThreads[i].GetUnreadReplyToMeCount(readMap, myPKHex, myNpub, myNick)
		unrToMeJ, _, _ := sortedThreads[j].GetUnreadReplyToMeCount(readMap, myPKHex, myNpub, myNick)
		if (unrToMeI > 0) != (unrToMeJ > 0) {
			return unrToMeI > 0
		}
		unrI := sortedThreads[i].GetUnreadCount(readMap, myPKHex)
		unrJ := sortedThreads[j].GetUnreadCount(readMap, myPKHex)
		if (unrI > 0) != (unrJ > 0) {
			return unrI > 0 // Unread threads float above fully-read threads
		}
		tsI := sortedThreads[i].GetLastTimestamp()
		tsJ := sortedThreads[j].GetLastTimestamp()
		if tsI != tsJ {
			return tsI > tsJ // Newest activity (latest sent or received message) jumps to top
		}
		return sortedThreads[i].Key < sortedThreads[j].Key
	})

	isNetmail := strings.EqualFold(storage.CanonicalAreaName(area), "NETMAIL")

	visible := make([]*models.VisibleTreeItem, 0, len(sortedThreads)*2)
	for _, th := range sortedThreads {
		if th.Count() == 0 {
			continue
		}
		if isNetmail && th.ThreadType != "peer_chat" {
			continue
		}
		if !isNetmail && th.ThreadType == "peer_chat" {
			continue
		}

		unrCount := th.GetUnreadCount(readMap, myPKHex)
		hasUnr := unrCount > 0
		count := th.Count()

		if th.ThreadType == "peer_chat" {
			rootM := th.GetLastMessage()
			displayMsg := rootM
			if displayMsg != nil {
				dm := *rootM
				peerNick := th.Title
				if peerNick == "" || len(peerNick) == 64 || strings.HasPrefix(peerNick, "npub1") {
					if r := c.resolveNickLocked(th.PeerPK); r != "" && len(r) != 64 && !strings.HasPrefix(r, "npub1") {
						peerNick = r
					}
				}
				dm.From = peerNick
				dm.Subj = fmt.Sprintf("🔒 Direct Messages (%d)", count)
				displayMsg = &dm
			}
			msgs := th.GetMessagesUnsafe()

			// Peer Root Item (Level 0)
			pRoot := &models.VisibleTreeItem{
				ItemType:    "peer_root",
				Thread:      th,
				Msg:         displayMsg,
				Count:       count,
				UnreadCount: unrCount,
				IsFolded:    th.IsFolded,
				IsUnread:    hasUnr,
				Depth:       0,
				Title:       th.Title,
				HasChildren: len(msgs) > 0,
			}
			pRoot.FormattedLine = formatTreeItemLine(pRoot)
			visible = append(visible, pRoot)

			// If Peer is NOT folded, show all messages directly in single chronological order (Level 1)
			if !th.IsFolded {
				for mIdx, sm := range msgs {
					isLastMsg := (mIdx == len(msgs)-1)
					mUnr := (sm.ID != "" && (readMap == nil || !readMap[sm.ID]))
					unrItemVal := 0
					if mUnr {
						unrItemVal = 1
					}
					sReply := &models.VisibleTreeItem{
						ItemType:    "thread_reply",
						Thread:      th,
						Msg:         sm,
						Count:       1,
						UnreadCount: unrItemVal,
						IsFolded:    false,
						IsUnread:    mUnr,
						IsLastReply: isLastMsg,
						Depth:       1,
						Title:       sm.Subj,
					}
					sReply.FormattedLine = formatTreeItemLine(sReply)
					visible = append(visible, sReply)
				}
			}
		} else {
			// Echomail (public topics)
			rootM := th.GetRootMessage()
			if th.IsFolded {
				displayM := rootM
				eRoot := &models.VisibleTreeItem{
					ItemType:    "thread_root",
					Thread:      th,
					Msg:         displayM,
					Count:       count,
					UnreadCount: unrCount,
					IsFolded:    true,
					IsUnread:    hasUnr,
					Depth:       0,
					Title:       th.Title,
					IsPinned:    th.IsPinned,
				}
				eRoot.FormattedLine = formatTreeItemLine(eRoot)
				visible = append(visible, eRoot)
			} else {
				eRoot := &models.VisibleTreeItem{
					ItemType:    "thread_root",
					Thread:      th,
					Msg:         rootM,
					Count:       count,
					UnreadCount: unrCount,
					IsFolded:    false,
					IsUnread:    hasUnr,
					Depth:       0,
					Title:       th.Title,
					IsPinned:    th.IsPinned,
				}
				eRoot.FormattedLine = formatTreeItemLine(eRoot)
				visible = append(visible, eRoot)

				msgs := th.GetMessagesUnsafe()
				if len(msgs) > 1 {
					for idx, subM := range msgs[1:] {
						isLast := (idx == len(msgs)-2)
						mUnr := (subM.ID != "" && (readMap == nil || !readMap[subM.ID]))
						unrItemVal := 0
						if mUnr {
							unrItemVal = 1
						}
						eReply := &models.VisibleTreeItem{
							ItemType:    "thread_reply",
							Thread:      th,
							Msg:         subM,
							Count:       1,
							UnreadCount: unrItemVal,
							IsFolded:    false,
							IsUnread:    mUnr,
							IsLastReply: isLast,
							Depth:       1,
							Title:       subM.Subj,
							IsPinned:    subM.IsPinned,
						}
						eReply.FormattedLine = formatTreeItemLine(eReply)
						visible = append(visible, eReply)
					}
				}
			}
		}
	}
	return visible
}

func (c *NostrClient) getVisibleItemsLocked() []*models.VisibleTreeItem {
	if c.visibleTreeValid && c.cachedVisibleItems != nil {
		return c.cachedVisibleItems
	}

	if len(c.Threads) == 0 && len(c.RawMessages) > 0 {
		c.rebuildAreaThreadsLocked(c.Area)
	}

	visible := c.buildVisibleItemsFromThreadsLocked(c.Area, c.Threads)
	c.cachedVisibleItems = visible
	c.visibleTreeValid = true
	if c.SelectedRowIdx >= len(visible) {
		c.SelectedRowIdx = max(0, len(visible)-1)
	}
	return visible
}

// GetVisibleItemsForArea returns visible tree items for the requested area without switching c.Area or mutating subscriptions.
func (c *NostrClient) GetVisibleItemsForArea(area string) []*models.VisibleTreeItem {
	c.mu.Lock()
	defer c.mu.Unlock()

	normArea := storage.CanonicalAreaName(area)
	if normArea == "" {
		normArea = "NETMAIL"
	}
	if normArea == "RU.NOSTR.BBS" && c.NetworkKey != "" && c.NetworkKey != models.BBS_NETWORK_TAG {
		normArea = "NETMAIL"
	}

	if strings.EqualFold(normArea, storage.CanonicalAreaName(c.Area)) {
		return c.getVisibleItemsLocked()
	}

	// For another area (e.g. NETMAIL while browsing conferences):
	threads := c.AreaThreads[normArea]
	if len(threads) == 0 {
		for aName, ths := range c.AreaThreads {
			if strings.EqualFold(storage.CanonicalAreaName(aName), normArea) && len(ths) > 0 {
				threads = ths
				break
			}
		}
	}

	if len(threads) == 0 {
		c.rebuildAreaThreadsLocked(normArea)
		threads = c.AreaThreads[normArea]
		if len(threads) == 0 {
			for aName, ths := range c.AreaThreads {
				if strings.EqualFold(storage.CanonicalAreaName(aName), normArea) && len(ths) > 0 {
					threads = ths
					break
				}
			}
		}
	}

	return c.buildVisibleItemsFromThreadsLocked(normArea, threads)
}

// MarkMessageAsRead marks a single message as read by its event ID.
func (c *NostrClient) MarkMessageAsRead(msgID string) {
	if c == nil || msgID == "" {
		return
	}
	c.mu.Lock()
	if c.Storage != nil {
		c.Storage.MarkAsRead(msgID)
	}
	c.InvalidateVisibleTreeLocked()
	c.mu.Unlock()
	c.MarkSnapshotDirty()
}

// MarkThreadAsRead marks all messages in a thread as read.
func (c *NostrClient) MarkThreadAsRead(area, threadKey string) {
	if c == nil || threadKey == "" {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()

	var eventIDs []string

	// 1. Search active c.Threads
	for _, th := range c.Threads {
		if th != nil && (th.Key == threadKey || strings.EqualFold(th.Key, threadKey) || strings.EqualFold(th.PeerPK, threadKey)) {
			for _, m := range th.GetMessagesUnsafe() {
				if m != nil && m.ID != "" {
					eventIDs = append(eventIDs, m.ID)
				}
			}
			break
		}
	}

	// 2. If not found in c.Threads, search in c.AreaThreads for the given area (or active area)
	if len(eventIDs) == 0 {
		targetArea := area
		if targetArea == "" {
			targetArea = c.Area
		}
		if ths, ok := c.AreaThreads[targetArea]; ok {
			for _, th := range ths {
				if th != nil && (th.Key == threadKey || strings.EqualFold(th.Key, threadKey) || strings.EqualFold(th.PeerPK, threadKey)) {
					for _, m := range th.GetMessagesUnsafe() {
						if m != nil && m.ID != "" {
							eventIDs = append(eventIDs, m.ID)
						}
					}
					break
				}
			}
		}
	}

	// 3. Search in c.ChatThreads (P2P direct chats)
	if len(eventIDs) == 0 {
		for peerPK, msgs := range c.ChatThreads {
			if strings.EqualFold(peerPK, threadKey) || strings.EqualFold(fmt.Sprintf("peer_%s", peerPK), threadKey) {
				for _, m := range msgs {
					if m != nil && m.ID != "" {
						eventIDs = append(eventIDs, m.ID)
					}
				}
				break
			}
		}
	}

	// 4. If still empty, threadKey might be a single message ID
	if len(eventIDs) == 0 {
		eventIDs = append(eventIDs, threadKey)
	}

	if c.Storage != nil && len(eventIDs) > 0 {
		c.Storage.MarkMultipleAsRead(eventIDs)
	}
	c.InvalidateVisibleTreeLocked()
	c.MarkSnapshotDirty()
}

func (c *NostrClient) canDeleteThreadLocked(th *models.MessageThread) bool {
	if th == nil {
		return false
	}
	if c.Area == "NETMAIL" || th.ThreadType == "peer_chat" {
		return true
	}
	myPKHex := fmt.Sprintf("%x", c.PubKeyBytes)
	if c.isAreaModeratorLocked(c.Area) {
		return true
	}
	rootM := th.GetRootMessage()
	if rootM != nil && strings.EqualFold(rootM.FromPK, myPKHex) {
		return true
	}
	return false
}

func (c *NostrClient) CanDeleteThread(th *models.MessageThread) bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.canDeleteThreadLocked(th)
}

func (c *NostrClient) canDeleteSubThreadLocked(th *models.MessageThread, sub *models.MessageSubThread) bool {
	if sub == nil {
		return false
	}
	if c.Area == "NETMAIL" || (th != nil && th.ThreadType == "peer_chat") {
		return true
	}
	myPKHex := fmt.Sprintf("%x", c.PubKeyBytes)
	if c.isAreaModeratorLocked(c.Area) {
		return true
	}
	rootM := sub.GetRootMessage()
	if rootM != nil && strings.EqualFold(rootM.FromPK, myPKHex) {
		return true
	}
	return false
}

func (c *NostrClient) CanDeleteSubThread(th *models.MessageThread, sub *models.MessageSubThread) bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.canDeleteSubThreadLocked(th, sub)
}

func (c *NostrClient) canDeleteMessageLocked(m *models.Message) bool {
	if m == nil {
		return false
	}
	if c.Area == "NETMAIL" || m.IsE2E {
		return true
	}
	myPKHex := fmt.Sprintf("%x", c.PubKeyBytes)
	if c.isAreaModeratorLocked(c.Area) {
		return true
	}
	if strings.EqualFold(m.FromPK, myPKHex) {
		return true
	}
	return false
}

func (c *NostrClient) CanDeleteMessage(m *models.Message) bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.canDeleteMessageLocked(m)
}

// NIP-09 Cascading Deletion for Thread
func (c *NostrClient) DeleteThread(th *models.MessageThread) (bool, string) {
	if th == nil {
		return false, "Topic not found"
	}
	if !c.CanDeleteThread(th) {
		return false, "Only the author or moderator can delete this thread"
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	myPKHex := strings.ToLower(fmt.Sprintf("%x", c.PubKeyBytes))
	evIDs := make([]string, 0)
	ownIDs := make([]string, 0)
	delSet := make(map[string]bool)
	for _, m := range th.Messages {
		if m.ID != "" {
			evIDs = append(evIDs, m.ID)
			delSet[m.ID] = true
			if strings.EqualFold(m.FromPK, myPKHex) {
				ownIDs = append(ownIDs, m.ID)
			}
		}
	}

	if len(evIDs) > 0 {
		if c.Storage != nil {
			c.Storage.MarkMultipleAsDeleted(evIDs)
			_ = c.Storage.DeleteMessages(evIDs)
			_ = c.Storage.SaveDeletedEvents()
		}
	}

	if len(ownIDs) > 0 {
		tags := make([][]string, 0)
		if c.ChannelID != "" {
			tags = append(tags, []string{"e", c.ChannelID, "", "root"})
		}
		for _, eid := range ownIDs {
			tags = append(tags, []string{"e", eid})
		}
		if th.Title != "" {
			tags = append(tags, []string{"subject", th.Title})
		}
		if th.PeerPK != "" {
			tags = append(tags, []string{"p", th.PeerPK})
		}
		tags = append(tags, []string{"area", c.Area})
		delEv := c.CreateEvent(5, fmt.Sprintf("Deleted thread: %s", th.Title), tags)
		go c.BroadcastEvent(delEv)
	}

	// Remove messages from AreaRawMessages and RawMessages
	if c.AreaRawMessages != nil && c.AreaRawMessages[c.Area] != nil {
		newAreaRaw := make([]*models.Message, 0, len(c.AreaRawMessages[c.Area]))
		for _, m := range c.AreaRawMessages[c.Area] {
			if !delSet[m.ID] {
				newAreaRaw = append(newAreaRaw, m)
			}
		}
		c.AreaRawMessages[c.Area] = newAreaRaw
		c.RawMessages = newAreaRaw
	} else {
		newRaw := make([]*models.Message, 0, len(c.RawMessages))
		for _, m := range c.RawMessages {
			if !delSet[m.ID] {
				newRaw = append(newRaw, m)
			}
		}
		c.RawMessages = newRaw
		if c.AreaRawMessages != nil {
			c.AreaRawMessages[c.Area] = newRaw
		}
	}

	if th.PeerPK != "" {
		cleanPeer := strings.ToLower(th.PeerPK)
		if msgs, ok := c.ChatThreads[cleanPeer]; ok {
			newChat := make([]*models.Message, 0, len(msgs))
			for _, m := range msgs {
				if !delSet[m.ID] {
					newChat = append(newChat, m)
				}
			}
			c.ChatThreads[cleanPeer] = newChat
		}
	}

	c.rebuildAreaThreadsLocked(c.Area)
	return true, fmt.Sprintf("Thread '%s' deleted", th.Title)
}

func (c *NostrClient) DeleteSubThread(th *models.MessageThread, sub *models.MessageSubThread) (bool, string) {
	if th == nil || sub == nil {
		return false, "Subtopic not found"
	}
	if !c.CanDeleteSubThread(th, sub) {
		return false, "Only the author or moderator can delete this subtopic"
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	myPKHex := strings.ToLower(fmt.Sprintf("%x", c.PubKeyBytes))
	evIDs := make([]string, 0)
	ownIDs := make([]string, 0)
	delSet := make(map[string]bool)
	for _, m := range sub.Messages {
		if m.ID != "" {
			evIDs = append(evIDs, m.ID)
			delSet[m.ID] = true
			if strings.EqualFold(m.FromPK, myPKHex) {
				ownIDs = append(ownIDs, m.ID)
			}
		}
	}

	if len(evIDs) > 0 {
		if c.Storage != nil {
			c.Storage.MarkMultipleAsDeleted(evIDs)
			_ = c.Storage.DeleteMessages(evIDs)
			_ = c.Storage.SaveDeletedEvents()
		}
	}

	if len(ownIDs) > 0 {
		tags := make([][]string, 0)
		if c.ChannelID != "" {
			tags = append(tags, []string{"e", c.ChannelID, "", "root"})
		}
		for _, eid := range ownIDs {
			tags = append(tags, []string{"e", eid})
		}
		if sub.Title != "" {
			tags = append(tags, []string{"subject", sub.Title})
		}
		if th.PeerPK != "" {
			tags = append(tags, []string{"p", th.PeerPK})
		}
		tags = append(tags, []string{"area", c.Area})
		delEv := c.CreateEvent(5, fmt.Sprintf("Deleted subtopic: %s", sub.Title), tags)
		go c.BroadcastEvent(delEv)
	}

	// Remove from AreaRawMessages and RawMessages
	if c.AreaRawMessages != nil && c.AreaRawMessages[c.Area] != nil {
		newAreaRaw := make([]*models.Message, 0, len(c.AreaRawMessages[c.Area]))
		for _, m := range c.AreaRawMessages[c.Area] {
			if !delSet[m.ID] {
				newAreaRaw = append(newAreaRaw, m)
			}
		}
		c.AreaRawMessages[c.Area] = newAreaRaw
		c.RawMessages = newAreaRaw
	} else {
		newRaw := make([]*models.Message, 0, len(c.RawMessages))
		for _, m := range c.RawMessages {
			if !delSet[m.ID] {
				newRaw = append(newRaw, m)
			}
		}
		c.RawMessages = newRaw
		if c.AreaRawMessages != nil {
			c.AreaRawMessages[c.Area] = newRaw
		}
	}

	if th.PeerPK != "" {
		cleanPeer := strings.ToLower(th.PeerPK)
		if msgs, ok := c.ChatThreads[cleanPeer]; ok {
			newChat := make([]*models.Message, 0, len(msgs))
			for _, m := range msgs {
				if !delSet[m.ID] {
					newChat = append(newChat, m)
				}
			}
			c.ChatThreads[cleanPeer] = newChat
		}
	}

	c.rebuildAreaThreadsLocked(c.Area)
	return true, fmt.Sprintf("Subtopic '%s' deleted", sub.Title)
}

func (c *NostrClient) DeleteMessage(msgID string) (bool, string) {
	if msgID == "" {
		return false, "Message not specified"
	}

	var targetMsg *models.Message
	c.mu.RLock()
	for _, m := range c.RawMessages {
		if m.ID == msgID {
			targetMsg = m
			break
		}
	}
	if targetMsg == nil {
		for _, rawList := range c.AreaRawMessages {
			for _, m := range rawList {
				if m.ID == msgID {
					targetMsg = m
					break
				}
			}
		}
	}
	if targetMsg == nil {
		for _, chatList := range c.ChatThreads {
			for _, m := range chatList {
				if m.ID == msgID {
					targetMsg = m
					break
				}
			}
			if targetMsg != nil {
				break
			}
		}
	}
	c.mu.RUnlock()

	if targetMsg == nil {
		return false, "Message not found"
	}

	if !c.CanDeleteMessage(targetMsg) {
		return false, "Only the author or moderator can delete this message"
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	myPKHex := strings.ToLower(fmt.Sprintf("%x", c.PubKeyBytes))
	isAuthor := strings.EqualFold(targetMsg.FromPK, myPKHex)

	if c.Storage != nil {
		c.Storage.MarkAsDeleted(msgID)
		_ = c.Storage.DeleteMessage(msgID)
		_ = c.Storage.SaveDeletedEvents()
	}

	if isAuthor {
		tags := [][]string{
			{"e", msgID},
			{"area", c.Area},
		}
		if c.ChannelID != "" {
			tags = append(tags, []string{"e", c.ChannelID, "", "root"})
		}
		if targetMsg.PeerPK != "" {
			tags = append(tags, []string{"p", targetMsg.PeerPK})
		}
		if targetMsg.Subj != "" {
			tags = append(tags, []string{"subject", targetMsg.Subj})
		}
		delEv := c.CreateEvent(5, "Message deleted", tags)
		go c.BroadcastEvent(delEv)
	}

	// Remove from AreaRawMessages and RawMessages
	if c.AreaRawMessages != nil {
		for aName, rawList := range c.AreaRawMessages {
			newAreaRaw := make([]*models.Message, 0, len(rawList))
			for _, m := range rawList {
				if m.ID != msgID {
					newAreaRaw = append(newAreaRaw, m)
				}
			}
			c.AreaRawMessages[aName] = newAreaRaw
		}
	}
	newRaw := make([]*models.Message, 0, len(c.RawMessages))
	for _, m := range c.RawMessages {
		if m.ID != msgID {
			newRaw = append(newRaw, m)
		}
	}
	c.RawMessages = newRaw

	// Remove from ChatThreads
	for peerPK, chatMsgs := range c.ChatThreads {
		newChat := make([]*models.Message, 0, len(chatMsgs))
		for _, m := range chatMsgs {
			if m.ID != msgID {
				newChat = append(newChat, m)
			}
		}
		c.ChatThreads[peerPK] = newChat
	}

	c.rebuildAreaThreadsLocked(c.Area)
	if c.Area != "NETMAIL" {
		c.rebuildAreaThreadsLocked("NETMAIL")
	}
	c.visibleTreeValid = false
	c.cachedVisibleItems = nil
	return true, "Message deleted"
}

// PurgeMessages permanently cleans up old echo messages older than N days.
// If days == 0, purges all messages up to the current moment (full test message cleanup).
// If days < 0, defaults to 30 days.
// If keepOwn is true, the user's own authored messages are kept safe and never deleted.
// If keepOwn is false, also broadcasts NIP-09 (Kind 5) deletion requests to relays for own purged messages.
// Netmail is always protected from mass purges.
func (c *NostrClient) PurgeMessages(area string, days int, keepOwn bool) (int, error) {
	if days < 0 {
		days = 30
	}
	olderThanSec := int64(days * 86400)
	cutoffTS := clock.Unix() - olderThanSec

	c.mu.Lock()
	defer c.mu.Unlock()

	myPKHex := ""
	if len(c.PubKeyBytes) == 32 {
		myPKHex = strings.ToLower(fmt.Sprintf("%x", c.PubKeyBytes))
	}

	// If keepOwn is false, collect own deleted event IDs to broadcast NIP-09 deletion to relays
	ownDeletedEIDs := make([]string, 0)
	if !keepOwn && myPKHex != "" {
		checkMsg := func(m *models.Message) {
			if m != nil && m.ID != "" && m.TS <= cutoffTS && strings.EqualFold(m.FromPK, myPKHex) {
				ownDeletedEIDs = append(ownDeletedEIDs, m.ID)
			}
		}
		if area != "" {
			for _, m := range c.AreaRawMessages[area] {
				checkMsg(m)
			}
		} else {
			for aName, rawList := range c.AreaRawMessages {
				if aName == "NETMAIL" {
					continue
				}
				for _, m := range rawList {
					checkMsg(m)
				}
			}
		}
	}

	deletedCount := int64(0)
	if c.Storage != nil {
		cnt, err := c.Storage.PurgeOldMessages(area, olderThanSec, keepOwn, myPKHex)
		if err != nil {
			return 0, err
		}
		deletedCount = cnt
	}

	if c.AreaRetentionWatermarks == nil {
		c.AreaRetentionWatermarks = make(map[string]int64)
	}
	if area != "" {
		canonA := storage.CanonicalAreaName(area)
		if cutoffTS > c.AreaRetentionWatermarks[canonA] {
			c.AreaRetentionWatermarks[canonA] = cutoffTS
		}
	} else {
		if cutoffTS > c.AreaRetentionWatermarks["*"] {
			c.AreaRetentionWatermarks["*"] = cutoffTS
		}
		for aName := range c.AreaRawMessages {
			if aName == "NETMAIL" {
				continue
			}
			canonA := storage.CanonicalAreaName(aName)
			if cutoffTS > c.AreaRetentionWatermarks[canonA] {
				c.AreaRetentionWatermarks[canonA] = cutoffTS
			}
		}
	}

	// Clean in-memory caches
	isDeleted := func(m *models.Message) bool {
		if m == nil {
			return true
		}
		if keepOwn && myPKHex != "" && strings.EqualFold(m.FromPK, myPKHex) {
			return false // Keep own
		}
		return m.TS <= cutoffTS || (m.TS > 1000000000000 && m.TS <= cutoffTS*1000)
	}

	inMemRemoved := 0
	if c.AreaRawMessages != nil {
		for aName, rawList := range c.AreaRawMessages {
			if area != "" && !strings.EqualFold(storage.CanonicalAreaName(aName), storage.CanonicalAreaName(area)) {
				continue
			}
			if area == "" && aName == "NETMAIL" {
				continue
			}
			newRaw := make([]*models.Message, 0, len(rawList))
			for _, m := range rawList {
				if !isDeleted(m) {
					newRaw = append(newRaw, m)
				} else if m != nil && m.ID != "" {
					inMemRemoved++
					if c.SeenEvents != nil {
						c.SeenEvents[m.ID] = true
					}
					if c.Storage != nil {
						c.Storage.AddDeletedEvent(m.ID)
						c.Storage.AddSeenEvent(m.ID)
					}
				}
			}
			c.AreaRawMessages[aName] = newRaw
		}
	}

	if (area == "" && c.Area != "NETMAIL") || (area != "" && strings.EqualFold(storage.CanonicalAreaName(c.Area), storage.CanonicalAreaName(area))) {
		newGlobalRaw := make([]*models.Message, 0, len(c.RawMessages))
		for _, m := range c.RawMessages {
			if !isDeleted(m) {
				newGlobalRaw = append(newGlobalRaw, m)
			}
		}
		c.RawMessages = newGlobalRaw
	}

	// Rebuild threads and invalidate tree caches
	if area != "" {
		c.rebuildAreaThreadsLocked(area)
		if strings.EqualFold(storage.CanonicalAreaName(area), storage.CanonicalAreaName(c.Area)) {
			c.Threads = c.AreaThreads[area]
			c.ThreadsMap = c.AreaThreadsMap[area]
		}
	} else {
		for aName := range c.AreaRawMessages {
			c.rebuildAreaThreadsLocked(aName)
		}
		c.Threads = c.AreaThreads[c.Area]
		c.ThreadsMap = c.AreaThreadsMap[c.Area]
	}
	c.InvalidateVisibleTreeLocked()
	c.MarkSnapshotDirty()

	if deletedCount == 0 && inMemRemoved > 0 {
		deletedCount = int64(inMemRemoved)
	}

	c.resubscribeRelaysLocked()

	// Broadcast NIP-09 deletion for own purged messages so public relays delete them too
	if len(ownDeletedEIDs) > 0 {
		go func(eids []string, targetArea string) {
			for i := 0; i < len(eids); i += 50 {
				end := i + 50
				if end > len(eids) {
					end = len(eids)
				}
				chunk := eids[i:end]
				tags := make([][]string, 0, len(chunk)+1)
				for _, eid := range chunk {
					tags = append(tags, []string{"e", eid})
				}
				if targetArea != "" {
					tags = append(tags, []string{"area", targetArea})
				}
				delEv := c.CreateEvent(5, "Cleanup test messages", tags)
				c.BroadcastEvent(delEv)
			}
		}(ownDeletedEIDs, area)
	}

	return int(deletedCount), nil
}

// DeleteMessageBranch deletes a message and all its replies/descendants.
func (c *NostrClient) DeleteMessageBranch(msgID string) (bool, string, int) {
	if msgID == "" {
		return false, "Message not specified", 0
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	myPKHex := strings.ToLower(fmt.Sprintf("%x", c.PubKeyBytes))

	// Find all messages across all stores
	var allMsgs []*models.Message
	seenIDs := make(map[string]bool)
	if c.AreaRawMessages != nil {
		for _, rawList := range c.AreaRawMessages {
			for _, m := range rawList {
				if !seenIDs[m.ID] {
					allMsgs = append(allMsgs, m)
					seenIDs[m.ID] = true
				}
			}
		}
	}
	for _, m := range c.RawMessages {
		if !seenIDs[m.ID] {
			allMsgs = append(allMsgs, m)
			seenIDs[m.ID] = true
		}
	}

	var rootMsg *models.Message
	for _, m := range allMsgs {
		if m.ID == msgID {
			rootMsg = m
			break
		}
	}
	if rootMsg == nil {
		for _, chatList := range c.ChatThreads {
			for _, m := range chatList {
				if m.ID == msgID {
					rootMsg = m
					break
				}
			}
			if rootMsg != nil {
				break
			}
		}
	}

	if rootMsg == nil {
		return false, "Message not found", 0
	}

	if !c.canDeleteMessageLocked(rootMsg) {
		return false, "No permission to delete this message", 0
	}

	// Find all replies / descendants
	delSet := make(map[string]bool)
	delSet[msgID] = true

	// If in NETMAIL / E2E, also match by conversation topic/subthread with peer
	if rootMsg.IsE2E && rootMsg.PeerPK != "" {
		peerPK := strings.ToLower(rootMsg.PeerPK)
		normRootSubj := models.NormalizeTopicKey(rootMsg.Subj)
		for _, m := range allMsgs {
			if m.IsE2E && strings.EqualFold(m.PeerPK, peerPK) {
				normMSubj := models.NormalizeTopicKey(m.Subj)
				if normMSubj == normRootSubj && normRootSubj != "" && normRootSubj != "topic" {
					delSet[m.ID] = true
				}
			}
		}
	}

	// Iteratively find direct & indirect descendants
	added := true
	for added {
		added = false
		for _, m := range allMsgs {
			if delSet[m.ID] {
				continue
			}
			isDesc := false
			for _, t := range m.Tags {
				if len(t) >= 2 && (t[0] == "e" || t[0] == "reply_to") && delSet[t[1]] {
					isDesc = true
					break
				}
			}
			if isDesc {
				delSet[m.ID] = true
				added = true
			}
		}
		if rootMsg.PeerPK != "" {
			peerPK := strings.ToLower(rootMsg.PeerPK)
			if chatMsgs, ok := c.ChatThreads[peerPK]; ok {
				for _, m := range chatMsgs {
					if delSet[m.ID] {
						continue
					}
					for _, t := range m.Tags {
						if len(t) >= 2 && (t[0] == "e" || t[0] == "reply_to") && delSet[t[1]] {
							delSet[m.ID] = true
							added = true
							break
						}
					}
				}
			}
		}
	}

	var delIDs []string
	var ownIDs []string
	for eid := range delSet {
		delIDs = append(delIDs, eid)
	}

	if c.Storage != nil {
		c.Storage.MarkMultipleAsDeleted(delIDs)
		_ = c.Storage.DeleteMessages(delIDs)
		_ = c.Storage.SaveDeletedEvents()
	}

	// Collect authored messages for NIP-09 relay deletion
	for _, m := range allMsgs {
		if delSet[m.ID] && strings.EqualFold(m.FromPK, myPKHex) {
			ownIDs = append(ownIDs, m.ID)
		}
	}
	if rootMsg.PeerPK != "" {
		peerPK := strings.ToLower(rootMsg.PeerPK)
		if chatMsgs, ok := c.ChatThreads[peerPK]; ok {
			for _, m := range chatMsgs {
				if delSet[m.ID] && strings.EqualFold(m.FromPK, myPKHex) {
					found := false
					for _, oid := range ownIDs {
						if oid == m.ID {
							found = true
							break
						}
					}
					if !found {
						ownIDs = append(ownIDs, m.ID)
					}
				}
			}
		}
	}

	if len(ownIDs) > 0 {
		tags := make([][]string, 0)
		for _, eid := range ownIDs {
			tags = append(tags, []string{"e", eid})
		}
		if rootMsg.PeerPK != "" {
			tags = append(tags, []string{"p", rootMsg.PeerPK})
		}
		if c.Area != "" {
			tags = append(tags, []string{"area", c.Area})
		}
		delEv := c.CreateEvent(5, fmt.Sprintf("Deleted discussion thread (%d msgs)", len(delIDs)), tags)
		go c.BroadcastEvent(delEv)
	}

	// Clean AreaRawMessages & RawMessages
	if c.AreaRawMessages != nil {
		for aName, rawList := range c.AreaRawMessages {
			newAreaRaw := make([]*models.Message, 0, len(rawList))
			for _, m := range rawList {
				if !delSet[m.ID] {
					newAreaRaw = append(newAreaRaw, m)
				}
			}
			c.AreaRawMessages[aName] = newAreaRaw
		}
	}
	newRaw := make([]*models.Message, 0, len(c.RawMessages))
	for _, m := range c.RawMessages {
		if !delSet[m.ID] {
			newRaw = append(newRaw, m)
		}
	}
	c.RawMessages = newRaw

	// Clean ChatThreads
	for peerPK, chatMsgs := range c.ChatThreads {
		newChat := make([]*models.Message, 0, len(chatMsgs))
		for _, m := range chatMsgs {
			if !delSet[m.ID] {
				newChat = append(newChat, m)
			}
		}
		c.ChatThreads[peerPK] = newChat
	}

	c.rebuildAreaThreadsLocked(c.Area)
	if c.Area != "NETMAIL" {
		c.rebuildAreaThreadsLocked("NETMAIL")
	}
	c.visibleTreeValid = false
	c.cachedVisibleItems = nil
	return true, fmt.Sprintf("Message thread deleted (%d msgs)", len(delIDs)), len(delIDs)
}

// DeleteChatHistory clears all direct messages with a peer.
func (c *NostrClient) DeleteChatHistory(peerPK string) (bool, string, int) {
	if peerPK == "" {
		return false, "Contact not specified", 0
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	cleanPK := strings.ToLower(peerPK)
	resolvedPK := strings.ToLower(c.resolveTargetPubkeyLocked(cleanPK))
	if resolvedPK != "" {
		cleanPK = resolvedPK
	}

	myPKHex := strings.ToLower(fmt.Sprintf("%x", c.PubKeyBytes))
	delSet := make(map[string]bool)
	var ownIDs []string

	// Find in ChatThreads
	if chatMsgs, ok := c.ChatThreads[cleanPK]; ok {
		for _, m := range chatMsgs {
			if m != nil && m.ID != "" {
				delSet[m.ID] = true
				if strings.EqualFold(m.FromPK, myPKHex) {
					ownIDs = append(ownIDs, m.ID)
				}
			}
		}
	}

	// Find in AreaRawMessages["NETMAIL"]
	if c.AreaRawMessages != nil && c.AreaRawMessages["NETMAIL"] != nil {
		for _, m := range c.AreaRawMessages["NETMAIL"] {
			if m != nil && m.ID != "" {
				if strings.EqualFold(m.PeerPK, cleanPK) || strings.EqualFold(m.FromPK, cleanPK) || strings.EqualFold(m.To, cleanPK) {
					delSet[m.ID] = true
					if strings.EqualFold(m.FromPK, myPKHex) {
						found := false
						for _, oid := range ownIDs {
							if oid == m.ID {
								found = true
								break
							}
						}
						if !found {
							ownIDs = append(ownIDs, m.ID)
						}
					}
				}
			}
		}
	}

	if c.Storage != nil {
		_ = c.Storage.DeleteChatMessages(cleanPK)
		_ = c.Storage.DeleteRatchetSession(cleanPK)
	}
	if c.RatchetMgr != nil {
		c.RatchetMgr.DeleteSession(cleanPK)
	}
	delete(c.ChatThreads, cleanPK)
	delete(c.ChatThreads, strings.ToLower(peerPK))
	delete(c.ChatThreads, peerPK)
	for k := range c.ChatThreads {
		if strings.EqualFold(k, cleanPK) || strings.EqualFold(k, peerPK) {
			delete(c.ChatThreads, k)
		}
	}

	if len(delSet) == 0 {
		c.rebuildAreaThreadsLocked(c.Area)
		return true, "Chat history cleared", 0
	}

	var delIDs []string
	for eid := range delSet {
		delIDs = append(delIDs, eid)
	}

	if c.Storage != nil {
		c.Storage.MarkMultipleAsDeleted(delIDs)
		_ = c.Storage.DeleteMessages(delIDs)
		_ = c.Storage.SaveDeletedEvents()
	}

	if len(ownIDs) > 0 {
		tags := make([][]string, 0)
		for _, eid := range ownIDs {
			tags = append(tags, []string{"e", eid})
		}
		tags = append(tags, []string{"p", cleanPK})
		tags = append(tags, []string{"area", "NETMAIL"})
		delEv := c.CreateEvent(5, fmt.Sprintf("Cleared chat with contact (%d msgs)", len(delIDs)), tags)
		go c.BroadcastEvent(delEv)
	}

	// Clean AreaRawMessages["NETMAIL"]
	if c.AreaRawMessages != nil && c.AreaRawMessages["NETMAIL"] != nil {
		newNetmail := make([]*models.Message, 0, len(c.AreaRawMessages["NETMAIL"]))
		for _, m := range c.AreaRawMessages["NETMAIL"] {
			if !delSet[m.ID] {
				newNetmail = append(newNetmail, m)
			}
		}
		c.AreaRawMessages["NETMAIL"] = newNetmail
		if c.Area == "NETMAIL" {
			c.RawMessages = newNetmail
		}
	}

	c.rebuildAreaThreadsLocked(c.Area)
	return true, fmt.Sprintf("All chat history with contact deleted (%d msgs)", len(delIDs)), len(delIDs)
}

// ClearAllChatHistory clears all direct/e2e messages across all chats.
func (c *NostrClient) ClearAllChatHistory() (bool, string, int) {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.ChatThreads = make(map[string][]*models.Message)
	if c.AreaRawMessages != nil {
		delete(c.AreaRawMessages, "NETMAIL")
	}
	if c.Area == "NETMAIL" {
		c.RawMessages = nil
	}

	if c.Storage != nil {
		_ = c.Storage.ClearAllChatHistory()
	}
	c.rebuildAreaThreadsLocked(c.Area)
	return true, "All chat history cleared", 0
}

func (c *NostrClient) handleRemoteDeletion(authorPK string, delEIDs []string) {
	c.mu.Lock()
	defer c.mu.Unlock()

	authorPK = strings.ToLower(authorPK)
	myPKHex := strings.ToLower(fmt.Sprintf("%x", c.PubKeyBytes))
	delSet := make(map[string]bool)

	for _, eid := range delEIDs {
		for _, rawList := range c.AreaRawMessages {
			for _, m := range rawList {
				if m.ID == eid {
					areaMod := c.isPKAreaModeratorLocked(authorPK, m.To) || c.isAreaModeratorLocked(m.To)
					if strings.EqualFold(m.FromPK, authorPK) || strings.EqualFold(authorPK, myPKHex) || areaMod {
						delSet[eid] = true
						if c.Storage != nil {
							c.Storage.MarkAsDeleted(eid)
						}
					}
				}
			}
		}
		for _, m := range c.RawMessages {
			if m.ID == eid {
				areaMod := c.isPKAreaModeratorLocked(authorPK, m.To) || c.isAreaModeratorLocked(m.To)
				if strings.EqualFold(m.FromPK, authorPK) || strings.EqualFold(authorPK, myPKHex) || areaMod {
					delSet[eid] = true
					if c.Storage != nil {
						c.Storage.MarkAsDeleted(eid)
					}
				}
			}
		}
	}

	if len(delSet) == 0 {
		return
	}

	if c.Storage != nil {
		_ = c.Storage.SaveDeletedEvents()
	}

	// Clean up AreaRawMessages
	for area, rawList := range c.AreaRawMessages {
		newRaw := make([]*models.Message, 0, len(rawList))
		for _, m := range rawList {
			if !delSet[m.ID] {
				newRaw = append(newRaw, m)
			}
		}
		c.AreaRawMessages[area] = newRaw
		if area == c.Area {
			c.RawMessages = newRaw
		}
	}

	// Clean up RawMessages
	newRaw := make([]*models.Message, 0, len(c.RawMessages))
	for _, m := range c.RawMessages {
		if !delSet[m.ID] {
			newRaw = append(newRaw, m)
		}
	}
	c.RawMessages = newRaw

	c.rebuildAreaThreadsLocked(c.Area)
}

func (c *NostrClient) GetAreaMessages(area string) []*models.Message {
	if c == nil {
		return nil
	}
	c.mu.RLock()
	defer c.mu.RUnlock()

	areaUpper := strings.ToUpper(strings.TrimSpace(area))
	if areaUpper == "" || areaUpper == strings.ToUpper(c.Area) {
		res := make([]*models.Message, len(c.RawMessages))
		copy(res, c.RawMessages)
		return res
	}
	if list, ok := c.AreaRawMessages[areaUpper]; ok {
		res := make([]*models.Message, len(list))
		copy(res, list)
		return res
	}
	return nil
}

func (c *NostrClient) GetThreadMessages(key string) []*models.Message {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if key == "" {
		return nil
	}
	th, ok := c.ThreadsMap[key]
	if ok && th != nil {
		return th.GetMessages()
	}
	for _, tMap := range c.AreaThreadsMap {
		if tMap != nil {
			if t, found := tMap[key]; found && t != nil {
				return t.GetMessages()
			}
		}
	}
	for _, t := range c.Threads {
		if t != nil {
			if t.Key == key {
				return t.GetMessages()
			}
			if sub, exists := t.SubThreads[key]; exists && sub != nil {
				return t.GetMessages()
			}
			for _, m := range t.Messages {
				if m != nil && m.ID == key {
					return t.GetMessages()
				}
			}
		}
	}
	for _, tMap := range c.AreaThreadsMap {
		if tMap != nil {
			for _, t := range tMap {
				if t != nil {
					if sub, exists := t.SubThreads[key]; exists && sub != nil {
						return t.GetMessages()
					}
					for _, m := range t.Messages {
						if m != nil && m.ID == key {
							return t.GetMessages()
						}
					}
				}
			}
		}
	}
	return nil
}

func (c *NostrClient) FindMessageByID(msgID string) *models.Message {
	if c == nil || msgID == "" {
		return nil
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.findMessageByIDLocked(msgID)
}

func (c *NostrClient) ToggleThreadFold(key string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()

	// 1. Check current area
	if c.ThreadsMap != nil {
		if th, ok := c.ThreadsMap[key]; ok && th != nil {
			th.IsFolded = !th.IsFolded
			c.InvalidateVisibleTreeLocked()
			return true
		}
	}
	for _, th := range c.Threads {
		if th != nil {
			if th.Key == key || th.HasMessage(key) {
				th.IsFolded = !th.IsFolded
				c.InvalidateVisibleTreeLocked()
				return true
			}
			if sub, ok := th.SubThreads[key]; ok && sub != nil {
				sub.IsFolded = !sub.IsFolded
				c.InvalidateVisibleTreeLocked()
				return true
			}
			for _, sub := range th.SubThreads {
				if sub != nil && sub.HasMessage(key) {
					sub.IsFolded = !sub.IsFolded
					c.InvalidateVisibleTreeLocked()
					return true
				}
			}
		}
	}

	// 2. Check all area maps
	for _, aMap := range c.AreaThreadsMap {
		if aMap != nil {
			if th, ok := aMap[key]; ok && th != nil {
				th.IsFolded = !th.IsFolded
				c.InvalidateVisibleTreeLocked()
				return true
			}
		}
	}
	for _, aThs := range c.AreaThreads {
		for _, th := range aThs {
			if th != nil {
				if th.Key == key || th.HasMessage(key) {
					th.IsFolded = !th.IsFolded
					c.InvalidateVisibleTreeLocked()
					return true
				}
				if sub, ok := th.SubThreads[key]; ok && sub != nil {
					sub.IsFolded = !sub.IsFolded
					c.InvalidateVisibleTreeLocked()
					return true
				}
				for _, sub := range th.SubThreads {
					if sub != nil && sub.HasMessage(key) {
						sub.IsFolded = !sub.IsFolded
						c.InvalidateVisibleTreeLocked()
						return true
					}
				}
			}
		}
	}
	return false
}

func (c *NostrClient) SetThreadFold(key string, folded bool) bool {
	c.mu.Lock()
	defer c.mu.Unlock()

	// 1. Check current area
	if c.ThreadsMap != nil {
		if th, ok := c.ThreadsMap[key]; ok && th != nil {
			th.IsFolded = folded
			c.InvalidateVisibleTreeLocked()
			return true
		}
	}
	for _, th := range c.Threads {
		if th != nil {
			if th.Key == key || th.HasMessage(key) {
				th.IsFolded = folded
				c.InvalidateVisibleTreeLocked()
				return true
			}
			if sub, ok := th.SubThreads[key]; ok && sub != nil {
				sub.IsFolded = folded
				c.InvalidateVisibleTreeLocked()
				return true
			}
			for _, sub := range th.SubThreads {
				if sub != nil && sub.HasMessage(key) {
					sub.IsFolded = folded
					c.InvalidateVisibleTreeLocked()
					return true
				}
			}
		}
	}

	// 2. Check all area maps
	for _, aMap := range c.AreaThreadsMap {
		if aMap != nil {
			if th, ok := aMap[key]; ok && th != nil {
				th.IsFolded = folded
				c.InvalidateVisibleTreeLocked()
				return true
			}
		}
	}
	for _, aThs := range c.AreaThreads {
		for _, th := range aThs {
			if th != nil {
				if th.Key == key || th.HasMessage(key) {
					th.IsFolded = folded
					c.InvalidateVisibleTreeLocked()
					return true
				}
				if sub, ok := th.SubThreads[key]; ok && sub != nil {
					sub.IsFolded = folded
					c.InvalidateVisibleTreeLocked()
					return true
				}
				for _, sub := range th.SubThreads {
					if sub != nil && sub.HasMessage(key) {
						sub.IsFolded = folded
						c.InvalidateVisibleTreeLocked()
						return true
					}
				}
			}
		}
	}
	return false
}
