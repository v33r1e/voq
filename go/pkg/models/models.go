package models

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"time"
)

const (
	BBS_NETWORK_TAG             = "nostr_bbs_network_v1"
	DOWNLOAD_DIR                = "downloads"
	KIND_USER_AREAS_LIST        = 30005
	BBS_USER_AREAS_D_TAG_PREFIX = "bbs_areas_"
	KIND_GIFT_WRAP              = 1059
	KIND_SEAL                   = 13
	KIND_RUMOR                  = 14
	KIND_EPHEMERAL_DM           = 20004
	KIND_NETWORK_DIRECTORY      = 30382
	DIRECTORY_D_TAG             = "network_directory"
	KIND_SIGNED_PREKEY          = 30078
	SPK_D_TAG                   = "voq_spk_v1"
)

var DEFAULT_RELAYS = []string{
	"wss://relay.damus.io",
	"wss://relay.primal.net",
	"wss://relay.nostr.net",
	"wss://nostr.data.haus",
	"wss://relay.satlantis.io",
	"wss://nostr.oxtr.dev",
	"wss://relay.notoshi.win",
	"wss://relay.nostr.wirednet.jp",
	"wss://relay.snort.social",
}

func init() {
	if env := os.Getenv("NOSTR_BBS_RELAYS"); env != "" {
		var list []string
		for _, r := range strings.Split(env, ",") {
			if trimmed := strings.TrimSpace(r); trimmed != "" {
				list = append(list, trimmed)
			}
		}
		if len(list) > 0 {
			DEFAULT_RELAYS = list
		}
	}
}

// GetDefaultRelays returns relays from NOSTR_BBS_RELAYS env var if set, otherwise DEFAULT_RELAYS.
func GetDefaultRelays() []string {
	if env := os.Getenv("NOSTR_BBS_RELAYS"); env != "" {
		var list []string
		for _, r := range strings.Split(env, ",") {
			if trimmed := strings.TrimSpace(r); trimmed != "" {
				list = append(list, trimmed)
			}
		}
		if len(list) > 0 {
			return list
		}
	}
	return DEFAULT_RELAYS
}

// Dedicated streaming relays verified for 25 fps unbuffered VoIP audio streaming (Kind 20004 & 20006)
var DEFAULT_VOICE_RELAYS = []string{
	"wss://relay.snort.social",
	"wss://purplerelay.com",
	"wss://nos.lol",
	"wss://nostr.mom",
}

// GetDefaultVoiceRelays returns dedicated high-throughput, low-latency streaming relays for VoIP audio.
func GetDefaultVoiceRelays() []string {
	if env := os.Getenv("NOSTR_BBS_VOICE_RELAYS"); env != "" {
		var list []string
		for _, r := range strings.Split(env, ",") {
			if trimmed := strings.TrimSpace(r); trimmed != "" {
				list = append(list, trimmed)
			}
		}
		if len(list) > 0 {
			return list
		}
	}
	return DEFAULT_VOICE_RELAYS
}

// IsRelayAllowed checks if a relay URL is permitted under the current environment constraints.
func IsRelayAllowed(relayURL string) bool {
	env := os.Getenv("NOSTR_BBS_RELAYS")
	if env == "" {
		return true
	}
	normTarget := strings.TrimSuffix(strings.TrimSpace(relayURL), "/")
	for _, r := range strings.Split(env, ",") {
		normAllowed := strings.TrimSuffix(strings.TrimSpace(r), "/")
		if strings.EqualFold(normTarget, normAllowed) {
			return true
		}
	}
	return false
}

var DEFAULT_ECHOAREAS = []string{
	"NETMAIL",
	"NOSTR.GENERAL",
	"LINUX",
	"CRYPTO",
	"HARDWARE",
}

// Nostr Event (NIP-01)
type Event struct {
	ID        string     `json:"id"`
	PubKey    string     `json:"pubkey"`
	CreatedAt int64      `json:"created_at"`
	Kind      int        `json:"kind"`
	Tags      [][]string `json:"tags"`
	Content   string     `json:"content"`
	Sig       string     `json:"sig"`
}

