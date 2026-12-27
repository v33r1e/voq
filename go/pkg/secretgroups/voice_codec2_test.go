package secretgroups

import (
	"bytes"
	"math"
	"testing"

	"nostr_bbs/pkg/models"
	"nostr_bbs/pkg/voice"
)

func generateSine16kBytes(durationMs int, freqHz float64) []byte {
	numSamples := (durationMs * 16000) / 1000
	pcm := make([]byte, numSamples*2)
	for i := 0; i < numSamples; i++ {
		t := float64(i) / 16000.0
		val := int16(math.Sin(2.0*math.Pi*freqHz*t) * 14000.0)
		pcm[i*2] = byte(val & 0xFF)
		pcm[i*2+1] = byte((val >> 8) & 0xFF)
	}
	return pcm
}

func TestSpeakerAudioPipelineMixedCodecs(t *testing.T) {
	pipe := NewSpeakerAudioPipeline("speaker1")
	defer pipe.Close()

	// 1. Send ADPCM frame (120ms = 1920 samples @ 16kHz -> 960 bytes ADPCM)
	pcm120ms := generateSine16kBytes(120, 440.0)
	var encState voice.ADPCMEncoderState
	adpcm := encState.Encode(pcm120ms)

	frame1 := &voice.VoiceFrame{
		Seq:     1,
		Flags:   voice.VoiceCodecADPCM,
		Primary: adpcm,
	}

	decoded1 := pipe.PushFrame(frame1)
	if len(decoded1) != len(pcm120ms) {
		t.Fatalf("expected %d decoded ADPCM bytes, got %d", len(pcm120ms), len(decoded1))
	}

	// 2. Send Codec2 1200 frame (120ms = 960 samples @ 8kHz -> 18 bytes Codec2)
	s8k := voice.Downsample16kTo8k(pcm120ms)
	c2Enc, err := voice.NewCodec2Encoder(voice.VoiceCodecCodec2_1200)
	if err != nil {
		t.Skipf("Codec2 encoder unavailable in this environment: %v", err)
	}
	defer c2Enc.Close()

	c2Bytes := c2Enc.Encode(s8k)
	if len(c2Bytes) != 18 {
		t.Fatalf("expected 18 bytes Codec2 1200, got %d", len(c2Bytes))
	}

	frame2 := &voice.VoiceFrame{
		Seq:     2,
		Flags:   voice.VoiceCodecCodec2_1200,
		Primary: c2Bytes,
	}

	decoded2 := pipe.PushFrame(frame2)
	if len(decoded2) != len(pcm120ms) {
		t.Fatalf("expected %d decoded Codec2 bytes upsampled to 16kHz, got %d", len(pcm120ms), len(decoded2))
	}

	// 3. Send ADPCM frame again (switching back to HD)
	frame3 := &voice.VoiceFrame{
		Seq:     3,
		Flags:   voice.VoiceCodecADPCM,
		Primary: adpcm,
	}

	decoded3 := pipe.PushFrame(frame3)
	if len(decoded3) != len(pcm120ms) {
		t.Fatalf("expected %d decoded ADPCM bytes after switchback, got %d", len(pcm120ms), len(decoded3))
	}
}

func TestForcedCodec2SecretGroupVoice(t *testing.T) {
	tempDir := t.TempDir()
	privKey := "1111111111111111111111111111111111111111111111111111111111111111"
	pubKey := "2222222222222222222222222222222222222222222222222222222222222222"

	mgr := NewManager(tempDir, "user", privKey, pubKey, "User", func(ev *models.Event) error {
		return nil
	})

	g, err := mgr.CreateGroup("Codec2 Test")
	if err != nil {
		t.Fatalf("failed to create group: %v", err)
	}

	// Join with forced Codec2 option
	sess, err := mgr.JoinVoiceWithOptions(g.ID, true)
	if err != nil {
		t.Fatalf("failed to join voice with forced Codec2: %v", err)
	}
	defer sess.Close()

	st := sess.GetState()
	if !st.ForcedCodec {
		t.Fatalf("expected ForcedCodec=true, got %v", st.ForcedCodec)
	}
	if st.CodecMode != "codec2" {
		t.Fatalf("expected CodecMode='codec2', got %s", st.CodecMode)
	}
}

