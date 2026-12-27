package secretgroups

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"strings"
	"testing"
)

func computeLegacyV1081Digest(env *EncryptedGroupEnvelope, generation int, step uint32) []byte {
	h := sha256.New()
	writeLenPrefixedStr(h, GroupEnvelopeSigDomain)
	writeLenPrefixedStr(h, strings.TrimSpace(env.GroupID))
	var numBuf [8]byte
	binary.BigEndian.PutUint64(numBuf[:], uint64(generation))
	_, _ = h.Write(numBuf[:])
	var stepBuf [4]byte
	binary.BigEndian.PutUint32(stepBuf[:], step)
	_, _ = h.Write(stepBuf[:])
	writeLenPrefixedStr(h, strings.ToLower(strings.TrimSpace(env.SenderPK)))
	writeLenPrefixedStr(h, env.Type)
	binary.BigEndian.PutUint64(numBuf[:], uint64(env.Timestamp))
	_, _ = h.Write(numBuf[:])
	binary.BigEndian.PutUint64(numBuf[:], env.Seq)
	_, _ = h.Write(numBuf[:])
	writeLenPrefixedStr(h, env.Content)
	_, _ = h.Write([]byte{0})
	return h.Sum(nil)
}

func TestSecretGroups_ReplyQuote_SigCompatibilityAndTamperDetection(t *testing.T) {
	alicePriv, alicePub := genTestKeypair(t)

	// 1. Non-reply envelope digest MUST be byte-identical to v1.0.81
	plainEnv := &EncryptedGroupEnvelope{
		Version:    1,
		GroupID:    "grp_reply_compat",
		SenderPK:   alicePub,
		SenderNick: "Alice",
		Seq:        10,
		Timestamp:  1797289100,
		Type:       "text",
		Content:    "regular message",
	}
	gotDigest := ComputeGroupEnvelopeSigDigest(plainEnv, 2, 5)
	legacyDigest := computeLegacyV1081Digest(plainEnv, 2, 5)
	if !bytes.Equal(gotDigest, legacyDigest) {
		t.Fatalf("expected byte-identical digest when ReplyTo == nil")
	}

	// omitempty JSON omits reply_to when nil
	rawPlain, err := json.Marshal(plainEnv)
	if err != nil {
		t.Fatalf("json.Marshal(plainEnv): %v", err)
	}
	if strings.Contains(string(rawPlain), "reply_to") {
		t.Fatalf("expected reply_to to be omitted when nil, got: %s", string(rawPlain))
	}

	// 2. Reply envelope signs and verifies ReplyTo fields
	replyEnv := &EncryptedGroupEnvelope{
		Version:    1,
		GroupID:    "grp_reply_compat",
		SenderPK:   alicePub,
		SenderNick: "Alice",
		Seq:        11,
		Timestamp:  1797289110,
		Type:       "text",
		Content:    "my reply",
		ReplyTo: &ReplyQuote{
			MessageID:  "orig_msg_123",
			SenderNick: "Bob",
			Snippet:    "highlighted fragment",
			IsPartial:  true,
		},
	}
	if err := SignGroupEnvelope(replyEnv, 2, 6, alicePriv); err != nil {
		t.Fatalf("SignGroupEnvelope with ReplyTo failed: %v", err)
	}
	if !VerifyGroupEnvelopeSig(replyEnv, 2, 6) {
		t.Fatal("expected valid signed reply envelope to verify")
	}

	// 3. Tampering with any ReplyTo field MUST fail verification
	tamperCases := []struct {
		name   string
		mutate func(q *ReplyQuote)
	}{
		{"MessageID", func(q *ReplyQuote) { q.MessageID = "other_msg_999" }},
		{"SenderNick", func(q *ReplyQuote) { q.SenderNick = "Mallory" }},
		{"Snippet", func(q *ReplyQuote) { q.Snippet = "forged quote text" }},
		{"IsPartial", func(q *ReplyQuote) { q.IsPartial = false }},
	}
	for _, tc := range tamperCases {
		tampered := *replyEnv
		qCopy := *replyEnv.ReplyTo
		tc.mutate(&qCopy)
		tampered.ReplyTo = &qCopy
		if VerifyGroupEnvelopeSig(&tampered, 2, 6) {
			t.Fatalf("expected tampering ReplyTo.%s to fail signature verification", tc.name)
		}
	}

	// Stripping ReplyTo after signing MUST also fail
	stripped := *replyEnv
	stripped.ReplyTo = nil
	if VerifyGroupEnvelopeSig(&stripped, 2, 6) {
		t.Fatal("expected stripping ReplyTo after signing to fail verification")
	}
}

