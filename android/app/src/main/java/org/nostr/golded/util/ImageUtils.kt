package org.nostr.golded.util

import android.graphics.Bitmap
import android.graphics.BitmapFactory
import android.graphics.Matrix
import android.media.ExifInterface
import android.util.Log
import java.io.ByteArrayInputStream
import java.io.File
import java.io.FileOutputStream

object ImageUtils {

    /**
     * Reads the EXIF orientation of the image file and rotates the bitmap if necessary,
     * overwriting the file with the properly oriented image.
     */
    fun fixImageRotation(imageFile: File): File {
        if (!imageFile.exists() || imageFile.length() == 0L) return imageFile

        try {
            val exif = ExifInterface(imageFile.absolutePath)
            val orientation = exif.getAttributeInt(
                ExifInterface.TAG_ORIENTATION,
                ExifInterface.ORIENTATION_NORMAL
            )

            val rotationDegrees = when (orientation) {
                ExifInterface.ORIENTATION_ROTATE_90 -> 90f
                ExifInterface.ORIENTATION_ROTATE_180 -> 180f
                ExifInterface.ORIENTATION_ROTATE_270 -> 270f
                else -> 0f
            }

            if (rotationDegrees == 0f) {
                return imageFile
            }

            Log.d("NostrGoldED", "Image ${imageFile.name} has EXIF rotation ${rotationDegrees}°, rotating to normal...")

            val originalBitmap = BitmapFactory.decodeFile(imageFile.absolutePath) ?: return imageFile
            val matrix = Matrix().apply {
                postRotate(rotationDegrees)
            }

            val rotatedBitmap = Bitmap.createBitmap(
                originalBitmap,
                0,
                0,
                originalBitmap.width,
                originalBitmap.height,
                matrix,
                true
            )

            FileOutputStream(imageFile).use { out ->
                rotatedBitmap.compress(Bitmap.CompressFormat.JPEG, 92, out)
                out.flush()
            }

            try {
                val newExif = ExifInterface(imageFile.absolutePath)
                newExif.setAttribute(ExifInterface.TAG_ORIENTATION, ExifInterface.ORIENTATION_NORMAL.toString())
                newExif.saveAttributes()
            } catch (e: Exception) {
                Log.w("NostrGoldED", "Could not save updated EXIF orientation: ${e.message}")
            }

            if (originalBitmap != rotatedBitmap) {
                originalBitmap.recycle()
            }
            rotatedBitmap.recycle()
        } catch (e: Exception) {
            Log.e("NostrGoldED", "Error fixing image rotation for ${imageFile.absolutePath}: ${e.message}", e)
        }

        return imageFile
    }

