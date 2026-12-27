package org.nostr.golded.theme

import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.darkColorScheme
import androidx.compose.runtime.Composable

private val DarkColorScheme = darkColorScheme(
    primary = GoldPrimary,
    onPrimary = BackgroundDark,
    primaryContainer = SurfaceCard,
    onPrimaryContainer = GoldPrimary,
    secondary = GoldSecondary,
    onSecondary = BackgroundDark,
    background = BackgroundDark,
    onBackground = TextPrimary,
    surface = SurfaceDark,
    onSurface = TextPrimary,
    surfaceVariant = SurfaceCard,
    onSurfaceVariant = TextSecondary,
    outline = SurfaceCardBorder,
    error = TextError,
    onError = BackgroundDark,
    inverseSurface = SurfaceCard,
    inverseOnSurface = TextPrimary,
    inversePrimary = GoldPrimary
)

@Composable
fun NostrGoldEDTheme(content: @Composable () -> Unit) {
    MaterialTheme(
        colorScheme = DarkColorScheme,
        typography = Typography,
        content = content
    )
}
