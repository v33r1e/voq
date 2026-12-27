package crypto

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"nostr_bbs/pkg/models"
)

func TestVerifyNostrEvent_ValidAndMalformed(t *testing.T) {
	priv, _ := DeriveDeterministicTestKeypair("r1-verify-valid")
	ev := MustSignEventForTest(&models.Event{
		CreatedAt: time.Now().Unix(),
		Kind:      1,
		Tags:      [][]string{{"t", "test"}},
		Content:   "hello r1",
	}, priv)

	if err := VerifyNostrEvent(ev); err != nil {
		t.Fatalf("expected valid event to verify, got: %v", err)
	}

	// Tampered content -> ID mismatch
	badContent := *ev
	badContent.Content = "tampered"
	if err := VerifyNostrEvent(&badContent); err != ErrEventIDMismatch {
		t.Fatalf("expected ErrEventIDMismatch, got: %v", err)
	}

	// Forged signature with recomputed ID -> invalid sig
	badSig := *ev
	badSig.Content = "tampered-rehashed"
	badSig.ID = badSig.ComputeID()
	if err := VerifyNostrEvent(&badSig); err != ErrInvalidEventSig {
		t.Fatalf("expected ErrInvalidEventSig, got: %v", err)
	}

	// Unsigned / short sig -> invalid field
	unsigned := *ev
	unsigned.Sig = ""
	if err := VerifyNostrEvent(&unsigned); err != ErrInvalidEventField {
		t.Fatalf("expected ErrInvalidEventField for empty sig, got: %v", err)
	}

	// Excessive tags -> ErrEventTooManyTags
	manyTags := make([][]string, MaxEventTagCount+1)
	for i := range manyTags {
		manyTags[i] = []string{"t", "x"}
	}
	overTags := *ev
	overTags.Tags = manyTags
	if err := VerifyNostrEvent(&overTags); err != ErrEventTooManyTags {
		t.Fatalf("expected ErrEventTooManyTags, got: %v", err)
	}

	// Excessive content -> ErrEventContentTooBig
	bigEv := *ev
	bigEv.Content = strings.Repeat("a", MaxEventContentBytes+1)
	if err := VerifyNostrEvent(&bigEv); err != ErrEventContentTooBig {
		t.Fatalf("expected ErrEventContentTooBig, got: %v", err)
	}
}

func makeCustomGiftWrap(t *testing.T, recipientPub []byte, seal *models.Event) *models.Event {
	t.Helper()
	randPriv := make([]byte, 32)
	if _, err := rand.Read(randPriv); err != nil {
		t.Fatal(err)
	}
	randPub, err := PubKeyGen(randPriv)
	if err != nil {
		t.Fatal(err)
	}
	sealJSON, err := json.Marshal(seal)
	if err != nil {
		t.Fatal(err)
	}
	encSeal, err := AEADEncrypt(randPriv, recipientPub, string(sealJSON), NIP59OuterAEADDomain)
	if err != nil {
		t.Fatal(err)
	}
	gw := &models.Event{
		PubKey:    hex.EncodeToString(randPub),
		CreatedAt: time.Now().Unix(),
		Kind:      models.KIND_GIFT_WRAP,
		Tags:      [][]string{{"p", hex.EncodeToString(recipientPub)}},
		Content:   encSeal,
	}
	return MustSignEventForTest(gw, randPriv)
}

