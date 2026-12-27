package secretgroups

import (
	"encoding/hex"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"nostr_bbs/pkg/crypto"
	"nostr_bbs/pkg/models"
)

func TestSecretGroups_SpoofedControlCommandsRejectedAtomically(t *testing.T) {
	alicePriv, alicePub := crypto.DeriveDeterministicTestKeypair("r1-sg-alice")
	bobPriv, bobPub := crypto.DeriveDeterministicTestKeypair("r1-sg-bob")
	malloryPriv, malloryPub := crypto.DeriveDeterministicTestKeypair("r1-sg-mallory")
	_ = alicePriv
	_ = malloryPriv

	bobDir := t.TempDir()
	bobMgr := NewManager(bobDir, "bob", hex.EncodeToString(bobPriv), bobPub, "Bob", nil)

	// 1. Spoofed invite: Mallory sends Gift Wrap claiming InviterPK = Alice -> MUST be rejected atomically
	validSecret := strings.Repeat("11", 32)
	spoofInvite := GroupInvitePayload{
		Type:            InvitePayloadType,
		GroupID:         "grp_spoof_1",
		Title:           "Spoofed Group",
		MasterSecretHex: validSecret,
		InviterPK:       alicePub, // claims Alice!
		InviterNick:     "Alice",
		CreatedAt:       time.Now().Unix(),
	}
	invBytes, _ := json.Marshal(spoofInvite)
	bobMgr.HandleIncomingGiftWrap(malloryPub, &models.Event{
		PubKey:    malloryPub,
		CreatedAt: time.Now().Unix(),
		Kind:      models.KIND_RUMOR,
		Content:   string(invBytes),
	})
	if bobMgr.GetGroup("grp_spoof_1") != nil {
		t.Fatal("spoofed invite with mismatched InviterPK should not create a group")
	}

	// 2. Valid invite from Alice (genuine) -> Bob joins
	validInvite := spoofInvite
	validInvite.GroupID = "grp_valid_1"
	validInvite.Members = map[string]*GroupMember{
		alicePub: {PubKey: alicePub, Nick: "Alice", Role: "admin"},
		bobPub:   {PubKey: bobPub, Nick: "Bob", Role: "member"},
	}
	validInvBytes, _ := json.Marshal(validInvite)
	bobMgr.HandleIncomingGiftWrap(alicePub, &models.Event{
		PubKey:    alicePub,
		CreatedAt: time.Now().Unix(),
		Kind:      models.KIND_RUMOR,
		Content:   string(validInvBytes),
	})
	g := bobMgr.GetGroup("grp_valid_1")
	if g == nil {
		t.Fatal("valid invite from Alice should succeed")
	}
	// Advance group to Generation 3 so we can test stale/replayed self-exclusion
	bobMgr.mu.Lock()
	bobMgr.groups["grp_valid_1"].Generation = 3
	bobMgr.groups["grp_valid_1"].EpochRekeyCreatedAt = 1000
	bobMgr.groups["grp_valid_1"].EpochRekeySenderPK = "0000000000000000000000000000000000000000000000000000000000000000"
	origSecret := bobMgr.groups["grp_valid_1"].MasterSecretHex
	bobMgr.mu.Unlock()

	// 3. Spoofed rekey from Mallory claiming SenderPK = Alice (trying to exclude Bob!) -> rejected, no LeaveGroup
	spoofRekey := GroupRekeyPayload{
		Type:               RekeyPayloadType,
		GroupID:            "grp_valid_1",
		NewMasterSecretHex: strings.Repeat("22", 32),
		Generation:         4,
		SenderPK:           alicePub,
		ExcludedPK:         bobPub,
		CreatedAt:          time.Now().Unix(),
	}
	srBytes, _ := json.Marshal(spoofRekey)
	bobMgr.HandleIncomingGiftWrap(malloryPub, &models.Event{
		PubKey:    malloryPub,
		CreatedAt: time.Now().Unix(),
		Kind:      models.KIND_RUMOR,
		Content:   string(srBytes),
	})
	if bobMgr.GetGroup("grp_valid_1") == nil {
		t.Fatal("spoofed rekey must NOT trigger LeaveGroup")
	}

	// 4. Stale self-exclusion (Generation 2 < 3) from legitimate member Alice -> rejected, no LeaveGroup or tombstone
	staleSelfExclude := GroupRekeyPayload{
		Type:               RekeyPayloadType,
		GroupID:            "grp_valid_1",
		NewMasterSecretHex: strings.Repeat("33", 32),
		Generation:         2,
		SenderPK:           alicePub,
		ExcludedPK:         bobPub,
		CreatedAt:          time.Now().Unix(),
	}
	staleBytes, _ := json.Marshal(staleSelfExclude)
	bobMgr.HandleIncomingGiftWrap(alicePub, &models.Event{
		PubKey:    alicePub,
		CreatedAt: time.Now().Unix(),
		Kind:      models.KIND_RUMOR,
		Content:   string(staleBytes),
	})
	if bobMgr.GetGroup("grp_valid_1") == nil {
		t.Fatal("stale self-exclusion (Gen 2 < 3) must NOT invoke LeaveGroup")
	}

	// 5. Losing same-generation tie-break self-exclusion (Gen 3, CreatedAt 2000 > 1000) -> rejected, no LeaveGroup
	losingSelfExclude := GroupRekeyPayload{
		Type:               RekeyPayloadType,
		GroupID:            "grp_valid_1",
		NewMasterSecretHex: strings.Repeat("44", 32),
		Generation:         3,
		SenderPK:           alicePub,
		ExcludedPK:         bobPub,
		CreatedAt:          2000,
	}
	losingBytes, _ := json.Marshal(losingSelfExclude)
	bobMgr.HandleIncomingGiftWrap(alicePub, &models.Event{
		PubKey:    alicePub,
		CreatedAt: time.Now().Unix(),
		Kind:      models.KIND_RUMOR,
		Content:   string(losingBytes),
	})
	gAfter := bobMgr.GetGroup("grp_valid_1")
	if gAfter == nil || gAfter.Generation != 3 || gAfter.MasterSecretHex != origSecret {
		t.Fatal("losing tie-break self-exclusion must NOT mutate group or invoke LeaveGroup")
	}

	// 6. Malformed self-exclusion (invalid NewMasterSecretHex) -> rejected, no LeaveGroup
	malformedSelfExclude := GroupRekeyPayload{
		Type:               RekeyPayloadType,
		GroupID:            "grp_valid_1",
		NewMasterSecretHex: "not-hex",
		Generation:         4,
		SenderPK:           alicePub,
		ExcludedPK:         bobPub,
		CreatedAt:          time.Now().Unix(),
	}
	malBytes, _ := json.Marshal(malformedSelfExclude)
	bobMgr.HandleIncomingGiftWrap(alicePub, &models.Event{
		PubKey:    alicePub,
		CreatedAt: time.Now().Unix(),
		Kind:      models.KIND_RUMOR,
		Content:   string(malBytes),
	})
	if bobMgr.GetGroup("grp_valid_1") == nil {
		t.Fatal("malformed self-exclusion must NOT invoke LeaveGroup")
	}

	// 7. Replayed old valid invitation cannot downgrade Generation 3 -> 0
	bobMgr.HandleIncomingGiftWrap(alicePub, &models.Event{
		PubKey:    alicePub,
		CreatedAt: time.Now().Unix(),
		Kind:      models.KIND_RUMOR,
		Content:   string(validInvBytes),
	})
	if bobMgr.GetGroup("grp_valid_1").Generation != 3 {
		t.Fatalf("replayed invite downgraded generation to %d", bobMgr.GetGroup("grp_valid_1").Generation)
	}
}
