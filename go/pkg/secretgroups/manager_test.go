package secretgroups

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"nostr_bbs/pkg/crypto"
	"nostr_bbs/pkg/crypto/padding"
	"nostr_bbs/pkg/models"
	"nostr_bbs/pkg/storage"
	"nostr_bbs/pkg/voice"
)

func generateTestKeyPair() (privHex, pubHex string) {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	pub, _ := crypto.PubKeyGen(b)
	return hex.EncodeToString(b), hex.EncodeToString(pub)
}

func TestCryptoBasics(t *testing.T) {
	secret, err := GenerateMasterSecret()
	if err != nil {
		t.Fatalf("failed to generate master secret: %v", err)
	}
	if len(secret) != 32 {
		t.Fatalf("expected 32 bytes, got %d", len(secret))
	}

	gid := DeriveGroupID(secret)
	if len(gid) != 64 {
		t.Fatalf("expected 64-char hex group id, got %s", gid)
	}

	// Test sliding epoch topics (past 30 days through tomorrow = 32 dates)
	now := time.Now()
	topics := ComputeEpochTopics(secret, now)
	if len(topics) != 32 {
		t.Fatalf("expected 32 sliding epoch topics, got %d", len(topics))
	}

	// Test AES-GCM envelope encryption/decryption
	key := DeriveGroupEncryptionKey(secret, "msg")
	plaintext := []byte("Zero-knowledge sovereign group message!")
	encrypted, err := EncryptGroupPayload(key, plaintext)
	if err != nil {
		t.Fatalf("encryption failed: %v", err)
	}

	decrypted, err := DecryptGroupPayload(key, encrypted)
	if err != nil {
		t.Fatalf("decryption failed: %v", err)
	}

	if !bytes.Equal(plaintext, decrypted) {
		t.Fatalf("decrypted text mismatch: got %s, want %s", string(decrypted), string(plaintext))
	}

	// Tampering test: modify 1 byte
	encrypted[len(encrypted)-1] ^= 0xFF
	if _, err := DecryptGroupPayload(key, encrypted); err == nil {
		t.Fatalf("expected decryption error on tampered ciphertext")
	}
}

func TestManagerLifecycleAndMessaging(t *testing.T) {
	tmpDir, err := os.MkdirTemp("", "sg_test_*")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(tmpDir)

	alicePriv, alicePub := generateTestKeyPair()
	bobPriv, bobPub := generateTestKeyPair()

	var eventBus []*models.Event
	publishFn := func(ev *models.Event) error {
		eventBus = append(eventBus, ev)
		return nil
	}

	aliceMgr := NewManager(tmpDir, "alice", alicePriv, alicePub, "Alice", publishFn)
	bobMgr := NewManager(tmpDir, "bob", bobPriv, bobPub, "Bob", publishFn)

	// 1. Alice creates group
	group, err := aliceMgr.CreateGroup("Operation Sovereign")
	if err != nil {
		t.Fatalf("failed to create group: %v", err)
	}

	if group.Title != "Operation Sovereign" {
		t.Fatalf("group title mismatch: %s", group.Title)
	}

	// 2. Alice invites Bob
	err = aliceMgr.InviteMember(group.ID, bobPub)
	if err != nil {
		t.Fatalf("failed to invite Bob: %v", err)
	}

	if len(eventBus) == 0 {
		t.Fatalf("expected gift wrap invite event on event bus")
	}

	inviteEvent := eventBus[len(eventBus)-1]
	bobPrivBytes, _ := hex.DecodeString(bobPriv)

	// Bob receives and unwraps gift wrap
	senderPK, rumor, err := crypto.UnwrapGift(bobPrivBytes, inviteEvent)
	if err != nil {
		t.Fatalf("Bob failed to unwrap gift: %v", err)
	}

	if senderPK != alicePub {
		t.Fatalf("sender mismatch: expected %s, got %s", alicePub, senderPK)
	}

	joined := bobMgr.HandleIncomingGiftWrap(senderPK, rumor)
	if !joined {
		t.Fatalf("Bob failed to handle incoming invite")
	}

	bobGroup := bobMgr.GetGroup(group.ID)
	if bobGroup == nil {
		t.Fatalf("Bob does not have group %s", group.ID)
	}
	if bobGroup.Title != "Operation Sovereign" {
		t.Fatalf("Bob group title mismatch: %s", bobGroup.Title)
	}

	// 3. Bob sends message to group
	eventBus = nil
	bobMsg, err := bobMgr.SendMessage(group.ID, "Greetings from Bob!")
	if err != nil {
		t.Fatalf("Bob failed to send message: %v", err)
	}
	if bobMsg.Text != "Greetings from Bob!" {
		t.Fatalf("unexpected message text: %s", bobMsg.Text)
	}

	if len(eventBus) == 0 {
		t.Fatalf("expected message event on event bus")
	}
	msgEvent := eventBus[0]

	// Alice processes incoming event
	msgChan := make(chan *GroupMessage, 1)
	aliceMgr.SetCallbacks(func(m *GroupMessage) {
		msgChan <- m
	}, nil, nil)

	processed := aliceMgr.HandleIncomingEvent(msgEvent)
	if !processed {
		t.Fatalf("Alice failed to process Bob's message event")
	}

	var aliceReceived *GroupMessage
	select {
	case aliceReceived = <-msgChan:
	case <-time.After(2 * time.Second):
		t.Fatalf("Alice callback did not receive message within timeout")
	}
	if aliceReceived.Text != "Greetings from Bob!" {
		t.Fatalf("Alice received text mismatch: %s", aliceReceived.Text)
	}
	if aliceReceived.SenderNick != "Bob" {
		t.Fatalf("Alice received sender nick mismatch: %s", aliceReceived.SenderNick)
	}
	if aliceReceived.IsSelf {
		t.Fatalf("Alice should not flag Bob's message as IsSelf")
	}

	// 4. Simulate app restart for Bob (reload manager from disk)
	bobMgrRestart := NewManager(tmpDir, "bob", bobPriv, bobPub, "Bob", publishFn)
	bobRestartGroup := bobMgrRestart.GetGroup(group.ID)
	if bobRestartGroup == nil {
		t.Fatalf("Bob restarted manager should have loaded group %s", group.ID)
	}
	bobMsgs := bobMgrRestart.GetMessages(group.ID)
	if len(bobMsgs) != 2 {
		t.Fatalf("Bob restarted manager should retain 2 messages (welcome + sent), got %d", len(bobMsgs))
	}
	if bobMsgs[len(bobMsgs)-1].Text != "Greetings from Bob!" {
		t.Fatalf("Bob message text corrupted across restart: %s", bobMsgs[len(bobMsgs)-1].Text)
	}

	// 5. Simulate app restart for Alice (reload manager from disk)
	aliceMgrRestart := NewManager(tmpDir, "alice", alicePriv, alicePub, "Alice", publishFn)
	aliceRestartGroup := aliceMgrRestart.GetGroup(group.ID)
	if aliceRestartGroup == nil {
		t.Fatalf("Alice restarted manager should have loaded group %s", group.ID)
	}
	aliceMsgs := aliceMgrRestart.GetMessages(group.ID)
	if len(aliceMsgs) != 1 {
		t.Fatalf("Alice restarted manager should retain 1 received message, got %d", len(aliceMsgs))
	}
	if aliceMsgs[0].Text != "Greetings from Bob!" {
		t.Fatalf("Alice message text corrupted across restart: %s", aliceMsgs[0].Text)
	}
}

func TestManagerFileStreaming(t *testing.T) {
	tmpDir, err := os.MkdirTemp("", "sg_file_test_*")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(tmpDir)

	alicePriv, alicePub := generateTestKeyPair()
	bobPriv, bobPub := generateTestKeyPair()

	var eventBus []*models.Event
	publishFn := func(ev *models.Event) error {
		eventBus = append(eventBus, ev)
		return nil
	}

	aliceMgr := NewManager(tmpDir, "alice", alicePriv, alicePub, "Alice", publishFn)
	bobMgr := NewManager(tmpDir, "bob", bobPriv, bobPub, "Bob", publishFn)

	group, _ := aliceMgr.CreateGroup("File Sharing Room")
	_ = aliceMgr.InviteMember(group.ID, bobPub)
	inviteEv := eventBus[len(eventBus)-1]

	bobPrivBytes, _ := hex.DecodeString(bobPriv)
	senderPK, rumor, _ := crypto.UnwrapGift(bobPrivBytes, inviteEv)
	bobMgr.HandleIncomingGiftWrap(senderPK, rumor)

	// Create test file (35 KB, spans multiple 16KB chunks)
	testFilePath := filepath.Join(tmpDir, "secret_payload.bin")
	testData := make([]byte, 35*1024)
	for i := range testData {
		testData[i] = byte(i % 251)
	}
	if err := os.WriteFile(testFilePath, testData, 0644); err != nil {
		t.Fatal(err)
	}

	eventBus = nil
	fileMsg, err := aliceMgr.SendFile(group.ID, testFilePath, nil)
	if err != nil {
		t.Fatalf("failed to send file stream: %v", err)
	}
	if fileMsg.Attachment == nil {
		t.Fatalf("expected file attachment notice")
	}

	// Bob processes all broadcast events (chunks + file notice message)
	for _, ev := range eventBus {
		bobMgr.HandleIncomingEvent(ev)
	}

	// Verify Bob does NOT have Alice's local path before download
	bobMsgs := bobMgr.GetMessages(group.ID)
	if len(bobMsgs) == 0 || bobMsgs[len(bobMsgs)-1].Attachment == nil {
		t.Fatalf("Bob missing file message")
	}
	if bobMsgs[len(bobMsgs)-1].Attachment.LocalPath != "" {
		t.Fatalf("Bob should not have LocalPath before downloading, got %s", bobMsgs[len(bobMsgs)-1].Attachment.LocalPath)
	}

	// Bob downloads file
	saveDir := filepath.Join(tmpDir, "bob_downloads")
	downloadedPath, err := bobMgr.DownloadFile(group.ID, fileMsg.Attachment.StreamID, saveDir)
	if err != nil {
		t.Fatalf("Bob failed to download file: %v", err)
	}

	downloadedData, err := os.ReadFile(downloadedPath)
	if err != nil {
		t.Fatalf("failed to read downloaded file: %v", err)
	}

	if !bytes.Equal(testData, downloadedData) {
		t.Fatalf("downloaded data does not match original sent data")
	}

	// Verify Bob now has LocalPath pointing to downloadedPath
	bobMsgsAfter := bobMgr.GetMessages(group.ID)
	if bobMsgsAfter[len(bobMsgsAfter)-1].Attachment.LocalPath != downloadedPath {
		t.Fatalf("Bob should have downloadedPath in LocalPath, got %s", bobMsgsAfter[len(bobMsgsAfter)-1].Attachment.LocalPath)
	}

	// Test os.Stat validation: remove file and verify GetMessages clears LocalPath
	_ = os.Remove(downloadedPath)
	bobMsgsRemoved := bobMgr.GetMessages(group.ID)
	if bobMsgsRemoved[len(bobMsgsRemoved)-1].Attachment.LocalPath != "" {
		t.Fatalf("Bob LocalPath should be cleared when file is deleted on disk, got %s", bobMsgsRemoved[len(bobMsgsRemoved)-1].Attachment.LocalPath)
	}
}

