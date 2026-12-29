package media

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"

	"nostr_bbs/pkg/tor"
)

const (
	// DefaultMultiBlockSize is the independent E2E-encrypted block size for Multi-Block Blossom v3 (4 MiB).
	DefaultMultiBlockSize int64 = 4 * 1024 * 1024
	// MinMultiBlockSize is the minimum allowed v3 block size (64 KiB, supporting compact unit tests).
	MinMultiBlockSize int64 = 64 * 1024
	// MaxMultiBlockSize is the maximum allowed v3 block size (16 MiB).
	MaxMultiBlockSize int64 = 16 * 1024 * 1024
	// MaxMultiBlockCount caps total manifest blocks to prevent manifest amplification attacks.
	MaxMultiBlockCount = 2048
	// MaxMultiBlockURLsPerBlock caps mirror URLs per block to prevent request amplification.
	MaxMultiBlockURLsPerBlock = 8
	// MaxV3ManifestCiphertextBytes caps encrypted v3 manifest blob downloads (2 MiB).
	MaxV3ManifestCiphertextBytes int64 = 2 * 1024 * 1024
)

var (
	// MultiBlockV3ThresholdBytes is the outbound size cutoff above which Blossom uploads use
	// Multi-Block Chunked Blossom v3. Starts at 32 MiB for backward compatibility with v1.0.88 peers
	// and can be lowered to 8 MiB in Release N+1 once peers support v3.
	MultiBlockV3ThresholdBytes int64 = 32 * 1024 * 1024
	// MultiBlockUploadWorkers controls concurrent block uploads (2-3 workers).
	MultiBlockUploadWorkers = 3
	// MultiBlockDownloadWorkers controls concurrent block downloads.
	MultiBlockDownloadWorkers = 3
)

// MultiBlockEntry describes one independent E2E-encrypted block stored on one or more Blossom servers.
type MultiBlockEntry struct {
	Index      int      `json:"i"`
	PlainSize  int64    `json:"ps"`
	CipherSize int64    `json:"cs"`
	CipherSHA  string   `json:"csha"`
	PlainSHA   string   `json:"psha"`
	ChunkSize  int64    `json:"ics"`
	URLs       []string `json:"urls"`
}

// MultiBlockManifest is the compact E2E-encrypted block map uploaded as the root v3 Blossom blob.
type MultiBlockManifest struct {
	Version    int               `json:"v"`
	BlockSize  int64             `json:"bs"`
	BlockCount int               `json:"bc"`
	TotalSize  int64             `json:"size"`
	OrigSHA256 string            `json:"x"`
	MimeType   string            `json:"m,omitempty"`
	FileName   string            `json:"name,omitempty"`
	Blocks     []MultiBlockEntry `json:"blocks"`
}

// MultiBlockResumeState stores confirmed block metadata on disk (0600) so interrupted large
// uploads resume without re-uploading already confirmed blocks.
type MultiBlockResumeState struct {
	SessionID      string                  `json:"session_id"`
	FileSize       int64                   `json:"file_size"`
	OrigSHA256     string                  `json:"orig_sha256"`
	BlockSize      int64                   `json:"block_size"`
	BlockCount     int                     `json:"block_count"`
	MasterKeyHex   string                  `json:"master_key_hex"`
	MasterNonceHex string                  `json:"master_nonce_hex"`
	Confirmed      map[int]MultiBlockEntry `json:"confirmed"`
}

func maxMultiBlockCipherSize(plainSize, chunkSize int64) int64 {
	numChunks := (plainSize-1)/chunkSize + 1
	return plainSize + numChunks*gcmTagSize + blossomMaxQuantumStep
}

func isValidBlossomBlobURL(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return false
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return false
	}
	if u.Host == "" || u.Fragment != "" {
		return false
	}
	return true
}

func validateMultiBlockURLs(urls []string) error {
	if len(urls) == 0 {
		return errors.New("no mirror URLs provided")
	}
	if len(urls) > MaxMultiBlockURLsPerBlock {
		return fmt.Errorf("too many mirror URLs (%d > %d)", len(urls), MaxMultiBlockURLsPerBlock)
	}
	for _, raw := range urls {
		if !isValidBlossomBlobURL(raw) {
			return fmt.Errorf("invalid mirror URL %q", raw)
		}
	}
	return nil
}

func makeMonotonicProgress(fn func(done, total int64)) func(done, total int64) {
	if fn == nil {
		return nil
	}
	var mu sync.Mutex
	var highWater int64
	return func(done, total int64) {
		mu.Lock()
		if done < highWater {
			done = highWater
		} else {
			highWater = done
		}
		fn(done, total)
		mu.Unlock()
	}
}

// ValidateMultiBlockParams validates v3 block size, block count, and total file size bounds.
func ValidateMultiBlockParams(blockSize int64, blockCount int, totalSize int64) error {
	if blockSize < MinMultiBlockSize || blockSize > MaxMultiBlockSize {
		return fmt.Errorf("block size %d out of allowed range [%d, %d]", blockSize, MinMultiBlockSize, MaxMultiBlockSize)
	}
	if totalSize <= 0 {
		return errors.New("total size must be positive")
	}
	if blockCount <= 0 || blockCount > MaxMultiBlockCount {
		return fmt.Errorf("block count %d out of allowed range [1, %d]", blockCount, MaxMultiBlockCount)
	}
	maxTotal := int64(MaxMultiBlockCount) * blockSize
	if totalSize > maxTotal {
		return fmt.Errorf("total size %d exceeds maximum allowed %d for block size %d", totalSize, maxTotal, blockSize)
	}
	expectedCount64 := (totalSize-1)/blockSize + 1
	if int64(blockCount) != expectedCount64 {
		return fmt.Errorf("block count %d does not match size %d / block_size %d (expected %d)", blockCount, totalSize, blockSize, expectedCount64)
	}
	return nil
}

