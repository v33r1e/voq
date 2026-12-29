package media

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"nostr_bbs/pkg/tor"
)

func osCreateTemp0600(dir, pattern string) (*os.File, error) {
	if dir == "" {
		dir = os.TempDir()
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	f, err := os.CreateTemp(dir, pattern)
	if err != nil {
		return nil, err
	}
	_ = os.Chmod(f.Name(), 0600)
	return f, nil
}

const (
	// MediaVersionV1 is the legacy monolithic AES-256-GCM media format.
	MediaVersionV1 = 1
	// MediaVersionV2 is the streaming Chunked AEAD AES-256-GCM media format.
	MediaVersionV2 = 2
	// MediaVersionV3 is the Multi-Block Chunked Blossom format (4 MiB independent blocks + encrypted manifest).
	MediaVersionV3 = 3

	// MinChunkSize is the minimum allowed Chunked AEAD v2 plaintext chunk size (8 KiB for Sub-16KB DPI-resilient relay chunking).
	MinChunkSize int64 = 8 * 1024
	// DefaultChunkSize is the default Chunked AEAD v2 plaintext chunk size (1 MiB).
	DefaultChunkSize int64 = 1024 * 1024
	// MaxChunkSize is the maximum allowed Chunked AEAD v2 plaintext chunk size (4 MiB).
	MaxChunkSize int64 = 4 * 1024 * 1024

	// MediaV2ThresholdBytes is the outbound size cutoff above which uploads use Chunked AEAD v2 (32 MiB).
	// Files <= 32 MiB default to monolithic v1 for backward and multi-device compatibility.
	MediaV2ThresholdBytes int64 = 32 * 1024 * 1024

	// DefaultAndroidV2ConfirmLimit is the streaming v2 confirmation threshold on Android (256 MiB).
	DefaultAndroidV2ConfirmLimit int64 = 256 * 1024 * 1024
	// DefaultDesktopV2ConfirmLimit is the streaming v2 confirmation threshold on Desktop (512 MiB).
	DefaultDesktopV2ConfirmLimit int64 = 512 * 1024 * 1024
	// HardAndroidV2DiskCeiling is the hard streaming v2 download ceiling on Android (1 GiB).
	HardAndroidV2DiskCeiling int64 = 1024 * 1024 * 1024
	// HardDesktopV2DiskCeiling is the hard streaming v2 download ceiling on Desktop (2 GiB).
	HardDesktopV2DiskCeiling int64 = 2 * 1024 * 1024 * 1024

	// MaxInMemoryCDRBytes is the upper bound for running in-memory CDR sanitizers on incoming files (64 MiB).
	MaxInMemoryCDRBytes int64 = 64 * 1024 * 1024

	gcmTagSize                = 16
	blossomMaxQuantumStep     = 4 * 1024 * 1024
	chunkNonFinalAADSize      = 9
	chunkFinalAADSize         = 17
)

// BlossomPreflightTimeout bounds HEAD existence and BUD-06 preflight probes so blocked/tarpit
// Blossom servers fail fast instead of stalling uploads.
var BlossomPreflightTimeout = 12 * time.Second

// isTerminalBlossomStatus reports whether an HTTP status from a Blossom server is a permanent
// rejection (size limit, auth/payment, unsupported media type) that MUST NOT trigger a second PUT.
func isTerminalBlossomStatus(code int) bool {
	switch code {
	case http.StatusRequestEntityTooLarge, // 413
		http.StatusUnauthorized,         // 401
		http.StatusPaymentRequired,      // 402
		http.StatusForbidden,            // 403
		http.StatusUnsupportedMediaType: // 415
		return true
	default:
		return false
	}
}

// DefaultPlatformV2ConfirmLimit returns 256 MiB on Android and 512 MiB on Desktop platforms.
func DefaultPlatformV2ConfirmLimit() int64 {
	if runtime.GOOS == "android" {
		return DefaultAndroidV2ConfirmLimit
	}
	return DefaultDesktopV2ConfirmLimit
}

// HardPlatformV2DiskCeiling returns 1 GiB on Android and 2 GiB on Desktop platforms.
func HardPlatformV2DiskCeiling() int64 {
	if runtime.GOOS == "android" {
		return HardAndroidV2DiskCeiling
	}
	return HardDesktopV2DiskCeiling
}

// ValidateChunkSize ensures cs is strictly within [8 KiB, 4 MiB] before any buffer allocation.
func ValidateChunkSize(cs int64) error {
	if cs < MinChunkSize || cs > MaxChunkSize {
		return fmt.Errorf("chunk size %d out of allowed range [%d, %d]", cs, MinChunkSize, MaxChunkSize)
	}
	return nil
}

// deriveChunkNonce derives the 12-byte per-chunk GCM nonce by XORing bytes [4:12]
// of baseNonce with big-endian uint64(chunkIndex).
func deriveChunkNonce(baseNonce []byte, chunkIndex uint64, dst []byte) {
	copy(dst[:12], baseNonce[:12])
	v := binary.BigEndian.Uint64(dst[4:12])
	binary.BigEndian.PutUint64(dst[4:12], v^chunkIndex)
}

// buildChunkAAD constructs the GCM additional authenticated data:
// - non-final: 9 bytes = uint64_be(chunkIndex) || 0x00
// - final:    17 bytes = uint64_be(chunkIndex) || 0x01 || uint64_be(origSize)
func buildChunkAAD(chunkIndex uint64, isFinal bool, origSize uint64, buf []byte) []byte {
	binary.BigEndian.PutUint64(buf[0:8], chunkIndex)
	if !isFinal {
		buf[8] = 0x00
		return buf[:chunkNonFinalAADSize]
	}
	buf[8] = 0x01
	binary.BigEndian.PutUint64(buf[9:17], origSize)
	return buf[:chunkFinalAADSize]
}

// ChunkedAEADEncryptResult holds metadata produced by streaming Chunked AEAD v2 encryption.
type ChunkedAEADEncryptResult struct {
	Key        []byte
	Nonce      []byte
	ChunkSize  int64
	OrigSize   int64
	BlobSize   int64
	OrigSHA256 string
	BlobSHA256 string
}

// EncryptStreamChunkedAEAD encrypts origSize bytes from src into dst using Chunked AEAD v2
// in O(chunkSize) working memory. If chunkSize == 0, DefaultChunkSize (1 MiB) is used.
// The final chunk is zero-padded so the total encrypted blob size aligns with CalculatePaddedBlobSize.
func EncryptStreamChunkedAEAD(src io.Reader, dst io.Writer, origSize int64, chunkSize int64) (*ChunkedAEADEncryptResult, error) {
	key := make([]byte, 32)
	if _, err := io.ReadFull(rand.Reader, key); err != nil {
		return nil, fmt.Errorf("failed to generate v2 key: %w", err)
	}
	baseNonce := make([]byte, 12)
	if _, err := io.ReadFull(rand.Reader, baseNonce); err != nil {
		return nil, fmt.Errorf("failed to generate v2 nonce: %w", err)
	}
	return encryptStreamChunkedAEADWithKeys(src, dst, origSize, chunkSize, key, baseNonce)
}

func encryptStreamChunkedAEADWithKeys(src io.Reader, dst io.Writer, origSize int64, chunkSize int64, key, baseNonce []byte) (*ChunkedAEADEncryptResult, error) {
	if src == nil || dst == nil {
		return nil, errors.New("src and dst must be non-nil")
	}
	if origSize <= 0 {
		return nil, errors.New("origSize must be positive")
	}
	if chunkSize == 0 {
		chunkSize = DefaultChunkSize
	}
	if err := ValidateChunkSize(chunkSize); err != nil {
		return nil, err
	}
	if len(key) != 32 {
		return nil, errors.New("key must be 32 bytes")
	}
	if len(baseNonce) != 12 {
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

	numChunks := (origSize + chunkSize - 1) / chunkSize
	unpaddedTotal := origSize + numChunks*gcmTagSize
	targetBlobSize := CalculatePaddedBlobSize(unpaddedTotal)
	padLen := targetBlobSize - unpaddedTotal

	origHasher := sha256.New()
	blobHasher := sha256.New()
	blobWriter := io.MultiWriter(dst, blobHasher)

	plainBuf := make([]byte, chunkSize)
	cipherBuf := make([]byte, 0, chunkSize+gcmTagSize)
	var chunkNonce [12]byte
	var aadBuf [chunkFinalAADSize]byte

	var totalPlain int64
	var totalBlob int64

	for chunkIdx := int64(0); chunkIdx < numChunks; chunkIdx++ {
		isFinal := chunkIdx == numChunks-1
		expectedPlainLen := chunkSize
		if isFinal {
			expectedPlainLen = origSize - totalPlain
		}

		n, rErr := io.ReadFull(src, plainBuf[:expectedPlainLen])
		if rErr != nil {
			return nil, fmt.Errorf("failed to read plaintext chunk %d: %w", chunkIdx, rErr)
		}
		if int64(n) != expectedPlainLen {
			return nil, fmt.Errorf("short read on chunk %d: got %d, want %d", chunkIdx, n, expectedPlainLen)
		}

		_, _ = origHasher.Write(plainBuf[:expectedPlainLen])
		totalPlain += expectedPlainLen

		deriveChunkNonce(baseNonce, uint64(chunkIdx), chunkNonce[:])
		aad := buildChunkAAD(uint64(chunkIdx), isFinal, uint64(origSize), aadBuf[:])

		var chunkPlain []byte
		if isFinal && padLen > 0 {
			paddedFinal := make([]byte, expectedPlainLen+padLen)
			copy(paddedFinal, plainBuf[:expectedPlainLen])
			chunkPlain = paddedFinal
		} else {
			chunkPlain = plainBuf[:expectedPlainLen]
		}

		ct := aesgcm.Seal(cipherBuf[:0], chunkNonce[:], chunkPlain, aad)
		if _, wErr := blobWriter.Write(ct); wErr != nil {
			return nil, fmt.Errorf("failed to write encrypted chunk %d: %w", chunkIdx, wErr)
		}
		totalBlob += int64(len(ct))
	}

	// Ensure src does not have unexpected extra bytes beyond origSize
	var extra [1]byte
	if n, err := src.Read(extra[:]); n > 0 || (err != nil && err != io.EOF) {
		if n > 0 {
			return nil, errors.New("source reader exceeded declared origSize")
		}
		return nil, fmt.Errorf("source reader trailing check failed: %w", err)
	}

	return &ChunkedAEADEncryptResult{
		Key:        key,
		Nonce:      baseNonce,
		ChunkSize:  chunkSize,
		OrigSize:   origSize,
		BlobSize:   totalBlob,
		OrigSHA256: hex.EncodeToString(origHasher.Sum(nil)),
		BlobSHA256: hex.EncodeToString(blobHasher.Sum(nil)),
	}, nil
}

// DecryptStreamChunkedAEAD decrypts a Chunked AEAD v2 stream from src into dst in O(chunkSize) working RAM.
// It enforces chunkSize in [8 KiB, 4 MiB], authenticates each chunk index + finality + origSize in GCM AAD,
// truncates Blossom final-chunk padding to origSize, verifies strict EOF with zero trailing bytes,
// and verifies streaming SHA-256 against expectedOrigSHA (required non-empty 64-hex).
func DecryptStreamChunkedAEAD(src io.Reader, dst io.Writer, key, baseNonce []byte, chunkSize, origSize int64, expectedOrigSHA string) (int64, error) {
	if src == nil || dst == nil {
		return 0, errors.New("src and dst must be non-nil")
	}
	if len(key) != 32 {
		return 0, errors.New("invalid v2 key length (must be 32 bytes)")
	}
	if len(baseNonce) != 12 {
		return 0, errors.New("invalid v2 nonce length (must be 12 bytes)")
	}
	if err := ValidateChunkSize(chunkSize); err != nil {
		return 0, err
	}
	if origSize <= 0 {
		return 0, errors.New("origSize must be positive")
	}
	expectedOrigSHA = strings.ToLower(strings.TrimSpace(expectedOrigSHA))
	if len(expectedOrigSHA) != 64 {
		return 0, errors.New("v2 media requires valid 64-hex SHA-256 (x=)")
	}
	if _, err := hex.DecodeString(expectedOrigSHA); err != nil {
		return 0, errors.New("v2 media has invalid hex SHA-256 (x=)")
	}

	block, err := aes.NewCipher(key)
	if err != nil {
		return 0, err
	}
	aesgcm, err := cipher.NewGCM(block)
	if err != nil {
		return 0, err
	}

	numChunks := (origSize + chunkSize - 1) / chunkSize
	origHasher := sha256.New()
	outWriter := io.MultiWriter(dst, origHasher)

	nonFinalCipherLen := chunkSize + gcmTagSize
	buf := make([]byte, nonFinalCipherLen)
	var chunkNonce [12]byte
	var aadBuf [chunkFinalAADSize]byte
	var totalPlain int64

	// 1. Decrypt all non-final chunks (0 .. numChunks-2)
	for chunkIdx := int64(0); chunkIdx < numChunks-1; chunkIdx++ {
		if _, err := io.ReadFull(src, buf); err != nil {
			return totalPlain, fmt.Errorf("truncated stream at chunk %d: %w", chunkIdx, err)
		}
		deriveChunkNonce(baseNonce, uint64(chunkIdx), chunkNonce[:])
		aad := buildChunkAAD(uint64(chunkIdx), false, uint64(origSize), aadBuf[:])

		plain, err := aesgcm.Open(buf[:0], chunkNonce[:], buf, aad)
		if err != nil {
			return totalPlain, fmt.Errorf("chunk %d authentication failed: %w", chunkIdx, err)
		}
		if int64(len(plain)) != chunkSize {
			return totalPlain, fmt.Errorf("chunk %d unexpected plaintext length %d", chunkIdx, len(plain))
		}
		if _, err := outWriter.Write(plain); err != nil {
			return totalPlain, fmt.Errorf("failed to write decrypted chunk %d: %w", chunkIdx, err)
		}
		totalPlain += int64(len(plain))
	}

	// 2. Decrypt final chunk (chunkIdx == numChunks-1) with Blossom padding + strict EOF check
	finalIdx := numChunks - 1
	expectedRem := origSize - totalPlain
	maxFinalCipherLen := chunkSize + blossomMaxQuantumStep + gcmTagSize

	finalCipher, err := io.ReadAll(io.LimitReader(src, maxFinalCipherLen+1))
	if err != nil {
		return totalPlain, fmt.Errorf("failed to read final chunk: %w", err)
	}
	if int64(len(finalCipher)) > maxFinalCipherLen {
		return totalPlain, errors.New("final chunk exceeded maximum padded size or trailing garbage detected")
	}
	if len(finalCipher) < gcmTagSize {
		return totalPlain, errors.New("truncated stream: missing final chunk")
	}

	deriveChunkNonce(baseNonce, uint64(finalIdx), chunkNonce[:])
	aad := buildChunkAAD(uint64(finalIdx), true, uint64(origSize), aadBuf[:])

	finalPlain, err := aesgcm.Open(finalCipher[:0], chunkNonce[:], finalCipher, aad)
	if err != nil {
		return totalPlain, fmt.Errorf("final chunk authentication failed (size mismatch, corruption, or trailing bytes): %w", err)
	}
	if int64(len(finalPlain)) < expectedRem {
		return totalPlain, fmt.Errorf("final chunk shorter than declared origSize (%d < %d)", len(finalPlain), expectedRem)
	}

	if _, err := outWriter.Write(finalPlain[:expectedRem]); err != nil {
		return totalPlain, fmt.Errorf("failed to write final decrypted chunk: %w", err)
	}
	totalPlain += expectedRem

	if totalPlain != origSize {
		return totalPlain, fmt.Errorf("decrypted size mismatch: got %d, want %d", totalPlain, origSize)
	}

	// Strict EOF check (zero trailing bytes)
	var trailing [1]byte
	if n, err := src.Read(trailing[:]); n > 0 || (err != nil && err != io.EOF) {
		return totalPlain, errors.New("unexpected trailing bytes after final chunk")
	}

	actualSHA := hex.EncodeToString(origHasher.Sum(nil))
	if actualSHA != expectedOrigSHA {
		return totalPlain, fmt.Errorf("sha256 hash mismatch after v2 decryption: got %s, want %s", actualSHA, expectedOrigSHA)
	}

	return totalPlain, nil
}

// UploadEncryptedMediaFile encrypts and uploads a file on disk to Blossom servers.
// Files <= 32 MiB use monolithic v1 by default for backward and multi-device compatibility;
// files > 32 MiB use streaming Chunked AEAD v2 in O(chunk_size) RAM without full-file buffering.
func UploadEncryptedMediaFile(ctx context.Context, torMgr *tor.TorManager, serverBaseURL, filePath, fileName string, privKeyBytes []byte, pubKeyHex string, onProgress func(uploaded, total int64)) (*MediaRef, error) {
	fi, err := os.Stat(filePath)
	if err != nil {
		return nil, fmt.Errorf("failed to stat file: %w", err)
	}
	if fi.Size() <= 0 {
		return nil, errors.New("empty file")
	}
	if fileName == "" {
		fileName = filepath.Base(filePath)
	}
	if fi.Size() <= MediaV2ThresholdBytes {
		data, rErr := os.ReadFile(filePath)
		if rErr != nil {
			return nil, fmt.Errorf("failed to read file: %w", rErr)
		}
		return UploadEncryptedMediaWithProgress(ctx, torMgr, serverBaseURL, data, fileName, privKeyBytes, pubKeyHex, onProgress)
	}
	return UploadEncryptedMediaFileV2(ctx, torMgr, serverBaseURL, filePath, fileName, DefaultChunkSize, privKeyBytes, pubKeyHex, onProgress)
}

// UploadEncryptedMediaFileV2 encrypts filePath chunk-by-chunk into a private 0600 temp file
// and streams HTTP PUT to Blossom servers (rewinding Seek(0) across mirror retries) in O(chunkSize) RAM.
func UploadEncryptedMediaFileV2(ctx context.Context, torMgr *tor.TorManager, serverBaseURL, filePath, fileName string, chunkSize int64, privKeyBytes []byte, pubKeyHex string, onProgress func(uploaded, total int64)) (*MediaRef, error) {
	srcFile, err := os.Open(filePath)
	if err != nil {
		return nil, fmt.Errorf("failed to open file: %w", err)
	}
	defer srcFile.Close()

	fi, err := srcFile.Stat()
	if err != nil {
		return nil, fmt.Errorf("failed to stat file: %w", err)
	}
	origSize := fi.Size()
	if origSize <= 0 {
		return nil, errors.New("empty file")
	}
	if fileName == "" {
		fileName = filepath.Base(filePath)
	}

	// Read only leading 512 bytes for MIME detection, then rewind.
	hdr := make([]byte, 512)
	hn, _ := srcFile.Read(hdr)
	mimeType := DetectMimeType(fileName, hdr[:hn])
	if _, err := srcFile.Seek(0, io.SeekStart); err != nil {
		return nil, fmt.Errorf("failed to rewind source file: %w", err)
	}

	uploadPriv := privKeyBytes
	uploadPub := pubKeyHex
	if UseEphemeralBlossomAuth || len(uploadPriv) != 32 || uploadPub == "" {
		if ephPriv, ephPub, eErr := GenerateEphemeralBlossomKey(); eErr == nil {
			uploadPriv = ephPriv
			uploadPub = ephPub
		}
	}

	// Stream chunk encryption into a private 0600 temporary file.
	encTmp, err := osCreateTemp0600("", ".voq-media-up-*")
	if err != nil {
		return nil, fmt.Errorf("failed to create encrypted upload temp file: %w", err)
	}
	encTmpPath := encTmp.Name()
	defer func() {
		_ = encTmp.Close()
		_ = os.Remove(encTmpPath)
	}()

	encRes, err := EncryptStreamChunkedAEAD(srcFile, encTmp, origSize, chunkSize)
	if err != nil {
		return nil, fmt.Errorf("v2 streaming encryption error: %w", err)
	}

	blobHashHex := encRes.BlobSHA256
	keyHex := hex.EncodeToString(encRes.Key)
	nonceHex := hex.EncodeToString(encRes.Nonce)

	servers := buildBlossomServerCandidates(serverBaseURL, mimeType)

	blobDownloadURL, _, err := uploadBlobToBlossomServers(
		ctx,
		torMgr,
		servers,
		mimeType,
		blobHashHex,
		encRes.BlobSize,
		func() (io.Reader, error) {
			if _, sErr := encTmp.Seek(0, io.SeekStart); sErr != nil {
				return nil, fmt.Errorf("failed to rewind encrypted temp file: %w", sErr)
			}
			return encTmp, nil
		},
		uploadPriv,
		uploadPub,
		onProgress,
	)
	if err != nil {
		return nil, fmt.Errorf("all Blossom v2 upload attempts failed. Last error: %w", err)
	}

	fullURL := ConstructMediaURLV2(blobDownloadURL, keyHex, nonceHex, encRes.ChunkSize, encRes.OrigSHA256, mimeType, fileName, origSize)
	return &MediaRef{
		URL:         fullURL,
		DownloadURL: blobDownloadURL,
		Version:     MediaVersionV2,
		ChunkSize:   encRes.ChunkSize,
		KeyHex:      keyHex,
		NonceHex:    nonceHex,
		OriginalX:   encRes.OrigSHA256,
		MimeType:    mimeType,
		FileName:    fileName,
		Size:        origSize,
	}, nil
}

type boundedProgressReader struct {
	reader       io.Reader
	total        int64
	read         int64
	limit        int64
	hardCeiling  int64
	defaultLimit int64
	confirmLarge bool
	onProgress   func(downloaded, total int64)
}

func (b *boundedProgressReader) Read(p []byte) (int, error) {
	n, err := b.reader.Read(p)
	if n > 0 {
		b.read += int64(n)
		if b.read > b.limit {
			if !b.confirmLarge && b.read <= b.hardCeiling {
				return 0, &MediaSizeConfirmationError{DeclaredSize: b.read, DefaultLimit: b.defaultLimit}
			}
			return 0, fmt.Errorf("%w: stream exceeded %d bytes", ErrMediaExceedsAbsoluteLimit, b.limit)
		}
		if b.onProgress != nil {
			b.onProgress(b.read, b.total)
		}
	}
	return n, err
}

// DownloadAndDecryptMediaV2ToFile streams a Chunked AEAD v2 Blossom attachment directly from HTTP
// through DecryptStreamChunkedAEAD into a unique private (0600) temporary file in O(chunk_size) RAM.
// It enforces streaming v2 confirmation thresholds (256 MiB Android / 512 MiB Desktop) and hard disk
// ceilings (1 GiB Android / 2 GiB Desktop) before network I/O and during streaming, and deletes the
// temporary file on any error so no partial output is exposed.
func DownloadAndDecryptMediaV2ToFile(ctx context.Context, torMgr *tor.TorManager, mediaURL string, opts DownloadOptions, onProgress func(downloaded, total int64)) (string, *MediaRef, error) {
	ref, err := ParseMediaURLWithFragment(mediaURL)
	if err != nil {
		return "", nil, err
	}
	if ref.Version != MediaVersionV2 {
		return "", nil, errors.New("media URL is not Chunked AEAD v2")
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

	// Pre-download size check from URL fragment before allocating or issuing HTTP requests.
	if ref.Size > hardCeiling {
		return "", nil, fmt.Errorf("%w: declared size %d exceeds %d bytes", ErrMediaExceedsAbsoluteLimit, ref.Size, hardCeiling)
	}
	if !opts.ConfirmLarge && ref.Size > defaultLimit {
		return "", nil, &MediaSizeConfirmationError{DeclaredSize: ref.Size, DefaultLimit: defaultLimit}
	}

	key, err := hex.DecodeString(ref.KeyHex)
	if err != nil || len(key) != 32 {
		return "", nil, errors.New("invalid v2 key in url fragment")
	}
	nonce, err := hex.DecodeString(ref.NonceHex)
	if err != nil || len(nonce) != 12 {
		return "", nil, errors.New("invalid v2 nonce in url fragment")
	}

	effectivePlaintextLimit := defaultLimit
	if opts.ConfirmLarge {
		effectivePlaintextLimit = hardCeiling
	}
	maxChunks := (effectivePlaintextLimit + ref.ChunkSize - 1) / ref.ChunkSize
	effectiveSpoolLimit := effectivePlaintextLimit + maxChunks*gcmTagSize + blossomMaxQuantumStep
	hardMaxChunks := (hardCeiling + ref.ChunkSize - 1) / ref.ChunkSize
	hardSpoolCeiling := hardCeiling + hardMaxChunks*gcmTagSize + blossomMaxQuantumStep

	var httpClient *http.Client
	if torMgr != nil {
		httpClient = torMgr.GetUntrustedHTTPClient(0)
	} else {
		httpClient = (&tor.TorManager{}).GetUntrustedHTTPClient(0)
	}

	decTmp, err := osCreateTemp0600(opts.TempDir, ".voq-media-dec-*")
	if err != nil {
		return "", nil, fmt.Errorf("failed to create decrypted media temp file: %w", err)
	}
	decTmpPath := decTmp.Name()
	success := false
	defer func() {
		_ = decTmp.Close()
		if !success {
			_ = os.Remove(decTmpPath)
		}
	}()

	stallTimeout := EffectiveStallTimeout(torMgr)
	serverBase := extractBlossomServerBase(ref.DownloadURL)

	attemptPrimaryStream := func() (bool, error) {
		getCtx, getCancel := context.WithCancel(ctx)
		defer getCancel()
		wd := NewStallWatchdog(stallTimeout, getCancel, nil)
		defer wd.Stop()

		req, rErr := http.NewRequestWithContext(getCtx, http.MethodGet, ref.DownloadURL, nil)
		if rErr != nil {
			return false, rErr
		}
		req.Header.Set("User-Agent", "NostrBBS/2.0 (Anonymous; Tor)")

		resp, doErr := httpClient.Do(req)
		if doErr != nil {
			if wd.Tripped() {
				return true, fmt.Errorf("download failed: %w: %v", ErrTransferStalled, doErr)
			}
			return false, fmt.Errorf("download failed: %w", doErr)
		}
		defer resp.Body.Close()

		if resp.StatusCode != http.StatusOK {
			return false, fmt.Errorf("blob download returned status %d", resp.StatusCode)
		}

		if resp.ContentLength > hardSpoolCeiling {
			return false, fmt.Errorf("%w: response length %d exceeds %d bytes", ErrMediaExceedsAbsoluteLimit, resp.ContentLength, hardCeiling)
		}
		if !opts.ConfirmLarge && resp.ContentLength > effectiveSpoolLimit {
			return false, &MediaSizeConfirmationError{DeclaredSize: resp.ContentLength, DefaultLimit: defaultLimit}
		}

		contentLen := resp.ContentLength
		if contentLen <= 0 {
			contentLen = ref.Size
		}

		wd.SetCloser(resp.Body)
		wd.Reset()

		bodyReader := &boundedProgressReader{
			reader:       wd.WrapReader(resp.Body),
			total:        contentLen,
			limit:        effectiveSpoolLimit,
			hardCeiling:  hardSpoolCeiling,
			defaultLimit: defaultLimit,
			confirmLarge: opts.ConfirmLarge,
			onProgress:   onProgress,
		}

		if _, decErr := DecryptStreamChunkedAEAD(bodyReader, decTmp, key, nonce, ref.ChunkSize, ref.Size, ref.OriginalX); decErr != nil {
			if resp.ContentLength > 0 && bodyReader.read < resp.ContentLength && ctx.Err() == nil {
				return true, fmt.Errorf("truncated response: %w (%d/%d bytes): %v", io.ErrUnexpectedEOF, bodyReader.read, resp.ContentLength, decErr)
			}
			return wd.Tripped(), decErr
		}
		return false, nil
	}

	stalled, dlErr := attemptPrimaryStream()
	if dlErr != nil {
		if ctx.Err() != nil {
			return "", nil, ctx.Err()
		}
		if shouldAttemptRangeFallback(dlErr, stalled) {
			if serverBase != "" && ctx.Err() == nil {
				RecordBlossomStall(serverBase, "download_stalled")
			}
			if canUseSub12KBRangeFallback(torMgr) && ctx.Err() == nil {
				rngSpool, sErr := osCreateTemp0600(opts.TempDir, ".voq-media-rng-*")
				if sErr != nil {
					return "", nil, fmt.Errorf("failed to create range spool file: %w", sErr)
				}
				rngSpoolPath := rngSpool.Name()
				defer func() {
					_ = rngSpool.Close()
					_ = os.Remove(rngSpoolPath)
				}()

				if _, rngErr := downloadBlobViaSub12KBRange(
					ctx,
					httpClient,
					ref.DownloadURL,
					rngSpool,
					effectiveSpoolLimit,
					hardSpoolCeiling,
					defaultLimit,
					opts.ConfirmLarge,
					onProgress,
				); rngErr != nil {
					return "", nil, rngErr
				}
				if _, seekErr := rngSpool.Seek(0, io.SeekStart); seekErr != nil {
					return "", nil, fmt.Errorf("failed to rewind range spool file: %w", seekErr)
				}
				if _, seekErr := decTmp.Seek(0, io.SeekStart); seekErr != nil {
					return "", nil, fmt.Errorf("failed to rewind decrypted output file: %w", seekErr)
				}
				if truncErr := decTmp.Truncate(0); truncErr != nil {
					return "", nil, fmt.Errorf("failed to reset decrypted output file: %w", truncErr)
				}
				if _, decErr := DecryptStreamChunkedAEAD(rngSpool, decTmp, key, nonce, ref.ChunkSize, ref.Size, ref.OriginalX); decErr != nil {
					return "", nil, decErr
				}
			} else {
				return "", nil, dlErr
			}
		} else {
			return "", nil, dlErr
		}
	}

	if err := decTmp.Close(); err != nil {
		return "", nil, fmt.Errorf("failed to close decrypted media temp file: %w", err)
	}
	success = true
	_ = time.Now() // keep time import used if needed
	return decTmpPath, ref, nil
}

