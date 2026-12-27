package padding

import (
	"crypto/rand"
	"encoding/binary"
	"errors"
	"io"
)

// Magic byte identifying a padded payload envelope
const (
	PaddingMagicByte byte = 0x50 // 'P'
	HeaderSize            = 5    // 1 byte magic + 4 bytes big-endian length
)

// Standard bucket sizes for traffic analysis resistance
var DefaultBuckets = []int{
	512,
	1024,
	2048,
	4096,
	8192,
	16384,
	24576,
	32768,
}

const LargeBucketStep = 2048 // 2 KB step for payloads exceeding 16 KB

// TargetBucketSize returns the target padded size for a payload of the given length.
func TargetBucketSize(payloadLen int) int {
	needed := payloadLen + HeaderSize
	if needed > 16384 {
		remainder := needed % LargeBucketStep
		if remainder == 0 {
			return needed
		}
		return needed + (LargeBucketStep - remainder)
	}
	for _, b := range DefaultBuckets {
		if needed <= b {
			return b
		}
	}
	return needed
}

// PadPayload wraps data in a length-prefixed envelope and pads it to the nearest
// bucket size using cryptographically secure random bytes.
func PadPayload(data []byte) ([]byte, error) {
	origLen := len(data)
	targetSize := TargetBucketSize(origLen)

	padded := make([]byte, targetSize)
	padded[0] = PaddingMagicByte
	binary.BigEndian.PutUint32(padded[1:5], uint32(origLen))
	copy(padded[HeaderSize:HeaderSize+origLen], data)

	// Fill remainder with random bytes to prevent size/entropy analysis
	padLen := targetSize - (HeaderSize + origLen)
	if padLen > 0 {
		if _, err := io.ReadFull(rand.Reader, padded[HeaderSize+origLen:]); err != nil {
			return nil, err
		}
	}

	return padded, nil
}

// IsPadded checks if the given buffer starts with a valid padding envelope
// and has consistent length bounds.
func IsPadded(data []byte) bool {
	if len(data) < HeaderSize {
		return false
	}
	if data[0] != PaddingMagicByte {
		return false
	}
	origLen := int(binary.BigEndian.Uint32(data[1:5]))
	if origLen < 0 || origLen > len(data)-HeaderSize {
		return false
	}
	// Check if the total length matches a recognized bucket size or large step
	target := TargetBucketSize(origLen)
	return len(data) == target
}

// UnpadPayload extracts the original payload from a padded envelope.
// If the buffer does not have a valid padding envelope (e.g. legacy unpadded message),
// it returns data as-is without error for graceful backwards compatibility.
func UnpadPayload(data []byte) ([]byte, error) {
	if len(data) < HeaderSize {
		return data, nil
	}
	if data[0] != PaddingMagicByte {
		return data, nil
	}
	origLen := int(binary.BigEndian.Uint32(data[1:5]))
	if origLen < 0 || origLen > len(data)-HeaderSize {
		// Not a valid padding envelope, treat as raw data
		return data, nil
	}

	// Verify matching bucket size to ensure integrity
	if len(data) != TargetBucketSize(origLen) {
		// If size doesn't match standard bucket, still extract if bounds valid
		return data[HeaderSize : HeaderSize+origLen], nil
	}

	return data[HeaderSize : HeaderSize+origLen], nil
}

// UnpadPayloadStrict extracts the original payload but returns an error
// if the padding format is invalid.
func UnpadPayloadStrict(data []byte) ([]byte, error) {
	if len(data) < HeaderSize {
		return nil, errors.New("data too short for padding envelope")
	}
	if data[0] != PaddingMagicByte {
		return nil, errors.New("invalid padding magic byte")
	}
	origLen := int(binary.BigEndian.Uint32(data[1:5]))
	if origLen < 0 || origLen > len(data)-HeaderSize {
		return nil, errors.New("invalid payload length in padding envelope")
	}
	return data[HeaderSize : HeaderSize+origLen], nil
}
