package core

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"nostr_bbs/pkg/client"
	"nostr_bbs/pkg/models"
	"nostr_bbs/pkg/secretgroups"
)

// NewEngineWithClient wraps an existing NostrClient in a lightweight Engine facade.
func NewEngineWithClient(c *client.NostrClient) *Engine {
	return &Engine{client: c}
}

// ExtractAndVerifyDMReplyQuote is an exported wrapper for GUI/mobile callers building ChatMessageItem DTOs.
func ExtractAndVerifyDMReplyQuote(m *models.Message, allMsgs []*models.Message, c *client.NostrClient, myPKHex, peerNick string) *ReplyQuoteItem {
	return extractAndVerifyDMReplyQuote(m, allMsgs, c, myPKHex, peerNick)
}

// ExtractForwardMeta is an exported wrapper for GUI/mobile callers building ChatMessageItem DTOs.
func ExtractForwardMeta(m *models.Message, cleanedBody string) *ForwardMetaItem {
	return extractForwardMeta(m, cleanedBody)
}

// extractAndVerifyDMReplyQuote extracts reply quote tags from a DM message and verifies them
// against locally available conversation messages to defend against Quote Spoofing.
func extractAndVerifyDMReplyQuote(m *models.Message, allMsgs []*models.Message, c *client.NostrClient, myPKHex, peerNick string) *ReplyQuoteItem {
	if m == nil || len(m.Tags) == 0 {
		return nil
	}
	var replyID, snippet, nick string
	isPartial := false
	for _, t := range m.Tags {
		if len(t) < 2 {
			continue
		}
		switch t[0] {
		case "e":
			if len(t) >= 4 && strings.EqualFold(t[3], "reply") && strings.TrimSpace(t[1]) != "" {
				replyID = strings.TrimSpace(t[1])
			}
		case "quote":
			snippet = t[1]
		case "quote-partial":
			isPartial = t[1] == "1" || strings.EqualFold(t[1], "true")
		case "quote-nick":
			nick = t[1]
		}
	}
	if replyID == "" && strings.TrimSpace(snippet) == "" {
		return nil
	}

	sanitizedSnippet := secretgroups.SanitizeReplySnippet(snippet)
	if secretgroups.IsBurnMediaText(sanitizedSnippet) {
		sanitizedSnippet = secretgroups.BurnMediaQuotePlaceholder
		isPartial = false
	}
	sanitizedNick := secretgroups.SanitizeReplySnippet(nick)

	var orig *models.Message
	if replyID != "" {
		for _, cand := range allMsgs {
			if cand != nil && cand.ID == replyID {
				orig = cand
				break
			}
		}
	}

	if orig == nil {
		return &ReplyQuoteItem{
			MessageID:  replyID,
			SenderNick: sanitizedNick,
			Snippet:    sanitizedSnippet,
			IsPartial:  isPartial,
		}
	}

	// Resolve authentic local sender display name.
	authNick := sanitizedNick
	if strings.EqualFold(orig.FromPK, myPKHex) || (myPKHex != "" && c != nil && strings.EqualFold(orig.From, c.Nickname)) {
		authNick = "You"
	} else if peerNick != "" {
		authNick = peerNick
	} else if orig.From != "" {
		authNick = secretgroups.SanitizeReplySnippet(orig.From)
	}

	origBody := cleanP2PBody(orig.Body)
	if secretgroups.IsBurnMediaText(origBody) || secretgroups.IsBurnMediaText(orig.Body) {
		return &ReplyQuoteItem{
			MessageID:  replyID,
			SenderNick: authNick,
			Snippet:    secretgroups.BurnMediaQuotePlaceholder,
			IsPartial:  false,
			Mismatch:   false,
		}
	}

	authExcerpt := secretgroups.SanitizeReplySnippet(origBody)
	if sanitizedSnippet == "" {
		return &ReplyQuoteItem{
			MessageID:  replyID,
			SenderNick: authNick,
			Snippet:    authExcerpt,
			IsPartial:  false,
			Mismatch:   false,
		}
	}

	probe := strings.TrimSuffix(strings.TrimSuffix(sanitizedSnippet, "…"), "...")
	normOrig := strings.ToLower(secretgroups.SanitizeReplySnippet(origBody))
	normProbe := strings.ToLower(secretgroups.SanitizeReplySnippet(probe))
	if normProbe != "" && strings.Contains(normOrig, normProbe) {
		return &ReplyQuoteItem{
			MessageID:  replyID,
			SenderNick: authNick,
			Snippet:    sanitizedSnippet,
			IsPartial:  isPartial,
			Mismatch:   false,
		}
	}

	// Quote spoofing detected: replace with authentic local excerpt and flag Mismatch.
	return &ReplyQuoteItem{
		MessageID:  replyID,
		SenderNick: authNick,
		Snippet:    authExcerpt,
		IsPartial:  false,
		Mismatch:   true,
	}
}

