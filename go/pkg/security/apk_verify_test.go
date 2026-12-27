package security

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"testing"
)

func buildSyntheticAPK(cert []byte, schemeID uint32) []byte {
	// Build minimal v2/v3 signer block containing cert
	var certEntry bytes.Buffer
	_ = binary.Write(&certEntry, binary.LittleEndian, uint32(len(cert)))
	certEntry.Write(cert)

	var signedData bytes.Buffer
	_ = binary.Write(&signedData, binary.LittleEndian, uint32(0)) // digests len = 0
	_ = binary.Write(&signedData, binary.LittleEndian, uint32(certEntry.Len()))
	signedData.Write(certEntry.Bytes())

	var signer bytes.Buffer
	_ = binary.Write(&signer, binary.LittleEndian, uint32(signedData.Len()))
	signer.Write(signedData.Bytes())

	var signers bytes.Buffer
	_ = binary.Write(&signers, binary.LittleEndian, uint32(signer.Len()))
	signers.Write(signer.Bytes())

	var pair bytes.Buffer
	pairLen := uint64(4 + 4 + signers.Len())
	_ = binary.Write(&pair, binary.LittleEndian, pairLen)
	_ = binary.Write(&pair, binary.LittleEndian, schemeID)
	_ = binary.Write(&pair, binary.LittleEndian, uint32(signers.Len()))
	pair.Write(signers.Bytes())

	blockSize := uint64(pair.Len() + 24)
	var apk bytes.Buffer
	apk.Write([]byte("PK\x03\x04dummy-zip-content")) // arbitrary zip prefix before signing block
	_ = binary.Write(&apk, binary.LittleEndian, blockSize)
	apk.Write(pair.Bytes())
	_ = binary.Write(&apk, binary.LittleEndian, blockSize)
	apk.WriteString(apkSigMagic)

	cdOffset := uint32(apk.Len())
	apk.Write([]byte("PK\x01\x02dummy-cd"))
	// Minimal EOCD (22 bytes)
	eocd := make([]byte, 22)
	copy(eocd[0:4], []byte{0x50, 0x4b, 0x05, 0x06})
	binary.LittleEndian.PutUint32(eocd[16:20], cdOffset)
	apk.Write(eocd)
	return apk.Bytes()
}

func TestVerifyAPKReaderV2AndV3(t *testing.T) {
	fakeCert := []byte("MOCK-X509-DER-CERTIFICATE-DATA-FOR-VOQ")
	sum := sha256.Sum256(fakeCert)
	expected := hex.EncodeToString(sum[:])

	for _, id := range []uint32{apkSigV2ID, apkSigV3ID} {
		apk := buildSyntheticAPK(fakeCert, id)
		r := bytes.NewReader(apk)
		if err := VerifyAPKReader(r, int64(len(apk)), expected); err != nil {
			t.Fatalf("scheme 0x%x verification failed: %v", id, err)
		}
		if err := VerifyAPKReader(r, int64(len(apk)), "0000000000000000000000000000000000000000000000000000000000000000"); err != ErrAPKSignatureMismatch {
			t.Fatalf("expected ErrAPKSignatureMismatch, got %v", err)
		}
		if err := VerifyAPKReader(r, int64(len(apk)), ""); err != nil {
			t.Fatalf("empty expected hash must skip verification, got %v", err)
		}
	}
}

func TestFindBaseAPKInMaps(t *testing.T) {
	maps := "7000-8000 r--p 00000000 fd:00 123 /data/app/~~abc/org.nostr.golded-xyz/base.apk\n"
	got := FindBaseAPKInMaps(maps)
	want := "/data/app/~~abc/org.nostr.golded-xyz/base.apk"
	if got != want {
		t.Fatalf("FindBaseAPKInMaps = %q, want %q", got, want)
	}
}
