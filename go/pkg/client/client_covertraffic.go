package client

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math/big"
	"time"

	"nostr_bbs/pkg/crypto"
	"nostr_bbs/pkg/crypto/padding"
	"nostr_bbs/pkg/logger"
	"nostr_bbs/pkg/models"
)

// SetCoverTrafficEnabled toggles the cover traffic generator
func (c *NostrClient) SetCoverTrafficEnabled(enabled bool) {
	c.coverTrafficMu.Lock()
	defer c.coverTrafficMu.Unlock()
	c.CoverTrafficEnabled = enabled
	logger.Log("COVER_TRAFFIC", "Cover traffic enabled set to %v", enabled)
}

// IsCoverTrafficEnabled returns whether cover traffic is currently enabled
func (c *NostrClient) IsCoverTrafficEnabled() bool {
	c.coverTrafficMu.Lock()
	defer c.coverTrafficMu.Unlock()
	return c.CoverTrafficEnabled
}

// SetCoverTrafficIntervals updates the min and max randomized intervals
func (c *NostrClient) SetCoverTrafficIntervals(minInterval, maxInterval time.Duration) {
	c.coverTrafficMu.Lock()
	defer c.coverTrafficMu.Unlock()
	if minInterval > 0 && maxInterval >= minInterval {
		c.CoverTrafficMinInterval = minInterval
		c.CoverTrafficMaxInterval = maxInterval
	}
}

// SetMeteredNetwork informs the cover traffic subsystem whether the connection is metered (cellular).
// On metered cellular networks, dummy decoy traffic is paused to preserve the user's mobile data allowance.
func (c *NostrClient) SetMeteredNetwork(metered bool) {
	c.coverTrafficMu.Lock()
	defer c.coverTrafficMu.Unlock()
	c.isMeteredNetwork = metered
	logger.Log("COVER_TRAFFIC", "Metered network state set to %v (cover traffic throttled on metered)", metered)
}

// IsMeteredNetwork returns whether the client is currently running on a metered network connection.
func (c *NostrClient) IsMeteredNetwork() bool {
	c.coverTrafficMu.Lock()
	defer c.coverTrafficMu.Unlock()
	return c.isMeteredNetwork
}

// StopCoverTraffic stops the background cover traffic loop
func (c *NostrClient) StopCoverTraffic() {
	c.coverTrafficMu.Lock()
	defer c.coverTrafficMu.Unlock()
	if c.coverTrafficStopChan != nil {
		select {
		case <-c.coverTrafficStopChan:
			// already closed
		default:
			close(c.coverTrafficStopChan)
		}
		c.coverTrafficStopChan = nil
	}
}

// SendCoverTrafficEvent creates a valid, padded dummy NIP-59 Gift Wrap addressed to a phantom pubkey
// with NIP-40 expiration, and transmits it to a random connected relay.
func (c *NostrClient) SendCoverTrafficEvent() (*models.Event, error) {
	if c == nil || !c.HasPrivKey() {
		return nil, fmt.Errorf("client not initialized with valid private key")
	}

	// 1. Generate an ephemeral phantom recipient (unowned pubkey)
	phantomPriv := make([]byte, 32)
	if _, err := rand.Read(phantomPriv); err != nil {
		return nil, err
	}
	phantomPub, err := crypto.PubKeyGen(phantomPriv)
	if err != nil {
		return nil, err
	}
	phantomPKHex := hex.EncodeToString(phantomPub)

	// 2. Decide bucket size (512 or 1024 bytes)
	// 50% chance of 512-byte bucket (short DM), 50% chance of 1024-byte bucket (medium DM / link)
	bucketChoice, _ := rand.Int(rand.Reader, big.NewInt(2))
	var dummyPayloadBytes []byte
	if bucketChoice.Int64() == 0 {
		// Target 512 bytes
		dummyPayloadBytes = make([]byte, 128)
	} else {
		// Target 1024 bytes
		dummyPayloadBytes = make([]byte, 600)
	}
	_, _ = rand.Read(dummyPayloadBytes)

	// Create JSON content containing dummy marker
	dummyContent := map[string]interface{}{
		"type":  "dummy",
		"ts":    time.Now().Unix(),
		"noise": hex.EncodeToString(dummyPayloadBytes),
	}
	rawJSON, _ := json.Marshal(dummyContent)

	// Apply bucket padding
	paddedPayload, err := padding.PadPayload(rawJSON)
	if err != nil {
		return nil, fmt.Errorf("failed to pad dummy payload: %w", err)
	}

	// 3. Create NIP-59 Gift Wrap (Kind 1059)
	rumorTags := [][]string{
		{"p", phantomPKHex},
		{"dummy", "1"},
	}

	// Outer tags: NIP-40 expiration (30 minutes from now)
	expirationTimestamp := fmt.Sprintf("%d", time.Now().Unix()+1800)
	outerTags := [][]string{
		{"expiration", expirationTimestamp},
	}

	var gwEv *models.Event
	err = c.WithPrivKey(func(priv []byte) error {
		var wErr error
		gwEv, wErr = crypto.WrapGiftWithOuterTags(
			priv,
			phantomPub,
			models.KIND_RUMOR,
			models.KIND_GIFT_WRAP,
			string(paddedPayload),
			rumorTags,
			outerTags,
		)
		return wErr
	})
	if err != nil {
		return nil, fmt.Errorf("failed to wrap dummy gift: %w", err)
	}

	// 4. Send to one randomly chosen connected relay
	c.SendToRandomRelay(gwEv)

	logger.Log("COVER_TRAFFIC", "Sent decoy NIP-59 GiftWrap ID=%s (len=%d) to phantom %s (expires in 30m)",
		gwEv.ID[:min(8, len(gwEv.ID))], len(gwEv.Content), phantomPKHex[:min(8, len(phantomPKHex))])

	return gwEv, nil
}

