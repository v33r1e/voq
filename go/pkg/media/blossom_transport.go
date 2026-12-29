package media

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"nostr_bbs/pkg/tor"
)

var (
	// BlossomStallCooldown is how long a Blossom server is penalized after stalling or timing out.
	BlossomStallCooldown = 15 * time.Minute
	// BlossomTerminalRejectCooldown is how long a Blossom server is penalized after terminal 401/402/403/415 rejections.
	BlossomTerminalRejectCooldown = 10 * time.Minute
)

type blossomHealthEntry struct {
	cooldownUntil time.Time
	lastReason    string
	lastSuccess   time.Time
	failStreak    int
}

type blossomHealthStore struct {
	mu      sync.RWMutex
	entries map[string]*blossomHealthEntry
}

var blossomHealthCache = &blossomHealthStore{
	entries: make(map[string]*blossomHealthEntry),
}

func normalizeBlossomServerKey(raw string) string {
	return strings.TrimRight(strings.ToLower(strings.TrimSpace(raw)), "/")
}

// RecordBlossomSuccess clears any active cooldown for serverURL and boosts its rank.
func RecordBlossomSuccess(serverURL string) {
	key := normalizeBlossomServerKey(serverURL)
	if key == "" {
		return
	}
	blossomHealthCache.mu.Lock()
	e := blossomHealthCache.entries[key]
	if e == nil {
		e = &blossomHealthEntry{}
		blossomHealthCache.entries[key] = e
	}
	e.cooldownUntil = time.Time{}
	e.lastReason = ""
	e.failStreak = 0
	e.lastSuccess = time.Now()
	blossomHealthCache.mu.Unlock()
}

// RecordBlossomStall records a temporary stall/timeout cooldown for serverURL.
func RecordBlossomStall(serverURL, reason string) {
	key := normalizeBlossomServerKey(serverURL)
	if key == "" {
		return
	}
	cooldown := BlossomStallCooldown
	if cooldown <= 0 {
		cooldown = 15 * time.Minute
	}
	blossomHealthCache.mu.Lock()
	e := blossomHealthCache.entries[key]
	if e == nil {
		e = &blossomHealthEntry{}
		blossomHealthCache.entries[key] = e
	}
	e.failStreak++
	e.cooldownUntil = time.Now().Add(cooldown)
	if reason == "" {
		reason = "stall"
	}
	e.lastReason = reason
	blossomHealthCache.mu.Unlock()
}

// RecordBlossomReject records a terminal rejection cooldown for serverURL (ignoring size-specific 413).
func RecordBlossomReject(serverURL string, statusCode int, reason string) {
	if statusCode == http.StatusRequestEntityTooLarge {
		return
	}
	key := normalizeBlossomServerKey(serverURL)
	if key == "" {
		return
	}
	cooldown := BlossomTerminalRejectCooldown
	if cooldown <= 0 {
		cooldown = 10 * time.Minute
	}
	blossomHealthCache.mu.Lock()
	e := blossomHealthCache.entries[key]
	if e == nil {
		e = &blossomHealthEntry{}
		blossomHealthCache.entries[key] = e
	}
	e.failStreak++
	e.cooldownUntil = time.Now().Add(cooldown)
	if reason == "" {
		reason = fmt.Sprintf("http_%d", statusCode)
	}
	e.lastReason = reason
	blossomHealthCache.mu.Unlock()
}

// IsBlossomInCooldown reports whether serverURL is currently penalized in blossomHealthCache.
func IsBlossomInCooldown(serverURL string) (bool, string) {
	key := normalizeBlossomServerKey(serverURL)
	if key == "" {
		return false, ""
	}
	now := time.Now()
	blossomHealthCache.mu.RLock()
	e := blossomHealthCache.entries[key]
	if e == nil || e.cooldownUntil.IsZero() || !now.Before(e.cooldownUntil) {
		blossomHealthCache.mu.RUnlock()
		return false, ""
	}
	reason := e.lastReason
	blossomHealthCache.mu.RUnlock()
	return true, reason
}

// ResetBlossomHealthCache clears all cached Blossom server health entries (intended for tests and network switches).
func ResetBlossomHealthCache() {
	blossomHealthCache.mu.Lock()
	blossomHealthCache.entries = make(map[string]*blossomHealthEntry)
	blossomHealthCache.mu.Unlock()
}

