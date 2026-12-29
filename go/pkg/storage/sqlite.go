package storage

import (
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"nostr_bbs/pkg/clock"
	"nostr_bbs/pkg/crypto"
	"nostr_bbs/pkg/models"
	"nostr_bbs/pkg/p2pfile"
	_ "nostr_bbs/pkg/storage/sqlite3mc"
)

type SQLiteDB struct {
	db       *sql.DB
	path     string
	crypto   *DBCrypto
	refCount int
	mu       sync.RWMutex
}

var (
	dbInstancesMu sync.Mutex
	dbInstances   = make(map[string]*SQLiteDB)
)

// OpenSQLiteDB opens or creates the SQLite database for the specified network storage directory.
func OpenSQLiteDB(dbPath string) (*SQLiteDB, error) {
	return OpenSQLiteDBWithKey(dbPath, nil)
}

// IsDBOpen checks if the database at dbPath is currently opened and active in dbInstances.
func IsDBOpen(dbPath string) bool {
	dbInstancesMu.Lock()
	defer dbInstancesMu.Unlock()
	absPath, err := filepath.Abs(dbPath)
	if err == nil {
		dbPath = absPath
	}
	sdb, ok := dbInstances[dbPath]
	return ok && sdb != nil && sdb.db != nil
}

// CloseAllDatabases closes and removes all cached SQLiteDB instances.
// Useful during application shutdown or test teardown to flush and release all locks.
func CloseAllDatabases() {
	dbInstancesMu.Lock()
	defer dbInstancesMu.Unlock()
	for p, sdb := range dbInstances {
		if sdb != nil {
			sdb.mu.Lock()
			if sdb.db != nil {
				_ = sdb.db.Close()
				sdb.db = nil
			}
			sdb.refCount = 0
			sdb.mu.Unlock()
		}
		delete(dbInstances, p)
	}
}

// OpenSQLiteDBWithKey opens or creates the SQLite database with an explicit raw encryption key.
func OpenSQLiteDBWithKey(dbPath string, rawKey []byte) (*SQLiteDB, error) {
	sdb, absPath, err := openSQLiteDBWithKeyLocked(dbPath, rawKey)
	if err != nil || sdb == nil {
		return sdb, err
	}
	MigrateLegacySecretGroupsForDB(sdb, absPath)
	return sdb, nil
}

func openSQLiteDBWithKeyLocked(dbPath string, rawKey []byte) (*SQLiteDB, string, error) {
	dbInstancesMu.Lock()
	defer dbInstancesMu.Unlock()

	absPath, err := filepath.Abs(dbPath)
	if err == nil {
		dbPath = absPath
	}

	if sdb, ok := dbInstances[dbPath]; ok && sdb != nil {
		if sdb.db != nil {
			sdb.mu.Lock()
			sdb.refCount++
			sdb.mu.Unlock()
			return sdb, dbPath, nil
		}
		delete(dbInstances, dbPath)
	}

	dir := filepath.Dir(dbPath)
	_ = os.MkdirAll(dir, 0755)

	format, _, fmtErr := detectDBFormat(dbPath)
	if fmtErr != nil {
		return nil, dbPath, fmt.Errorf("failed to inspect database %s: %w", filepath.Base(dbPath), fmtErr)
	}
	if format == dbFormatLegacyPlaintext {
		migratedKey, migErr := migrateLegacyDBToSQLite3MC(dbPath, rawKey)
		if migErr != nil {
			return nil, dbPath, fmt.Errorf("database migration error for '%s': %w", filepath.Base(dbPath), migErr)
		}
		if len(migratedKey) > 0 {
			rawKey = migratedKey
		}
	}

	db, resolvedKey, err := openSQLiteConn(dbPath, rawKey, "_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_pragma=foreign_keys(1)", false)
	if err != nil {
		if AutoRecoverOnKeyMismatch {
			_ = os.Remove(dbPath)
			_ = os.Remove(dbPath + "-shm")
			_ = os.Remove(dbPath + "-wal")
			db, resolvedKey, err = openSQLiteConn(dbPath, rawKey, "_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_pragma=foreign_keys(1)", false)
			if err == nil {
				RecordDatabaseResetNotice(fmt.Sprintf("⚠️ Corrupted database file '%s' was recreated.", filepath.Base(dbPath)))
			}
		}
		if err != nil {
			return nil, dbPath, fmt.Errorf("failed to open sqlite database at %s: %w", dbPath, err)
		}
	}

	db.SetMaxOpenConns(10)
	db.SetMaxIdleConns(5)

	sdb := &SQLiteDB{
		db:       db,
		path:     dbPath,
		refCount: 1,
	}

	if err := sdb.initSchema(); err != nil {
		_ = db.Close()
		if AutoRecoverOnKeyMismatch {
			_ = os.Remove(dbPath)
			_ = os.Remove(dbPath + "-shm")
			_ = os.Remove(dbPath + "-wal")
			cleanDB, cleanKey, err2 := openSQLiteConn(dbPath, rawKey, "_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_pragma=foreign_keys(1)", false)
			if err2 != nil {
				return nil, dbPath, fmt.Errorf("failed to re-open clean sqlite database: %w", err2)
			}
			cleanDB.SetMaxOpenConns(10)
			cleanDB.SetMaxIdleConns(5)
			sdb.db = cleanDB
			if err3 := sdb.initSchema(); err3 != nil {
				_ = cleanDB.Close()
				return nil, dbPath, fmt.Errorf("failed to initialize clean sqlite schema: %w", err3)
			}
			db = cleanDB
			resolvedKey = cleanKey
			RecordDatabaseResetNotice(fmt.Sprintf("⚠️ Corrupted database file '%s' was recreated.", filepath.Base(dbPath)))
		} else {
			return nil, dbPath, fmt.Errorf("failed to initialize sqlite schema for '%s': %w", filepath.Base(dbPath), err)
		}
	}

	dbc, err := EnsureDatabaseEncryptedWithDBPath(db, dbPath, resolvedKey)
	if err != nil {
		_ = db.Close()
		return nil, dbPath, fmt.Errorf("database access error for '%s': %w", filepath.Base(dbPath), err)
	}
	sdb.crypto = dbc
	sdb.purgeUndecryptableMessages()
	CleanupLegacyBackup(dbPath)

	dbInstances[dbPath] = sdb
	return sdb, dbPath, nil
}

// purgeUndecryptableMessages removes any message rows whose ciphertext was copied from a foreign
// database with a different key/salt and cannot be decrypted by this database's verified key.
func (s *SQLiteDB) purgeUndecryptableMessages() {
	if s == nil || s.db == nil || s.crypto == nil || len(s.crypto.DerivedKey) == 0 {
		return
	}
	rows, err := s.db.Query(`SELECT profile_name, id, body FROM messages WHERE body LIKE ?`, CryptoPrefix+"%")
	if err != nil {
		return
	}
	type badKey struct {
		prof string
		id   string
	}
	var toDelete []badKey
	for rows.Next() {
		var prof, id, body string
		if rows.Scan(&prof, &id, &body) == nil {
			dec := s.decrypt(body)
			if strings.HasPrefix(dec, CryptoPrefix) {
				toDelete = append(toDelete, badKey{prof: prof, id: id})
			}
		}
	}
	rows.Close()

	for _, bk := range toDelete {
		_, _ = s.db.Exec(`DELETE FROM messages WHERE profile_name = ? AND id = ?`, bk.prof, bk.id)
	}

	// Also clean up any accidental self-nick entries in peers from stale cross-keypair netmail sync
	_, _ = s.db.Exec(`
		DELETE FROM peers
		WHERE LOWER(source) = 'netmail'
		  AND EXISTS (
			SELECT 1 FROM profile_config
			WHERE LOWER(profile_config.nickname) = LOWER(peers.nick)
			  AND LOWER(profile_config.pub_hex) != LOWER(peers.pubkey)
		  );
	`)
}

func (s *SQLiteDB) encrypt(val string) string {
	if s == nil || val == "" || strings.HasPrefix(val, CryptoPrefix) {
		return val
	}
	if s.crypto != nil && len(s.crypto.DerivedKey) > 0 {
		enc, err := EncryptField(s.crypto.DerivedKey, val)
		if err == nil {
			return enc
		}
	}
	return val
}

func (s *SQLiteDB) decrypt(val string) string {
	if s == nil || val == "" || !strings.HasPrefix(val, CryptoPrefix) {
		return val
	}
	if s.crypto != nil && len(s.crypto.DerivedKey) > 0 {
		dec, err := DecryptField(s.crypto.DerivedKey, val)
		if err == nil {
			return dec
		}
	}
	// Fallback decryption using candidate keys if s.crypto wasn't initialized or failed
	if s.db != nil {
		var saltHex, verifierHex string
		_ = s.db.QueryRow(`SELECT value FROM __db_crypto_meta__ WHERE key = 'salt'`).Scan(&saltHex)
		_ = s.db.QueryRow(`SELECT value FROM __db_crypto_meta__ WHERE key = 'verifier'`).Scan(&verifierHex)
		if saltHex != "" {
			if salt, err := hex.DecodeString(saltHex); err == nil && len(salt) == SaltLen {
				if gHex := GetGlobalDatabaseKey(); gHex != "" {
					if rKey, err := hex.DecodeString(gHex); err == nil && len(rKey) >= 16 {
						dKey := DeriveDBKey(rKey, salt)
						if dec, err := DecryptField(dKey, val); err == nil {
							s.crypto = &DBCrypto{DerivedKey: dKey, Salt: salt}
							return dec
						}
					}
				}
				candKey := findCandidateKeyForVerifier(filepath.Dir(s.path), salt, verifierHex)
				if len(candKey) > 0 {
					dKey := DeriveDBKey(candKey, salt)
					if dec, err := DecryptField(dKey, val); err == nil {
						s.crypto = &DBCrypto{DerivedKey: dKey, Salt: salt}
						return dec
					}
				}
			}
		}
	}
	return val
}

func (s *SQLiteDB) Close() error {
	if s == nil {
		return nil
	}

	dbInstancesMu.Lock()
	defer dbInstancesMu.Unlock()

	s.mu.Lock()
	defer s.mu.Unlock()

	s.refCount--
	if s.refCount > 0 {
		return nil
	}

	delete(dbInstances, s.path)

	if s.db != nil {
		err := s.db.Close()
		s.db = nil
		return err
	}
	return nil
}

func (s *SQLiteDB) initSchema() error {
	schema := `
	CREATE TABLE IF NOT EXISTS profile_config (
		profile_name TEXT NOT NULL PRIMARY KEY,
		nickname TEXT NOT NULL,
		pub_hex TEXT NOT NULL,
		priv_hex TEXT NOT NULL,
		npub TEXT,
		network_key TEXT NOT NULL,
		active_area TEXT NOT NULL DEFAULT 'RU.NOSTR.BBS',
		relays_json TEXT NOT NULL,
		saved_networks_json TEXT,
		gift_wrap_mode INTEGER NOT NULL DEFAULT 1,
		burn_on_read_mode INTEGER NOT NULL DEFAULT 0,
		privacy_stealth INTEGER NOT NULL DEFAULT 0,
		created_at INTEGER NOT NULL,
		updated_at INTEGER NOT NULL
	);

	CREATE TABLE IF NOT EXISTS profile_security (
		profile_name TEXT NOT NULL PRIMARY KEY,
		privacy_mode TEXT NOT NULL DEFAULT 'normal',
		privacy_mode_configured INTEGER NOT NULL DEFAULT 0,
		content_security_json TEXT NOT NULL DEFAULT '{}',
		cover_traffic_enabled INTEGER NOT NULL DEFAULT 1,
		lock_mode TEXT NOT NULL DEFAULT 'none',
		auto_lock_timeout_sec INTEGER NOT NULL DEFAULT -1,
		security_configured INTEGER NOT NULL DEFAULT 0,
		updated_at INTEGER NOT NULL DEFAULT 0
	);

	CREATE TABLE IF NOT EXISTS messages (
		profile_name TEXT NOT NULL,
		id TEXT NOT NULL,
		area TEXT NOT NULL,
		from_nick TEXT NOT NULL,
		from_pk TEXT NOT NULL,
		to_nick TEXT,
		subject TEXT,
		body TEXT NOT NULL,
		ts INTEGER NOT NULL,
		sort_ts INTEGER NOT NULL DEFAULT 0,
		is_e2e INTEGER NOT NULL DEFAULT 0,
		peer_pk TEXT,
		peer_nick TEXT,
		image_path TEXT,
		attachment_name TEXT,
		raw_event_json TEXT,
		delivery_status TEXT NOT NULL DEFAULT 'sent',
		PRIMARY KEY (profile_name, id)
	);
	CREATE INDEX IF NOT EXISTS idx_messages_prof_area_ts ON messages(profile_name, area, ts DESC);
	CREATE INDEX IF NOT EXISTS idx_messages_prof_peer_ts ON messages(profile_name, peer_pk, ts DESC);
	CREATE INDEX IF NOT EXISTS idx_messages_ts ON messages(ts DESC);
	CREATE TABLE IF NOT EXISTS clock_state (
		id INTEGER PRIMARY KEY CHECK (id = 1),
		last_offset_sec INTEGER NOT NULL DEFAULT 0,
		last_known_utc INTEGER NOT NULL DEFAULT 0,
		updated_at INTEGER NOT NULL DEFAULT 0
	);

	CREATE TABLE IF NOT EXISTS peers (
		profile_name TEXT NOT NULL,
		pubkey TEXT NOT NULL,
		nick TEXT NOT NULL,
		petname TEXT,
		source TEXT NOT NULL DEFAULT '',
		added_at INTEGER NOT NULL,
		last_seen_at INTEGER NOT NULL DEFAULT 0,
		status TEXT NOT NULL DEFAULT 'OFFLINE',
		about TEXT,
		PRIMARY KEY (profile_name, pubkey)
	);

	CREATE TABLE IF NOT EXISTS read_events (
		profile_name TEXT NOT NULL,
		event_id TEXT NOT NULL,
		read_at INTEGER NOT NULL,
		PRIMARY KEY (profile_name, event_id)
	);

	CREATE TABLE IF NOT EXISTS deleted_events (
		profile_name TEXT NOT NULL,
		event_id TEXT NOT NULL,
		deleted_at INTEGER NOT NULL,
		reason TEXT,
		PRIMARY KEY (profile_name, event_id)
	);

	CREATE TABLE IF NOT EXISTS kill_list (
		profile_name TEXT NOT NULL,
		pubkey TEXT NOT NULL,
		nick TEXT NOT NULL,
		reason TEXT,
		blocked_at INTEGER NOT NULL,
		is_moderator_ban INTEGER NOT NULL DEFAULT 0,
		area TEXT NOT NULL DEFAULT '',
		PRIMARY KEY (profile_name, pubkey, area)
	);

	CREATE TABLE IF NOT EXISTS file_transfers (
		profile_name TEXT NOT NULL,
		session_id TEXT NOT NULL,
		file_name TEXT NOT NULL,
		file_size INTEGER NOT NULL,
		file_path TEXT NOT NULL,
		direction TEXT NOT NULL,
		status TEXT NOT NULL,
		peer_pk TEXT NOT NULL,
		peer_nick TEXT NOT NULL,
		sha256 TEXT NOT NULL,
		key_hex TEXT NOT NULL,
		created_at INTEGER NOT NULL,
		completed_at INTEGER,
		error_msg TEXT,
		PRIMARY KEY (profile_name, session_id)
	);

	CREATE TABLE IF NOT EXISTS sync_state (
		profile_name TEXT NOT NULL,
		feed_key TEXT NOT NULL,
		last_synced_ts INTEGER NOT NULL,
		updated_at INTEGER NOT NULL,
		PRIMARY KEY (profile_name, feed_key)
	);

	CREATE TABLE IF NOT EXISTS areas (
		network_key TEXT NOT NULL,
		name TEXT NOT NULL,
		description TEXT,
		moderator_pk TEXT,
		pinned_msg_id TEXT DEFAULT '',
		is_subscribed INTEGER NOT NULL DEFAULT 1,
		created_at INTEGER NOT NULL,
		PRIMARY KEY (network_key, name)
	);

	CREATE TABLE IF NOT EXISTS area_retention (
		profile_name TEXT NOT NULL,
		area TEXT NOT NULL,
		purged_before_ts INTEGER NOT NULL,
		updated_at INTEGER NOT NULL,
		PRIMARY KEY (profile_name, area)
	);
	CREATE INDEX IF NOT EXISTS idx_area_retention_prof ON area_retention(profile_name, area);

	CREATE TABLE IF NOT EXISTS ratchet_sessions (
		profile_name TEXT NOT NULL,
		peer_pk TEXT NOT NULL,
		state_json TEXT NOT NULL,
		updated_at INTEGER NOT NULL,
		PRIMARY KEY (profile_name, peer_pk)
	);
	CREATE INDEX IF NOT EXISTS idx_ratchet_sessions_prof ON ratchet_sessions(profile_name, peer_pk);

	CREATE TABLE IF NOT EXISTS ratchet_spks (
		profile_name TEXT NOT NULL,
		spk_id TEXT NOT NULL,
		state_json TEXT NOT NULL,
		created_at INTEGER NOT NULL,
		expires_at INTEGER NOT NULL,
		PRIMARY KEY (profile_name, spk_id)
	);
	CREATE INDEX IF NOT EXISTS idx_ratchet_spks_prof ON ratchet_spks(profile_name, created_at DESC);

	CREATE TABLE IF NOT EXISTS seen_events (
		profile_name TEXT NOT NULL,
		event_id TEXT NOT NULL,
		seen_at INTEGER NOT NULL,
		PRIMARY KEY (profile_name, event_id)
	);
	CREATE INDEX IF NOT EXISTS idx_seen_events_prof_time ON seen_events(profile_name, seen_at);

	CREATE TABLE IF NOT EXISTS network_directory (
		profile_name TEXT NOT NULL,
		network_key TEXT NOT NULL,
		pubkey TEXT NOT NULL,
		nick TEXT NOT NULL,
		npub TEXT NOT NULL,
		about TEXT NOT NULL DEFAULT '',
		updated_at INTEGER NOT NULL,
		is_self INTEGER NOT NULL DEFAULT 0,
		source TEXT NOT NULL DEFAULT 'network',
		PRIMARY KEY (profile_name, network_key, pubkey)
	);
	CREATE INDEX IF NOT EXISTS idx_net_dir_prof_net ON network_directory(profile_name, network_key);

	CREATE TABLE IF NOT EXISTS secret_groups (
		profile_name TEXT NOT NULL,
		group_id TEXT NOT NULL,
		group_json TEXT NOT NULL,
		updated_at INTEGER NOT NULL,
		PRIMARY KEY (profile_name, group_id)
	);
	CREATE INDEX IF NOT EXISTS idx_secret_groups_prof ON secret_groups(profile_name);

	CREATE TABLE IF NOT EXISTS left_secret_groups (
		profile_name TEXT NOT NULL,
		group_id TEXT NOT NULL,
		left_at INTEGER NOT NULL,
		PRIMARY KEY (profile_name, group_id)
	);
	CREATE INDEX IF NOT EXISTS idx_left_secret_groups_prof ON left_secret_groups(profile_name);

	CREATE TABLE IF NOT EXISTS burned_media (
		profile_name TEXT NOT NULL,
		burn_id TEXT NOT NULL,
		burned_at INTEGER NOT NULL,
		PRIMARY KEY (profile_name, burn_id)
	);
	CREATE INDEX IF NOT EXISTS idx_burned_media_prof ON burned_media(profile_name);
	`
	_, err := s.db.Exec(schema)
	if err != nil {
		return err
	}

	// Migration: ensure areas table has pinned_msg_id column
	_, _ = s.db.Exec("ALTER TABLE areas ADD COLUMN pinned_msg_id TEXT DEFAULT '';")

	// Migration: ensure delivery_status column exists in messages table
	_, _ = s.db.Exec("ALTER TABLE messages ADD COLUMN delivery_status TEXT NOT NULL DEFAULT 'sent';")
	_, _ = s.db.Exec("CREATE INDEX IF NOT EXISTS idx_messages_status ON messages(profile_name, delivery_status);")

	// Migration: ensure profile_config has all modern columns
	_, _ = s.db.Exec("ALTER TABLE profile_config ADD COLUMN npub TEXT;")
	_, _ = s.db.Exec("ALTER TABLE profile_config ADD COLUMN saved_networks_json TEXT;")
	_, _ = s.db.Exec("ALTER TABLE profile_config ADD COLUMN gift_wrap_mode INTEGER NOT NULL DEFAULT 1;")
	_, _ = s.db.Exec("ALTER TABLE profile_config ADD COLUMN burn_on_read_mode INTEGER NOT NULL DEFAULT 0;")
	_, _ = s.db.Exec("ALTER TABLE profile_config ADD COLUMN privacy_stealth INTEGER NOT NULL DEFAULT 0;")

	// Migration: ensure messages table has all modern columns
	_, _ = s.db.Exec("ALTER TABLE messages ADD COLUMN image_path TEXT;")
	_, _ = s.db.Exec("ALTER TABLE messages ADD COLUMN attachment_name TEXT;")
	_, _ = s.db.Exec("ALTER TABLE messages ADD COLUMN raw_event_json TEXT;")
	_, _ = s.db.Exec("ALTER TABLE messages ADD COLUMN is_e2e INTEGER NOT NULL DEFAULT 0;")
	_, _ = s.db.Exec("ALTER TABLE messages ADD COLUMN peer_pk TEXT;")
	_, _ = s.db.Exec("ALTER TABLE messages ADD COLUMN peer_nick TEXT;")

	// Migration: ensure file_transfers columns and indexes exist
	_, _ = s.db.Exec("ALTER TABLE file_transfers ADD COLUMN bytes_done INTEGER NOT NULL DEFAULT 0;")
	_, _ = s.db.Exec("ALTER TABLE file_transfers ADD COLUMN percent INTEGER NOT NULL DEFAULT 0;")
	_, _ = s.db.Exec("ALTER TABLE file_transfers ADD COLUMN saved_path TEXT NOT NULL DEFAULT '';")
	_, _ = s.db.Exec("CREATE INDEX IF NOT EXISTS idx_file_transfers_dir ON file_transfers(profile_name, direction, status);")

	// Migration: sync_state text payload (e.g. cached verified update manifest JSON)
	_, _ = s.db.Exec("ALTER TABLE sync_state ADD COLUMN value_text TEXT;")

	// Migration: hybrid logical clock sort_ts (millisecond precision) for causal-safe message ordering
	_, _ = s.db.Exec("ALTER TABLE messages ADD COLUMN sort_ts INTEGER NOT NULL DEFAULT 0;")
	_, _ = s.db.Exec("UPDATE messages SET sort_ts = ts * 1000 WHERE sort_ts = 0 AND ts > 0;")
	_, _ = s.db.Exec("CREATE INDEX IF NOT EXISTS idx_messages_prof_area_sort_ts ON messages(profile_name, area, sort_ts DESC, id DESC);")
	_, _ = s.db.Exec("CREATE INDEX IF NOT EXISTS idx_messages_prof_peer_sort_ts ON messages(profile_name, peer_pk, sort_ts DESC, id DESC);")
	_, _ = s.db.Exec("CREATE INDEX IF NOT EXISTS idx_messages_sort_ts ON messages(sort_ts DESC, id DESC);")

	// Migration: normalize legacy double-dot area names across messages, areas, and profile_config
	_, _ = s.db.Exec("UPDATE messages SET area = REPLACE(REPLACE(area, '...', '.'), '..', '.') WHERE area LIKE '%..%';")
	_, _ = s.db.Exec("UPDATE profile_config SET active_area = REPLACE(REPLACE(active_area, '...', '.'), '..', '.') WHERE active_area LIKE '%..%';")
	_, _ = s.db.Exec(`
		INSERT OR REPLACE INTO areas (network_key, name, description, moderator_pk, is_subscribed, created_at)
		SELECT network_key, REPLACE(REPLACE(name, '...', '.'), '..', '.'), description, moderator_pk, is_subscribed, created_at
		FROM areas WHERE name LIKE '%..%';
	`)
	_, _ = s.db.Exec("DELETE FROM areas WHERE name LIKE '%..%';")

	// Migration: self-healing repairs for NETMAIL / E2E messages
	_, _ = s.db.Exec("UPDATE messages SET is_e2e = 1 WHERE UPPER(area) = 'NETMAIL' AND is_e2e = 0;")
	_, _ = s.db.Exec("DELETE FROM peers WHERE LOWER(source) IN ('echo', 'profile', 'bbs');")

	// 1. For incoming messages: peer_pk MUST ALWAYS be from_pk.
	// Heal messages where peer_pk was corrupted to profile_config pub_hex, or empty, or echo pubkey.
	_, _ = s.db.Exec(`
		UPDATE messages
		SET peer_pk = from_pk
		WHERE (is_e2e = 1 OR UPPER(area) = 'NETMAIL')
		  AND from_pk != ''
		  AND (SELECT COUNT(1) FROM profile_config) > 0
		  AND NOT EXISTS (SELECT 1 FROM profile_config WHERE LOWER(pub_hex) = LOWER(messages.from_pk))
		  AND (
			peer_pk IS NULL OR peer_pk = '' OR peer_pk = 'b6104d40ac31eaf3e6cc40f71ab8e1889aea80cf4a8b67f58bfc5fff45b9a67e'
			OR EXISTS (SELECT 1 FROM profile_config WHERE LOWER(pub_hex) = LOWER(messages.peer_pk))
		  );
	`)

	// 2. Heal incoming messages corrupted by echo conference pubkey
	_, _ = s.db.Exec(`
		UPDATE messages
		SET peer_pk = from_pk
		WHERE (is_e2e = 1 OR UPPER(area) = 'NETMAIL')
		  AND from_pk != ''
		  AND NOT EXISTS (SELECT 1 FROM profile_config WHERE LOWER(pub_hex) = LOWER(messages.from_pk))
		  AND peer_pk = 'b6104d40ac31eaf3e6cc40f71ab8e1889aea80cf4a8b67f58bfc5fff45b9a67e';
	`)

	// 3. For outgoing messages addressed to a human nickname: resolve peer_pk from peers table.
	// CRITICAL: NEVER run this for incoming messages where to_nick is the user's own nickname!
	_, _ = s.db.Exec(`
		UPDATE messages
		SET peer_pk = (
			SELECT pubkey FROM peers
			WHERE (peers.profile_name = messages.profile_name OR LOWER(peers.profile_name) = LOWER(messages.profile_name) OR peers.profile_name = '')
			  AND (LOWER(peers.nick) = LOWER(messages.to_nick) OR LOWER(peers.nick) LIKE LOWER(messages.to_nick || ' (%'))
			  AND length(pubkey) = 64
			  AND LOWER(pubkey) NOT IN (SELECT LOWER(pub_hex) FROM profile_config)
			ORDER BY last_seen_at DESC
			LIMIT 1
		)
		WHERE (is_e2e = 1 OR UPPER(area) = 'NETMAIL')
		  AND (
			EXISTS (SELECT 1 FROM profile_config WHERE LOWER(pub_hex) = LOWER(messages.from_pk))
			OR LOWER(from_nick) = LOWER(messages.profile_name)
			OR LOWER(from_nick) IN (SELECT LOWER(nickname) FROM profile_config)
		  )
		  AND (peer_pk IS NULL OR peer_pk = '' OR peer_pk = from_pk OR EXISTS (SELECT 1 FROM profile_config WHERE LOWER(pub_hex) = LOWER(messages.peer_pk)))
		  AND to_nick != '' AND UPPER(to_nick) != 'ALL'
		  AND LOWER(to_nick) != LOWER(from_nick)
		  AND LOWER(to_nick) NOT IN (SELECT LOWER(nickname) FROM profile_config)
		  AND LOWER(to_nick) != LOWER(messages.profile_name)
		  AND EXISTS (
			SELECT 1 FROM peers
			WHERE (peers.profile_name = messages.profile_name OR LOWER(peers.profile_name) = LOWER(messages.profile_name) OR peers.profile_name = '')
			  AND (LOWER(peers.nick) = LOWER(messages.to_nick) OR LOWER(peers.nick) LIKE LOWER(messages.to_nick || ' (%'))
			  AND length(pubkey) = 64
			  AND LOWER(pubkey) NOT IN (SELECT LOWER(pub_hex) FROM profile_config)
		  );
	`)

	// 4. For outgoing messages where peer_pk is still missing, resolve from prior incoming messages from that contact
	_, _ = s.db.Exec(`
		UPDATE messages
		SET peer_pk = (
			SELECT from_pk FROM messages m2
			WHERE (m2.is_e2e = 1 OR UPPER(m2.area) = 'NETMAIL')
			  AND (LOWER(m2.from_nick) = LOWER(messages.to_nick) OR LOWER(m2.peer_nick) = LOWER(messages.to_nick))
			  AND length(m2.from_pk) = 64
			  AND NOT EXISTS (SELECT 1 FROM profile_config WHERE LOWER(pub_hex) = LOWER(m2.from_pk))
			ORDER BY m2.sort_ts DESC, m2.id DESC
			LIMIT 1
		)
		WHERE (is_e2e = 1 OR UPPER(area) = 'NETMAIL')
		  AND (
			EXISTS (SELECT 1 FROM profile_config WHERE LOWER(pub_hex) = LOWER(messages.from_pk))
			OR LOWER(from_nick) = LOWER(messages.profile_name)
			OR LOWER(from_nick) IN (SELECT LOWER(nickname) FROM profile_config)
		  )
		  AND (peer_pk IS NULL OR peer_pk = '' OR peer_pk = from_pk OR EXISTS (SELECT 1 FROM profile_config WHERE LOWER(pub_hex) = LOWER(messages.peer_pk)))
		  AND to_nick != '' AND UPPER(to_nick) != 'ALL'
		  AND LOWER(to_nick) NOT IN (SELECT LOWER(nickname) FROM profile_config)
		  AND LOWER(to_nick) != LOWER(messages.profile_name)
		  AND EXISTS (
			SELECT 1 FROM messages m2
			WHERE (m2.is_e2e = 1 OR UPPER(m2.area) = 'NETMAIL')
			  AND (LOWER(m2.from_nick) = LOWER(messages.to_nick) OR LOWER(m2.peer_nick) = LOWER(messages.to_nick))
			  AND length(m2.from_pk) = 64
			  AND NOT EXISTS (SELECT 1 FROM profile_config WHERE LOWER(pub_hex) = LOWER(m2.from_pk))
		  );
	`)

	// 5. Self-healing: heal profile_name in messages and peers if saved with empty or default profile_name
	_, _ = s.db.Exec(`
		UPDATE messages
		SET profile_name = (SELECT profile_name FROM profile_config WHERE profile_name != '' AND profile_name != 'default' LIMIT 1)
		WHERE (profile_name = '' OR profile_name IS NULL OR profile_name = 'default')
		  AND (SELECT COUNT(1) FROM profile_config WHERE profile_name != '' AND profile_name != 'default') > 0;
	`)
	_, _ = s.db.Exec(`
		UPDATE peers
		SET profile_name = (SELECT profile_name FROM profile_config WHERE profile_name != '' AND profile_name != 'default' LIMIT 1)
		WHERE (profile_name = '' OR profile_name IS NULL OR profile_name = 'default')
		  AND (SELECT COUNT(1) FROM profile_config WHERE profile_name != '' AND profile_name != 'default') > 0;
	`)

	// 6. Self-healing: heal peer_pk for outgoing messages where to_nick is a 64-hex pubkey
	_, _ = s.db.Exec(`
		UPDATE messages
		SET peer_pk = LOWER(to_nick)
		WHERE (is_e2e = 1 OR UPPER(area) = 'NETMAIL')
		  AND (peer_pk IS NULL OR peer_pk = '' OR peer_pk = from_pk)
		  AND length(to_nick) = 64;
	`)

	// 7. Self-healing: heal peer_pk for outgoing messages addressed to a nick matching incoming messages from peer
	_, _ = s.db.Exec(`
		UPDATE messages
		SET peer_pk = (
			SELECT m2.from_pk FROM messages m2
			WHERE LOWER(m2.from_nick) = LOWER(messages.to_nick)
			  AND length(m2.from_pk) = 64
			  AND LOWER(m2.from_pk) != LOWER(messages.from_pk)
			ORDER BY m2.sort_ts DESC, m2.id DESC LIMIT 1
		)
		WHERE (is_e2e = 1 OR UPPER(area) = 'NETMAIL')
		  AND (peer_pk IS NULL OR peer_pk = '' OR peer_pk = from_pk)
		  AND to_nick != '' AND UPPER(to_nick) != 'ALL'
		  AND EXISTS (
			SELECT 1 FROM messages m2
			WHERE LOWER(m2.from_nick) = LOWER(messages.to_nick)
			  AND length(m2.from_pk) = 64
			  AND LOWER(m2.from_pk) != LOWER(messages.from_pk)
		  );
	`)

	// 8. Purge 'anonymous' / 'anon' and blocked profiles
	_, _ = s.db.Exec(`
		DELETE FROM peers 
		WHERE LOWER(TRIM(nick)) IN ('anonymous', 'anon') 
		   OR LOWER(pubkey) = '9212842070fcd2d2e12c4fdd648b0f968ea6c892c15d3857737a68ab03a9f1d1';
	`)
	_, _ = s.db.Exec(`
		DELETE FROM messages 
		WHERE LOWER(TRIM(from_nick)) IN ('anonymous', 'anon') 
		   OR LOWER(TRIM(peer_nick)) IN ('anonymous', 'anon')
		   OR LOWER(from_pk) = '9212842070fcd2d2e12c4fdd648b0f968ea6c892c15d3857737a68ab03a9f1d1'
		   OR LOWER(peer_pk) = '9212842070fcd2d2e12c4fdd648b0f968ea6c892c15d3857737a68ab03a9f1d1';
	`)

	// 9. Emergency recovery is NOT run unconditionally on normal DB open
	// to prevent CPU/battery exhaustion and infinite backup processing cycles.

	return nil
}

