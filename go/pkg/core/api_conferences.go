package core

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"nostr_bbs/pkg/client"
	"nostr_bbs/pkg/models"
	"nostr_bbs/pkg/storage"
)

// GetAreas returns all subscribed echo areas with unread counts.
func (e *Engine) GetAreas() []AreaItem {
	e.mu.RLock()
	c := e.client
	e.mu.RUnlock()

	if c != nil {
		areas := c.GetEchoAreasWithCounts()
		var list []AreaItem
		for _, a := range areas {
			if a == nil {
				continue
			}
			list = append(list, AreaItem{
				Name:                 a.Name,
				DisplayName:          c.GetDisplayArea(a.Name),
				Description:          a.Description,
				UnreadCount:          a.UnreadCount,
				UnreadReplyToMeCount: a.UnreadReplyToMeCount,
				TotalCount:           a.TotalCount,
				LastMessage:          a.LastMessage,
				LastTS:               a.LastTS,
				LastTime:             a.LastTime,
			})
		}
		return list
	}

	return []AreaItem{
		{
			Name:        "NETMAIL",
			DisplayName: "NETMAIL",
			Description: "🔒 Direct E2E Netmail",
			UnreadCount: 0,
			TotalCount:  0,
		},
	}
}

// GetAreasJSON returns all subscribed echo areas as a JSON string.
func (e *Engine) GetAreasJSON() string {
	list := e.GetAreas()
	data, err := json.Marshal(list)
	if err != nil {
		return "[]"
	}
	return string(data)
}

// CreateArea creates a new echo conference on the active network and broadcasts it.
func (e *Engine) CreateArea(name, desc string) error {
	e.mu.Lock()
	defer e.mu.Unlock()

	c := e.client
	if c == nil {
		return errors.New("client not connected")
	}

	ea, err := c.CreateEchoArea(name, desc)
	if err != nil {
		return err
	}
	c.SwitchArea(ea.Name)
	c.RefreshAreaMessages()
	e.notifyNewMessage("AREAS_UPDATED", ea.Name)
	return nil
}

// SyncAreasToNostr explicitly publishes the user's subscribed areas list as Kind 30005.
func (e *Engine) SyncAreasToNostr() error {
	e.mu.RLock()
	defer e.mu.RUnlock()
	if e.client == nil {
		return errors.New("client not connected")
	}
	e.client.PublishUserAreasList()
	return nil
}

// SelectArea explicitly switches the active echo area or NETMAIL conference.
func (e *Engine) SelectArea(area string) error {
	e.mu.RLock()
	c := e.client
	e.mu.RUnlock()

	if c == nil {
		return errors.New("client not initialized")
	}

	targetArea := strings.ToUpper(strings.TrimSpace(area))
	if targetArea == "" {
		return errors.New("empty area name")
	}

	c.SwitchArea(targetArea)
	c.RefreshAreaMessages()
	if targetArea != "NETMAIL" {
		go c.ResubscribeRelays()
	}
	return nil
}

// GetVisibleTreeVersion returns the current invalidation version of the visible message tree.
func (e *Engine) GetVisibleTreeVersion() int64 {
	e.mu.RLock()
	defer e.mu.RUnlock()
	if e.client == nil {
		return 0
	}
	return e.client.GetVisibleTreeVersion()
}

// ToggleThreadFold toggles the collapsed/expanded state of a message thread.
func (e *Engine) ToggleThreadFold(threadKey string) bool {
	e.mu.RLock()
	c := e.client
	e.mu.RUnlock()

	if c == nil {
		return false
	}
	return c.ToggleThreadFold(threadKey)
}

// SetThreadFold sets the collapsed/expanded state of a message thread.
func (e *Engine) SetThreadFold(threadKey string, folded bool) bool {
	e.mu.RLock()
	c := e.client
	e.mu.RUnlock()

	if c == nil {
		return false
	}
	return c.SetThreadFold(threadKey, folded)
}

