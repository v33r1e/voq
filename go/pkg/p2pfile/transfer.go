package p2pfile

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"nostr_bbs/pkg/media"
	"nostr_bbs/pkg/tor"
)

type FileOffer struct {
	SessionID  string `json:"session_id"`
	SenderNick string `json:"sender_nick"`
	SenderPK   string `json:"sender_pk"`
	FileName   string `json:"file_name"`
	FileSize   int64  `json:"file_size"`
	SHA256     string `json:"sha256"`
	Mode       string `json:"mode"` // "direct" or "tor"
	IP         string `json:"ip,omitempty"`
	Port       int    `json:"port"`
	Onion      string `json:"onion,omitempty"`
	KeyHex     string `json:"key_hex"`
	BlindTopic string `json:"blind_topic,omitempty"`
	CreatedAt  int64  `json:"created_at"`
	Text       string `json:"text,omitempty"`
}

type TransferDirection string

const (
	DirIncoming TransferDirection = "INBOX"
	DirOutgoing TransferDirection = "OUTBOX"
)

type TransferStatus string

const (
	StatusPending      TransferStatus = "PENDING"      // Waiting for confirmation
	StatusTransferring TransferStatus = "TRANSFERRING" // Transferring
	StatusCompleted    TransferStatus = "COMPLETED"    // Completed
	StatusError        TransferStatus = "ERROR"        // Error
	StatusCancelled    TransferStatus = "CANCELLED"    // Cancelled
)

type FileTransferItem struct {
	ID        string              `json:"id"`
	Direction TransferDirection   `json:"direction"` // INBOX / OUTBOX
	Status    TransferStatus      `json:"status"`
	PeerNick  string              `json:"peer_nick"`
	PeerPK    string              `json:"peer_pk"`
	FileName  string              `json:"file_name"`
	FileSize  int64               `json:"file_size"`
	BytesDone int64               `json:"bytes_done"`
	Percent   int                 `json:"percent"`
	Speed     int64               `json:"speed"`
	SavedPath string              `json:"saved_path"`
	FilePath  string              `json:"file_path,omitempty"`
	ErrorMsg  string              `json:"error_msg"`
	CreatedAt int64               `json:"created_at"`
	Offer     *FileOffer          `json:"offer,omitempty"`
	Session   *FileTransferSession `json:"-"`
}

type FileTransferProgress struct {
	SessionID     string `json:"session_id"`
	FileName      string `json:"file_name"`
	FileSize      int64  `json:"file_size"`
	BytesDone     int64  `json:"bytes_done"`
	Percent       int    `json:"percent"`
	SpeedBytesSec int64  `json:"speed_bytes_sec"`
	IsComplete    bool   `json:"is_complete"`
	IsError       bool   `json:"is_error"`
	ErrorMsg      string `json:"error_msg"`
	SavedPath     string `json:"saved_path"`
	IsSender      bool   `json:"is_sender"`
}

type FileTransferSession struct {
	Offer       *FileOffer
	FilePath    string
	DestDir     string
	KeyBytes    []byte
	Listener    net.Listener
	Conn        net.Conn
	Progress    FileTransferProgress
	OnProgress  func(p FileTransferProgress)
	mu          sync.Mutex
	cancelFunc  context.CancelFunc
	ctx         context.Context
	IsSender    bool
}

// ComputeFileBlindTopic derives a blind #t routing topic ("f_<32-hex>") from the file session key.
func ComputeFileBlindTopic(fileKey []byte) string {
	mac := hmac.New(sha256.New, fileKey)
	mac.Write([]byte("nostr:p2p_file:stream"))
	sum := mac.Sum(nil)
	return "f_" + hex.EncodeToString(sum[:16])
}

// DeriveRelayChunkKey derives a dedicated 32-byte symmetric key for encrypting Kind 20005 relay chunk envelopes.
func DeriveRelayChunkKey(fileKey []byte) []byte {
	mac := hmac.New(sha256.New, fileKey)
	mac.Write([]byte("nostr:p2p_file:chunk_envelope"))
	return mac.Sum(nil)
}

