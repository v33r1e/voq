package core

import (
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"nostr_bbs/pkg/media"
)

// AcceptFileOffer accepts a pending incoming file offer.
func (e *Engine) AcceptFileOffer(sessionID string) error {
	e.mu.RLock()
	c := e.client
	e.mu.RUnlock()

	if c == nil {
		return errors.New("client not ready")
	}

	if sessionID != "" {
		return c.AcceptTransfer(sessionID)
	}
	return c.AcceptFileOffer()
}

// RejectFileOffer rejects a pending incoming file offer.
func (e *Engine) RejectFileOffer(sessionID string) error {
	e.mu.RLock()
	c := e.client
	e.mu.RUnlock()

	if c == nil {
		return errors.New("client not ready")
	}

	if sessionID != "" {
		c.CancelTransfer(sessionID)
	} else {
		c.RejectFileOffer()
	}
	return nil
}

// CancelTransfer cancels an ongoing file transfer.
func (e *Engine) CancelTransfer(sessionID string) error {
	e.mu.Lock()
	c := e.client
	e.mu.Unlock()

	if c == nil {
		return errors.New("client not ready")
	}

	if sessionID != "" {
		c.CancelTransfer(sessionID)
	} else {
		c.RejectFileOffer()
	}
	return nil
}

// RetryTransfer retries a failed file transfer.
func (e *Engine) RetryTransfer(sessionID string) error {
	e.mu.Lock()
	c := e.client
	e.mu.Unlock()

	if c == nil {
		return errors.New("client not ready")
	}

	return c.RetryTransfer(sessionID)
}

// DeleteTransfer removes a transfer item from memory and persistent SQLite database.
func (e *Engine) DeleteTransfer(sessionID string) error {
	e.mu.Lock()
	c := e.client
	e.mu.Unlock()

	if c == nil {
		return errors.New("client not ready")
	}

	return c.DeleteTransfer(sessionID)
}

// GetFileTransfersJSON returns transfers for the given direction ("inbox", "outbox", or "") as a JSON array string.
func (e *Engine) GetFileTransfersJSON(direction string) string {
	e.mu.RLock()
	c := e.client
	e.mu.RUnlock()

	if c == nil {
		return "[]"
	}

	return c.GetTransfersJSON(direction)
}

// ClearActiveFileProgress clears active file transfer progress indicator.
func (e *Engine) ClearActiveFileProgress() {
	e.mu.Lock()
	c := e.client
	e.mu.Unlock()

	if c != nil {
		c.ClearActiveFileProgress()
	}
}

// GetActiveFileProgress returns the active file transfer progress or nil.
func (e *Engine) GetActiveFileProgress() *FileTransferProgressItem {
	e.mu.RLock()
	c := e.client
	e.mu.RUnlock()

	if c == nil {
		return nil
	}
	p := c.GetActiveFileProgress()
	if p == nil {
		return nil
	}
	return &FileTransferProgressItem{
		SessionID:     p.SessionID,
		FileName:      p.FileName,
		FileSize:      p.FileSize,
		BytesDone:     p.BytesDone,
		Percent:       p.Percent,
		SpeedBytesSec: p.SpeedBytesSec,
		IsComplete:    p.IsComplete,
		IsError:       p.IsError,
		ErrorMsg:      p.ErrorMsg,
		SavedPath:     p.SavedPath,
		IsSender:      p.IsSender,
	}
}

// GetActiveFileProgressJSON returns active file transfer progress in JSON format.
func (e *Engine) GetActiveFileProgressJSON() string {
	p := e.GetActiveFileProgress()
	if p == nil {
		return ""
	}
	b, _ := json.Marshal(p)
	return string(b)
}

// GetIncomingFileOffer returns the current incoming file offer or nil.
func (e *Engine) GetIncomingFileOffer() *IncomingFileOfferItem {
	e.mu.RLock()
	defer e.mu.RUnlock()

	if e.client == nil {
		return nil
	}
	offer := e.client.GetIncomingFileOffer()
	if offer == nil {
		return nil
	}

	senderNick := offer.SenderNick
	if senderNick == "" || len(senderNick) == 64 || strings.HasPrefix(senderNick, "npub1") {
		if r := e.client.ResolveNick(offer.SenderPK); r != "" {
			senderNick = r
		}
	}

	return &IncomingFileOfferItem{
		SessionID:  offer.SessionID,
		FileName:   offer.FileName,
		FileSize:   offer.FileSize,
		SenderNick: senderNick,
		SenderPK:   offer.SenderPK,
		SenderNpub: e.client.GetNpubForPK(offer.SenderPK),
		Text:       offer.Text,
	}
}