// MarkMessageRead marks a single message as read.
func (e *Engine) MarkMessageRead(msgID string) {
	e.mu.RLock()
	c := e.client
	e.mu.RUnlock()
	if c != nil && msgID != "" {
		c.MarkMessageAsRead(msgID)
	}
}

// MarkThreadRead marks an entire thread as read.
func (e *Engine) MarkThreadRead(area, threadKey string) {
	e.mu.RLock()
	c := e.client
	e.mu.RUnlock()
	if c != nil && threadKey != "" {
		c.MarkThreadAsRead(area, threadKey)
	}
}

// GetMessagesJSON returns messages for the given area in JSON format.
func (e *Engine) GetMessagesJSON(area string) string {
	e.mu.RLock()
	c := e.client
	e.mu.RUnlock()

	if c == nil {
		return "[]"
	}

	targetArea := storage.CanonicalAreaName(area)
	if (targetArea == "RU.NOSTR.BBS" || targetArea == "GENERAL") && c.NetworkKey != "" && c.NetworkKey != models.BBS_NETWORK_TAG {
		if c.Area != "" && c.Area != "NETMAIL" && c.Area != "RU.NOSTR.BBS" && c.Area != "GENERAL" {
			targetArea = storage.CanonicalAreaName(c.Area)
		} else if len(c.AreasList) > 1 {
			targetArea = storage.CanonicalAreaName(c.AreasList[1].Name)
		} else {
			targetArea = "GENERAL"
		}
	}
	if targetArea == "" {
		targetArea = storage.CanonicalAreaName(c.Area)
		if targetArea == "" || (targetArea == "RU.NOSTR.BBS" && c.NetworkKey != "" && c.NetworkKey != models.BBS_NETWORK_TAG) {
			if len(c.AreasList) > 1 {
				targetArea = storage.CanonicalAreaName(c.AreasList[1].Name)
			} else {
				targetArea = "NETMAIL"
			}
		}
	}

	return e.serializeMessages(c, targetArea)
}

// GetMessagesJSONIfChanged returns messages in JSON format only if the message tree version changed from clientVersion,
// otherwise returns {"unchanged":true,"version":N} to eliminate unnecessary JSON serialization and GC allocations.
func (e *Engine) GetMessagesJSONIfChanged(area string, clientVersion int64) string {
	e.mu.RLock()
	c := e.client
	e.mu.RUnlock()

	if c == nil {
		return "[]"
	}

	targetArea := storage.CanonicalAreaName(area)
	if (targetArea == "RU.NOSTR.BBS" || targetArea == "GENERAL") && c.NetworkKey != "" && c.NetworkKey != models.BBS_NETWORK_TAG {
		if c.Area != "" && c.Area != "NETMAIL" && c.Area != "RU.NOSTR.BBS" && c.Area != "GENERAL" {
			targetArea = storage.CanonicalAreaName(c.Area)
		} else if len(c.AreasList) > 1 {
			targetArea = storage.CanonicalAreaName(c.AreasList[1].Name)
		} else {
			targetArea = "GENERAL"
		}
	}
	if targetArea == "" {
		targetArea = storage.CanonicalAreaName(c.Area)
		if targetArea == "" || (targetArea == "RU.NOSTR.BBS" && c.NetworkKey != "" && c.NetworkKey != models.BBS_NETWORK_TAG) {
			if len(c.AreasList) > 1 {
				targetArea = storage.CanonicalAreaName(c.AreasList[1].Name)
			} else {
				targetArea = "NETMAIL"
			}
		}
	}

	if strings.EqualFold(targetArea, storage.CanonicalAreaName(c.Area)) {
		currentVersion := c.GetVisibleTreeVersion()
		if clientVersion > 0 && currentVersion == clientVersion {
			return fmt.Sprintf(`{"unchanged":true,"version":%d}`, currentVersion)
		}
	}

	return e.serializeMessages(c, targetArea)
}

