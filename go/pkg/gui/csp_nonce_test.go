//go:build cgo && !nogui

package gui

import (
	"fmt"
	"strings"
	"testing"
)

func TestBuildInlinedWebHTMLUsesCSPNonceWithoutUnsafeInline(t *testing.T) {
	html1, nonce1, err := buildInlinedWebHTML("")
	if err != nil {
		t.Fatalf("buildInlinedWebHTML: %v", err)
	}
	html2, nonce2, err := buildInlinedWebHTML("ru")
	if err != nil {
		t.Fatalf("buildInlinedWebHTML(ru): %v", err)
	}
	if nonce1 == "" || nonce2 == "" || nonce1 == nonce2 {
		t.Fatalf("expected distinct non-empty nonces, got %q and %q", nonce1, nonce2)
	}
	if strings.Contains(html1, "script-src 'self' 'unsafe-inline'") {
		t.Fatalf("script-src must not contain 'unsafe-inline' after nonce injection")
	}
	expectedDirective := fmt.Sprintf("script-src 'self' 'nonce-%s'", nonce1)
	if !strings.Contains(html1, expectedDirective) {
		t.Fatalf("expected CSP directive %q in inlined HTML", expectedDirective)
	}
	expectedAttr := fmt.Sprintf(`<script nonce=%q>`, nonce1)
	if got := strings.Count(html1, expectedAttr); got != 6 {
		t.Fatalf("expected 6 nonced <script> tags, got %d", got)
	}
	if strings.Contains(html1, `<script src=`) {
		t.Fatalf("expected all local <script src=...> tags to be inlined with CSP nonces")
	}
	if !strings.Contains(html1, "media-src 'self' blob: data: http://127.0.0.1:* http://localhost:*;") {
		t.Fatalf("expected CSP media-src to allow loopback HTTP range streaming")
	}
	expectedAttr2 := fmt.Sprintf(`<script nonce=%q>`, nonce2)
	if got := strings.Count(html2, expectedAttr2); got != 7 {
		t.Fatalf("expected 7 nonced <script> tags when forceLang is set, got %d", got)
	}
}
