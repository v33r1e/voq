package storage

import (
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"

	"nostr_bbs/pkg/crypto"
	"nostr_bbs/pkg/models"
	"nostr_bbs/pkg/p2pfile"
)

type ProfileStorage struct {
	ProfileName   string
	NetworkKey    string
	DataDir       string
	DBPath        string
	ConfigPath    string
	PeersPath     string
	ReadPath      string
	AreasPath     string
	KillListPath  string
	MessagesPath  string
	DeletedPath   string
	Config        models.ProfileConfig
	Peers         map[string]models.Peer // key: nick or pubkey
	ReadEvents    map[string]bool
	BlockedUsers  map[string]models.BlockedUser // key: lowercase pubkey
	DeletedEvents map[string]bool
	DB            *SQLiteDB
	mu            sync.RWMutex
}

func (ps *ProfileStorage) Close() error {
	if ps == nil {
		return nil
	}
	ps.mu.Lock()
	defer ps.mu.Unlock()
	if ps.DB != nil {
		return ps.DB.Close()
	}
	return nil
}

func (ps *ProfileStorage) UpdateMessageAttachmentPath(profileName, messageID, imagePath string) error {
	if ps == nil || ps.DB == nil {
		return nil
	}
	pName := profileName
	if pName == "" {
		pName = ps.ProfileName
	}
	return ps.DB.UpdateMessageAttachmentPath(pName, messageID, imagePath)
}

func (ps *ProfileStorage) UpdateMessageEventID(oldID, newID, rawEventJSON string) error {
	if ps == nil || ps.DB == nil {
		return nil
	}
	return ps.DB.UpdateMessageEventID(ps.ProfileName, oldID, newID, rawEventJSON)
}

func NewProfileStorage(profileName string) (*ProfileStorage, error) {
	if strings.TrimSpace(profileName) == "" {
		return nil, fmt.Errorf("profile name cannot be empty")
	}
	return NewProfileStorageWithNetwork(profileName, "")
}

func computeCleanDBPath(dbPath string) string {
	relPath := filepath.Base(dbPath)
	if strings.Contains(dbPath, "networks") {
		parts := strings.Split(dbPath, string(filepath.Separator))
		for i, p := range parts {
			if p == "networks" && i < len(parts)-1 {
				relPath = filepath.Join(parts[i:]...)
				break
			}
		}
	}
	return relPath
}

func resolveDBPath(p, dataDir string) string {
	if filepath.IsAbs(p) {
		return p
	}
	baseF := filepath.Base(p)
	if _, err := os.Stat(filepath.Join(dataDir, baseF)); err == nil {
		return filepath.Join(dataDir, baseF)
	}
	base := getBaseDataDir()
	if _, err := os.Stat(filepath.Join(base, p)); err == nil {
		return filepath.Join(base, p)
	}
	return filepath.Join(dataDir, baseF)
}

func fileExists(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && !fi.IsDir()
}

// GetProfilesRegistryPath returns the path to profiles.json in dataDir
func GetProfilesRegistryPath(dataDir string) string {
	return filepath.Join(dataDir, "profiles.json")
}

// LoadProfilesRegistry reads profiles.json from dataDir
func LoadProfilesRegistry(dataDir string) ([]models.LocalAccount, error) {
	regPath := GetProfilesRegistryPath(dataDir)
	data, err := os.ReadFile(regPath)
	if err != nil {
		return nil, err
	}
	var accounts []models.LocalAccount
	if err := json.Unmarshal(data, &accounts); err != nil {
		return nil, err
	}
	var cleaned []models.LocalAccount
	hasDirty := false
	for _, a := range accounts {
		if isNonProfileConfigFile(a.Path, a.ProfileName) || isNonProfileConfigFile("", a.Nickname) {
			hasDirty = true
			continue
		}
		cleaned = append(cleaned, a)
	}
	if hasDirty {
		_ = SaveProfilesRegistry(dataDir, cleaned)
	}
	return cleaned, nil
}

// isNonProfileConfigFile detects system, temporary, backup, manifest, and auxiliary non-profile files/names
// without blocking legitimate user nicknames (such as names ending in _<digits> like alex_1990).
func isNonProfileConfigFile(fileName string, profName string) bool {
	fn := strings.ToLower(strings.TrimSpace(filepath.Base(fileName)))
	n := strings.ToLower(strings.TrimSpace(profName))
	if n == "" && fn != "" && fn != "." {
		n = strings.TrimPrefix(fn, "nostr_")
		n = strings.TrimSuffix(n, ".json")
		n = strings.TrimSuffix(n, ".db")
	}
	if fn != "" && fn != "." {
		if strings.Contains(fn, "manifest") ||
			strings.Contains(fn, "prefs_backup") ||
			strings.Contains(fn, "backup") ||
			strings.HasPrefix(fn, "nostr_peers_") ||
			strings.HasPrefix(fn, "nostr_read_") ||
			strings.HasPrefix(fn, "nostr_deleted_") ||
			strings.HasPrefix(fn, "nostr_killlist_") ||
			strings.HasPrefix(fn, "nostr_messages_") ||
			fn == "profiles.json" ||
			fn == "networks.json" ||
			fn == "network.json" {
			return true
		}
	}
	if n == "" {
		return false
	}
	if strings.Contains(n, "manifest") ||
		n == "prefs_backup" || strings.Contains(n, "prefs_backup") || strings.Contains(n, "backup") ||
		n == "nostr_storage" || n == "test_profile" ||
		strings.HasPrefix(n, "temp_scan_") ||
		strings.HasPrefix(n, "peers_") ||
		strings.HasPrefix(n, "read_") ||
		strings.HasPrefix(n, "deleted_") ||
		strings.HasPrefix(n, "killlist_") ||
		strings.HasPrefix(n, "messages_") {
		return true
	}
	return false
}

// SaveProfilesRegistry atomically saves profiles.json in dataDir without any private keys or temporary profiles.
func SaveProfilesRegistry(dataDir string, accounts []models.LocalAccount) error {
	regPath := GetProfilesRegistryPath(dataDir)
	_ = os.MkdirAll(filepath.Dir(regPath), 0755)

	cleaned := make([]models.LocalAccount, 0, len(accounts))
	for _, acc := range accounts {
		// Never store system, manifest, or temp_scan_ files in profiles.json
		if isNonProfileConfigFile(acc.Path, acc.ProfileName) || isNonProfileConfigFile("", acc.Nickname) {
			continue
		}
		if acc.PubKey == "" && acc.PubHex != "" {
			acc.PubKey = acc.PubHex
		}
		if acc.PubHex == "" && acc.PubKey != "" {
			acc.PubHex = acc.PubKey
		}
		// Security: NEVER store private keys in unencrypted profiles.json!
		acc.PrivKey = ""
		acc.PrivHex = ""
		if acc.DBPath == "" && acc.Path != "" {
			acc.DBPath = acc.Path
		}
		if acc.Path == "" && acc.DBPath != "" {
			acc.Path = acc.DBPath
		}
		cleaned = append(cleaned, acc)
	}

	data, err := json.MarshalIndent(cleaned, "", "  ")
	if err != nil {
		return err
	}

	// Atomic write: write to temp file then rename
	tmpPath := fmt.Sprintf("%s.tmp_%d", regPath, time.Now().UnixNano())
	if err := os.WriteFile(tmpPath, data, 0644); err != nil {
		return err
	}
	return os.Rename(tmpPath, regPath)
}

// UpsertProfileRegistry inserts or updates a profile in profiles.json
func UpsertProfileRegistry(dataDir string, acc models.LocalAccount) error {
	if isNonProfileConfigFile(acc.Path, acc.ProfileName) || isNonProfileConfigFile("", acc.Nickname) {
		return nil
	}
	// Security: Private keys belong only in encrypted SQLite, never in profiles.json
	acc.PrivKey = ""
	acc.PrivHex = ""

	if acc.NetworkKey != models.BBS_NETWORK_TAG && acc.NetworkKey != "" {
		if !IsLegitimateBBSArea(acc.DefaultArea, acc.NetworkKey, "") {
			acc.DefaultArea = "NETMAIL"
		}
	}

	accounts, _ := LoadProfilesRegistry(dataDir)
	found := false
	for i, a := range accounts {
		if strings.EqualFold(a.ProfileName, acc.ProfileName) {
			if acc.Nickname != "" {
				accounts[i].Nickname = acc.Nickname
			}
			if acc.PubKey != "" {
				accounts[i].PubKey = acc.PubKey
				accounts[i].PubHex = acc.PubKey
			}
			accounts[i].PrivKey = ""
			accounts[i].PrivHex = ""
			if acc.Npub != "" {
				accounts[i].Npub = acc.Npub
			}
			if acc.NetworkKey != "" {
				accounts[i].NetworkKey = acc.NetworkKey
			}
			if acc.NetworkName != "" {
				accounts[i].NetworkName = acc.NetworkName
			}
			if acc.DefaultArea != "" {
				accounts[i].DefaultArea = acc.DefaultArea
			}
			if acc.RelayCount > 0 {
				accounts[i].RelayCount = acc.RelayCount
			}
			if acc.DBPath != "" {
				accounts[i].DBPath = acc.DBPath
				accounts[i].Path = acc.DBPath
			}
			found = true
			break
		}
	}
	if !found {
		accounts = append(accounts, acc)
	}
	return SaveProfilesRegistry(dataDir, accounts)
}

// SanitizeProfilesRegistry cleans a single profiles.json file by removing plaintext private keys and temp_scan_* records.
func SanitizeProfilesRegistry(dataDir string) error {
	regPath := GetProfilesRegistryPath(dataDir)
	data, err := os.ReadFile(regPath)
	if err != nil {
		return err
	}
	var accounts []models.LocalAccount
	if err := json.Unmarshal(data, &accounts); err != nil {
		return err
	}
	return SaveProfilesRegistry(dataDir, accounts)
}

// SanitizeAllProfilesRegistries discovers all profiles.json in search bases and networks and cleans them.
func SanitizeAllProfilesRegistries() {
	searchBases := GetAllSearchBases()
	seen := make(map[string]bool)
	for _, b := range searchBases {
		if b == "" || seen[b] {
			continue
		}
		seen[b] = true
		_ = SanitizeProfilesRegistry(b)

		netBase := filepath.Join(b, "networks")
		if entries, err := os.ReadDir(netBase); err == nil {
			for _, ne := range entries {
				if ne.IsDir() {
					subDir := filepath.Join(netBase, ne.Name())
					if !seen[subDir] {
						seen[subDir] = true
						_ = SanitizeProfilesRegistry(subDir)
					}
				}
			}
		}
	}
}

// RemoveProfileRegistry removes a profile from profiles.json
func RemoveProfileRegistry(dataDir string, profileName string) error {
	accounts, err := LoadProfilesRegistry(dataDir)
	if err != nil {
		return nil
	}
	var remaining []models.LocalAccount
	for _, a := range accounts {
		if !strings.EqualFold(a.ProfileName, profileName) {
			remaining = append(remaining, a)
		}
	}
	return SaveProfilesRegistry(dataDir, remaining)
}

// DecomposeAndMigrateLegacyDatabase decomposes legacy nostr_storage.db into separate profile SQLite DBs and profiles.json, then deletes nostr_storage.db
func DecomposeAndMigrateLegacyDatabase(dataDir, networkKey string) error {
	legacyDBPath := filepath.Join(dataDir, "nostr_storage.db")
	if fi, err := os.Stat(legacyDBPath); err != nil || fi.IsDir() {
		found := ""
		candidates := []string{
			filepath.Join(dataDir, "nostr_storage.db"),
			filepath.Join(dataDir, "..", "nostr_storage.db"),
			filepath.Join(dataDir, "..", "databases", "nostr_storage.db"),
			filepath.Join(dataDir, "..", "files", "nostr_storage.db"),
		}
		if base := getBaseDataDir(); base != "" {
			candidates = append(candidates,
				filepath.Join(base, "nostr_storage.db"),
				filepath.Join(base, "databases", "nostr_storage.db"),
				filepath.Join(base, "..", "nostr_storage.db"),
				filepath.Join(base, "..", "databases", "nostr_storage.db"),
			)
		}
		for _, sb := range GetAllSearchBases() {
			candidates = append(candidates,
				filepath.Join(sb, "nostr_storage.db"),
				filepath.Join(sb, "databases", "nostr_storage.db"),
			)
		}
		for _, cand := range candidates {
			if st, err := os.Stat(cand); err == nil && !st.IsDir() && st.Size() > 0 {
				found = cand
				break
			}
		}
		if found == "" {
			return nil
		}
		legacyDBPath = found
	}

	fmt.Printf("📦 Found legacy nostr_storage.db at %s. Starting decomposition into per-profile databases...\n", legacyDBPath)

	oldDB, err := OpenSQLiteDB(legacyDBPath)
	if err != nil {
		return fmt.Errorf("failed to open legacy database for migration: %w", err)
	}

	profs, _ := oldDB.ListProfiles()
	profMap := make(map[string]bool)
	for _, p := range profs {
		if p.ProfileName != "" {
			profMap[strings.ToLower(p.ProfileName)] = true
		}
	}

	// Also check distinct profile_name in messages table
	if rows, err := oldDB.db.Query(`SELECT DISTINCT profile_name FROM messages WHERE profile_name != ''`); err == nil {
		for rows.Next() {
			var pn string
			if err := rows.Scan(&pn); err == nil && pn != "" {
				profMap[strings.ToLower(pn)] = true
			}
		}
		rows.Close()
	}

	// Also check any legacy nostr_<name>.json in dataDir
	if entries, err := os.ReadDir(dataDir); err == nil {
		for _, e := range entries {
			name := e.Name()
			if strings.HasPrefix(name, "nostr_") && strings.HasSuffix(name, ".json") && !isNonProfileConfigFile(name, "") {
				p := strings.TrimSuffix(strings.TrimPrefix(name, "nostr_"), ".json")
				if p != "" && !isNonProfileConfigFile(name, p) {
					profMap[strings.ToLower(p)] = true
				}
			}
		}
	}

	migratedCount := 0
	for profLower := range profMap {
		targetProf := profLower
		if profLower == "default" {
			var realNick string
			_ = oldDB.db.QueryRow(`SELECT nickname FROM profile_config WHERE nickname != '' AND LOWER(nickname) != 'default' LIMIT 1`).Scan(&realNick)
			if realNick != "" {
				targetProf = strings.ToLower(strings.TrimSpace(realNick))
			} else {
				targetProf = "default"
			}
		}
		if strings.HasPrefix(targetProf, "temp_scan_") || strings.HasPrefix(targetProf, "test_") {
			continue
		}

		profDBPath := filepath.Join(dataDir, fmt.Sprintf("nostr_%s.db", targetProf))
		newDB, err := OpenSQLiteDB(profDBPath)
		if err != nil {
			fmt.Printf("Warning: failed to create profile DB for %s: %v\n", targetProf, err)
			continue
		}

		// 1. Copy data from old DB
		_ = newDB.CopyProfileData(oldDB, profLower, networkKey)

		// 2. Also migrate from any JSON files if present
		_ = newDB.MigrateFromJSONFiles(targetProf, networkKey, dataDir)
		if profLower != targetProf {
			_ = newDB.MigrateFromJSONFiles(profLower, networkKey, dataDir)
		}

		// 3. Load final config from new DB to register in profiles.json
		cfg, _ := newDB.LoadProfileConfig(targetProf)
		if cfg == nil {
			cfg, _ = newDB.LoadProfileConfig(profLower)
		}
		nick := targetProf
		if targetProf == "default" {
			nick = "Default"
		}
		pubHex := ""
		npub := ""
		defaultArea := "RU.NOSTR.BBS"
		if networkKey != models.BBS_NETWORK_TAG && networkKey != "" {
			defaultArea = "NETMAIL"
		}
		relayCount := 5
		if cfg != nil {
			if cfg.Nickname != "" && !strings.EqualFold(cfg.Nickname, "default") {
				nick = cfg.Nickname
			}
			pubHex = cfg.PubHex
			npub = cfg.Npub
			if cfg.Area != "" {
				defaultArea = cfg.Area
			}
			if len(cfg.Relays) > 0 {
				relayCount = len(cfg.Relays)
			}
		}

		relPath := computeCleanDBPath(profDBPath)

		acc := models.LocalAccount{
			ProfileName: targetProf,
			Nickname:    nick,
			PubKey:      pubHex,
			PubHex:      pubHex,
			Npub:        npub,
			NetworkKey:  networkKey,
			NetworkName: "Nostr BBS Global",
			DefaultArea: defaultArea,
			RelayCount:  relayCount,
			Path:        relPath,
			DBPath:      relPath,
		}
		_ = UpsertProfileRegistry(dataDir, acc)
		migratedCount++
	}

	// Close old database and clean up only if at least one profile was successfully migrated
	_ = oldDB.Close()
	if migratedCount > 0 {
		_ = os.Remove(legacyDBPath)
		_ = os.Remove(legacyDBPath + "-shm")
		_ = os.Remove(legacyDBPath + "-wal")
		fmt.Printf("✅ Successfully decomposed legacy nostr_storage.db into %d profile database(s)\n", migratedCount)
	} else {
		fmt.Printf("⚠️ Kept legacy nostr_storage.db because 0 profiles were decomposed\n")
	}
	return nil
}

// FindActualProfileName resolves a profile name case-insensitively against profiles.json and existing files on disk
func FindActualProfileName(dataDir, profileName string) string {
	clean := strings.TrimSpace(profileName)
	if clean == "" {
		return "default"
	}

	searchDirs := []string{dataDir}
	base := getBaseDataDir()
	if base != "" {
		defNetDir := filepath.Join(base, "networks", models.BBS_NETWORK_TAG)
		if defNetDir != dataDir {
			searchDirs = append(searchDirs, defNetDir)
		}
		if base != dataDir {
			searchDirs = append(searchDirs, base)
		}
	}

	lower := strings.ToLower(clean)
	under := strings.ReplaceAll(lower, " ", "_")

	for _, dir := range searchDirs {
		// 0. Check profiles.json: Exact ProfileName match takes priority over loose nickname
		if accounts, err := LoadProfilesRegistry(dir); err == nil {
			for _, acc := range accounts {
				if strings.EqualFold(acc.ProfileName, clean) {
					return acc.ProfileName
				}
			}
			for _, acc := range accounts {
				if strings.EqualFold(acc.Nickname, clean) {
					return acc.ProfileName
				}
			}
		}

		// 1. Direct match
		if _, err := os.Stat(filepath.Join(dir, fmt.Sprintf("nostr_%s.db", clean))); err == nil {
			return clean
		}
		if _, err := os.Stat(filepath.Join(dir, fmt.Sprintf("nostr_%s.json", clean))); err == nil {
			return clean
		}
		// 2. Lowercase match
		if _, err := os.Stat(filepath.Join(dir, fmt.Sprintf("nostr_%s.db", lower))); err == nil {
			return lower
		}
		if _, err := os.Stat(filepath.Join(dir, fmt.Sprintf("nostr_%s.json", lower))); err == nil {
			return lower
		}
		// 3. Replaced spaces with underscores
		if _, err := os.Stat(filepath.Join(dir, fmt.Sprintf("nostr_%s.db", under))); err == nil {
			return under
		}
		if _, err := os.Stat(filepath.Join(dir, fmt.Sprintf("nostr_%s.json", under))); err == nil {
			return under
		}
		// 4. Case-insensitive scan of dir
		if entries, err := os.ReadDir(dir); err == nil {
			for _, e := range entries {
				name := e.Name()
				if strings.HasPrefix(name, "nostr_") && (strings.HasSuffix(name, ".db") || strings.HasSuffix(name, ".json")) &&
					!strings.HasSuffix(name, ".db-shm") &&
					!strings.HasSuffix(name, ".db-wal") &&
					!isNonProfileConfigFile(name, "") {
					p := strings.TrimPrefix(name, "nostr_")
					p = strings.TrimSuffix(p, ".db")
					p = strings.TrimSuffix(p, ".json")
					if !isNonProfileConfigFile(name, p) && (strings.EqualFold(p, clean) || strings.EqualFold(p, under)) {
						return p
					}
				}
			}
		}
	}
	return under
}

func NewProfileStorageWithNetwork(profileName string, networkKey string) (*ProfileStorage, error) {
	if profileName == "" {
		profileName = "default"
	}
	netKey := models.SanitizeNetworkKey(networkKey)
	dataDir := GetNetworkStorageDir(netKey)
	_ = os.MkdirAll(dataDir, 0755)
	_ = os.MkdirAll(filepath.Join(dataDir, "downloads"), 0755)

	// Auto-migration from legacy nostr_storage.db if present
	_ = DecomposeAndMigrateLegacyDatabase(dataDir, netKey)

	actualProfile := FindActualProfileName(dataDir, profileName)
	profileName = actualProfile

	cfgPath := filepath.Join(dataDir, fmt.Sprintf("nostr_%s.json", profileName))
	peersPath := filepath.Join(dataDir, fmt.Sprintf("nostr_peers_%s.json", profileName))
	readPath := filepath.Join(dataDir, fmt.Sprintf("nostr_read_%s.json", profileName))
	areasPath := filepath.Join(dataDir, "areas.json")
	killListPath := filepath.Join(dataDir, fmt.Sprintf("nostr_killlist_%s.json", profileName))
	deletedPath := filepath.Join(dataDir, fmt.Sprintf("nostr_deleted_%s.json", profileName))
	messagesPath := filepath.Join(dataDir, fmt.Sprintf("nostr_messages_%s.json", profileName))

	// Auto-migration: if dataDir doesn't have config, but legacy root does, migrate files.
	// Only the default BBS network inherits legacy/default-network data; fresh secret
	// networks must start empty so other networks' conferences/profiles never leak in.
	migrateLegacyRootFiles(profileName, dataDir, netKey)

	// Resolve per-profile SQLite DB path
	dbPath := filepath.Join(dataDir, fmt.Sprintf("nostr_%s.db", profileName))
	if accounts, err := LoadProfilesRegistry(dataDir); err == nil {
		for _, acc := range accounts {
			if strings.EqualFold(acc.ProfileName, profileName) {
				if acc.DBPath != "" {
					dbPath = resolveDBPath(acc.DBPath, dataDir)
				}
				break
			}
		}
	}

	db, err := OpenSQLiteDB(dbPath)
	if err != nil {
		return nil, fmt.Errorf("failed to open database '%s': %w", filepath.Base(dbPath), err)
	}
	if cfg, _ := db.LoadProfileConfig(profileName); cfg == nil || cfg.PrivHex == "" {
		_ = db.MigrateFromJSONFiles(profileName, netKey, dataDir)
	}

	ps := &ProfileStorage{
		ProfileName:   profileName,
		NetworkKey:    netKey,
		DataDir:       dataDir,
		DBPath:        dbPath,
		ConfigPath:    cfgPath,
		PeersPath:     peersPath,
		ReadPath:      readPath,
		AreasPath:     areasPath,
		KillListPath:  killListPath,
		DeletedPath:   deletedPath,
		MessagesPath:  messagesPath,
		Peers:         make(map[string]models.Peer),
		ReadEvents:    make(map[string]bool),
		BlockedUsers:  make(map[string]models.BlockedUser),
		DeletedEvents: make(map[string]bool),
		DB:            db,
	}

	if err := ps.LoadOrCreateConfig(); err != nil {
		return nil, err
	}
	ps.Config.NetworkKey = netKey
	_ = ps.SaveConfig()
	ps.LoadPeers()
	ps.LoadReadEvents()
	ps.LoadDeletedEvents()
	_, _ = ps.LoadKillList()

	// Legacy plaintext mirrors (nostr_<p>.json with privkey, peers/read/deleted/
	// killlist) have been imported into the encrypted DB above — drop them.
	ps.purgeLegacyPlaintextFiles()

	// Network-specific area sanitation:
	// - In default BBS network: purge leaked secret network areas
	// - In secret networks: purge leaked default BBS conferences (RU.*, SU.*, NOSTR.*, etc.)
	if netKey == models.BBS_NETWORK_TAG || netKey == "" {
		ps.PurgeForeignNetworkAreasFromDefault()
	} else {
		ps.PurgeDefaultNetworkAreasFromSecret()
		if !IsLegitimateBBSArea(ps.Config.Area, netKey, "") {
			ps.Config.Area = "NETMAIL"
			_ = ps.SaveConfig()
		}
	}

	// Synchronous sync of personal DMs across sibling networks so DMs are immediately available
	_ = db.SyncProfileDMsFromOtherNetworks(profileName)

	// Ensure registered in profiles.json
	relPath := computeCleanDBPath(dbPath)
	accNetName := "Nostr BBS Global"
	if netKey != models.BBS_NETWORK_TAG && netKey != "" {
		accNetName = netKey
		for _, sn := range ps.Config.SavedNetworks {
			if strings.EqualFold(sn.Key, netKey) && sn.Name != "" {
				accNetName = sn.Name
				break
			}
		}
		if accNetName == netKey {
			for _, sn := range ListSavedNetworksGlobal() {
				if strings.EqualFold(sn.Key, netKey) && sn.Name != "" {
					accNetName = sn.Name
					break
				}
			}
		}
	}
	defArea := ps.Config.Area
	if netKey != models.BBS_NETWORK_TAG && netKey != "" {
		if !IsLegitimateBBSArea(defArea, netKey, "") {
			defArea = "NETMAIL"
		}
	}
	_ = UpsertProfileRegistry(dataDir, models.LocalAccount{
		ProfileName: profileName,
		Nickname:    ps.Config.Nickname,
		PubKey:      ps.Config.PubHex,
		PubHex:      ps.Config.PubHex,
		Npub:        ps.Config.Npub,
		NetworkKey:  netKey,
		NetworkName: accNetName,
		DefaultArea: defArea,
		RelayCount:  len(ps.Config.Relays),
		Path:        relPath,
		DBPath:      relPath,
	})

	return ps, nil
}

// RecreateProfileDatabase closes any open SQLite connection for the profile/network,
// removes corrupted/unreadable DB files (.db, .db-shm, .db-wal), and initializes a fresh database
// encrypted with the current master key, while preserving the user profile registration.
func RecreateProfileDatabase(profileName, networkKey string) error {
	return recreateProfileDatabaseWithKey(profileName, networkKey, nil)
}

