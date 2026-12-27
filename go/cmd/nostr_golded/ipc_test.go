package main

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func TestExtractDeepLinkArg(t *testing.T) {
	if got := extractDeepLinkArg([]string{"voq://echo/RU.VOQ.GENERAL"}); got != "voq://echo/RU.VOQ.GENERAL" {
		t.Fatalf("expected voq:// arg, got %q", got)
	}
	if got := extractDeepLinkArg([]string{"foo", "https://voq.nsite.lol/#user/npub1abc"}); got != "https://voq.nsite.lol/#user/npub1abc" {
		t.Fatalf("expected https://# arg, got %q", got)
	}
	if got := extractDeepLinkArg([]string{"--unknown", "plain"}); got != "" {
		t.Fatalf("expected empty for non-deeplink args, got %q", got)
	}
}

func TestUnixDeepLinkIPCForwardingAndStaleRecovery(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix socket test")
	}
	dir := t.TempDir()
	// Create a stale socket file to verify recovery
	stalePath := filepath.Join(dir, "ipc.sock")
	if err := os.WriteFile(stalePath, []byte("stale"), 0600); err != nil {
		t.Fatalf("failed creating stale socket file: %v", err)
	}

	gotCh := make(chan string, 1)
	stop := startDeepLinkIPCListener(dir, func(uri string) {
		gotCh <- uri
	})
	defer stop()

	want := "voq://post/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa?area=RU.VOQ.GENERAL"
	if !tryForwardDeepLinkToRunningInstance(dir, want) {
		t.Fatal("expected tryForwardDeepLinkToRunningInstance to succeed")
	}

	select {
	case got := <-gotCh:
		if got != want {
			t.Fatalf("expected %q, got %q", want, got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for IPC deep link")
	}
}
