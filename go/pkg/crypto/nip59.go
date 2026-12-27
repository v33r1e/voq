package crypto

import (
	"crypto/mlkem"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"math/big"
	"strings"

	"nostr_bbs/pkg/clock"
	"nostr_bbs/pkg/models"
)

func wrapGiftInternal(senderPrivKey []byte, recipientPubKey []byte, rumorKind int, outerKind int, rumorContent string, rumorTags [][]string, outerTags [][]string) (*models.Event, error) {
	if len(senderPrivKey) != 32 || len(recipientPubKey) != 32 {
		return nil, errors.New("keys must be 32 bytes")
	}
	senderPubBytes, err := PubKeyGen(senderPrivKey)
	if err != nil {
		return nil, err
	}

	if rumorTags == nil {
		rumorTags = make([][]string, 0)
	}

	now := clock.Unix()

	// 1. Inner Rumor Event (Kind 14 by default, or specific rumor kind)
	if rumorKind == 0 {
		rumorKind = models.KIND_RUMOR
	}
	rumor := &models.Event{
		PubKey:    hex.EncodeToString(senderPubBytes),
		CreatedAt: now,
		Kind:      rumorKind,
		Tags:      rumorTags,
		Content:   rumorContent,
	}
	rumor.ID = rumor.ComputeID()
	rumorJSON, err := json.Marshal(rumor)
	if err != nil {
		return nil, err
	}

	// 2. Middle Seal Event (Kind 13) encrypted with sender's real private key (HKDF + AES-256-GCM)
	encRumor, err := AEADEncrypt(senderPrivKey, recipientPubKey, string(rumorJSON), NIP59SealAEADDomain)
	if err != nil {
		return nil, err
	}

	seal := &models.Event{
		PubKey:    hex.EncodeToString(senderPubBytes),
		CreatedAt: now,
		Kind:      models.KIND_SEAL,
		Tags:      [][]string{},
		Content:   encRumor,
	}
	seal.ID = seal.ComputeID()
	sealIDBytes, _ := hex.DecodeString(seal.ID)
	sealSigBytes, err := SchnorrSign(sealIDBytes, senderPrivKey, nil)
	if err != nil {
		return nil, err
	}
	seal.Sig = hex.EncodeToString(sealSigBytes)
	sealJSON, err := json.Marshal(seal)
	if err != nil {
		return nil, err
	}

	// 3. Outer Gift Wrap Event (Kind 1059 or custom outerKind) with a random throwaway key
	randPrivBytes := make([]byte, 32)
	if _, err := rand.Read(randPrivBytes); err != nil {
		return nil, err
	}
	randPubBytes, err := PubKeyGen(randPrivBytes)
	if err != nil {
		return nil, err
	}

	encSeal, err := AEADEncrypt(randPrivBytes, recipientPubKey, string(sealJSON), NIP59OuterAEADDomain)
	if err != nil {
		return nil, err
	}

	// For standard Gift Wrap (1059), apply minor timestamp jitter (0 to 60 seconds in the past)
	// For Ephemeral events (20000+), use current timestamp so relays accept and broadcast live events immediately
	evTime := now
	if outerKind == models.KIND_GIFT_WRAP || outerKind == 0 {
		maxJitter := big.NewInt(60)
		randJitter, _ := rand.Int(rand.Reader, maxJitter)
		evTime = now - randJitter.Int64()
	}

	targetOuterKind := outerKind
	if targetOuterKind == 0 {
		targetOuterKind = models.KIND_GIFT_WRAP
	}

	tags := [][]string{{"p", hex.EncodeToString(recipientPubKey)}}
	if len(outerTags) > 0 {
		tags = append(tags, outerTags...)
	}

	giftWrap := &models.Event{
		PubKey:    hex.EncodeToString(randPubBytes),
		CreatedAt: evTime,
		Kind:      targetOuterKind,
		Tags:      tags,
		Content:   encSeal,
	}
	giftWrap.ID = giftWrap.ComputeID()
	giftWrapIDBytes, _ := hex.DecodeString(giftWrap.ID)
	giftWrapSigBytes, err := SchnorrSign(giftWrapIDBytes, randPrivBytes, nil)
	if err != nil {
		return nil, err
	}
	giftWrap.Sig = hex.EncodeToString(giftWrapSigBytes)

	return giftWrap, nil
}

