package mobile

import (
	"encoding/json"
	"path/filepath"
	"testing"
)

func TestBobDB_Alice(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping real db test in short mode")
	}
	dir := "."
	engine := GetEngine()
	engine.SetBaseDataDir(dir)
	_ = engine.Init(dir, filepath.Join(dir, "cache"), &mockListener{})

	err := engine.SelectAccount("bob", "Public Nostr BBS", "nostr_bbs_network_v1")
	if err != nil {
		t.Skipf("SelectAccount failed: %v", err)
		return
	}

	alicePK := "914f19caae8306d1ce833e07570e37a9bbac8f16cca946b3fc0e1773bc788b8e"
	histPK := engine.GetChatHistoryJSON("e2e", alicePK)
	var resPK map[string]interface{}
	json.Unmarshal([]byte(histPK), &resPK)
	msgsPK, _ := resPK["messages"].([]interface{})
	t.Logf("Chat history for Alice PK: ok=%v, count=%d, target_pk=%v, target_nick=%v", resPK["ok"], len(msgsPK), resPK["target_pk"], resPK["target_nick"])

	histNick := engine.GetChatHistoryJSON("e2e", "alice")
	var resNick map[string]interface{}
	json.Unmarshal([]byte(histNick), &resNick)
	msgsNick, _ := resNick["messages"].([]interface{})
	t.Logf("Chat history for Alice Nick: ok=%v, count=%d, target_pk=%v, target_nick=%v", resNick["ok"], len(msgsNick), resNick["target_pk"], resNick["target_nick"])

	dialogs := engine.GetChatDialogsJSON()
	t.Logf("Bob dialogs: %s", dialogs)

	hist115 := engine.GetChatHistoryJSON("e2e", "11527e8407fa8ea5562f48df653d5aef2b87dd7a9322253a6a004812b4336cfb")
	var r115 map[string]interface{}
	json.Unmarshal([]byte(hist115), &r115)
	msgs115, _ := r115["messages"].([]interface{})
	t.Logf("History for 11527e: ok=%v, count=%d, err=%v", r115["ok"], len(msgs115), r115["error"])

	contacts := engine.GetContactsJSON()
	t.Logf("Bob contacts: %s", contacts)
}
