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
import org.json.JSONObject
import org.nostr.golded.audio.AndroidAudioEngine
import org.nostr.golded.audio.CyberSoundFX
import org.nostr.golded.service.CallNotificationHelper
import org.nostr.golded.service.VoiceCallForegroundService
import org.nostr.golded.ui.IncomingCallActivity

interface VoiceCallActions {
    val voiceCallState: StateFlow<VoiceCallUiSlice>

    fun probePeerCapabilities(peerNick: String)
    suspend fun getCallCompatibilityMatrix(peerNick: String): JSONObject
    fun getCallCompatibilityMatrixSync(peerNick: String): JSONObject
    fun startVoiceCall(peerNick: String, mode: String = "auto")
    fun acceptIncomingCall()
    fun cleanupCallState()
    fun rejectIncomingCall()
    fun toggleMute()
    fun toggleSpeakerphone()
    fun cycleVoiceScrambler()
    fun cycleVoiceRelay()
    fun endVoiceCall()
    fun toggleCallForcedCodec()
    fun toggleASCIIVideo()
    fun minimizeCall()
    fun maximizeCall()
    fun startCallPoller()
    fun onCallStateChanged(state: String?, peerNick: String?, duration: String?)
    fun onCallAudioActivity(isMeSpeaking: Boolean, isPeerSpeaking: Boolean, myLevel: Long, peerLevel: Long)
}

class VoiceCallSubViewModel(private val host: ViewModelHost) : VoiceCallActions {
    override val voiceCallState: StateFlow<VoiceCallUiSlice> = host.uiState.mapState(host.scope) { state ->
        VoiceCallUiSlice(
            activeCall = state.activeCall,
            incomingCall = state.incomingCall
        )
    }

    private var callPollerJob: Job? = null

    fun cancelPollerIfIdle() {
        if (!host.uiState.value.activeCall.isActive) {
            callPollerJob?.cancel()
            callPollerJob = null
        }
    }

    override fun probePeerCapabilities(peerNick: String) {
        val eng = host.engine ?: return
        host.scope.launch(Dispatchers.IO) {
            try {
                eng.probePeerCapabilities(peerNick)
            } catch (e: Exception) {
                Log.w("NostrGoldED", "probePeerCapabilities error: ${e.message}")
            }
        }
    }

    override suspend fun getCallCompatibilityMatrix(peerNick: String): JSONObject = withContext(Dispatchers.IO) {
        val eng = host.engine ?: return@withContext JSONObject()
        try {
            val jsonStr = eng.getCallCompatibilityMatrixJSON(peerNick)
            JSONObject(jsonStr)
        } catch (e: Exception) {
            Log.w("NostrGoldED", "getCallCompatibilityMatrix error: ${e.message}")
            JSONObject()
        }
    }

    override fun getCallCompatibilityMatrixSync(peerNick: String): JSONObject {
        val eng = host.engine ?: return JSONObject()
        return try {
            JSONObject(eng.getCallCompatibilityMatrixJSON(peerNick))
        } catch (e: Exception) {
            JSONObject()
        }
    }

