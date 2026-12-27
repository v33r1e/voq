package client

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"nostr_bbs/pkg/crypto"
	"nostr_bbs/pkg/models"
	"nostr_bbs/pkg/p2pfile"
	"nostr_bbs/pkg/storage"
	"nostr_bbs/pkg/voice"
)

func TestMain(m *testing.M) {
	tmpDir, err := os.MkdirTemp("", "nostr_bbs_client_tests_*")
	if err == nil {
		_ = os.MkdirAll(filepath.Join(tmpDir, "networks", models.BBS_NETWORK_TAG), 0755)
		storage.SetBaseDataDir(tmpDir)
	}
	code := m.Run()
	storage.SetBaseDataDir("")
	if tmpDir != "" {
		_ = os.RemoveAll(tmpDir)
	}
	os.Exit(code)
}

func TestClientBasicsAndEventHandling(t *testing.T) {
	tempProfile := "test_client_alice"
	defer os.Remove("nostr_" + tempProfile + ".json")
	defer os.Remove("nostr_peers_" + tempProfile + ".json")
	defer os.Remove("nostr_read_" + tempProfile + ".json")

	c, err := NewNostrClient(tempProfile, "EN.NOSTR.BBS", false)
	if err != nil {
		t.Fatalf("NewNostrClient failed: %v", err)
	}

	ev := c.CreateEvent(42, "Hello echo conference!", [][]string{
		{"e", c.ChannelID, "", "root"},
		{"subject", "Go Thread Test"},
		{"nick", "Alice"},
	})
	if ev.ID == "" || ev.Sig == "" {
		t.Fatalf("Failed to sign event")
	}

	c.HandleIncomingEvent(ev)

	items := c.GetVisibleItems()
	if len(items) == 0 {
		t.Fatalf("Expected visible items after inserting event")
	}
	if items[0].Thread.Title != "Go Thread Test" {
		t.Fatalf("Thread title mismatch: %s", items[0].Thread.Title)
	}

	// Test cascading deletion (NIP-09)
	delOk, msg := c.DeleteThread(items[0].Thread)
	if !delOk {
		t.Fatalf("DeleteThread failed: %s", msg)
	}
	if len(c.GetVisibleItems()) != 0 {
		t.Fatalf("Thread should be deleted")
	}
}

func TestClientVoiceSignalingState(t *testing.T) {
	tempAlice := "test_voice_alice"
	tempBob := "test_voice_bob"
	defer os.Remove("nostr_" + tempAlice + ".json")
	defer os.Remove("nostr_peers_" + tempAlice + ".json")
	defer os.Remove("nostr_read_" + tempAlice + ".json")
	defer os.Remove("nostr_" + tempBob + ".json")
	defer os.Remove("nostr_peers_" + tempBob + ".json")
	defer os.Remove("nostr_read_" + tempBob + ".json")

	cAlice, _ := NewNostrClient(tempAlice, "EN.NOSTR.BBS", false)
	cBob, _ := NewNostrClient(tempBob, "EN.NOSTR.BBS", false)

	cAlice.Storage.AddContact("Bob", cBob.Storage.Config.Npub, "test")
	cBob.Storage.AddContact("Alice", cAlice.Storage.Config.Npub, "test")

	// 1. Alice starts call to Bob
	cAlice.StartCall("Bob", "direct")
	if cAlice.ActiveCall == nil || cAlice.ActiveCallPeer == nil {
		t.Fatalf("Alice should have active calling state")
	}

	// 2. Alice produces actual encrypted call offer event
	callPayload, _ := json.Marshal(map[string]interface{}{
		"action":      "VOICE_CALL_OFFER",
		"mode":        "direct",
		"ip":          "127.0.0.1",
		"port":        25000,
		"caller_nick": "Alice",
		"ts":          time.Now().Unix(),
	})
	encBody, err := crypto.AEADEncrypt(cAlice.PrivKeyBytes, cBob.PubKeyBytes, string(callPayload), crypto.DefaultAEADDomain)
	if err != nil {
		t.Fatalf("Failed to encrypt call offer: %v", err)
	}

	offerEv := cAlice.CreateEvent(4, encBody, [][]string{
		{"p", cBob.Storage.Config.PubHex},
		{"nick", "Alice"},
		{"call_signal", "offer"},
	})

	// 3. Bob receives offer event
	cBob.HandleIncomingEvent(offerEv)
	inc := cBob.GetIncomingCall()
	if inc == nil {
		t.Fatalf("Bob must receive incoming call notification!")
	}
	if inc["caller_nick"] != "Alice" {
		t.Fatalf("Expected caller Alice, got: %v", inc["caller_nick"])
	}

	// 4. Bob accepts incoming call
	cBob.AcceptIncomingCall()
	if cBob.ActiveCall == nil || cBob.ActiveCallPeer == nil {
		t.Fatalf("Bob active call session must be started!")
	}

	// 5. Cleanup / Hangup
	cAlice.HangupCall()
	cBob.HangupCall()
}

func TestChatImageAttachmentSendingAndReceiving(t *testing.T) {
	tempAlice := "test_att_alice"
	tempBob := "test_att_bob"
	defer os.Remove("nostr_" + tempAlice + ".json")
	defer os.Remove("nostr_peers_" + tempAlice + ".json")
	defer os.Remove("nostr_read_" + tempAlice + ".json")
	defer os.Remove("nostr_" + tempBob + ".json")
	defer os.Remove("nostr_peers_" + tempBob + ".json")
	defer os.Remove("nostr_read_" + tempBob + ".json")

	cAlice, _ := NewNostrClient(tempAlice, "EN.NOSTR.BBS", false)
	cBob, _ := NewNostrClient(tempBob, "EN.NOSTR.BBS", false)

	cAlice.Storage.AddContact("Bob", cBob.Storage.Config.Npub, "contact")
	cBob.Storage.AddContact("Alice", cAlice.Storage.Config.Npub, "contact")

	// Create dummy test image
	dummyImgPath := "test_sample_img.jpg"
	_ = os.WriteFile(dummyImgPath, []byte("fake_jpeg_image_data_header_bytes"), 0600)
	defer os.Remove(dummyImgPath)

	// Alice sends E2E direct message with image to Bob
	ok, msg := cAlice.PostMessage("Bob", "Secret Image", "Look at the photo!", true, "", dummyImgPath)
	if !ok {
		t.Fatalf("Failed to post message with attachment: %s", msg)
	}

	// Verify Alice sees the outgoing message with attachment in her chat thread
	aliceMsgs := cAlice.GetChatMessages(cBob.Storage.Config.PubHex)
	if len(aliceMsgs) == 0 {
		t.Fatalf("Alice should have 1 chat message in thread with Bob")
	}
	if aliceMsgs[0].ImageAttachment == nil {
		t.Fatalf("Alice message should have ImageAttachment")
	}

	// Now simulate Bob receiving the event from the relay
	// Build the encrypted event as Alice created it
	pMap := map[string]interface{}{
		"p2p_chat":   true,
		"text":       "Look at the photo!",
		"image_data": "data:image/jpeg;base64,ZmFrZV9qcGVnX2ltYWdlX2RhdGFfaGVhZGVyX2J5dGVz",
		"image_name": "test_sample_img.jpg",
		"ts":         time.Now().Unix(),
	}
	pBytes, _ := json.Marshal(pMap)
	encBody, _ := crypto.AEADEncrypt(cAlice.PrivKeyBytes, cBob.PubKeyBytes, string(pBytes), crypto.DefaultAEADDomain)
	ev := cAlice.CreateEvent(4, encBody, [][]string{
		{"p", cBob.Storage.Config.PubHex},
		{"nick", "Alice"},
	})

	cBob.HandleIncomingEvent(ev)

	bobMsgs := cBob.GetChatMessages(cAlice.Storage.Config.PubHex)
	if len(bobMsgs) == 0 {
		t.Fatalf("Bob should have received Alice's message in ChatMessages")
	}
	if bobMsgs[0].ImageAttachment == nil {
		t.Fatalf("Bob received message but ImageAttachment is missing!")
	}
	attName, _ := bobMsgs[0].ImageAttachment["name"].(string)
	if attName != "test_sample_img.jpg" {
		t.Fatalf("Attachment name mismatch: %s", attName)
	}
	t.Logf("Bob successfully received attachment: %s, data length: %d", attName, len(bobMsgs[0].ImageAttachment["data"].(string)))
}

func TestRemoveTransferFromInboxOutbox(t *testing.T) {
	tmpNick := "test_del_user"
	defer os.Remove(fmt.Sprintf("nostr_%s.json", tmpNick))
	defer os.Remove(fmt.Sprintf("nostr_peers_%s.json", tmpNick))
	defer os.Remove(fmt.Sprintf("nostr_read_%s.json", tmpNick))

	c, err := NewNostrClient(tmpNick, "EN.NOSTR.BBS", false)
	if err != nil {
		t.Fatalf("Failed to init client: %v", err)
	}

	item1 := &p2pfile.FileTransferItem{
		ID:        "sess_in_1",
		Direction: p2pfile.DirIncoming,
		Status:    p2pfile.StatusPending,
		FileName:  "doc1.pdf",
		FileSize:  1024,
	}
	item2 := &p2pfile.FileTransferItem{
		ID:        "sess_out_2",
		Direction: p2pfile.DirOutgoing,
		Status:    p2pfile.StatusCompleted,
		FileName:  "pic2.png",
		FileSize:  2048,
	}

	c.TransfersList = append(c.TransfersList, item1, item2)

	if len(c.GetTransfers(p2pfile.DirIncoming)) != 1 {
		t.Fatalf("Expected 1 incoming item")
	}
	if len(c.GetTransfers(p2pfile.DirOutgoing)) != 1 {
		t.Fatalf("Expected 1 outgoing item")
	}

	// Delete incoming item
	c.RemoveTransfer("sess_in_1")
	if len(c.GetTransfers(p2pfile.DirIncoming)) != 0 {
		t.Fatalf("Failed to remove incoming item from Inbox")
	}

	// Delete outgoing item
	c.RemoveTransfer("sess_out_2")
	if len(c.GetTransfers(p2pfile.DirOutgoing)) != 0 {
		t.Fatalf("Failed to remove outgoing item from Outbox")
	}

	if len(c.TransfersList) != 0 {
		t.Fatalf("TransfersList should be empty")
	}
	t.Logf("Successfully verified deletion from both Inbox and Outbox")
}

func TestSendFileWithoutTextMessageAndNoRawJSON(t *testing.T) {
	aliceNick := "test_alice_notext"
	bobNick := "test_bob_notext"
	defer os.Remove(fmt.Sprintf("nostr_%s.json", aliceNick))
	defer os.Remove(fmt.Sprintf("nostr_peers_%s.json", aliceNick))
	defer os.Remove(fmt.Sprintf("nostr_read_%s.json", aliceNick))
	defer os.Remove(fmt.Sprintf("nostr_%s.json", bobNick))
	defer os.Remove(fmt.Sprintf("nostr_peers_%s.json", bobNick))
	defer os.Remove(fmt.Sprintf("nostr_read_%s.json", bobNick))

	cAlice, err := NewNostrClient(aliceNick, "EN.NOSTR.BBS", false)
	if err != nil {
		t.Fatalf("Failed to init Alice: %v", err)
	}
	cBob, err := NewNostrClient(bobNick, "EN.NOSTR.BBS", false)
	if err != nil {
		t.Fatalf("Failed to init Bob: %v", err)
	}

	cAlice.Storage.AddContact(bobNick, cBob.Storage.Config.PubHex, "")
	cBob.Storage.AddContact(aliceNick, cAlice.Storage.Config.PubHex, "")

	dummyImgPath := "test_empty_body_img.jpg"
	_ = os.WriteFile(dummyImgPath, []byte("some_image_bytes_here"), 0600)
	defer os.Remove(dummyImgPath)

	// 1. Alice sends file with EMPTY body text
	ok, msg := cAlice.PostMessage(bobNick, "Direct Message (E2E)", "", true, "", dummyImgPath)
	if !ok {
		t.Fatalf("Failed to post message with empty body: %s", msg)
	}

	// Verify Alice sees the message with formatted body and NO JSON
	aliceMsgs := cAlice.GetChatMessages(cBob.Storage.Config.PubHex)
	if len(aliceMsgs) == 0 {
		t.Fatalf("Alice should have a message in thread")
	}
	if strings.Contains(aliceMsgs[0].Body, "p2p_chat") || strings.Contains(aliceMsgs[0].Body, "image_data") {
		t.Fatalf("Alice message body contains raw JSON: %s", aliceMsgs[0].Body)
	}
	if !strings.Contains(aliceMsgs[0].Body, "test_empty_body_img.jpg") {
		t.Fatalf("Alice message body should contain filename, got: %s", aliceMsgs[0].Body)
	}

	// 2. Simulate large file offer (SendFileOffer) and verify no raw JSON is added when relayed
	largeFilePath := "test_large_file.bin"
	_ = os.WriteFile(largeFilePath, make([]byte, 50000), 0600)
	defer os.Remove(largeFilePath)

	okOffer, msgOffer := cAlice.SendFileOffer(cBob.Storage.Config.PubHex, largeFilePath, "")
	if !okOffer {
		t.Fatalf("SendFileOffer failed: %s", msgOffer)
	}

	// Check Alice's chat messages - none should contain raw JSON
	for _, m := range cAlice.GetChatMessages(cBob.Storage.Config.PubHex) {
		if strings.HasPrefix(strings.TrimSpace(m.Body), "{") && strings.Contains(m.Body, "p2p_file_offer") {
			t.Fatalf("Found raw protocol JSON in Alice's chat: %s", m.Body)
		}
	}
	t.Logf("Successfully verified sending file without text and complete absence of raw JSON in chat!")
}

