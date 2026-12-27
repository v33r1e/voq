package onboarding

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"nostr_bbs/pkg/client"
	"nostr_bbs/pkg/crypto"
	"nostr_bbs/pkg/models"
	"nostr_bbs/pkg/storage"
)

type DiscoveredUser struct {
	Nick      string `json:"nick"`
	PubKey    string `json:"pubkey"`
	Npub      string `json:"npub"`
	Source    string `json:"source"`
	UpdatedAt int64  `json:"updated_at"`
}

// ScanLocalBBSUsers scans local profile configs, SQLite databases, and peer books across all directories
func ScanLocalBBSUsers() map[string]DiscoveredUser {
	users := make(map[string]DiscoveredUser)

	recordUser := func(nick, pubkey, source string) {
		nick = strings.TrimSpace(nick)
		pubkey = strings.TrimSpace(pubkey)
		if nick == "" {
			return
		}
		cleanNick := strings.ToLower(nick)
		cleanNick = strings.TrimPrefix(cleanNick, "@")
		cleanNick = strings.TrimPrefix(cleanNick, "<")
		cleanNick = strings.TrimSuffix(cleanNick, ">")
		if cleanNick == "" || cleanNick == "default" {
			return
		}

		npub := pubkey
		if len(pubkey) == 64 {
			pubBytes, err := hex.DecodeString(pubkey)
			if err == nil && len(pubBytes) == 32 {
				npub = crypto.GetNpub(pubBytes)
			}
		}

		if existing, ok := users[cleanNick]; !ok || existing.Source == "Local address book" || existing.Source == "Nostr BBS network" {
			users[cleanNick] = DiscoveredUser{
				Nick:      nick,
				PubKey:    pubkey,
				Npub:      npub,
				Source:    source,
				UpdatedAt: time.Now().Unix(),
			}
		}
	}

	// 1. Scan local accounts from storage cache
	if accs, err := storage.ListLocalAccounts(); err == nil {
		for _, acc := range accs {
			clean := strings.TrimSpace(acc.Nickname)
			if clean != "" && !strings.EqualFold(clean, "default") {
				recordUser(clean, acc.PubKey, "Local profile on device")
			}
			cleanProf := strings.TrimSpace(acc.ProfileName)
			if cleanProf != "" && !strings.EqualFold(cleanProf, "default") && !strings.EqualFold(cleanProf, clean) {
				recordUser(cleanProf, acc.PubKey, "Local profile on device")
			}
		}
	}

	// 2. Scan peers and message authors from local SQLite databases
	for _, p := range storage.ScanLocalKnownUsers() {
		clean := strings.TrimSpace(p.Nick)
		if clean != "" && !strings.EqualFold(clean, "default") {
			recordUser(clean, p.PubKey, "Nostr BBS network")
		}
	}

	// 3. Scan legacy local profile configs and peer books across all directories
	searchBases := storage.GetAllSearchBases()
	if len(searchBases) == 0 {
		searchBases = []string{".", "..", "go"}
		if storage.BaseDataDir != "" {
			searchBases = append([]string{storage.BaseDataDir}, searchBases...)
		}
	}
	for _, baseDir := range searchBases {
		files, _ := filepath.Glob(filepath.Join(baseDir, "nostr_*.json"))
		netFiles, _ := filepath.Glob(filepath.Join(baseDir, "networks", "*", "nostr_*.json"))
		allFiles := append(files, netFiles...)
		for _, f := range allFiles {
			data, err := os.ReadFile(f)
			if err != nil {
				continue
			}
			fname := filepath.Base(f)
			if strings.HasPrefix(fname, "nostr_peers_") {
				var peers map[string]models.Peer
				if json.Unmarshal(data, &peers) == nil {
					for _, p := range peers {
						recordUser(p.Nick, p.PubKey, "Local address book")
					}
				}
			} else if !strings.HasPrefix(fname, "nostr_read_") && !strings.HasPrefix(fname, "nostr_deleted_") && !strings.HasPrefix(fname, "nostr_killlist_") && !strings.Contains(fname, "temp_scan") && !strings.EqualFold(fname, "nostr_default.json") {
				var cfg models.ProfileConfig
				if json.Unmarshal(data, &cfg) == nil && (cfg.Nickname != "" || cfg.PubHex != "") {
					nick := cfg.Nickname
					if nick == "" {
						nick = strings.TrimSuffix(strings.TrimPrefix(fname, "nostr_"), ".json")
					}
					if !strings.EqualFold(nick, "default") {
						recordUser(nick, cfg.PubHex, fmt.Sprintf("Local profile (%s)", fname))
					}
				}
			}
		}
	}

	return users
}

