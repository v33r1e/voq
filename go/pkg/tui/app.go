package tui

import (
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	"nostr_bbs/pkg/client"
	"nostr_bbs/pkg/core"
	"nostr_bbs/pkg/models"
)

var (
	lastRenderedHDID string
	appFB            *FrameBuffer
	wrapCacheMu      sync.RWMutex
	wrapCache        = make(map[string][]string)
	tuiSearchFilter  string
)

func matchesTUISearch(item *models.VisibleTreeItem, query string, c *client.NostrClient) bool {
	if query == "" {
		return true
	}
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return true
	}

	m := item.Msg
	if m == nil && item.Thread != nil && len(item.Thread.Messages) > 0 {
		m = item.Thread.Messages[0]
	}

	// 1. Sender: author, pubkey, or resolved nickname
	if m != nil {
		if strings.Contains(strings.ToLower(m.From), q) ||
			strings.Contains(strings.ToLower(m.FromPK), q) ||
			strings.Contains(strings.ToLower(c.ResolveNick(m.FromPK)), q) {
			return true
		}
	} else if item.Thread != nil {
		if strings.Contains(strings.ToLower(c.ResolveNick(item.Thread.PeerPK)), q) {
			return true
		}
	}

	// 2. Recipient: to, peer_pk, or resolved recipient
	if m != nil {
		if strings.Contains(strings.ToLower(m.To), q) ||
			strings.Contains(strings.ToLower(m.PeerPK), q) ||
			strings.Contains(strings.ToLower(m.PeerNick), q) ||
			strings.Contains(strings.ToLower(c.ResolveNick(m.PeerPK)), q) {
			return true
		}
	}

	// 3. Subject, Body, and lines
	if m != nil {
		if strings.Contains(strings.ToLower(m.Subj), q) ||
			strings.Contains(strings.ToLower(m.Body), q) {
			return true
		}
	}
	if item.Thread != nil && strings.Contains(strings.ToLower(item.Thread.Title), q) {
		return true
	}
	if item.SubThread != nil && strings.Contains(strings.ToLower(item.SubThread.Title), q) {
		return true
	}
	if strings.Contains(strings.ToLower(item.FormattedLine), q) || strings.Contains(strings.ToLower(item.Title), q) {
		return true
	}

	// 4. Date and time
	if m != nil {
		if strings.Contains(strings.ToLower(m.DateStr), q) ||
			strings.Contains(strings.ToLower(models.FormatTimestamp(m.TS)), q) {
			return true
		}
	}

	return false
}

func filterTUIVisibleItems(items []*models.VisibleTreeItem, query string, c *client.NostrClient) []*models.VisibleTreeItem {
	if query == "" {
		return items
	}
	res := make([]*models.VisibleTreeItem, 0, len(items))
	for _, it := range items {
		if matchesTUISearch(it, query, c) {
			res = append(res, it)
		}
	}
	return res
}

func getCachedWrapText(msgID string, text string, maxW int) []string {
	key := fmt.Sprintf("%s_%d", msgID, maxW)
	if msgID == "" {
		key = fmt.Sprintf("h%d_%d", len(text), maxW)
	}
	wrapCacheMu.RLock()
	if cached, ok := wrapCache[key]; ok {
		wrapCacheMu.RUnlock()
		return cached
	}
	wrapCacheMu.RUnlock()

	lines := WrapText(text, maxW)

	wrapCacheMu.Lock()
	if len(wrapCache) > 500 {
		wrapCache = make(map[string][]string)
	}
	wrapCache[key] = lines
	wrapCacheMu.Unlock()
	return lines
}

func RunTUI(c *client.NostrClient) error {
	termState, err := MakeRaw()
	if err != nil {
		return err
	}
	defer func() {
		termState.Restore()
		RestoreScreen()
	}()

	ClearScreen()

	c.IsTUIActive.Store(true)
	defer c.IsTUIActive.Store(false)

	// Start relay network workers & background snapshot updater
	c.StartRelays()

	keyChan := make(chan KeyEvent, 128)
	go func() {
		buf := make([]byte, 64)
		for c.Running {
			n, err := os.Stdin.Read(buf)
			if err != nil {
				time.Sleep(10 * time.Millisecond)
				continue
			}
			if n <= 0 {
				continue
			}
			events := ParseKeyEvents(buf[:n])
			for _, ev := range events {
				keyChan <- ev
			}
		}
	}()

	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()

	// Show any pending security upgrade notices on first launch
	if notice := core.GetAndClearSecurityUpgradeNotice(); notice != "" {
		InfoBox(keyChan, " 🛡️ SECURITY UPGRADE NOTICE ", notice)
		ClearScreen()
	}
	if rNotice := core.GetAndClearDatabaseResetNotice(); rNotice != "" {
		InfoBox(keyChan, " ⚠️ DATABASE NOTICE ", rNotice)
		ClearScreen()
	}

	// Register TUI update notifier callback
	updateNotificationChan := make(chan struct{}, 1)
	c.OnUpdateAvailable = func(m *core.UpdateManifest, signers []string) {
		select {
		case updateNotificationChan <- struct{}{}:
		default:
		}
	}

	if initURI := ConsumeInitialDeepLink(); initURI != "" {
		res, errMsg := ResolveTUIDeepLink(c, initURI, GetLanguage())
		if errMsg != "" {
			InfoBox(keyChan, " 🔒 VOQ DEEP LINK ", errMsg)
			ClearScreen()
			c.SetStatus(errMsg)
		} else if res != nil && res.DeepLink != nil {
			if res.NeedsNetworkSwitch && res.TargetNetworkKey != "" {
				c.SetStatus("🔗 Switched network for deep link")
			} else if res.DeepLink.Type == models.DeepLinkTypeUser {
				pkHex := res.DeepLink.PubKeyHex
				nick := c.ResolveNick(pkHex)
				if nick == "" || nick == pkHex {
					nick = res.DeepLink.NameHint
				}
				if nick == "" {
					nick = res.DeepLink.Npub
				}
				P2PChatModalDialog(c, keyChan, nick, pkHex)
				ClearScreen()
			} else if res.DeepLink.Type == models.DeepLinkTypePost {
				if res.DeepLink.Area != "" {
					c.SwitchArea(res.DeepLink.Area)
				}
				c.SetStatus("🔗 Deep link post: " + res.DeepLink.EventID)
			}
		}
	}

	curSnap := c.RefreshSnapshotNow()
	selectedRowIdx := c.SelectedRowIdx
	topListScroll := 0
	readerScroll := 0

	renderApp(c, curSnap, &selectedRowIdx, &topListScroll, &readerScroll, termState, keyChan)

	// Check if update is already available on startup
	if st := c.GetUpdateStatus(); st["has_update"] == true {
		curCode, curName := core.GetCurrentAppVersion()
		updCode, _ := st["update_version_code"].(int)
		updName, _ := st["update_version_name"].(string)
		cleanCur := core.CleanVersionName(curName)
		cleanUpd := core.CleanVersionName(updName)
		sameVer := (curCode > 0 && updCode <= curCode) || (cleanCur != "" && cleanCur == cleanUpd)
		if !sameVer {
			if curDis, _ := st["dismissed_version"].(int); curDis < curCode {
				select {
				case updateNotificationChan <- struct{}{}:
				default:
				}
			}
		}
	}

	for c.Running {
		select {
		case ev := <-keyChan:
			handleKeyEvent(c, ev, termState, keyChan, &curSnap, &selectedRowIdx, &topListScroll, &readerScroll)
			// Drain any queued rapid key events (e.g. held-down Arrow Up / Down) for lag-free navigation
		drainLoop:
			for {
				select {
				case nextEv := <-keyChan:
					handleKeyEvent(c, nextEv, termState, keyChan, &curSnap, &selectedRowIdx, &topListScroll, &readerScroll)
				default:
					break drainLoop
				}
			}
			renderApp(c, curSnap, &selectedRowIdx, &topListScroll, &readerScroll, termState, keyChan)
		case <-updateNotificationChan:
			SoftwareUpdateDialog(c, keyChan)
			curSnap = c.RefreshSnapshotNow()
			ClearScreen()
			renderApp(c, curSnap, &selectedRowIdx, &topListScroll, &readerScroll, termState, keyChan)
		case <-ticker.C:
			// Fetch background snapshot update (0 locks, instant cached read)
			curSnap = c.GetTUISnapshotFast()
			renderApp(c, curSnap, &selectedRowIdx, &topListScroll, &readerScroll, termState, keyChan)
		}
	}
	return nil
}

