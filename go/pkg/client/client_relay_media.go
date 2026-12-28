package client

import (
	"context"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"nostr_bbs/pkg/clock"
	"nostr_bbs/pkg/crypto"
	"nostr_bbs/pkg/logger"
	"nostr_bbs/pkg/media"
	"nostr_bbs/pkg/models"
	"nostr_bbs/pkg/p2pfile"
)

const (
	// MediaTransportAuto tries Blossom first and automatically falls back to Nostr relay chunks (<= 50 MiB).
	MediaTransportAuto = "auto"
	// MediaTransportRelayOnly publishes <= 50 MiB attachments directly to Nostr relays without contacting Blossom.
	MediaTransportRelayOnly = "relay_only"

	relayMediaBatchSize       = 8
	relayMediaFetchBatchSize  = 32
	relayMediaMaxReplicas     = 3
	relayMediaReqDedupWindow  = 60 * time.Second
)

type relayMediaResumeState struct {
	mu        sync.Mutex
	ref       *media.RelayMediaRef
	events    []*models.Event
	confirmed map[int]bool
}

// GetMediaTransportMode returns the active media transport mode ("auto" or "relay_only").
func (c *NostrClient) GetMediaTransportMode() string {
	if c == nil {
		return MediaTransportAuto
	}
	c.mu.RLock()
	m := c.mediaTransportMode
	c.mu.RUnlock()
	if m == MediaTransportRelayOnly {
		return MediaTransportRelayOnly
	}
	return MediaTransportAuto
}

// SetMediaTransportMode updates the media transport mode ("auto" or "relay_only").
func (c *NostrClient) SetMediaTransportMode(mode string) {
	if c == nil {
		return
	}
	norm := MediaTransportAuto
	if strings.EqualFold(strings.TrimSpace(mode), MediaTransportRelayOnly) {
		norm = MediaTransportRelayOnly
	}
	c.mu.Lock()
	c.mediaTransportMode = norm
	c.mu.Unlock()
}

// CheckBlossomAvailability probes configured Blossom servers using the client's TorManager.
func (c *NostrClient) CheckBlossomAvailability(ctx context.Context) *media.BlossomAvailabilityReport {
	return c.CheckBlossomAvailabilityWithServers(ctx, nil)
}

// CheckBlossomAvailabilityWithServers probes the given Blossom servers (or defaults if empty).
func (c *NostrClient) CheckBlossomAvailabilityWithServers(ctx context.Context, servers []string) *media.BlossomAvailabilityReport {
	if c == nil {
		return media.CheckBlossomAvailability(ctx, nil, servers)
	}
	return media.CheckBlossomAvailability(ctx, c.TorMgr, servers)
}

func (c *NostrClient) collectRelayURLsForMedia(extra []string) []string {
	seen := make(map[string]bool)
	var out []string
	add := func(u string) {
		u = strings.TrimSpace(u)
		if u == "" || seen[u] {
			return
		}
		if !strings.HasPrefix(u, "ws://") && !strings.HasPrefix(u, "wss://") {
			return
		}
		seen[u] = true
		out = append(out, u)
	}
	for _, u := range extra {
		add(u)
	}
	if c != nil {
		c.mu.RLock()
		for u, rc := range c.RelayConns {
			if rc != nil && rc.IsConnected() {
				add(u)
			}
		}
		for u := range c.ConnectedRelays {
			add(u)
		}
		for u := range c.RelayConns {
			add(u)
		}
		c.mu.RUnlock()
	}
	return out
}

func (c *NostrClient) dialRelayMediaWS(ctx context.Context, relayURL string) (*WSConn, error) {
	u, err := url.Parse(relayURL)
	if err != nil {
		return nil, err
	}
	host := u.Host
	if !strings.Contains(host, ":") {
		if u.Scheme == "wss" {
			host += ":443"
		} else {
			host += ":80"
		}
	}

	dialCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()

	var rawConn net.Conn
	if c != nil && c.TorMgr != nil {
		rawConn, err = c.TorMgr.DialContext(dialCtx, "tcp", host)
	} else {
		var d net.Dialer
		rawConn, err = d.DialContext(dialCtx, "tcp", host)
	}
	if err != nil {
		return nil, err
	}

	if u.Scheme == "wss" {
		tlsConn := tls.Client(rawConn, &tls.Config{
			ServerName: u.Hostname(),
			MinVersion: tls.VersionTLS12,
		})
		_ = tlsConn.SetDeadline(time.Now().Add(8 * time.Second))
		if err := tlsConn.Handshake(); err != nil {
			_ = tlsConn.Close()
			return nil, fmt.Errorf("TLS handshake failed: %w", err)
		}
		_ = tlsConn.SetDeadline(time.Time{})
		rawConn = tlsConn
	}

	ws, err := newWSClientWithTimeout(rawConn, u, 8*time.Second)
	if err != nil {
		_ = rawConn.Close()
		return nil, err
	}
	ws.SetReadTimeout(12 * time.Second)
	return ws, nil
}

