package secretgroups

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"image/jpeg"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"nostr_bbs/pkg/crypto"
	"nostr_bbs/pkg/media"
	"nostr_bbs/pkg/models"
)

func createSGTestPhoto(t *testing.T, dir, name string, w, h int) (string, []byte) {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, color.RGBA{
				R: uint8((x*7 + y) % 256),
				G: uint8((y*3 + x*2) % 256),
				B: uint8((x ^ y) % 256),
				A: 255,
			})
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 92}); err != nil {
		t.Fatalf("jpeg encode: %v", err)
	}
	raw := buf.Bytes()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, raw, 0600); err != nil {
		t.Fatalf("write photo: %v", err)
	}
	return p, raw
}

func TestUnifiedMedia_CanonicalSigDigestLegacyByteCompatibilityAndMediaURLTamper(t *testing.T) {
	alicePriv, alicePub := genTestKeypair(t)

	// 1. Legacy FileAttachmentNotice (MediaURL == "") MUST produce a 100% byte-identical
	// canonical SHA-256 digest to pre-change clients (omitting tag byte 4).
	legacyEnv := &EncryptedGroupEnvelope{
		Version:    1,
		GroupID:    "grp_legacy_compat",
		SenderPK:   alicePub,
		SenderNick: "Alice",
		Seq:        101,
		Timestamp:  1797290000,
		Type:       "file",
		Content:    "legacy file",
		File: &FileAttachmentNotice{
			StreamID:     "stream_legacy",
			FileName:     "legacy.bin",
			FileSize:     4096,
			SHA256:       strings.Repeat("11", 32),
			StreamKeyHex: strings.Repeat("22", 32),
			ThumbB64:     "dGh1bWI=",
			MediaURL:     "",
		},
	}

	// Independently compute pre-change canonical digest (without tag byte 4).
	refH := sha256.New()
	writeLenPrefixedStr(refH, GroupEnvelopeSigDomain)
	writeLenPrefixedStr(refH, legacyEnv.GroupID)
	var u64 [8]byte
	binary.BigEndian.PutUint64(u64[:], uint64(2))
	_, _ = refH.Write(u64[:])
	var u32 [4]byte
	binary.BigEndian.PutUint32(u32[:], uint32(9))
	_, _ = refH.Write(u32[:])
	writeLenPrefixedStr(refH, strings.ToLower(legacyEnv.SenderPK))
	writeLenPrefixedStr(refH, legacyEnv.Type)
	binary.BigEndian.PutUint64(u64[:], uint64(legacyEnv.Timestamp))
	_, _ = refH.Write(u64[:])
	binary.BigEndian.PutUint64(u64[:], legacyEnv.Seq)
	_, _ = refH.Write(u64[:])
	writeLenPrefixedStr(refH, legacyEnv.Content)
	_, _ = refH.Write([]byte{1})
	writeLenPrefixedStr(refH, legacyEnv.File.StreamID)
	writeLenPrefixedStr(refH, legacyEnv.File.FileName)
	binary.BigEndian.PutUint64(u64[:], uint64(legacyEnv.File.FileSize))
	_, _ = refH.Write(u64[:])
	writeLenPrefixedStr(refH, legacyEnv.File.SHA256)
	writeLenPrefixedStr(refH, legacyEnv.File.StreamKeyHex)
	writeLenPrefixedStr(refH, legacyEnv.File.ThumbB64)
	wantLegacyDigest := refH.Sum(nil)

	gotLegacyDigest := ComputeGroupEnvelopeSigDigest(legacyEnv, 2, 9)
	if !bytes.Equal(gotLegacyDigest, wantLegacyDigest) {
		t.Fatalf("legacy canonical digest changed!\ngot:  %x\nwant: %x", gotLegacyDigest, wantLegacyDigest)
	}

	if err := SignGroupEnvelope(legacyEnv, 2, 9, alicePriv); err != nil {
		t.Fatalf("SignGroupEnvelope legacy: %v", err)
	}
	if !VerifyGroupEnvelopeSig(legacyEnv, 2, 9) {
		t.Fatal("legacy envelope signature failed verification")
	}

	// Injecting a MediaURL into a legacy signed envelope MUST fail verification!
	legacyEnv.File.MediaURL = "https://evil.invalid/blob#key=aaa"
	if VerifyGroupEnvelopeSig(legacyEnv, 2, 9) {
		t.Fatal("expected injecting MediaURL into legacy signed envelope to fail verification")
	}

	// 2. Unified MediaURL notice binds MediaURL via tag byte 4; any tamper invalidates Schnorr signature.
	mediaEnv := &EncryptedGroupEnvelope{
		Version:    1,
		GroupID:    "grp_media_sig",
		SenderPK:   alicePub,
		SenderNick: "Alice",
		Seq:        202,
		Timestamp:  1797290010,
		Type:       "file",
		Content:    "unified media file",
		File: &FileAttachmentNotice{
			StreamID: "stream_media_1",
			FileName: "photo.jpg",
			FileSize: 98765,
			SHA256:   strings.Repeat("ab", 32),
			ThumbB64: "dGh1bWI=",
			MediaURL: "https://nostr.download/deadbeef#v=2&k2=" + strings.Repeat("a", 64) + "&n2=" + strings.Repeat("b", 24),
		},
	}
	if err := SignGroupEnvelope(mediaEnv, 4, 1, alicePriv); err != nil {
		t.Fatalf("SignGroupEnvelope media: %v", err)
	}
	if !VerifyGroupEnvelopeSig(mediaEnv, 4, 1) {
		t.Fatal("expected unified MediaURL envelope signature to verify")
	}

	// Tamper 1 character in MediaURL -> MUST reject!
	origURL := mediaEnv.File.MediaURL
	mediaEnv.File.MediaURL = strings.Replace(origURL, "deadbeef", "deadbeee", 1)
	if VerifyGroupEnvelopeSig(mediaEnv, 4, 1) {
		t.Fatal("expected tampered MediaURL to fail inner BIP-340 Schnorr verification")
	}
	// Stripping MediaURL -> MUST reject!
	mediaEnv.File.MediaURL = ""
	if VerifyGroupEnvelopeSig(mediaEnv, 4, 1) {
		t.Fatal("expected stripping MediaURL to fail inner BIP-340 Schnorr verification")
	}
	mediaEnv.File.MediaURL = origURL
	if !VerifyGroupEnvelopeSig(mediaEnv, 4, 1) {
		t.Fatal("expected restored MediaURL to verify again")
	}
}

