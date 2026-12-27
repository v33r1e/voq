package client

import (
	"bytes"
	"testing"
)

func TestClientPrivKeySplitSecretLifecycle(t *testing.T) {
	c := &NostrClient{}
	raw := bytes.Repeat([]byte{0x42}, 32)
	if err := c.SetPrivKey(raw); err != nil {
		t.Fatalf("SetPrivKey failed: %v", err)
	}
	if len(c.PrivKeyBytes) != 0 {
		t.Fatalf("expected heap PrivKeyBytes to be nil when stored in SplitSecret")
	}
	if !c.HasPrivKey() {
		t.Fatalf("expected HasPrivKey() true")
	}

	var got []byte
	if err := c.WithPrivKey(func(priv []byte) error {
		got = append([]byte(nil), priv...)
		return nil
	}); err != nil {
		t.Fatalf("WithPrivKey failed: %v", err)
	}
	if !bytes.Equal(got, raw) {
		t.Fatalf("unmasked key mismatch")
	}

	c.DestroyPrivKey()
	if c.HasPrivKey() {
		t.Fatalf("expected HasPrivKey() false after DestroyPrivKey")
	}
	if err := c.WithPrivKey(func(priv []byte) error { return nil }); err == nil {
		t.Fatalf("expected WithPrivKey to fail after DestroyPrivKey")
	}
}
