package org.nostr.golded.viewmodel

import android.util.Log
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.update
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import org.json.JSONArray
import org.json.JSONObject
import org.nostr.golded.audio.AndroidAudioEngine

interface SecretGroupsActions : mobile.SecretGroupEventListener {
    val secretGroupsState: StateFlow<SecretGroupsUiSlice>

    fun loadSecretGroupsFromEngine()
    fun createSecretGroup(title: String)
    fun inviteToSecretGroup(groupId: String, recipientPk: String)
    fun leaveSecretGroup(groupId: String)
    fun forceLeaveSecretGroup(groupId: String)
    fun upgradeSecretGroupToV2(groupId: String)
    fun enableSecretGroupEnvSig(groupId: String)
    fun promoteSecretGroupAdmin(groupId: String, memberPk: String)
    fun demoteSecretGroupAdmin(groupId: String, memberPk: String)
    fun removeSecretGroupMember(groupId: String, memberPk: String)
    fun selectSecretGroup(groupId: String)
    fun backFromSecretGroup()
    fun sendSecretGroupMessage(groupId: String, text: String)
    fun sendSecretGroupMessageWithReply(groupId: String, text: String, replyTo: ReplyQuoteModel?)
    fun sendSecretGroupFile(groupId: String, filePath: String)
    fun sendSecretGroupBurnImage(groupId: String, imagePath: String, ttlSeconds: Int, caption: String = "")
    fun downloadSecretGroupFile(groupId: String, streamId: String)
    fun joinSecretGroupVoice(groupId: String, forceCodec2: Boolean = false)
    fun toggleSecretGroupForcedCodec()
    fun toggleSecretGroupVoiceSpeakerphone()
    fun leaveSecretGroupVoice()
    fun toggleSecretGroupVoiceMute()
    fun setSecretGroupVoicePTT(active: Boolean)
    fun cycleSecretGroupVoiceScrambler()
}

class SecretGroupsSubViewModel(private val host: ViewModelHost) : SecretGroupsActions {
    override val secretGroupsState: StateFlow<SecretGroupsUiSlice> = host.uiState.mapState(host.scope) { state ->
        SecretGroupsUiSlice(
            secretGroups = state.secretGroups,
            selectedSecretGroupId = state.selectedSecretGroupId,
            secretGroupMessages = state.secretGroupMessages,
            secretGroupVoiceState = state.secretGroupVoiceState,
            isSecretGroupVoiceMuted = state.isSecretGroupVoiceMuted
        )
    }

    private fun parseSecretGroupAttachment(attObj: JSONObject?, fallbackPath: String? = null): SecretGroupFileAttachment? {
        if (attObj == null) return null
        return SecretGroupFileAttachment(
            streamId = attObj.optString("stream_id"),
            fileName = attObj.optString("file_name"),
            fileSize = attObj.optLong("file_size"),
            sha256 = attObj.optString("sha256"),
            streamKeyHex = attObj.optString("stream_key_hex"),
            localPath = attObj.optString("local_path").takeIf { it.isNotBlank() } ?: fallbackPath,
            thumbB64 = attObj.optString("thumb_b64").takeIf { it.isNotBlank() }
        )
    }

    private fun parseSecretGroupMessage(obj: JSONObject, fallbackGroupId: String = ""): SecretGroupMessageModel {
        val replyObj = obj.optJSONObject("reply_to")
        val replyTo = if (replyObj != null && replyObj.optString("mid").isNotBlank()) {
            ReplyQuoteModel(
                mid = replyObj.optString("mid"),
                nick = replyObj.optString("nick"),
                snippet = replyObj.optString("snippet"),
                isPartial = replyObj.optBoolean("partial", false),
                mismatch = replyObj.optBoolean("mismatch", false)
            )
        } else null
        val burnObj = obj.optJSONObject("burn_media")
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
        return SecretGroupMessageModel(
            id = obj.optString("id"),
            groupId = obj.optString("group_id", fallbackGroupId),
            senderPk = obj.optString("sender_pk"),
            senderNick = obj.optString("sender_nick"),
            text = obj.optString("text"),
            timestamp = obj.optLong("timestamp"),
            isSelf = obj.optBoolean("is_self"),
            attachment = parseSecretGroupAttachment(obj.optJSONObject("attachment")),
            canOpenChat = obj.optBoolean("can_open_chat", false),
            replyTo = replyTo,
            burnMedia = burnMedia
        )
    }

