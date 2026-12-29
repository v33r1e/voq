package updater

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"path"
	"strings"
	"time"
)

var (
	// GitHubReleasesRepo is the official VOQ GitHub repository slug.
	GitHubReleasesRepo = "v33r1e/voq"
	// GitHubReleasesDownloadBase is the base URL for release asset downloads.
	GitHubReleasesDownloadBase = "https://github.com/v33r1e/voq/releases/download"
	// GitHubReleasesLatestAPIURL is the GitHub Releases API endpoint for latest prod manifest discovery.
	GitHubReleasesLatestAPIURL = "https://api.github.com/repos/v33r1e/voq/releases/latest"
)

const (
	// MaxGitHubManifestBytes bounds GitHub API and signed manifest JSON fetches.
	MaxGitHubManifestBytes = 512 * 1024
)

func isSafeGitHubPathSegment(s string) bool {
	if s == "" || s == "." || s == ".." || strings.Contains(s, "..") {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c <= 0x20 || c >= 0x7f || c == '/' || c == '\\' || c == '?' || c == '#' || c == '%' {
			return false
		}
	}
	return true
}

// GitHubReleaseArtifactFallbackURLs returns deterministic GitHub Releases asset mirror URLs
// for prod builds (e.g. https://github.com/v33r1e/voq/releases/download/v1.0.89/voq.apk).
// Non-prod channels return nil so test builds never fetch prod GitHub assets.
func GitHubReleaseArtifactFallbackURLs(buildChannel, versionName string, art *ArtifactDescriptor) []string {
	if !strings.EqualFold(strings.TrimSpace(buildChannel), "prod") || art == nil {
		return nil
	}
	ver := CleanVersionName(versionName)
	if !isSafeGitHubPathSegment(ver) {
		return nil
	}
	base := strings.TrimRight(strings.TrimSpace(GitHubReleasesDownloadBase), "/")
	if base == "" {
		return nil
	}

	var urls []string
	seen := make(map[string]bool)
	addFile := func(fileName string) {
		fileName = strings.TrimSpace(fileName)
		if !isSafeGitHubPathSegment(fileName) {
			return
		}
		clean := path.Base(fileName)
		if !isSafeGitHubPathSegment(clean) {
			return
		}
		u := fmt.Sprintf("%s/v%s/%s", base, ver, clean)
		if !seen[u] {
			seen[u] = true
			urls = append(urls, u)
		}
	}

	addFile(art.FileName)
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(art.Platform)), "android") {
		addFile("voq.apk")
	}
	return urls
}

type githubReleaseAPIResponse struct {
	TagName string `json:"tag_name"`
	Draft   bool   `json:"draft"`
	Assets  []struct {
		Name               string `json:"name"`
		BrowserDownloadURL string `json:"browser_download_url"`
		Size               int64  `json:"size"`
	} `json:"assets"`
}

func isAllowedGitHubAssetURL(assetURL, apiURL string) bool {
	u, err := url.Parse(strings.TrimSpace(assetURL))
	if err != nil || u.Host == "" {
		return false
	}
	scheme := strings.ToLower(u.Scheme)
	host := strings.ToLower(u.Hostname())
	if scheme == "https" {
		if host == "github.com" || strings.HasSuffix(host, ".github.com") ||
			host == "githubusercontent.com" || strings.HasSuffix(host, ".githubusercontent.com") {
			return true
		}
	}
	// Allow local loopback HTTP/HTTPS test servers only when GitHubReleasesLatestAPIURL itself targets loopback.
	if apiParsed, aErr := url.Parse(strings.TrimSpace(apiURL)); aErr == nil && apiParsed.Host != "" {
		apiIP := net.ParseIP(apiParsed.Hostname())
		assetIP := net.ParseIP(host)
		if (apiIP != nil && apiIP.IsLoopback() || strings.EqualFold(apiParsed.Hostname(), "localhost")) &&
			(assetIP != nil && assetIP.IsLoopback() || strings.EqualFold(host, "localhost")) &&
			(scheme == "http" || scheme == "https") {
			return true
		}
	}
	return false
}

func readBoundedHTTPBody(r io.Reader, maxBytes int64) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(r, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("response exceeds maximum allowed size (%d bytes)", maxBytes)
	}
	return data, nil
}

