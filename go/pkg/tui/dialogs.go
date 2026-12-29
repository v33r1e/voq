package tui

import (
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"nostr_bbs/pkg/client"
	"nostr_bbs/pkg/core"
	"nostr_bbs/pkg/logger"
	"nostr_bbs/pkg/media"
	"nostr_bbs/pkg/models"
	"nostr_bbs/pkg/secretgroups"
)

type FileTypeInfo struct {
	Icon     string
	TypeName string
	IsImage  bool
}

func GetFileTypeInfo(fileName string) FileTypeInfo {
	ext := strings.ToLower(filepath.Ext(fileName))
	switch ext {
	case ".jpg", ".jpeg", ".png", ".gif", ".webp", ".bmp", ".ico", ".tiff":
		return FileTypeInfo{Icon: "🖼️", TypeName: T("file_type_image"), IsImage: true}
	case ".txt", ".md", ".log", ".ini", ".cfg", ".conf":
		return FileTypeInfo{Icon: "📄", TypeName: T("file_type_text"), IsImage: false}
	case ".pdf", ".doc", ".docx", ".odt", ".rtf", ".epub":
		return FileTypeInfo{Icon: "📑", TypeName: T("file_type_doc"), IsImage: false}
	case ".zip", ".rar", ".7z", ".tar", ".gz", ".bz2", ".xz", ".tgz":
		return FileTypeInfo{Icon: "📦", TypeName: T("file_type_archive"), IsImage: false}
	case ".mp3", ".wav", ".ogg", ".flac", ".m4a", ".aac", ".wma":
		return FileTypeInfo{Icon: "🎵", TypeName: T("file_type_audio"), IsImage: false}
	case ".mp4", ".mkv", ".avi", ".mov", ".wmv", ".webm":
		return FileTypeInfo{Icon: "🎬", TypeName: T("file_type_video"), IsImage: false}
	case ".go", ".c", ".cpp", ".h", ".hpp", ".py", ".js", ".ts", ".html", ".css", ".json", ".xml", ".yaml", ".yml", ".sh", ".rs", ".java":
		return FileTypeInfo{Icon: "💻", TypeName: T("file_type_code"), IsImage: false}
	case ".exe", ".bin", ".dll", ".so", ".dylib", ".iso", ".dmg":
		return FileTypeInfo{Icon: "⚙️", TypeName: T("file_type_binary"), IsImage: false}
	default:
		return FileTypeInfo{Icon: "📁", TypeName: T("file_type_other"), IsImage: false}
	}
}

func isImageFilename(name string) bool {
	return GetFileTypeInfo(name).IsImage
}

func getImageBytesForMessage(msg *models.Message, myNick string) (string, []byte, string) {
	if msg == nil {
		return "", nil, ""
	}
	if msg.ImageAttachment != nil {
		name, _ := msg.ImageAttachment["name"].(string)
		diskPath, _ := msg.ImageAttachment["path"].(string)
		// ONLY for images!
		if isImageFilename(name) || isImageFilename(diskPath) {
			if rb, ok := msg.ImageAttachment["raw_bytes"].([]byte); ok && len(rb) > 0 && isImageBytes(rb) {
				return name, rb, diskPath
			}
			if diskPath != "" {
				if rb, err := os.ReadFile(diskPath); err == nil && len(rb) > 0 && isImageBytes(rb) {
					return filepath.Base(diskPath), rb, diskPath
				}
			}
			if dataURI, ok := msg.ImageAttachment["data"].(string); ok && strings.HasPrefix(dataURI, "data:image/") {
				parts := strings.SplitN(dataURI, ",", 2)
				if len(parts) == 2 {
					if dec, err := base64.StdEncoding.DecodeString(parts[1]); err == nil && len(dec) > 0 && isImageBytes(dec) {
						if isImageBytes(dec) {
							return name, dec, diskPath
						}
					}
				}
			}
		}
	}

	// Check if message references an image file in downloads or local paths
	lines := strings.Split(msg.Body, "\n")
	for _, l := range lines {
		for _, token := range strings.Fields(l) {
			cleanToken := strings.Trim(token, "'\":,()[]")
			if isImageFilename(cleanToken) {
				candidates := []string{
					cleanToken,
					filepath.Join(myNick, "downloads", cleanToken),
					filepath.Join("downloads", cleanToken),
				}
				for _, cand := range candidates {
					if rb, err := os.ReadFile(cand); err == nil && len(rb) > 0 && isImageBytes(rb) {
						return cleanToken, rb, cand
					}
				}
			}
		}
	}

	return "", nil, ""
}

func FileReceivedDialog(c *client.NostrClient, keyChan <-chan KeyEvent) {
	notice := c.GetFileReceivedNotice()
	if notice == nil {
		return
	}

	w, h := GetTermSize()
	bw, bh := min(74, w-4), min(16, h-2)
	bx, by := (w-bw)/2, (h-bh)/2

	FillRect(by, bx, by+bh-1, bx+bw-1, StyleDialogBox)
	DrawBox(by, bx, by+bh-1, bx+bw-1, T("file_recv_success"), StyleDialogHeader)

	lines := []string{
		T("file_info_name", notice.FileName),
		T("file_info_size", client.FormatFileSize(notice.FileSize)),
		T("file_info_from", notice.FromNick),
		T("file_info_saved", notice.SavedPath),
	}

	for i, l := range lines {
		PrintAt(by+2+i, bx+3, PadRight(TruncateStr(l, bw-6), bw-6), StyleDialogBox+Bold)
	}

	PrintAt(by+bh-4, bx+2, strings.Repeat("─", bw-4), StyleFrameCyan)
	helpLine := T("file_view_help")
	PrintAt(by+bh-2, bx+3, PadRight(TruncateStr(helpLine, bw-6), bw-6), StyleDialogHeader)

	for {
		ev := <-keyChan
		switch ev.Type {
		case KeyEsc:
			return
		case KeyEnter:
			if notice.SavedPath != "" {
				OpenFileInSystemExplorer(notice.SavedPath)
			}
			return
		case KeyRune:
			switch ev.Rune {
			case 'o', 'O':
				if notice.SavedPath != "" {
					OpenFileInSystemExplorer(notice.SavedPath)
				}
				return
			case 'd', 'D':
				downloadsDir := filepath.Join(c.Nickname, "downloads")
				OpenFileInSystemExplorer(downloadsDir)
				return
			}
		}
	}
}

func AddressBookDialog(c *client.NostrClient, keyChan <-chan KeyEvent, mode string) *models.Peer {
	w, h := GetTermSize()
	bw, bh := min(80, w-2), min(22, h-4)
	bx, by := (w-bw)/2, (h-bh)/2

	selIdx := 0
	scrollOffset := 0
	needReload := true
	needRedraw := true
	filterQuery := ""

	type peerDisplayInfo struct {
		peer    models.Peer
		status  string
		label   string
		diff    time.Duration
		rank    int
		shortPK string
	}

	var items []peerDisplayInfo
	var onlineCount int

	reloadPeers := func() {
		c.Storage.LoadPeers()
		var peersList []models.Peer
		if c != nil {
			peersList = c.GetContactsList()
		}
		items = make([]peerDisplayInfo, 0, len(peersList))
		onlineCount = 0

		filterLower := strings.ToLower(strings.TrimSpace(filterQuery))

		rankFn := func(st string) int {
			switch st {
			case "ONLINE":
				return 0
			case "AWAY":
				return 1
			default:
				return 2
			}
		}

		for _, p := range peersList {
			if filterLower != "" {
				nickL := strings.ToLower(p.Nick)
				pkL := strings.ToLower(p.PubKey)
				npubL := strings.ToLower(c.GetNpubForPK(p.PubKey))
				if !strings.Contains(nickL, filterLower) && !strings.Contains(pkL, filterLower) && !strings.Contains(npubL, filterLower) {
					continue
				}
			}
			st, label, diff := c.GetPeerPresence(p.PubKey)
			if st == "ONLINE" {
				onlineCount++
			}
			shortPK := p.PubKey
			if len(shortPK) > 16 {
				shortPK = shortPK[:16] + ".."
			}
			items = append(items, peerDisplayInfo{
				peer:    p,
				status:  st,
				label:   label,
				diff:    diff,
				rank:    rankFn(st),
				shortPK: shortPK,
			})
		}

		// Smart Presence Sorting: Online first, then Away (by recency), then Offline, then Nick
		sort.Slice(items, func(i, j int) bool {
			if items[i].rank != items[j].rank {
				return items[i].rank < items[j].rank
			}
			if items[i].rank < 2 {
				if items[i].diff != items[j].diff {
					return items[i].diff < items[j].diff
				}
			}
			ni, nj := strings.ToLower(items[i].peer.Nick), strings.ToLower(items[j].peer.Nick)
			if ni != nj {
				return ni < nj
			}
			return items[i].peer.PubKey < items[j].peer.PubKey
		})
	}

	for {
		if c.GetIncomingCall() != nil {
			IncomingCallDialog(c, keyChan)
			ClearScreen()
			needReload = true
			needRedraw = true
		}

		if needReload {
			needReload = false
			reloadPeers()
			needRedraw = true
		}

		totalPeers := len(items)
		listH := bh - 4

		if selIdx >= totalPeers {
			selIdx = max(0, totalPeers-1)
		}
		if selIdx < 0 {
			selIdx = 0
		}

		// Viewport scrolling
		if selIdx < scrollOffset {
			scrollOffset = selIdx
		}
		if selIdx >= scrollOffset+listH {
			scrollOffset = selIdx - listH + 1
		}
		if scrollOffset > totalPeers-listH && totalPeers >= listH {
			scrollOffset = totalPeers - listH
		}
		if scrollOffset < 0 {
			scrollOffset = 0
		}

		if needRedraw {
			needRedraw = false
			mb := NewModalBuffer()
			mb.FillRect(by, bx, by+bh-1, bx+bw-1, StyleDialogBox)
			var title string
			if filterQuery != "" {
				title = T("address_book_search_title", filterQuery, totalPeers)
			} else if onlineCount > 0 {
				title = T("address_book_online_title", totalPeers, onlineCount)
			} else {
				title = T("address_book_total_title", totalPeers)
			}
			mb.DrawBox(by, bx, by+bh-1, bx+bw-1, title, StyleDialogHeader)

			for i := 0; i < listH; i++ {
				pIdx := scrollOffset + i
				y := by + 2 + i
				if pIdx < totalPeers {
					it := items[pIdx]
					var marker string
					switch it.status {
					case "ONLINE":
						marker = "● ON "
					case "AWAY":
						tag := it.label
						if len(tag) > 4 {
							tag = tag[:4]
						}
						marker = fmt.Sprintf("○ %-3s", tag)
					default:
						marker = "  -- "
					}

					line := fmt.Sprintf(" %s %-15s │ %-18s │ %s", marker, it.peer.Nick, it.shortPK, it.label)
					style := StyleDialogBox
					if pIdx == selIdx {
						style = BgCyan + Black + Bold
					}
					mb.PrintAt(y, bx+2, PadRight(TruncateStr(line, bw-4), bw-4), style)
				} else if totalPeers == 0 && i == 1 {
					if filterQuery != "" {
						mb.PrintAt(y, bx+4, "Nothing found. Press [Esc] or [/] to reset.", StyleDialogBox+Dim)
					} else {
						mb.PrintAt(y, bx+4, "No contacts. Press [N] to add.", StyleDialogBox+Dim)
					}
				} else {
					mb.PrintAt(y, bx+2, strings.Repeat(" ", bw-4), StyleDialogBox)
				}
			}

			hint := T("address_book_hint")
			mb.PrintAt(by+bh-2, bx+2, TruncateStr(hint, bw-4), StyleDialogHeader)
			mb.Flush()
		}

		var ev KeyEvent
		select {
		case ev = <-keyChan:
			needRedraw = true
		case <-time.After(2000 * time.Millisecond):
			needReload = true
			continue
		}

		if ev.Type == KeyEsc {
			if filterQuery != "" {
				filterQuery = ""
				selIdx = 0
				scrollOffset = 0
				needReload = true
				ClearScreen()
				needRedraw = true
				continue
			}
			break
		}

		if ev.Type == KeyRune && (ev.Rune == '/' || ev.Rune == '?') {
			q := InputBox(keyChan, "Search Contact", "Search by nickname or key (empty to reset):", filterQuery)
			filterQuery = strings.TrimSpace(q)
			selIdx = 0
			scrollOffset = 0
			needReload = true
			ClearScreen()
			needRedraw = true
		} else if ev.Type == KeyDown || (ev.Type == KeyRune && (ev.Rune == 'j' || ev.Rune == 'J')) {
			if selIdx < totalPeers-1 {
				selIdx++
			}
		} else if ev.Type == KeyUp || (ev.Type == KeyRune && (ev.Rune == 'k' || ev.Rune == 'K')) {
			if selIdx > 0 {
				selIdx--
			}
		} else if ev.Type == KeyPageDown {
			selIdx = min(totalPeers-1, selIdx+listH)
		} else if ev.Type == KeyPageUp {
			selIdx = max(0, selIdx-listH)
		} else if ev.Type == KeyHome {
			selIdx = 0
		} else if ev.Type == KeyEnd {
			selIdx = max(0, totalPeers-1)
		} else if ev.Type == KeyRune && (ev.Rune == 'c' || ev.Rune == 'C') {
			if selIdx >= 0 && selIdx < totalPeers {
				CallDialog(c, keyChan, items[selIdx].peer.Nick)
				break
			}
		} else if ev.Type == KeyEnter {
			if selIdx >= 0 && selIdx < totalPeers {
				p := items[selIdx].peer
				if mode == "select" {
					return &p
				}
				P2PChatModalDialog(c, keyChan, p.Nick, p.PubKey)
				ClearScreen()
				needRedraw = true
			}
		} else if ev.Type == KeyRune && (ev.Rune == 'n' || ev.Rune == 'N') {
			newNick := InputBox(keyChan, "New Contact", "Contact nickname:", "")
			if newNick != "" {
				newAddr := InputBox(keyChan, "Nostr Key", "Paste npub1... or 64-char hex key:", "")
				if newAddr != "" {
					ok, msg := c.Storage.AddContact(newNick, newAddr, "contact")
					c.SetStatus(msg)
					_ = ok
					needReload = true
				}
			}
			ClearScreen()
			needRedraw = true
		} else if ev.Type == KeyDelete || (ev.Type == KeyRune && (ev.Rune == 'd' || ev.Rune == 'D')) {
			if selIdx >= 0 && selIdx < totalPeers {
				c.Storage.DeleteContact(items[selIdx].peer.Nick)
				if selIdx > 0 {
					selIdx--
				}
				needReload = true
			}
			ClearScreen()
			needRedraw = true
		} else if ev.Type == KeyRune && (ev.Rune == 'y' || ev.Rune == 'Y') {
			if selIdx >= 0 && selIdx < totalPeers {
				p := items[selIdx].peer
				valToCopy := c.GetNpubForPK(p.PubKey)
				if valToCopy == "" {
					valToCopy = p.PubKey
				}
				if CopyToClipboard(valToCopy) {
					c.SetStatus(fmt.Sprintf("📋 Copied key <%s>: %s", p.Nick, valToCopy[:min(16, len(valToCopy))]+"..."))
				} else {
					c.SetStatus(fmt.Sprintf("Key <%s>: %s", p.Nick, valToCopy))
				}
			}
			ClearScreen()
			needRedraw = true
		} else if ev.Type == KeyRune && (ev.Rune == 's' || ev.Rune == 'S') {
			NetworkDirectoryDialog(c, keyChan)
			needReload = true
			ClearScreen()
			needRedraw = true
		}
	}
	return nil
}

// NetworkDirectoryDialog displays the Open Network Directory for the current Secret or Public Network,
// allows searching, adding users to contacts, starting chat, publishing/updating self, and removing self.
func NetworkDirectoryDialog(c *client.NostrClient, keyChan <-chan KeyEvent) {
	if c == nil {
		return
	}
	w, h := GetTermSize()
	bw, bh := min(92, w-2), min(24, h-4)
	bx, by := (w-bw)/2, (h-bh)/2

	selIdx := 0
	scrollOffset := 0
	needReload := true
	needRedraw := true
	filterQuery := ""

	type dirDisplayItem struct {
		entry     models.DirectoryEntry
		isContact bool
		isSelf    bool
		shortKey  string
		timeStr   string
	}

	var items []dirDisplayItem
	var isSelfPublished bool
	var netName string

	reloadDirectory := func() {
		rawEntries := c.GetDirectoryEntries()
		isSelfPublished = c.IsSelfInDirectory()
		netName = c.NetworkKey
		if netName == "" {
			netName = models.BBS_NETWORK_TAG
		}

		// Contacts lookup
		contacts := c.GetContactsList()
		contactSet := make(map[string]bool, len(contacts))
		for _, cp := range contacts {
			contactSet[strings.ToLower(cp.PubKey)] = true
		}

		myPubHex := ""
		if len(c.PubKeyBytes) == 32 {
			myPubHex = strings.ToLower(hex.EncodeToString(c.PubKeyBytes))
		}

		filterLower := strings.ToLower(strings.TrimSpace(filterQuery))
		items = make([]dirDisplayItem, 0, len(rawEntries))

		for _, e := range rawEntries {
			pkLower := strings.ToLower(e.PubKey)
			if filterLower != "" {
				nickL := strings.ToLower(e.Nick)
				npubL := strings.ToLower(e.Npub)
				aboutL := strings.ToLower(e.About)
				if !strings.Contains(nickL, filterLower) && !strings.Contains(pkLower, filterLower) &&
					!strings.Contains(npubL, filterLower) && !strings.Contains(aboutL, filterLower) {
					continue
				}
			}

			isSelf := e.IsSelf || (myPubHex != "" && pkLower == myPubHex)
			shortKey := e.Npub
			if shortKey != "" {
				if len(shortKey) > 16 {
					shortKey = shortKey[:10] + ".." + shortKey[len(shortKey)-6:]
				}
			} else {
				shortKey = e.PubKey
				if len(shortKey) > 14 {
					shortKey = shortKey[:14] + ".."
				}
			}

			timeStr := ""
			if e.UpdatedAt > 0 {
				timeStr = time.Unix(e.UpdatedAt, 0).Format("02.01 15:04")
			}

			items = append(items, dirDisplayItem{
				entry:     e,
				isContact: contactSet[pkLower],
				isSelf:    isSelf,
				shortKey:  shortKey,
				timeStr:   timeStr,
			})
		}

		// Sort: Self first, then contacts, then by nickname
		sort.Slice(items, func(i, j int) bool {
			if items[i].isSelf != items[j].isSelf {
				return items[i].isSelf
			}
			if items[i].isContact != items[j].isContact {
				return items[i].isContact
			}
			return strings.ToLower(items[i].entry.Nick) < strings.ToLower(items[j].entry.Nick)
		})
	}

	listH := bh - 6

	for {
		if needReload {
			needReload = false
			reloadDirectory()
		}

		total := len(items)
		if selIdx >= total {
			selIdx = max(0, total-1)
		}
		if selIdx < scrollOffset {
			scrollOffset = selIdx
		}
		if selIdx >= scrollOffset+listH {
			scrollOffset = selIdx - listH + 1
		}
		if scrollOffset < 0 {
			scrollOffset = 0
		}

		if needRedraw {
			needRedraw = false
			mb := NewModalBuffer()
			mb.FillRect(by, bx, by+bh-1, bx+bw-1, StyleDialogBox)

			title := T("directory_title", netName, total)
			if filterQuery != "" {
				title = T("directory_search_title", netName, filterQuery, total)
			}
			mb.DrawBox(by, bx, by+bh-1, bx+bw-1, title, StyleDialogHeader)

			// Subheader / Self status line
			selfBanner := ""
			selfStyle := StyleDialogBox
			if isSelfPublished {
				selfBanner = T("directory_published_banner")
				selfStyle = BgGreen + Black + Bold
			} else {
				selfBanner = T("directory_not_published_banner")
				selfStyle = BgYellow + Black + Bold
			}
			mb.PrintAt(by+1, bx+2, PadRight(TruncateStr(selfBanner, bw-4), bw-4), selfStyle)

			// Table header
			tblHdr := T("directory_tbl_hdr")
			mb.PrintAt(by+2, bx+2, PadRight(TruncateStr(tblHdr, bw-4), bw-4), StyleDialogHeader+Dim)

			for i := 0; i < listH; i++ {
				pIdx := scrollOffset + i
				y := by + 3 + i
				if pIdx < total {
					it := items[pIdx]
					badge := "  "
					if it.isSelf {
						badge = "★ "
					} else if it.isContact {
						badge = "👤"
					} else {
						badge = "➕"
					}

					nickStr := PadRight(TruncateStr(it.entry.Nick, 14), 14)
					keyStr := PadRight(TruncateStr(it.shortKey, 21), 21)
					aboutStr := PadRight(TruncateStr(it.entry.About, 26), 26)
					timeCol := it.timeStr

					line := fmt.Sprintf(" %s %s │ %s │ %s │ %s", badge, nickStr, keyStr, aboutStr, timeCol)
					style := StyleDialogBox
					if pIdx == selIdx {
						style = BgCyan + Black + Bold
					} else if it.isSelf {
						style = StyleDialogBox + BrightGreen
					} else if it.isContact {
						style = StyleDialogBox + BrightCyan
					}
					mb.PrintAt(y, bx+2, PadRight(TruncateStr(line, bw-4), bw-4), style)
				} else if total == 0 && i == 1 {
					if filterQuery != "" {
						mb.PrintAt(y, bx+4, "Nothing found. Press [Esc] or [/] to reset.", StyleDialogBox+Dim)
					} else {
						mb.PrintAt(y, bx+4, "Directory is empty. Press [P] to publish your key and nickname!", StyleDialogBox+Dim)
					}
				} else {
					mb.PrintAt(y, bx+2, strings.Repeat(" ", bw-4), StyleDialogBox)
				}
			}

			hint := T("directory_hint")
			mb.PrintAt(by+bh-2, bx+2, PadRight(TruncateStr(hint, bw-4), bw-4), StyleDialogHeader)
			mb.Flush()
		}

		var ev KeyEvent
		select {
		case ev = <-keyChan:
			needRedraw = true
		case <-time.After(2000 * time.Millisecond):
			needReload = true
			continue
		}

		if ev.Type == KeyEsc {
			if filterQuery != "" {
				filterQuery = ""
				selIdx = 0
				scrollOffset = 0
				needReload = true
				ClearScreen()
				needRedraw = true
				continue
			}
			break
		}

		if ev.Type == KeyRune && (ev.Rune == '/' || ev.Rune == '?') {
			filterQuery = InputBox(keyChan, "Search Directory", "Nickname, key, or bio:", filterQuery)
			selIdx = 0
			scrollOffset = 0
			needReload = true
			ClearScreen()
			needRedraw = true
			continue
		}

		if ev.Type == KeyUp {
			if selIdx > 0 {
				selIdx--
			}
		} else if ev.Type == KeyDown {
			if selIdx < total-1 {
				selIdx++
			}
		} else if ev.Type == KeyPageUp {
			selIdx = max(0, selIdx-listH)
		} else if ev.Type == KeyPageDown {
			selIdx = min(total-1, selIdx+listH)
		} else if ev.Type == KeyHome {
			selIdx = 0
		} else if ev.Type == KeyEnd {
			selIdx = max(0, total-1)
		} else if ev.Type == KeyEnter || (ev.Type == KeyRune && (ev.Rune == 'a' || ev.Rune == 'A')) {
			if selIdx >= 0 && selIdx < total {
				it := items[selIdx]
				if it.isSelf {
					c.SetStatus("ℹ️ This is your own Directory entry")
				} else if it.isContact {
					// Already in contacts -> open P2P chat
					P2PChatModalDialog(c, keyChan, it.entry.Nick, it.entry.PubKey)
					ClearScreen()
					needRedraw = true
				} else {
					addr := it.entry.Npub
					if addr == "" {
						addr = it.entry.PubKey
					}
					ok, msg := c.Storage.AddContact(it.entry.Nick, addr, "contact")
					if ok {
						c.SetStatus(fmt.Sprintf("✅ <%s> added to contacts!", it.entry.Nick))
					} else {
						c.SetStatus(fmt.Sprintf("❌ Error: %s", msg))
					}
					needReload = true
					ClearScreen()
					needRedraw = true
				}
			}
		} else if ev.Type == KeyRune && (ev.Rune == 'c' || ev.Rune == 'C') {
			if selIdx >= 0 && selIdx < total {
				it := items[selIdx]
				if it.isSelf {
					c.SetStatus("ℹ️ You cannot open a chat with yourself")
				} else {
					if !it.isContact {
						addr := it.entry.Npub
						if addr == "" {
							addr = it.entry.PubKey
						}
						c.Storage.AddContact(it.entry.Nick, addr, "contact")
					}
					P2PChatModalDialog(c, keyChan, it.entry.Nick, it.entry.PubKey)
					ClearScreen()
					needRedraw = true
				}
			}
		} else if ev.Type == KeyRune && (ev.Rune == 'p' || ev.Rune == 'P') {
			// Publish self
			about := InputBox(keyChan, "Publish to Directory", "About / status (optional):", "")
			ok, msg := c.PublishToDirectory(c.Nickname, about)
			if ok {
				c.SetStatus(fmt.Sprintf("✅ You have been published to the network Directory [%s]!", netName))
			} else {
				c.SetStatus(fmt.Sprintf("❌ Publishing error: %s", msg))
			}
			needReload = true
			ClearScreen()
			needRedraw = true
		} else if ev.Type == KeyRune && (ev.Rune == 'u' || ev.Rune == 'U') {
			// Remove self
			if isSelfPublished {
				if ConfirmBox(keyChan, "Remove from Directory", "Remove your public key and nickname from the network directory?") {
					ok, msg := c.RemoveFromDirectory()
					if ok {
						c.SetStatus("🗑️ Profile successfully removed from the network Directory")
					} else {
						c.SetStatus(fmt.Sprintf("❌ Error: %s", msg))
					}
					needReload = true
				}
			} else {
				c.SetStatus("ℹ️ You are not published in this network's Directory yet")
			}
			ClearScreen()
			needRedraw = true
		} else if ev.Type == KeyRune && (ev.Rune == 'y' || ev.Rune == 'Y') {
			if selIdx >= 0 && selIdx < total {
				it := items[selIdx]
				valToCopy := it.entry.Npub
				if valToCopy == "" {
					valToCopy = it.entry.PubKey
				}
				if CopyToClipboard(valToCopy) {
					c.SetStatus(fmt.Sprintf("📋 Copied key <%s>: %s", it.entry.Nick, valToCopy[:min(16, len(valToCopy))]+"..."))
				} else {
					c.SetStatus(fmt.Sprintf("Key <%s>: %s", it.entry.Nick, valToCopy))
				}
			}
			ClearScreen()
			needRedraw = true
		}
	}
	ClearScreen()
}

