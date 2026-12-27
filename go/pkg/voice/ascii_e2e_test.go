package voice

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"testing"
	"time"

	"nostr_bbs/pkg/voice/ascii"
)

// Full encrypted envelope: PackVoiceFrameVideo -> AES-GCM -> base64 -> HandleIncomingEncryptedChunk.
func TestASCIIVideoEncryptedPipe(t *testing.T) {
	key := bytes.Repeat([]byte{7}, 32)
	a, _ := NewVoiceStreamSession(true, "", 0, 0, key, "relay")
	b, _ := NewVoiceStreamSession(false, "", 0, 0, key, "relay")

	a.SetASCIIVideoEnabled(true)
	a.SetPeerASCIIVideo(true)
	b.SetPeerASCIIVideo(true)
	b.Running = true

	grid := make([]byte, ascii.CellCount)
	for i := range grid {
		grid[i] = byte(i % ascii.Levels)
	}
	a.PushASCIILines(ascii.Lines(grid))

	payload := PackVoiceFrameVideo(1, VoiceCodecOpus, []byte{1, 2, 3}, nil, a.PopASCIIVideoMsgForTest())
	nonce := make([]byte, 12)
	_, _ = rand.Read(nonce)
	ct := a.aesgcm.Seal(nil, nonce, payload, nil)
	b64 := base64.StdEncoding.EncodeToString(append(nonce, ct...))

	b.HandleIncomingEncryptedChunk(b64)
	frame := b.GetASCIIFrame()
	if frame == nil {
		t.Fatal("no ASCII frame after encrypted pipe")
	}
	if len(frame) != ascii.GridH || len(frame[0]) != ascii.GridW {
		t.Fatalf("frame shape wrong: %d x %d", len(frame), len(frame[0]))
	}
}

// Relay loop with video active must hold the 8.33 events/s cadence even in
// silence, and the per-event envelope must stay within relay-friendly size.
func TestASCIIVideoRateBudget(t *testing.T) {
	key := bytes.Repeat([]byte{9}, 32)
	a, _ := NewVoiceStreamSession(true, "", 0, 0, key, "relay")
	a.SetASCIIVideoEnabled(true)
	a.SetPeerASCIIVideo(true)
	a.IsAnswered = true
	a.DisableHardwareAudio = true

	grid := make([]byte, ascii.CellCount)
	for i := range grid {
		grid[i] = byte(i % ascii.Levels)
	}
	a.PushASCIILines(ascii.Lines(grid))

	sent := 0
	maxLen := 0
	a.RelayBroadcastFn = func(b64 string) error {
		sent++
		if len(b64) > maxLen {
			maxLen = len(b64)
		}
		// Feed a fresh changing grid so deltas keep flowing.
		grid[sent%ascii.CellCount] = byte(sent % ascii.Levels)
		a.PushASCIILines(ascii.Lines(grid))
		return nil
	}
	a.Running = true
	done := make(chan struct{})
	go func() {
		a.relaySendLoop()
		close(done)
	}()
	time.Sleep(1100 * time.Millisecond)
	a.mu.Lock()
	a.Running = false
	a.mu.Unlock()
	<-done

	if sent < 6 {
		t.Fatalf("video must keep the 8.33/s cadence in silence: sent=%d in 1.1s", sent)
	}
	if sent > 11 {
		t.Fatalf("rate budget exceeded: sent=%d in 1.1s (>11)", sent)
	}
	if maxLen > 16384 {
		t.Fatalf("event too large: %d bytes base64", maxLen)
	}
}
