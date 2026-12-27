package secretgroups

import (
	"encoding/hex"
	"encoding/json"
	"testing"
	"time"

	"nostr_bbs/pkg/crypto"
	"nostr_bbs/pkg/models"
)

func TestSecretGroups_UnsyncedClockGatesAgeRekeyAndGracePurge(t *testing.T) {
	privBytes, _ := GenerateMasterSecret()
	pubBytes, _ := crypto.PubKeyGen(privBytes)
	privHex := hex.EncodeToString(privBytes)
	pubHex := hex.EncodeToString(pubBytes)

	now := time.Date(2026, 6, 10, 12, 0, 0, 0, time.UTC)
	m := NewManager(t.TempDir(), "clock_test_prof", privHex, pubHex, "Alice", nil)
	m.nowFn = func() time.Time { return now }
	synced := false
	m.clockSyncedFn = func() bool { return synced }

	g, err := m.CreateGroup("Skewed Group")
	if err != nil {
		t.Fatalf("CreateGroup: %v", err)
	}
	// Make epoch appear 72 hours old and add an old grace secret.
	m.mu.Lock()
	g.EpochStartedAt = now.Add(-72 * time.Hour).Unix()
	g.GraceSecrets = append(g.GraceSecrets, GraceSecretEntry{
		SecretHex:    g.MasterSecretHex,
		SupersededAt: now.Add(-100 * time.Hour).Unix(),
	})
	m.mu.Unlock()

	// 1. Unsynced clock MUST NOT trigger age-based rekey.
	rotated, err := m.MaybePeriodicRekey(g.ID)
	if err != nil {
		t.Fatalf("MaybePeriodicRekey unsynced: %v", err)
	}
	if rotated {
		t.Fatal("expected ageExceeded rotation to be gated while clock is unsynced")
	}

	// 2. Unsynced clock MUST NOT purge expired GraceSecrets.
	if purged := m.PurgeExpiredGraceSecrets(); purged != 0 {
		t.Fatalf("expected 0 purged grace secrets while unsynced, got %d", purged)
	}

	// 3. Message-count rotation MUST still work even while unsynced.
	m.mu.Lock()
	g.EpochMsgCount = DefaultEpochMaxMessages
	m.mu.Unlock()
	rotated, err = m.MaybePeriodicRekey(g.ID)
	if err != nil {
		t.Fatalf("MaybePeriodicRekey msgsExceeded: %v", err)
	}
	if !rotated {
		t.Fatal("expected message-count rotation to succeed even while clock is unsynced")
	}

	// 4. Once synced, GraceSecrets older than graceWindow ARE purged.
	synced = true
	if purged := m.PurgeExpiredGraceSecrets(); purged == 0 {
		t.Fatal("expected expired grace secret to be purged once clock is synced")
	}
}

func TestSecretGroups_MidnightSnapshotConsistency(t *testing.T) {
	privBytes, _ := GenerateMasterSecret()
	pubBytes, _ := crypto.PubKeyGen(privBytes)
	privHex := hex.EncodeToString(privBytes)
	pubHex := hex.EncodeToString(pubBytes)

	// First call returns 23:59:59 UTC on June 10; if code called nowTime() twice, second call would be June 11!
	calls := 0
	tBefore := time.Date(2026, 6, 10, 23, 59, 59, 0, time.UTC)
	tAfter := time.Date(2026, 6, 11, 0, 0, 1, 0, time.UTC)

	var publishedEv *models.Event
	m := NewManager(t.TempDir(), "midnight_prof", privHex, pubHex, "Alice", func(ev *models.Event) error {
		publishedEv = ev
		return nil
	})
	m.nowFn = func() time.Time {
		calls++
		if calls == 1 {
			return tBefore
		}
		return tAfter
	}

	g, err := m.CreateGroup("Midnight Group")
	if err != nil {
		t.Fatalf("CreateGroup: %v", err)
	}

	// Reset counter right before SendMessage so first call inside SendMessage is tBefore.
	calls = 0
	if _, err := m.SendMessage(g.ID, "Hello at midnight"); err != nil {
		t.Fatalf("SendMessage: %v", err)
	}
	if publishedEv == nil {
		t.Fatal("expected published event")
	}

	evDate := time.Unix(publishedEv.CreatedAt, 0).UTC().Format("2006-01-02")
	secBytes, _ := hex.DecodeString(g.MasterSecretHex)
	wantTopic := ComputeEpochTopic(secBytes, evDate)

	var gotTopic string
	for _, tag := range publishedEv.Tags {
		if len(tag) >= 2 && tag[0] == "t" {
			gotTopic = tag[1]
		}
	}
	if gotTopic != wantTopic {
		t.Fatalf("epoch topic mismatch across midnight: evDate=%s want=%s got=%s", evDate, wantTopic, gotTopic)
	}
}

func TestSecretGroups_ClampFutureRekeyEpochStartedAt(t *testing.T) {
	alicePriv, _ := GenerateMasterSecret()
	alicePub, _ := crypto.PubKeyGen(alicePriv)
	bobPriv, _ := GenerateMasterSecret()
	bobPub, _ := crypto.PubKeyGen(bobPriv)

	now := time.Date(2026, 6, 10, 12, 0, 0, 0, time.UTC)
	m := NewManager(t.TempDir(), "clamp_rekey_prof", hex.EncodeToString(alicePriv), hex.EncodeToString(alicePub), "Alice", nil)
	m.nowFn = func() time.Time { return now }

	g, err := m.CreateGroup("Clamp Group")
	if err != nil {
		t.Fatalf("CreateGroup: %v", err)
	}
	bobPubHex := hex.EncodeToString(bobPub)
	m.mu.Lock()
	g.Members[bobPubHex] = &GroupMember{PubKey: bobPubHex, Nick: "Bob", JoinedAt: now.Unix(), Role: "member"}
	m.mu.Unlock()

	newRoot, _ := GenerateMasterSecret()
	futureCreatedAt := now.Add(48 * time.Hour).Unix()
	payload := GroupRekeyPayload{
		Type:               RekeyPayloadType,
		GroupID:            g.ID,
		Title:              g.Title,
		NewMasterSecretHex: hex.EncodeToString(newRoot),
		Generation:         g.Generation + 1,
		SenderPK:           bobPubHex,
		SenderNick:         "Bob",
		CreatedAt:          futureCreatedAt,
		Members:            g.Members,
	}
	raw, _ := json.Marshal(payload)
	rumor := &models.Event{
		PubKey:    bobPubHex,
		CreatedAt: futureCreatedAt,
		Kind:      models.KIND_RUMOR,
		Content:   string(raw),
	}
	if !m.HandleIncomingGiftWrap(bobPubHex, rumor) {
		t.Fatal("expected HandleIncomingGiftWrap to accept valid rekey payload")
	}

	m.mu.RLock()
	gotStart := g.EpochStartedAt
	m.mu.RUnlock()
	if gotStart > now.Unix() {
		t.Fatalf("expected EpochStartedAt to be clamped <= %d, got %d", now.Unix(), gotStart)
	}
}
