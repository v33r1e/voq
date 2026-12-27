package models

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"strings"
)

const (
	// DeepLinkScheme is the canonical OS-registered URI scheme for VOQ.
	DeepLinkScheme = "voq"

	// DeepLinkTypeUser opens a user profile / direct chat confirmation or existing DM.
	DeepLinkTypeUser = "user"
	// DeepLinkTypeEcho opens an echo conference.
	DeepLinkTypeEcho = "echo"
	// DeepLinkTypePost opens a specific post/thread inside an echo conference.
	DeepLinkTypePost = "post"
	// DeepLinkTypeSecretNet represents a secret network invite (DM/local QR only; never web-wrapped).
	DeepLinkTypeSecretNet = "secret-net"

	// networkFingerprintDomain separates network ID hashes from raw network keys.
	networkFingerprintDomain = "voq-net-id:"
	// NetworkFingerprintHexLen is the number of lowercase hex characters in net=<hash>.
	NetworkFingerprintHexLen = 16

	// DefaultDeepLinkWebBaseURL is the built-in HTTPS web-bridge URL for VOQ deep links & downloads.
	// Clients overwrite the active URL when a verified Kind 30099 manifest provides a new deeplink_web_url.
	DefaultDeepLinkWebBaseURL = "https://v33r1e.github.io/voq"
)

// DeepLink represents a parsed, validated VOQ deep-link action.
type DeepLink struct {
	Type        string `json:"type"`                   // "user", "echo", "post", "secret-net"
	PubKeyHex   string `json:"pubkey_hex,omitempty"`   // 64-hex pubkey for "user"
	Npub        string `json:"npub,omitempty"`         // bech32 npub1... for "user"
	NameHint    string `json:"name_hint,omitempty"`    // untrusted display hint for "user"
	Area        string `json:"area,omitempty"`         // echo conference name for "echo" / "post"
	EventID     string `json:"event_id,omitempty"`     // 64-hex event ID for "post"
	NetHash     string `json:"net_hash,omitempty"`     // 16-hex secret network fingerprint (empty for public VOQ.BBS)
	SecretName  string `json:"secret_name,omitempty"`  // for "secret-net" only
	SecretKey   string `json:"secret_key,omitempty"`   // for "secret-net" only
	Canonical   string `json:"canonical"`              // canonical voq://... URI
	SourceIsWeb bool   `json:"source_is_web,omitempty"`
}

// ComputeNetworkFingerprint returns a non-reversible 16-hex identifier for a secret network key.
// For empty or default public network keys, it returns "".
func ComputeNetworkFingerprint(networkKey string) string {
	clean := strings.TrimSpace(networkKey)
	if clean == "" || IsDefaultNetwork(clean) || strings.EqualFold(clean, BBS_NETWORK_TAG) || strings.EqualFold(clean, VOQNetworkKey) {
		return ""
	}
	sum := sha256.Sum256([]byte(networkFingerprintDomain + clean))
	return hex.EncodeToString(sum[:])[:NetworkFingerprintHexLen]
}

// IsValidNetworkFingerprint checks whether s is a valid 16-char lowercase/uppercase hex fingerprint.
func IsValidNetworkFingerprint(s string) bool {
	clean := strings.TrimSpace(s)
	if len(clean) != NetworkFingerprintHexLen {
		return false
	}
	_, err := hex.DecodeString(clean)
	return err == nil
}

// NormalizeDeepLinkWebBaseURL validates and normalizes an https:// web-bridge base URL (no trailing slash).
func NormalizeDeepLinkWebBaseURL(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", errors.New("empty deep-link web base URL")
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return "", fmt.Errorf("invalid deep-link web base URL: %w", err)
	}
	if !strings.EqualFold(u.Scheme, "https") {
		return "", fmt.Errorf("deep-link web base URL must use https://: %s", trimmed)
	}
	if strings.TrimSpace(u.Host) == "" {
		return "", fmt.Errorf("deep-link web base URL missing host: %s", trimmed)
	}
	u.Scheme = "https"
	u.RawQuery = ""
	u.Fragment = ""
	u.Path = strings.TrimRight(u.Path, "/")
	return strings.TrimRight(u.String(), "/"), nil
}

