package mobile

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"nostr_bbs/pkg/models"
	"nostr_bbs/pkg/storage"
)

// TestMobileProfileCreationAndPathResolution verifies that profile creation on mobile
// strictly resolves to absolute directories and never fails with relative "networks/..." path errors.
func TestMobileProfileCreationAndPathResolution(t *testing.T) {
	tempAppDir, err := os.MkdirTemp("", "test_mobile_app_files_*")
	if err != nil {
		t.Fatalf("MkdirTemp failed: %v", err)
	}
	defer os.RemoveAll(tempAppDir)

	// Simulate Android environment: set base data directory explicitly
	SetBaseDataDir(tempAppDir)
	if base := storage.GetBaseDataDir(); base != tempAppDir {
		t.Fatalf("Expected BaseDataDir=%s, got %s", tempAppDir, base)
	}

	eng := NewEngine()
	listener := &testMobileListener{}
	if err := eng.Init(tempAppDir, tempAppDir, listener); err != nil {
		t.Fatalf("Engine.Init failed: %v", err)
	}

	// 1. Create profile in default BBS network
	bbsUser := fmt.Sprintf("mallory_%d", time.Now().UnixNano()%100000)
	accBBSJSON, err := eng.CreateAccount(bbsUser, "Public Nostr BBS", "nostr_bbs_network_v1")
	if err != nil {
		t.Fatalf("CreateAccount for BBS network failed: %v", err)
	}

	// Verify encrypted profile DB was written to tempAppDir/networks/nostr_bbs_network_v1
	// and that no plaintext identity JSON (with the private key) is left on disk.
	bbsNetDir := filepath.Join(tempAppDir, "networks", models.BBS_NETWORK_TAG)
	expectedBBSPath := filepath.Join(bbsNetDir, fmt.Sprintf("nostr_%s.db", bbsUser))
	if _, err := os.Stat(expectedBBSPath); os.IsNotExist(err) {
		t.Fatalf("Expected profile DB at %s, but file does not exist!", expectedBBSPath)
	}
	if _, err := os.Stat(filepath.Join(bbsNetDir, fmt.Sprintf("nostr_%s.json", bbsUser))); err == nil {
		t.Fatalf("Plaintext profile JSON with private key must not exist for %s", bbsUser)
	}

	var accBBS struct {
		Nickname   string `json:"nickname"`
		PubHex     string `json:"pubkey_hex"`
		NetworkKey string `json:"network_key"`
	}
	if err := json.Unmarshal([]byte(accBBSJSON), &accBBS); err != nil {
		t.Fatalf("Failed to parse BBS account JSON: %v", err)
	}
	if accBBS.Nickname != bbsUser {
		t.Fatalf("Expected nickname %s, got %s", bbsUser, accBBS.Nickname)
	}

	// 2. Create profile in custom secret network
	secretNetKey := "super_secret_mesh_v99"
	secretUser := fmt.Sprintf("agent_%d", time.Now().UnixNano()%100000)
	accSecJSON, err := eng.CreateAccount(secretUser, "Black Ops Mesh", secretNetKey)
	if err != nil {
		t.Fatalf("CreateAccount for Secret network failed: %v", err)
	}

	secDir := storage.GetNetworkStorageDir(secretNetKey)
	expectedSecPath := filepath.Join(secDir, fmt.Sprintf("nostr_%s.db", secretUser))
	if _, err := os.Stat(expectedSecPath); os.IsNotExist(err) {
		t.Fatalf("Expected secret network profile DB at %s, but file does not exist!", expectedSecPath)
	}
	if _, err := os.Stat(filepath.Join(secDir, fmt.Sprintf("nostr_%s.json", secretUser))); err == nil {
		t.Fatalf("Plaintext secret network profile JSON must not exist for %s", secretUser)
	}

	var accSec struct {
		Nickname   string `json:"nickname"`
		NetworkKey string `json:"network_key"`
	}
	if err := json.Unmarshal([]byte(accSecJSON), &accSec); err != nil {
		t.Fatalf("Failed to parse Secret account JSON: %v", err)
	}
	if accSec.NetworkKey != secretNetKey {
		t.Fatalf("Expected network key %s, got %s", secretNetKey, accSec.NetworkKey)
	}

	// 3. Verify collision detection catches duplicate nicknames
	collJSON := eng.CheckNicknameCollisionJSON(bbsUser)
	if !strings.Contains(collJSON, `"is_collision":true`) {
		t.Fatalf("Expected collision for existing nickname %s, got: %s", bbsUser, collJSON)
	}

	nonCollJSON := eng.CheckNicknameCollisionJSON(bbsUser + "_unique_random_999")
	if strings.Contains(nonCollJSON, `"is_collision":true`) {
		t.Fatalf("Expected NO collision for unique nickname, got: %s", nonCollJSON)
	}

	t.Logf("Profile creation and collision checks passed successfully!")
}

