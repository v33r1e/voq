package core

import (
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"nostr_bbs/pkg/client"
	"nostr_bbs/pkg/crypto"
	"nostr_bbs/pkg/logger"
	"nostr_bbs/pkg/models"
	"nostr_bbs/pkg/onboarding"
	"nostr_bbs/pkg/storage"
)

// ListAccountsJSON returns a JSON array of all local user profiles on this device.
func (e *Engine) ListAccountsJSON() string {
	accounts, err := storage.ListLocalAccounts()
	if err != nil {
		logger.Log("CORE", "ListAccountsJSON: storage.ListLocalAccounts error: %v", err)
		return "[]"
	}
	filtered := make([]models.LocalAccount, 0, len(accounts))
	for _, acc := range accounts {
		if acc.ProfileName == "" && acc.Nickname != "" {
			acc.ProfileName = acc.Nickname
		}
		if acc.Nickname == "" && acc.ProfileName != "" {
			acc.Nickname = acc.ProfileName
		}
		nickLower := strings.ToLower(strings.TrimSpace(acc.Nickname))
		profLower := strings.ToLower(strings.TrimSpace(acc.ProfileName))
		if strings.HasPrefix(nickLower, "temp_scan_") || strings.HasPrefix(profLower, "temp_scan_") {
			continue
		}
		isLegacyTest := storage.IsLegacyTestNetworkAlias(acc.NetworkKey, acc.NetworkName)
		if isLegacyTest && !models.IsTestChannel() {
			continue
		}

		isDefKey := acc.NetworkKey == "" || strings.EqualFold(acc.NetworkKey, "default") ||
			models.IsDefaultNetwork(acc.NetworkKey) || isLegacyTest

		if isDefKey {
			if models.IsDefaultNetwork(acc.NetworkKey) && !isLegacyTest {
				acc.NetworkKey = models.DefaultNetworkKey()
				acc.NetworkName = models.DefaultNetworkName()
			} else {
				acc.NetworkKey = models.BBS_NETWORK_TAG
				acc.NetworkName = "Public Nostr BBS"
			}
		} else {
			if strings.EqualFold(acc.NetworkName, "Public Nostr BBS") || strings.EqualFold(acc.NetworkName, "Nostr BBS Global") ||
				strings.EqualFold(acc.NetworkName, "Nostr BBS") || strings.TrimSpace(acc.NetworkName) == "" {
				acc.NetworkName = acc.NetworkKey
				for _, sn := range storage.ListSavedNetworksGlobal() {
					if strings.EqualFold(sn.Key, acc.NetworkKey) && sn.Name != "" {
						acc.NetworkName = sn.Name
						break
					}
				}
			}
		}
		filtered = append(filtered, acc)
	}
	logger.Log("CORE", "ListAccountsJSON: returning %d accounts (from %d raw discovered)", len(filtered), len(accounts))
	data, err := json.Marshal(filtered)
	if err != nil {
		return "[]"
	}
	return string(data)
}

