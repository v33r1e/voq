package voice

import (
	"bytes"
	"testing"
	"time"

	"nostr_bbs/pkg/voice/ascii"
)

func gradientGrid() []byte {
	idxs := make([]byte, ascii.CellCount)
	for y := 0; y < ascii.GridH; y++ {
		for x := 0; x < ascii.GridW; x++ {
			idxs[y*ascii.GridW+x] = byte(x * (ascii.Levels - 1) / (ascii.GridW - 1))
		}
	}
	return idxs
}

func TestVideoFrameMuxTolerance(t *testing.T) {
	audio := bytes.Repeat([]byte{0xAB}, 480)
	fec := bytes.Repeat([]byte{0xCD}, 480)
	video := []byte{0x00, 0x2A, 0x01, 0xDE, 0xAD}

	withVideo := PackVoiceFrameVideo(7, VoiceCodecOpus, audio, fec, video)
	withoutVideo := PackVoiceFrame(7, VoiceCodecOpus, audio, fec)

	// Old-client tolerance: aside from the flag bit, the audio layout is
	// byte-identical; the video section only appends at the tail.
	masked := make([]byte, len(withVideo))
	copy(masked, withVideo)
	masked[2] &^= VoiceFlagHasVideo
	if !bytes.Equal(masked[:len(withoutVideo)], withoutVideo) {
		t.Fatal("audio section layout changed by video mux")
	}
	if withVideo[2]&VoiceFlagHasVideo == 0 {
		t.Fatal("video flag not set")
	}

	frame, ok := UnpackVoiceFrame(withVideo)
	if !ok {
		t.Fatal("unpack failed")
	}
	if !bytes.Equal(frame.Primary, audio) || !bytes.Equal(frame.FECPayload, fec) {
		t.Fatal("audio section corrupted")
	}
	if !bytes.Equal(frame.Video, video) {
		t.Fatalf("video section mismatch: %v", frame.Video)
	}

	// No-video frames keep the flag clear and unpack to nil Video.
	frame2, _ := UnpackVoiceFrame(withoutVideo)
	if frame2.Flags&VoiceFlagHasVideo != 0 || frame2.Video != nil {
		t.Fatal("no-video frame has video artifacts")
	}
}

func TestSessionVideoSendReceive(t *testing.T) {
	sender, _ := NewVoiceStreamSession(true, "", 0, 0, bytes.Repeat([]byte{1}, 32), "relay")
	receiver, _ := NewVoiceStreamSession(false, "", 0, 0, bytes.Repeat([]byte{1}, 32), "relay")

	want := ascii.Lines(gradientGrid())
	sender.SetASCIIVideoEnabled(true)
	sender.SetPeerASCIIVideo(true)
	sender.PushASCIILines(want)

	msg := sender.popASCIIVideoMsg()
	if msg == nil {
		t.Fatal("expected keyframe message")
	}
	receiver.handleASCIIVideoPayload(msg)
	got := receiver.GetASCIIFrame()
	if got == nil {
		t.Fatal("receiver has no frame")
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("line %d mismatch:\n got %q\nwant %q", i, got[i], want[i])
		}
	}

	// Changed grid -> delta arrives and applies.
	grid2 := gradientGrid()
	grid2[500] = (grid2[500] + 3) % ascii.Levels
	want2 := ascii.Lines(grid2)
	sender.PushASCIILines(want2)
	msg2 := sender.popASCIIVideoMsg()
	if msg2 == nil {
		t.Fatal("expected delta message")
	}
	receiver.handleASCIIVideoPayload(msg2)
	got2 := receiver.GetASCIIFrame()
	for i := range want2 {
		if got2[i] != want2[i] {
			t.Fatalf("delta line %d mismatch", i)
		}
	}
}

func TestAdaptiveVideoCadence(t *testing.T) {
	s, _ := NewVoiceStreamSession(true, "", 0, 0, bytes.Repeat([]byte{1}, 32), "relay")
	s.SetASCIIVideoEnabled(true)
	s.SetPeerASCIIVideo(true)
	grid := gradientGrid()
	push := func() {
		grid[777] = (grid[777] + 1) % ascii.Levels
		s.PushASCIILines(ascii.Lines(grid))
	}
	push()

	if s.popASCIIVideoMsg() == nil {
		t.Fatal("unconstrained: expected keyframe")
	}

	s.SetConstrained("test")
	s.estimatedJitterMs = 50
	got := 0
	for i := 0; i < 4; i++ {
		push()
		if s.popASCIIVideoMsg() != nil {
			got++
		}
	}
	if got != 2 {
		t.Fatalf("constrained half-rate: %d/4 messages, want 2", got)
	}

	s.estimatedJitterMs = 300
	push()
	if s.popASCIIVideoMsg() != nil {
		t.Fatal("heavy jitter must pause video")
	}

	// Window expired -> full cadence resumes.
	s.ConstrainedUntil = time.Now().Add(-time.Second)
	s.estimatedJitterMs = 10
	push()
	if s.popASCIIVideoMsg() == nil {
		t.Fatal("after constraint window: video must resume")
	}
}

func TestKeyframeRequestFlow(t *testing.T) {
	sender, _ := NewVoiceStreamSession(true, "", 0, 0, bytes.Repeat([]byte{1}, 32), "relay")
	receiver, _ := NewVoiceStreamSession(false, "", 0, 0, bytes.Repeat([]byte{1}, 32), "relay")
	receiver.SetPeerASCIIVideo(true)

	grid := gradientGrid()
	sender.SetASCIIVideoEnabled(true)
	sender.SetPeerASCIIVideo(true)
	sender.PushASCIILines(ascii.Lines(grid))
	receiver.handleASCIIVideoPayload(sender.popASCIIVideoMsg()) // keyframe

	// Push 4 deltas but drop them all (receiver never sees them) ->
	// then feed one out-of-order delta to trigger loss accounting,
	// repeated until keyReq.
	for i := 0; i < 5; i++ {
		grid[i] = byte((int(grid[i]) + 1) % ascii.Levels)
		sender.PushASCIILines(ascii.Lines(grid))
		_ = sender.popASCIIVideoMsg() // dropped
	}
	// Out-of-order deltas keep arriving (each with a changed cell): the
	// receiver's chain is broken, loss accounting must trigger a request.
	for i := 0; i < 5; i++ {
		grid[10] = byte(i % ascii.Levels)
		sender.PushASCIILines(ascii.Lines(grid))
		receiver.handleASCIIVideoPayload(sender.popASCIIVideoMsg())
	}

	reqMsg := receiver.popASCIIVideoMsg()
	if reqMsg == nil {
		t.Fatal("expected keyframe request message")
	}
	_, typ, _, err := ascii.UnpackMsg(reqMsg)
	if err != nil || typ != ascii.MsgKeyframeReq {
		t.Fatalf("bad request msg: typ=%d err=%v", typ, err)
	}

	// Sender honors the request with a forced keyframe.
	sender.handleASCIIVideoPayload(reqMsg)
	sender.PushASCIILines(ascii.Lines(grid))
	msg := sender.popASCIIVideoMsg()
	_, typ2, _, _ := ascii.UnpackMsg(msg)
	if typ2 != ascii.MsgKeyframe {
		t.Fatalf("expected keyframe after request, got %d", typ2)
	}
	receiver.handleASCIIVideoPayload(msg)
	if receiver.GetASCIIFrame() == nil {
		t.Fatal("receiver did not recover after keyframe")
	}
}