    override fun startVoiceCall(peerNick: String, mode: String) {
        val eng = host.engine
        if (eng == null) {
            host.uiState.update { it.copy(statusMessage = "Client is initializing, please wait...") }
            return
        }
        if (!host.requireOrbotOrAllowSend()) return
        val actualMode = if (host.uiState.value.privacyMode == "secret" || mode.equals("auto", ignoreCase = true) || mode.isBlank() || mode.equals("tor", ignoreCase = true)) {
            "relay"
        } else {
            mode
        }
        val modeTitle = when (actualMode) {
            "relay" -> "🌐 Nostr Relays · 16kHz Opus VoIP · Full Duplex"
            else -> "⚡ P2P Direct · 16kHz Opus VoIP · Full Duplex"
        }
        val currentProf = host.uiState.value.currentNickname?.ifBlank { null } ?: host.uiState.value.currentProfile ?: ""

        val matchedContact = host.uiState.value.contacts.firstOrNull {
            it.pubkey.equals(peerNick, ignoreCase = true) ||
                it.nick.equals(peerNick, ignoreCase = true)
        }
        val targetNick = matchedContact?.nick?.ifBlank { null } ?: if (peerNick.length != 64 && !peerNick.startsWith("npub1")) peerNick else "Peer"
        val targetPK = matchedContact?.pubkey?.ifBlank { null } ?: if (peerNick.length == 64) peerNick else ""
        val targetNpub = if (peerNick.startsWith("npub1")) peerNick else ""
        val callTarget = targetPK.ifBlank { peerNick }

        host.scope.launch(Dispatchers.IO) {
            try {
                val ok = eng.startVoiceCall(callTarget, actualMode)
                if (ok) {
                    withContext(Dispatchers.Main) {
                        host.uiState.update {
                            it.copy(
                                activeCall = VoiceCallState(
                                    isActive = true,
                                    isCaller = true,
                                    isAnswered = false,
                                    myNick = currentProf,
                                    peerNick = targetNick,
                                    peerPK = targetPK,
                                    peerNpub = targetNpub,
                                    mode = modeTitle,
                                    durationFormatted = "Calling...",
                                    isMeSpeaking = false,
                                    isPeerSpeaking = false,
                                    myLevel = 0,
                                    peerLevel = 0,
                                    isPQC = true
                                )
                            )
                        }
                    }
                    VoiceCallForegroundService.startService(host.app, targetNick)
                    CyberSoundFX.startDialingToneLoop(host.app)
                    startCallPoller()
                } else {
                    CyberSoundFX.stopDialingToneLoop()
                    withContext(Dispatchers.Main) {
                        host.uiState.update {
                            it.copy(
                                statusMessage = "Failed to start call with $peerNick (peer offline or no relay connection)",
                                activeCall = it.activeCall.copy(isActive = false)
                            )
                        }
                    }
                }
            } catch (e: Exception) {
                CyberSoundFX.stopDialingToneLoop()
                Log.e("NostrGoldED", "Start voice call failed: ${e.message}")
                withContext(Dispatchers.Main) {
                    host.uiState.update {
                        it.copy(
                            statusMessage = "Call error: ${e.message}",
                            activeCall = it.activeCall.copy(isActive = false)
                        )
                    }
                }
            }
        }
    }

    override fun acceptIncomingCall() {
        CyberSoundFX.stopIncomingCallLoop()
        CyberSoundFX.stopDialingToneLoop()
        CallNotificationHelper.stopVibration(host.app)
        CallNotificationHelper.dismissIncomingCallNotification(host.app)
        IncomingCallActivity.dismiss()
        val eng = host.engine ?: return
        val caller = host.uiState.value.incomingCall.caller.ifBlank { "Peer" }
        val mode = host.uiState.value.incomingCall.mode
        val modeTitle = when (mode) {
            "relay" -> "🌐 Nostr Relays · 16kHz Linear PCM · Full Duplex"
            "tor" -> "🧅 Tor Onion · 16kHz Linear PCM · Full Duplex"
            else -> "⚡ P2P Direct · 16kHz Linear PCM · Full Duplex"
        }

        host.scope.launch(Dispatchers.IO) {
            try {
                val ok = eng.acceptIncomingCall()
                if (ok) {
                    withContext(Dispatchers.Main) {
                        host.uiState.update {
                            it.copy(
                                incomingCall = IncomingCallState(isIncoming = false),
                                activeCall = VoiceCallState(
                                    isActive = true,
                                    isCaller = false,
                                    isAnswered = true,
                                    myNick = it.currentNickname?.ifBlank { null } ?: it.currentProfile ?: "",
                                    peerNick = caller,
                                    mode = modeTitle,
                                    durationFormatted = "00:01"
                                )
                            )
                        }
                    }
                    AndroidAudioEngine.start(host.app, eng)
                    VoiceCallForegroundService.startService(host.app, caller)
                    startCallPoller()
                } else {
                    withContext(Dispatchers.Main) {
                        host.uiState.update {
                            it.copy(incomingCall = IncomingCallState(isIncoming = false))
                        }
                    }
                }
            } catch (e: Exception) {
                Log.e("NostrGoldED", "Accept incoming call error: ${e.message}")
            }
        }
    }