    override fun onSecretGroupsUpdated() {
        host.scope.launch(Dispatchers.IO) {
            loadSecretGroupsFromEngine()
            val curGid = host.uiState.value.selectedSecretGroupId
            if (curGid != null) {
                selectSecretGroup(curGid)
            }
        }
    }

    override fun onSecretGroupMessage(messageJSON: String?) {
        if (messageJSON.isNullOrBlank()) return
        host.scope.launch(Dispatchers.IO) {
            try {
                val obj = JSONObject(messageJSON)
                val msg = parseSecretGroupMessage(obj)
                val gid = msg.groupId

                host.uiState.update { state ->
                    val updatedMsgs = if (state.selectedSecretGroupId == gid) {
                        if (state.secretGroupMessages.any { it.id == msg.id }) {
                            state.secretGroupMessages
                        } else {
                            state.secretGroupMessages + msg
                        }
                    } else {
                        state.secretGroupMessages
                    }
                    state.copy(secretGroupMessages = updatedMsgs)
                }
                loadSecretGroupsFromEngine()

                if (!msg.isSelf) {
                    val groupTitle = host.uiState.value.secretGroups.firstOrNull { it.id == gid }?.title ?: "Secret group"
                    host.showSystemNotification(
                        title = "🔒 $groupTitle",
                        message = "${msg.senderNick}: ${msg.text}",
                        fromNick = msg.senderNick,
                        fromPK = msg.senderPk,
                        silent = false
                    )
                }
            } catch (e: Throwable) {
                Log.e("NostrGoldED", "Error parsing secret group message: ${e.message}")
            }
        }
    }

    override fun onSecretGroupVoiceState(voiceStateJSON: String?) {
        if (voiceStateJSON.isNullOrBlank()) return
        host.scope.launch(Dispatchers.IO) {
            try {
                val obj = JSONObject(voiceStateJSON)
                val speakersArr = obj.optJSONArray("speakers") ?: JSONArray()
                val spkList = mutableListOf<SecretGroupVoiceSpeaker>()
                for (i in 0 until speakersArr.length()) {
                    val spkObj = speakersArr.getJSONObject(i)
                    spkList.add(
                        SecretGroupVoiceSpeaker(
                            speakerId = spkObj.optString("speaker_id"),
                            nick = spkObj.optString("nick"),
                            audioLevel = spkObj.optDouble("audio_level", 0.0).toFloat(),
                            isSpeaking = spkObj.optBoolean("is_speaking"),
                            isMuted = spkObj.optBoolean("is_muted"),
                            pubkey = spkObj.optString("pubkey"),
                            canOpenChat = spkObj.optBoolean("can_open_chat", false)
                        )
                    )
                }
                val currentSpeakerphone = host.uiState.value.secretGroupVoiceState.isSpeakerphoneOn
                val st = SecretGroupVoiceState(
                    groupId = obj.optString("group_id"),
                    groupTitle = obj.optString("group_title"),
                    isConnected = obj.optBoolean("is_connected"),
                    isMuted = obj.optBoolean("is_muted"),
                    isPtt = obj.optBoolean("is_ptt"),
                    isSpeakerphoneOn = currentSpeakerphone,
                    speakerCount = obj.optInt("speaker_count", spkList.size),
                    speakers = spkList,
                    activeSpeaker = obj.optString("active_speaker"),
                    primaryRelay = obj.optString("primary_relay"),
                    backupRelay = obj.optString("backup_relay"),
                    codecMode = obj.optString("codec_mode", "adpcm"),
                    forcedCodec = obj.optBoolean("forced_codec", false),
                    initialForcedCodec = obj.optBoolean("initial_forced_codec", false),
                    isConstrained = obj.optBoolean("is_constrained", false),
                    scramblerMode = obj.optString("scrambler_mode", "off"),
                    isPQC = obj.optBoolean("is_pqc", false)
                )
                val current = host.uiState.value.secretGroupVoiceState
                val isMutedEqual = host.uiState.value.isSecretGroupVoiceMuted == st.isMuted
                val isSpeakersIdentical = current.speakers.size == st.speakers.size &&
                    current.speakers.zip(st.speakers).all { (a, b) ->
                        a.speakerId == b.speakerId &&
                            a.nick == b.nick &&
                            a.isSpeaking == b.isSpeaking &&
                            a.isMuted == b.isMuted
                    }

                val isIdentical = isMutedEqual &&
                    current.groupId == st.groupId &&
                    current.isConnected == st.isConnected &&
                    current.isMuted == st.isMuted &&
                    current.isPtt == st.isPtt &&
                    current.activeSpeaker == st.activeSpeaker &&
                    current.primaryRelay == st.primaryRelay &&
                    current.backupRelay == st.backupRelay &&
                    current.codecMode == st.codecMode &&
                    current.forcedCodec == st.forcedCodec &&
                    current.initialForcedCodec == st.initialForcedCodec &&
                    current.isConstrained == st.isConstrained &&
                    current.scramblerMode == st.scramblerMode &&
                    isSpeakersIdentical

                if (!isIdentical) {
                    host.uiState.update { it.copy(secretGroupVoiceState = st, isSecretGroupVoiceMuted = st.isMuted) }
                }
            } catch (e: Throwable) {
                Log.e("NostrGoldED", "Error parsing group voice state: ${e.message}")
            }
        }
    }

