package client

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"nostr_bbs/pkg/clock"
	"nostr_bbs/pkg/crypto"
	"nostr_bbs/pkg/crypto/padding"
	"nostr_bbs/pkg/crypto/ratchet"
	"nostr_bbs/pkg/logger"
	"nostr_bbs/pkg/models"
	"nostr_bbs/pkg/p2pfile"
	"nostr_bbs/pkg/secretgroups"
	"nostr_bbs/pkg/storage"
	"nostr_bbs/pkg/updater"
	"nostr_bbs/pkg/voice"
	"path/filepath"
)

// isAuthorizedDMSenderLocked validates whether incoming private communications
// (Kind 4 / 1059 / 20004) originate from a recognized network participant:
// 1. Authors of echomail in the current network (AreaRawMessages / SQLite)
// 2. Active nodes broadcasting Kind 20002 heartbeats for this network within last 30m
// 3. Profiles discovered in BBS/network catalog (DiscoveredBBSUsers)
// 4. Contacts in local address book (Storage.Peers with contact/echo source or empty)
// 0. Explicit secret network tag ["net", c.NetworkKey] or ["t", c.NetworkKey]
func (c *NostrClient) isAuthorizedDMSenderLocked(authorPK string, tags [][]string) bool {
	if authorPK == "" {
		return false
	}
	cleanPK := strings.ToLower(authorPK)
	myPKHex := strings.ToLower(hex.EncodeToString(c.PubKeyBytes))
	if cleanPK == myPKHex {
		return true // Self-sent / synced message
	}

	// 0. Secret Network Tag Check in message tags (or decrypted rumor tags)
	var msgNetKey string
	for _, t := range tags {
		if len(t) >= 2 {
			tagKey := strings.ToLower(t[0])
			tagVal := strings.TrimSpace(t[1])
			if (tagKey == "net" || tagKey == "t") && tagVal != "" {
				msgNetKey = tagVal
				break
			}
		}
	}

	// If the message is explicitly tagged for the current encrypted network, that proves authorized sender;
	// mismatched net/t tags do not reject 1-on-1 DMs (allow cross-network DMs such as secret network invites).
	if msgNetKey != "" && models.IsEncryptedNetwork(c.NetworkKey) && strings.EqualFold(msgNetKey, c.NetworkKey) {
		return true
	}

	// 4. Category 4: Address Book / Contacts
	if c.Storage != nil && c.Storage.HasPeerWithPubKey(cleanPK) {
		return true
	}

	// 5. Category 5: Existing Chat Conversation or Active Chat with this Peer
	if c.ChatThreads != nil && len(c.ChatThreads[cleanPK]) > 0 {
		return true
	}
	if strings.EqualFold(c.ActiveChatPeerPK, cleanPK) {
		return true
	}
	if c.RatchetMgr != nil && (c.RatchetMgr.HasActiveSession(cleanPK) || c.RatchetMgr.IsPeerSupported(cleanPK)) {
		return true
	}
	if c.AreaRawMessages != nil {
		for _, m := range c.AreaRawMessages["NETMAIL"] {
			if m != nil && (strings.EqualFold(m.PeerPK, cleanPK) || strings.EqualFold(m.FromPK, cleanPK) || strings.EqualFold(m.To, cleanPK)) {
				return true
			}
		}
	}
	if c.Storage != nil && c.Storage.HasChatWithPeer(cleanPK) {
		return true
	}

	// 1. Category 1: Echomail authors in current network
	if c.AreaRawMessages != nil {
		for aName, rawMsgs := range c.AreaRawMessages {
			if !strings.EqualFold(aName, "NETMAIL") {
				for _, m := range rawMsgs {
					if m != nil && strings.EqualFold(m.FromPK, cleanPK) {
						return true
					}
				}
			}
		}
	}
	if c.Storage != nil && c.Storage.HasEchoMessagesFromAuthor(cleanPK) {
		return true
	}

	// 2. Category 2: Active Presence Heartbeat for current network within last 30 minutes
	if c.OnlinePeers != nil {
		if lastSeen, ok := c.OnlinePeers[cleanPK]; ok && !lastSeen.IsZero() {
			if time.Since(lastSeen) <= 30*time.Minute {
				return true
			}
		}
	}

	// 3. Category 3: Discovered BBS Users catalog for this network
	if c.DiscoveredBBSUsers != nil {
		for _, p := range c.DiscoveredBBSUsers {
			if strings.EqualFold(p.PubKey, cleanPK) {
				return true
			}
		}
	}

	return false
}

// Event Dispatcher
func (c *NostrClient) HandleIncomingEvent(ev *models.Event) {
	c.HandleIncomingEventFromRelay(ev, "")
}

