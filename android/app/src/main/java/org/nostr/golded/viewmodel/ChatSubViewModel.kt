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
import org.json.JSONArray
import org.json.JSONObject
import org.nostr.golded.audio.CyberSoundFX
import org.nostr.golded.service.NostrCoreForegroundService
import java.io.File

interface ChatActions {
    val chatState: StateFlow<ChatUiSlice>

    fun startChatPoller()
    fun cancelChatPollers()
    fun openP2pChat(peerNick: String, peerPK: String)
    fun openGroupChat(areaName: String = "")
    fun closeChat()
    fun loadChatMessages(force: Boolean = false)
    fun sendChatMessage(text: String, attachPath: String = "", allowDirect: Boolean = false)
    fun sendChatMessageWithReply(text: String, attachPath: String = "", replyTo: ReplyQuoteModel? = null, allowDirect: Boolean = false)
    fun stageForwardToDM(peerNick: String, peerPK: String, draft: PendingForwardDraft)
    fun clearPendingForward()
    fun forwardEchoMessageToDM(draft: PendingForwardDraft, commentary: String)
    fun prepareOutboundImageFile(srcPath: String): String?
    fun resetRatchetSession(peerPK: String)
    fun clearChatHistory(peerPK: String = "")
    fun clearAllChatHistory()
    fun loadChatDialogs()
    fun setPrivacyOptions(giftWrap: Boolean, burnOnRead: Boolean, ephemeral: Boolean)
    fun dismissIncomingDM()
    fun openIncomingDMInChat(fromNick: String, fromPK: String)
    fun openIncomingDMInReader(msgId: String)
    fun loadPrivacyOptions()
    fun onIncomingDM(dmJSON: String?)
    fun sendBurnImageDM(target: String, imagePath: String, ttlSeconds: Int, caption: String = "")
    suspend fun unblurBurnImageBytes(scopeName: String, targetOrGroupId: String, msgId: String): ByteArray?
    fun burnImageNow(scopeName: String, targetOrGroupId: String, msgId: String, burnId: String)
}

class ChatSubViewModel(private val host: ViewModelHost) : ChatActions {
    override val chatState: StateFlow<ChatUiSlice> = host.uiState.mapState(host.scope) { state ->
        ChatUiSlice(
            chatDialogs = state.chatDialogs,
            activeChat = state.activeChat,
            incomingDM = state.incomingDM,
            isGiftWrapEnabled = state.isGiftWrapEnabled,
            isBurnOnReadEnabled = state.isBurnOnReadEnabled,
            isEphemeralDmEnabled = state.isEphemeralDmEnabled
        )
    }

    private var chatPollerJob: Job? = null
    private var chatLoadJob: Job? = null
    // "<type>|<target>" of the chat the running chatLoadJob is loading.
    @Volatile private var chatLoadKey: String? = null
    // Set when a reload is requested for the same chat while a load is in flight;
    // the running job performs one more pass instead of being cancelled.
    @Volatile private var pendingChatReload = false

    override fun startChatPoller() {
        chatPollerJob?.cancel()
        chatPollerJob = host.scope.launch(Dispatchers.IO) {
            while (isActive && host.isAppInForeground) {
                delay(2000)
                if (host.uiState.value.activeChat.isOpen && host.isAppInForeground) {
                    loadChatMessages()
                } else {
                    break
                }
            }
        }
    }

    override fun cancelChatPollers() {
        chatPollerJob?.cancel()
        chatPollerJob = null
    }

    override fun openP2pChat(peerNick: String, peerPK: String) {
        val cleanNick = peerNick.replace(Regex("\\s*\\([0-9a-fA-F]+\\)$"), "").trim()
        var cleanPK = peerPK.trim().lowercase()

        if (cleanPK.length != 64) {
            val matchedDialog = host.uiState.value.chatDialogs.firstOrNull { d ->
                val dPK = d.peerPK.trim().lowercase()
                dPK.length == 64 && (
                    d.peerNick.equals(cleanNick, ignoreCase = true) ||
                        (cleanPK.isNotEmpty() && (dPK == cleanPK || dPK.startsWith(cleanPK) || d.peerNpub.equals(cleanPK, ignoreCase = true)))
                    )
            }
            if (matchedDialog != null) {
                cleanPK = matchedDialog.peerPK.trim().lowercase()
            } else {
                val matchedContact = host.uiState.value.contacts.firstOrNull { c ->
                    val cPK = c.pubkey.trim().lowercase()
                    cPK.length == 64 && (
                        c.nick.equals(cleanNick, ignoreCase = true) ||
                            (cleanPK.isNotEmpty() && (cPK == cleanPK || cPK.startsWith(cleanPK) || c.npub.equals(cleanPK, ignoreCase = true)))
                        )
                }
                if (matchedContact != null) {
                    cleanPK = matchedContact.pubkey.trim().lowercase()
                }
            }
        }

        val target = cleanPK.ifBlank { cleanNick }.ifBlank { peerNick.trim() }
        val displayTitle = if (cleanNick.isNotBlank() && !cleanNick.matches(Regex("^[0-9a-fA-F]{64}$")) && !cleanNick.startsWith("npub1")) {
            cleanNick
        } else if (cleanPK.length >= 8) {
            cleanPK.take(8)
        } else {
            "Peer"
        }

        host.uiState.update {
            it.copy(
                searchQuery = "",
                isSearchOpen = false,
                activeChat = ActiveChatState(
                    isOpen = true,
                    chatType = "e2e",
                    target = target,
                    title = displayTitle,
                    subtitle = "Loading...",
                    peerStatus = "OFFLINE",
                    messages = emptyList()
                )
            )
        }
        loadChatMessages(force = true)
        startChatPoller()
    }

