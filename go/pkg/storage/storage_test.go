package storage

import (
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"nostr_bbs/pkg/models"
	"nostr_bbs/pkg/p2pfile"
)

func TestMain(m *testing.M) {
	tmpDir, err := os.MkdirTemp("", "nostr_bbs_storage_tests_*")
	if err == nil {
		_ = os.MkdirAll(filepath.Join(tmpDir, "networks", models.BBS_NETWORK_TAG), 0755)
		SetBaseDataDir(tmpDir)
	}
	code := m.Run()
	SetBaseDataDir("")
	if tmpDir != "" {
		_ = os.RemoveAll(tmpDir)
	}
	os.Exit(code)
}

// writeNativeProfileCfg simulates native profile creation inside a specific
// network by writing the profile config into that network's storage dir
// BEFORE storage is opened (mirrors onboarding.CreateProfileWithCustomPrivKey).
// Storage never imports identities across networks, so tests must create
// profiles natively in every network they use.
func writeNativeProfileCfg(t *testing.T, profileName, netKey, nick, privHex, pubHex string) {
	t.Helper()
	dir := GetNetworkStorageDir(netKey)
	cfg := models.ProfileConfig{
		Nickname:   nick,
		PrivHex:    privHex,
		PubHex:     pubHex,
		NetworkKey: models.SanitizeNetworkKey(netKey),
		Area:       "NETMAIL",
		Relays:     models.DEFAULT_RELAYS,
	}
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		t.Fatalf("marshal native cfg: %v", err)
	}
	cfgPath := filepath.Join(dir, fmt.Sprintf("nostr_%s.json", profileName))
	if err := os.WriteFile(cfgPath, data, 0600); err != nil {
		t.Fatalf("write native cfg: %v", err)
	}
}

func TestProfileStorage(t *testing.T) {
	tempProfile := fmt.Sprintf("test_tmp_user_%d", time.Now().UnixNano())
	defer DeleteLocalProfile(tempProfile)

	ps, err := NewProfileStorage(tempProfile)
	if err != nil {
		t.Fatalf("NewProfileStorage failed: %v", err)
	}

	if ps.Config.PrivHex == "" || ps.Config.PubHex == "" || ps.Config.Npub == "" {
		t.Fatalf("Generated keys missing in config")
	}

	ok, msg := ps.AddContact("Bob", ps.Config.Npub, "test")
	if !ok {
		t.Fatalf("AddContact failed: %s", msg)
	}

	if len(ps.Peers) != 1 || ps.Peers["Bob"].Nick != "Bob" {
		t.Fatalf("Peer Bob not found in storage")
	}

	ps.MarkAsRead("ev_12345")
	if !ps.ReadEvents["ev_12345"] {
		t.Fatalf("MarkAsRead failed")
	}
	_ = ps.SaveReadEvents()

	// Reload
	psReloaded, err := NewProfileStorage(tempProfile)
	if err != nil {
		t.Fatalf("Reload failed: %v", err)
	}
	if !psReloaded.ReadEvents["ev_12345"] {
		t.Fatalf("Reloaded ReadEvents missing ev_12345")
	}
	if len(psReloaded.Peers) != 1 {
		t.Fatalf("Reloaded Peers count mismatch")
	}
}

func TestNetworkIsolationAndMigration(t *testing.T) {
	tempUser := fmt.Sprintf("test_migrated_%d", time.Now().UnixNano())
	legacyFile := filepath.Join(getBaseDataDir(), "nostr_"+tempUser+".json")
	validHex := "862bcac4ac94e42067fe97724e7d89e07f013f2003c06d5da061e88c982766ad"
	_ = os.WriteFile(legacyFile, []byte(fmt.Sprintf(`{"nickname":"migrated","privkey_hex":"%s","pubkey_hex":"%s"}`, validHex, validHex)), 0644)
	defer os.Remove(legacyFile)
	defer DeleteLocalProfile(tempUser)
	defer os.RemoveAll(GetNetworkStorageDir("custom_ecosystem_99"))

	// 1. Auto-migration test into default network
	ps, err := NewProfileStorageWithNetwork(tempUser, "")
	if err != nil {
		t.Fatalf("Migration failed: %v", err)
	}
	if ps.Config.Nickname != "migrated" {
		t.Fatalf("Expected migrated nickname 'migrated', got '%s'", ps.Config.Nickname)
	}

	// 2. Custom network isolation test: the profile must be created NATIVELY
	// inside the secret network (config written before storage init). Storage
	// intentionally refuses to roam a default-network identity into a secret network.
	writeNativeProfileCfg(t, tempUser, "custom_ecosystem_99", "migrated", validHex, validHex)
	psCustom, err := NewProfileStorageWithNetwork(tempUser, "custom_ecosystem_99")
	if err != nil {
		t.Fatalf("Custom network storage failed: %v", err)
	}
	if psCustom.NetworkKey != "custom_ecosystem_99" {
		t.Fatalf("Expected network key 'custom_ecosystem_99', got '%s'", psCustom.NetworkKey)
	}

	// Add contact only in custom network
	ok, msg := psCustom.AddContact("Eve", psCustom.Config.Npub, "custom")
	if !ok {
		t.Fatalf("Failed to add contact in custom network: %s", msg)
	}
	if len(psCustom.Peers) != 1 {
		t.Fatalf("Expected 1 peer in custom network")
	}

	// Reload default network: should NOT have Eve
	psDefaultReload, _ := NewProfileStorageWithNetwork(tempUser, "")
	if len(psDefaultReload.Peers) != 0 {
		t.Fatalf("Peers leaked from custom network into default network!")
	}

	// 3. Regression: a profile existing only in the default network must NOT
	// silently materialize (same private key rebound) inside a secret network.
	roamer := fmt.Sprintf("roamer_%d", time.Now().UnixNano())
	defer DeleteLocalProfile(roamer)
	if _, err := NewProfileStorageWithNetwork(roamer, ""); err != nil {
		t.Fatalf("Default-network profile creation failed: %v", err)
	}
	if _, err := NewProfileStorageWithNetwork(roamer, "custom_ecosystem_99"); err == nil {
		t.Fatalf("Expected error: profile must not roam into a secret network")
	}
}

func TestSavedNetworksManagement(t *testing.T) {
	tempUser := fmt.Sprintf("test_net_saver_%d", time.Now().UnixNano())
	defer DeleteLocalProfile(tempUser)
	defer os.RemoveAll(GetNetworkStorageDir("squad_alpha:9f8a2c7e1b"))
	defer os.RemoveAll(GetNetworkStorageDir("cyber_club:1234567890"))

	ps, err := NewProfileStorageWithNetwork(tempUser, "")
	if err != nil {
		t.Fatalf("Failed to create profile: %v", err)
	}

	initialNets := ps.GetSavedNetworks()
	if len(initialNets) != 1 || initialNets[0] != models.BBS_NETWORK_TAG {
		t.Fatalf("Expected only default network, got %v", initialNets)
	}

	// 1. Add saved network with colon format
	ps.AddSavedNetwork("squad_alpha:9f8a2c7e1b")
	ps.AddSavedNetwork("cyber_club:1234567890")

	saved := ps.GetSavedNetworks()
	if len(saved) != 3 {
		t.Fatalf("Expected 3 networks (default + 2 saved), got %d: %v", len(saved), saved)
	}

	if saved[1] != "cyber_club:1234567890" || saved[2] != "squad_alpha:9f8a2c7e1b" {
		t.Fatalf("Unexpected saved networks order: %v", saved)
	}

	// 2. Remove a network
	ps.RemoveSavedNetwork("cyber_club:1234567890")
	savedAfterRemove := ps.GetSavedNetworks()
	if len(savedAfterRemove) != 2 || savedAfterRemove[1] != "squad_alpha:9f8a2c7e1b" {
		t.Fatalf("Expected cyber_club removed, got: %v", savedAfterRemove)
	}
}

func TestSaveAndListGlobalNetworks(t *testing.T) {
	SaveNetworkGlobal("Secret Network", "my secret key!")
	nets := ListSavedNetworksGlobal()
	found := false
	for _, n := range nets {
		if n.Name == "Secret Network" {
			found = true
			if !strings.HasPrefix(n.Key, "net_") {
				t.Fatalf("Expected key to start with net_, got %s", n.Key)
			}
		}
	}
	if !found {
		t.Fatalf("Saved network not found in ListSavedNetworksGlobal: %+v", nets)
	}
}

