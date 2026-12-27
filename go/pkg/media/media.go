package media

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"nostr_bbs/pkg/crypto"
	"nostr_bbs/pkg/tor"
)

// Default public Blossom servers supporting PUT/GET blobs
var DefaultBlossomServers = []string{
	"https://nostr.download",
	"https://cdn.nostrcheck.me",
	"https://blossom.primal.net",
	"https://blossom.band",
	"https://nostrcheck.me",
}

// UseEphemeralBlossomAuth controls whether uploads to Blossom servers use disposable,
// single-use Nostr keypairs for BUD-11 authorization (Kind 24242) to protect sender identity.
var UseEphemeralBlossomAuth = true

// GenerateEphemeralBlossomKey creates a fresh single-use Nostr keypair for anonymous BUD-11 authorization.
func GenerateEphemeralBlossomKey() (privKey []byte, pubKeyHex string, err error) {
	privKey = make([]byte, 32)
	if _, err := rand.Read(privKey); err != nil {
		return nil, "", err
	}
	pubBytes, err := crypto.PubKeyGen(privKey)
	if err != nil {
		return nil, "", err
	}
	return privKey, hex.EncodeToString(pubBytes), nil
}

// CalculatePaddedBlobSize calculates the target padded byte size for an encrypted blob
// to protect against file size fingerprinting and traffic analysis on media servers.
func CalculatePaddedBlobSize(sizeBytes int64) int64 {
	if sizeBytes <= 0 {
		return 64 * 1024
	}
	if sizeBytes <= 64*1024 {
		return 64 * 1024
	}
	if sizeBytes <= 1024*1024 {
		step := int64(64 * 1024)
		rem := sizeBytes % step
		if rem == 0 {
			return sizeBytes
		}
		return sizeBytes + (step - rem)
	}
	if sizeBytes <= 16*1024*1024 {
		step := int64(1024 * 1024)
		rem := sizeBytes % step
		if rem == 0 {
			return sizeBytes
		}
		return sizeBytes + (step - rem)
	}
	step := int64(4 * 1024 * 1024)
	rem := sizeBytes % step
	if rem == 0 {
		return sizeBytes
	}
	return sizeBytes + (step - rem)
}

// CalculateUploadTimeout calculates an appropriate deadline for uploading a blob
// based on its byte size, providing at least 50 KB/s margin for Tor / slow uplinks.
func CalculateUploadTimeout(sizeBytes int64) time.Duration {
	base := 180 * time.Second
	if sizeBytes <= 0 {
		return base
	}
	addSec := sizeBytes / (50 * 1024)
	total := base + time.Duration(addSec)*time.Second
	if total < 180*time.Second {
		total = 180 * time.Second
	}
	if total > 3*time.Hour {
		total = 3 * time.Hour
	}
	return total
}

// MediaRef represents an encrypted media attachment reference
type MediaRef struct {
	URL         string `json:"url"`                  // Full URL including #key=...&nonce=... or #v=2&k2=...
	DownloadURL string `json:"download_url"`         // Server URL without fragment
	Version     int    `json:"version,omitempty"`    // 0/1 = monolithic v1, 2 = Chunked AEAD v2
	ChunkSize   int64  `json:"chunk_size,omitempty"` // Plaintext chunk size in bytes for v2
	KeyHex      string `json:"key_hex"`              // 32-byte AES key hex
	NonceHex    string `json:"nonce_hex"`            // 12-byte GCM nonce hex
	OriginalX   string `json:"sha256"`               // SHA-256 of decrypted original content
	MimeType    string `json:"mime_type"`            // e.g. "video/mp4", "image/jpeg"
	FileName    string `json:"file_name"`
	Size        int64  `json:"size"` // Original unencrypted file size
}

func (r *MediaRef) IsVideo() bool {
	if r == nil {
		return false
	}
	return strings.HasPrefix(r.MimeType, "video/")
}

func (r *MediaRef) IsAudio() bool {
	if r == nil {
		return false
	}
	return strings.HasPrefix(r.MimeType, "audio/")
}

