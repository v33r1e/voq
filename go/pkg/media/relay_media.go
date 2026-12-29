package media

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"nostr_bbs/pkg/crypto"
	"nostr_bbs/pkg/models"
)

const (
	// RelayMediaChunkKind is the parameterized replaceable Nostr event kind for
	// asynchronous E2E-encrypted media chunks (distinct from updater Kind 30100).
	RelayMediaChunkKind = 30101

	// RelayMediaChunkSize is 32 KiB per plaintext chunk (~43 KiB base64 in event content),
	// fitting comfortably under standard 64 KiB Nostr relay event size limits.
	RelayMediaChunkSize int64 = 32 * 1024

	// RelayMediaSub16KBChunkSize is 8 KiB per plaintext chunk (~11.3 KiB event frame),
	// fitting safely below ~16 KiB per-TCP-flow DPI cutoffs when rotated across fresh WS connections.
	RelayMediaSub16KBChunkSize int64 = 8 * 1024

	// MaxRelayMediaBytes is the 50 MiB ceiling for asynchronous Nostr relay chunk uploads.
	MaxRelayMediaBytes int64 = 50 * 1024 * 1024

	// MaxRelayMediaSub16KBBytes is the 15 MiB ceiling for emergency Sub-16KB rotated-WS mode.
	MaxRelayMediaSub16KBBytes int64 = 15 * 1024 * 1024

	// RelayMediaExpirationDuration is the default NIP-40 expiration window (14 days)
	// so relays automatically prune old encrypted media chunks.
	RelayMediaExpirationDuration = 14 * 24 * time.Hour

	// RelayMediaScheme is the URL scheme identifying Nostr relay chunked media references.
	RelayMediaScheme = "nostr-media://"
)

var (
	// ErrRelayMediaSizeLimitExceeded is returned when Blossom is unavailable and the file
	// exceeds the 50 MiB Nostr relay chunk ceiling.
	ErrRelayMediaSizeLimitExceeded = errors.New("RELAY_MEDIA_SIZE_LIMIT_EXCEEDED: file exceeds 50 MiB limit for Nostr relay delivery")

	// ErrBlossomBlocked indicates all configured Blossom servers are unreachable/blocked.
	ErrBlossomBlocked = errors.New("BLOSSOM_BLOCKED: Blossom media servers are unreachable in this network")
)

// IsPermanentUploadError reports whether an upload failure is a local or hard-limit error
// that should transition immediately to StatusError rather than looping in StatusPending.
func IsPermanentUploadError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, ErrRelayMediaSizeLimitExceeded) ||
		errors.Is(err, os.ErrPermission) ||
		errors.Is(err, os.ErrNotExist) ||
		errors.Is(err, syscall.ENOSPC) {
		return true
	}
	low := strings.ToLower(err.Error())
	return strings.Contains(low, "permission denied") ||
		strings.Contains(low, "no space left on device") ||
		strings.Contains(low, "no such file or directory") ||
		strings.Contains(low, "empty file") ||
		strings.Contains(low, "relay_media_size_limit_exceeded")
}

// RelayMediaRef holds parsed metadata from a nostr-media:// URL.
type RelayMediaRef struct {
	URL         string   `json:"url"`
	BlobID      string   `json:"blob_id"`
	PubKeyHex   string   `json:"pubkey_hex"`
	KeyHex      string   `json:"key_hex"`
	NonceHex    string   `json:"nonce_hex"`
	ChunkSize   int64    `json:"chunk_size"`
	TotalChunks int      `json:"total_chunks"`
	OriginalX   string   `json:"sha256"`
	MimeType    string   `json:"mime_type"`
	FileName    string   `json:"file_name"`
	Size        int64    `json:"size"`
	Relays      []string `json:"relays,omitempty"`
}

// IsNostrMediaURL reports whether rawURL is a nostr-media:// encrypted relay media reference.
func IsNostrMediaURL(rawURL string) bool {
	s := strings.TrimSpace(rawURL)
	return strings.HasPrefix(s, RelayMediaScheme) && strings.Contains(s, "#")
}