func publishRelayMediaBatch(ctx context.Context, ws *WSConn, events []*models.Event) (accepted map[string]bool, rejected map[string]string, err error) {
	accepted = make(map[string]bool, len(events))
	rejected = make(map[string]string)
	if ws == nil || len(events) == 0 {
		return accepted, rejected, nil
	}

	pending := make(map[string]bool, len(events))
	for _, ev := range events {
		if ev == nil {
			continue
		}
		payload, mErr := json.Marshal([]interface{}{"EVENT", ev})
		if mErr != nil {
			continue
		}
		if wErr := ws.WriteText(string(payload)); wErr != nil {
			return accepted, rejected, wErr
		}
		pending[ev.ID] = true
	}

	waitDur := 6*time.Second + time.Duration(len(events))*250*time.Millisecond
	if waitDur > 20*time.Second {
		waitDur = 20 * time.Second
	}
	deadline := time.Now().Add(waitDur)
	ws.SetReadTimeout(waitDur)

	for len(pending) > 0 {
		if ctx.Err() != nil {
			return accepted, rejected, ctx.Err()
		}
		if time.Now().After(deadline) {
			return accepted, rejected, fmt.Errorf("timeout waiting for %d/%d OK confirmations", len(pending), len(events))
		}
		rem := time.Until(deadline)
		if rem <= 0 {
			rem = 100 * time.Millisecond
		}
		ws.SetReadTimeout(rem)
		msg, rErr := ws.ReadText()
		if rErr != nil {
			return accepted, rejected, rErr
		}
		var raw []json.RawMessage
		if err := json.Unmarshal([]byte(msg), &raw); err != nil || len(raw) < 2 {
			continue
		}
		var cmd string
		_ = json.Unmarshal(raw[0], &cmd)
		if cmd == "OK" && len(raw) >= 3 {
			var evID string
			var ok bool
			var reason string
			_ = json.Unmarshal(raw[1], &evID)
			_ = json.Unmarshal(raw[2], &ok)
			if len(raw) >= 4 {
				_ = json.Unmarshal(raw[3], &reason)
			}
			if pending[evID] {
				delete(pending, evID)
				if ok {
					accepted[evID] = true
				} else {
					rejected[evID] = reason
				}
			}
		}
	}
	return accepted, rejected, nil
}

func fetchRelayMediaBatch(ctx context.Context, ws *WSConn, pubKeyHex, blobID string, dTags []string) (map[int]*models.Event, error) {
	found := make(map[int]*models.Event, len(dTags))
	if ws == nil || len(dTags) == 0 {
		return found, nil
	}
	subID := fmt.Sprintf("rm_%d", time.Now().UnixNano()%1000000)
	filter := map[string]interface{}{
		"authors": []string{pubKeyHex},
		"kinds":   []int{media.RelayMediaChunkKind},
		"#d":      dTags,
	}
	reqBytes, err := json.Marshal([]interface{}{"REQ", subID, filter})
	if err != nil {
		return found, err
	}
	if err := ws.WriteText(string(reqBytes)); err != nil {
		return found, err
	}
	defer func() {
		closeBytes, _ := json.Marshal([]interface{}{"CLOSE", subID})
		_ = ws.WriteText(string(closeBytes))
	}()

	deadline := time.Now().Add(15 * time.Second)
	prefix := blobID + ":"
	for {
		if ctx.Err() != nil {
			return found, ctx.Err()
		}
		rem := time.Until(deadline)
		if rem <= 0 {
			return found, nil
		}
		ws.SetReadTimeout(rem)
		msg, rErr := ws.ReadText()
		if rErr != nil {
			return found, rErr
		}
		var raw []json.RawMessage
		if err := json.Unmarshal([]byte(msg), &raw); err != nil || len(raw) < 2 {
			continue
		}
		var cmd string
		_ = json.Unmarshal(raw[0], &cmd)
		switch cmd {
		case "EVENT":
			if len(raw) >= 3 {
				var ev models.Event
				if err := json.Unmarshal(raw[2], &ev); err == nil && ev.Kind == media.RelayMediaChunkKind && strings.EqualFold(ev.PubKey, pubKeyHex) {
					for _, tag := range ev.Tags {
						if len(tag) >= 2 && tag[0] == "d" && strings.HasPrefix(tag[1], prefix) {
							if idx, err := strconv.Atoi(strings.TrimPrefix(tag[1], prefix)); err == nil && idx >= 0 {
								found[idx] = &ev
							}
							break
						}
					}
				}
			}
		case "EOSE":
			var sid string
			_ = json.Unmarshal(raw[1], &sid)
			if sid == subID {
				return found, nil
			}
		}
	}
}

