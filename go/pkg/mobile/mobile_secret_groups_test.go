package mobile

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
)

func TestMobileSecretGroupsAPI(t *testing.T) {
	tmpDir, err := os.MkdirTemp("", "mobile_sg_test_*")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(tmpDir)

	eng := GetEngine()
	listener := &mockListener{}
	if err := eng.Init(tmpDir, tmpDir, listener); err != nil {
		t.Fatalf("Engine init failed: %v", err)
	}

	// Create test account
	accJSON, err := eng.CreateAccount("test_sg_user", "My Secret Net", "sec_net_999")
	if err != nil || strings.Contains(accJSON, "error") {
		t.Fatalf("failed to create account: %v (%s)", err, accJSON)
	}

	// List initial groups (should be empty array)
	listJSON := eng.SecretGroupsListJSON()
	if listJSON != "[]" {
		t.Fatalf("expected empty list, got: %s", listJSON)
	}

	// Create a secret group
	createRes := eng.SecretGroupCreate("Alpha Team Room")
	if strings.Contains(createRes, "error") {
		t.Fatalf("failed to create group: %s", createRes)
	}

	var groupMap map[string]interface{}
	if err := json.Unmarshal([]byte(createRes), &groupMap); err != nil {
		t.Fatalf("failed to parse created group JSON: %v", err)
	}

	groupID, ok := groupMap["id"].(string)
	if !ok || groupID == "" {
		t.Fatalf("expected non-empty group id: %s", createRes)
	}

	// List groups again (should have 1 group)
	listJSON = eng.SecretGroupsListJSON()
	if !strings.Contains(listJSON, groupID) || !strings.Contains(listJSON, "Alpha Team Room") {
		t.Fatalf("group not found in list: %s", listJSON)
	}

	// Send message
	msgRes := eng.SecretGroupSendMessage(groupID, "Hello secret mobile world!")
	if strings.Contains(msgRes, "error") {
		t.Fatalf("failed to send message: %s", msgRes)
	}

	// Fetch messages
	msgsJSON := eng.SecretGroupMessagesJSON(groupID)
	if !strings.Contains(msgsJSON, "Hello secret mobile world!") {
		t.Fatalf("message not found in messages JSON: %s", msgsJSON)
	}

	// Voice: Join, SetMute, Leave
	voiceState := eng.SecretGroupJoinVoice(groupID)
	if strings.Contains(voiceState, "error") || !strings.Contains(voiceState, `"is_connected":true`) {
		t.Fatalf("failed to join voice: %s", voiceState)
	}

	muteRes := eng.SecretGroupSetMute(true)
	if strings.Contains(muteRes, "error") {
		t.Fatalf("failed to mute: %s", muteRes)
	}

	leaveVoice := eng.SecretGroupLeaveVoice()
	if !strings.Contains(leaveVoice, "ok") {
		t.Fatalf("failed to leave voice: %s", leaveVoice)
	}

	// Leave Group
	leaveRes := eng.SecretGroupLeave(groupID)
	if strings.Contains(leaveRes, "error") {
		t.Fatalf("failed to leave group: %s", leaveRes)
	}

	listAfter := eng.SecretGroupsListJSON()
	if listAfter != "[]" {
		t.Fatalf("expected empty list after leaving group, got: %s", listAfter)
	}
}
