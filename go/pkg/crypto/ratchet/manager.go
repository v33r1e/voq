package ratchet

import (
	"crypto/mlkem"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"

	"nostr_bbs/pkg/crypto"
)

// StorageSaveFn is called when a session state updates and needs to be persisted.
type StorageSaveFn func(peerPK string, stateJSON string) error

// StorageLoadFn is called to retrieve a saved session state from SQLite.
type StorageLoadFn func(peerPK string) (string, error)

// StorageDeleteFn is called to delete a saved session state from SQLite.
type StorageDeleteFn func(peerPK string) error

// Manager manages active Double Ratchet sessions across multiple peers.
type Manager struct {
	mu              sync.RWMutex
	sessions        map[string]*Session
	ratchetCaps     map[string]bool // peerPK -> true if peer supports Double Ratchet
	peerSPKs        map[string]*SignedPrekeyPublicBundle
	localSPKs       map[string]*SignedPrekeyRecord
	onSaveSession   StorageSaveFn
	onLoadSession   StorageLoadFn
	onDeleteSession StorageDeleteFn
}

// NewManager creates a new Double Ratchet session manager.
func NewManager() *Manager {
	return &Manager{
		sessions:    make(map[string]*Session),
		ratchetCaps: make(map[string]bool),
		peerSPKs:    make(map[string]*SignedPrekeyPublicBundle),
		localSPKs:   make(map[string]*SignedPrekeyRecord),
	}
}

// SetPeerSPK caches a verified 7-day Signed Prekey bundle for a peer.
func (m *Manager) SetPeerSPK(peerPK string, bundle *SignedPrekeyPublicBundle) {
	if m == nil || peerPK == "" || bundle == nil {
		return
	}
	cleanPK := strings.ToLower(strings.TrimSpace(peerPK))
	m.mu.Lock()
	if m.peerSPKs == nil {
		m.peerSPKs = make(map[string]*SignedPrekeyPublicBundle)
	}
	m.peerSPKs[cleanPK] = bundle
	m.mu.Unlock()
}

// GetPeerSPK returns a cached Signed Prekey bundle for a peer, if any.
func (m *Manager) GetPeerSPK(peerPK string) *SignedPrekeyPublicBundle {
	if m == nil || peerPK == "" {
		return nil
	}
	cleanPK := strings.ToLower(strings.TrimSpace(peerPK))
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.peerSPKs[cleanPK]
}

// RegisterLocalSPK registers a local Signed Prekey record so inbound sessions referencing its SPKID can decapsulate.
func (m *Manager) RegisterLocalSPK(rec *SignedPrekeyRecord) {
	if m == nil || rec == nil || rec.SPKID == "" {
		return
	}
	id := strings.ToLower(strings.TrimSpace(rec.SPKID))
	m.mu.Lock()
	if m.localSPKs == nil {
		m.localSPKs = make(map[string]*SignedPrekeyRecord)
	}
	m.localSPKs[id] = rec
	m.mu.Unlock()
}

// SetStorageCallbacks configures persistence handlers for the session manager.
func (m *Manager) SetStorageCallbacks(save StorageSaveFn, load StorageLoadFn, del ...StorageDeleteFn) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.onSaveSession = save
	m.onLoadSession = load
	if len(del) > 0 {
		m.onDeleteSession = del[0]
	}
}

// DeleteSession removes an active session from memory and storage.
func (m *Manager) DeleteSession(peerPK string) {
	if m == nil || peerPK == "" {
		return
	}
	cleanPK := strings.ToLower(strings.TrimSpace(peerPK))
	m.mu.Lock()
	delete(m.sessions, cleanPK)
	delFn := m.onDeleteSession
	m.mu.Unlock()

	if delFn != nil {
		_ = delFn(cleanPK)
	}
}

// MarkPeerSupported records that a peer has advertised Double Ratchet capability.
func (m *Manager) MarkPeerSupported(peerPK string, supported bool) {
	if peerPK == "" {
		return
	}
	cleanPK := strings.ToLower(strings.TrimSpace(peerPK))
	m.mu.Lock()
	m.ratchetCaps[cleanPK] = supported
	m.mu.Unlock()
}

// IsPeerSupported checks if a peer is confirmed to support Double Ratchet.
func (m *Manager) IsPeerSupported(peerPK string) bool {
	if peerPK == "" {
		return false
	}
	cleanPK := strings.ToLower(strings.TrimSpace(peerPK))
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.ratchetCaps[cleanPK]
}

// HasActiveSession checks if a session exists (in memory or storage) for a peer.
func (m *Manager) HasActiveSession(peerPK string) bool {
	if peerPK == "" {
		return false
	}
	cleanPK := strings.ToLower(strings.TrimSpace(peerPK))
	m.mu.RLock()
	if _, ok := m.sessions[cleanPK]; ok {
		m.mu.RUnlock()
		return true
	}
	loadFn := m.onLoadSession
	m.mu.RUnlock()

	if loadFn != nil {
		if sJSON, err := loadFn(cleanPK); err == nil && sJSON != "" {
			return true
		}
	}
	return false
}

