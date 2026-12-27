package storage

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/crypto/argon2"

	"nostr_bbs/pkg/storage/sqlite3mc"
)

var sqlitePlaintextHeader = []byte("SQLite format 3\x00")

// ErrInsufficientDiskSpace is returned when free disk space is below the 2.5x migration threshold.
var ErrInsufficientDiskSpace = errors.New("insufficient disk space for encrypted database migration")

type dbFileFormat int

const (
	dbFormatMissingOrEmpty dbFileFormat = iota
	dbFormatLegacyPlaintext
	dbFormatEncryptedMC
)

func detectDBFormat(dbPath string) (dbFileFormat, int64, error) {
	fi, err := os.Stat(dbPath)
	if err != nil {
		if os.IsNotExist(err) {
			return dbFormatMissingOrEmpty, 0, nil
		}
		return dbFormatMissingOrEmpty, 0, err
	}
	if fi.IsDir() {
		return dbFormatMissingOrEmpty, 0, fmt.Errorf("database path %s is a directory", dbPath)
	}
	if fi.Size() == 0 {
		return dbFormatMissingOrEmpty, 0, nil
	}
	f, err := os.Open(dbPath)
	if err != nil {
		return dbFormatMissingOrEmpty, fi.Size(), err
	}
	defer f.Close()

	var hdr [16]byte
	n, err := io.ReadFull(f, hdr[:])
	if err != nil && !errors.Is(err, io.ErrUnexpectedEOF) {
		return dbFormatMissingOrEmpty, fi.Size(), err
	}
	if n == len(sqlitePlaintextHeader) && bytes.Equal(hdr[:], sqlitePlaintextHeader) {
		return dbFormatLegacyPlaintext, fi.Size(), nil
	}
	return dbFormatEncryptedMC, fi.Size(), nil
}

func resolveRawDBKey(dbPath string, provided []byte) []byte {
	if len(provided) > 0 {
		return provided
	}
	if dek, ok := GetProfileDEK(dbPath); ok && len(dek) > 0 {
		return dek
	}
	if IsProfileLocked(dbPath) {
		// Locked profile must never fall back to globalDBKey or db.key.
		return nil
	}
	if profKeyPath := ProfileDBKeyPath(dbPath); profKeyPath != "" {
		if k, err := loadRawKeyFromFile(profKeyPath); err == nil && len(k) >= 16 {
			return k
		}
	}
	if keyHex := GetGlobalDatabaseKey(); keyHex != "" {
		if k, err := hex.DecodeString(strings.TrimSpace(keyHex)); err == nil && len(k) >= 16 {
			return k
		}
	}
	dbDir := filepath.Dir(dbPath)
	for _, candidate := range []string{
		filepath.Join(dbDir, "db.key"),
		filepath.Join(filepath.Dir(dbDir), "db.key"),
		filepath.Join(getBaseDataDir(), "db.key"),
	} {
		if candidate == "db.key" || candidate == string(filepath.Separator)+"db.key" {
			continue
		}
		if k, err := loadRawKeyFromFile(candidate); err == nil && len(k) >= 16 {
			return k
		}
	}
	return nil
}

func deriveSQLite3MCKeyHex(rawKey []byte) string {
	if len(rawKey) == 0 {
		return ""
	}
	if len(rawKey) >= 32 {
		h := sha256.New()
		h.Write([]byte("nostr-golded-sqlite3mc-v1:"))
		h.Write(rawKey)
		return hex.EncodeToString(h.Sum(nil))
	}
	derived := argon2.IDKey(rawKey, []byte("nostr-golded-mc1"), ArgonTime, ArgonMemory, ArgonThreads, ArgonKeyLen)
	return hex.EncodeToString(derived)
}