// BuildUserDeepLink builds a canonical voq://user/<npub>[?name=<hint>] URI.
// Accepts either an npub1... string or a 64-char hex pubkey.
func BuildUserDeepLink(pubKeyOrNpub, nameHint string) (string, error) {
	hexPK, npub, err := normalizeUserPubKey(pubKeyOrNpub)
	if err != nil {
		return "", err
	}
	_ = hexPK
	u := url.URL{
		Scheme: DeepLinkScheme,
		Host:   DeepLinkTypeUser,
		Path:   "/" + npub,
	}
	if hint := strings.TrimSpace(nameHint); hint != "" {
		q := u.Query()
		q.Set("name", hint)
		u.RawQuery = q.Encode()
	}
	return u.String(), nil
}

// BuildEchoDeepLink builds a canonical voq://echo/<AREA>[?net=<net_hash>] URI.
// If networkKey is a secret network key, only its non-reversible net_hash is included.
func BuildEchoDeepLink(area, networkKey string) (string, error) {
	cleanArea := sanitizeDeepLinkArea(area)
	if cleanArea == "" {
		return "", errors.New("echo conference name is required")
	}
	u := url.URL{
		Scheme: DeepLinkScheme,
		Host:   DeepLinkTypeEcho,
		Path:   "/" + cleanArea,
	}
	if netHash := ComputeNetworkFingerprint(networkKey); netHash != "" {
		q := u.Query()
		q.Set("net", netHash)
		u.RawQuery = q.Encode()
	}
	return u.String(), nil
}

// BuildPostDeepLink builds a canonical voq://post/<event_id>[?area=<AREA>&net=<net_hash>] URI.
// If networkKey is a secret network key, only its non-reversible net_hash is included.
func BuildPostDeepLink(eventID, area, networkKey string) (string, error) {
	cleanID := strings.ToLower(strings.TrimSpace(eventID))
	if !isValidHex64(cleanID) {
		return "", errors.New("invalid post event_id (expected 64-char hex)")
	}
	u := url.URL{
		Scheme: DeepLinkScheme,
		Host:   DeepLinkTypePost,
		Path:   "/" + cleanID,
	}
	q := u.Query()
	if cleanArea := sanitizeDeepLinkArea(area); cleanArea != "" {
		q.Set("area", cleanArea)
	}
	if netHash := ComputeNetworkFingerprint(networkKey); netHash != "" {
		q.Set("net", netHash)
	}
	u.RawQuery = q.Encode()
	return u.String(), nil
}

// BuildDeepLinkWebURL wraps a public canonical voq:// URI into a zero-infra Nsite HTTPS link
// using the #fragment so the gateway never observes the target path.
// Strictly refuses voq://secret-net (and legacy ngold://secret-net) links.
func BuildDeepLinkWebURL(voqURI, webBaseURL string) (string, error) {
	if ContainsSecretNetworkInvite(voqURI) {
		return "", errors.New("secret network invite links cannot be wrapped in web-bridge URLs")
	}
	dl, err := ParseDeepLink(voqURI)
	if err != nil {
		return "", err
	}
	if dl.Type != DeepLinkTypeUser && dl.Type != DeepLinkTypeEcho && dl.Type != DeepLinkTypePost {
		return "", fmt.Errorf("deep-link type %q cannot be wrapped in a web-bridge URL", dl.Type)
	}
	if dl.NetHash != "" {
		return "", errors.New("secret network echo/post links cannot be wrapped in web-bridge URLs")
	}
	base := strings.TrimSpace(webBaseURL)
	if base == "" {
		base = DefaultDeepLinkWebBaseURL
	}
	normBase, err := NormalizeDeepLinkWebBaseURL(base)
	if err != nil {
		return "", err
	}
	fragment := strings.TrimPrefix(dl.Canonical, DeepLinkScheme+"://")
	return normBase + "/#" + fragment, nil
}