func TestSecretGroups_ReplyQuote_SanitizationAndSpoofingVerification(t *testing.T) {
	// 1. 240-rune cap + bidi/control stripping
	longRaw := "\u202eHello\x00\n\t" + strings.Repeat("äöüß", 80)
	sanitized := SanitizeReplySnippet(longRaw)
	if strings.ContainsRune(sanitized, '\u202e') || strings.ContainsRune(sanitized, '\x00') {
		t.Fatalf("expected bidi and NUL characters to be stripped, got %q", sanitized)
	}
	if len([]rune(sanitized)) > MaxReplyQuoteSnippetRunes {
		t.Fatalf("expected <= %d runes, got %d", MaxReplyQuoteSnippetRunes, len([]rune(sanitized)))
	}

	localMsgs := []*GroupMessage{
		{
			ID:         "msg_alice_1",
			SenderPK:   strings.Repeat("aa", 32),
			SenderNick: "Alice",
			Text:       "Let's meet tomorrow at 18:00 near the station.",
		},
		{
			ID:         "msg_burn_1",
			SenderPK:   strings.Repeat("bb", 32),
			SenderNick: "Bob",
			Text:       `{"type":"burn_image","burn_ttl":10,"dek_hex":"deadbeef"}`,
		},
	}

	// 2. Authentic partial quote verifies cleanly and overrides spoofed nick
	qValid := VerifyReplyQuoteAgainstLocal(&ReplyQuote{
		MessageID:  "msg_alice_1",
		SenderNick: "FakeNick",
		Snippet:    "tomorrow at 18:00",
		IsPartial:  true,
	}, localMsgs)
	if qValid.Mismatch {
		t.Fatal("expected authentic partial quote to pass verification")
	}
	if qValid.SenderNick != "Alice" {
		t.Fatalf("expected authentic local nick Alice, got %q", qValid.SenderNick)
	}
	if !qValid.IsPartial || qValid.Snippet != "tomorrow at 18:00" {
		t.Fatalf("unexpected verified partial quote: %+v", qValid)
	}

	// 3. Forged quote snippet triggers Mismatch and substitutes authentic local excerpt
	qSpoof := VerifyReplyQuoteAgainstLocal(&ReplyQuote{
		MessageID:  "msg_alice_1",
		SenderNick: "Alice",
		Snippet:    "I agree to transfer 10 BTC",
		IsPartial:  true,
	}, localMsgs)
	if !qSpoof.Mismatch {
		t.Fatal("expected spoofed quote snippet to set Mismatch=true")
	}
	if qSpoof.IsPartial {
		t.Fatal("expected spoofed quote to clear IsPartial")
	}
	if !strings.Contains(qSpoof.Snippet, "meet tomorrow at 18:00") {
		t.Fatalf("expected authentic local excerpt, got %q", qSpoof.Snippet)
	}

	// 4. Reply to burn-after-unblur media redacts secret content
	qBurn := VerifyReplyQuoteAgainstLocal(&ReplyQuote{
		MessageID:  "msg_burn_1",
		SenderNick: "Bob",
		Snippet:    "deadbeef",
		IsPartial:  true,
	}, localMsgs)
	if qBurn.Snippet != BurnMediaQuotePlaceholder || qBurn.IsPartial || qBurn.Mismatch {
		t.Fatalf("expected burn media placeholder redaction, got %+v", qBurn)
	}

	// 5. Serialized ReplyQuote never contains pubkey/npub fields
	b, err := json.Marshal(qValid)
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}
	if strings.Contains(string(b), "pubkey") || strings.Contains(string(b), "sender_pk") || strings.Contains(string(b), strings.Repeat("aa", 32)) {
		t.Fatalf("ReplyQuote leaked sender pubkey: %s", string(b))
	}
}