    override fun onSecretGroupVoiceAudio(pcmB64: String?) {
        if (pcmB64.isNullOrBlank()) return
        try {
            val pcmBytes = android.util.Base64.decode(pcmB64, android.util.Base64.NO_WRAP)
            AndroidAudioEngine.playGroupVoicePCM(pcmBytes)
        } catch (_: Throwable) {}
    }

    override fun loadSecretGroupsFromEngine() {
        host.scope.launch(Dispatchers.IO) {
            val eng = host.engine ?: return@launch
            try {
                val jsonStr = eng.secretGroupsListJSON()
                val arr = JSONArray(jsonStr)
                val list = mutableListOf<SecretGroupModel>()
                for (i in 0 until arr.length()) {
                    val obj = arr.getJSONObject(i)
                    val membersObj = obj.optJSONObject("members")
                    val membersList = mutableListOf<SecretGroupMemberModel>()
                    if (membersObj != null) {
                        val keys = membersObj.keys()
                        while (keys.hasNext()) {
                            val k = keys.next()
                            val mObj = membersObj.getJSONObject(k)
                            membersList.add(
                                SecretGroupMemberModel(
                                    pubkey = mObj.optString("pubkey"),
                                    nick = mObj.optString("nick"),
                                    joinedAt = mObj.optLong("joined_at"),
                                    role = mObj.optString("role"),
                                    canOpenChat = mObj.optBoolean("can_open_chat", false)
                                )
                            )
                        }
                    }
                    list.add(
                        SecretGroupModel(
                            id = obj.optString("id"),
                            title = obj.optString("title"),
                            masterSecretHex = obj.optString("master_secret_hex"),
                            createdAt = obj.optLong("created_at"),
                            createdBy = obj.optString("created_by"),
                            members = membersList,
                            unreadCount = obj.optInt("unread_count"),
                            isActiveVoice = obj.optBoolean("is_active_voice"),
                            isPQC = obj.optBoolean("is_pqc", false),
                            rulesVersion = obj.optInt("rules_version", 1).coerceAtLeast(1),
                            requireEnvSig = obj.optBoolean("require_env_sig", false)
                        )
                    )
                }
                host.uiState.update { it.copy(secretGroups = list) }
            } catch (e: Throwable) {
                Log.e("NostrGoldED", "Error loading secret groups: ${e.message}")
            }
        }
    }

    override fun createSecretGroup(title: String) {
        val eng = host.engine ?: return
        host.scope.launch(Dispatchers.IO) {
            val res = eng.secretGroupCreateV2(title)
            loadSecretGroupsFromEngine()
            try {
                val obj = JSONObject(res)
                val gid = obj.optString("id")
                if (gid.isNotBlank()) {
                    selectSecretGroup(gid)
                }
            } catch (_: Throwable) {}
        }
    }

