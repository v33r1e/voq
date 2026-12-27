package ratchet

import (
	"crypto/hkdf"
	"crypto/mlkem"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"sync"

	"nostr_bbs/pkg/clock"
	"nostr_bbs/pkg/crypto"
	"nostr_bbs/pkg/crypto/padding"
)

// Session represents an active Double Ratchet session with a specific peer.
type Session struct {
	mu sync.Mutex

	PeerPK string // 32-byte hex public key of the remote peer

	// Ephemeral Diffie-Hellman state (secp256k1)
	DHsPriv []byte // Local DH private key (32 bytes)
	DHsPub  []byte // Local DH public key (32 bytes)
	DHrPub  []byte // Remote DH public key (32 bytes)

	// Post-quantum ML-KEM-768 ephemeral state
	PQsDecap    *mlkem.DecapsulationKey768 // Local ML-KEM-768 decapsulation key
	PQsEncap    []byte                     // Local ML-KEM-768 encapsulation key (1184 bytes)
	PQrEncap    []byte                     // Remote ML-KEM-768 encapsulation key (1184 bytes)
	PendingPQCT []byte                     // Generated PQ ciphertext waiting to be sent in current chain

	// Secondary post-quantum HQC-128 ephemeral state (triple-hybrid v2)
	PQ2Alg       string                      // Active peer PQ2 algorithm (e.g. "hqc128-v5")
	PQ2sDecap    *crypto.PQ2DecapsulationKey // Local HQC-128 decapsulation key
	PQ2sEncap    []byte                      // Local HQC-128 encapsulation key (2241 bytes)
	PQ2rEncap    []byte                      // Remote HQC-128 encapsulation key (2241 bytes)
	PendingPQ2CT []byte                      // Generated HQC-128 ciphertext waiting to be sent in current chain
	PendingSPKID string                      // Signed Prekey ID attached to initial sending chain until peer replies

	// Root and Chain keys
	RK  []byte // Root key (32 bytes)
	CKs []byte // Sending chain key (32 bytes)
	CKr []byte // Receiving chain key (32 bytes)

	// Counters
	Ns int // Number of messages in current sending chain
	Nr int // Number of messages in current receiving chain
	PN int // Previous sending chain length

	// Skipped message keys for out-of-order delivery: "dh_pub_hex:n" -> SkippedKey
	MKSkipped map[string]SkippedKey

	CreatedAt int64
	UpdatedAt int64
}

// GenerateEphemeralDH creates a fresh secp256k1 key pair for a ratchet step.
func GenerateEphemeralDH() (priv []byte, pub []byte, err error) {
	priv = make([]byte, 32)
	if _, err := rand.Read(priv); err != nil {
		return nil, nil, err
	}
	pub, err = crypto.PubKeyGen(priv)
	if err != nil {
		return nil, nil, err
	}
	return priv, pub, nil
}

// NewOutboundSession initializes a Double Ratchet session for sending the first ratcheted message (v1 compatible).
func NewOutboundSession(myPrivKey []byte, peerPubKey []byte, peerPQEncapKey []byte) (*Session, error) {
	return NewOutboundSessionPQ2(myPrivKey, peerPubKey, peerPQEncapKey, "", nil)
}

// NewOutboundSessionPQ2 initializes a Double Ratchet session with optional ML-KEM-768 and HQC-128 peer keys.
func NewOutboundSessionPQ2(myPrivKey []byte, peerPubKey []byte, peerPQEncapKey []byte, peerPQ2Alg string, peerPQ2EncapKey []byte) (*Session, error) {
	return newOutboundSessionInternal(myPrivKey, peerPubKey, peerPubKey, peerPQEncapKey, peerPQ2Alg, peerPQ2EncapKey, "")
}

// NewOutboundSessionWithSPK initializes a Double Ratchet session using the recipient's 7-day Signed Prekey bundle.
func NewOutboundSessionWithSPK(myPrivKey []byte, peerIdentityPubKey []byte, spk *SignedPrekeyPublicBundle) (*Session, error) {
	if spk == nil {
		return nil, errors.New("signed prekey bundle is nil")
	}
	dhPub, err := hex.DecodeString(strings.TrimSpace(spk.DHPub))
	if err != nil || len(dhPub) != 32 {
		return nil, errors.New("invalid SPK DH public key")
	}
	pqEncap, err := hex.DecodeString(strings.TrimSpace(spk.PQEncap))
	if err != nil || len(pqEncap) != crypto.PQEncapsulationKeySize768 {
		return nil, errors.New("invalid SPK ML-KEM-768 public key")
	}
	var pq2Encap []byte
	if spk.PQ2Alg != "" && spk.PQ2Encap != "" {
		pq2Encap, err = crypto.DecodePQ2KeyBase64(spk.PQ2Alg, spk.PQ2Encap)
		if err != nil {
			return nil, fmt.Errorf("invalid SPK HQC-128 public key: %w", err)
		}
	}
	return newOutboundSessionInternal(myPrivKey, peerIdentityPubKey, dhPub, pqEncap, spk.PQ2Alg, pq2Encap, spk.SPKID)
}

