package client

import (
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"nostr_bbs/pkg/crypto"
	"nostr_bbs/pkg/models"
)

func (c *NostrClient) ResolveNick(pk string) string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.resolveNickLocked(pk)
}

func isSnippetOrHex(nick, pk string) bool {
	nick = strings.TrimSpace(nick)
	if nick == "" {
		return true
	}
	if strings.EqualFold(nick, pk) {
		return true
	}
	if len(pk) >= 8 && strings.EqualFold(nick, pk[:8]) {
		return true
	}
	if len(nick) == 64 {
		if _, err := hex.DecodeString(nick); err == nil {
			return true
		}
	}
	if len(nick) == 8 {
		if _, err := hex.DecodeString(nick); err == nil {
			return true
		}
	}
	if strings.HasPrefix(nick, "npub1") {
		return true
	}
	return false
}

func cleanBaseNick(nick string) string {
	nick = strings.TrimSpace(nick)
	if idx := strings.Index(nick, " ("); idx != -1 && strings.HasSuffix(nick, ")") {
		return strings.TrimSpace(nick[:idx])
	}
	return nick
}

func (c *NostrClient) resolveNickLocked(pk string) string {
	if pk == "" {
		return ""
	}
	cleanPK := strings.ToLower(strings.TrimSpace(pk))

	myPK := fmt.Sprintf("%x", c.PubKeyBytes)
	if strings.EqualFold(cleanPK, myPK) && c.Nickname != "" {
		return c.Nickname
	}

	if c.Storage != nil {
		if nick := c.Storage.ResolveNick(cleanPK); nick != "" && !isSnippetOrHex(nick, cleanPK) {
			return nick
		}
		for _, p := range c.Storage.GetPeersList() {
			if strings.EqualFold(p.PubKey, cleanPK) && p.Nick != "" && !isSnippetOrHex(p.Nick, cleanPK) {
				return p.Nick
			}
		}
	}

	if c.AuthorNicks != nil {
		if nick, ok := c.AuthorNicks[cleanPK]; ok && nick != "" && !isSnippetOrHex(nick, cleanPK) {
			return nick
		}
	}

	if c.DiscoveredBBSUsers != nil {
		if u, ok := c.DiscoveredBBSUsers[cleanPK]; ok && u.Nick != "" && !isSnippetOrHex(u.Nick, cleanPK) {
			return u.Nick
		}
		for _, u := range c.DiscoveredBBSUsers {
			if strings.EqualFold(u.PubKey, cleanPK) && u.Nick != "" && !isSnippetOrHex(u.Nick, cleanPK) {
				return u.Nick
			}
		}
	}

	if len(pk) >= 8 {
		return pk[:8]
	}
	return pk
}

