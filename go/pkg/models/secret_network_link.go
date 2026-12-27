package models

import (
	"fmt"
	"net/url"
	"regexp"
	"strings"
)

const (
	SecretNetworkInviteScheme       = "voq"
	LegacySecretNetworkInviteScheme = "ngold"
	SecretNetworkInviteHost         = "secret-net"
)

// SecretNetworkInvite represents a parsed voq://secret-net (or legacy ngold://secret-net) invite link.
type SecretNetworkInvite struct {
	Name string `json:"name"`
	Key  string `json:"key"`
	URI  string `json:"uri"`
}

var secretNetworkURIPattern = regexp.MustCompile(`(?i)(?:voq|ngold)://secret-net(?:\?[^\s<>"'\)\]]*)?`)

// BuildSecretNetworkInviteURI constructs a canonical voq://secret-net invite link.
// Default public networks cannot be shared as secret network invites.
func BuildSecretNetworkInviteURI(name, key string) (string, error) {
	cleanKey := strings.TrimSpace(key)
	if cleanKey == "" {
		return "", fmt.Errorf("secret network key cannot be empty")
	}
	if IsDefaultNetwork(cleanKey) || strings.EqualFold(cleanKey, BBS_NETWORK_TAG) || strings.EqualFold(cleanKey, VOQNetworkKey) {
		return "", fmt.Errorf("default public network cannot be shared as a secret invite link")
	}
	cleanName := strings.TrimSpace(name)
	if cleanName == "" {
		cleanName = "Secret Network"
	}
	u := url.URL{
		Scheme: SecretNetworkInviteScheme,
		Host:   SecretNetworkInviteHost,
	}
	q := u.Query()
	q.Set("name", cleanName)
	q.Set("key", cleanKey)
	u.RawQuery = q.Encode()
	return u.String(), nil
}

// ParseSecretNetworkInviteURI parses and validates a voq://secret-net or legacy ngold://secret-net invite link.
func ParseSecretNetworkInviteURI(raw string) (*SecretNetworkInvite, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, fmt.Errorf("empty secret network invite link")
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return nil, fmt.Errorf("invalid voq://secret-net link: %w", err)
	}
	isKnownScheme := strings.EqualFold(u.Scheme, SecretNetworkInviteScheme) || strings.EqualFold(u.Scheme, LegacySecretNetworkInviteScheme)
	if !isKnownScheme || !strings.EqualFold(u.Host, SecretNetworkInviteHost) {
		return nil, fmt.Errorf("expected scheme %s://%s", SecretNetworkInviteScheme, SecretNetworkInviteHost)
	}
	q := u.Query()
	key := strings.TrimSpace(q.Get("key"))
	if key == "" {
		return nil, fmt.Errorf("missing key parameter in link")
	}
	if IsDefaultNetwork(key) || strings.EqualFold(key, BBS_NETWORK_TAG) || strings.EqualFold(key, VOQNetworkKey) {
		return nil, fmt.Errorf("public network cannot be used in voq://secret-net")
	}
	name := strings.TrimSpace(q.Get("name"))
	if name == "" {
		name = "Secret Network"
	}
	canonicalURI, _ := BuildSecretNetworkInviteURI(name, key)
	return &SecretNetworkInvite{
		Name: name,
		Key:  key,
		URI:  canonicalURI,
	}, nil
}

// ContainsSecretNetworkInvite reports whether text contains any voq://secret-net or legacy ngold://secret-net URI.
func ContainsSecretNetworkInvite(text string) bool {
	lower := strings.ToLower(text)
	return strings.Contains(lower, "voq://secret-net") || strings.Contains(lower, "ngold://secret-net")
}

// ExtractSecretNetworkInvites extracts all valid voq://secret-net and legacy ngold://secret-net invites found in text.
func ExtractSecretNetworkInvites(text string) []*SecretNetworkInvite {
	matches := secretNetworkURIPattern.FindAllString(text, -1)
	if len(matches) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(matches))
	out := make([]*SecretNetworkInvite, 0, len(matches))
	for _, m := range matches {
		inv, err := ParseSecretNetworkInviteURI(m)
		if err != nil {
			continue
		}
		k := strings.ToLower(inv.Key)
		if seen[k] {
			continue
		}
		seen[k] = true
		out = append(out, inv)
	}
	return out
}

// ValidateSecretNetworkInvite verifies that targetKey is a non-default secret network
// present in the sender's savedKeys membership list.
func ValidateSecretNetworkInvite(savedKeys []string, targetKey string) error {
	cleanTarget := strings.TrimSpace(targetKey)
	if cleanTarget == "" {
		return fmt.Errorf("secret network key is not specified")
	}
	if IsDefaultNetwork(cleanTarget) || strings.EqualFold(cleanTarget, BBS_NETWORK_TAG) || strings.EqualFold(cleanTarget, VOQNetworkKey) {
		return fmt.Errorf("public network cannot be invited via voq://secret-net")
	}
	for _, k := range savedKeys {
		if strings.EqualFold(strings.TrimSpace(k), cleanTarget) {
			return nil
		}
	}
	return fmt.Errorf("cannot send invitation: you are not a member of this secret network")
}
