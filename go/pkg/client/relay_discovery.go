package client

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	"nostr_bbs/pkg/clock"
	"nostr_bbs/pkg/logger"
	"nostr_bbs/pkg/models"
	"nostr_bbs/pkg/tor"
)

const (
	nip66DiscoveryRelay       = "wss://relay.nostr.watch"
	relayDiscoveryCooldown    = 5 * time.Minute
	maxDiscoveryCandidates    = 40
	maxFallbackRelaysToAdd    = 3
	relayDiscoveryConcurrency = 8
)

// ParseNIP11Document validates a NIP-11 relay info JSON payload for free, open access
// with support for NIP-01 (basic), NIP-28 (Kind 42 secret groups), and NIP-59 (DM GiftWrap).
func ParseNIP11Document(body []byte) (bool, error) {
	var doc struct {
		SupportedNIPs []int `json:"supported_nips"`
		Limitation    struct {
			PaymentRequired  bool `json:"payment_required"`
			AuthRequired     bool `json:"auth_required"`
			RestrictedWrites bool `json:"restricted_writes"`
		} `json:"limitation"`
	}
	if err := json.Unmarshal(body, &doc); err != nil {
		return false, err
	}
	if doc.Limitation.PaymentRequired || doc.Limitation.AuthRequired || doc.Limitation.RestrictedWrites {
		return false, errors.New("relay has payment, auth, or write restrictions")
	}
	nips := make(map[int]bool, len(doc.SupportedNIPs))
	for _, n := range doc.SupportedNIPs {
		nips[n] = true
	}
	if !nips[1] || !nips[28] || !nips[59] {
		return false, errors.New("relay missing required NIPs (1, 28, 59)")
	}
	return true, nil
}

func isValidPublicWSSRelay(raw string) (string, bool) {
	uNorm := strings.TrimSuffix(strings.TrimSpace(raw), "/")
	if !strings.HasPrefix(uNorm, "wss://") {
		return "", false
	}
	lower := strings.ToLower(uNorm)
	if strings.Contains(lower, ".onion") || strings.Contains(lower, "localhost") || strings.Contains(lower, "127.0.0.1") {
		return "", false
	}
	if u, err := url.Parse(uNorm); err != nil || tor.IsNonPublicHost(u.Hostname()) {
		return "", false
	}
	if !models.IsRelayAllowed(uNorm) {
		return "", false
	}
	return uNorm, true
}

func dialDiscoveryTLS(ctx context.Context, torMgr *tor.TorManager, host, serverName string, timeout time.Duration) (net.Conn, error) {
	dialCtx, cancel := context.WithTimeout(tor.WithBlockNonPublicTargets(ctx), timeout)
	defer cancel()

	var rawConn net.Conn
	var err error
	if torMgr != nil {
		rawConn, err = torMgr.DialContext(dialCtx, "tcp", host)
	} else {
		var d net.Dialer
		rawConn, err = d.DialContext(dialCtx, "tcp", host)
	}
	if err != nil {
		return nil, err
	}
	tlsConn := tls.Client(rawConn, &tls.Config{ServerName: serverName, Time: clock.Now})
	_ = tlsConn.SetDeadline(time.Now().Add(timeout))
	if err := tlsConn.Handshake(); err != nil {
		_ = tlsConn.Close()
		return nil, err
	}
	_ = tlsConn.SetDeadline(time.Time{})
	return tlsConn, nil
}

// CheckRelayNIP11AndWS verifies NIP-11 metadata and performs a quick TLS + WebSocket 101 handshake,
// returning the measured handshake RTT in milliseconds.
func CheckRelayNIP11AndWS(wssURL string) (int, bool) {
	return CheckRelayNIP11AndWSWithTor(wssURL, nil)
}

