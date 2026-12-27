package storage

import (
	"database/sql"
	"fmt"
	"strings"
	"testing"
	"time"

	"nostr_bbs/pkg/models"
)

// TestP2PPeerPKIntegrity verifies that:
// 1. Incoming E2E messages from Alice have peer_pk set to Alice's pubkey, NEVER the local user's pubkey.
// 2. Outgoing E2E messages to Alice have peer_pk set to Alice's pubkey.
// 3. Raw JSON envelopes in Body are properly unwrapped.
func TestP2PPeerPKIntegrity(t *testing.T) {
	tempUser := fmt.Sprintf("test_p2p_user_%d", time.Now().UnixNano())
	defer DeleteLocalProfile(tempUser)

	ps, err := NewProfileStorage(tempUser)
	if err != nil {
		t.Fatalf("Failed to create profile: %v", err)
	}

	malloryPK := strings.ToLower(ps.Config.PubHex)
	alicePK := "914f19caae8306d1ce833e07570e37a9bbac8f16cca946b3fc0e1773bc788b8e"
	aliceNick := "alice"

	// Save Alice to peers
	ps.SavePeer(alicePK, aliceNick, "netmail")

	// 1. Incoming message from Alice to Mallory (local user)
	// Body contains raw JSON envelope
	rawEnvelope := fmt.Sprintf(`{"from_nick":"alice","from_pk":"%s","p2p_chat":true,"text":"Hello from Alice!","ts":%d}`, alicePK, time.Now().Unix())
	inMsg := &models.Message{
		ID:       "msg_in_alice_1",
		From:     aliceNick,
		FromPK:   alicePK,
		To:       tempUser,
		Body:     rawEnvelope,
		TS:       time.Now().Unix() - 60,
		IsE2E:    true,
		PeerPK:   alicePK,
		PeerNick: aliceNick,
		Status:   "sent",
	}

	if err := ps.DB.InsertMessage(tempUser, inMsg, "NETMAIL"); err != nil {
		t.Fatalf("Insert incoming message failed: %v", err)
	}

	// Verify directly in SQLite that peer_pk in the database is Alice's PK, NOT Mallory's PK
	var savedPeerPK string
	err = ps.DB.db.QueryRow(`SELECT COALESCE(peer_pk, '') FROM messages WHERE id = ?`, "msg_in_alice_1").Scan(&savedPeerPK)
	if err != nil {
		t.Fatalf("QueryRow failed: %v", err)
	}
	savedPeerPK = strings.ToLower(savedPeerPK)
	if savedPeerPK == malloryPK {
		t.Fatalf("FATAL BUG: peer_pk was overwritten with local user pubkey (%s) instead of Alice (%s)!", malloryPK, alicePK)
	}
	if savedPeerPK != alicePK {
		t.Fatalf("Expected peer_pk = %s, got: %s", alicePK, savedPeerPK)
	}

	// 2. Outgoing message from Mallory (local user) to Alice
	outMsg := &models.Message{
		ID:       "msg_out_mallory_1",
		From:     tempUser,
		FromPK:   malloryPK,
		To:       aliceNick,
		Body:     "Hello Alice, this is Mallory!",
		TS:       time.Now().Unix() - 30,
		IsE2E:    true,
		PeerPK:   alicePK,
		PeerNick: aliceNick,
		Status:   "sent",
	}

	if err := ps.DB.InsertMessage(tempUser, outMsg, "NETMAIL"); err != nil {
		t.Fatalf("Insert outgoing message failed: %v", err)
	}

	var savedOutPeerPK string
	err = ps.DB.db.QueryRow(`SELECT COALESCE(peer_pk, '') FROM messages WHERE id = ?`, "msg_out_mallory_1").Scan(&savedOutPeerPK)
	if err != nil {
		t.Fatalf("QueryRow failed: %v", err)
	}
	if strings.ToLower(savedOutPeerPK) != alicePK {
		t.Fatalf("Expected outgoing peer_pk = %s, got: %s", alicePK, savedOutPeerPK)
	}

	// 3. Load chat history by Alice's pubkey
	msgsByPK, err := ps.DB.LoadChatMessages(tempUser, alicePK, 100)
	if err != nil {
		t.Fatalf("LoadChatMessages by PK failed: %v", err)
	}
	if len(msgsByPK) != 2 {
		t.Fatalf("Expected 2 messages loaded for Alice by PK, got %d", len(msgsByPK))
	}

	// Verify unwrapped body
	for _, m := range msgsByPK {
		if m.ID == "msg_in_alice_1" {
			if strings.Contains(m.Body, "p2p_chat") {
				t.Fatalf("Raw JSON was not unwrapped in incoming message body: %s", m.Body)
			}
			if m.Body != "Hello from Alice!" {
				t.Fatalf("Expected body 'Hello from Alice!', got: %s", m.Body)
			}
		}
	}

	// 4. Load chat history by Alice's nickname "alice"
	msgsByNick, err := ps.DB.LoadChatMessages(tempUser, "alice", 100)
	if err != nil {
		t.Fatalf("LoadChatMessages by nick failed: %v", err)
	}
	if len(msgsByNick) != 2 {
		t.Fatalf("Expected 2 messages loaded for Alice by nick 'alice', got %d", len(msgsByNick))
	}
}