// SelectAccount logs into an existing profile and starts Nostr subsystems.
func (e *Engine) SelectAccount(nickname, netName, netKey string) error {
	if err := models.ValidateProfileName(nickname); err != nil {
		return err
	}
	sanKey := models.SanitizeNetworkKey(netKey)
	if sanKey == "" || strings.EqualFold(sanKey, "default") || strings.EqualFold(sanKey, "nostr_public.onion") ||
		strings.EqualFold(sanKey, "Public Nostr BBS") || strings.EqualFold(sanKey, "Nostr BBS Global") || strings.EqualFold(sanKey, "Nostr BBS") ||
		strings.EqualFold(sanKey, models.BBS_NETWORK_TAG) {
		sanKey = models.BBS_NETWORK_TAG
	}

	e.mu.Lock()
	if e.client != nil && e.client.Running && strings.EqualFold(e.currentProf, nickname) && strings.EqualFold(e.currentNet, sanKey) {
		logger.Log("CORE", "Profile %s is already active on %s, keeping session", nickname, sanKey)
		e.mu.Unlock()
		return nil
	}

	oldClient := e.client
	e.client = nil
	e.mu.Unlock()

	if oldClient != nil {
		oldClient.Close()
	}

	c, err := client.NewNostrClientWithNetwork(nickname, "", false, sanKey)
	if err != nil {
		return fmt.Errorf("failed to create client: %w", err)
	}
	c.DisableHardwareAudio = true
	c.UnfoldThreadsByDefault = false

	e.mu.Lock()

	e.client = c
	if e.cachedUpdateManifest != nil {
		c.LatestUpdateManifest = e.cachedUpdateManifest
	}
	if e.cachedDismissedVersion > 0 {
		c.DismissedUpdateVersion = e.cachedDismissedVersion
	}
	for _, u := range e.cachedUsers {
		if c.DiscoveredBBSUsers == nil {
			c.DiscoveredBBSUsers = make(map[string]models.Peer)
		}
		c.DiscoveredBBSUsers[strings.ToLower(u.Nick)] = models.Peer{
			Nick:   u.Nick,
			PubKey: u.PubKey,
			Source: u.Source,
		}
	}
	e.currentProf = c.Nickname
	if e.currentProf == "" {
		e.currentProf = nickname
	}
	e.currentNet = sanKey
	activeProf := e.currentProf
	e.mu.Unlock()

	// Apply per-profile security policies strictly BEFORE starting any relays.
	if c.Storage != nil {
		if pol, pErr := c.Storage.GetProfileSecurityPolicy(); pErr == nil {
			isSecret := normalizePrivacyMode(pol.PrivacyMode) == PrivacyModeSecret
			if c.TorMgr != nil {
				c.TorMgr.SetStrictTorOnly(isSecret)
				if isSecret {
					c.TorMgr.ProbeTor()
				}
			}
			c.SetCoverTrafficEnabled(pol.CoverTrafficEnabled)
			e.privacyMu.Lock()
			e.privacyMode = normalizePrivacyMode(pol.PrivacyMode)
			e.privacyModeConfigured = pol.PrivacyModeConfigured
			e.privacyModeLoaded = true
			e.privacyMu.Unlock()
		} else {
			e.applyPrivacyModeToClient(c, false)
		}
	} else {
		e.applyPrivacyModeToClient(c, false)
	}

	e.wireClientCallbacks()
	go c.StartRelays()

	if c.TorMgr != nil {
		c.TorMgr.SetOnStateChange(func(isTorRunning, isEnabled bool) {
			c.ReconnectAllRelays()
			e.notifyNetworkChanged(sanKey, "tor_onion_active", isEnabled)
		})
	}

	isTor := c.TorMgr != nil && c.TorMgr.IsActive()
	go e.notifyNetworkChanged(sanKey, "tor_onion_active", isTor)

	storage.SaveLastSession(activeProf, sanKey)
	return nil
}

// CreateAccount registers a new profile and switches to it.
func (e *Engine) CreateAccount(nickname, netName, netKey string) (string, error) {
	return e.CreateAccountWithKey(nickname, "", netName, netKey)
}

// CreateAccountWithKey registers or imports a profile with an optional private key (nsec or hex) and switches to it.
func (e *Engine) CreateAccountWithKey(nickname, privKeyOrNsec, netName, netKey string) (string, error) {
	return e.createAccountInternal(nickname, privKeyOrNsec, netName, netKey, false)
}

// CreateAccountDeferred registers or imports a profile without starting relays or entering the messenger,
// allowing the UI to complete the Profile Security Setup step first.
func (e *Engine) CreateAccountDeferred(nickname, privKeyOrNsec, netName, netKey string) (string, error) {
	return e.createAccountInternal(nickname, privKeyOrNsec, netName, netKey, true)
}

