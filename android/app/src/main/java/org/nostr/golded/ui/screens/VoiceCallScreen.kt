package org.nostr.golded.ui.screens

import android.Manifest
import android.content.pm.PackageManager
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.animation.animateColorAsState
import androidx.compose.foundation.BorderStroke
import androidx.compose.foundation.Canvas
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.filled.*
import androidx.compose.material3.*
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.graphics.Color
import kotlinx.coroutines.delay
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import androidx.core.content.ContextCompat
import org.nostr.golded.theme.*
import org.nostr.golded.ui.components.AudioEqualizerBars
import org.nostr.golded.viewmodel.VoiceCallState

@Composable
fun VoiceCallScreen(
    callState: VoiceCallState,
    onToggleMute: () -> Unit,
    onToggleSpeakerphone: () -> Unit = {},
    onCycleScrambler: () -> Unit = {},
    onToggleForcedCodec: () -> Unit = {},
    onToggleASCIIVideo: () -> Unit = {},
    onHangup: () -> Unit,
    onMinimize: () -> Unit = {},
    onCycleRelay: () -> Unit = {},
    modifier: Modifier = Modifier
) {
    val context = LocalContext.current
    val cameraPermLauncher = rememberLauncherForActivityResult(
        ActivityResultContracts.RequestPermission()
    ) { granted ->
        if (granted) onToggleASCIIVideo()
    }
    val onASCIIToggle: () -> Unit = {
        if (ContextCompat.checkSelfPermission(context, Manifest.permission.CAMERA) == PackageManager.PERMISSION_GRANTED) {
            onToggleASCIIVideo()
        } else {
            cameraPermLauncher.launch(Manifest.permission.CAMERA)
        }
    }
    val isBothSpeaking = callState.isMeSpeaking && callState.isPeerSpeaking

    val meBorderColor by animateColorAsState(
        targetValue = when {
            isBothSpeaking -> GoldPrimary
            callState.isMeSpeaking -> NeonEmerald
            else -> SurfaceCardBorder
        },
        label = "meBorder"
    )

    val peerBorderColor by animateColorAsState(
        targetValue = when {
            isBothSpeaking -> GoldPrimary
            callState.isPeerSpeaking -> NeonCyan
            else -> SurfaceCardBorder
        },
        label = "peerBorder"
    )

    val hasRemoteVideo = callState.asciiReceiving && !callState.asciiFrame.isNullOrBlank()
    val hasSelfVideo = callState.asciiEnabled && !callState.asciiSelfFrame.isNullOrBlank()
    val isVideoMode = hasRemoteVideo || hasSelfVideo

    val topHeader: @Composable () -> Unit = {
        Row(
            modifier = Modifier
                .fillMaxWidth()
                .then(
                    if (isVideoMode) {
                        Modifier
                            .background(Color(0xCC0D1117))
                            .padding(horizontal = 16.dp, vertical = 12.dp)
                    } else {
                        Modifier.padding(top = 16.dp)
                    }
                ),
            horizontalArrangement = Arrangement.SpaceBetween,
            verticalAlignment = Alignment.CenterVertically
        ) {
            val headerTitle = when {
                callState.isPQC -> "⚛️ Secure Call"
                callState.mode.lowercase().contains("relay") -> "Secure Call (Relay)"
                callState.mode.lowercase().contains("tor") -> "Secure Call (Tor)"
                callState.mode.lowercase().contains("direct") -> "Direct P2P Call"
                else -> "Secure Call"
            }
            val headerColor = when {
                callState.isPQC -> Color(0xFFA855F7)
                callState.mode.lowercase().contains("tor") -> GoldPrimary
                callState.mode.lowercase().contains("relay") -> Color(0xFF38BDF8)
                else -> NeonEmerald
            }

            Row(verticalAlignment = Alignment.CenterVertically) {
                IconButton(
                    onClick = onMinimize,
                    modifier = Modifier.size(36.dp)
                ) {
                    Icon(
                        imageVector = Icons.Default.KeyboardArrowDown,
                        contentDescription = "Minimize call",
                        tint = GoldPrimary
                    )
                }
                Spacer(modifier = Modifier.width(4.dp))
                Icon(
                    imageVector = Icons.Default.Shield,
                    contentDescription = "Encrypted",
                    tint = headerColor,
                    modifier = Modifier.size(22.dp)
                )
                Spacer(modifier = Modifier.width(6.dp))
                Text(
                    text = headerTitle,
                    fontSize = 14.sp,
                    fontFamily = FontFamily.Monospace,
                    fontWeight = FontWeight.Bold,
                    color = headerColor
                )
            }

            Text(
                text = callState.durationFormatted,
                fontSize = 18.sp,
                fontFamily = FontFamily.Monospace,
                fontWeight = FontWeight.Bold,
                color = GoldSecondary
            )
        }
    }

    val controlsBar: @Composable () -> Unit = {
        val isScramblerActive = callState.scramblerMode != "off" && callState.scramblerMode.isNotBlank()
        val (scramblerIcon, scramblerLabel, scramblerColor) = when (callState.scramblerMode) {
            "deep" -> Triple(Icons.Default.GraphicEq, "Cyber-bass", Color(0xFFA855F7))
            "female" -> Triple(Icons.Default.Face, "Female", Color(0xFFEC4899))
            else -> Triple(Icons.Default.Security, "Normal", TextSecondary)
        }

        Column(
            modifier = Modifier
                .fillMaxWidth()
                .then(
                    if (isVideoMode) {
                        Modifier
                            .padding(horizontal = 12.dp, vertical = 12.dp)
                            .clip(RoundedCornerShape(20.dp))
                            .background(Color(0xCC0D1117))
                            .border(1.dp, NeonEmerald.copy(alpha = 0.25f), RoundedCornerShape(20.dp))
                            .padding(vertical = 10.dp, horizontal = 8.dp)
                    } else {
                        Modifier.padding(bottom = 16.dp)
                    }
                ),
            verticalArrangement = Arrangement.spacedBy(12.dp)
        ) {
            // Row 1: Mute, Speaker, Camera (ASCII)
            Row(
                modifier = Modifier.fillMaxWidth(),
                horizontalArrangement = Arrangement.SpaceEvenly,
                verticalAlignment = Alignment.CenterVertically
            ) {
                CallControlButton(
                    icon = if (callState.isMuted) Icons.Default.MicOff else Icons.Default.Mic,
                    label = if (callState.isMuted) "Unmute" else "Mute Mic",
                    bgColor = if (callState.isMuted) HangupRed.copy(alpha = 0.2f) else SurfaceCard,
                    borderColor = if (callState.isMuted) HangupRed else SurfaceCardBorder,
                    iconTint = if (callState.isMuted) HangupRed else TextPrimary,
                    labelColor = TextSecondary,
                    onClick = onToggleMute
                )
                CallControlButton(
                    icon = if (callState.isSpeakerphoneOn) Icons.Default.VolumeUp else Icons.Default.VolumeMute,
                    label = if (callState.isSpeakerphoneOn) "Speaker" else "Earpiece",
                    bgColor = if (callState.isSpeakerphoneOn) NeonEmerald.copy(alpha = 0.2f) else SurfaceCard,
                    borderColor = if (callState.isSpeakerphoneOn) NeonEmerald else SurfaceCardBorder,
                    iconTint = if (callState.isSpeakerphoneOn) NeonEmerald else TextPrimary,
                    labelColor = if (callState.isSpeakerphoneOn) NeonEmerald else TextSecondary,
                    onClick = onToggleSpeakerphone
                )
                CallControlButton(
                    icon = Icons.Default.Videocam,
                    label = if (callState.asciiEnabled) "Cam ON" else "Camera",
                    bgColor = if (callState.asciiEnabled) NeonEmerald.copy(alpha = 0.25f) else Color(0xFF031208),
                    borderColor = if (callState.asciiEnabled) NeonEmerald else SurfaceCardBorder,
                    iconTint = if (callState.asciiEnabled) NeonEmerald else TextPrimary,
                    labelColor = if (callState.asciiEnabled) NeonEmerald else TextSecondary,
                    onClick = onASCIIToggle
                )
            }

            // Row 2: Scrambler, Codec2, Hangup
            Row(
                modifier = Modifier.fillMaxWidth(),
                horizontalArrangement = Arrangement.SpaceEvenly,
                verticalAlignment = Alignment.CenterVertically
            ) {
                CallControlButton(
                    icon = scramblerIcon,
                    label = scramblerLabel,
                    bgColor = if (isScramblerActive) scramblerColor.copy(alpha = 0.22f) else SurfaceCard,
                    borderColor = if (isScramblerActive) scramblerColor else SurfaceCardBorder,
                    iconTint = if (isScramblerActive) scramblerColor else TextPrimary,
                    labelColor = if (isScramblerActive) scramblerColor else TextSecondary,
                    onClick = onCycleScrambler
                )
                CallControlButton(
                    icon = Icons.Default.Radio,
                    label = if (callState.forcedCodec) "Codec2 1.2k" else "Opus HD",
                    bgColor = if (callState.forcedCodec) GoldPrimary.copy(alpha = 0.25f) else SurfaceCard,
                    borderColor = if (callState.forcedCodec) GoldPrimary else SurfaceCardBorder,
                    iconTint = if (callState.forcedCodec) GoldPrimary else TextPrimary,
                    labelColor = if (callState.forcedCodec) GoldPrimary else TextSecondary,
                    onClick = onToggleForcedCodec
                )
                CallControlButton(
                    icon = Icons.Default.CallEnd,
                    label = if (callState.isCaller && !callState.isAnswered) "Cancel" else "End",
                    bgColor = HangupRed,
                    borderColor = HangupRed,
                    iconTint = TextPrimary,
                    labelColor = TextSecondary,
                    onClick = onHangup
                )
            }
        }
    }

    if (isVideoMode) {
        Column(
            modifier = modifier
                .fillMaxSize()
                .background(Color(0xFF020603)),
            horizontalAlignment = Alignment.CenterHorizontally
        ) {
            topHeader()

            // Video Stage pushed to the top; takes available space above controls without overlap
            val mainFrame = if (hasRemoteVideo) callState.asciiFrame!! else callState.asciiSelfFrame!!
            BoxWithConstraints(
                modifier = Modifier
                    .weight(1f)
                    .fillMaxWidth()
                    .padding(horizontal = 10.dp, vertical = 6.dp),
                contentAlignment = Alignment.TopCenter
            ) {
                val cellFontSp = (maxWidth.value / (96f * 0.62f)).coerceIn(3.5f, 9.5f)
                Box(
                    modifier = Modifier
                        .fillMaxWidth()
                        .clip(RoundedCornerShape(16.dp))
                        .background(Color(0xFF030A05))
                        .border(1.dp, NeonEmerald.copy(alpha = 0.55f), RoundedCornerShape(16.dp))
                        .padding(vertical = 10.dp, horizontal = 6.dp),
                    contentAlignment = Alignment.Center
                ) {
                    MatrixRainBackdrop(
                        modifier = Modifier.matchParentSize()
                    )
                    Text(
                        text = mainFrame,
                        fontSize = cellFontSp.sp,
                        lineHeight = (cellFontSp * 1.15f).sp,
                        fontFamily = FontFamily.Monospace,
                        color = NeonEmerald,
                        softWrap = false,
                        textAlign = TextAlign.Center
                    )

                    // Small corner self-preview ONLY when both peer and self are streaming
                    if (hasRemoteVideo && hasSelfVideo) {
                        Box(
                            modifier = Modifier
                                .align(Alignment.TopEnd)
                                .padding(4.dp)
                                .clip(RoundedCornerShape(10.dp))
                                .background(Color(0xE6020603))
                                .border(1.dp, NeonEmerald.copy(alpha = 0.8f), RoundedCornerShape(10.dp))
                                .padding(5.dp)
                        ) {
                            Text(
                                text = callState.asciiSelfFrame!!,
                                fontSize = 2.1.sp,
                                lineHeight = 2.4.sp,
                                fontFamily = FontFamily.Monospace,
                                color = NeonEmerald,
                                softWrap = false
                            )
                        }
                    }
                }
            }

            controlsBar()
        }
        return
    }

    Column(
        modifier = modifier
            .fillMaxSize()
            .background(BackgroundDark)
            .padding(20.dp),
        horizontalAlignment = Alignment.CenterHorizontally,
        verticalArrangement = Arrangement.SpaceBetween
    ) {
        topHeader()

        // Center Stage: Dual Speakers
        Column(
            modifier = Modifier.fillMaxWidth(),
            horizontalAlignment = Alignment.CenterHorizontally
        ) {
            // Speaker "ME"
            Column(
                modifier = Modifier
                    .fillMaxWidth()
                    .clip(RoundedCornerShape(16.dp))
                    .background(SurfaceDark)
                    .border(2.dp, meBorderColor, RoundedCornerShape(16.dp))
                    .padding(16.dp),
                horizontalAlignment = Alignment.CenterHorizontally
            ) {
                Row(
                    modifier = Modifier.fillMaxWidth(),
                    verticalAlignment = Alignment.CenterVertically
                ) {
                    Box(
                        modifier = Modifier
                            .size(36.dp)
                            .clip(CircleShape)
                            .background(if (callState.isMuted) MuteInactive else NeonEmerald.copy(alpha = 0.2f)),
                        contentAlignment = Alignment.Center
                    ) {
                        Icon(
                            imageVector = if (callState.isMuted) Icons.Default.MicOff else Icons.Default.Mic,
                            contentDescription = "Mic",
                            tint = if (callState.isMuted) TextMuted else NeonEmerald,
                            modifier = Modifier.size(20.dp)
                        )
                    }
                    Spacer(modifier = Modifier.width(12.dp))
                    Column {
                        Text(
                            text = if (callState.myNick.isNotBlank()) callState.myNick else "Me",
                            fontSize = 16.sp,
                            fontFamily = FontFamily.Monospace,
                            fontWeight = FontWeight.Bold,
                            color = TextPrimary
                        )
                        val scramblerBadge = when (callState.scramblerMode) {
                            "deep" -> " · 🎭 Cyber-bass"
                            "female" -> " · 👩 Female"
                            else -> ""
                        }
                        Text(
                            text = (if (callState.isMuted) "Microphone muted" else if (callState.isMeSpeaking) "Speaking..." else "On air") + scramblerBadge,
                            fontSize = 12.sp,
                            fontFamily = FontFamily.Monospace,
                            color = if (callState.scramblerMode != "off" && callState.scramblerMode.isNotBlank()) Color(0xFFA855F7) else if (callState.isMeSpeaking) NeonEmerald else TextMuted
                        )
                    }
                }

                Spacer(modifier = Modifier.height(12.dp))

                AudioEqualizerBars(
                    isSpeaking = callState.isMeSpeaking && !callState.isMuted,
                    level = callState.myLevel,
                    accentColor = if (isBothSpeaking) GoldPrimary else NeonEmerald
                )
            }

            // Audio Bridge Connector & Traffic Routing Schema
            Column(
                modifier = Modifier
                    .padding(vertical = 10.dp)
                    .fillMaxWidth()
                    .clip(RoundedCornerShape(12.dp))
                    .background(SurfaceCard.copy(alpha = 0.85f))
                    .border(1.dp, GoldPrimary.copy(alpha = 0.35f), RoundedCornerShape(12.dp))
                    .padding(horizontal = 14.dp, vertical = 8.dp),
                horizontalAlignment = Alignment.CenterHorizontally
            ) {
                Row(
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.Center
                ) {
                    Icon(
                        imageVector = Icons.Default.SyncAlt,
                        contentDescription = "Traffic Route",
                        tint = NeonEmerald,
                        modifier = Modifier.size(15.dp)
                    )
                    Spacer(modifier = Modifier.width(6.dp))
                    Text(
                        text = "TRAFFIC ROUTE",
                        fontSize = 10.sp,
                        fontFamily = FontFamily.Monospace,
                        fontWeight = FontWeight.Bold,
                        color = NeonEmerald,
                        letterSpacing = 1.sp
                    )
                }
                Spacer(modifier = Modifier.height(4.dp))
                Text(
                    text = if (callState.routeSchema.isNotBlank()) callState.routeSchema else callState.mode,
                    fontSize = 12.sp,
                    fontFamily = FontFamily.Monospace,
                    fontWeight = FontWeight.SemiBold,
                    color = GoldPrimary,
                    textAlign = TextAlign.Center
                )

                if (callState.isPQC) {
                    Spacer(modifier = Modifier.height(4.dp))
                    Surface(
                        color = Color(0xFFA855F7).copy(alpha = 0.15f),
                        shape = RoundedCornerShape(4.dp),
                        border = BorderStroke(0.5.dp, Color(0xFFA855F7).copy(alpha = 0.6f))
                    ) {
                        Text(
                            text = "⚛️ Secure connection",
                            fontSize = 9.sp,
                            fontFamily = FontFamily.Monospace,
                            fontWeight = FontWeight.Bold,
                            color = Color(0xFFA855F7),
                            modifier = Modifier.padding(horizontal = 6.dp, vertical = 2.dp)
                        )
                    }
                }

                val isRelayMode = callState.routeSchema.contains("Relay", ignoreCase = true) ||
                        callState.routeSchema.contains("wss:", ignoreCase = true) ||
                        callState.mode.contains("relay", ignoreCase = true)
                if (isRelayMode) {
                    Spacer(modifier = Modifier.height(8.dp))
                    OutlinedButton(
                        onClick = onCycleRelay,
                        shape = RoundedCornerShape(8.dp),
                        border = BorderStroke(1.dp, NeonEmerald.copy(alpha = 0.6f)),
                        colors = ButtonDefaults.outlinedButtonColors(
                            containerColor = SurfaceDark.copy(alpha = 0.85f),
                            contentColor = NeonEmerald
                        ),
                        contentPadding = PaddingValues(horizontal = 12.dp, vertical = 2.dp),
                        modifier = Modifier.height(30.dp)
                    ) {
                        Icon(
                            imageVector = Icons.Default.Refresh,
                            contentDescription = "Switch relay",
                            tint = NeonEmerald,
                            modifier = Modifier.size(14.dp)
                        )
                        Spacer(modifier = Modifier.width(6.dp))
                        Text(
                            text = "Switch relay",
                            fontSize = 11.sp,
                            fontFamily = FontFamily.Monospace,
                            fontWeight = FontWeight.Bold,
                            color = NeonEmerald
                        )
                    }
                }
            }

            // Speaker "PEER"
            Column(
                modifier = Modifier
                    .fillMaxWidth()
                    .clip(RoundedCornerShape(16.dp))
                    .background(SurfaceDark)
                    .border(2.dp, peerBorderColor, RoundedCornerShape(16.dp))
                    .padding(16.dp),
                horizontalAlignment = Alignment.CenterHorizontally
            ) {
                Row(
                    modifier = Modifier.fillMaxWidth(),
                    verticalAlignment = Alignment.CenterVertically
                ) {
                    Box(
                        modifier = Modifier
                            .size(36.dp)
                            .clip(CircleShape)
                            .background(NeonCyan.copy(alpha = 0.2f)),
                        contentAlignment = Alignment.Center
                    ) {
                        Icon(
                            imageVector = Icons.Default.VolumeUp,
                            contentDescription = "Speaker",
                            tint = NeonCyan,
                            modifier = Modifier.size(20.dp)
                        )
                    }
                    Spacer(modifier = Modifier.width(12.dp))
                    Column {
                        Text(
                            text = if (callState.peerNick.isNotBlank()) callState.peerNick else "Peer",
                            fontSize = 16.sp,
                            fontFamily = FontFamily.Monospace,
                            fontWeight = FontWeight.Bold,
                            color = TextPrimary
                        )
                        val peerStatusText = when {
                            callState.isCaller && !callState.isAnswered -> "⏳ Waiting for peer to answer..."
                            callState.isPeerSpeaking -> "🔊 Peer is speaking..."
                            else -> "🎧 Listening"
                        }
                        Text(
                            text = peerStatusText,
                            fontSize = 12.sp,
                            fontFamily = FontFamily.Monospace,
                            color = if (callState.isPeerSpeaking) NeonCyan else if (callState.isCaller && !callState.isAnswered) GoldPrimary else TextMuted
                        )
                    }
                }

                Spacer(modifier = Modifier.height(12.dp))

                AudioEqualizerBars(
                    isSpeaking = callState.isPeerSpeaking,
                    level = callState.peerLevel,
                    accentColor = if (isBothSpeaking) GoldPrimary else NeonCyan
                )
            }
        }

        controlsBar()
    }
}

