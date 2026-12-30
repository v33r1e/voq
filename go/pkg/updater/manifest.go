package updater

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"nostr_bbs/pkg/crypto"
)

const (
	// ManifestSchemaVersion is the required schema identifier for valid manifests.
	ManifestSchemaVersion = "nostr-golded-update-v1"
	// ManifestNostrKind is the Nostr event kind for parameterized replaceable update manifests.
	ManifestNostrKind = 30099
	// ChunkNostrKind is the Nostr event kind for chunked update payload events.
	ChunkNostrKind = 30100
	// ManifestDTag is the Nostr identifier tag ("d" tag) for release manifests.
	ManifestDTag = "nostr-golded-release"
	// EndpointsDTag is the Nostr identifier tag ("d" tag) for signed network endpoints rotation configs.
	EndpointsDTag = "nostr-golded-endpoints"
)

var (
	// CurrentAppVersionCode is the running application build number.
	CurrentAppVersionCode = 90
	// CurrentAppVersionName is the human-readable version string.
	CurrentAppVersionName = "1.0.90"
	versionMu             sync.RWMutex
)

// SetCurrentAppVersion updates the running application build number and version name dynamically.
func SetCurrentAppVersion(code int, name string) {
	versionMu.Lock()
	defer versionMu.Unlock()
	if code > 0 {
		CurrentAppVersionCode = code
	}
	if name != "" {
		CurrentAppVersionName = name
	}
}

// GetCurrentAppVersion returns the active application build number and version name thread-safely.
func GetCurrentAppVersion() (int, string) {
	versionMu.RLock()
	defer versionMu.RUnlock()
	return CurrentAppVersionCode, CurrentAppVersionName
}

// CleanVersionName normalizes a version string (e.g. "v1.0.24" -> "1.0.24", trimmed, lowercase).
func CleanVersionName(v string) string {
	v = strings.TrimSpace(strings.ToLower(v))
	v = strings.TrimPrefix(v, "v")
	return v
}

// IsNewerThan checks if this manifest is strictly newer than the running or specified version.
// It returns false if version codes match or downgrade, or if normalized version names match.
func (m *UpdateManifest) IsNewerThan(curCode int, curName string) bool {
	if m == nil {
		return false
	}
	if curCode > 0 && m.VersionCode <= curCode {
		return false
	}
	if curName != "" && m.VersionName != "" {
		cleanCur := CleanVersionName(curName)
		cleanM := CleanVersionName(m.VersionName)
		if cleanCur != "" && cleanCur == cleanM {
			return false
		}
	}
	return m.VersionCode > curCode
}

// IsSameOrOlderVersion returns true if the manifest target version matches or is older
// than the given version (either by build code or by normalized version name).
func (m *UpdateManifest) IsSameOrOlderVersion(curCode int, curName string) bool {
	return !m.IsNewerThan(curCode, curName)
}

// ArtifactDescriptor describes an executable binary or APK package for a specific platform.
type ArtifactDescriptor struct {
	Platform          string   `json:"platform"` // e.g. "darwin-arm64", "android-universal", "linux-amd64", "windows-amd64"
	FileName          string   `json:"file_name"`
	Size              int64    `json:"size"`
	SHA256            string   `json:"sha256"`
	SHA3_512          string   `json:"sha3_512"`
	GzipCompressed    bool     `json:"gzip_compressed,omitempty"`
	CompressedSize    int64    `json:"compressed_size,omitempty"`
	URLs              []string `json:"urls,omitempty"`
	NostrChunkEventID string   `json:"nostr_chunk_event_id,omitempty"`
	NostrChunkCount   int      `json:"nostr_chunk_count,omitempty"`
	NostrChunkSize    int      `json:"nostr_chunk_size,omitempty"`
}

// ManifestSignature represents a single developer slot signature over the canonical manifest.
type ManifestSignature struct {
	KeyID      string `json:"key_id"`      // "dev-1" .. "dev-10"
	Ed25519Sig string `json:"ed25519_sig"` // 64 bytes hex
	MLDSASig   string `json:"mldsa_sig"`   // 3309 bytes hex
}