// IsAnyEncryptedMediaURL reports whether rawURL is either a Blossom (v1/v2) or Nostr relay media URL.
func IsAnyEncryptedMediaURL(rawURL string) bool {
	return IsBlossomMediaURL(rawURL) || IsNostrMediaURL(rawURL)
}

// ConstructNostrMediaURL formats a nostr-media:// URL carrying Chunked AEAD v2 keys and relay hints.
func ConstructNostrMediaURL(blobID, pubKeyHex, keyHex, nonceHex string, chunkSize int64, totalChunks int, origSHA, mimeType, fileName string, origSize int64, relays []string) string {
	vals := url.Values{}
	vals.Set("v", "2")
	vals.Set("pk", strings.ToLower(strings.TrimSpace(pubKeyHex)))
	vals.Set("k2", strings.ToLower(strings.TrimSpace(keyHex)))
	vals.Set("n2", strings.ToLower(strings.TrimSpace(nonceHex)))
	vals.Set("cs", strconv.FormatInt(chunkSize, 10))
	vals.Set("n", strconv.Itoa(totalChunks))
	vals.Set("x", strings.ToLower(strings.TrimSpace(origSHA)))
	vals.Set("size", strconv.FormatInt(origSize, 10))
	if mimeType != "" {
		vals.Set("m", mimeType)
	}
	if fileName != "" {
		vals.Set("name", fileName)
	}
	var cleanRelays []string
	seen := make(map[string]bool)
	for _, r := range relays {
		r = strings.TrimSpace(r)
		if r != "" && !seen[r] && len(cleanRelays) < 4 {
			seen[r] = true
			cleanRelays = append(cleanRelays, r)
		}
	}
	if len(cleanRelays) > 0 {
		vals.Set("relays", strings.Join(cleanRelays, ","))
	}
	return fmt.Sprintf("%s%s#%s", RelayMediaScheme, blobID, vals.Encode())
}

// ParseNostrMediaURL parses and strictly validates a nostr-media:// URL before any allocation or I/O.
func ParseNostrMediaURL(rawURL string) (*RelayMediaRef, error) {
	s := strings.TrimSpace(rawURL)
	if !strings.HasPrefix(s, RelayMediaScheme) {
		return nil, errors.New("not a nostr-media:// URL")
	}
	rest := strings.TrimPrefix(s, RelayMediaScheme)
	parts := strings.SplitN(rest, "#", 2)
	if len(parts) != 2 || strings.TrimSpace(parts[0]) == "" {
		return nil, errors.New("invalid nostr-media:// URL: missing blob_id or fragment")
	}
	blobID := strings.TrimSpace(parts[0])
	if len(blobID) < 8 || len(blobID) > 128 || strings.ContainsAny(blobID, "/\\ \t\r\n") {
		return nil, errors.New("invalid nostr-media:// blob_id")
	}

	vals, err := url.ParseQuery(parts[1])
	if err != nil {
		return nil, fmt.Errorf("invalid nostr-media:// fragment: %w", err)
	}
	if vals.Get("v") != "2" {
		return nil, fmt.Errorf("unsupported nostr-media version %q", vals.Get("v"))
	}

	pk := strings.ToLower(strings.TrimSpace(vals.Get("pk")))
	if len(pk) != 64 {
		return nil, errors.New("invalid nostr-media pk")
	}
	if _, err := hex.DecodeString(pk); err != nil {
		return nil, errors.New("invalid nostr-media pk hex")
	}

	k2 := strings.ToLower(strings.TrimSpace(vals.Get("k2")))
	if len(k2) != 64 {
		return nil, errors.New("invalid nostr-media k2")
	}
	if _, err := hex.DecodeString(k2); err != nil {
		return nil, errors.New("invalid nostr-media k2 hex")
	}

	n2 := strings.ToLower(strings.TrimSpace(vals.Get("n2")))
	if len(n2) != 24 {
		return nil, errors.New("invalid nostr-media n2")
	}
	if _, err := hex.DecodeString(n2); err != nil {
		return nil, errors.New("invalid nostr-media n2 hex")
	}

	cs, err := strconv.ParseInt(vals.Get("cs"), 10, 64)
	if err != nil {
		return nil, errors.New("invalid nostr-media cs")
	}
	if err := ValidateChunkSize(cs); err != nil {
		return nil, err
	}

	origSize, err := strconv.ParseInt(vals.Get("size"), 10, 64)
	if err != nil || origSize <= 0 {
		return nil, errors.New("invalid nostr-media size")
	}
	if origSize > MaxRelayMediaBytes {
		return nil, fmt.Errorf("%w: nostr-media size %d exceeds 50 MiB relay ceiling", ErrRelayMediaSizeLimitExceeded, origSize)
	}

	totalChunks, err := strconv.Atoi(vals.Get("n"))
	if err != nil || totalChunks <= 0 {
		return nil, errors.New("invalid nostr-media chunk count n")
	}
	expectedChunks := int((origSize + cs - 1) / cs)
	if totalChunks != expectedChunks {
		return nil, fmt.Errorf("nostr-media chunk count mismatch: got %d, expected %d", totalChunks, expectedChunks)
	}

	origSHA := strings.ToLower(strings.TrimSpace(vals.Get("x")))
	if len(origSHA) != 64 {
		return nil, errors.New("invalid nostr-media sha256 x")
	}
	if _, err := hex.DecodeString(origSHA); err != nil {
		return nil, errors.New("invalid nostr-media sha256 hex")
	}

	var relays []string
	if rRaw := strings.TrimSpace(vals.Get("relays")); rRaw != "" {
		for _, r := range strings.Split(rRaw, ",") {
			r = strings.TrimSpace(r)
			if r != "" {
				relays = append(relays, r)
			}
		}
	}

	mimeType := strings.TrimSpace(vals.Get("m"))
	if mimeType == "" {
		mimeType = "application/octet-stream"
	}

	return &RelayMediaRef{
		URL:         s,
		BlobID:      blobID,
		PubKeyHex:   pk,
		KeyHex:      k2,
		NonceHex:    n2,
		ChunkSize:   cs,
		TotalChunks: totalChunks,
		OriginalX:   origSHA,
		MimeType:    mimeType,
		FileName:    SanitizeFilename(vals.Get("name")),
		Size:        origSize,
		Relays:      relays,
	}, nil
}