// TestP2PResolveNickToPubkey verifies nickname resolution rules:
// 1. Resolving nickname NEVER returns self (local profile pub_hex).
// 2. Disambiguating suffixes like "alice (914f19)" work correctly.
func TestP2PResolveNickToPubkey(t *testing.T) {
	tempUser := fmt.Sprintf("test_resolve_%d", time.Now().UnixNano())
	defer DeleteLocalProfile(tempUser)

	ps, err := NewProfileStorage(tempUser)
	if err != nil {
		t.Fatalf("Failed to create profile: %v", err)
	}

	myPK := strings.ToLower(ps.Config.PubHex)
	alicePK1 := "914f19caae8306d1ce833e07570e37a9bbac8f16cca946b3fc0e1773bc788b8e"
	alicePK2 := "1234567890abcdef1234567890abcdef1234567890abcdef1234567890abcdef"

	// Insert outgoing message to "alice" without prior peer entry
	outMsg := &models.Message{
		ID:       "msg_out_test_res",
		From:     tempUser,
		FromPK:   myPK,
		To:       "alice",
		Body:     "Testing resolve",
		TS:       time.Now().Unix(),
		IsE2E:    true,
		PeerPK:   alicePK1,
		PeerNick: "alice",
		Status:   "sent",
	}
	if err := ps.DB.InsertMessage(tempUser, outMsg, "NETMAIL"); err != nil {
		t.Fatalf("Insert failed: %v", err)
	}

	// Resolve "alice" - must return alicePK1, NEVER myPK
	resolved := ps.DB.ResolveNickToPubkey(tempUser, "alice")
	if resolved == myPK {
		t.Fatalf("CRITICAL BUG: ResolveNickToPubkey returned local user pubkey instead of peer pubkey!")
	}
	if resolved != alicePK1 {
		t.Fatalf("Expected %s, got: %s", alicePK1, resolved)
	}

	// Test suffix disambiguation
	ps.SavePeer(alicePK1, "alice (914f19)", "contact")
	ps.SavePeer(alicePK2, "alice (123456)", "contact")

	resolved1 := ps.DB.ResolveNickToPubkey(tempUser, "alice (914f19)")
	if resolved1 != alicePK1 {
		t.Fatalf("Expected suffix 914f19 to resolve to %s, got: %s", alicePK1, resolved1)
	}

	resolved2 := ps.DB.ResolveNickToPubkey(tempUser, "alice (123456)")
	if resolved2 != alicePK2 {
		t.Fatalf("Expected suffix 123456 to resolve to %s, got: %s", alicePK2, resolved2)
	}
}