// TestMobileSecretGroupWorkflow verifies creating secret groups, exchanging secrets,
// messaging, and voice room states on mobile.
func TestMobileSecretGroupWorkflow(t *testing.T) {
	tempAppDir, err := os.MkdirTemp("", "test_mobile_sg_workflow_*")
	if err != nil {
		t.Fatalf("MkdirTemp failed: %v", err)
	}
	defer os.RemoveAll(tempAppDir)

	SetBaseDataDir(tempAppDir)
	eng := NewEngine()
	listener := &testMobileListener{}
	if err := eng.Init(tempAppDir, tempAppDir, listener); err != nil {
		t.Fatalf("Engine.Init failed: %v", err)
	}

	userNick := fmt.Sprintf("sg_operator_%d", time.Now().UnixNano()%100000)
	_, err = eng.CreateAccount(userNick, "Classified Squad", "sec_squad_mesh_v7")
	if err != nil {
		t.Fatalf("CreateAccount failed: %v", err)
	}

	// 1. Create a new secret group
	groupTitle := "Operation Deep Shadow"
	createRes := eng.SecretGroupCreate(groupTitle)
	if strings.Contains(createRes, "error") {
		t.Fatalf("SecretGroupCreate failed: %s", createRes)
	}

	var createdGroup map[string]interface{}
	if err := json.Unmarshal([]byte(createRes), &createdGroup); err != nil {
		t.Fatalf("Failed to unmarshal created secret group: %v", err)
	}
	groupID, _ := createdGroup["id"].(string)
	if groupID == "" {
		t.Fatalf("Created group ID is empty: %s", createRes)
	}

	// 2. Verify list contains the created group
	groupsListJSON := eng.SecretGroupsListJSON()
	if !strings.Contains(groupsListJSON, groupID) || !strings.Contains(groupsListJSON, groupTitle) {
		t.Fatalf("Secret groups list does not contain group %s: %s", groupID, groupsListJSON)
	}

	// 3. Post a message to the secret group
	msgContent := "Confidential intel: relay rendezvous confirmed at beacon 4."
	sendRes := eng.SecretGroupSendMessage(groupID, msgContent)
	if strings.Contains(sendRes, "error") {
		t.Fatalf("SecretGroupSendMessage failed: %s", sendRes)
	}

	// 4. Retrieve messages and verify content
	msgsJSON := eng.SecretGroupMessagesJSON(groupID)
	if !strings.Contains(msgsJSON, msgContent) {
		t.Fatalf("Secret group messages do not contain sent message: %s", msgsJSON)
	}

	// 5. Test Voice Room State
	voiceState := eng.SecretGroupJoinVoice(groupID)
	if !strings.Contains(voiceState, `"is_connected":true`) {
		t.Fatalf("SecretGroupJoinVoice failed: %s", voiceState)
	}

	muteRes := eng.SecretGroupSetMute(true)
	if strings.Contains(muteRes, "error") {
		t.Fatalf("SecretGroupSetMute failed: %s", muteRes)
	}

	leaveVoice := eng.SecretGroupLeaveVoice()
	if !strings.Contains(leaveVoice, "ok") {
		t.Fatalf("SecretGroupLeaveVoice failed: %s", leaveVoice)
	}

	// 6. Test leaving secret group
	leaveGroupRes := eng.SecretGroupLeave(groupID)
	if strings.Contains(leaveGroupRes, "error") {
		t.Fatalf("SecretGroupLeave failed: %s", leaveGroupRes)
	}

	groupsAfter := eng.SecretGroupsListJSON()
	if strings.Contains(groupsAfter, groupID) {
		t.Fatalf("Group %s still present in list after leaving: %s", groupID, groupsAfter)
	}

	t.Logf("Secret group workflow verified successfully!")
}
