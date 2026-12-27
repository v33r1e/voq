package p2pfile

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const DefaultChunkSize = 16 * 1024 // 16 KB per Nostr event chunk (fits safely under 32 KB relay limits with base64 + wrapper)

// ChunkPayload is sent over Kind 20005 (ephemeral Nostr event)
type ChunkPayload struct {
	P2PFileChunk bool   `json:"p2p_file_chunk"`
	SessionID    string `json:"session_id"`
	ChunkIndex   int    `json:"chunk_index"`
	TotalChunks  int    `json:"total_chunks"`
	DataB64      string `json:"data_b64"`
	NonceHex     string `json:"nonce_hex"`
}

// RelaySenderSession streams a file as encrypted 32KB chunks via Nostr relays
type RelaySenderSession struct {
	Offer       *FileOffer
	FilePath    string
	KeyBytes    []byte
	TotalChunks int
	OnProgress  func(p FileTransferProgress)
	BroadcastFn func(payload string) error
	ctx         context.Context
	cancelFunc  context.CancelFunc
	mu          sync.Mutex
	Progress    FileTransferProgress
}

func NewRelaySenderSession(filePath string, offer *FileOffer, keyBytes []byte, broadcastFn func(string) error, onProg func(FileTransferProgress)) (*RelaySenderSession, error) {
	totalChunks := int((offer.FileSize + DefaultChunkSize - 1) / DefaultChunkSize)
	if totalChunks == 0 {
		totalChunks = 1
	}

	ctx, cancel := context.WithCancel(context.Background())

	sess := &RelaySenderSession{
		Offer:       offer,
		FilePath:    filePath,
		KeyBytes:    keyBytes,
		TotalChunks: totalChunks,
		BroadcastFn: broadcastFn,
		OnProgress:  onProg,
		ctx:         ctx,
		cancelFunc:  cancel,
		Progress: FileTransferProgress{
			SessionID: offer.SessionID,
			FileName:  offer.FileName,
			FileSize:  offer.FileSize,
			IsSender:  true,
		},
	}

	return sess, nil
}

func (s *RelaySenderSession) Start() {
	go s.sendLoop()
}

func (s *RelaySenderSession) Cancel() {
	if s.cancelFunc != nil {
		s.cancelFunc()
	}
}

func (s *RelaySenderSession) sendLoop() {
	file, err := os.Open(s.FilePath)
	if err != nil {
		s.reportError(err.Error())
		return
	}
	defer file.Close()

	block, err := aes.NewCipher(s.KeyBytes)
	if err != nil {
		s.reportError(err.Error())
		return
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		s.reportError(err.Error())
		return
	}

	chunkBuf := make([]byte, DefaultChunkSize)
	var totalSent int64
	startTime := time.Now()
	lastReport := time.Now()

	for chunkIdx := 0; chunkIdx < s.TotalChunks; chunkIdx++ {
		select {
		case <-s.ctx.Done():
			return
		default:
		}

		n, rErr := file.Read(chunkBuf)
		if n > 0 {
			nonce := make([]byte, gcm.NonceSize())
			_, _ = rand.Read(nonce)

			encrypted := gcm.Seal(nil, nonce, chunkBuf[:n], nil)
			dataB64 := base64.StdEncoding.EncodeToString(encrypted)
			nonceHex := hex.EncodeToString(nonce)

			chunkJSON := fmt.Sprintf(`{"p2p_file_chunk":true,"session_id":"%s","chunk_index":%d,"total_chunks":%d,"data_b64":"%s","nonce_hex":"%s"}`,
				s.Offer.SessionID, chunkIdx, s.TotalChunks, dataB64, nonceHex)

			if s.BroadcastFn != nil {
				var bErr error
				for attempt := 0; attempt < 5; attempt++ {
					select {
					case <-s.ctx.Done():
						return
					default:
					}
					bErr = s.BroadcastFn(chunkJSON)
					if bErr == nil {
						break
					}
					time.Sleep(time.Duration(250*(attempt+1)) * time.Millisecond)
				}
				if bErr != nil {
					s.reportError(fmt.Sprintf("Chunk send error: %v", bErr))
					return
				}
			}

			totalSent += int64(n)
			pct := int((totalSent * 100) / s.Offer.FileSize)
			if pct > 100 {
				pct = 100
			}

			if time.Since(lastReport) >= 150*time.Millisecond || totalSent >= s.Offer.FileSize {
				elapsed := time.Since(startTime).Seconds()
				var speed int64
				if elapsed > 0 {
					speed = int64(float64(totalSent) / elapsed)
				}
				s.mu.Lock()
				s.Progress.BytesDone = totalSent
				s.Progress.Percent = pct
				s.Progress.SpeedBytesSec = speed
				s.mu.Unlock()

				if s.OnProgress != nil {
					s.OnProgress(s.Progress)
				}
				lastReport = time.Now()
			}

			// Throttling: 75ms pause between chunks (~200 KB/s through relays without overload/rate-limit)
			time.Sleep(75 * time.Millisecond)
		}

		if rErr != nil {
			if rErr == io.EOF {
				break
			}
			s.reportError(rErr.Error())
			return
		}
	}

	s.mu.Lock()
	s.Progress.BytesDone = s.Offer.FileSize
	s.Progress.Percent = 100
	s.mu.Unlock()
	if s.OnProgress != nil {
		s.OnProgress(s.Progress)
	}
}

