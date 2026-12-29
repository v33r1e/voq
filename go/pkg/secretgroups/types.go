package secretgroups

import (
	"sync"
	"time"
)

const (
	// KindSecretGroupMessage is used for encrypted group messages stored on relays.
	// Kind 42 (Channel Message) or Kind 1059 are standard; Kind 42 with #t tags is supported by all relays for storage.
	KindSecretGroupMessage = 42

	// KindSecretGroupVoice is used for real-time ephemeral voice packets (discarded immediately by relays, not stored).
	KindSecretGroupVoice = 20006

	// KindSecretGroupFileChunk is used for real-time ephemeral multicast file stream chunks.
	KindSecretGroupFileChunk = 20005

	// InvitePayloadType identifies group invite rumors in NIP-59 gift wraps (v1).
	InvitePayloadType = "nostr_secret_group_invite_v1"

	// InvitePayloadTypeV2 identifies v2 admin-governed group invite rumors in NIP-59 gift wraps.
	InvitePayloadTypeV2 = "nostr_secret_group_invite_v2"

	// RekeyPayloadType identifies group rekey rumors in NIP-59 gift wraps after a member leaves or is removed.
	RekeyPayloadType = "nostr_secret_group_rekey_v1"

	// RulesVersionV1 is the legacy flat group rules version.
	RulesVersionV1 = 1

	// RulesVersionV2 is the admin-governed group rules version.
	RulesVersionV2 = 2
)

// GroupMember represents a participant in the secret group.
type GroupMember struct {
	PubKey      string `json:"pubkey"`
	Nick        string `json:"nick"`
	JoinedAt    int64  `json:"joined_at"`
	Role        string `json:"role"` // "admin" or "member"
	CanOpenChat bool   `json:"can_open_chat,omitempty"`
}

// FileAttachmentNotice provides metadata to download an encrypted file stream or unified E2E media attachment.
type FileAttachmentNotice struct {
	StreamID     string `json:"stream_id"`
	FileName     string `json:"file_name"`
	FileSize     int64  `json:"file_size"`
	SHA256       string `json:"sha256"`
	StreamKeyHex string `json:"stream_key_hex"`
	LocalPath    string `json:"local_path,omitempty"`
	ThumbB64     string `json:"thumb_b64,omitempty"`
	MediaURL     string `json:"media_url,omitempty"`
}

// ReplyQuote holds quoted reply metadata for a secret group message.
// Sender public keys (pubkey/npub) are intentionally omitted to preserve non-contact key isolation.
type ReplyQuote struct {
	MessageID  string `json:"mid"`
	SenderNick string `json:"nick"`
	Snippet    string `json:"snippet"`
	IsPartial  bool   `json:"partial,omitempty"`
	Mismatch   bool   `json:"mismatch,omitempty"` // Local-only verification indicator, never signed on wire
}

// BurnMediaPayload holds encrypted burn-after-unblur image metadata inside a secret group message.
// Sensitive fields (KeyB64, NonceB64, CipherB64, CipherURL, ThumbBlurB64) are locally shredded upon burn.
type BurnMediaPayload struct {
	BurnID           string `json:"burn_id"`
	TTLSeconds       int    `json:"ttl_seconds"`
	MimeType         string `json:"mime_type"`
	KeyB64           string `json:"key_b64,omitempty"`
	NonceB64         string `json:"nonce_b64,omitempty"`
	CiphertextSHA256 string `json:"ciphertext_sha256,omitempty"`
	ThumbBlurB64     string `json:"thumb_blur_b64,omitempty"`
	CipherB64        string `json:"cipher_b64,omitempty"`
	CipherURL        string `json:"cipher_url,omitempty"`
	Burned           bool   `json:"burned,omitempty"`   // Local-only tombstone flag, never signed on wire
	BurnedAt         int64  `json:"burned_at,omitempty"` // Local-only timestamp, never signed on wire
}

// GroupMessage represents a decrypted message within a secret group.
type GroupMessage struct {
	ID          string                `json:"id"`
	GroupID     string                `json:"group_id"`
	SenderPK    string                `json:"sender_pk"`
	SenderNick  string                `json:"sender_nick"`
	Text        string                `json:"text"`
	Timestamp   int64                 `json:"timestamp"`
	Attachment  *FileAttachmentNotice `json:"attachment,omitempty"`
	ReplyTo     *ReplyQuote           `json:"reply_to,omitempty"`
	BurnMedia   *BurnMediaPayload     `json:"burn_media,omitempty"`
	IsSelf      bool                  `json:"is_self"`
	CanOpenChat bool                  `json:"can_open_chat,omitempty"`
}

