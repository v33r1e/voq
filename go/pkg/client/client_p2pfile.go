package client

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"nostr_bbs/pkg/crypto"
	"nostr_bbs/pkg/crypto/padding"
	"nostr_bbs/pkg/media"
	"nostr_bbs/pkg/models"
	"nostr_bbs/pkg/p2pfile"
)

type FileReceivedNotice struct {
	FileName  string
	SavedPath string
	FromNick  string
	FileSize  int64
	IsImage   bool
}

func isImageExt(name string) bool {
	ext := strings.ToLower(filepath.Ext(name))
	return ext == ".jpg" || ext == ".jpeg" || ext == ".png" || ext == ".gif" || ext == ".webp" || ext == ".bmp"
}

func (c *NostrClient) HasFileReceivedNotice() bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.FileReceivedNotice != nil
}

func (c *NostrClient) GetFileReceivedNotice() *FileReceivedNotice {
	c.mu.Lock()
	defer c.mu.Unlock()
	n := c.FileReceivedNotice
	c.FileReceivedNotice = nil
	return n
}

func FormatFileSize(bytes int64) string {
	if bytes < 1024 {
		return fmt.Sprintf("%d B", bytes)
	} else if bytes < 1024*1024 {
		return fmt.Sprintf("%.1f KB", float64(bytes)/1024)
	} else if bytes < 1024*1024*1024 {
		return fmt.Sprintf("%.1f MB", float64(bytes)/(1024*1024))
	}
	return fmt.Sprintf("%.2f GB", float64(bytes)/(1024*1024*1024))
}

var (
	activeUploadsMu      sync.Mutex
	activeUploadSessions = make(map[string]bool)
)

func (c *NostrClient) loadPersistedFileTransfers() {
	if c.Storage == nil {
		return
	}
	items, err := c.Storage.GetFileTransfers("")
	if err != nil || len(items) == 0 {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	seen := make(map[string]bool)
	for _, it := range c.TransfersList {
		if it != nil && it.ID != "" {
			seen[it.ID] = true
		}
	}
	for _, it := range items {
		if it != nil && it.ID != "" && !seen[it.ID] {
			c.TransfersList = append(c.TransfersList, it)
			seen[it.ID] = true
		}
	}
}

func (c *NostrClient) SendFileOffer(targetPK, filePath, msgText string) (bool, string) {
	c.mu.Lock()
	if c.ActiveFileTransfer != nil {
		c.ActiveFileTransfer.Cancel()
		c.ActiveFileTransfer = nil
	}
	myNick := c.Nickname
	myPK := fmt.Sprintf("%x", c.PubKeyBytes)
	c.mu.Unlock()

	var outItem *p2pfile.FileTransferItem
	onProg := func(p p2pfile.FileTransferProgress) {
		c.mu.Lock()
		c.LatestFileProgress = &p
		if outItem != nil {
			outItem.BytesDone = p.BytesDone
			outItem.Percent = p.Percent
			outItem.Speed = p.SpeedBytesSec
			if p.IsComplete {
				outItem.Status = p2pfile.StatusCompleted
				outItem.Percent = 100
				outItem.BytesDone = outItem.FileSize
			} else if p.IsError {
				outItem.Status = p2pfile.StatusError
				outItem.ErrorMsg = p.ErrorMsg
			}
		}
		c.mu.Unlock()
		if c.Storage != nil && outItem != nil {
			_ = c.Storage.UpdateFileTransferStatus(outItem.ID, outItem.Status, outItem.BytesDone, outItem.Percent, outItem.Speed, outItem.SavedPath, outItem.ErrorMsg)
		}
		if p.IsComplete {
			c.SetStatus(fmt.Sprintf("✅ File '%s' sent successfully!", p.FileName))
		} else if p.IsError {
			c.SetStatus(fmt.Sprintf("❌ File transfer error: %s", p.ErrorMsg))
		}
		if c.OnFileTransferProgress != nil {
			cb := c.OnFileTransferProgress
			go cb(&p)
		}
	}

	offer, keyBytes, err := p2pfile.CreateRelayFileOffer(filePath, myNick, myPK)
	if err != nil {
		return false, fmt.Sprintf("File preparation error: %v", err)
	}
	offer.Text = msgText

	// Prepare Relay Chunk Sender (100% autonomous and anonymous transfer via Nostr relays)
	broadcastFn := func(chunkJSON string) error {
		// Verify at least one relay is connected or wait briefly for reconnect (up to 5s)
		hasConn := false
		for w := 0; w < 10; w++ {
			c.mu.RLock()
			for _, rc := range c.RelayConns {
				if rc != nil && rc.IsConnected() {
					hasConn = true
					break
				}
			}
			c.mu.RUnlock()
			if hasConn {
				break
			}
			time.Sleep(500 * time.Millisecond)
		}
		if !hasConn {
			return errors.New("no active relay connection (waiting for network)")
		}

		if offer.BlindTopic != "" {
			chunkKey := p2pfile.DeriveRelayChunkKey(keyBytes)
			encChunk, err := crypto.EncryptPayloadGCM(chunkKey, []byte(chunkJSON))
			if err != nil {
				return err
			}
			tags := [][]string{{"t", offer.BlindTopic}}
			evChunk := c.CreateEphemeralEvent(20005, encChunk, tags)
			return c.BroadcastChunkSync(evChunk)
		}

		targetPKBytes, _ := hex.DecodeString(targetPK)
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
			{"session_id", offer.SessionID},
		}
		evChunk := c.CreateEvent(20005, encChunk, tags)
		return c.BroadcastChunkSync(evChunk)
	}

	relaySender, _ := p2pfile.NewRelaySenderSession(filePath, offer, keyBytes, broadcastFn, onProg)
	if relaySender != nil {
		c.mu.Lock()
		c.RelaySenders[offer.SessionID] = relaySender
		c.mu.Unlock()
	}

	peerNick := c.ResolveNick(targetPK)
	outItem = &p2pfile.FileTransferItem{
		ID:        offer.SessionID,
		Direction: p2pfile.DirOutgoing,
		Status:    p2pfile.StatusTransferring,
		PeerNick:  peerNick,
		PeerPK:    targetPK,
		FileName:  offer.FileName,
		FileSize:  offer.FileSize,
		FilePath:  filePath,
		CreatedAt: offer.CreatedAt,
		Offer:     offer,
		Session:   nil,
	}

	c.mu.Lock()
	c.TransfersList = append(c.TransfersList, outItem)
	c.mu.Unlock()
	if c.Storage != nil {
		_ = c.Storage.SaveFileTransfer(outItem)
	}

	// Send signaling offer event via NIP-04 encrypted direct message (Kind 20004 ephemeral & Kind 4)
	offerMap := map[string]interface{}{
		"p2p_file_offer": true,
		"session_id":     offer.SessionID,
		"sender_nick":    offer.SenderNick,
		"sender_pk":      offer.SenderPK,
		"file_name":      offer.FileName,
		"file_size":      offer.FileSize,
		"sha256":         offer.SHA256,
		"mode":           "relay",
		"key_hex":        offer.KeyHex,
		"ts":             offer.CreatedAt,
		"text":           msgText,
	}
	offerJSON, _ := json.Marshal(offerMap)
	paddedOffer, _ := padding.PadPayload(offerJSON)
	targetPKBytes, _ := hex.DecodeString(targetPK)
	var encBody string
	_ = c.WithPrivKey(func(priv []byte) error {
		encBody, err = crypto.AEADEncrypt(priv, targetPKBytes, string(paddedOffer), crypto.DefaultAEADDomain)
		return err
	})
	if err != nil {
		return false, fmt.Sprintf("Signal encryption error: %v", err)
	}

	tags := [][]string{
		{"p", targetPK},
		{"nick", myNick},
		{"file_signal", "offer"},
		{"file_name", offer.FileName},
	}

	evEph := c.CreateEvent(20004, encBody, tags)
	c.BroadcastEvent(evEph)

	offerID := fmt.Sprintf("file_sess_%s", offer.SessionID)
	evDM := c.CreateEvent(4, encBody, tags)
	c.RegisterPendingEvent(evDM, offerID)
	c.BroadcastEvent(evDM)

	var imgAtt map[string]interface{}
	if isImageExt(offer.FileName) {
		if b, err := os.ReadFile(filePath); err == nil && len(b) > 0 {
			imgAtt = map[string]interface{}{
				"name":      offer.FileName,
				"path":      filePath,
				"raw_bytes": b,
			}
		}
	}
	if imgAtt == nil {
		imgAtt = map[string]interface{}{
			"name": offer.FileName,
			"path": filePath,
		}
	}

	msgBody := fmt.Sprintf("📁 File sent: %s (%s)\n[🌐 Nostr Relay E2E (IP hidden), Waiting confirmation...]", offer.FileName, FormatFileSize(offer.FileSize))
	if strings.TrimSpace(msgText) != "" {
		msgBody = fmt.Sprintf("%s\n📁 File sent: %s (%s)\n[🌐 Nostr Relay E2E (IP hidden), Waiting confirmation...]", strings.TrimSpace(msgText), offer.FileName, FormatFileSize(offer.FileSize))
	}
	msgObj := &models.Message{
		ID:              offerID,
		Type:            "📁 P2P FILE",
		From:            myNick,
		FromPK:          myPK,
		To:              targetPK,
		Subj:            "Relay file transfer (IP hidden)",
		DateStr:         models.FormatTimestamp(time.Now().Unix()),
		TS:              time.Now().Unix(),
		Body:            msgBody,
		IsE2E:           true,
		PeerPK:          targetPK,
		PeerNick:        targetPK[:8],
		ImageAttachment: imgAtt,
	}
	c.mu.Lock()
	c.appendChatThreadMessage(targetPK, msgObj)
	c.mu.Unlock()

	return true, fmt.Sprintf("📁 File transfer request sent for '%s' (%s)", offer.FileName, FormatFileSize(offer.FileSize))
}