func TestKillListStorage(t *testing.T) {
	tempUser := fmt.Sprintf("test_kl_%d", time.Now().UnixNano())
	defer DeleteLocalProfile(tempUser)

	ps, err := NewProfileStorage(tempUser)
	if err != nil {
		t.Fatalf("NewProfileStorage failed: %v", err)
	}

	spammer := models.BlockedUser{
		PubKey:         "abcdef1234567890abcdef1234567890abcdef1234567890abcdef1234567890",
		Nick:           "SpamKing",
		Reason:         "Crypto pump",
		IsModeratorBan: false,
		Area:           "",
	}

	if err := ps.AddBlockedUser(spammer); err != nil {
		t.Fatalf("AddBlockedUser failed: %v", err)
	}

	if !ps.IsBlocked(spammer.PubKey, "GENERAL") {
		t.Fatalf("Expected spammer to be blocked in GENERAL")
	}

	// Reload from disk
	psReloaded, err := NewProfileStorage(tempUser)
	if err != nil {
		t.Fatalf("Reload failed: %v", err)
	}

	if !psReloaded.IsBlocked(spammer.PubKey, "GENERAL") {
		t.Fatalf("Reloaded storage did not remember blocked user")
	}
	if len(psReloaded.GetBlockedUsers()) != 1 {
		t.Fatalf("Expected 1 blocked user, got %d", len(psReloaded.GetBlockedUsers()))
	}

	// Remove blocked user
	if err := psReloaded.RemoveBlockedUser(spammer.PubKey); err != nil {
		t.Fatalf("RemoveBlockedUser failed: %v", err)
	}
	if psReloaded.IsBlocked(spammer.PubKey, "GENERAL") {
		t.Fatalf("Expected spammer to be unblocked")
	}
}

func TestListLocalAccountsAndSavedNetworkDetails(t *testing.T) {
	tempUser := fmt.Sprintf("user_acc_%d", time.Now().UnixNano())
	defer DeleteLocalProfile(tempUser)

	ps, err := NewProfileStorage(tempUser)
	if err != nil {
		t.Fatalf("Failed to create profile: %v", err)
	}

	ps.AddSavedNetworkWithDetails("Team Alpha", "alpha_secret_998")

	// Verify GetSavedNetworkList
	netList := ps.GetSavedNetworkList()
	if len(netList) < 2 {
		t.Fatalf("Expected at least 2 networks, got %d: %+v", len(netList), netList)
	}
	if (netList[0].Name != "Nostr BBS Global" && netList[0].Name != "Public Nostr BBS" && netList[0].Name != "Nostr BBS") || netList[0].Key != models.BBS_NETWORK_TAG {
		t.Fatalf("Unexpected default network: %+v", netList[0])
	}
	if netList[1].Name != "Team Alpha" || netList[1].Key != "alpha_secret_998" {
		t.Fatalf("Unexpected custom network: %+v", netList[1])
	}

	// Verify ListLocalAccounts
	accounts, err := ListLocalAccounts()
	if err != nil {
		t.Fatalf("ListLocalAccounts failed: %v", err)
	}
	found := false
	for _, acc := range accounts {
		if acc.ProfileName == tempUser {
			found = true
			if acc.Nickname != tempUser {
				t.Errorf("Expected nickname %s, got %s", tempUser, acc.Nickname)
			}
			if acc.Npub != ps.Config.Npub {
				t.Errorf("Expected npub %s, got %s", ps.Config.Npub, acc.Npub)
			}
		}
	}
	if !found {
		t.Fatalf("Created account %s not found in ListLocalAccounts: %+v", tempUser, accounts)
	}
}

func TestIsLegitimateBBSArea(t *testing.T) {
	TestLegitimateBBSAreaFilteringAndPurge(t)
}

func TestLegitimateBBSAreaFilteringAndPurge(t *testing.T) {
	// 1. Should accept standard BBS areas and structurally valid dotted custom areas
	if !IsLegitimateBBSArea("EN.NOSTR.BBS", models.BBS_NETWORK_TAG, "") {
		t.Errorf("Expected EN.NOSTR.BBS to be legitimate")
	}
	if !IsLegitimateBBSArea("RU.LINUX", models.BBS_NETWORK_TAG, "") {
		t.Errorf("Expected RU.LINUX to be legitimate")
	}
	if !IsLegitimateBBSArea("DEV.GOLANG", models.BBS_NETWORK_TAG, "") {
		t.Errorf("Expected DEV.GOLANG to be legitimate")
	}
	if !IsLegitimateBBSArea("CUSTOM.AREA.NAME", models.BBS_NETWORK_TAG, "") {
		t.Errorf("Expected CUSTOM.AREA.NAME to be legitimate")
	}

	// 2. In default BBS network, non-hierarchical bare words must be rejected to prevent Nostr hashtag floods
	if IsLegitimateBBSArea("NEW", models.BBS_NETWORK_TAG, "") {
		t.Errorf("Expected NEW to be rejected in default BBS network")
	}
	if IsLegitimateBBSArea("GOLANG", models.BBS_NETWORK_TAG, "Custom description") {
		t.Errorf("Expected GOLANG to be rejected in default BBS network")
	}
	if IsLegitimateBBSArea("PHOTOGRAPHY", models.BBS_NETWORK_TAG, "") {
		t.Errorf("Expected PHOTOGRAPHY to be rejected in default BBS network")
	}
	if IsLegitimateBBSArea("TEST", models.BBS_NETWORK_TAG, "") {
		t.Errorf("Expected TEST to be rejected in default BBS network")
	}

	// 3. Should reject domain names, URLs, and hex hashes
	if IsLegitimateBBSArea("nostr.band", models.BBS_NETWORK_TAG, "") {
		t.Errorf("Expected nostr.band to be rejected as domain spam")
	}
	if IsLegitimateBBSArea("primal.net", models.BBS_NETWORK_TAG, "") {
		t.Errorf("Expected primal.net to be rejected as domain spam")
	}
	if IsLegitimateBBSArea("chat.damus.io", models.BBS_NETWORK_TAG, "") {
		t.Errorf("Expected chat.damus.io to be rejected as domain spam")
	}
	if IsLegitimateBBSArea("http://example.com", models.BBS_NETWORK_TAG, "") {
		t.Errorf("Expected http URL to be rejected")
	}
	// 4. Should accept Cyrillic BBS areas
	if !IsValidAreaName("TESTAREA") {
		t.Errorf("Expected TESTAREA to be valid area name")
	}
	if !IsValidAreaName("NEW.CONFERENCE") {
		t.Errorf("Expected NEW.CONFERENCE to be valid area name")
	}
	if IsLegitimateBBSArea("TESTAREA", models.BBS_NETWORK_TAG, "") {
		t.Errorf("Expected bare word TESTAREA without dot to be rejected in BBS network")
	}
	if !IsLegitimateBBSArea("NEW.CONFERENCE", models.BBS_NETWORK_TAG, "") {
		t.Errorf("Expected NEW.CONFERENCE to be legitimate")
	}

	// 5. In private networks, valid BBS names (including "RU.SECRET", "CYBER.DEV", "TALK", "RU.TALK") are fully allowed.
	secretNet := "secret_net_99"
	if !IsLegitimateBBSArea("RU.SECRET", secretNet, "") {
		t.Errorf("Expected RU.SECRET to be ALLOWED in secret network")
	}
	if !IsLegitimateBBSArea("CYBER.DEV", secretNet, "") {
		t.Errorf("Expected CYBER.DEV to be legitimate in secret network")
	}
	if !IsLegitimateBBSArea("TALK", secretNet, "") {
		t.Errorf("Expected TALK to be legitimate in secret network")
	}
	if !IsLegitimateBBSArea("RU.TALK", secretNet, "") {
		t.Errorf("Expected RU.TALK to be legitimate in secret network")
	}
	// Raw secret network tags and web domains should still be rejected in secret networks
	if IsLegitimateBBSArea("nostr.band", secretNet, "") {
		t.Errorf("Expected domain nostr.band to be rejected in secret network")
	}
	if IsLegitimateBBSArea("sec_net_99", secretNet, "") {
		t.Errorf("Expected secret network tag sec_net_99 to be rejected as area name")
	}
}