// resolveParentReplyContext looks up the parent message within a thread slice by ReplyToID (or fallback to To nick).
func resolveParentReplyContext(m *models.Message, threadMsgs []*models.Message, idxInThread int) (replyToID, replyToAuthor, replyToSnippet string, replyToIndex int) {
	if m == nil || len(threadMsgs) <= 1 || idxInThread == 0 {
		return "", "", "", 0
	}
	replyToID = m.GetReplyToID()
	if replyToID != "" {
		for i, cand := range threadMsgs {
			if cand != nil && cand.ID == replyToID {
				replyToAuthor = cand.From
				replyToSnippet = cand.FirstMeaningfulLine()
				replyToIndex = i + 1 // 1-based index (#1, #2, ...)
				return
			}
		}
	}
	// Fallback: if m.To is a specific nickname (not "All") and matches an earlier message author in this thread
	toTrim := strings.TrimSpace(m.To)
	if toTrim != "" && !strings.EqualFold(toTrim, "All") {
		upperBound := idxInThread
		if upperBound < 0 || upperBound > len(threadMsgs) {
			upperBound = len(threadMsgs)
		}
		for i := upperBound - 1; i >= 0; i-- {
			cand := threadMsgs[i]
			if cand != nil && cand.ID != m.ID && strings.EqualFold(cand.From, toTrim) {
				replyToID = cand.ID
				replyToAuthor = cand.From
				replyToSnippet = cand.FirstMeaningfulLine()
				replyToIndex = i + 1
				return
			}
		}
	}
	return replyToID, "", "", 0
}

// GetThreadMessagesJSON returns all messages for the specified threadKey or area in chronological order.
func (e *Engine) GetThreadMessagesJSON(area string, threadKey string) string {
	e.mu.RLock()
	c := e.client
	e.mu.RUnlock()

	if c == nil || threadKey == "" {
		return "[]"
	}

	msgs := c.GetThreadMessages(threadKey)
	if len(msgs) == 0 {
		return "[]"
	}

	myPKHex := strings.ToLower(fmt.Sprintf("%x", c.PubKeyBytes))
	myNpub := c.GetNpub()
	myNick := c.Nickname

	ownIDs := make(map[string]bool)
	hasOwn := false
	for _, m := range msgs {
		if m == nil {
			continue
		}
		if myPKHex != "" && (strings.EqualFold(m.FromPK, myPKHex) || strings.EqualFold(m.From, myNick)) {
			hasOwn = true
			if m.ID != "" {
				ownIDs[m.ID] = true
			}
		}
	}

	rootTS := int64(0)
	if msgs[0] != nil {
		rootTS = msgs[0].TS
	}

	var list []TreeRowItem

	for idx, m := range msgs {
		if m == nil {
			continue
		}
		hasAtt, attName, imgURL, attPath := ExtractImageAndAttachment(m)

		msgStatus := m.Status
		if msgStatus == "" {
			msgStatus = "sent"
		}

		isOwn := myPKHex != "" && (strings.EqualFold(m.FromPK, myPKHex) || strings.EqualFold(m.From, c.Nickname))
		isReplyToMe := m.IsReplyToUser(myPKHex, myNpub, myNick, ownIDs)
		repID, repAuthor, repSnippet, repIndex := resolveParentReplyContext(m, msgs, idx)

		peerPK := m.PeerPK
		if peerPK == "" {
			if isOwn && m.To != "" && !strings.EqualFold(m.To, "All") {
				peerPK = c.ResolveTargetPubkey(m.To)
			} else if !isOwn {
				peerPK = m.FromPK
			}
		}

		toPK := m.To
		toNpub := ""
		if len(toPK) == 64 || strings.HasPrefix(toPK, "npub1") {
			toNpub = c.GetNpubForPK(toPK)
		} else if toPK != "" && !strings.EqualFold(toPK, "All") {
			if tpk := c.ResolveTargetPubkey(toPK); tpk != "" {
				toPK = tpk
				toNpub = c.GetNpubForPK(tpk)
			}
		}

		isUnread := false
		if c.Storage != nil && m.ID != "" {
			isUnread = !c.Storage.IsRead(m.ID)
		}

		itemType := "thread_reply"
		if idx == 0 {
			itemType = "thread_root"
		}

		list = append(list, TreeRowItem{
			ID:              m.ID,
			MessageID:       m.ID,
			ThreadKey:       threadKey,
			ItemType:        itemType,
			Depth:           0,
			IsFolded:        false,
			HasChildren:     len(msgs) > 1,
			IsLastReply:     idx == len(msgs)-1,
			IsUnread:        isUnread,
			UnreadCount:     0,
			Area:            area,
			From:            m.From,
			FromPK:          m.FromPK,
			FromNpub:        c.GetNpubForPK(m.FromPK),
			To:              m.To,
			ToPK:            toPK,
			ToNpub:          toNpub,
			PeerPK:          peerPK,
			Subject:         m.Subj,
			Body:            m.Body,
			FormattedDate:   models.FormatTimestamp(m.TS),
			TS:              m.TS,
			RootTS:          rootTS,
			Count:           len(msgs),
			ReplyCount:      len(msgs),
			IsE2E:           m.IsE2E,
			SecurityBadge:   DetermineSecurityBadge(m, c),
			Status:          msgStatus,
			HasAttachment:   hasAtt,
			IsVideo:         (m.MediaAttachment != nil && m.MediaAttachment.IsVideo) || IsVideoFile(attName, ""),
			IsAudio:         (m.MediaAttachment != nil && m.MediaAttachment.IsAudio) || IsAudioFile(attName, ""),
			AttachmentName:  attName,
			AttachmentPath:  attPath,
			ImageURL:        imgURL,
			MediaAttachment: m.MediaAttachment,
			CanDelete:       c.CanDeleteMessage(m),
			IsOwn:           isOwn,
			HasOwnMessages:  hasOwn,
			IsReplyToMe:     isReplyToMe,
			ReplyToID:       repID,
			ReplyToAuthor:   repAuthor,
			ReplyToSnippet:  repSnippet,
			ReplyToIndex:    repIndex,
			IsPinned:        m.IsPinned,
		})
	}

	data, err := json.Marshal(list)
	if err != nil {
		return "[]"
	}
	return string(data)
}