// ResendChunks retransmits specified chunk indices (or all chunks if slice is empty) to the receiver
func (s *RelaySenderSession) ResendChunks(chunkIndices []int) {
	s.mu.Lock()
	if s.cancelFunc != nil {
		s.cancelFunc()
	}
	s.ctx, s.cancelFunc = context.WithCancel(context.Background())
	s.Progress.IsError = false
	s.Progress.ErrorMsg = ""
	s.Progress.IsComplete = false
	s.mu.Unlock()

	go s.sendChunks(chunkIndices)
}

func (s *RelaySenderSession) sendChunks(chunkIndices []int) {
	file, err := os.Open(s.FilePath)
	if err != nil {
		s.reportError(err.Error())
		return
	}
	defer file.Close()

	block, err := aes.NewCipher(s.KeyBytes)
	if err != nil {
		s.reportError(err.Error())
		return
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		s.reportError(err.Error())
		return
	}

	indices := chunkIndices
	if len(indices) == 0 {
		indices = make([]int, s.TotalChunks)
		for i := 0; i < s.TotalChunks; i++ {
			indices[i] = i
		}
	}

	chunkBuf := make([]byte, DefaultChunkSize)
	startTime := time.Now()
	lastReport := time.Now()

	for _, chunkIdx := range indices {
		if chunkIdx < 0 || chunkIdx >= s.TotalChunks {
			continue
		}
		select {
		case <-s.ctx.Done():
			return
		default:
		}

		offset := int64(chunkIdx) * DefaultChunkSize
		n, _ := file.ReadAt(chunkBuf, offset)
		if n > 0 {
			nonce := make([]byte, gcm.NonceSize())
			_, _ = rand.Read(nonce)

			encrypted := gcm.Seal(nil, nonce, chunkBuf[:n], nil)
			dataB64 := base64.StdEncoding.EncodeToString(encrypted)
			nonceHex := hex.EncodeToString(nonce)

			chunkJSON := fmt.Sprintf(`{"p2p_file_chunk":true,"session_id":"%s","chunk_index":%d,"total_chunks":%d,"data_b64":"%s","nonce_hex":"%s"}`,
				s.Offer.SessionID, chunkIdx, s.TotalChunks, dataB64, nonceHex)

			if s.BroadcastFn != nil {
				var bErr error
				for attempt := 0; attempt < 5; attempt++ {
					select {
					case <-s.ctx.Done():
						return
					default:
					}
					bErr = s.BroadcastFn(chunkJSON)
					if bErr == nil {
						break
					}
					time.Sleep(time.Duration(250*(attempt+1)) * time.Millisecond)
				}
				if bErr != nil {
					s.reportError(fmt.Sprintf("Chunk send error: %v", bErr))
					return
				}
			}

			if time.Since(lastReport) >= 200*time.Millisecond {
				elapsed := time.Since(startTime).Seconds()
				var speed int64
				if elapsed > 0 {
					speed = int64(float64(n) / elapsed)
				}
				s.mu.Lock()
				s.Progress.SpeedBytesSec = speed
				s.mu.Unlock()

				if s.OnProgress != nil {
					s.OnProgress(s.Progress)
				}
				lastReport = time.Now()
			}

			time.Sleep(75 * time.Millisecond)
		}
	}

	s.mu.Lock()
	s.Progress.Percent = 100
	s.mu.Unlock()
	if s.OnProgress != nil {
		s.OnProgress(s.Progress)
	}
}

