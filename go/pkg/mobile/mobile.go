package mobile

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"nostr_bbs/pkg/client"
	"nostr_bbs/pkg/core"
	"nostr_bbs/pkg/media"
	"nostr_bbs/pkg/models"
	"nostr_bbs/pkg/security"
)

func init() {
	security.EnableAntiDebug()
	core.SetDisableDBKeyDiskPersistence(true)
}

// Mobile types aliased to canonical core types
type MobileMessageItem = core.TreeRowItem
type MobileChatItem = core.ChatMessageItem
type MobileChatDialogItem = core.ChatDialogItem

// EventListener is implemented in Kotlin/Java to receive asynchronous events from Go Core.
type EventListener interface {
	OnNewMessage(area string, messageJSON string)
	OnIncomingDM(dmJSON string)
	OnIncomingFileOffer(offerJSON string)
	OnCallStateChanged(state string, peerNick string, duration string)
	OnCallAudioActivity(isMeSpeaking bool, isPeerSpeaking bool, myLevel int, peerLevel int)
	OnP2PTransferUpdate(fileId string, status string, progress float64, speed string)
	OnNetworkChanged(netName string, onionAddr string, torConnected bool)
	OnLogMessage(level string, message string)
}

// SecretGroupEventListener is implemented in Kotlin/Java to receive asynchronous secret group updates.
type SecretGroupEventListener interface {
	OnSecretGroupsUpdated()
	OnSecretGroupMessage(messageJSON string)
	OnSecretGroupVoiceState(voiceStateJSON string)
	OnSecretGroupVoiceAudio(pcmB64 string)
}

type mobileListenerAdapter struct {
	l EventListener
}

func (a *mobileListenerAdapter) OnNewMessage(area string, messageJSON string) {
	a.l.OnNewMessage(area, messageJSON)
}
func (a *mobileListenerAdapter) OnIncomingDM(dmJSON string) {
	a.l.OnIncomingDM(dmJSON)
}
func (a *mobileListenerAdapter) OnIncomingFileOffer(offerJSON string) {
	a.l.OnIncomingFileOffer(offerJSON)
}
func (a *mobileListenerAdapter) OnCallStateChanged(state string, peerNick string, duration string) {
	a.l.OnCallStateChanged(state, peerNick, duration)
}
func (a *mobileListenerAdapter) OnCallAudioActivity(isMeSpeaking bool, isPeerSpeaking bool, myLevel int, peerLevel int) {
	a.l.OnCallAudioActivity(isMeSpeaking, isPeerSpeaking, myLevel, peerLevel)
}
func (a *mobileListenerAdapter) OnP2PTransferUpdate(fileId string, status string, progress float64, speed string) {
	a.l.OnP2PTransferUpdate(fileId, status, progress, speed)
}
func (a *mobileListenerAdapter) OnNetworkChanged(netName string, onionAddr string, torConnected bool) {
	a.l.OnNetworkChanged(netName, onionAddr, torConnected)
}
func (a *mobileListenerAdapter) OnLogMessage(level string, message string) {
	a.l.OnLogMessage(level, message)
}

type mobileSGListenerAdapter struct {
	l SecretGroupEventListener
}

func (a *mobileSGListenerAdapter) OnSecretGroupsUpdated() {
	a.l.OnSecretGroupsUpdated()
}
func (a *mobileSGListenerAdapter) OnSecretGroupMessage(messageJSON string) {
	a.l.OnSecretGroupMessage(messageJSON)
}
func (a *mobileSGListenerAdapter) OnSecretGroupVoiceState(voiceStateJSON string) {
	a.l.OnSecretGroupVoiceState(voiceStateJSON)
}
func (a *mobileSGListenerAdapter) OnSecretGroupVoiceAudio(pcmB64 string) {
	a.l.OnSecretGroupVoiceAudio(pcmB64)
}

// UpdateListener is implemented in Kotlin/Java to receive asynchronous software update events.
type UpdateListener interface {
	OnUpdateAvailable(updateJSON string)
	OnUpdateProgress(doneBytes int64, totalBytes int64, percent int, status string)
}

type mobileUpdateListenerAdapter struct {
	l UpdateListener
}

func (a *mobileUpdateListenerAdapter) OnUpdateAvailable(updateJSON string) {
	if a.l != nil {
		a.l.OnUpdateAvailable(updateJSON)
	}
}

func (a *mobileUpdateListenerAdapter) OnUpdateProgress(doneBytes, totalBytes int64, percent int, status string) {
	if a.l != nil {
		a.l.OnUpdateProgress(doneBytes, totalBytes, percent, status)
	}
}

// Engine encapsulates the mobile lifecycle of the Nostr GoldED core,
// delegating business logic to core.Engine.
type Engine struct {
	mu          sync.RWMutex
	core        *core.Engine
	client      *client.NostrClient
	cachedUsers    map[string]core.DiscoveredUser
	adapters       map[EventListener]core.EventListener
	sgAdapters     map[SecretGroupEventListener]core.SecretGroupEventListener
	updateListener UpdateListener
}

var (
	globalEngine *Engine
	engineOnce   sync.Once
)

// GetEngine returns the global singleton mobile engine instance.
func GetEngine() *Engine {
	engineOnce.Do(func() {
		globalEngine = &Engine{
			core:        core.GetGlobalEngine(),
			cachedUsers: make(map[string]core.DiscoveredUser),
			adapters:    make(map[EventListener]core.EventListener),
			sgAdapters:  make(map[SecretGroupEventListener]core.SecretGroupEventListener),
		}
		globalEngine.syncClient()
	})
	return globalEngine
}

// ResetGlobalEngine resets the global singleton mobile engine.
func ResetGlobalEngine() {
	if globalEngine != nil {
		globalEngine.Close()
		globalEngine = nil
	}
	engineOnce = sync.Once{}
}

