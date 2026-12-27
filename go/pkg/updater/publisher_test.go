package updater

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/rand"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"nostr_bbs/pkg/crypto"
	"nostr_bbs/pkg/models"
)

func TestMaintainerKeyFile_SaveAndLoad(t *testing.T) {
	tmpDir := t.TempDir()
	keyPath := filepath.Join(tmpDir, "dev-test.key")

	priv, pub, err := crypto.GenerateHybridKeyPair()
	if err != nil {
		t.Fatalf("GenerateHybridKeyPair failed: %v", err)
	}

	keyID := "dev-1"
	keyName := "Core Maintainer 1"
	if err := SaveMaintainerKeyFile(keyPath, keyID, keyName, priv); err != nil {
		t.Fatalf("SaveMaintainerKeyFile failed: %v", err)
	}

	loadedPriv, loadedID, err := LoadMaintainerKeyFile(keyPath)
	if err != nil {
		t.Fatalf("LoadMaintainerKeyFile failed: %v", err)
	}
	if loadedID != keyID {
		t.Fatalf("expected keyID %s, got %s", keyID, loadedID)
	}

	// Verify loaded key signs and matches original public key
	msg := []byte("test message for loaded maintainer key")
	sig, err := crypto.SignHybrid(loadedPriv, msg)
	if err != nil {
		t.Fatalf("SignHybrid failed: %v", err)
	}

	if !crypto.VerifyHybrid(pub, msg, sig) {
		t.Fatalf("VerifyHybrid failed with loaded key signature")
	}
}

func TestBuildArtifactDescriptor(t *testing.T) {
	tmpDir := t.TempDir()
	dummyBin := filepath.Join(tmpDir, "test_app_binary")
	content := []byte("simulate a full application binary with dummy compiled code bytes for updater test")
	if err := os.WriteFile(dummyBin, content, 0755); err != nil {
		t.Fatalf("WriteFile failed: %v", err)
	}

	urls := []string{"https://mirror.example.com/test_app_binary"}
	desc, rawData, err := BuildArtifactDescriptor("darwin-arm64", dummyBin, urls)
	if err != nil {
		t.Fatalf("BuildArtifactDescriptor failed: %v", err)
	}

	if desc.Platform != "darwin-arm64" {
		t.Fatalf("expected platform darwin-arm64, got %s", desc.Platform)
	}
	if desc.Size != int64(len(content)) {
		t.Fatalf("expected size %d, got %d", len(content), desc.Size)
	}
	if len(rawData) != len(content) {
		t.Fatalf("raw data length mismatch")
	}

	h := sha256.Sum256(content)
	expectedSHA256 := hex.EncodeToString(h[:])
	if desc.SHA256 != expectedSHA256 {
		t.Fatalf("SHA256 mismatch: expected %s, got %s", expectedSHA256, desc.SHA256)
	}
	if desc.SHA3_512 == "" {
		t.Fatalf("SHA3-512 must not be empty")
	}
	if len(desc.URLs) != 1 || desc.URLs[0] != urls[0] {
		t.Fatalf("URLs not preserved properly")
	}
}

