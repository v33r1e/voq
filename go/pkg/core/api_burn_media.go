package core

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"nostr_bbs/pkg/client"
	"nostr_bbs/pkg/media"
	"nostr_bbs/pkg/models"
	"nostr_bbs/pkg/secretgroups"
)

// BurnUnblurResult is returned to Desktop GUI / JSON callers when unblurring a burn-after-unblur image.
type BurnUnblurResult struct {
	OK           bool   `json:"ok"`
	Error        string `json:"error,omitempty"`
	BurnID       string `json:"burn_id,omitempty"`
	OneShotToken string `json:"token,omitempty"`
	MimeType     string `json:"mime_type,omitempty"`
	TTLSeconds   int    `json:"ttl_seconds,omitempty"`
}

func (e *Engine) activeClient() *client.NostrClient {
	if e == nil {
		return nil
	}
	e.mu.RLock()
	c := e.client
	e.mu.RUnlock()
	return c
}

// ExtractBurnMediaMeta extracts UI-safe burn-after-unblur metadata from a DM message.
// Secret fields (burn-key, burn-nonce, burn-cipher, burn-sha256) are NEVER exposed.
func ExtractBurnMediaMeta(m *models.Message, isBurnedFn func(string) bool) *BurnMediaItem {
	if m == nil || len(m.Tags) == 0 {
		return nil
	}
	var (
		isBurn   bool
		burnID   string
		ttl      int
		mimeType string
		thumbB64 string
		hasKey   bool
		hasCiph  bool
		burned   bool
	)
	for _, t := range m.Tags {
		if len(t) < 2 {
			continue
		}
		switch t[0] {
		case "burn-media":
			if t[1] == "1" || strings.EqualFold(t[1], "true") {
				isBurn = true
			}
		case "burn-id":
			burnID = strings.TrimSpace(t[1])
		case "burn-ttl":
			if v, err := strconv.Atoi(strings.TrimSpace(t[1])); err == nil {
				ttl = v
			}
		case "burn-mime":
			mimeType = strings.TrimSpace(t[1])
		case "burn-thumb":
			thumbB64 = strings.TrimSpace(t[1])
		case "burn-key":
			if strings.TrimSpace(t[1]) != "" {
				hasKey = true
			}
		case "burn-cipher":
			if strings.TrimSpace(t[1]) != "" {
				hasCiph = true
			}
		case "burn-burned":
			if t[1] == "1" || strings.EqualFold(t[1], "true") {
				burned = true
			}
		}
	}
	if !isBurn || burnID == "" {
		return nil
	}
	if ttl <= 0 {
		ttl = 10
	}
	if mimeType == "" {
		mimeType = "image/jpeg"
	}
	if isBurnedFn != nil && isBurnedFn(burnID) {
		burned = true
	}
	if !hasKey || !hasCiph {
		burned = true
	}
	if burned {
		thumbB64 = ""
	}
	return &BurnMediaItem{
		BurnID:       burnID,
		TTLSeconds:   ttl,
		MimeType:     mimeType,
		ThumbBlurB64: thumbB64,
		Burned:       burned,
	}
}

// isEchoConferenceTarget returns true if target refers to a public echo conference rather than a DM peer.
func (e *Engine) isEchoConferenceTarget(target string) bool {
	clean := strings.TrimSpace(target)
	if clean == "" {
		return true
	}
	upper := strings.ToUpper(clean)
	if upper == "NETMAIL" || upper == "GENERAL" || upper == "ALL" {
		return true
	}
	c := e.activeClient()
	if c != nil {
		for _, a := range c.AreasList {
			if strings.EqualFold(strings.TrimSpace(a.Name), clean) {
				return true
			}
		}
	}
	return false
}

