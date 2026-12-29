package core

import (
	"context"
	"net/http"
	"strings"
	"time"

	"nostr_bbs/pkg/crypto"
	"nostr_bbs/pkg/media"
	"nostr_bbs/pkg/models"
	"nostr_bbs/pkg/onboarding"
	"nostr_bbs/pkg/p2pfile"
	"nostr_bbs/pkg/secretgroups"
	"nostr_bbs/pkg/storage"
	"nostr_bbs/pkg/updater"
	"nostr_bbs/pkg/voice"
)

// Type aliases and constants exported through the core orchestration layer so UI
// packages (mobile, gui, tui) never depend on low-level domain services directly.
type (
	LocalAccount              = models.LocalAccount
	SavedNetwork              = models.SavedNetwork
	DiscoveredUser            = onboarding.DiscoveredUser
	UpdateManifest            = updater.UpdateManifest
	UpdateChunkPayload        = updater.ChunkPayload
	UpdateArtifact            = updater.ArtifactDescriptor
	SecretGroupMessage        = secretgroups.GroupMessage
	SecretGroupVoiceRoomState = secretgroups.VoiceRoomState
	AudioDeviceInfo           = voice.AudioDeviceInfo
	FileTransferItem          = p2pfile.FileTransferItem
)

var (
	ErrSecretGroupLastAdminHandoverRequired = secretgroups.ErrLastAdminHandoverRequired
	ErrBlossomBlocked                       = media.ErrBlossomBlocked
	IsBlossomMediaURL                       = media.IsBlossomMediaURL
	IsNostrMediaURL                         = media.IsNostrMediaURL
	IsEncryptedMediaURL                     = media.IsAnyEncryptedMediaURL
)

const (
	MaxRelayMediaBytes             = media.MaxRelayMediaBytes
	FileTransferDirIncoming        = p2pfile.DirIncoming
	FileTransferDirOutgoing        = p2pfile.DirOutgoing
	FileTransferStatusPending      = p2pfile.StatusPending
	FileTransferStatusTransferring = p2pfile.StatusTransferring
	FileTransferStatusCompleted    = p2pfile.StatusCompleted
	FileTransferStatusError        = p2pfile.StatusError
	FileTransferStatusCancelled    = p2pfile.StatusCancelled
)

// --- Storage / Account / Network Facade ---

func SetBaseDataDir(dir string) {
	storage.SetBaseDataDir(dir)
}

func GetBaseDataDir() string {
	return storage.GetBaseDataDir()
}

func AddSearchBase(dir string) {
	storage.AddSearchBase(dir)
}

func SetGlobalDatabaseKey(keyHex string) {
	storage.SetGlobalDatabaseKey(keyHex)
	if strings.TrimSpace(keyHex) != "" {
		storage.PurgeLegacyPlaintextSecrets("")
	}
}

func GetAndClearDatabaseResetNotice() string {
	return storage.GetAndClearDatabaseResetNotice()
}

func GetAndClearSecurityUpgradeNotice() string {
	return storage.GetAndClearSecurityUpgradeNotice()
}

func ListLocalAccounts() ([]LocalAccount, error) {
	return storage.ListLocalAccounts()
}

func SaveLastSession(profileName, networkKey string) {
	storage.SaveLastSession(profileName, networkKey)
}

func RecreateProfileDatabase(profileName, networkKey string) error {
	return storage.RecreateProfileDatabase(profileName, networkKey)
}

func ResetDatabaseMasterKey(profileName, networkKey string) (string, error) {
	return storage.ResetDatabaseMasterKey(profileName, networkKey)
}

func DeleteLocalProfile(profileName string) error {
	return storage.DeleteLocalProfile(profileName)
}

func GetNetworkCreatorPK(netKey string) string {
	return storage.GetNetworkCreatorPK(netKey)
}

func SaveNetworkGlobal(name, key string) {
	storage.SaveNetworkGlobal(name, key)
}

func SaveNetworkGlobalWithCreator(name, key, creatorPK string) {
	storage.SaveNetworkGlobalWithCreator(name, key, creatorPK)
}

func InvalidateSavedNetworksCache() {
	storage.InvalidateSavedNetworksCache()
}

func ListSavedNetworksGlobal() []SavedNetwork {
	return storage.ListSavedNetworksGlobal()
}

