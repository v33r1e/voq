package org.nostr.golded.viewmodel

import android.app.Application
import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.PendingIntent
import android.content.Context
import android.content.Intent
import android.content.SharedPreferences
import android.os.Build
import android.util.Log
import androidx.core.app.NotificationCompat
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.cancel
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.SharingStarted
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.distinctUntilChanged
import kotlinx.coroutines.flow.map
import kotlinx.coroutines.flow.stateIn
import kotlinx.coroutines.flow.update
import mobile.EventListener
import mobile.Mobile
import org.json.JSONObject
import org.nostr.golded.MainActivity

/**
 * Shared runtime host interface for domain sub-ViewModels.
 * Breaks direct coupling between domain delegates while preserving atomic AppUiState updates.
 */
interface ViewModelHost {
    val app: Application
    val prefs: SharedPreferences
    val scope: CoroutineScope
    val uiState: MutableStateFlow<AppUiState>
    val engine: mobile.Engine?
    val eventListener: EventListener
    val secretGroupListener: mobile.SecretGroupEventListener
    val updateListener: mobile.UpdateListener

    val isAppInForeground: Boolean
    var lastMessageTreeVersion: Long
    var lastMessageTreeArea: String

    fun requireOrGetEngine(): mobile.Engine?
    fun setEngine(eng: mobile.Engine)
    fun canonicalArea(name: String?): String
    fun cleanP2pMessageBody(raw: String): String
    fun formatFileSize(bytes: Long): String
    fun showSystemNotification(title: String, message: String, fromNick: String, fromPK: String, silent: Boolean = false)

    // Cross-domain coordination hooks
    fun refreshAreasAndMessages(targetArea: String? = null, forceSelectFirst: Boolean = false)
    fun selectArea(areaName: String)
    fun cancelSelectAreaJob()
    fun startConferenceStreamingPoller()
    fun loadChatMessages(force: Boolean = false)
    fun loadChatDialogs()
    fun openP2pChat(peerNick: String, peerPK: String)
    fun sendChatMessage(text: String, attachPath: String = "", allowDirect: Boolean = false)
    fun loadContactsFromEngine()
    fun loadBlockedUsersFromEngine()
    fun loadPrivacyOptions()
    fun loadDownloadedFiles()
    fun loadFileTransfers()
    fun loadAccountsFromEngine()
    fun loadNetworksFromEngine()
    fun loadDiscoveredUsersFromEngine()
    fun loadSecretGroupsFromEngine()
    fun selectSecretGroup(groupId: String)
    fun loadDirectoryFromEngine()
    fun checkAndNotifyDatabaseReset()
    fun endVoiceCall()
    fun startCallPoller()
    fun cleanupCallState()
    fun parseUpdateStatusJSON(jsonStr: String)
    fun checkForUpdates()
    fun backupProfilesAndSettings(manual: Boolean = false): String
    fun restoreProfilesAndSettings(manual: Boolean = false): Boolean
    fun requireOrbotOrAllowSend(): Boolean
}

fun <T, R> StateFlow<T>.mapState(scope: CoroutineScope, transform: (T) -> R): StateFlow<R> =
    map(transform)
        .distinctUntilChanged()
        .stateIn(scope, SharingStarted.Eagerly, transform(value))

class DefaultViewModelHost(override val app: Application) : ViewModelHost {
    override val prefs: SharedPreferences by lazy {
        app.getSharedPreferences(MainViewModel.PREFS_NAME, Context.MODE_PRIVATE)
    }

    override val scope: CoroutineScope = CoroutineScope(SupervisorJob() + Dispatchers.Main.immediate)
    override val uiState: MutableStateFlow<AppUiState> = MutableStateFlow(AppUiState())

    @Volatile
    private var _engine: mobile.Engine? = try { Mobile.getEngine() } catch (_: Throwable) { null }

    override val engine: mobile.Engine?
        get() = _engine

    @Volatile
    override var isAppInForeground: Boolean = true

    @Volatile
    override var lastMessageTreeVersion: Long = 0L

    @Volatile
    override var lastMessageTreeArea: String = ""

    private lateinit var bbsDelegate: BbsActions
    private lateinit var chatDelegate: ChatActions
    private lateinit var voiceCallDelegate: VoiceCallActions
    private lateinit var secretGroupsDelegate: SecretGroupsActions
    private lateinit var filesDelegate: FilesActions
    private lateinit var accountsNetworkDelegate: AccountsNetworkActions
    private lateinit var updaterDelegate: UpdaterActions
    private lateinit var _eventListener: EventListener

    override val eventListener: EventListener
        get() = _eventListener

    override val secretGroupListener: mobile.SecretGroupEventListener
        get() = secretGroupsDelegate

    override val updateListener: mobile.UpdateListener
        get() = updaterDelegate