// EncryptFileAESGCM generates a random 256-bit key and 12-byte nonce, then encrypts data using AES-GCM.
// Plaintext is padded to standard quantum bucket sizes to prevent file size leakage on Blossom servers.
func EncryptFileAESGCM(plaintext []byte) (ciphertext []byte, key []byte, nonce []byte, originalSHA string, err error) {
	if len(plaintext) == 0 {
		return nil, nil, nil, "", errors.New("empty plaintext")
	}

	h := sha256.Sum256(plaintext)
	originalSHA = hex.EncodeToString(h[:])

	paddedSize := CalculatePaddedBlobSize(int64(len(plaintext)))
	dataToEncrypt := plaintext
	if int64(len(plaintext)) < paddedSize {
		padded := make([]byte, paddedSize)
		copy(padded, plaintext)
		dataToEncrypt = padded
	}

	key = make([]byte, 32)
	if _, err := io.ReadFull(rand.Reader, key); err != nil {
		return nil, nil, nil, "", fmt.Errorf("failed to generate key: %w", err)
	}

	nonce = make([]byte, 12)
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return nil, nil, nil, "", fmt.Errorf("failed to generate nonce: %w", err)
	}

	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, nil, nil, "", err
	}

	aesgcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, nil, nil, "", err
	}

	ciphertext = aesgcm.Seal(nil, nonce, dataToEncrypt, nil)
	return ciphertext, key, nonce, originalSHA, nil
}

// DecryptFileAESGCM decrypts AES-GCM ciphertext given the key and nonce.
func DecryptFileAESGCM(ciphertext, key, nonce []byte) ([]byte, error) {
	if len(key) != 32 {
		return nil, errors.New("key must be 32 bytes")
	}
	if len(nonce) != 12 {
		return nil, errors.New("nonce must be 12 bytes")
	}

	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}

	aesgcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}

	plaintext, err := aesgcm.Open(nil, nonce, ciphertext, nil)
	if err != nil {
		return nil, fmt.Errorf("decryption failed (invalid key/nonce or corrupted data): %w", err)
	}

	return plaintext, nil
}

// DetectMimeType inspects the file extension and leading bytes to detect content type
func DetectMimeType(fileName string, data []byte) string {
	ext := strings.ToLower(filepath.Ext(fileName))
	switch ext {
	case ".mp4":
		return "video/mp4"
	case ".webm":
		return "video/webm"
	case ".mov":
		return "video/quicktime"
	case ".mkv":
		return "video/x-matroska"
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".png":
		return "image/png"
	case ".gif":
		return "image/gif"
	case ".webp":
		return "image/webp"
	case ".mp3":
		return "audio/mpeg"
	case ".ogg", ".opus":
		return "audio/ogg"
	case ".wav":
		return "audio/wav"
	case ".pdf":
		return "application/pdf"
	case ".zip":
		return "application/zip"
	case ".tar", ".gz":
		return "application/gzip"
	}

	if len(data) > 0 {
		mime := http.DetectContentType(data)
		if mime != "" && mime != "application/octet-stream" {
			return mime
		}
	}
	return "application/octet-stream"
}

// IsBlossomMediaURL reports whether rawURL is an HTTP(S) Blossom encrypted media URL
// using either v1 (#key=...&nonce=...) or Chunked AEAD v2 (#v=2&k2=...&n2=...&cs=...).
func IsBlossomMediaURL(rawURL string) bool {
	rawURL = strings.TrimSpace(rawURL)
	if !strings.HasPrefix(rawURL, "http://") && !strings.HasPrefix(rawURL, "https://") {
		return false
	}
	idx := strings.Index(rawURL, "#")
	if idx == -1 || idx+1 >= len(rawURL) {
		return false
	}
	vals, err := url.ParseQuery(rawURL[idx+1:])
	if err != nil {
		return false
	}
	if vals.Get("key") != "" && vals.Get("nonce") != "" {
		return true
	}
	if vals.Get("v") == "2" && vals.Get("k2") != "" && vals.Get("n2") != "" && vals.Get("cs") != "" {
		return true
	}
	return false
}

