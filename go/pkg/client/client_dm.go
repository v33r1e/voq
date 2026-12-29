package client

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	_ "golang.org/x/image/bmp"
	_ "golang.org/x/image/tiff"
	_ "golang.org/x/image/webp"
	"image"
	_ "image/gif"
	"image/jpeg"
	_ "image/png"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"nostr_bbs/pkg/clock"
	"nostr_bbs/pkg/crypto"
	"nostr_bbs/pkg/crypto/padding"
	"nostr_bbs/pkg/crypto/ratchet"
	"nostr_bbs/pkg/logger"
	"nostr_bbs/pkg/media"
	"nostr_bbs/pkg/models"
	"nostr_bbs/pkg/p2pfile"
	"nostr_bbs/pkg/tor"
	"nostr_bbs/pkg/storage"
)

// MaxInlineImageBytes defines maximum compressed inline image size in bytes so
// inline image previews and Gift Wrap envelopes stay strictly under the ~16 KiB DPI cutoff.
const MaxInlineImageBytes = 5500

// MaxGiftWrapWireBytes defines the maximum marshaled Nostr ["EVENT", giftWrap] wire size
// (< 15 KiB = 15360 bytes) for DM image/preview envelopes so even triple-hybrid PQC Gift Wraps
// slip safely under ~16 KiB per-connection DPI throttling.
const MaxGiftWrapWireBytes = 15200

func CompressImageAttachment(raw []byte, ext string) ([]byte, string) {
	return CompressImageAttachmentToBudget(raw, ext, MaxInlineImageBytes)
}

func CompressImageAttachmentToBudget(raw []byte, ext string, maxBytes int) ([]byte, string) {
	if maxBytes <= 0 {
		maxBytes = MaxInlineImageBytes
	}
	mime := "application/octet-stream"
	extClean := strings.ToLower(ext)
	ct := http.DetectContentType(raw)
	isImg := strings.HasPrefix(ct, "image/") || extClean == ".jpg" || extClean == ".jpeg" || extClean == ".png" || extClean == ".webp" || extClean == ".gif" || extClean == ".bmp" || extClean == ".svg" || extClean == ".ico" || extClean == ".tiff" || extClean == ".tif"
	if !isImg {
		return raw, mime
	}
	mime = "image/jpeg"
	if strings.HasPrefix(ct, "image/") {
		mime = ct
	} else if extClean == ".png" {
		mime = "image/png"
	} else if extClean == ".gif" {
		mime = "image/gif"
	} else if extClean == ".svg" {
		mime = "image/svg+xml"
	}

	// Fast path: if image already fits under maxBytes, return directly!
	if len(raw) <= maxBytes {
		return raw, mime
	}

	// Decode and downscale image so payload fits strictly within maxBytes
	img, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		if len(raw) <= maxBytes {
			return raw, mime
		}
		return nil, mime
	}

	bounds := img.Bounds()
	w, h := bounds.Dx(), bounds.Dy()
	if w <= 0 || h <= 0 {
		return nil, mime
	}

	orientation := media.GetExifOrientation(raw)

	resizeImage := func(maxDim int) image.Image {
		var dst image.Image = img
		if w > maxDim || h > maxDim {
			var newW, newH int
			if w > h {
				newW = maxDim
				newH = int(float64(h) * float64(maxDim) / float64(w))
			} else {
				newH = maxDim
				newW = int(float64(w) * float64(maxDim) / float64(h))
			}
			if newW <= 0 {
				newW = 1
			}
			if newH <= 0 {
				newH = 1
			}

			rgba := image.NewRGBA(image.Rect(0, 0, newW, newH))
			for y := 0; y < newH; y++ {
				srcY := bounds.Min.Y + int(float64(y)*float64(h)/float64(newH))
				for x := 0; x < newW; x++ {
					srcX := bounds.Min.X + int(float64(x)*float64(w)/float64(newW))
					rgba.Set(x, y, img.At(srcX, srcY))
				}
			}
			dst = rgba
		}
		if orientation > 1 && orientation <= 8 {
			dst = media.ApplyExifOrientation(dst, orientation)
		}
		return dst
	}

	// Multi-pass downscaling from 400px down to 64px until JPEG fits maxBytes
	for _, maxDim := range []int{400, 300, 220, 160, 128, 96, 72, 64} {
		dst := resizeImage(maxDim)
		for quality := 75; quality >= 15; quality -= 15 {
			var buf bytes.Buffer
			if err := jpeg.Encode(&buf, dst, &jpeg.Options{Quality: quality}); err == nil && buf.Len() > 0 {
				if buf.Len() <= maxBytes {
					return buf.Bytes(), "image/jpeg"
				}
			}
		}
	}

	// Fallback to minimal preview resolutions (48px, 32px) and low quality down to 5
	for _, minDim := range []int{48, 32} {
		dst := resizeImage(minDim)
		for q := 20; q >= 5; q -= 5 {
			var buf bytes.Buffer
			if err := jpeg.Encode(&buf, dst, &jpeg.Options{Quality: q}); err == nil && buf.Len() > 0 {
				if buf.Len() <= maxBytes {
					return buf.Bytes(), "image/jpeg"
				}
			}
		}
	}

	if len(raw) <= maxBytes {
		return raw, mime
	}
	return nil, mime
}

// estimateGiftWrapWireBytes calculates a conservative upper bound for the marshaled
// ["EVENT", giftWrap] Nostr wire frame given the plaintext pMap length, rumorTags JSON length,
// and active encryption layers (classical, ML-KEM-768, HQC-128, Double Ratchet, NIP-40 expiration).
func estimateGiftWrapWireBytes(payloadLen, rumorTagsJSONLen int, useRatchet, isPQC, hasPQ2, isEphemeral bool) int {
	rumorContentLen := payloadLen
	if useRatchet {
		paddedLen := padding.TargetBucketSize(payloadLen)
		// AES-GCM (+28 B) -> base64 (4/3x) + RatchetPayload JSON header (~130 B)
		rumorContentLen = ((paddedLen+28+2)/3)*4 + 130
	}
	// Rumor JSON: pubkey/created_at/kind/tags/content + JSON quote escaping overhead (~200 B)
	rumorJSONLen := rumorContentLen + rumorTagsJSONLen + 200
	// Seal content = base64(GCM(rumorJSON))
	encRumorLen := ((rumorJSONLen + 28 + 2) / 3) * 4
	// Seal JSON (~350 B overhead for id/pubkey/created_at/kind/tags/sig)
	sealJSONLen := encRumorLen + 350
	// GiftWrap content = base64(GCM(sealJSON))
	encSealLen := ((sealJSONLen + 28 + 2) / 3) * 4
	// Outer ["EVENT", giftWrap] JSON fields + ["p", ...] (~390 B)
	outerLen := encSealLen + 390
	if isPQC {
		outerLen += 2195 // ["pq_ct","<2176 hex>"]
		if hasPQ2 {
			outerLen += 5945 // ["pq2_ct","hqc-128-v5","<5912 b64>"]
		}
	}
	if isEphemeral {
		outerLen += 40 // ["expiration","<ts>"]
	}
	return outerLen
}

// maxPayloadBytesForGiftWrap returns the largest pMap JSON byte length whose wrapped
// ["EVENT", giftWrap] frame fits strictly under MaxGiftWrapWireBytes.
func maxPayloadBytesForGiftWrap(rumorTagsJSONLen int, useRatchet, isPQC, hasPQ2, isEphemeral bool) int {
	const safetyTarget = MaxGiftWrapWireBytes - 100
	// Binary search over [0, 12000] using estimateGiftWrapWireBytes (monotonically non-decreasing).
	lo, hi := 0, 12000
	best := -1
	for lo <= hi {
		mid := (lo + hi) / 2
		if estimateGiftWrapWireBytes(mid, rumorTagsJSONLen, useRatchet, isPQC, hasPQ2, isEphemeral) <= safetyTarget {
			best = mid
			lo = mid + 1
		} else {
			hi = mid - 1
		}
	}
	return best
}

func (c *NostrClient) SetActiveChatPeer(pk string) {
	lower := strings.ToLower(pk)
	c.mu.RLock()
	unchanged := c.ActiveChatPeerPK == lower
	c.mu.RUnlock()
	if unchanged {
		return
	}
	c.mu.Lock()
	c.ActiveChatPeerPK = lower
	c.mu.Unlock()
}

func (c *NostrClient) GetIncomingChatRequest() map[string]string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.IncomingChatReq
}

func (c *NostrClient) ClearIncomingChatRequest() {
	c.mu.Lock()
	c.IncomingChatReq = nil
	c.IncomingDM = nil
	c.MarkSnapshotDirty()
	c.mu.Unlock()
}

func (c *NostrClient) GetIncomingDMNotification() *models.IncomingDMNotification {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.IncomingDM
}

func (c *NostrClient) ClearIncomingDMNotification() {
	c.mu.RLock()
	nothingToClear := c.IncomingDM == nil && c.IncomingChatReq == nil
	c.mu.RUnlock()
	if nothingToClear {
		return
	}
	c.mu.Lock()
	c.IncomingDM = nil
	c.IncomingChatReq = nil
	c.MarkSnapshotDirty()
	c.mu.Unlock()
}

func (c *NostrClient) PostMessage(to, subj, body string, isPrivate bool, replyToID string, filePath string) (bool, string) {
	return c.PostMessageWithOptions(to, subj, body, isPrivate, replyToID, filePath, nil)
}

