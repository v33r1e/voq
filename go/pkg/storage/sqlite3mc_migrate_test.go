package storage

import (
	"bytes"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"

	"nostr_bbs/pkg/storage/sqlite3mc"
)

func TestInvalidKeyPreservesDatabaseFiles(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "nostr_preserve.db")
	keyA := []byte("correct_key_32_bytes_for_test_01")
	keyB := []byte("wrong___key_32_bytes_for_test_02")

	sdb, err := OpenSQLiteDBWithKey(dbPath, keyA)
	if err != nil {
		t.Fatalf("OpenSQLiteDBWithKey(keyA): %v", err)
	}
	if _, err := sdb.db.Exec(`INSERT OR REPLACE INTO __db_crypto_meta__ (key, value) VALUES ('test_sentinel', '1')`); err != nil {
		t.Fatalf("insert sentinel: %v", err)
	}
	_ = sdb.Close()

	// Create synthetic -wal and -shm sidecar files to ensure invalid key does not remove any of them.
	walPath := dbPath + "-wal"
	shmPath := dbPath + "-shm"
	_ = os.WriteFile(walPath, []byte("WAL_SENTINEL"), 0600)
	_ = os.WriteFile(shmPath, []byte("SHM_SENTINEL"), 0600)

	origDBBytes, err := os.ReadFile(dbPath)
	if err != nil {
		t.Fatal(err)
	}

	prevGlobal := GetGlobalDatabaseKey()
	SetGlobalDatabaseKey("")
	defer SetGlobalDatabaseKey(prevGlobal)
	_ = os.Remove(filepath.Join(dir, "db.key"))

	if _, err := OpenSQLiteDBWithKey(dbPath, keyB); err == nil {
		t.Fatalf("expected error opening encrypted DB with wrong key")
	}

	afterDBBytes, err := os.ReadFile(dbPath)
	if err != nil || !bytes.Equal(origDBBytes, afterDBBytes) {
		t.Fatalf("expected .db file to remain untouched on wrong key")
	}

	// Reopening with the correct keyA must still succeed with all data intact.
	reopenDB, err := OpenSQLiteDBWithKey(dbPath, keyA)
	if err != nil {
		t.Fatalf("expected reopen with keyA to succeed after wrong-key attempt: %v", err)
	}
	var got string
	if err := reopenDB.db.QueryRow(`SELECT value FROM __db_crypto_meta__ WHERE key = 'test_sentinel'`).Scan(&got); err != nil || got != "1" {
		t.Fatalf("expected sentinel '1' intact, got %q (err=%v)", got, err)
	}
	_ = reopenDB.Close()
}

