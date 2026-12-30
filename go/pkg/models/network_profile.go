package models

import (
	"flag"
	"fmt"
	"strings"
)

const (
	// BuildChannelProd is the production user-facing build profile.
	BuildChannelProd = "prod"
	// BuildChannelTest is the developer/automated-test build profile.
	BuildChannelTest = "test"

	// VOQNetworkName is the display name of the production default network.
	VOQNetworkName = "VOQ.BBS"
	// VOQNetworkKey is the 64-hex encrypted network key for VOQ.BBS.
	VOQNetworkKey = "7a9c3e5f1b2d4a6c8e0f1a3b5c7d9e2f4a6b8c0d1e3f5a7b9c2d4e6f8a0b1c3d"

	// Legacy aliases kept for backwards compatibility in tests and callers.
	V33RLEVOXNetworkName = VOQNetworkName
	V33RLEVOXNetworkKey  = VOQNetworkKey

	// TestNetworkName is the display name of the legacy test network.
	TestNetworkName = "NOSTR.BBS"
	// TestDefaultArea is the legacy default conference in test builds.
	TestDefaultArea = "NOSTR.GENERAL"
)

// BuildChannel may be overridden at link time via:
// -ldflags "-X nostr_bbs/pkg/models.BuildChannel=prod" (or "test").
// When unset, `go test` runs default to "test" and normal builds default to "prod".
var BuildChannel = ""

// SelfUpdaterEnabled may be overridden at link time via:
// -ldflags "-X nostr_bbs/pkg/models.SelfUpdaterEnabled=false" (for store-managed builds such as F-Droid).
// When unset or anything other than "false"/"0"/"no", binary self-updating is enabled.
var SelfUpdaterEnabled = "true"

// SupportedLanguages lists all UI locales supported by the clients.
var SupportedLanguages = []string{"en", "de", "es", "pt", "zh", "fa", "ru"}

// VOQStaticAreas lists non-language-specific and seeded default areas in VOQ.BBS.
var VOQStaticAreas = []string{
	"NETMAIL",
	"EN.VOQ.GENERAL",
	"DE.VOQ.GENERAL",
	"ES.VOQ.GENERAL",
	"PT.VOQ.GENERAL",
	"ZH.VOQ.GENERAL",
	"FA.VOQ.GENERAL",
	"RU.VOQ.GENERAL",
	"EN.VOQ.MEET",
	"ES.VOQ.MEET",
	"ZH.VOQ.MEET",
	"RU.VOQ.MEET",
	"EN.VOQ.ANNOUNCE",
	"DE.VOQ.ANNOUNCE",
	"ES.VOQ.ANNOUNCE",
	"PT.VOQ.ANNOUNCE",
	"ZH.VOQ.ANNOUNCE",
	"FA.VOQ.ANNOUNCE",
	"RU.VOQ.ANNOUNCE",
	"EN.VOQ.BUSINESS",
	"VOQ.SECRETS",
	"VOQ.DEADROP",
	"VOQ.OPSEC",
	"VOQ.VOX",
	"VOQ.NEWS",
	"VOQ.SUPPORT",
}

// EffectiveBuildChannel returns the active build channel ("prod" or "test").
func EffectiveBuildChannel() string {
	ch := strings.ToLower(strings.TrimSpace(BuildChannel))
	if ch == BuildChannelTest || ch == "dev" || ch == "devtest" {
		return BuildChannelTest
	}
	if ch == BuildChannelProd {
		return BuildChannelProd
	}
	if flag.Lookup("test.v") != nil {
		return BuildChannelTest
	}
	return BuildChannelProd
}

// IsTestChannel reports whether the binary is running under the test profile.
func IsTestChannel() bool {
	return EffectiveBuildChannel() == BuildChannelTest
}

// IsSelfUpdaterEnabled reports whether in-app binary self-updating is enabled for this build.
func IsSelfUpdaterEnabled() bool {
	v := strings.ToLower(strings.TrimSpace(SelfUpdaterEnabled))
	return v != "false" && v != "0" && v != "no"
}