// ConstructMediaURLV3 builds a v=3 Multi-Block Blossom URL with fragment encryption keys and bounds.
func ConstructMediaURLV3(manifestBlobURL, keyHex, nonceHex string, blockSize int64, blockCount int, origSHA, mimeType, fileName string, origSize int64) string {
	vals := url.Values{}
	vals.Set("v", "3")
	vals.Set("k3", keyHex)
	vals.Set("n3", nonceHex)
	vals.Set("bs", strconv.FormatInt(blockSize, 10))
	vals.Set("bc", strconv.Itoa(blockCount))
	if origSHA != "" {
		vals.Set("x", origSHA)
	}
	if mimeType != "" {
		vals.Set("m", mimeType)
	}
	if fileName != "" {
		vals.Set("name", fileName)
	}
	if origSize > 0 {
		vals.Set("size", strconv.FormatInt(origSize, 10))
	}
	return manifestBlobURL + "#" + vals.Encode()
}

// IsV3MediaURL reports whether rawURL is a Multi-Block Chunked Blossom v3 URL.
func IsV3MediaURL(rawURL string) bool {
	idx := strings.Index(rawURL, "#")
	if idx == -1 || idx+1 >= len(rawURL) {
		return false
	}
	vals, err := url.ParseQuery(rawURL[idx+1:])
	if err != nil {
		return false
	}
	return vals.Get("v") == "3" && vals.Get("k3") != "" && vals.Get("n3") != ""
}

// DeriveMultiBlockKeyAndNonce derives an independent 32-byte AES-256 key and 12-byte GCM base nonce
// for blockIndex using HKDF-SHA256 bound to masterKey, masterNonce, and blockIndex.
func DeriveMultiBlockKeyAndNonce(masterKey, masterNonce []byte, blockIndex int) (key []byte, nonce []byte, err error) {
	if len(masterKey) != 32 {
		return nil, nil, errors.New("master key must be 32 bytes")
	}
	if len(masterNonce) != 12 {
		return nil, nil, errors.New("master nonce must be 12 bytes")
	}
	if blockIndex < 0 {
		return nil, nil, errors.New("blockIndex must be non-negative")
	}
	info := fmt.Sprintf("voq-blossom-v3-block:%d", blockIndex)
	derived, err := hkdf.Key(sha256.New, masterKey, masterNonce, info, 44)
	if err != nil {
		return nil, nil, fmt.Errorf("hkdf block derivation failed: %w", err)
	}
	return derived[:32], derived[32:44], nil
}

// DeriveMultiBlockManifestKeyAndNonce derives the AES-256 key and 12-byte GCM nonce for the v3 manifest blob.
func DeriveMultiBlockManifestKeyAndNonce(masterKey, masterNonce []byte) (key []byte, nonce []byte, err error) {
	if len(masterKey) != 32 {
		return nil, nil, errors.New("master key must be 32 bytes")
	}
	if len(masterNonce) != 12 {
		return nil, nil, errors.New("master nonce must be 12 bytes")
	}
	derived, err := hkdf.Key(sha256.New, masterKey, masterNonce, "voq-blossom-v3-manifest", 44)
	if err != nil {
		return nil, nil, fmt.Errorf("hkdf manifest derivation failed: %w", err)
	}
	return derived[:32], derived[32:44], nil
}

func manifestAAD(origSHA string, totalSize int64) []byte {
	return []byte(fmt.Sprintf("voq-blossom-v3-manifest:%s:%d", strings.ToLower(strings.TrimSpace(origSHA)), totalSize))
}

// EncryptMultiBlockManifest serializes and AES-256-GCM encrypts a MultiBlockManifest bound to origSHA and totalSize.
func EncryptMultiBlockManifest(m *MultiBlockManifest, masterKey, masterNonce []byte) ([]byte, error) {
	if m == nil {
		return nil, errors.New("nil manifest")
	}
	if err := ValidateMultiBlockParams(m.BlockSize, m.BlockCount, m.TotalSize); err != nil {
		return nil, err
	}
	raw, err := json.Marshal(m)
	if err != nil {
		return nil, err
	}
	mKey, mNonce, err := DeriveMultiBlockManifestKeyAndNonce(masterKey, masterNonce)
	if err != nil {
		return nil, err
	}
	blk, err := aes.NewCipher(mKey)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(blk)
	if err != nil {
		return nil, err
	}
	return gcm.Seal(nil, mNonce, raw, manifestAAD(m.OrigSHA256, m.TotalSize)), nil
}