// openSQLiteConn is the unified opener for all SQLite connections (main, peer, network, and backup DBs).
// It inspects the file header, uses ChaCha20-Poly1305 for encrypted sqlite3mc files, and reads
// legacy plaintext files without a cipher key when readOnly is true.
func openSQLiteConn(dbPath string, rawKey []byte, dsnQuery string, readOnly bool) (*sql.DB, []byte, error) {
	format, _, err := detectDBFormat(dbPath)
	if err != nil {
		return nil, nil, err
	}

	resolvedKey := resolveRawDBKey(dbPath, rawKey)
	if !readOnly {
		_ = RecoverFromRekeyBackupIfNeeded(dbPath, resolvedKey)
	}
	cipher := "chacha20"
	keyHex := ""

	switch format {
	case dbFormatLegacyPlaintext:
		// Legacy plaintext file (e.g. read-only inspection or backup recovery): open without cipher.
		cipher = ""
		keyHex = ""
	case dbFormatMissingOrEmpty:
		if readOnly {
			return nil, nil, fmt.Errorf("database %s does not exist", dbPath)
		}
		if len(resolvedKey) == 0 {
			gen := make([]byte, 32)
			if _, rErr := rand.Read(gen); rErr != nil {
				return nil, nil, rErr
			}
			resolvedKey = gen
			SetProfileDEK(dbPath, resolvedKey)
			persistProfileKeyFileIfAllowed(dbPath, resolvedKey)
		}
		keyHex = deriveSQLite3MCKeyHex(resolvedKey)
	case dbFormatEncryptedMC:
		if len(resolvedKey) == 0 {
			return nil, nil, fmt.Errorf("%w: no database key available for %s", ErrDatabaseKeyMismatch, filepath.Base(dbPath))
		}
		keyHex = deriveSQLite3MCKeyHex(resolvedKey)
	}

	dsn := dbPath
	if dsnQuery != "" {
		dsn = dbPath + "?" + dsnQuery
	}
	if readOnly {
		if strings.Contains(dsn, "?") {
			dsn += "&mode=ro"
		} else {
			dsn += "?mode=ro"
		}
	}

	conn, err := sqlite3mc.NewConnector(dsn, cipher, keyHex, nil)
	if err != nil {
		return nil, nil, err
	}
	db := sql.OpenDB(conn)
	if err := db.Ping(); err != nil {
		_ = db.Close()
		if errors.Is(err, sqlite3mc.ErrWrongKeyOrNotADB) && format == dbFormatEncryptedMC && !IsProfileLocked(dbPath) {
			// Try candidate keys: per-profile key, per-network db.key, parent db.key, and base data dir db.key.
			dbDir := filepath.Dir(dbPath)
			candidates := []string{
				ProfileDBKeyPath(dbPath),
				filepath.Join(dbDir, "db.key"),
				filepath.Join(filepath.Dir(dbDir), "db.key"),
			}
			if base := getBaseDataDir(); base != "" {
				candidates = append(candidates, filepath.Join(base, "db.key"))
			}
			for _, candPath := range candidates {
				if candPath == "" || candPath == "db.key" || candPath == string(filepath.Separator)+"db.key" {
					continue
				}
				candKey, kErr := loadRawKeyFromFile(candPath)
				if kErr != nil || len(candKey) < 16 {
					continue
				}
				candConn, cErr := sqlite3mc.NewConnector(dsn, cipher, deriveSQLite3MCKeyHex(candKey), nil)
				if cErr != nil {
					continue
				}
				candDB := sql.OpenDB(candConn)
				if pErr := candDB.Ping(); pErr == nil {
					// If caller explicitly passed a new rawKey (e.g. biometric/master key), safely rekey with backup & post-rekey verification!
					if !readOnly && len(rawKey) > 0 && !bytes.Equal(candKey, rawKey) {
						_ = candDB.Close()
						if rErr := safeRekeyProfileDBCore(dbPath, candKey, rawKey); rErr == nil {
							newHex := deriveSQLite3MCKeyHex(rawKey)
							reConn, reErr := sqlite3mc.NewConnector(dsn, cipher, newHex, nil)
							if reErr == nil {
								reDB := sql.OpenDB(reConn)
								if reDB.Ping() == nil {
									return reDB, rawKey, nil
								}
								_ = reDB.Close()
							}
						}
						continue
					}
					return candDB, candKey, nil
				}
				_ = candDB.Close()
			}
			return nil, nil, fmt.Errorf("%w: %v", ErrDatabaseKeyMismatch, err)
		}
		return nil, nil, err
	}
	return db, resolvedKey, nil
}

// migrateLegacyDBToSQLite3MC atomically migrates a legacy plaintext SQLite database
// (with optional enc:v1: field encryption) to a full-page ChaCha20-Poly1305 sqlite3mc database.
func migrateLegacyDBToSQLite3MC(dbPath string, rawKey []byte) ([]byte, error) {
	return migrateLegacyWithSizeCheck(dbPath, rawKey, -1)
}