func TestEndToEndReleaseAndVerify(t *testing.T) {
	tmpDir := t.TempDir()

	// 1. Create a simulated artifact (e.g. 100 KB payload)
	dummyArtifact := filepath.Join(tmpDir, "nostr_golded.apk")
	payload := make([]byte, 100*1024)
	for i := range payload {
		payload[i] = byte(i % 251)
	}
	if err := os.WriteFile(dummyArtifact, payload, 0644); err != nil {
		t.Fatalf("failed to write dummy artifact: %v", err)
	}

	desc, data, err := BuildArtifactDescriptor("android-universal", dummyArtifact, nil)
	if err != nil {
		t.Fatalf("BuildArtifactDescriptor failed: %v", err)
	}

	// 2. Split into chunks
	chunks, err := CreateChunksFromBytes(data, DefaultChunkSize, desc.SHA256)
	if err != nil {
		t.Fatalf("CreateChunksFromBytes failed: %v", err)
	}
	if len(chunks) != desc.NostrChunkCount {
		t.Fatalf("chunk count mismatch: got %d, expected %d", len(chunks), desc.NostrChunkCount)
	}

	// Verify chunk Nostr event conversion
	for i, c := range chunks {
		kind, content, tags, err := ChunkToNostrEvent(c)
		if err != nil {
			t.Fatalf("ChunkToNostrEvent failed on chunk %d: %v", i, err)
		}
		if kind != ChunkNostrKind {
			t.Fatalf("expected kind %d, got %d", ChunkNostrKind, kind)
		}
		if len(tags) < 2 {
			t.Fatalf("expected tags for chunk %d", i)
		}

		parsed, err := ParseChunkFromNostrEvent(content)
		if err != nil {
			t.Fatalf("ParseChunkFromNostrEvent failed on chunk %d: %v", i, err)
		}
		if parsed.ChunkSHA256 != c.ChunkSHA256 {
			t.Fatalf("chunk sha256 mismatch")
		}
	}

	// 3. Setup trusted roster with 10 maintainers
	roster := make([]*MaintainerKey, 0, 10)
	privKeys := make(map[string]*crypto.HybridPrivateKey)

	for i := 1; i <= 10; i++ {
		slotID := "dev-" + string(rune('0'+i))
		if i == 10 {
			slotID = "dev-10"
		}
		priv, pub, err := crypto.GenerateHybridKeyPair()
		if err != nil {
			t.Fatalf("GenerateHybridKeyPair failed: %v", err)
		}
		privKeys[slotID] = priv
		roster = append(roster, &MaintainerKey{
			ID:         slotID,
			Name:       "Maintainer " + slotID,
			Ed25519Hex: pub.Ed25519Hex(),
			MLDSAHex:   pub.MLDSAHex(),
			PublicKey:  pub,
		})
	}

	// 4. Build manifest for version 1.2.0 (code 20)
	now := time.Now().Unix()
	manifest := &UpdateManifest{
		Schema:       ManifestSchemaVersion,
		VersionCode:  20,
		VersionName:  "1.2.0",
		ReleasedAt:   now,
		ExpiresAt:    now + 3600*24*30,
		ReleaseNotes: "End-to-end verified update release with post-quantum 1-of-10 quorum",
		Artifacts: map[string]*ArtifactDescriptor{
			"android-universal": desc,
		},
	}

	// 5. Test quorum with 1 signer (RequiredSignerQuorum = 1)
	res0 := manifest.Verify(10, now, roster)
	if res0.Valid {
		t.Fatalf("expected unsigned manifest to fail quorum, but passed")
	}

	if err := manifest.Sign("dev-1", privKeys["dev-1"]); err != nil {
		t.Fatalf("Sign dev-1 failed: %v", err)
	}

	res1 := manifest.Verify(10, now, roster)
	if !res1.Valid {
		t.Fatalf("expected 1 signer to satisfy quorum, failed: %s", res1.Error)
	}
	if res1.ValidSignerCount != 1 {
		t.Fatalf("expected ValidSignerCount 1, got %d", res1.ValidSignerCount)
	}

	// 6. Additional signers also verify and increase count
	if err := manifest.Sign("dev-2", privKeys["dev-2"]); err != nil {
		t.Fatalf("Sign dev-2 failed: %v", err)
	}
	if err := manifest.Sign("dev-3", privKeys["dev-3"]); err != nil {
		t.Fatalf("Sign dev-3 failed: %v", err)
	}

	res3 := manifest.Verify(10, now, roster)
	if !res3.Valid {
		t.Fatalf("expected 3 signers to satisfy quorum, failed: %s", res3.Error)
	}
	if res3.ValidSignerCount != 3 {
		t.Fatalf("expected ValidSignerCount 3, got %d", res3.ValidSignerCount)
	}

	// 7. Verify Manifest Nostr Event conversion
	mKind, mContent, mTags, err := ManifestToNostrEvent(manifest)
	if err != nil {
		t.Fatalf("ManifestToNostrEvent failed: %v", err)
	}
	if mKind != ManifestNostrKind {
		t.Fatalf("expected kind %d, got %d", ManifestNostrKind, mKind)
	}
	if len(mTags) < 1 {
		t.Fatalf("expected tags for manifest event")
	}

	parsedManifest, err := ParseManifestFromNostrEvent(mContent)
	if err != nil {
		t.Fatalf("ParseManifestFromNostrEvent failed: %v", err)
	}

	parsedRes := parsedManifest.Verify(10, now, roster)
	if !parsedRes.Valid {
		t.Fatalf("parsed manifest verification failed: %s", parsedRes.Error)
	}
	if parsedRes.ValidSignerCount != 3 {
		t.Fatalf("parsed manifest expected 3 signers, got %d", parsedRes.ValidSignerCount)
	}

	// 8. Test Tamper resistance: if an artifact SHA256 is modified, manifest digest changes and signatures fail
	parsedManifest.Artifacts["android-universal"].SHA256 = "0000000000000000000000000000000000000000000000000000000000000000"
	tamperedRes := parsedManifest.Verify(10, now, roster)
	if tamperedRes.Valid {
		t.Fatalf("expected tampered manifest to fail cryptographic verification, but passed")
	}
}