// EncryptFileToRelayMediaChunks encrypts filePath into 32 KiB Chunked AEAD v2 Nostr Kind 30101
// events signed with a fresh disposable ephemeral keypair and tagged with NIP-40 expiration.
func EncryptFileToRelayMediaChunks(filePath, fileName string, relays []string) (*RelayMediaRef, []*models.Event, error) {
	return EncryptFileToRelayMediaChunksWithSize(filePath, fileName, relays, RelayMediaChunkSize)
}

// EncryptFileToRelayMediaChunksWithSize encrypts filePath into Kind 30101 events with the requested
// chunkSize (e.g., 32 KiB default or 8 KiB emergency Sub-16KB mode).
func EncryptFileToRelayMediaChunksWithSize(filePath, fileName string, relays []string, chunkSize int64) (*RelayMediaRef, []*models.Event, error) {
	if chunkSize <= 0 {
		chunkSize = RelayMediaChunkSize
	}
	if err := ValidateChunkSize(chunkSize); err != nil {
		return nil, nil, err
	}
	f, err := os.Open(filePath)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to open file: %w", err)
	}
	defer f.Close()

	fi, err := f.Stat()
	if err != nil {
		return nil, nil, fmt.Errorf("failed to stat file: %w", err)
	}
	origSize := fi.Size()
	if origSize <= 0 {
		return nil, nil, errors.New("empty file")
	}
	if origSize > MaxRelayMediaBytes {
		return nil, nil, fmt.Errorf("%w: file is %d bytes (max %d)", ErrRelayMediaSizeLimitExceeded, origSize, MaxRelayMediaBytes)
	}
	if fileName == "" {
		fileName = filepath.Base(filePath)
	}
	fileName = SanitizeFilename(fileName)

	hdr := make([]byte, 512)
	hn, _ := f.Read(hdr)
	mimeType := DetectMimeType(fileName, hdr[:hn])
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return nil, nil, fmt.Errorf("failed to rewind file: %w", err)
	}

	ephPriv, ephPub, err := GenerateEphemeralBlossomKey()
	if err != nil {
		return nil, nil, fmt.Errorf("failed to generate ephemeral relay media key: %w", err)
	}

	key := make([]byte, 32)
	if _, err := io.ReadFull(rand.Reader, key); err != nil {
		return nil, nil, fmt.Errorf("failed to generate media key: %w", err)
	}
	baseNonce := make([]byte, 12)
	if _, err := io.ReadFull(rand.Reader, baseNonce); err != nil {
		return nil, nil, fmt.Errorf("failed to generate media nonce: %w", err)
	}
	blobIDBytes := make([]byte, 16)
	if _, err := io.ReadFull(rand.Reader, blobIDBytes); err != nil {
		return nil, nil, fmt.Errorf("failed to generate blob_id: %w", err)
	}
	blobID := hex.EncodeToString(blobIDBytes)

	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, nil, err
	}
	aesgcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, nil, err
	}

	totalChunks := int((origSize + chunkSize - 1) / chunkSize)
	events := make([]*models.Event, 0, totalChunks)

	origHasher := sha256.New()
	plainBuf := make([]byte, chunkSize)
	var chunkNonce [12]byte
	var aadBuf [chunkFinalAADSize]byte
	nowUnix := time.Now().Unix()
	expStr := strconv.FormatInt(nowUnix+int64(RelayMediaExpirationDuration.Seconds()), 10)
	totalStr := strconv.Itoa(totalChunks)

	var totalPlain int64
	for idx := 0; idx < totalChunks; idx++ {
		isFinal := idx == totalChunks-1
		expectedLen := chunkSize
		if isFinal {
			expectedLen = origSize - totalPlain
		}
		if _, err := io.ReadFull(f, plainBuf[:expectedLen]); err != nil {
			return nil, nil, fmt.Errorf("failed reading chunk %d: %w", idx, err)
		}
		_, _ = origHasher.Write(plainBuf[:expectedLen])
		totalPlain += expectedLen

		deriveChunkNonce(baseNonce, uint64(idx), chunkNonce[:])
		aad := buildChunkAAD(uint64(idx), isFinal, uint64(origSize), aadBuf[:])
		ct := aesgcm.Seal(nil, chunkNonce[:], plainBuf[:expectedLen], aad)

		ev := &models.Event{
			PubKey:    ephPub,
			CreatedAt: nowUnix,
			Kind:      RelayMediaChunkKind,
			Tags: [][]string{
				{"d", fmt.Sprintf("%s:%d", blobID, idx)},
				{"t", blobID},
				{"i", strconv.Itoa(idx)},
				{"n", totalStr},
				{"expiration", expStr},
			},
			Content: base64.StdEncoding.EncodeToString(ct),
		}
		if err := crypto.SignNostrEvent(ev, ephPriv); err != nil {
			return nil, nil, fmt.Errorf("failed signing chunk %d: %w", idx, err)
		}
		events = append(events, ev)
	}

	origSHA := hex.EncodeToString(origHasher.Sum(nil))
	keyHex := hex.EncodeToString(key)
	nonceHex := hex.EncodeToString(baseNonce)
	fullURL := ConstructNostrMediaURL(blobID, ephPub, keyHex, nonceHex, chunkSize, totalChunks, origSHA, mimeType, fileName, origSize, relays)

	ref := &RelayMediaRef{
		URL:         fullURL,
		BlobID:      blobID,
		PubKeyHex:   ephPub,
		KeyHex:      keyHex,
		NonceHex:    nonceHex,
		ChunkSize:   chunkSize,
		TotalChunks: totalChunks,
		OriginalX:   origSHA,
		MimeType:    mimeType,
		FileName:    fileName,
		Size:        origSize,
		Relays:      relays,
	}
	return ref, events, nil
}