func (e *Engine) serializeMessagesLocked(targetArea string) string {
	return e.serializeMessages(e.client, targetArea)
}

func (e *Engine) serializeMessages(c *client.NostrClient, targetArea string) string {
	if c == nil {
		return "[]"
	}
	items := c.GetVisibleItemsForArea(targetArea)
	myPKHex := strings.ToLower(fmt.Sprintf("%x", c.PubKeyBytes))
	myNpub := c.GetNpub()
	myNick := c.Nickname
	var readMap map[string]bool
	if c.Storage != nil {
		readMap = c.Storage.ReadEvents
	}

	list := make([]TreeRowItem, 0)

	for _, item := range items {
		m := item.Msg
		if m == nil {
			continue
		}
		thKey := ""
		if item.ItemType == "subthread_root" && item.SubThread != nil {
			thKey = item.SubThread.Key
		} else if item.Thread != nil {
			thKey = item.Thread.Key
		} else if item.SubThread != nil {
			thKey = item.SubThread.Key
		}
		if thKey == "" && m.ID != "" {
			thKey = m.ID
		}

		firstLine := m.FirstMeaningfulLine()

		author := m.From
		dispText := m.Subj
		if item.ItemType == "peer_root" {
			if item.Thread != nil && item.Thread.Title != "" {
				author = item.Thread.Title
			}
			dispText = fmt.Sprintf("🔒 Direct Messages (%d)", item.Count)
		} else if item.ItemType == "subthread_root" {
			if item.SubThread != nil && item.SubThread.Title != "" {
				dispText = item.SubThread.Title
			}
		} else if item.ItemType == "thread_reply" {
			if firstLine != "" && (dispText == "" || strings.HasPrefix(strings.ToLower(dispText), "re:")) {
				dispText = firstLine
			}
		}
		if dispText == "" {
			if firstLine != "" {
				dispText = firstLine
			} else {
				dispText = "(No subject)"
			}
		}

		hasAtt, attName, imgURL, attPath := ExtractImageAndAttachment(m)

		msgStatus := m.Status
		if msgStatus == "" {
			msgStatus = "sent"
		}

		displayTS := m.TS
		rootTS := m.TS
		var ownIDs map[string]bool
		hasOwn := false
		unreadToMe := 0
		anyToMe := false
		lastReplyFrom := ""
		lastReplyTo := ""
		lastReplyText := ""
		lastReplyDate := ""
		lastReplyIsToMe := false
		var threadMsgs []*models.Message

		if item.Thread != nil {
			if rootM := item.Thread.GetRootMessage(); rootM != nil {
				rootTS = rootM.TS
			}
			unreadToMe, anyToMe, hasOwn = item.Thread.GetUnreadReplyToMeCount(readMap, myPKHex, myNpub, myNick)
			ownIDs, _ = item.Thread.BuildOwnMsgIDMap(myPKHex, myNick)
			threadMsgs = item.Thread.GetMessages()
			if item.ItemType == "thread_root" || item.ItemType == "peer_root" {
				if lastMsg := item.Thread.GetLastMessage(); lastMsg != nil {
					displayTS = lastMsg.TS
					if len(threadMsgs) > 1 {
						lastReplyFrom = lastMsg.From
						lastReplyTo = lastMsg.To
						lastReplyText = lastMsg.FirstMeaningfulLine()
						lastReplyDate = models.FormatTimestamp(lastMsg.TS)
						lastReplyIsToMe = lastMsg.IsReplyToUser(myPKHex, myNpub, myNick, ownIDs)
					}
				}
			}
		}

		isOwn := myPKHex != "" && (strings.EqualFold(m.FromPK, myPKHex) || strings.EqualFold(m.From, c.Nickname))
		if isOwn {
			hasOwn = true
		}

		isReplyToMe := m.IsReplyToUser(myPKHex, myNpub, myNick, ownIDs)
		if item.ItemType == "thread_root" && item.IsFolded && (unreadToMe > 0 || anyToMe) {
			isReplyToMe = true
		}

		msgIdxInThread := -1
		for i, tm := range threadMsgs {
			if tm != nil && tm.ID == m.ID {
				msgIdxInThread = i
				break
			}
		}
		repID, repAuthor, repSnippet, repIndex := resolveParentReplyContext(m, threadMsgs, msgIdxInThread)

		peerPK := m.PeerPK
		if peerPK == "" {
			if isOwn && m.To != "" && !strings.EqualFold(m.To, "All") {
				peerPK = c.ResolveTargetPubkey(m.To)
			} else if !isOwn {
				peerPK = m.FromPK
			}
		}

		toPK := m.To
		toNpub := ""
		if len(toPK) == 64 || strings.HasPrefix(toPK, "npub1") {
			toNpub = c.GetNpubForPK(toPK)
		} else if toPK != "" && !strings.EqualFold(toPK, "All") {
			if tpk := c.ResolveTargetPubkey(toPK); tpk != "" {
				toPK = tpk
				toNpub = c.GetNpubForPK(tpk)
			}
		}

		list = append(list, TreeRowItem{
			ID:                   m.ID,
			MessageID:            m.ID,
			ThreadKey:            thKey,
			ItemType:             item.ItemType,
			Depth:                item.Depth,
			IsFolded:             item.IsFolded,
			HasChildren:          item.HasChildren || item.Count > 1,
			IsLastReply:          item.IsLastReply,
			IsUnread:             item.IsUnread,
			UnreadCount:          item.UnreadCount,
			UnreadReplyToMeCount: unreadToMe,
			Area:                 targetArea,
			From:                 author,
			FromPK:               m.FromPK,
			FromNpub:             c.GetNpubForPK(m.FromPK),
			To:                   m.To,
			ToPK:                 toPK,
			ToNpub:               toNpub,
			PeerPK:               peerPK,
			Subject:              dispText,
			FirstLine:            firstLine,
			DisplayText:          dispText,
			Body:                 m.Body,
			FormattedDate:        models.FormatTimestamp(displayTS),
			TS:                   displayTS,
			RootTS:               rootTS,
			Count:                item.Count,
			ReplyCount:           item.Count,
			IsE2E:                m.IsE2E,
			SecurityBadge:        DetermineSecurityBadge(m, c),
			Status:               msgStatus,
			HasAttachment:        hasAtt,
			IsVideo:              (m.MediaAttachment != nil && m.MediaAttachment.IsVideo) || IsVideoFile(attName, ""),
			IsAudio:              (m.MediaAttachment != nil && m.MediaAttachment.IsAudio) || IsAudioFile(attName, ""),
			AttachmentName:       attName,
			AttachmentPath:       attPath,
			ImageURL:             imgURL,
			MediaAttachment:      m.MediaAttachment,
			CanDelete:            c.CanDeleteMessage(m),
			IsOwn:                isOwn,
			HasOwnMessages:       hasOwn,
			IsReplyToMe:          isReplyToMe,
			ReplyToID:            repID,
			ReplyToAuthor:        repAuthor,
			ReplyToSnippet:       repSnippet,
			ReplyToIndex:         repIndex,
			LastReplyFrom:        lastReplyFrom,
			LastReplyTo:          lastReplyTo,
			LastReplyText:        lastReplyText,
			LastReplyDate:        lastReplyDate,
			LastReplyIsToMe:      lastReplyIsToMe,
			IsPinned:             (item.Thread != nil && item.Thread.IsPinned) || m.IsPinned || item.IsPinned,
		})
	}

	data, err := json.Marshal(list)
	if err != nil {
		return "[]"
	}
	return string(data)
}

