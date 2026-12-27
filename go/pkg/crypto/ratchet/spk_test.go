package ratchet

import (
	"testing"
	"time"

	"nostr_bbs/pkg/crypto"
)

func TestSignedPrekey_7DayRotationAndRatchetIntegration(t *testing.T) {
	alicePriv, _, alicePK, _, _ := setupPQ2Identity(t, 0x71)
	bobPriv, _, bobPK, _, _ := setupPQ2Identity(t, 0x82)

	now := int64(1800000000)
	bobSPK, err := GenerateSignedPrekey(bobPriv, now)
	if err != nil {
		t.Fatalf("GenerateSignedPrekey failed: %v", err)
	}
	if bobSPK.NeedsRotation(now + int64((6 * 24 * time.Hour).Seconds())) {
		t.Fatal("SPK should not need rotation before 7 days")
	}
	if !bobSPK.NeedsRotation(now + int64((7 * 24 * time.Hour).Seconds())) {
		t.Fatal("SPK must need rotation at 7 days")
	}

	pubBundle := bobSPK.PublicBundle()
	if !VerifySignedPrekeyBundle(pubBundle, bobPK) {
		t.Fatal("VerifySignedPrekeyBundle failed for valid bundle")
	}
	if VerifySignedPrekeyBundle(pubBundle, alicePK) {
		t.Fatal("VerifySignedPrekeyBundle must fail for wrong identity pubkey")
	}

	aliceMgr := NewManager()
	bobMgr := NewManager()
	aliceMgr.SetPeerSPK(bobPK, pubBundle)
	bobMgr.RegisterLocalSPK(bobSPK)

	// Alice sends initial message using Bob's 7-day SPK.
	hdr, ct, err := aliceMgr.EncryptForPeerPQ2(bobPK, alicePriv, []byte("hello via 7-day SPK"), nil, "", nil)
	if err != nil {
		t.Fatalf("EncryptForPeerPQ2 with SPK failed: %v", err)
	}
	if hdr.SPKID != bobSPK.SPKID {
		t.Fatalf("expected header SPKID=%q, got %q", bobSPK.SPKID, hdr.SPKID)
	}

	pt, err := bobMgr.DecryptFromPeerPQ2(alicePK, bobPriv, nil, nil, hdr, ct)
	if err != nil || string(pt) != "hello via 7-day SPK" {
		t.Fatalf("Bob failed to decrypt SPK-initialized message: %v (pt=%q)", err, string(pt))
	}

	// Bob replies; Alice clears PendingSPKID on reply and continues rotating.
	hdr2, ct2, err := bobMgr.EncryptForPeerPQ2(alicePK, bobPriv, []byte("bob reply"), nil, "", nil)
	if err != nil {
		t.Fatalf("Bob reply failed: %v", err)
	}
	pt2, err := aliceMgr.DecryptFromPeerPQ2(bobPK, alicePriv, nil, nil, hdr2, ct2)
	if err != nil || string(pt2) != "bob reply" {
		t.Fatalf("Alice failed to decrypt Bob reply: %v", err)
	}

	// Verify anti-downgrade: malformed PQCT in NewInboundSessionPQ2 must fail.
	bobPQ1DK, _, _ := crypto.GeneratePQKeyPair()
	if _, err := NewInboundSessionPQ2(bobPriv, bobPQ1DK, nil, mustDecodeHex(t, alicePK), &RatchetHeader{
		DHPub: hdr.DHPub,
		PQCT:  "deadbeef",
	}); err == nil {
		t.Fatal("expected NewInboundSessionPQ2 to reject malformed PQCT")
	}
}

func mustDecodeHex(t *testing.T, s string) []byte {
	t.Helper()
	var out = make([]byte, len(s)/2)
	for i := 0; i < len(out); i++ {
		var b byte
		for j := 0; j < 2; j++ {
			c := s[i*2+j]
			b <<= 4
			switch {
			case c >= '0' && c <= '9':
				b |= c - '0'
			case c >= 'a' && c <= 'f':
				b |= c - 'a' + 10
			case c >= 'A' && c <= 'F':
				b |= c - 'A' + 10
			default:
				t.Fatalf("invalid hex char %q", c)
			}
		}
		out[i] = b
	}
	return out
}
