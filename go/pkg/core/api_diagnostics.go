package core

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"nostr_bbs/pkg/clock"
)

// ClockDiagnostics represents the Nostr application clock sync status and device clock skew.
type ClockDiagnostics struct {
	OK            bool   `json:"ok"`
	Status        string `json:"status"`         // "ok" | "skew" | "unknown"
	State         string `json:"state"`          // "synced" | "syncing" | "offline_cached" | "local"
	Synced        bool   `json:"synced"`
	OffsetSec     int64  `json:"offset_sec"`
	RelayCount    int    `json:"relay_count"`
	LastSyncTS    int64  `json:"last_sync_ts"`
	AutoCorrected bool   `json:"auto_corrected"`
	SkewSeconds   int64  `json:"skew_seconds"`
	LocalUnix     int64  `json:"local_unix"`
	LocalUTC      string `json:"local_utc"`
	ServerUTC     string `json:"server_utc,omitempty"`
	Source        string `json:"source"` // "nostr_clock" | "relay_http" | "relay_events" | "none"
	Detail        string `json:"detail,omitempty"`
}

const clockSkewThresholdSeconds = 10

// relayWStoHTTP converts a Nostr relay WebSocket URL to its corresponding HTTP(S) URL.
func relayWStoHTTP(wsURL string) string {
	u := strings.TrimSpace(wsURL)
	if strings.HasPrefix(u, "wss://") {
		return "https://" + strings.TrimPrefix(u, "wss://")
	}
	if strings.HasPrefix(u, "ws://") {
		return "http://" + strings.TrimPrefix(u, "ws://")
	}
	return ""
}

// computeMedianInt64 returns the median of a non-empty slice of int64 values.
func computeMedianInt64(vals []int64) int64 {
	if len(vals) == 0 {
		return 0
	}
	cp := make([]int64, len(vals))
	copy(cp, vals)
	sort.Slice(cp, func(i, j int) bool { return cp[i] < cp[j] })
	mid := len(cp) / 2
	if len(cp)%2 == 1 {
		return cp[mid]
	}
	return (cp[mid-1] + cp[mid]) / 2
}

// CheckClockSkew returns the Nostr-only application clock status and device clock skew.
// If pkg/clock already holds relay handshake samples, it returns immediately without extra traffic.
func (e *Engine) CheckClockSkew() ClockDiagnostics {
	clock.CheckOSJump()
	now := time.Now()
	nowUnix := now.Unix()
	st := clock.Status()

	diag := ClockDiagnostics{
		OK:         true,
		Status:     "unknown",
		State:      st.State,
		Synced:     st.Synced,
		OffsetSec:  st.OffsetSec,
		RelayCount: st.RelayCount,
		LastSyncTS: st.LastSyncTS,
		LocalUnix:  nowUnix,
		LocalUTC:   now.UTC().Format("2006-01-02 15:04:05 UTC"),
		Source:     "none",
	}

	populateFromClock := func(cs clock.ClockStatus) ClockDiagnostics {
		d := diag
		d.State = cs.State
		d.Synced = cs.Synced
		d.OffsetSec = cs.OffsetSec
		d.RelayCount = cs.RelayCount
		d.LastSyncTS = cs.LastSyncTS
		d.SkewSeconds = cs.OffsetSec
		d.ServerUTC = clock.Now().UTC().Format("2006-01-02 15:04:05 UTC")
		d.Source = "nostr_clock"
		if cs.OffsetSec >= clockSkewThresholdSeconds || cs.OffsetSec <= -clockSkewThresholdSeconds {
			d.Status = "skew"
			d.AutoCorrected = true
			d.Detail = formatClockSkewDuration(cs.OffsetSec)
		} else {
			d.Status = "ok"
			d.AutoCorrected = false
		}
		return d
	}

	if st.RelayCount > 0 || st.State == clock.StateOfflineCached {
		return populateFromClock(st)
	}

	e.mu.RLock()
	c := e.client
	e.mu.RUnlock()

	if c == nil {
		return diag
	}

	var relayURLs []string
	if c.Storage != nil {
		relayURLs = append(relayURLs, c.Storage.Config.Relays...)
	}

	var httpClient *http.Client
	if c.TorMgr != nil {
		httpClient = c.TorMgr.GetHTTPClient(3500 * time.Millisecond)
	} else {
		httpClient = &http.Client{Timeout: 3500 * time.Millisecond}
	}

	probed := 0
	for _, raw := range relayURLs {
		httpURL := relayWStoHTTP(raw)
		if httpURL == "" {
			continue
		}
		req, err := http.NewRequest(http.MethodHead, httpURL, nil)
		if err != nil {
			continue
		}
		t0 := time.Now()
		resp, err := httpClient.Do(req)
		if err != nil {
			continue
		}
		dateHdr := resp.Header.Get("Date")
		_ = resp.Body.Close()
		if dateHdr == "" {
			continue
		}
		serverT, err := http.ParseTime(dateHdr)
		if err != nil {
			continue
		}
		if u, uErr := url.Parse(httpURL); uErr == nil && u.Host != "" {
			if clock.ObserveRelayDate(u.Host, serverT, time.Since(t0)) {
				probed++
			}
		}
		if probed >= 3 {
			break
		}
	}

	if st = clock.Status(); st.RelayCount > 0 {
		return populateFromClock(st)
	}

	return diag
}

func formatClockSkewDuration(skew int64) string {
	abs := skew
	if abs < 0 {
		abs = -abs
	}
	h := abs / 3600
	m := (abs % 3600) / 60
	s := abs % 60
	if h > 0 {
		return fmt.Sprintf("%dh %02dm", h, m)
	}
	if m > 0 {
		return fmt.Sprintf("%dm", m)
	}
	return fmt.Sprintf("%ds", s)
}

// GetClockStatusJSON returns the current pkg/clock diagnostic snapshot without performing network I/O.
func (e *Engine) GetClockStatusJSON() string {
	data, err := json.Marshal(clock.Status())
	if err != nil {
		return `{"state":"local","synced":false,"offset_sec":0,"relay_count":0,"last_sync_ts":0}`
	}
	return string(data)
}

// CheckClockSkewJSON returns CheckClockSkew result serialized as JSON for GUI and mobile bindings.
func (e *Engine) CheckClockSkewJSON() string {
	data, err := json.Marshal(e.CheckClockSkew())
	if err != nil {
		return `{"ok":false,"status":"unknown","state":"local"}`
	}
	return string(data)
}
