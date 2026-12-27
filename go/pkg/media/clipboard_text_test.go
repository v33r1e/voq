package media

import (
	"os"
	"strings"
	"testing"
)

func TestWithUTF8Locale(t *testing.T) {
	in := []string{
		"PATH=/usr/bin:/bin",
		"LC_ALL=C",
		"LC_CTYPE=POSIX",
		"LANG=C",
		"HOME=/Users/test",
	}
	got := withUTF8Locale(in)

	var hasPath, hasHome, hasLCType, hasLang bool
	for _, kv := range got {
		switch {
		case kv == "PATH=/usr/bin:/bin":
			hasPath = true
		case kv == "HOME=/Users/test":
			hasHome = true
		case kv == "LC_CTYPE=UTF-8":
			hasLCType = true
		case kv == "LANG=en_US.UTF-8":
			hasLang = true
		case strings.HasPrefix(kv, "LC_ALL="):
			t.Fatalf("LC_ALL should have been stripped, got %q", kv)
		case strings.HasPrefix(kv, "LC_CTYPE="):
			t.Fatalf("unexpected LC_CTYPE entry: %q", kv)
		case strings.HasPrefix(kv, "LANG="):
			t.Fatalf("unexpected LANG entry: %q", kv)
		}
	}
	if !hasPath || !hasHome || !hasLCType || !hasLang {
		t.Fatalf("missing expected env vars in %v", got)
	}
}

func TestClipboardTextRoundTrip(t *testing.T) {
	if os.Getenv("VOQ_TEST_LIVE_CLIPBOARD") != "1" {
		t.Skip("set VOQ_TEST_LIVE_CLIPBOARD=1 to run live OS clipboard round-trip test")
	}

	prev, prevErr := ReadSystemClipboardText()
	if prevErr == nil {
		defer func() { _ = WriteSystemClipboardText(prev) }()
	}

	samples := []string{
		"Rule 0. Multi-line text sample.\nRule 1. Unicode café & emoji 🚀🔥!",
		`Quotes "double" 'single' $VAR; echo ok`,
	}
	for _, want := range samples {
		if err := WriteSystemClipboardText(want); err != nil {
			t.Fatalf("WriteSystemClipboardText(%q) failed: %v", want, err)
		}
		got, err := ReadSystemClipboardText()
		if err != nil {
			t.Fatalf("ReadSystemClipboardText() failed: %v", err)
		}
		if got != want {
			t.Fatalf("clipboard round-trip mismatch:\nwant: %q\ngot:  %q", want, got)
		}
	}
}
