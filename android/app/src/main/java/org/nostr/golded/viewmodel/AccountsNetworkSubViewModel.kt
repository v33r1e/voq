package org.nostr.golded.viewmodel

import android.Manifest
import android.content.ClipData
import android.content.ClipboardManager
import android.content.Context
import android.content.Intent
import android.content.pm.PackageManager
import android.net.Uri
import android.os.Build
import android.os.Environment
import android.util.Log
import androidx.core.content.ContextCompat
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.update
import kotlinx.coroutines.isActive
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import kotlinx.coroutines.withTimeout
import mobile.Mobile
import org.json.JSONArray
import org.json.JSONObject
import org.nostr.golded.audio.CyberSoundFX
import org.nostr.golded.service.CallNotificationHelper
import org.nostr.golded.service.NostrCoreForegroundService
import java.io.File
import java.net.InetSocketAddress
import java.net.Socket

interface AccountsNetworkActions {
    val accountsNetworkState: StateFlow<AccountsNetworkUiSlice>

    // URL safety & clipboard
    fun confirmUrl(url: String)
    fun dismissUrlConfirm()
    fun isDomainBlocked(url: String): Boolean
    fun toggleBlockDomain(url: String): Boolean
    fun proceedUrl(context: Context, url: String)
    fun copyToClipboard(text: String, label: String = "Nostr")

    // Tor routing
    fun startTorHealthPoller()
    fun cancelTorHealthPoller()
    fun refreshTorState()
    fun toggleTor()

    // Profiles, networks, contacts, directory, moderation, backup & recovery
    fun loadAccountsFromEngine()
    fun updateActiveKeys()
    fun loadNetworksFromEngine()
    fun loadDiscoveredUsersFromEngine()
    fun loadContactsFromEngine()
    fun loadBlockedUsersFromEngine()
    fun addContact(nick: String, addr: String, initialMessage: String = "Hi!")
    fun deleteContact(pubkey: String)
    fun cleanupContactsWithoutChat()
    fun setDirectoryOpen(open: Boolean)
    fun refreshDirectoryFromNetwork(force: Boolean = false)
    fun loadDirectoryFromEngine()
    fun publishSelfToDirectory(about: String = "")
    fun removeSelfFromDirectory()
    fun addContactFromDirectory(user: DirectoryUserModel, initialMessage: String = "Hi!")
    fun blockAuthor(pubkey: String, nick: String, reason: String = "Spam", area: String = "", asModerator: Boolean = false)
    fun unblockAuthor(pubkey: String)
    fun selectNetwork(network: NetworkModel, onComplete: (() -> Unit)? = null)
    fun addCustomNetwork(name: String, onionOrKey: String, autoSelect: Boolean = true, onComplete: (() -> Unit)? = null)
    fun joinSecretNetworkFromLink(uri: String)
    fun removeCustomNetwork(netKey: String)
    fun selectAccount(account: AccountModel)
    fun deleteAccount(profileName: String)
    fun renameAccount(oldNick: String, newNick: String)
    suspend fun checkNicknameCollision(nickname: String): CollisionCheckResult
    fun createAccount(nickname: String, netName: String, netKey: String, privKeyOrNsec: String = "")
    fun checkAndNotifyDatabaseReset()
    fun clearDatabaseResetNotice()
    fun clearSecurityUpgradeNotice()
    fun clearCorruptedDbError()
    fun recreateCorruptedDatabase(target: CorruptedDbTarget)
    fun resetMasterKeyAndRecreate(target: CorruptedDbTarget)
    fun canAccessExternalPublicBackup(): Boolean
    fun backupProfilesAndSettings(manual: Boolean = false): String
    fun restoreProfilesAndSettings(manual: Boolean = false): Boolean
    fun onNetworkChanged(netName: String?, onionAddr: String?, torConnected: Boolean)
    fun onLogMessage(level: String?, message: String?)
}

class AccountsNetworkSubViewModel(private val host: ViewModelHost) : AccountsNetworkActions {
    override val accountsNetworkState: StateFlow<AccountsNetworkUiSlice> = host.uiState.mapState(host.scope) { state ->
        AccountsNetworkUiSlice(
            currentProfile = state.currentProfile,
            currentProfileName = state.currentProfileName,
            currentNickname = state.currentNickname,
            myNpub = state.myNpub,
            myPubkey = state.myPubkey,
            currentNetworkName = state.currentNetworkName,
            currentNetworkKey = state.currentNetworkKey,
            accounts = state.accounts,
            networks = state.networks,
            contacts = state.contacts,
            blockedUsers = state.blockedUsers,
            directoryUsers = state.directoryUsers,
            isDirectoryPublished = state.isDirectoryPublished,
            isDirectoryLoading = state.isDirectoryLoading,
            isDirectoryOpen = state.isDirectoryOpen,
            isTorConnected = state.isTorConnected,
            isTorRunning = state.isTorRunning,
            isTorEnabled = state.isTorEnabled,
            torProxyAddr = state.torProxyAddr,
            isTorDialogOpen = state.isTorDialogOpen,
            isStartupPickerOpen = state.isStartupPickerOpen,
            isProfileLoading = state.isProfileLoading
        )
    }

    private var torHealthPollerJob: Job? = null
    private var lastDirectoryFetchTime: Long = 0L

    private fun extractHost(url: String): String = try {
        Uri.parse(url).host?.lowercase() ?: url.substringAfter("://").substringBefore("/").lowercase()
    } catch (_: Exception) {
        url.lowercase()
    }

    override fun confirmUrl(url: String) {
        val clean = url.trim()
        if (clean.isNotBlank()) {
            host.uiState.update { it.copy(activeUrlConfirm = clean) }
        }
    }

    override fun dismissUrlConfirm() {
        host.uiState.update { it.copy(activeUrlConfirm = null) }
    }

    override fun isDomainBlocked(url: String): Boolean {
        return host.uiState.value.blockedLinkDomains.contains(extractHost(url))
    }

    override fun toggleBlockDomain(url: String): Boolean {
        val hostName = extractHost(url)
        val current = host.uiState.value.blockedLinkDomains.toMutableSet()
        val nowBlocked = if (current.contains(hostName)) {
            current.remove(hostName)
            false
        } else {
            current.add(hostName)
            true
        }
        host.prefs.edit().putStringSet(MainViewModel.KEY_BLOCKED_LINK_DOMAINS, current).apply()
        host.uiState.update {
            it.copy(
                blockedLinkDomains = current,
                statusMessage = if (nowBlocked) "🚫 Domain '$hostName' blocked" else "✓ Domain '$hostName' unblocked"
            )
        }
        return nowBlocked
    }