// GetSessionTimestamps returns the creation and last-update timestamps of the active session for peerPK, if any.
func (m *Manager) GetSessionTimestamps(peerPK string) (createdAt int64, updatedAt int64, exists bool) {
	if m == nil || peerPK == "" {
		return 0, 0, false
	}
	cleanPK := strings.ToLower(strings.TrimSpace(peerPK))
	m.mu.RLock()
	if sess, ok := m.sessions[cleanPK]; ok && sess != nil {
		sess.mu.Lock()
		cAt := sess.CreatedAt
		uAt := sess.UpdatedAt
		sess.mu.Unlock()
		m.mu.RUnlock()
		if cAt == 0 {
			cAt = uAt
		}
		return cAt, uAt, true
	}
	loadFn := m.onLoadSession
	m.mu.RUnlock()

	if loadFn != nil {
		if stateJSON, err := loadFn(cleanPK); err == nil && stateJSON != "" {
			var export SessionExport
			if err := json.Unmarshal([]byte(stateJSON), &export); err == nil {
				cAt := export.CreatedAt
				if cAt == 0 {
					cAt = export.UpdatedAt
				}
				return cAt, export.UpdatedAt, true
			}
		}
	}
	return 0, 0, false
}

// GetOrCreateSession gets an existing session or restores it from storage (v1 compatible).
func (m *Manager) GetOrCreateSession(peerPK string, myPrivKey []byte, peerPQEncapKey []byte) (*Session, error) {
	return m.GetOrCreateSessionPQ2(peerPK, myPrivKey, peerPQEncapKey, "", nil)
}

