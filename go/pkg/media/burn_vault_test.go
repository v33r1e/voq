package media

import (
	"sync/atomic"
	"testing"
	"time"
)

func TestBurnVault_OneShotAndImmediateBurn(t *testing.T) {
	v := NewBurnVault()
	var burnedCount atomic.Int32

	secret := []byte("secret-raster-plaintext")
	tok, _, err := v.StoreForViewing("burn-1", "image/jpeg", secret, 10, func(id string) {
		if id == "burn-1" {
			burnedCount.Add(1)
		}
	})
	if err != nil {
		t.Fatalf("StoreForViewing failed: %v", err)
	}

	// Wrong token rejected
	if _, _, err := v.ConsumeOneShot("burn-1", "wrong-token"); err == nil {
		t.Fatalf("expected wrong token rejection")
	}

	// First valid read succeeds
	out, mime, err := v.ConsumeOneShot("burn-1", tok)
	if err != nil || mime != "image/jpeg" || string(out) != "secret-raster-plaintext" {
		t.Fatalf("unexpected first consume result: err=%v mime=%q len=%d", err, mime, len(out))
	}
	clear(out)

	// Replay with same token MUST fail
	if _, _, err := v.ConsumeOneShot("burn-1", tok); err == nil {
		t.Fatalf("expected replay consumption to fail")
	}

	// BurnNow triggers callback once
	if !v.BurnNow("burn-1") {
		t.Fatalf("expected BurnNow to return true")
	}
	if v.BurnNow("burn-1") {
		t.Fatalf("expected second BurnNow to return false")
	}
	if burnedCount.Load() != 1 {
		t.Fatalf("expected onBurn callback once, got %d", burnedCount.Load())
	}
}

func TestBurnVault_FailsafeTimerAutoShreds(t *testing.T) {
	v := NewBurnVault()
	done := make(chan string, 1)

	_, _, err := v.StoreForViewing("burn-ttl-1", "image/png", []byte("ephemeral"), 1, func(id string) {
		done <- id
	})
	if err != nil {
		t.Fatalf("StoreForViewing failed: %v", err)
	}

	select {
	case id := <-done:
		if id != "burn-ttl-1" {
			t.Fatalf("unexpected burned id: %s", id)
		}
	case <-time.After(3 * time.Second):
		t.Fatalf("expected failsafe auto-shred within 3s for 1s TTL")
	}
}
