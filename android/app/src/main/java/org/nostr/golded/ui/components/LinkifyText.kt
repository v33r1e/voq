package org.nostr.golded.ui.components

import androidx.compose.foundation.text.ClickableText
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.remember
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.text.SpanStyle
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.buildAnnotatedString
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextDecoration
import androidx.compose.ui.unit.TextUnit
import androidx.compose.ui.unit.sp
import org.nostr.golded.theme.QuoteCyan
import org.nostr.golded.theme.TextPrimary
import java.util.regex.Pattern

private val URL_PATTERN: Pattern = Pattern.compile(
    "(https?://[^\\s<>\"]+)",
    Pattern.CASE_INSENSITIVE
)

data class UrlMatch(
    val range: IntRange,
    val url: String
)

fun extractUrls(text: String): List<UrlMatch> {
    if (text.isEmpty()) return emptyList()
    val matches = mutableListOf<UrlMatch>()
    val matcher = URL_PATTERN.matcher(text)
    while (matcher.find()) {
        var raw = matcher.group(1) ?: continue
        var start = matcher.start(1)
        var end = matcher.end(1)

        // Strip trailing punctuation
        while (raw.isNotEmpty() && (raw.endsWith(".") || raw.endsWith(",") ||
                    raw.endsWith(";") || raw.endsWith(":") || raw.endsWith("!") ||
                    raw.endsWith("?") || raw.endsWith(")") || raw.endsWith(">") ||
                    raw.endsWith("\"") || raw.endsWith("'"))) {
            raw = raw.dropLast(1)
            end--
        }

        if (raw.isNotBlank()) {
            matches.add(UrlMatch(start until end, raw))
        }
    }
    return matches
}

@Composable
fun LinkifyText(
    text: String,
    modifier: Modifier = Modifier,
    color: Color = TextPrimary,
    linkColor: Color = QuoteCyan,
    fontSize: TextUnit = 14.sp,
    lineHeight: TextUnit = 18.sp,
    fontFamily: FontFamily? = null,
    fontWeight: FontWeight? = null,
    maxLines: Int = Int.MAX_VALUE,
    onUrlClick: ((String) -> Unit)? = null,
    onTextClick: (() -> Unit)? = null
) {
    val urlMatches = remember(text) { extractUrls(text) }

    if (urlMatches.isEmpty()) {
        Text(
            text = text,
            modifier = modifier,
            color = color,
            fontSize = fontSize,
            lineHeight = lineHeight,
            fontFamily = fontFamily,
            fontWeight = fontWeight,
            maxLines = maxLines
        )
        return
    }

    val annotatedString = remember(text, color, linkColor, urlMatches) {
        buildAnnotatedString {
            var lastIndex = 0
            for (match in urlMatches) {
                if (match.range.first > lastIndex) {
                    append(text.substring(lastIndex, match.range.first))
                }
                val start = length
                append(match.url)
                val end = length
                addStyle(
                    style = SpanStyle(
                        color = linkColor,
                        textDecoration = TextDecoration.Underline,
                        fontWeight = FontWeight.Medium
                    ),
                    start = start,
                    end = end
                )
                addStringAnnotation(
                    tag = "URL",
                    annotation = match.url,
                    start = start,
                    end = end
                )
                lastIndex = match.range.last + 1
            }
            if (lastIndex < text.length) {
                append(text.substring(lastIndex))
            }
        }
    }

    ClickableText(
        text = annotatedString,
        modifier = modifier,
        style = TextStyle(
            color = color,
            fontSize = fontSize,
            lineHeight = lineHeight,
            fontFamily = fontFamily ?: FontFamily.Default,
            fontWeight = fontWeight ?: FontWeight.Normal
        ),
        maxLines = maxLines,
        onClick = { offset ->
            val link = annotatedString.getStringAnnotations("URL", offset, offset).firstOrNull()
            if (link != null) {
                onUrlClick?.invoke(link.item)
            } else {
                onTextClick?.invoke()
            }
        }
    )
}