func handleKeyEvent(c *client.NostrClient, ev KeyEvent, termState *TermState, keyChan chan KeyEvent, snap *client.TUISnapshot, selectedRowIdx, topListScroll, readerScroll *int) {
	if ev.Type == KeyEsc {
		if tuiSearchFilter != "" {
			tuiSearchFilter = ""
			c.SetStatus("Search filter cleared")
			*snap = c.RefreshSnapshotNow()
			*selectedRowIdx = 0
			*topListScroll = 0
			*readerScroll = 0
			ClearScreen()
			return
		}
	}

	if ev.Type == KeyF4 || (ev.Type == KeyRune && (ev.Rune == '/' || ev.Rune == 6 /* Ctrl+F */)) {
		query := InputBox(keyChan, T("search_dialog_title"), T("search_dialog_prompt"), tuiSearchFilter)
		tuiSearchFilter = strings.TrimSpace(query)
		if tuiSearchFilter != "" {
			c.SetStatus(fmt.Sprintf("🔍 Filter: \"%s\" (Press Esc to clear)", tuiSearchFilter))
		} else {
			c.SetStatus("Search filter cleared")
		}
		*snap = c.RefreshSnapshotNow()
		*selectedRowIdx = 0
		*topListScroll = 0
		*readerScroll = 0
		ClearScreen()
		return
	}

	if ev.Type == KeyF9 {
		NetworkDirectoryDialog(c, keyChan)
		*snap = c.RefreshSnapshotNow()
		ClearScreen()
		return
	}

	if ev.Type == KeyF2 {
		EchoSignatureSettingsDialog(c, keyChan)
		*snap = c.RefreshSnapshotNow()
		ClearScreen()
		return
	}

	if ev.Type == KeyF10 {
		SoftwareUpdateDialog(c, keyChan)
		*snap = c.RefreshSnapshotNow()
		ClearScreen()
		return
	}

	visible := snap.VisibleItems
	if tuiSearchFilter != "" {
		visible = filterTUIVisibleItems(visible, tuiSearchFilter, c)
	}
	totalRows := len(visible)

	if ev.Type == KeyRune && ev.Rune == 25 /* Ctrl+Y: Share Deep Link */ {
		activeMsgID := ""
		if *selectedRowIdx >= 0 && *selectedRowIdx < totalRows {
			it := visible[*selectedRowIdx]
			if it != nil && it.Msg != nil && !it.Msg.IsE2E && it.Msg.ID != "" {
				activeMsgID = it.Msg.ID
			}
		}
		ShareCurrentTUIItem(c, snap.Area, activeMsgID)
		*snap = c.RefreshSnapshotNow()
		return
	}

	// Ultra-fast local directional navigation with strict bounds clamping (0 calls to client engine, 0 locks)
	switch ev.Type {
	case KeyDown:
		if *selectedRowIdx < totalRows-1 {
			(*selectedRowIdx)++
		}
		*readerScroll = 0
		return
	case KeyUp:
		if *selectedRowIdx > 0 {
			(*selectedRowIdx)--
		}
		*readerScroll = 0
		return
	case KeyPageDown:
		*selectedRowIdx = min(max(0, totalRows-1), *selectedRowIdx+10)
		*readerScroll = 0
		return
	case KeyPageUp:
		if *selectedRowIdx > 10 {
			*selectedRowIdx -= 10
		} else {
			*selectedRowIdx = 0
		}
		*readerScroll = 0
		return
	case KeyHome:
		*selectedRowIdx = 0
		*readerScroll = 0
		return
	case KeyEnd:
		*selectedRowIdx = max(0, totalRows-1)
		*readerScroll = 0
		return
	case KeyRight: // Expand current folded topic/thread
		if *selectedRowIdx >= 0 && *selectedRowIdx < totalRows {
			item := visible[*selectedRowIdx]
			if item.ItemType == "subthread_root" && item.SubThread != nil && item.SubThread.IsFolded {
				item.SubThread.IsFolded = false
				c.InvalidateVisibleTree()
				*snap = c.RefreshSnapshotNow()
			} else if item.ItemType == "peer_root" && item.Thread != nil && item.Thread.IsFolded {
				item.Thread.IsFolded = false
				c.InvalidateVisibleTree()
				*snap = c.RefreshSnapshotNow()
			} else if item.ItemType == "thread_root" && item.Thread != nil && item.Thread.IsFolded && item.Count > 1 {
				item.Thread.IsFolded = false
				c.InvalidateVisibleTree()
				*snap = c.RefreshSnapshotNow()
			}
		}
		return
	case KeyLeft: // Collapse current open topic/thread or jump to root
		if *selectedRowIdx >= 0 && *selectedRowIdx < totalRows {
			item := visible[*selectedRowIdx]
			if item.ItemType == "subthread_root" && item.SubThread != nil && !item.SubThread.IsFolded {
				item.SubThread.IsFolded = true
				c.InvalidateVisibleTree()
				*snap = c.RefreshSnapshotNow()
			} else if item.ItemType == "peer_root" && item.Thread != nil && !item.Thread.IsFolded {
				item.Thread.IsFolded = true
				c.InvalidateVisibleTree()
				*snap = c.RefreshSnapshotNow()
			} else if item.ItemType == "thread_root" && item.Thread != nil && !item.Thread.IsFolded && item.Count > 1 {
				item.Thread.IsFolded = true
				c.InvalidateVisibleTree()
				*snap = c.RefreshSnapshotNow()
			} else if item.ItemType == "thread_reply" {
				// Jump to parent thread root
				for idx := *selectedRowIdx - 1; idx >= 0; idx-- {
					if visible[idx].Thread == item.Thread && (visible[idx].ItemType == "thread_root" || visible[idx].ItemType == "subthread_root" || visible[idx].ItemType == "peer_root") {
						*selectedRowIdx = idx
						*readerScroll = 0
						break
					}
				}
			}
		}
		return
	}

	if ev.Type == KeyEnter || ev.Type == KeyF3 {
		if *selectedRowIdx >= 0 && *selectedRowIdx < totalRows {
			item := visible[*selectedRowIdx]
			if item.ItemType == "subthread_root" && item.SubThread != nil {
				item.SubThread.IsFolded = !item.SubThread.IsFolded
				c.InvalidateVisibleTree()
				*snap = c.RefreshSnapshotNow()
			} else if item.ItemType == "peer_root" {
				item.Thread.IsFolded = !item.Thread.IsFolded
				c.InvalidateVisibleTree()
				*snap = c.RefreshSnapshotNow()
			} else if item.ItemType == "thread_root" && item.Count > 1 && item.Thread != nil && item.Thread.IsFolded {
				item.Thread.IsFolded = false
				c.InvalidateVisibleTree()
				*snap = c.RefreshSnapshotNow()
			} else if item.Msg != nil {
				if item.Msg.IsE2E || c.Area == "NETMAIL" {
					peerPK := item.Msg.PeerPK
					peerNick := item.Msg.PeerNick
					if peerPK == "" && item.Thread != nil {
						peerPK = item.Thread.PeerPK
					}
					if peerNick == "" && peerPK != "" {
						peerNick = c.ResolveNick(peerPK)
					}
					if peerPK != "" {
						P2PChatModalDialog(c, keyChan, peerNick, peerPK)
						ClearScreen()
					} else {
						ViewMessageModalDialog(c, keyChan, item.Msg)
						ClearScreen()
					}
				} else {
					ViewMessageModalDialog(c, keyChan, item.Msg)
					ClearScreen()
				}
				*snap = c.RefreshSnapshotNow()
			}
			if item.Msg != nil && item.Msg.ID != "" && c.Storage != nil {
				c.Storage.MarkAsRead(item.Msg.ID)
				c.InvalidateVisibleTree()
				*snap = c.RefreshSnapshotNow()
				go func() { _ = c.Storage.SaveReadEvents() }()
			}
		}
		return
	}
	if ev.Type == KeyDelete || (ev.Type == KeyRune && (ev.Rune == 'D' || ev.Rune == 'd' || ev.Rune == 4 /* Ctrl+D */)) {
		if *selectedRowIdx >= 0 && *selectedRowIdx < len(visible) {
			item := visible[*selectedRowIdx]
			if item.ItemType == "peer_root" {
				ans := InputBox(keyChan, T("delete_chat_title"), T("delete_chat_prompt", item.Title, item.Count), "n")
				if strings.ToLower(ans) == "y" || ans == "1" {
					if item.Thread != nil && item.Thread.PeerPK != "" {
						_, msg, _ := c.DeleteChatHistory(item.Thread.PeerPK)
						c.SetStatus(msg)
					} else if item.Thread != nil {
						_, msg := c.DeleteThread(item.Thread)
						c.SetStatus(msg)
					}
					*snap = c.RefreshSnapshotNow()
					ClearScreen()
				}
			} else if item.ItemType == "subthread_root" && item.Thread != nil && item.SubThread != nil {
				if !c.CanDeleteSubThread(item.Thread, item.SubThread) {
					c.SetStatus("⚠️ Only the topic author or a moderator can delete the topic")
					return
				}
				ans := InputBox(keyChan, T("delete_topic_title"), T("delete_topic_prompt", item.SubThread.Title, item.Count), "n")
				if strings.ToLower(ans) == "y" || ans == "1" {
					_, msg := c.DeleteSubThread(item.Thread, item.SubThread)
					c.SetStatus(msg)
					*snap = c.RefreshSnapshotNow()
					ClearScreen()
				}
			} else if item.Msg != nil {
				if !c.CanDeleteMessage(item.Msg) {
					c.SetStatus("⚠️ Only the message author or a moderator can delete the message")
					return
				}
				ans := InputBox(keyChan, T("delete_dialog_title"), T("delete_options_prompt"), "1")
				if ans == "1" {
					_, msg := c.DeleteMessage(item.Msg.ID)
					c.SetStatus(msg)
					*snap = c.RefreshSnapshotNow()
					ClearScreen()
				} else if ans == "2" {
					_, msg, _ := c.DeleteMessageBranch(item.Msg.ID)
					c.SetStatus(msg)
					*snap = c.RefreshSnapshotNow()
					ClearScreen()
				}
			} else if item.Thread != nil {
				if !c.CanDeleteThread(item.Thread) {
					c.SetStatus("⚠️ Only the thread author or a moderator can delete the thread")
					return
				}
				ans := InputBox(keyChan, T("delete_branch_title"), T("delete_branch_prompt", item.Thread.Title, item.Count), "n")
				if strings.ToLower(ans) == "y" || ans == "1" {
					_, msg := c.DeleteThread(item.Thread)
					c.SetStatus(msg)
					*snap = c.RefreshSnapshotNow()
					ClearScreen()
				}
			}
		}
		return
	}

	if ev.Type == KeyF6 || (ev.Type == KeyRune && ev.Rune == 23 /* Ctrl+W */) {
		gw := c.ToggleGiftWrapMode()
		if gw {
			c.SetStatus("🛡️ NIP-59 Gift Wrap: ENABLED (sender hidden)")
		} else {
			c.SetStatus("🛡️ NIP-59 Gift Wrap: DISABLED (plain NIP-04 DM)")
		}
		*snap = c.RefreshSnapshotNow()
		return
	}

	if ev.Type == KeyF7 || (ev.Type == KeyRune && ev.Rune == 5 /* Ctrl+E */) {
		eph := c.ToggleEphemeralMode()
		if eph {
			c.SetStatus("⚡ Ephemeral P2P messages: ENABLED (not stored on relays)")
		} else {
			c.SetStatus("⚡ Ephemeral P2P messages: DISABLED (stored on relays)")
		}
		*snap = c.RefreshSnapshotNow()
		return
	}

	if ev.Type == KeyF8 || (ev.Type == KeyRune && ev.Rune == 2 /* Ctrl+B */) {
		burn := c.ToggleBurnOnReadMode()
		if burn {
			c.SetStatus("🔥 Burn-on-Read messages: ENABLED")
		} else {
			c.SetStatus("🔥 Burn-on-Read messages: DISABLED")
		}
		*snap = c.RefreshSnapshotNow()
		return
	}

	if ev.Type != KeyRune {
		return
	}

	r := ev.Rune
	switch r {
	case 23: // Ctrl+W
		gw := c.ToggleGiftWrapMode()
		if gw {
			c.SetStatus("🛡️ NIP-59 Gift Wrap: ENABLED (sender hidden)")
		} else {
			c.SetStatus("🛡️ NIP-59 Gift Wrap: DISABLED (plain NIP-04 DM)")
		}
		*snap = c.RefreshSnapshotNow()
	case 5: // Ctrl+E
		eph := c.ToggleEphemeralMode()
		if eph {
			c.SetStatus("⚡ Ephemeral P2P messages: ENABLED (not stored on relays)")
		} else {
			c.SetStatus("⚡ Ephemeral P2P messages: DISABLED (stored on relays)")
		}
		*snap = c.RefreshSnapshotNow()
	case 2: // Ctrl+B
		burn := c.ToggleBurnOnReadMode()
		if burn {
			c.SetStatus("🔥 Burn-on-Read messages: ENABLED")
		} else {
			c.SetStatus("🔥 Burn-on-Read messages: DISABLED")
		}
		*snap = c.RefreshSnapshotNow()
	case 'q', 'Q', 3: // Ctrl+C or Q
		c.Close()
	case 'j', 'J': // Down (vim-style)
		if *selectedRowIdx < totalRows-1 {
			(*selectedRowIdx)++
			*readerScroll = 0
		}
	case 'k': // Up (vim-style)
		if *selectedRowIdx > 0 {
			(*selectedRowIdx)--
			*readerScroll = 0
		}
	case 'K': // Shift+K: Block author of current message (or open kill-list if on folder)
		if *selectedRowIdx >= 0 && *selectedRowIdx < len(visible) {
			m := visible[*selectedRowIdx].Msg
			if m != nil && m.FromPK != "" {
				BlockAuthorDialog(c, keyChan, m)
				ClearScreen()
			} else {
				KillListDialog(c, keyChan)
				ClearScreen()
			}
		} else {
			KillListDialog(c, keyChan)
			ClearScreen()
		}
		*snap = c.RefreshSnapshotNow()
	case '[', '{': // Reader scroll up
		if *readerScroll > 0 {
			(*readerScroll)--
		}
	case ']', '}': // Reader scroll down
		(*readerScroll)++
	case ' ': // Space: toggle folding or mark read
		if *selectedRowIdx >= 0 && *selectedRowIdx < len(visible) {
			item := visible[*selectedRowIdx]
			if item.ItemType == "subthread_root" && item.SubThread != nil {
				item.SubThread.IsFolded = !item.SubThread.IsFolded
				c.InvalidateVisibleTree()
				*snap = c.RefreshSnapshotNow()
			} else if item.ItemType == "peer_root" {
				item.Thread.IsFolded = !item.Thread.IsFolded
				c.InvalidateVisibleTree()
				*snap = c.RefreshSnapshotNow()
			} else if item.ItemType == "thread_root" && item.Count > 1 {
				item.Thread.IsFolded = !item.Thread.IsFolded
				c.InvalidateVisibleTree()
				*snap = c.RefreshSnapshotNow()
			}
			if item.Msg != nil && item.Msg.ID != "" && c.Storage != nil {
				c.Storage.MarkAsRead(item.Msg.ID)
				c.InvalidateVisibleTree()
				*snap = c.RefreshSnapshotNow()
				go func() { _ = c.Storage.SaveReadEvents() }()
			}
		}
	case '<', ',': // Previous Echo Area (Fast Switch)
		newArea := c.PrevArea()
		c.SetStatus(fmt.Sprintf("📂 Echo conference: %s", c.GetDisplayArea(newArea)))
		*snap = c.RefreshSnapshotNow()
		*selectedRowIdx = 0
		*topListScroll = 0
		*readerScroll = 0
		ClearScreen()
	case '>', '.': // Next Echo Area (Fast Switch)
		newArea := c.NextArea()
		c.SetStatus(fmt.Sprintf("📂 Echo conference: %s", c.GetDisplayArea(newArea)))
		*snap = c.RefreshSnapshotNow()
		*selectedRowIdx = 0
		*topListScroll = 0
		*readerScroll = 0
		ClearScreen()
	case 'b', 'B': // Address Book
		AddressBookDialog(c, keyChan, "manage")
		*snap = c.RefreshSnapshotNow()
		ClearScreen()
	case 'i', 'I': // Identity / Profile Switcher
		SwitchProfileDialog(c, keyChan)
		*snap = c.RefreshSnapshotNow()
		ClearScreen()
	case 'w', 'W': // Workspace / Network Key Switcher
		SwitchNetworkDialog(c, keyChan)
		*snap = c.RefreshSnapshotNow()
		ClearScreen()
	case 'g': // GroupChat (Echo Conference Topic)
		topic := "General Chat"
		if *selectedRowIdx >= 0 && *selectedRowIdx < len(visible) {
			it := visible[*selectedRowIdx]
			// STRICT SECURITY: Never use peer_chat or E2E messages as group chat topic!
			if it.Thread != nil && it.Thread.ThreadType != "peer_chat" && (it.Msg == nil || !it.Msg.IsE2E) {
				if it.Thread.Title != "" && it.Thread.Title != "Direct Message (E2E)" {
					topic = it.Thread.Title
				}
			}
		}
		GroupChatModalDialog(c, keyChan, topic)
		*snap = c.RefreshSnapshotNow()
		ClearScreen()
	case 'G', 7 /* Ctrl+G */ : // Secret Groups (Zero-Knowledge, Graph-Resistant)
		openedDirect := false
		if *selectedRowIdx >= 0 && *selectedRowIdx < len(visible) {
			if m := visible[*selectedRowIdx].Msg; m != nil && m.Body != "" {
				if idx := strings.Index(strings.ToLower(m.Body), "voq://secret-group?"); idx >= 0 {
					rest := m.Body[idx+len("voq://secret-group?"):]
					if endIdx := strings.IndexAny(rest, " \t\r\n"); endIdx >= 0 {
						rest = rest[:endIdx]
					}
					for _, kv := range strings.Split(rest, "&") {
						if strings.HasPrefix(kv, "id=") {
							gid := strings.TrimSpace(kv[3:])
							if gid != "" {
								SecretGroupChatModalDialog(c, keyChan, gid)
								openedDirect = true
							}
							break
						}
					}
				}
			}
		}
		if !openedDirect {
			SecretGroupsDialog(c, keyChan)
		}
		*snap = c.RefreshSnapshotNow()
		ClearScreen()
	case 'd', 'D': // P2PChat / Address book direct
		var targetNick, targetPK string
		if *selectedRowIdx >= 0 && *selectedRowIdx < len(visible) {
			m := visible[*selectedRowIdx].Msg
			if m != nil && m.IsE2E {
				targetNick = m.From
				if targetNick == c.Nickname {
					targetNick = m.To
				}
				targetPK = m.PeerPK
			} else if m != nil && m.FromPK != "" {
				targetNick = m.From
				targetPK = m.FromPK
				if strings.EqualFold(targetNick, c.Nickname) && m.To != "" && !strings.EqualFold(m.To, "All") {
					targetNick = m.To
					if m.PeerPK != "" {
						targetPK = m.PeerPK
					} else {
						targetPK = c.ResolveTargetPubkey(m.To)
					}
				}
			}
		}
		if targetPK != "" {
			UserNickActionDialog(c, keyChan, targetNick, targetPK, false)
		} else {
			peer := AddressBookDialog(c, keyChan, "select")
			if peer != nil {
				P2PChatModalDialog(c, keyChan, peer.Nick, peer.PubKey)
			}
		}
		*snap = c.RefreshSnapshotNow()
		ClearScreen()
	case 'r', 'R': // Reply (GoldED Editor)
		if *selectedRowIdx >= 0 && *selectedRowIdx < len(visible) {
			m := visible[*selectedRowIdx].Msg
			if m != nil {
				// STRICT SECURITY: Replying to a private E2E message or in NETMAIL area MUST be private!
				isPrivate := m.IsE2E || c.Area == "NETMAIL"
				ComposeDialog(c, keyChan, m, isPrivate)
				*snap = c.RefreshSnapshotNow()
				ClearScreen()
			}
		}
	case 'f', 'F': // Forward echo post to DM with commentary
		if *selectedRowIdx >= 0 && *selectedRowIdx < len(visible) {
			m := visible[*selectedRowIdx].Msg
			if m != nil && !m.IsE2E && c.Area != "NETMAIL" {
				ForwardEchoToDMDialog(c, keyChan, m)
				*snap = c.RefreshSnapshotNow()
				ClearScreen()
			}
		}
	case 'p', 'P': // Private DM (Full-screen GoldED Editor)
		var replyMsg *models.Message
		if *selectedRowIdx >= 0 && *selectedRowIdx < len(visible) {
			replyMsg = visible[*selectedRowIdx].Msg
		}
		ComposeDialog(c, keyChan, replyMsg, true)
		*snap = c.RefreshSnapshotNow()
		ClearScreen()
	case 'n', 'N': // New topic (Full-screen GoldED Editor)
		ComposeDialog(c, keyChan, nil, false)
		*snap = c.RefreshSnapshotNow()
		ClearScreen()
	case 't', 'T', 20: // File Transfers Manager (Inbox / Outbox)
		FileTransfersDialog(c, keyChan)
		*snap = c.RefreshSnapshotNow()
		ClearScreen()
	case 's', 'S', 4: // Save attachment & open in Finder/Explorer OR Network Directory
		hasAttachment := false
		if *selectedRowIdx >= 0 && *selectedRowIdx < len(visible) {
			m := visible[*selectedRowIdx].Msg
			if m != nil && m.ImageAttachment != nil {
				savedPath, msg := SaveAttachment(c, m)
				c.SetStatus(msg)
				if savedPath != "" {
					OpenFileInSystemExplorer(savedPath)
				}
				hasAttachment = true
			}
		}
		if !hasAttachment {
			NetworkDirectoryDialog(c, keyChan)
			*snap = c.RefreshSnapshotNow()
			ClearScreen()
		}
	case 'c', 'C': // Voice call
		targetDefault := ""
		if *selectedRowIdx >= 0 && *selectedRowIdx < len(visible) {
			m := visible[*selectedRowIdx].Msg
			if m != nil && m.From != c.Nickname && m.From != "" {
				targetDefault = m.From
			} else if m != nil && strings.EqualFold(m.From, c.Nickname) && m.To != "" && !strings.EqualFold(m.To, "All") {
				targetDefault = m.To
			}
		}
		CallDialog(c, keyChan, targetDefault)
		*snap = c.RefreshSnapshotNow()
		ClearScreen()
	case 'h', 'H': // Hangup
		if c.ActiveCall != nil {
			c.HangupCall()
		} else if c.IncomingCall != nil {
			c.RejectIncomingCall()
		}
		*snap = c.RefreshSnapshotNow()
	case 'm', 'M', 11 /* Ctrl+K */ : // Kill-list manager or Mute mic (in call)
		if c.ActiveCall != nil {
			muted := c.ActiveCall.ToggleMute()
			if muted {
				c.SetStatus("Microphone muted [MUTED]")
			} else {
				c.SetStatus("Microphone enabled [MIC ON]")
			}
		} else {
			KillListDialog(c, keyChan)
			*snap = c.RefreshSnapshotNow()
			ClearScreen()
		}
	case 'o', 'O': // Audio settings / devices
		AudioSettingsDialog(c, keyChan)
		*snap = c.RefreshSnapshotNow()
		ClearScreen()
	case 'u', 'U': // Software Update settings & status
		SoftwareUpdateDialog(c, keyChan)
		*snap = c.RefreshSnapshotNow()
		ClearScreen()
	case 'l', 'L': // View Call & Relay Debug Log
		CallLogDialog(c, keyChan)
		*snap = c.RefreshSnapshotNow()
		ClearScreen()
	case 'x', 'X': // Toggle Stealth Mode
		c.PrivacyStealthMode = !c.PrivacyStealthMode
		if c.PrivacyStealthMode {
			c.SetStatus("🔒 Stealth mode enabled: encrypted mails hidden")
		} else {
			c.SetStatus("🔓 Stealth mode disabled: showing decrypted mails")
		}
		*snap = c.RefreshSnapshotNow()
	case 'v', 'V': // View Full Message Reader
		if *selectedRowIdx >= 0 && *selectedRowIdx < len(visible) {
			m := visible[*selectedRowIdx].Msg
			if m != nil {
				ViewMessageModalDialog(c, keyChan, m)
				*snap = c.RefreshSnapshotNow()
				ClearScreen()
			}
		}
	case 'a', 'A': // Area list
		AreaListDialog(c, keyChan)
		*snap = c.RefreshSnapshotNow()
		*selectedRowIdx = 0
		*topListScroll = 0
		*readerScroll = 0
		ClearScreen()
	case 'y', 'Y': // Copy author pubkey to clipboard
		if *selectedRowIdx >= 0 && *selectedRowIdx < len(visible) {
			m := visible[*selectedRowIdx].Msg
			if m != nil && m.FromPK != "" {
				valToCopy := c.GetNpubForPK(m.FromPK)
				if valToCopy == "" {
					valToCopy = m.FromPK
				}
				if CopyToClipboard(valToCopy) {
					c.SetStatus(fmt.Sprintf("📋 Copied author public key <%s>: %s", m.From, valToCopy[:min(16, len(valToCopy))]+"..."))
				} else {
					c.SetStatus(fmt.Sprintf("Author key: %s", valToCopy))
				}
				*snap = c.RefreshSnapshotNow()
			}
		}
	case '?', 27: // Help
		HelpDialog(keyChan)
		*snap = c.RefreshSnapshotNow()
		ClearScreen()
	}
}