// PostMessageWithOptions sends a public or private message with optional extra Nostr tags (e.g. reply quote or forward metadata).
func (c *NostrClient) PostMessageWithOptions(to, subj, body string, isPrivate bool, replyToID string, filePath string, extraTags [][]string) (bool, string) {
	c.mu.RLock()
	myNick := c.Nickname
	myArea := c.Area
	c.mu.RUnlock()

	cleanBody := strings.TrimSpace(body)
	if cleanBody == "" && filePath == "" {
		return false, "Message cannot be empty"
	}
	if err := c.validateOutgoingSecretNetworkLinks(subj, body, isPrivate); err != nil {
		return false, err.Error()
	}

	if cleanBody == "" && filePath != "" {
		body = fmt.Sprintf("📎 %s", filepath.Base(filePath))
	}

	var imageTag []string
	var mediaTags [][]string
	var fileName string
	var dataURI string
	var rawImgBytes []byte
	var rawImgExt string

	if filePath != "" {
		if fi, statErr := os.Stat(filePath); statErr == nil && fi.Size() > 0 {
			fileName = filepath.Base(filePath)
			totalSize := fi.Size()
			ext := strings.ToLower(filepath.Ext(filePath))

			var b []byte
			isImg := ext == ".jpg" || ext == ".jpeg" || ext == ".png" || ext == ".gif" || ext == ".webp" || ext == ".bmp" || ext == ".ico" || ext == ".svg"
			useInlineImage := false
			if totalSize <= media.MediaV2ThresholdBytes {
				if readBytes, rErr := os.ReadFile(filePath); rErr == nil && len(readBytes) > 0 {
					b = readBytes
					ct := http.DetectContentType(b)
					isImg = isImg || strings.HasPrefix(ct, "image/")

					// Stage 1: generate compact <= 5.5 KiB inline preview so Gift Wrap stays < 15 KiB.
					// For private DMs whose image exceeds MaxInlineImageBytes (5500 B), keep useInlineImage=false
					// so Stage 2 also uploads the full-quality image via uploadMediaWithFallback (Blossom / Kind 30101).
					if isImg {
						rawImgBytes = b
						rawImgExt = ext
						compBytes, mime := CompressImageAttachment(b, ext)
						if len(compBytes) > 0 && len(compBytes) <= MaxInlineImageBytes {
							b64 := base64.StdEncoding.EncodeToString(compBytes)
							dataURI = fmt.Sprintf("data:%s;base64,%s", mime, b64)
							if !isPrivate {
								imageTag = []string{"image", dataURI, fileName}
							}
							if !isPrivate || len(b) <= MaxInlineImageBytes {
								useInlineImage = true
							}
						}
					}
				}
			}

			// Upload non-inline attachments and Stage 2 full-quality DM images (> 5.5 KiB) via unified media pipeline
			if !useInlineImage {
				isTorRunning := c.TorMgr != nil && (c.TorMgr.IsTorRunning || c.TorMgr.CheckTorAvailability())
				connType := "Tor"
				statusIcon := "🧅"
				if !isTorRunning {
					connType = "Direct HTTPS"
					statusIcon = "🌐"
					if c.TorMgr != nil && !c.TorMgr.IsStrictTorOnly() {
						c.TorMgr.SetAllowDirectFallback(true)
					}
				}
				c.SetStatus(fmt.Sprintf("%s Anonymous E2E upload of '%s' (%s) via %s...", statusIcon, fileName, FormatFileSize(totalSize), connType))

				sessionID := fmt.Sprintf("blossom_%d", time.Now().UnixNano())
				startTime := time.Now()

				targetArea := myArea
				actualTo := to
				targetPK := ""
				if isPrivate {
					targetPK = c.ResolveTargetPubkey(to)
				} else {
					if to != "" && to != "All" {
						toUpper := strings.ToUpper(strings.TrimSpace(to))
						if _, exists := c.AreasMap[toUpper]; exists {
							targetArea = toUpper
							actualTo = "All"
						}
					}
					if targetArea == "" || targetArea == "NETMAIL" {
						if len(c.AreasList) > 1 {
							targetArea = c.AreasList[1].Name
						} else if len(c.AreasList) > 0 {
							targetArea = c.AreasList[0].Name
						} else {
							targetArea = "RU.NOSTR.BBS"
						}
					}
				}

				pendingMsgID := fmt.Sprintf("pending_media_%s", sessionID)
				meta := BlossomPendingMeta{
					MsgID:      pendingMsgID,
					IsPrivate:  isPrivate,
					TargetArea: targetArea,
					To:         actualTo,
					Subj:       subj,
					Body:       body,
					ReplyToID:  replyToID,
					TargetPK:   targetPK,
				}
				metaJSON, _ := json.Marshal(meta)

				outItem := &p2pfile.FileTransferItem{
					ID:        sessionID,
					Direction: p2pfile.DirOutgoing,
					Status:    p2pfile.StatusTransferring,
					PeerNick:  to,
					PeerPK:    targetPK,
					FileName:  fileName,
					FileSize:  totalSize,
					FilePath:  filePath,
					CreatedAt: clock.Unix(),
					Offer: &p2pfile.FileOffer{
						SessionID:  sessionID,
						FileName:   fileName,
						FileSize:   totalSize,
						SenderNick: myNick,
						SenderPK:   hex.EncodeToString(c.PubKeyBytes),
						Mode:       "blossom",
						Text:       string(metaJSON),
						CreatedAt:  clock.Unix(),
					},
				}

				c.mu.Lock()
				c.TransfersList = append(c.TransfersList, outItem)
				c.mu.Unlock()

				if c.Storage != nil {
					_ = c.Storage.SaveFileTransfer(outItem)
				}

				initialProg := &p2pfile.FileTransferProgress{
					SessionID:     sessionID,
					FileName:      fileName,
					FileSize:      totalSize,
					BytesDone:     0,
					Percent:       0,
					SpeedBytesSec: 0,
					IsSender:      true,
					IsComplete:    false,
					IsError:       false,
				}
				c.mu.Lock()
				c.LatestFileProgress = initialProg
				c.mu.Unlock()
				if c.OnFileTransferProgress != nil {
					c.OnFileTransferProgress(initialProg)
				}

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
						SessionID:     sessionID,
						FileName:      fileName,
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
					outItem.BytesDone = uploaded
					outItem.Percent = pct
					outItem.Speed = speed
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
				c.blossomUploadCancels[sessionID] = cancel
				c.mu.Unlock()

				ref, upErr := c.uploadMediaWithFallback(ctx, sessionID, filePath, fileName, totalSize, b, onProg)
				if ref != nil && ref.FileName != "" {
					fileName = ref.FileName
				}

				c.mu.Lock()
				delete(c.blossomUploadCancels, sessionID)
				c.mu.Unlock()
				cancel()

				if upErr == nil && ref != nil {
					mediaTags = [][]string{
						{"url", ref.URL},
						{"m", ref.MimeType},
						{"x", ref.OriginalX},
						{"size", fmt.Sprintf("%d", ref.Size)},
						{"name", fileName},
					}
					c.SetStatus(fmt.Sprintf("✅ File '%s' encrypted and uploaded via %s!", fileName, connType))

					finalProg := &p2pfile.FileTransferProgress{
						SessionID:     sessionID,
						FileName:      fileName,
						FileSize:      totalSize,
						BytesDone:     totalSize,
						Percent:       100,
						SpeedBytesSec: 0,
						IsSender:      true,
						IsComplete:    true,
						IsError:       false,
					}
					c.mu.Lock()
					c.LatestFileProgress = finalProg
					outItem.Status = p2pfile.StatusCompleted
					outItem.Percent = 100
					outItem.BytesDone = totalSize
					outItem.Speed = 0
					outItem.ErrorMsg = ""
					c.mu.Unlock()
					if c.Storage != nil {
						_ = c.Storage.UpdateFileTransferStatus(outItem.ID, outItem.Status, totalSize, 100, 0, "", "")
					}
					if c.OnFileTransferProgress != nil {
						c.OnFileTransferProgress(finalProg)
					}
				} else {
					logger.Log("MEDIA_UPLOAD_ERR", "Failed to upload %s: %v", fileName, upErr)
					isCancelled := errors.Is(upErr, context.Canceled) || (ctx.Err() == context.Canceled)
					isPermanent := !isCancelled && media.IsPermanentUploadError(upErr)

					errText := "upload failed"
					if upErr != nil {
						errText = upErr.Error()
					}
					errProg := &p2pfile.FileTransferProgress{
						SessionID:  sessionID,
						FileName:   fileName,
						FileSize:   totalSize,
						IsSender:   true,
						IsComplete: false,
						IsError:    !isCancelled,
						ErrorMsg:   errText,
					}
					if isCancelled {
						errProg.ErrorMsg = "Transfer cancelled by user"
					}
					c.mu.Lock()
					c.LatestFileProgress = errProg
					if isCancelled {
						outItem.Status = p2pfile.StatusCancelled
						outItem.ErrorMsg = "Transfer cancelled by user"
					} else if isPermanent {
						outItem.Status = p2pfile.StatusError
						outItem.ErrorMsg = errText
					} else {
						outItem.Status = p2pfile.StatusPending
						outItem.ErrorMsg = errText
					}
					c.mu.Unlock()
					if c.Storage != nil {
						_ = c.Storage.UpdateFileTransferStatus(outItem.ID, outItem.Status, outItem.BytesDone, outItem.Percent, 0, "", outItem.ErrorMsg)
					}
					if c.OnFileTransferProgress != nil {
						c.OnFileTransferProgress(errProg)
					}

					if isCancelled {
						return false, "Transfer cancelled by user"
					}
					if isPermanent {
						c.SetStatus(fmt.Sprintf("❌ Upload failed: %s", errText))
						return false, errText
					}

					// If it was an image and upload failed, fallback to local downscaled inline preview
					if isImg {
						if dataURI == "" {
							compBytes, mime := CompressImageAttachment(b, ext)
							if len(compBytes) > 0 && len(compBytes) <= MaxInlineImageBytes {
								b64 := base64.StdEncoding.EncodeToString(compBytes)
								dataURI = fmt.Sprintf("data:%s;base64,%s", mime, b64)
								if !isPrivate {
									imageTag = []string{"image", dataURI, fileName}
								}
							}
						}
					} else {

						// Save pending message
						now := clock.Unix()
						pendingMsg := &models.Message{
							ID:       pendingMsgID,
							From:     myNick,
							FromPK:   hex.EncodeToString(c.PubKeyBytes),
							To:       actualTo,
							Subj:     subj,
							Body:     body,
							DateStr:  models.FormatTimestamp(now),
							TS:       now,
							IsE2E:    isPrivate,
							PeerPK:   targetPK,
							PeerNick: to,
							Status:   "pending",
							ImageAttachment: map[string]interface{}{
								"path":           filePath,
								"name":           fileName,
								"session_id":     sessionID,
								"pending_upload": true,
							},
						}

						if isPrivate {
							c.mu.Lock()
							if targetPK != "" {
								c.appendChatThreadMessage(targetPK, pendingMsg)
							}
							c.mu.Unlock()
							if c.Storage != nil {
								_ = c.Storage.InsertMessage("NETMAIL", pendingMsg)
							}
						} else {
							c.InsertMessageIntoArea(pendingMsg, targetArea)
						}

						c.SetStatus("⏳ File and message saved to Outbox (waiting for network)...")
						return true, "File and message saved to Outbox (waiting for network)"
					}
				}
			}
		}
	}

	if isPrivate {
		targetPK := c.ResolveTargetPubkey(to)
		if targetPK == "" {
			return false, fmt.Sprintf("Contact '%s' not found", to)
		}

		cleanCmd := strings.ToLower(strings.TrimSpace(body))
		if cleanCmd == "/reset" || cleanCmd == "/reset_ratchet" || cleanCmd == "/reset-ratchet" || cleanCmd == "/resync" {
			err := c.ResetRatchetSession(targetPK)
			if err != nil {
				return false, fmt.Sprintf("Session reset error: %v", err)
			}
			return true, "🔄 Double Ratchet encryption session reset"
		}

		targetPKBytes, _ := hex.DecodeString(targetPK)
		myPKHex := hex.EncodeToString(c.PubKeyBytes)
		msgUUID := fmt.Sprintf("dm_%d_%s", time.Now().UnixNano(), myPKHex[:min(8, len(myPKHex))])
		pMap := map[string]interface{}{
			"p2p_chat":  true,
			"msg_id":    msgUUID,
			"text":      body,
			"ts":        clock.Unix(),
			"from_nick": myNick,
			"from_pk":   myPKHex,
		}
		if filePath != "" && dataURI == "" {
			ext := strings.ToLower(filepath.Ext(filePath))
			isImg := ext == ".jpg" || ext == ".jpeg" || ext == ".png" || ext == ".gif" || ext == ".webp" || ext == ".bmp" || ext == ".ico" || ext == ".svg" || ext == ".tiff" || ext == ".tif"
			if isImg {
				if b, err := os.ReadFile(filePath); err == nil && len(b) > 0 {
					rawImgBytes = b
					rawImgExt = ext
					compBytes, mime := CompressImageAttachment(b, ext)
					if len(compBytes) > 0 && len(compBytes) <= MaxInlineImageBytes {
						b64 := base64.StdEncoding.EncodeToString(compBytes)
						dataURI = fmt.Sprintf("data:%s;base64,%s", mime, b64)
						if !isPrivate {
							imageTag = []string{"image", dataURI, fileName}
						}
					}
				}
			}
		}
		if filePath != "" && dataURI != "" {
			pMap["image_data"] = dataURI
			pMap["image_name"] = fileName
		}
		if len(mediaTags) > 0 {
			pMap["media_tags"] = mediaTags
			if len(mediaTags) > 0 && len(mediaTags[0]) >= 2 {
				pMap["media_url"] = mediaTags[0][1]
			}
			pMap["media_name"] = fileName
		}

		tags := [][]string{{"p", targetPK}, {"nick", myNick}, {"chat_thread", targetPK}}
		if strings.TrimSpace(subj) != "" {
			tags = append(tags, []string{"subject", strings.TrimSpace(subj)})
		}
		if len(imageTag) > 0 {
			tags = append(tags, imageTag)
		}
		hasReplyETag := false
		for _, et := range extraTags {
			if len(et) >= 2 && et[0] != "" {
				tags = append(tags, et)
				if et[0] == "e" && len(et) >= 4 && strings.EqualFold(et[3], "reply") {
					hasReplyETag = true
				}
			}
		}
		if strings.TrimSpace(replyToID) != "" && !hasReplyETag {
			tags = append(tags, []string{"e", strings.TrimSpace(replyToID), "", "reply"})
		}

		c.mu.RLock()
		isEphemeral := c.EphemeralP2PMode
		c.mu.RUnlock()
		isGiftWrap := true

		peerPQKey, hasPQ := c.GetPeerPQKey(targetPK)
		isPQC := hasPQ && len(peerPQKey) == crypto.PQEncapsulationKeySize768
		peerPQ2Alg, peerPQ2Key, _ := c.GetPeerPQ2Key(targetPK)
		hasPQ2 := isPQC && len(peerPQ2Key) > 0 && crypto.IsSupportedPQ2Alg(peerPQ2Alg)

		// Double Ratchet: check if established session or capability confirmed, only under Gift Wrap / Ephemeral envelope
		useRatchet := (isEphemeral || isGiftWrap) && c.RatchetMgr != nil && (c.RatchetMgr.HasActiveSession(targetPK) || c.RatchetMgr.IsPeerSupported(targetPK))

		if isEphemeral || isGiftWrap {
			tags = append(tags, []string{"caps", "ratchet_v1"})
		}

		// Build full rumor tags (including mediaTags and PQC key advertisements) first,
		// then enforce the < 15 KiB Gift Wrap wire budget for DM image/preview envelopes
		// so even triple-hybrid (ML-KEM-768 + HQC-128) + Double Ratchet DMs clear 16 KiB DPI walls.
		fullTags := append([][]string{}, tags...)
		if len(mediaTags) > 0 {
			fullTags = append(fullTags, mediaTags...)
		}
		if (isEphemeral || isGiftWrap) && len(c.PQEncKeyBytes) > 0 {
			fullTags = append(fullTags, []string{"pq_ek", hex.EncodeToString(c.PQEncKeyBytes)})
		}
		if (isEphemeral || isGiftWrap) && len(c.PQ2EncKeyBytes) > 0 && c.PQ2Alg != "" {
			fullTags = append(fullTags, []string{"pq2_ek", c.PQ2Alg, crypto.EncodePQ2Base64(c.PQ2EncKeyBytes)})
		}

		payloadBytes, _ := json.Marshal(pMap)
		fullTagsJSON, _ := json.Marshal(fullTags)
		chosenTags := fullTags

		if dataURI != "" && estimateGiftWrapWireBytes(len(payloadBytes), len(fullTagsJSON), useRatchet, isPQC, hasPQ2, isEphemeral) >= MaxGiftWrapWireBytes {
			// Compact rumor tags: omit bulky static pq_ek/pq2_ek (~5.3 KiB, already exchanged via Kind 0 / text DMs)
			// and avoid duplicating mediaTags outside pMap (pMap["media_url"] / pMap["media_tags"] already carry them).
			compactTags := append([][]string{}, tags...)
			if useRatchet {
				compactTags = append(compactTags, []string{"ratchet", "1"})
			}
			compactTagsJSON, _ := json.Marshal(compactTags)
			maxPayload := maxPayloadBytesForGiftWrap(len(compactTagsJSON), useRatchet, isPQC, hasPQ2, isEphemeral)

			// Remove the speculative ratchet tag before real encryption adds it below.
			chosenTags = append([][]string{}, tags...)

			if maxPayload > 0 && len(payloadBytes) > maxPayload {
				// If media_url is present and pMap is tight, avoid duplicating the full URL inside pMap["media_tags"]
				// (parseMediaAttachment already parses url, x, m, size, name directly from pMap["media_url"]).
				if len(mediaTags) > 0 {
					delete(pMap, "media_tags")
					payloadBytes, _ = json.Marshal(pMap)
				}
				if len(payloadBytes) > maxPayload && len(rawImgBytes) > 0 {
					// Measure base pMap overhead without image_data to calculate exact raw JPEG preview budget.
					savedDataURI := pMap["image_data"]
					delete(pMap, "image_data")
					baseBytes, _ := json.Marshal(pMap)
					pMap["image_data"] = savedDataURI

					// Account for `"image_data":"data:image/jpeg;base64,..."` overhead (~42 bytes) + 4/3 base64 expansion.
					availB64 := maxPayload - len(baseBytes) - 48
					rawBudget := (availB64 * 3) / 4
					if rawBudget > MaxInlineImageBytes {
						rawBudget = MaxInlineImageBytes
					}
					if rawBudget >= 256 {
						if shrunk, shrunkMime := CompressImageAttachmentToBudget(rawImgBytes, rawImgExt, rawBudget); len(shrunk) > 0 && len(shrunk) <= rawBudget {
							dataURI = fmt.Sprintf("data:%s;base64,%s", shrunkMime, base64.StdEncoding.EncodeToString(shrunk))
							pMap["image_data"] = dataURI
							payloadBytes, _ = json.Marshal(pMap)
						}
					}
					// If still over budget and Stage 2 media_url already carries the full image, omit inline preview as last resort.
					if len(payloadBytes) > maxPayload && len(mediaTags) > 0 {
						delete(pMap, "image_data")
						dataURI = ""
						payloadBytes, _ = json.Marshal(pMap)
					}
				}
			}
		}

		payloadText := body
		if len(payloadBytes) > 0 {
			payloadText = string(payloadBytes)
		}

		tags = chosenTags
		rumorPayload := payloadText
		if useRatchet {
			_ = c.WithPrivKey(func(priv []byte) error {
				hdr, encB64, rErr := c.RatchetMgr.EncryptForPeerPQ2(targetPK, priv, []byte(payloadText), peerPQKey, peerPQ2Alg, peerPQ2Key)
				if rErr == nil && hdr != nil {
					rp := &ratchet.RatchetPayload{
						Version: ratchet.ProtocolVersion,
						Header:  hdr,
						CT:      encB64,
					}
					if b, err := json.Marshal(rp); err == nil {
						rumorPayload = string(b)
						tags = append(tags, []string{"ratchet", "1"})
					}
				}
				return nil
			})
		}

		var sentMsgID string
		var sentMsgTags [][]string
		var persistentEv *models.Event

		if isEphemeral {
			// EPHEMERAL DM: Combines NIP-59 Gift Wrap (for metadata hiding) with NIP-40 auto-expiration (5 min TTL)
			// and Kind 20004 live broadcast. Guarantees 100% relay delivery during mobile reconnection windows
			// while ensuring zero permanent storage on relays and devices.
			expStr := fmt.Sprintf("%d", clock.Unix()+300)
			ephTags := append([][]string{}, tags...)
			ephTags = append(ephTags, []string{"ephemeral", "true"}, []string{"expiration", expStr})
			outerExpTags := [][]string{{"expiration", expStr}}

			localSentID := fmt.Sprintf("eph_sent_%d", time.Now().UnixNano())
			sentTags := append([][]string{{"wrap", "true"}, {"ephemeral", "true"}}, tags...)
			if len(mediaTags) > 0 {
				sentTags = append(sentTags, mediaTags...)
			}
			if isPQC {
				sentTags = append(sentTags, []string{"pq", "1"})
			}
			if useRatchet {
				sentTags = append(sentTags, []string{"ratchet", "1"})
			}

			var wrapErr error
			privErr := c.WithPrivKey(func(priv []byte) error {
				if isPQC {
					// 1. Post-Quantum Standard Kind 1059 Gift Wrap with NIP-40 expiration tag (reliable delivery window)
					gwStandard, err := crypto.WrapGiftPQ2WithOuterTags(priv, targetPKBytes, peerPQKey, peerPQ2Alg, peerPQ2Key, models.KIND_RUMOR, models.KIND_GIFT_WRAP, rumorPayload, ephTags, outerExpTags)
					if err != nil {
						wrapErr = err
						return err
					}
					persistentEv = gwStandard
					c.RegisterPendingEvent(gwStandard, localSentID)
					c.BroadcastEvent(gwStandard)
					// 2. Post-Quantum Ephemeral Kind 20004 Gift Wrap for instant push across all relays (never registered for durable OK)
					if gwLive, err := crypto.WrapGiftPQ2WithOuterTags(priv, targetPKBytes, peerPQKey, peerPQ2Alg, peerPQ2Key, models.KIND_RUMOR, models.KIND_EPHEMERAL_DM, rumorPayload, ephTags, outerExpTags); err == nil {
						c.BroadcastRelayOnly(gwLive)
					}
				} else {
					// 1. Standard Kind 1059 Gift Wrap with NIP-40 expiration tag (reliable delivery window)
					gwStandard, err := crypto.WrapGiftWithOuterTags(priv, targetPKBytes, models.KIND_RUMOR, models.KIND_GIFT_WRAP, rumorPayload, ephTags, outerExpTags)
					if err != nil {
						wrapErr = err
						return err
					}
					persistentEv = gwStandard
					c.RegisterPendingEvent(gwStandard, localSentID)
					c.BroadcastEvent(gwStandard)
					// 2. Ephemeral Kind 20004 Gift Wrap for instant push across all relays (never registered for durable OK)
					if gwLive, err := crypto.WrapGiftWithOuterTags(priv, targetPKBytes, models.KIND_RUMOR, models.KIND_EPHEMERAL_DM, rumorPayload, ephTags, outerExpTags); err == nil {
						c.BroadcastRelayOnly(gwLive)
					}
				}
				return nil
			})
			if wrapErr != nil {
				return false, fmt.Sprintf("NIP-59 ephemeral wrap error: %v", wrapErr)
			}
			if privErr != nil || persistentEv == nil {
				return false, fmt.Sprintf("NIP-59 ephemeral wrap error: %v", privErr)
			}

			sentMsgID = localSentID
			sentMsgTags = sentTags
		} else {
			var giftWrapEv *models.Event
			var giftWrapLive *models.Event
			var err error
			privErr := c.WithPrivKey(func(priv []byte) error {
				if isPQC {
					giftWrapEv, err = crypto.WrapGiftPQ2(priv, targetPKBytes, peerPQKey, peerPQ2Alg, peerPQ2Key, models.KIND_RUMOR, rumorPayload, tags)
					giftWrapLive, _ = crypto.WrapGiftPQ2WithOuterKind(priv, targetPKBytes, peerPQKey, peerPQ2Alg, peerPQ2Key, models.KIND_RUMOR, models.KIND_EPHEMERAL_DM, rumorPayload, tags)
				} else {
					giftWrapEv, err = crypto.WrapGift(priv, targetPKBytes, models.KIND_RUMOR, rumorPayload, tags)
					giftWrapLive, _ = crypto.WrapGiftWithOuterKind(priv, targetPKBytes, models.KIND_RUMOR, models.KIND_EPHEMERAL_DM, rumorPayload, tags)
				}
				return err
			})
			if err != nil {
				return false, fmt.Sprintf("NIP-59 wrap error: %v", err)
			}
			if privErr != nil || giftWrapEv == nil {
				return false, fmt.Sprintf("NIP-59 wrap error: %v", privErr)
			}

			// Store sent message locally in our chat thread as well so we see what we sent
			sentTags := append([][]string{{"wrap", "true"}}, tags...)
			if len(mediaTags) > 0 {
				sentTags = append(sentTags, mediaTags...)
			}
			if isPQC {
				sentTags = append(sentTags, []string{"pq", "1"})
			}
			if useRatchet {
				sentTags = append(sentTags, []string{"ratchet", "1"})
			}

			persistentEv = giftWrapEv
			c.RegisterPendingEvent(giftWrapEv, giftWrapEv.ID)
			c.BroadcastEvent(giftWrapEv)

			// Also broadcast real-time Kind 20004 Gift Wrap envelope carrying the identical inner Rumor:
			// All relays (including standby relays and WoT-restricted relays that reject Kind 1059)
			// maintain active gvoice_ subscriptions for Kind 20004 and forward it in <100ms.
			// Never register Kind 20004 in outboxPendingEvents so ephemeral-only ACKs cannot mark durable "sent".
			if giftWrapLive != nil {
				c.BroadcastRelayOnly(giftWrapLive)
			}

			sentMsgID = giftWrapEv.ID
			sentMsgTags = sentTags
		}

		// Wait up to 300ms for a genuine persistent relay OK:true confirmation before marking "sent".
		// If unconfirmed (relays offline, stalled at 16 KiB, or rejected), record "pending" honestly
		// (or "failed" if already purged as invalid) and let MarkMessageSent transition to "sent" once
		// a persistent OK:true arrives.
		confirmed := c.WaitForConfirmation(sentMsgID, 300*time.Millisecond)
		st := "pending"
		if confirmed {
			st = "sent"
		} else if c.IsEventFailed(sentMsgID) {
			st = "failed"
		}
		var imgAtt map[string]interface{}
		if filePath != "" {
			absF, _ := filepath.Abs(filePath)
			imgAtt = map[string]interface{}{
				"path": absF,
				"name": filepath.Base(absF),
			}
			if dataURI != "" {
				imgAtt["data"] = dataURI
			}
		} else if len(mediaTags) > 0 {
			for _, mt := range mediaTags {
				if len(mt) >= 2 && mt[0] == "image" {
					imgAtt = map[string]interface{}{
						"url": mt[1],
					}
					break
				}
			}
		}

		displayBody := body
		if displayBody == "" {
			if fileName != "" {
				displayBody = fmt.Sprintf("📎 %s", fileName)
			} else if filePath != "" || dataURI != "" {
				displayBody = "📎 Attachment"
			}
		}

		var rawEvJSON string
		if persistentEv != nil {
			if b, err := json.Marshal(persistentEv); err == nil {
				rawEvJSON = string(b)
			}
		}

		sentMsgObj := &models.Message{
			ID:              sentMsgID,
			Type:            "🔒 NETMAIL (E2E)",
			From:            myNick,
			FromPK:          hex.EncodeToString(c.PubKeyBytes),
			To:              to,
			Subj:            subj,
			DateStr:         models.FormatTimestamp(clock.Unix()),
			TS:              clock.Unix(),
			Body:            displayBody,
			IsE2E:           true,
			PeerPK:          targetPK,
			PeerNick:        to,
			Tags:            sentMsgTags,
			Status:          st,
			ImageAttachment: imgAtt,
			MediaAttachment: parseMediaAttachment(sentMsgTags, pMap),
			RawEventJSON:    rawEvJSON,
		}

		c.mu.Lock()
		c.appendChatThreadMessage(targetPK, sentMsgObj)
		c.mu.Unlock()

		c.InsertMessageIntoArea(sentMsgObj, "NETMAIL")

		// Close any tiny race where MarkMessageSent fired between WaitForConfirmation returning
		// and sentMsgObj being inserted into ChatThreads / SQLite.
		if st == "pending" && c.IsEventConfirmed(sentMsgID) {
			c.MarkMessageSent(sentMsgID)
		}

		if filePath != "" {
			absF, _ := filepath.Abs(filePath)
			c.mu.Lock()
			for _, mList := range c.ChatThreads {
				for _, m := range mList {
					if m != nil && (m.FromPK == hex.EncodeToString(c.PubKeyBytes) || m.From == myNick) && m.ImageAttachment != nil {
						m.ImageAttachment["path"] = absF
						m.ImageAttachment["name"] = filepath.Base(absF)
					}
				}
			}
			for _, m := range c.RawMessages {
				if m != nil && (m.FromPK == hex.EncodeToString(c.PubKeyBytes) || m.From == myNick) && m.ImageAttachment != nil {
					m.ImageAttachment["path"] = absF
					m.ImageAttachment["name"] = filepath.Base(absF)
				}
			}
			c.mu.Unlock()
			if c.Storage != nil {
				for _, mList := range c.ChatThreads {
					for _, m := range mList {
						if m != nil && m.ImageAttachment != nil && m.ImageAttachment["path"] == absF {
							_ = c.Storage.UpdateMessageAttachmentPath(c.Storage.ProfileName, m.ID, absF)
						}
					}
				}
			}
		}

		if c.Storage != nil && targetPK != "" {
			peerNick := to
			if strings.EqualFold(to, targetPK) || len(to) == 64 || strings.HasPrefix(to, "npub1") || peerNick == "" {
				if r := c.ResolveNick(targetPK); r != "" && !strings.EqualFold(r, targetPK) && len(r) != 64 && !strings.HasPrefix(r, "npub1") && (len(targetPK) < 8 || r != targetPK[:8]) {
					peerNick = r
				} else {
					peerNick = c.Storage.ResolveNick(targetPK)
				}
			}
			if peerNick == "" || strings.EqualFold(peerNick, targetPK) || len(peerNick) == 64 || strings.HasPrefix(peerNick, "npub1") {
				peerNick = targetPK[:min(8, len(targetPK))]
			}
			c.Storage.SavePeer(targetPK, peerNick, "contact")
			c.Storage.UpdatePeerNickIfPresent(targetPK, peerNick)
		}

		if isEphemeral {
			return true, "Ephemeral message sent (NIP-59 Wrap + NIP-40 5m expiry)"
		}
		if isGiftWrap {
			return true, "Hidden message (NIP-59 Gift Wrap) sent"
		}
		return true, "Direct message sent"
	}

	// Echomail post
	targetArea := myArea
	actualTo := to
	if to != "" && to != "All" {
		toUpper := strings.ToUpper(strings.TrimSpace(to))
		if _, exists := c.AreasMap[toUpper]; exists {
			targetArea = toUpper
			actualTo = "All"
		}
	}
	if targetArea == "" || targetArea == "NETMAIL" {
		if len(c.AreasList) > 1 {
			targetArea = c.AreasList[1].Name
		} else if len(c.AreasList) > 0 {
			targetArea = c.AreasList[0].Name
		} else {
			targetArea = "RU.NOSTR.BBS"
		}
	}
	targetArea = storage.CanonicalAreaName(targetArea)

	h := sha256.Sum256([]byte(fmt.Sprintf("%s_area_%s", c.NetworkKey, strings.ToLower(targetArea))))
	targetChannelID := hex.EncodeToString(h[:])

	var ev *models.Event
	if !models.IsDefaultNetwork(c.NetworkKey) {
		// Secret network: encrypt full echo envelope (area, subject, nick, to, body, reply, attachments)
		// with AES-256-GCM derived from c.NetworkKey. Only holders of c.NetworkKey can decrypt.
		// Wire tags expose ONLY the non-reversible channel hash and non-reversible routing tag.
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
		envJSON, err := json.Marshal(secretEchoEnvelope{
			Area:      targetArea,
			Subject:   subj,
			Nick:      myNick,
			To:        actualTo,
			Body:      body,
			ReplyToID: replyToID,
			ImageTag:  imageTag,
			MediaTags: mediaTags,
		})
		if err != nil {
			return false, fmt.Sprintf("Failed to encode secret echo message: %v", err)
		}
		encContent, err := crypto.EncryptSecretNetworkPayload(c.NetworkKey, envJSON)
		if err != nil {
			return false, fmt.Sprintf("Failed to encrypt secret echo message: %v", err)
		}
		routingTag := crypto.SecretNetworkRoutingTag(c.NetworkKey)
		wireTags := [][]string{
			{"e", targetChannelID, "", "root"},
			{"t", routingTag},
			{"enc", "voq-secnet-v1"},
		}
		ev = c.CreateEvent(42, encContent, wireTags)
		c.RegisterPendingEvent(ev, ev.ID)
	} else {
		tags := [][]string{
			{"e", targetChannelID, "", "root"},
			{"subject", subj},
			{"nick", myNick},
			{"area", targetArea},
			{"to", actualTo},
			{"t", c.NetworkKey},
		}
		if !models.IsEncryptedNetwork(c.NetworkKey) {
			tags = append(tags, []string{"t", models.BBS_NETWORK_TAG}, []string{"t", "nostr_bbs"})
		}
		tags = append(tags, []string{"t", targetArea}, []string{"t", strings.ToLower(targetArea)})
		if strings.Contains(targetArea, ".") {
			legacyTag := strings.ReplaceAll(targetArea, ".", "..")
			if legacyTag != targetArea {
				tags = append(tags, []string{"t", legacyTag}, []string{"t", strings.ToLower(legacyTag)})
				hLegacy := sha256.Sum256([]byte(fmt.Sprintf("%s_area_%s", c.NetworkKey, strings.ToLower(legacyTag))))
				tags = append(tags, []string{"e", hex.EncodeToString(hLegacy[:]), "", "root"})
			}
		}
		if replyToID != "" {
			tags = append(tags, []string{"e", replyToID, "", "reply"})
			c.mu.RLock()
			if rawList, ok := c.AreaRawMessages[targetArea]; ok {
				for _, m := range rawList {
					if m != nil && m.ID == replyToID && m.FromPK != "" {
						tags = append(tags, []string{"p", m.FromPK})
						break
					}
				}
			}
			c.mu.RUnlock()
		}
		if len(imageTag) > 0 {
			tags = append(tags, imageTag)
		}
		if len(mediaTags) > 0 {
			tags = append(tags, mediaTags...)
		}

		ev = c.CreateEvent(42, body, tags)
		ev1 := c.CreateEvent(1, body, tags)
		c.RegisterPendingEvent(ev, ev.ID)
		c.RegisterPendingEvent(ev1, ev.ID)
	}

	c.BroadcastEvent(ev)
	confirmed := c.WaitForConfirmation(ev.ID, 300*time.Millisecond)
	c.HandleIncomingEvent(ev)
	if confirmed || c.IsEventConfirmed(ev.ID) {
		c.MarkMessageSent(ev.ID)
	}

	if filePath != "" {
		absF, _ := filepath.Abs(filePath)
		c.mu.Lock()
		for _, m := range c.RawMessages {
			if m != nil && m.ID == ev.ID {
				if m.ImageAttachment == nil {
					m.ImageAttachment = make(map[string]interface{})
				}
				m.ImageAttachment["path"] = absF
				m.ImageAttachment["name"] = filepath.Base(absF)
				if dataURI != "" {
					m.ImageAttachment["data"] = dataURI
				}
			}
		}
		for aName, areaList := range c.AreaRawMessages {
			if strings.EqualFold(aName, targetArea) {
				for _, m := range areaList {
					if m != nil && m.ID == ev.ID {
						if m.ImageAttachment == nil {
							m.ImageAttachment = make(map[string]interface{})
						}
						m.ImageAttachment["path"] = absF
						m.ImageAttachment["name"] = filepath.Base(absF)
						if dataURI != "" {
							m.ImageAttachment["data"] = dataURI
						}
					}
				}
			}
		}
		for aName, thMap := range c.AreaThreadsMap {
			if strings.EqualFold(aName, targetArea) {
				for _, th := range thMap {
					if th != nil {
						for _, m := range th.GetMessagesUnsafe() {
							if m != nil && m.ID == ev.ID {
								if m.ImageAttachment == nil {
									m.ImageAttachment = make(map[string]interface{})
								}
								m.ImageAttachment["path"] = absF
								m.ImageAttachment["name"] = filepath.Base(absF)
								if dataURI != "" {
									m.ImageAttachment["data"] = dataURI
								}
							}
						}
					}
				}
			}
		}
		for _, th := range c.Threads {
			if th != nil {
				for _, m := range th.GetMessagesUnsafe() {
					if m != nil && m.ID == ev.ID {
						if m.ImageAttachment == nil {
							m.ImageAttachment = make(map[string]interface{})
						}
						m.ImageAttachment["path"] = absF
						m.ImageAttachment["name"] = filepath.Base(absF)
						if dataURI != "" {
							m.ImageAttachment["data"] = dataURI
						}
					}
				}
			}
		}
		c.mu.Unlock()
		if c.Storage != nil {
			_ = c.Storage.UpdateMessageAttachmentPath(c.Storage.ProfileName, ev.ID, absF)
		}
	}
	return true, "Message published to conference"
}