func (s *RelaySenderSession) reportError(msg string) {
	s.mu.Lock()
	s.Progress.IsError = true
	s.Progress.ErrorMsg = msg
	s.mu.Unlock()
	if s.OnProgress != nil {
		s.OnProgress(s.Progress)
	}
}

// RelayReceiverSession collects chunks from Nostr relays, decrypts, and writes to <nick>/downloads/<file>
type RelayReceiverSession struct {
	Offer        *FileOffer
	UserNick     string
	DestPath     string
	TempPath     string
	KeyBytes     []byte
	ReceivedMap  map[int]bool
	GCM          cipher.AEAD
	File         *os.File
	TotalChunks  int
	BytesDone    int64
	StartTime    time.Time
	LastReport   time.Time
	lastChunkTime time.Time
	OnProgress   func(p FileTransferProgress)
	Progress     FileTransferProgress
	mu           sync.Mutex
	isComplete   bool
	cancelFunc   context.CancelFunc
	ctx          context.Context
}

func NewRelayReceiverSession(offer *FileOffer, userNick string, onProg func(FileTransferProgress)) (*RelayReceiverSession, error) {
	keyBytes, err := hex.DecodeString(offer.KeyHex)
	if err != nil || len(keyBytes) != 32 {
		return nil, errors.New("invalid file encryption key")
	}

	block, err := aes.NewCipher(keyBytes)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}

	destDir := filepath.Join(userNick, "downloads")
	_ = os.MkdirAll(destDir, 0755)

	rawName := strings.ReplaceAll(offer.FileName, "\\", "/")
	safeName := filepath.Base(filepath.Clean(rawName))
	if safeName == "." || safeName == "/" || safeName == "" {
		safeName = fmt.Sprintf("download_%d", time.Now().Unix())
	}
	offer.FileName = safeName

	destPath := filepath.Join(destDir, safeName)
	if _, err := os.Stat(destPath); err == nil {
		ext := filepath.Ext(safeName)
		base := strings.TrimSuffix(safeName, ext)
		destPath = filepath.Join(destDir, fmt.Sprintf("%s_%d%s", base, time.Now().Unix()%10000, ext))
	}

	tempPath := destPath + ".part"
	tempF, err := os.OpenFile(tempPath, os.O_CREATE|os.O_RDWR, 0644)
	if err != nil {
		return nil, fmt.Errorf("failed to create file: %w", err)
	}

	totalChunks := int((offer.FileSize + DefaultChunkSize - 1) / DefaultChunkSize)
	if totalChunks == 0 {
		totalChunks = 1
	}

	ctx, cancel := context.WithCancel(context.Background())
	now := time.Now()

	sess := &RelayReceiverSession{
		Offer:        offer,
		UserNick:     userNick,
		DestPath:     destPath,
		TempPath:     tempPath,
		KeyBytes:     keyBytes,
		ReceivedMap:  make(map[int]bool),
		GCM:          gcm,
		File:         tempF,
		TotalChunks:  totalChunks,
		StartTime:    now,
		LastReport:   now,
		lastChunkTime: now,
		OnProgress:   onProg,
		ctx:          ctx,
		cancelFunc:   cancel,
		Progress: FileTransferProgress{
			SessionID: offer.SessionID,
			FileName:  offer.FileName,
			FileSize:  offer.FileSize,
			SavedPath: destPath,
			IsSender:  false,
		},
	}

	sess.startWatchdog()

	return sess, nil
}

func (s *RelayReceiverSession) GetMissingChunks() []int {
	s.mu.Lock()
	defer s.mu.Unlock()
	var missing []int
	for i := 0; i < s.TotalChunks; i++ {
		if !s.ReceivedMap[i] {
			missing = append(missing, i)
		}
	}
	return missing
}

func (s *RelayReceiverSession) IsClosed() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.isComplete || s.File == nil
}