// Full-screen VOQ Message Editor
func ComposeDialog(c *client.NostrClient, keyChan <-chan KeyEvent, replyToMsg *models.Message, isPrivate bool) {
	w, h := GetTermSize()
	if w < 50 || h < 14 {
		return
	}

	modeStr := "🌐 Echomail (Public)"
	toUser := "All"
	subjUser := "New Topic"
	replyToID := ""
	attachedFile := ""

	if replyToMsg != nil {
		replyToID = replyToMsg.ID
		if isPrivate {
			toUser = replyToMsg.From
			modeStr = "🔒 Netmail E2E (Private)"
		} else {
			toUser = replyToMsg.From
		}
		s := replyToMsg.Subj
		if !strings.HasPrefix(strings.ToLower(s), "re:") {
			s = "Re: " + s
		}
		subjUser = s
	} else if isPrivate {
		modeStr = "🔒 Netmail E2E (Private)"
		toUser = ""
		peer := AddressBookDialog(c, keyChan, "select")
		if peer != nil {
			toUser = peer.Nick
		} else {
			return
		}
		subjUser = "Direct Message (E2E)"
	} else {
		// New Echomail Topic: prompt for subject
		subj := InputBox(keyChan, T("topic_subject_title"), T("topic_subject_prompt"), "")
		if strings.TrimSpace(subj) == "" {
			return // Cancelled by user
		}
		subjUser = strings.TrimSpace(subj)
	}

	// Prepare initial body lines (quoted text for reply)
	bodyLines := []string{""}
	if replyToMsg != nil && replyToMsg.Body != "" {
		bodyLines = make([]string, 0)
		for _, line := range strings.Split(replyToMsg.Body, "\n") {
			cleanL := strings.TrimSpace(line)
			if cleanL != "" && !strings.HasPrefix(cleanL, "---") && !strings.HasPrefix(cleanL, " * Origin") && !strings.HasPrefix(cleanL, "...") {
				bodyLines = append(bodyLines, "> "+cleanL)
			}
		}
		if len(bodyLines) > 0 {
			bodyLines = append(bodyLines, "") // Blank line for response under quote
		} else {
			bodyLines = []string{""}
		}
	}

	currentTagline := models.GetRandomTagline()
	cursorRow := len(bodyLines) - 1
	cursorCol := 0
	editorScrollTop := 0
	maxEditorRows := h - 10
	lastRenderedAttach := ""

	for {
		if c.GetIncomingCall() != nil {
			fmt.Print("\033[?25l")
			IncomingCallDialog(c, keyChan)
			ClearScreen()
		}

		if c.GetIncomingFileOffer() != nil {
			fmt.Print("\033[?25l")
			IncomingFileOfferDialog(c, keyChan)
			ClearScreen()
		}

		if c.HasFileReceivedNotice() {
			fmt.Print("\033[?25l")
			FileReceivedDialog(c, keyChan)
			ClearScreen()
		}

		if dmNotif := c.GetIncomingDMNotification(); dmNotif != nil {
			c.ClearIncomingDMNotification()
			if IncomingDMPopupDialog(c, keyChan, dmNotif) {
				return
			}
			ClearScreen()
		}

		fb := NewFrameBuffer(w, h)
		fb.FillRect(0, 0, h-1, w-1, StyleNormal)

		// Border
		fb.DrawBox(0, 0, h-1, w-1, "", StyleFrame)
		title := fmt.Sprintf(" ══ Message Editor [%s] (%s) ══ ", c.Nickname, modeStr)
		fb.PrintAt(0, 3, title, StyleHeader)

		// Header fields
		fb.PrintAt(2, 3, fmt.Sprintf("Area:  %s", c.GetDisplayArea(c.Area)), StyleHeader)
		fb.PrintAt(3, 3, fmt.Sprintf("From:  %s", c.Nickname), StyleHeader)
		fb.PrintAt(4, 3, fmt.Sprintf("To:    %s", toUser), StyleHeader)
		fb.PrintAt(5, 3, fmt.Sprintf("Subj:  %s", subjUser), StyleHeader)

		if isPrivate {
			wrapState := "OFF"
			if c.GiftWrapMode {
				wrapState = "ON"
			}
			ephState := "OFF"
			if c.EphemeralP2PMode {
				ephState = "ON"
			}
			burnState := "OFF"
			if c.BurnOnReadMode {
				burnState = "ON"
			}
			privacyBanner := fmt.Sprintf(" [F6: 🛡️Wrap (%s)] [F7: ⚡Eph (%s)] [F8: 🔥Burn (%s)] ", wrapState, ephState, burnState)
			fb.PrintAt(2, max(20, w-len([]rune(privacyBanner))-4), privacyBanner, BgBlue+BrightYellow+Bold)
		}

		// Attachment banner in editor
		if attachedFile != "" {
			fi, _ := os.Stat(attachedFile)
			sizeKB := int64(0)
			if fi != nil {
				sizeKB = fi.Size() / 1024
			}
			ft := GetFileTypeInfo(attachedFile)
			attachBanner := fmt.Sprintf(" 📎 Attachment: [%s %s (%d KB)] [^F: Change/Remove] ", ft.Icon, filepath.Base(attachedFile), sizeKB)
			fb.PrintAt(5, max(30, w-len([]rune(attachBanner))-4), attachBanner, BgCyan+Black+Bold)
		}
		fb.PrintAt(6, 1, strings.Repeat("─", w-2), StyleFrameCyan)

		// Viewport scroll adjustment
		if cursorRow < editorScrollTop {
			editorScrollTop = cursorRow
		}
		if cursorRow >= editorScrollTop+maxEditorRows {
			editorScrollTop = cursorRow - maxEditorRows + 1
		}
		if editorScrollTop < 0 {
			editorScrollTop = 0
		}

		// Text lines
		for i := 0; i < maxEditorRows; i++ {
			lineIdx := editorScrollTop + i
			y := 7 + i
			if lineIdx < len(bodyLines) {
				line := bodyLines[lineIdx]
				style := StyleNormal
				if strings.HasPrefix(strings.TrimSpace(line), ">") {
					style = StyleQuote
				}
				fb.PrintAt(y, 3, TruncateStr(line, w-6), style)
			}
		}

		// Slogan-only signature preview
		sigCfg := core.GetGlobalEngine().GetEchoSignatureSettings()
		sigPreview := ""
		if strings.TrimSpace(sigCfg.CustomText) != "" {
			sigPreview = fmt.Sprintf("... %s", strings.TrimSpace(sigCfg.CustomText))
		} else if sigCfg.RandomEnabled {
			sigPreview = fmt.Sprintf("... %s", currentTagline)
		} else {
			sigPreview = T("echo_sig_disabled_preview")
		}
		fb.PrintAt(h-3, 3, TruncateStr(sigPreview, w-6), StyleNormal+Dim)

		// Bottom hotkey hints
		hints := " [^S / F5: Send]  [^F / F2: File]  [^T / F4: Toggle quote]  [^C / Esc: Cancel] "
		if isPrivate {
			wrapState := "OFF"
			if c.GiftWrapMode {
				wrapState = "ON"
			}
			ephState := "OFF"
			if c.EphemeralP2PMode {
				ephState = "ON"
			}
			burnState := "OFF"
			if c.BurnOnReadMode {
				burnState = "ON"
			}
			hints = fmt.Sprintf(" [^W/F6: 🛡️Wrap (%s)]  [^E/F7: ⚡Eph (%s)]  [^B/F8: 🔥Burn (%s)]  [^S/F5: Send]  [^F: File]  [Esc: Cancel] ", wrapState, ephState, burnState)
		}
		fb.PrintAt(h-2, 3, PadRight(hints, w-6), StyleStatusBar)

		fb.Flush()

		// Preview attached file in editor ONLY if it is an image
		if attachedFile != "" {
			ft := GetFileTypeInfo(attachedFile)
			if ft.IsImage && lastRenderedAttach != attachedFile {
				lastRenderedAttach = attachedFile
				if rb, err := os.ReadFile(attachedFile); err == nil && len(rb) > 0 {
					RenderHDInline(rb, w-24, 1, 20, 5)
				}
			} else if !ft.IsImage {
				lastRenderedAttach = ""
			}
		} else {
			lastRenderedAttach = ""
		}

		// Place cursor
		curScreenY := 7 + (cursorRow - editorScrollTop)
		curScreenX := 3 + cursorCol
		MoveTo(curScreenY, curScreenX)
		fmt.Print("\033[?25h") // Show cursor

		var ev KeyEvent
		select {
		case ev = <-keyChan:
		case <-time.After(100 * time.Millisecond):
			continue
		}

		if ev.Type == KeyEsc {
			fmt.Print("\033[?25l")
			break
		}

		// [Ctrl+W] or [F6] -> Toggle NIP-59 Gift Wrap (when private)
		if isPrivate && ((ev.Type == KeyRune && ev.Rune == 23 /* Ctrl+W */) || ev.Type == KeyF6) {
			gw := c.ToggleGiftWrapMode()
			if gw {
				c.SetStatus("🛡️ NIP-59 Gift Wrap: ENABLED (sender hidden)")
			} else {
				c.SetStatus("🛡️ NIP-59 Gift Wrap: DISABLED (plain NIP-04 DM)")
			}
			continue
		}

		// [Ctrl+E] or [F7] -> Toggle Ephemeral Mode (when private)
		if isPrivate && ((ev.Type == KeyRune && ev.Rune == 5 /* Ctrl+E */) || ev.Type == KeyF7) {
			eph := c.ToggleEphemeralMode()
			if eph {
				c.SetStatus("⚡ Ephemeral P2P messages: ENABLED (not stored on relays)")
			} else {
				c.SetStatus("⚡ Ephemeral P2P messages: DISABLED")
			}
			continue
		}

		// [Ctrl+B] or [F8] -> Toggle Burn on Read (when private)
		if isPrivate && ((ev.Type == KeyRune && ev.Rune == 2 /* Ctrl+B */) || ev.Type == KeyF8) {
			burn := c.ToggleBurnOnReadMode()
			if burn {
				c.SetStatus("🔥 Burn-on-Read messages: ENABLED (deleted from relays)")
			} else {
				c.SetStatus("🔥 Burn-on-Read messages: DISABLED")
			}
			continue
		}

		// [Ctrl+T] or [F4] -> Cycle English Cypherpunk Tagline
		if (ev.Type == KeyRune && ev.Rune == 20 /* Ctrl+T */) || ev.Type == KeyF4 {
			currentTagline = models.GetRandomTagline()
			c.SetStatus(fmt.Sprintf("Tagline: ... %s", currentTagline))
			continue
		}

		// [Ctrl+S] or [F5] -> Send message
		if (ev.Type == KeyRune && (ev.Rune == 19 /* Ctrl+S */ || ev.Rune == 24 /* Ctrl+X */)) || ev.Type == KeyF5 {
			fullText := strings.Join(bodyLines, "\n")
			if strings.TrimSpace(fullText) != "" || attachedFile != "" {
				sigCfg := core.GetGlobalEngine().GetEchoSignatureSettings()
				if strings.TrimSpace(sigCfg.CustomText) != "" {
					fullText = models.AppendConfiguredEchoSignature(fullText, c.GetDisplayArea(c.Area), c.GetNpub(), sigCfg.RandomEnabled, sigCfg.CustomText)
				} else if sigCfg.RandomEnabled {
					fullText = models.AppendGhostEDSignature(fullText, c.GetDisplayArea(c.Area), c.GetNpub(), currentTagline)
				}
				if attachedFile != "" {
					fName := filepath.Base(attachedFile)
					c.SetStatus(fmt.Sprintf("🚀 File '%s' is being sent in background... [F6 - File Manager]", fName))
					go func(toU, subjU, txt, replyID, attach string, priv bool) {
						ok, msg := c.PostMessage(toU, subjU, txt, priv, replyID, attach)
						c.SetStatus(msg)
						if ok && priv {
							c.SwitchArea("NETMAIL")
							c.SetStatus("🔒 Private message sent to NETMAIL")
						}
					}(toUser, subjUser, fullText, replyToID, attachedFile, isPrivate)
				} else {
					ok, msg := c.PostMessage(toUser, subjUser, fullText, isPrivate, replyToID, "")
					c.SetStatus(msg)
					if ok && isPrivate {
						c.SwitchArea("NETMAIL")
						c.SetStatus("🔒 Private message sent to NETMAIL")
					}
				}
			}
			fmt.Print("\033[?25l")
			break
		}

		// [Ctrl+F] or [F2] -> Attach file / picture (Interactive File Selector)
		if (ev.Type == KeyRune && ev.Rune == 6 /* Ctrl+F */) || ev.Type == KeyF2 {
			fmt.Print("\033[?25l")
			path := FileSelectorDialog(keyChan, "", attachedFile != "")
			if path == "__CLEAR__" {
				attachedFile = ""
				c.SetStatus("Attachment removed")
			} else if path != "" {
				attachedFile = path
				c.SetStatus(fmt.Sprintf("📎 File attached: %s", filepath.Base(path)))
			}
			continue
		}

		// Navigation
		if ev.Type == KeyUp {
			if cursorRow > 0 {
				cursorRow--
				cursorCol = min(cursorCol, len([]rune(bodyLines[cursorRow])))
			}
		} else if ev.Type == KeyDown {
			if cursorRow < len(bodyLines)-1 {
				cursorRow++
				cursorCol = min(cursorCol, len([]rune(bodyLines[cursorRow])))
			}
		} else if ev.Type == KeyLeft {
			if cursorCol > 0 {
				cursorCol--
			} else if cursorRow > 0 {
				cursorRow--
				cursorCol = len([]rune(bodyLines[cursorRow]))
			}
		} else if ev.Type == KeyRight {
			if cursorCol < len([]rune(bodyLines[cursorRow])) {
				cursorCol++
			} else if cursorRow < len(bodyLines)-1 {
				cursorRow++
				cursorCol = 0
			}
		} else if ev.Type == KeyHome {
			cursorCol = 0
		} else if ev.Type == KeyEnd {
			cursorCol = len([]rune(bodyLines[cursorRow]))
		} else if ev.Type == KeyEnter {
			if attachedFile != "" && strings.TrimSpace(strings.Join(bodyLines, "")) == "" {
				fName := filepath.Base(attachedFile)
				c.SetStatus(fmt.Sprintf("🚀 File '%s' is being sent in background... [F6 - File Manager]", fName))
				go func(toU, subjU, replyID, attach string, priv bool) {
					ok, msg := c.PostMessage(toU, subjU, "", priv, replyID, attach)
					c.SetStatus(msg)
					if ok && priv {
						c.SwitchArea("NETMAIL")
						c.SetStatus("🔒 Private message sent to NETMAIL")
					}
				}(toUser, subjUser, replyToID, attachedFile, isPrivate)
				fmt.Print("\033[?25l")
				break
			}

			curLineRunes := []rune(bodyLines[cursorRow])
			leftPart := string(curLineRunes[:cursorCol])
			rightPart := string(curLineRunes[cursorCol:])
			bodyLines[cursorRow] = leftPart

			// Insert new line
			newBody := make([]string, 0, len(bodyLines)+1)
			newBody = append(newBody, bodyLines[:cursorRow+1]...)
			newBody = append(newBody, rightPart)
			newBody = append(newBody, bodyLines[cursorRow+1:]...)
			bodyLines = newBody

			cursorRow++
			cursorCol = 0
		} else if ev.Type == KeyBackspace {
			curLineRunes := []rune(bodyLines[cursorRow])
			if cursorCol > 0 {
				bodyLines[cursorRow] = string(curLineRunes[:cursorCol-1]) + string(curLineRunes[cursorCol:])
				cursorCol--
			} else if cursorRow > 0 {
				prevLineRunes := []rune(bodyLines[cursorRow-1])
				prevLen := len(prevLineRunes)
				bodyLines[cursorRow-1] = string(prevLineRunes) + string(curLineRunes)

				// Remove current line
				bodyLines = append(bodyLines[:cursorRow], bodyLines[cursorRow+1:]...)
				cursorRow--
				cursorCol = prevLen
			}
		} else if ev.Type == KeyDelete {
			curLineRunes := []rune(bodyLines[cursorRow])
			if cursorCol < len(curLineRunes) {
				bodyLines[cursorRow] = string(curLineRunes[:cursorCol]) + string(curLineRunes[cursorCol+1:])
			} else if cursorRow < len(bodyLines)-1 {
				nextLine := bodyLines[cursorRow+1]
				bodyLines[cursorRow] = string(curLineRunes) + nextLine
				bodyLines = append(bodyLines[:cursorRow+1], bodyLines[cursorRow+2:]...)
			}
		} else if ev.Type == KeyRune && ev.Rune >= 32 {
			curLineRunes := []rune(bodyLines[cursorRow])
			if len(curLineRunes) < w-8 {
				bodyLines[cursorRow] = string(curLineRunes[:cursorCol]) + string(ev.Rune) + string(curLineRunes[cursorCol:])
				cursorCol++
			}
		}
	}
	fmt.Print("\033[?25l")
}

type chatDisplayLine struct {
	MsgIdx   int
	MsgID    string
	Text     string
	IsSel    bool
	IsMine   bool
	IsHeader bool
}

func buildChatDisplayLines(msgs []*models.Message, selectedMsgIdx int, expandedMsgs map[string]bool, myNick string, maxW int) []chatDisplayLine {
	var res []chatDisplayLine
	total := len(msgs)

	for idx, m := range msgs {
		isSel := (idx == selectedMsgIdx)
		isLast := (idx == total-1)
		isExp := isLast || expandedMsgs[m.ID]
		isMine := (m.From == myNick)
		timeStr := models.FormatTimestamp(m.TS)

		cleanBody := strings.ReplaceAll(m.Body, "\r\n", "\n")
		if bm := core.ExtractBurnMediaMeta(m, nil); bm != nil {
			if bm.Burned {
				if !isMine {
					continue
				}
				cleanBody = "🔥 Photo burned"
			} else {
				cleanBody = fmt.Sprintf("🔥 Burn image (%ds) [B: shred]", bm.TTLSeconds)
			}
		}
		trimmed := strings.TrimSpace(cleanBody)
		if strings.HasPrefix(trimmed, "{") && strings.HasSuffix(trimmed, "}") {
			var testMap map[string]interface{}
			if json.Unmarshal([]byte(trimmed), &testMap) == nil {
				if testMap["p2p_file_offer"] == true || testMap["p2p_file_accept"] == true || testMap["p2p_file_complete"] == true || testMap["p2p_chat_signal"] != nil {
					continue
				}
				if txt, ok := testMap["text"].(string); ok && txt != "" {
					cleanBody = txt
				} else if imName, ok := testMap["image_name"].(string); ok && imName != "" {
					cleanBody = fmt.Sprintf("📎 %s", imName)
				} else if fn, ok := testMap["file_name"].(string); ok && fn != "" {
					cleanBody = fmt.Sprintf("📁 File: %s", fn)
				} else {
					continue
				}
			}
		}

		chatWrapW := max(20, maxW-18)
		bodyLines := WrapText(cleanBody, chatWrapW)
		if len(bodyLines) == 0 {
			bodyLines = []string{""}
		}

		attLabel := ""
		if m.ImageAttachment != nil {
			attName, _ := m.ImageAttachment["name"].(string)
			attLabel = fmt.Sprintf(" 🖼️ [%s]", attName)
		}

		secTag := ""
		if m.IsE2E {
			b := models.DetermineSecurityBadge(m)
			if b == "" {
				b = "🔒 E2E"
			}
			secTag = fmt.Sprintf(" [%s]", b)
		}

		ptr := "  "
		if isSel {
			ptr = "► "
		}

		statusTag := ""
		if m.Status == "pending" {
			statusTag = " [⏳ pending]"
		} else if m.Status == "sent" {
			statusTag = " [✓ sent]"
		}

		if m.IsE2E {
			if isExp || len(bodyLines) == 1 {
				firstText := fmt.Sprintf("%s[%s]%s: %s%s", ptr, timeStr, statusTag, bodyLines[0], attLabel)
				res = append(res, chatDisplayLine{
					MsgIdx:   idx,
					MsgID:    m.ID,
					Text:     TruncateStr(firstText, maxW),
					IsSel:    isSel,
					IsMine:   isMine,
					IsHeader: true,
				})
				for l := 1; l < len(bodyLines); l++ {
					subText := fmt.Sprintf("           │ %s", bodyLines[l])
					res = append(res, chatDisplayLine{
						MsgIdx:   idx,
						MsgID:    m.ID,
						Text:     TruncateStr(subText, maxW),
						IsSel:    isSel,
						IsMine:   isMine,
						IsHeader: false,
					})
				}
			} else {
				badge := fmt.Sprintf("  ▼ [▼ +%d lines: Enter/Space/V]", len(bodyLines)-1)
				firstText := fmt.Sprintf("%s[%s]%s: %s%s%s", ptr, timeStr, statusTag, bodyLines[0], attLabel, badge)
				res = append(res, chatDisplayLine{
					MsgIdx:   idx,
					MsgID:    m.ID,
					Text:     TruncateStr(firstText, maxW),
					IsSel:    isSel,
					IsMine:   isMine,
					IsHeader: true,
				})
			}
			continue
		}

		if isExp || len(bodyLines) == 1 {
			// Fully expanded message
			firstText := fmt.Sprintf("%s[%s]%s%s <%s>: %s%s", ptr, timeStr, secTag, statusTag, m.From, bodyLines[0], attLabel)
			res = append(res, chatDisplayLine{
				MsgIdx:   idx,
				MsgID:    m.ID,
				Text:     TruncateStr(firstText, maxW),
				IsSel:    isSel,
				IsMine:   isMine,
				IsHeader: true,
			})
			for l := 1; l < len(bodyLines); l++ {
				subText := fmt.Sprintf("           │ %s", bodyLines[l])
				res = append(res, chatDisplayLine{
					MsgIdx:   idx,
					MsgID:    m.ID,
					Text:     TruncateStr(subText, maxW),
					IsSel:    isSel,
					IsMine:   isMine,
					IsHeader: false,
				})
			}
		} else {
			// Collapsed multiline message with expand indicator
			badge := fmt.Sprintf("  ▼ [▼ +%d lines: Enter/Space/V]", len(bodyLines)-1)
			firstText := fmt.Sprintf("%s[%s]%s%s <%s>: %s%s%s", ptr, timeStr, secTag, statusTag, m.From, bodyLines[0], attLabel, badge)
			res = append(res, chatDisplayLine{
				MsgIdx:   idx,
				MsgID:    m.ID,
				Text:     TruncateStr(firstText, maxW),
				IsSel:    isSel,
				IsMine:   isMine,
				IsHeader: true,
			})
		}
	}

	return res
}

func listTuiSecretNetworks(c *client.NostrClient) []models.SavedNetwork {
	seen := make(map[string]bool)
	var out []models.SavedNetwork
	add := func(name, key string) {
		key = strings.TrimSpace(key)
		if key == "" || models.IsDefaultNetwork(key) || strings.EqualFold(key, models.BBS_NETWORK_TAG) || strings.EqualFold(key, models.VOQNetworkKey) {
			return
		}
		lower := strings.ToLower(key)
		if seen[lower] {
			return
		}
		seen[lower] = true
		if strings.TrimSpace(name) == "" {
			name = "Secret Network"
		}
		out = append(out, models.SavedNetwork{Name: strings.TrimSpace(name), Key: key})
	}
	for _, sn := range core.ListSavedNetworksGlobal() {
		add(sn.Name, sn.Key)
	}
	if c != nil && c.Storage != nil {
		for _, sn := range c.Storage.Config.SavedNetworks {
			add(sn.Name, sn.Key)
		}
	}
	if c != nil && c.NetworkKey != "" {
		add(c.NetworkKey, c.NetworkKey)
	}
	return out
}

func selectSecretNetworkInviteDialog(c *client.NostrClient, keyChan <-chan KeyEvent) (string, string, bool) {
	nets := listTuiSecretNetworks(c)
	if len(nets) == 0 {
		c.SetStatus("No saved secret networks (Ctrl+N to add)")
		return "", "", false
	}

	w, h := GetTermSize()
	bw := min(70, max(50, w-8))
	bh := min(len(nets)+6, max(10, h-6))
	bx, by := (w-bw)/2, (h-bh)/2
	sel := 0

	for {
		FillRect(by, bx, by+bh-1, bx+bw-1, StyleDialogBox)
		DrawBox(by, bx, by+bh-1, bx+bw-1, "🔒 Invite to Secret Network", StyleDialogHeader)
		PrintAt(by+1, bx+2, PadRight("Select a network to send voq://secret-net link:", bw-4), StyleHeader)

		maxRows := bh - 5
		start := 0
		if sel >= maxRows {
			start = sel - maxRows + 1
		}
		for i := 0; i < maxRows; i++ {
			idx := start + i
			y := by + 2 + i
			if idx < len(nets) {
				sn := nets[idx]
				keyPreview := sn.Key
				if len(keyPreview) > 12 {
					keyPreview = keyPreview[:12] + "..."
				}
				line := fmt.Sprintf("🔒 %-24s  [%s]", TruncateStr(sn.Name, 24), keyPreview)
				st := StyleDialogBox
				if idx == sel {
					st = StyleSelected
				}
				PrintAt(y, bx+2, PadRight(TruncateStr(line, bw-4), bw-4), st)
			} else {
				PrintAt(y, bx+2, strings.Repeat(" ", bw-4), StyleDialogBox)
			}
		}

		PrintAt(by+bh-2, bx+2, PadRight(" [↑/↓] Select   [Enter] Send   [Esc] Cancel", bw-4), BgBlue+BrightYellow+Bold)

		ev := <-keyChan
		switch ev.Type {
		case KeyEsc:
			return "", "", false
		case KeyUp:
			if sel > 0 {
				sel--
			}
		case KeyDown:
			if sel < len(nets)-1 {
				sel++
			}
		case KeyEnter:
			chosen := nets[sel]
			uri, err := c.BuildSecretNetworkInvite(chosen.Name, chosen.Key)
			if err != nil {
				c.SetStatus("Error: " + err.Error())
				return "", "", false
			}
			return uri, chosen.Name, true
		}
	}
}