// UploadFileViaNostrRelays encrypts filePath (<= 50 MiB) into 32 KiB Kind 30101 Chunked AEAD v2
// events and publishes them in pipelined batches with NIP-20 OK tracking, capability probing,
// adaptive rate-limit backoff, and missing-chunk resume keyed by sessionID.
func (c *NostrClient) UploadFileViaNostrRelays(ctx context.Context, sessionID, filePath, fileName string, onProgress func(uploaded, total int64)) (*media.MediaRef, error) {
	fi, err := os.Stat(filePath)
	if err != nil {
		return nil, fmt.Errorf("failed to stat file: %w", err)
	}
	if fi.Size() <= 0 {
		return nil, errors.New("empty file")
	}
	if fi.Size() > media.MaxRelayMediaBytes {
		return nil, fmt.Errorf("%w: file is %d bytes (max %d)", media.ErrRelayMediaSizeLimitExceeded, fi.Size(), media.MaxRelayMediaBytes)
	}

	candidateRelays := c.collectRelayURLsForMedia(nil)
	if len(candidateRelays) == 0 {
		return nil, errors.New("no Nostr relays configured for relay media upload")
	}

	// Reuse prior chunk set if retrying a partially uploaded session
	var state *relayMediaResumeState
	if sessionID != "" {
		c.mu.Lock()
		if c.relayMediaSessions == nil {
			c.relayMediaSessions = make(map[string]*relayMediaResumeState)
		}
		state = c.relayMediaSessions[sessionID]
		c.mu.Unlock()
	}
	if state == nil {
		ref, events, encErr := media.EncryptFileToRelayMediaChunks(filePath, fileName, candidateRelays)
		if encErr != nil {
			return nil, encErr
		}
		state = &relayMediaResumeState{
			ref:       ref,
			events:    events,
			confirmed: make(map[int]bool, len(events)),
		}
		if sessionID != "" {
			c.mu.Lock()
			if len(c.relayMediaSessions) >= 4 {
				for k := range c.relayMediaSessions {
					delete(c.relayMediaSessions, k)
					break
				}
			}
			c.relayMediaSessions[sessionID] = state
			c.mu.Unlock()
		}
	}

	state.mu.Lock()
	totalChunks := len(state.events)
	probeIdx := -1
	for i := 0; i < totalChunks; i++ {
		if !state.confirmed[i] {
			probeIdx = i
			break
		}
	}
	state.mu.Unlock()

	if probeIdx == -1 {
		return buildMediaRefFromRelayRef(state.ref), nil
	}

	// 1. Capability probe: publish probeIdx to candidate relays, keep up to relayMediaMaxReplicas that ACK OK: true
	type relayConnWrap struct {
		url string
		ws  *WSConn
	}
	var accepting []*relayConnWrap
	var lastReject string
	probeEv := state.events[probeIdx]

	for _, rURL := range candidateRelays {
		if len(accepting) >= relayMediaMaxReplicas {
			break
		}
		if ctx.Err() != nil {
			break
		}
		ws, dErr := c.dialRelayMediaWS(ctx, rURL)
		if dErr != nil {
			lastReject = dErr.Error()
			continue
		}
		acc, rej, pErr := publishRelayMediaBatch(ctx, ws, []*models.Event{probeEv})
		if pErr == nil && acc[probeEv.ID] {
			accepting = append(accepting, &relayConnWrap{url: rURL, ws: ws})
		} else {
			if rReason, ok := rej[probeEv.ID]; ok && rReason != "" {
				lastReject = fmt.Sprintf("%s: %s", rURL, rReason)
			} else if pErr != nil {
				lastReject = fmt.Sprintf("%s: %v", rURL, pErr)
			}
			ws.Close()
		}
	}

	defer func() {
		for _, rw := range accepting {
			if rw != nil && rw.ws != nil {
				rw.ws.Close()
			}
		}
	}()

	if len(accepting) == 0 {
		return nil, fmt.Errorf("no connected Nostr relay accepted Kind %d media chunks (%s)", media.RelayMediaChunkKind, lastReject)
	}

	state.mu.Lock()
	state.confirmed[probeIdx] = true
	confirmedCount := len(state.confirmed)
	state.mu.Unlock()

	totalSize := state.ref.Size
	reportProg := func(doneChunks int) {
		if onProgress == nil {
			return
		}
		doneBytes := int64(doneChunks) * state.ref.ChunkSize
		if doneBytes > totalSize {
			doneBytes = totalSize
		}
		onProgress(doneBytes, totalSize)
	}
	reportProg(confirmedCount)

	// 2. Collect remaining unconfirmed chunk indices
	var remaining []int
	state.mu.Lock()
	for i := 0; i < totalChunks; i++ {
		if !state.confirmed[i] {
			remaining = append(remaining, i)
		}
	}
	state.mu.Unlock()

	// 3. Publish remaining chunks in pipelined batches with adaptive rate-limit backoff
	for offset := 0; offset < len(remaining); offset += relayMediaBatchSize {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		end := offset + relayMediaBatchSize
		if end > len(remaining) {
			end = len(remaining)
		}
		batchIdxs := remaining[offset:end]
		pendingIdxs := append([]int{}, batchIdxs...)

		backoff := 150 * time.Millisecond
		for attempt := 0; attempt < 4 && len(pendingIdxs) > 0; attempt++ {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			batchEvs := make([]*models.Event, 0, len(pendingIdxs))
			evIDToIdx := make(map[string]int, len(pendingIdxs))
			for _, idx := range pendingIdxs {
				ev := state.events[idx]
				batchEvs = append(batchEvs, ev)
				evIDToIdx[ev.ID] = idx
			}

			var batchMu sync.Mutex
			batchConfirmed := make(map[int]bool)
			sawRateLimit := false
			var wg sync.WaitGroup
			for _, rw := range accepting {
				if rw == nil || rw.ws == nil {
					continue
				}
				wg.Add(1)
				go func(target *relayConnWrap) {
					defer wg.Done()
					acc, rej, bErr := publishRelayMediaBatch(ctx, target.ws, batchEvs)
					batchMu.Lock()
					defer batchMu.Unlock()
					for id := range acc {
						if idx, ok := evIDToIdx[id]; ok {
							batchConfirmed[idx] = true
						}
					}
					for _, reason := range rej {
						low := strings.ToLower(reason)
						if strings.Contains(low, "rate") || strings.Contains(low, "slow") || strings.Contains(low, "limit") {
							sawRateLimit = true
						}
					}
					if bErr != nil {
						logger.Log("RELAY_MEDIA", "Batch publish warning on %s: %v", target.url, bErr)
					}
				}(rw)
			}
			wg.Wait()

			state.mu.Lock()
			for idx := range batchConfirmed {
				state.confirmed[idx] = true
			}
			confirmedCount = len(state.confirmed)
			state.mu.Unlock()
			reportProg(confirmedCount)

			var nextPending []int
			for _, idx := range pendingIdxs {
				if !batchConfirmed[idx] {
					nextPending = append(nextPending, idx)
				}
			}
			pendingIdxs = nextPending
			if len(pendingIdxs) > 0 {
				if sawRateLimit && backoff < 2*time.Second {
					backoff *= 2
				}
				select {
				case <-ctx.Done():
					return nil, ctx.Err()
				case <-time.After(backoff):
				}
			}
		}

		if len(pendingIdxs) > 0 {
			return nil, fmt.Errorf("relay media upload interrupted: %d/%d chunks confirmed (retry will resume missing chunks)", confirmedCount, totalChunks)
		}
	}

	// All chunks confirmed! Finalize URL with accepting relays and clear resume state
	acceptingURLs := make([]string, 0, len(accepting))
	for _, rw := range accepting {
		acceptingURLs = append(acceptingURLs, rw.url)
	}
	state.ref.Relays = acceptingURLs
	state.ref.URL = media.ConstructNostrMediaURL(
		state.ref.BlobID,
		state.ref.PubKeyHex,
		state.ref.KeyHex,
		state.ref.NonceHex,
		state.ref.ChunkSize,
		state.ref.TotalChunks,
		state.ref.OriginalX,
		state.ref.MimeType,
		state.ref.FileName,
		state.ref.Size,
		acceptingURLs,
	)

	if sessionID != "" {
		c.mu.Lock()
		delete(c.relayMediaSessions, sessionID)
		c.mu.Unlock()
	}

	return buildMediaRefFromRelayRef(state.ref), nil
}

