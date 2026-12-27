package org.nostr.golded.viewmodel

import android.util.Log
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.update
import kotlinx.coroutines.isActive
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import mobile.Mobile
import org.json.JSONArray
import org.json.JSONObject
import org.nostr.golded.audio.CyberSoundFX
import org.nostr.golded.service.NostrCoreForegroundService
import java.io.File
import java.text.SimpleDateFormat
import java.util.Date
import java.util.Locale

interface BbsActions {
    val bbsState: StateFlow<BbsUiSlice>

    fun refreshAreasAndMessages(targetArea: String? = null, forceSelectFirst: Boolean = false)
    fun selectArea(areaName: String)
    fun cancelSelectAreaJob()
    fun setSearchQuery(query: String)
    fun clearStatusMessage()
    fun toggleSearch(open: Boolean? = null)
    fun toggleThreadFold(threadKey: String)
    fun createArea(name: String, desc: String = "")
    fun selectMessage(message: MessageModel)
    fun sendMessage(
        target: String,
        subject: String,
        body: String,
        isPrivate: Boolean = false,
        replyToId: String? = null,
        attachPath: String? = null,
        allowDirect: Boolean = false,
        area: String? = null
    )
    fun confirmDirectUpload()
    fun cancelPendingUpload()
    fun retryMessage(msgId: String)
    fun setActiveReadingMessage(msg: MessageModel)
    fun deleteMessage(msgId: String)
    fun deleteMessageBranch(msgId: String)
    fun deleteThread(threadKey: String)
    fun setTimeFilter(filter: String)
    fun toggleFilterUnreadOnly()
    fun toggleFilterOwnOnly()
    fun setSortMode(mode: String)
    fun openPurgeDialog(open: Boolean)
    fun purgeMessages(area: String, days: Int, keepOwn: Boolean)
    fun pinMessage(area: String, msgId: String)
    fun unpinMessage(area: String)
    fun isAreaModerator(area: String): Boolean
    fun startMessageSyncPoller()
    fun cancelMessageSyncPoller()
    fun triggerManualRefresh()
    fun startConferenceStreamingPoller()
    fun onNewMessage(area: String?, messageJSON: String?)
}

class BbsSubViewModel(private val host: ViewModelHost) : BbsActions {
    override val bbsState: StateFlow<BbsUiSlice> = host.uiState.mapState(host.scope) { state ->
        BbsUiSlice(
            areas = state.areas,
            selectedArea = state.selectedArea,
            messages = state.messages,
            netmailMessages = state.netmailMessages,
            selectedMessage = state.selectedMessage,
            currentReadingThread = state.currentReadingThread,
            readingTargetMsgId = state.readingTargetMsgId,
            searchQuery = state.searchQuery,
            isSearchOpen = state.isSearchOpen,
            timeFilter = state.timeFilter,
            filterUnreadOnly = state.filterUnreadOnly,
            filterOwnOnly = state.filterOwnOnly,
            sortMode = state.sortMode,
            isPurgeDialogOpen = state.isPurgeDialogOpen,
            isAreaModerator = state.isAreaModerator,
            torConfirmRequired = state.torConfirmRequired
        )
    }

    private var messageSyncPollerJob: Job? = null
    private var selectAreaJob: Job? = null
    private var newMessageDebounceJob: Job? = null
    private var conferenceStreamingPollerJob: Job? = null
    private var lastMessageRefreshTime = 0L

