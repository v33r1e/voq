package org.nostr.golded.ui.components

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import org.nostr.golded.R
import org.nostr.golded.theme.*
import org.nostr.golded.util.VideoCompressionPolicy
import org.nostr.golded.util.VideoMetadata
import org.nostr.golded.util.VideoQualityPreset
import org.nostr.golded.viewmodel.PendingBlockedBlossomDownload

private fun formatBytesShort(bytes: Long): String {
    if (bytes <= 0L) return "0 B"
    val units = arrayOf("B", "KB", "MB", "GB")
    var v = bytes.toDouble()
    var i = 0
    while (v >= 1024.0 && i < units.size - 1) {
        v /= 1024.0
        i++
    }
    return String.format(java.util.Locale.US, "%.1f %s", v, units[i])
}

@Composable
fun VideoQualityPickerDialog(
    fileName: String,
    meta: VideoMetadata,
    blossomStatus: String,
    blossomReachableCount: Int,
    blossomTotalCount: Int,
    defaultRelayOnly: Boolean,
    onDismiss: () -> Unit,
    onConfirm: (preset: VideoQualityPreset, useRelayOnly: Boolean) -> Unit
) {
    var selectedPreset by remember { mutableStateOf(VideoQualityPreset.HD_720P) }
    var useRelayOnly by remember { mutableStateOf(defaultRelayOnly) }

    AlertDialog(
        onDismissRequest = onDismiss,
        containerColor = SurfaceDark,
        title = {
            Column {
                Text(
                    text = stringResource(R.string.video_quality_dialog_title),
                    color = GoldPrimary,
                    fontFamily = FontFamily.Monospace,
                    fontWeight = FontWeight.Bold,
                    fontSize = 15.sp
                )
                Spacer(modifier = Modifier.height(2.dp))
                Text(
                    text = "$fileName (${formatBytesShort(meta.fileSizeBytes)})",
                    color = TextMuted,
                    fontFamily = FontFamily.Monospace,
                    fontSize = 11.sp
                )
            }
        },
        text = {
            Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
                val options = listOf(
                    Triple(VideoQualityPreset.HD_720P, stringResource(R.string.video_quality_720p), VideoCompressionPolicy.estimateCompressedSizeBytes(VideoQualityPreset.HD_720P, meta)),
                    Triple(VideoQualityPreset.SD_480P, stringResource(R.string.video_quality_480p), VideoCompressionPolicy.estimateCompressedSizeBytes(VideoQualityPreset.SD_480P, meta)),
                    Triple(VideoQualityPreset.ORIGINAL, stringResource(R.string.video_quality_original), meta.fileSizeBytes)
                )
                options.forEach { (preset, label, estBytes) ->
                    val isSelected = selectedPreset == preset
                    Row(
                        modifier = Modifier
                            .fillMaxWidth()
                            .clip(RoundedCornerShape(8.dp))
                            .background(if (isSelected) GoldPrimary.copy(alpha = 0.14f) else BackgroundDark)
                            .border(
                                1.dp,
                                if (isSelected) GoldPrimary else SurfaceCardBorder,
                                RoundedCornerShape(8.dp)
                            )
                            .clickable { selectedPreset = preset }
                            .padding(horizontal = 10.dp, vertical = 8.dp),
                        verticalAlignment = Alignment.CenterVertically
                    ) {
                        RadioButton(
                            selected = isSelected,
                            onClick = { selectedPreset = preset },
                            colors = RadioButtonDefaults.colors(selectedColor = GoldPrimary, unselectedColor = TextMuted),
                            modifier = Modifier.size(20.dp)
                        )
                        Spacer(modifier = Modifier.width(8.dp))
                        Column(modifier = Modifier.weight(1f)) {
                            Text(
                                text = label,
                                color = if (isSelected) GoldPrimary else TextPrimary,
                                fontFamily = FontFamily.Monospace,
                                fontWeight = if (isSelected) FontWeight.Bold else FontWeight.Normal,
                                fontSize = 12.sp
                            )
                            Text(
                                text = stringResource(R.string.video_quality_est_size, formatBytesShort(estBytes)),
                                color = TextMuted,
                                fontFamily = FontFamily.Monospace,
                                fontSize = 10.sp
                            )
                        }
                    }
                }

                // Live Blossom status hint
                if (blossomStatus == "blocked" || blossomStatus == "degraded") {
                    val statusText = if (blossomStatus == "blocked") {
                        stringResource(R.string.blossom_status_blocked, blossomReachableCount, blossomTotalCount)
                    } else {
                        stringResource(R.string.blossom_status_degraded, blossomReachableCount, blossomTotalCount)
                    }
                    Column(
                        modifier = Modifier
                            .fillMaxWidth()
                            .clip(RoundedCornerShape(6.dp))
                            .background(HangupRed.copy(alpha = 0.12f))
                            .border(1.dp, HangupRed.copy(alpha = 0.4f), RoundedCornerShape(6.dp))
                            .padding(8.dp)
                    ) {
                        Text(
                            text = statusText,
                            color = HangupRed,
                            fontFamily = FontFamily.Monospace,
                            fontWeight = FontWeight.Bold,
                            fontSize = 11.sp
                        )
                        Spacer(modifier = Modifier.height(2.dp))
                        Text(
                            text = stringResource(R.string.blossom_status_advice_blocked),
                            color = TextSecondary,
                            fontFamily = FontFamily.Monospace,
                            fontSize = 10.sp
                        )
                    }
                }

                // Optional one-shot Nostr relay toggle
                Row(
                    modifier = Modifier
                        .fillMaxWidth()
                        .clickable { useRelayOnly = !useRelayOnly }
                        .padding(vertical = 2.dp),
                    verticalAlignment = Alignment.CenterVertically
                ) {
                    Checkbox(
                        checked = useRelayOnly,
                        onCheckedChange = { useRelayOnly = it },
                        colors = CheckboxDefaults.colors(checkedColor = GoldPrimary, uncheckedColor = TextMuted),
                        modifier = Modifier.size(20.dp)
                    )
                    Spacer(modifier = Modifier.width(8.dp))
                    Text(
                        text = stringResource(R.string.video_send_via_relays_toggle),
                        color = TextSecondary,
                        fontFamily = FontFamily.Monospace,
                        fontSize = 11.sp
                    )
                }
            }
        },
        confirmButton = {
            Button(
                onClick = { onConfirm(selectedPreset, useRelayOnly) },
                colors = ButtonDefaults.buttonColors(containerColor = GoldPrimary, contentColor = Color.Black)
            ) {
                Text(stringResource(R.string.send), fontFamily = FontFamily.Monospace, fontWeight = FontWeight.Bold)
            }
        },
        dismissButton = {
            TextButton(onClick = onDismiss) {
                Text(stringResource(R.string.cancel), color = TextMuted, fontFamily = FontFamily.Monospace)
            }
        }
    )
}