// ParseMediaURLWithFragment parses a Blossom encrypted media URL in either:
// - v1: https://server/blobs/<sha256>#key=<hex>&nonce=<hex>&m=<mime>&name=<fname>&size=<sz>
// - v2: https://server/blobs/<sha256>#v=2&k2=<hex>&n2=<hex>&cs=<bytes>&x=<sha256>&m=<mime>&name=<fname>&size=<sz>
func ParseMediaURLWithFragment(fullURL string) (*MediaRef, error) {
	idx := strings.Index(fullURL, "#")
	if idx == -1 {
		return &MediaRef{
			URL:         fullURL,
			DownloadURL: fullURL,
		}, nil
	}

	downloadURL := fullURL[:idx]
	frag := fullURL[idx+1:]
	vals, err := url.ParseQuery(frag)
	if err != nil {
		return &MediaRef{URL: fullURL, DownloadURL: downloadURL}, nil
	}

	if vals.Get("v") == "2" || (vals.Get("k2") != "" && vals.Get("n2") != "") {
		ref := &MediaRef{
			URL:         fullURL,
			DownloadURL: downloadURL,
			Version:     MediaVersionV2,
			KeyHex:      strings.TrimSpace(vals.Get("k2")),
			NonceHex:    strings.TrimSpace(vals.Get("n2")),
			OriginalX:   strings.ToLower(strings.TrimSpace(vals.Get("x"))),
			MimeType:    vals.Get("m"),
			FileName:    vals.Get("name"),
		}
		if csStr := strings.TrimSpace(vals.Get("cs")); csStr != "" {
			fmt.Sscanf(csStr, "%d", &ref.ChunkSize)
		}
		if szStr := strings.TrimSpace(vals.Get("size")); szStr != "" {
			fmt.Sscanf(szStr, "%d", &ref.Size)
		}
		if err := ValidateChunkSize(ref.ChunkSize); err != nil {
			return nil, fmt.Errorf("invalid v2 media URL: %w", err)
		}
		if kb, kErr := hex.DecodeString(ref.KeyHex); kErr != nil || len(kb) != 32 {
			return nil, errors.New("invalid v2 media URL: k2 must be 32-byte hex")
		}
		if nb, nErr := hex.DecodeString(ref.NonceHex); nErr != nil || len(nb) != 12 {
			return nil, errors.New("invalid v2 media URL: n2 must be 12-byte hex")
		}
		if xb, xErr := hex.DecodeString(ref.OriginalX); xErr != nil || len(xb) != 32 {
			return nil, errors.New("invalid v2 media URL: x must be 64-hex SHA-256")
		}
		if ref.Size <= 0 {
			return nil, errors.New("invalid v2 media URL: size must be positive")
		}
		return ref, nil
	}

	ref := &MediaRef{
		URL:         fullURL,
		DownloadURL: downloadURL,
		Version:     MediaVersionV1,
		KeyHex:      vals.Get("key"),
		NonceHex:    vals.Get("nonce"),
		OriginalX:   vals.Get("x"),
		MimeType:    vals.Get("m"),
		FileName:    vals.Get("name"),
	}
	if szStr := vals.Get("size"); szStr != "" {
		fmt.Sscanf(szStr, "%d", &ref.Size)
	}
	return ref, nil
}

// ConstructMediaURL constructs a client-safe v1 URL with encrypted fragment.
func ConstructMediaURL(serverBlobURL, keyHex, nonceHex, originalSHA, mimeType, fileName string, originalSize int64) string {
	vals := url.Values{}
	vals.Set("key", keyHex)
	vals.Set("nonce", nonceHex)
	if originalSHA != "" {
		vals.Set("x", originalSHA)
	}
	if mimeType != "" {
		vals.Set("m", mimeType)
	}
	if fileName != "" {
		vals.Set("name", fileName)
	}
	if originalSize > 0 {
		vals.Set("size", fmt.Sprintf("%d", originalSize))
	}
	return fmt.Sprintf("%s#%s", serverBlobURL, vals.Encode())
}

// ConstructMediaURLV2 constructs a Chunked AEAD v2 Blossom URL with isolated fragment keys
// (#v=2&k2=...&n2=...&cs=...&x=...&size=...), intentionally omitting bare key=/nonce= so
// legacy v1.0.79 clients do not attempt monolithic decryption.
func ConstructMediaURLV2(serverBlobURL, keyHex, nonceHex string, chunkSize int64, originalSHA, mimeType, fileName string, originalSize int64) string {
	vals := url.Values{}
	vals.Set("v", "2")
	vals.Set("k2", keyHex)
	vals.Set("n2", nonceHex)
	vals.Set("cs", fmt.Sprintf("%d", chunkSize))
	if originalSHA != "" {
		vals.Set("x", strings.ToLower(strings.TrimSpace(originalSHA)))
	}
	if mimeType != "" {
		vals.Set("m", mimeType)
	}
	if fileName != "" {
		vals.Set("name", fileName)
	}
	if originalSize > 0 {
		vals.Set("size", fmt.Sprintf("%d", originalSize))
	}
	return fmt.Sprintf("%s#%s", serverBlobURL, vals.Encode())
}

