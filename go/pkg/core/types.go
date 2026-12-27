package core

import (
	"nostr_bbs/pkg/models"
)

// EventListener is implemented by UI layers (e.g. Android Kotlin or desktop event bridges)
// to receive asynchronous events from Core Engine.
type EventListener interface {
	OnNewMessage(area string, messageJSON string)
	OnIncomingDM(dmJSON string)
	OnIncomingFileOffer(offerJSON string)
	OnCallStateChanged(state string, peerNick string, duration string)
	OnCallAudioActivity(isMeSpeaking bool, isPeerSpeaking bool, myLevel int, peerLevel int)
	OnP2PTransferUpdate(fileId string, status string, progress float64, speed string)
	OnNetworkChanged(netName string, onionAddr string, torConnected bool)
	OnLogMessage(level string, message string)
}

// SecretGroupEventListener is implemented by UI layers to receive asynchronous secret group updates.
type SecretGroupEventListener interface {
	OnSecretGroupsUpdated()
	OnSecretGroupMessage(messageJSON string)
	OnSecretGroupVoiceState(voiceStateJSON string)
	OnSecretGroupVoiceAudio(pcmB64 string)
}

// APIResponse is the standard response envelope for mutations.
type APIResponse struct {
	OK      bool   `json:"ok"`
	Error   string `json:"error,omitempty"`
	Message string `json:"message,omitempty"`
}

// AreaItem represents an echo area or netmail folder.
type AreaItem struct {
	Name                 string `json:"name"`
	DisplayName          string `json:"display_name"`
	Description          string `json:"description,omitempty"`
	UnreadCount          int    `json:"unread_count"`
	UnreadReplyToMeCount int    `json:"unread_reply_to_me_count,omitempty"`
	TotalCount           int    `json:"total_count"`
	LastMessage          string `json:"last_message,omitempty"`
	LastTS               int64  `json:"last_ts,omitempty"`
	LastTime             string `json:"last_time,omitempty"`
}

// MessageItem represents a single message in an area or thread.
type MessageItem struct {
	ID              string                  `json:"id"`
	From            string                  `json:"from"`
	FromPK          string                  `json:"from_pk"`
	FromNpub        string                  `json:"from_npub,omitempty"`
	To              string                  `json:"to"`
	ToPK            string                  `json:"to_pk,omitempty"`
	ToNpub          string                  `json:"to_npub,omitempty"`
	Subject         string                  `json:"subject"`
	Body            string                  `json:"body"`
	FormattedDate   string                  `json:"formatted_date"`
	TS              int64                   `json:"ts"`
	IsE2E           bool                    `json:"is_e2e"`
	SecurityBadge   string                  `json:"security_badge,omitempty"`
	Status          string                  `json:"status"`
	HasAttachment   bool                    `json:"has_attachment"`
	AttachmentName  string                  `json:"attachment_name,omitempty"`
	AttachmentSize  string                  `json:"attachment_size,omitempty"`
	AttachmentPath  string                  `json:"attachment_path,omitempty"`
	ImageURL        string                  `json:"image_url,omitempty"`
	MediaAttachment *models.MediaAttachment `json:"media_attachment,omitempty"`
	CanDelete       bool                    `json:"can_delete"`
	IsOwn           bool                    `json:"is_own,omitempty"`
	IsPinned        bool                    `json:"is_pinned,omitempty"`
	IsReplyToMe     bool                    `json:"is_reply_to_me,omitempty"`
	ReplyToID       string                  `json:"reply_to_id,omitempty"`
	ReplyToAuthor   string                  `json:"reply_to_author,omitempty"`
	ReplyToSnippet  string                  `json:"reply_to_snippet,omitempty"`
	ReplyToIndex    int                     `json:"reply_to_index,omitempty"`
}


// ThreadItem represents a root thread with its replies.
type ThreadItem struct {
	Key           string        `json:"key"`
	Title         string        `json:"title"`
	RootAuthor    string        `json:"root_author"`
	FormattedDate string        `json:"formatted_date"`
	RepliesCount  int           `json:"replies_count"`
	Messages      []MessageItem `json:"messages"`
}