// DecryptMultiBlockManifest decrypts and validates a v3 MultiBlockManifest against URL-supplied bounds.
func DecryptMultiBlockManifest(ciphertext, masterKey, masterNonce []byte, expectedOrigSHA string, expectedTotalSize int64, expectedBlockSize int64, expectedBlockCount int) (*MultiBlockManifest, error) {
	if int64(len(ciphertext)) > MaxV3ManifestCiphertextBytes {
		return nil, errors.New("v3 manifest ciphertext exceeds maximum allowed size")
	}
	mKey, mNonce, err := DeriveMultiBlockManifestKeyAndNonce(masterKey, masterNonce)
	if err != nil {
		return nil, err
	}
	blk, err := aes.NewCipher(mKey)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(blk)
	if err != nil {
		return nil, err
	}
	plain, err := gcm.Open(nil, mNonce, ciphertext, manifestAAD(expectedOrigSHA, expectedTotalSize))
	if err != nil {
		return nil, fmt.Errorf("v3 manifest decryption failed: %w", err)
	}
	var m MultiBlockManifest
	if err := json.Unmarshal(plain, &m); err != nil {
		return nil, fmt.Errorf("invalid v3 manifest JSON: %w", err)
	}
	if m.Version != MediaVersionV3 {
		return nil, fmt.Errorf("unexpected v3 manifest version: %d", m.Version)
	}
	if err := ValidateMultiBlockParams(m.BlockSize, m.BlockCount, m.TotalSize); err != nil {
		return nil, fmt.Errorf("v3 manifest invalid params: %w", err)
	}
	if m.BlockSize != expectedBlockSize || m.BlockCount != expectedBlockCount || m.TotalSize != expectedTotalSize {
		return nil, errors.New("v3 manifest dimensions mismatch URL fragment")
	}
	if !strings.EqualFold(strings.TrimSpace(m.OrigSHA256), strings.TrimSpace(expectedOrigSHA)) {
		return nil, errors.New("v3 manifest orig_sha256 mismatch URL fragment")
	}
	if len(m.Blocks) != expectedBlockCount {
		return nil, fmt.Errorf("v3 manifest block list length %d != expected %d", len(m.Blocks), expectedBlockCount)
	}
	var sumPlain int64
	for i, b := range m.Blocks {
		if b.Index != i {
			return nil, fmt.Errorf("v3 manifest block %d has unexpected index %d", i, b.Index)
		}
		if b.PlainSize <= 0 || b.PlainSize > m.BlockSize {
			return nil, fmt.Errorf("v3 manifest block %d has invalid plain size %d", i, b.PlainSize)
		}
		if i < expectedBlockCount-1 && b.PlainSize != m.BlockSize {
			return nil, fmt.Errorf("v3 manifest non-final block %d plain size %d != block_size %d", i, b.PlainSize, m.BlockSize)
		}
		if err := ValidateChunkSize(b.ChunkSize); err != nil {
			return nil, fmt.Errorf("v3 manifest block %d invalid inner chunk size: %w", i, err)
		}
		maxCipher := maxMultiBlockCipherSize(b.PlainSize, b.ChunkSize)
		if b.CipherSize < 0 || (b.CipherSize > 0 && b.CipherSize > maxCipher) {
			return nil, fmt.Errorf("v3 manifest block %d cipher size %d out of allowed bounds [0, %d]", i, b.CipherSize, maxCipher)
		}
		if csha := strings.TrimSpace(b.CipherSHA); csha != "" {
			if decoded, hErr := hex.DecodeString(csha); hErr != nil || len(decoded) != 32 {
				return nil, fmt.Errorf("v3 manifest block %d has invalid cipher sha256", i)
			}
		}
		if err := validateMultiBlockURLs(b.URLs); err != nil {
			return nil, fmt.Errorf("v3 manifest block %d invalid URLs: %w", i, err)
		}
		sumPlain += b.PlainSize
	}
	if sumPlain != expectedTotalSize {
		return nil, fmt.Errorf("v3 manifest block plain sizes sum to %d != total size %d", sumPlain, expectedTotalSize)
	}
	return &m, nil
}

func innerChunkSizeForBlock(blockSize int64) int64 {
	if blockSize >= DefaultChunkSize {
		return DefaultChunkSize
	}
	if blockSize >= MinChunkSize {
		return MinChunkSize
	}
	return MinChunkSize
}

func computeFileSHA256Streaming(filePath string) (string, int64, error) {
	f, err := os.Open(filePath)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return "", 0, err
	}
	return hex.EncodeToString(h.Sum(nil)), n, nil
}

func sanitizeResumeSessionID(sessionID string) string {
	var sb strings.Builder
	for _, r := range sessionID {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '-' {
			sb.WriteRune(r)
		}
	}
	out := sb.String()
	if len(out) > 64 {
		out = out[:64]
	}
	return out
}

func resumeStatePath(resumeDir, sessionID string) string {
	clean := sanitizeResumeSessionID(sessionID)
	if clean == "" {
		return ""
	}
	if resumeDir == "" {
		resumeDir = os.TempDir()
	}
	return filepath.Join(resumeDir, ".voq-mb3-resume-"+clean+".json")
}