// SendBurnImageDM encrypts a local image file with a per-image key and sends it as a
// burn-after-unblur E2E DM. Strictly rejects public echo conference targets and immediately
// shreds the sender's local copy to a burned tombstone after publishing.
func (e *Engine) SendBurnImageDM(target, imagePath string, ttlSeconds int) error {
	validTTL, err := media.ValidateBurnTTL(ttlSeconds)
	if err != nil {
		return err
	}
	c := e.activeClient()
	if c == nil {
		return errors.New("client not initialized")
	}
	cleanTarget := strings.TrimSpace(target)
	if e.isEchoConferenceTarget(cleanTarget) {
		return errors.New("burn-after-unblur images are only allowed in 1-on-1 DMs and Secret Groups, not public echo conferences")
	}
	targetPK := e.resolveChatTargetPK(c, cleanTarget)
	if len(targetPK) != 64 {
		return fmt.Errorf("contact '%s' not found (burn-after-unblur requires an E2E DM peer)", target)
	}

	rawBytes, err := os.ReadFile(imagePath)
	if err != nil {
		return fmt.Errorf("read burn image: %w", err)
	}
	defer clear(rawBytes)

	bundle, err := media.EncryptBurnImage(rawBytes, validTTL)
	if err != nil {
		return err
	}

	expStr := strconv.FormatInt(time.Now().Unix()+86400, 10)
	extraTags := [][]string{
		{"burn-media", "1"},
		{"burn-id", bundle.BurnID},
		{"burn-ttl", strconv.Itoa(bundle.TTLSeconds)},
		{"burn-mime", bundle.MimeType},
		{"burn-key", bundle.KeyB64},
		{"burn-nonce", bundle.NonceB64},
		{"burn-sha256", bundle.CiphertextSHA256},
		{"burn-thumb", bundle.ThumbBlurB64},
		{"burn-cipher", bundle.CipherB64},
		{"expiration", expStr},
	}

	fallbackBody := fmt.Sprintf("🔥 Burn-after-unblur photo (%ds)", bundle.TTLSeconds)
	ok, msg := c.PostMessageWithOptions(targetPK, "Direct Message (E2E)", fallbackBody, true, "", "", extraTags)
	if !ok {
		return errors.New(msg)
	}

	// Sender-side immediate shredding: never retain plaintext or key locally after send.
	if c.Storage != nil {
		_ = c.Storage.ShredMessageBurnPayloadByBurnID(c.Storage.ProfileName, bundle.BurnID)
	}
	e.shredCachedDMBurnPayload("", bundle.BurnID)
	c.RefreshAreaMessages()
	c.MarkSnapshotDirty()
	return nil
}

// shredCachedDMBurnPayload wipes sensitive burn tags from any in-memory cached DM message.
func (e *Engine) shredCachedDMBurnPayload(msgID, burnID string) {
	c := e.activeClient()
	if c == nil {
		return
	}
	shredMsg := func(m *models.Message) {
		if m == nil || len(m.Tags) == 0 {
			return
		}
		matched := false
		if msgID != "" && m.ID == msgID {
			matched = true
		}
		if !matched && burnID != "" {
			for _, t := range m.Tags {
				if len(t) >= 2 && t[0] == "burn-id" && t[1] == burnID {
					matched = true
					break
				}
			}
		}
		if !matched {
			return
		}
		kept := make([][]string, 0, len(m.Tags)+1)
		hasBurned := false
		for _, t := range m.Tags {
			if len(t) == 0 {
				continue
			}
			switch t[0] {
			case "burn-key", "burn-nonce", "burn-cipher", "burn-thumb", "burn-url", "burn-sha256":
				continue
			case "burn-burned":
				hasBurned = true
			}
			kept = append(kept, t)
		}
		if !hasBurned {
			kept = append(kept, []string{"burn-burned", "1"})
		}
		m.Tags = kept
		m.Body = "🔥 Photo burned"
	}
	for _, m := range c.AreaRawMessages["NETMAIL"] {
		shredMsg(m)
	}
}

// findDMBurnTags extracts tags from raw_event_json or in-memory DM message.
func (e *Engine) findDMBurnTags(msgID string) ([][]string, error) {
	c := e.activeClient()
	if c == nil {
		return nil, errors.New("client not initialized")
	}
	if c.Storage != nil {
		if rawJSON, err := c.Storage.GetMessageRawEventJSON(c.Storage.ProfileName, msgID); err == nil && strings.TrimSpace(rawJSON) != "" {
			var ev struct {
				Tags [][]string `json:"tags"`
			}
			if json.Unmarshal([]byte(rawJSON), &ev) == nil && len(ev.Tags) > 0 {
				return ev.Tags, nil
			}
		}
	}
	for _, m := range c.AreaRawMessages["NETMAIL"] {
		if m != nil && m.ID == msgID && len(m.Tags) > 0 {
			return m.Tags, nil
		}
	}
	return nil, errors.New("burn media message not found")
}

