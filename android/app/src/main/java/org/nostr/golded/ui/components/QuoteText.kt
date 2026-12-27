package org.nostr.golded.ui.components

import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.height
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.ui.Modifier
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import org.nostr.golded.theme.*

@Composable
fun QuoteText(
    body: String,
    modifier: Modifier = Modifier,
    onUrlClick: ((String) -> Unit)? = null
) {
    val lines = body.split("\n")

    Column(modifier = modifier) {
        lines.forEach { line ->
            val trimmed = line.trimStart()
            val quoteLevel = getQuoteLevel(trimmed)
            when {
                quoteLevel >= 4 -> {
                    LinkifyText(
                        text = line,
                        fontSize = 14.sp,
                        fontFamily = FontFamily.Monospace,
                        color = QuoteLevel4,
                        linkColor = GoldPrimary,
                        onUrlClick = onUrlClick
                    )
                }
                quoteLevel == 3 -> {
                    LinkifyText(
                        text = line,
                        fontSize = 14.sp,
                        fontFamily = FontFamily.Monospace,
                        color = QuoteLevel3,
                        linkColor = GoldPrimary,
                        onUrlClick = onUrlClick
                    )
                }
                quoteLevel == 2 -> {
                    LinkifyText(
                        text = line,
                        fontSize = 14.sp,
                        fontFamily = FontFamily.Monospace,
                        color = QuoteLevel2,
                        linkColor = GoldPrimary,
                        onUrlClick = onUrlClick
                    )
                }
                quoteLevel == 1 -> {
                    LinkifyText(
                        text = line,
                        fontSize = 14.sp,
                        fontFamily = FontFamily.Monospace,
                        color = QuoteLevel1,
                        linkColor = GoldPrimary,
                        onUrlClick = onUrlClick
                    )
                }
                trimmed.startsWith("---") || trimmed.startsWith("===") -> {
                    LinkifyText(
                        text = line,
                        fontSize = 12.sp,
                        fontFamily = FontFamily.Monospace,
                        color = TextMuted,
                        linkColor = QuoteCyan,
                        onUrlClick = onUrlClick
                    )
                }
                else -> {
                    LinkifyText(
                        text = line,
                        fontSize = 14.sp,
                        fontFamily = FontFamily.Monospace,
                        color = TextPrimary,
                        linkColor = QuoteCyan,
                        onUrlClick = onUrlClick
                    )
                }
            }
            Spacer(modifier = Modifier.height(2.dp))
        }
    }
}

private val fidonetInitialRegex = Regex("^([A-Za-z\u0410-\u042F\u0430-\u044F0-9]{1,4})(>{1,4})")

private fun getQuoteLevel(trimmed: String): Int {
    if (trimmed.startsWith(">>>>")) return 4
    if (trimmed.startsWith(">>>")) return 3
    if (trimmed.startsWith(">>")) return 2
    if (trimmed.startsWith(">")) return 1
    val match = fidonetInitialRegex.find(trimmed)
    if (match != null) {
        return match.groupValues[2].length
    }
    return 0
}