// ==========================================
// 1. Profile Config
// ==========================================

func (s *SQLiteDB) SaveProfileConfig(cfg models.ProfileConfig, profileName string) error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db == nil {
		return nil
	}

	relaysJSON, _ := json.Marshal(cfg.Relays)
	netsJSON, _ := json.Marshal(cfg.SavedNetworks)
	now := time.Now().Unix()

	encPriv := s.encrypt(cfg.PrivHex)
	encNets := s.encrypt(string(netsJSON))

	query := `
	INSERT INTO profile_config (
		profile_name, nickname, pub_hex, priv_hex, npub, network_key, active_area,
		relays_json, saved_networks_json, gift_wrap_mode, burn_on_read_mode, privacy_stealth,
		created_at, updated_at
	) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	ON CONFLICT(profile_name) DO UPDATE SET
		nickname = excluded.nickname,
		pub_hex = excluded.pub_hex,
		priv_hex = excluded.priv_hex,
		npub = excluded.npub,
		network_key = excluded.network_key,
		active_area = excluded.active_area,
		relays_json = excluded.relays_json,
		saved_networks_json = excluded.saved_networks_json,
		updated_at = excluded.updated_at;
	`
	_, err := s.db.Exec(query,
		profileName, cfg.Nickname, cfg.PubHex, encPriv, cfg.Npub, cfg.NetworkKey, cfg.Area,
		string(relaysJSON), encNets, 1, 0, 0, now, now,
	)
	return err
}

// RenameProfileRows rebinds all rows belonging to a profile to a new profile
// name and updates the nickname in profile_config.
func (s *SQLiteDB) RenameProfileRows(oldName, newName, newNick string) error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db == nil {
		return nil
	}

	tables := []string{
		"profile_config", "messages", "peers", "read_events", "deleted_events",
		"kill_list", "file_transfers", "sync_state", "areas", "area_retention",
		"ratchet_sessions", "seen_events", "network_directory", "secret_groups", "left_secret_groups",
	}
	for _, t := range tables {
		var hasCol int
		if err := s.db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info(?) WHERE name = 'profile_name'`, t).Scan(&hasCol); err != nil || hasCol == 0 {
			continue
		}
		_, _ = s.db.Exec(fmt.Sprintf(`UPDATE %s SET profile_name = ? WHERE (profile_name = ? OR LOWER(profile_name) = LOWER(?))`, t), newName, oldName, oldName)
	}
	_, _ = s.db.Exec(`UPDATE profile_config SET nickname = ?, updated_at = ? WHERE (profile_name = ? OR LOWER(profile_name) = LOWER(?))`,
		newNick, time.Now().Unix(), newName, newName)
	return nil
}

func (s *SQLiteDB) LoadProfileConfig(profileName string) (*models.ProfileConfig, error) {
	if s == nil {
		return nil, nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.db == nil {
		return nil, nil
	}

	row := s.db.QueryRow(`
		SELECT nickname, pub_hex, priv_hex, COALESCE(npub, ''), network_key, active_area, relays_json, COALESCE(saved_networks_json, '[]')
		FROM profile_config WHERE (profile_name = ? OR LOWER(profile_name) = LOWER(?))`, profileName, profileName)

	var nick, pubHex, privHex, npub, netKey, activeArea, relaysJSON, netsJSON string
	if err := row.Scan(&nick, &pubHex, &privHex, &npub, &netKey, &activeArea, &relaysJSON, &netsJSON); err != nil {
		rowFallback := s.db.QueryRow(`
			SELECT nickname, pub_hex, priv_hex, COALESCE(npub, ''), network_key, active_area, relays_json, COALESCE(saved_networks_json, '[]')
			FROM profile_config LIMIT 1`)
		if err2 := rowFallback.Scan(&nick, &pubHex, &privHex, &npub, &netKey, &activeArea, &relaysJSON, &netsJSON); err2 != nil {
			return nil, err
		}
	}

	privHex = s.decrypt(privHex)
	netsJSON = s.decrypt(netsJSON)

	var relays []string
	_ = json.Unmarshal([]byte(relaysJSON), &relays)
	var savedNets models.SavedNetworkList
	_ = json.Unmarshal([]byte(netsJSON), &savedNets)

	cfg := &models.ProfileConfig{
		Nickname:      nick,
		PubHex:        pubHex,
		PrivHex:       privHex,
		Npub:          npub,
		NetworkKey:    netKey,
		Area:          activeArea,
		Relays:        relays,
		SavedNetworks: savedNets,
	}
	return cfg, nil
}

type StoredProfile struct {
	ProfileName   string
	Nickname      string
	PubHex        string
	PrivHex       string
	Npub          string
	NetworkKey    string
	Area          string
	Relays        []string
	SavedNetworks models.SavedNetworkList
}

func (s *SQLiteDB) getMyPubHexLocked(profileName string) string {
	if s.db == nil {
		return ""
	}
	var myPubHex string
	if profileName != "" {
		_ = s.db.QueryRow(`SELECT pub_hex FROM profile_config WHERE (profile_name = ? OR LOWER(profile_name) = LOWER(?)) LIMIT 1`, profileName, profileName).Scan(&myPubHex)
	}
	if myPubHex == "" {
		_ = s.db.QueryRow(`SELECT pub_hex FROM profile_config LIMIT 1`).Scan(&myPubHex)
	}
	return strings.ToLower(strings.TrimSpace(myPubHex))
}

func (s *SQLiteDB) getMyNickLocked(profileName string) string {
	if s.db == nil {
		return ""
	}
	var myNick string
	if profileName != "" {
		_ = s.db.QueryRow(`SELECT nickname FROM profile_config WHERE (profile_name = ? OR LOWER(profile_name) = LOWER(?)) LIMIT 1`, profileName, profileName).Scan(&myNick)
	}
	if myNick == "" {
		_ = s.db.QueryRow(`SELECT nickname FROM profile_config LIMIT 1`).Scan(&myNick)
	}
	return strings.ToLower(strings.TrimSpace(myNick))
}

func (s *SQLiteDB) ListProfiles() ([]StoredProfile, error) {
	if s == nil {
		return nil, nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.db == nil {
		return nil, nil
	}

	rows, err := s.db.Query(`
		SELECT profile_name, nickname, pub_hex, priv_hex, network_key, active_area, relays_json
		FROM profile_config ORDER BY updated_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var list []StoredProfile
	for rows.Next() {
		var p StoredProfile
		var relaysJSON string
		if err := rows.Scan(&p.ProfileName, &p.Nickname, &p.PubHex, &p.PrivHex, &p.NetworkKey, &p.Area, &relaysJSON); err == nil {
			p.PrivHex = s.decrypt(p.PrivHex)
			_ = json.Unmarshal([]byte(relaysJSON), &p.Relays)
			list = append(list, p)
		}
	}
	return list, nil
}

// ==========================================
// 2. Messages
// ==========================================

func (s *SQLiteDB) getDataDir() string {
	if s == nil || s.path == "" {
		return ""
	}
	return filepath.Dir(s.path)
}

func (s *SQLiteDB) ensureAttachmentOnDisk(msg *models.Message) (string, string) {
	if msg == nil || msg.ImageAttachment == nil {
		return "", ""
	}
	var existingPath, attName string
	if p, ok := msg.ImageAttachment["path"].(string); ok && p != "" {
		if fi, err := os.Stat(p); err == nil && fi.Size() > 0 && !fi.IsDir() {
			existingPath = p
		}
	}
	if n, ok := msg.ImageAttachment["name"].(string); ok && n != "" {
		attName = n
	}
	if existingPath != "" {
		return existingPath, attName
	}

	var rawBytes []byte
	if rb, ok := msg.ImageAttachment["raw_bytes"].([]byte); ok && len(rb) > 0 {
		rawBytes = rb
	} else if dataStr, ok := msg.ImageAttachment["data"].(string); ok && dataStr != "" {
		if strings.Contains(dataStr, "base64,") {
			parts := strings.SplitN(dataStr, "base64,", 2)
			if len(parts) == 2 {
				rawBytes, _ = base64.StdEncoding.DecodeString(parts[1])
			}
		} else {
			rawBytes, _ = base64.StdEncoding.DecodeString(dataStr)
		}
	}

	if len(rawBytes) == 0 {
		return "", attName
	}

	dataDir := s.getDataDir()
	if dataDir == "" {
		return "", attName
	}

	attDir := filepath.Join(dataDir, "attachments")
	_ = os.MkdirAll(attDir, 0755)

	if attName == "" {
		ext := ".jpg"
		if len(rawBytes) >= 4 && rawBytes[0] == 0x89 && rawBytes[1] == 'P' && rawBytes[2] == 'N' && rawBytes[3] == 'G' {
			ext = ".png"
		} else if len(rawBytes) >= 3 && rawBytes[0] == 'G' && rawBytes[1] == 'I' && rawBytes[2] == 'F' {
			ext = ".gif"
		} else if len(rawBytes) >= 12 && string(rawBytes[8:12]) == "WEBP" {
			ext = ".webp"
		}
		safeID := msg.ID
		if len(safeID) > 8 {
			safeID = safeID[:8]
		}
		if safeID == "" {
			safeID = fmt.Sprintf("%d", time.Now().UnixNano())
		}
		attName = fmt.Sprintf("attachment_%s%s", safeID, ext)
	}

	savePath := filepath.Join(attDir, attName)
	if fi, err := os.Stat(savePath); err == nil && fi.Size() != int64(len(rawBytes)) {
		ext := filepath.Ext(attName)
		base := strings.TrimSuffix(attName, ext)
		savePath = filepath.Join(attDir, fmt.Sprintf("%s_%d%s", base, time.Now().Unix()%10000, ext))
	}

	if err := os.WriteFile(savePath, rawBytes, 0644); err == nil {
		msg.ImageAttachment["path"] = savePath
		msg.ImageAttachment["name"] = attName
		return savePath, attName
	}

	return "", attName
}

