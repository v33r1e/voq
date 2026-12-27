package tui

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync"
)

var (
	ringtoneCancel context.CancelFunc
	ringtoneMu     sync.Mutex
)

// FindRingtonePath searches for ringtone.mp3 in user directory and app directories.
func FindRingtonePath() string {
	execPath, _ := os.Executable()
	execDir := filepath.Dir(execPath)
	home, _ := os.UserHomeDir()
	candidates := []string{
		"music/ringtone.mp3",
		"./music/ringtone.mp3",
		"../music/ringtone.mp3",
		filepath.Join(execDir, "music", "ringtone.mp3"),
		filepath.Join(execDir, "ringtone.mp3"),
		filepath.Join(execDir, "sounds", "ringtone.mp3"),
		filepath.Join(home, ".nostr_golded", "sounds", "ringtone.mp3"),
		filepath.Join(home, ".nostr_golded", "music", "ringtone.mp3"),
		filepath.Join(home, ".nostr_golded", "ringtone.mp3"),
		"go/pkg/gui/web/sounds/ringtone.mp3",
		"sounds/ringtone.mp3",
		"assets/ringtone.mp3",
		"ringtone.mp3",
	}
	for _, p := range candidates {
		if fi, err := os.Stat(p); err == nil && !fi.IsDir() && fi.Size() > 0 {
			abs, _ := filepath.Abs(p)
			return abs
		}
	}
	return ""
}

// StartRingtone starts looping MP3 ringtone playback in the background.
// If ringtone is already playing, it will NOT interrupt or restart playback.
func StartRingtone() {
	ringtoneMu.Lock()
	defer ringtoneMu.Unlock()

	// If already playing, do not restart to avoid audio chopping / overlapping
	if ringtoneCancel != nil {
		return
	}

	mp3Path := FindRingtonePath()
	if mp3Path == "" {
		return
	}

	ctx, cancel := context.WithCancel(context.Background())
	ringtoneCancel = cancel

	go func(ctx context.Context, path string) {
		for {
			select {
			case <-ctx.Done():
				return
			default:
			}

			var cmd *exec.Cmd
			switch runtime.GOOS {
			case "darwin":
				cmd = exec.CommandContext(ctx, "afplay", path)
			case "windows":
				cmd = exec.CommandContext(ctx, "powershell", "-c", "(New-Object Media.SoundPlayer '"+path+"').PlaySync()")
			default:
				// Linux: try mpv, ffplay, paplay, aplay
				cmd = exec.CommandContext(ctx, "sh", "-c", "mpv --no-video --really-quiet '"+path+"' || ffplay -nodisp -autoexit '"+path+"' || paplay '"+path+"' || play '"+path+"'")
			}

			if err := cmd.Run(); err != nil {
				select {
				case <-ctx.Done():
					return
				default:
				}
			}
		}
	}(ctx, mp3Path)
}

// StopRingtone stops current ringtone playback immediately.
func StopRingtone() {
	ringtoneMu.Lock()
	defer ringtoneMu.Unlock()
	StopRingtoneLocked()
}

func StopRingtoneLocked() {
	if ringtoneCancel != nil {
		ringtoneCancel()
		ringtoneCancel = nil
	}
	if runtime.GOOS == "darwin" {
		_ = exec.Command("killall", "afplay").Run()
	}
}

var (
	dialingCancel context.CancelFunc
	dialingMu     sync.Mutex
)

// FindDialingTonePath searches for dialing.mp3 in sounds/ and app directories.
func FindDialingTonePath() string {
	execPath, _ := os.Executable()
	execDir := filepath.Dir(execPath)
	home, _ := os.UserHomeDir()
	candidates := []string{
		"sounds/dialing.mp3",
		"./sounds/dialing.mp3",
		"../sounds/dialing.mp3",
		filepath.Join(execDir, "sounds", "dialing.mp3"),
		filepath.Join(execDir, "dialing.mp3"),
		filepath.Join(home, ".nostr_golded", "sounds", "dialing.mp3"),
		"go/pkg/gui/web/sounds/dialing.mp3",
		"dialing.mp3",
	}
	for _, p := range candidates {
		if fi, err := os.Stat(p); err == nil && !fi.IsDir() && fi.Size() > 0 {
			abs, _ := filepath.Abs(p)
			return abs
		}
	}
	return ""
}

// StartDialingTone starts looping cyber dialing ringback tone playback in the background.
func StartDialingTone() {
	dialingMu.Lock()
	defer dialingMu.Unlock()

	if dialingCancel != nil {
		return
	}

	mp3Path := FindDialingTonePath()
	if mp3Path == "" {
		return
	}

	ctx, cancel := context.WithCancel(context.Background())
	dialingCancel = cancel

	go func(ctx context.Context, path string) {
		for {
			select {
			case <-ctx.Done():
				return
			default:
			}

			var cmd *exec.Cmd
			switch runtime.GOOS {
			case "darwin":
				cmd = exec.CommandContext(ctx, "afplay", "-v", "0.4", path)
			case "windows":
				cmd = exec.CommandContext(ctx, "powershell", "-c", "(New-Object Media.SoundPlayer '"+path+"').PlaySync()")
			default:
				cmd = exec.CommandContext(ctx, "sh", "-c", "mpv --no-video --volume=40 --really-quiet '"+path+"' || ffplay -nodisp -volume 40 -autoexit '"+path+"' || paplay '"+path+"' || play -v 0.4 '"+path+"'")
			}

			if err := cmd.Run(); err != nil {
				select {
				case <-ctx.Done():
					return
				default:
				}
			}
		}
	}(ctx, mp3Path)
}

// StopDialingTone stops dialing ringback tone immediately.
func StopDialingTone() {
	dialingMu.Lock()
	defer dialingMu.Unlock()
	if dialingCancel != nil {
		dialingCancel()
		dialingCancel = nil
	}
	if runtime.GOOS == "darwin" {
		_ = exec.Command("killall", "afplay").Run()
	}
}