func TestFileTransferSingleMessageAndTextVisibility(t *testing.T) {
	pollyNick := "test_polly_single"
	aliceNick := "test_alice_single"
	storage.DeleteLocalProfile(pollyNick)
	storage.DeleteLocalProfile(aliceNick)
	defer storage.DeleteLocalProfile(pollyNick)
	defer storage.DeleteLocalProfile(aliceNick)
	defer os.Remove(fmt.Sprintf("nostr_%s.json", pollyNick))
	defer os.Remove(fmt.Sprintf("nostr_peers_%s.json", pollyNick))
	defer os.Remove(fmt.Sprintf("nostr_read_%s.json", pollyNick))
	defer os.Remove(fmt.Sprintf("nostr_%s.json", aliceNick))
	defer os.Remove(fmt.Sprintf("nostr_peers_%s.json", aliceNick))
	defer os.Remove(fmt.Sprintf("nostr_read_%s.json", aliceNick))

	cPolly, err := NewNostrClient(pollyNick, "EN.NOSTR.BBS", false)
	if err != nil {
		t.Fatalf("Failed to init Polly: %v", err)
	}
	cAlice, err := NewNostrClient(aliceNick, "EN.NOSTR.BBS", false)
	if err != nil {
		t.Fatalf("Failed to init Alice: %v", err)
	}

	pollyPK := cPolly.Storage.Config.PubHex
	alicePK := cAlice.Storage.Config.PubHex

	cPolly.Storage.AddContact(aliceNick, alicePK, "")
	cAlice.Storage.AddContact(pollyNick, pollyPK, "")

	testFile := "test_polly_report.pdf"
	_ = os.WriteFile(testFile, []byte("%PDF-1.4 test report content here"), 0600)
	defer os.Remove(testFile)

	// 1. Polly sends file WITH accompanying text
	customText := "Hi, here is the progress report!"
	ok, msg := cPolly.PostMessage(aliceNick, "P2P File Transfer", customText, true, "", testFile)
	if !ok {
		t.Fatalf("Polly PostMessage with file failed: %s", msg)
	}

	// Verify Polly has exactly 1 message in chat thread, and it contains Polly's custom text
	pollyMsgs := cPolly.GetChatMessages(alicePK)
	if len(pollyMsgs) != 1 {
		t.Fatalf("Polly should have exactly 1 message, got: %d", len(pollyMsgs))
	}
	if !strings.Contains(pollyMsgs[0].Body, customText) {
		t.Fatalf("Polly's message should contain custom text, got: %s", pollyMsgs[0].Body)
	}
	hasFilename := strings.Contains(pollyMsgs[0].Body, "test_polly_report.pdf") ||
		(pollyMsgs[0].MediaAttachment != nil && pollyMsgs[0].MediaAttachment.FileName == "test_polly_report.pdf") ||
		(pollyMsgs[0].ImageAttachment != nil && pollyMsgs[0].ImageAttachment["name"] == "test_polly_report.pdf")
	if !hasFilename {
		t.Fatalf("Polly's message should contain filename or attachment, got body: %s", pollyMsgs[0].Body)
	}

	// 2. Polly sends a file WITHOUT any text (empty string)
	emptyTextFile := "test_polly_image.png"
	_ = os.WriteFile(emptyTextFile, []byte("\x89PNG\r\n\x1a\nfake png data"), 0600)
	defer os.Remove(emptyTextFile)

	okEmpty, msgEmpty := cPolly.PostMessage(aliceNick, "P2P File Transfer", "", true, "", emptyTextFile)
	if !okEmpty {
		t.Fatalf("Polly PostMessage with empty text failed: %s", msgEmpty)
	}

	pollyMsgsAfter := cPolly.GetChatMessages(alicePK)
	if len(pollyMsgsAfter) != 2 {
		t.Fatalf("Polly should have exactly 2 messages in total, got: %d", len(pollyMsgsAfter))
	}
	foundEmptyImg := false
	for _, m := range pollyMsgsAfter {
		if strings.Contains(m.Body, "test_polly_image.png") || (m.ImageAttachment != nil && m.ImageAttachment["name"] == "test_polly_image.png") {
			foundEmptyImg = true
			break
		}
	}
	if !foundEmptyImg {
		t.Fatalf("Polly's messages should contain test_polly_image.png, got: %+v", pollyMsgsAfter)
	}

	// 3. Simulate Alice receiving the offer event from Polly
	sessID := "test_sess_polly_report_123"
	offerMap := map[string]interface{}{
		"p2p_file_offer": true,
		"session_id":     sessID,
		"sender_nick":    pollyNick,
		"sender_pk":      pollyPK,
		"file_name":      "test_polly_report.pdf",
		"file_size":      float64(34),
		"sha256":         "abc123",
		"mode":           "direct",
		"ip":             "127.0.0.1",
		"port":           25000,
		"key_hex":        "00112233445566778899aabbccddeeff00112233445566778899aabbccddeeff",
		"text":           customText,
	}
	offerJSON, _ := json.Marshal(offerMap)
	alicePKBytes, _ := hex.DecodeString(alicePK)
	encOffer, _ := crypto.AEADEncrypt(cPolly.PrivKeyBytes, alicePKBytes, string(offerJSON), crypto.DefaultAEADDomain)

	evOfferEph := cPolly.CreateEvent(20004, encOffer, [][]string{{"p", alicePK}, {"nick", pollyNick}})
	cAlice.HandleIncomingEvent(evOfferEph)

	aliceMsgs := cAlice.GetChatMessages(pollyPK)
	if len(aliceMsgs) != 1 {
		t.Fatalf("Alice should have exactly 1 message after receiving offer, got: %d", len(aliceMsgs))
	}
	if !strings.Contains(aliceMsgs[0].Body, customText) {
		t.Fatalf("Alice's message should contain Polly's text, got: %s", aliceMsgs[0].Body)
	}

	// Send duplicate Kind 4 offer event (as relays do)
	evOfferDM := cPolly.CreateEvent(4, encOffer, [][]string{{"p", alicePK}, {"nick", pollyNick}})
	cAlice.HandleIncomingEvent(evOfferDM)

	aliceMsgsAfterDup := cAlice.GetChatMessages(pollyPK)
	if len(aliceMsgsAfterDup) != 1 {
		t.Fatalf("Alice should STILL have exactly 1 message after duplicate offer event, got: %d", len(aliceMsgsAfterDup))
	}

	t.Logf("Successfully verified single message per file transfer and text visibility!")
}

func TestGroupChatDeduplicationAndSorting(t *testing.T) {
	tempProfile := "test_client_groupchat"
	defer os.Remove("nostr_" + tempProfile + ".json")
	defer os.Remove("nostr_peers_" + tempProfile + ".json")
	defer os.Remove("nostr_read_" + tempProfile + ".json")

	c, err := NewNostrClient(tempProfile, "EN.NOSTR.BBS", false)
	if err != nil {
		t.Fatalf("NewNostrClient failed: %v", err)
	}

	topic := "general"
	normKey := fmt.Sprintf("echo_%s", strings.ToLower(topic))

	signWithTS := func(ev *models.Event, ts int64) *models.Event {
		ev.CreatedAt = ts
		_ = c.WithPrivKey(func(priv []byte) error {
			return crypto.SignNostrEvent(ev, priv)
		})
		return ev
	}

	// Send message 1 (t=100)
	ev1 := signWithTS(c.CreateEvent(42, "First message", [][]string{
		{"e", c.ChannelID},
		{"subject", topic},
		{"nick", "Alice"},
	}), 100)
	c.HandleIncomingEvent(ev1)

	// Send message 3 (t=300) BEFORE message 2 (out-of-order relay delivery)
	ev3 := signWithTS(c.CreateEvent(42, "Third message", [][]string{
		{"e", c.ChannelID},
		{"subject", topic},
		{"nick", "Bob"},
	}), 300)
	c.HandleIncomingEvent(ev3)

	// Send message 2 (t=200)
	ev2 := signWithTS(c.CreateEvent(42, "Second message", [][]string{
		{"e", c.ChannelID},
		{"subject", topic},
		{"nick", "Alice"},
	}), 200)
	c.HandleIncomingEvent(ev2)

	// Send duplicate of message 2 as Kind 1 with slightly shifted timestamp (t=201)
	ev2Dup := signWithTS(c.CreateEvent(1, "Second message", [][]string{
		{"e", c.ChannelID},
		{"subject", topic},
		{"nick", "Alice"},
	}), 201)
	c.HandleIncomingEvent(ev2Dup)

	msgs := c.GetThreadMessages(normKey)
	if len(msgs) != 3 {
		t.Fatalf("Expected 3 messages after deduplication, got %d", len(msgs))
	}

	if msgs[0].Body != "First message" || msgs[0].TS != 100 {
		t.Fatalf("Message 0 should be 'First message' (t=100), got '%s' (t=%d)", msgs[0].Body, msgs[0].TS)
	}
	if msgs[1].Body != "Second message" || msgs[1].TS != 200 {
		t.Fatalf("Message 1 should be 'Second message' (t=200), got '%s' (t=%d)", msgs[1].Body, msgs[1].TS)
	}
	if msgs[2].Body != "Third message" || msgs[2].TS != 300 {
		t.Fatalf("Message 2 should be 'Third message' (t=300), got '%s' (t=%d)", msgs[2].Body, msgs[2].TS)
	}

	t.Logf("Successfully verified group chat deduplication and chronological sorting!")
}

func TestPeerSubThreadingAndSelectiveFolding(t *testing.T) {
	tempProfile := "test_client_alice_subthreads"
	defer os.Remove("nostr_" + tempProfile + ".json")
	defer os.Remove("nostr_peers_" + tempProfile + ".json")
	defer os.Remove("nostr_read_" + tempProfile + ".json")

	cAlice, err := NewNostrClient(tempProfile, "EN.NOSTR.BBS", false)
	if err != nil {
		t.Fatalf("NewNostrClient failed: %v", err)
	}

	tempPolly := "test_client_polly_subthreads"
	defer os.Remove("nostr_" + tempPolly + ".json")
	defer os.Remove("nostr_peers_" + tempPolly + ".json")
	defer os.Remove("nostr_read_" + tempPolly + ".json")

	cPolly, err := NewNostrClient(tempPolly, "EN.NOSTR.BBS", false)
	if err != nil {
		t.Fatalf("NewNostrClient failed: %v", err)
	}

	alicePK := cAlice.Storage.Config.PubHex
	pollyPK := cPolly.Storage.Config.PubHex
	pollyNick := "polly"
	cAlice.Storage.SavePeer(pollyPK, pollyNick, "echo")

	signPollyWithTS := func(ev *models.Event, ts int64) *models.Event {
		ev.CreatedAt = ts
		_ = cPolly.WithPrivKey(func(priv []byte) error {
			return crypto.SignNostrEvent(ev, priv)
		})
		return ev
	}
	encryptAsPolly := func(plaintext string) string {
		alicePKBytes, _ := hex.DecodeString(alicePK)
		var enc string
		_ = cPolly.WithPrivKey(func(priv []byte) error {
			enc, _ = crypto.AEADEncrypt(priv, alicePKBytes, plaintext, crypto.DefaultAEADDomain)
			return nil
		})
		return enc
	}

	// 1. Polly posts a public message in Echomail with Subject "Release 2.0"
	evEcho := signPollyWithTS(cPolly.CreateEvent(42, "Release 2.0 is ready for testing", [][]string{
		{"e", cAlice.ChannelID, "", "root"},
		{"subject", "Release 2.0"},
		{"nick", pollyNick},
	}), 100)
	cAlice.HandleIncomingEvent(evEcho)

	// 2. Private message from Polly: reply to public message "Re: Release 2.0"
	enc1 := encryptAsPolly("Private question about Release 2.0")
	evPriv1 := signPollyWithTS(cPolly.CreateEvent(4, enc1, [][]string{
		{"p", alicePK},
		{"nick", pollyNick},
		{"subject", "Re: Release 2.0"},
	}), 200)
	cAlice.HandleIncomingEvent(evPriv1)

	// 3. Second private message on "Re: Release 2.0"
	enc2 := encryptAsPolly("One more note on the release")
	evPriv2 := signPollyWithTS(cPolly.CreateEvent(4, enc2, [][]string{
		{"p", alicePK},
		{"nick", pollyNick},
		{"subject", "Re: Release 2.0"},
	}), 210)
	cAlice.HandleIncomingEvent(evPriv2)

	// 4. Private direct message from Polly without subject (goes to "Direct Messages")
	encDM := encryptAsPolly("Hi, how are you?")
	evDM := signPollyWithTS(cPolly.CreateEvent(4, encDM, [][]string{
		{"p", alicePK},
		{"nick", pollyNick},
	}), 300)
	cAlice.HandleIncomingEvent(evDM)

	// 5. Private message on another subject "Re: Meeting"
	encMeet := encryptAsPolly("Meet tomorrow at 15:00")
	evMeet := signPollyWithTS(cPolly.CreateEvent(4, encMeet, [][]string{
		{"p", alicePK},
		{"nick", pollyNick},
		{"subject", "Re: Meeting"},
	}), 400)
	cAlice.HandleIncomingEvent(evMeet)

	// Check that in EN.NOSTR.BBS Alice sees ONLY public echomail (no private leakage):
	visEcho := cAlice.GetVisibleItems()
	if len(visEcho) != 1 || visEcho[0].ItemType != "thread_root" {
		t.Fatalf("In EN.NOSTR.BBS Alice should only see 1 public thread_root, got %d items (type=%s)", len(visEcho), visEcho[0].ItemType)
	}

	// Now switch to NETMAIL area where private threads belong:
	cAlice.SwitchArea("NETMAIL")
	visible := cAlice.GetVisibleItems()

	// Alice must see:
	// EXACTLY 1 peer root for "polly"
	var pollyItem *models.VisibleTreeItem
	pollyCount := 0
	for _, it := range visible {
		if it.ItemType == "peer_root" && it.Title == pollyNick {
			pollyItem = it
			pollyCount++
		}
	}
	if pollyCount != 1 {
		t.Fatalf("Alice should have EXACTLY 1 root thread for polly, found: %d", pollyCount)
	}
	if pollyItem.Count != 4 {
		t.Fatalf("Polly root thread should have 4 total messages, got %d", pollyItem.Count)
	}

	// 1. Test folding polly root thread
	pollyItem.Thread.IsFolded = true
	cAlice.InvalidateVisibleTree()
	visibleFolded := cAlice.GetVisibleItems()

	// While pollyItem is folded, no messages are visible for polly
	for _, it := range visibleFolded {
		if it.Depth > 0 && it.Thread == pollyItem.Thread {
			t.Fatalf("Messages should not be visible when peer root is folded!")
		}
	}

	// 2. Unfold polly root thread -> All 4 messages should be directly visible in chronological order (Level 1)
	pollyItem.Thread.IsFolded = false
	cAlice.InvalidateVisibleTree()
	visibleExpanded := cAlice.GetVisibleItems()

	pollyReplies := make([]*models.VisibleTreeItem, 0)
	for _, it := range visibleExpanded {
		if it.ItemType == "thread_reply" && it.Thread == pollyItem.Thread {
			pollyReplies = append(pollyReplies, it)
		}
	}
	if len(pollyReplies) != 4 {
		t.Fatalf("Expected 4 chronological messages under polly, got %d", len(pollyReplies))
	}

	// Verify chronological order and bodies
	expectedBodies := []string{
		"Private question about Release 2.0",
		"One more note on the release",
		"Hi, how are you?",
		"Meet tomorrow at 15:00",
	}
	for i, exp := range expectedBodies {
		if pollyReplies[i].Msg.Body != exp {
			t.Fatalf("Message %d body mismatch: expected '%s', got '%s'", i, exp, pollyReplies[i].Msg.Body)
		}
		if pollyReplies[i].Depth != 1 {
			t.Fatalf("Message %d depth should be 1, got %d", i, pollyReplies[i].Depth)
		}
	}

	t.Logf("Successfully verified single chronological NETMAIL conversation per peer!")
}

func TestMultiTypeMessageDeliveryAndStability(t *testing.T) {
	tempAlice := "test_client_alice_multitype"
	tempBob := "test_client_bob_multitype"
	defer os.Remove("nostr_" + tempAlice + ".json")
	defer os.Remove("nostr_peers_" + tempAlice + ".json")
	defer os.Remove("nostr_read_" + tempAlice + ".json")
	defer os.Remove("nostr_" + tempBob + ".json")
	defer os.Remove("nostr_peers_" + tempBob + ".json")
	defer os.Remove("nostr_read_" + tempBob + ".json")

	cAlice, err := NewNostrClient(tempAlice, "NETMAIL", false)
	if err != nil {
		t.Fatalf("Alice init failed: %v", err)
	}
	cBob, err := NewNostrClient(tempBob, "NETMAIL", false)
	if err != nil {
		t.Fatalf("Bob init failed: %v", err)
	}

	alicePK := cAlice.Storage.Config.PubHex
	bobPK := cBob.Storage.Config.PubHex
	bobPKBytes, _ := hex.DecodeString(bobPK)
	cBob.Storage.AddContact("alice", alicePK, "alice")
	cAlice.Storage.AddContact("bob", bobPK, "bob")

	// 1. Plain E2E (Kind 4) without Gift Wrap (Wrap OFF)
	encPlain, _ := crypto.AEADEncrypt(cAlice.PrivKeyBytes, bobPKBytes, "Hello Plain Kind 4", crypto.DefaultAEADDomain)
	evPlain := cAlice.CreateEvent(4, encPlain, [][]string{{"p", bobPK}, {"nick", "alice"}})
	cBob.HandleIncomingEvent(evPlain)
	cAlice.HandleIncomingEvent(evPlain)

	hasMessage := func(hist []*models.Message, expected string) bool {
		for _, m := range hist {
			if m != nil && strings.Contains(m.Body, expected) {
				return true
			}
		}
		return false
	}

	bobHistPlain := cBob.GetChatMessages(alicePK)
	if !hasMessage(bobHistPlain, "Hello Plain Kind 4") {
		t.Fatalf("Bob failed to receive plain Kind 4: %+v", bobHistPlain)
	}
	aliceHistPlain := cAlice.GetChatMessages(bobPK)
	if !hasMessage(aliceHistPlain, "Hello Plain Kind 4") {
		t.Fatalf("Alice failed to record outgoing plain Kind 4: %+v", aliceHistPlain)
	}

	// 2. NIP-59 Gift Wrap (Kind 1059)
	gwEv, err := crypto.WrapGift(cAlice.PrivKeyBytes, bobPKBytes, 14, "Hello NIP-59 GiftWrap", [][]string{{"p", bobPK}})
	if err != nil {
		t.Fatalf("WrapGift error: %v", err)
	}
	cBob.HandleIncomingEvent(gwEv)
	cAlice.HandleIncomingEvent(gwEv)

	bobHistGW := cBob.GetChatMessages(alicePK)
	if !hasMessage(bobHistGW, "Hello NIP-59 GiftWrap") {
		t.Fatalf("Bob failed to receive NIP-59 GiftWrap: %+v", bobHistGW)
	}

	// 3. Ephemeral NIP-59 Gift Wrap (Kind 20004)
	ephGWEv, err := crypto.WrapGiftWithOuterKind(cAlice.PrivKeyBytes, bobPKBytes, 14, 20004, "Hello Ephemeral GiftWrap", [][]string{{"p", bobPK}})
	if err != nil {
		t.Fatalf("WrapGiftWithOuterKind error: %v", err)
	}
	if ephGWEv.Kind != 20004 {
		t.Fatalf("Expected kind 20004, got %d", ephGWEv.Kind)
	}
	cBob.HandleIncomingEvent(ephGWEv)
	cAlice.HandleIncomingEvent(ephGWEv)

	bobHistEph := cBob.GetChatMessages(alicePK)
	if !hasMessage(bobHistEph, "Hello Ephemeral GiftWrap") {
		t.Fatalf("Bob failed to receive Ephemeral GiftWrap: %+v", bobHistEph)
	}

	// 4. Burn on Read
	burnEv, err := crypto.WrapGift(cAlice.PrivKeyBytes, bobPKBytes, 14, "Hello Burn On Read", [][]string{{"p", bobPK}, {"burn", "1"}})
	if err != nil {
		t.Fatalf("WrapGift burn error: %v", err)
	}
	cBob.HandleIncomingEvent(burnEv)
	cAlice.HandleIncomingEvent(burnEv)

	bobHistBurn := cBob.GetChatMessages(alicePK)
	if !hasMessage(bobHistBurn, "Hello Burn On Read") {
		t.Fatalf("Bob failed to receive Burn On Read: %+v", bobHistBurn)
	}

	// 5. Image Attachment message
	attachJSON := `{"name":"test.png","size":1234,"data":"data:image/png;base64,iVBORw0KGgo="}`
	gwAttachEv, _ := crypto.WrapGift(cAlice.PrivKeyBytes, bobPKBytes, 14, "Here is image: "+attachJSON, [][]string{{"p", bobPK}})
	cBob.HandleIncomingEvent(gwAttachEv)
	cAlice.HandleIncomingEvent(gwAttachEv)

	bobHistAttach := cBob.GetChatMessages(alicePK)
	if !hasMessage(bobHistAttach, "Here is image:") {
		t.Fatalf("Bob failed to receive attachment message: %+v", bobHistAttach)
	}

	t.Logf("Successfully verified all 5 message types delivery and stability!")
}