// RankBlossomServers orders deduplicated Blossom server URLs placing healthy servers first
// (prioritizing recently successful ones while preserving relative priority) and moving
// servers currently in stall/rejection cooldown to the tail.
func RankBlossomServers(servers []string) []string {
	var healthyProven []string
	var healthyUnknown []string
	var penalized []string
	seen := make(map[string]bool, len(servers))
	now := time.Now()

	blossomHealthCache.mu.RLock()
	for _, raw := range servers {
		sClean := strings.TrimRight(strings.TrimSpace(raw), "/")
		if sClean == "" {
			continue
		}
		key := strings.ToLower(sClean)
		if seen[key] {
			continue
		}
		seen[key] = true

		e := blossomHealthCache.entries[key]
		if e != nil && !e.cooldownUntil.IsZero() && now.Before(e.cooldownUntil) {
			penalized = append(penalized, sClean)
		} else if e != nil && !e.lastSuccess.IsZero() {
			healthyProven = append(healthyProven, sClean)
		} else {
			healthyUnknown = append(healthyUnknown, sClean)
		}
	}
	blossomHealthCache.mu.RUnlock()

	ranked := make([]string, 0, len(healthyProven)+len(healthyUnknown)+len(penalized))
	ranked = append(ranked, healthyProven...)
	ranked = append(ranked, healthyUnknown...)
	ranked = append(ranked, penalized...)
	return ranked
}

func buildBlossomServerCandidates(serverBaseURL, mimeType string) []string {
	servers := GetEffectiveBlossomServers()
	isMedia := strings.HasPrefix(mimeType, "image/") || strings.HasPrefix(mimeType, "video/") || strings.HasPrefix(mimeType, "audio/")
	if !isMedia {
		var reordered []string
		for _, s := range servers {
			if strings.Contains(strings.ToLower(s), "nostr.download") {
				reordered = append([]string{s}, reordered...)
			} else {
				reordered = append(reordered, s)
			}
		}
		servers = reordered
	}
	ranked := RankBlossomServers(servers)
	if strings.TrimSpace(serverBaseURL) != "" {
		explicit := strings.TrimRight(strings.TrimSpace(serverBaseURL), "/")
		// Explicit server override always tried first (deduplicated).
		out := []string{explicit}
		for _, s := range ranked {
			if !strings.EqualFold(s, explicit) {
				out = append(out, s)
			}
		}
		return out
	}
	return ranked
}

func extractBlossomServerBase(rawURL string) string {
	idx := strings.Index(rawURL, "://")
	if idx < 0 {
		return ""
	}
	rest := rawURL[idx+3:]
	slash := strings.IndexByte(rest, '/')
	if slash < 0 {
		return rawURL
	}
	return rawURL[:idx+3+slash]
}