    override fun inviteToSecretGroup(groupId: String, recipientPk: String) {
        val eng = host.engine ?: return
        host.scope.launch(Dispatchers.IO) {
            val res = eng.secretGroupInvite(groupId, recipientPk)
            loadSecretGroupsFromEngine()
            val grp = host.uiState.value.secretGroups.firstOrNull { it.id == groupId }
            val isV2 = (grp?.rulesVersion ?: 1) >= 2
            val requireEnvSig = grp?.requireEnvSig == true
            withContext(Dispatchers.Main) {
                try {
                    val obj = JSONObject(res)
                    if (obj.has("error")) {
                        val errMsg = obj.getString("error")
                        host.uiState.update { it.copy(errorMessage = "Invite error: $errMsg") }
                    } else {
                        val msg = when {
                            isV2 && requireEnvSig -> "Invite sent! (Peer must run v1.0.81+ for Strict Signatures)"
                            isV2 -> "Invite sent! (Peer must run v1.0.80+ / R2.1+ to join Rules v2 groups)"
                            else -> "Invite sent!"
                        }
                        host.uiState.update { it.copy(statusMessage = msg) }
                    }
                } catch (_: Throwable) {}
            }
        }
    }

    override fun leaveSecretGroup(groupId: String) {
        val eng = host.engine ?: return
        host.scope.launch(Dispatchers.IO) {
            val res = eng.secretGroupLeave(groupId)
            try {
                val obj = JSONObject(res)
                if (obj.has("error")) {
                    val errMsg = obj.getString("error")
                    withContext(Dispatchers.Main) {
                        host.uiState.update { it.copy(errorMessage = errMsg) }
                    }
                    return@launch
                }
            } catch (_: Throwable) {}
            host.uiState.update {
                if (it.selectedSecretGroupId == groupId) {
                    it.copy(selectedSecretGroupId = null, secretGroupMessages = emptyList())
                } else it
            }
            loadSecretGroupsFromEngine()
        }
    }

    override fun forceLeaveSecretGroup(groupId: String) {
        val eng = host.engine ?: return
        host.scope.launch(Dispatchers.IO) {
            eng.secretGroupForceLeave(groupId)
            host.uiState.update {
                if (it.selectedSecretGroupId == groupId) {
                    it.copy(selectedSecretGroupId = null, secretGroupMessages = emptyList())
                } else it
            }
            loadSecretGroupsFromEngine()
        }
    }

    override fun upgradeSecretGroupToV2(groupId: String) {
        val eng = host.engine ?: return
        host.scope.launch(Dispatchers.IO) {
            val res = eng.secretGroupUpgradeToV2(groupId)
            loadSecretGroupsFromEngine()
            withContext(Dispatchers.Main) {
                try {
                    val obj = JSONObject(res)
                    if (obj.has("error")) {
                        host.uiState.update { it.copy(errorMessage = obj.getString("error")) }
                    } else {
                        host.uiState.update { it.copy(statusMessage = "Group upgraded to Rules v2") }
                    }
                } catch (_: Throwable) {}
            }
        }
    }

    override fun enableSecretGroupEnvSig(groupId: String) {
        val eng = host.engine ?: return
        host.scope.launch(Dispatchers.IO) {
            val res = eng.secretGroupEnableEnvSig(groupId)
            loadSecretGroupsFromEngine()
            withContext(Dispatchers.Main) {
                try {
                    val obj = JSONObject(res)
                    if (obj.has("error")) {
                        host.uiState.update { it.copy(errorMessage = obj.getString("error")) }
                    } else {
                        host.uiState.update { it.copy(statusMessage = "Strict author signatures enabled") }
                    }
                } catch (_: Throwable) {}
            }
        }
    }

    override fun promoteSecretGroupAdmin(groupId: String, memberPk: String) {
        val eng = host.engine ?: return
        host.scope.launch(Dispatchers.IO) {
            val res = eng.secretGroupPromoteAdmin(groupId, memberPk)
            loadSecretGroupsFromEngine()
            withContext(Dispatchers.Main) {
                try {
                    val obj = JSONObject(res)
                    if (obj.has("error")) {
                        host.uiState.update { it.copy(errorMessage = obj.getString("error")) }
                    } else {
                        host.uiState.update { it.copy(statusMessage = "Member promoted to admin") }
                    }
                } catch (_: Throwable) {}
            }
        }
    }

