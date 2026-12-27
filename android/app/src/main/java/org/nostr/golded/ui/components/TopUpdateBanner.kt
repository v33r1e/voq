package org.nostr.golded.ui.components

import androidx.compose.foundation.BorderStroke
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.Button
import androidx.compose.material3.ButtonDefaults
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Brush
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import org.nostr.golded.R
import org.nostr.golded.theme.*
import org.nostr.golded.viewmodel.AppUpdateInfo

@Composable
fun TopUpdateBanner(
    updateInfo: AppUpdateInfo,
    isDownloading: Boolean = false,
    downloadProgress: Int = -1,
    downloadStatus: String? = null,
    onInstallClick: () -> Unit,
    onBannerClick: () -> Unit,
    modifier: Modifier = Modifier
) {
    val verLabel = if (updateInfo.updateVersionName.isNotBlank()) {
        "v${updateInfo.updateVersionName.removePrefix("v")} (#${updateInfo.updateVersionCode})"
    } else {
        "Build #${updateInfo.updateVersionCode}"
    }

    Box(
        modifier = modifier
            .fillMaxWidth()
            .background(
                Brush.horizontalGradient(
                    listOf(
                        Color(0xFF2B200E),
                        Color(0xFF1A1814),
                        Color(0xFF131525)
                    )
                )
            )
            .border(
                BorderStroke(
                    1.dp,
                    Brush.horizontalGradient(
                        listOf(
                            GoldPrimary.copy(alpha = 0.8f),
                            GoldPrimary.copy(alpha = 0.5f),
                            GoldPrimary.copy(alpha = 0.4f)
                        )
                    )
                )
            )
    ) {
        Row(
            modifier = Modifier
                .fillMaxWidth()
                .padding(horizontal = 10.dp, vertical = 7.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.SpaceBetween
        ) {
            // Left & Center area: clickable to see full release details
            Row(
                verticalAlignment = Alignment.CenterVertically,
                modifier = Modifier
                    .weight(1f)
                    .clickable { onBannerClick() }
            ) {
                // Rocket Icon Box
                Box(
                    modifier = Modifier
                        .size(34.dp)
                        .clip(RoundedCornerShape(8.dp))
                        .background(GoldPrimary.copy(alpha = 0.15f))
                        .border(1.dp, GoldPrimary.copy(alpha = 0.4f), RoundedCornerShape(8.dp)),
                    contentAlignment = Alignment.Center
                ) {
                    Text(text = "🚀", fontSize = 18.sp)
                }

                Spacer(modifier = Modifier.width(9.dp))

                Column(
                    modifier = Modifier.weight(1f)
                ) {
                    Row(
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.spacedBy(6.dp)
                    ) {
                        Text(
                            text = stringResource(R.string.update_banner_badge),
                            color = GoldPrimary,
                            fontSize = 9.sp,
                            fontWeight = FontWeight.Bold,
                            fontFamily = FontFamily.Monospace,
                            letterSpacing = 0.5.sp
                        )

                        Text(
                            text = verLabel,
                            color = Color.White,
                            fontSize = 12.sp,
                            fontWeight = FontWeight.Bold,
                            fontFamily = FontFamily.Monospace,
                            maxLines = 1,
                            overflow = TextOverflow.Ellipsis
                        )
                    }

                    Spacer(modifier = Modifier.height(2.dp))

                    if (isDownloading) {
                        val progText = if (!downloadStatus.isNullOrBlank()) {
                            downloadStatus
                        } else if (downloadProgress in 0..100) {
                            stringResource(R.string.update_downloading, downloadProgress)
                        } else {
                            stringResource(R.string.update_starting_download)
                        }
                        Text(
                            text = progText,
                            color = Color(0xFF38BDF8),
                            fontSize = 10.sp,
                            fontWeight = FontWeight.Medium,
                            fontFamily = FontFamily.Monospace,
                            maxLines = 1,
                            overflow = TextOverflow.Ellipsis
                        )
                    } else if (!downloadStatus.isNullOrBlank()) {
                        Text(
                            text = "⚠️ $downloadStatus",
                            color = Color(0xFFF87171),
                            fontSize = 10.sp,
                            fontWeight = FontWeight.SemiBold,
                            fontFamily = FontFamily.Monospace,
                            maxLines = 2,
                            overflow = TextOverflow.Ellipsis
                        )
                    } else {
                        val signersPart = if (updateInfo.signerIds.isNotEmpty()) {
                            "✍️ " + updateInfo.signerIds.joinToString(", ")
                        } else ""
                        val datePart = if (updateInfo.releasedAt > 0) {
                            try {
                                val sdf = java.text.SimpleDateFormat("dd.MM.yyyy", java.util.Locale.getDefault())
                                "📅 " + sdf.format(java.util.Date(updateInfo.releasedAt * 1000L))
                            } catch (_: Throwable) { "" }
                        } else ""
                        val metaSummary = listOf(signersPart, datePart).filter { it.isNotBlank() }.joinToString(" • ")
                        val subText = if (metaSummary.isNotBlank()) {
                            metaSummary
                        } else if (updateInfo.releaseNotes.isNotBlank()) {
                            updateInfo.releaseNotes.lines().firstOrNull { it.isNotBlank() } ?: stringResource(R.string.update_tap_for_details)
                        } else {
                            stringResource(R.string.update_tap_for_details)
                        }
                        Text(
                            text = subText,
                            color = TextMuted,
                            fontSize = 10.sp,
                            fontFamily = FontFamily.Monospace,
                            maxLines = 1,
                            overflow = TextOverflow.Ellipsis
                        )
                    }
                }
            }

            Spacer(modifier = Modifier.width(8.dp))

            // Right action: Download/Install button or Progress Spinner
            if (isDownloading) {
                Row(
                    verticalAlignment = Alignment.CenterVertically,
                    modifier = Modifier.padding(end = 4.dp)
                ) {
                    if (downloadProgress in 0..100) {
                        Text(
                            text = "$downloadProgress%",
                            fontSize = 11.sp,
                            fontWeight = FontWeight.Bold,
                            color = GoldPrimary,
                            fontFamily = FontFamily.Monospace
                        )
                        Spacer(modifier = Modifier.width(6.dp))
                    }
                    CircularProgressIndicator(
                        modifier = Modifier.size(18.dp),
                        color = GoldPrimary,
                        strokeWidth = 2.dp
                    )
                }
            } else {
                val hasError = !downloadStatus.isNullOrBlank()
                Button(
                    onClick = onInstallClick,
                    colors = ButtonDefaults.buttonColors(
                        containerColor = if (hasError) Color(0xFFEAB308) else GoldPrimary
                    ),
                    shape = RoundedCornerShape(6.dp),
                    contentPadding = PaddingValues(horizontal = 9.dp, vertical = 4.dp),
                    modifier = Modifier.height(30.dp)
                ) {
                    Row(verticalAlignment = Alignment.CenterVertically) {
                        Text(
                            text = if (hasError) "🔄" else "⬇️",
                            fontSize = 11.sp
                        )
                        Spacer(modifier = Modifier.width(3.dp))
                        Text(
                            text = if (hasError) stringResource(R.string.update_retry_btn) else stringResource(R.string.update_install_short),
                            fontSize = 11.sp,
                            fontWeight = FontWeight.Bold,
                            color = BackgroundDark,
                            fontFamily = FontFamily.Monospace
                        )
                    }
                }
            }
        }
    }
}
