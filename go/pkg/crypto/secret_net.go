package crypto

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"strings"
)

const (
	// SecretNetworkEncPrefix identifies AES-256-GCM payloads encrypted with a secret network key.
	SecretNetworkEncPrefix = "voq-secnet-v1:"
	secretNetEncDomain     = "voq-secret-net-enc-v1:"
	secretNetRouteDomain   = "voq-secret-net-route-v1:"
)

// DeriveSecretNetworkKey derives a 32-byte AES-256 symmetric key from a secret network key.
func DeriveSecretNetworkKey(networkKey string) ([32]byte, error) {
	clean := strings.ToLower(strings.TrimSpace(networkKey))
	if clean == "" {
		return [32]byte{}, errors.New("empty secret network key")
	}
	return sha256.Sum256([]byte(secretNetEncDomain + clean)), nil
}

// SecretNetworkRoutingTag returns a non-reversible 64-char hex routing tag derived from
// a secret network key. Publishing this tag on public Nostr relays allows members holding
// networkKey to subscribe and fetch events without exposing networkKey itself.
func SecretNetworkRoutingTag(networkKey string) string {
	clean := strings.ToLower(strings.TrimSpace(networkKey))
	if clean == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(secretNetRouteDomain + clean))
	return hex.EncodeToString(sum[:])
}

// IsSecretNetworkEncryptedPayload reports whether content is a voq-secnet-v1 encrypted envelope.
func IsSecretNetworkEncryptedPayload(content string) bool {
	return strings.HasPrefix(strings.TrimSpace(content), SecretNetworkEncPrefix)
}

// EncryptSecretNetworkPayload encrypts plaintext with AES-256-GCM using the key derived
// from networkKey and returns a "voq-secnet-v1:<base64(nonce||ciphertext)>" string.
func EncryptSecretNetworkPayload(networkKey string, plaintext []byte) (string, error) {
	key, err := DeriveSecretNetworkKey(networkKey)
	if err != nil {
		return "", err
	}
	block, err := aes.NewCipher(key[:])
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return "", err
	}
	sealed := gcm.Seal(nonce, nonce, plaintext, []byte(SecretNetworkEncPrefix))
	return SecretNetworkEncPrefix + base64.StdEncoding.EncodeToString(sealed), nil
}

// DecryptSecretNetworkPayload authenticates and decrypts a "voq-secnet-v1:..." envelope
// using the key derived from networkKey. Returns an error if the key is wrong or tampered.
func DecryptSecretNetworkPayload(networkKey string, encoded string) ([]byte, error) {
	trimmed := strings.TrimSpace(encoded)
	if !strings.HasPrefix(trimmed, SecretNetworkEncPrefix) {
		return nil, errors.New("not a secret-network encrypted payload")
	}
	key, err := DeriveSecretNetworkKey(networkKey)
	if err != nil {
		return nil, err
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(trimmed, SecretNetworkEncPrefix))
	if err != nil {
		return nil, fmt.Errorf("invalid base64 payload: %w", err)
	}
	block, err := aes.NewCipher(key[:])
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	ns := gcm.NonceSize()
	if len(raw) < ns+gcm.Overhead() {
		return nil, errors.New("ciphertext too short")
	}
	plaintext, err := gcm.Open(nil, raw[:ns], raw[ns:], []byte(SecretNetworkEncPrefix))
	if err != nil {
		return nil, fmt.Errorf("secret-network decryption failed: %w", err)
	}
	return plaintext, nil
}