func buildMediaRefFromRelayRef(r *media.RelayMediaRef) *media.MediaRef {
	if r == nil {
		return nil
	}
	return &media.MediaRef{
		URL:         r.URL,
		DownloadURL: r.URL,
		Version:     media.MediaVersionV2,
		ChunkSize:   r.ChunkSize,
		KeyHex:      r.KeyHex,
		NonceHex:    r.NonceHex,
		OriginalX:   r.OriginalX,
		MimeType:    r.MimeType,
		FileName:    r.FileName,
		Size:        r.Size,
	}
}

// DownloadRelayMediaToFile fetches all Kind 30101 chunks for a nostr-media:// URL from
// hinted and connected Nostr relays, verifies GCM + SHA-256, and writes plaintext to a 0600 temp file.
func (c *NostrClient) DownloadRelayMediaToFile(ctx context.Context, mediaURL string, onProgress func(downloaded, total int64)) (string, *media.MediaRef, error) {
	ref, err := media.ParseNostrMediaURL(mediaURL)
	if err != nil {
		return "", nil, err
	}

	relays := c.collectRelayURLsForMedia(ref.Relays)
	if len(relays) == 0 {
		return "", nil, errors.New("no Nostr relays available to download relay media")
	}

	chunks := make(map[int]*models.Event, ref.TotalChunks)
	for _, rURL := range relays {
		if len(chunks) >= ref.TotalChunks {
			break
		}
		if ctx.Err() != nil {
			return "", nil, ctx.Err()
		}
		ws, dErr := c.dialRelayMediaWS(ctx, rURL)
		if dErr != nil {
			continue
		}

		// Collect missing chunk indices
		var missing []int
		for i := 0; i < ref.TotalChunks; i++ {
			if _, ok := chunks[i]; !ok {
				missing = append(missing, i)
			}
		}

		for offset := 0; offset < len(missing); offset += relayMediaFetchBatchSize {
			if ctx.Err() != nil {
				ws.Close()
				return "", nil, ctx.Err()
			}
			end := offset + relayMediaFetchBatchSize
			if end > len(missing) {
				end = len(missing)
			}
			dTags := make([]string, 0, end-offset)
			for _, idx := range missing[offset:end] {
				dTags = append(dTags, fmt.Sprintf("%s:%d", ref.BlobID, idx))
			}
			got, fErr := fetchRelayMediaBatch(ctx, ws, ref.PubKeyHex, ref.BlobID, dTags)
			for idx, ev := range got {
				if idx < 0 || idx >= ref.TotalChunks || ev == nil {
					continue
				}
				if _, exists := chunks[idx]; !exists {
					if crypto.VerifyNostrEvent(ev) == nil {
						chunks[idx] = ev
					}
				}
			}
			if onProgress != nil {
				doneBytes := int64(len(chunks)) * ref.ChunkSize
				if doneBytes > ref.Size {
					doneBytes = ref.Size
				}
				onProgress(doneBytes, ref.Size)
			}
			if fErr != nil {
				break
			}
		}
		ws.Close()
	}

	if len(chunks) < ref.TotalChunks {
		return "", nil, fmt.Errorf("incomplete relay media download: got %d/%d chunks", len(chunks), ref.TotalChunks)
	}

	decPath, err := media.AssembleAndDecryptRelayMediaToFile(ref, chunks, "")
	if err != nil {
		return "", nil, err
	}
	return decPath, buildMediaRefFromRelayRef(ref), nil
}