func wrapGiftPQInternal(senderPrivKey []byte, recipientPubKey []byte, recipientPQEncKey []byte, rumorKind int, outerKind int, rumorContent string, rumorTags [][]string, outerTags [][]string) (*models.Event, error) {
	if len(senderPrivKey) != 32 || len(recipientPubKey) != 32 {
		return nil, errors.New("keys must be 32 bytes")
	}
	if len(recipientPQEncKey) != PQEncapsulationKeySize768 {
		return nil, errors.New("invalid recipient ML-KEM-768 encapsulation key size")
	}
	senderPubBytes, err := PubKeyGen(senderPrivKey)
	if err != nil {
		return nil, err
	}

	if rumorTags == nil {
		rumorTags = make([][]string, 0)
	}
	hasPQTag := false
	for _, t := range rumorTags {
		if len(t) >= 1 && t[0] == "pq" {
			hasPQTag = true
			break
		}
	}
	if !hasPQTag {
		rumorTags = append(rumorTags, []string{"pq", "1"})
	}

	now := clock.Unix()

	// 1. Inner Rumor Event (Kind 14 by default, or specific rumor kind)
	if rumorKind == 0 {
		rumorKind = models.KIND_RUMOR
	}
	rumor := &models.Event{
		PubKey:    hex.EncodeToString(senderPubBytes),
		CreatedAt: now,
		Kind:      rumorKind,
		Tags:      rumorTags,
		Content:   rumorContent,
	}
	rumor.ID = rumor.ComputeID()
	rumorJSON, err := json.Marshal(rumor)
	if err != nil {
		return nil, err
	}

	// 2. ML-KEM-768 Encapsulation
	pqSecret, pqCiphertext, err := EncapsulatePQ(recipientPQEncKey)
	if err != nil {
		return nil, err
	}

	// 3. Middle Seal Event (Kind 13) encrypted with hybrid key (senderPrivKey + recipientPubKey + pqSecret)
	classicSealSecret, err := GetSharedSecret(senderPrivKey, recipientPubKey)
	if err != nil {
		return nil, err
	}
	hybridSealKey, err := DeriveHybridSecret(classicSealSecret, pqSecret, nil, "nostr-nip59-seal-pqc-v1")
	if err != nil {
		return nil, err
	}

	encRumor, err := EncryptPayloadGCM(hybridSealKey, rumorJSON)
	if err != nil {
		return nil, err
	}

	seal := &models.Event{
		PubKey:    hex.EncodeToString(senderPubBytes),
		CreatedAt: now,
		Kind:      models.KIND_SEAL,
		Tags:      [][]string{{"pq", "1"}},
		Content:   encRumor,
	}
	seal.ID = seal.ComputeID()
	sealIDBytes, _ := hex.DecodeString(seal.ID)
	sealSigBytes, err := SchnorrSign(sealIDBytes, senderPrivKey, nil)
	if err != nil {
		return nil, err
	}
	seal.Sig = hex.EncodeToString(sealSigBytes)
	sealJSON, err := json.Marshal(seal)
	if err != nil {
		return nil, err
	}

	// 4. Outer Gift Wrap Event (Kind 1059 or custom outerKind) with a random throwaway key
	randPrivBytes := make([]byte, 32)
	if _, err := rand.Read(randPrivBytes); err != nil {
		return nil, err
	}
	randPubBytes, err := PubKeyGen(randPrivBytes)
	if err != nil {
		return nil, err
	}

	classicOuterSecret, err := GetSharedSecret(randPrivBytes, recipientPubKey)
	if err != nil {
		return nil, err
	}
	hybridOuterKey, err := DeriveHybridSecret(classicOuterSecret, pqSecret, nil, "nostr-nip59-outer-pqc-v1")
	if err != nil {
		return nil, err
	}

	encSeal, err := EncryptPayloadGCM(hybridOuterKey, sealJSON)
	if err != nil {
		return nil, err
	}

	evTime := now
	if outerKind == models.KIND_GIFT_WRAP || outerKind == 0 {
		maxJitter := big.NewInt(60)
		randJitter, _ := rand.Int(rand.Reader, maxJitter)
		evTime = now - randJitter.Int64()
	}

	targetOuterKind := outerKind
	if targetOuterKind == 0 {
		targetOuterKind = models.KIND_GIFT_WRAP
	}

	tags := [][]string{
		{"p", hex.EncodeToString(recipientPubKey)},
		{"pq_ct", hex.EncodeToString(pqCiphertext)},
	}
	if len(outerTags) > 0 {
		tags = append(tags, outerTags...)
	}

	giftWrap := &models.Event{
		PubKey:    hex.EncodeToString(randPubBytes),
		CreatedAt: evTime,
		Kind:      targetOuterKind,
		Tags:      tags,
		Content:   encSeal,
	}
	giftWrap.ID = giftWrap.ComputeID()
	giftWrapIDBytes, _ := hex.DecodeString(giftWrap.ID)
	giftWrapSigBytes, err := SchnorrSign(giftWrapIDBytes, randPrivBytes, nil)
	if err != nil {
		return nil, err
	}
	giftWrap.Sig = hex.EncodeToString(giftWrapSigBytes)

	return giftWrap, nil
}