// extractForwardMeta parses Echo-to-DM forward tags from a DM message.
func extractForwardMeta(m *models.Message, cleanedBody string) *ForwardMetaItem {
	if m == nil || len(m.Tags) == 0 {
		return nil
	}
	var area, author, eventID, subj, excerpt, attach, comment string
	hasCommentTag := false
	for _, t := range m.Tags {
		if len(t) < 2 {
			continue
		}
		switch t[0] {
		case "fwd-area":
			area = secretgroups.SanitizeReplySnippet(t[1])
		case "fwd-author":
			author = secretgroups.SanitizeReplySnippet(t[1])
		case "fwd-event":
			eventID = strings.TrimSpace(t[1])
		case "fwd-subj":
			subj = secretgroups.SanitizeReplySnippet(t[1])
		case "fwd-text":
			excerpt = secretgroups.SanitizeReplySnippet(t[1])
		case "fwd-attach":
			attach = strings.TrimSpace(t[1])
		case "fwd-comment":
			comment = t[1]
			hasCommentTag = true
		}
	}
	if area == "" && eventID == "" {
		return nil
	}
	if !hasCommentTag {
		comment = cleanedBody
	}
	return &ForwardMetaItem{
		Area:       area,
		Author:     author,
		EventID:    eventID,
		Subject:    subj,
		Excerpt:    excerpt,
		Attachment: attach,
		Commentary: strings.TrimSpace(comment),
	}
}

// SendChatMessageWithReply sends a 1-on-1 E2E DM (or group post) with optional reply-quote metadata.
func (e *Engine) SendChatMessageWithReply(chatType, target, text, attachPath, replyToID, replyNick, replySnippet string, replyPartial bool) error {
	if strings.TrimSpace(replyToID) == "" && strings.TrimSpace(replySnippet) == "" {
		return e.SendChatMessage(chatType, target, text, attachPath)
	}

	e.mu.RLock()
	c := e.client
	e.mu.RUnlock()
	if c == nil {
		return errors.New("client not connected")
	}

	cleanText := strings.TrimSpace(text)
	if cleanText == "" && attachPath == "" {
		return errors.New("message text cannot be empty")
	}

	if !strings.EqualFold(chatType, "e2e") && !strings.EqualFold(chatType, "p2p") {
		return e.SendChatMessage(chatType, target, text, attachPath)
	}

	targetPK := e.resolveChatTargetPK(c, strings.TrimSpace(target))
	if targetPK == "" {
		return fmt.Errorf("contact '%s' not found", target)
	}

	cleanSnippet := secretgroups.SanitizeReplySnippet(replySnippet)
	if secretgroups.IsBurnMediaText(cleanSnippet) {
		cleanSnippet = secretgroups.BurnMediaQuotePlaceholder
		replyPartial = false
	}
	cleanNick := secretgroups.SanitizeReplySnippet(replyNick)

	var extraTags [][]string
	cleanReplyID := strings.TrimSpace(replyToID)
	if cleanReplyID != "" {
		extraTags = append(extraTags, []string{"e", cleanReplyID, "", "reply"})
	}
	if cleanSnippet != "" {
		extraTags = append(extraTags, []string{"quote", cleanSnippet})
	}
	if replyPartial && cleanSnippet != "" {
		extraTags = append(extraTags, []string{"quote-partial", "1"})
	}
	if cleanNick != "" {
		extraTags = append(extraTags, []string{"quote-nick", cleanNick})
	}

	ok, msg := c.PostMessageWithOptions(targetPK, "Direct Message (E2E)", cleanText, true, cleanReplyID, attachPath, extraTags)
	if !ok {
		return errors.New(msg)
	}
	c.RefreshAreaMessages()
	c.MarkSnapshotDirty()
	return nil
}

