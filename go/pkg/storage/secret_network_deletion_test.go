package storage

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"nostr_bbs/pkg/models"
)

func TestSecretNetwork_AddListAndRemoveGlobal(t *testing.T) {
	tempBaseDir, err := os.MkdirTemp("", "nostr_net_del_test_*")
	if err != nil {
		t.Fatalf("Failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tempBaseDir)

	SetBaseDataDir(tempBaseDir)
	defer SetBaseDataDir("")

	netName := "My Secret Network"
	netKey := "sec_test_cluster_998877"
	creatorPK := "11223344556677889900aabbccddeeff11223344556677889900aabbccddeeff"

	// 1. Add secret network globally
	SaveNetworkGlobalWithCreator(netName, netKey, creatorPK)

	// 2. Check that network is listed in ListSavedNetworksGlobal()
	nets := ListSavedNetworksGlobal()
	found := false
	for _, n := range nets {
		if strings.EqualFold(n.Key, netKey) {
			found = true
			if n.Name != netName {
				t.Errorf("Expected network name %q, got %q", netName, n.Name)
			}
			if n.CreatorPK != creatorPK {
				t.Errorf("Expected creator PK %q, got %q", creatorPK, n.CreatorPK)
			}
			break
		}
	}
	if !found {
		t.Fatalf("Saved network %q was not found in ListSavedNetworksGlobal()", netKey)
	}

	// 3. Create a profile config referencing this network both as active and in saved_networks
	profPath := filepath.Join(tempBaseDir, "networks", models.BBS_NETWORK_TAG, "nostr_testuser.json")
	_ = os.MkdirAll(filepath.Dir(profPath), 0755)
	cfg := models.ProfileConfig{
		Nickname:   "testuser",
		NetworkKey: netKey,
		SavedNetworks: []models.SavedNetwork{
			{Name: netName, Key: netKey, CreatorPK: creatorPK},
		},
	}
	data, _ := json.MarshalIndent(cfg, "", "  ")
	if err := os.WriteFile(profPath, data, 0600); err != nil {
		t.Fatalf("Failed to write test profile: %v", err)
	}

	// 4. Save session pointing to this network
	SaveLastSession("testuser", netKey)
	_, n := GetLastSession()
	if n != netKey {
		t.Fatalf("Expected last session network to be %q, got %q", netKey, n)
	}

	// 5. Verify network directory exists on disk
	netDir := GetNetworkStorageDir(netKey)
	if _, err := os.Stat(netDir); os.IsNotExist(err) {
		t.Fatalf("Expected network directory %q to exist before removal", netDir)
	}

	// 6. Delete the network globally
	RemoveSavedNetworkGlobal(netKey)

	// 7. Verify network directory is deleted
	if _, err := os.Stat(netDir); !os.IsNotExist(err) {
		t.Errorf("Network directory %q should have been deleted, but still exists", netDir)
	}

	// 8. Verify network is NOT in ListSavedNetworksGlobal()
	netsAfter := ListSavedNetworksGlobal()
	for _, n := range netsAfter {
		if strings.EqualFold(n.Key, netKey) {
			t.Fatalf("Network %q still found in ListSavedNetworksGlobal() after removal!", netKey)
		}
	}

	// 9. Verify profile config had network removed from SavedNetworks and NetworkKey reset to BBS
	profData, err := os.ReadFile(profPath)
	if err != nil {
		t.Fatalf("Failed to read updated profile config: %v", err)
	}
	var updatedCfg models.ProfileConfig
	if err := json.Unmarshal(profData, &updatedCfg); err != nil {
		t.Fatalf("Failed to parse updated profile config: %v", err)
	}
	if updatedCfg.NetworkKey != models.BBS_NETWORK_TAG {
		t.Errorf("Expected ProfileConfig.NetworkKey to be reset to %s, got %s", models.BBS_NETWORK_TAG, updatedCfg.NetworkKey)
	}
	for _, sn := range updatedCfg.SavedNetworks {
		if strings.EqualFold(sn.Key, netKey) {
			t.Errorf("ProfileConfig.SavedNetworks still contains deleted network %q", netKey)
		}
	}

	// 10. Verify last_session.json was reset to default BBS network
	p2, n2 := GetLastSession()
	if p2 != "testuser" || n2 != models.BBS_NETWORK_TAG {
		t.Errorf("Expected last session to reset to ('testuser', %s), got (%q, %q)", models.BBS_NETWORK_TAG, p2, n2)
	}
}
