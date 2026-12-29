package updater

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"nostr_bbs/pkg/crypto"
)

const (
	// EndpointsSchemaVersion identifies signed dynamic relay/Blossom endpoints rotation manifests.
	EndpointsSchemaVersion = "nostr-golded-endpoints-v1"
	// MaxSignedRelayEndpoints bounds the number of relay endpoints in a signed rotation event.
	MaxSignedRelayEndpoints = 32
	// MaxSignedBlossomEndpoints bounds the number of Blossom endpoints in a signed rotation event.
	MaxSignedBlossomEndpoints = 16
)

var cgnatRangePrefix = netip.MustParsePrefix("100.64.0.0/10")

// NetworkEndpointsManifest defines a separately signed Kind 30099 (#d: "nostr-golded-endpoints")
// payload for rotating fallback relays and Blossom servers without altering release manifest schemas.
type NetworkEndpointsManifest struct {
	Schema         string               `json:"schema"`
	Channel        string               `json:"channel,omitempty"`
	Revision       int                  `json:"revision"`
	PublishedAt    int64                `json:"published_at"`
	ExpiresAt      int64                `json:"expires_at"`
	Relays         []string             `json:"relays,omitempty"`
	BlossomServers []string             `json:"blossom_servers,omitempty"`
	Notes          string               `json:"notes,omitempty"`
	Signatures     []*ManifestSignature `json:"signatures,omitempty"`
}

type canonicalEndpointsManifest struct {
	Schema         string   `json:"schema"`
	Channel        string   `json:"channel,omitempty"`
	Revision       int      `json:"revision"`
	PublishedAt    int64    `json:"published_at"`
	ExpiresAt      int64    `json:"expires_at"`
	Relays         []string `json:"relays,omitempty"`
	BlossomServers []string `json:"blossom_servers,omitempty"`
	Notes          string   `json:"notes,omitempty"`
}

func isDisallowedEndpointHost(host string) bool {
	h := strings.TrimRight(strings.ToLower(strings.TrimSpace(host)), ".")
	h = strings.TrimPrefix(strings.TrimSuffix(h, "]"), "[")
	if h == "" || h == "localhost" ||
		strings.HasSuffix(h, ".localhost") ||
		strings.HasSuffix(h, ".local") ||
		strings.HasSuffix(h, ".internal") {
		return true
	}
	if addr, err := netip.ParseAddr(h); err == nil {
		if addr.Zone() != "" {
			return true
		}
		addr = addr.Unmap()
		if addr.IsLoopback() || addr.IsPrivate() ||
			addr.IsLinkLocalUnicast() || addr.IsLinkLocalMulticast() ||
			addr.IsInterfaceLocalMulticast() || addr.IsUnspecified() ||
			addr.IsMulticast() || cgnatRangePrefix.Contains(addr) {
			return true
		}
		return false
	}
	// Reject hosts with IPv6 zone separators or raw percent escapes.
	if strings.Contains(h, "%") {
		return true
	}
	return false
}

// ValidateRelayEndpointURL ensures a signed relay URL is strictly wss:// with a valid non-local host.
func ValidateRelayEndpointURL(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", errors.New("empty relay URL")
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return "", fmt.Errorf("invalid relay URL %q: %w", raw, err)
	}
	if strings.ToLower(u.Scheme) != "wss" {
		return "", fmt.Errorf("relay URL must use wss:// scheme: %q", raw)
	}
	if u.User != nil {
		return "", fmt.Errorf("relay URL must not contain credentials: %q", raw)
	}
	if u.Hostname() == "" || isDisallowedEndpointHost(u.Hostname()) {
		return "", fmt.Errorf("relay URL has disallowed host: %q", raw)
	}
	return strings.TrimRight(trimmed, "/"), nil
}