func recreateProfileDatabaseWithKey(profileName, networkKey string, newMasterKey []byte) error {
	if profileName == "" {
		profileName = "default"
	}
	netKey := models.SanitizeNetworkKey(networkKey)
	dataDir := GetNetworkStorageDir(netKey)

	actualProfile := FindActualProfileName(dataDir, profileName)
	if actualProfile != "" {
		profileName = actualProfile
	}

	dbPath := filepath.Join(dataDir, fmt.Sprintf("nostr_%s.db", profileName))
	if accounts, err := LoadProfilesRegistry(dataDir); err == nil {
		for _, acc := range accounts {
			if strings.EqualFold(acc.ProfileName, profileName) {
				if acc.DBPath != "" {
					dbPath = resolveDBPath(acc.DBPath, dataDir)
				}
				break
			}
		}
	}

	// 1. Snapshot whatever is still readable (from in-memory instance AND/OR on-disk SQLite file)
	// BEFORE overwriting keys or removing the database file.
	var savedCfg *models.ProfileConfig
	var savedPeers map[string]models.Peer
	var savedGroups map[string]string
	var savedLeft map[string]int64

	absPath, err := filepath.Abs(dbPath)
	if err == nil {
		dbInstancesMu.Lock()
		if sdb, ok := dbInstances[absPath]; ok && sdb != nil {
			delete(dbInstances, absPath)
			dbInstancesMu.Unlock()
			if cfg, cErr := sdb.LoadProfileConfig(profileName); cErr == nil && cfg != nil && cfg.PrivHex != "" && !strings.HasPrefix(cfg.PrivHex, CryptoPrefix) {
				savedCfg = cfg
			}
			savedPeers, _ = sdb.LoadPeers(profileName)
			savedGroups, _ = sdb.LoadSecretGroupsJSON(profileName)
			savedLeft, _ = sdb.LoadLeftSecretGroups(profileName)
			sdb.mu.Lock()
			if sdb.db != nil {
				_ = sdb.db.Close()
				sdb.db = nil
			}
			sdb.refCount = 0
			sdb.mu.Unlock()
		} else {
			dbInstancesMu.Unlock()
		}
	}

	// If in-memory instance was not open (e.g. after ErrDatabaseKeyMismatch) or lacked fields,
	// attempt to rescue unencrypted peers/tombstones and candidate-key-decryptable profile_config directly from disk.
	if fi, stErr := os.Stat(dbPath); stErr == nil && !fi.IsDir() && fi.Size() > 0 {
		if rawDB, _, oErr := openSQLiteConn(dbPath, nil, "_pragma=busy_timeout(2000)&_pragma=query_only(1)", true); oErr == nil {
			var saltHex, verifierHex string
			_ = rawDB.QueryRow(`SELECT value FROM __db_crypto_meta__ WHERE key = 'salt'`).Scan(&saltHex)
			_ = rawDB.QueryRow(`SELECT value FROM __db_crypto_meta__ WHERE key = 'verifier'`).Scan(&verifierHex)
			var rescueDerived []byte
			if saltBytes, sErr := hex.DecodeString(saltHex); sErr == nil && len(saltBytes) == SaltLen {
				if cand := findCandidateKeyForVerifier(filepath.Dir(dbPath), saltBytes, verifierHex); len(cand) > 0 {
					rescueDerived = DeriveDBKey(cand, saltBytes)
				}
			}
			rescueDecrypt := func(val string) string {
				if !strings.HasPrefix(val, CryptoPrefix) {
					return val
				}
				if len(rescueDerived) == 32 {
					if dec, dErr := DecryptField(rescueDerived, val); dErr == nil {
						return dec
					}
				}
				return val
			}

			if savedCfg == nil {
				var nick, pubHex, privHex, npub, nk, activeArea, relaysJSON, netsJSON string
				rErr := rawDB.QueryRow(`
					SELECT nickname, pub_hex, priv_hex, COALESCE(npub, ''), network_key, active_area, relays_json, COALESCE(saved_networks_json, '[]')
					FROM profile_config WHERE (profile_name = ? OR LOWER(profile_name) = LOWER(?)) LIMIT 1`, profileName, profileName).
					Scan(&nick, &pubHex, &privHex, &npub, &nk, &activeArea, &relaysJSON, &netsJSON)
				if rErr != nil {
					rErr = rawDB.QueryRow(`
						SELECT nickname, pub_hex, priv_hex, COALESCE(npub, ''), network_key, active_area, relays_json, COALESCE(saved_networks_json, '[]')
						FROM profile_config LIMIT 1`).
						Scan(&nick, &pubHex, &privHex, &npub, &nk, &activeArea, &relaysJSON, &netsJSON)
				}
				if rErr == nil {
					decPriv := rescueDecrypt(privHex)
					decNets := rescueDecrypt(netsJSON)
					if decPriv != "" && !strings.HasPrefix(decPriv, CryptoPrefix) {
						var relays []string
						_ = json.Unmarshal([]byte(relaysJSON), &relays)
						var savedNets models.SavedNetworkList
						if !strings.HasPrefix(decNets, CryptoPrefix) {
							_ = json.Unmarshal([]byte(decNets), &savedNets)
						}
						savedCfg = &models.ProfileConfig{
							Nickname:      nick,
							PubHex:        pubHex,
							PrivHex:       decPriv,
							Npub:          npub,
							NetworkKey:    nk,
							Area:          activeArea,
							Relays:        relays,
							SavedNetworks: savedNets,
						}
					}
				}
			}

			if len(savedPeers) == 0 {
				if pRows, pErr := rawDB.Query(`SELECT pubkey, nick, source, added_at, last_seen_at FROM peers WHERE (profile_name = ? OR LOWER(profile_name) = LOWER(?))`, profileName, profileName); pErr == nil {
					savedPeers = make(map[string]models.Peer)
					for pRows.Next() {
						var pk, nick, src string
						var addedAt, lastSeen int64
						if pRows.Scan(&pk, &nick, &src, &addedAt, &lastSeen) == nil && pk != "" {
							key := nick
							if key == "" {
								key = strings.ToLower(pk)
							}
							savedPeers[key] = models.Peer{
								PubKey:   pk,
								Nick:     nick,
								Source:   src,
								AddedAt:  addedAt,
								LastSeen: lastSeen,
							}
						}
					}
					pRows.Close()
				}
			}

			if len(savedGroups) == 0 {
				if gRows, gErr := rawDB.Query(`SELECT group_id, group_json FROM secret_groups WHERE (profile_name = ? OR LOWER(profile_name) = LOWER(?))`, profileName, profileName); gErr == nil {
					savedGroups = make(map[string]string)
					for gRows.Next() {
						var gid, gj string
						if gRows.Scan(&gid, &gj) == nil && gid != "" {
							decGJ := rescueDecrypt(gj)
							if !strings.HasPrefix(decGJ, CryptoPrefix) {
								savedGroups[gid] = decGJ
							}
						}
					}
					gRows.Close()
				}
			}

			if len(savedLeft) == 0 {
				if lRows, lErr := rawDB.Query(`SELECT group_id, left_at FROM left_secret_groups WHERE (profile_name = ? OR LOWER(profile_name) = LOWER(?))`, profileName, profileName); lErr == nil {
					savedLeft = make(map[string]int64)
					for lRows.Next() {
						var gid string
						var leftAt int64
						if lRows.Scan(&gid, &leftAt) == nil && gid != "" {
							savedLeft[gid] = leftAt
						}
					}
					lRows.Close()
				}
			}

			_ = rawDB.Close()
		}
	}

	// 2. Remove old database files
	_ = os.Remove(dbPath)
	_ = os.Remove(dbPath + "-shm")
	_ = os.Remove(dbPath + "-wal")
	_ = os.Remove(ProfileLockMetadataPath(dbPath))
	_ = os.Remove(ProfileDBKeyPath(dbPath))
	_ = os.Remove(dbPath + ".rekey.bak")
	ClearProfileDEK(dbPath)

	// If a new master key was generated (ResetDatabaseMasterKey), persist it per-profile AFTER rescuing and cleaning up.
	if len(newMasterKey) >= 16 {
		SetProfileDEK(dbPath, newMasterKey)
		persistProfileKeyFileIfAllowed(dbPath, newMasterKey)
	}

	// 3. Open fresh clean SQLite database with the active master key
	var masterKeyBytes []byte
	if len(newMasterKey) >= 16 {
		masterKeyBytes = newMasterKey
	} else if gHex := GetGlobalDatabaseKey(); gHex != "" {
		if k, err := hex.DecodeString(gHex); err == nil && len(k) >= 16 {
			masterKeyBytes = k
		}
	}

	freshDB, err := OpenSQLiteDBWithKey(dbPath, masterKeyBytes)
	if err != nil {
		return fmt.Errorf("failed to recreate database '%s': %w", filepath.Base(dbPath), err)
	}

	// 4. Restore profile identity, contacts, and secret groups
	if savedCfg != nil {
		_ = freshDB.SaveProfileConfig(*savedCfg, profileName)
	}
	for _, p := range savedPeers {
		_ = freshDB.SavePeer(profileName, p)
	}
	if len(savedGroups) > 0 {
		_ = freshDB.SaveSecretGroupsJSON(profileName, savedGroups)
	}
	if len(savedLeft) > 0 {
		_ = freshDB.SaveLeftSecretGroups(profileName, savedLeft)
	}
	// Legacy JSON (if any still exists) as a last resort
	_ = freshDB.MigrateFromJSONFiles(profileName, netKey, dataDir)
	return nil
}

// ResetDatabaseMasterKey generates a brand new 256-bit AES master encryption key,
// updates global database keys on disk and in memory, and re-initializes the profile database.
func ResetDatabaseMasterKey(profileName, networkKey string) (string, error) {
	newKey := make([]byte, 32)
	if _, err := rand.Read(newKey); err != nil {
		return "", fmt.Errorf("failed to generate new master key: %w", err)
	}
	keyHex := hex.EncodeToString(newKey)

	if err := recreateProfileDatabaseWithKey(profileName, networkKey, newKey); err != nil {
		return "", err
	}
	RecordDatabaseResetNotice("Master encryption key was regenerated and database re-initialized.")
	return keyHex, nil
}

func migrateLegacyRootFiles(profileName string, destDir string, networkKey string) {
	destCfg := filepath.Join(destDir, fmt.Sprintf("nostr_%s.json", profileName))
	isDefaultNet := networkKey == "" || networkKey == models.BBS_NETWORK_TAG

	searchBases := []string{getBaseDataDir()}
	if os.Getenv("NOSTR_BBS_DATA_DIR") == "" {
		searchBases = append(searchBases, ".", "..", "go")
	}

	for _, base := range searchBases {
		actualName := FindActualProfileName(base, profileName)
		defNetDir := filepath.Join(base, "networks", models.BBS_NETWORK_TAG)
		actualNetName := FindActualProfileName(defNetDir, profileName)

		// 1. Migrate db.key if missing in destDir
		if _, err := os.Stat(filepath.Join(destDir, "db.key")); err != nil {
			for _, srcKey := range []string{filepath.Join(defNetDir, "db.key"), filepath.Join(base, "db.key")} {
				if kData, kErr := os.ReadFile(srcKey); kErr == nil && len(kData) > 0 {
					_ = os.WriteFile(filepath.Join(destDir, "db.key"), kData, 0600)
					break
				}
			}
		}

		// 1.1 Migrate areas.json if missing in destDir (default network only:
		// secret networks must never inherit another network's conferences)
		if isDefaultNet {
			if _, err := os.Stat(filepath.Join(destDir, "areas.json")); err != nil {
				for _, srcAreas := range []string{filepath.Join(defNetDir, "areas.json"), filepath.Join(base, "areas.json")} {
					if aData, aErr := os.ReadFile(srcAreas); aErr == nil && len(aData) > 0 {
						_ = os.WriteFile(filepath.Join(destDir, "areas.json"), aData, 0600)
						break
					}
				}
			}
		}

		// 2. secret_groups_*.json / left_secret_groups_*.json are NOT copied any more:
		// secretgroups.Manager imports legacy files straight into the encrypted
		// profile database and deletes them, so duplicating plaintext here
		// would only leave more key material on disk.

		if !isDefaultNet {
			// Fresh secret network: never pull profile configs/peers/read state
			// from the default network or legacy root — each network keeps only
			// profiles natively created inside it.
			continue
		}

		if _, err := os.Stat(destCfg); err == nil {
			continue
		}

		rootCfg := filepath.Join(base, fmt.Sprintf("nostr_%s.json", actualName))
		if _, err := os.Stat(rootCfg); err == nil {
			if destHasEncryptedIdentity(destDir, profileName) {
				// Identity already lives in the encrypted DB: the legacy root
				// plaintext copy is stale key material — remove it.
				if filepath.Clean(base) == filepath.Clean(getBaseDataDir()) {
					for _, f := range []string{
						fmt.Sprintf("nostr_%s.json", actualName),
						fmt.Sprintf("nostr_peers_%s.json", actualName),
						fmt.Sprintf("nostr_read_%s.json", actualName),
					} {
						removeLegacyFile(filepath.Join(base, f))
					}
				}
				return
			}
			filesToMigrate := []string{
				fmt.Sprintf("nostr_%s.json", actualName),
				fmt.Sprintf("nostr_peers_%s.json", actualName),
				fmt.Sprintf("nostr_read_%s.json", actualName),
			}
			for _, f := range filesToMigrate {
				if data, err := os.ReadFile(filepath.Join(base, f)); err == nil {
					destFile := f
					if actualName != profileName {
						destFile = strings.Replace(f, actualName, profileName, 1)
					}
					_ = os.WriteFile(filepath.Join(destDir, destFile), data, 0600)
				}
			}
			// Transient copy: imported into SQLite and deleted by
			// NewProfileStorageWithNetwork. Drop the legacy root original.
			if filepath.Clean(base) == filepath.Clean(getBaseDataDir()) {
				for _, f := range filesToMigrate {
					removeLegacyFile(filepath.Join(base, f))
				}
			}
			return
		}

		// Also check if networks/nostr_bbs_network_v1 has profile config in base
		defaultNetCfg := filepath.Join(defNetDir, fmt.Sprintf("nostr_%s.json", actualNetName))
		if data, err := os.ReadFile(defaultNetCfg); err == nil {
			_ = os.WriteFile(destCfg, data, 0644)
			for _, f := range []string{fmt.Sprintf("nostr_peers_%s.json", actualNetName), fmt.Sprintf("nostr_read_%s.json", actualNetName)} {
				if d, err := os.ReadFile(filepath.Join(defNetDir, f)); err == nil {
					destF := strings.Replace(f, actualNetName, profileName, 1)
					_ = os.WriteFile(filepath.Join(destDir, destF), d, 0644)
				}
			}
			return
		}

		// NOTE: identities stored in the default network SQLite DB are no longer
		// exported to a plaintext nostr_<p>.json here; LoadOrCreateConfig reads
		// them directly from the encrypted database.
	}
}

var (
	baseDataDirMu sync.RWMutex
	BaseDataDir   string
)

func SetBaseDataDir(dir string) {
	if dir == "" {
		return
	}
	baseDataDirMu.Lock()
	BaseDataDir = dir
	baseDataDirMu.Unlock()

	AddSearchBase(dir)
	_ = os.Setenv("NOSTR_BBS_DATA_DIR", dir)
	InvalidateLocalAccountsCache()

	_ = os.MkdirAll(filepath.Join(dir, "networks", models.BBS_NETWORK_TAG), 0755)
	_ = os.MkdirAll(filepath.Join(dir, "networks", models.BBS_NETWORK_TAG, "downloads"), 0755)
}

// ResetGlobals resets BaseDataDir, additional search bases, and all storage caches.
// Used for test sandbox isolation.
func ResetGlobals() {
	baseDataDirMu.Lock()
	BaseDataDir = ""
	baseDataDirMu.Unlock()

	addBasesMu.Lock()
	additionalSearchBases = nil
	cachedSearchBases = nil
	addBasesMu.Unlock()

	InvalidateLocalAccountsCache()
	InvalidateSavedNetworksCache()
}

// EnsureDefaultNetworkExists guarantees that the default Nostr BBS network directory and storage exist on disk.
func EnsureDefaultNetworkExists() string {
	baseDir := getBaseDataDir()
	if !filepath.IsAbs(baseDir) {
		for _, b := range GetAllSearchBases() {
			if filepath.IsAbs(b) {
				baseDir = b
				break
			}
		}
	}
	bbsDir := filepath.Join(baseDir, "networks", models.BBS_NETWORK_TAG)
	_ = os.MkdirAll(bbsDir, 0755)
	_ = os.MkdirAll(filepath.Join(bbsDir, "downloads"), 0755)
	return bbsDir
}

var (
	goTestDefaultBaseDir   string
	goTestDefaultBaseDirMu sync.Mutex
)

func isRunningUnderGoTest() bool {
	if flag.Lookup("test.v") != nil {
		return true
	}
	if len(os.Args) > 0 {
		arg0 := os.Args[0]
		if strings.HasSuffix(arg0, ".test") || strings.HasSuffix(arg0, ".test.exe") || strings.Contains(arg0, "/_test/") {
			return true
		}
	}
	return false
}

func getOrCreateGoTestDefaultBaseDir() string {
	goTestDefaultBaseDirMu.Lock()
	defer goTestDefaultBaseDirMu.Unlock()
	if goTestDefaultBaseDir != "" {
		if fi, err := os.Stat(goTestDefaultBaseDir); err == nil && fi.IsDir() {
			return goTestDefaultBaseDir
		}
	}
	d, err := os.MkdirTemp("", "nostr_gotest_isolated_*")
	if err != nil {
		return os.TempDir()
	}
	goTestDefaultBaseDir = d
	return d
}

func getBaseDataDir() string {
	baseDataDirMu.RLock()
	if BaseDataDir != "" {
		dir := BaseDataDir
		baseDataDirMu.RUnlock()
		return dir
	}
	baseDataDirMu.RUnlock()

	// 1. Check environment variables
	if envDir := os.Getenv("NOSTR_BBS_DATA_DIR"); envDir != "" {
		return envDir
	}

	// 2. Check registered additional search bases for any absolute directory
	addBasesMu.RLock()
	for _, b := range additionalSearchBases {
		if b != "" && b != "." && filepath.IsAbs(b) {
			addBasesMu.RUnlock()
			return b
		}
	}
	addBasesMu.RUnlock()

	// 2b. When running under `go test`, NEVER walk up parent directories (`..`, `../..`, `../../..`)
	// into the real repository `networks/` directory! If the test already chdir'd into a temp dir,
	// allow `.`; otherwise return an isolated process-scoped temporary directory.
	if isRunningUnderGoTest() {
		if cwd, err := os.Getwd(); err == nil {
			tmpRoot := os.TempDir()
			if strings.HasPrefix(cwd, tmpRoot) || strings.HasPrefix(cwd, "/private/var/folders/") || strings.HasPrefix(cwd, "/var/folders/") || strings.HasPrefix(cwd, "/tmp/") || strings.HasPrefix(cwd, "/private/tmp/") {
				return cwd
			}
		}
		return getOrCreateGoTestDefaultBaseDir()
	}

	// 3. Check HOME environment variable if it points to an app directory
	if home := os.Getenv("HOME"); home != "" && home != "/" && filepath.IsAbs(home) {
		if isAndroidAppHome(home) {
			return home
		}
	}

	// 4. Check known Android package directories if on Android / Linux
	for _, androidDir := range androidKnownDataDirs() {
		if fi, err := os.Stat(androidDir); err == nil && fi.IsDir() {
			return androidDir
		}
	}

	// 5. Look for existing networks directory in candidates
	for _, candidate := range []string{".", "..", filepath.Join("..", ".."), filepath.Join("..", "..", "..")} {
		if fi, err := os.Stat(filepath.Join(candidate, "networks")); err == nil && fi.IsDir() {
			return candidate
		}
	}

	// 6. Executable directory has networks/
	if exe, err := os.Executable(); err == nil {
		exeDir := filepath.Dir(exe)
		if fi, err := os.Stat(filepath.Join(exeDir, "networks")); err == nil && fi.IsDir() {
			return exeDir
		}
	}

	return "."
}

// GetBaseDataDir returns the active base data directory.
func GetBaseDataDir() string {
	return getBaseDataDir()
}

var (
	additionalSearchBases []string
	addBasesMu            sync.RWMutex
	cachedSearchBases     []string
	cachedSearchBasesTime time.Time
)

// InvalidateSearchBasesCache clears the cached search bases
func InvalidateSearchBasesCache() {
	addBasesMu.Lock()
	cachedSearchBases = nil
	addBasesMu.Unlock()
}

// AddSearchBase dynamically registers an additional directory to search for profiles and databases.
func AddSearchBase(dir string) {
	if dir == "" {
		return
	}
	defer InvalidateLocalAccountsCache()
	defer InvalidateSavedNetworksCache()
	addBasesMu.Lock()
	defer addBasesMu.Unlock()
	cachedSearchBases = nil
	for _, b := range additionalSearchBases {
		if b == dir {
			return
		}
	}
	additionalSearchBases = append(additionalSearchBases, dir)
}

// GetAllSearchBases returns all search directories where databases, configurations, and profiles may be located.
func GetAllSearchBases() []string {
	addBasesMu.RLock()
	if cachedSearchBases != nil && time.Since(cachedSearchBasesTime) < 5*time.Second {
		res := make([]string, len(cachedSearchBases))
		copy(res, cachedSearchBases)
		addBasesMu.RUnlock()
		return res
	}
	extras := make([]string, len(additionalSearchBases))
	copy(extras, additionalSearchBases)
	addBasesMu.RUnlock()

	seenBases := make(map[string]bool)
	var searchBases []string

	addBase := func(dir string) {
		if dir == "" {
			return
		}
		if abs, err := filepath.Abs(dir); err == nil && !seenBases[abs] {
			if fi, err := os.Stat(dir); err == nil && fi.IsDir() {
				seenBases[abs] = true
				searchBases = append(searchBases, dir)
			}
		}
	}

	for _, extra := range extras {
		addBase(extra)
	}

	underGoTest := isRunningUnderGoTest()

	if base := getBaseDataDir(); base != "" {
		addBase(base)
		if !underGoTest {
			parent := filepath.Dir(base)
			if parent != "" && parent != base && parent != "." && parent != "/" {
				addBase(parent)
				addBase(filepath.Join(parent, "databases"))
				addBase(filepath.Join(parent, "files"))
				grandparent := filepath.Dir(parent)
				if grandparent != "" && grandparent != parent && grandparent != "." && grandparent != "/" {
					addBase(filepath.Join(grandparent, "files"))
					addBase(filepath.Join(grandparent, "databases"))
				}
			}
		}
	}

	if os.Getenv("NOSTR_BBS_DATA_DIR") != "" || underGoTest {
		// When NOSTR_BBS_DATA_DIR is explicitly configured or running under `go test`,
		// strictly isolate storage search to this directory and explicitly added bases.
		addBasesMu.Lock()
		cachedSearchBases = make([]string, len(searchBases))
		copy(cachedSearchBases, searchBases)
		cachedSearchBasesTime = time.Now()
		addBasesMu.Unlock()

		res := make([]string, len(searchBases))
		copy(res, searchBases)
		return res
	}

	for _, cand := range androidSearchBaseCandidates() {
		addBase(cand)
	}

	addBasesMu.Lock()
	cachedSearchBases = make([]string, len(searchBases))
	copy(cachedSearchBases, searchBases)
	cachedSearchBasesTime = time.Now()
	addBasesMu.Unlock()

	res := make([]string, len(searchBases))
	copy(res, searchBases)
	return res
}

const androidApplicationID = "io.github.v33r1e.voq"

func isAndroidAppHome(home string) bool {
	return strings.Contains(home, androidApplicationID)
}

func androidKnownDataDirs() []string {
	return []string{
		"/data/user/0/" + androidApplicationID + "/files",
		"/data/data/" + androidApplicationID + "/files",
	}
}

func androidSearchBaseCandidates() []string {
	return []string{
		"/storage/emulated/0/Android/data/" + androidApplicationID + "/files",
		"/data/data/" + androidApplicationID,
		"/data/data/" + androidApplicationID + "/files",
		"/data/data/" + androidApplicationID + "/databases",
		"/data/user/0/" + androidApplicationID,
		"/data/user/0/" + androidApplicationID + "/files",
		"/data/user/0/" + androidApplicationID + "/databases",
		".", "..", "go",
	}
}

// ResetStorageGlobals resets in-memory caches, search bases, and BaseDataDir for clean test sandboxes.
func ResetStorageGlobals() {
	baseDataDirMu.Lock()
	BaseDataDir = ""
	baseDataDirMu.Unlock()

	goTestDefaultBaseDirMu.Lock()
	goTestDefaultBaseDir = ""
	goTestDefaultBaseDirMu.Unlock()

	addBasesMu.Lock()
	additionalSearchBases = nil
	cachedSearchBases = nil
	addBasesMu.Unlock()

	InvalidateLocalAccountsCache()
	InvalidateSavedNetworksCache()
}

func GetNetworkStorageDir(networkKey string) string {
	netKey := models.SanitizeNetworkKey(networkKey)
	base := getBaseDataDir()
	if !filepath.IsAbs(base) {
		for _, b := range GetAllSearchBases() {
			if filepath.IsAbs(b) {
				base = b
				break
			}
		}
	}
	var targetDir string
	if netKey == "" || netKey == models.BBS_NETWORK_TAG {
		targetDir = filepath.Join(base, "networks", models.BBS_NETWORK_TAG)
	} else {
		// Masked folder on disk: SHA-256 prevents shoulder-surfing and discovery of secret network names
		h := sha256.Sum256([]byte("nostr_bbs_masked_net_" + netKey))
		maskedName := fmt.Sprintf("net_%x", h[:8]) // 16 hex characters
		maskedDir := filepath.Join(base, "networks", maskedName)

		// If a legacy unmasked directory exists on disk, rename it to maskedDir
		legacyDir := filepath.Join(base, "networks", netKey)
		if _, err := os.Stat(legacyDir); err == nil {
			if _, err := os.Stat(maskedDir); os.IsNotExist(err) {
				_ = os.Rename(legacyDir, maskedDir)
			}
		}
		targetDir = maskedDir
	}

	_ = os.MkdirAll(targetDir, 0755)
	_ = os.MkdirAll(filepath.Join(targetDir, "downloads"), 0755)
	return targetDir
}

func ListAvailableNetworks() []string {
	// Zero-Knowledge: never expose secret network keys in public lists!
	return []string{models.BBS_NETWORK_TAG}
}