    /**
     * Processes any image file (JPEG, PNG, WEBP, HEIC, Camera capture) and guarantees:
     * 1. EXIF rotation is corrected.
     * 2. Image dimensions are downscaled (max 800px on the longest side).
     * 3. Image is compressed to standard JPEG with quality adjusted so the file size is <= 45KB.
     * This ensures the Base64 DataURI fits comfortably within Nostr relay limits (typically 64KB - 100KB).
     */
    fun processAndCompressImageForNostr(imageFile: File, maxDimension: Int = 500, targetMaxBytes: Long = 20 * 1024): File {
        if (!imageFile.exists() || imageFile.length() == 0L) return imageFile

        try {
            // 1. Check EXIF rotation first
            var rotationDegrees = 0f
            try {
                val exif = ExifInterface(imageFile.absolutePath)
                val orientation = exif.getAttributeInt(
                    ExifInterface.TAG_ORIENTATION,
                    ExifInterface.ORIENTATION_NORMAL
                )
                rotationDegrees = when (orientation) {
                    ExifInterface.ORIENTATION_ROTATE_90 -> 90f
                    ExifInterface.ORIENTATION_ROTATE_180 -> 180f
                    ExifInterface.ORIENTATION_ROTATE_270 -> 270f
                    else -> 0f
                }
            } catch (e: Exception) {
                Log.w("NostrGoldED", "Could not read EXIF from ${imageFile.name}: ${e.message}")
            }

            // 2. Decode bitmap dimensions only to calculate sample size
            val boundsOptions = BitmapFactory.Options().apply { inJustDecodeBounds = true }
            BitmapFactory.decodeFile(imageFile.absolutePath, boundsOptions)
            var srcW = boundsOptions.outWidth
            var srcH = boundsOptions.outHeight
            if (srcW <= 0 || srcH <= 0) {
                return fixImageRotation(imageFile)
            }

            var inSampleSize = 1
            while (srcW / (inSampleSize * 2) >= maxDimension && srcH / (inSampleSize * 2) >= maxDimension) {
                inSampleSize *= 2
            }

            // 3. Decode scaled bitmap
            val decodeOptions = BitmapFactory.Options().apply {
                this.inSampleSize = inSampleSize
                inPreferredConfig = Bitmap.Config.RGB_565 // saves memory and fast
            }
            val decodedBitmap = BitmapFactory.decodeFile(imageFile.absolutePath, decodeOptions)
                ?: return fixImageRotation(imageFile)

            // 4. Apply rotation and fine scaling
            val matrix = Matrix()
            if (rotationDegrees != 0f) {
                matrix.postRotate(rotationDegrees)
            }

            val curW = decodedBitmap.width
            val curH = decodedBitmap.height
            val maxCurDim = maxOf(curW, curH)
            if (maxCurDim > maxDimension) {
                val scale = maxDimension.toFloat() / maxCurDim.toFloat()
                matrix.postScale(scale, scale)
            }

            val finalBitmap = Bitmap.createBitmap(
                decodedBitmap,
                0,
                0,
                curW,
                curH,
                matrix,
                true
            )

            // 5. Compress to JPEG with quality adjustment to fit targetMaxBytes
            var quality = 75
            var compressedBytes: ByteArray
            while (quality >= 30) {
                val baos = java.io.ByteArrayOutputStream()
                finalBitmap.compress(Bitmap.CompressFormat.JPEG, quality, baos)
                compressedBytes = baos.toByteArray()
                if (compressedBytes.size <= targetMaxBytes || quality <= 35) {
                    FileOutputStream(imageFile).use { out ->
                        out.write(compressedBytes)
                        out.flush()
                    }
                    Log.i("NostrGoldED", "Image ${imageFile.name} optimized for Nostr: ${compressedBytes.size / 1024} KB (quality=$quality, ${finalBitmap.width}x${finalBitmap.height})")
                    break
                }
                quality -= 15
            }

            if (decodedBitmap != finalBitmap) {
                decodedBitmap.recycle()
            }
            finalBitmap.recycle()
        } catch (e: Exception) {
            Log.e("NostrGoldED", "Error optimizing image for Nostr: ${e.message}", e)
            return fixImageRotation(imageFile)
        }

        return imageFile
    }

    /**
     * Decodes a byte array into a Bitmap, downsampling oversized images to avoid GC/OOM stalls
     * and automatically applying EXIF orientation rotation if present.
     */
    fun decodeByteArrayWithExif(bytes: ByteArray, maxDim: Int = 1280): Bitmap? {
        try {
            val bounds = BitmapFactory.Options().apply { inJustDecodeBounds = true }
            BitmapFactory.decodeByteArray(bytes, 0, bytes.size, bounds)
            var inSampleSize = 1
            if (bounds.outWidth > maxDim || bounds.outHeight > maxDim) {
                val halfW = bounds.outWidth / 2
                val halfH = bounds.outHeight / 2
                while ((halfW / inSampleSize) >= maxDim && (halfH / inSampleSize) >= maxDim) {
                    inSampleSize *= 2
                }
            }
            val decodeOpts = BitmapFactory.Options().apply {
                this.inSampleSize = inSampleSize
            }
            val original = BitmapFactory.decodeByteArray(bytes, 0, bytes.size, decodeOpts) ?: return null
            if (android.os.Build.VERSION.SDK_INT >= android.os.Build.VERSION_CODES.N) {
                try {
                    ByteArrayInputStream(bytes).use { stream ->
                        val exif = ExifInterface(stream)
                        val orientation = exif.getAttributeInt(
                            ExifInterface.TAG_ORIENTATION,
                            ExifInterface.ORIENTATION_NORMAL
                        )
                        val rotationDegrees = when (orientation) {
                            ExifInterface.ORIENTATION_ROTATE_90 -> 90f
                            ExifInterface.ORIENTATION_ROTATE_180 -> 180f
                            ExifInterface.ORIENTATION_ROTATE_270 -> 270f
                            else -> 0f
                        }
                        if (rotationDegrees != 0f) {
                            val matrix = Matrix().apply { postRotate(rotationDegrees) }
                            val rotated = Bitmap.createBitmap(
                                original,
                                0,
                                0,
                                original.width,
                                original.height,
                                matrix,
                                true
                            )
                            if (rotated != original) {
                                original.recycle()
                            }
                            return rotated
                        }
                    }
                } catch (e: Throwable) {
                    Log.w("NostrGoldED", "Failed to parse EXIF from byte array: ${e.message}")
                }
            }
            return original
        } catch (t: Throwable) {
            Log.e("NostrGoldED", "Failed to decode byte array bitmap: ${t.message}")
            return null
        }
    }