// SendMessage publishes a new message or reply to an area or target.
func (e *Engine) SendMessage(area, target, subject, body string, isPrivate bool, replyToID, attachPath string) error {
	e.mu.RLock()
	c := e.client
	e.mu.RUnlock()

	if c == nil {
		return errors.New("client not connected")
	}

	targetArea := strings.ToUpper(strings.TrimSpace(area))
	if (targetArea == "RU.NOSTR.BBS" || targetArea == "GENERAL") && c.NetworkKey != "" && c.NetworkKey != models.BBS_NETWORK_TAG {
		if len(c.AreasList) > 1 {
			targetArea = c.AreasList[1].Name
		}
	}
	if targetArea != "" && c.Area != targetArea {
		c.SwitchArea(targetArea)
	}

	bodyClean := strings.ReplaceAll(body, "\r\n", "\n")
	bodyClean = strings.ReplaceAll(bodyClean, "\r", "\n")
	sigCfg := e.GetEchoSignatureSettings()
	signedBody := models.AppendConfiguredEchoSignature(bodyClean, targetArea, c.GetNpub(), sigCfg.RandomEnabled, sigCfg.CustomText)

	ok, errMsg := c.PostMessage(target, subject, signedBody, isPrivate, replyToID, attachPath)
	if !ok {
		return errors.New(errMsg)
	}
	return nil
}