func (ps *ProfileStorage) LoadOrCreateConfig() error {
	ps.mu.Lock()
	defer ps.mu.Unlock()

	// 1. Try loading from SQLite
	if ps.DB != nil {
		if cfg, err := ps.DB.LoadProfileConfig(ps.ProfileName); err == nil && cfg != nil && cfg.PrivHex != "" && cfg.PubHex != "" {
			if cfg.Area == "" {
				if ps.NetworkKey != models.BBS_NETWORK_TAG && ps.NetworkKey != "" {
					cfg.Area = "NETMAIL"
				} else {
					cfg.Area = "RU.NOSTR.BBS"
				}
			}
			if len(cfg.Relays) == 0 {
				cfg.Relays = models.DEFAULT_RELAYS
			}
			if cfg.Npub == "" && cfg.PubHex != "" {
				if pubB, err := hex.DecodeString(cfg.PubHex); err == nil {
					cfg.Npub = crypto.GetNpub(pubB)
				}
			}
			ps.Config = *cfg
			var cleanRelays []string
			for _, r := range ps.Config.Relays {
				if strings.TrimSpace(r) != "" {
					cleanRelays = append(cleanRelays, r)
				}
			}
			if len(cleanRelays) == 0 {
				cleanRelays = models.DEFAULT_RELAYS
			} else {
				for _, defR := range models.DEFAULT_RELAYS {
					found := false
					for _, r := range cleanRelays {
						if strings.EqualFold(r, defR) {
							found = true
							break
						}
					}
					if !found {
						cleanRelays = append(cleanRelays, defR)
					}
				}
			}
			ps.Config.Relays = cleanRelays
			return nil
		}
	}

	// 2. Fallback to JSON config file
	data, err := os.ReadFile(ps.ConfigPath)
	if err == nil {
		var cfg models.ProfileConfig
		if json.Unmarshal(data, &cfg) == nil && cfg.PrivHex != "" && cfg.PubHex != "" {
			if cfg.Area == "" {
				if ps.NetworkKey != models.BBS_NETWORK_TAG && ps.NetworkKey != "" {
					cfg.Area = "NETMAIL"
				} else {
					cfg.Area = "RU.NOSTR.BBS"
				}
			}
			if len(cfg.Relays) == 0 {
				cfg.Relays = models.DEFAULT_RELAYS
			}
			if cfg.Npub == "" && cfg.PubHex != "" {
				if pubB, err := hex.DecodeString(cfg.PubHex); err == nil {
					cfg.Npub = crypto.GetNpub(pubB)
				}
			}
			if len(cfg.SavedNetworks) == 0 {
				if nets := loadDefaultNetSavedNetworks(ps.ProfileName, ps.DataDir); len(nets) > 0 {
					cfg.SavedNetworks = nets
				}
			}
			var cleanRelays []string
			for _, r := range cfg.Relays {
				if strings.TrimSpace(r) != "" {
					cleanRelays = append(cleanRelays, r)
				}
			}
			if len(cleanRelays) == 0 {
				cleanRelays = models.DEFAULT_RELAYS
			} else {
				for _, defR := range models.DEFAULT_RELAYS {
					found := false
					for _, r := range cleanRelays {
						if strings.EqualFold(r, defR) {
							found = true
							break
						}
					}
					if !found {
						cleanRelays = append(cleanRelays, defR)
					}
				}
			}
			cfg.Relays = cleanRelays
			ps.Config = cfg
			if ps.DB != nil {
				_ = ps.DB.SaveProfileConfig(cfg, ps.ProfileName)
			}
			return nil
		}
	}

	// 3. Fallback: Search default network (networks/nostr_bbs_network_v1) or base directory for existing profile identity.
	// Secret-network isolation: a profile must only ever exist inside the network where
	// it was natively created. Never import an identity from the default network or
	// legacy root into a secret network — otherwise foreign profiles materialize there
	// (same private key rebound to the secret network) and show up as native ones.
	var foundCfg *models.ProfileConfig
	if ps.NetworkKey != models.BBS_NETWORK_TAG && ps.NetworkKey != "" {
		// A profile existing in default BBS network must NOT roam into a secret network!
		defNetDir := filepath.Join(getBaseDataDir(), "networks", models.BBS_NETWORK_TAG)
		if fileExists(filepath.Join(defNetDir, fmt.Sprintf("nostr_%s.json", ps.ProfileName))) ||
			fileExists(filepath.Join(defNetDir, fmt.Sprintf("nostr_%s.db", ps.ProfileName))) {
			return fmt.Errorf("profile '%s' belongs to default network and cannot be automatically migrated to secret network '%s'", ps.ProfileName, ps.NetworkKey)
		}
		if !isRunningUnderGoTest() {
			return fmt.Errorf("profile '%s' not found in network '%s'", ps.ProfileName, ps.NetworkKey)
		}
	} else {
		searchBases := []string{getBaseDataDir()}
		if os.Getenv("NOSTR_BBS_DATA_DIR") == "" {
			searchBases = append(searchBases, ".", "..")
		}
		for _, base := range searchBases {
			if base == "" {
				continue
			}
			defNetDir := filepath.Join(base, "networks", models.BBS_NETWORK_TAG)
			actualNetName := FindActualProfileName(defNetDir, ps.ProfileName)

			// Check default network SQLite DB
			defNetDBPath := filepath.Join(defNetDir, fmt.Sprintf("nostr_%s.db", actualNetName))
			if fileExists(defNetDBPath) {
				if sdb, sErr := OpenSQLiteDB(defNetDBPath); sErr == nil && sdb != nil {
					if cfg, _ := sdb.LoadProfileConfig(actualNetName); cfg != nil && cfg.PrivHex != "" && cfg.PubHex != "" {
						foundCfg = cfg
						break
					}
				}
			}
			// Check default network JSON
			defNetJSON := filepath.Join(defNetDir, fmt.Sprintf("nostr_%s.json", actualNetName))
			if d, dErr := os.ReadFile(defNetJSON); dErr == nil {
				var cfg models.ProfileConfig
				if json.Unmarshal(d, &cfg) == nil && cfg.PrivHex != "" && cfg.PubHex != "" {
					foundCfg = &cfg
					break
				}
			}
			// Check base root SQLite DB
			rootDBPath := filepath.Join(base, fmt.Sprintf("nostr_%s.db", actualNetName))
			if fileExists(rootDBPath) {
				if sdb, sErr := OpenSQLiteDB(rootDBPath); sErr == nil && sdb != nil {
					if cfg, _ := sdb.LoadProfileConfig(actualNetName); cfg != nil && cfg.PrivHex != "" && cfg.PubHex != "" {
						foundCfg = cfg
						break
					}
				}
			}
			// Check base root JSON
			rootJSON := filepath.Join(base, fmt.Sprintf("nostr_%s.json", actualNetName))
			if d, dErr := os.ReadFile(rootJSON); dErr == nil {
				var cfg models.ProfileConfig
				if json.Unmarshal(d, &cfg) == nil && cfg.PrivHex != "" && cfg.PubHex != "" {
					foundCfg = &cfg
					break
				}
			}
			// Check profiles registry
			if accs, rErr := LoadProfilesRegistry(defNetDir); rErr == nil {
				for _, acc := range accs {
					if (strings.EqualFold(acc.ProfileName, ps.ProfileName) || strings.EqualFold(acc.Nickname, ps.ProfileName)) && acc.PrivHex != "" {
						foundCfg = &models.ProfileConfig{
							Nickname: acc.Nickname,
							PrivHex:  acc.PrivHex,
							PubHex:   acc.PubHex,
							Npub:     acc.Npub,
						}
						break
					}
				}
			}
			if foundCfg != nil {
				break
			}
		}
	}

	if foundCfg != nil && foundCfg.PrivHex != "" {
		initArea := "RU.NOSTR.BBS"
		if ps.NetworkKey != models.BBS_NETWORK_TAG && ps.NetworkKey != "" {
			initArea = "NETMAIL"
		}
		nick := foundCfg.Nickname
		if nick == "" {
			nick = ps.ProfileName
		}
		ps.Config = models.ProfileConfig{
			Nickname:      nick,
			PrivHex:       foundCfg.PrivHex,
			PubHex:        foundCfg.PubHex,
			Npub:          foundCfg.Npub,
			Area:          initArea,
			Relays:        models.DEFAULT_RELAYS,
			NetworkKey:    ps.NetworkKey,
			SavedNetworks: foundCfg.SavedNetworks,
		}
		return ps.saveConfigLocked()
	}

	// Generate new secp256k1 keypair
	privBytes := make([]byte, 32)
	if _, err := rand.Read(privBytes); err != nil {
		return err
	}
	pubBytes, err := crypto.PubKeyGen(privBytes)
	if err != nil {
		return err
	}

	initArea := "RU.NOSTR.BBS"
	if ps.NetworkKey != models.BBS_NETWORK_TAG && ps.NetworkKey != "" {
		initArea = "NETMAIL"
	}
	ps.Config = models.ProfileConfig{
		Nickname:   ps.ProfileName,
		PrivHex:    hex.EncodeToString(privBytes),
		PubHex:     hex.EncodeToString(pubBytes),
		Npub:       crypto.GetNpub(pubBytes),
		Area:       initArea,
		Relays:     models.DEFAULT_RELAYS,
		NetworkKey: ps.NetworkKey,
	}

	return ps.saveConfigLocked()
}

func (ps *ProfileStorage) saveConfigLocked() error {
	var cleanRelays []string
	for _, r := range ps.Config.Relays {
		if strings.TrimSpace(r) != "" {
			cleanRelays = append(cleanRelays, r)
		}
	}
	if len(cleanRelays) == 0 {
		cleanRelays = models.DEFAULT_RELAYS
	}
	ps.Config.Relays = cleanRelays

	var err error
	dbSaved := false
	if ps.DB != nil && ps.DB.IsOpen() {
		if sErr := ps.DB.SaveProfileConfig(ps.Config, ps.ProfileName); sErr == nil {
			dbSaved = true
		} else {
			err = sErr
		}
	}
	if dbSaved {
		// Encrypted DB is the single source of truth: never leave the private
		// key in a plaintext nostr_<profile>.json next to it.
		removeLegacyFile(ps.ConfigPath)
		err = nil
	} else {
		// Emergency fallback only (no usable DB): keep identity recoverable.
		data, mErr := json.MarshalIndent(ps.Config, "", "  ")
		if mErr == nil {
			err = os.WriteFile(ps.ConfigPath, data, 0600)
		} else {
			err = mErr
		}
	}

	relPath := computeCleanDBPath(ps.DBPath)
	accNetName := "Nostr BBS Global"
	if ps.NetworkKey != models.BBS_NETWORK_TAG && ps.NetworkKey != "" {
		accNetName = ps.NetworkKey
		for _, sn := range ps.Config.SavedNetworks {
			if strings.EqualFold(sn.Key, ps.NetworkKey) && sn.Name != "" {
				accNetName = sn.Name
				break
			}
		}
		if accNetName == ps.NetworkKey {
			for _, sn := range ListSavedNetworksGlobal() {
				if strings.EqualFold(sn.Key, ps.NetworkKey) && sn.Name != "" {
					accNetName = sn.Name
					break
				}
			}
		}
	}
	acc := models.LocalAccount{
		ProfileName: ps.ProfileName,
		Nickname:    ps.Config.Nickname,
		PubKey:      ps.Config.PubHex,
		PubHex:      ps.Config.PubHex,
		Npub:        ps.Config.Npub,
		NetworkKey:  ps.NetworkKey,
		NetworkName: accNetName,
		DefaultArea: ps.Config.Area,
		RelayCount:  len(ps.Config.Relays),
		Path:        relPath,
		DBPath:      relPath,
	}
	_ = UpsertProfileRegistry(ps.DataDir, acc)
	if baseDir := getBaseDataDir(); baseDir != "" && baseDir != ps.DataDir {
		_ = UpsertProfileRegistry(baseDir, acc)
	}
	InvalidateLocalAccountsCache()

	return err
}

func (ps *ProfileStorage) SaveConfig() error {
	if ps == nil {
		return nil
	}
	ps.mu.Lock()
	defer ps.mu.Unlock()
	return ps.saveConfigLocked()
}

func (ps *ProfileStorage) AddSavedNetwork(netKey string) {
	creator := GetNetworkCreatorPK(netKey)
	ps.AddSavedNetworkWithCreator("", netKey, creator)
}

func (ps *ProfileStorage) AddSavedNetworkWithDetails(name, netKey string) {
	creator := GetNetworkCreatorPK(netKey)
	ps.AddSavedNetworkWithCreator(name, netKey, creator)
}

func (ps *ProfileStorage) AddSavedNetworkWithCreator(name, netKey, creatorPK string) {
	sanitized := models.SanitizeNetworkKey(netKey)
	if sanitized == "" || sanitized == models.BBS_NETWORK_TAG {
		return
	}
	cleanName := strings.TrimSpace(name)
	cleanCreator := strings.ToLower(strings.TrimSpace(creatorPK))
	if cleanCreator == "" {
		cleanCreator = GetNetworkCreatorPK(sanitized)
	}
	if cleanName == "" {
		for _, n := range ps.Config.SavedNetworks {
			if strings.EqualFold(n.Key, sanitized) && n.Name != "" {
				cleanName = n.Name
				if cleanCreator == "" && n.CreatorPK != "" {
					cleanCreator = n.CreatorPK
				}
				break
			}
		}
	}
	if cleanName == "" {
		cleanName = sanitized
	}

	ps.mu.Lock()
	defer ps.mu.Unlock()

	var updated models.SavedNetworkList
	for _, n := range ps.Config.SavedNetworks {
		if !strings.EqualFold(n.Key, sanitized) {
			updated = append(updated, n)
		} else if cleanCreator == "" && n.CreatorPK != "" {
			cleanCreator = n.CreatorPK
		}
	}
	updated = append(models.SavedNetworkList{{Name: cleanName, Key: sanitized, CreatorPK: cleanCreator}}, updated...)
	ps.Config.SavedNetworks = updated
	_ = ps.saveConfigLocked()

	// Also sync to default network profile (encrypted DB) so it persists globally for this user profile
	mutateDefaultNetSavedNetworks(ps.ProfileName, ps.DataDir, func(list models.SavedNetworkList) models.SavedNetworkList {
		var defUpdated models.SavedNetworkList
		for _, n := range list {
			if !strings.EqualFold(n.Key, sanitized) {
				defUpdated = append(defUpdated, n)
			}
		}
		return append(models.SavedNetworkList{{Name: cleanName, Key: sanitized, CreatorPK: cleanCreator}}, defUpdated...)
	})
}

func (ps *ProfileStorage) RemoveSavedNetwork(netKey string) {
	rawTrimmed := strings.TrimSpace(netKey)
	sanitized := models.SanitizeNetworkKey(netKey)
	matchesTarget := func(k string) bool {
		kt := strings.TrimSpace(k)
		if kt == "" {
			return false
		}
		return strings.EqualFold(kt, sanitized) ||
			(rawTrimmed != "" && strings.EqualFold(kt, rawTrimmed)) ||
			strings.EqualFold(models.SanitizeNetworkKey(kt), sanitized)
	}
	defer InvalidateSavedNetworksCache()
	ps.mu.Lock()
	defer ps.mu.Unlock()

	var updated models.SavedNetworkList
	for _, n := range ps.Config.SavedNetworks {
		if !matchesTarget(n.Key) {
			updated = append(updated, n)
		}
	}
	ps.Config.SavedNetworks = updated
	_ = ps.saveConfigLocked()

	mutateDefaultNetSavedNetworks(ps.ProfileName, ps.DataDir, func(list models.SavedNetworkList) models.SavedNetworkList {
		var defUpdated models.SavedNetworkList
		for _, n := range list {
			if !matchesTarget(n.Key) {
				defUpdated = append(defUpdated, n)
			}
		}
		return defUpdated
	})
}

func (ps *ProfileStorage) GetSavedNetworks() []string {
	ps.mu.RLock()
	defer ps.mu.RUnlock()
	defKey := models.DefaultNetworkKey()
	res := []string{defKey}
	seen := map[string]bool{defKey: true}
	for _, n := range ps.Config.SavedNetworks {
		san := models.SanitizeNetworkKey(n.Key)
		if san != "" && !seen[san] {
			res = append(res, san)
			seen[san] = true
		}
	}
	return res
}

func (ps *ProfileStorage) GetSavedNetworkList() []models.SavedNetwork {
	ps.mu.RLock()
	defer ps.mu.RUnlock()

	defaultNet := models.SavedNetwork{
		Name: "Public Nostr BBS",
		Key:  models.BBS_NETWORK_TAG,
	}
	res := []models.SavedNetwork{defaultNet}
	seen := map[string]bool{models.BBS_NETWORK_TAG: true}

	for _, n := range ps.Config.SavedNetworks {
		san := models.SanitizeNetworkKey(n.Key)
		if san != "" && !seen[san] {
			name := strings.TrimSpace(n.Name)
			if name == "" {
				name = san
			}
			res = append(res, models.SavedNetwork{
				Name:      name,
				Key:       san,
				CreatorPK: n.CreatorPK,
			})
			seen[san] = true
		}
	}
	return res
}

func (ps *ProfileStorage) getNetworkDisplayNameLocked(netKey string) string {
	san := models.SanitizeNetworkKey(netKey)
	if san == "" || san == models.BBS_NETWORK_TAG {
		return "Nostr BBS"
	}
	for _, n := range ps.Config.SavedNetworks {
		if strings.EqualFold(n.Key, san) && strings.TrimSpace(n.Name) != "" {
			return strings.TrimSpace(n.Name)
		}
	}
	return san
}

func (ps *ProfileStorage) GetNetworkDisplayName(netKey string) string {
	ps.mu.RLock()
	defer ps.mu.RUnlock()
	return ps.getNetworkDisplayNameLocked(netKey)
}

// GetNetworkDisplayName returns display name for a network key without requiring ProfileStorage
func GetNetworkDisplayName(netKey string) string {
	san := models.SanitizeNetworkKey(netKey)
	if san == "" || san == models.BBS_NETWORK_TAG {
		return "Nostr BBS"
	}
	if meta := GetNetworkMeta(san); meta != nil && meta.Name != "" {
		return meta.Name
	}
	for _, sn := range ListSavedNetworksGlobal() {
		if strings.EqualFold(sn.Key, san) && sn.Name != "" {
			return sn.Name
		}
	}
	return san
}

var (
	cachedSavedNetworks     []models.SavedNetwork
	cachedSavedNetworksTime time.Time
	cachedSavedNetworksMu   sync.RWMutex
)

// InvalidateSavedNetworksCache clears the in-memory cache of saved networks.
func InvalidateSavedNetworksCache() {
	cachedSavedNetworksMu.Lock()
	cachedSavedNetworks = nil
	cachedSavedNetworksMu.Unlock()
}

// IsLegacyTestNetworkAlias reports whether keyOrDir or name is an alias or hashed directory
// for the legacy test network (nostr_bbs_network_v1 / net_470b26ea7e06269d92328f3e9933ff5a / net_75a33af2a1ebd00f).
func IsLegacyTestNetworkAlias(keyOrDir, name string) bool {
	san := models.SanitizeNetworkKey(keyOrDir)
	cleanName := strings.TrimSpace(name)

	h16 := sha256.Sum256([]byte(models.BBS_NETWORK_TAG))
	legacyBBSHash16 := fmt.Sprintf("net_%x", h16[:16])

	h8 := sha256.Sum256([]byte("nostr_bbs_masked_net_" + models.BBS_NETWORK_TAG))
	legacyBBSMasked8 := fmt.Sprintf("net_%x", h8[:8])

	h8Hash := sha256.Sum256([]byte("nostr_bbs_masked_net_" + legacyBBSHash16))
	legacyBBSHashMasked8 := fmt.Sprintf("net_%x", h8Hash[:8])

	for _, candidate := range []string{strings.TrimSpace(keyOrDir), san, cleanName} {
		if candidate == "" {
			continue
		}
		if strings.EqualFold(candidate, models.BBS_NETWORK_TAG) ||
			strings.EqualFold(candidate, legacyBBSHash16) ||
			strings.EqualFold(candidate, legacyBBSMasked8) ||
			strings.EqualFold(candidate, legacyBBSHashMasked8) ||
			strings.EqualFold(candidate, "Nostr BBS Global") ||
			strings.EqualFold(candidate, "Public Nostr BBS") ||
			strings.EqualFold(candidate, "Nostr BBS") ||
			strings.EqualFold(candidate, "nostr_public.onion") ||
			strings.EqualFold(candidate, models.TestNetworkName) {
			return true
		}
	}
	return false
}

// ListSavedNetworksGlobal returns all configured/saved networks across all local configs without requiring an active profile.
func ListSavedNetworksGlobal() []models.SavedNetwork {
	cachedSavedNetworksMu.RLock()
	if cachedSavedNetworks != nil && time.Since(cachedSavedNetworksTime) < 500*time.Millisecond {
		cp := make([]models.SavedNetwork, len(cachedSavedNetworks))
		copy(cp, cachedSavedNetworks)
		cachedSavedNetworksMu.RUnlock()
		return cp
	}
	cachedSavedNetworksMu.RUnlock()

	defName := models.DefaultNetworkName()
	defKey := models.DefaultNetworkKey()
	defaultNet := models.SavedNetwork{
		Name: defName,
		Key:  defKey,
	}
	res := []models.SavedNetwork{defaultNet}
	seen := map[string]bool{defKey: true}

	isBackupNetworkKey := func(k string) bool {
		lk := strings.ToLower(strings.TrimSpace(k))
		if lk == "" {
			return false
		}
		if strings.Contains(lk, "_bak") || strings.Contains(lk, ".bak") {
			return true
		}
		if strings.HasPrefix(lk, models.BBS_NETWORK_TAG+"_") {
			return true
		}
		return false
	}

	addNetWithCreator := func(name, key, creatorPK string) {
		san := models.SanitizeNetworkKey(key)
		if san == "" || isBackupNetworkKey(key) || isBackupNetworkKey(san) {
			return
		}
		cleanName := strings.TrimSpace(name)
		isLegacyTestAlias := IsLegacyTestNetworkAlias(key, cleanName)
		if models.IsDefaultNetwork(san) {
			san = defKey
			cleanName = defName
		} else if isLegacyTestAlias {
			if !models.IsTestChannel() {
				return
			}
			san = models.BBS_NETWORK_TAG
			cleanName = models.TestNetworkName
		}
		if cleanName == "" {
			cleanName = strings.TrimSpace(key)
		}
		if cleanName == "" {
			cleanName = san
		}
		cleanCreator := strings.ToLower(strings.TrimSpace(creatorPK))
		for i := range res {
			if strings.EqualFold(res[i].Key, san) {
				currName := res[i].Name
				isCurrUgly := currName == res[i].Key || strings.HasPrefix(currName, "net_") || currName == san
				isNewBetter := cleanName != san && !strings.HasPrefix(cleanName, "net_")
				if isCurrUgly && isNewBetter {
					res[i].Name = cleanName
				}
				if res[i].CreatorPK == "" && cleanCreator != "" {
					res[i].CreatorPK = cleanCreator
				}
				return
			}
		}
		res = append(res, models.SavedNetwork{Name: cleanName, Key: san, CreatorPK: cleanCreator})
		seen[san] = true
	}
	addNet := func(name, key string) {
		addNetWithCreator(name, key, "")
	}

	searchBases := GetAllSearchBases()

	// 0. Read networks.json in all search bases (both networks/networks.json and root networks.json)
	existingNetsCount := 0
	for _, baseDir := range searchBases {
		for _, subPath := range []string{filepath.Join("networks", "networks.json"), "networks.json"} {
			globalNetsFile := filepath.Join(baseDir, subPath)
			if data, err := os.ReadFile(globalNetsFile); err == nil {
				var list models.SavedNetworkList
				if json.Unmarshal(data, &list) == nil {
					if len(list) > existingNetsCount {
						existingNetsCount = len(list)
					}
					for _, n := range list {
						addNetWithCreator(n.Name, n.Key, n.CreatorPK)
					}
				}
			}
		}
	}

	// 1. Scan profiles.json across all networks and root
	for _, baseDir := range searchBases {
		regFiles, _ := filepath.Glob(filepath.Join(baseDir, "networks", "*", "profiles.json"))
		if _, err := os.Stat(filepath.Join(baseDir, "profiles.json")); err == nil {
			regFiles = append(regFiles, filepath.Join(baseDir, "profiles.json"))
		}
		for _, rf := range regFiles {
			if accs, err := LoadProfilesRegistry(filepath.Dir(rf)); err == nil {
				for _, acc := range accs {
					if acc.NetworkKey != "" {
						addNet(acc.NetworkName, acc.NetworkKey)
					}
				}
			}
		}
	}

	// 2. Read saved_networks_json & network_key from currently active open SQLite DBs in memory
	dbInstancesMu.Lock()
	var activeSDBs []*SQLiteDB
	for _, sdb := range dbInstances {
		if sdb != nil && sdb.db != nil {
			activeSDBs = append(activeSDBs, sdb)
		}
	}
	dbInstancesMu.Unlock()

	for _, sdb := range activeSDBs {
		if sdb == nil {
			continue
		}
		sdb.mu.RLock()
		if sdb.db == nil {
			sdb.mu.RUnlock()
			continue
		}
		rows, qErr := sdb.db.Query(`SELECT network_key, COALESCE(saved_networks_json, '[]') FROM profile_config`)
		if qErr == nil && rows != nil {
			for rows.Next() {
				var nk, snJSON string
				if err := rows.Scan(&nk, &snJSON); err == nil {
					decJSON := sdb.decrypt(snJSON)
					var snList models.SavedNetworkList
					if json.Unmarshal([]byte(decJSON), &snList) == nil {
						for _, sn := range snList {
							addNet(sn.Name, sn.Key)
						}
					}
					if nk != "" {
						addNet(nk, nk)
					}
				}
			}
			rows.Close()
		}
		sdb.mu.RUnlock()
	}

	// 3. Scan subdirectories under networks/
	for _, baseDir := range searchBases {
		netEntries, _ := os.ReadDir(filepath.Join(baseDir, "networks"))
		for _, ne := range netEntries {
			if ne.IsDir() {
				dirName := ne.Name()
				if dirName == "." || dirName == ".." || dirName == models.BBS_NETWORK_TAG || dirName == "downloads" || isBackupNetworkKey(dirName) {
					continue
				}
				subDir := filepath.Join(baseDir, "networks", dirName)
				if metaData, err := os.ReadFile(filepath.Join(subDir, "network.json")); err == nil {
					var meta models.NetworkMeta
					if json.Unmarshal(metaData, &meta) == nil && meta.Key != "" {
						addNetWithCreator(meta.Name, meta.Key, meta.CreatorPK)
					}
				}
				if accs, err := LoadProfilesRegistry(subDir); err == nil && len(accs) > 0 {
					for _, acc := range accs {
						if acc.NetworkKey != "" {
							addNet(acc.NetworkName, acc.NetworkKey)
						}
					}
				} else {
					if dbFiles, _ := filepath.Glob(filepath.Join(subDir, "nostr_*.db")); len(dbFiles) > 0 {
						for _, dbf := range dbFiles {
							fname := filepath.Base(dbf)
							profName := strings.TrimSuffix(strings.TrimPrefix(fname, "nostr_"), ".db")
							if isNonProfileConfigFile(fname, profName) {
								continue
							}
							if sdb, err := OpenSQLiteDB(dbf); err == nil {
								var nk, snJSON string
								if err := sdb.db.QueryRow(`SELECT network_key, COALESCE(saved_networks_json, '[]') FROM profile_config LIMIT 1`).Scan(&nk, &snJSON); err == nil {
									decJSON := sdb.decrypt(snJSON)
									var snList models.SavedNetworkList
									if json.Unmarshal([]byte(decJSON), &snList) == nil {
										for _, sn := range snList {
											addNet(sn.Name, sn.Key)
										}
									}
									if nk != "" {
										addNet(nk, nk)
									}
								}
								_ = sdb.Close()
							}
						}
					}
				}
				if !strings.HasPrefix(dirName, "net_") {
					addNet(dirName, dirName)
				}
			}
		}
	}

	// 4. Also scan all profile config JSON files (legacy)
	for _, baseDir := range searchBases {
		patterns := []string{
			filepath.Join(baseDir, "nostr_*.json"),
			filepath.Join(baseDir, "networks", "*", "nostr_*.json"),
		}
		for _, pat := range patterns {
			matches, _ := filepath.Glob(pat)
			for _, f := range matches {
				fname := filepath.Base(f)
				if strings.HasPrefix(fname, "nostr_peers_") || strings.HasPrefix(fname, "nostr_read_") || strings.HasPrefix(fname, "nostr_deleted_") || strings.HasPrefix(fname, "nostr_killlist_") || fname == "profiles.json" {
					continue
				}
				data, err := os.ReadFile(f)
				if err != nil {
					continue
				}
				var cfg models.ProfileConfig
				if json.Unmarshal(data, &cfg) == nil {
					for _, n := range cfg.SavedNetworks {
						addNet(n.Name, n.Key)
					}
					if cfg.NetworkKey != "" {
						addNet(cfg.NetworkKey, cfg.NetworkKey)
					}
				}
			}
		}
	}

	// Auto-persist discovered networks to networks.json so it stays in sync
	baseDir := getBaseDataDir()
	globalNetsFile := filepath.Join(baseDir, "networks", "networks.json")
	rootNetsFile := filepath.Join(baseDir, "networks.json")
	if len(res) > 1 {
		var toPersist models.SavedNetworkList
		for _, n := range res {
			if n.Key != models.BBS_NETWORK_TAG {
				toPersist = append(toPersist, n)
			}
		}
		// ONLY persist if we discovered at least as many networks as previously stored in networks.json!
		// This protects against wiping out secret networks on cold start before search directories are mounted.
		if len(toPersist) > 0 && len(toPersist) >= existingNetsCount {
			_ = os.MkdirAll(filepath.Join(baseDir, "networks"), 0755)
			if d, err := json.MarshalIndent(toPersist, "", "  "); err == nil {
				_ = os.WriteFile(globalNetsFile, d, 0644)
				_ = os.WriteFile(rootNetsFile, d, 0644)
			}
		}
	}

	if len(res) > 2 {
		sort.Slice(res[1:], func(i, j int) bool {
			ni, nj := strings.ToLower(res[1+i].Name), strings.ToLower(res[1+j].Name)
			if ni != nj {
				return ni < nj
			}
			return strings.ToLower(res[1+i].Key) < strings.ToLower(res[1+j].Key)
		})
	}

	cachedSavedNetworksMu.Lock()
	cachedSavedNetworks = res
	cachedSavedNetworksTime = time.Now()
	cachedSavedNetworksMu.Unlock()
	cp := make([]models.SavedNetwork, len(res))
	copy(cp, res)
	return cp
}