// DecryptRelayMediaChunk authenticates and decrypts a single Kind 30101 chunk event.
func DecryptRelayMediaChunk(ev *models.Event, ref *RelayMediaRef, chunkIdx int) ([]byte, error) {
	if ev == nil || ref == nil {
		return nil, errors.New("nil event or ref")
	}
	if ev.Kind != RelayMediaChunkKind {
		return nil, fmt.Errorf("unexpected chunk event kind %d", ev.Kind)
	}
	if !strings.EqualFold(ev.PubKey, ref.PubKeyHex) {
		return nil, errors.New("chunk pubkey mismatch")
	}
	if err := crypto.VerifyNostrEvent(ev); err != nil {
		return nil, fmt.Errorf("chunk event signature invalid: %w", err)
	}
	if chunkIdx < 0 || chunkIdx >= ref.TotalChunks {
		return nil, fmt.Errorf("chunk index %d out of range [0, %d)", chunkIdx, ref.TotalChunks)
	}

	key, err := hex.DecodeString(ref.KeyHex)
	if err != nil || len(key) != 32 {
		return nil, errors.New("invalid relay media key")
	}
	baseNonce, err := hex.DecodeString(ref.NonceHex)
	if err != nil || len(baseNonce) != 12 {
		return nil, errors.New("invalid relay media nonce")
	}

	ct, err := base64.StdEncoding.DecodeString(strings.TrimSpace(ev.Content))
	if err != nil {
		return nil, fmt.Errorf("invalid chunk %d base64: %w", chunkIdx, err)
	}
	if len(ct) <= gcmTagSize {
		return nil, fmt.Errorf("chunk %d ciphertext too short", chunkIdx)
	}

	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aesgcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}

	isFinal := chunkIdx == ref.TotalChunks-1
	var chunkNonce [12]byte
	var aadBuf [chunkFinalAADSize]byte
	deriveChunkNonce(baseNonce, uint64(chunkIdx), chunkNonce[:])
	aad := buildChunkAAD(uint64(chunkIdx), isFinal, uint64(ref.Size), aadBuf[:])

	plain, err := aesgcm.Open(nil, chunkNonce[:], ct, aad)
	if err != nil {
		return nil, fmt.Errorf("chunk %d GCM authentication failed: %w", chunkIdx, err)
	}
	return plain, nil
}