// WrapGiftWithOuterKind creates a classical NIP-59 Gift Wrap with a configurable outer kind (e.g. Kind 1059 or Kind 20004).
func WrapGiftWithOuterKind(senderPrivKey []byte, recipientPubKey []byte, rumorKind int, outerKind int, rumorContent string, rumorTags [][]string) (*models.Event, error) {
	return wrapGiftInternal(senderPrivKey, recipientPubKey, rumorKind, outerKind, rumorContent, rumorTags, nil)
}

// WrapGiftWithOuterTags creates a classical NIP-59 Gift Wrap with configurable outer kind and arbitrary outer tags (e.g. NIP-40 expiration).
func WrapGiftWithOuterTags(senderPrivKey []byte, recipientPubKey []byte, rumorKind int, outerKind int, rumorContent string, rumorTags [][]string, outerTags [][]string) (*models.Event, error) {
	return wrapGiftInternal(senderPrivKey, recipientPubKey, rumorKind, outerKind, rumorContent, rumorTags, outerTags)
}

// WrapGift creates a standard classical NIP-59 Gift Wrap (Kind 1059) containing a Seal (Kind 13) and Rumor (Kind 14).
func WrapGift(senderPrivKey []byte, recipientPubKey []byte, rumorKind int, rumorContent string, rumorTags [][]string) (*models.Event, error) {
	return wrapGiftInternal(senderPrivKey, recipientPubKey, rumorKind, models.KIND_GIFT_WRAP, rumorContent, rumorTags, nil)
}

// WrapGiftPQWithOuterKind creates a Post-Quantum hybrid NIP-59 Gift Wrap with a configurable outer kind (e.g. Kind 1059 or Kind 20004).
// It combines ML-KEM-768 key encapsulation with secp256k1 ECDH into a hybrid-encrypted envelope.
func WrapGiftPQWithOuterKind(senderPrivKey []byte, recipientPubKey []byte, recipientPQEncKey []byte, rumorKind int, outerKind int, rumorContent string, rumorTags [][]string) (*models.Event, error) {
	return wrapGiftPQInternal(senderPrivKey, recipientPubKey, recipientPQEncKey, rumorKind, outerKind, rumorContent, rumorTags, nil)
}

