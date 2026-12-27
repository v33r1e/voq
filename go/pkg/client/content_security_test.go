package client

import (
	"testing"

	"nostr_bbs/pkg/media"
	"nostr_bbs/pkg/models"
	"nostr_bbs/pkg/storage"
)

func TestContentSecurityConfigDefaultsAndPersistence(t *testing.T) {
	tmpDir := t.TempDir()
	prevBase := storage.GetBaseDataDir()
	storage.SetBaseDataDir(tmpDir)
	defer storage.SetBaseDataDir(prevBase)

	nc := &NostrClient{}

	// Normal mode defaults to Balanced preset.
	normalCfg := nc.GetContentSecurityConfig(false)
	if normalCfg.Preset != models.ContentSecurityPresetBalanced {
		t.Fatalf("expected balanced preset in normal mode, got %q", normalCfg.Preset)
	}
	if !normalCfg.ImageCDR || !normalCfg.SanitizePDF || !normalCfg.SanitizeOffice || !normalCfg.VideoRemux {
		t.Fatalf("expected Balanced preset sanitizers enabled")
	}
	if normalCfg.Strangers.AutoDownload || normalCfg.Strangers.InlineVideoPlayback || normalCfg.Strangers.AllowExecutables {
		t.Fatalf("expected Balanced preset to restrict strangers")
	}
	if !normalCfg.Trusted.AutoDownload || !normalCfg.Trusted.InlineVideoPlayback {
		t.Fatalf("expected Balanced preset to allow trusted auto-download and video")
	}

	// Secret mode defaults to Paranoid preset when no custom file exists.
	secretCfg := nc.GetContentSecurityConfig(true)
	if secretCfg.Preset != models.ContentSecurityPresetParanoid {
		t.Fatalf("expected paranoid preset in secret mode, got %q", secretCfg.Preset)
	}
	if secretCfg.Trusted.AutoDownload || secretCfg.Trusted.InlineVideoPlayback || secretCfg.Trusted.AllowExecutables {
		t.Fatalf("expected Paranoid preset to restrict even trusted tier defaults")
	}

	// Persist custom configuration and verify reload + clamping.
	custom := models.ContentSecurityPresetConfig(models.ContentSecurityPresetPermissive)
	custom.Preset = models.ContentSecurityPresetCustom
	custom.KeepSafeEXIF = true
	custom.Strangers.MaxAutoDownloadMB = -5
	custom.Trusted.MaxAutoDownloadMB = 99999
	if err := nc.SetContentSecurityConfig(custom); err != nil {
		t.Fatalf("SetContentSecurityConfig failed: %v", err)
	}

	reloaded := nc.GetContentSecurityConfig(false)
	if reloaded.Preset != models.ContentSecurityPresetCustom || !reloaded.KeepSafeEXIF {
		t.Fatalf("reloaded config mismatch: %+v", reloaded)
	}
	if reloaded.Strangers.MaxAutoDownloadMB != 0 || reloaded.Trusted.MaxAutoDownloadMB != 2048 {
		t.Fatalf("expected MaxAutoDownloadMB clamped, got strangers=%d trusted=%d",
			reloaded.Strangers.MaxAutoDownloadMB, reloaded.Trusted.MaxAutoDownloadMB)
	}
}

func TestResolveSenderTrustTier(t *testing.T) {
	nc := &NostrClient{}
	if got := nc.ResolveSenderTrustTier("unknown_pk", false); got != models.TrustTierStrangers {
		t.Fatalf("expected strangers, got %q", got)
	}
	if got := nc.ResolveSenderTrustTier("unknown_pk", true); got != models.TrustTierGroups {
		t.Fatalf("expected groups, got %q", got)
	}
}

func TestResolveSenderTrustTierTrustedContact(t *testing.T) {
	tmpDir := t.TempDir()
	prevBase := storage.GetBaseDataDir()
	storage.SetBaseDataDir(tmpDir)
	defer storage.SetBaseDataDir(prevBase)

	ps, err := storage.NewProfileStorage("alice_trust")
	if err != nil {
		t.Fatalf("NewProfileStorage: %v", err)
	}
	defer ps.Close()

	trustedPK := "1111111111111111111111111111111111111111111111111111111111111111"
	strangerPK := "2222222222222222222222222222222222222222222222222222222222222222"
	ps.Peers["bob"] = models.Peer{Nick: "bob", PubKey: trustedPK}

	nc := &NostrClient{Storage: ps}
	trustedTier := nc.ResolveSenderTrustTier(trustedPK, false)
	if trustedTier != models.TrustTierTrusted {
		t.Fatalf("expected trusted tier for contact, got %q", trustedTier)
	}
	strangerTier := nc.ResolveSenderTrustTier(strangerPK, false)
	if strangerTier != models.TrustTierStrangers {
		t.Fatalf("expected strangers tier for unknown sender, got %q", strangerTier)
	}

	cfg := models.ContentSecurityPresetConfig(models.ContentSecurityPresetPermissive)
	exeBytes := []byte("MZ\x90\x00\x03\x00\x00\x00")
	if _, err := media.ProcessIncomingAttachment(exeBytes, "tool.exe", cfg, trustedTier, false); err != nil {
		t.Fatalf("expected permissive policy to allow trusted executable, got %v", err)
	}
	if _, err := media.ProcessIncomingAttachment(exeBytes, "tool.exe", cfg, strangerTier, false); err == nil {
		t.Fatalf("expected permissive policy to block stranger executable")
	}
}
