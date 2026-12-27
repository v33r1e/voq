package storage

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/argon2"
	"nostr_bbs/pkg/security"
)

const (
	// CryptoPrefix identifies an AES-256-GCM encrypted database field.
	CryptoPrefix = "enc:v1:"

	// VerifierPlaintext is the canary string used to verify correct database key unlock.
	VerifierPlaintext = "NOSTR_GOLDED_DB_ENCRYPTED_V1"

	// Argon2id KDF parameters
	ArgonTime    = 1
	ArgonMemory  = 64 * 1024 // 64 MB memory cost
	ArgonThreads = 4
	ArgonKeyLen  = 32 // 256-bit AES key
	SaltLen      = 16 // 128-bit salt
)

var (
	ErrInvalidDatabaseKey   = errors.New("invalid database encryption key: verification failed")
	ErrDatabaseKeyMismatch  = errors.New("database encryption key mismatch: database is locked with an unknown key")
	globalDBKeyMu    sync.RWMutex
	globalDBKeySplit *security.SplitSecret

	// AutoRecoverOnKeyMismatch allows tests or headless environments to auto-recreate unreadable data.
	// In interactive user environments (GUI, TUI, Mobile), this remains false so users get an explicit choice.
	AutoRecoverOnKeyMismatch bool

	dbResetNoticeMu sync.Mutex
	dbResetNotice   string

	// DisableDBKeyDiskPersistence disables writing plaintext db.key files to disk (for Android KeyStore environments).
	DisableDBKeyDiskPersistence bool
)

// persistKeyFileIfAllowed writes db.key with 0600 permissions only if disk persistence is allowed (e.g. desktop).
func persistKeyFileIfAllowed(dir string, rawKey []byte) {
	if DisableDBKeyDiskPersistence || dir == "" || len(rawKey) < 16 {
		return
	}
	keyFile := filepath.Join(dir, "db.key")
	_ = os.WriteFile(keyFile, []byte(hex.EncodeToString(rawKey)), 0600)
}

// PurgePlaintextKeyFiles securely zeroizes and removes any plaintext db.key files from the specified directories.
func PurgePlaintextKeyFiles(rootDirs ...string) {
	for _, root := range rootDirs {
		if root == "" || root == "." {
			continue
		}
		matches, _ := filepath.Glob(filepath.Join(root, "db.key"))
		subMatches, _ := filepath.Glob(filepath.Join(root, "networks", "*", "db.key"))
		profMatches, _ := filepath.Glob(filepath.Join(root, "networks", "*", "db_*.key"))
		all := append(append(matches, subMatches...), profMatches...)
		for _, f := range all {
			if fi, err := os.Stat(f); err == nil && !fi.IsDir() {
				if fi.Size() > 0 && fi.Size() < 1024*1024 {
					_ = os.WriteFile(f, make([]byte, fi.Size()), 0600)
				}
				_ = os.Remove(f)
			}
		}
	}
}

// RecordDatabaseResetNotice records an alert message when an unreadable/corrupted database had to be reset.
func RecordDatabaseResetNotice(notice string) {
	dbResetNoticeMu.Lock()
	defer dbResetNoticeMu.Unlock()
	notice = strings.TrimSpace(notice)
	if notice == "" {
		return
	}
	if dbResetNotice != "" {
		if !strings.Contains(dbResetNotice, notice) {
			dbResetNotice += "\n" + notice
		}
	} else {
		dbResetNotice = notice
	}
}

// GetAndClearDatabaseResetNotice returns any pending database reset notices and clears them.
func GetAndClearDatabaseResetNotice() string {
	dbResetNoticeMu.Lock()
	defer dbResetNoticeMu.Unlock()
	n := dbResetNotice
	dbResetNotice = ""
	return n
}

var (
	securityUpgradeNoticeMu sync.Mutex
	securityUpgradeProfiles []string
	securityUpgradeNotices  []string
)

// RecordSecurityUpgradeProfile records that a profile's legacy unencrypted files were migrated to encrypted DB storage.
func RecordSecurityUpgradeProfile(profileName string) {
	securityUpgradeNoticeMu.Lock()
	defer securityUpgradeNoticeMu.Unlock()
	profileName = strings.TrimSpace(profileName)
	if profileName == "" {
		return
	}
	for _, existing := range securityUpgradeProfiles {
		if existing == profileName {
			return
		}
	}
	securityUpgradeProfiles = append(securityUpgradeProfiles, profileName)
}

// RecordSecurityUpgradeNotice records a message informing that legacy unencrypted secrets were migrated.
func RecordSecurityUpgradeNotice(notice string) {
	notice = strings.TrimSpace(notice)
	if notice == "" {
		return
	}
	// If it matches the standard per-profile migration notice, extract the profile name for aggregation.
	const marker = "for profile '"
	if idx := strings.Index(notice, marker); idx >= 0 {
		rest := notice[idx+len(marker):]
		if endIdx := strings.Index(rest, "'"); endIdx > 0 {
			RecordSecurityUpgradeProfile(rest[:endIdx])
			return
		}
	}
	securityUpgradeNoticeMu.Lock()
	defer securityUpgradeNoticeMu.Unlock()
	for _, existing := range securityUpgradeNotices {
		if existing == notice {
			return
		}
	}
	securityUpgradeNotices = append(securityUpgradeNotices, notice)
}

// GetAndClearSecurityUpgradeNotice returns any pending security upgrade notices and clears them.
func GetAndClearSecurityUpgradeNotice() string {
	securityUpgradeNoticeMu.Lock()
	defer securityUpgradeNoticeMu.Unlock()

	var parts []string
	if n := len(securityUpgradeProfiles); n > 0 {
		if n == 1 {
			parts = append(parts, fmt.Sprintf(
				"Security upgrade completed: unencrypted private keys and secret groups for profile '%s' were migrated to encrypted database storage and plaintext files were safely removed.",
				securityUpgradeProfiles[0],
			))
		} else if n <= 4 {
			quoted := make([]string, n)
			for i, p := range securityUpgradeProfiles {
				quoted[i] = fmt.Sprintf("'%s'", p)
			}
			parts = append(parts, fmt.Sprintf(
				"Security upgrade completed: unencrypted private keys and secret groups for %d profiles (%s) were migrated to encrypted database storage and plaintext files were safely removed.",
				n, strings.Join(quoted, ", "),
			))
		} else {
			quoted := make([]string, 3)
			for i := 0; i < 3; i++ {
				quoted[i] = fmt.Sprintf("'%s'", securityUpgradeProfiles[i])
			}
			parts = append(parts, fmt.Sprintf(
				"Security upgrade completed: unencrypted private keys and secret groups for %d profiles (%s, and %d more) were migrated to encrypted database storage and plaintext files were safely removed.",
				n, strings.Join(quoted, ", "), n-3,
			))
		}
	}
	parts = append(parts, securityUpgradeNotices...)

	securityUpgradeProfiles = nil
	securityUpgradeNotices = nil
	return strings.Join(parts, "\n")
}

