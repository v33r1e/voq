package secretgroups

import (
	"encoding/hex"
	"os"
	"sync"
	"testing"

	"nostr_bbs/pkg/crypto"
	"nostr_bbs/pkg/models"
)

func TestSecretGroups_TripleHybridHQC128_Invite(t *testing.T) {
	tmpDir, err := os.MkdirTemp("", "sg_pq2_test_*")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(tmpDir)

	alicePrivHex, alicePubHex := generateTestKeyPair()
	bobPrivHex, bobPubHex := generateTestKeyPair()
	bobPrivBytes, _ := hex.DecodeString(bobPrivHex)

	bobPQ1Decap, bobPQ1Enc, err := crypto.DerivePQKeyPairFromSeed(bobPrivBytes)
	if err != nil {
		t.Fatalf("Bob PQ1 keygen failed: %v", err)
	}
	bobPQ2Decap, bobPQ2Enc, err := crypto.DerivePQ2KeyPairFromSeed(bobPrivBytes)
	if err != nil {
		t.Fatalf("Bob PQ2 keygen failed: %v", err)
	}
	defer bobPQ2Decap.Destroy()

	var busMu sync.Mutex
	var eventBus []*models.Event
	publishFn := func(ev *models.Event) error {
		busMu.Lock()
		eventBus = append(eventBus, ev)
		busMu.Unlock()
		return nil
	}

	aliceMgr := NewManager(tmpDir, "alice_pq2", alicePrivHex, alicePubHex, "Alice", publishFn)
	bobMgr := NewManager(tmpDir, "bob_pq2", bobPrivHex, bobPubHex, "Bob", publishFn)

	aliceMgr.SetPeerPQKeyGetter(func(pk string) []byte {
		if pk == bobPubHex {
			return bobPQ1Enc
		}
		return nil
	})
	aliceMgr.SetPeerPQ2KeyGetter(func(pk string) (string, []byte) {
		if pk == bobPubHex {
			return crypto.PQ2AlgHQC128V5, bobPQ2Enc
		}
		return "", nil
	})

	group, err := aliceMgr.CreateGroup("Triple-Hybrid Council")
	if err != nil {
		t.Fatalf("CreateGroup failed: %v", err)
	}

	busMu.Lock()
	eventBus = nil
	busMu.Unlock()

	if err := aliceMgr.InviteMember(group.ID, bobPubHex); err != nil {
		t.Fatalf("InviteMember failed: %v", err)
	}

	busMu.Lock()
	if len(eventBus) == 0 {
		busMu.Unlock()
		t.Fatal("expected invite event")
	}
	inviteEv := eventBus[len(eventBus)-1]
	busMu.Unlock()

	// Verify both pq_ct and pq2_ct tags exist
	hasPQ1, hasPQ2 := false, false
	for _, tag := range inviteEv.Tags {
		if len(tag) >= 2 && tag[0] == "pq_ct" && len(tag[1]) > 0 {
			hasPQ1 = true
		}
		if len(tag) >= 3 && tag[0] == "pq2_ct" && tag[1] == crypto.PQ2AlgHQC128V5 && len(tag[2]) > 0 {
			hasPQ2 = true
		}
	}
	if !hasPQ1 || !hasPQ2 {
		t.Fatalf("expected both pq_ct and pq2_ct tags on triple-hybrid group invite (pq1=%v, pq2=%v)", hasPQ1, hasPQ2)
	}

	// Unwrap with UnwrapGiftPQ2 and deliver to Bob's SecretGroups manager
	senderPK, rumor, isPQC, err := crypto.UnwrapGiftPQ2(bobPrivBytes, bobPQ1Decap, bobPQ2Decap, inviteEv)
	if err != nil || !isPQC || senderPK != alicePubHex {
		t.Fatalf("Bob failed to unwrap triple-hybrid group invite: err=%v isPQC=%v sender=%s", err, isPQC, senderPK)
	}
	bobMgr.HandleIncomingGiftWrap(senderPK, rumor, isPQC)
	if bobMgr.GetGroup(group.ID) == nil {
		t.Fatal("Bob should have joined group after triple-hybrid invite")
	}
}