    fun bindDelegates(
        bbs: BbsActions,
        chat: ChatActions,
        voice: VoiceCallActions,
        secretGroups: SecretGroupsActions,
        files: FilesActions,
        accountsNetwork: AccountsNetworkActions,
        updater: UpdaterActions,
        eventListener: EventListener
    ) {
        this.bbsDelegate = bbs
        this.chatDelegate = chat
        this.voiceCallDelegate = voice
        this.secretGroupsDelegate = secretGroups
        this.filesDelegate = files
        this.accountsNetworkDelegate = accountsNetwork
        this.updaterDelegate = updater
        this._eventListener = eventListener
    }

    override fun requireOrGetEngine(): mobile.Engine? {
        val current = _engine
        if (current != null) return current
        val resolved = try { Mobile.getEngine() } catch (_: Throwable) { null }
        if (resolved != null) {
            _engine = resolved
        }
        return resolved
    }

    override fun setEngine(eng: mobile.Engine) {
        _engine = eng
    }

    override fun canonicalArea(name: String?): String {
        if (name.isNullOrBlank()) return ""
        val trimmed = name.trim()
        if (trimmed.equals("NETMAIL", ignoreCase = true)) return "NETMAIL"
        return trimmed.replace(Regex("\\.+"), ".").uppercase()
    }

    override fun cleanP2pMessageBody(raw: String): String {
        val trimmed = raw.trim()
        if (trimmed.startsWith("{")) {
            if (trimmed.contains("nostr_secret_group_invite_v1") || trimmed.contains("nostr_secret_group_invite_v2")) {
                return "✉️ Secret group invite"
            }
            if (trimmed.contains("nostr_secret_group_rekey_v1")) {
                return "🔑 Secret group key update"
            }
            if (trimmed.contains("\"p2p_chat\"")) {
                try {
                    val json = JSONObject(trimmed)
                    if (json.optBoolean("p2p_chat", false)) {
                        val text = json.optString("text", "")
                        if (text.isNotBlank()) {
                            return text
                        }
                    }
                } catch (_: Exception) {}
            }
        }
        return raw
    }

    override fun formatFileSize(bytes: Long): String {
        return when {
            bytes >= 1024 * 1024 * 1024 -> String.format("%.1f GB", bytes.toDouble() / (1024 * 1024 * 1024))
            bytes >= 1024 * 1024 -> String.format("%.1f MB", bytes.toDouble() / (1024 * 1024))
            bytes >= 1024 -> String.format("%.1f KB", bytes.toDouble() / 1024)
            else -> "$bytes B"
        }
    }