// TreeRowItem represents a flattened row in the hierarchical BBS tree view.
type TreeRowItem struct {
	ID                   string                  `json:"id"`
	MessageID            string                  `json:"message_id,omitempty"`
	ThreadKey            string                  `json:"thread_key"`
	ItemType             string                  `json:"item_type"` // "thread_root", "peer_root", "subthread_root", "thread_reply"
	Depth                int                     `json:"depth"`
	IsFolded             bool                    `json:"is_folded"`
	HasChildren          bool                    `json:"has_children"`
	Count                int                     `json:"count,omitempty"`
	ReplyCount           int                     `json:"reply_count,omitempty"`
	UnreadCount          int                     `json:"unread_count"`
	UnreadReplyToMeCount int                     `json:"unread_reply_to_me_count,omitempty"`
	IsLastReply          bool                    `json:"is_last_reply"`
	IsUnread             bool                    `json:"is_unread"`
	IsOwn                bool                    `json:"is_own"`
	HasOwnMessages       bool                    `json:"has_own_messages,omitempty"`
	IsReplyToMe          bool                    `json:"is_reply_to_me,omitempty"`
	IsE2E                bool                    `json:"is_e2e"`
	Area                 string                  `json:"area,omitempty"`
	From                 string                  `json:"from"`
	FromPK               string                  `json:"from_pk"`
	FromNpub             string                  `json:"from_npub,omitempty"`
	To                   string                  `json:"to,omitempty"`
	ToPK                 string                  `json:"to_pk,omitempty"`
	ToNpub               string                  `json:"to_npub,omitempty"`
	PeerPK               string                  `json:"peer_pk,omitempty"`
	FormattedDate        string                  `json:"formatted_date"`
	TS                   int64                   `json:"ts"`
	RootTS               int64                   `json:"root_ts,omitempty"`
	Subject              string                  `json:"subject"`
	FirstLine            string                  `json:"first_line,omitempty"`
	DisplayText          string                  `json:"display_text,omitempty"`
	Body                 string                  `json:"body,omitempty"`
	SecurityBadge        string                  `json:"security_badge,omitempty"`
	Status               string                  `json:"status"`
	HasAttachment        bool                    `json:"has_attachment"`
	IsVideo              bool                    `json:"is_video,omitempty"`
	IsAudio              bool                    `json:"is_audio,omitempty"`
	AttachmentName       string                  `json:"attachment_name,omitempty"`
	AttachmentSize       string                  `json:"attachment_size,omitempty"`
	AttachmentPath       string                  `json:"attachment_path,omitempty"`
	ImageURL             string                  `json:"image_url,omitempty"`
	MediaAttachment      *models.MediaAttachment `json:"media_attachment,omitempty"`
	CanDelete            bool                    `json:"can_delete"`
	IsPinned             bool                    `json:"is_pinned,omitempty"`
	ReplyToID            string                  `json:"reply_to_id,omitempty"`
	ReplyToAuthor        string                  `json:"reply_to_author,omitempty"`
	ReplyToSnippet       string                  `json:"reply_to_snippet,omitempty"`
	ReplyToIndex         int                     `json:"reply_to_index,omitempty"`
	LastReplyFrom        string                  `json:"last_reply_from,omitempty"`
	LastReplyTo          string                  `json:"last_reply_to,omitempty"`
	LastReplyText        string                  `json:"last_reply_text,omitempty"`
	LastReplyDate        string                  `json:"last_reply_date,omitempty"`
	LastReplyIsToMe      bool                    `json:"last_reply_is_to_me,omitempty"`
	Message              *MessageItem            `json:"message,omitempty"`
}

// ContactItem represents an entry in the contact address book.
type ContactItem struct {
	Nick        string `json:"nick"`
	PubKey      string `json:"pubkey"`
	Npub        string `json:"npub,omitempty"`
	Status      string `json:"status"` // "ONLINE", "AWAY", "OFFLINE"
	Label       string `json:"label"`
	LastMessage string `json:"last_message,omitempty"`
	LastTS      int64  `json:"last_ts,omitempty"`
	LastTime    string `json:"last_time,omitempty"`
	UnreadCount int    `json:"unread_count,omitempty"`
}

