package org.nostr.golded.ui.components

import android.content.ClipData
import android.content.ClipboardManager
import android.content.Context
import android.widget.Toast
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
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import org.nostr.golded.R
import org.nostr.golded.theme.*

@Composable
fun AuthorBanDialog(
    authorNick: String,
    authorPubkey: String,
    authorNpub: String = "",
    isAreaModerator: Boolean,
    currentArea: String = "",
    isBlocked: Boolean = false,
    onOpenChat: (() -> Unit)? = null,
    onUnblock: ((pubkey: String) -> Unit)? = null,
    onDismiss: () -> Unit,
    onConfirmBlock: (pubkey: String, nick: String, reason: String, area: String, asModerator: Boolean) -> Unit
) {
    val context = LocalContext.current
    val defaultSpam = stringResource(R.string.ban_reason_spam)
    var banReason by remember { mutableStateOf(defaultSpam) }
    var blockEverywhere by remember { mutableStateOf(true) }
    var copiedKey by remember { mutableStateOf(false) }

    val displayKey = remember(authorNpub, authorPubkey) {
        when {
            authorNpub.isNotBlank() -> authorNpub
            authorPubkey.isNotBlank() -> authorPubkey
            else -> ""
        }
    }

    val copyKeyToClipboard = {
        val keyToCopy = displayKey.ifBlank { authorNick }
        val clipboard = context.getSystemService(Context.CLIPBOARD_SERVICE) as? ClipboardManager
        clipboard?.setPrimaryClip(ClipData.newPlainText("nostr_pubkey", keyToCopy))
        copiedKey = true
        Toast.makeText(context, context.getString(R.string.key_copied_toast, keyToCopy.take(16)), Toast.LENGTH_SHORT).show()
    }

    AlertDialog(
        onDismissRequest = onDismiss,
        containerColor = SurfaceDark,
        tonalElevation = 6.dp,
        title = {
            Row(
                modifier = Modifier.fillMaxWidth(),
                horizontalArrangement = Arrangement.SpaceBetween,
                verticalAlignment = Alignment.CenterVertically
            ) {
                Row(
                    verticalAlignment = Alignment.CenterVertically,
                    modifier = Modifier.weight(1f)
                ) {
                    Text(
                        text = "👤 ${authorNick.ifBlank { stringResource(R.string.unknown_author) }}",
                        color = GoldPrimary,
                        fontWeight = FontWeight.Bold,
                        fontSize = 16.sp,
                        fontFamily = FontFamily.Monospace,
                        maxLines = 1,
                        overflow = TextOverflow.Ellipsis
                    )
                }
                if (onOpenChat != null) {
                    Box(
                        modifier = Modifier
                            .clip(RoundedCornerShape(6.dp))
                            .background(NeonEmerald.copy(alpha = 0.14f))
                            .border(1.dp, NeonEmerald.copy(alpha = 0.5f), RoundedCornerShape(6.dp))
                            .clickable {
                                onDismiss()
                                onOpenChat()
                            }
                            .padding(horizontal = 8.dp, vertical = 4.dp)
                    ) {
                        Text(
                            text = "💬 " + stringResource(R.string.chat_btn),
                            color = NeonEmerald,
                            fontSize = 11.sp,
                            fontWeight = FontWeight.Bold,
                            fontFamily = FontFamily.Monospace
                        )
                    }
                }
            }
        },
        text = {
            Column(verticalArrangement = Arrangement.spacedBy(10.dp)) {
                // Public Key Box with 1-tap copy
                if (displayKey.isNotBlank()) {
                    Column(
                        modifier = Modifier
                            .fillMaxWidth()
                            .clip(RoundedCornerShape(8.dp))
                            .background(SurfaceCard)
                            .border(
                                1.dp,
                                if (copiedKey) NeonEmerald else GoldPrimary.copy(alpha = 0.45f),
                                RoundedCornerShape(8.dp)
                            )
                            .clickable { copyKeyToClipboard() }
                            .padding(horizontal = 10.dp, vertical = 8.dp)
                    ) {
                        Row(
                            modifier = Modifier.fillMaxWidth(),
                            horizontalArrangement = Arrangement.SpaceBetween,
                            verticalAlignment = Alignment.CenterVertically
                        ) {
                            Text(
                                text = stringResource(R.string.public_key_label),
                                fontSize = 10.sp,
                                fontWeight = FontWeight.Bold,
                                color = GoldSecondary,
                                fontFamily = FontFamily.Monospace
                            )
                            Text(
                                text = if (copiedKey) stringResource(R.string.copied_status) else stringResource(R.string.copy_action),
                                fontSize = 10.sp,
                                fontWeight = FontWeight.Bold,
                                color = if (copiedKey) NeonEmerald else GoldPrimary,
                                fontFamily = FontFamily.Monospace
                            )
                        }
                        Spacer(modifier = Modifier.height(4.dp))
                        Text(
                            text = displayKey,
                            fontSize = 11.sp,
                            color = TextPrimary,
                            fontFamily = FontFamily.Monospace,
                            maxLines = 2,
                            overflow = TextOverflow.Ellipsis
                        )
                        if (authorNpub.isNotBlank() && authorPubkey.isNotBlank() && !authorNpub.equals(authorPubkey, ignoreCase = true)) {
                            Spacer(modifier = Modifier.height(2.dp))
                            Text(
                                text = "HEX: ${authorPubkey.take(16)}…${authorPubkey.takeLast(8)}",
                                fontSize = 9.5.sp,
                                color = TextMuted,
                                fontFamily = FontFamily.Monospace,
                                maxLines = 1
                            )
                        }
                    }
                }

                Divider(color = SurfaceCardBorder.copy(alpha = 0.6f))

                if (isBlocked && onUnblock != null && authorPubkey.isNotBlank()) {
                    Text(
                        text = stringResource(R.string.author_in_ban_list),
                        fontSize = 12.sp,
                        color = HangupRed,
                        fontFamily = FontFamily.Monospace
                    )
                } else {
                    Text(
                        text = stringResource(R.string.ban_author_desc),
                        fontSize = 11.5.sp,
                        color = TextMuted,
                        fontFamily = FontFamily.Monospace
                    )
                    OutlinedTextField(
                        value = banReason,
                        onValueChange = { banReason = it },
                        label = { Text(stringResource(R.string.ban_reason_label), fontSize = 11.sp) },
                        singleLine = true,
                        modifier = Modifier.fillMaxWidth()
                    )

                    // Checkbox: Block everywhere across all conferences and chats
                    Row(
                        verticalAlignment = Alignment.CenterVertically,
                        modifier = Modifier
                            .fillMaxWidth()
                            .clickable { blockEverywhere = !blockEverywhere }
                            .padding(vertical = 2.dp)
                    ) {
                        Checkbox(
                            checked = blockEverywhere,
                            onCheckedChange = { blockEverywhere = it },
                            colors = CheckboxDefaults.colors(
                                checkedColor = GoldPrimary,
                                uncheckedColor = TextMuted
                            )
                        )
                        Spacer(modifier = Modifier.width(6.dp))
                        Text(
                            text = stringResource(R.string.ban_all_areas),
                            fontSize = 12.sp,
                            color = TextPrimary,
                            fontFamily = FontFamily.Monospace
                        )
                    }

                    if (isAreaModerator) {
                        Text(
                            text = stringResource(R.string.mod_ban_available),
                            fontSize = 10.5.sp,
                            color = NeonEmerald,
                            fontFamily = FontFamily.Monospace
                        )
                    }
                }
            }
        },
        confirmButton = {
            if (isBlocked && onUnblock != null && authorPubkey.isNotBlank()) {
                Button(
                    onClick = {
                        onUnblock(authorPubkey)
                        onDismiss()
                    },
                    colors = ButtonDefaults.buttonColors(
                        containerColor = NeonEmerald,
                        contentColor = BackgroundDark
                    )
                ) {
                    Text("✓ " + stringResource(R.string.unban), fontWeight = FontWeight.Bold, fontSize = 12.sp)
                }
            } else {
                Column(
                    verticalArrangement = Arrangement.spacedBy(6.dp),
                    horizontalAlignment = Alignment.End
                ) {
                    if (isAreaModerator) {
                        Button(
                            onClick = {
                                val targetArea = if (currentArea.isNotBlank()) currentArea else ""
                                onConfirmBlock(authorPubkey, authorNick, banReason.ifBlank { context.getString(R.string.ban_moderator_default) }, targetArea, true)
                                onDismiss()
                            },
                            colors = ButtonDefaults.buttonColors(
                                containerColor = HangupRed,
                                contentColor = Color.White
                            )
                        ) {
                            Text(stringResource(R.string.mod_ban_btn), fontWeight = FontWeight.Bold, fontSize = 12.sp)
                        }
                    }
                    Button(
                        onClick = {
                            val targetArea = if (blockEverywhere) "" else currentArea
                            onConfirmBlock(authorPubkey, authorNick, banReason.ifBlank { context.getString(R.string.ban_personal_default) }, targetArea, false)
                            onDismiss()
                        },
                        colors = ButtonDefaults.buttonColors(
                            containerColor = HangupRed,
                            contentColor = Color.White
                        )
                    ) {
                        Text(stringResource(R.string.ban_action_btn), fontWeight = FontWeight.Bold, fontSize = 12.sp)
                    }
                }
            }
        },
        dismissButton = {
            TextButton(onClick = onDismiss) {
                Text(stringResource(R.string.cancel), color = TextMuted)
            }
        }
    )
}