func renderApp(c *client.NostrClient, snap client.TUISnapshot, selectedRowIdx, topListScroll, readerScroll *int, termState *TermState, keyChan chan KeyEvent) {
	w, h := GetTermSize()
	if w < 40 || h < 12 {
		ClearScreen()
		PrintAt(1, 1, T("term_too_small"), StyleHeader)
		return
	}

	// 1. Check Incoming Call
	if snap.IncomingCall != nil {
		IncomingCallDialog(c, keyChan)
		ClearScreen()
		return
	}

	// 2. Check Incoming File Offer (P2P / Tor)
	if snap.IncomingFileOffer != nil {
		IncomingFileOfferDialog(c, keyChan)
		ClearScreen()
		return
	}

	// 2.1 Check Received File Notification
	if snap.HasFileNotice {
		FileReceivedDialog(c, keyChan)
		ClearScreen()
		return
	}

	// 3. Check Incoming DM / Live Chat Overlay
	if snap.IncomingDM != nil {
		dmNotif := c.GetIncomingDMNotification()
		if dmNotif != nil {
			c.ClearIncomingDMNotification()
			IncomingDMPopupDialog(c, keyChan, dmNotif)
			ClearScreen()
			return
		}
	} else if snap.IncomingChatReq != nil {
		chatPeer := c.GetIncomingChatRequest()
		if chatPeer != nil {
			c.ClearIncomingChatRequest()
			dmNotif := &models.IncomingDMNotification{
				FromNick: chatPeer["nick"],
				FromPK:   chatPeer["pk"],
				Subject:  "Direct Messages",
				Body:     chatPeer["text"],
				Snippet:  chatPeer["text"],
				DateStr:  models.FormatTimestamp(time.Now().Unix()),
				TS:       time.Now().Unix(),
				IsLive:   true,
			}
			IncomingDMPopupDialog(c, keyChan, dmNotif)
			ClearScreen()
			return
		}
	}

	activeCall := snap.ActiveCall
	activePeer := snap.ActivePeer
	callAnswered := snap.CallAnswered

	// Auto-timeout for caller (3 minutes)
	if activeCall != nil && activeCall.IsCaller && !callAnswered {
		if time.Since(activeCall.StartTime) > 3*time.Minute {
			c.HangupCall()
			c.SetStatus("📞 Peer is not answering (3 min timeout)")
		}
	}

	// Auto-hangup when peer stops transmitting packets (3 minutes dead-peer watchdog)
	if activeCall != nil && callAnswered && activeCall.RecvPacketCount > 0 {
		if time.Since(activeCall.LastRecvTime) > 3*time.Minute {
			c.HangupCall()
			c.SetStatus("📞 Peer disconnected (silence over 3 min)")
		}
	}

	// Auto-timeout if callee answered but 0 packets ever arrived after 3 minutes
	if activeCall != nil && callAnswered && activeCall.RecvPacketCount == 0 {
		if time.Since(activeCall.StartTime) > 3*time.Minute {
			c.HangupCall()
			c.SetStatus("📞 No audio stream from peer (3 min timeout)")
		}
	}

	if appFB == nil {
		appFB = NewFrameBuffer(w, h)
	} else {
		appFB.Reset(w, h)
	}
	fb := appFB

	visible := snap.VisibleItems
	if tuiSearchFilter != "" {
		visible = filterTUIVisibleItems(visible, tuiSearchFilter, c)
	}
	if *selectedRowIdx >= len(visible) {
		*selectedRowIdx = max(0, len(visible)-1)
	}
	if *selectedRowIdx < 0 {
		*selectedRowIdx = 0
	}
	c.SelectedRowIdx = *selectedRowIdx

	// Persistent Top Update Banner if newer version is available
	bannerH := 0
	curCode, curName := core.GetCurrentAppVersion()
	cleanCur := core.CleanVersionName(curName)
	cleanUpd := core.CleanVersionName(snap.UpdateVersionName)
	isSameOrOlder := (curCode > 0 && snap.UpdateVersionCode <= curCode) || (cleanCur != "" && cleanCur == cleanUpd)
	if snap.UpdateAvailable && !isSameOrOlder {
		bannerH = 1
		pqcText := "1/10 PQC"
		if snap.UpdateSignerCount > 0 {
			pqcText = fmt.Sprintf("%d/10 PQC", snap.UpdateSignerCount)
		}
		verStr := snap.UpdateVersionName
		if verStr == "" {
			verStr = fmt.Sprintf("Build %d", snap.UpdateVersionCode)
		} else if snap.UpdateVersionCode > 0 {
			verStr = fmt.Sprintf("v%s (#%d)", strings.TrimPrefix(verStr, "v"), snap.UpdateVersionCode)
		}
		bannerText := fmt.Sprintf(" 🚀 UPDATE AVAILABLE: %s [%s] ── Press F10 or 'U' to Install Update ──", verStr, pqcText)
		fb.PrintAtPadded(0, 0, bannerText, w, BgYellow+Black+Bold)
	}

	// --- Top status bar ---
	listY1 := bannerH
	listH := max(5, min(10, (h-bannerH)/3))
	listY2 := listY1 + listH
	fb.DrawBox(listY1, 0, listY2, w-1, "", StyleFrame)

	if activeCall != nil && activePeer != nil {
		pNick := activePeer["nick"]
		pMode := "⚡ Direct"
		if activePeer["mode"] == "relay" {
			pRelay := activePeer["primary_relay"]
			if pRelay != "" {
				pMode = fmt.Sprintf("🌐 %s", strings.TrimPrefix(pRelay, "wss://"))
			} else {
				pMode = "🌐 Relay (Broadcast)"
			}
		} else if activePeer["mode"] == "tor" {
			pMode = "🧅 Tor"
		}
		dur := activeCall.GetDurationStr()
		mState := "[MIC ON]"
		if activeCall.Muted {
			mState = "[MUTED]"
		}

		inN, outN := core.GetActiveAudioDeviceNames()
		hasAudio, rxLevel, rxCount := activeCall.GetIncomingActivity()
		hasMic, micLevel, _ := activeCall.GetMicActivity()

		rxIndicator := "🔈 [quiet]"
		barStyle := StyleCallActive
		if hasAudio {
			barStyle = BgGreen + BrightYellow + Bold
			switch rxLevel {
			case 1:
				rxIndicator = "🔊 [▂   ] AUDIO"
			case 2:
				rxIndicator = "🔊 [▃▂  ] AUDIO"
			case 3:
				rxIndicator = "🔊 [▅▃▂ ] AUDIO!"
			case 4:
				rxIndicator = "🔊 [▆▅▃▂] AUDIO!"
			default:
				rxIndicator = "🔊 [█▇▅▃] AUDIO!"
			}
		} else if hasMic {
			barStyle = BgGreen + BrightCyan + Bold
			switch micLevel {
			case 1:
				rxIndicator = "🎙️ [▂   ] MIC"
			case 2:
				rxIndicator = "🎙️ [▃▂  ] MIC"
			case 3:
				rxIndicator = "🎙️ [▅▃▂ ] MIC!"
			case 4:
				rxIndicator = "🎙️ [▆▅▃▂] MIC!"
			default:
				rxIndicator = "🎙️ [█▇▅▃] MIC!"
			}
		}

		var callBanner string
		isWaiting := activeCall.IsCaller && !callAnswered
		if isWaiting {
			callBanner = T("call_outgoing_banner", pNick, pMode, TruncateStr(outN, 14), TruncateStr(inN, 14))
		} else {
			callBanner = T("call_active_banner", pNick, pMode, dur, rxIndicator, rxCount, mState)
		}
		fb.PrintAt(listY1, 2, TruncateStr(callBanner, w-4), barStyle)
	} else {
		secLock := ""
		if snap.PrivacyStealthMode {
			secLock = " [🔒 Stealth]"
		}
		curNum := 0
		if len(visible) > 0 {
			curNum = *selectedRowIdx + 1
		}
		var topTitle string
		netName := snap.NetworkKey
		if snap.NetworkKey != "nostr_bbs_network_v1" && snap.NetworkDisplayName != "" {
			netName = "🔒 " + snap.NetworkDisplayName
		} else if snap.NetworkKey == "nostr_bbs_network_v1" {
			netName = "🌐 BBS"
		}
		if tuiSearchFilter != "" {
			topTitle = fmt.Sprintf(" [🗝️ VOQ // %s] ── [%s] ── [🔍 \"%s\" (%d/%d)] ", snap.Nickname, snap.DisplayArea, tuiSearchFilter, curNum, len(visible))
		} else {
			topTitle = fmt.Sprintf(" [🗝️ VOQ // %s] ── [%s] ── [%s]%s (%d/%d) ", snap.Nickname, snap.DisplayArea, netName, secLock, curNum, len(visible))
		}
		fb.PrintAt(listY1, 3, topTitle, StyleTopBar)

		relaysStr := T("status_relays", snap.ConnectedRelays)

		if snap.InboxPending > 0 {
			inboxBadge := T("status_inbox_pending", snap.InboxPending)
			badgeX := max(len([]rune(topTitle))+5, w-len([]rune(inboxBadge))-len([]rune(relaysStr))-4)
			fb.PrintAt(listY1, badgeX, inboxBadge, BgYellow+Black+Bold)
			fb.PrintAt(listY1, w-len([]rune(relaysStr))-2, relaysStr, StyleFrameCyan)
		} else if prog := snap.FileProgress; prog != nil && !prog.IsComplete && !prog.IsError {
			progBadge := T("status_file_prog", TruncateStr(prog.FileName, 14), prog.Percent, client.FormatFileSize(prog.SpeedBytesSec))
			badgeX := max(len([]rune(topTitle))+5, w-len([]rune(progBadge))-len([]rune(relaysStr))-4)
			fb.PrintAt(listY1, badgeX, progBadge, BgBlue+BrightWhite+Bold)
			fb.PrintAt(listY1, w-len([]rune(relaysStr))-2, relaysStr, StyleFrameCyan)
		} else {
			fb.PrintAt(listY1, max(len([]rune(topTitle))+5, w-len([]rune(relaysStr))-3), relaysStr, StyleFrameCyan)
		}
	}

	// --- Thread list (scrollable top pane) ---
	maxVisibleRows := listH - 1
	totalItems := len(visible)

	// Update TopListScroll viewport
	if *selectedRowIdx < *topListScroll {
		*topListScroll = *selectedRowIdx
	}
	if *selectedRowIdx >= *topListScroll+maxVisibleRows {
		*topListScroll = *selectedRowIdx - maxVisibleRows + 1
	}
	if *topListScroll > totalItems-maxVisibleRows && totalItems >= maxVisibleRows {
		*topListScroll = totalItems - maxVisibleRows
	}
	if *topListScroll < 0 {
		*topListScroll = 0
	}

	// Scroll indicators on frame border
	if *topListScroll > 0 {
		fb.PrintAt(listY1+1, w-1, "▲", StyleHeader)
	}
	if *topListScroll+maxVisibleRows < totalItems {
		fb.PrintAt(listY2-1, w-1, "▼", StyleHeader)
	}

	for row := 0; row < maxVisibleRows; row++ {
		itemIdx := *topListScroll + row
		y := listY1 + 1 + row
		if itemIdx < totalItems {
			item := visible[itemIdx]
			line := item.FormattedLine
			if line == "" {
				line = item.Title
			}
			style := StyleNormal
			if item.IsUnread {
				style = StyleUnread
			}
			if itemIdx == *selectedRowIdx {
				style = StyleSelected
			}
			fb.PrintAtPadded(y, 1, line, w-2, style)
		} else {
			fb.PrintAtPadded(y, 1, "", w-2, StyleNormal)
		}
	}

	// --- Bottom pane (Message reader) ---
	readerY1 := listY2 + 1
	readerY2 := h - 2
	fb.DrawBox(readerY1, 0, readerY2, w-1, T("reader_box_title"), StyleFrame)

	var hdRenderItem *models.Message

	if *selectedRowIdx >= 0 && *selectedRowIdx < len(visible) {
		curMsg := visible[*selectedRowIdx].Msg
		if curMsg != nil {
			// Header
			hdrFrom := fmt.Sprintf(" From: %s (%s)", curMsg.From, curMsg.FromPK)
			toDisplay := curMsg.To
			if !curMsg.IsE2E {
				toDisplay = models.FormatDisplayArea(curMsg.To, snap.NetworkKey)
			}
			statusStr := ""
			if curMsg.Status == "pending" {
				statusStr = T("status_pending")
			} else if curMsg.Status == "sent" {
				statusStr = T("status_sent")
			}
			hdrTo := fmt.Sprintf(T("reader_hdr_to"), toDisplay, curMsg.DateStr, statusStr)
			hdrSubj := fmt.Sprintf(T("reader_hdr_subj"), curMsg.Subj)
			if curMsg.IsE2E {
				b := models.DetermineSecurityBadge(curMsg)
				if b == "" {
					b = "🔒 E2E"
				}
				hdrSubj += fmt.Sprintf("  [%s]", b)
			}
			hasImg := false
			if curMsg.ImageAttachment != nil {
				attName, _ := curMsg.ImageAttachment["name"].(string)
				ft := GetFileTypeInfo(attName)
				if ft.IsImage {
					hasImg = true
					hdrSubj += fmt.Sprintf(T("reader_att_img"), attName, snap.Nickname)
					hdRenderItem = curMsg
				} else {
					hdrSubj += fmt.Sprintf(T("reader_att_file"), ft.Icon, attName, snap.Nickname)
				}
			}

			fb.PrintAtPadded(readerY1+1, 2, hdrFrom, w-4, StyleNormal+Bold)
			fb.PrintAtPadded(readerY1+2, 2, hdrTo, w-4, StyleNormal)
			fb.PrintAtPadded(readerY1+3, 2, hdrSubj, w-4, StyleHeader)
			fb.PrintAt(readerY1+4, 1, strings.Repeat("─", w-2), StyleFrameCyan)

			// Body & Under-Text Image Placement
			bodyLines := getCachedWrapText(curMsg.ID, curMsg.Body, w-6)
			bodyStart := readerY1 + 5
			maxBodyLines := readerY2 - bodyStart

			// Stealth mode check for E2E
			if curMsg.IsE2E && snap.PrivacyStealthMode && !strings.HasPrefix(curMsg.Type, "📞") {
				fb.PrintAt(bodyStart, 4, T("reader_enc_hidden"), StyleUnread)
				fb.PrintAt(bodyStart+1, 4, T("reader_enc_hint"), StyleQuote)
			} else {
				textLinesCount := len(bodyLines)
				if hasImg && textLinesCount > maxBodyLines-9 {
					textLinesCount = max(1, maxBodyLines-9)
				}
				if textLinesCount > maxBodyLines {
					textLinesCount = maxBodyLines
				}

				if *readerScroll > len(bodyLines)-textLinesCount && len(bodyLines) >= textLinesCount {
					*readerScroll = len(bodyLines) - textLinesCount
				}
				if *readerScroll < 0 {
					*readerScroll = 0
				}

				for i := 0; i < textLinesCount; i++ {
					lineIdx := *readerScroll + i
					yPos := bodyStart + i
					if lineIdx < len(bodyLines) {
						line := bodyLines[lineIdx]
						style := StyleNormal
						cleanL := strings.TrimSpace(line)
						if strings.HasPrefix(cleanL, ">") {
							style = StyleQuote
						} else if strings.HasPrefix(cleanL, "---") || strings.HasPrefix(cleanL, " * Origin") || strings.HasPrefix(cleanL, "...") {
							style = StyleNormal + Dim
						} else if strings.HasPrefix(cleanL, "📞") || strings.HasPrefix(cleanL, "🎙️") {
							style = StyleHeader
						}
						fb.PrintAtPadded(yPos, 2, " "+line, w-4, style)
					}
				}

				// Under-Text Image Container (ONLY FOR IMAGES)
				if hasImg && bodyStart+textLinesCount+3 < readerY2 {
					attName, _ := curMsg.ImageAttachment["name"].(string)
					sepY := bodyStart + textLinesCount + 1
					fb.PrintAt(sepY, 2, TruncateStr(fmt.Sprintf(T("reader_att_sep_img"), attName), w-4), StyleHeader)

					imgY := sepY + 1
					imgH := min(8, readerY2-imgY-1)
					imgW := min(46, w-8)
					imgX := 4
					fb.DrawBox(imgY, imgX, imgY+imgH, imgX+imgW-1, "", StyleFrameCyan)
					fb.SetTransparentRect(imgY+1, imgX+1, imgY+imgH-1, imgX+imgW-2)
				} else if curMsg.ImageAttachment != nil && !hasImg && bodyStart+textLinesCount+2 < readerY2 {
					// Non-image file attachment: simple single-line banner, NO preview box!
					attName, _ := curMsg.ImageAttachment["name"].(string)
					ft := GetFileTypeInfo(attName)
					sepY := bodyStart + textLinesCount + 1
					fb.PrintAt(sepY, 2, TruncateStr(fmt.Sprintf(T("reader_att_sep_file"), ft.Icon, attName), w-4), StyleHeader)
				}
			}
		}
	} else {
		fb.PrintAt(readerY1+3, 4, T("reader_empty_area"), StyleNormal+Dim)
	}

	// --- Bottom status bar ---
	status := snap.Status
	privBadge := T("priv_hidden_badge")
	if !snap.PrivacyStealthMode {
		privBadge = T("priv_open_badge")
	}

	filesBadge := "[T]Files"
	if snap.InboxPending > 0 {
		filesBadge = fmt.Sprintf("[T:📥INBOX (%d)]", snap.InboxPending)
	}

	wrapStateBottom := T("switch_off")
	if snap.GiftWrapMode {
		wrapStateBottom = T("switch_on")
	}
	ephStateBottom := T("switch_off")
	if snap.EphemeralP2PMode {
		ephStateBottom = T("switch_on")
	}
	burnStateBottom := T("switch_off")
	if snap.BurnOnReadMode {
		burnStateBottom = T("switch_on")
	}
	privP2PBadge := fmt.Sprintf(" [Ctrl+Y:🔗Share] [F6:🛡️Wrap:%s] [F7:⚡Eph:%s] [F8:🔥Burn:%s] ", wrapStateBottom, ephStateBottom, burnStateBottom)
	if snap.UpdateAvailable && !isSameOrOlder {
		privP2PBadge = "[F10:🚀Update] " + privP2PBadge
	}
	privBadgeLen := len([]rune(privP2PBadge))

	leftContent := ""
	if status != "" {
		leftContent = " ℹ️  " + status
	} else {
		leftContent = fmt.Sprintf(T("bottom_status_hints"), filesBadge, privBadge)
	}

	availW := max(10, w-privBadgeLen-2)
	truncatedLeft := PadRight(TruncateStr(leftContent, availW), availW)
	fb.PrintAt(h-1, 1, truncatedLeft, StyleStatusBar)
	fb.PrintAt(h-1, 1+availW, privP2PBadge, BgBlue+BrightYellow+Bold)

	// Single atomic flush to terminal
	fb.Flush()

	// Inline Full HD image rendering (rendered once on message switch to eliminate flicker)
	if hdRenderItem != nil {
		attName, _ := hdRenderItem.ImageAttachment["name"].(string)
		if GetFileTypeInfo(attName).IsImage {
			if lastRenderedHDID != hdRenderItem.ID {
				lastRenderedHDID = hdRenderItem.ID
				if rb, ok := hdRenderItem.ImageAttachment["raw_bytes"].([]byte); ok && len(rb) > 0 {
					bodyLines := strings.Split(hdRenderItem.Body, "\n")
					textLinesCount := len(bodyLines)
					maxBodyLines := readerY2 - (readerY1 + 5)
					if textLinesCount > maxBodyLines-11 {
						textLinesCount = max(1, maxBodyLines-11)
					}
					imgY := readerY1 + 5 + textLinesCount + 2
					imgH := min(8, readerY2-imgY-1)
					imgW := min(46, w-8)
					imgX := 4
					if imgH >= 3 {
						RenderHDInline(rb, imgX+2, imgY+1, imgW-4, imgH-1)
					}
				}
			}
		} else {
			lastRenderedHDID = ""
		}
	} else {
		lastRenderedHDID = ""
	}
}