// BuildBlossomAuthHeader creates a BUD-11 Blossom Authorization header value for upload requests.
// Event kind is 24242 with tags:
//   ["t", "upload"]
//   ["x", blobSha256Hex]
//   ["expiration", "<unix_timestamp>"]
func BuildBlossomAuthHeader(blobSha256Hex string, privKeyBytes []byte, pubKeyHex string) (string, error) {
	if len(privKeyBytes) != 32 || pubKeyHex == "" {
		return "", errors.New("invalid keys for Blossom auth")
	}
	createdAt := time.Now().Unix()
	expiration := createdAt + 3600 // Valid for 1 hour
	tags := [][]string{
		{"t", "upload"},
		{"x", strings.ToLower(blobSha256Hex)},
		{"expiration", fmt.Sprintf("%d", expiration)},
	}
	tagsJSON, _ := json.Marshal(tags)
	content := "Upload Blob"
	// Canonical array format: [0, pubkey, created_at, kind, tags, content]
	serArr := []interface{}{0, pubKeyHex, createdAt, 24242, json.RawMessage(tagsJSON), content}
	rawJSON, err := json.Marshal(serArr)
	if err != nil {
		return "", err
	}
	hash := sha256.Sum256(rawJSON)
	idHex := hex.EncodeToString(hash[:])

	sigBytes, err := crypto.SchnorrSign(hash[:], privKeyBytes, nil)
	if err != nil {
		return "", fmt.Errorf("Blossom auth sign error: %w", err)
	}
	sigHex := hex.EncodeToString(sigBytes)

	evMap := map[string]interface{}{
		"id":         idHex,
		"pubkey":     pubKeyHex,
		"created_at": createdAt,
		"kind":       24242,
		"tags":       tags,
		"content":    content,
		"sig":        sigHex,
	}
	evJSON, err := json.Marshal(evMap)
	if err != nil {
		return "", err
	}
	return "Nostr " + base64.StdEncoding.EncodeToString(evJSON), nil
}

// BuildNIP98AuthHeader provides compatibility with NIP-98 / Blossom callers
func BuildNIP98AuthHeader(uploadURL, method string, privKeyBytes []byte, pubKeyHex string) (string, error) {
	return BuildBlossomAuthHeader("", privKeyBytes, pubKeyHex)
}

// progressReader wraps an io.Reader to report bytes read during upload
type progressReader struct {
	reader     io.Reader
	total      int64
	uploaded   int64
	onProgress func(uploaded, total int64)
}

func (pr *progressReader) Read(p []byte) (int, error) {
	n, err := pr.reader.Read(p)
	if n > 0 {
		pr.uploaded += int64(n)
		if pr.onProgress != nil {
			pr.onProgress(pr.uploaded, pr.total)
		}
	}
	return n, err
}

// UploadEncryptedMedia anonymizes, encrypts, and uploads data to a Blossom server over Tor.
// privKeyBytes and pubKeyHex are used for BUD-11 Blossom Authorization (kind 24242).
func UploadEncryptedMedia(ctx context.Context, torMgr *tor.TorManager, serverBaseURL string, plaintext []byte, fileName string, privKeyBytes []byte, pubKeyHex string) (*MediaRef, error) {
	return UploadEncryptedMediaWithProgress(ctx, torMgr, serverBaseURL, plaintext, fileName, privKeyBytes, pubKeyHex, nil)
}

