package org.nostr.golded.ui.components

import androidx.compose.ui.res.stringResource
import org.nostr.golded.R
import android.graphics.Bitmap
import android.graphics.BitmapFactory
import android.util.Base64
import android.util.Log
import androidx.compose.foundation.Image
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.filled.Close
import androidx.compose.material.icons.filled.Download
import androidx.compose.material.icons.filled.Image
import androidx.compose.material.icons.filled.ZoomIn
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.ImageBitmap
import androidx.compose.ui.graphics.asImageBitmap
import androidx.compose.ui.layout.ContentScale
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import androidx.compose.ui.window.Dialog
import androidx.compose.ui.window.DialogProperties
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.withContext
import org.nostr.golded.theme.*
import java.net.URL

@Composable
fun ImageAttachmentView(
    imageUrl: String,
    attachmentName: String? = null,
    onSaveClick: (() -> Unit)? = null,
    modifier: Modifier = Modifier
) {
    var imageBitmap by remember(imageUrl) { mutableStateOf<ImageBitmap?>(null) }
    var isLoading by remember(imageUrl) { mutableStateOf(true) }
    var loadError by remember(imageUrl) { mutableStateOf(false) }
    var showFullscreen by remember { mutableStateOf(false) }

    LaunchedEffect(imageUrl) {
        isLoading = true
        loadError = false
        withContext(Dispatchers.IO) {
            try {
                val cleanUrl = imageUrl.trim()
                if (cleanUrl.startsWith("data:", ignoreCase = true) && cleanUrl.contains("base64,")) {
                    val parts = cleanUrl.split("base64,", limit = 2)
                    if (parts.size == 2) {
                        val decodedBytes = Base64.decode(parts[1].trim(), Base64.DEFAULT)
                        val bmp = org.nostr.golded.util.ImageUtils.decodeByteArrayWithExif(decodedBytes)
                        imageBitmap = bmp?.asImageBitmap()
                    }
                } else if (cleanUrl.startsWith("nostr-media://", ignoreCase = true) ||
                    cleanUrl.substringAfter('#', "").let { frag ->
                        frag.contains("key=") || frag.contains("k2=") || frag.contains("k3=") ||
                        frag.contains("v=2") || frag.contains("v=3")
                    }) {
                    // Encrypted E2E media URLs must always be fetched and decrypted via Go core (TorManager-aware).
                    loadError = true
                } else if (cleanUrl.startsWith("http://", ignoreCase = true) || cleanUrl.startsWith("https://", ignoreCase = true)) {
                    URL(cleanUrl).openStream().use { stream ->
                        val bytes = stream.readBytes()
                        val bmp = org.nostr.golded.util.ImageUtils.decodeByteArrayWithExif(bytes)
                        imageBitmap = bmp?.asImageBitmap()
                    }
                } else if (cleanUrl.length > 255 && !cleanUrl.startsWith("/") && !cleanUrl.startsWith("file://")) {
                    // Direct Base64 thumbnail string: bypass File() to prevent ENAMETOOLONG
                    val decodedBytes = Base64.decode(cleanUrl, Base64.DEFAULT)
                    val bmp = org.nostr.golded.util.ImageUtils.decodeByteArrayWithExif(decodedBytes)
                    imageBitmap = bmp?.asImageBitmap()
                } else {
                    val fPath = if (cleanUrl.startsWith("file://")) cleanUrl.removePrefix("file://") else cleanUrl
                    val isCandidatePath = fPath.length < 500 && (fPath.startsWith("/") || fPath.contains(java.io.File.separatorChar))
                    var loaded = false
                    if (isCandidatePath) {
                        try {
                            val localFile = java.io.File(fPath)
                            if (localFile.exists() && localFile.isFile && localFile.length() > 0) {
                                val boundsOptions = BitmapFactory.Options().apply { inJustDecodeBounds = true }
                                BitmapFactory.decodeFile(localFile.absolutePath, boundsOptions)
                                val maxDim = 800
                                var inSampleSize = 1
                                if (boundsOptions.outWidth > maxDim || boundsOptions.outHeight > maxDim) {
                                    val halfH = boundsOptions.outHeight / 2
                                    val halfW = boundsOptions.outWidth / 2
                                    while ((halfH / inSampleSize) >= maxDim && (halfW / inSampleSize) >= maxDim) {
                                        inSampleSize *= 2
                                    }
                                }
                                val decodeOptions = BitmapFactory.Options().apply {
                                    this.inSampleSize = inSampleSize
                                    inPreferredConfig = Bitmap.Config.RGB_565
                                }
                                val rawBmp = BitmapFactory.decodeFile(localFile.absolutePath, decodeOptions)
                                if (rawBmp != null) {
                                    imageBitmap = rawBmp.asImageBitmap()
                                    loaded = true
                                }
                            }
                        } catch (e: Throwable) {
                            Log.w("NostrGoldED", "Error reading local image file: ${e.message}")
                        }
                    }
                    if (!loaded) {
                        try {
                            val decodedBytes = Base64.decode(cleanUrl, Base64.DEFAULT)
                            val bmp = org.nostr.golded.util.ImageUtils.decodeByteArrayWithExif(decodedBytes)
                            imageBitmap = bmp?.asImageBitmap()
                        } catch (_: Throwable) {
                            loadError = true
                        }
                    }
                }
            } catch (e: Exception) {
                Log.w("NostrGoldED", "Could not load image: ${e.message}")
                loadError = true
            } finally {
                isLoading = false
            }
        }
    }

    Column(
        modifier = modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(12.dp))
            .background(SurfaceDark)
            .border(1.dp, GoldPrimary.copy(alpha = 0.4f), RoundedCornerShape(12.dp))
            .padding(8.dp)
    ) {
        // Image Title / Attachment Header
        Row(
            modifier = Modifier.fillMaxWidth(),
            horizontalArrangement = Arrangement.SpaceBetween,
            verticalAlignment = Alignment.CenterVertically
        ) {
            Row(
                verticalAlignment = Alignment.CenterVertically,
                modifier = Modifier.weight(1f)
            ) {
                Icon(
                    imageVector = Icons.Default.Image,
                    contentDescription = "Image",
                    tint = GoldPrimary,
                    modifier = Modifier.size(16.dp)
                )
                Spacer(modifier = Modifier.width(6.dp))
                Text(
                    text = attachmentName ?: "Image",
                    color = GoldPrimary,
                    fontSize = 12.sp,
                    fontFamily = FontFamily.Monospace,
                    fontWeight = FontWeight.Bold,
                    maxLines = 1
                )
            }

            if (onSaveClick != null) {
                IconButton(
                    onClick = onSaveClick,
                    modifier = Modifier.size(28.dp)
                ) {
                    Icon(
                        imageVector = Icons.Default.Download,
                        contentDescription = "Save",
                        tint = GoldPrimary,
                        modifier = Modifier.size(18.dp)
                    )
                }
            }
        }

        Spacer(modifier = Modifier.height(6.dp))

        // Image Container / Thumbnail
        Box(
            modifier = Modifier
                .fillMaxWidth()
                .heightIn(min = 120.dp, max = 240.dp)
                .clip(RoundedCornerShape(8.dp))
                .background(SurfaceCard)
                .clickable(enabled = imageBitmap != null) { showFullscreen = true },
            contentAlignment = Alignment.Center
        ) {
            when {
                isLoading -> {
                    CircularProgressIndicator(
                        color = GoldPrimary,
                        modifier = Modifier.size(32.dp),
                        strokeWidth = 2.dp
                    )
                }
                loadError || imageBitmap == null -> {
                    Column(
                        horizontalAlignment = Alignment.CenterHorizontally,
                        verticalArrangement = Arrangement.Center,
                        modifier = Modifier.padding(16.dp)
                    ) {
                        Icon(
                            imageVector = Icons.Default.Image,
                            contentDescription = "Error",
                            tint = TextMuted,
                            modifier = Modifier.size(36.dp)
                        )
                        Spacer(modifier = Modifier.height(4.dp))
                        Text(
                            text = stringResource(R.string.image_load_failed),
                            fontSize = 11.sp,
                            color = TextMuted,
                            fontFamily = FontFamily.Monospace
                        )
                    }
                }
                else -> {
                    Image(
                        bitmap = imageBitmap!!,
                        contentDescription = attachmentName ?: "Attachment",
                        contentScale = ContentScale.Crop,
                        modifier = Modifier.fillMaxSize()
                    )

                    // Overlay hint to expand
                    Box(
                        modifier = Modifier
                            .align(Alignment.BottomEnd)
                            .padding(6.dp)
                            .background(BackgroundDark.copy(alpha = 0.7f), RoundedCornerShape(4.dp))
                            .padding(horizontal = 6.dp, vertical = 2.dp)
                    ) {
                        Row(verticalAlignment = Alignment.CenterVertically) {
                            Icon(
                                imageVector = Icons.Default.ZoomIn,
                                contentDescription = "Zoom",
                                tint = TextPrimary,
                                modifier = Modifier.size(12.dp)
                            )
                            Spacer(modifier = Modifier.width(3.dp))
                            Text(
                                text = stringResource(R.string.image_zoom),
                                fontSize = 10.sp,
                                color = TextPrimary,
                                fontFamily = FontFamily.Monospace
                            )
                        }
                    }
                }
            }
        }
    }

    // Fullscreen Image Dialog
    if (showFullscreen && imageBitmap != null) {
        Dialog(
            onDismissRequest = { showFullscreen = false },
            properties = DialogProperties(usePlatformDefaultWidth = false)
        ) {
            Surface(
                modifier = Modifier.fillMaxSize(),
                color = BackgroundDark.copy(alpha = 0.95f)
            ) {
                Box(modifier = Modifier.fillMaxSize()) {
                    Image(
                        bitmap = imageBitmap!!,
                        contentDescription = attachmentName,
                        contentScale = ContentScale.Fit,
                        modifier = Modifier
                            .fillMaxSize()
                            .padding(16.dp)
                    )

                    // Top Bar with Close and Save
                    Row(
                        modifier = Modifier
                            .fillMaxWidth()
                            .padding(16.dp)
                            .align(Alignment.TopCenter),
                        horizontalArrangement = Arrangement.SpaceBetween,
                        verticalAlignment = Alignment.CenterVertically
                    ) {
                        Text(
                            text = attachmentName ?: stringResource(R.string.image_view_title),
                            color = GoldPrimary,
                            fontSize = 14.sp,
                            fontFamily = FontFamily.Monospace,
                            fontWeight = FontWeight.Bold,
                            maxLines = 1,
                            modifier = Modifier.weight(1f)
                        )

                        Row {
                            if (onSaveClick != null) {
                                IconButton(onClick = onSaveClick) {
                                    Icon(
                                        imageVector = Icons.Default.Download,
                                        contentDescription = "Save",
                                        tint = GoldPrimary
                                    )
                                }
                            }

                            IconButton(onClick = { showFullscreen = false }) {
                                Icon(
                                    imageVector = Icons.Default.Close,
                                    contentDescription = "Close",
                                    tint = TextPrimary
                                )
                            }
                        }
                    }
                }
            }
        }
    }
}