func TestDynamicCodecAdaptationOnConstrained(t *testing.T) {
	tempDir := t.TempDir()
	privKey := "3333333333333333333333333333333333333333333333333333333333333333"
	pubKey := "4444444444444444444444444444444444444444444444444444444444444444"

	mgr := NewManager(tempDir, "user", privKey, pubKey, "User", func(ev *models.Event) error {
		return nil
	})

	g, err := mgr.CreateGroup("Dynamic Test")
	if err != nil {
		t.Fatalf("failed to create group: %v", err)
	}

	// Join default (Opus 16kHz Wideband)
	sess, err := mgr.JoinVoice(g.ID)
	if err != nil {
		t.Fatalf("failed to join voice: %v", err)
	}
	defer sess.Close()

	st := sess.GetState()
	if st.CodecMode != "opus" {
		t.Fatalf("expected default CodecMode='opus', got %s", st.CodecMode)
	}
	if st.IsConstrained {
		t.Fatalf("expected IsConstrained=false initially")
	}

	// Simulate receiving constrained signal (e.g. peer has 20% packet loss)
	sess.SetConstrained("loss:20%")

	stConstrained := sess.GetState()
	if stConstrained.CodecMode != "codec2" {
		t.Fatalf("expected CodecMode='codec2' after constrained signal, got %s", stConstrained.CodecMode)
	}
	if !stConstrained.IsConstrained {
		t.Fatalf("expected IsConstrained=true after constrained signal")
	}
}

func TestInitialForcedCodecNoSwitchingAndNoTesting(t *testing.T) {
	tempDir := t.TempDir()
	privKey := "5555555555555555555555555555555555555555555555555555555555555555"
	pubKey := "6666666666666666666666666666666666666666666666666666666666666666"

	publishedCount := 0
	mgr := NewManager(tempDir, "user", privKey, pubKey, "User", func(ev *models.Event) error {
		publishedCount++
		return nil
	})

	g, err := mgr.CreateGroup("Locked SpecSvyaz Test")
	if err != nil {
		t.Fatalf("failed to create group: %v", err)
	}

	// 1. Join immediately with Codec2 (forceCodec2 = true)
	sess, err := mgr.JoinVoiceWithOptions(g.ID, true)
	if err != nil {
		t.Fatalf("failed to join voice with forced Codec2: %v", err)
	}
	defer sess.Close()

	constrainedFired := false
	sess.OnConstrained = func(reason string) {
		constrainedFired = true
	}

	st := sess.GetState()
	if !st.ForcedCodec || !st.InitialForcedCodec {
		t.Fatalf("expected ForcedCodec=true and InitialForcedCodec=true, got forced=%v initial=%v", st.ForcedCodec, st.InitialForcedCodec)
	}
	if st.CodecMode != "codec2" {
		t.Fatalf("expected CodecMode='codec2', got %s", st.CodecMode)
	}

	// 2. Attempt to disable forced codec (must be locked, no switching to high quality)
	sess.SetForcedCodec(false)
	stAfterAttempt := sess.GetState()
	if !stAfterAttempt.ForcedCodec || stAfterAttempt.CodecMode != "codec2" {
		t.Fatalf("SECURITY VIOLATION: Codec2 switched back to HD sound! ForcedCodec=%v CodecMode=%s", stAfterAttempt.ForcedCodec, stAfterAttempt.CodecMode)
	}

	// 3. Attempt to trigger constrained dynamic adaptation (must be no-op, locked in Codec2)
	sess.SetConstrained("network_loss")
	stConstrained := sess.GetState()
	if stConstrained.IsConstrained {
		t.Fatalf("expected IsConstrained=false when locked in Codec2, got true")
	}

	// 4. Verify BroadcastVoiceRoomConstrained does not send events
	eventsBefore := publishedCount
	mgr.BroadcastVoiceRoomConstrained(g.ID, "simulated_loss")
	if publishedCount != eventsBefore {
		t.Fatalf("expected 0 broadcast events for constrained signal in Codec2, sent %d", publishedCount-eventsBefore)
	}

	// 5. Verify SpeakerAudioPipeline ignores packet loss and triggers zero OnConstrained callbacks (no testing)
	pipe := NewSpeakerAudioPipeline("speaker_test")
	pipe.OnConstrained = func(reason string) {
		constrainedFired = true
	}
	defer pipe.Close()

	// Push frames with 50% sequence jumps (simulating heavy loss)
	for seq := uint32(1); seq <= 40; seq += 2 {
		pipe.PushFrame(&voice.VoiceFrame{
			Seq:     seq,
			Flags:   voice.VoiceCodecCodec2_1200,
			Primary: make([]byte, 18),
		})
	}

	// Note: in voice.go pipe.OnConstrained checks s.InitialForcedCodec and does not fire
	if constrainedFired {
		t.Fatalf("expected OnConstrained to never fire in Codec2 (zero testing rule)")
	}
}

