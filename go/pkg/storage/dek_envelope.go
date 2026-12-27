package storage

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"golang.org/x/crypto/argon2"
	"nostr_bbs/pkg/models"
	"nostr_bbs/pkg/security"
	"nostr_bbs/pkg/storage/sqlite3mc"
)

var (
	ErrProfileLocked        = errors.New("profile database is locked")
	ErrInvalidPassphrase    = errors.New("invalid passphrase or recovery password")
	ErrNoRecoveryConfigured = errors.New("no recovery password is configured for this profile")

	profileDEKMu  sync.RWMutex
	profileDEKMap = make(map[string]*security.SplitSecret)
)

func canonicalDBKey(dbPath string) string {
	clean := filepath.Clean(dbPath)
	if abs, err := filepath.Abs(clean); err == nil {
		clean = abs
	}
	return strings.ToLower(clean)
}

// SetProfileDEK stores an unwrapped per-profile 256-bit DEK in off-heap SplitSecret memory.
func SetProfileDEK(dbPath string, dek []byte) error {
	if dbPath == "" || len(dek) == 0 {
		return fmt.Errorf("dbPath and dek are required")
	}
	ss, err := security.NewSplitSecret(dek)
	if err != nil {
		return err
	}
	key := canonicalDBKey(dbPath)
	profileDEKMu.Lock()
	if old, ok := profileDEKMap[key]; ok && old != nil {
		old.Destroy()
	}
	profileDEKMap[key] = ss
	profileDEKMu.Unlock()
	return nil
}

// GetProfileDEK unmasks a copy of the unlocked profile DEK if present in memory.
func GetProfileDEK(dbPath string) ([]byte, bool) {
	if dbPath == "" {
		return nil, false
	}
	key := canonicalDBKey(dbPath)
	profileDEKMu.RLock()
	ss := profileDEKMap[key]
	profileDEKMu.RUnlock()
	if ss == nil {
		return nil, false
	}
	var out []byte
	err := ss.WithUnmasked(func(plain []byte) error {
		if len(plain) > 0 {
			out = make([]byte, len(plain))
			copy(out, plain)
		}
		return nil
	})
	if err != nil || len(out) == 0 {
		return nil, false
	}
	return out, true
}

// ClearProfileDEK destroys and zeroizes the in-memory DEK for a locked or closed profile.
func ClearProfileDEK(dbPath string) {
	if dbPath == "" {
		return
	}
	key := canonicalDBKey(dbPath)
	profileDEKMu.Lock()
	if old, ok := profileDEKMap[key]; ok && old != nil {
		old.Destroy()
	}
	delete(profileDEKMap, key)
	profileDEKMu.Unlock()
}

// ClearAllProfileDEKs destroys all unlocked per-profile DEKs in memory.
func ClearAllProfileDEKs() {
	profileDEKMu.Lock()
	for k, ss := range profileDEKMap {
		if ss != nil {
			ss.Destroy()
		}
		delete(profileDEKMap, k)
	}
	profileDEKMu.Unlock()
}

func profileNameFromDBPath(dbPath string) string {
	base := filepath.Base(dbPath)
	prof := strings.TrimSuffix(strings.TrimPrefix(base, "nostr_"), ".db")
	if prof == "" || prof == base {
		prof = strings.TrimSuffix(base, filepath.Ext(base))
	}
	return prof
}

// ProfileLockMetadataPath returns the enc_dek_<profile>.json path corresponding to a nostr_<profile>.db path.
func ProfileLockMetadataPath(dbPath string) string {
	return filepath.Join(filepath.Dir(dbPath), fmt.Sprintf("enc_dek_%s.json", profileNameFromDBPath(dbPath)))
}

// ProfileDBKeyPath returns the per-profile key file path (db_<profile>.key) in the profile's directory.
func ProfileDBKeyPath(dbPath string) string {
	return filepath.Join(filepath.Dir(dbPath), fmt.Sprintf("db_%s.key", profileNameFromDBPath(dbPath)))
}

// persistProfileKeyFileIfAllowed writes db_<profile>.key with 0600 permissions if disk persistence is allowed.
func persistProfileKeyFileIfAllowed(dbPath string, rawKey []byte) {
	if DisableDBKeyDiskPersistence || dbPath == "" || len(rawKey) < 16 {
		return
	}
	keyFile := ProfileDBKeyPath(dbPath)
	_ = os.WriteFile(keyFile, []byte(hex.EncodeToString(rawKey)), 0600)
}