    /**
     * Checks if an attachment is an image based on its filename or URL.
     * Avoids allocating lowercase copies of huge base64 data URIs on the main thread.
     */
    fun isImageAttachment(fileName: String?, url: String?): Boolean {
        if (!url.isNullOrBlank()) {
            val trimmedStart = url.trimStart()
            if (trimmedStart.startsWith("data:image/", ignoreCase = true)) return true
            if (!trimmedStart.startsWith("data:", ignoreCase = true) && trimmedStart.length < 2048) {
                val cleanPath = trimmedStart.trimEnd().substringBefore("?").substringBefore("#").lowercase()
                if (listOf(".png", ".jpg", ".jpeg", ".gif", ".webp", ".bmp", ".ico", ".svg").any { cleanPath.endsWith(it) }) {
                    return true
                }
            }
        }
        if (!fileName.isNullOrBlank()) {
            val f = fileName.trim().lowercase()
            return listOf(".png", ".jpg", ".jpeg", ".gif", ".webp", ".bmp", ".ico", ".svg").any { f.endsWith(it) }
        }
        return false
    }

    /**
     * Checks if an attachment is a video based on its filename or URL.
     * Avoids allocating lowercase copies of huge base64 data URIs on the main thread.
     */
    fun isVideoAttachment(fileName: String?, url: String?): Boolean {
        if (!url.isNullOrBlank()) {
            val trimmedStart = url.trimStart()
            if (trimmedStart.startsWith("data:video/", ignoreCase = true)) return true
            if (!trimmedStart.startsWith("data:", ignoreCase = true) && trimmedStart.length < 2048) {
                val cleanPath = trimmedStart.trimEnd().substringBefore("?").substringBefore("#").lowercase()
                if (listOf(".mp4", ".webm", ".mov", ".mkv", ".avi", ".3gp", ".m4v").any { cleanPath.endsWith(it) }) {
                    return true
                }
            }
        }
        if (!fileName.isNullOrBlank()) {
            val f = fileName.trim().lowercase()
            return listOf(".mp4", ".webm", ".mov", ".mkv", ".avi", ".3gp", ".m4v").any { f.endsWith(it) }
        }
        return false
    }

    /**
     * Resolves an attachment file path on disk, searching common locations in context.filesDir
     * if the original path does not exist.
     */
    fun resolveAttachmentPath(context: android.content.Context, originalPath: String?, fileName: String?): String? {
        if (!originalPath.isNullOrBlank()) {
            val file = File(originalPath)
            if (file.exists() && file.isFile && file.length() > 0) {
                return file.absolutePath
            }
        }
        val candidateNames = mutableListOf<String>()
        if (!originalPath.isNullOrBlank()) {
            candidateNames.add(File(originalPath).name)
        }
        if (!fileName.isNullOrBlank()) {
            candidateNames.add(fileName)
        }
        val filesDir = context.filesDir ?: return originalPath
        val searchDirs = listOf(
            filesDir,
            File(filesDir, "attachments"),
            File(filesDir, "downloads")
        )
        for (name in candidateNames) {
            for (dir in searchDirs) {
                val f = File(dir, name)
                if (f.exists() && f.isFile && f.length() > 0) {
                    return f.absolutePath
                }
            }
            val networksDir = File(filesDir, "networks")
            if (networksDir.isDirectory) {
                val subDirs = networksDir.listFiles() ?: emptyArray()
                for (sub in subDirs) {
                    if (sub.isDirectory) {
                        val netAtt = File(sub, "attachments/$name")
                        if (netAtt.exists() && netAtt.isFile && netAtt.length() > 0) {
                            return netAtt.absolutePath
                        }
                        val netDl = File(sub, "downloads/$name")
                        if (netDl.exists() && netDl.isFile && netDl.length() > 0) {
                            return netDl.absolutePath
                        }
                    }
                }
            }
        }
        return originalPath
    }
}
