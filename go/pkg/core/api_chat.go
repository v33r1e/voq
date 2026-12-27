package core

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"nostr_bbs/pkg/client"
	"nostr_bbs/pkg/models"
)

func cleanP2PBody(body string) string {
	trimmed := strings.TrimSpace(body)
	if strings.HasPrefix(trimmed, "{") {
		if strings.Contains(trimmed, "nostr_secret_group_invite_v1") || strings.Contains(trimmed, "nostr_secret_group_invite_v2") {
			return "✉️ Secret group invitation"
		}
		if strings.Contains(trimmed, "nostr_secret_group_rekey_v1") {
			return "🔑 Secret group keys updated"
		}
		if strings.Contains(trimmed, "p2p_chat") {
			var pData map[string]interface{}
			if json.Unmarshal([]byte(trimmed), &pData) == nil {
				if txt, ok := pData["text"].(string); ok && txt != "" {
					return txt
				}
			}
		}
	}
	return body
}

func chatTargetCacheKey(c *client.NostrClient, target string) string {
	return fmt.Sprintf("%p|%s", c, strings.ToLower(strings.TrimSpace(target)))
}

func isHexPubkey(s string) bool {
	if len(s) != 64 {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
}

func (e *Engine) storeChatTargetPK(c *client.NostrClient, target, pk string) {
	if c == nil || target == "" || len(pk) != 64 {
		return
	}
	e.chatTargetCache.Store(chatTargetCacheKey(c, target), strings.ToLower(pk))
}

// resolveChatTargetPK resolves a 1-on-1 chat target (hex, npub or nickname)
// to a hex pubkey. Cheap lookups run first; the full LoadRecentChatDialogs
// scan (which decrypts every NETMAIL/E2E row) is only a last-resort fallback,
// and successful resolutions are memoized so 2-second polls never repeat it.
func (e *Engine) resolveChatTargetPK(c *client.NostrClient, cleanTarget string) string {
	if c == nil || cleanTarget == "" {
		return ""
	}
	if isHexPubkey(cleanTarget) {
		return strings.ToLower(cleanTarget)
	}
	if v, ok := e.chatTargetCache.Load(chatTargetCacheKey(c, cleanTarget)); ok {
		if pk, _ := v.(string); len(pk) == 64 {
			return pk
		}
	}
	targetPK := c.ResolveTargetPubkey(cleanTarget)
	if len(targetPK) != 64 && c.Storage != nil {
		targetPK = c.Storage.ResolveNickToPubkey(cleanTarget)
	}
	if len(targetPK) != 64 && c.Storage != nil {
		targetPK = ""
		if dialogs, err := c.Storage.LoadRecentChatDialogs(); err == nil {
			for _, d := range dialogs {
				if d != nil && len(d.PeerPK) == 64 && (strings.EqualFold(d.PeerNick, cleanTarget) || strings.EqualFold(d.PeerPK, cleanTarget)) {
					targetPK = strings.ToLower(d.PeerPK)
					break
				}
			}
		}
	}
	if len(targetPK) != 64 {
		return ""
	}
	targetPK = strings.ToLower(targetPK)
	e.storeChatTargetPK(c, cleanTarget, targetPK)
	return targetPK
}

// GetChatHistoryResponse returns a structured ChatHistoryResponse with metadata and messages.
func (e *Engine) GetChatHistoryResponse(chatType, target string) ChatHistoryResponse {
	e.mu.RLock()
	c := e.client
	e.mu.RUnlock()

	if c == nil {
		return ChatHistoryResponse{OK: false, Error: "client not initialized", Messages: []ChatMessageItem{}}
	}

	myPKHex := strings.ToLower(hex.EncodeToString(c.PubKeyBytes))
	var msgs []*models.Message
	targetPK := ""
	peerNick := ""

	var res ChatHistoryResponse
	res.OK = true
	res.ChatType = chatType
	res.Messages = make([]ChatMessageItem, 0)

	if strings.EqualFold(chatType, "e2e") || strings.EqualFold(chatType, "p2p") {
		cleanTarget := strings.TrimSpace(target)
		targetPK = e.resolveChatTargetPK(c, cleanTarget)
		// queried tracks lookup keys already passed to GetChatMessages so each distinct
		// key is scanned at most once per call (GetChatMessages already merges the
		// pubkey's stored nick alias internally).
		queried := make(map[string][]*models.Message)
		lookup := func(key string) []*models.Message {
			k := strings.ToLower(strings.TrimSpace(key))
			if k == "" {
				return nil
			}
			if cached, ok := queried[k]; ok {
				return cached
			}
			res := c.GetChatMessages(key)
			queried[k] = res
			return res
		}

		if targetPK == "" {
			chatMsgs := lookup(cleanTarget)
			myPKHex := strings.ToLower(hex.EncodeToString(c.PubKeyBytes))
			for _, m := range chatMsgs {
				if m != nil {
					if m.FromPK != "" && !strings.EqualFold(m.FromPK, myPKHex) && len(m.FromPK) == 64 {
						targetPK = strings.ToLower(m.FromPK)
						break
					} else if m.PeerPK != "" && !strings.EqualFold(m.PeerPK, myPKHex) && len(m.PeerPK) == 64 {
						targetPK = strings.ToLower(m.PeerPK)
						break
					}
				}
			}
			if len(targetPK) == 64 {
				e.storeChatTargetPK(c, cleanTarget, targetPK)
			}
		}
		if targetPK == "" {
			targetPK = cleanTarget
		}

		targetNpub := ""
		if len(targetPK) == 64 {
			targetNpub = c.GetNpubForPK(targetPK)
			c.SetActiveChatPeer(targetPK)
		} else {
			c.SetActiveChatPeer(cleanTarget)
		}
		c.ClearIncomingDMNotification()

		// Get all chat messages for this peer, ensuring ONLY E2E messages
		rawChatMsgs := append([]*models.Message(nil), lookup(targetPK)...)
		resolvedNick := ""
		if len(targetPK) == 64 {
			resolvedNick = c.ResolveNick(targetPK)
		}
		if cleanTarget != "" && !strings.EqualFold(cleanTarget, targetPK) && !strings.EqualFold(cleanTarget, resolvedNick) {
			rawChatMsgs = append(rawChatMsgs, lookup(cleanTarget)...)
		}
		if len(targetPK) == 64 && resolvedNick != "" && !strings.EqualFold(resolvedNick, targetPK) && !strings.EqualFold(resolvedNick, cleanTarget) {
			// GetChatMessages(targetPK) already merged Storage.ResolveNick(targetPK)
			// (or resolveNickLocked when storage has none); only scan the in-memory
			// alias separately when it actually differs.
			storedNick := ""
			if c.Storage != nil {
				storedNick = c.Storage.ResolveNick(targetPK)
			}
			if storedNick != "" && !strings.EqualFold(storedNick, resolvedNick) {
				rawChatMsgs = append(rawChatMsgs, lookup(resolvedNick)...)
			}
		}
		var unreadIDs []string
		seenMsgIDs := make(map[string]bool, len(rawChatMsgs))
		isBlockedDM := c.GetBlockedAuthorsFilter("NETMAIL")
		for _, m := range rawChatMsgs {
			if m != nil && (m.IsE2E || strings.Contains(strings.ToUpper(m.Type), "NETMAIL")) {
				if m.ID != "" {
					if seenMsgIDs[m.ID] {
						continue
					}
					seenMsgIDs[m.ID] = true
				}
				if strings.Contains(m.Body, "nostr_secret_group_invite_v1") || strings.Contains(m.Body, "nostr_secret_group_invite_v2") || strings.Contains(m.Body, "nostr_secret_group_rekey_v1") {
					continue
				}
				if isBlockedDM(m.FromPK, m.From) {
					continue
				}
				m.IsE2E = true
				msgs = append(msgs, m)
				if c.Storage != nil && m.ID != "" && !c.Storage.IsRead(m.ID) && !strings.EqualFold(m.FromPK, myPKHex) {
					unreadIDs = append(unreadIDs, m.ID)
				}
			}
		}
		if c.Storage != nil && len(unreadIDs) > 0 {
			c.Storage.MarkMultipleAsRead(unreadIDs)
			c.MarkSnapshotDirty()
		}

		peerNick = ""
		if len(targetPK) == 64 {
			if r := c.ResolveNick(targetPK); r != "" && len(r) != 64 && !strings.HasPrefix(r, "npub1") && (len(targetPK) < 8 || r != targetPK[:8]) {
				peerNick = r
			}
		}
		if peerNick == "" {
			for _, m := range msgs {
				if m != nil && !strings.EqualFold(m.FromPK, myPKHex) {
					if m.From != "" && len(m.From) != 64 && !strings.HasPrefix(m.From, "npub1") && (len(targetPK) < 8 || m.From != targetPK[:8]) {
						peerNick = m.From
						break
					}
					if m.PeerNick != "" && len(m.PeerNick) != 64 && !strings.HasPrefix(m.PeerNick, "npub1") && (len(targetPK) < 8 || m.PeerNick != targetPK[:8]) {
						peerNick = m.PeerNick
						break
					}
				}
			}
		}
		if peerNick == "" {
			if cleanTarget != "" && len(cleanTarget) != 64 && !strings.HasPrefix(cleanTarget, "npub1") {
				peerNick = cleanTarget
			} else if target != "" && len(target) != 64 && !strings.HasPrefix(target, "npub1") {
				peerNick = target
			} else {
				peerNick = targetPK[:min(8, len(targetPK))]
			}
		}

		st, _, _ := c.GetPeerPresence(targetPK)
		res.Target = targetPK
		res.TargetPK = targetPK
		res.TargetNpub = targetNpub
		res.TargetNick = peerNick
		res.PeerOnline = st
		res.Title = fmt.Sprintf("🔒 <%s>", peerNick)
		if st == "ONLINE" {
			res.Subtitle = "Online"
		} else {
			res.Subtitle = "Offline"
		}
	} else {
		// Group chat in echo conference
		areaName := strings.ToUpper(strings.TrimSpace(target))
		if areaName == "" || areaName == "NETMAIL" {
			areaName = c.Area
		}
		if areaName == "" || areaName == "NETMAIL" {
			if len(c.AreasList) > 1 {
				areaName = c.AreasList[1].Name
			} else if len(c.AreasList) > 0 {
				areaName = c.AreasList[0].Name
			} else {
				areaName = "NETMAIL"
			}
		}

		if c.Area != areaName {
			c.SwitchArea(areaName)
			c.RefreshAreaMessages()
		}

		res.Target = areaName
		res.Title = fmt.Sprintf("Conference: %s", c.GetDisplayArea(areaName))
		res.Subtitle = "Conference Chat"

		rawList := c.AreaRawMessages[areaName]
		if len(rawList) == 0 {
			rawList = c.RawMessages
		}
		isBlockedArea := c.GetBlockedAuthorsFilter(areaName)
		for _, m := range rawList {
			if m != nil && !m.IsE2E {
				if isBlockedArea(m.FromPK, m.From) {
					continue
				}
				msgs = append(msgs, m)
			}
		}
	}

	seenIDs := make(map[string]bool)
	var dedupedMsgs []*models.Message
	for _, m := range msgs {
		if m == nil {
			continue
		}
		if (strings.EqualFold(chatType, "e2e") || strings.EqualFold(chatType, "p2p")) && (!m.IsE2E && !strings.Contains(strings.ToUpper(m.Type), "NETMAIL")) {
			continue
		}
		if !strings.EqualFold(chatType, "e2e") && !strings.EqualFold(chatType, "p2p") && (m.IsE2E || strings.Contains(strings.ToUpper(m.Type), "NETMAIL")) {
			continue
		}
		if m.ID == "" {
			hashBytes := sha256.Sum256([]byte(fmt.Sprintf("%s_%s_%d_%s", m.FromPK, m.To, m.TS, m.Body)))
			fromPrefix := m.FromPK
			if len(fromPrefix) > 8 {
				fromPrefix = fromPrefix[:8]
			}
			m.ID = fmt.Sprintf("msg_%s_%d_%x", fromPrefix, m.TS, hashBytes[:4])
		}
		if seenIDs[m.ID] {
			continue
		}
		seenIDs[m.ID] = true
		dedupedMsgs = append(dedupedMsgs, m)
	}

	for _, m := range dedupedMsgs {
		isMe := strings.EqualFold(m.FromPK, myPKHex) || (myPKHex != "" && strings.EqualFold(m.From, c.Nickname))
		hasAtt, attName, imgURL, attPath := ExtractImageAndAttachment(m)

		fromDisp := m.From
		if isMe {
			fromDisp = "You"
		} else {
			cleanFrom := strings.TrimSpace(fromDisp)
			needsResolve := cleanFrom == "" ||
				cleanFrom == "Peer" ||
				cleanFrom == "Anon" ||
				strings.EqualFold(cleanFrom, m.FromPK) ||
				(len(m.FromPK) >= 8 && strings.EqualFold(cleanFrom, m.FromPK[:8])) ||
				len(cleanFrom) == 64 ||
				strings.HasPrefix(cleanFrom, "npub1")
			if needsResolve && (strings.EqualFold(chatType, "e2e") || strings.EqualFold(chatType, "p2p")) && peerNick != "" && (len(targetPK) < 8 || peerNick != targetPK[:8]) {
				fromDisp = peerNick
			} else if needsResolve && m.FromPK != "" {
				resolved := c.ResolveNick(m.FromPK)
				if resolved != "" && !strings.EqualFold(resolved, m.FromPK) && (len(m.FromPK) < 8 || !strings.EqualFold(resolved, m.FromPK[:8])) && len(resolved) != 64 && !strings.HasPrefix(resolved, "npub1") {
					fromDisp = resolved
				}
			}
			if fromDisp == "" || len(fromDisp) == 64 || strings.HasPrefix(fromDisp, "npub1") {
				if len(m.FromPK) >= 8 {
					fromDisp = m.FromPK[:8]
				}
			}
		}
		msgStatus := m.Status
		if msgStatus == "" {
			msgStatus = "sent"
		}

		cleanedBody := cleanP2PBody(m.Body)
		replyTo := extractAndVerifyDMReplyQuote(m, dedupedMsgs, c, myPKHex, peerNick)
		fwdMeta := extractForwardMeta(m, cleanedBody)
		var isBurnedFn func(string) bool
		if c.Storage != nil {
			isBurnedFn = func(bid string) bool { return c.Storage.IsMediaBurned(c.Storage.ProfileName, bid) }
		}
		burnMeta := ExtractBurnMediaMeta(m, isBurnedFn)
		if !isMe && burnMeta != nil && burnMeta.Burned {
			continue
		}

		res.Messages = append(res.Messages, ChatMessageItem{
			ID:             m.ID,
			TS:             m.TS,
			From:           fromDisp,
			FromPK:         m.FromPK,
			FromNpub:       c.GetNpubForPK(m.FromPK),
			To:             m.To,
			Subject:        m.Subj,
			Body:           cleanedBody,
			FormattedDate:  models.FormatTimestamp(m.TS),
			FormattedTime:  time.Unix(m.TS, 0).Format("15:04"),
			IsE2E:          m.IsE2E,
			SecurityBadge:  DetermineSecurityBadge(m, c),
			Status:         msgStatus,
			IsMine:         isMe,
			IsMe:           isMe,
			HasAttachment:  hasAtt,
			AttachmentName: attName,
			AttachmentPath: attPath,
			ImageURL:       imgURL,
			CanDelete:      isMe || c.CanDeleteMessage(m),
			ReplyTo:        replyTo,
			ForwardMeta:    fwdMeta,
			BurnMedia:      burnMeta,
		})
	}

	sort.SliceStable(res.Messages, func(i, j int) bool {
		return res.Messages[i].TS < res.Messages[j].TS
	})

	return res
}

// GetChatHistoryResponseJSON returns full ChatHistoryResponse in JSON format (matching Desktop GUI goGetChatHistory).
func (e *Engine) GetChatHistoryResponseJSON(chatType, target string) string {
	res := e.GetChatHistoryResponse(chatType, target)
	data, err := json.Marshal(res)
	if err != nil {
		return "{}"
	}
	return string(data)
}

// GetChatHistoryJSON returns chat history in JSON format.
// Matches Desktop GUI goGetChatHistory by returning full ChatHistoryResponse JSON.
func (e *Engine) GetChatHistoryJSON(chatType, target string) string {
	return e.GetChatHistoryResponseJSON(chatType, target)
}

// GetChatHistoryMessagesJSON returns a flat chronological array of ChatMessageItem in JSON format.
func (e *Engine) GetChatHistoryMessagesJSON(chatType, target string) string {
	res := e.GetChatHistoryResponse(chatType, target)
	data, err := json.Marshal(res.Messages)
	if err != nil {
		return "[]"
	}
	return string(data)
}

// SendChatMessage sends a short chat message (auto E2E encryption for P2P, or Kind 42 post for Group).
func (e *Engine) SendChatMessage(chatType, target, text, attachPath string) error {
	e.mu.RLock()
	c := e.client
	e.mu.RUnlock()

	if c == nil {
		return errors.New("client not connected")
	}

	cleanText := strings.TrimSpace(text)
	if cleanText == "" && attachPath == "" {
		return errors.New("message text cannot be empty")
	}

	if strings.EqualFold(chatType, "e2e") || strings.EqualFold(chatType, "p2p") {
		cleanTarget := strings.TrimSpace(target)
		targetPK := cleanTarget
		if len(targetPK) != 64 || strings.HasPrefix(targetPK, "npub1") {
			// First, check recent chat dialogs, because they represent active conversations with messages
			if c.Storage != nil {
				if dialogs, err := c.Storage.LoadRecentChatDialogs(); err == nil {
					for _, d := range dialogs {
						if d != nil && len(d.PeerPK) == 64 && (strings.EqualFold(d.PeerNick, cleanTarget) || strings.EqualFold(d.PeerPK, cleanTarget)) {
							targetPK = strings.ToLower(d.PeerPK)
							break
						}
					}
				}
			}
			if targetPK == cleanTarget || len(targetPK) != 64 {
				targetPK = c.ResolveTargetPubkey(cleanTarget)
			}
		} else {
			targetPK = strings.ToLower(targetPK)
		}
		if targetPK == "" && c.Storage != nil {
			targetPK = c.Storage.ResolveNickToPubkey(cleanTarget)
		}
		if targetPK == "" {
			// Check if any chat messages with cleanTarget exist to extract pubkey
			chatMsgs := c.GetChatMessages(cleanTarget)
			myPKHex := strings.ToLower(hex.EncodeToString(c.PubKeyBytes))
			for _, m := range chatMsgs {
				if m != nil {
					if m.FromPK != "" && !strings.EqualFold(m.FromPK, myPKHex) && len(m.FromPK) == 64 {
						targetPK = strings.ToLower(m.FromPK)
						break
					} else if m.PeerPK != "" && !strings.EqualFold(m.PeerPK, myPKHex) && len(m.PeerPK) == 64 {
						targetPK = strings.ToLower(m.PeerPK)
						break
					}
				}
			}
			if targetPK != "" && c.Storage != nil {
				nick := cleanTarget
				if len(nick) == 64 || strings.HasPrefix(nick, "npub1") {
					nick = c.ResolveNick(targetPK)
				}
				c.Storage.SavePeer(targetPK, nick, "contact")
			}
		}
		if targetPK == "" {
			return fmt.Errorf("contact '%s' not found", target)
		}
		ok, msg := c.PostMessage(targetPK, "Direct Message (E2E)", cleanText, true, "", attachPath)
		if !ok {
			return errors.New(msg)
		}
		if targetPK != "" && c.Storage != nil {
			nick := cleanTarget
			if len(nick) == 64 || strings.HasPrefix(nick, "npub1") {
				nick = c.ResolveNick(targetPK)
			}
			c.Storage.SavePeer(targetPK, nick, "contact")
		}
		c.RefreshAreaMessages()
		c.MarkSnapshotDirty()
		return nil
	}

	// Group chat post in active conference
	targetArea := strings.ToUpper(strings.TrimSpace(target))
	if targetArea != "" && targetArea != "NETMAIL" && c.Area != targetArea {
		c.SwitchArea(targetArea)
	}
	sigCfg := e.GetEchoSignatureSettings()
	signedBody := models.AppendConfiguredEchoSignature(cleanText, c.Area, c.GetNpub(), sigCfg.RandomEnabled, sigCfg.CustomText)
	ok, msg := c.PostMessage("All", "Chat", signedBody, false, "", attachPath)
	if !ok {
		return errors.New(msg)
	}
	c.RefreshAreaMessages()
	c.MarkSnapshotDirty()
	return nil
}

// GetChatDialogsJSON returns the list of all active peer conversations for the dialogs screen.
func (e *Engine) GetChatDialogsJSON() string {
	e.mu.RLock()
	c := e.client
	e.mu.RUnlock()

	if c == nil {
		return "[]"
	}

	myPKHex := strings.ToLower(hex.EncodeToString(c.PubKeyBytes))
	dialogsMap := make(map[string]*ChatDialogItem)

	// 0. Primary source: direct SQLite persistent storage query
	// Guarantees all past conversations are immediately visible with their real last message on cold restart.
	if c.Storage != nil {
		if dbDialogs, err := c.Storage.LoadRecentChatDialogs(); err == nil && len(dbDialogs) > 0 {
			for _, d := range dbDialogs {
				if d == nil || d.PeerPK == "" || strings.EqualFold(d.PeerPK, myPKHex) {
					continue
				}
				peerPK := d.PeerPK
				peerNick := d.PeerNick
				if peerNick == "" || peerNick == peerPK {
					if r := c.ResolveNick(peerPK); r != "" {
						peerNick = r
					}
				}
				st, _, _ := c.GetPeerPresence(peerPK)
				peerNpub := d.PeerNpub
				if peerNpub == "" {
					peerNpub = c.GetNpubForPK(peerPK)
				}
				dialogsMap[strings.ToLower(peerPK)] = &ChatDialogItem{
					PeerPK:          peerPK,
					PeerNick:        peerNick,
					PeerNpub:        peerNpub,
					LastMessage:     cleanP2PBody(d.LastMessage),
					LastDate:        time.Unix(d.LastTS, 0).Format("15:04"),
					LastMessageTime: time.Unix(d.LastTS, 0).Format("15:04"),
					LastTS:          d.LastTS,
					TS:              d.LastTS,
					UnreadCount:     d.UnreadCount,
					IsOnline:        st == "ONLINE",
					Status:          st,
				}
			}
		}
	}

	// 1. Scan direct chat threads safely (overlay live in-memory updates)
	for _, summary := range c.GetChatThreadsSnapshot() {
		peerPK := summary.PeerPK
		latest := summary.LatestMsg
		if latest == nil || peerPK == "" || strings.EqualFold(peerPK, myPKHex) {
			continue
		}
		lowerPK := strings.ToLower(peerPK)
		if existing, exists := dialogsMap[lowerPK]; exists {
			if latest.TS >= existing.LastTS {
				existing.LastMessage = cleanP2PBody(latest.Body)
				existing.LastDate = time.Unix(latest.TS, 0).Format("15:04")
				existing.LastMessageTime = time.Unix(latest.TS, 0).Format("15:04")
				existing.LastTS = latest.TS
				existing.TS = latest.TS
			}
			if summary.UnreadCount > 0 {
				existing.UnreadCount = summary.UnreadCount
			}
		} else {
			peerNick := c.ResolveNick(peerPK)
			if peerNick == "" || peerNick == peerPK {
				peerNick = latest.From
				if strings.EqualFold(latest.FromPK, myPKHex) {
					peerNick = latest.To
				}
				if r := c.ResolveNick(peerNick); r != "" {
					peerNick = r
				}
			}
			st, _, _ := c.GetPeerPresence(peerPK)
			dialogsMap[lowerPK] = &ChatDialogItem{
				PeerPK:          peerPK,
				PeerNick:        peerNick,
				PeerNpub:        c.GetNpubForPK(peerPK),
				LastMessage:     cleanP2PBody(latest.Body),
				LastDate:        time.Unix(latest.TS, 0).Format("15:04"),
				LastMessageTime: time.Unix(latest.TS, 0).Format("15:04"),
				LastTS:          latest.TS,
				TS:              latest.TS,
				UnreadCount:     summary.UnreadCount,
				IsOnline:        st == "ONLINE",
				Status:          st,
			}
		}
	}

	// 1.1 Scan raw NETMAIL messages to catch any active conversations not yet in ChatThreads
	if c.AreaRawMessages != nil {
		for _, m := range c.AreaRawMessages["NETMAIL"] {
			if m == nil {
				continue
			}
			peerPK := m.PeerPK
			if m.FromPK != "" && !strings.EqualFold(m.FromPK, myPKHex) {
				peerPK = m.FromPK
			} else if peerPK == "" || strings.EqualFold(peerPK, myPKHex) {
				if m.To != "" && !strings.EqualFold(m.To, "All") {
					peerPK = c.ResolveTargetPubkey(m.To)
				}
			}
			if peerPK == "" || strings.EqualFold(peerPK, myPKHex) {
				continue
			}
			lowerPK := strings.ToLower(peerPK)
			if existing, exists := dialogsMap[lowerPK]; exists {
				if m.TS > existing.LastTS {
					existing.LastMessage = cleanP2PBody(m.Body)
					existing.LastDate = time.Unix(m.TS, 0).Format("15:04")
					existing.LastMessageTime = time.Unix(m.TS, 0).Format("15:04")
					existing.LastTS = m.TS
					existing.TS = m.TS
				}
			} else {
				st, _, _ := c.GetPeerPresence(peerPK)
				peerNick := c.ResolveNick(peerPK)
				if peerNick == "" || peerNick == peerPK {
					peerNick = m.From
					if strings.EqualFold(m.FromPK, myPKHex) {
						peerNick = m.To
					}
					if r := c.ResolveNick(peerNick); r != "" {
						peerNick = r
					}
				}
				unread := 0
				if c.Storage != nil && m.ID != "" && !c.Storage.IsRead(m.ID) && !strings.EqualFold(m.FromPK, myPKHex) {
					unread = 1
				}
				dialogsMap[lowerPK] = &ChatDialogItem{
					PeerPK:          peerPK,
					PeerNick:        peerNick,
					PeerNpub:        c.GetNpubForPK(peerPK),
					LastMessage:     cleanP2PBody(m.Body),
					LastDate:        time.Unix(m.TS, 0).Format("15:04"),
					LastMessageTime: time.Unix(m.TS, 0).Format("15:04"),
					LastTS:          m.TS,
					TS:              m.TS,
					UnreadCount:     unread,
					IsOnline:        st == "ONLINE",
					Status:          st,
				}
			}
		}
	}

	// 2. Scan explicitly added contacts to ensure added contacts appear in dialogs
	if c != nil {
		for _, p := range c.GetContactsList() {
			if p.PubKey == "" || strings.EqualFold(p.PubKey, myPKHex) || (p.Source != "contact" && p.Source != "manual" && p.Source != "qr") {
				continue
			}
			lowerPK := strings.ToLower(p.PubKey)
			if existing, exists := dialogsMap[lowerPK]; exists {
				if p.Nick != "" && len(p.Nick) != 64 && !strings.HasPrefix(p.Nick, "npub1") {
					existing.PeerNick = p.Nick
				}
			} else {
				st, _, _ := c.GetPeerPresence(p.PubKey)
				dialogsMap[lowerPK] = &ChatDialogItem{
					PeerPK:          p.PubKey,
					PeerNick:        p.Nick,
					PeerNpub:        c.GetNpubForPK(p.PubKey),
					LastMessage:     "Start a conversation...",
					LastDate:        "",
					LastMessageTime: "",
					LastTS:          0,
					TS:              0,
					UnreadCount:     0,
					IsOnline:        st == "ONLINE",
					Status:          st,
				}
			}
		}
	}

	var list []ChatDialogItem
	for _, d := range dialogsMap {
		list = append(list, *d)
	}

	// Disambiguate duplicate nicknames with pubkey prefix
	nickCounts := make(map[string]int)
	for _, d := range list {
		if d.PeerNick != "" {
			nickCounts[strings.ToLower(d.PeerNick)]++
		}
	}
	for i := range list {
		low := strings.ToLower(list[i].PeerNick)
		if nickCounts[low] > 1 && len(list[i].PeerPK) >= 6 {
			if !strings.HasSuffix(list[i].PeerNick, ")") {
				list[i].PeerNick = fmt.Sprintf("%s (%s)", list[i].PeerNick, list[i].PeerPK[:6])
			}
		}
	}

	// Sort: unread first, then by timestamp descending, then online, then nick
	sort.Slice(list, func(i, j int) bool {
		if (list[i].UnreadCount > 0) != (list[j].UnreadCount > 0) {
			return list[i].UnreadCount > list[j].UnreadCount
		}
		if list[i].UnreadCount > 0 && list[j].UnreadCount > 0 && list[i].UnreadCount != list[j].UnreadCount {
			return list[i].UnreadCount > list[j].UnreadCount
		}
		if list[i].TS != list[j].TS {
			return list[i].TS > list[j].TS
		}
		if list[i].Status == "ONLINE" && list[j].Status != "ONLINE" {
			return true
		}
		if list[j].Status == "ONLINE" && list[i].Status != "ONLINE" {
			return false
		}
		return strings.ToLower(list[i].PeerNick) < strings.ToLower(list[j].PeerNick)
	})

	data, err := json.Marshal(list)
	if err != nil {
		return "[]"
	}
	return string(data)
}

// DeleteChatHistory deletes chat messages with a peer locally and sends NIP-09 deletion events.
func (e *Engine) DeleteChatHistory(peerPK string) (bool, string, int) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.client == nil {
		return false, "client not connected", 0
	}
	return e.client.DeleteChatHistory(peerPK)
}