    private fun parseMessagesJSON(msgsStr: String, fallbackArea: String): List<MessageModel> {
        if (msgsStr.isBlank() || msgsStr == "[]" || msgsStr == "null" || msgsStr.contains("\"unchanged\":true")) return emptyList()
        val msgList = mutableListOf<MessageModel>()
        try {
            val msgsArr = JSONArray(msgsStr)
            for (i in 0 until msgsArr.length()) {
                val obj = msgsArr.getJSONObject(i)
                val id = obj.optString("id", "$i")
                val thKey = obj.optString("thread_key", id).ifBlank { id }
                val itemType = obj.optString("item_type", "thread_root")
                val depth = obj.optInt("depth", 0)
                val isFolded = obj.optBoolean("is_folded", true)
                val hasChildren = obj.optBoolean("has_children", false)
                val isLastReply = obj.optBoolean("is_last_reply", false)
                val isUnread = obj.optBoolean("is_unread", false)
                val unreadCount = obj.optInt("unread_count", if (isUnread) 1 else 0)
                val unreadReplyToMeCount = obj.optInt("unread_reply_to_me_count", 0)
                val isOwn = obj.optBoolean("is_own", false)
                val hasOwnMessages = obj.optBoolean("has_own_messages", isOwn)
                val isReplyToMe = obj.optBoolean("is_reply_to_me", false)
                val ts = obj.optLong("ts", 0L)
                val rootTs = obj.optLong("root_ts", ts)
                val from = obj.optString("from", "Unknown")
                val fromPK = obj.optString("from_pk", "")
                val fromNpub = obj.optString("from_npub", "")
                val to = obj.optString("to", "All")
                val peerPK = obj.optString("peer_pk", "")
                val subj = obj.optString("subject", "(No subject)")
                val body = obj.optString("body", "")
                val date = obj.optString("formatted_date", "Recently")
                val replies = obj.optInt("reply_count", 0)
                val isE2E = obj.optBoolean("is_e2e", false)
                val secBadge = obj.optString("security_badge", "")
                val hasAttach = obj.optBoolean("has_attachment", false)
                val attachName = if (obj.has("attachment_name") && !obj.isNull("attachment_name")) obj.optString("attachment_name") else null
                val attachSize = if (obj.has("attachment_size") && !obj.isNull("attachment_size")) obj.optString("attachment_size") else null
                val attachPath = if (obj.has("attachment_path") && !obj.isNull("attachment_path")) obj.optString("attachment_path") else null
                var imgUrl = if (obj.has("image_url") && !obj.isNull("image_url")) obj.optString("image_url") else null
                if (imgUrl.isNullOrBlank() && !attachPath.isNullOrBlank()) {
                    val isImg = org.nostr.golded.util.ImageUtils.isImageAttachment(attachName, attachPath)
                    if (isImg && File(attachPath).let { it.exists() && it.isFile && it.length() > 0 }) {
                        imgUrl = attachPath
                    }
                }
                val status = obj.optString("status", "sent")
                val canDel = obj.optBoolean("can_delete", false)
                val isPinned = obj.optBoolean("is_pinned", false)
                val replyToId = obj.optString("reply_to_id", "")
                val replyToAuthor = obj.optString("reply_to_author", "")
                val replyToSnippet = obj.optString("reply_to_snippet", "")
                val replyToIndex = obj.optInt("reply_to_index", 0)
                val lastReplyFrom = obj.optString("last_reply_from", "")
                val lastReplyTo = obj.optString("last_reply_to", "")
                val lastReplyText = obj.optString("last_reply_text", "")
                val lastReplyDate = obj.optString("last_reply_date", "")
                val lastReplyIsToMe = obj.optBoolean("last_reply_is_to_me", false)

                msgList.add(
                    MessageModel(
                        id = id,
                        threadKey = thKey,
                        itemType = itemType,
                        depth = depth,
                        isFolded = isFolded,
                        hasChildren = hasChildren,
                        isLastReply = isLastReply,
                        isUnread = isUnread,
                        unreadCount = unreadCount,
                        unreadReplyToMeCount = unreadReplyToMeCount,
                        isOwn = isOwn,
                        hasOwnMessages = hasOwnMessages,
                        isReplyToMe = isReplyToMe,
                        ts = ts,
                        rootTs = rootTs,
                        area = fallbackArea,
                        from = from,
                        fromPK = fromPK,
                        fromNpub = fromNpub,
                        to = to,
                        peerPK = peerPK,
                        subject = subj,
                        body = body,
                        formattedDate = date,
                        replyCount = replies,
                        isE2E = isE2E,
                        securityBadge = secBadge,
                        hasAttachment = hasAttach,
                        attachmentName = attachName,
                        attachmentSize = attachSize,
                        attachmentPath = attachPath,
                        imageUrl = imgUrl,
                        status = status,
                        canDelete = canDel,
                        isPinned = isPinned,
                        replyToId = replyToId,
                        replyToAuthor = replyToAuthor,
                        replyToSnippet = replyToSnippet,
                        replyToIndex = replyToIndex,
                        lastReplyFrom = lastReplyFrom,
                        lastReplyTo = lastReplyTo,
                        lastReplyText = lastReplyText,
                        lastReplyDate = lastReplyDate,
                        lastReplyIsToMe = lastReplyIsToMe
                    )
                )
            }
        } catch (e: Throwable) {
            Log.w("NostrGoldED", "Error parsing messages JSON: ${e.message}")
        }
        return msgList
    }

    private fun parseAreasArray(areasStr: String): MutableList<AreaModel> {
        val jsonArr = JSONArray(areasStr)
        val list = mutableListOf<AreaModel>()
        for (i in 0 until jsonArr.length()) {
            val obj = jsonArr.getJSONObject(i)
            list.add(
                AreaModel(
                    name = obj.optString("name", "NETMAIL"),
                    description = obj.optString("description", ""),
                    unreadCount = obj.optInt("unread_count", 0),
                    totalCount = obj.optInt("total_count", 0),
                    unreadReplyToMeCount = obj.optInt("unread_reply_to_me_count", 0)
                )
            )
        }
        val selectedLang = org.nostr.golded.util.LocaleHelper.getSelectedLanguage(host.app)
            .ifBlank { java.util.Locale.getDefault().language }
        return org.nostr.golded.util.NetworkProfileDefaults.sortAreasByLanguage(list, selectedLang)
    }