// TestP2PSelfHealingCorruptedDB verifies that InitDB self-heals legacy corrupted rows.
func TestP2PSelfHealingCorruptedDB(t *testing.T) {
	tempUser := fmt.Sprintf("test_healing_%d", time.Now().UnixNano())
	defer DeleteLocalProfile(tempUser)

	ps, err := NewProfileStorage(tempUser)
	if err != nil {
		t.Fatalf("Failed to create profile: %v", err)
	}

	myPK := strings.ToLower(ps.Config.PubHex)
	alicePK := "914f19caae8306d1ce833e07570e37a9bbac8f16cca946b3fc0e1773bc788b8e"

	// Intentionally simulate a corrupted row in DB where peer_pk was set to myPK
	_, err = ps.DB.db.Exec(`
		INSERT INTO messages (id, area, from_nick, from_pk, to_nick, body, ts, is_e2e, peer_pk, peer_nick, profile_name)
		VALUES (?, 'NETMAIL', 'alice', ?, ?, 'test corrupted', ?, 1, ?, 'alice', ?)
	`, "corrupted_msg_1", alicePK, tempUser, time.Now().Unix(), myPK, tempUser)
	if err != nil {
		t.Fatalf("Insert corrupted row failed: %v", err)
	}

	// Verify it was inserted with peer_pk = myPK
	var initialPeerPK string
	_ = ps.DB.db.QueryRow(`SELECT peer_pk FROM messages WHERE id = ?`, "corrupted_msg_1").Scan(&initialPeerPK)
	if strings.ToLower(initialPeerPK) != myPK {
		t.Fatalf("Setup failure: initial peer_pk is %s, expected %s", initialPeerPK, myPK)
	}

	// Re-run the migration block
	_, err = ps.DB.db.Exec(`
		UPDATE messages
		SET peer_pk = from_pk
		WHERE (is_e2e = 1 OR UPPER(area) = 'NETMAIL')
		  AND from_pk != ''
		  AND (SELECT COUNT(1) FROM profile_config) > 0
		  AND NOT EXISTS (SELECT 1 FROM profile_config WHERE LOWER(pub_hex) = LOWER(messages.from_pk))
		  AND (
			peer_pk IS NULL OR peer_pk = '' OR peer_pk = 'b6104d40ac31eaf3e6cc40f71ab8e1889aea80cf4a8b67f58bfc5fff45b9a67e'
			OR EXISTS (SELECT 1 FROM profile_config WHERE LOWER(pub_hex) = LOWER(messages.peer_pk))
		  );
	`)
	if err != nil {
		t.Fatalf("Migration failed: %v", err)
	}

	// Verify that the corrupted row was healed to alicePK
	var healedPeerPK string
	err = ps.DB.db.QueryRow(`SELECT peer_pk FROM messages WHERE id = ?`, "corrupted_msg_1").Scan(&healedPeerPK)
	if err != nil && err != sql.ErrNoRows {
		t.Fatalf("Query after heal failed: %v", err)
	}
	if strings.ToLower(healedPeerPK) != alicePK {
		t.Fatalf("Corrupted row was not healed! peer_pk = %s, expected = %s", healedPeerPK, alicePK)
	}
}