// ClearAllChatHistory deletes all chat messages across all peers locally.
func (e *Engine) ClearAllChatHistory() (bool, string, int) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.client == nil {
		return false, "client not connected", 0
	}
	return e.client.ClearAllChatHistory()
}

// ResetRatchetSession resets the Double Ratchet encryption session for a peer.
func (e *Engine) ResetRatchetSession(peerPK string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.client == nil {
		return errors.New("client not connected")
	}
	return e.client.ResetRatchetSession(peerPK)
}

// CloseChat resets the active chat peer and clears incoming DM alerts.
func (e *Engine) CloseChat() {
	e.mu.RLock()
	c := e.client
	e.mu.RUnlock()
	if c != nil {
		c.SetActiveChatPeer("")
		c.ClearIncomingDMNotification()
	}
}

// CloseActiveChatPeer resets the active chat peer (alias for CloseChat).
func (e *Engine) CloseActiveChatPeer() {
	e.CloseChat()
}


// GetIncomingDMNotificationJSON returns the latest unhandled incoming direct message notification.
func (e *Engine) GetIncomingDMNotificationJSON() string {
	e.mu.RLock()
	c := e.client
	e.mu.RUnlock()
	if c == nil {
		return "{}"
	}
	notif := c.GetIncomingDMNotification()
	if notif == nil {
		return "{}"
	}
	item := IncomingDirectMessageItem{
		ID:        notif.ID,
		FromNick:  notif.FromNick,
		FromPK:    notif.FromPK,
		FromNpub:  c.GetNpubForPK(notif.FromPK),
		Subject:   notif.Subject,
		Body:      notif.Body,
		Snippet:   notif.Snippet,
		Timestamp: notif.TS,
		DateStr:   notif.DateStr,
		IsLive:    notif.IsLive,
	}
	data, _ := json.Marshal(item)
	return string(data)
}

// ClearIncomingDMNotification clears the incoming direct message notification banner.
func (e *Engine) ClearIncomingDMNotification() {
	e.mu.RLock()
	c := e.client
	e.mu.RUnlock()
	if c != nil {
		c.ClearIncomingDMNotification()
	}
}

// ResolveTargetPubkey resolves a nickname, npub, or pubkey to a hex pubkey.
func (e *Engine) ResolveTargetPubkey(target string) string {
	e.mu.RLock()
	c := e.client
	e.mu.RUnlock()
	if c == nil {
		return ""
	}
	return c.ResolveTargetPubkey(target)
}
