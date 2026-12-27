package org.nostr.golded.ui

import android.app.KeyguardManager
import android.content.Context
import android.content.Intent
import android.os.Build
import android.os.Bundle
import android.view.WindowManager
import androidx.activity.ComponentActivity
import androidx.activity.compose.setContent
import androidx.compose.animation.core.*
import androidx.compose.foundation.BorderStroke
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.shape.CutCornerShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.filled.Call
import androidx.compose.material.icons.filled.CallEnd
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Brush
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import mobile.Mobile
import org.nostr.golded.MainActivity
import org.nostr.golded.audio.AndroidAudioEngine
import org.nostr.golded.audio.CyberSoundFX
import org.nostr.golded.service.CallNotificationHelper
import org.nostr.golded.service.VoiceCallForegroundService
import org.nostr.golded.theme.*
import java.lang.ref.WeakReference

class IncomingCallActivity : ComponentActivity() {

    companion object {
        private var currentInstance: WeakReference<IncomingCallActivity>? = null

        fun dismiss() {
            try {
                currentInstance?.get()?.finish()
            } catch (_: Exception) {}
            currentInstance = null
        }
    }

    private var creationTimeMs: Long = 0L

    private val callEventListener = object : mobile.EventListener {
        override fun onNewMessage(area: String?, messageJSON: String?) {}
        override fun onIncomingDM(dmJSON: String?) {}
        override fun onIncomingFileOffer(offerJSON: String?) {}
        override fun onCallStateChanged(state: String?, peerNick: String?, duration: String?) {
            val s = state?.lowercase()?.trim() ?: ""
            if (s == "idle" || s == "connected" || s == "hangup" || s == "active") {
                runOnUiThread {
                    finish()
                }
            }
        }
        override fun onCallAudioActivity(isMeSpeaking: Boolean, isPeerSpeaking: Boolean, myLevel: Long, peerLevel: Long) {}
        override fun onP2PTransferUpdate(fileId: String?, status: String?, progress: Double, speed: String?) {}
        override fun onNetworkChanged(netName: String?, onionAddr: String?, torConnected: Boolean) {}
        override fun onLogMessage(level: String?, message: String?) {}
    }

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        creationTimeMs = System.currentTimeMillis()
        try {
            requestedOrientation = android.content.pm.ActivityInfo.SCREEN_ORIENTATION_PORTRAIT
        } catch (_: Exception) {}
        setupLockscreenWindow()

        try {
            Mobile.getEngine()?.registerListener(callEventListener)
        } catch (_: Exception) {}

        // Guard against stale/replayed incoming call intent or already ended call
        val isExplicitIntent = intent.getBooleanExtra("EXTRA_INCOMING_CALL", false)
        val engine = try { Mobile.getEngine() } catch (_: Exception) { null }
        val incJson = engine?.getIncomingCallJSON()
        var isActuallyIncoming = false
        var isPqcCall = intent.getBooleanExtra("EXTRA_IS_PQC", false)
        if (!incJson.isNullOrBlank()) {
            try {
                val obj = org.json.JSONObject(incJson)
                isActuallyIncoming = obj.optBoolean("is_incoming", false)
                if (obj.has("is_pqc")) {
                    isPqcCall = obj.optBoolean("is_pqc", isPqcCall)
                }
            } catch (_: Exception) {}
        }
        if (engine == null || !isActuallyIncoming) {
            CallNotificationHelper.dismissIncomingCallNotification(this)
            finish()
            return
        }

        currentInstance = WeakReference(this)

        val callerNick = intent.getStringExtra("EXTRA_CALLER_NICK")?.ifBlank { "Peer" } ?: "Peer"
        val callerPK = intent.getStringExtra("EXTRA_CALLER_PK") ?: ""
        val callMode = intent.getStringExtra("EXTRA_CALL_MODE") ?: "direct"

