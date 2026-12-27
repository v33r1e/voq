package media

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"strings"

	"golang.org/x/crypto/chacha20poly1305"
)

const (
	MinBurnTTLSeconds     = 1
	MaxBurnTTLSeconds     = 300
	DefaultBurnTTLSeconds = 10
	burnAADPrefix         = "voq-burn-v1:"
)

// BurnImageBundle holds an encrypted burn-after-unblur raster image and its irreversible blur preview.
type BurnImageBundle struct {
	BurnID           string `json:"burn_id"`
	TTLSeconds       int    `json:"ttl_seconds"`
	MimeType         string `json:"mime_type"`
	KeyB64           string `json:"key_b64"`
	NonceB64         string `json:"nonce_b64"`
	CiphertextSHA256 string `json:"ciphertext_sha256"`
	ThumbBlurB64     string `json:"thumb_blur_b64"`
	CipherB64        string `json:"cipher_b64"`
}

// ValidateBurnTTL enforces the allowed burn-after-unblur countdown range (1..300 seconds).
func ValidateBurnTTL(seconds int) (int, error) {
	if seconds < MinBurnTTLSeconds || seconds > MaxBurnTTLSeconds {
		return 0, fmt.Errorf("burn timer must be between %d and %d seconds", MinBurnTTLSeconds, MaxBurnTTLSeconds)
	}
	return seconds, nil
}

// GenerateIrreversibleBlurThumb creates a tiny 36x36 box-blurred JPEG data URL preview
// from which the original image content cannot be mathematically reconstructed, while still
// showing recognizable color tones behind the View button.
func GenerateIrreversibleBlurThumb(preparedRaster []byte) string {
	img, _, err := image.Decode(bytes.NewReader(preparedRaster))
	if err != nil {
		return ""
	}
	tiny := downscaleBilinear(img, 36, 36)
	blurred := boxBlurRGBA(tiny, 2)
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, blurred, &jpeg.Options{Quality: 45}); err != nil {
		return ""
	}
	return "data:image/jpeg;base64," + base64.StdEncoding.EncodeToString(buf.Bytes())
}

func boxBlurRGBA(src *image.RGBA, radius int) *image.RGBA {
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			var sr, sg, sb, count uint32
			for dy := -radius; dy <= radius; dy++ {
				ny := y + dy
				if ny < 0 || ny >= h {
					continue
				}
				for dx := -radius; dx <= radius; dx++ {
					nx := x + dx
					if nx < 0 || nx >= w {
						continue
					}
					c := src.RGBAAt(nx, ny)
					sr += uint32(c.R)
					sg += uint32(c.G)
					sb += uint32(c.B)
					count++
				}
			}
			if count == 0 {
				count = 1
			}
			dst.SetRGBA(x, y, color.RGBA{
				R: uint8(sr / count),
				G: uint8(sg / count),
				B: uint8(sb / count),
				A: 255,
			})
		}
	}
	return dst
}

// EncryptBurnImage sanitizes/compresses a raster image, generates an irreversible blur preview,
// encrypts the plaintext in RAM with a fresh per-image ChaCha20-Poly1305 key, and zeroes key/plaintext buffers.
func EncryptBurnImage(raw []byte, ttlSeconds int) (*BurnImageBundle, error) {
	ttl, err := ValidateBurnTTL(ttlSeconds)
	if err != nil {
		return nil, err
	}
	if len(raw) == 0 {
		return nil, errors.New("empty image payload")
	}

	// Sanitize (allowlist PNG/JPEG/GIF/WebP, reject SVG, strip EXIF) and adaptively compress for inline E2E transport.
	prepared, mimeType, _, _, err := PrepareOutboundImage(raw, OutboundImageOptions{
		MaxDimension:   1280,
		TargetMaxBytes: 24 * 1024,
		JPEGQuality:    78,
	})
	if err != nil {
		return nil, err
	}
	defer clear(prepared)

	thumbBlur := GenerateIrreversibleBlurThumb(prepared)

	var idBytes [16]byte
	if _, err := rand.Read(idBytes[:]); err != nil {
		return nil, fmt.Errorf("generate burn id: %w", err)
	}
	burnID := hex.EncodeToString(idBytes[:])

	key := make([]byte, chacha20poly1305.KeySize)
	nonce := make([]byte, chacha20poly1305.NonceSize)
	defer clear(key)
	defer clear(nonce)

	if _, err := rand.Read(key); err != nil {
		return nil, fmt.Errorf("generate burn key: %w", err)
	}
	if _, err := rand.Read(nonce); err != nil {
		return nil, fmt.Errorf("generate burn nonce: %w", err)
	}

	aead, err := chacha20poly1305.New(key)
	if err != nil {
		return nil, fmt.Errorf("init aead: %w", err)
	}
	aad := []byte(burnAADPrefix + burnID)
	ciphertext := aead.Seal(nil, nonce, prepared, aad)
	sum := sha256.Sum256(ciphertext)

	return &BurnImageBundle{
		BurnID:           burnID,
		TTLSeconds:       ttl,
		MimeType:         mimeType,
		KeyB64:           base64.StdEncoding.EncodeToString(key),
		NonceB64:         base64.StdEncoding.EncodeToString(nonce),
		CiphertextSHA256: hex.EncodeToString(sum[:]),
		ThumbBlurB64:     thumbBlur,
		CipherB64:        base64.StdEncoding.EncodeToString(ciphertext),
	}, nil
}

// DecryptBurnImage verifies ciphertext integrity and decrypts a burn-after-unblur image strictly in RAM.
// Callers are responsible for zeroing the returned plaintext slice via clear() after consumption.
func DecryptBurnImage(burnID, keyB64, nonceB64, expectedSHA256, cipherB64 string) ([]byte, error) {
	burnID = strings.TrimSpace(burnID)
	if burnID == "" {
		return nil, errors.New("missing burn id")
	}
	if strings.TrimSpace(keyB64) == "" || strings.TrimSpace(nonceB64) == "" || strings.TrimSpace(cipherB64) == "" {
		return nil, errors.New("burn media already shredded or incomplete")
	}

	key, err := base64.StdEncoding.DecodeString(strings.TrimSpace(keyB64))
	if err != nil || len(key) != chacha20poly1305.KeySize {
		return nil, errors.New("invalid burn key")
	}
	defer clear(key)

	nonce, err := base64.StdEncoding.DecodeString(strings.TrimSpace(nonceB64))
	if err != nil || len(nonce) != chacha20poly1305.NonceSize {
		return nil, errors.New("invalid burn nonce")
	}
	defer clear(nonce)

	ciphertext, err := base64.StdEncoding.DecodeString(strings.TrimSpace(cipherB64))
	if err != nil || len(ciphertext) == 0 {
		return nil, errors.New("invalid burn ciphertext")
	}
	defer clear(ciphertext)

	if exp := strings.ToLower(strings.TrimSpace(expectedSHA256)); exp != "" {
		sum := sha256.Sum256(ciphertext)
		actual := hex.EncodeToString(sum[:])
		if subtle.ConstantTimeCompare([]byte(actual), []byte(exp)) != 1 {
			return nil, errors.New("burn ciphertext integrity check failed")
		}
	}

	aead, err := chacha20poly1305.New(key)
	if err != nil {
		return nil, fmt.Errorf("init aead: %w", err)
	}
	aad := []byte(burnAADPrefix + burnID)
	plaintext, err := aead.Open(nil, nonce, ciphertext, aad)
	if err != nil {
		return nil, errors.New("burn image authentication failed")
	}
	return plaintext, nil
}