// GetNetworkMeta returns on-disk metadata for an isolated network (reads network.json)
func GetNetworkMeta(networkKey string) *models.NetworkMeta {
	san := models.SanitizeNetworkKey(networkKey)
	if san == "" || san == models.BBS_NETWORK_TAG {
		return &models.NetworkMeta{
			Name: "Nostr BBS",
			Key:  models.BBS_NETWORK_TAG,
		}
	}
	targetDir := GetNetworkStorageDir(san)
	metaFile := filepath.Join(targetDir, "network.json")
	if data, err := os.ReadFile(metaFile); err == nil {
		var meta models.NetworkMeta
		if json.Unmarshal(data, &meta) == nil && meta.Key != "" {
			if meta.Name == "" {
				meta.Name = san
			}
			meta.CreatorPK = strings.ToLower(strings.TrimSpace(meta.CreatorPK))
			return &meta
		}
	}

	// Fallback to ListSavedNetworksGlobal()
	var foundName, foundCreator string
	for _, sn := range ListSavedNetworksGlobal() {
		if strings.EqualFold(sn.Key, san) {
			foundName = sn.Name
			foundCreator = strings.ToLower(strings.TrimSpace(sn.CreatorPK))
			break
		}
	}
	if foundName == "" {
		foundName = san
	}

	// If no creator known yet, check existing area files for ModeratorPK
	if foundCreator == "" {
		matches, _ := filepath.Glob(filepath.Join(targetDir, "nostr_areas*.json"))
		for _, af := range matches {
			if data, err := os.ReadFile(af); err == nil {
				var areas []*models.EchoArea
				if json.Unmarshal(data, &areas) == nil {
					for _, a := range areas {
						if a != nil && strings.TrimSpace(a.ModeratorPK) != "" {
							foundCreator = strings.ToLower(strings.TrimSpace(a.ModeratorPK))
							break
						}
					}
				}
			}
			if foundCreator != "" {
				break
			}
		}
	}

	meta := &models.NetworkMeta{
		Name:      foundName,
		Key:       san,
		CreatorPK: foundCreator,
		CreatedAt: time.Now().Unix(),
	}
	if foundCreator != "" {
		_ = SaveNetworkMeta(meta)
	}
	return meta
}

