package org.nostr.golded.ui.components

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.filled.CheckCircle
import androidx.compose.material.icons.filled.Close
import androidx.compose.material.icons.filled.Info
import androidx.compose.material.icons.filled.Public
import androidx.compose.material.icons.filled.Warning
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.SnackbarData
import androidx.compose.material3.SnackbarHost
import androidx.compose.material3.SnackbarHostState
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.remember
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.draw.shadow
import androidx.compose.ui.graphics.Brush
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import org.nostr.golded.theme.*

enum class GoldEDSnackbarType {
    ERROR,
    SUCCESS,
    TOR,
    WARNING,
    INFO
}

fun resolveSnackbarType(message: String): GoldEDSnackbarType {
    val head = if (message.length > 256) message.substring(0, 256) else message
    val lower = head.lowercase()
    return when {
        head.contains("❌") || head.contains("🚫") || lower.contains("error") || lower.contains("failed") || lower.contains("blocked") -> GoldEDSnackbarType.ERROR
        head.contains("✅") || head.contains("✓") || lower.contains("success") || lower.contains("created") || lower.contains("saved") || lower.contains("unblocked") -> GoldEDSnackbarType.SUCCESS
        head.contains("🧅") || lower.contains("tor") -> GoldEDSnackbarType.TOR
        head.contains("⚠️") || lower.contains("cancel") || lower.contains("warning") -> GoldEDSnackbarType.WARNING
        else -> GoldEDSnackbarType.INFO
    }
}

/**
 * High-contrast, cyberpunk-themed Snackbar component for Nostr GoldED.
 * Replaces the washed-out default Material 3 light snackbar with a deep,
 * rich dark surface, glowing accent borders, and crystal-clear legible text.
 */
@Composable
fun GoldEDSnackbar(
    snackbarData: SnackbarData,
    modifier: Modifier = Modifier
) {
    val message = snackbarData.visuals.message
    val type = remember(message) { resolveSnackbarType(message) }

    val accentColor = when (type) {
        GoldEDSnackbarType.ERROR -> TextError
        GoldEDSnackbarType.SUCCESS -> NeonEmerald
        GoldEDSnackbarType.TOR -> TorGreen
        GoldEDSnackbarType.WARNING -> GoldSecondary
        GoldEDSnackbarType.INFO -> GoldPrimary
    }

    val glowColor = accentColor.copy(alpha = 0.28f)

    Box(
        modifier = modifier
            .fillMaxWidth()
            .padding(horizontal = 14.dp, vertical = 8.dp)
            .shadow(
                elevation = 8.dp,
                shape = RoundedCornerShape(12.dp),
                spotColor = glowColor,
                ambientColor = Color.Black.copy(alpha = 0.7f)
            )
            .background(
                brush = Brush.verticalGradient(
                    colors = listOf(
                        Color(0xFF222635),
                        Color(0xFF141720)
                    )
                ),
                shape = RoundedCornerShape(12.dp)
            )
            .border(
                width = 1.dp,
                brush = Brush.horizontalGradient(
                    colors = listOf(
                        accentColor.copy(alpha = 0.75f),
                        SurfaceCardBorder,
                        accentColor.copy(alpha = 0.35f)
                    )
                ),
                shape = RoundedCornerShape(12.dp)
            )
            .clip(RoundedCornerShape(12.dp))
    ) {
        Row(
            modifier = Modifier
                .fillMaxWidth()
                .padding(start = 0.dp, end = 8.dp, top = 8.dp, bottom = 8.dp),
            verticalAlignment = Alignment.CenterVertically
        ) {
            // Left vertical accent indicator bar
            Box(
                modifier = Modifier
                    .width(4.dp)
                    .height(38.dp)
                    .background(
                        brush = Brush.verticalGradient(
                            colors = listOf(
                                accentColor,
                                accentColor.copy(alpha = 0.5f)
                            )
                        ),
                        shape = RoundedCornerShape(topEnd = 2.dp, bottomEnd = 2.dp)
                    )
            )

            Spacer(modifier = Modifier.width(10.dp))

            // Icon badge with subtle colored glow
            Box(
                modifier = Modifier
                    .size(32.dp)
                    .background(
                        color = accentColor.copy(alpha = 0.14f),
                        shape = RoundedCornerShape(8.dp)
                    )
                    .border(
                        width = 1.dp,
                        color = accentColor.copy(alpha = 0.35f),
                        shape = RoundedCornerShape(8.dp)
                    ),
                contentAlignment = Alignment.Center
            ) {
                val icon = when (type) {
                    GoldEDSnackbarType.ERROR -> Icons.Default.Warning
                    GoldEDSnackbarType.SUCCESS -> Icons.Default.CheckCircle
                    GoldEDSnackbarType.TOR -> Icons.Default.Public
                    GoldEDSnackbarType.WARNING -> Icons.Default.Warning
                    GoldEDSnackbarType.INFO -> Icons.Default.Info
                }
                Icon(
                    imageVector = icon,
                    contentDescription = null,
                    tint = accentColor,
                    modifier = Modifier.size(18.dp)
                )
            }

            Spacer(modifier = Modifier.width(12.dp))

            // Main Message Text - crisp, high-contrast, pure legible White
            Text(
                text = message,
                color = Color.White,
                fontSize = 13.5.sp,
                lineHeight = 18.sp,
                fontWeight = FontWeight.Medium,
                maxLines = 3,
                overflow = TextOverflow.Ellipsis,
                modifier = Modifier.weight(1f)
            )

            // Optional action button
            snackbarData.visuals.actionLabel?.let { actionLabel ->
                Spacer(modifier = Modifier.width(8.dp))
                Text(
                    text = actionLabel.uppercase(),
                    color = GoldPrimary,
                    fontSize = 12.sp,
                    fontWeight = FontWeight.Bold,
                    modifier = Modifier
                        .background(
                            color = GoldPrimary.copy(alpha = 0.12f),
                            shape = RoundedCornerShape(6.dp)
                        )
                        .border(
                            width = 1.dp,
                            color = GoldPrimary.copy(alpha = 0.4f),
                            shape = RoundedCornerShape(6.dp)
                        )
                        .clickable { snackbarData.performAction() }
                        .padding(horizontal = 10.dp, vertical = 6.dp)
                )
            }

            // Optional dismiss action button
            if (snackbarData.visuals.withDismissAction) {
                IconButton(
                    onClick = { snackbarData.dismiss() },
                    modifier = Modifier.size(30.dp)
                ) {
                    Icon(
                        imageVector = Icons.Default.Close,
                        contentDescription = "Close",
                        tint = TextSecondary,
                        modifier = Modifier.size(16.dp)
                    )
                }
            }
        }
    }
}

/**
 * Standard host for GoldEDSnackbar.
 */
@Composable
fun GoldEDSnackbarHost(
    hostState: SnackbarHostState,
    modifier: Modifier = Modifier
) {
    SnackbarHost(
        hostState = hostState,
        modifier = modifier,
        snackbar = { data ->
            GoldEDSnackbar(snackbarData = data)
        }
    )
}