// CheckRelayNIP11AndWSWithTor verifies NIP-11 metadata and performs a bounded TLS + WebSocket 101
// handshake routed through torMgr when provided.
func CheckRelayNIP11AndWSWithTor(wssURL string, torMgr *tor.TorManager) (int, bool) {
	uNorm, ok := isValidPublicWSSRelay(wssURL)
	if !ok {
		return 0, false
	}
	u, err := url.Parse(uNorm)
	if err != nil || u.Hostname() == "" {
		return 0, false
	}

	timeout := 3 * time.Second
	if torMgr != nil && (torMgr.IsStrictTorOnly() || torMgr.IsTorRunning) {
		timeout = 15 * time.Second
	}

	// 1. NIP-11 HTTP metadata check via Tor-aware untrusted HTTP client
	httpURL := "https://" + u.Host + u.Path
	var httpClient *http.Client
	if torMgr != nil {
		httpClient = torMgr.GetUntrustedHTTPClient(timeout)
	} else {
		httpClient = (&tor.TorManager{}).GetUntrustedHTTPClient(timeout)
	}
	req, err := http.NewRequestWithContext(tor.WithBlockNonPublicTargets(context.Background()), http.MethodGet, httpURL, nil)
	if err != nil {
		return 0, false
	}
	req.Header.Set("Accept", "application/nostr+json")
	req.Header.Set("User-Agent", "nostr-golded/1.0")
	resp, err := httpClient.Do(req)
	if err != nil {
		return 0, false
	}
	body, readErr := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || readErr != nil {
		return 0, false
	}
	if valid, _ := ParseNIP11Document(body); !valid {
		return 0, false
	}

	// 2. Bounded RFC WebSocket 101 handshake check (verifies HTTP 101 + Sec-WebSocket-Accept)
	host := u.Host
	if !strings.Contains(host, ":") {
		host += ":443"
	}
	t0 := time.Now()
	conn, err := dialDiscoveryTLS(context.Background(), torMgr, host, u.Hostname(), timeout)
	if err != nil {
		return 0, false
	}
	defer conn.Close()

	ws, err := newWSClientWithTimeout(conn, u, timeout)
	if err != nil || ws == nil {
		return 0, false
	}
	return int(time.Since(t0).Milliseconds()), true
}

// FetchNIP66CandidateRelays queries a NIP-66 relay monitor (Kind 30166) for online wss:// relays.
func FetchNIP66CandidateRelays(monitorRelay string) []string {
	return FetchNIP66CandidateRelaysWithTor(monitorRelay, nil)
}

// FetchNIP66CandidateRelaysWithTor queries a NIP-66 relay monitor (Kind 30166) through torMgr
// using the bounded WebSocket handshake and frame reader.
func FetchNIP66CandidateRelaysWithTor(monitorRelay string, torMgr *tor.TorManager) []string {
	u, err := url.Parse(monitorRelay)
	if err != nil || u.Hostname() == "" || tor.IsNonPublicHost(u.Hostname()) {
		return nil
	}
	host := u.Host
	if !strings.Contains(host, ":") {
		host += ":443"
	}
	timeout := 5 * time.Second
	if torMgr != nil && (torMgr.IsStrictTorOnly() || torMgr.IsTorRunning) {
		timeout = 20 * time.Second
	}
	conn, err := dialDiscoveryTLS(context.Background(), torMgr, host, u.Hostname(), timeout)
	if err != nil {
		return nil
	}
	defer conn.Close()

	ws, err := newWSClientWithTimeout(conn, u, timeout)
	if err != nil {
		return nil
	}
	ws.SetReadTimeout(timeout)

	sub, _ := json.Marshal([]interface{}{"REQ", "nip66_disc", map[string]interface{}{"kinds": []int{30166}, "limit": 100}})
	if err := ws.WriteText(string(sub)); err != nil {
		return nil
	}

	seen := make(map[string]bool)
	var out []string
	for {
		text, err := ws.ReadText()
		if err != nil {
			break
		}
		var arr []json.RawMessage
		if json.Unmarshal([]byte(text), &arr) != nil || len(arr) < 2 {
			continue
		}
		var typ string
		_ = json.Unmarshal(arr[0], &typ)
		if typ == "EOSE" {
			break
		}
		if typ == "EVENT" && len(arr) >= 3 {
			var ev struct {
				Tags [][]string `json:"tags"`
			}
			if json.Unmarshal(arr[2], &ev) == nil {
				for _, t := range ev.Tags {
					if len(t) >= 2 && t[0] == "d" {
						if norm, ok := isValidPublicWSSRelay(t[1]); ok && !seen[norm] {
							seen[norm] = true
							out = append(out, norm)
						}
					}
				}
			}
		}
	}
	return out
}