    override fun refreshAreasAndMessages(targetArea: String?, forceSelectFirst: Boolean) {
        val eng = host.requireOrGetEngine() ?: return
        try {
            val areasStr = eng.getAreasJSON()
            Log.d("NostrGoldED", "refreshAreasAndMessages: targetArea=$targetArea, forceSelectFirst=$forceSelectFirst, raw len=${areasStr.length}")
            val list = parseAreasArray(areasStr)

            val echoAreas = list.filter { it.name != "NETMAIL" }
            val currentSelected = host.uiState.value.selectedArea
            val defaultFallbackArea = if (org.nostr.golded.util.NetworkProfileDefaults.isDefaultNetworkKey(host.uiState.value.currentNetworkKey)) org.nostr.golded.util.NetworkProfileDefaults.defaultGeneralArea() else "NETMAIL"
            val targetCanon = host.canonicalArea(targetArea)
            val currentCanon = host.canonicalArea(currentSelected)
            val areaToSelect = when {
                targetCanon.isNotEmpty() && (targetCanon == "NETMAIL" || echoAreas.any { host.canonicalArea(it.name) == targetCanon }) -> {
                    echoAreas.firstOrNull { host.canonicalArea(it.name) == targetCanon }?.name ?: (if (targetCanon == "NETMAIL") "NETMAIL" else targetArea ?: targetCanon)
                }
                forceSelectFirst -> echoAreas.firstOrNull()?.name ?: (list.firstOrNull()?.name ?: defaultFallbackArea)
                currentCanon.isNotEmpty() && currentCanon != "NETMAIL" && echoAreas.any { host.canonicalArea(it.name) == currentCanon } -> {
                    echoAreas.firstOrNull { host.canonicalArea(it.name) == currentCanon }?.name ?: currentSelected
                }
                else -> echoAreas.firstOrNull()?.name ?: (list.firstOrNull()?.name ?: defaultFallbackArea)
            }

            if (forceSelectFirst || (targetArea != null && targetArea != "NETMAIL")) {
                host.prefs.edit().putString(MainViewModel.KEY_LAST_AREA, areaToSelect).apply()
            }

            val isNetmail = areaToSelect.equals("NETMAIL", ignoreCase = true)
            val verToPass = if (areaToSelect == host.lastMessageTreeArea && !forceSelectFirst && host.uiState.value.messages.isNotEmpty()) host.lastMessageTreeVersion else 0L
            val rawAreaJSON = if (areaToSelect.isNotBlank() && !isNetmail) {
                eng.getMessagesJSONIfChanged(areaToSelect, verToPass)
            } else if (isNetmail) {
                eng.getMessagesJSONIfChanged("NETMAIL", if (host.lastMessageTreeArea == "NETMAIL" && !forceSelectFirst && host.uiState.value.netmailMessages.isNotEmpty()) host.lastMessageTreeVersion else 0L)
            } else {
                "[]"
            }

            val msgList = if (rawAreaJSON.contains("\"unchanged\":true")) {
                host.uiState.value.messages
            } else {
                host.lastMessageTreeArea = areaToSelect
                try {
                    host.lastMessageTreeVersion = eng.getVisibleTreeVersion()
                } catch (_: Throwable) {}
                parseMessagesJSON(rawAreaJSON, areaToSelect)
            }

            val isMod = try { eng.isAreaModerator(areaToSelect) } catch (_: Throwable) { false }

            host.uiState.update {
                it.copy(
                    areas = list,
                    selectedArea = areaToSelect,
                    isAreaModerator = isMod,
                    messages = msgList,
                    netmailMessages = if (isNetmail) msgList else it.netmailMessages,
                    selectedMessage = if (forceSelectFirst) msgList.firstOrNull() else (msgList.firstOrNull { m -> m.id == it.selectedMessage?.id } ?: msgList.firstOrNull())
                )
            }
            Log.i("NostrGoldED", "refreshAreasAndMessages: loaded ${list.size} areas: ${list.map { it.name }}, selected: $areaToSelect")

            if (!isNetmail && host.uiState.value.netmailMessages.isEmpty()) {
                host.scope.launch(Dispatchers.IO) {
                    try {
                        val rawNetmail = eng.getMessagesJSON("NETMAIL")
                        val parsedNetmail = parseMessagesJSON(rawNetmail, "NETMAIL")
                        if (parsedNetmail.isNotEmpty()) {
                            host.uiState.update { it.copy(netmailMessages = parsedNetmail) }
                        }
                    } catch (e: Throwable) {
                        Log.w("NostrGoldED", "Async NETMAIL load notice: ${e.message}")
                    }
                }
            }
        } catch (e: Throwable) {
            Log.w("NostrGoldED", "Error refreshing areas/messages: ${e.message}")
        }
    }

    override fun selectArea(areaName: String) {
        val cleanArea = if (areaName.trim().equals("NETMAIL", ignoreCase = true)) "NETMAIL" else host.canonicalArea(areaName)
        if (cleanArea.isBlank()) return
        host.prefs.edit().putString(MainViewModel.KEY_LAST_AREA, cleanArea).apply()
        host.uiState.update { it.copy(selectedArea = cleanArea) }
        selectAreaJob?.cancel()
        selectAreaJob = host.scope.launch(Dispatchers.IO) {
            try {
                host.engine?.selectArea(cleanArea)
            } catch (e: Throwable) {
                Log.w("NostrGoldED", "selectArea engine warning: ${e.message}")
            }
            val isMod = try { host.engine?.isAreaModerator(cleanArea) ?: false } catch (_: Throwable) { false }
            host.uiState.update { it.copy(isAreaModerator = isMod) }
            refreshAreasAndMessages(targetArea = cleanArea)
            delay(300)
            if (isActive) refreshAreasAndMessages(targetArea = cleanArea)
            delay(800)
            if (isActive) refreshAreasAndMessages(targetArea = cleanArea)
        }
    }

    override fun cancelSelectAreaJob() {
        selectAreaJob?.cancel()
    }

    override fun setSearchQuery(query: String) {
        host.uiState.update { it.copy(searchQuery = query) }
    }

    override fun clearStatusMessage() {
        host.uiState.update { it.copy(statusMessage = null) }
    }

    override fun toggleSearch(open: Boolean?) {
        host.uiState.update {
            val newOpen = open ?: !it.isSearchOpen
            it.copy(
                isSearchOpen = newOpen,
                searchQuery = if (!newOpen) "" else it.searchQuery
            )
        }
    }

    override fun toggleThreadFold(threadKey: String) {
        if (threadKey.isBlank()) return
        host.uiState.update { state ->
            val updated = state.messages.map { m ->
                if (m.threadKey == threadKey || m.id == threadKey) {
                    m.copy(isFolded = !m.isFolded)
                } else {
                    m
                }
            }
            state.copy(messages = updated)
        }
        host.scope.launch(Dispatchers.IO) {
            try {
                host.engine?.toggleThreadFold(threadKey)
                refreshAreasAndMessages()
            } catch (e: Exception) {
                Log.w("NostrGoldED", "toggleThreadFold failed: ${e.message}")
            }
        }
    }

