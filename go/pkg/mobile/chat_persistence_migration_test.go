package mobile

import (
	"database/sql"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"nostr_bbs/pkg/crypto"
	"nostr_bbs/pkg/storage"

	_ "nostr_bbs/pkg/storage/sqlite3mc"
)

// TestChatPersistenceAndMigrationAcrossRestarts verifies:
// 1. E2E messages with empty profile_name or default are self-healed and loaded on engine restart.
// 2. Outgoing messages addressed to peer nickname are matched with the peer.
// 3. Messages from previous .emergency_bak_* are auto-recovered on startup.
// 4. GetChatDialogsJSON returns all conversations from SQLite directly before any network activity.
func TestChatPersistenceAndMigrationAcrossRestarts(t *testing.T) {
	tempDir, err := os.MkdirTemp("", "test_chat_persist_*")
	if err != nil {
		t.Fatalf("Failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tempDir)

	dbKeyHex := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	SetDatabaseKey(dbKeyHex)
	SetBaseDataDir(tempDir)
	AddSearchBase(tempDir)

	engine := GetEngine()
	engine.SetBaseDataDir(tempDir)
	engine.SetDatabaseKey(dbKeyHex)

	listener := &mockListener{}
	if err := engine.Init(tempDir, filepath.Join(tempDir, "cache"), listener); err != nil {
		t.Fatalf("Engine.Init failed: %v", err)
	}

	netName := "Public Nostr BBS"
	netKey := "nostr_bbs_network_v1"
	userNick := fmt.Sprintf("usr_%d", time.Now().UnixNano()%1000000)

	// 1. Create alice account
	if _, err := engine.CreateAccount(userNick, netName, netKey); err != nil {
		t.Fatalf("CreateAccount failed: %v", err)
	}

	alicePK := engine.GetMyPubKey()
	if alicePK == "" {
		t.Fatalf("Alice pubkey is empty")
	}

	bobPriv := make([]byte, 32)
	bobPriv[30] = 0x42
	bobPriv[31] = 0x01
	bobPKBytes, err := crypto.PubKeyGen(bobPriv)
	if err != nil {
		t.Fatalf("PubKeyGen failed: %v", err)
	}
	bobPK := hex.EncodeToString(bobPKBytes)
	bobNick := "bob"

	// 2. Add bob contact
	if err := engine.AddContact(bobNick, bobPK); err != nil {
		t.Fatalf("AddContact failed: %v", err)
	}

	// 3. Send outgoing message to Bob
	if err := engine.SendChatMessage("e2e", bobNick, "Hi Bob!", ""); err != nil {
		t.Fatalf("SendChatMessage failed: %v", err)
	}

	// 4. Verify message exists in GetChatHistoryJSON
	histJSON := engine.GetChatHistoryJSON("e2e", bobPK)
	if !strings.Contains(histJSON, "Hi Bob!") {
		t.Fatalf("GetChatHistoryJSON missing outgoing message: %s", histJSON)
	}

	// 5. Verify dialogs list contains Bob with last message
	dialogsJSON := engine.GetChatDialogsJSON()
	if !strings.Contains(dialogsJSON, "Hi Bob!") {
		t.Fatalf("GetChatDialogsJSON missing Bob's last message: %s", dialogsJSON)
	}

	// Close engine first so we can safely simulate external database modifications
	engine.Close()
	engine.client = nil

	// 6. Simulate legacy row inconsistency:
	// Insert an incoming message from Bob into SQLite with profile_name = '' and is_e2e = 1
	profDBPath := filepath.Join(tempDir, "networks", netKey, fmt.Sprintf("nostr_%s.db", strings.ToLower(userNick)))
	if _, err := os.Stat(profDBPath); err != nil {
		// Might be in root
		profDBPath = filepath.Join(tempDir, fmt.Sprintf("nostr_%s.db", strings.ToLower(userNick)))
	}

	sdb, err := storage.OpenSQLiteDB(profDBPath)
	if err != nil {
		t.Fatalf("Failed to open profile DB: %v", err)
	}
	legacyMsgID := fmt.Sprintf("legacy_msg_%d", time.Now().UnixNano())
	legacyMsgBody := "Reply from Bob in legacy version"
	_, err = sdb.RawDB().Exec(`
		INSERT INTO messages (
			profile_name, id, area, from_nick, from_pk, to_nick, subject, body,
			ts, is_e2e, peer_pk, peer_nick, image_path, attachment_name, raw_event_json, delivery_status
		) VALUES ('', ?, 'NETMAIL', 'bob', ?, 'alice', '', ?, ?, 1, ?, 'bob', '', '', '', 'sent')
	`, legacyMsgID, bobPK, legacyMsgBody, time.Now().Unix()-10, bobPK)
	_ = sdb.Close()
	if err != nil {
		t.Fatalf("Failed to insert legacy message: %v", err)
	}

	// Also simulate an emergency backup file with an older message
	bakPath := fmt.Sprintf("%s.emergency_bak_%d", profDBPath, time.Now().Unix()-50)
	bakDB, err := sql.Open("sqlite", bakPath)
	if err != nil {
		t.Fatalf("Failed to create emergency bak DB: %v", err)
	}
	_, err = bakDB.Exec(`
		CREATE TABLE messages (
			profile_name TEXT, id TEXT PRIMARY KEY, area TEXT, from_nick TEXT, from_pk TEXT,
			to_nick TEXT, subject TEXT, body TEXT, ts INTEGER, is_e2e INTEGER,
			peer_pk TEXT, peer_nick TEXT, image_path TEXT, attachment_name TEXT,
			raw_event_json TEXT, delivery_status TEXT
		);
	`)
	if err != nil {
		t.Fatalf("Failed to create messages table in bak DB: %v", err)
	}
	bakMsgID := fmt.Sprintf("bak_msg_%d", time.Now().UnixNano())
	bakMsgBody := "Recovered message from emergency backup"
	_, err = bakDB.Exec(`
		INSERT INTO messages (
			profile_name, id, area, from_nick, from_pk, to_nick, subject, body,
			ts, is_e2e, peer_pk, peer_nick, image_path, attachment_name, raw_event_json, delivery_status
		) VALUES (?, ?, 'NETMAIL', 'bob', ?, 'alice', '', ?, ?, 1, ?, 'bob', '', '', '', 'sent')
	`, userNick, bakMsgID, bobPK, bakMsgBody, time.Now().Unix()-100, bobPK)
	if err != nil {
		t.Fatalf("Failed to insert into bak DB: %v", err)
	}
	bakDB.Close()

	// 7. Restart the engine (simulating mobile app restart)
	engine.Close()
	storage.CloseAllDatabases()
	ResetGlobalEngine()

	engine2 := GetEngine()
	engine2.SetBaseDataDir(tempDir)
	engine2.SetDatabaseKey(dbKeyHex)
	listener2 := &mockListener{}
	if err := engine2.Init(tempDir, filepath.Join(tempDir, "cache"), listener2); err != nil {
		t.Fatalf("Engine2.Init failed: %v", err)
	}
	if err := engine2.SelectAccount(userNick, netName, netKey); err != nil {
		t.Fatalf("Engine2.SelectAccount failed: %v", err)
	}

	_, bakStat := os.Stat(bakPath)
	_, recStat := os.Stat(bakPath + ".recovered")
	t.Logf("profDBPath: %s, bakPath: %s (exists=%v, recExists=%v)", profDBPath, bakPath, bakStat == nil, recStat == nil)
	if engine2.client != nil && engine2.client.Storage != nil {
		t.Logf("engine2 DBPath: %s", engine2.client.Storage.DBPath)
	}

	// 8. Verify that on fresh start, GetChatDialogsJSON immediately returns Bob with latest message
	dialogsAfterRestart := engine2.GetChatDialogsJSON()
	if !strings.Contains(dialogsAfterRestart, "bob") && !strings.Contains(dialogsAfterRestart, bobPK[:8]) {
		t.Fatalf("GetChatDialogsJSON after restart does not list Bob: %s", dialogsAfterRestart)
	}

	// 9. Verify that GetChatHistoryJSON contains all 3 messages:
	// - Outgoing: "Hi Bob!"
	// - Legacy healed: "Reply from Bob in legacy version"
	// - Restored from emergency bak: "Recovered message from emergency backup"
	historyAfterRestart := engine2.GetChatHistoryJSON("e2e", bobPK)
	if !strings.Contains(historyAfterRestart, "Hi Bob!") {
		t.Fatalf("Missing outgoing message after restart: %s", historyAfterRestart)
	}
	if !strings.Contains(historyAfterRestart, legacyMsgBody) {
		t.Fatalf("Missing legacy healed message after restart: %s", historyAfterRestart)
	}
	if !strings.Contains(historyAfterRestart, bakMsgBody) {
		t.Fatalf("Missing restored emergency backup message after restart: %s", historyAfterRestart)
	}

	// 10. Verify by nickname as well
	historyByNick := engine2.GetChatHistoryJSON("e2e", bobNick)
	if !strings.Contains(historyByNick, "Hi Bob!") || !strings.Contains(historyByNick, legacyMsgBody) {
		t.Fatalf("GetChatHistoryJSON by nick missing messages: %s", historyByNick)
	}

	engine2.Close()
	t.Logf("✅ Successfully validated chat persistence, legacy migration, emergency bak recovery, and dialog listing across restarts!")
}