// UnblurDMImage decrypts a burn-after-unblur DM image strictly in RAM, immediately shreds
// the persisted key/ciphertext from SQLite (preventing replay after crash), and registers
// a single-use volatile entry in media.DefaultBurnVault.
func (e *Engine) UnblurDMImage(msgID string) (burnID, oneShotToken, mimeType string, ttlSeconds int, plaintext []byte, err error) {
	c := e.activeClient()
	if c == nil {
		return "", "", "", 0, nil, errors.New("client not initialized")
	}
	tags, err := e.findDMBurnTags(msgID)
	if err != nil {
		return "", "", "", 0, nil, err
	}
	var (
		keyB64    string
		nonceB64  string
		cipherB64 string
		shaHex    string
		burnedTag bool
	)
	for _, t := range tags {
		if len(t) < 2 {
			continue
		}
		switch t[0] {
		case "burn-id":
			burnID = strings.TrimSpace(t[1])
		case "burn-ttl":
			ttlSeconds, _ = strconv.Atoi(strings.TrimSpace(t[1]))
		case "burn-mime":
			mimeType = strings.TrimSpace(t[1])
		case "burn-key":
			keyB64 = strings.TrimSpace(t[1])
		case "burn-nonce":
			nonceB64 = strings.TrimSpace(t[1])
		case "burn-cipher":
			cipherB64 = strings.TrimSpace(t[1])
		case "burn-sha256":
			shaHex = strings.TrimSpace(t[1])
		case "burn-burned":
			if t[1] == "1" || strings.EqualFold(t[1], "true") {
				burnedTag = true
			}
		}
	}
	if burnID == "" {
		return "", "", "", 0, nil, errors.New("message does not contain burn-after-unblur media")
	}
	if burnedTag || (c.Storage != nil && c.Storage.IsMediaBurned(c.Storage.ProfileName, burnID)) {
		return "", "", "", 0, nil, errors.New("photo already burned")
	}
	if keyB64 == "" || nonceB64 == "" || cipherB64 == "" {
		return "", "", "", 0, nil, errors.New("photo already burned")
	}
	if ttlSeconds <= 0 {
		ttlSeconds = 10
	}
	if mimeType == "" {
		mimeType = "image/jpeg"
	}

	plain, err := media.DecryptBurnImage(burnID, keyB64, nonceB64, shaHex, cipherB64)
	if err != nil {
		return "", "", "", 0, nil, err
	}

	// Immediately shred persisted payload & record permanent tombstone BEFORE returning plaintext,
	// so even a crash/kill during viewing cannot allow a second unblur.
	if c.Storage != nil {
		_ = c.Storage.ShredMessageBurnPayload(c.Storage.ProfileName, msgID, burnID)
	}
	e.shredCachedDMBurnPayload(msgID, burnID)
	c.MarkSnapshotDirty()

	// Store a copy in volatile RAM vault for Desktop one-shot /burn-media delivery + failsafe timer.
	// StoreForViewing takes ownership of vaultCopy and zeroes it upon consumption/expiry.
	vaultCopy := make([]byte, len(plain))
	copy(vaultCopy, plain)
	token, _, storeErr := media.DefaultBurnVault.StoreForViewing(burnID, mimeType, vaultCopy, ttlSeconds, func(_ string) {
		if c.Storage != nil {
			_ = c.Storage.ShredMessageBurnPayload(c.Storage.ProfileName, msgID, burnID)
		}
		e.shredCachedDMBurnPayload(msgID, burnID)
		c.MarkSnapshotDirty()
	})
	if storeErr != nil {
		clear(vaultCopy)
		clear(plain)
		return "", "", "", 0, nil, storeErr
	}

	return burnID, token, mimeType, ttlSeconds, plain, nil
}

// BurnDMImageNow immediately wipes any volatile RAM copy and ensures the SQLite tombstone is persisted.
func (e *Engine) BurnDMImageNow(msgID, burnID string) bool {
	burned := false
	if strings.TrimSpace(burnID) != "" {
		burned = media.DefaultBurnVault.BurnNow(burnID)
	}
	c := e.activeClient()
	if c != nil {
		if c.Storage != nil {
			if err := c.Storage.ShredMessageBurnPayload(c.Storage.ProfileName, msgID, burnID); err == nil {
				burned = true
			}
		}
		e.shredCachedDMBurnPayload(msgID, burnID)
		c.MarkSnapshotDirty()
	}
	return burned
}

