package client

import (
	"fmt"

	"nostr_bbs/pkg/security"
)

// SetPrivKey stores the 32-byte Nostr private key in off-heap SplitSecret memory
// and clears any heap-resident PrivKeyBytes slice.
func (c *NostrClient) SetPrivKey(priv []byte) error {
	if c == nil {
		return fmt.Errorf("client is nil")
	}
	c.privMu.Lock()
	defer c.privMu.Unlock()
	if c.privKeySplit != nil {
		c.privKeySplit.Destroy()
		c.privKeySplit = nil
	}
	if len(c.PrivKeyBytes) > 0 {
		security.ZeroBytes(c.PrivKeyBytes)
		c.PrivKeyBytes = nil
	}
	if len(priv) == 0 {
		return nil
	}
	ss, err := security.NewSplitSecret(priv)
	if err != nil {
		return err
	}
	c.privKeySplit = ss
	return nil
}

// HasPrivKey reports whether the client holds a valid 32-byte private key.
func (c *NostrClient) HasPrivKey() bool {
	if c == nil {
		return false
	}
	c.privMu.RLock()
	ss := c.privKeySplit
	legacyLen := len(c.PrivKeyBytes)
	c.privMu.RUnlock()
	if ss != nil {
		var ok bool
		_ = ss.WithUnmasked(func(plain []byte) error {
			ok = len(plain) == 32
			return nil
		})
		return ok
	}
	return legacyLen == 32
}

// WithPrivKey temporarily unmasks the Nostr private key into a short-lived buffer,
// invokes fn, and immediately zeroizes the buffer on return.
func (c *NostrClient) WithPrivKey(fn func(priv []byte) error) error {
	if c == nil {
		return fmt.Errorf("client is nil")
	}
	c.privMu.RLock()
	ss := c.privKeySplit
	legacy := c.PrivKeyBytes
	c.privMu.RUnlock()

	if ss != nil {
		return ss.WithUnmasked(fn)
	}
	if len(legacy) > 0 {
		return fn(legacy)
	}
	return fmt.Errorf("private key is not loaded")
}

// DestroyPrivKey zeroizes and unmaps the client's Nostr private key.
func (c *NostrClient) DestroyPrivKey() {
	if c == nil {
		return
	}
	c.privMu.Lock()
	if c.privKeySplit != nil {
		c.privKeySplit.Destroy()
		c.privKeySplit = nil
	}
	if len(c.PrivKeyBytes) > 0 {
		security.ZeroBytes(c.PrivKeyBytes)
		c.PrivKeyBytes = nil
	}
	c.privMu.Unlock()
}