// uploadMediaWithFallback routes outgoing media according to mediaTransportMode ("auto" vs "relay_only").
func (c *NostrClient) uploadMediaWithFallback(
	ctx context.Context,
	sessionID string,
	filePath string,
	fileName string,
	totalSize int64,
	inlineBytes []byte,
	onProg func(uploaded, total int64),
) (*media.MediaRef, error) {
	mode := c.GetMediaTransportMode()

	if mode == MediaTransportRelayOnly {
		return c.UploadFileViaNostrRelays(ctx, sessionID, filePath, fileName, onProg)
	}

	var ref *media.MediaRef
	var upErr error
	if totalSize <= media.MediaV2ThresholdBytes && len(inlineBytes) > 0 {
		csCfgOut := c.GetContentSecurityConfig(c.TorMgr != nil && !c.TorMgr.AllowDirectFallback)
		processed, cleanName := media.ProcessOutboundAttachment(inlineBytes, fileName, csCfgOut)
		_ = c.WithPrivKey(func(priv []byte) error {
			ref, upErr = media.UploadEncryptedMediaWithProgress(ctx, c.TorMgr, "", processed, cleanName, priv, hex.EncodeToString(c.PubKeyBytes), onProg)
			return upErr
		})
	} else {
		cleanName := media.SanitizeFilename(fileName)
		_ = c.WithPrivKey(func(priv []byte) error {
			ref, upErr = media.UploadEncryptedMediaFile(ctx, c.TorMgr, "", filePath, cleanName, priv, hex.EncodeToString(c.PubKeyBytes), onProg)
			return upErr
		})
	}

	if upErr == nil && ref != nil {
		return ref, nil
	}

	// Do not fall back on user cancel or local filesystem errors
	if errors.Is(upErr, context.Canceled) || ctx.Err() == context.Canceled || media.IsPermanentUploadError(upErr) {
		return nil, upErr
	}

	// Automatic fallback to asynchronous Nostr relay chunks when Blossom fails/is blocked
	if totalSize > media.MaxRelayMediaBytes {
		return nil, fmt.Errorf("%w (Blossom unreachable: %v)", media.ErrRelayMediaSizeLimitExceeded, upErr)
	}

	logger.Log("RELAY_MEDIA", "Blossom upload failed (%v); falling back to Nostr relay chunks for %s (%d bytes)", upErr, fileName, totalSize)
	c.SetStatus(fmt.Sprintf("📡 Blossom unavailable — uploading '%s' via Nostr relays...", fileName))
	relayRef, relayErr := c.UploadFileViaNostrRelays(ctx, sessionID, filePath, fileName, onProg)
	if relayErr != nil {
		return nil, fmt.Errorf("Blossom failed (%v) and Nostr relay fallback failed (%v)", upErr, relayErr)
	}
	return relayRef, nil
}