func migrateLegacyWithSizeCheck(dbPath string, rawKey []byte, overrideSrcSize int64) ([]byte, error) {
	format, srcSize, err := detectDBFormat(dbPath)
	if err != nil {
		return nil, err
	}
	if format != dbFormatLegacyPlaintext {
		return resolveRawDBKey(dbPath, rawKey), nil
	}
	if overrideSrcSize > 0 {
		srcSize = overrideSrcSize
	}

	dbDir := filepath.Dir(dbPath)
	freeBytes, fsErr := availableDiskBytes(dbDir)
	if fsErr == nil {
		required := uint64((srcSize*5 + 1) / 2) // 2.5x source size
		if freeBytes < required {
			return nil, fmt.Errorf("%w: need %d bytes, available %d bytes", ErrInsufficientDiskSpace, required, freeBytes)
		}
	}

	// Open legacy DB unencrypted to checkpoint WAL and read schema + rows.
	legacyConn, err := sqlite3mc.NewConnector(dbPath+"?_pragma=busy_timeout(5000)", "", "", nil)
	if err != nil {
		return nil, err
	}
	legacyDB := sql.OpenDB(legacyConn)
	legacyDB.SetMaxOpenConns(1)
	if err := legacyDB.Ping(); err != nil {
		_ = legacyDB.Close()
		return nil, fmt.Errorf("failed to open legacy database %s: %w", filepath.Base(dbPath), err)
	}
	_, _ = legacyDB.Exec(`PRAGMA wal_checkpoint(TRUNCATE);`)

	// Resolve and verify legacy enc:v1: key if __db_crypto_meta__ is present.
	oldRawKey := resolveRawDBKey(dbPath, rawKey)
	var oldDerivedKey []byte
	var hasMetaTable int
	if err := legacyDB.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='__db_crypto_meta__'`).Scan(&hasMetaTable); err == nil && hasMetaTable > 0 {
		var saltHex, verifierHex string
		_ = legacyDB.QueryRow(`SELECT value FROM __db_crypto_meta__ WHERE key = 'salt'`).Scan(&saltHex)
		_ = legacyDB.QueryRow(`SELECT value FROM __db_crypto_meta__ WHERE key = 'verifier'`).Scan(&verifierHex)
		if saltBytes, sErr := hex.DecodeString(saltHex); sErr == nil && len(saltBytes) == SaltLen && verifierHex != "" {
			verified := false
			if len(oldRawKey) > 0 {
				dk := DeriveDBKey(oldRawKey, saltBytes)
				if plain, dErr := DecryptField(dk, verifierHex); dErr == nil && plain == VerifierPlaintext {
					oldDerivedKey = dk
					verified = true
				}
			}
			if !verified {
				if cand := findCandidateKeyForVerifier(dbDir, saltBytes, verifierHex); len(cand) > 0 {
					oldRawKey = cand
					oldDerivedKey = DeriveDBKey(cand, saltBytes)
					verified = true
				}
			}
			if !verified {
				_ = legacyDB.Close()
				return nil, fmt.Errorf("%w: legacy enc:v1 verifier mismatch", ErrDatabaseKeyMismatch)
			}
		}
	}

	targetRawKey := rawKey
	if len(targetRawKey) == 0 {
		targetRawKey = oldRawKey
	}
	if len(targetRawKey) == 0 {
		gen := make([]byte, 32)
		if _, rErr := rand.Read(gen); rErr != nil {
			_ = legacyDB.Close()
			return nil, rErr
		}
		targetRawKey = gen
	}
	SetGlobalDatabaseKey(hex.EncodeToString(targetRawKey))
	persistKeyFileIfAllowed(dbDir, targetRawKey)

	tmpPath := dbPath + ".sqlcipher.tmp"
	_ = os.Remove(tmpPath)
	_ = os.Remove(tmpPath + "-wal")
	_ = os.Remove(tmpPath + "-shm")

	tmpConn, err := sqlite3mc.NewConnector(
		tmpPath+"?_pragma=busy_timeout(5000)&_pragma=synchronous(NORMAL)",
		"chacha20",
		deriveSQLite3MCKeyHex(targetRawKey),
		nil,
	)
	if err != nil {
		_ = legacyDB.Close()
		return nil, err
	}
	tmpDB := sql.OpenDB(tmpConn)
	tmpDB.SetMaxOpenConns(1)
	if err := tmpDB.Ping(); err != nil {
		_ = legacyDB.Close()
		_ = tmpDB.Close()
		_ = os.Remove(tmpPath)
		return nil, err
	}

	cleanupTmp := func() {
		_ = tmpDB.Close()
		_ = os.Remove(tmpPath)
		_ = os.Remove(tmpPath + "-wal")
		_ = os.Remove(tmpPath + "-shm")
	}

	if err := copyLegacyToEncryptedDB(legacyDB, tmpDB, oldDerivedKey, targetRawKey); err != nil {
		_ = legacyDB.Close()
		cleanupTmp()
		return nil, fmt.Errorf("legacy migration copy failed: %w", err)
	}

	// Verify integrity_check and core table row counts.
	var integrity string
	if err := tmpDB.QueryRow(`PRAGMA integrity_check;`).Scan(&integrity); err != nil || strings.ToLower(integrity) != "ok" {
		_ = legacyDB.Close()
		cleanupTmp()
		return nil, fmt.Errorf("migrated database integrity_check failed (%q): %v", integrity, err)
	}
	for _, tbl := range []string{"messages", "contacts", "secret_groups", "ratchet_states"} {
		if err := verifyTableCountParity(legacyDB, tmpDB, tbl); err != nil {
			_ = legacyDB.Close()
			cleanupTmp()
			return nil, err
		}
	}

	_ = legacyDB.Close()
	_ = tmpDB.Close()
	_ = os.Remove(tmpPath + "-wal")
	_ = os.Remove(tmpPath + "-shm")

	bakPath := dbPath + ".legacy.bak"
	_ = os.Remove(bakPath)
	_ = os.Remove(dbPath + "-wal")
	_ = os.Remove(dbPath + "-shm")

	if err := os.Rename(dbPath, bakPath); err != nil {
		_ = os.Remove(tmpPath)
		return nil, fmt.Errorf("failed to backup legacy db before swap: %w", err)
	}
	if err := os.Rename(tmpPath, dbPath); err != nil {
		// Attempt immediate rollback
		_ = os.Rename(bakPath, dbPath)
		_ = os.Remove(tmpPath)
		return nil, fmt.Errorf("failed to swap migrated db into place: %w", err)
	}

	return targetRawKey, nil
}

func copyLegacyToEncryptedDB(src, dst *sql.DB, oldDerivedKey, targetRawKey []byte) error {
	var userVersion int64
	_ = src.QueryRow(`PRAGMA user_version;`).Scan(&userVersion)

	type schemaObj struct {
		objType string
		name    string
		sqlStmt string
	}
	rows, err := src.Query(`SELECT type, name, sql FROM sqlite_master WHERE sql IS NOT NULL AND name NOT LIKE 'sqlite_%' ORDER BY CASE type WHEN 'table' THEN 1 WHEN 'index' THEN 2 WHEN 'trigger' THEN 3 ELSE 4 END`)
	if err != nil {
		return err
	}
	var objs []schemaObj
	for rows.Next() {
		var o schemaObj
		if err := rows.Scan(&o.objType, &o.name, &o.sqlStmt); err == nil {
			objs = append(objs, o)
		}
	}
	_ = rows.Close()

	// Disable foreign_keys during bulk copy so table order doesn't block inserts.
	_, _ = dst.Exec(`PRAGMA foreign_keys = OFF;`)

	var tableNames []string
	for _, o := range objs {
		if _, err := dst.Exec(o.sqlStmt); err != nil {
			return fmt.Errorf("create %s %s: %w", o.objType, o.name, err)
		}
		if o.objType == "table" {
			tableNames = append(tableNames, o.name)
		}
	}

	for _, tbl := range tableNames {
		if tbl == "__db_crypto_meta__" {
			continue
		}
		if err := copyTableRowsStrippingEnc(src, dst, tbl, oldDerivedKey); err != nil {
			return fmt.Errorf("copy table %s: %w", tbl, err)
		}
	}

	// Copy sqlite_sequence if it exists in both.
	var hasSeq int
	if err := src.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='sqlite_sequence'`).Scan(&hasSeq); err == nil && hasSeq > 0 {
		_ = copyTableRowsStrippingEnc(src, dst, "sqlite_sequence", nil)
	}

	// Write fresh __db_crypto_meta__ if table exists so DBCrypto verifier matches targetRawKey.
	for _, tbl := range tableNames {
		if tbl == "__db_crypto_meta__" && len(targetRawKey) > 0 {
			newSalt := make([]byte, SaltLen)
			_, _ = rand.Read(newSalt)
			newDerived := DeriveDBKey(targetRawKey, newSalt)
			verifierEnc, err := EncryptField(newDerived, VerifierPlaintext)
			if err != nil {
				return err
			}
			_, err = dst.Exec(`INSERT OR REPLACE INTO __db_crypto_meta__ (key, value) VALUES ('salt', ?), ('verifier', ?)`,
				hex.EncodeToString(newSalt), verifierEnc)
			if err != nil {
				return err
			}
			break
		}
	}

	if userVersion > 0 {
		if _, err := dst.Exec(fmt.Sprintf(`PRAGMA user_version = %d;`, userVersion)); err != nil {
			return err
		}
	}
	_, _ = dst.Exec(`PRAGMA foreign_keys = ON;`)
	return nil
}

