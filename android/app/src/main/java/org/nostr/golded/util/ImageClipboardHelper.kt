package org.nostr.golded.util

import android.content.ClipData
import android.content.ClipboardManager
import android.content.Context
import android.net.Uri
import androidx.core.content.FileProvider
import java.io.File
import java.io.FileOutputStream

object ImageClipboardHelper {

    fun isBurnMediaPath(path: String?, isBurn: Boolean): Boolean {
        if (isBurn) return true
        val lower = path?.lowercase() ?: return false
        return lower.contains("/burn-media") || lower.contains("burn_image") || lower.contains("burn_after_unblur")
    }

    /**
     * Copies a received image file onto the Android system clipboard using FileProvider.
     * Explicitly blocks burn-after-unblur media.
     */
    fun copyImageFileToClipboard(context: Context, filePath: String?, isBurn: Boolean = false): Boolean {
        if (isBurnMediaPath(filePath, isBurn) || filePath.isNullOrBlank()) return false
        val src = File(filePath)
        if (!src.exists() || !src.isFile) return false
        return try {
            val shareDir = File(context.cacheDir, "shared_clipboard")
            if (!shareDir.exists()) shareDir.mkdirs()
            shareDir.listFiles()?.forEach { old ->
                if (old.isFile && old.name.startsWith("clip_")) old.delete()
            }
            val ext = src.extension.lowercase().ifBlank { "png" }
            val dst = File(shareDir, "clip_${System.currentTimeMillis()}.$ext")
            src.copyTo(dst, overwrite = true)
            val uri: Uri = FileProvider.getUriForFile(context, "${context.packageName}.fileprovider", dst)
            val cm = context.getSystemService(Context.CLIPBOARD_SERVICE) as? ClipboardManager ?: return false
            val clip = ClipData.newUri(context.contentResolver, "VOQ Image", uri)
            cm.setPrimaryClip(clip)
            true
        } catch (_: Throwable) {
            false
        }
    }

    /**
     * Copies a content:// image URI (from ReceiveContent or ClipboardManager) into a private
     * temporary file (bounded to 25 MiB) so Go Core's PrepareOutboundImageFile can validate,
     * strip EXIF, and auto-compress it.
     */
    fun copyImageUriToTempFile(context: Context, uri: Uri): File? {
        val maxBytes = 25L * 1024L * 1024L
        return try {
            val mime = context.contentResolver.getType(uri)?.lowercase() ?: ""
            if (mime.contains("svg")) return null
            val ext = when {
                mime.contains("jpeg") || mime.contains("jpg") -> "jpg"
                mime.contains("webp") -> "webp"
                mime.contains("gif") -> "gif"
                else -> "png"
            }
            val dir = File(context.cacheDir, "pasted_images")
            if (!dir.exists()) dir.mkdirs()
            val outFile = File(dir, "paste_${System.currentTimeMillis()}.$ext")
            var total = 0L
            context.contentResolver.openInputStream(uri)?.use { input ->
                FileOutputStream(outFile).use { output ->
                    val buf = ByteArray(16 * 1024)
                    while (true) {
                        val n = input.read(buf)
                        if (n <= 0) break
                        total += n
                        if (total > maxBytes) {
                            output.close()
                            outFile.delete()
                            return null
                        }
                        output.write(buf, 0, n)
                    }
                }
            } ?: return null
            if (outFile.length() <= 0L) {
                outFile.delete()
                return null
            }
            outFile
        } catch (_: Throwable) {
            null
        }
    }

    /**
     * Checks ClipboardManager for an image MIME URI and returns a private temp file if present.
     */
    fun readImageFromClipboard(context: Context): File? {
        val cm = context.getSystemService(Context.CLIPBOARD_SERVICE) as? ClipboardManager ?: return null
        val clip = cm.primaryClip ?: return null
        if (clip.itemCount <= 0) return null
        val uri = clip.getItemAt(0)?.uri ?: return null
        val mime = context.contentResolver.getType(uri)?.lowercase() ?: ""
        if (!mime.startsWith("image/") || mime.contains("svg")) return null
        return copyImageUriToTempFile(context, uri)
    }
}
