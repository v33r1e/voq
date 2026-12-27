package tui

import (
	"testing"
)

func TestTuiPromptLine_EnterAndEsc(t *testing.T) {
	ch := make(chan KeyEvent, 8)
	ch <- KeyEvent{Type: KeyRune, Rune: 'a'}
	ch <- KeyEvent{Type: KeyRune, Rune: 'b'}
	ch <- KeyEvent{Type: KeyBackspace}
	ch <- KeyEvent{Type: KeyRune, Rune: 'c'}
	ch <- KeyEvent{Type: KeyEnter}
	got := tuiPromptLine(ch, "Test", "Input:")
	if got != "ac" {
		t.Fatalf("expected 'ac', got %q", got)
	}

	chEsc := make(chan KeyEvent, 2)
	chEsc <- KeyEvent{Type: KeyRune, Rune: 'x'}
	chEsc <- KeyEvent{Type: KeyEsc}
	if gotEsc := tuiPromptLine(chEsc, "Test", "Input:"); gotEsc != "" {
		t.Fatalf("expected empty string on Esc, got %q", gotEsc)
	}
}