    override fun cleanupCallState() {
        callPollerJob?.cancel()
        callPollerJob = null
        org.nostr.golded.media.AsciiVideoCamera.stop()
        CyberSoundFX.stopIncomingCallLoop()
        CyberSoundFX.stopDialingToneLoop()
        CallNotificationHelper.stopVibration(host.app)
        CallNotificationHelper.dismissIncomingCallNotification(host.app)
        IncomingCallActivity.dismiss()
        VoiceCallForegroundService.stopService(host.app)
        host.uiState.update {
            it.copy(
                incomingCall = IncomingCallState(isIncoming = false),
                activeCall = it.activeCall.copy(
                    isActive = false,
                    isAnswered = false,
                    isSpeakerphoneOn = false,
                    isMuted = false,
                    asciiEnabled = false,
                    asciiReceiving = false,
                    asciiFrame = null,
                    asciiSelfFrame = null
                )
            )
        }
        host.scope.launch(Dispatchers.IO) {
            AndroidAudioEngine.stop()
        }
    }

    override fun rejectIncomingCall() {
        cleanupCallState()
        host.scope.launch(Dispatchers.IO) {
            try {
                host.engine?.endVoiceCall()
            } catch (e: Exception) {
                Log.w("NostrGoldED", "Reject call error: ${e.message}")
            }
        }
    }

    override fun toggleMute() {
        val currentMute = host.uiState.value.activeCall.isMuted
        val newMute = !currentMute
        host.scope.launch(Dispatchers.IO) {
            try {
                host.engine?.setMute(newMute)
                host.uiState.update {
                    it.copy(activeCall = it.activeCall.copy(isMuted = newMute))
                }
            } catch (e: Exception) {
                Log.w("NostrGoldED", "Mute toggle error: ${e.message}")
            }
        }
    }

    override fun toggleSpeakerphone() {
        val current = host.uiState.value.activeCall.isSpeakerphoneOn
        val newSpeaker = !current
        AndroidAudioEngine.setSpeakerphone(newSpeaker)
        host.uiState.update {
            it.copy(activeCall = it.activeCall.copy(isSpeakerphoneOn = newSpeaker))
        }
    }

    override fun cycleVoiceScrambler() {
        val eng = host.engine ?: return
        host.scope.launch(Dispatchers.IO) {
            try {
                val nextMode = eng.cycleVoiceScrambler()
                host.uiState.update {
                    it.copy(activeCall = it.activeCall.copy(scramblerMode = nextMode))
                }
            } catch (e: Exception) {
                Log.w("NostrGoldED", "Cycle voice scrambler error: ${e.message}")
            }
        }
    }

    override fun cycleVoiceRelay() {
        val eng = host.engine ?: return
        CyberSoundFX.playWaitingPulse()
        host.scope.launch(Dispatchers.IO) {
            try {
                val resJSON = eng.cycleVoiceRelay()
                val obj = JSONObject(resJSON)
                if (obj.optBoolean("ok", false)) {
                    val newRelay = obj.optString("relay", "")
                    Log.i("NostrGoldED", "Voice relay cycled to: $newRelay")
                    CyberSoundFX.playSent()
                } else {
                    val err = obj.optString("error", "Failed to switch relay")
                    Log.w("NostrGoldED", "Voice relay cycle failed: $err")
                }
            } catch (e: Exception) {
                Log.w("NostrGoldED", "Cycle voice relay error: ${e.message}")
            }
        }
    }

    override fun endVoiceCall() {
        cleanupCallState()
        host.scope.launch(Dispatchers.IO) {
            try {
                host.engine?.endVoiceCall()
            } catch (e: Exception) {
                Log.w("NostrGoldED", "End call error: ${e.message}")
            }
        }
    }

    override fun toggleASCIIVideo() {
        val eng = host.engine ?: return
        host.scope.launch(Dispatchers.IO) {
            try {
                val cur = host.uiState.value.activeCall.asciiEnabled
                val res = JSONObject(eng.toggleASCIIVideo(!cur))
                if (res.optBoolean("ok", false)) {
                    val enabled = res.optBoolean("ascii_video", false)
                    host.uiState.update {
                        it.copy(activeCall = it.activeCall.copy(asciiEnabled = enabled))
                    }
                    if (enabled) {
                        org.nostr.golded.media.AsciiVideoCamera.start(host.app) { y, w, h, stride ->
                            try {
                                eng.pushASCIICameraFrame(y, w, h, stride)
                            } catch (e: Exception) {
                                Log.w("NostrGoldED", "pushASCIICameraFrame error: ${e.message}")
                            }
                        }
                    } else {
                        org.nostr.golded.media.AsciiVideoCamera.stop()
                    }
                } else {
                    val err = res.optString("error", "ASCII video unavailable")
                    Log.w("NostrGoldED", "ASCII video toggle failed: $err")
                    host.uiState.update { it.copy(statusMessage = err) }
                }
            } catch (e: Exception) {
                Log.w("NostrGoldED", "ASCII video toggle error: ${e.message}")
            }
        }
    }