func (c *NostrClient) ResolveTargetPubkey(target string) string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.resolveTargetPubkeyLocked(target)
}

func (c *NostrClient) resolveTargetPubkeyLocked(target string) string {
	target = strings.TrimSpace(target)
	if target == "" {
		return ""
	}
	// 1. Direct hex or npub address
	if pk, err := crypto.ParseNostrAddress(target); err == nil {
		return strings.ToLower(pk)
	}

	// 1.1 Strip "(suffix)" if present: e.g. "alice (914f)" -> nick="alice", suffix="914f"
	cleanTarget := target
	var suffix string
	if idx := strings.Index(target, "("); idx > 0 {
		cleanTarget = strings.TrimSpace(target[:idx])
		suffix = strings.Trim(target[idx:], "() ")
	}

	// 2. Exact match in Address Book / Contacts
	if c.Storage != nil {
		var bestPK string
		var bestScore int
		var bestLastSeen int64

		for _, p := range c.Storage.GetPeersList() {
			peerBaseNick := p.Nick
			var peerSuffix string
			if idx := strings.Index(p.Nick, "("); idx > 0 {
				peerBaseNick = strings.TrimSpace(p.Nick[:idx])
				peerSuffix = strings.Trim(p.Nick[idx:], "() ")
			}

			if (strings.EqualFold(p.Nick, cleanTarget) || strings.EqualFold(peerBaseNick, cleanTarget) || strings.EqualFold(p.Nick, target) || strings.EqualFold(p.PubKey, target)) && p.PubKey != "" {
				if suffix != "" && !strings.HasPrefix(strings.ToLower(p.PubKey), strings.ToLower(suffix)) && !strings.EqualFold(peerSuffix, suffix) {
					continue
				}
				score := 0
				status, _, _ := c.getPeerPresenceLocked(p.PubKey)
				if status == "ONLINE" {
					score += 200
				} else if status == "AWAY" {
					score += 100
				}
				if p.Source == "contact" {
					score += 10
				}
				if c.Storage != nil && c.Storage.HasChatWithPeer(p.PubKey) {
					score += 50
				}
				if bestPK == "" || score > bestScore || (score == bestScore && p.LastSeen > bestLastSeen) {
					bestScore = score
					bestLastSeen = p.LastSeen
					bestPK = strings.ToLower(p.PubKey)
				}
			}
		}
		if bestPK != "" {
			return bestPK
		}
	}

	// 2.1 Check Peer Voice Capabilities Map (live presence/peer caps)
	c.peerCapsMu.RLock()
	if c.peerCapsMap != nil {
		if caps, ok := c.peerCapsMap[strings.ToLower(cleanTarget)]; ok && caps != nil && caps.PK != "" {
			if suffix == "" || strings.HasPrefix(strings.ToLower(caps.PK), strings.ToLower(suffix)) {
				c.peerCapsMu.RUnlock()
				return strings.ToLower(caps.PK)
			}
		}
		if caps, ok := c.peerCapsMap[strings.ToLower(target)]; ok && caps != nil && caps.PK != "" {
			if suffix == "" || strings.HasPrefix(strings.ToLower(caps.PK), strings.ToLower(suffix)) {
				c.peerCapsMu.RUnlock()
				return strings.ToLower(caps.PK)
			}
		}
		for _, caps := range c.peerCapsMap {
			if caps != nil && (strings.EqualFold(caps.Nick, cleanTarget) || strings.EqualFold(caps.Nick, target) || strings.EqualFold(caps.PK, target)) && caps.PK != "" {
				if suffix == "" || strings.HasPrefix(strings.ToLower(caps.PK), strings.ToLower(suffix)) {
					c.peerCapsMu.RUnlock()
					return strings.ToLower(caps.PK)
				}
			}
		}
	}
	c.peerCapsMu.RUnlock()

	// 5. Check Discovered BBS Users
	for k, p := range c.DiscoveredBBSUsers {
		if (strings.EqualFold(k, cleanTarget) || strings.EqualFold(p.Nick, cleanTarget) || strings.EqualFold(p.Nick, target) || strings.EqualFold(p.PubKey, target)) && p.PubKey != "" {
			if suffix == "" || strings.HasPrefix(strings.ToLower(p.PubKey), strings.ToLower(suffix)) {
				return strings.ToLower(p.PubKey)
			}
		}
	}

	// 6. Check AuthorNicks map (pubkey -> nick)
	for pk, nick := range c.AuthorNicks {
		if (strings.EqualFold(nick, cleanTarget) || strings.EqualFold(nick, target)) && pk != "" {
			if suffix == "" || strings.HasPrefix(strings.ToLower(pk), strings.ToLower(suffix)) {
				return strings.ToLower(pk)
			}
		}
	}

	// 7. Check ChatThreads
	for peerPK, msgs := range c.ChatThreads {
		if suffix != "" && !strings.HasPrefix(strings.ToLower(peerPK), strings.ToLower(suffix)) {
			continue
		}
		for _, m := range msgs {
			if m != nil && (strings.EqualFold(m.From, cleanTarget) || strings.EqualFold(m.From, target) || strings.EqualFold(m.PeerNick, cleanTarget) || strings.EqualFold(m.PeerNick, target)) {
				return strings.ToLower(peerPK)
			}
		}
	}

	// 8. Check active threads/messages
	for _, th := range c.Threads {
		for _, m := range th.Messages {
			if (strings.EqualFold(m.From, cleanTarget) || strings.EqualFold(m.From, target) || strings.EqualFold(m.FromPK, target)) && m.FromPK != "" {
				if suffix == "" || strings.HasPrefix(strings.ToLower(m.FromPK), strings.ToLower(suffix)) {
					return strings.ToLower(m.FromPK)
				}
			}
		}
	}

	// 9. Check all cached raw messages across all areas
	for _, rawMsgs := range c.AreaRawMessages {
		for _, m := range rawMsgs {
			if m != nil && (strings.EqualFold(m.From, cleanTarget) || strings.EqualFold(m.From, target) || strings.EqualFold(m.FromPK, target)) && m.FromPK != "" {
				if suffix == "" || strings.HasPrefix(strings.ToLower(m.FromPK), strings.ToLower(suffix)) {
					return strings.ToLower(m.FromPK)
				}
			}
		}
	}

	// 10. Fallback: Query SQLite database if Storage is present and no match found in memory
	if c.Storage != nil {
		if dbPK := c.Storage.ResolveNickToPubkey(cleanTarget); dbPK != "" {
			if suffix == "" || strings.HasPrefix(strings.ToLower(dbPK), strings.ToLower(suffix)) {
				return strings.ToLower(dbPK)
			}
		}
	}

	return ""
}

