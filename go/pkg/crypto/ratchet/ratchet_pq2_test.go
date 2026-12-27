package ratchet

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"testing"

	"nostr_bbs/pkg/crypto"
)

func setupPQ2Identity(t *testing.T, fill byte) ([]byte, []byte, string, *crypto.PQ2DecapsulationKey, []byte) {
	t.Helper()
	priv := bytes.Repeat([]byte{fill}, 32)
	pub, err := crypto.PubKeyGen(priv)
	if err != nil {
		t.Fatalf("PubKeyGen failed: %v", err)
	}
	pq2DK, pq2EK, err := crypto.DerivePQ2KeyPairFromSeed(priv)
	if err != nil {
		t.Fatalf("DerivePQ2KeyPairFromSeed failed: %v", err)
	}
	t.Cleanup(func() { pq2DK.Destroy() })
	return priv, pub, hex.EncodeToString(pub), pq2DK, pq2EK
}

func TestDoubleRatchet_TripleHybridHQC128_MultiTurnRotation(t *testing.T) {
	alicePriv, _, alicePK, alicePQ2DK, _ := setupPQ2Identity(t, 0xA1)
	bobPriv, _, bobPK, bobPQ2DK, bobPQ2EK := setupPQ2Identity(t, 0xB2)

	alicePQ1DK, _, _ := crypto.DerivePQKeyPairFromSeed(alicePriv)
	bobPQ1DK, bobPQ1EK, _ := crypto.DerivePQKeyPairFromSeed(bobPriv)

	aliceMgr := NewManager()
	bobMgr := NewManager()

	// Turn 1: Alice -> Bob (init with ML-KEM-768 + HQC-128)
	hdr1, ct1, err := aliceMgr.EncryptForPeerPQ2(bobPK, alicePriv, []byte("Turn 1: hello triple-hybrid"), bobPQ1EK, crypto.PQ2AlgHQC128V5, bobPQ2EK)
	if err != nil {
		t.Fatalf("Turn 1 encrypt failed: %v", err)
	}
	if hdr1.PQ2Alg != crypto.PQ2AlgHQC128V5 || hdr1.PQ2CT == "" || hdr1.PQ2EK == "" {
		t.Fatalf("Turn 1 header missing PQ2 fields: alg=%q ctLen=%d ekLen=%d", hdr1.PQ2Alg, len(hdr1.PQ2CT), len(hdr1.PQ2EK))
	}
	pt1, err := bobMgr.DecryptFromPeerPQ2(alicePK, bobPriv, bobPQ1DK, bobPQ2DK, hdr1, ct1)
	if err != nil || string(pt1) != "Turn 1: hello triple-hybrid" {
		t.Fatalf("Turn 1 decrypt failed: %v, pt=%q", err, string(pt1))
	}

	// Turn 2: Bob -> Alice
	hdr2, ct2, err := bobMgr.EncryptForPeerPQ2(alicePK, bobPriv, []byte("Turn 2: bob replies"), nil, "", nil)
	if err != nil {
		t.Fatalf("Turn 2 encrypt failed: %v", err)
	}
	if hdr2.PQ2Alg != crypto.PQ2AlgHQC128V5 || hdr2.PQ2CT == "" || hdr2.PQ2EK == "" {
		t.Fatalf("Turn 2 header missing PQ2 fields")
	}
	pt2, err := aliceMgr.DecryptFromPeerPQ2(bobPK, alicePriv, alicePQ1DK, alicePQ2DK, hdr2, ct2)
	if err != nil || string(pt2) != "Turn 2: bob replies" {
		t.Fatalf("Turn 2 decrypt failed: %v, pt=%q", err, string(pt2))
	}

	// Turn 3: Alice -> Bob (ephemeral HQC key must rotate!)
	hdr3, ct3, err := aliceMgr.EncryptForPeerPQ2(bobPK, alicePriv, []byte("Turn 3: rotated HQC"), nil, "", nil)
	if err != nil {
		t.Fatalf("Turn 3 encrypt failed: %v", err)
	}
	if hdr3.PQ2EK == hdr1.PQ2EK {
		t.Fatal("Alice PQ2EK did not rotate across DH ratchet turn")
	}
	if hdr3.PQ2CT == "" || hdr3.PQ2Alg != crypto.PQ2AlgHQC128V5 {
		t.Fatal("Turn 3 missing PQ2CT on per-step rotation")
	}
	pt3, err := bobMgr.DecryptFromPeerPQ2(alicePK, bobPriv, bobPQ1DK, bobPQ2DK, hdr3, ct3)
	if err != nil || string(pt3) != "Turn 3: rotated HQC" {
		t.Fatalf("Turn 3 decrypt failed: %v, pt=%q", err, string(pt3))
	}

	// Turn 4: Bob -> Alice (ephemeral HQC key must rotate!)
	hdr4, ct4, err := bobMgr.EncryptForPeerPQ2(alicePK, bobPriv, []byte("Turn 4: bob rotated HQC"), nil, "", nil)
	if err != nil {
		t.Fatalf("Turn 4 encrypt failed: %v", err)
	}
	if hdr4.PQ2EK == hdr2.PQ2EK {
		t.Fatal("Bob PQ2EK did not rotate across DH ratchet turn")
	}
	pt4, err := aliceMgr.DecryptFromPeerPQ2(bobPK, alicePriv, alicePQ1DK, alicePQ2DK, hdr4, ct4)
	if err != nil || string(pt4) != "Turn 4: bob rotated HQC" {
		t.Fatalf("Turn 4 decrypt failed: %v, pt=%q", err, string(pt4))
	}
}

