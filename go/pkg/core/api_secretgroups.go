package core

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"sort"
	"strings"

	"nostr_bbs/pkg/client"
	"nostr_bbs/pkg/crypto"
	"nostr_bbs/pkg/media"
	"nostr_bbs/pkg/secretgroups"
	"nostr_bbs/pkg/voice"
)

func buildKnownAndSelf(c *client.NostrClient) (map[string]bool, string) {
	known := make(map[string]bool)
	var myPK string
	if c != nil && c.Storage != nil {
		known = c.Storage.KnownContactOrChatSet()
		myPK = strings.ToLower(strings.TrimSpace(c.Storage.Config.PubHex))
		if myPK == "" && c.Storage.Config.Npub != "" {
			if pk, err := crypto.ParseNostrAddress(c.Storage.Config.Npub); err == nil {
				myPK = strings.ToLower(strings.TrimSpace(pk))
			}
		}
	}
	return known, myPK
}

// SanitizeSecretGroupMessageForUI redacts SenderPK for unknown non-self participants in Secret Group UIs.
func SanitizeSecretGroupMessageForUI(msg *secretgroups.GroupMessage, known map[string]bool) *secretgroups.GroupMessage {
	if msg == nil {
		return nil
	}
	cp := *msg
	if cp.BurnMedia != nil {
		bm := *cp.BurnMedia
		// Never expose decryption keys, nonces, or ciphertext to UI layers.
		bm.KeyB64 = ""
		bm.NonceB64 = ""
		bm.CipherB64 = ""
		bm.CiphertextSHA256 = ""
		bm.CipherURL = ""
		if bm.Burned {
			bm.ThumbBlurB64 = ""
		}
		cp.BurnMedia = &bm
	}
	pk := strings.ToLower(strings.TrimSpace(cp.SenderPK))
	if cp.IsSelf {
		cp.CanOpenChat = false
		return &cp
	}
	if pk != "" && known[pk] {
		cp.CanOpenChat = true
		return &cp
	}
	cp.CanOpenChat = false
	cp.SenderPK = ""
	return &cp
}

// SanitizeSecretGroupMessagesForUI returns UI-safe copies of Secret Group messages.
func SanitizeSecretGroupMessagesForUI(c *client.NostrClient, msgs []*secretgroups.GroupMessage) []*secretgroups.GroupMessage {
	if msgs == nil {
		return nil
	}
	known, _ := buildKnownAndSelf(c)
	out := make([]*secretgroups.GroupMessage, 0, len(msgs))
	for _, m := range msgs {
		if sm := SanitizeSecretGroupMessageForUI(m, known); sm != nil {
			if !sm.IsSelf && sm.BurnMedia != nil && sm.BurnMedia.Burned {
				continue
			}
			out = append(out, sm)
		}
	}
	return out
}