    override fun createArea(name: String, desc: String) {
        val cleanName = name.trim().replace(" ", ".").uppercase()
        if (cleanName.isBlank()) return
        host.scope.launch(Dispatchers.IO) {
            try {
                host.engine?.createArea(cleanName, desc.trim())
                withContext(Dispatchers.Main) {
                    val currentList = host.uiState.value.areas.toMutableList()
                    if (currentList.none { it.name.equals(cleanName, ignoreCase = true) }) {
                        currentList.add(AreaModel(cleanName, desc.ifBlank { "Conference $cleanName" }, 0, 0))
                        host.uiState.update { it.copy(areas = currentList, statusMessage = "Conference '$cleanName' created") }
                    } else {
                        host.uiState.update { it.copy(statusMessage = "Conference '$cleanName' created") }
                    }
                    selectArea(cleanName)
                }
            } catch (e: Exception) {
                Log.e("NostrGoldED", "Create area failed: ${e.message}")
                withContext(Dispatchers.Main) {
                    host.uiState.update { it.copy(statusMessage = "Error: ${e.message ?: "Failed to create conference"}") }
                }
            }
        }
    }

    override fun selectMessage(message: MessageModel) {
        val updatedMsg = message.copy(isUnread = false, unreadCount = 0, unreadReplyToMeCount = 0)

        host.uiState.update { state ->
            val updatedMessages = state.messages.map { m ->
                if (m.id == message.id || (m.threadKey.isNotBlank() && m.threadKey == message.threadKey)) {
                    m.copy(isUnread = false, unreadCount = 0, unreadReplyToMeCount = 0)
                } else {
                    m
                }
            }
            val updatedNetmail = state.netmailMessages.map { m ->
                if (m.id == message.id || (m.threadKey.isNotBlank() && m.threadKey == message.threadKey)) {
                    m.copy(isUnread = false, unreadCount = 0, unreadReplyToMeCount = 0)
                } else {
                    m
                }
            }
            state.copy(
                selectedMessage = updatedMsg,
                currentReadingThread = listOf(message),
                readingTargetMsgId = message.id,
                messages = updatedMessages,
                netmailMessages = updatedNetmail
            )
        }

        host.scope.launch(Dispatchers.IO) {
            try {
                val eng = host.engine
                val threadMsgs = if (eng != null && message.threadKey.isNotBlank()) {
                    val json = eng.getThreadMessagesJSON(message.area, message.threadKey)
                    parseMessagesJSON(json, message.area)
                } else {
                    emptyList()
                }
                val finalThread = if (threadMsgs.isNotEmpty()) threadMsgs else listOf(message)

                val targetId = if ((message.itemType == "thread_root" || message.itemType == "peer_root" || message.isFolded) && finalThread.size > 1) {
                    val firstUnreadToMe = finalThread.firstOrNull { it.isUnread && it.isReplyToMe }
                    val firstUnread = finalThread.firstOrNull { it.isUnread }
                    firstUnreadToMe?.id ?: firstUnread?.id ?: message.id
                } else {
                    message.id
                }

                host.uiState.update { state ->
                    if (state.selectedMessage?.id == message.id) {
                        state.copy(
                            currentReadingThread = finalThread,
                            readingTargetMsgId = targetId
                        )
                    } else {
                        state
                    }
                }

                if (message.threadKey.isNotBlank()) {
                    host.engine?.markThreadAsRead(message.area, message.threadKey)
                } else {
                    host.engine?.markMessageAsRead(message.id)
                }
                val areasStr = host.engine?.getAreasJSON()
                if (!areasStr.isNullOrBlank() && areasStr != "[]") {
                    val list = parseAreasArray(areasStr)
                    host.uiState.update { it.copy(areas = list) }
                }
            } catch (e: Exception) {
                Log.w("NostrGoldED", "Failed to load thread / mark as read: ${e.message}")
            }
        }
    }

