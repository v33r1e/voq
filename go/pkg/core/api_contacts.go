package core

import (
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"nostr_bbs/pkg/crypto"
	"nostr_bbs/pkg/logger"
	"nostr_bbs/pkg/onboarding"
	"nostr_bbs/pkg/storage"
)

// GetContacts returns the list of contacts with presence status.
func (e *Engine) GetContacts() []ContactItem {
	e.mu.RLock()
	c := e.client
	e.mu.RUnlock()

	if c == nil || c.Storage == nil {
		return []ContactItem{}
	}

	dmLastMsg := make(map[string]string)
	dmLastTS := make(map[string]int64)
	dmUnread := make(map[string]int)
	if dbDialogs, err := c.Storage.LoadRecentChatDialogs(); err == nil {
		for _, d := range dbDialogs {
			if d == nil || d.PeerPK == "" {
				continue
			}
			k := strings.ToLower(d.PeerPK)
			dmLastMsg[k] = cleanP2PBody(d.LastMessage)
			dmLastTS[k] = d.LastTS
			dmUnread[k] = d.UnreadCount
		}
	}
	for _, summary := range c.GetChatThreadsSnapshot() {
		if summary.LatestMsg == nil || summary.PeerPK == "" {
			continue
		}
		k := strings.ToLower(summary.PeerPK)
		if summary.LatestMsg.TS >= dmLastTS[k] {
			dmLastTS[k] = summary.LatestMsg.TS
			dmLastMsg[k] = cleanP2PBody(summary.LatestMsg.Body)
		}
		if summary.UnreadCount > dmUnread[k] {
			dmUnread[k] = summary.UnreadCount
		}
	}

	now := time.Now()
	nowY, nowM, nowD := now.Date()
	peers := c.GetContactsList()
	var list []ContactItem
	for _, p := range peers {
		pNick := strings.ToLower(strings.TrimSpace(p.Nick))
		pPK := strings.ToLower(strings.TrimSpace(p.PubKey))
		if p.PubKey == "" || pNick == "anonymous" || pNick == "anon" || pPK == "9212842070fcd2d2e12c4fdd648b0f968ea6c892c15d3857737a68ab03a9f1d1" {
			continue
		}
		status, label, _ := c.GetPeerPresence(p.PubKey)
		nick := p.Nick
		if nick == "" || nick == p.PubKey || len(nick) == 64 || strings.HasPrefix(nick, "npub1") {
			if r := c.ResolveNick(p.PubKey); r != "" && r != p.PubKey && len(r) != 64 && !strings.HasPrefix(r, "npub1") {
				nick = r
			}
		}
		if strings.EqualFold(nick, "anonymous") || strings.EqualFold(nick, "anon") {
			continue
		}
		lastMsg := strings.Join(strings.Fields(dmLastMsg[pPK]), " ")
		if runes := []rune(lastMsg); len(runes) > 72 {
			lastMsg = string(runes[:71]) + "…"
		}
		lastTS := dmLastTS[pPK]
		lastTime := ""
		if lastTS > 0 {
			mt := time.Unix(lastTS, 0)
			my, mm, md := mt.Date()
			if my == nowY && mm == nowM && md == nowD {
				lastTime = mt.Format("15:04")
			} else if my == nowY {
				lastTime = mt.Format("02.01 15:04")
			} else {
				lastTime = mt.Format("02.01.06")
			}
		}
		list = append(list, ContactItem{
			Nick:        nick,
			PubKey:      p.PubKey,
			Npub:        c.GetNpubForPK(p.PubKey),
			Status:      status,
			Label:       label,
			LastMessage: lastMsg,
			LastTS:      lastTS,
			LastTime:    lastTime,
			UnreadCount: dmUnread[pPK],
		})
	}

	// Disambiguate duplicate nicknames in UI contact list so each duplicate shows pubkey prefix
	nickCounts := make(map[string]int)
	for _, it := range list {
		base := it.Nick
		if idx := strings.Index(base, " ("); idx != -1 {
			base = base[:idx]
		}
		nickCounts[strings.ToLower(base)]++
	}
	for i := range list {
		base := list[i].Nick
		if idx := strings.Index(base, " ("); idx != -1 {
			base = base[:idx]
		}
		if nickCounts[strings.ToLower(base)] > 1 && !strings.Contains(list[i].Nick, "(") {
			if len(list[i].PubKey) >= 6 {
				list[i].Nick = fmt.Sprintf("%s (%s)", base, list[i].PubKey[:6])
			}
		}
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].Status == "ONLINE" && list[j].Status != "ONLINE" {
			return true
		}
		if list[j].Status == "ONLINE" && list[i].Status != "ONLINE" {
			return false
		}
		return strings.ToLower(list[i].Nick) < strings.ToLower(list[j].Nick)
	})

	return list
}