func TestBuildArtifactDescriptorWithOptions_GzipCompression(t *testing.T) {
	tmpDir := t.TempDir()

	// Compressible payload (~128 KB) must enable GzipCompressed and preserve digests over raw bytes
	rawCompressible := bytes.Repeat([]byte("COMPRESSIBLE_NOSTR_BBS_PAYLOAD_BLOCK_0123456789_"), 2600)
	compPath := filepath.Join(tmpDir, "compressible.apk")
	if err := os.WriteFile(compPath, rawCompressible, 0644); err != nil {
		t.Fatalf("WriteFile compressible failed: %v", err)
	}

	desc, payload, err := BuildArtifactDescriptorWithOptions("android-universal", compPath, nil, true)
	if err != nil {
		t.Fatalf("BuildArtifactDescriptorWithOptions(compress=true) failed: %v", err)
	}
	if !desc.GzipCompressed {
		t.Fatalf("expected GzipCompressed=true for repetitive payload")
	}
	if desc.CompressedSize <= 0 || desc.CompressedSize >= (desc.Size*9)/10 {
		t.Fatalf("unexpected CompressedSize=%d vs Size=%d", desc.CompressedSize, desc.Size)
	}
	if int64(len(payload)) != desc.CompressedSize {
		t.Fatalf("payload len %d != CompressedSize %d", len(payload), desc.CompressedSize)
	}
	expectedSum := sha256.Sum256(rawCompressible)
	if desc.SHA256 != hex.EncodeToString(expectedSum[:]) {
		t.Fatalf("expected SHA256 over uncompressed bytes")
	}
	expectedChunks := (len(payload) + DefaultChunkSize - 1) / DefaultChunkSize
	if desc.NostrChunkCount != expectedChunks {
		t.Fatalf("expected chunk count %d, got %d", expectedChunks, desc.NostrChunkCount)
	}

	gr, err := gzip.NewReader(bytes.NewReader(payload))
	if err != nil {
		t.Fatalf("gzip.NewReader failed: %v", err)
	}
	decompressed, err := io.ReadAll(gr)
	_ = gr.Close()
	if err != nil {
		t.Fatalf("gzip read failed: %v", err)
	}
	if !bytes.Equal(decompressed, rawCompressible) {
		t.Fatalf("decompressed payload mismatch")
	}

	// Incompressible random payload must fall back to raw payload (GzipCompressed=false)
	rawRandom := make([]byte, 16*1024)
	if _, err := rand.Read(rawRandom); err != nil {
		t.Fatalf("rand.Read failed: %v", err)
	}
	randPath := filepath.Join(tmpDir, "random.bin")
	if err := os.WriteFile(randPath, rawRandom, 0644); err != nil {
		t.Fatalf("WriteFile random failed: %v", err)
	}

	descRand, payloadRand, err := BuildArtifactDescriptorWithOptions("darwin-arm64", randPath, nil, true)
	if err != nil {
		t.Fatalf("BuildArtifactDescriptorWithOptions(random) failed: %v", err)
	}
	if descRand.GzipCompressed {
		t.Fatalf("expected GzipCompressed=false for incompressible random payload")
	}
	if descRand.CompressedSize != 0 {
		t.Fatalf("expected CompressedSize=0 when uncompressed, got %d", descRand.CompressedSize)
	}
	if !bytes.Equal(payloadRand, rawRandom) {
		t.Fatalf("expected raw payload when gzip does not shrink by >10%%")
	}
}