func (e *Engine) createAccountInternal(nickname, privKeyOrNsec, netName, netKey string, deferNetworkStart bool) (string, error) {
	if err := models.ValidateProfileName(nickname); err != nil {
		return "", err
	}
	e.mu.RLock()
	existingUsers := make(map[string]onboarding.DiscoveredUser, len(e.cachedUsers))
	for k, v := range e.cachedUsers {
		existingUsers[k] = v
	}
	c := e.client
	dDir := e.dataDir
	e.mu.RUnlock()

	if dDir != "" {
		storage.SetBaseDataDir(dDir)
	}

	if len(existingUsers) == 0 {
		if c != nil {
			existingUsers = make(map[string]onboarding.DiscoveredUser)
			for _, p := range c.GetDiscoveredBBSUsers() {
				if p.Nick != "" {
					existingUsers[strings.ToLower(p.Nick)] = onboarding.DiscoveredUser{
						Nick:      p.Nick,
						PubKey:    p.PubKey,
						Npub:      p.PubKey,
						Source:    p.Source,
						UpdatedAt: time.Now().Unix(),
					}
				}
			}
		} else {
			existingUsers = onboarding.ScanLocalBBSUsers()
		}
	}

	var privBytes []byte
	trimmedKey := strings.TrimSpace(privKeyOrNsec)
	if trimmedKey != "" {
		parsedBytes, err := crypto.ParsePrivateKey(trimmedKey)
		if err != nil {
			return "", fmt.Errorf("invalid private key: %w", err)
		}
		privBytes = parsedBytes
	}

	// Collision check: If registering a new account without a key, block if a LOCAL account with this name already exists.
	// If recovering/importing with a known private key, allow proceeding.
	if collision, user := onboarding.CheckNicknameCollision(nickname, existingUsers); collision {
		isLocal := user != nil && (strings.Contains(strings.ToLower(user.Source), "local"))
		if isLocal && len(privBytes) == 0 {
			src := "local"
			if user != nil && user.Source != "" {
				src = user.Source
			}
			return "", fmt.Errorf("profile '%s' already exists (%s)", nickname, src)
		}
		if user != nil {
			logger.Log("CORE", "Notice: nickname '%s' already exists in network (owner: %s, source: %s), proceeding with profile creation/recovery", nickname, user.Nick, user.Source)
		}
	}

	// Own-profile uniqueness: a nickname must not be reused across ANY of the
	// user's own local profiles (device-wide, all networks). Importing a key of
	// the SAME identity as an existing profile counts as recovery and is allowed.
	if localAccs, lerr := storage.ListLocalAccounts(); lerr == nil {
		isDup := false
		for _, acc := range localAccs {
			if !strings.EqualFold(acc.Nickname, nickname) && !strings.EqualFold(acc.ProfileName, nickname) {
				continue
			}
			if len(privBytes) == 32 && acc.PubHex != "" {
				if pubB, perr := crypto.PubKeyGen(privBytes); perr == nil && strings.EqualFold(hex.EncodeToString(pubB), acc.PubHex) {
					continue // same identity import -> recovery, allowed
				}
			}
			isDup = true
			break
		}
		if isDup {
			return "", fmt.Errorf("profile with name '%s' already exists on this device. Choose another name", nickname)
		}
	}

	sanKey := models.SanitizeNetworkKey(netKey)
	if sanKey == "" || strings.EqualFold(sanKey, "default") || strings.EqualFold(sanKey, "nostr_public.onion") ||
		strings.EqualFold(sanKey, "Public Nostr BBS") || strings.EqualFold(sanKey, "Nostr BBS Global") || strings.EqualFold(sanKey, "Nostr BBS") ||
		strings.EqualFold(sanKey, models.BBS_NETWORK_TAG) {
		sanKey = models.BBS_NETWORK_TAG
	}

	st, err := onboarding.CreateProfileWithCustomPrivKey(nickname, sanKey, netName, existingUsers, privBytes, false)
	if err != nil {
		return "", fmt.Errorf("failed to create profile: %w", err)
	}

	cfg := st.Config
	data, _ := json.Marshal(cfg)

	storage.InvalidateLocalAccountsCache()
	if !deferNetworkStart {
		if err := e.SelectAccount(nickname, netName, sanKey); err != nil {
			logger.Log("CORE", "Warning starting created account: %v", err)
		}
		storage.InvalidateLocalAccountsCache()
	} else {
		_ = st.Close()
	}

	return string(data), nil
}