    override fun demoteSecretGroupAdmin(groupId: String, memberPk: String) {
        val eng = host.engine ?: return
        host.scope.launch(Dispatchers.IO) {
            val res = eng.secretGroupDemoteAdmin(groupId, memberPk)
            loadSecretGroupsFromEngine()
            withContext(Dispatchers.Main) {
                try {
                    val obj = JSONObject(res)
                    if (obj.has("error")) {
                        host.uiState.update { it.copy(errorMessage = obj.getString("error")) }
                    } else {
                        host.uiState.update { it.copy(statusMessage = "Admin demoted to member") }
                    }
                } catch (_: Throwable) {}
            }
        }
    }

    override fun removeSecretGroupMember(groupId: String, memberPk: String) {
        val eng = host.engine ?: return
        host.scope.launch(Dispatchers.IO) {
            val res = eng.secretGroupRemoveMember(groupId, memberPk)
            loadSecretGroupsFromEngine()
            withContext(Dispatchers.Main) {
                try {
                    val obj = JSONObject(res)
                    if (obj.has("error")) {
                        host.uiState.update { it.copy(errorMessage = obj.getString("error")) }
                    } else {
                        host.uiState.update { it.copy(statusMessage = "Member removed & keys rotated") }
                    }
                } catch (_: Throwable) {}
            }
        }
    }

    private fun loadGroupMessagesInternal(groupId: String) {
        val eng = host.engine ?: return
        val msgsJSON = eng.secretGroupMessagesJSON(groupId)
        if (msgsJSON.isBlank() || msgsJSON == "null") {
            host.uiState.update { it.copy(secretGroupMessages = emptyList()) }
            loadSecretGroupsFromEngine()
            return
        }
        try {
            val arr = JSONArray(msgsJSON)
            val msgsList = mutableListOf<SecretGroupMessageModel>()
            for (i in 0 until arr.length()) {
                msgsList.add(parseSecretGroupMessage(arr.getJSONObject(i)))
            }
            val distinctMsgs = msgsList.distinctBy { it.id }
            host.uiState.update { it.copy(secretGroupMessages = distinctMsgs) }
        } catch (e: Throwable) {
            Log.e("NostrGoldED", "Error loading group messages: ${e.message}")
        }
        loadSecretGroupsFromEngine()
    }

    override fun selectSecretGroup(groupId: String) {
        host.uiState.update { it.copy(selectedSecretGroupId = groupId) }
        host.scope.launch(Dispatchers.IO) {
            loadGroupMessagesInternal(groupId)
        }
    }

    override fun backFromSecretGroup() {
        host.uiState.update { it.copy(selectedSecretGroupId = null, secretGroupMessages = emptyList()) }
        loadSecretGroupsFromEngine()
    }

    override fun sendSecretGroupMessage(groupId: String, text: String) {
        val eng = host.engine ?: return
        if (!host.requireOrbotOrAllowSend()) return
        host.scope.launch(Dispatchers.IO) {
            val resJSON = eng.secretGroupSendMessage(groupId, text)
            try {
                if (resJSON.isNotBlank() && !resJSON.startsWith("{\"error\"")) {
                    val obj = JSONObject(resJSON)
                    val newMsg = SecretGroupMessageModel(
                        id = obj.optString("id"),
                        groupId = obj.optString("group_id", groupId),
                        senderPk = obj.optString("sender_pk", host.uiState.value.myPubkey),
                        senderNick = obj.optString("sender_nick", "You"),
                        text = obj.optString("text", text),
                        timestamp = obj.optLong("timestamp", System.currentTimeMillis() / 1000),
                        isSelf = true,
                        attachment = null
                    )
                    host.uiState.update { state ->
                        if (state.selectedSecretGroupId == groupId) {
                            val updated = if (state.secretGroupMessages.any { it.id == newMsg.id }) state.secretGroupMessages else state.secretGroupMessages + newMsg
                            state.copy(secretGroupMessages = updated.distinctBy { it.id })
                        } else state
                    }
                }
            } catch (e: Throwable) {
                Log.w("NostrGoldED", "Error parsing sent secret message response: ${e.message}")
            }
            loadGroupMessagesInternal(groupId)
        }
    }