func CanonicalJSON(v interface{}) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimRight(buf.Bytes(), "\n"), nil
}

func (e *Event) ComputeID() string {
	tags := e.Tags
	if tags == nil {
		tags = make([][]string, 0)
	}
	ser := []interface{}{
		0,
		e.PubKey,
		e.CreatedAt,
		e.Kind,
		tags,
		e.Content,
	}
	rawJSON, err := CanonicalJSON(ser)
	if err != nil {
		rawJSON, _ = json.Marshal(ser)
	}
	hash := sha256.Sum256(rawJSON)
	return hex.EncodeToString(hash[:])
}

func (e *Event) ToJSON() string {
	if e == nil {
		return ""
	}
	b, err := json.Marshal(e)
	if err != nil {
		return ""
	}
	return string(b)
}

// Saved Network representation (Name and Secret Key)
type SavedNetwork struct {
	Name      string `json:"name"`                 // e.g. "Team Alpha" or "Nostr BBS Global"
	Key       string `json:"key"`                  // e.g. "alpha_secret_998" or "nostr_bbs_network_v1"
	CreatorPK string `json:"creator_pk,omitempty"` // Nostr hex public key of the network creator / coordinator
}

// NetworkMeta stores on-disk metadata for an isolated network (saved in network.json)
type NetworkMeta struct {
	Name      string `json:"name"`
	Key       string `json:"key"`
	CreatorPK string `json:"creator_pk,omitempty"`
	CreatedAt int64  `json:"created_at,omitempty"`
}

type SavedNetworkList []SavedNetwork

func (s *SavedNetworkList) UnmarshalJSON(data []byte) error {
	var list []SavedNetwork
	if err := json.Unmarshal(data, &list); err == nil && len(list) > 0 && list[0].Key != "" {
		*s = list
		return nil
	}
	var strList []string
	if err := json.Unmarshal(data, &strList); err == nil {
		res := make([]SavedNetwork, 0, len(strList))
		for _, k := range strList {
			cleanKey := SanitizeNetworkKey(k)
			if cleanKey != "" {
				name := cleanKey
				if cleanKey == BBS_NETWORK_TAG {
					name = "Public Nostr BBS"
				}
				res = append(res, SavedNetwork{Name: name, Key: cleanKey})
			}
		}
		*s = res
		return nil
	}
	return nil
}

// Local Account Information
type LocalAccount struct {
	ProfileName string `json:"profile_name"`
	Nickname    string `json:"nickname"`
	PubKey      string `json:"pubkey"`
	PubHex      string `json:"pubkey_hex,omitempty"`
	PrivKey     string `json:"-"` // Security: Never serialize private keys into profiles.json or API JSON
	PrivHex     string `json:"-"` // Security: Never serialize private keys into profiles.json or API JSON
	Npub        string `json:"npub"`
	NetworkKey  string `json:"network_key"`
	NetworkName string `json:"network_name,omitempty"`
	DefaultArea string `json:"default_area,omitempty"`
	RelayCount  int    `json:"relay_count,omitempty"`
	Path        string `json:"path,omitempty"`
	DBPath      string `json:"db_path,omitempty"`
}

// Profile Configuration
type ProfileConfig struct {
	Nickname      string           `json:"nickname"`
	PrivHex       string           `json:"privkey_hex"`
	PubHex        string           `json:"pubkey_hex"`
	Npub          string           `json:"npub"`
	Area          string           `json:"default_area,omitempty"`
	Relays        []string         `json:"relays,omitempty"`
	NetworkKey    string           `json:"network_key,omitempty"`
	SavedNetworks SavedNetworkList `json:"saved_networks,omitempty"`
}

