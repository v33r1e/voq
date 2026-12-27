package mobile

import (
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"
	"time"

	"nostr_bbs/pkg/crypto"
	"nostr_bbs/pkg/models"
)

func TestDebugMobileChatHistory(t *testing.T) {
	tempDir, err := os.MkdirTemp("", "debug_mobile_chat_*")
	if err != nil {
		t.Fatalf("Failed to temp dir: %v", err)
	}
	defer os.RemoveAll(tempDir)

	dbKeyHex := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	SetDatabaseKey(dbKeyHex)
	SetBaseDataDir(tempDir)
	AddSearchBase(tempDir)

	engine := GetEngine()
	engine.SetBaseDataDir(tempDir)
	engine.SetDatabaseKey(dbKeyHex)

	listener := &mockListener{}
	if err := engine.Init(tempDir, filepath.Join(tempDir, "cache"), listener); err != nil {
		t.Fatalf("Engine.Init failed: %v", err)
	}

	netName := "Public Nostr BBS"
	netKey := "nostr_bbs_network_v1"
	userNick := "mobile_user"

	// Create mobile user account
	if _, err := engine.CreateAccount(userNick, netName, netKey); err != nil {
		t.Fatalf("CreateAccount failed: %v", err)
	}

	myPK := engine.GetMyPubKey()

	// Generate peer (Desktop GUI)
	peerPriv := make([]byte, 32)
	peerPriv[30] = 0xAA
	peerPriv[31] = 0xBB
	peerPKBytes, _ := crypto.PubKeyGen(peerPriv)
	peerPK := hex.EncodeToString(peerPKBytes)
	peerNick := "desktop_gui"

	_ = engine.AddContact(peerNick, peerPK)
	engine.client.Running = true

	// Simulate incoming event from Desktop GUI to mobile
	myPKBytes, _ := hex.DecodeString(myPK)
	encContent, _ := crypto.AEADEncrypt(peerPriv, myPKBytes, "Hello from Desktop GUI!", crypto.DefaultAEADDomain)

	incomingEv := &models.Event{
		ID:        "gui_msg_001",
		PubKey:    peerPK,
		CreatedAt: time.Now().Unix() - 100,
		Kind:      4,
		Tags: [][]string{
			{"p", myPK},
			{"nick", peerNick},
		},
		Content: encContent,
	}
	engine.client.HandleIncomingEvent(incomingEv)

	t.Logf("1. Dialogs JSON right after incoming message: %s", engine.GetChatDialogsJSON())
	t.Logf("2. Chat history right after incoming message: %s", engine.GetChatHistoryJSON("e2e", peerPK))

	// Send outgoing message from mobile user to peer by Nick!
	if err := engine.SendChatMessage("e2e", peerNick, "Hello back from mobile!", ""); err != nil {
		t.Logf("SendChatMessage by nick warning: %v, trying by PK...", err)
		if err2 := engine.SendChatMessage("e2e", peerPK, "Hello back from mobile!", ""); err2 != nil {
			t.Fatalf("SendChatMessage failed: %v", err2)
		}
	}

	t.Logf("1. Dialogs JSON right after outgoing message: %s", engine.GetChatDialogsJSON())
	t.Logf("2. Chat history right after outgoing message (by PK): %s", engine.GetChatHistoryJSON("e2e", peerPK))
	t.Logf("2. Chat history right after outgoing message (by Nick): %s", engine.GetChatHistoryJSON("e2e", peerNick))

	// Now switch network and switch back (or restart)
	t.Logf("Switching network to other_net...")
	_ = engine.SwitchNetwork("other_net")
	t.Logf("Switching network back to %s...", netKey)
	_ = engine.SwitchNetwork(netKey)

	dialogsAfter := engine.GetChatDialogsJSON()
	t.Logf("3. Dialogs JSON after network switch: %s", dialogsAfter)

	dbMessages, _ := engine.client.Storage.LoadAllMessages()
	for area, ms := range dbMessages {
		for _, m := range ms {
			t.Logf("DB msg in %s: ID=%s, from=%s, fromPK=%s, to=%s, peerPK=%s, isE2E=%v", area, m.ID, m.From, m.FromPK, m.To, m.PeerPK, m.IsE2E)
		}
	}
	directChatMsgs, err := engine.client.Storage.LoadChatMessages(peerPK)
	t.Logf("Storage.LoadChatMessages for %s: count=%d, err=%v", peerPK, len(directChatMsgs), err)

	chatHistoryAfterPK := engine.GetChatHistoryJSON("e2e", peerPK)
	t.Logf("4. Chat history after switch (by PK): %s", chatHistoryAfterPK)

	chatHistoryAfterNick := engine.GetChatHistoryJSON("e2e", peerNick)
	t.Logf("5. Chat history after switch (by Nick): %s", chatHistoryAfterNick)
}
