package core

import (
	"os"
	"testing"

	"nostr_bbs/pkg/models"
)

func newChatHistoryTestEngine(t *testing.T) *Engine {
	t.Helper()
	tmpDir, err := os.MkdirTemp("", "core_chat_hist_*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(tmpDir) })

	eng := NewEmptyEngine()
	if err := eng.Init(tmpDir, tmpDir, &testCoreListener{}); err != nil {
		t.Fatalf("Engine Init failed: %v", err)
	}
	t.Cleanup(eng.Close)
	if _, err := eng.CreateAccount("HostChat", "DefaultNet", ""); err != nil {
		t.Fatalf("CreateAccount error: %v", err)
	}
	return eng
}

func TestGetChatHistoryResponseTargets(t *testing.T) {
	eng := newChatHistoryTestEngine(t)

	bobPK := "aaaa19caae8306d1ce833e07570e37a9bbac8f16cca946b3fc0e1773bc788b8e"
	eng.client.Storage.SavePeer(bobPK, "bob", "contact")
	eng.client.InsertMessageIntoThreads(&models.Message{
		ID: "msg_bob_1", From: "bob", FromPK: bobPK, To: "HostChat",
		Body: "hi from bob", TS: 1790000000, IsE2E: true,
		PeerPK: bobPK, PeerNick: "bob", Status: "sent",
	})

	t.Run("hex pubkey", func(t *testing.T) {
		res := eng.GetChatHistoryResponse("e2e", bobPK)
		if !res.OK || res.TargetPK != bobPK {
			t.Fatalf("expected ok with target_pk %s, got ok=%v pk=%q err=%q", bobPK, res.OK, res.TargetPK, res.Error)
		}
		if len(res.Messages) != 1 {
			t.Fatalf("expected 1 message, got %d", len(res.Messages))
		}
		if res.Subtitle == "" {
			t.Fatalf("expected non-empty subtitle")
		}
	})

	t.Run("resolved nickname uses cache on repeat", func(t *testing.T) {
		res := eng.GetChatHistoryResponse("e2e", "bob")
		if res.TargetPK != bobPK {
			t.Fatalf("expected nick 'bob' to resolve to %s, got %q", bobPK, res.TargetPK)
		}
		if len(res.Messages) != 1 {
			t.Fatalf("expected 1 message (no duplicates across alias passes), got %d", len(res.Messages))
		}
		if _, ok := eng.chatTargetCache.Load(chatTargetCacheKey(eng.client, "bob")); !ok {
			t.Fatalf("expected nick resolution to be cached")
		}
		again := eng.GetChatHistoryResponse("e2e", "BOB")
		if again.TargetPK != bobPK || len(again.Messages) != 1 {
			t.Fatalf("expected cached repeat to return same peer/messages, got pk=%q n=%d", again.TargetPK, len(again.Messages))
		}
	})

	t.Run("unresolved nickname still returns ok with subtitle", func(t *testing.T) {
		res := eng.GetChatHistoryResponse("e2e", "nobody_known")
		if !res.OK {
			t.Fatalf("expected ok=true for unresolved nick, got err=%q", res.Error)
		}
		if res.Subtitle == "" || res.Subtitle == "Loading..." {
			t.Fatalf("expected a resolved subtitle, got %q", res.Subtitle)
		}
		if len(res.Messages) != 0 {
			t.Fatalf("expected no messages, got %d", len(res.Messages))
		}
		if _, ok := eng.chatTargetCache.Load(chatTargetCacheKey(eng.client, "nobody_known")); ok {
			t.Fatalf("unresolved targets must not be cached")
		}
	})
}
