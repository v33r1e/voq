package org.nostr.golded.ui.components

import androidx.compose.ui.res.stringResource
import org.nostr.golded.R

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import org.nostr.golded.theme.*

@Composable
fun GoldedHeaderCard(
    from: String,
    to: String,
    date: String,
    subject: String,
    securityBadge: String = "",
    status: String = "sent",
    isOwn: Boolean = false,
    isReplyToMe: Boolean = false,
    replyToLabel: String = "",
    onReplyToClick: (() -> Unit)? = null,
    onAuthorClick: (() -> Unit)? = null,
    onRecipientClick: (() -> Unit)? = null,
    onRetry: (() -> Unit)? = null,
    modifier: Modifier = Modifier
) {
    val isPending = (status == "pending" || status == "sending" || status == "queue")
    val isFailed = (status == "failed" || status == "error")

    Box(
        modifier = modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(8.dp))
            .background(SurfaceCard)
            .border(
                1.dp,
                if (isPending) TextMuted.copy(alpha = 0.5f) else if (isFailed) androidx.compose.ui.graphics.Color(0xFFEF4444).copy(alpha = 0.6f) else GoldPrimary.copy(alpha = 0.7f),
                RoundedCornerShape(8.dp)
            )
    ) {
        Column(
            modifier = Modifier
                .fillMaxWidth()
                .padding(horizontal = 12.dp, vertical = 10.dp)
        ) {
            // Line 1: Subject + Badges + Quick Action Pills
            Row(
                modifier = Modifier.fillMaxWidth(),
                horizontalArrangement = Arrangement.SpaceBetween,
                verticalAlignment = androidx.compose.ui.Alignment.CenterVertically
            ) {
                // Subject & Status / Security Badges
                Row(
                    modifier = Modifier.weight(1f, fill = false),
                    verticalAlignment = androidx.compose.ui.Alignment.CenterVertically
                ) {
                    Text(
                        text = subject.ifBlank { stringResource(R.string.subject_untitled) },
                        fontSize = 13.sp,
                        fontFamily = FontFamily.Monospace,
                        fontWeight = FontWeight.Bold,
                        color = if (isPending) TextMuted else GoldPrimary,
                        maxLines = 1,
                        overflow = androidx.compose.ui.text.style.TextOverflow.Ellipsis
                    )

                    if (isReplyToMe) {
                        Spacer(modifier = Modifier.width(6.dp))
                        Text(
                            text = stringResource(R.string.badge_to_you),
                            fontSize = 9.sp,
                            fontFamily = FontFamily.Monospace,
                            fontWeight = FontWeight.Bold,
                            color = NeonCyan,
                            modifier = Modifier
                                .clip(RoundedCornerShape(3.dp))
                                .background(NeonCyan.copy(alpha = 0.15f))
                                .border(0.5.dp, NeonCyan.copy(alpha = 0.6f), RoundedCornerShape(3.dp))
                                .padding(horizontal = 4.dp, vertical = 1.dp)
                        )
                    }

                    if (securityBadge.isNotBlank()) {
                        val badgeColor = when {
                            securityBadge.contains("Burn") -> androidx.compose.ui.graphics.Color(0xFFEF4444)
                            securityBadge.contains("Eph") -> androidx.compose.ui.graphics.Color(0xFFF59E0B)
                            securityBadge.contains("Wrap") -> GoldPrimary
                            else -> NeonEmerald
                        }
                        Spacer(modifier = Modifier.width(6.dp))
                        Text(
                            text = securityBadge,
                            fontSize = 9.sp,
                            fontFamily = FontFamily.Monospace,
                            fontWeight = FontWeight.Bold,
                            color = badgeColor,
                            modifier = Modifier
                                .clip(RoundedCornerShape(3.dp))
                                .background(badgeColor.copy(alpha = 0.15f))
                                .border(0.5.dp, badgeColor.copy(alpha = 0.5f), RoundedCornerShape(3.dp))
                                .padding(horizontal = 4.dp, vertical = 1.dp)
                        )
                    }

                    if (isPending) {
                        Spacer(modifier = Modifier.width(5.dp))
                        Row(
                            verticalAlignment = androidx.compose.ui.Alignment.CenterVertically,
                            modifier = Modifier
                                .clip(RoundedCornerShape(3.dp))
                                .background(TextMuted.copy(alpha = 0.15f))
                                .border(0.5.dp, TextMuted.copy(alpha = 0.5f), RoundedCornerShape(3.dp))
                                .padding(horizontal = 4.dp, vertical = 1.dp)
                        ) {
                            Text(
                                text = "⏳ " + stringResource(R.string.status_sending),
                                fontSize = 9.sp,
                                fontFamily = FontFamily.Monospace,
                                fontWeight = FontWeight.Bold,
                                color = TextMuted
                            )
                        }
                    } else if (isFailed) {
                        Spacer(modifier = Modifier.width(5.dp))
                        Row(
                            verticalAlignment = androidx.compose.ui.Alignment.CenterVertically,
                            modifier = Modifier
                                .clip(RoundedCornerShape(3.dp))
                                .background(androidx.compose.ui.graphics.Color(0xFFEF4444).copy(alpha = 0.15f))
                                .border(0.5.dp, androidx.compose.ui.graphics.Color(0xFFEF4444).copy(alpha = 0.5f), RoundedCornerShape(3.dp))
                                .clickable { onRetry?.invoke() }
                                .padding(horizontal = 4.dp, vertical = 1.dp)
                        ) {
                            Text(
                                text = "⚠️ " + stringResource(R.string.retry_btn),
                                fontSize = 9.sp,
                                fontFamily = FontFamily.Monospace,
                                fontWeight = FontWeight.Bold,
                                color = androidx.compose.ui.graphics.Color(0xFFEF4444)
                            )
                        }
                    } else if (status == "sent") {
                        Spacer(modifier = Modifier.width(5.dp))
                        Text(
                            text = "✓",
                            fontSize = 9.sp,
                            fontWeight = FontWeight.Bold,
                            color = NeonEmerald
                        )
                    }
                }

                // Quick author action button (Open Chat)
                Row(
                    verticalAlignment = androidx.compose.ui.Alignment.CenterVertically,
                    modifier = Modifier.padding(start = 6.dp)
                ) {
                    if (onAuthorClick != null && !isOwn) {
                        Text(
                            text = stringResource(R.string.chat_btn),
                            fontSize = 10.sp,
                            fontFamily = FontFamily.Monospace,
                            color = NeonEmerald,
                            modifier = Modifier
                                .clip(RoundedCornerShape(4.dp))
                                .background(NeonEmerald.copy(alpha = 0.12f))
                                .border(0.5.dp, NeonEmerald.copy(alpha = 0.4f), RoundedCornerShape(4.dp))
                                .clickable { onAuthorClick() }
                                .padding(horizontal = 5.dp, vertical = 2.dp)
                        )
                    }
                }
            }

            Spacer(modifier = Modifier.height(4.dp))

            // Line 2: Meta (From -> To · Date) with clickable user nicknames
            Row(
                modifier = Modifier.fillMaxWidth(),
                verticalAlignment = androidx.compose.ui.Alignment.CenterVertically
            ) {
                // Clickable "From: <nick>"
                val canClickFrom = onAuthorClick != null && !isOwn
                Row(
                    verticalAlignment = androidx.compose.ui.Alignment.CenterVertically,
                    modifier = Modifier
                        .weight(1f, fill = false)
                        .then(
                            if (canClickFrom) {
                                Modifier
                                    .clip(RoundedCornerShape(4.dp))
                                    .clickable { onAuthorClick?.invoke() }
                                    .padding(vertical = 1.dp)
                            } else Modifier
                        )
                ) {
                    Text(
                        text = if (isOwn) stringResource(R.string.from_you, from) else stringResource(R.string.from_peer, from),
                        fontSize = 11.sp,
                        fontFamily = FontFamily.Monospace,
                        fontWeight = if (canClickFrom) FontWeight.Bold else FontWeight.Medium,
                        color = if (canClickFrom) GoldPrimary else (if (isOwn) androidx.compose.ui.graphics.Color(0xFF38BDF8) else TextPrimary),
                        maxLines = 1,
                        overflow = androidx.compose.ui.text.style.TextOverflow.Ellipsis,
                        softWrap = false
                    )
                }

                // Clickable " → <to>"
                val canClickTo = onRecipientClick != null
                Row(
                    verticalAlignment = androidx.compose.ui.Alignment.CenterVertically,
                    modifier = Modifier
                        .weight(1f, fill = false)
                        .then(
                            if (canClickTo) {
                                Modifier
                                    .clip(RoundedCornerShape(4.dp))
                                    .clickable { onRecipientClick?.invoke() }
                                    .padding(vertical = 1.dp)
                            } else Modifier
                        )
                ) {
                    Text(
                        text = " → $to",
                        fontSize = 11.sp,
                        fontFamily = FontFamily.Monospace,
                        fontWeight = if (canClickTo) FontWeight.Bold else FontWeight.Normal,
                        color = if (canClickTo) GoldPrimary else TextSecondary,
                        maxLines = 1,
                        overflow = androidx.compose.ui.text.style.TextOverflow.Ellipsis,
                        softWrap = false
                    )
                }

                if (replyToLabel.isNotBlank()) {
                    Row(
                        verticalAlignment = androidx.compose.ui.Alignment.CenterVertically,
                        modifier = Modifier
                            .weight(1f, fill = false)
                            .then(
                                if (onReplyToClick != null) {
                                    Modifier
                                        .clip(RoundedCornerShape(4.dp))
                                        .clickable { onReplyToClick() }
                                        .padding(horizontal = 4.dp, vertical = 1.dp)
                                } else Modifier
                            )
                    ) {
                        Text(
                            text = " · ↩ $replyToLabel",
                            fontSize = 11.sp,
                            fontFamily = FontFamily.Monospace,
                            fontWeight = if (onReplyToClick != null) FontWeight.Bold else FontWeight.Normal,
                            color = if (onReplyToClick != null) NeonCyan else TextMuted,
                            maxLines = 1,
                            overflow = androidx.compose.ui.text.style.TextOverflow.Ellipsis,
                            softWrap = false
                        )
                    }
                }

                if (date.isNotBlank()) {
                    Text(
                        text = " · $date",
                        fontSize = 10.sp,
                        fontFamily = FontFamily.Monospace,
                        color = TextSecondary,
                        maxLines = 1,
                        softWrap = false
                    )
                }
            }
        }
    }
}