// GetIncomingFileOfferJSON returns the current incoming file offer as a JSON string.
func (e *Engine) GetIncomingFileOfferJSON() string {
	offer := e.GetIncomingFileOffer()
	if offer == nil {
		return ""
	}
	b, _ := json.Marshal(offer)
	return string(b)
}

// SendP2PFile initiates a direct P2P file transfer.
func (e *Engine) SendP2PFile(targetPK, filePath, msgText string) error {
	e.mu.RLock()
	defer e.mu.RUnlock()

	if e.client == nil {
		return errors.New("client not ready")
	}

	ok, msg := e.client.SendFileOffer(targetPK, filePath, msgText)
	if !ok {
		return errors.New(msg)
	}
	return nil
}

// SaveAttachment extracts and saves an attachment from a message to disk.
func (e *Engine) SaveAttachment(msgID, customDestDir string, onSuccess func(destPath, fileName string) string) string {
	return e.SaveAttachmentWithConfirm(msgID, customDestDir, false, onSuccess)
}

// SaveAttachmentWithConfirm extracts and saves an attachment from a message to disk.
// When confirmLarge is true, files exceeding the platform default manual-decryption
// limit (256 MiB Desktop / 64 MiB Android) are allowed up to the absolute ceiling.
func (e *Engine) SaveAttachmentWithConfirm(msgID, customDestDir string, confirmLarge bool, onSuccess func(destPath, fileName string) string) string {
	e.mu.RLock()
	c := e.client
	dataDir := e.dataDir
	e.mu.RUnlock()

	if c == nil {
		return `{"ok": false, "error": "client not ready"}`
	}

	foundMsg := c.FindMessageByID(msgID)
	if foundMsg == nil {
		return `{"ok": false, "error": "message not found"}`
	}

	allowDirect := true
	if c.TorMgr != nil {
		if c.TorMgr.IsStrictTorOnly() {
			allowDirect = false
		} else {
			allowDirect = c.TorMgr.IsDirectFallbackAllowed() || !c.TorMgr.IsTorRunning
		}
	}

	onComplete := func(savedPath, fName string) string {
		absDest, _ := filepath.Abs(savedPath)
		if foundMsg.ImageAttachment == nil {
			foundMsg.ImageAttachment = make(map[string]interface{})
		}
		foundMsg.ImageAttachment["path"] = absDest
		if fName != "" {
			foundMsg.ImageAttachment["name"] = fName
		} else {
			foundMsg.ImageAttachment["name"] = filepath.Base(savedPath)
		}
		if c.Storage != nil {
			_ = c.Storage.UpdateMessageAttachmentPath(c.Storage.ProfileName, foundMsg.ID, absDest)
		}
		if onSuccess != nil {
			return onSuccess(absDest, fName)
		}
		res := map[string]interface{}{
			"ok":       true,
			"path":     absDest,
			"filename": filepath.Base(savedPath),
			"message":  fmt.Sprintf("File saved: %s", absDest),
		}
		b, _ := json.Marshal(res)
		return string(b)
	}

	formatMediaErr := func(err error) string {
		if errors.Is(err, media.ErrMediaSizeConfirmationRequired) {
			res := map[string]interface{}{
				"ok":                  false,
				"needs_large_confirm": true,
				"error":               "MEDIA_SIZE_CONFIRMATION_REQUIRED: " + err.Error(),
			}
			b, _ := json.Marshal(res)
			return string(b)
		}
		if errors.Is(err, media.ErrBlossomBlocked) {
			var fSize int64
			if foundMsg.MediaAttachment != nil {
				fSize = foundMsg.MediaAttachment.Size
			}
			canRequestRelay := foundMsg.IsE2E && !foundMsg.IsGroupChat && fSize <= media.MaxRelayMediaBytes
			res := map[string]interface{}{
				"ok":                false,
				"blossom_blocked":   true,
				"can_request_relay": canRequestRelay,
				"file_size":         fSize,
				"error":             err.Error(),
			}
			b, _ := json.Marshal(res)
			return string(b)
		}
		return fmt.Sprintf(`{"ok": false, "error": %q}`, err.Error())
	}

	// 1. FAST PATH: Check if file already exists locally in message attachment or downloads/
	var localFileName string
	if foundMsg.MediaAttachment != nil && foundMsg.MediaAttachment.FileName != "" {
		localFileName = foundMsg.MediaAttachment.FileName
	}
	if localFileName == "" && foundMsg.ImageAttachment != nil {
		if n, ok := foundMsg.ImageAttachment["name"].(string); ok && n != "" {
			localFileName = n
		}
	}
	if foundMsg.ImageAttachment != nil {
		if p, ok := foundMsg.ImageAttachment["path"].(string); ok && p != "" {
			if fi, err := os.Stat(p); err == nil && fi.Size() > 0 {
				return onComplete(p, localFileName)
			}
		}
	}

	userNick := c.Nickname
	if userNick == "" {
		userNick = "user"
	}
	if localFileName != "" {
		possiblePaths := []string{
			filepath.Join(userNick, "downloads", localFileName),
			filepath.Join("downloads", userNick, localFileName),
			filepath.Join("downloads", localFileName),
		}
		if c.Storage != nil && c.Storage.DataDir != "" {
			possiblePaths = append(possiblePaths,
				filepath.Join(c.Storage.DataDir, "downloads", localFileName),
				filepath.Join(c.Storage.DataDir, localFileName),
			)
		}
		for _, p := range possiblePaths {
			if fi, err := os.Stat(p); err == nil && fi.Size() > 0 {
				return onComplete(p, localFileName)
			}
		}
	}

	isGroupOrEcho := foundMsg.IsGroupChat || strings.EqualFold(foundMsg.Type, "ECHOMAIL")

	// 2. Blossom or Nostr-relay encrypted media attachment
	if foundMsg.MediaAttachment != nil && foundMsg.MediaAttachment.URL != "" {
		savedPath, err := c.DownloadAndDecryptMediaWithConfirm(foundMsg.MediaAttachment.URL, allowDirect, confirmLarge, foundMsg.FromPK, isGroupOrEcho)
		if err != nil {
			return formatMediaErr(err)
		}
		return onComplete(savedPath, foundMsg.MediaAttachment.FileName)
	}

	// 2. Check if tags contain a Blossom or Nostr-relay media URL
	if foundMsg.Tags != nil {
		for _, t := range foundMsg.Tags {
			if len(t) >= 2 && (t[0] == "url" || t[0] == "attachment" || t[0] == "image" || t[0] == "imeta") && media.IsAnyEncryptedMediaURL(t[1]) {
				savedPath, err := c.DownloadAndDecryptMediaWithConfirm(t[1], allowDirect, confirmLarge, foundMsg.FromPK, isGroupOrEcho)
				if err == nil && savedPath != "" {
					fName := ""
					if len(t) >= 3 && t[2] != "" {
						fName = strings.TrimPrefix(t[2], "name:")
					}
					return onComplete(savedPath, fName)
				}
				if errors.Is(err, media.ErrMediaSizeConfirmationRequired) || errors.Is(err, media.ErrBlossomBlocked) {
					return formatMediaErr(err)
				}
			}
		}
	}

	// 3. Check if body contains a Blossom or Nostr-relay media URL
	for _, word := range strings.Fields(foundMsg.Body) {
		if media.IsAnyEncryptedMediaURL(word) {
			savedPath, err := c.DownloadAndDecryptMediaWithConfirm(word, allowDirect, confirmLarge, foundMsg.FromPK, isGroupOrEcho)
			if err == nil && savedPath != "" {
				return onComplete(savedPath, "")
			}
			if errors.Is(err, media.ErrMediaSizeConfirmationRequired) || errors.Is(err, media.ErrBlossomBlocked) {
				return formatMediaErr(err)
			}
		}
	}

	// 4. Check if this is a P2P file session transfer offer
	if strings.HasPrefix(foundMsg.ID, "file_sess_") || strings.Contains(foundMsg.Type, "FILE") || strings.Contains(foundMsg.Body, "📁 File:") || strings.Contains(foundMsg.Body, "🎬 Video:") {
		sessID := strings.TrimPrefix(foundMsg.ID, "file_sess_")
		if sessID != "" {
			err := c.AcceptTransfer(sessID)
			if err == nil {
				userNick := c.Nickname
				if userNick == "" {
					userNick = "user"
				}
				expectedPath := filepath.Join(userNick, "downloads", fmt.Sprintf("session_%s.bin", sessID))
				absDest, _ := filepath.Abs(expectedPath)
				res := map[string]interface{}{
					"ok":          true,
					"in_progress": true,
					"path":        absDest,
					"message":     "File transfer started via Nostr relays...",
				}
				b, _ := json.Marshal(res)
				return string(b)
			}
		}
	}

	var rawBytes []byte
	var fileName string

	hasAtt, attName, imgURL, attPath := ExtractImageAndAttachment(foundMsg)
	if fileName == "" && attName != "" {
		fileName = attName
	}

	// 1. Check local attPath directly or inside attachments directory
	if hasAtt && attPath != "" {
		if data, err := os.ReadFile(attPath); err == nil && len(data) > 0 {
			rawBytes = data
			if fileName == "" {
				fileName = filepath.Base(attPath)
			}
		}
	}

	if len(rawBytes) == 0 && hasAtt && fileName != "" {
		candPaths := []string{
			filepath.Join(dataDir, "attachments", fileName),
			filepath.Join(dataDir, fileName),
		}
		if attPath != "" {
			candPaths = append(candPaths, filepath.Join(dataDir, "attachments", filepath.Base(attPath)))
		}
		for _, cp := range candPaths {
			if data, err := os.ReadFile(cp); err == nil && len(data) > 0 {
				rawBytes = data
				break
			}
		}
	}

	// 2. Check ImageAttachment raw_bytes or data directly
	if len(rawBytes) == 0 && foundMsg != nil && foundMsg.ImageAttachment != nil {
		if p, ok := foundMsg.ImageAttachment["path"].(string); ok && p != "" {
			if data, err := os.ReadFile(p); err == nil && len(data) > 0 {
				rawBytes = data
				if fileName == "" {
					fileName = filepath.Base(p)
				}
			}
		}
		if len(rawBytes) == 0 {
			if rb, ok := foundMsg.ImageAttachment["raw_bytes"].([]byte); ok && len(rb) > 0 {
				rawBytes = rb
			}
		}
		if len(rawBytes) == 0 {
			if d, ok := foundMsg.ImageAttachment["data"].(string); ok && d != "" {
				if strings.Contains(d, "base64,") {
					parts := strings.SplitN(d, "base64,", 2)
					if len(parts) == 2 {
						rawBytes, _ = base64.StdEncoding.DecodeString(parts[1])
					}
				} else {
					rawBytes, _ = base64.StdEncoding.DecodeString(d)
				}
			}
		}
	}

	// 3. Check imgURL data URI
	if len(rawBytes) == 0 && imgURL != "" {
		if strings.HasPrefix(imgURL, "data:") {
			parts := strings.Split(imgURL, ",")
			if len(parts) == 2 {
				decoded, err := base64.StdEncoding.DecodeString(parts[1])
				if err == nil && len(decoded) > 0 {
					rawBytes = decoded
					if fileName == "" {
						fileName = "image.jpg"
					}
				}
			}
		} else {
			decoded, err := base64.StdEncoding.DecodeString(imgURL)
			if err == nil && len(decoded) > 0 {
				rawBytes = decoded
				if fileName == "" {
					fileName = "image.jpg"
				}
			}
		}
	}

	if len(rawBytes) == 0 {
		return `{"ok": false, "error": "no attachment data in this message"}`
	}

	if fileName == "" {
		fileName = fmt.Sprintf("attachment_%s.bin", foundMsg.ID[:minInt(8, len(foundMsg.ID))])
	}

	downloadDir := customDestDir
	if downloadDir == "" {
		downloadDir = filepath.Join(dataDir, "downloads")
	}
	_ = os.MkdirAll(downloadDir, 0755)

	destPath := filepath.Join(downloadDir, fileName)
	if _, err := os.Stat(destPath); err == nil {
		ext := filepath.Ext(fileName)
		base := strings.TrimSuffix(fileName, ext)
		destPath = filepath.Join(downloadDir, fmt.Sprintf("%s_%d%s", base, time.Now().Unix()%10000, ext))
	}

	err := os.WriteFile(destPath, rawBytes, 0644)
	if err != nil {
		return fmt.Sprintf(`{"ok": false, "error": "file write error: %s"}`, err.Error())
	}

	return onComplete(destPath, fileName)
}