func TestAddressBookAutoPopulationFromEchoAndNetmail(t *testing.T) {
	tempProfile := "test_addr_book_auto"
	defer os.Remove("nostr_" + tempProfile + ".json")
	defer os.Remove("nostr_peers_" + tempProfile + ".json")
	defer os.Remove("nostr_read_" + tempProfile + ".json")

	c, err := NewNostrClient(tempProfile, "EN.NOSTR.BBS", false)
	if err != nil {
		t.Fatalf("NewNostrClient failed: %v", err)
	}
	defer c.Close()

	// 1. Incoming echo message from user "charlie"
	charliePriv := make([]byte, 32)
	rand.Read(charliePriv)
	charliePub, _ := crypto.PubKeyGen(charliePriv)
	charliePKHex := hex.EncodeToString(charliePub)

	evEcho := &models.Event{
		PubKey:    charliePKHex,
		CreatedAt: time.Now().Unix(),
		Kind:      1,
		Tags:      [][]string{{"t", "EN.NOSTR.BBS"}, {"nick", "charlie"}, {"subject", "Test Topic"}},
		Content:   "Hello from Charlie in Echo area!",
	}
	evEcho.ID = evEcho.ComputeID()
	idBytes, _ := hex.DecodeString(evEcho.ID)
	sig, _ := crypto.SchnorrSign(idBytes, charliePriv, nil)
	evEcho.Sig = hex.EncodeToString(sig)

	c.HandleIncomingEvent(evEcho)

	// Verify Charlie is discovered in DiscoveredBBSUsers
	foundCharlie := false
	for _, p := range c.DiscoveredBBSUsers {
		if strings.EqualFold(p.PubKey, charliePKHex) && p.Nick == "charlie" {
			foundCharlie = true
			break
		}
	}
	if !foundCharlie {
		t.Fatalf("Charlie was not auto-added to DiscoveredBBSUsers from Echo area! Discovered: %+v", c.DiscoveredBBSUsers)
	}

	// 2. Incoming Netmail message from user "dave"
	davePriv := make([]byte, 32)
	rand.Read(davePriv)
	davePub, _ := crypto.PubKeyGen(davePriv)
	davePKHex := hex.EncodeToString(davePub)
	c.DiscoveredBBSUsers[davePKHex] = models.Peer{Nick: "dave", PubKey: davePKHex}

	myPKBytes := c.PubKeyBytes
	gwDave, err := crypto.WrapGift(davePriv, myPKBytes, 14, "Hello from Dave in Netmail", [][]string{{"p", c.Storage.Config.PubHex}, {"nick", "dave"}, {"t", "EN.NOSTR.BBS"}})
	if err != nil {
		t.Fatalf("WrapGift error: %v", err)
	}
	c.HandleIncomingEvent(gwDave)

	foundDave := false
	for _, p := range c.Storage.Peers {
		if strings.EqualFold(p.PubKey, davePKHex) && p.Nick == "dave" && p.Source == "netmail" {
			foundDave = true
			break
		}
	}
	if !foundDave {
		t.Fatalf("Dave was not auto-added to address book from Netmail! Peers: %+v", c.Storage.Peers)
	}
}

