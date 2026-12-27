package storage

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"nostr_bbs/pkg/models"
)

// Legacy plaintext JSON handling.
//
// Historically every profile kept a set of plaintext JSON files next to its
// SQLite database (nostr_<p>.json with the private key, peers/read/deleted/
// killlist mirrors, secret_groups_<p>.json with group master secrets).
// The encrypted SQLite database is now the single source of truth. These
// helpers are used for ONE-WAY migration: legacy files are read, imported
// into SQLite and then removed from disk.

// parseLegacyIDSet accepts both `["id1","id2"]` and `{"id1":true,...}` formats.
func parseLegacyIDSet(data []byte) []string {
	var list []string
	if err := json.Unmarshal(data, &list); err == nil {
		return list
	}
	var m map[string]bool
	if err := json.Unmarshal(data, &m); err == nil {
		out := make([]string, 0, len(m))
		for id, ok := range m {
			if ok {
				out = append(out, id)
			}
		}
		return out
	}
	return nil
}

// parseLegacyKillList accepts both `[{...}]` and `{"pk":{...}}` formats.
func parseLegacyKillList(data []byte) []models.BlockedUser {
	var list []models.BlockedUser
	if err := json.Unmarshal(data, &list); err == nil {
		return list
	}
	var m map[string]models.BlockedUser
	if err := json.Unmarshal(data, &m); err == nil {
		out := make([]models.BlockedUser, 0, len(m))
		for pk, u := range m {
			if u.PubKey == "" {
				u.PubKey = pk
			}
			out = append(out, u)
		}
		return out
	}
	return nil
}

// ZeroizeAndRemoveFile overwrites a regular file (< 10 MB) with zero bytes
// at 0600 permissions before unlinking it, and also cleans up any matching .tmp file.
func ZeroizeAndRemoveFile(path string) {
	if path == "" {
		return
	}
	for _, target := range []string{path, path + ".tmp"} {
		fi, err := os.Stat(target)
		if err != nil || fi.IsDir() {
			continue
		}
		if fi.Size() > 0 && fi.Size() < 10*1024*1024 {
			_ = os.WriteFile(target, make([]byte, fi.Size()), 0600)
		}
		_ = os.Remove(target)
	}
}

// removeLegacyFile zeroizes and deletes a legacy plaintext file if it exists.
func removeLegacyFile(path string) {
	ZeroizeAndRemoveFile(path)
}