// DiscoveredUserItem represents a user discovered on the mesh/relays.
type DiscoveredUserItem struct {
	PubKey          string   `json:"pubkey"`
	Nickname        string   `json:"nickname"`
	Npub            string   `json:"npub"`
	LastSeen        int64    `json:"last_seen"`
	LastSeenStr     string   `json:"last_seen_str"`
	Relays          []string `json:"relays"`
	TotalDiscovered int      `json:"total_discovered"`
	IsOnline        bool     `json:"is_online"`
}

// CallInfoItem represents real-time status of a 1-on-1 P2P VoIP call.
type CallInfoItem struct {
	IsActive       bool   `json:"is_active"`
	IsCaller       bool   `json:"is_caller"`
	CallAnswered   bool   `json:"call_answered"`
	MyNick         string `json:"my_nick"`
	PeerNick       string `json:"peer_nick"`
	PeerPK         string `json:"peer_pk,omitempty"`
	PeerNpub       string `json:"peer_npub,omitempty"`
	Mode           string `json:"mode"`
	RouteSchema    string `json:"route_schema"`
	Relay          string `json:"relay,omitempty"`
	Duration       int    `json:"duration"`
	IsMeSpeaking   bool   `json:"is_me_speaking"`
	IsPeerSpeaking bool   `json:"is_peer_speaking"`
	MyLevel        int    `json:"my_level"`
	PeerLevel      int    `json:"peer_level"`
	IsMuted        bool   `json:"is_muted"`
	MicAmp         int    `json:"mic_amp"`
	ScramblerMode  string `json:"scrambler_mode"`
	IsPQC          bool   `json:"is_pqc"`
	TxCodec        string `json:"tx_codec,omitempty"`
	RxCodec        string `json:"rx_codec,omitempty"`
	ForcedCodec    bool   `json:"forced_codec,omitempty"`
}

// IncomingCallItem represents an incoming voice call alert.
type IncomingCallItem struct {
	Caller     string `json:"caller"`
	CallerNick string `json:"caller_nick,omitempty"`
	CallerPK   string `json:"caller_pk,omitempty"`
	CallerNpub string `json:"caller_npub,omitempty"`
	Mode       string `json:"mode"`
	IsPQC      bool   `json:"is_pqc"`
}

// IncomingDirectMessageItem represents a real-time incoming direct message notification.
type IncomingDirectMessageItem struct {
	ID        string `json:"id"`
	FromNick  string `json:"from_nick"`
	FromPK    string `json:"from_pk"`
	FromNpub  string `json:"from_npub,omitempty"`
	Subject   string `json:"subject"`
	Body      string `json:"body"`
	Snippet   string `json:"snippet"`
	Timestamp int64  `json:"timestamp"`
	DateStr   string `json:"date_str"`
	IsLive    bool   `json:"is_live"`
}

// ReplyQuoteItem represents verified reply-quote metadata on a chat message.
type ReplyQuoteItem struct {
	MessageID  string `json:"mid"`
	SenderNick string `json:"nick"`
	Snippet    string `json:"snippet"`
	IsPartial  bool   `json:"partial,omitempty"`
	Mismatch   bool   `json:"mismatch,omitempty"`
}

// ForwardMetaItem represents Echo-to-DM forwarded post metadata.
type ForwardMetaItem struct {
	Area       string `json:"area"`
	Author     string `json:"author"`
	EventID    string `json:"event_id"`
	Subject    string `json:"subject,omitempty"`
	Excerpt    string `json:"excerpt,omitempty"`
	Attachment string `json:"attachment,omitempty"`
	Commentary string `json:"commentary,omitempty"`
}

// BurnMediaItem represents UI-safe metadata for a burn-after-unblur image in a DM.
// Secret fields (key, nonce, ciphertext) are NEVER exposed in chat history DTOs.
type BurnMediaItem struct {
	BurnID       string `json:"burn_id"`
	TTLSeconds   int    `json:"ttl_seconds"`
	MimeType     string `json:"mime_type"`
	ThumbBlurB64 string `json:"thumb_blur_b64,omitempty"`
	Burned       bool   `json:"burned"`
	BurnedAt     int64  `json:"burned_at,omitempty"`
}

