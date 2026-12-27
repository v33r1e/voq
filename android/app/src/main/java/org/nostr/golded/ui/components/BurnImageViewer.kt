package org.nostr.golded.ui.components

import android.app.Activity
import android.content.Context
import android.content.ContextWrapper
import android.graphics.Bitmap
import android.graphics.BitmapFactory
import android.util.Base64
import android.view.WindowManager
import androidx.activity.compose.BackHandler
import androidx.compose.foundation.BorderStroke
import androidx.compose.foundation.Image
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.material3.*
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.blur
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.asImageBitmap
import androidx.compose.ui.layout.ContentScale
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalLifecycleOwner
import androidx.compose.ui.platform.LocalView
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.text.font.FontStyle
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.input.KeyboardType
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import androidx.compose.ui.window.Dialog
import androidx.compose.ui.window.DialogProperties
import androidx.compose.ui.window.DialogWindowProvider
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.LifecycleEventObserver
import kotlinx.coroutines.delay
import org.nostr.golded.R
import org.nostr.golded.viewmodel.BurnMediaModel
import java.util.Arrays

private val BurnOrange = Color(0xFFF97316)
private val BurnRed = Color(0xFFDC2626)

private fun Context.findHostActivity(): Activity? {
    var ctx = this
    while (ctx is ContextWrapper) {
        if (ctx is Activity) return ctx
        ctx = ctx.baseContext
    }
    return null
}

fun isRasterImagePath(path: String?): Boolean {
    if (path.isNullOrBlank()) return false
    val lower = path.lowercase().substringBefore('?')
    return lower.endsWith(".jpg") ||
        lower.endsWith(".jpeg") ||
        lower.endsWith(".png") ||
        lower.endsWith(".webp") ||
        lower.endsWith(".gif") ||
        lower.endsWith(".bmp")
}