// SecretGroupSendBurnImage encrypts a local image file and sends it as a burn-after-unblur photo
// to a Secret Group. Immediately shreds the sender's local copy to a burned tombstone.
func (e *Engine) SecretGroupSendBurnImage(groupID, imagePath string, ttlSeconds int) string {
	validTTL, err := media.ValidateBurnTTL(ttlSeconds)
	if err != nil {
		return fmt.Sprintf(`{"error":%q}`, err.Error())
	}
	c := e.activeClient()
	if c == nil || c.SecretGroups == nil {
		return `{"error":"Client not initialized"}`
	}
	rawBytes, err := os.ReadFile(imagePath)
	if err != nil {
		return fmt.Sprintf(`{"error":%q}`, err.Error())
	}
	defer clear(rawBytes)

	bundle, err := media.EncryptBurnImage(rawBytes, validTTL)
	if err != nil {
		return fmt.Sprintf(`{"error":%q}`, err.Error())
	}

	msg, err := c.SecretGroups.SendBurnImage(groupID, bundle)
	if err != nil {
		return fmt.Sprintf(`{"error":%q}`, err.Error())
	}
	if msg != nil && msg.BurnMedia != nil && c.Storage != nil {
		_ = c.Storage.MarkMediaBurned(c.Storage.ProfileName, msg.BurnMedia.BurnID)
	}
	known, _ := buildKnownAndSelf(c)
	safeMsg := SanitizeSecretGroupMessageForUI(msg, known)
	data, _ := json.Marshal(safeMsg)
	return string(data)
}

// SecretGroupUnblurImage decrypts a burn-after-unblur Secret Group image strictly in RAM,
// immediately shreds the stored group message payload & records a permanent tombstone,
// and stores a single-use volatile entry in media.DefaultBurnVault.
func (e *Engine) SecretGroupUnblurImage(groupID, msgID string) (burnID, oneShotToken, mimeType string, ttlSeconds int, plaintext []byte, err error) {
	c := e.activeClient()
	if c == nil || c.SecretGroups == nil {
		return "", "", "", 0, nil, errors.New("client not initialized")
	}
	bm, err := c.SecretGroups.GetBurnMediaPayload(groupID, msgID)
	if err != nil {
		return "", "", "", 0, nil, err
	}
	if c.Storage != nil && c.Storage.IsMediaBurned(c.Storage.ProfileName, bm.BurnID) {
		c.SecretGroups.ShredBurnImage(groupID, msgID, bm.BurnID)
		return "", "", "", 0, nil, errors.New("photo already burned")
	}

	plain, err := media.DecryptBurnImage(bm.BurnID, bm.KeyB64, bm.NonceB64, bm.CiphertextSHA256, bm.CipherB64)
	if err != nil {
		return "", "", "", 0, nil, err
	}

	// Immediately shred persisted Secret Group payload + SQLite tombstone BEFORE returning plaintext.
	c.SecretGroups.ShredBurnImage(groupID, msgID, bm.BurnID)
	if c.Storage != nil {
		_ = c.Storage.MarkMediaBurned(c.Storage.ProfileName, bm.BurnID)
	}

	ttl := bm.TTLSeconds
	if ttl <= 0 {
		ttl = 10
	}
	mime := bm.MimeType
	if mime == "" {
		mime = "image/jpeg"
	}

	vaultCopy := make([]byte, len(plain))
	copy(vaultCopy, plain)
	token, _, storeErr := media.DefaultBurnVault.StoreForViewing(bm.BurnID, mime, vaultCopy, ttl, func(_ string) {
		c.SecretGroups.ShredBurnImage(groupID, msgID, bm.BurnID)
		if c.Storage != nil {
			_ = c.Storage.MarkMediaBurned(c.Storage.ProfileName, bm.BurnID)
		}
	})
	if storeErr != nil {
		clear(vaultCopy)
		clear(plain)
		return "", "", "", 0, nil, storeErr
	}

	return bm.BurnID, token, mime, ttl, plain, nil
}

// SecretGroupBurnImageNow immediately wipes volatile RAM and ensures the Secret Group message is shredded.
func (e *Engine) SecretGroupBurnImageNow(groupID, msgID, burnID string) bool {
	burned := false
	if strings.TrimSpace(burnID) != "" {
		burned = media.DefaultBurnVault.BurnNow(burnID)
		secretgroups.MarkBurnedLocal(burnID)
	}
	c := e.activeClient()
	if c != nil {
		if c.SecretGroups != nil && c.SecretGroups.ShredBurnImage(groupID, msgID, burnID) {
			burned = true
		}
		if c.Storage != nil && strings.TrimSpace(burnID) != "" {
			_ = c.Storage.MarkMediaBurned(c.Storage.ProfileName, burnID)
		}
	}
	return burned
}
