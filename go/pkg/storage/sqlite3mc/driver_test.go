package sqlite3mc

import (
	"bytes"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestSQLite3MCDriver(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "encrypted.db")

	rawKey := make([]byte, 32)
	if _, err := rand.Read(rawKey); err != nil {
		t.Fatal(err)
	}
	keyHex := hex.EncodeToString(rawKey)

	conn, err := NewConnector(dbPath+"?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)", "chacha20", keyHex, nil)
	if err != nil {
		t.Fatalf("NewConnector: %v", err)
	}
	db := sql.OpenDB(conn)
	db.SetMaxOpenConns(4)

	if _, err := db.Exec(`CREATE TABLE notes (id INTEGER PRIMARY KEY, body TEXT NOT NULL);`); err != nil {
		t.Fatalf("create table: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO notes (body) VALUES (?);`, "secret chacha20 payload"); err != nil {
		t.Fatalf("insert: %v", err)
	}

	var got string
	if err := db.QueryRow(`SELECT body FROM notes WHERE id = 1;`).Scan(&got); err != nil {
		t.Fatalf("select: %v", err)
	}
	if got != "secret chacha20 payload" {
		t.Fatalf("unexpected body: %q", got)
	}
	_ = db.Close()

	// Verify file on disk does NOT have plaintext "SQLite format 3\x00" header or plaintext payload.
	rawBytes, err := os.ReadFile(dbPath)
	if err != nil {
		t.Fatalf("read db file: %v", err)
	}
	if len(rawBytes) < 16 {
		t.Fatalf("db file too small: %d bytes", len(rawBytes))
	}
	if bytes.HasPrefix(rawBytes, []byte("SQLite format 3\x00")) {
		t.Fatalf("expected encrypted header, got plaintext SQLite format 3 header")
	}
	if bytes.Contains(rawBytes, []byte("secret chacha20 payload")) {
		t.Fatalf("plaintext payload leaked in encrypted db file")
	}

	// Verify wrong key fails fast with ErrWrongKeyOrNotADB.
	wrongKey := make([]byte, 32)
	wrongConn, err := NewConnector(dbPath, "chacha20", hex.EncodeToString(wrongKey), nil)
	if err != nil {
		t.Fatalf("NewConnector wrong key: %v", err)
	}
	wrongDB := sql.OpenDB(wrongConn)
	defer wrongDB.Close()
	if err := wrongDB.Ping(); !errors.Is(err, ErrWrongKeyOrNotADB) {
		t.Fatalf("expected ErrWrongKeyOrNotADB for wrong key, got: %v", err)
	}

	// Verify correct key reopens cleanly.
	reopenConn, err := NewConnector(dbPath, "chacha20", keyHex, nil)
	if err != nil {
		t.Fatalf("NewConnector reopen: %v", err)
	}
	reopenDB := sql.OpenDB(reopenConn)
	defer reopenDB.Close()
	if err := reopenDB.QueryRow(`SELECT body FROM notes WHERE id = 1;`).Scan(&got); err != nil {
		t.Fatalf("reopen select: %v", err)
	}
	if got != "secret chacha20 payload" {
		t.Fatalf("unexpected reopened body: %q", got)
	}
}