// SetGlobalDatabaseKey sets the in-memory database master key (e.g. from Android BiometricPrompt or KeyStore).
func SetGlobalDatabaseKey(keyHex string) {
	trimmed := []byte(strings.TrimSpace(keyHex))
	defer security.ZeroBytes(trimmed)

	globalDBKeyMu.Lock()
	defer globalDBKeyMu.Unlock()
	if len(trimmed) == 0 {
		if globalDBKeySplit != nil {
			globalDBKeySplit.Destroy()
			globalDBKeySplit = nil
		}
	} else if globalDBKeySplit == nil {
		if ss, err := security.NewSplitSecret(trimmed); err == nil {
			globalDBKeySplit = ss
		}
	} else {
		_ = globalDBKeySplit.Set(trimmed)
	}
	InvalidateSavedNetworksCache()
}

// GetGlobalDatabaseKey gets the current in-memory database master key.
func GetGlobalDatabaseKey() string {
	globalDBKeyMu.RLock()
	ss := globalDBKeySplit
	globalDBKeyMu.RUnlock()
	if ss == nil {
		return ""
	}
	var out string
	_ = ss.WithUnmasked(func(plain []byte) error {
		out = string(plain)
		return nil
	})
	return out
}

// WithGlobalDatabaseKey invokes fn with the unmasked global database key without
// retaining a persistent plaintext string in the Go heap.
func WithGlobalDatabaseKey(fn func([]byte) error) error {
	globalDBKeyMu.RLock()
	ss := globalDBKeySplit
	globalDBKeyMu.RUnlock()
	if ss == nil {
		return fn(nil)
	}
	return ss.WithUnmasked(fn)
}

// DBCrypto manages field-level AES-256-GCM encryption with Argon2id KDF.
type DBCrypto struct {
	DerivedKey []byte
	Salt       []byte
	mu         sync.RWMutex
}

var (
	derivedKeyCache sync.Map // map[string][]byte: "hex(rawKey):hex(salt)" -> derivedKey
)

// DeriveDBKey derives a 256-bit encryption key using Argon2id with caching.
func DeriveDBKey(rawKey []byte, salt []byte) []byte {
	if len(rawKey) == 0 || len(salt) == 0 {
		return argon2.IDKey(rawKey, salt, ArgonTime, ArgonMemory, ArgonThreads, ArgonKeyLen)
	}
	cacheKey := hex.EncodeToString(rawKey) + ":" + hex.EncodeToString(salt)
	if val, ok := derivedKeyCache.Load(cacheKey); ok {
		return val.([]byte)
	}
	derived := argon2.IDKey(rawKey, salt, ArgonTime, ArgonMemory, ArgonThreads, ArgonKeyLen)
	derivedKeyCache.Store(cacheKey, derived)
	return derived
}

// EncryptField encrypts a plaintext string with AES-256-GCM and returns "enc:v1:<hex(nonce+ct+tag)>".
func EncryptField(key []byte, plaintext string) (string, error) {
	if plaintext == "" {
		return "", nil
	}
	if strings.HasPrefix(plaintext, CryptoPrefix) {
		return plaintext, nil // already encrypted
	}

	block, err := aes.NewCipher(key)
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}

	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}

	ciphertext := gcm.Seal(nonce, nonce, []byte(plaintext), nil)
	return CryptoPrefix + hex.EncodeToString(ciphertext), nil
}

// DecryptField decrypts a field string if it has the "enc:v1:" prefix. Plaintext strings are returned unmodified.
func DecryptField(key []byte, val string) (string, error) {
	if val == "" {
		return "", nil
	}
	if !strings.HasPrefix(val, CryptoPrefix) {
		return val, nil // unencrypted field
	}

	payloadHex := strings.TrimPrefix(val, CryptoPrefix)
	payload, err := hex.DecodeString(payloadHex)
	if err != nil {
		return "", fmt.Errorf("invalid encrypted hex payload: %w", err)
	}

	block, err := aes.NewCipher(key)
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}

	nonceSize := gcm.NonceSize()
	if len(payload) < nonceSize {
		return "", errors.New("ciphertext too short")
	}

	nonce, ciphertext := payload[:nonceSize], payload[nonceSize:]
	plaintext, err := gcm.Open(nil, nonce, ciphertext, nil)
	if err != nil {
		return "", fmt.Errorf("field decryption failed: %w", err)
	}

	return string(plaintext), nil
}

// IsFieldEncrypted returns true if the value has the encrypted prefix.
func IsFieldEncrypted(val string) bool {
	return strings.HasPrefix(val, CryptoPrefix)
}

// EnsureDatabaseEncrypted verifies the encryption key or encrypts an existing unencrypted database.
func EnsureDatabaseEncrypted(db *sql.DB, dbDir string, rawKey []byte) (*DBCrypto, error) {
	return EnsureDatabaseEncryptedWithDBPath(db, filepath.Join(dbDir, "database.db"), rawKey)
}