// UpdateManifest defines the complete signed software update metadata.
type UpdateManifest struct {
	Schema         string                         `json:"schema"`
	Channel        string                         `json:"channel,omitempty"`
	VersionCode    int                            `json:"version_code"`
	VersionName    string                         `json:"version_name"`
	ReleasedAt     int64                          `json:"released_at"`
	ExpiresAt      int64                          `json:"expires_at"`
	ReleaseNotes   string                         `json:"release_notes"`
	DeepLinkWebURL string                         `json:"deeplink_web_url,omitempty"`
	Artifacts      map[string]*ArtifactDescriptor `json:"artifacts"`
	Signatures     []*ManifestSignature           `json:"signatures,omitempty"`
}

// canonicalManifest is an internal struct without signatures used for deterministic serialization.
type canonicalManifest struct {
	Schema         string                         `json:"schema"`
	Channel        string                         `json:"channel,omitempty"`
	VersionCode    int                            `json:"version_code"`
	VersionName    string                         `json:"version_name"`
	ReleasedAt     int64                          `json:"released_at"`
	ExpiresAt      int64                          `json:"expires_at"`
	ReleaseNotes   string                         `json:"release_notes"`
	DeepLinkWebURL string                         `json:"deeplink_web_url,omitempty"`
	Artifacts      map[string]*ArtifactDescriptor `json:"artifacts"`
}

// IsManifestAllowedForBuildChannel returns true if a manifest for manifestChannel
// should be accepted by a binary built with buildChannel ("prod" or "test").
// Test builds skip prod manifests (including legacy manifests without a channel field).
func IsManifestAllowedForBuildChannel(buildChannel, manifestChannel string) bool {
	bc := strings.ToLower(strings.TrimSpace(buildChannel))
	mc := strings.ToLower(strings.TrimSpace(manifestChannel))
	if bc == "prod" {
		return mc == "" || mc == "prod"
	}
	return mc == "test"
}

// CanonicalBytes returns the deterministic JSON bytes of the manifest (excluding signatures).
func (m *UpdateManifest) CanonicalBytes() ([]byte, error) {
	if m == nil {
		return nil, errors.New("nil manifest")
	}

	// Normalize artifact keys deterministically
	normArtifacts := make(map[string]*ArtifactDescriptor, len(m.Artifacts))
	for k, v := range m.Artifacts {
		normArtifacts[strings.ToLower(k)] = v
	}

	c := canonicalManifest{
		Schema:         m.Schema,
		Channel:        m.Channel,
		VersionCode:    m.VersionCode,
		VersionName:    m.VersionName,
		ReleasedAt:     m.ReleasedAt,
		ExpiresAt:      m.ExpiresAt,
		ReleaseNotes:   m.ReleaseNotes,
		DeepLinkWebURL: m.DeepLinkWebURL,
		Artifacts:      normArtifacts,
	}

	return json.Marshal(c)
}

// DigestSHA256 returns the lowercase hex SHA-256 digest of the canonical manifest.
func (m *UpdateManifest) DigestSHA256() (string, error) {
	b, err := m.CanonicalBytes()
	if err != nil {
		return "", err
	}
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:]), nil
}

