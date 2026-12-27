package client

import (
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"nostr_bbs/pkg/models"
	"nostr_bbs/pkg/storage"
)

func TestConferenceCreationPermissions(t *testing.T) {
	tempBaseDir, err := os.MkdirTemp("", "nostr_conf_perm_*")
	if err != nil {
		t.Fatalf("Failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tempBaseDir)

	// -------------------------------------------------------------
	// Part 1: Public Network (nostr_bbs_network_v1)
	// -------------------------------------------------------------
	pubNick := fmt.Sprintf("pub_user_%d", time.Now().UnixNano()%1000000)
	cPub, err := NewNostrClientWithNetwork(pubNick, "", false, models.BBS_NETWORK_TAG)
	if err != nil {
		t.Fatalf("Failed to create public client: %v", err)
	}
	defer cPub.Close()

	// 1.1 In public network: creating a brand new conference must FAIL
	_, err = cPub.CreateEchoArea("RANDOM.UNAUTHORIZED.AREA", "Random test")
	if err == nil {
		t.Fatalf("Expected CreateEchoArea in public network to fail, but it succeeded")
	}
	if !strings.Contains(err.Error(), "disabled") {
		t.Fatalf("Expected error mentioning 'disabled', got: %v", err)
	}

	// 1.2 In public network: requesting a standard default area (e.g. NOSTR.GENERAL) succeeds
	eaDef, err := cPub.CreateEchoArea("NOSTR.GENERAL", "")
	if err != nil {
		t.Fatalf("CreateEchoArea for standard DEFAULT area NOSTR.GENERAL failed: %v", err)
	}
	if eaDef == nil || eaDef.Name != "NOSTR.GENERAL" {
		t.Fatalf("Unexpected returned area for NOSTR.GENERAL: %+v", eaDef)
	}

	// 1.3 In public network: incoming Kind 40 from relay with arbitrary new area must NOT be auto-created
	unauthorizedKind40 := &models.Event{
		ID:        "kind40_pub_spam",
		PubKey:    "11223344556677889900aabbccddeeff11223344556677889900aabbccddeeff",
		CreatedAt: time.Now().Unix(),
		Kind:      40,
		Content:   `{"name":"PUBLIC.SPAM.CHANNEL","about":"Spam"}`,
		Tags: [][]string{
			{"t", models.BBS_NETWORK_TAG},
			{"name", "PUBLIC.SPAM.CHANNEL"},
			{"area", "PUBLIC.SPAM.CHANNEL"},
		},
	}
	cPub.HandleIncomingEvent(unauthorizedKind40)
	cPub.mu.RLock()
	_, foundSpam := cPub.AreasMap["PUBLIC.SPAM.CHANNEL"]
	cPub.mu.RUnlock()
	if foundSpam {
		t.Fatalf("CRITICAL: Public network accepted unauthorized Kind 40 channel creation!")
	}

	// -------------------------------------------------------------
	// Part 2: Secret Network permissions
	// -------------------------------------------------------------
	secretNetKey := fmt.Sprintf("sec_perm_net_%d:pass123", time.Now().UnixNano()%1000000)
	aliceNick := fmt.Sprintf("alice_%d", time.Now().UnixNano()%1000000)
	bobNick := fmt.Sprintf("bob_%d", time.Now().UnixNano()%1000000)

	// Alice initializes the secret network
	cAlice, err := NewNostrClientWithNetwork(aliceNick, "", false, secretNetKey)
	if err != nil {
		t.Fatalf("Failed to create cAlice: %v", err)
	}
	defer cAlice.Close()

	alicePK := hex.EncodeToString(cAlice.PubKeyBytes)

	// 2.1 Alice creates the first conference in secret network -> SUCCEEDS and establishes Alice as CreatorPK
	eaOps, err := cAlice.CreateEchoArea("OPS.MAIN", "Main Ops")
	if err != nil {
		t.Fatalf("Alice failed to create echo area OPS.MAIN: %v", err)
	}
	if eaOps == nil || eaOps.Name != "OPS.MAIN" {
		t.Fatalf("Expected OPS.MAIN, got %+v", eaOps)
	}

	// Verify Alice is recorded as CreatorPK
	creatorPK := storage.GetNetworkCreatorPK(secretNetKey)
	if !strings.EqualFold(creatorPK, alicePK) {
		t.Fatalf("Expected CreatorPK to be Alice (%s), got: %s", alicePK, creatorPK)
	}
	if !cAlice.CanCreateArea() {
		t.Fatalf("Expected cAlice.CanCreateArea() to be true")
	}

	// 2.2 Bob joins the same secret network
	cBob, err := NewNostrClientWithNetwork(bobNick, "", false, secretNetKey)
	if err != nil {
		t.Fatalf("Failed to create cBob: %v", err)
	}
	defer cBob.Close()

	bobPK := hex.EncodeToString(cBob.PubKeyBytes)

	if cBob.CanCreateArea() {
		t.Fatalf("Expected cBob.CanCreateArea() to be false (Bob is not creator)")
	}

	// 2.3 Bob attempts to create a conference locally -> MUST FAIL
	_, err = cBob.CreateEchoArea("BOB.CHAOS", "Bob chaos conference")
	if err == nil {
		t.Fatalf("Expected cBob.CreateEchoArea to fail, but it succeeded!")
	}
	if !strings.Contains(err.Error(), "only for its creator") {
		t.Fatalf("Expected error mentioning 'only for its creator', got: %v", err)
	}

	// 2.4 Bob attempts to publish a Kind 40 channel -> Alice and Bob clients must IGNORE it
	bobKind40 := &models.Event{
		ID:        "kind40_bob_attack",
		PubKey:    bobPK,
		CreatedAt: time.Now().Unix(),
		Kind:      40,
		Content:   `{"name":"BOB.ATTACK","about":"Attack"}`,
		Tags: [][]string{
			{"t", secretNetKey},
			{"name", "BOB.ATTACK"},
			{"area", "BOB.ATTACK"},
		},
	}
	cAlice.HandleIncomingEvent(bobKind40)
	cAlice.mu.RLock()
	_, foundBobAttackInAlice := cAlice.AreasMap["BOB.ATTACK"]
	cAlice.mu.RUnlock()
	if foundBobAttackInAlice {
		t.Fatalf("CRITICAL: Alice accepted Kind 40 from Bob (non-creator) in secret network!")
	}

	// 2.5 Bob attempts to publish a Kind 30005 user areas list -> Alice must IGNORE Bob's new area
	bobPayload := models.UserAreasPayload{
		Version:    1,
		NetworkKey: secretNetKey,
		UpdatedAt:  time.Now().Unix(),
		Areas: []*models.EchoArea{
			{
				ID:          "bob_area_id",
				Name:        "BOB.POISON",
				Description: "Poison",
				ModeratorPK: bobPK,
			},
		},
	}
	bobJSON, _ := json.Marshal(bobPayload)
	bobKind30005 := &models.Event{
		ID:        "kind30005_bob_attack",
		PubKey:    bobPK,
		CreatedAt: time.Now().Unix(),
		Kind:      models.KIND_USER_AREAS_LIST,
		Content:   string(bobJSON),
		Tags: [][]string{
			{"t", secretNetKey},
			{"d", fmt.Sprintf("%s%s", models.BBS_USER_AREAS_D_TAG_PREFIX, secretNetKey)},
			{"area", "BOB.POISON"},
		},
	}
	cAlice.HandleIncomingEvent(bobKind30005)
	cAlice.mu.RLock()
	_, foundBobPoisonInAlice := cAlice.AreasMap["BOB.POISON"]
	cAlice.mu.RUnlock()
	if foundBobPoisonInAlice {
		t.Fatalf("CRITICAL: Alice accepted Kind 30005 area from Bob (non-creator) in secret network!")
	}

	// 2.6 Alice creates another conference OPS.DEPLOY -> Alice succeeds
	eaDeploy, err := cAlice.CreateEchoArea("OPS.DEPLOY", "Deployments")
	if err != nil {
		t.Fatalf("Alice failed to create OPS.DEPLOY: %v", err)
	}
	if eaDeploy.Name != "OPS.DEPLOY" {
		t.Fatalf("Expected OPS.DEPLOY, got %s", eaDeploy.Name)
	}

	// 2.7 Alice's Kind 40 event for OPS.DEPLOY is received by Bob -> Bob MUST accept it because Alice is CreatorPK
	aliceDeployContent, _ := json.Marshal(map[string]string{
		"name":  "OPS.DEPLOY",
		"about": "Deployments",
	})
	aliceDeployKind40 := &models.Event{
		ID:        "kind40_alice_deploy",
		PubKey:    alicePK,
		CreatedAt: time.Now().Unix(),
		Kind:      40,
		Content:   string(aliceDeployContent),
		Tags: [][]string{
			{"t", secretNetKey},
			{"name", "OPS.DEPLOY"},
			{"area", "OPS.DEPLOY"},
		},
	}
	cBob.HandleIncomingEvent(aliceDeployKind40)
	cBob.mu.RLock()
	eaBobDeploy, foundDeployInBob := cBob.AreasMap["OPS.DEPLOY"]
	cBob.mu.RUnlock()
	if !foundDeployInBob || eaBobDeploy == nil {
		t.Fatalf("Bob failed to receive and register Alice's legitimate OPS.DEPLOY conference")
	}
}

func TestSecretNetworkAutoGeneralConference(t *testing.T) {
	// 1. Test FormatNetworkGeneralArea
	if name := models.FormatNetworkGeneralArea("ä1"); name != "Ä1-GENERAL" {
		t.Fatalf("Expected Ä1-GENERAL, got %s", name)
	}
	if name := models.FormatNetworkGeneralArea("Team Alpha"); name != "TEAM_ALPHA-GENERAL" {
		t.Fatalf("Expected TEAM_ALPHA-GENERAL, got %s", name)
	}
	if name := models.FormatNetworkGeneralArea("My_Secret"); name != "MY_SECRET-GENERAL" {
		t.Fatalf("Expected MY_SECRET-GENERAL, got %s", name)
	}
	if name := models.FormatNetworkGeneralArea("Ä1-GENERAL"); name != "Ä1-GENERAL" {
		t.Fatalf("Expected Ä1-GENERAL, got %s", name)
	}
	if name := models.FormatNetworkGeneralArea(""); name != "GENERAL" {
		t.Fatalf("Expected GENERAL, got %s", name)
	}

	// 2. Test auto-creation on client initialization in secret network
	secNetKey := fmt.Sprintf("sec_auto_gen_%d", time.Now().UnixNano()%1000000)
	netName := "ä1"
	nick := fmt.Sprintf("alice_%d", time.Now().UnixNano()%1000000)

	// Save network with creator first so client knows its friendly name
	storage.SaveNetworkGlobal(netName, secNetKey)

	c, err := NewNostrClientWithNetwork(nick, "", false, secNetKey)
	if err != nil {
		t.Fatalf("Failed to create client: %v", err)
	}
	defer c.Close()

	// Ensure conference is created
	ea, err := c.EnsureNetworkGeneralArea(netName)
	if err != nil {
		t.Fatalf("EnsureNetworkGeneralArea failed: %v", err)
	}
	if ea == nil || ea.Name != "Ä1-GENERAL" {
		t.Fatalf("Expected area name Ä1-GENERAL, got %+v", ea)
	}

	c.mu.RLock()
	_, foundInMap := c.AreasMap["Ä1-GENERAL"]
	c.mu.RUnlock()
	if !foundInMap {
		t.Fatalf("Ä1-GENERAL not found in client AreasMap")
	}

	// Verify area is set as current active area
	if c.Area != "Ä1-GENERAL" {
		t.Fatalf("Expected current area to be Ä1-GENERAL, got: %s", c.Area)
	}

	// 3. Test SwitchNetwork to another new secret network
	secNet2 := fmt.Sprintf("sec_switch_net_%d", time.Now().UnixNano()%1000000)
	storage.SaveNetworkGlobal("Alpha Squad", secNet2)

	if err := c.SwitchNetwork(secNet2); err != nil {
		t.Fatalf("SwitchNetwork failed: %v", err)
	}

	c.mu.RLock()
	_, foundGen2 := c.AreasMap["ALPHA_SQUAD-GENERAL"]
	c.mu.RUnlock()
	if !foundGen2 {
		t.Fatalf("ALPHA_SQUAD-GENERAL was not auto-created after SwitchNetwork")
	}
	if c.Area != "ALPHA_SQUAD-GENERAL" {
		t.Fatalf("Expected active area ALPHA_SQUAD-GENERAL after switch, got %s", c.Area)
	}
}