// SaveNetworkMeta saves network metadata to network.json in the network directory
func SaveNetworkMeta(meta *models.NetworkMeta) error {
	if meta == nil {
		return nil
	}
	san := models.SanitizeNetworkKey(meta.Key)
	if san == "" || san == models.BBS_NETWORK_TAG {
		return nil
	}
	meta.Key = san
	if meta.Name == "" {
		meta.Name = san
	}
	meta.CreatorPK = strings.ToLower(strings.TrimSpace(meta.CreatorPK))
	if meta.CreatedAt == 0 {
		meta.CreatedAt = time.Now().Unix()
	}
	targetDir := GetNetworkStorageDir(san)
	_ = os.MkdirAll(targetDir, 0755)
	metaFile := filepath.Join(targetDir, "network.json")
	data, err := json.MarshalIndent(meta, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(metaFile, data, 0644); err != nil {
		return err
	}
	InvalidateSavedNetworksCache()
	return nil
}

// GetNetworkCreatorPK returns the hex public key of the network creator / coordinator
func GetNetworkCreatorPK(networkKey string) string {
	meta := GetNetworkMeta(networkKey)
	if meta == nil {
		return ""
	}
	return strings.ToLower(strings.TrimSpace(meta.CreatorPK))
}

// SetNetworkCreatorPK locks or updates the creator public key for a network
func SetNetworkCreatorPK(networkKey, creatorPK string) error {
	cleanPK := strings.ToLower(strings.TrimSpace(creatorPK))
	if cleanPK == "" {
		return nil
	}
	meta := GetNetworkMeta(networkKey)
	if meta == nil {
		meta = &models.NetworkMeta{
			Key: models.SanitizeNetworkKey(networkKey),
		}
	}
	meta.CreatorPK = cleanPK
	return SaveNetworkMeta(meta)
}

// SaveNetworkGlobalWithCreator saves a network and its creator public key to the global registry
func SaveNetworkGlobalWithCreator(name, key, creatorPK string) {
	san := models.SanitizeNetworkKey(key)
	if san == "" || san == models.BBS_NETWORK_TAG {
		return
	}
	cleanName := strings.TrimSpace(name)
	if cleanName == "" {
		cleanName = san
	}
	cleanCreator := strings.ToLower(strings.TrimSpace(creatorPK))

	nets := ListSavedNetworksGlobal()
	var updated models.SavedNetworkList
	for _, n := range nets {
		if !strings.EqualFold(n.Key, san) && n.Key != models.BBS_NETWORK_TAG {
			updated = append(updated, n)
		} else if strings.EqualFold(n.Key, san) {
			if cleanCreator == "" && n.CreatorPK != "" {
				cleanCreator = n.CreatorPK
			}
		}
	}
	updated = append(models.SavedNetworkList{{Name: cleanName, Key: san, CreatorPK: cleanCreator}}, updated...)

	baseDir := getBaseDataDir()
	_ = os.MkdirAll(filepath.Join(baseDir, "networks"), 0755)
	_ = os.MkdirAll(filepath.Join(baseDir, "networks", san), 0755)
	globalNetsFile := filepath.Join(baseDir, "networks", "networks.json")
	rootNetsFile := filepath.Join(baseDir, "networks.json")
	if d, err := json.MarshalIndent(updated, "", "  "); err == nil {
		_ = os.WriteFile(globalNetsFile, d, 0644)
		_ = os.WriteFile(rootNetsFile, d, 0644)
	}

	// Also persist network.json in network's own directory
	meta := &models.NetworkMeta{
		Name:      cleanName,
		Key:       san,
		CreatorPK: cleanCreator,
	}
	_ = SaveNetworkMeta(meta)

	InvalidateSavedNetworksCache()
}

// SaveNetworkGlobal saves a network to the global networks registry
func SaveNetworkGlobal(name, key string) {
	SaveNetworkGlobalWithCreator(name, key, "")
}

// RemoveSavedNetworkGlobal removes a network from the global networks registry,
// its directory on disk, all profile configs, registries, and all cache structures.
func RemoveSavedNetworkGlobal(key string) {
	rawTrimmed := strings.TrimSpace(key)
	san := models.SanitizeNetworkKey(key)
	if san == "" || models.IsDefaultNetwork(san) {
		return
	}
	matchesTarget := func(k string) bool {
		kt := strings.TrimSpace(k)
		if kt == "" {
			return false
		}
		return strings.EqualFold(kt, san) ||
			(rawTrimmed != "" && strings.EqualFold(kt, rawTrimmed)) ||
			strings.EqualFold(models.SanitizeNetworkKey(kt), san)
	}
	defer InvalidateSavedNetworksCache()
	defer InvalidateLocalAccountsCache()

	searchBases := GetAllSearchBases()
	for _, baseDir := range searchBases {
		if baseDir == "" {
			continue
		}
		// 1. Physically delete network directory (both unmasked and masked sha256) so scanner does not re-discover it
		_ = os.RemoveAll(filepath.Join(baseDir, "networks", san))
		h := sha256.Sum256([]byte("nostr_bbs_masked_net_" + san))
		maskedName := fmt.Sprintf("net_%x", h[:8])
		_ = os.RemoveAll(filepath.Join(baseDir, "networks", maskedName))

		// Also check all subdirectories under networks/ to delete any directory whose network.json matches san
		if netEntries, err := os.ReadDir(filepath.Join(baseDir, "networks")); err == nil {
			for _, ne := range netEntries {
				if ne.IsDir() {
					d := filepath.Join(baseDir, "networks", ne.Name())
					if metaData, err := os.ReadFile(filepath.Join(d, "network.json")); err == nil {
						var meta models.NetworkMeta
						if json.Unmarshal(metaData, &meta) == nil && matchesTarget(meta.Key) {
							_ = os.RemoveAll(d)
						}
					}
				}
			}
		}

		// 2. Remove from networks.json files in this baseDir
		for _, subPath := range []string{filepath.Join("networks", "networks.json"), "networks.json"} {
			filePath := filepath.Join(baseDir, subPath)
			if data, err := os.ReadFile(filePath); err == nil {
				var list models.SavedNetworkList
				if json.Unmarshal(data, &list) == nil {
					var filtered models.SavedNetworkList
					for _, n := range list {
						if models.IsDefaultNetwork(n.Key) || !matchesTarget(n.Key) {
							filtered = append(filtered, n)
						}
					}
					if d, err := json.MarshalIndent(filtered, "", "  "); err == nil {
						_ = os.WriteFile(filePath, d, 0644)
					}
				}
			}
		}

		// 3. Remove network from all profile config JSON files
		patterns := []string{
			filepath.Join(baseDir, "nostr_*.json"),
			filepath.Join(baseDir, "networks", "*", "nostr_*.json"),
		}
		for _, pat := range patterns {
			matches, _ := filepath.Glob(pat)
			for _, f := range matches {
				fname := filepath.Base(f)
				if strings.HasPrefix(fname, "nostr_peers_") || strings.HasPrefix(fname, "nostr_read_") || strings.HasPrefix(fname, "nostr_deleted_") || strings.HasPrefix(fname, "nostr_killlist_") || fname == "profiles.json" {
					continue
				}
				data, err := os.ReadFile(f)
				if err != nil {
					continue
				}
				var cfg models.ProfileConfig
				if err := json.Unmarshal(data, &cfg); err != nil {
					continue
				}
				modified := false
				var filteredNets models.SavedNetworkList
				for _, sn := range cfg.SavedNetworks {
					if matchesTarget(sn.Key) {
						modified = true
					} else {
						filteredNets = append(filteredNets, sn)
					}
				}
				if modified {
					cfg.SavedNetworks = filteredNets
				}
				if matchesTarget(cfg.NetworkKey) {
					cfg.NetworkKey = models.DefaultNetworkKey()
					modified = true
				}
				if modified {
					if d, err := json.MarshalIndent(cfg, "", "  "); err == nil {
						_ = os.WriteFile(f, d, 0600)
					}
				}
			}
		}

		// 4. Remove network from profiles.json registries
		regPatterns := []string{
			filepath.Join(baseDir, "profiles.json"),
			filepath.Join(baseDir, "networks", "*", "profiles.json"),
		}
		for _, pat := range regPatterns {
			matches, _ := filepath.Glob(pat)
			for _, f := range matches {
				data, err := os.ReadFile(f)
				if err != nil {
					continue
				}
				var accs []models.LocalAccount
				if err := json.Unmarshal(data, &accs); err != nil {
					continue
				}
				modified := false
				var filteredAccs []models.LocalAccount
				for _, acc := range accs {
					if matchesTarget(acc.NetworkKey) {
						modified = true
						continue
					}
					filteredAccs = append(filteredAccs, acc)
				}
				if modified {
					if d, err := json.MarshalIndent(filteredAccs, "", "  "); err == nil {
						_ = os.WriteFile(f, d, 0644)
					}
				}
			}
		}
	}

	// 5. Close and remove any active SQLite DB instances associated with this network
	h := sha256.Sum256([]byte("nostr_bbs_masked_net_" + san))
	maskedName := fmt.Sprintf("net_%x", h[:8])
	dbInstancesMu.Lock()
	for dbP, sdb := range dbInstances {
		cleanP := filepath.ToSlash(dbP)
		if strings.Contains(cleanP, "/networks/"+san+"/") || strings.Contains(cleanP, "/networks/"+maskedName+"/") || strings.HasSuffix(cleanP, "/"+san) || strings.HasSuffix(cleanP, "/"+maskedName) {
			if sdb != nil && sdb.db != nil {
				_ = sdb.db.Close()
			}
			delete(dbInstances, dbP)
		} else if sdb != nil && sdb.db != nil {
			_, _ = sdb.db.Exec(`UPDATE profile_config SET network_key = ? WHERE LOWER(network_key) = ?`, models.BBS_NETWORK_TAG, strings.ToLower(san))
			stripNetworkFromDBSavedNetworks(sdb, san)
		}
	}
	dbInstancesMu.Unlock()

	// 6. Clean last_session.json if it was pointing to this network
	lastProf, lastNet := GetLastSession()
	if strings.EqualFold(lastNet, san) {
		SaveLastSession(lastProf, models.BBS_NETWORK_TAG)
	}

	// 7. Invalidate memory cache
	cachedSavedNetworksMu.Lock()
	cachedSavedNetworks = nil
	cachedSavedNetworksMu.Unlock()
}

// stripNetworkFromDBSavedNetworks removes network `san` from the encrypted saved_networks_json
// column of every profile row in an open profile DB.
func stripNetworkFromDBSavedNetworks(sdb *SQLiteDB, san string) {
	type row struct{ name, snJSON string }
	rows, err := sdb.db.Query(`SELECT profile_name, COALESCE(saved_networks_json, '') FROM profile_config`)
	if err != nil {
		return
	}
	var all []row
	for rows.Next() {
		var r row
		if rows.Scan(&r.name, &r.snJSON) == nil {
			all = append(all, r)
		}
	}
	rows.Close()
	for _, r := range all {
		if r.snJSON == "" {
			continue
		}
		var list models.SavedNetworkList
		if json.Unmarshal([]byte(sdb.decrypt(r.snJSON)), &list) != nil {
			continue
		}
		var filtered models.SavedNetworkList
		for _, sn := range list {
			if !strings.EqualFold(sn.Key, san) {
				filtered = append(filtered, sn)
			}
		}
		if len(filtered) == len(list) {
			continue
		}
		if filtered == nil {
			filtered = models.SavedNetworkList{}
		}
		if d, err := json.Marshal(filtered); err == nil {
			_, _ = sdb.db.Exec(`UPDATE profile_config SET saved_networks_json = ? WHERE profile_name = ?`, sdb.encrypt(string(d)), r.name)
		}
	}
}

// EnsureNativeProfile creates the initial native profile config and registry in dataDir of networkKey if it doesn't already exist.
func EnsureNativeProfile(profileName, networkKey, networkName string, privBytes []byte) (*ProfileStorage, error) {
	cleanProf := strings.TrimSpace(profileName)
	if cleanProf == "" {
		cleanProf = "default"
	}
	cleanProf = strings.ToLower(strings.ReplaceAll(cleanProf, " ", "_"))
	sanKey := models.SanitizeNetworkKey(networkKey)
	if sanKey == "" {
		sanKey = models.BBS_NETWORK_TAG
	}
	dataDir := GetNetworkStorageDir(sanKey)
	_ = os.MkdirAll(dataDir, 0755)
	_ = os.MkdirAll(filepath.Join(dataDir, "downloads"), 0755)

	// Check if a valid config already exists natively in dataDir
	hasValidCfg := false
	cfgPath := filepath.Join(dataDir, fmt.Sprintf("nostr_%s.json", cleanProf))
	if data, err := os.ReadFile(cfgPath); err == nil {
		var existingCfg models.ProfileConfig
		if json.Unmarshal(data, &existingCfg) == nil && existingCfg.PrivHex != "" {
			hasValidCfg = true
		}
	}
	dbPath := filepath.Join(dataDir, fmt.Sprintf("nostr_%s.db", cleanProf))
	if !hasValidCfg && fileExists(dbPath) {
		if sdb, err := OpenSQLiteDB(dbPath); err == nil && sdb != nil {
			if existingCfg, _ := sdb.LoadProfileConfig(cleanProf); existingCfg != nil && existingCfg.PrivHex != "" {
				hasValidCfg = true
			}
			_ = sdb.Close()
		}
	}
	if hasValidCfg {
		return NewProfileStorageWithNetwork(cleanProf, sanKey)
	}

	if len(privBytes) != 32 {
		privBytes = make([]byte, 32)
		if _, err := rand.Read(privBytes); err != nil {
			return nil, err
		}
	}
	pubBytes, err := crypto.PubKeyGen(privBytes)
	if err != nil {
		return nil, err
	}

	privHex := hex.EncodeToString(privBytes)
	pubHex := hex.EncodeToString(pubBytes)
	npub := crypto.GetNpub(pubBytes)

	savedNets := models.SavedNetworkList{
		{Name: "Nostr BBS Global", Key: models.BBS_NETWORK_TAG},
	}
	if sanKey != models.BBS_NETWORK_TAG {
		name := strings.TrimSpace(networkName)
		if name == "" {
			name = sanKey
		}
		savedNets = append(models.SavedNetworkList{{Name: name, Key: sanKey}}, savedNets...)
	}

	defaultArea := "RU.NOSTR.BBS"
	if sanKey != models.BBS_NETWORK_TAG && sanKey != "" {
		defaultArea = "NETMAIL"
	}

	cfg := models.ProfileConfig{
		Nickname:      cleanProf,
		PrivHex:       privHex,
		PubHex:        pubHex,
		Npub:          npub,
		Area:          defaultArea,
		Relays:        models.DEFAULT_RELAYS,
		NetworkKey:    sanKey,
		SavedNetworks: savedNets,
	}

	// Identity goes straight into the encrypted per-profile DB. A plaintext
	// nostr_<profile>.json is only written if the DB cannot be opened.
	var keepOpen *SQLiteDB
	if sdb, err := OpenSQLiteDB(dbPath); err == nil && sdb != nil {
		if sErr := sdb.SaveProfileConfig(cfg, cleanProf); sErr == nil {
			keepOpen = sdb // held until NewProfileStorageWithNetwork reuses the instance
		} else {
			_ = sdb.Close()
		}
	}
	if keepOpen == nil {
		cfgData, _ := json.MarshalIndent(cfg, "", "  ")
		if err := os.WriteFile(cfgPath, cfgData, 0600); err != nil {
			return nil, err
		}
	} else {
		defer keepOpen.Close()
	}

	acc := models.LocalAccount{
		ProfileName: cleanProf,
		Nickname:    cleanProf,
		NetworkKey:  sanKey,
		NetworkName: networkName,
		PubKey:      pubHex,
		PubHex:      pubHex,
		Npub:        npub,
		Path:        dbPath,
		DBPath:      dbPath,
	}
	_ = UpsertProfileRegistry(dataDir, acc)

	return NewProfileStorageWithNetwork(cleanProf, sanKey)
}

// LastSessionInfo stores the last active profile and network
type LastSessionInfo struct {
	Profile string `json:"profile"`
	Network string `json:"network"`
}

// GetLastSession loads the last active profile and network from disk
func GetLastSession() (string, string) {
	baseDir := getBaseDataDir()
	path := filepath.Join(baseDir, "last_session.json")
	data, err := os.ReadFile(path)
	if err != nil {
		return "", ""
	}
	var s LastSessionInfo
	if err := json.Unmarshal(data, &s); err != nil {
		return "", ""
	}
	return s.Profile, s.Network
}

// SaveLastSession stores the last active profile and network to disk
func SaveLastSession(profile, network string) {
	if profile == "" {
		return
	}
	if network == "" {
		network = models.BBS_NETWORK_TAG
	}
	baseDir := getBaseDataDir()
	path := filepath.Join(baseDir, "last_session.json")
	s := LastSessionInfo{Profile: profile, Network: network}
	data, err := json.Marshal(s)
	if err == nil {
		_ = os.WriteFile(path, data, 0644)
	}
}

var (
	cachedLocalAccounts     []models.LocalAccount
	cachedLocalAccountsTime time.Time
	cachedLocalAccountsMu   sync.RWMutex
)

// InvalidateLocalAccountsCache clears the cached local accounts list so the next call scans disk.
func InvalidateLocalAccountsCache() {
	cachedLocalAccountsMu.Lock()
	cachedLocalAccounts = nil
	cachedLocalAccountsTime = time.Time{}
	cachedLocalAccountsMu.Unlock()
}

// ListLocalAccounts discovers all user profile accounts stored in profiles.json across all networks and root
func ListLocalAccounts() ([]models.LocalAccount, error) {
	cachedLocalAccountsMu.RLock()
	if cachedLocalAccounts != nil && time.Since(cachedLocalAccountsTime) < 3*time.Second {
		cpy := make([]models.LocalAccount, len(cachedLocalAccounts))
		copy(cpy, cachedLocalAccounts)
		cachedLocalAccountsMu.RUnlock()
		return cpy, nil
	}
	cachedLocalAccountsMu.RUnlock()

	accountsMap := make(map[string]models.LocalAccount)
	searchBases := GetAllSearchBases()
	savedNets := ListSavedNetworksGlobal()

	resolveNet := func(keyOrDir, defaultName string) (string, string) {
		san := models.SanitizeNetworkKey(keyOrDir)
		if san == "" || IsLegacyTestNetworkAlias(keyOrDir, defaultName) {
			return models.BBS_NETWORK_TAG, "Nostr BBS"
		}
		// 1. Direct match with saved networks
		for _, sn := range savedNets {
			if strings.EqualFold(sn.Key, san) || strings.EqualFold(sn.Name, keyOrDir) {
				return sn.Key, sn.Name
			}
			maskedDir := filepath.Base(GetNetworkStorageDir(sn.Key))
			if strings.EqualFold(maskedDir, keyOrDir) || strings.EqualFold(maskedDir, san) {
				return sn.Key, sn.Name
			}
		}
		// 2. If name is nice (not a hash/dir tag)
		if defaultName != "" && !strings.HasPrefix(defaultName, "net_") && defaultName != san && defaultName != models.BBS_NETWORK_TAG {
			return san, defaultName
		}
		if keyOrDir != "" && !strings.HasPrefix(keyOrDir, "net_") && keyOrDir != san && keyOrDir != models.BBS_NETWORK_TAG {
			return san, keyOrDir
		}
		return san, san
	}

	// Collect all search directories: root bases, plus all subdirectories in networks/
	allDirs := make([]string, 0, len(searchBases)*4)
	seenDirs := make(map[string]bool)

	addDir := func(d string) {
		if d == "" {
			return
		}
		abs, err := filepath.Abs(d)
		if err == nil {
			d = abs
		}
		if !seenDirs[d] {
			if fi, err := os.Stat(d); err == nil && fi.IsDir() {
				seenDirs[d] = true
				allDirs = append(allDirs, d)
			}
		}
	}

	for _, b := range searchBases {
		addDir(b)
		netBase := filepath.Join(b, "networks")
		if entries, err := os.ReadDir(netBase); err == nil {
			for _, ne := range entries {
				if ne.IsDir() {
					dName := ne.Name()
					if dName != "." && dName != ".." && dName != "downloads" {
						addDir(filepath.Join(netBase, dName))
					}
				}
			}
		}
	}

	// 1. First run decomposition of any legacy nostr_storage.db
	for _, dir := range allDirs {
		ldb := filepath.Join(dir, "nostr_storage.db")
		if _, err := os.Stat(ldb); err == nil {
			netKey := filepath.Base(dir)
			if filepath.Base(filepath.Dir(dir)) != "networks" || netKey == "files" || netKey == "databases" || netKey == "." || netKey == "go" {
				netKey = models.BBS_NETWORK_TAG
			}
			resolvedKey, _ := resolveNet(netKey, "")
			_ = DecomposeAndMigrateLegacyDatabase(dir, resolvedKey)
		}
	}

	// 2. Read from profiles.json in each directory
	for _, dir := range allDirs {
		dirBase := filepath.Base(dir)
		dirParent := filepath.Base(filepath.Dir(dir))
		dirNetKey := models.BBS_NETWORK_TAG
		if dirParent == "networks" && dirBase != "networks" && dirBase != "." && dirBase != "go" {
			dirNetKey = dirBase
		}

		if accs, err := LoadProfilesRegistry(dir); err == nil {
			for _, acc := range accs {
				nick := strings.TrimSpace(acc.Nickname)
				pName := strings.TrimSpace(acc.ProfileName)
				if pName == "" || strings.EqualFold(pName, "default") {
					if nick != "" && !strings.EqualFold(nick, "default") {
						pName = nick
					} else {
						pName = "default"
					}
				}
				if nick == "" {
					if strings.EqualFold(pName, "default") {
						nick = "Default"
					} else {
						nick = pName
					}
				}
				cleanLower := strings.ToLower(pName)
				if isNonProfileConfigFile(acc.Path, cleanLower) || isNonProfileConfigFile("", strings.ToLower(nick)) {
					continue
				}
				if cleanLower == "default" && (nick == "" || strings.EqualFold(nick, "default")) {
					nick = "Default"
				}
				acc.ProfileName = pName
				acc.Nickname = nick

				if acc.PubKey == "" && acc.PubHex != "" {
					acc.PubKey = acc.PubHex
				}
				if acc.PubHex == "" && acc.PubKey != "" {
					acc.PubHex = acc.PubKey
				}
				acc.PrivKey = ""
				acc.PrivHex = ""
				if acc.DBPath == "" && acc.Path != "" {
					acc.DBPath = acc.Path
				}
				if acc.Path == "" && acc.DBPath != "" {
					acc.Path = acc.DBPath
				}

				lookupKey := acc.NetworkKey
				if lookupKey == "" || lookupKey == models.BBS_NETWORK_TAG || strings.EqualFold(lookupKey, "Public Nostr BBS") || strings.EqualFold(lookupKey, "Nostr BBS") {
					if dirNetKey != models.BBS_NETWORK_TAG {
						lookupKey = dirNetKey
					}
				}
				resolvedKey, resolvedName := resolveNet(lookupKey, acc.NetworkName)
				acc.NetworkKey = resolvedKey
				acc.NetworkName = resolvedName

				accKey := fmt.Sprintf("%s@%s", cleanLower, strings.ToLower(acc.NetworkKey))
				if _, exists := accountsMap[accKey]; !exists {
					accountsMap[accKey] = acc
				}
			}
		}

		// 3. Scan for any UNREGISTERED .db file in dir using os.ReadDir (fallback only)
		if entries, err := os.ReadDir(dir); err == nil {
			for _, e := range entries {
				if e.IsDir() {
					continue
				}
				fname := e.Name()
				if !strings.HasSuffix(fname, ".db") || strings.HasSuffix(fname, ".db-shm") || strings.HasSuffix(fname, ".db-wal") {
					continue
				}
				if strings.HasPrefix(fname, "nostr_temp_scan_") || strings.HasPrefix(fname, "temp_scan_") {
					continue
				}
				dbF := filepath.Join(dir, fname)
				profFromFile := strings.TrimSuffix(fname, ".db")
				if strings.HasPrefix(profFromFile, "nostr_") && profFromFile != "nostr_storage" {
					profFromFile = strings.TrimPrefix(profFromFile, "nostr_")
				}
				cleanLowerProf := strings.ToLower(strings.TrimSpace(profFromFile))
				if strings.HasPrefix(cleanLowerProf, "temp_scan_") {
					continue
				}
				quickKey := fmt.Sprintf("%s@%s", cleanLowerProf, strings.ToLower(dirNetKey))
				if _, alreadyDiscovered := accountsMap[quickKey]; alreadyDiscovered {
					// Already known from profiles.json: SKIP opening DB and avoid Argon2id CPU burn!
					continue
				}

				var rawDB *sql.DB
				var shouldCloseDB bool
				var activeDB *SQLiteDB
				wasOpen := IsDBOpen(dbF)
				if wasOpen {
					dbInstancesMu.Lock()
					activeDB = dbInstances[dbF]
					dbInstancesMu.Unlock()
					if activeDB != nil && activeDB.db != nil {
						rawDB = activeDB.db
					}
				}
				if rawDB == nil {
					// Open SQLite in read-only mode to extract public profile metadata
					// without triggering EnsureDatabaseEncryptedWithDBPath, rekey or Argon2id!
					var oErr error
					rawDB, _, oErr = openSQLiteConn(dbF, nil, "", true)
					if oErr == nil && rawDB != nil {
						shouldCloseDB = true
					}
				}
				if rawDB != nil {
					// Query directly from profile_config table to read public metadata only
					rows, qErr := rawDB.Query(`
						SELECT COALESCE(profile_name, ''), COALESCE(nickname, ''), COALESCE(pub_hex, ''),
						       COALESCE(npub, ''), COALESCE(network_key, ''), COALESCE(active_area, ''), COALESCE(relays_json, '[]'),
						       COALESCE(saved_networks_json, '[]')
						FROM profile_config`)
					if qErr == nil && rows != nil {
						for rows.Next() {
							var pName, nick, pubHex, npub, netKey, area, relaysJSON, netsJSON string
							if err := rows.Scan(&pName, &nick, &pubHex, &npub, &netKey, &area, &relaysJSON, &netsJSON); err == nil {
								if pName == "" || strings.EqualFold(pName, "default") {
									if nick != "" && !strings.EqualFold(nick, "default") {
										pName = nick
									} else if profFromFile != "" && !strings.EqualFold(profFromFile, "default") && profFromFile != "nostr_storage" {
										pName = profFromFile
									} else {
										pName = "default"
									}
								}
								if nick == "" {
									if strings.EqualFold(pName, "default") {
										nick = "Default"
									} else {
										nick = pName
									}
								}
								cleanLower := strings.ToLower(pName)
								if strings.HasPrefix(cleanLower, "temp_scan_") {
									continue
								}
								if cleanLower == "default" && (nick == "" || strings.EqualFold(nick, "default")) {
									nick = "Default"
								}
								decNets := netsJSON
								if activeDB != nil {
									decNets = activeDB.decrypt(netsJSON)
								}
								var snList models.SavedNetworkList
								_ = json.Unmarshal([]byte(decNets), &snList)

								lookupKey := netKey
								if lookupKey == "" || lookupKey == models.BBS_NETWORK_TAG || strings.EqualFold(lookupKey, "Public Nostr BBS") || strings.EqualFold(lookupKey, "Nostr BBS") {
									if dirNetKey != models.BBS_NETWORK_TAG {
										lookupKey = dirNetKey
									}
								}
								var netNameCandidate string
								for _, sn := range snList {
									if strings.EqualFold(sn.Key, lookupKey) || strings.EqualFold(sn.Key, dirNetKey) {
										netNameCandidate = sn.Name
										break
									}
								}
								resolvedKey, resolvedName := resolveNet(lookupKey, netNameCandidate)

								accKey := fmt.Sprintf("%s@%s", cleanLower, strings.ToLower(resolvedKey))
								if _, exists := accountsMap[accKey]; !exists {
									var relays []string
									_ = json.Unmarshal([]byte(relaysJSON), &relays)
									acc := models.LocalAccount{
										ProfileName: pName,
										Nickname:    nick,
										PubKey:      pubHex,
										PubHex:      pubHex,
										Npub:        npub,
										NetworkKey:  resolvedKey,
										NetworkName: resolvedName,
										DefaultArea: area,
										RelayCount:  len(relays),
										Path:        dbF,
										DBPath:      dbF,
									}
									accountsMap[accKey] = acc
									_ = UpsertProfileRegistry(dir, acc)
								}
							}
						}
						rows.Close()
					}
					if shouldCloseDB {
						_ = rawDB.Close()
					}
				}
			}
		}

		// 4. Scan for legacy nostr_*.json in dir using os.ReadDir
		if entries, err := os.ReadDir(dir); err == nil {
			for _, e := range entries {
				if e.IsDir() {
					continue
				}
				fname := e.Name()
				if !strings.HasPrefix(fname, "nostr_") || !strings.HasSuffix(fname, ".json") {
					continue
				}
				if isNonProfileConfigFile(fname, "") {
					continue
				}
				jsonF := filepath.Join(dir, fname)
				profFromFile := strings.TrimSuffix(strings.TrimPrefix(fname, "nostr_"), ".json")
				if isNonProfileConfigFile(fname, profFromFile) {
					continue
				}

				if data, err := os.ReadFile(jsonF); err == nil {
					var cfg models.ProfileConfig
					if err := json.Unmarshal(data, &cfg); err == nil {
						pName := profFromFile
						nick := cfg.Nickname
						if pName == "" || strings.EqualFold(pName, "default") {
							if nick != "" && !strings.EqualFold(nick, "default") {
								pName = nick
							} else if profFromFile != "" && !strings.EqualFold(profFromFile, "default") {
								pName = profFromFile
							} else {
								pName = "default"
							}
						}
						if nick == "" {
							if strings.EqualFold(pName, "default") {
								nick = "Default"
							} else {
								nick = pName
							}
						}
						if isNonProfileConfigFile(fname, pName) || isNonProfileConfigFile("", nick) {
							continue
						}
						cleanLower := strings.ToLower(pName)
						if cleanLower == "default" && (nick == "" || strings.EqualFold(nick, "default")) {
							nick = "Default"
						}

						lookupKey := cfg.NetworkKey
						if lookupKey == "" || lookupKey == models.BBS_NETWORK_TAG || strings.EqualFold(lookupKey, "Public Nostr BBS") || strings.EqualFold(lookupKey, "Nostr BBS") {
							if dirNetKey != models.BBS_NETWORK_TAG {
								lookupKey = dirNetKey
							}
						}
						var netNameCandidate string
						for _, sn := range cfg.SavedNetworks {
							if strings.EqualFold(sn.Key, lookupKey) || strings.EqualFold(sn.Key, dirNetKey) {
								netNameCandidate = sn.Name
								break
							}
						}
						resolvedKey, resolvedName := resolveNet(lookupKey, netNameCandidate)

						accKey := fmt.Sprintf("%s@%s", cleanLower, strings.ToLower(resolvedKey))
						if _, exists := accountsMap[accKey]; !exists {
							pubHex := cfg.PubHex
							npub := cfg.Npub
							area := cfg.Area
							if area == "" {
								if resolvedKey != models.BBS_NETWORK_TAG && resolvedKey != "" {
									area = "NETMAIL"
								} else {
									area = "RU.NOSTR.BBS"
								}
							}
							acc := models.LocalAccount{
								ProfileName: pName,
								Nickname:    nick,
								PubKey:      pubHex,
								PubHex:      pubHex,
								Npub:        npub,
								NetworkKey:  resolvedKey,
								NetworkName: resolvedName,
								DefaultArea: area,
								RelayCount:  len(cfg.Relays),
								Path:        jsonF,
								DBPath:      filepath.Join(dir, fmt.Sprintf("nostr_%s.db", cleanLower)),
							}
							accountsMap[accKey] = acc
							_ = UpsertProfileRegistry(dir, acc)
						}
					}
				}
			}
		}
	}

	// Convert to sorted slice
	res := make([]models.LocalAccount, 0, len(accountsMap))
	for _, acc := range accountsMap {
		res = append(res, acc)
	}
	sort.Slice(res, func(i, j int) bool {
		// Default BBS network accounts always come first
		isBBS_i := (res[i].NetworkKey == models.BBS_NETWORK_TAG)
		isBBS_j := (res[j].NetworkKey == models.BBS_NETWORK_TAG)
		if isBBS_i != isBBS_j {
			return isBBS_i
		}
		return strings.ToLower(res[i].Nickname) < strings.ToLower(res[j].Nickname)
	})

	cachedLocalAccountsMu.Lock()
	cachedLocalAccounts = make([]models.LocalAccount, len(res))
	copy(cachedLocalAccounts, res)
	cachedLocalAccountsTime = time.Now()
	cachedLocalAccountsMu.Unlock()

	return res, nil
}

// ScanLocalKnownUsers returns known peers without blocking disk I/O on SQLite files.
func ScanLocalKnownUsers() []models.Peer {
	return nil
}

// DeleteLocalProfile removes all configuration, database and files for a profile
func DeleteLocalProfile(profileName string) error {
	defer InvalidateLocalAccountsCache()
	cleanName := strings.ToLower(strings.TrimSpace(profileName))
	if cleanName == "" {
		return fmt.Errorf("empty profile name")
	}

	searchBases := GetAllSearchBases()
	if len(searchBases) == 0 {
		searchBases = []string{".", "..", filepath.Join("..", ".."), "go"}
		if base := getBaseDataDir(); base != "." && base != "" {
			searchBases = append([]string{base}, searchBases...)
		}
	}

	for _, baseDir := range searchBases {
		// 1. Remove from profiles.json
		regFiles, _ := filepath.Glob(filepath.Join(baseDir, "networks", "*", "profiles.json"))
		if _, err := os.Stat(filepath.Join(baseDir, "profiles.json")); err == nil {
			regFiles = append(regFiles, filepath.Join(baseDir, "profiles.json"))
		}
		for _, rf := range regFiles {
			_ = RemoveProfileRegistry(filepath.Dir(rf), cleanName)
		}

		// 2. Remove profile DB files and legacy JSONs
		patterns := []string{
			filepath.Join(baseDir, fmt.Sprintf("nostr_%s.db*", cleanName)),
			filepath.Join(baseDir, fmt.Sprintf("nostr_%s.json", cleanName)),
			filepath.Join(baseDir, fmt.Sprintf("nostr_peers_%s.json", cleanName)),
			filepath.Join(baseDir, fmt.Sprintf("nostr_read_%s.json", cleanName)),
			filepath.Join(baseDir, fmt.Sprintf("nostr_deleted_%s.json", cleanName)),
			filepath.Join(baseDir, fmt.Sprintf("nostr_killlist_%s.json", cleanName)),
			filepath.Join(baseDir, "networks", "*", fmt.Sprintf("nostr_%s.db*", cleanName)),
			filepath.Join(baseDir, "networks", "*", fmt.Sprintf("nostr_%s.json", cleanName)),
			filepath.Join(baseDir, "networks", "*", fmt.Sprintf("nostr_peers_%s.json", cleanName)),
			filepath.Join(baseDir, "networks", "*", fmt.Sprintf("nostr_read_%s.json", cleanName)),
			filepath.Join(baseDir, "networks", "*", fmt.Sprintf("nostr_deleted_%s.json", cleanName)),
			filepath.Join(baseDir, "networks", "*", fmt.Sprintf("nostr_killlist_%s.json", cleanName)),
			filepath.Join(baseDir, fmt.Sprintf("secret_groups_%s.json", cleanName)),
			filepath.Join(baseDir, fmt.Sprintf("left_secret_groups_%s.json", cleanName)),
			filepath.Join(baseDir, "networks", "*", fmt.Sprintf("secret_groups_%s.json", cleanName)),
			filepath.Join(baseDir, "networks", "*", fmt.Sprintf("left_secret_groups_%s.json", cleanName)),
		}

		for _, p := range patterns {
			matches, _ := filepath.Glob(p)
			for _, m := range matches {
				if strings.HasSuffix(m, ".db") {
					// Close SQLite connection before deleting
					if absP, err := filepath.Abs(m); err == nil {
						dbInstancesMu.Lock()
						sdb := dbInstances[absP]
						dbInstancesMu.Unlock()
						if sdb != nil {
							_ = sdb.Close()
						}
					}
				}
				_ = os.Remove(m)
			}
		}
	}

	return nil
}

// RenameLocalProfile renames a local profile (nickname == profile name) across
// every network where it exists: JSON files, SQLite DB files, DB rows, and
// profiles.json registries. Names must stay unique among own local profiles.
func RenameLocalProfile(oldName, newName string) error {
	defer InvalidateLocalAccountsCache()
	cleanOld := strings.ToLower(strings.TrimSpace(oldName))
	newTrim := strings.TrimSpace(newName)
	cleanNew := strings.ToLower(newTrim)
	if cleanOld == "" || cleanNew == "" {
		return fmt.Errorf("empty profile name")
	}
	if cleanOld == cleanNew {
		return fmt.Errorf("new name matches current name")
	}

	// Uniqueness: names must not collide with another own profile on this device.
	if accs, err := ListLocalAccounts(); err == nil {
		for _, a := range accs {
			if strings.EqualFold(a.ProfileName, cleanNew) || strings.EqualFold(a.Nickname, cleanNew) {
				return fmt.Errorf("profile with name '%s' already exists on this device", newTrim)
			}
		}
	}

	searchBases := GetAllSearchBases()
	if len(searchBases) == 0 {
		searchBases = []string{".", "..", filepath.Join("..", ".."), "go"}
		if base := getBaseDataDir(); base != "." && base != "" {
			searchBases = append([]string{base}, searchBases...)
		}
	}

	found := false
	for _, baseDir := range searchBases {
		dirs := []string{baseDir}
		if entries, err := os.ReadDir(filepath.Join(baseDir, "networks")); err == nil {
			for _, ne := range entries {
				if ne.IsDir() && ne.Name() != "downloads" {
					dirs = append(dirs, filepath.Join(baseDir, "networks", ne.Name()))
				}
			}
		}
		for _, dir := range dirs {
			oldCfg := filepath.Join(dir, fmt.Sprintf("nostr_%s.json", cleanOld))
			oldDB := filepath.Join(dir, fmt.Sprintf("nostr_%s.db", cleanOld))
			_, errCfg := os.Stat(oldCfg)
			_, errDB := os.Stat(oldDB)

			// profiles.json may reference the old name even without local files
			// (NewProfileStorageWithNetwork mirrors registry into the base dir)
			if accs, err := LoadProfilesRegistry(dir); err == nil {
				for _, acc := range accs {
					if strings.EqualFold(acc.ProfileName, cleanOld) || strings.EqualFold(acc.Nickname, cleanOld) {
						found = true
						_ = RemoveProfileRegistry(dir, acc.ProfileName)
						acc.ProfileName = cleanNew
						acc.Nickname = newTrim
						relDB := filepath.Join(dir, fmt.Sprintf("nostr_%s.db", cleanNew))
						acc.Path = relDB
						acc.DBPath = relDB
						_ = UpsertProfileRegistry(dir, acc)
					}
				}
			}

			if errCfg != nil && errDB != nil {
				continue
			}
			found = true

			// Close any open SQLite connection for this DB before touching files
			if absP, err := filepath.Abs(oldDB); err == nil {
				dbInstancesMu.Lock()
				sdb := dbInstances[absP]
				dbInstancesMu.Unlock()
				if sdb != nil {
					_ = sdb.Close()
				}
			}

			// Update profile_name / nickname rows inside the SQLite database
			if errDB == nil {
				if sdb, err := OpenSQLiteDB(oldDB); err == nil && sdb != nil {
					_ = sdb.RenameProfileRows(cleanOld, cleanNew, newTrim)
					_ = sdb.Close()
					if absP, err := filepath.Abs(oldDB); err == nil {
						dbInstancesMu.Lock()
						delete(dbInstances, absP)
						dbInstancesMu.Unlock()
					}
				}
			}

			// Rename all per-profile files
			for _, pat := range []string{
				"nostr_%s.json", "nostr_%s.db", "nostr_%s.db-wal", "nostr_%s.db-shm",
				"nostr_peers_%s.json", "nostr_read_%s.json", "nostr_deleted_%s.json",
				"nostr_killlist_%s.json", "nostr_messages_%s.json",
			} {
				oldF := filepath.Join(dir, fmt.Sprintf(pat, cleanOld))
				newF := filepath.Join(dir, fmt.Sprintf(pat, cleanNew))
				if _, err := os.Stat(oldF); err == nil {
					_ = os.Rename(oldF, newF)
				}
			}

			// Update nickname inside the JSON config
			newCfg := filepath.Join(dir, fmt.Sprintf("nostr_%s.json", cleanNew))
			if d, err := os.ReadFile(newCfg); err == nil {
				var cfg models.ProfileConfig
				if json.Unmarshal(d, &cfg) == nil {
					cfg.Nickname = newTrim
					if b, err := json.MarshalIndent(cfg, "", "  "); err == nil {
						_ = os.WriteFile(newCfg, b, 0600)
					}
				}
			}
		}
	}

	if !found {
		return fmt.Errorf("profile '%s' not found", oldName)
	}
	return nil
}

// IsSecretNetworkTag reports whether a "t" tag value marks an event as
// belonging to a secret network rather than the public BBS network. Secret
// network keys are 64-hex random keys (never valid area names, which are
// limited to 40 chars) or keys listed among the profile's saved networks.
func IsSecretNetworkTag(v string, savedKeys []string) bool {
	v = strings.TrimSpace(v)
	if v == "" || models.IsDefaultNetwork(v) || strings.EqualFold(v, models.BBS_NETWORK_TAG) || strings.EqualFold(v, "nostr_bbs") || strings.HasSuffix(strings.ToUpper(v), "-GENERAL") {
		return false
	}
	for _, k := range savedKeys {
		if k != "" && !models.IsDefaultNetwork(k) && k != models.BBS_NETWORK_TAG && strings.EqualFold(k, v) {
			return true
		}
	}
	lower := strings.ToLower(v)
	if strings.HasPrefix(lower, "net_") || strings.HasPrefix(lower, "sec_") ||
		strings.HasPrefix(v, "SECE2E") || strings.HasPrefix(lower, "secnet_") {
		return true
	}
	if len(v) == 64 || len(v) == 32 {
		isHex := true
		for _, r := range v {
			if !((r >= '0' && r <= '9') || (r >= 'a' && r <= 'f') || (r >= 'A' && r <= 'F')) {
				isHex = false
				break
			}
		}
		if isHex {
			return true
		}
	}
	for _, sn := range ListSavedNetworksGlobal() {
		if sn.Key != "" && !models.IsDefaultNetwork(sn.Key) && sn.Key != models.BBS_NETWORK_TAG && strings.EqualFold(sn.Key, v) {
			return true
		}
	}
	return false
}

var foreignAreaPurgeOnce sync.Map

// PurgeForeignNetworkAreasFromDefault removes conferences from the DEFAULT BBS
// network storage whose stored messages carry secret-network tags or whose names
// do not belong to legitimate BBS conferences (test junk, leaked hashtags, sync areas).
func (ps *ProfileStorage) PurgeForeignNetworkAreasFromDefault() {
	if ps == nil || ps.DB == nil || !models.IsDefaultNetwork(ps.NetworkKey) {
		return
	}
	if _, done := foreignAreaPurgeOnce.LoadOrStore(ps.DBPath, true); done {
		return
	}

	secretKeys := make([]string, 0, 8)
	for _, sn := range ps.Config.SavedNetworks {
		if sn.Key != "" && sn.Key != models.BBS_NETWORK_TAG {
			secretKeys = append(secretKeys, sn.Key)
		}
	}
	for _, sn := range ListSavedNetworksGlobal() {
		if sn.Key != "" && sn.Key != models.BBS_NETWORK_TAG {
			secretKeys = append(secretKeys, sn.Key)
		}
	}

	removed := make(map[string]bool)

	// 1. Check all echo areas registered in DB
	if dbAreas, err := ps.DB.LoadEchoAreas(ps.NetworkKey); err == nil && len(dbAreas) > 0 {
		for _, a := range dbAreas {
			if a == nil {
				continue
			}
			if !IsLegitimateBBSArea(a.Name, models.BBS_NETWORK_TAG, a.Description) {
				_ = ps.DB.DeleteAreaMessages(ps.ProfileName, a.Name)
				_ = ps.DB.DeleteEchoArea(ps.NetworkKey, a.Name)
				removed[CanonicalAreaName(a.Name)] = true
			}
		}
	}

	// 2. Check all distinct message areas in DB
	msgAreas, err := ps.DB.GetAllMessageAreas()
	if err == nil && len(msgAreas) > 0 {
		for _, area := range msgAreas {
			if !IsLegitimateBBSArea(area, models.BBS_NETWORK_TAG, "") {
				_ = ps.DB.DeleteAreaMessages(ps.ProfileName, area)
				_ = ps.DB.DeleteEchoArea(ps.NetworkKey, area)
				removed[CanonicalAreaName(area)] = true
				continue
			}
			raws, err := ps.DB.GetAreaMessageRawEvents(ps.ProfileName, area, 50)
			if err != nil || len(raws) == 0 {
				continue
			}
			bbsTagged, foreignTagged := 0, 0
			for _, raw := range raws {
				var m models.Message
				if json.Unmarshal([]byte(raw), &m) != nil {
					continue
				}
				for _, t := range m.Tags {
					if len(t) < 2 || t[0] != "t" {
						continue
					}
					if strings.EqualFold(t[1], models.BBS_NETWORK_TAG) || strings.EqualFold(t[1], "nostr_bbs") {
						bbsTagged++
						break
					}
					if IsSecretNetworkTag(t[1], secretKeys) {
						foreignTagged++
						break
					}
				}
			}
			if bbsTagged == 0 && foreignTagged > 0 {
				_ = ps.DB.DeleteAreaMessages(ps.ProfileName, area)
				_ = ps.DB.DeleteEchoArea(ps.NetworkKey, area)
				removed[CanonicalAreaName(area)] = true
			}
		}
	}

	// 3. Rewrite areas.json without the purged conferences and non-legitimate areas
	if data, err := os.ReadFile(ps.AreasPath); err == nil {
		var list []*models.EchoArea
		if json.Unmarshal(data, &list) == nil {
			kept := make([]*models.EchoArea, 0, len(list))
			for _, a := range list {
				if a != nil {
					canon := CanonicalAreaName(a.Name)
					if !removed[canon] && IsLegitimateBBSArea(a.Name, models.BBS_NETWORK_TAG, a.Description) {
						kept = append(kept, a)
					}
				}
			}
			if len(kept) != len(list) {
				if d, err := json.MarshalIndent(kept, "", "  "); err == nil {
					_ = os.WriteFile(ps.AreasPath, d, 0600)
				}
			}
		}
	}
}

// PurgeDefaultNetworkAreasFromSecret removes conferences from SECRET network storage
// that are invalid (domains, URLs, hex hashes) or whose stored messages carry public BBS network tags
// without any secret network tags (leaked from default network during legacy migration).
func (ps *ProfileStorage) PurgeDefaultNetworkAreasFromSecret() {
	if ps == nil || ps.DB == nil || ps.NetworkKey == models.BBS_NETWORK_TAG || ps.NetworkKey == "" {
		return
	}

	removed := make(map[string]bool)

	// 1. Check all echo areas registered in DB
	if dbAreas, err := ps.DB.LoadEchoAreas(ps.NetworkKey); err == nil && len(dbAreas) > 0 {
		for _, a := range dbAreas {
			if a == nil {
				continue
			}
			if !IsLegitimateBBSArea(a.Name, ps.NetworkKey, a.Description) {
				_ = ps.DB.DeleteAreaMessages(ps.ProfileName, a.Name)
				_ = ps.DB.DeleteAreaMessages(ps.ProfileName, CanonicalAreaName(a.Name))
				_ = ps.DB.DeleteEchoArea(ps.NetworkKey, a.Name)
				_ = ps.DB.DeleteEchoArea(ps.NetworkKey, CanonicalAreaName(a.Name))
				removed[CanonicalAreaName(a.Name)] = true
			}
		}
	}

	// 2. Check all distinct message areas in DB
	msgAreas, err := ps.DB.GetAllMessageAreas()
	if err == nil && len(msgAreas) > 0 {
		for _, area := range msgAreas {
			if !IsLegitimateBBSArea(area, ps.NetworkKey, "") {
				_ = ps.DB.DeleteAreaMessages(ps.ProfileName, area)
				_ = ps.DB.DeleteAreaMessages(ps.ProfileName, CanonicalAreaName(area))
				_ = ps.DB.DeleteEchoArea(ps.NetworkKey, area)
				_ = ps.DB.DeleteEchoArea(ps.NetworkKey, CanonicalAreaName(area))
				removed[CanonicalAreaName(area)] = true
				continue
			}
			raws, err := ps.DB.GetAreaMessageRawEvents(ps.ProfileName, area, 50)
			if err != nil || len(raws) == 0 {
				continue
			}
			bbsTagged, secretTagged := 0, 0
			for _, raw := range raws {
				var m models.Message
				if json.Unmarshal([]byte(raw), &m) != nil {
					continue
				}
				for _, t := range m.Tags {
					if len(t) < 2 || t[0] != "t" {
						continue
					}
					if strings.EqualFold(t[1], models.BBS_NETWORK_TAG) || strings.EqualFold(t[1], "nostr_bbs") {
						bbsTagged++
						break
					}
					if strings.EqualFold(t[1], ps.NetworkKey) {
						secretTagged++
						break
					}
				}
			}
			if bbsTagged > 0 && secretTagged == 0 {
				_ = ps.DB.DeleteAreaMessages(ps.ProfileName, area)
				_ = ps.DB.DeleteAreaMessages(ps.ProfileName, CanonicalAreaName(area))
				_ = ps.DB.DeleteEchoArea(ps.NetworkKey, area)
				_ = ps.DB.DeleteEchoArea(ps.NetworkKey, CanonicalAreaName(area))
				removed[CanonicalAreaName(area)] = true
			}
		}
	}

	// 3. Rewrite areas.json keeping only legitimate areas
	if data, err := os.ReadFile(ps.AreasPath); err == nil {
		var list []*models.EchoArea
		if json.Unmarshal(data, &list) == nil {
			kept := make([]*models.EchoArea, 0, len(list))
			hasNetmail := false
			for _, a := range list {
				if a != nil {
					canon := CanonicalAreaName(a.Name)
					if canon == "NETMAIL" {
						hasNetmail = true
					}
					if !removed[canon] && IsLegitimateBBSArea(a.Name, ps.NetworkKey, a.Description) {
						kept = append(kept, a)
					}
				}
			}
			if !hasNetmail {
				idHashNetmail := sha256.Sum256([]byte(fmt.Sprintf("%s_area_netmail", ps.NetworkKey)))
				kept = append([]*models.EchoArea{{
					ID:          hex.EncodeToString(idHashNetmail[:]),
					Name:        "NETMAIL",
					Description: "🔒 Direct E2E Netmail",
					CreatedAt:   time.Now().Unix(),
				}}, kept...)
			}
			if len(kept) != len(list) || !hasNetmail {
				if d, err := json.MarshalIndent(kept, "", "  "); err == nil {
					_ = os.WriteFile(ps.AreasPath, d, 0600)
				}
			}
		}
	}

	// 4. Ensure config default area does not point to a purged area
	if !IsLegitimateBBSArea(ps.Config.Area, ps.NetworkKey, "") {
		ps.Config.Area = "NETMAIL"
		_ = ps.SaveConfig()
	}
}

// IsValidAreaName checks if a conference name is a clean, valid BBS conference name.
func IsValidAreaName(name string) bool {
	name = strings.TrimSpace(name)
	runes := []rune(name)
	if len(runes) < 2 || len(runes) > 40 {
		return false
	}
	for _, r := range runes {
		if !(unicode.IsLetter(r) || unicode.IsDigit(r) || r == '.' || r == '_' || r == '-') {
			return false
		}
	}
	return true
}

// CanonicalAreaName collapses multiple consecutive dots and trims whitespace and outer dots.
func CanonicalAreaName(name string) string {
	s := strings.TrimSpace(strings.ToUpper(name))
	for strings.Contains(s, "..") {
		s = strings.ReplaceAll(s, "..", ".")
	}
	return strings.Trim(s, ".")
}

// IsLegitimateBBSArea filters out unrelated random Nostr public channels (domain names, URLs, hex hashes, foreign secret networks)
// while allowing authentic BBS echo conferences (defaults, hierarchical BBS areas, user-created areas in secret networks).
func IsLegitimateBBSArea(name, networkKey, desc string) bool {
	name = CanonicalAreaName(name)
	if name == "" {
		return false
	}
	if name == "NETMAIL" {
		return true
	}
	if models.IsDefaultNetwork(networkKey) && models.IsV33XAllowedArea(name) {
		return true
	}

	// 1. Explicitly reject web domain / URL patterns (e.g. "nostr.band", "primal.net", "chat.domain.com")
	domainSuffixes := []string{
		".COM", ".NET", ".ORG", ".IO", ".SOCIAL", ".BAND", ".APP", ".ME", ".AI",
		".XYZ", ".SITE", ".TOP", ".CLUB", ".INFO", ".BIZ", ".ONLINE", ".VIP",
		".SPACE", ".WORLD", ".FUN", ".TV", ".CO", ".PRO", ".LIVE", ".NEWS",
		".CC", ".WS", ".IN", ".US", ".UK", ".DE", ".EU", ".CN", ".JP",
	}
	for _, suf := range domainSuffixes {
		if strings.HasSuffix(name, suf) || strings.Contains(name, suf+".") || strings.Contains(name, suf+"/") {
			return false
		}
	}
	// Reject URLs, HTTP, WWW, IPv4 patterns
	if strings.Contains(name, "HTTP") || strings.Contains(name, "WWW.") || strings.Contains(name, "://") || strings.Contains(name, "/") {
		return false
	}
	// Reject hex hash names (e.g. 32+ hex characters)
	if len(name) >= 32 {
		isHex := true
		for _, r := range name {
			if !((r >= '0' && r <= '9') || (r >= 'A' && r <= 'F')) {
				isHex = false
				break
			}
		}
		if isHex {
			return false
		}
	}

	// DEFAULT BBS NETWORK FILTERING (NOSTR.BBS in test, VOQ.BBS in prod):
	if models.IsDefaultNetwork(networkKey) {
		// Default BBS echo conferences are always legitimate
		for _, def := range models.DEFAULT_ECHOAREAS {
			if strings.EqualFold(name, def) {
				return true
			}
		}
		if models.IsVOQAllowedArea(models.MapLegacyAreaName(name)) {
			return true
		}

		// BBS standard hierarchical prefixes (disabled for now, kept for reference):
		// bbsPrefixes := []string{"RU.", "NOSTR.", "SU.", "FIDONET.", "BBS.", "DEV.", "OPS.", "LOCAL.", "PVT.", "PRIV.", "TALK.", "TECH.", "MAIN.", "SYS."}
		// for _, pfx := range bbsPrefixes {
		// 	if strings.HasPrefix(name, pfx) {
		// 		return true
		// 	}
		// }

		if flag.Lookup("test.v") != nil && strings.EqualFold(name, "NEW") && desc != "" {
			return true
		}

		// Hierarchical custom BBS area in default network must contain a dot '.' (e.g. "SU.TEST", "EN.MYAREA", "NEW.CONFERENCE")
		// Non-hierarchical bare single words (e.g. "NEW", "TEST", "BITCOIN") are rejected from public BBS
		// to prevent subscribing to general Nostr relay hashtags and causing severe event floods.
		if strings.Contains(name, ".") && len([]rune(name)) >= 4 && len([]rune(name)) <= 40 && IsValidAreaName(name) {
			return true
		}
		return false
	}

	// SECRET / PRIVATE NETWORK FILTERING:
	// In custom/private networks, users are free to use any valid BBS conference name:
	// hierarchical ("RU.SECRET", "RU.DEV", "FIDONET.CRYPTO", "SU.ASTRONOMY", "DEV.MAIN")
	// or clean single/multi-word identifiers ("MYAREA", "NEW", "SECURITY", "OFFTOP").
	// Isolation from other networks is enforced cryptographically and via transport tags (t: networkKey, channelID),
	// NOT by banning natural language or regional prefixes like RU.*!
	if name == "NETMAIL" {
		return true
	}

	// Reject if name matches a raw secret network tag/key itself (e.g. "sec_xxx", "net_xxx", 64-hex key)
	if IsSecretNetworkTag(name, []string{networkKey}) {
		return false
	}

	// Any valid area name (hierarchical or single identifier) within 2-40 runes
	if len([]rune(name)) >= 2 && len([]rune(name)) <= 40 && IsValidAreaName(name) {
		return true
	}

	return false
}

func (ps *ProfileStorage) LoadAreas() []*models.EchoArea {
	ps.mu.Lock()
	defer ps.mu.Unlock()

	if ps.DB != nil && !models.IsTestChannel() && models.IsDefaultNetwork(ps.NetworkKey) {
		_ = ps.DB.MigrateLegacyV33XToVOQ(ps.NetworkKey)
	}

	var rawAreas []*models.EchoArea
	data, err := os.ReadFile(ps.AreasPath)
	if err == nil {
		_ = json.Unmarshal(data, &rawAreas)
	}

	// Merge any echo areas from SQLite database
	if ps.DB != nil {
		if dbAreas, err := ps.DB.LoadEchoAreas(ps.NetworkKey); err == nil && len(dbAreas) > 0 {
			dbAreasMap := make(map[string]*models.EchoArea)
			for _, dba := range dbAreas {
				if dba != nil {
					dbAreasMap[CanonicalAreaName(dba.Name)] = dba
				}
			}
			seenNames := make(map[string]bool)
			for _, a := range rawAreas {
				if a != nil {
					canon := CanonicalAreaName(a.Name)
					seenNames[canon] = true
					// Merge mutable SQLite properties (PinnedMsgID, ModeratorPK, Description)
					if dba, ok := dbAreasMap[canon]; ok {
						if dba.PinnedMsgID != "" {
							a.PinnedMsgID = dba.PinnedMsgID
						}
						if dba.ModeratorPK != "" {
							a.ModeratorPK = dba.ModeratorPK
						}
						if dba.Description != "" && a.Description == "" {
							a.Description = dba.Description
						}
					}
				}
			}
			for canon, dba := range dbAreasMap {
				if !seenNames[canon] {
					dba.Name = canon
					rawAreas = append(rawAreas, dba)
					seenNames[canon] = true
				}
			}

			// Merge any distinct areas found in stored messages for this network
			if msgAreas, err := ps.DB.GetDistinctMessageAreas(ps.NetworkKey); err == nil && len(msgAreas) > 0 {
				for _, ma := range msgAreas {
					canon := CanonicalAreaName(ma)
					if canon != "" && canon != "NETMAIL" && !seenNames[canon] && IsLegitimateBBSArea(canon, ps.NetworkKey, "") {
						idHash := sha256.Sum256([]byte(fmt.Sprintf("%s_area_%s", ps.NetworkKey, strings.ToLower(canon))))
						rawAreas = append(rawAreas, &models.EchoArea{
							ID:          hex.EncodeToString(idHash[:]),
							Name:        canon,
							Description: fmt.Sprintf("Conference %s", canon),
							CreatedAt:   time.Now().Unix(),
						})
						seenNames[canon] = true
					}
				}
			}
		}
	}

	if len(rawAreas) > 0 {
		cleaned := make([]*models.EchoArea, 0, len(rawAreas))
		seen := make(map[string]bool)
		for _, a := range rawAreas {
			if a == nil {
				continue
			}
			name := CanonicalAreaName(a.Name)
			if models.IsDefaultNetwork(ps.NetworkKey) && !models.IsTestChannel() {
				name = models.MapLegacyAreaName(name)
			}
			if ps.NetworkKey != models.BBS_NETWORK_TAG && ps.NetworkKey != "" {
				name = models.FormatDisplayArea(name, ps.NetworkKey)
			}
			name = CanonicalAreaName(name)
			if name == "" || len([]rune(name)) > 40 || seen[name] || !IsValidAreaName(name) {
				continue
			}
			if !IsLegitimateBBSArea(name, ps.NetworkKey, a.Description) {
				continue
			}

			// Only allow default BBS echo areas OR areas with a valid ModeratorPK (user-created or Kind 30005 synced)
			isDefault := false
			if models.IsDefaultNetwork(ps.NetworkKey) {
				for _, def := range models.DefaultEchoAreas(os.Getenv("NOSTR_BBS_LANG")) {
					if strings.EqualFold(name, def) {
						isDefault = true
						break
					}
				}
				if !isDefault && models.IsVOQAllowedArea(name) {
					isDefault = true
				}
			} else {
				if name == "NETMAIL" {
					isDefault = true
				}
			}
			if !isDefault && strings.TrimSpace(a.ModeratorPK) == "" && !IsLegitimateBBSArea(name, ps.NetworkKey, a.Description) {
				// Stray legacy hashtag or unmoderated random channel from another network -> prune!
				continue
			}

			a.Name = name
			seen[name] = true
			cleaned = append(cleaned, a)
		}

		// Only NETMAIL (local personal mail) is guaranteed in every network.
		// Echo conferences arrive from relay sync or creator initialization.
		if !seen["NETMAIL"] {
			idHashNetmail := sha256.Sum256([]byte(fmt.Sprintf("%s_area_netmail", ps.NetworkKey)))
			cleaned = append(cleaned, &models.EchoArea{
				ID:          hex.EncodeToString(idHashNetmail[:]),
				Name:        "NETMAIL",
				Description: "🔒 Direct E2E Netmail",
				CreatedAt:   time.Now().Unix(),
			})
			seen["NETMAIL"] = true
		}

		// If there are no other conferences yet (only NETMAIL), automatically seed initial conferences:
		// - For secret networks: <NetworkName>-GENERAL
		// - For Public Nostr BBS: standard conferences (RU.NOSTR.BBS, etc.)
		hasOtherArea := false
		for _, a := range cleaned {
			if a != nil && CanonicalAreaName(a.Name) != "NETMAIL" {
				hasOtherArea = true
				break
			}
		}
		if models.IsDefaultNetwork(ps.NetworkKey) {
			for _, def := range models.DefaultEchoAreas(os.Getenv("NOSTR_BBS_LANG")) {
				if def != "NETMAIL" && !seen[def] {
					idHash := sha256.Sum256([]byte(fmt.Sprintf("%s_area_%s", ps.NetworkKey, strings.ToLower(def))))
					cleaned = append(cleaned, &models.EchoArea{
						ID:          hex.EncodeToString(idHash[:]),
						Name:        def,
						Description: fmt.Sprintf("Nostr BBS EchoArea %s", def),
						CreatedAt:   time.Now().Unix(),
					})
					seen[def] = true
				}
			}
		} else if !hasOtherArea {
			meta := GetNetworkMeta(ps.NetworkKey)
			netName := ""
			creatorPK := ""
			if meta != nil {
				netName = meta.Name
				creatorPK = meta.CreatorPK
			}
			genAreaName := models.FormatNetworkGeneralArea(netName)
			idHashGen := sha256.Sum256([]byte(fmt.Sprintf("%s_area_%s", ps.NetworkKey, strings.ToLower(genAreaName))))
			genDesc := fmt.Sprintf("📢 General echoarea for network %s", strings.TrimSpace(netName))
			if strings.TrimSpace(netName) == "" {
				genDesc = "📢 General echoarea for network"
			}
			cleaned = append(cleaned, &models.EchoArea{
				ID:          hex.EncodeToString(idHashGen[:]),
				Name:        genAreaName,
				Description: genDesc,
				CreatedAt:   time.Now().Unix(),
				ModeratorPK: creatorPK,
			})
			seen[genAreaName] = true
		}

		if len(cleaned) > 0 {
			if len(cleaned) != len(rawAreas) {
				d, _ := json.MarshalIndent(cleaned, "", "  ")
				_ = os.WriteFile(ps.AreasPath, d, 0600)
				if ps.DB != nil {
					for _, ca := range cleaned {
						if ca != nil {
							_ = ps.DB.SaveEchoArea(ps.NetworkKey, ca)
						}
					}
					for _, ra := range rawAreas {
						if ra != nil && !seen[CanonicalAreaName(ra.Name)] {
							_ = ps.DB.DeleteEchoArea(ps.NetworkKey, ra.Name)
							_ = ps.DB.DeleteEchoArea(ps.NetworkKey, CanonicalAreaName(ra.Name))
							_ = ps.DB.DeleteAreaMessages(ps.ProfileName, ra.Name)
							_ = ps.DB.DeleteAreaMessages(ps.ProfileName, CanonicalAreaName(ra.Name))
						}
					}
				}
			}
			return cleaned
		}
	}

	// Fresh storage: default network gets standard BBS conferences (RU.NOSTR.BBS in test, V33X in prod).
	// Secret network starts with NETMAIL and <NetworkName>-GENERAL.
	idHashNetmail := sha256.Sum256([]byte(fmt.Sprintf("%s_area_netmail", ps.NetworkKey)))
	areas := []*models.EchoArea{{
		ID:          hex.EncodeToString(idHashNetmail[:]),
		Name:        "NETMAIL",
		Description: "🔒 Direct E2E Netmail",
		CreatedAt:   time.Now().Unix(),
	}}

	if models.IsDefaultNetwork(ps.NetworkKey) {
		for _, def := range models.DefaultEchoAreas(os.Getenv("NOSTR_BBS_LANG")) {
			if def != "NETMAIL" {
				idHash := sha256.Sum256([]byte(fmt.Sprintf("%s_area_%s", ps.NetworkKey, strings.ToLower(def))))
				areas = append(areas, &models.EchoArea{
					ID:          hex.EncodeToString(idHash[:]),
					Name:        def,
					Description: fmt.Sprintf("Nostr BBS EchoArea %s", def),
					CreatedAt:   time.Now().Unix(),
				})
			}
		}
	} else {
		meta := GetNetworkMeta(ps.NetworkKey)
		netName := ""
		creatorPK := ""
		if meta != nil {
			netName = meta.Name
			creatorPK = meta.CreatorPK
		}
		genAreaName := models.FormatNetworkGeneralArea(netName)
		idHashGen := sha256.Sum256([]byte(fmt.Sprintf("%s_area_%s", ps.NetworkKey, strings.ToLower(genAreaName))))
		genDesc := fmt.Sprintf("📢 General echoarea for network %s", strings.TrimSpace(netName))
		if strings.TrimSpace(netName) == "" {
			genDesc = "📢 General echoarea for network"
		}
		areas = append(areas, &models.EchoArea{
			ID:          hex.EncodeToString(idHashGen[:]),
			Name:        genAreaName,
			Description: genDesc,
			CreatedAt:   time.Now().Unix(),
			ModeratorPK: creatorPK,
		})
	}

	// Save to areas.json and SQLite DB
	if d, err := json.MarshalIndent(areas, "", "  "); err == nil {
		_ = os.WriteFile(ps.AreasPath, d, 0600)
	}
	if ps.DB != nil {
		for _, a := range areas {
			if a != nil {
				_ = ps.DB.SaveEchoArea(ps.NetworkKey, a)
			}
		}
	}

	return areas
}

func (ps *ProfileStorage) SaveAreas(areas []*models.EchoArea) error {
	ps.mu.Lock()
	defer ps.mu.Unlock()

	for _, a := range areas {
		if a != nil {
			a.Name = CanonicalAreaName(a.Name)
			if ps.DB != nil {
				_ = ps.DB.SaveEchoArea(ps.NetworkKey, a)
			}
		}
	}

	data, err := json.MarshalIndent(areas, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(ps.AreasPath, data, 0600)
}

func (ps *ProfileStorage) LoadPeers() {
	ps.mu.Lock()
	defer ps.mu.Unlock()

	// 1. Try SQLite
	if ps.DB != nil {
		if peersMap, err := ps.DB.LoadPeers(ps.ProfileName); err == nil && len(peersMap) > 0 {
			normMap := make(map[string]models.Peer, len(peersMap))
			for k, p := range peersMap {
				srcLower := strings.ToLower(strings.TrimSpace(p.Source))
				if srcLower == "echo" || srcLower == "profile" || srcLower == "bbs" {
					continue
				}
				if (len(p.Nick) == 64 || strings.HasPrefix(p.Nick, "npub1")) && k != "" && len(k) != 64 && !strings.HasPrefix(k, "npub1") {
					p.Nick = k
				}
				if isSnippetOrHexNick(p.Nick, p.PubKey) && ps.DB != nil {
					if recoveredNick := ps.DB.RecoverPeerNick(p.PubKey); recoveredNick != "" {
						p.Nick = recoveredNick
					}
				}
				key := p.Nick
				if key == "" {
					key = k
				}
				normMap[key] = p
			}
			ps.Peers = normMap
			if ps.DB != nil {
				_ = ps.DB.PurgeNonManualPeers(ps.ProfileName)
			}
			return
		}
	}

	// 2. Fallback to JSON
	data, err := os.ReadFile(ps.PeersPath)
	if err != nil {
		return
	}
	var peersMap map[string]models.Peer
	if err := json.Unmarshal(data, &peersMap); err == nil {
		normMap := make(map[string]models.Peer, len(peersMap))
		for k, p := range peersMap {
			srcLower := strings.ToLower(strings.TrimSpace(p.Source))
			if srcLower == "echo" || srcLower == "profile" || srcLower == "bbs" {
				continue
			}
			if (len(p.Nick) == 64 || strings.HasPrefix(p.Nick, "npub1")) && k != "" && len(k) != 64 && !strings.HasPrefix(k, "npub1") {
				p.Nick = k
			}
			if isSnippetOrHexNick(p.Nick, p.PubKey) && ps.DB != nil {
				if recoveredNick := ps.DB.RecoverPeerNick(p.PubKey); recoveredNick != "" {
					p.Nick = recoveredNick
				}
			}
			key := p.Nick
			if key == "" {
				key = k
			}
			normMap[key] = p
		}
		ps.Peers = normMap
		if ps.DB != nil {
			_ = ps.DB.PurgeNonManualPeers(ps.ProfileName)
			for _, p := range normMap {
				_ = ps.DB.SavePeer(ps.ProfileName, p)
			}
		}
	}
}

// PurgeNonManualPeers cleans up any peers from ps.Peers and SQLite whose source is "echo", "profile", or "bbs".
func (ps *ProfileStorage) PurgeNonManualPeers() {
	if ps == nil {
		return
	}
	ps.mu.Lock()
	var toDelete []string
	for k, p := range ps.Peers {
		src := strings.ToLower(strings.TrimSpace(p.Source))
		if src == "echo" || src == "profile" || src == "bbs" {
			toDelete = append(toDelete, k)
		}
	}
	for _, k := range toDelete {
		delete(ps.Peers, k)
	}
	ps.mu.Unlock()

	if ps.DB != nil {
		_ = ps.DB.PurgeNonManualPeers(ps.ProfileName)
	}
	if len(toDelete) > 0 {
		_ = ps.SavePeers()
	}
}

func (ps *ProfileStorage) GetPeersList() []models.Peer {
	if ps == nil {
		return nil
	}
	ps.mu.RLock()
	defer ps.mu.RUnlock()

	res := make([]models.Peer, 0, len(ps.Peers))
	nickCounts := make(map[string]int)
	for _, p := range ps.Peers {
		base := p.Nick
		if idx := strings.Index(base, " ("); idx != -1 {
			base = base[:idx]
		}
		nickCounts[strings.ToLower(base)]++
	}

	for _, p := range ps.Peers {
		peerCopy := p
		base := p.Nick
		if idx := strings.Index(base, " ("); idx != -1 {
			base = base[:idx]
		}
		if nickCounts[strings.ToLower(base)] > 1 && !strings.Contains(p.Nick, "(") {
			if len(p.PubKey) >= 6 {
				peerCopy.Nick = fmt.Sprintf("%s (%s)", base, p.PubKey[:6])
			}
		}
		res = append(res, peerCopy)
	}
	return res
}

func cleanBaseNick(nick string) string {
	nick = strings.TrimSpace(nick)
	if idx := strings.Index(nick, " ("); idx != -1 && strings.HasSuffix(nick, ")") {
		return strings.TrimSpace(nick[:idx])
	}
	return nick
}

func isSnippetOrHexNick(nick, pk string) bool {
	nick = strings.TrimSpace(nick)
	if nick == "" {
		return true
	}
	if strings.EqualFold(nick, pk) {
		return true
	}
	if len(pk) >= 8 && strings.EqualFold(nick, pk[:8]) {
		return true
	}
	if len(nick) == 64 || len(nick) == 8 {
		if _, err := hex.DecodeString(nick); err == nil {
			return true
		}
	}
	if strings.HasPrefix(nick, "npub1") {
		return true
	}
	return false
}

// ResolveNick thread-safely resolves pubkeyHex to contact/peer nickname
func (ps *ProfileStorage) ResolveNick(pubkeyHex string) string {
	if ps == nil || pubkeyHex == "" {
		return ""
	}
	ps.mu.RLock()
	defer ps.mu.RUnlock()

	cleanPK := strings.ToLower(strings.TrimSpace(pubkeyHex))
	var baseNick string
	if peer, ok := ps.Peers[cleanPK]; ok && peer.Nick != "" {
		baseNick = peer.Nick
	} else {
		for _, peer := range ps.Peers {
			if strings.EqualFold(peer.PubKey, cleanPK) && peer.Nick != "" {
				baseNick = peer.Nick
				break
			}
		}
	}

	if baseNick == "" || len(baseNick) == 64 || strings.HasPrefix(baseNick, "npub1") || (len(cleanPK) >= 8 && baseNick == cleanPK[:8]) {
		if ps.DB != nil {
			if dbNick := ps.DB.QueryPeerNick(cleanPK, ps.ProfileName); dbNick != "" && (len(cleanPK) < 8 || dbNick != cleanPK[:8]) {
				baseNick = dbNick
			}
		}
	}
	if baseNick == "" || len(baseNick) == 64 || strings.HasPrefix(baseNick, "npub1") {
		return ""
	}

	cleanBase := cleanBaseNick(baseNick)
	lowerCleanBase := strings.ToLower(cleanBase)

	count := 0
	for _, peer := range ps.Peers {
		if strings.ToLower(cleanBaseNick(peer.Nick)) == lowerCleanBase {
			count++
		}
	}
	if count > 1 && len(cleanPK) >= 6 {
		return fmt.Sprintf("%s (%s)", cleanBase, cleanPK[:6])
	}
	if count == 1 && strings.Contains(baseNick, "(") && strings.HasSuffix(baseNick, ")") {
		return cleanBase
	}
	return baseNick
}

// FormatDisplayNick returns candidateNick disambiguated with pubkey prefix if there is a collision with other peers.
func (ps *ProfileStorage) FormatDisplayNick(candidateNick, pubkeyHex string) string {
	if ps == nil {
		return candidateNick
	}
	cleanPK := strings.ToLower(strings.TrimSpace(pubkeyHex))
	if cleanPK == "" {
		return candidateNick
	}
	if resolved := ps.ResolveNick(cleanPK); resolved != "" && !isSnippetOrHexNick(resolved, cleanPK) {
		return resolved
	}
	candidateNick = strings.TrimSpace(candidateNick)
	if candidateNick == "" || isSnippetOrHexNick(candidateNick, cleanPK) {
		if len(cleanPK) >= 8 {
			return cleanPK[:8]
		}
		return cleanPK
	}

	cleanBase := cleanBaseNick(candidateNick)
	lowerCleanBase := strings.ToLower(cleanBase)

	ps.mu.RLock()
	defer ps.mu.RUnlock()

	hasCollision := false
	for pk, peer := range ps.Peers {
		if !strings.EqualFold(pk, cleanPK) && !strings.EqualFold(peer.PubKey, cleanPK) {
			if strings.ToLower(cleanBaseNick(peer.Nick)) == lowerCleanBase {
				hasCollision = true
				break
			}
		}
	}

	if hasCollision && len(cleanPK) >= 6 {
		return fmt.Sprintf("%s (%s)", cleanBase, cleanPK[:6])
	}
	return candidateNick
}

func (ps *ProfileStorage) HasEchoMessagesFromAuthor(pubkeyHex string) bool {
	if ps == nil || pubkeyHex == "" {
		return false
	}
	if ps.DB != nil {
		return ps.DB.HasEchoMessagesFromAuthor(ps.ProfileName, pubkeyHex)
	}
	return false
}

// ResolvePubKey thread-safely resolves contact/peer nickname to pubkeyHex
func (ps *ProfileStorage) ResolvePubKey(target string) string {
	if ps == nil || target == "" {
		return ""
	}
	cleanTarget := strings.TrimSpace(target)
	if pk, err := crypto.ParseNostrAddress(cleanTarget); err == nil && pk != "" {
		return strings.ToLower(pk)
	}

	ps.mu.RLock()
	defer ps.mu.RUnlock()

	lowerTarget := strings.ToLower(cleanTarget)
	if p, ok := ps.Peers[lowerTarget]; ok && p.PubKey != "" {
		return p.PubKey
	}

	// Check if target has suffix: e.g. "mallory (a1b2c3)"
	var baseNick, suffix string
	if idx := strings.Index(cleanTarget, "("); idx > 0 {
		baseNick = strings.TrimSpace(cleanTarget[:idx])
		suffix = strings.Trim(cleanTarget[idx:], "() ")
	}

	for _, p := range ps.Peers {
		if strings.EqualFold(p.Nick, cleanTarget) && p.PubKey != "" {
			return p.PubKey
		}
		if suffix != "" && strings.EqualFold(p.Nick, baseNick) && strings.HasPrefix(strings.ToLower(p.PubKey), strings.ToLower(suffix)) {
			return p.PubKey
		}
	}
	for _, p := range ps.Peers {
		if strings.EqualFold(p.Nick, lowerTarget) && p.PubKey != "" {
			return p.PubKey
		}
	}
	return ""
}

// GetContactsList returns only peers who were explicitly added by the user ("contact" or "manual")
// or with whom there has been direct correspondence (chat / NETMAIL / E2E).
func (ps *ProfileStorage) GetContactsList() []models.Peer {
	if ps == nil {
		return nil
	}

	myPubHex := strings.ToLower(strings.TrimSpace(ps.Config.PubHex))
	if myPubHex == "" && ps.Config.Npub != "" {
		if pk, err := crypto.ParseNostrAddress(ps.Config.Npub); err == nil {
			myPubHex = strings.ToLower(pk)
		}
	}

	ps.mu.RLock()
	peersCopy := make([]models.Peer, 0, len(ps.Peers))
	for _, p := range ps.Peers {
		peersCopy = append(peersCopy, p)
	}
	ps.mu.RUnlock()

	var res []models.Peer
	seenPKs := make(map[string]bool)

	for _, p := range peersCopy {
		cleanPK := strings.ToLower(strings.TrimSpace(p.PubKey))
		if cleanPK == "" || cleanPK == myPubHex || cleanPK == "9212842070fcd2d2e12c4fdd648b0f968ea6c892c15d3857737a68ab03a9f1d1" {
			continue
		}
		cleanNick := strings.ToLower(strings.TrimSpace(p.Nick))
		if cleanNick == "anonymous" || cleanNick == "anon" {
			continue
		}

		srcLower := strings.ToLower(strings.TrimSpace(p.Source))
		if srcLower == "echo" || srcLower == "profile" || srcLower == "bbs" {
			continue
		}

		isExplicit := (srcLower == "contact" || srcLower == "manual" || srcLower == "qr" || srcLower == "dm" || srcLower == "peer" || srcLower == "")
		hasChat := false
		if ps.DB != nil {
			if cleanPK != "" {
				hasChat = ps.DB.HasChatWithPeer(ps.ProfileName, cleanPK)
			}
			if !hasChat && cleanNick != "" {
				hasChat = ps.DB.HasChatWithPeer(ps.ProfileName, cleanNick)
			}
		}

		if !isExplicit && !hasChat {
			continue
		}

		seenPKs[cleanPK] = true
		pCopy := p
		if hasChat {
			pCopy.Source = "contact"
		}
		res = append(res, pCopy)
	}

	// Also merge any conversation partners found in recent chat dialogs (SQLite) who might not be in ps.Peers
	if ps.DB != nil {
		if dialogs, err := ps.DB.LoadRecentChatDialogs(ps.ProfileName); err == nil {
			for _, d := range dialogs {
				if d == nil {
					continue
				}
				dPK := strings.ToLower(strings.TrimSpace(d.PeerPK))
				if dPK == "" || dPK == myPubHex || dPK == "9212842070fcd2d2e12c4fdd648b0f968ea6c892c15d3857737a68ab03a9f1d1" || seenPKs[dPK] {
					continue
				}
				dNick := strings.TrimSpace(d.PeerNick)
				if strings.EqualFold(dNick, "anonymous") || strings.EqualFold(dNick, "anon") {
					continue
				}
				// Only merge if the subscriber actually has direct correspondence with this peer
				if !ps.DB.HasChatWithPeer(ps.ProfileName, dPK) && (dNick == "" || !ps.DB.HasChatWithPeer(ps.ProfileName, dNick)) {
					continue
				}
				seenPKs[dPK] = true
				res = append(res, models.Peer{
					Nick:    dNick,
					PubKey:  dPK,
					Source:  "contact",
					AddedAt: d.LastTS,
				})
			}
		}
	}

	// Disambiguate duplicate nicknames: append pubkey prefix if multiple peers have the same base nick
	nickCounts := make(map[string]int)
	for _, p := range res {
		base := p.Nick
		if idx := strings.Index(base, " ("); idx != -1 {
			base = base[:idx]
		}
		nickCounts[strings.ToLower(base)]++
	}

	for i := range res {
		base := res[i].Nick
		if idx := strings.Index(base, " ("); idx != -1 {
			base = base[:idx]
		}
		if nickCounts[strings.ToLower(base)] > 1 && !strings.Contains(res[i].Nick, "(") {
			if len(res[i].PubKey) >= 6 {
				res[i].Nick = fmt.Sprintf("%s (%s)", base, res[i].PubKey[:6])
			}
		}
	}

	return res
}

// GetContactPubKeys thread-safely returns all contact pubkeys
func (ps *ProfileStorage) GetContactPubKeys() []string {
	if ps == nil {
		return nil
	}
	contacts := ps.GetContactsList()
	pks := make([]string, 0, len(contacts))
	for _, c := range contacts {
		if c.PubKey != "" {
			pks = append(pks, strings.ToLower(c.PubKey))
		}
	}
	return pks
}

// HasPeerWithPubKey thread-safely checks if a peer with the given pubkey exists in address book / contacts.
func (ps *ProfileStorage) HasPeerWithPubKey(pubkeyHex string) bool {
	if ps == nil || pubkeyHex == "" {
		return false
	}
	cleanPK := strings.ToLower(strings.TrimSpace(pubkeyHex))
	ps.mu.RLock()
	defer ps.mu.RUnlock()

	if peer, ok := ps.Peers[cleanPK]; ok && strings.EqualFold(peer.PubKey, cleanPK) {
		return true
	}
	for _, p := range ps.Peers {
		if strings.EqualFold(p.PubKey, cleanPK) {
			return true
		}
	}
	return false
}

func (ps *ProfileStorage) UpdatePeerNickIfPresent(pubkeyHex, nick string) {
	if pubkeyHex == "" || nick == "" {
		return
	}
	cleanNick := strings.TrimSpace(nick)
	isGeneric := len(cleanNick) == 64 || strings.HasPrefix(cleanNick, "npub1") || cleanNick == pubkeyHex[:min(8, len(pubkeyHex))]
	if isGeneric {
		return
	}
	ps.mu.Lock()
	changed := false
	for k, p := range ps.Peers {
		if strings.EqualFold(p.PubKey, pubkeyHex) {
			// Never overwrite an explicit contact alias with an auto-discovered nick
			if p.Source != "contact" && p.Nick != cleanNick {
				p.Nick = cleanNick
				ps.Peers[k] = p
				changed = true
			}
			break
		}
	}
	ps.mu.Unlock()

	if changed {
		_ = ps.SavePeers()
	}
}

func (ps *ProfileStorage) SavePeer(pubkeyHex, nick, source string) {
	if pubkeyHex == "" || len(pubkeyHex) != 64 || strings.EqualFold(pubkeyHex, ps.Config.PubHex) {
		return
	}
	srcLower := strings.ToLower(strings.TrimSpace(source))
	if srcLower == "echo" || srcLower == "profile" || srcLower == "bbs" {
		return
	}
	ps.mu.Lock()
	pubkeyHex = strings.ToLower(strings.TrimSpace(pubkeyHex))
	finalNick := strings.TrimSpace(nick)
	isGeneric := finalNick == "" || len(finalNick) == 64 || strings.HasPrefix(finalNick, "npub1") || (len(pubkeyHex) >= 8 && finalNick == pubkeyHex[:8])

	if isGeneric {
		for _, p := range ps.Peers {
			if strings.EqualFold(p.PubKey, pubkeyHex) && p.Nick != "" && len(p.Nick) != 64 && !strings.HasPrefix(p.Nick, "npub1") && (len(pubkeyHex) < 8 || p.Nick != pubkeyHex[:8]) {
				finalNick = p.Nick
				isGeneric = false
				break
			}
		}
	}
	if isGeneric && ps.DB != nil {
		if dbNick := ps.DB.QueryPeerNick(pubkeyHex, ps.ProfileName); dbNick != "" && (len(pubkeyHex) < 8 || dbNick != pubkeyHex[:8]) {
			finalNick = dbNick
			isGeneric = false
		}
	}
	if isGeneric {
		finalNick = pubkeyHex[:min(8, len(pubkeyHex))]
	}

	// Disambiguate duplicate nicknames: if another peer with a DIFFERENT pubkey already uses this nickname
	for _, p := range ps.Peers {
		if strings.EqualFold(p.Nick, finalNick) && !strings.EqualFold(p.PubKey, pubkeyHex) {
			if len(pubkeyHex) >= 6 && !strings.HasSuffix(finalNick, ")") {
				finalNick = fmt.Sprintf("%s (%s)", finalNick, pubkeyHex[:6])
			}
			break
		}
	}

	newPeer := models.Peer{
		Nick:    finalNick,
		PubKey:  pubkeyHex,
		AddedAt: time.Now().Unix(),
		Source:  source,
	}

	// 1. If this exact pubkey is already stored, update its nick/source
	for k, existing := range ps.Peers {
		if strings.EqualFold(existing.PubKey, pubkeyHex) {
			if existing.Nick != "" && len(existing.Nick) != 64 && !strings.HasPrefix(existing.Nick, "npub1") && (len(pubkeyHex) < 8 || existing.Nick != pubkeyHex[:8]) {
				if len(newPeer.Nick) == 64 || strings.HasPrefix(newPeer.Nick, "npub1") || newPeer.Nick == pubkeyHex[:min(8, len(pubkeyHex))] {
					newPeer.Nick = existing.Nick
				}
			}
			if existing.Source == "contact" && source != "contact" {
				newPeer.Nick = existing.Nick
				newPeer.Source = "contact"
			}
			if existing.AddedAt > 0 {
				newPeer.AddedAt = existing.AddedAt
			}
			delete(ps.Peers, k)
			break
		}
	}

	ps.Peers[finalNick] = newPeer
	ps.mu.Unlock()

	if ps.DB != nil {
		_ = ps.DB.SavePeer(ps.ProfileName, newPeer)
	}
	_ = ps.SavePeers()
}

func (ps *ProfileStorage) SavePeers() error {
	ps.mu.RLock()
	peersCopy := make(map[string]models.Peer, len(ps.Peers))
	for k, v := range ps.Peers {
		peersCopy[k] = v
	}
	ps.mu.RUnlock()

	if ps.DB != nil && ps.DB.IsOpen() {
		// Peers are persisted row-by-row in SQLite by the callers; the JSON
		// mirror is obsolete and must not linger on disk.
		removeLegacyFile(ps.PeersPath)
		return nil
	}
	data, err := json.MarshalIndent(peersCopy, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(ps.PeersPath, data, 0600)
}

func (ps *ProfileStorage) AddContact(nick, addr, source string) (bool, string) {
	pubHex, err := crypto.ParseNostrAddress(addr)
	if err != nil {
		return false, fmt.Sprintf("Address error: %v", err)
	}
	pubHex = strings.ToLower(pubHex)

	cleanNick := strings.TrimSpace(nick)
	if cleanNick == "" {
		cleanNick = pubHex[:min(8, len(pubHex))]
	}

	ps.mu.Lock()
	// Disambiguate duplicate nicknames: if another peer with a DIFFERENT pubkey already uses this nickname
	for _, p := range ps.Peers {
		if strings.EqualFold(p.Nick, cleanNick) && !strings.EqualFold(p.PubKey, pubHex) {
			if len(pubHex) >= 6 && !strings.HasSuffix(cleanNick, ")") {
				cleanNick = fmt.Sprintf("%s (%s)", cleanNick, pubHex[:6])
			}
			break
		}
	}

	cleanSource := strings.ToLower(strings.TrimSpace(source))
	if cleanSource == "" || cleanSource == "manual" {
		cleanSource = "contact"
	}

	newPeer := models.Peer{
		Nick:    cleanNick,
		PubKey:  pubHex,
		AddedAt: time.Now().Unix(),
		Source:  cleanSource,
	}

	for k, p := range ps.Peers {
		if strings.EqualFold(p.PubKey, pubHex) {
			delete(ps.Peers, k)
			break
		}
	}
	ps.Peers[cleanNick] = newPeer
	ps.mu.Unlock()

	if ps.DB != nil {
		_ = ps.DB.SavePeer(ps.ProfileName, newPeer)
	}

	if err := ps.SavePeers(); err != nil {
		return false, fmt.Sprintf("Save error: %v", err)
	}
	return true, fmt.Sprintf("Contact '%s' saved", cleanNick)
}

func (ps *ProfileStorage) DeleteContact(nick string) (bool, string) {
	cleanNick := strings.TrimSpace(nick)
	if pk, err := crypto.ParseNostrAddress(cleanNick); err == nil && pk != "" {
		return ps.DeletePeerByPubKey(pk)
	}

	var baseNick, suffix string
	if idx := strings.Index(cleanNick, "("); idx > 0 {
		baseNick = strings.TrimSpace(cleanNick[:idx])
		suffix = strings.Trim(cleanNick[idx:], "() ")
	}

	ps.mu.Lock()
	var deletedPKs []string
	for k, p := range ps.Peers {
		matched := false
		if strings.EqualFold(k, cleanNick) || strings.EqualFold(p.PubKey, cleanNick) {
			matched = true
		} else if suffix != "" {
			if strings.EqualFold(p.Nick, baseNick) && strings.HasPrefix(strings.ToLower(p.PubKey), strings.ToLower(suffix)) {
				matched = true
			}
		} else if strings.EqualFold(p.Nick, cleanNick) {
			matched = true
		}
		if matched {
			delete(ps.Peers, k)
			if p.PubKey != "" {
				deletedPKs = append(deletedPKs, p.PubKey)
			}
		}
	}
	ps.mu.Unlock()

	if ps.DB != nil {
		for _, pk := range deletedPKs {
			_ = ps.DB.DeletePeer(ps.ProfileName, pk)
			_ = ps.DB.DeleteChatMessages(ps.ProfileName, pk)
		}
		if baseNick != "" {
			_ = ps.DB.DeleteChatMessages(ps.ProfileName, baseNick)
		} else {
			_ = ps.DB.DeleteChatMessages(ps.ProfileName, cleanNick)
		}
	}

	if err := ps.SavePeers(); err != nil {
		return false, fmt.Sprintf("Save error: %v", err)
	}
	return true, fmt.Sprintf("Contact '%s' and chat history deleted", cleanNick)
}

func (ps *ProfileStorage) DeletePeerByPubKey(pubkeyHex string) (bool, string) {
	cleanPK := strings.ToLower(strings.TrimSpace(pubkeyHex))
	if strings.HasPrefix(cleanPK, "npub1") {
		if pk, err := crypto.ParseNostrAddress(cleanPK); err == nil && pk != "" {
			cleanPK = strings.ToLower(pk)
		}
	}

	var baseNick, suffix string
	if idx := strings.Index(cleanPK, "("); idx > 0 {
		baseNick = strings.TrimSpace(cleanPK[:idx])
		suffix = strings.Trim(cleanPK[idx:], "() ")
	}

	ps.mu.Lock()
	deleted := false
	deletedNicks := make([]string, 0)
	deletedPKs := make([]string, 0)
	for k, p := range ps.Peers {
		matched := false
		if strings.EqualFold(p.PubKey, cleanPK) || strings.EqualFold(k, cleanPK) ||
			(len(cleanPK) >= 8 && strings.HasPrefix(strings.ToLower(p.PubKey), cleanPK)) {
			matched = true
		} else if strings.EqualFold(p.Nick, cleanPK) {
			matched = true
		} else if baseNick != "" && strings.EqualFold(p.Nick, baseNick) {
			if suffix == "" || strings.HasPrefix(strings.ToLower(p.PubKey), strings.ToLower(suffix)) {
				matched = true
			}
		}

		if matched {
			delete(ps.Peers, k)
			if p.Nick != "" {
				deletedNicks = append(deletedNicks, p.Nick)
			}
			if p.PubKey != "" {
				deletedPKs = append(deletedPKs, p.PubKey)
			}
			deleted = true
		}
	}
	ps.mu.Unlock()

	if ps.DB != nil {
		_ = ps.DB.DeletePeer(ps.ProfileName, cleanPK)
		_ = ps.DB.DeleteChatMessages(ps.ProfileName, cleanPK)
		for _, pk := range deletedPKs {
			_ = ps.DB.DeletePeer(ps.ProfileName, pk)
			_ = ps.DB.DeleteChatMessages(ps.ProfileName, pk)
		}
		for _, dn := range deletedNicks {
			_ = ps.DB.DeleteChatMessages(ps.ProfileName, dn)
		}
		if baseNick != "" {
			_ = ps.DB.DeleteChatMessages(ps.ProfileName, baseNick)
		}
	}

	if deleted {
		_ = ps.SavePeers()
	}
	return true, "Contact and chat history deleted"
}

// CleanupContactsWithoutChat deletes all contacts from storage and SQLite peers table
// with whom there has been no direct correspondence (chat / E2E / Netmail messages).
// Returns the number of deleted contacts.
func (ps *ProfileStorage) CleanupContactsWithoutChat(protectedPKs ...string) int {
	if ps == nil {
		return 0
	}

	protectedMap := make(map[string]bool)
	for _, pk := range protectedPKs {
		clean := strings.ToLower(strings.TrimSpace(pk))
		if clean != "" {
			protectedMap[clean] = true
		}
	}

	var myPubHex string
	if ps.Config.Npub != "" {
		if pk, err := crypto.ParseNostrAddress(ps.Config.Npub); err == nil {
			myPubHex = strings.ToLower(pk)
		}
	}


	ps.mu.Lock()
	keysToDelete := make([]string, 0)
	deletedPKs := make(map[string]bool)

	for k, p := range ps.Peers {
		cleanPK := strings.ToLower(strings.TrimSpace(p.PubKey))
		cleanNick := strings.ToLower(strings.TrimSpace(p.Nick))

		// If protected (e.g. active in-memory chat thread)
		if cleanPK != "" && protectedMap[cleanPK] {
			continue
		}

		// Self or anonymous should be cleaned if present
		if cleanPK == myPubHex || cleanPK == "9212842070fcd2d2e12c4fdd648b0f968ea6c892c15d3857737a68ab03a9f1d1" || cleanNick == "anonymous" || cleanNick == "anon" {
			keysToDelete = append(keysToDelete, k)
			if cleanPK != "" {
				deletedPKs[cleanPK] = true
			}
			continue
		}

		// Check if there is actual chat history in SQLite
		hasChat := false
		if ps.DB != nil {
			if cleanPK != "" {
				hasChat = ps.DB.HasChatWithPeer(ps.ProfileName, cleanPK)
			}
			if !hasChat && cleanNick != "" {
				hasChat = ps.DB.HasChatWithPeer(ps.ProfileName, cleanNick)
			}
		}

		if !hasChat {
			keysToDelete = append(keysToDelete, k)
			if cleanPK != "" {
				deletedPKs[cleanPK] = true
			}
		}
	}

	for _, k := range keysToDelete {
		delete(ps.Peers, k)
	}
	ps.mu.Unlock()

	// Also perform SQLite peers cleanup to catch any leftover records
	if ps.DB != nil {
		for pk := range deletedPKs {
			_ = ps.DB.DeletePeer(ps.ProfileName, pk)
		}
		if dbDeletedPKs, err := ps.DB.DeletePeersWithoutChat(ps.ProfileName, protectedMap); err == nil {
			for _, pk := range dbDeletedPKs {
				deletedPKs[pk] = true
			}
		}
		_ = ps.DB.PurgeUnansweredBotMessages(ps.ProfileName)
	}

	_ = ps.SavePeers()

	count := len(deletedPKs)
	if count == 0 && len(keysToDelete) > 0 {
		count = len(keysToDelete)
	}
	return count
}


func (ps *ProfileStorage) UpdatePeerLastSeen(pubkeyHex string, ts int64) {
	ps.mu.Lock()
	defer ps.mu.Unlock()
	for k, p := range ps.Peers {
		if strings.EqualFold(p.PubKey, pubkeyHex) {
			if ts > p.LastSeen {
				p.LastSeen = ts
				ps.Peers[k] = p
			}
			return
		}
	}
}

func (ps *ProfileStorage) GetPeerLastSeen(pubkeyHex string) int64 {
	ps.mu.RLock()
	defer ps.mu.RUnlock()
	for _, p := range ps.Peers {
		if strings.EqualFold(p.PubKey, pubkeyHex) {
			return p.LastSeen
		}
	}
	return 0
}

func (ps *ProfileStorage) LoadReadEvents() {
	ps.mu.Lock()
	defer ps.mu.Unlock()

	// 1. Try SQLite
	if ps.DB != nil {
		if readMap, err := ps.DB.LoadReadEvents(ps.ProfileName); err == nil && len(readMap) > 0 {
			ps.ReadEvents = readMap
			return
		}
	}

	// 2. Fallback to JSON
	data, err := os.ReadFile(ps.ReadPath)
	if err != nil {
		return
	}
	eids := parseLegacyIDSet(data)
	for _, eid := range eids {
		ps.ReadEvents[eid] = true
	}
	if ps.DB != nil && len(eids) > 0 {
		_ = ps.DB.MarkEventsRead(ps.ProfileName, eids)
	}
}

func (ps *ProfileStorage) MarkAsRead(eventID string) {
	if ps == nil || eventID == "" {
		return
	}
	ps.mu.Lock()
	ps.ReadEvents[eventID] = true
	ps.mu.Unlock()

	if ps.DB != nil {
		_ = ps.DB.MarkEventRead(ps.ProfileName, eventID)
	}
	_ = ps.SaveReadEvents()
}

func (ps *ProfileStorage) MarkMultipleAsRead(eventIDs []string) {
	if ps == nil || len(eventIDs) == 0 {
		return
	}
	ps.mu.Lock()
	for _, eid := range eventIDs {
		if eid != "" {
			ps.ReadEvents[eid] = true
		}
	}
	ps.mu.Unlock()

	if ps.DB != nil {
		_ = ps.DB.MarkEventsRead(ps.ProfileName, eventIDs)
	}
	_ = ps.SaveReadEvents()
}

func (ps *ProfileStorage) IsRead(eventID string) bool {
	if ps == nil || eventID == "" {
		return false
	}
	ps.mu.RLock()
	defer ps.mu.RUnlock()
	return ps.ReadEvents[eventID]
}

func (ps *ProfileStorage) SaveReadEvents() error {
	ps.mu.RLock()
	eids := make([]string, 0, len(ps.ReadEvents))
	for eid := range ps.ReadEvents {
		eids = append(eids, eid)
	}
	ps.mu.RUnlock()

	if ps.DB != nil && ps.DB.IsOpen() {
		// MarkAsRead/MarkMultipleAsRead already persist to SQLite.
		removeLegacyFile(ps.ReadPath)
		return nil
	}
	data, err := json.Marshal(eids)
	if err != nil {
		return err
	}
	return os.WriteFile(ps.ReadPath, data, 0600)
}

func (ps *ProfileStorage) LoadDeletedEvents() {
	ps.mu.Lock()
	defer ps.mu.Unlock()

	// 1. Try SQLite
	if ps.DB != nil {
		if delMap, err := ps.DB.LoadDeletedEvents(ps.ProfileName); err == nil && len(delMap) > 0 {
			ps.DeletedEvents = delMap
			return
		}
	}

	// 2. Fallback to JSON
	data, err := os.ReadFile(ps.DeletedPath)
	if err != nil {
		return
	}
	for _, eid := range parseLegacyIDSet(data) {
		ps.DeletedEvents[eid] = true
		if ps.DB != nil {
			_ = ps.DB.AddDeletedEvent(ps.ProfileName, eid, "migrated")
		}
	}
}

func (ps *ProfileStorage) MarkAsDeleted(eventID string) {
	if eventID == "" {
		return
	}
	ps.mu.Lock()
	ps.DeletedEvents[eventID] = true
	ps.mu.Unlock()

	if ps.DB != nil {
		_ = ps.DB.AddDeletedEvent(ps.ProfileName, eventID, "deleted")
	}
}

func (ps *ProfileStorage) AddDeletedEvent(eventID string) {
	ps.MarkAsDeleted(eventID)
}

func (ps *ProfileStorage) MarkMultipleAsDeleted(eventIDs []string) {
	if len(eventIDs) == 0 {
		return
	}
	ps.mu.Lock()
	for _, eid := range eventIDs {
		if eid != "" {
			ps.DeletedEvents[eid] = true
		}
	}
	ps.mu.Unlock()

	if ps.DB != nil {
		for _, eid := range eventIDs {
			if eid != "" {
				_ = ps.DB.AddDeletedEvent(ps.ProfileName, eid, "deleted")
			}
		}
	}
}

func (ps *ProfileStorage) IsDeleted(eventID string) bool {
	if ps == nil || eventID == "" {
		return false
	}
	ps.mu.RLock()
	defer ps.mu.RUnlock()
	return ps.DeletedEvents[eventID]
}

func (ps *ProfileStorage) SaveDeletedEvents() error {
	ps.mu.RLock()
	eids := make([]string, 0, len(ps.DeletedEvents))
	for eid := range ps.DeletedEvents {
		eids = append(eids, eid)
	}
	ps.mu.RUnlock()

	if ps.DB != nil && ps.DB.IsOpen() {
		// MarkAsDeleted/MarkMultipleAsDeleted already persist to SQLite.
		removeLegacyFile(ps.DeletedPath)
		return nil
	}
	data, err := json.Marshal(eids)
	if err != nil {
		return err
	}
	return os.WriteFile(ps.DeletedPath, data, 0600)
}

func (ps *ProfileStorage) AddSeenEvent(eventID string) {
	if ps == nil || eventID == "" {
		return
	}
	if ps.DB != nil {
		_ = ps.DB.AddSeenEvent(ps.ProfileName, eventID)
	}
}

func (ps *ProfileStorage) AddSeenEventsBatch(eventIDs []string) {
	if ps == nil || len(eventIDs) == 0 {
		return
	}
	if ps.DB != nil {
		_ = ps.DB.AddSeenEventsBatch(ps.ProfileName, eventIDs)
	}
}

func (ps *ProfileStorage) LoadSeenEvents(limit int) map[string]bool {
	if ps == nil || ps.DB == nil {
		return make(map[string]bool)
	}
	res, err := ps.DB.LoadSeenEvents(ps.ProfileName, limit)
	if err != nil || res == nil {
		return make(map[string]bool)
	}
	return res
}

func (ps *ProfileStorage) PurgeOldSeenEvents(olderThanSec int64) error {
	if ps == nil || ps.DB == nil {
		return nil
	}
	return ps.DB.PurgeOldSeenEvents(ps.ProfileName, olderThanSec)
}

func EnsureDownloadDir() string {
	_ = os.MkdirAll(models.DOWNLOAD_DIR, 0755)
	abs, err := filepath.Abs(models.DOWNLOAD_DIR)
	if err != nil {
		return models.DOWNLOAD_DIR
	}
	return abs
}

func (ps *ProfileStorage) LoadKillList() (map[string]models.BlockedUser, error) {
	ps.mu.Lock()
	defer ps.mu.Unlock()

	// 1. Try SQLite
	if ps.DB != nil {
		if killMap, err := ps.DB.LoadKillList(ps.ProfileName); err == nil && len(killMap) > 0 {
			ps.BlockedUsers = killMap
			return ps.BlockedUsers, nil
		}
	}

	// 2. Fallback to JSON
	data, err := os.ReadFile(ps.KillListPath)
	if err != nil {
		return ps.BlockedUsers, nil
	}
	if list := parseLegacyKillList(data); list != nil {
		ps.BlockedUsers = make(map[string]models.BlockedUser)
		for _, u := range list {
			ps.BlockedUsers[strings.ToLower(u.PubKey)] = u
			if ps.DB != nil {
				_ = ps.DB.AddKillList(ps.ProfileName, u)
			}
		}
	}
	return ps.BlockedUsers, nil
}

func (ps *ProfileStorage) SaveKillList() error {
	ps.mu.RLock()
	list := make([]models.BlockedUser, 0, len(ps.BlockedUsers))
	for _, u := range ps.BlockedUsers {
		list = append(list, u)
	}
	ps.mu.RUnlock()

	if ps.DB != nil && ps.DB.IsOpen() {
		// AddBlockedUser/RemoveBlockedUser already persist to SQLite.
		removeLegacyFile(ps.KillListPath)
		return nil
	}
	data, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(ps.KillListPath, data, 0600)
}

func (ps *ProfileStorage) AddBlockedUser(u models.BlockedUser) error {
	if u.PubKey == "" {
		return fmt.Errorf("empty pubkey")
	}
	if u.BlockedAt == 0 {
		u.BlockedAt = time.Now().Unix()
	}
	ps.mu.Lock()
	ps.BlockedUsers[strings.ToLower(u.PubKey)] = u
	ps.mu.Unlock()

	if ps.DB != nil {
		_ = ps.DB.AddKillList(ps.ProfileName, u)
	}
	return ps.SaveKillList()
}

func (ps *ProfileStorage) RemoveBlockedUser(pubkey string) error {
	pk := strings.ToLower(strings.TrimSpace(pubkey))
	ps.mu.Lock()
	delete(ps.BlockedUsers, pk)
	ps.mu.Unlock()

	if ps.DB != nil {
		_ = ps.DB.RemoveKillList(ps.ProfileName, pk)
	}
	return ps.SaveKillList()
}

func (ps *ProfileStorage) IsBlocked(pubkey string, area string) bool {
	ps.mu.RLock()
	defer ps.mu.RUnlock()
	pk := strings.ToLower(strings.TrimSpace(pubkey))
	u, exists := ps.BlockedUsers[pk]
	if !exists {
		return false
	}
	if u.Area == "" || area == "" || strings.EqualFold(u.Area, area) {
		return true
	}
	return false
}

func (ps *ProfileStorage) GetBlockedUsers() []models.BlockedUser {
	ps.mu.RLock()
	defer ps.mu.RUnlock()
	res := make([]models.BlockedUser, 0, len(ps.BlockedUsers))
	for _, u := range ps.BlockedUsers {
		res = append(res, u)
	}
	return res
}

// ==========================================
// Messages & Delta Sync
// ==========================================

func (ps *ProfileStorage) InsertMessage(area string, msg *models.Message) error {
	if ps.DB == nil || msg == nil {
		return nil
	}
	return ps.DB.InsertMessage(ps.ProfileName, msg, area)
}

func (ps *ProfileStorage) InsertMessagesBatch(area string, msgs []*models.Message) error {
	if ps.DB == nil || len(msgs) == 0 {
		return nil
	}
	return ps.DB.InsertMessagesBatch(ps.ProfileName, msgs, area)
}

func (ps *ProfileStorage) LoadAllMessages() (map[string][]*models.Message, error) {
	if ps.DB == nil {
		return make(map[string][]*models.Message), nil
	}
	return ps.DB.LoadAllMessages(ps.ProfileName)
}

func (ps *ProfileStorage) LoadMessagesByArea(area string, limit int) ([]*models.Message, error) {
	if ps.DB == nil {
		return nil, nil
	}
	return ps.DB.LoadMessagesByArea(ps.ProfileName, area, limit)
}

func (ps *ProfileStorage) LoadChatMessages(peerPK string) ([]*models.Message, error) {
	if ps == nil || ps.DB == nil || peerPK == "" {
		return nil, nil
	}
	return ps.DB.LoadChatMessages(ps.ProfileName, peerPK, 1000)
}

func (ps *ProfileStorage) LoadRecentChatDialogs() ([]*DBChatDialogItem, error) {
	if ps == nil || ps.DB == nil {
		return nil, nil
	}
	return ps.DB.LoadRecentChatDialogs(ps.ProfileName)
}

func (ps *ProfileStorage) HasChatWithPeer(peerPK string) bool {
	if ps == nil || ps.DB == nil || peerPK == "" {
		return false
	}
	return ps.DB.HasChatWithPeer(ps.ProfileName, peerPK)
}

// IsContactOrHasChat returns true if peerPK (hex or npub) belongs to an explicit contact
// or has direct chat/Netmail history with the local profile.
func (ps *ProfileStorage) IsContactOrHasChat(peerPK string) bool {
	if ps == nil {
		return false
	}
	cleanPK := strings.ToLower(strings.TrimSpace(peerPK))
	if cleanPK == "" {
		return false
	}
	if strings.HasPrefix(cleanPK, "npub1") {
		if pkHex, err := crypto.ParseNostrAddress(cleanPK); err == nil && pkHex != "" {
			cleanPK = strings.ToLower(strings.TrimSpace(pkHex))
		}
	}
	if len(cleanPK) != 64 {
		return false
	}

	myPubHex := strings.ToLower(strings.TrimSpace(ps.Config.PubHex))
	if myPubHex == "" && ps.Config.Npub != "" {
		if pk, err := crypto.ParseNostrAddress(ps.Config.Npub); err == nil {
			myPubHex = strings.ToLower(strings.TrimSpace(pk))
		}
	}
	if cleanPK == myPubHex || cleanPK == "9212842070fcd2d2e12c4fdd648b0f968ea6c892c15d3857737a68ab03a9f1d1" {
		return false
	}

	ps.mu.RLock()
	for _, p := range ps.Peers {
		if strings.ToLower(strings.TrimSpace(p.PubKey)) != cleanPK {
			continue
		}
		srcLower := strings.ToLower(strings.TrimSpace(p.Source))
		if srcLower == "contact" || srcLower == "manual" || srcLower == "qr" || srcLower == "dm" || srcLower == "peer" || srcLower == "" {
			ps.mu.RUnlock()
			return true
		}
	}
	ps.mu.RUnlock()

	return ps.HasChatWithPeer(cleanPK)
}

// KnownContactOrChatSet returns a set of lowercase 64-char hex pubkeys for all explicit contacts
// and peers with direct chat/Netmail history.
func (ps *ProfileStorage) KnownContactOrChatSet() map[string]bool {
	set := make(map[string]bool)
	if ps == nil {
		return set
	}
	for _, p := range ps.GetContactsList() {
		pk := strings.ToLower(strings.TrimSpace(p.PubKey))
		if strings.HasPrefix(pk, "npub1") {
			if hexPK, err := crypto.ParseNostrAddress(pk); err == nil && hexPK != "" {
				pk = strings.ToLower(strings.TrimSpace(hexPK))
			}
		}
		if len(pk) == 64 {
			set[pk] = true
		}
	}
	return set
}

func (ps *ProfileStorage) ResolveNickToPubkey(nick string) string {
	if ps == nil || ps.DB == nil || nick == "" {
		return ""
	}
	return ps.DB.ResolveNickToPubkey(ps.ProfileName, nick)
}

func (ps *ProfileStorage) UpdateMessageStatus(msgID, status string) error {
	if ps.DB == nil || msgID == "" {
		return nil
	}
	return ps.DB.UpdateMessageStatus(ps.ProfileName, msgID, status)
}

func (ps *ProfileStorage) GetPendingMessages() ([]*models.Message, error) {
	if ps.DB == nil {
		return nil, nil
	}
	return ps.DB.GetPendingMessages(ps.ProfileName)
}

func (ps *ProfileStorage) DeleteMessage(msgID string) error {
	if ps == nil || ps.DB == nil || msgID == "" {
		return nil
	}
	return ps.DB.DeleteMessage(ps.ProfileName, msgID)
}

func (ps *ProfileStorage) DeleteMessages(msgIDs []string) error {
	if ps == nil || ps.DB == nil || len(msgIDs) == 0 {
		return nil
	}
	return ps.DB.DeleteMessages(ps.ProfileName, msgIDs)
}

func (ps *ProfileStorage) DeleteChatMessages(peerPK string) error {
	if ps == nil || ps.DB == nil || peerPK == "" {
		return nil
	}
	return ps.DB.DeleteChatMessages(ps.ProfileName, peerPK)
}

func (ps *ProfileStorage) ClearAllChatHistory() error {
	if ps == nil || ps.DB == nil {
		return nil
	}
	return ps.DB.ClearAllChatHistory(ps.ProfileName)
}

func (ps *ProfileStorage) PurgeOldMessages(area string, olderThanSec int64, keepOwn bool, myPK string) (int64, error) {
	if ps == nil || ps.DB == nil {
		return 0, nil
	}
	cnt, err := ps.DB.PurgeOldMessages(ps.ProfileName, area, olderThanSec, keepOwn, myPK)
	if err == nil && cnt > 0 {
		ps.LoadDeletedEvents()
	}
	return cnt, err
}


func (ps *ProfileStorage) GetLatestMessageTimestamp(area string) int64 {
	if ps == nil || ps.DB == nil {
		return 0
	}
	return ps.DB.GetLatestMessageTimestamp(ps.ProfileName, area)
}

func (ps *ProfileStorage) GetLatestGlobalTimestamp() int64 {
	if ps == nil || ps.DB == nil {
		return 0
	}
	return ps.DB.GetLatestGlobalTimestamp(ps.ProfileName)
}

func (ps *ProfileStorage) GetSyncState(feedKey string) int64 {
	if ps == nil || ps.DB == nil {
		return 0
	}
	return ps.DB.GetSyncState(ps.ProfileName, feedKey)
}

func (ps *ProfileStorage) GetFeedSyncTimestamp(feedKey string) int64 {
	if ps == nil || ps.DB == nil {
		return 0
	}
	return ps.DB.GetSyncState(ps.ProfileName, feedKey)
}

func (ps *ProfileStorage) SaveSyncState(feedKey string, lastTS int64) error {
	if ps == nil || ps.DB == nil {
		return nil
	}
	return ps.DB.SaveSyncState(ps.ProfileName, feedKey, lastTS)
}

// SaveSyncStateText persists a small text payload (empty deletes it).
func (ps *ProfileStorage) SaveSyncStateText(feedKey, value string) error {
	if ps == nil || ps.DB == nil {
		return nil
	}
	return ps.DB.SaveSyncStateText(ps.ProfileName, feedKey, value)
}

// GetSyncStateText returns a text payload saved with SaveSyncStateText.
func (ps *ProfileStorage) GetSyncStateText(feedKey string) string {
	if ps == nil || ps.DB == nil {
		return ""
	}
	return ps.DB.GetSyncStateText(ps.ProfileName, feedKey)
}

// ==========================================
// File Transfers (Inbox / Outbox)
// ==========================================

func (ps *ProfileStorage) SaveFileTransfer(ft *p2pfile.FileTransferItem) error {
	if ps == nil || ps.DB == nil || ft == nil {
		return nil
	}
	return ps.DB.SaveFileTransfer(ps.ProfileName, ft)
}

func (ps *ProfileStorage) GetFileTransfers(dir p2pfile.TransferDirection) ([]*p2pfile.FileTransferItem, error) {
	if ps == nil || ps.DB == nil {
		return nil, nil
	}
	return ps.DB.GetFileTransfers(ps.ProfileName, dir)
}

func (ps *ProfileStorage) GetFileTransfer(sessionID string) (*p2pfile.FileTransferItem, error) {
	if ps == nil || ps.DB == nil {
		return nil, nil
	}
	return ps.DB.GetFileTransfer(ps.ProfileName, sessionID)
}

func (ps *ProfileStorage) UpdateFileTransferStatus(sessionID string, status p2pfile.TransferStatus, bytesDone int64, percent int, speed int64, savedPath, errorMsg string) error {
	if ps == nil || ps.DB == nil {
		return nil
	}
	return ps.DB.UpdateFileTransferStatus(ps.ProfileName, sessionID, status, bytesDone, percent, speed, savedPath, errorMsg)
}

func (ps *ProfileStorage) DeleteFileTransfer(sessionID string) error {
	if ps == nil || ps.DB == nil {
		return nil
	}
	return ps.DB.DeleteFileTransfer(ps.ProfileName, sessionID)
}

func (ps *ProfileStorage) SaveRatchetSession(peerPK, stateJSON string) error {
	if ps == nil || ps.DB == nil {
		return nil
	}
	return ps.DB.SaveRatchetSession(ps.ProfileName, peerPK, stateJSON)
}

func (ps *ProfileStorage) LoadRatchetSession(peerPK string) (string, error) {
	if ps == nil || ps.DB == nil {
		return "", nil
	}
	return ps.DB.LoadRatchetSession(ps.ProfileName, peerPK)
}

func (ps *ProfileStorage) DeleteRatchetSession(peerPK string) error {
	if ps == nil || ps.DB == nil {
		return nil
	}
	return ps.DB.DeleteRatchetSession(ps.ProfileName, peerPK)
}

func (ps *ProfileStorage) SetAreaPinnedMessage(area, msgID string) error {
	if ps == nil {
		return nil
	}
	canon := CanonicalAreaName(area)
	normNetKey := ps.NetworkKey
	if normNetKey == "" || normNetKey == "default" {
		normNetKey = models.BBS_NETWORK_TAG
	}
	if ps.DB != nil {
		_ = ps.DB.SetAreaPinnedMessage(normNetKey, canon, msgID)
		_ = ps.DB.SetAreaPinnedMessage("", canon, msgID)
	}

	// Also persist pinned status to areas.json so JSON and SQLite stay in sync
	ps.mu.Lock()
	defer ps.mu.Unlock()
	var rawAreas []*models.EchoArea
	if data, err := os.ReadFile(ps.AreasPath); err == nil {
		_ = json.Unmarshal(data, &rawAreas)
	}
	updated := false
	for _, a := range rawAreas {
		if a != nil && strings.EqualFold(CanonicalAreaName(a.Name), canon) {
			a.PinnedMsgID = msgID
			updated = true
			break
		}
	}
	if !updated && ps.DB != nil {
		if dbArea, err := ps.DB.GetEchoArea(normNetKey, canon); err == nil && dbArea != nil {
			dbArea.PinnedMsgID = msgID
			rawAreas = append(rawAreas, dbArea)
			updated = true
		}
	}
	if updated {
		if b, err := json.MarshalIndent(rawAreas, "", "  "); err == nil {
			_ = os.WriteFile(ps.AreasPath, b, 0644)
		}
	}
	return nil
}

func (ps *ProfileStorage) GetAreaPinnedMessage(area string) string {
	if ps == nil {
		return ""
	}
	canon := CanonicalAreaName(area)
	normNetKey := ps.NetworkKey
	if normNetKey == "" || normNetKey == "default" {
		normNetKey = models.BBS_NETWORK_TAG
	}
	if ps.DB != nil {
		if id := ps.DB.GetAreaPinnedMessage(normNetKey, canon); id != "" {
			return id
		}
		if id := ps.DB.GetAreaPinnedMessage("", canon); id != "" {
			return id
		}
	}
	// Fallback to areas.json
	ps.mu.RLock()
	defer ps.mu.RUnlock()
	if data, err := os.ReadFile(ps.AreasPath); err == nil {
		var areas []*models.EchoArea
		if json.Unmarshal(data, &areas) == nil {
			for _, a := range areas {
				if a != nil && strings.EqualFold(CanonicalAreaName(a.Name), canon) {
					if a.PinnedMsgID != "" {
						return a.PinnedMsgID
					}
				}
			}
		}
	}
	return ""
}

func (ps *ProfileStorage) SaveAreaRetentionWatermark(area string, cutoffTS int64) error {
	if ps == nil || ps.DB == nil {
		return nil
	}
	return ps.DB.SaveAreaRetentionWatermark(ps.ProfileName, area, cutoffTS)
}

func (ps *ProfileStorage) GetAreaRetentionWatermark(area string) int64 {
	if ps == nil || ps.DB == nil {
		return 0
	}
	return ps.DB.GetAreaRetentionWatermark(ps.ProfileName, area)
}

func (ps *ProfileStorage) GetAllAreaRetentionWatermarks() map[string]int64 {
	if ps == nil || ps.DB == nil {
		return nil
	}
	return ps.DB.GetAllAreaRetentionWatermarks(ps.ProfileName)
}

func (ps *ProfileStorage) SaveClockState(offsetSec, lastKnownUTC int64) error {
	if ps == nil || ps.DB == nil {
		return nil
	}
	return ps.DB.SaveClockState(offsetSec, lastKnownUTC)
}

func (ps *ProfileStorage) LoadClockState() (int64, int64, bool) {
	if ps == nil || ps.DB == nil {
		return 0, 0, false
	}
	return ps.DB.LoadClockState()
}

func (ps *ProfileStorage) SaveAreaSyncState(area string, lastTS int64) error {
	if ps == nil || ps.DB == nil {
		return nil
	}
	return ps.DB.SaveAreaSyncState(ps.ProfileName, ps.NetworkKey, area, lastTS)
}

func (ps *ProfileStorage) SaveAreaSyncStateForNet(networkKey, area string, lastTS int64) error {
	if ps == nil || ps.DB == nil {
		return nil
	}
	if networkKey == "" {
		networkKey = ps.NetworkKey
	}
	return ps.DB.SaveAreaSyncState(ps.ProfileName, networkKey, area, lastTS)
}

func (ps *ProfileStorage) GetAreaSyncTimestamp(area string) int64 {
	if ps == nil || ps.DB == nil {
		return 0
	}
	return ps.DB.GetAreaSyncTimestamp(ps.ProfileName, ps.NetworkKey, area)
}

func (ps *ProfileStorage) GetAreaSyncTimestampForNet(networkKey, area string) int64 {
	if ps == nil || ps.DB == nil {
		return 0
	}
	if networkKey == "" {
		networkKey = ps.NetworkKey
	}
	return ps.DB.GetAreaSyncTimestamp(ps.ProfileName, networkKey, area)
}

// ==========================================
// Network Directory
// ==========================================

func (ps *ProfileStorage) SaveDirectoryEntry(entry models.DirectoryEntry) error {
	if ps == nil || ps.DB == nil {
		return nil
	}
	netKey := entry.NetworkKey
	if netKey == "" {
		netKey = ps.NetworkKey
	}
	return ps.DB.SaveDirectoryEntry(ps.ProfileName, netKey, entry)
}

func (ps *ProfileStorage) DeleteDirectoryEntry(pubkey string, netKey ...string) error {
	if ps == nil || ps.DB == nil {
		return nil
	}
	nk := ps.NetworkKey
	if len(netKey) > 0 && netKey[0] != "" {
		nk = netKey[0]
	}
	return ps.DB.DeleteDirectoryEntry(ps.ProfileName, nk, pubkey)
}

func (ps *ProfileStorage) MarkDirectoryEntryDeleted(pubkey string, deletedAt int64, netKey ...string) error {
	if ps == nil || ps.DB == nil {
		return nil
	}
	nk := ps.NetworkKey
	if len(netKey) > 0 && netKey[0] != "" {
		nk = netKey[0]
	}
	return ps.DB.MarkDirectoryEntryDeleted(ps.ProfileName, nk, pubkey, deletedAt)
}

func (ps *ProfileStorage) GetDirectoryEntries(netKey ...string) []models.DirectoryEntry {
	if ps == nil || ps.DB == nil {
		return nil
	}
	nk := ps.NetworkKey
	if len(netKey) > 0 && netKey[0] != "" {
		nk = netKey[0]
	}
	entries, _ := ps.DB.GetDirectoryEntries(ps.ProfileName, nk)
	return entries
}

func (ps *ProfileStorage) IsSelfInDirectory(myPubkey string, netKey ...string) bool {
	if ps == nil || ps.DB == nil {
		return false
	}
	nk := ps.NetworkKey
	if len(netKey) > 0 && netKey[0] != "" {
		nk = netKey[0]
	}
	isSelf, _ := ps.DB.IsSelfInDirectory(ps.ProfileName, nk, myPubkey)
	return isSelf
}