func RemoveSavedNetworkGlobal(netKey string) {
	storage.RemoveSavedNetworkGlobal(netKey)
}

// CreateLocalProfileStorage initializes a new local profile database for a network
// and returns the sanitized profile name.
func CreateLocalProfileStorage(profileName, networkKey string) (string, error) {
	ps, err := storage.NewProfileStorageWithNetwork(profileName, networkKey)
	if err != nil {
		return "", err
	}
	return ps.ProfileName, nil
}

// --- Crypto / Onboarding Facade ---

func GetNpub(pubBytes []byte) string {
	return crypto.GetNpub(pubBytes)
}

func ScanExistingBBSUsers(useTor bool, timeout time.Duration) map[string]DiscoveredUser {
	return onboarding.ScanExistingBBSUsers(useTor, timeout)
}

func CheckNicknameCollision(nickname string, existingUsers map[string]DiscoveredUser) (bool, *DiscoveredUser) {
	return onboarding.CheckNicknameCollision(nickname, existingUsers)
}

// CreateProfileWithKeys creates a new profile and keypair for the specified network,
// returning its profile name, network key, and npub.
func CreateProfileWithKeys(nickname, networkKey, networkName string, existingUsers map[string]DiscoveredUser, useTor bool) (string, string, string, error) {
	ps, err := onboarding.CreateProfileWithKeys(nickname, networkKey, networkName, existingUsers, useTor)
	if err != nil {
		return "", "", "", err
	}
	return ps.ProfileName, ps.NetworkKey, ps.Config.Npub, nil
}

// --- Updater Facade ---

func SetCurrentAppVersion(code int, name string) {
	updater.SetCurrentAppVersion(code, name)
}

func GetCurrentAppVersion() (int, string) {
	return updater.GetCurrentAppVersion()
}

func CleanVersionName(v string) string {
	return updater.CleanVersionName(v)
}

func DownloadArtifactToFile(ctx context.Context, art *UpdateArtifact, destPath string, fetcher func(int) (*UpdateChunkPayload, error), onProgress func(done, total int64)) error {
	return updater.DownloadArtifactToFile(ctx, art, destPath, fetcher, onProgress)
}

func DownloadArtifactToFileWithClient(ctx context.Context, art *UpdateArtifact, destPath string, httpClient *http.Client, fetcher func(int) (*UpdateChunkPayload, error), onProgress func(done, total int64)) error {
	return updater.DownloadArtifactToFileWithClient(ctx, art, destPath, httpClient, fetcher, onProgress)
}

type UpdateDownloadOptions = updater.DownloadOptions

func DownloadArtifactToFileWithOptions(ctx context.Context, art *UpdateArtifact, destPath string, httpClient *http.Client, opts UpdateDownloadOptions, fetcher func(int) (*UpdateChunkPayload, error), onProgress func(done, total int64)) error {
	return updater.DownloadArtifactToFileWithOptions(ctx, art, destPath, httpClient, opts, fetcher, onProgress)
}

func DesktopUpdatesStagingDir(baseDataDir string) (string, error) {
	return updater.DesktopUpdatesStagingDir(baseDataDir)
}

func ApplyDesktopBinaryReplacement(targetExecPath, downloadedPath string) error {
	return updater.ApplyDesktopBinaryReplacement(targetExecPath, downloadedPath)
}

func ApplyDesktopBinaryReplacementWithHash(targetExecPath, downloadedPath, expectedSHA256 string) error {
	return updater.ApplyDesktopBinaryReplacementWithHash(targetExecPath, downloadedPath, expectedSHA256)
}

func CleanupLegacyUpdateFiles(dir string) {
	updater.CleanupLegacyUpdateFiles(dir)
}

func CleanupStagedUpdates(baseDataDir string) {
	updater.CleanupStagedUpdates(baseDataDir)
}

func RestartDesktopApplication(execPath string, args []string) error {
	return updater.RestartDesktopApplication(execPath, args)
}

// --- Voice / SecretGroups Facade ---

func GetAudioDevices() []AudioDeviceInfo {
	return voice.GetAudioDevices()
}

func GetActiveAudioDeviceNames() (string, string) {
	return voice.GetActiveAudioDeviceNames()
}

func FormatFileSize(size int64) string {
	return secretgroups.FormatFileSize(size)
}