// DeleteAccount deletes a local profile from storage.
func (e *Engine) DeleteAccount(profileName string) error {
	e.mu.Lock()
	if e.cachedUsers != nil {
		delete(e.cachedUsers, strings.ToLower(strings.TrimSpace(profileName)))
	}
	e.mu.Unlock()
	return storage.DeleteLocalProfile(profileName)
}

// RenameAccount renames a local profile (nickname == profile name) across all
// networks where it exists. If the renamed profile is the active session, the
// client is restarted under the new name.
func (e *Engine) RenameAccount(oldNick, newNick string) error {
	newTrim := strings.TrimSpace(newNick)
	if newTrim == "" {
		return fmt.Errorf("profile name cannot be empty")
	}

	e.mu.Lock()
	if e.cachedUsers != nil {
		oldLower := strings.ToLower(strings.TrimSpace(oldNick))
		if u, exists := e.cachedUsers[oldLower]; exists {
			delete(e.cachedUsers, oldLower)
			u.Nick = newTrim
			e.cachedUsers[strings.ToLower(newTrim)] = u
		}
	}
	isActive := e.client != nil && strings.EqualFold(e.currentProf, oldNick)
	activeNet := e.currentNet
	if isActive {
		c := e.client
		e.client = nil
		e.currentProf = ""
		e.mu.Unlock()
		if c != nil {
			c.Close()
		}
	} else {
		e.mu.Unlock()
	}

	if err := storage.RenameLocalProfile(oldNick, newTrim); err != nil {
		return err
	}

	if isActive {
		if err := e.SelectAccount(newTrim, "", activeNet); err != nil {
			logger.Log("CORE", "RenameAccount: restart of renamed profile failed: %v", err)
		}
	}
	return nil
}

// RecreateDatabase resets and recreates a corrupted database cleanly with the master key.
func (e *Engine) RecreateDatabase(profileName, networkKey string) error {
	e.mu.Lock()
	if e.client != nil && strings.EqualFold(e.currentProf, profileName) {
		e.client.Close()
		e.client = nil
	}
	e.mu.Unlock()

	return storage.RecreateProfileDatabase(profileName, networkKey)
}

// SwitchNetwork switches the active mesh ecosystem.
func (e *Engine) SwitchNetwork(netKey string) error {
	sanKey := models.SanitizeNetworkKey(netKey)
	e.mu.Lock()
	c := e.client
	if c == nil {
		e.mu.Unlock()
		return fmt.Errorf("client not connected")
	}
	e.currentNet = sanKey
	e.mu.Unlock()

	return c.SwitchNetwork(sanKey)
}

// AddSavedNetwork adds a new network to saved networks.
func (e *Engine) AddSavedNetwork(name, key string) string {
	sanKey := models.SanitizeNetworkKey(key)
	if sanKey == "" {
		b, _ := json.Marshal(map[string]interface{}{"ok": false, "error": "Invalid network key"})
		return string(b)
	}

	cleanName := strings.TrimSpace(name)
	if cleanName == "" {
		cleanName = sanKey
	}

	e.mu.Lock()
	creatorPK := storage.GetNetworkCreatorPK(sanKey)
	storage.SaveNetworkGlobalWithCreator(cleanName, sanKey, creatorPK)

	if e.client != nil && e.client.Storage != nil {
		e.client.Storage.AddSavedNetworkWithCreator(cleanName, sanKey, creatorPK)
	}
	e.mu.Unlock()

	return e.GetNetworksJSON()
}

