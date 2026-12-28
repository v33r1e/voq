package org.nostr.golded.util

import android.content.Context
import android.media.MediaMetadataRetriever
import android.net.Uri
import android.os.Handler
import android.os.Looper
import android.util.Log
import androidx.annotation.OptIn
import androidx.media3.common.Effect
import androidx.media3.common.MediaItem
import androidx.media3.common.MimeTypes
import androidx.media3.common.util.UnstableApi
import androidx.media3.effect.Presentation
import androidx.media3.transformer.Composition
import androidx.media3.transformer.DefaultEncoderFactory
import androidx.media3.transformer.EditedMediaItem
import androidx.media3.transformer.Effects
import androidx.media3.transformer.ExportException
import androidx.media3.transformer.ExportResult
import androidx.media3.transformer.ProgressHolder
import androidx.media3.transformer.Transformer
import androidx.media3.transformer.VideoEncoderSettings
import kotlinx.coroutines.suspendCancellableCoroutine
import java.io.File
import kotlin.coroutines.resume
import kotlin.math.min

enum class VideoQualityPreset(
    val id: String,
    val maxShortSide: Int,
    val targetVideoBitrateBps: Int,
    val audioBitrateBps: Int
) {
    HD_720P("720p", 720, 2_000_000, 128_000),
    SD_480P("480p", 480, 1_000_000, 96_000),
    ORIGINAL("original", 0, 0, 0);

    companion object {
        fun fromId(id: String?): VideoQualityPreset =
            entries.firstOrNull { it.id.equals(id, ignoreCase = true) } ?: HD_720P
    }
}

data class VideoMetadata(
    val width: Int,
    val height: Int,
    val durationMs: Long,
    val bitrateBps: Int,
    val fileSizeBytes: Long
)

data class VideoCompressionResult(
    val file: File,
    val compressed: Boolean,
    val fellBackToOriginal: Boolean = false,
    val errorMessage: String? = null
)

object VideoCompressionPolicy {
    const val COMPACT_720P_SKIP_BYTES: Long = 15L * 1024 * 1024
    const val COMPACT_480P_SKIP_BYTES: Long = 8L * 1024 * 1024
    const val COMPACT_720P_MAX_BITRATE: Int = 2_500_000
    const val COMPACT_480P_MAX_BITRATE: Int = 1_300_000

    fun shouldSkipCompression(preset: VideoQualityPreset, meta: VideoMetadata): Boolean {
        if (preset == VideoQualityPreset.ORIGINAL) return true
        if (meta.fileSizeBytes <= 0L) return true
        val shortSide = if (meta.width > 0 && meta.height > 0) min(meta.width, meta.height) else 0
        return when (preset) {
            VideoQualityPreset.HD_720P ->
                meta.fileSizeBytes <= COMPACT_720P_SKIP_BYTES &&
                    shortSide in 1..720 &&
                    (meta.bitrateBps <= 0 || meta.bitrateBps <= COMPACT_720P_MAX_BITRATE)
            VideoQualityPreset.SD_480P ->
                meta.fileSizeBytes <= COMPACT_480P_SKIP_BYTES &&
                    shortSide in 1..480 &&
                    (meta.bitrateBps <= 0 || meta.bitrateBps <= COMPACT_480P_MAX_BITRATE)
            VideoQualityPreset.ORIGINAL -> true
        }
    }

    fun needsDownscale(preset: VideoQualityPreset, meta: VideoMetadata): Boolean {
        if (preset == VideoQualityPreset.ORIGINAL || preset.maxShortSide <= 0) return false
        val shortSide = if (meta.width > 0 && meta.height > 0) min(meta.width, meta.height) else 0
        return shortSide == 0 || shortSide > preset.maxShortSide
    }