// HealthyReadRelayCount returns the number of currently connected, non-suspended relays
// that have fewer than 2 consecutive recent write rejections.
func (c *NostrClient) HealthyReadRelayCount() int {
	if c == nil {
		return 0
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	healthy := 0
	for url, rc := range c.RelayConns {
		if rc == nil || c.ConnectedRelays == nil || !c.ConnectedRelays[url] || IsRelaySuspended(url) {
			continue
		}
		rc.mu.Lock()
		rejects := rc.RecentRejects
		rc.mu.Unlock()
		if rejects < 2 {
			healthy++
		}
	}
	return healthy
}

// DiscoverFallbackRelaysIfNeeded fetches live public relays via NIP-66 + NIP-11 + WS handshake
// when fewer than 2 healthy relays are connected, connecting up to maxFallbackRelaysToAdd relays.
// Reads remain strictly capped to the top 2 relays while writes broadcast to all connected relays.
func (c *NostrClient) DiscoverFallbackRelaysIfNeeded() []string {
	if !c.IsRunning() || c.IsLowPowerMode() || c.IsTorActive() || os.Getenv("NOSTR_BBS_RELAYS") != "" {
		return nil
	}
	healthyCount := c.HealthyReadRelayCount()
	if healthyCount >= 2 {
		return nil
	}

	c.mu.Lock()
	if !c.lastRelayDiscoveryTime.IsZero() && time.Since(c.lastRelayDiscoveryTime) < relayDiscoveryCooldown {
		c.mu.Unlock()
		return nil
	}
	c.lastRelayDiscoveryTime = time.Now()
	existing := make(map[string]bool, len(c.RelayConns))
	for u := range c.RelayConns {
		existing[normalizeRelayURL(u)] = true
	}
	discoveryFn := c.relayDiscoveryFn
	c.mu.Unlock()

	var chosen []string
	if discoveryFn != nil {
		for _, raw := range discoveryFn() {
			if norm, ok := isValidPublicWSSRelay(raw); ok && !existing[normalizeRelayURL(norm)] && !IsRelaySuspended(norm) {
				chosen = append(chosen, norm)
			}
		}
	} else {
		rawCands := FetchNIP66CandidateRelaysWithTor(nip66DiscoveryRelay, c.TorMgr)
		var filtered []string
		for _, u := range rawCands {
			if !existing[normalizeRelayURL(u)] && !IsRelaySuspended(u) {
				filtered = append(filtered, u)
				if len(filtered) >= maxDiscoveryCandidates {
					break
				}
			}
		}
		if len(filtered) == 0 {
			return nil
		}

		type probedRelay struct {
			url string
			rtt int
		}
		var mu sync.Mutex
		var verified []probedRelay
		sem := make(chan struct{}, relayDiscoveryConcurrency)
		var wg sync.WaitGroup
		for _, candURL := range filtered {
			wg.Add(1)
			go func(u string) {
				defer wg.Done()
				sem <- struct{}{}
				rtt, ok := CheckRelayNIP11AndWSWithTor(u, c.TorMgr)
				<-sem
				if ok {
					mu.Lock()
					verified = append(verified, probedRelay{url: u, rtt: rtt})
					mu.Unlock()
				}
			}(candURL)
		}
		wg.Wait()

		sort.Slice(verified, func(i, j int) bool {
			if verified[i].rtt != verified[j].rtt {
				return verified[i].rtt < verified[j].rtt
			}
			return verified[i].url < verified[j].url
		})
		for _, v := range verified {
			chosen = append(chosen, v.url)
		}
	}

	need := 3 - healthyCount
	if need > maxFallbackRelaysToAdd {
		need = maxFallbackRelaysToAdd
	}
	if len(chosen) > need {
		chosen = chosen[:need]
	}

	var added []string
	for _, u := range chosen {
		if rc := c.EnsureRelayConnected(u); rc != nil {
			added = append(added, u)
			logger.Log("RELAY_DISCOVERY", "Added NIP-66/NIP-11 verified fallback relay: %s", u)
		}
	}
	return added
}
