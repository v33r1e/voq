package gui

import (
	"encoding/json"
	"testing"

	"nostr_bbs/pkg/models"
)

func TestGUIGetDefaultNetworkConfigAndSecretLink(t *testing.T) {
	origChannel := models.BuildChannel
	t.Cleanup(func() { models.BuildChannel = origChannel })

	models.BuildChannel = models.BuildChannelProd
	var cfg map[string]interface{}
	if err := json.Unmarshal([]byte(GetDefaultNetworkConfig("zh")), &cfg); err != nil {
		t.Fatalf("unmarshal failed: %v", err)
	}
	if cfg["networkKey"] != models.VOQNetworkKey || cfg["defaultArea"] != "ZH.VOQ.GENERAL" {
		t.Fatalf("unexpected prod config: %+v", cfg)
	}

	secretKey := "4444444444444444444444444444444444444444444444444444444444444444"
	uri, err := models.BuildSecretNetworkInviteURI("Vault", secretKey)
	if err != nil {
		t.Fatalf("BuildSecretNetworkInviteURI failed: %v", err)
	}
	inv, err := ParseSecretNetworkInvite(uri)
	if err != nil {
		t.Fatalf("ParseSecretNetworkInvite failed: %v", err)
	}
	if inv.Name != "Vault" || inv.Key != secretKey {
		t.Fatalf("unexpected invite: %+v", inv)
	}
}
