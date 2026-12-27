package p2pfile

import (
	"testing"

	"nostr_bbs/pkg/tor"
)

func TestStartFileReceiver_RejectsDirectOfferInSecretMode(t *testing.T) {
	strictTor := &tor.TorManager{
		ProxyAddr:    "127.0.0.1:1",
		IsEnabled:    true,
		IsTorRunning: false,
	}
	strictTor.SetStrictTorOnly(true)

	offer := &FileOffer{
		SessionID: "sess-direct-secret",
		FileName:  "doc.pdf",
		FileSize:  1024,
		Mode:      "direct",
		IP:        "198.51.100.10",
		Port:      25000,
		KeyHex:    "00112233445566778899aabbccddeeff00112233445566778899aabbccddeeff",
	}

	sess, err := StartFileReceiver(offer, t.TempDir(), strictTor, nil)
	if err == nil || sess != nil {
		t.Fatal("expected StartFileReceiver to reject direct P2P offer before socket creation in secret mode")
	}
}