func newOutboundSessionInternal(myPrivKey []byte, peerIdentityPubKey []byte, peerInitDHPub []byte, peerPQEncapKey []byte, peerPQ2Alg string, peerPQ2EncapKey []byte, spkID string) (*Session, error) {
	if len(myPrivKey) != 32 || len(peerIdentityPubKey) != 32 || len(peerInitDHPub) != 32 {
		return nil, errors.New("keys must be 32 bytes")
	}

	// 1. Compute initial shared secret
	initialDH, err := crypto.GetSharedSecret(myPrivKey, peerInitDHPub)
	if err != nil {
		return nil, fmt.Errorf("initial ECDH failed: %w", err)
	}

	var pqSecret, pqCiphertext []byte
	var pqsDecap *mlkem.DecapsulationKey768
	var pqsEncap []byte

	var pq2Alg string
	var pq2Secret, pq2Ciphertext []byte
	var pq2sDecap *crypto.PQ2DecapsulationKey
	var pq2sEncap []byte
	var pq2rEncap []byte

	if len(peerPQEncapKey) == crypto.PQEncapsulationKeySize768 {
		var pqErr error
		pqSecret, pqCiphertext, pqErr = crypto.EncapsulatePQ(peerPQEncapKey)
		if pqErr != nil {
			return nil, fmt.Errorf("initial ML-KEM encapsulation failed: %w", pqErr)
		}
		// Prepare our local ML-KEM and HQC-128 key pairs for Bob's future replies
		pqsDecap, pqsEncap, _ = crypto.GeneratePQKeyPair()
		pq2sDecap, pq2sEncap, _ = crypto.GeneratePQ2KeyPair()

		if crypto.IsSupportedPQ2Alg(peerPQ2Alg) && len(peerPQ2EncapKey) == crypto.PQ2EncapsulationKeySize128 {
			var pq2Err error
			pq2Secret, pq2Ciphertext, pq2Err = crypto.EncapsulatePQ2(peerPQ2Alg, peerPQ2EncapKey)
			if pq2Err != nil {
				return nil, fmt.Errorf("initial HQC-128 encapsulation failed: %w", pq2Err)
			}
			pq2Alg = peerPQ2Alg
			pq2rEncap = append([]byte(nil), peerPQ2EncapKey...)
		}
	}

	// 2. Derive master root key
	var initialRK []byte
	if len(pqSecret) > 0 && len(pq2Secret) > 0 {
		initialRK, err = crypto.DeriveTripleHybridSecret(initialDH, pqSecret, pq2Secret, pqCiphertext, pq2Ciphertext, nil, "nostr-ratchet-init-v2|"+pq2Alg)
	} else if len(pqSecret) > 0 {
		initialRK, err = crypto.DeriveHybridSecret(initialDH, pqSecret, nil, "nostr-ratchet-init-v1")
	} else {
		initialRK, err = hkdf.Key(sha256.New, initialDH, nil, "nostr-ratchet-init-v1", 32)
	}
	if err != nil {
		return nil, err
	}

	// 3. Generate first ephemeral DH ratchet key pair
	dhsPriv, dhsPub, err := GenerateEphemeralDH()
	if err != nil {
		return nil, err
	}

	// 4. Initial DH ratchet step against recipient's initial DH public key (SPK or static identity)
	dhRatchetSecret, err := crypto.GetSharedSecret(dhsPriv, peerInitDHPub)
	if err != nil {
		return nil, err
	}

	rk, cks, err := KDF_RK(initialRK, dhRatchetSecret, nil)
	if err != nil {
		return nil, err
	}

	nowTS := clock.Unix()
	s := &Session{
		PeerPK:       hex.EncodeToString(peerIdentityPubKey),
		DHsPriv:      dhsPriv,
		DHsPub:       dhsPub,
		DHrPub:       peerInitDHPub,
		PQsDecap:     pqsDecap,
		PQsEncap:     pqsEncap,
		PQrEncap:     peerPQEncapKey,
		PendingPQCT:  pqCiphertext,
		PQ2Alg:       pq2Alg,
		PQ2sDecap:    pq2sDecap,
		PQ2sEncap:    pq2sEncap,
		PQ2rEncap:    pq2rEncap,
		PendingPQ2CT: pq2Ciphertext,
		PendingSPKID: spkID,
		RK:           rk,
		CKs:          cks,
		CKr:          nil,
		Ns:           0,
		Nr:           0,
		PN:           0,
		MKSkipped:    make(map[string]SkippedKey),
		CreatedAt:    nowTS,
		UpdatedAt:    nowTS,
	}

	return s, nil
}