// EnsureDatabaseEncryptedWithDBPath verifies the encryption key, and if invalid, purges un-decryptable data and re-encrypts.
func EnsureDatabaseEncryptedWithDBPath(db *sql.DB, dbPath string, rawKey []byte) (*DBCrypto, error) {
	dbDir := filepath.Dir(dbPath)
	if len(rawKey) == 0 {
		// If no key passed, check global key or load local key file in dbDir or parent/base
		keyHex := GetGlobalDatabaseKey()
		if keyHex != "" {
			k, err := hex.DecodeString(keyHex)
			if err == nil && len(k) >= 16 {
				rawKey = k
			}
		}
		if len(rawKey) == 0 {
			keyFile := filepath.Join(dbDir, "db.key")
			existingKeyHex, err := os.ReadFile(keyFile)
			if err == nil && len(existingKeyHex) > 0 {
				k, err := hex.DecodeString(strings.TrimSpace(string(existingKeyHex)))
				if err == nil && len(k) >= 16 {
					rawKey = k
				}
			}
		}
		if len(rawKey) == 0 {
			parent := filepath.Dir(dbDir)
			if parent != "" && parent != dbDir {
				if k, err := loadRawKeyFromFile(filepath.Join(parent, "db.key")); err == nil && len(k) >= 16 {
					rawKey = k
				}
			}
		}
		if len(rawKey) == 0 {
			if base := getBaseDataDir(); base != "" {
				if k, err := loadRawKeyFromFile(filepath.Join(base, "db.key")); err == nil && len(k) >= 16 {
					rawKey = k
				}
			}
		}
	}

	// 1. Check if crypto metadata table exists at all
	var metaTableExists int
	err := db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='__db_crypto_meta__'`).Scan(&metaTableExists)
	if err != nil {
		return nil, fmt.Errorf("DATABASE CORRUPTED: error reading SQLite structure: %w", err)
	}

	if metaTableExists > 0 {
		// Existing database with crypto metadata: read salt and verifier
		var saltHex, verifierHex string
		_ = db.QueryRow(`SELECT value FROM __db_crypto_meta__ WHERE key = 'salt'`).Scan(&saltHex)
		_ = db.QueryRow(`SELECT value FROM __db_crypto_meta__ WHERE key = 'verifier'`).Scan(&verifierHex)

		salt, saltErr := hex.DecodeString(saltHex)
		validSalt := saltErr == nil && len(salt) == SaltLen

		if validSalt && len(rawKey) > 0 {
			derivedKey := DeriveDBKey(rawKey, salt)
			decryptedVerifier, err := DecryptField(derivedKey, verifierHex)
			if err == nil && decryptedVerifier == VerifierPlaintext {
				SetGlobalDatabaseKey(hex.EncodeToString(rawKey))
				persistKeyFileIfAllowed(dbDir, rawKey)
				dbc := &DBCrypto{
					DerivedKey: derivedKey,
					Salt:       salt,
				}
				RecoverFromEmergencyBackups(db, dbPath, dbc)
				return dbc, nil
			}
		}

		// Master key did not match. Check if this is an existing database encrypted with an older/alternative key
		if validSalt {
			oldRawKey := findCandidateKeyForVerifier(dbDir, salt, verifierHex)
			if len(oldRawKey) > 0 {
				oldDerivedKey := DeriveDBKey(oldRawKey, salt)
				// If we have an active master key, automatically migrate/rekey this database to our master key!
				if len(rawKey) > 0 && hex.EncodeToString(rawKey) != hex.EncodeToString(oldRawKey) {
					newSalt := make([]byte, SaltLen)
					if _, err := rand.Read(newSalt); err != nil {
						return nil, err
					}
					newDerivedKey := DeriveDBKey(rawKey, newSalt)
					if err := rekeyDatabase(db, oldDerivedKey, newDerivedKey, newSalt); err != nil {
						return nil, fmt.Errorf("error re-encrypting database: %w", err)
					}
					persistKeyFileIfAllowed(dbDir, rawKey)
					dbc := &DBCrypto{
						DerivedKey: newDerivedKey,
						Salt:       newSalt,
					}
					RecoverFromEmergencyBackups(db, dbPath, dbc)
					return dbc, nil
				}

				// If caller didn't provide rawKey, use oldRawKey and promote it to global master key
				SetGlobalDatabaseKey(hex.EncodeToString(oldRawKey))
				persistKeyFileIfAllowed(dbDir, oldRawKey)
				dbc := &DBCrypto{
					DerivedKey: oldDerivedKey,
					Salt:       salt,
				}
				RecoverFromEmergencyBackups(db, dbPath, dbc)
				return dbc, nil
			}
		}

		// Master key and candidate keys failed to decrypt verifier canary (or metadata corrupted).
		if !AutoRecoverOnKeyMismatch {
			return nil, fmt.Errorf("%w: failed to unlock '%s' with available keys", ErrDatabaseKeyMismatch, filepath.Base(dbPath))
		}

		// Step-by-step automatic recovery as required:
		// 1) Delete only un-decryptable ciphertext fields; NEVER delete plaintext or protocol-level E2E messages!
		// 2) Keep unencrypted settings, profile configs, peers and contacts.
		// 3) Ensure a working master key (or generate a fresh one if none exists).
		// 4) Re-encrypt the clean database with the master key.
		// 5) Record notice for the UI.
		dbBaseName := filepath.Base(dbPath)
		if dbBaseName == "." || dbBaseName == "" || dbBaseName == "database.db" {
			dbBaseName = filepath.Base(dbDir)
		}

		// Always preserve a backup of the original database before any emergency cleanup!
		backupPath := fmt.Sprintf("%s.emergency_bak_%d", dbPath, time.Now().Unix())
		if rawBytes, rErr := os.ReadFile(dbPath); rErr == nil && len(rawBytes) > 0 {
			_ = os.WriteFile(backupPath, rawBytes, 0600)
		}

		// NEVER delete messages by is_e2e = 1! Protocol-level E2E messages (NIP-04/NIP-59) or plaintext messages must be kept intact.
		_, _ = db.Exec("DELETE FROM messages WHERE (body LIKE ? OR raw_event_json LIKE ? OR subject LIKE ?)", CryptoPrefix+"%", CryptoPrefix+"%", CryptoPrefix+"%")
		_, _ = db.Exec("DELETE FROM ratchet_sessions")
		_, _ = db.Exec("DELETE FROM file_transfers WHERE (meta_json LIKE ? OR local_path LIKE ?)", CryptoPrefix+"%", CryptoPrefix+"%")
		_, _ = db.Exec("DELETE FROM profile_config WHERE (priv_hex LIKE ? OR saved_networks_json LIKE ?)", CryptoPrefix+"%", CryptoPrefix+"%")
		_, _ = db.Exec("DELETE FROM __db_crypto_meta__")

		// Ensure valid master key
		if len(rawKey) < 16 {
			keyHex := GetGlobalDatabaseKey()
			if keyHex != "" {
				if k, err := hex.DecodeString(keyHex); err == nil && len(k) >= 16 {
					rawKey = k
				}
			}
		}
		if len(rawKey) < 16 {
			rawKey = make([]byte, 32)
			if _, err := rand.Read(rawKey); err != nil {
				return nil, fmt.Errorf("error generating database key: %w", err)
			}
		}

		SetGlobalDatabaseKey(hex.EncodeToString(rawKey))
		persistKeyFileIfAllowed(dbDir, rawKey)
		if base := getBaseDataDir(); base != "" {
			persistKeyFileIfAllowed(base, rawKey)
		}

		// Create fresh salt and re-initialize encryption
		newSalt := make([]byte, SaltLen)
		if _, err := rand.Read(newSalt); err != nil {
			return nil, err
		}
		newDerivedKey := DeriveDBKey(rawKey, newSalt)
		verifierEnc, err := EncryptField(newDerivedKey, VerifierPlaintext)
		if err != nil {
			return nil, fmt.Errorf("error encrypting verifier: %w", err)
		}

		_, _ = db.Exec(`CREATE TABLE IF NOT EXISTS __db_crypto_meta__ (key TEXT PRIMARY KEY, value TEXT NOT NULL)`)
		_, _ = db.Exec(`INSERT OR REPLACE INTO __db_crypto_meta__ (key, value) VALUES ('salt', ?), ('verifier', ?), ('created_at', ?)`,
			hex.EncodeToString(newSalt), verifierEnc, fmt.Sprintf("%d", time.Now().Unix()))

		_ = encryptAllPlaintextRows(db, newDerivedKey)

		RecordDatabaseResetNotice(fmt.Sprintf("⚠️ Database '%s' was encrypted with an incompatible key. Safely recreated with the current key.", dbBaseName))

		dbc := &DBCrypto{
			DerivedKey: newDerivedKey,
			Salt:       newSalt,
		}
		RecoverFromEmergencyBackups(db, dbPath, dbc)
		return dbc, nil
	}

	// 2. New or unencrypted database: initialize encryption! Key stays on disk in db.key
	if len(rawKey) == 0 {
		rawKey = make([]byte, 32)
		if _, err := rand.Read(rawKey); err != nil {
			return nil, fmt.Errorf("error generating random key: %w", err)
		}
	}

	// Save key to disk if allowed
	SetGlobalDatabaseKey(hex.EncodeToString(rawKey))
	persistKeyFileIfAllowed(dbDir, rawKey)
	if base := getBaseDataDir(); base != "" {
		persistKeyFileIfAllowed(base, rawKey)
	}

	salt := make([]byte, SaltLen)
	if _, err := rand.Read(salt); err != nil {
		return nil, err
	}
	derivedKey := DeriveDBKey(rawKey, salt)

	verifierEnc, err := EncryptField(derivedKey, VerifierPlaintext)
	if err != nil {
		return nil, fmt.Errorf("error encrypting verifier: %w", err)
	}

	_, err = db.Exec(`CREATE TABLE IF NOT EXISTS __db_crypto_meta__ (key TEXT PRIMARY KEY, value TEXT NOT NULL)`)
	if err != nil {
		return nil, fmt.Errorf("error creating __db_crypto_meta__ table: %w", err)
	}

	_, err = db.Exec(`INSERT OR REPLACE INTO __db_crypto_meta__ (key, value) VALUES ('salt', ?), ('verifier', ?), ('created_at', ?)`,
		hex.EncodeToString(salt), verifierEnc, fmt.Sprintf("%d", time.Now().Unix()))
	if err != nil {
		return nil, fmt.Errorf("error writing encryption metadata: %w", err)
	}

	// Migrate any existing plaintext rows to encrypted format
	_ = encryptAllPlaintextRows(db, derivedKey)

	dbc := &DBCrypto{
		DerivedKey: derivedKey,
		Salt:       salt,
	}
	RecoverFromEmergencyBackups(db, dbPath, dbc)
	return dbc, nil
}

// DecryptAllDatabaseToPlaintext decrypts all previously encrypted rows in profile_config,
// messages, ratchet_sessions, and file_transfers back to plaintext, and drops __db_crypto_meta__.
func DecryptAllDatabaseToPlaintext(db *sql.DB, dbc *DBCrypto) error {
	if db == nil || dbc == nil || len(dbc.DerivedKey) == 0 {
		return nil
	}

	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	// 1. profile_config (priv_hex, saved_networks_json)
	rows, err := tx.Query(`SELECT profile_name, priv_hex, saved_networks_json FROM profile_config`)
	hasSavedNets := (err == nil)
	if err != nil {
		rows, err = tx.Query(`SELECT profile_name, priv_hex FROM profile_config`)
	}
	if err == nil {
		type pRow struct {
			name string
			priv string
			nets sql.NullString
		}
		var profs []pRow
		for rows.Next() {
			var p pRow
			if hasSavedNets {
				_ = rows.Scan(&p.name, &p.priv, &p.nets)
			} else {
				_ = rows.Scan(&p.name, &p.priv)
			}
			profs = append(profs, p)
		}
		rows.Close()

		for _, p := range profs {
			decPriv, _ := DecryptField(dbc.DerivedKey, p.priv)
			if hasSavedNets {
				decNet := ""
				if p.nets.Valid && p.nets.String != "" {
					decNet, _ = DecryptField(dbc.DerivedKey, p.nets.String)
				}
				_, _ = tx.Exec(`UPDATE profile_config SET priv_hex = ?, saved_networks_json = ? WHERE profile_name = ?`, decPriv, decNet, p.name)
			} else {
				_, _ = tx.Exec(`UPDATE profile_config SET priv_hex = ? WHERE profile_name = ?`, decPriv, p.name)
			}
		}
	}

	// 2. messages (subject, body, raw_event_json)
	msgRows, err := tx.Query(`SELECT profile_name, id, subject, body, raw_event_json FROM messages`)
	hasRaw := (err == nil)
	if err != nil {
		msgRows, err = tx.Query(`SELECT profile_name, id, subject, body FROM messages`)
	}
	if err == nil {
		type mRow struct {
			prof string
			id   string
			subj sql.NullString
			body string
			raw  sql.NullString
		}
		var msgs []mRow
		for msgRows.Next() {
			var m mRow
			if hasRaw {
				_ = msgRows.Scan(&m.prof, &m.id, &m.subj, &m.body, &m.raw)
			} else {
				_ = msgRows.Scan(&m.prof, &m.id, &m.subj, &m.body)
			}
			msgs = append(msgs, m)
		}
		msgRows.Close()

		for _, m := range msgs {
			decBody, _ := DecryptField(dbc.DerivedKey, m.body)
			decSubj := ""
			if m.subj.Valid && m.subj.String != "" {
				decSubj, _ = DecryptField(dbc.DerivedKey, m.subj.String)
			}
			if hasRaw {
				decRaw := ""
				if m.raw.Valid && m.raw.String != "" {
					decRaw, _ = DecryptField(dbc.DerivedKey, m.raw.String)
				}
				_, _ = tx.Exec(`UPDATE messages SET body = ?, subject = ?, raw_event_json = ? WHERE profile_name = ? AND id = ?`, decBody, decSubj, decRaw, m.prof, m.id)
			} else {
				_, _ = tx.Exec(`UPDATE messages SET body = ?, subject = ? WHERE profile_name = ? AND id = ?`, decBody, decSubj, m.prof, m.id)
			}
		}
	}

	// 3. ratchet_sessions (state_json)
	rRows, err := tx.Query(`SELECT profile_name, peer_pk, state_json FROM ratchet_sessions`)
	if err == nil {
		type rRow struct {
			prof  string
			peer  string
			state string
		}
		var rList []rRow
		for rRows.Next() {
			var r rRow
			if err := rRows.Scan(&r.prof, &r.peer, &r.state); err == nil {
				rList = append(rList, r)
			}
		}
		rRows.Close()

		for _, r := range rList {
			decState, _ := DecryptField(dbc.DerivedKey, r.state)
			_, _ = tx.Exec(`UPDATE ratchet_sessions SET state_json = ? WHERE profile_name = ? AND peer_pk = ?`, decState, r.prof, r.peer)
		}
	}

	// 4. file_transfers (key_hex)
	ftRows, err := tx.Query(`SELECT profile_name, session_id, key_hex FROM file_transfers`)
	if err == nil {
		type ftRow struct {
			prof string
			sess string
			kHex string
		}
		var ftList []ftRow
		for ftRows.Next() {
			var ft ftRow
			if err := ftRows.Scan(&ft.prof, &ft.sess, &ft.kHex); err == nil {
				ftList = append(ftList, ft)
			}
		}
		ftRows.Close()

		for _, ft := range ftList {
			decK, _ := DecryptField(dbc.DerivedKey, ft.kHex)
			_, _ = tx.Exec(`UPDATE file_transfers SET key_hex = ? WHERE profile_name = ? AND session_id = ?`, decK, ft.prof, ft.sess)
		}
	}

	// 4b. secret_groups (group_json)
	transformSecretGroupsTx(tx, func(v string) string {
		if dec, err := DecryptField(dbc.DerivedKey, v); err == nil {
			return dec
		}
		return v
	})

	// 5. Drop crypto metadata table so database is completely clean plaintext
	_, _ = tx.Exec(`DROP TABLE IF EXISTS __db_crypto_meta__`)

	return tx.Commit()
}

// encryptAllPlaintextRows encrypts all unencrypted plaintext rows in profile_config,
// messages, ratchet_sessions, and file_transfers.
func encryptAllPlaintextRows(db *sql.DB, derivedKey []byte) error {
	if db == nil || len(derivedKey) == 0 {
		return nil
	}

	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	// 1. profile_config (priv_hex, saved_networks_json)
	rows, err := tx.Query(`SELECT profile_name, priv_hex, saved_networks_json FROM profile_config`)
	hasSavedNets := (err == nil)
	if err != nil {
		rows, err = tx.Query(`SELECT profile_name, priv_hex FROM profile_config`)
	}
	if err == nil {
		type pRow struct {
			name string
			priv string
			nets sql.NullString
		}
		var profs []pRow
		for rows.Next() {
			var p pRow
			if hasSavedNets {
				_ = rows.Scan(&p.name, &p.priv, &p.nets)
			} else {
				_ = rows.Scan(&p.name, &p.priv)
			}
			profs = append(profs, p)
		}
		rows.Close()

		for _, p := range profs {
			newPriv := p.priv
			if p.priv != "" && !strings.HasPrefix(p.priv, CryptoPrefix) {
				if enc, err := EncryptField(derivedKey, p.priv); err == nil {
					newPriv = enc
				}
			}
			if hasSavedNets {
				newNet := ""
				if p.nets.Valid && p.nets.String != "" {
					if !strings.HasPrefix(p.nets.String, CryptoPrefix) {
						if enc, err := EncryptField(derivedKey, p.nets.String); err == nil {
							newNet = enc
						}
					} else {
						newNet = p.nets.String
					}
				}
				_, _ = tx.Exec(`UPDATE profile_config SET priv_hex = ?, saved_networks_json = ? WHERE profile_name = ?`, newPriv, newNet, p.name)
			} else {
				_, _ = tx.Exec(`UPDATE profile_config SET priv_hex = ? WHERE profile_name = ?`, newPriv, p.name)
			}
		}
	}

	// 2. messages (subject, body, raw_event_json)
	msgRows, err := tx.Query(`SELECT profile_name, id, subject, body, raw_event_json FROM messages`)
	hasRaw := (err == nil)
	if err != nil {
		msgRows, err = tx.Query(`SELECT profile_name, id, subject, body FROM messages`)
	}
	if err == nil {
		type mRow struct {
			prof string
			id   string
			subj sql.NullString
			body string
			raw  sql.NullString
		}
		var msgs []mRow
		for msgRows.Next() {
			var m mRow
			if hasRaw {
				_ = msgRows.Scan(&m.prof, &m.id, &m.subj, &m.body, &m.raw)
			} else {
				_ = msgRows.Scan(&m.prof, &m.id, &m.subj, &m.body)
			}
			msgs = append(msgs, m)
		}
		msgRows.Close()

		for _, m := range msgs {
			newBody := m.body
			if m.body != "" && !strings.HasPrefix(m.body, CryptoPrefix) {
				if enc, err := EncryptField(derivedKey, m.body); err == nil {
					newBody = enc
				}
			}
			newSubj := ""
			if m.subj.Valid && m.subj.String != "" {
				if !strings.HasPrefix(m.subj.String, CryptoPrefix) {
					if enc, err := EncryptField(derivedKey, m.subj.String); err == nil {
						newSubj = enc
					}
				} else {
					newSubj = m.subj.String
				}
			}
			if hasRaw {
				newRaw := ""
				if m.raw.Valid && m.raw.String != "" {
					if !strings.HasPrefix(m.raw.String, CryptoPrefix) {
						if enc, err := EncryptField(derivedKey, m.raw.String); err == nil {
							newRaw = enc
						}
					} else {
						newRaw = m.raw.String
					}
				}
				_, _ = tx.Exec(`UPDATE messages SET body = ?, subject = ?, raw_event_json = ? WHERE profile_name = ? AND id = ?`, newBody, newSubj, newRaw, m.prof, m.id)
			} else {
				_, _ = tx.Exec(`UPDATE messages SET body = ?, subject = ? WHERE profile_name = ? AND id = ?`, newBody, newSubj, m.prof, m.id)
			}
		}
	}

	// 3. ratchet_sessions (state_json)
	rRows, err := tx.Query(`SELECT profile_name, peer_pk, state_json FROM ratchet_sessions`)
	if err == nil {
		type rRow struct {
			prof  string
			peer  string
			state string
		}
		var rList []rRow
		for rRows.Next() {
			var r rRow
			if err := rRows.Scan(&r.prof, &r.peer, &r.state); err == nil {
				rList = append(rList, r)
			}
		}
		rRows.Close()

		for _, r := range rList {
			newState := r.state
			if r.state != "" && !strings.HasPrefix(r.state, CryptoPrefix) {
				if enc, err := EncryptField(derivedKey, r.state); err == nil {
					newState = enc
				}
			}
			_, _ = tx.Exec(`UPDATE ratchet_sessions SET state_json = ? WHERE profile_name = ? AND peer_pk = ?`, newState, r.prof, r.peer)
		}
	}

	// 4. file_transfers (key_hex)
	ftRows, err := tx.Query(`SELECT profile_name, session_id, key_hex FROM file_transfers`)
	if err == nil {
		type ftRow struct {
			prof string
			sess string
			kHex string
		}
		var ftList []ftRow
		for ftRows.Next() {
			var ft ftRow
			if err := ftRows.Scan(&ft.prof, &ft.sess, &ft.kHex); err == nil {
				ftList = append(ftList, ft)
			}
		}
		ftRows.Close()

		for _, ft := range ftList {
			newKey := ft.kHex
			if ft.kHex != "" && !strings.HasPrefix(ft.kHex, CryptoPrefix) {
				if enc, err := EncryptField(derivedKey, ft.kHex); err == nil {
					newKey = enc
				}
			}
			_, _ = tx.Exec(`UPDATE file_transfers SET key_hex = ? WHERE profile_name = ? AND session_id = ?`, newKey, ft.prof, ft.sess)
		}
	}

	// 5. secret_groups (group_json)
	transformSecretGroupsTx(tx, func(v string) string {
		if v == "" || strings.HasPrefix(v, CryptoPrefix) {
			return v
		}
		if enc, err := EncryptField(derivedKey, v); err == nil {
			return enc
		}
		return v
	})

	return tx.Commit()
}

// transformSecretGroupsTx rewrites every secret_groups.group_json value using fn.
// It is a no-op if the table does not exist (older databases).
func transformSecretGroupsTx(tx *sql.Tx, fn func(string) string) {
	rows, err := tx.Query(`SELECT profile_name, group_id, group_json FROM secret_groups`)
	if err != nil {
		return
	}
	type gRow struct {
		prof, gid, gj string
	}
	var list []gRow
	for rows.Next() {
		var g gRow
		if rows.Scan(&g.prof, &g.gid, &g.gj) == nil {
			list = append(list, g)
		}
	}
	rows.Close()
	for _, g := range list {
		nv := fn(g.gj)
		if nv != g.gj {
			_, _ = tx.Exec(`UPDATE secret_groups SET group_json = ? WHERE profile_name = ? AND group_id = ?`, nv, g.prof, g.gid)
		}
	}
}

// findCandidateKeyForVerifier checks candidate key sources (global key, Android shared_prefs, db.key files in dbDir, parent, and ecosystem networks)
// to find any previous encryption key that successfully decrypts the database's canary verifier.
func findCandidateKeyForVerifier(dbDir string, salt []byte, verifierHex string) []byte {
	seen := make(map[string]bool)

	checkCandBytes := func(k []byte) bool {
		if len(k) < 16 {
			return false
		}
		if verifierHex == "" {
			return true
		}
		candDerived := DeriveDBKey(k, salt)
		v, err := DecryptField(candDerived, verifierHex)
		return err == nil && v == VerifierPlaintext
	}

	testFile := func(p string) []byte {
		if p == "" || seen[p] {
			return nil
		}
		seen[p] = true
		if k, err := loadRawKeyFromFile(p); err == nil && len(k) >= 16 {
			h := hex.EncodeToString(k)
			if !seen[h] {
				seen[h] = true
				if checkCandBytes(k) {
					return k
				}
			}
		}
		return nil
	}

	// 1. First priority: dbDir/db.key
	if k := testFile(filepath.Join(dbDir, "db.key")); len(k) > 0 {
		return k
	}

	// 2. Global key (if set via Mobile.setDatabaseKey)
	if gHex := GetGlobalDatabaseKey(); gHex != "" {
		if k, err := hex.DecodeString(gHex); err == nil && len(k) >= 16 {
			h := hex.EncodeToString(k)
			if !seen[h] {
				seen[h] = true
				if checkCandBytes(k) {
					return k
				}
			}
		}
	}

	// 3. parentDir/db.key
	parent := filepath.Dir(dbDir)
	if parent != "" && parent != dbDir {
		if k := testFile(filepath.Join(parent, "db.key")); len(k) > 0 {
			return k
		}
	}

	// 4. Base data directory db.key
	base := getBaseDataDir()
	if base != "" {
		if k := testFile(filepath.Join(base, "db.key")); len(k) > 0 {
			return k
		}
	}

	// 5. Android SharedPreferences: look for shared_prefs/golded_crypto_vault.xml
	searchDirs := []string{dbDir}
	if base != "" {
		searchDirs = append(searchDirs, base)
	}
	for _, sd := range searchDirs {
		curr := sd
		for i := 0; i < 4; i++ {
			prefFile := filepath.Join(curr, "shared_prefs", "golded_crypto_vault.xml")
			if fi, err := os.Stat(prefFile); err == nil && !fi.IsDir() {
				if data, err := os.ReadFile(prefFile); err == nil {
					s := string(data)
					idx := strings.Index(s, `name="master_db_key_hex">`)
					if idx != -1 {
						rest := s[idx+len(`name="master_db_key_hex">`):]
						endIdx := strings.Index(rest, "</string>")
						if endIdx != -1 {
							hexStr := strings.TrimSpace(rest[:endIdx])
							if k, err := hex.DecodeString(hexStr); err == nil && len(k) >= 16 {
								h := hex.EncodeToString(k)
								if !seen[h] {
									seen[h] = true
									if checkCandBytes(k) {
										return k
									}
								}
							}
						}
					}
				}
			}
			p := filepath.Dir(curr)
			if p == curr {
				break
			}
			curr = p
		}
	}

	// 6. Scan db.key across ALL searchBases and their networks/* subdirectories
	allSearchBases := GetAllSearchBases()
	for _, sb := range allSearchBases {
		if k := testFile(filepath.Join(sb, "db.key")); len(k) > 0 {
			return k
		}
		if k := testFile(filepath.Join(sb, "backups", "db.key")); len(k) > 0 {
			return k
		}
		// Also check nostr_prefs_backup.json if master key was saved there
		prefsBackup := filepath.Join(sb, "nostr_prefs_backup.json")
		if data, err := os.ReadFile(prefsBackup); err == nil {
			var pObj map[string]interface{}
			if json.Unmarshal(data, &pObj) == nil {
				if mk, ok := pObj["master_db_key_hex"].(string); ok && len(mk) >= 32 {
					if k, err := hex.DecodeString(mk); err == nil && len(k) >= 16 {
						if checkCandBytes(k) {
							return k
						}
					}
				}
			}
		}
		matches, _ := filepath.Glob(filepath.Join(sb, "networks", "*", "db.key"))
		for _, m := range matches {
			if k := testFile(m); len(k) > 0 {
				return k
			}
		}
	}

	return nil
}

func loadRawKeyFromFile(path string) ([]byte, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	s := strings.TrimSpace(string(data))
	k, err := hex.DecodeString(s)
	if err != nil || len(k) < 16 {
		return nil, errors.New("invalid key in file")
	}
	return k, nil
}

// rekeyDatabase atomic re-encrypts all encrypted columns from oldDerivedKey to newDerivedKey.
func rekeyDatabase(db *sql.DB, oldDerivedKey, newDerivedKey []byte, newSalt []byte) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	// 1. profile_config
	rows, err := tx.Query(`SELECT profile_name, priv_hex, saved_networks_json FROM profile_config`)
	hasSavedNets := (err == nil)
	if err != nil {
		rows, err = tx.Query(`SELECT profile_name, priv_hex FROM profile_config`)
	}
	if err == nil {
		type pRow struct {
			name string
			priv string
			nets sql.NullString
		}
		var profs []pRow
		for rows.Next() {
			var p pRow
			if hasSavedNets {
				_ = rows.Scan(&p.name, &p.priv, &p.nets)
			} else {
				_ = rows.Scan(&p.name, &p.priv)
			}
			profs = append(profs, p)
		}
		rows.Close()

		for _, p := range profs {
			decPriv, err := DecryptField(oldDerivedKey, p.priv)
			if err != nil || decPriv == "" {
				decPriv = p.priv
			}
			newPriv, _ := EncryptField(newDerivedKey, decPriv)
			if hasSavedNets {
				newNet := ""
				if p.nets.Valid && p.nets.String != "" {
					decNet, err := DecryptField(oldDerivedKey, p.nets.String)
					if err != nil || decNet == "" {
						decNet = p.nets.String
					}
					newNet, _ = EncryptField(newDerivedKey, decNet)
				}
				_, _ = tx.Exec(`UPDATE profile_config SET priv_hex = ?, saved_networks_json = ? WHERE profile_name = ?`, newPriv, newNet, p.name)
			} else {
				_, _ = tx.Exec(`UPDATE profile_config SET priv_hex = ? WHERE profile_name = ?`, newPriv, p.name)
			}
		}
	}

	// 2. messages
	msgRows, err := tx.Query(`SELECT profile_name, id, subject, body, raw_event_json FROM messages`)
	hasRaw := (err == nil)
	if err != nil {
		msgRows, err = tx.Query(`SELECT profile_name, id, subject, body FROM messages`)
	}
	if err == nil {
		type mRow struct {
			prof string
			id   string
			subj sql.NullString
			body string
			raw  sql.NullString
		}
		var msgs []mRow
		for msgRows.Next() {
			var m mRow
			if hasRaw {
				_ = msgRows.Scan(&m.prof, &m.id, &m.subj, &m.body, &m.raw)
			} else {
				_ = msgRows.Scan(&m.prof, &m.id, &m.subj, &m.body)
			}
			msgs = append(msgs, m)
		}
		msgRows.Close()

		for _, m := range msgs {
			decBody, err := DecryptField(oldDerivedKey, m.body)
			if err != nil || decBody == "" {
				decBody = m.body
			}
			newBody, _ := EncryptField(newDerivedKey, decBody)
			newSubj := ""
			if m.subj.Valid && m.subj.String != "" {
				decSubj, err := DecryptField(oldDerivedKey, m.subj.String)
				if err != nil || decSubj == "" {
					decSubj = m.subj.String
				}
				newSubj, _ = EncryptField(newDerivedKey, decSubj)
			}
			if hasRaw {
				newRaw := ""
				if m.raw.Valid && m.raw.String != "" {
					decRaw, err := DecryptField(oldDerivedKey, m.raw.String)
					if err != nil || decRaw == "" {
						decRaw = m.raw.String
					}
					newRaw, _ = EncryptField(newDerivedKey, decRaw)
				}
				_, _ = tx.Exec(`UPDATE messages SET body = ?, subject = ?, raw_event_json = ? WHERE profile_name = ? AND id = ?`, newBody, newSubj, newRaw, m.prof, m.id)
			} else {
				_, _ = tx.Exec(`UPDATE messages SET body = ?, subject = ? WHERE profile_name = ? AND id = ?`, newBody, newSubj, m.prof, m.id)
			}
		}
	}

	// 3. ratchet_sessions
	rRows, err := tx.Query(`SELECT profile_name, peer_pk, state_json FROM ratchet_sessions`)
	if err == nil {
		type rRow struct {
			prof  string
			peer  string
			state string
		}
		var rList []rRow
		for rRows.Next() {
			var r rRow
			if err := rRows.Scan(&r.prof, &r.peer, &r.state); err == nil {
				rList = append(rList, r)
			}
		}
		rRows.Close()

		for _, r := range rList {
			decState, err := DecryptField(oldDerivedKey, r.state)
			if err != nil || decState == "" {
				decState = r.state
			}
			newState, _ := EncryptField(newDerivedKey, decState)
			_, _ = tx.Exec(`UPDATE ratchet_sessions SET state_json = ? WHERE profile_name = ? AND peer_pk = ?`, newState, r.prof, r.peer)
		}
	}

	// 4. file_transfers
	ftRows, err := tx.Query(`SELECT profile_name, session_id, key_hex FROM file_transfers`)
	if err == nil {
		type ftRow struct {
			prof string
			sess string
			kHex string
		}
		var ftList []ftRow
		for ftRows.Next() {
			var ft ftRow
			if err := ftRows.Scan(&ft.prof, &ft.sess, &ft.kHex); err == nil {
				ftList = append(ftList, ft)
			}
		}
		ftRows.Close()

		for _, ft := range ftList {
			decK, err := DecryptField(oldDerivedKey, ft.kHex)
			if err != nil || decK == "" {
				decK = ft.kHex
			}
			newK, _ := EncryptField(newDerivedKey, decK)
			_, _ = tx.Exec(`UPDATE file_transfers SET key_hex = ? WHERE profile_name = ? AND session_id = ?`, newK, ft.prof, ft.sess)
		}
	}

	// 4b. secret_groups (group_json)
	transformSecretGroupsTx(tx, func(v string) string {
		dec, err := DecryptField(oldDerivedKey, v)
		if err != nil || dec == "" {
			dec = v
		}
		if strings.HasPrefix(dec, CryptoPrefix) {
			// Could not decrypt with old key; leave untouched.
			return v
		}
		if enc, err := EncryptField(newDerivedKey, dec); err == nil {
			return enc
		}
		return v
	})

	// 5. Update __db_crypto_meta__
	verifierEnc, err := EncryptField(newDerivedKey, VerifierPlaintext)
	if err != nil {
		return err
	}
	_, err = tx.Exec(`INSERT OR REPLACE INTO __db_crypto_meta__ (key, value) VALUES ('salt', ?), ('verifier', ?), ('updated_at', ?)`,
		hex.EncodeToString(newSalt), verifierEnc, fmt.Sprintf("%d", time.Now().Unix()))
	if err != nil {
		return err
	}

	return tx.Commit()
}

// EnsureAllLocalDatabasesEncrypted scans and encrypts all existing SQLite databases across all networks and root.
func EnsureAllLocalDatabasesEncrypted(baseDir string) ([]string, error) {
	if baseDir == "" || baseDir == "." {
		baseDir = getBaseDataDir()
	}
	if abs, err := filepath.Abs(baseDir); err == nil {
		baseDir = abs
	}
	// 0. Sanitize all profiles.json registries to strip private keys and remove temp_scan profiles
	SanitizeAllProfilesRegistries()

	var encryptedDBs []string
	var errs []string

	// 1. Root databases
	rootDBs, _ := filepath.Glob(filepath.Join(baseDir, "*.db"))
	// 2. Network databases
	netDBs, _ := filepath.Glob(filepath.Join(baseDir, "networks", "*", "*.db"))

	allDBs := append(rootDBs, netDBs...)
	for _, dbPath := range allDBs {
		baseName := filepath.Base(dbPath)
		// Ignore temporary sqlite WAL / shm / journal files
		if strings.HasSuffix(dbPath, "-wal") || strings.HasSuffix(dbPath, "-shm") || strings.HasSuffix(dbPath, "-journal") {
			continue
		}
		// Clean up leftover temp_scan databases immediately instead of burning CPU encrypting them
		if strings.HasPrefix(baseName, "nostr_temp_scan_") || strings.HasPrefix(baseName, "temp_scan_") {
			_ = os.Remove(dbPath)
			continue
		}
		if IsDBOpen(dbPath) {
			// Database is already active in memory and guaranteed encrypted upon open
			encryptedDBs = append(encryptedDBs, dbPath)
			continue
		}
		sdb, err := OpenSQLiteDB(dbPath)
		if err != nil {
			errs = append(errs, fmt.Sprintf("%s: %v", dbPath, err))
			continue
		}
		if sdb != nil {
			encryptedDBs = append(encryptedDBs, dbPath)
			_ = sdb.Close()
		}
	}

	// Move any leftover plaintext per-profile JSON (private keys, secret group
	// master secrets, contacts) into the encrypted DBs and delete the files.
	PurgeLegacyPlaintextSecrets(baseDir)

	if len(errs) > 0 {
		return encryptedDBs, fmt.Errorf("some databases failed migration: %s", strings.Join(errs, "; "))
	}
	return encryptedDBs, nil
}

// RecoverFromEmergencyBackups inspects any .emergency_bak_* files next to dbPath,
// and restores any missing messages back into the active database.
func RecoverFromEmergencyBackups(db *sql.DB, dbPath string, dbc *DBCrypto) int {
	if db == nil || dbPath == "" {
		return 0
	}
	dbDir := filepath.Dir(dbPath)
	dbBase := filepath.Base(dbPath)

	patterns := []string{
		fmt.Sprintf("%s.emergency_bak_*", dbPath),
		filepath.Join(dbDir, fmt.Sprintf("%s.emergency_bak_*", dbBase)),
	}

	seenFiles := make(map[string]bool)
	var backupFiles []string
	for _, pat := range patterns {
		matches, err := filepath.Glob(pat)
		if err == nil {
			for _, m := range matches {
				if strings.HasSuffix(m, ".recovered") || strings.HasSuffix(m, ".bak") {
					continue
				}
				if !seenFiles[m] {
					seenFiles[m] = true
					backupFiles = append(backupFiles, m)
				}
			}
		}
	}
	if len(backupFiles) == 0 {
		return 0
	}

	// Sort backups by modification time (most recent first)
	sort.Slice(backupFiles, func(i, j int) bool {
		fi1, err1 := os.Stat(backupFiles[i])
		fi2, err2 := os.Stat(backupFiles[j])
		if err1 == nil && err2 == nil {
			return fi1.ModTime().After(fi2.ModTime())
		}
		return backupFiles[i] > backupFiles[j]
	})

	totalRestored := 0
	for _, bakFile := range backupFiles {
		restored := restoreMessagesFromBackupFile(db, bakFile, dbc, dbDir)
		totalRestored += restored
		// Mark backup as processed so it is never re-scanned repeatedly on every open
		_ = os.Rename(bakFile, bakFile+".recovered")
	}
	return totalRestored
}

func restoreMessagesFromBackupFile(destDB *sql.DB, bakPath string, dbc *DBCrypto, dbDir string) int {
	if destDB == nil || bakPath == "" {
		return 0
	}
	bakDB, _, err := openSQLiteConn(bakPath, nil, "", true)
	if err != nil {
		return 0
	}
	defer bakDB.Close()

	// Verify messages table exists in backup
	var tblCount int
	if err := bakDB.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='messages'`).Scan(&tblCount); err != nil || tblCount == 0 {
		return 0
	}

	// Find any candidate keys to decrypt rows from the backup if needed
	var bakCandidateKeys [][]byte
	if dbc != nil && len(dbc.DerivedKey) > 0 {
		bakCandidateKeys = append(bakCandidateKeys, dbc.DerivedKey)
	}
	var bakSaltHex, bakVerifierHex string
	_ = bakDB.QueryRow(`SELECT value FROM __db_crypto_meta__ WHERE key = 'salt'`).Scan(&bakSaltHex)
	_ = bakDB.QueryRow(`SELECT value FROM __db_crypto_meta__ WHERE key = 'verifier'`).Scan(&bakVerifierHex)
	if bakSalt, sErr := hex.DecodeString(bakSaltHex); sErr == nil && len(bakSalt) == SaltLen {
		if rawKey := findCandidateKeyForVerifier(dbDir, bakSalt, bakVerifierHex); len(rawKey) > 0 {
			bakCandidateKeys = append(bakCandidateKeys, DeriveDBKey(rawKey, bakSalt))
		}
	}

	rows, err := bakDB.Query(`
		SELECT COALESCE(profile_name, ''), id, COALESCE(area, 'NETMAIL'), from_nick, from_pk,
		       COALESCE(to_nick, ''), COALESCE(subject, ''), body, ts, is_e2e,
		       COALESCE(peer_pk, ''), COALESCE(peer_nick, ''), COALESCE(image_path, ''),
		       COALESCE(attachment_name, ''), COALESCE(raw_event_json, ''), COALESCE(delivery_status, 'sent')
		FROM messages
	`)
	if err != nil {
		return 0
	}
	defer rows.Close()

	destTx, err := destDB.Begin()
	if err != nil {
		return 0
	}
	defer func() { _ = destTx.Rollback() }()

	stmtCheck, err := destTx.Prepare(`SELECT 1 FROM messages WHERE id = ? LIMIT 1`)
	if err != nil {
		return 0
	}
	defer stmtCheck.Close()

	stmtInsert, err := destTx.Prepare(`
		INSERT OR IGNORE INTO messages (
			profile_name, id, area, from_nick, from_pk, to_nick, subject, body,
			ts, is_e2e, peer_pk, peer_nick, image_path, attachment_name, raw_event_json, delivery_status
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`)
	if err != nil {
		return 0
	}
	defer stmtInsert.Close()

	decryptWithCandidates := func(val string) string {
		if !strings.HasPrefix(val, CryptoPrefix) {
			return val
		}
		for _, ck := range bakCandidateKeys {
			if len(ck) == 32 {
				if dec, err := DecryptField(ck, val); err == nil {
					return dec
				}
			}
		}
		return val
	}

	encryptForDest := func(plain string) string {
		if dbc != nil && len(dbc.DerivedKey) == 32 {
			if strings.HasPrefix(plain, CryptoPrefix) {
				return plain
			}
			if enc, err := EncryptField(dbc.DerivedKey, plain); err == nil {
				return enc
			}
		}
		return plain
	}

	restored := 0
	for rows.Next() {
		var prof, id, area, fromNick, fromPK, toNick, subj, body, peerPK, peerNick, imgPath, attName, rawJSON, status string
		var ts int64
		var isE2E int
		if err := rows.Scan(&prof, &id, &area, &fromNick, &fromPK, &toNick, &subj, &body, &ts, &isE2E, &peerPK, &peerNick, &imgPath, &attName, &rawJSON, &status); err == nil {
			if id == "" {
				continue
			}
			var exists int
			if err := stmtCheck.QueryRow(id).Scan(&exists); err == nil && exists == 1 {
				continue
			}
			// Decrypt if it was encrypted with backup's key
			plainSubj := decryptWithCandidates(subj)
			plainBody := decryptWithCandidates(body)
			plainRaw := decryptWithCandidates(rawJSON)

			// If ciphertext could not be decrypted with candidate keys, do not poison destination DB
			if strings.HasPrefix(plainBody, CryptoPrefix) || strings.HasPrefix(plainRaw, CryptoPrefix) {
				continue
			}

			// Encrypt with current database's key
			destSubj := encryptForDest(plainSubj)
			destBody := encryptForDest(plainBody)
			destRaw := encryptForDest(plainRaw)

			if strings.EqualFold(area, "NETMAIL") {
				isE2E = 1
			}

			if _, err := stmtInsert.Exec(prof, id, area, fromNick, fromPK, toNick, destSubj, destBody, ts, isE2E, peerPK, peerNick, imgPath, attName, destRaw, status); err == nil {
				restored++
			}
		}
	}
	if restored > 0 {
		_ = destTx.Commit()
		fmt.Printf("🛡️ Successfully recovered %d messages from emergency backup %s\n", restored, filepath.Base(bakPath))
	}
	return restored
}