    override fun sendMessage(
        target: String,
        subject: String,
        body: String,
        isPrivate: Boolean,
        replyToId: String?,
        attachPath: String?,
        allowDirect: Boolean,
        area: String?
    ) {
        val eng = host.engine ?: return
        if (!host.requireOrbotOrAllowSend()) return
        val defaultFallbackArea = if (org.nostr.golded.util.NetworkProfileDefaults.isDefaultNetworkKey(host.uiState.value.currentNetworkKey)) org.nostr.golded.util.NetworkProfileDefaults.defaultGeneralArea() else "NETMAIL"
        val currentArea = area?.ifBlank { null } ?: if (isPrivate) "NETMAIL" else host.uiState.value.selectedArea.ifBlank { defaultFallbackArea }
        val hasAttach = !attachPath.isNullOrBlank()
        val isLocalImage = hasAttach && org.nostr.golded.util.ImageUtils.isImageAttachment(File(attachPath!!.trim()).name, null)

        val uiTorUp = host.uiState.value.isTorRunning || host.uiState.value.isTorConnected
        if (hasAttach && !isLocalImage && !allowDirect && !uiTorUp) {
            host.scope.launch(Dispatchers.IO) {
                val engTorUp = try { eng.isTorAvailable() } catch (_: Exception) { false }
                if (engTorUp) {
                    withContext(Dispatchers.Main) {
                        sendMessage(target, subject, body, isPrivate, replyToId, attachPath, allowDirect = true, area = currentArea)
                    }
                } else {
                    host.uiState.update {
                        it.copy(
                            torConfirmRequired = true,
                            pendingUploadTarget = target,
                            pendingUploadSubject = subject,
                            pendingUploadBody = body,
                            pendingUploadIsPrivate = isPrivate,
                            pendingUploadAttachPath = attachPath ?: "",
                            pendingUploadReplyId = replyToId ?: "",
                            pendingUploadChatType = "",
                            pendingUploadArea = currentArea
                        )
                    }
                }
            }
            return
        }

        if (hasAttach) {
            NostrCoreForegroundService.instance?.acquireTransferLocks()
        }

        val privacySecret = host.uiState.value.privacyMode == "secret"

        val fileName = if (hasAttach) File(attachPath!!).name else ""
        if (hasAttach) {
            CyberSoundFX.playSent()
            host.uiState.update { it.copy(uploadingFileName = fileName, statusMessage = "🚀 File is being sent in background (status in P2P Files)") }
            host.loadFileTransfers()
        }
        val myNick = host.uiState.value.currentNickname
            ?: host.uiState.value.currentProfileName
            ?: host.uiState.value.currentProfile
            ?: "You"
        val myPk = host.uiState.value.myPubkey
        val myNpub = host.uiState.value.myNpub

        val currentThread = host.uiState.value.currentReadingThread
        val parentMsg = if (!replyToId.isNullOrBlank()) {
            currentThread.firstOrNull { it.id == replyToId } ?: host.uiState.value.selectedMessage
        } else {
            currentThread.lastOrNull() ?: host.uiState.value.selectedMessage
        }

        val threadKey = parentMsg?.threadKey?.ifBlank { parentMsg.id } ?: ""
        val pendingId = "pending_${System.currentTimeMillis()}"
        val sdf = SimpleDateFormat("dd MMM yy HH:mm", Locale.ENGLISH)
        val nowDateStr = sdf.format(Date())

        val isReadingThread = currentThread.isNotEmpty() && !isPrivate
        val pendingMsg = MessageModel(
            id = pendingId,
            threadKey = threadKey,
            itemType = "thread_reply",
            depth = (parentMsg?.depth ?: 0) + 1,
            isFolded = false,
            isUnread = false,
            isOwn = true,
            hasOwnMessages = true,
            ts = System.currentTimeMillis() / 1000L,
            area = currentArea,
            from = myNick,
            fromPK = myPk,
            fromNpub = myNpub,
            to = target,
            subject = subject,
            body = body,
            formattedDate = nowDateStr,
            status = "pending",
            replyToId = replyToId ?: "",
            replyToAuthor = parentMsg?.from ?: "",
            replyToSnippet = parentMsg?.body?.take(80)?.replace("\n", " ") ?: "",
            replyToIndex = if (parentMsg != null && currentThread.isNotEmpty()) currentThread.indexOfFirst { it.id == parentMsg.id } + 1 else 0,
            hasAttachment = hasAttach,
            attachmentPath = attachPath,
            attachmentName = if (hasAttach) fileName else null
        )

        if (isReadingThread) {
            host.uiState.update { state ->
                state.copy(
                    currentReadingThread = state.currentReadingThread + pendingMsg,
                    readingTargetMsgId = pendingId
                )
            }
        }

        host.scope.launch(Dispatchers.IO) {
            var pollerJob: Job? = null
            if (hasAttach) {
                pollerJob = launch {
                    while (isActive) {
                        delay(600)
                        host.loadFileTransfers()
                    }
                }
            }
            try {
                if (hasAttach) {
                    val torUp = uiTorUp || (try { eng.isTorAvailable() } catch (_: Exception) { false })
                    if (torUp && !eng.isTorEnabled()) {
                        try { eng.setTorEnabled(true) } catch (_: Exception) {}
                    }
                }
                if (allowDirect && !privacySecret) {
                    eng.setAllowDirectFallback(true)
                }
                eng.sendMessage(currentArea, target, subject, body, isPrivate, replyToId ?: "", attachPath ?: "")
                if (!hasAttach) {
                    CyberSoundFX.playSent()
                }
                withContext(Dispatchers.Main) {
                    host.uiState.update { state ->
                        val updatedThread = state.currentReadingThread.map { m ->
                            if (m.id == pendingId) m.copy(status = "sent") else m
                        }
                        state.copy(
                            uploadingFileName = "",
                            statusMessage = "Message sent",
                            currentReadingThread = updatedThread
                        )
                    }
                    if (isPrivate) {
                        host.openP2pChat(target, "")
                    }
                }
                host.loadFileTransfers()
                if (isPrivate) {
                    host.loadChatDialogs()
                    host.loadContactsFromEngine()
                }
                refreshAreasAndMessages(targetArea = if (!isPrivate) currentArea else "NETMAIL")

                if (isReadingThread && threadKey.isNotBlank()) {
                    try {
                        val freshJson = eng.getThreadMessagesJSON(currentArea, threadKey)
                        if (!freshJson.isNullOrBlank() && freshJson != "[]") {
                            val freshThread = parseMessagesJSON(freshJson, currentArea)
                            if (freshThread.isNotEmpty()) {
                                withContext(Dispatchers.Main) {
                                    host.uiState.update { state ->
                                        if (state.currentReadingThread.any { it.threadKey == threadKey || it.id == pendingId }) {
                                            state.copy(currentReadingThread = freshThread)
                                        } else {
                                            state
                                        }
                                    }
                                }
                            }
                        }
                    } catch (e: Throwable) {
                        Log.w("NostrGoldED", "Error refreshing thread after send: ${e.message}")
                    }
                }
            } catch (e: Exception) {
                Log.e("NostrGoldED", "Send message failed: ${e.message}")
                withContext(Dispatchers.Main) {
                    host.uiState.update { state ->
                        val updatedThread = state.currentReadingThread.map { m ->
                            if (m.id == pendingId) m.copy(status = "failed") else m
                        }
                        state.copy(
                            uploadingFileName = "",
                            errorMessage = "Send error: ${e.message ?: "no connection"}",
                            currentReadingThread = updatedThread
                        )
                    }
                }
                host.loadFileTransfers()
                refreshAreasAndMessages()
            } finally {
                pollerJob?.cancel()
                host.loadFileTransfers()
            }
        }
    }

