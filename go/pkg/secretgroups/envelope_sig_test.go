package secretgroups

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"nostr_bbs/pkg/crypto"
	"nostr_bbs/pkg/models"
)

func genTestKeypair(t *testing.T) (privHex, pubHex string) {
	t.Helper()
	priv := make([]byte, 32)
	if _, err := rand.Read(priv); err != nil {
		t.Fatalf("rand.Read: %v", err)
	}
	pub, err := crypto.PubKeyGen(priv)
	if err != nil {
		t.Fatalf("PubKeyGen: %v", err)
	}
	return hex.EncodeToString(priv), hex.EncodeToString(pub)
}

func TestSecretGroups_InnerEnvelopeSig_CryptoAndOmitempty(t *testing.T) {
	alicePriv, alicePub := genTestKeypair(t)
	_, bobPub := genTestKeypair(t)

	env := &EncryptedGroupEnvelope{
		Version:    1,
		GroupID:    "grp_sig_test_1",
		SenderPK:   alicePub,
		SenderNick: "Alice",
		Seq:        42,
		Timestamp:  1797289000,
		Type:       "file",
		Content:    "secret report",
		File: &FileAttachmentNotice{
			StreamID:     "stream_1",
			FileName:     "report.pdf",
			FileSize:     123456,
			SHA256:       strings.Repeat("ab", 32),
			StreamKeyHex: strings.Repeat("cd", 32),
			ThumbB64:     "dGh1bWI=",
		},
	}

	// 1. Valid signing & verification
	if err := SignGroupEnvelope(env, 3, 7, alicePriv); err != nil {
		t.Fatalf("SignGroupEnvelope failed: %v", err)
	}
	if len(env.AuthorSig) != 128 {
		t.Fatalf("expected 128-hex sig, got len=%d", len(env.AuthorSig))
	}
	if !VerifyGroupEnvelopeSig(env, 3, 7) {
		t.Fatal("expected valid inner signature to verify")
	}

	// 2. Cross-generation and cross-step replay rejected
	if VerifyGroupEnvelopeSig(env, 4, 7) {
		t.Fatal("expected cross-generation replay to fail verification")
	}
	if VerifyGroupEnvelopeSig(env, 3, 8) {
		t.Fatal("expected cross-step replay to fail verification")
	}

	// 3. Field tampering rejected (GroupID, Content, Type, SenderPK, File.SHA256)
	tampered := *env
	tampered.GroupID = "grp_other"
	if VerifyGroupEnvelopeSig(&tampered, 3, 7) {
		t.Fatal("expected cross-group replay to fail verification")
	}
	tampered = *env
	tampered.Content = "tampered report"
	if VerifyGroupEnvelopeSig(&tampered, 3, 7) {
		t.Fatal("expected tampered Content to fail verification")
	}
	tampered = *env
	tampered.Type = "leave"
	if VerifyGroupEnvelopeSig(&tampered, 3, 7) {
		t.Fatal("expected tampered Type to fail verification")
	}
	tampered = *env
	tampered.SenderPK = bobPub
	if VerifyGroupEnvelopeSig(&tampered, 3, 7) {
		t.Fatal("expected mismatched SenderPK to fail verification")
	}
	tamperedFile := *env.File
	tamperedFile.SHA256 = strings.Repeat("00", 32)
	tampered = *env
	tampered.File = &tamperedFile
	if VerifyGroupEnvelopeSig(&tampered, 3, 7) {
		t.Fatal("expected tampered File.SHA256 to fail verification")
	}

	// 4. omitempty JSON persistence: omitted when false/empty
	sg := &SecretGroup{ID: "g1", Title: "Legacy"}
	b, err := json.Marshal(sg)
	if err != nil {
		t.Fatalf("json.Marshal(SecretGroup): %v", err)
	}
	if strings.Contains(string(b), "require_env_sig") {
		t.Fatalf("expected require_env_sig to be omitted when false, got: %s", string(b))
	}
	unsignedEnv := &EncryptedGroupEnvelope{Version: 1, GroupID: "g1", SenderPK: alicePub, Type: "text", Content: "hi"}
	eb, err := json.Marshal(unsignedEnv)
	if err != nil {
		t.Fatalf("json.Marshal(unsignedEnv): %v", err)
	}
	if strings.Contains(string(eb), `"sig"`) {
		t.Fatalf("expected sig to be omitted when empty, got: %s", string(eb))
	}
}

