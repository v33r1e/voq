package mobile

import (
	"encoding/json"
	"path/filepath"
	"testing"
)

func TestRealAllContactsHistory(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping real db test in short mode")
	}
	dir := "."
	engine := GetEngine()
	engine.SetBaseDataDir(dir)
	_ = engine.Init(dir, filepath.Join(dir, "cache"), &mockListener{})

	for _, profile := range []string{"alice", "bob"} {
		t.Logf("==================== TESTING PROFILE: %s ====================", profile)
		err := engine.SelectAccount(profile, "Public Nostr BBS", "nostr_bbs_network_v1")
		if err != nil {
			t.Skipf("SelectAccount %s skipped: %v", profile, err)
			continue
		}

		dialogsStr := engine.GetChatDialogsJSON()
		var dialogs []map[string]interface{}
		json.Unmarshal([]byte(dialogsStr), &dialogs)
		t.Logf("[%s] Total ChatDialogs: %d", profile, len(dialogs))

		for _, d := range dialogs {
			lastMsg, _ := d["last_message"].(string)
			if lastMsg == "" || lastMsg == "Start a conversation..." {
				continue
			}
			pk, _ := d["peer_pk"].(string)
			nick, _ := d["peer_nick"].(string)

			histByPKStr := engine.GetChatHistoryJSON("e2e", pk)
			var histPK map[string]interface{}
			json.Unmarshal([]byte(histByPKStr), &histPK)
			msgsPK, _ := histPK["messages"].([]interface{})

			histByNickStr := engine.GetChatHistoryJSON("e2e", nick)
			var histNick map[string]interface{}
			json.Unmarshal([]byte(histByNickStr), &histNick)
			msgsNick, _ := histNick["messages"].([]interface{})

			t.Logf("[%s Dialog] nick=%-15s pk=%-16s | lastMsg=%q | count(byPK)=%d count(byNick)=%d",
				profile, nick, pk[:min(16, len(pk))], lastMsg, len(msgsPK), len(msgsNick))
		}
	}
}