func (c *NostrClient) GetInboxPendingCount() int {
	c.mu.RLock()
	defer c.mu.RUnlock()
	count := 0
	for _, item := range c.TransfersList {
		if item.Direction == p2pfile.DirIncoming && (item.Status == p2pfile.StatusPending || item.Status == p2pfile.StatusTransferring) {
			count++
		}
	}
	return count
}

func (c *NostrClient) GetTransfers(dir p2pfile.TransferDirection) []*p2pfile.FileTransferItem {
	c.mu.RLock()
	defer c.mu.RUnlock()
	var res []*p2pfile.FileTransferItem
	for _, item := range c.TransfersList {
		if dir == "" || item.Direction == dir {
			res = append(res, item)
		}
	}
	return res
}

func (c *NostrClient) AcceptTransfer(sessionID string) error {
	c.mu.Lock()
	var targetItem *p2pfile.FileTransferItem
	for _, item := range c.TransfersList {
		if item.ID == sessionID {
			targetItem = item
			break
		}
	}
	if targetItem == nil || targetItem.Offer == nil {
		c.mu.Unlock()
		return errors.New("transfer not found")
	}
	if targetItem.Status == p2pfile.StatusTransferring || targetItem.Status == p2pfile.StatusCompleted {
		c.mu.Unlock()
		return nil
	}
	targetItem.Status = p2pfile.StatusTransferring
	userNick := c.Nickname
	offer := targetItem.Offer
	c.IncomingFileOffer = nil
	c.mu.Unlock()
	if c.Storage != nil && targetItem != nil {
		_ = c.Storage.UpdateFileTransferStatus(targetItem.ID, targetItem.Status, targetItem.BytesDone, targetItem.Percent, targetItem.Speed, targetItem.SavedPath, "")
	}

	onProg := func(p p2pfile.FileTransferProgress) {
		c.mu.Lock()
		c.LatestFileProgress = &p
		targetItem.BytesDone = p.BytesDone
		targetItem.Percent = p.Percent
		targetItem.Speed = p.SpeedBytesSec
		if p.IsComplete {
			targetItem.Status = p2pfile.StatusCompleted
			targetItem.SavedPath = p.SavedPath
		} else if p.IsError {
			targetItem.Status = p2pfile.StatusError
			targetItem.ErrorMsg = p.ErrorMsg
		}
		c.mu.Unlock()
		if c.Storage != nil && targetItem != nil {
			_ = c.Storage.UpdateFileTransferStatus(targetItem.ID, targetItem.Status, targetItem.BytesDone, targetItem.Percent, targetItem.Speed, targetItem.SavedPath, targetItem.ErrorMsg)
		}
		if p.IsComplete {
			fmt.Print("\a") // Terminal bell sound notification
			c.SetStatus(fmt.Sprintf("🔔 File '%s' received! Saved to %s/downloads/%s", p.FileName, userNick, p.FileName))

			isImg := isImageExt(p.FileName)
			c.mu.Lock()
			c.FileReceivedNotice = &FileReceivedNotice{
				FileName:  p.FileName,
				SavedPath: p.SavedPath,
				FromNick:  offer.SenderNick,
				FileSize:  offer.FileSize,
				IsImage:   isImg,
			}
			c.mu.Unlock()

			var imgAtt map[string]interface{}
			if isImg && p.SavedPath != "" {
				if b, err := os.ReadFile(p.SavedPath); err == nil && len(b) > 0 {
					imgAtt = map[string]interface{}{
						"name":      p.FileName,
						"path":      p.SavedPath,
						"raw_bytes": b,
					}
				}
			}
			if imgAtt == nil && p.SavedPath != "" {
				imgAtt = map[string]interface{}{
					"name": p.FileName,
					"path": p.SavedPath,
				}
			}

			if c.Storage != nil && p.SavedPath != "" {
				offerID := fmt.Sprintf("file_sess_%s", offer.SessionID)
				_ = c.Storage.UpdateMessageAttachmentPath(c.Storage.ProfileName, offerID, p.SavedPath)
			}

			// Update the existing file offer message in ChatThreads in-place
			c.mu.Lock()
			offerID := fmt.Sprintf("file_sess_%s", offer.SessionID)
			found := false
			for _, m := range c.ChatThreads[offer.SenderPK] {
				if m.ID == offerID {
					found = true
					doneStatus := fmt.Sprintf("📁 File: %s (%s)  │  ✅ Downloaded to %s/downloads/%s", p.FileName, FormatFileSize(offer.FileSize), userNick, p.FileName)
					if strings.TrimSpace(offer.Text) != "" {
						m.Body = fmt.Sprintf("%s\n%s", strings.TrimSpace(offer.Text), doneStatus)
					} else {
						m.Body = doneStatus
					}
					if imgAtt != nil {
						m.ImageAttachment = imgAtt
					}
					break
				}
			}
			if !found {
				msgBody := fmt.Sprintf("📁 File: %s (%s)  │  ✅ Downloaded to %s/downloads/%s", p.FileName, FormatFileSize(offer.FileSize), userNick, p.FileName)
				if strings.TrimSpace(offer.Text) != "" {
					msgBody = fmt.Sprintf("%s\n%s", strings.TrimSpace(offer.Text), msgBody)
				}
				compMsg := &models.Message{
					ID:              offerID,
					Type:            "📁 P2P FILE",
					From:            offer.SenderNick,
					FromPK:          offer.SenderPK,
					To:              c.Nickname,
					Subj:            "File received",
					DateStr:         models.FormatTimestamp(time.Now().Unix()),
					TS:              time.Now().Unix(),
					Body:            msgBody,
					IsE2E:           true,
					PeerPK:          offer.SenderPK,
					PeerNick:        offer.SenderNick,
					ImageAttachment: imgAtt,
				}
				c.appendChatThreadMessage(offer.SenderPK, compMsg)
			}
			c.mu.Unlock()

			// Send confirmation to sender so their Outbox marks file as completed
			go func() {
				completeMap := map[string]interface{}{
					"p2p_file_complete": true,
					"session_id":        offer.SessionID,
					"receiver_nick":     userNick,
					"sha256":            offer.SHA256,
				}
				completeJSON, _ := json.Marshal(completeMap)
				paddedComplete, _ := padding.PadPayload(completeJSON)
				senderPKBytes, _ := hex.DecodeString(offer.SenderPK)
				var encComplete string
				_ = c.WithPrivKey(func(priv []byte) error {
					encComplete, _ = crypto.AEADEncrypt(priv, senderPKBytes, string(paddedComplete), crypto.DefaultAEADDomain)
					return nil
				})
				tags := [][]string{
					{"p", offer.SenderPK},
					{"file_signal", "complete"},
					{"session_id", offer.SessionID},
				}
				evComp := c.CreateEvent(20004, encComplete, tags)
				c.BroadcastEvent(evComp)
				evCompDM := c.CreateEvent(4, encComplete, tags)
				c.BroadcastEvent(evCompDM)
			}()
		} else if p.IsError {
			c.SetStatus(fmt.Sprintf("❌ File receive error: %s", p.ErrorMsg))
		}
		if c.OnFileTransferProgress != nil {
			cb := c.OnFileTransferProgress
			go cb(&p)
		}
	}

	// 1. Prepare Relay Receiver Session
	relayRecv, rErr := p2pfile.NewRelayReceiverSession(offer, userNick, onProg)
	if rErr == nil {
		c.mu.Lock()
		c.RelayReceivers[offer.SessionID] = relayRecv
		c.mu.Unlock()
		if offer.BlindTopic != "" {
			c.SubscribeFileBlindTopic(offer.BlindTopic)
		}
	}

	// 2. Broadcast accept event so sender starts streaming chunks via relays (both ephemeral and persistent DM)
	acceptMap := map[string]interface{}{
		"p2p_file_accept": true,
		"session_id":      offer.SessionID,
		"receiver_nick":   userNick,
		"ts":              time.Now().Unix(),
	}
	acceptJSON, _ := json.Marshal(acceptMap)
	paddedAccept, _ := padding.PadPayload(acceptJSON)
	senderPKBytes, _ := hex.DecodeString(offer.SenderPK)
	var encAccept string
	_ = c.WithPrivKey(func(priv []byte) error {
		encAccept, _ = crypto.AEADEncrypt(priv, senderPKBytes, string(paddedAccept), crypto.DefaultAEADDomain)
		return nil
	})
	acceptTags := [][]string{
		{"p", offer.SenderPK},
		{"file_signal", "accept"},
		{"session_id", offer.SessionID},
	}
	evAccept := c.CreateEvent(20004, encAccept, acceptTags)
	c.BroadcastEvent(evAccept)
	evAcceptDM := c.CreateEvent(4, encAccept, acceptTags)
	c.BroadcastEvent(evAcceptDM)

	return nil
}