// Sign signs the canonical manifest with the given hybrid private key and appends the signature.
func (m *UpdateManifest) Sign(keyID string, priv *crypto.HybridPrivateKey) error {
	if priv == nil {
		return errors.New("private key is nil")
	}
	canonicalBytes, err := m.CanonicalBytes()
	if err != nil {
		return fmt.Errorf("failed to canonicalize manifest: %w", err)
	}

	sig, err := crypto.SignHybrid(priv, canonicalBytes)
	if err != nil {
		return fmt.Errorf("failed to sign manifest with key %s: %w", keyID, err)
	}

	// Replace existing signature for keyID if present, otherwise append
	for i, existing := range m.Signatures {
		if existing.KeyID == keyID {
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

// VerificationResult contains the verification evaluation details.
type VerificationResult struct {
	Valid            bool     `json:"valid"`
	ValidSignerCount int      `json:"valid_signer_count"`
	SignerIDs        []string `json:"signer_ids"`
	Error            string   `json:"error,omitempty"`
}

// Verify validates that the manifest satisfies schema requirements, downgrade protection,
// expiration constraints, and the M-of-N (1-of-10) hybrid post-quantum quorum.
func (m *UpdateManifest) Verify(currentVersionCode int, now int64, maintainers []*MaintainerKey) VerificationResult {
	if m == nil {
		return VerificationResult{Valid: false, Error: "nil manifest"}
	}

	if m.Schema != ManifestSchemaVersion {
		return VerificationResult{Valid: false, Error: fmt.Sprintf("unsupported schema version: %s", m.Schema)}
	}

	// 1. Anti-downgrade / Anti-replay check
	if m.VersionCode <= currentVersionCode {
		return VerificationResult{
			Valid: false,
			Error: fmt.Sprintf("version code %d is not newer than current version %d (downgrade rejected)", m.VersionCode, currentVersionCode),
		}
	}

	// 2. Expiration check
	if now == 0 {
		now = time.Now().Unix()
	}
	if m.ExpiresAt > 0 && m.ExpiresAt < now {
		return VerificationResult{
			Valid: false,
			Error: fmt.Sprintf("manifest expired at %d (current time %d)", m.ExpiresAt, now),
		}
	}

	// 3. Artifact presence check
	if len(m.Artifacts) == 0 {
		return VerificationResult{Valid: false, Error: "manifest contains no platform artifacts"}
	}

	// 4. Verify signatures against canonical bytes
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
		if sigEntry == nil || sigEntry.KeyID == "" {
			continue
		}
		// Deduplication: prevent a single compromised key from contributing multiple signatures
		if seenKeyIDs[sigEntry.KeyID] {
			continue
		}

		maintainer := FindMaintainer(sigEntry.KeyID, maintainers)
		if maintainer == nil || maintainer.PublicKey == nil {
			// Key not in trusted roster, skip
			continue
		}

		sig, err := crypto.ParseHybridSignatureHex(sigEntry.Ed25519Sig, sigEntry.MLDSASig)
		if err != nil {
			// Malformed signature format, skip
			continue
		}

		if crypto.VerifyHybrid(maintainer.PublicKey, canonicalBytes, sig) {
			seenKeyIDs[sigEntry.KeyID] = true
			validSigners = append(validSigners, sigEntry.KeyID)
		}
	}

	sort.Strings(validSigners)

	if len(validSigners) < RequiredSignerQuorum {
		errMsg := fmt.Sprintf("insufficient valid signatures: got %d, required at least %d", len(validSigners), RequiredSignerQuorum)
		if len(m.Signatures) > 0 && len(validSigners) == 0 {
			var unrecKeyIDs []string
			for _, s := range m.Signatures {
				if s != nil && s.KeyID != "" {
					unrecKeyIDs = append(unrecKeyIDs, s.KeyID)
				}
			}
			errMsg = fmt.Sprintf("untrusted signature(s) detected: none of the %d signature(s) belong to trusted maintainers (keys: %s)", len(m.Signatures), strings.Join(unrecKeyIDs, ", "))
		}
		return VerificationResult{
			Valid:            false,
			ValidSignerCount: len(validSigners),
			SignerIDs:        validSigners,
			Error:            errMsg,
		}
	}

	return VerificationResult{
		Valid:            true,
		ValidSignerCount: len(validSigners),
		SignerIDs:        validSigners,
	}
}

// FindArtifact returns the artifact matching the target platform (e.g. "darwin-arm64", "android-universal").
func (m *UpdateManifest) FindArtifact(platform string) *ArtifactDescriptor {
	if m == nil || len(m.Artifacts) == 0 {
		return nil
	}
	platform = strings.ToLower(platform)
	if art, ok := m.Artifacts[platform]; ok {
		return art
	}
	// Try fallback for universal android
	if strings.HasPrefix(platform, "android") {
		if art, ok := m.Artifacts["android-universal"]; ok {
			return art
		}
		if art, ok := m.Artifacts["android"]; ok {
			return art
		}
	}
	return nil
}