func startMockUpdaterRelayServer(t *testing.T, handler func(ev *models.Event) (accepted bool, reason string)) *httptest.Server {
	return startMockUpdaterRelayServerWithMode(t, false, handler)
}

func startMockUpdaterRelayServerWithMode(t *testing.T, blackHole bool, handler func(ev *models.Event) (accepted bool, reason string)) *httptest.Server {
	t.Helper()
	var storeMu sync.Mutex
	stored := make(map[string]models.Event)
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := r.Header.Get("Sec-WebSocket-Key")
		if key == "" {
			http.Error(w, "missing websocket key", http.StatusBadRequest)
			return
		}
		sum := sha1.Sum([]byte(key + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"))
		accept := base64.StdEncoding.EncodeToString(sum[:])

		hj, ok := w.(http.Hijacker)
		if !ok {
			http.Error(w, "hijack unsupported", http.StatusInternalServerError)
			return
		}
		conn, rw, err := hj.Hijack()
		if err != nil {
			return
		}
		defer conn.Close()

		_, _ = rw.WriteString("HTTP/1.1 101 Switching Protocols\r\n" +
			"Upgrade: websocket\r\n" +
			"Connection: Upgrade\r\n" +
			"Sec-WebSocket-Accept: " + accept + "\r\n\r\n")
		if err := rw.Flush(); err != nil {
			return
		}

		writeServerFrame := func(opcode byte, data []byte) error {
			var hdr []byte
			hdr = append(hdr, 0x80|opcode)
			n := len(data)
			if n < 126 {
				hdr = append(hdr, byte(n))
			} else {
				hdr = append(hdr, 126)
				lenBuf := make([]byte, 2)
				binary.BigEndian.PutUint16(lenBuf, uint16(n))
				hdr = append(hdr, lenBuf...)
			}
			_, wErr := conn.Write(append(hdr, data...))
			return wErr
		}

		br := bufio.NewReader(rw)
		for {
			b0, err := br.ReadByte()
			if err != nil {
				return
			}
			b1, err := br.ReadByte()
			if err != nil {
				return
			}
			op := b0 & 0x0f
			masked := (b1 & 0x80) != 0
			plen := int64(b1 & 0x7f)
			if plen == 126 {
				lb := make([]byte, 2)
				if _, err := io.ReadFull(br, lb); err != nil {
					return
				}
				plen = int64(binary.BigEndian.Uint16(lb))
			} else if plen == 127 {
				lb := make([]byte, 8)
				if _, err := io.ReadFull(br, lb); err != nil {
					return
				}
				plen = int64(binary.BigEndian.Uint64(lb))
			}
			var mask [4]byte
			if masked {
				if _, err := io.ReadFull(br, mask[:]); err != nil {
					return
				}
			}
			payload := make([]byte, plen)
			if _, err := io.ReadFull(br, payload); err != nil {
				return
			}
			if masked {
				for i := range payload {
					payload[i] ^= mask[i%4]
				}
			}

			switch op {
			case 0x8:
				_ = writeServerFrame(0x8, nil)
				return
			case 0x9:
				_ = writeServerFrame(0xA, payload)
			case 0x1:
				var raw []json.RawMessage
				if json.Unmarshal(payload, &raw) == nil && len(raw) >= 2 {
					var cmd string
					_ = json.Unmarshal(raw[0], &cmd)
					switch cmd {
					case "EVENT":
						var ev models.Event
						if json.Unmarshal(raw[1], &ev) == nil {
							acc, reason := handler(&ev)
							if acc && !blackHole {
								storeMu.Lock()
								stored[ev.ID] = ev
								storeMu.Unlock()
							}
							resp, _ := json.Marshal([]any{"OK", ev.ID, acc, reason})
							if err := writeServerFrame(0x1, resp); err != nil {
								return
							}
						}
					case "REQ":
						var subID string
						_ = json.Unmarshal(raw[1], &subID)
						if !blackHole {
							storeMu.Lock()
							evs := make([]models.Event, 0, len(stored))
							for _, e := range stored {
								evs = append(evs, e)
							}
							storeMu.Unlock()
							for _, e := range evs {
								evFrame, _ := json.Marshal([]any{"EVENT", subID, e})
								if err := writeServerFrame(0x1, evFrame); err != nil {
									return
								}
							}
						}
						eose, _ := json.Marshal([]any{"EOSE", subID})
						if err := writeServerFrame(0x1, eose); err != nil {
							return
						}
					}
				}
			}
		}
	}))
}

