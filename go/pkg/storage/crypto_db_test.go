package storage

import (
	"bytes"
	"database/sql"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"nostr_bbs/pkg/models"
	"nostr_bbs/pkg/p2pfile"
)

func TestDatabaseEncryptionAndMigration(t *testing.T) {
	tempDir, err := os.MkdirTemp("", "test_db_enc_*")
	if err != nil {
		t.Fatalf("Failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tempDir)

	dbPath := filepath.Join(tempDir, "nostr_alice.db")
	passphrase := []byte("super_secret_master_passphrase_42")

	// Step 1: Create an UNENCRYPTED database with plaintext records
	rawDB, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("Failed to open raw sqlite: %v", err)
	}
	schema := `
	CREATE TABLE profile_config (
		profile_name TEXT PRIMARY KEY,
		nickname TEXT NOT NULL,
		pub_hex TEXT NOT NULL,
		priv_hex TEXT NOT NULL,
		npub TEXT,
		network_key TEXT,
		active_area TEXT,
		relays_json TEXT,
		saved_networks_json TEXT,
		gift_wrap_mode INTEGER DEFAULT 0,
		burn_on_read_mode INTEGER DEFAULT 0,
		privacy_stealth INTEGER DEFAULT 0,
		created_at INTEGER,
		updated_at INTEGER
	);
	CREATE TABLE messages (
		profile_name TEXT NOT NULL,
		id TEXT NOT NULL,
		area TEXT NOT NULL,
		from_nick TEXT NOT NULL,
		from_pk TEXT,
		to_nick TEXT,
		subject TEXT,
		body TEXT,
		ts INTEGER,
		is_e2e INTEGER DEFAULT 0,
		peer_pk TEXT,
		peer_nick TEXT,
		image_path TEXT,
		attachment_name TEXT,
		raw_event_json TEXT,
		delivery_status TEXT DEFAULT 'sent',
		PRIMARY KEY(profile_name, id)
	);
	CREATE TABLE ratchet_sessions (
		profile_name TEXT NOT NULL,
		peer_pk TEXT NOT NULL,
		state_json TEXT NOT NULL,
		updated_at INTEGER NOT NULL,
		PRIMARY KEY(profile_name, peer_pk)
	);
	CREATE TABLE file_transfers (
		profile_name TEXT NOT NULL,
		session_id TEXT NOT NULL,
		file_name TEXT NOT NULL,
		file_size INTEGER NOT NULL,
		file_path TEXT,
		direction TEXT NOT NULL,
		status TEXT NOT NULL,
		peer_pk TEXT,
		peer_nick TEXT,
		sha256 TEXT,
		key_hex TEXT,
		created_at INTEGER NOT NULL,
		completed_at INTEGER,
		error_msg TEXT,
		bytes_done INTEGER NOT NULL DEFAULT 0,
		percent INTEGER NOT NULL DEFAULT 0,
		saved_path TEXT NOT NULL DEFAULT '',
		PRIMARY KEY(profile_name, session_id)
	);
	`
	if _, err := rawDB.Exec(schema); err != nil {
		t.Fatalf("Failed to create tables: %v", err)
	}

	// Insert plaintext records
	plaintextPriv := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	_, err = rawDB.Exec(`
		INSERT INTO profile_config (profile_name, nickname, pub_hex, priv_hex, network_key, active_area, relays_json, created_at, updated_at)
		VALUES ('alice', 'alice_nick', 'pubkey123', ?, 'nostr_bbs_network_v1', 'EN.NOSTR.BBS', '[]', 100, 100)
	`, plaintextPriv)
	if err != nil {
		t.Fatalf("Failed to insert plaintext profile: %v", err)
	}

	plainSubject := "Secret Plan"
	plainBody := "Attack at dawn with full force."
	_, err = rawDB.Exec(`
		INSERT INTO messages (profile_name, id, area, from_nick, from_pk, to_nick, subject, body, ts, raw_event_json, peer_pk, peer_nick)
		VALUES ('alice', 'msg001', 'CONFIDENTIAL', 'alice', 'pk123', 'all', ?, ?, 200, '', '', '')
	`, plainSubject, plainBody)
	if err != nil {
		t.Fatalf("Failed to insert plaintext message: %v", err)
	}

	plainRatchet := `{"root_key":"deadbeef","chain_key":"cafebabe"}`
	_, err = rawDB.Exec(`
		INSERT INTO ratchet_sessions (profile_name, peer_pk, state_json, updated_at)
		VALUES ('alice', 'bob_pk', ?, 300)
	`, plainRatchet)
	if err != nil {
		t.Fatalf("Failed to insert plaintext ratchet session: %v", err)
	}

	plainKeyHex := "aabbccddeeff00112233445566778899"
	_, err = rawDB.Exec(`
		INSERT INTO file_transfers (profile_name, session_id, file_name, file_size, direction, status, key_hex, created_at)
		VALUES ('alice', 'ft001', 'secret.pdf', 1024, 'OUTBOX', 'COMPLETED', ?, 400)
	`, plainKeyHex)
	if err != nil {
		t.Fatalf("Failed to insert plaintext file transfer: %v", err)
	}
	_ = rawDB.Close()

	// Step 2: Open with SQLiteDB providing encryption key -> Automatic migration must trigger!
	encDB, err := OpenSQLiteDBWithKey(dbPath, passphrase)
	if err != nil {
		t.Fatalf("OpenSQLiteDBWithKey with passphrase failed: %v", err)
	}

	// Verify that reading through encDB returns the decrypted plaintext
	p, err := encDB.LoadProfileConfig("alice")
	if err != nil {
		t.Fatalf("LoadProfileConfig failed: %v", err)
	}
	if p.PrivHex != plaintextPriv {
		t.Errorf("Expected decrypted privHex %s, got %s", plaintextPriv, p.PrivHex)
	}

	msgsMap, err := encDB.LoadAllMessages("alice")
	if err != nil {
		t.Fatalf("LoadAllMessages failed: %v", err)
	}
	msgs := msgsMap["CONFIDENTIAL"]
	if len(msgs) != 1 {
		t.Fatalf("Expected 1 message in CONFIDENTIAL area, got %d", len(msgs))
	}
	if msgs[0].Subj != plainSubject || msgs[0].Body != plainBody {
		t.Errorf("Expected decrypted msg '%s'/'%s', got '%s'/'%s'", plainSubject, plainBody, msgs[0].Subj, msgs[0].Body)
	}

	ratchetState, err := encDB.LoadRatchetSession("alice", "bob_pk")
	if err != nil {
		t.Fatalf("LoadRatchetSession failed: %v", err)
	}
	if ratchetState != plainRatchet {
		t.Errorf("Expected decrypted ratchet '%s', got '%s'", plainRatchet, ratchetState)
	}

	ft, err := encDB.GetFileTransfer("alice", "ft001")
	if err != nil {
		t.Fatalf("GetFileTransfer failed: %v", err)
	}
	if ft == nil || ft.Offer == nil || ft.Offer.KeyHex != plainKeyHex {
		t.Errorf("Expected decrypted file transfer key '%s', got '%v'", plainKeyHex, ft)
	}

	// Step 3: Insert NEW records with encryption active
	newMsg := &models.Message{
		ID:   "msg002",
		From: "alice",
		Subj: "Second Secret",
		Body: "Top secret content 123",
		TS:   time.Now().Unix(),
	}
	if err := encDB.InsertMessage("alice", newMsg, "CONFIDENTIAL"); err != nil {
		t.Fatalf("InsertMessage failed: %v", err)
	}

	newFt := &p2pfile.FileTransferItem{
		ID:        "ft002",
		FileName:  "classified.png",
		FileSize:  2048,
		Direction: p2pfile.TransferDirection("INBOX"),
		Status:    p2pfile.StatusPending,
		Offer: &p2pfile.FileOffer{
			SessionID: "ft002",
			KeyHex:    "fedcba9876543210fedcba9876543210",
		},
	}
	if err := encDB.SaveFileTransfer("alice", newFt); err != nil {
		t.Fatalf("SaveFileTransfer failed: %v", err)
	}

	_ = encDB.Close()

	// Step 4: Verify directly on disk that the entire DB is ChaCha20-Poly1305 encrypted (no plaintext header or secrets)
	diskBytes, err := os.ReadFile(dbPath)
	if err != nil {
		t.Fatalf("Failed to read encrypted db file: %v", err)
	}
	if bytes.HasPrefix(diskBytes, sqlitePlaintextHeader) {
		t.Fatalf("Expected encrypted sqlite3mc header, got plaintext SQLite format 3 header")
	}
	if bytes.Contains(diskBytes, []byte(plaintextPriv)) || bytes.Contains(diskBytes, []byte("super_secret_msg")) {
		t.Fatalf("Plaintext secret leaked in encrypted db file on disk")
	}
	verifyRaw, err := sql.Open("sqlite", dbPath)
	if err == nil {
		var rawPriv string
		if qErr := verifyRaw.QueryRow(`SELECT priv_hex FROM profile_config WHERE profile_name = 'alice'`).Scan(&rawPriv); qErr == nil {
			t.Errorf("Expected unkeyed raw sqlite query to fail, but got priv_hex=%s", rawPriv)
		}
		_ = verifyRaw.Close()
	}

	// Step 5: Test opening database with key succeeds and decrypts
	reopenDB, err := OpenSQLiteDBWithKey(dbPath, passphrase)
	if err != nil {
		t.Fatalf("Expected clean open of encrypted database, got error: %v", err)
	}
	defer reopenDB.Close()

	reopenedProf, err := reopenDB.LoadProfileConfig("alice")
	if err != nil || reopenedProf.PrivHex != plaintextPriv {
		t.Fatalf("Failed to decrypt profile after reopen: %v", err)
	}
}

func TestCorruptedDatabaseError(t *testing.T) {
	tempDir, err := os.MkdirTemp("", "test_corrupt_*")
	if err != nil {
		t.Fatalf("Failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tempDir)

	dbPath := filepath.Join(tempDir, "nostr_corrupt.db")
	corruptBytes := []byte("NOT_A_VALID_SQLITE_DATABASE_GARBAGE")

	// Create a corrupted file
	if err := os.WriteFile(dbPath, corruptBytes, 0600); err != nil {
		t.Fatalf("Failed to write corrupt file: %v", err)
	}

	// Non-destructive mode (default): must return error and preserve file untouched
	if _, err := OpenSQLiteDB(dbPath); err == nil {
		t.Fatalf("Expected error opening corrupted database when AutoRecoverOnKeyMismatch=false")
	}
	afterBytes, err := os.ReadFile(dbPath)
	if err != nil || !bytes.Equal(afterBytes, corruptBytes) {
		t.Fatalf("Expected corrupted file to remain untouched when AutoRecoverOnKeyMismatch=false")
	}

	// Explicit AutoRecoverOnKeyMismatch=true: self-heals in non-interactive test environments
	prevAutoRecover := AutoRecoverOnKeyMismatch
	AutoRecoverOnKeyMismatch = true
	defer func() { AutoRecoverOnKeyMismatch = prevAutoRecover }()
	healedDB, err := OpenSQLiteDB(dbPath)
	if err != nil {
		t.Fatalf("Expected self-healing of corrupted SQLite database when AutoRecoverOnKeyMismatch=true, got error: %v", err)
	}
	_ = healedDB.Close()

	// Test wrong encryption key recovery
	goodDBPath := filepath.Join(tempDir, "nostr_good.db")
	correctKey := []byte("correct_passphrase_32_bytes_ok!")
	wrongKey := []byte("wrong_passphrase_32_bytes_failed")

	goodDB, err := OpenSQLiteDBWithKey(goodDBPath, correctKey)
	if err != nil {
		t.Fatalf("Failed to create encrypted database: %v", err)
	}
	_ = goodDB.Close()

	// Clear in-memory global key and overwrite db.key with invalid key (simulating corrupted/changed key file on disk)
	SetGlobalDatabaseKey("")
	_ = os.WriteFile(filepath.Join(tempDir, "db.key"), []byte(hex.EncodeToString(wrongKey)), 0600)

	oldRecover := AutoRecoverOnKeyMismatch
	AutoRecoverOnKeyMismatch = true
	defer func() { AutoRecoverOnKeyMismatch = oldRecover }()

	// Reopen with wrong key on disk: must auto-recover and purge unreadable data
	recoveredDB, err := OpenSQLiteDB(goodDBPath)
	if err != nil {
		t.Fatalf("Expected auto-recovery on wrong key, got error: %v", err)
	}
	_ = recoveredDB.Close()

	notice := GetAndClearDatabaseResetNotice()
	if notice == "" {
		t.Errorf("Expected database reset notice, got empty string")
	}
}

func TestEnsureAllLocalDatabasesEncrypted(t *testing.T) {
	tempDir, err := os.MkdirTemp("", "test_sweep_*")
	if err != nil {
		t.Fatalf("Failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tempDir)

	netDir := filepath.Join(tempDir, "networks", "test_net")
	_ = os.MkdirAll(netDir, 0755)

	dbPath := filepath.Join(netDir, "test.db")
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("Failed to open sqlite: %v", err)
	}
	_, _ = db.Exec("CREATE TABLE profile_config (profile_name TEXT PRIMARY KEY, priv_hex TEXT, saved_networks_json TEXT);")
	_, _ = db.Exec("INSERT INTO profile_config VALUES ('bob', 'plaintext123', '');")
	_ = db.Close()

	encList, err := EnsureAllLocalDatabasesEncrypted(tempDir)
	if err != nil {
		t.Fatalf("EnsureAllLocalDatabasesEncrypted failed: %v", err)
	}
	if len(encList) != 1 {
		t.Fatalf("Expected 1 migrated database, got %d", len(encList))
	}

	// Verify file is full-page encrypted on disk
	diskBytes, err := os.ReadFile(dbPath)
	if err != nil {
		t.Fatalf("Failed to read encrypted db: %v", err)
	}
	if bytes.HasPrefix(diskBytes, sqlitePlaintextHeader) {
		t.Fatalf("Expected encrypted sqlite3mc header, got plaintext SQLite format 3 header")
	}
	if verifyRaw, err := sql.Open("sqlite", dbPath); err == nil {
		var priv string
		if qErr := verifyRaw.QueryRow("SELECT priv_hex FROM profile_config WHERE profile_name = 'bob'").Scan(&priv); qErr == nil {
			t.Errorf("Expected unkeyed sqlite query to fail, got %s", priv)
		}
		_ = verifyRaw.Close()
	}
}

func TestDatabaseAutoRekeyOnMismatchedKey(t *testing.T) {
	tempDir, err := os.MkdirTemp("", "rekey_test_*")
	if err != nil {
		t.Fatalf("Failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tempDir)

	dbPath := filepath.Join(tempDir, "nostr_rekey.db")
	keyA := []byte("original_key_32_bytes_long_1234")
	keyB := []byte("new_biometric_key_32_bytes_long_")

	// 1. Open with keyA and insert secret data
	sdbA, err := OpenSQLiteDBWithKey(dbPath, keyA)
	if err != nil {
		t.Fatalf("Failed to open with keyA: %v", err)
	}
	cfg := models.ProfileConfig{
		Nickname: "alice",
		PubHex:   "pub123",
		PrivHex:  "super_secret_privkey_hex",
		Area:     "EN.NOSTR.BBS",
		Relays:   []string{"wss://relay1.com"},
	}
	if err := sdbA.SaveProfileConfig(cfg, "alice"); err != nil {
		t.Fatalf("SaveProfileConfig failed: %v", err)
	}
	_ = sdbA.Close()

	// Place keyA in db.key inside tempDir so candidate finder can discover it
	_ = os.WriteFile(filepath.Join(tempDir, "db.key"), []byte(hex.EncodeToString(keyA)), 0600)

	// 2. Open with keyB (different key, simulating biometric master key arriving after db.key was used)
	sdbB, err := OpenSQLiteDBWithKey(dbPath, keyB)
	if err != nil {
		t.Fatalf("Open with keyB should succeed via auto-rekeying, but failed: %v", err)
	}
	defer sdbB.Close()

	// 3. Verify data is cleanly decrypted with keyB!
	loadedCfg, err := sdbB.LoadProfileConfig("alice")
	if err != nil {
		t.Fatalf("LoadProfileConfig with keyB failed: %v", err)
	}
	if loadedCfg.PrivHex != "super_secret_privkey_hex" {
		t.Fatalf("Expected 'super_secret_privkey_hex', got '%s'", loadedCfg.PrivHex)
	}

	// 4. Close and re-open with keyB directly without db.key to verify database was migrated
	_ = sdbB.Close()
	_ = os.Remove(filepath.Join(tempDir, "db.key"))

	sdbBReopen, err := OpenSQLiteDBWithKey(dbPath, keyB)
	if err != nil {
		t.Fatalf("Re-open directly with keyB failed: %v", err)
	}
	defer sdbBReopen.Close()

	loadedReopen, err := sdbBReopen.LoadProfileConfig("alice")
	if err != nil {
		t.Fatalf("LoadProfileConfig on re-opened db failed: %v", err)
	}
	if loadedReopen.PrivHex != "super_secret_privkey_hex" {
		t.Fatalf("Expected 'super_secret_privkey_hex' after re-open, got '%s'", loadedReopen.PrivHex)
	}
}

func TestLegacyJSONMigrationAndPurge(t *testing.T) {
	tempDir, err := os.MkdirTemp("", "legacy_json_mig_*")
	if err != nil {
		t.Fatalf("Failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tempDir)

	netDir := filepath.Join(tempDir, "networks", models.BBS_NETWORK_TAG)
	if err := os.MkdirAll(netDir, 0755); err != nil {
		t.Fatalf("Failed to create netDir: %v", err)
	}

	// Write legacy plaintext JSON files on disk
	legacyCfg := `{
		"nickname": "alice",
		"pub_hex": "pub_alice_123",
		"privkey_hex": "priv_alice_secret_hex_999",
		"network_key": "nostr_bbs_network_v1",
		"active_area": "EN.NOSTR.BBS",
		"relays": ["wss://relay.damus.io"],
		"saved_networks": [{"name": "secret_clan", "key": "clan_secret_key", "creator": "alice"}]
	}`
	cfgPath := filepath.Join(netDir, "nostr_alice.json")
	peersPath := filepath.Join(netDir, "nostr_peers_alice.json")
	readPath := filepath.Join(netDir, "nostr_read_alice.json")
	delPath := filepath.Join(netDir, "nostr_deleted_alice.json")
	killPath := filepath.Join(netDir, "nostr_killlist_alice.json")
	sgPath := filepath.Join(netDir, "secret_groups_alice.json")
	leftSgPath := filepath.Join(netDir, "left_secret_groups_alice.json")

	_ = os.WriteFile(cfgPath, []byte(legacyCfg), 0600)
	_ = os.WriteFile(peersPath, []byte(`{"bob":{"nick":"bob","pubkey":"pub_bob","added_at":100}}`), 0600)
	_ = os.WriteFile(readPath, []byte(`["ev_read_1","ev_read_2"]`), 0600)
	_ = os.WriteFile(delPath, []byte(`{"ev_del_1":true}`), 0600)
	_ = os.WriteFile(killPath, []byte(`[{"pubkey":"troll_pk","nick":"troll_nick"}]`), 0600)
	_ = os.WriteFile(sgPath, []byte(`[{"id":"grp1","name":"TopSecret","master_secret_hex":"deadbeefcafebabe"}]`), 0600)
	_ = os.WriteFile(leftSgPath, []byte(`{"grp_old":1700000000}`), 0600)

	// Set base data dir for test isolation
	oldBase := GetBaseDataDir()
	SetBaseDataDir(tempDir)
	defer SetBaseDataDir(oldBase)

	// Run PurgeLegacyPlaintextSecrets on baseDir (simulating EnsureAllLocalDatabasesEncrypted or startup)
	PurgeLegacyPlaintextSecrets(tempDir)

	// Verify all legacy plaintext JSON files are removed from disk
	for _, p := range []string{cfgPath, peersPath, readPath, delPath, killPath, sgPath, leftSgPath} {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Errorf("Expected legacy plaintext file %s to be deleted after migration, but it still exists", p)
		}
	}

	// Open ProfileStorage and verify everything was migrated into encrypted SQLite
	ps, err := NewProfileStorageWithNetwork("alice", models.BBS_NETWORK_TAG)
	if err != nil {
		t.Fatalf("NewProfileStorageWithNetwork failed: %v", err)
	}
	defer func() {
		if ps.DB != nil {
			_ = ps.DB.Close()
		}
	}()

	if err := ps.LoadOrCreateConfig(); err != nil {
		t.Fatalf("LoadOrCreateConfig failed: %v", err)
	}
	if ps.Config.PrivHex != "priv_alice_secret_hex_999" {
		t.Errorf("Expected migrated PrivHex, got %s", ps.Config.PrivHex)
	}
	// Check saved networks
	foundClan := false
	for _, sn := range ps.Config.SavedNetworks {
		if sn.Key == "clan_secret_key" {
			foundClan = true
			break
		}
	}
	if !foundClan {
		t.Errorf("Expected migrated SavedNetworks with key clan_secret_key, got %+v", ps.Config.SavedNetworks)
	}

	ps.LoadPeers()
	if peer, ok := ps.Peers["bob"]; !ok || peer.Nick != "bob" {
		t.Errorf("Expected migrated peer bob, got %+v", ps.Peers)
	}
	ps.LoadReadEvents()
	if !ps.ReadEvents["ev_read_1"] || !ps.ReadEvents["ev_read_2"] {
		t.Errorf("Expected migrated read events, got %+v", ps.ReadEvents)
	}
	ps.LoadDeletedEvents()
	if !ps.DeletedEvents["ev_del_1"] {
		t.Errorf("Expected migrated deleted event, got %+v", ps.DeletedEvents)
	}
	killList, err := ps.LoadKillList()
	if err != nil {
		t.Fatalf("LoadKillList failed: %v", err)
	}
	if u, ok := killList["troll_pk"]; !ok || u.Nick != "troll_nick" {
		t.Errorf("Expected migrated kill list containing troll_pk, got %+v", killList)
	}

	sgMap, err := ps.DB.LoadSecretGroupsJSON("alice")
	if err != nil || !strings.Contains(sgMap["grp1"], "deadbeefcafebabe") {
		t.Errorf("Expected migrated secret group grp1, got %v (err=%v)", sgMap, err)
	}
	leftMap, err := ps.DB.LoadLeftSecretGroups("alice")
	if err != nil || leftMap["grp_old"] != 1700000000 {
		t.Errorf("Expected migrated left secret group grp_old, got %v (err=%v)", leftMap, err)
	}

	// Verify DB file is full-page encrypted on disk
	dbPath := filepath.Join(netDir, "nostr_alice.db")
	diskBytes, err := os.ReadFile(dbPath)
	if err != nil {
		t.Fatalf("Failed to read migrated db: %v", err)
	}
	if bytes.HasPrefix(diskBytes, sqlitePlaintextHeader) {
		t.Fatalf("Expected encrypted sqlite3mc header, got plaintext SQLite format 3 header")
	}
	if rawDB, err := sql.Open("sqlite", dbPath); err == nil {
		var rawPriv string
		if qErr := rawDB.QueryRow(`SELECT priv_hex FROM profile_config WHERE profile_name = 'alice'`).Scan(&rawPriv); qErr == nil {
			t.Errorf("Expected unkeyed sqlite query to fail, got %s", rawPriv)
		}
		_ = rawDB.Close()
	}
}

func TestResetDatabaseMasterKeyPreservesIdentityAndPeers(t *testing.T) {
	tempDir, err := os.MkdirTemp("", "test_reset_master_key_*")
	if err != nil {
		t.Fatalf("Failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tempDir)

	oldBase := GetBaseDataDir()
	SetBaseDataDir(tempDir)
	defer SetBaseDataDir(oldBase)

	oldGlobalKey := GetGlobalDatabaseKey()
	defer SetGlobalDatabaseKey(oldGlobalKey)

	initKey := "1111111111111111111111111111111111111111111111111111111111111111"
	SetGlobalDatabaseKey(initKey)

	ps, err := NewProfileStorageWithNetwork("alice", models.BBS_NETWORK_TAG)
	if err != nil {
		t.Fatalf("NewProfileStorageWithNetwork failed: %v", err)
	}
	expectedPub := "914f19caae833043c1a2e2230cf32fb6daae7978f98a2fd7ec7d3d4a26df6990"
	expectedPriv := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	ps.Config = models.ProfileConfig{
		Nickname:   "alice",
		PubHex:     expectedPub,
		PrivHex:    expectedPriv,
		NetworkKey: models.BBS_NETWORK_TAG,
		Area:       "EN.NOSTR.BBS",
	}
	if err := ps.DB.SaveProfileConfig(ps.Config, "alice"); err != nil {
		t.Fatalf("SaveProfileConfig failed: %v", err)
	}
	charliePK := "3333333333333333333333333333333333333333333333333333333333333333"
	if err := ps.DB.SavePeer("alice", models.Peer{
		PubKey:   charliePK,
		Nick:     "Charlie",
		Source:   "contact",
		AddedAt:  1000,
		LastSeen: 2000,
	}); err != nil {
		t.Fatalf("SavePeer failed: %v", err)
	}

	// Simulate closed DB instance before master key reset (e.g. triggered from recovery dialog)
	_ = ps.DB.Close()

	newKeyHex, err := ResetDatabaseMasterKey("alice", models.BBS_NETWORK_TAG)
	if err != nil {
		t.Fatalf("ResetDatabaseMasterKey failed: %v", err)
	}
	if newKeyHex == "" || newKeyHex == initKey {
		t.Fatalf("Expected new master key different from initial key, got %s", newKeyHex)
	}

	psAfter, err := NewProfileStorageWithNetwork("alice", models.BBS_NETWORK_TAG)
	if err != nil {
		t.Fatalf("NewProfileStorageWithNetwork after reset failed: %v", err)
	}
	defer func() {
		if psAfter.DB != nil {
			_ = psAfter.DB.Close()
		}
	}()

	cfgAfter, err := psAfter.DB.LoadProfileConfig("alice")
	if err != nil || cfgAfter == nil {
		t.Fatalf("LoadProfileConfig after reset failed: %v", err)
	}
	if cfgAfter.PubHex != expectedPub || cfgAfter.PrivHex != expectedPriv {
		t.Errorf("Expected identity preserved (%s / %s), got (%s / %s)", expectedPub, expectedPriv, cfgAfter.PubHex, cfgAfter.PrivHex)
	}

	peersAfter, err := psAfter.DB.LoadPeers("alice")
	if err != nil {
		t.Fatalf("LoadPeers after reset failed: %v", err)
	}
	if p, ok := peersAfter["Charlie"]; !ok || p.PubKey != charliePK {
		t.Errorf("Expected contact Charlie (%s) preserved after reset, got %+v", charliePK, peersAfter)
	}
}

func TestSyncProfileDMsFromOtherNetworksSecurity(t *testing.T) {
	tempDir, err := os.MkdirTemp("", "test_sync_dm_sec_*")
	if err != nil {
		t.Fatalf("Failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tempDir)

	oldBase := GetBaseDataDir()
	SetBaseDataDir(tempDir)
	defer SetBaseDataDir(oldBase)

	oldGlobalKey := GetGlobalDatabaseKey()
	defer SetGlobalDatabaseKey(oldGlobalKey)

	alicePub := "914f19caae833043c1a2e2230cf32fb6daae7978f98a2fd7ec7d3d4a26df6990"
	alicePriv := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	otherAlicePub := "d4a9c49d9805ea728636d867e3694ca48009bd25a8248e7688a71dfbf691480a"
	charliePK := "3333333333333333333333333333333333333333333333333333333333333333"

	// 1. Create Network A with keyA (saved in netA/db.key) and valid DM for alicePub
	netADir := GetNetworkStorageDir("net_alpha_secret")
	_ = os.MkdirAll(netADir, 0700)
	keyABytes, _ := hex.DecodeString("2222222222222222222222222222222222222222222222222222222222222222")
	_ = os.WriteFile(filepath.Join(netADir, "db.key"), []byte(hex.EncodeToString(keyABytes)), 0600)

	dbA, err := OpenSQLiteDBWithKey(filepath.Join(netADir, "nostr_alice.db"), keyABytes)
	if err != nil {
		t.Fatalf("OpenSQLiteDBWithKey netA failed: %v", err)
	}
	_ = dbA.SaveProfileConfig(models.ProfileConfig{
		Nickname: "alice",
		PubHex:   alicePub,
		PrivHex:  alicePriv,
	}, "alice")
	_ = dbA.InsertMessage("alice", &models.Message{
		ID:       "dm_valid_from_netA",
		From:     "Charlie",
		FromPK:   charliePK,
		To:       "alice",
		Subj:     "Hello",
		Body:     "Decrypted DM from Net A",
		TS:       1000,
		IsE2E:    true,
		PeerPK:   charliePK,
		PeerNick: "Charlie",
	}, "NETMAIL")
	_ = dbA.Close()

	// 2. Create Network B with a different Nostr identity (otherAlicePub) under the same profile name 'alice'
	netBDir := GetNetworkStorageDir("net_beta_foreign_identity")
	_ = os.MkdirAll(netBDir, 0700)
	dbB, err := OpenSQLiteDBWithKey(filepath.Join(netBDir, "nostr_alice.db"), keyABytes)
	if err != nil {
		t.Fatalf("OpenSQLiteDBWithKey netB failed: %v", err)
	}
	_ = dbB.SaveProfileConfig(models.ProfileConfig{
		Nickname: "alice",
		PubHex:   otherAlicePub,
		PrivHex:  "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
	}, "alice")
	_ = dbB.InsertMessage("alice", &models.Message{
		ID:       "dm_foreign_identity",
		From:     "alice",
		FromPK:   otherAlicePub,
		To:       "Charlie",
		Subj:     "Foreign",
		Body:     "Should NOT be imported into alicePub DB",
		TS:       2000,
		IsE2E:    true,
		PeerPK:   charliePK,
		PeerNick: "Charlie",
	}, "NETMAIL")
	_ = dbB.Close()

	// 3. Create Network C encrypted with an unknown key (db.key removed after creation) so its messages are undecryptable
	netCDir := GetNetworkStorageDir("net_gamma_undecryptable")
	_ = os.MkdirAll(netCDir, 0700)
	unknownKeyBytes, _ := hex.DecodeString("9999999999999999999999999999999999999999999999999999999999999999")
	dbC, err := OpenSQLiteDBWithKey(filepath.Join(netCDir, "nostr_alice.db"), unknownKeyBytes)
	if err != nil {
		t.Fatalf("OpenSQLiteDBWithKey netC failed: %v", err)
	}
	_ = dbC.SaveProfileConfig(models.ProfileConfig{
		Nickname: "alice",
		PubHex:   alicePub,
		PrivHex:  alicePriv,
	}, "alice")
	_ = dbC.InsertMessage("alice", &models.Message{
		ID:       "dm_undecryptable",
		From:     "Charlie",
		FromPK:   charliePK,
		To:       "alice",
		Subj:     "Mystery",
		Body:     "Locked with lost key",
		TS:       3000,
		IsE2E:    true,
		PeerPK:   charliePK,
		PeerNick: "Charlie",
	}, "NETMAIL")
	_ = dbC.Close()
	_ = os.Remove(filepath.Join(netCDir, "db.key"))

	// 4. Open main network DB with a brand new GlobalDatabaseKey (different from keyABytes!)
	mainKeyHex := "3333333333333333333333333333333333333333333333333333333333333333"
	SetGlobalDatabaseKey(mainKeyHex)
	mainKeyBytes, _ := hex.DecodeString(mainKeyHex)
	mainDir := GetNetworkStorageDir(models.BBS_NETWORK_TAG)
	_ = os.MkdirAll(mainDir, 0700)

	mainDB, err := OpenSQLiteDBWithKey(filepath.Join(mainDir, "nostr_alice.db"), mainKeyBytes)
	if err != nil {
		t.Fatalf("OpenSQLiteDBWithKey mainDB failed: %v", err)
	}
	defer mainDB.Close()

	_ = mainDB.SaveProfileConfig(models.ProfileConfig{
		Nickname: "alice",
		PubHex:   alicePub,
		PrivHex:  alicePriv,
	}, "alice")

	imported := mainDB.SyncProfileDMsFromOtherNetworks("alice")
	if imported != 1 {
		t.Errorf("Expected exactly 1 valid DM imported from Net A, got %d", imported)
	}

	msgs, err := mainDB.LoadMessagesByArea("alice", "NETMAIL", 100)
	if err != nil {
		t.Fatalf("LoadMessagesByArea failed: %v", err)
	}
	if len(msgs) != 1 {
		t.Fatalf("Expected 1 message in NETMAIL, got %d", len(msgs))
	}
	if msgs[0].ID != "dm_valid_from_netA" || msgs[0].Body != "Decrypted DM from Net A" {
		t.Errorf("Unexpected synced message: %+v", msgs[0])
	}
	if strings.HasPrefix(msgs[0].Body, CryptoPrefix) {
		t.Errorf("Message body still has CryptoPrefix: %s", msgs[0].Body)
	}
}

func TestSecretGroupsCaseInsensitive(t *testing.T) {
	tempDir := t.TempDir()
	key := make([]byte, 32)
	for i := range key {
		key[i] = byte(i + 1)
	}
	sdb, err := OpenSQLiteDBWithKey(filepath.Join(tempDir, "nostr_Alice.db"), key)
	if err != nil {
		t.Fatalf("OpenSQLiteDBWithKey failed: %v", err)
	}
	defer sdb.Close()

	// Save under "Alice"
	if err := sdb.SaveSecretGroupsJSON("Alice", map[string]string{
		"g1": `{"id":"g1","master_secret_hex":"aa"}`,
		"g2": `{"id":"g2","master_secret_hex":"bb"}`,
	}); err != nil {
		t.Fatalf("SaveSecretGroupsJSON(Alice) failed: %v", err)
	}
	if err := sdb.SaveLeftSecretGroups("Alice", map[string]int64{"g_left_1": 100}); err != nil {
		t.Fatalf("SaveLeftSecretGroups(Alice) failed: %v", err)
	}

	// Re-save under lowercase "alice" with g2 removed and g1 updated
	if err := sdb.SaveSecretGroupsJSON("alice", map[string]string{
		"g1": `{"id":"g1","master_secret_hex":"cc"}`,
	}); err != nil {
		t.Fatalf("SaveSecretGroupsJSON(alice) failed: %v", err)
	}
	if err := sdb.SaveLeftSecretGroups("alice", map[string]int64{"g_left_2": 200}); err != nil {
		t.Fatalf("SaveLeftSecretGroups(alice) failed: %v", err)
	}

	loaded, err := sdb.LoadSecretGroupsJSON("ALICE")
	if err != nil {
		t.Fatalf("LoadSecretGroupsJSON failed: %v", err)
	}
	if len(loaded) != 1 || !strings.Contains(loaded["g1"], `"cc"`) {
		t.Fatalf("expected only updated g1, got: %+v", loaded)
	}

	var rowCount int
	if err := sdb.db.QueryRow(`SELECT COUNT(*) FROM secret_groups WHERE LOWER(profile_name) = 'alice'`).Scan(&rowCount); err != nil {
		t.Fatalf("count query failed: %v", err)
	}
	if rowCount != 1 {
		t.Fatalf("expected 1 row in secret_groups, got %d", rowCount)
	}

	leftLoaded, err := sdb.LoadLeftSecretGroups("ALICE")
	if err != nil {
		t.Fatalf("LoadLeftSecretGroups failed: %v", err)
	}
	if len(leftLoaded) != 1 || leftLoaded["g_left_2"] != 200 {
		t.Fatalf("expected only g_left_2, got: %+v", leftLoaded)
	}
}

func TestZeroizeAndRemoveFile(t *testing.T) {
	tempDir := t.TempDir()
	target := filepath.Join(tempDir, "secret_groups_alice.json")
	tmpFile := target + ".tmp"

	if err := os.WriteFile(target, []byte(`[{"id":"g1","master_secret_hex":"deadbeef"}]`), 0600); err != nil {
		t.Fatalf("write target failed: %v", err)
	}
	if err := os.WriteFile(tmpFile, []byte(`[{"id":"g1","master_secret_hex":"deadbeef"}]`), 0600); err != nil {
		t.Fatalf("write tmpFile failed: %v", err)
	}

	ZeroizeAndRemoveFile(target)

	if _, err := os.Stat(target); !os.IsNotExist(err) {
		t.Fatalf("expected target file to be removed, stat err: %v", err)
	}
	if _, err := os.Stat(tmpFile); !os.IsNotExist(err) {
		t.Fatalf("expected .tmp file to be removed, stat err: %v", err)
	}
	// Should not panic or error on missing file
	ZeroizeAndRemoveFile(filepath.Join(tempDir, "nonexistent.json"))
}

func TestPurgeLegacyPlaintextSecretsRootAndNetworks(t *testing.T) {
	tempDir := t.TempDir()
	oldBase := GetBaseDataDir()
	SetBaseDataDir(tempDir)
	defer SetBaseDataDir(oldBase)

	oldGlobalKey := GetGlobalDatabaseKey()
	defer SetGlobalDatabaseKey(oldGlobalKey)
	keyHex := "4444444444444444444444444444444444444444444444444444444444444444"
	SetGlobalDatabaseKey(keyHex)
	keyBytes, _ := hex.DecodeString(keyHex)

	// 1. Root-level profile (pre-networks layout)
	rootDB, err := OpenSQLiteDBWithKey(filepath.Join(tempDir, "nostr_rootuser.db"), keyBytes)
	if err != nil {
		t.Fatalf("OpenSQLiteDBWithKey rootDB failed: %v", err)
	}
	_ = rootDB.Close()

	rootSG := filepath.Join(tempDir, "secret_groups_rootuser.json")
	rootSGTmp := rootSG + ".tmp"
	rootLeft := filepath.Join(tempDir, "left_secret_groups_rootuser.json")
	_ = os.WriteFile(rootSG, []byte(`[{"id":"grp_root","title":"Root","master_secret_hex":"112233"}]`), 0600)
	_ = os.WriteFile(rootSGTmp, []byte(`[{"id":"grp_root","title":"Root","master_secret_hex":"112233"}]`), 0600)
	_ = os.WriteFile(rootLeft, []byte(`{"grp_left_root":12345}`), 0600)

	// 2. Network-level profile
	netDir := filepath.Join(tempDir, "networks", "custom_net")
	_ = os.MkdirAll(netDir, 0700)
	netDB, err := OpenSQLiteDBWithKey(filepath.Join(netDir, "nostr_netuser.db"), keyBytes)
	if err != nil {
		t.Fatalf("OpenSQLiteDBWithKey netDB failed: %v", err)
	}
	_ = netDB.Close()

	netSG := filepath.Join(netDir, "secret_groups_netuser.json")
	_ = os.WriteFile(netSG, []byte(`[{"id":"grp_net","title":"Net","master_secret_hex":"445566"}]`), 0600)

	// Run sweep
	PurgeLegacyPlaintextSecrets(tempDir)

	for _, p := range []string{rootSG, rootSGTmp, rootLeft, netSG} {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Errorf("expected legacy file %s to be removed after purge", p)
		}
	}

	rootDB2, err := OpenSQLiteDBWithKey(filepath.Join(tempDir, "nostr_rootuser.db"), keyBytes)
	if err != nil {
		t.Fatalf("reopen rootDB failed: %v", err)
	}
	defer rootDB2.Close()
	rGroups, _ := rootDB2.LoadSecretGroupsJSON("rootuser")
	if _, ok := rGroups["grp_root"]; !ok {
		t.Errorf("expected grp_root in encrypted DB, got: %+v", rGroups)
	}
	rLeft, _ := rootDB2.LoadLeftSecretGroups("rootuser")
	if rLeft["grp_left_root"] != 12345 {
		t.Errorf("expected grp_left_root in encrypted DB, got: %+v", rLeft)
	}

	netDB2, err := OpenSQLiteDBWithKey(filepath.Join(netDir, "nostr_netuser.db"), keyBytes)
	if err != nil {
		t.Fatalf("reopen netDB failed: %v", err)
	}
	defer netDB2.Close()
	nGroups, _ := netDB2.LoadSecretGroupsJSON("netuser")
	if _, ok := nGroups["grp_net"]; !ok {
		t.Errorf("expected grp_net in encrypted DB, got: %+v", nGroups)
	}
}

func TestUnlockTimeSecretGroupsMigration(t *testing.T) {
	tempDir := t.TempDir()
	oldBase := GetBaseDataDir()
	SetBaseDataDir(tempDir)
	defer SetBaseDataDir(oldBase)

	oldGlobalKey := GetGlobalDatabaseKey()
	defer SetGlobalDatabaseKey(oldGlobalKey)
	oldDisableDisk := DisableDBKeyDiskPersistence
	DisableDBKeyDiskPersistence = true
	defer func() { DisableDBKeyDiskPersistence = oldDisableDisk }()

	passKey := make([]byte, 32)
	for i := range passKey {
		passKey[i] = byte(0xA0 + i)
	}
	dbPath := filepath.Join(tempDir, "nostr_locked.db")

	// Create passphrase-locked DB and close it (no db.key on disk)
	sdb, err := OpenSQLiteDBWithKey(dbPath, passKey)
	if err != nil {
		t.Fatalf("OpenSQLiteDBWithKey failed: %v", err)
	}
	_ = sdb.Close()

	// Write legacy secret_groups_locked.json while DB is locked
	sgPath := filepath.Join(tempDir, "secret_groups_locked.json")
	_ = os.WriteFile(sgPath, []byte(`[{"id":"grp_locked","title":"Locked","master_secret_hex":"abcdef"}]`), 0600)

	// Startup sweep without passphrase in memory must preserve legacy file
	SetGlobalDatabaseKey("")
	PurgeLegacyPlaintextSecrets(tempDir)
	if _, err := os.Stat(sgPath); os.IsNotExist(err) {
		t.Fatalf("expected %s to be preserved while DB is locked", sgPath)
	}

	// Unlock with passphrase -> migration must run automatically
	unlockedDB, err := OpenSQLiteDBWithKey(dbPath, passKey)
	if err != nil {
		t.Fatalf("unlock OpenSQLiteDBWithKey failed: %v", err)
	}
	defer unlockedDB.Close()

	if _, err := os.Stat(sgPath); !os.IsNotExist(err) {
		t.Fatalf("expected %s to be zeroized and removed upon unlock", sgPath)
	}
	groups, err := unlockedDB.LoadSecretGroupsJSON("locked")
	if err != nil {
		t.Fatalf("LoadSecretGroupsJSON failed: %v", err)
	}
	if _, ok := groups["grp_locked"]; !ok {
		t.Fatalf("expected grp_locked in unlocked DB, got: %+v", groups)
	}
}

