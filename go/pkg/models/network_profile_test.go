package models

import (
	"testing"
)

func TestBuildProfilesProdAndTest(t *testing.T) {
	orig := BuildChannel
	defer func() { BuildChannel = orig }()

	// 1. Under go test with empty BuildChannel, profile defaults to test
	BuildChannel = ""
	if !IsTestChannel() {
		t.Fatalf("Expected go test to default to test channel")
	}
	if DefaultNetworkName() != "NOSTR.BBS" || DefaultNetworkKey() != BBS_NETWORK_TAG {
		t.Fatalf("Unexpected test defaults: name=%s key=%s", DefaultNetworkName(), DefaultNetworkKey())
	}
	if IsEncryptedNetwork(BBS_NETWORK_TAG) {
		t.Fatalf("Expected NOSTR.BBS to be unencrypted")
	}

	// 2. Explicit prod profile
	BuildChannel = BuildChannelProd
	if IsTestChannel() {
		t.Fatalf("Expected prod channel when BuildChannel=prod")
	}
	if DefaultNetworkName() != "VOQ.BBS" {
		t.Fatalf("Expected VOQ.BBS, got %s", DefaultNetworkName())
	}
	if DefaultNetworkKey() != VOQNetworkKey || len(DefaultNetworkKey()) != 64 {
		t.Fatalf("Expected 64-hex VOQ key, got %s", DefaultNetworkKey())
	}
	if !IsDefaultNetwork(VOQNetworkKey) || !IsDefaultNetwork("VOQ.BBS") || !IsDefaultNetwork("voq") || !IsDefaultNetwork("V33RLEVOX.BBS") || !IsDefaultNetwork("v33rlevox") || !IsDefaultNetwork("") {
		t.Fatalf("Expected IsDefaultNetwork to match VOQ.BBS and legacy V33RLEVOX.BBS aliases")
	}
	if !IsEncryptedNetwork(DefaultNetworkKey()) {
		t.Fatalf("Expected VOQ.BBS to use encrypted network transport")
	}
}

func TestLanguageLinkedDefaultAreas(t *testing.T) {
	orig := BuildChannel
	defer func() { BuildChannel = orig }()

	BuildChannel = BuildChannelProd
	cases := map[string]string{
		"ru":    "RU.VOQ.GENERAL",
		"ru-RU": "RU.VOQ.GENERAL",
		"en":    "EN.VOQ.GENERAL",
		"de":    "DE.VOQ.GENERAL",
		"es":    "ES.VOQ.GENERAL",
		"zh":    "ZH.VOQ.GENERAL",
		"zh_CN": "ZH.VOQ.GENERAL",
		"pt":    "PT.VOQ.GENERAL",
		"fa":    "FA.VOQ.GENERAL",
		"fr":    "EN.VOQ.GENERAL",
		"":      "EN.VOQ.GENERAL",
	}
	for lang, want := range cases {
		if got := DefaultGeneralArea(lang); got != want {
			t.Fatalf("DefaultGeneralArea(%q) = %q, want %q", lang, got, want)
		}
	}

	areas := DefaultEchoAreas("es")
	if len(areas) < 2 || areas[0] != "NETMAIL" || areas[1] != "ES.VOQ.GENERAL" {
		t.Fatalf("Unexpected first areas for es: %+v", areas)
	}
	seen := map[string]bool{}
	for _, a := range areas {
		if seen[a] {
			t.Fatalf("Duplicate area %s in DefaultEchoAreas", a)
		}
		seen[a] = true
		if !IsVOQAllowedArea(a) {
			t.Fatalf("Expected %s to be allowed in VOQ", a)
		}
	}
	for _, required := range []string{"EN.VOQ.BUSINESS", "VOQ.SECRETS", "VOQ.DEADROP", "VOQ.OPSEC", "VOQ.VOX", "RU.VOQ.MEET", "ZH.VOQ.MEET", "RU.VOQ.GENERAL", "EN.VOQ.GENERAL", "DE.VOQ.GENERAL", "ES.VOQ.GENERAL", "ZH.VOQ.GENERAL", "PT.VOQ.GENERAL", "FA.VOQ.GENERAL"} {
		if !seen[required] {
			t.Fatalf("Missing required VOQ area %s in %+v", required, areas)
		}
	}

	enAreas := DefaultEchoAreas("en")
	if len(enAreas) < 2 || enAreas[0] != "NETMAIL" || enAreas[1] != "EN.VOQ.GENERAL" {
		t.Fatalf("Unexpected first areas for en: %+v", enAreas)
	}
	enSeen := map[string]bool{}
	for _, a := range enAreas {
		if enSeen[a] {
			t.Fatalf("Duplicate area %s in DefaultEchoAreas(\"en\")", a)
		}
		enSeen[a] = true
	}
	for _, lang := range []string{"RU", "EN", "DE", "ES", "ZH", "PT", "FA"} {
		if !enSeen[lang+".VOQ.GENERAL"] {
			t.Fatalf("Expected DefaultEchoAreas(\"en\") to include %s.VOQ.GENERAL", lang)
		}
		if !enSeen[lang+".VOQ.ANNOUNCE"] {
			t.Fatalf("Expected DefaultEchoAreas(\"en\") to include %s.VOQ.ANNOUNCE", lang)
		}
	}
}

func TestMapLegacyAreaName(t *testing.T) {
	cases := map[string]string{
		"RU.V33X.GENERAL": "RU.VOQ.GENERAL",
		"es.v33x.meet":    "ES.VOQ.MEET",
		"V33X.SECRETS":    "VOQ.SECRETS",
		"v33x.opsec":      "VOQ.OPSEC",
		"NETMAIL":         "NETMAIL",
		"RU.VOQ.GENERAL":  "RU.VOQ.GENERAL",
		"MY.CUSTOM.AREA":  "MY.CUSTOM.AREA",
	}
	for in, want := range cases {
		if got := MapLegacyAreaName(in); got != want {
			t.Fatalf("MapLegacyAreaName(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestSortEchoAreasByLanguage(t *testing.T) {
	input := []*EchoArea{
		{Name: "EN.VOQ.BUSINESS"},
		{Name: "VOQ.SECRETS"},
		{Name: "RU.VOQ.MEET"},
		{Name: "ES.VOQ.ANNOUNCE"},
		{Name: "ES.VOQ.MEET"},
		{Name: "NETMAIL"},
		{Name: "ES.VOQ.GENERAL"},
		{Name: "RU.VOQ.GENERAL"},
	}

	sortedES := SortEchoAreasByLanguage(input, "es")
	gotES := make([]string, len(sortedES))
	for i, a := range sortedES {
		gotES[i] = a.Name
	}
	wantES := []string{
		"NETMAIL",
		"ES.VOQ.GENERAL",
		"ES.VOQ.MEET",
		"ES.VOQ.ANNOUNCE",
		"VOQ.SECRETS",
		"EN.VOQ.BUSINESS",
		"RU.VOQ.MEET",
		"RU.VOQ.GENERAL",
	}
	for i := range wantES {
		if gotES[i] != wantES[i] {
			t.Fatalf("es sort mismatch at %d: got %v, want %v", i, gotES, wantES)
		}
	}

	sortedRU := SortEchoAreasByLanguage(input, "ru")
	if sortedRU[0].Name != "NETMAIL" || sortedRU[1].Name != "RU.VOQ.GENERAL" || sortedRU[2].Name != "RU.VOQ.MEET" {
		t.Fatalf("ru sort top mismatch: got %s, %s, %s", sortedRU[0].Name, sortedRU[1].Name, sortedRU[2].Name)
	}
}