func copyTableRowsStrippingEnc(src, dst *sql.DB, tableName string, oldDerivedKey []byte) error {
	quotedTbl := `"` + strings.ReplaceAll(tableName, `"`, `""`) + `"`
	rows, err := src.Query(`SELECT * FROM ` + quotedTbl)
	if err != nil {
		return err
	}
	defer rows.Close()

	cols, err := rows.Columns()
	if err != nil || len(cols) == 0 {
		return err
	}

	quotedCols := make([]string, len(cols))
	placeholders := make([]string, len(cols))
	for i, c := range cols {
		quotedCols[i] = `"` + strings.ReplaceAll(c, `"`, `""`) + `"`
		placeholders[i] = "?"
	}
	insertSQL := fmt.Sprintf(`INSERT INTO %s (%s) VALUES (%s)`,
		quotedTbl, strings.Join(quotedCols, ","), strings.Join(placeholders, ","))

	tx, err := dst.Begin()
	if err != nil {
		return err
	}
	stmt, err := tx.Prepare(insertSQL)
	if err != nil {
		_ = tx.Rollback()
		return err
	}

	vals := make([]interface{}, len(cols))
	ptrs := make([]interface{}, len(cols))
	for i := range vals {
		ptrs[i] = &vals[i]
	}

	for rows.Next() {
		if err := rows.Scan(ptrs...); err != nil {
			_ = stmt.Close()
			_ = tx.Rollback()
			return err
		}
		if len(oldDerivedKey) > 0 {
			for i, v := range vals {
				if s, ok := v.(string); ok && strings.HasPrefix(s, CryptoPrefix) {
					if plain, dErr := DecryptField(oldDerivedKey, s); dErr == nil {
						vals[i] = plain
					}
				}
			}
		}
		if _, err := stmt.Exec(vals...); err != nil {
			_ = stmt.Close()
			_ = tx.Rollback()
			return err
		}
	}
	if err := rows.Err(); err != nil {
		_ = stmt.Close()
		_ = tx.Rollback()
		return err
	}
	_ = stmt.Close()
	return tx.Commit()
}