func TestRemoteCodec2DetectionAndRouteToggle(t *testing.T) {
	tempDir := t.TempDir()
	privKey := "7777777777777777777777777777777777777777777777777777777777777777"
	pubKey := "8888888888888888888888888888888888888888888888888888888888888888"

	mgr := NewManager(tempDir, "user", privKey, pubKey, "User", func(ev *models.Event) error {
		return nil
	})

	g, err := mgr.CreateGroup("Remote Codec2 Test")
	if err != nil {
		t.Fatalf("failed to create group: %v", err)
	}

	// 1. Join room normally with default Opus
	sess, err := mgr.JoinVoice(g.ID)
	if err != nil {
		t.Fatalf("failed to join voice: %v", err)
	}
	defer sess.Close()

	stInitial := sess.GetState()
	if stInitial.CodecMode != "opus" || stInitial.ForcedCodec {
		t.Fatalf("expected initial Opus state, got mode=%s forced=%v", stInitial.CodecMode, stInitial.ForcedCodec)
	}

	// 2. Simulate incoming frame from mobile peer encoded in Codec2 (Flags = VoiceCodecCodec2_1200)
	c2Payload := make([]byte, 18)
	c2Frame := voice.PackVoiceFrame(1, voice.VoiceCodecCodec2_1200, c2Payload, nil)
	encPayload, err := EncryptGroupPayload(sess.VoiceKey, c2Frame)
	if err != nil {
		t.Fatalf("failed to encrypt group payload: %v", err)
	}

	_, err = sess.ProcessIncomingFrame("mobile_peer_1", "MobileUser", "mobile_pk_hex", encPayload)
	if err != nil {
		t.Fatalf("ProcessIncomingFrame error: %v", err)
	}

	stAfterC2 := sess.GetState()
	if stAfterC2.CodecMode != "codec2" {
		t.Fatalf("expected CodecMode='codec2' immediately upon receiving remote Codec2 frame, got '%s'", stAfterC2.CodecMode)
	}
	if stAfterC2.RxCodec != "codec2" {
		t.Fatalf("expected RxCodec='codec2', got '%s'", stAfterC2.RxCodec)
	}

	// 3. Peer sends VOICE_ROOM_ROUTE with forced codec
	mgr.handleVoiceRoomRoute(&VoiceRoomRoutePayload{
		Action:       "VOICE_ROOM_ROUTE",
		GroupID:      g.ID,
		PrimaryRelay: "wss://relay.damus.io",
		ForcedCodec:  "codec2_1200",
	})

	stAfterRoute := sess.GetState()
	if !stAfterRoute.ForcedCodec || stAfterRoute.TxCodec != "codec2" {
		t.Fatalf("expected ForcedCodec=true and TxCodec='codec2' after route event, got forced=%v tx=%s", stAfterRoute.ForcedCodec, stAfterRoute.TxCodec)
	}

	// 4. Peer toggles back to HD (ForcedCodec = "")
	mgr.handleVoiceRoomRoute(&VoiceRoomRoutePayload{
		Action:       "VOICE_ROOM_ROUTE",
		GroupID:      g.ID,
		PrimaryRelay: "wss://relay.damus.io",
		ForcedCodec:  "",
	})

	stAfterRevert := sess.GetState()
	if stAfterRevert.ForcedCodec || stAfterRevert.TxCodec != "opus" {
		t.Fatalf("expected ForcedCodec=false and TxCodec='opus' after reverting route, got forced=%v tx=%s", stAfterRevert.ForcedCodec, stAfterRevert.TxCodec)
	}
}

