package updater

import (
	"bufio"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"crypto/sha3"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// DefaultBlossomMirrors are public Blossom servers queried for update blobs
var DefaultBlossomMirrors = []string{
	"https://nostr.download",
	"https://cdn.nostrcheck.me",
	"https://blossom.primal.net",
	"https://blossom.band",
	"https://nostrcheck.me",
}

const (
	// DefaultChunkSize is 32 KB per chunk, which encodes to ~43 KB in JSON/base64,
	// well within typical Nostr relay max event size limits (64KB - 128KB).
	DefaultChunkSize = 32 * 1024
)

// ChunkPayload is stored in the content of a Kind 30100 Nostr event.
type ChunkPayload struct {
	ArtifactSHA256 string `json:"sha256"`
	ChunkIndex     int    `json:"chunk_index"`
	TotalChunks    int    `json:"total_chunks"`
	ChunkSHA256    string `json:"chunk_sha256"`
	DataB64        string `json:"data_b64"`
}

// CreateChunksFromBytes slices a raw payload into base64-encoded chunk payloads with individual hashes.
func CreateChunksFromBytes(data []byte, chunkSize int, artifactSHA256 string) ([]*ChunkPayload, error) {
	if len(data) == 0 {
		return nil, errors.New("empty data payload")
	}
	if chunkSize <= 0 {
		chunkSize = DefaultChunkSize
	}

	totalChunks := (len(data) + chunkSize - 1) / chunkSize
	chunks := make([]*ChunkPayload, 0, totalChunks)

	for i := 0; i < totalChunks; i++ {
		start := i * chunkSize
		end := start + chunkSize
		if end > len(data) {
			end = len(data)
		}

		chunkData := data[start:end]
		h := sha256.Sum256(chunkData)
		chunkSHA256 := hex.EncodeToString(h[:])

		chunks = append(chunks, &ChunkPayload{
			ArtifactSHA256: artifactSHA256,
			ChunkIndex:     i,
			TotalChunks:    totalChunks,
			ChunkSHA256:    chunkSHA256,
			DataB64:        base64.StdEncoding.EncodeToString(chunkData),
		})
	}

	return chunks, nil
}

// ChunkToNostrEvent converts a ChunkPayload to Nostr event parameters.
func ChunkToNostrEvent(chunk *ChunkPayload) (kind int, content string, tags [][]string, err error) {
	if chunk == nil {
		return 0, "", nil, errors.New("nil chunk")
	}
	contentBytes, err := json.Marshal(chunk)
	if err != nil {
		return 0, "", nil, err
	}

	dTag := fmt.Sprintf("%s:%d", chunk.ArtifactSHA256, chunk.ChunkIndex)
	tags = [][]string{
		{"d", dTag},
		{"x", chunk.ChunkSHA256},
		{"i", strconv.Itoa(chunk.ChunkIndex)},
		{"n", strconv.Itoa(chunk.TotalChunks)},
	}
	return ChunkNostrKind, string(contentBytes), tags, nil
}

// ParseChunkFromNostrEvent parses a ChunkPayload from event content.
func ParseChunkFromNostrEvent(content string) (*ChunkPayload, error) {
	var cp ChunkPayload
	if err := json.Unmarshal([]byte(content), &cp); err != nil {
		return nil, fmt.Errorf("failed to parse chunk JSON: %w", err)
	}
	if cp.ChunkSHA256 == "" || cp.DataB64 == "" {
		return nil, errors.New("missing chunk verification fields")
	}
	return &cp, nil
}

// ManifestToNostrEvent converts an UpdateManifest to Nostr event parameters.
func ManifestToNostrEvent(m *UpdateManifest) (kind int, content string, tags [][]string, err error) {
	if m == nil {
		return 0, "", nil, errors.New("nil manifest")
	}
	contentBytes, err := json.Marshal(m)
	if err != nil {
		return 0, "", nil, err
	}

	tags = [][]string{
		{"d", ManifestDTag},
		{"v", m.VersionName},
		{"code", strconv.Itoa(m.VersionCode)},
	}
	return ManifestNostrKind, string(contentBytes), tags, nil
}

// ParseManifestFromNostrEvent parses an UpdateManifest from Nostr event content.
func ParseManifestFromNostrEvent(content string) (*UpdateManifest, error) {
	var m UpdateManifest
	if err := json.Unmarshal([]byte(content), &m); err != nil {
		return nil, fmt.Errorf("failed to parse update manifest: %w", err)
	}
	if m.Schema != ManifestSchemaVersion {
		return nil, fmt.Errorf("invalid manifest schema: %s", m.Schema)
	}
	return &m, nil
}

// DownloadArtifactToFile streams the target artifact to destPath and verifies both SHA-256 and SHA3-512 digests.
// If direct mirror URLs are provided and reachable, it attempts fast HTTP streaming download first.
// Otherwise, it falls back to fetching chunks via chunkFetcher (e.g. from Nostr relays).
func DownloadArtifactToFile(
	ctx context.Context,
	artifact *ArtifactDescriptor,
	destPath string,
	chunkFetcher func(chunkIdx int) (*ChunkPayload, error),
	onProgress func(doneBytes, totalBytes int64),
) error {
	return DownloadArtifactToFileWithClient(ctx, artifact, destPath, nil, chunkFetcher, onProgress)
}

// DownloadArtifactToFileWithClient streams the target artifact using httpClient (e.g. TorManager's
// Tor-aware HTTP client) and enforces strict compressed and uncompressed byte bounds on both HTTP
// mirrors and Nostr chunk reassembly before installation.
func DownloadArtifactToFileWithClient(
	ctx context.Context,
	artifact *ArtifactDescriptor,
	destPath string,
	httpClient *http.Client,
	chunkFetcher func(chunkIdx int) (*ChunkPayload, error),
	onProgress func(doneBytes, totalBytes int64),
) error {
	if artifact == nil {
		return errors.New("nil artifact descriptor")
	}
	if artifact.Size <= 0 {
		return errors.New("invalid artifact size")
	}

	maxCompressedSize := artifact.Size
	if artifact.GzipCompressed {
		if artifact.CompressedSize > 0 {
			maxCompressedSize = artifact.CompressedSize
		} else {
			// Legacy signed gzip manifest omitting compressed_size: enforce safe derived ceiling.
			overhead := artifact.Size / 20
			if overhead < 64*1024 {
				overhead = 64 * 1024
			}
			maxCompressedSize = artifact.Size + overhead
		}
	}

	maxChunkBytes := artifact.NostrChunkSize
	if maxChunkBytes <= 0 {
		maxChunkBytes = DefaultChunkSize
	}
	// Allow generous 2x per-chunk ceiling while rejecting oversized poisoned chunks.
	if maxChunkBytes < 64*1024 {
		maxChunkBytes = 64 * 1024
	} else {
		maxChunkBytes *= 2
	}

	destDir := filepath.Dir(destPath)
	if destDir == "" {
		destDir = "."
	}
	file, err := os.CreateTemp(destDir, ".voq-upd-*")
	if err != nil {
		return fmt.Errorf("failed to create temp file in %s: %w", destDir, err)
	}
	tmpPath := file.Name()
	_ = os.Chmod(tmpPath, 0600)
	renamed := false
	defer func() {
		file.Close()
		if !renamed {
			_ = os.Remove(tmpPath)
		}
	}()

	h256 := sha256.New()
	h512 := sha3.New512()
	writer := io.MultiWriter(file, h256, h512)

	var downloadErr error
	var totalWritten int64

	// 1. Attempt direct mirror URLs if explicitly listed in manifest or public Blossom servers
	urlSuccess := false
	var candidateURLs []string
	seenURL := make(map[string]bool)
	for _, u := range artifact.URLs {
		if u != "" && !seenURL[u] {
			seenURL[u] = true
			candidateURLs = append(candidateURLs, u)
		}
	}
	if artifact.SHA256 != "" {
		for _, blossomBase := range DefaultBlossomMirrors {
			u := fmt.Sprintf("%s/%s", strings.TrimRight(blossomBase, "/"), artifact.SHA256)
			if !seenURL[u] {
				seenURL[u] = true
				candidateURLs = append(candidateURLs, u)
			}
		}
	}

	effectiveHTTPClient := httpClient
	if effectiveHTTPClient == nil {
		effectiveHTTPClient = &http.Client{
			Transport: &http.Transport{
				TLSHandshakeTimeout:   15 * time.Second,
				ResponseHeaderTimeout: 20 * time.Second,
			},
		}
	}

	tryHTTP := func() bool {
		for _, rawURL := range candidateURLs {
			if ctx.Err() != nil {
				return false
			}
			if rawURL == "" {
				continue
			}

			if onProgress != nil {
				onProgress(0, artifact.Size)
			}

			// Bound each mirror attempt so unreachable/Tor-blocked mirrors do not exhaust
			// the entire parent context before Nostr chunk fallback can run.
			mirrorCtx, mirrorCancel := context.WithTimeout(ctx, 45*time.Second)
			req, err := http.NewRequestWithContext(mirrorCtx, http.MethodGet, rawURL, nil)
			if err != nil {
				mirrorCancel()
				continue
			}
			req.Header.Set("User-Agent", "NostrGoldED-Updater/1.0")

			resp, err := effectiveHTTPClient.Do(req)
			if err != nil || resp.StatusCode != http.StatusOK {
				if resp != nil {
					resp.Body.Close()
				}
				mirrorCancel()
				continue
			}

			// Reject declared oversized Content-Length before reading response body.
			if resp.ContentLength > maxCompressedSize {
				resp.Body.Close()
				mirrorCancel()
				continue
			}

			_, _ = file.Seek(0, io.SeekStart)
			_ = file.Truncate(0)
			h256.Reset()
			h512.Reset()

			// Cap compressed input stream before buffering or decompression.
			compressedCounter := &countingLimitedReader{
				r:   resp.Body,
				max: maxCompressedSize,
			}
			bufferedBody := bufio.NewReader(compressedCounter)
			var bodyReader io.Reader = bufferedBody
			if artifact.GzipCompressed {
				magic, peekErr := bufferedBody.Peek(2)
				if peekErr == nil && len(magic) == 2 && magic[0] == 0x1f && magic[1] == 0x8b {
					gzReader, err := gzip.NewReader(bufferedBody)
					if err != nil {
						resp.Body.Close()
						mirrorCancel()
						continue
					}
					bodyReader = gzReader
				}
			}

			progressReader := &progressTrackingReader{
				reader:     io.LimitReader(bodyReader, artifact.Size+1), // detect decompression overflow
				totalBytes: artifact.Size,
				onProgress: onProgress,
			}

			written, copyErr := io.Copy(writer, progressReader)
			if gz, ok := bodyReader.(*gzip.Reader); ok {
				_ = gz.Close()
			}
			resp.Body.Close()
			mirrorCancel()

			if copyErr == nil && !compressedCounter.exceeded && written == artifact.Size {
				candSHA256 := hex.EncodeToString(h256.Sum(nil))
				if candSHA256 == artifact.SHA256 {
					if artifact.SHA3_512 == "" || hex.EncodeToString(h512.Sum(nil)) == artifact.SHA3_512 {
						totalWritten = written
						return true
					}
				}
			}
		}
		return false
	}

	tryNostr := func() error {
		if chunkFetcher == nil {
			return errors.New("all download mirrors and relays unavailable")
		}

		_, _ = file.Seek(0, io.SeekStart)
		_ = file.Truncate(0)
		h256.Reset()
		h512.Reset()
		totalWritten = 0
		downloadErr = nil

		chunkCount := artifact.NostrChunkCount
		if chunkCount <= 0 {
			chunkSize := artifact.NostrChunkSize
			if chunkSize <= 0 {
				chunkSize = DefaultChunkSize
			}
			chunkCount = int((artifact.Size + int64(chunkSize) - 1) / int64(chunkSize))
		}

		var gzSpoolFile *os.File
		var chunkWriter io.Writer = writer
		if artifact.GzipCompressed {
			var spErr error
			gzSpoolFile, spErr = os.CreateTemp(destDir, ".voq-upd-gz-*")
			if spErr != nil {
				return fmt.Errorf("failed to create gzip spool file: %w", spErr)
			}
			_ = os.Chmod(gzSpoolFile.Name(), 0600)
			defer func() {
				name := gzSpoolFile.Name()
				_ = gzSpoolFile.Close()
				_ = os.Remove(name)
			}()
			chunkWriter = gzSpoolFile
		}

		var compressedWritten int64
		for idx := 0; idx < chunkCount; idx++ {
			if ctx.Err() != nil {
				return ctx.Err()
			}

			cp, err := chunkFetcher(idx)
			if err != nil {
				downloadErr = fmt.Errorf("failed to fetch chunk %d/%d: %w", idx, chunkCount, err)
				break
			}
			if cp == nil {
				downloadErr = fmt.Errorf("received nil chunk for index %d", idx)
				break
			}
			if cp.ArtifactSHA256 != "" && cp.ArtifactSHA256 != artifact.SHA256 {
				downloadErr = fmt.Errorf("chunk %d artifact sha256 mismatch: expected %s, got %s", idx, artifact.SHA256, cp.ArtifactSHA256)
				break
			}
			if cp.ChunkIndex != idx {
				downloadErr = fmt.Errorf("chunk index mismatch: expected %d, got %d", idx, cp.ChunkIndex)
				break
			}
			// Guard against oversized base64 payloads before decoding into memory.
			if base64.StdEncoding.DecodedLen(len(cp.DataB64)) > maxChunkBytes {
				downloadErr = fmt.Errorf("chunk %d exceeds maximum allowed chunk size (%d bytes)", idx, maxChunkBytes)
				break
			}

			data, err := base64.StdEncoding.DecodeString(cp.DataB64)
			if err != nil {
				downloadErr = fmt.Errorf("corrupted base64 in chunk %d: %w", idx, err)
				break
			}
			if len(data) > maxChunkBytes {
				downloadErr = fmt.Errorf("decoded chunk %d exceeds maximum allowed size (%d bytes)", idx, maxChunkBytes)
				break
			}

			ch := sha256.Sum256(data)
			calculatedChunkSHA := hex.EncodeToString(ch[:])
			if calculatedChunkSHA != cp.ChunkSHA256 {
				downloadErr = fmt.Errorf("chunk %d hash mismatch: expected %s, got %s", idx, cp.ChunkSHA256, calculatedChunkSHA)
				break
			}

			if compressedWritten+int64(len(data)) > maxCompressedSize {
				downloadErr = fmt.Errorf("compressed payload exceeds declared size limit (%d bytes)", maxCompressedSize)
				break
			}

			n, err := chunkWriter.Write(data)
			if err != nil {
				downloadErr = fmt.Errorf("failed to write chunk %d: %w", idx, err)
				break
			}
			compressedWritten += int64(n)
			if !artifact.GzipCompressed {
				totalWritten = compressedWritten
			}

			if onProgress != nil {
				progressTotal := artifact.Size
				if artifact.GzipCompressed && artifact.CompressedSize > 0 {
					progressTotal = artifact.CompressedSize
				}
				onProgress(compressedWritten, progressTotal)
			}
		}

		if downloadErr != nil {
			return fmt.Errorf("all download mirrors and Nostr relays unavailable: %w", downloadErr)
		}

		if artifact.GzipCompressed {
			if _, err := gzSpoolFile.Seek(0, io.SeekStart); err != nil {
				return fmt.Errorf("failed to seek gzip spool file: %w", err)
			}
			gzReader, err := gzip.NewReader(gzSpoolFile)
			if err != nil {
				return fmt.Errorf("failed to initialize gzip reader: %w", err)
			}
			written, err := io.Copy(writer, io.LimitReader(gzReader, artifact.Size+1))
			_ = gzReader.Close()
			if err != nil {
				return fmt.Errorf("failed to decompress chunks: %w", err)
			}
			if written > artifact.Size {
				return fmt.Errorf("decompressed artifact exceeds declared size (%d bytes)", artifact.Size)
			}
			totalWritten = written
		}
		return nil
	}

	// When the manifest omits HTTP URLs and declares Nostr chunks, go straight
	// to Nostr chunk fetching instead of timing out across 5 unpopulated Blossom mirrors.
	if len(artifact.URLs) == 0 && artifact.NostrChunkCount > 0 && chunkFetcher != nil {
		if nostrErr := tryNostr(); nostrErr != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if !tryHTTP() {
				return nostrErr
			}
		}
	} else {
		urlSuccess = tryHTTP()
		if !urlSuccess {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if nostrErr := tryNostr(); nostrErr != nil {
				return nostrErr
			}
		}
	}

	if totalWritten != artifact.Size {
		return fmt.Errorf("artifact size mismatch: expected %d bytes, got %d bytes", artifact.Size, totalWritten)
	}

	// 3. Cryptographic digest verification
	actualSHA256 := hex.EncodeToString(h256.Sum(nil))
	if actualSHA256 != artifact.SHA256 {
		return fmt.Errorf("artifact SHA-256 mismatch: expected %s, got %s", artifact.SHA256, actualSHA256)
	}

	if artifact.SHA3_512 != "" {
		actualSHA3_512 := hex.EncodeToString(h512.Sum(nil))
		if actualSHA3_512 != artifact.SHA3_512 {
			return fmt.Errorf("artifact SHA3-512 mismatch: expected %s, got %s", artifact.SHA3_512, actualSHA3_512)
		}
	}

	// Flush and close file before renaming
	if err := file.Sync(); err != nil {
		return fmt.Errorf("failed to sync temp file: %w", err)
	}
	if err := file.Close(); err != nil {
		return fmt.Errorf("failed to close temp file: %w", err)
	}

	// Atomically move verified temp file to destPath
	if err := os.Rename(tmpPath, destPath); err != nil {
		return fmt.Errorf("failed to move verified file to %s: %w", destPath, err)
	}
	renamed = true

	return nil
}

type countingLimitedReader struct {
	r        io.Reader
	max      int64
	read     int64
	exceeded bool
}

func (c *countingLimitedReader) Read(p []byte) (int, error) {
	if c.exceeded {
		return 0, errors.New("compressed payload exceeds declared size limit")
	}
	rem := c.max - c.read + 1
	if int64(len(p)) > rem {
		p = p[:rem]
	}
	n, err := c.r.Read(p)
	c.read += int64(n)
	if c.read > c.max {
		c.exceeded = true
		return 0, errors.New("compressed payload exceeds declared size limit")
	}
	return n, err
}

type progressTrackingReader struct {
	reader     io.Reader
	totalBytes int64
	doneBytes  int64
	onProgress func(done, total int64)
}

func (p *progressTrackingReader) Read(b []byte) (int, error) {
	n, err := p.reader.Read(b)
	if n > 0 {
		p.doneBytes += int64(n)
		if p.onProgress != nil {
			p.onProgress(p.doneBytes, p.totalBytes)
		}
	}
	return n, err
}