// WrapGiftPQWithOuterTags creates a Post-Quantum hybrid NIP-59 Gift Wrap with configurable outer tags (e.g. NIP-40 expiration).
func WrapGiftPQWithOuterTags(senderPrivKey []byte, recipientPubKey []byte, recipientPQEncKey []byte, rumorKind int, outerKind int, rumorContent string, rumorTags [][]string, outerTags [][]string) (*models.Event, error) {
	return wrapGiftPQInternal(senderPrivKey, recipientPubKey, recipientPQEncKey, rumorKind, outerKind, rumorContent, rumorTags, outerTags)
}

// WrapGiftPQ creates a standard Post-Quantum hybrid NIP-59 Gift Wrap (Kind 1059).
func WrapGiftPQ(senderPrivKey []byte, recipientPubKey []byte, recipientPQEncKey []byte, rumorKind int, rumorContent string, rumorTags [][]string) (*models.Event, error) {
	return wrapGiftPQInternal(senderPrivKey, recipientPubKey, recipientPQEncKey, rumorKind, models.KIND_GIFT_WRAP, rumorContent, rumorTags, nil)
}

func wrapGiftPQ2Internal(senderPrivKey []byte, recipientPubKey []byte, recipientPQEncKey []byte, recipientPQ2Alg string, recipientPQ2EncKey []byte, rumorKind int, outerKind int, rumorContent string, rumorTags [][]string, outerTags [][]string) (*models.Event, error) {
	// Graceful fallback to v1 dual-hybrid when secondary PQ key is absent.
	if recipientPQ2Alg == "" || len(recipientPQ2EncKey) == 0 {
		return wrapGiftPQInternal(senderPrivKey, recipientPubKey, recipientPQEncKey, rumorKind, outerKind, rumorContent, rumorTags, outerTags)
	}
	if len(senderPrivKey) != 32 || len(recipientPubKey) != 32 {
		return nil, errors.New("keys must be 32 bytes")
	}
	if len(recipientPQEncKey) != PQEncapsulationKeySize768 {
		return nil, errors.New("invalid recipient ML-KEM-768 encapsulation key size")
	}
	if !IsSupportedPQ2Alg(recipientPQ2Alg) {
		return nil, errors.New("unsupported secondary PQC algorithm: " + recipientPQ2Alg)
	}
	if len(recipientPQ2EncKey) != PQ2EncapsulationKeySize128 {
		return nil, errors.New("invalid recipient HQC-128 encapsulation key size")
	}

	senderPubBytes, err := PubKeyGen(senderPrivKey)
	if err != nil {
		return nil, err
	}

	if rumorTags == nil {
		rumorTags = make([][]string, 0)
	} else {
		rumorTags = append([][]string{}, rumorTags...)
	}
	hasPQTag := false
	for _, t := range rumorTags {
		if len(t) >= 1 && t[0] == "pq" {
			hasPQTag = true
			break
		}
	}
	if !hasPQTag {
		rumorTags = append(rumorTags, []string{"pq", "2", recipientPQ2Alg})
	}

	now := clock.Unix()

	// 1. Inner Rumor Event
	if rumorKind == 0 {
		rumorKind = models.KIND_RUMOR
	}
	rumor := &models.Event{
		PubKey:    hex.EncodeToString(senderPubBytes),
		CreatedAt: now,
		Kind:      rumorKind,
		Tags:      rumorTags,
		Content:   rumorContent,
	}
	rumor.ID = rumor.ComputeID()
	rumorJSON, err := json.Marshal(rumor)
	if err != nil {
		return nil, err
	}

	// 2. Dual Post-Quantum Encapsulation: ML-KEM-768 + HQC-128
	pq1Secret, pq1Ciphertext, err := EncapsulatePQ(recipientPQEncKey)
	if err != nil {
		return nil, err
	}
	pq2Secret, pq2Ciphertext, err := EncapsulatePQ2(recipientPQ2Alg, recipientPQ2EncKey)
	if err != nil {
		return nil, err
	}

	// 3. Middle Seal Event (Kind 13) encrypted with triple-hybrid key
	classicSealSecret, err := GetSharedSecret(senderPrivKey, recipientPubKey)
	if err != nil {
		return nil, err
	}
	hybridSealKey, err := DeriveTripleHybridSecret(classicSealSecret, pq1Secret, pq2Secret, pq1Ciphertext, pq2Ciphertext, nil, "nostr-nip59-seal-pqc-v2|"+recipientPQ2Alg)
	if err != nil {
		return nil, err
	}

	encRumor, err := EncryptPayloadGCM(hybridSealKey, rumorJSON)
	if err != nil {
		return nil, err
	}

	seal := &models.Event{
		PubKey:    hex.EncodeToString(senderPubBytes),
		CreatedAt: now,
		Kind:      models.KIND_SEAL,
		Tags:      [][]string{{"pq", "2", recipientPQ2Alg}},
		Content:   encRumor,
	}
	seal.ID = seal.ComputeID()
	sealIDBytes, _ := hex.DecodeString(seal.ID)
	sealSigBytes, err := SchnorrSign(sealIDBytes, senderPrivKey, nil)
	if err != nil {
		return nil, err
	}
	seal.Sig = hex.EncodeToString(sealSigBytes)
	sealJSON, err := json.Marshal(seal)
	if err != nil {
		return nil, err
	}

	// 4. Outer Gift Wrap Event with ephemeral key + triple-hybrid key
	randPrivBytes := make([]byte, 32)
	if _, err := rand.Read(randPrivBytes); err != nil {
		return nil, err
	}
	randPubBytes, err := PubKeyGen(randPrivBytes)
	if err != nil {
		return nil, err
	}

	classicOuterSecret, err := GetSharedSecret(randPrivBytes, recipientPubKey)
	if err != nil {
		return nil, err
	}
	hybridOuterKey, err := DeriveTripleHybridSecret(classicOuterSecret, pq1Secret, pq2Secret, pq1Ciphertext, pq2Ciphertext, nil, "nostr-nip59-outer-pqc-v2|"+recipientPQ2Alg)
	if err != nil {
		return nil, err
	}

	encSeal, err := EncryptPayloadGCM(hybridOuterKey, sealJSON)
	if err != nil {
		return nil, err
	}

	evTime := now
	if outerKind == models.KIND_GIFT_WRAP || outerKind == 0 {
		maxJitter := big.NewInt(60)
		randJitter, _ := rand.Int(rand.Reader, maxJitter)
		evTime = now - randJitter.Int64()
	}

	targetOuterKind := outerKind
	if targetOuterKind == 0 {
		targetOuterKind = models.KIND_GIFT_WRAP
	}

	tags := [][]string{
		{"p", hex.EncodeToString(recipientPubKey)},
		{"pq_ct", hex.EncodeToString(pq1Ciphertext)},
		{"pq2_ct", recipientPQ2Alg, EncodePQ2Base64(pq2Ciphertext)},
	}
	if len(outerTags) > 0 {
		tags = append(tags, outerTags...)
	}

	giftWrap := &models.Event{
		PubKey:    hex.EncodeToString(randPubBytes),
		CreatedAt: evTime,
		Kind:      targetOuterKind,
		Tags:      tags,
		Content:   encSeal,
	}
	giftWrap.ID = giftWrap.ComputeID()
	giftWrapIDBytes, _ := hex.DecodeString(giftWrap.ID)
	giftWrapSigBytes, err := SchnorrSign(giftWrapIDBytes, randPrivBytes, nil)
	if err != nil {
		return nil, err
	}
	giftWrap.Sig = hex.EncodeToString(giftWrapSigBytes)

	return giftWrap, nil
}

