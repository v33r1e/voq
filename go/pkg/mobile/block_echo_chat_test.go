package mobile

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"nostr_bbs/pkg/crypto"
	"nostr_bbs/pkg/models"
)

type dummyListener struct{}

func (d *dummyListener) OnNewMessage(area string, messageJSON string) {}
func (d *dummyListener) OnIncomingDM(dmJSON string)                   {}
func (d *dummyListener) OnIncomingFileOffer(offerJSON string)        {}
func (d *dummyListener) OnCallStateChanged(state string, peerNick string, duration string) {
}
func (d *dummyListener) OnCallAudioActivity(isMeSpeaking bool, isPeerSpeaking bool, myLvl, peerLvl int) {
}
func (d *dummyListener) OnP2PTransferUpdate(fileId string, status string, progress float64, speed string) {
}
func (d *dummyListener) OnNetworkChanged(netName string, onionAddr string, torConnected bool) {}
func (d *dummyListener) OnLogMessage(level string, message string)                             {}

func TestEchoChatBlockedAuthorFiltering(t *testing.T) {
	tempDir, err := os.MkdirTemp("", "test_block_echo_chat_*")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(tempDir)

	engine := NewEngine()
	listener := &dummyListener{}
	if err := engine.Init(tempDir, tempDir, listener); err != nil {
		t.Fatalf("Engine init failed: %v", err)
	}
	defer engine.Close()

	if _, err := engine.CreateAccount("tester", "", ""); err != nil {
		t.Fatalf("CreateAccount failed: %v", err)
	}

	area := "RU.TEST.MOD"
	spammerPriv, spammerPK := crypto.DeriveDeterministicTestKeypair("spambot-block-echo-test")
	spammerNick := "SpamBot"

	evSpam := crypto.MustSignEventForTest(&models.Event{
		CreatedAt: time.Now().Unix(),
		Kind:      42,
		Tags: [][]string{
			{"subject", "Buy Crypto Now!"},
			{"nick", spammerNick},
			{"area", area},
			{"to", "All"},
		},
		Content: "Visit scam.example.com",
	}, spammerPriv)
	engine.client.HandleIncomingEvent(evSpam)

	// Verify message appears in echo chat before block
	histJSONBefore := engine.GetChatHistoryJSON("group", area)
	if !strings.Contains(histJSONBefore, "Visit scam.example.com") {
		t.Fatalf("Expected spam message in echo chat before block, got: %s", histJSONBefore)
	}

	// 1. Personal Ban (asModerator = false)
	err = engine.BlockAuthor(spammerPK, spammerNick, "Annoying spam", area, false)
	if err != nil {
		t.Fatalf("BlockAuthor failed: %v", err)
	}

	histJSONAfterBlock := engine.GetChatHistoryJSON("group", area)
	if strings.Contains(histJSONAfterBlock, "Visit scam.example.com") {
		t.Fatalf("Spam message MUST be hidden in echo chat after BlockAuthor, got: %s", histJSONAfterBlock)
	}

	// 2. Unblock author
	err = engine.UnblockAuthor(spammerPK)
	if err != nil {
		t.Fatalf("UnblockAuthor failed: %v", err)
	}

	histJSONAfterUnblock := engine.GetChatHistoryJSON("group", area)
	if !strings.Contains(histJSONAfterUnblock, "Visit scam.example.com") {
		t.Fatalf("Expected spam message to reappear in echo chat after UnblockAuthor, got: %s", histJSONAfterUnblock)
	}

	// 3. Moderator Ban (asModerator = true)
	err = engine.BlockAuthor(spammerPK, spammerNick, "Moderator ban", area, true)
	if err != nil {
		t.Fatalf("BlockAuthor (asModerator) failed: %v", err)
	}

	histJSONAfterModBan := engine.GetChatHistoryJSON("group", area)
	if strings.Contains(histJSONAfterModBan, "Visit scam.example.com") {
		t.Fatalf("Spam message MUST be hidden in echo chat after Moderator Ban, got: %s", histJSONAfterModBan)
	}

	var parsed struct {
		Messages []struct {
			FromPK string `json:"from_pk"`
			Body   string `json:"body"`
		} `json:"messages"`
	}
	if err := json.Unmarshal([]byte(histJSONAfterModBan), &parsed); err != nil {
		t.Fatalf("Failed to parse chat history JSON: %v", err)
	}
	for _, m := range parsed.Messages {
		if strings.EqualFold(m.FromPK, spammerPK) {
			t.Fatalf("Found blocked spammer message in parsed history: %+v", m)
		}
	}

	fmt.Println("✅ Echo chat blocked author filtering successfully verified!")
}
