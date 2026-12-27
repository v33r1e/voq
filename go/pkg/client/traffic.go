package client

import (
	"fmt"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	"nostr_bbs/pkg/logger"
)

type KindStat struct {
	Kind         int
	Name         string
	Bytes        int64
	Count        int64
	DupBytes     int64
	DupCount     int64
}

type SubStat struct {
	Prefix string
	Name   string
	Bytes  int64
	Count  int64
}

type RelayStat struct {
	URL   string
	Bytes int64
	Count int64
}

type TypeStat struct {
	Type  string
	Bytes int64
	Count int64
}

// TrafficTracker provides thread-safe real-time traffic accounting for Nostr relay connections.
type TrafficTracker struct {
	mu           sync.RWMutex
	startTime    time.Time
	totalBytes   int64
	totalPackets int64

	byRelayBytes   map[string]int64
	byRelayPackets map[string]int64

	byTypeBytes   map[string]int64
	byTypePackets map[string]int64

	byKindBytes    map[int]int64
	byKindPackets  map[int]int64
	byKindDupBytes map[int]int64
	byKindDupCount map[int]int64

	bySubBytes   map[string]int64
	bySubPackets map[string]int64

	stopChan chan struct{}
}

func NewTrafficTracker() *TrafficTracker {
	return &TrafficTracker{
		startTime:      time.Now(),
		byRelayBytes:   make(map[string]int64),
		byRelayPackets: make(map[string]int64),
		byTypeBytes:    make(map[string]int64),
		byTypePackets:  make(map[string]int64),
		byKindBytes:    make(map[int]int64),
		byKindPackets:  make(map[int]int64),
		byKindDupBytes: make(map[int]int64),
		byKindDupCount: make(map[int]int64),
		bySubBytes:     make(map[string]int64),
		bySubPackets:   make(map[string]int64),
		stopChan:       make(chan struct{}),
	}
}

func GetKindName(k int) string {
	switch k {
	case 0:
		return "Kind 0 (Profiles / Metadata)"
	case 1:
		return "Kind 1 (Echo Text Notes)"
	case 4:
		return "Kind 4 (Direct Messages NIP-04)"
	case 5:
		return "Kind 5 (Deletion Requests)"
	case 40:
		return "Kind 40 (Channel Creation)"
	case 42:
		return "Kind 42 (Channel / Group Messages)"
	case 1059:
		return "Kind 1059 (Gift Wrap NIP-59)"
	case 1984:
		return "Kind 1984 (Moderator Ban Reports)"
	case 20001:
		return "Kind 20001 (BBS Echo Posts)"
	case 20002:
		return "Kind 20002 (Presence Heartbeats)"
	case 20004:
		return "Kind 20004 (Voice Signaling & Probes)"
	case 20005:
		return "Kind 20005 (File Chunks / Relayed Audio)"
	case 20006:
		return "Kind 20006 (Raw Ephemeral Voice Frames)"
	case 20059:
		return "Kind 20059 (Ephemeral Direct Messages)"
	case 30005:
		return "Kind 30005 (User Echo Areas List)"
	default:
		return fmt.Sprintf("Kind %d", k)
	}
}

func NormalizeSubPrefix(subID string) (string, string) {
	lower := strings.ToLower(subID)
	switch {
	case strings.HasPrefix(lower, "gecho_") || strings.HasPrefix(lower, "gechoe_"):
		return "gecho", "Echo conferences"
	case strings.HasPrefix(lower, "gpres_"):
		return "gpres", "Presence / Heartbeats"
	case strings.HasPrefix(lower, "gprof_"):
		return "gprof", "User Profiles (Kind 0)"
	case strings.HasPrefix(lower, "gdm_"):
		return "gdm", "Direct Messages (DMs & Gift Wraps)"
	case strings.HasPrefix(lower, "gsent_"):
		return "gsent", "Sent DM Sync"
	case strings.HasPrefix(lower, "gvoice_"):
		return "gvoice", "Voice Call Signaling"
	case strings.HasPrefix(lower, "guareas_") || strings.HasPrefix(lower, "gualive_"):
		return "guareas", "Conference Lists"
	case strings.HasPrefix(lower, "sg_") || strings.HasPrefix(lower, "sgv_"):
		return "sg", "Secret Groups"
	default:
		if len(subID) > 12 {
			return subID[:12], subID[:12]
		}
		if subID == "" {
			return "none", "Unsubscribed (Global / Non-REQ)"
		}
		return subID, subID
	}
}

func (t *TrafficTracker) RecordIncomingEvent(relayURL string, rawBytes int64, subID string, kind int, eventID string, isDup bool) {
	if t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()

	t.totalBytes += rawBytes
	t.totalPackets++

	t.byRelayBytes[relayURL] += rawBytes
	t.byRelayPackets[relayURL]++

	t.byTypeBytes["EVENT"] += rawBytes
	t.byTypePackets["EVENT"]++

	t.byKindBytes[kind] += rawBytes
	t.byKindPackets[kind]++
	if isDup {
		t.byKindDupBytes[kind] += rawBytes
		t.byKindDupCount[kind]++
	}

	pfx, _ := NormalizeSubPrefix(subID)
	t.bySubBytes[pfx] += rawBytes
	t.bySubPackets[pfx]++
}

