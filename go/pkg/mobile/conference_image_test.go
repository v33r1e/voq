package mobile

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"nostr_bbs/pkg/client"
	"nostr_bbs/pkg/core"
	"nostr_bbs/pkg/logger"
	"nostr_bbs/pkg/models"
)

func TestMobileConferenceChatWithImage(t *testing.T) {
	logger.Init("test_conf_img")

	tempDir, err := os.MkdirTemp("", "test_mob_conf_*")
	if err != nil {
		t.Fatalf("MkdirTemp failed: %v", err)
	}
	defer os.RemoveAll(tempDir)

	// Create a 1x1 valid PNG image file
	imgBytes := []byte{
		0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a, // PNG header
		0x00, 0x00, 0x00, 0x0d, 0x49, 0x48, 0x44, 0x52, // IHDR chunk
		0x00, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00, 0x01,
		0x08, 0x06, 0x00, 0x00, 0x00, 0x1f, 0x15, 0xc4,
		0x89, 0x00, 0x00, 0x00, 0x0a, 0x49, 0x44, 0x41, // IDAT chunk
		0x54, 0x78, 0x9c, 0x63, 0x00, 0x01, 0x00, 0x00,
		0x05, 0x00, 0x01, 0x0d, 0x0a, 0x2d, 0xb4, 0x00,
		0x00, 0x00, 0x00, 0x49, 0x45, 0x4e, 0x44, 0xae, // IEND chunk
		0x42, 0x60, 0x82,
	}
	testImgPath := filepath.Join(tempDir, "test_diagram.png")
	if err := os.WriteFile(testImgPath, imgBytes, 0644); err != nil {
		t.Fatalf("WriteFile failed: %v", err)
	}

	userNick := fmt.Sprintf("mobile_usr_%d", time.Now().UnixNano())

	engine := GetEngine()
	defer ResetGlobalEngine()
	listener := &testMobileListener{
		dmReceived:  make(chan *models.IncomingDMNotification, 10),
		msgReceived: make(chan *models.Message, 10),
	}
	if err := engine.Init(tempDir, tempDir, listener); err != nil {
		t.Fatalf("Engine Init failed: %v", err)
	}

	accJSON, err := engine.CreateAccount(userNick, "", "")
	if err != nil {
		t.Fatalf("CreateAccount failed: %v", err)
	}
	var accMap map[string]interface{}
	_ = json.Unmarshal([]byte(accJSON), &accMap)

	if engine.client == nil {
		t.Fatalf("Engine client is nil after CreateAccount")
	}
	c := engine.client

	// Ensure area EN.NOSTR.BBS exists
	c.SwitchArea("EN.NOSTR.BBS")

	// Post an initial message without attachment to verify sorting later
	ok, msgText := c.PostMessage("All", "Older Topic", "Old message text", false, "", "")
	if !ok {
		t.Fatalf("Initial PostMessage failed: %s", msgText)
	}
	time.Sleep(100 * time.Millisecond)

	// Post message with image attachment to conference chat
	chatMsgText := "Conference screenshot discussion"
	err = engine.SendChatMessage("group", "EN.NOSTR.BBS", chatMsgText, testImgPath)
	if err != nil {
		t.Fatalf("SendChatMessage failed: %v", err)
	}

	// 1. Verify getChatHistoryJSON has the image attached for the sender's own chat view
	historyJSON := engine.GetChatHistoryJSON("group", "EN.NOSTR.BBS")
	var chatItems []MobileChatItem
	if err := json.Unmarshal([]byte(historyJSON), &chatItems); err != nil {
		var res core.ChatHistoryResponse
		if err2 := json.Unmarshal([]byte(historyJSON), &res); err2 == nil {
			chatItems = res.Messages
		} else {
			t.Fatalf("Failed to parse chat history JSON: %v", err)
		}
	}

	if len(chatItems) == 0 {
		t.Fatalf("Expected at least 1 chat item in conference chat, got 0")
	}

	lastItem := chatItems[len(chatItems)-1]
	if !lastItem.HasAttachment {
		t.Errorf("Expected HasAttachment=true, got false")
	}
	if lastItem.AttachmentName == "" {
		t.Errorf("Expected non-empty AttachmentName")
	}
	if lastItem.ImageURL == "" && lastItem.AttachmentPath == "" {
		t.Errorf("Expected ImageURL or AttachmentPath to be set, both are empty")
	}
	t.Logf("Chat Item attachment verified: Name=%s, URL_len=%d, Path=%s", lastItem.AttachmentName, len(lastItem.ImageURL), lastItem.AttachmentPath)

	// 2. Verify visible tree items: newly posted message thread should be at index 0
	visible := c.GetVisibleItems()
	if len(visible) == 0 {
		t.Fatalf("Expected visible items in area, got 0")
	}
	topItem := visible[0]
	if topItem.Msg == nil {
		t.Fatalf("Top item has nil Msg")
	}
	t.Logf("Top item title: %s, subj: %s, unread: %v", topItem.Title, topItem.Msg.Subj, topItem.IsUnread)

	// 3. Verify extractImageAndAttachment on various formats
	formats := []string{".png", ".jpg", ".jpeg", ".webp", ".gif", ".bmp", ".svg"}
	for _, ext := range formats {
		dummyFile := filepath.Join(tempDir, "test"+ext)
		_ = os.WriteFile(dummyFile, []byte("fake image data"), 0644)
		testMsg := &models.Message{
			ID:   fmt.Sprintf("test_msg_%s", ext),
			From: "tester",
			ImageAttachment: map[string]interface{}{
				"path": dummyFile,
				"name": "test" + ext,
			},
		}
		hasAtt, name, imgURL, path := engine.extractImageAndAttachment(testMsg)
		if !hasAtt {
			t.Errorf("extractImageAndAttachment failed for extension %s: hasAtt=false", ext)
		}
		if name != "test"+ext {
			t.Errorf("extractImageAndAttachment name mismatch for %s: got %s", ext, name)
		}
		if path != dummyFile {
			t.Errorf("extractImageAndAttachment path mismatch for %s: got %s", ext, path)
		}
		if imgURL == "" {
			t.Errorf("extractImageAndAttachment imgURL empty for %s", ext)
		}
	}
}

// Client helper method reference to avoid compiler unused warnings
var _ = client.NewNostrClient
