package org.nostr.golded.ui.components

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.text.AnnotatedString
import androidx.compose.ui.text.SpanStyle
import androidx.compose.ui.text.buildAnnotatedString
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.input.TextFieldValue
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import org.nostr.golded.R
import org.nostr.golded.theme.GoldPrimary
import org.nostr.golded.theme.NeonCyan
import org.nostr.golded.theme.SurfaceDark
import org.nostr.golded.theme.TextMuted
import org.nostr.golded.theme.TextPrimary
import org.nostr.golded.viewmodel.ChatDialogModel
import org.nostr.golded.viewmodel.ContactModel
import org.nostr.golded.viewmodel.ForwardMetaModel
import org.nostr.golded.viewmodel.ReplyQuoteModel

@Composable
fun ComposerContextBanner(
    title: String,
    snippet: String,
    accentColor: Color = GoldPrimary,
    onClear: () -> Unit,
    modifier: Modifier = Modifier
) {
    Row(
        modifier = modifier
            .fillMaxWidth()
            .padding(horizontal = 10.dp, vertical = 4.dp)
            .clip(RoundedCornerShape(8.dp))
            .background(accentColor.copy(alpha = 0.12f))
            .border(1.dp, accentColor.copy(alpha = 0.45f), RoundedCornerShape(8.dp))
            .padding(horizontal = 10.dp, vertical = 6.dp),
        verticalAlignment = Alignment.CenterVertically
    ) {
        Box(
            modifier = Modifier
                .width(3.dp)
                .height(30.dp)
                .background(accentColor, RoundedCornerShape(2.dp))
        )
        Spacer(Modifier.width(8.dp))
        Column(modifier = Modifier.weight(1f)) {
            Text(
                text = title,
                color = accentColor,
                fontSize = 12.sp,
                fontWeight = FontWeight.Bold,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis
            )
            if (snippet.isNotBlank()) {
                Text(
                    text = snippet,
                    color = TextMuted,
                    fontSize = 11.sp,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis
                )
            }
        }
        TextButton(
            onClick = onClear,
            contentPadding = PaddingValues(horizontal = 6.dp, vertical = 0.dp)
        ) {
            Text("✕", color = TextMuted, fontSize = 14.sp)
        }
    }
}

@Composable
fun ReplyQuoteCard(
    replyTo: ReplyQuoteModel,
    onClick: () -> Unit,
    modifier: Modifier = Modifier
) {
    Column(
        modifier = modifier
            .fillMaxWidth()
            .padding(bottom = 6.dp)
            .clip(RoundedCornerShape(6.dp))
            .background(Color.Black.copy(alpha = 0.28f))
            .clickable(onClick = onClick)
            .padding(horizontal = 8.dp, vertical = 5.dp)
    ) {
        Row(verticalAlignment = Alignment.CenterVertically) {
            Box(
                modifier = Modifier
                    .width(3.dp)
                    .height(26.dp)
                    .background(GoldPrimary, RoundedCornerShape(2.dp))
            )
            Spacer(Modifier.width(6.dp))
            Column(modifier = Modifier.weight(1f)) {
                Text(
                    text = "↩ ${replyTo.nick}",
                    color = GoldPrimary,
                    fontSize = 11.sp,
                    fontWeight = FontWeight.Bold,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis
                )
                Text(
                    text = if (replyTo.isPartial) "«${replyTo.snippet}»" else replyTo.snippet,
                    color = TextMuted,
                    fontSize = 11.sp,
                    maxLines = 2,
                    overflow = TextOverflow.Ellipsis
                )
                if (replyTo.mismatch) {
                    Text(
                        text = "⚠ ${stringResource(R.string.quote_mismatch_warn)}",
                        color = Color(0xFFF59E0B),
                        fontSize = 10.sp
                    )
                }
            }
        }
    }
}

@Composable
fun ForwardEchoCard(
    fwd: ForwardMetaModel,
    onClick: () -> Unit,
    modifier: Modifier = Modifier
) {
    Column(
        modifier = modifier
            .fillMaxWidth()
            .padding(bottom = 6.dp)
            .clip(RoundedCornerShape(6.dp))
            .background(NeonCyan.copy(alpha = 0.10f))
            .border(1.dp, NeonCyan.copy(alpha = 0.35f), RoundedCornerShape(6.dp))
            .clickable(onClick = onClick)
            .padding(horizontal = 8.dp, vertical = 6.dp)
    ) {
        Text(
            text = "↪ ${stringResource(R.string.forward_from_label)} ${fwd.area}${if (fwd.author.isNotBlank()) " · ${fwd.author}" else ""}",
            color = NeonCyan,
            fontSize = 11.sp,
            fontWeight = FontWeight.Bold,
            maxLines = 1,
            overflow = TextOverflow.Ellipsis
        )
        if (fwd.subject.isNotBlank()) {
            Text(
                text = fwd.subject,
                color = GoldPrimary,
                fontSize = 11.sp,
                fontWeight = FontWeight.SemiBold,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis
            )
        }
        if (fwd.excerpt.isNotBlank()) {
            Text(
                text = fwd.excerpt,
                color = TextPrimary.copy(alpha = 0.85f),
                fontSize = 11.sp,
                maxLines = 3,
                overflow = TextOverflow.Ellipsis
            )
        }
    }
}

/**
 * Highlights an exact quoted substring inside a message body when jumping to the original message.
 */