// NewInboundSession initializes a Double Ratchet session when Bob receives the first message from Alice (v1 compatible).
func NewInboundSession(myPrivKey []byte, myPQDecapKey *mlkem.DecapsulationKey768, peerPubKey []byte, header *RatchetHeader) (*Session, error) {
	return NewInboundSessionPQ2(myPrivKey, myPQDecapKey, nil, peerPubKey, header)
}

// NewInboundSessionPQ2 initializes a Double Ratchet session supporting both v1 ML-KEM-768 and v2 triple-hybrid HQC-128.
func NewInboundSessionPQ2(myPrivKey []byte, myPQDecapKey *mlkem.DecapsulationKey768, myPQ2DecapKey *crypto.PQ2DecapsulationKey, peerPubKey []byte, header *RatchetHeader) (*Session, error) {
	if len(myPrivKey) != 32 || len(peerPubKey) != 32 {
		return nil, errors.New("keys must be 32 bytes")
	}
	if header == nil {
		return nil, errors.New("initial header is nil")
	}

	dhrPub, err := hex.DecodeString(header.DHPub)
	if err != nil || len(dhrPub) != 32 {
		return nil, errors.New("invalid initial DHPub in header")
	}

	// 1. Compute initial shared secret
	initialDH, err := crypto.GetSharedSecret(myPrivKey, peerPubKey)
	if err != nil {
		return nil, fmt.Errorf("initial ECDH failed: %w", err)
	}

	var pqSecret, pqCTBytes []byte
	if header.PQCT != "" {
		if myPQDecapKey == nil {
			return nil, errors.New("received ML-KEM-768 ciphertext without local decapsulation key")
		}
		b, decErr := hex.DecodeString(header.PQCT)
		if decErr != nil || len(b) != crypto.PQCiphertextSize768 {
			return nil, errors.New("invalid ML-KEM-768 ciphertext in initial ratchet header")
		}
		pqCTBytes = b
		pqSecret, decErr = crypto.DecapsulatePQ(myPQDecapKey, pqCTBytes)
		if decErr != nil {
			return nil, fmt.Errorf("initial ML-KEM-768 decapsulation failed: %w", decErr)
		}
	}

	var pq2Secret, pq2CTBytes []byte
	if header.PQ2CT != "" {
		if !crypto.IsSupportedPQ2Alg(header.PQ2Alg) {
			return nil, fmt.Errorf("unsupported secondary PQC algorithm in initial ratchet header: %q", header.PQ2Alg)
		}
		if myPQ2DecapKey == nil {
			return nil, errors.New("received HQC-128 ciphertext without local decapsulation key")
		}
		b, decErr := crypto.DecodePQ2CiphertextBase64(header.PQ2Alg, header.PQ2CT)
		if decErr != nil {
			return nil, fmt.Errorf("invalid HQC-128 ciphertext in initial ratchet header: %w", decErr)
		}
		pq2CTBytes = b
		pq2Secret, decErr = crypto.DecapsulatePQ2(myPQ2DecapKey, header.PQ2Alg, pq2CTBytes)
		if decErr != nil {
			return nil, fmt.Errorf("initial HQC-128 decapsulation failed: %w", decErr)
		}
	}

	// 2. Derive master root key
	var initialRK []byte
	if len(pqSecret) > 0 && len(pq2Secret) > 0 {
		initialRK, err = crypto.DeriveTripleHybridSecret(initialDH, pqSecret, pq2Secret, pqCTBytes, pq2CTBytes, nil, "nostr-ratchet-init-v2|"+header.PQ2Alg)
	} else if len(pqSecret) > 0 {
		initialRK, err = crypto.DeriveHybridSecret(initialDH, pqSecret, nil, "nostr-ratchet-init-v1")
	} else {
		initialRK, err = hkdf.Key(sha256.New, initialDH, nil, "nostr-ratchet-init-v1", 32)
	}
	if err != nil {
		return nil, err
	}

	// 3. Receive DH ratchet step using Alice's ephemeral DH public key
	dhRatchetSecret, err := crypto.GetSharedSecret(myPrivKey, dhrPub)
	if err != nil {
		return nil, err
	}

	rk, ckr, err := KDF_RK(initialRK, dhRatchetSecret, nil)
	if err != nil {
		return nil, err
	}

	// Also generate our own ephemeral DH key pair for our upcoming reply
	dhsPriv, dhsPub, err := GenerateEphemeralDH()
	if err != nil {
		return nil, err
	}

	var pqsDecap *mlkem.DecapsulationKey768
	var pqsEncap []byte
	var pqrEncap []byte
	var pq2Alg string
	var pq2sDecap *crypto.PQ2DecapsulationKey
	var pq2sEncap []byte
	var pq2rEncap []byte

	if header.PQEK != "" {
		if ek, err := hex.DecodeString(header.PQEK); err == nil && len(ek) == crypto.PQEncapsulationKeySize768 {
			pqrEncap = ek
			pqsDecap, pqsEncap, _ = crypto.GeneratePQKeyPair()
			pq2sDecap, pq2sEncap, _ = crypto.GeneratePQ2KeyPair()
		}
	}
	if header.PQ2EK != "" && crypto.IsSupportedPQ2Alg(header.PQ2Alg) {
		if ek2, err := crypto.DecodePQ2KeyBase64(header.PQ2Alg, header.PQ2EK); err == nil {
			pq2rEncap = ek2
			pq2Alg = header.PQ2Alg
			if pq2sDecap == nil {
				pq2sDecap, pq2sEncap, _ = crypto.GeneratePQ2KeyPair()
			}
		}
	}

	nowTS := clock.Unix()
	s := &Session{
		PeerPK:    hex.EncodeToString(peerPubKey),
		DHsPriv:   dhsPriv,
		DHsPub:    dhsPub,
		DHrPub:    dhrPub,
		PQsDecap:  pqsDecap,
		PQsEncap:  pqsEncap,
		PQrEncap:  pqrEncap,
		PQ2Alg:    pq2Alg,
		PQ2sDecap: pq2sDecap,
		PQ2sEncap: pq2sEncap,
		PQ2rEncap: pq2rEncap,
		RK:        rk,
		CKs:       nil, // CKs will be derived when Bob sends his first reply
		CKr:       ckr,
		Ns:        0,
		Nr:        0,
		PN:        0,
		MKSkipped: make(map[string]SkippedKey),
		CreatedAt: nowTS,
		UpdatedAt: nowTS,
	}

	return s, nil
}