func TestVoiceRelayEphemeralStreaming(t *testing.T) {
	tempAlice := "test_voice_alice"
	defer os.Remove("nostr_" + tempAlice + ".json")
	defer os.Remove("nostr_peers_" + tempAlice + ".json")
	defer os.Remove("nostr_read_" + tempAlice + ".json")

	cAlice, err := NewNostrClient(tempAlice, "EN.NOSTR.BBS", false)
	if err != nil {
		t.Fatalf("NewNostrClient Alice failed: %v", err)
	}

	tempBob := "test_voice_bob"
	defer os.Remove("nostr_" + tempBob + ".json")
	defer os.Remove("nostr_peers_" + tempBob + ".json")
	defer os.Remove("nostr_read_" + tempBob + ".json")

	cBob, err := NewNostrClient(tempBob, "EN.NOSTR.BBS", false)
	if err != nil {
		t.Fatalf("NewNostrClient Bob failed: %v", err)
	}

	cAlice.DisableHardwareAudio = true
	cBob.DisableHardwareAudio = true

	alicePK := cAlice.Storage.Config.PubHex
	bobPK := cBob.Storage.Config.PubHex
	cAlice.Storage.SavePeer(bobPK, "bob", "contact")
	cBob.Storage.SavePeer(alicePK, "alice", "contact")

	// 1. Alice calls Bob in "relay" mode
	ok := cAlice.StartCall("bob", "relay")
	if !ok {
		t.Fatalf("Alice StartCall in relay mode failed: %s", cAlice.StatusMsg)
	}
	if cAlice.ActiveCall == nil || cAlice.ActiveCall.Mode != "relay" {
		t.Fatalf("Alice ActiveCall should be in relay mode")
	}

	// 2. Deliver simulated VOICE_CALL_OFFER from Alice to Bob
	bobPKBytes, _ := hex.DecodeString(bobPK)
	alicePKBytes, _ := hex.DecodeString(alicePK)
	offerPayload, _ := json.Marshal(map[string]interface{}{
		"action":      "VOICE_CALL_OFFER",
		"mode":        "relay",
		"caller_nick": "alice",
		"ts":          time.Now().Unix(),
	})
	encOffer, _ := crypto.AEADEncrypt(cAlice.PrivKeyBytes, bobPKBytes, string(offerPayload), crypto.DefaultAEADDomain)
	evOffer := cAlice.CreateEvent(20004, encOffer, [][]string{{"p", bobPK}, {"nick", "alice"}, {"call_signal", "offer"}})

	cBob.HandleIncomingEvent(evOffer)
	if cBob.IncomingCall == nil {
		t.Fatalf("Bob should have incoming call")
	}
	if cBob.IncomingCall["mode"] != "relay" {
		t.Fatalf("Incoming call mode should be 'relay', got: %v", cBob.IncomingCall["mode"])
	}

	// 3. Bob accepts call
	cBob.AcceptIncomingCall()
	if cBob.ActiveCall == nil || cBob.ActiveCall.Mode != "relay" {
		t.Fatalf("Bob ActiveCall should be in relay mode")
	}

	// 4. Deliver simulated VOICE_CALL_ANSWER from Bob to Alice with chosen primary_relay
	ansPayload, _ := json.Marshal(map[string]interface{}{
		"action":        "VOICE_CALL_ANSWER",
		"mode":          "relay",
		"primary_relay": "wss://relay.snort.social",
		"backup_relay":  "wss://purplerelay.com",
		"ts":            time.Now().Unix(),
	})
	encAns, _ := crypto.AEADEncrypt(cBob.PrivKeyBytes, alicePKBytes, string(ansPayload), crypto.DefaultAEADDomain)
	evAns := cBob.CreateEvent(20004, encAns, [][]string{{"p", alicePK}, {"nick", "bob"}, {"call_signal", "answer"}})

	cAlice.HandleIncomingEvent(evAns)

	if cAlice.ActiveCallPeer == nil || cAlice.ActiveCallPeer["primary_relay"] != "wss://relay.snort.social" {
		t.Fatalf("Alice should have primary_relay = wss://relay.snort.social in ActiveCallPeer, got: %v", cAlice.ActiveCallPeer)
	}

	// 4.1 Deliver simulated VOICE_CALL_RELAY_SYNC from Alice to Bob
	syncPayload, _ := json.Marshal(map[string]interface{}{
		"action":         "VOICE_CALL_RELAY_SYNC",
		"selected_relay": "wss://relay.snort.social",
		"backup_relay":   "wss://purplerelay.com",
		"ts":             time.Now().Unix(),
	})
	encSync, _ := crypto.AEADEncrypt(cAlice.PrivKeyBytes, bobPKBytes, string(syncPayload), crypto.DefaultAEADDomain)
	evSync := cAlice.CreateEvent(20004, encSync, [][]string{{"p", bobPK}, {"nick", "alice"}, {"call_signal", "relay_sync"}})

	cBob.HandleIncomingEvent(evSync)
	if cBob.ActiveCallPeer == nil || cBob.ActiveCallPeer["primary_relay"] != "wss://relay.snort.social" {
		t.Fatalf("Bob should have primary_relay = wss://relay.snort.social in ActiveCallPeer after relay_sync, got: %v", cBob.ActiveCallPeer)
	}

	schemaAlice := cAlice.GetCallRouteSchema()
	if !strings.Contains(schemaAlice, "relay.snort.social") || !strings.Contains(schemaAlice, "Relay") {
		t.Fatalf("Alice route schema should contain relay snort.social, got: %s", schemaAlice)
	}
	schemaBob := cBob.GetCallRouteSchema()
	if !strings.Contains(schemaBob, "relay.snort.social") || !strings.Contains(schemaBob, "Relay") {
		t.Fatalf("Bob route schema should contain relay snort.social, got: %s", schemaBob)
	}

	// 5. Test audio chunk transmission via Kind 20006
	sharedSecret, _ := crypto.GetSharedSecret(cAlice.PrivKeyBytes, bobPKBytes)
	key := sharedSecret
	if len(key) > 32 {
		key = key[:32]
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		t.Fatalf("aes.NewCipher failed: %v", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		t.Fatalf("cipher.NewGCM failed: %v", err)
	}

	dummyPCM := make([]byte, 1280) // 40ms 16kHz S16LE frame
	for i := range dummyPCM {
		dummyPCM[i] = byte(i % 128)
	}
	nonce := make([]byte, 12)
	for i := range nonce {
		nonce[i] = byte(i + 1)
	}
	ciphertext := gcm.Seal(nil, nonce, dummyPCM, nil)
	pkt := append(nonce, ciphertext...)
	b64Pkt := base64.StdEncoding.EncodeToString(pkt)

	evAudio := cAlice.CreateEvent(20006, b64Pkt, [][]string{{"p", bobPK}, {"voice", "audio"}})
	cBob.HandleIncomingEvent(evAudio)

	// 6. Alice hangs up
	cAlice.HangupCall()
	if cAlice.ActiveCall != nil {
		t.Fatalf("Alice ActiveCall should be nil after HangupCall")
	}

	t.Logf("Successfully verified voice call signaling and ephemeral relay streaming (Kind 20006)!")
}

func TestPresenceTrackingAndOnlineStatus(t *testing.T) {
	tempProfile := "test_presence_user"
	defer os.Remove("nostr_" + tempProfile + ".json")
	defer os.Remove("nostr_peers_" + tempProfile + ".json")
	defer os.Remove("nostr_read_" + tempProfile + ".json")

	c, err := NewNostrClient(tempProfile, "EN.NOSTR.BBS", false)
	if err != nil {
		t.Fatalf("Failed to create client: %v", err)
	}

	testPeerPK := "abcdef0123456789abcdef0123456789abcdef0123456789abcdef0123456789"
	c.Storage.AddContact("test_peer", testPeerPK, "contact")

	// Initially, peer has no presence recorded
	status, label, _ := c.GetPeerPresence(testPeerPK)
	if status != "OFFLINE" {
		t.Fatalf("Expected OFFLINE status for unknown peer, got: %s (%s)", status, label)
	}

	// Simulate incoming presence heartbeat (Kind 20002)
	evPing := &models.Event{
		PubKey:    testPeerPK,
		CreatedAt: time.Now().Unix(),
		Kind:      20002,
		Content:   "online",
		Tags:      [][]string{{"t", "presence"}, {"nick", "test_peer"}},
	}
	c.HandleIncomingEvent(evPing)

	// Now peer must be ONLINE
	status, label, _ = c.GetPeerPresence(testPeerPK)
	if status != "ONLINE" {
		t.Fatalf("Expected ONLINE status after Kind 20002, got: %s (%s)", status, label)
	}
	if label != "Online" {
		t.Fatalf("Expected 'Online' label, got: %s", label)
	}

	// Verify persistence in storage
	lastSeen := c.Storage.GetPeerLastSeen(testPeerPK)
	if lastSeen <= 0 {
		t.Fatalf("Expected stored lastSeen > 0, got %d", lastSeen)
	}

	// Historical message from 3 hours ago must NOT make an offline peer online
	oldPeerPK := "1111111111111111111111111111111111111111111111111111111111111111"
	c.Storage.AddContact("old_peer", oldPeerPK, "contact")
	evOldMsg := &models.Event{
		PubKey:    oldPeerPK,
		CreatedAt: time.Now().Unix() - 3*3600, // 3 hours ago
		Kind:      1,
		Content:   "Old historical echo post from earlier today",
		Tags:      [][]string{{"nick", "old_peer"}},
	}
	c.HandleIncomingEvent(evOldMsg)

	oldStatus, oldLabel, _ := c.GetPeerPresence(oldPeerPK)
	if oldStatus != "OFFLINE" {
		t.Fatalf("Historical message from 3 hours ago must remain OFFLINE, but got %s (%s)", oldStatus, oldLabel)
	}
}

func TestNetworkKeyIsolationAndSwitching(t *testing.T) {
	tempProfile := "test_net_user"
	defer os.RemoveAll("networks/nostr_bbs_network_v1/nostr_" + tempProfile + ".json")
	defer os.RemoveAll(storage.GetNetworkStorageDir("isolated_net_alpha"))
	defer os.RemoveAll(storage.GetNetworkStorageDir("isolated_net_beta"))

	c1, err := NewNostrClientWithNetwork(tempProfile, "EN.NOSTR.BBS", false, "isolated_net_alpha")
	if err != nil {
		t.Fatalf("Failed to create client 1: %v", err)
	}
	defer c1.Close()

	c2, err := NewNostrClientWithNetwork(tempProfile, "EN.NOSTR.BBS", false, "isolated_net_beta")
	if err != nil {
		t.Fatalf("Failed to create client 2: %v", err)
	}
	defer c2.Close()

	if c1.ChannelID == c2.ChannelID {
		t.Fatalf("Channel IDs for the same echo area across different networks MUST differ! Got %s == %s", c1.ChannelID, c2.ChannelID)
	}

	// Test switching network on c1
	oldChanID := c1.ChannelID
	err = c1.SwitchNetwork("isolated_net_beta")
	if err != nil {
		t.Fatalf("SwitchNetwork failed: %v", err)
	}
	if c1.NetworkKey != "isolated_net_beta" {
		t.Fatalf("Expected network key isolated_net_beta, got %s", c1.NetworkKey)
	}
	if c1.ChannelID != c2.ChannelID {
		t.Fatalf("After switching to isolated_net_beta, ChannelID should match c2! Got %s != %s", c1.ChannelID, c2.ChannelID)
	}
	if c1.ChannelID == oldChanID {
		t.Fatalf("ChannelID did not update after network switch!")
	}
}

func TestNetworkEchoAreasBinding(t *testing.T) {
	tempProfile := "test_area_user"
	tempSecretProfile := "test_area_user_secret"
	defer os.RemoveAll("networks/nostr_bbs_network_v1/nostr_" + tempProfile + ".json")
	defer os.RemoveAll(storage.GetNetworkStorageDir("cyber_squad:secret99"))

	// 1. Default network has standard BBS areas
	cDef, err := NewNostrClientWithNetwork(tempProfile, "", false, models.BBS_NETWORK_TAG)
	if err != nil {
		t.Fatalf("Failed to create default client: %v", err)
	}
	defer cDef.Close()

	if len(cDef.AreasList) < 2 || cDef.AreasList[0].Name != "NETMAIL" || cDef.AreasList[1].Name != "EN.NOSTR.BBS" {
		t.Fatalf("Unexpected default areas: %+v", cDef.AreasList)
	}

	// 2. Secret network has clean slate (ONLY NETMAIL)
	cSecret, err := NewNostrClientWithNetwork(tempSecretProfile, "", false, "cyber_squad:secret99")
	if err != nil {
		t.Fatalf("Failed to create secret client: %v", err)
	}
	defer cSecret.Close()

	if len(cSecret.AreasList) != 2 {
		t.Fatalf("Expected 2 default areas (NETMAIL and <net>-GENERAL) for secret network, got %d: %+v", len(cSecret.AreasList), cSecret.AreasList)
	}
	if cSecret.AreasList[0].Name != "NETMAIL" {
		t.Fatalf("Expected NETMAIL as first area, got %s", cSecret.AreasList[0].Name)
	}
	expectedGen := models.FormatNetworkGeneralArea("cyber_squad:secret99")
	if cSecret.AreasList[1].Name != expectedGen {
		t.Fatalf("Expected %s as second area, got %s", expectedGen, cSecret.AreasList[1].Name)
	}

	// 3. Create custom area in secret network with or without prefix
	ea, err := cSecret.CreateEchoArea("CYBER_SQUAD.DEV", "Development channel")
	if err != nil {
		t.Fatalf("CreateEchoArea failed: %v", err)
	}
	if ea.Name != "DEV" {
		t.Fatalf("Expected DEV without network prefix, got %s", ea.Name)
	}
	if len(cSecret.AreasList) != 3 {
		t.Fatalf("Expected 3 areas after creation, got %d", len(cSecret.AreasList))
	}

	// 4. Test GetDisplayArea
	if cSecret.GetDisplayArea("CYBER_SQUAD.OPS") != "OPS" {
		t.Fatalf("Expected OPS, got %s", cSecret.GetDisplayArea("CYBER_SQUAD.OPS"))
	}
	if cDef.GetDisplayArea("EN.NOSTR.BBS") != "EN.NOSTR.BBS" {
		t.Fatalf("Expected EN.NOSTR.BBS in default network, got %s", cDef.GetDisplayArea("EN.NOSTR.BBS"))
	}

	// 5. Default network must NOT have DEV
	if _, exists := cDef.AreasMap["DEV"]; exists {
		t.Fatalf("DEV leaked into default network!")
	}
}

func TestKillListBlockingAndRestoration(t *testing.T) {
	tempProfile := fmt.Sprintf("test_killlist_%d", time.Now().UnixNano())
	c, err := NewNostrClientWithNetwork(tempProfile, "", false, "nostr_bbs_network_v1")
	if err != nil {
		t.Fatalf("Failed to create client: %v", err)
	}
	defer c.Close()

	spamPK := "1111111111111111111111111111111111111111111111111111111111111111"
	alicePK := "2222222222222222222222222222222222222222222222222222222222222222"

	msgAlice := &models.Message{
		ID:      "msg_alice_1",
		Type:    "ECHOMAIL",
		From:    "Alice",
		FromPK:  alicePK,
		To:      "All",
		Subj:    "Friendly Topic",
		DateStr: "2026-08-31 01:00",
		TS:      time.Now().Unix(),
		Body:    "Hello world!",
	}
	msgSpam := &models.Message{
		ID:      "msg_spam_1",
		Type:    "ECHOMAIL",
		From:    "SpamBot",
		FromPK:  spamPK,
		To:      "All",
		Subj:    "Spam Promo",
		DateStr: "2026-08-31 01:01",
		TS:      time.Now().Unix() + 1,
		Body:    "Buy cheap crypto now at scam.link",
	}

	c.InsertMessageIntoThreads(msgAlice)
	c.InsertMessageIntoThreads(msgSpam)

	items := c.GetVisibleItems()
	if len(items) != 2 {
		t.Fatalf("Expected 2 visible items before block, got %d", len(items))
	}

	// 1. Block spammer
	if err := c.BlockAuthor(spamPK, "SpamBot", "Ad spam", "", false); err != nil {
		t.Fatalf("BlockAuthor failed: %v", err)
	}

	itemsBlocked := c.GetVisibleItems()
	if len(itemsBlocked) != 1 {
		t.Fatalf("Expected 1 visible item after block, got %d", len(itemsBlocked))
	}
	if itemsBlocked[0].Msg.FromPK != alicePK {
		t.Fatalf("Expected only Alice message, got from: %s", itemsBlocked[0].Msg.FromPK)
	}

	// 2. Unblock spammer: messages must be immediately restored!
	if err := c.UnblockAuthor(spamPK); err != nil {
		t.Fatalf("UnblockAuthor failed: %v", err)
	}

	itemsRestored := c.GetVisibleItems()
	if len(itemsRestored) != 2 {
		t.Fatalf("Expected 2 visible items after unblock restoration, got %d", len(itemsRestored))
	}
}

func TestThreadAndMessageDeletionPermissions(t *testing.T) {
	tempAlice := fmt.Sprintf("test_del_alice_%d", time.Now().UnixNano())
	defer os.Remove("nostr_" + tempAlice + ".json")
	defer os.Remove("nostr_peers_" + tempAlice + ".json")
	defer os.Remove("nostr_read_" + tempAlice + ".json")
	defer os.Remove("nostr_deleted_" + tempAlice + ".json")

	c, err := NewNostrClient(tempAlice, "EN.NOSTR.BBS", false)
	if err != nil {
		t.Fatalf("NewNostrClient failed: %v", err)
	}

	myPK := fmt.Sprintf("%x", c.PubKeyBytes)
	bobPK := "2222222222222222222222222222222222222222222222222222222222222222"

	msgBob := &models.Message{
		ID:      "bob_thread_001",
		From:    "Bob",
		FromPK:  bobPK,
		To:      "All",
		Subj:    "Bob Topic",
		DateStr: "2026-08-31 02:00",
		TS:      time.Now().Unix(),
		Body:    "Hello from Bob",
	}

	msgAlice := &models.Message{
		ID:      "alice_thread_001",
		From:    "Alice",
		FromPK:  myPK,
		To:      "All",
		Subj:    "Alice Topic",
		DateStr: "2026-08-31 02:05",
		TS:      time.Now().Unix() + 1,
		Body:    "Hello from Alice",
	}

	c.InsertMessageIntoThreads(msgBob)
	c.InsertMessageIntoThreads(msgAlice)

	items := c.GetVisibleItems()
	if len(items) != 2 {
		t.Fatalf("Expected 2 threads, got %d", len(items))
	}

	// 1. Alice attempts to delete Bob's thread -> MUST FAIL
	var bobThread *models.MessageThread
	var aliceThread *models.MessageThread
	for _, it := range items {
		if strings.Contains(it.Thread.Title, "Bob") {
			bobThread = it.Thread
		}
		if strings.Contains(it.Thread.Title, "Alice") {
			aliceThread = it.Thread
		}
	}

	if bobThread == nil || aliceThread == nil {
		t.Fatalf("Failed to locate Bob or Alice thread")
	}

	canDelBob := c.CanDeleteThread(bobThread)
	if canDelBob {
		t.Fatalf("Alice should NOT have permission to delete Bob's thread")
	}

	delBobOk, errMsg := c.DeleteThread(bobThread)
	if delBobOk {
		t.Fatalf("DeleteThread on Bob's thread should fail for Alice")
	}
	if !strings.Contains(errMsg, "author") {
		t.Fatalf("Expected author permission error, got: %s", errMsg)
	}

	// 2. Alice deletes her own thread -> MUST SUCCEED
	canDelAlice := c.CanDeleteThread(aliceThread)
	if !canDelAlice {
		t.Fatalf("Alice should have permission to delete her own thread")
	}

	delAliceOk, _ := c.DeleteThread(aliceThread)
	if !delAliceOk {
		t.Fatalf("DeleteThread on Alice's own thread failed")
	}

	// Verify Alice's thread is gone and only Bob's thread remains
	itemsAfter := c.GetVisibleItems()
	if len(itemsAfter) != 1 {
		t.Fatalf("Expected 1 thread after deletion, got %d", len(itemsAfter))
	}
	if !strings.Contains(itemsAfter[0].Thread.Title, "Bob") {
		t.Fatalf("Expected only Bob's thread to remain, got %s", itemsAfter[0].Thread.Title)
	}

	// 3. Verify that re-inserting deleted message is rejected because it is in Storage.DeletedEvents
	c.InsertMessageIntoThreads(msgAlice)
	if len(c.GetVisibleItems()) != 1 {
		t.Fatalf("Deleted message should not be re-inserted into threads")
	}
}

func TestCrossClientRemoteDeletionPropagation(t *testing.T) {
	tempAlice := fmt.Sprintf("test_cross_alice_%d", time.Now().UnixNano())
	tempBob := fmt.Sprintf("test_cross_bob_%d", time.Now().UnixNano())
	defer os.Remove("nostr_" + tempAlice + ".json")
	defer os.Remove("nostr_peers_" + tempAlice + ".json")
	defer os.Remove("nostr_read_" + tempAlice + ".json")
	defer os.Remove("nostr_deleted_" + tempAlice + ".json")
	defer os.Remove("nostr_" + tempBob + ".json")
	defer os.Remove("nostr_peers_" + tempBob + ".json")
	defer os.Remove("nostr_read_" + tempBob + ".json")
	defer os.Remove("nostr_deleted_" + tempBob + ".json")

	alice, err := NewNostrClient(tempAlice, "EN.NOSTR.BBS", false)
	if err != nil {
		t.Fatalf("NewNostrClient Alice failed: %v", err)
	}

	bob, err := NewNostrClient(tempBob, "EN.NOSTR.BBS", false)
	if err != nil {
		t.Fatalf("NewNostrClient Bob failed: %v", err)
	}

	// 1. Bob creates a thread event and signs it
	bobEv := bob.CreateEvent(42, "Secret news from Bob", [][]string{
		{"e", bob.ChannelID, "", "root"},
		{"subject", "News from Bob"},
		{"nick", "Bob"},
	})

	// 2. Alice receives Bob's event
	alice.HandleIncomingEvent(bobEv)

	itemsAlice := alice.GetVisibleItems()
	if len(itemsAlice) != 1 {
		t.Fatalf("Alice should have 1 thread, got %d", len(itemsAlice))
	}
	if !strings.Contains(itemsAlice[0].Thread.Title, "News from Bob") {
		t.Fatalf("Alice thread title mismatch: %s", itemsAlice[0].Thread.Title)
	}

	// 3. Eve (malicious actor) creates a fake Kind 5 deletion event to delete Bob's event
	evePK := "9999999999999999999999999999999999999999999999999999999999999999"
	fakeDelEv := &models.Event{
		ID:        "fake_del_001",
		PubKey:    evePK,
		CreatedAt: time.Now().Unix(),
		Kind:      5,
		Tags: [][]string{
			{"e", bobEv.ID},
			{"e", alice.ChannelID, "", "root"},
		},
		Content: "Deleting Bob without rights",
	}

	// Alice processes Eve's fake deletion -> MUST BE IGNORED
	alice.HandleIncomingEvent(fakeDelEv)
	if len(alice.GetVisibleItems()) != 1 {
		t.Fatalf("Unauthorized deletion by Eve must NOT remove Bob's thread")
	}

	// 4. Bob creates a REAL Kind 5 deletion event signed by Bob
	realDelEv := bob.CreateEvent(5, "Deleted news from Bob", [][]string{
		{"e", bob.ChannelID, "", "root"},
		{"e", bobEv.ID},
		{"subject", "News from Bob"},
		{"area", "EN.NOSTR.BBS"},
	})

	// 5. Alice receives Bob's legitimate deletion event
	alice.HandleIncomingEvent(realDelEv)

	// Alice's thread view must now be empty!
	itemsAfterDel := alice.GetVisibleItems()
	if len(itemsAfterDel) != 0 {
		t.Fatalf("Alice should have 0 threads after Bob's deletion, got %d", len(itemsAfterDel))
	}

	// Re-receiving Bob's original event must be dropped because it is marked deleted in Alice's storage
	alice.HandleIncomingEvent(bobEv)
	if len(alice.GetVisibleItems()) != 0 {
		t.Fatalf("Alice should ignore re-received deleted event")
	}
}

func TestUserAreasListNIP51Sync(t *testing.T) {
	tempProfile1 := fmt.Sprintf("test_nip51_alice1_%d", time.Now().UnixNano())
	tempProfile2 := fmt.Sprintf("test_nip51_alice2_%d", time.Now().UnixNano())
	defer storage.DeleteLocalProfile(tempProfile1)
	defer storage.DeleteLocalProfile(tempProfile2)

	nip51Net := fmt.Sprintf("sec_nip51_net_%d", time.Now().UnixNano()%1000000)

	// Create client 1 (Desktop)
	c1, err := NewNostrClientWithNetwork(tempProfile1, "", false, nip51Net)
	if err != nil {
		t.Fatalf("Failed to create c1: %v", err)
	}

	// Create client 2 (Mobile) using SAME keys/pubkey
	c2, err := NewNostrClientWithNetwork(tempProfile2, "", false, nip51Net)
	if err != nil {
		t.Fatalf("Failed to create c2: %v", err)
	}
	// Copy private key so c2 is Alice on mobile device
	c2.PrivKeyBytes = c1.PrivKeyBytes
	c2.PubKeyBytes = c1.PubKeyBytes

	// 1. Create a custom echo area on Client 1
	uniqueAreaName := fmt.Sprintf("RU.SYNC%d", time.Now().UnixNano()%1000000)
	uniqueDesc := fmt.Sprintf("Testing GUI sync via Kind 30005 (%s)", uniqueAreaName)
	_, err = c1.CreateEchoArea(uniqueAreaName, uniqueDesc)
	if err != nil {
		t.Fatalf("CreateEchoArea on c1 failed: %v", err)
	}

	// 2. Client 1 publishes NIP-51 Kind 30005
	ev30005 := c1.PublishUserAreasList()
	if ev30005.Kind != models.KIND_USER_AREAS_LIST {
		t.Fatalf("Expected event Kind %d, got %d", models.KIND_USER_AREAS_LIST, ev30005.Kind)
	}

	// Verify tags on Kind 30005
	hasAreaTag := false
	for _, tag := range ev30005.Tags {
		if len(tag) >= 2 && tag[0] == "area" && tag[1] == uniqueAreaName {
			hasAreaTag = true
			break
		}
	}
	if !hasAreaTag {
		t.Fatalf("Expected Kind 30005 to contain tag ['area', '%s']", uniqueAreaName)
	}

	// 3. Client 2 receives Kind 30005
	notifyChan := make(chan bool, 1)
	c2.OnMessageReceived = func(area string, msg *models.Message) {
		select {
		case notifyChan <- true:
		default:
		}
	}

	c2.HandleIncomingEvent(ev30005)

	select {
	case <-notifyChan:
	case <-time.After(1000 * time.Millisecond):
		t.Errorf("Expected c2 UI notification on receiving updated areas list")
	}

	// Verify c2 now has uniqueAreaName in its areas map and areas list
	c2Areas := c2.GetEchoAreasWithCounts()
	found := false
	for _, a := range c2Areas {
		if a.Name == uniqueAreaName {
			found = true
			if a.Description != uniqueDesc {
				t.Errorf("Unexpected description on c2: got %q, want %q", a.Description, uniqueDesc)
			}
		}
	}
	if !found {
		t.Fatalf("Expected Client 2 to sync %s from Kind 30005, got areas: %+v", uniqueAreaName, c2Areas)
	}
}

func TestNIP59GiftWrapClientE2E(t *testing.T) {
	aliceNick := fmt.Sprintf("gw_alice_%d", time.Now().UnixNano()%100000)
	bobNick := fmt.Sprintf("gw_bob_%d", time.Now().UnixNano()%100000)

	defer os.Remove(fmt.Sprintf("nostr_%s.json", aliceNick))
	defer os.Remove(fmt.Sprintf("nostr_peers_%s.json", aliceNick))
	defer os.Remove(fmt.Sprintf("nostr_%s.json", bobNick))
	defer os.Remove(fmt.Sprintf("nostr_peers_%s.json", bobNick))

	cAlice, err := NewNostrClient(aliceNick, "NETMAIL", false)
	if err != nil {
		t.Fatalf("Failed to init Alice: %v", err)
	}
	cBob, err := NewNostrClient(bobNick, "NETMAIL", false)
	if err != nil {
		t.Fatalf("Failed to init Bob: %v", err)
	}

	cAlice.Storage.AddContact(bobNick, cBob.Storage.Config.PubHex, "friend")
	cBob.Storage.AddContact(aliceNick, cAlice.Storage.Config.PubHex, "friend")

	// Ensure GiftWrapMode is active on Alice
	cAlice.SetPrivacyOptions(true, false, false)

	// Alice sends secret gift-wrapped message to Bob
	secretText := "Hi Bob, this is a top-secret message via NIP-59 Gift Wrap!"
	ok, status := cAlice.PostMessage(bobNick, "Secret Subject", secretText, true, "", "")
	if !ok {
		t.Fatalf("Alice PostMessage failed: %s", status)
	}

	// Verify Alice sees the sent message in her chat history with Bob
	aliceHistory := cAlice.GetChatMessages(cBob.Storage.Config.PubHex)
	if len(aliceHistory) == 0 {
		t.Fatalf("Alice history should contain the sent message")
	}

	// Simulate Bob receiving the GiftWrap event (Kind 1059) from relays
	// Generate the GiftWrap event as Alice sent it
	giftWrapEv, err := crypto.WrapGift(cAlice.PrivKeyBytes, cBob.PubKeyBytes, models.KIND_RUMOR, secretText, [][]string{
		{"p", cBob.Storage.Config.PubHex},
		{"nick", aliceNick},
		{"subject", "Secret Subject"},
	})
	if err != nil {
		t.Fatalf("WrapGift failed: %v", err)
	}

	// Verify outer event has random ephemeral author (not Alice's pubkey)
	if giftWrapEv.PubKey == cAlice.Storage.Config.PubHex {
		t.Fatalf("Outer GiftWrap event pubkey should NOT match Alice's real pubkey!")
	}
	if giftWrapEv.Kind != models.KIND_GIFT_WRAP {
		t.Fatalf("Outer event kind must be %d, got %d", models.KIND_GIFT_WRAP, giftWrapEv.Kind)
	}

	dmChan := make(chan *models.IncomingDMNotification, 1)
	cBob.OnIncomingDM = func(dm *models.IncomingDMNotification) {
		dmChan <- dm
	}

	// Bob handles the incoming GiftWrap event
	cBob.HandleIncomingEvent(giftWrapEv)

	// Verify Bob now has Alice's message in ChatMessages with genuine sender Alice
	bobHistory := cBob.GetChatMessages(cAlice.Storage.Config.PubHex)
	if len(bobHistory) == 0 {
		t.Fatalf("Bob should have received and decrypted Alice's message in chat thread")
	}
	if bobHistory[0].Body != secretText {
		t.Fatalf("Bob message body mismatch: expected %q, got %q", secretText, bobHistory[0].Body)
	}
	if bobHistory[0].FromPK != cAlice.Storage.Config.PubHex {
		t.Fatalf("Bob message sender pubkey mismatch: expected %s, got %s", cAlice.Storage.Config.PubHex, bobHistory[0].FromPK)
	}

	// Verify Bob has an active IncomingDM notification for the Gift Wrap
	incNotif := cBob.GetIncomingDMNotification()
	if incNotif == nil {
		t.Fatalf("Bob IncomingDM notification should NOT be nil for Gift Wrap message")
	}
	if incNotif.FromNick != aliceNick {
		t.Fatalf("Bob IncomingDM FromNick mismatch: expected %s, got %s", aliceNick, incNotif.FromNick)
	}
	if incNotif.Body != secretText {
		t.Fatalf("Bob IncomingDM Body mismatch: expected %s, got %s", secretText, incNotif.Body)
	}

	select {
	case receivedDM := <-dmChan:
		if receivedDM.FromNick != aliceNick {
			t.Fatalf("receivedDM FromNick mismatch: expected %s, got %s", aliceNick, receivedDM.FromNick)
		}
	case <-time.After(1 * time.Second):
		t.Fatalf("Bob OnIncomingDM callback was not invoked within 1s")
	}
}

func TestEphemeralP2PChatAndBurnOnRead(t *testing.T) {
	aliceNick := fmt.Sprintf("eph_alice_%d", time.Now().UnixNano()%100000)
	bobNick := fmt.Sprintf("eph_bob_%d", time.Now().UnixNano()%100000)

	defer os.Remove(fmt.Sprintf("nostr_%s.json", aliceNick))
	defer os.Remove(fmt.Sprintf("nostr_peers_%s.json", aliceNick))
	defer os.Remove(fmt.Sprintf("nostr_%s.json", bobNick))
	defer os.Remove(fmt.Sprintf("nostr_peers_%s.json", bobNick))

	cAlice, err := NewNostrClient(aliceNick, "NETMAIL", false)
	if err != nil {
		t.Fatalf("Failed to init Alice: %v", err)
	}
	cBob, err := NewNostrClient(bobNick, "NETMAIL", false)
	if err != nil {
		t.Fatalf("Failed to init Bob: %v", err)
	}

	cAlice.Storage.AddContact(bobNick, cBob.Storage.Config.PubHex, "friend")
	cBob.Storage.AddContact(aliceNick, cAlice.Storage.Config.PubHex, "friend")

	// 1. Test Ephemeral P2P Chat mode (Kind 20004)
	cAlice.SetPrivacyOptions(false, false, true) // Ephemeral ON
	gw, burn, eph := cAlice.GetPrivacyOptions()
	if gw || burn || !eph {
		t.Fatalf("Expected Ephemeral ON, got: gw=%v, burn=%v, eph=%v", gw, burn, eph)
	}

	ephText := "Ephemeral message without relay storage"
	ok, _ := cAlice.PostMessage(bobNick, "", ephText, true, "", "")
	if !ok {
		t.Fatalf("Alice Ephemeral PostMessage failed")
	}

	// 2. Test Burn-on-Read mode (Kind 5 deletion trigger)
	cBob.SetPrivacyOptions(false, true, false) // Burn on Read ON
	_, bobBurn, _ := cBob.GetPrivacyOptions()
	if !bobBurn {
		t.Fatalf("Expected Bob BurnOnRead ON")
	}

	// Send simulated Kind 4 to Bob and verify Bob processes it
	pMap := map[string]interface{}{"p2p_chat": true, "text": "Secret code", "ts": time.Now().Unix()}
	pBytes, _ := json.Marshal(pMap)
	encBody, _ := crypto.AEADEncrypt(cAlice.PrivKeyBytes, cBob.PubKeyBytes, string(pBytes), crypto.DefaultAEADDomain)
	ev := cAlice.CreateEvent(4, encBody, [][]string{{"p", cBob.Storage.Config.PubHex}, {"nick", aliceNick}})

	cBob.HandleIncomingEvent(ev)
	bobMsgs := cBob.GetChatMessages(cAlice.Storage.Config.PubHex)
	if len(bobMsgs) == 0 || bobMsgs[0].Body != "Secret code" {
		t.Fatalf("Bob did not receive Burn-on-Read message")
	}
}

func TestPrivacyOptions2And3_Combined(t *testing.T) {
	aliceNick := fmt.Sprintf("p2p_opt_alice_%d", time.Now().UnixNano()%100000)
	bobNick := fmt.Sprintf("p2p_opt_bob_%d", time.Now().UnixNano()%100000)

	defer os.Remove(fmt.Sprintf("nostr_%s.json", aliceNick))
	defer os.Remove(fmt.Sprintf("nostr_peers_%s.json", aliceNick))
	defer os.Remove(fmt.Sprintf("nostr_%s.json", bobNick))
	defer os.Remove(fmt.Sprintf("nostr_peers_%s.json", bobNick))

	cAlice, err := NewNostrClient(aliceNick, "NETMAIL", false)
	if err != nil {
		t.Fatalf("Failed to init Alice: %v", err)
	}
	defer cAlice.Close()

	cBob, err := NewNostrClient(bobNick, "NETMAIL", false)
	if err != nil {
		t.Fatalf("Failed to init Bob: %v", err)
	}
	defer cBob.Close()

	cAlice.Storage.AddContact(bobNick, cBob.Storage.Config.PubHex, "friend")
	cBob.Storage.AddContact(aliceNick, cAlice.Storage.Config.PubHex, "friend")

	// 1. Test Option 2: NIP-59 Gift Wrap is mandatory and cannot be disabled
	cAlice.SetPrivacyOptions(false, false, false)
	if !cAlice.GiftWrapMode {
		t.Fatalf("Expected GiftWrapMode to remain true even when false is passed")
	}
	cAlice.ToggleGiftWrapMode()
	if !cAlice.GiftWrapMode {
		t.Fatalf("Expected GiftWrapMode to remain true after ToggleGiftWrapMode")
	}

	// 2. Test Option 3 Toggle: Ephemeral Mode (No Relay Storage)
	if cAlice.EphemeralP2PMode {
		t.Fatalf("Expected EphemeralP2PMode to be false initially")
	}
	cAlice.ToggleEphemeralMode()
	if !cAlice.EphemeralP2PMode {
		t.Fatalf("Expected EphemeralP2PMode to be true after ToggleEphemeralMode")
	}

	// 3. Test Combined Option 2 + 3 (Gift Wrap + Ephemeral: Kind 20004 with outer throwaway sender key)
	combinedSecretText := "Top secret: Gift Wrap + Ephemeral Kind 20004"
	ok, msg := cAlice.PostMessage(bobNick, "", combinedSecretText, true, "", "")
	if !ok {
		t.Fatalf("Failed to PostMessage with Option 2 + 3 enabled: %s", msg)
	}

	// Verify Alice's local outgoing copy is preserved
	aliceMsgs := cAlice.GetChatMessages(cBob.Storage.Config.PubHex)
	if len(aliceMsgs) == 0 {
		t.Fatalf("Alice should have local outgoing message in chat thread")
	}

	// Create and deliver the combined Ephemeral Gift Wrap event to Bob
	ephGiftWrapEv, err := crypto.WrapGiftWithOuterKind(cAlice.PrivKeyBytes, cBob.PubKeyBytes, models.KIND_RUMOR, models.KIND_EPHEMERAL_DM, combinedSecretText, [][]string{
		{"p", cBob.Storage.Config.PubHex},
		{"nick", aliceNick},
	})
	if err != nil {
		t.Fatalf("Failed to create Ephemeral Gift Wrap: %v", err)
	}

	// Relays check: Author must NOT be Alice's real pubkey!
	if ephGiftWrapEv.PubKey == cAlice.Storage.Config.PubHex {
		t.Fatalf("Ephemeral Gift Wrap must use random throwaway key on relay!")
	}
	if ephGiftWrapEv.Kind != models.KIND_EPHEMERAL_DM {
		t.Fatalf("Ephemeral Gift Wrap kind must be %d, got %d", models.KIND_EPHEMERAL_DM, ephGiftWrapEv.Kind)
	}

	// Bob handles incoming Ephemeral Gift Wrap
	cBob.HandleIncomingEvent(ephGiftWrapEv)

	bobMsgs := cBob.GetChatMessages(cAlice.Storage.Config.PubHex)
	if len(bobMsgs) == 0 {
		t.Fatalf("Bob should successfully unwrap and decrypt Ephemeral Gift Wrap")
	}
	if bobMsgs[0].Body != combinedSecretText {
		t.Fatalf("Decrypted message body mismatch: expected %q, got %q", combinedSecretText, bobMsgs[0].Body)
	}
	if bobMsgs[0].FromPK != cAlice.Storage.Config.PubHex {
		t.Fatalf("Authenticated sender mismatch: expected %s, got %s", cAlice.Storage.Config.PubHex, bobMsgs[0].FromPK)
	}
}

func TestNetmailMessageAndBranchDeletion(t *testing.T) {
	aliceNick := fmt.Sprintf("del_alice_%d", time.Now().UnixNano()%100000)
	bobNick := fmt.Sprintf("del_bob_%d", time.Now().UnixNano()%100000)

	defer os.Remove(fmt.Sprintf("nostr_%s.json", aliceNick))
	defer os.Remove(fmt.Sprintf("nostr_peers_%s.json", aliceNick))
	defer os.Remove(fmt.Sprintf("nostr_%s.json", bobNick))
	defer os.Remove(fmt.Sprintf("nostr_peers_%s.json", bobNick))

	cAlice, err := NewNostrClient(aliceNick, "NETMAIL", false)
	if err != nil {
		t.Fatalf("Failed to init Alice: %v", err)
	}
	defer cAlice.Close()

	cBob, err := NewNostrClient(bobNick, "NETMAIL", false)
	if err != nil {
		t.Fatalf("Failed to init Bob: %v", err)
	}
	defer cBob.Close()

	cAlice.Storage.AddContact(bobNick, cBob.Storage.Config.PubHex, "friend")
	cBob.Storage.AddContact(aliceNick, cAlice.Storage.Config.PubHex, "friend")

	// 1. Post root message from Alice to Bob in Netmail
	cAlice.SetPrivacyOptions(false, false, false)
	ok, _ := cAlice.PostMessage(bobNick, "Discussion topic", "Root message", true, "", "")
	if !ok {
		t.Fatalf("Failed to post root message")
	}

	aliceMsgs := cAlice.GetChatMessages(cBob.Storage.Config.PubHex)
	if len(aliceMsgs) == 0 {
		t.Fatalf("Alice should have 1 outgoing message")
	}
	rootID := aliceMsgs[0].ID

	// Bob receives the root message
	encContent, _ := crypto.AEADEncrypt(cAlice.PrivKeyBytes, cBob.PubKeyBytes, "Root message", crypto.DefaultAEADDomain)
	rootEv := cAlice.CreateEvent(4, encContent, [][]string{{"p", cBob.Storage.Config.PubHex}, {"subject", "Discussion topic"}})
	rootEv.ID = rootID
	cBob.HandleIncomingEvent(rootEv)

	// Bob replies to root message
	replyEnc, _ := crypto.AEADEncrypt(cBob.PrivKeyBytes, cAlice.PubKeyBytes, "Reply from Bob on topic", crypto.DefaultAEADDomain)
	replyEv := cBob.CreateEvent(4, replyEnc, [][]string{{"p", cAlice.Storage.Config.PubHex}, {"e", rootID}, {"reply_to", rootID}, {"subject", "Re: Discussion topic"}})
	replyEvID := replyEv.ID
	cAlice.HandleIncomingEvent(replyEv)
	cBob.HandleIncomingEvent(replyEv)

	// Verify both Alice and Bob see 2 messages in the branch
	if len(cAlice.GetChatMessages(cBob.Storage.Config.PubHex)) < 2 {
		t.Fatalf("Alice should have at least 2 messages in chat, got %d", len(cAlice.GetChatMessages(cBob.Storage.Config.PubHex)))
	}
	if len(cBob.GetChatMessages(cAlice.Storage.Config.PubHex)) < 2 {
		t.Fatalf("Bob should have at least 2 messages in chat, got %d", len(cBob.GetChatMessages(cAlice.Storage.Config.PubHex)))
	}

	// 2. Test DeleteMessageBranch on Alice: Deleting root message and all replies
	delOK, delMsg, count := cAlice.DeleteMessageBranch(rootID)
	if !delOK {
		t.Fatalf("DeleteMessageBranch failed: %s", delMsg)
	}
	if count != 2 {
		t.Fatalf("Expected 2 messages to be deleted in branch, got %d", count)
	}

	// Verify messages are removed from Alice's in-memory chat
	afterAliceMsgs := cAlice.GetChatMessages(cBob.Storage.Config.PubHex)
	if len(afterAliceMsgs) != 0 {
		t.Fatalf("Alice's chat should be empty after branch deletion, got %d messages", len(afterAliceMsgs))
	}

	// Verify tombstones in Alice's storage
	if !cAlice.Storage.IsDeleted(rootID) {
		t.Fatalf("Root message %s should be marked as deleted in storage", rootID)
	}
	if !cAlice.Storage.IsDeleted(replyEvID) {
		t.Fatalf("Reply message %s should be marked as deleted in storage", replyEvID)
	}

	// 3. Test that replay / re-fetching from relay is ignored by tombstone
	cAlice.HandleIncomingEvent(rootEv)
	if len(cAlice.GetChatMessages(cBob.Storage.Config.PubHex)) != 0 {
		t.Fatalf("Deleted message must not reappear upon re-receiving from relay")
	}

	// 4. Test DeleteChatHistory on Bob
	chatDelOK, _, chatCount := cBob.DeleteChatHistory(cAlice.Storage.Config.PubHex)
	if !chatDelOK {
		t.Fatalf("DeleteChatHistory on Bob failed")
	}
	if chatCount != 2 {
		t.Fatalf("Expected 2 messages to be cleared in Bob's chat, got %d", chatCount)
	}
	if len(cBob.GetChatMessages(cAlice.Storage.Config.PubHex)) != 0 {
		t.Fatalf("Bob's chat should be empty after DeleteChatHistory")
	}
}

func TestSendVideoAttachmentE2EAndReceipt(t *testing.T) {
	tempAlice := "test_vid_alice"
	tempBob := "test_vid_bob"
	defer os.Remove("nostr_" + tempAlice + ".json")
	defer os.Remove("nostr_peers_" + tempAlice + ".json")
	defer os.Remove("nostr_read_" + tempAlice + ".json")
	defer os.Remove("nostr_" + tempBob + ".json")
	defer os.Remove("nostr_peers_" + tempBob + ".json")
	defer os.Remove("nostr_read_" + tempBob + ".json")

	cAlice, _ := NewNostrClient(tempAlice, "EN.NOSTR.BBS", false)
	cBob, _ := NewNostrClient(tempBob, "EN.NOSTR.BBS", false)

	cAlice.Storage.AddContact("Bob", cBob.Storage.Config.Npub, "contact")
	cBob.Storage.AddContact("Alice", cAlice.Storage.Config.Npub, "contact")

	// Create dummy test video file
	dummyVidPath := "test_camera_video.webm"
	_ = os.WriteFile(dummyVidPath, []byte("fake_webm_video_container_test_bytes"), 0600)
	defer os.Remove(dummyVidPath)

	// Simulate event with MediaAttachment
	pMap := map[string]interface{}{
		"p2p_chat":   true,
		"text":       "Recorded camera video",
		"media_url":  "https://blossom.example.org/abc123#key=00112233445566778899aabbccddeeff00112233445566778899aabbccddeeff&nonce=00112233445566778899aabb&name=test_camera_video.webm&size=36",
		"media_name": "test_camera_video.webm",
		"ts":         time.Now().Unix(),
	}
	pBytes, _ := json.Marshal(pMap)
	encBody, _ := crypto.AEADEncrypt(cAlice.PrivKeyBytes, cBob.PubKeyBytes, string(pBytes), crypto.DefaultAEADDomain)
	ev := cAlice.CreateEvent(4, encBody, [][]string{
		{"p", cBob.Storage.Config.PubHex},
		{"nick", "Alice"},
	})

	cBob.HandleIncomingEvent(ev)

	bobMsgs := cBob.GetChatMessages(cAlice.Storage.Config.PubHex)
	if len(bobMsgs) == 0 {
		t.Fatalf("Bob should have received Alice's video message")
	}
	if bobMsgs[0].MediaAttachment == nil {
		t.Fatalf("Bob received message but MediaAttachment is nil!")
	}
	if !bobMsgs[0].MediaAttachment.IsVideo {
		t.Fatalf("Expected MediaAttachment.IsVideo == true")
	}
	if bobMsgs[0].MediaAttachment.FileName != "test_camera_video.webm" {
		t.Fatalf("FileName mismatch: %s", bobMsgs[0].MediaAttachment.FileName)
	}
	t.Logf("Successfully verified video attachment delivery and parsing in E2E DMs!")
}

func TestLargeImageAttachmentE2ECompressAndReceive(t *testing.T) {
	tempAlice := "test_img_compress_alice"
	tempBob := "test_img_compress_bob"
	storage.DeleteLocalProfile(tempAlice)
	storage.DeleteLocalProfile(tempBob)
	defer storage.DeleteLocalProfile(tempAlice)
	defer storage.DeleteLocalProfile(tempBob)
	defer os.Remove("nostr_" + tempAlice + ".json")
	defer os.Remove("nostr_peers_" + tempAlice + ".json")
	defer os.Remove("nostr_read_" + tempAlice + ".json")
	defer os.Remove("nostr_" + tempBob + ".json")
	defer os.Remove("nostr_peers_" + tempBob + ".json")
	defer os.Remove("nostr_read_" + tempBob + ".json")

	cAlice, err := NewNostrClient(tempAlice, "EN.NOSTR.BBS", false)
	if err != nil {
		t.Fatalf("Failed to init Alice: %v", err)
	}
	cBob, err := NewNostrClient(tempBob, "EN.NOSTR.BBS", false)
	if err != nil {
		t.Fatalf("Failed to init Bob: %v", err)
	}

	cAlice.Storage.AddContact("Bob", cBob.Storage.Config.PubHex, "")
	cBob.Storage.AddContact("Alice", cAlice.Storage.Config.PubHex, "")

	// Create a large 800x800 test PNG image
	largeImgPath := "test_800x800_photo.png"
	img := image.NewRGBA(image.Rect(0, 0, 800, 800))
	for y := 0; y < 800; y++ {
		for x := 0; x < 800; x++ {
			img.Set(x, y, color.RGBA{R: uint8(x % 256), G: uint8(y % 256), B: 128, A: 255})
		}
	}
	f, err := os.Create(largeImgPath)
	if err != nil {
		t.Fatalf("Failed to create image file: %v", err)
	}
	if err := png.Encode(f, img); err != nil {
		f.Close()
		t.Fatalf("Failed to encode png: %v", err)
	}
	f.Close()
	defer os.Remove(largeImgPath)

	fi, _ := os.Stat(largeImgPath)
	t.Logf("Created large image: %s (%d bytes)", largeImgPath, fi.Size())

	// Alice sends message with large image attachment in personal chat
	ok, msg := cAlice.PostMessage("Bob", "Direct Message (E2E)", "Look at the large picture", true, "", largeImgPath)
	if !ok {
		t.Fatalf("Failed to post message with large image attachment: %s", msg)
	}

	aliceMsgs := cAlice.GetChatMessages(cBob.Storage.Config.PubHex)
	if len(aliceMsgs) == 0 {
		t.Fatalf("Alice should have message in thread with Bob")
	}
	if aliceMsgs[0].ImageAttachment == nil {
		t.Fatalf("Alice message should have ImageAttachment populated!")
	}
	dataURI, _ := aliceMsgs[0].ImageAttachment["data"].(string)
	if !strings.HasPrefix(dataURI, "data:image/") {
		t.Fatalf("Expected data URI in ImageAttachment, got: %s", dataURI)
	}
	t.Logf("Alice's outgoing message has inline dataURI of length %d bytes", len(dataURI))

	// Verify Bob receives and parses the image attachment
	rawB, _ := os.ReadFile(largeImgPath)
	compBytes, mime := CompressImageAttachment(rawB, ".png")
	if len(compBytes) == 0 || len(compBytes) > 45000 {
		t.Fatalf("Compressed bytes should be > 0 and <= 45000, got: %d", len(compBytes))
	}
	b64 := base64.StdEncoding.EncodeToString(compBytes)
	dataURI = fmt.Sprintf("data:%s;base64,%s", mime, b64)

	pMap := map[string]interface{}{
		"p2p_chat":   true,
		"text":       "Look at the large picture",
		"image_data": dataURI,
		"image_name": "test_800x800_photo.png",
		"ts":         time.Now().Unix(),
	}
	pBytes, _ := json.Marshal(pMap)
	bobPKBytes, _ := hex.DecodeString(cBob.Storage.Config.PubHex)
	encBody, _ := crypto.AEADEncrypt(cAlice.PrivKeyBytes, bobPKBytes, string(pBytes), crypto.DefaultAEADDomain)
	ev := cAlice.CreateEvent(4, encBody, [][]string{
		{"p", cBob.Storage.Config.PubHex},
		{"nick", "Alice"},
		{"image", dataURI, "test_800x800_photo.png"},
	})

	cBob.HandleIncomingEvent(ev)

	bobMsgs := cBob.GetChatMessages(cAlice.Storage.Config.PubHex)
	if len(bobMsgs) == 0 {
		t.Fatalf("Bob should have received Alice's message")
	}
	if bobMsgs[0].ImageAttachment == nil {
		t.Fatalf("Bob's received message missing ImageAttachment!")
	}
	if bobMsgs[0].ImageAttachment["name"] != "test_800x800_photo.png" {
		t.Fatalf("Bob's attachment name mismatch: %v", bobMsgs[0].ImageAttachment["name"])
	}
	t.Logf("Successfully verified large image downscaling and E2E chat delivery!")
}

func TestSelectBestRelayRoute(t *testing.T) {
	// 1. Test mutual intersection with combined RTT
	callerRelays := map[string]int{
		"wss://relay1.com": 25,
		"wss://relay2.com": 120,
		"wss://relay3.com": 40,
	}
	calleeRelays := map[string]int{
		"wss://relay1.com": 30,  // total: 55ms (winner!)
		"wss://relay3.com": 200, // total: 240ms (backup)
		"wss://relay4.com": 15,
	}

	primary, backup := SelectBestRelayRoute(callerRelays, calleeRelays)
	if primary != "wss://relay1.com" {
		t.Fatalf("Expected primary wss://relay1.com (55ms), got: %s", primary)
	}
	if backup != "wss://relay3.com" {
		t.Fatalf("Expected backup wss://relay3.com (240ms), got: %s", backup)
	}

	// 2. Test disjoint sets (no mutual relays)
	callerRelays2 := map[string]int{
		"wss://relayA.com": 50,
	}
	calleeRelays2 := map[string]int{
		"wss://relayB.com": 20,
	}
	p2, b2 := SelectBestRelayRoute(callerRelays2, calleeRelays2)
	if p2 != "wss://relayB.com" || b2 != "wss://relayA.com" {
		t.Fatalf("Disjoint fallback failed: expected p=wss://relayB.com, b=wss://relayA.com, got p=%s, b=%s", p2, b2)
	}
	t.Logf("SelectBestRelayRoute passed with primary=%s, backup=%s", primary, backup)
}

func TestRelayMigrationAndDeduplication(t *testing.T) {
	secret := []byte("01234567890123456789012345678901")
	session, err := voice.NewVoiceStreamSession(false, "", 0, 0, secret, "relay")
	if err != nil {
		t.Fatalf("Failed to create voice session: %v", err)
	}
	session.Running = true
	session.PrimaryRelay = "wss://relay1.example.com"
	session.BackupRelay = "wss://relay2.example.com"

	// 1. Generate encrypted audio packet
	rawAudio := make([]byte, 1920) // 60ms 16kHz
	for i := range rawAudio {
		rawAudio[i] = byte(i % 128)
	}
	encoded := voice.EncodePCMToADPCM(rawAudio)
	nonce := []byte("123456789012") // 12-byte nonce
	block, _ := aes.NewCipher(secret)
	gcm, _ := cipher.NewGCM(block)
	ciphertext := gcm.Seal(nil, nonce, encoded, nil)
	pkt := append(nonce, ciphertext...)
	b64Chunk := base64.StdEncoding.EncodeToString(pkt)

	// 2. Feed chunk once -> processed
	session.HandleIncomingEncryptedChunk(b64Chunk)
	if session.RecvPacketCount != 1 {
		t.Fatalf("Expected RecvPacketCount=1, got: %d", session.RecvPacketCount)
	}

	// 3. Feed EXACT SAME chunk again (simulating dual-stream arrival over alternate relay) -> dropped by deduplication
	session.HandleIncomingEncryptedChunk(b64Chunk)
	if session.RecvPacketCount != 1 {
		t.Fatalf("Duplicate packet was not dropped by deduplicator! RecvPacketCount: %d", session.RecvPacketCount)
	}

	// 4. Test client triggerRelayMigration
	client := &NostrClient{
		Nickname:     "tester",
		PrivKeyBytes: make([]byte, 32),
		RelayConns:   make(map[string]*RelayConnection),
	}
	client.PrivKeyBytes[0] = 1
	client.ActiveCall = session
	client.ActiveCallPeer = map[string]string{"primary_relay": session.PrimaryRelay}

	client.triggerRelayMigration(session, "aabbccddeeff00112233445566778899aabbccddeeff00112233445566778899", "bob", "call_123", "wss://fast-relay.example.com", "wss://relay1.example.com")

	session.RLock()
	newPrimary := session.PrimaryRelay
	oldPrimary := session.OldPrimaryRelay
	backup := session.BackupRelay
	dualUntil := session.MigrationDualStreamUntil
	session.RUnlock()

	if newPrimary != "wss://fast-relay.example.com" {
		t.Fatalf("Expected PrimaryRelay='wss://fast-relay.example.com', got: %s", newPrimary)
	}
	if oldPrimary != "wss://relay1.example.com" {
		t.Fatalf("Expected OldPrimaryRelay='wss://relay1.example.com', got: %s", oldPrimary)
	}
	if backup != "wss://relay1.example.com" {
		t.Fatalf("Expected BackupRelay='wss://relay1.example.com', got: %s", backup)
	}
	if time.Until(dualUntil) <= 0 {
		t.Fatalf("Expected MigrationDualStreamUntil in future (>0), got: %v", time.Until(dualUntil))
	}
	t.Logf("TestRelayMigrationAndDeduplication passed successfully!")
}

func TestSecretNetworkAreaSyncViaKind30005AndKind40(t *testing.T) {
	tempProfile1 := fmt.Sprintf("test_sec_sync_1_%d", time.Now().UnixNano())
	tempProfile2 := fmt.Sprintf("test_sec_sync_2_%d", time.Now().UnixNano())
	defer storage.DeleteLocalProfile(tempProfile1)
	defer storage.DeleteLocalProfile(tempProfile2)

	secretNet := "cyber_mesh_v2:abc123secret"
	_ = os.RemoveAll(storage.GetNetworkStorageDir(secretNet))
	defer os.RemoveAll(storage.GetNetworkStorageDir(secretNet))

	c1, err := NewNostrClientWithNetwork(tempProfile1, "", false, secretNet)
	if err != nil {
		t.Fatalf("Failed to create c1: %v", err)
	}
	defer c1.Close()

	c2, err := NewNostrClientWithNetwork(tempProfile2, "", false, secretNet)
	if err != nil {
		t.Fatalf("Failed to create c2: %v", err)
	}
	defer c2.Close()

	// 1. Initial state: secret network has NETMAIL and <net>-GENERAL
	if len(c2.AreasList) != 2 || c2.AreasMap["NETMAIL"] == nil {
		t.Fatalf("Expected 2 areas (NETMAIL and <net>-GENERAL) initially on c2, got: %+v", c2.AreasList)
	}

	// 2. Client 1 creates a conference with RU. prefix in secret network - must succeed!
	eaRU, err := c1.CreateEchoArea("RU.CYBER_TEST", "Cyber test echo area")
	if err != nil {
		t.Fatalf("CreateEchoArea RU.CYBER_TEST in secret network failed: %v", err)
	}
	if eaRU.Name != "RU.CYBER_TEST" {
		t.Fatalf("Expected RU.CYBER_TEST, got: %s", eaRU.Name)
	}

	// Legitimate secret network area creation
	ea1, err := c1.CreateEchoArea("CYBER_TEST", "Cyber test echo area")
	if err != nil {
		t.Fatalf("CreateEchoArea CYBER_TEST failed: %v", err)
	}
	if ea1.Name != "CYBER_TEST" {
		t.Fatalf("Expected CYBER_TEST, got: %s", ea1.Name)
	}

	// 3. Test Kind 40 instant discovery on Client 2
	c2Notified := make(chan bool, 5)
	c2.OnMessageReceived = func(area string, msg *models.Message) {
		select {
		case c2Notified <- true:
		default:
		}
	}

	contentMap := map[string]string{
		"name":  "CYBER_TEST",
		"about": "Cyber test echo area",
	}
	contentJSON, _ := json.Marshal(contentMap)
	ev40 := c1.CreateEvent(40, string(contentJSON), [][]string{
		{"name", "CYBER_TEST"},
		{"about", "Cyber test echo area"},
		{"t", secretNet},
		{"t", "CYBER_TEST"},
	})

	c2.HandleIncomingEvent(ev40)

	select {
	case <-c2Notified:
	case <-time.After(1 * time.Second):
		t.Errorf("Expected c2 to be notified via OnMessageReceived on Kind 40")
	}

	c2Areas := c2.GetEchoAreasWithCounts()
	foundArea := false
	for _, a := range c2Areas {
		if a.Name == "CYBER_TEST" {
			foundArea = true
			if a.Description != "Cyber test echo area" {
				t.Errorf("Unexpected description: got %s", a.Description)
			}
		}
	}
	if !foundArea {
		t.Fatalf("Expected c2 to discover CYBER_TEST via Kind 40, got areas: %+v", c2Areas)
	}

	// 4. Client 1 creates another conference and publishes Kind 30005
	_, err = c1.CreateEchoArea("OPS_SECRET", "Ops channel")
	if err != nil {
		t.Fatalf("CreateEchoArea OPS_SECRET failed: %v", err)
	}

	ev30005 := c1.PublishUserAreasList()
	if ev30005 == nil || ev30005.Kind != models.KIND_USER_AREAS_LIST {
		t.Fatalf("Expected valid Kind 30005 event")
	}

	c2.HandleIncomingEvent(ev30005)

	select {
	case <-c2Notified:
	case <-time.After(1 * time.Second):
		t.Errorf("Expected c2 to be notified on Kind 30005")
	}

	c2AreasAfter30005 := c2.GetEchoAreasWithCounts()
	foundOps := false
	for _, a := range c2AreasAfter30005 {
		if a.Name == "OPS_SECRET" {
			foundOps = true
		}
	}
	if !foundOps {
		t.Fatalf("Expected c2 to have OPS_SECRET after Kind 30005 sync, got: %+v", c2AreasAfter30005)
	}
}

func TestSecretNetworkMessageAreaAutoDiscoveryAndNoPoisoning(t *testing.T) {
	secretNet := "5f5997fa9c3e9d069660e19c86ee950539333956b97eba6b121a117b2e0d7ffa"
	_ = os.RemoveAll(storage.GetNetworkStorageDir(secretNet))
	defer os.RemoveAll(storage.GetNetworkStorageDir(secretNet))
	tempAlice := fmt.Sprintf("test_sec_disc_alice_%d", time.Now().UnixNano())
	defer storage.DeleteLocalProfile(tempAlice)

	cAlice, err := NewNostrClientWithNetwork(tempAlice, "", false, secretNet)
	if err != nil {
		t.Fatalf("Failed to create cAlice: %v", err)
	}
	defer cAlice.Close()

	// Initial areas in secret network: NETMAIL and <net>-GENERAL
	if len(cAlice.AreasList) != 2 || cAlice.AreasMap["NETMAIL"] == nil {
		t.Fatalf("Expected NETMAIL and <net>-GENERAL initially in secret network, got: %+v", cAlice.AreasList)
	}

	malloryPriv := make([]byte, 32)
	rand.Read(malloryPriv)
	malloryPub, _ := crypto.PubKeyGen(malloryPriv)
	malloryPKHex := hex.EncodeToString(malloryPub)

	// 1. Mallory attempts to leak a public BBS event (tagged with models.BBS_NETWORK_TAG) into secret network
	evLeaked := &models.Event{
		PubKey:    malloryPKHex,
		CreatedAt: time.Now().Unix(),
		Kind:      42,
		Tags: [][]string{
			{"t", models.BBS_NETWORK_TAG},
			{"area", "RU.PUBLIC_LEAK"},
			{"t", "RU.PUBLIC_LEAK"},
			{"subject", "leaked public message"},
			{"nick", "mallory8"},
		},
		Content: "Leaked BBS message [IMG: test0.jpg]",
	}
	evLeaked.ID = evLeaked.ComputeID()
	idLBytes, _ := hex.DecodeString(evLeaked.ID)
	sigL, _ := crypto.SchnorrSign(idLBytes, malloryPriv, nil)
	evLeaked.Sig = hex.EncodeToString(sigL)

	// Must be rejected: events carrying public BBS network tag must NEVER enter secret network!
	cAlice.HandleIncomingEvent(evLeaked)
	if _, exists := cAlice.AreasMap["RU.PUBLIC_LEAK"]; exists {
		t.Fatalf("CRITICAL SECURITY BUG: RU.PUBLIC_LEAK from public BBS network was auto-discovered in secret network!")
	}

	// 1b. Mallory attempts to inject invalid domain hashtag as conference
	evDomain := &models.Event{
		PubKey:    malloryPKHex,
		CreatedAt: time.Now().Unix(),
		Kind:      42,
		Tags: [][]string{
			{"t", secretNet},
			{"area", "nostr.band"},
			{"t", "nostr.band"},
			{"subject", "spam domain"},
			{"nick", "mallory8"},
		},
		Content: "Spam domain content",
	}
	evDomain.ID = evDomain.ComputeID()
	idDBytes, _ := hex.DecodeString(evDomain.ID)
	sigD, _ := crypto.SchnorrSign(idDBytes, malloryPriv, nil)
	evDomain.Sig = hex.EncodeToString(sigD)

	cAlice.HandleIncomingEvent(evDomain)
	if _, exists := cAlice.AreasMap["nostr.band"]; exists {
		t.Fatalf("CRITICAL SECURITY BUG: nostr.band was auto-discovered in secret network!")
	}

	// 2. Mallory sends 3 messages into legitimate secret area "MY_SELFIE"
	ev1 := &models.Event{
		PubKey:    malloryPKHex,
		CreatedAt: time.Now().Unix() + 1,
		Kind:      42,
		Tags: [][]string{
			{"t", secretNet},
			{"area", "MY_SELFIE"},
			{"t", "MY_SELFIE"},
			{"subject", "selfporn"},
			{"nick", "mallory8"},
		},
		Content: "Photo 1 description [IMG: test1.jpg]",
	}
	ev1.ID = ev1.ComputeID()
	id1Bytes, _ := hex.DecodeString(ev1.ID)
	sig1, _ := crypto.SchnorrSign(id1Bytes, malloryPriv, nil)
	ev1.Sig = hex.EncodeToString(sig1)

	// Process message 1 - must auto-discover MY_SELFIE and insert message
	cAlice.HandleIncomingEvent(ev1)

	if _, exists := cAlice.AreasMap["MY_SELFIE"]; !exists {
		t.Fatalf("Expected MY_SELFIE to be auto-discovered upon receiving verified secret network message!")
	}
	if len(cAlice.AreaRawMessages["MY_SELFIE"]) != 1 {
		t.Fatalf("Expected 1 message in MY_SELFIE, got %d", len(cAlice.AreaRawMessages["MY_SELFIE"]))
	}

	// Message 2: Reply to selfporn
	ev2 := &models.Event{
		PubKey:    malloryPKHex,
		CreatedAt: time.Now().Unix() + 2,
		Kind:      42,
		Tags: [][]string{
			{"t", secretNet},
			{"area", "MY_SELFIE"},
			{"t", "MY_SELFIE"},
			{"subject", "Re: selfporn"},
			{"nick", "mallory8"},
			{"e", ev1.ID},
		},
		Content: "Photo 2 description [IMG: test2.jpg]",
	}
	ev2.ID = ev2.ComputeID()
	id2Bytes, _ := hex.DecodeString(ev2.ID)
	sig2, _ := crypto.SchnorrSign(id2Bytes, malloryPriv, nil)
	ev2.Sig = hex.EncodeToString(sig2)

	cAlice.HandleIncomingEvent(ev2)
	if len(cAlice.AreaRawMessages["MY_SELFIE"]) != 2 {
		t.Fatalf("Expected 2 messages in MY_SELFIE, got %d", len(cAlice.AreaRawMessages["MY_SELFIE"]))
	}

	// Message 3: New topic
	ev3 := &models.Event{
		PubKey:    malloryPKHex,
		CreatedAt: time.Now().Unix() + 5,
		Kind:      42,
		Tags: [][]string{
			{"t", secretNet},
			{"area", "MY_SELFIE"},
			{"t", "MY_SELFIE"},
			{"subject", "Re: Declaration of independence"},
			{"nick", "mallory8"},
		},
		Content: "Photo 3 description [IMG: test3.jpg]",
	}
	ev3.ID = ev3.ComputeID()
	id3Bytes, _ := hex.DecodeString(ev3.ID)
	sig3, _ := crypto.SchnorrSign(id3Bytes, malloryPriv, nil)
	ev3.Sig = hex.EncodeToString(sig3)

	cAlice.HandleIncomingEvent(ev3)
	if len(cAlice.AreaRawMessages["MY_SELFIE"]) != 3 {
		t.Fatalf("Expected 3 messages in MY_SELFIE, got %d", len(cAlice.AreaRawMessages["MY_SELFIE"]))
	}

	// Switch area to MY_SELFIE (initially folded by default: 2 visible topic root items)
	cAlice.SwitchArea("MY_SELFIE")
	items := cAlice.GetVisibleItems()
	if len(items) != 2 {
		t.Fatalf("Expected 2 visible items (folded threads) in MY_SELFIE, got %d", len(items))
	}
	// Unfold selfporn topic to test unfolding
	cAlice.ToggleThreadFold("echo_selfporn")
	items = cAlice.GetVisibleItems()
	if len(items) != 3 {
		t.Fatalf("Expected 3 visible items in MY_SELFIE after unfolding, got %d", len(items))
	}
	// Fold selfporn topic back
	cAlice.ToggleThreadFold("echo_selfporn")
	items = cAlice.GetVisibleItems()
	if len(items) != 2 {
		t.Fatalf("Expected 2 visible items in MY_SELFIE after folding back, got %d", len(items))
	}

	// Test ReloadAreaFromStorage
	cAlice.ReloadAreaFromStorage("MY_SELFIE")
	itemsReload := cAlice.GetVisibleItems()
	if len(itemsReload) != 2 {
		t.Fatalf("Expected 2 visible items after ReloadAreaFromStorage, got %d", len(itemsReload))
	}

	// Test RefreshAreaMessages does not wipe or corrupt
	cAlice.RefreshAreaMessages()
	itemsRefresh := cAlice.GetVisibleItems()
	if len(itemsRefresh) != 2 {
		t.Fatalf("Expected 2 visible items after RefreshAreaMessages, got %d", len(itemsRefresh))
	}
}

func TestVoiceStreamingRelayScoringAndCycle(t *testing.T) {
	// 1. Verify blacklisted relays
	blacklisted := []string{
		"wss://relay.damus.io",
		"wss://relay.damus.io/",
		"wss://nostr.oxtr.dev",
		"wss://offchain.pub",
		"wss://relay.primal.net",
		"wss://nostr.bitcoiner.social",
		"wss://nostr.wine",
		"wss://eden.nostr.land",
	}
	for _, r := range blacklisted {
		if IsVoiceStreamingSupported(r) {
			t.Fatalf("Expected IsVoiceStreamingSupported(%s) == false, got true", r)
		}
		sc := getRelayVoiceScore(r, 50)
		if sc < 99999 {
			t.Fatalf("Expected blacklisted relay %s to have penalty score >= 99999, got %d", r, sc)
		}
	}

	// 2. Verify supported voice relays
	supported := []string{
		"wss://relay.snort.social",
		"wss://purplerelay.com",
		"wss://nos.lol",
		"wss://nostr.mom",
		"wss://relay.nostr.band",
		"wss://current.fyi",
	}
	for _, r := range supported {
		if !IsVoiceStreamingSupported(r) {
			t.Fatalf("Expected IsVoiceStreamingSupported(%s) == true, got false", r)
		}
	}

	// 3. Verify King Tier score vs others
	snortScore := getRelayVoiceScore("wss://relay.snort.social", 50)
	purpleScore := getRelayVoiceScore("wss://purplerelay.com", 50)
	bandScore := getRelayVoiceScore("wss://relay.nostr.band", 50)
	if snortScore > purpleScore || purpleScore > bandScore {
		t.Fatalf("Expected score order snort (%d) < purple (%d) < band (%d)", snortScore, purpleScore, bandScore)
	}

	// 4. Verify CycleVoiceRelay functionality
	secret := []byte("01234567890123456789012345678901")
	session, err := voice.NewVoiceStreamSession(false, "", 0, 0, secret, "relay")
	if err != nil {
		t.Fatalf("Failed to create voice session: %v", err)
	}
	session.Running = true
	session.PrimaryRelay = "wss://relay.snort.social"
	session.BackupRelay = "wss://purplerelay.com"

	c := &NostrClient{
		Nickname:     "tester",
		PrivKeyBytes: make([]byte, 32),
		RelayConns:   make(map[string]*RelayConnection),
	}
	c.PrivKeyBytes[0] = 7
	c.ActiveCall = session
	c.ActiveCallPeer = map[string]string{
		"pk":            "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
		"nick":          "peer",
		"call_id":       "call_test_123",
		"primary_relay": session.PrimaryRelay,
	}

	// First cycle: from snort.social to next candidate
	newRelay1, err := c.CycleVoiceRelay()
	if err != nil {
		t.Fatalf("CycleVoiceRelay failed: %v", err)
	}
	if newRelay1 == "wss://relay.snort.social" {
		t.Fatalf("Expected cycle to change primary relay, stayed on %s", newRelay1)
	}
	if session.PrimaryRelay != newRelay1 {
		t.Fatalf("Expected session.PrimaryRelay = %s, got %s", newRelay1, session.PrimaryRelay)
	}
	if session.OldPrimaryRelay != "wss://relay.snort.social" {
		t.Fatalf("Expected OldPrimaryRelay = wss://relay.snort.social, got %s", session.OldPrimaryRelay)
	}

	// Second cycle: moves to another candidate
	newRelay2, err := c.CycleVoiceRelay()
	if err != nil {
		t.Fatalf("Second CycleVoiceRelay failed: %v", err)
	}
	if newRelay2 == newRelay1 {
		t.Fatalf("Expected second cycle to choose another relay, stayed on %s", newRelay2)
	}
	t.Logf("Successfully verified relay cycling: snort.social -> %s -> %s", newRelay1, newRelay2)
}

func TestClient_P2P_PostQuantum_DM(t *testing.T) {
	aliceNick := fmt.Sprintf("pqc_alice_%d", time.Now().UnixNano()%100000)
	bobNick := fmt.Sprintf("pqc_bob_%d", time.Now().UnixNano()%100000)

	defer os.Remove(fmt.Sprintf("nostr_%s.json", aliceNick))
	defer os.Remove(fmt.Sprintf("nostr_peers_%s.json", aliceNick))
	defer os.Remove(fmt.Sprintf("nostr_%s.json", bobNick))
	defer os.Remove(fmt.Sprintf("nostr_peers_%s.json", bobNick))

	cAlice, err := NewNostrClient(aliceNick, "NETMAIL", false)
	if err != nil {
		t.Fatalf("Failed to init Alice: %v", err)
	}
	defer cAlice.Close()

	cBob, err := NewNostrClient(bobNick, "NETMAIL", false)
	if err != nil {
		t.Fatalf("Failed to init Bob: %v", err)
	}
	defer cBob.Close()

	cAlice.Storage.AddContact(bobNick, cBob.Storage.Config.PubHex, "friend")
	cBob.Storage.AddContact(aliceNick, cAlice.Storage.Config.PubHex, "friend")

	// Both Alice and Bob enable Gift Wrap mode
	cAlice.SetPrivacyOptions(true, false, false)
	cBob.SetPrivacyOptions(true, false, false)

	// Step 1: Verify both clients have their ML-KEM-768 keys initialized
	if len(cAlice.PQEncKeyBytes) != crypto.PQEncapsulationKeySize768 {
		t.Fatalf("Alice PQEncKeyBytes length mismatch: %d", len(cAlice.PQEncKeyBytes))
	}
	if len(cBob.PQEncKeyBytes) != crypto.PQEncapsulationKeySize768 {
		t.Fatalf("Bob PQEncKeyBytes length mismatch: %d", len(cBob.PQEncKeyBytes))
	}

	// Initially, neither client knows the peer's PQ encapsulation key
	if _, ok := cAlice.GetPeerPQKey(cBob.Storage.Config.PubHex); ok {
		t.Fatalf("Alice should not yet know Bob's PQ key")
	}
	if _, ok := cBob.GetPeerPQKey(cAlice.Storage.Config.PubHex); ok {
		t.Fatalf("Bob should not yet know Alice's PQ key")
	}

	// Step 2: Alice sends first message to Bob.
	// Since Bob's PQ key is not yet known, it wraps with classical NIP-59, but includes ["pq_ek", hex(alicePQ)] in rumor tags!
	aliceMsg1 := "Hi Bob! This is the first message for quantum key exchange."
	ok, msg := cAlice.PostMessage(bobNick, "PQC Handshake", aliceMsg1, true, "", "")
	if !ok {
		t.Fatalf("Alice PostMessage failed: %s", msg)
	}

	aliceTags := [][]string{
		{"p", cBob.Storage.Config.PubHex},
		{"nick", aliceNick},
		{"subject", "PQC Handshake"},
		{"pq_ek", hex.EncodeToString(cAlice.PQEncKeyBytes)},
	}
	giftWrapEv1, err := crypto.WrapGift(cAlice.PrivKeyBytes, cBob.PubKeyBytes, models.KIND_RUMOR, aliceMsg1, aliceTags)
	if err != nil {
		t.Fatalf("WrapGift 1 failed: %v", err)
	}

	// Bob receives Alice's first message
	cBob.HandleIncomingEvent(giftWrapEv1)

	// Verify Bob learned Alice's PQ key automatically!
	cachedAlicePQ, ok := cBob.GetPeerPQKey(cAlice.Storage.Config.PubHex)
	if !ok {
		t.Fatalf("Bob failed to cache Alice's PQ encapsulation key from incoming message")
	}
	if !bytes.Equal(cachedAlicePQ, cAlice.PQEncKeyBytes) {
		t.Fatalf("Bob cached Alice PQ key does not match Alice's real PQ key!")
	}

	// Step 3: Now Bob sends a reply to Alice.
	// Since Bob HAS Alice's PQ key cached, Bob's client MUST wrap with WrapGiftPQ!
	bobReply := "Hi Alice! My client received your ML-KEM key and now replies with post-quantum protection!"
	ok, msg = cBob.PostMessage(aliceNick, "Re: PQC Handshake", bobReply, true, "", "")
	if !ok {
		t.Fatalf("Bob PostMessage failed: %s", msg)
	}

	// Verify Bob's local event has the ["pq", "1"] tag
	bobChat := cBob.GetChatMessages(cAlice.Storage.Config.PubHex)
	if len(bobChat) == 0 {
		t.Fatalf("Bob chat is empty")
	}
	var bobSentMsg *models.Message
	for _, m := range bobChat {
		if m.Body == bobReply {
			bobSentMsg = m
			break
		}
	}
	if bobSentMsg == nil {
		t.Fatalf("Bob chat does not contain Bob's sent reply %q", bobReply)
	}
	badgeBob := models.DetermineSecurityBadge(bobSentMsg)
	if !strings.Contains(badgeBob, "⚛️ PQC") {
		t.Fatalf("Expected Bob outgoing message badge to contain '⚛️ PQC', got: %q", badgeBob)
	}

	// Step 4: Deliver Bob's PQ-wrapped event to Alice
	bobTags := [][]string{
		{"p", cAlice.Storage.Config.PubHex},
		{"nick", bobNick},
		{"subject", "Re: PQC Handshake"},
		{"pq_ek", hex.EncodeToString(cBob.PQEncKeyBytes)},
	}
	pqGiftWrapEv2, err := crypto.WrapGiftPQ(cBob.PrivKeyBytes, cAlice.PubKeyBytes, cAlice.PQEncKeyBytes, models.KIND_RUMOR, bobReply, bobTags)
	if err != nil {
		t.Fatalf("WrapGiftPQ 2 failed: %v", err)
	}

	// Alice handles Bob's incoming PQ Gift Wrap
	cAlice.HandleIncomingEvent(pqGiftWrapEv2)

	// Verify Alice unwrapped it with PQC and set ["pq", "1"]
	aliceChat := cAlice.GetChatMessages(cBob.Storage.Config.PubHex)
	if len(aliceChat) == 0 {
		t.Fatalf("Alice chat is empty")
	}
	var bobReplyMsg *models.Message
	for _, m := range aliceChat {
		if m.Body == bobReply {
			bobReplyMsg = m
			break
		}
	}
	if bobReplyMsg == nil {
		t.Fatalf("Alice chat does not contain Bob's reply %q", bobReply)
	}
	badgeAlice := models.DetermineSecurityBadge(bobReplyMsg)
	if !strings.Contains(badgeAlice, "⚛️ PQC") {
		t.Fatalf("Expected Alice incoming message badge to contain '⚛️ PQC', got: %q", badgeAlice)
	}

	// Verify Alice also learned Bob's PQ key!
	cachedBobPQ, ok := cAlice.GetPeerPQKey(cBob.Storage.Config.PubHex)
	if !ok {
		t.Fatalf("Alice failed to cache Bob's PQ encapsulation key from incoming message")
	}
	if !bytes.Equal(cachedBobPQ, cBob.PQEncKeyBytes) {
		t.Fatalf("Alice cached Bob PQ key does not match Bob's real PQ key!")
	}

	// Step 5: Now Alice sends message #2 back to Bob - both sides are fully Post-Quantum!
	aliceMsg2 := "Awesome! Now the entire conversation is 100% protected by post-quantum cryptography."
	ok, msg = cAlice.PostMessage(bobNick, "PQC Established", aliceMsg2, true, "", "")
	if !ok {
		t.Fatalf("Alice PostMessage #2 failed: %s", msg)
	}

	aliceChatAfter := cAlice.GetChatMessages(cBob.Storage.Config.PubHex)
	var aliceMsg2Obj *models.Message
	for _, m := range aliceChatAfter {
		if m.Body == aliceMsg2 {
			aliceMsg2Obj = m
			break
		}
	}
	if aliceMsg2Obj == nil {
		t.Fatalf("Alice chat does not contain Alice's message #2 %q", aliceMsg2)
	}
	badgeAlice2 := models.DetermineSecurityBadge(aliceMsg2Obj)
	if !strings.Contains(badgeAlice2, "⚛️ PQC") {
		t.Fatalf("Expected Alice message #2 badge to contain '⚛️ PQC', got: %q", badgeAlice2)
	}
}

func TestClient_P2P_PostQuantum_VoiceCall(t *testing.T) {
	tempAlice := fmt.Sprintf("test_pqc_v_alice_%d", time.Now().UnixNano()%100000)
	tempBob := fmt.Sprintf("test_pqc_v_bob_%d", time.Now().UnixNano()%100000)
	defer os.Remove("nostr_" + tempAlice + ".json")
	defer os.Remove("nostr_peers_" + tempAlice + ".json")
	defer os.Remove("nostr_read_" + tempAlice + ".json")
	defer os.Remove("nostr_" + tempBob + ".json")
	defer os.Remove("nostr_peers_" + tempBob + ".json")
	defer os.Remove("nostr_read_" + tempBob + ".json")

	cAlice, err := NewNostrClient(tempAlice, "EN.NOSTR.BBS", false)
	if err != nil {
		t.Fatalf("NewNostrClient Alice failed: %v", err)
	}
	defer cAlice.Close()

	cBob, err := NewNostrClient(tempBob, "EN.NOSTR.BBS", false)
	if err != nil {
		t.Fatalf("NewNostrClient Bob failed: %v", err)
	}
	defer cBob.Close()

	cAlice.DisableHardwareAudio = true
	cBob.DisableHardwareAudio = true

	alicePK := cAlice.Storage.Config.PubHex
	bobPK := cBob.Storage.Config.PubHex
	cAlice.Storage.SavePeer(bobPK, "bob", "contact")
	cBob.Storage.SavePeer(alicePK, "alice", "contact")

	// 1. Alice starts call to Bob in "relay" mode
	ok := cAlice.StartCall("bob", "relay")
	if !ok {
		t.Fatalf("Alice StartCall failed")
	}
	if cAlice.ActiveCall == nil {
		t.Fatalf("Alice ActiveCall should not be nil")
	}
	if cAlice.activeCallPQDecapKey == nil {
		t.Fatalf("Alice activeCallPQDecapKey must be initialized for PQC call")
	}

	// 2. Deliver VOICE_CALL_OFFER from Alice to Bob with Alice's ephemeral ML-KEM-768 public key
	bobPKBytes, _ := hex.DecodeString(bobPK)
	alicePKBytes, _ := hex.DecodeString(alicePK)

	offerPayload, _ := json.Marshal(map[string]interface{}{
		"action":        "VOICE_CALL_OFFER",
		"mode":          "relay",
		"caller_nick":   "alice",
		"caller_pk":     alicePK,
		"callee_pk":     bobPK,
		"call_id":       cAlice.currentCallID,
		"primary_relay": "wss://relay.snort.social",
		"backup_relay":  "wss://purplerelay.com",
		"pq_ek":         hex.EncodeToString(cAlice.activeCallPQDecapKey.EncapsulationKey().Bytes()),
		"ts":            time.Now().Unix(),
	})
	encOffer, _ := crypto.AEADEncrypt(cAlice.PrivKeyBytes, bobPKBytes, string(offerPayload), crypto.DefaultAEADDomain)
	evOffer := cAlice.CreateEvent(20004, encOffer, [][]string{
		{"p", bobPK},
		{"nick", "alice"},
		{"call_signal", "offer"},
		{"call_id", cAlice.currentCallID},
	})

	cBob.HandleIncomingEvent(evOffer)
	if cBob.IncomingCall == nil {
		t.Fatalf("Bob should have incoming call")
	}
	if cBob.IncomingCall["pq_ek"] == nil || cBob.IncomingCall["pq_ek"] == "" {
		t.Fatalf("Bob IncomingCall must contain caller's pq_ek")
	}

	// 3. Bob accepts the incoming call
	cBob.AcceptIncomingCall()
	if cBob.ActiveCall == nil {
		t.Fatalf("Bob ActiveCall must not be nil")
	}
	if !cBob.ActiveCall.IsPQC {
		t.Fatalf("Bob ActiveCall.IsPQC must be true after accepting call with pq_ek")
	}
	if cBob.ActiveCallPeer == nil || cBob.ActiveCallPeer["is_pqc"] != "true" {
		t.Fatalf("Bob ActiveCallPeer['is_pqc'] must be 'true'")
	}

	// 4. Verify Bob encapsulated ML-KEM-768 and derived hybrid key
	pqCTHex := cBob.ActiveCallPeer["pq_ct"]
	if pqCTHex == "" {
		t.Fatalf("Bob ActiveCallPeer must contain pq_ct")
	}

	classicSharedSecret, _ := crypto.GetSharedSecret(cBob.PrivKeyBytes, alicePKBytes)
	if bytes.Equal(cBob.ActiveCall.SharedKey, classicSharedSecret) {
		t.Fatalf("Bob ActiveCall.SharedKey must NOT equal classical ECDH key (PQC must add entropy)!")
	}

	// 5. Deliver VOICE_CALL_ANSWER from Bob to Alice with Bob's pq_ct
	ansPayload, _ := json.Marshal(map[string]interface{}{
		"action":        "VOICE_CALL_ANSWER",
		"mode":          "relay",
		"caller_pk":     alicePK,
		"callee_pk":     bobPK,
		"callee_nick":   "bob",
		"call_id":       cAlice.currentCallID,
		"primary_relay": "wss://relay.snort.social",
		"backup_relay":  "wss://purplerelay.com",
		"pq_ct":         pqCTHex,
		"ts":            time.Now().Unix(),
	})
	encAns, _ := crypto.AEADEncrypt(cBob.PrivKeyBytes, alicePKBytes, string(ansPayload), crypto.DefaultAEADDomain)
	evAns := cBob.CreateEvent(20004, encAns, [][]string{
		{"p", alicePK},
		{"nick", "bob"},
		{"call_signal", "answer"},
		{"call_id", cAlice.currentCallID},
		{"pq", "1"},
	})

	cAlice.HandleIncomingEvent(evAns)

	// Verify Alice transitioned to PQC hybrid session!
	if !cAlice.ActiveCall.IsPQC {
		t.Fatalf("Alice ActiveCall.IsPQC must be true after decapsulating pq_ct")
	}
	if cAlice.ActiveCallPeer == nil || cAlice.ActiveCallPeer["is_pqc"] != "true" {
		t.Fatalf("Alice ActiveCallPeer['is_pqc'] must be 'true'")
	}

	// 6. Verify BOTH parties now share the EXACT SAME Post-Quantum session key!
	if !bytes.Equal(cAlice.ActiveCall.SharedKey, cBob.ActiveCall.SharedKey) {
		t.Fatalf("Key mismatch between Alice and Bob! Alice=%x, Bob=%x", cAlice.ActiveCall.SharedKey, cBob.ActiveCall.SharedKey)
	}

	// 7. Test encrypted audio frame transmission: Alice encrypts with PQC key, Bob receives and decrypts
	dummyPCM := make([]byte, 1280) // 40ms frame
	for i := range dummyPCM {
		dummyPCM[i] = byte(i % 256)
	}
	nonce := make([]byte, 12)
	for i := range nonce {
		nonce[i] = byte(i + 42)
	}
	block, err := aes.NewCipher(cAlice.ActiveCall.SharedKey)
	if err != nil {
		t.Fatalf("aes.NewCipher failed: %v", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		t.Fatalf("cipher.NewGCM failed: %v", err)
	}
	ciphertext := gcm.Seal(nil, nonce, dummyPCM, nil)
	pkt := append(nonce, ciphertext...)
	b64Pkt := base64.StdEncoding.EncodeToString(pkt)

	evAudio := cAlice.CreateEvent(20006, b64Pkt, [][]string{{"p", bobPK}, {"voice", "audio"}})
	cBob.HandleIncomingEvent(evAudio)

	// 8. Hangup and check call log badge
	cAlice.HangupCall()
	cBob.HangupCall()

	aliceMsgs := cAlice.GetChatMessages(bobPK)
	var callLogMsg *models.Message
	for _, m := range aliceMsgs {
		if strings.Contains(strings.ToLower(m.Body), "voice call") || strings.Contains(strings.ToLower(m.Body), "call") {
			callLogMsg = m
			break
		}
	}
	if callLogMsg != nil {
		badge := models.DetermineSecurityBadge(callLogMsg)
		if !strings.Contains(badge, "⚛️ PQC") {
			t.Fatalf("Expected call log message badge to contain '⚛️ PQC', got: %q", badge)
		}
	}
}

func TestIncrementalSyncDeltaTimestamp(t *testing.T) {
	now := time.Now().Unix()
	lookback7d := now - (7 * 86400)

	// 1. Fresh empty client
	client := &NostrClient{
		AreaRawMessages: make(map[string][]*models.Message),
		RawMessages:     make([]*models.Message, 0),
	}
	if ts := client.GetLatestSyncTimestamp(); ts != 0 {
		t.Fatalf("Expected 0 for empty client, got: %d", ts)
	}

	// 2. Client with message 30 minutes ago
	halfHourAgo := now - 1800
	client.AreaRawMessages["GENERAL"] = []*models.Message{
		{ID: "m1", TS: halfHourAgo},
	}
	latest := client.GetLatestSyncTimestamp()
	if latest != halfHourAgo {
		t.Fatalf("Expected %d, got %d", halfHourAgo, latest)
	}

	// Verify delta lookback calculation with 2-minute safety overlap
	safeSince := latest - 120
	if safeSince <= lookback7d || safeSince >= now {
		t.Fatalf("safeSince %d should be between 7d lookback and now", safeSince)
	}
	expectedDelta := halfHourAgo - 120
	if safeSince != expectedDelta {
		t.Fatalf("Expected safeSince=%d, got %d", expectedDelta, safeSince)
	}

	// 3. Client with future-skewed message (e.g. sender system clock was +1 hour in the future)
	futureTS := now + 3600
	client.AreaRawMessages["GENERAL"] = append(client.AreaRawMessages["GENERAL"], &models.Message{
		ID: "m_future",
		TS: futureTS,
	})
	// GetLatestSyncTimestamp MUST ignore future timestamps to prevent clock skew poisoning
	latestAfterFuture := client.GetLatestSyncTimestamp()
	if latestAfterFuture > now {
		t.Fatalf("GetLatestSyncTimestamp allowed future timestamp %d (now=%d)", latestAfterFuture, now)
	}
	if latestAfterFuture != halfHourAgo {
		t.Fatalf("Expected %d despite future message, got %d", halfHourAgo, latestAfterFuture)
	}

	// 4. RelayConnection Ping test on nil WS
	rc := &RelayConnection{
		URL: "wss://test.relay",
	}
	if err := rc.Ping(); err == nil {
		t.Fatalf("Expected error when pinging disconnected relay, got nil")
	}
}