// RequestMediaViaRelays sends an E2E-encrypted media_relay_request signal to the sender of msgID
// asking them to re-publish the <= 50 MiB attachment via Kind 30101 Nostr relay chunks.
func (c *NostrClient) RequestMediaViaRelays(msgID string) error {
	if c == nil || strings.TrimSpace(msgID) == "" {
		return errors.New("invalid message ID")
	}
	msg := c.FindMessageByID(msgID)
	if msg == nil {
		return errors.New("message not found")
	}
	if !msg.IsE2E || msg.IsGroupChat {
		return errors.New("relay re-upload request is supported for 1:1 E2E chats only")
	}
	senderPK := strings.ToLower(strings.TrimSpace(msg.FromPK))
	if len(senderPK) != 64 {
		return errors.New("sender public key unavailable")
	}

	var origSHA string
	var fileSize int64
	if msg.MediaAttachment != nil {
		origSHA = msg.MediaAttachment.OriginalX
		fileSize = msg.MediaAttachment.Size
		if (origSHA == "" || fileSize == 0) && msg.MediaAttachment.URL != "" {
			if parsed, err := media.ParseMediaURLWithFragment(msg.MediaAttachment.URL); err == nil && parsed != nil {
				if origSHA == "" {
					origSHA = parsed.OriginalX
				}
				if fileSize == 0 {
					fileSize = parsed.Size
				}
			}
		}
	}
	if fileSize > media.MaxRelayMediaBytes {
		return media.ErrRelayMediaSizeLimitExceeded
	}

	payloadMap := map[string]interface{}{
		"media_relay_request": true,
		"msg_id":              msg.ID,
		"orig_sha256":         strings.ToLower(strings.TrimSpace(origSHA)),
		"file_size":           fileSize,
		"ts":                  clock.Unix(),
	}
	return c.sendEncryptedControlSignal(senderPK, "media_relay_request", payloadMap)
}

func (c *NostrClient) sendEncryptedControlSignal(targetPK, signalType string, payloadMap map[string]interface{}) error {
	targetPKBytes, err := hex.DecodeString(targetPK)
	if err != nil || len(targetPKBytes) != 32 {
		return errors.New("invalid target pubkey")
	}
	rawJSON, err := json.Marshal(payloadMap)
	if err != nil {
		return err
	}
	var encBody string
	var encErr error
	_ = c.WithPrivKey(func(priv []byte) error {
		encBody, encErr = crypto.AEADEncrypt(priv, targetPKBytes, string(rawJSON), crypto.DefaultAEADDomain)
		return encErr
	})
	if encErr != nil {
		return encErr
	}
	c.mu.RLock()
	myNick := c.Nickname
	c.mu.RUnlock()
	tags := [][]string{
		{"p", targetPK},
		{"nick", myNick},
		{"file_signal", signalType},
	}
	ev4 := c.CreateEvent(4, encBody, tags)
	c.BroadcastEvent(ev4)
	evEph := c.CreateEvent(20004, encBody, tags)
	c.BroadcastEvent(evEph)
	return nil
}