    override fun sendSecretGroupMessageWithReply(groupId: String, text: String, replyTo: ReplyQuoteModel?) {
        if (replyTo == null) {
            sendSecretGroupMessage(groupId, text)
            return
        }
        val eng = host.engine ?: return
        if (!host.requireOrbotOrAllowSend()) return
        host.scope.launch(Dispatchers.IO) {
            val resJSON = eng.secretGroupSendMessageWithReply(
                groupId,
                text,
                replyTo.mid,
                replyTo.nick,
                replyTo.snippet,
                replyTo.isPartial
            )
            try {
                if (resJSON.isNotBlank() && !resJSON.startsWith("{\"error\"")) {
                    val obj = JSONObject(resJSON)
                    val newMsg = parseSecretGroupMessage(obj, groupId).copy(isSelf = true)
                    host.uiState.update { state ->
                        if (state.selectedSecretGroupId == groupId) {
                            val updated = if (state.secretGroupMessages.any { it.id == newMsg.id }) state.secretGroupMessages else state.secretGroupMessages + newMsg
                            state.copy(secretGroupMessages = updated.distinctBy { it.id })
                        } else state
                    }
                }
            } catch (e: Throwable) {
                Log.w("NostrGoldED", "Error parsing sent secret reply response: ${e.message}")
            }
            loadGroupMessagesInternal(groupId)
        }
    }

    override fun sendSecretGroupFile(groupId: String, filePath: String) {
        val eng = host.engine ?: return
        if (!host.requireOrbotOrAllowSend()) return
        host.scope.launch(Dispatchers.IO) {
            val resJSON = eng.secretGroupSendFile(groupId, filePath)
            try {
                if (resJSON.isNotBlank() && !resJSON.startsWith("{\"error\"")) {
                    val obj = JSONObject(resJSON)
                    val att = parseSecretGroupAttachment(obj.optJSONObject("attachment"), filePath)
                    val newMsg = SecretGroupMessageModel(
                        id = obj.optString("id"),
                        groupId = obj.optString("group_id", groupId),
                        senderPk = obj.optString("sender_pk", host.uiState.value.myPubkey),
                        senderNick = obj.optString("sender_nick", "You"),
                        text = obj.optString("text", "📎 File sent"),
                        timestamp = obj.optLong("timestamp", System.currentTimeMillis() / 1000),
                        isSelf = true,
                        attachment = att
                    )
                    host.uiState.update { state ->
                        if (state.selectedSecretGroupId == groupId) {
                            val updated = if (state.secretGroupMessages.any { it.id == newMsg.id }) state.secretGroupMessages else state.secretGroupMessages + newMsg
                            state.copy(secretGroupMessages = updated.distinctBy { it.id })
                        } else state
                    }
                }
            } catch (e: Throwable) {
                Log.w("NostrGoldED", "Error parsing sent secret file response: ${e.message}")
            }
            loadGroupMessagesInternal(groupId)
        }
    }

    override fun sendSecretGroupBurnImage(groupId: String, imagePath: String, ttlSeconds: Int, caption: String) {
        val eng = host.engine ?: return
        if (!host.requireOrbotOrAllowSend()) return
        host.scope.launch(Dispatchers.IO) {
            try {
                val resJSON = eng.secretGroupSendBurnImage(groupId, imagePath, ttlSeconds.toLong())
                if (resJSON.isNotBlank() && resJSON.startsWith("{\"error\"")) {
                    val err = JSONObject(resJSON).optString("error", "Failed to send burn photo")
                    withContext(Dispatchers.Main) {
                        host.uiState.update { it.copy(errorMessage = err) }
                    }
                    return@launch
                }
                if (caption.isNotBlank()) {
                    eng.secretGroupSendMessage(groupId, caption)
                }
                loadGroupMessagesInternal(groupId)
            } catch (e: Throwable) {
                Log.w("NostrGoldED", "Error sending secret burn image: ${e.message}")
            }
        }
    }