// ChatMessageItem represents a message inside a direct chat dialog.
type ChatMessageItem struct {
	ID             string           `json:"id"`
	TS             int64            `json:"ts"`
	From           string           `json:"from"`
	FromPK         string           `json:"from_pk"`
	FromNpub       string           `json:"from_npub,omitempty"`
	To             string           `json:"to"`
	Subject        string           `json:"subject,omitempty"`
	Body           string           `json:"body"`
	FormattedDate  string           `json:"formatted_date"`
	FormattedTime  string           `json:"formatted_time,omitempty"`
	IsE2E          bool             `json:"is_e2e"`
	SecurityBadge  string           `json:"security_badge,omitempty"`
	Status         string           `json:"status"`
	IsMine         bool             `json:"is_mine"`
	IsMe           bool             `json:"is_me"`
	HasAttachment  bool             `json:"has_attachment"`
	AttachmentName string           `json:"attachment_name,omitempty"`
	AttachmentPath string           `json:"attachment_path,omitempty"`
	ImageURL       string           `json:"image_url,omitempty"`
	CanDelete      bool             `json:"can_delete"`
	ReplyTo        *ReplyQuoteItem  `json:"reply_to,omitempty"`
	ForwardMeta    *ForwardMetaItem `json:"forward_meta,omitempty"`
	BurnMedia      *BurnMediaItem   `json:"burn_media,omitempty"`
}

// ChatDialogItem represents a single peer conversation in the direct messages dialog list.
type ChatDialogItem struct {
	PeerPK          string `json:"peer_pk"`
	PeerNick        string `json:"peer_nick"`
	PeerNpub        string `json:"peer_npub,omitempty"`
	LastMessage     string `json:"last_message"`
	LastDate        string `json:"last_date,omitempty"`
	LastMessageTime string `json:"last_message_time,omitempty"`
	LastTS          int64  `json:"last_ts,omitempty"`
	TS              int64  `json:"ts,omitempty"`
	UnreadCount     int    `json:"unread_count"`
	IsOnline        bool   `json:"is_online"`
	Status          string `json:"status,omitempty"` // "ONLINE", "AWAY", "OFFLINE"
}

// ChatHistoryResponse represents full chat conversation with a peer.
type ChatHistoryResponse struct {
	OK         bool              `json:"ok"`
	Error      string            `json:"error,omitempty"`
	ChatType   string            `json:"chat_type"` // "e2e" or "group"
	Title      string            `json:"title"`
	Subtitle   string            `json:"subtitle"`
	Target     string            `json:"target"`
	TargetNick string            `json:"target_nick,omitempty"`
	TargetPK   string            `json:"target_pk,omitempty"`
	TargetNpub string            `json:"target_npub,omitempty"`
	PeerOnline string            `json:"peer_online,omitempty"`
	Messages   []ChatMessageItem `json:"messages"`
}

// IncomingFileOfferItem represents an incoming P2P file offer.
type IncomingFileOfferItem struct {
	SessionID  string `json:"session_id"`
	FileName   string `json:"file_name"`
	FileSize   int64  `json:"file_size"`
	SenderNick string `json:"sender_nick"`
	SenderPK   string `json:"sender_pk"`
	SenderNpub string `json:"sender_npub,omitempty"`
	Text       string `json:"text,omitempty"`
}

// FileTransferProgressItem represents progress of an active P2P file transfer.
type FileTransferProgressItem struct {
	SessionID     string `json:"session_id"`
	FileName      string `json:"file_name"`
	FileSize      int64  `json:"file_size"`
	BytesDone     int64  `json:"bytes_done"`
	Percent       int    `json:"percent"`
	SpeedBytesSec int64  `json:"speed_bytes_sec"`
	IsComplete    bool   `json:"is_complete"`
	IsError       bool   `json:"is_error"`
	ErrorMsg      string `json:"error_msg,omitempty"`
	SavedPath     string `json:"saved_path,omitempty"`
	IsSender      bool   `json:"is_sender"`
}