// AssembleAndDecryptRelayMediaToFile verifies and decrypts all chunks in order into a private
// 0600 temporary file, verifying exact total byte length and final SHA-256 digest.
func AssembleAndDecryptRelayMediaToFile(ref *RelayMediaRef, chunks map[int]*models.Event, tempDir string) (string, error) {
	if ref == nil {
		return "", errors.New("nil relay media ref")
	}
	if len(chunks) < ref.TotalChunks {
		return "", fmt.Errorf("incomplete relay media: have %d/%d chunks", len(chunks), ref.TotalChunks)
	}

	decTmp, err := osCreateTemp0600(tempDir, ".voq-media-dec-*")
	if err != nil {
		return "", fmt.Errorf("failed to create relay media decrypt temp file: %w", err)
	}
	decPath := decTmp.Name()
	success := false
	defer func() {
		_ = decTmp.Close()
		if !success {
			_ = os.Remove(decPath)
		}
	}()

	origHasher := sha256.New()
	var totalWritten int64
	for idx := 0; idx < ref.TotalChunks; idx++ {
		ev, ok := chunks[idx]
		if !ok || ev == nil {
			return "", fmt.Errorf("missing chunk %d/%d", idx, ref.TotalChunks)
		}
		plain, err := DecryptRelayMediaChunk(ev, ref, idx)
		if err != nil {
			return "", err
		}
		if _, err := decTmp.Write(plain); err != nil {
			return "", fmt.Errorf("failed writing decrypted chunk %d: %w", idx, err)
		}
		_, _ = origHasher.Write(plain)
		totalWritten += int64(len(plain))
	}

	if totalWritten != ref.Size {
		return "", fmt.Errorf("relay media size mismatch: got %d, want %d", totalWritten, ref.Size)
	}
	actualSHA := hex.EncodeToString(origHasher.Sum(nil))
	if !strings.EqualFold(actualSHA, ref.OriginalX) {
		return "", fmt.Errorf("relay media sha256 mismatch: got %s, want %s", actualSHA, ref.OriginalX)
	}
	if err := decTmp.Close(); err != nil {
		return "", fmt.Errorf("failed closing decrypted relay media file: %w", err)
	}
	success = true
	return decPath, nil
}