// DownloadMedia downloads and decrypts an external Blossom NIP-94 media attachment via Tor (or direct fallback).
func (e *Engine) DownloadMedia(mediaURL string, allowDirect bool) (string, error) {
	return e.DownloadMediaWithConfirm(mediaURL, allowDirect, false)
}

// DownloadMediaWithConfirm downloads and decrypts an external media attachment, allowing explicit
// user confirmation to override the platform default whole-file decryption limit.
func (e *Engine) DownloadMediaWithConfirm(mediaURL string, allowDirect bool, confirmLarge bool) (string, error) {
	e.mu.RLock()
	c := e.client
	e.mu.RUnlock()

	if c == nil {
		return "", errors.New("client not connected")
	}

	return c.DownloadAndDecryptMediaWithConfirm(mediaURL, allowDirect, confirmLarge, "", false)
}

// UploadMedia encrypts and uploads a file to Blossom/media server.
func (e *Engine) UploadMedia(filePath string) (string, error) {
	e.mu.RLock()
	c := e.client
	e.mu.RUnlock()

	if c == nil {
		return "", errors.New("client not connected")
	}

	fi, err := os.Stat(filePath)
	if err != nil {
		return "", fmt.Errorf("failed to stat file: %w", err)
	}

	fileName := filepath.Base(filePath)
	upTimeout := media.CalculateUploadTimeout(fi.Size()) * time.Duration(len(media.DefaultBlossomServers))
	ctx, cancel := context.WithTimeout(context.Background(), upTimeout)
	defer cancel()

	pubKeyHex := hex.EncodeToString(c.PubKeyBytes)
	var ref *media.MediaRef
	err = c.WithPrivKey(func(priv []byte) error {
		var upErr error
		ref, upErr = media.UploadEncryptedMediaFile(ctx, c.TorMgr, "", filePath, fileName, priv, pubKeyHex, nil)
		return upErr
	})
	if err != nil {
		return "", err
	}
	return ref.URL, nil
}