func verifyTableCountParity(src, dst *sql.DB, tableName string) error {
	var exists int
	if err := src.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name=?`, tableName).Scan(&exists); err != nil || exists == 0 {
		return nil
	}
	quoted := `"` + strings.ReplaceAll(tableName, `"`, `""`) + `"`
	var srcCount, dstCount int64
	if err := src.QueryRow(`SELECT COUNT(*) FROM ` + quoted).Scan(&srcCount); err != nil {
		return fmt.Errorf("count source %s: %w", tableName, err)
	}
	if err := dst.QueryRow(`SELECT COUNT(*) FROM ` + quoted).Scan(&dstCount); err != nil {
		return fmt.Errorf("count dest %s: %w", tableName, err)
	}
	if srcCount != dstCount {
		return fmt.Errorf("migration row count mismatch on %s: source=%d dest=%d", tableName, srcCount, dstCount)
	}
	return nil
}

// CleanupLegacyBackup securely zeroizes and removes <dbPath>.legacy.bak after a successful startup.
func CleanupLegacyBackup(dbPath string) {
	bakPath := dbPath + ".legacy.bak"
	fi, err := os.Stat(bakPath)
	if err != nil || fi.IsDir() {
		return
	}
	if fi.Size() > 0 && fi.Size() < 64*1024*1024 {
		if f, err := os.OpenFile(bakPath, os.O_WRONLY, 0600); err == nil {
			zeros := make([]byte, 64*1024)
			rem := fi.Size()
			for rem > 0 {
				chunk := int64(len(zeros))
				if rem < chunk {
					chunk = rem
				}
				_, _ = f.Write(zeros[:chunk])
				rem -= chunk
			}
			_ = f.Sync()
			_ = f.Close()
		}
	}
	_ = os.Remove(bakPath)
}

// RawDB returns the underlying *sql.DB handle.
func (s *SQLiteDB) RawDB() *sql.DB {
	if s == nil {
		return nil
	}
	return s.db
}