    /**
     * Computes the output height to pass to Media3 Presentation.createForHeight so that the
     * video's short side matches preset.maxShortSide for both landscape and portrait videos.
     */
    fun targetHeightForShortSide(preset: VideoQualityPreset, meta: VideoMetadata): Int {
        if (preset.maxShortSide <= 0) return meta.height.coerceAtLeast(0)
        if (meta.width <= 0 || meta.height <= 0 || meta.width >= meta.height) {
            return preset.maxShortSide
        }
        // Portrait video (width < height): scale height proportionally so width == maxShortSide.
        val scaled = (preset.maxShortSide.toLong() * meta.height.toLong()) / meta.width.toLong()
        val evenHeight = ((scaled + 1L) / 2L) * 2L
        return evenHeight.toInt().coerceAtLeast(preset.maxShortSide)
    }

    fun estimateCompressedSizeBytes(preset: VideoQualityPreset, meta: VideoMetadata): Long {
        if (preset == VideoQualityPreset.ORIGINAL || meta.fileSizeBytes <= 0L) return meta.fileSizeBytes
        if (shouldSkipCompression(preset, meta)) return meta.fileSizeBytes
        if (meta.durationMs <= 0L) {
            // Conservative ratio fallback when duration is unknown
            val ratio = if (preset == VideoQualityPreset.SD_480P) 0.12 else 0.22
            return (meta.fileSizeBytes * ratio).toLong().coerceAtLeast(512 * 1024L).coerceAtMost(meta.fileSizeBytes)
        }
        val totalBps = (preset.targetVideoBitrateBps + preset.audioBitrateBps).toDouble()
        val est = ((totalBps / 8.0) * (meta.durationMs / 1000.0) * 1.05).toLong()
        return est.coerceAtLeast(256 * 1024L).coerceAtMost(meta.fileSizeBytes)
    }

    fun isVideoFileName(name: String): Boolean {
        val ext = name.substringAfterLast('.', "").lowercase()
        return ext in setOf("mp4", "mkv", "mov", "webm", "3gp", "avi", "m4v")
    }
}

object VideoCompressor {
    private const val TAG = "VideoCompressor"

    fun probeMetadata(file: File): VideoMetadata {
        val size = if (file.exists()) file.length() else 0L
        val retriever = MediaMetadataRetriever()
        return try {
            retriever.setDataSource(file.absolutePath)
            val rawW = retriever.extractMetadata(MediaMetadataRetriever.METADATA_KEY_VIDEO_WIDTH)?.toIntOrNull() ?: 0
            val rawH = retriever.extractMetadata(MediaMetadataRetriever.METADATA_KEY_VIDEO_HEIGHT)?.toIntOrNull() ?: 0
            val rot = retriever.extractMetadata(MediaMetadataRetriever.METADATA_KEY_VIDEO_ROTATION)?.toIntOrNull() ?: 0
            val (w, h) = if (rot == 90 || rot == 270) rawH to rawW else rawW to rawH
            val dur = retriever.extractMetadata(MediaMetadataRetriever.METADATA_KEY_DURATION)?.toLongOrNull() ?: 0L
            val br = retriever.extractMetadata(MediaMetadataRetriever.METADATA_KEY_BITRATE)?.toIntOrNull() ?: 0
            VideoMetadata(width = w, height = h, durationMs = dur, bitrateBps = br, fileSizeBytes = size)
        } catch (e: Exception) {
            Log.w(TAG, "Metadata probe failed for ${file.name}: ${e.message}")
            VideoMetadata(width = 0, height = 0, durationMs = 0L, bitrateBps = 0, fileSizeBytes = size)
        } finally {
            try { retriever.release() } catch (_: Exception) {}
        }
    }