// ScanExistingBBSUsers scans connected relays and local storage for all active BBS users
func ScanExistingBBSUsers(useTor bool, timeout time.Duration) map[string]DiscoveredUser {
	users := ScanLocalBBSUsers()
	if timeout <= 0 {
		return users
	}

	recordUser := func(nick, pubkey, source string) {
		nick = strings.TrimSpace(nick)
		pubkey = strings.TrimSpace(pubkey)
		if nick == "" || len(pubkey) < 64 {
			return
		}
		cleanNick := strings.ToLower(nick)
		cleanNick = strings.TrimPrefix(cleanNick, "@")
		cleanNick = strings.TrimPrefix(cleanNick, "<")
		cleanNick = strings.TrimSuffix(cleanNick, ">")

		pubBytes, err := hex.DecodeString(pubkey)
		npub := pubkey
		if err == nil {
			npub = crypto.GetNpub(pubBytes)
		}

		if existing, ok := users[cleanNick]; !ok || existing.Source == "Local address book" {
			users[cleanNick] = DiscoveredUser{
				Nick:      nick,
				PubKey:    pubkey,
				Npub:      npub,
				Source:    source,
				UpdatedAt: time.Now().Unix(),
			}
		}
	}

	// Query Nostr BBS network in background
	tempProfile := fmt.Sprintf("temp_scan_%d", time.Now().UnixNano()%100000)
	scanClient, err := client.NewNostrClient(tempProfile, models.DefaultGeneralArea(os.Getenv("NOSTR_BBS_LANG")), useTor)
	if err == nil {
		scanClient.StartRelays()
		time.Sleep(timeout)

		// Harvest discovered users from scan client
		for _, p := range scanClient.GetDiscoveredBBSUsers() {
			recordUser(p.Nick, p.PubKey, p.Source)
		}
		scanClient.Storage.LoadPeers()
		for _, p := range scanClient.Storage.GetPeersList() {
			recordUser(p.Nick, p.PubKey, "Local contacts")
		}

		for _, item := range scanClient.GetVisibleItems() {
			if item.Msg != nil {
				recordUser(item.Msg.From, item.Msg.FromPK, "BBS Conference")
				if item.Msg.PeerNick != "" && item.Msg.PeerPK != "" {
					recordUser(item.Msg.PeerNick, item.Msg.PeerPK, "BBS Contacts")
				}
			}
		}

		scanClient.Close()
		_ = storage.DeleteLocalProfile(tempProfile)
	}

	return users
}

// CheckNicknameCollision checks if a nickname is already taken by existing users or local profiles
func CheckNicknameCollision(input string, existingUsers map[string]DiscoveredUser) (bool, *DiscoveredUser) {
	cleanInput := strings.ToLower(strings.TrimSpace(input))
	cleanInput = strings.TrimPrefix(cleanInput, "@")
	cleanInput = strings.TrimPrefix(cleanInput, "<")
	cleanInput = strings.TrimSuffix(cleanInput, ">")
	if cleanInput == "" {
		return false, nil
	}

	if existing, exists := existingUsers[cleanInput]; exists {
		return true, &existing
	}

	// Also check against local accounts on disk
	localAccs, _ := storage.ListLocalAccounts()
	for _, acc := range localAccs {
		if strings.ToLower(acc.Nickname) == cleanInput || strings.ToLower(acc.ProfileName) == cleanInput {
			disc := DiscoveredUser{
				Nick:      acc.Nickname,
				PubKey:    acc.PubKey,
				Npub:      acc.Npub,
				Source:    "Local profile on this PC",
				UpdatedAt: time.Now().Unix(),
			}
			return true, &disc
		}
	}

	return false, nil
}