// WrapGiftPQ2 creates a triple-hybrid (secp256k1 + ML-KEM-768 + HQC-128) NIP-59 Gift Wrap (Kind 1059),
// automatically falling back to v1 dual-hybrid if recipientPQ2EncKey is empty.
func WrapGiftPQ2(senderPrivKey []byte, recipientPubKey []byte, recipientPQEncKey []byte, recipientPQ2Alg string, recipientPQ2EncKey []byte, rumorKind int, rumorContent string, rumorTags [][]string) (*models.Event, error) {
	return wrapGiftPQ2Internal(senderPrivKey, recipientPubKey, recipientPQEncKey, recipientPQ2Alg, recipientPQ2EncKey, rumorKind, models.KIND_GIFT_WRAP, rumorContent, rumorTags, nil)
}

// WrapGiftPQ2WithOuterKind creates a triple-hybrid NIP-59 Gift Wrap with a configurable outer kind.
func WrapGiftPQ2WithOuterKind(senderPrivKey []byte, recipientPubKey []byte, recipientPQEncKey []byte, recipientPQ2Alg string, recipientPQ2EncKey []byte, rumorKind int, outerKind int, rumorContent string, rumorTags [][]string) (*models.Event, error) {
	return wrapGiftPQ2Internal(senderPrivKey, recipientPubKey, recipientPQEncKey, recipientPQ2Alg, recipientPQ2EncKey, rumorKind, outerKind, rumorContent, rumorTags, nil)
}