// DefaultNetworkKey returns the default network key for the active build profile.
func DefaultNetworkKey() string {
	if IsTestChannel() {
		return BBS_NETWORK_TAG
	}
	return VOQNetworkKey
}

// DefaultNetworkName returns the human-readable default network name for the active build profile.
func DefaultNetworkName() string {
	if IsTestChannel() {
		return TestNetworkName
	}
	return VOQNetworkName
}

// IsDefaultNetwork reports whether key refers to the active build's default BBS network.
func IsDefaultNetwork(key string) bool {
	k := strings.TrimSpace(key)
	if k == "" || strings.EqualFold(k, "default") {
		return true
	}
	if IsTestChannel() {
		return strings.EqualFold(k, BBS_NETWORK_TAG) ||
			strings.EqualFold(k, TestNetworkName) ||
			strings.EqualFold(k, "nostr_bbs") ||
			strings.EqualFold(k, "Public Nostr BBS") ||
			strings.EqualFold(k, "Nostr BBS Global") ||
			strings.EqualFold(k, "Nostr BBS") ||
			strings.EqualFold(k, "nostr_public.onion")
	}
	return strings.EqualFold(k, VOQNetworkKey) ||
		strings.EqualFold(k, VOQNetworkName) ||
		strings.EqualFold(k, "voq") ||
		strings.EqualFold(k, "V33RLEVOX.BBS") ||
		strings.EqualFold(k, "v33rlevox")
}

// IsEncryptedNetwork reports whether relay traffic for key uses secret-network symmetric encryption.
// VOQ.BBS uses a 64-hex key and therefore encrypts relay traffic just like secret networks,
// whereas legacy NOSTR.BBS (nostr_bbs_network_v1) is unencrypted.
func IsEncryptedNetwork(key string) bool {
	k := strings.TrimSpace(key)
	if k == "" || strings.EqualFold(k, BBS_NETWORK_TAG) {
		return false
	}
	if IsTestChannel() && IsDefaultNetwork(k) {
		return false
	}
	return true
}

// NormalizeLangCode normalizes a locale string (e.g. "ru-RU", "zh_CN") to one of the 7 supported
// 2-letter codes, falling back to "en" if unrecognized.
func NormalizeLangCode(lang string) string {
	l := strings.ToLower(strings.TrimSpace(lang))
	if idx := strings.IndexAny(l, "-_."); idx != -1 {
		l = l[:idx]
	}
	for _, sup := range SupportedLanguages {
		if l == sup {
			return sup
		}
	}
	return "en"
}

// MapLegacyAreaName maps legacy V33X conference names (e.g. "RU.V33X.GENERAL", "V33X.SECRETS")
// to their VOQ equivalents ("RU.VOQ.GENERAL", "VOQ.SECRETS"). Non-V33X names are returned unchanged.
func MapLegacyAreaName(name string) string {
	trimmed := strings.TrimSpace(name)
	upper := strings.ToUpper(trimmed)
	if strings.HasPrefix(upper, "V33X.") {
		return "VOQ." + upper[len("V33X."):]
	}
	if strings.Contains(upper, ".V33X.") {
		return strings.Replace(upper, ".V33X.", ".VOQ.", 1)
	}
	return trimmed
}

// DefaultGeneralArea returns the default general conference for the active build profile and UI language.
func DefaultGeneralArea(lang string) string {
	if IsTestChannel() {
		return TestDefaultArea
	}
	code := strings.ToUpper(NormalizeLangCode(lang))
	return fmt.Sprintf("%s.VOQ.GENERAL", code)
}