// RatchetEncrypt encrypts a plaintext using the symmetric sending chain key.
// Returns the RatchetHeader and the GCM ciphertext (base64 string).
func (s *Session) RatchetEncrypt(plaintext []byte) (*RatchetHeader, string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	// Lazy live upgrade for persisted v1 sessions: generate local HQC-128 keypair once
	// so we advertise pq2_ek to our peer without resetting the session.
	if len(s.PQsEncap) > 0 && s.PQ2sDecap == nil {
		if dk2, ek2, err := crypto.GeneratePQ2KeyPair(); err == nil {
			s.PQ2sDecap = dk2
			s.PQ2sEncap = ek2
		}
	}

	// If CKs is not yet initialized (e.g. Bob sending his first reply after inbound init),
	// perform DH + PQ ratchet step to derive sending chain!
	if len(s.CKs) == 0 {
		dhSecret, err := crypto.GetSharedSecret(s.DHsPriv, s.DHrPub)
		if err != nil {
			return nil, "", fmt.Errorf("DH ratchet send step failed: %w", err)
		}

		var pqSecret, pq2Secret []byte
		var pq2Alg string
		if len(s.PQrEncap) == crypto.PQEncapsulationKeySize768 {
			var pqCT []byte
			pqSecret, pqCT, _ = crypto.EncapsulatePQ(s.PQrEncap)
			s.PendingPQCT = pqCT

			if crypto.IsSupportedPQ2Alg(s.PQ2Alg) && len(s.PQ2rEncap) == crypto.PQ2EncapsulationKeySize128 {
				var pq2CT []byte
				if ss2, ct2, err2 := crypto.EncapsulatePQ2(s.PQ2Alg, s.PQ2rEncap); err2 == nil {
					pq2Secret = ss2
					pq2CT = ct2
					pq2Alg = s.PQ2Alg
					s.PendingPQ2CT = pq2CT
				}
			}
		}

		newRK, newCKs, err := KDF_RK_V2(s.RK, dhSecret, pqSecret, pq2Secret, pq2Alg)
		if err != nil {
			return nil, "", err
		}
		s.RK = newRK
		s.CKs = newCKs
		s.Ns = 0
	}

	// 1. Advance sending chain
	newCKs, mk, err := KDF_CK(s.CKs)
	if err != nil {
		return nil, "", err
	}
	s.CKs = newCKs

	header := &RatchetHeader{
		DHPub: hex.EncodeToString(s.DHsPub),
		N:     s.Ns,
		PN:    s.PN,
	}

	// Keep PendingPQCT and PendingPQ2CT attached across the entire active sending chain
	// until the peer replies (isNewDHRatchet). This ensures that out-of-order delivery
	// (e.g. N=1 arriving before N=0) or a dropped N=0 on Nostr relays never stalls the session.
	if len(s.PendingPQCT) > 0 {
		header.PQCT = hex.EncodeToString(s.PendingPQCT)
	}
	if len(s.PQsEncap) > 0 {
		header.PQEK = hex.EncodeToString(s.PQsEncap)
	}
	if len(s.PendingPQ2CT) > 0 {
		alg := s.PQ2Alg
		if alg == "" {
			alg = crypto.PQ2AlgHQC128V5
		}
		header.PQ2Alg = alg
		header.PQ2CT = crypto.EncodePQ2Base64(s.PendingPQ2CT)
	}
	if len(s.PQ2sEncap) > 0 {
		if header.PQ2Alg == "" {
			header.PQ2Alg = crypto.PQ2AlgHQC128V5
		}
		header.PQ2EK = crypto.EncodePQ2Base64(s.PQ2sEncap)
	}
	if s.PendingSPKID != "" {
		header.SPKID = s.PendingSPKID
	}

	s.Ns++
	s.UpdatedAt = clock.Unix()

	// Apply bucket padding before symmetric encryption
	paddedPlaintext, padErr := padding.PadPayload(plaintext)
	if padErr != nil {
		paddedPlaintext = plaintext
	}

	// 2. Encrypt with Message Key via AES-256-GCM
	encB64, err := crypto.EncryptPayloadGCM(mk, paddedPlaintext)
	MemZero(mk)
	if err != nil {
		return nil, "", fmt.Errorf("failed to encrypt ratchet payload: %w", err)
	}

	return header, encB64, nil
}

