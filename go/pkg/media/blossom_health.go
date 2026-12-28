package media

import (
	"context"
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
// timeout to determine whether Blossom is reachable, degraded, or blocked in the current network.
func CheckBlossomAvailability(ctx context.Context, torMgr *tor.TorManager, servers []string) *BlossomAvailabilityReport {
	if len(servers) == 0 {
		servers = DefaultBlossomServers
	}
	probeTimeout := BlossomProbeTimeout
	if probeTimeout <= 0 {
		probeTimeout = 5 * time.Second
	}

	var httpClient *http.Client
	if torMgr != nil {
		httpClient = torMgr.GetHTTPClient(0)
	} else {
		httpClient = (&tor.TorManager{}).GetHTTPClient(0)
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
			resp.Body.Close()
			// Any non-5xx HTTP response (200, 401 auth required, 404, 405, etc.) proves TCP+TLS+HTTP reachability.
			reachable := code > 0 && code < 500
			errStr := ""
			if !reachable {
				errStr = http.StatusText(code)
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