    override fun confirmDirectUpload() {
        val st = host.uiState.value
        if (!host.requireOrbotOrAllowSend()) return
        if (st.privacyMode != "secret") {
            host.engine?.setAllowDirectFallback(true)
        }

        val target = st.pendingUploadTarget
        val subject = st.pendingUploadSubject
        val body = st.pendingUploadBody
        val isPrivate = st.pendingUploadIsPrivate
        val replyId = st.pendingUploadReplyId.ifBlank { null }
        val attachPath = st.pendingUploadAttachPath
        val chatType = st.pendingUploadChatType
        val area = st.pendingUploadArea

        host.uiState.update {
            it.copy(
                torConfirmRequired = false,
                pendingUploadTarget = "",
                pendingUploadSubject = "",
                pendingUploadBody = "",
                pendingUploadIsPrivate = false,
                pendingUploadAttachPath = "",
                pendingUploadReplyId = "",
                pendingUploadChatType = "",
                pendingUploadArea = ""
            )
        }

        if (chatType.isNotBlank()) {
            host.sendChatMessage(text = body, attachPath = attachPath, allowDirect = true)
        } else {
            sendMessage(
                target = target,
                subject = subject,
                body = body,
                isPrivate = isPrivate,
                replyToId = replyId,
                attachPath = attachPath,
                allowDirect = true,
                area = area
            )
        }
    }

    override fun cancelPendingUpload() {
        host.uiState.update {
            it.copy(
                torConfirmRequired = false,
                pendingUploadTarget = "", pendingUploadSubject = "", pendingUploadBody = "",
                pendingUploadIsPrivate = false, pendingUploadAttachPath = "", pendingUploadReplyId = "",
                pendingUploadChatType = ""
            )
        }
    }

    override fun retryMessage(msgId: String) {
        if (msgId.isBlank()) return
        host.scope.launch(Dispatchers.IO) {
            val eng = host.engine ?: return@launch
            try {
                eng.retryMessage(msgId)
                withContext(Dispatchers.Main) {
                    host.uiState.update { it.copy(statusMessage = "Resending...") }
                }
                delay(300)
                refreshAreasAndMessages()
                if (host.uiState.value.activeChat.isOpen) {
                    host.loadChatMessages()
                }
            } catch (e: Exception) {
                Log.e("NostrGoldED", "Retry message failed: ${e.message}")
                withContext(Dispatchers.Main) {
                    host.uiState.update { it.copy(statusMessage = "Retry error: ${e.message}") }
                }
            }
        }
    }

    override fun setActiveReadingMessage(msg: MessageModel) {
        host.uiState.update { it.copy(selectedMessage = msg, readingTargetMsgId = msg.id) }
    }

    override fun deleteMessage(msgId: String) {
        host.scope.launch(Dispatchers.IO) {
            val eng = host.engine ?: return@launch
            try {
                eng.deleteMessage(msgId)
                refreshAreasAndMessages()
                host.uiState.update { state ->
                    val updatedThread = state.currentReadingThread.filter { it.id != msgId }
                    val newSel = if (state.selectedMessage?.id == msgId) updatedThread.firstOrNull() else state.selectedMessage
                    state.copy(
                        statusMessage = "Message deleted",
                        currentReadingThread = updatedThread,
                        selectedMessage = newSel
                    )
                }
            } catch (e: Exception) {
                Log.e("NostrGoldED", "Delete message failed: ${e.message}")
            }
        }
    }

    override fun deleteMessageBranch(msgId: String) {
        host.scope.launch(Dispatchers.IO) {
            val eng = host.engine ?: return@launch
            try {
                eng.deleteMessageBranch(msgId)
                refreshAreasAndMessages()
                host.uiState.update {
                    it.copy(
                        statusMessage = "Message thread deleted",
                        currentReadingThread = emptyList(),
                        selectedMessage = null
                    )
                }
            } catch (e: Exception) {
                Log.e("NostrGoldED", "Delete message branch failed: ${e.message}")
            }
        }
    }

    override fun deleteThread(threadKey: String) {
        host.scope.launch(Dispatchers.IO) {
            val eng = host.engine ?: return@launch
            try {
                eng.deleteThread(threadKey)
                refreshAreasAndMessages()
                host.uiState.update { it.copy(statusMessage = "Thread deleted") }
            } catch (e: Exception) {
                Log.e("NostrGoldED", "Delete thread failed: ${e.message}")
            }
        }
    }

    override fun setTimeFilter(filter: String) {
        host.uiState.update { it.copy(timeFilter = filter) }
    }

    override fun toggleFilterUnreadOnly() {
        host.uiState.update { it.copy(filterUnreadOnly = !it.filterUnreadOnly) }
    }