func TestSecretGroups_InnerEnvelopeSig_ManagerEnforcement(t *testing.T) {
	alicePriv, alicePub := crypto.DeriveDeterministicTestKeypair("envsig-21-alice")
	bobPriv, bobPub := crypto.DeriveDeterministicTestKeypair("envsig-21-bob")
	malloryPriv, malloryPub := crypto.DeriveDeterministicTestKeypair("envsig-21-mallory")

	var mu sync.Mutex
	var aliceOut []*models.Event
	aliceMgr := NewManager(t.TempDir(), "alice", hex.EncodeToString(alicePriv), alicePub, "Alice", func(ev *models.Event) error {
		mu.Lock()
		aliceOut = append(aliceOut, ev)
		mu.Unlock()
		return nil
	})
	bobMgr := NewManager(t.TempDir(), "bob", hex.EncodeToString(bobPriv), bobPub, "Bob", func(ev *models.Event) error {
		return nil
	})
	malloryMgr := NewManager(t.TempDir(), "mallory", hex.EncodeToString(malloryPriv), malloryPub, "Mallory", func(ev *models.Event) error {
		return nil
	})

	// Create a group and invite Bob & Mallory
	gAlice, err := aliceMgr.CreateGroup("Sig Enforcement Group")
	if err != nil {
		t.Fatalf("CreateGroup failed: %v", err)
	}
	if err := aliceMgr.InviteMember(gAlice.ID, bobPub); err != nil {
		t.Fatalf("InviteMember(Bob) failed: %v", err)
	}
	if err := aliceMgr.InviteMember(gAlice.ID, malloryPub); err != nil {
		t.Fatalf("InviteMember(Mallory) failed: %v", err)
	}

	// Deliver invites to Bob and Mallory
	mu.Lock()
	wraps := append([]*models.Event(nil), aliceOut...)
	aliceOut = nil
	mu.Unlock()
	for _, ev := range wraps {
		if sender, rumor, err := crypto.UnwrapGift(bobPriv, ev); err == nil {
			bobMgr.HandleIncomingGiftWrap(sender, rumor)
		}
		if sender, rumor, err := crypto.UnwrapGift(malloryPriv, ev); err == nil {
			malloryMgr.HandleIncomingGiftWrap(sender, rumor)
		}
	}
	if bobMgr.GetGroup(gAlice.ID) == nil || malloryMgr.GetGroup(gAlice.ID) == nil {
		t.Fatal("Bob or Mallory did not receive group invite")
	}

	baseLen := len(bobMgr.GetMessages(gAlice.ID))

	// 1. Legitimate signed text from Alice -> outer event is ephemeral, inner sig verifies at Bob.
	if _, err := aliceMgr.SendMessage(gAlice.ID, "Hello from real Alice"); err != nil {
		t.Fatalf("Alice SendMessage failed: %v", err)
	}
	mu.Lock()
	aliceEv := aliceOut[len(aliceOut)-1]
	aliceOut = nil
	mu.Unlock()
	if strings.EqualFold(aliceEv.PubKey, alicePub) {
		t.Fatal("expected outer Kind 42 event to be ephemerally signed, not Alice's real pubkey")
	}
	if !bobMgr.HandleIncomingEvent(aliceEv) {
		t.Fatal("Bob failed to handle legitimate signed text from Alice")
	}
	hist := bobMgr.GetMessages(gAlice.ID)
	if len(hist) != baseLen+1 || hist[len(hist)-1].Text != "Hello from real Alice" {
		t.Fatalf("expected 1 new message from Alice (total %d), got len=%d", baseLen+1, len(hist))
	}

	// Helper: Mallory clones her local copy of the group (which holds Alice's SenderChain key!)
	// and crafts a ratcheted Kind 42 event with hdr.SenderPK = Alice, env.SenderPK = Alice.
	craftInsiderSpoof := func(env EncryptedGroupEnvelope) *models.Event {
		t.Helper()
		malloryMgr.mu.Lock()
		mg := malloryMgr.groups[gAlice.ID]
		// Deep-copy group + Alice's sender chain at Bob's current expected step
		bobMgr.mu.RLock()
		bg := bobMgr.groups[gAlice.ID]
		aliceChainCopy := *bg.SenderChains[strings.ToLower(alicePub)]
		bobMgr.mu.RUnlock()

		fakeG := &SecretGroup{
			ID:              mg.ID,
			MasterSecretHex: mg.MasterSecretHex,
			Generation:      mg.Generation,
			SenderChains: map[string]*SenderChainState{
				strings.ToLower(alicePub): &aliceChainCopy,
			},
		}
		malloryMgr.mu.Unlock()

		envJSON, err := json.Marshal(env)
		if err != nil {
			t.Fatalf("marshal spoof env: %v", err)
		}
		now := time.Now()
		enc, topic, err := encryptGroupEnvelopeLocked(fakeG, alicePub, envJSON, now)
		if err != nil {
			t.Fatalf("encryptGroupEnvelopeLocked spoof: %v", err)
		}
		ev, err := createSignedEphemeralEventAt(KindSecretGroupMessage, [][]string{{"t", topic}}, base64.StdEncoding.EncodeToString(enc), now.Unix())
		if err != nil {
			t.Fatalf("createSignedEphemeralEventAt: %v", err)
		}
		return ev
	}

	// 2. Insider attack with FORGED signature (Mallory signs Alice's envelope with Mallory's privkey):
	//    MUST be rejected even when require_env_sig == false!
	forgedTextEnv := EncryptedGroupEnvelope{
		Version:    1,
		GroupID:    gAlice.ID,
		SenderPK:   alicePub,
		SenderNick: "Alice",
		Seq:        uint64(time.Now().UnixNano()),
		Timestamp:  time.Now().Unix(),
		Type:       "text",
		Content:    "Mallory impersonating Alice with forged sig",
	}
	if err := SignGroupEnvelope(&forgedTextEnv, gAlice.Generation, 1, hex.EncodeToString(malloryPriv)); err != nil {
		t.Fatalf("SignGroupEnvelope(mallory): %v", err)
	}
	forgedEv := craftInsiderSpoof(forgedTextEnv)
	bobMgr.HandleIncomingEvent(forgedEv)
	if got := bobMgr.GetMessages(gAlice.ID); len(got) != baseLen+1 {
		t.Fatalf("expected forged-sig text to be rejected (len=%d), got len=%d", baseLen+1, len(got))
	}

	// 3. Insider attack with STRIPPED signature (sig == "") on legacy group (require_env_sig == false):
	//    Accepted for v1.0.79/v1.0.80 unsigned compatibility.
	unsignedCompatEnv := EncryptedGroupEnvelope{
		Version:    1,
		GroupID:    gAlice.ID,
		SenderPK:   alicePub,
		SenderNick: "Alice",
		Seq:        uint64(time.Now().UnixNano()) + 1,
		Timestamp:  time.Now().Unix(),
		Type:       "text",
		Content:    "Legacy v1.0.80 unsigned message",
	}
	unsignedCompatEv := craftInsiderSpoof(unsignedCompatEnv)
	bobMgr.HandleIncomingEvent(unsignedCompatEv)
	if got := bobMgr.GetMessages(gAlice.ID); len(got) != baseLen+2 || got[len(got)-1].Text != "Legacy v1.0.80 unsigned message" {
		t.Fatalf("expected unsigned legacy message accepted when require_env_sig=false, got len=%d", len(got))
	}

	// 4. Enable require_env_sig == true on Bob's group:
	//    Insider attack with STRIPPED signature (sig == "") for both "text" and "leave" MUST be rejected!
	bobMgr.mu.Lock()
	bobMgr.groups[gAlice.ID].RequireEnvSig = true
	bobMgr.mu.Unlock()

	strippedTextEnv := EncryptedGroupEnvelope{
		Version:    1,
		GroupID:    gAlice.ID,
		SenderPK:   alicePub,
		SenderNick: "Alice",
		Seq:        uint64(time.Now().UnixNano()) + 2,
		Timestamp:  time.Now().Unix(),
		Type:       "text",
		Content:    "Mallory stripped sig text",
	}
	bobMgr.HandleIncomingEvent(craftInsiderSpoof(strippedTextEnv))
	if got := bobMgr.GetMessages(gAlice.ID); len(got) != baseLen+2 {
		t.Fatalf("expected unsigned text rejected when require_env_sig=true (len=%d), got len=%d", baseLen+2, len(got))
	}

	strippedLeaveEnv := EncryptedGroupEnvelope{
		Version:    1,
		GroupID:    gAlice.ID,
		SenderPK:   alicePub,
		SenderNick: "Alice",
		Seq:        uint64(time.Now().UnixNano()) + 3,
		Timestamp:  time.Now().Unix(),
		Type:       "leave",
		Content:    "Member left group",
	}
	bobMgr.HandleIncomingEvent(craftInsiderSpoof(strippedLeaveEnv))
	// Give any hypothetical async rekey goroutine a brief moment
	time.Sleep(30 * time.Millisecond)
	gBobAfter := bobMgr.GetGroup(gAlice.ID)
	if _, stillMember := gBobAfter.Members[alicePub]; !stillMember {
		t.Fatal("Alice was kicked by Mallory's unsigned spoofed leave in strict-sig group!")
	}
}

