package tui

import (
	"encoding/hex"
	"errors"
	"strings"
	"sync"

	"nostr_bbs/pkg/client"
	"nostr_bbs/pkg/models"
)

var (
	tuiDeepLinkMu      sync.Mutex
	tuiInitialDeepLink string
)

// SetInitialDeepLink stores a voq:// URI passed via CLI positional argument for TUI startup.
func SetInitialDeepLink(uri string) {
	tuiDeepLinkMu.Lock()
	tuiInitialDeepLink = strings.TrimSpace(uri)
	tuiDeepLinkMu.Unlock()
}

// ConsumeInitialDeepLink returns and clears the pending TUI deep link.
func ConsumeInitialDeepLink() string {
	tuiDeepLinkMu.Lock()
	defer tuiDeepLinkMu.Unlock()
	u := tuiInitialDeepLink
	tuiInitialDeepLink = ""
	return u
}

// DeepLinkAccessDeniedMessage returns the localized secret-network access-denied message
// across all 7 supported VOQ UI languages (ru, en, de, es, zh, pt, fa).
func DeepLinkAccessDeniedMessage(lang string) string {
	switch strings.ToLower(strings.TrimSpace(lang)) {
	case "ru":
		return "Access to this secret network is denied: you do not have the key for this network."
	case "de":
		return "Der Zugriff auf dieses geheime Netzwerk ist gesperrt: Sie besitzen den Schlüssel dieses Netzwerks nicht."
	case "es":
		return "El acceso a esta red secreta está restringido: no tienes la clave de esta red."
	case "zh":
		return "无权访问此秘密网络：您没有该网络的密钥。"
	case "pt":
		return "O acesso a esta rede secreta está restrito: você não possui a chave desta rede."
	case "fa":
		return "دسترسی به این شبکه محرمانه بسته است: شما کلید این شبکه را ندارید."
	default:
		return "Access to this secret network is restricted: you do not have the key for this network."
	}
}

// ResolveTUIDeepLink resolves a pending deep link against the active client and returns
// either the resolution or a localized error message suitable for TUI status display.
func ResolveTUIDeepLink(c *client.NostrClient, rawURI, lang string) (*client.DeepLinkResolution, string) {
	if c == nil || strings.TrimSpace(rawURI) == "" {
		return nil, ""
	}
	res, err := c.ResolveDeepLink(rawURI)
	if err != nil {
		if errors.Is(err, client.ErrSecretNetworkAccessDenied) {
			return res, DeepLinkAccessDeniedMessage(lang)
		}
		return nil, err.Error()
	}
	if res != nil && res.DeepLink != nil && res.DeepLink.Type == models.DeepLinkTypeEcho && res.DeepLink.Area != "" && !res.NeedsNetworkSwitch {
		c.SwitchArea(res.DeepLink.Area)
	}
	return res, ""
}

// ShareCurrentTUIItem builds the active shareable web-bridge URL for the selected post or conference,
// copies it to the terminal clipboard via OSC 52, and sets the TUI status message.
func ShareCurrentTUIItem(c *client.NostrClient, area, eventID string) string {
	if c == nil {
		return ""
	}
	isEchoOrPost := !strings.EqualFold(strings.TrimSpace(area), "NETMAIL") && (strings.TrimSpace(eventID) != "" || strings.TrimSpace(area) != "")
	if isEchoOrPost && !models.IsDefaultNetwork(c.NetworkKey) {
		var subj, body string
		if strings.TrimSpace(eventID) != "" {
			if msg := c.FindCachedPost(eventID, area); msg != nil {
				subj = msg.Subj
				body = msg.Body
			}
		}
		chosen := models.BuildSecretShareText(subj, body, c.ActiveDeepLinkWebURL())
		_ = CopyToClipboard(chosen)
		c.SetStatus("🔗 Copied (secret network link omitted): " + c.ActiveDeepLinkWebURL())
		return chosen
	}
	var voqURI string
	var err error
	if strings.TrimSpace(eventID) != "" && !strings.EqualFold(strings.TrimSpace(area), "NETMAIL") {
		voqURI, err = models.BuildPostDeepLink(eventID, area, c.NetworkKey)
	} else if strings.TrimSpace(area) != "" && !strings.EqualFold(strings.TrimSpace(area), "NETMAIL") {
		voqURI, err = models.BuildEchoDeepLink(area, c.NetworkKey)
	} else if len(c.PubKeyBytes) == 32 {
		voqURI, err = models.BuildUserDeepLink(hex.EncodeToString(c.PubKeyBytes), c.Nickname)
	}
	if err != nil || voqURI == "" {
		return ""
	}
	webURL, wErr := c.BuildShareableDeepLink(voqURI, true)
	chosen := webURL
	if wErr != nil || chosen == "" {
		chosen = voqURI
	}
	_ = CopyToClipboard(chosen)
	c.SetStatus("🔗 Link copied: " + chosen)
	return chosen
}