// CreateProfileWithKeys creates all files and keys for a new profile with freshly generated keys.
func CreateProfileWithKeys(chosenNick, networkKey, networkName string, existingUsers map[string]DiscoveredUser, useTor bool) (*storage.ProfileStorage, error) {
	return CreateProfileWithCustomPrivKey(chosenNick, networkKey, networkName, existingUsers, nil, useTor)
}

// CreateProfileWithCustomPrivKey creates all files and keys for a profile with an optional existing private key (or generates new if empty).
func CreateProfileWithCustomPrivKey(chosenNick, networkKey, networkName string, existingUsers map[string]DiscoveredUser, privBytes []byte, useTor bool) (*storage.ProfileStorage, error) {
	cleanNick := strings.TrimSpace(chosenNick)
	if err := models.ValidateProfileName(cleanNick); err != nil {
		return nil, err
	}

	profileName := strings.ToLower(cleanNick)
	profileName = strings.ReplaceAll(profileName, " ", "_")

	netKey := models.SanitizeNetworkKey(networkKey)
	if netKey == "" {
		netKey = models.DefaultNetworkKey()
	}

	// Use provided private key or generate a new secp256k1 keypair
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

	dataDir := storage.GetNetworkStorageDir(netKey)
	if !filepath.IsAbs(dataDir) {
		if base := storage.GetBaseDataDir(); filepath.IsAbs(base) {
			dataDir = filepath.Join(base, dataDir)
		}
	}
	_ = os.MkdirAll(dataDir, 0755)
	_ = os.MkdirAll(filepath.Join(dataDir, "downloads"), 0755)

	savedNets := models.SavedNetworkList{
		{Name: models.DefaultNetworkName(), Key: models.DefaultNetworkKey()},
	}
	if !models.IsDefaultNetwork(netKey) {
		name := strings.TrimSpace(networkName)
		if name == "" {
			name = netKey
		}
		savedNets = append(models.SavedNetworkList{{Name: name, Key: netKey}}, savedNets...)
	}

	defaultArea := models.DefaultGeneralArea(os.Getenv("NOSTR_BBS_LANG"))
	if !models.IsDefaultNetwork(netKey) {
		defaultArea = "NETMAIL"
	}

	cfg := models.ProfileConfig{
		Nickname:      cleanNick,
		PrivHex:       privHex,
		PubHex:        pubHex,
		Npub:          npub,
		Area:          defaultArea,
		Relays:        models.DEFAULT_RELAYS,
		NetworkKey:    netKey,
		SavedNetworks: savedNets,
	}

	// Identity is stored only in the encrypted per-profile SQLite DB.
	// Plaintext nostr_<profile>.json is written solely as an emergency
	// fallback when the encrypted DB cannot be opened.
	dbPath := filepath.Join(dataDir, fmt.Sprintf("nostr_%s.db", profileName))
	cfgPath := filepath.Join(dataDir, fmt.Sprintf("nostr_%s.json", profileName))
	if seedErr := storage.SeedProfileIdentity(dbPath, profileName, cfg); seedErr != nil {
		cfgData, _ := json.MarshalIndent(cfg, "", "  ")
		if err := os.WriteFile(cfgPath, cfgData, 0600); err != nil {
			return nil, fmt.Errorf("error writing %s: %w", cfgPath, err)
		}
	}

	if !models.IsDefaultNetwork(netKey) {
		name := strings.TrimSpace(networkName)
		if name == "" {
			name = netKey
		}
		storage.SaveNetworkGlobal(name, netKey)
	}

	ps, err := storage.NewProfileStorageWithNetwork(profileName, netKey)
	if err != nil {
		return nil, err
	}

	acc := models.LocalAccount{
		ProfileName: profileName,
		Nickname:    cleanNick,
		PubKey:      pubHex,
		PubHex:      pubHex,
		PrivKey:     privHex,
		PrivHex:     privHex,
		Npub:        npub,
		NetworkKey:  netKey,
		NetworkName: networkName,
		DefaultArea: defaultArea,
		RelayCount:  len(cfg.Relays),
		Path:        dbPath,
		DBPath:      dbPath,
	}
	_ = storage.UpsertProfileRegistry(dataDir, acc)
	if baseDir := storage.GetBaseDataDir(); baseDir != "" && baseDir != dataDir {
		_ = storage.UpsertProfileRegistry(baseDir, acc)
	}

	storage.InvalidateLocalAccountsCache()
	return ps, nil
}