// PrivacyOptionsItem holds privacy and stealth toggles.
type PrivacyOptionsItem struct {
	GiftWrap   bool `json:"gift_wrap"`
	BurnOnRead bool `json:"burn_on_read"`
	Ephemeral  bool `json:"ephemeral"`
}

// AccountItem represents a local Nostr profile account.
type AccountItem struct {
	ProfileName string `json:"profile_name"`
	Nickname    string `json:"nickname"`
	Npub        string `json:"npub"`
	PubHex      string `json:"pub_hex"`
	NetworkKey  string `json:"network_key"`
	IsActive    bool   `json:"is_active"`
}

// AppInfo represents the top-level application state for Desktop GUI or Web.
type AppInfo struct {
	StartupAccountPicker   bool                       `json:"startup_account_picker"`
	Nickname               string                     `json:"nickname"`
	ProfileName            string                     `json:"profile_name"`
	MyPubKey               string                     `json:"my_pubkey"`
	MyNpub                 string                     `json:"my_npub,omitempty"`
	NetworkKey             string                     `json:"network_key"`
	NetworkDisplayName     string                     `json:"network_display_name"`
	NetworkCreatorPK       string                     `json:"network_creator_pk,omitempty"`
	CanCreateArea          bool                       `json:"can_create_area"`
	AvailableNetworks      []string                   `json:"available_networks"`
	SavedNetworks          []models.SavedNetwork      `json:"saved_networks"`
	CurrentArea            string                     `json:"current_area"`
	CurrentAreaDisplayName string                     `json:"current_area_display_name"`
	ConnectedRelays        int                        `json:"connected_relays"`
	TotalRelays            int                        `json:"total_relays"`
	TorEnabled             bool                       `json:"tor_enabled"`
	TorRunning             bool                       `json:"tor_running"`
	TorProxyAddr           string                     `json:"tor_proxy_addr"`
	Areas                  []AreaItem                 `json:"areas"`
	Contacts               []ContactItem              `json:"contacts"`
	Threads                []ThreadItem               `json:"threads"`
	TreeVersion            int64                      `json:"tree_version"`
	TreeUnchanged          bool                       `json:"tree_unchanged"`
	TreeItems              []TreeRowItem              `json:"tree_items"`
	ActiveCall             *CallInfoItem              `json:"active_call,omitempty"`
	IncomingCall           *IncomingCallItem          `json:"incoming_call,omitempty"`
	IncomingDM             *IncomingDirectMessageItem `json:"incoming_dm,omitempty"`
	BlockedCount           int                        `json:"blocked_count"`
	IsAreaModerator        bool                       `json:"is_area_moderator"`
	ApplyModeratorBans     bool                       `json:"apply_moderator_bans"`
	TotalMessages          int                        `json:"total_messages"`
	TotalThreads           int                        `json:"total_threads"`
	GiftWrapMode           bool                       `json:"gift_wrap_mode"`
	GiftWrap               bool                       `json:"gift_wrap"`
	BurnOnReadMode         bool                       `json:"burn_on_read_mode"`
	BurnOnRead             bool                       `json:"burn_on_read"`
	EphemeralP2PMode       bool                       `json:"ephemeral_p2p_mode"`
	EphemeralP2P           bool                       `json:"ephemeral_p2p"`
	SoundTestAllowed       bool                       `json:"sound_test_allowed"`
	EchoMode               bool                       `json:"echo_mode"`
	IncomingFileOffer      *IncomingFileOfferItem     `json:"incoming_file_offer,omitempty"`
	ActiveTransfer         *FileTransferProgressItem  `json:"active_transfer,omitempty"`
	MediaHttpPort          int                        `json:"media_http_port,omitempty"`
	MediaServerURL         string                     `json:"media_server_url,omitempty"`
	SecurityMigrationNotice string                    `json:"security_migration_notice,omitempty"`
	DatabaseResetNotice    string                     `json:"database_reset_notice,omitempty"`
	UpdateStatus           map[string]interface{}     `json:"update_status,omitempty"`
}

