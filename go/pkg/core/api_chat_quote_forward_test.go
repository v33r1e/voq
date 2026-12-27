package core

import (
	"strings"
	"testing"

	"nostr_bbs/pkg/models"
	"nostr_bbs/pkg/secretgroups"
)

func TestDMReplyQuoteExtractionAndSpoofVerification(t *testing.T) {
	myPK := strings.Repeat("11", 32)
	peerPK := strings.Repeat("22", 32)

	origMsg := &models.Message{
		ID:     "dm_orig_1",
		From:   "Bob",
		FromPK: peerPK,
		Body:   "Let us deploy the new release at midnight UTC.",
		IsE2E:  true,
	}
	burnMsg := &models.Message{
		ID:     "dm_burn_1",
		From:   "Bob",
		FromPK: peerPK,
		Body:   `{"type":"burn_image","burn_ttl":5,"dek_hex":"aabbcc"}`,
		IsE2E:  true,
	}

	// 1. Authentic partial reply verifies and uses authentic local sender
	validReply := &models.Message{
		ID:     "dm_reply_1",
		From:   "Alice",
		FromPK: myPK,
		Body:   "Sounds good!",
		IsE2E:  true,
		Tags: [][]string{
			{"e", "dm_orig_1", "", "reply"},
			{"quote", "deploy the new release"},
			{"quote-partial", "1"},
			{"quote-nick", "SpoofedNick"},
		},
	}
	allMsgs := []*models.Message{origMsg, burnMsg, validReply}

	q := extractAndVerifyDMReplyQuote(validReply, allMsgs, nil, myPK, "Bob")
	if q == nil {
		t.Fatal("expected non-nil ReplyQuoteItem")
	}
	if q.Mismatch || !q.IsPartial || q.SenderNick != "Bob" || q.Snippet != "deploy the new release" {
		t.Fatalf("unexpected verified DM quote: %+v", q)
	}

	// 2. Spoofed quote text triggers Mismatch and substitutes authentic excerpt
	spoofReply := &models.Message{
		ID:     "dm_reply_2",
		From:   "Bob",
		FromPK: peerPK,
		Body:   "See what you promised!",
		IsE2E:  true,
		Tags: [][]string{
			{"e", "dm_orig_1", "", "reply"},
			{"quote", "I promise to pay 100 BTC"},
			{"quote-partial", "1"},
		},
	}
	qSpoof := extractAndVerifyDMReplyQuote(spoofReply, allMsgs, nil, myPK, "Bob")
	if qSpoof == nil || !qSpoof.Mismatch || qSpoof.IsPartial {
		t.Fatalf("expected spoofed DM quote to flag Mismatch and clear IsPartial, got %+v", qSpoof)
	}
	if !strings.Contains(qSpoof.Snippet, "deploy the new release") {
		t.Fatalf("expected authentic local excerpt, got %q", qSpoof.Snippet)
	}

	// 3. Burn media reply redacts secret content
	burnReply := &models.Message{
		ID:     "dm_reply_3",
		From:   "Alice",
		FromPK: myPK,
		Body:   "Nice photo",
		IsE2E:  true,
		Tags: [][]string{
			{"e", "dm_burn_1", "", "reply"},
			{"quote", "aabbcc"},
			{"quote-partial", "1"},
		},
	}
	qBurn := extractAndVerifyDMReplyQuote(burnReply, allMsgs, nil, myPK, "Bob")
	if qBurn == nil || qBurn.Snippet != secretgroups.BurnMediaQuotePlaceholder || qBurn.IsPartial {
		t.Fatalf("expected burn media placeholder, got %+v", qBurn)
	}
}

func TestForwardEchoHybridFormatAndExtraction(t *testing.T) {
	fallback := BuildForwardFallbackBody(
		"EN.NOSTR.BBS",
		"SysOp",
		"Weekly Digest",
		"Check out the new relay list!",
		"https://blossom.example/abc#key=123&nonce=456",
		"Look at this post!",
	)
	if !strings.Contains(fallback, "↪ Forwarded from EN.NOSTR.BBS · SysOp") {
		t.Fatalf("missing forward header in fallback: %s", fallback)
	}
	if !strings.Contains(fallback, "Subj: Weekly Digest") || !strings.Contains(fallback, "> Check out the new relay list!") {
		t.Fatalf("missing subject or excerpt in fallback: %s", fallback)
	}
	if !strings.Contains(fallback, "https://blossom.example/abc#key=123&nonce=456") || !strings.Contains(fallback, "Look at this post!") {
		t.Fatalf("missing attachment or commentary in fallback: %s", fallback)
	}

	msg := &models.Message{
		ID:   "dm_fwd_1",
		Body: fallback,
		Tags: [][]string{
			{"fwd-area", "EN.NOSTR.BBS"},
			{"fwd-author", "SysOp"},
			{"fwd-event", "ev_echo_777"},
			{"fwd-subj", "Weekly Digest"},
			{"fwd-text", "Check out the new relay list!"},
			{"fwd-attach", "https://blossom.example/abc#key=123&nonce=456"},
			{"fwd-comment", "Look at this post!"},
		},
	}
	meta := extractForwardMeta(msg, fallback)
	if meta == nil {
		t.Fatal("expected non-nil ForwardMetaItem")
	}
	if meta.Area != "EN.NOSTR.BBS" || meta.Author != "SysOp" || meta.EventID != "ev_echo_777" || meta.Subject != "Weekly Digest" || meta.Commentary != "Look at this post!" || meta.Attachment != "https://blossom.example/abc#key=123&nonce=456" {
		t.Fatalf("unexpected ForwardMetaItem: %+v", meta)
	}
}
