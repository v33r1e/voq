package org.nostr.golded.ui.components

import androidx.compose.animation.core.*
import androidx.compose.foundation.Canvas
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.geometry.CornerRadius
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.unit.dp

@Composable
fun AudioEqualizerBars(
    isSpeaking: Boolean,
    level: Int,
    accentColor: Color,
    modifier: Modifier = Modifier,
    barCount: Int = 16
) {
    val infiniteTransition = rememberInfiniteTransition(label = "equalizer")
    val phase by infiniteTransition.animateFloat(
        initialValue = 0f,
        targetValue = 6.28f,
        animationSpec = infiniteRepeatable(
            animation = tween(800, easing = LinearEasing),
            repeatMode = RepeatMode.Restart
        ),
        label = "phase"
    )

    Canvas(
        modifier = modifier
            .fillMaxWidth()
            .height(36.dp)
    ) {
        if (barCount <= 0 || size.width <= 0f || size.height <= 0f) return@Canvas

        val totalWidth = size.width
        val barWidth = (totalWidth / (barCount * 1.6f)).coerceAtLeast(4f)
        val gap = barWidth * 0.6f
        val startX = (totalWidth - (barCount * (barWidth + gap) - gap)) / 2f
        val minBarHeight = minOf(6f, size.height)

        for (i in 0 until barCount) {
            val normalizedIdx = i.toFloat() / barCount
            val sinFactor = kotlin.math.sin(normalizedIdx * 4f + phase) * 0.5f + 0.5f

            val baseHeight = if (isSpeaking) {
                val scale = (level.coerceIn(1, 4) / 4f)
                (size.height * 0.2f) + (size.height * 0.75f * sinFactor * scale)
            } else {
                size.height * 0.12f
            }

            val barHeight = baseHeight.coerceIn(minBarHeight, size.height)
            val x = startX + i * (barWidth + gap)
            val y = (size.height - barHeight) / 2f

            drawRoundRect(
                color = if (isSpeaking) accentColor else accentColor.copy(alpha = 0.3f),
                topLeft = Offset(x, y),
                size = Size(barWidth, barHeight),
                cornerRadius = CornerRadius(barWidth / 2f, barWidth / 2f)
            )
        }
    }
}