func TestSecretGroupVoiceScramblerWithCodec2(t *testing.T) {
	key := make([]byte, 32)
	sess, err := NewGroupVoiceSession("test_grp", "Test Group", key, "Alice", "alice_pubkey")
	if err != nil {
		t.Fatalf("Failed to create GroupVoiceSession: %v", err)
	}
	defer sess.Close()

	// Initial scrambler mode is off
	if sess.GetScramblerMode() != voice.ScramblerOff {
		t.Fatalf("Expected initial scrambler mode 'off', got %s", sess.GetScramblerMode())
	}
	if sess.GetState().ScramblerMode != voice.ScramblerOff {
		t.Fatalf("Expected initial VoiceRoomState.ScramblerMode 'off', got %s", sess.GetState().ScramblerMode)
	}

	// 1. Force Codec2 (Codec2)
	sess.SetForcedCodec(true)
	st := sess.GetState()
	if !st.ForcedCodec || st.CodecMode != "codec2" {
		t.Fatalf("Expected room in Codec2 (Codec2), got forced=%v codec=%s", st.ForcedCodec, st.CodecMode)
	}

	// 2. Set scrambler mode to deep (Cyber-Pitch)
	sess.SetScramblerMode(voice.ScramblerDeep)
	if sess.GetScramblerMode() != voice.ScramblerDeep {
		t.Fatalf("Expected scrambler mode 'deep', got %s", sess.GetScramblerMode())
	}
	if sess.GetState().ScramblerMode != voice.ScramblerDeep {
		t.Fatalf("Expected VoiceRoomState.ScramblerMode 'deep', got %s", sess.GetState().ScramblerMode)
	}

	// 3. Push audio into session
	orig := generateSine16kBytes(40, 500.0)
	sess.PushMicrophonePCM(orig)

	popped := sess.popMicrophonePCM(len(orig))
	if len(popped) != len(orig) {
		t.Fatalf("Expected %d bytes popped, got %d", len(orig), len(popped))
	}
	if bytes.Equal(orig, popped) {
		t.Fatal("Audio in GroupVoiceSession should be scrambled before Codec2 transmission")
	}

	// 4. Test cycling scrambler modes in Secret Group (Off -> Deep -> Female -> Off)
	cycled1 := sess.CycleScramblerMode()
	if cycled1 != voice.ScramblerFemale || sess.GetState().ScramblerMode != voice.ScramblerFemale {
		t.Fatalf("Expected cycled to 'female', got %s", cycled1)
	}

	cycled2 := sess.CycleScramblerMode()
	if cycled2 != voice.ScramblerOff || sess.GetState().ScramblerMode != voice.ScramblerOff {
		t.Fatalf("Expected cycled to 'off', got %s", cycled2)
	}
}