// SecretGroup holds complete state for a zero-knowledge secret group.
type SecretGroup struct {
	ID              string                  `json:"id"`
	Title           string                  `json:"title"`
	MasterSecretHex string                  `json:"master_secret_hex"`
	CreatedAt       int64                   `json:"created_at"`
	CreatedBy       string                  `json:"created_by"`
	Members         map[string]*GroupMember `json:"members"`
	LastReadTS      int64                   `json:"last_read_ts"`
	UnreadCount     int                     `json:"unread_count"`
	IsActiveVoice   bool                    `json:"is_active_voice"`
	IsPQC           bool                    `json:"is_pqc"`
	LastMessageTS   int64                   `json:"last_message_ts"`

	Generation          int                          `json:"generation,omitempty"`
	RulesVersion        int                          `json:"rules_version,omitempty"`
	RequireEnvSig       bool                         `json:"require_env_sig,omitempty"`
	OldSecrets          []string                     `json:"old_secrets,omitempty"`
	EpochStartedAt      int64                        `json:"epoch_started_at,omitempty"`
	EpochMsgCount       int                          `json:"epoch_msg_count,omitempty"`
	EpochRekeyCreatedAt int64                        `json:"epoch_rekey_created_at,omitempty"`
	EpochRekeySenderPK  string                       `json:"epoch_rekey_sender_pk,omitempty"`
	GraceSecrets        []GraceSecretEntry           `json:"grace_secrets,omitempty"`
	SenderChains        map[string]*SenderChainState `json:"sender_chains,omitempty"`
	SkippedMsgKeys      []SkippedMsgKeyEntry         `json:"skipped_msg_keys,omitempty"`

	// Runtime & persisted message history
	mu       sync.RWMutex    `json:"-"`
	Messages []*GroupMessage `json:"messages,omitempty"`
}

// EffectiveRulesVersion returns the normalized rules version for a group (defaults to 1 when omitted or <= 1).
func (g *SecretGroup) EffectiveRulesVersion() int {
	if g == nil || g.RulesVersion <= RulesVersionV1 {
		return RulesVersionV1
	}
	return g.RulesVersion
}

// NormalizeRulesVersion normalizes a raw rules_version value (<= 1 defaults to 1).
func NormalizeRulesVersion(v int) int {
	if v <= RulesVersionV1 {
		return RulesVersionV1
	}
	return v
}

// SenderChainState tracks the current symmetric hash-ratchet state for a group sender in an epoch.
type SenderChainState struct {
	Generation  int    `json:"generation"`
	Step        uint32 `json:"step"`
	ChainKeyHex string `json:"chain_key_hex"`
}

// SkippedMsgKeyEntry caches a single-use skipped message key for out-of-order decryption.
type SkippedMsgKeyEntry struct {
	Generation int    `json:"generation"`
	SenderPK   string `json:"sender_pk"`
	Step       uint32 `json:"step"`
	MsgKeyHex  string `json:"msg_key_hex"`
}

// GraceSecretEntry tracks a superseded group master secret and when it was rotated out.
type GraceSecretEntry struct {
	SecretHex    string                       `json:"secret_hex"`
	SupersededAt int64                        `json:"superseded_at"`
	SenderChains map[string]*SenderChainState `json:"sender_chains,omitempty"`
}

// GroupInvitePayload is the JSON content sent inside NIP-59 Gift Wrap to invite a peer.
type GroupInvitePayload struct {
	Type            string                       `json:"type"`
	GroupID         string                       `json:"group_id"`
	Title           string                       `json:"title"`
	MasterSecretHex string                       `json:"master_secret_hex"`
	Generation      int                          `json:"generation,omitempty"`
	RulesVersion    int                          `json:"rules_version,omitempty"`
	RequireEnvSig   bool                         `json:"require_env_sig,omitempty"`
	SenderChains    map[string]*SenderChainState `json:"sender_chains,omitempty"`
	InviterNick     string                       `json:"inviter_nick"`
	InviterPK       string                       `json:"inviter_pk"`
	CreatedBy       string                       `json:"created_by,omitempty"`
	CreatedAt       int64                        `json:"created_at"`
	Members         map[string]*GroupMember      `json:"members,omitempty"`
	IsPQC           bool                         `json:"is_pqc,omitempty"`
}

// GroupRekeyPayload is the JSON content sent inside NIP-59 Gift Wrap when rotating secrets upon member leave/removal.
type GroupRekeyPayload struct {
	Type               string                  `json:"type"`
	GroupID            string                  `json:"group_id"`
	Title              string                  `json:"title"`
	NewMasterSecretHex string                  `json:"new_master_secret_hex"`
	Generation         int                     `json:"generation"`
	RulesVersion       int                     `json:"rules_version,omitempty"`
	RequireEnvSig      bool                    `json:"require_env_sig,omitempty"`
	ExcludedPK         string                  `json:"excluded_pk"`
	SenderPK           string                  `json:"sender_pk"`
	SenderNick         string                  `json:"sender_nick"`
	CreatedAt          int64                   `json:"created_at"`
	Members            map[string]*GroupMember `json:"members,omitempty"`
	IsPQC              bool                    `json:"is_pqc,omitempty"`
}

