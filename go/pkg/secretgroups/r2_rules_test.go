package secretgroups

import (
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

func TestSecretGroups_R2_OmittedFieldsDefaultAndV1Persistence(t *testing.T) {
	alicePriv, alicePub := crypto.DeriveDeterministicTestKeypair("r2-t1-alice")
	bobPriv, bobPub := crypto.DeriveDeterministicTestKeypair("r2-t1-bob")
	carolPriv, carolPub := crypto.DeriveDeterministicTestKeypair("r2-t1-carol")

	// 1. Existing v1 persisted JSON without rules_version loads unchanged and defaults to rules_version: 1.
	legacyJSON := `{
		"id": "grp_legacy_v1",
		"title": "Legacy Group",
		"master_secret_hex": "` + strings.Repeat("aa", 32) + `",
		"created_at": 1700000000,
		"created_by": "` + alicePub + `",
		"members": {
			"` + alicePub + `": {"pubkey":"` + alicePub + `","nick":"Alice","joined_at":1700000000,"role":"admin"},
			"` + bobPub + `": {"pubkey":"` + bobPub + `","nick":"Bob","joined_at":1700000001,"role":"member"}
		},
		"generation": 2
	}`
	var loaded SecretGroup
	if err := json.Unmarshal([]byte(legacyJSON), &loaded); err != nil {
		t.Fatalf("failed to unmarshal legacy v1 JSON: %v", err)
	}
	if loaded.RulesVersion != 0 {
		t.Fatalf("expected raw RulesVersion=0 for omitted field, got %d", loaded.RulesVersion)
	}
	if loaded.EffectiveRulesVersion() != RulesVersionV1 {
		t.Fatalf("expected EffectiveRulesVersion()=1, got %d", loaded.EffectiveRulesVersion())
	}
	if loaded.CreatedBy != alicePub || loaded.Generation != 2 || len(loaded.Members) != 2 {
		t.Fatalf("legacy fields altered on load: createdBy=%s gen=%d members=%d", loaded.CreatedBy, loaded.Generation, len(loaded.Members))
	}

	// Verify omitempty on v1 SecretGroup JSON does not emit rules_version when 0.
	reMarshaled, err := json.Marshal(&loaded)
	if err != nil {
		t.Fatalf("failed to re-marshal v1 group: %v", err)
	}
	if strings.Contains(string(reMarshaled), `"rules_version"`) {
		t.Fatalf("expected rules_version to be omitted for v1 zero value, got: %s", string(reMarshaled))
	}

	// 2. Canonical CreatedBy survives secondary invitations (Alice -> Bob -> Carol).
	var bobGiftWraps []*models.Event
	aliceMgr := NewManager(t.TempDir(), "alice", hex.EncodeToString(alicePriv), alicePub, "Alice", func(ev *models.Event) error {
		bobGiftWraps = append(bobGiftWraps, ev)
		return nil
	})
	var carolGiftWraps []*models.Event
	bobMgr := NewManager(t.TempDir(), "bob", hex.EncodeToString(bobPriv), bobPub, "Bob", func(ev *models.Event) error {
		carolGiftWraps = append(carolGiftWraps, ev)
		return nil
	})
	carolMgr := NewManager(t.TempDir(), "carol", hex.EncodeToString(carolPriv), carolPub, "Carol", nil)

	gAlice, err := aliceMgr.CreateGroup("Test CreatedBy Propagation")
	if err != nil {
		t.Fatalf("CreateGroup failed: %v", err)
	}
	if gAlice.EffectiveRulesVersion() != RulesVersionV1 {
		t.Fatalf("expected default CreateGroup to be v1, got %d", gAlice.EffectiveRulesVersion())
	}

	if err := aliceMgr.InviteMember(gAlice.ID, bobPub); err != nil {
		t.Fatalf("Alice InviteMember(Bob) failed: %v", err)
	}
	if len(bobGiftWraps) == 0 {
		t.Fatal("expected gift wrap to Bob")
	}
	// Deliver Alice's invite to Bob
	senderPK, rumor, err := crypto.UnwrapGift(bobPriv, bobGiftWraps[0])
	if err != nil {
		t.Fatalf("Bob UnwrapGift failed: %v", err)
	}
	if !bobMgr.HandleIncomingGiftWrap(senderPK, rumor) {
		t.Fatal("Bob failed to handle invite")
	}
	gBob := bobMgr.GetGroup(gAlice.ID)
	if gBob == nil || gBob.CreatedBy != alicePub {
		t.Fatalf("Bob group missing or wrong CreatedBy: %+v", gBob)
	}

	// Bob (secondary inviter) invites Carol
	if err := bobMgr.InviteMember(gAlice.ID, carolPub); err != nil {
		t.Fatalf("Bob InviteMember(Carol) failed: %v", err)
	}
	if len(carolGiftWraps) == 0 {
		t.Fatal("expected gift wrap from Bob to Carol")
	}
	// Find the invite gift wrap addressed to Carol
	deliveredToCarol := false
	for _, ev := range carolGiftWraps {
		if spk, rmr, uerr := crypto.UnwrapGift(carolPriv, ev); uerr == nil {
			if carolMgr.HandleIncomingGiftWrap(spk, rmr) {
				deliveredToCarol = true
				break
			}
		}
	}
	if !deliveredToCarol {
		t.Fatal("Carol did not receive Bob's invite")
	}
	gCarol := carolMgr.GetGroup(gAlice.ID)
	if gCarol == nil {
		t.Fatal("Carol did not join group")
	}
	if gCarol.CreatedBy != alicePub {
		t.Fatalf("expected Carol's CreatedBy to be canonical creator Alice (%s), got %s", alicePub, gCarol.CreatedBy)
	}

	// 3. Legacy invite without created_by falls back to InviterPK.
	legacyInv := GroupInvitePayload{
		Type:            InvitePayloadType,
		GroupID:         "grp_legacy_inv_fallback",
		Title:           "Legacy Fallback",
		MasterSecretHex: strings.Repeat("bb", 32),
		InviterPK:       bobPub,
		InviterNick:     "Bob",
		CreatedAt:       time.Now().Unix(),
	}
	legacyInvBytes, _ := json.Marshal(legacyInv)
	carolMgr.HandleIncomingGiftWrap(bobPub, &models.Event{
		PubKey:    bobPub,
		CreatedAt: time.Now().Unix(),
		Kind:      models.KIND_RUMOR,
		Content:   string(legacyInvBytes),
	})
	gFallback := carolMgr.GetGroup("grp_legacy_inv_fallback")
	if gFallback == nil {
		t.Fatal("legacy invite fallback failed")
	}
	if gFallback.CreatedBy != bobPub {
		t.Fatalf("expected CreatedBy fallback to InviterPK (%s), got %s", bobPub, gFallback.CreatedBy)
	}
	if gFallback.EffectiveRulesVersion() != RulesVersionV1 {
		t.Fatalf("expected v1 rules version for legacy invite, got %d", gFallback.EffectiveRulesVersion())
	}

	// 4. InvitePayloadTypeV2 initializes rules_version: 2.
	v2Inv := GroupInvitePayload{
		Type:            InvitePayloadTypeV2,
		GroupID:         "grp_v2_invite_test",
		Title:           "V2 Group",
		MasterSecretHex: strings.Repeat("cc", 32),
		RulesVersion:    RulesVersionV2,
		InviterPK:       alicePub,
		InviterNick:     "Alice",
		CreatedBy:       alicePub,
		CreatedAt:       time.Now().Unix(),
		Members: map[string]*GroupMember{
			alicePub: {PubKey: alicePub, Nick: "Alice", Role: "admin"},
			carolPub: {PubKey: carolPub, Nick: "Carol", Role: "member"},
		},
	}
	v2InvBytes, _ := json.Marshal(v2Inv)
	carolMgr.HandleIncomingGiftWrap(alicePub, &models.Event{
		PubKey:    alicePub,
		CreatedAt: time.Now().Unix(),
		Kind:      models.KIND_RUMOR,
		Content:   string(v2InvBytes),
	})
	gV2 := carolMgr.GetGroup("grp_v2_invite_test")
	if gV2 == nil {
		t.Fatal("v2 invite failed to join group")
	}
	if gV2.EffectiveRulesVersion() != RulesVersionV2 {
		t.Fatalf("expected rules_version=2, got %d", gV2.EffectiveRulesVersion())
	}
	if gV2.CreatedBy != alicePub {
		t.Fatalf("expected CreatedBy=%s, got %s", alicePub, gV2.CreatedBy)
	}
}

func TestSecretGroups_R2_PreTiebreakNormalizationKickedFounderAndKind42Spoof(t *testing.T) {
	alicePriv, alicePub := crypto.DeriveDeterministicTestKeypair("r2-t2-alice")
	bobPriv, bobPub := crypto.DeriveDeterministicTestKeypair("r2-t2-bob")
	malloryPriv, malloryPub := crypto.DeriveDeterministicTestKeypair("r2-t2-mallory")
	outsiderPriv, outsiderPub := crypto.DeriveDeterministicTestKeypair("r2-t2-outsider")
	_ = bobPriv
	_ = malloryPriv
	_ = outsiderPriv

	var published []*models.Event
	aliceMgr := NewManager(t.TempDir(), "alice", hex.EncodeToString(alicePriv), alicePub, "Alice", func(ev *models.Event) error {
		published = append(published, ev)
		return nil
	})

	g, err := aliceMgr.CreateGroup("Hardened V2")
	if err != nil {
		t.Fatalf("CreateGroup failed: %v", err)
	}
	now := time.Now().Unix()
	aliceMgr.mu.Lock()
	g.RulesVersion = RulesVersionV2
	g.Generation = 5
	g.EpochRekeyCreatedAt = 1000
	g.EpochRekeySenderPK = alicePub
	g.Members[bobPub] = &GroupMember{PubKey: bobPub, Nick: "Bob", JoinedAt: now, Role: "member"}
	g.Members[malloryPub] = &GroupMember{PubKey: malloryPub, Nick: "Mallory", JoinedAt: now, Role: "member"}
	// Re-init ratchet so Bob and Mallory have sender chains in Gen 5
	epochRoot := make([]byte, 32)
	for i := range epochRoot {
		epochRoot[i] = byte(i + 1)
	}
	initEpochRatchetLocked(g, epochRoot)
	origSecret := g.MasterSecretHex
	origGraceLen := len(g.GraceSecrets)
	aliceMgr.mu.Unlock()

	// 1. Losing tie-break mutation attempt by non-admin Bob (Gen 5, CreatedAt 2000 > 1000) trying to add outsider
	losingMut := GroupRekeyPayload{
		Type:               RekeyPayloadType,
		GroupID:            g.ID,
		Title:              g.Title,
		NewMasterSecretHex: strings.Repeat("55", 32),
		Generation:         5,
		RulesVersion:       RulesVersionV2,
		SenderPK:           bobPub,
		CreatedAt:          2000,
		Members: map[string]*GroupMember{
			alicePub:    {PubKey: alicePub, Nick: "Alice", Role: "admin"},
			bobPub:      {PubKey: bobPub, Nick: "Bob", Role: "member"},
			malloryPub:  {PubKey: malloryPub, Nick: "Mallory", Role: "member"},
			outsiderPub: {PubKey: outsiderPub, Nick: "Outsider", Role: "member"},
		},
	}
	b, _ := json.Marshal(losingMut)
	aliceMgr.HandleIncomingGiftWrap(bobPub, &models.Event{PubKey: bobPub, CreatedAt: now, Kind: models.KIND_RUMOR, Content: string(b)})
	aliceMgr.mu.RLock()
	if _, injected := g.Members[outsiderPub]; injected {
		aliceMgr.mu.RUnlock()
		t.Fatal("losing tie-break mutation injected outsider into v2 Members")
	}
	if len(g.GraceSecrets) != origGraceLen || g.Generation != 5 || g.MasterSecretHex != origSecret {
		aliceMgr.mu.RUnlock()
		t.Fatalf("losing tie-break unauthorized mutation mutated grace secrets or gen: grace=%d gen=%d", len(g.GraceSecrets), g.Generation)
	}
	aliceMgr.mu.RUnlock()
	if len(published) != 0 {
		t.Fatalf("losing tie-break unauthorized mutation triggered healRekey (%d published)", len(published))
	}

	// 2. Uppercase map keys + invalid role ("owner") rejected; ExcludedPK present in Members rejected
	badRole := GroupRekeyPayload{
		Type:               RekeyPayloadType,
		GroupID:            g.ID,
		Title:              g.Title,
		NewMasterSecretHex: strings.Repeat("66", 32),
		Generation:         6,
		RulesVersion:       RulesVersionV2,
		SenderPK:           alicePub,
		CreatedAt:          now,
		Members: map[string]*GroupMember{
			strings.ToUpper(alicePub): {PubKey: alicePub, Nick: "Alice", Role: "owner"},
			bobPub:                    {PubKey: bobPub, Nick: "Bob", Role: "member"},
		},
	}
	b, _ = json.Marshal(badRole)
	aliceMgr.HandleIncomingGiftWrap(alicePub, &models.Event{PubKey: alicePub, CreatedAt: now, Kind: models.KIND_RUMOR, Content: string(b)})
	if aliceMgr.GetGroup(g.ID).Generation != 5 {
		t.Fatal("rekey with invalid role 'owner' should be rejected")
	}

	exclStillInMembers := GroupRekeyPayload{
		Type:               RekeyPayloadType,
		GroupID:            g.ID,
		Title:              g.Title,
		NewMasterSecretHex: strings.Repeat("67", 32),
		Generation:         6,
		RulesVersion:       RulesVersionV2,
		ExcludedPK:         malloryPub,
		SenderPK:           alicePub,
		CreatedAt:          now,
		Members: map[string]*GroupMember{
			alicePub:   {PubKey: alicePub, Nick: "Alice", Role: "admin"},
			bobPub:     {PubKey: bobPub, Nick: "Bob", Role: "member"},
			malloryPub: {PubKey: malloryPub, Nick: "Mallory", Role: "member"},
		},
	}
	b, _ = json.Marshal(exclStillInMembers)
	aliceMgr.HandleIncomingGiftWrap(alicePub, &models.Event{PubKey: alicePub, CreatedAt: now, Kind: models.KIND_RUMOR, Content: string(b)})
	if aliceMgr.GetGroup(g.ID).Generation != 5 {
		t.Fatal("rekey with ExcludedPK still inside Members should be rejected")
	}

	// Valid uppercase key normalization on pure PCS rekey from Bob succeeds
	upperPCS := GroupRekeyPayload{
		Type:               RekeyPayloadType,
		GroupID:            g.ID,
		Title:              g.Title,
		NewMasterSecretHex: strings.Repeat("68", 32),
		Generation:         6,
		RulesVersion:       RulesVersionV2,
		SenderPK:           bobPub,
		CreatedAt:          now,
		Members: map[string]*GroupMember{
			" " + strings.ToUpper(alicePub) + " ": {PubKey: alicePub, Nick: "Alice", Role: "admin"},
			strings.ToUpper(bobPub):               {PubKey: bobPub, Nick: "Bob", Role: "member"},
			malloryPub:                            {PubKey: malloryPub, Nick: "Mallory", Role: "member"},
		},
	}
	b, _ = json.Marshal(upperPCS)
	aliceMgr.HandleIncomingGiftWrap(bobPub, &models.Event{PubKey: bobPub, CreatedAt: now, Kind: models.KIND_RUMOR, Content: string(b)})
	if aliceMgr.GetGroup(g.ID).Generation != 6 {
		t.Fatalf("expected valid pure PCS rekey with uppercase keys to advance to Gen 6, got %d", aliceMgr.GetGroup(g.ID).Generation)
	}

	// 3. Spoofed Kind 42 "leave" and "text" envelopes: Mallory encrypts under Mallory's ratchet chain
	//    while setting inner env.SenderPK = alicePub (or bobPub).
	aliceMgr.mu.Lock()
	// Snapshot Mallory's sender chain to craft a ratcheted Kind 42 event from Mallory's key
	malloryChainCopy := *g.SenderChains[malloryPub]
	fakeGroup := &SecretGroup{
		ID:              g.ID,
		MasterSecretHex: g.MasterSecretHex,
		Generation:      g.Generation,
		SenderChains:    map[string]*SenderChainState{malloryPub: &malloryChainCopy},
	}
	spoofLeaveEnv := EncryptedGroupEnvelope{
		Version:    1,
		GroupID:    g.ID,
		SenderPK:   bobPub, // SPOOFED as Bob!
		SenderNick: "Bob",
		Seq:        1,
		Timestamp:  now,
		Type:       "leave",
		Content:    "Member left group",
	}
	spoofLeaveJSON, _ := json.Marshal(spoofLeaveEnv)
	encLeave, topicLeave, encErr := encryptGroupEnvelopeLocked(fakeGroup, malloryPub, spoofLeaveJSON, time.Unix(now, 0))
	aliceMgr.mu.Unlock()
	if encErr != nil {
		t.Fatalf("encryptGroupEnvelopeLocked failed: %v", encErr)
	}
	evLeave, err := createSignedEphemeralEventAt(KindSecretGroupMessage, [][]string{{"t", topicLeave}}, base64.StdEncoding.EncodeToString(encLeave), now)
	if err != nil {
		t.Fatalf("createSignedEphemeralEventAt failed: %v", err)
	}
	aliceMgr.HandleIncomingEvent(evLeave)
	time.Sleep(50 * time.Millisecond)
	aliceMgr.mu.RLock()
	if _, bobStillHere := g.Members[bobPub]; !bobStillHere {
		aliceMgr.mu.RUnlock()
		t.Fatal("spoofed Kind 42 'leave' envelope kicked Bob!")
	}
	genAfterSpoof := g.Generation
	aliceMgr.mu.RUnlock()
	if genAfterSpoof != 6 {
		t.Fatalf("spoofed Kind 42 'leave' triggered rekey (gen=%d)", genAfterSpoof)
	}

	// Spoofed Kind 42 "text" envelope
	spoofTextEnv := EncryptedGroupEnvelope{
		Version:    1,
		GroupID:    g.ID,
		SenderPK:   bobPub, // SPOOFED as Bob!
		SenderNick: "Bob",
		Seq:        2,
		Timestamp:  now + 1,
		Type:       "text",
		Content:    "I am totally Bob",
	}
	spoofTextJSON, _ := json.Marshal(spoofTextEnv)
	encText, topicText, encErr := encryptGroupEnvelopeLocked(fakeGroup, malloryPub, spoofTextJSON, time.Unix(now+1, 0))
	if encErr != nil {
		t.Fatalf("encryptGroupEnvelopeLocked text failed: %v", encErr)
	}
	evText, _ := createSignedEphemeralEventAt(KindSecretGroupMessage, [][]string{{"t", topicText}}, base64.StdEncoding.EncodeToString(encText), now+1)
	aliceMgr.HandleIncomingEvent(evText)
	for _, msg := range aliceMgr.GetMessages(g.ID) {
		if msg.Text == "I am totally Bob" {
			t.Fatal("spoofed Kind 42 text message was accepted!")
		}
	}

	// 4. Kicked founder cannot rekey via legacy g.CreatedBy bypass
	bobMgr := NewManager(t.TempDir(), "bob", hex.EncodeToString(bobPriv), bobPub, "Bob", nil)
	bobMgr.mu.Lock()
	bobMgr.groups["grp_kicked_founder"] = &SecretGroup{
		ID:              "grp_kicked_founder",
		Title:           "No Founder Bypass",
		MasterSecretHex: strings.Repeat("aa", 32),
		CreatedBy:       alicePub, // Alice was the original founder
		Generation:      3,
		RulesVersion:    RulesVersionV2,
		Members: map[string]*GroupMember{
			bobPub: {PubKey: bobPub, Nick: "Bob", Role: "admin"}, // Alice is NO LONGER in Members!
		},
	}
	bobMgr.mu.Unlock()
	founderRekey := GroupRekeyPayload{
		Type:               RekeyPayloadType,
		GroupID:            "grp_kicked_founder",
		Title:              "Hijacked",
		NewMasterSecretHex: strings.Repeat("99", 32),
		Generation:         4,
		RulesVersion:       RulesVersionV2,
		SenderPK:           alicePub,
		CreatedAt:          now,
		Members: map[string]*GroupMember{
			alicePub: {PubKey: alicePub, Nick: "Alice", Role: "admin"},
			bobPub:   {PubKey: bobPub, Nick: "Bob", Role: "member"},
		},
	}
	b, _ = json.Marshal(founderRekey)
	bobMgr.HandleIncomingGiftWrap(alicePub, &models.Event{PubKey: alicePub, CreatedAt: now, Kind: models.KIND_RUMOR, Content: string(b)})
	gKF := bobMgr.GetGroup("grp_kicked_founder")
	if gKF.Generation != 3 || gKF.Title != "No Founder Bypass" {
		t.Fatalf("kicked founder bypassed active membership check via CreatedBy (gen=%d title=%q)", gKF.Generation, gKF.Title)
	}
}

func TestSecretGroups_R2_GovernanceRolesLeaveAndUpgradePreemption(t *testing.T) {
	alicePriv, alicePub := crypto.DeriveDeterministicTestKeypair("r2-t3-alice")
	bobPriv, bobPub := crypto.DeriveDeterministicTestKeypair("r2-t3-bob")
	carolPriv, carolPub := crypto.DeriveDeterministicTestKeypair("r2-t3-carol")
	davePriv, davePub := crypto.DeriveDeterministicTestKeypair("r2-t3-dave")
	_ = davePriv

	var busMu sync.Mutex
	var aliceBus, bobBus, carolBus []*models.Event
	aliceMgr := NewManager(t.TempDir(), "alice", hex.EncodeToString(alicePriv), alicePub, "Alice", func(ev *models.Event) error {
		busMu.Lock()
		aliceBus = append(aliceBus, ev)
		busMu.Unlock()
		return nil
	})
	bobMgr := NewManager(t.TempDir(), "bob", hex.EncodeToString(bobPriv), bobPub, "Bob", func(ev *models.Event) error {
		busMu.Lock()
		bobBus = append(bobBus, ev)
		busMu.Unlock()
		return nil
	})
	carolMgr := NewManager(t.TempDir(), "carol", hex.EncodeToString(carolPriv), carolPub, "Carol", func(ev *models.Event) error {
		busMu.Lock()
		carolBus = append(carolBus, ev)
		busMu.Unlock()
		return nil
	})

	takeBus := func(bus *[]*models.Event) []*models.Event {
		busMu.Lock()
		out := append([]*models.Event(nil), (*bus)...)
		*bus = nil
		busMu.Unlock()
		return out
	}

	deliverWraps := func(bus []*models.Event, recipPriv []byte, recipMgr *Manager) int {
		delivered := 0
		for _, ev := range bus {
			if spk, rmr, err := crypto.UnwrapGift(recipPriv, ev); err == nil {
				if recipMgr.HandleIncomingGiftWrap(spk, rmr) {
					delivered++
				}
			}
		}
		return delivered
	}

	// --- Part A: CreateGroupV2, Invite/Remove/Promote/Demote, Last-Admin Leave Guard ---
	gV2, err := aliceMgr.CreateGroupV2("V2 Council")
	if err != nil {
		t.Fatalf("CreateGroupV2 failed: %v", err)
	}
	if gV2.EffectiveRulesVersion() != RulesVersionV2 {
		t.Fatalf("expected rules_version=2, got %d", gV2.EffectiveRulesVersion())
	}

	if err := aliceMgr.InviteMember(gV2.ID, bobPub); err != nil {
		t.Fatalf("Admin Alice InviteMember(Bob) failed: %v", err)
	}
	if deliverWraps(takeBus(&aliceBus), bobPriv, bobMgr) == 0 {
		t.Fatal("Bob did not receive v2 invite")
	}

	if bobMgr.GetGroup(gV2.ID) == nil || bobMgr.GetGroup(gV2.ID).EffectiveRulesVersion() != RulesVersionV2 {
		t.Fatal("Bob did not join as v2")
	}

	// Non-admin Bob cannot invite Dave, remove Alice, or promote/demote
	if err := bobMgr.InviteMember(gV2.ID, davePub); err == nil {
		t.Fatal("non-admin Bob should not be allowed to invite in v2")
	}
	if err := bobMgr.RemoveMember(gV2.ID, alicePub); err == nil {
		t.Fatal("non-admin Bob should not be allowed to remove in v2")
	}
	if err := bobMgr.PromoteAdmin(gV2.ID, bobPub); err == nil {
		t.Fatal("non-admin Bob should not be allowed to promote in v2")
	}

	// Admin Alice cannot demote or remove herself as the last admin, and LeaveGroup returns ErrLastAdminHandoverRequired
	if err := aliceMgr.DemoteAdmin(gV2.ID, alicePub); err == nil {
		t.Fatal("should reject demoting last admin")
	}
	if err := aliceMgr.RemoveMember(gV2.ID, alicePub); err == nil {
		t.Fatal("should reject removing last admin")
	}
	if !aliceMgr.IsLastAdmin(gV2.ID) {
		t.Fatal("expected IsLastAdmin(gV2.ID) == true for Alice")
	}
	if err := aliceMgr.LeaveGroup(gV2.ID); err != ErrLastAdminHandoverRequired {
		t.Fatalf("expected ErrLastAdminHandoverRequired, got %v", err)
	}

	// Admin Alice promotes Bob -> now 2 admins
	if err := aliceMgr.PromoteAdmin(gV2.ID, bobPub); err != nil {
		t.Fatalf("PromoteAdmin(Bob) failed: %v", err)
	}
	if deliverWraps(takeBus(&aliceBus), bobPriv, bobMgr) == 0 {
		t.Fatal("Bob did not receive promote rekey")
	}
	if bobMgr.GetGroup(gV2.ID).Members[bobPub].Role != "admin" {
		t.Fatal("Bob's role was not updated to admin")
	}
	if aliceMgr.IsLastAdmin(gV2.ID) {
		t.Fatal("Alice should no longer be last admin after promoting Bob")
	}

	// Admin Bob invites Carol
	if err := bobMgr.InviteMember(gV2.ID, carolPub); err != nil {
		t.Fatalf("Co-admin Bob InviteMember(Carol) failed: %v", err)
	}
	bobSent := takeBus(&bobBus)
	deliverWraps(bobSent, carolPriv, carolMgr)
	deliverWraps(bobSent, alicePriv, aliceMgr)
	if carolMgr.GetGroup(gV2.ID) == nil {
		t.Fatal("Carol did not join v2 group via co-admin Bob")
	}

	// Downgrade 2 -> 1 rekey rejected
	downgrade := GroupRekeyPayload{
		Type:               RekeyPayloadType,
		GroupID:            gV2.ID,
		Title:              gV2.Title,
		NewMasterSecretHex: strings.Repeat("d1", 32),
		Generation:         aliceMgr.GetGroup(gV2.ID).Generation + 1,
		RulesVersion:       RulesVersionV1,
		SenderPK:           alicePub,
		CreatedAt:          time.Now().Unix(),
		Members:            cloneMembersLocked(aliceMgr.GetGroup(gV2.ID).Members),
	}
	dgBytes, _ := json.Marshal(downgrade)
	genBeforeDG := bobMgr.GetGroup(gV2.ID).Generation
	bobMgr.HandleIncomingGiftWrap(alicePub, &models.Event{PubKey: alicePub, CreatedAt: time.Now().Unix(), Kind: models.KIND_RUMOR, Content: string(dgBytes)})
	if bobMgr.GetGroup(gV2.ID).Generation != genBeforeDG || bobMgr.GetGroup(gV2.ID).EffectiveRulesVersion() != RulesVersionV2 {
		t.Fatal("downgrade 2 -> 1 rekey was not rejected")
	}

	// Non-admin Carol piggybacking hidden title change onto PCS rekey is rejected
	badPCS := GroupRekeyPayload{
		Type:               RekeyPayloadType,
		GroupID:            gV2.ID,
		Title:              "Hijacked Title",
		NewMasterSecretHex: strings.Repeat("d2", 32),
		Generation:         bobMgr.GetGroup(gV2.ID).Generation + 1,
		RulesVersion:       RulesVersionV2,
		SenderPK:           carolPub,
		CreatedAt:          time.Now().Unix(),
		Members:            cloneMembersLocked(bobMgr.GetGroup(gV2.ID).Members),
	}
	bpBytes, _ := json.Marshal(badPCS)
	bobMgr.HandleIncomingGiftWrap(carolPub, &models.Event{PubKey: carolPub, CreatedAt: time.Now().Unix(), Kind: models.KIND_RUMOR, Content: string(bpBytes)})
	if bobMgr.GetGroup(gV2.ID).Title == "Hijacked Title" {
		t.Fatal("non-admin piggybacked title edit onto PCS rekey was accepted")
	}

	// Admin Alice demotes Bob -> Bob back to member
	if err := aliceMgr.DemoteAdmin(gV2.ID, bobPub); err != nil {
		t.Fatalf("DemoteAdmin(Bob) failed: %v", err)
	}
	aliceSent := takeBus(&aliceBus)
	deliverWraps(aliceSent, bobPriv, bobMgr)
	deliverWraps(aliceSent, carolPriv, carolMgr)
	if bobMgr.GetGroup(gV2.ID).Members[bobPub].Role != "member" {
		t.Fatal("Bob was not demoted to member")
	}

	// Voluntary leave by non-admin Carol:
	// - Non-admin Bob removes Carol locally WITHOUT publishing an ExcludedPK rekey
	// - Admin Alice triggers RekeyGroupOnMemberLeave
	if err := carolMgr.LeaveGroup(gV2.ID); err != nil {
		t.Fatalf("Carol LeaveGroup failed: %v", err)
	}
	carolSent := takeBus(&carolBus)
	if len(carolSent) == 0 {
		t.Fatal("expected Carol to publish Kind 42 leave event")
	}
	leaveEv := carolSent[len(carolSent)-1]
	takeBus(&bobBus)
	takeBus(&aliceBus)
	bobMgr.HandleIncomingEvent(leaveEv)
	aliceMgr.HandleIncomingEvent(leaveEv)
	time.Sleep(150 * time.Millisecond)

	if len(takeBus(&bobBus)) != 0 {
		t.Fatal("non-admin Bob should NOT broadcast rekey on voluntary leave")
	}
	if _, still := bobMgr.GetGroup(gV2.ID).Members[carolPub]; still {
		t.Fatal("non-admin Bob should remove departed Carol locally")
	}
	if len(takeBus(&aliceBus)) == 0 {
		t.Fatal("admin Alice should broadcast rekey on Carol's voluntary leave")
	}

	// --- Part B: Manual UpgradeGroupToV2 with secondary-invited Carol (legacy CreatedBy == Bob) & PCS race preemption ---
	takeBus(&aliceBus)
	takeBus(&bobBus)
	takeBus(&carolBus)

	gV1, err := aliceMgr.CreateGroup("Legacy V1 Group")
	if err != nil {
		t.Fatalf("CreateGroup failed: %v", err)
	}
	if err := aliceMgr.InviteMember(gV1.ID, bobPub); err != nil {
		t.Fatalf("Alice InviteMember(Bob) failed: %v", err)
	}
	deliverWraps(takeBus(&aliceBus), bobPriv, bobMgr)

	// Simulate legacy v1.0.79 secondary invite from Bob to Carol (omitting CreatedBy so Carol's CreatedBy == Bob!)
	bobMgr.mu.RLock()
	gbV1 := bobMgr.groups[gV1.ID]
	legacySecInvite := GroupInvitePayload{
		Type:            InvitePayloadType,
		GroupID:         gV1.ID,
		Title:           gbV1.Title,
		MasterSecretHex: gbV1.MasterSecretHex,
		Generation:      gbV1.Generation,
		SenderChains:    cloneSenderChainsLocked(gbV1.SenderChains),
		InviterPK:       bobPub,
		InviterNick:     "Bob",
		// CreatedBy omitted intentionally (legacy v1.0.79 behavior)
		CreatedAt: time.Now().Unix(),
		Members: map[string]*GroupMember{
			alicePub: {PubKey: alicePub, Nick: "Alice", Role: "admin"},
			bobPub:   {PubKey: bobPub, Nick: "Bob", Role: "member"},
			carolPub: {PubKey: carolPub, Nick: "Carol", Role: "member"},
		},
	}
	bobMgr.mu.RUnlock()
	lsiBytes, _ := json.Marshal(legacySecInvite)
	carolMgr.HandleIncomingGiftWrap(bobPub, &models.Event{PubKey: bobPub, CreatedAt: time.Now().Unix(), Kind: models.KIND_RUMOR, Content: string(lsiBytes)})

	gCarolV1 := carolMgr.GetGroup(gV1.ID)
	if gCarolV1 == nil || gCarolV1.CreatedBy != bobPub {
		t.Fatalf("expected Carol's legacy CreatedBy == Bob, got %+v", gCarolV1)
	}

	// 1. Non-admin Bob attempts to upgrade v1 -> v2 on Carol (even though Carol's CreatedBy == Bob!) -> MUST BE REJECTED!
	if err := bobMgr.UpgradeGroupToV2(gV1.ID); err == nil {
		t.Fatal("non-admin Bob should be rejected locally by UpgradeGroupToV2")
	}
	spoofUpgrade := GroupRekeyPayload{
		Type:               RekeyPayloadType,
		GroupID:            gV1.ID,
		Title:              gV1.Title,
		NewMasterSecretHex: strings.Repeat("e1", 32),
		Generation:         gCarolV1.Generation + 1,
		RulesVersion:       RulesVersionV2,
		SenderPK:           bobPub,
		CreatedAt:          time.Now().Unix(),
		Members:            cloneMembersLocked(gCarolV1.Members),
	}
	suBytes, _ := json.Marshal(spoofUpgrade)
	carolMgr.HandleIncomingGiftWrap(bobPub, &models.Event{PubKey: bobPub, CreatedAt: time.Now().Unix(), Kind: models.KIND_RUMOR, Content: string(suBytes)})
	if carolMgr.GetGroup(gV1.ID).EffectiveRulesVersion() != RulesVersionV1 {
		t.Fatal("Carol accepted v1->v2 upgrade from non-admin Bob via legacy CreatedBy!")
	}

	// 2. Concurrent same-generation v1 PCS race: Bob sends Gen N+1 v1 PCS with EARLIER timestamp (CreatedAt = 100),
	//    then Alice (admin) sends Gen N+1 v1->v2 upgrade with LATER timestamp (CreatedAt = 5000).
	//    Valid admin v1->v2 upgrade MUST preempt Bob's same-generation v1 PCS rekey!
	nextGen := gCarolV1.Generation + 1
	bobRacePCS := GroupRekeyPayload{
		Type:               RekeyPayloadType,
		GroupID:            gV1.ID,
		Title:              gV1.Title,
		NewMasterSecretHex: strings.Repeat("e2", 32),
		Generation:         nextGen,
		RulesVersion:       RulesVersionV1,
		SenderPK:           bobPub,
		CreatedAt:          100, // earlier timestamp!
		Members:            cloneMembersLocked(gCarolV1.Members),
	}
	brBytes, _ := json.Marshal(bobRacePCS)
	carolMgr.HandleIncomingGiftWrap(bobPub, &models.Event{PubKey: bobPub, CreatedAt: 100, Kind: models.KIND_RUMOR, Content: string(brBytes)})
	if carolMgr.GetGroup(gV1.ID).Generation != nextGen || carolMgr.GetGroup(gV1.ID).EffectiveRulesVersion() != RulesVersionV1 {
		t.Fatal("Carol should have accepted Bob's v1 PCS rekey first")
	}

	aliceUpgrade := GroupRekeyPayload{
		Type:               RekeyPayloadType,
		GroupID:            gV1.ID,
		Title:              gV1.Title,
		NewMasterSecretHex: strings.Repeat("e3", 32),
		Generation:         nextGen, // same generation!
		RulesVersion:       RulesVersionV2,
		SenderPK:           alicePub,
		CreatedAt:          5000, // LATER timestamp!
		Members:            cloneMembersLocked(gCarolV1.Members),
	}
	auBytes, _ := json.Marshal(aliceUpgrade)
	carolMgr.HandleIncomingGiftWrap(alicePub, &models.Event{PubKey: alicePub, CreatedAt: 5000, Kind: models.KIND_RUMOR, Content: string(auBytes)})
	if carolMgr.GetGroup(gV1.ID).EffectiveRulesVersion() != RulesVersionV2 {
		t.Fatal("valid admin Alice v1->v2 upgrade failed to preempt same-generation v1 PCS race on Carol")
	}

	// Also test Alice's UpgradeGroupToV2 end-to-end
	if err := aliceMgr.UpgradeGroupToV2(gV1.ID); err != nil {
		t.Fatalf("Alice UpgradeGroupToV2 failed: %v", err)
	}
	if aliceMgr.GetGroup(gV1.ID).EffectiveRulesVersion() != RulesVersionV2 {
		t.Fatal("Alice group not upgraded to v2")
	}
	deliverWraps(takeBus(&aliceBus), bobPriv, bobMgr)
	if bobMgr.GetGroup(gV1.ID).EffectiveRulesVersion() != RulesVersionV2 {
		t.Fatal("Bob did not receive Alice's UpgradeGroupToV2")
	}
}

func TestSecretGroups_R2_MixedV1CoexistenceWithLegacyPeer(t *testing.T) {
	alicePriv, alicePub := crypto.DeriveDeterministicTestKeypair("r2-mix-alice")
	bobPriv, bobPub := crypto.DeriveDeterministicTestKeypair("r2-mix-bob")
	carolPriv, carolPub := crypto.DeriveDeterministicTestKeypair("r2-mix-carol")
	_ = carolPriv

	var busMu sync.Mutex
	var aliceBus []*models.Event
	aliceMgr := NewManager(t.TempDir(), "alice", hex.EncodeToString(alicePriv), alicePub, "Alice", func(ev *models.Event) error {
		busMu.Lock()
		aliceBus = append(aliceBus, ev)
		busMu.Unlock()
		return nil
	})
	bobMgr := NewManager(t.TempDir(), "bob", hex.EncodeToString(bobPriv), bobPub, "Bob", nil)

	// R2.1 Alice creates a v1 group (or loads an existing v1 group)
	g, err := aliceMgr.CreateGroup("Mixed V1 Group")
	if err != nil {
		t.Fatalf("CreateGroup failed: %v", err)
	}
	if err := aliceMgr.InviteMember(g.ID, bobPub); err != nil {
		t.Fatalf("InviteMember failed: %v", err)
	}
	busMu.Lock()
	wraps := append([]*models.Event(nil), aliceBus...)
	aliceBus = nil
	busMu.Unlock()

	// Verify wire invite uses legacy InvitePayloadType and omits rules_version
	if len(wraps) == 0 {
		t.Fatal("expected invite gift wrap")
	}
	spk, rumor, err := crypto.UnwrapGift(bobPriv, wraps[0])
	if err != nil {
		t.Fatalf("UnwrapGift failed: %v", err)
	}
	if !strings.Contains(rumor.Content, InvitePayloadType) || strings.Contains(rumor.Content, `"rules_version"`) {
		t.Fatalf("v1 invite must use legacy type and omit rules_version, got: %s", rumor.Content)
	}
	if !bobMgr.HandleIncomingGiftWrap(spk, rumor) {
		t.Fatal("Bob failed to join v1 group")
	}

	// Simulate legacy v1.0.79 non-admin Bob performing a v1 rekey (inviting Carol, omitting rules_version)
	legacyRekey := GroupRekeyPayload{
		Type:               RekeyPayloadType,
		GroupID:            g.ID,
		Title:              g.Title,
		NewMasterSecretHex: strings.Repeat("f1", 32),
		Generation:         g.Generation + 1,
		// RulesVersion omitted (v1.0.79 wire format)
		SenderPK:  bobPub,
		CreatedAt: time.Now().Unix(),
		Members: map[string]*GroupMember{
			alicePub: {PubKey: alicePub, Nick: "Alice", Role: "admin"},
			bobPub:   {PubKey: bobPub, Nick: "Bob", Role: "member"},
			carolPub: {PubKey: carolPub, Nick: "Carol", Role: "member"},
		},
	}
	lrBytes, _ := json.Marshal(legacyRekey)
	aliceMgr.HandleIncomingGiftWrap(bobPub, &models.Event{
		PubKey:    bobPub,
		CreatedAt: time.Now().Unix(),
		Kind:      models.KIND_RUMOR,
		Content:   string(lrBytes),
	})
	gAfter := aliceMgr.GetGroup(g.ID)
	if gAfter.Generation != 1 {
		t.Fatalf("R2.1 member in v1 group should accept legacy v1.0.79 non-admin rekey to avoid split-brain, got gen=%d", gAfter.Generation)
	}
	if _, hasCarol := gAfter.Members[carolPub]; !hasCarol {
		t.Fatal("R2.1 member in v1 group should include Carol added by legacy v1.0.79 peer")
	}
}