func TestDecomposeAndMigratePerProfile(t *testing.T) {
	tempDir := fmt.Sprintf("test_migr_dir_%d", time.Now().UnixNano())
	_ = os.MkdirAll(tempDir, 0755)
	defer os.RemoveAll(tempDir)

	legacyPath := fmt.Sprintf("%s/nostr_storage.db", tempDir)
	oldDB, err := OpenSQLiteDB(legacyPath)
	if err != nil {
		t.Fatalf("Failed to create test oldDB: %v", err)
	}

	// 1. Create 2 profiles in oldDB
	cfg1 := models.ProfileConfig{
		Nickname: "UserOne",
		PubHex:   "1111111111111111111111111111111111111111111111111111111111111111",
		PrivHex:  "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		Npub:     "npub1testone",
		Area:     "EN.NOSTR.BBS",
	}
	cfg2 := models.ProfileConfig{
		Nickname: "UserTwo",
		PubHex:   "2222222222222222222222222222222222222222222222222222222222222222",
		PrivHex:  "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
		Npub:     "npub1testtwo",
		Area:     "NETMAIL",
	}
	_ = oldDB.SaveProfileConfig(cfg1, "user_one")
	_ = oldDB.SaveProfileConfig(cfg2, "user_two")

	// 2. Add messages
	_ = oldDB.InsertMessage("user_one", &models.Message{ID: "m1", From: "UserOne", Body: "Hello from user 1", TS: 100}, "EN.NOSTR.BBS")
	_ = oldDB.InsertMessage("user_two", &models.Message{ID: "m2", From: "UserTwo", Body: "Hello from user 2", TS: 200}, "NETMAIL")
	_ = oldDB.SavePeer("user_one", models.Peer{Nick: "Friend1", PubKey: "peer_pk_1"})

	// Close to release locks
	_ = oldDB.Close()

	// 3. Run decomposition
	err = DecomposeAndMigrateLegacyDatabase(tempDir, "test_net")
	if err != nil {
		t.Fatalf("DecomposeAndMigrateLegacyDatabase failed: %v", err)
	}

	// 4. Verify old DB is gone
	if _, err := os.Stat(legacyPath); !os.IsNotExist(err) {
		t.Fatalf("Expected legacy nostr_storage.db to be deleted, but it still exists!")
	}

	// 5. Verify individual databases exist
	db1 := fmt.Sprintf("%s/nostr_user_one.db", tempDir)
	db2 := fmt.Sprintf("%s/nostr_user_two.db", tempDir)
	if _, err := os.Stat(db1); err != nil {
		t.Fatalf("Expected %s to exist: %v", db1, err)
	}
	if _, err := os.Stat(db2); err != nil {
		t.Fatalf("Expected %s to exist: %v", db2, err)
	}

	// Verify data in user_one DB
	sdb1, err := OpenSQLiteDB(db1)
	if err != nil {
		t.Fatalf("Failed to open %s: %v", db1, err)
	}
	defer sdb1.Close()
	mList1, _ := sdb1.LoadMessagesByArea("user_one", "EN.NOSTR.BBS", 10)
	if len(mList1) != 1 || mList1[0].ID != "m1" {
		t.Fatalf("Expected 1 message for user_one, got: %+v", mList1)
	}
	peers1, _ := sdb1.LoadPeers("user_one")
	if len(peers1) != 1 || peers1["Friend1"].Nick != "Friend1" {
		t.Fatalf("Expected 1 peer for user_one, got: %+v", peers1)
	}

	// 6. Verify profiles.json
	reg, err := LoadProfilesRegistry(tempDir)
	if err != nil {
		t.Fatalf("Failed to load profiles.json: %v", err)
	}
	if len(reg) != 2 {
		t.Fatalf("Expected 2 profiles in registry, got %d: %+v", len(reg), reg)
	}

	foundOne := false
	foundTwo := false
	for _, acc := range reg {
		if acc.ProfileName == "user_one" {
			foundOne = true
			if acc.Nickname != "UserOne" || acc.PrivKey != "" || acc.PubKey != cfg1.PubHex {
				t.Errorf("Mismatch in user_one registry keys (PrivKey must be empty in registry): %+v", acc)
			}
			if acc.DBPath == "" {
				t.Errorf("Missing DBPath in user_one registry")
			}
			cfgLoaded, err := sdb1.LoadProfileConfig("user_one")
			if err != nil || cfgLoaded == nil || cfgLoaded.PrivHex != cfg1.PrivHex {
				t.Errorf("Mismatch in user_one encrypted DB private key: %+v", cfgLoaded)
			}
		}
		if acc.ProfileName == "user_two" {
			foundTwo = true
			if acc.Nickname != "UserTwo" || acc.PrivKey != "" || acc.PubKey != cfg2.PubHex {
				t.Errorf("Mismatch in user_two registry keys (PrivKey must be empty in registry): %+v", acc)
			}
			if acc.DBPath == "" {
				t.Errorf("Missing DBPath in user_two registry")
			}
			sdb2, err := OpenSQLiteDB(db2)
			if err == nil && sdb2 != nil {
				cfgLoaded2, err := sdb2.LoadProfileConfig("user_two")
				if err != nil || cfgLoaded2 == nil || cfgLoaded2.PrivHex != cfg2.PrivHex {
					t.Errorf("Mismatch in user_two encrypted DB private key: %+v", cfgLoaded2)
				}
				_ = sdb2.Close()
			}
		}
	}
	if !foundOne || !foundTwo {
		t.Fatalf("Profiles missing in registry: foundOne=%v foundTwo=%v", foundOne, foundTwo)
	}

	// 7. Migrate live network directory if present
	for _, liveDir := range []string{"../../../networks/nostr_bbs_network_v1", "../../networks/nostr_bbs_network_v1", "../networks/nostr_bbs_network_v1", "networks/nostr_bbs_network_v1"} {
		if _, err := os.Stat(fmt.Sprintf("%s/nostr_storage.db", liveDir)); err == nil {
			_ = DecomposeAndMigrateLegacyDatabase(liveDir, models.BBS_NETWORK_TAG)
		}
	}
}

func TestPurgeForeignNetworkAreasFromDefault(t *testing.T) {
	prof := "purge_net_prof"
	defer DeleteLocalProfile(prof)

	ps, err := NewProfileStorageWithNetwork(prof, models.BBS_NETWORK_TAG)
	if err != nil {
		t.Fatalf("create profile failed: %v", err)
	}
	// Reset the once-guard so this test exercises the purge even if another
	// test already opened this storage.
	foreignAreaPurgeOnce.Delete(ps.DBPath)

	secretKey := "5f5997fa9c3e9d069660e19c86ee950539333956b97eba6b121a117b2e0d7ffa"
	foreignTags := [][]string{{"t", secretKey}, {"t", "RU.SELFIE"}, {"area", "RU.SELFIE"}}
	bbsTags := [][]string{{"t", models.BBS_NETWORK_TAG}, {"area", "EN.NOSTR.BBS"}}

	// Conference whose messages are ALL foreign-tagged -> must be purged
	for i := 0; i < 3; i++ {
		_ = ps.DB.InsertMessage(prof, &models.Message{
			ID: fmt.Sprintf("f%d", i), From: "x", FromPK: "aa", Body: "m",
			TS: time.Now().Unix(), Tags: foreignTags,
		}, "RU.SELFIE")
	}
	_ = ps.DB.SaveEchoArea(models.BBS_NETWORK_TAG, &models.EchoArea{Name: "RU.SELFIE", Description: "d"})
	// Conference with at least one BBS-tagged message -> must stay
	_ = ps.DB.InsertMessage(prof, &models.Message{
		ID: "b1", From: "x", FromPK: "aa", Body: "m",
		TS: time.Now().Unix(), Tags: bbsTags,
	}, "EN.NOSTR.BBS")
	_ = ps.DB.InsertMessage(prof, &models.Message{
		ID: "b2", From: "x", FromPK: "aa", Body: "m",
		TS: time.Now().Unix(), Tags: foreignTags,
	}, "EN.NOSTR.BBS")

	ps.PurgeForeignNetworkAreasFromDefault()

	msgs, _ := ps.DB.LoadMessagesByArea(prof, "RU.SELFIE", 10)
	if len(msgs) != 0 {
		t.Fatalf("foreign-tagged conference messages not purged: %d left", len(msgs))
	}
	if ea, _ := ps.DB.GetEchoArea(models.BBS_NETWORK_TAG, "RU.SELFIE"); ea != nil {
		t.Fatalf("foreign-tagged conference area row not purged")
	}
	msgsBBS, _ := ps.DB.LoadMessagesByArea(prof, "EN.NOSTR.BBS", 10)
	if len(msgsBBS) != 2 {
		t.Fatalf("BBS conference wrongly purged: %d messages left", len(msgsBBS))
	}
}

func TestRenameLocalProfile(t *testing.T) {
	oldName := "renoldprof"
	newName := "rennewprof"
	otherName := "renotherprof"
	defer DeleteLocalProfile(oldName)
	defer DeleteLocalProfile(newName)
	defer DeleteLocalProfile(otherName)

	priv := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	pub := "abcdef0123456789abcdef0123456789abcdef0123456789abcdef0123456789"

	// Profile lives natively in a secret network
	writeNativeProfileCfg(t, oldName, "rename_net_x", oldName, priv, pub)
	writeNativeProfileCfg(t, otherName, "rename_net_x", otherName, priv, pub)

	ps, err := NewProfileStorageWithNetwork(oldName, "rename_net_x")
	if err != nil {
		t.Fatalf("create profile failed: %v", err)
	}
	ok, _ := ps.AddContact("Bob", ps.Config.Npub, "test")
	if !ok {
		t.Fatalf("AddContact failed")
	}

	// Duplicate guard: cannot rename onto an existing own profile
	if err := RenameLocalProfile(oldName, otherName); err == nil {
		t.Fatalf("expected error renaming onto an existing profile name")
	}

	if err := RenameLocalProfile(oldName, newName); err != nil {
		t.Fatalf("rename failed: %v", err)
	}

	// Old storage path must be gone; new one must open with the same identity
	if _, err := os.Stat(filepath.Join(GetNetworkStorageDir("rename_net_x"), fmt.Sprintf("nostr_%s.json", oldName))); !os.IsNotExist(err) {
		t.Fatalf("old config file still exists after rename")
	}
	psNew, err := NewProfileStorageWithNetwork(newName, "rename_net_x")
	if err != nil {
		t.Fatalf("open renamed profile failed: %v", err)
	}
	if psNew.Config.PrivHex != priv {
		t.Fatalf("identity changed after rename")
	}
	if psNew.Config.Nickname != newName {
		t.Fatalf("nickname not updated, got '%s'", psNew.Config.Nickname)
	}
	if len(psNew.Peers) != 1 {
		t.Fatalf("contacts lost after rename")
	}

	// Registry must reference the new name only
	foundOld, foundNew := false, false
	if accs, err := ListLocalAccounts(); err == nil {
		for _, a := range accs {
			if strings.EqualFold(a.ProfileName, oldName) || strings.EqualFold(a.Nickname, oldName) {
				foundOld = true
			}
			if strings.EqualFold(a.ProfileName, newName) && strings.EqualFold(a.NetworkKey, "rename_net_x") {
				foundNew = true
			}
		}
	}
	if foundOld {
		t.Fatalf("old profile name still discovered")
	}
	if !foundNew {
		t.Fatalf("renamed profile not discovered")
	}

	// Renaming a non-existent profile errors
	if err := RenameLocalProfile(fmt.Sprintf("no_such_%d", time.Now().UnixNano()), "whatever"); err == nil {
		t.Fatalf("expected error renaming non-existent profile")
	}
}