    override fun openGroupChat(areaName: String) {
        val targetArea = areaName.ifBlank { host.uiState.value.selectedArea }
        host.uiState.update {
            it.copy(
                searchQuery = "",
                isSearchOpen = false,
                activeChat = ActiveChatState(
                    isOpen = true,
                    chatType = "group",
                    target = targetArea,
                    title = "⚡ $targetArea",
                    subtitle = "👥 Conference chat",
                    peerStatus = "ONLINE",
                    messages = emptyList()
                )
            )
        }
        loadChatMessages(force = true)
        startChatPoller()
    }

    override fun closeChat() {
        chatPollerJob?.cancel()
        chatPollerJob = null
        chatLoadJob?.cancel()
        chatLoadJob = null
        host.uiState.update {
            it.copy(
                activeChat = ActiveChatState(isOpen = false),
                searchQuery = "",
                isSearchOpen = false
            )
        }
        host.scope.launch(Dispatchers.IO) {
            try { host.engine?.closeActiveChatPeer() } catch (_: Exception) {}
            loadChatDialogs()
        }
    }

    override fun loadChatMessages(force: Boolean) {
        val currentChat = host.uiState.value.activeChat
        if (!currentChat.isOpen || currentChat.target.isBlank()) return

        val key = chatKey(currentChat)
        if (chatLoadJob?.isActive == true) {
            if (key == chatLoadKey) {
                // Same chat already loading: the blocking JNI call cannot be
                // interrupted, and cancelling the coroutine only throws its result
                // away. Ask the running job for one more pass instead.
                if (force) pendingChatReload = true
                return
            }
            // Different chat (target switched): the old result is irrelevant.
            chatLoadJob?.cancel()
        }
        pendingChatReload = false
        chatLoadKey = key
        chatLoadJob = host.scope.launch(Dispatchers.IO) {
            do {
                pendingChatReload = false
                val snapshot = host.uiState.value.activeChat
                if (!snapshot.isOpen || snapshot.target.isBlank()) break
                chatLoadKey = chatKey(snapshot)
                loadChatOnce(snapshot)
            } while (pendingChatReload && isActive)
        }
    }

    private fun chatKey(chat: ActiveChatState): String =
        "${chat.chatType.lowercase()}|${chat.target.trim().lowercase()}"

    private suspend fun clearLoadingSubtitle(fallback: String) {
        withContext(Dispatchers.Main) {
            host.uiState.update { state ->
                if (!state.activeChat.isOpen || state.activeChat.subtitle != "Loading...") state
                else state.copy(activeChat = state.activeChat.copy(subtitle = fallback.ifBlank { "Offline" }))
            }
        }
    }