// recordCallEvent inserts or updates the SINGLE persistent call history message for a given call session.

func parseAttachment(tags [][]string, pData map[string]interface{}) map[string]interface{} {
	if pData != nil {
		if imgData, ok := pData["image_data"].(string); ok && imgData != "" {
			fName := "attachment.bin"
			if n, ok := pData["image_name"].(string); ok && n != "" {
				fName = n
			}
			var rawB []byte
			if strings.Contains(imgData, "base64,") {
				parts := strings.SplitN(imgData, "base64,", 2)
				if len(parts) == 2 {
					rawB, _ = base64.StdEncoding.DecodeString(parts[1])
				}
			} else {
				rawB, _ = base64.StdEncoding.DecodeString(imgData)
			}
			return map[string]interface{}{
				"name":      fName,
				"data":      imgData,
				"raw_bytes": rawB,
			}
		}
	}

	for _, t := range tags {
		if len(t) >= 2 && (t[0] == "image" || t[0] == "attachment" || t[0] == "imeta") {
			dURI := t[1]
			fName := "attachment.bin"
			if len(t) >= 3 && t[2] != "" {
				fName = strings.TrimPrefix(t[2], "name:")
			}
			var rawB []byte
			if strings.Contains(dURI, "base64,") {
				parts := strings.SplitN(dURI, "base64,", 2)
				if len(parts) == 2 {
					rawB, _ = base64.StdEncoding.DecodeString(parts[1])
				}
			} else {
				rawB, _ = base64.StdEncoding.DecodeString(dURI)
			}
			return map[string]interface{}{
				"name":      fName,
				"data":      dURI,
				"raw_bytes": rawB,
			}
		}
	}
	return nil
}