// GetContactsJSON returns contacts in JSON format.
func (e *Engine) GetContactsJSON() string {
	list := e.GetContacts()
	data, err := json.Marshal(list)
	if err != nil {
		return "[]"
	}
	return string(data)
}

// IsContactOrHasChat returns true if peerPK belongs to an explicit contact or has direct chat/Netmail history.
func (e *Engine) IsContactOrHasChat(peerPK string) bool {
	e.mu.RLock()
	c := e.client
	e.mu.RUnlock()
	if c == nil || c.Storage == nil {
		return false
	}
	return c.Storage.IsContactOrHasChat(peerPK)
}

// AddContact adds or updates a contact in the profile storage.
func (e *Engine) AddContact(nick, addr string) (bool, string) {
	e.mu.Lock()
	defer e.mu.Unlock()

	if e.client == nil || e.client.Storage == nil {
		return false, "client not initialized"
	}

	ok, msg := e.client.Storage.AddContact(nick, addr, "contact")
	if ok {
		e.client.MarkSnapshotDirty()
	}
	return ok, msg
}

// DeleteContact removes a contact and all associated chat messages by pubkey or nickname.
func (e *Engine) DeleteContact(target string) (bool, string) {
	e.mu.Lock()
	defer e.mu.Unlock()

	if e.client == nil || e.client.Storage == nil {
		return false, "client not initialized"
	}

	cleanTarget := strings.TrimSpace(target)
	if cleanTarget == "" {
		return false, "Contact not specified"
	}

	// 1. Delete peer from storage/peers table & SQLite messages (try pubkey and nickname matching)
	_, _ = e.client.Storage.DeletePeerByPubKey(cleanTarget)
	ok, msg := e.client.Storage.DeleteContact(cleanTarget)

	// 2. Also clear in-memory chat thread, ratchet session, and broadcast NIP-09 deletion
	if e.client != nil {
		_, _, _ = e.client.DeleteChatHistory(cleanTarget)
		e.client.MarkSnapshotDirty()
	}

	return ok, msg
}

// CleanupContactsWithoutChat deletes all contacts from storage and SQLite peers table
// with whom there has been no direct correspondence (chat / E2E / Netmail messages).
// Returns the number of deleted contacts.
func (e *Engine) CleanupContactsWithoutChat() int {
	e.mu.Lock()
	defer e.mu.Unlock()

	if e.client == nil || e.client.Storage == nil {
		return 0
	}

	count := e.client.CleanupContactsWithoutChat()
	if count > 0 {
		e.client.MarkSnapshotDirty()
	}
	return count
}