    private suspend fun loadChatOnce(currentChat: ActiveChatState) {
            try {
                val eng = host.requireOrGetEngine()
                if (eng == null) {
                    clearLoadingSubtitle("Offline")
                    return
                }
                val jsonStr = eng.getChatHistoryJSON(currentChat.chatType, currentChat.target).trim()
                if (jsonStr.isBlank()) {
                    clearLoadingSubtitle("Offline")
                    return
                }

                if (!jsonStr.startsWith("{")) {
                    clearLoadingSubtitle("Offline")
                    return
                }
                val obj = JSONObject(jsonStr)
                if (!obj.optBoolean("ok", true)) {
                    val errMsg = obj.optString("error", "")
                    withContext(Dispatchers.Main) {
                        host.uiState.update { state ->
                            if (!state.activeChat.isOpen) return@update state
                            if (state.activeChat.subtitle == "Loading...") {
                                state.copy(
                                    activeChat = state.activeChat.copy(
                                        subtitle = if (errMsg.isNotBlank()) errMsg else "Offline"
                                    )
                                )
                            } else {
                                state
                            }
                        }
                    }
                    return
                }

                val resTargetPK = obj.optString("target_pk", "").trim().lowercase()
                val resTargetNick = obj.optString("target_nick", "").trim()
                val resTitle = obj.optString("title", "").trim()
                val resSubtitle = obj.optString("subtitle", "").trim()
                val resPeerOnline = obj.optString("peer_online", "").trim()
                val jsonArr = obj.optJSONArray("messages") ?: JSONArray()

                val blockedPks = host.uiState.value.blockedUsers.map { it.pubkey.lowercase() }.toSet()
                val list = ArrayList<ChatItemModel>(jsonArr.length())
                for (i in 0 until jsonArr.length()) {
                    val m = jsonArr.getJSONObject(i)
                    val id = m.optString("id", "$i")
                    val from = m.optString("from", "")
                    val fromPK = m.optString("from_pk", "")
                    if (fromPK.isNotBlank() && blockedPks.contains(fromPK.lowercase())) {
                        continue
                    }
                    val to = m.optString("to", "")
                    val body = host.cleanP2pMessageBody(m.optString("body", ""))
                    val fTime = m.optString("formatted_time", "")
                    val fDate = m.optString("formatted_date", "")
                    val ts = m.optLong("ts", 0L)
                    val isMe = m.optBoolean("is_me", false) || m.optBoolean("is_mine", false)
                    val isE2E = m.optBoolean("is_e2e", false)
                    val secBadge = m.optString("security_badge", "")
                    val hasAtt = m.optBoolean("has_attachment", false)
                    val attName = if (m.has("attachment_name") && !m.isNull("attachment_name")) m.optString("attachment_name") else null
                    val attSize = if (m.has("attachment_size") && !m.isNull("attachment_size")) m.optString("attachment_size") else null
                    val attPath = if (m.has("attachment_path") && !m.isNull("attachment_path")) m.optString("attachment_path") else null
                    var imgUrl = if (m.has("image_url") && !m.isNull("image_url")) m.optString("image_url") else null
                    if (imgUrl.isNullOrBlank() && !attPath.isNullOrBlank()) {
                        val isImg = org.nostr.golded.util.ImageUtils.isImageAttachment(attName, attPath)
                        if (isImg && File(attPath).let { it.exists() && it.isFile && it.length() > 0 }) {
                            imgUrl = attPath
                        }
                    }
                    val status = m.optString("status", "sent")
                    val canDel = m.optBoolean("can_delete", false)
                    val replyObj = m.optJSONObject("reply_to")
                    val replyTo = if (replyObj != null && replyObj.optString("mid").isNotBlank()) {
                        ReplyQuoteModel(
                            mid = replyObj.optString("mid"),
                            nick = replyObj.optString("nick"),
                            snippet = replyObj.optString("snippet"),
                            isPartial = replyObj.optBoolean("partial", false),
                            mismatch = replyObj.optBoolean("mismatch", false)
                        )
                    } else null
                    val fwdObj = m.optJSONObject("forward_meta")
                    val fwdMeta = if (fwdObj != null && (fwdObj.optString("area").isNotBlank() || fwdObj.optString("event_id").isNotBlank())) {
                        ForwardMetaModel(
                            area = fwdObj.optString("area"),
                            author = fwdObj.optString("author"),
                            eventId = fwdObj.optString("event_id"),
                            subject = fwdObj.optString("subject"),
                            excerpt = fwdObj.optString("excerpt"),
                            attachment = fwdObj.optString("attachment"),
                            commentary = fwdObj.optString("commentary")
                        )
                    } else null

                    val burnObj = m.optJSONObject("burn_media")
                    val burnMedia = if (burnObj != null && burnObj.optString("burn_id").isNotBlank()) {
                        BurnMediaModel(
                            burnId = burnObj.optString("burn_id"),
                            ttlSeconds = burnObj.optInt("ttl_seconds", 10).coerceIn(1, 300),
                            mimeType = burnObj.optString("mime_type", "image/jpeg"),
                            thumbBlurB64 = burnObj.optString("thumb_blur_b64", ""),
                            burned = burnObj.optBoolean("burned", false),
                            burnedAt = burnObj.optLong("burned_at", 0L)
                        )
                    } else null

                    list.add(
                        ChatItemModel(
                            id = id,
                            from = if (isMe) "You" else from.ifBlank { resTargetNick.ifBlank { "Peer" } },
                            fromPK = fromPK,
                            to = to,
                            body = body,
                            formattedTime = fTime,
                            formattedDate = fDate,
                            ts = ts,
                            isMe = isMe,
                            isE2E = isE2E,
                            securityBadge = secBadge,
                            hasAttachment = hasAtt,
                            attachmentName = attName,
                            attachmentSize = attSize,
                            attachmentPath = attPath,
                            imageUrl = imgUrl,
                            status = status,
                            canDelete = canDel,
                            replyTo = replyTo,
                            forwardMeta = fwdMeta,
                            burnMedia = burnMedia
                        )
                    )
                }

                withContext(Dispatchers.Main) {
                    host.uiState.update { state ->
                        if (!state.activeChat.isOpen) return@update state
                        val matchesTarget = state.activeChat.target.equals(currentChat.target, ignoreCase = true) ||
                            (resTargetPK.isNotBlank() && state.activeChat.target.equals(resTargetPK, ignoreCase = true)) ||
                            (resTargetNick.isNotBlank() && state.activeChat.target.equals(resTargetNick, ignoreCase = true)) ||
                            state.activeChat.title.equals(currentChat.title, ignoreCase = true)
                        if (!matchesTarget) return@update state

                        val newTarget = if (resTargetPK.isNotBlank() && state.activeChat.chatType == "e2e") resTargetPK else state.activeChat.target
                        val newTitle = if (resTargetNick.isNotBlank() && !resTargetNick.matches(Regex("^[0-9a-fA-F]{64}$")) && !resTargetNick.startsWith("npub1")) {
                            resTargetNick
                        } else if (resTitle.isNotBlank()) {
                            resTitle.removePrefix("🔒 Private E2E chat: <").removePrefix("🔒 <").removeSuffix(">")
                        } else {
                            state.activeChat.title
                        }
                        val newSubtitle = when {
                            resSubtitle.isNotBlank() -> resSubtitle
                            state.activeChat.subtitle == "Loading..." -> "Offline"
                            else -> state.activeChat.subtitle
                        }
                        val newPeerStatus = if (resPeerOnline.isNotBlank()) resPeerOnline else state.activeChat.peerStatus

                        val finalMessages = if (list.isEmpty() && state.activeChat.messages.isNotEmpty() &&
                            state.activeChat.target.equals(currentChat.target, ignoreCase = true)) {
                            state.activeChat.messages
                        } else {
                            list
                        }

                        if (state.activeChat.target == newTarget &&
                            state.activeChat.title == newTitle &&
                            state.activeChat.subtitle == newSubtitle &&
                            state.activeChat.peerStatus == newPeerStatus &&
                            state.activeChat.messages == finalMessages) {
                            return@update state
                        }

                        state.copy(
                            activeChat = state.activeChat.copy(
                                target = newTarget,
                                title = newTitle,
                                subtitle = newSubtitle,
                                peerStatus = newPeerStatus,
                                messages = finalMessages
                            )
                        )
                    }
                }
            } catch (e: kotlinx.coroutines.CancellationException) {
                throw e
            } catch (e: Exception) {
                Log.w("NostrGoldED", "Error loading chat messages: ${e.message}")
                try { clearLoadingSubtitle("Offline") } catch (_: Exception) {}
            }
    }

