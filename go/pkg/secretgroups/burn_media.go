package secretgroups

import (
	"encoding/base64"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"

	"nostr_bbs/pkg/media"
)

var (
	burnedLocalMu  sync.RWMutex
	burnedLocalIDs = make(map[string]bool)
)

func shredBurnMediaPayload(bm *BurnMediaPayload, now int64) {
	if bm == nil {
		return
	}
	bm.KeyB64 = ""
	bm.NonceB64 = ""
	bm.CipherB64 = ""
	bm.CipherURL = ""
	bm.ThumbBlurB64 = ""
	bm.CiphertextSHA256 = ""
	bm.Burned = true
	if bm.BurnedAt == 0 {
		bm.BurnedAt = now
	}
}

func (m *Manager) isBurnedLocal(burnID string) bool {
	burnID = strings.TrimSpace(burnID)
	if burnID == "" {
		return false
	}
	burnedLocalMu.RLock()
	v := burnedLocalIDs[burnID]
	burnedLocalMu.RUnlock()
	return v
}

// MarkBurnedLocal records a burnID in the in-memory burned set to suppress re-import on relay re-sync.
func MarkBurnedLocal(burnID string) {
	burnID = strings.TrimSpace(burnID)
	if burnID == "" {
		return
	}
	burnedLocalMu.Lock()
	burnedLocalIDs[burnID] = true
	burnedLocalMu.Unlock()
}

// SendBurnImage encrypts and publishes a burn-after-unblur image inside a secret group.
// Immediately shreds the sender's local key/ciphertext after publication, retaining only a sent-burn tombstone.
func (m *Manager) SendBurnImage(groupID string, bundle *media.BurnImageBundle) (*GroupMessage, error) {
	if bundle == nil || strings.TrimSpace(bundle.BurnID) == "" || strings.TrimSpace(bundle.CipherB64) == "" {
		return nil, errors.New("invalid burn image bundle")
	}
	if _, err := media.ValidateBurnTTL(bundle.TTLSeconds); err != nil {
		return nil, err
	}

	nowTime := m.nowTime()
	now := nowTime.Unix()

	m.mu.Lock()
	g, ok := m.groups[groupID]
	if !ok {
		m.mu.Unlock()
		return nil, errors.New("group not found")
	}

	wireBurn := &BurnMediaPayload{
		BurnID:           bundle.BurnID,
		TTLSeconds:       bundle.TTLSeconds,
		MimeType:         bundle.MimeType,
		KeyB64:           bundle.KeyB64,
		NonceB64:         bundle.NonceB64,
		CiphertextSHA256: bundle.CiphertextSHA256,
		ThumbBlurB64:     bundle.ThumbBlurB64,
		CipherB64:        bundle.CipherB64,
	}

	fallbackText := fmt.Sprintf("🔥 Burn-after-unblur photo (%ds)", bundle.TTLSeconds)
	envelope := EncryptedGroupEnvelope{
		Version:    1,
		GroupID:    groupID,
		SenderPK:   m.pubKeyHex,
		SenderNick: m.nickname,
		Timestamp:  now,
		Type:       "burn_image",
		Content:    fallbackText,
		BurnMedia:  wireBurn,
	}

	encrypted, epochTopic, err := signAndEncryptGroupEnvelopeLocked(g, m.pubKeyHex, m.privKeyHex, &envelope, nowTime)
	m.mu.Unlock()
	if err != nil {
		return nil, fmt.Errorf("encrypt burn image envelope: %w", err)
	}

	contentB64 := base64.StdEncoding.EncodeToString(encrypted)

	// Attach NIP-40 expiration (24h) strictly for burn-image events so compliant relays drop them.
	expStr := strconv.FormatInt(now+86400, 10)
	ev, err := createSignedEphemeralEventAt(KindSecretGroupMessage, [][]string{
		{"t", epochTopic},
		{"expiration", expStr},
	}, contentB64, now)
	if err != nil {
		return nil, fmt.Errorf("create burn image event: %w", err)
	}

	if m.publishEventFn != nil {
		if err := m.publishEventFn(ev); err != nil {
			return nil, fmt.Errorf("publish burn image: %w", err)
		}
	}

	// Sender-side immediate shredding: retain only a sent-burn tombstone locally.
	MarkBurnedLocal(bundle.BurnID)
	tombstone := &BurnMediaPayload{
		BurnID:     bundle.BurnID,
		TTLSeconds: bundle.TTLSeconds,
		MimeType:   bundle.MimeType,
		Burned:     true,
		BurnedAt:   now,
	}
	msg := &GroupMessage{
		ID:         ev.ID,
		GroupID:    groupID,
		SenderPK:   m.pubKeyHex,
		SenderNick: m.nickname,
		Text:       "🔥 Photo burned",
		Timestamp:  now,
		BurnMedia:  tombstone,
		IsSelf:     true,
	}

	m.mu.Lock()
	if grp, exists := m.groups[groupID]; exists {
		grp.Messages = append(grp.Messages, msg)
		if now > grp.LastMessageTS {
			grp.LastMessageTS = now
		}
		grp.EpochMsgCount++
		m.seenMsgIDs[ev.ID] = true
	}
	m.mu.Unlock()

	m.notifyMessage(msg)
	_ = m.Save()

	return msg, nil
}

// GetBurnMediaPayload returns a copy of an unburned BurnMediaPayload from a group message.
func (m *Manager) GetBurnMediaPayload(groupID, msgID string) (*BurnMediaPayload, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	g, ok := m.groups[groupID]
	if !ok {
		return nil, errors.New("group not found")
	}
	for _, msg := range g.Messages {
		if msg != nil && msg.ID == msgID && msg.BurnMedia != nil {
			if msg.BurnMedia.Burned || m.isBurnedLocal(msg.BurnMedia.BurnID) {
				return nil, errors.New("photo already burned")
			}
			cp := *msg.BurnMedia
			return &cp, nil
		}
	}
	return nil, errors.New("burn media message not found")
}

// ShredBurnImage wipes key, nonce, ciphertext, and blur thumbnail from a group message and persists the tombstone.
func (m *Manager) ShredBurnImage(groupID, msgID, burnID string) bool {
	if strings.TrimSpace(burnID) != "" {
		MarkBurnedLocal(burnID)
	}
	now := m.nowTime().Unix()

	m.mu.Lock()
	g, ok := m.groups[groupID]
	if !ok {
		m.mu.Unlock()
		return false
	}
	shredded := false
	for _, msg := range g.Messages {
		if msg == nil || msg.BurnMedia == nil {
			continue
		}
		if (msgID != "" && msg.ID == msgID) || (burnID != "" && msg.BurnMedia.BurnID == burnID) {
			MarkBurnedLocal(msg.BurnMedia.BurnID)
			shredBurnMediaPayload(msg.BurnMedia, now)
			msg.Text = "🔥 Photo burned"
			shredded = true
		}
	}
	m.mu.Unlock()

	if shredded {
		_ = m.Save()
	}
	return shredded
}