// CreateRelayFileOffer prepares an anonymous file offer for relay streaming without opening any TCP ports or resolving local IP.
func CreateRelayFileOffer(filePath string, senderNick, senderPK string) (*FileOffer, []byte, error) {
	fileInfo, err := os.Stat(filePath)
	if err != nil {
		return nil, nil, fmt.Errorf("file not found: %w", err)
	}

	// 1. Calculate SHA256 of file
	f, err := os.Open(filePath)
	if err != nil {
		return nil, nil, err
	}
	hasher := sha256.New()
	if _, err := io.Copy(hasher, f); err != nil {
		f.Close()
		return nil, nil, err
	}
	f.Close()
	shaStr := hex.EncodeToString(hasher.Sum(nil))

	// 2. Generate random 32-byte AES-GCM session key
	keyBytes := make([]byte, 32)
	_, _ = rand.Read(keyBytes)
	keyHex := hex.EncodeToString(keyBytes)

	sessionID := fmt.Sprintf("file_%d_%s", time.Now().UnixNano(), hex.EncodeToString(keyBytes[:4]))

	offer := &FileOffer{
		SessionID:  sessionID,
		SenderNick: senderNick,
		SenderPK:   senderPK,
		FileName:   filepath.Base(filePath),
		FileSize:   fileInfo.Size(),
		SHA256:     shaStr,
		Mode:       "relay",
		IP:         "",
		Port:       0,
		KeyHex:     keyHex,
		BlindTopic: ComputeFileBlindTopic(keyBytes),
		CreatedAt:  time.Now().Unix(),
	}

	return offer, keyBytes, nil
}

// StartFileSender prepares a sender listener and returns the generated FileOffer
func StartFileSender(filePath string, senderNick, senderPK string, mode string, torMgr *tor.TorManager, onProg func(FileTransferProgress)) (*FileTransferSession, *FileOffer, error) {
	fileInfo, err := os.Stat(filePath)
	if err != nil {
		return nil, nil, fmt.Errorf("file not found: %w", err)
	}

	// 1. Calculate SHA256 of file
	f, err := os.Open(filePath)
	if err != nil {
		return nil, nil, err
	}
	hasher := sha256.New()
	if _, err := io.Copy(hasher, f); err != nil {
		f.Close()
		return nil, nil, err
	}
	f.Close()
	shaStr := hex.EncodeToString(hasher.Sum(nil))

	// 2. Generate random 32-byte AES-GCM session key
	keyBytes := make([]byte, 32)
	_, _ = rand.Read(keyBytes)
	keyHex := hex.EncodeToString(keyBytes)

	// 3. Start local TCP listener on random available port
	listenAddr := ":0"
	if mode == "tor" {
		listenAddr = "127.0.0.1:0"
	}
	listener, err := net.Listen("tcp", listenAddr)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to open TCP port: %w", err)
	}
	assignedPort := listener.Addr().(*net.TCPAddr).Port

	sessionID := fmt.Sprintf("file_%d_%s", time.Now().UnixNano(), hex.EncodeToString(keyBytes[:4]))

	localIP := "127.0.0.1"
	if mode != "tor" {
		localIP = GetLocalDirectIP()
	}

	offer := &FileOffer{
		SessionID:  sessionID,
		SenderNick: senderNick,
		SenderPK:   senderPK,
		FileName:   filepath.Base(filePath),
		FileSize:   fileInfo.Size(),
		SHA256:     shaStr,
		Mode:       mode,
		IP:         localIP,
		Port:       assignedPort,
		KeyHex:     keyHex,
		CreatedAt:  time.Now().Unix(),
	}

	if mode == "tor" && torMgr != nil && torMgr.IsTorRunning {
		offer.Mode = "tor"
		if onion, err := torMgr.CreateHiddenService(assignedPort); err == nil && onion != "" {
			offer.Onion = onion
		}
	}

	ctx, cancel := context.WithCancel(context.Background())

	session := &FileTransferSession{
		Offer:      offer,
		FilePath:   filePath,
		KeyBytes:   keyBytes,
		Listener:   listener,
		OnProgress: onProg,
		cancelFunc: cancel,
		ctx:        ctx,
		IsSender:   true,
		Progress: FileTransferProgress{
			SessionID: sessionID,
			FileName:  offer.FileName,
			FileSize:  offer.FileSize,
			IsSender:  true,
		},
	}

	// Start background serve loop waiting for recipient
	go session.serveSender()

	return session, offer, nil
}