func parseMediaAttachment(tags [][]string, pData map[string]interface{}) *models.MediaAttachment {
	var rawURL string
	var mime string
	var sha string
	var fName string
	var fSize int64

	if pData != nil {
		if medMap, ok := pData["media_attachment"].(map[string]interface{}); ok {
			if u, _ := medMap["url"].(string); u != "" {
				rawURL = u
			}
			if m, _ := medMap["mime_type"].(string); m != "" {
				mime = m
			}
			if n, _ := medMap["name"].(string); n != "" {
				fName = n
			}
			if s, _ := medMap["sha256"].(string); s != "" {
				sha = s
			}
			if sz, ok := medMap["size"].(float64); ok {
				fSize = int64(sz)
			}
		}
		if rawURL == "" {
			if u, _ := pData["media_url"].(string); u != "" {
				rawURL = u
			} else if u, _ := pData["url"].(string); u != "" {
				rawURL = u
			}
			if n, _ := pData["media_name"].(string); n != "" {
				fName = n
			}
		}
		if mTags, ok := pData["media_tags"].([]interface{}); ok {
			for _, item := range mTags {
				if tagArr, ok := item.([]interface{}); ok && len(tagArr) >= 2 {
					t0, _ := tagArr[0].(string)
					t1, _ := tagArr[1].(string)
					tagType := strings.ToLower(t0)
					switch tagType {
					case "url":
						if rawURL == "" && (strings.HasPrefix(t1, "http://") || strings.HasPrefix(t1, "https://") || media.IsNostrMediaURL(t1)) {
							rawURL = t1
						}
					case "m":
						if mime == "" {
							mime = t1
						}
					case "x":
						if sha == "" {
							sha = t1
						}
					case "size":
						if fSize == 0 {
							fmt.Sscanf(t1, "%d", &fSize)
						}
					case "name":
						if fName == "" {
							fName = t1
						}
					}
				}
			}
		}
	}

	for _, t := range tags {
		if len(t) >= 2 {
			tagType := strings.ToLower(t[0])
			switch tagType {
			case "url":
				if rawURL == "" && (strings.HasPrefix(t[1], "http://") || strings.HasPrefix(t[1], "https://") || media.IsNostrMediaURL(t[1])) {
					rawURL = t[1]
				}
			case "m":
				if mime == "" {
					mime = t[1]
				}
			case "x":
				if sha == "" {
					sha = t[1]
				}
			case "size":
				if fSize == 0 {
					fmt.Sscanf(t[1], "%d", &fSize)
				}
			case "name":
				if fName == "" {
					fName = t[1]
				}
			}
		}
	}

	if rawURL == "" {
		return nil
	}

	downloadURL := rawURL
	var version int
	var chunkSize int64
	var keyHex string
	var nonceHex string

	if idx := strings.Index(rawURL, "#"); idx != -1 {
		downloadURL = rawURL[:idx]
		frag := rawURL[idx+1:]
		if vals, err := url.ParseQuery(frag); err == nil {
			if vals.Get("v") == "3" || (vals.Get("k3") != "" && vals.Get("n3") != "") {
				version = media.MediaVersionV3
				keyHex = vals.Get("k3")
				nonceHex = vals.Get("n3")
				if bsStr := vals.Get("bs"); bsStr != "" {
					fmt.Sscanf(bsStr, "%d", &chunkSize)
				}
			} else if vals.Get("v") == "2" || (vals.Get("k2") != "" && vals.Get("n2") != "") {
				version = media.MediaVersionV2
				keyHex = vals.Get("k2")
				nonceHex = vals.Get("n2")
				if csStr := vals.Get("cs"); csStr != "" {
					fmt.Sscanf(csStr, "%d", &chunkSize)
				}
			} else {
				if vals.Get("key") != "" && vals.Get("nonce") != "" {
					version = media.MediaVersionV1
				}
				keyHex = vals.Get("key")
				nonceHex = vals.Get("nonce")
			}
			if s := vals.Get("x"); s != "" && sha == "" {
				sha = s
			}
			if m := vals.Get("m"); m != "" && mime == "" {
				mime = m
			}
			if n := vals.Get("name"); n != "" && fName == "" {
				fName = n
			}
			if sz := vals.Get("size"); sz != "" && fSize == 0 {
				fmt.Sscanf(sz, "%d", &fSize)
			}
		}
	}

	if mime == "" && fName != "" {
		ext := strings.ToLower(filepath.Ext(fName))
		switch ext {
		case ".mp4", ".webm", ".mov", ".mkv":
			mime = "video/" + strings.TrimPrefix(ext, ".")
		case ".mp3", ".ogg", ".opus", ".wav":
			mime = "audio/" + strings.TrimPrefix(ext, ".")
		case ".jpg", ".jpeg":
			mime = "image/jpeg"
		case ".png", ".gif", ".webp":
			mime = "image/" + strings.TrimPrefix(ext, ".")
		}
	}

	isVideo := strings.HasPrefix(mime, "video/") || (fName != "" && (strings.HasSuffix(strings.ToLower(fName), ".mp4") || strings.HasSuffix(strings.ToLower(fName), ".webm") || strings.HasSuffix(strings.ToLower(fName), ".mov") || strings.HasSuffix(strings.ToLower(fName), ".mkv")))
	isAudio := strings.HasPrefix(mime, "audio/") || (fName != "" && (strings.HasSuffix(strings.ToLower(fName), ".mp3") || strings.HasSuffix(strings.ToLower(fName), ".ogg") || strings.HasSuffix(strings.ToLower(fName), ".opus") || strings.HasSuffix(strings.ToLower(fName), ".wav")))

	return &models.MediaAttachment{
		URL:         rawURL,
		DownloadURL: downloadURL,
		Version:     version,
		ChunkSize:   chunkSize,
		KeyHex:      keyHex,
		NonceHex:    nonceHex,
		OriginalX:   sha,
		MimeType:    mime,
		FileName:    fName,
		Size:        fSize,
		IsVideo:     isVideo,
		IsAudio:     isAudio,
	}
}

// ExtractMediaAttachmentFromURL parses a standalone Blossom (v1/v2) or Nostr relay (nostr-media://) URL into a models.MediaAttachment.
func ExtractMediaAttachmentFromURL(rawURL string) *models.MediaAttachment {
	rawURL = strings.TrimSpace(rawURL)
	if media.IsNostrMediaURL(rawURL) {
		rRef, err := media.ParseNostrMediaURL(rawURL)
		if err != nil || rRef == nil {
			return nil
		}
		mRef := buildMediaRefFromRelayRef(rRef)
		return &models.MediaAttachment{
			URL:         mRef.URL,
			DownloadURL: mRef.DownloadURL,
			Version:     mRef.Version,
			ChunkSize:   mRef.ChunkSize,
			KeyHex:      mRef.KeyHex,
			NonceHex:    mRef.NonceHex,
			OriginalX:   mRef.OriginalX,
			MimeType:    mRef.MimeType,
			FileName:    mRef.FileName,
			Size:        mRef.Size,
			IsVideo:     mRef.IsVideo(),
			IsAudio:     mRef.IsAudio(),
		}
	}
	if !media.IsBlossomMediaURL(rawURL) {
		return nil
	}
	ref, err := media.ParseMediaURLWithFragment(rawURL)
	if err != nil || ref == nil {
		return nil
	}
	return &models.MediaAttachment{
		URL:         ref.URL,
		DownloadURL: ref.DownloadURL,
		Version:     ref.Version,
		ChunkSize:   ref.ChunkSize,
		KeyHex:      ref.KeyHex,
		NonceHex:    ref.NonceHex,
		OriginalX:   ref.OriginalX,
		MimeType:    ref.MimeType,
		FileName:    ref.FileName,
		Size:        ref.Size,
		IsVideo:     ref.IsVideo(),
		IsAudio:     ref.IsAudio(),
	}
}

// ReconnectAllRelays gracefully closes existing relay connections and re-establishes them

func (c *NostrClient) DownloadAndDecryptMedia(mediaURL string, allowDirect bool) (string, error) {
	senderPK := ""
	isGroupOrEcho := false
	c.mu.RLock()
	for _, m := range c.RawMessages {
		if m != nil && (strings.Contains(m.Body, mediaURL) || (m.MediaAttachment != nil && m.MediaAttachment.URL == mediaURL)) {
			senderPK = m.FromPK
			isGroupOrEcho = m.IsGroupChat || strings.EqualFold(m.Type, "ECHOMAIL")
			break
		}
	}
	if senderPK == "" {
		for _, thread := range c.ChatThreads {
			for _, m := range thread {
				if m != nil && (strings.Contains(m.Body, mediaURL) || (m.MediaAttachment != nil && m.MediaAttachment.URL == mediaURL)) {
					senderPK = m.FromPK
					break
				}
			}
			if senderPK != "" {
				break
			}
		}
	}
	c.mu.RUnlock()
	return c.DownloadAndDecryptMediaWithSender(mediaURL, allowDirect, senderPK, isGroupOrEcho)
}