func (c *NostrClient) CancelTransfer(sessionID string) {
	c.mu.Lock()
	var targetPK string
	for _, item := range c.TransfersList {
		if item.ID == sessionID {
			targetPK = item.PeerPK
			if item.Session != nil {
				item.Session.Cancel()
			}
			item.Status = p2pfile.StatusCancelled
			item.ErrorMsg = "Transfer cancelled"
			break
		}
	}
	if targetPK == "" {
		if recv := c.RelayReceivers[sessionID]; recv != nil && recv.Offer != nil {
			targetPK = recv.Offer.SenderPK
		} else if snd := c.RelaySenders[sessionID]; snd != nil && snd.Offer != nil {
			targetPK = snd.Offer.SenderPK
		}
	}
	if c.blossomUploadCancels != nil {
		if cancelFn, exists := c.blossomUploadCancels[sessionID]; exists {
			cancelFn()
			delete(c.blossomUploadCancels, sessionID)
		}
	}
	if c.ActiveFileTransfer != nil && c.ActiveFileTransfer.Offer != nil && c.ActiveFileTransfer.Offer.SessionID == sessionID {
		c.ActiveFileTransfer.Cancel()
		c.ActiveFileTransfer = nil
	}
	if c.IncomingFileOffer != nil && c.IncomingFileOffer.SessionID == sessionID {
		c.IncomingFileOffer = nil
	}
	if recv := c.RelayReceivers[sessionID]; recv != nil {
		recv.Cancel()
		delete(c.RelayReceivers, sessionID)
	}
	if snd := c.RelaySenders[sessionID]; snd != nil {
		snd.Cancel()
		delete(c.RelaySenders, sessionID)
	}
	c.LatestFileProgress = nil
	myNick := c.Nickname
	c.mu.Unlock()

	// Broadcast cancel signal to peer so they instantly abort and clear partial transfers
	if targetPK != "" && c.HasPrivKey() {
		cancelMap := map[string]interface{}{
			"p2p_file_cancel": true,
			"session_id":      sessionID,
			"sender_nick":     myNick,
			"reason":          "Transfer cancelled by user",
			"ts":              time.Now().Unix(),
		}
		if cancelJSON, err := json.Marshal(cancelMap); err == nil {
			paddedCancel, _ := padding.PadPayload(cancelJSON)
			if targetPKBytes, err := hex.DecodeString(targetPK); err == nil {
				var encCancel string
				var encErr error
				_ = c.WithPrivKey(func(priv []byte) error {
					encCancel, encErr = crypto.AEADEncrypt(priv, targetPKBytes, string(paddedCancel), crypto.DefaultAEADDomain)
					return encErr
				})
				if encErr == nil {
					tags := [][]string{
						{"p", targetPK},
						{"file_signal", "cancel"},
						{"session_id", sessionID},
					}
					evCancel := c.CreateEvent(20004, encCancel, tags)
					c.BroadcastEvent(evCancel)
					evCancelDM := c.CreateEvent(4, encCancel, tags)
					c.BroadcastEvent(evCancelDM)
				}
			}
		}
	}
	if c.Storage != nil {
		_ = c.Storage.UpdateFileTransferStatus(sessionID, p2pfile.StatusCancelled, 0, 0, 0, "", "Cancelled by user")
	}
	c.MarkSnapshotDirty()
}