// RetryMessage triggers re-sending an unconfirmed or pending outbox message.
func (e *Engine) RetryMessage(msgID string) error {
	e.mu.RLock()
	c := e.client
	e.mu.RUnlock()

	if c == nil {
		return errors.New("client not initialized")
	}
	ok, errMsg := c.RetryMessage(msgID)
	if !ok {
		return errors.New(errMsg)
	}
	return nil
}

// RetryOutbox retries broadcasting all pending unconfirmed messages.
func (e *Engine) RetryOutbox() {
	e.mu.RLock()
	c := e.client
	e.mu.RUnlock()
	if c != nil {
		c.RetryPendingOutbox()
	}
}

// DeleteMessage deletes a message locally and broadcasts Nostr NIP-09 deletion event (Kind 5).
func (e *Engine) DeleteMessage(msgID string) error {
	e.mu.Lock()
	defer e.mu.Unlock()

	if e.client == nil {
		return errors.New("client not connected")
	}

	ok, errMsg := e.client.DeleteMessage(msgID)
	if !ok {
		return errors.New(errMsg)
	}
	return nil
}

// PurgeMessages deletes old messages in an area older than days count.
func (e *Engine) PurgeMessages(area string, days int, keepOwn bool) (int, error) {
	e.mu.Lock()
	defer e.mu.Unlock()

	if e.client == nil {
		return 0, errors.New("client not connected")
	}
	return e.client.PurgeMessages(area, days, keepOwn)
}

