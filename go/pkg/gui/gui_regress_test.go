package gui_test

import (
	"encoding/base64"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"nostr_bbs/pkg/client"
	"nostr_bbs/pkg/testenv"
)

func TestGUI_ImagePreviewAndAttachment(t *testing.T) {
	sb := testenv.NewSandbox(t)
	user := sb.NewIdentity("guiuser")

	c, err := client.NewNostrClient(user.Nick, "NOSTR.GENERAL", false)
	if err != nil {
		t.Fatalf("Failed to create client: %v", err)
	}
	defer c.Close()

	// Locate test image in workspace
	testImgPath := filepath.Join(sb.Dir, "test_cat.jpg")
	// Copy cat.jpg if exists or create 1x1 test JPEG
	catSrc := filepath.Join("..", "..", "..", "cat.jpg")
	imgData, err := os.ReadFile(catSrc)
	if err != nil {
		// Fallback sample image bytes
		imgData = []byte("\xFF\xD8\xFF\xE0\x00\x10JFIF\x00\x01\x01\x01\x00`\x00`\x00\x00\xFF\xDB\x00C\x00")
	}
	if err := os.WriteFile(testImgPath, imgData, 0644); err != nil {
		t.Fatalf("failed to write testImgPath: %v", err)
	}

	// 1. Test image compression & Data URI generation
	compBytes, mime := client.CompressImageAttachment(imgData, ".jpg")
	if len(compBytes) == 0 {
		t.Fatalf("CompressImageAttachment returned empty bytes")
	}
	if mime != "image/jpeg" {
		t.Fatalf("expected mime image/jpeg, got %s", mime)
	}

	dataURI := fmt.Sprintf("data:%s;base64,%s", mime, base64.StdEncoding.EncodeToString(compBytes))
	if !strings.HasPrefix(dataURI, "data:image/jpeg;base64,") {
		t.Fatalf("malformed data URI: %s", dataURI[:30])
	}

	// 2. Test posting a message with image attachment
	ok, msg := c.PostMessage("", "NOSTR.GENERAL", "Post with cat image attachment", false, "", testImgPath)
	if !ok {
		t.Fatalf("PostMessage with attachment failed: %s", msg)
	}

	// Verify message in visible items
	items := c.GetVisibleItems()
	found := false
	for _, itm := range items {
		if itm.Msg != nil && itm.Msg.Body == "Post with cat image attachment" {
			found = true
			if itm.Msg.ImageAttachment == nil && itm.Msg.MediaAttachment == nil {
				t.Fatalf("expected message to contain image or media attachment")
			}
			break
		}
	}
	if !found {
		t.Fatalf("posted message with image not found in visible items")
	}

	// 3. Verify no leaks in sandbox
	sb.AssertNoLeaks()
}

func TestGUI_ChatModalNoActiveChatReference(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("web", "app.js"))
	if err != nil {
		t.Fatalf("failed to read web/app.js: %v", err)
	}
	js := string(raw)
	if strings.Contains(js, "activeChat") {
		t.Fatalf("web/app.js must not reference undefined activeChat")
	}
	want := `const isOneOnOneDM = chatState.chatType === "e2e";`
	if !strings.Contains(js, want) {
		t.Fatalf("web/app.js missing expected E2E DM check %q", want)
	}
}