func TestDoubleRatchet_TripleHybridHQC128_OutOfOrderAndDroppedN0(t *testing.T) {
	alicePriv, _, alicePK, alicePQ2DK, _ := setupPQ2Identity(t, 0xC1)
	bobPriv, _, bobPK, bobPQ2DK, bobPQ2EK := setupPQ2Identity(t, 0xD2)

	alicePQ1DK, _, _ := crypto.DerivePQKeyPairFromSeed(alicePriv)
	bobPQ1DK, bobPQ1EK, _ := crypto.DerivePQKeyPairFromSeed(bobPriv)

	aliceMgr := NewManager()
	bobMgr := NewManager()

	// Establish session (Turn 1 & Turn 2) so PN > 0 on Turn 3!
	h1, c1, _ := aliceMgr.EncryptForPeerPQ2(bobPK, alicePriv, []byte("init"), bobPQ1EK, crypto.PQ2AlgHQC128V5, bobPQ2EK)
	if _, err := bobMgr.DecryptFromPeerPQ2(alicePK, bobPriv, bobPQ1DK, bobPQ2DK, h1, c1); err != nil {
		t.Fatalf("init decrypt failed: %v", err)
	}
	h2, c2, _ := bobMgr.EncryptForPeerPQ2(alicePK, bobPriv, []byte("reply"), nil, "", nil)
	if _, err := aliceMgr.DecryptFromPeerPQ2(bobPK, alicePriv, alicePQ1DK, alicePQ2DK, h2, c2); err != nil {
		t.Fatalf("reply decrypt failed: %v", err)
	}

	// Turn 3 (PN > 0): Alice sends burst N=0, N=1, N=2
	h3_0, c3_0, err := aliceMgr.EncryptForPeerPQ2(bobPK, alicePriv, []byte("burst-0"), nil, "", nil)
	if err != nil {
		t.Fatalf("burst-0 encrypt failed: %v", err)
	}
	h3_1, c3_1, err := aliceMgr.EncryptForPeerPQ2(bobPK, alicePriv, []byte("burst-1"), nil, "", nil)
	if err != nil {
		t.Fatalf("burst-1 encrypt failed: %v", err)
	}
	h3_2, c3_2, err := aliceMgr.EncryptForPeerPQ2(bobPK, alicePriv, []byte("burst-2"), nil, "", nil)
	if err != nil {
		t.Fatalf("burst-2 encrypt failed: %v", err)
	}

	// Verify PendingPQCT & PendingPQ2CT remain attached on N=1 and N=2 (relay resilience)
	if h3_1.PQCT == "" || h3_1.PQ2CT == "" || h3_2.PQCT == "" || h3_2.PQ2CT == "" {
		t.Fatal("PendingPQCT/PendingPQ2CT must remain attached across active sending chain for out-of-order resilience")
	}

	// Relay delivers N=2 FIRST, then N=0, while N=1 is dropped!
	pt2, err := bobMgr.DecryptFromPeerPQ2(alicePK, bobPriv, bobPQ1DK, bobPQ2DK, h3_2, c3_2)
	if err != nil || string(pt2) != "burst-2" {
		t.Fatalf("out-of-order N=2 decrypt failed: %v, pt=%q", err, string(pt2))
	}
	pt0, err := bobMgr.DecryptFromPeerPQ2(alicePK, bobPriv, bobPQ1DK, bobPQ2DK, h3_0, c3_0)
	if err != nil || string(pt0) != "burst-0" {
		t.Fatalf("delayed skipped N=0 decrypt failed: %v, pt=%q", err, string(pt0))
	}
	_ = h3_1
	_ = c3_1

	// Bob replies and session continues without stalling!
	h4, c4, err := bobMgr.EncryptForPeerPQ2(alicePK, bobPriv, []byte("recovered after drop"), nil, "", nil)
	if err != nil {
		t.Fatalf("Turn 4 encrypt failed: %v", err)
	}
	pt4, err := aliceMgr.DecryptFromPeerPQ2(bobPK, alicePriv, alicePQ1DK, alicePQ2DK, h4, c4)
	if err != nil || string(pt4) != "recovered after drop" {
		t.Fatalf("Turn 4 decrypt failed: %v, pt=%q", err, string(pt4))
	}
}