// RemoveSavedNetwork removes a saved network.
func (e *Engine) RemoveSavedNetwork(netKey string) string {
	sanKey := models.SanitizeNetworkKey(netKey)
	if sanKey == "" || models.IsDefaultNetwork(sanKey) {
		return e.GetNetworksJSON()
	}
	storage.RemoveSavedNetworkGlobal(sanKey)

	defKey := models.DefaultNetworkKey()
	e.mu.Lock()
	if e.client != nil && e.client.Storage != nil {
		e.client.Storage.RemoveSavedNetwork(sanKey)
		if strings.EqualFold(e.client.Storage.NetworkKey, sanKey) || strings.EqualFold(e.currentNet, sanKey) {
			_ = e.client.SwitchNetwork(defKey)
			e.currentNet = defKey
		}
	} else if strings.EqualFold(e.currentNet, sanKey) {
		e.currentNet = defKey
	}
	e.mu.Unlock()

	return e.GetNetworksJSON()
}

// GetDefaultNetworkConfig returns JSON describing the active build profile's default network and areas for lang.
func (e *Engine) GetDefaultNetworkConfig(lang string) string {
	defKey := models.DefaultNetworkKey()
	cfg := map[string]interface{}{
		"buildChannel": models.EffectiveBuildChannel(),
		"isTest":       models.IsTestChannel(),
		"networkKey":   defKey,
		"networkName":  models.DefaultNetworkName(),
		"defaultArea":  models.DefaultGeneralArea(lang),
		"isEncrypted":  models.IsEncryptedNetwork(defKey),
		"defaultAreas": models.DefaultEchoAreas(lang),
	}
	b, _ := json.Marshal(cfg)
	return string(b)
}

// BuildSecretNetworkInvite validates membership and constructs a voq://secret-net invite URI.
func (e *Engine) BuildSecretNetworkInvite(name, key string) (string, error) {
	e.mu.Lock()
	c := e.client
	e.mu.Unlock()
	if c == nil {
		return "", fmt.Errorf("client is not initialized")
	}
	return c.BuildSecretNetworkInvite(name, key)
}

// JoinSecretNetworkFromLink parses a voq://secret-net (or legacy ngold://secret-net) URI, saves the network, and switches to it.
func (e *Engine) JoinSecretNetworkFromLink(uri string) string {
	inv, err := models.ParseSecretNetworkInviteURI(uri)
	if err != nil {
		b, _ := json.Marshal(map[string]interface{}{"ok": false, "error": err.Error()})
		return string(b)
	}
	e.AddSavedNetwork(inv.Name, inv.Key)
	if err := e.SwitchNetwork(inv.Key); err != nil {
		b, _ := json.Marshal(map[string]interface{}{"ok": false, "error": err.Error()})
		return string(b)
	}
	b, _ := json.Marshal(map[string]interface{}{
		"ok":   true,
		"name": inv.Name,
		"key":  inv.Key,
		"uri":  inv.URI,
	})
	return string(b)
}

// GetNetworksJSON returns all configured networks in JSON format.
func (e *Engine) GetNetworksJSON() string {
	e.mu.RLock()
	defer e.mu.RUnlock()

	type NetItem struct {
		Name     string `json:"name"`
		Key      string `json:"key"`
		IsSecret bool   `json:"is_secret"`
		IsActive bool   `json:"is_active"`
		Onion    string `json:"onion"`
	}

	currentKey := models.DefaultNetworkKey()
	if e.client != nil && e.client.Storage != nil && e.client.Storage.NetworkKey != "" {
		currentKey = e.client.Storage.NetworkKey
	} else if e.currentNet != "" {
		currentKey = e.currentNet
	}

	savedNets := storage.ListSavedNetworksGlobal()
	var list []NetItem
	for _, n := range savedNets {
		isDef := models.IsDefaultNetwork(n.Key)
		isLegacyPublic := !isDef && strings.EqualFold(n.Key, models.BBS_NETWORK_TAG)
		if isLegacyPublic && !models.IsTestChannel() {
			continue
		}
		isActive := strings.EqualFold(n.Key, currentKey)
		onion := "nostr_public.onion"
		if !isDef && !isLegacyPublic {
			onion = n.Key + ".onion"
		}
		displayName := n.Name
		if isDef {
			displayName = models.DefaultNetworkName()
		} else if isLegacyPublic {
			displayName = models.TestNetworkName
		}
		list = append(list, NetItem{
			Name:     displayName,
			Key:      n.Key,
			IsSecret: !isDef && !isLegacyPublic,
			IsActive: isActive,
			Onion:    onion,
		})
	}

	data, _ := json.Marshal(list)
	return string(data)
}