// FormatDisplayNick returns candidateNick disambiguated with pubkey prefix if candidateNick collides with another user or contact.
func (c *NostrClient) FormatDisplayNick(candidateNick, pk string) string {
	if c == nil {
		return candidateNick
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.formatDisplayNickLocked(candidateNick, pk)
}

func (c *NostrClient) formatDisplayNickLocked(candidateNick, pk string) string {
	cleanPK := strings.ToLower(strings.TrimSpace(pk))
	if cleanPK == "" {
		return candidateNick
	}

	// 1. If Storage has an explicit resolved contact name, prefer it
	if c.Storage != nil {
		if resolved := c.Storage.ResolveNick(cleanPK); resolved != "" && !isSnippetOrHex(resolved, cleanPK) {
			return resolved
		}
	}

	candidateNick = strings.TrimSpace(candidateNick)
	if candidateNick == "" || isSnippetOrHex(candidateNick, cleanPK) {
		if r := c.resolveNickLocked(cleanPK); r != "" && !isSnippetOrHex(r, cleanPK) {
			return r
		}
		if len(cleanPK) >= 8 {
			return cleanPK[:8]
		}
		return cleanPK
	}

	cleanBase := cleanBaseNick(candidateNick)
	lowerCleanBase := strings.ToLower(cleanBase)

	// 2. Check collision with local user nickname
	myPK := strings.ToLower(fmt.Sprintf("%x", c.PubKeyBytes))
	hasCollision := false
	if !strings.EqualFold(cleanPK, myPK) && strings.ToLower(cleanBaseNick(c.Nickname)) == lowerCleanBase {
		hasCollision = true
	}

	// 3. Check collision in Storage
	if !hasCollision && c.Storage != nil {
		if fmtNick := c.Storage.FormatDisplayNick(candidateNick, cleanPK); fmtNick != candidateNick {
			return fmtNick
		}
	}

	// 4. Check collision in DiscoveredBBSUsers
	if !hasCollision && c.DiscoveredBBSUsers != nil {
		for uPK, u := range c.DiscoveredBBSUsers {
			if !strings.EqualFold(uPK, cleanPK) && !strings.EqualFold(u.PubKey, cleanPK) {
				if strings.ToLower(cleanBaseNick(u.Nick)) == lowerCleanBase {
					hasCollision = true
					break
				}
			}
		}
	}

	if hasCollision && len(cleanPK) >= 6 {
		return fmt.Sprintf("%s (%s)", cleanBase, cleanPK[:6])
	}
	return candidateNick
}

func (c *NostrClient) GetNpubForPK(pk string) string {
	if pk == "" {
		return ""
	}
	if strings.HasPrefix(pk, "npub1") {
		return pk
	}
	if b, err := hex.DecodeString(pk); err == nil && len(b) == 32 {
		return crypto.GetNpub(b)
	}
	return pk
}


func (c *NostrClient) startPresenceHeartbeat() {
	time.Sleep(3 * time.Second)
	if c == nil || !c.IsRunning() {
		return
	}
	c.sendPresencePing()

	timer := time.NewTimer(180 * time.Second)
	defer timer.Stop()

	for c.waitIntervalOrLowPower(timer, 180*time.Second) {
		c.mu.RLock()
		stealth := c.PrivacyStealthMode
		lowPower := c.isLowPowerMode
		c.mu.RUnlock()
		if !stealth && !lowPower && c.IsRunning() {
			c.sendPresencePing()
		}
	}
}

func (c *NostrClient) sendPresencePing() {
	if c == nil || !c.Running || !c.HasPrivKey() || c.GetConnectedRelaysCount() == 0 {
		return
	}
	if !c.metaPublished.Swap(true) {
		c.sendProfileMetadata()
	}
	isTor := c.IsTorActive()
	torVal := "0"
	udpVal := "1"
	if isTor {
		torVal = "1"
		udpVal = "0"
	}
	tags := [][]string{
		{"t", fmt.Sprintf("%s_presence", c.NetworkKey)},
		{"t", "presence"},
		{"nick", c.Nickname},
		{"client", "nostr_golded"},
		{"tor", torVal},
		{"udp", udpVal},
		{"caps", "v1"},
	}
	ev := c.CreateEvent(20002, "online", tags)
	if ev != nil {
		c.BroadcastEvent(ev)
	}
}

func (c *NostrClient) sendProfileMetadata() {
	if c == nil || !c.HasPrivKey() || c.GetConnectedRelaysCount() == 0 {
		return
	}
	pubHex := hex.EncodeToString(c.PubKeyBytes)
	metaContent, _ := json.Marshal(map[string]interface{}{
		"name":         c.Nickname,
		"display_name": c.Nickname,
		"about":        "Nostr BBS / GoldED Client User",
	})
	ev0 := c.CreateEvent(0, string(metaContent), [][]string{
		{"p", pubHex},
		{"nick", c.Nickname},
		{"t", c.NetworkKey},
	})
	if ev0 != nil {
		c.BroadcastEvent(ev0)
	}
}


func (c *NostrClient) TouchPeerActivityAt(pubkey string, eventTime time.Time) {
	if pubkey == "" || eventTime.IsZero() {
		return
	}
	now := time.Now()
	// Disallow timestamps far in the future
	if eventTime.After(now.Add(1 * time.Minute)) {
		eventTime = now
	}

	cleanPK := strings.ToLower(pubkey)
	c.mu.Lock()
	if c.OnlinePeers == nil {
		c.OnlinePeers = make(map[string]time.Time)
	}
	prev, exists := c.OnlinePeers[cleanPK]
	if !exists || eventTime.After(prev) {
		c.OnlinePeers[cleanPK] = eventTime
	}
	c.mu.Unlock()

	if c.Storage != nil {
		c.Storage.UpdatePeerLastSeen(cleanPK, eventTime.Unix())
	}
	c.drainPendingUnauthorizedDMs()
}

func (c *NostrClient) TouchPeerActivity(pubkey string) {
	c.TouchPeerActivityAt(pubkey, time.Now())
}

func (c *NostrClient) GetPeerPresence(pubkey string) (status string, label string, diff time.Duration) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.getPeerPresenceLocked(pubkey)
}