// uploadBlobToBlossomServers executes the unified hardened Blossom upload flow shared by v1, v2, and v3:
//  1. Bounded HEAD /<sha256> deduplication & reachability check.
//  2. Bounded BUD-06 HEAD /upload preflight with ephemeral BUD-11 Authorization and single application/octet-stream fallback on 415.
//  3. Streaming PUT /upload protected by StallWatchdog (15s direct / 35s Tor), skipping duplicate PUT /<sha256>
//     on terminal rejections (401/402/403/413/415) and recording server health in blossomHealthCache.
func uploadBlobToBlossomServers(
	ctx context.Context,
	torMgr *tor.TorManager,
	servers []string,
	mimeType string,
	blobHashHex string,
	blobSize int64,
	bodyFactory func() (io.Reader, error),
	uploadPriv []byte,
	uploadPub string,
	onProgress func(uploaded, total int64),
) (blobDownloadURL string, usedServer string, err error) {
	if len(servers) == 0 {
		return "", "", errors.New("no Blossom servers configured")
	}

	var httpClient *http.Client
	if torMgr != nil {
		httpClient = torMgr.GetHTTPClient(0)
	} else {
		httpClient = (&tor.TorManager{}).GetHTTPClient(0)
	}

	preflightTimeout := BlossomPreflightTimeout
	if preflightTimeout <= 0 {
		preflightTimeout = 12 * time.Second
	}
	serverTimeout := CalculateUploadTimeout(blobSize)
	stallTimeout := EffectiveStallTimeout(torMgr)

	initialContentType := strings.TrimSpace(mimeType)
	if initialContentType == "" {
		initialContentType = "application/octet-stream"
	}

	var authHeader string
	if len(uploadPriv) == 32 && uploadPub != "" {
		if ah, authErr := BuildBlossomAuthHeader(blobHashHex, uploadPriv, uploadPub); authErr == nil {
			authHeader = ah
		}
	}

	doPut := func(parentCtx context.Context, uploadTo, contentType string) (*http.Response, bool, error) {
		bodyReader, bErr := bodyFactory()
		if bErr != nil {
			return nil, false, bErr
		}
		putCtx, putCancel := context.WithTimeout(parentCtx, serverTimeout)
		wd := NewStallWatchdog(stallTimeout, putCancel, nil)
		defer func() {
			wd.Stop()
			// Note: do NOT cancel putCtx before caller reads resp.Body if successful;
			// caller receives putCancel via wrapper or we read body inside helper.
		}()

		pr := &progressReader{
			reader:     wd.WrapReader(bodyReader),
			total:      blobSize,
			onProgress: onProgress,
		}
		req, rErr := http.NewRequestWithContext(putCtx, http.MethodPut, uploadTo, pr)
		if rErr != nil {
			putCancel()
			return nil, false, rErr
		}
		req.ContentLength = blobSize
		req.Header.Set("Content-Type", contentType)
		req.Header.Set("X-SHA-256", blobHashHex)
		req.Header.Set("User-Agent", "NostrBBS/2.0 (Anonymous; Tor)")
		if authHeader != "" {
			req.Header.Set("Authorization", authHeader)
		}

		resp, doErr := httpClient.Do(req)
		if doErr != nil {
			stalled := wd.Tripped()
			putCancel()
			if stalled {
				return nil, true, fmt.Errorf("%w: %v", ErrTransferStalled, doErr)
			}
			return nil, false, doErr
		}
		// Buffer small JSON descriptor response before canceling putCtx so resp.Body isn't cut short.
		wd.Reset()
		wd.SetCloser(resp.Body)
		bodyBytes, readErr := io.ReadAll(io.LimitReader(wd.WrapReader(resp.Body), 64*1024))
		resp.Body.Close()
		stalled := wd.Tripped()
		wd.Stop()
		putCancel()
		if readErr != nil {
			if stalled {
				return nil, true, fmt.Errorf("%w: %v", ErrTransferStalled, readErr)
			}
			return nil, false, fmt.Errorf("failed reading blossom response: %w", readErr)
		}
		resp.Body = io.NopCloser(strings.NewReader(string(bodyBytes)))
		return resp, false, nil
	}

	var lastErr error
	attempted := make(map[string]bool, len(servers))

	for _, s := range servers {
		if ctx.Err() != nil {
			return "", "", ctx.Err()
		}
		sClean := strings.TrimRight(strings.TrimSpace(s), "/")
		if sClean == "" || attempted[strings.ToLower(sClean)] {
			continue
		}
		attempted[strings.ToLower(sClean)] = true

		targetBlobURL := fmt.Sprintf("%s/%s", sClean, blobHashHex)
		targetUploadURL := fmt.Sprintf("%s/upload", sClean)
		reqContentType := initialContentType

		// 1. Bounded HEAD /<sha256> deduplication + fast reachability check
		preCtx, preCancel := context.WithTimeout(ctx, preflightTimeout)
		headReq, headErr := http.NewRequestWithContext(preCtx, http.MethodHead, targetBlobURL, nil)
		if headErr == nil {
			headReq.Header.Set("User-Agent", "NostrBBS/2.0 (Anonymous; Tor)")
			headResp, errH := httpClient.Do(headReq)
			if errH != nil {
				preCancel()
				if ctx.Err() != nil || errors.Is(errH, context.Canceled) {
					return "", "", ctx.Err()
				}
				RecordBlossomStall(sClean, "preflight_unreachable")
				lastErr = fmt.Errorf("blossom server '%s' unreachable on preflight: %w", sClean, errH)
				continue
			}
			if headResp != nil {
				headResp.Body.Close()
				if headResp.StatusCode == http.StatusOK {
					preCancel()
					RecordBlossomSuccess(sClean)
					return targetBlobURL, sClean, nil
				}
			}
		}

		// 2. Bounded BUD-06 HEAD /upload preflight (with single application/octet-stream retry on 415)
		sendBudPreflight := func(ct string) (*http.Response, error) {
			budReq, budErr := http.NewRequestWithContext(preCtx, http.MethodHead, targetUploadURL, nil)
			if budErr != nil {
				return nil, budErr
			}
			budReq.Header.Set("X-Content-Length", fmt.Sprintf("%d", blobSize))
			budReq.Header.Set("X-Content-Type", ct)
			budReq.Header.Set("X-SHA-256", blobHashHex)
			budReq.Header.Set("User-Agent", "NostrBBS/2.0 (Anonymous; Tor)")
			if authHeader != "" {
				budReq.Header.Set("Authorization", authHeader)
			}
			return httpClient.Do(budReq)
		}

		budResp, errB := sendBudPreflight(reqContentType)
		if errB != nil {
			preCancel()
			if ctx.Err() != nil || errors.Is(errB, context.Canceled) {
				return "", "", ctx.Err()
			}
			RecordBlossomStall(sClean, "bud06_preflight_timeout")
			lastErr = fmt.Errorf("blossom server '%s' preflight failed: %w", sClean, errB)
			continue
		}
		if budResp != nil {
			if budResp.StatusCode == http.StatusUnsupportedMediaType && reqContentType != "application/octet-stream" {
				budResp.Body.Close()
				reqContentType = "application/octet-stream"
				budResp, errB = sendBudPreflight(reqContentType)
				if errB != nil {
					preCancel()
					if ctx.Err() != nil || errors.Is(errB, context.Canceled) {
						return "", "", ctx.Err()
					}
					RecordBlossomStall(sClean, "bud06_preflight_retry_timeout")
					lastErr = fmt.Errorf("blossom server '%s' preflight retry failed: %w", sClean, errB)
					continue
				}
			}
			if budResp != nil {
				reason := strings.TrimSpace(budResp.Header.Get("X-Reason"))
				code := budResp.StatusCode
				budResp.Body.Close()
				if isTerminalBlossomStatus(code) {
					preCancel()
					RecordBlossomReject(sClean, code, reason)
					if reason != "" {
						lastErr = fmt.Errorf("blossom server '%s' rejected preflight with status %d: %s", sClean, code, reason)
					} else {
						lastErr = fmt.Errorf("blossom server '%s' rejected preflight with status %d", sClean, code)
					}
					continue
				}
			}
		}
		preCancel()

		// 3. Streaming PUT /upload protected by StallWatchdog
		r, stalled, uErr := doPut(ctx, targetUploadURL, reqContentType)

		// Single application/octet-stream retry on 415 if initial Content-Type was non-binary.
		if uErr == nil && r != nil && r.StatusCode == http.StatusUnsupportedMediaType && reqContentType != "application/octet-stream" {
			r.Body.Close()
			reqContentType = "application/octet-stream"
			r, stalled, uErr = doPut(ctx, targetUploadURL, reqContentType)
		}

		// BUD-01 fallback PUT /<sha256> ONLY on 404/405 (NEVER on 401/402/403/413/415 or stalls/timeouts).
		if uErr == nil && r != nil && (r.StatusCode == http.StatusNotFound || r.StatusCode == http.StatusMethodNotAllowed) {
			r.Body.Close()
			r, stalled, uErr = doPut(ctx, targetBlobURL, reqContentType)
		}

		if uErr == nil && r != nil && (r.StatusCode == http.StatusOK || r.StatusCode == http.StatusCreated) {
			rawResp, _ := io.ReadAll(io.LimitReader(r.Body, 64*1024))
			r.Body.Close()
			var blossomResp struct {
				URL string `json:"url"`
				SHA string `json:"sha256"`
			}
			_ = json.Unmarshal(rawResp, &blossomResp)
			dlURL := strings.TrimSpace(blossomResp.URL)
			if dlURL == "" || !isValidBlossomBlobURL(dlURL) {
				dlURL = targetBlobURL
			}
			RecordBlossomSuccess(sClean)
			return dlURL, sClean, nil
		}

		if r != nil {
			bodySnippet, _ := io.ReadAll(io.LimitReader(r.Body, 512))
			code := r.StatusCode
			r.Body.Close()
			if isTerminalBlossomStatus(code) {
				RecordBlossomReject(sClean, code, strings.TrimSpace(string(bodySnippet)))
			} else if code >= 500 {
				RecordBlossomStall(sClean, fmt.Sprintf("http_%d", code))
			}
			lastErr = fmt.Errorf("blossom server '%s' responded with status %d: %s", sClean, code, strings.TrimSpace(string(bodySnippet)))
		} else if uErr != nil {
			if ctx.Err() != nil || errors.Is(uErr, context.Canceled) {
				if ctx.Err() != nil {
					return "", "", ctx.Err()
				}
				return "", "", uErr
			}
			if stalled || errors.Is(uErr, ErrTransferStalled) {
				RecordBlossomStall(sClean, "upload_stalled")
			} else {
				RecordBlossomStall(sClean, "upload_error")
			}
			lastErr = fmt.Errorf("upload to '%s' failed: %w", sClean, uErr)
		}
	}

	if lastErr != nil {
		return "", "", lastErr
	}
	return "", "", errors.New("all Blossom upload attempts failed")
}