    @OptIn(UnstableApi::class)
    suspend fun compressVideo(
        context: Context,
        inputFile: File,
        preset: VideoQualityPreset,
        onProgress: (Int) -> Unit = {}
    ): VideoCompressionResult {
        if (!inputFile.exists() || inputFile.length() <= 0L) {
            return VideoCompressionResult(file = inputFile, compressed = false, fellBackToOriginal = true, errorMessage = "Input file missing")
        }
        val meta = probeMetadata(inputFile)
        if (VideoCompressionPolicy.shouldSkipCompression(preset, meta)) {
            onProgress(100)
            return VideoCompressionResult(file = inputFile, compressed = false)
        }

        val outboxDir = File(context.filesDir, "outbox").apply { mkdirs() }
        val baseName = inputFile.nameWithoutExtension
        val outputFile = File(outboxDir, "${baseName}_${preset.id}.mp4")
        if (outputFile.exists()) outputFile.delete()

        val mainHandler = Handler(Looper.getMainLooper())

        return suspendCancellableCoroutine { cont ->
            var progressRunnable: Runnable? = null
            var transformerRef: Transformer? = null

            fun stopProgress() {
                progressRunnable?.let { mainHandler.removeCallbacks(it) }
                progressRunnable = null
            }

            mainHandler.post {
                try {
                    val encoderSettings = VideoEncoderSettings.Builder()
                        .setBitrate(preset.targetVideoBitrateBps)
                        .build()
                    val encoderFactory = DefaultEncoderFactory.Builder(context.applicationContext)
                        .setRequestedVideoEncoderSettings(encoderSettings)
                        .build()

                    val listener = object : Transformer.Listener {
                        override fun onCompleted(composition: Composition, exportResult: ExportResult) {
                            stopProgress()
                            onProgress(100)
                            if (cont.isActive) {
                                if (outputFile.exists() && outputFile.length() > 0L && outputFile.length() < inputFile.length()) {
                                    cont.resume(VideoCompressionResult(file = outputFile, compressed = true))
                                } else {
                                    // Compressed output not smaller than original; keep original
                                    if (outputFile.exists()) outputFile.delete()
                                    cont.resume(VideoCompressionResult(file = inputFile, compressed = false))
                                }
                            }
                        }

                        override fun onError(composition: Composition, exportResult: ExportResult, exportException: ExportException) {
                            stopProgress()
                            Log.w(TAG, "Media3 Transformer failed, falling back to original: ${exportException.message}")
                            if (outputFile.exists()) outputFile.delete()
                            if (cont.isActive) {
                                cont.resume(
                                    VideoCompressionResult(
                                        file = inputFile,
                                        compressed = false,
                                        fellBackToOriginal = true,
                                        errorMessage = exportException.message
                                    )
                                )
                            }
                        }
                    }

                    val transformer = Transformer.Builder(context.applicationContext)
                        .setVideoMimeType(MimeTypes.VIDEO_H264)
                        .setAudioMimeType(MimeTypes.AUDIO_AAC)
                        .setEncoderFactory(encoderFactory)
                        .addListener(listener)
                        .build()
                    transformerRef = transformer

                    val videoEffects = mutableListOf<Effect>()
                    if (VideoCompressionPolicy.needsDownscale(preset, meta)) {
                        val targetHeight = VideoCompressionPolicy.targetHeightForShortSide(preset, meta)
                        videoEffects.add(Presentation.createForHeight(targetHeight))
                    }
                    val editedItem = EditedMediaItem.Builder(MediaItem.fromUri(Uri.fromFile(inputFile)))
                        .setEffects(Effects(emptyList(), videoEffects))
                        .build()

                    transformer.start(editedItem, outputFile.absolutePath)

                    val progressHolder = ProgressHolder()
                    val poller = object : Runnable {
                        override fun run() {
                            if (!cont.isActive) return
                            val state = transformer.getProgress(progressHolder)
                            if (state == Transformer.PROGRESS_STATE_AVAILABLE) {
                                onProgress(progressHolder.progress.coerceIn(0, 99))
                            }
                            mainHandler.postDelayed(this, 150L)
                        }
                    }
                    progressRunnable = poller
                    mainHandler.postDelayed(poller, 150L)
                } catch (e: Throwable) {
                    stopProgress()
                    Log.w(TAG, "Transformer start error, falling back to original: ${e.message}")
                    if (outputFile.exists()) outputFile.delete()
                    if (cont.isActive) {
                        cont.resume(
                            VideoCompressionResult(
                                file = inputFile,
                                compressed = false,
                                fellBackToOriginal = true,
                                errorMessage = e.message
                            )
                        )
                    }
                }
            }

            cont.invokeOnCancellation {
                mainHandler.post {
                    stopProgress()
                    try { transformerRef?.cancel() } catch (_: Throwable) {}
                    if (outputFile.exists()) outputFile.delete()
                }
            }
        }
    }
}
