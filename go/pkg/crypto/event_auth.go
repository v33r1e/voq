package crypto

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"

	"nostr_bbs/pkg/models"
)

const (
	// MaxEventTagCount bounds the number of tags accepted on an incoming Nostr event
	// to prevent CPU/RAM spikes during canonical JSON serialization before verification.
	MaxEventTagCount = 4096

	// MaxEventContentBytes bounds the maximum raw content size of an incoming Nostr event (1 MiB).
	MaxEventContentBytes = 1024 * 1024
)

var (
	ErrNilEvent            = errors.New("nil nostr event")
	ErrInvalidEventField   = errors.New("invalid nostr event field length or encoding")
	ErrEventTooManyTags    = errors.New("nostr event exceeds maximum tag count")
	ErrEventContentTooBig  = errors.New("nostr event content exceeds maximum size")
	ErrEventIDMismatch     = errors.New("nostr event ID does not match canonical hash")
	ErrInvalidEventSig     = errors.New("invalid nostr event Schnorr signature")
)

// VerifyNostrEvent validates field bounds, canonical event ID, and BIP-340 Schnorr signature
// for an incoming Nostr event before any persistence or subsystem side effects.
func VerifyNostrEvent(ev *models.Event) error {
	if ev == nil {
		return ErrNilEvent
	}
	if len(ev.ID) != 64 || len(ev.PubKey) != 64 || len(ev.Sig) != 128 {
		return ErrInvalidEventField
	}
	if len(ev.Content) > MaxEventContentBytes {
		return ErrEventContentTooBig
	}
	if len(ev.Tags) > MaxEventTagCount {
		return ErrEventTooManyTags
	}

	idBytes, err := hex.DecodeString(ev.ID)
	if err != nil || len(idBytes) != 32 {
		return ErrInvalidEventField
	}
	pubBytes, err := hex.DecodeString(ev.PubKey)
	if err != nil || len(pubBytes) != 32 {
		return ErrInvalidEventField
	}
	sigBytes, err := hex.DecodeString(ev.Sig)
	if err != nil || len(sigBytes) != 64 {
		return ErrInvalidEventField
	}

	expectedID := ev.ComputeID()
	if ev.ID != expectedID {
		return ErrEventIDMismatch
	}
	if !SchnorrVerify(idBytes, pubBytes, sigBytes) {
		return ErrInvalidEventSig
	}
	return nil
}

// SignNostrEvent populates PubKey, canonical ID, and BIP-340 Schnorr Sig on ev using privKey.
func SignNostrEvent(ev *models.Event, privKey []byte) error {
	if ev == nil {
		return ErrNilEvent
	}
	if len(privKey) != 32 {
		return errors.New("private key must be 32 bytes")
	}
	pubBytes, err := PubKeyGen(privKey)
	if err != nil {
		return fmt.Errorf("derive pubkey: %w", err)
	}
	ev.PubKey = hex.EncodeToString(pubBytes)
	ev.ID = ev.ComputeID()
	idBytes, err := hex.DecodeString(ev.ID)
	if err != nil || len(idBytes) != 32 {
		return errors.New("computed invalid event ID")
	}
	sigBytes, err := SchnorrSign(idBytes, privKey, nil)
	if err != nil {
		return fmt.Errorf("sign event: %w", err)
	}
	ev.Sig = hex.EncodeToString(sigBytes)
	return nil
}

// DeriveDeterministicTestKeypair derives a valid secp256k1 private key and x-only pubkey hex
// from an arbitrary seed string. Intended for deterministic test fixtures only.
func DeriveDeterministicTestKeypair(seed string) (privKey []byte, pubKeyHex string) {
	sum := sha256.Sum256([]byte("nostr-test-keypair:" + seed))
	priv := sum[:]
	pub, err := PubKeyGen(priv)
	if err != nil {
		// Fallback in the astronomically unlikely case sha256 == 0 or >= N
		sum = sha256.Sum256(append([]byte("fallback:"), sum[:]...))
		priv = sum[:]
		pub, _ = PubKeyGen(priv)
	}
	return append([]byte(nil), priv...), hex.EncodeToString(pub)
}

// MustSignEventForTest signs ev with privKey (or derives a deterministic key from seed if privKey is nil)
// and panics on failure. Intended for concise test fixtures.
func MustSignEventForTest(ev *models.Event, privKey []byte) *models.Event {
	if len(privKey) == 0 {
		privKey, _ = DeriveDeterministicTestKeypair("default-test-signer")
	}
	if err := SignNostrEvent(ev, privKey); err != nil {
		panic("MustSignEventForTest: " + err.Error())
	}
	return ev
}