func joinSecretNetworkInvitesDialog(c *client.NostrClient, keyChan <-chan KeyEvent, invites []*models.SecretNetworkInvite) {
	if len(invites) == 0 || c == nil {
		return
	}
	chosen := invites[0]
	if len(invites) > 1 {
		w, h := GetTermSize()
		bw := min(70, max(50, w-8))
		bh := min(len(invites)+6, max(10, h-6))
		bx, by := (w-bw)/2, (h-bh)/2
		sel := 0
		for {
			FillRect(by, bx, by+bh-1, bx+bw-1, StyleDialogBox)
			DrawBox(by, bx, by+bh-1, bx+bw-1, "🔒 Secret Network Invitations", StyleDialogHeader)
			maxRows := bh - 5
			for i := 0; i < maxRows; i++ {
				y := by + 2 + i
				if i < len(invites) {
					inv := invites[i]
					line := fmt.Sprintf("🔒 %s", inv.Name)
					st := StyleDialogBox
					if i == sel {
						st = StyleSelected
					}
					PrintAt(y, bx+2, PadRight(TruncateStr(line, bw-4), bw-4), st)
				} else {
					PrintAt(y, bx+2, strings.Repeat(" ", bw-4), StyleDialogBox)
				}
			}
			PrintAt(by+bh-2, bx+2, PadRight(" [↑/↓] Select   [Enter] Join   [Esc] Cancel", bw-4), BgBlue+BrightYellow+Bold)
			ev := <-keyChan
			if ev.Type == KeyEsc {
				return
			} else if ev.Type == KeyUp && sel > 0 {
				sel--
			} else if ev.Type == KeyDown && sel < len(invites)-1 {
				sel++
			} else if ev.Type == KeyEnter {
				chosen = invites[sel]
				break
			}
		}
	}

	sanKey := models.SanitizeNetworkKey(chosen.Key)
	creatorPK := core.GetNetworkCreatorPK(sanKey)
	core.SaveNetworkGlobalWithCreator(chosen.Name, sanKey, creatorPK)
	if c.Storage != nil {
		c.Storage.AddSavedNetworkWithCreator(chosen.Name, sanKey, creatorPK)
	}
	core.InvalidateSavedNetworksCache()
	_ = c.SwitchNetwork(sanKey)
	c.SetStatus(fmt.Sprintf("🔒 Joined secret network: %s", chosen.Name))
}

func ViewMessageModalDialog(c *client.NostrClient, keyChan <-chan KeyEvent, msg *models.Message) {
	if msg == nil {
		return
	}

	w, h := GetTermSize()
	bw, bh := max(60, w-4), max(18, h-2)
	bx, by := (w-bw)/2, (h-bh)/2

	cleanBody := strings.ReplaceAll(msg.Body, "\r\n", "\n")
	trimmed := strings.TrimSpace(cleanBody)
	if strings.HasPrefix(trimmed, "{") && strings.HasSuffix(trimmed, "}") {
		var testMap map[string]interface{}
		if json.Unmarshal([]byte(trimmed), &testMap) == nil {
			if txt, ok := testMap["text"].(string); ok && txt != "" {
				cleanBody = txt
			} else if imName, ok := testMap["image_name"].(string); ok && imName != "" {
				cleanBody = fmt.Sprintf("📎 %s", imName)
			} else if fn, ok := testMap["file_name"].(string); ok && fn != "" {
				cleanBody = fmt.Sprintf("📁 File: %s", fn)
			}
		}
	}
	var secretInvites []*models.SecretNetworkInvite
	if msg.IsE2E || strings.EqualFold(c.Area, "NETMAIL") {
		secretInvites = models.ExtractSecretNetworkInvites(cleanBody)
	}
	bodyLines := WrapText(cleanBody, bw-6)
	scrollRow := 0
	maxViewRows := bh - 8

	_, attBytes, attDiskPath := getImageBytesForMessage(msg, c.Nickname)

	for {
		if c.GetIncomingCall() != nil {
			fmt.Print("\033[?25l")
			IncomingCallDialog(c, keyChan)
			ClearScreen()
		}

		if c.GetIncomingFileOffer() != nil {
			fmt.Print("\033[?25l")
			IncomingFileOfferDialog(c, keyChan)
			ClearScreen()
		}

		if c.HasFileReceivedNotice() {
			fmt.Print("\033[?25l")
			FileReceivedDialog(c, keyChan)
			ClearScreen()
		}

		if dmNotif := c.GetIncomingDMNotification(); dmNotif != nil {
			c.ClearIncomingDMNotification()
			if IncomingDMPopupDialog(c, keyChan, dmNotif) {
				return
			}
			ClearScreen()
		}

		FillRect(by, bx, by+bh-1, bx+bw-1, StyleDialogBox)
		title := fmt.Sprintf("📜 Message from <%s>", msg.From)
		DrawBox(by, bx, by+bh-1, bx+bw-1, title, StyleDialogHeader)

		timeStr := models.FormatTimestamp(msg.TS)
		statusStr := ""
		if msg.Status == "pending" {
			statusStr = "  │ ⏳ pending"
		} else if msg.Status == "sent" {
			statusStr = "  │ ✓ sent"
		}
		infoLine1 := fmt.Sprintf("👤 From: <%s>  │ 📅 Date: %s%s", msg.From, timeStr, statusStr)
		if msg.IsE2E {
			infoLine1 = fmt.Sprintf("📅 %s%s", timeStr, statusStr)
		}
		PrintAt(by+1, bx+2, PadRight(TruncateStr(infoLine1, bw-4), bw-4), StyleHeader)

		attInfo := "None"
		if msg.ImageAttachment != nil {
			if n, ok := msg.ImageAttachment["name"].(string); ok {
				attInfo = fmt.Sprintf("🖼️ %s", n)
			}
		} else if isImageFilename(attDiskPath) {
			attInfo = fmt.Sprintf("🖼️ %s", filepath.Base(attDiskPath))
		}
		infoLine2 := fmt.Sprintf("📎 Attachment: %s  │ 📝 Lines: %d", attInfo, len(bodyLines))
		PrintAt(by+2, bx+2, PadRight(TruncateStr(infoLine2, bw-4), bw-4), StyleFrameCyan)
		PrintAt(by+3, bx+2, strings.Repeat("─", bw-4), StyleFrameCyan)

		for i := 0; i < maxViewRows; i++ {
			lineIdx := scrollRow + i
			y := by + 4 + i
			if lineIdx < len(bodyLines) {
				l := bodyLines[lineIdx]
				style := StyleDialogBox
				if strings.HasPrefix(strings.TrimSpace(l), ">") {
					style = StyleQuote
				}
				PrintAt(y, bx+2, PadRight(TruncateStr(l, bw-4), bw-4), style)
			} else {
				PrintAt(y, bx+2, strings.Repeat(" ", bw-4), StyleDialogBox)
			}
		}

		PrintAt(by+bh-3, bx+2, strings.Repeat("─", bw-4), StyleFrameCyan)
		helpLine := T("single_msg_help_line")
		if len(secretInvites) > 0 {
			helpLine = fmt.Sprintf("🔒 [J] Join network (%s) │ %s", secretInvites[0].Name, helpLine)
		}
		PrintAt(by+bh-2, bx+3, PadRight(TruncateStr(helpLine, bw-6), bw-6), BgBlue+BrightYellow+Bold)

		var ev KeyEvent
		select {
		case ev = <-keyChan:
		case <-time.After(100 * time.Millisecond):
			continue
		}

		switch ev.Type {
		case KeyDelete:
			if c.CanDeleteMessage(msg) {
				prompt := T("delete_options_prompt")
				ans := InputBox(keyChan, "Delete", prompt, "1")
				if ans == "1" {
					_, m := c.DeleteMessage(msg.ID)
					c.SetStatus(m)
					return
				} else if ans == "2" {
					_, m, _ := c.DeleteMessageBranch(msg.ID)
					c.SetStatus(m)
					return
				}
			}
		case KeyF3:
			if msg.From != "" {
				fmt.Print("\033[?25l")
				CallDialog(c, keyChan, msg.From)
				ClearScreen()
				continue
			}
		case KeyF6:
			c.ToggleGiftWrapMode()
			continue
		case KeyF7:
			c.ToggleEphemeralMode()
			continue
		case KeyF8:
			c.ToggleBurnOnReadMode()
			continue
		case KeyEsc, KeyEnter:
			return
		case KeyUp:
			if scrollRow > 0 {
				scrollRow--
			}
		case KeyDown:
			if scrollRow < len(bodyLines)-maxViewRows {
				scrollRow++
			}
		case KeyPageUp:
			scrollRow = max(0, scrollRow-maxViewRows)
		case KeyPageDown:
			scrollRow = min(max(0, len(bodyLines)-maxViewRows), scrollRow+maxViewRows)
		case KeyHome:
			scrollRow = 0
		case KeyEnd:
			scrollRow = max(0, len(bodyLines)-maxViewRows)
		case KeyRune:
			switch ev.Rune {
			case 25 /* Ctrl+Y: Share Deep Link */ :
				if msg != nil && !msg.IsE2E && !strings.EqualFold(c.Area, "NETMAIL") && msg.ID != "" {
					copied := ShareCurrentTUIItem(c, c.Area, msg.ID)
					if copied != "" {
						InfoBox(keyChan, " 🔗 SHARE LINK ", copied)
						ClearScreen()
					}
				}
				continue
			case 'q', 'Q':
				return
			case 'c', 'C':
				if msg.From != "" {
					fmt.Print("\033[?25l")
					CallDialog(c, keyChan, msg.From)
					ClearScreen()
					continue
				}
			case 'a', 'A':
				fmt.Print("\033[?25l")
				ComposeDialog(c, keyChan, msg, msg.IsE2E)
				ClearScreen()
				return
			case 'd', 'D', 4 /* Ctrl+D */ :
				if c.CanDeleteMessage(msg) {
					prompt := T("delete_options_prompt")
					ans := InputBox(keyChan, "Delete", prompt, "1")
					if ans == "1" {
						_, m := c.DeleteMessage(msg.ID)
						c.SetStatus(m)
						return
					} else if ans == "2" {
						_, m, _ := c.DeleteMessageBranch(msg.ID)
						c.SetStatus(m)
						return
					}
				}
			case 'o', 'O':
				if attDiskPath != "" {
					OpenFileInSystemExplorer(attDiskPath)
				} else if len(attBytes) > 0 {
					savedPath, msgStr := SaveAttachment(c, msg)
					c.SetStatus(msgStr)
					if savedPath != "" {
						OpenFileInSystemExplorer(savedPath)
					}
				}
			case 'j', 'J':
				if len(secretInvites) > 0 {
					fmt.Print("\033[?25l")
					joinSecretNetworkInvitesDialog(c, keyChan, secretInvites)
					ClearScreen()
				}
			case 'y', 'Y':
				if msg.FromPK != "" {
					valToCopy := c.GetNpubForPK(msg.FromPK)
					if valToCopy == "" {
						valToCopy = msg.FromPK
					}
					if CopyToClipboard(valToCopy) {
						c.SetStatus(fmt.Sprintf("📋 Copied key <%s>: %s", msg.From, valToCopy[:min(16, len(valToCopy))]+"..."))
					} else {
						c.SetStatus(fmt.Sprintf("Key <%s>: %s", msg.From, valToCopy))
					}
				}
			}
		}
	}
}

func GroupChatModalDialog(c *client.NostrClient, keyChan <-chan KeyEvent, topic string) {
	w, h := GetTermSize()
	bw, bh := max(60, w-4), max(18, h-2)
	bx, by := (w-bw)/2, (h-bh)/2
	partW := 22
	inputLines := []string{""}
	cursorRow := 0
	cursorCol := 0
	inputScrollTop := 0
	attachedFile := ""
	selectedMsgIdx := -1
	lastChatHDID := ""
	expandedMsgs := make(map[string]bool)
	viewScrollTop := 0

	normKey := fmt.Sprintf("echo_%s", strings.ToLower(models.NormalizeTopicKey(topic)))

	for {
		if c.GetIncomingCall() != nil {
			fmt.Print("\033[?25l")
			IncomingCallDialog(c, keyChan)
			ClearScreen()
		}

		if c.GetIncomingFileOffer() != nil {
			fmt.Print("\033[?25l")
			IncomingFileOfferDialog(c, keyChan)
			ClearScreen()
		}

		if c.HasFileReceivedNotice() {
			fmt.Print("\033[?25l")
			FileReceivedDialog(c, keyChan)
			ClearScreen()
		}

		rawMsgs := c.GetThreadMessages(normKey)
		msgs := make([]*models.Message, 0, len(rawMsgs))
		seenIDs := make(map[string]bool)
		for _, m := range rawMsgs {
			if m == nil || m.IsE2E {
				continue // STRICT SECURITY: Never display private E2E messages in Group Chat!
			}
			if m.ID != "" && seenIDs[m.ID] {
				continue
			}
			isDup := false
			for _, prev := range msgs {
				timeDiff := prev.TS - m.TS
				if timeDiff < 0 {
					timeDiff = -timeDiff
				}
				sameAuthor := (prev.FromPK != "" && prev.FromPK == m.FromPK) || (prev.From != "" && prev.From == m.From)
				if sameAuthor && prev.Body == m.Body && timeDiff <= 60 {
					isDup = true
					break
				}
			}
			if isDup {
				continue
			}
			if m.ID != "" {
				seenIDs[m.ID] = true
			}
			msgs = append(msgs, m)
		}
		sort.SliceStable(msgs, func(i, j int) bool {
			if msgs[i].TS != msgs[j].TS {
				return msgs[i].TS < msgs[j].TS
			}
			return msgs[i].ID < msgs[j].ID
		})

		totalMsgs := len(msgs)
		if selectedMsgIdx < 0 || selectedMsgIdx >= totalMsgs {
			selectedMsgIdx = max(0, totalMsgs-1)
		}

		// Participants
		partMap := make(map[string]bool)
		partMap[c.Nickname] = true
		for _, m := range msgs {
			if m.From != "" {
				partMap[m.From] = true
			}
		}
		participants := make([]string, 0, len(partMap))
		for p := range partMap {
			participants = append(participants, p)
		}
		sort.Strings(participants)

		// 3-line input box at bottom
		inputBoxH := 3
		inputStartY := by + bh - 1 - inputBoxH - 1
		msgAreaH := inputStartY - (by + 2)
		rightPaneW := 26
		msgAreaW := bw - partW - rightPaneW - 4

		// Selected message check
		var selMsg *models.Message
		if selectedMsgIdx >= 0 && selectedMsgIdx < totalMsgs {
			selMsg = msgs[selectedMsgIdx]
		}

		// Clear only left/middle/input regions to preserve right image area
		FillRect(by, bx, inputStartY, bx+partW+msgAreaW+3, StyleDialogBox)
		FillRect(inputStartY, bx, by+bh-1, bx+bw-1, StyleDialogBox)
		title := fmt.Sprintf("👥 Group Chat: <%s>", topic)
		DrawBox(by, bx, by+bh-1, bx+bw-1, title, StyleDialogHeader)

		// Left: Participants list
		PrintAt(by+1, bx+2, "👥 Members", StyleHeader)
		for i := 0; i < msgAreaH; i++ {
			y := by + 2 + i
			if i < len(participants) {
				p := participants[i]
				pStr := "• " + p
				if p == c.Nickname {
					pStr = "● " + p + " (me)"
				}
				PrintAt(y, bx+2, TruncateStr(pStr, partW-3), StyleDialogBox)
			}
			PrintAt(y, bx+partW, "│", StyleFrame)
		}

		// Middle: Messages list with multiline expand and cursor navigation
		dispLines := buildChatDisplayLines(msgs, selectedMsgIdx, expandedMsgs, c.Nickname, msgAreaW)

		selStartLine := -1
		selEndLine := -1
		for lIdx, l := range dispLines {
			if l.MsgIdx == selectedMsgIdx {
				if selStartLine == -1 {
					selStartLine = lIdx
				}
				selEndLine = lIdx
			}
		}

		if selectedMsgIdx == totalMsgs-1 || selectedMsgIdx == -1 {
			viewScrollTop = max(0, len(dispLines)-msgAreaH)
		} else if selStartLine != -1 {
			if viewScrollTop > selStartLine {
				viewScrollTop = selStartLine
			}
			if selEndLine >= viewScrollTop+msgAreaH {
				viewScrollTop = selEndLine - msgAreaH + 1
			}
		}
		if viewScrollTop < 0 {
			viewScrollTop = 0
		}

		for i := 0; i < msgAreaH; i++ {
			y := by + 2 + i
			lIdx := viewScrollTop + i
			if lIdx < len(dispLines) {
				dl := dispLines[lIdx]
				style := StyleDialogBox
				if dl.IsSel {
					style = BgCyan + Black + Bold
				} else if dl.IsMine {
					style = StyleQuote
				}
				PrintAt(y, bx+partW+2, PadRight(dl.Text, msgAreaW), style)
			} else if totalMsgs == 0 && i == 1 {
				PrintAt(y, bx+partW+2, T("chat_empty_no_msgs"), StyleDialogBox+Dim)
			} else {
				PrintAt(y, bx+partW+2, strings.Repeat(" ", msgAreaW), StyleDialogBox)
			}
			PrintAt(y, bx+partW+msgAreaW+2, "│", StyleFrame)
		}

		// Right Pane: Image Preview / Attachment Info
		imgBoxX := bx + partW + msgAreaW + 4
		imgBoxY := by + 2
		imgBoxW := rightPaneW - 2
		imgBoxH := msgAreaH

		// Right Pane: Image Preview ONLY for images in Group Chat
		attName, attBytes, attDiskPath := getImageBytesForMessage(selMsg, c.Nickname)
		if attachedFile != "" && GetFileTypeInfo(attachedFile).IsImage {
			ft := GetFileTypeInfo(attachedFile)
			baseName := filepath.Base(attachedFile)
			PrintAt(imgBoxY, imgBoxX, PadRight(TruncateStr(fmt.Sprintf("📎 %s %s", ft.Icon, baseName), imgBoxW), imgBoxW), BgCyan+Black+Bold)
			DrawBox(imgBoxY+2, imgBoxX, imgBoxY+imgBoxH-1, imgBoxX+imgBoxW-1, "", StyleFrameCyan)
			if lastChatHDID != attachedFile {
				lastChatHDID = attachedFile
				if rb, err := os.ReadFile(attachedFile); err == nil && len(rb) > 0 {
					RenderHDInline(rb, imgBoxX+1, imgBoxY+3, imgBoxW-2, imgBoxH-4)
				}
			}
		} else if len(attBytes) > 0 {
			PrintAt(imgBoxY, imgBoxX, PadRight(TruncateStr(fmt.Sprintf("🖼️ %s", attName), imgBoxW), imgBoxW), StyleHeader)
			actionText := "[O]-Open viewer"
			if attDiskPath == "" {
				actionText = "[S]-Download"
			}
			PrintAt(imgBoxY+1, imgBoxX, PadRight(actionText, imgBoxW), StyleQuote)
			DrawBox(imgBoxY+2, imgBoxX, imgBoxY+imgBoxH-1, imgBoxX+imgBoxW-1, "", StyleFrameCyan)

			cacheKey := selMsg.ID + "_" + attName
			if lastChatHDID != cacheKey {
				lastChatHDID = cacheKey
				RenderHDInline(attBytes, imgBoxX+1, imgBoxY+3, imgBoxW-2, imgBoxH-4)
			}
		} else {
			if lastChatHDID != "" {
				lastChatHDID = ""
				FillRect(imgBoxY, imgBoxX, imgBoxY+imgBoxH-1, imgBoxX+imgBoxW-1, StyleDialogBox)
			}
			FillRect(imgBoxY, imgBoxX, imgBoxY+imgBoxH-1, imgBoxX+imgBoxW-1, StyleDialogBox)
			PrintAt(imgBoxY+1, imgBoxX, PadRight("No attachments", imgBoxW), StyleDialogBox+Dim)
		}

		// 3. Divider above multiline input box
		PrintAt(inputStartY, bx+1, strings.Repeat("─", bw-2), StyleFrameCyan)
		totLines := len(inputLines)
		attachBadge := ""
		if attachedFile != "" {
			ft := GetFileTypeInfo(attachedFile)
			attachBadge = fmt.Sprintf(" 📎 [%s %s] ", ft.Icon, filepath.Base(attachedFile))
		}
		inputLabel := fmt.Sprintf(" 📝 Input (%d/%d lines) %s[Enter / ^S: Send | ^F: File | Esc: Exit] ", cursorRow+1, totLines, attachBadge)
		PrintAt(inputStartY, bx+3, TruncateStr(inputLabel, bw-6), StyleHeader)

		// 4. Render 3 lines of input box
		if cursorRow < inputScrollTop {
			inputScrollTop = cursorRow
		} else if cursorRow >= inputScrollTop+3 {
			inputScrollTop = cursorRow - 2
		}
		if inputScrollTop < 0 {
			inputScrollTop = 0
		}

		for slot := 0; slot < 3; slot++ {
			lIdx := inputScrollTop + slot
			lY := inputStartY + 1 + slot
			pfx := fmt.Sprintf(" %2d│ ", lIdx+1)
			lineTxt := ""
			if lIdx < totLines {
				lineTxt = inputLines[lIdx]
			}
			PrintAt(lY, bx+2, pfx, StyleHeader)
			textSpace := bw - 4 - len([]rune(pfx))
			PrintAt(lY, bx+2+len([]rune(pfx)), PadRight(TruncateStr(lineTxt, textSpace), textSpace), BgBlack+BrightWhite)
		}

		// Bottom hotkey hints
		hints := " [↑/↓]: Navigate  [Space/Enter]: Expand  [V]: Read  [O]: Open photo  [^S/F5]: Send  [Esc]: Exit "
		PrintAt(by+bh-1, bx+2, PadRight(TruncateStr(hints, bw-4), bw-4), StyleStatusBar)

		// Position cursor
		curSlot := cursorRow - inputScrollTop
		if curSlot >= 0 && curSlot < 3 {
			curDispY := inputStartY + 1 + curSlot
			pfxLen := 5
			curDispX := bx + 2 + pfxLen + cursorCol
			MoveTo(curDispY, curDispX)
			fmt.Print("\033[?25h") // Show cursor
		}

		var ev KeyEvent
		select {
		case ev = <-keyChan:
		case <-time.After(100 * time.Millisecond):
			continue
		}

		if ev.Type == KeyEsc {
			fmt.Print("\033[?25l")
			break
		}

		// Chat message navigation: PageUp / PageDown
		if ev.Type == KeyPageUp {
			if selectedMsgIdx > 0 {
				selectedMsgIdx = max(0, selectedMsgIdx-5)
			}
			continue
		}
		if ev.Type == KeyPageDown {
			if selectedMsgIdx < totalMsgs-1 {
				selectedMsgIdx = min(totalMsgs-1, selectedMsgIdx+5)
			}
			continue
		}

		// Attach File (Interactive File Selector)
		if (ev.Type == KeyRune && ev.Rune == 6 /* Ctrl+F */) || ev.Type == KeyF2 {
			fmt.Print("\033[?25l")
			path := FileSelectorDialog(keyChan, "", attachedFile != "")
			if path == "__CLEAR__" {
				attachedFile = ""
				c.SetStatus("Attachment removed")
			} else if path != "" {
				attachedFile = path
				c.SetStatus(fmt.Sprintf("📎 File attached: %s", filepath.Base(path)))
			}
			continue
		}

		// Open File Transfers dialog (Inbox / Outbox)
		if ev.Type == KeyF4 || (ev.Type == KeyRune && (ev.Rune == 20 /* Ctrl+T */ || (len(inputLines) == 1 && inputLines[0] == "" && (ev.Rune == 't' || ev.Rune == 'T')))) {
			fmt.Print("\033[?25l")
			FileTransfersDialog(c, keyChan)
			ClearScreen()
			continue
		}

		// Open / Download selected attachment in external viewer
		if (ev.Type == KeyRune && (ev.Rune == 'o' || ev.Rune == 'O')) && len(inputLines) == 1 && inputLines[0] == "" {
			_, attBytes, attDiskPath := getImageBytesForMessage(selMsg, c.Nickname)
			if attDiskPath != "" {
				OpenFileInSystemExplorer(attDiskPath)
			} else if len(attBytes) > 0 {
				savedPath, msg := SaveAttachment(c, selMsg)
				c.SetStatus(msg)
				if savedPath != "" {
					OpenFileInSystemExplorer(savedPath)
				}
			}
			continue
		}

		// View full multiline message in modal dialog: 'v', 'V'
		if (ev.Type == KeyRune && (ev.Rune == 'v' || ev.Rune == 'V')) && len(inputLines) == 1 && inputLines[0] == "" {
			if selMsg != nil {
				fmt.Print("\033[?25l")
				ViewMessageModalDialog(c, keyChan, selMsg)
				ClearScreen()
			}
			continue
		}

		// Toggle expand on Space when input is empty
		if (ev.Type == KeyRune && ev.Rune == ' ') && len(inputLines) == 1 && inputLines[0] == "" {
			if selMsg != nil && selectedMsgIdx != totalMsgs-1 {
				expandedMsgs[selMsg.ID] = !expandedMsgs[selMsg.ID]
			}
			continue
		}

		// Download selected attachment
		if (ev.Type == KeyRune && (ev.Rune == 4 /* Ctrl+D */ || ev.Rune == 's' || ev.Rune == 'S')) && len(inputLines) == 1 && inputLines[0] == "" {
			if selMsg != nil && selMsg.ImageAttachment != nil {
				savedPath, msg := SaveAttachment(c, selMsg)
				c.SetStatus(msg)
				if savedPath != "" {
					OpenFileInSystemExplorer(savedPath)
				}
			}
			continue
		}

		// Send message: Ctrl+S / F5
		if (ev.Type == KeyRune && (ev.Rune == 19 /* Ctrl+S */ || ev.Rune == 24 /* Ctrl+X */)) || ev.Type == KeyF5 {
			fullText := strings.TrimSpace(strings.Join(inputLines, "\n"))
			if fullText != "" || attachedFile != "" {
				fileToSend := attachedFile
				attachedFile = ""
				inputLines = []string{""}
				cursorRow = 0
				cursorCol = 0
				if fileToSend != "" {
					fName := filepath.Base(fileToSend)
					c.SetStatus(fmt.Sprintf("🚀 File '%s' is being sent in background... [F6 - File Manager]", fName))
					go func(fPath, txt string) {
						_, msg := c.PostMessage("All", topic, txt, false, "", fPath)
						c.SetStatus(msg)
					}(fileToSend, fullText)
				} else {
					_, statusMsg := c.PostMessage("All", topic, fullText, false, "", "")
					c.SetStatus(statusMsg)
				}
				selectedMsgIdx = len(c.GetThreadMessages(normKey)) - 1
			}
			continue
		}

		// Multiline navigation & editing
		if ev.Type == KeyUp {
			if cursorRow > 0 {
				cursorRow--
				cursorCol = min(cursorCol, len([]rune(inputLines[cursorRow])))
			} else if selectedMsgIdx > 0 {
				selectedMsgIdx--
			}
		} else if ev.Type == KeyDown {
			if cursorRow < len(inputLines)-1 {
				cursorRow++
				cursorCol = min(cursorCol, len([]rune(inputLines[cursorRow])))
			} else if selectedMsgIdx < totalMsgs-1 {
				selectedMsgIdx++
			}
		} else if ev.Type == KeyLeft {
			if cursorCol > 0 {
				cursorCol--
			} else if cursorRow > 0 {
				cursorRow--
				cursorCol = len([]rune(inputLines[cursorRow]))
			}
		} else if ev.Type == KeyRight {
			if cursorCol < len([]rune(inputLines[cursorRow])) {
				cursorCol++
			} else if cursorRow < len(inputLines)-1 {
				cursorRow++
				cursorCol = 0
			}
		} else if ev.Type == KeyHome {
			cursorCol = 0
		} else if ev.Type == KeyEnd {
			cursorCol = len([]rune(inputLines[cursorRow]))
		} else if ev.Type == KeyEnter {
			if attachedFile != "" {
				fileToSend := attachedFile
				attachedFile = ""
				fullText := strings.TrimSpace(strings.Join(inputLines, "\n"))
				inputLines = []string{""}
				cursorRow = 0
				cursorCol = 0
				fName := filepath.Base(fileToSend)
				c.SetStatus(fmt.Sprintf("🚀 File '%s' is being sent in background... [F6 - File Manager]", fName))
				go func(fPath, txt string) {
					_, msg := c.PostMessage("All", topic, txt, false, "", fPath)
					c.SetStatus(msg)
				}(fileToSend, fullText)
				selectedMsgIdx = len(c.GetThreadMessages(normKey)) - 1
				continue
			}

			// If empty input and a history message is selected -> toggle expand/collapse!
			if len(inputLines) == 1 && inputLines[0] == "" && selMsg != nil && selectedMsgIdx != totalMsgs-1 {
				expandedMsgs[selMsg.ID] = !expandedMsgs[selMsg.ID]
				continue
			}

			curLineRunes := []rune(inputLines[cursorRow])
			leftPart := string(curLineRunes[:cursorCol])
			rightPart := string(curLineRunes[cursorCol:])
			inputLines[cursorRow] = leftPart

			newBody := make([]string, 0, len(inputLines)+1)
			newBody = append(newBody, inputLines[:cursorRow+1]...)
			newBody = append(newBody, rightPart)
			newBody = append(newBody, inputLines[cursorRow+1:]...)
			inputLines = newBody

			cursorRow++
			cursorCol = 0
		} else if ev.Type == KeyBackspace {
			curLineRunes := []rune(inputLines[cursorRow])
			if cursorCol > 0 {
				inputLines[cursorRow] = string(curLineRunes[:cursorCol-1]) + string(curLineRunes[cursorCol:])
				cursorCol--
			} else if cursorRow > 0 {
				prevLineRunes := []rune(inputLines[cursorRow-1])
				prevLen := len(prevLineRunes)
				inputLines[cursorRow-1] = string(prevLineRunes) + string(curLineRunes)
				inputLines = append(inputLines[:cursorRow], inputLines[cursorRow+1:]...)
				cursorRow--
				cursorCol = prevLen
			}
		} else if ev.Type == KeyDelete {
			curLineRunes := []rune(inputLines[cursorRow])
			if cursorCol < len(curLineRunes) {
				inputLines[cursorRow] = string(curLineRunes[:cursorCol]) + string(curLineRunes[cursorCol+1:])
			} else if cursorRow < len(inputLines)-1 {
				nextLine := inputLines[cursorRow+1]
				inputLines[cursorRow] = string(curLineRunes) + nextLine
				inputLines = append(inputLines[:cursorRow+1], inputLines[cursorRow+2:]...)
			}
		} else if ev.Type == KeyRune && ev.Rune >= 32 {
			curLineRunes := []rune(inputLines[cursorRow])
			inputLines[cursorRow] = string(curLineRunes[:cursorCol]) + string(ev.Rune) + string(curLineRunes[cursorCol:])
			cursorCol++
		}
	}
	fmt.Print("\033[?25l")
}