// BuildSecretShareText formats a safe share text for content from a secret network:
// an optional short excerpt of the message text followed by the plain VOQ download page URL
// with NO #fragment redirect, NO voq:// deep link, and NO secret network identifiers.
func BuildSecretShareText(subject, body, downloadBaseURL string) string {
	base := strings.TrimSpace(downloadBaseURL)
	if base == "" {
		base = DefaultDeepLinkWebBaseURL
	}
	normBase, err := NormalizeDeepLinkWebBaseURL(base)
	if err != nil || normBase == "" {
		normBase = DefaultDeepLinkWebBaseURL
	}

	cleanBody := strings.ReplaceAll(body, "\r\n", "\n")
	for _, sep := range []string{"\n... ", "\n--- ", "\n * Origin:"} {
		if idx := strings.Index(cleanBody, sep); idx >= 0 {
			cleanBody = cleanBody[:idx]
		}
	}
	cleanBody = strings.TrimSpace(cleanBody)
	if runes := []rune(cleanBody); len(runes) > 200 {
		cleanBody = strings.TrimSpace(string(runes[:197])) + "…"
	}

	cleanSubj := strings.TrimSpace(subject)
	if strings.EqualFold(cleanSubj, "No subject") || strings.EqualFold(cleanSubj, "(No subject)") {
		cleanSubj = ""
	}

	var parts []string
	if cleanSubj != "" {
		parts = append(parts, cleanSubj)
	}
	if cleanBody != "" {
		parts = append(parts, cleanBody)
	}
	if len(parts) == 0 {
		return normBase
	}
	return strings.Join(parts, "\n") + "\n\n" + normBase
}

// ContainsSecretNetworkDeepLink reports whether text contains a voq://echo or voq://post
// deep link targeting a secret network (?net=<hash>).
func ContainsSecretNetworkDeepLink(text string) bool {
	lower := strings.ToLower(text)
	for _, pfx := range []string{"voq://echo/", "voq://post/"} {
		idx := 0
		for {
			pos := strings.Index(lower[idx:], pfx)
			if pos < 0 {
				break
			}
			start := idx + pos
			end := start
			for end < len(lower) && !strings.ContainsRune(" \t\r\n<>\"'()[]{}", rune(lower[end])) {
				end++
			}
			tok := lower[start:end]
			if strings.Contains(tok, "?net=") || strings.Contains(tok, "&net=") {
				return true
			}
			idx = end
		}
	}
	return false
}

