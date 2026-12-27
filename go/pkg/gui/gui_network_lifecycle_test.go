package gui

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"nostr_bbs/pkg/client"
	"nostr_bbs/pkg/models"
	"nostr_bbs/pkg/storage"
)

func TestGUI_NetworkAddAndRemoveLifecycle(t *testing.T) {
	tempBaseDir, err := os.MkdirTemp("", "nostr_gui_net_lifecycle_*")
	if err != nil {
		t.Fatalf("Failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tempBaseDir)

	storage.SetBaseDataDir(tempBaseDir)
	defer storage.SetBaseDataDir("")

	c, err := client.NewNostrClientWithNetwork("alice_gui", "", false, models.BBS_NETWORK_TAG)
	if err != nil {
		t.Fatalf("Failed to create client: %v", err)
	}
	defer c.Close()

	// Initial network should be default BBS
	if c.NetworkKey != models.BBS_NETWORK_TAG {
		t.Fatalf("Expected initial network to be %s, got %s", models.BBS_NETWORK_TAG, c.NetworkKey)
	}

	netName := "Secret Network Alpha"
	netKey := "sec_squad_alpha_999"

	// 1. Simulate goAddNetwork
	sanKey := models.SanitizeNetworkKey(netKey)
	storage.SaveNetworkGlobalWithCreator(netName, sanKey, "")
	c.Storage.AddSavedNetworkWithCreator(netName, sanKey, "")
	if err := c.SwitchNetwork(sanKey); err != nil {
		t.Fatalf("SwitchNetwork failed: %v", err)
	}
	storage.SaveLastSession(c.Storage.ProfileName, sanKey)
	storage.InvalidateSavedNetworksCache()

	// Verify client is now in the new secret network
	if c.NetworkKey != sanKey {
		t.Fatalf("Expected client network to be %s, got %s", sanKey, c.NetworkKey)
	}

	// Verify last session is recorded
	_, lastNet := storage.GetLastSession()
	if lastNet != sanKey {
		t.Fatalf("Expected last session network to be %s, got %s", sanKey, lastNet)
	}

	// Verify network is listed in saved networks
	nets := storage.ListSavedNetworksGlobal()
	found := false
	for _, n := range nets {
		if strings.EqualFold(n.Key, sanKey) {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("Network %s was not found in ListSavedNetworksGlobal()", sanKey)
	}

	// 2. Simulate goRemoveSavedNetwork when network is active
	if strings.EqualFold(c.NetworkKey, sanKey) {
		_ = c.SwitchNetwork(models.BBS_NETWORK_TAG)
		storage.SaveLastSession(c.Storage.ProfileName, models.BBS_NETWORK_TAG)
	}
	storage.RemoveSavedNetworkGlobal(sanKey)
	c.Storage.RemoveSavedNetwork(sanKey)
	storage.InvalidateSavedNetworksCache()

	// Verify client switched back to BBS network
	if c.NetworkKey != models.BBS_NETWORK_TAG {
		t.Fatalf("Expected client to fall back to %s, got %s", models.BBS_NETWORK_TAG, c.NetworkKey)
	}

	// Verify last session is reset to BBS
	_, lastNetAfter := storage.GetLastSession()
	if lastNetAfter != models.BBS_NETWORK_TAG {
		t.Fatalf("Expected last session to reset to %s, got %s", models.BBS_NETWORK_TAG, lastNetAfter)
	}

	// Verify network is gone from saved networks
	netsAfter := storage.ListSavedNetworksGlobal()
	for _, n := range netsAfter {
		if strings.EqualFold(n.Key, sanKey) {
			t.Fatalf("Network %s still found in ListSavedNetworksGlobal() after removal!", sanKey)
		}
	}

	b, _ := json.Marshal(netsAfter)
	if len(b) == 0 {
		t.Fatalf("Failed to marshal networks")
	}
}
