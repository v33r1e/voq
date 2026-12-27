package crypto

import (
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
)

const charset = "qpzry9x8gf2tvdw0s3jn54khce6mua7l"

var gen = []int{0x3b6a57b2, 0x26508e6d, 0x1ea119fa, 0x3d4233dd, 0x2a1462b3}

func polymod(values []int) int {
	chk := 1
	for _, v := range values {
		b := chk >> 25
		chk = (chk&0x1ffffff)<<5 ^ v
		for i := 0; i < 5; i++ {
			if (b>>i)&1 == 1 {
				chk ^= gen[i]
			}
		}
	}
	return chk
}

func hrpExpand(hrp string) []int {
	res := make([]int, 0, len(hrp)*2+1)
	for _, c := range hrp {
		res = append(res, int(c)>>5)
	}
	res = append(res, 0)
	for _, c := range hrp {
		res = append(res, int(c)&31)
	}
	return res
}

func createChecksum(hrp string, data []int) []int {
	values := append(hrpExpand(hrp), data...)
	values = append(values, []int{0, 0, 0, 0, 0, 0}...)
	mod := polymod(values) ^ 1
	ret := make([]int, 6)
	for i := 0; i < 6; i++ {
		ret[i] = (mod >> (5 * (5 - i))) & 31
	}
	return ret
}

func verifyChecksum(hrp string, data []int) bool {
	return polymod(append(hrpExpand(hrp), data...)) == 1
}

func convertBits(data []byte, frombits, tobits int, pad bool) ([]int, error) {
	acc := 0
	bits := 0
	ret := make([]int, 0)
	maxv := (1 << tobits) - 1
	maxAcc := (1 << (frombits + tobits - 1)) - 1

	for _, value := range data {
		v := int(value)
		if v < 0 || (v>>frombits) != 0 {
			return nil, errors.New("invalid bit conversion input")
		}
		acc = ((acc << frombits) | v) & maxAcc
		bits += frombits
		for bits >= tobits {
			bits -= tobits
			ret = append(ret, (acc>>bits)&maxv)
		}
	}
	if pad {
		if bits > 0 {
			ret = append(ret, (acc<<(tobits-bits))&maxv)
		}
	} else if bits >= frombits || ((acc<<(tobits-bits))&maxv) != 0 {
		return nil, errors.New("invalid padding in bit conversion")
	}
	return ret, nil
}

func convertBitsToIntsToBytes(data []int, frombits, tobits int, pad bool) ([]byte, error) {
	acc := 0
	bits := 0
	ret := make([]byte, 0)
	maxv := (1 << tobits) - 1
	maxAcc := (1 << (frombits + tobits - 1)) - 1

	for _, value := range data {
		if value < 0 || (value>>frombits) != 0 {
			return nil, errors.New("invalid bit conversion input")
		}
		acc = ((acc << frombits) | value) & maxAcc
		bits += frombits
		for bits >= tobits {
			bits -= tobits
			ret = append(ret, byte((acc>>bits)&maxv))
		}
	}
	if pad {
		if bits > 0 {
			ret = append(ret, byte((acc<<(tobits-bits))&maxv))
		}
	} else if bits >= frombits || ((acc<<(tobits-bits))&maxv) != 0 {
		return nil, errors.New("invalid padding in bit conversion")
	}
	return ret, nil
}

func Bech32Encode(hrp string, data []byte) (string, error) {
	fiveBits, err := convertBits(data, 8, 5, true)
	if err != nil {
		return "", err
	}
	combined := append(fiveBits, createChecksum(hrp, fiveBits)...)
	var sb strings.Builder
	sb.WriteString(hrp)
	sb.WriteString("1")
	for _, b := range combined {
		sb.WriteByte(charset[b])
	}
	return sb.String(), nil
}