@Composable
private fun CallControlButton(
    icon: androidx.compose.ui.graphics.vector.ImageVector,
    label: String,
    bgColor: Color,
    borderColor: Color,
    iconTint: Color,
    labelColor: Color,
    onClick: () -> Unit
) {
    Column(
        horizontalAlignment = Alignment.CenterHorizontally,
        modifier = Modifier.width(84.dp)
    ) {
        IconButton(
            onClick = onClick,
            modifier = Modifier
                .size(54.dp)
                .clip(CircleShape)
                .background(bgColor)
                .border(1.dp, borderColor, CircleShape)
        ) {
            Icon(
                imageVector = icon,
                contentDescription = label,
                tint = iconTint
            )
        }
        Spacer(modifier = Modifier.height(5.dp))
        Text(
            text = label,
            fontSize = 11.sp,
            fontFamily = FontFamily.Monospace,
            color = labelColor,
            maxLines = 1
        )
    }
}

@Composable
private fun MatrixRainBackdrop(modifier: Modifier = Modifier) {
    val colCount = 24
    var tick by remember { mutableStateOf(0) }
    val offsets = remember { FloatArray(colCount) { ((it * 37) % 100) / 100f } }
    val speeds = remember { FloatArray(colCount) { 0.015f + ((it * 13) % 7) * 0.004f } }

    LaunchedEffect(Unit) {
        while (true) {
            delay(75L)
            for (i in 0 until colCount) {
                offsets[i] = (offsets[i] + speeds[i]) % 1.25f
            }
            tick++
        }
    }

    Canvas(modifier = modifier) {
        @Suppress("UNUSED_EXPRESSION")
        tick
        val colW = size.width / colCount
        val trailLen = size.height * 0.22f
        for (i in 0 until colCount) {
            val x = (i + 0.5f) * colW
            val headY = offsets[i] * size.height
            val tailY = (headY - trailLen).coerceAtLeast(0f)
            if (headY > 0f && tailY < size.height) {
                drawLine(
                    color = Color(0x2233FF66),
                    start = Offset(x, tailY),
                    end = Offset(x, headY.coerceAtMost(size.height)),
                    strokeWidth = 2.5f
                )
                if (headY <= size.height) {
                    drawCircle(
                        color = Color(0x3886EFAC),
                        radius = 2.2f,
                        center = Offset(x, headY)
                    )
                }
            }
        }
    }
}