func (c *NostrClient) RemoveTransfer(sessionID string) {
	c.mu.Lock()
	var updated []*p2pfile.FileTransferItem
	for _, item := range c.TransfersList {
		if item.ID == sessionID {
			if item.Session != nil {
				item.Session.Cancel()
			}
		} else {
			updated = append(updated, item)
		}
	}
	c.TransfersList = updated
	if c.ActiveFileTransfer != nil && c.ActiveFileTransfer.Offer != nil && c.ActiveFileTransfer.Offer.SessionID == sessionID {
		c.ActiveFileTransfer.Cancel()
		c.ActiveFileTransfer = nil
	}
	if c.IncomingFileOffer != nil && c.IncomingFileOffer.SessionID == sessionID {
		c.IncomingFileOffer = nil
	}
	if recv := c.RelayReceivers[sessionID]; recv != nil {
		recv.Cancel()
		delete(c.RelayReceivers, sessionID)
	}
	if snd := c.RelaySenders[sessionID]; snd != nil {
		snd.Cancel()
		delete(c.RelaySenders, sessionID)
	}
	c.mu.Unlock()
	if c.Storage != nil {
		_ = c.Storage.DeleteFileTransfer(sessionID)
	}
	c.MarkSnapshotDirty()
}

func (c *NostrClient) DeleteTransfer(sessionID string) error {
	c.RemoveTransfer(sessionID)
	return nil
}

func (c *NostrClient) GetTransfersJSON(dir string) string {
	var targetDir p2pfile.TransferDirection
	if strings.EqualFold(dir, "inbox") || strings.EqualFold(dir, "in") {
		targetDir = p2pfile.DirIncoming
	} else if strings.EqualFold(dir, "outbox") || strings.EqualFold(dir, "out") {
		targetDir = p2pfile.DirOutgoing
	}
	items := c.GetTransfers(targetDir)
	if items == nil {
		items = make([]*p2pfile.FileTransferItem, 0)
	}
	b, _ := json.Marshal(items)
	return string(b)
}

func (c *NostrClient) AcceptFileOffer() error {
	c.mu.Lock()
	offer := c.IncomingFileOffer
	if offer == nil {
		c.mu.Unlock()
		return errors.New("no incoming file offer")
	}
	sessID := offer.SessionID
	c.IncomingFileOffer = nil
	c.mu.Unlock()
	return c.AcceptTransfer(sessID)
}