func P2PChatModalDialog(c *client.NostrClient, keyChan <-chan KeyEvent, targetNick, targetPK string) {
	c.SetActiveChatPeer(targetPK)
	defer c.SetActiveChatPeer("")

	w, h := GetTermSize()
	bw, bh := max(60, w-4), max(18, h-2)
	bx, by := (w-bw)/2, (h-bh)/2
	inputLines := []string{""}
	cursorRow := 0
	cursorCol := 0
	inputScrollTop := 0
	attachedFile := ""
	var pendingDMReply *core.ReplyQuoteItem
	selectedMsgIdx := -1
	lastChatHDID := ""
	expandedMsgs := make(map[string]bool)
	viewScrollTop := 0

	for {
		if c.GetIncomingCall() != nil {
			fmt.Print("\033[?25l")
			IncomingCallDialog(c, keyChan)
			ClearScreen()
		}

		if c.GetIncomingFileOffer() != nil {
			fmt.Print("\033[?25l")
			IncomingFileOfferDialog(c, keyChan)
			ClearScreen()
		}

		if c.HasFileReceivedNotice() {
			fmt.Print("\033[?25l")
			FileReceivedDialog(c, keyChan)
			ClearScreen()
		}

		if dmNotif := c.GetIncomingDMNotification(); dmNotif != nil {
			if !strings.EqualFold(dmNotif.FromPK, targetPK) && !strings.EqualFold(dmNotif.FromNick, targetNick) {
				c.ClearIncomingDMNotification()
				if IncomingDMPopupDialog(c, keyChan, dmNotif) {
					return
				}
				ClearScreen()
			} else {
				c.ClearIncomingDMNotification()
			}
		}

		rawMsgs := c.GetChatMessages(targetPK)
		msgs := make([]*models.Message, 0, len(rawMsgs))
		seenIDs := make(map[string]bool)
		for _, m := range rawMsgs {
			if m == nil || !m.IsE2E {
				continue // STRICT SECURITY: Only display private E2E messages in P2P chat!
			}
			if m.ID != "" && seenIDs[m.ID] {
				continue
			}
			isDup := false
			for _, prev := range msgs {
				timeDiff := prev.TS - m.TS
				if timeDiff < 0 {
					timeDiff = -timeDiff
				}
				sameAuthor := (prev.FromPK != "" && prev.FromPK == m.FromPK) || (prev.From != "" && prev.From == m.From)
				if sameAuthor && prev.Body == m.Body && timeDiff <= 30 {
					isDup = true
					break
				}
			}
			if isDup {
				continue
			}
			if m.ID != "" {
				seenIDs[m.ID] = true
			}
			msgs = append(msgs, m)
		}
		sort.SliceStable(msgs, func(i, j int) bool {
			if msgs[i].TS != msgs[j].TS {
				return msgs[i].TS < msgs[j].TS
			}
			return msgs[i].ID < msgs[j].ID
		})

		totalMsgs := len(msgs)
		if selectedMsgIdx < 0 || selectedMsgIdx >= totalMsgs {
			selectedMsgIdx = max(0, totalMsgs-1)
		}

		// 3-line input box at bottom
		inputBoxH := 3
		inputStartY := by + bh - 1 - inputBoxH - 1
		msgAreaH := inputStartY - (by + 2)
		rightPaneW := 26
		msgAreaW := bw - rightPaneW - 4

		// Selected message check
		var selMsg *models.Message
		if selectedMsgIdx >= 0 && selectedMsgIdx < totalMsgs {
			selMsg = msgs[selectedMsgIdx]
		}

		// Clear only left/middle/input regions to preserve right image area
		FillRect(by, bx, inputStartY, bx+msgAreaW+3, StyleDialogBox)
		FillRect(inputStartY, bx, by+bh-1, bx+bw-1, StyleDialogBox)

		wrapState := T("switch_off")
		if c.GiftWrapMode {
			wrapState = T("switch_on")
		}
		ephState := T("switch_off")
		if c.EphemeralP2PMode {
			ephState = T("switch_on")
		}
		burnState := T("switch_off")
		if c.BurnOnReadMode {
			burnState = T("switch_on")
		}

		title := fmt.Sprintf("🔒 P2P E2E Chat <%s> │ 🛡️Wrap:%s ⚡Eph:%s 🔥Burn:%s", targetNick, wrapState, ephState, burnState)
		DrawBox(by, bx, by+bh-1, bx+bw-1, title, StyleDialogHeader)

		// Left/Middle: Messages list with multiline expand and cursor navigation
		dispLines := buildChatDisplayLines(msgs, selectedMsgIdx, expandedMsgs, c.Nickname, msgAreaW)

		selStartLine := -1
		selEndLine := -1
		for lIdx, l := range dispLines {
			if l.MsgIdx == selectedMsgIdx {
				if selStartLine == -1 {
					selStartLine = lIdx
				}
				selEndLine = lIdx
			}
		}

		if selectedMsgIdx == totalMsgs-1 || selectedMsgIdx == -1 {
			viewScrollTop = max(0, len(dispLines)-msgAreaH)
		} else if selStartLine != -1 {
			if viewScrollTop > selStartLine {
				viewScrollTop = selStartLine
			}
			if selEndLine >= viewScrollTop+msgAreaH {
				viewScrollTop = selEndLine - msgAreaH + 1
			}
		}
		if viewScrollTop < 0 {
			viewScrollTop = 0
		}

		for i := 0; i < msgAreaH; i++ {
			y := by + 2 + i
			lIdx := viewScrollTop + i
			if lIdx < len(dispLines) {
				dl := dispLines[lIdx]
				style := StyleDialogBox
				if dl.IsSel {
					style = BgCyan + Black + Bold
				} else if dl.IsMine {
					style = StyleQuote
				}
				PrintAt(y, bx+2, PadRight(dl.Text, msgAreaW), style)
			} else if totalMsgs == 0 && i == 1 {
				PrintAt(y, bx+4, T("chat_empty_compose_hint"), StyleDialogBox+Dim)
			} else {
				PrintAt(y, bx+2, strings.Repeat(" ", msgAreaW), StyleDialogBox)
			}
			PrintAt(y, bx+msgAreaW+2, "│", StyleFrame)
		}

		// Right Pane: Image Preview / Attachment Info
		imgBoxX := bx + msgAreaW + 4
		imgBoxY := by + 2
		imgBoxW := rightPaneW - 2
		imgBoxH := msgAreaH

		// Right Pane: Image Preview ONLY for images in P2P Chat
		attName, attBytes, attDiskPath := getImageBytesForMessage(selMsg, c.Nickname)
		if attachedFile != "" && GetFileTypeInfo(attachedFile).IsImage {
			ft := GetFileTypeInfo(attachedFile)
			baseName := filepath.Base(attachedFile)
			PrintAt(imgBoxY, imgBoxX, PadRight(TruncateStr(fmt.Sprintf("📎 %s %s", ft.Icon, baseName), imgBoxW), imgBoxW), BgCyan+Black+Bold)
			DrawBox(imgBoxY+2, imgBoxX, imgBoxY+imgBoxH-1, imgBoxX+imgBoxW-1, "", StyleFrameCyan)
			if lastChatHDID != attachedFile {
				lastChatHDID = attachedFile
				if rb, err := os.ReadFile(attachedFile); err == nil && len(rb) > 0 {
					RenderHDInline(rb, imgBoxX+1, imgBoxY+3, imgBoxW-2, imgBoxH-4)
				}
			}
		} else if len(attBytes) > 0 {
			PrintAt(imgBoxY, imgBoxX, PadRight(TruncateStr(fmt.Sprintf("🖼️ %s", attName), imgBoxW), imgBoxW), StyleHeader)
			actionText := "[O]-Open viewer"
			if attDiskPath == "" {
				actionText = "[S]-Download"
			}
			PrintAt(imgBoxY+1, imgBoxX, PadRight(actionText, imgBoxW), StyleQuote)
			DrawBox(imgBoxY+2, imgBoxX, imgBoxY+imgBoxH-1, imgBoxX+imgBoxW-1, "", StyleFrameCyan)

			cacheKey := selMsg.ID + "_" + attName
			if lastChatHDID != cacheKey {
				lastChatHDID = cacheKey
				RenderHDInline(attBytes, imgBoxX+1, imgBoxY+3, imgBoxW-2, imgBoxH-4)
			}
		} else {
			if lastChatHDID != "" {
				lastChatHDID = ""
				FillRect(imgBoxY, imgBoxX, imgBoxY+imgBoxH-1, imgBoxX+imgBoxW-1, StyleDialogBox)
			}
			FillRect(imgBoxY, imgBoxX, imgBoxY+imgBoxH-1, imgBoxX+imgBoxW-1, StyleDialogBox)
			PrintAt(imgBoxY+1, imgBoxX, PadRight("No attachments", imgBoxW), StyleDialogBox+Dim)
		}

		// 3. Divider above multiline input box
		PrintAt(inputStartY, bx+1, strings.Repeat("─", bw-2), StyleFrameCyan)
		totLines := len(inputLines)
		attachBadge := ""
		if attachedFile != "" {
			ft := GetFileTypeInfo(attachedFile)
			attachBadge = fmt.Sprintf(" 📎 [%s %s] ", ft.Icon, filepath.Base(attachedFile))
		}
		inputLabel := fmt.Sprintf(" 📝 Input (%d/%d) %s[^W: 🛡️Wrap (%s) | ^B: 🔥Burn (%s) | ^K: 🔒Net | ^S: Send | Esc: Exit] ", cursorRow+1, totLines, attachBadge, wrapState, burnState)
		PrintAt(inputStartY, bx+3, TruncateStr(inputLabel, bw-6), StyleHeader)

		// 4. Render 3 lines of input box
		if cursorRow < inputScrollTop {
			inputScrollTop = cursorRow
		} else if cursorRow >= inputScrollTop+3 {
			inputScrollTop = cursorRow - 2
		}
		if inputScrollTop < 0 {
			inputScrollTop = 0
		}

		for slot := 0; slot < 3; slot++ {
			lIdx := inputScrollTop + slot
			lY := inputStartY + 1 + slot
			pfx := fmt.Sprintf(" %2d│ ", lIdx+1)
			lineTxt := ""
			if lIdx < totLines {
				lineTxt = inputLines[lIdx]
			}
			PrintAt(lY, bx+2, pfx, StyleHeader)
			textSpace := bw - 4 - len([]rune(pfx))
			PrintAt(lY, bx+2+len([]rune(pfx)), PadRight(TruncateStr(lineTxt, textSpace), textSpace), BgBlack+BrightWhite)
		}

		// Bottom hotkey hints
		hints := fmt.Sprintf(" [F3/^P:📞Call] [F6:🛡️Wrap:%s] [F7:⚡Eph:%s] [F8:🔥Burn:%s] [^D]:Delete [^S/F5]:Send [^F/F2]:File [Esc]:Exit", wrapState, ephState, burnState)
		PrintAt(by+bh-1, bx+2, PadRight(TruncateStr(hints, bw-4), bw-4), BgBlue+BrightYellow+Bold)

		// Position cursor
		curSlot := cursorRow - inputScrollTop
		if curSlot >= 0 && curSlot < 3 {
			curDispY := inputStartY + 1 + curSlot
			pfxLen := 5
			curDispX := bx + 2 + pfxLen + cursorCol
			MoveTo(curDispY, curDispX)
			fmt.Print("\033[?25h") // Show cursor
		}

		var ev KeyEvent
		select {
		case ev = <-keyChan:
		case <-time.After(100 * time.Millisecond):
			continue
		}

		if ev.Type == KeyEsc {
			fmt.Print("\033[?25l")
			break
		}

		// [F3] or [Ctrl+P] -> Call peer directly from chat
		if ev.Type == KeyF3 || (ev.Type == KeyRune && (ev.Rune == 16 /* Ctrl+P */ || (len(inputLines) == 1 && inputLines[0] == "" && (ev.Rune == 'c' || ev.Rune == 'C')))) {
			fmt.Print("\033[?25l")
			CallDialog(c, keyChan, targetNick)
			ClearScreen()
			continue
		}

		// [Ctrl+D] or [Delete] (when input is empty) -> Delete message / branch / clear chat
		if (ev.Type == KeyRune && ev.Rune == 4 /* Ctrl+D */) || (ev.Type == KeyDelete && len(inputLines) == 1 && inputLines[0] == "") {
			fmt.Print("\033[?25l")
			prompt := fmt.Sprintf("Delete: [1] Selected message  [2] Thread  [3] ALL history with <%s>  [Esc:Cancel]:", targetNick)
			ans := InputBox(keyChan, "Delete in Chat", prompt, "1")
			if ans == "1" && selMsg != nil {
				_, m := c.DeleteMessage(selMsg.ID)
				c.SetStatus(m)
				ClearScreen()
			} else if ans == "2" && selMsg != nil {
				_, m, _ := c.DeleteMessageBranch(selMsg.ID)
				c.SetStatus(m)
				ClearScreen()
			} else if ans == "3" {
				_, m, _ := c.DeleteChatHistory(targetPK)
				c.SetStatus(m)
				ClearScreen()
			}
			continue
		}

		// [Ctrl+W] or [F6] -> Toggle NIP-59 Gift Wrap
		if (ev.Type == KeyRune && (ev.Rune == 23 /* Ctrl+W */ || (len(inputLines) == 1 && inputLines[0] == "" && (ev.Rune == 'w' || ev.Rune == 'W')))) || ev.Type == KeyF6 {
			gw := c.ToggleGiftWrapMode()
			if gw {
				c.SetStatus("🛡️ NIP-59 Gift Wrap: ENABLED (metadata and sender hidden)")
			} else {
				c.SetStatus("🛡️ NIP-59 Gift Wrap: DISABLED (plain NIP-04 DM)")
			}
			continue
		}

		// [Ctrl+E] or [F7] -> Toggle Ephemeral Mode (no relay persistence)
		if (ev.Type == KeyRune && (ev.Rune == 5 /* Ctrl+E */ || (len(inputLines) == 1 && inputLines[0] == "" && (ev.Rune == 'e' || ev.Rune == 'E')))) || ev.Type == KeyF7 {
			eph := c.ToggleEphemeralMode()
			if eph {
				c.SetStatus("⚡ Ephemeral P2P messages: ENABLED (not stored on relays)")
			} else {
				c.SetStatus("⚡ Ephemeral P2P messages: DISABLED")
			}
			continue
		}

		// [Ctrl+B] or [F8] -> Toggle Burn on Read
		if (ev.Type == KeyRune && (ev.Rune == 2 /* Ctrl+B */ || (len(inputLines) == 1 && inputLines[0] == "" && (ev.Rune == 'b' || ev.Rune == 'B')))) || ev.Type == KeyF8 {
			burn := c.ToggleBurnOnReadMode()
			if burn {
				c.SetStatus("🔥 Burn-on-Read messages: ENABLED (deleted from relays)")
			} else {
				c.SetStatus("🔥 Burn-on-Read messages: DISABLED")
			}
			continue
		}

		// Chat message navigation: PageUp / PageDown
		if ev.Type == KeyPageUp {
			if selectedMsgIdx > 0 {
				selectedMsgIdx = max(0, selectedMsgIdx-5)
			}
			continue
		}
		if ev.Type == KeyPageDown {
			if selectedMsgIdx < totalMsgs-1 {
				selectedMsgIdx = min(totalMsgs-1, selectedMsgIdx+5)
			}
			continue
		}

		// Attach File (Interactive File Selector)
		if (ev.Type == KeyRune && ev.Rune == 6 /* Ctrl+F */) || ev.Type == KeyF2 {
			fmt.Print("\033[?25l")
			path := FileSelectorDialog(keyChan, "", attachedFile != "")
			if path == "__CLEAR__" {
				attachedFile = ""
				c.SetStatus("Attachment removed")
			} else if path != "" {
				attachedFile = path
				c.SetStatus(fmt.Sprintf("📎 File attached: %s", filepath.Base(path)))
			}
			continue
		}

		// Send Secret Network Invite (Ctrl+K)
		if ev.Type == KeyRune && ev.Rune == 11 /* Ctrl+K */ {
			fmt.Print("\033[?25l")
			uri, netName, ok := selectSecretNetworkInviteDialog(c, keyChan)
			ClearScreen()
			if ok && uri != "" {
				_, statusMsg := c.PostMessage(targetPK, "Direct Message (E2E)", uri, true, "", "")
				if statusMsg != "" {
					c.SetStatus(fmt.Sprintf("🔒 Invitation to \"%s\": %s", netName, statusMsg))
				} else {
					c.SetStatus(fmt.Sprintf("🔒 Invitation to \"%s\" sent", netName))
				}
				selectedMsgIdx = len(c.GetChatMessages(targetPK)) - 1
			}
			continue
		}

		// Join Secret Network Invite from selected DM message: 'j', 'J'
		if (ev.Type == KeyRune && (ev.Rune == 'j' || ev.Rune == 'J')) && len(inputLines) == 1 && inputLines[0] == "" {
			if selMsg != nil {
				invites := models.ExtractSecretNetworkInvites(selMsg.Body)
				if len(invites) > 0 {
					fmt.Print("\033[?25l")
					joinSecretNetworkInvitesDialog(c, keyChan, invites)
					ClearScreen()
				}
			}
			continue
		}

		// Open File Transfers dialog (Inbox / Outbox)
		if ev.Type == KeyF4 || (ev.Type == KeyRune && (ev.Rune == 20 /* Ctrl+T */ || (len(inputLines) == 1 && inputLines[0] == "" && (ev.Rune == 't' || ev.Rune == 'T')))) {
			fmt.Print("\033[?25l")
			FileTransfersDialog(c, keyChan)
			ClearScreen()
			continue
		}

		// Open / Download selected attachment in external viewer
		if (ev.Type == KeyRune && (ev.Rune == 'o' || ev.Rune == 'O')) && len(inputLines) == 1 && inputLines[0] == "" {
			_, attBytes, attDiskPath := getImageBytesForMessage(selMsg, c.Nickname)
			if attDiskPath != "" {
				OpenFileInSystemExplorer(attDiskPath)
			} else if len(attBytes) > 0 {
				savedPath, msg := SaveAttachment(c, selMsg)
				c.SetStatus(msg)
				if savedPath != "" {
					OpenFileInSystemExplorer(savedPath)
				}
			}
			continue
		}

		// View full multiline message in modal dialog: 'v', 'V'
		if (ev.Type == KeyRune && (ev.Rune == 'v' || ev.Rune == 'V')) && len(inputLines) == 1 && inputLines[0] == "" {
			if selMsg != nil {
				fmt.Print("\033[?25l")
				ViewMessageModalDialog(c, keyChan, selMsg)
				ClearScreen()
			}
			continue
		}

		// Toggle expand on Space when input is empty
		if (ev.Type == KeyRune && ev.Rune == ' ') && len(inputLines) == 1 && inputLines[0] == "" {
			if selMsg != nil && selectedMsgIdx != totalMsgs-1 {
				expandedMsgs[selMsg.ID] = !expandedMsgs[selMsg.ID]
			}
			continue
		}

		// Download selected attachment
		if (ev.Type == KeyRune && (ev.Rune == 4 /* Ctrl+D */ || ev.Rune == 's' || ev.Rune == 'S')) && len(inputLines) == 1 && inputLines[0] == "" {
			if selMsg != nil && selMsg.ImageAttachment != nil {
				savedPath, msg := SaveAttachment(c, selMsg)
				c.SetStatus(msg)
				if savedPath != "" {
					OpenFileInSystemExplorer(savedPath)
				}
			}
			continue
		}

		// Reply to selected DM message: Ctrl+R
		if ev.Type == KeyRune && ev.Rune == 18 /* Ctrl+R */ {
			if selMsg != nil && selMsg.ID != "" {
				pendingDMReply = &core.ReplyQuoteItem{
					MessageID:  selMsg.ID,
					SenderNick: selMsg.From,
					Snippet:    secretgroups.SanitizeReplySnippet(selMsg.Body),
				}
				c.SetStatus(fmt.Sprintf("↩ Replying to %s: %s", pendingDMReply.SenderNick, pendingDMReply.Snippet))
			}
			continue
		}

		// Paste image from OS clipboard: Ctrl+V
		if ev.Type == KeyRune && ev.Rune == 22 /* Ctrl+V */ {
			if stagedPath, err := PasteClipboardImageForTUI(); err == nil && stagedPath != "" {
				if attachedFile != "" {
					media.DiscardStagedImage(attachedFile)
				}
				attachedFile = stagedPath
				c.SetStatus(fmt.Sprintf("🖼️ Pasted clipboard image: %s", filepath.Base(stagedPath)))
			} else {
				c.SetStatus(fmt.Sprintf("Clipboard paste: %v", err))
			}
			continue
		}

		// Send message: Ctrl+S / F5
		if (ev.Type == KeyRune && (ev.Rune == 19 /* Ctrl+S */ || ev.Rune == 24 /* Ctrl+X */)) || ev.Type == KeyF5 {
			fullText := strings.TrimSpace(strings.Join(inputLines, "\n"))
			if fullText != "" || attachedFile != "" {
				fileToSend := attachedFile
				attachedFile = ""
				replyCtx := pendingDMReply
				pendingDMReply = nil
				inputLines = []string{""}
				cursorRow = 0
				cursorCol = 0
				if replyCtx != nil {
					eng := core.NewEngineWithClient(c)
					if err := eng.SendChatMessageWithReply("e2e", targetPK, fullText, fileToSend, replyCtx.MessageID, replyCtx.SenderNick, replyCtx.Snippet, false); err != nil {
						c.SetStatus(fmt.Sprintf("Send error: %v", err))
					} else {
						c.SetStatus("✓ Reply sent")
					}
					if fileToSend != "" {
						media.DiscardStagedImage(fileToSend)
					}
				} else if fileToSend != "" {
					fName := filepath.Base(fileToSend)
					c.SetStatus(fmt.Sprintf("🚀 File '%s' is being sent in background... [F6 - File Manager]", fName))
					go func(tpk, txt, fPath string) {
						defer media.DiscardStagedImage(fPath)
						_, msg := c.PostMessage(tpk, "Direct Message (E2E)", txt, true, "", fPath)
						c.SetStatus(msg)
					}(targetPK, fullText, fileToSend)
				} else {
					_, statusMsg := c.PostMessage(targetPK, "Direct Message (E2E)", fullText, true, "", "")
					c.SetStatus(statusMsg)
				}
				selectedMsgIdx = len(c.GetChatMessages(targetPK)) - 1
			}
			continue
		}

		// Multiline navigation & editing
		if ev.Type == KeyUp {
			if cursorRow > 0 {
				cursorRow--
				cursorCol = min(cursorCol, len([]rune(inputLines[cursorRow])))
			} else if selectedMsgIdx > 0 {
				selectedMsgIdx--
			}
		} else if ev.Type == KeyDown {
			if cursorRow < len(inputLines)-1 {
				cursorRow++
				cursorCol = min(cursorCol, len([]rune(inputLines[cursorRow])))
			} else if selectedMsgIdx < totalMsgs-1 {
				selectedMsgIdx++
			}
		} else if ev.Type == KeyLeft {
			if cursorCol > 0 {
				cursorCol--
			} else if cursorRow > 0 {
				cursorRow--
				cursorCol = len([]rune(inputLines[cursorRow]))
			}
		} else if ev.Type == KeyRight {
			if cursorCol < len([]rune(inputLines[cursorRow])) {
				cursorCol++
			} else if cursorRow < len(inputLines)-1 {
				cursorRow++
				cursorCol = 0
			}
		} else if ev.Type == KeyHome {
			cursorCol = 0
		} else if ev.Type == KeyEnd {
			cursorCol = len([]rune(inputLines[cursorRow]))
		} else if ev.Type == KeyEnter {
			if attachedFile != "" {
				fileToSend := attachedFile
				attachedFile = ""
				fullText := strings.TrimSpace(strings.Join(inputLines, "\n"))
				inputLines = []string{""}
				cursorRow = 0
				cursorCol = 0
				fName := filepath.Base(fileToSend)
				c.SetStatus(fmt.Sprintf("🚀 File '%s' is being sent in background... [F6 - File Manager]", fName))
				go func(tpk, txt, fPath string) {
					_, msg := c.PostMessage(tpk, "Direct Message (E2E)", txt, true, "", fPath)
					c.SetStatus(msg)
				}(targetPK, fullText, fileToSend)
				selectedMsgIdx = len(c.GetChatMessages(targetPK)) - 1
				continue
			}

			// If empty input and a history message is selected -> toggle expand/collapse!
			if len(inputLines) == 1 && inputLines[0] == "" && selMsg != nil && selectedMsgIdx != totalMsgs-1 {
				expandedMsgs[selMsg.ID] = !expandedMsgs[selMsg.ID]
				continue
			}

			curLineRunes := []rune(inputLines[cursorRow])
			leftPart := string(curLineRunes[:cursorCol])
			rightPart := string(curLineRunes[cursorCol:])
			inputLines[cursorRow] = leftPart

			newBody := make([]string, 0, len(inputLines)+1)
			newBody = append(newBody, inputLines[:cursorRow+1]...)
			newBody = append(newBody, rightPart)
			newBody = append(newBody, inputLines[cursorRow+1:]...)
			inputLines = newBody

			cursorRow++
			cursorCol = 0
		} else if ev.Type == KeyBackspace {
			curLineRunes := []rune(inputLines[cursorRow])
			if cursorCol > 0 {
				inputLines[cursorRow] = string(curLineRunes[:cursorCol-1]) + string(curLineRunes[cursorCol:])
				cursorCol--
			} else if cursorRow > 0 {
				prevLineRunes := []rune(inputLines[cursorRow-1])
				prevLen := len(prevLineRunes)
				inputLines[cursorRow-1] = string(prevLineRunes) + string(curLineRunes)
				inputLines = append(inputLines[:cursorRow], inputLines[cursorRow+1:]...)
				cursorRow--
				cursorCol = prevLen
			}
		} else if ev.Type == KeyDelete {
			curLineRunes := []rune(inputLines[cursorRow])
			if cursorCol < len(curLineRunes) {
				inputLines[cursorRow] = string(curLineRunes[:cursorCol]) + string(curLineRunes[cursorCol+1:])
			} else if cursorRow < len(inputLines)-1 {
				nextLine := inputLines[cursorRow+1]
				inputLines[cursorRow] = string(curLineRunes) + nextLine
				inputLines = append(inputLines[:cursorRow+1], inputLines[cursorRow+2:]...)
			}
		} else if ev.Type == KeyRune && (ev.Rune == 'B' || ev.Rune == 'b') && len(inputLines) == 1 && inputLines[0] == "" && selMsg != nil {
			if bm := core.ExtractBurnMediaMeta(selMsg, nil); bm != nil && !bm.Burned {
				eng := core.NewEngineWithClient(c)
				eng.BurnDMImageNow(selMsg.ID, bm.BurnID)
				c.SetStatus("🔥 Burn-after-unblur photo shredded locally")
				continue
			}
			curLineRunes := []rune(inputLines[cursorRow])
			inputLines[cursorRow] = string(curLineRunes[:cursorCol]) + string(ev.Rune) + string(curLineRunes[cursorCol:])
			cursorCol++
		} else if ev.Type == KeyRune && ev.Rune >= 32 {
			curLineRunes := []rune(inputLines[cursorRow])
			inputLines[cursorRow] = string(curLineRunes[:cursorCol]) + string(ev.Rune) + string(curLineRunes[cursorCol:])
			cursorCol++
		}
	}
	fmt.Print("\033[?25l")
}