fun buildHighlightedMessageText(body: String, highlightFragment: String?): AnnotatedString {
    if (highlightFragment.isNullOrBlank()) return AnnotatedString(body)
    val probe = highlightFragment.trimEnd('…', '.').trim()
    if (probe.length < 2) return AnnotatedString(body)
    val start = body.indexOf(probe, ignoreCase = true)
    if (start < 0) return AnnotatedString(body)
    val end = (start + probe.length).coerceAtMost(body.length)
    return buildAnnotatedString {
        append(body)
        addStyle(
            style = SpanStyle(
                background = GoldPrimary.copy(alpha = 0.42f),
                fontWeight = FontWeight.SemiBold
            ),
            start = start,
            end = end
        )
    }
}

/**
 * Dialog that lets the user select an exact text fragment from a message to quote,
 * avoiding SelectionContainer gesture conflicts with LazyColumn scrolling and swipes.
 */
@Composable
fun FragmentQuoteDialog(
    authorNick: String,
    fullText: String,
    onDismiss: () -> Unit,
    onQuoteSelected: (snippet: String, isPartial: Boolean) -> Unit
) {
    var tfv by remember(fullText) { mutableStateOf(TextFieldValue(fullText)) }
    val selectedText = remember(tfv) {
        val sel = tfv.selection
        if (!sel.collapsed) {
            val s = minOf(sel.start, sel.end).coerceIn(0, fullText.length)
            val e = maxOf(sel.start, sel.end).coerceIn(0, fullText.length)
            fullText.substring(s, e).trim()
        } else ""
    }

    AlertDialog(
        onDismissRequest = onDismiss,
        containerColor = SurfaceDark,
        title = {
            Text(
                text = "${stringResource(R.string.reply_quote_fragment)} · $authorNick",
                color = GoldPrimary,
                fontSize = 15.sp,
                fontWeight = FontWeight.Bold
            )
        },
        text = {
            OutlinedTextField(
                value = tfv,
                onValueChange = { next ->
                    // Keep text read-only while allowing cursor/selection handles to move freely
                    tfv = TextFieldValue(text = fullText, selection = next.selection)
                },
                modifier = Modifier
                    .fillMaxWidth()
                    .heightIn(min = 90.dp, max = 220.dp),
                textStyle = LocalTextStyle.current.copy(color = TextPrimary, fontSize = 13.sp)
            )
        },
        confirmButton = {
            Button(
                onClick = {
                    val snippet = if (selectedText.isNotBlank()) selectedText else fullText.take(240)
                    onQuoteSelected(snippet, selectedText.isNotBlank())
                }
            ) {
                Text(stringResource(R.string.reply_quote_btn))
            }
        },
        dismissButton = {
            TextButton(onClick = onDismiss) {
                Text(stringResource(android.R.string.cancel), color = TextMuted)
            }
        }
    )
}

@Composable
fun ForwardRecipientPickerDialog(
    dialogs: List<ChatDialogModel>,
    contacts: List<ContactModel>,
    onDismiss: () -> Unit,
    onSelectRecipient: (peerNick: String, peerPK: String) -> Unit
) {
    var query by remember { mutableStateOf("") }
    val candidates = remember(dialogs, contacts, query) {
        val map = LinkedHashMap<String, Pair<String, String>>()
        dialogs.forEach { d ->
            if (d.peerPK.isNotBlank()) map[d.peerPK.lowercase()] = (d.peerNick.ifBlank { d.peerPK.take(8) } to d.peerPK)
        }
        contacts.forEach { c ->
            if (c.pubkey.isNotBlank() && !map.containsKey(c.pubkey.lowercase())) {
                map[c.pubkey.lowercase()] = (c.nick.ifBlank { c.pubkey.take(8) } to c.pubkey)
            }
        }
        val q = query.trim().lowercase()
        map.values.filter { (nick, pk) -> q.isEmpty() || nick.lowercase().contains(q) || pk.lowercase().contains(q) }
    }

    AlertDialog(
        onDismissRequest = onDismiss,
        containerColor = SurfaceDark,
        title = {
            Text(
                text = stringResource(R.string.forward_pick_recipient),
                color = GoldPrimary,
                fontSize = 15.sp,
                fontWeight = FontWeight.Bold
            )
        },
        text = {
            Column(modifier = Modifier.fillMaxWidth()) {
                OutlinedTextField(
                    value = query,
                    onValueChange = { query = it },
                    singleLine = true,
                    modifier = Modifier.fillMaxWidth(),
                    placeholder = { Text("Search...", color = TextMuted, fontSize = 12.sp) }
                )
                Spacer(Modifier.height(8.dp))
                LazyColumn(modifier = Modifier.heightIn(max = 260.dp)) {
                    items(candidates) { (nick, pk) ->
                        Row(
                            modifier = Modifier
                                .fillMaxWidth()
                                .clickable { onSelectRecipient(nick, pk) }
                                .padding(vertical = 10.dp, horizontal = 6.dp),
                            verticalAlignment = Alignment.CenterVertically
                        ) {
                            Text(
                                text = nick,
                                color = TextPrimary,
                                fontSize = 14.sp,
                                fontWeight = FontWeight.Medium,
                                modifier = Modifier.weight(1f)
                            )
                            Text(
                                text = pk.take(8) + "…",
                                color = TextMuted,
                                fontSize = 11.sp
                            )
                        }
                        HorizontalDivider(color = Color.White.copy(alpha = 0.08f))
                    }
                }
            }
        },
        confirmButton = {},
        dismissButton = {
            TextButton(onClick = onDismiss) {
                Text(stringResource(android.R.string.cancel), color = TextMuted)
            }
        }
    )
}