func (c *NostrClient) RejectFileOffer() {
	c.mu.Lock()
	if c.IncomingFileOffer != nil {
		sessID := c.IncomingFileOffer.SessionID
		c.IncomingFileOffer = nil
		for _, it := range c.TransfersList {
			if it.ID == sessID && it.Status == p2pfile.StatusPending {
				it.Status = p2pfile.StatusCancelled
			}
		}
	}
	c.mu.Unlock()
}

func (c *NostrClient) GetIncomingFileOffer() *p2pfile.FileOffer {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.IncomingFileOffer
}

func (c *NostrClient) GetActiveFileProgress() *p2pfile.FileTransferProgress {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.LatestFileProgress
}

func (c *NostrClient) ClearActiveFileProgress() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.LatestFileProgress = nil
}

func (c *NostrClient) RetryTransfer(sessionID string) error {
	c.mu.Lock()
	cleanID := strings.TrimPrefix(sessionID, "file_sess_")
	var foundItem *p2pfile.FileTransferItem

	// 1. Match in TransfersList by sessionID, cleanID, or with file_sess_ prefix
	if cleanID != "" {
		for i := len(c.TransfersList) - 1; i >= 0; i-- {
			it := c.TransfersList[i]
			if it.ID == sessionID || it.ID == cleanID || strings.TrimPrefix(it.ID, "file_sess_") == cleanID || ("file_sess_"+it.ID) == sessionID {
				foundItem = it
				break
			}
		}
	}

	// 2. Search inside ChatThreads if sessionID was a message ID or event ID
	if foundItem == nil && sessionID != "" {
		for peerPK, thread := range c.ChatThreads {
			for _, m := range thread {
				if m == nil {
					continue
				}
				if m.ID == sessionID || m.ID == cleanID || ("file_sess_"+m.ID) == sessionID {
					filePath := ""
					if m.ImageAttachment != nil {
						if p, ok := m.ImageAttachment["path"].(string); ok && p != "" {
							filePath = p
						}
					}
					if filePath != "" {
						foundItem = &p2pfile.FileTransferItem{
							ID:        cleanID,
							Direction: p2pfile.DirOutgoing,
							PeerPK:    peerPK,
							FilePath:  filePath,
							FileName:  filepath.Base(filePath),
						}
						break
					}
				}
			}
			if foundItem != nil {
				break
			}
		}
	}

	// 3. Fallback: find the most recent transfer in TransfersList
	if foundItem == nil {
		for i := len(c.TransfersList) - 1; i >= 0; i-- {
			it := c.TransfersList[i]
			if it.Direction == p2pfile.DirIncoming || (it.Direction == p2pfile.DirOutgoing && it.FilePath != "") {
				foundItem = it
				break
			}
		}
	}

	// 4. Fallback: find the most recent outgoing attachment in active chat peer thread
	if foundItem == nil && c.ActiveChatPeerPK != "" {
		if thread, ok := c.ChatThreads[c.ActiveChatPeerPK]; ok {
			for i := len(thread) - 1; i >= 0; i-- {
				m := thread[i]
				if m != nil && m.ImageAttachment != nil {
					if p, ok := m.ImageAttachment["path"].(string); ok && p != "" {
						foundItem = &p2pfile.FileTransferItem{
							ID:        cleanID,
							Direction: p2pfile.DirOutgoing,
							PeerPK:    c.ActiveChatPeerPK,
							FilePath:  p,
							FileName:  filepath.Base(p),
						}
						break
					}
				}
			}
		}
	}
	c.mu.Unlock()

	if foundItem == nil {
		return errors.New("transfer session not found")
	}

	if foundItem.Direction == p2pfile.DirIncoming {
		if foundItem.Offer == nil {
			return errors.New("incoming offer data not found")
		}
		c.mu.Lock()
		recvSess := c.RelayReceivers[foundItem.Offer.SessionID]
		if recvSess == nil {
			recvSess = c.RelayReceivers[cleanID]
		}
		userNick := c.Nickname
		offer := foundItem.Offer
		onProg := func(p p2pfile.FileTransferProgress) {
			c.mu.Lock()
			c.LatestFileProgress = &p
			foundItem.BytesDone = p.BytesDone
			foundItem.Percent = p.Percent
			foundItem.Speed = p.SpeedBytesSec
			if p.IsComplete {
				foundItem.Status = p2pfile.StatusCompleted
				foundItem.SavedPath = p.SavedPath
			} else if p.IsError {
				foundItem.Status = p2pfile.StatusError
				foundItem.ErrorMsg = p.ErrorMsg
			}
			c.mu.Unlock()
			if p.IsComplete {
				c.SetStatus(fmt.Sprintf("🔔 Received file '%s'! Saved to %s/downloads/%s", p.FileName, userNick, p.FileName))
				go func() {
					completeMap := map[string]interface{}{
						"p2p_file_complete": true,
						"session_id":        offer.SessionID,
						"receiver_nick":     userNick,
						"sha256":            offer.SHA256,
					}
					completeJSON, _ := json.Marshal(completeMap)
					paddedComplete, _ := padding.PadPayload(completeJSON)
					senderPKBytes, _ := hex.DecodeString(offer.SenderPK)
					var encComplete string
					_ = c.WithPrivKey(func(priv []byte) error {
						encComplete, _ = crypto.AEADEncrypt(priv, senderPKBytes, string(paddedComplete), crypto.DefaultAEADDomain)
						return nil
					})
					tags := [][]string{
						{"p", offer.SenderPK},
						{"file_signal", "complete"},
						{"session_id", offer.SessionID},
					}
					evComp := c.CreateEvent(20004, encComplete, tags)
					c.BroadcastEvent(evComp)
					evCompDM := c.CreateEvent(4, encComplete, tags)
					c.BroadcastEvent(evCompDM)
				}()
			}
			if c.OnFileTransferProgress != nil {
				cb := c.OnFileTransferProgress
				go cb(&p)
			}
		}

		if recvSess == nil || recvSess.IsClosed() {
			var rErr error
			recvSess, rErr = p2pfile.NewRelayReceiverSession(offer, userNick, onProg)
			if rErr != nil {
				c.mu.Unlock()
				return fmt.Errorf("failed to resume file download: %w", rErr)
			}
			c.RelayReceivers[offer.SessionID] = recvSess
		} else {
			recvSess.RestartWatchdog()
		}

		missing := recvSess.GetMissingChunks()
		foundItem.Status = p2pfile.StatusTransferring
		foundItem.ErrorMsg = ""
		c.mu.Unlock()

		// Send retry request to sender via Nostr signaling
		retryMap := map[string]interface{}{
			"p2p_file_retry_request": true,
			"session_id":             offer.SessionID,
			"receiver_nick":          userNick,
			"missing_chunks":         missing,
			"ts":                     time.Now().Unix(),
		}
		retryJSON, _ := json.Marshal(retryMap)
		paddedRetry, _ := padding.PadPayload(retryJSON)
		senderPKBytes, _ := hex.DecodeString(offer.SenderPK)
		var encRetry string
		var encErr error
		_ = c.WithPrivKey(func(priv []byte) error {
			encRetry, encErr = crypto.AEADEncrypt(priv, senderPKBytes, string(paddedRetry), crypto.DefaultAEADDomain)
			return encErr
		})
		if encErr != nil {
			return fmt.Errorf("error encrypting resume request: %w", encErr)
		}
		tags := [][]string{
			{"p", offer.SenderPK},
			{"file_signal", "retry_request"},
			{"session_id", offer.SessionID},
		}
		evRetry := c.CreateEvent(20004, encRetry, tags)
		c.BroadcastEvent(evRetry)
		evRetryDM := c.CreateEvent(4, encRetry, tags)
		c.BroadcastEvent(evRetryDM)

		c.SetStatus(fmt.Sprintf("🔄 Requested resume from <%s> (missing %d chunks)...", foundItem.PeerNick, len(missing)))
		if c.OnFileTransferProgress != nil {
			cb := c.OnFileTransferProgress
			go cb(&p2pfile.FileTransferProgress{
				SessionID: foundItem.ID,
				FileName:  foundItem.FileName,
				FileSize:  foundItem.FileSize,
				Percent:   foundItem.Percent,
				BytesDone: foundItem.BytesDone,
				IsSender:  false,
			})
		}
		return nil
	}

	if (foundItem.Offer != nil && foundItem.Offer.Mode == "blossom") || foundItem.PeerPK == "" {
		ok, msg := c.RetryPendingMediaUpload(foundItem.ID)
		if !ok {
			return errors.New(msg)
		}
		return nil
	}

	if foundItem.FilePath == "" {
		return errors.New("source file for retry not specified")
	}

	if _, err := os.Stat(foundItem.FilePath); err != nil {
		return fmt.Errorf("source file unavailable: %w", err)
	}

	// Cancel old sender sessions if still lingering
	c.mu.Lock()
	if oldSender := c.RelaySenders[foundItem.ID]; oldSender != nil {
		oldSender.Cancel()
		delete(c.RelaySenders, foundItem.ID)
	}
	if cleanID != "" {
		if oldSender := c.RelaySenders[cleanID]; oldSender != nil {
			oldSender.Cancel()
			delete(c.RelaySenders, cleanID)
		}
	}
	c.mu.Unlock()

	msgText := ""
	if foundItem.Offer != nil {
		msgText = foundItem.Offer.Text
	}
	ok, msg := c.SendFileOffer(foundItem.PeerPK, foundItem.FilePath, msgText)
	if !ok {
		return errors.New(msg)
	}
	return nil
}