func (c *NostrClient) getPeerPresenceLocked(pubkey string) (status string, label string, diff time.Duration) {
	cleanPK := strings.ToLower(pubkey)
	seen, ok := c.OnlinePeers[cleanPK]

	isLiveInSession := ok
	if !ok && c.Storage != nil {
		// Fallback to persisted storage from previous sessions
		lastSeen := c.Storage.GetPeerLastSeen(cleanPK)
		if lastSeen > 0 {
			seen = time.Unix(lastSeen, 0)
			ok = true
		}
	}

	if !ok || seen.IsZero() {
		return "OFFLINE", "Offline", 0
	}

	diff = time.Since(seen)
	if diff < 4*time.Minute {
		// Only consider someone genuinely ONLINE if we actually heard from them in the CURRENT running session!
		if isLiveInSession {
			return "ONLINE", "Online", diff
		}
		// A persisted timestamp from disk before launch without live session ping shows AWAY
		return "AWAY", "Recently", diff
	} else if diff < 15*time.Minute {
		mins := int(diff.Minutes())
		if mins < 1 {
			mins = 1
		}
		return "AWAY", fmt.Sprintf("%dm ago", mins), diff
	} else if diff < 24*time.Hour {
		hours := int(diff.Hours())
		if hours < 1 {
			hours = 1
		}
		return "OFFLINE", fmt.Sprintf("%dh ago", hours), diff
	}
	return "OFFLINE", "Long ago", diff
}


func (c *NostrClient) GetDiscoveredBBSUsers() []models.Peer {
	c.mu.RLock()
	defer c.mu.RUnlock()

	list := make([]models.Peer, 0, len(c.DiscoveredBBSUsers))
	for _, p := range c.DiscoveredBBSUsers {
		list = append(list, p)
	}
	return list
}

// GetContactsList returns the filtered list of contacts (only those with correspondence or explicitly added).
func (c *NostrClient) GetContactsList() []models.Peer {
	if c == nil || c.Storage == nil {
		return nil
	}

	// 1. Get contacts from storage (explicitly added + SQLite chat correspondence)
	contacts := c.Storage.GetContactsList()

	// 2. Check if there are any in-memory chat thread peers not yet in contacts
	seen := make(map[string]bool, len(contacts))
	for _, p := range contacts {
		seen[strings.ToLower(strings.TrimSpace(p.PubKey))] = true
	}

	myPK := strings.ToLower(fmt.Sprintf("%x", c.PubKeyBytes))

	c.mu.RLock()
	var inMemoryPeers []string
	if c.ChatThreads != nil {
		for pk, msgs := range c.ChatThreads {
			cleanPK := strings.ToLower(strings.TrimSpace(pk))
			if cleanPK != "" && cleanPK != myPK && len(msgs) > 0 && !seen[cleanPK] && cleanPK != "9212842070fcd2d2e12c4fdd648b0f968ea6c892c15d3857737a68ab03a9f1d1" {
				hasUserMsg := false
				for _, m := range msgs {
					if m != nil && (strings.EqualFold(m.FromPK, myPK) || (c.Storage != nil && strings.EqualFold(m.From, c.Storage.ProfileName))) {
						hasUserMsg = true
						break
					}
				}
				if hasUserMsg {
					seen[cleanPK] = true
					inMemoryPeers = append(inMemoryPeers, cleanPK)
				}
			}
		}
	}
	c.mu.RUnlock()

	for _, pk := range inMemoryPeers {
		nick := c.ResolveNick(pk)
		if strings.EqualFold(nick, "anonymous") || strings.EqualFold(nick, "anon") {
			continue
		}
		contacts = append(contacts, models.Peer{
			Nick:    nick,
			PubKey:  pk,
			Source:  "netmail",
			AddedAt: time.Now().Unix(),
		})
	}

	return contacts
}

// CleanupContactsWithoutChat deletes all contacts from storage and SQLite peers table
// with whom there has been no direct correspondence (chat / E2E / Netmail messages).
// Active in-memory chat peers are protected. Returns the number of deleted contacts.
func (c *NostrClient) CleanupContactsWithoutChat() int {
	if c == nil || c.Storage == nil {
		return 0
	}

	var activePeers []string
	c.mu.RLock()
	if c.ChatThreads != nil {
		for pk, msgs := range c.ChatThreads {
			if len(msgs) > 0 {
				activePeers = append(activePeers, pk)
			}
		}
	}
	c.mu.RUnlock()

	return c.Storage.CleanupContactsWithoutChat(activePeers...)
}



