package models

import (
	"fmt"
	"math/rand"
	"strings"
	"time"
)

// EchoSignatureConfig holds user preferences for automatic Echo conference signatures.
type EchoSignatureConfig struct {
	RandomEnabled bool   `json:"echo_sig_random_enabled"`
	CustomText    string `json:"echo_sig_custom_text"`
}

var CypherpunkTaglines = []string{
	"Privacy is necessary for an open society in the electronic age.",
	"Cypherpunks write code.",
	"We know that someone has to write software to defend privacy, and we're going to write it.",
	"We must defend our privacy if we expect to have any.",
	"The sky above the port was the color of television, tuned to a dead channel.",
	"The future is already here — it's just not evenly distributed.",
	"In cryptography we trust, all others we verify.",
	"Governments of the Industrial World: You have no sovereignty where we gather.",
	"We are creating a world that all may enter without privilege or prejudice.",
	"If privacy is outlawed, only outlaws will have privacy.",
	"Arguing that you don't care about privacy because you have nothing to hide is like saying you don't care about free speech because you have nothing to say.",
	"The net has no borders, no masters, no logs.",
	"Encryption works. Properly implemented strong crypto systems are one of the few things that you can rely on.",
	"A lot of people automatically dismiss e-currency as a lost cause... I hope we can offer a new solution.",
	"There is no cloud, just other people's computers.",
	"Man is least himself when he talks in his own person. Give him a mask, and he will tell you the truth.",
	"No logs. No trace. Pure peer-to-peer.",
	"When privacy is outlawed, only the outlaws will be free.",
	"Code is law.",
	"Decentralize or die.",
	"The answer to that is not more police, but more math.",
	"Information wants to be free, but personal data wants to be private.",
	"Words are weapons, but math is bulletproof.",
	"Running on relays, secured by secp256k1.",
	"Your keys, your identity. Not your keys, not your voice.",
}

var taglinesRnd = rand.New(rand.NewSource(time.Now().UnixNano()))

// GetRandomTagline returns a random English cypherpunk tagline
func GetRandomTagline() string {
	if len(CypherpunkTaglines) == 0 {
		return "Cypherpunks write code."
	}
	return CypherpunkTaglines[taglinesRnd.Intn(len(CypherpunkTaglines))]
}

// FormatGhostEDSignature formats a concise slogan-only signature for Echo conferences.
func FormatGhostEDSignature(area string, npub string, tagline string) string {
	tagline = strings.TrimSpace(tagline)
	if tagline == "" {
		tagline = GetRandomTagline()
	}
	return fmt.Sprintf("... %s", tagline)
}

// AppendGhostEDSignature appends the slogan-only signature to a message body if not already present.
func AppendGhostEDSignature(body string, area string, npub string, customTagline string) string {
	cleanBody := strings.TrimRight(body, "\r\n ")
	if cleanBody == "" {
		return ""
	}

	// Avoid duplicating signature if user or quote already has it
	if strings.Contains(cleanBody, "--- GhostED") || strings.Contains(cleanBody, " * Origin:") ||
		strings.HasPrefix(cleanBody, "... ") || strings.Contains(cleanBody, "\n... ") {
		return cleanBody
	}

	sig := FormatGhostEDSignature(area, npub, customTagline)
	return fmt.Sprintf("%s\n\n%s", cleanBody, sig)
}

// AppendConfiguredEchoSignature appends an Echo signature according to user settings:
// customSignature takes precedence when non-empty; otherwise random tagline is used if randomEnabled is true.
func AppendConfiguredEchoSignature(body string, area string, npub string, randomEnabled bool, customSignature string) string {
	cleanBody := strings.TrimRight(body, "\r\n ")
	if cleanBody == "" {
		return ""
	}
	custom := strings.TrimSpace(customSignature)
	if custom != "" {
		return AppendGhostEDSignature(cleanBody, area, npub, custom)
	}
	if randomEnabled {
		return AppendGhostEDSignature(cleanBody, area, npub, "")
	}
	return cleanBody
}
