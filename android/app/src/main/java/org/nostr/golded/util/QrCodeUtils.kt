package org.nostr.golded.util

import android.graphics.Bitmap
import androidx.compose.ui.graphics.ImageBitmap
import androidx.compose.ui.graphics.asImageBitmap
import com.google.zxing.BarcodeFormat
import com.google.zxing.EncodeHintType
import com.google.zxing.qrcode.QRCodeWriter
import com.google.zxing.qrcode.decoder.ErrorCorrectionLevel

object QrCodeUtils {

    const val SCHEME_VOQ = "voq"
    const val PREFIX_VOQ = "voq:"
    const val SCHEME_NGOLD = "ngold"
    const val PREFIX_NGOLD = "ngold:"

    data class NetworkQrInfo(
        val key: String,
        val name: String? = null
    )

    data class ContactQrInfo(
        val address: String,
        val name: String? = null
    )

    /**
     * Formats an address (npub1... or hex) into a voq: URI.
     */
    fun formatNgoldUri(address: String): String {
        val clean = parseNpubUri(address) ?: address.trim()
        return "$PREFIX_VOQ$clean"
    }

    /**
     * Formats an address and optional nickname into a voq: URI for contacts.
     * Backwards-compatible: if nickname is empty, produces standard voq:<address>.
     * If nickname is present, produces voq:<address>?name=<url-encoded-name>.
     */
    fun formatContactUri(address: String, nickname: String? = null): String {
        val clean = parseNpubUri(address) ?: address.trim()
        val cleanName = nickname?.trim()
        if (!cleanName.isNullOrEmpty()) {
            val encoded = try {
                java.net.URLEncoder.encode(cleanName, "UTF-8")
            } catch (_: Exception) {
                cleanName
            }
            return "voq://user/$clean?name=$encoded"
        }
        return "voq://user/$clean"
    }

    /**
     * Parses a contact QR code string, supporting:
     * 1) voq://user/<address>?name=<nickname> (or voq:<address>, ngold:..., nostr:..., web+nostr:...)
     * 2) JSON {"pubkey":"...", "name":"..."} or {"npub":"...", "nickname":"..."}
     * 3) Legacy voq:<address>, ngold:<address>, nostr:<address>, or raw npub1... / hex
     */
    fun parseContactUri(rawInput: String?): ContactQrInfo? {
        if (rawInput.isNullOrBlank()) return null
        var str = rawInput.trim()

        if (str.startsWith("{") && str.endsWith("}")) {
            try {
                val json = org.json.JSONObject(str)
                val addr = json.optString("npub", json.optString("pubkey", json.optString("address", ""))).trim()
                val name = json.optString("name", json.optString("nickname", json.optString("nick", ""))).trim()
                if (addr.isNotEmpty()) {
                    val cleanAddr = parseNpubUri(addr) ?: addr
                    return ContactQrInfo(address = cleanAddr, name = name.ifBlank { null })
                }
            } catch (_: Exception) {}
        }

        val prefixes = listOf(
            "voq://user/",
            "voq://contact:",
            "voq:contact:",
            "ngold://contact:",
            "ngold:contact:",
            "nostr://contact:",
            "nostr:contact:",
            "voq://",
            "voq:",
            "ngold://",
            "ngold:",
            "nostr://",
            "nostr:",
            "web+nostr://",
            "web+nostr:"
        )
        for (pfx in prefixes) {
            if (str.startsWith(pfx, ignoreCase = true)) {
                str = str.substring(pfx.length).trim()
                break
            }
        }

        val qIdx = str.indexOf("?")
        if (qIdx != -1) {
            val addr = str.substring(0, qIdx).trim()
            val query = str.substring(qIdx + 1)
            var name: String? = null
            for (param in query.split("&")) {
                val parts = param.split("=", limit = 2)
                if ((parts[0].equals("name", ignoreCase = true) || parts[0].equals("nick", ignoreCase = true)) && parts.size > 1) {
                    name = try {
                        java.net.URLDecoder.decode(parts[1], "UTF-8")
                    } catch (_: Exception) {
                        parts[1]
                    }
                }
            }
            if (addr.isNotEmpty()) {
                val cleanAddr = parseNpubUri(addr) ?: addr
                return ContactQrInfo(address = cleanAddr, name = name?.trim()?.ifBlank { null })
            }
        }

        val clean = parseNpubUri(str) ?: str
        return if (clean.isNotBlank()) ContactQrInfo(address = clean, name = null) else null
    }

    /**
     * Formats a secret network key and optional display name into a voq:net: URI.
     * Example: voq:net:my_secret_key?name=Team%20Alpha
     */
    fun formatNetworkUri(key: String, name: String? = null): String {
        var cleanKey = key.trim()
        val prefixes = listOf(
            "voq://net:",
            "voq:net:",
            "ngold://net:",
            "ngold:net:",
            "nostr://net:",
            "nostr:net:",
            "net:",
            "voq://",
            "voq:",
            "ngold://",
            "ngold:",
            "nostr://",
            "nostr:"
        )
        for (pfx in prefixes) {
            if (cleanKey.startsWith(pfx, ignoreCase = true)) {
                cleanKey = cleanKey.substring(pfx.length).trim()
                break
            }
        }

        val base = "voq:net:$cleanKey"
        val cleanName = name?.trim()
        return if (!cleanName.isNullOrEmpty()) {
            val encoded = try {
                java.net.URLEncoder.encode(cleanName, "UTF-8")
            } catch (e: Exception) {
                cleanName
            }
            "$base?name=$encoded"
        } else {
            base
        }
    }