    override fun toggleCallForcedCodec() {
        val eng = host.engine ?: return
        CyberSoundFX.playWaitingPulse()
        host.scope.launch(Dispatchers.IO) {
            try {
                val resJSON = eng.toggleCallForcedCodec()
                val obj = JSONObject(resJSON)
                if (obj.optBoolean("ok", false)) {
                    val forced = obj.optBoolean("forced_codec", false)
                    host.uiState.update {
                        it.copy(activeCall = it.activeCall.copy(forcedCodec = forced))
                    }
                    CyberSoundFX.playSent()
                } else {
                    val err = obj.optString("error", "Failed to toggle Codec2 mode")
                    Log.w("NostrGoldED", "Forced codec toggle failed: $err")
                }
            } catch (e: Exception) {
                Log.w("NostrGoldED", "Forced codec toggle error: ${e.message}")
            }
        }
    }

    override fun minimizeCall() {
        host.uiState.update {
            it.copy(activeCall = it.activeCall.copy(isMinimized = true))
        }
    }

    override fun maximizeCall() {
        host.uiState.update {
            it.copy(activeCall = it.activeCall.copy(isMinimized = false))
        }
    }

    override fun startCallPoller() {
        if (callPollerJob?.isActive == true) return
        callPollerJob = host.scope.launch(Dispatchers.Default) {
            val ringingStartTime = System.currentTimeMillis()
            while (isActive && host.uiState.value.activeCall.isActive) {
                val eng = host.engine
                if (eng != null) {
                    try {
                        val statusJson = eng.getCallStatusJSON()
                        if (!statusJson.isNullOrBlank() && statusJson != "{}") {
                            val obj = JSONObject(statusJson)
                            val isActiveCall = obj.optBoolean("is_active", false)
                            if (isActiveCall) {
                                val isAnswered = obj.optBoolean("call_answered", false)
                                val isCaller = obj.optBoolean("is_caller", host.uiState.value.activeCall.isCaller)
                                if (isCaller && !isAnswered) {
                                    if (System.currentTimeMillis() - ringingStartTime > 40000L) {
                                        Log.w("NostrGoldED", "Outgoing call watchdog timeout reached (40s). Ending call.")
                                        CyberSoundFX.stopDialingToneLoop()
                                        cleanupCallState()
                                        withContext(Dispatchers.Main) {
                                            host.uiState.update {
                                                it.copy(statusMessage = "Peer is not answering (timeout)")
                                            }
                                        }
                                        try { eng.endVoiceCall() } catch (_: Exception) {}
                                        break
                                    }
                                    CyberSoundFX.startDialingToneLoop(host.app)
                                } else {
                                    CyberSoundFX.stopDialingToneLoop()
                                    if (isAnswered && !AndroidAudioEngine.isRunning()) {
                                        Log.i("NostrGoldED", "Call answered: starting AndroidAudioEngine hardware audio")
                                        AndroidAudioEngine.start(host.app, eng)
                                    }
                                }
                                val durSec = obj.optInt("duration", 0)
                                val durStr = if (isCaller && !isAnswered) {
                                    "Calling..."
                                } else {
                                    String.format("%02d:%02d", durSec / 60, durSec % 60)
                                }
                                val isMeSpeaking = obj.optBoolean("is_me_speaking", false)
                                val isPeerSpeaking = obj.optBoolean("is_peer_speaking", false)
                                val myLvl = obj.optInt("my_level", 0)
                                val peerLvl = obj.optInt("peer_level", 0)
                                val peerNickFromObj = obj.optString("peer_nick", "")
                                val peerPKFromObj = obj.optString("peer_pk", "")
                                val peerNpubFromObj = obj.optString("peer_npub", "")
                                val isMuted = obj.optBoolean("is_muted", false)
                                val routeSchema = obj.optString("route_schema", "")
                                val scramblerMode = obj.optString("scrambler_mode", "off")
                                val isPQC = obj.optBoolean("is_pqc", false)
                                val forcedCodec = obj.optBoolean("forced_codec", false)

                                var asciiPeerSupported = false
                                var asciiReceiving = false
                                var asciiEnabledFromGo = false
                                var asciiFrame: String? = null
                                var asciiSelfFrame: String? = null
                                try {
                                    val ast = JSONObject(eng.getASCIIVideoStateJSON())
                                    asciiEnabledFromGo = ast.optBoolean("enabled", false)
                                    asciiPeerSupported = ast.optBoolean("peer_supported", false)
                                    asciiReceiving = ast.optBoolean("receiving", false)
                                    if (asciiReceiving || asciiEnabledFromGo) {
                                        val fr = JSONObject(eng.getASCIIFrameJSON())
                                        if (asciiReceiving) {
                                            val arr = fr.optJSONArray("lines")
                                            if (arr != null && arr.length() > 0) {
                                                val sb = StringBuilder()
                                                for (li in 0 until arr.length()) {
                                                    if (li > 0) sb.append('\n')
                                                    sb.append(arr.getString(li))
                                                }
                                                asciiFrame = sb.toString()
                                            }
                                        }
                                        if (asciiEnabledFromGo) {
                                            val sarr = fr.optJSONArray("self_lines")
                                            if (sarr != null && sarr.length() > 0) {
                                                val sb = StringBuilder()
                                                for (li in 0 until sarr.length()) {
                                                    if (li > 0) sb.append('\n')
                                                    sb.append(sarr.getString(li))
                                                }
                                                asciiSelfFrame = sb.toString()
                                            }
                                        }
                                    }
                                } catch (_: Exception) {}

                                host.uiState.update {
                                    it.copy(
                                        activeCall = it.activeCall.copy(
                                            isActive = true,
                                            isCaller = isCaller,
                                            isAnswered = isAnswered,
                                            peerNick = if (peerNickFromObj.isNotBlank() && peerNickFromObj.length != 64 && !peerNickFromObj.startsWith("npub1")) {
                                                peerNickFromObj
                                            } else {
                                                it.activeCall.peerNick
                                            },
                                            peerPK = if (peerPKFromObj.isNotBlank()) peerPKFromObj else it.activeCall.peerPK,
                                            peerNpub = if (peerNpubFromObj.isNotBlank()) peerNpubFromObj else it.activeCall.peerNpub,
                                            durationFormatted = durStr,
                                            isMeSpeaking = isMeSpeaking,
                                            isPeerSpeaking = isPeerSpeaking,
                                            myLevel = myLvl,
                                            peerLevel = peerLvl,
                                            isMuted = isMuted,
                                            routeSchema = if (routeSchema.isNotBlank()) routeSchema else it.activeCall.routeSchema,
                                            scramblerMode = if (scramblerMode.isNotBlank()) scramblerMode else it.activeCall.scramblerMode,
                                            isPQC = if (isPQC) true else it.activeCall.isPQC,
                                            forcedCodec = forcedCodec,
                                            asciiEnabled = asciiEnabledFromGo,
                                            asciiPeerSupported = asciiPeerSupported,
                                            asciiReceiving = asciiReceiving,
                                            asciiFrame = asciiFrame,
                                            asciiSelfFrame = asciiSelfFrame
                                        )
                                    )
                                }
                            } else {
                                cleanupCallState()
                                break
                            }
                        }
                    } catch (e: Exception) {
                        Log.w("NostrGoldED", "Call poller error: ${e.message}")
                    }
                }
                delay(300)
            }
        }
    }

