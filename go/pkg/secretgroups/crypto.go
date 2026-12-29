package secretgroups

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"nostr_bbs/pkg/clock"
	"nostr_bbs/pkg/crypto"
)

// GenerateMasterSecret generates a fresh cryptographically secure 256-bit secret.
func GenerateMasterSecret() ([]byte, error) {
	b := make([]byte, 32)
	if _, err := io.ReadFull(rand.Reader, b); err != nil {
		return nil, fmt.Errorf("failed to generate random secret: %w", err)
	}
	return b, nil
}

// DeriveGroupID computes a deterministic 32-byte group identifier from the master secret.
func DeriveGroupID(masterSecret []byte) string {
	h := sha256.Sum256(append([]byte("nostr:secret_group:id:"), masterSecret...))
	return hex.EncodeToString(h[:])
}

// DeriveGroupEncryptionKey derives a specific symmetric key using HMAC-SHA256.
func DeriveGroupEncryptionKey(masterSecret []byte, purpose string) []byte {
	mac := hmac.New(sha256.New, masterSecret)
	mac.Write([]byte("nostr:secret_group:key:" + purpose))
	return mac.Sum(nil)
}

// ComputeEpochTopic computes the blind rendezvous topic string for a specific date (UTC).
func ComputeEpochTopic(masterSecret []byte, dateStr string) string {
	mac := hmac.New(sha256.New, masterSecret)
	mac.Write([]byte("nostr:secret_group:epoch:" + dateStr))
	// Prefix with "sg_" so it can be easily identified in subscription filters
	return "sg_" + hex.EncodeToString(mac.Sum(nil)[:16])
}

// ComputeEpochTopics returns a sliding window of blind rendezvous topics (past 30 days through tomorrow)
// to guarantee reliable message reception and history loading despite client offline periods and clock differences.
func ComputeEpochTopics(masterSecret []byte, now time.Time) []string {
	utc := now.UTC()
	topics := make([]string, 0, 32)
	seen := make(map[string]bool)

	// Past 30 days through tomorrow (+1)
	for d := -30; d <= 1; d++ {
		dateStr := utc.AddDate(0, 0, d).Format("2006-01-02")
		top := ComputeEpochTopic(masterSecret, dateStr)
		if !seen[top] {
			seen[top] = true
			topics = append(topics, top)
		}
	}
	return topics
}

// ComputeCurrentEpochTopic returns the publishing topic for the current UTC date.
func ComputeCurrentEpochTopic(masterSecret []byte) string {
	return ComputeEpochTopic(masterSecret, clock.Now().UTC().Format("2006-01-02"))
}

// ComputeVoiceTopic computes the ephemeral blind topic for group voice packets.
func ComputeVoiceTopic(masterSecret []byte) string {
	mac := hmac.New(sha256.New, masterSecret)
	mac.Write([]byte("nostr:secret_group:voice_room"))
	return "sgv_" + hex.EncodeToString(mac.Sum(nil)[:16])
}

// ComputeStreamTopic computes the blind topic for an encrypted file stream.
func ComputeStreamTopic(masterSecret []byte, streamID string) string {
	mac := hmac.New(sha256.New, masterSecret)
	mac.Write([]byte("nostr:secret_group:stream:" + streamID))
	return "sgs_" + hex.EncodeToString(mac.Sum(nil)[:16])
}

// EncryptGroupPayload encrypts plaintext using AES-256-GCM with a random 12-byte nonce.
// Returns nonce + ciphertext + tag.
func EncryptGroupPayload(key []byte, plaintext []byte) ([]byte, error) {
	if len(key) != 32 {
		return nil, errors.New("group key must be 32 bytes")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}

	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return nil, fmt.Errorf("failed to read random nonce: %w", err)
	}

	ciphertext := gcm.Seal(nonce, nonce, plaintext, nil)
	return ciphertext, nil
}

// DecryptGroupPayload decrypts ciphertext using AES-256-GCM.
func DecryptGroupPayload(key []byte, data []byte) ([]byte, error) {
	if len(key) != 32 {
		return nil, errors.New("group key must be 32 bytes")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}

	nonceSize := gcm.NonceSize()
	if len(data) < nonceSize {
		return nil, errors.New("data too short for GCM nonce")
	}

	nonce, ciphertext := data[:nonceSize], data[nonceSize:]
	plaintext, err := gcm.Open(nil, nonce, ciphertext, nil)
	if err != nil {
		return nil, fmt.Errorf("decryption failed: %w", err)
	}

	return plaintext, nil
}

// MemZero overwrites a byte slice with zeros so expired key material does not linger in memory.
func MemZero(b []byte) {
	for i := range b {
		b[i] = 0
	}
}

// DeriveTopicSecret derives the epoch topic & header root secret from an epoch master secret.
// Keeping TopicSecret separate from initial sender chains ensures that compromising TopicSecret
// does not allow deriving ratcheted message keys.
func DeriveTopicSecret(epochRoot []byte) []byte {
	mac := hmac.New(sha256.New, epochRoot)
	mac.Write([]byte("nostr:secret_group:topic_secret"))
	return mac.Sum(nil)
}