// hasExactProfileConfig reports whether profile_config holds a row for exactly
// this profile (case-insensitive) with a non-empty private key. Unlike
// LoadProfileConfig it never falls back to "any row".
func (s *SQLiteDB) hasExactProfileConfig(profileName string) bool {
	if s == nil {
		return false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.db == nil {
		return false
	}
	var priv string
	err := s.db.QueryRow(`SELECT COALESCE(priv_hex, '') FROM profile_config WHERE (profile_name = ? OR LOWER(profile_name) = LOWER(?)) LIMIT 1`,
		profileName, profileName).Scan(&priv)
	return err == nil && priv != ""
}

// IsOpen reports whether this instance still holds a live database handle.
func (s *SQLiteDB) IsOpen() bool {
	if s == nil {
		return false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.db != nil
}

// ResolveProfileDBPath returns the per-profile SQLite path inside dataDir,
// honouring the profiles.json registry and case-insensitive profile names.
func ResolveProfileDBPath(dataDir, profileName string) string {
	if profileName == "" {
		profileName = "default"
	}
	if actual := FindActualProfileName(dataDir, profileName); actual != "" {
		profileName = actual
	}
	dbPath := filepath.Join(dataDir, fmt.Sprintf("nostr_%s.db", profileName))
	if accounts, err := LoadProfilesRegistry(dataDir); err == nil {
		for _, acc := range accounts {
			if strings.EqualFold(acc.ProfileName, profileName) && acc.DBPath != "" {
				return resolveDBPath(acc.DBPath, dataDir)
			}
		}
	}
	if _, err := os.Stat(dbPath); err != nil {
		if lp := filepath.Join(dataDir, fmt.Sprintf("nostr_%s.db", strings.ToLower(profileName))); lp != dbPath {
			if _, err2 := os.Stat(lp); err2 == nil {
				return lp
			}
		}
	}
	return dbPath
}

// legacyProfileJSONNames returns the plaintext per-profile file names that
// must not survive once the profile's data lives in SQLite.
func legacyProfileJSONNames(profileName string) []string {
	return []string{
		fmt.Sprintf("nostr_%s.json", profileName),
		fmt.Sprintf("nostr_peers_%s.json", profileName),
		fmt.Sprintf("nostr_read_%s.json", profileName),
		fmt.Sprintf("nostr_deleted_%s.json", profileName),
		fmt.Sprintf("nostr_killlist_%s.json", profileName),
	}
}

// MigrateLegacyJSONDir imports any leftover plaintext per-profile JSON files
// found in dir (nostr_<p>.json & mirrors, secret_groups_<p>.json,
// left_secret_groups_<p>.json) into the matching nostr_<p>.db and removes them.
// OpenSQLiteDB is ref-counted, so profiles that are currently open are handled
// through the shared cached instance.
func MigrateLegacyJSONDir(dir, networkKey string) {
	names := make(map[string]bool)
	if matches, _ := filepath.Glob(filepath.Join(dir, "nostr_*.json")); len(matches) > 0 {
		for _, m := range matches {
			base := filepath.Base(m)
			name := strings.TrimSuffix(strings.TrimPrefix(base, "nostr_"), ".json")
			if name == "" || isNonProfileConfigFile(base, name) {
				continue
			}
			names[name] = true
		}
	}
	for _, pat := range []string{"secret_groups_*.json", "left_secret_groups_*.json"} {
		matches, _ := filepath.Glob(filepath.Join(dir, pat))
		for _, m := range matches {
			b := filepath.Base(m)
			if strings.HasPrefix(b, "left_") && pat == "secret_groups_*.json" {
				continue
			}
			name := strings.TrimSuffix(b, ".json")
			name = strings.TrimPrefix(name, "left_")
			name = strings.TrimPrefix(name, "secret_groups_")
			if name != "" {
				names[name] = true
			}
		}
	}

	for name := range names {
		dbPath := filepath.Join(dir, fmt.Sprintf("nostr_%s.db", name))
		if !fileExists(dbPath) {
			if lp := filepath.Join(dir, fmt.Sprintf("nostr_%s.db", strings.ToLower(name))); fileExists(lp) {
				dbPath = lp
			} else if netDB := filepath.Join(dir, "networks", models.BBS_NETWORK_TAG, fmt.Sprintf("nostr_%s.db", name)); fileExists(netDB) {
				dbPath = netDB
			} else if netDBLower := filepath.Join(dir, "networks", models.BBS_NETWORK_TAG, fmt.Sprintf("nostr_%s.db", strings.ToLower(name))); fileExists(netDBLower) {
				dbPath = netDBLower
			} else {
				// No DB yet: only create one if a legacy identity exists to move into it.
				data, rErr := os.ReadFile(filepath.Join(dir, fmt.Sprintf("nostr_%s.json", name)))
				if rErr != nil {
					continue
				}
				var cfg models.ProfileConfig
				if json.Unmarshal(data, &cfg) != nil || cfg.PrivHex == "" {
					continue
				}
			}
		}

		hadIdentityJSON := fileExists(filepath.Join(dir, fmt.Sprintf("nostr_%s.json", name)))
		hadSecretGroupJSON := fileExists(filepath.Join(dir, fmt.Sprintf("secret_groups_%s.json", name))) ||
			fileExists(filepath.Join(dir, fmt.Sprintf("left_secret_groups_%s.json", name)))

		sdb, err := OpenSQLiteDB(dbPath)
		if err != nil || sdb == nil {
			continue
		}
		_ = sdb.MigrateFromJSONFiles(name, networkKey, dir)
		if sdb.hasExactProfileConfig(name) {
			for _, n := range legacyProfileJSONNames(name) {
				removeLegacyFile(filepath.Join(dir, n))
			}
		}
		migratedSG := migrateLegacySecretGroupFiles(sdb, dir, name)
		if (hadIdentityJSON && sdb.hasExactProfileConfig(name)) || (hadSecretGroupJSON && migratedSG) {
			RecordSecurityUpgradeNotice(fmt.Sprintf("Security upgrade completed: unencrypted private keys and secret groups for profile '%s' were migrated to encrypted database storage and plaintext files were safely removed.", name))
		}
		_ = sdb.Close()
	}
}

// defaultNetProfileDir returns the default-network directory for the current base.
func defaultNetProfileDir() string {
	return filepath.Join(getBaseDataDir(), "networks", models.BBS_NETWORK_TAG)
}

// mutateDefaultNetSavedNetworks applies mutate to the SavedNetworks list stored
// for profileName in the DEFAULT network (encrypted DB, plus any still-present
// legacy JSON). It is a no-op when callerDataDir already is the default network.
func mutateDefaultNetSavedNetworks(profileName, callerDataDir string, mutate func(models.SavedNetworkList) models.SavedNetworkList) {
	defDir := defaultNetProfileDir()
	if absA, errA := filepath.Abs(defDir); errA == nil {
		if absB, errB := filepath.Abs(callerDataDir); errB == nil && absA == absB {
			return
		}
	}

	// 1. Encrypted default-network profile DB
	dbPath := ResolveProfileDBPath(defDir, profileName)
	if fileExists(dbPath) {
		if sdb, err := OpenSQLiteDB(dbPath); err == nil && sdb != nil {
			if sdb.hasExactProfileConfig(profileName) {
				if cfg, _ := sdb.LoadProfileConfig(profileName); cfg != nil {
					cfg.SavedNetworks = mutate(cfg.SavedNetworks)
					_ = sdb.SaveProfileConfig(*cfg, profileName)
				}
			}
			_ = sdb.Close()
		}
	}

	// 2. Legacy JSON (only updated if it still exists; never created)
	cfgPath := filepath.Join(defDir, fmt.Sprintf("nostr_%s.json", profileName))
	if data, err := os.ReadFile(cfgPath); err == nil {
		var defCfg models.ProfileConfig
		if json.Unmarshal(data, &defCfg) == nil {
			defCfg.SavedNetworks = mutate(defCfg.SavedNetworks)
			if d, err := json.MarshalIndent(defCfg, "", "  "); err == nil {
				_ = os.WriteFile(cfgPath, d, 0600)
			}
		}
	}
}

// loadDefaultNetSavedNetworks returns SavedNetworks for profileName from the
// default network (encrypted DB first, legacy JSON as fallback).
func loadDefaultNetSavedNetworks(profileName, callerDataDir string) models.SavedNetworkList {
	defDir := defaultNetProfileDir()
	if absA, errA := filepath.Abs(defDir); errA == nil {
		if absB, errB := filepath.Abs(callerDataDir); errB == nil && absA == absB {
			return nil
		}
	}
	dbPath := ResolveProfileDBPath(defDir, profileName)
	if fileExists(dbPath) {
		if sdb, err := OpenSQLiteDB(dbPath); err == nil && sdb != nil {
			var nets models.SavedNetworkList
			if sdb.hasExactProfileConfig(profileName) {
				if cfg, _ := sdb.LoadProfileConfig(profileName); cfg != nil {
					nets = cfg.SavedNetworks
				}
			}
			_ = sdb.Close()
			if len(nets) > 0 {
				return nets
			}
		}
	}
	if d, err := os.ReadFile(filepath.Join(defDir, fmt.Sprintf("nostr_%s.json", profileName))); err == nil {
		var defCfg models.ProfileConfig
		if json.Unmarshal(d, &defCfg) == nil {
			return defCfg.SavedNetworks
		}
	}
	return nil
}

// purgeLegacyPlaintextFiles removes the per-profile plaintext JSON mirrors once
// the profile identity is safely stored in the encrypted database. All Load*
// functions import legacy data into SQLite before this runs.
func (ps *ProfileStorage) purgeLegacyPlaintextFiles() {
	if ps == nil || ps.DB == nil || !ps.DB.IsOpen() || !ps.DB.hasExactProfileConfig(ps.ProfileName) {
		return
	}
	hadPlaintextConfig := fileExists(ps.ConfigPath)
	for _, p := range []string{ps.ConfigPath, ps.PeersPath, ps.ReadPath, ps.DeletedPath, ps.KillListPath} {
		removeLegacyFile(p)
	}
	if hadPlaintextConfig {
		RecordSecurityUpgradeNotice(fmt.Sprintf("Security upgrade completed: unencrypted private keys and data for profile '%s' were migrated to encrypted database storage and plaintext files were safely removed.", ps.ProfileName))
	}
}

// destHasEncryptedIdentity reports whether dir already holds an encrypted
// profile DB with a private key for profileName.
func destHasEncryptedIdentity(dir, profileName string) bool {
	dbPath := filepath.Join(dir, fmt.Sprintf("nostr_%s.db", profileName))
	if !fileExists(dbPath) {
		return false
	}
	sdb, err := OpenSQLiteDB(dbPath)
	if err != nil || sdb == nil {
		return false
	}
	defer sdb.Close()
	return sdb.hasExactProfileConfig(profileName)
}

// SeedProfileIdentity stores cfg as the identity of profileName inside the
// encrypted DB at dbPath, unless that DB already holds an identity for the
// profile (an existing identity is never overwritten). It returns an error
// only if the encrypted DB could not be used at all, in which case callers
// may fall back to legacy plaintext storage.
func SeedProfileIdentity(dbPath, profileName string, cfg models.ProfileConfig) error {
	sdb, err := OpenSQLiteDB(dbPath)
	if err != nil {
		return err
	}
	if sdb == nil {
		return fmt.Errorf("encrypted profile DB unavailable: %s", filepath.Base(dbPath))
	}
	defer sdb.Close()
	if sdb.hasExactProfileConfig(profileName) {
		return nil
	}
	return sdb.SaveProfileConfig(cfg, profileName)
}

// insertSecretGroupIfAbsent stores an encrypted group blob only if no row for
// (profile, group) exists yet (case-insensitive profile match) — safe to run concurrently with a live manager.
func (s *SQLiteDB) insertSecretGroupIfAbsent(profileName, groupID, groupJSON string) error {
	if s == nil || groupID == "" {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db == nil {
		return fmt.Errorf("database is closed")
	}
	var exists int
	if err := s.db.QueryRow(`SELECT 1 FROM secret_groups WHERE LOWER(profile_name) = LOWER(?) AND group_id = ? LIMIT 1`, profileName, groupID).Scan(&exists); err == nil {
		return nil
	}
	_, err := s.db.Exec(`INSERT OR IGNORE INTO secret_groups (profile_name, group_id, group_json, updated_at) VALUES (?, ?, ?, ?)`,
		profileName, groupID, s.encrypt(groupJSON), time.Now().Unix())
	return err
}

// insertLeftSecretGroupIfAbsent stores a left-group tombstone if absent (case-insensitive profile match).
func (s *SQLiteDB) insertLeftSecretGroupIfAbsent(profileName, groupID string, leftAt int64) error {
	if s == nil || groupID == "" {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db == nil {
		return fmt.Errorf("database is closed")
	}
	var exists int
	if err := s.db.QueryRow(`SELECT 1 FROM left_secret_groups WHERE LOWER(profile_name) = LOWER(?) AND group_id = ? LIMIT 1`, profileName, groupID).Scan(&exists); err == nil {
		return nil
	}
	_, err := s.db.Exec(`INSERT OR IGNORE INTO left_secret_groups (profile_name, group_id, left_at) VALUES (?, ?, ?)`, profileName, groupID, leftAt)
	return err
}

// migrateLegacySecretGroupFiles imports secret_groups_<p>.json and
// left_secret_groups_<p>.json from dir into sdb (insert-only), verifies persistence,
// and zeroizes+deletes the plaintext files. Returns true if any file was migrated.
func migrateLegacySecretGroupFiles(sdb *SQLiteDB, dir, profileName string) bool {
	if sdb == nil || !sdb.IsOpen() || dir == "" || profileName == "" {
		return false
	}
	migratedAny := false
	sgPath := filepath.Join(dir, fmt.Sprintf("secret_groups_%s.json", profileName))
	if data, err := os.ReadFile(sgPath); err == nil {
		var raw []json.RawMessage
		if json.Unmarshal(data, &raw) == nil {
			ok := true
			expectedIDs := make([]string, 0, len(raw))
			for _, r := range raw {
				var head struct {
					ID     string `json:"id"`
					Secret string `json:"master_secret_hex"`
				}
				if json.Unmarshal(r, &head) != nil || head.ID == "" || head.Secret == "" {
					continue
				}
				if err := sdb.insertSecretGroupIfAbsent(profileName, head.ID, string(r)); err != nil {
					ok = false
				} else {
					expectedIDs = append(expectedIDs, head.ID)
				}
			}
			if ok && len(expectedIDs) > 0 {
				loaded, lErr := sdb.LoadSecretGroupsJSON(profileName)
				if lErr != nil {
					ok = false
				} else {
					for _, id := range expectedIDs {
						if _, exists := loaded[id]; !exists {
							ok = false
							break
						}
					}
				}
			}
			if ok {
				removeLegacyFile(sgPath)
				migratedAny = true
			}
		}
	}
	lsPath := filepath.Join(dir, fmt.Sprintf("left_secret_groups_%s.json", profileName))
	if data, err := os.ReadFile(lsPath); err == nil {
		left := make(map[string]int64)
		if json.Unmarshal(data, &left) == nil {
			ok := true
			for gid, at := range left {
				if err := sdb.insertLeftSecretGroupIfAbsent(profileName, gid, at); err != nil {
					ok = false
				}
			}
			if ok {
				removeLegacyFile(lsPath)
				migratedAny = true
			}
		}
	}
	return migratedAny
}

var purgeLegacyMu sync.Mutex

// PurgeLegacyPlaintextSecrets sweeps the root baseDir and every network directory
// under baseDir, importing leftover plaintext per-profile JSON (identity, peers,
// read state, kill list, secret groups) into the matching encrypted profile DB and
// zeroizing+deleting the plaintext files. Call it only once the DB master key is set.
func PurgeLegacyPlaintextSecrets(baseDir string) {
	purgeLegacyMu.Lock()
	defer purgeLegacyMu.Unlock()

	if baseDir == "" {
		baseDir = getBaseDataDir()
	}
	MigrateLegacyJSONDir(baseDir, models.BBS_NETWORK_TAG)
	netDirs, _ := filepath.Glob(filepath.Join(baseDir, "networks", "*"))
	for _, nd := range netDirs {
		if fi, err := os.Stat(nd); err != nil || !fi.IsDir() {
			continue
		}
		MigrateLegacyJSONDir(nd, filepath.Base(nd))
	}
}

// MigrateLegacySecretGroupsForDB runs one-way secret-group JSON migration for
// an already-opened and unlocked profile SQLiteDB across its directory and baseDir.
func MigrateLegacySecretGroupsForDB(sdb *SQLiteDB, dbPath string) {
	if sdb == nil || !sdb.IsOpen() || dbPath == "" {
		return
	}
	base := filepath.Base(dbPath)
	if !strings.HasPrefix(base, "nostr_") || !strings.HasSuffix(base, ".db") {
		return
	}
	profileName := strings.TrimSuffix(strings.TrimPrefix(base, "nostr_"), ".db")
	if profileName == "" || isNonProfileConfigFile("nostr_"+profileName+".json", profileName) {
		return
	}
	dbDir := filepath.Dir(dbPath)
	baseDir := getBaseDataDir()
	dirs := []string{dbDir}
	if baseDir != "" && baseDir != dbDir {
		dirs = append(dirs, baseDir)
	}
	for _, d := range dirs {
		if migrateLegacySecretGroupFiles(sdb, d, profileName) {
			RecordSecurityUpgradeNotice(fmt.Sprintf("Security upgrade completed: unencrypted private keys and secret groups for profile '%s' were migrated to encrypted database storage and plaintext files were safely removed.", profileName))
		}
	}
}