// RatchetDecrypt decrypts a ciphertext using either an existing skipped key,
// the current receiving chain, or an updated chain following an asymmetric ratchet step.
func (s *Session) RatchetDecrypt(header *RatchetHeader, encB64 string) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if header == nil {
		return nil, errors.New("ratchet header cannot be nil")
	}

	// 1. Check if key was previously skipped (out-of-order delivery)
	skipID := fmt.Sprintf("%s:%d", header.DHPub, header.N)
	if sk, ok := s.MKSkipped[skipID]; ok {
		plaintext, err := crypto.DecryptPayloadGCM(sk.Key, encB64)
		if err != nil {
			return nil, fmt.Errorf("decryption with skipped key failed: %w", err)
		}
		delete(s.MKSkipped, skipID)
		MemZero(sk.Key)
		s.UpdatedAt = clock.Unix()
		return padding.UnpadPayload(plaintext)
	}

	dhrPubBytes, err := hex.DecodeString(header.DHPub)
	if err != nil || len(dhrPubBytes) != 32 {
		return nil, errors.New("invalid DHPub in ratchet header")
	}

	// 2. If remote peer performed a DH ratchet step (sent a message with a new ephemeral DH key)
	isNewDHRatchet := (hex.EncodeToString(s.DHrPub) != header.DHPub)
	if !isNewDHRatchet {
		// Same DH ratchet: verify this is not a duplicate/replayed message that was already consumed
		if header.N < s.Nr {
			return nil, errors.New("duplicate message: ratchet key already consumed")
		}
	}

	// Snapshot session state before mutating chains/keys so that if GCM authentication fails
	// (e.g. out-of-sync packet before self-healing), the session state is rolled back cleanly.
	snap := s.exportLocked()
	oldPQ2sDecap := s.PQ2sDecap

	if isNewDHRatchet {
		// Skip remaining keys in current receiving chain up to header.PN
		if err := s.skipMessageKeys(header.PN); err != nil {
			s.restoreLocked(snap)
			return nil, err
		}

		// Update remote ML-KEM-768 encapsulation key if advertised
		if header.PQEK != "" {
			if ek, err := hex.DecodeString(header.PQEK); err == nil && len(ek) == crypto.PQEncapsulationKeySize768 {
				s.PQrEncap = ek
			}
		}

		// Update remote HQC-128 encapsulation key, or reject downgrade if peer previously negotiated PQ2.
		if header.PQ2EK != "" && crypto.IsSupportedPQ2Alg(header.PQ2Alg) {
			if ek2, err := crypto.DecodePQ2KeyBase64(header.PQ2Alg, header.PQ2EK); err == nil {
				s.PQ2rEncap = ek2
				s.PQ2Alg = header.PQ2Alg
			}
		} else if header.PQ2EK == "" && len(s.PQ2rEncap) > 0 {
			s.restoreLocked(snap)
			return nil, errors.New("PQC anti-downgrade: peer stripped PQ2EK from active triple-hybrid session")
		}

		// Perform receiving DH + PQ ratchet step
		dhSecret, err := crypto.GetSharedSecret(s.DHsPriv, dhrPubBytes)
		if err != nil {
			s.restoreLocked(snap)
			return nil, fmt.Errorf("DH receive step failed: %w", err)
		}

		var pqSecret, pq2Secret []byte
		var recvPQ2Alg string
		if s.PQsDecap != nil {
			if header.PQCT == "" {
				s.restoreLocked(snap)
				return nil, errors.New("PQC anti-downgrade: missing ML-KEM-768 ciphertext in active PQC session")
			}
			ctBytes, err := hex.DecodeString(header.PQCT)
			if err != nil || len(ctBytes) != crypto.PQCiphertextSize768 {
				s.restoreLocked(snap)
				return nil, errors.New("invalid ML-KEM-768 ciphertext in ratchet header")
			}
			pqSecret, err = crypto.DecapsulatePQ(s.PQsDecap, ctBytes)
			if err != nil {
				s.restoreLocked(snap)
				return nil, fmt.Errorf("ML-KEM-768 decapsulation failed: %w", err)
			}
		}
		if header.PQ2CT != "" {
			if !crypto.IsSupportedPQ2Alg(header.PQ2Alg) {
				s.restoreLocked(snap)
				return nil, fmt.Errorf("unsupported secondary PQC algorithm in ratchet header: %q", header.PQ2Alg)
			}
			if s.PQ2sDecap == nil {
				s.restoreLocked(snap)
				return nil, errors.New("received HQC-128 ciphertext without local decapsulation key")
			}
			ct2Bytes, err := crypto.DecodePQ2CiphertextBase64(header.PQ2Alg, header.PQ2CT)
			if err != nil {
				s.restoreLocked(snap)
				return nil, fmt.Errorf("invalid HQC-128 ciphertext in ratchet header: %w", err)
			}
			ss2, err2 := crypto.DecapsulatePQ2(s.PQ2sDecap, header.PQ2Alg, ct2Bytes)
			if err2 != nil {
				s.restoreLocked(snap)
				return nil, fmt.Errorf("HQC-128 decapsulation failed: %w", err2)
			}
			pq2Secret = ss2
			recvPQ2Alg = header.PQ2Alg
		}

		newRK, newCKr, err := KDF_RK_V2(s.RK, dhSecret, pqSecret, pq2Secret, recvPQ2Alg)
		if err != nil {
			s.restoreLocked(snap)
			return nil, err
		}
		s.RK = newRK
		s.CKr = newCKr
		s.DHrPub = dhrPubBytes
		s.PN = s.Ns
		s.Ns = 0
		s.Nr = 0
		s.PendingPQCT = nil
		s.PendingPQ2CT = nil
		s.PendingSPKID = ""

		// Prepare our new ephemeral DH, ML-KEM, and HQC-128 key pairs for our future sending chain
		newDHsPriv, newDHsPub, err := GenerateEphemeralDH()
		if err != nil {
			s.restoreLocked(snap)
			return nil, err
		}
		s.DHsPriv = newDHsPriv
		s.DHsPub = newDHsPub
		if len(s.PQrEncap) == crypto.PQEncapsulationKeySize768 {
			s.PQsDecap, s.PQsEncap, _ = crypto.GeneratePQKeyPair()
			s.PQ2sDecap, s.PQ2sEncap, _ = crypto.GeneratePQ2KeyPair()
		}

		// Perform sending DH + PQ ratchet step to initialize our sending chain
		dhSendSecret, err := crypto.GetSharedSecret(s.DHsPriv, s.DHrPub)
		if err != nil {
			s.restoreLocked(snap)
			return nil, err
		}

		var pqSendSecret, pq2SendSecret []byte
		var sendPQ2Alg string
		if len(s.PQrEncap) == crypto.PQEncapsulationKeySize768 {
			var pqCT []byte
			pqSendSecret, pqCT, _ = crypto.EncapsulatePQ(s.PQrEncap)
			s.PendingPQCT = pqCT

			if crypto.IsSupportedPQ2Alg(s.PQ2Alg) && len(s.PQ2rEncap) == crypto.PQ2EncapsulationKeySize128 {
				if ss2, ct2, err2 := crypto.EncapsulatePQ2(s.PQ2Alg, s.PQ2rEncap); err2 == nil {
					pq2SendSecret = ss2
					s.PendingPQ2CT = ct2
					sendPQ2Alg = s.PQ2Alg
				}
			}
		}

		newRK2, newCKs, err := KDF_RK_V2(s.RK, dhSendSecret, pqSendSecret, pq2SendSecret, sendPQ2Alg)
		if err != nil {
			s.restoreLocked(snap)
			return nil, err
		}
		s.RK = newRK2
		s.CKs = newCKs
	}

	// 3. Skip message keys in the current receiving chain up to header.N
	if err := s.skipMessageKeys(header.N); err != nil {
		s.restoreLocked(snap)
		return nil, err
	}

	// 4. Derive current Message Key
	if len(s.CKr) == 0 {
		s.restoreLocked(snap)
		return nil, errors.New("receiving chain key is nil")
	}
	newCKr, mk, err := KDF_CK(s.CKr)
	if err != nil {
		s.restoreLocked(snap)
		return nil, err
	}
	s.CKr = newCKr
	s.Nr++
	s.UpdatedAt = clock.Unix()

	// 5. Decrypt message payload
	plaintext, err := crypto.DecryptPayloadGCM(mk, encB64)
	MemZero(mk)
	if err != nil {
		s.restoreLocked(snap)
		return nil, fmt.Errorf("decryption failed: %w", err)
	}

	// Zero out rotated-out HQC-128 secret key ONLY after GCM authentication succeeds.
	if isNewDHRatchet && oldPQ2sDecap != nil && oldPQ2sDecap != s.PQ2sDecap {
		oldPQ2sDecap.Destroy()
	}

	return padding.UnpadPayload(plaintext)
}