func ShowInfoPopup(keyChan <-chan KeyEvent, title string, lines []string) {
	w, h := GetTermSize()
	bw, bh := min(76, w-4), min(len(lines)+6, h-4)
	if bh < 8 {
		bh = 8
	}
	bx, by := (w-bw)/2, (h-bh)/2

	FillRect(by, bx, by+bh-1, bx+bw-1, StyleDialogBox)
	DrawBox(by, bx, by+bh-1, bx+bw-1, title, StyleDialogHeader)

	for i, l := range lines {
		if i >= bh-4 {
			break
		}
		PrintAt(by+2+i, bx+3, TruncateStr(l, bw-6), StyleDialogBox)
	}

	PrintAt(by+bh-2, bx+3, T("help_press_any_key"), StyleDialogHeader)

	for {
		ev := <-keyChan
		if ev.Type == KeyEsc || ev.Type == KeyEnter || ev.Type == KeyRune {
			break
		}
	}
}

func AudioSettingsDialog(c *client.NostrClient, keyChan <-chan KeyEvent) {
	devices := core.GetAudioDevices()
	var lines []string
	if len(devices) == 0 {
		lines = append(lines, "No audio devices detected")
	} else {
		for _, d := range devices {
			typeStr := "IN/OUT"
			if d.IsInput && !d.IsOutput {
				typeStr = "IN"
			} else if !d.IsInput && d.IsOutput {
				typeStr = "OUT"
			}
			mark := ""
			if d.IsActiveIn && d.IsActiveOut {
				mark = " [IN/OUT active]"
			} else if d.IsActiveOut {
				mark = " [Speaker/OUT]"
			} else if d.IsActiveIn {
				mark = " [Mic/IN]"
			}
			lines = append(lines, fmt.Sprintf("[%d] %s (%s)%s", d.Index, d.Name, typeStr, mark))
		}
	}
	ShowInfoPopup(keyChan, "Audio Devices (Speaker & Mic)", lines)
}

// EchoSignatureSettingsDialog lets the user toggle random Echo signatures and set a custom slogan.
func EchoSignatureSettingsDialog(c *client.NostrClient, keyChan <-chan KeyEvent) {
	eng := core.GetGlobalEngine()
	cfg := eng.GetEchoSignatureSettings()
	randomEnabled := cfg.RandomEnabled
	customText := cfg.CustomText

	for {
		w, h := GetTermSize()
		bw, bh := min(74, w-4), 12
		bx, by := (w-bw)/2, (h-bh)/2

		FillRect(by, bx, by+bh-1, bx+bw-1, StyleDialogBox)
		DrawBox(by, bx, by+bh-1, bx+bw-1, " ✍️ "+T("echo_sig_title")+" ", StyleDialogHeader)

		toggleStr := T("switch_off")
		if randomEnabled {
			toggleStr = T("switch_on")
		}
		PrintAt(by+2, bx+3, TruncateStr(fmt.Sprintf("[Tab/Space] %s: [%s]", T("echo_sig_random_label"), toggleStr), bw-6), StyleDialogBox+Bold)
		PrintAt(by+4, bx+3, TruncateStr(T("echo_sig_custom_label")+":", bw-6), StyleDialogBox)

		fieldW := bw - 6
		displayVal := customText + "_"
		if len([]rune(displayVal)) > fieldW-2 {
			r := []rune(displayVal)
			displayVal = string(r[len(r)-(fieldW-2):])
		}
		PrintAt(by+5, bx+3, PadRight(displayVal, fieldW), BgBlack+BrightWhite)

		PrintAt(by+8, bx+3, TruncateStr(T("echo_sig_hints"), bw-6), StyleDialogBox+Dim)

		ev := <-keyChan
		if ev.Type == KeyEsc || (ev.Type == KeyRune && ev.Rune == 3 /* Ctrl+C */) {
			return
		}
		if ev.Type == KeyEnter {
			if err := eng.SetEchoSignatureSettings(randomEnabled, customText); err != nil {
				c.SetStatus("❌ " + err.Error())
			} else {
				c.SetStatus("✓ " + T("echo_sig_saved"))
			}
			return
		}
		if ev.Type == KeyTab || (ev.Type == KeyRune && ev.Rune == ' ' && customText == "") {
			randomEnabled = !randomEnabled
			continue
		}
		if ev.Type == KeyBackspace {
			r := []rune(customText)
			if len(r) > 0 {
				customText = string(r[:len(r)-1])
			}
			continue
		}
		if ev.Type == KeyRune && ev.Rune >= 32 {
			customText += string(ev.Rune)
		}
	}
}

// SoftwareUpdateDialog displays software update details and provides an install action.
func SoftwareUpdateDialog(c *client.NostrClient, keyChan <-chan KeyEvent) {
	st := c.GetUpdateStatus()
	w, h := GetTermSize()
	bw, bh := min(76, w-4), min(20, h-4)
	if bh < 12 {
		bh = 12
	}
	bx, by := (w-bw)/2, (h-bh)/2

	curVerName, _ := st["current_version_name"].(string)
	curVerCode, _ := st["current_version_code"].(int)
	hasUpdate, _ := st["has_update"].(bool)

	FillRect(by, bx, by+bh-1, bx+bw-1, StyleDialogBox)
	DrawBox(by, bx, by+bh-1, bx+bw-1, " 🚀 SOFTWARE UPDATE ", StyleDialogHeader)

	PrintAt(by+2, bx+3, fmt.Sprintf("Current version: %s (build %d)", curVerName, curVerCode), StyleDialogBox+Bold)

	if !hasUpdate {
		PrintAt(by+4, bx+3, "✓ You are running the latest version!", StyleDialogBox)
		PrintAt(by+6, bx+3, "[C] - Check for updates on relays", StyleDialogHeader)
		PrintAt(by+bh-2, bx+3, "[Esc / Enter] - Close", StyleDialogHeader)

		for {
			ev := <-keyChan
			if ev.Type == KeyEsc || ev.Type == KeyEnter {
				return
			}
			if ev.Type == KeyRune && (ev.Rune == 'c' || ev.Rune == 'C') {
				c.CheckForUpdates()
				c.SetStatus("Sent update check request (Kind 30099)...")
				return
			}
		}
	}

	updVerName, _ := st["update_version_name"].(string)
	updVerCode, _ := st["update_version_code"].(int)
	updSize, _ := st["artifact_size"].(int64)
	updFile, _ := st["artifact_file_name"].(string)
	updSHA, _ := st["artifact_sha256"].(string)
	signerCount, _ := st["valid_signer_count"].(int)
	signersList, _ := st["signer_ids"].([]string)

	PrintAt(by+3, bx+3, fmt.Sprintf("Available: v%s (build %d) ⚛️ ML-DSA-65 Quorum (%d/10)", updVerName, updVerCode, signerCount), StyleDialogBox+Bold)
	if len(signersList) > 0 {
		PrintAt(by+4, bx+3, fmt.Sprintf("Signers: %s", strings.Join(signersList, ", ")), StyleDialogBox)
	}
	if updSize > 0 {
		mb := float64(updSize) / (1024 * 1024)
		PrintAt(by+5, bx+3, fmt.Sprintf("File: %s (%.2f MB)", updFile, mb), StyleDialogBox)
	}
	if len(updSHA) > 16 {
		PrintAt(by+6, bx+3, fmt.Sprintf("SHA-256: %s...", updSHA[:16]), StyleDialogBox)
	}

	PrintAt(by+8, bx+3, "[I / Enter] - Install update now", StyleDialogHeader)
	PrintAt(by+9, bx+3, "[L / Esc]   - Later", StyleDialogHeader)

	for {
		ev := <-keyChan
		if ev.Type == KeyEsc || (ev.Type == KeyRune && (ev.Rune == 'l' || ev.Rune == 'L')) {
			c.DismissUpdate(updVerCode)
			c.SetStatus(fmt.Sprintf("Update v%s deferred. Available in Settings [O].", updVerName))
			return
		}
		if ev.Type == KeyEnter || (ev.Type == KeyRune && (ev.Rune == 'i' || ev.Rune == 'I')) {
			// Start download & installation in progress screen
			manifest := c.GetLatestUpdateManifest()
			if manifest == nil {
				c.SetStatus("Error: update manifest not found")
				return
			}
			platform := c.GetTargetPlatform()
			art := manifest.FindArtifact(platform)
			if art == nil {
				c.SetStatus(fmt.Sprintf("Error: no build for platform %s", platform))
				return
			}

			stagingDir, stageErr := core.DesktopUpdatesStagingDir(core.GetBaseDataDir())
			if stageErr != nil || stagingDir == "" {
				stagingDir = os.TempDir()
			}
			destPath := filepath.Join(stagingDir, art.FileName)
			chunkFetcher := func(chunkIdx int) (*core.UpdateChunkPayload, error) {
				ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
				defer cancel()
				return c.FetchChunkFromRelays(ctx, art.SHA256, chunkIdx)
			}

			progChan := make(chan int, 32)
			statusMsg := "Downloading..."
			errChan := make(chan error, 1)

			go func() {
				progressWrapper := func(done, total int64) {
					pct := 0
					if total > 0 {
						pct = int((done * 100) / total)
					}
					select {
					case progChan <- pct:
					default:
					}
				}
				ctx := context.Background()
				var updHTTPClient *http.Client
				var dlOpts core.UpdateDownloadOptions
				if c != nil {
					dlOpts = c.BuildUpdateDownloadOptions(manifest, art)
					if c.TorMgr != nil {
						updHTTPClient = c.TorMgr.GetUntrustedHTTPClient(0)
					}
				}
				if err := core.DownloadArtifactToFileWithOptions(ctx, art, destPath, updHTTPClient, dlOpts, chunkFetcher, progressWrapper); err != nil {
					errChan <- err
					return
				}
				if err := core.ApplyDesktopBinaryReplacementWithHash("", destPath, art.SHA256); err != nil {
					errChan <- err
					return
				}
				errChan <- nil
			}()

			// Progress Loop
			ticker := time.NewTicker(100 * time.Millisecond)
			defer ticker.Stop()
			lastPct := 0

		installLoop:
			for {
				select {
				case err := <-errChan:
					if err != nil {
						c.SetStatus(fmt.Sprintf("Install error: %v", err))
					} else {
						c.SetStatus("Update installed! Restarting...")
						InfoBox(keyChan, " UPDATE INSTALLED ", "Application binary replaced successfully.\nReady to restart.")
					}
					return
				case pct := <-progChan:
					lastPct = pct
					statusMsg = fmt.Sprintf("Downloading chunks: %d%%", pct)
				case <-ticker.C:
					PrintAt(by+10, bx+3, fmt.Sprintf("%s [%-30s]", statusMsg, strings.Repeat("█", lastPct*30/100)), StyleDialogHeader)
				case ev := <-keyChan:
					if ev.Type == KeyEsc {
						break installLoop
					}
				}
			}
			return
		}
	}
}


func CallDialog(c *client.NostrClient, keyChan <-chan KeyEvent, targetDefault string) {
	target := targetDefault
	if target == "" {
		target = InputBox(keyChan, "Voice Call", "Who to call (Nickname or npub):", "")
		if target == "" {
			return
		}
	}

	inN, outN := core.GetActiveAudioDeviceNames()
	c.ProbePeerCapabilities(target)
	selIdx := 0

	type callOption struct {
		key       string
		mode      string
		name      string
		desc      string
		available bool
		reason    string
	}

	buildOptions := func() ([]callOption, string) {
		matrix := c.GetCallCompatibilityMatrix(target)
		rm := matrix.Modes["relay"]
		dm := matrix.Modes["direct"]

		opts := []callOption{
			{
				key:       "1",
				mode:      "relay",
				name:      "🌐 Nostr Relays",
				desc:      rm.StatusText + " │ " + rm.Reason,
				available: rm.Available,
				reason:    rm.Reason,
			},
			{
				key:       "3",
				mode:      "direct",
				name:      "⚡ Direct UDP",
				desc:      dm.StatusText + " │ " + dm.Reason,
				available: dm.Available,
				reason:    dm.Reason,
			},
		}
		return opts, matrix.RecommendedMode
	}

	options, _ := buildOptions()

	for {
		// Periodically refresh options in case instant probe replied
		options, _ = buildOptions()

		w, h := GetTermSize()
		bw, bh := min(80, w-4), 13
		bx, by := (w-bw)/2, (h-bh)/2

		FillRect(by, bx, by+bh-1, bx+bw-1, StyleDialogBox)
		DrawBox(by, bx, by+bh-1, bx+bw-1, fmt.Sprintf(" Call Setup for <%s> ", target), StyleDialogHeader)

		devStr := fmt.Sprintf("🎧 %s │ 🎙️ %s", TruncateStr(outN, 26), TruncateStr(inN, 26))
		PrintAt(by+2, bx+3, TruncateStr(devStr, bw-6), StyleDialogBox+Dim)

		for i, opt := range options {
			prefix := "   "
			style := StyleDialogBox
			if !opt.available {
				style = StyleDialogBox + Dim
			}
			if i == selIdx {
				prefix = " ▶ "
				if opt.available {
					style = BgCyan + Black + Bold
				} else {
					style = BgYellow + Black + Bold
				}
			}
			line := fmt.Sprintf("%s[%s] %-16s │ %s", prefix, opt.key, opt.name, opt.desc)
			PrintAt(by+4+i*2, bx+2, PadRight(TruncateStr(line, bw-4), bw-4), style)
		}

		hint := " [↑/↓]Select  [Enter/1]Relays  [3]Direct UDP  [O]Audio  [Esc]Cancel "
		PrintAt(by+bh-2, bx+2, PadRight(TruncateStr(hint, bw-4), bw-4), StyleDialogHeader)

		var ev KeyEvent
		select {
		case ev = <-keyChan:
		case <-time.After(200 * time.Millisecond):
			continue
		}

		if ev.Type == KeyEsc || (ev.Type == KeyRune && (ev.Rune == 27 || ev.Rune == 'q' || ev.Rune == 'Q')) {
			break
		}

		triggerCall := func(mode, name string) bool {
			matrix := c.GetCallCompatibilityMatrix(target)
			if mInfo, ok := matrix.Modes[mode]; ok && !mInfo.Available {
				c.SetStatus("⚠️ " + mInfo.Reason)
				return false
			}
			PrintAt(by+bh-2, bx+2, PadRight(fmt.Sprintf(" ⏳ Starting call [%s]... Please wait... ", name), bw-4), BgYellow+Black+Bold)
			c.SetStatus(fmt.Sprintf("⏳ Initializing audio and starting call to <%s> [%s]...", target, name))
			c.StartCall(target, mode)
			return true
		}

		if ev.Type == KeyDown || (ev.Type == KeyRune && (ev.Rune == 'j' || ev.Rune == 'J')) {
			if selIdx < len(options)-1 {
				selIdx++
			}
		} else if ev.Type == KeyUp || (ev.Type == KeyRune && (ev.Rune == 'k' || ev.Rune == 'K')) {
			if selIdx > 0 {
				selIdx--
			}
		} else if ev.Type == KeyEnter || (ev.Type == KeyRune && ev.Rune == ' ') {
			if selIdx < len(options) && triggerCall(options[selIdx].mode, options[selIdx].name) {
				break
			}
		} else if ev.Type == KeyRune {
			if ev.Rune == '1' {
				if len(options) > 0 && triggerCall(options[0].mode, options[0].name) {
					break
				}
			} else if ev.Rune == '2' || ev.Rune == 't' || ev.Rune == 'T' {
				c.SetStatus("ℹ️ Option 2 (Tor) removed. Available: [1] Nostr relays and [3] Direct UDP")
			} else if ev.Rune == '3' {
				if len(options) > 1 && triggerCall(options[1].mode, options[1].name) {
					break
				}
			} else if ev.Rune == 'r' || ev.Rune == 'R' {
				if triggerCall("relay", "🌐 Nostr Relays") {
					break
				}
			} else if ev.Rune == 'p' || ev.Rune == 'P' || ev.Rune == 'd' || ev.Rune == 'D' {
				if triggerCall("direct", "⚡ Direct UDP") {
					break
				}
			} else if ev.Rune == 'o' || ev.Rune == 'O' {
				AudioSettingsDialog(c, keyChan)
				inN, outN = core.GetActiveAudioDeviceNames()
			}
		}
	}
}

func IncomingCallDialog(c *client.NostrClient, keyChan <-chan KeyEvent) {
	inc := c.GetIncomingCall()
	if inc == nil {
		return
	}

	StartRingtone()
	defer StopRingtone()

	w, h := GetTermSize()
	bw, bh := min(70, w-4), 10
	bx, by := (w-bw)/2, (h-bh)/2

	callerNick, _ := inc["caller_nick"].(string)
	if callerNick == "" {
		if pk, ok := inc["caller_pk"].(string); ok && len(pk) >= 8 {
			callerNick = pk[:8]
		} else {
			callerNick = "Unknown"
		}
	}
	mode, _ := inc["mode"].(string)
	modeStr := "⚡ Direct P2P"
	if mode == "relay" {
		modeStr = "🌐 Nostr Relays (IP Hidden)"
	} else if mode == "tor" {
		modeStr = "🧅 Anonymous Tor Onion"
	}

	inN, outN := core.GetActiveAudioDeviceNames()

	FillRect(by, bx, by+bh-1, bx+bw-1, BgRed+BrightWhite)
	DrawBox(by, bx, by+bh-1, bx+bw-1, T("incoming_call_title"), BgRed+BrightWhite+Bold)

	PrintAt(by+2, bx+4, fmt.Sprintf("Incoming call from: <%s> [%s]", callerNick, modeStr), BgRed+BrightWhite+Bold)
	PrintAt(by+3, bx+4, fmt.Sprintf("🎧 %s │ 🎙️ %s", TruncateStr(outN, 26), TruncateStr(inN, 26)), BgRed+BrightWhite)
	PrintAt(by+5, bx+4, "  [Y/C] / [Enter] - Accept     [N/H] / [Esc] - Decline  ", BgWhite+Black+Bold)

	logger.Log("UI_DIALOG", "IncomingCallDialog displayed: caller=<%s> mode=%s", callerNick, modeStr)
	startTime := time.Now()

	for {
		if time.Since(startTime) > 45*time.Second {
			c.RejectIncomingCall()
			c.SetStatus(fmt.Sprintf("📞 Missed call from <%s>", callerNick))
			break
		}
		if c.GetIncomingCall() == nil {
			break
		}

		select {
		case ev := <-keyChan:
			if ev.Type == KeyEnter || (ev.Type == KeyRune && (ev.Rune == 'y' || ev.Rune == 'Y' || ev.Rune == 'c' || ev.Rune == 'C')) {
				PrintAt(by+5, bx+4, PadRight("  ⏳ Accepting call... Connecting audio...  ", bw-8), BgYellow+Black+Bold)
				c.SetStatus(fmt.Sprintf("⏳ Accepting call from <%s>...", callerNick))
				c.AcceptIncomingCall()
				return
			} else if ev.Type == KeyEsc || (ev.Type == KeyRune && (ev.Rune == 'n' || ev.Rune == 'N' || ev.Rune == 'h' || ev.Rune == 'H')) {
				PrintAt(by+5, bx+4, PadRight("  ❌ Declining call...  ", bw-8), BgRed+BrightWhite+Bold)
				c.RejectIncomingCall()
				return
			}
		default:
			time.Sleep(50 * time.Millisecond)
		}
	}
}