    /**
     * Parses an input string or scanned QR code for network parameters.
     * Supports voq:net:<key>?name=<name>, ngold:net:..., nostr:net:..., net:..., and raw keys.
     */
    fun parseNetworkUri(rawInput: String?): NetworkQrInfo? {
        if (rawInput.isNullOrBlank()) return null
        var str = rawInput.trim()

        val prefixes = listOf(
            "voq://",
            "voq:",
            "ngold://",
            "ngold:",
            "nostr://",
            "nostr:",
            "web+nostr://",
            "web+nostr:"
        )
        for (pfx in prefixes) {
            if (str.startsWith(pfx, ignoreCase = true)) {
                str = str.substring(pfx.length).trim()
                break
            }
        }

        if (str.startsWith("net:", ignoreCase = true)) {
            str = str.substring(4).trim()
            val qIdx = str.indexOf("?")
            if (qIdx != -1) {
                val key = str.substring(0, qIdx).trim()
                val query = str.substring(qIdx + 1)
                var name: String? = null
                for (param in query.split("&")) {
                    val parts = param.split("=", limit = 2)
                    if (parts[0].equals("name", ignoreCase = true) && parts.size > 1) {
                        name = try {
                            java.net.URLDecoder.decode(parts[1], "UTF-8")
                        } catch (e: Exception) {
                            parts[1]
                        }
                    }
                }
                return if (key.isNotEmpty()) NetworkQrInfo(key = key, name = name) else null
            }
            return if (str.isNotEmpty()) NetworkQrInfo(key = str, name = null) else null
        }

        return if (str.isNotEmpty()) NetworkQrInfo(key = str, name = null) else null
    }

    /**
     * Parses and cleans an input string or scanned QR code.
     * Strips schemes like voq:, ngold:, nostr:, web+nostr:, etc.
     * Returns cleaned npub1... or hex address, or null if invalid/empty.
     */
    fun parseNpubUri(rawInput: String?): String? {
        if (rawInput.isNullOrBlank()) return null
        var trimmed = rawInput.trim()

        val prefixes = listOf(
            "voq://user/",
            "voq://contact:",
            "voq:contact:",
            "voq://",
            "voq:",
            "ngold://",
            "ngold:",
            "nostr://",
            "nostr:",
            "web+nostr://",
            "web+nostr:"
        )

        for (pfx in prefixes) {
            if (trimmed.startsWith(pfx, ignoreCase = true)) {
                trimmed = trimmed.substring(pfx.length).trim()
                break
            }
        }

        val qIdx = trimmed.indexOf("?")
        if (qIdx != -1) {
            trimmed = trimmed.substring(0, qIdx).trim()
        }

        if (trimmed.startsWith("0x", ignoreCase = true) && trimmed.length == 66) {
            trimmed = trimmed.substring(2).trim()
        }

        // Return trimmed if it looks like npub or hex or non-empty identifier
        return if (trimmed.isNotBlank()) trimmed else null
    }

    /**
     * Generates an Android Bitmap for the given QR code text.
     * Uses high-contrast black on white with quiet zone margin for maximum scannability.
     */
    fun generateQrBitmap(
        content: String,
        sizePx: Int = 600,
        darkColor: Int = 0xFF000000.toInt(), // Pure black
        lightColor: Int = 0xFFFFFFFF.toInt() // Pure white
    ): Bitmap? {
        if (content.isBlank()) return null
        return try {
            val hints = mapOf(
                EncodeHintType.MARGIN to 3,
                EncodeHintType.CHARACTER_SET to "UTF-8",
                EncodeHintType.ERROR_CORRECTION to ErrorCorrectionLevel.M
            )
            val bitMatrix = QRCodeWriter().encode(
                content,
                BarcodeFormat.QR_CODE,
                sizePx,
                sizePx,
                hints
            )
            val width = bitMatrix.width
            val height = bitMatrix.height
            val pixels = IntArray(width * height)

            for (y in 0 until height) {
                val offset = y * width
                for (x in 0 until width) {
                    pixels[offset + x] = if (bitMatrix.get(x, y)) darkColor else lightColor
                }
            }

            val bitmap = Bitmap.createBitmap(width, height, Bitmap.Config.ARGB_8888)
            bitmap.setPixels(pixels, 0, width, 0, 0, width, height)
            bitmap
        } catch (e: Exception) {
            e.printStackTrace()
            null
        }
    }

    /**
     * Generates a Compose ImageBitmap for seamless rendering in Image() composables.
     */
    fun generateQrImageBitmap(
        content: String,
        sizePx: Int = 600,
        darkColor: Int = 0xFF000000.toInt(),
        lightColor: Int = 0xFFFFFFFF.toInt()
    ): ImageBitmap? {
        return generateQrBitmap(content, sizePx, darkColor, lightColor)?.asImageBitmap()
    }
}
