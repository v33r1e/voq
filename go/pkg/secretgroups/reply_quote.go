package secretgroups

import (
	"strings"
	"unicode"
)

const (
	// MaxReplyQuoteSnippetRunes caps quoted reply snippets to prevent UI abuse / DoS.
	MaxReplyQuoteSnippetRunes = 240
	// BurnMediaQuotePlaceholder replaces secret content when quoting burn-after-unblur media.
	BurnMediaQuotePlaceholder = "🔥 Burn-after-unblur media"
)

// isBidiOrUnsafeControl reports whether r is a Unicode bidi override or unsafe control character.
func isBidiOrUnsafeControl(r rune) bool {
	if (r >= 0x202A && r <= 0x202E) || (r >= 0x2066 && r <= 0x2069) {
		return true
	}
	if r == 0x200E || r == 0x200F || r == 0x061C {
		return true
	}
	if r < 0x20 || r == 0x7F {
		return r != '\n' && r != '\r' && r != '\t'
	}
	return false
}

// SanitizeReplySnippet strips bidi overrides and control chars, collapses whitespace, and caps to 240 runes.
func SanitizeReplySnippet(raw string) string {
	if raw == "" {
		return ""
	}
	var b strings.Builder
	b.Grow(len(raw))
	prevSpace := false
	for _, r := range raw {
		if isBidiOrUnsafeControl(r) {
			continue
		}
		if r == '\n' || r == '\r' || r == '\t' || unicode.IsSpace(r) {
			if !prevSpace {
				b.WriteByte(' ')
				prevSpace = true
			}
			continue
		}
		b.WriteRune(r)
		prevSpace = false
	}
	cleaned := strings.TrimSpace(b.String())
	runes := []rune(cleaned)
	if len(runes) > MaxReplyQuoteSnippetRunes {
		return strings.TrimSpace(string(runes[:MaxReplyQuoteSnippetRunes-1])) + "…"
	}
	return cleaned
}

// IsBurnMediaText detects burn-after-unblur media payload markers so quotes never leak secret content.
func IsBurnMediaText(text string) bool {
	lower := strings.ToLower(strings.TrimSpace(text))
	if lower == "" {
		return false
	}
	return strings.Contains(lower, `"type":"burn_image"`) ||
		strings.Contains(lower, `"burn_after_unblur"`) ||
		strings.Contains(lower, `"burn_ttl"`) ||
		strings.Contains(lower, `"burn_image"`)
}

// SanitizeReplyQuote returns a sanitized copy of q safe for wire serialization (no SenderPK/npub, no Mismatch).
func SanitizeReplyQuote(q *ReplyQuote) *ReplyQuote {
	if q == nil {
		return nil
	}
	mid := strings.TrimSpace(q.MessageID)
	if mid == "" {
		return nil
	}
	nick := SanitizeReplySnippet(q.SenderNick)
	if len([]rune(nick)) > 64 {
		nick = string([]rune(nick)[:64])
	}
	snippet := SanitizeReplySnippet(q.Snippet)
	if IsBurnMediaText(snippet) {
		snippet = BurnMediaQuotePlaceholder
	}
	return &ReplyQuote{
		MessageID:  mid,
		SenderNick: nick,
		Snippet:    snippet,
		IsPartial:  q.IsPartial && snippet != BurnMediaQuotePlaceholder,
	}
}

func normalizeForSubstringMatch(s string) string {
	return strings.ToLower(SanitizeReplySnippet(s))
}

// VerifyReplyQuoteAgainstLocal verifies an incoming or outgoing ReplyQuote against locally stored
// group messages to defend against Quote Spoofing and preserve authentic author nicknames.
func VerifyReplyQuoteAgainstLocal(q *ReplyQuote, messages []*GroupMessage) *ReplyQuote {
	clean := SanitizeReplyQuote(q)
	if clean == nil {
		return nil
	}
	var orig *GroupMessage
	for _, m := range messages {
		if m != nil && m.ID == clean.MessageID {
			orig = m
			break
		}
	}
	if orig == nil {
		return clean
	}

	// Always use the authentic local sender nickname (never exposing SenderPK/npub).
	if authNick := SanitizeReplySnippet(orig.SenderNick); authNick != "" {
		clean.SenderNick = authNick
	}

	if IsBurnMediaText(orig.Text) {
		clean.Snippet = BurnMediaQuotePlaceholder
		clean.IsPartial = false
		clean.Mismatch = false
		return clean
	}

	authText := SanitizeReplySnippet(orig.Text)
	if authText == "" && orig.Attachment != nil {
		authText = SanitizeReplySnippet(orig.Attachment.FileName)
	}

	if clean.Snippet == "" {
		clean.Snippet = authText
		clean.IsPartial = false
		clean.Mismatch = false
		return clean
	}

	// Strip trailing ellipsis when checking truncated full-message snippets.
	probe := strings.TrimSuffix(clean.Snippet, "…")
	probe = strings.TrimSuffix(probe, "...")
	normOrig := normalizeForSubstringMatch(orig.Text)
	normProbe := normalizeForSubstringMatch(probe)
	if normOrig == "" && orig.Attachment != nil {
		normOrig = normalizeForSubstringMatch(orig.Attachment.FileName)
	}

	if normProbe != "" && strings.Contains(normOrig, normProbe) {
		clean.Mismatch = false
		return clean
	}

	// Quote spoofing detected: replace forged snippet with authentic local excerpt and mark mismatch.
	clean.Snippet = authText
	clean.IsPartial = false
	clean.Mismatch = true
	return clean
}