// UploadEncryptedMediaWithProgress uploads encrypted data with real-time transfer progress callback.
func UploadEncryptedMediaWithProgress(ctx context.Context, torMgr *tor.TorManager, serverBaseURL string, plaintext []byte, fileName string, privKeyBytes []byte, pubKeyHex string, onProgress func(uploaded, total int64)) (*MediaRef, error) {
	if len(plaintext) == 0 {
		return nil, errors.New("empty plaintext")
	}

	mimeType := DetectMimeType(fileName, plaintext)
	origSize := int64(len(plaintext))

	uploadPriv := privKeyBytes
	uploadPub := pubKeyHex
	if UseEphemeralBlossomAuth || len(uploadPriv) != 32 || uploadPub == "" {
		if ephPriv, ephPub, err := GenerateEphemeralBlossomKey(); err == nil {
			uploadPriv = ephPriv
			uploadPub = ephPub
		}
	}

	// 1. Encrypt client-side
	ciphertext, key, nonce, origSHA, err := EncryptFileAESGCM(plaintext)
	if err != nil {
		return nil, fmt.Errorf("encryption error: %w", err)
	}

	// 2. Compute SHA256 of the ciphertext (this is the Blossom blob ID)
	blobHash := sha256.Sum256(ciphertext)
	blobHashHex := hex.EncodeToString(blobHash[:])

	// 3. Prepare servers list:
	// For application/octet-stream or general binary files, ensure nostr.download is first
	servers := append([]string{}, DefaultBlossomServers...)
	isMedia := strings.HasPrefix(mimeType, "image/") || strings.HasPrefix(mimeType, "video/") || strings.HasPrefix(mimeType, "audio/")
	if !isMedia {
		var reordered []string
		for _, s := range servers {
			if strings.Contains(s, "nostr.download") {
				reordered = append([]string{s}, reordered...)
			} else {
				reordered = append(reordered, s)
			}
		}
		servers = reordered
	}

	if serverBaseURL != "" {
		servers = append([]string{serverBaseURL}, servers...)
	}

	serverTimeout := CalculateUploadTimeout(origSize)
	httpClient := torMgr.GetHTTPClient(0) // rely on context deadlines

	doUpload := func(reqCtx context.Context, uploadTo string, data []byte) (*http.Response, error) {
		pr := &progressReader{
			reader:     bytes.NewReader(data),
			total:      int64(len(data)),
			onProgress: onProgress,
		}
		req, err := http.NewRequestWithContext(reqCtx, http.MethodPut, uploadTo, pr)
		if err != nil {
			return nil, err
		}
		reqContentType := mimeType
		if reqContentType == "" {
			reqContentType = "application/octet-stream"
		}
		req.Header.Set("Content-Type", reqContentType)
		req.Header.Set("Content-Length", fmt.Sprintf("%d", len(data)))
		req.Header.Set("X-SHA-256", blobHashHex)
		req.Header.Set("User-Agent", "NostrBBS/2.0 (Anonymous; Tor)")
		// Attach BUD-11 Blossom Authorization (kind 24242) if keys provided
		if len(uploadPriv) == 32 && uploadPub != "" {
			authHeader, authErr := BuildBlossomAuthHeader(blobHashHex, uploadPriv, uploadPub)
			if authErr == nil {
				req.Header.Set("Authorization", authHeader)
			}
		}
		return httpClient.Do(req)
	}

	var resp *http.Response
	var lastErr error
	var successfulServer string

	// Iterate through servers until success
	attempted := make(map[string]bool)
	for _, s := range servers {
		sClean := strings.TrimRight(s, "/")
		if attempted[sClean] {
			continue
		}
		attempted[sClean] = true

		serverCtx, serverCancel := context.WithTimeout(ctx, serverTimeout)

		// Optimization (BUD-01): Check if blob already exists on server via HEAD /<sha256>
		targetBlobURL := fmt.Sprintf("%s/%s", sClean, blobHashHex)
		headReq, headErr := http.NewRequestWithContext(serverCtx, http.MethodHead, targetBlobURL, nil)
		if headErr == nil {
			headResp, errH := httpClient.Do(headReq)
			if errH == nil && headResp != nil {
				headResp.Body.Close()
				if headResp.StatusCode == http.StatusOK {
					serverCancel()
					keyHex := hex.EncodeToString(key)
					nonceHex := hex.EncodeToString(nonce)
					fullURL := ConstructMediaURL(targetBlobURL, keyHex, nonceHex, origSHA, mimeType, fileName, origSize)
					return &MediaRef{
						URL:         fullURL,
						DownloadURL: targetBlobURL,
						KeyHex:      keyHex,
						NonceHex:    nonceHex,
						OriginalX:   origSHA,
						MimeType:    mimeType,
						FileName:    fileName,
						Size:        origSize,
					}, nil
				}
			}
		}

		targetUploadURL := fmt.Sprintf("%s/upload", sClean)
		r, err := doUpload(serverCtx, targetUploadURL, ciphertext)
		if err != nil || (r != nil && r.StatusCode != http.StatusOK && r.StatusCode != http.StatusCreated) {
			// BUD-01 fallback: PUT /<sha256>
			if r != nil && r.Body != nil {
				r.Body.Close()
			}
			r2, err2 := doUpload(serverCtx, targetBlobURL, ciphertext)
			if err2 == nil && r2 != nil && (r2.StatusCode == http.StatusOK || r2.StatusCode == http.StatusCreated) {
				r = r2
				err = nil
			} else if r2 != nil {
				r = r2
				err = err2
			}
		}
		if err == nil && r != nil && (r.StatusCode == http.StatusOK || r.StatusCode == http.StatusCreated) {
			if resp != nil && resp.Body != nil {
				resp.Body.Close()
			}
			resp = r
			successfulServer = sClean
			lastErr = nil
			serverCancel()
			break
		}
		if r != nil {
			bodySnippet, _ := io.ReadAll(io.LimitReader(r.Body, 512))
			r.Body.Close()
			lastErr = fmt.Errorf("blossom server '%s' responded with status %d: %s", sClean, r.StatusCode, strings.TrimSpace(string(bodySnippet)))
		} else if err != nil {
			lastErr = fmt.Errorf("upload to '%s' failed: %w", sClean, err)
		}
		serverCancel()
	}

	if resp == nil {
		if lastErr != nil {
			return nil, fmt.Errorf("all Blossom upload attempts failed. Last error: %w", lastErr)
		}
		return nil, errors.New("all Blossom upload attempts failed")
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated {
		bodySnippet, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return nil, fmt.Errorf("blossom server responded with status %d: %s", resp.StatusCode, string(bodySnippet))
	}

	// Try reading server descriptor JSON response
	var blossomResp struct {
		URL string `json:"url"`
		SHA string `json:"sha256"`
	}
	rawResp, _ := io.ReadAll(resp.Body)
	_ = json.Unmarshal(rawResp, &blossomResp)

	blobDownloadURL := blossomResp.URL
	if blobDownloadURL == "" {
		blobDownloadURL = fmt.Sprintf("%s/%s", successfulServer, blobHashHex)
	}

	keyHex := hex.EncodeToString(key)
	nonceHex := hex.EncodeToString(nonce)

	fullURL := ConstructMediaURL(blobDownloadURL, keyHex, nonceHex, origSHA, mimeType, fileName, origSize)

	return &MediaRef{
		URL:         fullURL,
		DownloadURL: blobDownloadURL,
		KeyHex:      keyHex,
		NonceHex:    nonceHex,
		OriginalX:   origSHA,
		MimeType:    mimeType,
		FileName:    fileName,
		Size:        origSize,
	}, nil
}

const (
	// DefaultDesktopManualDecryptLimit is the default manual whole-file decryption limit on Desktop (256 MiB).
	DefaultDesktopManualDecryptLimit int64 = 256 * 1024 * 1024
	// DefaultAndroidManualDecryptLimit is the default manual whole-file decryption limit on Android (64 MiB).
	DefaultAndroidManualDecryptLimit int64 = 64 * 1024 * 1024
	// AbsoluteMaxWholeFileDecryptLimit is the hard upper ceiling for whole-file AES-GCM decryption (512 MiB).
	AbsoluteMaxWholeFileDecryptLimit int64 = 512 * 1024 * 1024
	// BlossomPaddingOverheadBytes accounts for Blossom quantum-bucket padding (up to 4 MiB) + 16-byte GCM tag.
	BlossomPaddingOverheadBytes int64 = 4*1024*1024 + 16
)

var (
	// ErrMediaSizeConfirmationRequired indicates the attachment exceeds the platform default
	// manual-decryption limit (64 MiB Android / 256 MiB Desktop) and requires explicit user confirmation.
	ErrMediaSizeConfirmationRequired = errors.New("MEDIA_SIZE_CONFIRMATION_REQUIRED")
	// ErrMediaExceedsAbsoluteLimit indicates the attachment exceeds the absolute whole-file GCM ceiling.
	ErrMediaExceedsAbsoluteLimit = errors.New("media exceeds maximum supported whole-file decryption limit")
)

// MediaSizeConfirmationError carries declared size and active default limit for UI confirmation dialogs.
type MediaSizeConfirmationError struct {
	DeclaredSize int64
	DefaultLimit int64
}

func (e *MediaSizeConfirmationError) Error() string {
	return fmt.Sprintf("%s: file size %d bytes exceeds default limit %d bytes; explicit confirmation required", ErrMediaSizeConfirmationRequired.Error(), e.DeclaredSize, e.DefaultLimit)
}

func (e *MediaSizeConfirmationError) Unwrap() error {
	return ErrMediaSizeConfirmationRequired
}

// DefaultPlatformManualDecryptLimit returns 64 MiB on Android and 256 MiB on Desktop platforms.
func DefaultPlatformManualDecryptLimit() int64 {
	if runtime.GOOS == "android" {
		return DefaultAndroidManualDecryptLimit
	}
	return DefaultDesktopManualDecryptLimit
}

// DownloadOptions configures bounded media download and manual-decryption limits.
type DownloadOptions struct {
	MaxPlaintextBytes int64  // 0 uses DefaultPlatformManualDecryptLimit()
	AbsoluteMaxBytes  int64  // 0 uses AbsoluteMaxWholeFileDecryptLimit
	ConfirmLarge      bool   // true when user explicitly accepted the size/resource warning
	TempDir           string // optional spool directory (defaults to os.TempDir())
}

var voqTempFilePrefixes = []string{
	".voq-media-",
	".voq-upd-",
	".voq-upd-gz-",
}

// CleanupStaleMediaTempFiles removes orphaned .voq-media-* spool files older than maxAge.
func CleanupStaleMediaTempFiles(dir string, maxAge time.Duration) {
	if dir == "" {
		dir = os.TempDir()
	}
	CleanupStaleTempFiles([]string{dir}, maxAge)
}

// CleanupStaleTempFiles removes orphaned VOQ spool/staging temporary files
// (.voq-media-*, .voq-upd-*, .voq-upd-gz-*) older than maxAge across the given directories.
// Returns the number of removed files.
func CleanupStaleTempFiles(dirs []string, maxAge time.Duration) int {
	if len(dirs) == 0 {
		dirs = []string{os.TempDir()}
	}
	seen := make(map[string]bool, len(dirs))
	cutoff := time.Now().Add(-maxAge)
	removed := 0
	for _, dir := range dirs {
		dir = strings.TrimSpace(dir)
		if dir == "" {
			continue
		}
		cleanDir := filepath.Clean(dir)
		if seen[cleanDir] {
			continue
		}
		seen[cleanDir] = true

		entries, err := os.ReadDir(cleanDir)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			if entry.IsDir() {
				continue
			}
			name := entry.Name()
			matched := false
			for _, prefix := range voqTempFilePrefixes {
				if strings.HasPrefix(name, prefix) {
					matched = true
					break
				}
			}
			if !matched {
				continue
			}
			if info, err := entry.Info(); err == nil && info.ModTime().Before(cutoff) {
				if os.Remove(filepath.Join(cleanDir, name)) == nil {
					removed++
				}
			}
		}
	}
	return removed
}