func TestDoubleRatchet_LiveUpgradeV1ToV2(t *testing.T) {
	alicePriv, _, alicePK, alicePQ2DK, _ := setupPQ2Identity(t, 0xE1)
	bobPriv, _, bobPK, bobPQ2DK, _ := setupPQ2Identity(t, 0xF2)

	alicePQ1DK, _, _ := crypto.DerivePQKeyPairFromSeed(alicePriv)
	bobPQ1DK, bobPQ1EK, _ := crypto.DerivePQKeyPairFromSeed(bobPriv)

	// 1. Create an existing v1 session (ML-KEM-768 only) and strip PQ2 fields to simulate persisted v1.0.60 state
	aliceMgr := NewManager()
	bobMgr := NewManager()

	h1, c1, err := aliceMgr.EncryptForPeer(bobPK, alicePriv, []byte("v1 msg 1"), bobPQ1EK)
	if err != nil {
		t.Fatalf("v1 encrypt failed: %v", err)
	}
	// Strip pq2 fields from h1 to simulate v1.0.60 sender
	h1.PQ2Alg, h1.PQ2CT, h1.PQ2EK = "", "", ""
	if _, err := bobMgr.DecryptFromPeer(alicePK, bobPriv, bobPQ1DK, h1, c1); err != nil {
		t.Fatalf("v1 decrypt failed: %v", err)
	}

	// Simulate SQLite persistence of v1 state (without PQ2 fields)
	aliceExp, _ := aliceMgr.sessions[bobPK].Export()
	aliceExp.PQ2Alg, aliceExp.PQ2sSeed, aliceExp.PQ2rEncap, aliceExp.PendingPQ2CT = "", "", "", ""
	aliceV1JSON, _ := json.Marshal(aliceExp)

	bobExp, _ := bobMgr.sessions[alicePK].Export()
	bobExp.PQ2Alg, bobExp.PQ2sSeed, bobExp.PQ2rEncap, bobExp.PendingPQ2CT = "", "", "", ""
	bobV1JSON, _ := json.Marshal(bobExp)

	// 2. Load persisted v1 sessions into v2 managers (simulating upgrade to v1.0.61)
	aliceStore := map[string]string{bobPK: string(aliceV1JSON)}
	bobStore := map[string]string{alicePK: string(bobV1JSON)}

	aliceV2 := NewManager()
	aliceV2.SetStorageCallbacks(
		func(k, v string) error { aliceStore[k] = v; return nil },
		func(k string) (string, error) { return aliceStore[k], nil },
	)
	bobV2 := NewManager()
	bobV2.SetStorageCallbacks(
		func(k, v string) error { bobStore[k] = v; return nil },
		func(k string) (string, error) { return bobStore[k], nil },
	)

	// Alice (v2) sends msg on loaded v1 session -> lazily generates PQ2sSeed, persists it, advertises pq2_ek
	h2, c2, err := aliceV2.EncryptForPeerPQ2(bobPK, alicePriv, []byte("alice upgraded"), bobPQ1EK, "", nil)
	if err != nil {
		t.Fatalf("alice v2 send failed: %v", err)
	}
	if h2.PQ2EK == "" || h2.PQ2Alg != crypto.PQ2AlgHQC128V5 {
		t.Fatal("loaded v1 session should lazily advertise PQ2EK on first v2 send")
	}
	if h2.PQ2CT != "" {
		t.Fatal("alice should not send PQ2CT yet because bob's PQ2EK is not yet known")
	}

	// Verify Alice persisted PQ2sSeed to storage (crash safety!)
	var persistedAlice SessionExport
	_ = json.Unmarshal([]byte(aliceStore[bobPK]), &persistedAlice)
	if persistedAlice.PQ2sSeed == "" {
		t.Fatal("lazily generated PQ2sSeed must be persisted immediately")
	}

	// Bob (v2) receives Alice's message -> caches Alice's PQ2EK, replies with full v2 Triple Hybrid!
	pt2, err := bobV2.DecryptFromPeerPQ2(alicePK, bobPriv, bobPQ1DK, bobPQ2DK, h2, c2)
	if err != nil || string(pt2) != "alice upgraded" {
		t.Fatalf("bob decrypt failed: %v", err)
	}
	// Note: h2 was on the same DH chain as h1; Bob sends a reply (new DH step with his PQ2EK)
	h3, c3, err := bobV2.EncryptForPeerPQ2(alicePK, bobPriv, []byte("bob replies"), nil, "", nil)
	if err != nil {
		t.Fatalf("bob reply failed: %v", err)
	}
	pt3, err := aliceV2.DecryptFromPeerPQ2(bobPK, alicePriv, alicePQ1DK, alicePQ2DK, h3, c3)
	if err != nil || string(pt3) != "bob replies" {
		t.Fatalf("alice decrypt of bob reply failed: %v", err)
	}

	// Alice now has Bob's PQ2EK -> her next message MUST carry PQ2CT (full v2!)
	h4, c4, err := aliceV2.EncryptForPeerPQ2(bobPK, alicePriv, []byte("now full triple-hybrid!"), nil, "", nil)
	if err != nil {
		t.Fatalf("alice v2 full send failed: %v", err)
	}
	if h4.PQ2CT == "" || h4.PQ2Alg != crypto.PQ2AlgHQC128V5 {
		t.Fatal("expected session to have upgraded to full v2 with PQ2CT")
	}
	pt4, err := bobV2.DecryptFromPeerPQ2(alicePK, bobPriv, bobPQ1DK, bobPQ2DK, h4, c4)
	if err != nil || string(pt4) != "now full triple-hybrid!" {
		t.Fatalf("bob decrypt of upgraded v2 message failed: %v", err)
	}
}