// LoadProfileLockMetadata reads enc_dek_<profile>.json if it exists.
func LoadProfileLockMetadata(dbPath string) (*models.ProfileLockMetadata, error) {
	metaPath := ProfileLockMetadataPath(dbPath)
	data, err := os.ReadFile(metaPath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var meta models.ProfileLockMetadata
	if err := json.Unmarshal(data, &meta); err != nil {
		return nil, err
	}
	meta.LockMode = models.NormalizeLockMode(meta.LockMode)
	return &meta, nil
}

// SaveProfileLockMetadata atomically writes enc_dek_<profile>.json with 0600 permissions.
func SaveProfileLockMetadata(dbPath string, meta *models.ProfileLockMetadata) error {
	if meta == nil {
		return fmt.Errorf("lock metadata is nil")
	}
	metaPath := ProfileLockMetadataPath(dbPath)
	if err := os.MkdirAll(filepath.Dir(metaPath), 0700); err != nil {
		return err
	}
	if meta.Version == 0 {
		meta.Version = 1
	}
	meta.LockMode = models.NormalizeLockMode(meta.LockMode)
	raw, err := json.MarshalIndent(meta, "", "  ")
	if err != nil {
		return err
	}
	tmpPath := metaPath + ".tmp"
	if err := os.WriteFile(tmpPath, raw, 0600); err != nil {
		return err
	}
	return os.Rename(tmpPath, metaPath)
}

// IsProfileLocked reports whether the profile requires explicit unlock (passphrase or biometric/PIN)
// and does not currently have an unwrapped DEK in memory.
func IsProfileLocked(dbPath string) bool {
	if _, ok := GetProfileDEK(dbPath); ok {
		return false
	}
	meta, err := LoadProfileLockMetadata(dbPath)
	if err != nil || meta == nil {
		return false
	}
	return meta.LockMode == models.LockModePassphrase || meta.LockMode == models.LockModeKeyStoreBiometric
}

// GenerateRandomDEK generates a fresh 256-bit database encryption key.
func GenerateRandomDEK() ([]byte, error) {
	dek := make([]byte, 32)
	if _, err := rand.Read(dek); err != nil {
		return nil, err
	}
	return dek, nil
}

// WrapDEKWithPassphrase wraps a 256-bit DEK using Argon2id(passphrase, salt) + AES-256-GCM.
func WrapDEKWithPassphrase(dek []byte, passphrase, slotMode string) (*models.DEKSlot, error) {
	if len(dek) < 16 {
		return nil, fmt.Errorf("invalid DEK length")
	}
	if strings.TrimSpace(passphrase) == "" {
		return nil, fmt.Errorf("passphrase cannot be empty")
	}
	salt := make([]byte, SaltLen)
	if _, err := rand.Read(salt); err != nil {
		return nil, err
	}
	kek := argon2.IDKey([]byte(passphrase), salt, ArgonTime, ArgonMemory, ArgonThreads, ArgonKeyLen)
	defer security.ZeroBytes(kek)

	block, err := aes.NewCipher(kek)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	iv := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(iv); err != nil {
		return nil, err
	}
	ct := gcm.Seal(nil, iv, dek, nil)
	return &models.DEKSlot{
		Mode:          slotMode,
		SaltHex:       hex.EncodeToString(salt),
		IVB64:         base64.StdEncoding.EncodeToString(iv),
		WrappedDEKB64: base64.StdEncoding.EncodeToString(ct),
	}, nil
}

// UnwrapDEKWithPassphrase decrypts a DEKSlot using the provided passphrase.
func UnwrapDEKWithPassphrase(slot *models.DEKSlot, passphrase string) ([]byte, error) {
	if slot == nil || slot.WrappedDEKB64 == "" || slot.SaltHex == "" || slot.IVB64 == "" {
		return nil, ErrInvalidPassphrase
	}
	salt, err := hex.DecodeString(slot.SaltHex)
	if err != nil {
		return nil, err
	}
	iv, err := base64.StdEncoding.DecodeString(slot.IVB64)
	if err != nil {
		return nil, err
	}
	ct, err := base64.StdEncoding.DecodeString(slot.WrappedDEKB64)
	if err != nil {
		return nil, err
	}
	kek := argon2.IDKey([]byte(passphrase), salt, ArgonTime, ArgonMemory, ArgonThreads, ArgonKeyLen)
	defer security.ZeroBytes(kek)

	block, err := aes.NewCipher(kek)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	dek, err := gcm.Open(nil, iv, ct, nil)
	if err != nil {
		return nil, ErrInvalidPassphrase
	}
	return dek, nil
}

// UnwrapProfileWithPassphrase unwraps a passphrase-protected profile DEK and caches it in SplitSecret memory.
func UnwrapProfileWithPassphrase(dbPath, passphrase string) ([]byte, error) {
	meta, err := LoadProfileLockMetadata(dbPath)
	if err != nil || meta == nil || meta.PrimarySlot == nil {
		return nil, fmt.Errorf("profile lock metadata not found")
	}
	if meta.PrimarySlot.Mode != models.LockModePassphrase {
		return nil, fmt.Errorf("profile is not passphrase-locked (mode=%s)", meta.PrimarySlot.Mode)
	}
	dek, err := UnwrapDEKWithPassphrase(meta.PrimarySlot, passphrase)
	if err != nil {
		return nil, err
	}
	if err := SetProfileDEK(dbPath, dek); err != nil {
		security.ZeroBytes(dek)
		return nil, err
	}
	return dek, nil
}

// UnwrapProfileWithRecovery unwraps a profile DEK using its Recovery Password slot.
func UnwrapProfileWithRecovery(dbPath, recoveryPassphrase string) ([]byte, error) {
	meta, err := LoadProfileLockMetadata(dbPath)
	if err != nil || meta == nil || !meta.HasRecoverySlot() {
		return nil, ErrNoRecoveryConfigured
	}
	dek, err := UnwrapDEKWithPassphrase(meta.RecoverySlot, recoveryPassphrase)
	if err != nil {
		return nil, err
	}
	if err := SetProfileDEK(dbPath, dek); err != nil {
		security.ZeroBytes(dek)
		return nil, err
	}
	return dek, nil
}

// SetProfileKeyStoreLock isolates an existing or new profile onto a KeyStore-wrapped DEK via Safe Rekey.
func SetProfileKeyStoreLock(dbPath, profileName string, newDEK []byte, autoLockSec int) error {
	if len(newDEK) < 16 {
		return fmt.Errorf("invalid DEK length")
	}
	format, _, fmtErr := detectDBFormat(dbPath)
	if fmtErr == nil && format == dbFormatEncryptedMC {
		oldKey := resolveRawDBKey(dbPath, nil)
		if len(oldKey) == 0 {
			return ErrProfileLocked
		}
		defer security.ZeroBytes(oldKey)
		if !bytes.Equal(oldKey, newDEK) {
			if err := SafeRekeyProfileDB(dbPath, oldKey, newDEK); err != nil {
				return fmt.Errorf("safe rekey failed: %w", err)
			}
		}
	}
	if err := SetProfileDEK(dbPath, newDEK); err != nil {
		return err
	}
	meta := &models.ProfileLockMetadata{
		Version:            1,
		ProfileName:        profileName,
		LockMode:           models.LockModeKeyStoreBiometric,
		AutoLockTimeoutSec: autoLockSec,
		PrimarySlot:        &models.DEKSlot{Mode: models.LockModeKeyStoreBiometric},
	}
	return SaveProfileLockMetadata(dbPath, meta)
}

// SetProfilePassphraseLock isolates a profile onto a fresh 256-bit DEK (via Safe Rekey if the DB already exists),
// wraps it with the user's passphrase, and stores enc_dek_<profile>.json.
func SetProfilePassphraseLock(dbPath, profileName, passphrase string, autoLockSec int) error {
	if strings.TrimSpace(passphrase) == "" {
		return fmt.Errorf("passphrase cannot be empty")
	}
	newDEK, err := GenerateRandomDEK()
	if err != nil {
		return err
	}
	defer security.ZeroBytes(newDEK)

	// If database already exists, safely rekey it from its current key onto newDEK.
	format, _, fmtErr := detectDBFormat(dbPath)
	if fmtErr == nil && format == dbFormatEncryptedMC {
		oldKey := resolveRawDBKey(dbPath, nil)
		if len(oldKey) == 0 {
			return ErrProfileLocked
		}
		defer security.ZeroBytes(oldKey)
		if err := SafeRekeyProfileDB(dbPath, oldKey, newDEK); err != nil {
			return fmt.Errorf("safe rekey failed: %w", err)
		}
	}

	slot, err := WrapDEKWithPassphrase(newDEK, passphrase, models.LockModePassphrase)
	if err != nil {
		return err
	}

	existingMeta, _ := LoadProfileLockMetadata(dbPath)
	var recoverySlot *models.DEKSlot
	if existingMeta != nil && existingMeta.HasRecoverySlot() {
		// Re-wrap or keep recovery? Recovery slot was bound to old DEK, so clear stale recovery slot on DEK rotation.
		recoverySlot = nil
	}

	meta := &models.ProfileLockMetadata{
		Version:            1,
		ProfileName:        profileName,
		LockMode:           models.LockModePassphrase,
		AutoLockTimeoutSec: autoLockSec,
		PrimarySlot:        slot,
		RecoverySlot:       recoverySlot,
	}
	if err := SaveProfileLockMetadata(dbPath, meta); err != nil {
		return err
	}
	return SetProfileDEK(dbPath, newDEK)
}

// SetProfileRecoverySlot attaches or updates an Argon2id recovery password slot for an already-unlocked profile DEK.
func SetProfileRecoverySlot(dbPath, profileName, recoveryPassphrase string) error {
	dek, ok := GetProfileDEK(dbPath)
	if !ok {
		dek = resolveRawDBKey(dbPath, nil)
	}
	if len(dek) == 0 {
		return ErrProfileLocked
	}
	defer security.ZeroBytes(dek)

	recSlot, err := WrapDEKWithPassphrase(dek, recoveryPassphrase, models.LockModeRecovery)
	if err != nil {
		return err
	}
	meta, err := LoadProfileLockMetadata(dbPath)
	if err != nil || meta == nil {
		meta = &models.ProfileLockMetadata{
			Version:            1,
			ProfileName:        profileName,
			LockMode:           models.LockModeNone,
			AutoLockTimeoutSec: models.AutoLockNever,
		}
	}
	meta.RecoverySlot = recSlot
	return SaveProfileLockMetadata(dbPath, meta)
}

// SafeRekeyProfileDB performs a crash-safe SQLite3MC rekey with WAL checkpoint, .rekey.bak backup,
// PRAGMA integrity_check, and verification open before removing the backup.
func SafeRekeyProfileDB(dbPath string, oldRawKey, newRawKey []byte) error {
	if len(oldRawKey) == 0 || len(newRawKey) == 0 {
		return fmt.Errorf("old and new keys are required for rekey")
	}

	// Close any cached connection for dbPath before rekeying.
	dbInstancesMu.Lock()
	if sdb, ok := dbInstances[dbPath]; ok && sdb != nil && sdb.db != nil {
		_ = sdb.db.Close()
		sdb.db = nil
		delete(dbInstances, dbPath)
	}
	dbInstancesMu.Unlock()

	return safeRekeyProfileDBCore(dbPath, oldRawKey, newRawKey)
}

// safeRekeyProfileDBCore executes the backup -> PRAGMA rekey -> integrity_check -> new-key verify -> cleanup flow
// without acquiring dbInstancesMu (for callers that already hold dbInstancesMu).
func safeRekeyProfileDBCore(dbPath string, oldRawKey, newRawKey []byte) error {
	if len(oldRawKey) == 0 || len(newRawKey) == 0 {
		return fmt.Errorf("old and new keys are required for rekey")
	}

	oldHex := deriveSQLite3MCKeyHex(oldRawKey)
	newHex := deriveSQLite3MCKeyHex(newRawKey)

	// 1. Open with old key and checkpoint WAL so the main .db file is self-contained.
	conn, err := sqlite3mc.NewConnector(dbPath+"?_pragma=busy_timeout(5000)", "chacha20", oldHex, nil)
	if err != nil {
		return err
	}
	db := sql.OpenDB(conn)
	if err := db.Ping(); err != nil {
		_ = db.Close()
		return fmt.Errorf("failed to unlock database with old key: %w", err)
	}
	_, _ = db.Exec(`PRAGMA wal_checkpoint(TRUNCATE);`)
	_ = db.Close()

	// 2. Create .rekey.bak backup before mutating pages.
	bakPath := dbPath + ".rekey.bak"
	if err := copyFileExact(dbPath, bakPath); err != nil {
		return fmt.Errorf("failed to create rekey backup: %w", err)
	}

	// 3. Rekey in place and verify integrity_check.
	conn2, err := sqlite3mc.NewConnector(dbPath+"?_pragma=busy_timeout(5000)", "chacha20", oldHex, nil)
	if err != nil {
		_ = restoreFromBackupFile(bakPath, dbPath)
		return err
	}
	db2 := sql.OpenDB(conn2)
	if _, err := db2.Exec(fmt.Sprintf(`PRAGMA rekey = "x'%s'";`, newHex)); err != nil {
		_ = db2.Close()
		_ = restoreFromBackupFile(bakPath, dbPath)
		return fmt.Errorf("PRAGMA rekey failed: %w", err)
	}
	var integrity string
	if err := db2.QueryRow(`PRAGMA integrity_check;`).Scan(&integrity); err != nil || !strings.EqualFold(integrity, "ok") {
		_ = db2.Close()
		_ = restoreFromBackupFile(bakPath, dbPath)
		return fmt.Errorf("post-rekey integrity_check failed (%q): %v", integrity, err)
	}
	_ = db2.Close()

	// 4. Verify database opens cleanly with the new key and passes integrity_check.
	conn3, err := sqlite3mc.NewConnector(dbPath+"?_pragma=busy_timeout(5000)", "chacha20", newHex, nil)
	if err != nil {
		_ = restoreFromBackupFile(bakPath, dbPath)
		return err
	}
	db3 := sql.OpenDB(conn3)
	if err := db3.Ping(); err != nil {
		_ = db3.Close()
		_ = restoreFromBackupFile(bakPath, dbPath)
		return fmt.Errorf("post-rekey verification ping failed: %w", err)
	}
	var integrityNew string
	if err := db3.QueryRow(`PRAGMA integrity_check;`).Scan(&integrityNew); err != nil || !strings.EqualFold(integrityNew, "ok") {
		_ = db3.Close()
		_ = restoreFromBackupFile(bakPath, dbPath)
		return fmt.Errorf("post-rekey new-key integrity_check failed (%q): %v", integrityNew, err)
	}
	_ = db3.Close()

	// 5. Cleanup .rekey.bak
	_ = os.Remove(bakPath)
	return nil
}

// RecoverFromRekeyBackupIfNeeded restores dbPath from dbPath.rekey.bak if an interrupted rekey left dbPath unreadable.
func RecoverFromRekeyBackupIfNeeded(dbPath string, candidateKey []byte) error {
	bakPath := dbPath + ".rekey.bak"
	if _, err := os.Stat(bakPath); err != nil {
		return nil
	}
	if len(candidateKey) > 0 {
		conn, err := sqlite3mc.NewConnector(dbPath+"?mode=ro", "chacha20", deriveSQLite3MCKeyHex(candidateKey), nil)
		if err == nil {
			db := sql.OpenDB(conn)
			pingErr := db.Ping()
			_ = db.Close()
			if pingErr == nil {
				// Current DB is healthy with candidateKey; stale backup can be removed.
				_ = os.Remove(bakPath)
				return nil
			}
		}
	}
	return restoreFromBackupFile(bakPath, dbPath)
}

func copyFileExact(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	tmp := dst + ".tmp"
	out, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := out.Sync(); err != nil {
		_ = out.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := out.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, dst)
}

func restoreFromBackupFile(bakPath, dbPath string) error {
	if _, err := os.Stat(bakPath); err != nil {
		return err
	}
	_ = os.Remove(dbPath + "-wal")
	_ = os.Remove(dbPath + "-shm")
	if err := copyFileExact(bakPath, dbPath); err != nil {
		return err
	}
	_ = os.Remove(bakPath)
	return nil
}