func TestMultiNetworkSameProfileNameDiscovery(t *testing.T) {
	tempProfile := fmt.Sprintf("dupe_user_%d", time.Now().UnixNano())
	defer DeleteLocalProfile(tempProfile)

	// Create profile in default BBS network
	ps1, err := NewProfileStorageWithNetwork(tempProfile, models.BBS_NETWORK_TAG)
	if err != nil {
		t.Fatalf("Failed to create profile in default net: %v", err)
	}

	// Create profile with SAME name NATIVELY in a custom secret network
	// (config written into that network's dir before storage is opened —
	// storage never roams identities across networks).
	customNet := fmt.Sprintf("custom_net_%d", time.Now().UnixNano())
	defer os.RemoveAll(GetNetworkStorageDir(customNet))

	writeNativeProfileCfg(t, tempProfile, customNet, tempProfile, ps1.Config.PrivHex, ps1.Config.PubHex)
	ps2, err := NewProfileStorageWithNetwork(tempProfile, customNet)
	if err != nil {
		t.Fatalf("Failed to create profile in custom net: %v", err)
	}

	accs, err := ListLocalAccounts()
	if err != nil {
		t.Fatalf("ListLocalAccounts failed: %v", err)
	}
	t.Logf("accs found (%d): %+v", len(accs), accs)

	var foundDef, foundCustom bool
	for _, acc := range accs {
		if strings.EqualFold(acc.ProfileName, tempProfile) {
			if acc.NetworkKey == models.BBS_NETWORK_TAG {
				foundDef = true
			}
			if acc.NetworkKey == customNet {
				foundCustom = true
			}
		}
	}

	if !foundDef {
		t.Errorf("Profile %s was not discovered for default network %s", tempProfile, models.BBS_NETWORK_TAG)
	}
	if !foundCustom {
		t.Errorf("Profile %s was not discovered for custom network %s", tempProfile, customNet)
	}
	_ = ps1
	_ = ps2
}

func TestPurgeOldMessages(t *testing.T) {
	tempUser := fmt.Sprintf("test_purge_user_%d", time.Now().UnixNano())
	defer DeleteLocalProfile(tempUser)

	ps, err := NewProfileStorage(tempUser)
	if err != nil {
		t.Fatalf("Failed to create profile: %v", err)
	}

	myPK := ps.Config.PubHex
	otherPK := "1111222233334444555566667777888899990000aaaaabbbbccccddddeeeeffff"
	now := time.Now().Unix()

	// 1. Insert messages:
	// mOldOther: 10 days old, other author in EN.NOSTR.BBS -> should be purged
	_ = ps.DB.InsertMessage(tempUser, &models.Message{
		ID:     "m_old_other",
		FromPK: otherPK,
		From:   "Other",
		Body:   "old message from other",
		TS:     now - 10*86400,
	}, "EN.NOSTR.BBS")

	// mOldMine: 10 days old, MY author in EN.NOSTR.BBS -> should be KEPT if keepOwn=true
	_ = ps.DB.InsertMessage(tempUser, &models.Message{
		ID:     "m_old_mine",
		FromPK: myPK,
		From:   "Me",
		Body:   "old message from me",
		TS:     now - 10*86400,
	}, "EN.NOSTR.BBS")

	// mNewOther: 1 hour old, other author in EN.NOSTR.BBS -> should be KEPT
	_ = ps.DB.InsertMessage(tempUser, &models.Message{
		ID:     "m_new_other",
		FromPK: otherPK,
		From:   "Other",
		Body:   "fresh message",
		TS:     now - 3600,
	}, "EN.NOSTR.BBS")

	// mOldNetmail: 10 days old in NETMAIL -> should NEVER be purged by echo purge
	_ = ps.DB.InsertMessage(tempUser, &models.Message{
		ID:     "m_old_netmail",
		FromPK: otherPK,
		From:   "Other",
		Body:   "secret netmail",
		TS:     now - 10*86400,
		IsE2E:  true,
	}, "NETMAIL")

	// Purge older than 2 days (keepOwn=true)
	deleted, err := ps.PurgeOldMessages("EN.NOSTR.BBS", 2*86400, true, myPK)
	if err != nil {
		t.Fatalf("PurgeOldMessages failed: %v", err)
	}
	if deleted != 1 {
		t.Fatalf("Expected 1 deleted message, got %d", deleted)
	}

	// Verify remaining messages in EN.NOSTR.BBS
	remaining, _ := ps.DB.LoadMessagesByArea(tempUser, "EN.NOSTR.BBS", 50)
	if len(remaining) != 2 {
		t.Fatalf("Expected 2 remaining messages in EN.NOSTR.BBS, got %d", len(remaining))
	}

	hasMine := false
	hasNew := false
	for _, m := range remaining {
		if m.ID == "m_old_mine" {
			hasMine = true
		}
		if m.ID == "m_new_other" {
			hasNew = true
		}
		if m.ID == "m_old_other" {
			t.Fatalf("m_old_other should have been purged!")
		}
	}
	if !hasMine || !hasNew {
		t.Fatalf("Missing expected messages: hasMine=%v hasNew=%v", hasMine, hasNew)
	}

	// Verify NETMAIL is untouched
	netmailMsgs, _ := ps.DB.LoadMessagesByArea(tempUser, "NETMAIL", 50)
	if len(netmailMsgs) != 1 || netmailMsgs[0].ID != "m_old_netmail" {
		t.Fatalf("NETMAIL message was modified or deleted!")
	}

	// 2. Test empty profile_name and millisecond timestamps
	_ = ps.DB.InsertMessage("", &models.Message{
		ID:     "m_old_empty_profile",
		FromPK: otherPK,
		From:   "Other",
		Body:   "old message with empty profile",
		TS:     now - 10*86400,
	}, "en.nostr.bbs")

	_ = ps.DB.InsertMessage(tempUser, &models.Message{
		ID:     "m_old_millis",
		FromPK: otherPK,
		From:   "Other",
		Body:   "old message with millis TS",
		TS:     (now - 10*86400) * 1000,
	}, "EN..NOSTR..BBS")

	del2, err := ps.PurgeOldMessages("EN.NOSTR.BBS", 2*86400, true, myPK)
	if err != nil {
		t.Fatalf("PurgeOldMessages round 2 failed: %v", err)
	}
	if del2 != 2 {
		t.Fatalf("Expected 2 deleted messages in round 2, got %d", del2)
	}
}