func (s *SQLiteDB) InsertMessage(profileName string, msg *models.Message, area string) error {
	if s == nil || msg == nil || msg.ID == "" {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db == nil {
		return nil
	}

	if !msg.IsE2E && !strings.EqualFold(area, "NETMAIL") {
		area = CanonicalAreaName(area)
	} else {
		area = "NETMAIL"
		msg.IsE2E = true
	}

	fromN := strings.ToLower(strings.TrimSpace(msg.From))
	fromK := strings.ToLower(strings.TrimSpace(msg.FromPK))
	peerN := strings.ToLower(strings.TrimSpace(msg.PeerNick))
	peerK := strings.ToLower(strings.TrimSpace(msg.PeerPK))
	if fromN == "anonymous" || fromN == "anon" || peerN == "anonymous" || peerN == "anon" ||
		fromK == "9212842070fcd2d2e12c4fdd648b0f968ea6c892c15d3857737a68ab03a9f1d1" ||
		peerK == "9212842070fcd2d2e12c4fdd648b0f968ea6c892c15d3857737a68ab03a9f1d1" {
		return nil
	}

	isE2EVal := 0
	if msg.IsE2E {
		isE2EVal = 1
		myPK := s.getMyPubHexLocked(profileName)

		// 1. For incoming message from peer (FromPK is not me):
		// PeerPK MUST ALWAYS be the sender (FromPK)!
		if msg.FromPK != "" && (myPK == "" || !strings.EqualFold(msg.FromPK, myPK)) {
			msg.PeerPK = strings.ToLower(msg.FromPK)
		} else {
			// 2. For outgoing message sent by me (FromPK is me):
			// PeerPK MUST be the recipient (cleanTo from msg.To)
			if msg.PeerPK == "" || (myPK != "" && strings.EqualFold(msg.PeerPK, myPK)) {
				if cleanTo, err := crypto.ParseNostrAddress(msg.To); err == nil && cleanTo != "" {
					msg.PeerPK = cleanTo
				} else if len(msg.To) == 64 {
					msg.PeerPK = strings.ToLower(msg.To)
				} else if resolved := s.resolveNickToPubkeyLocked(profileName, msg.To); resolved != "" {
					msg.PeerPK = strings.ToLower(resolved)
				}
			}
			if msg.PeerNick == "" && msg.To != "" && len(msg.To) != 64 && !strings.HasPrefix(msg.To, "npub1") {
				msg.PeerNick = msg.To
			}
		}
	}

	status := msg.Status
	if status == "" {
		status = "sent"
	}
	msg.Status = status

	imagePath, attName := s.ensureAttachmentOnDisk(msg)

	msgCopy := *msg
	if status != "pending" {
		msgCopy.RawEventJSON = ""
	}
	if msgCopy.ImageAttachment != nil {
		cleanAtt := make(map[string]interface{})
		for k, v := range msgCopy.ImageAttachment {
			if k == "raw_bytes" {
				continue
			}
			if k == "data" {
				// Retain inline data URI if <= 64KB for instant preview fallback
				if dStr, ok := v.(string); ok && len(dStr) <= 65536 {
					cleanAtt[k] = dStr
				}
				continue
			}
			cleanAtt[k] = v
		}
		if imagePath != "" {
			cleanAtt["path"] = imagePath
		}
		if attName != "" {
			cleanAtt["name"] = attName
		}
		msgCopy.ImageAttachment = cleanAtt
	}
	clampedTS, sortTS := computeMessageTimestampsLocked(s.db, profileName, area, msg.PeerPK, isE2EVal == 1, msg)
	msg.TS = clampedTS
	msg.SortTS = sortTS
	msgCopy.TS = clampedTS
	msgCopy.SortTS = sortTS
	rawJSON, _ := json.Marshal(&msgCopy)

	query := `
	INSERT OR REPLACE INTO messages (
		profile_name, id, area, from_nick, from_pk, to_nick, subject, body,
		ts, sort_ts, is_e2e, peer_pk, peer_nick, image_path, attachment_name, raw_event_json, delivery_status
	) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?);
	`
	encSubj := s.encrypt(msg.Subj)
	encBody := s.encrypt(msg.Body)
	encRaw := s.encrypt(string(rawJSON))
	_, err := s.db.Exec(query,
		profileName, msg.ID, area, msg.From, msg.FromPK, msg.To, encSubj, encBody,
		clampedTS, sortTS, isE2EVal, msg.PeerPK, msg.PeerNick, imagePath, attName, encRaw, status,
	)
	return err
}

type sqlQueryRower interface {
	QueryRow(query string, args ...any) *sql.Row
}

// computeMessageTimestampsLocked clamps future timestamps (without mutating RawEventJSON),
// preserves existing sort_ts on duplicate deliveries, and computes millisecond-precision HLC sort_ts
// for live post-EOSE messages (within 10m live window) vs chronological history backfill.
func computeMessageTimestampsLocked(q sqlQueryRower, profileName, area, peerPK string, isE2E bool, msg *models.Message) (clampedTS int64, sortTS int64) {
	now := clock.Unix()
	tsSec := msg.TS
	if tsSec >= 1_000_000_000_000 {
		tsSec = tsSec / 1000
	}
	clampedTS = msg.TS
	if tsSec > now+60 {
		tsSec = now
		clampedTS = now
	}

	// Preserve existing sort_ts if (profile_name, id) is already stored (duplicate delivery across relays).
	var existingSortTS int64
	if err := q.QueryRow(`SELECT sort_ts FROM messages WHERE profile_name = ? AND id = ?`, profileName, msg.ID).Scan(&existingSortTS); err == nil && existingSortTS > 0 {
		return clampedTS, existingSortTS
	}

	if msg.SortTS > 0 {
		return clampedTS, msg.SortTS
	}

	sortTS = tsSec * 1000
	if msg.IsLive && (now-tsSec < 600) {
		var chatMaxSortTS int64
		if isE2E && peerPK != "" {
			_ = q.QueryRow(`SELECT COALESCE(MAX(sort_ts), 0) FROM messages WHERE profile_name = ? AND is_e2e = 1 AND LOWER(peer_pk) = LOWER(?)`, profileName, peerPK).Scan(&chatMaxSortTS)
		} else {
			_ = q.QueryRow(`SELECT COALESCE(MAX(sort_ts), 0) FROM messages WHERE profile_name = ? AND area = ?`, profileName, area).Scan(&chatMaxSortTS)
		}
		if chatMaxSortTS >= sortTS {
			sortTS = chatMaxSortTS + 1
		}
	}
	return clampedTS, sortTS
}

func (s *SQLiteDB) InsertMessagesBatch(profileName string, msgs []*models.Message, area string) error {
	if len(msgs) == 0 {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db == nil {
		return nil
	}

	if !strings.EqualFold(area, "NETMAIL") {
		area = CanonicalAreaName(area)
	} else {
		area = "NETMAIL"
	}

	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	stmt, err := tx.Prepare(`
	INSERT OR REPLACE INTO messages (
		profile_name, id, area, from_nick, from_pk, to_nick, subject, body,
		ts, sort_ts, is_e2e, peer_pk, peer_nick, image_path, attachment_name, raw_event_json, delivery_status
	) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?);
	`)
	if err != nil {
		return err
	}
	defer stmt.Close()

	for _, msg := range msgs {
		if msg == nil || msg.ID == "" {
			continue
		}
		fromN := strings.ToLower(strings.TrimSpace(msg.From))
		fromK := strings.ToLower(strings.TrimSpace(msg.FromPK))
		peerN := strings.ToLower(strings.TrimSpace(msg.PeerNick))
		peerK := strings.ToLower(strings.TrimSpace(msg.PeerPK))
		if fromN == "anonymous" || fromN == "anon" || peerN == "anonymous" || peerN == "anon" ||
			fromK == "9212842070fcd2d2e12c4fdd648b0f968ea6c892c15d3857737a68ab03a9f1d1" ||
			peerK == "9212842070fcd2d2e12c4fdd648b0f968ea6c892c15d3857737a68ab03a9f1d1" {
			continue
		}
		isE2EVal := 0
		if msg.IsE2E || strings.EqualFold(area, "NETMAIL") {
			isE2EVal = 1
			msg.IsE2E = true
			myPK := s.getMyPubHexLocked(profileName)
			if msg.FromPK != "" && (myPK == "" || !strings.EqualFold(msg.FromPK, myPK)) {
				msg.PeerPK = strings.ToLower(msg.FromPK)
			} else {
				if msg.PeerPK == "" || (myPK != "" && strings.EqualFold(msg.PeerPK, myPK)) {
					if cleanTo, err := crypto.ParseNostrAddress(msg.To); err == nil && cleanTo != "" {
						msg.PeerPK = cleanTo
					} else if len(msg.To) == 64 {
						msg.PeerPK = strings.ToLower(msg.To)
					} else if resolved := s.resolveNickToPubkeyLocked(profileName, msg.To); resolved != "" {
						msg.PeerPK = strings.ToLower(resolved)
					}
				}
			}
		}
		st := msg.Status
		if st == "" {
			st = "sent"
		}
		msg.Status = st

		imagePath, attName := s.ensureAttachmentOnDisk(msg)

		clampedTS, sortTS := computeMessageTimestampsLocked(tx, profileName, area, msg.PeerPK, isE2EVal == 1, msg)
		msg.TS = clampedTS
		msg.SortTS = sortTS

		msgCopy := *msg
		if st != "pending" {
			msgCopy.RawEventJSON = ""
		}
		if msgCopy.ImageAttachment != nil {
			cleanAtt := make(map[string]interface{})
			for k, v := range msgCopy.ImageAttachment {
				if k == "raw_bytes" {
					continue
				}
				if k == "data" {
					if dStr, ok := v.(string); ok && len(dStr) <= 65536 {
						cleanAtt[k] = dStr
					}
					continue
				}
				cleanAtt[k] = v
			}
			if imagePath != "" {
				cleanAtt["path"] = imagePath
			}
			if attName != "" {
				cleanAtt["name"] = attName
			}
			msgCopy.ImageAttachment = cleanAtt
		}
		rawJSON, _ := json.Marshal(&msgCopy)
		encSubj := s.encrypt(msg.Subj)
		encBody := s.encrypt(msg.Body)
		encRaw := s.encrypt(string(rawJSON))
		_, _ = stmt.Exec(
			profileName, msg.ID, area, msg.From, msg.FromPK, msg.To, encSubj, encBody,
			clampedTS, sortTS, isE2EVal, msg.PeerPK, msg.PeerNick, imagePath, attName, encRaw, st,
		)
	}

	return tx.Commit()
}

// SyncConferenceMessagesFromOtherProfiles copies non-private, non-e2e conference messages
// from other profiles' SQLite databases in the same network dataDir into the current profile's database.
func (s *SQLiteDB) SyncConferenceMessagesFromOtherProfiles(dataDir, currentProfileName string) int {
	if s == nil || dataDir == "" || currentProfileName == "" {
		return 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db == nil {
		return 0
	}

	entries, err := os.ReadDir(dataDir)
	if err != nil {
		return 0
	}

	totalImported := 0
	currentDBFile := fmt.Sprintf("nostr_%s.db", currentProfileName)

	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if !strings.HasPrefix(name, "nostr_") || !strings.HasSuffix(name, ".db") {
			continue
		}
		if strings.EqualFold(name, currentDBFile) || strings.EqualFold(name, "nostr_storage.db") {
			continue
		}

		peerDBPath := filepath.Join(dataDir, name)
		var peerDB *sql.DB
		var needClosePeerDB bool
		dbInstancesMu.Lock()
		absP, _ := filepath.Abs(peerDBPath)
		if existingSDB, ok := dbInstances[absP]; ok && existingSDB != nil && existingSDB.db != nil {
			peerDB = existingSDB.db
		} else if existingSDB, ok := dbInstances[peerDBPath]; ok && existingSDB != nil && existingSDB.db != nil {
			peerDB = existingSDB.db
		}
		dbInstancesMu.Unlock()

		if peerDB == nil {
			pdb, _, err := openSQLiteConn(peerDBPath, nil, "_pragma=busy_timeout(3000)", true)
			if err != nil {
				continue
			}
			peerDB = pdb
			needClosePeerDB = true
		}

		rows, err := peerDB.Query(`
			SELECT id, area, from_nick, from_pk,
			       COALESCE(to_nick, ''), COALESCE(subject, ''), body, ts,
			       COALESCE(peer_pk, ''), COALESCE(peer_nick, ''),
			       COALESCE(image_path, ''), COALESCE(attachment_name, ''),
			       COALESCE(raw_event_json, ''), COALESCE(delivery_status, 'sent')
			FROM messages
			WHERE is_e2e = 0 AND UPPER(area) != 'NETMAIL'
		`)
		if err != nil {
			if needClosePeerDB {
				_ = peerDB.Close()
			}
			continue
		}

		stmt, err := s.db.Prepare(`
			INSERT OR IGNORE INTO messages (
				profile_name, id, area, from_nick, from_pk, to_nick, subject, body,
				ts, is_e2e, peer_pk, peer_nick, image_path, attachment_name, raw_event_json, delivery_status
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, 0, ?, ?, ?, ?, ?, ?);
		`)
		if err != nil {
			rows.Close()
			if needClosePeerDB {
				_ = peerDB.Close()
			}
			continue
		}

		var peerDerivedKey []byte
		var peerSaltHex, peerVerifierHex string
		_ = peerDB.QueryRow(`SELECT value FROM __db_crypto_meta__ WHERE key='salt'`).Scan(&peerSaltHex)
		_ = peerDB.QueryRow(`SELECT value FROM __db_crypto_meta__ WHERE key='verifier'`).Scan(&peerVerifierHex)
		if peerSalt, sErr := hex.DecodeString(peerSaltHex); sErr == nil && len(peerSalt) == SaltLen {
			if rawKey := findCandidateKeyForVerifier(dataDir, peerSalt, peerVerifierHex); len(rawKey) > 0 {
				peerDerivedKey = DeriveDBKey(rawKey, peerSalt)
			}
		}

		peerDecrypt := func(val string) string {
			if val == "" || !strings.HasPrefix(val, CryptoPrefix) {
				return val
			}
			if len(peerDerivedKey) == 32 {
				if dec, err := DecryptField(peerDerivedKey, val); err == nil {
					return dec
				}
			}
			return s.decrypt(val)
		}

		for rows.Next() {
			var (
				id, area, fromNick, fromPK, toNick, subj, body string
				ts                                             int64
				peerPK, peerNick, imgPath, attName, rawJSON    string
				delStatus                                      string
			)
			if err := rows.Scan(&id, &area, &fromNick, &fromPK, &toNick, &subj, &body, &ts,
				&peerPK, &peerNick, &imgPath, &attName, &rawJSON, &delStatus); err == nil {
				decSubj := peerDecrypt(subj)
				decBody := peerDecrypt(body)
				if strings.HasPrefix(decBody, CryptoPrefix) || strings.HasPrefix(decSubj, CryptoPrefix) {
					continue
				}
				encSubj := s.encrypt(decSubj)
				encBody := s.encrypt(decBody)
				decRaw := peerDecrypt(rawJSON)
				if strings.HasPrefix(decRaw, CryptoPrefix) {
					decRaw = ""
				}
				encRaw := s.encrypt(decRaw)
				res, execErr := stmt.Exec(
					currentProfileName, id, area, fromNick, fromPK, toNick, encSubj, encBody,
					ts, peerPK, peerNick, imgPath, attName, encRaw, delStatus,
				)
				if execErr == nil {
					if n, _ := res.RowsAffected(); n > 0 {
						totalImported++
					}
				}
			}
		}
		stmt.Close()
		rows.Close()
		if needClosePeerDB {
			_ = peerDB.Close()
		}
	}

	return totalImported
}

// SyncProfileDMsFromOtherNetworks imports all personal 1-on-1 private messages (E2E / NETMAIL)
// belonging to the specified profile from any other network databases (e.g. networks/*/nostr_<profile>.db)
// into the current database. This ensures 1-on-1 chat history is never fragmented across networks.
func (s *SQLiteDB) SyncProfileDMsFromOtherNetworks(profileName string) int {
	if s == nil || profileName == "" {
		return 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db == nil {
		return 0
	}

	currStat, err := os.Stat(s.path)
	if err != nil {
		return 0
	}

	currAbs, err := filepath.Abs(s.path)
	if err != nil {
		currAbs = s.path
	}
	dbFileName := fmt.Sprintf("nostr_%s.db", profileName)

	currDir := filepath.Dir(currAbs)
	parentDir := filepath.Dir(currDir)
	grandParentDir := filepath.Dir(parentDir)

	candidateBases := []string{currDir, parentDir, grandParentDir, getBaseDataDir()}
	candidateBases = append(candidateBases, GetAllSearchBases()...)

	seenBases := make(map[string]bool)
	var seenStats []os.FileInfo
	var filesToSync []string

	for _, b := range candidateBases {
		if b == "" || seenBases[b] {
			continue
		}
		seenBases[b] = true

		patterns := []string{
			filepath.Join(b, "networks", "*", dbFileName),
			filepath.Join(b, "*", dbFileName),
			filepath.Join(b, dbFileName),
		}

		for _, pat := range patterns {
			matches, _ := filepath.Glob(pat)
			for _, m := range matches {
				fi, err := os.Stat(m)
				if err != nil || fi.IsDir() || fi.Size() == 0 {
					continue
				}
				if os.SameFile(currStat, fi) {
					// Skip the currently active database (even if reached via symlinks /data/data vs /data/user/0)
					continue
				}
				isDup := false
				for _, prevFi := range seenStats {
					if os.SameFile(prevFi, fi) {
						isDup = true
						break
					}
				}
				if isDup {
					continue
				}
				seenStats = append(seenStats, fi)
				filesToSync = append(filesToSync, m)
			}
		}
	}

	if len(filesToSync) == 0 {
		return 0
	}

	myPubHex := s.getMyPubHexLocked(profileName)

	type syncItem struct {
		id, fromNick, fromPK, toNick, decSubj, decBody string
		ts                                            int64
		peerPK, peerNick, imgPath, attName, decRaw    string
		delStatus                                     string
	}

	totalImported := 0

	for _, otherPath := range filesToSync {
		var peerDB *sql.DB
		var needClosePeerDB bool
		dbInstancesMu.Lock()
		absP, _ := filepath.Abs(otherPath)
		if existingSDB, ok := dbInstances[absP]; ok && existingSDB != nil && existingSDB.db != nil {
			peerDB = existingSDB.db
		} else if existingSDB, ok := dbInstances[otherPath]; ok && existingSDB != nil && existingSDB.db != nil {
			peerDB = existingSDB.db
		}
		dbInstancesMu.Unlock()

		if peerDB == nil {
			pdb, _, err := openSQLiteConn(otherPath, nil, "_pragma=busy_timeout(2000)&_pragma=query_only(1)", true)
			if err != nil {
				continue
			}
			peerDB = pdb
			needClosePeerDB = true
		}

		// Security check: verify that the peer DB belongs to the exact same cryptographic identity (pub_hex)
		// if both databases have a configured pub_hex. Never merge DMs across different keypairs with the same nickname.
		if myPubHex != "" {
			var peerPubHex string
			_ = peerDB.QueryRow(`SELECT pub_hex FROM profile_config WHERE (profile_name = ? OR LOWER(profile_name) = LOWER(?)) LIMIT 1`, profileName, profileName).Scan(&peerPubHex)
			if peerPubHex == "" {
				_ = peerDB.QueryRow(`SELECT pub_hex FROM profile_config LIMIT 1`).Scan(&peerPubHex)
			}
			peerPubHex = strings.ToLower(strings.TrimSpace(peerPubHex))
			if peerPubHex != "" && !strings.EqualFold(myPubHex, peerPubHex) {
				if needClosePeerDB {
					_ = peerDB.Close()
				}
				continue
			}
		}

		var peerCrypto *DBCrypto
		var peerSaltHex, peerVerifierHex string
		_ = peerDB.QueryRow(`SELECT value FROM __db_crypto_meta__ WHERE key = 'salt'`).Scan(&peerSaltHex)
		_ = peerDB.QueryRow(`SELECT value FROM __db_crypto_meta__ WHERE key = 'verifier'`).Scan(&peerVerifierHex)
		if peerSaltHex != "" {
			if pSalt, err := hex.DecodeString(peerSaltHex); err == nil && len(pSalt) == SaltLen {
				candKey := findCandidateKeyForVerifier(filepath.Dir(otherPath), pSalt, peerVerifierHex)
				if len(candKey) > 0 {
					peerCrypto = &DBCrypto{DerivedKey: DeriveDBKey(candKey, pSalt), Salt: pSalt}
				}
			}
		}

		peerDecrypt := func(val string) string {
			if !strings.HasPrefix(val, CryptoPrefix) {
				return val
			}
			if peerCrypto != nil {
				if dec, err := DecryptField(peerCrypto.DerivedKey, val); err == nil {
					return dec
				}
			}
			return s.decrypt(val)
		}

		rows, err := peerDB.Query(`
			SELECT id, area, from_nick, from_pk,
			       COALESCE(to_nick, ''), COALESCE(subject, ''), body, ts,
			       COALESCE(peer_pk, ''), COALESCE(peer_nick, ''),
			       COALESCE(image_path, ''), COALESCE(attachment_name, ''),
			       COALESCE(raw_event_json, ''), COALESCE(delivery_status, 'sent')
			FROM messages
			WHERE is_e2e = 1 OR UPPER(area) = 'NETMAIL'
		`)

		var items []syncItem
		if err == nil {
			for rows.Next() {
				var (
					id, area, fromNick, fromPK, toNick, subj, body string
					ts                                             int64
					peerPK, peerNick, imgPath, attName, rawJSON    string
					delStatus                                      string
				)
				if err := rows.Scan(&id, &area, &fromNick, &fromPK, &toNick, &subj, &body, &ts,
					&peerPK, &peerNick, &imgPath, &attName, &rawJSON, &delStatus); err == nil {
					decSubj := peerDecrypt(subj)
					decBody := peerDecrypt(body)
					if strings.HasPrefix(decBody, CryptoPrefix) || strings.HasPrefix(decSubj, CryptoPrefix) {
						// Never import undecrypted ciphertext into the active database
						continue
					}
					decRaw := peerDecrypt(rawJSON)
					if strings.HasPrefix(decRaw, CryptoPrefix) {
						decRaw = ""
					}
					if myPubHex != "" && strings.EqualFold(fromNick, profileName) && fromPK != "" && !strings.EqualFold(fromPK, myPubHex) {
						// Do not import outgoing messages authored by a different keypair under the same profile name
						continue
					}
					if delStatus == "" {
						delStatus = "sent"
					}

					finalPeerPK := peerPK
					if finalPeerPK == "" || finalPeerPK == "b6104d40ac31eaf3e6cc40f71ab8e1889aea80cf4a8b67f58bfc5fff45b9a67e" {
						if fromPK != "" {
							finalPeerPK = fromPK
						}
					}
					items = append(items, syncItem{
						id:        id,
						fromNick:  fromNick,
						fromPK:    fromPK,
						toNick:    toNick,
						decSubj:   decSubj,
						decBody:   decBody,
						ts:        ts,
						peerPK:    finalPeerPK,
						peerNick:  peerNick,
						imgPath:   imgPath,
						attName:   attName,
						decRaw:    decRaw,
						delStatus: delStatus,
					})
				}
			}
			rows.Close()
		}
		if needClosePeerDB {
			_ = peerDB.Close()
		}

		if len(items) == 0 {
			continue
		}

		tx, err := s.db.Begin()
		if err != nil {
			continue
		}

		stmt, err := tx.Prepare(`
			INSERT OR IGNORE INTO messages (
				profile_name, id, area, from_nick, from_pk, to_nick, subject, body,
				ts, is_e2e, peer_pk, peer_nick, image_path, attachment_name, raw_event_json, delivery_status
			) VALUES (?, ?, 'NETMAIL', ?, ?, ?, ?, ?, ?, 1, ?, ?, ?, ?, ?, ?);
		`)
		if err != nil {
			_ = tx.Rollback()
			continue
		}

		for _, it := range items {
			if it.decRaw != "" {
				var rawEv models.Event
				if json.Unmarshal([]byte(it.decRaw), &rawEv) == nil {
					targetNetKey := filepath.Base(filepath.Dir(s.path))
					msgNetKey := ""
					for _, t := range rawEv.Tags {
						if len(t) >= 2 && (strings.EqualFold(t[0], "net") || strings.EqualFold(t[0], "t")) && t[1] != "" {
							msgNetKey = models.SanitizeNetworkKey(t[1])
							break
						}
					}
					if msgNetKey != "" && !strings.EqualFold(msgNetKey, models.BBS_NETWORK_TAG) {
						expectedDir := filepath.Base(GetNetworkStorageDir(msgNetKey))
						if !strings.EqualFold(targetNetKey, expectedDir) && !strings.EqualFold(targetNetKey, msgNetKey) {
							continue // Do not import message explicitly tagged for another secret network
						}
					}
				}
			}
			encSubj := s.encrypt(it.decSubj)
			encBody := s.encrypt(it.decBody)
			encRaw := s.encrypt(it.decRaw)
			res, execErr := stmt.Exec(
				profileName, it.id, it.fromNick, it.fromPK, it.toNick, encSubj, encBody,
				it.ts, it.peerPK, it.peerNick, it.imgPath, it.attName, encRaw, it.delStatus,
			)
			if execErr == nil {
				if n, _ := res.RowsAffected(); n > 0 {
					totalImported++
				}
			}
		}
		stmt.Close()
		_ = tx.Commit()
	}

	return totalImported
}

func (s *SQLiteDB) UpdateMessageStatus(profileName, messageID, status string) error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db == nil {
		return nil
	}
	query := `UPDATE messages SET delivery_status = ? WHERE (profile_name = ? OR LOWER(profile_name) = LOWER(?)) AND id = ?`
	_, err := s.db.Exec(query, status, profileName, profileName, messageID)
	return err
}

func (s *SQLiteDB) UpdateMessageAttachmentPath(profileName, messageID, imagePath string) error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db == nil {
		return nil
	}
	query := `UPDATE messages SET image_path = ? WHERE (profile_name = ? OR LOWER(profile_name) = LOWER(?)) AND id = ?`
	_, err := s.db.Exec(query, imagePath, profileName, profileName, messageID)
	return err
}

func (s *SQLiteDB) UpdateMessageEventID(profileName, oldID, newID, rawEventJSON string) error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db == nil {
		return nil
	}
	var err error
	if rawEventJSON != "" {
		query := `UPDATE messages SET id = ?, raw_event_json = ?, delivery_status = 'sent' WHERE (profile_name = ? OR LOWER(profile_name) = LOWER(?)) AND id = ?`
		_, err = s.db.Exec(query, newID, rawEventJSON, profileName, profileName, oldID)
	} else {
		query := `UPDATE messages SET id = ?, delivery_status = 'sent' WHERE (profile_name = ? OR LOWER(profile_name) = LOWER(?)) AND id = ?`
		_, err = s.db.Exec(query, newID, profileName, profileName, oldID)
	}
	return err
}