// skipMessageKeys advances the receiving chain up to untilN, saving intermediate Message Keys in MKSkipped.
func (s *Session) skipMessageKeys(untilN int) error {
	if len(s.CKr) == 0 {
		return nil
	}

	if s.Nr+MaxSkippedKeys < untilN {
		return errors.New("too many skipped message keys (possible replay/DoS)")
	}

	dhrHex := hex.EncodeToString(s.DHrPub)
	now := clock.Unix()

	// Clean expired skipped keys only when the clock is synced and has not just jumped forward
	if clock.IsSynced() && !clock.RecentlyJumpedForward() {
		for k, v := range s.MKSkipped {
			if now-v.CreatedAt > int64(SkippedKeyTTL.Seconds()) {
				MemZero(v.Key)
				delete(s.MKSkipped, k)
			}
		}
	}

	for s.Nr < untilN {
		newCKr, mk, err := KDF_CK(s.CKr)
		if err != nil {
			return err
		}
		s.CKr = newCKr
		keyID := fmt.Sprintf("%s:%d", dhrHex, s.Nr)
		s.MKSkipped[keyID] = SkippedKey{
			Key:       mk,
			CreatedAt: now,
		}
		s.Nr++
	}

	return nil
}

func (s *Session) exportLocked() *SessionExport {
	var pqsDecapHex string
	if s.PQsDecap != nil {
		pqsDecapHex = hex.EncodeToString(s.PQsDecap.Bytes())
	}

	var pq2sSeedB64 string
	if s.PQ2sDecap != nil {
		pq2sSeedB64 = crypto.EncodePQ2Base64(s.PQ2sDecap.Seed())
	}

	export := &SessionExport{
		PeerPK:       s.PeerPK,
		DHsPriv:      hex.EncodeToString(s.DHsPriv),
		DHsPub:       hex.EncodeToString(s.DHsPub),
		DHrPub:       hex.EncodeToString(s.DHrPub),
		PQsDecap:     pqsDecapHex,
		PQrEncap:     hex.EncodeToString(s.PQrEncap),
		PendingPQCT:  hex.EncodeToString(s.PendingPQCT),
		PQ2Alg:       s.PQ2Alg,
		PQ2sSeed:     pq2sSeedB64,
		PQ2rEncap:    crypto.EncodePQ2Base64(s.PQ2rEncap),
		PendingPQ2CT: crypto.EncodePQ2Base64(s.PendingPQ2CT),
		PendingSPKID: s.PendingSPKID,
		RK:           hex.EncodeToString(s.RK),
		CKs:          hex.EncodeToString(s.CKs),
		CKr:          hex.EncodeToString(s.CKr),
		Ns:           s.Ns,
		Nr:           s.Nr,
		PN:           s.PN,
		SkippedKeys:  make(map[string]SkippedKey),
		CreatedAt:    s.CreatedAt,
		UpdatedAt:    s.UpdatedAt,
	}

	for k, v := range s.MKSkipped {
		export.SkippedKeys[k] = SkippedKey{
			Key:       append([]byte{}, v.Key...),
			CreatedAt: v.CreatedAt,
		}
	}

	return export
}

