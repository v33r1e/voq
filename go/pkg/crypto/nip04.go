package crypto

import (
	"crypto/hkdf"
	"crypto/sha256"
	"errors"

	"github.com/btcsuite/btcd/btcec/v2"
	"github.com/btcsuite/btcd/btcec/v2/schnorr"
)

const (
	// DefaultAEADDomain is the HKDF domain separation context for peer-to-peer AEAD encryption.
	DefaultAEADDomain = "nostr-golded-aead-v1"
	// NIP59SealAEADDomain is the HKDF domain separation context for classic NIP-59 Seal (Kind 13).
	NIP59SealAEADDomain = "nostr-nip59-seal-aead-v1"
	// NIP59OuterAEADDomain is the HKDF domain separation context for classic NIP-59 GiftWrap (Kind 1059/20004).
	NIP59OuterAEADDomain = "nostr-nip59-outer-aead-v1"
)

func GetSharedSecret(privKeyBytes []byte, pubKeyXBytes []byte) ([]byte, error) {
	if len(privKeyBytes) != 32 || len(pubKeyXBytes) != 32 {
		return nil, errors.New("privKey and pubKeyX must be 32 bytes")
	}
	parsedPub, err := schnorr.ParsePubKey(pubKeyXBytes)
	if err != nil {
		return nil, err
	}
	priv, _ := btcec.PrivKeyFromBytes(privKeyBytes)
	shared := btcec.GenerateSharedSecret(priv, parsedPub)
	return shared[:32], nil
}

func deriveAEADKey(privKeyBytes, peerPubKeyBytes []byte, domain string) ([]byte, error) {
	sharedSecret, err := GetSharedSecret(privKeyBytes, peerPubKeyBytes)
	if err != nil {
		return nil, err
	}
	if domain == "" {
		domain = DefaultAEADDomain
	}
	return hkdf.Key(sha256.New, sharedSecret, nil, domain, 32)
}

// AEADEncrypt encrypts plaintext using secp256k1 ECDH, HKDF-SHA256 key derivation
// with domain separation, and AES-256-GCM (random 12-byte nonce).
func AEADEncrypt(privKeyBytes []byte, recipientPubKeyBytes []byte, plaintext string, domain string) (string, error) {
	symKey, err := deriveAEADKey(privKeyBytes, recipientPubKeyBytes, domain)
	if err != nil {
		return "", err
	}
	return EncryptPayloadGCM(symKey, []byte(plaintext))
}

// AEADDecrypt decrypts and authenticates an AEADEncrypt payload.
func AEADDecrypt(privKeyBytes []byte, senderPubKeyBytes []byte, encText string, domain string) (string, error) {
	symKey, err := deriveAEADKey(privKeyBytes, senderPubKeyBytes, domain)
	if err != nil {
		return "[Decryption error]", err
	}
	pt, err := DecryptPayloadGCM(symKey, encText)
	if err != nil {
		return "[Decryption error]", err
	}
	return string(pt), nil
}