// CheckNicknameCollisionJSON checks if a nickname is already used locally or discovered on the mesh.
func (e *Engine) CheckNicknameCollisionJSON(nickname string) string {
	nick := strings.TrimSpace(nickname)
	if nick == "" {
		return `{"is_collision":false}`
	}
	cleanNick := strings.ToLower(nick)

	// 1. Check local accounts on device
	accs, _ := storage.ListLocalAccounts()
	for _, acc := range accs {
		if strings.EqualFold(acc.Nickname, nick) || strings.EqualFold(acc.ProfileName, nick) {
			resp, _ := json.Marshal(map[string]interface{}{
				"is_collision": true,
				"owner":        acc.Nickname,
				"npub":         acc.Npub,
				"source":       "Local profile on device",
			})
			return string(resp)
		}
	}

	// 2. Check discovered network users in cache
	e.mu.RLock()
	users := make(map[string]onboarding.DiscoveredUser, len(e.cachedUsers))
	for k, v := range e.cachedUsers {
		users[k] = v
	}
	c := e.client
	e.mu.RUnlock()

	if isColl, user := onboarding.CheckNicknameCollision(nick, users); isColl && user != nil {
		resp, _ := json.Marshal(map[string]interface{}{
			"is_collision": true,
			"owner":        user.Nick,
			"npub":         user.Npub,
			"source":       user.Source,
		})
		return string(resp)
	}

	// 3. Check active client discovered BBS users and peers
	if c != nil {
		for _, p := range c.GetDiscoveredBBSUsers() {
			if strings.EqualFold(p.Nick, nick) || strings.EqualFold(strings.ToLower(p.Nick), cleanNick) {
				pubBytes, _ := hex.DecodeString(p.PubKey)
				npub := p.PubKey
				if len(pubBytes) == 32 {
					npub = crypto.GetNpub(pubBytes)
				}
				resp, _ := json.Marshal(map[string]interface{}{
					"is_collision": true,
					"owner":        p.Nick,
					"npub":         npub,
					"source":       p.Source,
				})
				return string(resp)
			}
		}
		if c.Storage != nil {
			for _, p := range c.Storage.GetPeersList() {
				if strings.EqualFold(p.Nick, nick) {
					resp, _ := json.Marshal(map[string]interface{}{
						"is_collision": true,
						"owner":        p.Nick,
						"npub":         p.PubKey,
						"source":       "Nostr BBS network",
					})
					return string(resp)
				}
			}
		}
	}

	return `{"is_collision":false}`
}

// GetDiscoveredUsersJSON returns list of all known users discovered on the network.
func (e *Engine) GetDiscoveredUsersJSON() string {
	e.mu.RLock()
	c := e.client
	cached := make(map[string]onboarding.DiscoveredUser)
	for k, v := range e.cachedUsers {
		cached[k] = v
	}
	e.mu.RUnlock()

	// Merge local accounts on device
	accs, _ := storage.ListLocalAccounts()
	for _, acc := range accs {
		cleanNick := strings.ToLower(acc.Nickname)
		if _, exists := cached[cleanNick]; !exists && cleanNick != "" && cleanNick != "default" {
			cached[cleanNick] = onboarding.DiscoveredUser{
				Nick:   acc.Nickname,
				PubKey: acc.PubKey,
				Npub:   acc.Npub,
				Source: "Local profile",
			}
		}
	}

	// Merge discovered users from active client
	if c != nil {
		for _, p := range c.GetDiscoveredBBSUsers() {
			if p.Nick != "" {
				cleanNick := strings.ToLower(p.Nick)
				if _, exists := cached[cleanNick]; !exists {
					pubBytes, _ := hex.DecodeString(p.PubKey)
					npub := p.PubKey
					if len(pubBytes) == 32 {
						npub = crypto.GetNpub(pubBytes)
					}
					cached[cleanNick] = onboarding.DiscoveredUser{
						Nick:   p.Nick,
						PubKey: p.PubKey,
						Npub:   npub,
						Source: p.Source,
					}
				}
			}
		}
	}

	type UserItem struct {
		Nick   string `json:"nickname"`
		PubKey string `json:"pubkey"`
		Npub   string `json:"npub"`
		Source string `json:"source"`
	}

	var list []UserItem
	for _, u := range cached {
		uNick := strings.ToLower(strings.TrimSpace(u.Nick))
		uPK := strings.ToLower(strings.TrimSpace(u.PubKey))
		if uNick == "anonymous" || uNick == "anon" || uPK == "9212842070fcd2d2e12c4fdd648b0f968ea6c892c15d3857737a68ab03a9f1d1" {
			continue
		}
		list = append(list, UserItem{
			Nick:   u.Nick,
			PubKey: u.PubKey,
			Npub:   u.Npub,
			Source: u.Source,
		})
	}

	sort.Slice(list, func(i, j int) bool {
		return strings.ToLower(list[i].Nick) < strings.ToLower(list[j].Nick)
	})

	data, err := json.Marshal(list)
	if err != nil {
		return "[]"
	}
	return string(data)
}