func TestUnifiedMedia_StreamingSendDownloadBoundedThumbnailAndLegacyCompat(t *testing.T) {
	alicePriv, alicePub := genTestKeypair(t)
	bobPriv, bobPub := genTestKeypair(t)

	aliceDir := t.TempDir()
	bobDir := t.TempDir()

	var pubMu sync.Mutex
	var publishedEvents []*models.Event
	var bobMgr *Manager

	publishFn := func(ev *models.Event) error {
		pubMu.Lock()
		publishedEvents = append(publishedEvents, ev)
		pubMu.Unlock()
		if bobMgr != nil && ev != nil {
			if ev.Kind == models.KIND_GIFT_WRAP {
				bobPrivBytes, _ := hex.DecodeString(bobPriv)
				if senderPK, rumor, err := crypto.UnwrapGift(bobPrivBytes, ev); err == nil {
					bobMgr.HandleIncomingGiftWrap(senderPK, rumor)
				}
			} else {
				bobMgr.HandleIncomingEvent(ev)
			}
		}
		return nil
	}

	aliceMgr := NewManager(aliceDir, "alice", alicePriv, alicePub, "Alice", publishFn)
	bobMgr = NewManager(bobDir, "bob", bobPriv, bobPub, "Bob", func(ev *models.Event) error {
		if ev != nil {
			aliceMgr.HandleIncomingEvent(ev)
		}
		return nil
	})

	grp, err := aliceMgr.CreateGroup("Resilient Media Group")
	if err != nil {
		t.Fatalf("CreateGroup: %v", err)
	}
	if err := aliceMgr.InviteMember(grp.ID, bobPub); err != nil {
		t.Fatalf("InviteMember: %v", err)
	}
	if bobMgr.GetGroup(grp.ID) == nil {
		t.Fatal("Bob failed to join group via invite")
	}

	// Wire pluggable unified streaming media transport storing uploaded files in a temp store.
	storeDir := t.TempDir()
	var uploadCalls atomic.Int32
	var downloadCalls atomic.Int32

	uploadFn := func(ctx context.Context, sessionID, filePath, fileName string, fileSize int64, onProgress func(uploaded, total int64)) (string, error) {
		uploadCalls.Add(1)
		sha, sz, err := streamFileSHA256(filePath)
		if err != nil {
			return "", err
		}
		dst := filepath.Join(storeDir, sha)
		if err := streamCopyFile(filePath, dst, 0600); err != nil {
			return "", err
		}
		if onProgress != nil {
			onProgress(sz, sz)
		}
		return media.ConstructMediaURLV2("https://mock.blossom/"+sha, strings.Repeat("a", 64), strings.Repeat("b", 24), media.DefaultChunkSize, sha, "image/jpeg", fileName, sz), nil
	}
	downloadFn := func(ctx context.Context, mediaURL, senderPK string) (string, string, error) {
		downloadCalls.Add(1)
		idx := strings.Index(mediaURL, "#")
		base := mediaURL
		if idx != -1 {
			base = mediaURL[:idx]
		}
		sha := filepath.Base(base)
		return filepath.Join(storeDir, sha), "", nil
	}

	aliceMgr.SetMediaTransport(uploadFn, downloadFn)
	bobMgr.SetMediaTransport(uploadFn, downloadFn)

	// 1. Send a ~100 KiB JPEG photo -> verify single Kind 42 notice (< 14 KiB), bounded <= 5.5 KiB thumb, MediaURL set.
	photoPath, photoBytes := createSGTestPhoto(t, t.TempDir(), "sunset_hd.jpg", 640, 480)
	if len(photoBytes) < 20000 {
		t.Fatalf("expected >= 20 KiB photo, got %d bytes", len(photoBytes))
	}

	pubMu.Lock()
	eventsBefore := len(publishedEvents)
	pubMu.Unlock()

	msg, err := aliceMgr.SendFile(grp.ID, photoPath, nil)
	if err != nil {
		t.Fatalf("SendFile unified media failed: %v", err)
	}
	if uploadCalls.Load() != 1 {
		t.Fatalf("expected 1 unified media upload call, got %d", uploadCalls.Load())
	}
	if msg.Attachment == nil || msg.Attachment.MediaURL == "" {
		t.Fatal("expected sent GroupMessage Attachment.MediaURL to be populated")
	}

	// Verify ONLY 1 Kind 42 notice was published (zero legacy 16 KiB stream-chunk bursts!).
	pubMu.Lock()
	newEvs := publishedEvents[eventsBefore:]
	pubMu.Unlock()
	if len(newEvs) != 1 {
		t.Fatalf("expected exactly 1 Kind 42 file notice (no legacy stream chunks), got %d events", len(newEvs))
	}
	wireJSON, _ := json.Marshal([]interface{}{"EVENT", newEvs[0]})
	if len(wireJSON) >= 14*1024 {
		t.Fatalf("expected Kind 42 file notice wire size < 14 KiB, got %d bytes", len(wireJSON))
	}

	// Verify inline thumbnail is present AND strictly <= 5.5 KiB decoded bytes!
	if msg.Attachment.ThumbB64 == "" {
		t.Fatal("expected non-empty ThumbB64 for JPEG image")
	}
	thumbRaw, err := base64.StdEncoding.DecodeString(msg.Attachment.ThumbB64)
	if err != nil {
		t.Fatalf("decode ThumbB64: %v", err)
	}
	if len(thumbRaw) == 0 || len(thumbRaw) > media.MaxSecretGroupThumbnailBytes {
		t.Fatalf("expected decoded thumbnail in (0, %d] bytes, got %d", media.MaxSecretGroupThumbnailBytes, len(thumbRaw))
	}

	// 2. Simulate Bob restarting (clear in-memory streamMetas) -> Bob MUST still download from g.Messages MediaURL!
	bobMgr.streamMu.Lock()
	bobMgr.streamMetas = make(map[string]*FileAttachmentNotice)
	bobMgr.streamMu.Unlock()

	saveDir := filepath.Join(t.TempDir(), "bob_downloads")
	savedPath, err := bobMgr.DownloadFile(grp.ID, msg.Attachment.StreamID, saveDir)
	if err != nil {
		t.Fatalf("Bob DownloadFile unified MediaURL failed: %v", err)
	}
	if downloadCalls.Load() != 1 {
		t.Fatalf("expected 1 unified download call, got %d", downloadCalls.Load())
	}
	gotBytes, err := os.ReadFile(savedPath)
	if err != nil {
		t.Fatalf("read Bob saved file: %v", err)
	}
	if !bytes.Equal(gotBytes, photoBytes) {
		t.Fatalf("Bob downloaded file mismatch: got %d bytes, want %d bytes", len(gotBytes), len(photoBytes))
	}

	// 3. Verify corrupted download fails SHA-256 verification!
	bobMgr.SetMediaTransport(uploadFn, func(ctx context.Context, mediaURL, senderPK string) (string, string, error) {
		badPath := filepath.Join(t.TempDir(), "corrupt.jpg")
		_ = os.WriteFile(badPath, []byte("TAMPERED-BYTES"), 0600)
		return badPath, "", nil
	})
	if _, err := bobMgr.DownloadFile(grp.ID, msg.Attachment.StreamID, saveDir); err == nil {
		t.Fatal("expected DownloadFile to reject corrupted file with SHA-256 mismatch")
	}

	// 4. Verify legacy streamChunks compatibility (sender without unified media transport -> Bob still downloads!).
	aliceMgr.SetMediaTransport(nil, nil)
	bobMgr.SetMediaTransport(uploadFn, downloadFn)
	legacyPath := filepath.Join(t.TempDir(), "legacy_doc.txt")
	legacyData := bytes.Repeat([]byte("LEGACY-STREAM-CHUNK-DATA-"), 1500) // ~37.5 KiB (3 chunks)
	if err := os.WriteFile(legacyPath, legacyData, 0600); err != nil {
		t.Fatalf("write legacy doc: %v", err)
	}
	legacyMsg, err := aliceMgr.SendFile(grp.ID, legacyPath, nil)
	if err != nil {
		t.Fatalf("legacy SendFile failed: %v", err)
	}
	if legacyMsg.Attachment.MediaURL != "" {
		t.Fatalf("expected empty MediaURL in legacy path, got %q", legacyMsg.Attachment.MediaURL)
	}
	legacyOut, err := bobMgr.DownloadFile(grp.ID, legacyMsg.Attachment.StreamID, saveDir)
	if err != nil {
		t.Fatalf("Bob failed to download legacy streamChunks attachment: %v", err)
	}
	gotLegacy, _ := os.ReadFile(legacyOut)
	if !bytes.Equal(gotLegacy, legacyData) {
		t.Fatalf("legacy streamChunks payload mismatch: got %d bytes, want %d bytes", len(gotLegacy), len(legacyData))
	}

	// 5. Verify fail-closed error propagation when uploadFn returns Tor-required error.
	aliceMgr.SetMediaTransport(func(ctx context.Context, sessionID, filePath, fileName string, fileSize int64, onProgress func(uploaded, total int64)) (string, error) {
		return "", errors.New("secret mode requires Tor")
	}, downloadFn)
	if _, err := aliceMgr.SendFile(grp.ID, legacyPath, nil); err == nil || !strings.Contains(err.Error(), "Tor") {
		t.Fatalf("expected SendFile to fail closed on upload error, got: %v", err)
	}
}