// DownloadAndDecryptMediaWithSender downloads, decrypts, and applies trust-tier content security
// using the actual sender public key and conversation context.
func (c *NostrClient) DownloadAndDecryptMediaWithSender(mediaURL string, allowDirect bool, senderPubkey string, isGroupOrEcho bool) (string, error) {
	return c.DownloadAndDecryptMediaWithConfirm(mediaURL, allowDirect, false, senderPubkey, isGroupOrEcho)
}

func isBlossomNetworkError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, media.ErrMediaSizeConfirmationRequired) ||
		errors.Is(err, media.ErrMediaExceedsAbsoluteLimit) ||
		errors.Is(err, context.Canceled) {
		return false
	}
	low := strings.ToLower(err.Error())
	return strings.Contains(low, "download failed") ||
		strings.Contains(low, "timeout") ||
		strings.Contains(low, "deadline exceeded") ||
		strings.Contains(low, "connection reset") ||
		strings.Contains(low, "connection refused") ||
		strings.Contains(low, "eof") ||
		strings.Contains(low, "tls") ||
		strings.Contains(low, "no such host") ||
		strings.Contains(low, "unreachable") ||
		strings.Contains(low, "status 5") ||
		strings.Contains(low, "status 403")
}

// DownloadAndDecryptMediaWithConfirm downloads, decrypts, and applies trust-tier content security.
// When confirmLarge is true, the user has explicitly accepted the size/resource warning for files
// exceeding the platform default manual-decryption limit.
func (c *NostrClient) DownloadAndDecryptMediaWithConfirm(mediaURL string, allowDirect bool, confirmLarge bool, senderPubkey string, isGroupOrEcho bool) (string, error) {
	releaseTempOp := c.acquireTempFileOp()
	defer releaseTempOp()

	isStrictSecret := c.TorMgr != nil && c.TorMgr.IsStrictTorOnly()
	effectiveAllowDirect := allowDirect && !isStrictSecret
	isTorRunning := c.TorMgr != nil && c.TorMgr.CheckTorAvailability()
	isNostrRelayMedia := media.IsNostrMediaURL(mediaURL)

	statusPrefix := "🧅 Downloading via Tor..."
	if isNostrRelayMedia {
		statusPrefix = "📡 Downloading E2E chunks via Nostr relays..."
	} else if !isTorRunning && effectiveAllowDirect {
		statusPrefix = "🌐 Direct download (AES-256 E2E)..."
	}
	c.SetStatus(statusPrefix)

	sessionID := fmt.Sprintf("blossom_dl_%d", time.Now().UnixNano())
	startTime := time.Now()

	var parsedRef *media.MediaRef
	if isNostrRelayMedia {
		rRef, pErr := media.ParseNostrMediaURL(mediaURL)
		if pErr != nil {
			c.SetStatus(fmt.Sprintf("❌ Invalid relay media URL: %v", pErr))
			return "", pErr
		}
		parsedRef = buildMediaRefFromRelayRef(rRef)
	} else {
		var pErr error
		parsedRef, pErr = media.ParseMediaURLWithFragment(mediaURL)
		if pErr != nil {
			c.SetStatus(fmt.Sprintf("❌ Invalid media URL: %v", pErr))
			return "", pErr
		}
	}
	var initialFileName string
	var initialFileSize int64
	if parsedRef != nil {
		initialFileName = parsedRef.FileName
		initialFileSize = parsedRef.Size
	}
	if initialFileName == "" {
		initialFileName = "media_download"
	}

	initialProg := &p2pfile.FileTransferProgress{
		SessionID:     sessionID,
		FileName:      initialFileName,
		FileSize:      initialFileSize,
		BytesDone:     0,
		Percent:       0,
		SpeedBytesSec: 0,
		IsSender:      false,
		IsComplete:    false,
		IsError:       false,
	}
	c.mu.Lock()
	c.LatestFileProgress = initialProg
	c.mu.Unlock()
	if c.OnFileTransferProgress != nil {
		c.OnFileTransferProgress(initialProg)
	}

	onProg := func(downloaded, total int64) {
		elapsed := time.Since(startTime).Seconds()
		var speed int64
		if elapsed > 0 {
			speed = int64(float64(downloaded) / elapsed)
		}
		pct := 0
		if total > 0 {
			pct = int((downloaded * 100) / total)
		}
		if pct > 100 {
			pct = 100
		}
		prog := &p2pfile.FileTransferProgress{
			SessionID:     sessionID,
			FileName:      initialFileName,
			FileSize:      total,
			BytesDone:     downloaded,
			Percent:       pct,
			SpeedBytesSec: speed,
			IsSender:      false,
			IsComplete:    false,
			IsError:       false,
		}
		c.mu.Lock()
		c.LatestFileProgress = prog
		c.mu.Unlock()
		if c.OnFileTransferProgress != nil {
			c.OnFileTransferProgress(prog)
		}
	}

	dlTimeout := 15 * time.Minute
	if parsedRef != nil && parsedRef.Size > 0 {
		dlTimeout = media.CalculateUploadTimeout(parsedRef.Size)
	}
	baseCtx := tor.WithAllowDirectFallback(context.Background(), effectiveAllowDirect)
	ctx, cancel := context.WithTimeout(baseCtx, dlTimeout)
	defer cancel()

	dlOpts := media.DownloadOptions{
		ConfirmLarge: confirmLarge,
	}

	downloadDir := filepath.Join(c.Nickname, models.DOWNLOAD_DIR)
	if c.Storage != nil && c.Storage.DataDir != "" {
		downloadDir = filepath.Join(c.Storage.DataDir, models.DOWNLOAD_DIR)
	}
	_ = os.MkdirAll(downloadDir, 0755)

	resolveOutFileName := func(ref *media.MediaRef) string {
		fName := initialFileName
		if ref != nil && ref.FileName != "" {
			fName = ref.FileName
		} else if ref != nil && ref.OriginalX != "" {
			ext := ".bin"
			if ref.IsVideo() {
				ext = ".mp4"
			} else if ref.IsAudio() {
				ext = ".mp3"
			} else if strings.HasPrefix(ref.MimeType, "image/") {
				ext = ".jpg"
			}
			fName = fmt.Sprintf("media_%s%s", ref.OriginalX[:min(10, len(ref.OriginalX))], ext)
		}
		fName = media.SanitizeFilename(fName)
		if fName == "" || fName == "attachment" {
			fName = fmt.Sprintf("media_%d.bin", clock.Unix())
		}
		return fName
	}

	csCfg := c.GetContentSecurityConfig(c.TorMgr != nil && !c.TorMgr.AllowDirectFallback)
	tier := c.ResolveSenderTrustTier(senderPubkey, isGroupOrEcho)

	var targetPath string
	var fileName string
	var finalFileSize int64

	reportDownloadErr := func(err error) (string, error) {
		errProg := &p2pfile.FileTransferProgress{
			SessionID:  sessionID,
			FileName:   initialFileName,
			IsSender:   false,
			IsComplete: false,
			IsError:    true,
			ErrorMsg:   err.Error(),
		}
		c.mu.Lock()
		c.LatestFileProgress = errProg
		c.mu.Unlock()
		if c.OnFileTransferProgress != nil {
			c.OnFileTransferProgress(errProg)
		}
		c.SetStatus(fmt.Sprintf("❌ Media download error: %v", err))
		return "", err
	}

	if isNostrRelayMedia {
		tmpDecPath, ref, err := c.DownloadRelayMediaToFile(ctx, mediaURL, onProg)
		if err != nil {
			return reportDownloadErr(err)
		}
		defer os.Remove(tmpDecPath)

		fileName = resolveOutFileName(ref)
		procRes, procErr := media.ProcessIncomingAttachmentFile(tmpDecPath, downloadDir, fileName, csCfg, tier, false)
		if procErr != nil {
			return "", fmt.Errorf("blocked by content security policy: %w", procErr)
		}
		targetPath = procRes.SavedPath
		fileName = procRes.FileName
		finalFileSize = procRes.FileSize
	} else if parsedRef != nil && parsedRef.Version == media.MediaVersionV3 {
		tmpDecPath, ref, err := media.DownloadAndDecryptMediaV3ToFile(ctx, c.TorMgr, mediaURL, dlOpts, onProg)
		if err != nil && isBlossomNetworkError(err) && effectiveAllowDirect && c.TorMgr != nil && (c.TorMgr.IsTorRunning || c.TorMgr.CheckTorAvailability()) {
			c.SetStatus("🧅 Blossom direct download failed — retrying via Tor...")
			torCtx, torCancel := context.WithTimeout(tor.WithAllowDirectFallback(context.Background(), false), dlTimeout)
			tmpDecPath, ref, err = media.DownloadAndDecryptMediaV3ToFile(torCtx, c.TorMgr, mediaURL, dlOpts, onProg)
			torCancel()
		}
		if err != nil {
			if isBlossomNetworkError(err) {
				err = fmt.Errorf("%w: %v", media.ErrBlossomBlocked, err)
			}
			return reportDownloadErr(err)
		}
		defer os.Remove(tmpDecPath)

		fileName = resolveOutFileName(ref)
		procRes, procErr := media.ProcessIncomingAttachmentFile(tmpDecPath, downloadDir, fileName, csCfg, tier, false)
		if procErr != nil {
			return "", fmt.Errorf("blocked by content security policy: %w", procErr)
		}
		targetPath = procRes.SavedPath
		fileName = procRes.FileName
		finalFileSize = procRes.FileSize
	} else if parsedRef != nil && parsedRef.Version == media.MediaVersionV2 {
		tmpDecPath, ref, err := media.DownloadAndDecryptMediaV2ToFile(ctx, c.TorMgr, mediaURL, dlOpts, onProg)
		if err != nil && isBlossomNetworkError(err) && effectiveAllowDirect && c.TorMgr != nil && (c.TorMgr.IsTorRunning || c.TorMgr.CheckTorAvailability()) {
			c.SetStatus("🧅 Blossom direct download failed — retrying via Tor...")
			torCtx, torCancel := context.WithTimeout(tor.WithAllowDirectFallback(context.Background(), false), dlTimeout)
			tmpDecPath, ref, err = media.DownloadAndDecryptMediaV2ToFile(torCtx, c.TorMgr, mediaURL, dlOpts, onProg)
			torCancel()
		}
		if err != nil {
			if isBlossomNetworkError(err) {
				err = fmt.Errorf("%w: %v", media.ErrBlossomBlocked, err)
			}
			return reportDownloadErr(err)
		}
		defer os.Remove(tmpDecPath)

		fileName = resolveOutFileName(ref)
		procRes, procErr := media.ProcessIncomingAttachmentFile(tmpDecPath, downloadDir, fileName, csCfg, tier, false)
		if procErr != nil {
			return "", fmt.Errorf("blocked by content security policy: %w", procErr)
		}
		targetPath = procRes.SavedPath
		fileName = procRes.FileName
		finalFileSize = procRes.FileSize
	} else {
		plaintext, ref, err := media.DownloadAndDecryptMediaWithOptions(ctx, c.TorMgr, mediaURL, dlOpts, onProg)
		if err != nil && isBlossomNetworkError(err) && effectiveAllowDirect && c.TorMgr != nil && (c.TorMgr.IsTorRunning || c.TorMgr.CheckTorAvailability()) {
			c.SetStatus("🧅 Blossom direct download failed — retrying via Tor...")
			torCtx, torCancel := context.WithTimeout(tor.WithAllowDirectFallback(context.Background(), false), dlTimeout)
			plaintext, ref, err = media.DownloadAndDecryptMediaWithOptions(torCtx, c.TorMgr, mediaURL, dlOpts, onProg)
			torCancel()
		}
		if err != nil {
			if isBlossomNetworkError(err) {
				err = fmt.Errorf("%w: %v", media.ErrBlossomBlocked, err)
			}
			return reportDownloadErr(err)
		}

		fileName = resolveOutFileName(ref)
		procRes, procErr := media.ProcessIncomingAttachment(plaintext, fileName, csCfg, tier, false)
		if procErr != nil {
			return "", fmt.Errorf("blocked by content security policy: %w", procErr)
		}
		fileName = procRes.FileName
		saveBytes := procRes.Data
		finalFileSize = int64(len(plaintext))

		targetPath = filepath.Join(downloadDir, fileName)
		if err := media.WriteSafeFile(targetPath, saveBytes); err != nil {
			return "", fmt.Errorf("failed to save decrypted file: %w", err)
		}
	}

	finalProg := &p2pfile.FileTransferProgress{
		SessionID:     sessionID,
		FileName:      fileName,
		FileSize:      finalFileSize,
		BytesDone:     finalFileSize,
		Percent:       100,
		SpeedBytesSec: 0,
		IsSender:      false,
		IsComplete:    true,
		IsError:       false,
		SavedPath:     targetPath,
	}
	c.mu.Lock()
	c.LatestFileProgress = finalProg
	c.mu.Unlock()
	if c.OnFileTransferProgress != nil {
		c.OnFileTransferProgress(finalProg)
	}

	c.SetStatus(fmt.Sprintf("✅ Media file saved: %s", targetPath))
	return targetPath, nil
}