@Composable
fun VideoCompressionProgressBanner(
    progress: Int,
    onCancel: () -> Unit,
    modifier: Modifier = Modifier
) {
    Row(
        modifier = modifier
            .fillMaxWidth()
            .background(SurfaceDark)
            .border(1.dp, GoldPrimary.copy(alpha = 0.4f), RoundedCornerShape(6.dp))
            .padding(horizontal = 10.dp, vertical = 8.dp),
        verticalAlignment = Alignment.CenterVertically
    ) {
        Column(modifier = Modifier.weight(1f)) {
            Text(
                text = stringResource(R.string.video_compressing_progress, progress.coerceIn(0, 100)),
                color = GoldPrimary,
                fontFamily = FontFamily.Monospace,
                fontWeight = FontWeight.Bold,
                fontSize = 11.sp
            )
            Spacer(modifier = Modifier.height(4.dp))
            LinearProgressIndicator(
                progress = { (progress.coerceIn(0, 100) / 100f) },
                modifier = Modifier
                    .fillMaxWidth()
                    .height(4.dp)
                    .clip(RoundedCornerShape(2.dp)),
                color = GoldPrimary,
                trackColor = SurfaceCard
            )
        }
        Spacer(modifier = Modifier.width(8.dp))
        TextButton(onClick = onCancel, contentPadding = PaddingValues(horizontal = 8.dp, vertical = 2.dp)) {
            Text(stringResource(R.string.cancel), color = HangupRed, fontFamily = FontFamily.Monospace, fontSize = 11.sp)
        }
    }
}

@Composable
fun BlossomBlockedDownloadDialog(
    pending: PendingBlockedBlossomDownload,
    onRequestViaRelays: (String) -> Unit,
    onDismiss: () -> Unit
) {
    AlertDialog(
        onDismissRequest = onDismiss,
        containerColor = SurfaceDark,
        title = {
            Text(
                text = stringResource(R.string.blossom_blocked_dialog_title),
                color = HangupRed,
                fontFamily = FontFamily.Monospace,
                fontWeight = FontWeight.Bold,
                fontSize = 15.sp
            )
        },
        text = {
            Text(
                text = if (pending.canRequestRelay) {
                    stringResource(R.string.blossom_blocked_dialog_desc_relay)
                } else {
                    stringResource(R.string.blossom_blocked_dialog_desc_large)
                },
                color = TextPrimary,
                fontFamily = FontFamily.Monospace,
                fontSize = 12.sp
            )
        },
        confirmButton = {
            if (pending.canRequestRelay) {
                Button(
                    onClick = { onRequestViaRelays(pending.msgId) },
                    colors = ButtonDefaults.buttonColors(containerColor = GoldPrimary, contentColor = Color.Black)
                ) {
                    Text(
                        text = stringResource(R.string.blossom_request_via_relays_btn),
                        fontFamily = FontFamily.Monospace,
                        fontWeight = FontWeight.Bold,
                        fontSize = 11.sp
                    )
                }
            }
        },
        dismissButton = {
            TextButton(onClick = onDismiss) {
                Text(stringResource(R.string.orbot_close_btn), color = TextMuted, fontFamily = FontFamily.Monospace)
            }
        }
    )
}