    override fun showSystemNotification(
        title: String,
        message: String,
        fromNick: String,
        fromPK: String,
        silent: Boolean
    ) {
        try {
            val notificationManager = app.getSystemService(Context.NOTIFICATION_SERVICE) as? NotificationManager ?: return

            val channelId = if (silent) "nostr_golded_silent_channel" else "nostr_golded_messages_channel"
            if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.O) {
                if (silent) {
                    val silentChannel = NotificationChannel(
                        channelId,
                        "Silent notifications (During calls)",
                        NotificationManager.IMPORTANCE_LOW
                    ).apply {
                        description = "Notifications without sound and vibration during active calls"
                        enableLights(false)
                        enableVibration(false)
                        setShowBadge(true)
                    }
                    notificationManager.createNotificationChannel(silentChannel)
                } else {
                    val channel = NotificationChannel(
                        channelId,
                        "Private messages (Netmail / DM)",
                        NotificationManager.IMPORTANCE_HIGH
                    ).apply {
                        description = "System notifications about new VOQ private messages"
                        enableLights(true)
                        lightColor = android.graphics.Color.parseColor("#FFD700")
                        enableVibration(true)
                        vibrationPattern = longArrayOf(0, 250, 150, 250)
                        lockscreenVisibility = NotificationCompat.VISIBILITY_PUBLIC
                        setShowBadge(true)
                    }
                    notificationManager.createNotificationChannel(channel)
                }
            }

            val intent = Intent(app, MainActivity::class.java).apply {
                flags = Intent.FLAG_ACTIVITY_SINGLE_TOP or Intent.FLAG_ACTIVITY_CLEAR_TOP
                putExtra("EXTRA_OPEN_CHAT_NICK", fromNick)
                putExtra("EXTRA_OPEN_CHAT_PK", fromPK)
            }

            val requestCode = if (fromPK.isNotBlank()) fromPK.hashCode() else fromNick.hashCode()
            val pendingIntent = PendingIntent.getActivity(
                app,
                requestCode,
                intent,
                PendingIntent.FLAG_UPDATE_CURRENT or PendingIntent.FLAG_IMMUTABLE
            )

            val openChatAction = NotificationCompat.Action.Builder(
                android.R.drawable.stat_notify_chat,
                "💬 Open chat",
                pendingIntent
            ).build()

            val builder = NotificationCompat.Builder(app, channelId)
                .setSmallIcon(android.R.drawable.stat_notify_chat)
                .setContentTitle(title)
                .setContentText(message)
                .setStyle(
                    NotificationCompat.BigTextStyle()
                        .bigText(message)
                        .setBigContentTitle(title)
                        .setSummaryText("Private message")
                )
                .setPriority(if (silent) NotificationCompat.PRIORITY_LOW else NotificationCompat.PRIORITY_HIGH)
                .setCategory(NotificationCompat.CATEGORY_MESSAGE)
                .setVisibility(NotificationCompat.VISIBILITY_PUBLIC)
                .setColor(android.graphics.Color.parseColor("#FFD700"))
                .setAutoCancel(true)
                .setContentIntent(pendingIntent)
                .addAction(openChatAction)

            if (silent) {
                builder.setSilent(true)
            } else {
                builder.setDefaults(NotificationCompat.DEFAULT_ALL)
            }

            notificationManager.notify(requestCode, builder.build())
        } catch (e: Exception) {
            Log.e("NostrGoldED", "Error posting system notification: ${e.message}")
        }
    }

    override fun refreshAreasAndMessages(targetArea: String?, forceSelectFirst: Boolean) {
        bbsDelegate.refreshAreasAndMessages(targetArea, forceSelectFirst)
    }

    override fun selectArea(areaName: String) {
        bbsDelegate.selectArea(areaName)
    }

    override fun cancelSelectAreaJob() {
        bbsDelegate.cancelSelectAreaJob()
    }

    override fun startConferenceStreamingPoller() {
        bbsDelegate.startConferenceStreamingPoller()
    }

    override fun loadChatMessages(force: Boolean) {
        chatDelegate.loadChatMessages(force)
    }

    override fun loadChatDialogs() {
        chatDelegate.loadChatDialogs()
    }

    override fun openP2pChat(peerNick: String, peerPK: String) {
        chatDelegate.openP2pChat(peerNick, peerPK)
    }

    override fun sendChatMessage(text: String, attachPath: String, allowDirect: Boolean) {
        chatDelegate.sendChatMessage(text, attachPath, allowDirect)
    }

    override fun loadContactsFromEngine() {
        accountsNetworkDelegate.loadContactsFromEngine()
    }

    override fun loadBlockedUsersFromEngine() {
        accountsNetworkDelegate.loadBlockedUsersFromEngine()
    }

    override fun loadPrivacyOptions() {
        chatDelegate.loadPrivacyOptions()
    }

    override fun loadDownloadedFiles() {
        filesDelegate.loadDownloadedFiles()
    }

    override fun loadFileTransfers() {
        filesDelegate.loadFileTransfers()
    }

    override fun loadAccountsFromEngine() {
        accountsNetworkDelegate.loadAccountsFromEngine()
    }

    override fun loadNetworksFromEngine() {
        accountsNetworkDelegate.loadNetworksFromEngine()
    }

    override fun loadDiscoveredUsersFromEngine() {
        accountsNetworkDelegate.loadDiscoveredUsersFromEngine()
    }

    override fun loadSecretGroupsFromEngine() {
        secretGroupsDelegate.loadSecretGroupsFromEngine()
    }

    override fun selectSecretGroup(groupId: String) {
        secretGroupsDelegate.selectSecretGroup(groupId)
    }

    override fun loadDirectoryFromEngine() {
        accountsNetworkDelegate.loadDirectoryFromEngine()
    }

    override fun checkAndNotifyDatabaseReset() {
        accountsNetworkDelegate.checkAndNotifyDatabaseReset()
    }

    override fun endVoiceCall() {
        voiceCallDelegate.endVoiceCall()
    }

    override fun startCallPoller() {
        voiceCallDelegate.startCallPoller()
    }

    override fun cleanupCallState() {
        voiceCallDelegate.cleanupCallState()
    }

    override fun parseUpdateStatusJSON(jsonStr: String) {
        updaterDelegate.parseUpdateStatusJSON(jsonStr)
    }

    override fun checkForUpdates() {
        updaterDelegate.checkForUpdates()
    }

    override fun backupProfilesAndSettings(manual: Boolean): String {
        return accountsNetworkDelegate.backupProfilesAndSettings(manual)
    }

    override fun restoreProfilesAndSettings(manual: Boolean): Boolean {
        return accountsNetworkDelegate.restoreProfilesAndSettings(manual)
    }

    override fun requireOrbotOrAllowSend(): Boolean {
        val state = uiState.value
        if (state.privacyMode != "secret") return true
        val torOk = state.isTorRunning || (try {
            engine?.canSendOverCurrentTransport() == true
        } catch (_: Throwable) {
            false
        })
        if (!torOk) {
            uiState.update { it.copy(showOrbotRequiredDialog = true) }
            return false
        }
        return true
    }

    fun close() {
        scope.cancel()
    }
}