func TestFileTransferStorage(t *testing.T) {
	tempUser := fmt.Sprintf("test_transfer_user_%d", time.Now().UnixNano())
	defer DeleteLocalProfile(tempUser)

	ps, err := NewProfileStorage(tempUser)
	if err != nil {
		t.Fatalf("Failed to create profile: %v", err)
	}

	tr1 := &p2pfile.FileTransferItem{
		ID:        "sess_outbox_1",
		Direction: p2pfile.DirOutgoing,
		FileName:  "offline_video.mp4",
		FileSize:  10485760,
		FilePath:  "/outbox/offline_video.mp4",
		PeerNick:  "conference_public",
		PeerPK:    "echo_area_pubkey",
		Status:    p2pfile.StatusPending,
		CreatedAt: time.Now().Unix(),
	}

	tr2 := &p2pfile.FileTransferItem{
		ID:        "sess_inbox_1",
		Direction: p2pfile.DirIncoming,
		FileName:  "photo.jpg",
		FileSize:  204800,
		PeerNick:  "Alice",
		PeerPK:    "alice_pk_123",
		Status:    p2pfile.StatusTransferring,
		CreatedAt: time.Now().Unix(),
	}

	if err := ps.SaveFileTransfer(tr1); err != nil {
		t.Fatalf("SaveFileTransfer tr1 failed: %v", err)
	}
	if err := ps.SaveFileTransfer(tr2); err != nil {
		t.Fatalf("SaveFileTransfer tr2 failed: %v", err)
	}

	// 1. Get by direction
	outboxList, err := ps.GetFileTransfers(p2pfile.DirOutgoing)
	if err != nil {
		t.Fatalf("GetFileTransfers OUTBOX failed: %v", err)
	}
	if len(outboxList) != 1 || outboxList[0].ID != "sess_outbox_1" {
		t.Fatalf("Expected 1 outbox transfer, got: %+v", outboxList)
	}

	inboxList, err := ps.GetFileTransfers(p2pfile.DirIncoming)
	if err != nil {
		t.Fatalf("GetFileTransfers INBOX failed: %v", err)
	}
	if len(inboxList) != 1 || inboxList[0].ID != "sess_inbox_1" {
		t.Fatalf("Expected 1 inbox transfer, got: %+v", inboxList)
	}

	allList, err := ps.GetFileTransfers("")
	if err != nil {
		t.Fatalf("GetFileTransfers all failed: %v", err)
	}
	if len(allList) != 2 {
		t.Fatalf("Expected 2 total transfers, got %d", len(allList))
	}

	// 2. Get single transfer
	rec, err := ps.GetFileTransfer("sess_outbox_1")
	if err != nil || rec == nil {
		t.Fatalf("GetFileTransfer failed: %v", err)
	}
	if rec.FileName != "offline_video.mp4" || rec.Status != p2pfile.StatusPending {
		t.Fatalf("Mismatch in fetched transfer: %+v", rec)
	}

	// 3. Update transfer status
	err = ps.UpdateFileTransferStatus("sess_outbox_1", p2pfile.StatusCompleted, 10485760, 100, 524288, "/saved/offline_video.mp4", "")
	if err != nil {
		t.Fatalf("UpdateFileTransferStatus failed: %v", err)
	}

	recUpdated, _ := ps.GetFileTransfer("sess_outbox_1")
	if recUpdated.Status != p2pfile.StatusCompleted || recUpdated.Percent != 100 || recUpdated.SavedPath != "/saved/offline_video.mp4" {
		t.Fatalf("Status not updated properly: %+v", recUpdated)
	}

	// 4. UpdateMessageEventID test
	msg := &models.Message{
		ID:     "msg_pending_1",
		From:   tempUser,
		Body:   "Hello video",
		TS:     time.Now().Unix(),
		Status: "pending",
	}
	_ = ps.DB.InsertMessage(tempUser, msg, "EN.NOSTR.BBS")

	err = ps.UpdateMessageEventID("msg_pending_1", "ev_nostr_real_hash_123", "")
	if err != nil {
		t.Fatalf("UpdateMessageEventID failed: %v", err)
	}

	msgs, _ := ps.DB.LoadMessagesByArea(tempUser, "EN.NOSTR.BBS", 10)
	var foundMsg *models.Message
	for _, m := range msgs {
		if m.ID == "ev_nostr_real_hash_123" {
			foundMsg = m
			break
		}
	}
	if foundMsg == nil {
		t.Fatalf("Expected message ID updated to ev_nostr_real_hash_123, got: %+v", msgs)
	}
	if foundMsg.Status != "sent" {
		t.Fatalf("Expected message status to be 'sent', got '%s'", foundMsg.Status)
	}

	// 5. Delete transfer
	if err := ps.DeleteFileTransfer("sess_inbox_1"); err != nil {
		t.Fatalf("DeleteFileTransfer failed: %v", err)
	}
	inboxAfterDel, _ := ps.GetFileTransfers(p2pfile.DirIncoming)
	if len(inboxAfterDel) != 0 {
		t.Fatalf("Expected 0 inbox transfers after deletion, got %d", len(inboxAfterDel))
	}
}

func TestDuplicateNickPeerHandlingAndDeletion(t *testing.T) {
	tempUser := fmt.Sprintf("test_dupe_peer_%d", time.Now().UnixNano())
	defer DeleteLocalProfile(tempUser)

	ps, err := NewProfileStorage(tempUser)
	if err != nil {
		t.Fatalf("Failed to create profile: %v", err)
	}

	pk1 := "1111111111111111111111111111111111111111111111111111111111111111"
	pk2 := "2222222222222222222222222222222222222222222222222222222222222222"

	// 1. Save first peer "mal"
	ps.SavePeer(pk1, "mal", "contact")
	if len(ps.Peers) != 1 {
		t.Fatalf("Expected 1 peer, got %d", len(ps.Peers))
	}

	// 2. Save second peer with SAME nick "mal" but DIFFERENT pubkey
	ps.SavePeer(pk2, "mal", "netmail")
	if len(ps.Peers) != 2 {
		t.Fatalf("Expected 2 peers with different pubkeys, got %d", len(ps.Peers))
	}

	// Check that second peer got disambiguated nick
	var foundDupe bool
	for _, p := range ps.Peers {
		if strings.EqualFold(p.PubKey, pk2) && strings.Contains(p.Nick, "(") {
			foundDupe = true
		}
	}
	if !foundDupe {
		t.Errorf("Expected second peer's nickname to be disambiguated with pubkey snippet")
	}

	// 3. Test reloading from SQLite
	loadedPeers, err := ps.DB.LoadPeers(tempUser)
	if err != nil {
		t.Fatalf("LoadPeers failed: %v", err)
	}
	if len(loadedPeers) != 2 {
		t.Fatalf("Expected 2 peers loaded from SQLite, got %d: %+v", len(loadedPeers), loadedPeers)
	}

	// 4. Test deleting the first peer (pk1)
	deleted, msg := ps.DeletePeerByPubKey(pk1)
	if !deleted {
		t.Fatalf("DeletePeerByPubKey failed: %s", msg)
	}
	if len(ps.Peers) != 1 {
		t.Fatalf("Expected 1 peer in memory after delete, got %d", len(ps.Peers))
	}

	// Check that pk1 is also deleted from SQLite
	loadedAfterDel, _ := ps.DB.LoadPeers(tempUser)
	if len(loadedAfterDel) != 1 {
		t.Fatalf("Expected 1 peer in SQLite after delete, got %d: %+v", len(loadedAfterDel), loadedAfterDel)
	}
	for _, p := range loadedAfterDel {
		if strings.EqualFold(p.PubKey, pk1) {
			t.Fatalf("Deleted peer pk1 still found in SQLite!")
		}
	}
}

func TestPinPersistenceAcrossReload(t *testing.T) {
	tempUser := fmt.Sprintf("test_pin_user_%d", time.Now().UnixNano())
	defer DeleteLocalProfile(tempUser)

	ps, err := NewProfileStorage(tempUser)
	if err != nil {
		t.Fatalf("Failed to create profile: %v", err)
	}

	testArea := "EN.NOSTR.BBS"
	pinnedID := "test_msg_hash_999888"

	// 1. Pin message
	err = ps.SetAreaPinnedMessage(testArea, pinnedID)
	if err != nil {
		t.Fatalf("SetAreaPinnedMessage failed: %v", err)
	}

	// Verify in memory / current storage
	if ps.GetAreaPinnedMessage(testArea) != pinnedID {
		t.Fatalf("Expected %s, got %s", pinnedID, ps.GetAreaPinnedMessage(testArea))
	}

	// 2. Reload storage from disk as a new session (simulating profile switch or app restart)
	psReloaded, err := NewProfileStorage(tempUser)
	if err != nil {
		t.Fatalf("Reload failed: %v", err)
	}

	areas := psReloaded.LoadAreas()
	var foundArea *models.EchoArea
	for _, a := range areas {
		if strings.EqualFold(CanonicalAreaName(a.Name), testArea) {
			foundArea = a
			break
		}
	}
	if foundArea == nil {
		t.Fatalf("Area %s not found in reloaded areas", testArea)
	}
	if foundArea.PinnedMsgID != pinnedID {
		t.Fatalf("Expected reloaded area to have PinnedMsgID=%s, got %q", pinnedID, foundArea.PinnedMsgID)
	}

	// 3. Unpin
	err = psReloaded.SetAreaPinnedMessage(testArea, "")
	if err != nil {
		t.Fatalf("Unpin failed: %v", err)
	}

	// Reload again to verify unpin persisted
	psUnpinned, _ := NewProfileStorage(tempUser)
	unpinnedAreas := psUnpinned.LoadAreas()
	for _, a := range unpinnedAreas {
		if strings.EqualFold(CanonicalAreaName(a.Name), testArea) {
			if a.PinnedMsgID != "" {
				t.Fatalf("Expected PinnedMsgID to be empty after unpin, got %q", a.PinnedMsgID)
			}
		}
	}
}