func (t *TrafficTracker) RecordIncomingNonEvent(relayURL string, rawBytes int64, typeStr string, subID string) {
	if t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()

	cleanType := strings.ToUpper(strings.TrimSpace(typeStr))
	if cleanType == "" {
		cleanType = "OTHER"
	}

	t.totalBytes += rawBytes
	t.totalPackets++

	t.byRelayBytes[relayURL] += rawBytes
	t.byRelayPackets[relayURL]++

	t.byTypeBytes[cleanType] += rawBytes
	t.byTypePackets[cleanType]++

	if subID != "" {
		pfx, _ := NormalizeSubPrefix(subID)
		t.bySubBytes[pfx] += rawBytes
		t.bySubPackets[pfx]++
	}
}

func (t *TrafficTracker) GetTotalBytes() int64 {
	if t == nil {
		return 0
	}
	t.mu.RLock()
	defer t.mu.RUnlock()
	return t.totalBytes
}

func (t *TrafficTracker) GetTotalPackets() int64 {
	if t == nil {
		return 0
	}
	t.mu.RLock()
	defer t.mu.RUnlock()
	return t.totalPackets
}

func (t *TrafficTracker) GetTotalDupBytes() int64 {
	if t == nil {
		return 0
	}
	t.mu.RLock()
	defer t.mu.RUnlock()
	var sum int64
	for _, b := range t.byKindDupBytes {
		sum += b
	}
	return sum
}

func (t *TrafficTracker) GetTotalDupCount() int64 {
	if t == nil {
		return 0
	}
	t.mu.RLock()
	defer t.mu.RUnlock()
	var sum int64
	for _, c := range t.byKindDupCount {
		sum += c
	}
	return sum
}

func (t *TrafficTracker) GetDupRatio() float64 {
	if t == nil {
		return 0.0
	}
	t.mu.RLock()
	defer t.mu.RUnlock()
	if t.totalBytes == 0 {
		return 0.0
	}
	var sum int64
	for _, b := range t.byKindDupBytes {
		sum += b
	}
	return float64(sum) / float64(t.totalBytes)
}

func (t *TrafficTracker) StartPeriodicReporting(interval time.Duration) {
	if t == nil {
		return
	}
	ticker := time.NewTicker(interval)
	go func() {
		for {
			select {
			case <-ticker.C:
				rep := t.GenerateReport()
				logger.Log("TRAFFIC_STATS", "\n%s", rep)
				_ = os.WriteFile("traffic_report_live.txt", []byte(rep), 0644)
			case <-t.stopChan:
				ticker.Stop()
				return
			}
		}
	}()
}

func (t *TrafficTracker) Stop() {
	if t == nil {
		return
	}
	select {
	case <-t.stopChan:
	default:
		close(t.stopChan)
	}
	rep := t.GenerateReport()
	_ = os.WriteFile("traffic_report_final.txt", []byte(rep), 0644)
	logger.Log("TRAFFIC_FINAL", "\n%s", rep)
}