func TestSecretGroups_InnerEnvelopeSig_GovernanceAndAntiDowngrade(t *testing.T) {
	alicePriv, alicePub := crypto.DeriveDeterministicTestKeypair("envsig-22-alice")
	bobPriv, bobPub := crypto.DeriveDeterministicTestKeypair("envsig-22-bob")

	var mu sync.Mutex
	var aliceOut []*models.Event
	var bobOut []*models.Event
	aliceMgr := NewManager(t.TempDir(), "alice", hex.EncodeToString(alicePriv), alicePub, "Alice", func(ev *models.Event) error {
		mu.Lock()
		aliceOut = append(aliceOut, ev)
		mu.Unlock()
		return nil
	})
	bobMgr := NewManager(t.TempDir(), "bob", hex.EncodeToString(bobPriv), bobPub, "Bob", func(ev *models.Event) error {
		mu.Lock()
		bobOut = append(bobOut, ev)
		mu.Unlock()
		return nil
	})

	deliverAll := func(events []*models.Event, targetPriv []byte, targetMgr *Manager) {
		for _, ev := range events {
			if sender, rumor, err := crypto.UnwrapGift(targetPriv, ev); err == nil {
				targetMgr.HandleIncomingGiftWrap(sender, rumor)
			}
		}
	}

	// 1. New v2 group defaults to RequireEnvSig == true and propagates via InviteMember & pure PCS rekey.
	gV2, err := aliceMgr.CreateGroupV2("Strict V2 Group")
	if err != nil {
		t.Fatalf("CreateGroupV2 failed: %v", err)
	}
	if !gV2.RequireEnvSig {
		t.Fatal("expected CreateGroupV2 to set RequireEnvSig=true")
	}
	if err := aliceMgr.InviteMember(gV2.ID, bobPub); err != nil {
		t.Fatalf("InviteMember(Bob) failed: %v", err)
	}
	mu.Lock()
	wraps := append([]*models.Event(nil), aliceOut...)
	aliceOut = nil
	mu.Unlock()
	deliverAll(wraps, bobPriv, bobMgr)

	gBobV2 := bobMgr.GetGroup(gV2.ID)
	if gBobV2 == nil || !gBobV2.RequireEnvSig {
		t.Fatalf("expected Bob to receive RequireEnvSig=true on v2 invite, got %+v", gBobV2)
	}

	prevGen := gBobV2.Generation

	// Bob (non-admin) triggers pure PCS rekey -> must preserve RequireEnvSig == true and be accepted by Alice.
	bobMgr.mu.Lock()
	bobMgr.epochMaxMessages = 1
	bobMgr.fallbackGraceMessages = 0
	bobMgr.groups[gV2.ID].EpochMsgCount = 2
	bobMgr.mu.Unlock()
	rotated, err := bobMgr.MaybePeriodicRekey(gV2.ID)
	if err != nil || !rotated {
		t.Fatalf("Bob MaybePeriodicRekey(pure PCS) failed: rotated=%v err=%v", rotated, err)
	}
	mu.Lock()
	bobWraps := append([]*models.Event(nil), bobOut...)
	bobOut = nil
	mu.Unlock()
	deliverAll(bobWraps, alicePriv, aliceMgr)

	gAliceAfterPCS := aliceMgr.GetGroup(gV2.ID)
	if gAliceAfterPCS.Generation != prevGen+1 || !gAliceAfterPCS.RequireEnvSig {
		t.Fatalf("expected pure PCS rekey to advance generation (%d -> %d) and preserve RequireEnvSig=true, got gen=%d req=%v",
			prevGen, prevGen+1, gAliceAfterPCS.Generation, gAliceAfterPCS.RequireEnvSig)
	}

	// 2. Anti-downgrade: even a forged rekey with require_env_sig=false and higher generation / earlier CreatedAt
	//    MUST be rejected before tie-breaking!
	downgradeSec := make([]byte, 32)
	_, _ = rand.Read(downgradeSec)
	downgradePayload := GroupRekeyPayload{
		Type:               RekeyPayloadType,
		GroupID:            gV2.ID,
		Title:              gV2.Title,
		NewMasterSecretHex: hex.EncodeToString(downgradeSec),
		Generation:         gAliceAfterPCS.Generation + 1,
		RulesVersion:       RulesVersionV2,
		RequireEnvSig:      false,
		SenderPK:           alicePub,
		SenderNick:         "Alice",
		CreatedAt:          1,
		Members:            gAliceAfterPCS.Members,
	}
	dgJSON, _ := json.Marshal(downgradePayload)
	dgRumor := &models.Event{
		PubKey:    alicePub,
		CreatedAt: 1,
		Kind:      14,
		Content:   string(dgJSON),
	}
	bobMgr.HandleIncomingGiftWrap(alicePub, dgRumor)
	gBobAfterDG := bobMgr.GetGroup(gV2.ID)
	if !gBobAfterDG.RequireEnvSig || gBobAfterDG.Generation != gAliceAfterPCS.Generation {
		t.Fatalf("downgrade rekey should have been rejected, got gen=%d req=%v", gBobAfterDG.Generation, gBobAfterDG.RequireEnvSig)
	}

	// 3. Existing v1 group -> upgraded to v2 (RequireEnvSig stays false) -> non-admin toggle rejected -> admin EnableGroupEnvSig succeeds.
	gV1, err := aliceMgr.CreateGroup("Legacy V1 Group")
	if err != nil {
		t.Fatalf("CreateGroup failed: %v", err)
	}
	if gV1.RequireEnvSig {
		t.Fatal("expected v1 group to have RequireEnvSig=false")
	}
	if err := aliceMgr.EnableGroupEnvSig(gV1.ID); err == nil {
		t.Fatal("expected EnableGroupEnvSig on v1 group to fail")
	}
	if err := aliceMgr.InviteMember(gV1.ID, bobPub); err != nil {
		t.Fatalf("InviteMember(Bob, v1) failed: %v", err)
	}
	mu.Lock()
	wraps = append([]*models.Event(nil), aliceOut...)
	aliceOut = nil
	mu.Unlock()
	deliverAll(wraps, bobPriv, bobMgr)

	// Upgrade v1 -> v2 (RequireEnvSig remains false for backwards compatibility)
	if err := aliceMgr.UpgradeGroupToV2(gV1.ID); err != nil {
		t.Fatalf("UpgradeGroupToV2 failed: %v", err)
	}
	mu.Lock()
	wraps = append([]*models.Event(nil), aliceOut...)
	aliceOut = nil
	mu.Unlock()
	deliverAll(wraps, bobPriv, bobMgr)

	if bobMgr.GetGroup(gV1.ID).EffectiveRulesVersion() != RulesVersionV2 || bobMgr.GetGroup(gV1.ID).RequireEnvSig {
		t.Fatalf("expected upgraded v2 group to have RequireEnvSig=false initially")
	}

	// Non-admin Bob cannot call EnableGroupEnvSig
	if err := bobMgr.EnableGroupEnvSig(gV1.ID); err == nil {
		t.Fatal("expected non-admin Bob EnableGroupEnvSig to fail")
	}

	// Non-admin Bob forging a require_env_sig=true rekey is rejected by Alice
	forgedEnableSec := make([]byte, 32)
	_, _ = rand.Read(forgedEnableSec)
	forgedEnablePayload := GroupRekeyPayload{
		Type:               RekeyPayloadType,
		GroupID:            gV1.ID,
		Title:              gV1.Title,
		NewMasterSecretHex: hex.EncodeToString(forgedEnableSec),
		Generation:         aliceMgr.GetGroup(gV1.ID).Generation + 1,
		RulesVersion:       RulesVersionV2,
		RequireEnvSig:      true,
		SenderPK:           bobPub,
		SenderNick:         "Bob",
		CreatedAt:          time.Now().Unix(),
		Members:            aliceMgr.GetGroup(gV1.ID).Members,
	}
	feJSON, _ := json.Marshal(forgedEnablePayload)
	aliceMgr.HandleIncomingGiftWrap(bobPub, &models.Event{
		PubKey:    bobPub,
		CreatedAt: time.Now().Unix(),
		Kind:      14,
		Content:   string(feJSON),
	})
	if aliceMgr.GetGroup(gV1.ID).RequireEnvSig {
		t.Fatal("non-admin forged require_env_sig=true rekey was accepted!")
	}

	// Admin Alice enables strict signatures -> propagates to Bob
	if err := aliceMgr.EnableGroupEnvSig(gV1.ID); err != nil {
		t.Fatalf("admin EnableGroupEnvSig failed: %v", err)
	}
	mu.Lock()
	wraps = append([]*models.Event(nil), aliceOut...)
	aliceOut = nil
	mu.Unlock()
	deliverAll(wraps, bobPriv, bobMgr)

	if !aliceMgr.GetGroup(gV1.ID).RequireEnvSig || !bobMgr.GetGroup(gV1.ID).RequireEnvSig {
		t.Fatalf("expected both Alice and Bob to have RequireEnvSig=true after admin EnableGroupEnvSig")
	}
}