func (s *SQLiteDB) GetPendingMessages(profileName string) ([]*models.Message, error) {
	if s == nil {
		return nil, nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.db == nil {
		return nil, nil
	}

	scanPending := func(rows *sql.Rows) []*models.Message {
		var result []*models.Message
		for rows.Next() {
			var id, a, fromNick, fromPK, toNick, subj, body, peerPK, peerNick, rawJSON, deliveryStatus, imagePath, attName string
			var ts int64
			var isE2E int
			if err := rows.Scan(&id, &a, &fromNick, &fromPK, &toNick, &subj, &body, &ts, &isE2E, &peerPK, &peerNick, &rawJSON, &deliveryStatus, &imagePath, &attName); err == nil {
				subj = s.decrypt(subj)
				body = s.decrypt(body)
				rawJSON = s.decrypt(rawJSON)
				var msg models.Message
				if rawJSON != "" && json.Unmarshal([]byte(rawJSON), &msg) == nil && msg.ID != "" {
					msg.ID = id
					msg.Status = "pending"
					// Preserve msg.RawEventJSON decoded from the persisted pending message.
					// Only treat rawJSON itself as a signed Nostr event if it carries a valid PubKey+Sig.
					if msg.RawEventJSON == "" {
						var directEv models.Event
						if json.Unmarshal([]byte(rawJSON), &directEv) == nil && directEv.ID != "" && len(directEv.PubKey) == 64 && len(directEv.Sig) == 128 {
							msg.RawEventJSON = rawJSON
						}
					}
					if imagePath != "" {
						if msg.ImageAttachment == nil {
							msg.ImageAttachment = make(map[string]interface{})
						}
						msg.ImageAttachment["path"] = imagePath
					}
					if attName != "" && (msg.ImageAttachment == nil || msg.ImageAttachment["name"] == nil) {
						if msg.ImageAttachment == nil {
							msg.ImageAttachment = make(map[string]interface{})
						}
						msg.ImageAttachment["name"] = attName
					}
					result = append(result, &msg)
				} else {
					var imgAtt map[string]interface{}
					if imagePath != "" || attName != "" {
						imgAtt = map[string]interface{}{}
						if imagePath != "" {
							imgAtt["path"] = imagePath
						}
						if attName != "" {
							imgAtt["name"] = attName
						}
					}
					result = append(result, &models.Message{
						ID:              id,
						From:            fromNick,
						FromPK:          fromPK,
						To:              toNick,
						Subj:            subj,
						Body:            body,
						TS:              ts,
						DateStr:         models.FormatTimestamp(ts),
						IsE2E:           (isE2E == 1),
						PeerPK:          peerPK,
						PeerNick:        peerNick,
						Status:          "pending",
						RawEventJSON:    "",
						ImageAttachment: imgAtt,
					})
				}
			}
		}
		return result
	}

	query := `
	SELECT id, area, from_nick, from_pk, COALESCE(to_nick, ''), COALESCE(subject, ''), body, ts, is_e2e, COALESCE(peer_pk, ''), COALESCE(peer_nick, ''), COALESCE(raw_event_json, ''), COALESCE(delivery_status, 'sent'), COALESCE(image_path, ''), COALESCE(attachment_name, '')
	FROM messages
	WHERE (profile_name = ? OR LOWER(profile_name) = LOWER(?)) AND delivery_status = 'pending'
	ORDER BY sort_ts ASC, id ASC`

	rows, err := s.db.Query(query, profileName, profileName)
	if err != nil {
		return nil, err
	}
	result := scanPending(rows)
	rows.Close()

	if len(result) == 0 {
		fbRows, fbErr := s.db.Query(`
		SELECT id, area, from_nick, from_pk, COALESCE(to_nick, ''), COALESCE(subject, ''), body, ts, is_e2e, COALESCE(peer_pk, ''), COALESCE(peer_nick, ''), COALESCE(raw_event_json, ''), COALESCE(delivery_status, 'sent'), COALESCE(image_path, ''), COALESCE(attachment_name, '')
		FROM messages
		WHERE delivery_status = 'pending'
		ORDER BY sort_ts ASC, id ASC`)
		if fbErr == nil {
			fbResult := scanPending(fbRows)
			fbRows.Close()
			if len(fbResult) > 0 {
				return fbResult, nil
			}
		}
	}

	return result, nil
}

func (s *SQLiteDB) LoadMessagesByArea(profileName, area string, limit int) ([]*models.Message, error) {
	if s == nil {
		return nil, nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.db == nil {
		return nil, nil
	}

	if limit <= 0 {
		limit = 1000
	}

	canonArea := CanonicalAreaName(area)
	legacyArea := strings.ReplaceAll(canonArea, ".", "..")

	var wm int64
	if !strings.EqualFold(canonArea, "NETMAIL") {
		_ = s.db.QueryRow(`
			SELECT purged_before_ts FROM area_retention 
			WHERE (profile_name = ? OR LOWER(profile_name) = LOWER(?)) AND (area = ? OR area = ?)
			ORDER BY purged_before_ts DESC LIMIT 1
		`, profileName, profileName, canonArea, area).Scan(&wm)
		if wm == 0 {
			_ = s.db.QueryRow(`
				SELECT purged_before_ts FROM area_retention 
				WHERE area = ? OR area = ?
				ORDER BY purged_before_ts DESC LIMIT 1
			`, canonArea, area).Scan(&wm)
		}
		if wm == 0 {
			_ = s.db.QueryRow(`
				SELECT purged_before_ts FROM area_retention 
				WHERE area = '*'
				ORDER BY purged_before_ts DESC LIMIT 1
			`).Scan(&wm)
		}
		wm = clampRetentionWatermark(wm)
	}

	var myPubHex string
	if profileName != "" {
		_ = s.db.QueryRow(`SELECT pub_hex FROM profile_config WHERE (profile_name = ? OR LOWER(profile_name) = LOWER(?)) LIMIT 1`, profileName, profileName).Scan(&myPubHex)
		if myPubHex == "" {
			_ = s.db.QueryRow(`SELECT pub_hex FROM profile_config LIMIT 1`).Scan(&myPubHex)
		}
		myPubHex = strings.ToLower(strings.TrimSpace(myPubHex))
	}

	scanRows := func(rows *sql.Rows) []*models.Message {
		var result []*models.Message
		for rows.Next() {
			var id, a, fromNick, fromPK, toNick, subj, body, peerPK, peerNick, rawJSON, deliveryStatus, imagePath, attName string
			var ts int64
			var isE2E int
			if err := rows.Scan(&id, &a, &fromNick, &fromPK, &toNick, &subj, &body, &ts, &isE2E, &peerPK, &peerNick, &rawJSON, &deliveryStatus, &imagePath, &attName); err == nil {
				subj = s.decrypt(subj)
				body = s.decrypt(body)
				rawJSON = s.decrypt(rawJSON)
				if strings.HasPrefix(body, CryptoPrefix) {
					continue
				}
				if strings.HasPrefix(subj, CryptoPrefix) {
					subj = ""
				}
				if strings.HasPrefix(rawJSON, CryptoPrefix) {
					rawJSON = ""
				}
				if wm > 0 && (ts <= wm || (ts > 1000000000000 && ts <= wm*1000)) {
					if myPubHex == "" || !strings.EqualFold(strings.TrimSpace(fromPK), myPubHex) {
						continue
					}
				}
				var msg models.Message
				if rawJSON != "" && json.Unmarshal([]byte(rawJSON), &msg) == nil && msg.ID != "" {
					msg.ID = id
					if deliveryStatus != "" {
						msg.Status = deliveryStatus
					}
					if msg.Status == "" {
						msg.Status = "sent"
					}
					msg.RawEventJSON = ""
					if msg.PeerPK == "" && peerPK != "" {
						msg.PeerPK = peerPK
					}
					if msg.PeerNick == "" && peerNick != "" {
						msg.PeerNick = peerNick
					}
					if !msg.IsE2E && isE2E == 1 {
						msg.IsE2E = true
					}
					if strings.EqualFold(a, "NETMAIL") || strings.EqualFold(canonArea, "NETMAIL") || isE2E == 1 {
						msg.IsE2E = true
						if msg.PeerPK == "" || (fromPK != "" && strings.EqualFold(msg.PeerPK, fromPK) && toNick != "" && !strings.EqualFold(toNick, "All")) {
							if cleanTo, err := crypto.ParseNostrAddress(toNick); err == nil && cleanTo != "" {
								msg.PeerPK = cleanTo
							} else if len(toNick) == 64 {
								msg.PeerPK = strings.ToLower(toNick)
							} else if msg.PeerPK == "" && fromPK != "" {
								msg.PeerPK = fromPK
							}
						}
					}
					if imagePath != "" {
						if msg.ImageAttachment == nil {
							msg.ImageAttachment = make(map[string]interface{})
						}
						msg.ImageAttachment["path"] = imagePath
					}
					if attName != "" && (msg.ImageAttachment == nil || msg.ImageAttachment["name"] == nil) {
						if msg.ImageAttachment == nil {
							msg.ImageAttachment = make(map[string]interface{})
						}
						msg.ImageAttachment["name"] = attName
					}
					result = append(result, &msg)
				} else {
					st := deliveryStatus
					if st == "" {
						st = "sent"
					}
					var imgAtt map[string]interface{}
					if imagePath != "" || attName != "" {
						imgAtt = map[string]interface{}{}
						if imagePath != "" {
							imgAtt["path"] = imagePath
						}
						if attName != "" {
							imgAtt["name"] = attName
						}
					}
					isE2EBool := (isE2E == 1) || strings.EqualFold(a, "NETMAIL") || strings.EqualFold(canonArea, "NETMAIL")
					finalPeerPK := peerPK
					if isE2EBool {
						if finalPeerPK == "" || (fromPK != "" && strings.EqualFold(finalPeerPK, fromPK) && toNick != "" && !strings.EqualFold(toNick, "All")) {
							if cleanTo, err := crypto.ParseNostrAddress(toNick); err == nil && cleanTo != "" {
								finalPeerPK = cleanTo
							} else if len(toNick) == 64 {
								finalPeerPK = strings.ToLower(toNick)
							} else if finalPeerPK == "" && fromPK != "" {
								finalPeerPK = fromPK
							}
						}
					}
					result = append(result, &models.Message{
						ID:              id,
						From:            fromNick,
						FromPK:          fromPK,
						To:              toNick,
						Subj:            subj,
						Body:            body,
						TS:              ts,
						DateStr:         models.FormatTimestamp(ts),
						IsE2E:           isE2EBool,
						PeerPK:          finalPeerPK,
						PeerNick:        peerNick,
						Status:          st,
						RawEventJSON:    "",
						ImageAttachment: imgAtt,
					})
				}
			}
		}
		return result
	}

	query := `
	SELECT id, area, from_nick, from_pk, COALESCE(to_nick, ''), COALESCE(subject, ''), body, ts, is_e2e, COALESCE(peer_pk, ''), COALESCE(peer_nick, ''), COALESCE(raw_event_json, ''), COALESCE(delivery_status, 'sent'), COALESCE(image_path, ''), COALESCE(attachment_name, '')
	FROM messages
	WHERE (profile_name = ? OR LOWER(profile_name) = LOWER(?) OR profile_name = '' OR profile_name IS NULL OR profile_name = 'default') AND (
		area = ? OR UPPER(area) = ? OR LOWER(area) = ? OR
		area = ? OR UPPER(area) = ? OR LOWER(area) = ? OR
		area = ? OR UPPER(area) = ? OR LOWER(area) = ?
	)
	ORDER BY sort_ts ASC, id ASC
	LIMIT ?`

	rows, err := s.db.Query(query, profileName, profileName, area, strings.ToUpper(area), strings.ToLower(area), canonArea, strings.ToUpper(canonArea), strings.ToLower(canonArea), legacyArea, strings.ToUpper(legacyArea), strings.ToLower(legacyArea), limit)
	if err != nil {
		return nil, err
	}
	result := scanRows(rows)
	rows.Close()

	if len(result) == 0 {
		fallbackQuery := `
		SELECT id, area, from_nick, from_pk, COALESCE(to_nick, ''), COALESCE(subject, ''), body, ts, is_e2e, COALESCE(peer_pk, ''), COALESCE(peer_nick, ''), COALESCE(raw_event_json, ''), COALESCE(delivery_status, 'sent'), COALESCE(image_path, ''), COALESCE(attachment_name, '')
		FROM messages
		WHERE (
			area = ? OR UPPER(area) = ? OR LOWER(area) = ? OR
			area = ? OR UPPER(area) = ? OR LOWER(area) = ? OR
			area = ? OR UPPER(area) = ? OR LOWER(area) = ?
		)
		ORDER BY sort_ts ASC, id ASC
		LIMIT ?`
		if fbRows, fbErr := s.db.Query(fallbackQuery, area, strings.ToUpper(area), strings.ToLower(area), canonArea, strings.ToUpper(canonArea), strings.ToLower(canonArea), legacyArea, strings.ToUpper(legacyArea), strings.ToLower(legacyArea), limit); fbErr == nil {
			fbResult := scanRows(fbRows)
			fbRows.Close()
			if len(fbResult) > 0 {
				return fbResult, nil
			}
		}
	}

	return result, nil
}

func (s *SQLiteDB) LoadAllMessages(profileName string) (map[string][]*models.Message, error) {
	if s == nil {
		return nil, nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.db == nil {
		return nil, nil
	}

	watermarks := make(map[string]int64)
	if wmRows, err := s.db.Query(`SELECT area, MAX(purged_before_ts) FROM area_retention GROUP BY area`); err == nil {
		for wmRows.Next() {
			var a string
			var pbTS int64
			if err := wmRows.Scan(&a, &pbTS); err == nil && pbTS > 0 {
				pbTS = clampRetentionWatermark(pbTS)
				canonA := CanonicalAreaName(a)
				if pbTS > watermarks[canonA] {
					watermarks[canonA] = pbTS
				}
				if pbTS > watermarks[a] {
					watermarks[a] = pbTS
				}
			}
		}
		wmRows.Close()
	}
	globalWM := watermarks["*"]
	myPK := s.getMyPubHexLocked(profileName)

	scanMessages := func(rows *sql.Rows) map[string][]*models.Message {
		res := make(map[string][]*models.Message)
		for rows.Next() {
			var id, area, fromNick, fromPK, toNick, subj, body, peerPK, peerNick, rawJSON, deliveryStatus, imagePath, attName string
			var ts int64
			var isE2E int
			if err := rows.Scan(&id, &area, &fromNick, &fromPK, &toNick, &subj, &body, &ts, &isE2E, &peerPK, &peerNick, &rawJSON, &deliveryStatus, &imagePath, &attName); err == nil {
				subj = s.decrypt(subj)
				body = s.decrypt(body)
				rawJSON = s.decrypt(rawJSON)
				if strings.HasPrefix(body, CryptoPrefix) {
					continue
				}
				if strings.HasPrefix(subj, CryptoPrefix) {
					subj = ""
				}
				if strings.HasPrefix(rawJSON, CryptoPrefix) {
					rawJSON = ""
				}
				canonArea := CanonicalAreaName(area)
				if strings.EqualFold(area, "NETMAIL") || canonArea == "" {
					canonArea = "NETMAIL"
				}
				if !strings.EqualFold(canonArea, "NETMAIL") {
					wm := watermarks[canonArea]
					if wm <= 0 {
						wm = globalWM
					}
					if wm > 0 && (ts <= wm || (ts > 1000000000000 && ts <= wm*1000)) {
						continue
					}
				}

				isE2EBool := (isE2E == 1) || strings.EqualFold(area, "NETMAIL") || strings.EqualFold(canonArea, "NETMAIL")
				resolvedPeerPK := strings.ToLower(strings.TrimSpace(peerPK))
				if isE2EBool {
					if fromPK != "" && (myPK == "" || !strings.EqualFold(fromPK, myPK)) {
						resolvedPeerPK = strings.ToLower(fromPK)
					} else {
						if resolvedPeerPK == "" || (myPK != "" && strings.EqualFold(resolvedPeerPK, myPK)) {
							if cleanTo, err := crypto.ParseNostrAddress(toNick); err == nil && cleanTo != "" {
								resolvedPeerPK = strings.ToLower(cleanTo)
							} else if len(toNick) == 64 {
								resolvedPeerPK = strings.ToLower(toNick)
							} else if resolved := s.resolveNickToPubkeyLocked(profileName, toNick); resolved != "" {
								resolvedPeerPK = strings.ToLower(resolved)
							}
						}
					}
				}

				var msg models.Message
				if rawJSON != "" && json.Unmarshal([]byte(rawJSON), &msg) == nil && msg.ID != "" {
					if deliveryStatus != "" {
						msg.Status = deliveryStatus
					}
					if msg.Status == "" {
						msg.Status = "sent"
					}
					msg.RawEventJSON = ""
					if isE2EBool {
						msg.IsE2E = true
						msg.PeerPK = resolvedPeerPK
					} else {
						if msg.PeerPK == "" && peerPK != "" {
							msg.PeerPK = peerPK
						}
					}
					if msg.PeerNick == "" && peerNick != "" {
						msg.PeerNick = peerNick
					}
					if imagePath != "" {
						if msg.ImageAttachment == nil {
							msg.ImageAttachment = make(map[string]interface{})
						}
						msg.ImageAttachment["path"] = imagePath
					}
					if attName != "" && (msg.ImageAttachment == nil || msg.ImageAttachment["name"] == nil) {
						if msg.ImageAttachment == nil {
							msg.ImageAttachment = make(map[string]interface{})
						}
						msg.ImageAttachment["name"] = attName
					}
					res[canonArea] = append(res[canonArea], &msg)
				} else {
					st := deliveryStatus
					if st == "" {
						st = "sent"
					}
					var imgAtt map[string]interface{}
					if imagePath != "" || attName != "" {
						imgAtt = map[string]interface{}{}
						if imagePath != "" {
							imgAtt["path"] = imagePath
						}
						if attName != "" {
							imgAtt["name"] = attName
						}
					}
					res[canonArea] = append(res[canonArea], &models.Message{
						ID:              id,
						From:            fromNick,
						FromPK:          fromPK,
						To:              toNick,
						Subj:            subj,
						Body:            body,
						TS:              ts,
						DateStr:         models.FormatTimestamp(ts),
						IsE2E:           isE2EBool,
						PeerPK:          resolvedPeerPK,
						PeerNick:        peerNick,
						Status:          st,
						RawEventJSON:    "",
						ImageAttachment: imgAtt,
					})
				}
			}
		}
		return res
	}

	query := `
	SELECT id, area, from_nick, from_pk, COALESCE(to_nick, ''), COALESCE(subject, ''), body, ts, is_e2e, COALESCE(peer_pk, ''), COALESCE(peer_nick, ''), COALESCE(raw_event_json, ''), COALESCE(delivery_status, 'sent'), COALESCE(image_path, ''), COALESCE(attachment_name, '')
	FROM messages
	WHERE (profile_name = ? OR LOWER(profile_name) = LOWER(?) OR profile_name = '' OR profile_name IS NULL OR profile_name = 'default')
	ORDER BY sort_ts ASC, id ASC`

	rows, err := s.db.Query(query, profileName, profileName)
	if err != nil {
		return nil, err
	}
	res := scanMessages(rows)
	rows.Close()

	if len(res) == 0 {
		fallbackQuery := `
		SELECT id, area, from_nick, from_pk, COALESCE(to_nick, ''), COALESCE(subject, ''), body, ts, is_e2e, COALESCE(peer_pk, ''), COALESCE(peer_nick, ''), COALESCE(raw_event_json, ''), COALESCE(delivery_status, 'sent'), COALESCE(image_path, ''), COALESCE(attachment_name, '')
		FROM messages
		ORDER BY sort_ts ASC, id ASC`
		if fbRows, fbErr := s.db.Query(fallbackQuery); fbErr == nil {
			fbRes := scanMessages(fbRows)
			fbRows.Close()
			if len(fbRes) > 0 {
				return fbRes, nil
			}
		}
	}

	return res, nil
}

func (s *SQLiteDB) HasEchoMessagesFromAuthor(profileName, pubkeyHex string) bool {
	if s == nil || pubkeyHex == "" {
		return false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.db == nil {
		return false
	}

	cleanPK := strings.ToLower(pubkeyHex)
	var count int
	err := s.db.QueryRow(`
		SELECT COUNT(1) FROM messages 
		WHERE (profile_name = ? OR LOWER(profile_name) = LOWER(?)) AND area != 'NETMAIL' AND (from_pk = ? OR LOWER(from_pk) = ?)
		LIMIT 1`, profileName, profileName, cleanPK, cleanPK).Scan(&count)
	if err == nil && count > 0 {
		return true
	}
	// Fallback without profile_name filter
	err = s.db.QueryRow(`
		SELECT COUNT(1) FROM messages 
		WHERE area != 'NETMAIL' AND (from_pk = ? OR LOWER(from_pk) = ?)
		LIMIT 1`, cleanPK, cleanPK).Scan(&count)
	return err == nil && count > 0
}

func (s *SQLiteDB) GetLatestMessageTimestamp(profileName, area string) int64 {
	if s == nil {
		return 0
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.db == nil {
		return 0
	}

	var maxTS sql.NullInt64
	_ = s.db.QueryRow(`SELECT MAX(ts) FROM messages WHERE (profile_name = ? OR LOWER(profile_name) = LOWER(?)) AND area = ?`, profileName, profileName, area).Scan(&maxTS)
	if maxTS.Valid && maxTS.Int64 > 0 {
		return maxTS.Int64
	}
	_ = s.db.QueryRow(`SELECT MAX(ts) FROM messages WHERE area = ?`, area).Scan(&maxTS)
	if maxTS.Valid {
		return maxTS.Int64
	}
	return 0
}

func (s *SQLiteDB) GetLatestGlobalTimestamp(profileName string) int64 {
	if s == nil {
		return 0
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.db == nil {
		return 0
	}

	var maxTS sql.NullInt64
	_ = s.db.QueryRow(`SELECT MAX(ts) FROM messages WHERE (profile_name = ? OR LOWER(profile_name) = LOWER(?))`, profileName, profileName).Scan(&maxTS)
	if maxTS.Valid && maxTS.Int64 > 0 {
		return maxTS.Int64
	}
	_ = s.db.QueryRow(`SELECT MAX(ts) FROM messages`).Scan(&maxTS)
	if maxTS.Valid {
		return maxTS.Int64
	}
	return 0
}

func (s *SQLiteDB) DeleteMessage(profileName, messageID string) error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db == nil {
		return nil
	}

	_, err := s.db.Exec(`DELETE FROM messages WHERE (profile_name = ? OR LOWER(profile_name) = LOWER(?)) AND id = ?`, profileName, profileName, messageID)
	return err
}

func (s *SQLiteDB) DeleteMessages(profileName string, messageIDs []string) error {
	if s == nil || len(messageIDs) == 0 {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db == nil {
		return nil
	}

	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	stmt, err := tx.Prepare(`DELETE FROM messages WHERE (profile_name = ? OR LOWER(profile_name) = LOWER(?)) AND id = ?`)
	if err != nil {
		return err
	}
	defer stmt.Close()

	for _, mid := range messageIDs {
		if mid != "" {
			if _, err := stmt.Exec(profileName, profileName, mid); err != nil {
				return err
			}
		}
	}
	return tx.Commit()
}

func (s *SQLiteDB) DeleteChatMessages(profileName, peerPK string) error {
	if s == nil || peerPK == "" {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db == nil {
		return nil
	}

	cleanPK := strings.ToLower(strings.TrimSpace(peerPK))
	if strings.HasPrefix(cleanPK, "npub1") {
		if pkHex, err := crypto.ParseNostrAddress(cleanPK); err == nil && pkHex != "" {
			cleanPK = strings.ToLower(pkHex)
		}
	}

	myPK := s.getMyPubHexLocked(profileName)
	if len(cleanPK) != 64 {
		resolved := s.resolveNickToPubkeyLocked(profileName, cleanPK)
		if resolved != "" {
			cleanPK = strings.ToLower(resolved)
		}
	}

	conds := make([]string, 0)
	args := make([]interface{}, 0)

	if len(cleanPK) == 64 {
		if myPK != "" && strings.EqualFold(cleanPK, myPK) {
			conds = append(conds, "(LOWER(from_pk) = ? AND (LOWER(peer_pk) = ? OR LOWER(to_nick) = ?))")
			args = append(args, cleanPK, cleanPK, cleanPK)
		} else {
			conds = append(conds, "LOWER(from_pk) = ? OR LOWER(peer_pk) = ? OR LOWER(to_nick) = ?")
			args = append(args, cleanPK, cleanPK, cleanPK)

			if pkBytes, err := hex.DecodeString(cleanPK); err == nil && len(pkBytes) == 32 {
				if npub := crypto.GetNpub(pkBytes); npub != "" {
					conds = append(conds, "LOWER(to_nick) = ?")
					args = append(args, strings.ToLower(npub))
				}
			}

			aliasList := s.resolveAllPeerNickAliasesLocked(profileName, cleanPK)
			for _, al := range aliasList {
				alClean := strings.ToLower(strings.TrimSpace(al))
				if alClean != "" && !strings.EqualFold(alClean, profileName) {
					conds = append(conds, `(LOWER(peer_nick) = ? OR 
						((LOWER(to_nick) = ? OR LOWER(from_nick) = ?) AND (LOWER(from_pk) = ? OR LOWER(peer_pk) = ?)))`)
					args = append(args, alClean, alClean, alClean, cleanPK, cleanPK)
				}
			}
		}
	} else if cleanPK != "" && !strings.EqualFold(cleanPK, profileName) {
		conds = append(conds, "LOWER(peer_nick) = ?")
		args = append(args, cleanPK)
		if myPK != "" {
			conds = append(conds, "(LOWER(to_nick) = ? AND LOWER(from_pk) = ?)")
			args = append(args, cleanPK, myPK)
			conds = append(conds, "(LOWER(from_nick) = ? AND LOWER(from_pk) != ?)")
			args = append(args, cleanPK, myPK)
		} else {
			conds = append(conds, "LOWER(to_nick) = ? OR LOWER(from_nick) = ?")
			args = append(args, cleanPK, cleanPK)
		}
	}

	if len(conds) == 0 {
		return nil
	}

	query := fmt.Sprintf(`
		DELETE FROM messages 
		WHERE (profile_name = ? OR LOWER(profile_name) = LOWER(?) OR profile_name = '' OR profile_name = 'default') 
		  AND (is_e2e = 1 OR UPPER(area) = 'NETMAIL') 
		  AND (%s)`, strings.Join(conds, " OR "))

	fullArgs := append([]interface{}{profileName, profileName}, args...)
	_, err := s.db.Exec(query, fullArgs...)
	return err
}

func (s *SQLiteDB) ClearAllChatHistory(profileName string) error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db == nil {
		return nil
	}
	_, err := s.db.Exec(`
		DELETE FROM messages 
		WHERE (profile_name = ? OR LOWER(profile_name) = LOWER(?) OR profile_name = '' OR profile_name = 'default') 
		  AND (is_e2e = 1 OR UPPER(area) = 'NETMAIL')`,
		profileName, profileName)
	return err
}

func (s *SQLiteDB) LoadChatMessages(profileName, peerPK string, limit int) ([]*models.Message, error) {
	if s == nil || peerPK == "" {
		return nil, nil
	}
	s.mu.RLock()
	if s.db == nil {
		s.mu.RUnlock()
		return nil, nil
	}

	if limit <= 0 {
		limit = 1000
	}

	cleanPK := strings.ToLower(strings.TrimSpace(peerPK))
	if strings.HasPrefix(cleanPK, "npub1") {
		if pkHex, err := crypto.ParseNostrAddress(cleanPK); err == nil && pkHex != "" {
			cleanPK = strings.ToLower(pkHex)
		}
	}

	var peerNick string
	if len(cleanPK) != 64 && !strings.HasPrefix(cleanPK, "npub1") {
		resolvedPK := s.resolveNickToPubkeyLocked(profileName, cleanPK)
		if resolvedPK == "" {
			_ = s.db.QueryRow(`SELECT pubkey FROM peers WHERE LOWER(nick) = ? LIMIT 1`, cleanPK).Scan(&resolvedPK)
		}
		if resolvedPK == "" {
			_ = s.db.QueryRow(`
				SELECT COALESCE(
					NULLIF(peer_pk, ''),
					CASE WHEN LOWER(from_nick) = ? THEN NULLIF(from_pk, '') ELSE NULLIF(peer_pk, '') END
				)
				FROM messages
				WHERE (LOWER(from_nick) = ? OR LOWER(to_nick) = ? OR LOWER(peer_nick) = ?)
				  AND length(COALESCE(NULLIF(peer_pk, ''), NULLIF(from_pk, ''))) = 64
				ORDER BY sort_ts DESC, id DESC LIMIT 1
			`, cleanPK, cleanPK, cleanPK, cleanPK).Scan(&resolvedPK)
		}
		if resolvedPK != "" {
			peerNick = cleanPK
			cleanPK = strings.ToLower(resolvedPK)
		} else {
			peerNick = cleanPK
			cleanPK = ""
		}
	}

	myPK := s.getMyPubHexLocked(profileName)
	myNick := s.getMyNickLocked(profileName)
	cleanProf := strings.ToLower(strings.TrimSpace(profileName))

	aliasList := s.resolveAllPeerNickAliasesLocked(profileName, cleanPK)
	if peerNick != "" {
		aliasMap := make(map[string]bool)
		for _, a := range aliasList {
			aliasMap[a] = true
		}
		reDisambig := regexp.MustCompile(`\s*\([0-9a-fA-F]+\)$`)
		cleanN := strings.ToLower(strings.TrimSpace(peerNick))
		if cleanN != "" && len(cleanN) != 64 && !strings.HasPrefix(cleanN, "npub1") && (len(cleanPK) < 8 || cleanN != cleanPK[:8]) && cleanN != cleanPK &&
			(myPK == "" || cleanN != myPK) && (len(myPK) < 8 || cleanN != myPK[:8]) &&
			(myNick == "" || cleanN != myNick) && (cleanProf == "" || cleanN != cleanProf) {
			aliasMap[cleanN] = true
			base := strings.ToLower(strings.TrimSpace(reDisambig.ReplaceAllString(cleanN, "")))
			if base != "" && len(base) != 64 && !strings.HasPrefix(base, "npub1") && (len(cleanPK) < 8 || base != cleanPK[:8]) && base != cleanPK &&
				(myPK == "" || base != myPK) && (len(myPK) < 8 || base != myPK[:8]) &&
				(myNick == "" || base != myNick) && (cleanProf == "" || base != cleanProf) {
				aliasMap[base] = true
			}
		}
		aliasList = make([]string, 0, len(aliasMap))
		for a := range aliasMap {
			aliasList = append(aliasList, a)
		}
		sort.Strings(aliasList)
	}

	scanChatRows := func(rows *sql.Rows) []*models.Message {
		return s.scanChatRowsForPeer(rows, cleanPK)
	}

	var conditions []string
	var args []interface{}

	if cleanPK != "" {
		// 1. Incoming messages from peer OR outgoing messages sent to peer
		conditions = append(conditions, "(LOWER(from_pk) = ? OR LOWER(peer_pk) = ? OR LOWER(to_nick) = ?)")
		args = append(args, cleanPK, cleanPK, cleanPK)
		if myPK != "" {
			conditions = append(conditions, "(LOWER(from_pk) = ? AND (LOWER(to_nick) = ? OR LOWER(peer_pk) = ?))")
			args = append(args, myPK, cleanPK, cleanPK)
		}
	}
	for _, alias := range aliasList {
		if alias != "" {
			if cleanPK != "" {
				if myPK != "" {
					conditions = append(conditions, "((LOWER(from_pk) = ? AND (LOWER(to_nick) = ? OR LOWER(peer_nick) = ?)) OR (LOWER(from_pk) = ? AND (LOWER(from_nick) = ? OR LOWER(peer_nick) = ?)))")
					args = append(args, myPK, alias, alias, cleanPK, alias, alias)
				} else {
					conditions = append(conditions, "(LOWER(from_pk) = ? AND (LOWER(from_nick) = ? OR LOWER(to_nick) = ? OR LOWER(peer_nick) = ?))")
					args = append(args, cleanPK, alias, alias, alias)
				}
			} else {
				if myPK != "" {
					conditions = append(conditions, "((LOWER(from_pk) = ? AND LOWER(to_nick) = ?) OR (LOWER(from_pk) != ? AND (LOWER(from_nick) = ? OR LOWER(peer_nick) = ?)))")
					args = append(args, myPK, alias, myPK, alias, alias)
				} else {
					conditions = append(conditions, "(LOWER(to_nick) = ? OR LOWER(from_nick) = ? OR LOWER(peer_nick) = ?)")
					args = append(args, alias, alias, alias)
				}
			}
		}
	}
	if len(conditions) == 0 {
		target := strings.ToLower(strings.TrimSpace(peerPK))
		if myPK != "" {
			conditions = append(conditions, "(LOWER(peer_pk) = ? OR (LOWER(from_pk) = ? AND LOWER(to_nick) = ?) OR (LOWER(from_pk) != ? AND (LOWER(from_nick) = ? OR LOWER(peer_nick) = ?)))")
			args = append(args, target, myPK, target, myPK, target, target)
		} else {
			conditions = append(conditions, "(LOWER(peer_pk) = ? OR LOWER(from_pk) = ? OR LOWER(to_nick) = ? OR LOWER(from_nick) = ? OR LOWER(peer_nick) = ?)")
			args = append(args, target, target, target, target, target)
		}
	}

	query := fmt.Sprintf(`
	SELECT id, area, from_nick, from_pk, COALESCE(to_nick, ''), COALESCE(subject, ''), body, ts, is_e2e, COALESCE(peer_pk, ''), COALESCE(peer_nick, ''), COALESCE(raw_event_json, ''), COALESCE(delivery_status, 'sent'), COALESCE(image_path, ''), COALESCE(attachment_name, '')
	FROM (
		SELECT id, area, from_nick, from_pk, to_nick, subject, body, ts, sort_ts, is_e2e, peer_pk, peer_nick, raw_event_json, delivery_status, image_path, attachment_name
		FROM messages
		WHERE (is_e2e = 1 OR UPPER(area) = 'NETMAIL')
		  AND (%s)
		ORDER BY sort_ts DESC, id DESC
		LIMIT ?
	)
	ORDER BY sort_ts ASC, id ASC`, strings.Join(conditions, " OR "))
	args = append(args, limit)

	rows, err := s.db.Query(query, args...)
	if err != nil {
		s.mu.RUnlock()
		return nil, err
	}
	result := scanChatRows(rows)
	rows.Close()
	s.mu.RUnlock()


	seenIDs := make(map[string]bool)
	var merged []*models.Message
	for _, m := range result {
		if m == nil {
			continue
		}
		if m.ID != "" && seenIDs[m.ID] {
			continue
		}
		isDup := false
		for _, prev := range merged {
			if prev.ID == m.ID && m.ID != "" {
				isDup = true
				break
			}
			isTransferMsg := (prev.Type == "📁 P2P FILE" || m.Type == "📁 P2P FILE" || strings.HasPrefix(prev.ID, "file_sess_") || strings.HasPrefix(m.ID, "file_sess_"))
			if isTransferMsg {
				continue
			}
			sameAuthor := (prev.FromPK != "" && strings.EqualFold(prev.FromPK, m.FromPK)) || (prev.From != "" && strings.EqualFold(prev.From, m.From))
			diff := prev.TS - m.TS
			if diff < 0 {
				diff = -diff
			}
			isPendingMatch := ((strings.HasPrefix(prev.ID, "pending_") || strings.HasPrefix(prev.ID, "eph_sent_")) && !strings.HasPrefix(m.ID, "pending_") && !strings.HasPrefix(m.ID, "eph_sent_") && m.ID != "") ||
				((strings.HasPrefix(m.ID, "pending_") || strings.HasPrefix(m.ID, "eph_sent_")) && !strings.HasPrefix(prev.ID, "pending_") && !strings.HasPrefix(prev.ID, "eph_sent_") && prev.ID != "") ||
				(prev.ID == "" || m.ID == "")
			if isPendingMatch && sameAuthor && diff <= 30 && prev.Body == m.Body && m.Body != "" {
				isDup = true
				break
			}
		}
		if isDup {
			continue
		}
		if m.ID != "" {
			seenIDs[m.ID] = true
		}
		merged = append(merged, m)
	}

	sort.SliceStable(merged, func(i, j int) bool {
		if merged[i].TS != merged[j].TS {
			return merged[i].TS < merged[j].TS
		}
		return merged[i].ID < merged[j].ID
	})

	if len(merged) > limit {
		merged = merged[len(merged)-limit:]
	}

	return merged, nil
}

func (s *SQLiteDB) resolveAllPeerNickAliasesLocked(profileName, cleanPK string) []string {
	aliasMap := make(map[string]bool)
	reDisambig := regexp.MustCompile(`\s*\([0-9a-fA-F]+\)$`)

	myPK := s.getMyPubHexLocked(profileName)
	myNick := s.getMyNickLocked(profileName)
	cleanProf := strings.ToLower(strings.TrimSpace(profileName))

	addAlias := func(raw string) {
		trimmed := strings.ToLower(strings.TrimSpace(raw))
		if trimmed == "" || trimmed == "all" || len(trimmed) == 64 || strings.HasPrefix(trimmed, "npub1") ||
			(len(cleanPK) >= 8 && trimmed == cleanPK[:8]) || trimmed == cleanPK ||
			(myPK != "" && trimmed == myPK) || (len(myPK) >= 8 && trimmed == myPK[:8]) ||
			(myNick != "" && trimmed == myNick) || (cleanProf != "" && trimmed == cleanProf) {
			return
		}
		aliasMap[trimmed] = true
		base := strings.ToLower(strings.TrimSpace(reDisambig.ReplaceAllString(trimmed, "")))
		if base != "" && base != "all" && len(base) != 64 && !strings.HasPrefix(base, "npub1") &&
			(len(cleanPK) < 8 || base != cleanPK[:8]) && base != cleanPK &&
			(myPK == "" || base != myPK) && (len(myPK) < 8 || base != myPK[:8]) &&
			(myNick == "" || base != myNick) && (cleanProf == "" || base != cleanProf) {
			aliasMap[base] = true
		}
	}

	if len(cleanPK) == 64 {
		if npub, err := crypto.HexToNpub(cleanPK); err == nil && npub != "" {
			aliasMap[strings.ToLower(npub)] = true
		}
		if rows, err := s.db.Query(`SELECT nick FROM peers WHERE pubkey = ? AND length(nick) != 64 AND nick NOT LIKE 'npub1%'`, cleanPK); err == nil {
			for rows.Next() {
				var n string
				if rows.Scan(&n) == nil {
					addAlias(n)
				}
			}
			rows.Close()
		}
		if rows, err := s.db.Query(`
			SELECT DISTINCT from_nick FROM messages WHERE LOWER(from_pk) = ? AND length(from_nick) != 64 AND from_nick NOT LIKE 'npub1%'
			UNION
			SELECT DISTINCT to_nick FROM messages WHERE LOWER(peer_pk) = ? AND (LOWER(from_pk) = ? OR from_pk = '') AND length(to_nick) != 64 AND to_nick NOT LIKE 'npub1%' AND UPPER(to_nick) != 'ALL'
			UNION
			SELECT DISTINCT peer_nick FROM messages WHERE (LOWER(peer_pk) = ? OR LOWER(from_pk) = ?) AND length(peer_nick) != 64 AND peer_nick NOT LIKE 'npub1%'
		`, cleanPK, cleanPK, myPK, cleanPK, cleanPK); err == nil {
			for rows.Next() {
				var n string
				if rows.Scan(&n) == nil {
					addAlias(n)
				}
			}
			rows.Close()
		}
	}

	var res []string
	for a := range aliasMap {
		res = append(res, a)
	}
	sort.Strings(res)
	return res
}

func (s *SQLiteDB) scanChatRowsForPeer(rows *sql.Rows, cleanPK string) []*models.Message {
	var result []*models.Message
	for rows.Next() {
		var id, a, fromNick, fromPK, toNick, subj, body, rowPeerPK, rowPeerNick, rawJSON, deliveryStatus, imagePath, attName string
		var ts int64
		var isE2E int
		if err := rows.Scan(&id, &a, &fromNick, &fromPK, &toNick, &subj, &body, &ts, &isE2E, &rowPeerPK, &rowPeerNick, &rawJSON, &deliveryStatus, &imagePath, &attName); err == nil {
			subj = s.decrypt(subj)
			body = s.decrypt(body)
			rawJSON = s.decrypt(rawJSON)
			if strings.HasPrefix(body, CryptoPrefix) {
				continue
			}
			if strings.HasPrefix(subj, CryptoPrefix) {
				subj = ""
			}
			if strings.HasPrefix(rawJSON, CryptoPrefix) {
				rawJSON = ""
			}
			var msg models.Message
			if rawJSON != "" && json.Unmarshal([]byte(rawJSON), &msg) == nil && msg.ID != "" {
				msg.ID = id
				if deliveryStatus != "" {
					msg.Status = deliveryStatus
				}
				if msg.Status == "" {
					msg.Status = "sent"
				}
				msg.RawEventJSON = ""
				msg.IsE2E = true
				if cleanPK != "" && len(cleanPK) == 64 {
					msg.PeerPK = cleanPK
				} else if (msg.PeerPK == "" || strings.EqualFold(msg.PeerPK, fromPK)) && len(rowPeerPK) == 64 {
					msg.PeerPK = rowPeerPK
				}
				if msg.PeerNick == "" && rowPeerNick != "" {
					msg.PeerNick = rowPeerNick
				}
				if imagePath != "" {
					if msg.ImageAttachment == nil {
						msg.ImageAttachment = make(map[string]interface{})
					}
					msg.ImageAttachment["path"] = imagePath
				}
				if attName != "" && (msg.ImageAttachment == nil || msg.ImageAttachment["name"] == nil) {
					if msg.ImageAttachment == nil {
						msg.ImageAttachment = make(map[string]interface{})
					}
					msg.ImageAttachment["name"] = attName
				}
				if strings.HasPrefix(strings.TrimSpace(msg.Body), "{") && strings.Contains(msg.Body, "p2p_chat") {
					var pData map[string]interface{}
					if json.Unmarshal([]byte(msg.Body), &pData) == nil {
						if txt, ok := pData["text"].(string); ok && txt != "" {
							msg.Body = txt
						}
					}
				}
				result = append(result, &msg)
			} else {
				st := deliveryStatus
				if st == "" {
					st = "sent"
				}
				var imgAtt map[string]interface{}
				if imagePath != "" || attName != "" {
					imgAtt = map[string]interface{}{}
					if imagePath != "" {
						imgAtt["path"] = imagePath
					}
					if attName != "" {
						imgAtt["name"] = attName
					}
				}
				finalPeerPK := rowPeerPK
				if cleanPK != "" && len(cleanPK) == 64 {
					finalPeerPK = cleanPK
				} else if (finalPeerPK == "" || strings.EqualFold(finalPeerPK, fromPK)) && len(rowPeerPK) == 64 {
					finalPeerPK = rowPeerPK
				}
				displayBody := body
				if strings.HasPrefix(strings.TrimSpace(displayBody), "{") && strings.Contains(displayBody, "p2p_chat") {
					var pData map[string]interface{}
					if json.Unmarshal([]byte(displayBody), &pData) == nil {
						if txt, ok := pData["text"].(string); ok && txt != "" {
							displayBody = txt
						}
					}
				}
				result = append(result, &models.Message{
					ID:              id,
					From:            fromNick,
					FromPK:          fromPK,
					To:              toNick,
					Subj:            subj,
					Body:            displayBody,
					TS:              ts,
					DateStr:         models.FormatTimestamp(ts),
					IsE2E:           true,
					PeerPK:          finalPeerPK,
					PeerNick:        rowPeerNick,
					Status:          st,
					RawEventJSON:    "",
					ImageAttachment: imgAtt,
				})
			}
		}
	}
	return result
}

func (s *SQLiteDB) HasChatWithPeer(profileName, peerPK string) bool {
	if s == nil || peerPK == "" {
		return false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.hasChatWithPeerLocked(profileName, peerPK)
}

func (s *SQLiteDB) hasChatWithPeerLocked(profileName, peerPK string) bool {
	if s == nil || s.db == nil || peerPK == "" {
		return false
	}
	cleanPK := strings.ToLower(strings.TrimSpace(peerPK))
	if strings.HasPrefix(cleanPK, "npub1") {
		if pkHex, err := crypto.ParseNostrAddress(cleanPK); err == nil && pkHex != "" {
			cleanPK = strings.ToLower(pkHex)
		}
	}

	var peerNick string
	if len(cleanPK) != 64 && !strings.HasPrefix(cleanPK, "npub1") {
		var resolvedPK string
		_ = s.db.QueryRow(`SELECT pubkey FROM peers WHERE LOWER(nick) = ? AND length(pubkey) = 64 LIMIT 1`, cleanPK).Scan(&resolvedPK)
		if resolvedPK == "" {
			_ = s.db.QueryRow(`SELECT COALESCE(NULLIF(from_pk, ''), NULLIF(peer_pk, '')) FROM messages WHERE (LOWER(from_nick) = ? OR LOWER(to_nick) = ? OR LOWER(peer_nick) = ?) AND length(COALESCE(NULLIF(from_pk, ''), NULLIF(peer_pk, ''))) = 64 ORDER BY sort_ts DESC, id DESC LIMIT 1`, cleanPK, cleanPK, cleanPK).Scan(&resolvedPK)
		}
		if resolvedPK != "" {
			peerNick = cleanPK
			cleanPK = strings.ToLower(resolvedPK)
		} else {
			peerNick = cleanPK
			cleanPK = ""
		}
	}

	aliasList := s.resolveAllPeerNickAliasesLocked(profileName, cleanPK)
	if peerNick != "" {
		aliasMap := make(map[string]bool)
		for _, a := range aliasList {
			aliasMap[a] = true
		}
		reDisambig := regexp.MustCompile(`\s*\([0-9a-fA-F]+\)$`)
		cleanN := strings.ToLower(strings.TrimSpace(peerNick))
		if cleanN != "" && len(cleanN) != 64 && !strings.HasPrefix(cleanN, "npub1") && (len(cleanPK) < 8 || cleanN != cleanPK[:8]) && cleanN != cleanPK {
			aliasMap[cleanN] = true
			base := strings.ToLower(strings.TrimSpace(reDisambig.ReplaceAllString(cleanN, "")))
			if base != "" && len(base) != 64 && !strings.HasPrefix(base, "npub1") && (len(cleanPK) < 8 || base != cleanPK[:8]) && base != cleanPK {
				aliasMap[base] = true
			}
		}
		aliasList = make([]string, 0, len(aliasMap))
		for a := range aliasMap {
			aliasList = append(aliasList, a)
		}
		sort.Strings(aliasList)
	}

	// 1. Identify peer target identifiers (PK hex, npub, nicknames, aliases)
	peerTargetMap := make(map[string]bool)
	if cleanPK != "" {
		peerTargetMap[cleanPK] = true
		if b, err := hex.DecodeString(cleanPK); err == nil {
			if npub := crypto.GetNpub(b); npub != "" {
				peerTargetMap[strings.ToLower(npub)] = true
			}
		}
	}
	if peerNick != "" {
		peerTargetMap[strings.ToLower(peerNick)] = true
	}
	for _, a := range aliasList {
		if a != "" {
			peerTargetMap[strings.ToLower(a)] = true
		}
	}
	if len(peerTargetMap) == 0 {
		peerTargetMap[strings.ToLower(strings.TrimSpace(peerPK))] = true
	}

	var peerPlaceholders []string
	var peerArgs []interface{}
	for target := range peerTargetMap {
		peerPlaceholders = append(peerPlaceholders, "?")
		peerArgs = append(peerArgs, target)
	}
	peerInClause := strings.Join(peerPlaceholders, ", ")

	// 2. Identify the subscriber's identifiers (myPK, myNick, profileName)
	myPK := s.getMyPubHexLocked(profileName)
	myNick := s.getMyNickLocked(profileName)
	if myNick == "" {
		myNick = strings.ToLower(strings.TrimSpace(profileName))
	}
	subNick := strings.ToLower(strings.TrimSpace(profileName))

	// Correspondence requirement: The subscriber must have participated in sending messages to this peer,
	// OR there must be mutual dialogue.
	// An unsolicited 1-way incoming message from a bot / stranger without any subscriber reply does NOT count as correspondence.
	queryUserSent := fmt.Sprintf(`
		SELECT 1 FROM messages
		WHERE (is_e2e = 1 OR UPPER(area) = 'NETMAIL')
		  AND (
		    (LOWER(from_pk) = ? AND ? != '') OR
		    (LOWER(from_nick) = ? AND ? != '') OR
		    (LOWER(from_nick) = ? AND ? != '')
		  )
		  AND (
		    LOWER(to_nick) IN (%s) OR
		    LOWER(peer_pk) IN (%s) OR
		    LOWER(peer_nick) IN (%s)
		  )
		LIMIT 1`, peerInClause, peerInClause, peerInClause)

	var userSentArgs []interface{}
	userSentArgs = append(userSentArgs, myPK, myPK, subNick, subNick, myNick, myNick)
	userSentArgs = append(userSentArgs, peerArgs...)
	userSentArgs = append(userSentArgs, peerArgs...)
	userSentArgs = append(userSentArgs, peerArgs...)

	var dummy int
	return s.db.QueryRow(queryUserSent, userSentArgs...).Scan(&dummy) == nil
}

// DBChatDialogItem represents a lightweight summary of an active peer conversation loaded from SQLite.
type DBChatDialogItem struct {
	PeerPK      string
	PeerNick    string
	PeerNpub    string
	LastMessage string
	LastTS      int64
	UnreadCount int
}

// LoadRecentChatDialogs reads the most recent message per conversation thread directly from SQLite messages.
func (s *SQLiteDB) LoadRecentChatDialogs(profileName string) ([]*DBChatDialogItem, error) {
	if s == nil {
		return nil, nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.db == nil {
		return nil, nil
	}

	myPK := s.getMyPubHexLocked(profileName)

	var query string
	var rows *sql.Rows
	var err error
	if profileName != "" {
		query = `
			SELECT id, from_nick, from_pk, COALESCE(to_nick, ''), body, ts,
			       COALESCE(peer_pk, ''), COALESCE(peer_nick, '')
			FROM messages
			WHERE (profile_name = ? OR LOWER(profile_name) = LOWER(?) OR profile_name = '' OR profile_name = 'default')
			  AND (is_e2e = 1 OR UPPER(area) = 'NETMAIL')
			ORDER BY sort_ts DESC, id DESC
		`
		rows, err = s.db.Query(query, profileName, profileName)
	} else {
		query = `
			SELECT id, from_nick, from_pk, COALESCE(to_nick, ''), body, ts,
			       COALESCE(peer_pk, ''), COALESCE(peer_nick, '')
			FROM messages
			WHERE (is_e2e = 1 OR UPPER(area) = 'NETMAIL')
			ORDER BY sort_ts DESC, id DESC
		`
		rows, err = s.db.Query(query)
	}
	if err != nil {
		return nil, err
	}
	type rawMsgRow struct {
		id, fromNick, fromPK, toNick, encBody, rowPeerPK, rowPeerNick string
		ts                                                            int64
	}
	var rawRows []rawMsgRow
	for rows.Next() {
		var r rawMsgRow
		if err := rows.Scan(&r.id, &r.fromNick, &r.fromPK, &r.toNick, &r.encBody, &r.ts, &r.rowPeerPK, &r.rowPeerNick); err == nil {
			rawRows = append(rawRows, r)
		}
	}
	_ = rows.Close()

	readIDs := make(map[string]bool)
	if rRows, err := s.db.Query(`SELECT event_id FROM read_events WHERE profile_name = ? OR LOWER(profile_name) = LOWER(?)`, profileName, profileName); err == nil {
		for rRows.Next() {
			var eid string
			if rRows.Scan(&eid) == nil && eid != "" {
				readIDs[eid] = true
			}
		}
		_ = rRows.Close()
	}

	dialogsMap := make(map[string]*DBChatDialogItem)
	var orderedPKs []string

	for _, r := range rawRows {
		id, fromNick, fromPK, toNick, encBody, rowPeerPK, rowPeerNick := r.id, r.fromNick, r.fromPK, r.toNick, r.encBody, r.rowPeerPK, r.rowPeerNick
		ts := r.ts
		peerPK := rowPeerPK
		peerNick := rowPeerNick
		isFromMe := (myPK != "" && strings.EqualFold(fromPK, myPK))

		if !isFromMe && fromPK != "" {
			peerPK = fromPK
			if peerNick == "" {
				peerNick = fromNick
			}
		} else if peerPK == "" || (myPK != "" && strings.EqualFold(peerPK, myPK)) {
			if len(toNick) == 64 {
				peerPK = strings.ToLower(toNick)
			} else if cleanPK, err := crypto.ParseNostrAddress(toNick); err == nil && cleanPK != "" {
				peerPK = strings.ToLower(cleanPK)
			} else if resolved := s.resolveNickToPubkeyLocked(profileName, toNick); resolved != "" {
				peerPK = strings.ToLower(resolved)
			}
			if peerNick == "" && toNick != "" {
				peerNick = toNick
			}
		}

		if peerPK == "" || (myPK != "" && strings.EqualFold(peerPK, myPK)) {
			continue
		}

		lowerPK := strings.ToLower(peerPK)
		item, exists := dialogsMap[lowerPK]
		if !exists {
			plainBody := s.decrypt(encBody)
			if strings.HasPrefix(strings.TrimSpace(plainBody), "{") && strings.Contains(plainBody, "p2p_chat") {
				var pData map[string]interface{}
				if json.Unmarshal([]byte(plainBody), &pData) == nil {
					if txt, ok := pData["text"].(string); ok && txt != "" {
						plainBody = txt
					} else if imgName, ok := pData["image_name"].(string); ok && imgName != "" {
						plainBody = fmt.Sprintf("📎 %s", imgName)
					}
				}
			}

			if peerNick == "" || len(peerNick) == 64 || strings.HasPrefix(peerNick, "npub1") {
				var n string
				_ = s.db.QueryRow(`SELECT nick FROM peers WHERE pubkey = ? AND length(nick) != 64 LIMIT 1`, lowerPK).Scan(&n)
				if n != "" {
					peerNick = n
				}
			}

			var npub string
			if np, err := crypto.HexToNpub(lowerPK); err == nil {
				npub = np
			}

			item = &DBChatDialogItem{
				PeerPK:      lowerPK,
				PeerNick:    peerNick,
				PeerNpub:    npub,
				LastMessage: plainBody,
				LastTS:      ts,
			}
			dialogsMap[lowerPK] = item
			orderedPKs = append(orderedPKs, lowerPK)
		}

		if !isFromMe && id != "" && !readIDs[id] {
			item.UnreadCount++
		}
	}

	var result []*DBChatDialogItem
	for _, pk := range orderedPKs {
		result = append(result, dialogsMap[pk])
	}
	return result, nil
}

// ResolveNickToPubkey finds a 64-hex pubkey for a given nickname from peers or messages tables in SQLite.
func (s *SQLiteDB) ResolveNickToPubkey(profileName, nick string) string {
	if s == nil || nick == "" {
		return ""
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.resolveNickToPubkeyLocked(profileName, nick)
}

func (s *SQLiteDB) resolveNickToPubkeyLocked(profileName, nick string) string {
	if s.db == nil || nick == "" {
		return ""
	}

	clean := strings.TrimSpace(nick)
	var suffix string
	if idx := strings.Index(clean, "("); idx > 0 {
		suffix = strings.Trim(clean[idx:], "() ")
		clean = strings.TrimSpace(clean[:idx])
	}
	if clean == "" || len(clean) == 64 || strings.HasPrefix(clean, "npub1") {
		return ""
	}

	myPK := s.getMyPubHexLocked(profileName)

	var pubkey string
	// 1. Try peers table with profile_name (excluding myPK)
	queryPeers := `
		SELECT pubkey FROM peers 
		WHERE (profile_name = ? OR LOWER(profile_name) = LOWER(?) OR profile_name = '') 
		  AND (LOWER(nick) = LOWER(?) OR LOWER(nick) LIKE LOWER(?)) 
		  AND length(pubkey) = 64
		  AND LOWER(pubkey) != ?
	`
	argsPeers := []interface{}{profileName, profileName, clean, clean + " (%", myPK}
	if suffix != "" {
		queryPeers += ` AND LOWER(pubkey) LIKE ?`
		argsPeers = append(argsPeers, strings.ToLower(suffix)+"%")
	}
	queryPeers += ` ORDER BY last_seen_at DESC LIMIT 1`
	_ = s.db.QueryRow(queryPeers, argsPeers...).Scan(&pubkey)
	if pubkey != "" {
		return strings.ToLower(pubkey)
	}

	// 2. Try peers table without profile_name (excluding myPK)
	queryPeersAll := `
		SELECT pubkey FROM peers 
		WHERE (LOWER(nick) = LOWER(?) OR LOWER(nick) LIKE LOWER(?)) 
		  AND length(pubkey) = 64
		  AND LOWER(pubkey) != ?
	`
	argsPeersAll := []interface{}{clean, clean + " (%", myPK}
	if suffix != "" {
		queryPeersAll += ` AND LOWER(pubkey) LIKE ?`
		argsPeersAll = append(argsPeersAll, strings.ToLower(suffix)+"%")
	}
	queryPeersAll += ` ORDER BY last_seen_at DESC LIMIT 1`
	_ = s.db.QueryRow(queryPeersAll, argsPeersAll...).Scan(&pubkey)
	if pubkey != "" {
		return strings.ToLower(pubkey)
	}

	// 3. Try messages table (e2e or netmail) with intelligent CASE resolution:
	// - If from_nick = clean and from_pk != myPK -> from_pk
	// - If peer_nick = clean and peer_pk != '' and peer_pk != myPK -> peer_pk
	// - If to_nick = clean and peer_pk != '' and peer_pk != myPK -> peer_pk
	queryMsg := `
		SELECT CASE
			WHEN LOWER(from_nick) = LOWER(?) AND LOWER(from_pk) != LOWER(?) THEN from_pk
			WHEN LOWER(peer_nick) = LOWER(?) AND LOWER(peer_pk) != LOWER(?) AND peer_pk != '' THEN peer_pk
			WHEN LOWER(to_nick) = LOWER(?) AND LOWER(peer_pk) != LOWER(?) AND peer_pk != '' THEN peer_pk
			ELSE NULL
		END as resolved_pk
		FROM messages
		WHERE (is_e2e = 1 OR UPPER(area) = 'NETMAIL')
		  AND (LOWER(to_nick) = LOWER(?) OR LOWER(from_nick) = LOWER(?) OR LOWER(peer_nick) = LOWER(?))
		  AND (
			(LOWER(from_nick) = LOWER(?) AND LOWER(from_pk) != LOWER(?)) OR
			(LOWER(peer_nick) = LOWER(?) AND LOWER(peer_pk) != LOWER(?) AND peer_pk != '') OR
			(LOWER(to_nick) = LOWER(?) AND LOWER(peer_pk) != LOWER(?) AND peer_pk != '')
		  )
	`
	argsMsg := []interface{}{
		clean, myPK,
		clean, myPK,
		clean, myPK,
		clean, clean, clean,
		clean, myPK,
		clean, myPK,
		clean, myPK,
	}
	if suffix != "" {
		queryMsg += ` AND (LOWER(from_pk) LIKE ? OR LOWER(peer_pk) LIKE ?)`
		argsMsg = append(argsMsg, strings.ToLower(suffix)+"%", strings.ToLower(suffix)+"%")
	}
	queryMsg += ` ORDER BY sort_ts DESC, id DESC LIMIT 1`
	_ = s.db.QueryRow(queryMsg, argsMsg...).Scan(&pubkey)
	if pubkey != "" {
		return strings.ToLower(pubkey)
	}

	return ""
}

// PurgeOldMessages deletes messages older than cutoffTS (now - olderThanSec).
// If area is specified, deletes only from that area. If area is empty, deletes from all areas EXCEPT "NETMAIL" (Netmail is protected).
// If keepOwn is true and myPK is non-empty, messages authored by myPK (from_pk == myPK) are never deleted.
// After deletion, executes VACUUM to compact the database file and reclaim disk space.
func (s *SQLiteDB) PurgeOldMessages(profileName string, area string, olderThanSec int64, keepOwn bool, myPK string) (int64, error) {
	if s == nil {
		return 0, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db == nil {
		return 0, nil
	}

	cutoffTS := time.Now().Unix() - olderThanSec

	// In dedicated per-profile SQLite, purge applies to all conference messages in this DB
	query := `DELETE FROM messages WHERE (ts <= ? OR (ts > 1000000000000 AND ts <= ? * 1000))`
	args := []interface{}{cutoffTS, cutoffTS}

	if area != "" {
		canonArea := CanonicalAreaName(area)
		legacyArea := strings.ReplaceAll(canonArea, ".", "..")
		query += ` AND (area = ? OR area = ? OR area = ? OR LOWER(area) = LOWER(?) OR area = ?)`
		args = append(args, canonArea, area, strings.ToUpper(area), strings.ToLower(canonArea), legacyArea)
	} else {
		// Mass purge never deletes private Netmail!
		query += ` AND UPPER(area) != 'NETMAIL'`
	}

	if keepOwn && myPK != "" {
		cleanMyPK := strings.ToLower(myPK)
		query += ` AND LOWER(from_pk) != ?`
		args = append(args, cleanMyPK)
	}

	// 1. Collect all message IDs being purged so we can mark them as deleted and seen permanently
	selectQuery := strings.Replace(query, "DELETE FROM messages", "SELECT id FROM messages", 1)
	var purgedIDs []string
	if rows, err := s.db.Query(selectQuery, args...); err == nil {
		for rows.Next() {
			var eid string
			if err := rows.Scan(&eid); err == nil && eid != "" {
				purgedIDs = append(purgedIDs, eid)
			}
		}
		rows.Close()
	}

	res, err := s.db.Exec(query, args...)
	if err != nil {
		return 0, err
	}

	rowsDeleted, _ := res.RowsAffected()

	now := time.Now().Unix()

	// 2. Mark purged message IDs permanently in deleted_events (tombstones) and seen_events
	for _, eid := range purgedIDs {
		_, _ = s.db.Exec(`INSERT OR IGNORE INTO deleted_events (profile_name, event_id, reason, deleted_at) VALUES (?, ?, 'purged', ?)`, profileName, eid, now)
		_, _ = s.db.Exec(`INSERT OR IGNORE INTO seen_events (profile_name, event_id, seen_at) VALUES (?, ?, ?)`, profileName, eid, now)
	}

	if rowsDeleted > 0 {
		// Run VACUUM to compact SQLite file and reclaim disk space
		_, _ = s.db.Exec("VACUUM")
	}

	// 3. Always record purged_before_ts watermark AND sync_state so future relay queries only start from cutoffTS onwards!
	if area != "" {
		aName := CanonicalAreaName(area)
		_, _ = s.db.Exec(`
			INSERT INTO area_retention (profile_name, area, purged_before_ts, updated_at)
			VALUES (?, ?, ?, ?)
			ON CONFLICT(profile_name, area) DO UPDATE SET
				purged_before_ts = CASE WHEN excluded.purged_before_ts > area_retention.purged_before_ts THEN excluded.purged_before_ts ELSE area_retention.purged_before_ts END,
				updated_at = excluded.updated_at;
		`, profileName, aName, cutoffTS, now)

		feedKey := fmt.Sprintf("echo:%s", aName)
		_, _ = s.db.Exec(`
			INSERT INTO sync_state (profile_name, feed_key, last_synced_ts, updated_at)
			VALUES (?, ?, ?, ?)
			ON CONFLICT(profile_name, feed_key) DO UPDATE SET
				last_synced_ts = excluded.last_synced_ts,
				updated_at = excluded.updated_at;
		`, profileName, feedKey, cutoffTS, now)
	} else {
		_, _ = s.db.Exec(`
			INSERT INTO area_retention (profile_name, area, purged_before_ts, updated_at)
			SELECT DISTINCT ?, area, ?, ? FROM messages WHERE UPPER(area) != 'NETMAIL'
			ON CONFLICT(profile_name, area) DO UPDATE SET
				purged_before_ts = CASE WHEN excluded.purged_before_ts > area_retention.purged_before_ts THEN excluded.purged_before_ts ELSE area_retention.purged_before_ts END,
				updated_at = excluded.updated_at;
		`, profileName, cutoffTS, now)
		_, _ = s.db.Exec(`
			INSERT INTO area_retention (profile_name, area, purged_before_ts, updated_at)
			SELECT DISTINCT ?, name, ?, ? FROM echo_areas WHERE UPPER(name) != 'NETMAIL'
			ON CONFLICT(profile_name, area) DO UPDATE SET
				purged_before_ts = CASE WHEN excluded.purged_before_ts > area_retention.purged_before_ts THEN excluded.purged_before_ts ELSE area_retention.purged_before_ts END,
				updated_at = excluded.updated_at;
		`, profileName, cutoffTS, now)
		_, _ = s.db.Exec(`
			INSERT INTO area_retention (profile_name, area, purged_before_ts, updated_at)
			VALUES (?, '*', ?, ?)
			ON CONFLICT(profile_name, area) DO UPDATE SET
				purged_before_ts = CASE WHEN excluded.purged_before_ts > area_retention.purged_before_ts THEN excluded.purged_before_ts ELSE area_retention.purged_before_ts END,
				updated_at = excluded.updated_at;
		`, profileName, cutoffTS, now)
		_, _ = s.db.Exec(`
			INSERT INTO sync_state (profile_name, feed_key, last_synced_ts, updated_at)
			VALUES (?, 'echo', ?, ?)
			ON CONFLICT(profile_name, feed_key) DO UPDATE SET
				last_synced_ts = excluded.last_synced_ts,
				updated_at = excluded.updated_at;
		`, profileName, cutoffTS, now)
	}

	return rowsDeleted, nil
}


// ==========================================
// 3. Peers / Address Book
// ==========================================

func (s *SQLiteDB) SavePeer(profileName string, p models.Peer) error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db == nil {
		return nil
	}

	nickLower := strings.ToLower(strings.TrimSpace(p.Nick))
	pkLower := strings.ToLower(strings.TrimSpace(p.PubKey))
	if nickLower == "anonymous" || nickLower == "anon" || pkLower == "9212842070fcd2d2e12c4fdd648b0f968ea6c892c15d3857737a68ab03a9f1d1" {
		return nil
	}
	srcLower := strings.ToLower(strings.TrimSpace(p.Source))
	if srcLower == "echo" || srcLower == "profile" || srcLower == "bbs" {
		return nil
	}

	query := `
	INSERT INTO peers (profile_name, pubkey, nick, petname, source, added_at, last_seen_at, status, about)
	VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
	ON CONFLICT(profile_name, pubkey) DO UPDATE SET
		nick = CASE 
			WHEN peers.source = 'contact' AND excluded.source != 'contact' THEN peers.nick
			WHEN length(excluded.nick) = 64 OR excluded.nick LIKE 'npub1%' OR excluded.nick = '' THEN peers.nick
			ELSE excluded.nick
		END,
		source = CASE
			WHEN peers.source = 'contact' THEN 'contact'
			ELSE excluded.source
		END,
		last_seen_at = excluded.last_seen_at;
	`
	_, err := s.db.Exec(query,
		profileName, strings.ToLower(p.PubKey), p.Nick, "", p.Source,
		p.AddedAt, p.LastSeen, "", "",
	)
	return err
}

func (s *SQLiteDB) DeletePeer(profileName, pubkeyHex string) error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db == nil {
		return nil
	}
	cleanPK := strings.ToLower(strings.TrimSpace(pubkeyHex))
	if strings.HasPrefix(cleanPK, "npub1") {
		if pk, err := crypto.ParseNostrAddress(cleanPK); err == nil && pk != "" {
			cleanPK = strings.ToLower(pk)
		}
	}
	_, err := s.db.Exec(`DELETE FROM peers WHERE (profile_name = ? OR LOWER(profile_name) = LOWER(?)) AND (pubkey = ? OR LOWER(pubkey) = ? OR LOWER(pubkey) LIKE ?)`,
		profileName, profileName, cleanPK, cleanPK, cleanPK+"%")
	return err
}

// PurgeNonManualPeers deletes any peers from SQLite peers table whose source is 'echo', 'profile', or 'bbs'.
func (s *SQLiteDB) PurgeNonManualPeers(profileName string) error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db == nil {
		return nil
	}
	_, err := s.db.Exec(`DELETE FROM peers WHERE (profile_name = ? OR LOWER(profile_name) = LOWER(?)) AND LOWER(source) IN ('echo', 'profile', 'bbs')`, profileName, profileName)
	return err
}

// DeletePeersWithoutChat removes all peers in SQLite whose profile has no chat / E2E / Netmail history.
func (s *SQLiteDB) DeletePeersWithoutChat(profileName string, protectedPKs map[string]bool) ([]string, error) {
	if s == nil {
		return nil, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db == nil {
		return nil, nil
	}

	rows, err := s.db.Query(`
		SELECT pubkey, nick
		FROM peers
		WHERE (profile_name = ? OR LOWER(profile_name) = LOWER(?))`, profileName, profileName)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	type peerRow struct {
		pubkey string
		nick   string
	}
	var allPeers []peerRow
	for rows.Next() {
		var pk, nick string
		if err := rows.Scan(&pk, &nick); err == nil {
			allPeers = append(allPeers, peerRow{
				pubkey: strings.ToLower(strings.TrimSpace(pk)),
				nick:   strings.TrimSpace(nick),
			})
		}
	}
	_ = rows.Close()

	var deletedPKs []string
	for _, p := range allPeers {
		if p.pubkey != "" && protectedPKs != nil && protectedPKs[p.pubkey] {
			continue
		}
		// Check chat history using true correspondence
		hasChat := false
		if p.pubkey != "" && s.hasChatWithPeerLocked(profileName, p.pubkey) {
			hasChat = true
		}
		if !hasChat && p.nick != "" && s.hasChatWithPeerLocked(profileName, p.nick) {
			hasChat = true
		}

		if !hasChat {
			_, delErr := s.db.Exec(`DELETE FROM peers WHERE (profile_name = ? OR LOWER(profile_name) = LOWER(?)) AND pubkey = ?`, profileName, profileName, p.pubkey)
			if delErr == nil && p.pubkey != "" {
				deletedPKs = append(deletedPKs, p.pubkey)
			}
		}
	}
	return deletedPKs, nil
}

// ==========================================
// Network Directory
// ==========================================

func (s *SQLiteDB) SaveDirectoryEntry(profileName, netKey string, entry models.DirectoryEntry) error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db == nil {
		return nil
	}

	sanNetKey := models.SanitizeNetworkKey(netKey)
	cleanPK := strings.ToLower(strings.TrimSpace(entry.PubKey))
	cleanNick := strings.TrimSpace(entry.Nick)
	if cleanPK == "" || cleanNick == "" {
		return nil
	}

	query := `
	INSERT INTO network_directory (profile_name, network_key, pubkey, nick, npub, about, updated_at, is_self, source)
	VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
	ON CONFLICT(profile_name, network_key, pubkey) DO UPDATE SET
		nick = excluded.nick,
		npub = excluded.npub,
		about = excluded.about,
		updated_at = excluded.updated_at,
		is_self = CASE WHEN excluded.is_self = 1 THEN 1 ELSE network_directory.is_self END,
		source = excluded.source
	WHERE excluded.updated_at > network_directory.updated_at
	   OR (excluded.updated_at = network_directory.updated_at AND network_directory.source != 'deleted');
	`
	isSelfInt := 0
	if entry.IsSelf {
		isSelfInt = 1
	}
	source := entry.Source
	if source == "" {
		source = "network"
	}

	_, err := s.db.Exec(query,
		profileName, sanNetKey, cleanPK, cleanNick, entry.Npub, entry.About,
		entry.UpdatedAt, isSelfInt, source,
	)
	return err
}

// MarkDirectoryEntryDeleted records a deletion tombstone timestamp for pubkey in network_directory
// so older Kind 30382 events replayed by lagging relays cannot resurrect the removed entry.
func (s *SQLiteDB) MarkDirectoryEntryDeleted(profileName, netKey, pubkey string, deletedAt int64) error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db == nil {
		return nil
	}

	sanNetKey := models.SanitizeNetworkKey(netKey)
	cleanPK := strings.ToLower(strings.TrimSpace(pubkey))
	if strings.HasPrefix(cleanPK, "npub1") {
		if pk, err := crypto.ParseNostrAddress(cleanPK); err == nil && pk != "" {
			cleanPK = strings.ToLower(pk)
		}
	}
	if cleanPK == "" {
		return nil
	}

	query := `
	INSERT INTO network_directory (profile_name, network_key, pubkey, nick, npub, about, updated_at, is_self, source)
	VALUES (?, ?, ?, '', '', '', ?, 0, 'deleted')
	ON CONFLICT(profile_name, network_key, pubkey) DO UPDATE SET
		nick = '',
		about = '',
		updated_at = excluded.updated_at,
		is_self = 0,
		source = 'deleted'
	WHERE excluded.updated_at >= network_directory.updated_at;
	`
	_, err := s.db.Exec(query, profileName, sanNetKey, cleanPK, deletedAt)
	return err
}

func (s *SQLiteDB) DeleteDirectoryEntry(profileName, netKey, pubkey string) error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db == nil {
		return nil
	}

	sanNetKey := models.SanitizeNetworkKey(netKey)
	cleanPK := strings.ToLower(strings.TrimSpace(pubkey))
	if strings.HasPrefix(cleanPK, "npub1") {
		if pk, err := crypto.ParseNostrAddress(cleanPK); err == nil && pk != "" {
			cleanPK = strings.ToLower(pk)
		}
	}

	_, err := s.db.Exec(`DELETE FROM network_directory WHERE (profile_name = ? OR LOWER(profile_name) = LOWER(?)) AND network_key = ? AND (pubkey = ? OR LOWER(pubkey) = ?)`,
		profileName, profileName, sanNetKey, cleanPK, cleanPK)
	return err
}

func (s *SQLiteDB) GetDirectoryEntries(profileName, netKey string) ([]models.DirectoryEntry, error) {
	if s == nil {
		return nil, nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.db == nil {
		return nil, nil
	}

	sanNetKey := models.SanitizeNetworkKey(netKey)
	var rows *sql.Rows
	var err error
	if sanNetKey == models.BBS_NETWORK_TAG {
		rows, err = s.db.Query(`
			SELECT pubkey, nick, npub, about, updated_at, is_self, source
			FROM network_directory
			WHERE network_key IN (?, 'nostr_bbs', 'Public Nostr BBS', 'default')
			  AND source != 'deleted'
			GROUP BY LOWER(pubkey)
			ORDER BY is_self DESC, nick COLLATE NOCASE ASC
		`, sanNetKey)
	} else {
		rows, err = s.db.Query(`
			SELECT pubkey, nick, npub, about, updated_at, is_self, source
			FROM network_directory
			WHERE network_key = ?
			  AND source != 'deleted'
			GROUP BY LOWER(pubkey)
			ORDER BY is_self DESC, nick COLLATE NOCASE ASC
		`, sanNetKey)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var entries []models.DirectoryEntry
	for rows.Next() {
		var e models.DirectoryEntry
		var isSelfInt int
		if err := rows.Scan(&e.PubKey, &e.Nick, &e.Npub, &e.About, &e.UpdatedAt, &isSelfInt, &e.Source); err != nil {
			continue
		}
		e.IsSelf = (isSelfInt == 1)
		e.NetworkKey = sanNetKey
		entries = append(entries, e)
	}
	return entries, nil
}

func (s *SQLiteDB) IsSelfInDirectory(profileName, netKey, myPubkey string) (bool, error) {
	if s == nil {
		return false, nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.db == nil {
		return false, nil
	}

	sanNetKey := models.SanitizeNetworkKey(netKey)
	cleanPK := strings.ToLower(strings.TrimSpace(myPubkey))

	var count int
	err := s.db.QueryRow(`
		SELECT COUNT(*) FROM network_directory
		WHERE network_key = ? AND (pubkey = ? OR is_self = 1) AND source != 'deleted'
	`, sanNetKey, cleanPK).Scan(&count)
	if err != nil {
		return false, err
	}
	return count > 0, nil
}

// PurgeUnansweredBotMessages removes one-way incoming messages from automated test bots (bob_*, test_*)
// where the subscriber never wrote back.
func (s *SQLiteDB) PurgeUnansweredBotMessages(profileName string) int {
	if s == nil {
		return 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db == nil {
		return 0
	}
	myPK := s.getMyPubHexLocked(profileName)
	myNick := s.getMyNickLocked(profileName)
	if myNick == "" {
		myNick = strings.ToLower(profileName)
	}
	subNick := strings.ToLower(profileName)

	res, err := s.db.Exec(`
		DELETE FROM messages
		WHERE (profile_name = ? OR LOWER(profile_name) = LOWER(?))
		  AND (is_e2e = 1 OR UPPER(area) = 'NETMAIL')
		  AND (LOWER(from_nick) LIKE 'bob_%' OR LOWER(from_nick) LIKE 'test_%')
		  AND NOT (
		    (LOWER(from_pk) = LOWER(?) AND ? != '') OR
		    (LOWER(from_nick) = LOWER(?) AND ? != '') OR
		    (LOWER(from_nick) = LOWER(?) AND ? != '')
		  )`,
		profileName, profileName,
		myPK, myPK,
		subNick, subNick,
		myNick, myNick)
	if err != nil {
		return 0
	}
	n, _ := res.RowsAffected()
	return int(n)
}



func (s *SQLiteDB) LoadPeers(profileName string) (map[string]models.Peer, error) {
	if s == nil {
		return nil, nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.db == nil {
		return nil, nil
	}

	scanPeers := func(rows *sql.Rows) map[string]models.Peer {
		res := make(map[string]models.Peer)
		for rows.Next() {
			var pk, nick, src string
			var addedAt, lastSeen int64
			if err := rows.Scan(&pk, &nick, &src, &addedAt, &lastSeen); err == nil {
				peer := models.Peer{
					PubKey:   pk,
					Nick:     nick,
					Source:   src,
					AddedAt:  addedAt,
					LastSeen: lastSeen,
				}
				key := nick
				if key == "" {
					key = strings.ToLower(pk)
				}
				res[key] = peer
			}
		}
		return res
	}

	rows, err := s.db.Query(`
		SELECT pubkey, nick, source, added_at, last_seen_at
		FROM peers WHERE (profile_name = ? OR LOWER(profile_name) = LOWER(?))`, profileName, profileName)
	if err != nil {
		return nil, err
	}
	res := scanPeers(rows)
	rows.Close()

	if len(res) == 0 {
		if fbRows, fbErr := s.db.Query(`SELECT pubkey, nick, source, added_at, last_seen_at FROM peers`); fbErr == nil {
			fbRes := scanPeers(fbRows)
			fbRows.Close()
			if len(fbRes) > 0 {
				return fbRes, nil
			}
		}
	}

	return res, nil
}

// QueryPeerNick safely queries the peer nickname for a given clean public key.
func (s *SQLiteDB) QueryPeerNick(cleanPK, profileName string) string {
	if s == nil {
		return ""
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.db == nil {
		return ""
	}
	var dbNick string
	if profileName != "" {
		_ = s.db.QueryRow(`SELECT nick FROM peers WHERE pubkey = ? AND (profile_name = ? OR LOWER(profile_name) = LOWER(?)) AND length(nick) != 64 AND nick NOT LIKE 'npub1%' LIMIT 1`, cleanPK, profileName, profileName).Scan(&dbNick)
	}
	if dbNick == "" {
		_ = s.db.QueryRow(`SELECT nick FROM peers WHERE pubkey = ? AND length(nick) != 64 AND nick NOT LIKE 'npub1%' LIMIT 1`, cleanPK).Scan(&dbNick)
	}
	return dbNick
}

// RecoverPeerNick safely attempts to recover a human-readable nickname for a given public key from peers and messages.
func (s *SQLiteDB) RecoverPeerNick(pubkey string) string {
	if s == nil || pubkey == "" {
		return ""
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.db == nil {
		return ""
	}

	cleanPK := strings.ToLower(strings.TrimSpace(pubkey))
	var myNick string
	_ = s.db.QueryRow(`SELECT nickname FROM profile_config LIMIT 1`).Scan(&myNick)
	cleanMyNick := strings.ToLower(strings.TrimSpace(myNick))

	var recoveredNick string
	_ = s.db.QueryRow(`
		SELECT nick FROM peers
		WHERE pubkey = ? AND length(nick) != 64 AND nick NOT LIKE 'npub1%' 
		  AND (length(?) < 8 OR nick != substr(?, 1, 8))
		  AND (LOWER(nick) != ?)
		LIMIT 1`, cleanPK, cleanPK, cleanPK, cleanMyNick).Scan(&recoveredNick)
	if recoveredNick == "" {
		_ = s.db.QueryRow(`
			SELECT CASE
				WHEN LOWER(from_pk) = ? AND length(from_nick) != 64 AND from_nick NOT LIKE 'npub1%' AND LOWER(from_nick) != ? THEN from_nick
				WHEN LOWER(peer_pk) = ? AND length(to_nick) != 64 AND to_nick NOT LIKE 'npub1%' AND UPPER(to_nick) != 'ALL' AND LOWER(to_nick) != ? THEN to_nick
				WHEN length(peer_nick) != 64 AND peer_nick NOT LIKE 'npub1%' AND LOWER(peer_nick) != ? THEN peer_nick
				ELSE NULL
			END as resolved_nick
			FROM messages
			WHERE (LOWER(from_pk) = ? OR LOWER(peer_pk) = ?)
			  AND (
				(LOWER(from_pk) = ? AND length(from_nick) != 64 AND from_nick NOT LIKE 'npub1%' AND LOWER(from_nick) != ?) OR
				(LOWER(peer_pk) = ? AND length(to_nick) != 64 AND to_nick NOT LIKE 'npub1%' AND UPPER(to_nick) != 'ALL' AND LOWER(to_nick) != ?) OR
				(length(peer_nick) != 64 AND peer_nick NOT LIKE 'npub1%' AND LOWER(peer_nick) != ?)
			  )
			ORDER BY sort_ts DESC, id DESC LIMIT 1
		`, cleanPK, cleanMyNick, cleanPK, cleanMyNick, cleanMyNick,
			cleanPK, cleanPK,
			cleanPK, cleanMyNick,
			cleanPK, cleanMyNick,
			cleanMyNick).Scan(&recoveredNick)
	}
	if cleanMyNick != "" && strings.EqualFold(recoveredNick, cleanMyNick) {
		return ""
	}
	return recoveredNick
}

// ==========================================
// 4. Read & Deleted Events
// ==========================================

func (s *SQLiteDB) MarkEventRead(profileName, eventID string) error {
	if s == nil || eventID == "" {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db == nil {
		return nil
	}

	_, err := s.db.Exec(`
		INSERT OR IGNORE INTO read_events (profile_name, event_id, read_at)
		VALUES (?, ?, ?)`, profileName, eventID, time.Now().Unix())
	return err
}

func (s *SQLiteDB) MarkEventsRead(profileName string, eventIDs []string) error {
	if s == nil || len(eventIDs) == 0 {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db == nil {
		return nil
	}

	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	stmt, err := tx.Prepare(`INSERT OR IGNORE INTO read_events (profile_name, event_id, read_at) VALUES (?, ?, ?)`)
	if err != nil {
		return err
	}
	defer stmt.Close()

	now := time.Now().Unix()
	for _, eid := range eventIDs {
		if eid != "" {
			_, _ = stmt.Exec(profileName, eid, now)
		}
	}
	return tx.Commit()
}

func (s *SQLiteDB) LoadReadEvents(profileName string) (map[string]bool, error) {
	if s == nil {
		return nil, nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.db == nil {
		return nil, nil
	}

	scanEvents := func(rows *sql.Rows) map[string]bool {
		res := make(map[string]bool)
		for rows.Next() {
			var eid string
			if err := rows.Scan(&eid); err == nil {
				res[eid] = true
			}
		}
		return res
	}

	rows, err := s.db.Query(`SELECT event_id FROM read_events WHERE (profile_name = ? OR LOWER(profile_name) = LOWER(?))`, profileName, profileName)
	if err != nil {
		return nil, err
	}
	res := scanEvents(rows)
	rows.Close()

	if len(res) == 0 {
		if fbRows, fbErr := s.db.Query(`SELECT event_id FROM read_events`); fbErr == nil {
			fbRes := scanEvents(fbRows)
			fbRows.Close()
			if len(fbRes) > 0 {
				return fbRes, nil
			}
		}
	}

	return res, nil
}

func (s *SQLiteDB) AddDeletedEvent(profileName, eventID, reason string) error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db == nil {
		return nil
	}

	_, err := s.db.Exec(`
		INSERT OR IGNORE INTO deleted_events (profile_name, event_id, deleted_at, reason)
		VALUES (?, ?, ?, ?)`, profileName, eventID, time.Now().Unix(), reason)
	return err
}

func (s *SQLiteDB) LoadDeletedEvents(profileName string) (map[string]bool, error) {
	if s == nil {
		return nil, nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.db == nil {
		return nil, nil
	}

	scanEvents := func(rows *sql.Rows) map[string]bool {
		res := make(map[string]bool)
		for rows.Next() {
			var eid string
			if err := rows.Scan(&eid); err == nil {
				res[eid] = true
			}
		}
		return res
	}

	rows, err := s.db.Query(`SELECT event_id FROM deleted_events WHERE (profile_name = ? OR LOWER(profile_name) = LOWER(?))`, profileName, profileName)
	if err != nil {
		return nil, err
	}
	res := scanEvents(rows)
	rows.Close()

	if len(res) == 0 {
		if fbRows, fbErr := s.db.Query(`SELECT event_id FROM deleted_events`); fbErr == nil {
			fbRes := scanEvents(fbRows)
			fbRows.Close()
			if len(fbRes) > 0 {
				return fbRes, nil
			}
		}
	}

	return res, nil
}

// ==========================================
// 4.1. Seen Events Cache (Deduplication across restarts)
// ==========================================

func (s *SQLiteDB) AddSeenEvent(profileName, eventID string) error {
	if s == nil || eventID == "" {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db == nil {
		return nil
	}
	_, err := s.db.Exec(`
		INSERT OR IGNORE INTO seen_events (profile_name, event_id, seen_at)
		VALUES (?, ?, ?)`, profileName, eventID, time.Now().Unix())
	return err
}

func (s *SQLiteDB) AddSeenEventsBatch(profileName string, eventIDs []string) error {
	if s == nil || len(eventIDs) == 0 {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db == nil {
		return nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	stmt, err := tx.Prepare(`INSERT OR IGNORE INTO seen_events (profile_name, event_id, seen_at) VALUES (?, ?, ?)`)
	if err != nil {
		_ = tx.Rollback()
		return err
	}
	defer stmt.Close()
	now := time.Now().Unix()
	for _, eid := range eventIDs {
		if eid != "" {
			_, _ = stmt.Exec(profileName, eid, now)
		}
	}
	return tx.Commit()
}

func (s *SQLiteDB) LoadSeenEvents(profileName string, limit int) (map[string]bool, error) {
	if s == nil {
		return nil, nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.db == nil {
		return nil, nil
	}
	if limit <= 0 {
		limit = 30000
	}
	rows, err := s.db.Query(`
		SELECT event_id FROM (
			SELECT event_id, seen_at AS ts FROM seen_events 
			WHERE (profile_name = ? OR LOWER(profile_name) = LOWER(?) OR profile_name = '' OR profile_name IS NULL)
			UNION
			SELECT event_id, deleted_at AS ts FROM deleted_events
			WHERE (profile_name = ? OR LOWER(profile_name) = LOWER(?) OR profile_name = '' OR profile_name IS NULL)
		)
		ORDER BY ts DESC LIMIT ?`, profileName, profileName, profileName, profileName, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	res := make(map[string]bool)
	for rows.Next() {
		var eid string
		if err := rows.Scan(&eid); err == nil && eid != "" {
			res[eid] = true
		}
	}
	return res, nil
}

func (s *SQLiteDB) PurgeOldSeenEvents(profileName string, olderThanSec int64) error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db == nil {
		return nil
	}
	cutoff := time.Now().Unix() - olderThanSec
	_, err := s.db.Exec(`DELETE FROM seen_events WHERE seen_at < ?`, cutoff)
	return err
}

// ==========================================
// 5. Kill List
// ==========================================

func (s *SQLiteDB) AddKillList(profileName string, u models.BlockedUser) error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db == nil {
		return nil
	}

	isMod := 0
	if u.IsModeratorBan {
		isMod = 1
	}

	query := `
	INSERT INTO kill_list (profile_name, pubkey, nick, reason, blocked_at, is_moderator_ban, area)
	VALUES (?, ?, ?, ?, ?, ?, ?)
	ON CONFLICT(profile_name, pubkey, area) DO UPDATE SET
		nick = excluded.nick,
		reason = excluded.reason,
		blocked_at = excluded.blocked_at,
		is_moderator_ban = excluded.is_moderator_ban;
	`
	_, err := s.db.Exec(query,
		profileName, strings.ToLower(u.PubKey), u.Nick, u.Reason,
		u.BlockedAt, isMod, u.Area,
	)
	return err
}

func (s *SQLiteDB) RemoveKillList(profileName, pubkey string) error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db == nil {
		return nil
	}

	_, err := s.db.Exec(`DELETE FROM kill_list WHERE (profile_name = ? OR LOWER(profile_name) = LOWER(?)) AND pubkey = ?`, profileName, profileName, strings.ToLower(pubkey))
	return err
}

func (s *SQLiteDB) LoadKillList(profileName string) (map[string]models.BlockedUser, error) {
	if s == nil {
		return nil, nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.db == nil {
		return nil, nil
	}

	scanKillList := func(rows *sql.Rows) map[string]models.BlockedUser {
		res := make(map[string]models.BlockedUser)
		for rows.Next() {
			var pk, nick, reason, area string
			var blockedAt int64
			var isMod int
			if err := rows.Scan(&pk, &nick, &reason, &blockedAt, &isMod, &area); err == nil {
				res[strings.ToLower(pk)] = models.BlockedUser{
					PubKey:         pk,
					Nick:           nick,
					Reason:         reason,
					BlockedAt:      blockedAt,
					IsModeratorBan: (isMod == 1),
					Area:           area,
				}
			}
		}
		return res
	}

	rows, err := s.db.Query(`
		SELECT pubkey, nick, reason, blocked_at, is_moderator_ban, area
		FROM kill_list WHERE (profile_name = ? OR LOWER(profile_name) = LOWER(?))`, profileName, profileName)
	if err != nil {
		return nil, err
	}
	res := scanKillList(rows)
	rows.Close()

	if len(res) == 0 {
		if fbRows, fbErr := s.db.Query(`SELECT pubkey, nick, reason, blocked_at, is_moderator_ban, area FROM kill_list`); fbErr == nil {
			fbRes := scanKillList(fbRows)
			fbRows.Close()
			if len(fbRes) > 0 {
				return fbRes, nil
			}
		}
	}

	return res, nil
}

// ==========================================
// 6. Echo Areas
// ==========================================

func normalizeNetworkKey(netKey string) string {
	netKey = strings.TrimSpace(netKey)
	if netKey == "" || netKey == "default" {
		return models.BBS_NETWORK_TAG
	}
	return netKey
}

func (s *SQLiteDB) SaveEchoArea(networkKey string, a *models.EchoArea) error {
	if s == nil || a == nil || a.Name == "" {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db == nil {
		return nil
	}

	normNetKey := normalizeNetworkKey(networkKey)
	aName := CanonicalAreaName(a.Name)
	if strings.EqualFold(a.Name, "NETMAIL") || aName == "" {
		aName = "NETMAIL"
	}

	query := `
	INSERT INTO areas (network_key, name, description, moderator_pk, pinned_msg_id, is_subscribed, created_at)
	VALUES (?, ?, ?, ?, ?, ?, ?)
	ON CONFLICT(network_key, name) DO UPDATE SET
		description = excluded.description,
		moderator_pk = excluded.moderator_pk,
		pinned_msg_id = CASE WHEN excluded.pinned_msg_id != '' THEN excluded.pinned_msg_id ELSE areas.pinned_msg_id END;
	`
	_, err := s.db.Exec(query,
		normNetKey, aName, a.Description, a.ModeratorPK, a.PinnedMsgID, 1, a.CreatedAt,
	)
	return err
}

func (s *SQLiteDB) LoadEchoAreas(networkKey string) ([]*models.EchoArea, error) {
	if s == nil {
		return nil, nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.db == nil {
		return nil, nil
	}

	normNetKey := normalizeNetworkKey(networkKey)
	rows, err := s.db.Query(`
		SELECT name, description, moderator_pk, COALESCE(pinned_msg_id, ''), created_at
		FROM areas 
		WHERE (network_key = ? OR (network_key = '' AND ? = 'nostr_bbs_network_v1') OR (network_key = 'nostr_bbs_network_v1' AND ? = ''))
		ORDER BY name ASC`, normNetKey, normNetKey, normNetKey)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var result []*models.EchoArea
	for rows.Next() {
		var name, desc, modPK, pinnedID string
		var createdAt int64
		if err := rows.Scan(&name, &desc, &modPK, &pinnedID, &createdAt); err == nil {
			result = append(result, &models.EchoArea{
				Name:        name,
				Description: desc,
				ModeratorPK: modPK,
				PinnedMsgID: pinnedID,
				CreatedAt:   createdAt,
			})
		}
	}
	return result, nil
}

func (s *SQLiteDB) GetDistinctMessageAreas(networkKey string) ([]string, error) {
	if s == nil {
		return nil, nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.db == nil {
		return nil, nil
	}

	normNetKey := normalizeNetworkKey(networkKey)
	rows, err := s.db.Query(`
		SELECT DISTINCT area 
		FROM messages 
		WHERE (network_key = ? OR (network_key = '' AND ? = 'nostr_bbs_network_v1') OR (network_key = 'nostr_bbs_network_v1' AND ? = ''))
		  AND area != 'NETMAIL' AND area != ''
		ORDER BY area ASC`, normNetKey, normNetKey, normNetKey)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var result []string
	for rows.Next() {
		var a string
		if err := rows.Scan(&a); err == nil && a != "" {
			result = append(result, a)
		}
	}
	return result, nil
}

// MigrateLegacyV33XToVOQ idempotently migrates legacy *.V33X.* conference rows in SQLite
// (`areas` and `messages`) to their *.VOQ.* equivalents for the default VOQ.BBS network.
func (s *SQLiteDB) MigrateLegacyV33XToVOQ(networkKey string) error {
	if s == nil || models.IsTestChannel() || !models.IsDefaultNetwork(networkKey) {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db == nil {
		return nil
	}

	normNetKey := normalizeNetworkKey(networkKey)

	// 1. Migrate messages.area (DB file is already scoped to this network)
	msgRows, err := s.db.Query(`SELECT DISTINCT area FROM messages WHERE area != ''`)
	if err == nil {
		var msgAreas []string
		for msgRows.Next() {
			var a string
			if scanErr := msgRows.Scan(&a); scanErr == nil && a != "" {
				msgAreas = append(msgAreas, a)
			}
		}
		msgRows.Close()
		for _, oldArea := range msgAreas {
			newArea := models.MapLegacyAreaName(oldArea)
			if newArea != oldArea {
				_, _ = s.db.Exec(`UPDATE messages SET area = ? WHERE area = ?`, newArea, oldArea)
			}
		}
	}

	// 2. Migrate areas.name
	areaRows, err := s.db.Query(`SELECT name FROM areas WHERE network_key = ? AND name != ''`, normNetKey)
	if err == nil {
		var existing []string
		existingSet := make(map[string]bool)
		for areaRows.Next() {
			var n string
			if scanErr := areaRows.Scan(&n); scanErr == nil && n != "" {
				existing = append(existing, n)
				existingSet[strings.ToUpper(n)] = true
			}
		}
		areaRows.Close()
		for _, oldName := range existing {
			newName := models.MapLegacyAreaName(oldName)
			if newName == oldName {
				continue
			}
			if existingSet[strings.ToUpper(newName)] {
				_, _ = s.db.Exec(`DELETE FROM areas WHERE network_key = ? AND name = ?`, normNetKey, oldName)
			} else {
				_, _ = s.db.Exec(`UPDATE areas SET name = ? WHERE network_key = ? AND name = ?`, newName, normNetKey, oldName)
				existingSet[strings.ToUpper(newName)] = true
			}
		}
	}

	return nil
}

// GetAllMessageAreas returns distinct non-NETMAIL areas that have messages in
// this DB. The DB file itself is network-scoped (per network storage dir), so
// no network_key filter is needed.
func (s *SQLiteDB) GetAllMessageAreas() ([]string, error) {
	if s == nil {
		return nil, nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.db == nil {
		return nil, nil
	}
	rows, err := s.db.Query(`SELECT DISTINCT area FROM messages WHERE area != '' AND area != 'NETMAIL' ORDER BY area ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var res []string
	for rows.Next() {
		var a string
		if err := rows.Scan(&a); err == nil && a != "" {
			res = append(res, a)
		}
	}
	return res, nil
}

// GetAreaMessageRawEvents returns raw_event_json payloads of up to `limit`
// most recent messages of an area (for tag analysis / cleanup).
func (s *SQLiteDB) GetAreaMessageRawEvents(profileName, area string, limit int) ([]string, error) {
	if s == nil {
		return nil, nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.db == nil {
		return nil, nil
	}
	rows, err := s.db.Query(`
		SELECT COALESCE(raw_event_json, '') FROM messages
		WHERE (profile_name = ? OR LOWER(profile_name) = LOWER(?)) AND area = ?
		ORDER BY sort_ts DESC, id DESC LIMIT ?`, profileName, profileName, area, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var res []string
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err == nil && raw != "" {
			res = append(res, s.decrypt(raw))
		}
	}
	return res, nil
}

// DeleteAreaMessages removes all stored messages of an area for a profile.
func (s *SQLiteDB) DeleteAreaMessages(profileName, area string) error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db == nil {
		return nil
	}
	_, err := s.db.Exec(`DELETE FROM messages WHERE (profile_name = ? OR LOWER(profile_name) = LOWER(?)) AND area = ?`,
		profileName, profileName, area)
	return err
}

// DeleteEchoArea removes an echo area row for a network.
func (s *SQLiteDB) DeleteEchoArea(networkKey, area string) error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db == nil {
		return nil
	}
	_, err := s.db.Exec(`DELETE FROM areas WHERE network_key = ? AND name = ?`, normalizeNetworkKey(networkKey), area)
	return err
}

func (s *SQLiteDB) GetEchoArea(networkKey, area string) (*models.EchoArea, error) {
	if s == nil {
		return nil, nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.db == nil {
		return nil, nil
	}
	normNetKey := normalizeNetworkKey(networkKey)
	canon := CanonicalAreaName(area)
	var name, desc, modPK, pinnedID string
	var createdAt int64
	err := s.db.QueryRow(`
		SELECT name, description, moderator_pk, COALESCE(pinned_msg_id, ''), created_at
		FROM areas 
		WHERE (network_key = ? OR (network_key = '' AND ? = 'nostr_bbs_network_v1') OR (network_key = 'nostr_bbs_network_v1' AND ? = ''))
		  AND (name = ? OR name = ?)`, normNetKey, normNetKey, normNetKey, canon, area).Scan(&name, &desc, &modPK, &pinnedID, &createdAt)
	if err != nil {
		return nil, err
	}
	return &models.EchoArea{
		Name:        name,
		Description: desc,
		ModeratorPK: modPK,
		PinnedMsgID: pinnedID,
		CreatedAt:   createdAt,
	}, nil
}

func (s *SQLiteDB) SetAreaPinnedMessage(networkKey, area, msgID string) error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db == nil {
		return nil
	}
	normNetKey := normalizeNetworkKey(networkKey)
	aName := CanonicalAreaName(area)
	res, err := s.db.Exec(`
		UPDATE areas SET pinned_msg_id = ? 
		WHERE (network_key = ? OR (network_key = '' AND ? = 'nostr_bbs_network_v1') OR (network_key = 'nostr_bbs_network_v1' AND ? = ''))
		  AND (name = ? OR name = ?)`, msgID, normNetKey, normNetKey, normNetKey, aName, area)
	if err == nil {
		if n, _ := res.RowsAffected(); n == 0 {
			now := time.Now().Unix()
			_, err = s.db.Exec(`INSERT INTO areas (network_key, name, description, moderator_pk, pinned_msg_id, created_at)
				VALUES (?, ?, '', '', ?, ?)
				ON CONFLICT(network_key, name) DO UPDATE SET pinned_msg_id = excluded.pinned_msg_id`,
				normNetKey, aName, msgID, now)
		}
	}
	return err
}

func (s *SQLiteDB) GetAreaPinnedMessage(networkKey, area string) string {
	if s == nil {
		return ""
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.db == nil {
		return ""
	}
	normNetKey := normalizeNetworkKey(networkKey)
	aName := CanonicalAreaName(area)
	var pinned string
	_ = s.db.QueryRow(`
		SELECT COALESCE(pinned_msg_id, '') 
		FROM areas 
		WHERE (network_key = ? OR (network_key = '' AND ? = 'nostr_bbs_network_v1') OR (network_key = 'nostr_bbs_network_v1' AND ? = ''))
		  AND (name = ? OR name = ?)`, normNetKey, normNetKey, normNetKey, aName, area).Scan(&pinned)
	return pinned
}

func (s *SQLiteDB) SaveAreaRetentionWatermark(profileName, area string, cutoffTS int64) error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db == nil {
		return nil
	}
	aName := CanonicalAreaName(area)
	now := time.Now().Unix()
	_, err := s.db.Exec(`
		INSERT INTO area_retention (profile_name, area, purged_before_ts, updated_at)
		VALUES (?, ?, ?, ?)
		ON CONFLICT(profile_name, area) DO UPDATE SET
			purged_before_ts = CASE WHEN excluded.purged_before_ts > area_retention.purged_before_ts THEN excluded.purged_before_ts ELSE area_retention.purged_before_ts END,
			updated_at = excluded.updated_at;
	`, profileName, aName, cutoffTS, now)
	return err
}

func clampRetentionWatermark(ts int64) int64 {
	if ts <= 0 || !clock.IsSynced() {
		return ts
	}
	now := clock.Unix()
	if ts > now+300 {
		return now
	}
	return ts
}

// SaveClockState persists the last verified Nostr clock offset and high-water UTC timestamp.
func (s *SQLiteDB) SaveClockState(offsetSec int64, lastKnownUTC int64) error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db == nil {
		return nil
	}
	_, err := s.db.Exec(`
		INSERT INTO clock_state (id, last_offset_sec, last_known_utc, updated_at)
		VALUES (1, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			last_offset_sec = excluded.last_offset_sec,
			last_known_utc = CASE WHEN excluded.last_known_utc > clock_state.last_known_utc THEN excluded.last_known_utc ELSE clock_state.last_known_utc END,
			updated_at = excluded.updated_at
	`, offsetSec, lastKnownUTC, clock.Unix())
	return err
}

// LoadClockState reads the persisted offline clock offset and high-water UTC timestamp.
func (s *SQLiteDB) LoadClockState() (offsetSec int64, lastKnownUTC int64, ok bool) {
	if s == nil {
		return 0, 0, false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.db == nil {
		return 0, 0, false
	}
	err := s.db.QueryRow(`SELECT last_offset_sec, last_known_utc FROM clock_state WHERE id = 1`).Scan(&offsetSec, &lastKnownUTC)
	if err != nil || lastKnownUTC <= 0 {
		return 0, 0, false
	}
	return offsetSec, lastKnownUTC, true
}

func (s *SQLiteDB) GetAreaRetentionWatermark(profileName, area string) int64 {
	if s == nil {
		return 0
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.db == nil {
		return 0
	}
	aName := CanonicalAreaName(area)
	var ts int64
	_ = s.db.QueryRow(`
		SELECT purged_before_ts FROM area_retention 
		WHERE area = ?
		ORDER BY purged_before_ts DESC LIMIT 1
	`, aName).Scan(&ts)
	if ts == 0 {
		_ = s.db.QueryRow(`
			SELECT purged_before_ts FROM area_retention 
			WHERE area = '*'
			ORDER BY purged_before_ts DESC LIMIT 1
		`).Scan(&ts)
	}
	return clampRetentionWatermark(ts)
}

func (s *SQLiteDB) GetAllAreaRetentionWatermarks(profileName string) map[string]int64 {
	if s == nil {
		return nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.db == nil {
		return nil
	}
	res := make(map[string]int64)
	rows, err := s.db.Query(`
		SELECT area, MAX(purged_before_ts) FROM area_retention 
		GROUP BY area
	`)
	if err != nil {
		return res
	}
	defer rows.Close()
	for rows.Next() {
		var a string
		var pbTS int64
		if err := rows.Scan(&a, &pbTS); err == nil && pbTS > 0 {
			pbTS = clampRetentionWatermark(pbTS)
			canonA := CanonicalAreaName(a)
			if pbTS > res[canonA] {
				res[canonA] = pbTS
			}
			if pbTS > res[a] {
				res[a] = pbTS
			}
		}
	}
	return res
}

// ==========================================
// 7. Sync State (Delta Sync)
// ==========================================

func (s *SQLiteDB) SaveSyncState(profileName, feedKey string, lastTS int64) error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db == nil {
		return nil
	}

	if lastTS <= 0 {
		return nil
	}
	query := `
	INSERT INTO sync_state (profile_name, feed_key, last_synced_ts, updated_at)
	VALUES (?, ?, ?, ?)
	ON CONFLICT(profile_name, feed_key) DO UPDATE SET
		last_synced_ts = CASE WHEN excluded.last_synced_ts > sync_state.last_synced_ts THEN excluded.last_synced_ts ELSE sync_state.last_synced_ts END,
		updated_at = excluded.updated_at;
	`
	_, err := s.db.Exec(query, profileName, feedKey, lastTS, time.Now().Unix())
	return err
}

// SaveSyncStateText stores a small text payload under (profile, feedKey) in
// sync_state.value_text. An empty value deletes the entry.
func (s *SQLiteDB) SaveSyncStateText(profileName, feedKey, value string) error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db == nil {
		return nil
	}
	if value == "" {
		_, err := s.db.Exec(`DELETE FROM sync_state WHERE (profile_name = ? OR LOWER(profile_name) = LOWER(?)) AND feed_key = ?`, profileName, profileName, feedKey)
		return err
	}
	now := time.Now().Unix()
	_, err := s.db.Exec(`
	INSERT INTO sync_state (profile_name, feed_key, last_synced_ts, updated_at, value_text)
	VALUES (?, ?, ?, ?, ?)
	ON CONFLICT(profile_name, feed_key) DO UPDATE SET
		value_text = excluded.value_text,
		updated_at = excluded.updated_at;
	`, profileName, feedKey, now, now, value)
	return err
}

// GetSyncStateText returns the text payload stored by SaveSyncStateText.
func (s *SQLiteDB) GetSyncStateText(profileName, feedKey string) string {
	if s == nil {
		return ""
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.db == nil {
		return ""
	}
	var v sql.NullString
	_ = s.db.QueryRow(`SELECT value_text FROM sync_state WHERE (profile_name = ? OR LOWER(profile_name) = LOWER(?)) AND feed_key = ?`, profileName, profileName, feedKey).Scan(&v)
	if v.Valid {
		return v.String
	}
	return ""
}

func (s *SQLiteDB) GetLatestConferenceTimestamp(profileName string) int64 {
	if s == nil {
		return 0
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.db == nil {
		return 0
	}

	var maxTS sql.NullInt64
	_ = s.db.QueryRow(`SELECT MAX(ts) FROM messages WHERE (profile_name = ? OR LOWER(profile_name) = LOWER(?)) AND area != 'NETMAIL'`, profileName, profileName).Scan(&maxTS)
	if maxTS.Valid && maxTS.Int64 > 0 {
		return maxTS.Int64
	}
	_ = s.db.QueryRow(`SELECT MAX(ts) FROM messages WHERE area != 'NETMAIL'`).Scan(&maxTS)
	if maxTS.Valid {
		return maxTS.Int64
	}
	return 0
}

func (s *SQLiteDB) GetSyncState(profileName, feedKey string) int64 {
	if s == nil {
		return 0
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.db == nil {
		return 0
	}

	var ts sql.NullInt64
	_ = s.db.QueryRow(`SELECT last_synced_ts FROM sync_state WHERE (profile_name = ? OR LOWER(profile_name) = LOWER(?)) AND feed_key = ?`, profileName, profileName, feedKey).Scan(&ts)
	if ts.Valid && ts.Int64 > 0 {
		return ts.Int64
	}
	_ = s.db.QueryRow(`SELECT last_synced_ts FROM sync_state WHERE feed_key = ?`, feedKey).Scan(&ts)
	if ts.Valid {
		return ts.Int64
	}
	return 0
}

func (s *SQLiteDB) SaveAreaSyncState(profileName, networkKey, area string, lastTS int64) error {
	normNetKey := models.SanitizeNetworkKey(networkKey)
	if normNetKey == "" || normNetKey == "default" {
		normNetKey = models.BBS_NETWORK_TAG
	}
	canonArea := CanonicalAreaName(area)
	if canonArea == "" {
		return nil
	}
	feedKey := fmt.Sprintf("echo:%s:%s", normNetKey, canonArea)
	return s.SaveSyncState(profileName, feedKey, lastTS)
}

func (s *SQLiteDB) GetAreaSyncTimestamp(profileName, networkKey, area string) int64 {
	normNetKey := models.SanitizeNetworkKey(networkKey)
	if normNetKey == "" || normNetKey == "default" {
		normNetKey = models.BBS_NETWORK_TAG
	}
	canonArea := CanonicalAreaName(area)
	if canonArea == "" {
		return 0
	}
	feedKey := fmt.Sprintf("echo:%s:%s", normNetKey, canonArea)
	ts := s.GetSyncState(profileName, feedKey)
	if ts == 0 {
		// Fallback for backward compatibility to old un-scoped key
		legacyKey := fmt.Sprintf("echo:%s", canonArea)
		ts = s.GetSyncState(profileName, legacyKey)
	}
	// Note: We deliberately do NOT fall back to global "echo" key,
	// because that poisoned any newly joined or unsynced conferences.
	return ts
}

// ==========================================
// 8. File Transfers (P2P & Blossom Inbox/Outbox)
// ==========================================

// SaveFileTransfer saves or updates a file transfer in SQLite.
func (s *SQLiteDB) SaveFileTransfer(profileName string, ft *p2pfile.FileTransferItem) error {
	if s == nil || ft == nil || ft.ID == "" {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db == nil {
		return nil
	}

	createdAt := ft.CreatedAt
	if createdAt <= 0 {
		createdAt = time.Now().Unix()
	}

	var completedAt sql.NullInt64
	if ft.Status == p2pfile.StatusCompleted {
		completedAt = sql.NullInt64{Int64: time.Now().Unix(), Valid: true}
	}

	sha256Str := ""
	keyHexStr := ""
	if ft.Offer != nil {
		sha256Str = ft.Offer.SHA256
		keyHexStr = ft.Offer.KeyHex
	}
	encKeyHex := s.encrypt(keyHexStr)

	query := `
	INSERT INTO file_transfers (
		profile_name, session_id, file_name, file_size, file_path, direction, status,
		peer_pk, peer_nick, sha256, key_hex, created_at, completed_at, error_msg,
		bytes_done, percent, saved_path
	) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	ON CONFLICT(profile_name, session_id) DO UPDATE SET
		file_name = excluded.file_name,
		file_size = excluded.file_size,
		file_path = CASE WHEN excluded.file_path != '' THEN excluded.file_path ELSE file_transfers.file_path END,
		direction = excluded.direction,
		status = excluded.status,
		peer_pk = excluded.peer_pk,
		peer_nick = excluded.peer_nick,
		sha256 = CASE WHEN excluded.sha256 != '' THEN excluded.sha256 ELSE file_transfers.sha256 END,
		key_hex = CASE WHEN excluded.key_hex != '' THEN excluded.key_hex ELSE file_transfers.key_hex END,
		completed_at = CASE WHEN excluded.completed_at IS NOT NULL THEN excluded.completed_at ELSE file_transfers.completed_at END,
		error_msg = excluded.error_msg,
		bytes_done = excluded.bytes_done,
		percent = excluded.percent,
		saved_path = CASE WHEN excluded.saved_path != '' THEN excluded.saved_path ELSE file_transfers.saved_path END;
	`
	_, err := s.db.Exec(query,
		profileName, ft.ID, ft.FileName, ft.FileSize, ft.FilePath, string(ft.Direction), string(ft.Status),
		ft.PeerPK, ft.PeerNick, sha256Str, encKeyHex, createdAt, completedAt, ft.ErrorMsg,
		ft.BytesDone, ft.Percent, ft.SavedPath,
	)
	return err
}

// GetFileTransfers returns file transfers for a profile, optionally filtered by direction ("INBOX" / "OUTBOX").
func (s *SQLiteDB) GetFileTransfers(profileName string, dir p2pfile.TransferDirection) ([]*p2pfile.FileTransferItem, error) {
	if s == nil {
		return nil, nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.db == nil {
		return nil, nil
	}

	query := `
	SELECT session_id, file_name, file_size, COALESCE(file_path, ''), direction, status,
	       COALESCE(peer_pk, ''), COALESCE(peer_nick, ''), COALESCE(sha256, ''), COALESCE(key_hex, ''),
	       created_at, completed_at, COALESCE(error_msg, ''),
	       COALESCE(bytes_done, 0), COALESCE(percent, 0), COALESCE(saved_path, '')
	FROM file_transfers
	WHERE profile_name = ?`
	args := []interface{}{profileName}
	if dir != "" {
		query += ` AND direction = ?`
		args = append(args, string(dir))
	}
	query += ` ORDER BY created_at DESC`

	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var list []*p2pfile.FileTransferItem
	for rows.Next() {
		var item p2pfile.FileTransferItem
		var dirStr, statusStr string
		var sha256Str, keyHexStr string
		var compAt sql.NullInt64

		if err := rows.Scan(
			&item.ID, &item.FileName, &item.FileSize, &item.FilePath, &dirStr, &statusStr,
			&item.PeerPK, &item.PeerNick, &sha256Str, &keyHexStr,
			&item.CreatedAt, &compAt, &item.ErrorMsg,
			&item.BytesDone, &item.Percent, &item.SavedPath,
		); err == nil {
			item.Direction = p2pfile.TransferDirection(dirStr)
			item.Status = p2pfile.TransferStatus(statusStr)
			if item.Status == p2pfile.StatusCompleted && item.Percent < 100 {
				item.Percent = 100
				item.BytesDone = item.FileSize
			}
			decKey := s.decrypt(keyHexStr)
			if sha256Str != "" || decKey != "" {
				item.Offer = &p2pfile.FileOffer{
					SessionID:  item.ID,
					FileName:   item.FileName,
					FileSize:   item.FileSize,
					SenderNick: item.PeerNick,
					SenderPK:   item.PeerPK,
					SHA256:     sha256Str,
					KeyHex:     decKey,
					CreatedAt:  item.CreatedAt,
				}
			}
			list = append(list, &item)
		}
	}
	return list, nil
}

// GetFileTransfer returns a single transfer by session ID.
func (s *SQLiteDB) GetFileTransfer(profileName, sessionID string) (*p2pfile.FileTransferItem, error) {
	if s == nil || sessionID == "" {
		return nil, nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.db == nil {
		return nil, nil
	}

	query := `
	SELECT session_id, file_name, file_size, COALESCE(file_path, ''), direction, status,
	       COALESCE(peer_pk, ''), COALESCE(peer_nick, ''), COALESCE(sha256, ''), COALESCE(key_hex, ''),
	       created_at, completed_at, COALESCE(error_msg, ''),
	       COALESCE(bytes_done, 0), COALESCE(percent, 0), COALESCE(saved_path, '')
	FROM file_transfers
	WHERE profile_name = ? AND session_id = ?`

	var item p2pfile.FileTransferItem
	var dirStr, statusStr string
	var sha256Str, keyHexStr string
	var compAt sql.NullInt64

	err := s.db.QueryRow(query, profileName, sessionID).Scan(
		&item.ID, &item.FileName, &item.FileSize, &item.FilePath, &dirStr, &statusStr,
		&item.PeerPK, &item.PeerNick, &sha256Str, &keyHexStr,
		&item.CreatedAt, &compAt, &item.ErrorMsg,
		&item.BytesDone, &item.Percent, &item.SavedPath,
	)
	if err != nil {
		return nil, err
	}
	item.Direction = p2pfile.TransferDirection(dirStr)
	item.Status = p2pfile.TransferStatus(statusStr)
	if item.Status == p2pfile.StatusCompleted && item.Percent < 100 {
		item.Percent = 100
		item.BytesDone = item.FileSize
	}
	decKey := s.decrypt(keyHexStr)
	if sha256Str != "" || decKey != "" {
		item.Offer = &p2pfile.FileOffer{
			SessionID:  item.ID,
			FileName:   item.FileName,
			FileSize:   item.FileSize,
			SenderNick: item.PeerNick,
			SenderPK:   item.PeerPK,
			SHA256:     sha256Str,
			KeyHex:     decKey,
			CreatedAt:  item.CreatedAt,
		}
	}
	return &item, nil
}

// UpdateFileTransferStatus updates progress and status of a transfer.
func (s *SQLiteDB) UpdateFileTransferStatus(profileName, sessionID string, status p2pfile.TransferStatus, bytesDone int64, percent int, speed int64, savedPath, errorMsg string) error {
	if s == nil || sessionID == "" {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db == nil {
		return nil
	}

	var compAt sql.NullInt64
	if status == p2pfile.StatusCompleted {
		compAt = sql.NullInt64{Int64: time.Now().Unix(), Valid: true}
	}

	query := `
	UPDATE file_transfers
	SET status = ?, bytes_done = ?, percent = ?,
	    saved_path = CASE WHEN ? != '' THEN ? ELSE saved_path END,
	    error_msg = ?,
	    completed_at = CASE WHEN ? IS NOT NULL THEN ? ELSE completed_at END
	WHERE profile_name = ? AND session_id = ?;`
	_, err := s.db.Exec(query,
		string(status), bytesDone, percent, savedPath, savedPath, errorMsg,
		compAt, compAt, profileName, sessionID,
	)
	return err
}

// DeleteFileTransfer removes a transfer record from SQLite.
func (s *SQLiteDB) DeleteFileTransfer(profileName, sessionID string) error {
	if s == nil || sessionID == "" {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db == nil {
		return nil
	}

	_, err := s.db.Exec(`DELETE FROM file_transfers WHERE profile_name = ? AND session_id = ?`, profileName, sessionID)
	return err
}

// ==========================================
// 9. Migration from JSON to SQLite
// ==========================================

func (s *SQLiteDB) MigrateFromJSONFiles(profileName, networkKey, dataDir string) error {
	if s == nil {
		return nil
	}
	if s.db == nil {
		return nil
	}

	// 1. Migrate Profile Config (only if DB does not already hold this identity)
	cfgPath := filepath.Join(dataDir, fmt.Sprintf("nostr_%s.json", profileName))
	if data, err := os.ReadFile(cfgPath); err == nil {
		var cfg models.ProfileConfig
		if json.Unmarshal(data, &cfg) == nil && cfg.PrivHex != "" {
			if cfg.NetworkKey == "" {
				cfg.NetworkKey = networkKey
			}
			if !s.hasExactProfileConfig(profileName) {
				_ = s.SaveProfileConfig(cfg, profileName)
			}
		}
	}

	// 2. Migrate Peers
	peersPath := filepath.Join(dataDir, fmt.Sprintf("nostr_peers_%s.json", profileName))
	if data, err := os.ReadFile(peersPath); err == nil {
		var peers map[string]models.Peer
		if json.Unmarshal(data, &peers) == nil {
			for _, p := range peers {
				_ = s.SavePeer(profileName, p)
			}
		}
	}

	// 3. Migrate Read Events ([]string or map[string]bool)
	readPath := filepath.Join(dataDir, fmt.Sprintf("nostr_read_%s.json", profileName))
	if data, err := os.ReadFile(readPath); err == nil {
		if ids := parseLegacyIDSet(data); len(ids) > 0 {
			_ = s.MarkEventsRead(profileName, ids)
		}
	}

	// 4. Migrate Deleted Events ([]string or map[string]bool)
	deletedPath := filepath.Join(dataDir, fmt.Sprintf("nostr_deleted_%s.json", profileName))
	if data, err := os.ReadFile(deletedPath); err == nil {
		for _, eid := range parseLegacyIDSet(data) {
			_ = s.AddDeletedEvent(profileName, eid, "migrated")
		}
	}

	// 5. Migrate Kill List ([]BlockedUser or map[string]BlockedUser)
	killPath := filepath.Join(dataDir, fmt.Sprintf("nostr_killlist_%s.json", profileName))
	if data, err := os.ReadFile(killPath); err == nil {
		for _, u := range parseLegacyKillList(data) {
			_ = s.AddKillList(profileName, u)
		}
	}

	// 6. Migrate Areas
	areasPath := filepath.Join(dataDir, "areas.json")
	if data, err := os.ReadFile(areasPath); err == nil {
		var areas []*models.EchoArea
		if json.Unmarshal(data, &areas) == nil {
			for _, a := range areas {
				_ = s.SaveEchoArea(networkKey, a)
			}
		}
	}

	return nil
}

// CopyProfileData copies all data for a specific profile from srcDB into this SQLite database.
func (s *SQLiteDB) CopyProfileData(srcDB *SQLiteDB, profileName string, networkKey string) error {
	if s == nil || srcDB == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	srcDB.mu.RLock()
	defer srcDB.mu.RUnlock()
	if s.db == nil || srcDB.db == nil {
		return nil
	}

	// 1. profile_config
	row := srcDB.db.QueryRow(`
		SELECT profile_name, nickname, pub_hex, priv_hex, npub, network_key, active_area, relays_json, saved_networks_json, gift_wrap_mode, burn_on_read_mode, privacy_stealth, created_at, updated_at
		FROM profile_config WHERE (profile_name = ? OR LOWER(profile_name) = LOWER(?)) LIMIT 1`, profileName, profileName)
	var pName, nick, pubHex, privHex, npub, netKey, activeArea, relaysJSON, netsJSON sql.NullString
	var gw, bor, ps int
	var ca, ua int64
	if err := row.Scan(&pName, &nick, &pubHex, &privHex, &npub, &netKey, &activeArea, &relaysJSON, &netsJSON, &gw, &bor, &ps, &ca, &ua); err == nil {
		decPriv := srcDB.decrypt(privHex.String)
		encPriv := s.encrypt(decPriv)
		decNets := srcDB.decrypt(netsJSON.String)
		encNets := s.encrypt(decNets)
		_, _ = s.db.Exec(`
			INSERT OR REPLACE INTO profile_config (
				profile_name, nickname, pub_hex, priv_hex, npub, network_key, active_area,
				relays_json, saved_networks_json, gift_wrap_mode, burn_on_read_mode, privacy_stealth, created_at, updated_at
			) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			profileName, nick.String, pubHex.String, encPriv, npub.String, netKey.String, activeArea.String,
			relaysJSON.String, encNets, gw, bor, ps, ca, ua,
		)
	}

	// 2. messages
	if msgRows, err := srcDB.db.Query(`
		SELECT profile_name, id, area, from_nick, from_pk, to_nick, subject, body, ts, is_e2e, peer_pk, peer_nick, image_path, attachment_name, raw_event_json, delivery_status
		FROM messages WHERE (profile_name = ? OR LOWER(profile_name) = LOWER(?) OR profile_name = '' OR profile_name IS NULL OR profile_name = 'default')`, profileName, profileName); err == nil {
		for msgRows.Next() {
			var mProf, mID, mArea, mFNick, mFPk, mTNick, mSubj, mBody sql.NullString
			var mTs int64
			var mE2E int
			var mPPk, mPNick, mImg, mAtt, mRaw, mStatus sql.NullString
			if err := msgRows.Scan(&mProf, &mID, &mArea, &mFNick, &mFPk, &mTNick, &mSubj, &mBody, &mTs, &mE2E, &mPPk, &mPNick, &mImg, &mAtt, &mRaw, &mStatus); err == nil {
				delivStatus := mStatus.String
				if delivStatus == "" {
					delivStatus = "sent"
				}
				decSubj := srcDB.decrypt(mSubj.String)
				encSubj := s.encrypt(decSubj)
				decBody := srcDB.decrypt(mBody.String)
				encBody := s.encrypt(decBody)
				decRaw := srcDB.decrypt(mRaw.String)
				encRaw := s.encrypt(decRaw)
				_, _ = s.db.Exec(`
					INSERT OR REPLACE INTO messages (
						profile_name, id, area, from_nick, from_pk, to_nick, subject, body, ts, is_e2e,
						peer_pk, peer_nick, image_path, attachment_name, raw_event_json, delivery_status
					) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
					profileName, mID.String, mArea.String, mFNick.String, mFPk.String, mTNick.String, encSubj, encBody, mTs, mE2E,
					mPPk.String, mPNick.String, mImg.String, mAtt.String, encRaw, delivStatus,
				)
			}
		}
		msgRows.Close()
	}

	// 3. peers
	if peerRows, err := srcDB.db.Query(`
		SELECT profile_name, pubkey, nick, petname, source, added_at, last_seen_at, status, about
		FROM peers WHERE (profile_name = ? OR LOWER(profile_name) = LOWER(?) OR profile_name = '' OR profile_name IS NULL OR profile_name = 'default')`, profileName, profileName); err == nil {
		for peerRows.Next() {
			var pProf, pPk, pNick, pPet, pSrc sql.NullString
			var pAdd, pSeen int64
			var pStat, pAbt sql.NullString
			if err := peerRows.Scan(&pProf, &pPk, &pNick, &pPet, &pSrc, &pAdd, &pSeen, &pStat, &pAbt); err == nil {
				_, _ = s.db.Exec(`
					INSERT OR REPLACE INTO peers (
						profile_name, pubkey, nick, petname, source, added_at, last_seen_at, status, about
					) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
					profileName, pPk.String, pNick.String, pPet.String, pSrc.String, pAdd, pSeen, pStat.String, pAbt.String,
				)
			}
		}
		peerRows.Close()
	}

	// 4. read_events
	if rRows, err := srcDB.db.Query(`SELECT profile_name, event_id, read_at FROM read_events WHERE (profile_name = ? OR LOWER(profile_name) = LOWER(?) OR profile_name = '' OR profile_name IS NULL OR profile_name = 'default')`, profileName, profileName); err == nil {
		for rRows.Next() {
			var rProf, rEv sql.NullString
			var rAt int64
			if err := rRows.Scan(&rProf, &rEv, &rAt); err == nil {
				_, _ = s.db.Exec(`INSERT OR REPLACE INTO read_events (profile_name, event_id, read_at) VALUES (?, ?, ?)`, profileName, rEv.String, rAt)
			}
		}
		rRows.Close()
	}

	// 5. deleted_events
	if dRows, err := srcDB.db.Query(`SELECT profile_name, event_id, deleted_at, reason FROM deleted_events WHERE profile_name = ?`, profileName); err == nil {
		for dRows.Next() {
			var dProf, dEv sql.NullString
			var dAt int64
			var dRsn sql.NullString
			if err := dRows.Scan(&dProf, &dEv, &dAt, &dRsn); err == nil {
				_, _ = s.db.Exec(`INSERT OR REPLACE INTO deleted_events (profile_name, event_id, deleted_at, reason) VALUES (?, ?, ?, ?)`, dProf.String, dEv.String, dAt, dRsn.String)
			}
		}
		dRows.Close()
	}

	// 6. kill_list
	if kRows, err := srcDB.db.Query(`SELECT profile_name, pubkey, nick, reason, blocked_at, is_moderator_ban, area FROM kill_list WHERE profile_name = ?`, profileName); err == nil {
		for kRows.Next() {
			var kProf, kPk, kNick, kRsn sql.NullString
			var kAt int64
			var kBan int
			var kArea sql.NullString
			if err := kRows.Scan(&kProf, &kPk, &kNick, &kRsn, &kAt, &kBan, &kArea); err == nil {
				_, _ = s.db.Exec(`INSERT OR REPLACE INTO kill_list (profile_name, pubkey, nick, reason, blocked_at, is_moderator_ban, area) VALUES (?, ?, ?, ?, ?, ?, ?)`,
					kProf.String, kPk.String, kNick.String, kRsn.String, kAt, kBan, kArea.String)
			}
		}
		kRows.Close()
	}

	// 7. file_transfers
	if fRows, err := srcDB.db.Query(`SELECT profile_name, session_id, file_name, file_size, file_path, direction, status, peer_pk, peer_nick, sha256, key_hex, created_at, completed_at, error_msg FROM file_transfers WHERE profile_name = ?`, profileName); err == nil {
		for fRows.Next() {
			var fProf, fSid, fName sql.NullString
			var fSize int64
			var fPath, fDir, fStat, fPk, fNick, fSha, fKey sql.NullString
			var fCa int64
			var fComp sql.NullInt64
			var fErr sql.NullString
			if err := fRows.Scan(&fProf, &fSid, &fName, &fSize, &fPath, &fDir, &fStat, &fPk, &fNick, &fSha, &fKey, &fCa, &fComp, &fErr); err == nil {
				decKey := srcDB.decrypt(fKey.String)
				encKey := s.encrypt(decKey)
				_, _ = s.db.Exec(`INSERT OR REPLACE INTO file_transfers (profile_name, session_id, file_name, file_size, file_path, direction, status, peer_pk, peer_nick, sha256, key_hex, created_at, completed_at, error_msg) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
					fProf.String, fSid.String, fName.String, fSize, fPath.String, fDir.String, fStat.String, fPk.String, fNick.String, fSha.String, encKey, fCa, fComp.Int64, fErr.String)
			}
		}
		fRows.Close()
	}

	// 8. sync_state
	if sRows, err := srcDB.db.Query(`SELECT profile_name, feed_key, last_synced_ts, updated_at FROM sync_state WHERE profile_name = ?`, profileName); err == nil {
		for sRows.Next() {
			var sProf, sFeed sql.NullString
			var sLast, sUp int64
			if err := sRows.Scan(&sProf, &sFeed, &sLast, &sUp); err == nil {
				_, _ = s.db.Exec(`INSERT OR REPLACE INTO sync_state (profile_name, feed_key, last_synced_ts, updated_at) VALUES (?, ?, ?, ?)`, sProf.String, sFeed.String, sLast, sUp)
			}
		}
		sRows.Close()
	}

	// 9. areas (copy all areas)
	if aRows, err := srcDB.db.Query(`SELECT network_key, name, description, moderator_pk, is_subscribed, created_at FROM areas`); err == nil {
		for aRows.Next() {
			var aNet, aName, aDesc, aMod sql.NullString
			var aSub int
			var aCa int64
			if err := aRows.Scan(&aNet, &aName, &aDesc, &aMod, &aSub, &aCa); err == nil {
				_, _ = s.db.Exec(`INSERT OR REPLACE INTO areas (network_key, name, description, moderator_pk, is_subscribed, created_at) VALUES (?, ?, ?, ?, ?, ?)`,
					aNet.String, aName.String, aDesc.String, aMod.String, aSub, aCa)
			}
		}
		aRows.Close()
	}

	// 10. ratchet_sessions
	if rRows, err := srcDB.db.Query(`SELECT profile_name, peer_pk, state_json, updated_at FROM ratchet_sessions WHERE profile_name = ?`, profileName); err == nil {
		for rRows.Next() {
			var rProf, rPk, rState sql.NullString
			var rUp int64
			if err := rRows.Scan(&rProf, &rPk, &rState, &rUp); err == nil {
				decState := srcDB.decrypt(rState.String)
				encState := s.encrypt(decState)
				_, _ = s.db.Exec(`INSERT OR REPLACE INTO ratchet_sessions (profile_name, peer_pk, state_json, updated_at) VALUES (?, ?, ?, ?)`,
					rProf.String, rPk.String, encState, rUp)
			}
		}
		rRows.Close()
	}

	// 11. secret_groups (re-encrypt for destination key)
	if gRows, err := srcDB.db.Query(`SELECT group_id, group_json, updated_at FROM secret_groups WHERE (profile_name = ? OR LOWER(profile_name) = LOWER(?))`, profileName, profileName); err == nil {
		for gRows.Next() {
			var gid, gj string
			var gUp int64
			if err := gRows.Scan(&gid, &gj, &gUp); err == nil {
				dec := srcDB.decrypt(gj)
				if strings.HasPrefix(dec, CryptoPrefix) {
					continue
				}
				_, _ = s.db.Exec(`INSERT OR REPLACE INTO secret_groups (profile_name, group_id, group_json, updated_at) VALUES (?, ?, ?, ?)`,
					profileName, gid, s.encrypt(dec), gUp)
			}
		}
		gRows.Close()
	}

	// 12. left_secret_groups
	if lRows, err := srcDB.db.Query(`SELECT group_id, left_at FROM left_secret_groups WHERE (profile_name = ? OR LOWER(profile_name) = LOWER(?))`, profileName, profileName); err == nil {
		for lRows.Next() {
			var gid string
			var at int64
			if err := lRows.Scan(&gid, &at); err == nil {
				_, _ = s.db.Exec(`INSERT OR REPLACE INTO left_secret_groups (profile_name, group_id, left_at) VALUES (?, ?, ?)`, profileName, gid, at)
			}
		}
		lRows.Close()
	}

	return nil
}

// SaveRatchetSession persists an encrypted ratchet session state for a peer.
func (s *SQLiteDB) SaveRatchetSession(profileName, peerPK, stateJSON string) error {
	if s == nil || peerPK == "" {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db == nil {
		return nil
	}

	encState := s.encrypt(stateJSON)
	query := `
	INSERT INTO ratchet_sessions (profile_name, peer_pk, state_json, updated_at)
	VALUES (?, ?, ?, ?)
	ON CONFLICT(profile_name, peer_pk) DO UPDATE SET
		state_json = excluded.state_json,
		updated_at = excluded.updated_at;
	`
	_, err := s.db.Exec(query, profileName, strings.ToLower(peerPK), encState, time.Now().Unix())
	return err
}

// LoadRatchetSession retrieves a saved ratchet session state for a peer.
func (s *SQLiteDB) LoadRatchetSession(profileName, peerPK string) (string, error) {
	if s == nil || peerPK == "" {
		return "", nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.db == nil {
		return "", nil
	}

	row := s.db.QueryRow(`SELECT state_json FROM ratchet_sessions WHERE (profile_name = ? OR LOWER(profile_name) = LOWER(?)) AND peer_pk = ?`,
		profileName, profileName, strings.ToLower(peerPK))
	var stateJSON string
	if err := row.Scan(&stateJSON); err != nil {
		// Fallback without profile_name filter
		fbRow := s.db.QueryRow(`SELECT state_json FROM ratchet_sessions WHERE peer_pk = ?`, strings.ToLower(peerPK))
		if fbErr := fbRow.Scan(&stateJSON); fbErr != nil {
			return "", nil
		}
	}
	return s.decrypt(stateJSON), nil
}

// DeleteRatchetSession removes a saved ratchet session state for a peer.
func (s *SQLiteDB) DeleteRatchetSession(profileName, peerPK string) error {
	if s == nil || peerPK == "" {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db == nil {
		return nil
	}

	_, err := s.db.Exec(`DELETE FROM ratchet_sessions WHERE (profile_name = ? OR LOWER(profile_name) = LOWER(?)) AND peer_pk = ?`,
		profileName, profileName, strings.ToLower(peerPK))
	return err
}

// SaveSignedPrekey encrypts and persists a local 7-day Signed Prekey bundle.
func (s *SQLiteDB) SaveSignedPrekey(profileName, spkID, stateJSON string, createdAt, expiresAt int64) error {
	if s == nil || spkID == "" {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db == nil {
		return nil
	}
	encState := s.encrypt(stateJSON)
	query := `
	INSERT INTO ratchet_spks (profile_name, spk_id, state_json, created_at, expires_at)
	VALUES (?, ?, ?, ?, ?)
	ON CONFLICT(profile_name, spk_id) DO UPDATE SET
		state_json = excluded.state_json,
		created_at = excluded.created_at,
		expires_at = excluded.expires_at;
	`
	_, err := s.db.Exec(query, profileName, strings.ToLower(spkID), encState, createdAt, expiresAt)
	return err
}

// LoadSignedPrekeys retrieves all retained local Signed Prekey JSON records for a profile, newest first.
func (s *SQLiteDB) LoadSignedPrekeys(profileName string) ([]string, error) {
	if s == nil {
		return nil, nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.db == nil {
		return nil, nil
	}
	rows, err := s.db.Query(`SELECT state_json FROM ratchet_spks WHERE profile_name = ? OR LOWER(profile_name) = LOWER(?) ORDER BY created_at DESC`, profileName, profileName)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var enc string
		if err := rows.Scan(&enc); err == nil && enc != "" {
			if dec := s.decrypt(enc); dec != "" {
				out = append(out, dec)
			}
		}
	}
	return out, nil
}

// PruneSignedPrekeys keeps at most maxKeep newest SPK records for a profile, deleting older ones.
func (s *SQLiteDB) PruneSignedPrekeys(profileName string, maxKeep int) error {
	if s == nil || maxKeep <= 0 {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db == nil {
		return nil
	}
	_, err := s.db.Exec(`
		DELETE FROM ratchet_spks
		WHERE (profile_name = ? OR LOWER(profile_name) = LOWER(?))
		  AND spk_id NOT IN (
			SELECT spk_id FROM ratchet_spks
			WHERE profile_name = ? OR LOWER(profile_name) = LOWER(?)
			ORDER BY created_at DESC
			LIMIT ?
		  )`, profileName, profileName, profileName, profileName, maxKeep)
	return err
}

// ==========================================
// 10. Secret Groups (encrypted, replaces plaintext secret_groups_<profile>.json)
// ==========================================

// SaveSecretGroupsJSON replaces the full set of secret groups for a profile.
// Each group_json blob is encrypted at rest (it contains master secrets and messages).
func (s *SQLiteDB) SaveSecretGroupsJSON(profileName string, groupsJSON map[string]string) error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db == nil {
		return nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	now := time.Now().Unix()
	for gid, gj := range groupsJSON {
		if gid == "" {
			continue
		}
		if _, err := tx.Exec(`DELETE FROM secret_groups WHERE LOWER(profile_name) = LOWER(?) AND profile_name != ? AND group_id = ?`, profileName, profileName, gid); err != nil {
			return err
		}
		if _, err := tx.Exec(`
			INSERT INTO secret_groups (profile_name, group_id, group_json, updated_at)
			VALUES (?, ?, ?, ?)
			ON CONFLICT(profile_name, group_id) DO UPDATE SET
				group_json = excluded.group_json,
				updated_at = excluded.updated_at`,
			profileName, gid, s.encrypt(gj), now); err != nil {
			return err
		}
	}

	// Remove groups no longer present (case-insensitive profile_name match)
	rows, err := tx.Query(`SELECT group_id FROM secret_groups WHERE LOWER(profile_name) = LOWER(?)`, profileName)
	if err != nil {
		return err
	}
	var stale []string
	for rows.Next() {
		var gid string
		if rows.Scan(&gid) == nil {
			if _, ok := groupsJSON[gid]; !ok {
				stale = append(stale, gid)
			}
		}
	}
	rows.Close()
	for _, gid := range stale {
		if _, err := tx.Exec(`DELETE FROM secret_groups WHERE LOWER(profile_name) = LOWER(?) AND group_id = ?`, profileName, gid); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// LoadSecretGroupsJSON returns decrypted group_json blobs keyed by group id.
func (s *SQLiteDB) LoadSecretGroupsJSON(profileName string) (map[string]string, error) {
	out := make(map[string]string)
	if s == nil {
		return out, nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.db == nil {
		return out, nil
	}
	rows, err := s.db.Query(`SELECT group_id, group_json FROM secret_groups WHERE (profile_name = ? OR LOWER(profile_name) = LOWER(?))`, profileName, profileName)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var gid, gj string
		if rows.Scan(&gid, &gj) == nil {
			dec := s.decrypt(gj)
			if strings.HasPrefix(dec, CryptoPrefix) {
				// Undecryptable with current key; skip rather than corrupt state.
				continue
			}
			out[gid] = dec
		}
	}
	return out, rows.Err()
}

// SaveLeftSecretGroups replaces the set of left-group tombstones for a profile.
func (s *SQLiteDB) SaveLeftSecretGroups(profileName string, leftMap map[string]int64) error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.db == nil {
		return nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.Exec(`DELETE FROM left_secret_groups WHERE LOWER(profile_name) = LOWER(?)`, profileName); err != nil {
		return err
	}
	for gid, at := range leftMap {
		if gid == "" {
			continue
		}
		if _, err := tx.Exec(`INSERT OR REPLACE INTO left_secret_groups (profile_name, group_id, left_at) VALUES (?, ?, ?)`, profileName, gid, at); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// LoadLeftSecretGroups returns left-group tombstones for a profile.
func (s *SQLiteDB) LoadLeftSecretGroups(profileName string) (map[string]int64, error) {
	out := make(map[string]int64)
	if s == nil {
		return out, nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.db == nil {
		return out, nil
	}
	rows, err := s.db.Query(`SELECT group_id, left_at FROM left_secret_groups WHERE (profile_name = ? OR LOWER(profile_name) = LOWER(?))`, profileName, profileName)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var gid string
		var at int64
		if rows.Scan(&gid, &at) == nil {
			out[gid] = at
		}
	}
	return out, rows.Err()
}