// HandleIncomingEventFromRelay processes an incoming Nostr event with its source relay URL
// for per-relay trial decryption rate limiting and quarantine accounting.
func (c *NostrClient) HandleIncomingEventFromRelay(ev *models.Event, relayURL string) {
	if ev == nil || c == nil || !c.Running {
		return
	}

	if ev.Kind != 20006 && c.Storage != nil && c.Storage.IsDeleted(ev.ID) {
		return
	}

	isTrialGatedKind := ev.Kind == 4 || ev.Kind == 20004 || ev.Kind == 20005 || ev.Kind == models.KIND_GIFT_WRAP || ev.Kind == models.KIND_EPHEMERAL_DM || ev.Kind == 20059
	isStateEvent := ev.Kind == models.KIND_NETWORK_DIRECTORY || ev.Kind == updater.ManifestNostrKind || ev.Kind == updater.ChunkNostrKind

	// 1. Read-only deduplication check for already-verified events (do NOT record before signature verification
	// so forged events bearing a real event's ID cannot poison SeenEvents).
	if ev.ID != "" && !isStateEvent {
		c.mu.RLock()
		alreadySeen := c.SeenEvents != nil && c.SeenEvents[ev.ID]
		c.mu.RUnlock()
		if alreadySeen {
			return
		}
	}

	// 2. Cheap pre-filter for unrelated Kind 20006 voice packets before spending verification budget.
	if ev.Kind == 20006 && !c.isRelevantIncomingVoiceEvent(ev) {
		return
	}

	// 3. Per-relay token-bucket verification budget (throttles flooding relays without starving healthy ones).
	if relayURL != "" {
		c.mu.Lock()
		if c.verifyBudget == nil {
			c.verifyBudget = newRelayVerifyBudget()
		}
		budget := c.verifyBudget
		c.mu.Unlock()
		if !budget.allow(relayURL, ev.Kind == 20006) {
			logger.Log("EVENT_VERIFY_THROTTLE", "Per-relay verification budget exceeded for relay=%s kind=%d", relayURL, ev.Kind)
			return
		}
	}

	// 4. Mandatory outer-event canonical ID and BIP-340 Schnorr signature verification before any side effects.
	if err := crypto.VerifyNostrEvent(ev); err != nil {
		logger.Log("EVENT_VERIFY_REJECT", "Rejected incoming event kind=%d relay=%s: %v", ev.Kind, relayURL, err)
		return
	}

	// 5. Record verified event ID in SeenEvents (and persist for non-trial-gated, non-state events).
	persistSeenEvent := func() {
		if ev.ID != "" && c.Storage != nil && ev.Kind != 20006 {
			c.Storage.AddSeenEvent(ev.ID)
		}
	}
	dropSeenEvent := func() {
		if ev.ID != "" {
			c.mu.Lock()
			delete(c.SeenEvents, ev.ID)
			c.mu.Unlock()
		}
	}
	if ev.ID != "" && !isStateEvent {
		c.mu.Lock()
		if c.SeenEvents == nil {
			c.SeenEvents = make(map[string]bool)
		}
		if c.SeenEvents[ev.ID] {
			c.mu.Unlock()
			return
		}
		if len(c.SeenEvents) >= 30000 {
			pruned := 0
			for k := range c.SeenEvents {
				delete(c.SeenEvents, k)
				pruned++
				if pruned >= 15000 {
					break
				}
			}
		}
		c.SeenEvents[ev.ID] = true
		c.mu.Unlock()

		if !isTrialGatedKind {
			persistSeenEvent()
		}
	}

	myPKHex := strings.ToLower(hex.EncodeToString(c.PubKeyBytes))

	// 0. Secret Groups Handler (Group messages Kind 42, group voice Kind 20006, group file chunks Kind 20005)
	if c.SecretGroups != nil && c.SecretGroups.HandleIncomingEvent(ev) {
		if isTrialGatedKind {
			persistSeenEvent()
		}
		return
	}

	// 0.05 Software Updater Events (Manifest Kind 30099, Chunk Kind 30100)
	if ev.Kind == updater.ManifestNostrKind || ev.Kind == updater.ChunkNostrKind {
		c.HandleIncomingUpdateEvent(ev)
		return
	}

	// 0.1 Fast-path Kind 20006 Ephemeral Voice Stream Chunk (zero allocations / zero DB overhead)
	if ev.Kind == 20006 {
		if strings.EqualFold(ev.PubKey, myPKHex) {
			return // Ignore our own broadcasted audio chunks to prevent relay loopback echo
		}
		var recipientTag string
		var topicTag string
		var codecTag string
		for _, t := range ev.Tags {
			if len(t) >= 2 {
				if strings.EqualFold(t[0], "p") {
					recipientTag = strings.ToLower(t[1])
				} else if t[0] == "t" {
					topicTag = t[1]
				} else if t[0] == "c" {
					codecTag = t[1]
				}
			}
		}
		c.mu.RLock()
		activeCall := c.ActiveCall
		c.mu.RUnlock()
		isBlindMatch := activeCall != nil && topicTag != "" && activeCall.GetBlindTopic() == topicTag
		if isBlindMatch && activeCall.IsSentEventID(ev.ID) {
			return // Ignore our own blind-topic voice echo
		}
		if recipientTag == myPKHex || isBlindMatch {
			logger.Log("VOICE_FASTPATH", "Received Kind 20006 (blind=%v), codecTag=%s, from=%s", isBlindMatch, codecTag, ev.PubKey)
			// 1. Stale audio protection: drop historical backlogs (> 45s old) to prevent replay while tolerating Tor delay and clock drift
			nowTS := clock.Unix()
			if ev.CreatedAt > 0 && ev.CreatedAt < nowTS-45 {
				logger.Log("VOICE_DROP", "Stale audio frame dropped: CreatedAt=%d, nowTS=%d", ev.CreatedAt, nowTS)
				return
			}

			c.mu.Lock()
			call := c.ActiveCall
			peerPK := ""
			if c.ActiveCallPeer != nil {
				peerPK = c.ActiveCallPeer["pk"]
				if peerPK == "" {
					peerPK = c.ActiveCallPeer["pubkey"]
				}
			}
			if peerPK == "" && call != nil {
				peerPK = call.PeerPK
			}

			// 2. Client-side codec handling:
			// A receiver must NEVER drop valid incoming speech frames from its verified peer!
			// If local TX is configured for Opus, but the remote peer is sending ADPCM (e.g. Mobile/Android without CGO libopus),
			// automatically adapt local TX to ADPCM for bilateral full-duplex compatibility.
			if call != nil && (codecTag == "adpcm" || codecTag == "pcm") {
				call.Lock()
				if call.DynamicCodec == "opus" && !call.ForcedCodec {
					call.DynamicCodec = "adpcm"
					logger.Log("CALL_CODEC_ADAPT", "Remote peer is sending %s -> adapted local TX to ADPCM for bilateral compatibility", codecTag)
				}
				call.Unlock()
			}

			// Security & Cryptographic Identity Check:
			// Audio frame MUST originate from the active session's verified peer public key,
			// either directly via ev.PubKey, or via "from"/"s" tag when signed with an ephemeral envelope key
			// (which protects against Nostr relay per-pubkey burst rate-limiting).
			senderPK := ev.PubKey
			for _, t := range ev.Tags {
				if len(t) >= 2 && (t[0] == "from" || t[0] == "s") {
					senderPK = t[1]
					break
				}
			}
			if !isBlindMatch && peerPK != "" && !strings.EqualFold(senderPK, peerPK) && !strings.EqualFold(ev.PubKey, peerPK) {
				logger.Log("VOICE_DROP", "Sender mismatch: senderPK=%s, ev.PubKey=%s, peerPK=%s", senderPK, ev.PubKey, peerPK)
				c.mu.Unlock()
				return // Reject audio frames from untrusted/mismatched pubkeys
			}
			if call != nil {
				call.RLock()
				startTime := call.StartTime
				call.RUnlock()
				if !startTime.IsZero() && ev.CreatedAt > 0 && ev.CreatedAt < startTime.Unix()-45 {
					logger.Log("VOICE_DROP", "Frame before call start: CreatedAt=%d, startTime=%d", ev.CreatedAt, startTime.Unix())
					c.mu.Unlock()
					return // Drop audio frames created before this active call session started
				}
			}
			if call != nil && !c.ActiveCallAnswered {
				c.ActiveCallAnswered = true
				call.IsAnswered = true
				call.FlushBuffersOnAnswer()
			}
			c.mu.Unlock()

			// Check for in-band route synchronization tag (exact Secret Groups logic)
			var routePrimary, routeBackup string
			for _, t := range ev.Tags {
				if len(t) >= 3 && t[0] == "route" {
					routePrimary = t[1]
					routeBackup = t[2]
					break
				}
			}
			if routePrimary != "" && call != nil {
				call.RLock()
				curPrimary := call.PrimaryRelay
				curBackup := call.BackupRelay
				isMigrating := time.Now().Before(call.MigrationDualStreamUntil)
				oldP := call.OldPrimaryRelay
				call.RUnlock()
				if !isMigrating && routePrimary != oldP && (curPrimary != routePrimary || curBackup != routeBackup) {
					logger.Log("CALL_ROUTE_AUTO_SYNC", "Auto-syncing relay route from audio packet tag: Primary=%s Backup=%s", routePrimary, routeBackup)
					call.SetRelayRoute(routePrimary, routeBackup)
					go c.EnsureRelayConnected(routePrimary)
					if routeBackup != "" {
						go c.EnsureRelayConnected(routeBackup)
					}
					go c.SubscribeVoiceP2P(myPKHex, routePrimary, routeBackup)
				}
			}

			// Check for in-band network transport tag (Tor vs Clearnet)
			if call != nil {
				call.HandleIncomingEncryptedChunk(ev.Content)
			}
		}
		return
	}

	authorPK := strings.ToLower(ev.PubKey)
	authorNick := authorPK[:8]
	isEchoMsg := (ev.Kind == 1 || ev.Kind == 42 || ev.Kind == 20001)

	var rawEventJSONStr string
	if evJSON, err := json.Marshal(ev); err == nil {
		rawEventJSONStr = string(evJSON)
	}

	if isEchoMsg {
		logger.Log("ECHO_RX", "kind=%d id=%s author=%s tags=%v", ev.Kind, ev.ID[:min(8, len(ev.ID))], authorPK[:min(8, len(authorPK))], ev.Tags)
	}

	if c.Storage != nil {
		if n := c.Storage.ResolveNick(authorPK); n != "" {
			authorNick = n
		}
	}

	hasExplicitNickTag := false
	for _, t := range ev.Tags {
		if len(t) >= 2 && t[0] == "nick" && t[1] != "" {
			authorNick = t[1]
			hasExplicitNickTag = true
			break
		}
	}

	if (authorNick == "" || strings.EqualFold(authorNick, authorPK[:min(8, len(authorPK))])) && authorPK != "" {
		if r := c.ResolveNick(authorPK); r != "" && !strings.EqualFold(r, authorPK[:min(8, len(authorPK))]) {
			authorNick = r
		}
	}

	eventTime := time.Unix(ev.CreatedAt, 0)
	if ev.CreatedAt == 0 {
		eventTime = time.Now()
	}

	isHumanNick := authorNick != "" &&
		!strings.EqualFold(authorNick, authorPK) &&
		(len(authorPK) < 8 || !strings.EqualFold(authorNick, authorPK[:8])) &&
		len(authorNick) != 64 &&
		!strings.HasPrefix(authorNick, "npub1") &&
		!strings.EqualFold(authorNick, "anonymous") &&
		!strings.EqualFold(authorNick, "anon")

	if authorPK != "" && !strings.EqualFold(authorPK, myPKHex) {
		if isHumanNick {
			c.mu.Lock()
			if c.AuthorNicks == nil {
				c.AuthorNicks = make(map[string]string)
			}
			c.AuthorNicks[strings.ToLower(authorPK)] = authorNick
			c.mu.Unlock()
			if c.Storage != nil {
				c.Storage.UpdatePeerNickIfPresent(authorPK, authorNick)
			}
		}
	}

	// 0. Kind 0 (NIP-01 Profile Metadata Announcement)
	if ev.Kind == 0 {
		var meta map[string]interface{}
		nick := ""
		if json.Unmarshal([]byte(ev.Content), &meta) == nil {
			if n, ok := meta["name"].(string); ok && strings.TrimSpace(n) != "" {
				nick = strings.TrimSpace(n)
			} else if dn, ok := meta["display_name"].(string); ok && strings.TrimSpace(dn) != "" {
				nick = strings.TrimSpace(dn)
			}
		}
		if nick == "" {
			for _, t := range ev.Tags {
				if len(t) >= 2 && t[0] == "nick" && strings.TrimSpace(t[1]) != "" {
					nick = strings.TrimSpace(t[1])
					break
				}
			}
		}
		// Strict rejection of anonymous profiles
		if strings.EqualFold(nick, "anonymous") || strings.EqualFold(nick, "anon") || strings.EqualFold(authorPK, "9212842070fcd2d2e12c4fdd648b0f968ea6c892c15d3857737a68ab03a9f1d1") {
			return
		}
		isBBS := false
		for _, t := range ev.Tags {
			if len(t) >= 2 {
				if (t[0] == "t" && (t[1] == c.NetworkKey || t[1] == models.BBS_NETWORK_TAG || strings.HasPrefix(t[1], "nostr_bbs"))) || t[0] == "nick" {
					isBBS = true
					break
				}
			}
		}
		if about, ok := meta["about"].(string); ok && (strings.Contains(about, "Nostr BBS") || strings.Contains(about, "GoldED")) {
			isBBS = true
		}
		if nick != "" && authorPK != "" {
			c.mu.Lock()
			if c.AuthorNicks == nil {
				c.AuthorNicks = make(map[string]string)
			}
			c.AuthorNicks[strings.ToLower(authorPK)] = nick
			if isBBS {
				if c.DiscoveredBBSUsers == nil {
					c.DiscoveredBBSUsers = make(map[string]models.Peer)
				}
				c.DiscoveredBBSUsers[strings.ToLower(nick)] = models.Peer{
					Nick:    nick,
					PubKey:  authorPK,
					Source:  "Nostr BBS network",
					AddedAt: ev.CreatedAt,
				}
			}
			c.mu.Unlock()
			c.TouchPeerActivityAt(authorPK, eventTime)
		}
		return
	}

	// 0.1 Kind 40 (NIP-28 Public Channel / BBS Echo Area Creation)
	if ev.Kind == 40 {
		secRoutingTag := ""
		if !models.IsDefaultNetwork(c.NetworkKey) {
			secRoutingTag = crypto.SecretNetworkRoutingTag(c.NetworkKey)
		}
		// Strict network isolation for Kind 40
		if !models.IsDefaultNetwork(c.NetworkKey) {
			for _, t := range ev.Tags {
				if len(t) >= 2 && t[0] == "t" {
					if strings.EqualFold(t[1], models.BBS_NETWORK_TAG) || strings.EqualFold(t[1], "nostr_bbs") {
						return
					}
					if c.isForeignNetworkTag(t[1]) && !strings.EqualFold(t[1], c.NetworkKey) && (secRoutingTag == "" || !strings.EqualFold(t[1], secRoutingTag)) {
						return
					}
				}
			}
		} else {
			for _, t := range ev.Tags {
				if len(t) >= 2 && t[0] == "t" && c.isForeignNetworkTag(t[1]) {
					return
				}
			}
		}

		matchesNet := false
		for _, t := range ev.Tags {
			if len(t) >= 2 && t[0] == "t" {
				if !models.IsDefaultNetwork(c.NetworkKey) {
					if strings.EqualFold(t[1], c.NetworkKey) || (secRoutingTag != "" && strings.EqualFold(t[1], secRoutingTag)) {
						matchesNet = true
						break
					}
				} else {
					if strings.EqualFold(t[1], models.BBS_NETWORK_TAG) || strings.EqualFold(t[1], "nostr_bbs") {
						matchesNet = true
						break
					}
				}
			}
		}
		if matchesNet {
			var areaName, areaDesc string
			rawContent := ev.Content
			if crypto.IsSecretNetworkEncryptedPayload(rawContent) {
				if models.IsDefaultNetwork(c.NetworkKey) {
					return
				}
				dec, err := crypto.DecryptSecretNetworkPayload(c.NetworkKey, rawContent)
				if err != nil {
					return
				}
				rawContent = string(dec)
			}
			var contentMap map[string]interface{}
			if err := json.Unmarshal([]byte(rawContent), &contentMap); err == nil {
				if n, ok := contentMap["name"].(string); ok {
					areaName = n
				}
				if a, ok := contentMap["about"].(string); ok {
					areaDesc = a
				}
			}
			for _, t := range ev.Tags {
				if len(t) >= 2 {
					if t[0] == "name" && areaName == "" {
						areaName = t[1]
					} else if t[0] == "about" && areaDesc == "" {
						areaDesc = t[1]
					} else if t[0] == "area" && areaName == "" {
						areaName = t[1]
					}
				}
			}
			areaName = strings.ToUpper(strings.TrimSpace(areaName))
			if !models.IsDefaultNetwork(c.NetworkKey) {
				areaName = models.FormatDisplayArea(areaName, c.NetworkKey)
			}
			areaName = storage.CanonicalAreaName(areaName)
			if models.IsDefaultNetwork(c.NetworkKey) && !models.IsTestChannel() {
				areaName = models.MapLegacyAreaName(areaName)
			}
			if areaName != "" && storage.IsValidAreaName(areaName) && storage.IsLegitimateBBSArea(areaName, c.NetworkKey, areaDesc) {
				// In public network, nobody can create new echo areas via Kind 40
				if models.IsDefaultNetwork(c.NetworkKey) {
					isDef := models.IsVOQAllowedArea(areaName)
					if !isDef {
						for _, def := range models.DefaultEchoAreas(os.Getenv("NOSTR_BBS_LANG")) {
							if strings.EqualFold(areaName, def) {
								isDef = true
								break
							}
						}
					}
					if areaName == "NETMAIL" {
						isDef = true
					}
					if !isDef {
						return
					}
				} else {
					// In secret networks, only Kind 40 from CreatorPK can create/define areas
					creatorPK := c.GetNetworkCreatorPK()
					if creatorPK != "" {
						if !strings.EqualFold(ev.PubKey, creatorPK) {
							// Ignore Kind 40 from non-creator in secret network
							return
						}
					} else {
						// Lock creator PK to the author of the first Kind 40 channel in this secret network
						c.SetNetworkCreatorPK(ev.PubKey)
					}
				}

				c.mu.Lock()
				hasChanges := false
				modPK := ev.PubKey
				if existing, exists := c.AreasMap[areaName]; !exists {
					idHash := sha256.Sum256([]byte(fmt.Sprintf("%s_area_%s", c.NetworkKey, strings.ToLower(areaName))))
					ea := &models.EchoArea{
						ID:          hex.EncodeToString(idHash[:]),
						Name:        areaName,
						Description: areaDesc,
						CreatedAt:   ev.CreatedAt,
						ModeratorPK: modPK,
					}
					c.AreasMap[areaName] = ea
					c.AreasMap[storage.CanonicalAreaName(areaName)] = ea
					if strings.Contains(areaName, ".") {
						c.AreasMap[strings.ReplaceAll(areaName, ".", "..")] = ea
					}
					c.AreasList = append(c.AreasList, ea)
					hasChanges = true
					logger.Log("AREA_DISCOVERY", "Discovered new echo area from Kind 40: %s (mod: %s)", areaName, modPK[:min(8, len(modPK))])
				} else if areaDesc != "" && existing.Description != areaDesc {
					existing.Description = areaDesc
					hasChanges = true
				}
				if hasChanges {
					if c.Storage != nil {
						_ = c.Storage.SaveAreas(c.AreasList)
					}
					c.resubscribeRelaysLocked()
				}
				c.mu.Unlock()

				if hasChanges && c.OnMessageReceived != nil {
					cb := c.OnMessageReceived
					go cb("", nil)
				}
			}
		}
		return
	}

	// 0.15 Kind 30382 (NIP-33 Parameterized Replaceable Event - Network Directory )
	if ev.Kind == models.KIND_NETWORK_DIRECTORY {
		c.HandleDirectoryEvent(ev)
		return
	}

	// 0.16 Kind 30078 (7-day Rotating Signed Prekey Bundle for Double Ratchet)
	if ev.Kind == models.KIND_SIGNED_PREKEY {
		c.HandleSignedPrekeyEvent(ev)
		return
	}

	// 0.2 Kind 30005 (NIP-51 Parameterized Replaceable Event - User / Network Echo Areas List)
	if ev.Kind == models.KIND_USER_AREAS_LIST {
		secRoutingTag := ""
		if !models.IsDefaultNetwork(c.NetworkKey) {
			secRoutingTag = crypto.SecretNetworkRoutingTag(c.NetworkKey)
		}
		// Strict network isolation for Kind 30005
		if !models.IsDefaultNetwork(c.NetworkKey) {
			for _, t := range ev.Tags {
				if len(t) >= 2 && t[0] == "t" {
					if strings.EqualFold(t[1], models.BBS_NETWORK_TAG) || strings.EqualFold(t[1], "nostr_bbs") {
						return
					}
					if c.isForeignNetworkTag(t[1]) && !strings.EqualFold(t[1], c.NetworkKey) && (secRoutingTag == "" || !strings.EqualFold(t[1], secRoutingTag)) {
						return
					}
				}
			}
		} else {
			for _, t := range ev.Tags {
				if len(t) >= 2 && t[0] == "t" && c.isForeignNetworkTag(t[1]) {
					return
				}
			}
		}

		expectedDTag := fmt.Sprintf("%s%s", models.BBS_USER_AREAS_D_TAG_PREFIX, c.NetworkKey)
		expectedSecDTag := ""
		if secRoutingTag != "" {
			expectedSecDTag = fmt.Sprintf("%s%s", models.BBS_USER_AREAS_D_TAG_PREFIX, secRoutingTag)
		}
		hasDTag := false
		for _, t := range ev.Tags {
			if len(t) >= 2 && t[0] == "d" && (strings.EqualFold(t[1], expectedDTag) || (expectedSecDTag != "" && strings.EqualFold(t[1], expectedSecDTag))) {
				hasDTag = true
				break
			}
		}
		// Also allow matching if event has topic tag matching our network key or routing tag
		if !hasDTag {
			for _, t := range ev.Tags {
				if len(t) >= 2 && t[0] == "t" && (strings.EqualFold(t[1], c.NetworkKey) || (secRoutingTag != "" && strings.EqualFold(t[1], secRoutingTag))) {
					hasDTag = true
					break
				}
			}
		}
		if !hasDTag {
			return
		}

		rawAreasContent := ev.Content
		if crypto.IsSecretNetworkEncryptedPayload(rawAreasContent) {
			if models.IsDefaultNetwork(c.NetworkKey) {
				return
			}
			dec, err := crypto.DecryptSecretNetworkPayload(c.NetworkKey, rawAreasContent)
			if err != nil {
				return
			}
			rawAreasContent = string(dec)
		}

		var payload models.UserAreasPayload
		if err := json.Unmarshal([]byte(rawAreasContent), &payload); err == nil && len(payload.Areas) > 0 {
			if models.IsDefaultNetwork(c.NetworkKey) {
				if payload.NetworkKey != "" && !models.IsDefaultNetwork(payload.NetworkKey) {
					return
				}
			} else {
				if payload.NetworkKey != "" && !strings.EqualFold(payload.NetworkKey, c.NetworkKey) {
					return
				}
			}
			c.mu.Lock()
			hasChanges := false
			for _, remoteArea := range payload.Areas {
				if remoteArea == nil {
					continue
				}
				name := strings.ToUpper(strings.TrimSpace(remoteArea.Name))
				if !models.IsDefaultNetwork(c.NetworkKey) {
					name = models.FormatDisplayArea(name, c.NetworkKey)
				}
				name = storage.CanonicalAreaName(name)
				if models.IsDefaultNetwork(c.NetworkKey) && !models.IsTestChannel() {
					name = models.MapLegacyAreaName(name)
				}
				if name == "" || !storage.IsValidAreaName(name) || !storage.IsLegitimateBBSArea(name, c.NetworkKey, remoteArea.Description) {
					continue
				}

				// Only accept default BBS areas or areas created with a valid moderator PK
				isDefault := false
				if models.IsDefaultNetwork(c.NetworkKey) {
					isDefault = models.IsVOQAllowedArea(name)
					if !isDefault {
						for _, def := range models.DefaultEchoAreas(os.Getenv("NOSTR_BBS_LANG")) {
							if strings.EqualFold(name, def) {
								isDefault = true
								break
							}
						}
					}
					if name == "NETMAIL" {
						isDefault = true
					}
					if !isDefault && flag.Lookup("test.v") == nil {
						continue
					}
				} else {
					if name == "NETMAIL" {
						isDefault = true
					}
					// In secret networks, only Kind 30005 from CreatorPK can create/define areas
					creatorPK := c.GetNetworkCreatorPK()
					if creatorPK != "" {
						if !strings.EqualFold(ev.PubKey, creatorPK) {
							// Only creator can define areas in a secret network
							continue
						}
					} else {
						// Lock creator PK to the author of the first Kind 30005 event
						c.SetNetworkCreatorPK(ev.PubKey)
					}
				}
				if !isDefault && strings.TrimSpace(remoteArea.ModeratorPK) == "" {
					if ev.PubKey != "" {
						remoteArea.ModeratorPK = ev.PubKey
					} else {
						continue
					}
				}

				if existing, exists := c.AreasMap[name]; !exists {
					idHash := sha256.Sum256([]byte(fmt.Sprintf("%s_area_%s", c.NetworkKey, strings.ToLower(name))))
					ea := &models.EchoArea{
						ID:          hex.EncodeToString(idHash[:]),
						Name:        name,
						Description: remoteArea.Description,
						CreatedAt:   remoteArea.CreatedAt,
						ModeratorPK: remoteArea.ModeratorPK,
						PinnedMsgID: remoteArea.PinnedMsgID,
					}
					c.AreasMap[name] = ea
					c.AreasMap[storage.CanonicalAreaName(name)] = ea
					if strings.Contains(name, ".") {
						c.AreasMap[strings.ReplaceAll(name, ".", "..")] = ea
					}
					c.AreasList = append(c.AreasList, ea)
					hasChanges = true
					logger.Log("USER_AREAS", "Synced area from Kind 30005: %s (pinned=%s)", name, remoteArea.PinnedMsgID)
				} else {
					if remoteArea.Description != "" && existing.Description != remoteArea.Description {
						existing.Description = remoteArea.Description
						hasChanges = true
					}
					if remoteArea.ModeratorPK != "" && existing.ModeratorPK == "" {
						existing.ModeratorPK = remoteArea.ModeratorPK
						hasChanges = true
					}
					if remoteArea.PinnedMsgID != existing.PinnedMsgID {
						if existing.ModeratorPK == "" || strings.EqualFold(existing.ModeratorPK, ev.PubKey) {
							existing.PinnedMsgID = remoteArea.PinnedMsgID
							hasChanges = true
							if c.Storage != nil {
								_ = c.Storage.SetAreaPinnedMessage(name, remoteArea.PinnedMsgID)
							}
							c.rebuildAreaThreadsLocked(name)
							c.InvalidateVisibleTreeLocked()
						}
					}
				}
			}
			if hasChanges {
				if c.Storage != nil {
					_ = c.Storage.SaveAreas(c.AreasList)
				}
				c.resubscribeRelaysLocked()
			}
			c.mu.Unlock()

			if hasChanges && c.OnMessageReceived != nil {
				cb := c.OnMessageReceived
				go cb("", nil)
			}
		}
		return
	}

	// 1.0 Kind 20002 (Ephemeral Presence Heartbeat)
	if ev.Kind == 20002 {
		matchesNet := false
		expectedTag := fmt.Sprintf("%s_presence", c.NetworkKey)
		for _, t := range ev.Tags {
			if len(t) >= 2 && strings.EqualFold(t[0], "t") {
				if strings.EqualFold(t[1], expectedTag) || (c.NetworkKey == models.BBS_NETWORK_TAG && strings.EqualFold(t[1], "presence")) {
					matchesNet = true
					break
				}
			}
		}
		if !matchesNet {
			return
		}

		if ev.CreatedAt > 0 && clock.Unix()-ev.CreatedAt <= 180 {
			c.TouchPeerActivityAt(authorPK, eventTime)
			var pNick string
			peerTor := false
			peerUDP := true
			hasCaps := false
			for _, t := range ev.Tags {
				if len(t) >= 2 {
					switch strings.ToLower(t[0]) {
					case "nick":
						pNick = t[1]
						if pNick != "" {
							authorNick = pNick
						}
					case "tor":
						peerTor = (t[1] == "1" || strings.EqualFold(t[1], "true"))
						hasCaps = true
					case "udp":
						peerUDP = (t[1] == "1" || strings.EqualFold(t[1], "true"))
						hasCaps = true
					}
				}
			}
			if hasCaps {
				c.RecordPeerCapabilities(authorPK, pNick, peerTor, peerTor, peerUDP)
			}
		}
		return
	}

	// 1. NIP-09 Event Deletion (Kind 5)
	if ev.Kind == 5 {
		for _, t := range ev.Tags {
			if len(t) >= 2 && t[0] == "a" && strings.Contains(t[1], models.DIRECTORY_D_TAG) {
				if c.Storage != nil {
					_ = c.Storage.DeleteDirectoryEntry(authorPK, c.NetworkKey)
				}
			}
		}
		delEIDs := make([]string, 0)
		for _, t := range ev.Tags {
			if len(t) >= 2 && t[0] == "e" && t[1] != "" {
				delEIDs = append(delEIDs, t[1])
			}
		}
		if len(delEIDs) > 0 {
			c.handleRemoteDeletion(authorPK, delEIDs)
		}
		return
	}

	// 1.1 Kind 1984: Echo Moderation Ban
	if ev.Kind == 1984 {
		var targetPK, area, action, reason string
		for _, t := range ev.Tags {
			if len(t) >= 2 {
				switch strings.ToLower(t[0]) {
				case "p":
					targetPK = strings.ToLower(strings.TrimSpace(t[1]))
				case "area":
					area = strings.ToUpper(strings.TrimSpace(t[1]))
				case "action":
					action = strings.ToLower(strings.TrimSpace(t[1]))
				case "reason":
					reason = t[1]
				}
			}
		}
		if targetPK != "" && (action == "ban" || action == "") {
			c.mu.RLock()
			ea, hasArea := c.AreasMap[area]
			isMod := false
			if hasArea && ea != nil && ea.ModeratorPK != "" && strings.EqualFold(ea.ModeratorPK, authorPK) {
				isMod = true
			}
			if !isMod && !models.IsDefaultNetwork(c.NetworkKey) {
				creatorPK := c.GetNetworkCreatorPK()
				if creatorPK != "" && strings.EqualFold(creatorPK, authorPK) {
					isMod = true
				}
			}
			c.mu.RUnlock()

			if isMod {
				nick := targetPK[:min(8, len(targetPK))]
				u := models.BlockedUser{
					PubKey:         targetPK,
					Nick:           nick,
					Reason:         fmt.Sprintf("Echo moderator ban %s: %s", area, reason),
					BlockedAt:      ev.CreatedAt,
					IsModeratorBan: true,
					Area:           area,
				}
				_ = c.Storage.AddBlockedUser(u)
				c.RebuildThreadsForArea(area)
				logger.Log("MODERATION", "Applied ban from moderator %s on target %s in area %s", authorPK[:min(8, len(authorPK))], targetPK[:min(8, len(targetPK))], area)
			}
		}
		return
	}

	// 2. Kind 20005 (Ephemeral Nostr Relay File Chunk Stream)
	if ev.Kind == 20005 {
		var recipientTag, topicTag string
		for _, t := range ev.Tags {
			if len(t) >= 2 {
				if strings.EqualFold(t[0], "p") && recipientTag == "" {
					recipientTag = strings.ToLower(t[1])
				} else if t[0] == "t" && topicTag == "" {
					topicTag = t[1]
				}
			}
		}
		if topicTag != "" {
			c.mu.RLock()
			var matchedRecv *p2pfile.RelayReceiverSession
			for _, recv := range c.RelayReceivers {
				if recv != nil && recv.Offer != nil && recv.Offer.BlindTopic == topicTag {
					matchedRecv = recv
					break
				}
			}
			c.mu.RUnlock()
			if matchedRecv != nil {
				chunkKey := p2pfile.DeriveRelayChunkKey(matchedRecv.KeyBytes)
				raw, err := crypto.DecryptPayloadGCM(chunkKey, ev.Content)
				if err != nil {
					if c.TrialLimiter != nil {
						c.TrialLimiter.RecordFailureFor(relayURL, authorPK)
					}
					return
				}
				persistSeenEvent()
				if c.TrialLimiter != nil {
					c.TrialLimiter.RecordSuccessFor(relayURL, authorPK)
				}
				decrypted := string(raw)
				if unpadded, uErr := padding.UnpadPayload(raw); uErr == nil {
					decrypted = string(unpadded)
				}
				if strings.Contains(decrypted, "p2p_file_chunk") {
					var chunk p2pfile.ChunkPayload
					if json.Unmarshal([]byte(decrypted), &chunk) == nil {
						_ = matchedRecv.HandleChunk(chunk.ChunkIndex, chunk.TotalChunks, chunk.DataB64, chunk.NonceHex)
					}
				}
				return
			}
		}
		if recipientTag == myPKHex {
			c.mu.RLock()
			activeReceivers := len(c.RelayReceivers)
			isExpectedSender := false
			for _, recv := range c.RelayReceivers {
				if recv != nil && recv.Offer != nil && strings.EqualFold(recv.Offer.SenderPK, authorPK) {
					isExpectedSender = true
					break
				}
			}
			c.mu.RUnlock()

			if activeReceivers == 0 {
				dropSeenEvent()
				return
			}
			if c.TrialLimiter != nil {
				if isExpectedSender {
					if c.TrialLimiter.IsQuarantinedFor(relayURL, authorPK) {
						dropSeenEvent()
						logger.Log("TRIAL_LIMITER", "Dropped Kind=20005 event %s from relay=%s author=%s (quarantined)", ev.ID[:min(8, len(ev.ID))], relayURL, authorPK[:min(8, len(authorPK))])
						return
					}
				} else if !c.TrialLimiter.AllowFor(relayURL, authorPK) {
					dropSeenEvent()
					logger.Log("TRIAL_LIMITER", "Dropped Kind=20005 event %s from relay=%s author=%s (rate-limited/quarantined)", ev.ID[:min(8, len(ev.ID))], relayURL, authorPK[:min(8, len(authorPK))])
					return
				}
			}
			persistSeenEvent()
			authorPKBytes, _ := hex.DecodeString(authorPK)
			var decrypted string
			var err error
			_ = c.WithPrivKey(func(priv []byte) error {
				decrypted, err = crypto.AEADDecrypt(priv, authorPKBytes, ev.Content, crypto.DefaultAEADDomain)
				return err
			})
			if err != nil {
				if c.TrialLimiter != nil {
					c.TrialLimiter.RecordFailureFor(relayURL, authorPK)
				}
				return
			}
			if c.TrialLimiter != nil {
				c.TrialLimiter.RecordSuccessFor(relayURL, authorPK)
			}
			if unpadded, uErr := padding.UnpadPayload([]byte(decrypted)); uErr == nil {
				decrypted = string(unpadded)
			}
			if strings.Contains(decrypted, "p2p_file_chunk") {
				var chunk p2pfile.ChunkPayload
				if json.Unmarshal([]byte(decrypted), &chunk) == nil {
					c.mu.RLock()
					receiver := c.RelayReceivers[chunk.SessionID]
					c.mu.RUnlock()
					if receiver != nil {
						_ = receiver.HandleChunk(chunk.ChunkIndex, chunk.TotalChunks, chunk.DataB64, chunk.NonceHex)
					}
				}
			}
		}
		return
	}

	// 3. E2E Direct Messages, Gift Wraps & Calls (Kind 4 / 1059 / 20004 / 20059)
	if ev.Kind == 4 || ev.Kind == 20004 || ev.Kind == models.KIND_GIFT_WRAP || ev.Kind == models.KIND_EPHEMERAL_DM || ev.Kind == 20059 {
		var recipientTag string
		for _, t := range ev.Tags {
			if len(t) >= 2 && strings.EqualFold(t[0], "p") {
				rawP := strings.TrimSpace(t[1])
				if hexP, err := crypto.ParseNostrAddress(rawP); err == nil {
					recipientTag = hexP
				} else {
					recipientTag = strings.ToLower(rawP)
				}
				break
			}
		}
		isToMe := strings.EqualFold(recipientTag, myPKHex)
		isFromMe := strings.EqualFold(authorPK, myPKHex)

		var decrypted string
		unwrapped := false
		trialChecked := false
		if ev.Kind == models.KIND_GIFT_WRAP || ev.Kind == models.KIND_EPHEMERAL_DM || ev.Kind == 20059 {
			if isToMe || isFromMe {
				if c.TrialLimiter != nil {
					if ev.Kind == models.KIND_EPHEMERAL_DM && c.TrialLimiter.IsQuarantinedFor(relayURL, authorPK) {
						dropSeenEvent()
						logger.Log("TRIAL_LIMITER", "Dropped Kind=%d event %s from relay=%s author=%s (sender quarantined)", ev.Kind, ev.ID[:min(8, len(ev.ID))], relayURL, authorPK[:min(8, len(authorPK))])
						return
					}
					if !c.TrialLimiter.Allow(relayURL) {
						dropSeenEvent()
						logger.Log("TRIAL_LIMITER", "Dropped Kind=%d event %s from relay=%s author=%s (rate-limited/quarantined)", ev.Kind, ev.ID[:min(8, len(ev.ID))], relayURL, authorPK[:min(8, len(authorPK))])
						return
					}
					trialChecked = true
				}
				persistSeenEvent()
				var realSenderPK string
				var rumor *models.Event
				var isPQC bool
				var err error
				_ = c.WithPrivKey(func(priv []byte) error {
					realSenderPK, rumor, isPQC, err = crypto.UnwrapGiftPQ2(priv, c.PQDecapKey, c.PQ2DecapKey, ev)
					return err
				})
				if err != nil {
					// KIND_EPHEMERAL_DM may fall back to AEADDecrypt below; only record failure here for pure GiftWrap kinds.
					if c.TrialLimiter != nil && ev.Kind != models.KIND_EPHEMERAL_DM {
						c.TrialLimiter.RecordFailure(relayURL)
					}
					logger.Log("GIFT_WRAP_DECRYPT_FAIL", "Event %s unwrapping error: %v (isToMe=%v, isFromMe=%v)", ev.ID[:min(8, len(ev.ID))], err, isToMe, isFromMe)
				}
				if err == nil && rumor != nil {
					if c.IsEventLive(ev.ID) && rumor.ID != "" {
						c.MarkEventLive(rumor.ID)
					}
					if c.TrialLimiter != nil {
						c.TrialLimiter.RecordSuccess(relayURL)
					}
					if strings.Contains(rumor.Content, secretgroups.InvitePayloadType) || strings.Contains(rumor.Content, secretgroups.InvitePayloadTypeV2) || strings.Contains(rumor.Content, secretgroups.RekeyPayloadType) {
						if c.SecretGroups != nil {
							c.SecretGroups.HandleIncomingGiftWrap(realSenderPK, rumor, isPQC)
						}
						return
					}
					unwrapped = true
					authorPK = strings.ToLower(realSenderPK)
					authorNick = c.ResolveNick(authorPK)
					isRatchet := false
					for _, t := range rumor.Tags {
						if len(t) >= 2 && (strings.EqualFold(t[0], "dummy") || strings.EqualFold(t[0], "chaff")) && (t[1] == "1" || t[1] == "true") {
							logger.Log("COVER_TRAFFIC", "Silently dropping decoy/chaff Gift Wrap from %s", authorPK[:min(8, len(authorPK))])
							return
						}
						if len(t) >= 2 && strings.EqualFold(t[0], "nick") && t[1] != "" {
							authorNick = t[1]
						}
						if len(t) >= 2 && strings.EqualFold(t[0], "pq_ek") {
							if ekBytes, err := hex.DecodeString(t[1]); err == nil && len(ekBytes) == crypto.PQEncapsulationKeySize768 {
								c.SetPeerPQKey(authorPK, ekBytes)
							}
						}
						if len(t) >= 3 && strings.EqualFold(t[0], "pq2_ek") && crypto.IsSupportedPQ2Alg(t[1]) {
							if ek2Bytes, err := crypto.DecodePQ2KeyBase64(t[1], t[2]); err == nil {
								c.SetPeerPQ2Key(authorPK, t[1], ek2Bytes)
							}
						}
						if len(t) >= 2 && strings.EqualFold(t[0], "caps") && t[1] == "ratchet_v1" {
							if c.RatchetMgr != nil {
								c.RatchetMgr.MarkPeerSupported(authorPK, true)
							}
						}
						if len(t) >= 2 && strings.EqualFold(t[0], "ratchet") && (t[1] == "1" || t[1] == "true") {
							isRatchet = true
						}
					}
					if authorNick != "" && !strings.EqualFold(authorNick, authorPK) && (len(authorPK) < 8 || !strings.EqualFold(authorNick, authorPK[:8])) && len(authorNick) != 64 && !strings.HasPrefix(authorNick, "npub1") {
						c.mu.Lock()
						if c.AuthorNicks == nil {
							c.AuthorNicks = make(map[string]string)
						}
						c.AuthorNicks[strings.ToLower(authorPK)] = authorNick
						c.mu.Unlock()
						if c.Storage != nil {
							c.Storage.SavePeer(authorPK, authorNick, "netmail")
							c.Storage.UpdatePeerNickIfPresent(authorPK, authorNick)
						}
					}
					decrypted = rumor.Content
					if unpadded, uErr := padding.UnpadPayload([]byte(decrypted)); uErr == nil {
						decrypted = string(unpadded)
					}
					ev.CreatedAt = rumor.CreatedAt
					ev.Tags = append([][]string{}, rumor.Tags...)
					ev.Tags = append(ev.Tags, []string{"wrap", "true"})
					if isPQC {
						ev.Tags = append(ev.Tags, []string{"pq", "1"})
					}
					if ev.Kind == 20059 {
						ev.Tags = append(ev.Tags, []string{"ephemeral", "true"})
					}
					if authorPK == myPKHex {
						isFromMe = true
						isToMe = false
					} else {
						isToMe = true
						isFromMe = false
					}

					if isToMe {
						c.mu.RLock()
						isBlocked := c.isAuthorBlockedLocked(authorPK, authorNick, "NETMAIL")
						c.mu.RUnlock()
						if isBlocked {
							logger.Log("DM_BLOCKED", "Dropping direct message/call from blocked user: %s (%s)", authorNick, authorPK[:min(8, len(authorPK))])
							return
						}
					}

					if isRatchet && isToMe && c.RatchetMgr != nil {
						var rp ratchet.RatchetPayload
						if err := json.Unmarshal([]byte(rumor.Content), &rp); err == nil && rp.Header != nil {
							var pt []byte
							var err error
							_ = c.WithPrivKey(func(priv []byte) error {
								pt, err = c.RatchetMgr.DecryptFromPeerPQ2(authorPK, priv, c.PQDecapKey, c.PQ2DecapKey, rp.Header, rp.CT)
								return err
							})
							if err == nil {
								if unpadded, uErr := padding.UnpadPayload(pt); uErr == nil {
									decrypted = string(unpadded)
								} else {
									decrypted = string(pt)
								}
							} else {
								if strings.Contains(err.Error(), "already consumed") || strings.Contains(err.Error(), "duplicate message") {
									logger.Log("RATCHET_DUP", "Peer=%s seq=%d: duplicate message ignored", authorPK[:min(8, len(authorPK))], rp.Header.N)
									return
								}
								logger.Log("RATCHET_DEC_ERR", "Peer=%s: %v", authorPK[:min(8, len(authorPK))], err)
								if strings.Contains(err.Error(), "cipher: message authentication failed") {
									// Desynchronized ratchet session: delete local state and request re-synchronization
									if c.RatchetMgr != nil {
										c.RatchetMgr.DeleteSession(authorPK)
									}
									if c.Storage != nil {
										_ = c.Storage.DeleteRatchetSession(authorPK)
									}
									go func(pPK string) {
										_ = c.SendRatchetResetSignal(pPK)
									}(authorPK)
									logger.Log("RATCHET_AUTO_HEAL", "Peer=%s: Desynchronized ratchet session cleared, sent reset signal", authorPK[:min(8, len(authorPK))])
									return
								} else {
									logger.Log("RATCHET_DEC_ERR_DROP", "Peer=%s: %v, dropping un-decryptable event", authorPK[:min(8, len(authorPK))], err)
									return
								}
							}
						} else {
							logger.Log("RATCHET_PAYLOAD_ERR", "Peer=%s: invalid ratchet payload", authorPK[:min(8, len(authorPK))])
						}
					}

					// Burn on read if enabled
					c.mu.RLock()
					burnOnRead := c.BurnOnReadMode
					c.mu.RUnlock()
					if burnOnRead {
						delEv := c.CreateEvent(5, "Burn on read", [][]string{{"e", ev.ID}, {"p", authorPK}})
						go c.BroadcastEvent(delEv)
					}
				}
			}
		}

		if !unwrapped && (isToMe || isFromMe) {
			if ev.Kind == models.KIND_GIFT_WRAP || ev.Kind == 20059 {
				return
			}
			if !trialChecked {
				if c.TrialLimiter != nil && !c.TrialLimiter.AllowFor(relayURL, authorPK) {
					dropSeenEvent()
					logger.Log("TRIAL_LIMITER", "Dropped Kind=%d event %s from relay=%s author=%s (rate-limited/quarantined)", ev.Kind, ev.ID[:min(8, len(ev.ID))], relayURL, authorPK[:min(8, len(authorPK))])
					return
				}
				persistSeenEvent()
			}
			peerPKHex := authorPK
			if isFromMe {
				peerPKHex = recipientTag
			}
			peerPKBytes, _ := hex.DecodeString(peerPKHex)
			var decErr error
			_ = c.WithPrivKey(func(priv []byte) error {
				decrypted, decErr = crypto.AEADDecrypt(priv, peerPKBytes, ev.Content, crypto.DefaultAEADDomain)
				return decErr
			})
			if decErr != nil {
				if c.TrialLimiter != nil {
					c.TrialLimiter.RecordFailureFor(relayURL, authorPK)
				}
				logger.Log("RX_DEC_ERR", "Kind=%d Peer=%s: %v", ev.Kind, peerPKHex[:min(8, len(peerPKHex))], decErr)
				return
			}
			if c.TrialLimiter != nil {
				c.TrialLimiter.RecordSuccessFor(relayURL, authorPK)
			}
			if unpadded, uErr := padding.UnpadPayload([]byte(decrypted)); uErr == nil {
				decrypted = string(unpadded)
			}
			if ev.Kind == models.KIND_EPHEMERAL_DM {
				ev.Tags = append(ev.Tags, []string{"ephemeral", "true"})
			}

			if isToMe {
				c.mu.RLock()
				burnOnRead := c.BurnOnReadMode
				c.mu.RUnlock()
				if burnOnRead {
					delEv := c.CreateEvent(5, "Burn on read", [][]string{{"e", ev.ID}, {"p", authorPK}})
					go c.BroadcastEvent(delEv)
				}
			}
		}

		if isToMe {
			c.mu.RLock()
			isBlocked := c.isAuthorBlockedLocked(authorPK, authorNick, "NETMAIL")
			isAuthorized := c.isAuthorizedDMSenderLocked(authorPK, ev.Tags)
			c.mu.RUnlock()
			if isBlocked {
				logger.Log("DM_BLOCKED", "Dropping direct message/call from blocked user: %s (%s)", authorNick, authorPK[:min(8, len(authorPK))])
				return
			}

			if !isAuthorized && (unwrapped || strings.Contains(decrypted, "p2p_chat") || strings.Contains(decrypted, "p2p_file_") || strings.Contains(decrypted, "VOICE_") || strings.Contains(decrypted, "P2P_CALL_")) {
				isAuthorized = true
				if authorPK != "" {
					c.mu.Lock()
					if c.ChatThreads == nil {
						c.ChatThreads = make(map[string][]*models.Message)
					}
					if c.ChatThreads[strings.ToLower(authorPK)] == nil {
						c.ChatThreads[strings.ToLower(authorPK)] = make([]*models.Message, 0)
					}
					c.mu.Unlock()
					if c.Storage != nil {
						c.Storage.SavePeer(authorPK, authorNick, "netmail")
					}
				}
			}
			if !isAuthorized {
				c.mu.Lock()
				if c.pendingUnauthorizedDMs == nil {
					c.pendingUnauthorizedDMs = make([]*pendingDMItem, 0)
				}
				if len(c.pendingUnauthorizedDMs) >= 100 {
					c.pendingUnauthorizedDMs = c.pendingUnauthorizedDMs[1:]
				}
				c.pendingUnauthorizedDMs = append(c.pendingUnauthorizedDMs, &pendingDMItem{
					ev:         ev,
					authorPK:   authorPK,
					authorNick: authorNick,
					decrypted:  decrypted,
					eventTime:  eventTime,
					receivedAt: clock.Unix(),
				})
				c.mu.Unlock()
				logger.Log("DM_UNAUTHORIZED_QUEUED", "Queued direct message from currently unauthorized user: %s (%s) for sync reconciliation", authorNick, authorPK[:min(8, len(authorPK))])
				time.AfterFunc(1500*time.Millisecond, func() {
					c.drainPendingUnauthorizedDMs()
				})
				return
			}
			c.TouchPeerActivityAt(authorPK, eventTime)

			// Voice Call Signaling & Capability Probing
			if strings.Contains(decrypted, "VOICE_") {
				var sigData map[string]interface{}
				if json.Unmarshal([]byte(decrypted), &sigData) == nil {
					action, _ := sigData["action"].(string)

					if action == "VOICE_CAPS_PROBE" {
						isTor, _ := sigData["is_tor"].(bool)
						torIso, _ := sigData["tor_isolated"].(bool)
						directUDP, _ := sigData["direct_udp"].(bool)
						if cn, ok := sigData["caller_nick"].(string); ok && cn != "" {
							authorNick = cn
						}
						c.RecordPeerCapabilities(authorPK, authorNick, isTor, torIso, directUDP)

						// Send back VOICE_CAPS_REPLY
						myIsTor := c.IsTorActive()
						replyMap := map[string]interface{}{
							"action":       "VOICE_CAPS_REPLY",
							"nick":         c.Nickname,
							"is_tor":       myIsTor,
							"tor_isolated": myIsTor,
							"direct_udp":   !myIsTor,
							"relays":       c.GetRelayLatencies(),
							"ts":           clock.Unix(),
						}
						replyBytes, _ := json.Marshal(replyMap)
						if targetPKBytes, err := hex.DecodeString(authorPK); err == nil && len(targetPKBytes) == 32 {
							_, _, _ = c.SendCallSignal(authorPK, targetPKBytes, replyBytes, "caps_reply", "", 30)
							logger.Log("PEER_CAPS_REPLY", "Sent capability reply via PQC Gift Wrap to <%s> (myIsTor=%v)", authorNick, myIsTor)
						}
						return
					} else if action == "VOICE_CAPS_REPLY" {
						isTor, _ := sigData["is_tor"].(bool)
						torIso, _ := sigData["tor_isolated"].(bool)
						directUDP, _ := sigData["direct_udp"].(bool)
						if pNick, ok := sigData["nick"].(string); ok && pNick != "" {
							authorNick = pNick
						}
						c.RecordPeerCapabilities(authorPK, authorNick, isTor, torIso, directUDP)
						logger.Log("PEER_CAPS_REPLY", "Received capability reply from <%s>: isTor=%v, torIso=%v, directUDP=%v", authorNick, isTor, torIso, directUDP)
						return
					}

					callID, _ := sigData["call_id"].(string)
					if callID == "" {
						callID = fmt.Sprintf("%s_%d", authorPK[:min(8, len(authorPK))], ev.CreatedAt)
					}
					now := clock.Unix()
					diff := now - ev.CreatedAt

					// Freshness check:
					// Kind 20004 is an ephemeral real-time Nostr stream event (never stored or replayed by relays).
					// Kind 1059 is stored on relays and may arrive late; enforce optional offer_ttl (clamped to [15, 120])
					// or narrow the legacy Kind 1059 live-ringing window to 50s.
					// Offers older than the live window (or beyond expiration) are recorded as missed calls in chat history.
					var offerTTL int64
					if rawTTL, ok := sigData["offer_ttl"].(float64); ok && rawTTL > 0 {
						offerTTL = int64(rawTTL)
						if offerTTL < 15 {
							offerTTL = 15
						} else if offerTTL > 120 {
							offerTTL = 120
						}
					}
					maxLiveAge := int64(120)
					if offerTTL > 0 {
						maxLiveAge = offerTTL
					} else if ev.Kind == models.KIND_GIFT_WRAP {
						maxLiveAge = 50
					}
					isLiveCallOffer := (ev.Kind == 20004 || ev.Kind == models.KIND_EPHEMERAL_DM || ev.Kind == models.KIND_GIFT_WRAP || unwrapped)
					isRecentCallOffer := (isLiveCallOffer && diff >= -120 && diff <= maxLiveAge) || (!isLiveCallOffer && (diff >= -120 && diff <= 25) && (ev.CreatedAt >= (c.StartTimestamp - 25)))

					for _, tag := range ev.Tags {
						if len(tag) >= 2 && tag[0] == "expiration" {
							if expVal, err := strconv.ParseInt(tag[1], 10, 64); err == nil {
								// For live ephemeral events, allow 60s clock skew margin
								if isLiveCallOffer {
									if now > (expVal + 60) {
										isRecentCallOffer = false
									}
								} else {
									if now > expVal {
										isRecentCallOffer = false
									}
								}
							}
						}
					}

					if cn, ok := sigData["caller_nick"].(string); ok && cn != "" {
						authorNick = cn
					} else if cn, ok := sigData["callee_nick"].(string); ok && cn != "" {
						authorNick = cn
					}
					authorNick = c.FormatDisplayNick(authorNick, authorPK)

					logger.Log("CALL_SIG", "Action=%s CallID=%s From=<%s> Mode=%v Diff=%ds MaxAge=%ds isRecent=%v", action, callID, authorNick, sigData["mode"], diff, maxLiveAge, isRecentCallOffer)

					if action == "VOICE_CALL_OFFER" {
						if sigCallerPK, ok := sigData["caller_pk"].(string); ok && sigCallerPK != "" {
							if !strings.EqualFold(sigCallerPK, authorPK) {
								logger.Log("CALL_OFFER_SPOOFED", "Dropping spoofed offer: sig caller_pk=%s != event pubkey=%s", sigCallerPK, authorPK)
								return
							}
						}
						if sigCalleePK, ok := sigData["callee_pk"].(string); ok && sigCalleePK != "" {
							if !strings.EqualFold(sigCalleePK, myPKHex) {
								logger.Log("CALL_OFFER_MISDIRECTED", "Dropping offer meant for %s (not me %s)", sigCalleePK, myPKHex)
								return
							}
						}
						modeStr, _ := sigData["mode"].(string)
						if !isRecentCallOffer {
							logger.Log("CALL_OFFER_STALE", "Dropping stale offer CallID=%s Diff=%ds (exceeds %ds live ringing window)", callID, diff, maxLiveAge)
							if ev.Kind == 4 || ev.Kind == models.KIND_GIFT_WRAP || unwrapped {
								c.recordCallEvent(callID, authorPK, authorNick, false, modeStr, "missed", "", ev.CreatedAt)
							}
						} else {
							c.mu.Lock()
							if c.recentHangups == nil {
								c.recentHangups = make(map[string]int64)
							}
							// 1. Check if this call was already hung up / rejected
							if hangupTs, exists := c.recentHangups[callID]; exists && (now-hangupTs) < 300 {
								logger.Log("CALL_OFFER_IGNORED", "CallID=%s was already hung up at %d", callID, hangupTs)
								c.mu.Unlock()
								return
							}
							if callID == "" {
								if hangupTs, exists := c.recentHangups["pk_"+authorPK]; exists && (now-hangupTs) < 20 {
									logger.Log("CALL_OFFER_IGNORED", "Call from peer <%s> ignored: hung up %ds ago", authorNick, now-hangupTs)
									c.mu.Unlock()
									return
								}
							}
							// 2. Check if already ringing for this call (deduplicate multiple relays) or preempt stale ringing offer from same peer
							if c.IncomingCall != nil {
								existingCallID, _ := c.IncomingCall["call_id"].(string)
								if existingCallID == callID {
									logger.Log("CALL_OFFER_DUPLICATE", "CallID=%s already ringing, skipping duplicate relay delivery", callID)
									c.mu.Unlock()
									return
								}
								existingCallerPK, _ := c.IncomingCall["caller_pk"].(string)
								existingCreatedAt, _ := c.IncomingCall["created_at"].(int64)
								if strings.EqualFold(existingCallerPK, authorPK) && ev.CreatedAt > existingCreatedAt {
									logger.Log("CALL_OFFER_PREEMPT", "Replacing stale IncomingCall CallID=%s (ts=%d) with newer CallID=%s (ts=%d) from <%s>", existingCallID, existingCreatedAt, callID, ev.CreatedAt, authorNick)
									c.IncomingCall = nil
								} else {
									logger.Log("CALL_OFFER_BUSY_RINGING", "Already ringing for CallID=%s, dropping CallID=%s from <%s>", existingCallID, callID, authorNick)
									c.mu.Unlock()
									return
								}
							}
							// 3. Check if user is busy with active call
							if c.ActiveCall != nil {
								activeCallID := ""
								if c.ActiveCallPeer != nil {
									activeCallID = c.ActiveCallPeer["call_id"]
								}
								if callID != "" && activeCallID != "" && activeCallID == callID {
									logger.Log("CALL_OFFER_DUPLICATE", "CallID=%s already active/accepted, skipping duplicate relay delivery", callID)
									c.mu.Unlock()
									return
								}
								// Self-healing: If existing call session has already stopped, OR if incoming call is a NEW call (different CallID) from the SAME peer,
								// cleanly tear down the stale session and accept the new incoming call!
								isSamePeer := (c.ActiveCallPeer != nil && strings.EqualFold(c.ActiveCallPeer["pk"], authorPK))
								if !c.ActiveCall.Running || isSamePeer {
									logger.Log("CALL_STALE_CLEANUP", "Tearing down stale active call (Running=%v, SamePeer=%v) for new CallID=%s from <%s>", c.ActiveCall.Running, isSamePeer, callID, authorNick)
									c.ActiveCall.Stop()
									c.ActiveCall = nil
									c.ActiveCallAnswered = false
									c.ActiveCallPeer = nil
								} else {
									peerNick := ""
									if c.ActiveCallPeer != nil {
										peerNick = c.ActiveCallPeer["nick"]
									}
									logger.Log("CALL_OFFER_BUSY", "Busy on active call with peer <%s>, dropping CallID=%s", peerNick, callID)
									c.mu.Unlock()
									return
								}
							}

							callerIsTor := false
							if cit, ok := sigData["caller_is_tor"].(bool); ok && cit {
								callerIsTor = true
							} else if it, ok := sigData["is_tor"].(bool); ok {
								callerIsTor = it
							} else if modeStr == "tor" || (sigData["onion"] != nil && sigData["onion"] != "") {
								callerIsTor = true
							}

							c.IncomingCall = map[string]interface{}{
								"call_id":         callID,
								"caller_nick":     authorNick,
								"caller_pk":       authorPK,
								"ip":              sigData["ip"],
								"port":            sigData["port"],
								"lan_ips":         sigData["lan_ips"],
								"lan_port":        sigData["lan_port"],
								"mode":            sigData["mode"],
								"onion":           sigData["onion"],
								"relays":          sigData["relays"],
								"primary_relay":   sigData["primary_relay"],
								"backup_relay":    sigData["backup_relay"],
								"caller_is_tor":   callerIsTor,
								"caller_has_opus": sigData["has_opus"],
								"caller_codec":    sigData["codec"],
								"pq_ek":           sigData["pq_ek"],
								"pq2_alg":         sigData["pq2_alg"],
								"pq2_ek":          sigData["pq2_ek"],
								"is_pqc":          sigData["pq_ek"] != nil && sigData["pq_ek"] != "",
								"ascii_video":     sigData["ascii_video"],
								"blind_voice_v1":  sigData["blind_voice_v1"],
								"time":            now,
								"created_at":      ev.CreatedAt,
							}
							c.mu.Unlock()

							c.recordCallEvent(callID, authorPK, authorNick, false, modeStr, "incoming_ringing", "", ev.CreatedAt)

							logger.Log("CALL_OFFER", "IncomingCall DIALOG TRIGGERED CallID=%s from <%s> mode=%v", callID, authorNick, sigData["mode"])
							c.SetStatus(fmt.Sprintf("📞 Incoming call from <%s>! [C/Y:Accept, H/N:Decline]", authorNick))
							if c.OnIncomingCall != nil {
								c.OnIncomingCall(authorNick, authorPK, fmt.Sprintf("%v", sigData["mode"]))
							}

							// Auto-answer if SoundTest EchoMode is enabled
							if c.EchoMode {
								logger.Log("ECHO_TEST", "Echo mode is ON! Auto-answering call from <%s>...", authorNick)
								go func() {
									time.Sleep(300 * time.Millisecond)
									c.AcceptIncomingCall()
								}()
							}

							// 4. Auto-expire incoming call notification after 45s if unanswered
							go func(cid, aPK, aNick, mStr string, cAt int64) {
								time.Sleep(45 * time.Second)
								c.mu.Lock()
								if c.IncomingCall != nil && c.IncomingCall["call_id"] == cid {
									c.IncomingCall = nil
									c.mu.Unlock()
									logger.Log("CALL_AUTO_EXPIRE", "CallID=%s auto-expired after 45s", cid)
									c.SetStatus("📞 Missed call (answer timeout expired)")
									c.recordCallEvent(cid, aPK, aNick, false, mStr, "missed", "", cAt)
									if c.OnCallHangup != nil {
										c.OnCallHangup()
									}
								} else {
									c.mu.Unlock()
								}
							}(callID, authorPK, authorNick, modeStr, ev.CreatedAt)
						}
					} else if action == "VOICE_CALL_ANSWER" {
						sendStaleAnswerHangup := func(cid string) {
							if cid == "" {
								return
							}
							if sigCalleePK, ok := sigData["callee_pk"].(string); ok && sigCalleePK != "" && !strings.EqualFold(sigCalleePK, authorPK) {
								return
							}
							if sigCallerPK, ok := sigData["caller_pk"].(string); ok && sigCallerPK != "" && !strings.EqualFold(sigCallerPK, myPKHex) {
								return
							}
							if c.recentHangups == nil {
								c.recentHangups = make(map[string]int64)
							}
							guardKey := "stale_ans_" + cid
							if _, already := c.recentHangups[guardKey]; already {
								return
							}
							c.recentHangups[guardKey] = now
							pRelay, _ := sigData["primary_relay"].(string)
							bRelay, _ := sigData["backup_relay"].(string)
							go func(tPK, tCID, mPK, pr, br string) {
								tPKBytes, err := hex.DecodeString(tPK)
								if err != nil || len(tPKBytes) != 32 {
									return
								}
								hPayload, _ := json.Marshal(map[string]interface{}{
									"action":    "VOICE_CALL_HANGUP",
									"call_id":   tCID,
									"peer_pk":   tPK,
									"sender_pk": mPK,
									"ts":        clock.Unix(),
								})
								_, _, _ = c.SendCallSignal(tPK, tPKBytes, hPayload, "hangup", tCID, 180, pr, br)
								logger.Log("CALL_STALE_ANSWER_HANGUP", "Sent auto-hangup for stale VOICE_CALL_ANSWER CallID=%s to <%s>", tCID, authorNick)
							}(authorPK, cid, myPKHex, pRelay, bRelay)
						}

						c.mu.Lock()
						logger.Log("CALL_ANSWER", "Answer received for CallID=%s from <%s>, ActiveCall=%v", callID, authorNick, c.ActiveCall != nil)

						if c.ActiveCall == nil || !c.ActiveCall.IsCaller || c.ActiveCallAnswered {
							logger.Log("CALL_ANSWER_IGNORED", "Ignoring unexpected/stale VOICE_CALL_ANSWER from <%s> (ActiveCall=%v, isCaller=%v, answered=%v)", authorNick, c.ActiveCall != nil, c.ActiveCall != nil && c.ActiveCall.IsCaller, c.ActiveCallAnswered)
							if c.ActiveCall == nil || !c.ActiveCall.IsCaller {
								if sigCallID, ok := sigData["call_id"].(string); ok && sigCallID != "" {
									sendStaleAnswerHangup(sigCallID)
								}
							}
							c.mu.Unlock()
							return
						}

						peerPK := ""
						if c.ActiveCallPeer != nil {
							peerPK = c.ActiveCallPeer["pk"]
						}
						if peerPK == "" && c.ActiveCall != nil {
							peerPK = c.ActiveCall.PeerPK
						}
						if peerPK != "" && !strings.EqualFold(peerPK, authorPK) {
							logger.Log("CALL_ANSWER_PEER_MISMATCH", "Ignoring VOICE_CALL_ANSWER from unexpected peer <%s> (expected %s)", authorPK, peerPK)
							c.mu.Unlock()
							return
						}

						if sigCalleePK, ok := sigData["callee_pk"].(string); ok && sigCalleePK != "" {
							if !strings.EqualFold(sigCalleePK, authorPK) {
								logger.Log("CALL_ANSWER_SPOOFED", "Dropping spoofed answer: sig callee_pk=%s != event pubkey=%s", sigCalleePK, authorPK)
								c.mu.Unlock()
								return
							}
						}
						if sigCallerPK, ok := sigData["caller_pk"].(string); ok && sigCallerPK != "" {
							if !strings.EqualFold(sigCallerPK, myPKHex) {
								logger.Log("CALL_ANSWER_MISDIRECTED", "Dropping answer meant for caller %s (not me %s)", sigCallerPK, myPKHex)
								c.mu.Unlock()
								return
							}
						}

						if sigCallID, ok := sigData["call_id"].(string); ok && sigCallID != "" {
							if c.currentCallID != "" && c.currentCallID != sigCallID {
								logger.Log("CALL_ANSWER_MISMATCH", "Ignoring VOICE_CALL_ANSWER with mismatched CallID=%s (expected %s)", sigCallID, c.currentCallID)
								sendStaleAnswerHangup(sigCallID)
								c.mu.Unlock()
								return
							}
						}

						if !c.ActiveCall.StartTime.IsZero() && ev.CreatedAt < (c.ActiveCall.StartTime.Unix()-45) {
							logger.Log("CALL_ANSWER_STALE", "Dropping stale VOICE_CALL_ANSWER created at %d before active call started at %d", ev.CreatedAt, c.ActiveCall.StartTime.Unix())
							c.mu.Unlock()
							return
						}

						c.pendingOfferCallID = ""
						c.pendingOfferEph = nil
						c.pendingOfferPrimary = ""
						c.pendingOfferBackup = ""

						var primaryRelay, backupRelay string
						if pr, ok := sigData["primary_relay"].(string); ok {
							primaryRelay = pr
						}
						if br, ok := sigData["backup_relay"].(string); ok {
							backupRelay = br
						}
						if primaryRelay == "" || !IsVoiceStreamingSupported(primaryRelay) || IsVoiceRelayBanned(primaryRelay) {
							p, b := c.selectBestStreamingVoiceRelaysLocked()
							if p != "" && IsVoiceStreamingSupported(p) {
								logger.Log("CALL_ROUTE_SANITIZE", "Overriding unsupported primary relay [%s] with [%s]", primaryRelay, p)
								primaryRelay = p
								if backupRelay == "" || !IsVoiceStreamingSupported(backupRelay) || IsVoiceRelayBanned(backupRelay) {
									backupRelay = b
								}
							} else {
								vRelays := models.GetDefaultVoiceRelays()
								if len(vRelays) >= 2 {
									primaryRelay = vRelays[0]
									backupRelay = vRelays[1]
								} else if len(vRelays) == 1 {
									primaryRelay = vRelays[0]
								} else {
									primaryRelay = "wss://relay.snort.social"
									backupRelay = "wss://purplerelay.com"
								}
							}
						}
						if backupRelay != "" && (!IsVoiceStreamingSupported(backupRelay) || IsVoiceRelayBanned(backupRelay)) {
							vRelays := models.GetDefaultVoiceRelays()
							if len(vRelays) >= 2 && vRelays[1] != primaryRelay {
								backupRelay = vRelays[1]
							} else if len(vRelays) >= 1 && vRelays[0] != primaryRelay {
								backupRelay = vRelays[0]
							} else {
								backupRelay = "wss://purplerelay.com"
							}
						}
						var activeSession *voice.VoiceStreamSession
						var startTS int64
						modeStr := "direct"
						if c.ActiveCall != nil {
							c.ActiveCallAnswered = true
							c.ActiveCall.IsAnswered = true
							c.ActiveCall.FlushBuffersOnAnswer()

							peerASCII, _ := sigData["ascii_video"].(bool)
							c.ActiveCall.SetPeerASCIIVideo(peerASCII)
							if c.ActiveCallPeer != nil && peerASCII {
								c.ActiveCallPeer["ascii_video"] = "true"
							}

							ansMode, _ := sigData["mode"].(string)
							if ansMode == "" {
								ansMode = c.ActiveCall.Mode
							}

							// Asymmetric Tor / Direct fallback: Caller offered "tor" or "direct", but Callee answered in "relay"
							if (c.ActiveCall.Mode == "tor" || c.ActiveCall.Mode == "direct") && ansMode == "relay" {
								logger.Log("CALL_MODE_FALLBACK", "Caller offered %s mode, but Callee answered in Relay mode. Switching Caller session to Relay in-place.", c.ActiveCall.Mode)
								authorPKCopy := authorPK
								broadcastFn := func(b64Ciphertext string) error {
									primary := ""
									backup := ""
									dual := ""
									if c.ActiveCall != nil {
										c.ActiveCall.RLock()
										primary = c.ActiveCall.PrimaryRelay
										backup = c.ActiveCall.BackupRelay
										if time.Now().Before(c.ActiveCall.MigrationDualStreamUntil) {
											dual = c.ActiveCall.OldPrimaryRelay
										}
										c.ActiveCall.RUnlock()
									}

									cName := "opus"
									netType := "clearnet"
									if c.ActiveCall != nil {
										c.ActiveCall.RLock()
										if c.ActiveCall.DynamicCodec != "" {
											cName = c.ActiveCall.DynamicCodec
										}
										if c.ActiveCall.IsTor || c.IsTorActive() {
											netType = "tor"
										}
										c.ActiveCall.RUnlock()
									}
									tags := [][]string{
										{"p", authorPKCopy},
										{"from", myPKHex},
										{"net", netType},
										{"c", cName},
									}
									if primary != "" && backup != "" {
										tags = append(tags, []string{"route", primary, backup})
									}
									ev := c.CreateEvent(20006, b64Ciphertext, tags)
									if c.ActiveCall != nil {
										c.SendAudioEvent(ev, primary, backup, dual)
									}
									return nil
								}
								c.ActiveCall.SwitchToRelayMode(primaryRelay, backupRelay, broadcastFn)
							}

							calleeIsTor := false
							if it, ok := sigData["is_tor"].(bool); ok && it {
								calleeIsTor = true
							} else if it2, ok := sigData["callee_is_tor"].(bool); ok && it2 {
								calleeIsTor = true
							} else if ansMode == "tor" {
								calleeIsTor = true
							}

							activeSession = c.ActiveCall
							modeStr = c.ActiveCall.Mode

							// Post-Quantum Hybrid Secret Decapsulation (v1 ML-KEM-768 or v2 Triple-Hybrid ML-KEM-768 + HQC-128)
							pqCTHex, _ := sigData["pq_ct"].(string)
							pq2Alg, _ := sigData["pq2_alg"].(string)
							pq2CTB64, _ := sigData["pq2_ct"].(string)
							if pqCTHex != "" && c.activeCallPQDecapKey != nil {
								if ctBytes, err := hex.DecodeString(pqCTHex); err == nil && len(ctBytes) == crypto.PQCiphertextSize768 {
									if pqSecret, err := crypto.DecapsulatePQ(c.activeCallPQDecapKey, ctBytes); err == nil {
										callerPKBytes, _ := hex.DecodeString(authorPK)
										var classicSecret []byte
										_ = c.WithPrivKey(func(priv []byte) error {
											classicSecret, _ = crypto.GetSharedSecret(priv, callerPKBytes)
											return nil
										})
										var hybridSecret []byte
										var hErr error
										usedPQ2 := false
										if pq2CTB64 != "" && crypto.IsSupportedPQ2Alg(pq2Alg) && c.activeCallPQ2DecapKey != nil {
											if ct2Bytes, err2 := crypto.DecodePQ2CiphertextBase64(pq2Alg, pq2CTB64); err2 == nil {
												if pq2Secret, err2 := crypto.DecapsulatePQ2(c.activeCallPQ2DecapKey, pq2Alg, ct2Bytes); err2 == nil {
													hybridSecret, hErr = crypto.DeriveTripleHybridSecret(classicSecret, pqSecret, pq2Secret, ctBytes, ct2Bytes, nil, "nostr-golded-voice-pqc-v2|"+pq2Alg)
													usedPQ2 = (hErr == nil)
												}
											}
										}
										if !usedPQ2 && pq2CTB64 == "" {
											hybridSecret, hErr = crypto.DeriveHybridSecret(classicSecret, pqSecret, nil, "nostr-golded-voice-pqc-v1")
										}
										if hErr == nil && len(hybridSecret) == 32 {
											_ = c.ActiveCall.UpdateSharedKey(hybridSecret, true)
											if c.ActiveCallPeer != nil {
												c.ActiveCallPeer["is_pqc"] = "true"
												if usedPQ2 {
													c.ActiveCallPeer["pq2_alg"] = pq2Alg
												}
											}
											if c.activeCallPQ2DecapKey != nil {
												c.activeCallPQ2DecapKey.Destroy()
												c.activeCallPQ2DecapKey = nil
											}
											logger.Log("CALL_PQC", "Caller successfully derived PQC call secret (triple=%v) for CallID=%s", usedPQ2, callID)
										}
									}
								}
							}

							if c.ActiveCallPeer != nil {
								c.ActiveCallPeer["mode"] = modeStr
								c.ActiveCallPeer["primary_relay"] = primaryRelay
								c.ActiveCallPeer["backup_relay"] = backupRelay
								c.ActiveCallPeer["is_peer_tor"] = fmt.Sprintf("%v", calleeIsTor)
								if sts, ok := c.ActiveCallPeer["start_ts"]; ok {
									startTS, _ = strconv.ParseInt(sts, 10, 64)
								}
							}
							if c.ActiveCall != nil {
								calleeHasOpus := true
								if ho, ok := sigData["has_opus"].(bool); ok {
									calleeHasOpus = ho
								} else if cdc, ok := sigData["codec"].(string); ok && cdc == "adpcm" {
									calleeHasOpus = false
								}
								isLocalTor := c.IsTorActive()
								bothInTor := isLocalTor && calleeIsTor
								if bothInTor {
									c.ActiveCall.Lock()
									c.ActiveCall.IsTor = true
									c.ActiveCall.DynamicCodec = "codec2"
									c.ActiveCall.ConstrainedUntil = time.Now().Add(24 * time.Hour)
									c.ActiveCall.SimulcastEnabled = false
									c.ActiveCall.Unlock()
									logger.Log("TOR_CALL", "Both peers on Tor (E2E Tor) -> switched local caller TX encoder to Codec2 1200 bps")
								} else if !calleeHasOpus || !voice.HasOpusSupport() {
									c.ActiveCall.Lock()
									c.ActiveCall.DynamicCodec = "adpcm"
									c.ActiveCall.SimulcastEnabled = false
									if isLocalTor || calleeIsTor {
										c.ActiveCall.IsTor = true
									}
									c.ActiveCall.Unlock()
									logger.Log("CALL_CODEC", "Peer does not support Opus (Mobile/Android) -> switched local TX encoder to ADPCM")
								} else if calleeIsTor || isLocalTor {
									c.ActiveCall.Lock()
									c.ActiveCall.IsTor = true
									c.ActiveCall.DynamicCodec = "opus"
									c.ActiveCall.SimulcastEnabled = false
									c.ActiveCall.Unlock()
									logger.Log("TOR_CALL", "Heterogeneous call (calleeTor=%v, localTor=%v) -> maintaining Opus 16kHz with Tor jitter cushion", calleeIsTor, isLocalTor)
								}
								if c.ActiveCall.Mode == "relay" {
									peerBlindVoice, _ := sigData["blind_voice_v1"].(bool)
									if peerBlindVoice {
										c.ActiveCall.RLock()
										sk := append([]byte(nil), c.ActiveCall.SharedKey...)
										c.ActiveCall.RUnlock()
										c.ActiveCall.SetBlindTopic(voice.ComputeCallBlindTopic(sk))
									}
									c.ActiveCall.Lock()
									c.ActiveCall.PrimaryRelay = primaryRelay
									c.ActiveCall.BackupRelay = backupRelay
									c.ActiveCall.Unlock()
									go c.EnsureRelayConnected(primaryRelay)
									go c.EnsureRelayConnected(backupRelay)
									go c.SubscribeVoiceP2P(myPKHex, primaryRelay, backupRelay)
									logger.Log("CALL_ROUTE", "Caller established fast relay route: Primary=%s Backup=%s", primaryRelay, backupRelay)
								}
							}
							var targetIP string
							var targetPort, targetLANPort int
							if ip, ok := sigData["ip"].(string); ok && ip != "" {
								targetIP = ip
							}
							if pt, ok := sigData["port"].(float64); ok {
								targetPort = int(pt)
							} else if pt, ok := sigData["port"].(int); ok {
								targetPort = pt
							}
							if pt, ok := sigData["lan_port"].(float64); ok {
								targetLANPort = int(pt)
							} else if pt, ok := sigData["lan_port"].(int); ok {
								targetLANPort = pt
							}
							var targetLANIPs []string
							if rawList, ok := sigData["lan_ips"].([]interface{}); ok {
								for _, item := range rawList {
									if s, ok := item.(string); ok && s != "" {
										targetLANIPs = append(targetLANIPs, s)
									}
								}
							} else if strList, ok := sigData["lan_ips"].([]string); ok {
								targetLANIPs = append(targetLANIPs, strList...)
							}
							if c.ActiveCall.Mode == "direct" {
								c.ActiveCall.AddCandidates(targetIP, targetPort, targetLANPort, targetLANIPs)
								c.ActiveCall.TriggerHolePunchBurst()
								logger.Log("CALL_ANSWER_UDP", "Callee candidates: target=%s:%d, LAN: %v:%d", targetIP, targetPort, targetLANIPs, targetLANPort)
							} else if targetIP != "" && targetPort > 0 {
								c.ActiveCall.SetTarget(targetIP, targetPort)
							}
						}
						c.mu.Unlock()

						if startTS == 0 {
							startTS = ev.CreatedAt
						}
						c.recordCallEvent(callID, authorPK, authorNick, true, modeStr, "connected", "", startTS)

						if primaryRelay != "" {
							go c.EnsureRelayConnected(primaryRelay)
						}

						if activeSession != nil && activeSession.Mode == "relay" {
							go c.startDynamicRelayEvaluator(activeSession, authorPK, authorNick, callID, sigData["relays"])
						}

						// Send explicit Relay Route Sync ACK to Callee
						authorPKBytes, _ := hex.DecodeString(authorPK)
						syncPayload, _ := json.Marshal(map[string]interface{}{
							"action":         "VOICE_CALL_RELAY_SYNC",
							"call_id":        callID,
							"selected_relay": primaryRelay,
							"backup_relay":   backupRelay,
							"ts":             clock.Unix(),
						})
						_, _, _ = c.SendCallSignal(authorPK, authorPKBytes, syncPayload, "relay_sync", callID, 30, primaryRelay, backupRelay)
						logger.Log("CALL_RELAY_SYNC_TX", "Sent relay sync confirmation via PQC Gift Wrap to <%s>: Primary=%s Backup=%s", authorNick, primaryRelay, backupRelay)

						relayDesc := ""
						if c.ActiveCall != nil && c.ActiveCall.Mode == "relay" {
							if primaryRelay != "" {
								relayDesc = fmt.Sprintf(" [🌐 Relay: %s]", primaryRelay)
							} else {
								relayDesc = " [🌐 Relays: Broadcast]"
							}
						}
						c.SetStatus(fmt.Sprintf("🎙️ Call answered by <%s>!%s", authorNick, relayDesc))
						if c.OnCallAnswered != nil {
							c.OnCallAnswered(authorNick)
						}
					} else if action == "VOICE_CALL_RELAY_SYNC" {
						selectedRelay, _ := sigData["selected_relay"].(string)
						backupRelay, _ := sigData["backup_relay"].(string)
						if selectedRelay != "" && (!IsVoiceStreamingSupported(selectedRelay) || IsVoiceRelayBanned(selectedRelay)) {
							selectedRelay = "wss://relay.snort.social"
						}
						if backupRelay != "" && (!IsVoiceStreamingSupported(backupRelay) || IsVoiceRelayBanned(backupRelay)) {
							backupRelay = "wss://purplerelay.com"
						}
						logger.Log("CALL_RELAY_SYNC_RX", "Caller <%s> confirmed relay route: Primary=%s Backup=%s", authorNick, selectedRelay, backupRelay)
						c.mu.Lock()
						if c.ActiveCall != nil && c.ActiveCall.Mode == "relay" {
							c.ActiveCall.SetRelayRoute(selectedRelay, backupRelay)
						}
						if c.ActiveCallPeer != nil {
							c.ActiveCallPeer["primary_relay"] = selectedRelay
							c.ActiveCallPeer["backup_relay"] = backupRelay
						}
						c.mu.Unlock()

						if selectedRelay != "" {
							go c.EnsureRelayConnected(selectedRelay)
						}
						if backupRelay != "" {
							go c.EnsureRelayConnected(backupRelay)
						}
						go c.SubscribeVoiceP2P(myPKHex, selectedRelay, backupRelay)

						relayDesc := "Broadcast"
						if selectedRelay != "" {
							relayDesc = selectedRelay
						}
						c.SetStatus(fmt.Sprintf("🎙️ Relay channel confirmed: [%s] with <%s>", relayDesc, authorNick))
						if c.OnCallRelayChanged != nil && selectedRelay != "" {
							c.OnCallRelayChanged(selectedRelay)
						}
					} else if action == "VOICE_CALL_ROUTE_MIGRATE" {
						newPrimary, _ := sigData["new_primary"].(string)
						backupRelay, _ := sigData["backup_relay"].(string)
						oldPrimary, _ := sigData["old_primary"].(string)
						bannedRelay, _ := sigData["banned_relay"].(string)
						logger.Log("CALL_ROUTE_MIGRATE_RX", "Peer <%s> requested route migration: NewPrimary=%s Backup=%s OldPrimary=%s Banned=%s", authorNick, newPrimary, backupRelay, oldPrimary, bannedRelay)

						if bannedRelay != "" {
							MarkVoiceRelayBanned(bannedRelay, "synced from peer migration")
						}

						if backupRelay != "" && (!IsVoiceStreamingSupported(backupRelay) || IsVoiceRelayBanned(backupRelay)) {
							backupRelay = "wss://purplerelay.com"
						}

						if newPrimary == "" || !IsVoiceStreamingSupported(newPrimary) || IsVoiceRelayBanned(newPrimary) {
							logger.Log("CALL_ROUTE_MIGRATE_REJECT", "Rejecting migration to unsupported/banned relay [%s] from peer <%s>", newPrimary, authorNick)
							return
						}

						c.mu.Lock()
						if c.ActiveCall != nil && c.ActiveCall.Mode == "relay" {
							c.ActiveCall.SetRelayRoute(newPrimary, backupRelay)
						}
						if c.ActiveCallPeer != nil {
							c.ActiveCallPeer["primary_relay"] = newPrimary
							c.ActiveCallPeer["backup_relay"] = backupRelay
						}
						c.mu.Unlock()

						if newPrimary != "" {
							go c.EnsureRelayConnected(newPrimary)
						}
						if backupRelay != "" {
							go c.EnsureRelayConnected(backupRelay)
						}
						go c.SubscribeVoiceP2P(myPKHex, newPrimary, backupRelay)

						// Respond with ACK (multi-burst to ensure initiator receives it)
						if hexAuthor, err := crypto.ParseNostrAddress(authorPK); err == nil && hexAuthor != "" {
							authorPK = hexAuthor
						}
						authorPKBytes, err := hex.DecodeString(authorPK)
						if err == nil && len(authorPKBytes) == 32 {
							ackPayload, _ := json.Marshal(map[string]interface{}{
								"action":         "VOICE_CALL_ROUTE_MIGRATE_ACK",
								"call_id":        callID,
								"selected_relay": newPrimary,
								"backup_relay":   backupRelay,
								"ts":             clock.Unix(),
							})
							_, _, _ = c.SendCallSignal(authorPK, authorPKBytes, ackPayload, "route_migrate_ack", callID, 120, newPrimary, backupRelay, oldPrimary)
							time.AfterFunc(200*time.Millisecond, func() {
								_, _, _ = c.SendCallSignal(authorPK, authorPKBytes, ackPayload, "route_migrate_ack", callID, 120, newPrimary, backupRelay, oldPrimary)
							})
						}
						c.SetStatus(fmt.Sprintf("🔄 Route switched to relay [%s]", newPrimary))
						if c.OnCallRelayChanged != nil {
							c.OnCallRelayChanged(newPrimary)
						}
					} else if action == "VOICE_CALL_ROUTE_MIGRATE_ACK" {
						selectedRelay, _ := sigData["selected_relay"].(string)
						logger.Log("CALL_ROUTE_MIGRATE_ACK", "Peer <%s> acknowledged route migration to [%s]", authorNick, selectedRelay)
						c.mu.RLock()
						if c.ActiveCall != nil {
							c.ActiveCall.Lock()
							c.ActiveCall.MigrationAcked = true
							c.ActiveCall.Unlock()
						}
						c.mu.RUnlock()
						if c.OnCallRelayChanged != nil && selectedRelay != "" {
							c.OnCallRelayChanged(selectedRelay)
						}
					} else if action == "VOICE_CALL_CODEC" {
						// Remote peer toggled the manual Codec2 (Codec2) mode: mirror it locally
						// so both parties always use the same codec bilaterally.
						codecName, _ := sigData["codec"].(string)
						forced, _ := sigData["forced"].(bool)
						if !forced && codecName == "codec2" {
							forced = true
						}
						c.mu.RLock()
						activeCall := c.ActiveCall
						activeCallID := ""
						activePeerPK := ""
						if c.ActiveCallPeer != nil {
							activeCallID = c.ActiveCallPeer["call_id"]
							activePeerPK = c.ActiveCallPeer["pk"]
						}
						c.mu.RUnlock()
						peerMatches := activePeerPK == "" || strings.EqualFold(activePeerPK, authorPK)
						idMatches := callID == "" || activeCallID == "" || activeCallID == callID
						if activeCall != nil && peerMatches && idMatches {
							activeCall.SetForcedCodec(forced)
							logger.Log("VOICE_CODEC_SYNC", "Peer <%s> %s Codec2 mode (codec=%s) -> synchronized local TX", authorNick, map[bool]string{true: "enabled", false: "disabled"}[forced], codecName)
							if forced {
								c.SetStatus(fmt.Sprintf("📻 Peer <%s> enabled Codec2 (1.2k) mode", authorNick))
							} else {
								c.SetStatus(fmt.Sprintf("🎙️ Peer <%s> disabled Codec2 mode -> back to Opus HD", authorNick))
							}
						} else {
							logger.Log("VOICE_CODEC_SYNC", "Ignoring codec sync from <%s> (no matching active call)", authorNick)
						}
					} else if action == "VOICE_CALL_REJECT" || action == "VOICE_CALL_HANGUP" {
						logger.Log("CALL_HANGUP", "Action=%s CallID=%s From=<%s> EvTime=%d Kind=%d isRecent=%v", action, callID, authorNick, ev.CreatedAt, ev.Kind, isRecentCallOffer)
						c.mu.Lock()
						if c.recentHangups == nil {
							c.recentHangups = make(map[string]int64)
						}
						if callID != "" {
							c.recentHangups[callID] = now
							// Prune old entries if cache grows
							if len(c.recentHangups) > 100 {
								for k, v := range c.recentHangups {
									if now-v > 300 {
										delete(c.recentHangups, k)
									}
								}
							}
						}
						if authorPK != "" {
							c.recentHangups["pk_"+authorPK] = now
						}
						wasIncomingCall := false
						var incCreatedAt int64
						modeStr := "direct"
						if m, ok := sigData["mode"].(string); ok && m != "" {
							modeStr = m
						}
						if c.IncomingCall != nil {
							incCreatedAt, _ = c.IncomingCall["created_at"].(int64)
							incCallID, _ := c.IncomingCall["call_id"].(string)
							incCallerPK, _ := c.IncomingCall["caller_pk"].(string)
							if m, ok := c.IncomingCall["mode"].(string); ok && m != "" {
								modeStr = m
							}

							// Only wipe if hangup is for this specific call or peer and created reasonably around the call offer
							if ((callID != "" && incCallID == callID) || (callID == "" && strings.EqualFold(incCallerPK, authorPK))) && (incCreatedAt == 0 || ev.CreatedAt >= (incCreatedAt-10)) {
								c.IncomingCall = nil
								wasIncomingCall = true
							}
						}
						wasActiveCall := false
						wasAnswered := c.ActiveCallAnswered || (c.ActiveCall != nil && c.ActiveCall.IsAnswered)
						durStr := ""
						isCaller := true
						var startTS int64
						if c.ActiveCall != nil {
							activeCallID := ""
							activePeerPK := ""
							if c.ActiveCallPeer != nil {
								activeCallID = c.ActiveCallPeer["call_id"]
								activePeerPK = c.ActiveCallPeer["pk"]
							}

							// ONLY drop active call if peer PK matches AND (CallID matches or callID is empty) AND event was created during/after this call started!
							peerMatches := (activePeerPK == "" || strings.EqualFold(activePeerPK, authorPK))
							idMatches := (callID != "" && activeCallID != "" && activeCallID == callID) || (callID == "")
							callMatches := peerMatches && idMatches
							exactCallIDMatch := (callID != "" && activeCallID != "" && activeCallID == callID)
							callFresh := exactCallIDMatch || c.ActiveCall.StartTime.IsZero() || ev.CreatedAt >= (c.ActiveCall.StartTime.Unix()-70)

							if callMatches && callFresh {
								wasActiveCall = true
								durStr = c.ActiveCall.GetDurationStr()
								modeStr = c.ActiveCall.Mode
								c.ActiveCallAnswered = false
								c.ActiveCall.Stop()
								c.ActiveCall = nil
								go c.UnsubscribeVoiceP2P(myPKHex)

								if c.ActiveCallPeer != nil {
									isCaller = (c.ActiveCallPeer["is_caller"] == "true")
									if sts, ok := c.ActiveCallPeer["start_ts"]; ok {
										startTS, _ = strconv.ParseInt(sts, 10, 64)
									}
									if m, ok := c.ActiveCallPeer["mode"]; ok && m != "" {
										modeStr = m
									}
									c.ActiveCallPeer = nil
								}
							} else {
								logger.Log("CALL_HANGUP_IGNORED", "Ignoring stale/mismatched hangup for CallID=%s from <%s> (ActiveCallID=%s, fresh=%v)", callID, authorNick, activeCallID, callFresh)
							}
						}
						c.mu.Unlock()

						if startTS == 0 {
							if incCreatedAt != 0 {
								startTS = incCreatedAt
							} else {
								startTS = ev.CreatedAt
							}
						}

						if action == "VOICE_CALL_REJECT" {
							if wasActiveCall || wasIncomingCall {
								c.recordCallEvent(callID, authorPK, authorNick, true, modeStr, "rejected_by_peer", "", startTS)
							}
						} else if action == "VOICE_CALL_HANGUP" {
							if wasActiveCall {
								if wasAnswered {
									c.recordCallEvent(callID, authorPK, authorNick, isCaller, modeStr, "completed", durStr, startTS)
								} else {
									if isCaller {
										c.recordCallEvent(callID, authorPK, authorNick, isCaller, modeStr, "cancelled", "", startTS)
									} else {
										c.recordCallEvent(callID, authorPK, authorNick, isCaller, modeStr, "missed", "", startTS)
									}
								}
							} else if wasIncomingCall {
								c.recordCallEvent(callID, authorPK, authorNick, false, modeStr, "missed", "", startTS)
							} else if ev.Kind == 4 && (wasActiveCall || wasIncomingCall) {
								// Replayed past hangup event
								c.recordCallEvent(callID, authorPK, authorNick, false, modeStr, "completed", "", startTS)
							}
						}

						if wasActiveCall || wasIncomingCall {
							c.SetStatus(fmt.Sprintf("📞 Peer <%s> ended the call", authorNick))
							if c.OnCallHangup != nil {
								c.OnCallHangup()
							}
						}
					}
				}
				return
			}

			// Regular Encrypted DM / P2P Chat / File Transfer
			isLive := (ev.Kind == 20004)
			if unpadded, uErr := padding.UnpadPayload([]byte(decrypted)); uErr == nil {
				decrypted = string(unpadded)
			}
			msgBody := decrypted
			var pData map[string]interface{}
			if strings.HasPrefix(strings.TrimSpace(decrypted), "{") {
				if json.Unmarshal([]byte(decrypted), &pData) == nil {
					if pData["p2p_file_accept"] == true {
						sessID, _ := pData["session_id"].(string)
						c.mu.Lock()
						sender := c.RelaySenders[sessID]
						if sender == nil {
							// Reconstruct RelaySenderSession from outItem if available
							for _, it := range c.TransfersList {
								if it.ID == sessID && it.FilePath != "" && it.Offer != nil {
									keyBytes, _ := hex.DecodeString(it.Offer.KeyHex)
									targetPK := authorPK
									targetPKBytes, _ := hex.DecodeString(targetPK)
									blindTopic := it.Offer.BlindTopic
									bFn := func(chunkJSON string) error {
										if blindTopic != "" {
											chunkKey := p2pfile.DeriveRelayChunkKey(keyBytes)
											encChunk, err := crypto.EncryptPayloadGCM(chunkKey, []byte(chunkJSON))
											if err != nil {
												return err
											}
											tags := [][]string{{"t", blindTopic}}
											evChunk := c.CreateEphemeralEvent(20005, encChunk, tags)
											return c.BroadcastChunkSync(evChunk)
										}
										var encChunk string
										var err error
										_ = c.WithPrivKey(func(priv []byte) error {
											encChunk, err = crypto.AEADEncrypt(priv, targetPKBytes, chunkJSON, crypto.DefaultAEADDomain)
											return err
										})
										if err != nil {
											return err
										}
										tags := [][]string{
											{"p", targetPK},
											{"file_signal", "chunk"},
											{"session_id", it.Offer.SessionID},
										}
										evChunk := c.CreateEvent(20005, encChunk, tags)
										return c.BroadcastChunkSync(evChunk)
									}
									onProg := func(p p2pfile.FileTransferProgress) {
										c.mu.Lock()
										c.LatestFileProgress = &p
										it.BytesDone = p.BytesDone
										it.Percent = p.Percent
										it.Speed = p.SpeedBytesSec
										if p.IsComplete {
											it.Status = p2pfile.StatusCompleted
										} else if p.IsError {
											it.Status = p2pfile.StatusError
											it.ErrorMsg = p.ErrorMsg
										}
										c.mu.Unlock()
									}
									if s, err := p2pfile.NewRelaySenderSession(it.FilePath, it.Offer, keyBytes, bFn, onProg); err == nil {
										sender = s
										c.RelaySenders[sessID] = s
									}
									break
								}
							}
						}
						directActive := false
						for _, it := range c.TransfersList {
							if it.ID == sessID && it.Session != nil && it.Session.Conn != nil {
								directActive = true
								break
							}
						}
						c.mu.Unlock()

						if directActive {
							c.SetStatus(fmt.Sprintf("⚡ Peer <%s> connected via Direct P2P! Transferring directly...", authorNick))
						} else if sender != nil {
							sender.Start()
							c.SetStatus(fmt.Sprintf("⚡ Peer <%s> accepted the file! Starting transfer...", authorNick))
						}
						return
					}
					if pData["media_relay_request"] == true {
						c.handleMediaRelayRequest(authorPK, pData)
						return
					}
					if pData["media_relay_ready"] == true {
						c.handleMediaRelayReady(authorPK, pData)
						return
					}
					if pData["p2p_file_complete"] == true {
						sessID, _ := pData["session_id"].(string)
						c.mu.Lock()
						offerID := fmt.Sprintf("file_sess_%s", sessID)
						for _, m := range c.ChatThreads[authorPK] {
							if m.ID == offerID {
								m.Body = strings.Replace(m.Body, "Waiting for confirmation...", "✅ Delivered to recipient", 1)
								m.Body = strings.Replace(m.Body, "Waiting for recipient connection...", "✅ Delivered to recipient", 1)
								break
							}
						}
						for _, it := range c.TransfersList {
							if it.ID == sessID {
								it.Status = p2pfile.StatusCompleted
								it.Percent = 100
								it.BytesDone = it.FileSize
								break
							}
						}
						c.mu.Unlock()
						c.SetStatus(fmt.Sprintf("✅ Recipient <%s> successfully received the file!", authorNick))
						return
					}
					if pData["p2p_file_retry_request"] == true {
						sessID, _ := pData["session_id"].(string)
						var missing []int
						if rawMissing, ok := pData["missing_chunks"].([]interface{}); ok {
							for _, v := range rawMissing {
								if idx, ok := v.(float64); ok {
									missing = append(missing, int(idx))
								}
							}
						}
						c.mu.Lock()
						sender := c.RelaySenders[sessID]
						if sender == nil {
							cleanID := strings.TrimPrefix(sessID, "file_sess_")
							sender = c.RelaySenders[cleanID]
						}
						if sender == nil {
							for _, it := range c.TransfersList {
								if (it.ID == sessID || strings.TrimPrefix(it.ID, "file_sess_") == sessID) && it.FilePath != "" && it.Offer != nil {
									keyBytes, _ := hex.DecodeString(it.Offer.KeyHex)
									targetPK := authorPK
									targetPKBytes, _ := hex.DecodeString(targetPK)
									bFn := func(chunkJSON string) error {
										var encChunk string
										var err error
										_ = c.WithPrivKey(func(priv []byte) error {
											encChunk, err = crypto.AEADEncrypt(priv, targetPKBytes, chunkJSON, crypto.DefaultAEADDomain)
											return err
										})
										if err != nil {
											return err
										}
										tags := [][]string{
											{"p", targetPK},
											{"file_signal", "chunk"},
											{"session_id", it.Offer.SessionID},
										}
										evChunk := c.CreateEvent(20005, encChunk, tags)
										return c.BroadcastChunkSync(evChunk)
									}
									onProg := func(p p2pfile.FileTransferProgress) {
										c.mu.Lock()
										c.LatestFileProgress = &p
										it.BytesDone = p.BytesDone
										it.Percent = p.Percent
										it.Speed = p.SpeedBytesSec
										if p.IsComplete {
											it.Status = p2pfile.StatusCompleted
										} else if p.IsError {
											it.Status = p2pfile.StatusError
											it.ErrorMsg = p.ErrorMsg
										}
										c.mu.Unlock()
										if c.OnFileTransferProgress != nil {
											cb := c.OnFileTransferProgress
											go cb(&p)
										}
									}
									if s, err := p2pfile.NewRelaySenderSession(it.FilePath, it.Offer, keyBytes, bFn, onProg); err == nil {
										sender = s
										c.RelaySenders[it.Offer.SessionID] = s
									}
									break
								}
							}
						}
						for _, it := range c.TransfersList {
							if it.ID == sessID || strings.TrimPrefix(it.ID, "file_sess_") == sessID {
								it.Status = p2pfile.StatusTransferring
								it.ErrorMsg = ""
								break
							}
						}
						c.mu.Unlock()

						if sender != nil {
							c.SetStatus(fmt.Sprintf("🔄 Recipient <%s> requested a resume. Resending...", authorNick))
							sender.ResendChunks(missing)
						}
						return
					}
					if pData["p2p_file_cancel"] == true {
						sessID, _ := pData["session_id"].(string)
						c.mu.Lock()
						for _, it := range c.TransfersList {
							if it.ID == sessID {
								it.Status = p2pfile.StatusCancelled
								it.ErrorMsg = "Transfer cancelled by peer"
								break
							}
						}
						if recv := c.RelayReceivers[sessID]; recv != nil {
							recv.Cancel()
							delete(c.RelayReceivers, sessID)
						}
						if snd := c.RelaySenders[sessID]; snd != nil {
							snd.Cancel()
							delete(c.RelaySenders, sessID)
						}
						c.LatestFileProgress = nil
						c.mu.Unlock()
						c.SetStatus("⚠️ File transfer cancelled by peer")
						if c.OnFileTransferProgress != nil {
							c.OnFileTransferProgress(&p2pfile.FileTransferProgress{
								SessionID: sessID,
								IsError:   true,
								ErrorMsg:  "Transfer cancelled by peer",
							})
						}
						return
					}
					if pData["p2p_file_offer"] == true {
						rawFName, _ := pData["file_name"].(string)
						cleanFName := strings.ReplaceAll(rawFName, "\\", "/")
						fName := filepath.Base(filepath.Clean(cleanFName))
						if fName == "." || fName == "/" || fName == "" {
							fName = "download.bin"
						}
						var fSize int64
						if fsNum, ok := pData["file_size"].(float64); ok {
							fSize = int64(fsNum)
						}
						sha, _ := pData["sha256"].(string)
						mode, _ := pData["mode"].(string)
						ip, _ := pData["ip"].(string)
						var port int
						if pNum, ok := pData["port"].(float64); ok {
							port = int(pNum)
						}
						onion, _ := pData["onion"].(string)
						keyHex, _ := pData["key_hex"].(string)
						sessID, _ := pData["session_id"].(string)
						msgText, _ := pData["text"].(string)

						c.mu.Lock()
						alreadyExists := false
						for _, it := range c.TransfersList {
							if it.ID == sessID {
								alreadyExists = true
								break
							}
						}
						if alreadyExists {
							c.mu.Unlock()
							return // Ignore duplicate offer events (e.g. Kind 20004 ephemeral followed by Kind 4 DM)
						}

						offer := &p2pfile.FileOffer{
							SessionID:  sessID,
							SenderNick: authorNick,
							SenderPK:   authorPK,
							FileName:   fName,
							FileSize:   fSize,
							SHA256:     sha,
							Mode:       mode,
							IP:         ip,
							Port:       port,
							Onion:      onion,
							KeyHex:     keyHex,
							CreatedAt:  ev.CreatedAt,
							Text:       msgText,
						}

						inItem := &p2pfile.FileTransferItem{
							ID:        sessID,
							Direction: p2pfile.DirIncoming,
							Status:    p2pfile.StatusPending,
							PeerNick:  authorNick,
							PeerPK:    authorPK,
							FileName:  fName,
							FileSize:  fSize,
							CreatedAt: ev.CreatedAt,
							Offer:     offer,
						}
						c.TransfersList = append(c.TransfersList, inItem)

						// Only fresh/live file offers received in current session are auto-downloaded if no UI offer handler is registered
						isRecent := (ev.CreatedAt >= (c.StartTimestamp-30) || isLive)
						isAutoDownload := (fSize <= 10*1024*1024 && fSize > 0 && isRecent && c.OnIncomingFileOffer == nil)
						if !isAutoDownload && isRecent {
							c.IncomingFileOffer = offer
						}
						c.mu.Unlock()

						if isAutoDownload {
							go func(sID string) {
								time.Sleep(100 * time.Millisecond)
								_ = c.AcceptTransfer(sID)
							}(sessID)
						}

						bodyStatus := fmt.Sprintf("[🌐 Nostr Relay E2E (IP hidden), Press [T] to download to %s/downloads/]", c.Nickname)
						if isAutoDownload {
							bodyStatus = fmt.Sprintf("[🌐 Nostr Relay E2E (IP hidden), Auto-downloading to %s/downloads/%s... [T: Transfers]]", c.Nickname, fName)
						}

						offerID := fmt.Sprintf("file_sess_%s", sessID)
						fExt := strings.ToLower(filepath.Ext(fName))
						isVid := fExt == ".mp4" || fExt == ".webm" || fExt == ".mov" || fExt == ".mkv" || fExt == ".avi" || fExt == ".m4v"
						isAud := fExt == ".mp3" || fExt == ".ogg" || fExt == ".opus" || fExt == ".wav" || fExt == ".m4a" || fExt == ".flac"

						msgType := "📁 P2P FILE"
						subjText := "Incoming file"
						prefix := "📁 File:"
						if isVid {
							msgType = "🎬 P2P VIDEO"
							subjText = "🎬 Incoming video"
							prefix = "🎬 Video:"
						} else if isAud {
							msgType = "🎵 P2P AUDIO"
							subjText = "🎵 Incoming audio"
							prefix = "🎵 Audio:"
						}

						msgBody := fmt.Sprintf("%s %s (%s)\n%s", prefix, fName, FormatFileSize(fSize), bodyStatus)
						if strings.TrimSpace(msgText) != "" {
							msgBody = fmt.Sprintf("%s\n%s %s (%s)\n%s", strings.TrimSpace(msgText), prefix, fName, FormatFileSize(fSize), bodyStatus)
						}

						msgObj := &models.Message{
							ID:           offerID,
							Type:         msgType,
							From:         authorNick,
							FromPK:       authorPK,
							To:           c.Nickname,
							Subj:         subjText,
							DateStr:      models.FormatTimestamp(ev.CreatedAt),
							TS:           ev.CreatedAt,
							Body:         msgBody,
							IsE2E:        true,
							PeerPK:       authorPK,
							PeerNick:     authorNick,
							Status:       "sent",
							RawEventJSON: rawEventJSONStr,
							MediaAttachment: &models.MediaAttachment{
								FileName: fName,
								Size:     fSize,
								IsVideo:  isVid,
								IsAudio:  isAud,
							},
						}

						c.mu.Lock()
						c.appendChatThreadMessage(authorPK, msgObj)
						c.mu.Unlock()

						c.InsertMessageIntoThreads(msgObj)
						if isRecent {
							if isAutoDownload {
								c.SetStatus(fmt.Sprintf("📥 Auto-downloading '%s' (%s) from <%s>...", fName, FormatFileSize(fSize), authorNick))
							} else {
								c.SetStatus(fmt.Sprintf("📁 [📥 INBOX] Incoming large file from <%s>: '%s' (%s)! Press [T]", authorNick, fName, FormatFileSize(fSize)))
								if c.OnIncomingFileOffer != nil {
									cb := c.OnIncomingFileOffer
									go cb(offer)
								}
							}
						}
						return
					}

					if sig, ok := pData["p2p_chat_signal"].(string); ok && (sig == "ratchet_reset" || sig == "ratchet_reset_request") {
						if !c.ShouldProcessRatchetReset(authorPK, pData, ev.CreatedAt) {
							return
						}
						logger.Log("RATCHET_RESET_RX", "Received ratchet reset signal from %s: reason=%v", authorPK[:min(8, len(authorPK))], pData["reason"])
						if c.RatchetMgr != nil {
							c.RatchetMgr.DeleteSession(authorPK)
						}
						if c.Storage != nil {
							_ = c.Storage.DeleteRatchetSession(authorPK)
						}
						go c.ResendRecentMessagesAfterRatchetReset(authorPK)
						return
					}

					if pData["p2p_file_offer"] == true || pData["p2p_file_accept"] == true || pData["p2p_file_complete"] == true || pData["p2p_file_retry_request"] == true || pData["p2p_file_cancel"] == true || pData["p2p_chat_signal"] != nil || pData["media_relay_request"] == true || pData["media_relay_ready"] == true {
						return // Handled above or protocol signal - never show as chat message!
					}

					if fn, ok := pData["from_nick"].(string); ok && strings.TrimSpace(fn) != "" {
						cleanFN := strings.TrimSpace(fn)
						if cleanFN != "" && !strings.EqualFold(cleanFN, authorPK) && (len(authorPK) < 8 || !strings.EqualFold(cleanFN, authorPK[:8])) && len(cleanFN) != 64 && !strings.HasPrefix(cleanFN, "npub1") {
							authorNick = cleanFN
						}
					}
					if txt, ok := pData["text"].(string); ok && txt != "" {
						msgBody = txt
					} else if bodyTxt, ok := pData["body"].(string); ok && bodyTxt != "" {
						msgBody = bodyTxt
					} else if pData["p2p_chat"] == true {
						imgName, _ := pData["image_name"].(string)
						if imgName != "" {
							msgBody = fmt.Sprintf("📎 %s", imgName)
						} else {
							msgBody = "📎 Attachment"
						}
					} else {
						// Payload parsed as JSON but has no known internal packet schema; treat as plain user text
						msgBody = decrypted
					}
				}
			}

			if authorNick != "" && !strings.EqualFold(authorNick, authorPK) && (len(authorPK) < 8 || !strings.EqualFold(authorNick, authorPK[:8])) && len(authorNick) != 64 && !strings.HasPrefix(authorNick, "npub1") {
				c.mu.Lock()
				if c.AuthorNicks == nil {
					c.AuthorNicks = make(map[string]string)
				}
				c.AuthorNicks[strings.ToLower(authorPK)] = authorNick
				if c.DiscoveredBBSUsers != nil {
					c.DiscoveredBBSUsers[strings.ToLower(authorNick)] = models.Peer{
						Nick:    authorNick,
						PubKey:  authorPK,
						Source:  "Direct Messages",
						AddedAt: ev.CreatedAt,
					}
				}
				c.mu.Unlock()
				if c.Storage != nil {
					c.Storage.SavePeer(authorPK, authorNick, "netmail")
					c.Storage.UpdatePeerNickIfPresent(authorPK, authorNick)
				}
			}

			msgSubj := "Direct Messages"
			if pData != nil {
				if s, ok := pData["subject"].(string); ok && strings.TrimSpace(s) != "" {
					msgSubj = strings.TrimSpace(s)
				}
			}
			if msgSubj == "Direct Messages" {
				for _, t := range ev.Tags {
					if len(t) >= 2 && strings.EqualFold(t[0], "subject") && strings.TrimSpace(t[1]) != "" {
						msgSubj = strings.TrimSpace(t[1])
						break
					}
				}
			}

			msgObj := &models.Message{
				ID:              ev.ID,
				Type:            "🔒 NETMAIL (E2E)",
				From:            authorNick,
				FromPK:          authorPK,
				To:              c.Nickname,
				Subj:            msgSubj,
				DateStr:         models.FormatTimestamp(ev.CreatedAt),
				TS:              ev.CreatedAt,
				Body:            msgBody,
				IsE2E:           true,
				PeerPK:          authorPK,
				PeerNick:        authorNick,
				ImageAttachment: parseAttachment(ev.Tags, pData),
				MediaAttachment: parseMediaAttachment(ev.Tags, pData),
				Tags:            ev.Tags,
				Status:          "sent",
				RawEventJSON:    rawEventJSONStr,
			}
			isEphMsg := false
			for _, t := range ev.Tags {
				if len(t) >= 2 && strings.EqualFold(t[0], "ephemeral") && t[1] == "true" {
					isEphMsg = true
					break
				}
				if len(t) >= 1 && strings.EqualFold(t[0], "ephemeral") {
					isEphMsg = true
					break
				}
			}
			if isEphMsg || (!unwrapped && (ev.Kind == models.KIND_EPHEMERAL_DM || ev.Kind == 20004)) || ev.Kind == 20059 {
				msgObj.Type = "⚡ EPHEMERAL (E2E)"
			} else if isLive {
				msgObj.Type = "⚡ LIVE P2P"
			}

			var innerMsgID string
			if pData != nil {
				if mid, ok := pData["msg_id"].(string); ok && strings.TrimSpace(mid) != "" {
					innerMsgID = strings.TrimSpace(mid)
				}
			}

			// Content and ID deduplication: check if this message was already received in NETMAIL
			c.mu.RLock()
			isDuplicate := false
			if innerMsgID != "" && c.SeenEvents != nil && c.SeenEvents["dm_msgid_"+innerMsgID] {
				isDuplicate = true
			}
			if !isDuplicate && c.AreaRawMessages != nil {
				for _, m := range c.AreaRawMessages["NETMAIL"] {
					if m != nil {
						if m.ID == msgObj.ID && msgObj.ID != "" {
							isDuplicate = true
							break
						}
						sameAuthor := (m.FromPK != "" && strings.EqualFold(m.FromPK, msgObj.FromPK)) || (m.From != "" && strings.EqualFold(m.From, msgObj.From))
						timeDiff := m.TS - msgObj.TS
						if timeDiff < 0 {
							timeDiff = -timeDiff
						}
						if sameAuthor {
							if strings.HasPrefix(m.Body, "[Ratchet Decryption Error:") && !strings.HasPrefix(msgObj.Body, "[Ratchet Decryption Error:") {
								// Let valid message proceed to replace the ratchet error
								continue
							}
							if !strings.HasPrefix(m.Body, "[Ratchet Decryption Error:") && strings.HasPrefix(msgObj.Body, "[Ratchet Decryption Error:") {
								isDuplicate = true
								break
							}
							isPendingMatch := ((strings.HasPrefix(m.ID, "pending_") || strings.HasPrefix(m.ID, "eph_sent_")) && !strings.HasPrefix(msgObj.ID, "pending_") && !strings.HasPrefix(msgObj.ID, "eph_sent_") && msgObj.ID != "") ||
								((strings.HasPrefix(msgObj.ID, "pending_") || strings.HasPrefix(msgObj.ID, "eph_sent_")) && !strings.HasPrefix(m.ID, "pending_") && !strings.HasPrefix(m.ID, "eph_sent_") && m.ID != "") ||
								(m.ID == "" || msgObj.ID == "")
							if (isPendingMatch && timeDiff <= 30 || timeDiff <= 5) && strings.TrimSpace(m.Body) == strings.TrimSpace(msgObj.Body) && msgObj.Body != "" {
								if m.ID == "" && msgObj.ID != "" {
									m.ID = msgObj.ID
								}
								isDuplicate = true
								break
							}
						}
					}
				}
			}
			if !isDuplicate && c.ChatThreads != nil {
				for _, m := range c.ChatThreads[strings.ToLower(authorPK)] {
					if m != nil {
						if m.ID == msgObj.ID && msgObj.ID != "" {
							isDuplicate = true
							break
						}
						sameAuthor := (m.FromPK != "" && strings.EqualFold(m.FromPK, msgObj.FromPK)) || (m.From != "" && strings.EqualFold(m.From, msgObj.From))
						timeDiff := m.TS - msgObj.TS
						if timeDiff < 0 {
							timeDiff = -timeDiff
						}
						if sameAuthor {
							if strings.HasPrefix(m.Body, "[Ratchet Decryption Error:") && !strings.HasPrefix(msgObj.Body, "[Ratchet Decryption Error:") {
								// Let valid message proceed to replace the ratchet error
								continue
							}
							if !strings.HasPrefix(m.Body, "[Ratchet Decryption Error:") && strings.HasPrefix(msgObj.Body, "[Ratchet Decryption Error:") {
								isDuplicate = true
								break
							}
							isPendingMatch := ((strings.HasPrefix(m.ID, "pending_") || strings.HasPrefix(m.ID, "eph_sent_") || strings.HasPrefix(m.ID, "relay_echo_")) && !strings.HasPrefix(msgObj.ID, "pending_") && !strings.HasPrefix(msgObj.ID, "eph_sent_") && msgObj.ID != "") ||
								((strings.HasPrefix(msgObj.ID, "pending_") || strings.HasPrefix(msgObj.ID, "eph_sent_") || strings.HasPrefix(msgObj.ID, "relay_echo_")) && !strings.HasPrefix(m.ID, "pending_") && !strings.HasPrefix(m.ID, "eph_sent_") && m.ID != "") ||
								(m.ID == "" || msgObj.ID == "")
							if (isPendingMatch && timeDiff <= 30 || timeDiff <= 5) && strings.TrimSpace(m.Body) == strings.TrimSpace(msgObj.Body) && msgObj.Body != "" {
								if m.ID == "" && msgObj.ID != "" {
									m.ID = msgObj.ID
								}
								isDuplicate = true
								break
							}
						}
					}
				}
			}
			c.mu.RUnlock()

			if isDuplicate {
				c.mu.Lock()
				if c.SeenEvents != nil && ev.ID != "" {
					c.SeenEvents[ev.ID] = true
				}
				c.mu.Unlock()
				return
			}

			if c.IsEventLive(ev.ID) || c.IsEventLive(msgObj.ID) {
				msgObj.IsLive = true
				if msgObj.ID != "" {
					c.MarkEventLive(msgObj.ID)
				}
			}

			c.mu.Lock()
			if innerMsgID != "" && c.SeenEvents != nil {
				c.SeenEvents["dm_msgid_"+innerMsgID] = true
			}
			c.appendChatThreadMessage(authorPK, msgObj)
			c.mu.Unlock()

			c.InsertMessageIntoThreads(msgObj)
			if c.Storage != nil && authorPK != "" {
				c.Storage.SavePeer(authorPK, authorNick, "netmail")
			}
			if c.OnMessageReceived != nil {
				cb := c.OnMessageReceived
				go cb("NETMAIL", msgObj)
			}

			now := clock.Unix()
			diffDM := now - ev.CreatedAt
			isAlreadyRead := false
			if c.Storage != nil {
				isAlreadyRead = c.Storage.IsRead(msgObj.ID)
			}
			// Only genuinely new, unread messages received live in the current active session trigger popups and audio.
			minSessionTime := c.StartTimestamp - 15
			if c.LastNetworkSwitchTime > 0 && (c.LastNetworkSwitchTime-5) > minSessionTime {
				minSessionTime = c.LastNetworkSwitchTime - 5
			}
			isLiveBySession := (ev.CreatedAt >= minSessionTime) || c.AreSubscriptionsReady() || (time.Since(time.Unix(c.StartTimestamp, 0)) > 3*time.Second)
			isLiveByTime := (diffDM >= -600 && diffDM <= 86400)
			isLiveInSession := isLive || (isLiveBySession && isLiveByTime)
			isRecentOrLive := !isAlreadyRead && isLiveInSession
			if isRecentOrLive {
				c.SetStatus(fmt.Sprintf("💬 New private message from <%s>!", authorNick))
				c.mu.Lock()
				if (c.ActiveChatPeerPK == "" || c.ActiveChatPeerPK != strings.ToLower(authorPK)) && !strings.Contains(msgObj.Type, "VOICE") && !strings.Contains(msgObj.Type, "VOICE_CALL") && !strings.Contains(msgObj.Type, "FILE") {
					snippet := msgBody
					if len(snippet) > 120 {
						snippet = snippet[:117] + "..."
					}
					dmNotif := &models.IncomingDMNotification{
						ID:       msgObj.ID,
						FromNick: authorNick,
						FromPK:   authorPK,
						Subject:  msgSubj,
						Body:     msgBody,
						Snippet:  snippet,
						DateStr:  msgObj.DateStr,
						TS:       msgObj.TS,
						IsLive:   isRecentOrLive,
					}
					c.IncomingDM = dmNotif
					c.IncomingChatReq = map[string]string{
						"nick": authorNick,
						"pk":   authorPK,
						"text": msgBody,
					}
					if c.OnIncomingDM != nil {
						cb := c.OnIncomingDM
						go cb(dmNotif)
					}
				}
				c.mu.Unlock()
			}
			return
		} else if isFromMe && recipientTag != "" {
			// Own sent encrypted message
			if !unwrapped {
				recipientPKBytes, _ := hex.DecodeString(recipientTag)
				var err error
				_ = c.WithPrivKey(func(priv []byte) error {
					decrypted, err = crypto.AEADDecrypt(priv, recipientPKBytes, ev.Content, crypto.DefaultAEADDomain)
					return err
				})
				if err != nil {
					return
				}
			}

			if strings.Contains(decrypted, "VOICE_CALL_") {
				return
			}

			recipNick := recipientTag[:min(8, len(recipientTag))]
			if c.Storage != nil {
				if n := c.Storage.ResolveNick(recipientTag); n != "" {
					recipNick = n
				}
			}

			msgBody := decrypted
			var pData map[string]interface{}
			if strings.HasPrefix(strings.TrimSpace(decrypted), "{") {
				if json.Unmarshal([]byte(decrypted), &pData) == nil {
					if sig, ok := pData["p2p_chat_signal"].(string); ok && (sig == "ratchet_reset" || sig == "ratchet_reset_request") {
						if !c.ShouldProcessRatchetReset(authorPK, pData, ev.CreatedAt) {
							return
						}
						logger.Log("RATCHET_RESET_RX", "Received ratchet reset signal via ephemeral 20004 from %s: reason=%v", authorPK[:min(8, len(authorPK))], pData["reason"])
						if c.RatchetMgr != nil {
							c.RatchetMgr.DeleteSession(authorPK)
						}
						if c.Storage != nil {
							_ = c.Storage.DeleteRatchetSession(authorPK)
						}
						go c.ResendRecentMessagesAfterRatchetReset(authorPK)
						return
					}
					if pData["p2p_file_offer"] == true || pData["p2p_file_accept"] == true || pData["p2p_file_complete"] == true || pData["p2p_file_retry_request"] == true || pData["p2p_file_cancel"] == true || pData["p2p_chat_signal"] != nil || pData["media_relay_request"] == true || pData["media_relay_ready"] == true {
						return // Internal protocol packet - never display as chat message!
					}
					if txt, ok := pData["text"].(string); ok && txt != "" {
						msgBody = txt
					} else if bodyTxt, ok := pData["body"].(string); ok && bodyTxt != "" {
						msgBody = bodyTxt
					} else if pData["p2p_chat"] == true {
						imgName, _ := pData["image_name"].(string)
						if imgName != "" {
							msgBody = fmt.Sprintf("📎 %s", imgName)
						} else {
							msgBody = "📎 Attachment"
						}
					} else {
						// Any unknown JSON packet without user text must never be displayed as raw JSON
						return
					}
				}
			}

			msgSubj := "Direct Messages"
			if pData != nil {
				if s, ok := pData["subject"].(string); ok && strings.TrimSpace(s) != "" {
					msgSubj = strings.TrimSpace(s)
				}
			}
			if msgSubj == "Direct Messages" {
				for _, t := range ev.Tags {
					if len(t) >= 2 && strings.EqualFold(t[0], "subject") && strings.TrimSpace(t[1]) != "" {
						msgSubj = strings.TrimSpace(t[1])
						break
					}
				}
			}

			netmailStatus := "sent"
			if c.IsEventPending(ev.ID) {
				netmailStatus = "pending"
			}

			msgObj := &models.Message{
				ID:              ev.ID,
				Type:            "🔒 NETMAIL (E2E)",
				From:            c.Nickname,
				FromPK:          myPKHex,
				To:              recipNick,
				Subj:            msgSubj,
				DateStr:         models.FormatTimestamp(ev.CreatedAt),
				TS:              ev.CreatedAt,
				Body:            msgBody,
				IsE2E:           true,
				PeerPK:          recipientTag,
				PeerNick:        recipNick,
				ImageAttachment: parseAttachment(ev.Tags, pData),
				MediaAttachment: parseMediaAttachment(ev.Tags, pData),
				Tags:            ev.Tags,
				Status:          netmailStatus,
				RawEventJSON:    rawEventJSONStr,
			}

			c.mu.Lock()
			foundExisting := false
			for _, m := range c.ChatThreads[recipientTag] {
				if m != nil {
					diff := m.TS - msgObj.TS
					if diff < 0 {
						diff = -diff
					}
					isSameID := strings.EqualFold(m.ID, ev.ID)
					isPendingMatch := (strings.HasPrefix(m.ID, "pending_") || strings.HasPrefix(m.ID, "eph_sent_") || strings.HasPrefix(ev.ID, "relay_echo_")) && diff <= 30 && strings.TrimSpace(m.Body) == strings.TrimSpace(msgBody) && msgBody != ""
					if isSameID || isPendingMatch {
						m.Status = "sent"
						if isPendingMatch {
							m.ID = ev.ID
						}
						foundExisting = true
						break
					}
				}
			}
			if !foundExisting {
				c.appendChatThreadMessage(recipientTag, msgObj)
			}
			c.mu.Unlock()

			if !foundExisting {
				c.InsertMessageIntoThreads(msgObj)
			}
			return
		}
	}

	// 3. Echomail Messages (Kind 1 / 42 / 20001)
	if ev.Kind == 1 || ev.Kind == 42 || ev.Kind == 20001 {
		evBody := ev.Content
		evTags := ev.Tags
		if crypto.IsSecretNetworkEncryptedPayload(ev.Content) {
			c.mu.RLock()
			curNetKey := c.NetworkKey
			c.mu.RUnlock()
			if models.IsDefaultNetwork(curNetKey) {
				// Never ingest secret-network ciphertext in public network
				return
			}
			decBytes, err := crypto.DecryptSecretNetworkPayload(curNetKey, ev.Content)
			if err != nil {
				// Wrong secret network key or tampered ciphertext -> drop silently
				return
			}
			type secretEchoEnvelope struct {
				Area      string     `json:"area"`
				Subject   string     `json:"subject"`
				Nick      string     `json:"nick"`
				To        string     `json:"to"`
				Body      string     `json:"body"`
				ReplyToID string     `json:"reply_to_id,omitempty"`
				ImageTag  []string   `json:"image_tag,omitempty"`
				MediaTags [][]string `json:"media_tags,omitempty"`
			}
			var env secretEchoEnvelope
			if err := json.Unmarshal(decBytes, &env); err != nil {
				return
			}
			evBody = env.Body
			if strings.TrimSpace(env.Nick) != "" {
				authorNick = strings.TrimSpace(env.Nick)
				hasExplicitNickTag = true
			}
			// Reconstruct local decrypted tags for downstream parsing (area, subject, reply, attachments)
			mergedTags := make([][]string, 0, len(ev.Tags)+8)
			mergedTags = append(mergedTags, ev.Tags...)
			if strings.TrimSpace(env.Area) != "" {
				mergedTags = append(mergedTags, []string{"area", env.Area})
			}
			if strings.TrimSpace(env.Subject) != "" {
				mergedTags = append(mergedTags, []string{"subject", env.Subject})
			}
			if strings.TrimSpace(env.To) != "" {
				mergedTags = append(mergedTags, []string{"to", env.To})
			}
			if strings.TrimSpace(env.Nick) != "" {
				mergedTags = append(mergedTags, []string{"nick", env.Nick})
			}
			if strings.TrimSpace(env.ReplyToID) != "" {
				mergedTags = append(mergedTags, []string{"e", strings.TrimSpace(env.ReplyToID), "", "reply"})
			}
			if len(env.ImageTag) > 0 {
				mergedTags = append(mergedTags, env.ImageTag)
			}
			if len(env.MediaTags) > 0 {
				mergedTags = append(mergedTags, env.MediaTags...)
			}
			evTags = mergedTags
		}

		subj := "No subject"
		to := "All"
		var areaFromTag string
		var tTags []string
		var eTags []string
		var rootEID string
		hasBBSNetworkTag := false

		for _, t := range evTags {
			if len(t) >= 2 {
				switch strings.ToLower(t[0]) {
				case "subject":
					subj = t[1]
				case "to":
					to = t[1]
				case "area", "channel":
					areaFromTag = strings.ToUpper(strings.TrimSpace(t[1]))
				case "t":
					tVal := strings.TrimSpace(t[1])
					tTags = append(tTags, tVal)
					if strings.EqualFold(tVal, models.BBS_NETWORK_TAG) || strings.EqualFold(tVal, "nostr_bbs") {
						hasBBSNetworkTag = true
					}
				case "e":
					eTags = append(eTags, t[1])
					if len(t) >= 4 && t[3] == "root" {
						rootEID = t[1]
					} else if rootEID == "" {
						rootEID = t[1]
					}
				}
			}
		}

		c.mu.RLock()
		if models.IsDefaultNetwork(c.NetworkKey) && !models.IsTestChannel() && areaFromTag != "" {
			areaFromTag = models.MapLegacyAreaName(areaFromTag)
		}

		isChannelMatch := false
		if c.ChannelID != "" {
			if rootEID == c.ChannelID {
				isChannelMatch = true
			} else {
				for _, e := range eTags {
					if e == c.ChannelID {
						isChannelMatch = true
						break
					}
				}
			}
		}

		// 1. STRICT NETWORK ISOLATION:
		// If on a private/secret network, the event MUST contain a matching routing tag, legacy ["t", c.NetworkKey], or match the area's channelID
		if !models.IsDefaultNetwork(c.NetworkKey) {
			secRoutingTag := crypto.SecretNetworkRoutingTag(c.NetworkKey)
			for _, tVal := range tTags {
				if strings.EqualFold(tVal, models.BBS_NETWORK_TAG) || strings.EqualFold(tVal, "nostr_bbs") {
					c.mu.RUnlock()
					return
				}
				if c.isForeignNetworkTag(tVal) && !strings.EqualFold(tVal, c.NetworkKey) && (secRoutingTag == "" || !strings.EqualFold(tVal, secRoutingTag)) && !strings.HasPrefix(strings.ToLower(tVal), strings.ToLower(c.NetworkKey)+"-") {
					c.mu.RUnlock()
					return
				}
			}
			hasNetTag := false
			for _, tVal := range tTags {
				if strings.EqualFold(tVal, c.NetworkKey) || (secRoutingTag != "" && strings.EqualFold(tVal, secRoutingTag)) {
					hasNetTag = true
					break
				}
			}
			if !hasNetTag && !isChannelMatch {
				c.mu.RUnlock()
				return
			}
		} else {
			// In default NOSTR BBS network:
			// A message must have at least one valid BBS marker to avoid ingesting random Nostr chatter:
			// 1. Explicit BBS network tag ("nostr_bbs_network_v1"/"nostr_bbs")
			// 2. Channel match
			// 3. Valid BBS area tag ("area"/"channel")
			// 4. Explicit "nick" tag AND a recognized BBS area in tTags
			hasValidAreaInTTags := false
			for _, tVal := range tTags {
				tUpper := strings.ToUpper(tVal)
				if c.AreasMap[tUpper] != nil || storage.IsLegitimateBBSArea(tUpper, c.NetworkKey, "") {
					hasValidAreaInTTags = true
					break
				}
			}
			hasValidAreaTag := areaFromTag != "" && (c.AreasMap[areaFromTag] != nil || storage.IsLegitimateBBSArea(areaFromTag, c.NetworkKey, ""))
			hasBBSMarkers := hasBBSNetworkTag || isChannelMatch || hasValidAreaTag || (hasExplicitNickTag && hasValidAreaInTTags)

			if !hasBBSMarkers {
				c.mu.RUnlock()
				return
			}

			// Reject events explicitly tagged for another (secret) network.
			for _, tVal := range tTags {
				if c.isForeignNetworkTag(tVal) {
					c.mu.RUnlock()
					return
				}
			}
		}

		area := ""

		isSecretNet := (!models.IsDefaultNetwork(c.NetworkKey))

		// 1. Check explicit "area" or "channel" tag
		if areaFromTag != "" {
			if isSecretNet && (strings.EqualFold(areaFromTag, "GENERAL") || strings.HasSuffix(strings.ToUpper(areaFromTag), "-GENERAL")) && len(c.AreasList) > 1 {
				area = c.AreasList[1].Name
			} else if _, exists := c.AreasMap[areaFromTag]; exists {
				area = areaFromTag
			} else {
				normTag := storage.CanonicalAreaName(areaFromTag)
				for aName := range c.AreasMap {
					if strings.EqualFold(aName, areaFromTag) || strings.EqualFold(storage.CanonicalAreaName(aName), normTag) {
						area = aName
						break
					}
				}
			}
		}

		// 2. Check "t" tags against known areas
		if area == "" {
			for _, tVal := range tTags {
				if isSecretNet && (strings.EqualFold(tVal, "GENERAL") || strings.HasSuffix(strings.ToUpper(tVal), "-GENERAL")) && len(c.AreasList) > 1 {
					area = c.AreasList[1].Name
					break
				}
				tUpper := strings.ToUpper(tVal)
				if _, exists := c.AreasMap[tUpper]; exists {
					if isSecretNet || strings.Contains(tUpper, ".") || hasBBSNetworkTag || hasExplicitNickTag {
						area = tUpper
						break
					}
				}
				normT := storage.CanonicalAreaName(tVal)
				for aName := range c.AreasMap {
					if strings.EqualFold(aName, tVal) || (normT != "" && strings.EqualFold(storage.CanonicalAreaName(aName), normT)) {
						if isSecretNet || strings.Contains(aName, ".") || hasBBSNetworkTag || hasExplicitNickTag {
							area = aName
							break
						}
					}
				}
				if area != "" {
					break
				}
			}
		}

		// 3. Check "to" tag against known areas if area is still empty
		if area == "" && to != "" && to != "All" {
			toUpper := strings.ToUpper(strings.TrimSpace(to))
			if _, exists := c.AreasMap[toUpper]; exists {
				if isSecretNet || strings.Contains(toUpper, ".") || hasBBSNetworkTag || hasExplicitNickTag {
					area = toUpper
				}
			} else {
				normTo := storage.CanonicalAreaName(to)
				for aName := range c.AreasMap {
					if strings.EqualFold(aName, to) || (normTo != "" && strings.EqualFold(storage.CanonicalAreaName(aName), normTo)) {
						if isSecretNet || strings.Contains(aName, ".") || hasBBSNetworkTag || hasExplicitNickTag {
							area = aName
							break
						}
					}
				}
			}
		}

		// 4. Check "e" tags against area IDs or known message IDs
		if area == "" {
			for _, eID := range eTags {
				for _, ea := range c.AreasList {
					if ea != nil && ea.ID == eID {
						area = ea.Name
						break
					}
				}
				if area != "" {
					break
				}
				for aName, rawMsgs := range c.AreaRawMessages {
					for _, m := range rawMsgs {
						if m != nil && m.ID == eID {
							area = aName
							break
						}
					}
					if area != "" {
						break
					}
				}
				if area != "" {
					break
				}
			}
		}

		// 5. If rootEID or eTags matches current channelID
		if area == "" && isChannelMatch {
			area = c.Area
		}

		// Auto-discover area only from explicit "area" or "channel" tag (never from random hashtags)
		if area == "" {
			var candidate string
			if areaFromTag != "" && storage.IsValidAreaName(areaFromTag) {
				candidate = areaFromTag
			}
			if candidate != "" {
				isLegitBBS := storage.IsLegitimateBBSArea(candidate, c.NetworkKey, "")
				if isLegitBBS {
					c.mu.RUnlock()
					c.mu.Lock()
					var matchedExisting string
					normCand := storage.CanonicalAreaName(candidate)
					for aName := range c.AreasMap {
						if strings.EqualFold(aName, candidate) || (normCand != "" && strings.EqualFold(storage.CanonicalAreaName(aName), normCand)) {
							matchedExisting = aName
							break
						}
					}
					if matchedExisting != "" && c.AreasMap[matchedExisting] != nil {
						area = matchedExisting
					} else {
						candidate = storage.CanonicalAreaName(candidate)
						idHash := sha256.Sum256([]byte(fmt.Sprintf("%s_area_%s", c.NetworkKey, strings.ToLower(candidate))))
						ea := &models.EchoArea{
							ID:          hex.EncodeToString(idHash[:]),
							Name:        candidate,
							CreatedAt:   ev.CreatedAt,
							ModeratorPK: "",
						}
						c.AreasMap[candidate] = ea
						c.AreasMap[storage.CanonicalAreaName(candidate)] = ea
						if strings.Contains(candidate, ".") {
							c.AreasMap[strings.ReplaceAll(candidate, ".", "..")] = ea
						}
						c.AreasList = append(c.AreasList, ea)
						area = candidate
						if c.Storage != nil {
							_ = c.Storage.SaveAreas(c.AreasList)
						}
						c.resubscribeRelaysLocked()
						logger.Log("USER_AREAS", "Auto-discovered area from incoming message: %s", candidate)
						if c.OnMessageReceived != nil {
							cb := c.OnMessageReceived
							go cb("", nil)
						}
					}
					c.mu.Unlock()
					c.mu.RLock()
				}
			}
		}

		canonArea := storage.CanonicalAreaName(area)
		ea, areaExists := c.AreasMap[area]
		if (!areaExists || ea == nil) && canonArea != "" {
			ea, areaExists = c.AreasMap[canonArea]
		}
		if (!areaExists || ea == nil) && canonArea != "" {
			for aName, aVal := range c.AreasMap {
				if aVal != nil && strings.EqualFold(storage.CanonicalAreaName(aName), canonArea) {
					ea = aVal
					areaExists = true
					break
				}
			}
		}

		// Strictly reject any message that does not belong to a known BBS area or violates network area legitimacy!
		if area == "" || (!areaExists && !storage.IsLegitimateBBSArea(area, c.NetworkKey, "")) {
			c.mu.RUnlock()
			c.mu.Lock()
			delete(c.SeenEvents, ev.ID)
			c.mu.Unlock()
			return
		}
		c.mu.RUnlock()

		if !areaExists || ea == nil {
			// Foreign unrouted message or spam from public relays -> discard!
			c.mu.Lock()
			delete(c.SeenEvents, ev.ID)
			c.mu.Unlock()
			return
		}

		if canonArea != "" {
			area = canonArea
		}

		watermark := c.GetAreaWatermark(area)
		if watermark > 0 && ev.CreatedAt <= watermark {
			// Event is older than purged retention cutoff -> discard permanently!
			c.mu.Lock()
			c.SeenEvents[ev.ID] = true
			c.mu.Unlock()
			if c.Storage != nil {
				c.Storage.AddSeenEvent(ev.ID)
				c.Storage.AddDeletedEvent(ev.ID)
			}
			return
		}

		echoStatus := "sent"
		if strings.EqualFold(authorPK, myPKHex) && c.IsEventPending(ev.ID) {
			echoStatus = "pending"
		}

		msgObj := &models.Message{
			ID:              ev.ID,
			Type:            "ECHOMAIL",
			From:            authorNick,
			FromPK:          authorPK,
			To:              to,
			Subj:            subj,
			DateStr:         models.FormatTimestamp(ev.CreatedAt),
			TS:              ev.CreatedAt,
			Body:            evBody,
			IsGroupChat:     ((ev.Kind == 42 || ev.Kind == 1) && (subj == "" || subj == "No subject" || strings.EqualFold(subj, "Chat") || strings.EqualFold(subj, "No subject") || strings.EqualFold(subj, "(No subject)"))),
			Tags:            evTags,
			ImageAttachment: parseAttachment(evTags, nil),
			MediaAttachment: parseMediaAttachment(evTags, nil),
			Status:          echoStatus,
			RawEventJSON:    rawEventJSONStr,
		}
		logger.Log("ECHO_INSERT", "id=%s area=%s from=%s subj=%s", msgObj.ID[:min(8, len(msgObj.ID))], area, msgObj.From, msgObj.Subj)
		c.InsertMessageIntoArea(msgObj, area)
		c.TouchPeerActivityAt(authorPK, eventTime)
		c.drainPendingUnauthorizedDMs()
		if ev.CreatedAt >= (c.StartTimestamp-60) && !strings.EqualFold(authorPK, myPKHex) {
			c.SetStatus(fmt.Sprintf("📬 New message in [%s] from <%s>", area, authorNick))
		}
	}
}

