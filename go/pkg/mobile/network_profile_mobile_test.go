package mobile

import (
	"encoding/json"
	"testing"

	"nostr_bbs/pkg/models"
)

func TestMobileGetDefaultNetworkConfigAndSecretLinkParse(t *testing.T) {
	origChannel := models.BuildChannel
	t.Cleanup(func() { models.BuildChannel = origChannel })

	models.BuildChannel = models.BuildChannelTest
	var testCfg map[string]interface{}
	if err := json.Unmarshal([]byte(GetDefaultNetworkConfig("ru")), &testCfg); err != nil {
		t.Fatalf("unmarshal test config failed: %v", err)
	}
	if testCfg["networkName"] != models.TestNetworkName {
		t.Fatalf("expected NOSTR.BBS in test mode, got %v", testCfg["networkName"])
	}
	if testCfg["defaultArea"] != models.TestDefaultArea {
		t.Fatalf("expected EN.NOSTR.BBS in test mode, got %v", testCfg["defaultArea"])
	}

	models.BuildChannel = models.BuildChannelProd
	var prodCfg map[string]interface{}
	if err := json.Unmarshal([]byte(GetDefaultNetworkConfig("es")), &prodCfg); err != nil {
		t.Fatalf("unmarshal prod config failed: %v", err)
	}
	if prodCfg["networkName"] != models.VOQNetworkName {
		t.Fatalf("expected VOQ.BBS in prod mode, got %v", prodCfg["networkName"])
	}
	if prodCfg["defaultArea"] != "ES.VOQ.GENERAL" {
		t.Fatalf("expected ES.VOQ.GENERAL in prod mode, got %v", prodCfg["defaultArea"])
	}

	// Non-member/empty engine cannot build secret invite; invalid link rejected on join
	res := JoinSecretNetworkFromLink("voq://secret-net?name=Pub&key=" + models.VOQNetworkKey)
	var joinResp map[string]interface{}
	if err := json.Unmarshal([]byte(res), &joinResp); err != nil {
		t.Fatalf("unmarshal join response failed: %v", err)
	}
	if ok, _ := joinResp["ok"].(bool); ok {
		t.Fatalf("expected JoinSecretNetworkFromLink to reject default VOQ key")
	}
}