// WrapGiftPQ2WithOuterTags creates a triple-hybrid NIP-59 Gift Wrap with configurable outer kind and outer tags.
func WrapGiftPQ2WithOuterTags(senderPrivKey []byte, recipientPubKey []byte, recipientPQEncKey []byte, recipientPQ2Alg string, recipientPQ2EncKey []byte, rumorKind int, outerKind int, rumorContent string, rumorTags [][]string, outerTags [][]string) (*models.Event, error) {
	return wrapGiftPQ2Internal(senderPrivKey, recipientPubKey, recipientPQEncKey, recipientPQ2Alg, recipientPQ2EncKey, rumorKind, outerKind, rumorContent, rumorTags, outerTags)
}

// UnwrapGiftPQ opens a NIP-59 Gift Wrap event (Kind 1059 / 20004 / 20059) using classical or v1 ML-KEM-768 keys.
func UnwrapGiftPQ(recipientPrivKey []byte, recipientPQDecapKey *mlkem.DecapsulationKey768, giftWrapEvent *models.Event) (string, *models.Event, bool, error) {
	return UnwrapGiftPQ2(recipientPrivKey, recipientPQDecapKey, nil, giftWrapEvent)
}

// verifySealEvent enforces mandatory Seal (Kind 13) canonical ID and BIP-340 Schnorr
// authentication before decrypting the inner Rumor.
func verifySealEvent(seal *models.Event) ([]byte, error) {
	if seal == nil {
		return nil, errors.New("nil seal event")
	}
	if seal.Kind != models.KIND_SEAL {
		return nil, errors.New("invalid seal kind: expected Kind 13")
	}
	if seal.Sig == "" {
		return nil, errors.New("missing seal signature")
	}
	if err := VerifyNostrEvent(seal); err != nil {
		return nil, errors.New("invalid seal signature or ID: " + err.Error())
	}
	realSenderPubBytes, err := hex.DecodeString(seal.PubKey)
	if err != nil || len(realSenderPubBytes) != 32 {
		return nil, errors.New("invalid sender pubkey in seal")
	}
	return realSenderPubBytes, nil
}