// FetchLatestGitHubSignedManifest queries the GitHub Releases latest API via httpClient (strictly
// honoring TorManager routing when supplied) and downloads the signed `voq-manifest-v<ver>.json`
// asset. It enforces prod-only channel isolation and schema parsing, returning the raw JSON and
// parsed manifest for full 1-of-10 Ed25519 + ML-DSA-65 verification.
func FetchLatestGitHubSignedManifest(
	ctx context.Context,
	httpClient *http.Client,
	buildChannel string,
) (string, *UpdateManifest, error) {
	if !strings.EqualFold(strings.TrimSpace(buildChannel), "prod") {
		return "", nil, errors.New("github releases manifest discovery is disabled outside prod channel")
	}
	apiURL := strings.TrimSpace(GitHubReleasesLatestAPIURL)
	if apiURL == "" {
		return "", nil, errors.New("github releases API URL is not configured")
	}
	if httpClient == nil {
		httpClient = &http.Client{
			Timeout: 20 * time.Second,
			Transport: &http.Transport{
				TLSHandshakeTimeout:   15 * time.Second,
				ResponseHeaderTimeout: 15 * time.Second,
			},
		}
	}

	// Enforce GitHub domain + HTTPS allowlist across every HTTP redirect hop while preserving
	// any existing CheckRedirect guard on the caller-supplied httpClient.
	guardedClient := *httpClient
	prevCheckRedirect := guardedClient.CheckRedirect
	guardedClient.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= 10 {
			return errors.New("stopped after 10 redirects")
		}
		if req == nil || req.URL == nil || !isAllowedGitHubAssetURL(req.URL.String(), apiURL) {
			return fmt.Errorf("rejected redirect to untrusted github manifest URL: %v", req.URL)
		}
		if prevCheckRedirect != nil {
			return prevCheckRedirect(req, via)
		}
		return nil
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, apiURL, nil)
	if err != nil {
		return "", nil, fmt.Errorf("failed to construct github releases request: %w", err)
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "VOQ-Updater/1.0")

	resp, err := guardedClient.Do(req)
	if err != nil {
		return "", nil, fmt.Errorf("github releases latest API failed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return "", nil, fmt.Errorf("github releases latest API returned HTTP %d", resp.StatusCode)
	}

	apiBody, err := readBoundedHTTPBody(resp.Body, MaxGitHubManifestBytes)
	if err != nil {
		return "", nil, fmt.Errorf("github releases API read failed: %w", err)
	}

	var rel githubReleaseAPIResponse
	if err := json.Unmarshal(apiBody, &rel); err != nil {
		return "", nil, fmt.Errorf("failed to parse github releases response: %w", err)
	}
	if rel.Draft {
		return "", nil, errors.New("ignoring draft github release")
	}

	expectedName := ""
	if cleanTag := CleanVersionName(rel.TagName); cleanTag != "" {
		expectedName = fmt.Sprintf("voq-manifest-v%s.json", cleanTag)
	}

	var chosenURL string
	var chosenSize int64
	for _, asset := range rel.Assets {
		name := strings.TrimSpace(asset.Name)
		if expectedName != "" && strings.EqualFold(name, expectedName) {
			chosenURL = asset.BrowserDownloadURL
			chosenSize = asset.Size
			break
		}
	}
	if chosenURL == "" {
		for _, asset := range rel.Assets {
			name := strings.ToLower(strings.TrimSpace(asset.Name))
			if (strings.HasPrefix(name, "voq-manifest-") && strings.HasSuffix(name, ".json")) ||
				name == "nostr_golded_manifest.json" {
				chosenURL = asset.BrowserDownloadURL
				chosenSize = asset.Size
				break
			}
		}
	}
	if chosenURL == "" {
		return "", nil, errors.New("no signed manifest asset found in latest github release")
	}
	if chosenSize > MaxGitHubManifestBytes {
		return "", nil, fmt.Errorf("github manifest asset too large (%d bytes)", chosenSize)
	}
	if !isAllowedGitHubAssetURL(chosenURL, apiURL) {
		return "", nil, fmt.Errorf("rejected untrusted github manifest asset URL: %s", chosenURL)
	}

	assetReq, err := http.NewRequestWithContext(ctx, http.MethodGet, chosenURL, nil)
	if err != nil {
		return "", nil, fmt.Errorf("failed to construct manifest asset request: %w", err)
	}
	assetReq.Header.Set("User-Agent", "VOQ-Updater/1.0")

	assetResp, err := guardedClient.Do(assetReq)
	if err != nil {
		return "", nil, fmt.Errorf("failed to download github manifest asset: %w", err)
	}
	defer assetResp.Body.Close()

	if assetResp.StatusCode != http.StatusOK {
		return "", nil, fmt.Errorf("github manifest asset returned HTTP %d", assetResp.StatusCode)
	}
	if assetResp.ContentLength > MaxGitHubManifestBytes {
		return "", nil, fmt.Errorf("github manifest asset content-length exceeds limit (%d)", assetResp.ContentLength)
	}

	manifestBytes, err := readBoundedHTTPBody(assetResp.Body, MaxGitHubManifestBytes)
	if err != nil {
		return "", nil, fmt.Errorf("failed to read github manifest asset: %w", err)
	}

	rawJSON := string(manifestBytes)
	m, err := ParseManifestFromNostrEvent(rawJSON)
	if err != nil {
		return "", nil, err
	}
	if !IsManifestAllowedForBuildChannel(buildChannel, m.Channel) {
		return "", nil, fmt.Errorf("github manifest channel %q disallowed for %s build", m.Channel, buildChannel)
	}
	return rawJSON, m, nil
}