func (c *NostrClient) GetChatMessages(peerPK string) []*models.Message {
	c.mu.RLock()
	lowerPK := strings.ToLower(peerPK)
	var allMsgs []*models.Message
	seenIDs := make(map[string]bool)

	myPKHex := strings.ToLower(hex.EncodeToString(c.PubKeyBytes))
	addMsg := func(m *models.Message) {
		if m == nil {
			return
		}
		if strings.HasPrefix(m.Body, "⚠️ [Encryption session") || strings.HasPrefix(m.Body, "[Ratchet Decryption Error:") {
			return
		}
		if strings.HasPrefix(strings.TrimSpace(m.Body), "{") && strings.Contains(m.Body, "p2p_chat") {
			var pData map[string]interface{}
			if json.Unmarshal([]byte(m.Body), &pData) == nil {
				if txt, ok := pData["text"].(string); ok && txt != "" {
					m.Body = txt
				} else if imgName, ok := pData["image_name"].(string); ok && imgName != "" {
					m.Body = fmt.Sprintf("📎 %s", imgName)
				}
			}
		}
		if m.ID != "" && seenIDs[m.ID] {
			return
		}
		for _, prev := range allMsgs {
			if prev.ID == m.ID && m.ID != "" {
				return
			}
			isTransferMsg := (prev.Type == "📁 P2P FILE" || m.Type == "📁 P2P FILE" || strings.HasPrefix(prev.ID, "file_sess_") || strings.HasPrefix(m.ID, "file_sess_"))
			if isTransferMsg {
				continue
			}
			isMePrev := (myPKHex != "" && strings.EqualFold(prev.FromPK, myPKHex)) || (c.Nickname != "" && strings.EqualFold(prev.From, c.Nickname)) || prev.From == "You"
			isMeM := (myPKHex != "" && strings.EqualFold(m.FromPK, myPKHex)) || (c.Nickname != "" && strings.EqualFold(m.From, c.Nickname)) || m.From == "You"
			sameAuthor := (isMePrev && isMeM) ||
				(prev.FromPK != "" && m.FromPK != "" && strings.EqualFold(prev.FromPK, m.FromPK)) ||
				(prev.From != "" && m.From != "" && strings.EqualFold(prev.From, m.From))
			diff := prev.TS - m.TS
			if diff < 0 {
				diff = -diff
			}
			cleanPrev := strings.TrimSpace(prev.Body)
			cleanCur := strings.TrimSpace(m.Body)
			isPendingMatch := ((strings.HasPrefix(prev.ID, "pending_") || strings.HasPrefix(prev.ID, "eph_sent_") || strings.HasPrefix(prev.ID, "relay_echo_")) && !strings.HasPrefix(m.ID, "pending_") && !strings.HasPrefix(m.ID, "eph_sent_") && m.ID != "") ||
				((strings.HasPrefix(m.ID, "pending_") || strings.HasPrefix(m.ID, "eph_sent_") || strings.HasPrefix(m.ID, "relay_echo_")) && !strings.HasPrefix(prev.ID, "pending_") && !strings.HasPrefix(prev.ID, "eph_sent_") && prev.ID != "") ||
				(prev.ID == "" || m.ID == "")
			if isPendingMatch && sameAuthor && diff <= 30 && cleanPrev == cleanCur && cleanCur != "" {
				if prev.Status != "sent" && m.Status == "sent" {
					prev.Status = "sent"
				}
				if prev.ID == "" && m.ID != "" {
					prev.ID = m.ID
				}
				return
			}
		}
		if m.ID != "" {
			seenIDs[m.ID] = true
		}
		if !m.IsE2E {
			m.IsE2E = true
		}
		allMsgs = append(allMsgs, m)
	}

	for _, m := range c.ChatThreads[lowerPK] {
		addMsg(m)
	}
	if lowerPK != peerPK {
		for _, m := range c.ChatThreads[peerPK] {
			addMsg(m)
		}
	}

	threadKey := fmt.Sprintf("peer_%s", lowerPK)
	if th, ok := c.ThreadsMap[threadKey]; ok && th != nil {
		for _, m := range th.GetMessages() {
			addMsg(m)
		}
	}
	if nmMap, ok := c.AreaThreadsMap["NETMAIL"]; ok && nmMap != nil {
		if th, ok := nmMap[threadKey]; ok && th != nil {
			for _, m := range th.GetMessages() {
				addMsg(m)
			}
		}
	}

	var peerNick string
	if c.Storage != nil {
		peerNick = strings.ToLower(c.Storage.ResolveNick(lowerPK))
	}
	if peerNick == "" {
		peerNick = strings.ToLower(c.resolveNickLocked(lowerPK))
	}
	myNickLower := strings.ToLower(strings.TrimSpace(c.Nickname))
	if myNickLower != "" && peerNick == myNickLower {
		peerNick = ""
	}
	if peerNick != "" && peerNick != lowerPK {
		for _, m := range c.ChatThreads[peerNick] {
			addMsg(m)
		}
		nickKey := fmt.Sprintf("peer_%s", peerNick)
		if th, ok := c.ThreadsMap[nickKey]; ok && th != nil {
			for _, m := range th.GetMessages() {
				addMsg(m)
			}
		}
		if nmMap, ok := c.AreaThreadsMap["NETMAIL"]; ok && nmMap != nil {
			if th, ok := nmMap[nickKey]; ok && th != nil {
				for _, m := range th.GetMessages() {
					addMsg(m)
				}
			}
		}
	}

	matchPeer := func(m *models.Message) bool {
		if m == nil {
			return false
		}
		if m.PeerPK != "" && strings.EqualFold(m.PeerPK, lowerPK) {
			return true
		}
		if m.FromPK != "" && strings.EqualFold(m.FromPK, lowerPK) && !strings.EqualFold(m.FromPK, myPKHex) {
			return true
		}
		if len(m.To) == 64 && strings.EqualFold(m.To, lowerPK) {
			return true
		}
		if strings.HasPrefix(m.To, "npub1") {
			if clean, err := crypto.ParseNostrAddress(m.To); err == nil && strings.EqualFold(clean, lowerPK) {
				return true
			}
		}
		if peerNick != "" && len(peerNick) != 64 && !strings.HasPrefix(peerNick, "npub1") && (len(lowerPK) < 8 || peerNick != lowerPK[:8]) && (myNickLower == "" || peerNick != myNickLower) {
			if strings.EqualFold(m.To, peerNick) || strings.EqualFold(m.PeerNick, peerNick) || (strings.EqualFold(m.From, peerNick) && !strings.EqualFold(m.FromPK, myPKHex)) {
				return true
			}
		}
		if len(lowerPK) != 64 && !strings.HasPrefix(lowerPK, "npub1") && (myNickLower == "" || lowerPK != myNickLower) {
			if strings.EqualFold(m.To, lowerPK) || strings.EqualFold(m.PeerNick, lowerPK) || (strings.EqualFold(m.From, lowerPK) && !strings.EqualFold(m.FromPK, myPKHex)) {
				return true
			}
		}
		return false
	}

	for _, m := range c.AreaRawMessages["NETMAIL"] {
		if matchPeer(m) {
			addMsg(m)
		}
	}

	for _, m := range c.RawMessages {
		if m != nil && (m.IsE2E || strings.EqualFold(c.Area, "NETMAIL")) {
			if matchPeer(m) {
				addMsg(m)
			}
		}
	}
	c.mu.RUnlock()

	// SQLite persistent storage query fallback:
	if c.Storage != nil {
		if dbMsgs, err := c.Storage.LoadChatMessages(lowerPK); err == nil && len(dbMsgs) > 0 {
			for _, m := range dbMsgs {
				addMsg(m)
			}
		}
		if peerNick != "" && peerNick != lowerPK {
			if dbMsgs, err := c.Storage.LoadChatMessages(peerNick); err == nil && len(dbMsgs) > 0 {
				for _, m := range dbMsgs {
					addMsg(m)
				}
			}
		}
	}

	sort.SliceStable(allMsgs, func(i, j int) bool {
		return allMsgs[i].TS < allMsgs[j].TS
	})
	return allMsgs
}

func (c *NostrClient) appendChatThreadMessage(peerPK string, msg *models.Message) {
	if c == nil || peerPK == "" || msg == nil {
		return
	}
	if c.ChatThreads == nil {
		c.ChatThreads = make(map[string][]*models.Message)
	}
	if strings.HasPrefix(strings.TrimSpace(msg.Body), "{") && strings.Contains(msg.Body, "p2p_chat") {
		var pData map[string]interface{}
		if json.Unmarshal([]byte(msg.Body), &pData) == nil {
			if txt, ok := pData["text"].(string); ok && txt != "" {
				msg.Body = txt
			} else if imgName, ok := pData["image_name"].(string); ok && imgName != "" {
				msg.Body = fmt.Sprintf("📎 %s", imgName)
			}
		}
	}
	peerPK = strings.ToLower(peerPK)
	for i, m := range c.ChatThreads[peerPK] {
		if m.ID == msg.ID && msg.ID != "" {
			if m.ImageAttachment != nil {
				if msg.ImageAttachment == nil {
					msg.ImageAttachment = m.ImageAttachment
				} else {
					if (msg.ImageAttachment["data"] == nil || msg.ImageAttachment["data"] == "") && (m.ImageAttachment["data"] != nil && m.ImageAttachment["data"] != "") {
						msg.ImageAttachment["data"] = m.ImageAttachment["data"]
					}
					if (msg.ImageAttachment["path"] == nil || msg.ImageAttachment["path"] == "") && (m.ImageAttachment["path"] != nil && m.ImageAttachment["path"] != "") {
						msg.ImageAttachment["path"] = m.ImageAttachment["path"]
					}
					if msg.ImageAttachment["raw_bytes"] == nil && m.ImageAttachment["raw_bytes"] != nil {
						msg.ImageAttachment["raw_bytes"] = m.ImageAttachment["raw_bytes"]
					}
				}
			}
			c.ChatThreads[peerPK][i] = msg
			return
		}
		isTransferMsg := (m.Type == "📁 P2P FILE" || msg.Type == "📁 P2P FILE" || strings.HasPrefix(m.ID, "file_sess_") || strings.HasPrefix(msg.ID, "file_sess_"))
		if isTransferMsg {
			continue
		}
		sameAuthor := (m.FromPK != "" && strings.EqualFold(m.FromPK, msg.FromPK)) || (m.From != "" && strings.EqualFold(m.From, msg.From))
		if sameAuthor {
			// If existing message in chat is a ratchet decryption error, and new message is valid, replace it!
			if strings.HasPrefix(m.Body, "[Ratchet Decryption Error:") && !strings.HasPrefix(msg.Body, "[Ratchet Decryption Error:") {
				c.ChatThreads[peerPK][i] = msg
				return
			}
			// If existing message is valid, and new message is an error, drop the error!
			if !strings.HasPrefix(m.Body, "[Ratchet Decryption Error:") && strings.HasPrefix(msg.Body, "[Ratchet Decryption Error:") {
				return
			}
			diff := m.TS - msg.TS
			if diff < 0 {
				diff = -diff
			}
			isPendingMatch := ((strings.HasPrefix(m.ID, "pending_") || strings.HasPrefix(m.ID, "eph_sent_")) && !strings.HasPrefix(msg.ID, "pending_") && !strings.HasPrefix(msg.ID, "eph_sent_") && msg.ID != "") ||
				((strings.HasPrefix(msg.ID, "pending_") || strings.HasPrefix(msg.ID, "eph_sent_")) && !strings.HasPrefix(m.ID, "pending_") && !strings.HasPrefix(m.ID, "eph_sent_") && m.ID != "") ||
				(m.ID == "" || msg.ID == "")
			if isPendingMatch && diff <= 30 && m.Body == msg.Body && m.Body != "" {
				if msg.Status == "sent" && m.Status != "sent" {
					m.Status = "sent"
				}
				if m.ID == "" && msg.ID != "" {
					m.ID = msg.ID
				}
				return
			}
			if isPendingMatch && diff <= 30 && m.ImageAttachment != nil && msg.ImageAttachment != nil {
				mName, _ := m.ImageAttachment["name"].(string)
				msgName, _ := msg.ImageAttachment["name"].(string)
				if mName != "" && mName == msgName {
					return
				}
			}
		}
	}
	c.ChatThreads[peerPK] = append(c.ChatThreads[peerPK], msg)
	sort.SliceStable(c.ChatThreads[peerPK], func(i, j int) bool {
		return c.ChatThreads[peerPK][i].TS < c.ChatThreads[peerPK][j].TS
	})
}

// ChatThreadSummary represents summary of a single direct conversation for dialog listing
type ChatThreadSummary struct {
	PeerPK      string
	LatestMsg   *models.Message
	UnreadCount int
}