func TestRelayPublisherPool_PublishAndFailover(t *testing.T) {
	goodCh := make(chan string, 32)
	badCh := make(chan string, 32)

	goodSrv := startMockUpdaterRelayServer(t, func(ev *models.Event) (bool, string) {
		goodCh <- ev.ID
		return true, ""
	})
	defer goodSrv.Close()

	badSrv := startMockUpdaterRelayServer(t, func(ev *models.Event) (bool, string) {
		badCh <- ev.ID
		return false, "blocked: policy"
	})
	defer badSrv.Close()

	goodURL := "ws://" + strings.TrimPrefix(goodSrv.URL, "http://")
	badURL := "ws://" + strings.TrimPrefix(badSrv.URL, "http://")

	pool := NewRelayPublisherPool([]string{goodURL, badURL, goodURL})
	defer pool.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	if errs := pool.Connect(ctx); len(errs) != 0 {
		t.Fatalf("Connect returned unexpected errors: %v", errs)
	}

	singleRes := pool.PublishEvent(ctx, &models.Event{
		ID:        "manifest-ev-1",
		Kind:      ManifestNostrKind,
		Content:   "{}",
		CreatedAt: time.Now().Unix(),
	})
	if !strings.HasPrefix(singleRes[goodURL], "OK:") {
		t.Fatalf("expected good relay OK, got %q", singleRes[goodURL])
	}
	if !strings.HasPrefix(singleRes[badURL], "REJECTED:") {
		t.Fatalf("expected bad relay REJECTED, got %q", singleRes[badURL])
	}

	// Drain single-event notifications before batch test
	<-goodCh
	<-badCh

	var chunks []*models.Event
	for i := 0; i < 8; i++ {
		h := sha256.Sum256([]byte{byte(i), 0x42})
		chunks = append(chunks, &models.Event{
			ID:        hex.EncodeToString(h[:]),
			Kind:      ChunkNostrKind,
			Content:   "{}",
			CreatedAt: time.Now().Unix(),
		})
	}

	acceptedCounts, unconfirmed := pool.PublishChunkEvents(ctx, chunks, 2, 0, nil)
	if len(unconfirmed) != 0 {
		t.Fatalf("expected all chunks confirmed by good relay, unconfirmed=%v", unconfirmed)
	}
	if acceptedCounts[goodURL] != len(chunks) {
		t.Fatalf("expected %d accepted chunks on good relay, got %d", len(chunks), acceptedCounts[goodURL])
	}
	if acceptedCounts[badURL] != 0 {
		t.Fatalf("expected 0 accepted chunks on rejecting relay, got %d", acceptedCounts[badURL])
	}

	disabled := pool.DisabledRelays()
	if reason, ok := disabled[badURL]; !ok || !strings.Contains(reason, "blocked: policy") {
		t.Fatalf("expected bad relay to be disabled after 2 failed batches, disabled=%v", disabled)
	}
	if len(badCh) > 4 {
		t.Fatalf("expected bad relay to be skipped after 2 failing batches of 2 (<=4 events), received %d", len(badCh))
	}
}

