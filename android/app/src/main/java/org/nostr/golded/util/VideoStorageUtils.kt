package org.nostr.golded.util

import android.content.ContentValues
import android.content.Context
import android.net.Uri
import android.os.Build
import android.os.Environment
import android.provider.MediaStore
import android.util.Log
import java.io.File
import java.io.FileInputStream

object VideoStorageUtils {
    private const val TAG = "VideoStorageUtils"
    private const val PREFS_NAME = "nostr_golded_prefs"
    private const val KEY_KEEP_VIDEO_GALLERY = "keep_video_in_gallery"

    /**
     * Creates a permanent, non-cache outbox file for recorded video.
     * Guaranteed to persist across app restarts and network retries.
     */
    fun createOutboxVideoFile(context: Context): File {
        val outboxDir = File(context.filesDir, "outbox")
        if (!outboxDir.exists()) {
            outboxDir.mkdirs()
        }
        return File(outboxDir, "video_${System.currentTimeMillis()}.mp4")
    }

    /**
     * Checks user preference whether captured video should also be saved to the device gallery.
     */
    fun isSaveVideoToGalleryEnabled(context: Context): Boolean {
        val prefs = context.getSharedPreferences(PREFS_NAME, Context.MODE_PRIVATE)
        return prefs.getBoolean(KEY_KEEP_VIDEO_GALLERY, true)
    }

    /**
     * Updates user preference for saving captured video to device gallery.
     */
    fun setSaveVideoToGalleryEnabled(context: Context, enabled: Boolean) {
        val prefs = context.getSharedPreferences(PREFS_NAME, Context.MODE_PRIVATE)
        prefs.edit().putBoolean(KEY_KEEP_VIDEO_GALLERY, enabled).apply()
    }

    /**
     * Exports a recorded video file to the device's public MediaStore (Movies/NostrBBS).
     * Returns the Content Uri if successful, or null on error.
     */
    fun saveVideoToGallery(context: Context, videoFile: File): Uri? {
        if (!videoFile.exists() || videoFile.length() == 0L) {
            Log.w(TAG, "Video file does not exist or is empty: ${videoFile.absolutePath}")
            return null
        }

        return try {
            val resolver = context.contentResolver
            val contentValues = ContentValues().apply {
                put(MediaStore.Video.Media.DISPLAY_NAME, videoFile.name)
                put(MediaStore.Video.Media.MIME_TYPE, "video/mp4")
                put(MediaStore.Video.Media.DATE_ADDED, System.currentTimeMillis() / 1000)
                put(MediaStore.Video.Media.DATE_MODIFIED, System.currentTimeMillis() / 1000)
                if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.Q) {
                    put(MediaStore.Video.Media.RELATIVE_PATH, Environment.DIRECTORY_MOVIES + "/NostrBBS")
                    put(MediaStore.Video.Media.IS_PENDING, 1)
                }
            }

            val uri = resolver.insert(MediaStore.Video.Media.EXTERNAL_CONTENT_URI, contentValues)
            if (uri != null) {
                resolver.openOutputStream(uri)?.use { out ->
                    FileInputStream(videoFile).use { input ->
                        input.copyTo(out)
                    }
                }
                if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.Q) {
                    contentValues.clear()
                    contentValues.put(MediaStore.Video.Media.IS_PENDING, 0)
                    resolver.update(uri, contentValues, null, null)
                }
                Log.i(TAG, "Successfully saved video to MediaStore: $uri")
            }
            uri
        } catch (e: Exception) {
            Log.e(TAG, "Failed to save video to MediaStore: ${e.message}", e)
            null
        }
    }
}