func (s *FileTransferSession) serveSender() {
	defer func() {
		if s.Listener != nil {
			s.Listener.Close()
		}
	}()

	// Unblock listener if context is cancelled
	stopAcceptWatch := make(chan struct{})
	defer close(stopAcceptWatch)
	go func() {
		select {
		case <-s.ctx.Done():
			if s.Listener != nil {
				_ = s.Listener.Close()
			}
		case <-stopAcceptWatch:
		}
	}()

	// Accept single connection with 3-minute deadline
	if tcpLn, ok := s.Listener.(*net.TCPListener); ok {
		_ = tcpLn.SetDeadline(time.Now().Add(3 * time.Minute))
	}

	conn, err := s.Listener.Accept()
	if err != nil {
		s.reportError(fmt.Sprintf("Accept connection error: %v", err))
		return
	}
	s.Conn = conn
	defer conn.Close()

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

	chunkBuf := make([]byte, 64*1024) // 64 KB chunk
	var totalSent int64
	startTime := time.Now()
	lastReport := time.Now()

	for {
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
			packet := append(nonce, encrypted...)

			// Write 4-byte length prefix + packet
			lenBuf := make([]byte, 4)
			binary.BigEndian.PutUint32(lenBuf, uint32(len(packet)))

			if _, err := conn.Write(lenBuf); err != nil {
				s.reportError(err.Error())
				return
			}
			if _, err := conn.Write(packet); err != nil {
				s.reportError(err.Error())
				return
			}

			totalSent += int64(n)
			if time.Since(lastReport) >= 150*time.Millisecond || totalSent >= s.Offer.FileSize {
				elapsed := time.Since(startTime).Seconds()
				var speed int64
				if elapsed > 0 {
					speed = int64(float64(totalSent) / elapsed)
				}
				pct := int((totalSent * 100) / s.Offer.FileSize)
				if pct > 100 {
					pct = 100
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
	s.Progress.IsComplete = true
	s.Progress.Percent = 100
	s.mu.Unlock()
	if s.OnProgress != nil {
		s.OnProgress(s.Progress)
	}
}

// StartFileReceiver starts receiving an offered file and saving to user's <nick>/downloads/ folder
func StartFileReceiver(offer *FileOffer, userNick string, torMgr *tor.TorManager, onProg func(FileTransferProgress)) (*FileTransferSession, error) {
	if offer == nil {
		return nil, errors.New("offer is nil")
	}

	keyBytes, err := hex.DecodeString(offer.KeyHex)
	if err != nil || len(keyBytes) != 32 {
		return nil, errors.New("invalid session encryption key")
	}

	// Target folder: <userNick>/downloads/
	destDir := filepath.Join(userNick, "downloads")
	if err := os.MkdirAll(destDir, 0755); err != nil {
		return nil, fmt.Errorf("failed to create directory %s: %w", destDir, err)
	}

	rawName := strings.ReplaceAll(offer.FileName, "\\", "/")
	safeName := filepath.Base(filepath.Clean(rawName))
	if safeName == "." || safeName == "/" || safeName == "" {
		safeName = fmt.Sprintf("download_%d", time.Now().Unix())
	}
	offer.FileName = safeName

	destPath := filepath.Join(destDir, safeName)
	// Check collision, make unique if exists
	if _, err := os.Stat(destPath); err == nil {
		ext := filepath.Ext(safeName)
		base := strings.TrimSuffix(safeName, ext)
		destPath = filepath.Join(destDir, fmt.Sprintf("%s_%d%s", base, time.Now().Unix()%10000, ext))
	}

	ctx, cancel := context.WithCancel(context.Background())

	session := &FileTransferSession{
		Offer:      offer,
		DestDir:    destDir,
		FilePath:   destPath,
		KeyBytes:   keyBytes,
		OnProgress: onProg,
		cancelFunc: cancel,
		ctx:        ctx,
		IsSender:   false,
		Progress: FileTransferProgress{
			SessionID: offer.SessionID,
			FileName:  offer.FileName,
			FileSize:  offer.FileSize,
			SavedPath: destPath,
			IsSender:  false,
		},
	}

	if torMgr != nil && torMgr.IsStrictTorOnly() {
		if offer.Mode != "tor" || strings.TrimSpace(offer.Onion) == "" {
			return nil, errors.New("direct P2P file transfer is forbidden in secret mode; use relay/Tor transfer")
		}
	}

	go session.receiveLoop(torMgr)

	return session, nil
}

func GetLocalDirectIP() string {
	conn, err := net.DialTimeout("udp", "8.8.8.8:80", 200*time.Millisecond)
	if err != nil {
		return "127.0.0.1"
	}
	defer conn.Close()
	localAddr := conn.LocalAddr().(*net.UDPAddr)
	return localAddr.IP.String()
}

func (s *FileTransferSession) receiveLoop(torMgr *tor.TorManager) {
	// Connect to sender
	var conn net.Conn
	var err error

	targetAddr := fmt.Sprintf("%s:%d", s.Offer.IP, s.Offer.Port)
	if torMgr != nil && torMgr.IsStrictTorOnly() {
		if s.Offer.Mode != "tor" || strings.TrimSpace(s.Offer.Onion) == "" || !tor.IsOnionAddress(s.Offer.Onion) {
			s.reportError("Direct P2P TCP transfer blocked in secret mode")
			return
		}
		targetAddr = s.Offer.Onion
		conn, err = torMgr.DialContext(tor.WithBlockNonPublicTargets(s.ctx), "tcp", targetAddr)
	} else if s.Offer.Mode == "tor" && s.Offer.Onion != "" && torMgr != nil {
		targetAddr = s.Offer.Onion
		conn, err = torMgr.DialContext(tor.WithBlockNonPublicTargets(s.ctx), "tcp", targetAddr)
	} else {
		candidates := []string{targetAddr}
		if s.Offer.IP != "127.0.0.1" && s.Offer.IP != "localhost" && s.Offer.IP == GetLocalDirectIP() {
			candidates = append([]string{fmt.Sprintf("127.0.0.1:%d", s.Offer.Port)}, candidates...)
		}
		dialer := net.Dialer{Timeout: 800 * time.Millisecond}
		for _, addr := range candidates {
			conn, err = dialer.DialContext(s.ctx, "tcp", addr)
			if err == nil {
				break
			}
		}
	}

	if err != nil {
		s.reportError(fmt.Sprintf("Failed to connect to sender (%s): sender is offline or closed the session (%v)", targetAddr, err))
		return
	}
	s.Conn = conn
	defer conn.Close()

	outF, err := os.Create(s.FilePath)
	if err != nil {
		s.reportError(fmt.Sprintf("Failed to create file: %v", err))
		return
	}
	defer outF.Close()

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

	hasher := sha256.New()
	var totalRecv int64
	startTime := time.Now()
	lastReport := time.Now()

	lenBuf := make([]byte, 4)

	for totalRecv < s.Offer.FileSize {
		select {
		case <-s.ctx.Done():
			return
		default:
		}

		if _, err := io.ReadFull(conn, lenBuf); err != nil {
			if err == io.EOF && totalRecv >= s.Offer.FileSize {
				break
			}
			s.reportError(fmt.Sprintf("Failed to read packet length: %v", err))
			return
		}

		pktLen := binary.BigEndian.Uint32(lenBuf)
		if pktLen > 2*1024*1024 { // Sanity check max 2MB packet
			s.reportError("Data packet too large")
			return
		}

		packet := make([]byte, pktLen)
		if _, err := io.ReadFull(conn, packet); err != nil {
			s.reportError(fmt.Sprintf("Failed to read packet: %v", err))
			return
		}

		nonceSize := gcm.NonceSize()
		if len(packet) < nonceSize {
			s.reportError("Corrupted data packet (nonce error)")
			return
		}

		nonce := packet[:nonceSize]
		ciphertext := packet[nonceSize:]

		plaintext, err := gcm.Open(nil, nonce, ciphertext, nil)
		if err != nil {
			s.reportError("AES-GCM block decryption error")
			return
		}

		if _, err := outF.Write(plaintext); err != nil {
			s.reportError(fmt.Sprintf("Disk write error: %v", err))
			return
		}
		hasher.Write(plaintext)

		totalRecv += int64(len(plaintext))

		if time.Since(lastReport) >= 150*time.Millisecond || totalRecv >= s.Offer.FileSize {
			elapsed := time.Since(startTime).Seconds()
			var speed int64
			if elapsed > 0 {
				speed = int64(float64(totalRecv) / elapsed)
			}
			pct := int((totalRecv * 100) / s.Offer.FileSize)
			if pct > 100 {
				pct = 100
			}
			s.mu.Lock()
			s.Progress.BytesDone = totalRecv
			s.Progress.Percent = pct
			s.Progress.SpeedBytesSec = speed
			s.mu.Unlock()
			if s.OnProgress != nil {
				s.OnProgress(s.Progress)
			}
			lastReport = time.Now()
		}
	}

	// Verify SHA-256 hash
	calcHash := hex.EncodeToString(hasher.Sum(nil))
	if s.Offer.SHA256 != "" && calcHash != s.Offer.SHA256 {
		s.reportError(fmt.Sprintf("SHA-256 checksum mismatch! (expected: %s, got: %s)", s.Offer.SHA256, calcHash))
		return
	}
	_ = outF.Close()
	_ = media.ApplyOSQuarantine(s.FilePath)

	s.mu.Lock()
	s.Progress.IsComplete = true
	s.Progress.Percent = 100
	s.Progress.SavedPath = s.FilePath
	s.mu.Unlock()
	if s.OnProgress != nil {
		s.OnProgress(s.Progress)
	}
}

func (s *FileTransferSession) reportError(msg string) {
	s.mu.Lock()
	s.Progress.IsError = true
	s.Progress.ErrorMsg = msg
	s.mu.Unlock()
	if s.OnProgress != nil {
		s.OnProgress(s.Progress)
	}
}

func (s *FileTransferSession) Cancel() {
	if s.cancelFunc != nil {
		s.cancelFunc()
	}
	if s.Conn != nil {
		s.Conn.Close()
	}
	if s.Listener != nil {
		s.Listener.Close()
	}
}