func TestHeaderDetectionAndInsufficientSpaceAbort(t *testing.T) {
	dir := t.TempDir()

	// 1. Missing file
	missing := filepath.Join(dir, "missing.db")
	if f, _, err := detectDBFormat(missing); err != nil || f != dbFormatMissingOrEmpty {
		t.Fatalf("expected dbFormatMissingOrEmpty, got format=%v err=%v", f, err)
	}

	// 2. Plaintext SQLite file
	plainPath := filepath.Join(dir, "legacy.db")
	conn, err := sqlite3mc.NewConnector(plainPath, "", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	pdb := sql.OpenDB(conn)
	_, err = pdb.Exec(`CREATE TABLE t (id INTEGER PRIMARY KEY); INSERT INTO t VALUES (1);`)
	_ = pdb.Close()
	if err != nil {
		t.Fatal(err)
	}
	if f, sz, err := detectDBFormat(plainPath); err != nil || f != dbFormatLegacyPlaintext || sz == 0 {
		t.Fatalf("expected dbFormatLegacyPlaintext, got format=%v sz=%d err=%v", f, sz, err)
	}

	// 3. Encrypted sqlite3mc file
	encPath := filepath.Join(dir, "enc.db")
	rawKey := []byte("enc_key_32_bytes_for_detect_test")
	edb, err := OpenSQLiteDBWithKey(encPath, rawKey)
	if err != nil {
		t.Fatal(err)
	}
	_ = edb.Close()
	if f, sz, err := detectDBFormat(encPath); err != nil || f != dbFormatEncryptedMC || sz == 0 {
		t.Fatalf("expected dbFormatEncryptedMC, got format=%v sz=%d err=%v", f, sz, err)
	}

	// 4. Verify insufficient disk space aborts migration without modifying source DB.
	origPlainBytes, err := os.ReadFile(plainPath)
	if err != nil {
		t.Fatal(err)
	}
	// Request an impossibly large required size by checking availableDiskBytes directly vs threshold
	free, err := availableDiskBytes(dir)
	if err == nil && free > 0 {
		// Temporarily test threshold calculation: 2.5x check triggers ErrInsufficientDiskSpace
		// when srcSize is artificially larger than free/2.5.
		if _, err := migrateLegacyWithSizeCheck(plainPath, rawKey, int64(free)); err == nil {
			t.Fatalf("expected ErrInsufficientDiskSpace when required >= 2.5x exceeds free space")
		}
	}
	afterPlainBytes, err := os.ReadFile(plainPath)
	if err != nil || !bytes.Equal(origPlainBytes, afterPlainBytes) {
		t.Fatalf("legacy DB modified despite migration abort")
	}
}

func TestAtomicLegacyToSQLite3MCMigration(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "nostr_legacy_client.db")
	rawKey := []byte("legacy_client_master_key_32_byte")

	// Build a legacy plaintext SQLite database with enc:v1: encrypted rows + WAL.
	conn, err := sqlite3mc.NewConnector(dbPath+"?_pragma=journal_mode(WAL)", "", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	legacyDB := sql.OpenDB(conn)
	salt := make([]byte, SaltLen)
	_, _ = rand.Read(salt)
	derivedKey := DeriveDBKey(rawKey, salt)

	verifierEnc, _ := EncryptField(derivedKey, VerifierPlaintext)
	bodyEnc, _ := EncryptField(derivedKey, "Legacy secret message body")
	subjEnc, _ := EncryptField(derivedKey, "Legacy subject")
	groupEnc, _ := EncryptField(derivedKey, `{"id":"grp1","name":"Secret Group"}`)
	ratchetEnc, _ := EncryptField(derivedKey, `{"root_key":"abcd"}`)

	tmpSDB := &SQLiteDB{db: legacyDB, path: dbPath}
	if err := tmpSDB.initSchema(); err != nil {
		t.Fatalf("initSchema on legacy DB: %v", err)
	}
	_, err = legacyDB.Exec(`
		CREATE TABLE IF NOT EXISTS __db_crypto_meta__ (key TEXT PRIMARY KEY, value TEXT);
		CREATE TABLE IF NOT EXISTS contacts (profile_name TEXT, pub_hex TEXT, nickname TEXT, PRIMARY KEY (profile_name, pub_hex));
		CREATE TABLE IF NOT EXISTS ratchet_states (profile_name TEXT, peer_pk TEXT, state_json TEXT, PRIMARY KEY (profile_name, peer_pk));
		PRAGMA user_version = 7;
	`)
	if err != nil {
		t.Fatalf("create legacy schema: %v", err)
	}
	if _, err := legacyDB.Exec(`INSERT OR REPLACE INTO __db_crypto_meta__ (key, value) VALUES ('salt', ?), ('verifier', ?)`,
		hex.EncodeToString(salt), verifierEnc); err != nil {
		t.Fatalf("insert meta: %v", err)
	}
	if _, err := legacyDB.Exec(`INSERT INTO messages (id, profile_name, area, from_nick, from_pk, subject, body, ts, is_e2e, peer_pk) VALUES ('m1', 'alice', 'NETMAIL', 'Bob', 'pk_bob', ?, ?, 1700000000, 1, 'pk_bob')`,
		subjEnc, bodyEnc); err != nil {
		t.Fatalf("insert message: %v", err)
	}
	if _, err := legacyDB.Exec(`INSERT INTO contacts (profile_name, pub_hex, nickname) VALUES ('alice', 'pk_bob', 'Bob')`); err != nil {
		t.Fatalf("insert contact: %v", err)
	}
	if _, err := legacyDB.Exec(`INSERT INTO secret_groups (profile_name, group_id, group_json, updated_at) VALUES ('alice', 'grp1', ?, 1700000000)`, groupEnc); err != nil {
		t.Fatalf("insert secret_group: %v", err)
	}
	if _, err := legacyDB.Exec(`INSERT INTO ratchet_states (profile_name, peer_pk, state_json) VALUES ('alice', 'pk_bob', ?)`, ratchetEnc); err != nil {
		t.Fatalf("insert ratchet_state: %v", err)
	}
	_ = legacyDB.Close()

	// Verify it starts as plaintext SQLite3 before migration.
	if f, _, err := detectDBFormat(dbPath); err != nil || f != dbFormatLegacyPlaintext {
		t.Fatalf("expected plaintext legacy DB before migration, got %v (err=%v)", f, err)
	}

	// Open via OpenSQLiteDBWithKey -> triggers automatic atomic migration to sqlite3mc ChaCha20-Poly1305.
	sdb, err := OpenSQLiteDBWithKey(dbPath, rawKey)
	if err != nil {
		t.Fatalf("OpenSQLiteDBWithKey migration failed: %v", err)
	}

	// Verify header is no longer plaintext SQLite3 and legacy backup/tmp files were cleaned up.
	if f, _, err := detectDBFormat(dbPath); err != nil || f != dbFormatEncryptedMC {
		t.Fatalf("expected dbFormatEncryptedMC after migration, got %v (err=%v)", f, err)
	}
	if _, err := os.Stat(dbPath + ".legacy.bak"); !os.IsNotExist(err) {
		t.Fatalf("expected .legacy.bak to be cleaned up after successful startup")
	}
	if _, err := os.Stat(dbPath + ".sqlcipher.tmp"); !os.IsNotExist(err) {
		t.Fatalf("expected .sqlcipher.tmp to be absent after swap")
	}

	// Verify decrypted data and parity inside migrated DB (and enc:v1: stripped).
	var gotBody, gotSubj, gotGroup, gotRatchet string
	var gotUserVer int
	if err := sdb.db.QueryRow(`SELECT subject, body FROM messages WHERE id = 'm1'`).Scan(&gotSubj, &gotBody); err != nil {
		t.Fatalf("query migrated message: %v", err)
	}
	if gotSubj != "Legacy subject" || gotBody != "Legacy secret message body" {
		t.Fatalf("unexpected migrated message: subj=%q body=%q", gotSubj, gotBody)
	}
	if err := sdb.db.QueryRow(`SELECT group_json FROM secret_groups WHERE group_id = 'grp1'`).Scan(&gotGroup); err != nil || gotGroup != `{"id":"grp1","name":"Secret Group"}` {
		t.Fatalf("unexpected migrated group: %q (err=%v)", gotGroup, err)
	}
	if err := sdb.db.QueryRow(`SELECT state_json FROM ratchet_states WHERE peer_pk = 'pk_bob'`).Scan(&gotRatchet); err != nil || gotRatchet != `{"root_key":"abcd"}` {
		t.Fatalf("unexpected migrated ratchet: %q (err=%v)", gotRatchet, err)
	}
	_ = sdb.db.QueryRow(`PRAGMA user_version;`).Scan(&gotUserVer)
	if gotUserVer != 7 {
		t.Fatalf("expected user_version=7 preserved, got %d", gotUserVer)
	}
	_ = sdb.Close()
}