func (s *RelayReceiverSession) RestartWatchdog() {
	s.mu.Lock()
	s.isComplete = false
	s.Progress.IsError = false
	s.Progress.ErrorMsg = ""
	s.lastChunkTime = time.Now()
	if s.cancelFunc != nil {
		s.cancelFunc()
	}
	s.ctx, s.cancelFunc = context.WithCancel(context.Background())
	s.mu.Unlock()

	s.startWatchdog()
}

func (s *RelayReceiverSession) startWatchdog() {
	go func() {
		ticker := time.NewTicker(4 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-s.ctx.Done():
				return
			case <-ticker.C:
				s.mu.Lock()
				if s.isComplete || s.Progress.IsError {
					s.mu.Unlock()
					return
				}
				// 60s inactivity timeout without receiving chunks
				if time.Since(s.lastChunkTime) > 60*time.Second {
					// Mark error, but do NOT delete s.TempPath so download can be resumed seamlessly
					s.Progress.IsError = true
					s.Progress.ErrorMsg = "Transfer paused: connection timeout (click Retry to resume)"
					p := s.Progress
					s.mu.Unlock()
					if s.OnProgress != nil {
						s.OnProgress(p)
					}
					return
				}
				s.mu.Unlock()
			}
		}
	}()
}

func (s *RelayReceiverSession) HandleChunk(chunkIdx, totalChunks int, dataB64, nonceHex string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.isComplete {
		return nil
	}

	if s.ReceivedMap[chunkIdx] {
		return nil // Already received
	}

	encrypted, err := base64.StdEncoding.DecodeString(dataB64)
	if err != nil {
		return err
	}

	nonce, err := hex.DecodeString(nonceHex)
	if err != nil {
		return err
	}

	plain, err := s.GCM.Open(nil, nonce, encrypted, nil)
	if err != nil {
		return fmt.Errorf("failed to decrypt chunk %d: %w", chunkIdx, err)
	}

	// Write chunk to offset
	offset := int64(chunkIdx) * DefaultChunkSize
	if _, err := s.File.WriteAt(plain, offset); err != nil {
		return err
	}

	s.ReceivedMap[chunkIdx] = true
	s.lastChunkTime = time.Now()
	s.BytesDone += int64(len(plain))

	pct := int((s.BytesDone * 100) / s.Offer.FileSize)
	if pct > 100 {
		pct = 100
	}

	if time.Since(s.LastReport) >= 150*time.Millisecond || len(s.ReceivedMap) == s.TotalChunks {
		elapsed := time.Since(s.StartTime).Seconds()
		var speed int64
		if elapsed > 0 {
			speed = int64(float64(s.BytesDone) / elapsed)
		}
		s.Progress.BytesDone = s.BytesDone
		s.Progress.Percent = pct
		s.Progress.SpeedBytesSec = speed

		if s.OnProgress != nil {
			s.OnProgress(s.Progress)
		}
		s.LastReport = time.Now()
	}

	// Check if all chunks received
	if len(s.ReceivedMap) >= s.TotalChunks {
		s.File.Close()

		// Verify SHA256
		f, err := os.Open(s.TempPath)
		if err != nil {
			s.reportError(err.Error())
			return err
		}
		hasher := sha256.New()
		_, _ = io.Copy(hasher, f)
		f.Close()

		calculatedHash := hex.EncodeToString(hasher.Sum(nil))
		if s.Offer.SHA256 != "" && s.Offer.SHA256 != calculatedHash {
			_ = os.Remove(s.TempPath)
			err := fmt.Sprintf("SHA-256 checksum mismatch (%s != %s)", calculatedHash, s.Offer.SHA256)
			s.reportError(err)
			return errors.New(err)
		}

		// Atomically move to final destination
		_ = os.Rename(s.TempPath, s.DestPath)

		s.isComplete = true
		s.Progress.IsComplete = true
		s.Progress.Percent = 100
		s.Progress.SavedPath = s.DestPath
		if s.OnProgress != nil {
			s.OnProgress(s.Progress)
		}
	}

	return nil
}

func (s *RelayReceiverSession) reportError(msg string) {
	s.Progress.IsError = true
	s.Progress.ErrorMsg = msg
	if s.OnProgress != nil {
		s.OnProgress(s.Progress)
	}
}

func (s *RelayReceiverSession) Cancel() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cancelFunc != nil {
		s.cancelFunc()
	}
	if s.File != nil {
		s.File.Close()
	}
	_ = os.Remove(s.TempPath)
}