// DeriveHeaderKey derives the symmetric key used to encrypt Version 2 ratchet headers.
func DeriveHeaderKey(topicSecret []byte) []byte {
	mac := hmac.New(sha256.New, topicSecret)
	mac.Write([]byte("nostr:secret_group:header_key"))
	return mac.Sum(nil)
}

// DeriveInitialSenderChain derives the step-0 ChainKey for senderPK within an epoch.
func DeriveInitialSenderChain(epochRoot []byte, senderPK string) []byte {
	mac := hmac.New(sha256.New, epochRoot)
	mac.Write([]byte("nostr:secret_group:chain:" + strings.ToLower(strings.TrimSpace(senderPK))))
	return mac.Sum(nil)
}

// RatchetSenderChain advances a 32-byte sender ChainKey by one step, returning the single-use
// 32-byte MsgKey and the next 32-byte ChainKey.
func RatchetSenderChain(chainKey []byte) (msgKey []byte, nextChainKey []byte, err error) {
	if len(chainKey) != 32 {
		return nil, nil, errors.New("chain key must be 32 bytes")
	}
	msgMac := hmac.New(sha256.New, chainKey)
	msgMac.Write([]byte("nostr:secret_group:msg_key"))
	msgKey = msgMac.Sum(nil)

	nextMac := hmac.New(sha256.New, chainKey)
	nextMac.Write([]byte("nostr:secret_group:next_chain"))
	nextChainKey = nextMac.Sum(nil)
	return msgKey, nextChainKey, nil
}

// RatchetMessageHeader carries the epoch-header-encrypted metadata for Version 2 ratcheted messages.
type RatchetMessageHeader struct {
	Version    int    `json:"v"`
	Generation int    `json:"gen"`
	SenderPK   string `json:"spk"`
	Step       uint32 `json:"step"`
}

// SealRatchetedPayload frames and encrypts a Version 2 ratcheted group message:
// 'S','R' | uint16(len(encHdr)) | AES-GCM(headerKey, hdr) | AES-GCM(msgKey, bodyPlaintext).
func SealRatchetedPayload(headerKey, msgKey []byte, header RatchetMessageHeader, bodyPlaintext []byte) ([]byte, error) {
	header.Version = 2
	hdrJSON, err := json.Marshal(header)
	if err != nil {
		return nil, err
	}
	encHdr, err := EncryptGroupPayload(headerKey, hdrJSON)
	if err != nil {
		return nil, err
	}
	if len(encHdr) > 0xFFFF {
		return nil, errors.New("ratchet header too large")
	}
	encBody, err := EncryptGroupPayload(msgKey, bodyPlaintext)
	if err != nil {
		return nil, err
	}

	frame := make([]byte, 4+len(encHdr)+len(encBody))
	frame[0] = 'S'
	frame[1] = 'R'
	binary.BigEndian.PutUint16(frame[2:4], uint16(len(encHdr)))
	copy(frame[4:], encHdr)
	copy(frame[4+len(encHdr):], encBody)
	return frame, nil
}

// OpenRatchetedHeader attempts to parse and decrypt a Version 2 ratcheted frame header using headerKey.
// Returns (header, encryptedBody, true) on success.
func OpenRatchetedHeader(headerKey, frame []byte) (RatchetMessageHeader, []byte, bool) {
	var hdr RatchetMessageHeader
	if len(frame) < 5 || frame[0] != 'S' || frame[1] != 'R' {
		return hdr, nil, false
	}
	hdrLen := int(binary.BigEndian.Uint16(frame[2:4]))
	if hdrLen <= 0 || 4+hdrLen >= len(frame) {
		return hdr, nil, false
	}
	encHdr := frame[4 : 4+hdrLen]
	encBody := frame[4+hdrLen:]
	hdrJSON, err := DecryptGroupPayload(headerKey, encHdr)
	if err != nil {
		return hdr, nil, false
	}
	if err := json.Unmarshal(hdrJSON, &hdr); err != nil || hdr.Version != 2 {
		return RatchetMessageHeader{}, nil, false
	}
	return hdr, encBody, true
}

// GroupEnvelopeSigDomain is the domain separation tag for inner Kind 42 author signatures.
const GroupEnvelopeSigDomain = "voq-sg-env-sig-v1"

func writeLenPrefixedStr(h io.Writer, s string) {
	var lenBuf [4]byte
	binary.BigEndian.PutUint32(lenBuf[:], uint32(len(s)))
	_, _ = h.Write(lenBuf[:])
	_, _ = h.Write([]byte(s))
}

