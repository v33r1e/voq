package media

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"nostr_bbs/pkg/tor"
)

// BlossomProbeTimeout bounds each parallel server reachability probe.
var BlossomProbeTimeout = 5 * time.Second

// BlossomServerProbe captures the reachability result for a single Blossom server.
type BlossomServerProbe struct {
	URL       string `json:"url"`
	Reachable bool   `json:"reachable"`
	Status    int    `json:"status,omitempty"`
	LatencyMs int64  `json:"latency_ms"`
	Error     string `json:"error,omitempty"`
}

// BlossomAvailabilityReport summarizes Blossom reachability in the user's current network.
type BlossomAvailabilityReport struct {
	Status         string               `json:"status"` // "reachable", "degraded", or "blocked"
	ReachableCount int                  `json:"reachable_count"`
	TotalCount     int                  `json:"total_count"`
	CheckedAt      int64                `json:"checked_at"`
	Servers        []BlossomServerProbe `json:"servers"`
}

// CheckBlossomAvailability probes configured Blossom servers in parallel with a short bounded
// timeout using authenticated ephemeral BUD-11 preflight requests and local stall-cooldown
// telemetry to determine whether Blossom is reachable, degraded, or blocked in the current network.
func CheckBlossomAvailability(ctx context.Context, torMgr *tor.TorManager, servers []string) *BlossomAvailabilityReport {
	if len(servers) == 0 {
		servers = GetEffectiveBlossomServers()
	}
	probeTimeout := BlossomProbeTimeout
	if probeTimeout <= 0 {
		probeTimeout = 5 * time.Second
	}

	var baseClient *http.Client
	if torMgr != nil {
		baseClient = torMgr.GetHTTPClient(0)
	} else {
		baseClient = (&tor.TorManager{}).GetHTTPClient(0)
	}
	clientCopy := *baseClient
	clientCopy.CheckRedirect = func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}
	httpClient := &clientCopy

	// Build a valid ephemeral BUD-11 Kind 24242 Authorization header for a synthetic 64 KiB binary blob.
	probeSum := sha256.Sum256([]byte("voq-blossom-health-probe-v1"))
	probeSHA := hex.EncodeToString(probeSum[:])
	var authHeader string
	if ephPriv, ephPub, err := GenerateEphemeralBlossomKey(); err == nil {
		if ah, aErr := BuildBlossomAuthHeader(probeSHA, ephPriv, ephPub); aErr == nil {
			authHeader = ah
		}
	}

	results := make([]BlossomServerProbe, len(servers))
	var wg sync.WaitGroup
	for i, raw := range servers {
		sClean := strings.TrimRight(strings.TrimSpace(raw), "/")
		if sClean == "" {
			continue
		}
		wg.Add(1)
		go func(idx int, baseURL string) {
			defer wg.Done()
			start := time.Now()

			// Factor in active transfer-stall / rejection cooldowns recorded by recent real transfers.
			if penalized, reason := IsBlossomInCooldown(baseURL); penalized {
				results[idx] = BlossomServerProbe{
					URL:       baseURL,
					Reachable: false,
					LatencyMs: 0,
					Error:     fmt.Sprintf("cooldown (%s)", reason),
				}
				return
			}

			pCtx, cancel := context.WithTimeout(ctx, probeTimeout)
			defer cancel()

			req, err := http.NewRequestWithContext(pCtx, http.MethodHead, baseURL+"/upload", nil)
			if err != nil {
				results[idx] = BlossomServerProbe{
					URL:       baseURL,
					Reachable: false,
					LatencyMs: time.Since(start).Milliseconds(),
					Error:     err.Error(),
				}
				return
			}
			req.Header.Set("User-Agent", "NostrBBS/2.0 (Anonymous; Tor)")
			req.Header.Set("X-SHA-256", probeSHA)
			req.Header.Set("X-Content-Length", "65536")
			req.Header.Set("X-Content-Type", "application/octet-stream")
			if authHeader != "" {
				req.Header.Set("Authorization", authHeader)
			}

			resp, err := httpClient.Do(req)
			lat := time.Since(start).Milliseconds()
			if err != nil {
				results[idx] = BlossomServerProbe{
					URL:       baseURL,
					Reachable: false,
					LatencyMs: lat,
					Error:     err.Error(),
				}
				return
			}
			code := resp.StatusCode
			reason := strings.TrimSpace(resp.Header.Get("X-Reason"))
			resp.Body.Close()

			// With valid ephemeral BUD-11 auth + application/octet-stream attached, 401/402/403/413/415
			// indicates this server rejects anonymous VOQ uploads; 2xx or 404/405 (BUD-06 not implemented)
			// indicates the server is reachable and not rejecting ephemeral auth.
			reachable := code > 0 && code < 500 && !isTerminalBlossomStatus(code)
			errStr := ""
			if !reachable {
				if reason != "" {
					errStr = fmt.Sprintf("%s (%s)", http.StatusText(code), reason)
				} else {
					errStr = http.StatusText(code)
				}
			}
			results[idx] = BlossomServerProbe{
				URL:       baseURL,
				Reachable: reachable,
				Status:    code,
				LatencyMs: lat,
				Error:     errStr,
			}
		}(i, sClean)
	}
	wg.Wait()

	var filtered []BlossomServerProbe
	reachableCount := 0
	for _, r := range results {
		if r.URL == "" {
			continue
		}
		filtered = append(filtered, r)
		if r.Reachable {
			reachableCount++
		}
	}

	status := "blocked"
	if reachableCount > 0 && reachableCount == len(filtered) {
		status = "reachable"
	} else if reachableCount > 0 {
		status = "degraded"
	}

	return &BlossomAvailabilityReport{
		Status:         status,
		ReachableCount: reachableCount,
		TotalCount:     len(filtered),
		CheckedAt:      time.Now().Unix(),
		Servers:        filtered,
	}
}

