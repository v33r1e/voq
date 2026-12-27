package client

import (
	"fmt"
	"os"
	"testing"
	"time"

	"nostr_bbs/pkg/models"
	"nostr_bbs/pkg/storage"
)

func TestSQLite_FullMessageListRetrieval(t *testing.T) {
	tempProf := fmt.Sprintf("test_sqlite_full_%d", time.Now().UnixNano())
	tempNet := fmt.Sprintf("test_net_full_%d", time.Now().UnixNano())
	netDir := storage.GetNetworkStorageDir(tempNet)
	_ = os.MkdirAll(netDir, 0755)
	defer os.RemoveAll(netDir)
	defer storage.DeleteLocalProfile(tempProf)

	ps, err := storage.NewProfileStorageWithNetwork(tempProf, tempNet)
	if err != nil {
		t.Fatalf("Failed to create profile storage: %v", err)
	}

	areas := []string{"EN.NOSTR.BBS", "RU.LINUX", "RU.CRYPTO", "NETMAIL"}
	totalMsgs := 0

	// 1. Insert 100 messages into each area
	for _, a := range areas {
		for i := 1; i <= 100; i++ {
			msgID := fmt.Sprintf("msg_%s_%d", a, i)
			isE2E := (a == "NETMAIL")
			msg := &models.Message{
				ID:       msgID,
				From:     fmt.Sprintf("User%d", i%10),
				FromPK:   fmt.Sprintf("pk_%060d", i%10),
				To:       "All",
				Subj:     fmt.Sprintf("Topic %d in %s", i/5, a),
				Body:     fmt.Sprintf("Message payload body #%d for conference %s", i, a),
				TS:       time.Now().Unix() - int64(1000-i),
				IsE2E:    isE2E,
				PeerPK:   fmt.Sprintf("peer_%d", i),
				PeerNick: fmt.Sprintf("PeerNick_%d", i),
			}
			if i%10 == 0 {
				msg.ImageAttachment = map[string]interface{}{
					"path": fmt.Sprintf("/downloads/img_%d.jpg", i),
					"name": fmt.Sprintf("img_%d.jpg", i),
				}
			}
			if err := ps.InsertMessage(a, msg); err != nil {
				t.Fatalf("Failed to insert message into %s: %v", a, err)
			}
			totalMsgs++
		}
	}

	// 2. Instantiate NostrClient and verify all messages are loaded into memory and correctly threaded
	c, err := NewNostrClientWithNetwork(tempProf, "EN.NOSTR.BBS", false, tempNet)
	if err != nil {
		t.Fatalf("Failed to init client: %v", err)
	}

	loadedTotal := 0
	for _, a := range areas {
		msgs := c.AreaRawMessages[a]
		if len(msgs) != 100 {
			t.Fatalf("Expected 100 messages in %s, got %d", a, len(msgs))
		}
		loadedTotal += len(msgs)

		// Check attachment on message 10
		msg10 := msgs[9]
		if msg10.ImageAttachment == nil || msg10.ImageAttachment["name"] != "img_10.jpg" {
			t.Fatalf("Attachment corrupted for message 10 in %s: %v", a, msg10.ImageAttachment)
		}
	}

	if loadedTotal != totalMsgs {
		t.Fatalf("Expected %d total messages, got %d", totalMsgs, loadedTotal)
	}

	t.Logf("Successfully retrieved all %d messages from SQLite across %d echo conferences and Netmail", loadedTotal, len(areas))
}