    override fun toggleFilterOwnOnly() {
        host.uiState.update { it.copy(filterOwnOnly = !it.filterOwnOnly) }
    }

    override fun setSortMode(mode: String) {
        host.prefs.edit().putString(MainViewModel.KEY_SORT_MODE, mode).apply()
        host.uiState.update { it.copy(sortMode = mode) }
    }

    override fun openPurgeDialog(open: Boolean) {
        host.uiState.update { it.copy(isPurgeDialogOpen = open) }
    }

    override fun purgeMessages(area: String, days: Int, keepOwn: Boolean) {
        val eng = host.engine ?: return
        host.scope.launch(Dispatchers.IO) {
            try {
                val count = eng.purgeMessages(area, days.toLong(), keepOwn)
                withContext(Dispatchers.Main) {
                    host.lastMessageTreeVersion = 0L
                    host.uiState.update {
                        it.copy(
                            isPurgeDialogOpen = false,
                            statusMessage = "Messages cleared: $count",
                            selectedMessage = null
                        )
                    }
                    refreshAreasAndMessages(targetArea = if (area.isNotBlank()) area else null, forceSelectFirst = true)
                }
            } catch (e: Throwable) {
                Log.e("NostrGoldED", "Error purging messages: ${e.message}", e)
                withContext(Dispatchers.Main) {
                    host.uiState.update { it.copy(errorMessage = "Clear error: ${e.message}") }
                }
            }
        }
    }

    override fun pinMessage(area: String, msgId: String) {
        val eng = host.engine ?: return
        host.scope.launch(Dispatchers.IO) {
            try {
                eng.pinMessage(area, msgId)
                withContext(Dispatchers.Main) {
                    host.uiState.update { it.copy(statusMessage = "📌 Message pinned") }
                    refreshAreasAndMessages(targetArea = area)
                }
            } catch (e: Throwable) {
                Log.e("NostrGoldED", "Error pinning message: ${e.message}", e)
                withContext(Dispatchers.Main) {
                    host.uiState.update { it.copy(errorMessage = "Pin error: ${e.message}") }
                }
            }
        }
    }

    override fun unpinMessage(area: String) {
        val eng = host.engine ?: return
        host.scope.launch(Dispatchers.IO) {
            try {
                eng.unpinMessage(area)
                withContext(Dispatchers.Main) {
                    host.uiState.update { it.copy(statusMessage = "Unpinned") }
                    refreshAreasAndMessages(targetArea = area)
                }
            } catch (e: Throwable) {
                Log.e("NostrGoldED", "Error unpinning message: ${e.message}", e)
                withContext(Dispatchers.Main) {
                    host.uiState.update { it.copy(errorMessage = "Unpin error: ${e.message}") }
                }
            }
        }
    }

    override fun isAreaModerator(area: String): Boolean {
        return host.engine?.isAreaModerator(area) ?: false
    }

    override fun startMessageSyncPoller() {
        if (messageSyncPollerJob?.isActive == true) return
        messageSyncPollerJob = host.scope.launch(Dispatchers.IO) {
            while (isActive && host.isAppInForeground) {
                delay(60000L)
                if (!host.isAppInForeground) break
                try {
                    if (host.uiState.value.currentProfile != null && !host.uiState.value.isStartupPickerOpen) {
                        host.loadContactsFromEngine()
                        if (host.uiState.value.activeChat.isOpen) {
                            host.loadChatMessages()
                        } else {
                            refreshAreasAndMessages(targetArea = host.uiState.value.selectedArea)
                            host.loadChatDialogs()
                        }
                    }
                } catch (e: Exception) {
                    Log.w("NostrGoldED", "Sync poller iteration error: ${e.message}")
                }
            }
        }
    }

    override fun cancelMessageSyncPoller() {
        messageSyncPollerJob?.cancel()
        messageSyncPollerJob = null
    }

    override fun triggerManualRefresh() {
        host.scope.launch(Dispatchers.IO) {
            withContext(Dispatchers.Main) {
                host.uiState.update { it.copy(statusMessage = "🔄 Syncing messages and relays...") }
            }
            try {
                val eng = host.requireOrGetEngine()
                eng?.triggerManualRefresh()
                for (step in 1..4) {
                    delay(750)
                    if (host.uiState.value.activeChat.isOpen) {
                        host.loadChatMessages()
                    } else {
                        refreshAreasAndMessages(targetArea = host.uiState.value.selectedArea)
                    }
                }
                host.loadContactsFromEngine()
                host.loadChatDialogs()
                host.loadSecretGroupsFromEngine()
                withContext(Dispatchers.Main) {
                    host.uiState.update { it.copy(statusMessage = "✓ Sync complete") }
                }
            } catch (e: Exception) {
                Log.e("NostrGoldED", "triggerManualRefresh error: ${e.message}")
                withContext(Dispatchers.Main) {
                    host.uiState.update { it.copy(statusMessage = "Sync error: ${e.message}") }
                }
            }
        }
    }

    override fun startConferenceStreamingPoller() {
        conferenceStreamingPollerJob?.cancel()
        conferenceStreamingPollerJob = host.scope.launch(Dispatchers.IO) {
            val delays = listOf(800L, 1200L, 1600L, 2500L, 3500L, 5000L)
            for (d in delays) {
                delay(d)
                if (!isActive) break
                val curArea = host.uiState.value.selectedArea
                val hasEchoAreas = host.uiState.value.areas.any { !it.name.equals("NETMAIL", ignoreCase = true) }
                if (curArea.isNotBlank() && !curArea.equals("NETMAIL", ignoreCase = true)) {
                    refreshAreasAndMessages(targetArea = curArea)
                } else if (!hasEchoAreas) {
                    refreshAreasAndMessages(forceSelectFirst = true)
                }
                host.loadContactsFromEngine()
            }
        }
    }

