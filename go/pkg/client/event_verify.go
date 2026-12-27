package client

import (
	"encoding/hex"
	"strings"
	"sync"
	"time"

	"nostr_bbs/pkg/models"
)

const (
	// Default per-relay verification budgets:
	// - General bucket gives 2000-event EOSE burst headroom + 400 events/sec sustained.
	// - Voice bucket gives 300-packet burst + 250 packets/sec sustained for active calls/rooms.
	defaultRelayGeneralBurst  = 2000.0
	defaultRelayGeneralRefill = 400.0
	defaultRelayVoiceBurst    = 300.0
	defaultRelayVoiceRefill   = 250.0
)

type tokenBucket struct {
	tokens     float64
	maxTokens  float64
	refillRate float64 // tokens per second
	lastRefill time.Time
}

func newTokenBucket(burst, refillPerSec float64, now time.Time) *tokenBucket {
	return &tokenBucket{
		tokens:     burst,
		maxTokens:  burst,
		refillRate: refillPerSec,
		lastRefill: now,
	}
}

func (b *tokenBucket) allow(now time.Time) bool {
	if now.After(b.lastRefill) {
		elapsed := now.Sub(b.lastRefill).Seconds()
		b.tokens += elapsed * b.refillRate
		if b.tokens > b.maxTokens {
			b.tokens = b.maxTokens
		}
		b.lastRefill = now
	}
	if b.tokens < 1.0 {
		return false
	}
	b.tokens -= 1.0
	return true
}

type relayBucketPair struct {
	general *tokenBucket
	voice   *tokenBucket
}

// relayVerifyBudget enforces independent per-relay token buckets for Schnorr verification
// so a flooding malicious relay is throttled without starving healthy relays or active calls.
type relayVerifyBudget struct {
	mu            sync.Mutex
	relays        map[string]*relayBucketPair
	generalBurst  float64
	generalRefill float64
	voiceBurst    float64
	voiceRefill   float64
	nowFn         func() time.Time
}

func newRelayVerifyBudget() *relayVerifyBudget {
	return &relayVerifyBudget{
		relays:        make(map[string]*relayBucketPair),
		generalBurst:  defaultRelayGeneralBurst,
		generalRefill: defaultRelayGeneralRefill,
		voiceBurst:    defaultRelayVoiceBurst,
		voiceRefill:   defaultRelayVoiceRefill,
		nowFn:         time.Now,
	}
}

func (rb *relayVerifyBudget) allow(relayURL string, isVoice bool) bool {
	if rb == nil || relayURL == "" {
		return true
	}
	rb.mu.Lock()
	defer rb.mu.Unlock()

	now := rb.nowFn()
	pair, ok := rb.relays[relayURL]
	if !ok {
		pair = &relayBucketPair{
			general: newTokenBucket(rb.generalBurst, rb.generalRefill, now),
			voice:   newTokenBucket(rb.voiceBurst, rb.voiceRefill, now),
		}
		rb.relays[relayURL] = pair
	}
	if isVoice {
		return pair.voice.allow(now)
	}
	return pair.general.allow(now)
}

// isRelevantIncomingVoiceEvent performs a cheap pre-filter on Kind 20006 events before
// spending Schnorr verification budget so spoofed voice floods cannot starve an active call.
func (c *NostrClient) isRelevantIncomingVoiceEvent(ev *models.Event) bool {
	if ev == nil || ev.Kind != 20006 {
		return true
	}
	if c.SecretGroups != nil && c.SecretGroups.IsRelevantVoiceEvent(ev) {
		return true
	}
	c.mu.RLock()
	activeCall := c.ActiveCall
	pubBytes := c.PubKeyBytes
	c.mu.RUnlock()

	if activeCall == nil {
		return false
	}
	myPKHex := strings.ToLower(hex.EncodeToString(pubBytes))
	blindTopic := activeCall.GetBlindTopic()
	for _, t := range ev.Tags {
		if len(t) < 2 {
			continue
		}
		if strings.EqualFold(t[0], "p") && strings.EqualFold(t[1], myPKHex) {
			return true
		}
		if t[0] == "t" && blindTopic != "" && t[1] == blindTopic {
			return true
		}
	}
	return false
}
