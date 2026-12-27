package mobile

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"nostr_bbs/pkg/client"
	"nostr_bbs/pkg/models"
)

// TestSecretGroupPeerMessagesSyncMobile tests end-to-end Secret Group messaging
// between Desktop GUI client (Alice) and Mobile Engine (Bob).
func TestSecretGroupPeerMessagesSyncMobile(t *testing.T) {
	tempAliceDir, err := os.MkdirTemp("", "test_sg_alice_*")
	if err != nil {
		t.Fatalf("MkdirTemp failed: %v", err)
	}
	defer os.RemoveAll(tempAliceDir)

	tempBobDir, err := os.MkdirTemp("", "test_sg_bob_*")
	if err != nil {
		t.Fatalf("MkdirTemp failed: %v", err)
	}
	defer os.RemoveAll(tempBobDir)

	netKey := "sec_squad_mesh_v1"
	aliceNick := fmt.Sprintf("alice_%d", time.Now().UnixNano()%10000)
	bobNick := fmt.Sprintf("bob_%d", (time.Now().UnixNano()+777)%10000)

	// 1. Initialize Alice (Desktop GUI client)
	cAlice, err := client.NewNostrClientWithNetwork(aliceNick, "", false, netKey)
	if err != nil {
		t.Fatalf("Failed to create Alice client: %v", err)
	}
	defer cAlice.Close()

	// 2. Initialize Bob (Mobile Engine)
	engineBob := NewEngine()
	listenerBob := &testMobileListener{
		dmReceived:  make(chan *models.IncomingDMNotification, 10),
		msgReceived: make(chan *models.Message, 10),
	}
	if err := engineBob.Init(tempBobDir, tempBobDir, listenerBob); err != nil {
		t.Fatalf("Failed to init Bob engine: %v", err)
	}

	accJSON, err := engineBob.CreateAccount(bobNick, "Secret Squad Net", netKey)
	if err != nil {
		t.Fatalf("Bob CreateAccount failed: %v", err)
	}
	var bobAcc struct {
		PubHex string `json:"pubkey_hex"`
	}
	if err := json.Unmarshal([]byte(accJSON), &bobAcc); err != nil {
		t.Fatalf("Failed to parse Bob acc: %v", err)
	}

	// Capture broadcast events
	var mu sync.Mutex
	var aliceToRelayEvents []*models.Event
	var bobToRelayEvents []*models.Event

	cAlice.OnBroadcastEvent = func(ev *models.Event) {
		mu.Lock()
		aliceToRelayEvents = append(aliceToRelayEvents, ev)
		mu.Unlock()
	}

	// 3. Alice creates a Secret Group
	groupName := "Omega Squad Top Secret"
	group, err := cAlice.SecretGroups.CreateGroup(groupName)
	if err != nil {
		t.Fatalf("Alice CreateGroup failed: %v", err)
	}
	t.Logf("Alice created secret group: ID=%s, Title=%s", group.ID, group.Title)

	// 4. Alice invites Bob to the Secret Group
	err = cAlice.SecretGroups.InviteMember(group.ID, bobAcc.PubHex)
	if err != nil {
		t.Fatalf("Alice InviteMember failed: %v", err)
	}
	// Wait for invite gift wrap to be broadcast
	deadlineInvite := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadlineInvite) {
		mu.Lock()
		cnt := len(aliceToRelayEvents)
		mu.Unlock()
		if cnt > 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	mu.Lock()
	t.Logf("Alice invited Bob: broadcastEvents=%d", len(aliceToRelayEvents))
	if len(aliceToRelayEvents) == 0 {
		mu.Unlock()
		t.Fatalf("No invite gift wrap broadcast captured from Alice!")
	}
	inviteEv := aliceToRelayEvents[len(aliceToRelayEvents)-1]
	mu.Unlock()
	t.Logf("Alice created invite gift wrap for Bob: Kind=%d ID=%s", inviteEv.Kind, inviteEv.ID)

	// Deliver invite gift wrap to Bob
	engineBob.client.HandleIncomingEvent(inviteEv)

	// Verify Bob now has the group in his SecretGroupsListJSON
	sgListBobJSON := engineBob.SecretGroupsListJSON()
	t.Logf("Bob SecretGroupsListJSON: %s", sgListBobJSON)
	if !strings.Contains(sgListBobJSON, group.ID) {
		t.Fatalf("FAIL: Bob does NOT have group %s after receiving invite!", group.ID)
	}
	t.Logf("SUCCESS: Bob successfully joined secret group %s via GiftWrap invite!", group.ID)

	// Setup Bob engine broadcast capture
	engineBob.client.OnBroadcastEvent = func(ev *models.Event) {
		mu.Lock()
		bobToRelayEvents = append(bobToRelayEvents, ev)
		mu.Unlock()
	}

	// 5. Alice sends a Secret Group message
	mu.Lock()
	prevAliceCount := len(aliceToRelayEvents)
	mu.Unlock()

	aliceSecretMsg := fmt.Sprintf("Classified payload: Alpha-7 reached destination at %d", time.Now().UnixNano())
	sentMsg, err := cAlice.SecretGroups.SendMessage(group.ID, aliceSecretMsg)
	if err != nil {
		t.Fatalf("Alice SendMessage failed: %v", err)
	}
	t.Logf("Alice sent message ID=%s", sentMsg.ID)

	// Wait for Alice's message broadcast event
	deadlineMsg := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadlineMsg) {
		mu.Lock()
		cnt := len(aliceToRelayEvents)
		mu.Unlock()
		if cnt > prevAliceCount {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	// Deliver all broadcast events from Alice to Bob
	mu.Lock()
	eventsToDeliver := make([]*models.Event, len(aliceToRelayEvents))
	copy(eventsToDeliver, aliceToRelayEvents)
	mu.Unlock()

	for _, ev := range eventsToDeliver {
		engineBob.client.HandleIncomingEvent(ev)
	}

	// 6. Verify Bob has an unread count before opening the group
	sgListAfterMsg := engineBob.SecretGroupsListJSON()
	t.Logf("Bob SecretGroupsListJSON before viewing: %s", sgListAfterMsg)
	if !strings.Contains(sgListAfterMsg, `"unread_count":2`) && !strings.Contains(sgListAfterMsg, `"unread_count":1`) {
		t.Fatalf("FAIL: Expected Bob's unread_count to be >= 1 for secret group before viewing! Got: %s", sgListAfterMsg)
	}
	t.Logf("SUCCESS: Bob's secret group has unread_count > 0 (will illuminate mobile bottom bar!)")

	// 7. Bob opens the group: verify Bob received and decrypted Alice's message
	bobMsgsJSON := engineBob.SecretGroupMessagesJSON(group.ID)
	t.Logf("Bob SecretGroupMessagesJSON: %s", bobMsgsJSON)
	if !strings.Contains(bobMsgsJSON, aliceSecretMsg) {
		t.Fatalf("FAIL: Bob SecretGroupMessagesJSON does NOT contain Alice's message! Got: %s", bobMsgsJSON)
	}
	t.Logf("SUCCESS: Bob received and decrypted Alice's peer message in secret group!")

	// 7.1 Verify opening the group cleared the unread count to 0
	sgListAfterOpen := engineBob.SecretGroupsListJSON()
	if !strings.Contains(sgListAfterOpen, `"unread_count":0`) {
		t.Fatalf("FAIL: Expected Bob's unread_count to be 0 after opening group! Got: %s", sgListAfterOpen)
	}
	t.Logf("SUCCESS: Unread count reset to 0 upon viewing!")

	// 8. Bob sends a reply message in the Secret Group
	mu.Lock()
	prevBobCount := len(bobToRelayEvents)
	mu.Unlock()

	bobReplyText := fmt.Sprintf("Roger that Alice, Bob received payload at %d", time.Now().UnixNano())
	bobSentRes := engineBob.SecretGroupSendMessage(group.ID, bobReplyText)
	t.Logf("Bob SecretGroupSendMessage result: %s", bobSentRes)

	// Wait for Bob's message broadcast event
	deadlineBob := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadlineBob) {
		mu.Lock()
		cnt := len(bobToRelayEvents)
		mu.Unlock()
		if cnt > prevBobCount {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	// Deliver Bob's event to Alice
	mu.Lock()
	bobEventsToDeliver := make([]*models.Event, len(bobToRelayEvents))
	copy(bobEventsToDeliver, bobToRelayEvents)
	mu.Unlock()

	for _, ev := range bobEventsToDeliver {
		cAlice.HandleIncomingEvent(ev)
	}

	// 9. Verify Alice has Bob's reply message
	aliceGroup := cAlice.SecretGroups.GetGroup(group.ID)
	if aliceGroup == nil {
		t.Fatalf("Alice group %s not found", group.ID)
	}
	foundBobReply := false
	for _, m := range aliceGroup.Messages {
		if strings.Contains(m.Text, bobReplyText) {
			foundBobReply = true
			t.Logf("Alice received Bob's reply: from=%s text=%s isSelf=%v", m.SenderNick, m.Text, m.IsSelf)
			break
		}
	}
	if !foundBobReply {
		t.Fatalf("FAIL: Alice did NOT receive Bob's reply message in secret group!")
	}
	t.Logf("SUCCESS: Full bi-directional Desktop GUI <-> Mobile Engine Secret Group messaging verified!")
}