// EncryptedGroupEnvelope represents the payload published to blind epoch topics.
type EncryptedGroupEnvelope struct {
	Version    int                   `json:"v"`
	GroupID    string                `json:"gid"`
	SenderPK   string                `json:"spk"`
	SenderNick string                `json:"snick"`
	Seq        uint64                `json:"seq"`
	Timestamp  int64                 `json:"ts"`
	Type       string                `json:"type"` // "text", "file", "leave"
	Content    string                `json:"content,omitempty"`
	File       *FileAttachmentNotice `json:"file,omitempty"`
	ReplyTo    *ReplyQuote           `json:"reply_to,omitempty"`
	BurnMedia  *BurnMediaPayload     `json:"burn_media,omitempty"`
	AuthorSig  string                `json:"sig,omitempty"` // 64-byte hex BIP-340 Schnorr signature
}

// VoiceSpeaker tracks a participant currently speaking in the group voice room.
type VoiceSpeaker struct {
	SpeakerID    string                `json:"speaker_id"`
	Nick         string                `json:"nick"`
	PubKey       string                `json:"pubkey"`
	CanOpenChat  bool                  `json:"can_open_chat,omitempty"`
	LastActive   time.Time             `json:"-"`
	LastSpeaking time.Time             `json:"-"`
	AudioLevel   float32               `json:"audio_level"`
	IsSpeaking   bool                  `json:"is_speaking"`
	IsMuted      bool                  `json:"is_muted"`
	CodecMode    string                `json:"codec_mode,omitempty"` // "codec2" or "adpcm"
	Pipeline     *SpeakerAudioPipeline `json:"-"`
}

// VoiceRoomRoutePayload conveys the negotiated 2-relay streaming route for the voice room.
type VoiceRoomRoutePayload struct {
	Action       string `json:"action"` // "VOICE_ROOM_ROUTE" or "VOICE_ROOM_MIGRATE"
	GroupID      string `json:"group_id"`
	PrimaryRelay string `json:"primary_relay"`
	BackupRelay  string `json:"backup_relay"`
	OldPrimary   string `json:"old_primary,omitempty"`
	HostPubKey   string `json:"host_pubkey"`
	Timestamp    int64  `json:"ts"`
	ForcedCodec  string `json:"forced_codec,omitempty"` // "codec2_1200" or empty
}

// VoiceRoomConstrainedPayload signals degraded network health from a participant.
type VoiceRoomConstrainedPayload struct {
	Action    string `json:"action"` // "VOICE_ROOM_CONSTRAINED"
	GroupID   string `json:"group_id"`
	SpeakerID string `json:"speaker_id"`
	Reason    string `json:"reason"` // e.g. "loss:18%", "tor:1"
	Timestamp int64  `json:"ts"`
}

// VoiceRoomState provides UI snapshots of the group voice room.
type VoiceRoomState struct {
	GroupID            string          `json:"group_id"`
	GroupTitle         string          `json:"group_title"`
	IsConnected        bool            `json:"is_connected"`
	IsMuted            bool            `json:"is_muted"`
	PTTMode            bool            `json:"ptt_mode"`
	IsPTT              bool            `json:"is_ptt"`
	SpeakerCount       int             `json:"speaker_count"`
	Speakers           []*VoiceSpeaker `json:"speakers"`
	ActiveSpeaker      string          `json:"active_speaker,omitempty"`
	PrimaryRelay       string          `json:"primary_relay,omitempty"`
	BackupRelay        string          `json:"backup_relay,omitempty"`
	IsHost             bool            `json:"is_host"`
	CodecMode          string          `json:"codec_mode"` // "adpcm" (HD 64k) or "codec2" (Codec2 1.2k)
	ForcedCodec        bool            `json:"forced_codec"`
	InitialForcedCodec bool            `json:"initial_forced_codec"` // true if room locked in Codec2 from start
	IsConstrained      bool            `json:"is_constrained"`
	RxCodec            string          `json:"rx_codec,omitempty"` // "codec2" or "adpcm"
	TxCodec            string          `json:"tx_codec,omitempty"` // "codec2" or "adpcm"
	ScramblerMode      string          `json:"scrambler_mode"`     // "off", "deep", "robot", "radio"
	IsPQC              bool            `json:"is_pqc"`
}