func TestSecretNetworkAndProfileDiscoveryWithEncryptedDb(t *testing.T) {
	tempProfile := fmt.Sprintf("secretuser%d", time.Now().UnixNano()%100000)
	defer DeleteLocalProfile(tempProfile)

	secretNetName := "ä1"
	sanNetKey := models.SanitizeNetworkKey(secretNetName)
	netDir := GetNetworkStorageDir(sanNetKey)
	_ = os.MkdirAll(netDir, 0755)
	defer os.RemoveAll(netDir)

	// Generate a 32-byte master key
	rawKey := make([]byte, 32)
	for i := range rawKey {
		rawKey[i] = byte(i + 1)
	}
	masterKeyHex := hex.EncodeToString(rawKey)

	// Create Android SharedPreferences XML in ../shared_prefs/golded_crypto_vault.xml
	baseDataDir := getBaseDataDir()
	prefDir := filepath.Join(baseDataDir, "shared_prefs")
	_ = os.MkdirAll(prefDir, 0755)
	prefFile := filepath.Join(prefDir, "golded_crypto_vault.xml")
	xmlContent := fmt.Sprintf(`<?xml version='1.0' encoding='utf-8' standalone='yes' ?>
<map>
    <string name="master_db_key_hex">%s</string>
</map>`, masterKeyHex)
	_ = os.WriteFile(prefFile, []byte(xmlContent), 0600)
	defer os.RemoveAll(prefDir)

	// Create SQLite DB with encrypted profile_config and __db_crypto_meta__
	dbPath := filepath.Join(netDir, fmt.Sprintf("nostr_%s.db", tempProfile))
	sdb, err := OpenSQLiteDB(dbPath)
	if err != nil {
		t.Fatalf("Failed to open test db: %v", err)
	}

	salt := make([]byte, SaltLen)
	for i := range salt {
		salt[i] = byte(i + 42)
	}
	derivedKey := DeriveDBKey(rawKey, salt)
	verifierEnc, _ := EncryptField(derivedKey, VerifierPlaintext)

	_, _ = sdb.db.Exec(`CREATE TABLE IF NOT EXISTS __db_crypto_meta__ (key TEXT PRIMARY KEY, value TEXT NOT NULL)`)
	_, _ = sdb.db.Exec(`INSERT OR REPLACE INTO __db_crypto_meta__ (key, value) VALUES ('salt', ?), ('verifier', ?)`,
		hex.EncodeToString(salt), verifierEnc)

	rawPrivHex := "abcdef0123456789abcdef0123456789abcdef0123456789abcdef0123456789"
	encPrivHex, _ := EncryptField(derivedKey, rawPrivHex)
	savedNetsJSON := fmt.Sprintf(`[{"name":"%s","key":"%s"}]`, secretNetName, sanNetKey)
	encNetsJSON, _ := EncryptField(derivedKey, savedNetsJSON)

	_, _ = sdb.db.Exec(`INSERT OR REPLACE INTO profile_config (profile_name, nickname, pub_hex, priv_hex, npub, network_key, active_area, relays_json, saved_networks_json, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		tempProfile, tempProfile, "pub123", encPrivHex, "npub123", sanNetKey, "EN.NOSTR.BBS", "[]", encNetsJSON, time.Now().Unix(), time.Now().Unix())

	_ = sdb.Close()

	// Clear global key in memory to simulate fresh startup where Go must discover key via SharedPreferences
	SetGlobalDatabaseKey("")

	// 1. Test ListSavedNetworksGlobal: should discover ä1!
	nets := ListSavedNetworksGlobal()
	foundNet := false
	for _, n := range nets {
		if strings.EqualFold(n.Key, sanNetKey) || strings.EqualFold(n.Name, secretNetName) {
			foundNet = true
			break
		}
	}
	if !foundNet {
		t.Fatalf("Expected secret network '%s' (%s) in ListSavedNetworksGlobal, got: %+v", secretNetName, sanNetKey, nets)
	}

	// 2. Test ListLocalAccounts: should discover tempProfile in secret network with decrypted privKey
	accs, err := ListLocalAccounts()
	if err != nil {
		t.Fatalf("ListLocalAccounts failed: %v", err)
	}
	var foundAcc *models.LocalAccount
	for _, a := range accs {
		if strings.EqualFold(a.ProfileName, tempProfile) {
			foundAcc = &a
			break
		}
	}
	if foundAcc == nil {
		t.Fatalf("Expected account '%s' in ListLocalAccounts, got: %+v", tempProfile, accs)
	}
	if foundAcc.PrivKey != "" {
		t.Fatalf("Expected empty privKey in ListLocalAccounts for security, got '%s'", foundAcc.PrivKey)
	}
	if foundAcc.NetworkKey != sanNetKey {
		t.Fatalf("Expected NetworkKey '%s', got '%s'", sanNetKey, foundAcc.NetworkKey)
	}

	// 3. Re-open DB to verify it remains encrypted with __db_crypto_meta__ preserved
	sdbEnc, err := OpenSQLiteDB(dbPath)
	if err != nil {
		t.Fatalf("Failed to open encrypted DB: %v", err)
	}
	defer sdbEnc.Close()

	var metaCount int
	_ = sdbEnc.db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='__db_crypto_meta__'`).Scan(&metaCount)
	if metaCount == 0 {
		t.Fatalf("Expected __db_crypto_meta__ to exist for encrypted DB, but was not found")
	}

	cfg, err := sdbEnc.LoadProfileConfig(tempProfile)
	if err != nil || cfg == nil {
		t.Fatalf("Failed to load profile config from encrypted DB: %v", err)
	}
	if cfg.PrivHex != rawPrivHex {
		t.Fatalf("Expected decrypted PrivHex '%s', got '%s'", rawPrivHex, cfg.PrivHex)
	}
}

func TestSecretNetworkWithUnicodeNameAndMaskedDir(t *testing.T) {
	tempProf := "charlie_test_unicode"
	secretNetName := "ü1"
	secretNetKey := "5f5997fa9c3e9d069660e19c86ee950539333956b97eba6b121a117b2e0d7ffa"

	netDir := GetNetworkStorageDir(secretNetKey)
	_ = os.MkdirAll(netDir, 0755)
	defer os.RemoveAll(netDir)

	// Save network globally to networks.json
	SaveNetworkGlobal(secretNetName, secretNetKey)
	defer RemoveSavedNetworkGlobal(secretNetKey)

	// Create profiles.json inside the masked directory
	acc := models.LocalAccount{
		ProfileName: tempProf,
		Nickname:    "CharlieTest",
		PubKey:      "pub777",
		PubHex:      "pub777",
		PrivKey:     "priv777",
		PrivHex:     "priv777",
		Npub:        "npub777",
		NetworkKey:  secretNetKey,
		NetworkName: secretNetName,
		DefaultArea: "EN.TALK",
		RelayCount:  5,
		Path:        filepath.Join(netDir, fmt.Sprintf("nostr_%s.db", tempProf)),
		DBPath:      filepath.Join(netDir, fmt.Sprintf("nostr_%s.db", tempProf)),
	}
	if err := UpsertProfileRegistry(netDir, acc); err != nil {
		t.Fatalf("Failed to upsert profile registry: %v", err)
	}

	// 1. Check ListSavedNetworksGlobal discovers "ü1"
	nets := ListSavedNetworksGlobal()
	var foundNet *models.SavedNetwork
	for _, n := range nets {
		if strings.EqualFold(n.Key, secretNetKey) || n.Name == secretNetName {
			foundNet = &n
			break
		}
	}
	if foundNet == nil {
		t.Fatalf("Expected network '%s' with key '%s' in ListSavedNetworksGlobal, got: %+v", secretNetName, secretNetKey, nets)
	}
	if foundNet.Name != secretNetName {
		t.Fatalf("Expected network display name '%s', got '%s'", secretNetName, foundNet.Name)
	}

	// 2. Check ListLocalAccounts discovers profile "charlie_test_unicode" with network "ü1"
	accs, err := ListLocalAccounts()
	if err != nil {
		t.Fatalf("ListLocalAccounts failed: %v", err)
	}
	var foundAcc *models.LocalAccount
	for _, a := range accs {
		if strings.EqualFold(a.ProfileName, tempProf) {
			foundAcc = &a
			break
		}
	}
	if foundAcc == nil {
		t.Fatalf("Expected account '%s' in ListLocalAccounts, got: %+v", tempProf, accs)
	}
	if foundAcc.NetworkName != secretNetName {
		t.Fatalf("Expected account NetworkName '%s', got '%s'", secretNetName, foundAcc.NetworkName)
	}
	if foundAcc.NetworkKey != secretNetKey {
		t.Fatalf("Expected account NetworkKey '%s', got '%s'", secretNetKey, foundAcc.NetworkKey)
	}
}