// DecryptFileAESGCMInPlace decrypts AES-GCM ciphertext in-place into the ciphertext backing array
// to cut peak RAM usage in half during whole-file decryption.
func DecryptFileAESGCMInPlace(ciphertext, key, nonce []byte) ([]byte, error) {
	if len(key) != 32 {
		return nil, errors.New("key must be 32 bytes")
	}
	if len(nonce) != 12 {
		return nil, errors.New("nonce must be 12 bytes")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aesgcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	plaintext, err := aesgcm.Open(ciphertext[:0], nonce, ciphertext, nil)
	if err != nil {
		return nil, fmt.Errorf("decryption failed (invalid key/nonce or corrupted data): %w", err)
	}
	return plaintext, nil
}

// DownloadAndDecryptMedia downloads an encrypted blob over Tor and decrypts it using the fragment key.
func DownloadAndDecryptMedia(ctx context.Context, torMgr *tor.TorManager, mediaURL string) ([]byte, *MediaRef, error) {
	return DownloadAndDecryptMediaWithOptions(ctx, torMgr, mediaURL, DownloadOptions{}, nil)
}

// DownloadAndDecryptMediaWithProgress downloads and decrypts an encrypted blob with real-time transfer progress callback.
func DownloadAndDecryptMediaWithProgress(ctx context.Context, torMgr *tor.TorManager, mediaURL string, onProgress func(downloaded, total int64)) ([]byte, *MediaRef, error) {
	return DownloadAndDecryptMediaWithOptions(ctx, torMgr, mediaURL, DownloadOptions{}, onProgress)
}

// DownloadAndDecryptMediaWithOptions streams an encrypted or plain media attachment to a unique
// private (0600) temporary file with strict byte limits, pre-download size checks, SSRF protection,
// and in-place AES-GCM decryption.
func DownloadAndDecryptMediaWithOptions(ctx context.Context, torMgr *tor.TorManager, mediaURL string, opts DownloadOptions, onProgress func(downloaded, total int64)) ([]byte, *MediaRef, error) {
	ref, err := ParseMediaURLWithFragment(mediaURL)
	if err != nil {
		return nil, nil, err
	}

	defaultLimit := opts.MaxPlaintextBytes
	if defaultLimit <= 0 {
		defaultLimit = DefaultPlatformManualDecryptLimit()
	}
	hardCeiling := opts.AbsoluteMaxBytes
	if hardCeiling <= 0 {
		hardCeiling = AbsoluteMaxWholeFileDecryptLimit
	}
	if hardCeiling < defaultLimit {
		hardCeiling = defaultLimit
	}

	// Pre-download size check from URL fragment to avoid wasting Tor bandwidth before user confirms.
	if ref.Size > hardCeiling {
		return nil, nil, fmt.Errorf("%w: declared size %d exceeds %d bytes", ErrMediaExceedsAbsoluteLimit, ref.Size, hardCeiling)
	}
	if !opts.ConfirmLarge && ref.Size > defaultLimit {
		return nil, nil, &MediaSizeConfirmationError{DeclaredSize: ref.Size, DefaultLimit: defaultLimit}
	}

	effectivePlaintextLimit := defaultLimit
	if opts.ConfirmLarge {
		effectivePlaintextLimit = hardCeiling
	}
	effectiveSpoolLimit := effectivePlaintextLimit + BlossomPaddingOverheadBytes
	hardSpoolCeiling := hardCeiling + BlossomPaddingOverheadBytes

	var client *http.Client
	if torMgr != nil {
		client = torMgr.GetUntrustedHTTPClient(0) // rely on context deadline + SSRF/redirect guards
	} else {
		client = (&tor.TorManager{}).GetUntrustedHTTPClient(0)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, ref.DownloadURL, nil)
	if err != nil {
		return nil, nil, err
	}
	req.Header.Set("User-Agent", "NostrBBS/2.0 (Anonymous; Tor)")

	resp, err := client.Do(req)
	if err != nil {
		return nil, nil, fmt.Errorf("download failed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, nil, fmt.Errorf("blob download returned status %d", resp.StatusCode)
	}

	// Pre-body Content-Length check before spooling.
	if resp.ContentLength > hardSpoolCeiling {
		return nil, nil, fmt.Errorf("%w: response length %d exceeds %d bytes", ErrMediaExceedsAbsoluteLimit, resp.ContentLength, hardCeiling)
	}
	if !opts.ConfirmLarge && resp.ContentLength > effectiveSpoolLimit {
		return nil, nil, &MediaSizeConfirmationError{DeclaredSize: resp.ContentLength, DefaultLimit: defaultLimit}
	}

	contentLen := resp.ContentLength
	if contentLen <= 0 && ref.Size > 0 {
		contentLen = ref.Size
	}

	// Spool response body to a unique private (0600) temp file with hard byte limit.
	tempDir := opts.TempDir
	if tempDir == "" {
		tempDir = os.TempDir()
	}
	tmpFile, err := os.CreateTemp(tempDir, ".voq-media-*")
	if err != nil {
		return nil, nil, fmt.Errorf("failed to create media spool file: %w", err)
	}
	tmpPath := tmpFile.Name()
	_ = os.Chmod(tmpPath, 0600)
	defer func() {
		_ = tmpFile.Close()
		_ = os.Remove(tmpPath)
	}()

	chunk := make([]byte, 32*1024)
	var totalRead int64
	for {
		n, rErr := resp.Body.Read(chunk)
		if n > 0 {
			totalRead += int64(n)
			if totalRead > effectiveSpoolLimit {
				if !opts.ConfirmLarge && totalRead <= hardSpoolCeiling {
					return nil, nil, &MediaSizeConfirmationError{DeclaredSize: totalRead, DefaultLimit: defaultLimit}
				}
				return nil, nil, fmt.Errorf("%w: stream exceeded %d bytes", ErrMediaExceedsAbsoluteLimit, effectivePlaintextLimit)
			}
			if _, wErr := tmpFile.Write(chunk[:n]); wErr != nil {
				return nil, nil, fmt.Errorf("failed to write media spool file: %w", wErr)
			}
			if onProgress != nil {
				onProgress(totalRead, contentLen)
			}
		}
		if rErr != nil {
			if rErr == io.EOF {
				break
			}
			return nil, nil, fmt.Errorf("failed to read response: %w", rErr)
		}
	}

	if err := tmpFile.Close(); err != nil {
		return nil, nil, fmt.Errorf("failed to close media spool file: %w", err)
	}
	rawBytes, err := os.ReadFile(tmpPath)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to read spooled media: %w", err)
	}

	if ref.KeyHex == "" || ref.NonceHex == "" {
		return rawBytes, ref, nil
	}

	key, err := hex.DecodeString(ref.KeyHex)
	if err != nil || len(key) != 32 {
		return nil, nil, errors.New("invalid aes key in url fragment")
	}
	nonce, err := hex.DecodeString(ref.NonceHex)
	if err != nil || len(nonce) != 12 {
		return nil, nil, errors.New("invalid nonce in url fragment")
	}

	plaintext, err := DecryptFileAESGCMInPlace(rawBytes, key, nonce)
	if err != nil {
		return nil, nil, fmt.Errorf("decryption failed: %w", err)
	}

	// Truncate blob padding if ref.Size specifies original unpadded file size
	if ref.Size > 0 && int64(len(plaintext)) > ref.Size {
		plaintext = plaintext[:ref.Size]
	}

	if ref.OriginalX != "" {
		checkHash := sha256.Sum256(plaintext)
		if hex.EncodeToString(checkHash[:]) != ref.OriginalX {
			return nil, nil, errors.New("sha256 hash mismatch after decryption")
		}
	}

	return plaintext, ref, nil
}