func (t *TrafficTracker) GenerateReport() string {
	t.mu.RLock()
	defer t.mu.RUnlock()

	duration := time.Since(t.startTime)
	durSec := duration.Seconds()
	if durSec <= 0 {
		durSec = 1
	}

	var sb strings.Builder
	sb.WriteString("\n╔════════════════════════════════════════════════════════════════════════════════════════════════════╗\n")
	sb.WriteString(fmt.Sprintf("║  NOSTR RELAY INCOMING TRAFFIC AUDIT REPORT                                                         ║\n"))
	sb.WriteString(fmt.Sprintf("║  Duration: %-12s | Total Received: %-12s | Packets: %-6d | Avg Rate: %-11s ║\n",
		duration.Round(time.Second).String(),
		FormatFileSize(t.totalBytes),
		t.totalPackets,
		fmt.Sprintf("%s/s", FormatFileSize(int64(float64(t.totalBytes)/durSec))),
	))
	sb.WriteString("╠════════════════════════════════════════════════════════════════════════════════════════════════════╣\n")

	// 1. BY MESSAGE TYPE
	sb.WriteString("║ 1. BY PROTOCOL MESSAGE TYPE (Frame Types)                                                          ║\n")
	sb.WriteString("╟────────────────────────────────────────────────────────────────────────────────────────────────────╢\n")
	type typeRow struct {
		typ   string
		bytes int64
		count int64
	}
	var types []typeRow
	for tp, b := range t.byTypeBytes {
		types = append(types, typeRow{typ: tp, bytes: b, count: t.byTypePackets[tp]})
	}
	sort.Slice(types, func(i, j int) bool { return types[i].bytes > types[j].bytes })
	for _, tr := range types {
		pct := 0.0
		if t.totalBytes > 0 {
			pct = (float64(tr.bytes) / float64(t.totalBytes)) * 100.0
		}
		sb.WriteString(fmt.Sprintf("║  • %-10s : %10s (%5.1f%%) | %6d msgs | avg: %-8s                                 ║\n",
			tr.typ,
			FormatFileSize(tr.bytes),
			pct,
			tr.count,
			FormatFileSize(safeDiv(tr.bytes, tr.count)),
		))
	}

	// 2. BY NOSTR EVENT KIND
	sb.WriteString("╠════════════════════════════════════════════════════════════════════════════════════════════════════╣\n")
	sb.WriteString("║ 2. BY NOSTR EVENT KIND (Content Breakdown & Duplicates)                                            ║\n")
	sb.WriteString("╟────────────────────────────────────────────────────────────────────────────────────────────────────╢\n")
	var totalDupBytes int64
	var totalDupCount int64
	var kinds []KindStat
	for k, b := range t.byKindBytes {
		dupB := t.byKindDupBytes[k]
		dupC := t.byKindDupCount[k]
		totalDupBytes += dupB
		totalDupCount += dupC
		kinds = append(kinds, KindStat{
			Kind:     k,
			Name:     GetKindName(k),
			Bytes:    b,
			Count:    t.byKindPackets[k],
			DupBytes: dupB,
			DupCount: dupC,
		})
	}
	sort.Slice(kinds, func(i, j int) bool { return kinds[i].Bytes > kinds[j].Bytes })
	for _, ks := range kinds {
		pct := 0.0
		if t.totalBytes > 0 {
			pct = (float64(ks.Bytes) / float64(t.totalBytes)) * 100.0
		}
		dupPct := 0.0
		if ks.Bytes > 0 {
			dupPct = (float64(ks.DupBytes) / float64(ks.Bytes)) * 100.0
		}
		sb.WriteString(fmt.Sprintf("║  • %-36s : %9s (%4.1f%%) | %5d events | dups: %4d (%4.1f%% wasted)   ║\n",
			ks.Name,
			FormatFileSize(ks.Bytes),
			pct,
			ks.Count,
			ks.DupCount,
			dupPct,
		))
	}
	if t.totalBytes > 0 {
		dupOverallPct := (float64(totalDupBytes) / float64(t.totalBytes)) * 100.0
		sb.WriteString(fmt.Sprintf("║  >>> TOTAL RELAY DUPLICATION OVERHEAD : %s (%5.1f%% of all traffic wasted on duplicates)   ║\n",
			FormatFileSize(totalDupBytes), dupOverallPct))
	}

	// 3. BY SUBSCRIPTION CATEGORY
	sb.WriteString("╠════════════════════════════════════════════════════════════════════════════════════════════════════╣\n")
	sb.WriteString("║ 3. BY CLIENT SUBSCRIPTION (Where Traffic Came From)                                                ║\n")
	sb.WriteString("╟────────────────────────────────────────────────────────────────────────────────────────────────────╢\n")
	var subs []SubStat
	for pfx, b := range t.bySubBytes {
		_, name := NormalizeSubPrefix(pfx)
		subs = append(subs, SubStat{Prefix: pfx, Name: name, Bytes: b, Count: t.bySubPackets[pfx]})
	}
	sort.Slice(subs, func(i, j int) bool { return subs[i].Bytes > subs[j].Bytes })
	for _, ss := range subs {
		pct := 0.0
		if t.totalBytes > 0 {
			pct = (float64(ss.Bytes) / float64(t.totalBytes)) * 100.0
		}
		sb.WriteString(fmt.Sprintf("║  • [%-8s] %-36s : %9s (%4.1f%%) | %6d events      ║\n",
			ss.Prefix,
			ss.Name,
			FormatFileSize(ss.Bytes),
			pct,
			ss.Count,
		))
	}

	// 4. BY RELAY
	sb.WriteString("╠════════════════════════════════════════════════════════════════════════════════════════════════════╣\n")
	sb.WriteString("║ 4. BY RELAY CONNECTION                                                                             ║\n")
	sb.WriteString("╟────────────────────────────────────────────────────────────────────────────────────────────────────╢\n")
	var relays []RelayStat
	for u, b := range t.byRelayBytes {
		relays = append(relays, RelayStat{URL: u, Bytes: b, Count: t.byRelayPackets[u]})
	}
	sort.Slice(relays, func(i, j int) bool { return relays[i].Bytes > relays[j].Bytes })
	for _, rs := range relays {
		pct := 0.0
		if t.totalBytes > 0 {
			pct = (float64(rs.Bytes) / float64(t.totalBytes)) * 100.0
		}
		sb.WriteString(fmt.Sprintf("║  • %-32s : %9s (%4.1f%%) | %6d msgs | %-9s/s            ║\n",
			truncateStr(rs.URL, 32),
			FormatFileSize(rs.Bytes),
			pct,
			rs.Count,
			FormatFileSize(int64(float64(rs.Bytes)/durSec)),
		))
	}

	sb.WriteString("╚════════════════════════════════════════════════════════════════════════════════════════════════════╝\n")
	return sb.String()
}

func safeDiv(a, b int64) int64 {
	if b == 0 {
		return 0
	}
	return a / b
}

func truncateStr(s string, maxLen int) string {
	if len(s) <= maxLen {
		return s
	}
	return s[:maxLen-3] + "..."
}
