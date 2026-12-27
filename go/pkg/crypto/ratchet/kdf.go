package ratchet

import (
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/sha256"
	"errors"
)

const (
	HKDFInfoRootKey         = "nostr-double-ratchet-rk-v1"
	HKDFInfoRootKeyV2Prefix = "nostr-double-ratchet-rk-v2|"
	HMACInfoChainKey        = "nostr-double-ratchet-ck-v1"
	HMACInfoMsgKey          = "nostr-double-ratchet-mk-v1"
)

// MemZero overwrites a byte slice with zeros to prevent sensitive keys from lingering in memory.
func MemZero(b []byte) {
	for i := range b {
		b[i] = 0
	}
}

// KDF_RK advances the Root Key (RK) using a new Diffie-Hellman secret and an optional
// ML-KEM-768 post-quantum secret. It produces a 32-byte new Root Key and a 32-byte Chain Key.
func KDF_RK(rk []byte, dhSecret []byte, pqSecret []byte) (newRK []byte, newCK []byte, err error) {
	if len(rk) != 32 {
		return nil, nil, errors.New("root key must be 32 bytes")
	}
	if len(dhSecret) == 0 {
		return nil, nil, errors.New("DH secret cannot be empty")
	}

	ikm := make([]byte, 0, len(dhSecret)+len(pqSecret))
	ikm = append(ikm, dhSecret...)
	if len(pqSecret) > 0 {
		ikm = append(ikm, pqSecret...)
	}

	out, err := hkdf.Key(sha256.New, ikm, rk, HKDFInfoRootKey, 64)
	MemZero(ikm)
	if err != nil {
		return nil, nil, err
	}

	newRK = make([]byte, 32)
	newCK = make([]byte, 32)
	copy(newRK, out[:32])
	copy(newCK, out[32:])

	MemZero(out)
	return newRK, newCK, nil
}

// KDF_RK_V2 advances the Root Key (RK) using secp256k1 DH, ML-KEM-768, and a secondary
// post-quantum KEM secret (e.g. HQC-128), keeping RK as HKDF salt and binding pq2Alg in info.
// If pq2Secret or pq2Alg is empty, it delegates to v1 KDF_RK for backward compatibility.
func KDF_RK_V2(rk, dhSecret, pq1Secret, pq2Secret []byte, pq2Alg string) (newRK []byte, newCK []byte, err error) {
	if len(pq2Secret) == 0 || pq2Alg == "" {
		return KDF_RK(rk, dhSecret, pq1Secret)
	}
	if len(rk) != 32 {
		return nil, nil, errors.New("root key must be 32 bytes")
	}
	if len(dhSecret) == 0 {
		return nil, nil, errors.New("DH secret cannot be empty")
	}

	ikm := make([]byte, 0, len(dhSecret)+len(pq1Secret)+len(pq2Secret))
	ikm = append(ikm, dhSecret...)
	if len(pq1Secret) > 0 {
		ikm = append(ikm, pq1Secret...)
	}
	ikm = append(ikm, pq2Secret...)

	out, err := hkdf.Key(sha256.New, ikm, rk, HKDFInfoRootKeyV2Prefix+pq2Alg, 64)
	MemZero(ikm)
	if err != nil {
		return nil, nil, err
	}

	newRK = make([]byte, 32)
	newCK = make([]byte, 32)
	copy(newRK, out[:32])
	copy(newCK, out[32:])

	MemZero(out)
	return newRK, newCK, nil
}

// KDF_CK advances the symmetric Chain Key (CK) to produce a 32-byte Message Key (MK)
// for one-time message encryption and the next 32-byte Chain Key.
func KDF_CK(ck []byte) (newCK []byte, messageKey []byte, err error) {
	if len(ck) != 32 {
		return nil, nil, errors.New("chain key must be 32 bytes")
	}

	// Derive Message Key: HMAC(ck, "nostr-double-ratchet-mk-v1")
	hMK := hmac.New(sha256.New, ck)
	hMK.Write([]byte(HMACInfoMsgKey))
	messageKey = hMK.Sum(nil)

	// Derive Next Chain Key: HMAC(ck, "nostr-double-ratchet-ck-v1")
	hCK := hmac.New(sha256.New, ck)
	hCK.Write([]byte(HMACInfoChainKey))
	newCK = hCK.Sum(nil)

	return newCK, messageKey, nil
}