func TestGroupVoiceConference(t *testing.T) {
	secret, _ := GenerateMasterSecret()
	aliceVoice, err := NewGroupVoiceSession("test_grp", "Test Group", secret, "Alice", "pk_alice")
	if err != nil {
		t.Fatalf("failed to create Alice voice: %v", err)
	}

	bobVoice, err := NewGroupVoiceSession("test_grp", "Test Group", secret, "Bob", "pk_bob")
	if err != nil {
		t.Fatalf("failed to create Bob voice: %v", err)
	}

	// Generate 16-bit 16kHz PCM audio frame (1920 samples = 120ms = 3840 bytes)
	pcm := make([]byte, 3840)
	for i := 0; i < len(pcm)/2; i++ {
		val := int16(8000.0 * math.Sin(2.0*math.Pi*440.0*float64(i)/16000.0))
		pcm[i*2] = byte(val)
		pcm[i*2+1] = byte(val >> 8)
	}

	// Alice encodes outgoing frame
	encPacket, err := aliceVoice.EncodeOutgoingFrame(pcm)
	if err != nil {
		t.Fatalf("failed to encode outgoing frame: %v", err)
	}

	// Alice processes her own packet -> MUST be suppressed (no echo)
	suppressed, _ := aliceVoice.ProcessIncomingFrame(aliceVoice.SpeakerID, "Alice", "pk_alice", encPacket)
	if suppressed != nil {
		t.Fatalf("Alice should have suppressed her own voice packet!")
	}

	// Bob processes Alice's packet -> MUST decode successfully
	decodedPCM, err := bobVoice.ProcessIncomingFrame(aliceVoice.SpeakerID, "Alice", "pk_alice", encPacket)
	if err != nil {
		t.Fatalf("Bob failed to process Alice's frame: %v", err)
	}
	if len(decodedPCM) == 0 {
		t.Fatalf("Bob decoded empty PCM")
	}

	// Bob deduplication check: duplicate frame should return nil
	dupPCM, err := bobVoice.ProcessIncomingFrame(aliceVoice.SpeakerID, "Alice", "pk_alice", encPacket)
	if err != nil || dupPCM != nil {
		t.Fatalf("expected duplicate packet to be dropped by deduplicator")
	}

	// Test In-Band FEC recovery:
	// Alice produces frame 2 (which gets dropped in transit)
	_, err = aliceVoice.EncodeOutgoingFrame(pcm)
	if err != nil {
		t.Fatalf("failed to encode frame 2: %v", err)
	}
	// Alice produces frame 3 (which carries frame 2 as in-band FEC)
	encPacket3, err := aliceVoice.EncodeOutgoingFrame(pcm)
	if err != nil {
		t.Fatalf("failed to encode frame 3: %v", err)
	}

	// Bob misses frame 2! Receives frame 3 directly:
	decoded3, err := bobVoice.ProcessIncomingFrame(aliceVoice.SpeakerID, "Alice", "pk_alice", encPacket3)
	if err != nil || len(decoded3) == 0 {
		t.Fatalf("Bob failed to process frame 3 with FEC: %v", err)
	}

	// Send additional frames to fill the 120ms (3840 bytes) jitter cushion watermark
	for i := 4; i <= 8; i++ {
		enc, _ := aliceVoice.EncodeOutgoingFrame(pcm)
		bobVoice.ProcessIncomingFrame(aliceVoice.SpeakerID, "Alice", "pk_alice", enc)
	}

	// Verify Bob's PopPlaybackPCM plays recovered and buffered frames!
	popped := bobVoice.PopPlaybackPCM(2560)
	if len(popped) == 0 {
		t.Fatalf("Bob PopPlaybackPCM returned empty audio after reaching jitter buffer watermark")
	}

	// Multi-speaker mixing test:
	// Charlie joins and also speaks:
	charlieVoice, err := NewGroupVoiceSession("test_grp", "Test Group", secret, "Charlie", "pk_charlie")
	if err != nil {
		t.Fatalf("failed to create Charlie voice: %v", err)
	}
	for i := 0; i < 7; i++ {
		encC, _ := charlieVoice.EncodeOutgoingFrame(pcm)
		bobVoice.ProcessIncomingFrame(charlieVoice.SpeakerID, "Charlie", "pk_charlie", encC)
		encA, _ := aliceVoice.EncodeOutgoingFrame(pcm)
		bobVoice.ProcessIncomingFrame(aliceVoice.SpeakerID, "Alice", "pk_alice", encA)
	}

	mixed := bobVoice.PopPlaybackPCM(1280)
	if len(mixed) == 0 {
		t.Fatalf("Bob failed to pop mixed multi-speaker audio")
	}

	// Verify Bob's UI state shows real speaker nicks and active speaker!
	bobSt := bobVoice.GetState()
	if !strings.Contains(bobSt.ActiveSpeaker, "Alice") && !strings.Contains(bobSt.ActiveSpeaker, "Charlie") {
		t.Fatalf("Expected Bob state ActiveSpeaker to contain Alice or Charlie, got: %q", bobSt.ActiveSpeaker)
	}
	if strings.Contains(bobSt.ActiveSpeaker, "Member") {
		t.Fatalf("ActiveSpeaker should not contain generic Member: got %q", bobSt.ActiveSpeaker)
	}
}

func TestVoiceRoomRouteNegotiationAndMigration(t *testing.T) {
	aliceDir := t.TempDir()
	bobDir := t.TempDir()

	aliceSec, alicePub := generateTestKeyPair()
	bobSec, bobPub := generateTestKeyPair()

	var alicePublished []*models.Event
	var aliceMu sync.Mutex
	alicePubFn := func(ev *models.Event) error {
		aliceMu.Lock()
		alicePublished = append(alicePublished, ev)
		aliceMu.Unlock()
		return nil
	}
	var bobPublished []*models.Event
	var bobMu sync.Mutex
	bobPubFn := func(ev *models.Event) error {
		bobMu.Lock()
		bobPublished = append(bobPublished, ev)
		bobMu.Unlock()
		return nil
	}

	aliceMgr := NewManager(aliceDir, "alice", aliceSec, alicePub, "Alice", alicePubFn)
	bobMgr := NewManager(bobDir, "bob", bobSec, bobPub, "Bob", bobPubFn)

	aliceMgr.SetVoiceRelayTransport(func(ev *models.Event, primary, backup, dual string) {}, func() (string, string) {
		return "wss://relay1.example.com", "wss://relay2.example.com"
	})
	bobMgr.SetVoiceRelayTransport(func(ev *models.Event, primary, backup, dual string) {}, func() (string, string) {
		return "wss://relay-default.com", ""
	})

	group, err := aliceMgr.CreateGroup("Test Voice Route")
	if err != nil {
		t.Fatal(err)
	}
	err = aliceMgr.InviteMember(group.ID, bobPub)
	if err != nil {
		t.Fatal(err)
	}

	var inviteEv *models.Event
	aliceMu.Lock()
	if len(alicePublished) > 0 {
		inviteEv = alicePublished[len(alicePublished)-1]
	}
	aliceMu.Unlock()
	if inviteEv == nil {
		t.Fatalf("expected invite event on event bus")
	}

	bobPrivBytes, _ := hex.DecodeString(bobSec)
	senderPK, rumor, err := crypto.UnwrapGift(bobPrivBytes, inviteEv)
	if err != nil {
		t.Fatalf("Bob failed to unwrap gift: %v", err)
	}
	bobMgr.HandleIncomingGiftWrap(senderPK, rumor)

	// Alice joins voice -> becomes Host and selects relay1 and relay2
	aliceSess, err := aliceMgr.JoinVoice(group.ID)
	if err != nil {
		t.Fatalf("Alice failed to join voice: %v", err)
	}
	defer aliceSess.Close()

	if !aliceSess.IsHost {
		t.Fatalf("Alice should be room host")
	}
	if aliceSess.PrimaryRelay != "wss://relay1.example.com" || aliceSess.BackupRelay != "wss://relay2.example.com" {
		t.Fatalf("Alice relays mismatch: got %s, %s", aliceSess.PrimaryRelay, aliceSess.BackupRelay)
	}

	// Bob joins voice
	bobSess, err := bobMgr.JoinVoice(group.ID)
	if err != nil {
		t.Fatalf("Bob failed to join voice: %v", err)
	}
	defer bobSess.Close()

	// Simulate Alice's route event arriving at Bob
	aliceMu.Lock()
	var routeEv *models.Event
	for _, ev := range alicePublished {
		if ev.Kind == KindSecretGroupMessage {
			routeEv = ev
			break
		}
	}
	aliceMu.Unlock()

	if routeEv == nil {
		t.Fatalf("Alice should have published a route announcement event")
	}

	handled := bobMgr.HandleIncomingEvent(routeEv)
	if !handled {
		t.Fatalf("Bob failed to handle Alice's route event")
	}

	// Verify Bob adopted Alice's Primary and Backup relays
	st := bobSess.GetState()
	if st.PrimaryRelay != "wss://relay1.example.com" || st.BackupRelay != "wss://relay2.example.com" {
		t.Fatalf("Bob did not adopt Alice's route: got Primary=%s, Backup=%s", st.PrimaryRelay, st.BackupRelay)
	}
	if st.IsHost {
		t.Fatalf("Bob should not be host after receiving Alice's route")
	}

	// Test Alice triggers migration when relay1 is rate-limited:
	aliceMgr.SetVoiceRelayTransport(func(ev *models.Event, primary, backup, dual string) {}, func() (string, string) {
		return "wss://relay3-fast.com", "wss://relay2.example.com"
	})
	aliceMgr.HandleRelayRateLimit("wss://relay1.example.com", "rate-limited: slow down")

	if aliceSess.PrimaryRelay != "wss://relay3-fast.com" {
		t.Fatalf("Alice failed to migrate PrimaryRelay: got %s", aliceSess.PrimaryRelay)
	}
	if aliceSess.OldPrimaryRelay != "wss://relay1.example.com" {
		t.Fatalf("Alice failed to record OldPrimaryRelay for Make-Before-Break: got %s", aliceSess.OldPrimaryRelay)
	}
}

func TestSpeakerAudioPipelineFECAndDeduplication(t *testing.T) {
	pipe := NewSpeakerAudioPipeline("test_speaker")

	// Encode 3 frames of test audio
	var encState voice.ADPCMEncoderState
	pcm1 := make([]byte, 1280) // 40ms @ 16kHz 16-bit
	pcm2 := make([]byte, 1280)
	pcm3 := make([]byte, 1280)
	for i := range pcm1 {
		pcm1[i] = byte(i % 100)
		pcm2[i] = byte((i + 10) % 100)
		pcm3[i] = byte((i + 20) % 100)
	}

	adpcm1 := encState.Encode(pcm1)
	adpcm2 := encState.Encode(pcm2)
	adpcm3 := encState.Encode(pcm3)

	frame1 := &voice.VoiceFrame{
		Seq:     100,
		Primary: adpcm1,
	}

	frame2 := &voice.VoiceFrame{
		Seq:        101,
		Primary:    adpcm2,
		FECPayload: adpcm1,
	}

	frame3 := &voice.VoiceFrame{
		Seq:        102,
		Primary:    adpcm3,
		FECPayload: adpcm2,
	}

	// Frame 1 arrives
	out1 := pipe.PushFrame(frame1)
	if len(out1) != len(pcm1) {
		t.Fatalf("Expected %d bytes for frame 1, got %d", len(pcm1), len(out1))
	}

	// Frame 2 is dropped in transit across relays. Frame 3 arrives with In-band FEC for Frame 2!
	out3 := pipe.PushFrame(frame3)
	// out3 should contain BOTH recovered frame 2 and frame 3 = 1280 + 1280 = 2560 bytes
	if len(out3) != len(pcm2)+len(pcm3) {
		t.Fatalf("Expected FEC to recover lost frame 2; expected %d bytes, got %d", len(pcm2)+len(pcm3), len(out3))
	}

	// Now delayed Frame 2 arrives via secondary relay!
	// Deduplicator should catch it and return NIL, preventing duplicate playback and clicks!
	out2Late := pipe.PushFrame(frame2)
	if out2Late != nil {
		t.Fatalf("Delayed frame 2 should have been dropped by deduplicator, but got %d bytes", len(out2Late))
	}

	// And LastSeq should remain 102, not regressed by the late packet
	if pipe.LastSeq != 102 {
		t.Fatalf("LastSeq regressed by late packet: expected 102, got %d", pipe.LastSeq)
	}
}