func TestSQLite_ConferenceSwitchingSpeedBenchmark(t *testing.T) {
	tempProf := fmt.Sprintf("test_sqlite_bench_%d", time.Now().UnixNano())
	tempNet := fmt.Sprintf("test_net_bench_%d", time.Now().UnixNano())
	netDir := storage.GetNetworkStorageDir(tempNet)
	_ = os.MkdirAll(netDir, 0755)
	defer os.RemoveAll(netDir)
	defer storage.DeleteLocalProfile(tempProf)

	ps, err := storage.NewProfileStorageWithNetwork(tempProf, tempNet)
	if err != nil {
		t.Fatalf("Failed to create profile storage: %v", err)
	}

	conferences := []string{
		"EN.NOSTR.BBS", "RU.LINUX", "RU.CRYPTO", "RU.HARDWARE", "NOSTR.GENERAL",
		"RU.SYSADMIN", "RU.P2P", "RU.RETRO", "TALK", "NETMAIL",
	}

	// Populate 50 messages per conference
	for _, conf := range conferences {
		for i := 1; i <= 50; i++ {
			msg := &models.Message{
				ID:      fmt.Sprintf("bench_msg_%s_%d", conf, i),
				From:    fmt.Sprintf("Author_%d", i%5),
				FromPK:  "1111222233334444555566667777888899990000111122223333444455556666",
				To:      "All",
				Subj:    fmt.Sprintf("Subj %d in %s", i/3, conf),
				Body:    fmt.Sprintf("Body text %d", i),
				TS:      time.Now().Unix() - int64(100-i),
				IsE2E:   (conf == "NETMAIL"),
			}
			_ = ps.InsertMessage(conf, msg)
		}
	}

	c, err := NewNostrClientWithNetwork(tempProf, "EN.NOSTR.BBS", false, tempNet)
	if err != nil {
		t.Fatalf("Failed to init client: %v", err)
	}

	// Benchmark: switch conferences 100 times in a loop and measure total and avg time
	iterations := 100
	start := time.Now()
	for i := 0; i < iterations; i++ {
		targetConf := conferences[i%len(conferences)]
		c.SwitchArea(targetConf)
		if c.Area != targetConf {
			t.Fatalf("Expected active area %s, got %s", targetConf, c.Area)
		}
		if len(c.RawMessages) != 50 {
			t.Fatalf("Expected 50 messages in %s after switch, got %d", targetConf, len(c.RawMessages))
		}
	}
	elapsed := time.Since(start)
	avgPerSwitch := elapsed / time.Duration(iterations)

	t.Logf("Completed %d conference switches in %v (Average: %v per switch)", iterations, elapsed, avgPerSwitch)

	// Threshold: conference switching with in-memory caching and SQLite async persistence should take < 5ms per switch
	if avgPerSwitch > 5*time.Millisecond {
		t.Fatalf("Conference switching too slow: %v per switch (target < 5ms)", avgPerSwitch)
	}
}