// BuildForwardFallbackBody builds a readable plain-text fallback body for legacy clients and TUI.
func BuildForwardFallbackBody(area, author, subject, excerpt, attachRef, commentary string) string {
	var b strings.Builder
	b.WriteString("↪ Forwarded from ")
	b.WriteString(strings.TrimSpace(area))
	if strings.TrimSpace(author) != "" {
		b.WriteString(" · ")
		b.WriteString(strings.TrimSpace(author))
	}
	b.WriteString("\n")
	if strings.TrimSpace(subject) != "" {
		b.WriteString("Subj: ")
		b.WriteString(strings.TrimSpace(subject))
		b.WriteString("\n")
	}
	if strings.TrimSpace(excerpt) != "" {
		b.WriteString("> ")
		b.WriteString(strings.TrimSpace(excerpt))
		b.WriteString("\n")
	}
	if strings.TrimSpace(attachRef) != "" && (strings.HasPrefix(attachRef, "http://") || strings.HasPrefix(attachRef, "https://")) {
		b.WriteString(strings.TrimSpace(attachRef))
		b.WriteString("\n")
	}
	if strings.TrimSpace(commentary) != "" {
		b.WriteString("\n")
		b.WriteString(strings.TrimSpace(commentary))
	}
	return strings.TrimSpace(b.String())
}

// ForwardEchoMessageToDM forwards an echo conference post into a 1-on-1 E2E DM with optional commentary.
func (e *Engine) ForwardEchoMessageToDM(target, area, eventID, author, subject, originalBody, commentary, attachRef string) error {
	e.mu.RLock()
	c := e.client
	e.mu.RUnlock()
	if c == nil {
		return errors.New("client not connected")
	}

	targetPK := e.resolveChatTargetPK(c, strings.TrimSpace(target))
	if targetPK == "" {
		return fmt.Errorf("contact '%s' not found", target)
	}

	cleanArea := secretgroups.SanitizeReplySnippet(area)
	cleanAuthor := secretgroups.SanitizeReplySnippet(author)
	cleanSubj := secretgroups.SanitizeReplySnippet(subject)
	cleanExcerpt := secretgroups.SanitizeReplySnippet(originalBody)
	cleanEventID := strings.TrimSpace(eventID)
	cleanComment := strings.TrimSpace(commentary)
	cleanAttach := strings.TrimSpace(attachRef)

	extraTags := [][]string{
		{"fwd-area", cleanArea},
		{"fwd-author", cleanAuthor},
		{"fwd-event", cleanEventID},
		{"fwd-text", cleanExcerpt},
		{"fwd-comment", cleanComment},
	}
	if cleanSubj != "" {
		extraTags = append(extraTags, []string{"fwd-subj", cleanSubj})
	}
	localAttachPath := ""
	if cleanAttach != "" {
		if strings.HasPrefix(cleanAttach, "http://") || strings.HasPrefix(cleanAttach, "https://") {
			extraTags = append(extraTags, []string{"fwd-attach", cleanAttach})
		} else if !strings.HasPrefix(cleanAttach, "data:") {
			if safePath := resolveSafeForwardLocalAttachment(c, cleanAttach); safePath != "" {
				localAttachPath = safePath
			}
		}
	}

	fallbackBody := BuildForwardFallbackBody(cleanArea, cleanAuthor, cleanSubj, cleanExcerpt, cleanAttach, cleanComment)
	ok, msg := c.PostMessageWithOptions(targetPK, "Direct Message (E2E)", fallbackBody, true, "", localAttachPath, extraTags)
	if !ok {
		return errors.New(msg)
	}
	c.RefreshAreaMessages()
	c.MarkSnapshotDirty()
	return nil
}

// resolveSafeForwardLocalAttachment ensures a forwarded local file path resides strictly inside
// the client's own downloads/attachments directory or the private clipboard staging directory,
// preventing arbitrary local file exfiltration via untrusted attachRef inputs.
func resolveSafeForwardLocalAttachment(c *client.NostrClient, rawPath string) string {
	clean := filepath.Clean(strings.TrimSpace(rawPath))
	if clean == "" || clean == "." {
		return ""
	}
	resolved, err := filepath.EvalSymlinks(clean)
	if err != nil {
		return ""
	}
	fi, err := os.Stat(resolved)
	if err != nil || fi.IsDir() {
		return ""
	}
	allowedRoots := append([]string{
		filepath.Join(os.TempDir(), "voq_staged_img"),
	}, GetAllowedDownloadRoots()...)
	for _, root := range allowedRoots {
		realRoot, rErr := filepath.EvalSymlinks(root)
		if rErr != nil {
			realRoot = filepath.Clean(root)
		}
		if strings.HasPrefix(resolved, realRoot+string(filepath.Separator)) {
			return resolved
		}
	}
	return ""
}