func AreaListDialog(c *client.NostrClient, keyChan <-chan KeyEvent) {
	w, h := GetTermSize()
	bw, bh := min(72, w-4), min(18, h-4)
	bx, by := (w-bw)/2, (h-bh)/2

	rawAreas, currentArea, netKey := c.GetAreasSnapshot()

	type areaRow struct {
		name     string
		lineText string
	}

	rows := make([]areaRow, 0, len(rawAreas))
	selIdx := 0
	for _, a := range rawAreas {
		if a == nil {
			continue
		}
		if strings.EqualFold(a.Name, currentArea) {
			selIdx = len(rows)
		}
		dispName := a.Name
		if a.Name != "NETMAIL" && a.Name != "" {
			dispName = models.FormatDisplayArea(a.Name, netKey)
		}
		prefix := " "
		if strings.EqualFold(a.Name, currentArea) {
			prefix = "▶"
		}
		line := fmt.Sprintf("%s%-24s │ %s", prefix, dispName, a.Description)
		rows = append(rows, areaRow{
			name:     a.Name,
			lineText: line,
		})
	}

	scrollOffset := 0
	maxVisible := bh - 4
	if maxVisible < 1 {
		maxVisible = 1
	}

	needsRedraw := true
	title := T("arealist_dialog_title", netKey, len(rows))
	hint := T("arealist_dialog_hint")

	for {
		if needsRedraw {
			if selIdx < scrollOffset {
				scrollOffset = selIdx
			}
			if selIdx >= scrollOffset+maxVisible {
				scrollOffset = selIdx - maxVisible + 1
			}
			if scrollOffset > len(rows)-maxVisible && len(rows) >= maxVisible {
				scrollOffset = len(rows) - maxVisible
			}
			if scrollOffset < 0 {
				scrollOffset = 0
			}

			mb := NewModalBuffer()
			mb.FillRect(by, bx, by+bh-1, bx+bw-1, StyleDialogBox)
			mb.DrawBox(by, bx, by+bh-1, bx+bw-1, title, StyleDialogHeader)

			for row := 0; row < maxVisible; row++ {
				idx := scrollOffset + row
				y := by + 2 + row
				if idx < len(rows) {
					r := rows[idx]
					style := StyleDialogBox
					if idx == selIdx {
						style = BgCyan + Black + Bold
					}
					mb.PrintAt(y, bx+2, PadRight(TruncateStr(r.lineText, bw-4), bw-4), style)
				} else {
					mb.PrintAt(y, bx+2, strings.Repeat(" ", bw-4), StyleDialogBox)
				}
			}

			mb.PrintAt(by+bh-2, bx+2, TruncateStr(hint, bw-4), StyleDialogHeader)
			mb.Flush()
			needsRedraw = false
		}

		ev := <-keyChan

		if ev.Type == KeyEsc {
			break
		}

	drainAreaKeys:
		for {
			if ev.Type == KeyDown || (ev.Type == KeyRune && (ev.Rune == 'j' || ev.Rune == 'J')) {
				if selIdx < len(rows)-1 {
					selIdx++
					needsRedraw = true
				}
			} else if ev.Type == KeyUp || (ev.Type == KeyRune && (ev.Rune == 'k' || ev.Rune == 'K')) {
				if selIdx > 0 {
					selIdx--
					needsRedraw = true
				}
			} else if ev.Type == KeyPageDown {
				selIdx = min(len(rows)-1, selIdx+maxVisible)
				needsRedraw = true
			} else if ev.Type == KeyPageUp {
				selIdx = max(0, selIdx-maxVisible)
				needsRedraw = true
			} else if ev.Type == KeyHome {
				selIdx = 0
				needsRedraw = true
			} else if ev.Type == KeyEnd {
				selIdx = max(0, len(rows)-1)
				needsRedraw = true
			} else if ev.Type == KeyEnter {
				if selIdx >= 0 && selIdx < len(rows) {
					c.SwitchArea(rows[selIdx].name)
					return
				}
			} else if ev.Type == KeyRune && (ev.Rune == 'n' || ev.Rune == 'N') {
				prompt := "Conference name (e.g. DEV, OPS):"
				if netKey == models.BBS_NETWORK_TAG {
					prompt = "Conference name (e.g. EN.GO.DEV):"
				}
				newArea := InputBox(keyChan, "New Echo Area", prompt, "")
				newArea = strings.ToUpper(strings.TrimSpace(newArea))
				newArea = c.GetDisplayArea(newArea)
				if newArea != "" {
					_, _ = c.CreateEchoArea(newArea, "")
					c.SwitchArea(newArea)
					return
				}
				needsRedraw = true
				break drainAreaKeys
			}

			select {
			case nextEv := <-keyChan:
				if nextEv.Type == KeyEsc {
					return
				}
				ev = nextEv
			default:
				break drainAreaKeys
			}
		}
	}
}

func SwitchNetworkDialog(c *client.NostrClient, keyChan <-chan KeyEvent) {
	w, h := GetTermSize()
	bw, bh := min(76, w-4), min(18, h-4)
	bx, by := (w-bw)/2, (h-bh)/2

	selIdx := 0
	scrollOffset := 0
	maxListLines := bh - 9
	if maxListLines < 1 {
		maxListLines = 1
	}

	savedNets := c.Storage.GetSavedNetworkList()
	needsRedraw := true

	for {
		if c.GetIncomingCall() != nil {
			IncomingCallDialog(c, keyChan)
			ClearScreen()
			needsRedraw = true
		}

		if selIdx >= len(savedNets) {
			selIdx = len(savedNets) - 1
		}
		if selIdx < 0 {
			selIdx = 0
		}

		if needsRedraw {
			if selIdx < scrollOffset {
				scrollOffset = selIdx
			}
			if selIdx >= scrollOffset+maxListLines {
				scrollOffset = selIdx - maxListLines + 1
			}
			if scrollOffset > len(savedNets)-maxListLines && len(savedNets) >= maxListLines {
				scrollOffset = len(savedNets) - maxListLines
			}
			if scrollOffset < 0 {
				scrollOffset = 0
			}

			mb := NewModalBuffer()
			mb.FillRect(by, bx, by+bh-1, bx+bw-1, StyleDialogBox)
			title := T("switch_network_title")
			mb.DrawBox(by, bx, by+bh-1, bx+bw-1, title, StyleDialogHeader)

			curNetLabel := "🌐 Nostr BBS Global"
			if c.NetworkKey != models.BBS_NETWORK_TAG && c.NetworkKey != "" {
				curNetLabel = fmt.Sprintf("🔒 %s (%s)", c.Storage.GetNetworkDisplayName(c.NetworkKey), c.NetworkKey)
			}
			mb.PrintAt(by+2, bx+3, fmt.Sprintf("Current network: %s", curNetLabel), StyleDialogBox+Bold)
			mb.PrintAt(by+3, bx+3, "💡 A secret network isolates all messages and channels.", BrightCyan+Bold)

			mb.PrintAt(by+5, bx+3, "Your saved networks:", StyleDialogBox+Bold)

			for row := 0; row < maxListLines; row++ {
				i := scrollOffset + row
				y := by + 6 + row
				if i < len(savedNets) {
					sn := savedNets[i]
					icon := "🔒"
					keyShort := sn.Key
					if sn.Key == models.BBS_NETWORK_TAG {
						icon = "🌐"
						keyShort = "bbs"
					} else if len(keyShort) > 16 {
						keyShort = keyShort[:8] + "..." + keyShort[len(keyShort)-4:]
					}
					line := fmt.Sprintf("  %s %-18s  (%s)", icon, sn.Name, keyShort)
					if strings.EqualFold(sn.Key, c.NetworkKey) {
						line = "▶ " + line[2:]
					}
					style := StyleDialogBox
					if i == selIdx {
						style = BgCyan + Black + Bold
					}
					mb.PrintAt(y, bx+3, PadRight(TruncateStr(line, bw-6), bw-6), style)
				} else {
					mb.PrintAt(y, bx+3, strings.Repeat(" ", bw-6), StyleDialogBox)
				}
			}

			hint := " [↑/↓]Select  [Enter]Switch  [N]New network  [X]Forget  [D]Default  [Esc]Back "
			mb.PrintAt(by+bh-2, bx+2, TruncateStr(hint, bw-4), StyleDialogHeader)
			mb.Flush()
			needsRedraw = false
		}

		ev := <-keyChan

		if ev.Type == KeyEsc {
			break
		}

	drainNetKeys:
		for {
			if ev.Type == KeyDown || (ev.Type == KeyRune && (ev.Rune == 'j' || ev.Rune == 'J')) {
				if selIdx < len(savedNets)-1 {
					selIdx++
					needsRedraw = true
				}
			} else if ev.Type == KeyUp || (ev.Type == KeyRune && (ev.Rune == 'k' || ev.Rune == 'K')) {
				if selIdx > 0 {
					selIdx--
					needsRedraw = true
				}
			} else if ev.Type == KeyPageDown {
				selIdx = min(len(savedNets)-1, selIdx+maxListLines)
				needsRedraw = true
			} else if ev.Type == KeyPageUp {
				selIdx = max(0, selIdx-maxListLines)
				needsRedraw = true
			} else if ev.Type == KeyHome {
				selIdx = 0
				needsRedraw = true
			} else if ev.Type == KeyEnd {
				selIdx = max(0, len(savedNets)-1)
				needsRedraw = true
			} else if ev.Type == KeyEnter {
				if selIdx >= 0 && selIdx < len(savedNets) {
					_ = c.SwitchNetwork(savedNets[selIdx].Key)
					return
				}
			} else if ev.Type == KeyRune && (ev.Rune == 'n' || ev.Rune == 'N') {
				name := InputBox(keyChan, "New Secret Network (1/2)", "Enter network name (e.g. Team Alpha):", "")
				name = TruncateStr(strings.TrimSpace(name), 32)
				if name == "" {
					needsRedraw = true
					break drainNetKeys
				}
				defaultKey := models.GenerateRandomNetworkKey()
				key := InputBox(keyChan, "New Secret Network (2/2)", "Secret key (leave random 64-char or enter your own):", defaultKey)
				key = models.SanitizeNetworkKey(key)
				if key != "" {
					creatorPK := ""
					if len(c.PubKeyBytes) == 32 && core.GetNetworkCreatorPK(key) == "" {
						creatorPK = fmt.Sprintf("%x", c.PubKeyBytes)
					}
					core.SaveNetworkGlobalWithCreator(name, key, creatorPK)
					c.Storage.AddSavedNetworkWithCreator(name, key, creatorPK)
					_ = c.SwitchNetwork(key)
					if c.CanCreateArea() {
						_, _ = c.EnsureNetworkGeneralArea(name)
					}
					return
				}
				needsRedraw = true
				break drainNetKeys
			} else if ev.Type == KeyRune && (ev.Rune == 'x' || ev.Rune == 'X') {
				if selIdx >= 0 && selIdx < len(savedNets) {
					targetNet := savedNets[selIdx]
					if targetNet.Key != models.BBS_NETWORK_TAG {
						if ConfirmBox(keyChan, "Forget Network", fmt.Sprintf("Remove network '%s' from list?", targetNet.Name)) {
							c.Storage.RemoveSavedNetwork(targetNet.Key)
							savedNets = c.Storage.GetSavedNetworkList()
							needsRedraw = true
							break drainNetKeys
						}
					}
				}
				needsRedraw = true
				break drainNetKeys
			} else if ev.Type == KeyRune && (ev.Rune == 'd' || ev.Rune == 'D') {
				_ = c.SwitchNetwork(models.BBS_NETWORK_TAG)
				return
			}

			select {
			case nextEv := <-keyChan:
				if nextEv.Type == KeyEsc {
					return
				}
				ev = nextEv
			default:
				break drainNetKeys
			}
		}
	}
}

func SwitchProfileDialog(c *client.NostrClient, keyChan <-chan KeyEvent) {
	w, h := GetTermSize()
	bw, bh := min(76, w-4), min(18, h-4)
	bx, by := (w-bw)/2, (h-bh)/2

	accounts, _ := core.ListLocalAccounts()
	selIdx := 0
	scrollOffset := 0
	maxRows := bh - 8
	if maxRows < 1 {
		maxRows = 1
	}

	needsRedraw := true

	for {
		if c.GetIncomingCall() != nil {
			IncomingCallDialog(c, keyChan)
			ClearScreen()
			needsRedraw = true
		}

		totalRows := len(accounts) + 1
		if selIdx >= totalRows {
			selIdx = totalRows - 1
		}
		if selIdx < 0 {
			selIdx = 0
		}

		if needsRedraw {
			if selIdx < scrollOffset {
				scrollOffset = selIdx
			}
			if selIdx >= scrollOffset+maxRows {
				scrollOffset = selIdx - maxRows + 1
			}
			if scrollOffset > totalRows-maxRows && totalRows >= maxRows {
				scrollOffset = totalRows - maxRows
			}
			if scrollOffset < 0 {
				scrollOffset = 0
			}

			mb := NewModalBuffer()
			mb.FillRect(by, bx, by+bh-1, bx+bw-1, StyleDialogBox)
			mb.DrawBox(by, bx, by+bh-1, bx+bw-1, T("switch_profile_title"), StyleDialogHeader)

			mb.PrintAt(by+2, bx+3, fmt.Sprintf("Current profile: <%s> (%s)", c.Nickname, c.Storage.ProfileName), StyleDialogBox+Bold)
			mb.PrintAt(by+3, bx+3, "Select a profile to switch or create a new one:", StyleDialogBox)

			rowY := by + 5
			for row := 0; row < maxRows; row++ {
				i := scrollOffset + row
				y := rowY + row
				if i < len(accounts) {
					acc := accounts[i]
					icon := "👤"
					line := fmt.Sprintf("  %s %-16s  [%s]", icon, acc.Nickname, acc.NetworkName)
					if strings.EqualFold(acc.ProfileName, c.Storage.ProfileName) {
						line = "▶ " + line[2:]
					}
					style := StyleDialogBox
					if i == selIdx {
						style = BgCyan + Black + Bold
					}
					mb.PrintAt(y, bx+3, PadRight(TruncateStr(line, bw-6), bw-6), style)
				} else if i == len(accounts) {
					createLine := "  ✨ [+ Create new account]"
					if selIdx == i {
						createLine = "▶ " + createLine[2:]
					}
					createStyle := BrightGreen + Bold
					if selIdx == i {
						createStyle = BgGreen + Black + Bold
					}
					mb.PrintAt(y, bx+3, PadRight(TruncateStr(createLine, bw-6), bw-6), createStyle)
				} else {
					mb.PrintAt(y, bx+3, strings.Repeat(" ", bw-6), StyleDialogBox)
				}
			}

			hint := " [↑/↓]Select  [Enter]Switch  [N]New  [Esc]Back "
			mb.PrintAt(by+bh-2, bx+2, TruncateStr(hint, bw-4), StyleDialogHeader)
			mb.Flush()
			needsRedraw = false
		}

		ev := <-keyChan
		if ev.Type == KeyEsc {
			break
		}

	drainProfileKeys:
		for {
			if ev.Type == KeyDown || (ev.Type == KeyRune && (ev.Rune == 'j' || ev.Rune == 'J')) {
				if selIdx < totalRows-1 {
					selIdx++
					needsRedraw = true
				}
			} else if ev.Type == KeyUp || (ev.Type == KeyRune && (ev.Rune == 'k' || ev.Rune == 'K')) {
				if selIdx > 0 {
					selIdx--
					needsRedraw = true
				}
			} else if ev.Type == KeyPageDown {
				selIdx = min(totalRows-1, selIdx+maxRows)
				needsRedraw = true
			} else if ev.Type == KeyPageUp {
				selIdx = max(0, selIdx-maxRows)
				needsRedraw = true
			} else if ev.Type == KeyHome {
				selIdx = 0
				needsRedraw = true
			} else if ev.Type == KeyEnd {
				selIdx = max(0, totalRows-1)
				needsRedraw = true
			} else if ev.Type == KeyEnter {
				if selIdx == len(accounts) {
					newNick := InputBox(keyChan, "Create Account", "Desired nickname:", "")
					if strings.TrimSpace(newNick) != "" {
						profName, err := core.CreateLocalProfileStorage(strings.ToLower(strings.ReplaceAll(strings.TrimSpace(newNick), " ", "_")), c.NetworkKey)
						if err == nil {
							_ = c.SwitchProfile(profName, c.NetworkKey)
							return
						}
					}
					accounts, _ = core.ListLocalAccounts()
					needsRedraw = true
					break drainProfileKeys
				} else if selIdx >= 0 && selIdx < len(accounts) {
					_ = c.SwitchProfile(accounts[selIdx].ProfileName, accounts[selIdx].NetworkKey)
					return
				}
			} else if ev.Type == KeyRune && (ev.Rune == 'n' || ev.Rune == 'N') {
				newNick := InputBox(keyChan, "Create Account", "Desired nickname:", "")
				if strings.TrimSpace(newNick) != "" {
					profName, err := core.CreateLocalProfileStorage(strings.ToLower(strings.ReplaceAll(strings.TrimSpace(newNick), " ", "_")), c.NetworkKey)
					if err == nil {
						_ = c.SwitchProfile(profName, c.NetworkKey)
						return
					}
				}
				accounts, _ = core.ListLocalAccounts()
				needsRedraw = true
				break drainProfileKeys
			}

			select {
			case nextEv := <-keyChan:
				if nextEv.Type == KeyEsc {
					return
				}
				ev = nextEv
			default:
				break drainProfileKeys
			}
		}
	}
}

func HelpDialog(keyChan <-chan KeyEvent) {
	w, h := GetTermSize()
	bw, bh := min(72, w-4), min(22, h-2)
	bx, by := (w-bw)/2, (h-bh)/2

	helpLines := []string{
		"[↑/↓] / [j/k]  - Navigate message list",
		"[←/→]          - Collapse / Expand thread",
		"[Enter]/[Space] - Expand thread / Open message",
		"[< / >]         - Previous / Next echo conference",
		"[A]             - All echo conferences (AreaList)",
		"[G]             - Topic group chat (multi-line, photos)",
		"[^G]/[Shift+G] - 🔒 Secret Groups (Zero-Knowledge, voice)",
		"[D]             - Direct P2P E2E chat (multi-line, photos)",
		"[R]             - Full VOQ reply editor (quoting)",
		"[P]             - Full VOQ direct mail editor (Netmail)",
		"[N]             - Post a new message to conference",
		"[T]             - File transfer manager 📥 Inbox / 📤 Outbox ([Del/D] Delete)",
		"[S] / [F9]      - 📖 Network Directory / Download file",
		"[^F] / [F2]     - Attach file or image in editor/chat",
		"[^S] / [F5]     - Send message in editor or chat",
		"[Del]           - Delete thread or own message (NIP-09)",
		"[Y]             - Copy author public key (npub / hex) 📋",
		"[B]             - Address book & contacts",
		"[U]             - 🚀 Software Update",
		"[C]             - Encrypted voice call 📞",
		"[O]             - Audio devices (speaker & mic)",
		"[H]             - Hang up / End call",
		"[K] / [^K]      - Block author (Kill-list) / Moderator ban",
		"[F6] / [^W]     - NIP-59 Gift Wrap 🛡️ (hide sender from relays)",
		"[F7] / [^E]     - Ephemeral P2P messages ⚡ (no relay storage)",
		"[F8] / [^B]     - Disappearing messages 🔥 (Burn on read)",
		"[X]             - Stealth privacy mode (hide DMs)",
		"[[ / ]]         - Scroll reader text",
		"[Q] / [^C]      - Quit application",
	}

	FillRect(by, bx, by+bh-1, bx+bw-1, StyleDialogBox)
	DrawBox(by, bx, by+bh-1, bx+bw-1, T("help_dialog_title"), StyleDialogHeader)

	for i, line := range helpLines {
		if i >= bh-4 {
			break
		}
		PrintAt(by+2+i, bx+3, TruncateStr(line, bw-6), StyleDialogBox)
	}

	PrintAt(by+bh-2, bx+3, "[Press any key or Esc to close]", StyleDialogHeader)

	for {
		ev := <-keyChan
		if ev.Type == KeyEsc || ev.Type == KeyEnter || ev.Type == KeyRune {
			break
		}
	}
}

func IncomingFileOfferDialog(c *client.NostrClient, keyChan <-chan KeyEvent) {
	offer := c.GetIncomingFileOffer()
	if offer == nil {
		return
	}

	w, h := GetTermSize()
	bw, bh := min(70, w-4), 11
	bx, by := (w-bw)/2, (h-bh)/2

	modeStr := "🌐 Relay E2E (IP hidden)"
	if offer.Mode == "tor" {
		modeStr = "🧅 Anonymous Tor Onion"
	}

	FillRect(by, bx, by+bh-1, bx+bw-1, BgCyan+Black)
	DrawBox(by, bx, by+bh-1, bx+bw-1, T("incoming_file_title"), BgCyan+Black+Bold)

	PrintAt(by+2, bx+3, fmt.Sprintf(T("file_sender_lbl"), offer.SenderNick), BgCyan+Black+Bold)
	PrintAt(by+3, bx+3, fmt.Sprintf(T("file_name_lbl"), TruncateStr(offer.FileName, bw-20)), BgCyan+Black)
	PrintAt(by+4, bx+3, fmt.Sprintf(T("file_size_lbl"), client.FormatFileSize(offer.FileSize)), BgCyan+Black)
	PrintAt(by+5, bx+3, fmt.Sprintf(T("file_folder_lbl"), c.Nickname), BgCyan+Black)
	PrintAt(by+6, bx+3, fmt.Sprintf(T("file_conn_lbl"), modeStr), BgCyan+Black)

	PrintAt(by+bh-2, bx+3, T("file_offer_prompt"), BgCyan+BrightWhite+Bold)

	for {
		var ev KeyEvent
		select {
		case ev = <-keyChan:
		case <-time.After(100 * time.Millisecond):
			continue
		}

		if ev.Type == KeyEsc || (ev.Type == KeyRune && (ev.Rune == 'n' || ev.Rune == 'N')) {
			c.RejectFileOffer()
			c.SetStatus("Incoming file declined")
			break
		}

		if ev.Type == KeyEnter || (ev.Type == KeyRune && (ev.Rune == 'y' || ev.Rune == 'Y')) {
			if err := c.AcceptFileOffer(); err != nil {
				c.SetStatus(fmt.Sprintf("File receive error: %v", err))
				break
			}
			FileTransferProgressDialog(c, keyChan)
			break
		}
	}
}

func FileTransferProgressDialog(c *client.NostrClient, keyChan <-chan KeyEvent) {
	w, h := GetTermSize()
	bw, bh := min(70, w-4), 10
	bx, by := (w-bw)/2, (h-bh)/2

	for {
		prog := c.GetActiveFileProgress()
		if prog == nil {
			break
		}

		FillRect(by, bx, by+bh-1, bx+bw-1, StyleDialogBox)
		title := T("file_transfer_title_relay")
		if prog.IsSender {
			title = T("file_sending_title_relay")
		} else {
			title = T("file_downloading_title_relay")
		}
		DrawBox(by, bx, by+bh-1, bx+bw-1, title, StyleDialogHeader)

		PrintAt(by+2, bx+3, fmt.Sprintf(T("file_lbl"), TruncateStr(prog.FileName, bw-18)), StyleDialogBox)
		PrintAt(by+3, bx+3, fmt.Sprintf(T("file_transferred_lbl"), client.FormatFileSize(prog.BytesDone), client.FormatFileSize(prog.FileSize)), StyleDialogBox)
		PrintAt(by+4, bx+3, fmt.Sprintf(T("file_speed_lbl"), client.FormatFileSize(prog.SpeedBytesSec)), StyleDialogBox)

		// Draw progress bar
		barWidth := bw - 16
		filled := 0
		if barWidth > 0 {
			filled = (prog.Percent * barWidth) / 100
		}
		if filled > barWidth {
			filled = barWidth
		}
		barStr := fmt.Sprintf("[%s%s] %d%%", strings.Repeat("█", filled), strings.Repeat("░", barWidth-filled), prog.Percent)
		PrintAt(by+6, bx+3, barStr, BgBlue+BrightWhite+Bold)

		if prog.IsComplete {
			PrintAt(by+bh-2, bx+3, "✅ COMPLETED! [Enter / Esc - Close]", BgGreen+Black+Bold)
		} else if prog.IsError {
			PrintAt(by+bh-2, bx+3, fmt.Sprintf("❌ ERROR: %s [Esc]", TruncateStr(prog.ErrorMsg, bw-15)), BgRed+BrightWhite+Bold)
		} else {
			PrintAt(by+bh-2, bx+3, "[Esc] Cancel transfer", StyleDialogHeader)
		}

		select {
		case ev := <-keyChan:
			if ev.Type == KeyEsc {
				if c.ActiveFileTransfer != nil {
					c.ActiveFileTransfer.Cancel()
				}
				return
			}
			if (prog.IsComplete || prog.IsError) && (ev.Type == KeyEnter || ev.Type == KeyRune) {
				if prog.IsComplete && prog.SavedPath != "" {
					OpenFileInSystemExplorer(prog.SavedPath)
				}
				return
			}
		case <-time.After(100 * time.Millisecond):
		}
	}
}