// SwitchProfile switches the active profile.
func (e *Engine) SwitchProfile(profileName, networkKey string) error {
	e.mu.Lock()
	if e.client == nil {
		if networkKey != "" {
			e.currentNet = models.SanitizeNetworkKey(networkKey)
		}
		e.mu.Unlock()
		return e.SelectAccount(profileName, "", networkKey)
	}
	defer e.mu.Unlock()
	err := e.client.SwitchProfile(profileName, networkKey)
	if err == nil {
		if profileName != "" {
			e.currentProf = profileName
		}
		if networkKey != "" {
			e.currentNet = models.SanitizeNetworkKey(networkKey)
		}
		storage.SaveLastSession(e.currentProf, e.currentNet)
	}
	return err
}

// GetCurrentProfile returns the current active profile nickname.
func (e *Engine) GetCurrentProfile() string {
	e.mu.RLock()
	defer e.mu.RUnlock()
	if e.client != nil && e.client.Nickname != "" {
		return e.client.Nickname
	}
	return e.currentProf
}

// GetMyNpub returns the bech32 npub of the active profile.
func (e *Engine) GetMyNpub() string {
	e.mu.RLock()
	defer e.mu.RUnlock()
	if e.client == nil {
		return ""
	}
	return e.client.GetNpub()
}

// GetMyPubKey returns the hex public key of the active profile.
func (e *Engine) GetMyPubKey() string {
	e.mu.RLock()
	defer e.mu.RUnlock()
	if e.client == nil {
		return ""
	}
	return hex.EncodeToString(e.client.PubKeyBytes)
}

// ReconnectRelays forces reconnection of all relay sockets.
func (e *Engine) ReconnectRelays() {
	e.mu.RLock()
	c := e.client
	e.mu.RUnlock()
	if c != nil {
		c.ForceReconnectRelays()
		c.Resume()
	}
}

// IsTorActive checks if Tor routing is currently active.
func (e *Engine) IsTorActive() bool {
	e.mu.RLock()
	c := e.client
	e.mu.RUnlock()
	if c == nil || c.TorMgr == nil {
		return false
	}
	return c.TorMgr.IsActive()
}

// IsTorAvailable returns true if Tor is available.
func (e *Engine) IsTorAvailable() bool {
	e.mu.RLock()
	c := e.client
	e.mu.RUnlock()
	if c == nil || c.TorMgr == nil {
		return false
	}
	return c.TorMgr.CheckTorAvailability()
}

// IsTorRunning returns true if Tor SOCKS5 daemon is running.
func (e *Engine) IsTorRunning() bool {
	return e.IsTorAvailable()
}

// IsTorEnabled returns true if Tor routing is currently active.
func (e *Engine) IsTorEnabled() bool {
	return e.IsTorActive()
}


// GetTorProxyAddr returns the detected Tor SOCKS5 proxy address.
func (e *Engine) GetTorProxyAddr() string {
	e.mu.RLock()
	c := e.client
	e.mu.RUnlock()
	if c == nil || c.TorMgr == nil || !c.TorMgr.CheckTorAvailability() {
		return ""
	}
	return c.TorMgr.GetProxyAddr()
}

// ToggleTor toggles Tor routing on/off and restarts relays.
func (e *Engine) ToggleTor() bool {
	e.mu.RLock()
	c := e.client
	e.mu.RUnlock()
	if c == nil {
		return false
	}
	newState := c.ToggleTor()
	e.notifyNetworkChanged(c.NetworkKey, "tor_onion_active", newState)
	return newState
}

// SetTorEnabled sets Tor routing on/off.
func (e *Engine) SetTorEnabled(enabled bool) {
	e.mu.RLock()
	c := e.client
	e.mu.RUnlock()
	if c == nil {
		return
	}
	c.SetTorEnabled(enabled)
	e.notifyNetworkChanged(c.NetworkKey, "tor_onion_active", enabled)
}