@Composable
fun BurnMediaCard(
    burnMedia: BurnMediaModel,
    onTapToView: () -> Unit,
    modifier: Modifier = Modifier
) {
    if (burnMedia.burned) {
        Surface(
            modifier = modifier.padding(top = 4.dp),
            shape = RoundedCornerShape(8.dp),
            color = Color(0x331E293B),
            border = BorderStroke(1.dp, Color(0x5594A3B8))
        ) {
            Row(
                modifier = Modifier.padding(horizontal = 10.dp, vertical = 6.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(6.dp)
            ) {
                Text(
                    text = "🔥 ${stringResource(R.string.burn_photo_burned)}",
                    color = Color(0xFF94A3B8),
                    fontSize = 12.sp,
                    fontStyle = FontStyle.Italic
                )
            }
        }
        return
    }

    val thumbBmp = remember(burnMedia.burnId, burnMedia.thumbBlurB64) {
        if (burnMedia.thumbBlurB64.isBlank()) null
        else try {
            val cleanB64 = burnMedia.thumbBlurB64.substringAfter("base64,", burnMedia.thumbBlurB64).trim()
            val raw = Base64.decode(cleanB64, Base64.DEFAULT)
            BitmapFactory.decodeByteArray(raw, 0, raw.size)
        } catch (_: Throwable) {
            null
        }
    }

    Box(
        modifier = modifier
            .padding(top = 4.dp)
            .size(width = 210.dp, height = 140.dp)
            .clip(RoundedCornerShape(10.dp))
            .background(Color(0xFF0F172A))
            .border(1.dp, BurnOrange.copy(alpha = 0.6f), RoundedCornerShape(10.dp))
            .clickable { onTapToView() },
        contentAlignment = Alignment.Center
    ) {
        if (thumbBmp != null) {
            Image(
                bitmap = thumbBmp.asImageBitmap(),
                contentDescription = null,
                contentScale = ContentScale.Crop,
                modifier = Modifier
                    .fillMaxSize()
                    .blur(10.dp)
            )
            Box(
                modifier = Modifier
                    .fillMaxSize()
                    .background(Color.Black.copy(alpha = 0.25f))
            )
        }
        Surface(
            shape = RoundedCornerShape(999.dp),
            color = Color(0xCC0F172A),
            border = BorderStroke(1.dp, BurnOrange)
        ) {
            Text(
                text = "🔥 ${stringResource(R.string.burn_tap_to_view)} (${burnMedia.ttlSeconds}s)",
                color = Color(0xFFFFEDD5),
                fontSize = 12.sp,
                fontWeight = FontWeight.Bold,
                modifier = Modifier.padding(horizontal = 12.dp, vertical = 6.dp)
            )
        }
    }
}

@Composable
fun BurnComposerControlRow(
    burnEnabled: Boolean,
    ttlSeconds: Int,
    onToggle: () -> Unit,
    onSelectTTL: (Int) -> Unit,
    modifier: Modifier = Modifier
) {
    var showCustomDialog by remember { mutableStateOf(false) }
    var customInput by remember(ttlSeconds) { mutableStateOf(ttlSeconds.toString()) }
    val presets = listOf(1, 5, 10, 30, 60)

    Row(
        modifier = modifier
            .fillMaxWidth()
            .horizontalScroll(rememberScrollState())
            .padding(horizontal = 8.dp, vertical = 4.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(6.dp)
    ) {
        Surface(
            shape = RoundedCornerShape(999.dp),
            color = if (burnEnabled) BurnRed else Color(0xFF1E293B),
            border = BorderStroke(1.dp, if (burnEnabled) BurnOrange else BurnOrange.copy(alpha = 0.45f)),
            modifier = Modifier.clickable { onToggle() }
        ) {
            Text(
                text = "🔥 ${stringResource(R.string.burn_toggle_label)}",
                color = if (burnEnabled) Color.White else Color(0xFFFDBA74),
                fontSize = 11.sp,
                fontWeight = FontWeight.Bold,
                modifier = Modifier.padding(horizontal = 10.dp, vertical = 4.dp)
            )
        }

        if (burnEnabled) {
            presets.forEach { sec ->
                val selected = ttlSeconds == sec
                Surface(
                    shape = RoundedCornerShape(999.dp),
                    color = if (selected) BurnOrange else Color(0xFF0F172A),
                    border = BorderStroke(1.dp, BurnOrange.copy(alpha = 0.6f)),
                    modifier = Modifier.clickable { onSelectTTL(sec) }
                ) {
                    Text(
                        text = "${sec}s",
                        color = if (selected) Color.Black else Color(0xFFFED7AA),
                        fontSize = 11.sp,
                        fontWeight = FontWeight.SemiBold,
                        modifier = Modifier.padding(horizontal = 8.dp, vertical = 4.dp)
                    )
                }
            }
            val isCustom = ttlSeconds !in presets
            Surface(
                shape = RoundedCornerShape(999.dp),
                color = if (isCustom) BurnOrange else Color(0xFF0F172A),
                border = BorderStroke(1.dp, BurnOrange.copy(alpha = 0.6f)),
                modifier = Modifier.clickable {
                    customInput = ttlSeconds.toString()
                    showCustomDialog = true
                }
            ) {
                Text(
                    text = if (isCustom) "${ttlSeconds}s" else stringResource(R.string.burn_ttl_custom),
                    color = if (isCustom) Color.Black else Color(0xFFFED7AA),
                    fontSize = 11.sp,
                    fontWeight = FontWeight.SemiBold,
                    modifier = Modifier.padding(horizontal = 8.dp, vertical = 4.dp)
                )
            }
        }
    }

    if (showCustomDialog) {
        AlertDialog(
            onDismissRequest = { showCustomDialog = false },
            title = { Text(stringResource(R.string.burn_toggle_title)) },
            text = {
                OutlinedTextField(
                    value = customInput,
                    onValueChange = { s -> customInput = s.filter { it.isDigit() }.take(3) },
                    label = { Text("1 - 300s") },
                    singleLine = true,
                    keyboardOptions = KeyboardOptions(keyboardType = KeyboardType.Number)
                )
            },
            confirmButton = {
                TextButton(onClick = {
                    val parsed = customInput.toIntOrNull()?.coerceIn(1, 300) ?: 10
                    onSelectTTL(parsed)
                    showCustomDialog = false
                }) {
                    Text("OK")
                }
            },
            dismissButton = {
                TextButton(onClick = { showCustomDialog = false }) {
                    Text(stringResource(android.R.string.cancel))
                }
            }
        )
    }
}

@Composable
fun BurnImageViewerDialog(
    burnId: String,
    ttlSeconds: Int,
    imageBytes: ByteArray,
    onDismissAndBurn: () -> Unit
) {
    val context = LocalContext.current
    val lifecycleOwner = LocalLifecycleOwner.current
    var remaining by remember(burnId) { mutableIntStateOf(ttlSeconds.coerceIn(1, 300)) }
    var burnedOnce by remember(burnId) { mutableStateOf(false) }

    val triggerBurn: () -> Unit = remember(burnId, onDismissAndBurn) {
        {
            if (!burnedOnce) {
                burnedOnce = true
                onDismissAndBurn()
            }
        }
    }

    // Decode strictly in RAM and zero the input ByteArray immediately.
    val decodedBitmap: Bitmap? = remember(burnId) {
        try {
            BitmapFactory.decodeByteArray(imageBytes, 0, imageBytes.size)
        } catch (_: Throwable) {
            null
        } finally {
            Arrays.fill(imageBytes, 0.toByte())
        }
    }

    // Recycle decoded bitmap as soon as viewer leaves composition.
    DisposableEffect(burnId, decodedBitmap) {
        onDispose {
            try {
                if (decodedBitmap != null && !decodedBitmap.isRecycled) {
                    decodedBitmap.recycle()
                }
            } catch (_: Throwable) {}
            triggerBurn()
        }
    }

    // Immediately burn if app goes to background (ON_PAUSE / ON_STOP).
    DisposableEffect(lifecycleOwner, burnId) {
        val observer = LifecycleEventObserver { _, event ->
            if (event == Lifecycle.Event.ON_PAUSE || event == Lifecycle.Event.ON_STOP) {
                triggerBurn()
            }
        }
        lifecycleOwner.lifecycle.addObserver(observer)
        onDispose {
            lifecycleOwner.lifecycle.removeObserver(observer)
        }
    }

    // Live countdown timer.
    LaunchedEffect(burnId) {
        while (remaining > 0 && !burnedOnce) {
            delay(1000L)
            remaining -= 1
        }
        if (!burnedOnce) {
            triggerBurn()
        }
    }

    Dialog(
        onDismissRequest = { triggerBurn() },
        properties = DialogProperties(
            usePlatformDefaultWidth = false,
            dismissOnBackPress = true,
            dismissOnClickOutside = false
        )
    ) {
        val dialogView = LocalView.current

        // Scoped FLAG_SECURE strictly while this Dialog is open; always restored on dispose!
        DisposableEffect(dialogView) {
            val dialogWindow = (dialogView.parent as? DialogWindowProvider)?.window
            val activityWindow = context.findHostActivity()?.window
            val prevActivitySecure = if (activityWindow != null) {
                (activityWindow.attributes.flags and WindowManager.LayoutParams.FLAG_SECURE) != 0
            } else false

            dialogWindow?.addFlags(WindowManager.LayoutParams.FLAG_SECURE)
            activityWindow?.addFlags(WindowManager.LayoutParams.FLAG_SECURE)

            onDispose {
                dialogWindow?.clearFlags(WindowManager.LayoutParams.FLAG_SECURE)
                if (!prevActivitySecure) {
                    activityWindow?.clearFlags(WindowManager.LayoutParams.FLAG_SECURE)
                }
            }
        }

        BackHandler { triggerBurn() }

        Box(
            modifier = Modifier
                .fillMaxSize()
                .background(Color(0xF5020617))
                .systemBarsPadding()
                .padding(16.dp)
        ) {
            // Top bar: countdown pill + close button
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .align(Alignment.TopCenter),
                horizontalArrangement = Arrangement.SpaceBetween,
                verticalAlignment = Alignment.CenterVertically
            ) {
                Surface(
                    shape = RoundedCornerShape(999.dp),
                    color = BurnRed.copy(alpha = 0.35f),
                    border = BorderStroke(1.dp, BurnOrange)
                ) {
                    Text(
                        text = "🔥 ${remaining}s",
                        color = Color(0xFFFED7AA),
                        fontSize = 15.sp,
                        fontWeight = FontWeight.Bold,
                        modifier = Modifier.padding(horizontal = 14.dp, vertical = 6.dp)
                    )
                }

                Surface(
                    shape = CircleShape,
                    color = Color(0xCC1E293B),
                    modifier = Modifier
                        .size(38.dp)
                        .clickable { triggerBurn() }
                ) {
                    Box(contentAlignment = Alignment.Center) {
                        Text(text = "✕", color = Color.White, fontSize = 16.sp, fontWeight = FontWeight.Bold)
                    }
                }
            }

            // Center: in-memory Bitmap (no save/copy/share actions)
            if (decodedBitmap != null && !decodedBitmap.isRecycled) {
                Image(
                    bitmap = decodedBitmap.asImageBitmap(),
                    contentDescription = null,
                    contentScale = ContentScale.Fit,
                    modifier = Modifier
                        .fillMaxSize()
                        .padding(vertical = 56.dp)
                )
            } else {
                Text(
                    text = stringResource(R.string.burn_already_burned),
                    color = Color(0xFF94A3B8),
                    modifier = Modifier.align(Alignment.Center)
                )
            }

            // Footer hint
            Text(
                text = stringResource(R.string.burn_viewer_hint),
                color = Color(0xFF94A3B8),
                fontSize = 11.sp,
                modifier = Modifier
                    .align(Alignment.BottomCenter)
                    .padding(bottom = 8.dp)
            )
        }
    }
}