func TestUnwrapGiftPQ2_TwoStageAuthentication(t *testing.T) {
	alicePriv, alicePubHex := DeriveDeterministicTestKeypair("r1-gw-alice")
	bobPriv, _ := DeriveDeterministicTestKeypair("r1-gw-bob")
	bobPub, _ := PubKeyGen(bobPriv)
	_, malloryPubHex := DeriveDeterministicTestKeypair("r1-gw-mallory")

	// 1. Valid classic Gift Wrap: Rumor remains unsigned for deniability
	gwValid, err := WrapGift(alicePriv, bobPub, models.KIND_RUMOR, "hello classic", nil)
	if err != nil {
		t.Fatalf("WrapGift failed: %v", err)
	}
	senderPK, rumor, err := UnwrapGift(bobPriv, gwValid)
	if err != nil {
		t.Fatalf("UnwrapGift failed on valid classic wrap: %v", err)
	}
	if !strings.EqualFold(senderPK, alicePubHex) || rumor.Content != "hello classic" {
		t.Fatalf("unexpected unwrap result: sender=%s content=%q", senderPK, rumor.Content)
	}
	if rumor.Sig != "" {
		t.Fatalf("expected unsigned rumor for deniability, got sig=%q", rumor.Sig)
	}

	// 2. Forged outer signature rejected before decryption
	forgedOuter := *gwValid
	forgedOuter.Sig = strings.Repeat("00", 64)
	if _, _, err := UnwrapGift(bobPriv, &forgedOuter); err == nil {
		t.Fatal("expected forged outer Gift Wrap to be rejected")
	}

	// Helper to encrypt a rumor under Alice->Bob Seal key
	encryptRumor := func(r *models.Event) string {
		rJSON, _ := json.Marshal(r)
		enc, encErr := AEADEncrypt(alicePriv, bobPub, string(rJSON), NIP59SealAEADDomain)
		if encErr != nil {
			t.Fatal(encErr)
		}
		return enc
	}

	validRumor := &models.Event{
		PubKey:    alicePubHex,
		CreatedAt: time.Now().Unix(),
		Kind:      models.KIND_RUMOR,
		Tags:      [][]string{},
		Content:   "secret body",
	}
	validRumor.ID = validRumor.ComputeID()

	// 3. Unsigned Seal rejected
	unsignedSeal := &models.Event{
		PubKey:    alicePubHex,
		CreatedAt: time.Now().Unix(),
		Kind:      models.KIND_SEAL,
		Tags:      [][]string{},
		Content:   encryptRumor(validRumor),
	}
	unsignedSeal.ID = unsignedSeal.ComputeID()
	gwUnsignedSeal := makeCustomGiftWrap(t, bobPub, unsignedSeal)
	if _, _, err := UnwrapGift(bobPriv, gwUnsignedSeal); err == nil {
		t.Fatal("expected unsigned Seal to be rejected")
	}

	// 4. Cross-kind replay (signed Kind 1 used as Seal) rejected
	wrongKindSeal := MustSignEventForTest(&models.Event{
		CreatedAt: time.Now().Unix(),
		Kind:      1, // NOT KIND_SEAL (13)
		Tags:      [][]string{},
		Content:   encryptRumor(validRumor),
	}, alicePriv)
	gwWrongKind := makeCustomGiftWrap(t, bobPub, wrongKindSeal)
	if _, _, err := UnwrapGift(bobPriv, gwWrongKind); err == nil {
		t.Fatal("expected non-Kind-13 signed event used as Seal to be rejected")
	}

	// 5. Rumor pubkey != verified Seal pubkey rejected
	mismatchedRumor := &models.Event{
		PubKey:    malloryPubHex,
		CreatedAt: time.Now().Unix(),
		Kind:      models.KIND_RUMOR,
		Tags:      [][]string{},
		Content:   "spoofed rumor author",
	}
	mismatchedRumor.ID = mismatchedRumor.ComputeID()
	signedSealBadRumor := MustSignEventForTest(&models.Event{
		CreatedAt: time.Now().Unix(),
		Kind:      models.KIND_SEAL,
		Tags:      [][]string{},
		Content:   encryptRumor(mismatchedRumor),
	}, alicePriv)
	gwBadRumor := makeCustomGiftWrap(t, bobPub, signedSealBadRumor)
	if _, _, err := UnwrapGift(bobPriv, gwBadRumor); err == nil {
		t.Fatal("expected Rumor/Seal author mismatch to be rejected")
	}

	// 6. Case-insensitive Rumor pubkey equality accepted
	upperRumor := &models.Event{
		PubKey:    strings.ToUpper(alicePubHex),
		CreatedAt: time.Now().Unix(),
		Kind:      models.KIND_RUMOR,
		Tags:      [][]string{},
		Content:   "uppercase rumor pubkey",
	}
	upperRumor.ID = upperRumor.ComputeID()
	signedSealUpperRumor := MustSignEventForTest(&models.Event{
		CreatedAt: time.Now().Unix(),
		Kind:      models.KIND_SEAL,
		Tags:      [][]string{},
		Content:   encryptRumor(upperRumor),
	}, alicePriv)
	gwUpperRumor := makeCustomGiftWrap(t, bobPub, signedSealUpperRumor)
	if _, r, err := UnwrapGift(bobPriv, gwUpperRumor); err != nil || r.Content != "uppercase rumor pubkey" {
		t.Fatalf("expected case-insensitive Rumor pubkey to be accepted, got err=%v", err)
	}
}