func TestListLocalAccountsDiscoversAllProfilesAcrossNetworks(t *testing.T) {
	tmpDir, err := os.MkdirTemp("", "golded_profile_disc_test_*")
	if err != nil {
		t.Fatalf("Failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tmpDir)

	oldBase := getBaseDataDir()
	SetBaseDataDir(tmpDir)
	defer SetBaseDataDir(oldBase)

	// Network 1: Default BBS network directory with profiles.json
	bbsDir := filepath.Join(tmpDir, "networks", models.BBS_NETWORK_TAG)
	_ = os.MkdirAll(bbsDir, 0755)
	bbsAcc := models.LocalAccount{
		ProfileName: "user_bbs",
		Nickname:    "UserBBS",
		PubKey:      "pub_bbs_123",
		PubHex:      "pub_bbs_123",
		PrivKey:     "priv_bbs_123",
		PrivHex:     "priv_bbs_123",
		NetworkKey:  models.BBS_NETWORK_TAG,
		NetworkName: "Public Nostr BBS",
	}
	_ = UpsertProfileRegistry(bbsDir, bbsAcc)

	// Network 2: Secret network ü1 in masked directory with profiles.json
	secKey := "5f5997fa9c3e9d069660e19c86ee950539333956b97eba6b121a117b2e0d7ffa"
	secDir := GetNetworkStorageDir(secKey)
	_ = os.MkdirAll(secDir, 0755)
	SaveNetworkGlobal("ü1", secKey)
	defer RemoveSavedNetworkGlobal(secKey)

	secAcc := models.LocalAccount{
		ProfileName: "user_sec",
		Nickname:    "UserSec",
		PubKey:      "pub_sec_456",
		PubHex:      "pub_sec_456",
		PrivKey:     "priv_sec_456",
		PrivHex:     "priv_sec_456",
		NetworkKey:  secKey,
		NetworkName: "ü1",
	}
	_ = UpsertProfileRegistry(secDir, secAcc)

	// Database 3: Standalone SQLite DB in secDir where profile_name is "default", but nickname is "CharlieDefault"
	defDBPath := filepath.Join(secDir, "nostr_legacy_default.db")
	sdb, err := OpenSQLiteDB(defDBPath)
	if err != nil {
		t.Fatalf("Failed to create defDB: %v", err)
	}
	cfgDef := models.ProfileConfig{
		Nickname:   "CharlieDefault",
		PubHex:     "pub_chr_789",
		PrivHex:    "priv_chr_789",
		NetworkKey: secKey,
	}
	_ = sdb.SaveProfileConfig(cfgDef, "default")
	_ = sdb.Close()

	// Execute ListLocalAccounts
	accs, err := ListLocalAccounts()
	if err != nil {
		t.Fatalf("ListLocalAccounts failed: %v", err)
	}

	foundBBS := false
	foundSec := false
	foundChrDef := false

	for _, a := range accs {
		if strings.EqualFold(a.Nickname, "UserBBS") {
			foundBBS = true
			if a.NetworkKey != models.BBS_NETWORK_TAG {
				t.Errorf("UserBBS: expected NetworkKey %s, got %s", models.BBS_NETWORK_TAG, a.NetworkKey)
			}
		}
		if strings.EqualFold(a.Nickname, "UserSec") {
			foundSec = true
			if a.NetworkName != "ü1" {
				t.Errorf("UserSec: expected NetworkName ü1, got %s", a.NetworkName)
			}
		}
		if strings.EqualFold(a.Nickname, "CharlieDefault") {
			foundChrDef = true
			if a.NetworkName != "ü1" {
				t.Errorf("CharlieDefault: expected NetworkName ü1, got %s", a.NetworkName)
			}
		}
	}

	if !foundBBS {
		t.Errorf("Expected UserBBS to be discovered in ListLocalAccounts, but got: %+v", accs)
	}
	if !foundSec {
		t.Errorf("Expected UserSec to be discovered in ListLocalAccounts, but got: %+v", accs)
	}
	if !foundChrDef {
		t.Errorf("Expected CharlieDefault to be discovered in ListLocalAccounts, but got: %+v", accs)
	}
}

func TestDefaultProfileAndNostrStorageDbDiscovery(t *testing.T) {
	testDir := filepath.Join(os.TempDir(), fmt.Sprintf("test_default_profile_discovery_%d", time.Now().UnixNano()))
	_ = os.MkdirAll(testDir, 0755)
	defer os.RemoveAll(testDir)

	SetBaseDataDir(testDir)

	// Create legacy nostr_storage.db with profile_name="default", nickname=""
	legacyDBPath := filepath.Join(testDir, "nostr_storage.db")
	db, err := OpenSQLiteDB(legacyDBPath)
	if err != nil {
		t.Fatalf("Failed to create nostr_storage.db: %v", err)
	}
	_, err = db.db.Exec(`
		INSERT OR REPLACE INTO profile_config (
			profile_name, nickname, pub_hex, priv_hex, npub, network_key, active_area, relays_json, saved_networks_json, created_at, updated_at
		) VALUES ('default', '', '1122334455667788', 'aabbccddeeff0011', 'npub1testdefault', 'nostr_bbs_network_v1', 'EN.NOSTR.BBS', '[]', '[]', 1700000000, 1700000000)
	`)
	if err != nil {
		t.Fatalf("Failed to insert default profile: %v", err)
	}
	_ = db.Close()

	// Create a separate custom directory simulating external storage / Android databases
	customDir := filepath.Join(os.TempDir(), fmt.Sprintf("test_custom_search_dir_%d", time.Now().UnixNano()))
	_ = os.MkdirAll(customDir, 0755)
	defer os.RemoveAll(customDir)

	customDBPath := filepath.Join(customDir, "android_storage.db")
	cdb, err := OpenSQLiteDB(customDBPath)
	if err != nil {
		t.Fatalf("Failed to create android_storage.db: %v", err)
	}
	_, err = cdb.db.Exec(`
		INSERT OR REPLACE INTO profile_config (
			profile_name, nickname, pub_hex, priv_hex, npub, network_key, active_area, relays_json, saved_networks_json, created_at, updated_at
		) VALUES ('agent007', 'Agent 007', '9988776655443322', 'ffeeddccbbaa9988', 'npub1testagent', 'ü1', 'GENERAL', '[]', '[]', 1700000000, 1700000000)
	`)
	if err != nil {
		t.Fatalf("Failed to insert custom profile: %v", err)
	}
	_ = cdb.Close()

	// Register custom directory dynamically
	AddSearchBase(customDir)

	// Discover accounts
	accs, err := ListLocalAccounts()
	if err != nil {
		t.Fatalf("ListLocalAccounts failed: %v", err)
	}

	foundDefault := false
	foundAgent := false
	for _, a := range accs {
		if strings.EqualFold(a.ProfileName, "default") {
			foundDefault = true
			if !strings.Contains(strings.ToLower(a.Nickname), "default") && a.Nickname != "Default" {
				t.Errorf("Expected nickname to be human readable for default profile, got %s", a.Nickname)
			}
		}
		if strings.EqualFold(a.ProfileName, "agent007") || strings.EqualFold(a.Nickname, "Agent 007") {
			foundAgent = true
			if a.NetworkName != "ü1" && a.NetworkKey != "ü1" {
				t.Errorf("Expected network ü1, got name %s key %s", a.NetworkName, a.NetworkKey)
			}
		}
	}

	if !foundDefault {
		t.Fatalf("Expected default profile with keys to be discovered from nostr_storage.db, got: %+v", accs)
	}
	if !foundAgent {
		t.Fatalf("Expected agent007 to be discovered from custom search base, got: %+v", accs)
	}
}

func TestSeedAssetsDiscoveryAndDecryption(t *testing.T) {
	seedSrc := filepath.Join("..", "..", "..", "android", "app", "src", "main", "assets", "seed_data")
	if _, err := os.Stat(seedSrc); os.IsNotExist(err) {
		t.Skip("seed_data directory does not exist yet")
	}

	tmpDir, err := os.MkdirTemp("", "golded_seed_test_*")
	if err != nil {
		t.Fatalf("Failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tmpDir)

	// Copy seed assets to tmpDir
	copyErr := filepath.Walk(seedSrc, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(seedSrc, path)
		if err != nil {
			return err
		}
		target := filepath.Join(tmpDir, rel)
		if info.IsDir() {
			return os.MkdirAll(target, 0755)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		return os.WriteFile(target, data, 0644)
	})
	if copyErr != nil {
		t.Fatalf("Failed to copy seed assets: %v", copyErr)
	}

	oldBase := getBaseDataDir()
	SetBaseDataDir(tmpDir)
	defer SetBaseDataDir(oldBase)
	AddSearchBase(tmpDir)

	// 1. Verify ListLocalAccounts finds charlie and alice in BBS and ü1
	accs, err := ListLocalAccounts()
	if err != nil {
		t.Fatalf("ListLocalAccounts failed on seed assets: %v", err)
	}

	foundCharlieBBS := false
	foundAliceBBS := false
	foundCharlieU1 := false
	foundAliceU1 := false

	for _, a := range accs {
		if strings.EqualFold(a.ProfileName, "charlie") && (a.NetworkKey == models.BBS_NETWORK_TAG || a.NetworkName == "Nostr BBS") {
			foundCharlieBBS = true
		}
		if strings.EqualFold(a.ProfileName, "alice") && (a.NetworkKey == models.BBS_NETWORK_TAG || a.NetworkName == "Nostr BBS") {
			foundAliceBBS = true
		}
		if strings.EqualFold(a.ProfileName, "charlie") && (a.NetworkName == "ü1" || strings.HasPrefix(a.NetworkKey, "5f5997fa")) {
			foundCharlieU1 = true
		}
		if strings.EqualFold(a.ProfileName, "alice") && (a.NetworkName == "ü1" || strings.HasPrefix(a.NetworkKey, "5f5997fa")) {
			foundAliceU1 = true
		}
	}

	if !foundCharlieBBS {
		t.Errorf("Expected charlie in Nostr BBS to be discovered, got: %+v", accs)
	}
	if !foundAliceBBS {
		t.Errorf("Expected alice in Nostr BBS to be discovered, got: %+v", accs)
	}
	if !foundCharlieU1 {
		t.Errorf("Expected charlie in ü1 to be discovered, got: %+v", accs)
	}
	if !foundAliceU1 {
		t.Errorf("Expected alice in ü1 to be discovered, got: %+v", accs)
	}

	// 2. Test opening encrypted database for charlie in BBS
	bbsDB := filepath.Join(tmpDir, "networks", models.BBS_NETWORK_TAG, "nostr_charlie.db")
	if _, err := os.Stat(bbsDB); err == nil {
		sdbBBS, err := OpenSQLiteDB(bbsDB)
		if err != nil {
			t.Fatalf("Failed to open encrypted BBS charlie DB: %v", err)
		}
		cfg, err := sdbBBS.LoadProfileConfig("charlie")
		if err != nil || cfg == nil || cfg.PubHex == "" {
			t.Fatalf("Failed to load profile config from BBS charlie DB: %v", err)
		}
		_ = sdbBBS.Close()
	}

	// 3. Test opening encrypted database for charlie in ü1 (different key!)
	secDB := filepath.Join(tmpDir, "networks", "net_d8c7381d5cf7747f", "nostr_charlie.db")
	if _, err := os.Stat(secDB); err == nil {
		sdbSec, err := OpenSQLiteDB(secDB)
		if err != nil {
			t.Fatalf("Failed to open encrypted ü1 charlie DB: %v", err)
		}
		cfg, err := sdbSec.LoadProfileConfig("charlie")
		if err != nil || cfg == nil || cfg.PubHex == "" {
			t.Fatalf("Failed to load profile config from ü1 charlie DB: %v", err)
		}
		_ = sdbSec.Close()
	}
}

func TestSecretNetworkBBSConferencesIsolation(t *testing.T) {
	secretNetKey := "sec_test_net_999"

	// 1. Check IsLegitimateBBSArea in secret network:
	// Domain names, URLs, hex hashes, and network keys must be forbidden.
	invalidAreas := []string{
		"nostr.band", "primal.net", "chat.damus.io", "http://example.com",
		"abcdef0123456789abcdef0123456789", "sec_test_net_999", "A",
	}
	for _, area := range invalidAreas {
		if IsLegitimateBBSArea(area, secretNetKey, "") {
			t.Errorf("Invalid area '%s' should be FORBIDDEN in secret network '%s'", area, secretNetKey)
		}
	}

	// Legitimate secret network areas: users are free to use ANY valid BBS conference names,
	// including RU.*, SU.*, FIDONET.*, and clean single words!
	allowedAreas := []string{
		"NETMAIL", "SECRETCHAT", "DEV", "MYAREA", "NEW", "CONF123",
		"RU.SECRET", "RU.TALK", "RU.DEV", "SU.GENERAL", "FIDONET.CRYPTO",
	}
	for _, area := range allowedAreas {
		if !IsLegitimateBBSArea(area, secretNetKey, "") {
			t.Errorf("Area '%s' should be ALLOWED in secret network '%s'", area, secretNetKey)
		}
	}

	// 2. Test PurgeDefaultNetworkAreasFromSecret
	tmpDir, err := os.MkdirTemp("", "golded_sec_purge_test_*")
	if err != nil {
		t.Fatalf("Failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tmpDir)

	dbFile := filepath.Join(tmpDir, "test.db")
	sdb, err := OpenSQLiteDB(dbFile)
	if err != nil {
		t.Fatalf("Failed to open test db: %v", err)
	}
	defer sdb.Close()

	// Seed DB with legitimate secret areas and a leaked domain/URL junk area
	_ = sdb.SaveEchoArea(secretNetKey, &models.EchoArea{Name: "RU.SECRET", Description: "Secret RU echo"})
	_ = sdb.SaveEchoArea(secretNetKey, &models.EchoArea{Name: "RU.TALK", Description: "Secret talk"})
	_ = sdb.SaveEchoArea(secretNetKey, &models.EchoArea{Name: "SECRETCHAT", Description: "Secret echo"})
	_ = sdb.SaveEchoArea(secretNetKey, &models.EchoArea{Name: "nostr.band", Description: "Leaked domain junk"})
	_ = sdb.SaveEchoArea(secretNetKey, &models.EchoArea{Name: "NETMAIL", Description: "Personal mail"})

	areasJSONPath := filepath.Join(tmpDir, "areas.json")
	initialJSON := []*models.EchoArea{
		{Name: "RU.SECRET", Description: "Secret RU echo"},
		{Name: "RU.TALK", Description: "Secret talk"},
		{Name: "SECRETCHAT", Description: "Secret echo"},
		{Name: "nostr.band", Description: "Leaked domain junk"},
		{Name: "NETMAIL", Description: "Personal mail"},
	}
	rawD, _ := json.MarshalIndent(initialJSON, "", "  ")
	_ = os.WriteFile(areasJSONPath, rawD, 0600)

	ps := &ProfileStorage{
		DB:          sdb,
		DBPath:      dbFile,
		AreasPath:   areasJSONPath,
		NetworkKey:  secretNetKey,
		ProfileName: "alice",
		Config:      models.ProfileConfig{Area: "RU.SECRET", NetworkKey: secretNetKey},
	}

	ps.PurgeDefaultNetworkAreasFromSecret()

	// Verify areas.json was sanitized: junk (nostr.band) was removed, while RU.SECRET, RU.TALK and SECRETCHAT remain!
	purgedAreas := ps.LoadAreas()
	for _, a := range purgedAreas {
		if a.Name == "nostr.band" {
			t.Errorf("Leaked junk domain '%s' remained in areas.json after purge", a.Name)
		}
	}
	hasRUTalk, hasRUSecret, hasSecretChat := false, false, false
	for _, a := range purgedAreas {
		if a.Name == "RU.TALK" {
			hasRUTalk = true
		}
		if a.Name == "RU.SECRET" {
			hasRUSecret = true
		}
		if a.Name == "SECRETCHAT" {
			hasSecretChat = true
		}
	}
	if !hasRUTalk || !hasRUSecret || !hasSecretChat {
		t.Errorf("Legitimate secret network areas were wrongly purged! Areas: %+v", purgedAreas)
	}

	// Verify DB was sanitized
	dbAreas, err := sdb.LoadEchoAreas(secretNetKey)
	if err != nil {
		t.Fatalf("LoadEchoAreas failed: %v", err)
	}
	for _, a := range dbAreas {
		if a.Name == "nostr.band" {
			t.Errorf("Leaked junk domain '%s' remained in SQLite DB after purge", a.Name)
		}
	}

	// Verify config.Area for RU.SECRET was preserved
	if ps.Config.Area != "RU.SECRET" {
		t.Errorf("Expected ps.Config.Area to remain 'RU.SECRET', got: '%s'", ps.Config.Area)
	}
}

func TestProfileScannerExcludesManifestAndAllowsDigitSuffix(t *testing.T) {
	tmpDir, err := os.MkdirTemp("", "golded_manifest_filter_test_*")
	if err != nil {
		t.Fatalf("Failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tmpDir)

	oldBase := getBaseDataDir()
	SetBaseDataDir(tmpDir)
	defer SetBaseDataDir(oldBase)

	bbsDir := filepath.Join(tmpDir, "networks", models.BBS_NETWORK_TAG)
	_ = os.MkdirAll(bbsDir, 0755)

	// 1. Place fake update manifest files in both root and network dir
	manifestJSON := `{"version":"1.1.0","app_id":"nostr_golded"}`
	_ = os.WriteFile(filepath.Join(tmpDir, "nostr_golded_manifest.json"), []byte(manifestJSON), 0644)
	_ = os.WriteFile(filepath.Join(tmpDir, "nostr_golded_manifest_v1.1.0.json"), []byte(manifestJSON), 0644)
	_ = os.WriteFile(filepath.Join(bbsDir, "nostr_golded_manifest.json"), []byte(manifestJSON), 0644)

	// 2. Place a valid legacy JSON profile with a _<digits> suffix (alex_1990)
	alexJSON := `{"nickname":"alex_1990","privkey_hex":"1111111111111111111111111111111111111111111111111111111111111111","pubkey_hex":"2222222222222222222222222222222222222222222222222222222222222222","npub":"npub1alex1990","network_key":"nostr_bbs_network_v1"}`
	_ = os.WriteFile(filepath.Join(bbsDir, "nostr_alex_1990.json"), []byte(alexJSON), 0600)

	// 3. Verify MigrateLegacyJSONDir ignores manifest files and migrates alex_1990
	MigrateLegacyJSONDir(tmpDir, models.BBS_NETWORK_TAG)
	if _, err := os.Stat(filepath.Join(tmpDir, "nostr_golded_manifest.db")); !os.IsNotExist(err) {
		t.Fatalf("MigrateLegacyJSONDir wrongly created DB for nostr_golded_manifest.json")
	}

	// 4. Verify ListLocalAccounts discovers alex_1990 and ignores all *manifest*.json
	InvalidateLocalAccountsCache()
	accs, err := ListLocalAccounts()
	if err != nil {
		t.Fatalf("ListLocalAccounts failed: %v", err)
	}

	foundAlex := false
	for _, a := range accs {
		if strings.Contains(strings.ToLower(a.ProfileName), "manifest") || strings.Contains(strings.ToLower(a.Nickname), "manifest") {
			t.Fatalf("Manifest file leaked into ListLocalAccounts: %+v", a)
		}
		if a.ProfileName == "alex_1990" {
			foundAlex = true
		}
	}
	if !foundAlex {
		t.Fatalf("Expected valid user profile 'alex_1990' to be discovered, got: %+v", accs)
	}
}
