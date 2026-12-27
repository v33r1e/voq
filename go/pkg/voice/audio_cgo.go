//go:build cgo && !nogui

package voice

import (
	"math"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/gen2brain/malgo"
)

type cgoAudioState struct {
	ctx *malgo.AllocatedContext
	dev *malgo.Device
}

func isHeadsetDevice(name string) bool {
	lower := strings.ToLower(name)
	for _, kw := range []string{"shokz", "airpod", "headphone", "headset", "bluetooth", "openrun", "earphone", "buds"} {
		if strings.Contains(lower, kw) {
			return true
		}
	}
	return false
}

func (s *VoiceStreamSession) startAudioBackend() {
	if s.DisableHardwareAudio || runtime.GOOS == "android" {
		// On Android or headless/test sessions, audio capture & playback are handled externally
		return
	}

	ctx, err := malgo.InitContext(nil, malgo.ContextConfig{}, nil)
	if err != nil {
		return
	}

	state := &cgoAudioState{ctx: ctx}

	deviceConfig := malgo.DefaultDeviceConfig(malgo.Duplex)
	deviceConfig.Capture.Format = malgo.FormatS16
	deviceConfig.Capture.Channels = 1
	deviceConfig.Playback.Format = malgo.FormatS16
	deviceConfig.Playback.Channels = 2 // Stereo output for OS speakers/headphones
	deviceConfig.SampleRate = SampleRate
	deviceConfig.PeriodSizeInMilliseconds = 40

	isHeadsetInUse := false
	// 1. Choose best playback device (prioritize Shokz/AirPods/Headset over HDMI monitors)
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

	// 2. Choose best capture device (prioritize Shokz/AirPods/Headset mic)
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
	aec := NewAcousticEchoSuppressor(isHeadsetInUse)

	onAudio := func(pOutputSample, pInputSample []byte, framecount uint32) {
		// Playback: convert 16-bit mono playBuf to stereo output (16-bit L, 16-bit R)
		numFrames := int(framecount)
		neededBytes := numFrames * 2 // 16-bit mono = 2 bytes per frame

		// Pull exactly the frames needed for this callback period so the Adaptive Jitter Buffer
		// in s.playBuf retains its cushion and does not trigger premature underrun PLC.
		for len(playAcc) < neededBytes {
			more := s.PopPlaybackPCM(neededBytes - len(playAcc))
			if len(more) == 0 {
				break
			}
			playAcc = append(playAcc, more...)
		}

		if len(playAcc) >= neededBytes {
			// Full frame available
			chunk := playAcc[:neededBytes]
			playAcc = playAcc[neededBytes:]
			aec.FeedPlayoutPCM(chunk)

			// If transitioning from sustained silence to active speech, apply 2ms (32 samples) cosine fade-in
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
			// Clean silence across the whole callback period
			wasPlaying = false
			for i := 0; i < numFrames*4; i++ {
				pOutputSample[i] = 0
			}
		}

		// Capture: convert to 16kHz mono S16LE with Acoustic Echo Suppression & Room Noise Gate
		if len(pInputSample) > 0 && !s.Muted {
			captureChannels := int(deviceConfig.Capture.Channels)
			var monoChunk []byte
			if captureChannels > 1 && len(pInputSample) >= captureChannels*2 {
				// Downmix multi-channel hardware mic to 16-bit mono
				numFramesIn := len(pInputSample) / (captureChannels * 2)
				monoChunk = make([]byte, numFramesIn*2)
				for i := 0; i < numFramesIn; i++ {
					var sum int32
					for ch := 0; ch < captureChannels; ch++ {
						idx := (i*captureChannels + ch) * 2
						sample := int16(pInputSample[idx]) | (int16(pInputSample[idx+1]) << 8)
						sum += int32(sample)
					}
					avg := int16(sum / int32(captureChannels))
					monoChunk[i*2] = byte(avg & 0xFF)
					monoChunk[i*2+1] = byte((avg >> 8) & 0xFF)
				}
			} else {
				monoChunk = make([]byte, len(pInputSample))
				copy(monoChunk, pInputSample)
			}

			// Acoustic Echo Suppression & Double-Talk preservation
			processed, isEcho, _ := aec.ProcessCapturePCM(monoChunk)
			if !isEcho && len(processed) > 0 {
				s.PushMicrophonePCM(processed)
			}
		}
	}

	callbacks := malgo.DeviceCallbacks{Data: onAudio}
	dev, err := malgo.InitDevice(ctx.Context, deviceConfig, callbacks)
	if err != nil {
		// Fallback to system default capture and playback devices
		deviceConfig.Playback.DeviceID = nil
		deviceConfig.Capture.DeviceID = nil
		dev, err = malgo.InitDevice(ctx.Context, deviceConfig, callbacks)
	}
	if err == nil {
		if err := dev.Start(); err == nil {
			state.dev = dev
		}
	}

	s.audioState = state
}

