package media

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"sync"
	"time"
)

var (
	// ErrBurnEntryNotFound indicates a burn image session does not exist or was already shredded.
	ErrBurnEntryNotFound = errors.New("burn media not found or already burned")
)

type burnVaultEntry struct {
	burnID       string
	mimeType     string
	plaintext    []byte
	oneShotToken string
	consumed     bool
	expiresAt    time.Time
	timer        *time.Timer
	onBurn       func(string)
}

// BurnVault stores unblurred image plaintext strictly in volatile RAM for single-use delivery
// and guarantees zeroing of all byte slices on consumption, explicit burn, or failsafe timer expiry.
type BurnVault struct {
	mu      sync.Mutex
	entries map[string]*burnVaultEntry
}

// DefaultBurnVault is the process-wide volatile RAM vault for active unblur sessions.
var DefaultBurnVault = NewBurnVault()

// NewBurnVault creates a new volatile RAM burn vault.
func NewBurnVault() *BurnVault {
	return &BurnVault{
		entries: make(map[string]*burnVaultEntry),
	}
}

// StoreForViewing places decrypted plaintext into RAM under a single-use token and starts a failsafe
// auto-shred timer. The caller may immediately clear() its own plaintext slice after this call.
func (v *BurnVault) StoreForViewing(burnID, mimeType string, plaintext []byte, ttlSeconds int, onBurn func(string)) (string, time.Time, error) {
	if burnID == "" || len(plaintext) == 0 {
		return "", time.Time{}, errors.New("invalid burn vault entry")
	}
	ttl, err := ValidateBurnTTL(ttlSeconds)
	if err != nil {
		return "", time.Time{}, err
	}

	var tokBytes [24]byte
	if _, err := rand.Read(tokBytes[:]); err != nil {
		return "", time.Time{}, err
	}
	token := hex.EncodeToString(tokBytes[:])

	bufCopy := make([]byte, len(plaintext))
	copy(bufCopy, plaintext)

	// Failsafe shred fires slightly after UI countdown to guarantee cleanup even if UI crashes.
	failsafeDur := time.Duration(ttl)*time.Second + 750*time.Millisecond
	expiresAt := time.Now().Add(time.Duration(ttl) * time.Second)

	v.mu.Lock()
	if prev, exists := v.entries[burnID]; exists {
		v.shredEntryLocked(prev)
		delete(v.entries, burnID)
	}
	entry := &burnVaultEntry{
		burnID:       burnID,
		mimeType:     mimeType,
		plaintext:    bufCopy,
		oneShotToken: token,
		expiresAt:    expiresAt,
		onBurn:       onBurn,
	}
	entry.timer = time.AfterFunc(failsafeDur, func() {
		v.BurnNow(burnID)
	})
	v.entries[burnID] = entry
	v.mu.Unlock()

	return token, expiresAt, nil
}

// ConsumeOneShot validates the single-use token, returns a copy of the plaintext bytes,
// and immediately zeroes the vault's stored plaintext slice so replay is impossible.
func (v *BurnVault) ConsumeOneShot(burnID, token string) ([]byte, string, error) {
	v.mu.Lock()
	defer v.mu.Unlock()

	entry, ok := v.entries[burnID]
	if !ok || entry == nil || entry.consumed || len(entry.plaintext) == 0 {
		return nil, "", ErrBurnEntryNotFound
	}
	if time.Now().After(entry.expiresAt.Add(750 * time.Millisecond)) {
		v.shredEntryLocked(entry)
		delete(v.entries, burnID)
		return nil, "", ErrBurnEntryNotFound
	}
	if subtle.ConstantTimeCompare([]byte(entry.oneShotToken), []byte(token)) != 1 {
		return nil, "", ErrBurnEntryNotFound
	}

	out := make([]byte, len(entry.plaintext))
	copy(out, entry.plaintext)
	mime := entry.mimeType

	// Immediately zero vault-resident plaintext and mark consumed (single-use).
	clear(entry.plaintext)
	entry.plaintext = nil
	entry.consumed = true

	return out, mime, nil
}

// BurnNow immediately shreds any remaining RAM bytes for burnID, cancels its timer,
// removes it from the vault, and invokes its onBurn callback once.
func (v *BurnVault) BurnNow(burnID string) bool {
	v.mu.Lock()
	entry, ok := v.entries[burnID]
	if !ok {
		v.mu.Unlock()
		return false
	}
	cb := entry.onBurn
	entry.onBurn = nil
	v.shredEntryLocked(entry)
	delete(v.entries, burnID)
	v.mu.Unlock()

	if cb != nil {
		cb(burnID)
	}
	return true
}

// BurnAll shreds all active volatile RAM entries (e.g. on logout or app shutdown).
func (v *BurnVault) BurnAll() {
	v.mu.Lock()
	callbacks := make([]struct {
		id string
		fn func(string)
	}, 0, len(v.entries))
	for id, entry := range v.entries {
		if entry.onBurn != nil {
			callbacks = append(callbacks, struct {
				id string
				fn func(string)
			}{id: id, fn: entry.onBurn})
			entry.onBurn = nil
		}
		v.shredEntryLocked(entry)
		delete(v.entries, id)
	}
	v.mu.Unlock()

	for _, c := range callbacks {
		c.fn(c.id)
	}
}

func (v *BurnVault) shredEntryLocked(entry *burnVaultEntry) {
	if entry == nil {
		return
	}
	if entry.timer != nil {
		entry.timer.Stop()
		entry.timer = nil
	}
	if len(entry.plaintext) > 0 {
		clear(entry.plaintext)
		entry.plaintext = nil
	}
	entry.consumed = true
	entry.oneShotToken = ""
}