    override fun onNewMessage(area: String?, messageJSON: String?) {
        if (area.equals("AREAS_UPDATED", ignoreCase = true) || area.equals("MESSAGE_STATUS_UPDATED", ignoreCase = true)) {
            val isStatusUpdate = area.equals("MESSAGE_STATUS_UPDATED", ignoreCase = true)
            host.scope.launch(Dispatchers.IO) {
                val target = messageJSON?.trim()?.takeIf { it.isNotBlank() } ?: host.uiState.value.selectedArea.takeIf { it.isNotBlank() }
                refreshAreasAndMessages(targetArea = target)
                val chat = host.uiState.value.activeChat
                if (chat.isOpen) {
                    // Background sync notifications fire in bursts; never let them
                    // cancel an in-flight history load (that discarded the JNI result
                    // and left the header on "Loading..."). Status updates refresh
                    // delivery ticks; AREAS_UPDATED only matters for the open group.
                    val isOpenGroupArea = chat.chatType.equals("group", ignoreCase = true) &&
                        (target == null || target.equals(chat.target, ignoreCase = true))
                    if (isStatusUpdate || isOpenGroupArea) {
                        host.loadChatMessages(force = false)
                    }
                }
            }
            return
        }
        if (area.equals("DIRECTORY_UPDATED", ignoreCase = true)) {
            host.loadDirectoryFromEngine()
            return
        }
        if (area.equals("MAINTENANCE_LOCK", ignoreCase = true)) {
            val msg = messageJSON?.takeIf { it.isNotBlank() }
            host.uiState.update { it.copy(maintenanceMessage = msg) }
            return
        }

        val isNetmail = area.isNullOrBlank() || area.equals("NETMAIL", ignoreCase = true)
        val activeChat = host.uiState.value.activeChat
        val isChatOpen = activeChat.isOpen
        if (isChatOpen) {
            val isE2EChat = activeChat.chatType.equals("e2e", ignoreCase = true) || activeChat.chatType.equals("p2p", ignoreCase = true)
            val belongsToOpenChat = if (isE2EChat) isNetmail else area.equals(activeChat.target, ignoreCase = true)
            if (belongsToOpenChat) {
                // force = true for the same chat coalesces into a follow-up reload
                // instead of cancelling the running one (see ChatSubViewModel).
                host.loadChatMessages(force = true)
            }
        } else if (isNetmail && !messageJSON.isNullOrBlank()) {
            try {
                val obj = JSONObject(messageJSON)
                var from = obj.optString("from", "").trim()
                val fromPK = obj.optString("from_pk", "").trim()
                val body = host.cleanP2pMessageBody(obj.optString("body", ""))
                val isMe = obj.optBoolean("is_me", false)
                val msgTS = obj.optLong("ts", 0L)
                val nowSec = System.currentTimeMillis() / 1000L
                val isLiveMessage = (nowSec - msgTS) < 180L

                if (!isMe && isLiveMessage && (from.isNotBlank() || fromPK.isNotBlank())) {
                    if (from.isBlank() || from.length == 64 || from.startsWith("npub1")) {
                        val state = host.uiState.value
                        val contactMatch = state.contacts.find {
                            (fromPK.isNotBlank() && it.pubkey.equals(fromPK, ignoreCase = true)) ||
                                (it.nick.isNotBlank() && it.nick.equals(from, ignoreCase = true))
                        }?.nick?.takeIf { !it.matches(Regex("^[0-9a-fA-F]{64}$")) && !it.startsWith("npub1") }
                        if (!contactMatch.isNullOrBlank()) {
                            from = contactMatch
                        } else if (fromPK.length >= 8) {
                            from = fromPK.take(8)
                        }
                    }
                    val snippet = if (body.length > 120) body.take(117) + "..." else body
                    host.uiState.update { it.copy(statusMessage = "💬 New private message from <$from>!") }
                    host.showSystemNotification(
                        title = "✉️ Message from $from",
                        message = snippet.ifBlank { "New private message" },
                        fromNick = from,
                        fromPK = fromPK,
                        silent = host.uiState.value.activeCall.isActive || host.uiState.value.incomingCall.isIncoming
                    )
                }
            } catch (e: Exception) {
                Log.w("NostrGoldED", "onNewMessage notification parsing failed: ${e.message}")
            }
        }
        val now = System.currentTimeMillis()
        if (now - lastMessageRefreshTime > 1200L) {
            lastMessageRefreshTime = now
            host.scope.launch(Dispatchers.IO) {
                performMessageRefresh(isChatOpen, isNetmail)
            }
        } else {
            newMessageDebounceJob?.cancel()
            newMessageDebounceJob = host.scope.launch(Dispatchers.IO) {
                delay(500)
                lastMessageRefreshTime = System.currentTimeMillis()
                performMessageRefresh(isChatOpen, isNetmail)
            }
        }
    }

    private fun performMessageRefresh(isChatOpen: Boolean, isNetmail: Boolean) {
        if (isChatOpen) {
            host.loadChatMessages()
            host.loadChatDialogs()
        } else if (isNetmail) {
            host.loadChatDialogs()
        } else {
            val currentArea = host.uiState.value.selectedArea
            refreshAreasAndMessages(targetArea = currentArea.ifBlank { null })
        }
    }
}