        setContent {
            NostrGoldEDTheme {
                val modeBadge = when (callMode) {
                    "tor" -> "🧅 TOR ONION · 33°"
                    "relay" -> "🌐 NOSTR RELAYS"
                    else -> "⚡ P2P DIRECT MESH"
                }
                val modeColor = when (callMode) {
                    "tor" -> GoldPrimary
                    "relay" -> Color(0xFF38BDF8)
                    else -> NeonEmerald
                }

                // Pulsing Glow Animation for 80s Cyberpunk / Esoteric Matrix effect
                val infiniteTransition = rememberInfiniteTransition(label = "pulse_glow")
                val glowAlpha by infiniteTransition.animateFloat(
                    initialValue = 0.45f,
                    targetValue = 1.0f,
                    animationSpec = infiniteRepeatable(
                        animation = tween(durationMillis = 750, easing = LinearEasing),
                        repeatMode = RepeatMode.Reverse
                    ),
                    label = "glow_alpha"
                )

                val nodeID = remember(callerPK, callerNick) {
                    if (callerPK.length >= 8) {
                        callerPK.take(8)
                    } else {
                        try {
                            val md5 = java.security.MessageDigest.getInstance("MD5")
                            val digest = md5.digest(callerNick.toByteArray())
                            digest.joinToString("") { "%02x".format(it) }.take(8)
                        } catch (_: Exception) {
                            "33a10f9b"
                        }
                    }
                }

                Box(
                    modifier = Modifier
                        .fillMaxSize()
                        .background(Color(0xFF070A09))
                        .padding(16.dp),
                    contentAlignment = Alignment.Center
                ) {
                    Surface(
                        modifier = Modifier
                            .fillMaxWidth()
                            .clip(CutCornerShape(topStart = 16.dp, bottomEnd = 16.dp, topEnd = 6.dp, bottomStart = 6.dp))
                            .border(
                                width = 1.5.dp,
                                brush = Brush.linearGradient(
                                    if (isPqcCall) {
                                        listOf(
                                            Color(0xFFA855F7).copy(alpha = glowAlpha),
                                            GoldPrimary.copy(alpha = glowAlpha),
                                            Color(0xFFA855F7).copy(alpha = 0.6f)
                                        )
                                    } else {
                                        listOf(
                                            GoldPrimary.copy(alpha = glowAlpha),
                                            NeonEmerald.copy(alpha = glowAlpha),
                                            GoldSecondary.copy(alpha = 0.6f)
                                        )
                                    }
                                ),
                                shape = CutCornerShape(topStart = 16.dp, bottomEnd = 16.dp, topEnd = 6.dp, bottomStart = 6.dp)
                            ),
                        color = Color(0xFF0A0D0C),
                        tonalElevation = 24.dp,
                        shadowElevation = 32.dp,
                        shape = CutCornerShape(topStart = 16.dp, bottomEnd = 16.dp, topEnd = 6.dp, bottomStart = 6.dp)
                    ) {
                        Column(
                            modifier = Modifier
                                .fillMaxWidth()
                                .background(
                                    Brush.verticalGradient(
                                        listOf(
                                            Color(0xFF0D1210),
                                            Color(0xFF060807)
                                        )
                                    )
                                )
                                .padding(16.dp)
                        ) {
                            // Top Bar: Masonic Lodge Emblem + Transport Security Badge
                            Row(
                                modifier = Modifier.fillMaxWidth(),
                                horizontalArrangement = Arrangement.SpaceBetween,
                                verticalAlignment = Alignment.CenterVertically
                            ) {
                                Text(
                                    text = if (isPqcCall) "⚛️ L/33/ · 33°" else "👁️‍🗨️ L/33/ · 33°",
                                    fontSize = 11.sp,
                                    fontFamily = FontFamily.Monospace,
                                    fontWeight = FontWeight.Black,
                                    color = if (isPqcCall) Color(0xFFA855F7) else GoldPrimary,
                                    letterSpacing = 0.5.sp,
                                    maxLines = 1,
                                    overflow = androidx.compose.ui.text.style.TextOverflow.Ellipsis
                                )
                                Row(
                                    verticalAlignment = Alignment.CenterVertically,
                                    horizontalArrangement = Arrangement.spacedBy(4.dp)
                                ) {
                                    if (isPqcCall) {
                                        Surface(
                                            color = Color(0xFFA855F7).copy(alpha = 0.18f),
                                            shape = RoundedCornerShape(4.dp),
                                            border = BorderStroke(0.8.dp, Color(0xFFA855F7).copy(alpha = 0.8f))
                                        ) {
                                            Text(
                                                text = "⚛️ PQC",
                                                fontSize = 9.sp,
                                                fontFamily = FontFamily.Monospace,
                                                fontWeight = FontWeight.Bold,
                                                color = Color(0xFFA855F7),
                                                modifier = Modifier.padding(horizontal = 5.dp, vertical = 2.dp)
                                            )
                                        }
                                    }
                                    Surface(
                                        color = modeColor.copy(alpha = 0.12f),
                                        shape = RoundedCornerShape(4.dp),
                                        border = BorderStroke(0.5.dp, modeColor.copy(alpha = 0.6f))
                                    ) {
                                        val shortBadge = when (callMode) {
                                            "tor" -> "🧅 TOR"
                                            "relay" -> "🌐 RELAY"
                                            else -> "⚡ P2P"
                                        }
                                        Text(
                                            text = shortBadge,
                                            fontSize = 9.sp,
                                            fontFamily = FontFamily.Monospace,
                                            fontWeight = FontWeight.Bold,
                                            color = modeColor,
                                            modifier = Modifier.padding(horizontal = 5.dp, vertical = 2.dp)
                                        )
                                    }
                                }
                            }

                            Spacer(modifier = Modifier.height(14.dp))

                            // Middle: Cyber-Seal Avatar + Caller Data
                            Row(
                                modifier = Modifier.fillMaxWidth(),
                                verticalAlignment = Alignment.CenterVertically
                            ) {
                                // Sacred Geometry / Masonic Hexagonal Avatar Box
                                Box(
                                    modifier = Modifier
                                        .size(50.dp)
                                        .clip(CutCornerShape(10.dp))
                                        .background(Color(0xFF0F1713))
                                        .border(
                                            width = 1.5.dp,
                                            brush = Brush.sweepGradient(
                                                if (isPqcCall) {
                                                    listOf(Color(0xFFA855F7), GoldPrimary, Color(0xFFA855F7))
                                                } else {
                                                    listOf(NeonEmerald, GoldPrimary, NeonEmerald)
                                                }
                                            ),
                                            shape = CutCornerShape(10.dp)
                                        ),
                                    contentAlignment = Alignment.Center
                                ) {
                                    Text(
                                        text = callerNick.take(2).uppercase().ifBlank { "🗝️" },
                                        color = if (isPqcCall) Color(0xFFA855F7) else NeonEmerald,
                                        fontSize = 17.sp,
                                        fontWeight = FontWeight.Black,
                                        fontFamily = FontFamily.Monospace
                                    )
                                    // Small 33° or PQC degree marker in bottom corner
                                    Box(
                                        modifier = Modifier
                                            .align(Alignment.BottomEnd)
                                            .padding(2.dp)
                                            .clip(RoundedCornerShape(2.dp))
                                            .background(if (isPqcCall) Color(0xFFA855F7) else GoldPrimary)
                                            .padding(horizontal = 2.dp)
                                    ) {
                                        Text(
                                            text = if (isPqcCall) "PQC" else "33°",
                                            fontSize = 7.sp,
                                            fontWeight = FontWeight.Bold,
                                            fontFamily = FontFamily.Monospace,
                                            color = Color.Black
                                        )
                                    }
                                }

                                Spacer(modifier = Modifier.width(12.dp))

                                Column(modifier = Modifier.weight(1f)) {
                                    Text(
                                        text = callerNick,
                                        fontSize = 17.sp,
                                        fontFamily = FontFamily.Monospace,
                                        fontWeight = FontWeight.Black,
                                        color = TextPrimary,
                                        maxLines = 1,
                                        overflow = androidx.compose.ui.text.style.TextOverflow.Ellipsis
                                    )
                                    Spacer(modifier = Modifier.height(2.dp))
                                    Text(
                                        text = "ID: $nodeID",
                                        fontSize = 10.sp,
                                        fontFamily = FontFamily.Monospace,
                                        fontWeight = FontWeight.Medium,
                                        color = if (isPqcCall) Color(0xFFA855F7) else GoldSecondary,
                                        maxLines = 1,
                                        overflow = androidx.compose.ui.text.style.TextOverflow.Ellipsis
                                    )
                                    Text(
                                        text = "Secure voice stream",
                                        fontSize = 9.5.sp,
                                        fontFamily = FontFamily.Monospace,
                                        color = if (isPqcCall) Color(0xFFA855F7).copy(alpha = 0.8f) else TextSecondary,
                                        maxLines = 1,
                                        overflow = androidx.compose.ui.text.style.TextOverflow.Ellipsis
                                    )
                                }
                            }

                            Spacer(modifier = Modifier.height(12.dp))

                            // Cryptographic Oscilloscope Waveform & Handshake Banner
                            Surface(
                                modifier = Modifier.fillMaxWidth(),
                                color = Color(0xFF060A08),
                                shape = RoundedCornerShape(6.dp),
                                border = BorderStroke(
                                    0.5.dp,
                                    if (isPqcCall) Color(0xFFA855F7).copy(alpha = 0.5f) else NeonEmerald.copy(alpha = 0.3f)
                                )
                            ) {
                                Row(
                                    modifier = Modifier
                                        .fillMaxWidth()
                                        .padding(horizontal = 8.dp, vertical = 5.dp),
                                    horizontalArrangement = Arrangement.SpaceBetween,
                                    verticalAlignment = Alignment.CenterVertically
                                ) {
                                    Text(
                                        text = if (isPqcCall) "▶ ∿ ∿ QUANTUM STREAM ∿ ∿" else "▶ ∿ ∿ SECURE STREAM ∿ ∿",
                                        fontSize = 9.sp,
                                        fontFamily = FontFamily.Monospace,
                                        fontWeight = FontWeight.Bold,
                                        color = if (isPqcCall) Color(0xFFA855F7).copy(alpha = glowAlpha) else NeonEmerald.copy(alpha = glowAlpha),
                                        modifier = Modifier.weight(1f, fill = false),
                                        maxLines = 1,
                                        overflow = androidx.compose.ui.text.style.TextOverflow.Ellipsis
                                    )
                                    Spacer(modifier = Modifier.width(6.dp))
                                    Text(
                                        text = if (isPqcCall) "FIPS-203" else "ZERO-LOG",
                                        fontSize = 8.sp,
                                        fontFamily = FontFamily.Monospace,
                                        fontWeight = FontWeight.Black,
                                        color = if (isPqcCall) Color(0xFFA855F7) else GoldPrimary,
                                        modifier = Modifier
                                            .clip(RoundedCornerShape(2.dp))
                                            .background(
                                                (if (isPqcCall) Color(0xFFA855F7) else GoldPrimary).copy(alpha = 0.18f)
                                            )
                                            .padding(horizontal = 4.dp, vertical = 1.dp)
                                    )
                                }
                            }

                            Spacer(modifier = Modifier.height(14.dp))

                            // Retro-Terminal Action Buttons
                            Row(
                                modifier = Modifier.fillMaxWidth(),
                                horizontalArrangement = Arrangement.spacedBy(10.dp)
                            ) {
                                // 🔴 SEVER LINK / DECLINE
                                Button(
                                    onClick = { declineCall() },
                                    modifier = Modifier
                                        .weight(1f)
                                        .height(46.dp),
                                    shape = CutCornerShape(topStart = 8.dp, bottomEnd = 8.dp),
                                    colors = ButtonDefaults.buttonColors(
                                        containerColor = Color(0xFF2A0D0D)
                                    ),
                                    border = BorderStroke(1.dp, Color(0xFFEF4444)),
                                    contentPadding = PaddingValues(horizontal = 6.dp, vertical = 0.dp)
                                ) {
                                    Icon(
                                        imageVector = Icons.Default.CallEnd,
                                        contentDescription = "Decline",
                                        tint = Color(0xFFF87171),
                                        modifier = Modifier.size(18.dp)
                                    )
                                    Spacer(modifier = Modifier.width(4.dp))
                                    Text(
                                        text = "[ ✕ DECLINE ]",
                                        fontSize = 11.sp,
                                        fontFamily = FontFamily.Monospace,
                                        fontWeight = FontWeight.Bold,
                                        color = Color(0xFFFCA5A5)
                                    )
                                }

                                // 🟢 DECRYPT & CONNECT / ACCEPT
                                Button(
                                    onClick = { acceptCall(callerNick) },
                                    modifier = Modifier
                                        .weight(1f)
                                        .height(46.dp),
                                    shape = CutCornerShape(topStart = 8.dp, bottomEnd = 8.dp),
                                    colors = ButtonDefaults.buttonColors(
                                        containerColor = NeonEmerald.copy(alpha = 0.25f)
                                    ),
                                    border = BorderStroke(
                                        width = 1.5.dp,
                                        brush = Brush.horizontalGradient(
                                            listOf(NeonEmerald, GoldPrimary.copy(alpha = glowAlpha))
                                        )
                                    ),
                                    contentPadding = PaddingValues(horizontal = 6.dp, vertical = 0.dp)
                                ) {
                                    Icon(
                                        imageVector = Icons.Default.Call,
                                        contentDescription = "Accept",
                                        tint = NeonEmerald,
                                        modifier = Modifier.size(18.dp)
                                    )
                                    Spacer(modifier = Modifier.width(4.dp))
                                    Text(
                                        text = "[ ⚡ ACCEPT ]",
                                        fontSize = 11.sp,
                                        fontFamily = FontFamily.Monospace,
                                        fontWeight = FontWeight.Black,
                                        color = NeonEmerald
                                    )
                                }
                            }
                        }
                    }
                }
            }
        }
    }

    private fun setupLockscreenWindow() {
        try {
            if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.O_MR1) {
                setShowWhenLocked(true)
                setTurnScreenOn(true)
            }
            @Suppress("DEPRECATION")
            window.addFlags(
                WindowManager.LayoutParams.FLAG_SHOW_WHEN_LOCKED or
                WindowManager.LayoutParams.FLAG_TURN_SCREEN_ON or
                WindowManager.LayoutParams.FLAG_DISMISS_KEYGUARD or
                WindowManager.LayoutParams.FLAG_KEEP_SCREEN_ON
            )
        } catch (_: Exception) {}
    }

    private fun acceptCall(callerNick: String) {
        CallNotificationHelper.dismissIncomingCallNotification(this)

        // Dismiss Keyguard so user smoothly lands on the call
        try {
            val keyguardManager = getSystemService(Context.KEYGUARD_SERVICE) as? KeyguardManager
            if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.O) {
                keyguardManager?.requestDismissKeyguard(this, null)
            }
        } catch (_: Exception) {}

        // Launch MainActivity with Accept action
        val mainIntent = Intent(this, MainActivity::class.java).apply {
            action = CallNotificationHelper.ACTION_ACCEPT_CALL
            putExtra("EXTRA_CALLER_NICK", callerNick)
            flags = Intent.FLAG_ACTIVITY_NEW_TASK or
                    Intent.FLAG_ACTIVITY_SINGLE_TOP or
                    Intent.FLAG_ACTIVITY_CLEAR_TOP
        }
        startActivity(mainIntent)
        finish()
    }

    private fun declineCall() {
        CallNotificationHelper.dismissIncomingCallNotification(this)
        try {
            Mobile.getEngine()?.endVoiceCall()
        } catch (_: Exception) {}
        finish()
    }

    override fun onResume() {
        super.onResume()
        val isRecent = (System.currentTimeMillis() - creationTimeMs) < 4000L
        if (!isRecent) {
            val engine = try { Mobile.getEngine() } catch (_: Exception) { null }
            val incJson = engine?.getIncomingCallJSON()
            var isActuallyIncoming = false
            if (!incJson.isNullOrBlank()) {
                try {
                    val obj = org.json.JSONObject(incJson)
                    isActuallyIncoming = obj.optBoolean("is_incoming", false)
                } catch (_: Exception) {}
            }
            if (engine != null && !isActuallyIncoming) {
                CallNotificationHelper.dismissIncomingCallNotification(this)
                finish()
            }
        }
    }

    override fun onNewIntent(intent: Intent?) {
        super.onNewIntent(intent)
        setIntent(intent)
        setupLockscreenWindow()
        val engine = try { Mobile.getEngine() } catch (_: Exception) { null }
        val incJson = engine?.getIncomingCallJSON()
        var isActuallyIncoming = false
        if (!incJson.isNullOrBlank()) {
            try {
                val obj = org.json.JSONObject(incJson)
                isActuallyIncoming = obj.optBoolean("is_incoming", false)
            } catch (_: Exception) {}
        }
        if (engine == null || !isActuallyIncoming) {
            CallNotificationHelper.dismissIncomingCallNotification(this)
            finish()
        }
    }

    override fun onDestroy() {
        super.onDestroy()
        try {
            Mobile.getEngine()?.unregisterListener(callEventListener)
        } catch (_: Exception) {}
        if (currentInstance?.get() == this) {
            currentInstance = null
        }
    }
}