type BlossomPendingMeta struct {
	MsgID      string `json:"msg_id"`
	IsPrivate  bool   `json:"is_private"`
	TargetArea string `json:"target_area"`
	To         string `json:"to"`
	Subj       string `json:"subj"`
	Body       string `json:"body"`
	ReplyToID  string `json:"reply_to_id"`
	TargetPK   string `json:"target_pk"`
}

func (c *NostrClient) RetryPendingMediaUpload(sessionID string) (bool, string) {
	c.mu.Lock()
	cleanID := strings.TrimPrefix(sessionID, "file_sess_")
	var foundItem *p2pfile.FileTransferItem
	for i := len(c.TransfersList) - 1; i >= 0; i-- {
		it := c.TransfersList[i]
		if it.ID == sessionID || it.ID == cleanID || strings.TrimPrefix(it.ID, "file_sess_") == cleanID || ("file_sess_"+it.ID) == sessionID {
			foundItem = it
			break
		}
	}
	c.mu.Unlock()

	if foundItem == nil {
		return false, "Outgoing file session not found"
	}

	if foundItem.FilePath == "" {
		return false, "File path not specified"
	}

	if _, err := os.Stat(foundItem.FilePath); err != nil {
		c.mu.Lock()
		foundItem.Status = p2pfile.StatusError
		foundItem.ErrorMsg = "File not found on device"
		c.mu.Unlock()
		if c.Storage != nil {
			_ = c.Storage.UpdateFileTransferStatus(foundItem.ID, foundItem.Status, foundItem.BytesDone, foundItem.Percent, 0, foundItem.SavedPath, foundItem.ErrorMsg)
		}
		return false, "File not found on device"
	}

	activeUploadsMu.Lock()
	if activeUploadSessions[foundItem.ID] {
		activeUploadsMu.Unlock()
		return false, "Upload already in progress"
	}
	activeUploadSessions[foundItem.ID] = true
	activeUploadsMu.Unlock()
	defer func() {
		activeUploadsMu.Lock()
		delete(activeUploadSessions, foundItem.ID)
		activeUploadsMu.Unlock()
	}()

	fi, err := os.Stat(foundItem.FilePath)
	if err != nil {
		return false, fmt.Sprintf("File read error: %v", err)
	}

	c.mu.Lock()
	foundItem.Status = p2pfile.StatusTransferring
	foundItem.ErrorMsg = ""
	c.mu.Unlock()
	if c.Storage != nil {
		_ = c.Storage.UpdateFileTransferStatus(foundItem.ID, foundItem.Status, foundItem.BytesDone, foundItem.Percent, 0, foundItem.SavedPath, "")
	}

	startTime := time.Now()
	totalSize := fi.Size()

	onProg := func(uploaded, total int64) {
		elapsed := time.Since(startTime).Seconds()
		var speed int64
		if elapsed > 0 {
			speed = int64(float64(uploaded) / elapsed)
		}
		pct := 0
		if total > 0 {
			pct = int((uploaded * 100) / total)
		}
		if pct > 100 {
			pct = 100
		}
		prog := &p2pfile.FileTransferProgress{
			SessionID:     foundItem.ID,
			FileName:      foundItem.FileName,
			FileSize:      total,
			BytesDone:     uploaded,
			Percent:       pct,
			SpeedBytesSec: speed,
			IsSender:      true,
			IsComplete:    false,
			IsError:       false,
		}
		c.mu.Lock()
		c.LatestFileProgress = prog
		foundItem.BytesDone = uploaded
		foundItem.Percent = pct
		foundItem.Speed = speed
		c.mu.Unlock()
		if c.OnFileTransferProgress != nil {
			c.OnFileTransferProgress(prog)
		}
	}

	upTimeout := media.CalculateUploadTimeout(totalSize) * time.Duration(len(media.DefaultBlossomServers))
	ctx, cancel := context.WithTimeout(context.Background(), upTimeout)
	c.mu.Lock()
	if c.blossomUploadCancels == nil {
		c.blossomUploadCancels = make(map[string]context.CancelFunc)
	}
	c.blossomUploadCancels[foundItem.ID] = cancel
	foundItem.Status = p2pfile.StatusTransferring
	foundItem.ErrorMsg = ""
	c.mu.Unlock()

	var ref *media.MediaRef
	var upErr error
	_ = c.WithPrivKey(func(priv []byte) error {
		ref, upErr = media.UploadEncryptedMediaFile(ctx, c.TorMgr, "", foundItem.FilePath, foundItem.FileName, priv, hex.EncodeToString(c.PubKeyBytes), onProg)
		return upErr
	})

	c.mu.Lock()
	delete(c.blossomUploadCancels, foundItem.ID)
	c.mu.Unlock()
	cancel()

	if upErr != nil || ref == nil {
		isCancelled := errors.Is(upErr, context.Canceled) || (ctx.Err() == context.Canceled)
		errMsg := fmt.Sprintf("Upload error: %v", upErr)
		if isCancelled {
			errMsg = "Transfer cancelled by user"
		}
		c.mu.Lock()
		if isCancelled {
			foundItem.Status = p2pfile.StatusCancelled
		} else {
			foundItem.Status = p2pfile.StatusError
		}
		foundItem.ErrorMsg = errMsg
		c.mu.Unlock()
		if c.Storage != nil {
			_ = c.Storage.UpdateFileTransferStatus(foundItem.ID, foundItem.Status, foundItem.BytesDone, foundItem.Percent, 0, foundItem.SavedPath, errMsg)
		}
		return false, errMsg
	}

	mediaTags := [][]string{
		{"url", ref.URL},
		{"m", ref.MimeType},
		{"x", ref.OriginalX},
		{"size", fmt.Sprintf("%d", ref.Size)},
		{"name", foundItem.FileName},
	}

	c.mu.Lock()
	foundItem.Status = p2pfile.StatusCompleted
	foundItem.Percent = 100
	foundItem.BytesDone = totalSize
	foundItem.ErrorMsg = ""
	c.mu.Unlock()
	if c.Storage != nil {
		_ = c.Storage.UpdateFileTransferStatus(foundItem.ID, foundItem.Status, totalSize, 100, 0, foundItem.SavedPath, "")
	}

	var meta BlossomPendingMeta
	if foundItem.Offer != nil && foundItem.Offer.Text != "" {
		_ = json.Unmarshal([]byte(foundItem.Offer.Text), &meta)
	}
	if meta.MsgID == "" {
		meta.MsgID = fmt.Sprintf("pending_media_%s", foundItem.ID)
	}

	if meta.IsPrivate {
		_ = c.publishPendingPrivateMediaMessage(meta, mediaTags, foundItem.FilePath, foundItem.FileName)
	} else {
		_ = c.publishPendingEchoMediaMessage(meta, mediaTags, foundItem.FilePath, foundItem.FileName)
	}

	finalProg := &p2pfile.FileTransferProgress{
		SessionID:  foundItem.ID,
		FileName:   foundItem.FileName,
		FileSize:   totalSize,
		BytesDone:  totalSize,
		Percent:    100,
		IsSender:   true,
		IsComplete: true,
		IsError:    false,
	}
	c.mu.Lock()
	c.LatestFileProgress = finalProg
	c.mu.Unlock()
	if c.OnFileTransferProgress != nil {
		c.OnFileTransferProgress(finalProg)
	}

	c.SetStatus(fmt.Sprintf("✅ File '%s' and message sent successfully!", foundItem.FileName))
	return true, "File sent successfully"
}