// UnwrapGiftPQ2 opens a NIP-59 Gift Wrap event supporting classical, v1 dual-hybrid (ML-KEM-768),
// and v2 triple-hybrid (ML-KEM-768 + HQC-128) envelopes.
// Returns (realSenderPK, rumorEvent, isPQC, error).
func UnwrapGiftPQ2(recipientPrivKey []byte, recipientPQDecapKey *mlkem.DecapsulationKey768, recipientPQ2DecapKey *PQ2DecapsulationKey, giftWrapEvent *models.Event) (string, *models.Event, bool, error) {
	if giftWrapEvent == nil || (giftWrapEvent.Kind != models.KIND_GIFT_WRAP && giftWrapEvent.Kind != models.KIND_EPHEMERAL_DM && giftWrapEvent.Kind != 20059) {
		return "", nil, false, errors.New("event is not a Gift Wrap (Kind 1059 / 20004 / 20059)")
	}
	if len(recipientPrivKey) != 32 {
		return "", nil, false, errors.New("recipient private key must be 32 bytes")
	}
	if err := VerifyNostrEvent(giftWrapEvent); err != nil {
		return "", nil, false, errors.New("outer gift wrap authentication failed: " + err.Error())
	}

	ephemeralPubBytes, err := hex.DecodeString(giftWrapEvent.PubKey)
	if err != nil || len(ephemeralPubBytes) != 32 {
		return "", nil, false, errors.New("invalid ephemeral pubkey in gift wrap")
	}

	var pqCTHex string
	var pq2Alg, pq2CTB64 string
	for _, tag := range giftWrapEvent.Tags {
		if len(tag) >= 2 && tag[0] == "pq_ct" && pqCTHex == "" {
			pqCTHex = tag[1]
		} else if len(tag) >= 3 && tag[0] == "pq2_ct" && pq2Alg == "" {
			pq2Alg = tag[1]
			pq2CTB64 = tag[2]
		}
	}

	if pqCTHex != "" {
		// Post-Quantum Gift Wrap (v1 dual-hybrid or v2 triple-hybrid)
		if recipientPQDecapKey == nil {
			return "", nil, true, errors.New("event is protected with ML-KEM-768 PQC, but no decapsulation key was provided")
		}

		pqCTBytes, err := hex.DecodeString(pqCTHex)
		if err != nil || len(pqCTBytes) != PQCiphertextSize768 {
			return "", nil, true, errors.New("invalid post-quantum ciphertext in gift wrap")
		}

		var pq2CTBytes []byte
		var pq2Secret []byte
		isTriple := pq2Alg != "" || pq2CTB64 != ""
		if isTriple {
			if !IsSupportedPQ2Alg(pq2Alg) {
				return "", nil, true, errors.New("unsupported secondary PQC algorithm in gift wrap: " + pq2Alg)
			}
			if recipientPQ2DecapKey == nil {
				return "", nil, true, errors.New("event is protected with secondary PQC (" + pq2Alg + "), but no decapsulation key was provided")
			}
			pq2CTBytes, err = DecodePQ2CiphertextBase64(pq2Alg, pq2CTB64)
			if err != nil {
				return "", nil, true, errors.New("invalid secondary post-quantum ciphertext in gift wrap: " + err.Error())
			}
		}

		pqSecret, err := DecapsulatePQ(recipientPQDecapKey, pqCTBytes)
		if err != nil {
			return "", nil, true, errors.New("failed to decapsulate post-quantum secret: " + err.Error())
		}

		if isTriple {
			pq2Secret, err = DecapsulatePQ2(recipientPQ2DecapKey, pq2Alg, pq2CTBytes)
			if err != nil {
				return "", nil, true, errors.New("failed to decapsulate secondary post-quantum secret: " + err.Error())
			}
		}

		// 1. Decrypt Outer Gift Wrap
		classicOuterSecret, err := GetSharedSecret(recipientPrivKey, ephemeralPubBytes)
		if err != nil {
			return "", nil, true, err
		}
		var hybridOuterKey []byte
		if isTriple {
			hybridOuterKey, err = DeriveTripleHybridSecret(classicOuterSecret, pqSecret, pq2Secret, pqCTBytes, pq2CTBytes, nil, "nostr-nip59-outer-pqc-v2|"+pq2Alg)
		} else {
			hybridOuterKey, err = DeriveHybridSecret(classicOuterSecret, pqSecret, nil, "nostr-nip59-outer-pqc-v1")
		}
		if err != nil {
			return "", nil, true, err
		}

		sealJSONBytes, err := DecryptPayloadGCM(hybridOuterKey, giftWrapEvent.Content)
		if err != nil {
			return "", nil, true, errors.New("failed to decrypt PQC gift wrap outer layer: " + err.Error())
		}

		var seal models.Event
		if err := json.Unmarshal(sealJSONBytes, &seal); err != nil {
			return "", nil, true, errors.New("failed to parse inner seal event: " + err.Error())
		}

		realSenderPubBytes, err := verifySealEvent(&seal)
		if err != nil {
			return "", nil, true, err
		}

		// 2. Decrypt Middle Seal
		classicSealSecret, err := GetSharedSecret(recipientPrivKey, realSenderPubBytes)
		if err != nil {
			return "", nil, true, err
		}
		var hybridSealKey []byte
		if isTriple {
			hybridSealKey, err = DeriveTripleHybridSecret(classicSealSecret, pqSecret, pq2Secret, pqCTBytes, pq2CTBytes, nil, "nostr-nip59-seal-pqc-v2|"+pq2Alg)
		} else {
			hybridSealKey, err = DeriveHybridSecret(classicSealSecret, pqSecret, nil, "nostr-nip59-seal-pqc-v1")
		}
		if err != nil {
			return "", nil, true, err
		}

		rumorJSONBytes, err := DecryptPayloadGCM(hybridSealKey, seal.Content)
		if err != nil {
			return "", nil, true, errors.New("failed to decrypt PQC seal content: " + err.Error())
		}

		var rumor models.Event
		if err := json.Unmarshal(rumorJSONBytes, &rumor); err != nil {
			return "", nil, true, errors.New("failed to parse inner rumor: " + err.Error())
		}
		if !strings.EqualFold(rumor.PubKey, seal.PubKey) {
			return "", nil, true, errors.New("rumor pubkey does not match verified seal pubkey")
		}

		return seal.PubKey, &rumor, true, nil
	}

	// Classical NIP-59 Gift Wrap (HKDF + AES-256-GCM)
	// 1. Decrypt Outer Gift Wrap to obtain Seal JSON
	sealJSONStr, err := AEADDecrypt(recipientPrivKey, ephemeralPubBytes, giftWrapEvent.Content, NIP59OuterAEADDomain)
	if err != nil {
		return "", nil, false, errors.New("failed to decrypt gift wrap: " + err.Error())
	}

	var seal models.Event
	if err := json.Unmarshal([]byte(sealJSONStr), &seal); err != nil {
		return "", nil, false, errors.New("failed to parse inner seal event: " + err.Error())
	}

	realSenderPubBytes, err := verifySealEvent(&seal)
	if err != nil {
		return "", nil, false, err
	}

	// 2. Decrypt Middle Seal to obtain Rumor JSON
	rumorJSONStr, err := AEADDecrypt(recipientPrivKey, realSenderPubBytes, seal.Content, NIP59SealAEADDomain)
	if err != nil {
		return "", nil, false, errors.New("failed to decrypt seal content: " + err.Error())
	}

	var rumor models.Event
	if err := json.Unmarshal([]byte(rumorJSONStr), &rumor); err != nil {
		return "", nil, false, errors.New("failed to parse inner rumor: " + err.Error())
	}
	if !strings.EqualFold(rumor.PubKey, seal.PubKey) {
		return "", nil, false, errors.New("rumor pubkey does not match verified seal pubkey")
	}

	return seal.PubKey, &rumor, false, nil
}

// UnwrapGift opens a NIP-59 Gift Wrap event (Kind 1059 / 20004 / 20059), verifying and decrypting the inner Seal (Kind 13)
// and Rumor (Kind 14). It returns the real authenticated sender's pubkey and the inner Rumor event.
func UnwrapGift(recipientPrivKey []byte, giftWrapEvent *models.Event) (string, *models.Event, error) {
	senderPK, rumor, _, err := UnwrapGiftPQ(recipientPrivKey, nil, giftWrapEvent)
	return senderPK, rumor, err
}
