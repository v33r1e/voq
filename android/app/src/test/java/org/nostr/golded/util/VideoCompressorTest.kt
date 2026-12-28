package org.nostr.golded.util

import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

class VideoCompressorTest {

    @Test
    fun originalPresetAlwaysSkipsCompression() {
        val huge4K = VideoMetadata(
            width = 3840,
            height = 2160,
            durationMs = 60_000L,
            bitrateBps = 28_000_000,
            fileSizeBytes = 210L * 1024 * 1024
        )
        assertTrue(VideoCompressionPolicy.shouldSkipCompression(VideoQualityPreset.ORIGINAL, huge4K))
        assertFalse(VideoCompressionPolicy.needsDownscale(VideoQualityPreset.ORIGINAL, huge4K))
        assertEquals(huge4K.fileSizeBytes, VideoCompressionPolicy.estimateCompressedSizeBytes(VideoQualityPreset.ORIGINAL, huge4K))
    }

    @Test
    fun large4KVideoCompressesAndDownscalesFor720pAnd480p() {
        val huge4K = VideoMetadata(
            width = 3840,
            height = 2160,
            durationMs = 60_000L,
            bitrateBps = 28_000_000,
            fileSizeBytes = 210L * 1024 * 1024
        )
        assertFalse(VideoCompressionPolicy.shouldSkipCompression(VideoQualityPreset.HD_720P, huge4K))
        assertTrue(VideoCompressionPolicy.needsDownscale(VideoQualityPreset.HD_720P, huge4K))

        val est720 = VideoCompressionPolicy.estimateCompressedSizeBytes(VideoQualityPreset.HD_720P, huge4K)
        val est480 = VideoCompressionPolicy.estimateCompressedSizeBytes(VideoQualityPreset.SD_480P, huge4K)
        // 1 min @ 2.128 Mbps ~= 16.8 MB; 1 min @ 1.096 Mbps ~= 8.6 MB
        assertTrue("720p estimate should be ~12-22 MB, got $est720", est720 in (12L * 1024 * 1024)..(22L * 1024 * 1024))
        assertTrue("480p estimate should be smaller than 720p ($est480 vs $est720)", est480 < est720)
    }

    @Test
    fun compact720pVideoSkips720pCompressionButCompressesFor480p() {
        val compact = VideoMetadata(
            width = 1280,
            height = 720,
            durationMs = 20_000L,
            bitrateBps = 1_800_000,
            fileSizeBytes = 6L * 1024 * 1024
        )
        assertTrue(VideoCompressionPolicy.shouldSkipCompression(VideoQualityPreset.HD_720P, compact))
        assertFalse(VideoCompressionPolicy.needsDownscale(VideoQualityPreset.HD_720P, compact))
        assertFalse(VideoCompressionPolicy.shouldSkipCompression(VideoQualityPreset.SD_480P, compact))
        assertTrue(VideoCompressionPolicy.needsDownscale(VideoQualityPreset.SD_480P, compact))
    }

    @Test
    fun portrait1080x1920UsesShortSideForDownscaleDecision() {
        val portrait = VideoMetadata(
            width = 1080,
            height = 1920,
            durationMs = 30_000L,
            bitrateBps = 16_000_000,
            fileSizeBytes = 60L * 1024 * 1024
        )
        assertTrue(VideoCompressionPolicy.needsDownscale(VideoQualityPreset.HD_720P, portrait))
        assertFalse(VideoCompressionPolicy.shouldSkipCompression(VideoQualityPreset.HD_720P, portrait))
    }

    @Test
    fun videoExtensionDetectionMatchesSupportedFormats() {
        assertTrue(VideoCompressionPolicy.isVideoFileName("video_1234.mp4"))
        assertTrue(VideoCompressionPolicy.isVideoFileName("CLIP.MOV"))
        assertTrue(VideoCompressionPolicy.isVideoFileName("sample.mkv"))
        assertFalse(VideoCompressionPolicy.isVideoFileName("photo.jpg"))
        assertFalse(VideoCompressionPolicy.isVideoFileName("archive.zip"))
    }

    @Test
    fun targetHeightForShortSidePreservesPortraitAndLandscapeShortSide() {
        val landscape1080 = VideoMetadata(1920, 1080, 10_000L, 12_000_000, 30L * 1024 * 1024)
        assertEquals(720, VideoCompressionPolicy.targetHeightForShortSide(VideoQualityPreset.HD_720P, landscape1080))
        assertEquals(480, VideoCompressionPolicy.targetHeightForShortSide(VideoQualityPreset.SD_480P, landscape1080))

        val portrait1080 = VideoMetadata(1080, 1920, 10_000L, 12_000_000, 30L * 1024 * 1024)
        // Portrait 9:16 scaled to short side 720 -> 720x1280; short side 480 -> 480x854 (even)
        assertEquals(1280, VideoCompressionPolicy.targetHeightForShortSide(VideoQualityPreset.HD_720P, portrait1080))
        assertEquals(854, VideoCompressionPolicy.targetHeightForShortSide(VideoQualityPreset.SD_480P, portrait1080))

        val square = VideoMetadata(1080, 1080, 10_000L, 12_000_000, 30L * 1024 * 1024)
        assertEquals(720, VideoCompressionPolicy.targetHeightForShortSide(VideoQualityPreset.HD_720P, square))
    }
}