func (c *NostrClient) publishPendingEchoMediaMessage(meta BlossomPendingMeta, mediaTags [][]string, filePath, fileName string) error {
	c.mu.RLock()
	myNick := c.Nickname
	c.mu.RUnlock()

	targetArea := meta.TargetArea
	actualTo := meta.To
	if actualTo == "" {
		actualTo = "All"
	}
	h := sha256.Sum256([]byte(fmt.Sprintf("%s_area_%s", c.NetworkKey, strings.ToLower(targetArea))))
	targetChannelID := hex.EncodeToString(h[:])

	tags := [][]string{
		{"e", targetChannelID, "", "root"},
		{"subject", meta.Subj},
		{"nick", myNick},
		{"area", targetArea},
		{"to", actualTo},
		{"t", c.NetworkKey},
	}
	if c.NetworkKey == models.BBS_NETWORK_TAG || c.NetworkKey == "" {
		tags = append(tags, []string{"t", models.BBS_NETWORK_TAG}, []string{"t", "nostr_bbs"})
	}
	tags = append(tags, []string{"t", targetArea}, []string{"t", strings.ToLower(targetArea)})
	if meta.ReplyToID != "" {
		tags = append(tags, []string{"e", meta.ReplyToID, "", "reply"})
	}
	if len(mediaTags) > 0 {
		tags = append(tags, mediaTags...)
	}

	ev := c.CreateEvent(42, meta.Body, tags)
	ev1 := c.CreateEvent(1, meta.Body, tags)

	c.RegisterPendingEvent(ev, ev.ID)
	c.RegisterPendingEvent(ev1, ev.ID)

	c.BroadcastEvent(ev)
	c.BroadcastEvent(ev1)

	c.mu.Lock()
	for _, m := range c.RawMessages {
		if m != nil && m.ID == meta.MsgID {
			m.ID = ev.ID
			m.Status = "sent"
			m.RawEventJSON = ev.ToJSON()
			if m.ImageAttachment != nil {
				delete(m.ImageAttachment, "pending_upload")
				if len(mediaTags) > 0 && len(mediaTags[0]) >= 2 {
					m.ImageAttachment["url"] = mediaTags[0][1]
				}
			}
		}
	}
	for _, m := range c.AreaRawMessages[targetArea] {
		if m != nil && m.ID == meta.MsgID {
			m.ID = ev.ID
			m.Status = "sent"
			m.RawEventJSON = ev.ToJSON()
			if m.ImageAttachment != nil {
				delete(m.ImageAttachment, "pending_upload")
				if len(mediaTags) > 0 && len(mediaTags[0]) >= 2 {
					m.ImageAttachment["url"] = mediaTags[0][1]
				}
			}
		}
	}
	if c.AreaThreadsMap[targetArea] != nil {
		for _, th := range c.AreaThreadsMap[targetArea] {
			if th != nil {
				for _, m := range th.GetMessagesUnsafe() {
					if m != nil && m.ID == meta.MsgID {
						m.ID = ev.ID
						m.Status = "sent"
						m.RawEventJSON = ev.ToJSON()
						if m.ImageAttachment != nil {
							delete(m.ImageAttachment, "pending_upload")
							if len(mediaTags) > 0 && len(mediaTags[0]) >= 2 {
								m.ImageAttachment["url"] = mediaTags[0][1]
							}
						}
					}
				}
			}
		}
	}
	c.mu.Unlock()

	if c.Storage != nil {
		_ = c.Storage.UpdateMessageStatus(meta.MsgID, "sent")
		_ = c.Storage.UpdateMessageEventID(meta.MsgID, ev.ID, ev.ToJSON())
	}
	return nil
}