// GetOrCreateSessionPQ2 gets an existing session, restores from storage, or creates a new triple-hybrid session.
func (m *Manager) GetOrCreateSessionPQ2(peerPK string, myPrivKey []byte, peerPQEncapKey []byte, peerPQ2Alg string, peerPQ2EncapKey []byte) (*Session, error) {
	cleanPK := strings.ToLower(strings.TrimSpace(peerPK))
	peerPKBytes, err := hex.DecodeString(cleanPK)
	if err != nil || len(peerPKBytes) != 32 {
		return nil, errors.New("invalid peer public key")
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	// 1. Check in-memory cache
	if sess, ok := m.sessions[cleanPK]; ok {
		return sess, nil
	}

	// 2. Try loading from SQLite
	if m.onLoadSession != nil {
		if stateJSON, err := m.onLoadSession(cleanPK); err == nil && stateJSON != "" {
			var export SessionExport
			if err := json.Unmarshal([]byte(stateJSON), &export); err == nil {
				if sess, err := Import(&export); err == nil {
					m.sessions[cleanPK] = sess
					return sess, nil
				}
			}
		}
	}

	// 3. Create fresh outbound session (preferring verified non-expired 7-day Signed Prekey)
	var sess *Session
	var spkErr error
	if spk := m.peerSPKs[cleanPK]; spk != nil && !spk.IsExpired(0) {
		sess, spkErr = NewOutboundSessionWithSPK(myPrivKey, peerPKBytes, spk)
	}
	if sess == nil || spkErr != nil {
		var err error
		sess, err = NewOutboundSessionPQ2(myPrivKey, peerPKBytes, peerPQEncapKey, peerPQ2Alg, peerPQ2EncapKey)
		if err != nil {
			return nil, err
		}
	}

	m.sessions[cleanPK] = sess
	m.persistSessionLocked(cleanPK, sess)
	return sess, nil
}

// EncryptForPeer encrypts a plaintext payload using the peer's Double Ratchet session (v1 compatible).
func (m *Manager) EncryptForPeer(peerPK string, myPrivKey []byte, plaintext []byte, peerPQKey []byte) (*RatchetHeader, string, error) {
	return m.EncryptForPeerPQ2(peerPK, myPrivKey, plaintext, peerPQKey, "", nil)
}

// EncryptForPeerPQ2 encrypts a plaintext payload using the peer's Double Ratchet session with optional HQC-128 key.
func (m *Manager) EncryptForPeerPQ2(peerPK string, myPrivKey []byte, plaintext []byte, peerPQKey []byte, peerPQ2Alg string, peerPQ2Key []byte) (*RatchetHeader, string, error) {
	sess, err := m.GetOrCreateSessionPQ2(peerPK, myPrivKey, peerPQKey, peerPQ2Alg, peerPQ2Key)
	if err != nil {
		return nil, "", err
	}

	hdr, encB64, err := sess.RatchetEncrypt(plaintext)
	if err != nil {
		return nil, "", err
	}

	m.mu.Lock()
	m.persistSessionLocked(strings.ToLower(peerPK), sess)
	m.mu.Unlock()

	return hdr, encB64, nil
}

// DecryptFromPeer decrypts a ratcheted message from a peer (v1 compatible).
func (m *Manager) DecryptFromPeer(peerPK string, myPrivKey []byte, myPQDecapKey *mlkem.DecapsulationKey768, header *RatchetHeader, encB64 string) ([]byte, error) {
	return m.DecryptFromPeerPQ2(peerPK, myPrivKey, myPQDecapKey, nil, header, encB64)
}

func (m *Manager) resolveInboundKeysLocked(myPrivKey []byte, myPQDecapKey *mlkem.DecapsulationKey768, myPQ2DecapKey *crypto.PQ2DecapsulationKey, header *RatchetHeader) ([]byte, *mlkem.DecapsulationKey768, *crypto.PQ2DecapsulationKey, error) {
	if header != nil && header.SPKID != "" {
		rec := m.localSPKs[strings.ToLower(strings.TrimSpace(header.SPKID))]
		if rec == nil {
			return nil, nil, nil, fmt.Errorf("unknown or expired local SPKID %q", header.SPKID)
		}
		return rec.PrivateKeys()
	}
	return myPrivKey, myPQDecapKey, myPQ2DecapKey, nil
}

// DecryptFromPeerPQ2 decrypts a ratcheted message supporting both v1 ML-KEM-768 and v2 triple-hybrid HQC-128.
func (m *Manager) DecryptFromPeerPQ2(peerPK string, myPrivKey []byte, myPQDecapKey *mlkem.DecapsulationKey768, myPQ2DecapKey *crypto.PQ2DecapsulationKey, header *RatchetHeader, encB64 string) ([]byte, error) {
	cleanPK := strings.ToLower(strings.TrimSpace(peerPK))
	peerPKBytes, err := hex.DecodeString(cleanPK)
	if err != nil || len(peerPKBytes) != 32 {
		return nil, errors.New("invalid peer public key")
	}

	m.mu.Lock()
	sess, ok := m.sessions[cleanPK]
	if !ok && m.onLoadSession != nil {
		if stateJSON, err := m.onLoadSession(cleanPK); err == nil && stateJSON != "" {
			var export SessionExport
			if err := json.Unmarshal([]byte(stateJSON), &export); err == nil {
				if restored, err := Import(&export); err == nil {
					sess = restored
					m.sessions[cleanPK] = sess
					ok = true
				}
			}
		}
	}

	// If no existing session, this is Bob receiving the first message from Alice
	if !ok {
		inPriv, inPQ, inPQ2, keyErr := m.resolveInboundKeysLocked(myPrivKey, myPQDecapKey, myPQ2DecapKey, header)
		if keyErr != nil {
			m.mu.Unlock()
			return nil, fmt.Errorf("failed to resolve inbound ratchet keys: %w", keyErr)
		}
		var initErr error
		sess, initErr = NewInboundSessionPQ2(inPriv, inPQ, inPQ2, peerPKBytes, header)
		if initErr != nil {
			m.mu.Unlock()
			return nil, fmt.Errorf("failed to init inbound ratchet session: %w", initErr)
		}
		m.sessions[cleanPK] = sess
	}
	m.mu.Unlock()

	plaintext, err := sess.RatchetDecrypt(header, encB64)
	if err != nil {
		// Self-healing fallback: If decryption failed and this is an initial chain message (PN=0 or N=0),
		// the remote peer likely started a fresh outbound session (e.g. peer restarted, cleared DB, or reset session).
		// Attempt to initialize a fresh inbound session and decrypt.
		if header != nil && (header.PN == 0 || header.N == 0) {
			m.mu.RLock()
			inPriv, inPQ, inPQ2, keyErr := m.resolveInboundKeysLocked(myPrivKey, myPQDecapKey, myPQ2DecapKey, header)
			m.mu.RUnlock()
			if keyErr == nil {
				if freshSess, initErr := NewInboundSessionPQ2(inPriv, inPQ, inPQ2, peerPKBytes, header); initErr == nil {
					if freshPT, decErr := freshSess.RatchetDecrypt(header, encB64); decErr == nil {
						m.mu.Lock()
						m.sessions[cleanPK] = freshSess
						m.persistSessionLocked(cleanPK, freshSess)
						m.ratchetCaps[cleanPK] = true
						m.mu.Unlock()
						return freshPT, nil
					}
				}
			}
		}

		// If this was an unconfirmed speculative session (!ok), do NOT leave it polluting m.sessions!
		if !ok {
			m.mu.Lock()
			delete(m.sessions, cleanPK)
			m.mu.Unlock()
		}
		return nil, err
	}

	m.mu.Lock()
	m.persistSessionLocked(cleanPK, sess)
	m.ratchetCaps[cleanPK] = true // Confirmed peer supports ratchet
	m.mu.Unlock()

	return plaintext, nil
}

func (m *Manager) persistSessionLocked(cleanPK string, sess *Session) {
	if m.onSaveSession == nil || sess == nil {
		return
	}
	export, err := sess.Export()
	if err != nil {
		return
	}
	b, err := json.Marshal(export)
	if err != nil {
		return
	}
	_ = m.onSaveSession(cleanPK, string(b))
}
