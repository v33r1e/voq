package storage

import (
	"path/filepath"
	"testing"
	"time"

	"nostr_bbs/pkg/clock"
	"nostr_bbs/pkg/models"
)

func openTestSQLiteDB(t *testing.T) *SQLiteDB {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "test_clock_order.db")
	db, err := OpenSQLiteDB(dbPath)
	if err != nil {
		t.Fatalf("OpenSQLiteDB: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func TestClockStatePersistenceAndFutureWatermarkClamping(t *testing.T) {
	clock.ResetForTest()
	defer clock.ResetForTest()

	db := openTestSQLiteDB(t)

	// 1. Persist and reload clock_state.
	now := time.Now().UTC()
	if err := db.SaveClockState(-120, now.Unix()); err != nil {
		t.Fatalf("SaveClockState: %v", err)
	}
	off, utc, ok := db.LoadClockState()
	if !ok || off != -120 || utc != now.Unix() {
		t.Fatalf("LoadClockState mismatch: ok=%v off=%d utc=%d", ok, off, utc)
	}

	// 2. Poisoned future purged_before_ts watermark is clamped once clock is synced.
	futureCutoff := now.Add(48 * time.Hour).Unix()
	if err := db.SaveAreaRetentionWatermark("alice", "EN.NOSTR.BBS", futureCutoff); err != nil {
		t.Fatalf("SaveAreaRetentionWatermark: %v", err)
	}

	// Sync clock with 3 relays reporting real now.
	clock.ObserveRelayDate("r1.test", now, 0)
	clock.ObserveRelayDate("r2.test", now, 0)
	clock.ObserveRelayDate("r3.test", now, 0)
	if !clock.IsSynced() {
		t.Fatal("expected clock to be synced")
	}

	wm := db.GetAreaRetentionWatermark("alice", "EN.NOSTR.BBS")
	if wm > clock.Unix()+5 {
		t.Fatalf("expected future-poisoned watermark to be clamped <= %d, got %d", clock.Unix(), wm)
	}
}

func TestSortTS_ClampingLiveLaggingBackfillAndDuplicates(t *testing.T) {
	clock.ResetForTest()
	defer clock.ResetForTest()

	db := openTestSQLiteDB(t)
	now := clock.Unix()
	prof := "alice"
	area := "RU.TEST.CLOCK"

	// 1. Normal live message M1 at t = now - 60.
	m1 := &models.Message{
		ID: "msg_1", From: "Alice", FromPK: "aaaa", Body: "Question", TS: now - 60, IsLive: true,
	}
	if err := db.InsertMessage(prof, m1, area); err != nil {
		t.Fatalf("insert m1: %v", err)
	}

	// 2. Live reply M2 from a peer with a lagging clock (-5 minutes behind!), within 10m live window.
	m2 := &models.Message{
		ID: "msg_2", From: "Bob", FromPK: "bbbb", Body: "Lagging live reply", TS: now - 300, IsLive: true,
	}
	if err := db.InsertMessage(prof, m2, area); err != nil {
		t.Fatalf("insert m2: %v", err)
	}
	if m2.SortTS <= m1.SortTS {
		t.Fatalf("expected live lagging reply sort_ts (%d) > m1 sort_ts (%d)", m2.SortTS, m1.SortTS)
	}

	// 3. Peer message M3 with absurd future timestamp (+2 hours) -> clamped to <= now, raw JSON untouched.
	m3 := &models.Message{
		ID: "msg_3", From: "Charlie", FromPK: "cccc", Body: "Future msg", TS: now + 7200, IsLive: true,
	}
	if err := db.InsertMessage(prof, m3, area); err != nil {
		t.Fatalf("insert m3: %v", err)
	}
	if m3.TS > now+60 {
		t.Fatalf("expected future ts to be clamped <= %d, got %d", now, m3.TS)
	}

	// 4. Historical backfill M0 from a slow relay (IsLive=false, yesterday) -> must sort BEFORE m1!
	m0 := &models.Message{
		ID: "msg_0", From: "Dave", FromPK: "dddd", Body: "Yesterday history", TS: now - 86400, IsLive: false,
	}
	if err := db.InsertMessage(prof, m0, area); err != nil {
		t.Fatalf("insert m0: %v", err)
	}

	// 5. Duplicate delivery of M1 from a second relay after M2/M3 -> MUST preserve original sort_ts!
	origM1SortTS := m1.SortTS
	m1Dup := &models.Message{
		ID: "msg_1", From: "Alice", FromPK: "aaaa", Body: "Question", TS: now - 60, IsLive: true,
	}
	if err := db.InsertMessage(prof, m1Dup, area); err != nil {
		t.Fatalf("re-insert m1 dup: %v", err)
	}
	if m1Dup.SortTS != origM1SortTS {
		t.Fatalf("duplicate insert overwrote sort_ts: want %d, got %d", origM1SortTS, m1Dup.SortTS)
	}

	// Verify final chat order: msg_0 -> msg_1 -> msg_2 -> msg_3!
	allMsgs, err := db.LoadAllMessages(prof)
	if err != nil {
		t.Fatalf("LoadAllMessages: %v", err)
	}
	msgs := allMsgs[area]
	wantOrder := []string{"msg_0", "msg_1", "msg_2", "msg_3"}
	if len(msgs) != len(wantOrder) {
		t.Fatalf("expected %d messages, got %d", len(wantOrder), len(msgs))
	}
	for i, wantID := range wantOrder {
		if msgs[i].ID != wantID {
			t.Fatalf("position %d: want %s, got %s", i, wantID, msgs[i].ID)
		}
	}
}