func IncomingDMPopupDialog(c *client.NostrClient, keyChan <-chan KeyEvent, dmNotif *models.IncomingDMNotification) bool {
	if dmNotif == nil {
		return false
	}

	w, h := GetTermSize()
	bw, bh := min(74, w-4), 11
	bx, by := (w-bw)/2, (h-bh)/2

	peerNick := dmNotif.FromNick
	peerPK := dmNotif.FromPK
	if peerPK == "" && peerNick != "" {
		peerPK = c.ResolveTargetPubkey(peerNick)
	}
	if peerNick == "" && peerPK != "" {
		peerNick = c.ResolveNick(peerPK)
	}
	if peerNick == "" {
		peerNick = "Anonymous"
	}

	msgSubj := dmNotif.Subject
	if msgSubj == "" {
		msgSubj = "Direct Messages (E2E)"
	}
	msgText := dmNotif.Snippet
	if msgText == "" {
		msgText = dmNotif.Body
	}
	if msgText == "" {
		msgText = "New direct message"
	}

	FillRect(by, bx, by+bh-1, bx+bw-1, BgBlue+BrightWhite)
	DrawBox(by, bx, by+bh-1, bx+bw-1, T("incoming_dm_title"), BgBlue+BrightYellow+Bold)

	PrintAt(by+2, bx+3, fmt.Sprintf("👤 From:       <%s>", peerNick), BgBlue+BrightWhite+Bold)
	PrintAt(by+3, bx+3, fmt.Sprintf("🏷️ Subject:    %s", TruncateStr(msgSubj, bw-18)), BgBlue+BrightWhite)
	PrintAt(by+4, bx+3, fmt.Sprintf("💬 Message:    %s", TruncateStr(msgText, bw-18)), BgBlue+BrightCyan)
	PrintAt(by+5, bx+3, fmt.Sprintf("🕒 Time:       %s  •  🔒 E2E Encrypted", dmNotif.DateStr), BgBlue+BrightWhite+Dim)

	PrintAt(by+bh-3, bx+3, strings.Repeat("─", bw-6), StyleFrameCyan)
	PrintAt(by+bh-2, bx+3, "[Enter/C] 💬 Chat   [R] ✉️ Read   [A] ✍️ Reply   [Esc] ✕ Close", BgBlue+BrightWhite+Bold)

	for {
		var ev KeyEvent
		select {
		case ev = <-keyChan:
		case <-time.After(100 * time.Millisecond):
			continue
		}

		if ev.Type == KeyEsc || (ev.Type == KeyRune && (ev.Rune == 'n' || ev.Rune == 'N' || ev.Rune == 'q' || ev.Rune == 'Q')) {
			ClearScreen()
			return false
		}

		// Open in P2P Live Chat
		if ev.Type == KeyEnter || (ev.Type == KeyRune && (ev.Rune == 'c' || ev.Rune == 'C' || ev.Rune == 'y' || ev.Rune == 'Y')) {
			ClearScreen()
			P2PChatModalDialog(c, keyChan, peerNick, peerPK)
			ClearScreen()
			return true
		}

		// Open in Full Message Reader
		if ev.Type == KeyRune && (ev.Rune == 'r' || ev.Rune == 'R' || ev.Rune == 'm' || ev.Rune == 'M') {
			ClearScreen()
			msgObj := &models.Message{
				ID:       dmNotif.ID,
				Type:     "🔒 NETMAIL (E2E)",
				From:     peerNick,
				FromPK:   peerPK,
				To:       c.Nickname,
				Subj:     dmNotif.Subject,
				Body:     dmNotif.Body,
				DateStr:  dmNotif.DateStr,
				TS:       dmNotif.TS,
				IsE2E:    true,
				PeerPK:   peerPK,
				PeerNick: peerNick,
			}
			ViewMessageModalDialog(c, keyChan, msgObj)
			ClearScreen()
			return true
		}

		// Direct VOQ Editor Reply (A / P)
		if ev.Type == KeyRune && (ev.Rune == 'a' || ev.Rune == 'A' || ev.Rune == 'p' || ev.Rune == 'P') {
			ClearScreen()
			msgObj := &models.Message{
				ID:       dmNotif.ID,
				Type:     "🔒 NETMAIL (E2E)",
				From:     peerNick,
				FromPK:   peerPK,
				To:       c.Nickname,
				Subj:     dmNotif.Subject,
				Body:     dmNotif.Body,
				DateStr:  dmNotif.DateStr,
				TS:       dmNotif.TS,
				IsE2E:    true,
				PeerPK:   peerPK,
				PeerNick: peerNick,
			}
			ComposeDialog(c, keyChan, msgObj, true)
			ClearScreen()
			return true
		}
	}
}

func IncomingChatPopupDialog(c *client.NostrClient, keyChan <-chan KeyEvent, chatPeer map[string]string) bool {
	if chatPeer == nil {
		return false
	}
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
	return IncomingDMPopupDialog(c, keyChan, dmNotif)
}

func FileTransfersDialog(c *client.NostrClient, keyChan <-chan KeyEvent) {
	w, h := GetTermSize()
	bw, bh := min(98, w-2), min(24, h-2)
	bx, by := (w-bw)/2, (h-bh)/2

	activeTab := 1 // 1: Inbox, 2: Outbox
	selectedIdx := 0

	for {
		FillRect(by, bx, by+bh-1, bx+bw-1, StyleDialogBox)
		title := T("file_manager_title")
		DrawBox(by, bx, by+bh-1, bx+bw-1, title, StyleDialogHeader)

		inboxList := c.GetTransfers(core.FileTransferDirIncoming)
		outboxList := c.GetTransfers(core.FileTransferDirOutgoing)
		inboxPending := c.GetInboxPendingCount()

		// Tabs header
		inboxTabTitle := fmt.Sprintf(" [1] 📥 Inbox (%d) ", len(inboxList))
		if inboxPending > 0 {
			inboxTabTitle = fmt.Sprintf(" [1] 📥 Inbox (NEW: %d!) ", inboxPending)
		}
		outboxTabTitle := fmt.Sprintf(" [2] 📤 Outbox (%d) ", len(outboxList))

		tab1Style := StyleQuote
		tab2Style := StyleQuote
		if activeTab == 1 {
			if inboxPending > 0 {
				tab1Style = BgYellow + Black + Bold
			} else {
				tab1Style = BgCyan + Black + Bold
			}
		} else {
			tab2Style = BgCyan + Black + Bold
		}

		PrintAt(by+2, bx+3, inboxTabTitle, tab1Style)
		PrintAt(by+2, bx+5+len(inboxTabTitle), outboxTabTitle, tab2Style)
		PrintAt(by+3, bx+2, strings.Repeat("─", bw-4), StyleFrameCyan)

		var curList []*core.FileTransferItem
		if activeTab == 1 {
			curList = inboxList
		} else {
			curList = outboxList
		}

		listH := bh - 8
		if selectedIdx >= len(curList) {
			selectedIdx = max(0, len(curList)-1)
		}
		if selectedIdx < 0 {
			selectedIdx = 0
		}

		startIdx := max(0, selectedIdx-listH+1)
		if selectedIdx < startIdx {
			startIdx = selectedIdx
		}

		for i := 0; i < listH; i++ {
			y := by + 4 + i
			idx := startIdx + i
			if idx < len(curList) {
				it := curList[idx]
				isSel := (idx == selectedIdx)
				ptr := "  "
				if isSel {
					ptr = "► "
				}

				statusBadge := ""
				switch it.Status {
				case core.FileTransferStatusPending:
					statusBadge = T("p2p_badge_pending")
				case core.FileTransferStatusTransferring:
					statusBadge = fmt.Sprintf("[⚡ %d%% %s/s]", it.Percent, client.FormatFileSize(it.Speed))
				case core.FileTransferStatusCompleted:
					statusBadge = T("p2p_badge_done")
				case core.FileTransferStatusError:
					statusBadge = T("p2p_badge_error")
				case core.FileTransferStatusCancelled:
					statusBadge = T("p2p_badge_cancelled")
				default:
					statusBadge = fmt.Sprintf("[%s]", it.Status)
				}

				timeStr := models.FormatTimestamp(it.CreatedAt)
				peerStr := it.PeerNick
				if peerStr == "" {
					peerStr = TruncateStr(it.PeerPK, 8)
				}

				rowStr := fmt.Sprintf("%s%-14s %-24s %-9s │ %-10s │ %s",
					ptr,
					statusBadge,
					TruncateStr(it.FileName, 24),
					client.FormatFileSize(it.FileSize),
					TruncateStr(peerStr, 10),
					timeStr,
				)

				style := StyleDialogBox
				if isSel {
					style = BgCyan + Black + Bold
				} else if it.Status == core.FileTransferStatusPending {
					style = BrightYellow + Bold
				} else if it.Status == core.FileTransferStatusCompleted {
					style = BrightGreen
				} else if it.Status == core.FileTransferStatusError {
					style = BrightRed
				}
				PrintAt(y, bx+2, PadRight(TruncateStr(rowStr, bw-4), bw-4), style)
			} else if len(curList) == 0 && i == 1 {
				emptyMsg := T("p2p_no_inbox")
				if activeTab == 2 {
					emptyMsg = T("p2p_no_outbox")
				}
				PrintAt(y, bx+4, emptyMsg, StyleDialogBox+Dim)
			} else {
				PrintAt(y, bx+2, strings.Repeat(" ", bw-4), StyleDialogBox)
			}
		}

		// Info row for currently selected item
		infoRow := ""
		infoStyle := StyleDialogHeader
		if selectedIdx >= 0 && selectedIdx < len(curList) {
			it := curList[selectedIdx]
			switch it.Status {
			case core.FileTransferStatusPending:
				if it.Direction == core.FileTransferDirOutgoing {
					infoRow = T("p2p_queued_info", it.FileName, client.FormatFileSize(it.FileSize))
				} else {
					infoRow = T("p2p_ready_info", it.FileName, client.FormatFileSize(it.FileSize))
				}
				infoStyle = BrightYellow + Bold
			case core.FileTransferStatusTransferring:
				infoRow = T("p2p_transfer_info", it.Percent, client.FormatFileSize(it.BytesDone), client.FormatFileSize(it.FileSize), client.FormatFileSize(it.Speed))
				infoStyle = BrightCyan + Bold
			case core.FileTransferStatusCompleted:
				targetPath := it.SavedPath
				if targetPath == "" {
					targetPath = it.FilePath
				}
				infoRow = T("p2p_saved_info", targetPath)
				infoStyle = BrightGreen + Bold
			case core.FileTransferStatusError:
				infoRow = T("p2p_error_info", it.ErrorMsg)
				infoStyle = BrightRed + Bold
			case core.FileTransferStatusCancelled:
				infoRow = T("p2p_cancelled_info")
				infoStyle = StyleDialogBox + Dim
			}
		}

		if infoRow != "" {
			PrintAt(by+bh-4, bx+3, PadRight(TruncateStr(infoRow, bw-6), bw-6), infoStyle)
		} else {
			PrintAt(by+bh-4, bx+2, strings.Repeat(" ", bw-4), StyleDialogBox)
		}

		PrintAt(by+bh-3, bx+2, strings.Repeat("─", bw-4), StyleFrameCyan)
		helpLine := T("p2p_help_line")
		PrintAt(by+bh-2, bx+3, PadRight(TruncateStr(helpLine, bw-6), bw-6), StyleDialogHeader)

		select {
		case ev := <-keyChan:
			switch ev.Type {
			case KeyEsc:
				return
			case KeyTab:
				if activeTab == 1 {
					activeTab = 2
				} else {
					activeTab = 1
				}
				selectedIdx = 0
			case KeyUp:
				if selectedIdx > 0 {
					selectedIdx--
				}
			case KeyDown:
				if selectedIdx < len(curList)-1 {
					selectedIdx++
				}
			case KeyDelete:
				if selectedIdx >= 0 && selectedIdx < len(curList) {
					it := curList[selectedIdx]
					_ = c.DeleteTransfer(it.ID)
					if selectedIdx >= len(curList)-1 && selectedIdx > 0 {
						selectedIdx--
					}
				}
			case KeyEnter:
				if selectedIdx >= 0 && selectedIdx < len(curList) {
					it := curList[selectedIdx]
					if it.Status == core.FileTransferStatusPending {
						if it.Direction == core.FileTransferDirOutgoing {
							_ = c.RetryTransfer(it.ID)
						} else {
							_ = c.AcceptTransfer(it.ID)
						}
					} else if it.Status == core.FileTransferStatusCompleted {
						p := it.SavedPath
						if p == "" {
							p = it.FilePath
						}
						if p != "" {
							OpenFileInSystemExplorer(p)
						}
					} else if it.Status == core.FileTransferStatusError {
						if it.Direction == core.FileTransferDirOutgoing {
							_ = c.RetryTransfer(it.ID)
						} else {
							it.Status = core.FileTransferStatusPending
							_ = c.AcceptTransfer(it.ID)
						}
					}
				}
			case KeyRune:
				switch ev.Rune {
				case '1':
					activeTab = 1
					selectedIdx = 0
				case '2':
					activeTab = 2
					selectedIdx = 0
				case 'r', 'R': // Retry transfer
					if selectedIdx >= 0 && selectedIdx < len(curList) {
						it := curList[selectedIdx]
						if it.Direction == core.FileTransferDirOutgoing || it.Status == core.FileTransferStatusError {
							_ = c.RetryTransfer(it.ID)
						} else if it.Status == core.FileTransferStatusPending {
							_ = c.AcceptTransfer(it.ID)
						}
					}
				case 's', 'S', 'n', 'N': // Send file
					selectedPath := FileSelectorDialog(keyChan, "", false)
					if selectedPath != "" {
						peer := AddressBookDialog(c, keyChan, "select")
						if peer != nil {
							ok, msg := c.SendFileOffer(peer.PubKey, selectedPath, "")
							c.SetStatus(msg)
							_ = ok
							activeTab = 2
							selectedIdx = 0
						}
					}
				case 'd', 'D', 127: // Delete key / 'd'
					if selectedIdx >= 0 && selectedIdx < len(curList) {
						it := curList[selectedIdx]
						_ = c.DeleteTransfer(it.ID)
						if selectedIdx >= len(curList)-1 && selectedIdx > 0 {
							selectedIdx--
						}
					}
				case 'c', 'C': // Cancel or Delete if finished
					if selectedIdx >= 0 && selectedIdx < len(curList) {
						it := curList[selectedIdx]
						if it.Status == core.FileTransferStatusTransferring || it.Status == core.FileTransferStatusPending {
							c.CancelTransfer(it.ID)
						} else {
							_ = c.DeleteTransfer(it.ID)
							if selectedIdx >= len(curList)-1 && selectedIdx > 0 {
								selectedIdx--
							}
						}
					}
				case 'o', 'O': // Open downloads folder
					homeDownloads := filepath.Join(c.Nickname, "downloads")
					OpenFileInSystemExplorer(homeDownloads)
				}
			}
		case <-time.After(150 * time.Millisecond):
		}
	}
}

type fileEntry struct {
	Name  string
	IsDir bool
	Size  int64
}

// FileSelectorDialog opens an interactive terminal file browser.
// Returns chosen file path, "__CLEAR__" if user chooses to remove attachment, or "" if cancelled.
func FileSelectorDialog(keyChan <-chan KeyEvent, initialDir string, allowClear bool) string {
	currentDir := initialDir
	if currentDir == "" {
		if wd, err := os.Getwd(); err == nil {
			currentDir = wd
		} else {
			currentDir = "."
		}
	}
	if abs, err := filepath.Abs(currentDir); err == nil {
		currentDir = abs
	}

	selectedIdx := 0
	scrollOffset := 0

	for {
		w, h := GetTermSize()
		bw, bh := min(76, w-4), min(22, h-2)
		bx, by := (w-bw)/2, (h-bh)/2

		entries, err := os.ReadDir(currentDir)
		var list []fileEntry

		if allowClear {
			list = append(list, fileEntry{Name: T("file_picker_clear"), IsDir: false, Size: -1})
		}

		parentDir := filepath.Dir(currentDir)
		if parentDir != currentDir {
			list = append(list, fileEntry{Name: T("file_picker_up"), IsDir: true, Size: 0})
		}

		var dirs []fileEntry
		var files []fileEntry
		if err == nil {
			for _, e := range entries {
				if strings.HasPrefix(e.Name(), ".") && e.Name() != ".." {
					continue
				}
				info, iErr := e.Info()
				var sz int64
				if iErr == nil {
					sz = info.Size()
				}
				if e.IsDir() {
					dirs = append(dirs, fileEntry{Name: e.Name(), IsDir: true})
				} else {
					files = append(files, fileEntry{Name: e.Name(), IsDir: false, Size: sz})
				}
			}
		}

		sort.Slice(dirs, func(i, j int) bool {
			return strings.ToLower(dirs[i].Name) < strings.ToLower(dirs[j].Name)
		})
		sort.Slice(files, func(i, j int) bool {
			return strings.ToLower(files[i].Name) < strings.ToLower(files[j].Name)
		})

		list = append(list, dirs...)
		list = append(list, files...)

		if selectedIdx >= len(list) {
			selectedIdx = max(0, len(list)-1)
		}
		if selectedIdx < 0 {
			selectedIdx = 0
		}

		maxVisible := bh - 6
		if selectedIdx < scrollOffset {
			scrollOffset = selectedIdx
		}
		if selectedIdx >= scrollOffset+maxVisible {
			scrollOffset = selectedIdx - maxVisible + 1
		}

		FillRect(by, bx, by+bh-1, bx+bw-1, StyleDialogBox)
		DrawBox(by, bx, by+bh-1, bx+bw-1, T("select_file_title"), StyleDialogHeader)

		pathLine := T("file_picker_dir", currentDir)
		PrintAt(by+1, bx+2, PadRight(TruncateStr(pathLine, bw-4), bw-4), StyleFrameCyan+Bold)
		PrintAt(by+2, bx+2, strings.Repeat("─", bw-4), StyleFrameCyan)

		for i := 0; i < maxVisible; i++ {
			idx := scrollOffset + i
			y := by + 3 + i
			if idx < len(list) {
				it := list[idx]
				isSel := (idx == selectedIdx)
				ptr := "  "
				if isSel {
					ptr = "► "
				}

				nameStr := it.Name
				ft := GetFileTypeInfo(it.Name)
				typeBadge := ft.Icon + " "
				sizeStr := ""
				if it.Size == -1 {
					typeBadge = "✖ "
				} else if it.IsDir {
					typeBadge = "📁 "
					if it.Name != ".. (Up)" {
						nameStr = "[" + it.Name + "]"
					}
				} else {
					sizeStr = client.FormatFileSize(it.Size)
				}

				rowStr := fmt.Sprintf("%s%s%-46s %10s", ptr, typeBadge, TruncateStr(nameStr, 46), sizeStr)
				style := StyleDialogBox
				if isSel {
					style = BgCyan + Black + Bold
				} else if it.IsDir {
					style = BrightCyan + Bold
				} else if it.Size == -1 {
					style = BrightRed
				}
				PrintAt(y, bx+2, PadRight(TruncateStr(rowStr, bw-4), bw-4), style)
			} else {
				PrintAt(y, bx+2, strings.Repeat(" ", bw-4), StyleDialogBox)
			}
		}

		PrintAt(by+bh-3, bx+2, strings.Repeat("─", bw-4), StyleFrameCyan)
		helpLine := T("file_picker_help")
		PrintAt(by+bh-2, bx+3, PadRight(TruncateStr(helpLine, bw-6), bw-6), StyleDialogHeader)

		ev := <-keyChan
		switch ev.Type {
		case KeyEsc:
			return ""
		case KeyUp:
			if selectedIdx > 0 {
				selectedIdx--
			}
		case KeyDown:
			if selectedIdx < len(list)-1 {
				selectedIdx++
			}
		case KeyPageUp:
			selectedIdx = max(0, selectedIdx-maxVisible)
		case KeyPageDown:
			selectedIdx = min(len(list)-1, selectedIdx+maxVisible)
		case KeyHome:
			selectedIdx = 0
		case KeyEnd:
			selectedIdx = max(0, len(list)-1)
		case KeyBackspace, KeyDelete:
			if parentDir != currentDir {
				currentDir = parentDir
				selectedIdx = 0
				scrollOffset = 0
			}
		case KeyEnter:
			if selectedIdx >= 0 && selectedIdx < len(list) {
				it := list[selectedIdx]
				if it.Size == -1 {
					return "__CLEAR__"
				}
				if it.Name == ".. (Up)" {
					currentDir = parentDir
					selectedIdx = 0
					scrollOffset = 0
				} else if it.IsDir {
					currentDir = filepath.Join(currentDir, it.Name)
					selectedIdx = 0
					scrollOffset = 0
				} else {
					return filepath.Join(currentDir, it.Name)
				}
			}
		}
	}
}

func CallLogDialog(c *client.NostrClient, keyChan <-chan KeyEvent) {
	w, h := GetTermSize()
	bw, bh := min(95, w-4), min(25, h-4)
	bx, by := (w-bw)/2, (h-bh)/2

	scrollOffset := 0
	for {
		FillRect(by, bx, by+bh-1, bx+bw-1, BgBlue+White)
		DrawBox(by, bx, by+bh-1, bx+bw-1, T("call_log_title"), BgBlue+BrightYellow+Bold)

		logs := logger.GetRecentLogs()
		contentH := bh - 4
		maxScroll := max(0, len(logs)-contentH)
		if scrollOffset > maxScroll {
			scrollOffset = maxScroll
		}

		startIdx := max(0, len(logs)-contentH-scrollOffset)
		endIdx := min(len(logs), startIdx+contentH)

		y := by + 2
		for i := startIdx; i < endIdx; i++ {
			line := logs[i]
			style := BgBlue + White
			if strings.Contains(line, "RX_SIGNAL") || strings.Contains(line, "CALL_OFFER") {
				style = BgBlue + BrightGreen + Bold
			} else if strings.Contains(line, "RELAY_OK") || strings.Contains(line, "TX_EVENT") {
				style = BgBlue + BrightCyan
			} else if strings.Contains(line, "ERR") || strings.Contains(line, "CLOSED") {
				style = BgBlue + BrightRed + Bold
			} else if strings.Contains(line, "ACCEPT") || strings.Contains(line, "START_CALL") {
				style = BgBlue + BrightYellow + Bold
			}
			PrintAt(y, bx+2, PadRight(TruncateStr(line, bw-4), bw-4), style)
			y++
		}

		PrintAt(by+bh-2, bx+2, PadRight(T("call_log_hint"), bw-4), BgCyan+Black+Bold)

		ev := <-keyChan
		if ev.Type == KeyEsc || ev.Type == KeyEnter || (ev.Type == KeyRune && (ev.Rune == 'q' || ev.Rune == 'Q' || ev.Rune == 'l' || ev.Rune == 'L')) {
			break
		}
		switch ev.Type {
		case KeyUp:
			if scrollOffset < maxScroll {
				scrollOffset++
			}
		case KeyDown:
			if scrollOffset > 0 {
				scrollOffset--
			}
		case KeyPageUp:
			scrollOffset = min(maxScroll, scrollOffset+contentH)
		case KeyPageDown:
			scrollOffset = max(0, scrollOffset-contentH)
		}
	}
}

// BlockAuthorDialog prompts the user to block the author of the selected message
func BlockAuthorDialog(c *client.NostrClient, keyChan <-chan KeyEvent, m *models.Message) {
	if m == nil || m.FromPK == "" {
		return
	}
	w, h := GetTermSize()
	bw, bh := min(72, w-4), 14
	bx, by := (w-bw)/2, (h-bh)/2

	isMod := c.IsAreaModerator(c.Area) && !m.IsE2E
	blockType := 1 // 1 = local kill-list, 2 = moderator ban
	reason := "Spam"
	inputField := 0 // 0 = type selection, 1 = reason input

	for {
		FillRect(by, bx, by+bh-1, bx+bw-1, StyleDialogBox)
		DrawBox(by, bx, by+bh-1, bx+bw-1, T("block_author_title"), StyleDialogHeader)
		PrintAt(by+2, bx+2, fmt.Sprintf("Author: %s (%s...)", m.From, TruncateStr(m.FromPK, 16)), Bold+BrightWhite)
		PrintAt(by+3, bx+2, fmt.Sprintf("Area:   %s", c.GetDisplayArea(c.Area)), BrightYellow)

		type1Label := T("killlist_type_personal")
		if blockType == 1 {
			type1Label = ">" + strings.TrimSpace(T("killlist_type_personal")) + " "
			PrintAt(by+5, bx+2, PadRight(type1Label, bw-4), StyleSelected)
		} else {
			PrintAt(by+5, bx+2, PadRight(type1Label, bw-4), StyleNormal)
		}

		if isMod {
			type2Label := T("killlist_type_mod")
			if blockType == 2 {
				type2Label = ">" + strings.TrimSpace(T("killlist_type_mod")) + " "
				PrintAt(by+6, bx+2, PadRight(type2Label, bw-4), StyleSelected)
			} else {
				PrintAt(by+6, bx+2, PadRight(type2Label, bw-4), StyleNormal)
			}
		} else {
			PrintAt(by+6, bx+2, PadRight(T("killlist_type_no_mod"), bw-4), StyleNormal+Dim)
		}

		reasonStyle := StyleNormal
		if inputField == 1 {
			reasonStyle = StyleSelected
		}
		PrintAt(by+8, bx+2, PadRight(T("killlist_reason_label", PadRight(reason, bw-14)), bw-4), reasonStyle)

		PrintAt(by+bh-2, bx+2, PadRight(T("killlist_dialog_help"), bw-4), StyleStatusBar)

		ev := <-keyChan
		if ev.Type == KeyEsc {
			break
		}
		if ev.Type == KeyEnter {
			asMod := (blockType == 2 && isMod)
			err := c.BlockAuthor(m.FromPK, m.From, reason, c.Area, asMod)
			if err != nil {
				c.SetStatus("Block error: " + err.Error())
			} else {
				c.SetStatus(fmt.Sprintf("🚫 Author <%s> added to blacklist", m.From))
			}
			break
		}
		switch ev.Type {
		case KeyTab:
			inputField = (inputField + 1) % 2
		case KeyRune:
			if inputField == 0 {
				if ev.Rune == '1' {
					blockType = 1
				} else if ev.Rune == '2' && isMod {
					blockType = 2
				} else if ev.Rune == 'l' || ev.Rune == 'L' {
					KillListDialog(c, keyChan)
					return
				}
			} else if inputField == 1 {
				if ev.Rune >= 32 {
					if len(reason) < bw-16 {
						reason += string(ev.Rune)
					}
				}
			}
		case KeyBackspace:
			if inputField == 1 && len(reason) > 0 {
				runes := []rune(reason)
				reason = string(runes[:len(runes)-1])
			}
		}
	}
}