// ParseDeepLink parses a voq:// URI, any Nsite HTTPS web-bridge URL carrying a valid
// #(user|echo|post)/... fragment, or legacy in-app voq:/ngold:/nostr: user links.
// No historical gateway list is needed because web-bridge links are self-describing via #fragment.
func ParseDeepLink(raw string) (*DeepLink, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, errors.New("empty deep link")
	}

	// 1. Check if this is an HTTPS Nsite web-bridge link with a #fragment payload.
	if strings.HasPrefix(strings.ToLower(trimmed), "https://") {
		u, err := url.Parse(trimmed)
		if err != nil || strings.TrimSpace(u.Host) == "" {
			return nil, fmt.Errorf("invalid web deep link: %v", err)
		}
		frag := strings.TrimSpace(strings.TrimPrefix(u.Fragment, "/"))
		if frag == "" {
			return nil, errors.New("web deep link missing #fragment payload")
		}
		lowerFrag := strings.ToLower(frag)
		if strings.HasPrefix(lowerFrag, "secret-net") || ContainsSecretNetworkInvite(frag) {
			return nil, errors.New("secret-net links are not permitted in web-bridge URLs")
		}
		if !strings.HasPrefix(lowerFrag, "user/") && !strings.HasPrefix(lowerFrag, "echo/") && !strings.HasPrefix(lowerFrag, "post/") {
			return nil, errors.New("unsupported web deep-link fragment")
		}
		dl, err := parseVoqDeepLink(DeepLinkScheme + "://" + frag)
		if err != nil {
			return nil, err
		}
		if dl.Type == DeepLinkTypeSecretNet || dl.NetHash != "" {
			return nil, errors.New("secret network links are not permitted in web-bridge URLs")
		}
		dl.SourceIsWeb = true
		return dl, nil
	}

	// 2. Secret network invite URI (voq://secret-net or legacy ngold://secret-net).
	if ContainsSecretNetworkInvite(trimmed) {
		inv, err := ParseSecretNetworkInviteURI(trimmed)
		if err != nil {
			return nil, err
		}
		return &DeepLink{
			Type:       DeepLinkTypeSecretNet,
			SecretName: inv.Name,
			SecretKey:  inv.Key,
			Canonical:  inv.URI,
		}, nil
	}

	// 3. Canonical voq://... URI.
	lower := strings.ToLower(trimmed)
	if strings.HasPrefix(lower, DeepLinkScheme+"://") {
		return parseVoqDeepLink(trimmed)
	}

	// 4. Backward-compatible in-app/QR forms: voq:<npub>, ngold:<npub>, nostr:<npub>, voq://contact:<npub>.
	for _, pfx := range []string{"voq:contact:", "voq:", "ngold://contact:", "ngold:contact:", "ngold://", "ngold:", "nostr://", "nostr:", "web+nostr://", "web+nostr:"} {
		if strings.HasPrefix(lower, pfx) {
			rest := strings.TrimSpace(trimmed[len(pfx):])
			var nameHint string
			if qIdx := strings.Index(rest, "?"); qIdx != -1 {
				if vals, err := url.ParseQuery(rest[qIdx+1:]); err == nil {
					nameHint = strings.TrimSpace(vals.Get("name"))
					if nameHint == "" {
						nameHint = strings.TrimSpace(vals.Get("nick"))
					}
				}
				rest = strings.TrimSpace(rest[:qIdx])
			}
			hexPK, npub, err := normalizeUserPubKey(rest)
			if err != nil {
				return nil, fmt.Errorf("unsupported deep link: %w", err)
			}
			canonical, _ := BuildUserDeepLink(npub, nameHint)
			return &DeepLink{
				Type:      DeepLinkTypeUser,
				PubKeyHex: hexPK,
				Npub:      npub,
				NameHint:  nameHint,
				Canonical: canonical,
			}, nil
		}
	}

	return nil, fmt.Errorf("unsupported deep-link scheme: %s", trimmed)
}

func parseVoqDeepLink(raw string) (*DeepLink, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return nil, fmt.Errorf("invalid voq URI: %w", err)
	}
	if !strings.EqualFold(u.Scheme, DeepLinkScheme) {
		return nil, fmt.Errorf("expected %s:// scheme", DeepLinkScheme)
	}

	host := strings.ToLower(strings.TrimSpace(u.Host))
	pathVal := strings.Trim(strings.TrimSpace(u.Path), "/")
	q := u.Query()
	// Explicitly strip untrusted relay overrides so they are never used.
	q.Del("relay")
	q.Del("relays")

	// Support legacy QR style voq://contact:<npub> or voq://<npub1...>
	if strings.HasPrefix(host, "contact:") {
		candidate := strings.TrimPrefix(u.Host, "contact:")
		if candidate == "" {
			candidate = pathVal
		}
		return buildParsedUserDeepLink(candidate, firstNonEmpty(q.Get("name"), q.Get("nick")))
	}
	if strings.HasPrefix(host, "npub1") || isValidHex64(host) {
		return buildParsedUserDeepLink(host, firstNonEmpty(q.Get("name"), q.Get("nick")))
	}

	switch host {
	case DeepLinkTypeUser:
		if pathVal == "" {
			return nil, errors.New("voq://user link missing npub or pubkey")
		}
		return buildParsedUserDeepLink(pathVal, firstNonEmpty(q.Get("name"), q.Get("nick")))

	case DeepLinkTypeEcho:
		area := sanitizeDeepLinkArea(pathVal)
		if area == "" {
			return nil, errors.New("voq://echo link missing conference area")
		}
		netHash, err := parseOptionalNetHash(q.Get("net"))
		if err != nil {
			return nil, err
		}
		canonical := buildCanonicalEchoWithHash(area, netHash)
		return &DeepLink{
			Type:      DeepLinkTypeEcho,
			Area:      area,
			NetHash:   netHash,
			Canonical: canonical,
		}, nil

	case DeepLinkTypePost:
		eventID := strings.ToLower(pathVal)
		if !isValidHex64(eventID) {
			return nil, errors.New("voq://post link requires a valid 64-char hex event_id")
		}
		area := sanitizeDeepLinkArea(q.Get("area"))
		netHash, err := parseOptionalNetHash(q.Get("net"))
		if err != nil {
			return nil, err
		}
		canonical := buildCanonicalPostWithHash(eventID, area, netHash)
		return &DeepLink{
			Type:      DeepLinkTypePost,
			EventID:   eventID,
			Area:      area,
			NetHash:   netHash,
			Canonical: canonical,
		}, nil

	default:
		return nil, fmt.Errorf("unsupported voq:// deep-link type %q", host)
	}
}

