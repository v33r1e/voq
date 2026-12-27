package tui

import (
	"fmt"
	"testing"
	"time"

	"nostr_bbs/pkg/client"
	"nostr_bbs/pkg/models"
)

func TestFormattingAndHelpers(t *testing.T) {
	s := "Very long string for testing TUI interface formatting"
	trunc := TruncateStr(s, 20)
	if StringWidth(trunc) > 20 {
		t.Fatalf("TruncateStr exceeded max width: %d", StringWidth(trunc))
	}

	padded := PadRight("Nostr", 10)
	if StringWidth(padded) != 10 {
		t.Fatalf("PadRight failed to pad to 10 width, got: %d", StringWidth(padded))
	}

	// Emoji width test
	emojiStr := " ℹ️  💬 New direct message from <alice>!"
	targetW := 30
	padEmoji := PadRight(TruncateStr(emojiStr, targetW), targetW)
	if StringWidth(padEmoji) > targetW {
		t.Fatalf("PadRight with emoji exceeded target width: %d > %d", StringWidth(padEmoji), targetW)
	}

	// Wide rune double column test
	fb := NewFrameBuffer(40, 10)
	fb.PrintAt(0, 0, "💬 Test", StyleNormal)
	if fb.Lines[0][0] != '💬' || fb.Lines[0][1] != 0 {
		t.Fatalf("Wide character should place rune at [0] and 0 at [1], got: %v, %v", fb.Lines[0][0], fb.Lines[0][1])
	}
}

func TestTUIStressNetmailNavigation(t *testing.T) {
	c := createTestClientWithNetmail(25)
	defer c.Close()

	curSnap := c.RefreshSnapshotNow()
	selectedRowIdx := 0
	topListScroll := 0
	readerScroll := 0

	t.Logf("Total visible items initially (folded): %d", len(curSnap.VisibleItems))
	if len(curSnap.VisibleItems) != 1 {
		t.Fatalf("Expected 1 item folded by default, got %d", len(curSnap.VisibleItems))
	}

	// 1. Unfold peer root (Enter)
	evEnter := KeyEvent{Type: KeyEnter}
	handleKeyEvent(c, evEnter, nil, nil, &curSnap, &selectedRowIdx, &topListScroll, &readerScroll)
	if len(curSnap.VisibleItems) < 26 {
		t.Fatalf("Expected at least 26 items (1 peer root + 25 msgs) after unfolding peer root, got %d", len(curSnap.VisibleItems))
	}

	// 2. Fold peer root back (Enter)
	selectedRowIdx = 0
	handleKeyEvent(c, evEnter, nil, nil, &curSnap, &selectedRowIdx, &topListScroll, &readerScroll)
	if len(curSnap.VisibleItems) != 1 {
		t.Fatalf("Expected 1 item after folding peer root back, got %d", len(curSnap.VisibleItems))
	}

	// 3. Unfold peer root again for navigation benchmark
	handleKeyEvent(c, evEnter, nil, nil, &curSnap, &selectedRowIdx, &topListScroll, &readerScroll)
	if len(curSnap.VisibleItems) < 26 {
		t.Fatalf("Expected at least 26 items after unfolding, got %d", len(curSnap.VisibleItems))
	}

	// 3. Rapid navigation benchmark (1000 key events)
	start := time.Now()
	evDown := KeyEvent{Type: KeyDown}
	evUp := KeyEvent{Type: KeyUp}

	for i := 0; i < 500; i++ {
		handleKeyEvent(c, evDown, nil, nil, &curSnap, &selectedRowIdx, &topListScroll, &readerScroll)
		renderApp(c, curSnap, &selectedRowIdx, &topListScroll, &readerScroll, nil, nil)
	}
	for i := 0; i < 500; i++ {
		handleKeyEvent(c, evUp, nil, nil, &curSnap, &selectedRowIdx, &topListScroll, &readerScroll)
		renderApp(c, curSnap, &selectedRowIdx, &topListScroll, &readerScroll, nil, nil)
	}

	elapsed := time.Since(start)
	t.Logf("1000 navigation + render cycles took %v (avg %.3f µs per frame)", elapsed, float64(elapsed.Microseconds())/1000.0)

	if elapsed.Milliseconds() > 500 {
		t.Fatalf("Navigation too slow: 1000 frames took %v", elapsed)
	}
}

func createTestClientWithNetmail(numMsgs int) *client.NostrClient {
	c := &client.NostrClient{
		Nickname:        "alice",
		Area:            "NETMAIL",
		Running:         true,
		AreaThreads:     make(map[string][]*models.MessageThread),
		AreaThreadsMap:  make(map[string]map[string]*models.MessageThread),
		AreaRawMessages: make(map[string][]*models.Message),
		ConnectedRelays: make(map[string]bool),
		RelayConns:      make(map[string]*client.RelayConnection),
		SeenEvents:      make(map[string]bool),
		AreasMap:        make(map[string]*models.EchoArea),
	}

	for i := 0; i < numMsgs; i++ {
		msg := &models.Message{
			ID:       fmt.Sprintf("msg_%d", i),
			Type:     "🔒 NETMAIL (E2E)",
			From:     "bob",
			FromPK:   "bob_pk_1234567890abcdef",
			To:       "alice",
			Subj:     "Direct Messages",
			DateStr:  "12:00",
			TS:       int64(1700000000 + i*10),
			Body:     fmt.Sprintf("Hi Alice! This is test message #%d in the conversation thread.\nSecond line of message text.", i),
			IsE2E:    true,
			PeerPK:   "bob_pk_1234567890abcdef",
			PeerNick: "bob",
		}
		c.InsertMessageIntoArea(msg, "NETMAIL")
	}

	for _, th := range c.Threads {
		th.IsFolded = true
	}

	return c
}