// NewEngine creates a new standalone mobile engine instance.
func NewEngine() *Engine {
	eng := &Engine{
		core:        core.NewEmptyEngine(),
		cachedUsers: make(map[string]core.DiscoveredUser),
		adapters:    make(map[EventListener]core.EventListener),
		sgAdapters:  make(map[SecretGroupEventListener]core.SecretGroupEventListener),
	}
	eng.syncClient()
	return eng
}

func (e *Engine) ensureCore() {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.core == nil {
		e.core = core.NewEmptyEngine()
	}
	if e.cachedUsers == nil {
		e.cachedUsers = make(map[string]core.DiscoveredUser)
	}
	if e.adapters == nil {
		e.adapters = make(map[EventListener]core.EventListener)
	}
	if e.sgAdapters == nil {
		e.sgAdapters = make(map[SecretGroupEventListener]core.SecretGroupEventListener)
	}
}

func (e *Engine) syncClient() {
	if e.core != nil {
		e.client = e.core.Client()
	}
}

func (e *Engine) Client() *client.NostrClient {
	if e.core != nil {
		return e.core.Client()
	}
	return e.client
}

// RegisterListener registers an EventListener to receive mobile events.
func (e *Engine) RegisterListener(l EventListener) {
	if l == nil {
		return
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.adapters == nil {
		e.adapters = make(map[EventListener]core.EventListener)
	}
	if _, exists := e.adapters[l]; !exists {
		adapter := &mobileListenerAdapter{l: l}
		e.adapters[l] = adapter
		e.core.RegisterListener(adapter)
	}
}

// UnregisterListener unregisters an EventListener.
func (e *Engine) UnregisterListener(l EventListener) {
	if l == nil {
		return
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if adapter, exists := e.adapters[l]; exists {
		e.core.UnregisterListener(adapter)
		delete(e.adapters, l)
	}
}

// RegisterSecretGroupListener registers a SecretGroupEventListener.
func (e *Engine) RegisterSecretGroupListener(l SecretGroupEventListener) {
	if l == nil {
		return
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.sgAdapters == nil {
		e.sgAdapters = make(map[SecretGroupEventListener]core.SecretGroupEventListener)
	}
	if _, exists := e.sgAdapters[l]; !exists {
		adapter := &mobileSGListenerAdapter{l: l}
		e.sgAdapters[l] = adapter
		e.core.RegisterSecretGroupListener(adapter)
	}
}

// UnregisterSecretGroupListener unregisters a SecretGroupEventListener.
func (e *Engine) UnregisterSecretGroupListener(l SecretGroupEventListener) {
	if l == nil {
		return
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if adapter, exists := e.sgAdapters[l]; exists {
		e.core.UnregisterSecretGroupListener(adapter)
		delete(e.sgAdapters, l)
	}
}

// SetBaseDataDir sets the absolute base directory for all profile data and databases globally.
func SetBaseDataDir(dir string) {
	if dir == "" {
		return
	}
	core.SetBaseDataDir(dir)
}

// SetBaseDataDir sets the absolute base directory on the engine instance and globally in core.
func (e *Engine) SetBaseDataDir(dir string) {
	if dir == "" {
		return
	}
	core.SetBaseDataDir(dir)
	if e.core != nil {
		e.core.SetDataDir(dir)
	}
}

// AddSearchBase registers an additional search path for account databases and configs.
func (e *Engine) AddSearchBase(dir string) {
	core.AddSearchBase(dir)
}

// AddSearchBase registers an additional search path for account databases and configs globally.
func AddSearchBase(dir string) {
	core.AddSearchBase(dir)
}

// Init sets base directories and attaches primary listener.
func (e *Engine) Init(dataDir, cacheDir string, listener EventListener) error {
	e.ensureCore()
	if dataDir != "" {
		core.SetBaseDataDir(dataDir)
		core.AddSearchBase(dataDir)
	}
	var coreListener core.EventListener
	if listener != nil {
		e.mu.Lock()
		if e.adapters == nil {
			e.adapters = make(map[EventListener]core.EventListener)
		}
		adapter := &mobileListenerAdapter{l: listener}
		e.adapters[listener] = adapter
		coreListener = adapter
		e.mu.Unlock()
	}
	err := e.core.Init(dataDir, cacheDir, coreListener)
	e.syncClient()
	return err
}

// Close gracefully closes all active sessions.
func (e *Engine) Close() {
	if e.core != nil {
		e.core.Close()
	}
	e.syncClient()
}

// SelectAccount logs into an existing profile and starts subsystems.
func (e *Engine) SelectAccount(nickname, netName, netKey string) error {
	err := e.core.SelectAccount(nickname, netName, netKey)
	e.syncClient()
	return err
}

// RecreateDatabase resets and recreates a corrupted database cleanly with the master key.
func (e *Engine) RecreateDatabase(profileName, networkKey string) error {
	err := e.core.RecreateDatabase(profileName, networkKey)
	e.syncClient()
	return err
}

// ResetDatabaseMasterKey generates a new master key and re-initializes the database.
func (e *Engine) ResetDatabaseMasterKey(profileName, networkKey string) (string, error) {
	key, err := e.core.ResetDatabaseMasterKey(profileName, networkKey)
	e.syncClient()
	return key, err
}

// CreateAccount registers a new profile and switches to it.
func (e *Engine) CreateAccount(nickname, netName, netKey string) (string, error) {
	res, err := e.core.CreateAccount(nickname, netName, netKey)
	e.syncClient()
	return res, err
}

// CreateAccountWithKey registers or imports a profile with an optional private key (nsec or hex) and switches to it.
func (e *Engine) CreateAccountWithKey(nickname, privKeyOrNsec, netName, netKey string) (string, error) {
	res, err := e.core.CreateAccountWithKey(nickname, privKeyOrNsec, netName, netKey)
	e.syncClient()
	return res, err
}

// RenameAccount renames a local profile (nickname == profile name) across all networks where it exists.
func (e *Engine) RenameAccount(oldNick, newNick string) error {
	err := e.core.RenameAccount(oldNick, newNick)
	e.syncClient()
	return err
}

// SwitchNetwork switches active mesh ecosystem.
func (e *Engine) SwitchNetwork(netKey string) error {
	err := e.core.SwitchNetwork(netKey)
	e.syncClient()
	return err
}

// SwitchProfile switches active profile.
func (e *Engine) SwitchProfile(profileName, networkKey string) error {
	err := e.core.SwitchProfile(profileName, networkKey)
	e.syncClient()
	return err
}

func (e *Engine) extractImageAndAttachment(m *models.Message) (bool, string, string, string) {
	return core.ExtractImageAndAttachment(m)
}

func (e *Engine) ResumeApp() {
	e.core.ResumeApp()
}

func (e *Engine) Resume() {
	e.core.Resume()
}

func (e *Engine) EnterLowPowerMode() {
	if e != nil && e.core != nil {
		e.core.EnterLowPowerMode()
	}
}

func (e *Engine) ExitLowPowerMode() {
	if e != nil && e.core != nil {
		e.core.ExitLowPowerMode()
	}
}

func (e *Engine) TouchUserActivity() {
	if e != nil && e.core != nil {
		e.core.TouchUserActivity()
	}
}

func (e *Engine) IsMaintenanceActive() bool {
	if e != nil && e.core != nil {
		return e.core.IsMaintenanceActive()
	}
	return false
}

func (e *Engine) SetMeteredNetwork(metered bool) {
	if e != nil && e.core != nil {
		e.core.SetMeteredNetwork(metered)
	}
}

// SetMeteredNetwork configures whether the connection is metered globally.
func SetMeteredNetwork(metered bool) {
	GetEngine().SetMeteredNetwork(metered)
}

func (e *Engine) IsClientActive() bool {
	return e.core.IsClientActive()
}

func (e *Engine) GetCurrentProfile() string {
	return e.core.GetCurrentProfile()
}

func (e *Engine) GetMyNpub() string {
	return e.core.GetMyNpub()
}

func (e *Engine) GetMyPubKey() string {
	return e.core.GetMyPubKey()
}

func (e *Engine) ReconnectRelays() {
	e.core.ReconnectRelays()
}

func (e *Engine) ScanNetworkUsers() {
	if e.core != nil {
		e.core.ScanNetworkUsers()
	}
}

func (e *Engine) CheckNicknameCollisionJSON(nickname string) string {
	return e.core.CheckNicknameCollisionJSON(nickname)
}

func (e *Engine) GetDiscoveredUsersJSON() string {
	return e.core.GetDiscoveredUsersJSON()
}

func (e *Engine) AddDiscoveredUser(u core.DiscoveredUser) {
	e.mu.Lock()
	if e.cachedUsers == nil {
		e.cachedUsers = make(map[string]core.DiscoveredUser)
	}
	e.cachedUsers[strings.ToLower(u.Nick)] = u
	e.mu.Unlock()
	if e.core != nil {
		e.core.AddDiscoveredUser(u)
	}
}

func (e *Engine) ListAccountsJSON() string {
	return e.core.ListAccountsJSON()
}

func (e *Engine) DeleteAccount(profileName string) error {
	return e.core.DeleteAccount(profileName)
}

func (e *Engine) ToggleThreadFold(threadKey string) bool {
	return e.core.ToggleThreadFold(threadKey)
}

func (e *Engine) GetAreasJSON() string {
	return e.core.GetAreasJSON()
}

func (e *Engine) CreateArea(name, desc string) error {
	return e.core.CreateArea(name, desc)
}

func (e *Engine) SyncAreasToNostr() error {
	return e.core.SyncAreasToNostr()
}

func (e *Engine) SelectArea(area string) error {
	return e.core.SelectArea(area)
}

func (e *Engine) GetVisibleTreeVersion() int64 {
	return e.core.GetVisibleTreeVersion()
}

func (e *Engine) GetMessagesJSONIfChanged(area string, clientVersion int64) string {
	return e.core.GetMessagesJSONIfChanged(area, clientVersion)
}

func (e *Engine) GetMessagesJSON(area string) string {
	return e.core.GetMessagesJSON(area)
}

func (e *Engine) GetThreadMessagesJSON(area string, threadKey string) string {
	return e.core.GetThreadMessagesJSON(area, threadKey)
}

func (e *Engine) GetChatHistoryResponseJSON(chatType, target string) string {
	return e.core.GetChatHistoryResponseJSON(chatType, target)
}

func (e *Engine) GetChatHistoryJSON(chatType, target string) string {
	return e.core.GetChatHistoryJSON(chatType, target)
}

func (e *Engine) GetChatHistoryMessagesJSON(chatType, target string) string {
	return e.core.GetChatHistoryMessagesJSON(chatType, target)
}

func (e *Engine) SendChatMessage(chatType, target, text, attachPath string) error {
	return e.core.SendChatMessage(chatType, target, text, attachPath)
}

func (e *Engine) SendChatMessageWithReply(chatType, target, text, attachPath, replyToID, replyNick, replySnippet string, replyPartial bool) error {
	return e.core.SendChatMessageWithReply(chatType, target, text, attachPath, replyToID, replyNick, replySnippet, replyPartial)
}

func (e *Engine) ForwardEchoMessageToDM(target, area, eventID, author, subject, originalBody, commentary, attachRef string) error {
	return e.core.ForwardEchoMessageToDM(target, area, eventID, author, subject, originalBody, commentary, attachRef)
}

func (e *Engine) SecretGroupSendMessageWithReply(groupID, text, replyToID, replyNick, replySnippet string, replyPartial bool) string {
	return e.core.SecretGroupSendMessageWithReply(groupID, text, replyToID, replyNick, replySnippet, replyPartial)
}

// PrepareOutboundImageFile validates, strips EXIF, auto-compresses oversized images, and writes to a private staged file.
// Returns JSON: {"ok":true,"path":"...","name":"...","mime_type":"...","compressed":true/false,"size":1234}
func (e *Engine) PrepareOutboundImageFile(srcPath string) string {
	raw, err := os.ReadFile(srcPath)
	if err != nil {
		b, _ := json.Marshal(map[string]interface{}{"ok": false, "error": err.Error()})
		return string(b)
	}
	stagedPath, name, _, mime, comp, sz, err := media.StageOutboundImageBytes(raw, filepath.Base(srcPath))
	if err != nil {
		b, _ := json.Marshal(map[string]interface{}{"ok": false, "error": err.Error()})
		return string(b)
	}
	b, _ := json.Marshal(map[string]interface{}{
		"ok":         true,
		"path":       stagedPath,
		"name":       name,
		"mime_type":  mime,
		"compressed": comp,
		"size":       sz,
	})
	return string(b)
}

func (e *Engine) DiscardStagedImage(path string) {
	media.DiscardStagedImage(path)
}

func (e *Engine) GetChatDialogsJSON() string {
	return e.core.GetChatDialogsJSON()
}

func (e *Engine) CloseActiveChatPeer() {
	if e != nil && e.core != nil {
		e.core.CloseActiveChatPeer()
	}
}

func (e *Engine) CloseChat() {
	if e != nil && e.core != nil {
		e.core.CloseChat()
	}
}

func (e *Engine) ResolveTargetPubkey(target string) string {
	return e.core.ResolveTargetPubkey(target)
}

func (e *Engine) SetPrivacyOptions(giftWrap, burnOnRead, ephemeral bool) {
	e.core.SetPrivacyOptions(giftWrap, burnOnRead, ephemeral)
}

func (e *Engine) ToggleGiftWrapMode() bool {
	return e.core.ToggleGiftWrapMode()
}

func (e *Engine) ToggleEphemeralMode() bool {
	return e.core.ToggleEphemeralMode()
}

func (e *Engine) ToggleBurnOnReadMode() bool {
	return e.core.ToggleBurnOnReadMode()
}

func (e *Engine) GetPrivacyOptionsJSON() string {
	return e.core.GetPrivacyOptionsJSON()
}

func (e *Engine) GetIncomingDMNotificationJSON() string {
	return e.core.GetIncomingDMNotificationJSON()
}

func (e *Engine) ClearIncomingDMNotification() {
	e.core.ClearIncomingDMNotification()
}

func (e *Engine) SendMessage(area, target, subject, body string, isPrivate bool, replyToID, attachPath string) error {
	return e.core.SendMessage(area, target, subject, body, isPrivate, replyToID, attachPath)
}

func (e *Engine) RetryMessage(msgID string) error {
	return e.core.RetryMessage(msgID)
}

func (e *Engine) RetryOutbox() {
	e.core.RetryOutbox()
}

func (e *Engine) DeleteMessage(msgID string) error {
	return e.core.DeleteMessage(msgID)
}

func (e *Engine) PurgeMessages(area string, days int, keepOwn bool) (int, error) {
	return e.core.PurgeMessages(area, days, keepOwn)
}

func (e *Engine) PinMessage(area, msgID string) error {
	return e.core.PinMessage(area, msgID)
}

func (e *Engine) UnpinMessage(area string) error {
	return e.core.UnpinMessage(area)
}

func (e *Engine) IsAreaModerator(area string) bool {
	return e.core.IsAreaModerator(area)
}

func (e *Engine) MarkMessageAsRead(msgID string) {
	e.core.MarkMessageAsRead(msgID)
}

func (e *Engine) MarkThreadAsRead(area, threadKey string) {
	e.core.MarkThreadAsRead(area, threadKey)
}

func (e *Engine) DownloadMedia(mediaURL string, allowDirect bool) (string, error) {
	return e.core.DownloadMedia(mediaURL, allowDirect)
}

func (e *Engine) DownloadMediaWithConfirm(mediaURL string, allowDirect bool, confirmLarge bool) (string, error) {
	return e.core.DownloadMediaWithConfirm(mediaURL, allowDirect, confirmLarge)
}

func (e *Engine) IsTorAvailable() bool {
	return e.core.IsTorAvailable()
}

func (e *Engine) IsTorRunning() bool {
	return e.core.IsTorRunning()
}

func (e *Engine) IsTorEnabled() bool {
	return e.core.IsTorEnabled()
}

func (e *Engine) GetTorProxyAddr() string {
	return e.core.GetTorProxyAddr()
}

func (e *Engine) ToggleTor() bool {
	return e.core.ToggleTor()
}

func (e *Engine) SetTorEnabled(enabled bool) {
	e.core.SetTorEnabled(enabled)
}

func (e *Engine) SetAllowDirectFallback(allow bool) {
	e.core.SetAllowDirectFallback(allow)
}

func (e *Engine) IsDirectFallbackAllowed() bool {
	return e.core.IsDirectFallbackAllowed()
}

func (e *Engine) GetPrivacyMode() string {
	return e.core.GetPrivacyMode()
}

func (e *Engine) IsPrivacyModeConfigured() bool {
	return e.core.IsPrivacyModeConfigured()
}

func (e *Engine) SetPrivacyMode(mode string) error {
	return e.core.SetPrivacyMode(mode)
}

func (e *Engine) GetEchoSignatureSettingsJSON() string {
	return e.core.GetEchoSignatureSettingsJSON()
}

func (e *Engine) SetEchoSignatureSettings(randomEnabled bool, customText string) error {
	return e.core.SetEchoSignatureSettings(randomEnabled, customText)
}

func (e *Engine) CanSendOverCurrentTransport() bool {
	return e.core.CanSendOverCurrentTransport()
}

func (e *Engine) CheckClockSkewJSON() string {
	return e.core.CheckClockSkewJSON()
}

func (e *Engine) GetClockStatusJSON() string {
	return e.core.GetClockStatusJSON()
}

func (e *Engine) UploadMedia(filePath string) (string, error) {
	return e.core.UploadMedia(filePath)
}

func (e *Engine) DeleteThread(threadKey string) error {
	return e.core.DeleteThread(threadKey)
}

func (e *Engine) DeleteMessageBranch(msgID string) error {
	return e.core.DeleteMessageBranch(msgID)
}

func (e *Engine) DeleteChatHistory(peerPK string) error {
	ok, msg, _ := e.core.DeleteChatHistory(peerPK)
	if !ok {
		return errors.New(msg)
	}
	return nil
}

func (e *Engine) ClearAllChatHistory() error {
	ok, msg, _ := e.core.ClearAllChatHistory()
	if !ok {
		return errors.New(msg)
	}
	return nil
}

func (e *Engine) ResetRatchetSession(peerPK string) error {
	return e.core.ResetRatchetSession(peerPK)
}

func (e *Engine) SaveAttachment(msgID string, customDestDir string) string {
	return e.core.SaveAttachment(msgID, customDestDir, nil)
}

func (e *Engine) SaveAttachmentWithConfirm(msgID string, customDestDir string, confirmLarge bool) string {
	return e.core.SaveAttachmentWithConfirm(msgID, customDestDir, confirmLarge, nil)
}

func (e *Engine) AddContact(nick, addr string) error {
	ok, msg := e.core.AddContact(nick, addr)
	if !ok {
		return errors.New(msg)
	}
	return nil
}

func (e *Engine) DeleteContact(pubkey string) error {
	ok, msg := e.core.DeleteContact(pubkey)
	if !ok {
		return errors.New(msg)
	}
	return nil
}

func (e *Engine) CleanupContactsWithoutChat() int {
	return e.core.CleanupContactsWithoutChat()
}

func (e *Engine) GetContactsJSON() string {
	return e.core.GetContactsJSON()
}

func (e *Engine) IsContactOrHasChat(peerPK string) bool {
	return e.core.IsContactOrHasChat(peerPK)
}

func (e *Engine) BlockAuthor(pubkey, nick, reason, area string, asModerator bool) error {
	return e.core.BlockAuthor(pubkey, nick, reason, area, asModerator)
}

func (e *Engine) UnblockAuthor(pubkey string) error {
	return e.core.UnblockAuthor(pubkey)
}

func (e *Engine) GetBlockedUsersJSON() string {
	return e.core.GetBlockedUsersJSON()
}

func (e *Engine) ToggleApplyModeratorBans() bool {
	return e.core.ToggleApplyModeratorBans()
}

func (e *Engine) GetRecommendedCallMode() string {
	return e.core.GetRecommendedCallMode()
}

func (e *Engine) ProbePeerCapabilities(nick string) {
	e.core.ProbePeerCapabilities(nick)
}

func (e *Engine) GetCallCompatibilityMatrixJSON(nick string) string {
	return e.core.GetCallCompatibilityMatrixJSON(nick)
}

func (e *Engine) StartVoiceCall(nick, mode string) bool {
	return e.core.StartVoiceCall(nick, mode)
}

func (e *Engine) AcceptIncomingCall() bool {
	return e.core.AcceptIncomingCall()
}

func (e *Engine) EndVoiceCall() {
	e.core.EndVoiceCall()
}

func (e *Engine) ToggleCallForcedCodec() string {
	e.ensureCore()
	return e.core.ToggleCallForcedCodec()
}

func (e *Engine) GetIncomingCallJSON() string {
	return e.core.GetIncomingCallJSON()
}

func (e *Engine) SetMute(muted bool) {
	e.core.SetMute(muted)
}

func (e *Engine) PushAudioInput(pcm []byte) {
	e.core.PushAudioInput(pcm)
}

func (e *Engine) SetVoiceScrambler(mode string) {
	e.ensureCore()
	e.core.SetVoiceScrambler(mode)
}

func (e *Engine) GetVoiceScrambler() string {
	e.ensureCore()
	return e.core.GetVoiceScrambler()
}

func (e *Engine) CycleVoiceScrambler() string {
	e.ensureCore()
	return e.core.CycleVoiceScrambler()
}

func (e *Engine) CycleVoiceRelay() string {
	e.ensureCore()
	return e.core.CycleVoiceRelay()
}

func (e *Engine) PollAudioOutput() []byte {
	e.ensureCore()
	return e.core.PollAudioOutput()
}

func (e *Engine) GetCallStatusJSON() string {
	e.ensureCore()
	return e.core.GetCallStatusJSON()
}

func (e *Engine) ToggleASCIIVideo(enabled bool) string {
	e.ensureCore()
	return e.core.ToggleASCIIVideo(enabled)
}

func (e *Engine) GetASCIIVideoStateJSON() string {
	e.ensureCore()
	return e.core.GetASCIIVideoStateJSON()
}

func (e *Engine) GetASCIIFrameJSON() string {
	e.ensureCore()
	return e.core.GetASCIIFrameJSON()
}

func (e *Engine) PushASCIICameraFrame(y []byte, w, h, rowStride int) {
	e.ensureCore()
	e.core.PushASCIICameraFrame(y, w, h, rowStride)
}

func (e *Engine) SendP2PFile(targetPK, filePath, msgText string) error {
	return e.core.SendP2PFile(targetPK, filePath, msgText)
}

func (e *Engine) GetIncomingFileOffer() string {
	return e.core.GetIncomingFileOfferJSON()
}

func (e *Engine) AcceptFileOffer(sessionID string) error {
	return e.core.AcceptFileOffer(sessionID)
}

func (e *Engine) RejectFileOffer(sessionID string) error {
	return e.core.RejectFileOffer(sessionID)
}

func (e *Engine) CancelTransfer(sessionID string) error {
	return e.core.CancelTransfer(sessionID)
}

func (e *Engine) RetryTransfer(sessionID string) error {
	return e.core.RetryTransfer(sessionID)
}

func (e *Engine) DeleteTransfer(sessionID string) error {
	return e.core.DeleteTransfer(sessionID)
}

func (e *Engine) CheckBlossomAvailability() string {
	e.ensureCore()
	return e.core.CheckBlossomAvailabilityJSON()
}

func (e *Engine) GetMediaTransportMode() string {
	e.ensureCore()
	return e.core.GetMediaTransportMode()
}

func (e *Engine) SetMediaTransportMode(mode string) error {
	e.ensureCore()
	return e.core.SetMediaTransportMode(mode)
}

func (e *Engine) RequestMediaViaRelays(msgID string) error {
	e.ensureCore()
	return e.core.RequestMediaViaRelays(msgID)
}

func (e *Engine) GetFileTransfers(direction string) string {
	return e.core.GetFileTransfersJSON(direction)
}

func (e *Engine) ClearActiveFileProgress() {
	e.core.ClearActiveFileProgress()
}

func (e *Engine) GetActiveFileProgress() string {
	return e.core.GetActiveFileProgressJSON()
}

func (e *Engine) AddSavedNetwork(name, key string) string {
	return e.core.AddSavedNetwork(name, key)
}

func (e *Engine) RemoveSavedNetwork(netKey string) string {
	return e.core.RemoveSavedNetwork(netKey)
}

func (e *Engine) GetNetworksJSON() string {
	return e.core.GetNetworksJSON()
}

func (e *Engine) GetDefaultNetworkConfig(lang string) string {
	return e.core.GetDefaultNetworkConfig(lang)
}

func GetDefaultNetworkConfig(lang string) string {
	return GetEngine().GetDefaultNetworkConfig(lang)
}

func (e *Engine) BuildSecretNetworkInvite(name, key string) (string, error) {
	return e.core.BuildSecretNetworkInvite(name, key)
}

func BuildSecretNetworkInvite(name, key string) (string, error) {
	return GetEngine().BuildSecretNetworkInvite(name, key)
}

func (e *Engine) JoinSecretNetworkFromLink(uri string) string {
	return e.core.JoinSecretNetworkFromLink(uri)
}

func JoinSecretNetworkFromLink(uri string) string {
	return GetEngine().JoinSecretNetworkFromLink(uri)
}

func (e *Engine) SecretGroupsListJSON() string {
	return e.core.SecretGroupsListJSON()
}

func (e *Engine) SecretGroupCreate(title string) string {
	return e.core.SecretGroupCreate(title)
}

func (e *Engine) SecretGroupCreateV2(title string) string {
	return e.core.SecretGroupCreateV2(title)
}

func (e *Engine) SecretGroupUpgradeToV2(groupID string) string {
	return e.core.SecretGroupUpgradeToV2(groupID)
}

func (e *Engine) SecretGroupEnableEnvSig(groupID string) string {
	return e.core.SecretGroupEnableEnvSig(groupID)
}

func (e *Engine) SecretGroupPromoteAdmin(groupID, memberPK string) string {
	return e.core.SecretGroupPromoteAdmin(groupID, memberPK)
}

func (e *Engine) SecretGroupDemoteAdmin(groupID, memberPK string) string {
	return e.core.SecretGroupDemoteAdmin(groupID, memberPK)
}

func (e *Engine) SecretGroupRemoveMember(groupID, memberPK string) string {
	return e.core.SecretGroupRemoveMember(groupID, memberPK)
}

func (e *Engine) SecretGroupInvite(groupID, recipientPK string) string {
	return e.core.SecretGroupInvite(groupID, recipientPK)
}

func (e *Engine) SecretGroupIsLastAdmin(groupID string) bool {
	return e.core.SecretGroupIsLastAdmin(groupID)
}

func (e *Engine) SecretGroupLeave(groupID string) string {
	return e.core.SecretGroupLeave(groupID)
}

func (e *Engine) SecretGroupForceLeave(groupID string) string {
	return e.core.SecretGroupForceLeave(groupID)
}

func (e *Engine) SecretGroupMessagesJSON(groupID string) string {
	return e.core.SecretGroupMessagesJSON(groupID)
}

func (e *Engine) SecretGroupSendMessage(groupID, text string) string {
	return e.core.SecretGroupSendMessage(groupID, text)
}

func (e *Engine) SecretGroupSendFile(groupID, filePath string) string {
	return e.core.SecretGroupSendFile(groupID, filePath)
}

func (e *Engine) SecretGroupDownloadFile(groupID, streamID string) string {
	return e.core.SecretGroupDownloadFile(groupID, streamID)
}

func (e *Engine) SecretGroupJoinVoice(groupID string) string {
	return e.core.SecretGroupJoinVoice(groupID)
}

func (e *Engine) SecretGroupJoinVoiceWithOptions(groupID string, forceCodec2 bool) string {
	return e.core.SecretGroupJoinVoiceWithOptions(groupID, forceCodec2)
}

func (e *Engine) SecretGroupToggleForcedCodec() string {
	return e.core.SecretGroupToggleForcedCodec()
}

func (e *Engine) SecretGroupLeaveVoice() string {
	return e.core.SecretGroupLeaveVoice()
}

func (e *Engine) SecretGroupVoiceStateJSON() string {
	return e.core.SecretGroupVoiceStateJSON()
}

func (e *Engine) SecretGroupCycleVoiceScrambler() string {
	return e.core.SecretGroupCycleVoiceScrambler()
}

func (e *Engine) SecretGroupSetMute(muted bool) string {
	return e.core.SecretGroupSetMute(muted)
}

func (e *Engine) SecretGroupToggleMute() bool {
	return e.core.SecretGroupToggleMute()
}

func (e *Engine) SecretGroupSetPTT(active bool) string {
	return e.core.SecretGroupSetPTT(active)
}

func (e *Engine) SecretGroupSetPTTMode(enabled bool) string {
	return e.core.SecretGroupSetPTTMode(enabled)
}

func (e *Engine) SecretGroupTogglePTTMode() bool {
	return e.core.SecretGroupTogglePTTMode()
}

func (e *Engine) SecretGroupEncodeVoiceChunk(pcmB64 string) string {
	return e.core.SecretGroupEncodeVoiceChunk(pcmB64)
}

// SetDatabaseKey sets the database master encryption key globally (called from Android KeyStore).
func SetDatabaseKey(keyHex string) {
	core.SetGlobalDatabaseKey(keyHex)
}

func (e *Engine) SetDatabaseKey(keyHex string) {
	if e != nil && e.core != nil {
		e.core.SetDatabaseKey(keyHex)
	} else {
		core.SetGlobalDatabaseKey(keyHex)
	}
}

func (e *Engine) ResolveProfileDBPath(profileName, netKey string) string {
	return e.core.ResolveProfileDBPath(profileName, netKey)
}

func (e *Engine) SetProfileDatabaseKey(profileName, netKey, keyHex string) error {
	return e.core.SetProfileDEKHex(profileName, netKey, keyHex)
}

func (e *Engine) RekeyAndSetProfileDatabaseKey(profileName, netKey, keyHex string) error {
	return e.core.RekeyAndSetProfileDEKHex(profileName, netKey, keyHex)
}

func (e *Engine) SetProfileRecoveryPassword(profileName, netKey, recoveryPassphrase string) error {
	return e.core.SetProfileRecoveryPassword(profileName, netKey, recoveryPassphrase)
}

func (e *Engine) ClearProfileDatabaseKey(profileName, netKey string) {
	e.core.ClearProfileDEKForProfile(profileName, netKey)
}

func (e *Engine) CreateAccountDeferred(nickname, privKeyOrNsec, netName, netKey string) (string, error) {
	return e.core.CreateAccountDeferred(nickname, privKeyOrNsec, netName, netKey)
}

func (e *Engine) FinalizeProfileSecuritySetup(profileName, netKey, rawPolicyJSON, passphrase, recoveryPassphrase string) error {
	return e.core.FinalizeProfileSecuritySetup(profileName, netKey, rawPolicyJSON, passphrase, recoveryPassphrase)
}

func (e *Engine) GetProfileSecurityPolicyJSON() string {
	return e.core.GetProfileSecurityPolicyJSON()
}

func (e *Engine) SetProfileSecurityPolicyJSON(rawJSON string) error {
	return e.core.SetProfileSecurityPolicyJSON(rawJSON)
}

func (e *Engine) LockActiveProfile() {
	e.core.LockActiveProfile()
}

func (e *Engine) UnlockProfileWithPassphrase(profileName, netKey, passphrase string) error {
	return e.core.UnlockProfileWithPassphrase(profileName, netKey, passphrase)
}

func (e *Engine) UnlockProfileWithRecovery(profileName, netKey, recoveryPassphrase string) error {
	return e.core.UnlockProfileWithRecovery(profileName, netKey, recoveryPassphrase)
}

func (e *Engine) IsProfileLocked(profileName, netKey string) bool {
	return e.core.IsProfileLocked(profileName, netKey)
}

func (e *Engine) GetProfileLockInfoJSON(profileName, netKey string) string {
	return e.core.GetProfileLockInfoJSON(profileName, netKey)
}

// GetAndClearDatabaseResetNotice returns any pending alert about databases that had to be reset due to bad encryption keys.
func (e *Engine) GetAndClearDatabaseResetNotice() string {
	return core.GetAndClearDatabaseResetNotice()
}

// GetAndClearDatabaseResetNotice returns any pending alert about databases that had to be reset globally.
func GetAndClearDatabaseResetNotice() string {
	return core.GetAndClearDatabaseResetNotice()
}

// GetAndClearSecurityUpgradeNotice returns any pending alert about security upgrade migrations.
func (e *Engine) GetAndClearSecurityUpgradeNotice() string {
	return core.GetAndClearSecurityUpgradeNotice()
}

// GetAndClearSecurityUpgradeNotice returns any pending alert about security upgrade migrations globally.
func GetAndClearSecurityUpgradeNotice() string {
	return core.GetAndClearSecurityUpgradeNotice()
}

// TriggerManualRefresh triggers an aggressive synchronization cycle across all relays and secret groups.
func (e *Engine) TriggerManualRefresh() {
	if e != nil && e.core != nil {
		e.core.TriggerManualRefresh()
	}
}

// TriggerManualRefresh triggers an aggressive synchronization cycle on the global engine.
func TriggerManualRefresh() {
	GetEngine().TriggerManualRefresh()
}

// ==========================================
// Network Directory
// ==========================================

func (e *Engine) PublishToDirectory(nick, about string) string {
	if e == nil || e.core == nil {
		return "engine not initialized"
	}
	ok, errStr := e.core.PublishToDirectory(nick, about)
	if !ok && errStr == "" {
		return "failed to publish to directory"
	}
	return errStr
}

func PublishToDirectory(nick, about string) string {
	return GetEngine().PublishToDirectory(nick, about)
}

func (e *Engine) RemoveFromDirectory() string {
	if e == nil || e.core == nil {
		return "engine not initialized"
	}
	ok, errStr := e.core.RemoveFromDirectory()
	if !ok && errStr == "" {
		return "failed to remove from directory"
	}
	return errStr
}

func RemoveFromDirectory() string {
	return GetEngine().RemoveFromDirectory()
}

func (e *Engine) GetDirectoryJSON() string {
	if e == nil || e.core == nil {
		return "[]"
	}
	return e.core.GetDirectoryJSON()
}

func GetDirectoryJSON() string {
	return GetEngine().GetDirectoryJSON()
}

func (e *Engine) IsSelfInDirectory() bool {
	if e == nil || e.core == nil {
		return false
	}
	return e.core.IsSelfInDirectory()
}

func IsSelfInDirectory() bool {
	return GetEngine().IsSelfInDirectory()
}

func (e *Engine) FetchDirectory() {
	if e == nil || e.core == nil {
		return
	}
	e.core.FetchDirectory()
}

func FetchDirectory() {
	GetEngine().FetchDirectory()
}

func (e *Engine) SetUpdateListener(l UpdateListener) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.updateListener = l
	if e.core != nil && l != nil {
		e.core.RegisterUpdateListener(&mobileUpdateListenerAdapter{l: l})
	}
}

func (e *Engine) GetUpdateStatusJSON() string {
	if e == nil || e.core == nil {
		return "{}"
	}
	s, err := e.core.GetUpdateStatusJSON()
	if err != nil {
		return "{}"
	}
	return s
}

func (e *Engine) CheckForUpdates() {
	if e != nil && e.core != nil {
		e.core.CheckForUpdates()
	}
}

func (e *Engine) DismissUpdate(versionCode int) {
	if e != nil && e.core != nil {
		e.core.DismissUpdate(versionCode)
	}
}

func (e *Engine) IngestUpdateManifest(manifestJSON string) error {
	if e == nil || e.core == nil {
		return errors.New("engine not initialized")
	}
	return e.core.IngestUpdateManifest(manifestJSON)
}

func (e *Engine) DownloadAndStageUpdate(internalDir string) (string, error) {
	if e == nil || e.core == nil {
		return "", errors.New("engine not initialized")
	}
	onProgress := func(done, total int64, percent int, status string) {
		e.mu.RLock()
		l := e.updateListener
		e.mu.RUnlock()
		if l != nil {
			l.OnUpdateProgress(done, total, percent, status)
		}
	}
	return e.core.DownloadAndInstallUpdate(internalDir, onProgress)
}

func SetUpdateListener(l UpdateListener) {
	GetEngine().SetUpdateListener(l)
}

func GetUpdateStatusJSON() string {
	return GetEngine().GetUpdateStatusJSON()
}

func CheckForUpdates() {
	GetEngine().CheckForUpdates()
}

func DismissUpdate(versionCode int) {
	GetEngine().DismissUpdate(versionCode)
}

func DownloadAndStageUpdate(internalDir string) (string, error) {
	return GetEngine().DownloadAndStageUpdate(internalDir)
}

func IngestUpdateManifest(manifestJSON string) error {
	return GetEngine().IngestUpdateManifest(manifestJSON)
}

func (e *Engine) AdvanceUpdateSince(ts int64) {
	if e != nil && e.core != nil {
		e.core.AdvanceUpdateSince(ts)
	}
}

func (e *Engine) GetUpdateSince() int64 {
	if e != nil && e.core != nil {
		return e.core.GetUpdateSince()
	}
	return 0
}

func AdvanceUpdateSince(ts int64) {
	GetEngine().AdvanceUpdateSince(ts)
}

func GetUpdateSince() int64 {
	return GetEngine().GetUpdateSince()
}

func (e *Engine) SetCurrentAppVersion(code int64, name string) {
	core.SetCurrentAppVersion(int(code), name)
}

func SetCurrentAppVersion(code int64, name string) {
	core.SetCurrentAppVersion(int(code), name)
}

// --- Deep Links ---

func (e *Engine) ResolveDeepLinkJSON(rawURI string) string {
	e.ensureCore()
	return e.core.ResolveDeepLinkJSON(rawURI)
}

func (e *Engine) BuildShareDeepLinkJSON(kind, targetID, areaOrHint string) string {
	e.ensureCore()
	return e.core.BuildShareDeepLinkJSON(kind, targetID, areaOrHint)
}

func (e *Engine) FetchPostByID(eventID string) bool {
	e.ensureCore()
	return e.core.FetchPostByID(eventID)
}

func ResolveDeepLinkJSON(rawURI string) string {
	return GetEngine().ResolveDeepLinkJSON(rawURI)
}

func BuildShareDeepLinkJSON(kind, targetID, areaOrHint string) string {
	return GetEngine().BuildShareDeepLinkJSON(kind, targetID, areaOrHint)
}

func FetchPostByID(eventID string) bool {
	return GetEngine().FetchPostByID(eventID)
}

// --- Burn-After-Unblur Ephemeral Images (DM & Secret Groups Only) ---

func (e *Engine) SendBurnImageDM(target, imagePath string, ttlSeconds int) string {
	e.ensureCore()
	if err := e.core.SendBurnImageDM(target, imagePath, ttlSeconds); err != nil {
		return fmt.Sprintf(`{"ok":false,"error":%q}`, err.Error())
	}
	return `{"ok":true}`
}

func (e *Engine) SecretGroupSendBurnImage(groupID, imagePath string, ttlSeconds int) string {
	e.ensureCore()
	return e.core.SecretGroupSendBurnImage(groupID, imagePath, ttlSeconds)
}

// UnblurBurnImageBytes decrypts a burn-after-unblur image strictly in RAM, immediately shreds
// the persisted key/ciphertext, and returns the raw image bytes directly to Kotlin without disk I/O.
func (e *Engine) UnblurBurnImageBytes(scope, targetOrGroupID, msgID string) ([]byte, error) {
	e.ensureCore()
	var (
		plain []byte
		err   error
	)
	if scope == "sg" || scope == "secret_group" {
		_, _, _, _, plain, err = e.core.SecretGroupUnblurImage(targetOrGroupID, msgID)
	} else {
		_, _, _, _, plain, err = e.core.UnblurDMImage(msgID)
	}
	if err != nil {
		return nil, err
	}
	return plain, nil
}

func (e *Engine) BurnImageNow(scope, targetOrGroupID, msgID, burnID string) bool {
	e.ensureCore()
	if scope == "sg" || scope == "secret_group" {
		return e.core.SecretGroupBurnImageNow(targetOrGroupID, msgID, burnID)
	}
	return e.core.BurnDMImageNow(msgID, burnID)
}

func SendBurnImageDM(target, imagePath string, ttlSeconds int) string {
	return GetEngine().SendBurnImageDM(target, imagePath, ttlSeconds)
}

func SecretGroupSendBurnImage(groupID, imagePath string, ttlSeconds int) string {
	return GetEngine().SecretGroupSendBurnImage(groupID, imagePath, ttlSeconds)
}

func UnblurBurnImageBytes(scope, targetOrGroupID, msgID string) ([]byte, error) {
	return GetEngine().UnblurBurnImageBytes(scope, targetOrGroupID, msgID)
}

func BurnImageNow(scope, targetOrGroupID, msgID, burnID string) bool {
	return GetEngine().BurnImageNow(scope, targetOrGroupID, msgID, burnID)
}

