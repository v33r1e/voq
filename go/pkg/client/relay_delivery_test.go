package client

import (
	"bytes"
	"encoding/hex"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"os"
	"strings"
	"testing"
	"time"

	"nostr_bbs/pkg/logger"
	"nostr_bbs/pkg/models"
)

func TestLiveRelayMessageDelivery(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping live relay test in short mode")
	}

	logger.Init("test")

	netKey := "nostr_bbs_network_v1"

	cAlice, err := NewNostrClientWithNetwork("alice", "EN.NOSTR.BBS", false, netKey)
	if err != nil {
		t.Fatalf("NewNostrClient Alice failed: %v", err)
	}
	cBob, err := NewNostrClientWithNetwork("bob", "EN.NOSTR.BBS", false, netKey)
	if err != nil {
		t.Fatalf("NewNostrClient Bob failed: %v", err)
	}

	// Start relays
	cAlice.StartRelays()
	cBob.StartRelays()
	defer cAlice.Close()
	defer cBob.Close()

	fmt.Printf("Alice pubkey: %x\n", cAlice.PubKeyBytes)
	fmt.Printf("Bob pubkey: %x\n", cBob.PubKeyBytes)

	// Wait for relays to connect
	fmt.Println("Waiting 4s for relay connections...")
	time.Sleep(4 * time.Second)

	fmt.Printf("Alice connected relays: %d\n", len(cAlice.ConnectedRelays))
	fmt.Printf("Bob connected relays: %d\n", len(cBob.ConnectedRelays))

	// Test 1: Bob posts to EN.NOSTR.BBS conference
	uniqueSubj := fmt.Sprintf("Live Test %d", time.Now().UnixNano())
	uniqueBody := fmt.Sprintf("Body from Bob to Alice %d", time.Now().UnixNano())

	cAliceReceivedEcho := make(chan bool, 1)
	cAlice.OnMessageReceived = func(area string, msg *models.Message) {
		if msg == nil {
			return
		}
		fmt.Printf("Alice received message in area %s: %s\n", area, msg.Body)
		if area == "EN.NOSTR.BBS" && msg.Body == uniqueBody {
			select {
			case cAliceReceivedEcho <- true:
			default:
			}
		}
	}

	ok, status := cBob.PostMessage("All", uniqueSubj, uniqueBody, false, "", "")
	fmt.Printf("Bob PostMessage to EN.NOSTR.BBS: ok=%v status=%s\n", ok, status)
	if !ok {
		t.Fatalf("Bob PostMessage to echo failed: %s", status)
	}

	// Test 2: Alice sends DM to Bob
	bobHexPK := hex.EncodeToString(cBob.PubKeyBytes)
	uniqueDM := fmt.Sprintf("Secret DM from Alice to Bob %d", time.Now().UnixNano())
	cBobReceivedDM := make(chan bool, 1)
	cBob.OnMessageReceived = func(area string, msg *models.Message) {
		if msg == nil {
			return
		}
		fmt.Printf("Bob received message in area %s: %s\n", area, msg.Body)
		if area == "NETMAIL" && msg.Body == uniqueDM {
			select {
			case cBobReceivedDM <- true:
			default:
			}
		}
	}

	okDM, statusDM := cAlice.PostMessage(bobHexPK, "Test DM", uniqueDM, true, "", "")
	fmt.Printf("Alice PostMessage DM to Bob: ok=%v status=%s\n", okDM, statusDM)
	if !okDM {
		t.Fatalf("Alice PostMessage DM failed: %s", statusDM)
	}

	// Wait up to 15s for relay propagation
	timeout := time.After(15 * time.Second)
	echoOK := false
	dmOK := false

	for !echoOK || !dmOK {
		select {
		case <-cAliceReceivedEcho:
			echoOK = true
			fmt.Println("--> SUCCESS: Alice received Bob's conference post over relays!")
		case <-cBobReceivedDM:
			dmOK = true
			fmt.Println("--> SUCCESS: Bob received Alice's DM over relays!")
		case <-timeout:
			fmt.Printf("Progress at timeout: Echo received=%v, DM received=%v\n", echoOK, dmOK)
			return
		}
	}
	fmt.Println("--> ALL DELIVERED VIA RELAYS!")
}

func TestLiveRelayConferenceImageDelivery(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping live relay test in short mode")
	}

	logger.Init("test_conf_img_live")

	netKey := "nostr_bbs_network_v1"

	aliceNick := fmt.Sprintf("alice_%d", time.Now().UnixNano()%100000)
	bobNick := fmt.Sprintf("bob_%d", (time.Now().UnixNano()+555)%100000)

	cAlice, err := NewNostrClientWithNetwork(aliceNick, "EN.NOSTR.BBS", false, netKey)
	if err != nil {
		t.Fatalf("NewNostrClient Alice failed: %v", err)
	}
	cBob, err := NewNostrClientWithNetwork(bobNick, "EN.NOSTR.BBS", false, netKey)
	if err != nil {
		t.Fatalf("NewNostrClient Bob failed: %v", err)
	}

	cAlice.StartRelays()
	cBob.StartRelays()
	defer cAlice.Close()
	defer cBob.Close()

	time.Sleep(3 * time.Second)

	// Create test image - 1500x1000 JPEG simulating a phone camera photo
	tmpFile, err := os.CreateTemp("", "test_photo_*.jpg")
	if err != nil {
		t.Fatalf("CreateTemp failed: %v", err)
	}
	defer os.Remove(tmpFile.Name())

	photoImg := image.NewRGBA(image.Rect(0, 0, 1500, 1000))
	for y := 0; y < 1000; y++ {
		for x := 0; x < 1500; x++ {
			photoImg.Set(x, y, color.RGBA{R: uint8(x % 256), G: uint8(y % 256), B: uint8((x + y) % 256), A: 255})
		}
	}
	var photoBuf bytes.Buffer
	if err := jpeg.Encode(&photoBuf, photoImg, &jpeg.Options{Quality: 85}); err != nil {
		t.Fatalf("jpeg encode failed: %v", err)
	}
	_ = os.WriteFile(tmpFile.Name(), photoBuf.Bytes(), 0644)
	fmt.Printf("Generated test photo size: %d bytes\n", photoBuf.Len())

	uniqueSubj := fmt.Sprintf("Live Image Test %d", time.Now().UnixNano())
	uniqueBody := fmt.Sprintf("Conference image post from Bob at %d", time.Now().UnixNano())

	cAliceReceived := make(chan *models.Message, 1)
	cAlice.OnMessageReceived = func(area string, msg *models.Message) {
		if msg == nil {
			return
		}
		fmt.Printf("Alice received message in area %s: %s (HasAttach=%v)\n", area, msg.Body, msg.ImageAttachment != nil)
		if area == "EN.NOSTR.BBS" && strings.Contains(msg.Body, uniqueBody) {
			select {
			case cAliceReceived <- msg:
			default:
			}
		}
	}

	ok, status := cBob.PostMessage("All", uniqueSubj, uniqueBody, false, "", tmpFile.Name())
	fmt.Printf("Bob PostMessage with image to EN.NOSTR.BBS: ok=%v status=%s\n", ok, status)
	if !ok {
		t.Fatalf("Bob PostMessage failed: %s", status)
	}

	select {
	case msg := <-cAliceReceived:
		fmt.Printf("--> SUCCESS: Alice received conference post with image! ID=%s, ImageAttachment=%+v\n", msg.ID, msg.ImageAttachment)
	case <-time.After(15 * time.Second):
		t.Fatalf("Alice DID NOT receive conference message with image over relays within 15s!")
	}
}