func TestDoubleRatchet_GracefulRollbackV2ToV1(t *testing.T) {
	alicePriv, _, alicePK, alicePQ2DK, _ := setupPQ2Identity(t, 0x31)
	bobPriv, _, bobPK, bobPQ2DK, bobPQ2EK := setupPQ2Identity(t, 0x42)

	alicePQ1DK, _, _ := crypto.DerivePQKeyPairFromSeed(alicePriv)
	bobPQ1DK, bobPQ1EK, _ := crypto.DerivePQKeyPairFromSeed(bobPriv)

	aliceMgr2 := NewManager()
	bobMgr2 := NewManager()
	ha1, ca1, _ := aliceMgr2.EncryptForPeerPQ2(bobPK, alicePriv, []byte("v2 msg"), bobPQ1EK, crypto.PQ2AlgHQC128V5, bobPQ2EK)
	if _, err := bobMgr2.DecryptFromPeerPQ2(alicePK, bobPriv, bobPQ1DK, bobPQ2DK, ha1, ca1); err != nil {
		t.Fatalf("bob init failed: %v", err)
	}
	// Bob rolls back to v1.0.60 (JSON omits PQ2 fields on v1 binary load, CKs is still nil so Bob's reply does v1 DH step!)
	bobExp, _ := bobMgr2.sessions[alicePK].Export()
	bobExp.PQ2Alg, bobExp.PQ2sSeed, bobExp.PQ2rEncap, bobExp.PendingPQ2CT = "", "", "", ""
	bobV1Sess, _ := Import(bobExp)
	// v1.0.60 does NOT run lazy PQ2 keygen; simulate v1 reply by clearing PQ2 after encrypt? No, clear PQs? No, keep PQs (v1 has ML-KEM!).
	// On v1.0.60, RatchetEncrypt only does ML-KEM (no PQ2sDecap, no PQ2rEncap).
	// Force v1 header by simulating v1 encrypt directly (without lazy PQ2):
	dhSec, _ := crypto.GetSharedSecret(bobV1Sess.DHsPriv, bobV1Sess.DHrPub)
	pq1Sec, pq1CT, _ := crypto.EncapsulatePQ(bobV1Sess.PQrEncap)
	bobV1Sess.RK, bobV1Sess.CKs, _ = KDF_RK(bobV1Sess.RK, dhSec, pq1Sec)
	bobV1Sess.PendingPQCT = pq1CT
	bobV1Sess.Ns = 0
	hb2, cb2, err := bobV1Sess.RatchetEncrypt([]byte("bob downgraded to v1"))
	if err != nil {
		t.Fatalf("bob v1 reply failed: %v", err)
	}
	// Strip lazy pq2_ek since real v1.0.60 binary wouldn't emit it
	hb2.PQ2Alg, hb2.PQ2EK, hb2.PQ2CT = "", "", ""

	// Alice (v2) receives Bob's downgraded v1 DH step -> MUST reject downgrade and preserve PQ2rEncap!
	if _, err := aliceMgr2.DecryptFromPeerPQ2(bobPK, alicePriv, alicePQ1DK, alicePQ2DK, hb2, cb2); err == nil {
		t.Fatal("expected alice v2 to reject downgraded v1 reply with stripped PQ2EK")
	}
	if len(aliceMgr2.sessions[bobPK].PQ2rEncap) == 0 {
		t.Fatal("alice v2 must preserve PQ2rEncap after rejecting downgrade attempt")
	}
}