// drainPendingUnauthorizedDMs re-evaluates queued incoming direct messages
// against updated authorization state (e.g. newly received echomails, heartbeats, or contacts).
func (c *NostrClient) drainPendingUnauthorizedDMs() {
	if c == nil {
		return
	}
	c.mu.Lock()
	if len(c.pendingUnauthorizedDMs) == 0 {
		c.mu.Unlock()
		return
	}
	now := clock.Unix()
	var remaining []*pendingDMItem
	var toProcess []*models.Event

	for _, item := range c.pendingUnauthorizedDMs {
		if now-item.receivedAt > 35 {
			logger.Log("DM_UNAUTHORIZED_EXPIRED", "Discarding expired unauthorized message from %s (%s)", item.authorNick, item.authorPK[:min(8, len(item.authorPK))])
			continue
		}
		if c.isAuthorizedDMSenderLocked(item.authorPK, item.ev.Tags) || strings.Contains(item.decrypted, "p2p_chat") || strings.Contains(item.decrypted, "p2p_file_") || strings.Contains(item.decrypted, "VOICE_") || strings.Contains(item.decrypted, "P2P_CALL_") || item.ev.Kind == models.KIND_GIFT_WRAP || item.ev.Kind == models.KIND_EPHEMERAL_DM || item.ev.Kind == 20059 {
			toProcess = append(toProcess, item.ev)
		} else {
			remaining = append(remaining, item)
		}
	}
	c.pendingUnauthorizedDMs = remaining
	c.mu.Unlock()

	for _, ev := range toProcess {
		c.mu.Lock()
		delete(c.SeenEvents, ev.ID)
		c.mu.Unlock()
		c.HandleIncomingEvent(ev)
	}
}

// isForeignNetworkTag reports whether a "t" tag value marks an event as
// belonging to a secret network rather than the public BBS network.
func (c *NostrClient) isForeignNetworkTag(v string) bool {
	var keys []string
	if c.Storage != nil {
		for _, sn := range c.Storage.Config.SavedNetworks {
			keys = append(keys, sn.Key)
		}
	}
	return storage.IsSecretNetworkTag(v, keys)
}