    override fun sendChatMessage(text: String, attachPath: String, allowDirect: Boolean) {
        val currentChat = host.uiState.value.activeChat
        if (!currentChat.isOpen || currentChat.target.isBlank()) return
        val cleanText = text.trim()
        if (cleanText.isBlank() && attachPath.isBlank()) return

        val eng = host.engine ?: return
        if (!host.requireOrbotOrAllowSend()) return
        val hasAttach = attachPath.isNotBlank()
        val isLocalImage = hasAttach && (org.nostr.golded.util.ImageUtils.isImageAttachment(File(attachPath.trim()).name, null) ||
            File(attachPath.trim()).let { it.exists() && it.length() in 1..24576 })

        val isTorAvailable = host.uiState.value.isTorRunning || host.uiState.value.isTorConnected || (try { eng.isTorAvailable() } catch (_: Exception) { false })
        if (hasAttach && !isLocalImage && !allowDirect && !isTorAvailable) {
            host.uiState.update {
                it.copy(
                    torConfirmRequired = true,
                    pendingUploadTarget = currentChat.target,
                    pendingUploadSubject = "",
                    pendingUploadBody = cleanText,
                    pendingUploadIsPrivate = currentChat.chatType.equals("e2e", ignoreCase = true) || currentChat.chatType.equals("p2p", ignoreCase = true),
                    pendingUploadAttachPath = attachPath.trim(),
                    pendingUploadReplyId = "",
                    pendingUploadChatType = currentChat.chatType
                )
            }
            return
        }

        if (hasAttach && isTorAvailable && !eng.isTorEnabled()) {
            try { eng.setTorEnabled(true) } catch (_: Exception) {}
        }

        if (hasAttach) {
            NostrCoreForegroundService.instance?.acquireTransferLocks()
        }
        if (allowDirect && host.uiState.value.privacyMode != "secret") {
            eng.setAllowDirectFallback(true)
        }

        val fileName = if (hasAttach) File(attachPath.trim()).name else ""
        if (hasAttach) {
            CyberSoundFX.playSent()
            host.uiState.update { it.copy(uploadingFileName = fileName, statusMessage = "🚀 File is being sent in background (status in P2P Files)") }
            host.loadFileTransfers()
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
                eng.sendChatMessage(currentChat.chatType, currentChat.target, cleanText, attachPath.trim())
                if (!hasAttach) {
                    CyberSoundFX.playSent()
                }
                withContext(Dispatchers.Main) {
                    host.uiState.update { it.copy(uploadingFileName = "", statusMessage = "Message sent") }
                }
                host.loadFileTransfers()
                loadChatMessages(force = true)
                loadChatDialogs()
                host.loadContactsFromEngine()
                host.refreshAreasAndMessages(targetArea = host.uiState.value.selectedArea)
            } catch (e: Exception) {
                Log.e("NostrGoldED", "Send chat message failed: ${e.message}")
                withContext(Dispatchers.Main) {
                    host.uiState.update { it.copy(uploadingFileName = "", errorMessage = "Send error: ${e.message ?: "no connection"}") }
                }
                host.loadFileTransfers()
            } finally {
                pollerJob?.cancel()
                host.loadFileTransfers()
            }
        }
    }

    override fun sendChatMessageWithReply(text: String, attachPath: String, replyTo: ReplyQuoteModel?, allowDirect: Boolean) {
        if (replyTo == null) {
            sendChatMessage(text, attachPath, allowDirect)
            return
        }
        val eng = host.engine ?: return
        val currentChat = host.uiState.value.activeChat
        if (!currentChat.isOpen) return
        val cleanText = text.trim()
        if (cleanText.isEmpty() && attachPath.isBlank()) return
        if (!allowDirect && !host.requireOrbotOrAllowSend()) return
        host.scope.launch(Dispatchers.IO) {
            try {
                eng.sendChatMessageWithReply(
                    currentChat.chatType,
                    currentChat.target,
                    cleanText,
                    attachPath.trim(),
                    replyTo.mid,
                    replyTo.nick,
                    replyTo.snippet,
                    replyTo.isPartial
                )
                CyberSoundFX.playSent()
                loadChatMessages(force = true)
                loadChatDialogs()
            } catch (e: Exception) {
                Log.e("NostrGoldED", "Send reply failed: ${e.message}")
                withContext(Dispatchers.Main) {
                    host.uiState.update { it.copy(errorMessage = "Send error: ${e.message ?: "no connection"}") }
                }
            }
        }
    }

    override fun stageForwardToDM(peerNick: String, peerPK: String, draft: PendingForwardDraft) {
        openP2pChat(peerNick, peerPK)
        host.uiState.update { state ->
            state.copy(activeChat = state.activeChat.copy(pendingForward = draft))
        }
    }

    override fun clearPendingForward() {
        host.uiState.update { state ->
            state.copy(activeChat = state.activeChat.copy(pendingForward = null))
        }
    }

    override fun forwardEchoMessageToDM(draft: PendingForwardDraft, commentary: String) {
        val eng = host.engine ?: return
        val currentChat = host.uiState.value.activeChat
        if (!currentChat.isOpen) return
        if (!host.requireOrbotOrAllowSend()) return
        clearPendingForward()
        host.scope.launch(Dispatchers.IO) {
            try {
                eng.forwardEchoMessageToDM(
                    currentChat.target,
                    draft.area,
                    draft.eventId,
                    draft.author,
                    draft.subject,
                    draft.body,
                    commentary.trim(),
                    draft.attachRef
                )
                CyberSoundFX.playSent()
                loadChatMessages(force = true)
                loadChatDialogs()
            } catch (e: Exception) {
                Log.e("NostrGoldED", "Forward to DM failed: ${e.message}")
                withContext(Dispatchers.Main) {
                    host.uiState.update { it.copy(errorMessage = "Forward error: ${e.message ?: "no connection"}") }
                }
            }
        }
    }

    override fun prepareOutboundImageFile(srcPath: String): String? {
        val eng = host.engine ?: return srcPath
        return try {
            val resJSON = eng.prepareOutboundImageFile(srcPath)
            val obj = JSONObject(resJSON)
            if (obj.optBoolean("ok", false)) {
                obj.optString("path").takeIf { it.isNotBlank() }
            } else {
                null
            }
        } catch (_: Throwable) {
            srcPath
        }
    }

    override fun resetRatchetSession(peerPK: String) {
        if (peerPK.isBlank()) return
        host.scope.launch(Dispatchers.IO) {
            try {
                host.engine?.resetRatchetSession(peerPK)
                withContext(Dispatchers.Main) {
                    host.uiState.update { it.copy(statusMessage = "🔄 E2E encryption session reset") }
                }
                delay(300)
                loadChatMessages(force = true)
            } catch (e: Exception) {
                Log.e("NostrGoldED", "resetRatchetSession failed: ${e.message}")
            }
        }
    }

    override fun clearChatHistory(peerPK: String) {
        val target = peerPK.ifBlank { host.uiState.value.activeChat.target }
        if (target.isBlank()) return
        host.scope.launch(Dispatchers.IO) {
            try {
                host.engine?.deleteChatHistory(target)
                withContext(Dispatchers.Main) {
                    host.uiState.update { it.copy(statusMessage = "🗑️ Chat history cleared") }
                }
                loadChatMessages(force = true)
                loadChatDialogs()
            } catch (e: Exception) {
                Log.e("NostrGoldED", "Error clearing chat history: ${e.message}")
            }
        }
    }

    override fun clearAllChatHistory() {
        host.scope.launch(Dispatchers.IO) {
            try {
                host.engine?.clearAllChatHistory()
                withContext(Dispatchers.Main) {
                    host.uiState.update { it.copy(statusMessage = "🗑️ All chat history cleared") }
                }
                loadChatMessages()
                loadChatDialogs()
            } catch (e: Exception) {
                Log.e("NostrGoldED", "Error clearing all chat history: ${e.message}")
            }
        }
    }

    override fun loadChatDialogs() {
        val eng = host.engine ?: return
        host.scope.launch(Dispatchers.IO) {
            try {
                val jsonStr = eng.getChatDialogsJSON()
                if (jsonStr.isBlank() || jsonStr == "null" || jsonStr == "[]") {
                    host.uiState.update { if (it.chatDialogs.isEmpty()) it else it.copy(chatDialogs = emptyList()) }
                    return@launch
                }
                val trimmed = jsonStr.trim()
                val jsonArr = if (trimmed.startsWith("[")) {
                    JSONArray(trimmed)
                } else if (trimmed.startsWith("{")) {
                    JSONObject(trimmed).optJSONArray("dialogs") ?: JSONArray()
                } else {
                    JSONArray()
                }
                val list = mutableListOf<ChatDialogModel>()
                for (i in 0 until jsonArr.length()) {
                    val obj = jsonArr.getJSONObject(i)
                    val pk = obj.optString("peer_pk", "")
                    val rawNick = obj.optString("peer_nick", "")
                    val nick = if (rawNick.isNotBlank()) rawNick else "Peer"
                    val lastMsg = host.cleanP2pMessageBody(obj.optString("last_message", ""))
                    val lastTime = obj.optString("last_message_time", "")
                    val ts = obj.optLong("ts", 0L)
                    val unread = obj.optInt("unread_count", 0)
                    val status = obj.optString("status", "OFFLINE")
                    val npub = obj.optString("peer_npub", "")

                    if ((pk.isNotBlank() || nick.isNotBlank()) &&
                        !nick.equals("anonymous", ignoreCase = true) &&
                        !nick.equals("anon", ignoreCase = true) &&
                        !pk.equals("9212842070fcd2d2e12c4fdd648b0f968ea6c892c15d3857737a68ab03a9f1d1", ignoreCase = true)) {
                        list.add(ChatDialogModel(pk, nick, lastMsg, lastTime, ts, unread, status, npub))
                    }
                }
                host.uiState.update { if (it.chatDialogs == list) it else it.copy(chatDialogs = list) }
            } catch (e: Exception) {
                Log.w("NostrGoldED", "Error loading chat dialogs: ${e.message}")
            }
        }
    }

    override fun setPrivacyOptions(giftWrap: Boolean, burnOnRead: Boolean, ephemeral: Boolean) {
        val finalBurn = if (ephemeral) false else burnOnRead
        val finalEph = if (finalBurn) false else ephemeral
        host.scope.launch(Dispatchers.IO) {
            val eng = host.engine ?: return@launch
            try {
                eng.setPrivacyOptions(giftWrap, finalBurn, finalEph)
                host.uiState.update {
                    it.copy(
                        isGiftWrapEnabled = giftWrap,
                        isBurnOnReadEnabled = finalBurn,
                        isEphemeralDmEnabled = finalEph
                    )
                }
            } catch (e: Exception) {
                Log.e("NostrGoldED", "Set privacy options error: ${e.message}")
            }
        }
    }

    override fun dismissIncomingDM() {
        host.scope.launch(Dispatchers.IO) {
            try {
                host.engine?.clearIncomingDMNotification()
            } catch (e: Exception) {
                Log.w("NostrGoldED", "Clear DM notification error: ${e.message}")
            }
            host.uiState.update { it.copy(incomingDM = IncomingDMState(isIncoming = false)) }
        }
    }

    override fun openIncomingDMInChat(fromNick: String, fromPK: String) {
        dismissIncomingDM()
        openP2pChat(fromNick, fromPK)
    }

    override fun openIncomingDMInReader(msgId: String) {
        dismissIncomingDM()
        host.selectArea("NETMAIL")
        host.scope.launch(Dispatchers.IO) {
            delay(150)
            val msg = host.uiState.value.messages.firstOrNull { it.id == msgId }
            if (msg != null) {
                host.uiState.update { it.copy(selectedMessage = msg) }
            }
        }
    }

    override fun loadPrivacyOptions() {
        val eng = host.engine ?: return
        host.scope.launch(Dispatchers.IO) {
            try {
                val jsonStr = eng.getPrivacyOptionsJSON()
                val obj = JSONObject(jsonStr)
                val giftWrap = obj.optBoolean("gift_wrap", true)
                val burnOnRead = obj.optBoolean("burn_on_read", false)
                val ephemeral = if (obj.has("ephemeral")) obj.optBoolean("ephemeral", false) else obj.optBoolean("ephemeral_p2p", false)
                val polStr = try { eng.profileSecurityPolicyJSON } catch (_: Throwable) { "" }
                var pMode = host.uiState.value.privacyMode
                var lockMode = "none"
                var autoLock = -1
                var cover = true
                var secConfigured = true
                if (!polStr.isNullOrBlank() && polStr != "{}") {
                    try {
                        val polObj = JSONObject(polStr)
                        pMode = polObj.optString("privacy_mode", pMode)
                        lockMode = polObj.optString("lock_mode", "none")
                        autoLock = polObj.optInt("auto_lock_timeout_sec", -1)
                        cover = polObj.optBoolean("cover_traffic_enabled", true)
                        secConfigured = polObj.optBoolean("security_configured", false)
                    } catch (_: Throwable) {}
                }
                host.uiState.update { cur ->
                    val activeProf = cur.currentProfileName.orEmpty().ifBlank { cur.currentProfile.orEmpty() }
                    val shouldPromptSetup = !secConfigured && activeProf.isNotBlank() && cur.pendingSecuritySetupProfile.isBlank()
                    cur.copy(
                        isGiftWrapEnabled = giftWrap,
                        isBurnOnReadEnabled = burnOnRead,
                        isEphemeralDmEnabled = ephemeral,
                        privacyMode = pMode,
                        profileLockMode = lockMode,
                        profileAutoLockTimeoutSec = autoLock,
                        profileCoverTrafficEnabled = cover,
                        pendingSecuritySetupProfile = if (shouldPromptSetup) activeProf else cur.pendingSecuritySetupProfile,
                        pendingSecuritySetupNetName = if (shouldPromptSetup) cur.currentNetworkName.orEmpty() else cur.pendingSecuritySetupNetName,
                        pendingSecuritySetupNetKey = if (shouldPromptSetup) cur.currentNetworkKey.orEmpty() else cur.pendingSecuritySetupNetKey
                    )
                }
            } catch (e: Exception) {
                Log.w("NostrGoldED", "Error loading privacy options: ${e.message}")
            }
        }
    }

    override fun onIncomingDM(dmJSON: String?) {
        if (dmJSON.isNullOrBlank() || dmJSON == "{}") return
        host.scope.launch(Dispatchers.Main) {
            try {
                val obj = JSONObject(dmJSON)
                val id = obj.optString("id", "")
                val fromNick = obj.optString("from_nick", "").ifBlank { "Peer" }
                val fromPK = obj.optString("from_pk", "")
                val subject = obj.optString("subject", "").ifBlank { "Private message (E2E)" }
                val rawBody = obj.optString("body", "")
                val body = host.cleanP2pMessageBody(rawBody)
                val rawSnippet = obj.optString("snippet", "").ifBlank { body.take(120) }
                val snippet = host.cleanP2pMessageBody(rawSnippet)
                val dateStr = obj.optString("date_str", "")
                val ts = obj.optLong("ts", 0L)
                val isLive = obj.optBoolean("is_live", true)
                val msgType = obj.optString("type", "")

                if (body.contains("VOICE_CALL_") || subject.contains("Voice Call") || msgType.contains("VOICE_CALL")) {
                    return@launch
                }

                if (!isLive) {
                    loadChatDialogs()
                    if (host.uiState.value.activeChat.isOpen) {
                        loadChatMessages()
                    }
                    return@launch
                }

                val isCallActive = host.uiState.value.activeCall.isActive || host.uiState.value.incomingCall.isIncoming
                val isChatWithSenderOpen = host.uiState.value.activeChat.isOpen &&
                    host.uiState.value.activeChat.chatType == "e2e" &&
                    (host.uiState.value.activeChat.target.equals(fromPK, ignoreCase = true) ||
                        host.uiState.value.activeChat.title.equals(fromNick, ignoreCase = true))

                if (!isCallActive && !isChatWithSenderOpen) {
                    host.uiState.update {
                        it.copy(
                            incomingDM = IncomingDMState(
                                isIncoming = true,
                                id = id,
                                fromNick = fromNick,
                                fromPK = fromPK,
                                subject = subject,
                                body = body,
                                snippet = snippet,
                                dateStr = dateStr,
                                ts = ts,
                                isLive = isLive
                            )
                        )
                    }
                }

                loadChatDialogs()
                loadChatMessages()

                host.showSystemNotification(
                    title = "✉️ Message from $fromNick",
                    message = if (snippet.isNotBlank()) snippet else subject,
                    fromNick = fromNick,
                    fromPK = fromPK,
                    silent = isCallActive
                )
            } catch (e: Exception) {
                Log.e("NostrGoldED", "Error handling onIncomingDM: ${e.message}")
            }
        }
    }

    override fun sendBurnImageDM(target: String, imagePath: String, ttlSeconds: Int, caption: String) {
        val eng = host.engine ?: return
        if (!host.requireOrbotOrAllowSend()) return
        host.scope.launch(Dispatchers.IO) {
            try {
                val resStr = eng.sendBurnImageDM(target, imagePath, ttlSeconds.toLong())
                val obj = JSONObject(resStr)
                if (!obj.optBoolean("ok", false)) {
                    val err = obj.optString("error", "Failed to send burn photo")
                    withContext(Dispatchers.Main) {
                        host.uiState.update { it.copy(errorMessage = err) }
                    }
                    return@launch
                }
                if (caption.isNotBlank()) {
                    eng.sendChatMessage("e2e", target, caption, "")
                }
                CyberSoundFX.playSent()
                loadChatMessages(force = true)
                loadChatDialogs()
            } catch (e: Exception) {
                Log.e("NostrGoldED", "Error sending burn image DM: ${e.message}")
                withContext(Dispatchers.Main) {
                    host.uiState.update { it.copy(errorMessage = "Burn send error: ${e.message}") }
                }
            }
        }
    }

    override suspend fun unblurBurnImageBytes(scopeName: String, targetOrGroupId: String, msgId: String): ByteArray? {
        val eng = host.engine ?: return null
        return withContext(Dispatchers.IO) {
            try {
                eng.unblurBurnImageBytes(scopeName, targetOrGroupId, msgId)
            } catch (e: Exception) {
                Log.e("NostrGoldED", "Unblur failed: ${e.message}")
                null
            }
        }
    }

    override fun burnImageNow(scopeName: String, targetOrGroupId: String, msgId: String, burnId: String) {
        val eng = host.engine ?: return
        // Immediately hide from recipient UI state without waiting for reload
        host.uiState.update { state ->
            if (scopeName == "sg" || scopeName == "secret_group") {
                state.copy(secretGroupMessages = state.secretGroupMessages.filterNot { it.id == msgId && !it.isSelf })
            } else {
                state.copy(
                    activeChat = state.activeChat.copy(
                        messages = state.activeChat.messages.filterNot { it.id == msgId && !it.isMe }
                    )
                )
            }
        }
        host.scope.launch(Dispatchers.IO) {
            try {
                eng.burnImageNow(scopeName, targetOrGroupId, msgId, burnId)
                if (scopeName == "dm") {
                    loadChatMessages(force = true)
                }
            } catch (e: Exception) {
                Log.e("NostrGoldED", "burnImageNow error: ${e.message}")
            }
        }
    }
}