// SetAllowDirectFallback controls whether uploads/downloads can fallback to HTTPS without Tor.
func (e *Engine) SetAllowDirectFallback(allow bool) {
	e.mu.RLock()
	c := e.client
	e.mu.RUnlock()
	if c != nil && c.TorMgr != nil {
		c.TorMgr.SetAllowDirectFallback(allow)
	}
}

// IsDirectFallbackAllowed returns true if direct fallback without Tor is allowed.
func (e *Engine) IsDirectFallbackAllowed() bool {
	e.mu.RLock()
	c := e.client
	e.mu.RUnlock()
	if c != nil && c.TorMgr != nil {
		return c.TorMgr.IsDirectFallbackAllowed()
	}
	return true
}

// SetPrivacyOptions configures message stealth, gift wrap, and burn on read.
func (e *Engine) SetPrivacyOptions(giftWrap, burnOnRead, ephemeral bool) {
	e.mu.RLock()
	c := e.client
	e.mu.RUnlock()
	if c != nil {
		c.SetPrivacyOptions(giftWrap, burnOnRead, ephemeral)
	}
}

// ToggleGiftWrapMode toggles NIP-59 gift wrapping.
func (e *Engine) ToggleGiftWrapMode() bool {
	e.mu.RLock()
	c := e.client
	e.mu.RUnlock()
	if c != nil {
		return c.ToggleGiftWrapMode()
	}
	return false
}

// ToggleEphemeralMode toggles ephemeral P2P messaging.
func (e *Engine) ToggleEphemeralMode() bool {
	e.mu.RLock()
	c := e.client
	e.mu.RUnlock()
	if c != nil {
		return c.ToggleEphemeralMode()
	}
	return false
}

// ToggleBurnOnReadMode toggles burn on read messaging.
func (e *Engine) ToggleBurnOnReadMode() bool {
	e.mu.RLock()
	c := e.client
	e.mu.RUnlock()
	if c != nil {
		return c.ToggleBurnOnReadMode()
	}
	return false
}

// GetPrivacyOptionsJSON returns privacy options in JSON format.
func (e *Engine) GetPrivacyOptionsJSON() string {
	e.mu.RLock()
	c := e.client
	e.mu.RUnlock()
	if c == nil {
		return `{"gift_wrap":true,"burn_on_read":false,"ephemeral":false}`
	}
	gw, bor, eph := c.GetPrivacyOptions()
	data, _ := json.Marshal(PrivacyOptionsItem{
		GiftWrap:   gw,
		BurnOnRead: bor,
		Ephemeral:  eph,
	})
	return string(data)
}

