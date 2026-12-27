package secretgroups

import (
	"encoding/hex"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"nostr_bbs/pkg/models"
)

// strictRelayAccepts mimics strfry validation: e/p tag values must be 32-byte hex.
func strictRelayAccepts(ev *models.Event) (bool, []string) {
	for _, t := range ev.Tags {
		if len(t) >= 2 && (t[0] == "e" || t[0] == "p") {
			if b, err := hex.DecodeString(t[1]); err != nil || len(b) != 32 {
				return false, t
			}
		}
	}
	return true, nil
}

// TestSecretGroupEventsPassStrictRelayTagValidation ensures that EVERY event type produced
// by the secret groups manager (text, file meta + chunks, leave notice) would be accepted by
// strict relays (damus.io / primal.net / nos.lol). A malformed ["e","sg_..."] tag previously
// caused all group messages to be silently rejected in production.
func TestSecretGroupEventsPassStrictRelayTagValidation(t *testing.T) {
	tmpDir := t.TempDir()
	alicePriv, alicePub := generateTestKeyPair()
	_, bobPub := generateTestKeyPair()

	var mu sync.Mutex
	var bus []*models.Event
	publishFn := func(ev *models.Event) error {
		mu.Lock()
		bus = append(bus, ev)
		mu.Unlock()
		return nil
	}
	m := NewManager(tmpDir, "alice", alicePriv, alicePub, "Alice", publishFn)

	g, err := m.CreateGroup("Strict Tags")
	if err != nil {
		t.Fatalf("CreateGroup: %v", err)
	}
	if err := m.InviteMember(g.ID, bobPub); err != nil {
		t.Fatalf("InviteMember: %v", err)
	}
	if _, err := m.SendMessage(g.ID, "text message"); err != nil {
		t.Fatalf("SendMessage: %v", err)
	}
	fp := filepath.Join(tmpDir, "doc.txt")
	_ = os.WriteFile(fp, make([]byte, 40*1024), 0644)
	if _, err := m.SendFile(g.ID, fp, nil); err != nil {
		t.Fatalf("SendFile: %v", err)
	}
	_ = m.LeaveGroup(g.ID)
	time.Sleep(300 * time.Millisecond) // async publishes

	mu.Lock()
	defer mu.Unlock()
	if len(bus) < 4 {
		t.Fatalf("expected >= 4 published events, got %d", len(bus))
	}
	for _, ev := range bus {
		if ok, bad := strictRelayAccepts(ev); !ok {
			t.Fatalf("event kind=%d would be REJECTED by strict relays, malformed tag: %v", ev.Kind, bad)
		}
	}
}

func TestSanitizeFixedSizeTags(t *testing.T) {
	valid := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	in := [][]string{
		{"t", "sg_abc"},
		{"e", "sg_abc", "", "root"},
		{"e", valid},
		{"p", "nothex"},
		{"p", valid},
	}
	out := sanitizeFixedSizeTags(in)
	if len(out) != 3 {
		t.Fatalf("expected 3 tags after sanitize, got %d: %v", len(out), out)
	}
	for _, tg := range out {
		if (tg[0] == "e" || tg[0] == "p") && tg[1] != valid {
			t.Fatalf("malformed tag survived: %v", tg)
		}
	}
}