func loadMultiBlockResumeState(path string, fileSize int64, origSHA string, blockSize int64, blockCount int) *MultiBlockResumeState {
	if path == "" {
		return nil
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var st MultiBlockResumeState
	if err := json.Unmarshal(raw, &st); err != nil {
		return nil
	}
	if st.FileSize != fileSize || st.OrigSHA256 != origSHA || st.BlockSize != blockSize || st.BlockCount != blockCount {
		return nil
	}
	if k, err := hex.DecodeString(st.MasterKeyHex); err != nil || len(k) != 32 {
		return nil
	}
	if n, err := hex.DecodeString(st.MasterNonceHex); err != nil || len(n) != 12 {
		return nil
	}
	if st.Confirmed == nil {
		st.Confirmed = make(map[int]MultiBlockEntry)
	}
	return &st
}

func saveMultiBlockResumeState(path string, st *MultiBlockResumeState) {
	if path == "" || st == nil {
		return
	}
	dir := filepath.Dir(path)
	_ = os.MkdirAll(dir, 0700)
	raw, err := json.Marshal(st)
	if err != nil {
		return
	}
	tmp, err := osCreateTemp0600(dir, ".voq-mb3-tmp-*")
	if err != nil {
		return
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(raw); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return
	}
	_ = tmp.Close()
	if err := os.Rename(tmpName, path); err != nil {
		_ = os.Remove(tmpName)
	}
}

func isValidResumedBlockEntry(entry MultiBlockEntry, expectedIndex int, expectedPlainLen int64) bool {
	if entry.Index != expectedIndex || entry.PlainSize != expectedPlainLen {
		return false
	}
	if err := ValidateChunkSize(entry.ChunkSize); err != nil {
		return false
	}
	maxCipher := maxMultiBlockCipherSize(expectedPlainLen, entry.ChunkSize)
	if entry.CipherSize < 0 || (entry.CipherSize > 0 && entry.CipherSize > maxCipher) {
		return false
	}
	if psha, err := hex.DecodeString(strings.TrimSpace(entry.PlainSHA)); err != nil || len(psha) != 32 {
		return false
	}
	if csha := strings.TrimSpace(entry.CipherSHA); csha != "" {
		if decoded, err := hex.DecodeString(csha); err != nil || len(decoded) != 32 {
			return false
		}
	}
	return validateMultiBlockURLs(entry.URLs) == nil
}

// MultiBlockUploadOptions configures v=3 Multi-Block Blossom uploads and resumable session persistence.
type MultiBlockUploadOptions struct {
	SessionID string
	ResumeDir string
	BlockSize int64 // 0 uses DefaultMultiBlockSize (4 MiB)
	Workers   int   // 0 uses MultiBlockUploadWorkers (3)
}

// UploadEncryptedMediaFileV3WithResume splits filePath into independent 4 MiB E2E-encrypted blocks
// (HKDF-SHA256 per-block keys + per-block ephemeral BUD-11 auth), uploads blocks concurrently across
// Blossom servers with per-block cross-server failover and disk-persisted resume state keyed by
// SessionID, then uploads the compact encrypted manifest blob and returns a #v=3&... MediaRef.
func UploadEncryptedMediaFileV3WithResume(
	ctx context.Context,
	torMgr *tor.TorManager,
	serverBaseURL string,
	filePath string,
	fileName string,
	opts MultiBlockUploadOptions,
	onProgress func(uploaded, total int64),
) (*MediaRef, error) {
	origSHA, origSize, err := computeFileSHA256Streaming(filePath)
	if err != nil {
		return nil, fmt.Errorf("failed to hash source file: %w", err)
	}
	if origSize <= 0 {
		return nil, errors.New("empty file")
	}
	if fileName == "" {
		fileName = filepath.Base(filePath)
	}

	blockSize := opts.BlockSize
	if blockSize <= 0 {
		blockSize = DefaultMultiBlockSize
	}
	if blockSize < MinMultiBlockSize || blockSize > MaxMultiBlockSize {
		return nil, fmt.Errorf("block size %d out of allowed range [%d, %d]", blockSize, MinMultiBlockSize, MaxMultiBlockSize)
	}
	blockCount64 := (origSize-1)/blockSize + 1
	if blockCount64 > MaxMultiBlockCount {
		return nil, fmt.Errorf("block count %d out of allowed range [1, %d]", blockCount64, MaxMultiBlockCount)
	}
	blockCount := int(blockCount64)
	if err := ValidateMultiBlockParams(blockSize, blockCount, origSize); err != nil {
		return nil, err
	}

	// Read leading 512 bytes for MIME detection.
	srcHdrFile, err := os.Open(filePath)
	if err != nil {
		return nil, fmt.Errorf("failed to open file: %w", err)
	}
	hdr := make([]byte, 512)
	hn, _ := srcHdrFile.Read(hdr)
	_ = srcHdrFile.Close()
	mimeType := DetectMimeType(fileName, hdr[:hn])

	// Load or initialize persisted resume state keyed by sessionID.
	resPath := resumeStatePath(opts.ResumeDir, opts.SessionID)
	resumeState := loadMultiBlockResumeState(resPath, origSize, origSHA, blockSize, blockCount)
	var masterKey, masterNonce []byte
	if resumeState != nil {
		masterKey, _ = hex.DecodeString(resumeState.MasterKeyHex)
		masterNonce, _ = hex.DecodeString(resumeState.MasterNonceHex)
	} else {
		masterKey = make([]byte, 32)
		if _, err := io.ReadFull(rand.Reader, masterKey); err != nil {
			return nil, fmt.Errorf("failed to generate v3 master key: %w", err)
		}
		masterNonce = make([]byte, 12)
		if _, err := io.ReadFull(rand.Reader, masterNonce); err != nil {
			return nil, fmt.Errorf("failed to generate v3 master nonce: %w", err)
		}
		resumeState = &MultiBlockResumeState{
			SessionID:      opts.SessionID,
			FileSize:       origSize,
			OrigSHA256:     origSHA,
			BlockSize:      blockSize,
			BlockCount:     blockCount,
			MasterKeyHex:   hex.EncodeToString(masterKey),
			MasterNonceHex: hex.EncodeToString(masterNonce),
			Confirmed:      make(map[int]MultiBlockEntry),
		}
		saveMultiBlockResumeState(resPath, resumeState)
	}

	reportProgress := makeMonotonicProgress(onProgress)

	// Determine pending blocks and initial confirmed byte progress (strictly validating resumed entries).
	var confirmedBytes atomic.Int64
	var pending []int
	for i := 0; i < blockCount; i++ {
		expectedPlainLen := blockSize
		if int64(i)*blockSize+expectedPlainLen > origSize {
			expectedPlainLen = origSize - int64(i)*blockSize
		}
		if entry, ok := resumeState.Confirmed[i]; ok && isValidResumedBlockEntry(entry, i, expectedPlainLen) {
			confirmedBytes.Add(entry.PlainSize)
		} else {
			delete(resumeState.Confirmed, i)
			pending = append(pending, i)
		}
	}
	if reportProgress != nil {
		reportProgress(confirmedBytes.Load(), origSize)
	}

	workers := opts.Workers
	if workers <= 0 {
		workers = MultiBlockUploadWorkers
	}
	if workers < 1 {
		workers = 1
	}
	if workers > 3 {
		workers = 3
	}
	if len(pending) < workers && len(pending) > 0 {
		workers = len(pending)
	}

	innerCS := innerChunkSizeForBlock(blockSize)

	var stateMu sync.Mutex
	workCtx, workCancel := context.WithCancel(ctx)
	defer workCancel()

	var firstErrMu sync.Mutex
	var firstErr error
	setErr := func(e error) {
		firstErrMu.Lock()
		if firstErr == nil {
			firstErr = e
			workCancel()
		}
		firstErrMu.Unlock()
	}

	jobCh := make(chan int, len(pending))
	for _, idx := range pending {
		jobCh <- idx
	}
	close(jobCh)

	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for blockIdx := range jobCh {
				if workCtx.Err() != nil {
					return
				}
				offset := int64(blockIdx) * blockSize
				plainLen := blockSize
				if offset+plainLen > origSize {
					plainLen = origSize - offset
				}

				bKey, bNonce, kErr := DeriveMultiBlockKeyAndNonce(masterKey, masterNonce, blockIdx)
				if kErr != nil {
					setErr(kErr)
					return
				}

				// Stream this block from filePath into a private 0600 encrypted block temp file (O(innerCS) RAM).
				f, fErr := os.Open(filePath)
				if fErr != nil {
					setErr(fErr)
					return
				}
				secReader := io.NewSectionReader(f, offset, plainLen)
				encTmp, tmpErr := osCreateTemp0600(opts.ResumeDir, ".voq-mb3-blk-*")
				if tmpErr != nil {
					_ = f.Close()
					setErr(tmpErr)
					return
				}
				encTmpPath := encTmp.Name()

				encRes, encErr := encryptStreamChunkedAEADWithKeys(secReader, encTmp, plainLen, innerCS, bKey, bNonce)
				_ = f.Close()
				if encErr != nil {
					_ = encTmp.Close()
					_ = os.Remove(encTmpPath)
					setErr(fmt.Errorf("v3 block %d encryption failed: %w", blockIdx, encErr))
					return
				}

				// Fresh single-use ephemeral BUD-11 keypair per block for unlinkability.
				ephPriv, ephPub, _ := GenerateEphemeralBlossomKey()

				// Dynamically rank servers per block so stalled/failing servers automatically fail over per block.
				candidates := buildBlossomServerCandidates(serverBaseURL, "application/octet-stream")
				blobURL, _, upErr := uploadBlobToBlossomServers(
					workCtx,
					torMgr,
					candidates,
					"application/octet-stream",
					encRes.BlobSHA256,
					encRes.BlobSize,
					func() (io.Reader, error) {
						if _, sErr := encTmp.Seek(0, io.SeekStart); sErr != nil {
							return nil, sErr
						}
						return encTmp, nil
					},
					ephPriv,
					ephPub,
					nil,
				)
				_ = encTmp.Close()
				_ = os.Remove(encTmpPath)

				if upErr != nil {
					setErr(fmt.Errorf("v3 block %d/%d upload failed: %w", blockIdx+1, blockCount, upErr))
					return
				}

				entry := MultiBlockEntry{
					Index:      blockIdx,
					PlainSize:  plainLen,
					CipherSize: encRes.BlobSize,
					CipherSHA:  encRes.BlobSHA256,
					PlainSHA:   encRes.OrigSHA256,
					ChunkSize:  encRes.ChunkSize,
					URLs:       []string{blobURL},
				}

				stateMu.Lock()
				resumeState.Confirmed[blockIdx] = entry
				saveMultiBlockResumeState(resPath, resumeState)
				stateMu.Unlock()

				done := confirmedBytes.Add(plainLen)
				if reportProgress != nil {
					reportProgress(done, origSize)
				}
			}
		}()
	}
	wg.Wait()

	if firstErr != nil {
		return nil, firstErr
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}

	// Build final ordered block list and encrypt compact manifest.
	blocks := make([]MultiBlockEntry, blockCount)
	for i := 0; i < blockCount; i++ {
		e, ok := resumeState.Confirmed[i]
		if !ok || len(e.URLs) == 0 {
			return nil, fmt.Errorf("missing confirmed v3 block %d/%d", i, blockCount)
		}
		blocks[i] = e
	}

	manifest := &MultiBlockManifest{
		Version:    MediaVersionV3,
		BlockSize:  blockSize,
		BlockCount: blockCount,
		TotalSize:  origSize,
		OrigSHA256: origSHA,
		MimeType:   mimeType,
		FileName:   fileName,
		Blocks:     blocks,
	}

	manifestCT, err := EncryptMultiBlockManifest(manifest, masterKey, masterNonce)
	if err != nil {
		return nil, fmt.Errorf("failed to encrypt v3 manifest: %w", err)
	}
	manifestSum := sha256.Sum256(manifestCT)
	manifestSHA := hex.EncodeToString(manifestSum[:])

	ephPriv, ephPub, _ := GenerateEphemeralBlossomKey()
	manifestCandidates := buildBlossomServerCandidates(serverBaseURL, "application/octet-stream")
	manifestURL, _, err := uploadBlobToBlossomServers(
		ctx,
		torMgr,
		manifestCandidates,
		"application/octet-stream",
		manifestSHA,
		int64(len(manifestCT)),
		func() (io.Reader, error) {
			return bytes.NewReader(manifestCT), nil
		},
		ephPriv,
		ephPub,
		nil,
	)
	if err != nil {
		return nil, fmt.Errorf("v3 manifest upload failed: %w", err)
	}

	// Clean up persisted resume state once manifest is safely uploaded.
	if resPath != "" {
		_ = os.Remove(resPath)
	}

	keyHex := hex.EncodeToString(masterKey)
	nonceHex := hex.EncodeToString(masterNonce)
	fullURL := ConstructMediaURLV3(manifestURL, keyHex, nonceHex, blockSize, blockCount, origSHA, mimeType, fileName, origSize)

	return &MediaRef{
		URL:         fullURL,
		DownloadURL: manifestURL,
		Version:     MediaVersionV3,
		BlockSize:   blockSize,
		BlockCount:  blockCount,
		KeyHex:      keyHex,
		NonceHex:    nonceHex,
		OriginalX:   origSHA,
		MimeType:    mimeType,
		FileName:    fileName,
		Size:        origSize,
	}, nil
}