func buildParsedUserDeepLink(pubKeyOrNpub, nameHint string) (*DeepLink, error) {
	hexPK, npub, err := normalizeUserPubKey(pubKeyOrNpub)
	if err != nil {
		return nil, err
	}
	cleanHint := strings.TrimSpace(nameHint)
	canonical, err := BuildUserDeepLink(npub, cleanHint)
	if err != nil {
		return nil, err
	}
	return &DeepLink{
		Type:      DeepLinkTypeUser,
		PubKeyHex: hexPK,
		Npub:      npub,
		NameHint:  cleanHint,
		Canonical: canonical,
	}, nil
}

func buildCanonicalEchoWithHash(area, netHash string) string {
	u := url.URL{
		Scheme: DeepLinkScheme,
		Host:   DeepLinkTypeEcho,
		Path:   "/" + area,
	}
	if netHash != "" {
		q := u.Query()
		q.Set("net", netHash)
		u.RawQuery = q.Encode()
	}
	return u.String()
}

func buildCanonicalPostWithHash(eventID, area, netHash string) string {
	u := url.URL{
		Scheme: DeepLinkScheme,
		Host:   DeepLinkTypePost,
		Path:   "/" + eventID,
	}
	q := u.Query()
	if area != "" {
		q.Set("area", area)
	}
	if netHash != "" {
		q.Set("net", netHash)
	}
	u.RawQuery = q.Encode()
	return u.String()
}

func parseOptionalNetHash(raw string) (string, error) {
	clean := strings.ToLower(strings.TrimSpace(raw))
	if clean == "" {
		return "", nil
	}
	if !IsValidNetworkFingerprint(clean) {
		return "", fmt.Errorf("invalid net fingerprint (expected %d hex chars)", NetworkFingerprintHexLen)
	}
	return clean, nil
}

func sanitizeDeepLinkArea(area string) string {
	clean := strings.TrimSpace(area)
	if clean == "" {
		return ""
	}
	// Reject path separators or control chars.
	if strings.ContainsAny(clean, "/\\?#\r\n\t ") {
		return ""
	}
	return clean
}