func TestVoiceSpeakerNamesResolution(t *testing.T) {
	tempDir, err := os.MkdirTemp("", "sg_voice_names_test")
	if err != nil {
		t.Fatalf("failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tempDir)

	alicePriv, alicePub := generateTestKeyPair()
	bobPriv, bobPub := generateTestKeyPair()

	var aliceEvs []*models.Event
	var evMu sync.Mutex

	aliceMgr := NewManager(tempDir, "alice", alicePriv, alicePub, "Alice", func(ev *models.Event) error {
		evMu.Lock()
		aliceEvs = append(aliceEvs, ev)
		evMu.Unlock()
		return nil
	})

	bobMgr := NewManager(tempDir, "bob", bobPriv, bobPub, "Bob", func(ev *models.Event) error {
		return nil
	})

	// Setup group with Alice & Bob
	g, err := aliceMgr.CreateGroup("Team Chat")
	if err != nil {
		t.Fatalf("CreateGroup failed: %v", err)
	}
	secBytes, _ := hex.DecodeString(g.MasterSecretHex)

	bobMgr.mu.Lock()
	bobMgr.groups[g.ID] = &SecretGroup{
		ID:              g.ID,
		Title:           g.Title,
		MasterSecretHex: g.MasterSecretHex,
		Members: map[string]*GroupMember{
			alicePub: {PubKey: alicePub, Nick: "Alice"},
			bobPub:   {PubKey: bobPub, Nick: "Bob"},
		},
	}
	bobMgr.mu.Unlock()

	// Alice and Bob join voice
	aliceSess, err := aliceMgr.JoinVoice(g.ID)
	if err != nil {
		t.Fatalf("Alice JoinVoice failed: %v", err)
	}
	bobSess, err := bobMgr.JoinVoice(g.ID)
	if err != nil {
		t.Fatalf("Bob JoinVoice failed: %v", err)
	}

	// 1. Check Bob's initial state includes local speaker as "Bob (You)"
	initSt := bobSess.GetState()
	hasLocalBob := false
	for _, spk := range initSt.Speakers {
		if spk.Nick == "Bob (You)" {
			hasLocalBob = true
			break
		}
	}
	if !hasLocalBob {
		t.Fatalf("Bob's speakers list should include 'Bob (You)', got: %+v", initSt.Speakers)
	}

	// 2. Alice produces audio and transmits
	pcm := make([]byte, 3840)
	for i := range pcm {
		pcm[i] = byte((i*7)%250 + 1)
	}
	aliceSess.PushMicrophonePCM(pcm)

	// Wait for Alice's send loop to produce Kind 20006 event
	time.Sleep(200 * time.Millisecond)

	evMu.Lock()
	var voiceEv *models.Event
	for _, ev := range aliceEvs {
		if ev.Kind == KindSecretGroupVoice {
			voiceEv = ev
			break
		}
	}
	evMu.Unlock()

	if voiceEv == nil {
		t.Fatalf("Alice should have produced a KindSecretGroupVoice event")
	}

	// Verify voice event tags contain nick "Alice" and Alice's pubkey
	hasNickTag := false
	hasPTag := false
	for _, tag := range voiceEv.Tags {
		if len(tag) >= 2 {
			if tag[0] == "nick" && tag[1] == "Alice" {
				hasNickTag = true
			}
			if tag[0] == "p" && tag[1] == alicePub {
				hasPTag = true
			}
		}
	}
	if !hasNickTag {
		t.Fatalf("Voice event should carry 'nick' tag with 'Alice', tags: %v", voiceEv.Tags)
	}
	if !hasPTag {
		t.Fatalf("Voice event should carry 'p' tag with Alice's pubkey, tags: %v", voiceEv.Tags)
	}

	// 3. Bob receives Alice's voice event
	handled := bobMgr.HandleIncomingEvent(voiceEv)
	if !handled {
		t.Fatalf("Bob failed to handle Alice's voice event")
	}

	// Verify Bob's state now shows Alice as speaking
	bobSt := bobSess.GetState()
	if !strings.Contains(bobSt.ActiveSpeaker, "Alice") {
		t.Fatalf("Expected Bob ActiveSpeaker to show 'Alice', got: %q", bobSt.ActiveSpeaker)
	}
	if strings.Contains(bobSt.ActiveSpeaker, "Member") {
		t.Fatalf("ActiveSpeaker should not contain Member, got: %q", bobSt.ActiveSpeaker)
	}

	hasAliceSpeaker := false
	for _, spk := range bobSt.Speakers {
		if spk.Nick == "Alice" {
			hasAliceSpeaker = true
			break
		}
	}
	if !hasAliceSpeaker {
		t.Fatalf("Bob's speakers list should include 'Alice', got: %+v", bobSt.Speakers)
	}

	// 4. Bob speaks locally
	bobSess.PushMicrophonePCM(pcm)
	time.Sleep(50 * time.Millisecond)

	bobLocalSt := bobSess.GetState()
	if !strings.Contains(bobLocalSt.ActiveSpeaker, "Bob") {
		t.Fatalf("When Bob speaks, ActiveSpeaker should show 'Bob', got: %q", bobLocalSt.ActiveSpeaker)
	}
	if bobLocalSt.ActiveSpeaker == "You" {
		t.Fatalf("ActiveSpeaker should not just be You, got: %q", bobLocalSt.ActiveSpeaker)
	}

	_ = secBytes
}

func TestStickyKingPreventsMigrationFromSnortSocial(t *testing.T) {
	tmpDir, err := os.MkdirTemp("", "sg_test_king_*")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(tmpDir)

	alicePriv, alicePub := generateTestKeyPair()
	aliceMgr := NewManager(tmpDir, "alice", alicePriv, alicePub, "Alice", func(ev *models.Event) error { return nil })

	aliceMgr.SetVoiceRelayTransport(
		func(ev *models.Event, primary, backup, dual string) {},
		func() (string, string) {
			return "wss://relay.snort.social", "wss://purplerelay.com"
		},
	)
	aliceMgr.SetVoiceRoomRelayManager(
		func(topic, primary, backup string) {},
		func(topic string) {},
		func() map[string]int {
			return map[string]int{
				"wss://relay.snort.social":      80,
				"wss://other-faster-relay.com": 15,
			}
		},
		func(url string) bool { return true },
	)

	group, err := aliceMgr.CreateGroup("King Test Group")
	if err != nil {
		t.Fatal(err)
	}

	aliceSess, err := aliceMgr.JoinVoice(group.ID)
	if err != nil {
		t.Fatalf("Alice failed to join voice: %v", err)
	}
	defer aliceSess.Close()

	if aliceSess.PrimaryRelay != "wss://relay.snort.social" {
		t.Fatalf("Initial primary relay should be snort.social, got %s", aliceSess.PrimaryRelay)
	}

	// Change selectRelaysFn to suggest a candidate that has lower raw ping (15ms vs 80ms)
	aliceMgr.SetVoiceRelayTransport(
		func(ev *models.Event, primary, backup, dual string) {},
		func() (string, string) {
			return "wss://other-faster-relay.com", "wss://purplerelay.com"
		},
	)

	// Wait 1.5 seconds while monitor loop checks candidate
	time.Sleep(1500 * time.Millisecond)

	// Verify that Sticky King rule prevented migration away from snort.social
	if aliceSess.PrimaryRelay != "wss://relay.snort.social" {
		t.Fatalf("Sticky King violated: room migrated away from snort.social to %s", aliceSess.PrimaryRelay)
	}
}

func TestSecretGroups_PQC_InviteAndVoice(t *testing.T) {
	tmpDir, err := os.MkdirTemp("", "sg_pqc_test_*")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(tmpDir)

	alicePriv, alicePub := generateTestKeyPair()
	bobPriv, bobPub := generateTestKeyPair()

	alicePrivBytes, _ := hex.DecodeString(alicePriv)
	bobPrivBytes, _ := hex.DecodeString(bobPriv)

	_, _, err = crypto.DerivePQKeyPairFromSeed(alicePrivBytes)
	if err != nil {
		t.Fatalf("failed to derive Alice PQ key: %v", err)
	}

	bobPQDecap, bobPQEnc, err := crypto.DerivePQKeyPairFromSeed(bobPrivBytes)
	if err != nil {
		t.Fatalf("failed to derive Bob PQ key: %v", err)
	}

	var eventBus []*models.Event
	publishFn := func(ev *models.Event) error {
		eventBus = append(eventBus, ev)
		return nil
	}

	aliceMgr := NewManager(tmpDir, "alice", alicePriv, alicePub, "Alice", publishFn)
	bobMgr := NewManager(tmpDir, "bob", bobPriv, bobPub, "Bob", publishFn)

	// Configure Alice with Bob's PQ encapsulation key
	aliceMgr.SetPeerPQKeyGetter(func(pk string) []byte {
		if pk == bobPub {
			return bobPQEnc
		}
		return nil
	})

	// 1. Alice creates group
	group, err := aliceMgr.CreateGroup("Quantum Defense League")
	if err != nil {
		t.Fatalf("failed to create group: %v", err)
	}

	// 2. Alice invites Bob using PQC
	err = aliceMgr.InviteMember(group.ID, bobPub)
	if err != nil {
		t.Fatalf("failed to invite Bob with PQC: %v", err)
	}

	if len(eventBus) == 0 {
		t.Fatalf("expected gift wrap invite event")
	}

	inviteEv := eventBus[len(eventBus)-1]

	// Verify invite contains pq_ct tag (proof of ML-KEM-768 hybrid layer)
	hasPQCtTag := false
	for _, tag := range inviteEv.Tags {
		if len(tag) >= 2 && tag[0] == "pq_ct" && len(tag[1]) > 0 {
			hasPQCtTag = true
			break
		}
	}
	if !hasPQCtTag {
		t.Fatalf("expected invite event to have pq_ct tag for ML-KEM-768 hybrid encryption")
	}

	// 3. Bob unwraps with UnwrapGiftPQ
	senderPK, rumor, isPQC, err := crypto.UnwrapGiftPQ(bobPrivBytes, bobPQDecap, inviteEv)
	if err != nil {
		t.Fatalf("Bob failed to unwrap PQC gift: %v", err)
	}
	if !isPQC {
		t.Fatalf("expected isPQC to be true on unwrapped gift")
	}
	if senderPK != alicePub {
		t.Fatalf("sender mismatch: expected %s, got %s", alicePub, senderPK)
	}

	joined := bobMgr.HandleIncomingGiftWrap(senderPK, rumor, isPQC)
	if !joined {
		t.Fatalf("Bob failed to join group via PQC invite")
	}

	// Verify both Alice and Bob have IsPQC = true on the group
	aliceGroup := aliceMgr.GetGroup(group.ID)
	if aliceGroup == nil || !aliceGroup.IsPQC {
		t.Fatalf("Alice group should have IsPQC=true")
	}

	bobGroup := bobMgr.GetGroup(group.ID)
	if bobGroup == nil || !bobGroup.IsPQC {
		t.Fatalf("Bob group should have IsPQC=true")
	}

	// 4. Group Voice inherits IsPQC = true
	aliceSess, err := aliceMgr.JoinVoice(group.ID)
	if err != nil {
		t.Fatalf("Alice failed to join voice: %v", err)
	}
	defer aliceSess.Close()

	if !aliceSess.IsPQC {
		t.Fatalf("Alice voice session should have IsPQC=true")
	}
	st := aliceSess.GetState()
	if !st.IsPQC {
		t.Fatalf("Alice voice state should have IsPQC=true")
	}

	bobSess, err := bobMgr.JoinVoice(group.ID)
	if err != nil {
		t.Fatalf("Bob failed to join voice: %v", err)
	}
	defer bobSess.Close()

	if !bobSess.IsPQC {
		t.Fatalf("Bob voice session should have IsPQC=true")
	}
	bobSt := bobSess.GetState()
	if !bobSt.IsPQC {
		t.Fatalf("Bob voice state should have IsPQC=true")
	}
}

func TestLeaveGroupAndPreventResurrection(t *testing.T) {
	tmpDir, err := os.MkdirTemp("", "sg_leave_test_*")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(tmpDir)

	alicePriv, alicePub := generateTestKeyPair()
	bobPriv, bobPub := generateTestKeyPair()

	var eventBus []*models.Event
	publishFn := func(ev *models.Event) error {
		eventBus = append(eventBus, ev)
		return nil
	}

	aliceMgr := NewManager(tmpDir, "alice", alicePriv, alicePub, "Alice", publishFn)
	bobMgr := NewManager(tmpDir, "bob", bobPriv, bobPub, "Bob", publishFn)

	// 1. Alice creates group and invites Bob
	group, err := aliceMgr.CreateGroup("Secret Group A3")
	if err != nil {
		t.Fatalf("failed to create group: %v", err)
	}

	err = aliceMgr.InviteMember(group.ID, bobPub)
	if err != nil {
		t.Fatalf("failed to invite Bob: %v", err)
	}

	if len(eventBus) == 0 {
		t.Fatalf("expected invite event on event bus")
	}
	inviteEvent := eventBus[len(eventBus)-1]
	bobPrivBytes, _ := hex.DecodeString(bobPriv)

	senderPK, rumor, err := crypto.UnwrapGift(bobPrivBytes, inviteEvent)
	if err != nil {
		t.Fatalf("failed to unwrap gift: %v", err)
	}

	// 2. Bob joins the group
	joined := bobMgr.HandleIncomingGiftWrap(senderPK, rumor)
	if !joined {
		t.Fatalf("Bob failed to join group")
	}
	if bobMgr.GetGroup(group.ID) == nil {
		t.Fatalf("Bob should have group before leaving")
	}

	// 3. Bob leaves the group
	time.Sleep(10 * time.Millisecond)
	err = bobMgr.LeaveGroup(group.ID)
	if err != nil {
		t.Fatalf("Bob LeaveGroup failed: %v", err)
	}
	if bobMgr.GetGroup(group.ID) != nil {
		t.Fatalf("Bob should not have group after leaving")
	}
	if !bobMgr.HasLeftGroup(group.ID) {
		t.Fatalf("Bob manager should have recorded tombstone for left group")
	}

	// 4. Relay replays the old invite gift-wrap to Bob
	suppressed := bobMgr.HandleIncomingGiftWrap(senderPK, rumor)
	if !suppressed {
		t.Fatalf("HandleIncomingGiftWrap should return true (handled/suppressed) for replayed invite")
	}
	if bobMgr.GetGroup(group.ID) != nil {
		t.Fatalf("Replayed invite resurrected the left group in Bob's manager!")
	}

	// 5. Bob restarts the GUI / client (fresh Manager instance from disk storage)
	bobMgrRestart := NewManager(tmpDir, "bob", bobPriv, bobPub, "Bob", publishFn)
	if bobMgrRestart.GetGroup(group.ID) != nil {
		t.Fatalf("Group was reloaded from disk after restart although Bob left it")
	}
	if !bobMgrRestart.HasLeftGroup(group.ID) {
		t.Fatalf("Bob restarted manager should preserve tombstone in left_secret_groups_bob.json")
	}

	// Relay delivers old gift-wrap again after restart
	suppressedRestart := bobMgrRestart.HandleIncomingGiftWrap(senderPK, rumor)
	if !suppressedRestart {
		t.Fatalf("HandleIncomingGiftWrap should return true for replayed invite on restarted manager")
	}
	if bobMgrRestart.GetGroup(group.ID) != nil {
		t.Fatalf("Old invite resurrected group after restart!")
	}

	// 6. Alice re-invites Bob with a fresh invite created in the future
	eventBus = nil
	time.Sleep(1100 * time.Millisecond)
	err = aliceMgr.InviteMember(group.ID, bobPub)
	if err != nil {
		t.Fatalf("Alice failed to re-invite Bob: %v", err)
	}
	freshInviteEv := eventBus[len(eventBus)-1]
	freshSenderPK, freshRumor, err := crypto.UnwrapGift(bobPrivBytes, freshInviteEv)
	if err != nil {
		t.Fatalf("failed to unwrap fresh invite: %v", err)
	}

	freshJoined := bobMgrRestart.HandleIncomingGiftWrap(freshSenderPK, freshRumor)
	if !freshJoined {
		t.Fatalf("Bob failed to accept fresh re-invitation created after leaving")
	}
	if bobMgrRestart.GetGroup(group.ID) == nil {
		t.Fatalf("Bob should have joined group after receiving fresh invitation")
	}
	if bobMgrRestart.HasLeftGroup(group.ID) {
		t.Fatalf("Tombstone should have been cleared after accepting fresh re-invitation")
	}
}

func TestSecretGroupsDeterministicOrder(t *testing.T) {
	tmpDir, err := os.MkdirTemp("", "sg_order_test_*")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(tmpDir)

	priv, pub := generateTestKeyPair()
	mgr := NewManager(tmpDir, "test_user", priv, pub, "Tester", func(ev *models.Event) error { return nil })

	// Create 5 groups with staggered timestamps
	titles := []string{"Gamma", "Alpha", "Beta", "Zeta", "Delta"}
	var created []*SecretGroup
	baseTime := time.Now().Unix() - 100
	for i, title := range titles {
		g, err := mgr.CreateGroup(title)
		if err != nil {
			t.Fatalf("CreateGroup failed: %v", err)
		}
		mgr.mu.Lock()
		g.CreatedAt = baseTime + int64(i*10)
		g.LastMessageTS = g.CreatedAt
		mgr.mu.Unlock()
		created = append(created, g)
	}

	// 1. Verify 100 consecutive calls to ListGroups() return the exact same order
	initialList := mgr.ListGroups()
	if len(initialList) != len(titles) {
		t.Fatalf("Expected %d groups, got %d", len(titles), len(initialList))
	}
	initialOrderIDs := make([]string, len(initialList))
	for i, g := range initialList {
		initialOrderIDs[i] = g.ID
	}

	for iter := 0; iter < 100; iter++ {
		curList := mgr.ListGroups()
		for i, g := range curList {
			if g.ID != initialOrderIDs[i] {
				t.Fatalf("Iteration %d: secret group jumped! Expected group %s at index %d, got %s",
					iter, initialOrderIDs[i], i, g.ID)
			}
		}
	}

	// 2. Send message in "Beta": should bump "Beta" to top of idle groups
	betaGroup := mgr.GetGroup(created[2].ID)
	if betaGroup == nil {
		t.Fatalf("Beta group not found")
	}
	_, err = mgr.SendMessage(betaGroup.ID, "Hello Beta")
	if err != nil {
		t.Fatalf("SendMessage failed: %v", err)
	}

	bumpedList := mgr.ListGroups()
	if bumpedList[0].ID != betaGroup.ID {
		t.Fatalf("Expected Beta (%s) to be first after message, got %s (%s)",
			betaGroup.ID, bumpedList[0].ID, bumpedList[0].Title)
	}

	// 3. Set unread on "Alpha": should prioritize unread groups
	alphaGroup := mgr.GetGroup(created[1].ID)
	mgr.mu.Lock()
	alphaGroup.UnreadCount = 3
	mgr.mu.Unlock()

	unreadList := mgr.ListGroups()
	if unreadList[0].ID != alphaGroup.ID {
		t.Fatalf("Expected Alpha with unread messages to be first, got %s", unreadList[0].Title)
	}

	// 4. Set active voice on "Zeta": active voice room should be highest priority
	zetaGroup := mgr.GetGroup(created[3].ID)
	mgr.mu.Lock()
	zetaGroup.IsActiveVoice = true
	mgr.mu.Unlock()

	voiceList := mgr.ListGroups()
	if voiceList[0].ID != zetaGroup.ID {
		t.Fatalf("Expected Zeta with active voice to be at top, got %s", voiceList[0].Title)
	}

	// 5. Verify stability again across 50 calls in this state
	stableVoiceOrder := make([]string, len(voiceList))
	for i, g := range voiceList {
		stableVoiceOrder[i] = g.ID
	}
	for iter := 0; iter < 50; iter++ {
		curList := mgr.ListGroups()
		for i, g := range curList {
			if g.ID != stableVoiceOrder[i] {
				t.Fatalf("Voice state iteration %d: secret group jumped! Expected %s, got %s",
					iter, stableVoiceOrder[i], g.ID)
			}
		}
	}
}

func TestSecretGroupRekeyOnMemberLeave(t *testing.T) {
	tmpDir, err := os.MkdirTemp("", "sg_rekey_test_*")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(tmpDir)

	alicePriv, alicePub := generateTestKeyPair()
	bobPriv, bobPub := generateTestKeyPair()
	charliePriv, charliePub := generateTestKeyPair()

	var eventBus []*models.Event
	var busMu sync.Mutex
	publishFn := func(ev *models.Event) error {
		busMu.Lock()
		eventBus = append(eventBus, ev)
		busMu.Unlock()
		return nil
	}

	aliceMgr := NewManager(tmpDir, "alice", alicePriv, alicePub, "Alice", publishFn)
	bobMgr := NewManager(tmpDir, "bob", bobPriv, bobPub, "Bob", publishFn)
	charlieMgr := NewManager(tmpDir, "charlie", charliePriv, charliePub, "Charlie", publishFn)

	// 1. Alice creates group
	group, err := aliceMgr.CreateGroup("Top Secret Cell")
	if err != nil {
		t.Fatalf("failed to create group: %v", err)
	}
	origSecretHex := group.MasterSecretHex

	// 2. Alice invites Bob and Charlie
	_ = aliceMgr.InviteMember(group.ID, bobPub)
	_ = aliceMgr.InviteMember(group.ID, charliePub)

	bobPrivBytes, _ := hex.DecodeString(bobPriv)
	charliePrivBytes, _ := hex.DecodeString(charliePriv)

	// Bob joins
	for _, ev := range eventBus {
		if spk, rumor, err := crypto.UnwrapGift(bobPrivBytes, ev); err == nil {
			bobMgr.HandleIncomingGiftWrap(spk, rumor)
		}
	}
	// Charlie joins
	for _, ev := range eventBus {
		if spk, rumor, err := crypto.UnwrapGift(charliePrivBytes, ev); err == nil {
			charlieMgr.HandleIncomingGiftWrap(spk, rumor)
		}
	}

	aliceGroup0 := aliceMgr.GetGroup(group.ID)
	bobGroup := bobMgr.GetGroup(group.ID)
	if bobGroup == nil || bobGroup.MasterSecretHex != aliceGroup0.MasterSecretHex {
		t.Fatalf("Bob failed to sync group secret after 3rd member invite")
	}
	charlieGroup := charlieMgr.GetGroup(group.ID)
	if charlieGroup == nil || charlieGroup.MasterSecretHex != aliceGroup0.MasterSecretHex {
		t.Fatalf("Charlie failed to sync group secret after invite")
	}
	_ = origSecretHex

	// 3. Bob sends message in Generation 0
	busMu.Lock()
	eventBus = nil
	busMu.Unlock()

	gen0Msg, err := bobMgr.SendMessage(group.ID, "Message in Gen 0")
	if err != nil {
		t.Fatalf("failed to send Gen 0 message: %v", err)
	}
	_ = gen0Msg

	busMu.Lock()
	gen0Ev := eventBus[0]
	eventBus = nil
	busMu.Unlock()

	// Alice and Charlie receive and decrypt gen0 message
	if !aliceMgr.HandleIncomingEvent(gen0Ev) {
		t.Fatalf("Alice should have processed Gen 0 message")
	}
	if !charlieMgr.HandleIncomingEvent(gen0Ev) {
		t.Fatalf("Charlie should have processed Gen 0 message")
	}

	// 4. Charlie leaves the group
	err = charlieMgr.LeaveGroup(group.ID)
	if err != nil {
		t.Fatalf("Charlie LeaveGroup failed: %v", err)
	}
	if charlieMgr.GetGroup(group.ID) != nil {
		t.Fatalf("Group should be deleted locally for Charlie after leaving")
	}

	// 5. Alice executes RekeyGroupOnMemberLeave excluding Charlie
	err = aliceMgr.RekeyGroupOnMemberLeave(group.ID, charliePub)
	if err != nil {
		t.Fatalf("RekeyGroupOnMemberLeave failed: %v", err)
	}

	// Verify Alice's group is now Generation 2 (Gen 1 on 3rd member invite, Gen 2 on leave) with new secret
	aliceGroup := aliceMgr.GetGroup(group.ID)
	if aliceGroup.Generation != 2 {
		t.Fatalf("Alice generation should be 2, got %d", aliceGroup.Generation)
	}
	if aliceGroup.MasterSecretHex == origSecretHex {
		t.Fatalf("Alice master secret was not rotated!")
	}
	if len(aliceGroup.OldSecrets) != 2 || aliceGroup.OldSecrets[0] != origSecretHex {
		t.Fatalf("Alice OldSecrets should contain original and Gen 1 secrets: %v", aliceGroup.OldSecrets)
	}
	if _, stillMember := aliceGroup.Members[charliePub]; stillMember {
		t.Fatalf("Charlie should be removed from Alice's group members")
	}

	// 6. Bob receives Rekey Gift Wrap from event bus
	busMu.Lock()
	rekeyEvents := append([]*models.Event{}, eventBus...)
	eventBus = nil
	busMu.Unlock()

	bobReceivedRekey := false
	for _, ev := range rekeyEvents {
		if spk, rumor, err := crypto.UnwrapGift(bobPrivBytes, ev); err == nil {
			if bobMgr.HandleIncomingGiftWrap(spk, rumor) {
				bobReceivedRekey = true
			}
		}
	}
	if !bobReceivedRekey {
		t.Fatalf("Bob should have processed rekey gift wrap")
	}

	// Verify Bob's group is now Generation 2 and has matching new secret and old secret
	bobGroupUpdated := bobMgr.GetGroup(group.ID)
	if bobGroupUpdated.Generation != 2 {
		t.Fatalf("Bob generation should be 2, got %d", bobGroupUpdated.Generation)
	}
	if bobGroupUpdated.MasterSecretHex != aliceGroup.MasterSecretHex {
		t.Fatalf("Bob master secret does not match Alice's new secret!")
	}
	if len(bobGroupUpdated.OldSecrets) == 0 || bobGroupUpdated.OldSecrets[0] != origSecretHex {
		t.Fatalf("Bob OldSecrets should contain orig secret, got %v", bobGroupUpdated.OldSecrets)
	}

	// 7. Alice sends a new message in Generation 1
	gen1Msg, err := aliceMgr.SendMessage(group.ID, "Top secret Gen 1 intel!")
	if err != nil {
		t.Fatalf("Alice failed to send Gen 1 message: %v", err)
	}
	_ = gen1Msg

	busMu.Lock()
	gen1Ev := eventBus[0]
	busMu.Unlock()

	// Bob successfully handles and decrypts Gen 1 message
	if !bobMgr.HandleIncomingEvent(gen1Ev) {
		t.Fatalf("Bob should have processed Gen 1 message")
	}
	bobMsgs := bobMgr.GetMessages(group.ID)
	lastBobMsg := bobMsgs[len(bobMsgs)-1]
	if lastBobMsg.Text != "Top secret Gen 1 intel!" {
		t.Fatalf("Bob decrypted message mismatch: %s", lastBobMsg.Text)
	}

	// Charlie (who was excluded) MUST NOT be able to decrypt Gen 1 message!
	origSecBytes, _ := hex.DecodeString(origSecretHex)
	origMsgKey := DeriveGroupEncryptionKey(origSecBytes, "msg")
	rawEnc, err := base64.StdEncoding.DecodeString(gen1Ev.Content)
	if err == nil {
		_, decErr := DecryptGroupPayload(origMsgKey, rawEnc)
		if decErr == nil {
			t.Fatalf("SECURITY VIOLATION: Charlie was able to decrypt Gen 1 message with old master secret!")
		}
	}

	// 8. Bob re-verifies historical Gen 0 message is still decryptable via OldSecrets
	if !bobMgr.HandleIncomingEvent(gen0Ev) {
		t.Fatalf("Bob should still be able to recognize/decrypt Gen 0 message via OldSecrets")
	}
}

func TestSecretGroupInviteWithNickAndWelcomeMessage(t *testing.T) {
	tmpDir, err := os.MkdirTemp("", "sg_nick_invite_test_*")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(tmpDir)

	alicePriv, alicePub := generateTestKeyPair()
	bobPriv, bobPub := generateTestKeyPair()

	var eventBus []*models.Event
	publishFn := func(ev *models.Event) error {
		eventBus = append(eventBus, ev)
		return nil
	}

	var bobNotifiedMsg *GroupMessage
	var bobNotifyMu sync.Mutex

	aliceMgr := NewManager(tmpDir, "alice", alicePriv, alicePub, "Alice", publishFn)
	bobMgr := NewManager(tmpDir, "bob", bobPriv, bobPub, "Bob", publishFn)

	// Set nickname resolver on Alice
	aliceMgr.SetPubKeyResolver(func(target string) string {
		if strings.EqualFold(target, "Bob") {
			return bobPub
		}
		return ""
	})
	aliceMgr.SetNickResolver(func(pk string) string {
		if pk == bobPub {
			return "Bob"
		}
		if pk == alicePub {
			return "Alice"
		}
		return ""
	})

	bobMgr.SetCallbacks(func(msg *GroupMessage) {
		bobNotifyMu.Lock()
		bobNotifiedMsg = msg
		bobNotifyMu.Unlock()
	}, nil, nil)

	// 1. Alice creates group
	group, err := aliceMgr.CreateGroup("Alpha Group")
	if err != nil {
		t.Fatalf("CreateGroup failed: %v", err)
	}

	// 2. Alice invites Bob by nickname "Bob"
	err = aliceMgr.InviteMember(group.ID, "Bob")
	if err != nil {
		t.Fatalf("InviteMember by nick failed: %v", err)
	}

	if len(eventBus) == 0 {
		t.Fatalf("expected invite event on event bus")
	}
	inviteEv := eventBus[len(eventBus)-1]

	// 3. Bob unwraps and handles incoming gift wrap
	bobPrivBytes, _ := hex.DecodeString(bobPriv)
	senderPK, rumor, err := crypto.UnwrapGift(bobPrivBytes, inviteEv)
	if err != nil {
		t.Fatalf("Bob failed to unwrap invite gift: %v", err)
	}

	handled := bobMgr.HandleIncomingGiftWrap(senderPK, rumor)
	if !handled {
		t.Fatalf("Bob failed to handle incoming invite")
	}

	// 4. Verify Bob's state
	bg := bobMgr.GetGroup(group.ID)
	if bg == nil {
		t.Fatalf("Bob did not acquire group %s", group.ID)
	}
	if bg.UnreadCount != 1 {
		t.Fatalf("Expected UnreadCount 1 on Bob's group, got %d", bg.UnreadCount)
	}
	if len(bg.Messages) != 1 {
		t.Fatalf("Expected 1 welcome message on Bob's group, got %d", len(bg.Messages))
	}
	welcome := bg.Messages[0]
	if !strings.Contains(welcome.Text, "Invitation to secret group") {
		t.Fatalf("Unexpected welcome message text: %q", welcome.Text)
	}

	// 5. Verify Bob was notified via callback
	var notified *GroupMessage
	for i := 0; i < 30; i++ {
		bobNotifyMu.Lock()
		notified = bobNotifiedMsg
		bobNotifyMu.Unlock()
		if notified != nil {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if notified == nil {
		t.Fatalf("Bob was not notified via SetMessageNotifier on invite arrival!")
	}
	if notified.ID != welcome.ID {
		t.Fatalf("Notified message ID mismatch: %s vs %s", notified.ID, welcome.ID)
	}
}

func TestSecretGroupInviteWithPaddedPayloadAndNoDeadlock(t *testing.T) {
	tmpDir, err := os.MkdirTemp("", "sg_pad_test_*")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(tmpDir)

	alicePriv, alicePub := generateTestKeyPair()
	bobPriv, bobPub := generateTestKeyPair()

	publishFn := func(ev *models.Event) error {
		return nil
	}

	aliceMgr := NewManager(tmpDir, "alice", alicePriv, alicePub, "Alice", publishFn)
	bobMgr := NewManager(tmpDir, "bob", bobPriv, bobPub, "Bob", publishFn)

	// Simulate a client mutex to verify no AB-BA deadlock between Manager.mu and Client.mu
	var simulatedClientMu sync.RWMutex
	bobMgr.SetNickResolver(func(pk string) string {
		simulatedClientMu.RLock()
		defer simulatedClientMu.RUnlock()
		if pk == alicePub {
			return "Alice"
		}
		return "Unknown"
	})

	group, err := aliceMgr.CreateGroup("Padded Security Group")
	if err != nil {
		t.Fatalf("CreateGroup failed: %v", err)
	}

	// Create an invite payload
	payload := GroupInvitePayload{
		Type:            InvitePayloadType,
		GroupID:         group.ID,
		Title:           group.Title,
		MasterSecretHex: group.MasterSecretHex,
		InviterNick:     "", // Empty to force resolveNickFn invocation
		InviterPK:       alicePub,
		CreatedAt:       time.Now().Unix(),
		IsPQC:           true,
	}
	rawJSON, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}

	// Apply binary padding to payload
	paddedBytes, err := padding.PadPayload(rawJSON)
	if err != nil {
		t.Fatalf("PadPayload failed: %v", err)
	}

	rumor := &models.Event{
		Kind:      models.KIND_RUMOR,
		PubKey:    alicePub,
		CreatedAt: time.Now().Unix(),
		Content:   string(paddedBytes),
	}

	// Run concurrent client mutex locking to test deadlock resilience
	done := make(chan bool)
	go func() {
		for i := 0; i < 50; i++ {
			simulatedClientMu.Lock()
			time.Sleep(1 * time.Millisecond)
			simulatedClientMu.Unlock()
		}
		done <- true
	}()

	handled := bobMgr.HandleIncomingGiftWrap(alicePub, rumor, true)
	if !handled {
		t.Fatalf("HandleIncomingGiftWrap failed for padded payload")
	}

	<-done

	bg := bobMgr.GetGroup(group.ID)
	if bg == nil {
		t.Fatalf("Bob did not receive padded group invite")
	}
	if !bg.IsPQC {
		t.Errorf("Expected IsPQC true on Bob's group")
	}
	if len(bg.Messages) == 0 {
		t.Fatalf("Expected welcome invite message on Bob's group")
	}
	if !strings.Contains(bg.Messages[0].Text, "Alice") {
		t.Errorf("Expected inviter nick 'Alice' resolved in welcome message, got %q", bg.Messages[0].Text)
	}
}

func TestManagerLegacyAltPathsAlwaysCleaned(t *testing.T) {
	baseDir := t.TempDir()
	oldBase := storage.GetBaseDataDir()
	storage.SetBaseDataDir(baseDir)
	defer storage.SetBaseDataDir(oldBase)

	oldKey := storage.GetGlobalDatabaseKey()
	defer storage.SetGlobalDatabaseKey(oldKey)
	storage.SetGlobalDatabaseKey("5555555555555555555555555555555555555555555555555555555555555555")

	netDir := filepath.Join(baseDir, "networks", "custom_net")
	if err := os.MkdirAll(netDir, 0700); err != nil {
		t.Fatalf("MkdirAll failed: %v", err)
	}

	privBytes := make([]byte, 32)
	privBytes[0] = 7
	privHex := hex.EncodeToString(privBytes)
	pubBytes, _ := crypto.PubKeyGen(privBytes)
	pubHex := hex.EncodeToString(pubBytes)

	// Pre-populate encrypted DB with one group ("g_db")
	dbPath := filepath.Join(netDir, "nostr_alice.db")
	sdb, err := storage.OpenSQLiteDB(dbPath)
	if err != nil {
		t.Fatalf("OpenSQLiteDB failed: %v", err)
	}
	if err := sdb.SaveSecretGroupsJSON("alice", map[string]string{
		"g_db": `{"id":"g_db","title":"FromDB","master_secret_hex":"1111"}`,
	}); err != nil {
		t.Fatalf("SaveSecretGroupsJSON failed: %v", err)
	}
	_ = sdb.Close()

	// Leave an older root-level legacy JSON in baseDir (a legacyAltPath) with "g_alt" + ".tmp"
	altSG := filepath.Join(baseDir, "secret_groups_alice.json")
	altSGTmp := altSG + ".tmp"
	if err := os.WriteFile(altSG, []byte(`[{"id":"g_alt","title":"FromAlt","master_secret_hex":"2222"}]`), 0600); err != nil {
		t.Fatalf("write altSG failed: %v", err)
	}
	if err := os.WriteFile(altSGTmp, []byte(`[{"id":"g_alt","title":"FromAlt","master_secret_hex":"2222"}]`), 0600); err != nil {
		t.Fatalf("write altSGTmp failed: %v", err)
	}

	// NewManager on netDir should load g_db from SQLite AND still merge & zeroize+remove altSG
	mgr := NewManager(netDir, "alice", privHex, pubHex, "Alice", nil)
	if mgr.GetGroup("g_db") == nil {
		t.Fatalf("expected g_db to be loaded from SQLite")
	}
	if mgr.GetGroup("g_alt") == nil {
		t.Fatalf("expected g_alt to be merged from legacyAltPaths even though DB already had g_db")
	}
	if _, err := os.Stat(altSG); !os.IsNotExist(err) {
		t.Fatalf("expected %s to be zeroized and removed", altSG)
	}
	if _, err := os.Stat(altSGTmp); !os.IsNotExist(err) {
		t.Fatalf("expected %s to be zeroized and removed", altSGTmp)
	}
}

func TestSecretGroupMigrationAndFullLifecycle(t *testing.T) {
	baseDir := t.TempDir()
	oldBase := storage.GetBaseDataDir()
	storage.SetBaseDataDir(baseDir)
	defer storage.SetBaseDataDir(oldBase)

	oldKey := storage.GetGlobalDatabaseKey()
	defer storage.SetGlobalDatabaseKey(oldKey)
	storage.SetGlobalDatabaseKey("6666666666666666666666666666666666666666666666666666666666666666")
	_ = storage.GetAndClearSecurityUpgradeNotice() // clear any prior notice

	netDir := filepath.Join(baseDir, "networks", models.BBS_NETWORK_TAG)
	if err := os.MkdirAll(netDir, 0700); err != nil {
		t.Fatalf("MkdirAll failed: %v", err)
	}

	alicePriv, alicePub := generateTestKeyPair()
	bobPriv, bobPub := generateTestKeyPair()

	// Create existing profile DB (simulating previous app version before secret_groups migration)
	dbPath := filepath.Join(netDir, "nostr_alice.db")
	sdb, err := storage.OpenSQLiteDB(dbPath)
	if err != nil {
		t.Fatalf("OpenSQLiteDB failed: %v", err)
	}
	_ = sdb.SaveProfileConfig(models.ProfileConfig{
		Nickname: "Alice",
		PrivHex:  alicePriv,
		PubHex:   alicePub,
	}, "alice")
	_ = sdb.Close()

	sec1Bytes, _ := GenerateMasterSecret()
	sec1Hex := hex.EncodeToString(sec1Bytes)
	oldSecBytes, _ := GenerateMasterSecret()
	oldSecHex := hex.EncodeToString(oldSecBytes)

	// Legacy secret_groups_alice.json with full state (members, messages, generation, old_secrets, is_pqc)
	legacyGroups := []*SecretGroup{
		{
			ID:              "grp_legacy_1",
			Title:           "Alpha Ops",
			MasterSecretHex: sec1Hex,
			CreatedAt:       1700000000,
			CreatedBy:       alicePub,
			IsPQC:           true,
			Generation:      2,
			OldSecrets:      []string{oldSecHex},
			Members: map[string]*GroupMember{
				alicePub: {PubKey: alicePub, Nick: "Alice", JoinedAt: 1700000000, Role: "admin"},
				bobPub:   {PubKey: bobPub, Nick: "Bob", JoinedAt: 1700000005, Role: "member"},
			},
			Messages: []*GroupMessage{
				{
					ID:         "msg_old_1",
					GroupID:    "grp_legacy_1",
					SenderPK:   alicePub,
					SenderNick: "Alice",
					Text:       "Legacy message before upgrade",
					Timestamp:  1700000010,
					IsSelf:     true,
				},
			},
		},
	}
	legacyJSON, err := json.Marshal(legacyGroups)
	if err != nil {
		t.Fatalf("marshal legacyGroups failed: %v", err)
	}
	sgPath := filepath.Join(netDir, "secret_groups_alice.json")
	if err := os.WriteFile(sgPath, legacyJSON, 0600); err != nil {
		t.Fatalf("write sgPath failed: %v", err)
	}
	lsPath := filepath.Join(netDir, "left_secret_groups_alice.json")
	if err := os.WriteFile(lsPath, []byte(`{"grp_left_old":1700000099}`), 0600); err != nil {
		t.Fatalf("write lsPath failed: %v", err)
	}

	// 1. Run startup sweep (as called by SetGlobalDatabaseKey / NewEngine)
	storage.PurgeLegacyPlaintextSecrets(baseDir)

	// Verify SecurityUpgradeNotice was recorded
	notice := storage.GetAndClearSecurityUpgradeNotice()
	if !strings.Contains(notice, "alice") {
		t.Fatalf("expected SecurityUpgradeNotice mentioning 'alice', got: %q", notice)
	}
	// Verify plaintext files were removed
	if _, err := os.Stat(sgPath); !os.IsNotExist(err) {
		t.Fatalf("expected %s to be removed", sgPath)
	}
	if _, err := os.Stat(lsPath); !os.IsNotExist(err) {
		t.Fatalf("expected %s to be removed", lsPath)
	}

	// 2. Initialize Managers for Alice (after migration) and Bob
	var busMu sync.Mutex
	var bus []*models.Event
	aliceMgr := NewManager(netDir, "alice", alicePriv, alicePub, "Alice", func(ev *models.Event) error {
		busMu.Lock()
		bus = append(bus, ev)
		busMu.Unlock()
		return nil
	})
	g := aliceMgr.GetGroup("grp_legacy_1")
	if g == nil {
		t.Fatalf("migrated group grp_legacy_1 missing after NewManager")
	}
	if g.Title != "Alpha Ops" || g.MasterSecretHex != sec1Hex || g.Generation != 2 || !g.IsPQC {
		t.Fatalf("migrated group fields corrupted: %+v", g)
	}
	if len(g.OldSecrets) != 1 || g.OldSecrets[0] != oldSecHex {
		t.Fatalf("migrated OldSecrets mismatch: %+v", g.OldSecrets)
	}
	if len(g.Members) != 2 || len(g.Messages) != 1 || g.Messages[0].Text != "Legacy message before upgrade" {
		t.Fatalf("migrated members/messages mismatch: members=%d msgs=%d", len(g.Members), len(g.Messages))
	}

	// 3. Verify Alice can send a new encrypted message and Bob can decrypt it
	bobDir := t.TempDir()
	bobMgr := NewManager(bobDir, "bob", bobPriv, bobPub, "Bob", nil)
	bobMgr.ImportGroup(&SecretGroup{
		ID:              "grp_legacy_1",
		Title:           "Alpha Ops",
		MasterSecretHex: sec1Hex,
		CreatedAt:       1700000000,
		CreatedBy:       alicePub,
		Members:         g.Members,
	})

	if _, err := aliceMgr.SendMessage("grp_legacy_1", "Post-migration encrypted message"); err != nil {
		t.Fatalf("Alice SendMessage after migration failed: %v", err)
	}
	busMu.Lock()
	if len(bus) == 0 {
		busMu.Unlock()
		t.Fatalf("expected published Nostr event")
	}
	sentEv := bus[0]
	busMu.Unlock()

	if !bobMgr.HandleIncomingEvent(sentEv) {
		t.Fatalf("Bob failed to decrypt Alice's post-migration group message")
	}
	bobMsgs := bobMgr.GetMessages("grp_legacy_1")
	if len(bobMsgs) == 0 || bobMsgs[len(bobMsgs)-1].Text != "Post-migration encrypted message" {
		t.Fatalf("Bob received unexpected messages: %+v", bobMsgs)
	}

	// 4. Restart Alice's Manager and verify encrypted SQLite persistence
	aliceMgr2 := NewManager(netDir, "alice", alicePriv, alicePub, "Alice", nil)
	g2 := aliceMgr2.GetGroup("grp_legacy_1")
	if g2 == nil || len(g2.Messages) != 2 || g2.Messages[1].Text != "Post-migration encrypted message" {
		t.Fatalf("expected persisted post-migration message after restart, got: %+v", g2)
	}
}

func TestPeriodicEpochRekeyConfigAndMetadataRoundTrip(t *testing.T) {
	dir := t.TempDir()
	priv, pub := generateTestKeyPair()
	mgr := NewManager(dir, "alice", priv, pub, "Alice", nil)

	maxAge, maxMsgs, grace := mgr.GetPeriodicRekeyConfig()
	if maxAge != DefaultEpochMaxAge || maxMsgs != DefaultEpochMaxMessages || grace != DefaultGraceWindow {
		t.Fatalf("unexpected defaults: age=%v msgs=%d grace=%v", maxAge, maxMsgs, grace)
	}

	mgr.SetPeriodicRekeyConfig(12*time.Hour, 50, 36*time.Hour)
	maxAge, maxMsgs, grace = mgr.GetPeriodicRekeyConfig()
	if maxAge != 12*time.Hour || maxMsgs != 50 || grace != 36*time.Hour {
		t.Fatalf("unexpected overrides: age=%v msgs=%d grace=%v", maxAge, maxMsgs, grace)
	}

	g, err := mgr.CreateGroup("PCS RoundTrip")
	if err != nil {
		t.Fatalf("CreateGroup failed: %v", err)
	}
	if g.EpochStartedAt == 0 {
		t.Fatalf("expected EpochStartedAt to be initialized")
	}

	// Simulate archived grace secret + message count and reload from encrypted storage
	mgr.mu.Lock()
	g.EpochMsgCount = 42
	archiveSecretLocked(g, "deadbeef00000000000000000000000000000000000000000000000000000001", 1700000100)
	mgr.mu.Unlock()
	if err := mgr.Save(); err != nil {
		t.Fatalf("Save failed: %v", err)
	}

	mgr2 := NewManager(dir, "alice", priv, pub, "Alice", nil)
	g2 := mgr2.GetGroup(g.ID)
	if g2 == nil {
		t.Fatalf("group missing after reload")
	}
	if g2.EpochMsgCount != 42 || g2.EpochStartedAt != g.EpochStartedAt {
		t.Fatalf("epoch metadata mismatch after reload: count=%d started=%d", g2.EpochMsgCount, g2.EpochStartedAt)
	}
	if len(g2.GraceSecrets) != 1 || g2.GraceSecrets[0].SupersededAt != 1700000100 {
		t.Fatalf("GraceSecrets mismatch after reload: %+v", g2.GraceSecrets)
	}
}

func TestPeriodicEpochRekeyTimeAndConcurrency(t *testing.T) {
	dir := t.TempDir()
	alicePriv, alicePub := generateTestKeyPair()
	bobPriv, bobPub := generateTestKeyPair()

	var busMu sync.Mutex
	var bus []*models.Event
	mgr := NewManager(dir, "alice", alicePriv, alicePub, "Alice", func(ev *models.Event) error {
		busMu.Lock()
		bus = append(bus, ev)
		busMu.Unlock()
		return nil
	})
	// Non-initiator Bob should NOT trigger rekey
	bobDir := t.TempDir()
	bobMgr := NewManager(bobDir, "bob", bobPriv, bobPub, "Bob", nil)

	now := time.Unix(1700000000, 0)
	mgr.nowFn = func() time.Time { return now }

	g, err := mgr.CreateGroup("Time Rekey Group")
	if err != nil {
		t.Fatalf("CreateGroup failed: %v", err)
	}
	mgr.mu.Lock()
	g.Members[bobPub] = &GroupMember{PubKey: bobPub, Nick: "Bob", JoinedAt: now.Unix(), Role: "member"}
	origSecret := g.MasterSecretHex
	mgr.mu.Unlock()

	// Seed Bob with identical group state (Bob is NOT creator/initiator)
	bobMgr.mu.Lock()
	bobMgr.groups[g.ID] = &SecretGroup{
		ID:              g.ID,
		Title:           g.Title,
		MasterSecretHex: origSecret,
		CreatedAt:       now.Unix(),
		CreatedBy:       alicePub,
		EpochStartedAt:  now.Unix(),
		Members:         g.Members,
	}
	bobMgr.mu.Unlock()
	bobMgr.nowFn = func() time.Time { return now.Add(25 * time.Hour) }

	if rotated, err := bobMgr.MaybePeriodicRekey(g.ID); err != nil || rotated {
		t.Fatalf("non-initiator Bob should not rotate epoch: rotated=%v err=%v", rotated, err)
	}

	// Before 24h, Alice should not rotate
	if rotated, err := mgr.MaybePeriodicRekey(g.ID); err != nil || rotated {
		t.Fatalf("should not rotate before EpochMaxAge: rotated=%v err=%v", rotated, err)
	}

	// Advance clock by 24h+1s and invoke MaybePeriodicRekey concurrently from 8 goroutines
	now = now.Add(24*time.Hour + time.Second)
	var wg sync.WaitGroup
	var rotCount int
	var rotMu sync.Mutex
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if rot, err := mgr.MaybePeriodicRekey(g.ID); err == nil && rot {
				rotMu.Lock()
				rotCount++
				rotMu.Unlock()
			}
		}()
	}
	wg.Wait()

	if rotCount != 1 {
		t.Fatalf("expected exactly 1 rotation under concurrent calls, got %d", rotCount)
	}
	if g.Generation != 1 || g.MasterSecretHex == origSecret {
		t.Fatalf("expected Generation 1 and new MasterSecretHex")
	}

	// Verify Bob receives rekey with ExcludedPK == ""
	busMu.Lock()
	evs := append([]*models.Event{}, bus...)
	busMu.Unlock()
	if len(evs) != 1 {
		t.Fatalf("expected 1 rekey Gift Wrap for Bob, got %d", len(evs))
	}
	bobPrivBytes, _ := hex.DecodeString(bobPriv)
	spk, rumor, err := crypto.UnwrapGift(bobPrivBytes, evs[0])
	if err != nil {
		t.Fatalf("Bob failed to unwrap periodic rekey: %v", err)
	}
	if !bobMgr.HandleIncomingGiftWrap(spk, rumor) {
		t.Fatalf("Bob failed to process periodic rekey payload")
	}
	bg := bobMgr.GetGroup(g.ID)
	if bg.Generation != 1 || bg.MasterSecretHex != g.MasterSecretHex {
		t.Fatalf("Bob did not sync to Generation 1")
	}
}

func TestPeriodicEpochGraceWindowAndIntegration(t *testing.T) {
	aliceDir := t.TempDir()
	bobDir := t.TempDir()
	alicePriv, alicePub := generateTestKeyPair()
	bobPriv, bobPub := generateTestKeyPair()
	bobPrivBytes, _ := hex.DecodeString(bobPriv)

	var busMu sync.Mutex
	var bus []*models.Event
	aliceMgr := NewManager(aliceDir, "alice", alicePriv, alicePub, "Alice", func(ev *models.Event) error {
		busMu.Lock()
		bus = append(bus, ev)
		busMu.Unlock()
		return nil
	})
	bobMgr := NewManager(bobDir, "bob", bobPriv, bobPub, "Bob", func(ev *models.Event) error {
		busMu.Lock()
		bus = append(bus, ev)
		busMu.Unlock()
		return nil
	})

	now := time.Unix(1700000000, 0)
	aliceMgr.nowFn = func() time.Time { return now }
	bobMgr.nowFn = func() time.Time { return now }

	g, err := aliceMgr.CreateGroup("PCS Integration")
	if err != nil {
		t.Fatalf("CreateGroup failed: %v", err)
	}
	aliceMgr.mu.Lock()
	g.Members[bobPub] = &GroupMember{PubKey: bobPub, Nick: "Bob", JoinedAt: now.Unix(), Role: "member"}
	gen0Secret := g.MasterSecretHex
	aliceMgr.mu.Unlock()

	bobMgr.mu.Lock()
	bobMgr.groups[g.ID] = &SecretGroup{
		ID:              g.ID,
		Title:           g.Title,
		MasterSecretHex: gen0Secret,
		CreatedAt:       now.Unix(),
		CreatedBy:       alicePub,
		EpochStartedAt:  now.Unix(),
		Members:         map[string]*GroupMember{alicePub: g.Members[alicePub], bobPub: g.Members[bobPub]},
	}
	bobMgr.mu.Unlock()

	// Bob sends a Gen 0 message that will be delayed in-flight until after Alice rotates
	if _, err := bobMgr.SendMessage(g.ID, "Delayed Gen 0 message"); err != nil {
		t.Fatalf("Bob SendMessage failed: %v", err)
	}
	busMu.Lock()
	delayedGen0Ev := bus[0]
	bus = nil
	busMu.Unlock()

	// Alice sends 100 messages -> triggers automatic message-count PCS rekey to Generation 1
	for i := 0; i < DefaultEpochMaxMessages; i++ {
		if _, err := aliceMgr.SendMessage(g.ID, fmt.Sprintf("msg-%d", i)); err != nil {
			t.Fatalf("SendMessage %d failed: %v", i, err)
		}
	}
	if g.Generation != 1 {
		t.Fatalf("expected automatic rotation to Generation 1 after %d messages, got %d", DefaultEpochMaxMessages, g.Generation)
	}
	gen1Secret := g.MasterSecretHex
	if gen1Secret == gen0Secret {
		t.Fatalf("Generation 1 secret must differ from Generation 0")
	}

	// Deliver delayed Gen 0 message to Alice within 48h grace window -> must decrypt cleanly
	if !aliceMgr.HandleIncomingEvent(delayedGen0Ev) {
		t.Fatalf("Alice should decrypt delayed Gen 0 message within grace window")
	}

	// Deliver the Gen 1 rekey Gift Wrap to Bob
	busMu.Lock()
	var rekeyEv *models.Event
	for _, ev := range bus {
		if ev.Kind == models.KIND_GIFT_WRAP {
			rekeyEv = ev
		}
	}
	bus = nil
	busMu.Unlock()
	if rekeyEv == nil {
		t.Fatalf("expected Gift Wrap rekey event on bus")
	}
	spk, rumor, err := crypto.UnwrapGift(bobPrivBytes, rekeyEv)
	if err != nil || !bobMgr.HandleIncomingGiftWrap(spk, rumor) {
		t.Fatalf("Bob failed to process rekey Gift Wrap: %v", err)
	}

	// Verify Gen 1 message cannot be decrypted with Gen 0 secret (PCS key isolation)
	if _, err := aliceMgr.SendMessage(g.ID, "Post-rekey PCS secret"); err != nil {
		t.Fatalf("Alice Gen 1 SendMessage failed: %v", err)
	}
	busMu.Lock()
	gen1Ev := bus[0]
	busMu.Unlock()
	gen0Bytes, _ := hex.DecodeString(gen0Secret)
	rawGen1, _ := base64.StdEncoding.DecodeString(gen1Ev.Content)
	if _, err := DecryptGroupPayload(DeriveGroupEncryptionKey(gen0Bytes, "msg"), rawGen1); err == nil {
		t.Fatalf("Gen 0 compromised key MUST NOT decrypt Gen 1 message")
	}
	if !bobMgr.HandleIncomingEvent(gen1Ev) {
		t.Fatalf("Bob should decrypt Gen 1 message")
	}

	// Advance clock past 48h grace window and run PurgeExpiredGraceSecrets
	now = now.Add(49 * time.Hour)
	purged := aliceMgr.PurgeExpiredGraceSecrets()
	if purged != 1 {
		t.Fatalf("expected 1 purged grace secret, got %d", purged)
	}
	if len(g.GraceSecrets) != 0 || len(g.OldSecrets) != 0 {
		t.Fatalf("expected expired grace secrets to be removed, got grace=%d old=%d", len(g.GraceSecrets), len(g.OldSecrets))
	}
}

func TestFallbackRekeyWhenPrimaryOffline(t *testing.T) {
	alicePriv, alicePub := generateTestKeyPair()
	bobPriv, bobPub := generateTestKeyPair()

	now := time.Unix(1700000000, 0)
	var busMu sync.Mutex
	var bus []*models.Event

	aliceMgr := NewManager(t.TempDir(), "alice", alicePriv, alicePub, "Alice", nil)
	aliceMgr.nowFn = func() time.Time { return now }

	bobMgr := NewManager(t.TempDir(), "bob", bobPriv, bobPub, "Bob", func(ev *models.Event) error {
		busMu.Lock()
		bus = append(bus, ev)
		busMu.Unlock()
		return nil
	})
	bobMgr.nowFn = func() time.Time { return now }

	g, err := aliceMgr.CreateGroup("Fallback Group")
	if err != nil {
		t.Fatalf("CreateGroup failed: %v", err)
	}
	aliceMgr.mu.Lock()
	g.Members[bobPub] = &GroupMember{PubKey: bobPub, Nick: "Bob", JoinedAt: now.Unix(), Role: "member"}
	origSecret := g.MasterSecretHex
	aliceMgr.mu.Unlock()

	bobMgr.ImportGroup(&SecretGroup{
		ID:              g.ID,
		Title:           g.Title,
		MasterSecretHex: origSecret,
		CreatedAt:       now.Unix(),
		CreatedBy:       alicePub,
		EpochStartedAt:  now.Unix(),
		Members:         cloneMembersLocked(g.Members),
	})

	// At +25h (primary maxAge 24h + fallback grace 1h, not strictly exceeded), Bob still waits
	now = now.Add(25 * time.Hour)
	if rot, err := bobMgr.MaybePeriodicRekey(g.ID); err != nil || rot {
		t.Fatalf("expected Bob not to fallback-rekey at exact 25h boundary, got rot=%v err=%v", rot, err)
	}

	// At +25h+1s, Bob triggers fallback rekey
	now = now.Add(time.Second)
	rot, err := bobMgr.MaybePeriodicRekey(g.ID)
	if err != nil || !rot {
		t.Fatalf("expected Bob to trigger fallback rekey after 25h+1s, got rot=%v err=%v", rot, err)
	}

	bobGroup := bobMgr.GetGroup(g.ID)
	if bobGroup.Generation != 1 || bobGroup.MasterSecretHex == origSecret {
		t.Fatalf("expected Bob group to advance to Generation 1 with new secret")
	}

	// Verify message-count fallback (> 100 + 10 = 110)
	bobMgr.mu.Lock()
	bobGroup.EpochStartedAt = now.Unix()
	bobGroup.EpochMsgCount = 110
	bobMgr.mu.Unlock()
	if rot, err := bobMgr.MaybePeriodicRekey(g.ID); err != nil || rot {
		t.Fatalf("expected no fallback rekey at 110 messages, got rot=%v err=%v", rot, err)
	}
	bobMgr.mu.Lock()
	bobGroup.EpochMsgCount = 111
	bobMgr.mu.Unlock()
	if rot, err := bobMgr.MaybePeriodicRekey(g.ID); err != nil || !rot {
		t.Fatalf("expected fallback rekey at 111 messages, got rot=%v err=%v", rot, err)
	}
}

func TestConcurrentRekeyTieBreaker(t *testing.T) {
	alicePriv, alicePub := generateTestKeyPair()
	bobPriv, bobPub := generateTestKeyPair()
	carolPriv, carolPub := generateTestKeyPair()

	now := time.Unix(1700000000, 0)
	var busMu sync.Mutex
	var bobBus []*models.Event
	var carolBus []*models.Event

	aliceMgr := NewManager(t.TempDir(), "alice", alicePriv, alicePub, "Alice", nil)
	aliceMgr.nowFn = func() time.Time { return now }

	bobMgr := NewManager(t.TempDir(), "bob", bobPriv, bobPub, "Bob", func(ev *models.Event) error {
		busMu.Lock()
		bobBus = append(bobBus, ev)
		busMu.Unlock()
		return nil
	})
	bobMgr.nowFn = func() time.Time { return now }

	carolMgr := NewManager(t.TempDir(), "carol", carolPriv, carolPub, "Carol", func(ev *models.Event) error {
		busMu.Lock()
		carolBus = append(carolBus, ev)
		busMu.Unlock()
		return nil
	})
	carolMgr.nowFn = func() time.Time { return now }

	g, err := aliceMgr.CreateGroup("Concurrent Rekey Group")
	if err != nil {
		t.Fatalf("CreateGroup failed: %v", err)
	}
	aliceMgr.mu.Lock()
	g.Members[bobPub] = &GroupMember{PubKey: bobPub, Nick: "Bob", JoinedAt: now.Unix(), Role: "member"}
	g.Members[carolPub] = &GroupMember{PubKey: carolPub, Nick: "Carol", JoinedAt: now.Unix(), Role: "member"}
	origSecret := g.MasterSecretHex
	aliceMgr.mu.Unlock()

	for _, mgr := range []*Manager{bobMgr, carolMgr} {
		mgr.ImportGroup(&SecretGroup{
			ID:              g.ID,
			Title:           g.Title,
			MasterSecretHex: origSecret,
			CreatedAt:       now.Unix(),
			CreatedBy:       alicePub,
			EpochStartedAt:  now.Unix(),
			Members:         cloneMembersLocked(g.Members),
		})
	}

	// Advance past fallback grace window while Alice is offline; Bob and Carol both rotate at same timestamp
	now = now.Add(26 * time.Hour)
	if rot, err := bobMgr.MaybePeriodicRekey(g.ID); err != nil || !rot {
		t.Fatalf("Bob fallback rekey failed: rot=%v err=%v", rot, err)
	}
	if rot, err := carolMgr.MaybePeriodicRekey(g.ID); err != nil || !rot {
		t.Fatalf("Carol fallback rekey failed: rot=%v err=%v", rot, err)
	}

	bobSec := bobMgr.GetGroup(g.ID).MasterSecretHex
	carolSec := carolMgr.GetGroup(g.ID).MasterSecretHex
	if bobSec == carolSec {
		t.Fatalf("expected Bob and Carol to generate distinct secrets before convergence")
	}

	// Deliver Bob's rekey to Carol & Alice, and Carol's rekey to Bob & Alice via UnwrapGift + HandleIncomingGiftWrap
	alicePrivBytes, _ := hex.DecodeString(alicePriv)
	bobPrivBytes, _ := hex.DecodeString(bobPriv)
	carolPrivBytes, _ := hex.DecodeString(carolPriv)
	deliver := func(evs []*models.Event, recipPriv []byte, target *Manager) {
		for _, ev := range evs {
			if spk, rumor, err := crypto.UnwrapGift(recipPriv, ev); err == nil {
				target.HandleIncomingGiftWrap(spk, rumor)
			}
		}
	}
	deliver(bobBus, carolPrivBytes, carolMgr)
	deliver(bobBus, alicePrivBytes, aliceMgr)
	deliver(carolBus, bobPrivBytes, bobMgr)
	deliver(carolBus, alicePrivBytes, aliceMgr)

	expectedWinnerSec := bobSec
	if strings.ToLower(carolPub) < strings.ToLower(bobPub) {
		expectedWinnerSec = carolSec
	}

	for name, mgr := range map[string]*Manager{"alice": aliceMgr, "bob": bobMgr, "carol": carolMgr} {
		grp := mgr.GetGroup(g.ID)
		if grp.Generation != 1 {
			t.Fatalf("%s expected Generation 1, got %d", name, grp.Generation)
		}
		if grp.MasterSecretHex != expectedWinnerSec {
			t.Fatalf("%s did not converge on tie-breaker winner: got %s want %s", name, grp.MasterSecretHex, expectedWinnerSec)
		}
	}
}

func TestSenderChainRatchetAndFraming(t *testing.T) {
	epochRoot, err := GenerateMasterSecret()
	if err != nil {
		t.Fatalf("GenerateMasterSecret failed: %v", err)
	}
	topicSec := DeriveTopicSecret(epochRoot)
	hdrKey := DeriveHeaderKey(topicSec)
	chainA := DeriveInitialSenderChain(epochRoot, "aaaa")
	chainB := DeriveInitialSenderChain(epochRoot, "bbbb")

	if hex.EncodeToString(topicSec) == hex.EncodeToString(chainA) {
		t.Fatalf("TopicSecret and SenderChain must be domain-separated")
	}
	if hex.EncodeToString(chainA) == hex.EncodeToString(chainB) {
		t.Fatalf("SenderChains for distinct senders must differ")
	}

	msgKey0, chainA1, err := RatchetSenderChain(chainA)
	if err != nil {
		t.Fatalf("RatchetSenderChain step 0 failed: %v", err)
	}
	msgKey1, chainA2, err := RatchetSenderChain(chainA1)
	if err != nil {
		t.Fatalf("RatchetSenderChain step 1 failed: %v", err)
	}
	if hex.EncodeToString(msgKey0) == hex.EncodeToString(msgKey1) || hex.EncodeToString(chainA1) == hex.EncodeToString(chainA2) {
		t.Fatalf("ratchet steps must produce distinct message and chain keys")
	}

	// Verify Version 2 header+body sealing and opening
	hdr := RatchetMessageHeader{
		Version:    2,
		Generation: 3,
		SenderPK:   "aaaa",
		Step:       0,
	}
	plaintext := []byte(`{"text":"hello ratchet"}`)
	frame, err := SealRatchetedPayload(hdrKey, msgKey0, hdr, plaintext)
	if err != nil {
		t.Fatalf("SealRatchetedPayload failed: %v", err)
	}
	parsedHdr, encBody, ok := OpenRatchetedHeader(hdrKey, frame)
	if !ok {
		t.Fatalf("OpenRatchetedHeader failed")
	}
	if parsedHdr.Generation != 3 || parsedHdr.SenderPK != "aaaa" || parsedHdr.Step != 0 {
		t.Fatalf("unexpected parsed header: %+v", parsedHdr)
	}
	decrypted, err := DecryptGroupPayload(msgKey0, encBody)
	if err != nil || string(decrypted) != string(plaintext) {
		t.Fatalf("DecryptGroupPayload failed: err=%v got=%q", err, string(decrypted))
	}

	// Verify JSON persistence round-trip of SenderChains and SkippedMsgKeys
	dir := t.TempDir()
	priv, pub := generateTestKeyPair()
	mgr := NewManager(dir, "ratchet_persist", priv, pub, "Alice", nil)
	g, err := mgr.CreateGroup("Persist Ratchet")
	if err != nil {
		t.Fatalf("CreateGroup failed: %v", err)
	}
	mgr.mu.Lock()
	g.SenderChains = map[string]*SenderChainState{
		"aaaa": {Generation: 1, Step: 4, ChainKeyHex: hex.EncodeToString(chainA2)},
	}
	g.SkippedMsgKeys = []SkippedMsgKeyEntry{
		{Generation: 1, SenderPK: "aaaa", Step: 2, MsgKeyHex: hex.EncodeToString(msgKey0)},
	}
	mgr.mu.Unlock()
	if err := mgr.Save(); err != nil {
		t.Fatalf("Save failed: %v", err)
	}

	mgr2 := NewManager(dir, "ratchet_persist", priv, pub, "Alice", nil)
	g2 := mgr2.GetGroup(g.ID)
	if g2 == nil || g2.SenderChains["aaaa"] == nil || g2.SenderChains["aaaa"].Step != 4 {
		t.Fatalf("SenderChains did not survive reload: %+v", g2)
	}
	if len(g2.SkippedMsgKeys) != 1 || g2.SkippedMsgKeys[0].Step != 2 {
		t.Fatalf("SkippedMsgKeys did not survive reload: %+v", g2.SkippedMsgKeys)
	}
}

func TestEpochChainInit(t *testing.T) {
	alicePriv, alicePub := generateTestKeyPair()
	bobPriv, bobPub := generateTestKeyPair()

	var bus []*models.Event
	aliceMgr := NewManager(t.TempDir(), "alice", alicePriv, alicePub, "Alice", func(ev *models.Event) error {
		bus = append(bus, ev)
		return nil
	})
	bobMgr := NewManager(t.TempDir(), "bob", bobPriv, bobPub, "Bob", nil)

	g, err := aliceMgr.CreateGroup("Epoch Init Group")
	if err != nil {
		t.Fatalf("CreateGroup failed: %v", err)
	}
	if len(g.SenderChains) == 0 || g.SenderChains[strings.ToLower(alicePub)] == nil {
		t.Fatalf("expected CreateGroup to initialize SenderChains for creator")
	}

	if err := aliceMgr.InviteMember(g.ID, bobPub); err != nil {
		t.Fatalf("InviteMember failed: %v", err)
	}
	if g.SenderChains[strings.ToLower(bobPub)] == nil {
		t.Fatalf("expected InviteMember to initialize SenderChain for invitee")
	}
	bobPrivBytes, _ := hex.DecodeString(bobPriv)
	for _, ev := range bus {
		if spk, rumor, err := crypto.UnwrapGift(bobPrivBytes, ev); err == nil {
			bobMgr.HandleIncomingGiftWrap(spk, rumor)
		}
	}
	bg := bobMgr.GetGroup(g.ID)
	if bg == nil || len(bg.SenderChains) != 2 {
		t.Fatalf("expected Bob to receive aligned SenderChains on invite join, got %+v", bg)
	}

	// RekeyGroupOnMemberLeave should rotate TopicSecret and reset SenderChains for remaining members
	prevTopic := g.MasterSecretHex
	if err := aliceMgr.RekeyGroupOnMemberLeave(g.ID, bobPub); err != nil {
		t.Fatalf("RekeyGroupOnMemberLeave failed: %v", err)
	}
	if g.MasterSecretHex == prevTopic {
		t.Fatalf("expected TopicSecret/MasterSecretHex to rotate on leave")
	}
	if g.SenderChains[strings.ToLower(bobPub)] != nil {
		t.Fatalf("excluded member should not have a SenderChain in new epoch")
	}
	if g.SenderChains[strings.ToLower(alicePub)].Step != 0 {
		t.Fatalf("expected step reset to 0 on new epoch")
	}
}

func TestRatchetSendAndForwardSecrecy(t *testing.T) {
	alicePriv, alicePub := generateTestKeyPair()
	bobPriv, bobPub := generateTestKeyPair()

	var bus []*models.Event
	aliceMgr := NewManager(t.TempDir(), "alice", alicePriv, alicePub, "Alice", func(ev *models.Event) error {
		bus = append(bus, ev)
		return nil
	})
	bobMgr := NewManager(t.TempDir(), "bob", bobPriv, bobPub, "Bob", nil)

	g, err := aliceMgr.CreateGroup("FS Group")
	if err != nil {
		t.Fatalf("CreateGroup failed: %v", err)
	}
	if err := aliceMgr.InviteMember(g.ID, bobPub); err != nil {
		t.Fatalf("InviteMember failed: %v", err)
	}
	bobPrivBytes, _ := hex.DecodeString(bobPriv)
	for _, ev := range bus {
		if spk, rumor, err := crypto.UnwrapGift(bobPrivBytes, ev); err == nil {
			bobMgr.HandleIncomingGiftWrap(spk, rumor)
		}
	}
	bus = nil

	// Alice sends msg 0 and msg 1
	if _, err := aliceMgr.SendMessage(g.ID, "secret step 0"); err != nil {
		t.Fatalf("SendMessage 0 failed: %v", err)
	}
	if _, err := aliceMgr.SendMessage(g.ID, "secret step 1"); err != nil {
		t.Fatalf("SendMessage 1 failed: %v", err)
	}
	if len(bus) != 2 {
		t.Fatalf("expected 2 published message events, got %d", len(bus))
	}
	ev0, ev1 := bus[0], bus[1]

	// Bob decrypts msg 0 and msg 1
	if !bobMgr.HandleIncomingEvent(ev0) || !bobMgr.HandleIncomingEvent(ev1) {
		t.Fatalf("Bob failed to decrypt ratcheted messages")
	}

	// Snapshot Alice's state at step 2: compromising MasterSecretHex + SenderChains MUST NOT decrypt ev0
	snapGroup := &SecretGroup{
		ID:              g.ID,
		MasterSecretHex: g.MasterSecretHex,
		Generation:      g.Generation,
		SenderChains:    cloneSenderChainsLocked(g.SenderChains),
	}
	if snapGroup.SenderChains[strings.ToLower(alicePub)].Step != 2 {
		t.Fatalf("expected Alice chain step 2, got %d", snapGroup.SenderChains[strings.ToLower(alicePub)].Step)
	}
	raw0, _ := base64.StdEncoding.DecodeString(ev0.Content)
	topicBytes, _ := hex.DecodeString(snapGroup.MasterSecretHex)
	if _, _, _, _, _, err := decryptGroupEnvelopeLocked(snapGroup, topicBytes, raw0); err == nil {
		t.Fatalf("Forward Secrecy violated: state snapshot at step 2 decrypted step 0")
	}
}

func TestRatchetOutOfOrderAndBounds(t *testing.T) {
	alicePriv, alicePub := generateTestKeyPair()
	bobPriv, bobPub := generateTestKeyPair()

	var bus []*models.Event
	aliceMgr := NewManager(t.TempDir(), "alice", alicePriv, alicePub, "Alice", func(ev *models.Event) error {
		bus = append(bus, ev)
		return nil
	})
	bobMgr := NewManager(t.TempDir(), "bob", bobPriv, bobPub, "Bob", nil)

	g, err := aliceMgr.CreateGroup("OOO Group")
	if err != nil {
		t.Fatalf("CreateGroup failed: %v", err)
	}
	if err := aliceMgr.InviteMember(g.ID, bobPub); err != nil {
		t.Fatalf("InviteMember failed: %v", err)
	}
	bobPrivBytes, _ := hex.DecodeString(bobPriv)
	for _, ev := range bus {
		if spk, rumor, err := crypto.UnwrapGift(bobPrivBytes, ev); err == nil {
			bobMgr.HandleIncomingGiftWrap(spk, rumor)
		}
	}
	bus = nil

	for i := 0; i < 3; i++ {
		if _, err := aliceMgr.SendMessage(g.ID, fmt.Sprintf("msg-%d", i)); err != nil {
			t.Fatalf("SendMessage %d failed: %v", i, err)
		}
	}
	if len(bus) != 3 {
		t.Fatalf("expected 3 events, got %d", len(bus))
	}

	// Deliver out of order: 2, 0, 1
	if !bobMgr.HandleIncomingEvent(bus[2]) {
		t.Fatalf("Bob failed to decrypt msg 2 first")
	}
	bg := bobMgr.GetGroup(g.ID)
	if len(bg.SkippedMsgKeys) != 2 {
		t.Fatalf("expected 2 cached skipped keys after receiving step 2, got %d", len(bg.SkippedMsgKeys))
	}
	if !bobMgr.HandleIncomingEvent(bus[0]) {
		t.Fatalf("Bob failed to decrypt out-of-order msg 0")
	}
	if !bobMgr.HandleIncomingEvent(bus[1]) {
		t.Fatalf("Bob failed to decrypt out-of-order msg 1")
	}
	if len(bg.SkippedMsgKeys) != 0 {
		t.Fatalf("expected all skipped keys consumed and zeroized, got %d", len(bg.SkippedMsgKeys))
	}

	// Verify bounded skipped-key eviction at MaxSkippedKeysPerSender
	bobMgr.mu.Lock()
	for i := 0; i < MaxSkippedKeysPerSender+20; i++ {
		bg.SkippedMsgKeys = append(bg.SkippedMsgKeys, SkippedMsgKeyEntry{
			Generation: bg.Generation,
			SenderPK:   strings.ToLower(alicePub),
			Step:       uint32(i + 10),
			MsgKeyHex:  strings.Repeat("ab", 32),
		})
	}
	enforceSkippedKeyBoundsLocked(bg)
	count := len(bg.SkippedMsgKeys)
	bobMgr.mu.Unlock()
	if count != MaxSkippedKeysPerSender {
		t.Fatalf("expected skipped keys capped at %d, got %d", MaxSkippedKeysPerSender, count)
	}
}

func TestGraceSecretPurge(t *testing.T) {
	alicePriv, alicePub := generateTestKeyPair()
	now := time.Unix(1700000000, 0)
	mgr := NewManager(t.TempDir(), "alice", alicePriv, alicePub, "Alice", nil)
	mgr.nowFn = func() time.Time { return now }

	g, err := mgr.CreateGroup("Purge Group")
	if err != nil {
		t.Fatalf("CreateGroup failed: %v", err)
	}

	mgr.mu.Lock()
	g.GraceSecrets = []GraceSecretEntry{
		{
			SecretHex:    strings.Repeat("11", 32),
			SupersededAt: now.Unix(),
			SenderChains: map[string]*SenderChainState{
				"peer": {Generation: 0, Step: 3, ChainKeyHex: strings.Repeat("22", 32)},
			},
		},
	}
	g.OldSecrets = []string{strings.Repeat("11", 32)}
	g.Generation = 1
	g.SkippedMsgKeys = []SkippedMsgKeyEntry{
		{Generation: 0, SenderPK: "peer", Step: 1, MsgKeyHex: strings.Repeat("33", 32)},
		{Generation: 1, SenderPK: "peer", Step: 2, MsgKeyHex: strings.Repeat("44", 32)},
	}
	mgr.mu.Unlock()

	now = now.Add(49 * time.Hour)
	purged := mgr.PurgeExpiredGraceSecrets()
	if purged != 1 {
		t.Fatalf("expected 1 purged grace entry, got %d", purged)
	}
	if len(g.GraceSecrets) != 0 || len(g.OldSecrets) != 0 {
		t.Fatalf("expected GraceSecrets and OldSecrets to be empty")
	}
	if len(g.SkippedMsgKeys) != 1 || g.SkippedMsgKeys[0].Generation != 1 {
		t.Fatalf("expected Gen 0 skipped keys to be purged while keeping Gen 1, got %+v", g.SkippedMsgKeys)
	}
}

func TestInviteThirdMemberSyncsRosterAndSenderChains(t *testing.T) {
	alicePriv, alicePub := generateTestKeyPair()
	bobPriv, bobPub := generateTestKeyPair()
	charliePriv, charliePub := generateTestKeyPair()

	var bus []*models.Event
	pubFn := func(ev *models.Event) error {
		bus = append(bus, ev)
		return nil
	}

	aliceMgr := NewManager(t.TempDir(), "alice", alicePriv, alicePub, "Alice", pubFn)
	bobMgr := NewManager(t.TempDir(), "bob", bobPriv, bobPub, "Bob", pubFn)
	charlieMgr := NewManager(t.TempDir(), "charlie", charliePriv, charliePub, "Charlie", pubFn)

	g, err := aliceMgr.CreateGroup("Three Member Group")
	if err != nil {
		t.Fatalf("CreateGroup failed: %v", err)
	}

	// 1. Alice invites Bob (2-party group: no rekey needed)
	if err := aliceMgr.InviteMember(g.ID, bobPub); err != nil {
		t.Fatalf("InviteMember(Bob) failed: %v", err)
	}
	bobPrivBytes, _ := hex.DecodeString(bobPriv)
	for _, ev := range bus {
		if spk, rumor, err := crypto.UnwrapGift(bobPrivBytes, ev); err == nil {
			bobMgr.HandleIncomingGiftWrap(spk, rumor)
		}
	}
	bus = nil
	if bg := bobMgr.GetGroup(g.ID); bg == nil || bg.Generation != 0 {
		t.Fatalf("expected Bob to join at Generation 0, got %+v", bg)
	}

	// 2. Alice invites Charlie (multi-member group: should sync Members and rekey to Generation 1)
	if err := aliceMgr.InviteMember(g.ID, charliePub); err != nil {
		t.Fatalf("InviteMember(Charlie) failed: %v", err)
	}
	charliePrivBytes, _ := hex.DecodeString(charliePriv)
	for _, ev := range bus {
		if spk, rumor, err := crypto.UnwrapGift(charliePrivBytes, ev); err == nil {
			charlieMgr.HandleIncomingGiftWrap(spk, rumor)
		}
		if spk, rumor, err := crypto.UnwrapGift(bobPrivBytes, ev); err == nil {
			bobMgr.HandleIncomingGiftWrap(spk, rumor)
		}
	}
	bus = nil

	bg := bobMgr.GetGroup(g.ID)
	cg := charlieMgr.GetGroup(g.ID)
	if bg == nil || len(bg.Members) != 3 {
		t.Fatalf("expected Bob to have 3 members after Charlie invite, got %+v", bg)
	}
	if cg == nil || len(cg.Members) != 3 {
		t.Fatalf("expected Charlie to have 3 members on join, got %+v", cg)
	}

	// 3. Charlie sends a message; Bob must immediately decrypt it
	sent, err := charlieMgr.SendMessage(g.ID, "Hello Bob from Charlie")
	if err != nil {
		t.Fatalf("Charlie SendMessage failed: %v", err)
	}
	if len(bus) == 0 {
		t.Fatalf("expected published Kind 42 event from Charlie")
	}
	if !bobMgr.HandleIncomingEvent(bus[len(bus)-1]) {
		t.Fatalf("expected Bob to decrypt Charlie's message immediately after invite")
	}
	bobMsgs := bobMgr.GetMessages(g.ID)
	found := false
	for _, m := range bobMsgs {
		if m.ID == sent.ID && m.Text == "Hello Bob from Charlie" {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("expected Bob's message list to contain Charlie's message")
	}
}