    override fun downloadSecretGroupFile(groupId: String, streamId: String) {
        val eng = host.engine ?: return
        host.scope.launch(Dispatchers.IO) {
            withContext(Dispatchers.Main) {
                host.uiState.update { it.copy(statusMessage = "⏳ Downloading encrypted group file...") }
            }
            val resJSON = eng.secretGroupDownloadFile(groupId, streamId)
            var statusMsg: String? = null
            try {
                val obj = JSONObject(resJSON)
                if (obj.optBoolean("ok", false) || obj.optString("status") == "ok") {
                    val savedPath = obj.optString("path", "")
                    val fileName = if (savedPath.isNotBlank()) java.io.File(savedPath).name else ""
                    statusMsg = if (fileName.isNotBlank()) "✅ File saved: $fileName" else "✅ File saved"
                } else {
                    val errText = obj.optString("error", "Download failed")
                    statusMsg = "❌ Group file download failed: $errText"
                }
            } catch (_: Throwable) {}
            val curGid = host.uiState.value.selectedSecretGroupId
            if (curGid != null) {
                selectSecretGroup(curGid)
            }
            if (statusMsg != null) {
                withContext(Dispatchers.Main) {
                    host.uiState.update { it.copy(statusMessage = statusMsg) }
                }
            }
        }
    }

    override fun joinSecretGroupVoice(groupId: String, forceCodec2: Boolean) {
        val eng = host.engine ?: return
        host.scope.launch(Dispatchers.IO) {
            if (host.uiState.value.activeCall.isActive) {
                host.endVoiceCall()
            }
            val resJSON = eng.secretGroupJoinVoiceWithOptions(groupId, forceCodec2)
            try {
                val obj = JSONObject(resJSON)
                if (obj.has("error")) {
                    val errMsg = obj.getString("error")
                    withContext(Dispatchers.Main) {
                        host.uiState.update { it.copy(statusMessage = "❌ Voice chat join error: $errMsg") }
                    }
                    return@launch
                }
            } catch (_: Throwable) {}

            onSecretGroupVoiceState(resJSON)

            withContext(Dispatchers.Main) {
                AndroidAudioEngine.startGroupVoice(host.app, eng)
                host.uiState.update {
                    it.copy(secretGroupVoiceState = it.secretGroupVoiceState.copy(isSpeakerphoneOn = true))
                }
            }
            loadSecretGroupsFromEngine()
        }
    }

    override fun toggleSecretGroupForcedCodec() {
        if (host.uiState.value.secretGroupVoiceState.initialForcedCodec) {
            return
        }
        val eng = host.engine ?: return
        host.scope.launch(Dispatchers.IO) {
            eng.secretGroupToggleForcedCodec()
        }
    }

    override fun toggleSecretGroupVoiceSpeakerphone() {
        val current = host.uiState.value.secretGroupVoiceState.isSpeakerphoneOn
        val newSpeaker = !current
        AndroidAudioEngine.setSpeakerphone(newSpeaker)
        host.uiState.update {
            it.copy(secretGroupVoiceState = it.secretGroupVoiceState.copy(isSpeakerphoneOn = newSpeaker))
        }
    }

    override fun leaveSecretGroupVoice() {
        val eng = host.engine ?: return
        host.scope.launch(Dispatchers.IO) {
            eng.secretGroupLeaveVoice()
            withContext(Dispatchers.Main) {
                AndroidAudioEngine.stopGroupVoice()
                host.uiState.update {
                    it.copy(
                        secretGroupVoiceState = SecretGroupVoiceState(),
                        isSecretGroupVoiceMuted = false
                    )
                }
            }
            loadSecretGroupsFromEngine()
        }
    }

    override fun toggleSecretGroupVoiceMute() {
        val eng = host.engine ?: return
        host.scope.launch(Dispatchers.IO) {
            val nextMuted = eng.secretGroupToggleMute()
            host.uiState.update { it.copy(isSecretGroupVoiceMuted = nextMuted) }
        }
    }

    override fun setSecretGroupVoicePTT(active: Boolean) {
        val eng = host.engine ?: return
        host.scope.launch(Dispatchers.IO) {
            eng.secretGroupSetPTT(active)
        }
    }

    override fun cycleSecretGroupVoiceScrambler() {
        val eng = host.engine ?: return
        host.scope.launch(Dispatchers.IO) {
            try {
                val nextMode = eng.secretGroupCycleVoiceScrambler()
                host.uiState.update {
                    it.copy(secretGroupVoiceState = it.secretGroupVoiceState.copy(scramblerMode = nextMode))
                }
            } catch (e: Exception) {
                Log.w("NostrGoldED", "Cycle secret group scrambler error: ${e.message}")
            }
        }
    }
}
