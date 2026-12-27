package storage

import (
	"encoding/json"
	"strings"
	"time"
)

// MarkMediaBurned records a permanent burned tombstone for burnID under profileName.
func (s *SQLiteDB) MarkMediaBurned(profileName, burnID string) error {
	if s == nil || s.db == nil {
		return nil
	}
	burnID = strings.TrimSpace(burnID)
	if burnID == "" {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(
		`INSERT OR REPLACE INTO burned_media (profile_name, burn_id, burned_at) VALUES (?, ?, ?)`,
		profileName, burnID, time.Now().Unix(),
	)
	return err
}

// IsMediaBurned reports whether burnID has already been burned for profileName.
func (s *SQLiteDB) IsMediaBurned(profileName, burnID string) bool {
	if s == nil || s.db == nil {
		return false
	}
	burnID = strings.TrimSpace(burnID)
	if burnID == "" {
		return false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	var exists int
	err := s.db.QueryRow(
		`SELECT 1 FROM burned_media WHERE (profile_name = ? OR LOWER(profile_name) = LOWER(?)) AND burn_id = ? LIMIT 1`,
		profileName, profileName, burnID,
	).Scan(&exists)
	return err == nil && exists == 1
}

// ShredMessageBurnPayload persists a burned tombstone for burnID and cryptographically wipes
// any stored burn-key, burn-nonce, burn-cipher, burn-thumb, and burn-url fields from the message row.
func (s *SQLiteDB) ShredMessageBurnPayload(profileName, msgID, burnID string) error {
	if s == nil || s.db == nil {
		return nil
	}
	if strings.TrimSpace(burnID) != "" {
		if err := s.MarkMediaBurned(profileName, burnID); err != nil {
			return err
		}
	}
	msgID = strings.TrimSpace(msgID)
	if msgID == "" {
		return nil
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	var encRawJSON string
	err := s.db.QueryRow(
		`SELECT COALESCE(raw_event_json, '') FROM messages WHERE (profile_name = ? OR LOWER(profile_name) = LOWER(?)) AND id = ? LIMIT 1`,
		profileName, profileName, msgID,
	).Scan(&encRawJSON)

	plainRaw := s.decrypt(encRawJSON)
	cleanedJSON := plainRaw
	if err == nil && strings.TrimSpace(plainRaw) != "" {
		cleanedJSON = stripSensitiveBurnTagsFromRawJSON(plainRaw, burnID)
	}

	encBody := s.encrypt("🔥 Photo burned")
	encCleaned := s.encrypt(cleanedJSON)
	_, upErr := s.db.Exec(
		`UPDATE messages SET body = ?, image_path = '', attachment_name = '', raw_event_json = ? WHERE (profile_name = ? OR LOWER(profile_name) = LOWER(?)) AND id = ?`,
		encBody, encCleaned, profileName, profileName, msgID,
	)
	return upErr
}

// stripSensitiveBurnTagsFromRawJSON removes secret key/nonce/ciphertext/thumb tags from a stored
// raw event JSON object while preserving burn-media/burn-id/burn-ttl and adding burn-burned=1.
func stripSensitiveBurnTagsFromRawJSON(rawJSON, burnID string) string {
	var obj map[string]interface{}
	if err := json.Unmarshal([]byte(rawJSON), &obj); err != nil {
		return ""
	}
	if rawTags, ok := obj["tags"].([]interface{}); ok {
		kept := make([]interface{}, 0, len(rawTags)+1)
		hasBurned := false
		for _, item := range rawTags {
			arr, ok := item.([]interface{})
			if !ok || len(arr) == 0 {
				continue
			}
			k, _ := arr[0].(string)
			switch k {
			case "burn-key", "burn-nonce", "burn-cipher", "burn-thumb", "burn-url", "burn-sha256":
				// Shred sensitive fields completely
				continue
			case "burn-burned":
				hasBurned = true
			}
			kept = append(kept, arr)
		}
		if !hasBurned {
			kept = append(kept, []string{"burn-burned", "1"})
		}
		obj["tags"] = kept
	}
	if _, ok := obj["content"]; ok {
		obj["content"] = "🔥 Photo burned"
	}
	if _, ok := obj["body"]; ok {
		obj["body"] = "🔥 Photo burned"
	}
	out, err := json.Marshal(obj)
	if err != nil {
		return ""
	}
	return string(out)
}

// GetMessageRawEventJSON returns the decrypted raw_event_json stored for msgID under profileName.
func (s *SQLiteDB) GetMessageRawEventJSON(profileName, msgID string) (string, error) {
	if s == nil || s.db == nil {
		return "", nil
	}
	msgID = strings.TrimSpace(msgID)
	if msgID == "" {
		return "", nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	var encRaw string
	err := s.db.QueryRow(
		`SELECT COALESCE(raw_event_json, '') FROM messages WHERE (profile_name = ? OR LOWER(profile_name) = LOWER(?)) AND id = ? LIMIT 1`,
		profileName, profileName, msgID,
	).Scan(&encRaw)
	if err != nil {
		return "", err
	}
	return s.decrypt(encRaw), nil
}

// ShredMessageBurnPayloadByBurnID locates any stored message containing burnID in its decrypted raw_event_json
// and shreds its sensitive burn tags while recording the permanent burned_media tombstone.
func (s *SQLiteDB) ShredMessageBurnPayloadByBurnID(profileName, burnID string) error {
	if s == nil || s.db == nil {
		return nil
	}
	burnID = strings.TrimSpace(burnID)
	if burnID == "" {
		return nil
	}
	if err := s.MarkMediaBurned(profileName, burnID); err != nil {
		return err
	}
	s.mu.RLock()
	rows, err := s.db.Query(
		`SELECT id, COALESCE(raw_event_json, '') FROM messages WHERE (profile_name = ? OR LOWER(profile_name) = LOWER(?)) AND is_e2e = 1 ORDER BY sort_ts DESC LIMIT 200`,
		profileName, profileName,
	)
	var msgIDs []string
	if err == nil && rows != nil {
		for rows.Next() {
			var id, encRaw string
			if rows.Scan(&id, &encRaw) == nil && id != "" && encRaw != "" {
				if strings.Contains(s.decrypt(encRaw), burnID) {
					msgIDs = append(msgIDs, id)
				}
			}
		}
		_ = rows.Close()
	}
	s.mu.RUnlock()

	for _, id := range msgIDs {
		_ = s.ShredMessageBurnPayload(profileName, id, burnID)
	}
	return nil
}

// ProfileStorage-level helpers delegating to the profile's SQLiteDB.

func (ps *ProfileStorage) MarkMediaBurned(profileName, burnID string) error {
	if ps == nil || ps.DB == nil {
		return nil
	}
	return ps.DB.MarkMediaBurned(profileName, burnID)
}

func (ps *ProfileStorage) IsMediaBurned(profileName, burnID string) bool {
	if ps == nil || ps.DB == nil {
		return false
	}
	return ps.DB.IsMediaBurned(profileName, burnID)
}

func (ps *ProfileStorage) ShredMessageBurnPayload(profileName, msgID, burnID string) error {
	if ps == nil || ps.DB == nil {
		return nil
	}
	return ps.DB.ShredMessageBurnPayload(profileName, msgID, burnID)
}

func (ps *ProfileStorage) ShredMessageBurnPayloadByBurnID(profileName, burnID string) error {
	if ps == nil || ps.DB == nil {
		return nil
	}
	return ps.DB.ShredMessageBurnPayloadByBurnID(profileName, burnID)
}

func (ps *ProfileStorage) GetMessageRawEventJSON(profileName, msgID string) (string, error) {
	if ps == nil || ps.DB == nil {
		return "", nil
	}
	return ps.DB.GetMessageRawEventJSON(profileName, msgID)
}
