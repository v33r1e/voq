package security

import (
	"bytes"
	"testing"
)

func TestSplitSecretRoundTripRemaskAndDestroy(t *testing.T) {
	orig := []byte("super-secret-master-db-key-0123456789")
	copyOrig := append([]byte(nil), orig...)

	ss, err := NewSplitSecret(copyOrig)
	if err != nil {
		t.Fatalf("NewSplitSecret: %v", err)
	}
	defer ss.Destroy()

	// Verify shares do not contain plaintext
	ss.mu.Lock()
	if bytes.Equal(ss.shareA, orig) || bytes.Equal(ss.shareB, orig) {
		ss.mu.Unlock()
		t.Fatalf("raw share must not equal plaintext")
	}
	prevA := append([]byte(nil), ss.shareA...)
	ss.mu.Unlock()

	if err := ss.WithUnmasked(func(plain []byte) error {
		if !bytes.Equal(plain, orig) {
			t.Fatalf("unmasked mismatch: got %q, want %q", plain, orig)
		}
		return nil
	}); err != nil {
		t.Fatalf("WithUnmasked: %v", err)
	}

	if err := ss.Remask(); err != nil {
		t.Fatalf("Remask: %v", err)
	}

	ss.mu.Lock()
	if bytes.Equal(ss.shareA, prevA) {
		ss.mu.Unlock()
		t.Fatalf("shareA did not change after Remask")
	}
	ss.mu.Unlock()

	if err := ss.WithUnmasked(func(plain []byte) error {
		if !bytes.Equal(plain, orig) {
			t.Fatalf("unmasked after remask mismatch: got %q, want %q", plain, orig)
		}
		return nil
	}); err != nil {
		t.Fatalf("WithUnmasked after remask: %v", err)
	}

	ss.Destroy()
	if err := ss.WithUnmasked(func(plain []byte) error { return nil }); err != ErrSecretDestroyed {
		t.Fatalf("expected ErrSecretDestroyed after Destroy, got %v", err)
	}
}