func (c *NostrClient) publishPendingPrivateMediaMessage(meta BlossomPendingMeta, mediaTags [][]string, filePath, fileName string) error {
	c.mu.RLock()
	myNick := c.Nickname
	isGiftWrap := c.GiftWrapMode
	c.mu.RUnlock()

	targetPK := meta.TargetPK
	if targetPK == "" {
		targetPK = c.ResolveTargetPubkey(meta.To)
	}
	if targetPK == "" {
		return fmt.Errorf("recipient %s not found", meta.To)
	}

	targetPKBytes, _ := hex.DecodeString(targetPK)
	pMap := map[string]interface{}{
		"p2p_chat": true,
		"text":     meta.Body,
		"ts":       time.Now().Unix(),
	}
	if len(mediaTags) > 0 {
		pMap["media_tags"] = mediaTags
		if len(mediaTags[0]) >= 2 {
			pMap["media_url"] = mediaTags[0][1]
		}
		pMap["media_name"] = fileName
	}
	payloadText := meta.Body
	if b, err := json.Marshal(pMap); err == nil {
		payloadText = string(b)
	}

	var encBody string
	var encErr error
	_ = c.WithPrivKey(func(priv []byte) error {
		encBody, encErr = crypto.AEADEncrypt(priv, targetPKBytes, payloadText, crypto.DefaultAEADDomain)
		return encErr
	})
	if encErr != nil {
		return fmt.Errorf("encryption error: %w", encErr)
	}
	tags := [][]string{{"p", targetPK}, {"nick", myNick}, {"chat_thread", targetPK}}
	if strings.TrimSpace(meta.Subj) != "" {
		tags = append(tags, []string{"subject", strings.TrimSpace(meta.Subj)})
	}
	if len(mediaTags) > 0 {
		tags = append(tags, mediaTags...)
	}

	var evToSend *models.Event
	if isGiftWrap {
		var giftWrapEv *models.Event
		var wErr error
		_ = c.WithPrivKey(func(priv []byte) error {
			giftWrapEv, wErr = crypto.WrapGift(priv, targetPKBytes, models.KIND_RUMOR, payloadText, tags)
			return wErr
		})
		if wErr == nil {
			evToSend = giftWrapEv
			ev4 := c.CreateEvent(4, encBody, tags)
			c.RegisterPendingEvent(evToSend, meta.MsgID)
			c.RegisterPendingEvent(ev4, meta.MsgID)
			c.BroadcastEvent(giftWrapEv)
			c.BroadcastEvent(ev4)
		}
	} else {
		ev := c.CreateEvent(4, encBody, tags)
		evToSend = ev
		c.RegisterPendingEvent(ev, meta.MsgID)
		c.BroadcastEvent(ev)
	}

	newID := meta.MsgID
	rawJSON := ""
	if evToSend != nil {
		newID = evToSend.ID
		rawJSON = evToSend.ToJSON()
	}

	c.mu.Lock()
	if c.ChatThreads[targetPK] != nil {
		for _, m := range c.ChatThreads[targetPK] {
			if m != nil && m.ID == meta.MsgID {
				m.ID = newID
				m.Status = "sent"
				m.RawEventJSON = rawJSON
				if m.ImageAttachment != nil {
					delete(m.ImageAttachment, "pending_upload")
					if len(mediaTags) > 0 && len(mediaTags[0]) >= 2 {
						m.ImageAttachment["url"] = mediaTags[0][1]
					}
				}
			}
		}
	}
	for _, m := range c.RawMessages {
		if m != nil && m.ID == meta.MsgID {
			m.ID = newID
			m.Status = "sent"
			m.RawEventJSON = rawJSON
			if m.ImageAttachment != nil {
				delete(m.ImageAttachment, "pending_upload")
				if len(mediaTags) > 0 && len(mediaTags[0]) >= 2 {
					m.ImageAttachment["url"] = mediaTags[0][1]
				}
			}
		}
	}
	c.mu.Unlock()

	if c.Storage != nil {
		_ = c.Storage.UpdateMessageStatus(meta.MsgID, "sent")
		if newID != meta.MsgID {
			_ = c.Storage.UpdateMessageEventID(meta.MsgID, newID, rawJSON)
		}
	}
	return nil
}
