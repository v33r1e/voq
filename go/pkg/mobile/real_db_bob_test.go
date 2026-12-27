package mobile

import (
	"encoding/json"
	"path/filepath"
	"testing"
)

func TestRealBobDB_Alice(t *testing.T) {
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
}