// downloadRawBlobWithFallback downloads an encrypted blob URL to destFile using StallWatchdog
// and automatic normal-mode Sub-12KB Range fallback on stall.
func downloadRawBlobWithFallback(
	ctx context.Context,
	torMgr *tor.TorManager,
	httpClient *http.Client,
	blobURL string,
	destFile *os.File,
	maxBytes int64,
) (int64, error) {
	stallTimeout := EffectiveStallTimeout(torMgr)
	serverBase := extractBlossomServerBase(blobURL)

	attemptGET := func() (int64, bool, error) {
		if _, sErr := destFile.Seek(0, io.SeekStart); sErr != nil {
			return 0, false, sErr
		}
		if tErr := destFile.Truncate(0); tErr != nil {
			return 0, false, tErr
		}

		getCtx, getCancel := context.WithCancel(ctx)
		defer getCancel()
		wd := NewStallWatchdog(stallTimeout, getCancel, nil)
		defer wd.Stop()

		req, rErr := http.NewRequestWithContext(getCtx, http.MethodGet, blobURL, nil)
		if rErr != nil {
			return 0, false, rErr
		}
		req.Header.Set("User-Agent", "NostrBBS/2.0 (Anonymous; Tor)")

		resp, doErr := httpClient.Do(req)
		if doErr != nil {
			if wd.Tripped() {
				return 0, true, fmt.Errorf("download failed: %w: %v", ErrTransferStalled, doErr)
			}
			return 0, false, fmt.Errorf("download failed: %w", doErr)
		}
		defer resp.Body.Close()

		if resp.StatusCode != http.StatusOK {
			return 0, false, fmt.Errorf("blob download returned status %d", resp.StatusCode)
		}
		if resp.ContentLength > maxBytes {
			return 0, false, fmt.Errorf("%w: response length %d exceeds %d bytes", ErrMediaExceedsAbsoluteLimit, resp.ContentLength, maxBytes)
		}

		wd.SetCloser(resp.Body)
		wd.Reset()
		wdReader := wd.WrapReader(resp.Body)

		buf := make([]byte, 32*1024)
		var totalRead int64
		for {
			n, rErr := wdReader.Read(buf)
			if n > 0 {
				totalRead += int64(n)
				if totalRead > maxBytes {
					return totalRead, false, fmt.Errorf("%w: stream exceeded %d bytes", ErrMediaExceedsAbsoluteLimit, maxBytes)
				}
				if _, wErr := destFile.Write(buf[:n]); wErr != nil {
					return totalRead, false, wErr
				}
			}
			if rErr != nil {
				if rErr == io.EOF {
					if resp.ContentLength > 0 && totalRead < resp.ContentLength {
						return totalRead, true, fmt.Errorf("truncated response: %w (%d/%d bytes)", io.ErrUnexpectedEOF, totalRead, resp.ContentLength)
					}
					break
				}
				return totalRead, wd.Tripped(), rErr
			}
		}
		return totalRead, false, nil
	}

	written, stalled, err := attemptGET()
	if err == nil {
		return written, nil
	}
	if ctx.Err() != nil {
		return 0, ctx.Err()
	}
	if shouldAttemptRangeFallback(err, stalled) {
		if serverBase != "" && ctx.Err() == nil {
			RecordBlossomStall(serverBase, "download_stalled")
		}
		if canUseSub12KBRangeFallback(torMgr) && ctx.Err() == nil {
			return downloadBlobViaSub12KBRange(
				ctx,
				httpClient,
				blobURL,
				destFile,
				maxBytes,
				maxBytes,
				maxBytes,
				true,
				nil,
			)
		}
	}
	return 0, err
}

