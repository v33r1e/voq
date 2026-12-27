//go:build !cgo || nogui

package voice

import (
	"io"
	"os/exec"
	"runtime"
	"time"
)

type noCgoAudioState struct {
	micCmd    *exec.Cmd
	micStdout io.ReadCloser
	spkCmd    *exec.Cmd
	spkStdin  io.WriteCloser
}

func (s *VoiceStreamSession) startAudioBackend() {
	if s.DisableHardwareAudio || runtime.GOOS == "android" {
		// On Android or headless/test sessions, audio capture & playback are handled externally
		return
	}

	state := &noCgoAudioState{}

	// Playback: ffplay -> sox -> aplay
	var playCmd *exec.Cmd
	if _, err := exec.LookPath("ffplay"); err == nil {
		playCmd = exec.Command("ffplay", "-nodisp", "-autoexit", "-loglevel", "quiet", "-f", "s16le", "-ar", "16000", "-ac", "1", "-")
	} else if _, err := exec.LookPath("sox"); err == nil {
		playCmd = exec.Command("sox", "-q", "-t", "raw", "-r", "16000", "-b", "16", "-c", "1", "-e", "signed-integer", "-", "-d")
	} else if _, err := exec.LookPath("aplay"); err == nil {
		playCmd = exec.Command("aplay", "-f", "S16_LE", "-r", "16000", "-c", "1", "-q", "-")
	}

	if playCmd != nil {
		if stdin, err := playCmd.StdinPipe(); err == nil {
			if err := playCmd.Start(); err == nil {
				state.spkCmd = playCmd
				state.spkStdin = stdin
				go s.noCgoSpkLoop(stdin)
			}
		}
	}

	// Capture: sox -> ffmpeg -> parec -> arecord
	var recCmd *exec.Cmd
	if _, err := exec.LookPath("sox"); err == nil {
		recCmd = exec.Command("sox", "-d", "-q", "-r", "16000", "-c", "1", "-b", "16", "-e", "signed-integer", "-t", "raw", "-")
	} else if _, err := exec.LookPath("ffmpeg"); err == nil {
		if runtime.GOOS == "darwin" {
			recCmd = exec.Command("ffmpeg", "-loglevel", "quiet", "-f", "avfoundation", "-i", ":default", "-ar", "16000", "-ac", "1", "-f", "s16le", "pipe:1")
		} else if runtime.GOOS == "windows" {
			recCmd = exec.Command("ffmpeg", "-loglevel", "quiet", "-f", "dshow", "-i", "audio=default", "-ar", "16000", "-ac", "1", "-f", "s16le", "pipe:1")
		} else {
			recCmd = exec.Command("ffmpeg", "-loglevel", "quiet", "-f", "pulse", "-i", "default", "-ar", "16000", "-ac", "1", "-f", "s16le", "pipe:1")
		}
	} else if _, err := exec.LookPath("parec"); err == nil {
		recCmd = exec.Command("parec", "--rate=16000", "--channels=1", "--format=s16le")
	} else if _, err := exec.LookPath("arecord"); err == nil {
		recCmd = exec.Command("arecord", "-f", "S16_LE", "-r", "16000", "-c", "1", "-q", "-t", "raw")
	}

	if recCmd != nil {
		if stdout, err := recCmd.StdoutPipe(); err == nil {
			if err := recCmd.Start(); err == nil {
				state.micCmd = recCmd
				state.micStdout = stdout
				go s.noCgoMicLoop(stdout)
			}
		}
	}

	s.audioState = state
}

func (s *VoiceStreamSession) noCgoMicLoop(reader io.Reader) {
	buf := make([]byte, BlockSize*2)
	for s.Running {
		_, err := io.ReadFull(reader, buf)
		if err != nil {
			break
		}
		s.PushMicrophonePCM(buf)
	}
}

func (s *VoiceStreamSession) noCgoSpkLoop(writer io.WriteCloser) {
	ticker := time.NewTicker(20 * time.Millisecond)
	defer ticker.Stop()

	silence := make([]byte, 640) // 20ms @ 16kHz S16 mono
	for s.Running {
		<-ticker.C
		chunk := s.PopPlaybackPCM(len(silence))
		if len(chunk) > 0 {
			if _, err := writer.Write(chunk); err != nil {
				break
			}
		} else {
			// Send comfort silence to keep OS sound pipeline open
			_, _ = writer.Write(silence)
		}
	}
}

func (s *VoiceStreamSession) stopAudioBackend() {
	if state, ok := s.audioState.(*noCgoAudioState); ok && state != nil {
		if state.spkStdin != nil {
			state.spkStdin.Close()
			state.spkStdin = nil
		}
		if state.spkCmd != nil && state.spkCmd.Process != nil {
			_ = state.spkCmd.Process.Kill()
			state.spkCmd = nil
		}
		if state.micStdout != nil {
			state.micStdout.Close()
			state.micStdout = nil
		}
		if state.micCmd != nil && state.micCmd.Process != nil {
			_ = state.micCmd.Process.Kill()
			state.micCmd = nil
		}
		s.audioState = nil
	}
}

func GetAudioDevices() []AudioDeviceInfo {
	return []AudioDeviceInfo{
		{Index: 0, Name: "System Microphone (CLI)", IsInput: true, IsActiveIn: true},
		{Index: 1, Name: "System Speakers (CLI)", IsOutput: true, IsActiveOut: true},
	}
}

func GetActiveAudioDeviceNames() (inName, outName string) {
	return "Default Microphone", "Default Speakers"
}
