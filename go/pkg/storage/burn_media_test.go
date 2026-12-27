package storage

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestBurnedMedia_TombstonePersistsAndShredsPayload(t *testing.T) {
	tmpDir := t.TempDir()
	dbPath := filepath.Join(tmpDir, "burn_test.db")

	db, err := OpenSQLiteDB(dbPath)
	if err != nil {
		t.Fatalf("OpenSQLiteDB failed: %v", err)
	}

	rawEv := `{"id":"msg-1","content":"🔥 Burn image","tags":[["burn-media","1"],["burn-id","bid-123"],["burn-ttl","5"],["burn-key","SECRETKEY"],["burn-nonce","SECRETNONCE"],["burn-cipher","SECRETCIPHER"],["burn-thumb","data:image/jpeg;base64,AAA"]]}`
	_, err = db.db.Exec(
		`INSERT INTO messages (profile_name, id, area, from_nick, from_pk, body, ts, is_e2e, raw_event_json) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		"alice", "msg-1", "NETMAIL", "bob", "bobpk", "🔥 Burn image", 1700000000, 1, rawEv,
	)
	if err != nil {
		t.Fatalf("insert message failed: %v", err)
	}

	if db.IsMediaBurned("alice", "bid-123") {
		t.Fatalf("expected bid-123 not burned initially")
	}

	if err := db.ShredMessageBurnPayload("alice", "msg-1", "bid-123"); err != nil {
		t.Fatalf("ShredMessageBurnPayload failed: %v", err)
	}

	if !db.IsMediaBurned("alice", "bid-123") {
		t.Fatalf("expected bid-123 to be marked burned")
	}

	var encBody, encRawAfter string
	if err := db.db.QueryRow(`SELECT body, raw_event_json FROM messages WHERE profile_name = 'alice' AND id = 'msg-1'`).Scan(&encBody, &encRawAfter); err != nil {
		t.Fatalf("query shredded message failed: %v", err)
	}
	body := db.decrypt(encBody)
	rawAfter, err := db.GetMessageRawEventJSON("alice", "msg-1")
	if err != nil {
		t.Fatalf("GetMessageRawEventJSON failed: %v", err)
	}
	if strings.Contains(rawAfter, "SECRETKEY") || strings.Contains(rawAfter, "SECRETNONCE") || strings.Contains(rawAfter, "SECRETCIPHER") {
		t.Fatalf("sensitive burn fields were not shredded: %s", rawAfter)
	}
	if !strings.Contains(rawAfter, `"burn-burned","1"`) {
		t.Fatalf("expected burn-burned tombstone tag in raw_event_json: %s", rawAfter)
	}
	if !strings.Contains(body, "burned") {
		t.Fatalf("expected burned tombstone body, got %q", body)
	}

	// Reopen DB and verify tombstone persists across restart
	_ = db.Close()
	db2, err := OpenSQLiteDB(dbPath)
	if err != nil {
		t.Fatalf("reopen OpenSQLiteDB failed: %v", err)
	}
	defer db2.Close()

	if !db2.IsMediaBurned("alice", "bid-123") {
		t.Fatalf("expected burned tombstone to persist after DB reopen")
	}
}