func (s *Session) restoreLocked(exp *SessionExport) {
	if exp == nil {
		return
	}
	restored, err := Import(exp)
	if err != nil || restored == nil {
		return
	}
	s.PeerPK = restored.PeerPK
	s.DHsPriv = restored.DHsPriv
	s.DHsPub = restored.DHsPub
	s.DHrPub = restored.DHrPub
	s.PQsDecap = restored.PQsDecap
	s.PQsEncap = restored.PQsEncap
	s.PQrEncap = restored.PQrEncap
	s.PendingPQCT = restored.PendingPQCT
	s.PQ2Alg = restored.PQ2Alg
	s.PQ2sDecap = restored.PQ2sDecap
	s.PQ2sEncap = restored.PQ2sEncap
	s.PQ2rEncap = restored.PQ2rEncap
	s.PendingPQ2CT = restored.PendingPQ2CT
	s.PendingSPKID = restored.PendingSPKID
	s.RK = restored.RK
	s.CKs = restored.CKs
	s.CKr = restored.CKr
	s.Ns = restored.Ns
	s.Nr = restored.Nr
	s.PN = restored.PN
	s.MKSkipped = restored.MKSkipped
	s.CreatedAt = restored.CreatedAt
	s.UpdatedAt = restored.UpdatedAt
}