func TestDoubleRatchet_AtomicRollbackOnCorruptedGCM(t *testing.T) {
	alicePriv, _, alicePK, alicePQ2DK, _ := setupPQ2Identity(t, 0x51)
	bobPriv, _, bobPK, bobPQ2DK, bobPQ2EK := setupPQ2Identity(t, 0x62)

	alicePQ1DK, _, _ := crypto.DerivePQKeyPairFromSeed(alicePriv)
	bobPQ1DK, bobPQ1EK, _ := crypto.DerivePQKeyPairFromSeed(bobPriv)

	aliceMgr := NewManager()
	bobMgr := NewManager()

	h1, c1, _ := aliceMgr.EncryptForPeerPQ2(bobPK, alicePriv, []byte("init"), bobPQ1EK, crypto.PQ2AlgHQC128V5, bobPQ2EK)
	if _, err := bobMgr.DecryptFromPeerPQ2(alicePK, bobPriv, bobPQ1DK, bobPQ2DK, h1, c1); err != nil {
		t.Fatalf("init decrypt failed: %v", err)
	}
	h2, c2, _ := bobMgr.EncryptForPeerPQ2(alicePK, bobPriv, []byte("legit reply"), nil, "", nil)

	// Deliver h2 with corrupted GCM ciphertext first -> must fail AND restore Alice's previous PQ2sDecap!
	if _, err := aliceMgr.DecryptFromPeerPQ2(bobPK, alicePriv, alicePQ1DK, alicePQ2DK, h2, "AAAAcorruptedAAAA"); err == nil {
		t.Fatal("expected error for corrupted GCM ciphertext")
	}

	// Now deliver the genuine h2/c2 -> must succeed (proving oldPQ2sDecap was NOT destroyed on rollback!)
	pt2, err := aliceMgr.DecryptFromPeerPQ2(bobPK, alicePriv, alicePQ1DK, alicePQ2DK, h2, c2)
	if err != nil || string(pt2) != "legit reply" {
		t.Fatalf("legitimate decrypt after atomic rollback failed: %v, pt=%q", err, string(pt2))
	}
}

