package media

import (
	"bytes"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"nostr_bbs/pkg/crypto"
)

func TestEncryptDecryptFileAESGCM(t *testing.T) {
	orig := []byte("Hello Nostr BBS Secret Video Stream Content 1234567890!")
	ciphertext, key, nonce, origSHA, err := EncryptFileAESGCM(orig)
	if err != nil {
		t.Fatalf("encryption failed: %v", err)
	}

	if bytes.Equal(ciphertext, orig) {
		t.Fatalf("ciphertext equals plaintext")
	}
	if len(key) != 32 {
		t.Fatalf("expected 32 byte key, got %d", len(key))
	}
	if len(nonce) != 12 {
		t.Fatalf("expected 12 byte nonce, got %d", len(nonce))
	}
	if origSHA == "" {
		t.Fatalf("empty sha")
	}

	decrypted, err := DecryptFileAESGCM(ciphertext, key, nonce)
	if err != nil {
		t.Fatalf("decryption failed: %v", err)
	}

	// Verify that ciphertext was padded to 64 KB
	expectedPaddedSize := int(CalculatePaddedBlobSize(int64(len(orig))))
	if len(ciphertext) != expectedPaddedSize+16 { // +16 for AES-GCM tag
		t.Fatalf("expected padded ciphertext size %d, got %d", expectedPaddedSize+16, len(ciphertext))
	}

	// Truncate to original size like DownloadAndDecryptMediaWithProgress does
	if len(decrypted) > len(orig) {
		decrypted = decrypted[:len(orig)]
	}

	if !bytes.Equal(decrypted, orig) {
		t.Fatalf("decrypted text does not match original: got %s", string(decrypted))
	}
}

func TestCalculatePaddedBlobSize(t *testing.T) {
	tests := []struct {
		size int64
		want int64
	}{
		{0, 64 * 1024},
		{100, 64 * 1024},
		{64 * 1024, 64 * 1024},
		{64*1024 + 1, 128 * 1024},
		{500 * 1024, 512 * 1024},
		{1024 * 1024, 1024 * 1024},
		{1024*1024 + 1, 2 * 1024 * 1024},
		{15 * 1024 * 1024, 15 * 1024 * 1024},
		{16 * 1024 * 1024, 16 * 1024 * 1024},
		{16*1024*1024 + 1, 20 * 1024 * 1024},
	}
	for _, tt := range tests {
		got := CalculatePaddedBlobSize(tt.size)
		if got != tt.want {
			t.Errorf("CalculatePaddedBlobSize(%d) = %d; want %d", tt.size, got, tt.want)
		}
	}
}

func TestGenerateEphemeralBlossomKey(t *testing.T) {
	priv, pub, err := GenerateEphemeralBlossomKey()
	if err != nil {
		t.Fatalf("GenerateEphemeralBlossomKey failed: %v", err)
	}
	if len(priv) != 32 {
		t.Errorf("expected 32 byte privkey, got %d", len(priv))
	}
	if len(pub) != 64 {
		t.Errorf("expected 64 hex char pubkey, got %d (%s)", len(pub), pub)
	}

	// Generating a second one must produce distinct random keys
	priv2, pub2, _ := GenerateEphemeralBlossomKey()
	if bytes.Equal(priv, priv2) || pub == pub2 {
		t.Errorf("ephemeral keys must be unique between runs")
	}
}

func TestParseAndConstructMediaURL(t *testing.T) {
	blobURL := "https://cdn.nostrcheck.me/blobs/deadbeef01020304"
	keyHex := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	nonceHex := "11223344556677889900aabb"
	origSHA := "fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210"
	mime := "video/mp4"
	name := "secret_video.mp4"
	size := int64(10485760)

	fullURL := ConstructMediaURL(blobURL, keyHex, nonceHex, origSHA, mime, name, size)
	ref, err := ParseMediaURLWithFragment(fullURL)
	if err != nil {
		t.Fatalf("parse failed: %v", err)
	}

	if ref.DownloadURL != blobURL {
		t.Fatalf("expected download url %s, got %s", blobURL, ref.DownloadURL)
	}
	if ref.KeyHex != keyHex {
		t.Fatalf("expected key %s, got %s", keyHex, ref.KeyHex)
	}
	if ref.NonceHex != nonceHex {
		t.Fatalf("expected nonce %s, got %s", nonceHex, ref.NonceHex)
	}
	if ref.OriginalX != origSHA {
		t.Fatalf("expected sha %s, got %s", origSHA, ref.OriginalX)
	}
	if ref.MimeType != mime {
		t.Fatalf("expected mime %s, got %s", mime, ref.MimeType)
	}
	if ref.FileName != name {
		t.Fatalf("expected filename %s, got %s", name, ref.FileName)
	}
	if ref.Size != size {
		t.Fatalf("expected size %d, got %d", size, ref.Size)
	}
}