// handleMediaRelayRequest authenticates and fulfills a recipient's request to re-upload a <= 50 MiB
// attachment via Kind 30101 Nostr relay chunks when Blossom is blocked for the recipient.
func (c *NostrClient) handleMediaRelayRequest(requesterPK string, payload map[string]interface{}) {
	requesterPK = strings.ToLower(strings.TrimSpace(requesterPK))
	if len(requesterPK) != 64 {
		return
	}
	msgID, _ := payload["msg_id"].(string)
	origSHA, _ := payload["orig_sha256"].(string)
	origSHA = strings.ToLower(strings.TrimSpace(origSHA))
	if msgID == "" && origSHA == "" {
		return
	}

	// Rate-limit / deduplicate rapid requests per (requesterPK, msgID/sha)
	dedupKey := requesterPK + ":" + msgID + ":" + origSHA
	now := time.Now()
	c.mu.Lock()
	if c.relayMediaReqDedup == nil {
		c.relayMediaReqDedup = make(map[string]time.Time)
	}
	if last, ok := c.relayMediaReqDedup[dedupKey]; ok && now.Sub(last) < relayMediaReqDedupWindow {
		c.mu.Unlock()
		return
	}

	// Authenticate: requesterPK MUST be the actual recipient (PeerPK) of an outgoing message or transfer
	var localPath string
	var fileName string
	matchedMsgID := msgID
	myPK := strings.ToLower(hex.EncodeToString(c.PubKeyBytes))

	if thread := c.ChatThreads[requesterPK]; thread != nil {
		for i := len(thread) - 1; i >= 0; i-- {
			m := thread[i]
			if m == nil || !strings.EqualFold(m.FromPK, myPK) {
				continue
			}
			idMatch := msgID != "" && m.ID == msgID
			shaMatch := origSHA != "" && m.MediaAttachment != nil && strings.EqualFold(m.MediaAttachment.OriginalX, origSHA)
			if idMatch || shaMatch {
				if m.ImageAttachment != nil {
					if p, ok := m.ImageAttachment["path"].(string); ok && p != "" {
						localPath = p
					}
					if n, ok := m.ImageAttachment["name"].(string); ok && n != "" {
						fileName = n
					}
				}
				if matchedMsgID == "" {
					matchedMsgID = m.ID
				}
				break
			}
		}
	}

	if localPath == "" {
		for i := len(c.TransfersList) - 1; i >= 0; i-- {
			it := c.TransfersList[i]
			if it == nil || it.Direction != p2pfile.DirOutgoing || !strings.EqualFold(it.PeerPK, requesterPK) {
				continue
			}
			if it.FilePath != "" {
				shaMatched := origSHA != "" && it.Offer != nil && strings.EqualFold(it.Offer.SHA256, origSHA)
				idMatched := msgID != "" && it.ID != "" && (it.ID == msgID || strings.Contains(msgID, it.ID))
				if shaMatched || idMatched {
					localPath = it.FilePath
					fileName = it.FileName
					break
				}
			}
		}
	}

	if localPath == "" {
		c.mu.Unlock()
		return
	}
	c.relayMediaReqDedup[dedupKey] = now
	c.mu.Unlock()

	fi, err := os.Stat(localPath)
	if err != nil || fi.Size() <= 0 || fi.Size() > media.MaxRelayMediaBytes {
		return
	}
	if fileName == "" {
		fileName = filepath.Base(localPath)
	}

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
		defer cancel()
		// Pass empty sessionID for one-shot background re-upload so failed attempts do not retain chunk slices in RAM.
		ref, upErr := c.UploadFileViaNostrRelays(ctx, "", localPath, fileName, nil)
		if upErr != nil || ref == nil {
			logger.Log("RELAY_MEDIA", "Failed fulfilling media_relay_request for %s: %v", matchedMsgID, upErr)
			return
		}
		readyMap := map[string]interface{}{
			"media_relay_ready": true,
			"msg_id":            matchedMsgID,
			"orig_sha256":       ref.OriginalX,
			"nostr_media_url":   ref.URL,
			"file_name":         ref.FileName,
			"size":              ref.Size,
			"mime_type":         ref.MimeType,
			"ts":                clock.Unix(),
		}
		if err := c.sendEncryptedControlSignal(requesterPK, "media_relay_ready", readyMap); err != nil {
			logger.Log("RELAY_MEDIA", "Failed sending media_relay_ready: %v", err)
		}
	}()
}