// ScanNetworkUsers starts harvesting discovered users from network and storage.
func (e *Engine) ScanNetworkUsers() {
	e.mu.Lock()
	if e.isScanning {
		e.mu.Unlock()
		return
	}
	e.isScanning = true
	e.mu.Unlock()

	defer func() {
		e.mu.Lock()
		e.isScanning = false
		e.mu.Unlock()
	}()

	e.mu.RLock()
	c := e.client
	e.mu.RUnlock()

	if c != nil {
		disc := c.GetDiscoveredBBSUsers()
		e.mu.Lock()
		if e.cachedUsers == nil {
			e.cachedUsers = make(map[string]onboarding.DiscoveredUser)
		}
		for _, p := range disc {
			if p.Nick != "" {
				cleanNick := strings.ToLower(p.Nick)
				cleanPK := strings.ToLower(p.PubKey)
				if cleanNick == "anonymous" || cleanNick == "anon" || cleanPK == "9212842070fcd2d2e12c4fdd648b0f968ea6c892c15d3857737a68ab03a9f1d1" {
					continue
				}
				e.cachedUsers[cleanNick] = onboarding.DiscoveredUser{
					Nick:      p.Nick,
					PubKey:    p.PubKey,
					Npub:      p.PubKey,
					Source:    p.Source,
					UpdatedAt: time.Now().Unix(),
				}
			}
		}
		if c.Storage != nil {
			for _, p := range c.Storage.GetPeersList() {
				if p.Nick != "" {
					cleanNick := strings.ToLower(p.Nick)
					cleanPK := strings.ToLower(p.PubKey)
					if cleanNick == "anonymous" || cleanNick == "anon" || cleanPK == "9212842070fcd2d2e12c4fdd648b0f968ea6c892c15d3857737a68ab03a9f1d1" {
						continue
					}
					e.cachedUsers[cleanNick] = onboarding.DiscoveredUser{
						Nick:      p.Nick,
						PubKey:    p.PubKey,
						Npub:      p.PubKey,
						Source:    "Address book",
						UpdatedAt: time.Now().Unix(),
					}
				}
			}
		}
		total := len(e.cachedUsers)
		e.mu.Unlock()
		logger.Log("CORE", "Discovered BBS users updated: %d users", total)
		return
	}

	localUsers := onboarding.ScanLocalBBSUsers()
	e.mu.Lock()
	if e.cachedUsers == nil {
		e.cachedUsers = make(map[string]onboarding.DiscoveredUser)
	}
	for _, u := range localUsers {
		if u.Nick != "" {
			cleanNick := strings.ToLower(u.Nick)
			cleanPK := strings.ToLower(u.PubKey)
			if cleanNick == "anonymous" || cleanNick == "anon" || cleanPK == "9212842070fcd2d2e12c4fdd648b0f968ea6c892c15d3857737a68ab03a9f1d1" {
				continue
			}
			e.cachedUsers[cleanNick] = u
		}
	}
	total := len(e.cachedUsers)
	e.mu.Unlock()
	logger.Log("CORE", "Local BBS users loaded into cache: %d users", total)

	// In background, harvest active BBS participants from relays
	go func() {
		relayUsers := onboarding.ScanExistingBBSUsers(false, 2*time.Second)
		if len(relayUsers) > 0 {
			e.mu.Lock()
			for _, u := range relayUsers {
				if u.Nick != "" {
					clean := strings.ToLower(u.Nick)
					if _, exists := e.cachedUsers[clean]; !exists {
						e.cachedUsers[clean] = u
					}
				}
			}
			newTotal := len(e.cachedUsers)
			e.mu.Unlock()
			logger.Log("CORE", "Discovered BBS users after relay scan: %d users", newTotal)
		}
	}()
}

// ProbePeerCapabilities sends an active Kind 20004 probe to discover peer audio routing.
func (e *Engine) ProbePeerCapabilities(nick string) {
	e.mu.RLock()
	c := e.client
	e.mu.RUnlock()
	if c != nil {
		c.ProbePeerCapabilities(nick)
	}
}

// GetCallCompatibilityMatrixJSON returns matrix of available VoIP routing modes.
func (e *Engine) GetCallCompatibilityMatrixJSON(nick string) string {
	e.mu.RLock()
	c := e.client
	e.mu.RUnlock()
	if c != nil {
		return c.GetCallCompatibilityMatrixJSON(nick)
	}
	return "{}"
}