func isValidHex64(s string) bool {
	if len(s) != 64 {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
}

func firstNonEmpty(a, b string) string {
	if strings.TrimSpace(a) != "" {
		return strings.TrimSpace(a)
	}
	return strings.TrimSpace(b)
}

// --- Pure stdlib Bech32 npub1 <-> 64-hex conversion (avoids pkg/crypto import cycle) ---

const bech32Charset = "qpzry9x8gf2tvdw0s3jn54khce6mua7l"

var bech32Gen = [5]uint32{0x3b6a57b2, 0x26508e6d, 0x1ea119fa, 0x3d4233dd, 0x2a1462b3}

func normalizeUserPubKey(input string) (hexPK string, npub string, err error) {
	clean := strings.TrimSpace(input)
	if clean == "" {
		return "", "", errors.New("empty user pubkey")
	}
	lower := strings.ToLower(clean)
	if strings.HasPrefix(lower, "0x") && len(lower) == 66 {
		lower = lower[2:]
	}
	if isValidHex64(lower) {
		raw, _ := hex.DecodeString(lower)
		encoded, err := encodeBech32Npub(raw)
		if err != nil {
			return "", "", err
		}
		return lower, encoded, nil
	}
	if strings.HasPrefix(lower, "npub1") {
		raw, err := decodeBech32Npub(lower)
		if err != nil {
			return "", "", err
		}
		return hex.EncodeToString(raw), lower, nil
	}
	return "", "", errors.New("invalid user public key (expected npub1... or 64-char hex)")
}

func bech32Polymod(values []byte) uint32 {
	chk := uint32(1)
	for _, v := range values {
		top := chk >> 25
		chk = (chk&0x1ffffff)<<5 ^ uint32(v)
		for i := 0; i < 5; i++ {
			if (top>>uint(i))&1 != 0 {
				chk ^= bech32Gen[i]
			}
		}
	}
	return chk
}

func bech32HRPExpand(hrp string) []byte {
	ret := make([]byte, 0, len(hrp)*2+1)
	for i := 0; i < len(hrp); i++ {
		ret = append(ret, hrp[i]>>5)
	}
	ret = append(ret, 0)
	for i := 0; i < len(hrp); i++ {
		ret = append(ret, hrp[i]&31)
	}
	return ret
}

func convertBits(data []byte, fromBits, toBits uint, pad bool) ([]byte, error) {
	acc := uint32(0)
	bits := uint(0)
	maxv := uint32((1 << toBits) - 1)
	var out []byte
	for _, value := range data {
		if (uint32(value) >> fromBits) != 0 {
			return nil, errors.New("invalid bech32 bit value")
		}
		acc = (acc << fromBits) | uint32(value)
		bits += fromBits
		for bits >= toBits {
			bits -= toBits
			out = append(out, byte((acc>>bits)&maxv))
		}
	}
	if pad {
		if bits > 0 {
			out = append(out, byte((acc<<(toBits-bits))&maxv))
		}
	} else if bits >= fromBits || ((acc<<(toBits-bits))&maxv) != 0 {
		return nil, errors.New("invalid bech32 padding")
	}
	return out, nil
}

func encodeBech32Npub(pub32 []byte) (string, error) {
	if len(pub32) != 32 {
		return "", errors.New("pubkey must be 32 bytes")
	}
	fiveBit, err := convertBits(pub32, 8, 5, true)
	if err != nil {
		return "", err
	}
	hrp := "npub"
	values := append(bech32HRPExpand(hrp), fiveBit...)
	values = append(values, 0, 0, 0, 0, 0, 0)
	polymod := bech32Polymod(values) ^ 1
	checksum := make([]byte, 6)
	for i := 0; i < 6; i++ {
		checksum[i] = byte((polymod >> uint(5*(5-i))) & 31)
	}
	var sb strings.Builder
	sb.WriteString(hrp)
	sb.WriteByte('1')
	for _, b := range fiveBit {
		sb.WriteByte(bech32Charset[b])
	}
	for _, b := range checksum {
		sb.WriteByte(bech32Charset[b])
	}
	return sb.String(), nil
}

func decodeBech32Npub(bech string) ([]byte, error) {
	pos := strings.LastIndexByte(bech, '1')
	if pos < 1 || pos+7 > len(bech) {
		return nil, errors.New("invalid bech32 string")
	}
	hrp := bech[:pos]
	if hrp != "npub" {
		return nil, fmt.Errorf("unexpected bech32 hrp %q", hrp)
	}
	dataPart := bech[pos+1:]
	decoded := make([]byte, len(dataPart))
	for i := 0; i < len(dataPart); i++ {
		idx := strings.IndexByte(bech32Charset, dataPart[i])
		if idx < 0 {
			return nil, errors.New("invalid bech32 character")
		}
		decoded[i] = byte(idx)
	}
	if bech32Polymod(append(bech32HRPExpand(hrp), decoded...)) != 1 {
		return nil, errors.New("invalid bech32 checksum")
	}
	raw, err := convertBits(decoded[:len(decoded)-6], 5, 8, false)
	if err != nil || len(raw) != 32 {
		return nil, errors.New("invalid npub payload length")
	}
	return raw, nil
}