// ValidateBlossomEndpointURL ensures a signed Blossom server URL is strictly https:// with a valid non-local host.
func ValidateBlossomEndpointURL(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", errors.New("empty blossom URL")
	}
	u, err := url.Parse(trimmed)
	if err != nil {
		return "", fmt.Errorf("invalid blossom URL %q: %w", raw, err)
	}
	if strings.ToLower(u.Scheme) != "https" {
		return "", fmt.Errorf("blossom URL must use https:// scheme: %q", raw)
	}
	if u.User != nil {
		return "", fmt.Errorf("blossom URL must not contain credentials: %q", raw)
	}
	if u.Hostname() == "" || isDisallowedEndpointHost(u.Hostname()) {
		return "", fmt.Errorf("blossom URL has disallowed host: %q", raw)
	}
	return strings.TrimRight(trimmed, "/"), nil
}

// CanonicalBytes returns the deterministic JSON bytes of the endpoints manifest excluding signatures.
func (m *NetworkEndpointsManifest) CanonicalBytes() ([]byte, error) {
	if m == nil {
		return nil, errors.New("nil endpoints manifest")
	}
	c := canonicalEndpointsManifest{
		Schema:         m.Schema,
		Channel:        m.Channel,
		Revision:       m.Revision,
		PublishedAt:    m.PublishedAt,
		ExpiresAt:      m.ExpiresAt,
		Relays:         m.Relays,
		BlossomServers: m.BlossomServers,
		Notes:          m.Notes,
	}
	return json.Marshal(c)
}

// Sign signs the canonical endpoints manifest with the given hybrid maintainer private key.
func (m *NetworkEndpointsManifest) Sign(keyID string, priv *crypto.HybridPrivateKey) error {
	if priv == nil {
		return errors.New("private key is nil")
	}
	canonicalBytes, err := m.CanonicalBytes()
	if err != nil {
		return fmt.Errorf("failed to canonicalize endpoints manifest: %w", err)
	}
	sig, err := crypto.SignHybrid(priv, canonicalBytes)
	if err != nil {
		return fmt.Errorf("failed to sign endpoints manifest with key %s: %w", keyID, err)
	}
	for i, existing := range m.Signatures {
		if existing != nil && existing.KeyID == keyID {
			m.Signatures[i] = &ManifestSignature{
				KeyID:      keyID,
				Ed25519Sig: sig.Ed25519Hex(),
				MLDSASig:   sig.MLDSAHex(),
			}
			return nil
		}
	}
	m.Signatures = append(m.Signatures, &ManifestSignature{
		KeyID:      keyID,
		Ed25519Sig: sig.Ed25519Hex(),
		MLDSASig:   sig.MLDSAHex(),
	})
	return nil
}