// Export serializes the session state for SQLite persistence.
func (s *Session) Export() (*SessionExport, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.exportLocked(), nil
}

// Import restores a session from an exported state.
func Import(exp *SessionExport) (*Session, error) {
	if exp == nil {
		return nil, errors.New("exported state is nil")
	}

	dhsPriv, _ := hex.DecodeString(exp.DHsPriv)
	dhsPub, _ := hex.DecodeString(exp.DHsPub)
	dhrPub, _ := hex.DecodeString(exp.DHrPub)
	rk, _ := hex.DecodeString(exp.RK)
	cks, _ := hex.DecodeString(exp.CKs)
	if len(cks) == 0 {
		cks = nil
	}
	ckr, _ := hex.DecodeString(exp.CKr)
	if len(ckr) == 0 {
		ckr = nil
	}
	pqrEncap, _ := hex.DecodeString(exp.PQrEncap)

	var pendingPQCT []byte
	if exp.PendingPQCT != "" {
		pendingPQCT, _ = hex.DecodeString(exp.PendingPQCT)
	}

	var pqsDecap *mlkem.DecapsulationKey768
	var pqsEncap []byte
	if exp.PQsDecap != "" {
		if b, err := hex.DecodeString(exp.PQsDecap); err == nil && len(b) > 0 {
			if dk, err := mlkem.NewDecapsulationKey768(b); err == nil {
				pqsDecap = dk
				pqsEncap = dk.EncapsulationKey().Bytes()
			}
		}
	}

	var pq2sDecap *crypto.PQ2DecapsulationKey
	var pq2sEncap []byte
	if exp.PQ2sSeed != "" {
		if seed, err := base64.StdEncoding.DecodeString(exp.PQ2sSeed); err == nil && len(seed) == crypto.PQ2SeedSize128 {
			if dk2, ek2, err := crypto.NewPQ2DecapsulationKeyFromSeed(seed); err == nil {
				pq2sDecap = dk2
				pq2sEncap = ek2
			}
		}
	}

	var pq2rEncap []byte
	pq2Alg := exp.PQ2Alg
	if exp.PQ2rEncap != "" && crypto.IsSupportedPQ2Alg(pq2Alg) {
		if ek2, err := crypto.DecodePQ2KeyBase64(pq2Alg, exp.PQ2rEncap); err == nil {
			pq2rEncap = ek2
		}
	}

	var pendingPQ2CT []byte
	if exp.PendingPQ2CT != "" {
		algForCT := pq2Alg
		if algForCT == "" {
			algForCT = crypto.PQ2AlgHQC128V5
		}
		if ct2, err := crypto.DecodePQ2CiphertextBase64(algForCT, exp.PendingPQ2CT); err == nil {
			pendingPQ2CT = ct2
		}
	}

	createdAt := exp.CreatedAt
	if createdAt == 0 {
		createdAt = exp.UpdatedAt
	}

	s := &Session{
		PeerPK:       exp.PeerPK,
		DHsPriv:      dhsPriv,
		DHsPub:       dhsPub,
		DHrPub:       dhrPub,
		PQsDecap:     pqsDecap,
		PQsEncap:     pqsEncap,
		PQrEncap:     pqrEncap,
		PendingPQCT:  pendingPQCT,
		PQ2Alg:       pq2Alg,
		PQ2sDecap:    pq2sDecap,
		PQ2sEncap:    pq2sEncap,
		PQ2rEncap:    pq2rEncap,
		PendingPQ2CT: pendingPQ2CT,
		PendingSPKID: exp.PendingSPKID,
		RK:           rk,
		CKs:          cks,
		CKr:          ckr,
		Ns:           exp.Ns,
		Nr:           exp.Nr,
		PN:           exp.PN,
		MKSkipped:    exp.SkippedKeys,
		CreatedAt:    createdAt,
		UpdatedAt:    exp.UpdatedAt,
	}

	if s.MKSkipped == nil {
		s.MKSkipped = make(map[string]SkippedKey)
	}

	return s, nil
}