// CheckBlossomAvailabilityJSON probes configured Blossom servers and returns a JSON report
// with status ("reachable", "degraded", "blocked"), reachable_count, total_count, and per-server probes.
func (e *Engine) CheckBlossomAvailabilityJSON() string {
	e.mu.RLock()
	c := e.client
	e.mu.RUnlock()

	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()

	var rep *media.BlossomAvailabilityReport
	if c != nil {
		rep = c.CheckBlossomAvailability(ctx)
	} else {
		rep = media.CheckBlossomAvailability(ctx, nil, nil)
	}
	b, _ := json.Marshal(rep)
	return string(b)
}

func (e *Engine) mediaTransportModePath() string {
	e.mu.RLock()
	dir := e.dataDir
	e.mu.RUnlock()
	if dir == "" {
		return ""
	}
	return filepath.Join(dir, "media_transport_mode.json")
}

// GetMediaTransportMode returns the persisted media transport mode ("auto" or "relay_only").
func (e *Engine) GetMediaTransportMode() string {
	e.mu.RLock()
	c := e.client
	e.mu.RUnlock()
	if p := e.mediaTransportModePath(); p != "" {
		if raw, err := os.ReadFile(p); err == nil {
			var cfg struct {
				Mode string `json:"mode"`
			}
			if json.Unmarshal(raw, &cfg) == nil && cfg.Mode != "" {
				if c != nil {
					c.SetMediaTransportMode(cfg.Mode)
				}
				return cfg.Mode
			}
		}
	}
	if c != nil {
		return c.GetMediaTransportMode()
	}
	return "auto"
}

// SetMediaTransportMode updates and persists the media transport mode ("auto" or "relay_only").
func (e *Engine) SetMediaTransportMode(mode string) error {
	norm := "auto"
	if strings.EqualFold(strings.TrimSpace(mode), "relay_only") {
		norm = "relay_only"
	}
	e.mu.RLock()
	c := e.client
	e.mu.RUnlock()
	if c != nil {
		c.SetMediaTransportMode(norm)
	}
	if p := e.mediaTransportModePath(); p != "" {
		_ = os.MkdirAll(filepath.Dir(p), 0700)
		b, _ := json.Marshal(map[string]string{"mode": norm})
		if err := os.WriteFile(p, b, 0600); err != nil {
			return err
		}
	}
	return nil
}

// RequestMediaViaRelays sends an authenticated E2E request to the sender of msgID
// asking them to re-publish the <= 50 MiB attachment via Kind 30101 Nostr relay chunks.
func (e *Engine) RequestMediaViaRelays(msgID string) error {
	e.mu.RLock()
	c := e.client
	e.mu.RUnlock()
	if c == nil {
		return errors.New("client not ready")
	}
	return c.RequestMediaViaRelays(msgID)
}