// SanitizeSecretGroupForUI returns a UI-safe copy of a SecretGroup with non-contact member pubkeys redacted.
func SanitizeSecretGroupForUI(g *secretgroups.SecretGroup, known map[string]bool, myPK string) *secretgroups.SecretGroup {
	if g == nil {
		return nil
	}
	cp := *g
	cp.RulesVersion = g.EffectiveRulesVersion()
	if createdPK := strings.ToLower(strings.TrimSpace(cp.CreatedBy)); createdPK != "" && createdPK != myPK && !known[createdPK] {
		cp.CreatedBy = ""
	}
	if len(g.Members) > 0 {
		keys := make([]string, 0, len(g.Members))
		for k := range g.Members {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		sanitizedMembers := make(map[string]*secretgroups.GroupMember, len(g.Members))
		anonIdx := 0
		for _, k := range keys {
			m := g.Members[k]
			if m == nil {
				continue
			}
			mCopy := *m
			pk := strings.ToLower(strings.TrimSpace(mCopy.PubKey))
			if pk == "" {
				pk = strings.ToLower(strings.TrimSpace(k))
			}
			if pk != "" && pk == myPK {
				mCopy.CanOpenChat = false
				sanitizedMembers[k] = &mCopy
			} else if pk != "" && known[pk] {
				mCopy.CanOpenChat = true
				sanitizedMembers[k] = &mCopy
			} else {
				mCopy.CanOpenChat = false
				mCopy.PubKey = ""
				sanitizedMembers[fmt.Sprintf("anon_%d", anonIdx)] = &mCopy
				anonIdx++
			}
		}
		cp.Members = sanitizedMembers
	}
	if len(g.Messages) > 0 {
		msgs := make([]*secretgroups.GroupMessage, 0, len(g.Messages))
		for _, m := range g.Messages {
			if sm := SanitizeSecretGroupMessageForUI(m, known); sm != nil {
				msgs = append(msgs, sm)
			}
		}
		cp.Messages = msgs
	}
	return &cp
}

// SanitizeSecretGroupsForUI returns UI-safe copies of all joined Secret Groups.
func SanitizeSecretGroupsForUI(c *client.NostrClient, groups []*secretgroups.SecretGroup) []*secretgroups.SecretGroup {
	if groups == nil {
		return nil
	}
	known, myPK := buildKnownAndSelf(c)
	out := make([]*secretgroups.SecretGroup, 0, len(groups))
	for _, g := range groups {
		if sg := SanitizeSecretGroupForUI(g, known, myPK); sg != nil {
			out = append(out, sg)
		}
	}
	return out
}

// SanitizeSecretGroupVoiceStateForUI returns a UI-safe VoiceRoomState with unknown speaker pubkeys redacted.
func SanitizeSecretGroupVoiceStateForUI(c *client.NostrClient, st secretgroups.VoiceRoomState) secretgroups.VoiceRoomState {
	known, _ := buildKnownAndSelf(c)
	if len(st.Speakers) > 0 {
		speakers := make([]*secretgroups.VoiceSpeaker, 0, len(st.Speakers))
		for _, spk := range st.Speakers {
			if spk == nil {
				continue
			}
			sCopy := *spk
			pk := strings.ToLower(strings.TrimSpace(sCopy.PubKey))
			if pk != "" && known[pk] {
				sCopy.CanOpenChat = true
			} else {
				sCopy.CanOpenChat = false
				sCopy.PubKey = ""
			}
			speakers = append(speakers, &sCopy)
		}
		st.Speakers = speakers
	}
	return st
}

// SecretGroupsListJSON returns a JSON array of all joined secret groups.
func (e *Engine) SecretGroupsListJSON() string {
	e.mu.RLock()
	c := e.client
	e.mu.RUnlock()
	if c == nil || c.SecretGroups == nil {
		return "[]"
	}
	groups := SanitizeSecretGroupsForUI(c, c.SecretGroups.ListGroups())
	data, err := json.Marshal(groups)
	if err != nil {
		return "[]"
	}
	return string(data)
}

// SecretGroupCreate creates a new secret group with the given title (Rules v1 for legacy callers).
func (e *Engine) SecretGroupCreate(title string) string {
	e.mu.RLock()
	c := e.client
	e.mu.RUnlock()
	if c == nil || c.SecretGroups == nil {
		return `{"error":"Client not initialized"}`
	}
	g, err := c.SecretGroups.CreateGroup(title)
	if err != nil {
		return fmt.Sprintf(`{"error":%q}`, err.Error())
	}
	data, _ := json.Marshal(g)
	return string(data)
}

// SecretGroupCreateV2 creates a new admin-governed secret group (Rules v2).
func (e *Engine) SecretGroupCreateV2(title string) string {
	e.mu.RLock()
	c := e.client
	e.mu.RUnlock()
	if c == nil || c.SecretGroups == nil {
		return `{"error":"Client not initialized"}`
	}
	g, err := c.SecretGroups.CreateGroupV2(title)
	if err != nil {
		return fmt.Sprintf(`{"error":%q}`, err.Error())
	}
	data, _ := json.Marshal(g)
	return string(data)
}

// SecretGroupUpgradeToV2 irreversibly upgrades an existing Rules v1 group to Rules v2.
func (e *Engine) SecretGroupUpgradeToV2(groupID string) string {
	e.mu.RLock()
	c := e.client
	e.mu.RUnlock()
	if c == nil || c.SecretGroups == nil {
		return `{"error":"Client not initialized"}`
	}
	if err := c.SecretGroups.UpgradeGroupToV2(groupID); err != nil {
		return fmt.Sprintf(`{"error":%q}`, err.Error())
	}
	return `{"status":"ok"}`
}

// SecretGroupEnableEnvSig irreversibly enables mandatory inner author signatures (require_env_sig: true)
// on an existing Rules v2 secret group.
func (e *Engine) SecretGroupEnableEnvSig(groupID string) string {
	e.mu.RLock()
	c := e.client
	e.mu.RUnlock()
	if c == nil || c.SecretGroups == nil {
		return `{"error":"Client not initialized"}`
	}
	if err := c.SecretGroups.EnableGroupEnvSig(groupID); err != nil {
		return fmt.Sprintf(`{"error":%q}`, err.Error())
	}
	return `{"status":"ok"}`
}

// SecretGroupPromoteAdmin promotes an active member to admin in a Rules v2 group.
func (e *Engine) SecretGroupPromoteAdmin(groupID, memberPK string) string {
	e.mu.RLock()
	c := e.client
	e.mu.RUnlock()
	if c == nil || c.SecretGroups == nil {
		return `{"error":"Client not initialized"}`
	}
	if err := c.SecretGroups.PromoteAdmin(groupID, memberPK); err != nil {
		return fmt.Sprintf(`{"error":%q}`, err.Error())
	}
	return `{"status":"ok"}`
}

// SecretGroupDemoteAdmin demotes an active admin to member in a Rules v2 group.
func (e *Engine) SecretGroupDemoteAdmin(groupID, memberPK string) string {
	e.mu.RLock()
	c := e.client
	e.mu.RUnlock()
	if c == nil || c.SecretGroups == nil {
		return `{"error":"Client not initialized"}`
	}
	if err := c.SecretGroups.DemoteAdmin(groupID, memberPK); err != nil {
		return fmt.Sprintf(`{"error":%q}`, err.Error())
	}
	return `{"status":"ok"}`
}

// SecretGroupRemoveMember removes a member from a secret group and rotates keys.
func (e *Engine) SecretGroupRemoveMember(groupID, memberPK string) string {
	e.mu.RLock()
	c := e.client
	e.mu.RUnlock()
	if c == nil || c.SecretGroups == nil {
		return `{"error":"Client not initialized"}`
	}
	if err := c.SecretGroups.RemoveMember(groupID, memberPK); err != nil {
		return fmt.Sprintf(`{"error":%q}`, err.Error())
	}
	return `{"status":"ok"}`
}

// SecretGroupInvite invites a contact (by public key hex or npub) via NIP-59 Gift Wrap.
func (e *Engine) SecretGroupInvite(groupID, recipientPK string) string {
	e.mu.RLock()
	c := e.client
	e.mu.RUnlock()
	if c == nil || c.SecretGroups == nil {
		return `{"error":"Client not initialized"}`
	}
	if parsed, err := crypto.ParseNostrAddress(recipientPK); err == nil {
		recipientPK = parsed
	}
	err := c.SecretGroups.InviteMember(groupID, recipientPK)
	if err != nil {
		return fmt.Sprintf(`{"error":%q}`, err.Error())
	}
	return `{"status":"ok"}`
}

// SecretGroupIsLastAdmin reports whether the local user is the sole remaining admin in a Rules v2 group.
func (e *Engine) SecretGroupIsLastAdmin(groupID string) bool {
	e.mu.RLock()
	c := e.client
	e.mu.RUnlock()
	if c == nil || c.SecretGroups == nil {
		return false
	}
	return c.SecretGroups.IsLastAdmin(groupID)
}

// SecretGroupLeave leaves and deletes the secret group from local storage.
func (e *Engine) SecretGroupLeave(groupID string) string {
	e.mu.RLock()
	c := e.client
	e.mu.RUnlock()
	if c == nil || c.SecretGroups == nil {
		return `{"error":"Client not initialized"}`
	}
	err := c.SecretGroups.LeaveGroup(groupID)
	if err != nil {
		if err == secretgroups.ErrLastAdminHandoverRequired {
			return fmt.Sprintf(`{"error":%q,"last_admin":true}`, err.Error())
		}
		return fmt.Sprintf(`{"error":%q}`, err.Error())
	}
	return `{"status":"ok"}`
}

// SecretGroupForceLeave leaves a secret group even if the local user is the last admin.
func (e *Engine) SecretGroupForceLeave(groupID string) string {
	e.mu.RLock()
	c := e.client
	e.mu.RUnlock()
	if c == nil || c.SecretGroups == nil {
		return `{"error":"Client not initialized"}`
	}
	if err := c.SecretGroups.ForceLeaveGroup(groupID); err != nil {
		return fmt.Sprintf(`{"error":%q}`, err.Error())
	}
	return `{"status":"ok"}`
}

// SecretGroupMessagesJSON returns all messages for the specified group and marks them as read.
func (e *Engine) SecretGroupMessagesJSON(groupID string) string {
	e.mu.RLock()
	c := e.client
	e.mu.RUnlock()
	if c == nil || c.SecretGroups == nil {
		return "[]"
	}
	c.SecretGroups.MarkAsRead(groupID)
	msgs := SanitizeSecretGroupMessagesForUI(c, c.SecretGroups.GetMessages(groupID))
	if msgs == nil {
		return "[]"
	}
	data, err := json.Marshal(msgs)
	if err != nil {
		return "[]"
	}
	return string(data)
}

// SecretGroupSendMessage encrypts and publishes a message to the group's current epoch topic.
func (e *Engine) SecretGroupSendMessage(groupID, text string) string {
	e.mu.RLock()
	c := e.client
	e.mu.RUnlock()
	if c == nil || c.SecretGroups == nil {
		return `{"error":"Client not initialized"}`
	}
	msg, err := c.SecretGroups.SendMessage(groupID, text)
	if err != nil {
		return fmt.Sprintf(`{"error":%q}`, err.Error())
	}
	data, _ := json.Marshal(msg)
	return string(data)
}

// SecretGroupSendMessageWithReply encrypts and publishes a group message with an authenticated reply quote.
func (e *Engine) SecretGroupSendMessageWithReply(groupID, text, replyToID, replyNick, replySnippet string, replyPartial bool) string {
	e.mu.RLock()
	c := e.client
	e.mu.RUnlock()
	if c == nil || c.SecretGroups == nil {
		return `{"error":"Client not initialized"}`
	}
	var rq *secretgroups.ReplyQuote
	if strings.TrimSpace(replyToID) != "" {
		rq = &secretgroups.ReplyQuote{
			MessageID:  strings.TrimSpace(replyToID),
			SenderNick: replyNick,
			Snippet:    replySnippet,
			IsPartial:  replyPartial,
		}
	}
	msg, err := c.SecretGroups.SendMessageWithReply(groupID, text, rq)
	if err != nil {
		return fmt.Sprintf(`{"error":%q}`, err.Error())
	}
	data, _ := json.Marshal(msg)
	return string(data)
}

// SecretGroupSendFile streams an encrypted file to the group.
func (e *Engine) SecretGroupSendFile(groupID, filePath string) string {
	e.mu.RLock()
	c := e.client
	e.mu.RUnlock()
	if c == nil || c.SecretGroups == nil {
		return `{"error":"Client not initialized"}`
	}
	msg, err := c.SecretGroups.SendFile(groupID, filePath, nil)
	if err != nil {
		return fmt.Sprintf(`{"error":%q}`, err.Error())
	}
	data, _ := json.Marshal(msg)
	return string(data)
}

// SecretGroupDownloadFile reassembles an encrypted file stream and saves it to downloads.
func (e *Engine) SecretGroupDownloadFile(groupID, streamID string) string {
	e.mu.RLock()
	c := e.client
	dataDir := e.dataDir
	e.mu.RUnlock()
	if c == nil || c.SecretGroups == nil {
		return `{"ok":false,"error":"Client not initialized"}`
	}
	saveDir := filepath.Join(dataDir, "downloads")
	path, err := c.SecretGroups.DownloadFile(groupID, streamID, saveDir)
	if err != nil {
		res := map[string]interface{}{
			"ok":    false,
			"error": err.Error(),
		}
		if errors.Is(err, media.ErrBlossomBlocked) {
			res["blossom_blocked"] = true
		}
		b, _ := json.Marshal(res)
		return string(b)
	}
	b, _ := json.Marshal(map[string]interface{}{
		"ok":     true,
		"status": "ok",
		"path":   path,
	})
	return string(b)
}

// SecretGroupJoinVoice connects the user to the secret group's voice room.
func (e *Engine) SecretGroupJoinVoice(groupID string) string {
	return e.SecretGroupJoinVoiceWithOptions(groupID, false)
}

// SecretGroupJoinVoiceWithOptions connects to the secret group voice room with optional forced Codec2.
func (e *Engine) SecretGroupJoinVoiceWithOptions(groupID string, forceCodec2 bool) string {
	e.mu.RLock()
	c := e.client
	e.mu.RUnlock()
	if c == nil || c.SecretGroups == nil {
		return `{"error":"Client not initialized"}`
	}
	sess, err := c.SecretGroups.JoinVoiceWithOptions(groupID, forceCodec2)
	if err != nil {
		return fmt.Sprintf(`{"error":%q}`, err.Error())
	}
	st := SanitizeSecretGroupVoiceStateForUI(c, sess.GetState())
	data, _ := json.Marshal(st)
	return string(data)
}

// SecretGroupToggleForcedCodec toggles forced Codec2 operation for the active room.
func (e *Engine) SecretGroupToggleForcedCodec() string {
	e.mu.RLock()
	c := e.client
	e.mu.RUnlock()
	if c == nil || c.SecretGroups == nil {
		return `{"error":"Client not initialized"}`
	}
	sess := c.SecretGroups.GetActiveVoice()
	if sess == nil {
		return `{"error":"No active voice session"}`
	}
	if sess.InitialForcedCodec {
		st := SanitizeSecretGroupVoiceStateForUI(c, sess.GetState())
		data, _ := json.Marshal(st)
		return string(data)
	}
	sess.SetForcedCodec(!sess.ForcedCodec)
	fc := ""
	if sess.ForcedCodec {
		fc = "codec2_1200"
	}
	c.SecretGroups.BroadcastVoiceRoomRoute(sess.GroupID, sess.PrimaryRelay, sess.BackupRelay, false, "", fc)
	st := SanitizeSecretGroupVoiceStateForUI(c, sess.GetState())
	data, _ := json.Marshal(st)
	return string(data)
}

// SecretGroupLeaveVoice disconnects from the group voice room.
func (e *Engine) SecretGroupLeaveVoice() string {
	e.mu.RLock()
	c := e.client
	e.mu.RUnlock()
	if c != nil && c.SecretGroups != nil {
		c.SecretGroups.LeaveVoice()
	}
	return `{"status":"ok"}`
}

// SecretGroupVoiceStateJSON returns current voice room state as JSON.
func (e *Engine) SecretGroupVoiceStateJSON() string {
	e.mu.RLock()
	c := e.client
	e.mu.RUnlock()
	if c == nil || c.SecretGroups == nil {
		return `{"is_connected":false}`
	}
	sess := c.SecretGroups.GetActiveVoice()
	if sess == nil {
		return `{"is_connected":false}`
	}
	st := SanitizeSecretGroupVoiceStateForUI(c, sess.GetState())
	data, _ := json.Marshal(st)
	return string(data)
}

// SecretGroupCycleVoiceScrambler cycles scrambler mode for the active secret group voice room.
func (e *Engine) SecretGroupCycleVoiceScrambler() string {
	e.mu.RLock()
	c := e.client
	e.mu.RUnlock()
	if c != nil && c.SecretGroups != nil {
		return c.SecretGroups.CycleVoiceScrambler()
	}
	return voice.ScramblerOff
}

// SecretGroupSetMute updates microphone mute status in group voice.
func (e *Engine) SecretGroupSetMute(muted bool) string {
	e.mu.RLock()
	c := e.client
	e.mu.RUnlock()
	if c != nil && c.SecretGroups != nil {
		sess := c.SecretGroups.GetActiveVoice()
		if sess != nil {
			sess.SetMute(muted)
			return `{"status":"ok"}`
		}
	}
	return `{"error":"No active voice session"}`
}

// SecretGroupToggleMute toggles microphone mute and returns the new state.
func (e *Engine) SecretGroupToggleMute() bool {
	e.mu.RLock()
	c := e.client
	e.mu.RUnlock()
	if c != nil && c.SecretGroups != nil {
		sess := c.SecretGroups.GetActiveVoice()
		if sess != nil {
			return sess.ToggleMute()
		}
	}
	return true
}

// SecretGroupSetPTT updates Push-to-Talk active state.
func (e *Engine) SecretGroupSetPTT(active bool) string {
	e.mu.RLock()
	c := e.client
	e.mu.RUnlock()
	if c != nil && c.SecretGroups != nil {
		sess := c.SecretGroups.GetActiveVoice()
		if sess != nil {
			sess.SetPTT(active)
			return `{"status":"ok"}`
		}
	}
	return `{"error":"No active voice session"}`
}

// SecretGroupSetPTTMode enables or disables Push-to-Talk mode.
func (e *Engine) SecretGroupSetPTTMode(enabled bool) string {
	e.mu.RLock()
	c := e.client
	e.mu.RUnlock()
	if c != nil && c.SecretGroups != nil {
		sess := c.SecretGroups.GetActiveVoice()
		if sess != nil {
			sess.SetPTTMode(enabled)
			return `{"status":"ok"}`
		}
	}
	return `{"error":"No active voice session"}`
}

// SecretGroupTogglePTTMode toggles Push-to-Talk mode and returns current state.
func (e *Engine) SecretGroupTogglePTTMode() bool {
	e.mu.RLock()
	c := e.client
	e.mu.RUnlock()
	if c != nil && c.SecretGroups != nil {
		sess := c.SecretGroups.GetActiveVoice()
		if sess != nil {
			return sess.TogglePTTMode()
		}
	}
	return false
}

// SecretGroupEncodeVoiceChunk takes raw 16-bit 16kHz PCM from Android microphone and broadcasts the packet.
func (e *Engine) SecretGroupEncodeVoiceChunk(pcmB64 string) string {
	e.mu.RLock()
	c := e.client
	e.mu.RUnlock()
	if c == nil || c.SecretGroups == nil {
		return ""
	}
	sess := c.SecretGroups.GetActiveVoice()
	if sess == nil || !sess.IsConnected || sess.IsMuted {
		return ""
	}

	pcm, err := base64.StdEncoding.DecodeString(pcmB64)
	if err != nil || len(pcm) == 0 {
		return ""
	}

	if err := c.SecretGroups.PublishVoicePacket(pcm); err != nil {
		return err.Error()
	}
	return ""
}