func TestDoubleRatchet_TripleHybrid_ExportImportRoundTrip(t *testing.T) {
	alicePriv, _, alicePK, alicePQ2DK, _ := setupPQ2Identity(t, 0x71)
	bobPriv, _, bobPK, bobPQ2DK, bobPQ2EK := setupPQ2Identity(t, 0x82)

	alicePQ1DK, _, _ := crypto.DerivePQKeyPairFromSeed(alicePriv)
	bobPQ1DK, bobPQ1EK, _ := crypto.DerivePQKeyPairFromSeed(bobPriv)

	aliceStore := map[string]string{}
	bobStore := map[string]string{}

	makeMgr := func(store map[string]string) *Manager {
		m := NewManager()
		m.SetStorageCallbacks(
			func(k, v string) error { store[k] = v; return nil },
			func(k string) (string, error) { return store[k], nil },
		)
		return m
	}

	a1 := makeMgr(aliceStore)
	b1 := makeMgr(bobStore)

	h1, c1, _ := a1.EncryptForPeerPQ2(bobPK, alicePriv, []byte("before restart"), bobPQ1EK, crypto.PQ2AlgHQC128V5, bobPQ2EK)
	if _, err := b1.DecryptFromPeerPQ2(alicePK, bobPriv, bobPQ1DK, bobPQ2DK, h1, c1); err != nil {
		t.Fatalf("b1 decrypt failed: %v", err)
	}

	// Cold restart both managers from SQLite JSON
	a2 := makeMgr(aliceStore)
	b2 := makeMgr(bobStore)

	h2, c2, err := b2.EncryptForPeerPQ2(alicePK, bobPriv, []byte("after restart"), nil, "", nil)
	if err != nil {
		t.Fatalf("b2 encrypt failed: %v", err)
	}
	pt2, err := a2.DecryptFromPeerPQ2(bobPK, alicePriv, alicePQ1DK, alicePQ2DK, h2, c2)
	if err != nil || string(pt2) != "after restart" {
		t.Fatalf("a2 decrypt after cold restart failed: %v, pt=%q", err, string(pt2))
	}
}