func Bech32Decode(bech string) (string, []byte, error) {
	if len(bech) < 8 || len(bech) > 1000 {
		return "", nil, errors.New("invalid bech32 string length")
	}
	bech = strings.ToLower(bech)
	pos := strings.LastIndex(bech, "1")
	if pos < 1 || pos+7 > len(bech) {
		return "", nil, errors.New("missing separator '1'")
	}
	hrp := bech[:pos]
	dataStr := bech[pos+1:]
	data := make([]int, len(dataStr))
	for i, c := range dataStr {
		idx := strings.IndexRune(charset, c)
		if idx == -1 {
			return "", nil, fmt.Errorf("invalid character %c in bech32 payload", c)
		}
		data[i] = idx
	}
	if !verifyChecksum(hrp, data) {
		return "", nil, errors.New("invalid bech32 checksum")
	}
	payloadInts := data[:len(data)-6]
	decodedBytes, err := convertBitsToIntsToBytes(payloadInts, 5, 8, false)
	if err != nil {
		return "", nil, err
	}
	return hrp, decodedBytes, nil
}

func GetNpub(pubKeyBytes []byte) string {
	encoded, err := Bech32Encode("npub", pubKeyBytes)
	if err != nil {
		return hex.EncodeToString(pubKeyBytes)
	}
	return encoded
}

// HexToNpub encodes a 64-hex Nostr public key into npub1... format.
func HexToNpub(hexKey string) (string, error) {
	clean := strings.ToLower(strings.TrimSpace(hexKey))
	bytes, err := hex.DecodeString(clean)
	if err != nil || len(bytes) != 32 {
		return "", errors.New("invalid hex pubkey")
	}
	return GetNpub(bytes), nil
}

func GetNsec(privKeyBytes []byte) string {
	encoded, err := Bech32Encode("nsec", privKeyBytes)
	if err != nil {
		return hex.EncodeToString(privKeyBytes)
	}
	return encoded
}

func ParseNostrAddress(input string) (string, error) {
	input = strings.TrimSpace(input)
	cleanLower := strings.ToLower(input)
	for _, pfx := range []string{"ngold://", "ngold:", "nostr://", "nostr:", "web+nostr://", "web+nostr:"} {
		if strings.HasPrefix(cleanLower, pfx) {
			input = strings.TrimSpace(input[len(pfx):])
			cleanLower = strings.ToLower(input)
			break
		}
	}
	if strings.HasPrefix(cleanLower, "npub1") || strings.HasPrefix(cleanLower, "nsec1") {
		hrp, data, err := Bech32Decode(input)
		if err != nil {
			return "", err
		}
		if (hrp == "npub" || hrp == "nsec") && len(data) == 32 {
			return hex.EncodeToString(data), nil
		}
		return "", fmt.Errorf("unsupported hrp '%s' or invalid byte length", hrp)
	}
	clean := strings.ToLower(input)
	if strings.HasPrefix(clean, "0x") && len(clean) == 66 {
		clean = clean[2:]
	}
	if len(clean) == 64 {
		_, err := hex.DecodeString(clean)
		if err == nil {
			return clean, nil
		}
	}
	return "", errors.New("invalid Nostr address (must be npub1... or 64-char hex key)")
}

// ParsePrivateKey decodes a private key from nsec1... (bech32) or 64-character hex into 32 raw bytes.
func ParsePrivateKey(input string) ([]byte, error) {
	input = strings.TrimSpace(input)
	cleanLower := strings.ToLower(input)
	for _, pfx := range []string{"ngold://", "ngold:", "nostr://", "nostr:", "web+nostr://", "web+nostr:"} {
		if strings.HasPrefix(cleanLower, pfx) {
			input = strings.TrimSpace(input[len(pfx):])
			cleanLower = strings.ToLower(input)
			break
		}
	}
	if strings.HasPrefix(cleanLower, "nsec1") {
		hrp, data, err := Bech32Decode(input)
		if err != nil {
			return nil, err
		}
		if hrp == "nsec" && len(data) == 32 {
			return data, nil
		}
		return nil, fmt.Errorf("unsupported hrp '%s' or invalid byte length", hrp)
	}
	if len(cleanLower) == 64 {
		bytes, err := hex.DecodeString(cleanLower)
		if err == nil && len(bytes) == 32 {
			return bytes, nil
		}
	}
	return nil, errors.New("private key must be in nsec1... format or 64-char hex")
}