// GetAppInfo gathers complete state for Desktop GUI or Web.
func (e *Engine) GetAppInfo(clientTreeVersion int64) AppInfo {
	e.mu.RLock()
	c := e.client
	e.mu.RUnlock()

	if c == nil {
		return AppInfo{}
	}

	torRunning := c.TorMgr != nil && c.TorMgr.CheckTorAvailability()
	torEnabled := c.TorMgr != nil && c.TorMgr.IsActive()
	proxyAddr := "127.0.0.1:9050"
	if c.TorMgr != nil {
		if pa := c.TorMgr.GetProxyAddr(); pa != "" {
			proxyAddr = pa
		}
	}

	myPubHex := hex.EncodeToString(c.PubKeyBytes)
	profName := ""
	if c.Storage != nil {
		profName = c.Storage.ProfileName
	}

	totalRelays := 0
	if c.Storage != nil {
		totalRelays = len(c.Storage.Config.Relays)
	}

	info := AppInfo{
		Nickname:               c.Nickname,
		ProfileName:            profName,
		MyPubKey:               myPubHex,
		MyNpub:                 c.GetNpub(),
		NetworkKey:             c.NetworkKey,
		CurrentArea:            c.Area,
		CurrentAreaDisplayName: c.GetDisplayArea(c.Area),
		ConnectedRelays:        c.GetConnectedRelaysCount(),
		TotalRelays:            totalRelays,
		TorEnabled:             torEnabled,
		TorRunning:             torRunning,
		TorProxyAddr:           proxyAddr,
		Areas:                  make([]AreaItem, 0),
		Contacts:               make([]ContactItem, 0),
		Threads:                make([]ThreadItem, 0),
		BlockedCount:           len(c.GetBlockedUsers()),
		IsAreaModerator:        c.IsAreaModerator(c.Area),
		ApplyModeratorBans:     c.ApplyModeratorBans,
		SoundTestAllowed:       c.SoundTestAllowed,
		EchoMode:               c.EchoMode,
		CanCreateArea:          c.CanCreateArea(),
		NetworkCreatorPK:       c.GetNetworkCreatorPK(),
	}

	if c.Storage != nil {
		info.NetworkDisplayName = c.Storage.GetNetworkDisplayName(c.NetworkKey)
		info.AvailableNetworks = c.Storage.GetSavedNetworks()
		info.SavedNetworks = c.Storage.GetSavedNetworkList()
	}

	info.Areas = e.GetAreas()
	info.Contacts = e.GetContacts()
	info.ActiveCall = e.GetCallStatus()
	info.IncomingCall = nil
	if inc := c.GetIncomingCall(); inc != nil {
		caller := "Unknown"
		if n, ok := inc["caller_nick"].(string); ok && n != "" {
			caller = n
		}
		callerPK := ""
		if pk, ok := inc["caller_pk"].(string); ok && pk != "" {
			callerPK = pk
		}
		if callerPK != "" {
			caller = c.FormatDisplayNick(caller, callerPK)
		}
		mode := "relay"
		if m, ok := inc["mode"].(string); ok && m != "" {
			mode = m
		}
		isPQC := false
		if pq, ok := inc["is_pqc"].(bool); ok {
			isPQC = pq
		} else if inc["pq_ek"] != nil && inc["pq_ek"] != "" {
			isPQC = true
		}
		info.IncomingCall = &IncomingCallItem{
			Caller:     caller,
			CallerNick: caller,
			CallerPK:   callerPK,
			CallerNpub: c.GetNpubForPK(callerPK),
			Mode:       mode,
			IsPQC:      isPQC,
		}
	}

	if dm := c.GetIncomingDMNotification(); dm != nil {
		info.IncomingDM = &IncomingDirectMessageItem{
			ID:        dm.ID,
			FromNick:  dm.FromNick,
			FromPK:    dm.FromPK,
			FromNpub:  c.GetNpubForPK(dm.FromPK),
			Subject:   dm.Subject,
			Body:      dm.Body,
			Snippet:   dm.Snippet,
			Timestamp: dm.TS,
			DateStr:   dm.DateStr,
			IsLive:    dm.IsLive,
		}
	}

	info.IncomingFileOffer = e.GetIncomingFileOffer()
	info.ActiveTransfer = e.GetActiveFileProgress()

	gw, bor, eph := c.GetPrivacyOptions()
	info.GiftWrapMode = gw
	info.GiftWrap = gw
	info.BurnOnReadMode = bor
	info.BurnOnRead = bor
	info.EphemeralP2PMode = eph
	info.EphemeralP2P = eph

	// Tree items
	curTreeVer := c.GetVisibleTreeVersion()
	info.TreeVersion = curTreeVer
	if clientTreeVersion > 0 && curTreeVer == clientTreeVersion {
		info.TreeUnchanged = true
	} else {
		// Populate tree
		var treeRows []TreeRowItem
		if rawTreeJSON := e.serializeMessagesLocked(c.Area); rawTreeJSON != "" {
			_ = json.Unmarshal([]byte(rawTreeJSON), &treeRows)
		}
		info.TreeItems = treeRows
	}

	return info
}

// GetAppInfoJSON returns complete state serialized to JSON.
func (e *Engine) GetAppInfoJSON(clientTreeVersion int64) string {
	info := e.GetAppInfo(clientTreeVersion)
	b, _ := json.Marshal(info)
	return string(b)
}