func (s *VoiceStreamSession) stopAudioBackend() {
	if state, ok := s.audioState.(*cgoAudioState); ok && state != nil {
		if state.dev != nil {
			_ = state.dev.Stop()
			state.dev.Uninit()
			state.dev = nil
		}
		if state.ctx != nil {
			_ = state.ctx.Uninit()
			state.ctx.Free()
			state.ctx = nil
		}
		s.audioState = nil
	}
}

func GetAudioDevices() []AudioDeviceInfo {
	ctx, err := malgo.InitContext(nil, malgo.ContextConfig{}, nil)
	if err != nil {
		return nil
	}
	defer func() {
		_ = ctx.Uninit()
		ctx.Free()
	}()

	var list []AudioDeviceInfo

	pbDevices, _ := ctx.Devices(malgo.Playback)
	capDevices, _ := ctx.Devices(malgo.Capture)

	activePBName, activeCapName := GetActiveAudioDeviceNames()

	for i, d := range pbDevices {
		list = append(list, AudioDeviceInfo{
			Index:       i,
			Name:        d.Name(),
			IsOutput:    true,
			IsActiveOut: d.Name() == activePBName,
		})
	}

	for _, d := range capDevices {
		found := false
		for j := range list {
			if list[j].Name == d.Name() {
				list[j].IsInput = true
				if d.Name() == activeCapName {
					list[j].IsActiveIn = true
				}
				found = true
				break
			}
		}
		if !found {
			list = append(list, AudioDeviceInfo{
				Index:      len(list),
				Name:       d.Name(),
				IsInput:    true,
				IsActiveIn: d.Name() == activeCapName,
			})
		}
	}

	return list
}

var (
	cachedInName   string
	cachedOutName  string
	cachedDeviceAt time.Time
	cachedDeviceMu sync.Mutex
)

func GetActiveAudioDeviceNames() (inName, outName string) {
	cachedDeviceMu.Lock()
	defer cachedDeviceMu.Unlock()

	if time.Since(cachedDeviceAt) < 5*time.Second && cachedInName != "" && cachedOutName != "" {
		return cachedInName, cachedOutName
	}

	ctx, err := malgo.InitContext(nil, malgo.ContextConfig{}, nil)
	if err != nil {
		if cachedInName != "" && cachedOutName != "" {
			return cachedInName, cachedOutName
		}
		return "Default", "Default"
	}
	defer func() {
		_ = ctx.Uninit()
		ctx.Free()
	}()

	inName = "Default Microphone"
	outName = "Default Speakers"

	if pbDevices, err := ctx.Devices(malgo.Playback); err == nil && len(pbDevices) > 0 {
		outName = pbDevices[0].Name()
		for _, d := range pbDevices {
			if isHeadsetDevice(d.Name()) {
				outName = d.Name()
				break
			}
		}
	}

	if capDevices, err := ctx.Devices(malgo.Capture); err == nil && len(capDevices) > 0 {
		inName = capDevices[0].Name()
		for _, d := range capDevices {
			if isHeadsetDevice(d.Name()) {
				inName = d.Name()
				break
			}
		}
	}

	cachedInName = inName
	cachedOutName = outName
	cachedDeviceAt = time.Now()

	return inName, outName
}