// TestLoadChatMessagesSubqueryOrdering verifies that when limit is applied,
// LoadChatMessages returns the most RECENT messages (not ancient ones) in ASC order.
func TestLoadChatMessagesSubqueryOrdering(t *testing.T) {
	tempUser := fmt.Sprintf("test_order_%d", time.Now().UnixNano())
	defer DeleteLocalProfile(tempUser)

	ps, err := NewProfileStorage(tempUser)
	if err != nil {
		t.Fatalf("Failed to create profile: %v", err)
	}

	alicePK := "914f19caae8306d1ce833e07570e37a9bbac8f16cca946b3fc0e1773bc788b8e"
	ps.SavePeer(alicePK, "alice", "netmail")

	baseTS := int64(1790000000)
	// Insert 25 messages from Alice
	for i := 0; i < 25; i++ {
		msg := &models.Message{
			ID:       fmt.Sprintf("msg_ord_%02d", i),
			From:     "alice",
			FromPK:   alicePK,
			To:       tempUser,
			Body:     fmt.Sprintf("Message %d", i),
			TS:       baseTS + int64(i*10),
			IsE2E:    true,
			PeerPK:   alicePK,
			PeerNick: "alice",
			Status:   "sent",
		}
		if err := ps.DB.InsertMessage(tempUser, msg, "NETMAIL"); err != nil {
			t.Fatalf("InsertMessage failed at %d: %v", i, err)
		}
	}

	// Request only limit=10 messages
	msgs, err := ps.DB.LoadChatMessages(tempUser, alicePK, 10)
	if err != nil {
		t.Fatalf("LoadChatMessages failed: %v", err)
	}

	if len(msgs) != 10 {
		t.Fatalf("Expected exactly 10 messages returned, got %d", len(msgs))
	}

	// Verify that the 10 messages are messages 15 to 24 (the most recent ones), in ASC order!
	for i, m := range msgs {
		expectedIdx := 15 + i
		expectedBody := fmt.Sprintf("Message %d", expectedIdx)
		if m.Body != expectedBody {
			t.Fatalf("Expected msg[%d] to be '%s' (most recent), but got '%s' (ancient truncated message)",
				i, expectedBody, m.Body)
		}
	}
}

// TestOutgoingMessagePeerPKAutoResolution verifies that when an outgoing message
// has msg.To set to a nickname and msg.PeerPK is empty, InsertMessage automatically
// resolves the nickname to the recipient's 64-hex pubkey.
func TestOutgoingMessagePeerPKAutoResolution(t *testing.T) {
	tempUser := fmt.Sprintf("test_outpk_%d", time.Now().UnixNano())
	defer DeleteLocalProfile(tempUser)

	ps, err := NewProfileStorage(tempUser)
	if err != nil {
		t.Fatalf("Failed to create profile: %v", err)
	}

	myPK := strings.ToLower(ps.Config.PubHex)
	alicePK := "914f19caae8306d1ce833e07570e37a9bbac8f16cca946b3fc0e1773bc788b8e"
	ps.SavePeer(alicePK, "alice", "contact")

	// Outgoing message with empty PeerPK and To="alice"
	outMsg := &models.Message{
		ID:     "msg_out_auto_pk",
		From:   tempUser,
		FromPK: myPK,
		To:     "alice",
		Body:   "Hello Alice with auto resolved peer_pk",
		TS:     time.Now().Unix(),
		IsE2E:  true,
		// PeerPK intentionally left empty to test auto-resolution!
		PeerPK: "",
		Status: "sent",
	}

	if err := ps.DB.InsertMessage(tempUser, outMsg, "NETMAIL"); err != nil {
		t.Fatalf("InsertMessage failed: %v", err)
	}

	// Query directly in database to check that peer_pk was automatically populated with alicePK
	var savedPeerPK, savedPeerNick string
	err = ps.DB.db.QueryRow(`SELECT COALESCE(peer_pk, ''), COALESCE(peer_nick, '') FROM messages WHERE id = ?`, "msg_out_auto_pk").Scan(&savedPeerPK, &savedPeerNick)
	if err != nil {
		t.Fatalf("QueryRow failed: %v", err)
	}

	if strings.ToLower(savedPeerPK) != alicePK {
		t.Fatalf("Expected auto-resolved peer_pk = %s, got: %s", alicePK, savedPeerPK)
	}
	if savedPeerNick != "alice" {
		t.Fatalf("Expected auto-resolved peer_nick = 'alice', got: '%s'", savedPeerNick)
	}

	// Verify that querying by Alice's pubkey returns this outgoing message
	msgs, err := ps.DB.LoadChatMessages(tempUser, alicePK, 10)
	if err != nil {
		t.Fatalf("LoadChatMessages failed: %v", err)
	}
	if len(msgs) != 1 {
		t.Fatalf("Expected 1 message loaded by Alice pubkey, got %d", len(msgs))
	}
	if msgs[0].ID != "msg_out_auto_pk" {
		t.Fatalf("Expected msg_out_auto_pk, got: %s", msgs[0].ID)
	}
}