    override fun proceedUrl(context: Context, url: String) {
        try {
            val uri = Uri.parse(url)
            val intent = Intent(Intent.ACTION_VIEW, uri).apply {
                addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)
            }
            val chooser = Intent.createChooser(intent, "Open link").apply {
                addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)
            }
            context.startActivity(chooser)
        } catch (e: Exception) {
            Log.e("NostrGoldED", "Failed to open link: ${e.message}")
            host.uiState.update { it.copy(errorMessage = "Failed to open link: ${e.message}") }
        }
    }

    override fun copyToClipboard(text: String, label: String) {
        try {
            val cm = host.app.getSystemService(Context.CLIPBOARD_SERVICE) as? ClipboardManager
            if (cm != null) {
                val clip = ClipData.newPlainText(label, text)
                cm.setPrimaryClip(clip)
                host.uiState.update { it.copy(statusMessage = "📋 Copied to clipboard: $text") }
            }
        } catch (e: Exception) {
            Log.e("NostrGoldED", "Clipboard error: ${e.message}")
        }
    }

    private fun checkLocalTorPorts(): Pair<Boolean, String> {
        val ports = intArrayOf(9050, 9150, 9052)
        for (port in ports) {
            try {
                Socket().use { socket ->
                    socket.connect(InetSocketAddress("127.0.0.1", port), 300)
                    return Pair(true, "127.0.0.1:$port")
                }
            } catch (_: Exception) {
            }
        }
        return Pair(false, "")
    }

    override fun startTorHealthPoller() {
        if (torHealthPollerJob?.isActive == true) return
        torHealthPollerJob = host.scope.launch(Dispatchers.IO) {
            while (isActive && host.isAppInForeground) {
                var nextDelay = 45000L
                try {
                    val eng = host.requireOrGetEngine()
                    val enabled = eng?.isTorEnabled() ?: false
                    val (portAvailable, foundProxy) = if (enabled && eng == null) checkLocalTorPorts() else Pair(false, "")
                    val running = enabled && ((eng?.isTorRunning() ?: false) || portAvailable)
                    val proxy = if (foundProxy.isNotEmpty()) {
                        foundProxy
                    } else if (running) {
                        val engProxy = eng?.getTorProxyAddr() ?: ""
                        if (engProxy.isNotBlank()) engProxy else "127.0.0.1:9050"
                    } else {
                        ""
                    }
                    val connected = enabled && running
                    val targetProxy = if (running) proxy else ""

                    host.uiState.update { current ->
                        if (current.isTorRunning == running &&
                            current.isTorEnabled == enabled &&
                            current.isTorConnected == connected &&
                            current.torProxyAddr == targetProxy) {
                            current
                        } else {
                            current.copy(
                                isTorRunning = running,
                                isTorEnabled = enabled,
                                isTorConnected = connected,
                                torProxyAddr = targetProxy
                            )
                        }
                    }
                    nextDelay = if (enabled) 45000L else 60000L
                } catch (e: Exception) {
                    Log.w("NostrGoldED", "Tor health check error: ${e.message}")
                }
                delay(nextDelay)
            }
        }
    }

    override fun cancelTorHealthPoller() {
        torHealthPollerJob?.cancel()
        torHealthPollerJob = null
    }

    override fun refreshTorState() {
        host.scope.launch(Dispatchers.IO) {
            try {
                val eng = host.requireOrGetEngine()
                val engRunning = eng?.isTorRunning() ?: false
                val (portAvailable, foundProxy) = if (!engRunning) checkLocalTorPorts() else Pair(false, "")
                val running = engRunning || portAvailable
                val enabled = eng?.isTorEnabled() ?: false
                val proxy = if (foundProxy.isNotEmpty()) {
                    foundProxy
                } else if (running) {
                    val engProxy = eng?.getTorProxyAddr() ?: ""
                    if (engProxy.isNotBlank()) engProxy else "127.0.0.1:9050"
                } else {
                    ""
                }
                val connected = enabled && running
                val targetProxy = if (running) proxy else ""

                host.uiState.update { current ->
                    if (current.isTorRunning == running &&
                        current.isTorEnabled == enabled &&
                        current.isTorConnected == connected &&
                        current.torProxyAddr == targetProxy) {
                        current
                    } else {
                        current.copy(
                            isTorRunning = running,
                            isTorEnabled = enabled,
                            isTorConnected = connected,
                            torProxyAddr = targetProxy
                        )
                    }
                }
            } catch (e: Exception) {
                Log.w("NostrGoldED", "Failed to refresh Tor state: ${e.message}")
            }
        }
    }

    override fun toggleTor() {
        host.scope.launch(Dispatchers.IO) {
            try {
                val eng = host.requireOrGetEngine() ?: return@launch
                val newState = eng.toggleTor()
                refreshTorState()
                withContext(Dispatchers.Main) {
                    host.uiState.update {
                        it.copy(
                            statusMessage = if (newState) "🧅 Tor routing ENABLED" else "🧅 Tor routing DISABLED"
                        )
                    }
                }
            } catch (e: Exception) {
                Log.e("NostrGoldED", "Failed to toggle Tor: ${e.message}")
            }
        }
    }

    override fun canAccessExternalPublicBackup(): Boolean {
        return try {
            val app = host.app
            if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.R) {
                Environment.isExternalStorageManager()
            } else if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.M) {
                ContextCompat.checkSelfPermission(
                    app,
                    Manifest.permission.WRITE_EXTERNAL_STORAGE
                ) == PackageManager.PERMISSION_GRANTED
            } else {
                true
            }
        } catch (_: Throwable) {
            false
        }
    }

    override fun loadAccountsFromEngine() {
        host.scope.launch(Dispatchers.IO) {
            val eng = host.requireOrGetEngine() ?: return@launch
            try {
                val jsonStr = eng.listAccountsJSON()
                Log.i("NostrGoldED", "Loaded accounts JSON from Go engine: $jsonStr")
                val jsonArr = JSONArray(jsonStr)
                val list = mutableListOf<AccountModel>()
                for (i in 0 until jsonArr.length()) {
                    val obj = jsonArr.getJSONObject(i)
                    val rawNick = obj.optString("nickname", obj.optString("name", "")).trim()
                    val rawProf = obj.optString("profile_name", "").trim()
                    val nick = if (rawNick.isNotBlank() && !rawNick.equals("default", ignoreCase = true)) {
                        rawNick
                    } else if (rawProf.isNotBlank() && !rawProf.equals("default", ignoreCase = true)) {
                        rawProf
                    } else {
                        "Main (default)"
                    }
                    val prof = if (rawProf.isNotBlank()) rawProf else (if (rawNick.isNotBlank()) rawNick else "default")
                    val nickLower = nick.lowercase().trim()
                    val profLower = prof.lowercase().trim()
                    if (nick.isBlank() || nickLower.startsWith("temp_scan_") || profLower.startsWith("temp_scan_") ||
                        nickLower.contains("backup") || profLower.contains("backup") || profLower == "prefs_backup") {
                        continue
                    }
                    var netName = obj.optString("network_name", "Public Nostr BBS")
                    var netKey = obj.optString("network_key", "")
                    val isSecret = obj.optBoolean("is_secret", false)
                    val pk = obj.optString("pubkey", obj.optString("pubkey_hex", ""))
                    val npub = obj.optString("npub", "")

                    if (org.nostr.golded.util.NetworkProfileDefaults.isLegacyTestNetworkKey(netKey)) {
                        continue
                    }

                    val isDef = org.nostr.golded.util.NetworkProfileDefaults.isDefaultNetworkKey(netKey) ||
                        netKey.equals("Public Nostr BBS", ignoreCase = true) ||
                        netKey.equals("Nostr BBS Global", ignoreCase = true) ||
                        netKey.equals("Nostr BBS", ignoreCase = true) ||
                        netKey.equals("nostr_public.onion", ignoreCase = true)

                    if (isDef) {
                        netKey = org.nostr.golded.util.NetworkProfileDefaults.defaultNetworkKey()
                        netName = org.nostr.golded.util.NetworkProfileDefaults.defaultNetworkName()
                    } else {
                        if (netName.isBlank() || netName.equals("Public Nostr BBS", ignoreCase = true) ||
                            netName.equals("Nostr BBS Global", ignoreCase = true) ||
                            netName.equals("Nostr BBS", ignoreCase = true)) {
                            val knownName = host.uiState.value.networks.firstOrNull { it.key.equals(netKey, ignoreCase = true) }?.name
                            netName = knownName ?: netKey
                        }
                    }

                    list.add(AccountModel(prof, nick, netName, netKey, !isDef && (isSecret || netKey.isNotBlank()), pk, npub.ifBlank { pk }))
                }
                Log.i("NostrGoldED", "Loaded ${list.size} active account(s): ${list.map { "${it.nickname} (${it.networkName})" }}")
                host.uiState.update { it.copy(accounts = list) }
            } catch (e: Exception) {
                Log.w("NostrGoldED", "Error parsing accounts JSON: ${e.message}")
            }
            updateActiveKeys()
        }
    }

    override fun updateActiveKeys() {
        val eng = host.engine ?: return
        try {
            val npub = eng.getMyNpub()
            val pk = eng.getMyPubKey()
            if (npub.isNotBlank() || pk.isNotBlank()) {
                host.uiState.update { it.copy(myNpub = npub, myPubkey = pk) }
            }
        } catch (e: Throwable) {
            Log.w("NostrGoldED", "Error getting active keys: ${e.message}")
        }
    }

    override fun loadNetworksFromEngine() {
        host.scope.launch(Dispatchers.IO) {
            val eng = host.requireOrGetEngine() ?: return@launch
            try {
                val jsonStr = eng.getNetworksJSON()
                val jsonArr = JSONArray(jsonStr)
                val list = mutableListOf<NetworkModel>()
                val seenKeys = mutableMapOf<String, Int>()
                var hasBbs = false
                for (i in 0 until jsonArr.length()) {
                    val obj = jsonArr.getJSONObject(i)
                    var name = obj.optString("name", "Nostr BBS")
                    var key = obj.optString("key", obj.optString("net_key", ""))
                    var isSecret = obj.optBoolean("is_secret", false)
                    val isActive = obj.optBoolean("is_active", false)
                    var onion = obj.optString("onion", "")

                    if (org.nostr.golded.util.NetworkProfileDefaults.isDefaultNetworkKey(key)) {
                        name = org.nostr.golded.util.NetworkProfileDefaults.defaultNetworkName()
                        key = org.nostr.golded.util.NetworkProfileDefaults.defaultNetworkKey()
                        isSecret = false
                        if (onion.isBlank() || onion.equals("${key}.onion", ignoreCase = true)) {
                            onion = "nostr_public.onion"
                        }
                        hasBbs = true
                    } else if (org.nostr.golded.util.NetworkProfileDefaults.isLegacyTestNetworkKey(key)) {
                        continue
                    }
                    val normKey = key.trim().lowercase(java.util.Locale.US)
                    val existingIdx = seenKeys[normKey]
                    if (existingIdx != null) {
                        val existing = list[existingIdx]
                        if (isActive && !existing.isActive) {
                            list[existingIdx] = existing.copy(isActive = true)
                        }
                    } else {
                        seenKeys[normKey] = list.size
                        list.add(NetworkModel(name, key, isSecret, isActive, onion))
                    }
                }
                if (!hasBbs) {
                    list.add(0, NetworkModel(org.nostr.golded.util.NetworkProfileDefaults.defaultNetworkName(), org.nostr.golded.util.NetworkProfileDefaults.defaultNetworkKey(), false, true, "nostr_public.onion"))
                }
                host.uiState.update { it.copy(networks = list) }
                checkAndNotifyDatabaseReset()
            } catch (e: Exception) {
                Log.w("NostrGoldED", "Error parsing networks JSON: ${e.message}")
            }
        }
    }

    override fun loadDiscoveredUsersFromEngine() {
        val eng = host.engine ?: return
        try {
            val jsonStr = eng.getDiscoveredUsersJSON()
            val jsonArr = JSONArray(jsonStr)
            val list = mutableListOf<DiscoveredUserModel>()
            for (i in 0 until jsonArr.length()) {
                val obj = jsonArr.getJSONObject(i)
                val nick = obj.optString("nickname", "")
                val pk = obj.optString("pubkey", "")
                val npub = obj.optString("npub", "")
                val src = obj.optString("source", "Nostr BBS")
                if (nick.isNotBlank() && !nick.equals("default", ignoreCase = true)) {
                    list.add(DiscoveredUserModel(nick, pk, npub, src))
                }
            }
            if (list.isNotEmpty()) {
                host.uiState.update { it.copy(discoveredUsers = list) }
            }
        } catch (e: Exception) {
            Log.w("NostrGoldED", "Error parsing discovered users JSON: ${e.message}")
        }
    }

    override fun loadContactsFromEngine() {
        host.scope.launch(Dispatchers.IO) {
            val eng = host.requireOrGetEngine() ?: return@launch
            try {
                val jsonStr = eng.getContactsJSON()
                Log.d("NostrGoldED", "loadContactsFromEngine: raw json length=${jsonStr.length}")
                if (jsonStr.isBlank() || jsonStr == "null" || jsonStr == "[]") {
                    host.uiState.update { if (it.contacts.isEmpty()) it else it.copy(contacts = emptyList()) }
                    return@launch
                }
                val trimmed = jsonStr.trim()
                val jsonArr = if (trimmed.startsWith("[")) {
                    JSONArray(trimmed)
                } else if (trimmed.startsWith("{")) {
                    JSONObject(trimmed).optJSONArray("contacts") ?: JSONArray()
                } else {
                    JSONArray()
                }
                val list = mutableListOf<ContactModel>()
                for (i in 0 until jsonArr.length()) {
                    val obj = jsonArr.getJSONObject(i)
                    val nick = obj.optString("nick", "")
                    val pk = obj.optString("pubkey", "")
                    val st = obj.optString("status", "OFFLINE")
                    val lbl = obj.optString("label", "")
                    val npub = obj.optString("npub", "")
                    if (nick.isNotBlank() &&
                        !nick.equals("anonymous", ignoreCase = true) &&
                        !nick.equals("anon", ignoreCase = true) &&
                        !pk.equals("9212842070fcd2d2e12c4fdd648b0f968ea6c892c15d3857737a68ab03a9f1d1", ignoreCase = true)) {
                        list.add(ContactModel(nick, pk, st, lbl, npub))
                    }
                }
                host.uiState.update { if (it.contacts == list) it else it.copy(contacts = list) }
                Log.i("NostrGoldED", "loadContactsFromEngine: loaded ${list.size} contacts: ${list.map { it.nick }}")
            } catch (e: Exception) {
                Log.w("NostrGoldED", "Error parsing contacts JSON: ${e.message}")
            }
        }
    }

    override fun loadBlockedUsersFromEngine() {
        host.scope.launch(Dispatchers.IO) {
            val eng = host.engine ?: return@launch
            try {
                val jsonStr = eng.getBlockedUsersJSON()
                if (jsonStr.isBlank() || jsonStr == "null" || jsonStr == "[]") {
                    host.uiState.update { if (it.blockedUsers.isEmpty()) it else it.copy(blockedUsers = emptyList()) }
                    return@launch
                }
                val trimmed = jsonStr.trim()
                val jsonArr = if (trimmed.startsWith("[")) {
                    JSONArray(trimmed)
                } else if (trimmed.startsWith("{")) {
                    JSONObject(trimmed).optJSONArray("users") ?: JSONArray()
                } else {
                    JSONArray()
                }
                val list = mutableListOf<BlockedUserModel>()
                for (i in 0 until jsonArr.length()) {
                    val obj = jsonArr.getJSONObject(i)
                    val pk = obj.optString("pubkey", "")
                    val nick = obj.optString("nick", "")
                    val rsn = obj.optString("reason", "")
                    val area = obj.optString("area", "")
                    if (pk.isNotBlank()) {
                        list.add(BlockedUserModel(pk, nick, rsn, area))
                    }
                }
                host.uiState.update { if (it.blockedUsers == list) it else it.copy(blockedUsers = list) }
            } catch (e: Exception) {
                Log.w("NostrGoldED", "Error parsing blocked users JSON: ${e.message}")
            }
        }
    }

    override fun addContact(nick: String, addr: String, initialMessage: String) {
        host.scope.launch(Dispatchers.IO) {
            val eng = host.engine ?: return@launch
            try {
                val cleanAddr = org.nostr.golded.util.QrCodeUtils.parseNpubUri(addr) ?: addr.trim()
                var effectiveNick = nick.trim()
                if (effectiveNick.isBlank()) {
                    effectiveNick = if (cleanAddr.startsWith("npub1", ignoreCase = true) && cleanAddr.length > 12) {
                        cleanAddr.take(12) + "..."
                    } else if (cleanAddr.length >= 8) {
                        cleanAddr.take(8)
                    } else {
                        "Peer"
                    }
                }

                eng.addContact(effectiveNick, cleanAddr)

                val msgToSend = initialMessage.trim()
                if (msgToSend.isNotBlank()) {
                    try {
                        eng.sendChatMessage("e2e", cleanAddr, msgToSend, "")
                    } catch (se: Exception) {
                        Log.w("NostrGoldED", "Initial greeting message send warning: ${se.message}")
                    }
                }

                loadContactsFromEngine()
                host.loadChatDialogs()
                host.refreshAreasAndMessages(targetArea = host.uiState.value.selectedArea)

                withContext(Dispatchers.Main) {
                    val statusText = if (msgToSend.isNotBlank()) {
                        "Chat with '$effectiveNick' added to list"
                    } else {
                        "Contact '$effectiveNick' added"
                    }
                    host.uiState.update { it.copy(statusMessage = statusText) }
                }
            } catch (e: Exception) {
                Log.e("NostrGoldED", "Add contact error: ${e.message}")
                withContext(Dispatchers.Main) {
                    host.uiState.update { it.copy(errorMessage = "Add contact error: ${e.message}") }
                }
            }
        }
    }

    override fun deleteContact(pubkey: String) {
        host.scope.launch(Dispatchers.IO) {
            val eng = host.engine ?: return@launch
            val cleanKey = pubkey.trim()
            try {
                eng.deleteContact(cleanKey)
            } catch (e: Exception) {
                Log.e("NostrGoldED", "Delete contact error: ${e.message}")
            }
            try {
                eng.deleteChatHistory(cleanKey)
            } catch (e: Exception) {
                Log.e("NostrGoldED", "Delete chat history error: ${e.message}")
            }
            loadContactsFromEngine()
            host.loadChatDialogs()
            withContext(Dispatchers.Main) {
                if (host.uiState.value.activeChat.target == cleanKey || host.uiState.value.activeChat.title == cleanKey) {
                    host.uiState.update { it.copy(activeChat = ActiveChatState(isOpen = false)) }
                }
                host.uiState.update { it.copy(statusMessage = "Contact and dialog deleted") }
            }
        }
    }

    override fun cleanupContactsWithoutChat() {
        host.scope.launch(Dispatchers.IO) {
            val eng = host.engine ?: return@launch
            try {
                val deleted = eng.cleanupContactsWithoutChat()
                loadContactsFromEngine()
                host.uiState.update { it.copy(statusMessage = "Address book cleared: removed $deleted contacts without correspondence") }
            } catch (e: Exception) {
                Log.e("NostrGoldED", "Cleanup contacts error: ${e.message}")
                host.uiState.update { it.copy(statusMessage = "Address book clear error: ${e.message}") }
            }
        }
    }

    override fun setDirectoryOpen(open: Boolean) {
        host.uiState.update { it.copy(isDirectoryOpen = open) }
        if (open) {
            loadDirectoryFromEngine()
            refreshDirectoryFromNetwork(force = false)
        }
    }

    override fun refreshDirectoryFromNetwork(force: Boolean) {
        val now = System.currentTimeMillis()
        if (!force && now - lastDirectoryFetchTime < 15000L) {
            loadDirectoryFromEngine()
            return
        }
        lastDirectoryFetchTime = now
        host.scope.launch(Dispatchers.IO) {
            val eng = host.requireOrGetEngine() ?: return@launch
            host.uiState.update { it.copy(isDirectoryLoading = true) }
            try {
                try { eng.fetchDirectory() } catch (_: Throwable) {}
            } finally {
                loadDirectoryFromEngine()
            }
        }
    }

    override fun loadDirectoryFromEngine() {
        host.scope.launch(Dispatchers.IO) {
            val eng = host.requireOrGetEngine() ?: return@launch
            host.uiState.update { it.copy(isDirectoryLoading = true) }
            try {
                val jsonStr = eng.getDirectoryJSON()
                val isSelf = try { eng.isSelfInDirectory() } catch (_: Throwable) { false }
                val list = mutableListOf<DirectoryUserModel>()
                if (jsonStr.isNotBlank() && jsonStr != "null" && jsonStr != "[]") {
                    val trimmed = jsonStr.trim()
                    val jsonArr = if (trimmed.startsWith("[")) org.json.JSONTokener(trimmed).let { JSONArray(it) } else JSONArray()
                    for (i in 0 until jsonArr.length()) {
                        val obj = jsonArr.getJSONObject(i)
                        val pk = obj.optString("pubkey", "")
                        val nick = obj.optString("nick", "")
                        val npub = obj.optString("npub", "")
                        val netKey = obj.optString("network_key", "")
                        val about = obj.optString("about", "")
                        val updatedAt = obj.optLong("updated_at", 0L)
                        val self = obj.optBoolean("is_self", false)
                        val src = obj.optString("source", "network")
                        if (pk.isNotBlank()) {
                            list.add(
                                DirectoryUserModel(
                                    pubkey = pk,
                                    nick = nick.ifBlank { "User_${pk.take(8)}" },
                                    npub = npub,
                                    networkKey = netKey,
                                    about = about,
                                    updatedAt = updatedAt,
                                    isSelf = self,
                                    source = src
                                )
                            )
                        }
                    }
                }
                host.uiState.update {
                    it.copy(
                        directoryUsers = list,
                        isDirectoryPublished = isSelf,
                        isDirectoryLoading = false
                    )
                }
            } catch (e: Exception) {
                Log.w("NostrGoldED", "Error loading directory: ${e.message}")
                host.uiState.update { it.copy(isDirectoryLoading = false) }
            }
        }
    }

    override fun publishSelfToDirectory(about: String) {
        host.scope.launch(Dispatchers.IO) {
            val eng = host.requireOrGetEngine() ?: return@launch
            host.uiState.update { it.copy(isDirectoryLoading = true) }
            try {
                val myNick = host.uiState.value.currentProfile ?: "User_${host.uiState.value.myPubkey.take(8)}"
                val err = eng.publishToDirectory(myNick, about)
                if (err.isBlank()) {
                    loadDirectoryFromEngine()
                    withContext(Dispatchers.Main) {
                        host.uiState.update {
                            it.copy(
                                isDirectoryPublished = true,
                                isDirectoryLoading = false,
                                statusMessage = "You have been added to the network Directory"
                            )
                        }
                    }
                } else {
                    withContext(Dispatchers.Main) {
                        host.uiState.update {
                            it.copy(
                                isDirectoryLoading = false,
                                errorMessage = "Directory publishing error: $err"
                            )
                        }
                    }
                }
            } catch (e: Exception) {
                Log.e("NostrGoldED", "Publish to directory error: ${e.message}")
                withContext(Dispatchers.Main) {
                    host.uiState.update {
                        it.copy(
                            isDirectoryLoading = false,
                            errorMessage = "Directory publishing error: ${e.message}"
                        )
                    }
                }
            }
        }
    }

    override fun removeSelfFromDirectory() {
        host.scope.launch(Dispatchers.IO) {
            val eng = host.requireOrGetEngine() ?: return@launch
            host.uiState.update { it.copy(isDirectoryLoading = true) }
            try {
                val err = eng.removeFromDirectory()
                if (err.isBlank()) {
                    loadDirectoryFromEngine()
                    withContext(Dispatchers.Main) {
                        host.uiState.update {
                            it.copy(
                                isDirectoryPublished = false,
                                isDirectoryLoading = false,
                                statusMessage = "You have been removed from the network Directory"
                            )
                        }
                    }
                } else {
                    withContext(Dispatchers.Main) {
                        host.uiState.update {
                            it.copy(
                                isDirectoryLoading = false,
                                errorMessage = "Directory removal error: $err"
                            )
                        }
                    }
                }
            } catch (e: Exception) {
                Log.e("NostrGoldED", "Remove from directory error: ${e.message}")
                withContext(Dispatchers.Main) {
                    host.uiState.update {
                        it.copy(
                            isDirectoryLoading = false,
                            errorMessage = "Directory removal error: ${e.message}"
                        )
                    }
                }
            }
        }
    }

    override fun addContactFromDirectory(user: DirectoryUserModel, initialMessage: String) {
        val targetAddr = if (user.npub.isNotBlank()) user.npub else user.pubkey
        addContact(nick = user.nick, addr = targetAddr, initialMessage = initialMessage)
    }

    override fun blockAuthor(pubkey: String, nick: String, reason: String, area: String, asModerator: Boolean) {
        host.scope.launch(Dispatchers.IO) {
            val eng = host.engine ?: return@launch
            try {
                val targetArea = if (asModerator) {
                    if (area.isNotBlank()) area else (host.uiState.value.selectedArea.ifBlank { "" })
                } else {
                    area
                }
                eng.blockAuthor(pubkey, nick, reason, targetArea, asModerator)
                loadBlockedUsersFromEngine()
                host.refreshAreasAndMessages()
                if (host.uiState.value.activeChat.isOpen) {
                    host.loadChatMessages()
                }
                val statusText = if (asModerator) {
                    "Author '$nick' blocked by moderator for everyone"
                } else {
                    if (targetArea.isBlank()) {
                        "Author '$nick' blocked for yourself (everywhere)"
                    } else {
                        "Author '$nick' blocked for yourself in $targetArea"
                    }
                }
                host.uiState.update { it.copy(statusMessage = statusText) }
            } catch (e: Exception) {
                Log.e("NostrGoldED", "Block author error: ${e.message}")
            }
        }
    }

    override fun unblockAuthor(pubkey: String) {
        host.scope.launch(Dispatchers.IO) {
            val eng = host.engine ?: return@launch
            try {
                eng.unblockAuthor(pubkey)
                loadBlockedUsersFromEngine()
                host.refreshAreasAndMessages()
                if (host.uiState.value.activeChat.isOpen) {
                    host.loadChatMessages()
                }
                host.uiState.update { it.copy(statusMessage = "User unblocked") }
            } catch (e: Exception) {
                Log.e("NostrGoldED", "Unblock author error: ${e.message}")
            }
        }
    }

    override fun selectNetwork(network: NetworkModel, onComplete: (() -> Unit)?) {
        host.cancelSelectAreaJob()
        val netKey = network.key.ifBlank { network.name }

        if (host.uiState.value.isStartupPickerOpen && host.uiState.value.currentProfile == null) {
            host.uiState.update {
                it.copy(
                    currentNetworkName = network.name,
                    currentNetworkKey = netKey,
                    statusMessage = "Network selected: ${network.name}"
                )
            }
            host.prefs.edit()
                .putString(MainViewModel.KEY_LAST_NETWORK_NAME, network.name)
                .putString(MainViewModel.KEY_LAST_NETWORK_KEY, netKey)
                .apply()
            host.scope.launch(Dispatchers.IO) {
                loadNetworksFromEngine()
                loadAccountsFromEngine()
                withContext(Dispatchers.Main) {
                    onComplete?.invoke()
                }
            }
            return
        }

        val activeProfile = host.uiState.value.currentProfileName?.takeIf { it.isNotBlank() }
            ?: host.uiState.value.currentProfile?.takeIf { it.isNotBlank() }
            ?: host.uiState.value.accounts.firstOrNull()?.profileName?.takeIf { it.isNotBlank() }
            ?: host.prefs.getString(MainViewModel.KEY_LAST_PROFILE, null)?.takeIf { it.isNotBlank() }
            ?: "default"

        val matchingAccount = host.uiState.value.accounts.firstOrNull { acc ->
            acc.profileName.equals(activeProfile, ignoreCase = true) &&
                ((acc.networkKey.isNotBlank() && acc.networkKey.equals(netKey, ignoreCase = true)) ||
                    (acc.networkKey.isNotBlank() && acc.networkKey.equals(network.key, ignoreCase = true)) ||
                    (acc.networkName.equals(network.name, ignoreCase = true) && (acc.networkKey.isBlank() || netKey.isBlank())))
        } ?: host.uiState.value.accounts.firstOrNull { acc ->
            (acc.networkKey.isNotBlank() && acc.networkKey.equals(netKey, ignoreCase = true)) ||
                (acc.networkKey.isNotBlank() && acc.networkKey.equals(network.key, ignoreCase = true)) ||
                (acc.networkName.equals(network.name, ignoreCase = true) && (acc.networkKey.isBlank() || netKey.isBlank()))
        }

        val prevState = host.uiState.value
        val targetProfile = matchingAccount?.profileName?.takeIf { it.isNotBlank() } ?: activeProfile
        val targetNick = matchingAccount?.nickname?.takeIf { it.isNotBlank() }
            ?: prevState.currentNickname
            ?: targetProfile

        host.scope.launch(Dispatchers.IO) {
            val eng = host.requireOrGetEngine()
            try {
                CyberSoundFX.stopIncomingCallLoop()
                CallNotificationHelper.dismissIncomingCallNotification(host.app)

                Log.i("NostrGoldED", "Switching network to '${network.name}' ($netKey) with profile '$targetProfile'...")

                if (eng != null && eng.isProfileLocked(targetProfile, netKey)) {
                    var lockMode = "passphrase"
                    var hasRecovery = false
                    try {
                        val infoJson = eng.getProfileLockInfoJSON(targetProfile, netKey)
                        val obj = org.json.JSONObject(infoJson)
                        lockMode = obj.optString("lock_mode", "passphrase")
                        hasRecovery = obj.optBoolean("has_recovery", false)
                    } catch (_: Throwable) {}
                    val unlockTarget = matchingAccount ?: AccountModel(
                        profileName = targetProfile,
                        nickname = targetNick,
                        networkName = network.name,
                        networkKey = netKey,
                        isSecret = !org.nostr.golded.util.NetworkProfileDefaults.isDefaultNetworkKey(netKey),
                        pubkeyHex = prevState.myPubkey.orEmpty()
                    )
                    host.uiState.update {
                        it.copy(
                            pendingUnlockAccount = unlockTarget,
                            pendingUnlockLockMode = lockMode,
                            pendingUnlockHasRecovery = hasRecovery,
                            pendingUnlockKeyInvalidated = false,
                            pendingUnlockError = null
                        )
                    }
                    return@launch
                }

                host.uiState.update {
                    it.copy(
                        currentProfile = targetProfile,
                        currentProfileName = targetProfile,
                        currentNickname = targetNick,
                        currentNetworkName = network.name,
                        currentNetworkKey = netKey,
                        areas = emptyList(),
                        messages = emptyList(),
                        selectedArea = "",
                        directoryUsers = emptyList(),
                        incomingCall = IncomingCallState(isIncoming = false),
                        activeCall = it.activeCall.copy(isActive = false, isAnswered = false),
                        statusMessage = "Connecting to network: ${network.name}..."
                    )
                }

                if (eng != null) {
                    eng.switchProfile(targetProfile, netKey)
                }

                loadNetworksFromEngine()
                checkAndNotifyDatabaseReset()

                host.prefs.edit()
                    .putString(MainViewModel.KEY_LAST_PROFILE, targetProfile)
                    .putString(MainViewModel.KEY_LAST_NETWORK_NAME, network.name)
                    .putString(MainViewModel.KEY_LAST_NETWORK_KEY, netKey)
                    .apply()

                try {
                    NostrCoreForegroundService.startService(
                        host.app,
                        targetProfile,
                        network.name,
                        netKey
                    )
                } catch (e: Throwable) {
                    Log.w("NostrGoldED", "Foreground service start warning: ${e.message}")
                }

                host.uiState.update {
                    it.copy(statusMessage = "Network connected: ${network.name}")
                }

                host.lastMessageTreeVersion = 0L
                host.lastMessageTreeArea = ""
                lastDirectoryFetchTime = 0L

                loadAccountsFromEngine()
                loadContactsFromEngine()
                loadBlockedUsersFromEngine()
                host.loadPrivacyOptions()
                host.loadChatDialogs()
                if (host.uiState.value.activeChat.isOpen) {
                    host.loadChatMessages()
                }
                host.loadSecretGroupsFromEngine()

                host.refreshAreasAndMessages(forceSelectFirst = true)
                refreshDirectoryFromNetwork(force = true)
                host.startConferenceStreamingPoller()

                delay(600)
                host.loadChatDialogs()
                if (host.uiState.value.activeChat.isOpen) {
                    host.loadChatMessages()
                }
                host.refreshAreasAndMessages(forceSelectFirst = host.uiState.value.selectedArea.isBlank())
            } catch (e: Throwable) {
                val msg = e.message ?: "Network switch error"
                Log.e("NostrGoldED", "Select network error: $msg", e)
                host.uiState.update {
                    it.copy(
                        currentProfile = prevState.currentProfile,
                        currentProfileName = prevState.currentProfileName,
                        currentNickname = prevState.currentNickname,
                        currentNetworkName = prevState.currentNetworkName,
                        currentNetworkKey = prevState.currentNetworkKey,
                        errorMessage = msg,
                        corruptedDbError = msg,
                        corruptedDbTarget = CorruptedDbTarget(
                            profileName = targetProfile,
                            networkName = network.name,
                            networkKey = netKey,
                            isSecret = !org.nostr.golded.util.NetworkProfileDefaults.isDefaultNetworkKey(netKey),
                            error = msg
                        )
                    )
                }
            } finally {
                withContext(Dispatchers.Main) {
                    onComplete?.invoke()
                }
            }
        }
    }

    override fun joinSecretNetworkFromLink(uri: String) {
        val invite = org.nostr.golded.util.NetworkProfileDefaults.parseSecretNetworkInvite(uri)
        if (invite == null) {
            host.uiState.update { it.copy(errorMessage = "Invalid or non-secret network invite link") }
            return
        }
        val existing = host.uiState.value.networks.firstOrNull { it.key.equals(invite.key, ignoreCase = true) }
        if (existing != null) {
            selectNetwork(existing)
        } else {
            addCustomNetwork(invite.name, invite.key, autoSelect = true)
        }
    }

    override fun addCustomNetwork(name: String, onionOrKey: String, autoSelect: Boolean, onComplete: (() -> Unit)?) {
        host.cancelSelectAreaJob()
        host.scope.launch(Dispatchers.IO) {
            val eng = host.requireOrGetEngine()
            try {
                CyberSoundFX.stopIncomingCallLoop()
                CallNotificationHelper.dismissIncomingCallNotification(host.app)

                val finalKey = onionOrKey.trim()
                val finalName = name.trim().ifBlank { finalKey }

                val isDuplicate = host.uiState.value.networks.any { it.name.equals(finalName, ignoreCase = true) }
                if (isDuplicate) {
                    host.uiState.update { it.copy(errorMessage = "A network named \"$finalName\" already exists. Please choose a different name.") }
                    withContext(Dispatchers.Main) {
                        onComplete?.invoke()
                    }
                    return@launch
                }

                val newNet = NetworkModel(finalName, finalKey, isSecret = true, isActive = true)
                host.uiState.update { state ->
                    val existing = state.networks.toMutableList()
                    if (existing.none { it.key.equals(finalKey, ignoreCase = true) || it.name.equals(finalName, ignoreCase = true) }) {
                        existing.add(newNet)
                    }
                    state.copy(networks = existing)
                }

                if (eng != null) {
                    try {
                        eng.addSavedNetwork(finalName, finalKey)
                    } catch (e: Throwable) {
                        Log.w("NostrGoldED", "addSavedNetwork warning: ${e.message}")
                    }
                }
                loadNetworksFromEngine()

                if (!autoSelect) {
                    withContext(Dispatchers.Main) {
                        onComplete?.invoke()
                    }
                    return@launch
                }

                val savedNet = host.uiState.value.networks.firstOrNull {
                    it.key.equals(finalKey, ignoreCase = true) ||
                        it.name.equals(finalName, ignoreCase = true)
                } ?: newNet

                withContext(Dispatchers.Main) {
                    selectNetwork(savedNet, onComplete)
                }
            } catch (e: Throwable) {
                Log.e("NostrGoldED", "Add network error: ${e.message}")
                withContext(Dispatchers.Main) {
                    onComplete?.invoke()
                }
            }
        }
    }

    override fun removeCustomNetwork(netKey: String) {
        host.scope.launch(Dispatchers.IO) {
            val eng = host.requireOrGetEngine() ?: return@launch
            try {
                val wasActive = host.uiState.value.currentNetworkKey.equals(netKey, ignoreCase = true)
                eng.removeSavedNetwork(netKey)
                loadNetworksFromEngine()
                loadAccountsFromEngine()
                if (wasActive) {
                    val defKey = org.nostr.golded.util.NetworkProfileDefaults.defaultNetworkKey()
                    val defName = org.nostr.golded.util.NetworkProfileDefaults.defaultNetworkName()
                    val defaultNet = host.uiState.value.networks.firstOrNull { org.nostr.golded.util.NetworkProfileDefaults.isDefaultNetworkKey(it.key) }
                        ?: NetworkModel(name = defName, key = defKey, isActive = true)
                    selectNetwork(defaultNet)
                }
            } catch (e: Exception) {
                Log.e("NostrGoldED", "Remove network error: ${e.message}")
            }
        }
    }

    override fun selectAccount(account: AccountModel) {
        host.uiState.update {
            it.copy(
                isProfileLoading = true,
                profileLoadingTitle = "Login: ${account.nickname}",
                profileLoadingStatus = "Loading profile and local database...",
                incomingCall = IncomingCallState(isIncoming = false),
                activeCall = VoiceCallState(isActive = false, isAnswered = false, myNick = account.nickname),
                isCreatingAccount = false,
                errorMessage = null
            )
        }

        host.scope.launch(Dispatchers.IO) {
            try {
                try {
                    host.prefs.edit()
                        .putString(MainViewModel.KEY_LAST_PROFILE, account.profileName)
                        .putString(MainViewModel.KEY_LAST_NETWORK_NAME, account.networkName)
                        .putString(MainViewModel.KEY_LAST_NETWORK_KEY, account.networkKey)
                        .apply()
                } catch (e: Throwable) {
                    Log.w("NostrGoldED", "Error saving prefs: ${e.message}")
                }

                val eng = host.requireOrGetEngine()

                if (eng != null && eng.isProfileLocked(account.profileName, account.networkKey)) {
                    var lockMode = "passphrase"
                    var hasRecovery = false
                    try {
                        val infoJson = eng.getProfileLockInfoJSON(account.profileName, account.networkKey)
                        val obj = org.json.JSONObject(infoJson)
                        lockMode = obj.optString("lock_mode", "passphrase")
                        hasRecovery = obj.optBoolean("has_recovery", false)
                    } catch (_: Throwable) {}
                    host.uiState.update {
                        it.copy(
                            isProfileLoading = false,
                            pendingUnlockAccount = account,
                            pendingUnlockLockMode = lockMode,
                            pendingUnlockHasRecovery = hasRecovery,
                            pendingUnlockKeyInvalidated = false,
                            pendingUnlockError = null
                        )
                    }
                    return@launch
                }

                host.uiState.update { it.copy(profileLoadingStatus = "Connecting to network \"${account.networkName}\"...") }
                Log.d("NostrGoldED", "selectAccount: calling eng.selectAccount for '${account.profileName}', '${account.networkName}'")
                withTimeout(8000L) {
                    eng?.selectAccount(account.profileName, account.networkName, account.networkKey)
                }
                Log.d("NostrGoldED", "selectAccount: eng.selectAccount completed successfully")
                checkAndNotifyDatabaseReset()

                try {
                    NostrCoreForegroundService.startService(
                        host.app,
                        account.profileName,
                        account.networkName,
                        account.networkKey
                    )
                } catch (e: Throwable) {
                    Log.w("NostrGoldED", "Foreground service start warning: ${e.message}")
                }

                try {
                    backupProfilesAndSettings(manual = false)
                } catch (e: Throwable) {
                    Log.w("NostrGoldED", "Backup profiles warning: ${e.message}")
                }

                CyberSoundFX.stopIncomingCallLoop()
                CallNotificationHelper.dismissIncomingCallNotification(host.app)

                host.uiState.update {
                    it.copy(
                        currentProfile = account.profileName,
                        currentProfileName = account.profileName,
                        currentNickname = account.nickname,
                        currentNetworkName = account.networkName,
                        currentNetworkKey = account.networkKey,
                        areas = emptyList(),
                        messages = emptyList(),
                        selectedArea = "",
                        directoryUsers = emptyList(),
                        isStartupPickerOpen = false,
                        isProfileLoading = false,
                        statusMessage = "Logged in: ${account.nickname}",
                        errorMessage = null
                    )
                }

                lastDirectoryFetchTime = 0L
                try {
                    host.refreshAreasAndMessages(forceSelectFirst = true)
                    refreshDirectoryFromNetwork(force = true)
                    host.startConferenceStreamingPoller()
                } catch (e: Throwable) {
                    Log.w("NostrGoldED", "Initial refreshAreas warning: ${e.message}")
                }

                try {
                    loadAccountsFromEngine()
                    loadContactsFromEngine()
                    loadBlockedUsersFromEngine()
                    host.loadPrivacyOptions()
                    host.loadChatDialogs()
                    host.loadSecretGroupsFromEngine()
                } catch (e: Throwable) {
                    Log.w("NostrGoldED", "Background loads warning: ${e.message}")
                }

                host.scope.launch(Dispatchers.IO) {
                    delay(400)
                    val hasEchoAreas = host.uiState.value.areas.any { !it.name.equals("NETMAIL", ignoreCase = true) }
                    val needsFirst = host.uiState.value.selectedArea.isBlank() || host.uiState.value.selectedArea.equals("NETMAIL", ignoreCase = true) || !hasEchoAreas
                    host.refreshAreasAndMessages(forceSelectFirst = needsFirst)
                    loadContactsFromEngine()
                    delay(800)
                    val stillNoEcho = host.uiState.value.areas.none { !it.name.equals("NETMAIL", ignoreCase = true) }
                    host.refreshAreasAndMessages(forceSelectFirst = stillNoEcho)
                    loadContactsFromEngine()
                }
            } catch (e: Throwable) {
                val msg = e.message ?: "Profile login error"
                Log.e("NostrGoldED", "Select account error: $msg", e)
                host.uiState.update {
                    it.copy(
                        isStartupPickerOpen = true,
                        errorMessage = msg,
                        corruptedDbError = msg,
                        corruptedDbTarget = CorruptedDbTarget(
                            profileName = account.profileName,
                            networkName = account.networkName,
                            networkKey = account.networkKey,
                            isSecret = account.isSecret,
                            error = msg
                        )
                    )
                }
            } finally {
                host.uiState.update { it.copy(isProfileLoading = false) }
            }
        }
    }

    override fun deleteAccount(profileName: String) {
        host.scope.launch(Dispatchers.IO) {
            val eng = host.engine ?: return@launch
            try {
                eng.deleteAccount(profileName)
                loadAccountsFromEngine()
                host.uiState.update { it.copy(statusMessage = "Profile '$profileName' deleted") }
            } catch (e: Exception) {
                Log.e("NostrGoldED", "Delete account error: ${e.message}")
                host.uiState.update { it.copy(errorMessage = "Delete error: ${e.message}") }
            }
        }
    }

    override fun renameAccount(oldNick: String, newNick: String) {
        val trimmed = newNick.trim()
        if (trimmed.isBlank()) {
            host.uiState.update { it.copy(errorMessage = "Profile name cannot be empty") }
            return
        }
        host.scope.launch(Dispatchers.IO) {
            val eng = host.requireOrGetEngine() ?: return@launch
            try {
                eng.renameAccount(oldNick, trimmed)
                loadAccountsFromEngine()
                host.uiState.update { it.copy(statusMessage = "Profile '$oldNick' renamed to '$trimmed'") }
            } catch (e: Exception) {
                Log.e("NostrGoldED", "Rename account error: ${e.message}")
                host.uiState.update { it.copy(errorMessage = "Rename error: ${e.message}") }
            }
        }
    }

    override suspend fun checkNicknameCollision(nickname: String): CollisionCheckResult = withContext(Dispatchers.IO) {
        CollisionCheckResult(isCollision = false)
    }

    override fun createAccount(nickname: String, netName: String, netKey: String, privKeyOrNsec: String) {
        val cleanNick = nickname.trim()
        if (cleanNick.isBlank()) return
        val cleanPrivKey = privKeyOrNsec.trim()

        val trimmedKey = netKey.trim()
        val isDef = org.nostr.golded.util.NetworkProfileDefaults.isDefaultNetworkKey(trimmedKey) ||
            trimmedKey.equals("Public Nostr BBS", ignoreCase = true) ||
            trimmedKey.equals("nostr_public.onion", ignoreCase = true)

        val finalNetKey = if (isDef) org.nostr.golded.util.NetworkProfileDefaults.defaultNetworkKey() else trimmedKey
        val finalNetName = if (isDef) {
            org.nostr.golded.util.NetworkProfileDefaults.defaultNetworkName()
        } else {
            val trimmedName = netName.trim()
            if (trimmedName.isNotBlank() && !trimmedName.equals("Public Nostr BBS", ignoreCase = true) &&
                !trimmedName.equals("Nostr BBS Global", ignoreCase = true) && !trimmedName.equals("Nostr BBS", ignoreCase = true)) {
                trimmedName
            } else {
                host.uiState.value.networks.firstOrNull { it.key.equals(finalNetKey, ignoreCase = true) }?.name ?: finalNetKey
            }
        }

        host.uiState.update {
            it.copy(
                isProfileLoading = true,
                profileLoadingTitle = if (cleanPrivKey.isNotBlank()) "Restore: $cleanNick" else "Create: $cleanNick",
                profileLoadingStatus = if (cleanPrivKey.isNotBlank()) "Importing private key and profile..." else "Generating cryptographic keys and profile...",
                isCreatingAccount = true,
                errorMessage = null
            )
        }

        host.scope.launch(Dispatchers.IO) {
            try {
                val app = host.app
                val dataDir = app.filesDir.absolutePath
                val cacheDir = app.cacheDir.absolutePath
                try {
                    Mobile.setBaseDataDir(dataDir)
                    Mobile.addSearchBase(dataDir)
                } catch (_: Throwable) {}

                val hadEngine = host.engine != null
                val eng = host.requireOrGetEngine()
                if (eng != null) {
                    try {
                        eng.setBaseDataDir(dataDir)
                        eng.addSearchBase(dataDir)
                    } catch (_: Throwable) {}
                    if (!hadEngine) {
                        try {
                            eng.init(dataDir, cacheDir, host.eventListener)
                            eng.registerSecretGroupListener(host.secretGroupListener)
                        } catch (_: Throwable) {}
                        host.setEngine(eng)
                    }
                    eng.createAccountDeferred(cleanNick, cleanPrivKey, finalNetName, finalNetKey)
                    host.uiState.update {
                        it.copy(
                            isStartupPickerOpen = false,
                            isProfileLoading = false,
                            isCreatingAccount = false,
                            pendingSecuritySetupProfile = cleanNick,
                            pendingSecuritySetupNetName = finalNetName,
                            pendingSecuritySetupNetKey = finalNetKey,
                            statusMessage = "Configure security for $cleanNick",
                            errorMessage = null
                        )
                    }
                } else {
                    val newAcc = AccountModel(cleanNick.lowercase(), cleanNick, finalNetName, finalNetKey, finalNetKey.isNotBlank(), "npub_local")
                    host.prefs.edit()
                        .putString(MainViewModel.KEY_LAST_PROFILE, cleanNick)
                        .putString(MainViewModel.KEY_LAST_NETWORK_NAME, finalNetName)
                        .putString(MainViewModel.KEY_LAST_NETWORK_KEY, finalNetKey)
                        .apply()

                    try {
                        NostrCoreForegroundService.startService(app, cleanNick, finalNetName, finalNetKey)
                    } catch (e: Throwable) {
                        Log.w("NostrGoldED", "Foreground service start warning: ${e.message}")
                    }

                    host.uiState.update {
                        it.copy(
                            accounts = it.accounts + newAcc,
                            currentProfile = cleanNick,
                            currentProfileName = cleanNick,
                            currentNickname = cleanNick,
                            currentNetworkName = finalNetName,
                            currentNetworkKey = finalNetKey,
                            isStartupPickerOpen = false,
                            isProfileLoading = false,
                            isCreatingAccount = false,
                            statusMessage = "Profile $cleanNick created",
                            errorMessage = null
                        )
                    }

                    host.scope.launch(Dispatchers.IO) {
                        try {
                            backupProfilesAndSettings(manual = false)
                        } catch (e: Throwable) {
                            Log.w("NostrGoldED", "Backup profiles warning: ${e.message}")
                        }
                    }
                }
            } catch (e: Throwable) {
                val msg = e.message ?: "Profile creation error"
                Log.e("NostrGoldED", "Create account error: $msg", e)
                host.uiState.update {
                    it.copy(
                        isCreatingAccount = false,
                        isProfileLoading = false,
                        errorMessage = msg,
                        corruptedDbError = msg
                    )
                }
            } finally {
                host.uiState.update { it.copy(isProfileLoading = false, isCreatingAccount = false) }
            }
        }
    }

    override fun checkAndNotifyDatabaseReset() {
        try {
            val eng = host.requireOrGetEngine()
            val notice = eng?.getAndClearDatabaseResetNotice()?.takeIf { it.isNotBlank() }
                ?: try { Mobile.getAndClearDatabaseResetNotice().takeIf { it.isNotBlank() } } catch (_: Throwable) { null }
            if (!notice.isNullOrBlank()) {
                host.uiState.update { it.copy(databaseResetNotice = notice) }
            }
            val secNotice = eng?.getAndClearSecurityUpgradeNotice()?.takeIf { it.isNotBlank() }
                ?: try { Mobile.getAndClearSecurityUpgradeNotice().takeIf { it.isNotBlank() } } catch (_: Throwable) { null }
            if (!secNotice.isNullOrBlank()) {
                host.uiState.update { it.copy(securityUpgradeNotice = secNotice) }
            }
        } catch (e: Throwable) {
            Log.w("NostrGoldED", "Error checking db reset/security notice: ${e.message}")
        }
    }

    override fun clearDatabaseResetNotice() {
        host.uiState.update { it.copy(databaseResetNotice = null) }
    }

    override fun clearSecurityUpgradeNotice() {
        host.uiState.update { it.copy(securityUpgradeNotice = null) }
    }

    override fun clearCorruptedDbError() {
        host.uiState.update { it.copy(corruptedDbError = null, corruptedDbTarget = null) }
    }

    override fun recreateCorruptedDatabase(target: CorruptedDbTarget) {
        recoverDatabase(
            target = target,
            title = "Recreating database...",
            status = "Resetting corrupted database and initializing with current master key...",
            errPrefix = "Failed to recreate database"
        ) { eng ->
            val masterKey = org.nostr.golded.security.BiometricKeyManager.getOrGenerateDatabaseKey(host.app)
            Mobile.setDatabaseKey(masterKey)
            eng.setDatabaseKey(masterKey)
            eng.recreateDatabase(target.profileName, target.networkKey)
            Log.i("NostrGoldED", "Successfully recreated database for profile ${target.profileName}")
        }
    }

    override fun resetMasterKeyAndRecreate(target: CorruptedDbTarget) {
        recoverDatabase(
            target = target,
            title = "Generating new key...",
            status = "Generating brand new master key and initializing clean database...",
            errPrefix = "Failed to reset key and database"
        ) { eng ->
            val newKeyHex = eng.resetDatabaseMasterKey(target.profileName, target.networkKey)
            if (newKeyHex.isNotBlank()) {
                Mobile.setDatabaseKey(newKeyHex)
                eng.setDatabaseKey(newKeyHex)
            }
            Log.i("NostrGoldED", "Successfully reset master key and database for ${target.profileName}")
        }
    }

    private fun recoverDatabase(
        target: CorruptedDbTarget,
        title: String,
        status: String,
        errPrefix: String,
        action: (mobile.Engine) -> Unit
    ) {
        host.scope.launch(Dispatchers.IO) {
            val eng = host.requireOrGetEngine()
            if (eng == null) {
                host.uiState.update { it.copy(errorMessage = "Engine not initialized") }
                return@launch
            }

            host.uiState.update {
                it.copy(
                    isProfileLoading = true,
                    profileLoadingTitle = title,
                    profileLoadingStatus = status,
                    corruptedDbError = null,
                    corruptedDbTarget = null
                )
            }

            try {
                action(eng)
                selectAccount(
                    AccountModel(
                        profileName = target.profileName,
                        nickname = target.profileName,
                        networkName = target.networkName,
                        networkKey = target.networkKey,
                        isSecret = target.isSecret,
                        pubkeyHex = ""
                    )
                )
            } catch (e: Throwable) {
                val msg = "$errPrefix: ${e.message}"
                Log.e("NostrGoldED", msg, e)
                host.uiState.update {
                    it.copy(
                        isProfileLoading = false,
                        errorMessage = msg,
                        corruptedDbError = msg,
                        corruptedDbTarget = target
                    )
                }
            }
        }
    }

    override fun onNetworkChanged(netName: String?, onionAddr: String?, torConnected: Boolean) {
        val raw = netName?.trim().orEmpty()
        host.uiState.update { state ->
            val matched = if (raw.isNotEmpty()) {
                state.networks.firstOrNull {
                    it.key.equals(raw, ignoreCase = true) || it.name.equals(raw, ignoreCase = true)
                }
            } else {
                null
            }
            val isHexKey = raw.length == 64 && raw.all { it in '0'..'9' || it in 'a'..'f' || it in 'A'..'F' }
            val resolvedKey = when {
                matched != null -> matched.key
                isHexKey -> raw
                else -> state.currentNetworkKey
            }
            val resolvedName = when {
                matched != null -> matched.name
                raw.isBlank() -> org.nostr.golded.util.NetworkProfileDefaults.defaultNetworkName()
                org.nostr.golded.util.NetworkProfileDefaults.isDefaultNetworkKey(raw) ->
                    org.nostr.golded.util.NetworkProfileDefaults.defaultNetworkName()
                isHexKey -> state.currentNetworkName.ifBlank { raw }
                else -> raw
            }
            state.copy(
                currentNetworkName = resolvedName,
                currentNetworkKey = resolvedKey,
                isTorConnected = torConnected
            )
        }
    }

    override fun onLogMessage(level: String?, message: String?) {
        Log.d("GoCore", "[$level] $message")
    }

    override fun backupProfilesAndSettings(manual: Boolean): String {
        return try {
            val app = host.app
            val sourceDir = app.filesDir
            val backupDirs = mutableListOf<File>()
            app.getExternalFilesDir(null)?.let {
                backupDirs.add(File(it, "backups"))
            }
            try {
                if (Environment.getExternalStorageState() == Environment.MEDIA_MOUNTED && canAccessExternalPublicBackup()) {
                    backupDirs.add(File(Environment.getExternalStoragePublicDirectory(Environment.DIRECTORY_DOCUMENTS), "NostrGoldED_Backups"))
                }
            } catch (_: Throwable) {}

            var savedAny = false
            for (bDir in backupDirs) {
                try {
                    if (!bDir.exists()) bDir.mkdirs()
                    sourceDir.listFiles { _, name ->
                        (name.startsWith("nostr_") && (name.endsWith(".json") || name.endsWith(".db") || name.endsWith(".db-wal") || name.endsWith(".db-shm"))) ||
                            name == "profiles.json" || name == "networks.json" || name == "db.key" || name.endsWith(".db")
                    }?.forEach { srcFile ->
                        try {
                            val dest = File(bDir, srcFile.name)
                            srcFile.copyTo(dest, overwrite = true)
                            savedAny = true
                        } catch (_: Throwable) {}
                    }
                    val netDir = File(sourceDir, "networks")
                    if (netDir.exists() && netDir.isDirectory) {
                        val destNet = File(bDir, "networks")
                        if (!destNet.exists()) destNet.mkdirs()
                        netDir.listFiles()?.forEach { netSubDir ->
                            if (netSubDir.isDirectory) {
                                val destSub = File(destNet, netSubDir.name)
                                if (!destSub.exists()) destSub.mkdirs()
                                netSubDir.listFiles { _, name ->
                                    name == "db.key" || name.endsWith(".json") || name.endsWith(".db") || name.endsWith(".db-wal") || name.endsWith(".db-shm")
                                }?.forEach { f ->
                                    try {
                                        f.copyTo(File(destSub, f.name), overwrite = true)
                                        savedAny = true
                                    } catch (_: Throwable) {}
                                }
                            } else if (netSubDir.name == "db.key" || netSubDir.name.endsWith(".json") || netSubDir.name.endsWith(".db")) {
                                try {
                                    netSubDir.copyTo(File(destNet, netSubDir.name), overwrite = true)
                                    savedAny = true
                                } catch (_: Throwable) {}
                            }
                        }
                    }
                    val prefsObj = JSONObject()
                    host.prefs.all.forEach { (k, v) -> prefsObj.put(k, v) }
                    try {
                        val cryptoPrefs = app.getSharedPreferences("golded_crypto_vault", Context.MODE_PRIVATE)
                        val masterKey = cryptoPrefs.getString("master_db_key_hex", "") ?: ""
                        if (masterKey.isNotBlank()) {
                            prefsObj.put("master_db_key_hex", masterKey)
                            val keyF = File(bDir, "db.key")
                            if (!keyF.exists() || keyF.length() == 0L) {
                                keyF.writeText(masterKey)
                            }
                        }
                    } catch (_: Throwable) {}
                    File(bDir, "nostr_prefs_backup.json").writeText(prefsObj.toString(2))
                    savedAny = true
                } catch (e: Throwable) {
                    Log.w("NostrGoldED", "Directory backup warning for ${bDir.absolutePath}: ${e.message}")
                }
            }
            if (manual) {
                val msg = if (savedAny) "💾 Profile and settings backup saved successfully" else "Failed to create backup"
                host.uiState.update { it.copy(statusMessage = msg) }
            }
            "Backup saved"
        } catch (e: Throwable) {
            Log.w("NostrGoldED", "Backup error: ${e.message}")
            if (manual) {
                host.uiState.update { it.copy(statusMessage = "Backup error: ${e.message}") }
            }
            "Error: ${e.message}"
        }
    }

    override fun restoreProfilesAndSettings(manual: Boolean): Boolean {
        return try {
            val app = host.app
            val targetDir = app.filesDir

            val backupDirs = mutableListOf<File>()
            try {
                if (Environment.getExternalStorageState() == Environment.MEDIA_MOUNTED && canAccessExternalPublicBackup()) {
                    backupDirs.add(File(Environment.getExternalStoragePublicDirectory(Environment.DIRECTORY_DOCUMENTS), "NostrGoldED_Backups"))
                }
            } catch (_: Throwable) {}
            app.getExternalFilesDir(null)?.let {
                backupDirs.add(File(it, "backups"))
                backupDirs.add(it)
            }
            app.getDatabasePath("nostr_storage.db")?.parentFile?.let { backupDirs.add(it) }
            app.filesDir?.parentFile?.let {
                backupDirs.add(File(it, "databases"))
            }
            for (d in listOf("/data/data/org.nostr.golded/databases", "/data/user/0/org.nostr.golded/databases")) {
                backupDirs.add(File(d))
            }

            var restoredAny = false
            for (bDir in backupDirs) {
                try {
                    if (bDir.exists() && bDir.isDirectory) {
                        bDir.listFiles { _, name ->
                            (name.startsWith("nostr_") && (name.endsWith(".json") || name.endsWith(".db") || name.endsWith(".db-wal") || name.endsWith(".db-shm"))) ||
                                name == "profiles.json" || name == "networks.json" || name == "db.key" || name.endsWith(".db")
                        }?.forEach { srcFile ->
                            val dest = File(targetDir, srcFile.name)
                            if (!dest.exists() || manual) {
                                try {
                                    srcFile.copyTo(dest, overwrite = true)
                                    restoredAny = true
                                    if (srcFile.name == "networks.json") {
                                        val netDir = File(targetDir, "networks")
                                        if (!netDir.exists()) netDir.mkdirs()
                                        srcFile.copyTo(File(netDir, "networks.json"), overwrite = true)
                                    }
                                    if (srcFile.name == "db.key") {
                                        val bbsDir = File(targetDir, "networks/${org.nostr.golded.util.NetworkProfileDefaults.defaultNetworkKey()}")
                                        if (!bbsDir.exists()) bbsDir.mkdirs()
                                        srcFile.copyTo(File(bbsDir, "db.key"), overwrite = true)
                                    }
                                } catch (_: Throwable) {}
                            }
                        }
                        val srcNet = File(bDir, "networks")
                        if (srcNet.exists() && srcNet.isDirectory) {
                            val destNet = File(targetDir, "networks")
                            if (!destNet.exists()) destNet.mkdirs()
                            srcNet.listFiles()?.forEach { netSubDir ->
                                if (netSubDir.isDirectory) {
                                    val destSub = File(destNet, netSubDir.name)
                                    if (!destSub.exists()) destSub.mkdirs()
                                    netSubDir.listFiles { _, name ->
                                        name == "db.key" || name.endsWith(".json") || name.endsWith(".db") || name.endsWith(".db-wal") || name.endsWith(".db-shm")
                                    }?.forEach { f ->
                                        val destFile = File(destSub, f.name)
                                        if (!destFile.exists() || manual) {
                                            try {
                                                f.copyTo(destFile, overwrite = true)
                                                restoredAny = true
                                            } catch (_: Throwable) {}
                                        }
                                    }
                                } else if (netSubDir.name == "db.key" || netSubDir.name.endsWith(".json") || netSubDir.name.endsWith(".db")) {
                                    val destFile = File(destNet, netSubDir.name)
                                    if (!destFile.exists() || manual) {
                                        try {
                                            netSubDir.copyTo(destFile, overwrite = true)
                                            restoredAny = true
                                            if (netSubDir.name == "networks.json") {
                                                netSubDir.copyTo(File(targetDir, "networks.json"), overwrite = true)
                                            }
                                        } catch (_: Throwable) {}
                                    }
                                }
                            }
                        }
                        val prefsFile = File(bDir, "nostr_prefs_backup.json")
                        if (prefsFile.exists()) {
                            try {
                                val pObj = JSONObject(prefsFile.readText())
                                val editor = host.prefs.edit()
                                pObj.keys().forEach { k ->
                                    val v = pObj.opt(k)
                                    if (k == "master_db_key_hex") {
                                        val mKey = v?.toString() ?: ""
                                        if (mKey.length >= 32) {
                                            try {
                                                val cPrefs = app.getSharedPreferences("golded_crypto_vault", Context.MODE_PRIVATE)
                                                cPrefs.edit().putString("master_db_key_hex", mKey).apply()
                                                val kf = File(targetDir, "db.key")
                                                if (!kf.exists() || kf.length() == 0L) {
                                                    kf.writeText(mKey)
                                                }
                                                Mobile.setDatabaseKey(mKey)
                                            } catch (_: Throwable) {}
                                        }
                                    }
                                    when (v) {
                                        is Boolean -> editor.putBoolean(k, v)
                                        is Int -> editor.putInt(k, v)
                                        is Long -> editor.putLong(k, v)
                                        is Double -> editor.putFloat(k, v.toFloat())
                                        else -> {
                                            val str = v?.toString() ?: ""
                                            if (str.equals("true", ignoreCase = true) || str.equals("false", ignoreCase = true)) {
                                                editor.putBoolean(k, str.toBoolean())
                                            } else {
                                                editor.putString(k, str)
                                            }
                                        }
                                    }
                                }
                                editor.apply()
                            } catch (e: Exception) {
                                Log.w("NostrGoldED", "Prefs restore warning: ${e.message}")
                            }
                        }
                    }
                } catch (e: Exception) {
                    Log.w("NostrGoldED", "Directory restore warning for ${bDir.absolutePath}: ${e.message}")
                }
                if (restoredAny) break
            }

            loadAccountsFromEngine()
            loadNetworksFromEngine()
            loadContactsFromEngine()
            loadBlockedUsersFromEngine()
            host.refreshAreasAndMessages()

            val totalAccounts = host.uiState.value.accounts.size
            if (manual) {
                if (totalAccounts > 0) {
                    host.uiState.update { it.copy(statusMessage = "✅ Found $totalAccounts profiles on device!") }
                } else if (restoredAny) {
                    host.uiState.update { it.copy(statusMessage = "✅ Settings and profiles successfully restored from backup!") }
                } else {
                    host.uiState.update { it.copy(statusMessage = "No profile backups found.") }
                }
            }
            totalAccounts > 0 || restoredAny
        } catch (e: Exception) {
            Log.w("NostrGoldED", "Restore error: ${e.message}")
            if (manual) {
                host.uiState.update { it.copy(statusMessage = "Restore error: ${e.message}") }
            }
            false
        }
    }
}
