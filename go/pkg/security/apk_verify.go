package security

import (
	"bytes"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"strings"
)

// ExpectedAPKSigSHA256 can be injected at build time via:
// -ldflags="-X nostr_bbs/pkg/security.ExpectedAPKSigSHA256=<64-hex>"
// When empty, APK signature cross-verification is skipped (e.g. local debug.keystore builds).
var ExpectedAPKSigSHA256 string

const (
	apkSigMagic = "APK Sig Block 42"
	apkSigV2ID  = uint32(0x7109871a)
	apkSigV3ID  = uint32(0xf05368c0)
)

var (
	ErrAPKSigningBlockNotFound = errors.New("apk signing block v2/v3 not found")
	ErrAPKSignatureMismatch    = errors.New("apk signing certificate mismatch")
)

// FindBaseAPKInMaps extracts the filesystem path to base.apk from /proc/self/maps.
func FindBaseAPKInMaps(mapsContent string) string {
	for _, line := range strings.Split(mapsContent, "\n") {
		idx := strings.IndexByte(line, '/')
		if idx < 0 {
			continue
		}
		path := strings.TrimSpace(line[idx:])
		if strings.HasSuffix(path, "/base.apk") || strings.HasSuffix(path, ".apk") && strings.Contains(path, "base.apk") {
			return path
		}
	}
	return ""
}

// VerifyAPKFile opens apkPath and verifies its v2/v3 signing certificate SHA-256.
func VerifyAPKFile(apkPath string, expectedHex string) error {
	normExpected := normalizeHexSHA256(expectedHex)
	if normExpected == "" {
		return nil
	}
	f, err := os.Open(apkPath)
	if err != nil {
		return err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return err
	}
	return VerifyAPKReader(f, fi.Size(), normExpected)
}

// VerifyAPKReader parses the APK Signing Block (v2/v3) from r and compares the
// first signer certificate SHA-256 against expectedHex.
func VerifyAPKReader(r io.ReaderAt, size int64, expectedHex string) error {
	normExpected := normalizeHexSHA256(expectedHex)
	if normExpected == "" {
		return nil
	}
	certs, err := extractAPKSigningCerts(r, size)
	if err != nil {
		return err
	}
	for _, cert := range certs {
		sum := sha256.Sum256(cert)
		got := hex.EncodeToString(sum[:])
		if len(got) == len(normExpected) && subtle.ConstantTimeCompare([]byte(got), []byte(normExpected)) == 1 {
			return nil
		}
	}
	return ErrAPKSignatureMismatch
}

func normalizeHexSHA256(s string) string {
	cleaned := strings.ReplaceAll(strings.TrimSpace(s), ":", "")
	return strings.ToLower(cleaned)
}

func extractAPKSigningCerts(r io.ReaderAt, size int64) ([][]byte, error) {
	if size < 22+24 {
		return nil, ErrAPKSigningBlockNotFound
	}
	searchLen := int64(65535 + 22)
	if searchLen > size {
		searchLen = size
	}
	tail := make([]byte, searchLen)
	if _, err := r.ReadAt(tail, size-searchLen); err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	eocdRel := -1
	for i := len(tail) - 22; i >= 0; i-- {
		if tail[i] == 0x50 && tail[i+1] == 0x4b && tail[i+2] == 0x05 && tail[i+3] == 0x06 {
			eocdRel = i
			break
		}
	}
	if eocdRel < 0 {
		return nil, ErrAPKSigningBlockNotFound
	}
	cdOffset := int64(binary.LittleEndian.Uint32(tail[eocdRel+16 : eocdRel+20]))
	if cdOffset < 32 || cdOffset > size {
		return nil, ErrAPKSigningBlockNotFound
	}

	footer := make([]byte, 24)
	if _, err := r.ReadAt(footer, cdOffset-24); err != nil {
		return nil, ErrAPKSigningBlockNotFound
	}
	if string(footer[8:24]) != apkSigMagic {
		return nil, ErrAPKSigningBlockNotFound
	}
	blockSize := binary.LittleEndian.Uint64(footer[0:8])
	if blockSize < 24 || int64(blockSize) > cdOffset-8 {
		return nil, ErrAPKSigningBlockNotFound
	}
	blockStart := cdOffset - int64(blockSize) - 8
	if blockStart < 0 {
		return nil, ErrAPKSigningBlockNotFound
	}

	header := make([]byte, 8)
	if _, err := r.ReadAt(header, blockStart); err != nil {
		return nil, ErrAPKSigningBlockNotFound
	}
	if binary.LittleEndian.Uint64(header) != blockSize {
		return nil, ErrAPKSigningBlockNotFound
	}

	pairsLen := int64(blockSize) - 24
	if pairsLen <= 0 || pairsLen > 16*1024*1024 {
		return nil, ErrAPKSigningBlockNotFound
	}
	pairs := make([]byte, pairsLen)
	if _, err := r.ReadAt(pairs, blockStart+8); err != nil {
		return nil, err
	}

	var certs [][]byte
	pos := 0
	for pos+12 <= len(pairs) {
		pairLen := int(binary.LittleEndian.Uint64(pairs[pos : pos+8]))
		pos += 8
		if pairLen < 4 || pos+pairLen > len(pairs) {
			break
		}
		id := binary.LittleEndian.Uint32(pairs[pos : pos+4])
		val := pairs[pos+4 : pos+pairLen]
		pos += pairLen
		if id == apkSigV2ID || id == apkSigV3ID {
			certs = append(certs, parseV2V3SignersCerts(val)...)
		}
	}
	if len(certs) == 0 {
		return nil, ErrAPKSigningBlockNotFound
	}
	return certs, nil
}

func parseV2V3SignersCerts(block []byte) [][]byte {
	var certs [][]byte
	signers, rest, ok := readLenPrefixed(block)
	if !ok || len(rest) != 0 {
		return nil
	}
	for len(signers) > 0 {
		var signer []byte
		signer, signers, ok = readLenPrefixed(signers)
		if !ok {
			break
		}
		signedData, _, ok := readLenPrefixed(signer)
		if !ok {
			continue
		}
		// Skip digests
		_, afterDigests, ok := readLenPrefixed(signedData)
		if !ok {
			continue
		}
		certsSeq, _, ok := readLenPrefixed(afterDigests)
		if !ok {
			continue
		}
		if certBytes, _, ok := readLenPrefixed(certsSeq); ok && len(certBytes) > 0 {
			certs = append(certs, bytes.Clone(certBytes))
		}
	}
	return certs
}

func readLenPrefixed(b []byte) (item, rest []byte, ok bool) {
	if len(b) < 4 {
		return nil, nil, false
	}
	n := int(binary.LittleEndian.Uint32(b[:4]))
	if n < 0 || 4+n > len(b) {
		return nil, nil, false
	}
	return b[4 : 4+n], b[4+n:], true
}