    override fun onCallStateChanged(state: String?, peerNick: String?, duration: String?) {
        host.scope.launch(Dispatchers.Main) {
            val s = state?.lowercase()?.trim() ?: ""
            Log.i("NostrGoldED", "MainViewModel onCallStateChanged: state='$s', peerNick='$peerNick'")
            when (s) {
                "incoming" -> {
                    var callMode = "direct"
                    var callerPK = ""
                    var callerNpub = ""
                    var isPQC = false
                    var callerNameFromObj = ""
                    val incomingJson = host.engine?.getIncomingCallJSON()
                    if (!incomingJson.isNullOrBlank()) {
                        try {
                            val obj = JSONObject(incomingJson)
                            callMode = obj.optString("mode", "direct")
                            callerPK = obj.optString("caller_pk", "")
                            callerNpub = obj.optString("caller_npub", "")
                            isPQC = obj.optBoolean("is_pqc", false)
                            callerNameFromObj = obj.optString("caller", "")
                        } catch (_: Exception) {}
                    }
                    val caller = if (callerNameFromObj.isNotBlank()) callerNameFromObj else (peerNick ?: "Peer")
                    CallNotificationHelper.showIncomingCallNotification(host.app, caller, callMode, callerPK, isPQC)
                    CyberSoundFX.startIncomingCallLoop(host.app)
                    host.uiState.update {
                        it.copy(
                            incomingCall = IncomingCallState(
                                isIncoming = true,
                                caller = caller,
                                callerPK = callerPK,
                                callerNpub = callerNpub,
                                mode = callMode,
                                isPQC = isPQC
                            ),
                            activeCall = it.activeCall.copy(isActive = false, isAnswered = false)
                        )
                    }
                }
                "calling", "ringing" -> {
                    if (!isEngineCallActive()) {
                        Log.w("NostrGoldED", "onCallStateChanged calling: engine reports call is not active, ignoring stale signal")
                        cleanupCallState()
                        return@launch
                    }
                    CyberSoundFX.stopIncomingCallLoop()
                    CallNotificationHelper.stopVibration(host.app)
                    CallNotificationHelper.dismissIncomingCallNotification(host.app)
                    startCallPoller()
                    val myProfile = host.uiState.value.currentProfile ?: ""
                    host.uiState.update {
                        it.copy(
                            incomingCall = IncomingCallState(isIncoming = false),
                            activeCall = it.activeCall.copy(
                                isActive = true,
                                isAnswered = false,
                                myNick = if (myProfile.isNotBlank()) myProfile else it.activeCall.myNick,
                                peerNick = peerNick ?: it.activeCall.peerNick,
                                durationFormatted = "Calling..."
                            )
                        )
                    }
                }
                "connected", "active" -> {
                    val eng = host.engine
                    if (!isEngineCallActive() || eng == null) {
                        Log.w("NostrGoldED", "onCallStateChanged connected: engine inactive or null, ignoring")
                        cleanupCallState()
                        return@launch
                    }
                    CyberSoundFX.stopIncomingCallLoop()
                    CyberSoundFX.stopDialingToneLoop()
                    CallNotificationHelper.stopVibration(host.app)
                    CallNotificationHelper.dismissIncomingCallNotification(host.app)
                    AndroidAudioEngine.start(host.app, eng)
                    VoiceCallForegroundService.startService(host.app, peerNick ?: "Peer")
                    startCallPoller()
                    val myProfile = host.uiState.value.currentProfile ?: ""
                    host.uiState.update {
                        it.copy(
                            incomingCall = IncomingCallState(isIncoming = false),
                            activeCall = it.activeCall.copy(
                                isActive = true,
                                isAnswered = true,
                                myNick = if (myProfile.isNotBlank()) myProfile else it.activeCall.myNick,
                                peerNick = peerNick ?: it.activeCall.peerNick,
                                durationFormatted = duration ?: it.activeCall.durationFormatted
                            )
                        )
                    }
                }
                else -> {
                    cleanupCallState()
                }
            }
        }
    }

    private fun isEngineCallActive(): Boolean {
        val statusJson = try { host.engine?.getCallStatusJSON() } catch (_: Exception) { null }
        if (!statusJson.isNullOrBlank() && statusJson != "{}") {
            try {
                val obj = JSONObject(statusJson)
                if (!obj.optBoolean("is_active", false)) {
                    return false
                }
            } catch (_: Exception) {}
        }
        return true
    }

    override fun onCallAudioActivity(isMeSpeaking: Boolean, isPeerSpeaking: Boolean, myLevel: Long, peerLevel: Long) {
        host.uiState.update {
            it.copy(
                activeCall = it.activeCall.copy(
                    isMeSpeaking = isMeSpeaking,
                    isPeerSpeaking = isPeerSpeaking,
                    myLevel = myLevel.toInt(),
                    peerLevel = peerLevel.toInt()
                )
            )
        }
    }
}