func TestRelayPublisherPool_BlackHoleAndRateLimitBackoff(t *testing.T) {
	// Black-hole relay returns OK=true but never stores events on REQ read-back.
	blackHoleSrv := startMockUpdaterRelayServerWithMode(t, true, func(ev *models.Event) (bool, string) {
		return true, ""
	})
	defer blackHoleSrv.Close()

	// Rate-limited relay rejects the 3rd event once with rate-limited, then accepts on retry.
	var mu sync.Mutex
	seenRateLimited := false
	rlSrv := startMockUpdaterRelayServer(t, func(ev *models.Event) (bool, string) {
		mu.Lock()
		defer mu.Unlock()
		if !seenRateLimited && ev.ID == "chunk-2" {
			seenRateLimited = true
			return false, "rate-limited: slow down matey"
		}
		return true, ""
	})
	defer rlSrv.Close()

	bhURL := "ws://" + strings.TrimPrefix(blackHoleSrv.URL, "http://")
	rlURL := "ws://" + strings.TrimPrefix(rlSrv.URL, "http://")

	pool := NewRelayPublisherPool([]string{bhURL, rlURL})
	defer pool.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	if errs := pool.Connect(ctx); len(errs) != 0 {
		t.Fatalf("Connect returned unexpected errors: %v", errs)
	}

	chunks := []*models.Event{
		{ID: "chunk-0", Kind: ChunkNostrKind, Content: "{}", CreatedAt: time.Now().Unix()},
		{ID: "chunk-1", Kind: ChunkNostrKind, Content: "{}", CreatedAt: time.Now().Unix()},
		{ID: "chunk-2", Kind: ChunkNostrKind, Content: "{}", CreatedAt: time.Now().Unix()},
		{ID: "chunk-3", Kind: ChunkNostrKind, Content: "{}", CreatedAt: time.Now().Unix()},
	}

	acceptedCounts, unconfirmed := pool.PublishChunkEvents(ctx, chunks, 2, 0, nil)
	if len(unconfirmed) != 0 {
		t.Fatalf("expected all chunks confirmed after rate-limit backoff, unconfirmed=%v", unconfirmed)
	}
	if acceptedCounts[rlURL] != len(chunks) {
		t.Fatalf("expected %d accepted chunks on rate-limited relay after retry, got %d", len(chunks), acceptedCounts[rlURL])
	}
	if acceptedCounts[bhURL] != 0 {
		t.Fatalf("expected black-hole relay fake ACKs to be revoked (0), got %d", acceptedCounts[bhURL])
	}
	disabled := pool.DisabledRelays()
	if reason, ok := disabled[bhURL]; !ok || !strings.Contains(reason, "black-hole") {
		t.Fatalf("expected black-hole relay to be disabled on chunk 0 read-back, disabled=%v", disabled)
	}
	if _, off := disabled[rlURL]; off {
		t.Fatalf("expected rate-limited relay NOT to be permanently disabled, disabled=%v", disabled)
	}
	verified := pool.VerifyEventStoredOnAny(ctx, chunks[len(chunks)-1], []string{bhURL, rlURL})
	if len(verified) != 1 || verified[0] != rlURL {
		t.Fatalf("expected last chunk verified only on %s, got %v", rlURL, verified)
	}
}