func (c *NostrClient) GetChatThreadsSnapshot() []ChatThreadSummary {
	if c == nil {
		return nil
	}
	c.mu.RLock()
	defer c.mu.RUnlock()

	myPKHex := strings.ToLower(hex.EncodeToString(c.PubKeyBytes))
	var res []ChatThreadSummary

	for peerPK, msgs := range c.ChatThreads {
		if len(msgs) == 0 || peerPK == "" || strings.EqualFold(peerPK, myPKHex) {
			continue
		}
		var latest *models.Message
		unread := 0
		for _, m := range msgs {
			if m != nil {
				if latest == nil || m.TS > latest.TS {
					latest = m
				}
				if c.Storage != nil && !c.Storage.IsRead(m.ID) && !strings.EqualFold(m.FromPK, myPKHex) {
					unread++
				}
			}
		}
		if latest != nil {
			res = append(res, ChatThreadSummary{
				PeerPK:      peerPK,
				LatestMsg:   latest,
				UnreadCount: unread,
			})
		}
	}
	return res
}

var (
	lastRatchetResetMu   sync.Mutex
	lastRatchetResetSent = make(map[string]time.Time)
	lastRatchetResetRx   = make(map[string]int64)
	seenRatchetResetIDs  = make(map[string]bool)
	resentAfterResetIDs  = make(map[string]bool)
)

// ShouldProcessRatchetReset checks if an incoming ratchet_reset signal is fresh and not a delayed duplicate
// (e.g. a Kind 1059 relay replay arriving minutes after the Kind 20004 signal already reset the session).
func (c *NostrClient) ShouldProcessRatchetReset(peerPK string, pData map[string]interface{}, evCreatedAt int64) bool {
	cleanPK := strings.ToLower(strings.TrimSpace(peerPK))
	if cleanPK == "" {
		return false
	}

	var resetID string
	if rid, ok := pData["reset_id"].(string); ok {
		resetID = strings.TrimSpace(rid)
	}
	var sigTS int64
	if tsF, ok := pData["ts"].(float64); ok && tsF > 0 {
		sigTS = int64(tsF)
	} else if evCreatedAt > 0 {
		sigTS = evCreatedAt
	}

	lastRatchetResetMu.Lock()
	defer lastRatchetResetMu.Unlock()

	if resetID != "" {
		if seenRatchetResetIDs[resetID] {
			logger.Log("RATCHET_RESET_DUP", "Ignoring duplicate ratchet_reset id=%s from %s", resetID, cleanPK[:min(8, len(cleanPK))])
			return false
		}
		seenRatchetResetIDs[resetID] = true
	} else {
		// Legacy peer without reset_id: deduplicate by timestamp window
		if lastRx, ok := lastRatchetResetRx[cleanPK]; ok {
			if sigTS > 0 && lastRx >= sigTS-5 {
				logger.Log("RATCHET_RESET_DUP", "Ignoring duplicate/older ratchet_reset (sigTS=%d, lastRx=%d) from %s", sigTS, lastRx, cleanPK[:min(8, len(cleanPK))])
				return false
			}
		}
	}

	// If we currently have an active session that was created AFTER this reset signal was generated,
	// this is a stale delayed Kind 1059 event from an old relay sync — do NOT wipe the newer session!
	if c != nil && c.RatchetMgr != nil && sigTS > 0 {
		if createdAt, _, exists := c.RatchetMgr.GetSessionTimestamps(cleanPK); exists && createdAt > sigTS+5 {
			logger.Log("RATCHET_RESET_STALE", "Ignoring stale ratchet_reset (sigTS=%d < sessionCreatedAt=%d) from %s", sigTS, createdAt, cleanPK[:min(8, len(cleanPK))])
			return false
		}
	}

	if sigTS <= 0 {
		sigTS = clock.Unix()
	}
	lastRatchetResetRx[cleanPK] = sigTS
	return true
}

// ResendRecentMessagesAfterRatchetReset re-encrypts and re-broadcasts outgoing E2E messages sent to peerPK
// within the last 90 seconds as unratcheted NIP-59/PQC Gift Wraps so that the message that triggered
// RATCHET_DEC_ERR on the peer is automatically recovered without mutating the reset ratchet state.
func (c *NostrClient) ResendRecentMessagesAfterRatchetReset(peerPK string) {
	if c == nil || peerPK == "" {
		return
	}
	cleanPK := strings.ToLower(strings.TrimSpace(peerPK))
	targetPKBytes, err := hex.DecodeString(cleanPK)
	if err != nil || len(targetPKBytes) != 32 {
		return
	}
	myPKHex := strings.ToLower(hex.EncodeToString(c.PubKeyBytes))
	now := clock.Unix()

	c.mu.RLock()
	hasRelays := len(c.RelayConns) > 0
	myNick := c.Nickname
	var candidates []*models.Message
	if hasRelays && c.ChatThreads != nil {
		for _, m := range c.ChatThreads[cleanPK] {
			if m != nil && strings.EqualFold(m.FromPK, myPKHex) && m.Body != "" && (now-m.TS) >= -10 && (now-m.TS) <= 90 {
				candidates = append(candidates, m)
			}
		}
	}
	c.mu.RUnlock()

	if len(candidates) == 0 {
		return
	}

	for _, m := range candidates {
		lastRatchetResetMu.Lock()
		if m.ID != "" && resentAfterResetIDs[m.ID] {
			lastRatchetResetMu.Unlock()
			continue
		}
		if m.ID != "" {
			resentAfterResetIDs[m.ID] = true
		}
		lastRatchetResetMu.Unlock()

		msgUUID := fmt.Sprintf("dm_re_%d_%s", m.TS, myPKHex[:min(8, len(myPKHex))])
		pMap := map[string]interface{}{
			"p2p_chat":  true,
			"msg_id":    msgUUID,
			"text":      m.Body,
			"ts":        m.TS,
			"from_nick": myNick,
			"from_pk":   myPKHex,
		}
		if m.Subj != "" && m.Subj != "Direct Messages" {
			pMap["subject"] = m.Subj
		}
		if m.ImageAttachment != nil {
			if d, ok := m.ImageAttachment["data"].(string); ok && d != "" {
				pMap["image_data"] = d
			}
			if n, ok := m.ImageAttachment["name"].(string); ok && n != "" {
				pMap["image_name"] = n
			}
		}
		payloadBytes, err := json.Marshal(pMap)
		if err != nil {
			continue
		}
		payloadText := string(payloadBytes)

		tags := [][]string{{"p", cleanPK}, {"nick", myNick}, {"chat_thread", cleanPK}}
		if len(c.PQEncKeyBytes) > 0 {
			tags = append(tags, []string{"pq_ek", hex.EncodeToString(c.PQEncKeyBytes)})
		}
		if len(c.PQ2EncKeyBytes) > 0 && c.PQ2Alg != "" {
			tags = append(tags, []string{"pq2_ek", c.PQ2Alg, crypto.EncodePQ2Base64(c.PQ2EncKeyBytes)})
		}
		tags = append(tags, []string{"caps", "ratchet_v1"})

		peerPQKey, hasPQ := c.GetPeerPQKey(cleanPK)
		isPQC := hasPQ && len(peerPQKey) == crypto.PQEncapsulationKeySize768
		peerPQ2Alg, peerPQ2Key, _ := c.GetPeerPQ2Key(cleanPK)

		// Send unratcheted NIP-59/PQC Gift Wrap so the peer is guaranteed to decrypt the recovered message
		// immediately while leaving the Double Ratchet session clean for the next normal message.
		_ = c.WithPrivKey(func(priv []byte) error {
			if isPQC {
				if gw, err := crypto.WrapGiftPQ2(priv, targetPKBytes, peerPQKey, peerPQ2Alg, peerPQ2Key, models.KIND_RUMOR, payloadText, tags); err == nil {
					c.BroadcastRelayOnly(gw)
				}
				if gwLive, err := crypto.WrapGiftPQ2WithOuterKind(priv, targetPKBytes, peerPQKey, peerPQ2Alg, peerPQ2Key, models.KIND_RUMOR, models.KIND_EPHEMERAL_DM, payloadText, tags); err == nil {
					c.BroadcastRelayOnly(gwLive)
				}
			} else {
				if gw, err := crypto.WrapGift(priv, targetPKBytes, models.KIND_RUMOR, payloadText, tags); err == nil {
					c.BroadcastRelayOnly(gw)
				}
				if gwLive, err := crypto.WrapGiftWithOuterKind(priv, targetPKBytes, models.KIND_RUMOR, models.KIND_EPHEMERAL_DM, payloadText, tags); err == nil {
					c.BroadcastRelayOnly(gwLive)
				}
			}
			return nil
		})
		logger.Log("RATCHET_RESEND", "Auto-resent recent message (ts=%d) to %s after ratchet reset", m.TS, cleanPK[:min(8, len(cleanPK))])
	}
}

// SendRatchetResetSignal sends an unratcheted protocol signal to peerPK notifying that
// the Double Ratchet session should be reset/re-initialized.
func (c *NostrClient) SendRatchetResetSignal(targetPK string) error {
	if c == nil || targetPK == "" {
		return errors.New("empty target pubkey")
	}
	cleanPK := strings.ToLower(strings.TrimSpace(targetPK))
	resolvedPK := strings.ToLower(c.ResolveTargetPubkey(cleanPK))
	if resolvedPK != "" {
		cleanPK = resolvedPK
	}
	targetPKBytes, err := hex.DecodeString(cleanPK)
	if err != nil || len(targetPKBytes) != 32 {
		return errors.New("invalid target pubkey")
	}

	lastRatchetResetMu.Lock()
	if lastT, ok := lastRatchetResetSent[cleanPK]; ok && time.Since(lastT) < 30*time.Second {
		lastRatchetResetMu.Unlock()
		return nil // Rate-limited to at most 1 signal every 30 seconds
	}
	lastRatchetResetSent[cleanPK] = time.Now()
	lastRatchetResetMu.Unlock()

	// 1. Delete local session
	if c.RatchetMgr != nil {
		c.RatchetMgr.DeleteSession(cleanPK)
	}
	if c.Storage != nil {
		_ = c.Storage.DeleteRatchetSession(cleanPK)
	}

	myPKHex := hex.EncodeToString(c.PubKeyBytes)
	nowTS := clock.Unix()
	resetID := fmt.Sprintf("rr_%d_%s", time.Now().UnixNano(), myPKHex[:min(8, len(myPKHex))])
	sigMap := map[string]interface{}{
		"p2p_chat_signal": "ratchet_reset",
		"reset_id":        resetID,
		"reason":          "session_resync",
		"ts":              nowTS,
	}
	sigBytes, _ := json.Marshal(sigMap)
	paddedSig, _ := padding.PadPayload(sigBytes)

	tags := [][]string{
		{"p", cleanPK},
		{"signal", "ratchet_reset"},
		{"caps", "ratchet_v1"},
	}
	if len(c.PQEncKeyBytes) > 0 {
		tags = append(tags, []string{"pq_ek", hex.EncodeToString(c.PQEncKeyBytes)})
	}
	if len(c.PQ2EncKeyBytes) > 0 && c.PQ2Alg != "" {
		tags = append(tags, []string{"pq2_ek", c.PQ2Alg, crypto.EncodePQ2Base64(c.PQ2EncKeyBytes)})
	}

	// Send via NIP-59 Gift Wrap (unratcheted, Kind 1059)
	_ = c.WithPrivKey(func(priv []byte) error {
		if gw, err := crypto.WrapGift(priv, targetPKBytes, models.KIND_RUMOR, string(paddedSig), tags); err == nil {
			c.BroadcastEvent(gw)
		}

		// Also send via NIP-59 Gift Wrap on ephemeral Kind 20004 for immediate delivery across all relays (including standby gvoice_ subs)
		if gwLive, err := crypto.WrapGiftWithOuterKind(priv, targetPKBytes, models.KIND_RUMOR, models.KIND_EPHEMERAL_DM, string(paddedSig), tags); err == nil {
			c.BroadcastRelayOnly(gwLive)
		}
		return nil
	})

	logger.Log("RATCHET_RESET_TX", "Sent ratchet reset signal (id=%s) to peer %s", resetID, cleanPK[:min(8, len(cleanPK))])
	return nil
}

// ResetRatchetSession clears the Double Ratchet session locally, sends a reset signal to the peer,
// and injects a local informational message into the chat.
func (c *NostrClient) ResetRatchetSession(peerPK string) error {
	if c == nil || peerPK == "" {
		return errors.New("empty peer pubkey")
	}
	cleanPK := strings.ToLower(strings.TrimSpace(peerPK))
	resolvedPK := strings.ToLower(c.ResolveTargetPubkey(cleanPK))
	if resolvedPK != "" {
		cleanPK = resolvedPK
	}

	// Clear rate limit for explicit manual reset
	lastRatchetResetMu.Lock()
	delete(lastRatchetResetSent, cleanPK)
	lastRatchetResetMu.Unlock()

	// Send reset signal (also deletes local session)
	_ = c.SendRatchetResetSignal(cleanPK)

	peerNick := cleanPK[:min(8, len(cleanPK))]
	if c.Storage != nil {
		if n := c.Storage.ResolveNick(cleanPK); n != "" {
			peerNick = n
		}
	}

	c.MarkSnapshotDirty()
	c.SetStatus(fmt.Sprintf("🔄 Encryption session with <%s> reset", peerNick))
	return nil
}