// startCoverTrafficLoop is the background loop generating periodic decoy packets
func (c *NostrClient) startCoverTrafficLoop() {
	c.coverTrafficMu.Lock()
	if c.coverTrafficStopChan != nil {
		// already running
		c.coverTrafficMu.Unlock()
		return
	}
	stopCh := make(chan struct{})
	c.coverTrafficStopChan = stopCh
	minInterval := c.CoverTrafficMinInterval
	if minInterval <= 0 {
		minInterval = 60 * time.Second
	}
	maxInterval := c.CoverTrafficMaxInterval
	if maxInterval < minInterval {
		maxInterval = 180 * time.Second
	}
	c.coverTrafficMu.Unlock()

	defer func() {
		c.coverTrafficMu.Lock()
		c.coverTrafficStopChan = nil
		c.coverTrafficMu.Unlock()
	}()

	// Initial delay before sending first dummy message (30-60s)
	initialDelay := 30*time.Second + time.Duration(c.randomJitter(30))*time.Second
	select {
	case <-time.After(initialDelay):
	case <-stopCh:
		return
	}

	for {
		if !c.Running {
			return
		}

		c.coverTrafficMu.Lock()
		isMetered := c.isMeteredNetwork
		enabled := c.CoverTrafficEnabled && !isMetered
		minI := c.CoverTrafficMinInterval
		maxI := c.CoverTrafficMaxInterval
		c.coverTrafficMu.Unlock()

		if enabled && !c.IsLowPowerMode() {
			// Check if we have at least 1 connected relay
			c.mu.RLock()
			hasRelays := len(c.ConnectedRelays) > 0
			c.mu.RUnlock()

			if hasRelays {
				_, _ = c.SendCoverTrafficEvent()
			}
		}

		// Calculate randomized next interval
		var nextInterval time.Duration
		if isMetered || c.IsLowPowerMode() {
			// In metered cellular data or low-power/background mode: sleep 15 minutes to save mobile traffic & battery
			nextInterval = 15 * time.Minute
		} else {
			diff := maxI - minI
			if diff <= 0 {
				nextInterval = minI
			} else {
				jitter := c.randomJitter(int(diff.Seconds()))
				nextInterval = minI + time.Duration(jitter)*time.Second
			}
		}

		select {
		case <-time.After(nextInterval):
		case <-stopCh:
			return
		}
	}
}

func (c *NostrClient) randomJitter(maxSeconds int) int {
	if maxSeconds <= 0 {
		return 0
	}
	n, err := rand.Int(rand.Reader, big.NewInt(int64(maxSeconds)))
	if err != nil {
		return 0
	}
	return int(n.Int64())
}
