package storage

import (
	"testing"

	"nostr_bbs/pkg/models"
)

func TestVOQProfileAndLegitimateAreas(t *testing.T) {
	origChannel := models.BuildChannel
	models.BuildChannel = models.BuildChannelProd
	t.Cleanup(func() {
		models.BuildChannel = origChannel
	})

	if !models.IsDefaultNetwork(models.VOQNetworkKey) {
		t.Fatalf("expected VOQNetworkKey to be default network under prod channel")
	}
	if !models.IsEncryptedNetwork(models.VOQNetworkKey) {
		t.Fatalf("expected VOQNetworkKey to be encrypted network")
	}

	esAreas := models.DefaultEchoAreas("es")
	if len(esAreas) == 0 || esAreas[1] != "ES.VOQ.GENERAL" {
		t.Fatalf("expected ES.VOQ.GENERAL as default general area for es, got %v", esAreas)
	}

	langs := []string{"RU", "EN", "DE", "ES", "ZH", "PT", "FA"}
	for _, lang := range langs {
		for _, suffix := range []string{".VOQ.GENERAL", ".VOQ.MEET", ".VOQ.ANNOUNCE"} {
			area := lang + suffix
			if !IsLegitimateBBSArea(area, models.VOQNetworkKey, "") {
				t.Fatalf("expected %s to be a legitimate VOQ BBS area", area)
			}
		}
	}

	for _, area := range []string{
		"EN.VOQ.BUSINESS",
		"VOQ.SECRETS",
		"VOQ.DEADROP",
		"VOQ.OPSEC",
		"VOQ.VOX",
		"VOQ.NEWS",
		"VOQ.SUPPORT",
	} {
		if !IsLegitimateBBSArea(area, models.VOQNetworkKey, "") {
			t.Fatalf("expected %s to be a legitimate VOQ BBS area", area)
		}
	}

	t.Setenv("HOME", t.TempDir())
	t.Setenv("NOSTR_BBS_LANG", "es")
	ps, err := NewProfileStorageWithNetwork("testuser", models.VOQNetworkKey)
	if err != nil {
		t.Fatalf("NewProfileStorageWithNetwork failed: %v", err)
	}
	if ps.DB != nil {
		t.Cleanup(func() { _ = ps.DB.Close() })
	}

	areas := ps.LoadAreas()
	foundEsGeneral := false
	foundRuGeneral := false
	foundSecrets := false
	for _, a := range areas {
		if a == nil {
			continue
		}
		if a.Name == "ES.VOQ.GENERAL" {
			foundEsGeneral = true
		}
		if a.Name == "RU.VOQ.GENERAL" {
			foundRuGeneral = true
		}
		if a.Name == "VOQ.SECRETS" {
			foundSecrets = true
		}
	}
	if !foundEsGeneral {
		t.Fatalf("expected LoadAreas to seed ES.VOQ.GENERAL for lang=es")
	}
	if !foundRuGeneral {
		t.Fatalf("expected LoadAreas to seed RU.VOQ.GENERAL for lang=es")
	}
	if !foundSecrets {
		t.Fatalf("expected LoadAreas to seed VOQ.SECRETS")
	}

	// Verify SQLite migration of legacy V33X areas/messages to VOQ
	if ps.DB != nil {
		_, err := ps.DB.db.Exec(`INSERT INTO areas (network_key, name, description, moderator_pk, pinned_msg_id, created_at) VALUES (?, 'V33X.DEADROP', 'Legacy', '', '', 1)`, models.VOQNetworkKey)
		if err != nil {
			t.Fatalf("failed to seed legacy area row: %v", err)
		}
		_, err = ps.DB.db.Exec(`INSERT INTO messages (profile_name, id, area, from_nick, from_pk, subject, body, ts) VALUES ('testuser', 'legacy_msg_1', 'RU.V33X.GENERAL', 'alice', 'pk1', 'subj', 'body', 100)`)
		if err != nil {
			t.Fatalf("failed to seed legacy message row: %v", err)
		}
		if err := ps.DB.MigrateLegacyV33XToVOQ(models.VOQNetworkKey); err != nil {
			t.Fatalf("MigrateLegacyV33XToVOQ failed: %v", err)
		}
		var migratedArea string
		if err := ps.DB.db.QueryRow(`SELECT area FROM messages WHERE id = 'legacy_msg_1'`).Scan(&migratedArea); err != nil {
			t.Fatalf("failed to query migrated message: %v", err)
		}
		if migratedArea != "RU.VOQ.GENERAL" {
			t.Fatalf("expected migrated message area RU.VOQ.GENERAL, got %s", migratedArea)
		}
	}

	// Verify legacy test network hash aliases are recognized
	for _, legacyKey := range []string{
		models.BBS_NETWORK_TAG,
		"net_470b26ea7e06269d92328f3e9933ff5a",
		"net_75a33af2a1ebd00f",
		"Public Nostr BBS",
		"Nostr BBS Global",
	} {
		if !IsLegacyTestNetworkAlias(legacyKey, "") {
			t.Fatalf("expected %q to be recognized by IsLegacyTestNetworkAlias", legacyKey)
		}
	}
	if IsLegacyTestNetworkAlias(models.VOQNetworkKey, models.VOQNetworkName) {
		t.Fatalf("expected VOQ.BBS not to be treated as legacy test network alias")
	}
}