func (p *ProfileConfig) UnmarshalJSON(data []byte) error {
	type Alias ProfileConfig
	var raw struct {
		Alias
		PrivKeyHex string `json:"privkey_hex"`
		PrivHex    string `json:"priv_hex"`
		PrivKey    string `json:"privkey"`
		PubKeyHex  string `json:"pubkey_hex"`
		PubHex     string `json:"pub_hex"`
		PubKey     string `json:"pubkey"`
		AreaAlt    string `json:"area"`
		DefArea    string `json:"default_area"`
		NetKeyAlt  string `json:"net_key"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	*p = ProfileConfig(raw.Alias)
	if p.PrivHex == "" {
		if raw.PrivKeyHex != "" {
			p.PrivHex = raw.PrivKeyHex
		} else if raw.PrivHex != "" {
			p.PrivHex = raw.PrivHex
		} else if raw.PrivKey != "" {
			p.PrivHex = raw.PrivKey
		}
	}
	if p.PubHex == "" {
		if raw.PubKeyHex != "" {
			p.PubHex = raw.PubKeyHex
		} else if raw.PubHex != "" {
			p.PubHex = raw.PubHex
		} else if raw.PubKey != "" {
			p.PubHex = raw.PubKey
		}
	}
	if p.Area == "" {
		if raw.DefArea != "" {
			p.Area = raw.DefArea
		} else if raw.AreaAlt != "" {
			p.Area = raw.AreaAlt
		}
	}
	if p.NetworkKey == "" && raw.NetKeyAlt != "" {
		p.NetworkKey = raw.NetKeyAlt
	}
	return nil
}

// SanitizeNetworkKey cleans a network key string for safe filesystem and protocol usage
func SanitizeNetworkKey(key string) string {
	key = strings.TrimSpace(key)
	if IsDefaultNetwork(key) {
		return DefaultNetworkKey()
	}

	// Check if key contains non-ASCII characters (e.g. UTF-8 accents, emoji, etc.)
	hasNonASCII := false
	for _, r := range key {
		if r > 127 || !((r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '-' || r == '.' || r == ':') {
			hasNonASCII = true
			break
		}
	}
	if hasNonASCII {
		// Non-ASCII, Cyrillic, or emoji secret key: derive safe deterministic hex tag
		h := sha256.Sum256([]byte(key))
		return fmt.Sprintf("net_%x", h[:16])
	}

	var sb strings.Builder
	for _, r := range strings.ToLower(key) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '_' || r == '-' || r == '.' || r == ':' {
			sb.WriteRune(r)
		} else {
			sb.WriteRune('_')
		}
	}
	res := strings.Trim(sb.String(), "._-:")
	// Prevent single-digit or overly short network keys from colliding with common Nostr hashtags (e.g. "1", "2")
	if len(res) < 3 || res == "" {
		h := sha256.Sum256([]byte(key))
		return fmt.Sprintf("net_%x", h[:16])
	}
	return res
}

// GenerateRandomNetworkKey generates a cryptographically secure 64-character hex key (32 bytes random)
func GenerateRandomNetworkKey() string {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// Address Book Peer
type Peer struct {
	Nick     string `json:"nick"`
	PubKey   string `json:"pubkey"`
	AddedAt  int64  `json:"added_at"`
	Source   string `json:"source,omitempty"`
	LastSeen int64  `json:"last_seen,omitempty"`
}

// DirectoryEntry represents a member entry in the Open Address Book
type DirectoryEntry struct {
	Nick       string `json:"nick"`
	PubKey     string `json:"pubkey"`
	Npub       string `json:"npub"`
	NetworkKey string `json:"network_key,omitempty"`
	About      string `json:"about,omitempty"`
	UpdatedAt  int64  `json:"updated_at"`
	IsSelf     bool   `json:"is_self"`
	Source     string `json:"source,omitempty"`
}

// Echo Area
type EchoArea struct {
	ID                   string `json:"id"`
	Name                 string `json:"name"`
	Description          string `json:"description"`
	Rules                string `json:"rules,omitempty"`
	CreatedAt            int64  `json:"created_at"`
	IsAutoDetected       bool   `json:"is_auto_detected"`
	TopicCount           int    `json:"topic_count"`
	UnreadCount          int    `json:"unread_count,omitempty"`
	UnreadReplyToMeCount int    `json:"unread_reply_to_me_count,omitempty"`
	TotalCount           int    `json:"total_count,omitempty"`
	ModeratorPK          string `json:"moderator_pk,omitempty"`
	PinnedMsgID          string `json:"pinned_msg_id,omitempty"`
	LastMessage          string `json:"last_message,omitempty"`
	LastTS               int64  `json:"last_ts,omitempty"`
	LastTime             string `json:"last_time,omitempty"`
}

// UserAreasPayload represents the serialized NIP-51 payload stored in Kind 30005
type UserAreasPayload struct {
	Version    int         `json:"version"`
	NetworkKey string      `json:"network_key"`
	UpdatedAt  int64       `json:"updated_at"`
	Areas      []*EchoArea `json:"areas"`
}

// Blocked User (Kill-file / Twit-list / Moderation Ban)
type BlockedUser struct {
	PubKey         string `json:"pubkey"`
	Nick           string `json:"nick"`
	Reason         string `json:"reason,omitempty"`
	BlockedAt      int64  `json:"blocked_at"`
	IsModeratorBan bool   `json:"is_moderator_ban,omitempty"`
	Area           string `json:"area,omitempty"` // empty if blocked globally
}

// MediaAttachment represents an encrypted or plain NIP-94 external media reference
type MediaAttachment struct {
	URL         string `json:"url"`          // Full URL including #key=... or #v=2&k2=...
	DownloadURL string `json:"download_url"` // Direct server download URL
	Version     int    `json:"version,omitempty"`
	ChunkSize   int64  `json:"chunk_size,omitempty"`
	KeyHex      string `json:"key_hex,omitempty"`
	NonceHex    string `json:"nonce_hex,omitempty"`
	OriginalX   string `json:"sha256,omitempty"`
	MimeType    string `json:"mime_type,omitempty"`
	FileName    string `json:"file_name,omitempty"`
	Size        int64  `json:"size,omitempty"`
	IsVideo     bool   `json:"is_video,omitempty"`
	IsAudio     bool   `json:"is_audio,omitempty"`
}

// BBS Message in memory
type Message struct {
	ID              string                 `json:"id"`
	Type            string                 `json:"type"` // "ECHOMAIL", "NETMAIL (E2E)", "⚡ LIVE P2P"
	From            string                 `json:"from"`
	FromPK          string                 `json:"from_pk"`
	To              string                 `json:"to"`
	Subj            string                 `json:"subj"`
	DateStr         string                 `json:"date_str"`
	TS              int64                  `json:"ts"`
	SortTS          int64                  `json:"sort_ts,omitempty"`
	IsLive          bool                   `json:"-"`
	Body            string                 `json:"body"`
	IsE2E           bool                   `json:"is_e2e"`
	IsGroupChat     bool                   `json:"is_group_chat"`
	PeerPK          string                 `json:"peer_pk,omitempty"`
	PeerNick        string                 `json:"peer_nick,omitempty"`
	IsRead          bool                   `json:"is_read"`
	ImageAttachment map[string]interface{} `json:"image_attachment,omitempty"`
	MediaAttachment *MediaAttachment       `json:"media_attachment,omitempty"`
	Tags            [][]string             `json:"tags,omitempty"`
	Status          string                 `json:"status"` // "pending" or "sent"
	RawEventJSON    string                 `json:"raw_event_json,omitempty"`
	IsPinned        bool                   `json:"is_pinned,omitempty"`
}

// GetReplyToID extracts the parent message ID from Nostr NIP-10 'e' tags.
func (m *Message) GetReplyToID() string {
	if m == nil || len(m.Tags) == 0 {
		return ""
	}
	fallbackID := ""
	for _, t := range m.Tags {
		if len(t) >= 2 && t[0] == "e" && t[1] != "" {
			if len(t) >= 4 && strings.EqualFold(t[3], "reply") {
				return t[1]
			}
			fallbackID = t[1]
		}
	}
	return fallbackID
}

// FirstMeaningfulLine returns the first non-empty, non-quoted, non-tearline line of the message body.
func (m *Message) FirstMeaningfulLine() string {
	if m == nil || m.Body == "" {
		return ""
	}
	for _, line := range strings.Split(m.Body, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, ">") {
			continue
		}
		if strings.HasPrefix(trimmed, "--- ") || strings.HasPrefix(trimmed, " * Origin:") {
			continue
		}
		return trimmed
	}
	return ""
}

// IsReplyToUser checks whether the message is addressed to or replies to the given user (by pubkey, npub, nickname, or own message IDs).
func (m *Message) IsReplyToUser(myPKHex, myNpub, myNick string, ownMsgIDs map[string]bool) bool {
	if m == nil {
		return false
	}
	// Never mark a user's own message as a reply to themselves
	if myPKHex != "" && strings.EqualFold(m.FromPK, myPKHex) {
		return false
	}
	if myNick != "" && !strings.EqualFold(myNick, "All") && strings.EqualFold(m.From, myNick) && m.FromPK == "" {
		return false
	}

	toTrim := strings.TrimSpace(m.To)
	if toTrim != "" && !strings.EqualFold(toTrim, "All") {
		if myPKHex != "" && strings.EqualFold(toTrim, myPKHex) {
			return true
		}
		if myNpub != "" && strings.EqualFold(toTrim, myNpub) {
			return true
		}
		if myNick != "" && strings.EqualFold(toTrim, myNick) {
			return true
		}
	}

	// Check NIP-10 'p' or 'to' tags
	for _, t := range m.Tags {
		if len(t) >= 2 {
			if t[0] == "p" && myPKHex != "" && strings.EqualFold(t[1], myPKHex) {
				return true
			}
			if strings.EqualFold(t[0], "to") {
				if (myPKHex != "" && strings.EqualFold(t[1], myPKHex)) ||
					(myNpub != "" && strings.EqualFold(t[1], myNpub)) ||
					(myNick != "" && !strings.EqualFold(myNick, "All") && strings.EqualFold(t[1], myNick)) {
					return true
				}
			}
		}
	}

	// Check if ReplyToID points to one of the user's own messages in the thread
	if len(ownMsgIDs) > 0 {
		replyID := m.GetReplyToID()
		if replyID != "" && ownMsgIDs[replyID] {
			return true
		}
	}

	// Check for @myNick mention in non-quoted body lines
	if myNick != "" && len(myNick) >= 2 && !strings.EqualFold(myNick, "All") {
		mentionLower := "@" + strings.ToLower(myNick)
		for _, line := range strings.Split(m.Body, "\n") {
			trimmed := strings.TrimSpace(line)
			if trimmed == "" || strings.HasPrefix(trimmed, ">") {
				continue
			}
			lowerLine := strings.ToLower(trimmed)
			if idx := strings.Index(lowerLine, mentionLower); idx != -1 {
				afterIdx := idx + len(mentionLower)
				if afterIdx >= len(lowerLine) {
					return true
				}
				nextCh := lowerLine[afterIdx]
				if (nextCh < 'a' || nextCh > 'z') && (nextCh < '0' || nextCh > '9') && nextCh != '_' {
					return true
				}
			}
		}
	}

	return false
}

// Incoming Direct Message popup notification
type IncomingDMNotification struct {
	ID       string `json:"id"`
	FromNick string `json:"from_nick"`
	FromPK   string `json:"from_pk"`
	Subject  string `json:"subject"`
	Body     string `json:"body"`
	Snippet  string `json:"snippet"`
	DateStr  string `json:"date_str"`
	TS       int64  `json:"ts"`
	IsLive   bool   `json:"is_live"`
}

func FormatTimestamp(ts int64) string {
	if ts == 0 {
		return time.Now().Format("02 Jan 06 15:04")
	}
	return time.Unix(ts, 0).Format("02 Jan 06 15:04")
}

func NormalizeTopicKey(subj string) string {
	s := strings.TrimSpace(subj)
	for strings.HasPrefix(strings.ToLower(s), "re:") || strings.HasPrefix(strings.ToLower(s), "re :") {
		idx := strings.Index(s, ":")
		if idx != -1 && idx+1 < len(s) {
			s = strings.TrimSpace(s[idx+1:])
		} else {
			break
		}
	}
	if s == "" {
		return "No subject"
	}
	return s
}

// FormatDisplayArea strips the network prefix from an echo area name when inside a secret network.
func FormatDisplayArea(areaName string, networkKey string) string {
	if areaName == "NETMAIL" || areaName == "" {
		return areaName
	}
	if IsDefaultNetwork(networkKey) {
		return areaName
	}
	netName := networkKey
	if idx := strings.Index(netName, ":"); idx != -1 {
		netName = netName[:idx]
	}
	prefix := strings.ToUpper(SanitizeNetworkKey(netName))
	if prefix == "" {
		return areaName
	}
	upperArea := strings.ToUpper(areaName)
	if strings.HasPrefix(upperArea, prefix+".") {
		return areaName[len(prefix)+1:]
	}
	if strings.HasPrefix(upperArea, prefix+"_") {
		return areaName[len(prefix)+1:]
	}
	return areaName
}

// FormatNetworkGeneralArea builds the standard default echo area name "<NET_NAME>-GENERAL" for a secret network.
func FormatNetworkGeneralArea(netName string) string {
	clean := strings.ToUpper(strings.TrimSpace(netName))
	clean = strings.ReplaceAll(clean, " ", "_")
	clean = strings.TrimSuffix(clean, "-GENERAL")
	clean = strings.TrimSuffix(clean, ".GENERAL")
	clean = strings.Trim(clean, ".-_")
	if clean == "" {
		return "GENERAL"
	}
	// If it's a raw directory hash (e.g. net_d8c7381d5cf7747f), shorten it
	if strings.HasPrefix(strings.ToLower(clean), "net_") && len(clean) > 8 {
		clean = clean[:12]
	}
	// Limit prefix length so total name "<clean>-GENERAL" fits in 40 runes
	runes := []rune(clean)
	if len(runes) > 30 {
		runes = runes[:30]
		clean = strings.Trim(string(runes), ".-_")
	}
	return fmt.Sprintf("%s-GENERAL", clean)
}

// DetermineSecurityBadge returns the privacy mode badge string for a specific message.
func DetermineSecurityBadge(m *Message) string {
	if m == nil || !m.IsE2E {
		return ""
	}
	isPQ := false
	if strings.Contains(m.Body, "⚛️ PQC") {
		isPQ = true
	}
	for _, t := range m.Tags {
		if len(t) >= 2 && (strings.EqualFold(t[0], "pq") || strings.EqualFold(t[0], "pqc")) && (t[1] == "true" || t[1] == "1") {
			isPQ = true
			break
		}
	}

	for _, t := range m.Tags {
		if len(t) >= 2 {
			if strings.EqualFold(t[0], "ratchet") && (t[1] == "true" || t[1] == "1") {
				if isPQ {
					return "🔄 ⚛️ PFS"
				}
				return "🔄 PFS"
			}
			if strings.EqualFold(t[0], "burn") && (t[1] == "true" || t[1] == "1") {
				if isPQ {
					return "🔥 ⚛️ PQC"
				}
				return "🔥 Burn"
			}
			if strings.EqualFold(t[0], "ephemeral") && (t[1] == "true" || t[1] == "1") {
				if isPQ {
					return "⚡ ⚛️ PQC"
				}
				return "⚡ Eph"
			}
			if strings.EqualFold(t[0], "wrap") && (t[1] == "true" || t[1] == "1") {
				if isPQ {
					return "🛡️ ⚛️ PQC"
				}
				return "🛡️ Wrap"
			}
		}
	}
	if isPQ {
		return "⚛️ PQC"
	}
	upperType := strings.ToUpper(m.Type)
	if strings.Contains(upperType, "EPHEMERAL") {
		return "⚡ Eph"
	}
	if strings.Contains(upperType, "WRAP") || strings.Contains(upperType, "GIFT") {
		return "🛡️ Wrap"
	}
	if strings.Contains(upperType, "BURN") {
		return "🔥 Burn"
	}
	return "🔒 E2E"
}