// DefaultEchoAreas returns the ordered, deduplicated initial conference list for the active build profile.
func DefaultEchoAreas(lang string) []string {
	if IsTestChannel() {
		out := make([]string, len(DEFAULT_ECHOAREAS))
		copy(out, DEFAULT_ECHOAREAS)
		return out
	}
	code := strings.ToUpper(NormalizeLangCode(lang))
	langGeneral := fmt.Sprintf("%s.VOQ.GENERAL", code)
	langMeet := fmt.Sprintf("%s.VOQ.MEET", code)
	langAnnounce := fmt.Sprintf("%s.VOQ.ANNOUNCE", code)

	ordered := make([]string, 0, 4+len(VOQStaticAreas))
	ordered = append(ordered, "NETMAIL", langGeneral, langMeet, langAnnounce)
	ordered = append(ordered, VOQStaticAreas...)

	seen := make(map[string]bool, len(ordered))
	res := make([]string, 0, len(ordered))
	for _, a := range ordered {
		if !seen[a] {
			seen[a] = true
			res = append(res, a)
		}
	}
	return res
}

// IsVOQAllowedArea reports whether name is one of the built-in VOQ.BBS conferences
// (including all 7 <LANG>.VOQ.GENERAL, <LANG>.VOQ.MEET, and <LANG>.VOQ.ANNOUNCE areas).
func IsVOQAllowedArea(name string) bool {
	upper := strings.ToUpper(strings.TrimSpace(name))
	for _, a := range VOQStaticAreas {
		if upper == a {
			return true
		}
	}
	for _, lang := range SupportedLanguages {
		code := strings.ToUpper(lang)
		if upper == fmt.Sprintf("%s.VOQ.GENERAL", code) ||
			upper == fmt.Sprintf("%s.VOQ.MEET", code) ||
			upper == fmt.Sprintf("%s.VOQ.ANNOUNCE", code) {
			return true
		}
	}
	return false
}

// IsV33XAllowedArea is a legacy wrapper that accepts both VOQ and legacy V33X conference names.
func IsV33XAllowedArea(name string) bool {
	return IsVOQAllowedArea(MapLegacyAreaName(name))
}

// EchoAreaLanguagePriority returns (group, sub) sort keys so that NETMAIL comes first,
// followed by conferences matching the active UI language (<LANG>.*), then language-neutral
// conferences (e.g. VOQ.SECRETS), and finally conferences of other languages.
func EchoAreaLanguagePriority(name, lang string) (int, int) {
	upper := strings.ToUpper(strings.TrimSpace(name))
	if upper == "NETMAIL" {
		return 0, 0
	}
	target := strings.ToUpper(NormalizeLangCode(lang))
	if strings.HasPrefix(upper, target+".") {
		if upper == target+".VOQ.GENERAL" || upper == target+".V33X.GENERAL" {
			return 1, 0
		}
		if upper == target+".VOQ.MEET" || upper == target+".V33X.MEET" {
			return 1, 1
		}
		if upper == target+".VOQ.ANNOUNCE" || upper == target+".V33X.ANNOUNCE" {
			return 1, 2
		}
		return 1, 3
	}
	for _, code := range SupportedLanguages {
		prefix := strings.ToUpper(code) + "."
		if strings.HasPrefix(upper, prefix) {
			return 3, 0
		}
	}
	return 2, 0
}

// SortEchoAreasByLanguage returns a stably sorted copy of areas with conferences matching lang on top.
func SortEchoAreasByLanguage(areas []*EchoArea, lang string) []*EchoArea {
	if len(areas) <= 1 {
		out := make([]*EchoArea, len(areas))
		copy(out, areas)
		return out
	}
	type indexedArea struct {
		area  *EchoArea
		group int
		sub   int
		idx   int
	}
	items := make([]indexedArea, len(areas))
	for i, a := range areas {
		name := ""
		if a != nil {
			name = a.Name
		}
		g, s := EchoAreaLanguagePriority(name, lang)
		items[i] = indexedArea{area: a, group: g, sub: s, idx: i}
	}
	for i := 1; i < len(items); i++ {
		cur := items[i]
		j := i - 1
		for j >= 0 && (items[j].group > cur.group || (items[j].group == cur.group && items[j].sub > cur.sub)) {
			items[j+1] = items[j]
			j--
		}
		items[j+1] = cur
	}
	out := make([]*EchoArea, len(items))
	for i, it := range items {
		out[i] = it.area
	}
	return out
}