func TestSQLite_MultiProfileSwitchingAndIsolation(t *testing.T) {
	profileAlice := fmt.Sprintf("test_alice_%d", time.Now().UnixNano())
	profileBob := fmt.Sprintf("test_bob_%d", time.Now().UnixNano())
	tempNet := fmt.Sprintf("test_net_multi_%d", time.Now().UnixNano())
	netDir := storage.GetNetworkStorageDir(tempNet)
	_ = os.MkdirAll(netDir, 0755)
	defer os.RemoveAll(netDir)
	defer storage.DeleteLocalProfile(profileAlice)
	defer storage.DeleteLocalProfile(profileBob)

	// 1. Initialize Alice and add Alice-specific data
	clientAlice, err := NewNostrClientWithNetwork(profileAlice, "EN.NOSTR.BBS", false, tempNet)
	if err != nil {
		t.Fatalf("Failed to create Alice: %v", err)
	}
	clientAlice.Nickname = "Alice"
	clientAlice.Storage.Config.Nickname = "Alice"
	_ = clientAlice.Storage.SaveConfig()

	msgAlice1 := &models.Message{
		ID:     "msg_alice_bbs_1",
		From:   "Alice",
		FromPK: clientAlice.Storage.Config.PubHex,
		To:     "All",
		Subj:   "Alice Public Post",
		Body:   "Hello from Alice in EN.NOSTR.BBS",
		TS:     time.Now().Unix() - 50,
	}
	msgAliceNetmail := &models.Message{
		ID:       "msg_alice_netmail_1",
		From:     "SecretFriend",
		FromPK:   "ffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff",
		To:       "Alice",
		Subj:     "Alice Secret",
		Body:     "Top secret for Alice only",
		TS:       time.Now().Unix() - 20,
		IsE2E:    true,
		PeerPK:   "ffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff",
		PeerNick: "SecretFriend",
	}
	clientAlice.InsertMessageIntoArea(msgAlice1, "EN.NOSTR.BBS")
	clientAlice.InsertMessageIntoArea(msgAliceNetmail, "NETMAIL")
	clientAlice.Storage.AddContact("AliceContact", "npub100000000000000000000000000000000000000000000000000000000000000", "manual")
	clientAlice.Storage.AddBlockedUser(models.BlockedUser{
		PubKey: "badactor00000000000000000000000000000000000000000000000000000000",
		Nick:   "Spammer",
		Reason: "Spamming Alice",
	})
	clientAlice.Storage.MarkAsRead("msg_alice_bbs_1")

	// 2. Initialize Bob and add Bob-specific data
	psBob, err := storage.NewProfileStorageWithNetwork(profileBob, tempNet)
	if err != nil {
		t.Fatalf("Failed to create Bob storage: %v", err)
	}
	psBob.Config.Nickname = "Bob"
	_ = psBob.SaveConfig()

	msgBob1 := &models.Message{
		ID:     "msg_bob_linux_1",
		From:   "Bob",
		FromPK: psBob.Config.PubHex,
		To:     "All",
		Subj:   "Bob Linux Kernel Question",
		Body:   "How to compile custom module?",
		TS:     time.Now().Unix() - 40,
	}
	msgBobNetmail := &models.Message{
		ID:       "msg_bob_netmail_1",
		From:     "BobPartner",
		FromPK:   "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
		To:       "Bob",
		Subj:     "Work Task",
		Body:     "Deploy server update",
		TS:       time.Now().Unix() - 10,
		IsE2E:    true,
		PeerPK:   "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
		PeerNick: "BobPartner",
	}
	_ = psBob.InsertMessage("RU.LINUX", msgBob1)
	_ = psBob.InsertMessage("NETMAIL", msgBobNetmail)
	psBob.AddContact("BobColleague", "npub122222222222222222222222222222222222222222222222222222222222222", "manual")

	// 3. Switch active client from Alice -> Bob
	t.Log("Switching active profile: Alice -> Bob...")
	if err := clientAlice.SwitchProfile(profileBob, tempNet); err != nil {
		t.Fatalf("SwitchProfile to Bob failed: %v", err)
	}

	// Verify Bob's view
	if clientAlice.Nickname != "Bob" {
		t.Fatalf("Expected active nickname Bob, got %s", clientAlice.Nickname)
	}
	if len(clientAlice.AreaRawMessages["RU.LINUX"]) != 1 || clientAlice.AreaRawMessages["RU.LINUX"][0].ID != "msg_bob_linux_1" {
		t.Fatalf("Bob's RU.LINUX messages missing or incorrect")
	}
	if len(clientAlice.AreaRawMessages["NETMAIL"]) != 1 || clientAlice.AreaRawMessages["NETMAIL"][0].ID != "msg_bob_netmail_1" {
		t.Fatalf("Bob's NETMAIL messages missing or incorrect")
	}
	// Verify Alice's messages and contacts are NOT in Bob's view (Strict Isolation)
	if len(clientAlice.AreaRawMessages["EN.NOSTR.BBS"]) != 0 {
		t.Fatalf("Alice's EN.NOSTR.BBS messages leaked into Bob's session!")
	}
	if clientAlice.Storage.Peers["AliceContact"].Nick != "" {
		t.Fatalf("Alice's contact leaked into Bob's address book!")
	}
	if clientAlice.Storage.IsBlocked("badactor00000000000000000000000000000000000000000000000000000000", "") {
		t.Fatalf("Alice's kill-list ban leaked into Bob's session!")
	}
	if clientAlice.Storage.IsRead("msg_alice_bbs_1") {
		t.Fatalf("Alice's read event state leaked into Bob's session!")
	}

	// 4. Switch active client back from Bob -> Alice
	t.Log("Switching active profile back: Bob -> Alice...")
	if err := clientAlice.SwitchProfile(profileAlice, tempNet); err != nil {
		t.Fatalf("SwitchProfile back to Alice failed: %v", err)
	}

	// Verify Alice's restored view
	if clientAlice.Nickname != "Alice" {
		t.Fatalf("Expected active nickname Alice, got %s", clientAlice.Nickname)
	}
	if len(clientAlice.AreaRawMessages["EN.NOSTR.BBS"]) != 1 || clientAlice.AreaRawMessages["EN.NOSTR.BBS"][0].ID != "msg_alice_bbs_1" {
		t.Fatalf("Alice's EN.NOSTR.BBS messages missing or incorrect after restore")
	}
	if len(clientAlice.AreaRawMessages["NETMAIL"]) != 1 || clientAlice.AreaRawMessages["NETMAIL"][0].ID != "msg_alice_netmail_1" {
		t.Fatalf("Alice's NETMAIL messages missing or incorrect after restore")
	}
	// Verify Bob's messages are NOT in Alice's view
	if len(clientAlice.AreaRawMessages["RU.LINUX"]) != 0 {
		t.Fatalf("Bob's RU.LINUX messages leaked into Alice's session!")
	}
	if clientAlice.Storage.Peers["BobColleague"].Nick != "" {
		t.Fatalf("Bob's contact leaked into Alice's address book!")
	}
	if !clientAlice.Storage.IsBlocked("badactor00000000000000000000000000000000000000000000000000000000", "") {
		t.Fatalf("Alice's kill-list ban was not restored!")
	}
	if !clientAlice.Storage.IsRead("msg_alice_bbs_1") {
		t.Fatalf("Alice's read event was not restored!")
	}

	t.Log("Successfully verified complete multi-profile switching and strict data isolation in SQLite")
}