func TestUnifiedMedia_SecurityHardening_OCR(t *testing.T) {
	alicePriv, alicePub := genTestKeypair(t)
	bobPriv, bobPub := genTestKeypair(t)
	evePriv, evePub := genTestKeypair(t)

	var bobMgr, eveMgr *Manager
	aliceMgr := NewManager(t.TempDir(), "alice", alicePriv, alicePub, "Alice", func(ev *models.Event) error {
		if ev == nil {
			return nil
		}
		if ev.Kind == models.KIND_GIFT_WRAP {
			if bobMgr != nil {
				bobPrivBytes, _ := hex.DecodeString(bobPriv)
				if senderPK, rumor, err := crypto.UnwrapGift(bobPrivBytes, ev); err == nil {
					bobMgr.HandleIncomingGiftWrap(senderPK, rumor)
				}
			}
			if eveMgr != nil {
				evePrivBytes, _ := hex.DecodeString(evePriv)
				if senderPK, rumor, err := crypto.UnwrapGift(evePrivBytes, ev); err == nil {
					eveMgr.HandleIncomingGiftWrap(senderPK, rumor)
				}
			}
		} else {
			if bobMgr != nil {
				bobMgr.HandleIncomingEvent(ev)
			}
			if eveMgr != nil {
				eveMgr.HandleIncomingEvent(ev)
			}
		}
		return nil
	})
	bobMgr = NewManager(t.TempDir(), "bob", bobPriv, bobPub, "Bob", nil)
	eveMgr = NewManager(t.TempDir(), "eve", evePriv, evePub, "Eve", nil)

	grp, err := aliceMgr.CreateGroup("Hardening Group")
	if err != nil {
		t.Fatalf("CreateGroup: %v", err)
	}
	if err := aliceMgr.InviteMember(grp.ID, bobPub); err != nil {
		t.Fatalf("InviteMember(bob): %v", err)
	}
	if err := aliceMgr.InviteMember(grp.ID, evePub); err != nil {
		t.Fatalf("InviteMember(eve): %v", err)
	}
	bobGrp := bobMgr.GetGroup(grp.ID)
	if bobGrp == nil {
		t.Fatal("Bob failed to join hardening group")
	}
	if eveMgr.GetGroup(grp.ID) == nil {
		t.Fatal("Eve failed to join hardening group")
	}

	payload := []byte("benign text payload for secret groups security tests")
	sum := sha256.Sum256(payload)
	shaHex := hex.EncodeToString(sum[:])
	validURL := media.ConstructMediaURLV2("https://blossom.example/"+shaHex, strings.Repeat("1", 64), strings.Repeat("2", 24), media.DefaultChunkSize, shaHex, "text/plain", "notes.txt", int64(len(payload)))

	storeDir := t.TempDir()
	txtFile := filepath.Join(storeDir, "notes.txt")
	if err := os.WriteFile(txtFile, payload, 0600); err != nil {
		t.Fatalf("write txtFile: %v", err)
	}

	var gotSenderPK string
	var gotMediaURL string
	bobMgr.SetMediaTransport(nil, func(ctx context.Context, mediaURL, senderPK string) (string, string, error) {
		gotSenderPK = senderPK
		gotMediaURL = mediaURL
		return txtFile, shaHex, nil
	})

	// C1: Path traversal via malicious StreamID "/../../pwned" with empty FileName MUST stay inside saveDir.
	outerRoot := t.TempDir()
	saveDir := filepath.Join(outerRoot, "sub", "downloads")
	sentinelPath := filepath.Join(outerRoot, "pwned")
	if err := os.WriteFile(sentinelPath, []byte("DO_NOT_OVERWRITE"), 0600); err != nil {
		t.Fatalf("write sentinel: %v", err)
	}
	travStreamID := "/../../pwned"
	bobMgr.mu.Lock()
	bobGrp.Messages = append(bobGrp.Messages, &GroupMessage{
		ID:       "msg_trav",
		GroupID:  grp.ID,
		SenderPK: alicePub,
		Attachment: &FileAttachmentNotice{
			StreamID: travStreamID,
			FileName: "",
			FileSize: int64(len(payload)),
			SHA256:   shaHex,
			MediaURL: validURL,
		},
	})
	bobMgr.mu.Unlock()

	savedPath, err := bobMgr.DownloadFile(grp.ID, travStreamID, saveDir)
	if err != nil {
		t.Fatalf("expected sanitized path inside saveDir, got err: %v", err)
	}
	rel, rErr := filepath.Rel(saveDir, savedPath)
	if rErr != nil || strings.HasPrefix(rel, "..") || filepath.IsAbs(rel) {
		t.Fatalf("C1 path traversal escape! saveDir=%q savedPath=%q", saveDir, savedPath)
	}
	if sentinel, _ := os.ReadFile(sentinelPath); string(sentinel) != "DO_NOT_OVERWRITE" {
		t.Fatalf("C1 sentinel outside saveDir was overwritten: %q", string(sentinel))
	}

	// H1: CDR filename mismatch (#name=notes.txt downloaded as .txt vs FileAttachmentNotice.FileName="update.command") MUST be rejected.
	bobMgr.mu.Lock()
	bobGrp.Messages = append(bobGrp.Messages, &GroupMessage{
		ID:       "msg_cdr_mismatch",
		GroupID:  grp.ID,
		SenderPK: alicePub,
		Attachment: &FileAttachmentNotice{
			StreamID: "stream_cdr_mismatch",
			FileName: "update.command",
			FileSize: int64(len(payload)),
			SHA256:   shaHex,
			MediaURL: validURL,
		},
	})
	bobMgr.mu.Unlock()
	if _, err := bobMgr.DownloadFile(grp.ID, "stream_cdr_mismatch", saveDir); err == nil {
		t.Fatal("H1: expected executable extension mismatch (notes.txt -> update.command) to be rejected")
	}

	// H3: Unencrypted plain HTTPS MediaURL MUST be rejected without invoking downloadFn.
	downloadCalled := false
	bobMgr.SetMediaTransport(nil, func(ctx context.Context, mediaURL, senderPK string) (string, string, error) {
		downloadCalled = true
		gotSenderPK = senderPK
		gotMediaURL = mediaURL
		return txtFile, shaHex, nil
	})
	bobMgr.mu.Lock()
	bobGrp.Messages = append(bobGrp.Messages, &GroupMessage{
		ID:       "msg_unencrypted",
		GroupID:  grp.ID,
		SenderPK: alicePub,
		Attachment: &FileAttachmentNotice{
			StreamID: "stream_unencrypted",
			FileName: "plain.txt",
			FileSize: int64(len(payload)),
			SHA256:   shaHex,
			MediaURL: "https://blossom.example/" + shaHex,
		},
	})
	bobMgr.mu.Unlock()
	if _, err := bobMgr.DownloadFile(grp.ID, "stream_unencrypted", saveDir); err == nil || downloadCalled {
		t.Fatalf("H3: expected unencrypted MediaURL to be rejected without calling transport (err=%v called=%v)", err, downloadCalled)
	}

	// H2: Duplicate StreamID hijack attempt by Eve MUST NOT overwrite Alice's streamMetas or pair Eve's URL with Alice's SenderPK.
	aliceURL := media.ConstructMediaURLV2("https://blossom.example/alice_"+shaHex[:16], strings.Repeat("a", 64), strings.Repeat("b", 24), media.DefaultChunkSize, shaHex, "text/plain", "alice.txt", int64(len(payload)))
	eveURL := media.ConstructMediaURLV2("https://evil.example/eve_"+shaHex[:16], strings.Repeat("c", 64), strings.Repeat("d", 24), media.DefaultChunkSize, shaHex, "text/plain", "eve.txt", int64(len(payload)))
	sharedStreamID := "stream_shared_hijack"

	sendSignedNotice := func(senderMgr *Manager, senderPriv, senderPK, msgURL, name string, seq uint64) {
		nowTime := senderMgr.nowTime()
		env := EncryptedGroupEnvelope{
			Version:    1,
			GroupID:    grp.ID,
			SenderPK:   senderPK,
			SenderNick: "Member",
			Seq:        seq,
			Timestamp:  nowTime.Unix(),
			Type:       "file",
			Content:    "file",
			File: &FileAttachmentNotice{
				StreamID: sharedStreamID,
				FileName: name,
				FileSize: int64(len(payload)),
				SHA256:   shaHex,
				MediaURL: msgURL,
			},
		}
		senderMgr.mu.Lock()
		senderGrp := senderMgr.groups[grp.ID]
		enc, topic, eErr := signAndEncryptGroupEnvelopeLocked(senderGrp, senderPK, senderPriv, &env, nowTime)
		senderMgr.mu.Unlock()
		if eErr != nil {
			t.Fatalf("signAndEncrypt: %v", eErr)
		}
		ev, sErr := createSignedEphemeralEventAt(KindSecretGroupMessage, [][]string{{"t", topic}}, base64.StdEncoding.EncodeToString(enc), env.Timestamp)
		if sErr != nil {
			t.Fatalf("createSignedEphemeralEventAt: %v", sErr)
		}
		if !bobMgr.HandleIncomingEvent(ev) {
			t.Fatalf("HandleIncomingEvent returned false for seq=%d", seq)
		}
	}
	sendSignedNotice(aliceMgr, alicePriv, alicePub, aliceURL, "alice.txt", 1)
	sendSignedNotice(eveMgr, evePriv, evePub, eveURL, "eve.txt", 2)

	bobMgr.streamMu.Lock()
	storedMeta := bobMgr.streamMetas[sharedStreamID]
	bobMgr.streamMu.Unlock()
	if storedMeta == nil || storedMeta.MediaURL != aliceURL {
		t.Fatalf("H2: Eve overwrote Alice's streamMetas entry: got %+v", storedMeta)
	}

	gotSenderPK = ""
	gotMediaURL = ""
	if _, err := bobMgr.DownloadFile(grp.ID, sharedStreamID, saveDir); err != nil {
		t.Fatalf("DownloadFile(sharedStreamID): %v", err)
	}
	if gotSenderPK != alicePub || gotMediaURL != aliceURL {
		t.Fatalf("H2: expected Alice's senderPK & URL, got sender=%s url=%s", gotSenderPK, gotMediaURL)
	}

	// M10: Concurrent GetMessages() during DownloadFile under -race must not race on FileAttachmentNotice.
	var raceWG sync.WaitGroup
	raceWG.Add(2)
	go func() {
		defer raceWG.Done()
		for i := 0; i < 20; i++ {
			_ = bobMgr.GetMessages(grp.ID)
		}
	}()
	go func() {
		defer raceWG.Done()
		for i := 0; i < 5; i++ {
			_, _ = bobMgr.DownloadFile(grp.ID, sharedStreamID, saveDir)
		}
	}()
	raceWG.Wait()

	// M11: streamCopyFile when dst is a symlink to src MUST NOT truncate src to 0 bytes.
	sameDir := t.TempDir()
	srcSame := filepath.Join(sameDir, "original.txt")
	linkSame := filepath.Join(sameDir, "alias.txt")
	if err := os.WriteFile(srcSame, payload, 0600); err != nil {
		t.Fatalf("write srcSame: %v", err)
	}
	if err := os.Symlink(srcSame, linkSame); err != nil {
		t.Fatalf("symlink: %v", err)
	}
	if err := streamCopyFile(srcSame, linkSame, 0644); err != nil {
		t.Fatalf("streamCopyFile same-file symlink: %v", err)
	}
	afterSame, err := os.ReadFile(srcSame)
	if err != nil || !bytes.Equal(afterSame, payload) {
		t.Fatalf("M11: same-file symlink copy corrupted/truncated source! got=%q err=%v", string(afterSame), err)
	}
}