// KillListDialog renders the kill-file manager dialog
func KillListDialog(c *client.NostrClient, keyChan <-chan KeyEvent) {
	w, h := GetTermSize()
	bw, bh := min(78, w-2), min(22, h-4)
	bx, by := (w-bw)/2, (h-bh)/2

	selIdx := 0
	scrollOffset := 0
	notice := ""

	for {
		users := c.GetBlockedUsers()
		total := len(users)
		if selIdx >= total {
			selIdx = max(0, total-1)
		}

		FillRect(by, bx, by+bh-1, bx+bw-1, StyleDialogBox)
		DrawBox(by, bx, by+bh-1, bx+bw-1, T("kill_list_title"), StyleDialogHeader)

		modState := T("killlist_mod_active")
		if !c.ApplyModeratorBans {
			modState = T("killlist_mod_disabled")
		}
		PrintAt(by+2, bx+2, PadRight(modState, bw-4), Bold+BrightCyan)

		if notice != "" {
			PrintAt(by+3, bx+2, PadRight(" "+notice, bw-4), BgGreen+BrightWhite+Bold)
		}

		// Table header
		hdr := T("killlist_table_hdr", "#", "NICKNAME", "PUBKEY", "TYPE", "DATE")
		PrintAt(by+4, bx+2, PadRight(hdr, bw-4), StyleHeader)

		contentH := bh - 8
		if total == 0 {
			PrintAt(by+6, bx+4, T("killlist_empty_msg"), StyleNormal+Dim)
		} else {
			if selIdx < scrollOffset {
				scrollOffset = selIdx
			}
			if selIdx >= scrollOffset+contentH {
				scrollOffset = selIdx - contentH + 1
			}

			y := by + 5
			for i := scrollOffset; i < total && i < scrollOffset+contentH; i++ {
				u := users[i]
				typeStr := T("killlist_badge_personal")
				if u.IsModeratorBan {
					typeStr = T("killlist_badge_mod", TruncateStr(u.Area, 7))
				}
				pkShort := TruncateStr(u.PubKey, 14) + ".."
				dateStr := ""
				if u.BlockedAt > 0 {
					dateStr = time.Unix(u.BlockedAt, 0).Format("02.01 15:04")
				}

				line := fmt.Sprintf(" %-3d %-16s %-16s %-16s %-10s", i+1, TruncateStr(u.Nick, 16), pkShort, typeStr, dateStr)
				style := StyleNormal
				if i == selIdx {
					style = StyleSelected
				}
				PrintAt(y, bx+2, PadRight(TruncateStr(line, bw-4), bw-4), style)
				y++
			}
		}

		hints := T("killlist_list_help")
		PrintAt(by+bh-2, bx+2, PadRight(hints, bw-4), StyleStatusBar)

		ev := <-keyChan
		if ev.Type == KeyEsc {
			break
		}
		switch ev.Type {
		case KeyUp:
			if selIdx > 0 {
				selIdx--
			}
		case KeyDown:
			if selIdx < total-1 {
				selIdx++
			}
		case KeyRune:
			switch ev.Rune {
			case 't', 'T':
				c.ToggleApplyModeratorBans()
			case 'd', 'D':
				if total > 0 && selIdx < total {
					target := users[selIdx]
					_ = c.UnblockAuthor(target.PubKey)
					notice = T("killlist_unblocked_notice", target.Nick)
				}
			}
		case KeyEnter:
			if total > 0 && selIdx < total {
				target := users[selIdx]
				_ = c.UnblockAuthor(target.PubKey)
				notice = T("killlist_unblocked_notice", target.Nick)
			}
		}
	}
}

func SecretGroupsDialog(c *client.NostrClient, keyChan <-chan KeyEvent) {
	if c.SecretGroups == nil {
		ShowInfoPopup(keyChan, T("common_error"), []string{T("secret_groups_not_init")})
		return
	}

	w, h := GetTermSize()
	bw, bh := min(72, w-4), min(22, h-4)
	bx, by := (w-bw)/2, (h-bh)/2
	selIdx := 0
	statusMsg := ""

	for {
		groups := c.SecretGroups.ListGroups()
		total := len(groups)
		if selIdx >= total && total > 0 {
			selIdx = total - 1
		}

		FillRect(by, bx, by+bh-1, bx+bw-1, StyleDialogBox)
		title := T("secret_groups_title")
		DrawBox(by, bx, by+bh-1, bx+bw-1, title, StyleDialogHeader)

		if statusMsg != "" {
			PrintAt(by+1, bx+2, PadRight(TruncateStr(statusMsg, bw-4), bw-4), BgYellow+Black+Bold)
		} else {
			PrintAt(by+1, bx+2, PadRight(T("secret_groups_desc"), bw-4), StyleFrameCyan)
		}
		PrintAt(by+2, bx+2, strings.Repeat("─", bw-4), StyleFrameCyan)

		maxRows := bh - 6
		if total == 0 {
			PrintAt(by+4, bx+4, T("secret_groups_empty1"), StyleDialogBox+Dim)
			PrintAt(by+5, bx+4, T("secret_groups_empty2"), StyleDialogBox+Dim)
		} else {
			for i := 0; i < maxRows; i++ {
				idx := i
				y := by + 3 + i
				if idx < total {
					g := groups[idx]
					prefix := "  "
					style := StyleDialogBox
					if idx == selIdx {
						prefix = "► "
						style = BgCyan + Black + Bold
					}
					voiceTag := ""
					if g.IsActiveVoice {
						voiceTag = T("secret_groups_voice_tag")
					}
					unreadTag := ""
					if g.UnreadCount > 0 {
						unreadTag = fmt.Sprintf(" [+%d]", g.UnreadCount)
					}
					line := fmt.Sprintf("%s🔒 %-24s (%d %s)%s%s", prefix, TruncateStr(g.Title, 24), len(g.Members), T("members_short"), voiceTag, unreadTag)
					PrintAt(y, bx+2, PadRight(TruncateStr(line, bw-4), bw-4), style)
				}
			}
		}

		PrintAt(by+bh-2, bx+2, strings.Repeat("─", bw-4), StyleFrameCyan)
		help := T("secret_groups_list_help")
		PrintAt(by+bh-1, bx+2, PadRight(TruncateStr(help, bw-4), bw-4), BgBlue+BrightYellow+Bold)

		ev := <-keyChan
		if ev.Type == KeyEsc {
			break
		}

		switch ev.Type {
		case KeyUp:
			if selIdx > 0 {
				selIdx--
			}
		case KeyDown:
			if selIdx < total-1 {
				selIdx++
			}
		case KeyEnter:
			if total > 0 && selIdx < total {
				target := groups[selIdx]
				fmt.Print("\033[?25l")
				SecretGroupChatModalDialog(c, keyChan, target.ID)
				ClearScreen()
				statusMsg = ""
			}
		case KeyDelete:
			if total > 0 && selIdx < total {
				target := groups[selIdx]
				ans := InputBox(keyChan, T("secret_group_leave_short"), T("secret_groups_leave_prompt", target.Title), "n")
				if strings.ToLower(ans) == "y" {
					_ = c.SecretGroups.LeaveGroup(target.ID)
					statusMsg = T("secret_groups_left_notice", target.Title)
					if selIdx > 0 {
						selIdx--
					}
				}
			}
		case KeyRune:
			switch ev.Rune {
			case 'c', 'C', 'n', 'N':
				title := InputBox(keyChan, T("secret_groups_new_title"), T("secret_groups_new_prompt"), T("secret_group_default_title"))
				title = strings.TrimSpace(title)
				if title != "" {
					g, err := c.SecretGroups.CreateGroup(title)
					if err != nil {
						statusMsg = fmt.Sprintf("%s: %v", T("common_error"), err)
					} else {
						statusMsg = T("secret_groups_created_notice", g.Title)
						selIdx = 0
					}
				}
			case 'i', 'I':
				if total > 0 && selIdx < total {
					target := groups[selIdx]
					peer := AddressBookDialog(c, keyChan, "select")
					ClearScreen()
					if peer != nil && peer.PubKey != "" {
						err := c.SecretGroups.InviteMember(target.ID, peer.PubKey)
						if err != nil {
							statusMsg = fmt.Sprintf("%s: %v", T("common_error"), err)
						} else {
							statusMsg = T("secret_groups_invite_sent", peer.Nick)
						}
					}
				}
			case 'v', 'V':
				if total > 0 && selIdx < total {
					target := groups[selIdx]
					sess := c.SecretGroups.GetActiveVoice()
					if sess != nil && sess.GroupID == target.ID {
						c.SecretGroups.LeaveVoice()
						statusMsg = T("secret_groups_voice_disconnected")
					} else {
						if c.ActiveCall != nil {
							c.HangupCall()
						}
						_, err := c.SecretGroups.JoinVoice(target.ID)
						if err != nil {
							statusMsg = fmt.Sprintf("%s: %v", T("common_error"), err)
						} else {
							statusMsg = T("secret_groups_voice_connected", target.Title)
						}
					}
				}
			}
		}
	}
}

func SecretGroupChatModalDialog(c *client.NostrClient, keyChan <-chan KeyEvent, groupID string) {
	if c.SecretGroups == nil {
		return
	}

	w, h := GetTermSize()
	bw, bh := max(60, w-4), max(18, h-2)
	bx, by := (w-bw)/2, (h-bh)/2
	partW := 22
	inputLines := []string{""}
	cursorRow := 0
	cursorCol := 0
	inputScrollTop := 0
	attachedFile := ""
	var pendingSGReply *secretgroups.ReplyQuote
	selectedMsgIdx := -1
	viewScrollTop := 0

	c.SecretGroups.MarkAsRead(groupID)

	for {
		if c.GetIncomingCall() != nil {
			fmt.Print("\033[?25l")
			IncomingCallDialog(c, keyChan)
			ClearScreen()
		}

		rawMsgs := c.SecretGroups.GetMessages(groupID)
		msgs := make([]*core.SecretGroupMessage, 0, len(rawMsgs))
		msgs = append(msgs, rawMsgs...)

		totalMsgs := len(msgs)
		if selectedMsgIdx < 0 || selectedMsgIdx >= totalMsgs {
			selectedMsgIdx = max(0, totalMsgs-1)
		}

		groupTitle := "Secret Group"
		memberCount := 0
		var membersList []string
		for _, g := range c.SecretGroups.ListGroups() {
			if g.ID == groupID {
				groupTitle = g.Title
				memberCount = len(g.Members)
				for _, mem := range g.Members {
					nick := mem.Nick
					if nick == "" {
						nick = mem.PubKey[:min(8, len(mem.PubKey))]
					}
					membersList = append(membersList, nick)
				}
				break
			}
		}
		sort.Strings(membersList)

		voiceSess := c.SecretGroups.GetActiveVoice()
		isVoiceInThisGroup := voiceSess != nil && voiceSess.IsConnected && voiceSess.GroupID == groupID

		inputBoxH := 3
		inputStartY := by + bh - 1 - inputBoxH - 1
		msgAreaH := inputStartY - (by + 2)
		if isVoiceInThisGroup {
			msgAreaH -= 1
		}
		msgAreaW := bw - partW - 4

		FillRect(by, bx, by+bh-1, bx+bw-1, StyleDialogBox)
		title := T("secret_groups_chat_header", groupTitle, memberCount, T("members_short"))
		DrawBox(by, bx, by+bh-1, bx+bw-1, title, StyleDialogHeader)

		topY := by + 2
		if isVoiceInThisGroup {
			st := voiceSess.GetState()
			muteLabel := "MIC ON"
			if st.IsMuted {
				muteLabel = "MUTED"
			}
			speakerCount := len(st.Speakers)
			vLine := T("secret_groups_voice_banner", groupTitle, speakerCount, T("peers_short"), T("voice_leave_btn"), muteLabel)
			PrintAt(topY, bx+2, PadRight(TruncateStr(vLine, bw-4), bw-4), BgGreen+Black+Bold)
			topY++
		}

		PrintAt(topY-1, bx+2, T("secret_groups_participants_hdr"), StyleHeader)
		for i := 0; i < msgAreaH; i++ {
			y := topY + i
			if i < len(membersList) {
				mNick := membersList[i]
				pStr := "• " + mNick
				if mNick == c.Nickname {
					pStr = "● " + mNick + T("chat_me_tag")
				}
				PrintAt(y, bx+2, TruncateStr(pStr, partW-3), StyleDialogBox)
			}
			PrintAt(y, bx+partW, "│", StyleFrame)
		}

		type sgDisplayLine struct {
			MsgIdx int
			Text   string
			IsSel  bool
			IsMine bool
		}
		var dispLines []sgDisplayLine
		for idx, m := range msgs {
			isSel := (idx == selectedMsgIdx)
			isMine := m.IsSelf || m.SenderNick == c.Nickname
			timeStr := time.Unix(m.Timestamp, 0).Format("15:04")
			ptr := "  "
			if isSel {
				ptr = "► "
			}
			attTag := ""
			if m.Attachment != nil {
				attTag = fmt.Sprintf(" 📎 [%s, %s]", m.Attachment.FileName, core.FormatFileSize(m.Attachment.FileSize))
			}
			fullLine := fmt.Sprintf("%s[%s] <%s>: %s%s", ptr, timeStr, m.SenderNick, m.Text, attTag)
			wrapped := WrapText(fullLine, msgAreaW)
			for _, wl := range wrapped {
				dispLines = append(dispLines, sgDisplayLine{
					MsgIdx: idx,
					Text:   wl,
					IsSel:  isSel,
					IsMine: isMine,
				})
			}
		}

		if selectedMsgIdx == totalMsgs-1 || selectedMsgIdx == -1 {
			viewScrollTop = max(0, len(dispLines)-msgAreaH)
		}
		if viewScrollTop < 0 {
			viewScrollTop = 0
		}

		for i := 0; i < msgAreaH; i++ {
			y := topY + i
			lIdx := viewScrollTop + i
			if lIdx < len(dispLines) {
				dl := dispLines[lIdx]
				style := StyleDialogBox
				if dl.IsSel {
					style = BgCyan + Black + Bold
				} else if dl.IsMine {
					style = StyleQuote
				}
				PrintAt(y, bx+partW+2, PadRight(dl.Text, msgAreaW), style)
			} else if totalMsgs == 0 && i == 1 {
				PrintAt(y, bx+partW+2, T("secret_groups_no_messages"), StyleDialogBox+Dim)
			} else {
				PrintAt(y, bx+partW+2, strings.Repeat(" ", msgAreaW), StyleDialogBox)
			}
		}

		PrintAt(inputStartY, bx+1, strings.Repeat("─", bw-2), StyleFrameCyan)
		attachBadge := ""
		if attachedFile != "" {
			attachBadge = fmt.Sprintf(" 📎 [%s] ", filepath.Base(attachedFile))
		}
		inputLabel := T("secret_groups_input_label", attachBadge)
		PrintAt(inputStartY, bx+3, TruncateStr(inputLabel, bw-6), StyleHeader)

		for slot := 0; slot < 3; slot++ {
			lIdx := inputScrollTop + slot
			lY := inputStartY + 1 + slot
			pfx := fmt.Sprintf(" %2d│ ", lIdx+1)
			lineTxt := ""
			if lIdx < len(inputLines) {
				lineTxt = inputLines[lIdx]
			}
			PrintAt(lY, bx+2, pfx, StyleHeader)
			textSpace := bw - 4 - len([]rune(pfx))
			PrintAt(lY, bx+2+len([]rune(pfx)), PadRight(TruncateStr(lineTxt, textSpace), textSpace), BgBlack+BrightWhite)
		}

		hints := T("secret_groups_chat_help")
		PrintAt(by+bh-1, bx+2, PadRight(TruncateStr(hints, bw-4), bw-4), StyleStatusBar)

		curSlot := cursorRow - inputScrollTop
		if curSlot >= 0 && curSlot < 3 {
			curDispY := inputStartY + 1 + curSlot
			pfxLen := 5
			curDispX := bx + 2 + pfxLen + cursorCol
			MoveTo(curDispY, curDispX)
			fmt.Print("\033[?25h")
		}

		var ev KeyEvent
		select {
		case ev = <-keyChan:
		case <-time.After(100 * time.Millisecond):
			continue
		}

		if ev.Type == KeyEsc {
			fmt.Print("\033[?25l")
			break
		}

		if ev.Type == KeyRune && (ev.Rune == 'v' || ev.Rune == 'V') && len(inputLines) == 1 && inputLines[0] == "" {
			if isVoiceInThisGroup {
				c.SecretGroups.LeaveVoice()
				c.SetStatus("Disconnected from voice chat")
			} else {
				if c.ActiveCall != nil {
					c.HangupCall()
				}
				_, _ = c.SecretGroups.JoinVoice(groupID)
				c.SetStatus("🎙️ Connected to group voice chat")
			}
			continue
		}

		if ev.Type == KeyRune && (ev.Rune == 'm' || ev.Rune == 'M') && len(inputLines) == 1 && inputLines[0] == "" {
			if isVoiceInThisGroup {
				isMuted := voiceSess.ToggleMute()
				if isMuted {
					c.SetStatus("Group microphone muted [MUTED]")
				} else {
					c.SetStatus("Group microphone enabled [MIC ON]")
				}
			}
			continue
		}

		if ev.Type == KeyRune && (ev.Rune == 'u' || ev.Rune == 'U') && len(inputLines) == 1 && inputLines[0] == "" {
			if selectedMsgIdx >= 0 && selectedMsgIdx < totalMsgs {
				selM := msgs[selectedMsgIdx]
				if !selM.IsSelf && selM.SenderPK != "" && c.Storage != nil && c.Storage.IsContactOrHasChat(selM.SenderPK) {
					fmt.Print("\033[?25l")
					P2PChatModalDialog(c, keyChan, selM.SenderNick, selM.SenderPK)
					ClearScreen()
				}
			}
			continue
		}

		if ev.Type == KeyRune && (ev.Rune == 'd' || ev.Rune == 'D') && len(inputLines) == 1 && inputLines[0] == "" {
			if selectedMsgIdx >= 0 && selectedMsgIdx < totalMsgs {
				selM := msgs[selectedMsgIdx]
				if selM.Attachment != nil {
					home, _ := os.UserHomeDir()
					dlDir := filepath.Join(home, "Downloads")
					outPath, err := c.SecretGroups.DownloadFile(groupID, selM.Attachment.StreamID, dlDir)
					if err != nil {
						c.SetStatus(fmt.Sprintf("Download error: %v", err))
					} else {
						c.SetStatus(fmt.Sprintf("✓ File downloaded to: %s", outPath))
					}
				} else if !selM.IsSelf && selM.SenderPK != "" && c.Storage != nil && c.Storage.IsContactOrHasChat(selM.SenderPK) {
					fmt.Print("\033[?25l")
					P2PChatModalDialog(c, keyChan, selM.SenderNick, selM.SenderPK)
					ClearScreen()
				}
			}
			continue
		}

		if (ev.Type == KeyRune && ev.Rune == 6 /* Ctrl+F */) || ev.Type == KeyF2 {
			fmt.Print("\033[?25l")
			path := FileSelectorDialog(keyChan, "", attachedFile != "")
			if path != "" && path != "__CLEAR__" {
				c.SetStatus(fmt.Sprintf("⏳ Streaming encrypted file %s...", filepath.Base(path)))
				_, err := c.SecretGroups.SendFile(groupID, path, nil)
				if err != nil {
					c.SetStatus(fmt.Sprintf("Transfer error: %v", err))
				} else {
					c.SetStatus("✓ File sent as encrypted stream!")
				}
			}
			continue
		}

		// Reply to selected Secret Group message: Ctrl+R
		if ev.Type == KeyRune && ev.Rune == 18 /* Ctrl+R */ {
			if selectedMsgIdx >= 0 && selectedMsgIdx < len(msgs) && msgs[selectedMsgIdx] != nil && msgs[selectedMsgIdx].ID != "" {
				sel := msgs[selectedMsgIdx]
				pendingSGReply = &secretgroups.ReplyQuote{
					MessageID:  sel.ID,
					SenderNick: sel.SenderNick,
					Snippet:    secretgroups.SanitizeReplySnippet(sel.Text),
				}
				c.SetStatus(fmt.Sprintf("↩ Replying to %s: %s", pendingSGReply.SenderNick, pendingSGReply.Snippet))
			}
			continue
		}

		// Paste image from OS clipboard into staged attachment (sent on Enter/Ctrl+S): Ctrl+V
		if ev.Type == KeyRune && ev.Rune == 22 /* Ctrl+V */ {
			if stagedPath, err := PasteClipboardImageForTUI(); err == nil && stagedPath != "" {
				if attachedFile != "" {
					media.DiscardStagedImage(attachedFile)
				}
				attachedFile = stagedPath
				c.SetStatus(fmt.Sprintf("🖼️ Staged clipboard image: %s (press Enter to send)", filepath.Base(stagedPath)))
			} else {
				c.SetStatus(fmt.Sprintf("Clipboard paste: %v", err))
			}
			continue
		}

		if ev.Type == KeyEnter || (ev.Type == KeyRune && ev.Rune == 19 /* Ctrl+S */) {
			fullText := strings.TrimSpace(strings.Join(inputLines, "\n"))
			if fullText != "" || attachedFile != "" {
				fileToSend := attachedFile
				attachedFile = ""
				replyCtx := pendingSGReply
				pendingSGReply = nil
				if fileToSend != "" {
					c.SetStatus(fmt.Sprintf("⏳ Streaming %s...", filepath.Base(fileToSend)))
					go func(gid, fPath string) {
						defer media.DiscardStagedImage(fPath)
						if _, sErr := c.SecretGroups.SendFile(gid, fPath, nil); sErr != nil {
							c.SetStatus(fmt.Sprintf("Transfer error: %v", sErr))
						} else {
							c.SetStatus("✓ Pasted image sent as encrypted stream!")
						}
					}(groupID, fileToSend)
				}
				if fullText != "" {
					var err error
					if replyCtx != nil {
						_, err = c.SecretGroups.SendMessageWithReply(groupID, fullText, replyCtx)
					} else {
						_, err = c.SecretGroups.SendMessage(groupID, fullText)
					}
					if err != nil {
						c.SetStatus(fmt.Sprintf("Send error: %v", err))
					}
				}
				inputLines = []string{""}
				cursorRow = 0
				cursorCol = 0
				selectedMsgIdx = len(c.SecretGroups.GetMessages(groupID)) - 1
			}
			continue
		}

		if ev.Type == KeyUp {
			if cursorRow > 0 {
				cursorRow--
				cursorCol = min(cursorCol, len([]rune(inputLines[cursorRow])))
			} else if selectedMsgIdx > 0 {
				selectedMsgIdx--
			}
		} else if ev.Type == KeyDown {
			if cursorRow < len(inputLines)-1 {
				cursorRow++
				cursorCol = min(cursorCol, len([]rune(inputLines[cursorRow])))
			} else if selectedMsgIdx < totalMsgs-1 {
				selectedMsgIdx++
			}
		} else if ev.Type == KeyLeft {
			if cursorCol > 0 {
				cursorCol--
			}
		} else if ev.Type == KeyRight {
			if cursorCol < len([]rune(inputLines[cursorRow])) {
				cursorCol++
			}
		} else if ev.Type == KeyBackspace {
			curLineRunes := []rune(inputLines[cursorRow])
			if cursorCol > 0 {
				inputLines[cursorRow] = string(curLineRunes[:cursorCol-1]) + string(curLineRunes[cursorCol:])
				cursorCol--
			}
		} else if ev.Type == KeyRune && ev.Rune >= 32 {
			curLineRunes := []rune(inputLines[cursorRow])
			inputLines[cursorRow] = string(curLineRunes[:cursorCol]) + string(ev.Rune) + string(curLineRunes[cursorCol:])
			cursorCol++
		}
	}
	fmt.Print("\033[?25l")
}

// UserNickActionDialog opens a DM chat immediately if the peer is a contact or has prior chat history;
// otherwise in public surfaces it displays a dialog with the public key, Copy, and Start Chat actions,
// and in secret groups it does nothing.
func UserNickActionDialog(c *client.NostrClient, keyChan <-chan KeyEvent, nick, pk string, isSecretGroup bool) {
	if c == nil || pk == "" {
		return
	}
	if c.Storage != nil {
		if strings.EqualFold(pk, c.Storage.Config.PubHex) {
			return
		}
		if c.Storage.IsContactOrHasChat(pk) {
			P2PChatModalDialog(c, keyChan, nick, pk)
			return
		}
	}
	if isSecretGroup {
		return
	}

	dispKey := c.GetNpubForPK(pk)
	if dispKey == "" {
		dispKey = pk
	}
	dispNick := nick
	if dispNick == "" {
		dispNick = TruncateStr(dispKey, 20)
	}

	tw, th := GetTermSize()
	bw := 64
	if tw < bw+4 {
		bw = max(40, tw-4)
	}
	bh := 9
	bx := (tw - bw) / 2
	by := (th - bh) / 2

	for {
		FillRect(by, bx, by+bh-1, bx+bw-1, StyleDialogBox)
		DrawBox(by, bx, by+bh-1, bx+bw-1, fmt.Sprintf(" 👤 %s ", TruncateStr(dispNick, bw-10)), StyleDialogHeader)
		PrintAt(by+2, bx+2, "Public Key:", StyleHeader)
		PrintAt(by+3, bx+2, TruncateStr(dispKey, bw-4), StyleDialogBox)
		PrintAt(by+5, bx+2, "[C] Copy Key    [M / Enter] Write in Chat    [Esc] Close", StyleDialogBox)

		ev := <-keyChan
		if ev.Type == KeyEsc {
			break
		}
		if ev.Type == KeyEnter || (ev.Type == KeyRune && (ev.Rune == 'm' || ev.Rune == 'M')) {
			P2PChatModalDialog(c, keyChan, dispNick, pk)
			break
		}
		if ev.Type == KeyRune && (ev.Rune == 'c' || ev.Rune == 'C') {
			if CopyToClipboard(dispKey) {
				c.SetStatus(fmt.Sprintf("📋 Copied key <%s>: %s", dispNick, TruncateStr(dispKey, 16)))
			} else {
				c.SetStatus(fmt.Sprintf("Key <%s>: %s", dispNick, dispKey))
			}
			break
		}
	}
}