// ComputeGroupEnvelopeSigDigest computes the 32-byte canonical SHA-256 digest signed by
// an EncryptedGroupEnvelope's author. It binds GroupID, epoch Generation, ratchet Step,
// normalized SenderPK, Type, Timestamp, Seq, Content, and canonical File metadata.
func ComputeGroupEnvelopeSigDigest(env *EncryptedGroupEnvelope, generation int, step uint32) []byte {
	h := sha256.New()
	writeLenPrefixedStr(h, GroupEnvelopeSigDomain)
	if env == nil {
		return h.Sum(nil)
	}
	writeLenPrefixedStr(h, strings.TrimSpace(env.GroupID))
	var numBuf [8]byte
	binary.BigEndian.PutUint64(numBuf[:], uint64(generation))
	_, _ = h.Write(numBuf[:])
	var stepBuf [4]byte
	binary.BigEndian.PutUint32(stepBuf[:], step)
	_, _ = h.Write(stepBuf[:])
	writeLenPrefixedStr(h, strings.ToLower(strings.TrimSpace(env.SenderPK)))
	writeLenPrefixedStr(h, env.Type)
	binary.BigEndian.PutUint64(numBuf[:], uint64(env.Timestamp))
	_, _ = h.Write(numBuf[:])
	binary.BigEndian.PutUint64(numBuf[:], env.Seq)
	_, _ = h.Write(numBuf[:])
	writeLenPrefixedStr(h, env.Content)
	if env.File != nil {
		_, _ = h.Write([]byte{1})
		writeLenPrefixedStr(h, env.File.StreamID)
		writeLenPrefixedStr(h, env.File.FileName)
		binary.BigEndian.PutUint64(numBuf[:], uint64(env.File.FileSize))
		_, _ = h.Write(numBuf[:])
		writeLenPrefixedStr(h, env.File.SHA256)
		writeLenPrefixedStr(h, env.File.StreamKeyHex)
		writeLenPrefixedStr(h, env.File.ThumbB64)
	} else {
		_, _ = h.Write([]byte{0})
	}
	if env.ReplyTo != nil {
		_, _ = h.Write([]byte{2})
		writeLenPrefixedStr(h, strings.TrimSpace(env.ReplyTo.MessageID))
		writeLenPrefixedStr(h, env.ReplyTo.SenderNick)
		writeLenPrefixedStr(h, env.ReplyTo.Snippet)
		if env.ReplyTo.IsPartial {
			_, _ = h.Write([]byte{1})
		} else {
			_, _ = h.Write([]byte{0})
		}
	}
	if env.BurnMedia != nil {
		_, _ = h.Write([]byte{3})
		writeLenPrefixedStr(h, strings.TrimSpace(env.BurnMedia.BurnID))
		binary.BigEndian.PutUint64(numBuf[:], uint64(env.BurnMedia.TTLSeconds))
		_, _ = h.Write(numBuf[:])
		writeLenPrefixedStr(h, env.BurnMedia.MimeType)
		writeLenPrefixedStr(h, env.BurnMedia.KeyB64)
		writeLenPrefixedStr(h, env.BurnMedia.NonceB64)
		writeLenPrefixedStr(h, env.BurnMedia.CiphertextSHA256)
		writeLenPrefixedStr(h, env.BurnMedia.CipherURL)
	}
	// Tag byte 4: strictly conditional on non-empty MediaURL so legacy envelopes without MediaURL
	// produce a 100% byte-identical canonical signature digest.
	if env.File != nil && strings.TrimSpace(env.File.MediaURL) != "" {
		_, _ = h.Write([]byte{4})
		writeLenPrefixedStr(h, strings.TrimSpace(env.File.MediaURL))
	}
	return h.Sum(nil)
}

// SignGroupEnvelope computes and attaches a BIP-340 Schnorr signature (AuthorSig) to env
// using the sender's 32-byte hex secp256k1 private key.
func SignGroupEnvelope(env *EncryptedGroupEnvelope, generation int, step uint32, privKeyHex string) error {
	if env == nil {
		return errors.New("nil group envelope")
	}
	privBytes, err := hex.DecodeString(strings.TrimSpace(privKeyHex))
	if err != nil || len(privBytes) != 32 {
		return errors.New("invalid sender private key for envelope signature")
	}
	defer MemZero(privBytes)
	digest := ComputeGroupEnvelopeSigDigest(env, generation, step)
	sigBytes, err := crypto.SchnorrSign(digest, privBytes, nil)
	if err != nil {
		return fmt.Errorf("failed to sign group envelope: %w", err)
	}
	env.AuthorSig = hex.EncodeToString(sigBytes)
	return nil
}

// VerifyGroupEnvelopeSig verifies the BIP-340 Schnorr AuthorSig on env against env.SenderPK
// and the authenticated (generation, step) context.
func VerifyGroupEnvelopeSig(env *EncryptedGroupEnvelope, generation int, step uint32) bool {
	if env == nil {
		return false
	}
	sigHex := strings.TrimSpace(env.AuthorSig)
	pkHex := strings.ToLower(strings.TrimSpace(env.SenderPK))
	if len(sigHex) != 128 || len(pkHex) != 64 {
		return false
	}
	sigBytes, err := hex.DecodeString(sigHex)
	if err != nil || len(sigBytes) != 64 {
		return false
	}
	pubBytes, err := hex.DecodeString(pkHex)
	if err != nil || len(pubBytes) != 32 {
		return false
	}
	digest := ComputeGroupEnvelopeSigDigest(env, generation, step)
	return crypto.SchnorrVerify(digest, pubBytes, sigBytes)
}


