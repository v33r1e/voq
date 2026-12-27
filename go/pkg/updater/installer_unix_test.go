//go:build !windows

package updater

import (
	"strings"
	"testing"
)

func TestBuildElevatedPOSIXCommand_SpecialPaths(t *testing.T) {
	staged := `/Users/O'Connor/Café/My Folder/$(whoami)/.voq/updates/voq_new`
	target := `/usr/local/bin/voq "beta"`

	t.Run("linux pkexec uses positional parameters with zero interpolation", func(t *testing.T) {
		cmdName, args, hint := buildElevatedPOSIXCommand("linux", staged, target, true, true)
		if cmdName != "pkexec" {
			t.Fatalf("cmdName = %q, want pkexec", cmdName)
		}
		if len(args) != 7 || args[0] != "/bin/sh" || args[1] != "-c" || args[3] != "_" {
			t.Fatalf("unexpected pkexec args: %#v", args)
		}
		if strings.Contains(args[2], staged) || strings.Contains(args[2], target) {
			t.Fatalf("shell script must not interpolate raw paths: %s", args[2])
		}
		if args[4] != staged || args[6] != target {
			t.Fatalf("positional args mismatch: src=%q dst=%q", args[4], args[6])
		}
		if !strings.Contains(hint, "sudo install -m 0755") {
			t.Fatalf("expected manual hint, got %q", hint)
		}
	})

	t.Run("linux fallback to sudo when pkexec unavailable", func(t *testing.T) {
		cmdName, args, _ := buildElevatedPOSIXCommand("linux", staged, target, false, true)
		if cmdName != "sudo" {
			t.Fatalf("cmdName = %q, want sudo", cmdName)
		}
		if args[4] != staged || args[6] != target {
			t.Fatalf("positional args mismatch: %#v", args)
		}
	})

	t.Run("darwin uses osascript with single-quoted and escaped paths", func(t *testing.T) {
		cmdName, args, _ := buildElevatedPOSIXCommand("darwin", staged, target, false, true)
		if cmdName != "osascript" {
			t.Fatalf("cmdName = %q, want osascript", cmdName)
		}
		if len(args) != 2 || args[0] != "-e" {
			t.Fatalf("unexpected osascript args: %#v", args)
		}
		script := args[1]
		if !strings.Contains(script, "with administrator privileges") {
			t.Fatalf("expected administrator privileges in osascript: %s", script)
		}
		// Single quote in O'Connor is POSIX-escaped as '\'' and AppleScript-escaped as '\\''
		if !strings.Contains(script, `O'\\''Connor`) {
			t.Fatalf("expected single quote escaping in osascript: %s", script)
		}
		if !strings.Contains(script, `\"beta\"`) {
			t.Fatalf("expected AppleScript double-quote escaping in osascript: %s", script)
		}
	})
}