// MarkMessageAsRead marks a message as read.
func (e *Engine) MarkMessageAsRead(msgID string) {
	e.MarkMessageRead(msgID)
}

// MarkThreadAsRead marks all messages in a thread as read.
func (e *Engine) MarkThreadAsRead(area, threadKey string) {
	e.MarkThreadRead(area, threadKey)
}

// DeleteThread deletes an entire message thread if authorized.
func (e *Engine) DeleteThread(threadKey string) error {
	e.mu.Lock()
	defer e.mu.Unlock()

	if e.client == nil {
		return errors.New("client not connected")
	}

	var targetTh *models.MessageThread
	for _, th := range e.client.Threads {
		if th.Key == threadKey {
			targetTh = th
			break
		}
	}
	if targetTh == nil {
		return errors.New("thread not found")
	}

	ok, msg := e.client.DeleteThread(targetTh)
	if !ok {
		return errors.New(msg)
	}
	return nil
}

// DeleteMessageBranch deletes a message and all its replies.
func (e *Engine) DeleteMessageBranch(msgID string) error {
	e.mu.Lock()
	defer e.mu.Unlock()

	if e.client == nil {
		return errors.New("client not connected")
	}

	ok, msg, _ := e.client.DeleteMessageBranch(msgID)
	if !ok {
		return errors.New(msg)
	}
	return nil
}

// BlockAuthor blocks an author globally or in a specific area.
func (e *Engine) BlockAuthor(pubkey, nick, reason, area string, asModerator bool) error {
	e.mu.Lock()
	defer e.mu.Unlock()

	if e.client == nil {
		return errors.New("client not connected")
	}

	return e.client.BlockAuthor(pubkey, nick, reason, area, asModerator)
}

// UnblockAuthor removes a block on an author.
func (e *Engine) UnblockAuthor(pubkey string) error {
	e.mu.Lock()
	defer e.mu.Unlock()

	if e.client == nil {
		return errors.New("client not connected")
	}

	return e.client.UnblockAuthor(pubkey)
}

// GetBlockedUsersJSON returns blocked users in JSON format.
func (e *Engine) GetBlockedUsersJSON() string {
	e.mu.RLock()
	c := e.client
	e.mu.RUnlock()

	if c == nil {
		return `{"users": [], "apply_moderator_bans": true}`
	}

	list := c.GetBlockedUsers()
	resp := map[string]interface{}{
		"ok":                   true,
		"users":                list,
		"apply_moderator_bans": c.ApplyModeratorBans,
	}
	data, _ := json.Marshal(resp)
	return string(data)
}

// ToggleApplyModeratorBans toggles enforcement of moderator bans.
func (e *Engine) ToggleApplyModeratorBans() bool {
	e.mu.Lock()
	defer e.mu.Unlock()

	if e.client == nil {
		return false
	}
	return e.client.ToggleApplyModeratorBans()
}

// PinMessage pins a specific message in an area (moderator/author only).
func (e *Engine) PinMessage(area, msgID string) error {
	if e.client == nil {
		return fmt.Errorf("client not running")
	}
	return e.client.PinMessage(area, msgID)
}

// UnpinMessage unpins the message in an area (moderator/author only).
func (e *Engine) UnpinMessage(area string) error {
	if e.client == nil {
		return fmt.Errorf("client not running")
	}
	return e.client.UnpinMessage(area)
}

// IsAreaModerator checks if the current user is author/moderator of the area.
func (e *Engine) IsAreaModerator(area string) bool {
	if e.client == nil {
		return false
	}
	return e.client.IsAreaModerator(area)
}