// DownloadAndDecryptMediaV3ToFile fetches and authenticates a Multi-Block Blossom v3 manifest,
// downloads independent blocks concurrently (applying per-block StallWatchdog and Sub-12KB Range
// fallback), decrypts each block in bounded O(4 MiB) memory into a private 0600 output file,
// and verifies the streaming SHA-256 digest of the reassembled plaintext file.
func DownloadAndDecryptMediaV3ToFile(
	ctx context.Context,
	torMgr *tor.TorManager,
	mediaURL string,
	opts DownloadOptions,
	onProgress func(downloaded, total int64),
) (string, *MediaRef, error) {
	ref, err := ParseMediaURLWithFragment(mediaURL)
	if err != nil {
		return "", nil, err
	}
	if ref.Version != MediaVersionV3 {
		return "", nil, errors.New("media URL is not Multi-Block Blossom v3")
	}

	defaultLimit := opts.MaxPlaintextBytes
	if defaultLimit <= 0 {
		defaultLimit = DefaultPlatformV2ConfirmLimit()
	}
	hardCeiling := opts.AbsoluteMaxBytes
	if hardCeiling <= 0 {
		hardCeiling = HardPlatformV2DiskCeiling()
	}
	if hardCeiling < defaultLimit {
		hardCeiling = defaultLimit
	}
	if ref.Size > hardCeiling {
		return "", nil, fmt.Errorf("%w: declared size %d exceeds %d bytes", ErrMediaExceedsAbsoluteLimit, ref.Size, hardCeiling)
	}
	if !opts.ConfirmLarge && ref.Size > defaultLimit {
		return "", nil, &MediaSizeConfirmationError{DeclaredSize: ref.Size, DefaultLimit: defaultLimit}
	}

	masterKey, err := hex.DecodeString(ref.KeyHex)
	if err != nil || len(masterKey) != 32 {
		return "", nil, errors.New("invalid v3 master key in url fragment")
	}
	masterNonce, err := hex.DecodeString(ref.NonceHex)
	if err != nil || len(masterNonce) != 12 {
		return "", nil, errors.New("invalid v3 master nonce in url fragment")
	}

	var httpClient *http.Client
	if torMgr != nil {
		httpClient = torMgr.GetUntrustedHTTPClient(0)
	} else {
		httpClient = (&tor.TorManager{}).GetUntrustedHTTPClient(0)
	}

	// Step 1: Fetch & decrypt manifest blob.
	manTmp, err := osCreateTemp0600(opts.TempDir, ".voq-mb3-man-*")
	if err != nil {
		return "", nil, fmt.Errorf("failed to create v3 manifest temp file: %w", err)
	}
	manTmpPath := manTmp.Name()
	defer func() {
		_ = manTmp.Close()
		_ = os.Remove(manTmpPath)
	}()

	if _, err := downloadRawBlobWithFallback(ctx, torMgr, httpClient, ref.DownloadURL, manTmp, MaxV3ManifestCiphertextBytes); err != nil {
		return "", nil, fmt.Errorf("failed to download v3 manifest: %w", err)
	}
	_ = manTmp.Close()
	manCipher, err := os.ReadFile(manTmpPath)
	if err != nil {
		return "", nil, fmt.Errorf("failed to read v3 manifest temp file: %w", err)
	}

	manifest, err := DecryptMultiBlockManifest(manCipher, masterKey, masterNonce, ref.OriginalX, ref.Size, ref.BlockSize, ref.BlockCount)
	if err != nil {
		return "", nil, err
	}

	// Step 2: Prepare private 0600 decrypted output file and download/decrypt blocks concurrently.
	decTmp, err := osCreateTemp0600(opts.TempDir, ".voq-media-v3-*")
	if err != nil {
		return "", nil, fmt.Errorf("failed to create v3 output temp file: %w", err)
	}
	decTmpPath := decTmp.Name()
	success := false
	defer func() {
		_ = decTmp.Close()
		if !success {
			_ = os.Remove(decTmpPath)
		}
	}()
	if err := decTmp.Truncate(ref.Size); err != nil {
		return "", nil, fmt.Errorf("failed to pre-size v3 output file: %w", err)
	}

	workers := MultiBlockDownloadWorkers
	if workers < 1 {
		workers = 2
	}
	if len(manifest.Blocks) < workers {
		workers = len(manifest.Blocks)
	}

	workCtx, workCancel := context.WithCancel(ctx)
	defer workCancel()

	var firstErrMu sync.Mutex
	var firstErr error
	setErr := func(e error) {
		firstErrMu.Lock()
		if firstErr == nil {
			firstErr = e
			workCancel()
		}
		firstErrMu.Unlock()
	}

	reportProgress := makeMonotonicProgress(onProgress)
	var doneBytes atomic.Int64
	jobCh := make(chan MultiBlockEntry, len(manifest.Blocks))
	for _, b := range manifest.Blocks {
		jobCh <- b
	}
	close(jobCh)

	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for entry := range jobCh {
				if workCtx.Err() != nil {
					return
				}

				bKey, bNonce, kErr := DeriveMultiBlockKeyAndNonce(masterKey, masterNonce, entry.Index)
				if kErr != nil {
					setErr(kErr)
					return
				}

				// Strictly cap downloaded ciphertext to derived plaintext+AEAD+padding ceiling
				// (never trust an inflated entry.CipherSize from a remote manifest).
				maxBlockCipher := maxMultiBlockCipherSize(entry.PlainSize, entry.ChunkSize)

				blkSpool, spErr := osCreateTemp0600(opts.TempDir, ".voq-mb3-dl-*")
				if spErr != nil {
					setErr(spErr)
					return
				}
				blkSpoolPath := blkSpool.Name()

				var (
					lastMirrorErr error
					decBytes      int64
					blockOK       bool
				)
				expectedCipherSHA := strings.ToLower(strings.TrimSpace(entry.CipherSHA))
				for _, u := range entry.URLs {
					if workCtx.Err() != nil {
						lastMirrorErr = workCtx.Err()
						break
					}
					if _, dlErr := downloadRawBlobWithFallback(workCtx, torMgr, httpClient, u, blkSpool, maxBlockCipher); dlErr != nil {
						lastMirrorErr = dlErr
						continue
					}
					if expectedCipherSHA != "" {
						if _, sErr := blkSpool.Seek(0, io.SeekStart); sErr != nil {
							lastMirrorErr = sErr
							continue
						}
						ch := sha256.New()
						if _, hErr := io.Copy(ch, blkSpool); hErr != nil {
							lastMirrorErr = hErr
							continue
						}
						actualCipherSHA := hex.EncodeToString(ch.Sum(nil))
						if !strings.EqualFold(actualCipherSHA, expectedCipherSHA) {
							lastMirrorErr = fmt.Errorf("v3 block %d cipher sha256 mismatch from mirror", entry.Index)
							continue
						}
					}
					if _, sErr := blkSpool.Seek(0, io.SeekStart); sErr != nil {
						lastMirrorErr = sErr
						continue
					}
					// Decrypt block inside mirror loop so a corrupted mirror automatically fails over to backups.
					offsetWriter := &fileOffsetWriter{
						f:      decTmp,
						offset: int64(entry.Index) * manifest.BlockSize,
					}
					nDec, decErr := DecryptStreamChunkedAEAD(blkSpool, offsetWriter, bKey, bNonce, entry.ChunkSize, entry.PlainSize, entry.PlainSHA)
					if decErr != nil {
						lastMirrorErr = fmt.Errorf("decryption failed: %w", decErr)
						continue
					}
					decBytes = nDec
					blockOK = true
					break
				}
				_ = blkSpool.Close()
				_ = os.Remove(blkSpoolPath)
				if !blockOK {
					if lastMirrorErr == nil {
						lastMirrorErr = errors.New("all mirrors failed")
					}
					setErr(fmt.Errorf("v3 block %d/%d failed across %d mirror(s): %w", entry.Index+1, manifest.BlockCount, len(entry.URLs), lastMirrorErr))
					return
				}

				done := doneBytes.Add(decBytes)
				if reportProgress != nil {
					reportProgress(done, ref.Size)
				}
			}
		}()
	}
	wg.Wait()

	if firstErr != nil {
		return "", nil, firstErr
	}
	if ctx.Err() != nil {
		return "", nil, ctx.Err()
	}

	// Step 3: Streaming SHA-256 verification over the fully reassembled file (O(32 KiB) RAM).
	if _, err := decTmp.Seek(0, io.SeekStart); err != nil {
		return "", nil, fmt.Errorf("failed to rewind v3 output for verification: %w", err)
	}
	fullHash := sha256.New()
	verifiedLen, err := io.Copy(fullHash, decTmp)
	if err != nil {
		return "", nil, fmt.Errorf("failed to hash v3 output: %w", err)
	}
	if verifiedLen != ref.Size {
		return "", nil, fmt.Errorf("v3 reassembled file size mismatch: got %d, want %d", verifiedLen, ref.Size)
	}
	actualSHA := hex.EncodeToString(fullHash.Sum(nil))
	if !strings.EqualFold(actualSHA, ref.OriginalX) {
		return "", nil, fmt.Errorf("v3 reassembled SHA-256 mismatch: expected %s, got %s", ref.OriginalX, actualSHA)
	}
	if err := decTmp.Close(); err != nil {
		return "", nil, fmt.Errorf("failed to close v3 output file: %w", err)
	}

	success = true
	return decTmpPath, ref, nil
}

type fileOffsetWriter struct {
	f      *os.File
	offset int64
}

func (w *fileOffsetWriter) Write(p []byte) (int, error) {
	n, err := w.f.WriteAt(p, w.offset)
	w.offset += int64(n)
	return n, err
}
