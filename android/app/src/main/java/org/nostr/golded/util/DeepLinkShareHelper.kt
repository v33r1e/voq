package org.nostr.golded.util

import android.content.ClipData
import android.content.ClipboardManager
import android.content.Context
import android.content.Intent
import android.widget.Toast
import org.json.JSONObject
import org.nostr.golded.R

/**
 * Builds and shares a clickable Nostr/Nsite web-bridge link (or canonical voq:// fallback)
 * for users, echo conferences, and posts using Android's native share sheet.
 */
object DeepLinkShareHelper {
    fun share(
        context: Context,
        kind: String,
        targetId: String,
        areaOrHint: String = "",
        asWeb: Boolean = true,
        openShareSheet: Boolean = true
    ) {
        val cleanTarget = targetId.trim()
        if (cleanTarget.isEmpty()) return

        var chosen = ""
        try {
            val raw = mobile.Mobile.buildShareDeepLinkJSON(kind, cleanTarget, areaOrHint.trim())
            val obj = JSONObject(raw)
            if (obj.optBoolean("ok", false)) {
                val web = obj.optString("web_url", "")
                val voq = obj.optString("voq_uri", "")
                chosen = if (asWeb && web.isNotBlank()) web else voq
            }
        } catch (_: Throwable) {}

        if (chosen.isBlank()) {
            chosen = when (kind.lowercase()) {
                "user" -> QrCodeUtils.formatContactUri(cleanTarget, areaOrHint.ifBlank { null })
                "echo" -> "voq://echo/$cleanTarget"
                "post" -> if (areaOrHint.isNotBlank()) "voq://post/$cleanTarget?area=${areaOrHint.trim()}" else "voq://post/$cleanTarget"
                else -> return
            }
        }

        if (!openShareSheet) {
            try {
                val clipboard = context.getSystemService(Context.CLIPBOARD_SERVICE) as ClipboardManager
                clipboard.setPrimaryClip(ClipData.newPlainText("VOQ Link", chosen))
                Toast.makeText(
                    context,
                    context.getString(if (chosen.startsWith("https://")) R.string.deeplink_copied_web else R.string.deeplink_copied_voq),
                    Toast.LENGTH_SHORT
                ).show()
            } catch (_: Throwable) {}
            return
        }

        try {
            val sendIntent = Intent(Intent.ACTION_SEND).apply {
                type = "text/plain"
                putExtra(Intent.EXTRA_TEXT, chosen)
            }
            context.startActivity(Intent.createChooser(sendIntent, context.getString(R.string.deeplink_share_link)))
        } catch (_: Throwable) {
            try {
                val clipboard = context.getSystemService(Context.CLIPBOARD_SERVICE) as ClipboardManager
                clipboard.setPrimaryClip(ClipData.newPlainText("VOQ Link", chosen))
                Toast.makeText(
                    context,
                    context.getString(if (chosen.startsWith("https://")) R.string.deeplink_copied_web else R.string.deeplink_copied_voq),
                    Toast.LENGTH_SHORT
                ).show()
            } catch (_: Throwable) {}
        }
    }
}
