package org.nostr.golded.ui.components

import androidx.compose.ui.res.stringResource
import org.nostr.golded.R

import android.content.ClipData
import android.content.ClipboardManager
import android.content.Context
import android.content.Intent
import android.widget.Toast
import androidx.compose.foundation.Image
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.filled.ContentCopy
import androidx.compose.material.icons.filled.QrCode
import androidx.compose.material.icons.filled.Share
import androidx.compose.material3.*
import androidx.compose.runtime.Composable
import androidx.compose.runtime.remember
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import org.nostr.golded.theme.*
import org.nostr.golded.util.QrCodeUtils

@Composable
fun QrCodeDialog(
    title: String = stringResource(R.string.qr_profile_title),
    nickname: String,
    address: String,
    badgeText: String = "voq: URI",
    hintText: String = stringResource(R.string.qr_profile_hint),
    onDismiss: () -> Unit
) {
    val context = LocalContext.current
    val uri = remember(address, nickname) {
        val trimmed = address.trim()
        if (trimmed.startsWith("voq:net:", ignoreCase = true) ||
            trimmed.startsWith("ngold:net:", ignoreCase = true) ||
            trimmed.startsWith("nostr:net:", ignoreCase = true)
        ) {
            trimmed
        } else if (trimmed.startsWith("voq:", ignoreCase = true) ||
            trimmed.startsWith("ngold:", ignoreCase = true) ||
            trimmed.startsWith("nostr:", ignoreCase = true)
        ) {
            if (!trimmed.contains("?name=") && !nickname.isBlank()) {
                val cleanAddr = QrCodeUtils.parseNpubUri(trimmed) ?: trimmed
                QrCodeUtils.formatContactUri(cleanAddr, nickname)
            } else {
                trimmed
            }
        } else {
            QrCodeUtils.formatContactUri(trimmed, nickname)
        }
    }
    val qrImageBitmap = remember(uri) {
        QrCodeUtils.generateQrImageBitmap(uri, sizePx = 600)
    }

    val copyUriToClipboard = {
        val clipboard = context.getSystemService(Context.CLIPBOARD_SERVICE) as ClipboardManager
        clipboard.setPrimaryClip(ClipData.newPlainText("Nostr GoldEd URI", uri))
        Toast.makeText(context, context.getString(R.string.qr_uri_copied), Toast.LENGTH_SHORT).show()
    }

    val shareUri = {
        var sharePayload = uri
        if (!uri.startsWith("voq:net:", ignoreCase = true) && !uri.contains("secret-net", ignoreCase = true)) {
            try {
                val cleanAddr = QrCodeUtils.parseNpubUri(address) ?: address.trim()
                val raw = mobile.Mobile.buildShareDeepLinkJSON("user", cleanAddr, nickname)
                val obj = org.json.JSONObject(raw)
                val web = obj.optString("web_url", "")
                if (obj.optBoolean("ok", false) && web.isNotBlank()) {
                    sharePayload = web
                }
            } catch (_: Throwable) {}
        }
        val sendIntent = Intent().apply {
            action = Intent.ACTION_SEND
            putExtra(Intent.EXTRA_TEXT, sharePayload)
            type = "text/plain"
        }
        context.startActivity(Intent.createChooser(sendIntent, context.getString(R.string.share_nostr_address)))
    }

    AlertDialog(
        onDismissRequest = onDismiss,
        containerColor = SurfaceDark,
        shape = RoundedCornerShape(16.dp),
        title = {
            Row(
                modifier = Modifier.fillMaxWidth(),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(8.dp)
            ) {
                Icon(
                    imageVector = Icons.Default.QrCode,
                    contentDescription = null,
                    tint = GoldPrimary,
                    modifier = Modifier.size(24.dp)
                )
                Text(
                    text = title,
                    color = GoldPrimary,
                    fontSize = 18.sp,
                    fontWeight = FontWeight.Bold,
                    modifier = Modifier.weight(1f)
                )
            }
        },
        text = {
            Column(
                modifier = Modifier
                    .fillMaxWidth()
                    .padding(vertical = 4.dp),
                horizontalAlignment = Alignment.CenterHorizontally,
                verticalArrangement = Arrangement.spacedBy(10.dp)
            ) {
                // User Nickname
                Text(
                    text = nickname,
                    color = TextPrimary,
                    fontSize = 16.sp,
                    fontWeight = FontWeight.Bold,
                    textAlign = TextAlign.Center
                )

                val isSecretNetQr = uri.startsWith("voq:net:", ignoreCase = true) ||
                    uri.startsWith("ngold:net:", ignoreCase = true) ||
                    uri.startsWith("nostr:net:", ignoreCase = true) ||
                    uri.contains("secret-net", ignoreCase = true)

                // QR Code Image Box
                Box(
                    modifier = Modifier
                        .size(240.dp)
                        .clip(RoundedCornerShape(12.dp))
                        .background(Color.White)
                        .border(2.dp, GoldPrimary, RoundedCornerShape(12.dp))
                        .padding(8.dp),
                    contentAlignment = Alignment.Center
                ) {
                    if (qrImageBitmap != null) {
                        Image(
                            bitmap = qrImageBitmap,
                            contentDescription = "QR Code",
                            modifier = Modifier.fillMaxSize()
                        )
                    } else {
                        CircularProgressIndicator(
                            color = GoldPrimary,
                            modifier = Modifier.size(36.dp)
                        )
                    }
                }

                // Raw URI box only for Secret Network invites (no public web share link)
                if (isSecretNetQr) {
                    Surface(
                        shape = RoundedCornerShape(8.dp),
                        color = SurfaceCard,
                        border = androidx.compose.foundation.BorderStroke(1.dp, SurfaceCardBorder),
                        modifier = Modifier
                            .fillMaxWidth()
                            .clickable { copyUriToClipboard() }
                    ) {
                        Row(
                            modifier = Modifier
                                .fillMaxWidth()
                                .padding(horizontal = 10.dp, vertical = 8.dp),
                            verticalAlignment = Alignment.CenterVertically,
                            horizontalArrangement = Arrangement.spacedBy(6.dp)
                        ) {
                            Text(
                                text = uri,
                                color = TextMuted,
                                fontSize = 11.sp,
                                fontFamily = FontFamily.Monospace,
                                maxLines = 1,
                                overflow = TextOverflow.Ellipsis,
                                modifier = Modifier.weight(1f)
                            )
                            Icon(
                                imageVector = Icons.Default.ContentCopy,
                                contentDescription = "Copy",
                                tint = GoldPrimary,
                                modifier = Modifier.size(16.dp)
                            )
                        }
                    }
                }

                // Hint
                Text(
                    text = hintText,
                    color = TextMuted,
                    fontSize = 11.5.sp,
                    textAlign = TextAlign.Center,
                    lineHeight = 15.sp
                )
            }
        },
        confirmButton = {
            val isSecretNetQr = uri.startsWith("voq:net:", ignoreCase = true) ||
                uri.startsWith("ngold:net:", ignoreCase = true) ||
                uri.startsWith("nostr:net:", ignoreCase = true) ||
                uri.contains("secret-net", ignoreCase = true)
            Row(
                modifier = Modifier.fillMaxWidth(),
                horizontalArrangement = Arrangement.spacedBy(8.dp)
            ) {
                if (isSecretNetQr) {
                    Button(
                        onClick = { copyUriToClipboard() },
                        colors = ButtonDefaults.buttonColors(
                            containerColor = GoldPrimary,
                            contentColor = BackgroundDark
                        ),
                        modifier = Modifier.weight(1f),
                        contentPadding = PaddingValues(vertical = 10.dp),
                        shape = RoundedCornerShape(8.dp)
                    ) {
                        Icon(
                            imageVector = Icons.Default.ContentCopy,
                            contentDescription = null,
                            modifier = Modifier.size(16.dp)
                        )
                        Spacer(Modifier.width(6.dp))
                        Text(
                            text = stringResource(R.string.copy),
                            fontWeight = FontWeight.Bold,
                            fontSize = 13.sp
                        )
                    }
                } else {
                    Button(
                        onClick = { shareUri() },
                        colors = ButtonDefaults.buttonColors(
                            containerColor = GoldPrimary,
                            contentColor = BackgroundDark
                        ),
                        modifier = Modifier.weight(1f),
                        contentPadding = PaddingValues(vertical = 10.dp),
                        shape = RoundedCornerShape(8.dp)
                    ) {
                        Icon(
                            imageVector = Icons.Default.Share,
                            contentDescription = null,
                            modifier = Modifier.size(16.dp)
                        )
                        Spacer(Modifier.width(6.dp))
                        Text(
                            text = stringResource(R.string.deeplink_share_link),
                            fontWeight = FontWeight.Bold,
                            fontSize = 13.sp
                        )
                    }
                }

                TextButton(
                    onClick = onDismiss,
                    shape = RoundedCornerShape(8.dp)
                ) {
                    Text(
                        text = stringResource(R.string.close),
                        color = TextMuted,
                        fontSize = 13.sp
                    )
                }
            }
        },
        dismissButton = {}
    )
}