// Verify validates schema, monotonic revision, non-expired timestamp, strict wss/https URL hygiene,
// and the 1-of-10 Ed25519 + ML-DSA-65 maintainer signature quorum.
func (m *NetworkEndpointsManifest) Verify(currentRevision int, now int64, maintainers []*MaintainerKey) VerificationResult {
	if m == nil {
		return VerificationResult{Valid: false, Error: "nil endpoints manifest"}
	}
	if m.Schema != EndpointsSchemaVersion {
		return VerificationResult{Valid: false, Error: fmt.Sprintf("unsupported endpoints schema: %s", m.Schema)}
	}
	if m.Revision <= 0 || m.Revision <= currentRevision {
		return VerificationResult{
			Valid: false,
			Error: fmt.Sprintf("endpoints revision %d is not newer than stored revision %d (downgrade rejected)", m.Revision, currentRevision),
		}
	}
	if now == 0 {
		now = time.Now().Unix()
	}
	if m.ExpiresAt <= 0 {
		return VerificationResult{Valid: false, Error: "endpoints manifest missing expires_at"}
	}
	if m.ExpiresAt < now {
		return VerificationResult{
			Valid: false,
			Error: fmt.Sprintf("endpoints manifest expired at %d (current time %d)", m.ExpiresAt, now),
		}
	}
	if len(m.Relays) == 0 && len(m.BlossomServers) == 0 {
		return VerificationResult{Valid: false, Error: "endpoints manifest contains neither relays nor blossom servers"}
	}
	if len(m.Relays) > MaxSignedRelayEndpoints {
		return VerificationResult{Valid: false, Error: fmt.Sprintf("too many relays in endpoints manifest (%d > %d)", len(m.Relays), MaxSignedRelayEndpoints)}
	}
	if len(m.BlossomServers) > MaxSignedBlossomEndpoints {
		return VerificationResult{Valid: false, Error: fmt.Sprintf("too many blossom servers in endpoints manifest (%d > %d)", len(m.BlossomServers), MaxSignedBlossomEndpoints)}
	}
	for _, r := range m.Relays {
		if _, err := ValidateRelayEndpointURL(r); err != nil {
			return VerificationResult{Valid: false, Error: err.Error()}
		}
	}
	for _, b := range m.BlossomServers {
		if _, err := ValidateBlossomEndpointURL(b); err != nil {
			return VerificationResult{Valid: false, Error: err.Error()}
		}
	}

	canonicalBytes, err := m.CanonicalBytes()
	if err != nil {
		return VerificationResult{Valid: false, Error: fmt.Sprintf("canonicalization error: %v", err)}
	}
	if maintainers == nil {
		maintainers = GetTrustedMaintainers()
	}

	seenKeyIDs := make(map[string]bool)
	var validSigners []string
	for _, sigEntry := range m.Signatures {
		if sigEntry == nil || sigEntry.KeyID == "" || seenKeyIDs[sigEntry.KeyID] {
			continue
		}
		maintainer := FindMaintainer(sigEntry.KeyID, maintainers)
		if maintainer == nil || maintainer.PublicKey == nil {
			continue
		}
		sig, err := crypto.ParseHybridSignatureHex(sigEntry.Ed25519Sig, sigEntry.MLDSASig)
		if err != nil {
			continue
		}
		if crypto.VerifyHybrid(maintainer.PublicKey, canonicalBytes, sig) {
			seenKeyIDs[sigEntry.KeyID] = true
			validSigners = append(validSigners, sigEntry.KeyID)
		}
	}
	sort.Strings(validSigners)

	if len(validSigners) < RequiredSignerQuorum {
		return VerificationResult{
			Valid:            false,
			ValidSignerCount: len(validSigners),
			SignerIDs:        validSigners,
			Error:            fmt.Sprintf("insufficient valid signatures: got %d, required at least %d", len(validSigners), RequiredSignerQuorum),
		}
	}
	return VerificationResult{
		Valid:            true,
		ValidSignerCount: len(validSigners),
		SignerIDs:        validSigners,
	}
}

// EndpointsToNostrEvent converts a NetworkEndpointsManifest to Kind 30099 (#d: "nostr-golded-endpoints") parameters.
func EndpointsToNostrEvent(m *NetworkEndpointsManifest) (kind int, content string, tags [][]string, err error) {
	if m == nil {
		return 0, "", nil, errors.New("nil endpoints manifest")
	}
	contentBytes, err := json.Marshal(m)
	if err != nil {
		return 0, "", nil, err
	}
	tags = [][]string{
		{"d", EndpointsDTag},
		{"rev", strconv.Itoa(m.Revision)},
	}
	return ManifestNostrKind, string(contentBytes), tags, nil
}

// ParseEndpointsFromNostrEvent parses a NetworkEndpointsManifest from Kind 30099 event content.
func ParseEndpointsFromNostrEvent(content string) (*NetworkEndpointsManifest, error) {
	var m NetworkEndpointsManifest
	if err := json.Unmarshal([]byte(content), &m); err != nil {
		return nil, fmt.Errorf("failed to parse endpoints manifest: %w", err)
	}
	if m.Schema != EndpointsSchemaVersion {
		return nil, fmt.Errorf("invalid endpoints schema: %s", m.Schema)
	}
	return &m, nil
}
