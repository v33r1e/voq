package security

import (
	"crypto/rand"
	"errors"
	"runtime"
	"sync"
	"time"
)

var ErrSecretDestroyed = errors.New("split secret has been destroyed")

// SplitSecret stores sensitive key material outside the Go heap as two XOR-masked
// shares (shareA ^ shareB), locked in physical RAM when permitted by OS limits.
type SplitSecret struct {
	mu      sync.Mutex
	length  int
	shareA  []byte
	shareB  []byte
	rawA    []byte
	rawB    []byte
	lockedA bool
	lockedB bool
	closed  bool
	stopCh  chan struct{}
}

// ZeroBytes overwrites b with zeros and prevents dead-store elimination.
func ZeroBytes(b []byte) {
	for i := range b {
		b[i] = 0
	}
	runtime.KeepAlive(b)
}

// NewSplitSecret allocates off-heap memory for secret, splits it into two XOR
// shares, and starts periodic background re-masking.
func NewSplitSecret(secret []byte) (*SplitSecret, error) {
	s := &SplitSecret{
		stopCh: make(chan struct{}),
	}
	if err := s.Set(secret); err != nil {
		return nil, err
	}
	go s.remaskLoop()
	return s, nil
}

// Set replaces the stored secret in off-heap XOR shares.
func (s *SplitSecret) Set(secret []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return ErrSecretDestroyed
	}
	s.releaseSharesLocked()

	n := len(secret)
	if n == 0 {
		s.length = 0
		return nil
	}

	rawA, lockedA, err := allocLockedBytes(n)
	if err != nil {
		return err
	}
	rawB, lockedB, err := allocLockedBytes(n)
	if err != nil {
		freeLockedBytes(rawA, lockedA)
		return err
	}

	shareA := rawA[:n]
	shareB := rawB[:n]
	if _, err := rand.Read(shareA); err != nil {
		freeLockedBytes(rawA, lockedA)
		freeLockedBytes(rawB, lockedB)
		return err
	}
	for i := 0; i < n; i++ {
		shareB[i] = shareA[i] ^ secret[i]
	}

	s.rawA, s.rawB = rawA, rawB
	s.shareA, s.shareB = shareA, shareB
	s.lockedA, s.lockedB = lockedA, lockedB
	s.length = n
	return nil
}

// WithUnmasked reconstructs the secret into a temporary buffer, invokes fn,
// and immediately zeroizes the temporary buffer before returning.
func (s *SplitSecret) WithUnmasked(fn func(plain []byte) error) error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return ErrSecretDestroyed
	}
	n := s.length
	if n == 0 {
		s.mu.Unlock()
		return fn(nil)
	}
	plain := make([]byte, n)
	for i := 0; i < n; i++ {
		plain[i] = s.shareA[i] ^ s.shareB[i]
	}
	s.mu.Unlock()

	defer ZeroBytes(plain)
	return fn(plain)
}

// Remask XORs both shares with fresh random bytes so static memory snapshots
// cannot correlate shares across time.
func (s *SplitSecret) Remask() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.length == 0 {
		return nil
	}
	mask := make([]byte, s.length)
	defer ZeroBytes(mask)
	if _, err := rand.Read(mask); err != nil {
		return err
	}
	for i := 0; i < s.length; i++ {
		s.shareA[i] ^= mask[i]
		s.shareB[i] ^= mask[i]
	}
	return nil
}

// IsMemoryLocked reports whether both off-heap share pages are mlock/VirtualLock-ed.
func (s *SplitSecret) IsMemoryLocked() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.length > 0 && s.lockedA && s.lockedB
}

// Destroy zeroizes and unmaps all off-heap shares.
func (s *SplitSecret) Destroy() {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.closed = true
	close(s.stopCh)
	s.releaseSharesLocked()
	s.mu.Unlock()
}

func (s *SplitSecret) releaseSharesLocked() {
	if s.rawA != nil {
		freeLockedBytes(s.rawA, s.lockedA)
		s.rawA = nil
		s.shareA = nil
		s.lockedA = false
	}
	if s.rawB != nil {
		freeLockedBytes(s.rawB, s.lockedB)
		s.rawB = nil
		s.shareB = nil
		s.lockedB = false
	}
	s.length = 0
}

func (s *SplitSecret) remaskLoop() {
	ticker := time.NewTicker(60 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-s.stopCh:
			return
		case <-ticker.C:
			_ = s.Remask()
		}
	}
}
