//go:build cgo && !android

package secretgroups

import (
	"math"
	"strings"
	"sync"

	"nostr_bbs/pkg/voice"

	"github.com/gen2brain/malgo"
)

type desktopAudioState struct {
	ctx      *malgo.AllocatedContext
	dev      *malgo.Device
	playBuf  []byte
	playMu   sync.Mutex
	stopChan chan struct{}
}

var (
	activeDesktopAudio   *desktopAudioState
	activeDesktopAudioMu sync.Mutex
)

func isHeadsetDevice(name string) bool {
	lower := strings.ToLower(name)
	for _, kw := range []string{"shokz", "airpod", "headphone", "headset", "bluetooth", "openrun", "earphone", "buds"} {
		if strings.Contains(lower, kw) {
			return true
		}
	}
	return false
}

// StartDesktopVoiceHardware starts audio capture & playback for the secret group voice session on desktop.
func (m *Manager) StartDesktopVoiceHardware() error {
	if !m.IsAudioHardwareEnabled() {
		return nil
	}

	activeDesktopAudioMu.Lock()
	defer activeDesktopAudioMu.Unlock()

	if activeDesktopAudio != nil {
		stopDesktopVoiceHardwareLocked()
	}

	ctx, err := malgo.InitContext(nil, malgo.ContextConfig{}, nil)
	if err != nil {
		return err
	}

	state := &desktopAudioState{
		ctx:      ctx,
		stopChan: make(chan struct{}),
	}

	deviceConfig := malgo.DefaultDeviceConfig(malgo.Duplex)
	deviceConfig.Capture.Format = malgo.FormatS16
	deviceConfig.Capture.Channels = 1
	deviceConfig.Playback.Format = malgo.FormatS16
	deviceConfig.Playback.Channels = 2 // Stereo output
	deviceConfig.SampleRate = 16000
	deviceConfig.PeriodSizeInMilliseconds = 40

	isHeadsetInUse := false
	if pbDevices, err := ctx.Devices(malgo.Playback); err == nil && len(pbDevices) > 0 {
		var selectedPB *malgo.DeviceInfo
		for i := range pbDevices {
			if isHeadsetDevice(pbDevices[i].Name()) {
				selectedPB = &pbDevices[i]
				isHeadsetInUse = true
				break
			}
		}
		if selectedPB != nil {
			deviceConfig.Playback.DeviceID = selectedPB.ID.Pointer()
		}
	}

	if capDevices, err := ctx.Devices(malgo.Capture); err == nil && len(capDevices) > 0 {
		var selectedCap *malgo.DeviceInfo
		for i := range capDevices {
			if isHeadsetDevice(capDevices[i].Name()) {
				selectedCap = &capDevices[i]
				break
			}
		}
		if selectedCap != nil {
			deviceConfig.Capture.DeviceID = selectedCap.ID.Pointer()
		}
	}

	var playAcc []byte
	var wasPlaying bool
	aec := voice.NewAcousticEchoSuppressor(isHeadsetInUse)

	onAudio := func(pOutputSample, pInputSample []byte, framecount uint32) {
		numFrames := int(framecount)
		neededBytes := numFrames * 2 // 16-bit mono

		sess := m.GetActiveVoice()
		if sess != nil {
			for len(playAcc) < neededBytes {
				more := sess.PopPlaybackPCM(neededBytes - len(playAcc))
				if len(more) == 0 {
					break
				}
				playAcc = append(playAcc, more...)
			}
		}

		if len(playAcc) >= neededBytes {
			chunk := playAcc[:neededBytes]
			playAcc = playAcc[neededBytes:]
			aec.FeedPlayoutPCM(chunk)

			if !wasPlaying {
				wasPlaying = true
				fadeSamples := 32
				if fadeSamples > numFrames {
					fadeSamples = numFrames
				}
				for i := 0; i < fadeSamples; i++ {
					val := int16(chunk[i*2]) | (int16(chunk[i*2+1]) << 8)
					factor := 0.5 * (1.0 - math.Cos(math.Pi*float64(i)/float64(fadeSamples)))
					faded := int16(float64(val) * factor)
					chunk[i*2] = byte(faded & 0xFF)
					chunk[i*2+1] = byte((faded >> 8) & 0xFF)
				}
			}

			var currentPeak int16
			for i := 0; i < numFrames; i++ {
				b0 := chunk[i*2]
				b1 := chunk[i*2+1]
				pOutputSample[i*4+0] = b0
				pOutputSample[i*4+1] = b1
				pOutputSample[i*4+2] = b0
				pOutputSample[i*4+3] = b1
				val := int16(b0) | (int16(b1) << 8)
				if val < 0 {
					val = -val
				}
				if val > currentPeak {
					currentPeak = val
				}
			}
		} else if len(playAcc) > 0 {
			// Partial frame available: apply smooth cosine fade-out across available samples
			// to avoid acoustic vertical step rupture/clicks when buffer underruns occur.
			availFrames := len(playAcc) / 2
			chunk := make([]byte, neededBytes)
			copy(chunk, playAcc)

			fadeSamples := 32
			if fadeSamples > availFrames {
				fadeSamples = availFrames
			}
			startFade := availFrames - fadeSamples
			for i := 0; i < fadeSamples; i++ {
				idx := (startFade + i) * 2
				val := int16(chunk[idx]) | (int16(chunk[idx+1]) << 8)
				factor := 0.5 * (1.0 + math.Cos(math.Pi*float64(i)/float64(fadeSamples)))
				faded := int16(float64(val) * factor)
				chunk[idx] = byte(faded & 0xFF)
				chunk[idx+1] = byte((faded >> 8) & 0xFF)
			}

			var currentPeak int16
			for i := 0; i < numFrames; i++ {
				b0 := chunk[i*2]
				b1 := chunk[i*2+1]
				pOutputSample[i*4+0] = b0
				pOutputSample[i*4+1] = b1
				pOutputSample[i*4+2] = b0
				pOutputSample[i*4+3] = b1
				val := int16(b0) | (int16(b1) << 8)
				if val < 0 {
					val = -val
				}
				if val > currentPeak {
					currentPeak = val
				}
			}
			playAcc = playAcc[:0]
			wasPlaying = false
		} else {
			wasPlaying = false
			for i := 0; i < numFrames*4; i++ {
				pOutputSample[i] = 0
			}
		}

		// Microphone input capture with Acoustic Echo Suppression & Double-Talk preservation
		if len(pInputSample) > 0 {
			if sess != nil && !sess.IsMuted {
				processed, isEcho, _ := aec.ProcessCapturePCM(pInputSample)
				if !isEcho && len(processed) > 0 {
					chunk := make([]byte, len(processed))
					copy(chunk, processed)
					_ = m.PublishVoicePacket(chunk)
				}
			}
		}
	}

	callbacks := malgo.DeviceCallbacks{Data: onAudio}
	dev, err := malgo.InitDevice(ctx.Context, deviceConfig, callbacks)
	if err != nil {
		deviceConfig.Playback.DeviceID = nil
		deviceConfig.Capture.DeviceID = nil
		dev, err = malgo.InitDevice(ctx.Context, deviceConfig, callbacks)
	}
	if err != nil {
		_ = ctx.Uninit()
		ctx.Free()
		return err
	}

	if err := dev.Start(); err != nil {
		dev.Uninit()
		_ = ctx.Uninit()
		ctx.Free()
		return err
	}

	state.dev = dev
	activeDesktopAudio = state

	return nil
}

func stopDesktopVoiceHardwareLocked() {
	if activeDesktopAudio != nil {
		if activeDesktopAudio.dev != nil {
			_ = activeDesktopAudio.dev.Stop()
			activeDesktopAudio.dev.Uninit()
			activeDesktopAudio.dev = nil
		}
		if activeDesktopAudio.ctx != nil {
			_ = activeDesktopAudio.ctx.Uninit()
			activeDesktopAudio.ctx.Free()
			activeDesktopAudio.ctx = nil
		}
		activeDesktopAudio = nil
	}
}

// StopDesktopVoiceHardware stops desktop audio capture and playback.
func (m *Manager) StopDesktopVoiceHardware() {
	activeDesktopAudioMu.Lock()
	defer activeDesktopAudioMu.Unlock()
	stopDesktopVoiceHardwareLocked()
}
