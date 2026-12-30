package org.nostr.golded.viewmodel

import android.app.Application
import android.os.Environment
import android.util.Log
import androidx.lifecycle.AndroidViewModel
import androidx.lifecycle.viewModelScope
import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.flow.update
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import mobile.EventListener
import mobile.Mobile
import org.json.JSONArray
import org.nostr.golded.BuildConfig
import java.io.File

/**
 * Thin coordinator ViewModel delegating domain actions and StateFlow slices
 * to specialized sub-ViewModels via Kotlin interface delegation.
 */
class MainViewModel private constructor(
    application: Application,
    private val host: DefaultViewModelHost,
    private val bbsSub: BbsSubViewModel,
    private val chatSub: ChatSubViewModel,
    private val voiceCallSub: VoiceCallSubViewModel,
    private val secretGroupsSub: SecretGroupsSubViewModel,
    private val filesSub: FilesSubViewModel,
    private val accountsNetworkSub: AccountsNetworkSubViewModel,
    private val updaterSub: UpdaterSubViewModel
) : AndroidViewModel(application),
    EventListener,
    BbsActions by bbsSub,
    ChatActions by chatSub,
    VoiceCallActions by voiceCallSub,
    SecretGroupsActions by secretGroupsSub,
    FilesActions by filesSub,
    AccountsNetworkActions by accountsNetworkSub,
    UpdaterActions by updaterSub {

    constructor(application: Application) : this(
        application = application,
        host = DefaultViewModelHost(application)
    )

    private constructor(
        application: Application,
        host: DefaultViewModelHost
    ) : this(
        application = application,
        host = host,
        bbsSub = BbsSubViewModel(host),
        chatSub = ChatSubViewModel(host),
        voiceCallSub = VoiceCallSubViewModel(host),
        secretGroupsSub = SecretGroupsSubViewModel(host),
        filesSub = FilesSubViewModel(host),
        accountsNetworkSub = AccountsNetworkSubViewModel(host),
        updaterSub = UpdaterSubViewModel(host)
    )

    companion object {
        const val PREFS_NAME = "nostr_golded_prefs"
        const val KEY_LAST_PROFILE = "last_profile"
        const val KEY_LAST_NETWORK_NAME = "last_network_name"
        const val KEY_LAST_NETWORK_KEY = "last_network_key"
        const val KEY_LAST_AREA = "last_area"
        const val KEY_SORT_MODE = "sort_mode"
        val VALID_SORT_MODES = setOf("activity", "unread", "flat")
        const val KEY_BLOCKED_LINK_DOMAINS = "blocked_link_domains"
        const val KEY_PRIVACY_MODE = "privacy_mode"
        const val KEY_PRIVACY_MODE_CONFIGURED = "privacy_mode_configured"
        const val UPDATE_NOTIFICATION_ID = 9002
        const val UPDATE_CHANNEL_ID = "software_updates_channel"
        val ACTION_START_UPDATE_INSTALL = "${org.nostr.golded.BuildConfig.APPLICATION_ID}.ACTION_START_UPDATE_INSTALL"
        val ACTION_DISMISS_UPDATE = "${org.nostr.golded.BuildConfig.APPLICATION_ID}.ACTION_DISMISS_UPDATE"
    }

    val uiState: StateFlow<AppUiState> = host.uiState.asStateFlow()
    private val dbUnlockDeferred = CompletableDeferred<Unit>()

    init {
        host.bindDelegates(
            bbs = bbsSub,
            chat = chatSub,
            voice = voiceCallSub,
            secretGroups = secretGroupsSub,
            files = filesSub,
            accountsNetwork = accountsNetworkSub,
            updater = updaterSub,
            eventListener = this
        )

        val savedSort = try {
            (host.prefs.getString(KEY_SORT_MODE, "activity") ?: "activity").takeIf { it in VALID_SORT_MODES } ?: "activity"
        } catch (_: Throwable) {
            "activity"
        }

        val savedDomains: Set<String> = try {
            host.prefs.getStringSet(KEY_BLOCKED_LINK_DOMAINS, emptySet())?.toSet() ?: emptySet()
        } catch (_: ClassCastException) {
            try {
                val raw = host.prefs.getString(KEY_BLOCKED_LINK_DOMAINS, "") ?: ""
                if (raw.isNotBlank()) {
                    if (raw.startsWith("[")) {
                        val arr = JSONArray(raw)
                        val set = mutableSetOf<String>()
                        for (i in 0 until arr.length()) {
                            set.add(arr.getString(i))
                        }
                        set
                    } else {
                        raw.split(",").map { it.trim() }.filter { it.isNotEmpty() }.toSet()
                    }
                } else {
                    emptySet()
                }
            } catch (_: Throwable) {
                emptySet()
            }
        } catch (_: Throwable) {
            emptySet()
        }

        host.uiState.update { it.copy(sortMode = savedSort, blockedLinkDomains = savedDomains) }
        initGoEngine(application)
        startMessageSyncPoller()
        startTorHealthPoller()
    }

    fun unlockDatabase(keyHex: String = "") {
        if (keyHex.isNotBlank()) {
            try {
                Mobile.setDatabaseKey(keyHex)
                host.engine?.setDatabaseKey(keyHex)
            } catch (_: Throwable) {}
        }
        if (!dbUnlockDeferred.isCompleted) {
            dbUnlockDeferred.complete(Unit)
        }
    }

    private fun initGoEngine(app: Application) {
        viewModelScope.launch(Dispatchers.IO) {
            try {
                if (!dbUnlockDeferred.isCompleted) {
                    dbUnlockDeferred.complete(Unit)
                }

                val keyHex = try {
                    org.nostr.golded.security.BiometricKeyManager.getOrGenerateDatabaseKey(app)
                } catch (t: Throwable) {
                    Log.w("NostrGoldED", "BiometricKeyManager notice: ${t.message}")
                    ""
                }
                if (keyHex.isNotBlank()) {
                    try {
                        Mobile.setDatabaseKey(keyHex)
                    } catch (t: Throwable) {
                        Log.w("NostrGoldED", "Mobile.setDatabaseKey notice: ${t.message}")
                    }
                }

                val dataDir = app.filesDir.absolutePath
                val cacheDir = app.cacheDir.absolutePath

                try {
                    Mobile.setBaseDataDir(dataDir)
                    Mobile.addSearchBase(dataDir)
                } catch (_: Throwable) {}

                val eng = Mobile.getEngine()
                try {
                    eng.setBaseDataDir(dataDir)
                } catch (_: Throwable) {}
                if (keyHex.isNotBlank()) {
                    try {
                        eng.setDatabaseKey(keyHex)
                    } catch (_: Throwable) {}
                }
                eng.init(dataDir, cacheDir, this@MainViewModel)
                eng.registerSecretGroupListener(this@MainViewModel)
                eng.setUpdateListener(this@MainViewModel)
                host.setEngine(eng)

                val prefsMode = host.prefs.getString(KEY_PRIVACY_MODE, null)
                val prefsConfigured = host.prefs.getBoolean(KEY_PRIVACY_MODE_CONFIGURED, false)
                val engineConfigured = try { eng.isPrivacyModeConfigured() } catch (_: Throwable) { false }
                val effectiveConfigured = prefsConfigured || engineConfigured
                val effectiveMode = if (prefsConfigured && !prefsMode.isNullOrBlank()) {
                    if (!engineConfigured) {
                        try { eng.setPrivacyMode(prefsMode) } catch (_: Throwable) {}
                    }
                    prefsMode
                } else {
                    try { eng.getPrivacyMode().ifBlank { "normal" } } catch (_: Throwable) { "normal" }
                }
                if (effectiveConfigured && !prefsConfigured) {
                    host.prefs.edit()
                        .putString(KEY_PRIVACY_MODE, effectiveMode)
                        .putBoolean(KEY_PRIVACY_MODE_CONFIGURED, true)
                        .apply()
                }
                val echoSigRandom = host.prefs.getBoolean("echo_sig_random_enabled", false)
                val echoSigCustom = host.prefs.getString("echo_sig_custom_text", "") ?: ""
                try { eng.setEchoSignatureSettings(echoSigRandom, echoSigCustom) } catch (_: Throwable) {}
                host.uiState.update {
                    it.copy(
                        privacyMode = effectiveMode,
                        isPrivacyModeConfigured = effectiveConfigured,
                        showPrivacyModeOnboardingDialog = !effectiveConfigured,
                        echoSigRandomEnabled = echoSigRandom,
                        echoSigCustomText = echoSigCustom
                    )
                }

                try {
                    eng.setCurrentAppVersion(BuildConfig.VERSION_CODE.toLong(), BuildConfig.VERSION_NAME)
                } catch (_: Throwable) {}

                viewModelScope.launch(Dispatchers.IO) {
                    delay(800)
                    checkForUpdates()
                }

                val searchDirsToRegister = mutableListOf<String>()
                app.filesDir?.let { searchDirsToRegister.add(it.absolutePath) }
                app.filesDir?.parentFile?.let {
                    searchDirsToRegister.add(it.absolutePath)
                    searchDirsToRegister.add(File(it, "databases").absolutePath)
                    searchDirsToRegister.add(File(it, "files").absolutePath)
                }
                app.getDatabasePath("nostr_storage.db")?.parentFile?.let { searchDirsToRegister.add(it.absolutePath) }
                app.getExternalFilesDir(null)?.let {
                    searchDirsToRegister.add(it.absolutePath)
                }
                try {
                    if (Environment.getExternalStorageState() == Environment.MEDIA_MOUNTED && canAccessExternalPublicBackup()) {
                        searchDirsToRegister.add(File(Environment.getExternalStoragePublicDirectory(Environment.DIRECTORY_DOCUMENTS), "NostrGoldED_Backups").absolutePath)
                    }
                } catch (_: Throwable) {}
                for (d in listOf(
                    "/data/data/org.nostr.golded", "/data/data/org.nostr.golded/files", "/data/data/org.nostr.golded/databases",
                    "/data/user/0/org.nostr.golded", "/data/user/0/org.nostr.golded/files", "/data/user/0/org.nostr.golded/databases"
                )) {
                    searchDirsToRegister.add(d)
                }
                for (p in searchDirsToRegister.distinct()) {
                    try { eng.addSearchBase(p) } catch (_: Throwable) {}
                }

                loadNetworksFromEngine()

                val hasLiveProfiles = run {
                    fun hasProfileFiles(dir: File?): Boolean {
                        if (dir == null || !dir.isDirectory) return false
                        return dir.listFiles { _, n ->
                            n.startsWith("nostr_") && (n.endsWith(".json") || n.endsWith(".db"))
                        }?.isNotEmpty() == true
                    }
                    val netsDir = File(app.filesDir, "networks")
                    val inNets = netsDir.listFiles { d -> d.isDirectory && d.name != "downloads" }
                        ?.any { hasProfileFiles(it) } == true
                    inNets || hasProfileFiles(app.filesDir)
                }
                if (!hasLiveProfiles) {
                    restoreProfilesAndSettings(manual = false)
                }

                loadAccountsFromEngine()
                loadSecretGroupsFromEngine()
                loadNetworksFromEngine()
                loadDiscoveredUsersFromEngine()

                val defNetName = org.nostr.golded.util.NetworkProfileDefaults.defaultNetworkName()
                val defNetKey = org.nostr.golded.util.NetworkProfileDefaults.defaultNetworkKey()
                val defArea = org.nostr.golded.util.NetworkProfileDefaults.defaultGeneralArea()
                val savedNetName = try { host.prefs.getString(KEY_LAST_NETWORK_NAME, defNetName) ?: defNetName } catch (_: Throwable) { defNetName }
                val savedNetKey = try { host.prefs.getString(KEY_LAST_NETWORK_KEY, defNetKey) ?: defNetKey } catch (_: Throwable) { defNetKey }
                val defaultAreaForNet = if (org.nostr.golded.util.NetworkProfileDefaults.isDefaultNetworkKey(savedNetKey)) defArea else "NETMAIL"
                var savedArea = try { host.prefs.getString(KEY_LAST_AREA, defaultAreaForNet) ?: defaultAreaForNet } catch (_: Throwable) { defaultAreaForNet }
                if (defaultAreaForNet == "NETMAIL" && (savedArea == "RU.NOSTR.BBS" || savedArea == defArea)) {
                    savedArea = "NETMAIL"
                }

                val isClientAlreadyRunning = try { eng.isClientActive() } catch (_: Throwable) { false }
                val currentRunningProf = try { eng.getCurrentProfile() } catch (_: Throwable) { "" }

                if (isClientAlreadyRunning && currentRunningProf.isNotBlank()) {
                    Log.i("NostrGoldED", "Engine is already running profile '$currentRunningProf' in foreground service, attaching smoothly")
                    host.uiState.update {
                        it.copy(
                            isStartupPickerOpen = false,
                            currentProfile = currentRunningProf,
                            currentNetworkName = savedNetName,
                            currentNetworkKey = savedNetKey,
                            selectedArea = savedArea
                        )
                    }
                } else {
                    Log.i("NostrGoldED", "Starting onboarding flow: Step 1 (Network Picker) -> Step 2 (Profile Picker)")
                    host.uiState.update {
                        it.copy(
                            isStartupPickerOpen = true,
                            currentProfile = null,
                            currentNetworkName = savedNetName,
                            currentNetworkKey = savedNetKey,
                            selectedArea = savedArea
                        )
                    }
                }

                loadContactsFromEngine()
                loadBlockedUsersFromEngine()
                loadPrivacyOptions()
                loadDownloadedFiles()
                loadMediaTransportMode()
                refreshAreasAndMessages(targetArea = savedArea)
                startConferenceStreamingPoller()

                try {
                    eng.setCurrentAppVersion(BuildConfig.VERSION_CODE.toLong(), BuildConfig.VERSION_NAME)
                } catch (_: Throwable) {}

                try {
                    val st = eng.updateStatusJSON
                    if (!st.isNullOrBlank()) {
                        parseUpdateStatusJSON(st)
                    }
                } catch (_: Throwable) {}
                viewModelScope.launch(Dispatchers.IO) {
                    delay(1200)
                    checkForUpdates()
                }

                viewModelScope.launch(Dispatchers.IO) {
                    delay(300)
                    loadAccountsFromEngine()
                }
            } catch (e: Throwable) {
                Log.e("NostrGoldED", "Failed to initialize Go Mobile engine: ${e.message}", e)
                host.uiState.update { it.copy(isStartupPickerOpen = true) }
            }
        }
    }

    private var lowPowerDebounceJob: Job? = null

    fun onAppForegrounded() {
        host.isAppInForeground = true
        lowPowerDebounceJob?.cancel()
        lowPowerDebounceJob = null
        viewModelScope.launch(Dispatchers.IO) {
            try {
                (host.engine ?: Mobile.getEngine())?.exitLowPowerMode()
            } catch (e: Throwable) {
                Log.w("NostrGoldED", "exitLowPowerMode on foreground error: ${e.message}")
            }
        }
        startMessageSyncPoller()
        startTorHealthPoller()
        if (uiState.value.activeChat.isOpen) {
            startChatPoller()
        }
        if (uiState.value.activeCall.isActive) {
            startCallPoller()
        }
    }

    fun onAppBackgrounded() {
        host.isAppInForeground = false
        cancelMessageSyncPoller()
        cancelTorHealthPoller()
        cancelChatPollers()
        voiceCallSub.cancelPollerIfIdle()

        lowPowerDebounceJob?.cancel()
        lowPowerDebounceJob = viewModelScope.launch {
            delay(10_000L)
            if (!host.isAppInForeground &&
                !uiState.value.activeCall.isActive &&
                uiState.value.activeFileTransfer?.isActive != true &&
                uiState.value.updateDownloadProgress < 0
            ) {
                withContext(Dispatchers.IO) {
                    try {
                        (host.engine ?: Mobile.getEngine())?.enterLowPowerMode()
                    } catch (e: Throwable) {
                        Log.w("NostrGoldED", "enterLowPowerMode on background error: ${e.message}")
                    }
                }
            }
        }
    }

    fun onResume() {
        viewModelScope.launch(Dispatchers.IO) {
            try {
                if (uiState.value.activeFileTransfer?.isActive != true) {
                    host.engine?.resumeApp()
                }
                delay(600)
                loadContactsFromEngine()
                loadChatDialogs()
                loadSecretGroupsFromEngine()
                val currentGroupId = uiState.value.selectedSecretGroupId
                if (!currentGroupId.isNullOrBlank()) {
                    selectSecretGroup(currentGroupId)
                }
                if (uiState.value.activeChat.isOpen) {
                    loadChatMessages()
                }
                refreshAreasAndMessages()
            } catch (e: Exception) {
                Log.w("NostrGoldED", "onResume error: ${e.message}")
            }
        }
    }

    // --- EventListener dispatches ---
    override fun onNewMessage(area: String?, messageJSON: String?) {
        bbsSub.onNewMessage(area, messageJSON)
    }

    override fun onIncomingDM(dmJSON: String?) {
        chatSub.onIncomingDM(dmJSON)
    }

    override fun onCallStateChanged(state: String?, peerNick: String?, duration: String?) {
        voiceCallSub.onCallStateChanged(state, peerNick, duration)
    }

    override fun onCallAudioActivity(isMeSpeaking: Boolean, isPeerSpeaking: Boolean, myLevel: Long, peerLevel: Long) {
        voiceCallSub.onCallAudioActivity(isMeSpeaking, isPeerSpeaking, myLevel, peerLevel)
    }

    override fun onIncomingFileOffer(offerJSON: String?) {
        filesSub.onIncomingFileOffer(offerJSON)
    }

    override fun onP2PTransferUpdate(fileId: String?, status: String?, progress: Double, speed: String?) {
        filesSub.onP2PTransferUpdate(fileId, status, progress, speed)
    }

    override fun onNetworkChanged(netName: String?, onionAddr: String?, torConnected: Boolean) {
        accountsNetworkSub.onNetworkChanged(netName, onionAddr, torConnected)
    }

    override fun onLogMessage(level: String?, message: String?) {
        accountsNetworkSub.onLogMessage(level, message)
    }

    fun setPrivacyMode(mode: String) {
        val normalized = if (mode.equals("secret", ignoreCase = true)) "secret" else "normal"
        host.prefs.edit()
            .putString(KEY_PRIVACY_MODE, normalized)
            .putBoolean(KEY_PRIVACY_MODE_CONFIGURED, true)
            .apply()
        host.uiState.update {
            it.copy(
                privacyMode = normalized,
                isPrivacyModeConfigured = true,
                showPrivacyModeOnboardingDialog = false,
                isTorEnabled = if (normalized == "secret") true else it.isTorEnabled
            )
        }
        viewModelScope.launch(Dispatchers.IO) {
            try {
                host.engine?.setPrivacyMode(normalized)
                val running = try { host.engine?.isTorRunning() ?: false } catch (_: Throwable) { false }
                val enabled = try { host.engine?.isTorEnabled() ?: (normalized == "secret") } catch (_: Throwable) { normalized == "secret" }
                host.uiState.update { it.copy(isTorRunning = running, isTorEnabled = enabled) }
            } catch (t: Throwable) {
                Log.w("NostrGoldED", "setPrivacyMode notice: ${t.message}")
            }
        }
    }

    @Volatile
    private var lastBackgroundAtMs: Long = 0L

    fun refreshProfileSecurityPolicy() {
        viewModelScope.launch(Dispatchers.IO) {
            try {
                val raw = host.engine?.profileSecurityPolicyJSON ?: return@launch
                val obj = org.json.JSONObject(raw)
                val pMode = obj.optString("privacy_mode", "normal")
                val lockMode = obj.optString("lock_mode", "none")
                val autoLock = obj.optInt("auto_lock_timeout_sec", -1)
                val cover = obj.optBoolean("cover_traffic_enabled", true)
                host.uiState.update {
                    it.copy(
                        privacyMode = pMode,
                        profileLockMode = lockMode,
                        profileAutoLockTimeoutSec = autoLock,
                        profileCoverTrafficEnabled = cover
                    )
                }
            } catch (t: Throwable) {
                Log.w("NostrGoldED", "refreshProfileSecurityPolicy notice: ${t.message}")
            }
        }
    }

    fun updateProfileSecurityPolicy(coverTrafficEnabled: Boolean, autoLockTimeoutSec: Int) {
        viewModelScope.launch(Dispatchers.IO) {
            try {
                val eng = host.engine ?: return@launch
                val obj = org.json.JSONObject(eng.profileSecurityPolicyJSON)
                obj.put("cover_traffic_enabled", coverTrafficEnabled)
                obj.put("auto_lock_timeout_sec", autoLockTimeoutSec)
                eng.setProfileSecurityPolicyJSON(obj.toString())
                refreshProfileSecurityPolicy()
            } catch (t: Throwable) {
                Log.w("NostrGoldED", "updateProfileSecurityPolicy notice: ${t.message}")
            }
        }
    }

    fun finalizeProfileSecuritySetup(
        activity: androidx.fragment.app.FragmentActivity?,
        privacyMode: String,
        csPreset: String,
        lockMode: String,
        autoLockTimeoutSec: Int,
        coverTrafficEnabled: Boolean,
        passphrase: String,
        recoveryPassword: String
    ) {
        val state = host.uiState.value
        if (state.isSecuritySetupSaving) return
        val profileName = state.pendingSecuritySetupProfile
        val netName = state.pendingSecuritySetupNetName
        val netKey = state.pendingSecuritySetupNetKey
        if (profileName.isBlank()) return

        host.uiState.update { it.copy(isSecuritySetupSaving = true, securitySetupError = null) }

        val completeGoFinalize: (String) -> Unit = { effectiveLockMode ->
            viewModelScope.launch(Dispatchers.IO) {
                try {
                    val eng = host.requireOrGetEngine()
                    if (eng == null) {
                        host.uiState.update {
                            it.copy(
                                isSecuritySetupSaving = false,
                                securitySetupError = "Engine is not initialized yet"
                            )
                        }
                        return@launch
                    }
                    val polObj = org.json.JSONObject().apply {
                        put("privacy_mode", privacyMode)
                        put("privacy_mode_configured", true)
                        put("security_configured", true)
                        put("content_security", org.json.JSONObject().apply { put("preset", csPreset) })
                        put("cover_traffic_enabled", coverTrafficEnabled)
                        put("lock_mode", effectiveLockMode)
                        put("auto_lock_timeout_sec", autoLockTimeoutSec)
                    }
                    eng.finalizeProfileSecuritySetup(
                        profileName,
                        netKey,
                        polObj.toString(),
                        if (effectiveLockMode == "passphrase") passphrase else "",
                        if (effectiveLockMode != "none") recoveryPassword else ""
                    )
                    host.prefs.edit()
                        .putString(KEY_LAST_PROFILE, profileName)
                        .putString(KEY_LAST_NETWORK_NAME, netName)
                        .putString(KEY_LAST_NETWORK_KEY, netKey)
                        .apply()

                    val defaultFallbackArea = if (org.nostr.golded.util.NetworkProfileDefaults.isDefaultNetworkKey(netKey)) {
                        org.nostr.golded.util.NetworkProfileDefaults.defaultGeneralArea()
                    } else "NETMAIL"

                    host.uiState.update {
                        it.copy(
                            pendingSecuritySetupProfile = "",
                            pendingSecuritySetupNetName = "",
                            pendingSecuritySetupNetKey = "",
                            isSecuritySetupSaving = false,
                            securitySetupError = null,
                            currentProfile = profileName,
                            currentProfileName = profileName,
                            currentNickname = profileName,
                            currentNetworkName = netName,
                            currentNetworkKey = netKey,
                            selectedArea = defaultFallbackArea,
                            privacyMode = privacyMode,
                            profileLockMode = effectiveLockMode,
                            profileAutoLockTimeoutSec = autoLockTimeoutSec,
                            profileCoverTrafficEnabled = coverTrafficEnabled,
                            statusMessage = "Profile $profileName ready",
                            errorMessage = null
                        )
                    }
                    try {
                        org.nostr.golded.service.NostrCoreForegroundService.startService(host.app, profileName, netName, netKey)
                    } catch (_: Throwable) {}
                    loadAccountsFromEngine()
                    loadContactsFromEngine()
                    loadBlockedUsersFromEngine()
                    host.loadPrivacyOptions()
                    host.loadChatDialogs()
                    host.loadSecretGroupsFromEngine()
                    host.refreshAreasAndMessages(targetArea = defaultFallbackArea, forceSelectFirst = true)
                    host.startConferenceStreamingPoller()
                } catch (t: Throwable) {
                    val msg = t.message ?: "Security setup failed"
                    host.uiState.update {
                        it.copy(
                            isSecuritySetupSaving = false,
                            securitySetupError = msg,
                            errorMessage = msg
                        )
                    }
                }
            }
        }

        if (lockMode == "keystore_biometric") {
            if (activity == null) {
                host.uiState.update {
                    it.copy(
                        isSecuritySetupSaving = false,
                        securitySetupError = "Activity unavailable for biometric prompt"
                    )
                }
                return
            }
            val dekBytes = ByteArray(32)
            java.security.SecureRandom().nextBytes(dekBytes)
            val dekHex = dekBytes.joinToString("") { "%02x".format(it) }
            dekBytes.fill(0)
            org.nostr.golded.security.BiometricKeyManager.wrapProfileDEKWithBiometric(
                activity = activity,
                profileKey = "$netKey/$profileName",
                dekHex = dekHex,
                title = "Protect Profile: $profileName",
                subtitle = "Confirm fingerprint or device PIN",
                onSuccess = {
                    viewModelScope.launch(Dispatchers.IO) {
                        try {
                            val eng = host.requireOrGetEngine()
                            if (eng == null) {
                                host.uiState.update {
                                    it.copy(
                                        isSecuritySetupSaving = false,
                                        securitySetupError = "Engine is not initialized yet"
                                    )
                                }
                                return@launch
                            }
                            eng.rekeyAndSetProfileDatabaseKey(profileName, netKey, dekHex)
                            completeGoFinalize("keystore_biometric")
                        } catch (t: Throwable) {
                            val msg = t.message ?: "KeyStore rekey failed"
                            host.uiState.update {
                                it.copy(
                                    isSecuritySetupSaving = false,
                                    securitySetupError = msg,
                                    errorMessage = msg
                                )
                            }
                        }
                    }
                },
                onError = { msg, _ ->
                    host.uiState.update {
                        it.copy(
                            isSecuritySetupSaving = false,
                            securitySetupError = msg,
                            errorMessage = msg
                        )
                    }
                }
            )
        } else {
            completeGoFinalize(lockMode)
        }
    }

    fun unlockPendingAccountWithBiometric(activity: androidx.fragment.app.FragmentActivity) {
        val account = host.uiState.value.pendingUnlockAccount ?: return
        val profileKey = "${account.networkKey}/${account.profileName}"
        org.nostr.golded.security.BiometricKeyManager.unwrapProfileDEKWithBiometric(
            activity = activity,
            profileKey = profileKey,
            title = "Unlock ${account.nickname}",
            subtitle = "Authenticate with biometrics or device PIN",
            onSuccess = { dekHex ->
                viewModelScope.launch(Dispatchers.IO) {
                    try {
                        val eng = host.requireOrGetEngine() ?: return@launch
                        eng.setProfileDatabaseKey(account.profileName, account.networkKey, dekHex)
                        host.uiState.update { it.copy(pendingUnlockAccount = null, pendingUnlockError = null) }
                        selectAccount(account)
                        refreshProfileSecurityPolicy()
                    } catch (t: Throwable) {
                        host.uiState.update { it.copy(pendingUnlockError = t.message) }
                    }
                }
            },
            onError = { msg, invalidated ->
                host.uiState.update {
                    it.copy(
                        pendingUnlockKeyInvalidated = invalidated,
                        pendingUnlockError = msg
                    )
                }
            }
        )
    }

    fun unlockPendingAccountWithPassphrase(passphrase: String) {
        val account = host.uiState.value.pendingUnlockAccount ?: return
        viewModelScope.launch(Dispatchers.IO) {
            try {
                val eng = host.requireOrGetEngine() ?: return@launch
                eng.unlockProfileWithPassphrase(account.profileName, account.networkKey, passphrase)
                host.uiState.update { it.copy(pendingUnlockAccount = null, pendingUnlockError = null) }
                selectAccount(account)
                refreshProfileSecurityPolicy()
            } catch (t: Throwable) {
                host.uiState.update { it.copy(pendingUnlockError = t.message ?: "Invalid passphrase") }
            }
        }
    }

    fun unlockPendingAccountWithRecovery(
        recoveryPassword: String,
        rebindBiometric: Boolean,
        activity: androidx.fragment.app.FragmentActivity?
    ) {
        val account = host.uiState.value.pendingUnlockAccount ?: return
        viewModelScope.launch(Dispatchers.IO) {
            try {
                val eng = host.requireOrGetEngine() ?: return@launch
                eng.unlockProfileWithRecovery(account.profileName, account.networkKey, recoveryPassword)
                if (rebindBiometric && activity != null) {
                    val dekBytes = ByteArray(32)
                    java.security.SecureRandom().nextBytes(dekBytes)
                    val newDekHex = dekBytes.joinToString("") { "%02x".format(it) }
                    dekBytes.fill(0)
                    withContext(Dispatchers.Main) {
                        org.nostr.golded.security.BiometricKeyManager.wrapProfileDEKWithBiometric(
                            activity = activity,
                            profileKey = "${account.networkKey}/${account.profileName}",
                            dekHex = newDekHex,
                            title = "Re-bind Biometrics: ${account.nickname}",
                            subtitle = "Authenticate to re-enable biometric unlock",
                            onSuccess = {
                                viewModelScope.launch(Dispatchers.IO) {
                                    try {
                                        eng.rekeyAndSetProfileDatabaseKey(account.profileName, account.networkKey, newDekHex)
                                        if (recoveryPassword.isNotBlank()) {
                                            eng.setProfileRecoveryPassword(account.profileName, account.networkKey, recoveryPassword)
                                        }
                                        host.uiState.update { it.copy(pendingUnlockAccount = null, pendingUnlockKeyInvalidated = false, pendingUnlockError = null) }
                                        selectAccount(account)
                                        refreshProfileSecurityPolicy()
                                    } catch (t: Throwable) {
                                        host.uiState.update { it.copy(pendingUnlockError = t.message ?: "Failed to re-bind biometric key") }
                                    }
                                }
                            },
                            onError = { msg, _ ->
                                host.uiState.update { it.copy(pendingUnlockError = msg) }
                            }
                        )
                    }
                    return@launch
                }
                host.uiState.update { it.copy(pendingUnlockAccount = null, pendingUnlockKeyInvalidated = false, pendingUnlockError = null) }
                selectAccount(account)
                refreshProfileSecurityPolicy()
            } catch (t: Throwable) {
                host.uiState.update { it.copy(pendingUnlockError = t.message ?: "Invalid recovery password") }
            }
        }
    }

    fun dismissPendingUnlock() {
        host.uiState.update {
            it.copy(
                pendingUnlockAccount = null,
                pendingUnlockKeyInvalidated = false,
                pendingUnlockError = null
            )
        }
    }

    fun lockActiveProfile() {
        viewModelScope.launch(Dispatchers.IO) {
            try {
                host.engine?.lockActiveProfile()
            } catch (_: Throwable) {}
            try {
                org.nostr.golded.service.NostrCoreForegroundService.stopService(host.app)
            } catch (_: Throwable) {}

            host.uiState.update {
                it.copy(
                    isStartupPickerOpen = true,
                    currentProfile = null,
                    currentProfileName = "",
                    currentNickname = "",
                    myPubkey = "",
                    myNpub = "",
                    areas = emptyList(),
                    messages = emptyList(),
                    pendingUnlockAccount = null,
                    pendingUnlockError = null,
                    pendingUnlockKeyInvalidated = false,
                    pendingUnlockHasRecovery = false
                )
            }
        }
    }

    fun checkAutoLockOnBackground() {
        lastBackgroundAtMs = System.currentTimeMillis()
        val s = host.uiState.value
        if (s.profileLockMode != "none" && s.profileAutoLockTimeoutSec == 0) {
            lockActiveProfile()
        }
    }

    fun checkAutoLockOnForeground() {
        val s = host.uiState.value
        val sec = s.profileAutoLockTimeoutSec
        if (s.profileLockMode != "none" && sec > 0 && lastBackgroundAtMs > 0L) {
            val elapsed = System.currentTimeMillis() - lastBackgroundAtMs
            if (elapsed >= sec * 1000L) {
                lockActiveProfile()
            }
        }
        lastBackgroundAtMs = 0L
    }

    fun openSecuritySetupForActiveProfile() {
        val s = host.uiState.value
        val prof = s.currentProfileName.orEmpty().ifBlank { s.currentProfile.orEmpty() }
        if (prof.isBlank()) return
        host.uiState.update {
            it.copy(
                pendingSecuritySetupProfile = prof,
                pendingSecuritySetupNetName = s.currentNetworkName.orEmpty(),
                pendingSecuritySetupNetKey = s.currentNetworkKey.orEmpty(),
                isSecuritySetupSaving = false,
                securitySetupError = null
            )
        }
    }

    fun setEchoSignatureSettings(randomEnabled: Boolean, customText: String) {
        val trimmed = customText.trim()
        host.prefs.edit()
            .putBoolean("echo_sig_random_enabled", randomEnabled)
            .putString("echo_sig_custom_text", trimmed)
            .apply()
        host.uiState.update {
            it.copy(
                echoSigRandomEnabled = randomEnabled,
                echoSigCustomText = trimmed
            )
        }
        viewModelScope.launch(Dispatchers.IO) {
            try {
                host.engine?.setEchoSignatureSettings(randomEnabled, trimmed)
            } catch (t: Throwable) {
                Log.w("NostrGoldED", "setEchoSignatureSettings notice: ${t.message}")
            }
        }
    }

    fun dismissOrbotRequiredDialog() {
        host.uiState.update { it.copy(showOrbotRequiredDialog = false) }
    }

    fun checkClockStatusJson(): String {
        val eng = host.engine ?: return """{"state":"local","status":"unknown","synced":false,"offset_sec":0,"relay_count":0,"last_sync_ts":0}"""
        return try {
            val method = eng.javaClass.getMethod("checkClockSkewJSON")
            (method.invoke(eng) as? String)?.ifBlank { null }
                ?: """{"state":"local","status":"unknown","synced":false,"offset_sec":0,"relay_count":0,"last_sync_ts":0}"""
        } catch (_: Throwable) {
            """{"state":"local","status":"unknown","synced":false,"offset_sec":0,"relay_count":0,"last_sync_ts":0}"""
        }
    }

    @Volatile
    private var pendingDeepLinkUri: String? = null
    private var deepLinkWatcherStarted = false

    private fun ensureDeepLinkWatcher() {
        if (deepLinkWatcherStarted) return
        deepLinkWatcherStarted = true
        viewModelScope.launch {
            host.uiState.collect { st ->
                val pending = pendingDeepLinkUri
                if (!pending.isNullOrBlank() &&
                    host.engine != null &&
                    !st.isStartupPickerOpen &&
                    !st.isProfileLoading &&
                    !st.currentProfile.isNullOrBlank()
                ) {
                    pendingDeepLinkUri = null
                    executeDeepLinkInternal(pending)
                }
            }
        }
    }

    fun enqueueDeepLink(rawUri: String) {
        val clean = rawUri.trim()
        if (clean.isEmpty()) return
        ensureDeepLinkWatcher()
        val st = host.uiState.value
        if (host.engine != null && !st.isStartupPickerOpen && !st.isProfileLoading && !st.currentProfile.isNullOrBlank()) {
            pendingDeepLinkUri = null
            executeDeepLinkInternal(clean)
        } else {
            pendingDeepLinkUri = clean
        }
    }

    fun dismissDeepLinkDialogs() {
        host.uiState.update {
            it.copy(
                deepLinkAccessDeniedDialog = false,
                deepLinkUnknownUser = null
            )
        }
    }

    private fun executeDeepLinkInternal(rawUri: String) {
        viewModelScope.launch(Dispatchers.IO) {
            val eng = host.engine ?: run {
                pendingDeepLinkUri = rawUri
                return@launch
            }
            try {
                val rawJson = eng.resolveDeepLinkJSON(rawUri)
                val obj = org.json.JSONObject(rawJson)
                val ok = obj.optBoolean("ok", false)
                if (!ok) {
                    if (obj.optBoolean("access_denied", false)) {
                        host.uiState.update { it.copy(deepLinkAccessDeniedDialog = true) }
                    } else {
                        val msg = getApplication<Application>().getString(org.nostr.golded.R.string.deeplink_invalid)
                        host.uiState.update { it.copy(statusMessage = msg) }
                    }
                    return@launch
                }

                val res = obj.optJSONObject("resolution") ?: return@launch
                val dl = res.optJSONObject("deeplink") ?: return@launch
                val dlType = dl.optString("type", "")

                when (dlType) {
                    "user" -> {
                        val pkHex = dl.optString("pubkey_hex", "")
                        val npub = dl.optString("npub", pkHex)
                        val hint = dl.optString("name_hint", "")
                        val isKnown = res.optBoolean("is_known_peer", false)
                        withContext(Dispatchers.Main) {
                            if (isKnown) {
                                openP2pChat(hint.ifBlank { npub.take(12) + "..." }, pkHex.ifBlank { npub })
                            } else {
                                host.uiState.update {
                                    it.copy(
                                        deepLinkUnknownUser = DeepLinkUserPrompt(
                                            pubkeyHex = pkHex,
                                            npub = npub,
                                            nameHint = hint
                                        )
                                    )
                                }
                            }
                        }
                    }

                    "echo", "post" -> {
                        val needsSwitch = res.optBoolean("needs_network_switch", false)
                        val targetKey = res.optString("target_network_key", "")
                        val targetName = res.optString("target_network_name", "")
                        val area = dl.optString("area", "")
                        val eventId = dl.optString("event_id", "")

                        val navigateInNetwork: () -> Unit = {
                            if (area.isNotBlank()) {
                                selectArea(area)
                            }
                            if (dlType == "post" && eventId.isNotBlank()) {
                                viewModelScope.launch(Dispatchers.IO) {
                                    var targetMsg = host.uiState.value.messages.firstOrNull {
                                        it.id.equals(eventId, ignoreCase = true)
                                    }
                                    if (targetMsg == null) {
                                        try { eng.fetchPostByID(eventId) } catch (_: Throwable) {}
                                        for (attempt in 1..6) {
                                            delay(600)
                                            refreshAreasAndMessages(targetArea = area.ifBlank { null })
                                            targetMsg = host.uiState.value.messages.firstOrNull {
                                                it.id.equals(eventId, ignoreCase = true)
                                            }
                                            if (targetMsg != null) break
                                        }
                                    }
                                    if (targetMsg != null) {
                                        withContext(Dispatchers.Main) {
                                            selectMessage(targetMsg)
                                        }
                                    }
                                }
                            }
                        }

                        if (needsSwitch && targetKey.isNotBlank()) {
                            val matchedNet = host.uiState.value.networks.firstOrNull {
                                it.key.equals(targetKey, ignoreCase = true) || it.onion.equals(targetKey, ignoreCase = true)
                            } ?: NetworkModel(
                                name = targetName.ifBlank { "VOQ" },
                                key = targetKey,
                                isSecret = !org.nostr.golded.util.NetworkProfileDefaults.isDefaultNetworkKey(targetKey)
                            )
                            withContext(Dispatchers.Main) {
                                selectNetwork(matchedNet) {
                                    navigateInNetwork()
                                }
                            }
                        } else {
                            withContext(Dispatchers.Main) {
                                navigateInNetwork()
                            }
                        }
                    }
                }
            } catch (t: Throwable) {
                Log.w("NostrGoldED", "executeDeepLinkInternal error: ${t.message}", t)
                val msg = getApplication<Application>().getString(org.nostr.golded.R.string.deeplink_invalid)
                host.uiState.update { it.copy(statusMessage = msg) }
            }
        }
    }

    fun shareDeepLink(
        context: android.content.Context,
        kind: String,
        targetId: String,
        areaOrHint: String = "",
        asWeb: Boolean = true
    ) {
        viewModelScope.launch(Dispatchers.IO) {
            val eng = host.engine ?: return@launch
            try {
                val raw = eng.buildShareDeepLinkJSON(kind, targetId, areaOrHint)
                val obj = org.json.JSONObject(raw)
                if (!obj.optBoolean("ok", false)) return@launch
                val voqUri = obj.optString("voq_uri", "")
                val webUrl = obj.optString("web_url", "")
                val chosen = if (asWeb && webUrl.isNotBlank()) webUrl else voqUri
                if (chosen.isBlank()) return@launch
                withContext(Dispatchers.Main) {
                    copyToClipboard(chosen, "VOQ Link")
                    val sendIntent = android.content.Intent(android.content.Intent.ACTION_SEND).apply {
                        type = "text/plain"
                        putExtra(android.content.Intent.EXTRA_TEXT, chosen)
                    }
                    context.startActivity(android.content.Intent.createChooser(sendIntent, null))
                }
            } catch (t: Throwable) {
                Log.w("NostrGoldED", "shareDeepLink error: ${t.message}")
            }
        }
    }

    override fun onCleared() {
        super.onCleared()
        cleanupCallState()
        host.close()
    }
}