// handleMediaRelayReady updates the matching message's MediaAttachment.URL to the nostr-media:// URL
// provided by the original sender so the recipient can download without Blossom.
func (c *NostrClient) handleMediaRelayReady(senderPK string, payload map[string]interface{}) {
	senderPK = strings.ToLower(strings.TrimSpace(senderPK))
	nostrURL, _ := payload["nostr_media_url"].(string)
	if !media.IsNostrMediaURL(nostrURL) {
		return
	}
	parsed, err := media.ParseNostrMediaURL(nostrURL)
	if err != nil {
		return
	}
	msgID, _ := payload["msg_id"].(string)
	origSHA, _ := payload["orig_sha256"].(string)
	origSHA = strings.ToLower(strings.TrimSpace(origSHA))
	if origSHA == "" {
		origSHA = parsed.OriginalX
	}

	var updatedMsgs []*models.Message
	seenUpdated := make(map[string]bool)
	updateMsg := func(m *models.Message) {
		if m == nil || !strings.EqualFold(m.FromPK, senderPK) {
			return
		}
		idMatch := msgID != "" && m.ID == msgID
		shaMatch := origSHA != "" && m.MediaAttachment != nil && strings.EqualFold(m.MediaAttachment.OriginalX, origSHA)
		if !idMatch && !shaMatch {
			return
		}
		if m.MediaAttachment == nil {
			m.MediaAttachment = &models.MediaAttachment{}
		}
		m.MediaAttachment.URL = nostrURL
		m.MediaAttachment.OriginalX = parsed.OriginalX
		m.MediaAttachment.Size = parsed.Size
		if parsed.MimeType != "" {
			m.MediaAttachment.MimeType = parsed.MimeType
		}
		if parsed.FileName != "" {
			m.MediaAttachment.FileName = parsed.FileName
		}
		if !seenUpdated[m.ID] {
			seenUpdated[m.ID] = true
			cp := *m
			updatedMsgs = append(updatedMsgs, &cp)
		}
	}

	c.mu.Lock()
	if thread := c.ChatThreads[senderPK]; thread != nil {
		for _, m := range thread {
			updateMsg(m)
		}
	}
	for _, m := range c.RawMessages {
		updateMsg(m)
	}
	st := c.Storage
	c.mu.Unlock()

	if len(updatedMsgs) > 0 {
		if st != nil {
			for _, m := range updatedMsgs {
				_ = st.InsertMessage("NETMAIL", m)
			}
		}
		c.SetStatus(fmt.Sprintf("📡 Media '%s' ready via Nostr relays!", parsed.FileName))
		c.MarkSnapshotDirty()
	}
}

// HasAttachmentPath reports whether targetPath matches any local attachment path
// referenced by a message or file transfer owned by this client session.
func (c *NostrClient) HasAttachmentPath(targetPath string) bool {
	if c == nil || strings.TrimSpace(targetPath) == "" {
		return false
	}
	normTarget := filepath.Clean(strings.TrimPrefix(strings.TrimPrefix(targetPath, "file://"), "file:"))
	if abs, err := filepath.Abs(normTarget); err == nil {
		normTarget = abs
	}
	if eval, err := filepath.EvalSymlinks(normTarget); err == nil {
		normTarget = eval
	}
	targetBase := filepath.Base(normTarget)

	// Collect basename-matching candidates under RLock without performing filesystem syscalls while locked.
	var candidates []string
	consider := func(cand string) {
		cand = strings.TrimSpace(cand)
		if cand == "" {
			return
		}
		p := filepath.Clean(strings.TrimPrefix(strings.TrimPrefix(cand, "file://"), "file:"))
		if filepath.Base(p) == targetBase {
			candidates = append(candidates, p)
		}
	}

	c.mu.RLock()
	for _, t := range c.TransfersList {
		if t != nil {
			consider(t.FilePath)
		}
	}
	for _, thread := range c.ChatThreads {
		for _, m := range thread {
			if m != nil && m.ImageAttachment != nil {
				if p, ok := m.ImageAttachment["path"].(string); ok {
					consider(p)
				}
			}
		}
	}
	for _, m := range c.RawMessages {
		if m != nil && m.ImageAttachment != nil {
			if p, ok := m.ImageAttachment["path"].(string); ok {
				consider(p)
			}
		}
	}
	c.mu.RUnlock()

	for _, p := range candidates {
		if abs, err := filepath.Abs(p); err == nil {
			p = abs
		}
		if eval, err := filepath.EvalSymlinks(p); err == nil {
			p = eval
		}
		if p == normTarget {
			return true
		}
	}
	return false
}