func TestBuildBlossomAuthHeader(t *testing.T) {
	// Use a fixed 32-byte private key for determinism
	privKey := make([]byte, 32)
	for i := range privKey {
		privKey[i] = byte(i + 1)
	}
	pubKeyBytes, err := crypto.PubKeyGen(privKey)
	if err != nil {
		t.Fatalf("PubKeyGen failed: %v", err)
	}
	pubKeyHex := hex.EncodeToString(pubKeyBytes)
	testBlobHash := "b1674191a88ec5cdd733e4240a81803105dc412d6c6708d53ab94fc248f4f553"

	header, err := BuildBlossomAuthHeader(testBlobHash, privKey, pubKeyHex)
	if err != nil {
		t.Fatalf("BuildBlossomAuthHeader failed: %v", err)
	}
	if !strings.HasPrefix(header, "Nostr ") {
		t.Fatalf("expected header to start with 'Nostr ', got: %s", header[:min(20, len(header))])
	}
	// Decode and verify the base64 JSON event
	b64Part := header[len("Nostr "):]
	decoded, err := base64.StdEncoding.DecodeString(b64Part)
	if err != nil {
		t.Fatalf("base64 decode failed: %v", err)
	}
	var ev map[string]interface{}
	if err := json.Unmarshal(decoded, &ev); err != nil {
		t.Fatalf("json decode of auth event failed: %v", err)
	}
	if ev["kind"].(float64) != 24242 {
		t.Fatalf("expected kind 24242 (BUD-11), got %v", ev["kind"])
	}
	if ev["pubkey"].(string) != pubKeyHex {
		t.Fatalf("wrong pubkey in Blossom event")
	}
	if ev["sig"].(string) == "" {
		t.Fatalf("empty sig in Blossom event")
	}
	// Verify BUD-11 tags
	rawTags, ok := ev["tags"].([]interface{})
	if !ok || len(rawTags) < 3 {
		t.Fatalf("expected at least 3 tags, got: %v", rawTags)
	}
	foundT, foundX, foundExp := false, false, false
	for _, tagItem := range rawTags {
		arr := tagItem.([]interface{})
		if len(arr) >= 2 {
			switch arr[0].(string) {
			case "t":
				if arr[1].(string) == "upload" {
					foundT = true
				}
			case "x":
				if arr[1].(string) == testBlobHash {
					foundX = true
				}
			case "expiration":
				foundExp = true
			}
		}
	}
	if !foundT || !foundX || !foundExp {
		t.Fatalf("missing required BUD-11 tags (foundT=%v, foundX=%v, foundExp=%v)", foundT, foundX, foundExp)
	}
	t.Logf("Blossom auth header OK, kind=%v, sig=%s...", ev["kind"], ev["sig"].(string)[:16])
}

func TestCalculateUploadTimeout(t *testing.T) {
	// 0 bytes -> base 180s
	if to := CalculateUploadTimeout(0); to != 180*time.Second {
		t.Fatalf("expected 180s for 0 bytes, got %v", to)
	}
	// 1 MB -> ~200s
	if to := CalculateUploadTimeout(1024 * 1024); to < 180*time.Second {
		t.Fatalf("expected >= 180s for 1MB, got %v", to)
	}
	// 180 MB -> ~3700s (~1 hour)
	size180MB := int64(180 * 1024 * 1024)
	to180 := CalculateUploadTimeout(size180MB)
	if to180 < 3000*time.Second || to180 > 7200*time.Second {
		t.Fatalf("expected between 3000s and 7200s for 180MB, got %v", to180)
	}
}
