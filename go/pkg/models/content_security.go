package models

import "strings"

const (
	ContentSecurityPresetParanoid   = "paranoid"
	ContentSecurityPresetBalanced   = "balanced"
	ContentSecurityPresetPermissive = "permissive"
	ContentSecurityPresetCustom     = "custom"

	TrustTierTrusted   = "trusted"
	TrustTierGroups    = "groups"
	TrustTierStrangers = "strangers"
)

// TrustTierPolicy defines per-trust-tier media and attachment permissions.
type TrustTierPolicy struct {
	AutoDownload        bool `json:"auto_download"`
	MaxAutoDownloadMB   int  `json:"max_auto_download_mb"`
	InlineVideoPlayback bool `json:"inline_video_playback"`
	VideoAutoplay       bool `json:"video_autoplay"`
	AllowSaveOriginal   bool `json:"allow_save_original"`
	AllowExecutables    bool `json:"allow_executables"`
}

// ContentSecurityConfig persists user-configurable content sanitization and trust-tier settings.
type ContentSecurityConfig struct {
	Preset                   string          `json:"preset"`
	ImageCDR                 bool            `json:"image_cdr"`
	KeepSafeEXIF             bool            `json:"keep_safe_exif"`
	StripOutboundMetadata    bool            `json:"strip_outbound_metadata"`
	VideoRemux               bool            `json:"video_remux"`
	SanitizePDF              bool            `json:"sanitize_pdf"`
	SanitizeOffice           bool            `json:"sanitize_office"`
	BlockUnverifiedPDF       bool            `json:"block_unverified_pdf"`
	WarnBeforeSaveExecutable bool            `json:"warn_before_save_executable"`
	Trusted                  TrustTierPolicy `json:"trusted"`
	Groups                   TrustTierPolicy `json:"groups"`
	Strangers                TrustTierPolicy `json:"strangers"`
}

// ContentSecurityPresetConfig returns a normalized configuration for the named preset.
func ContentSecurityPresetConfig(preset string) ContentSecurityConfig {
	switch strings.ToLower(strings.TrimSpace(preset)) {
	case ContentSecurityPresetParanoid:
		return ContentSecurityConfig{
			Preset:                   ContentSecurityPresetParanoid,
			ImageCDR:                 true,
			KeepSafeEXIF:             false,
			StripOutboundMetadata:    true,
			VideoRemux:               true,
			SanitizePDF:              true,
			SanitizeOffice:           true,
			BlockUnverifiedPDF:       true,
			WarnBeforeSaveExecutable: true,
			Trusted: TrustTierPolicy{
				AutoDownload:        false,
				MaxAutoDownloadMB:   5,
				InlineVideoPlayback: false,
				VideoAutoplay:       false,
				AllowSaveOriginal:   false,
				AllowExecutables:    false,
			},
			Groups: TrustTierPolicy{
				AutoDownload:        false,
				MaxAutoDownloadMB:   0,
				InlineVideoPlayback: false,
				VideoAutoplay:       false,
				AllowSaveOriginal:   false,
				AllowExecutables:    false,
			},
			Strangers: TrustTierPolicy{
				AutoDownload:        false,
				MaxAutoDownloadMB:   0,
				InlineVideoPlayback: false,
				VideoAutoplay:       false,
				AllowSaveOriginal:   false,
				AllowExecutables:    false,
			},
		}
	case ContentSecurityPresetPermissive:
		return ContentSecurityConfig{
			Preset:                   ContentSecurityPresetPermissive,
			ImageCDR:                 false,
			KeepSafeEXIF:             true,
			StripOutboundMetadata:    true,
			VideoRemux:               true,
			SanitizePDF:              true,
			SanitizeOffice:           true,
			BlockUnverifiedPDF:       false,
			WarnBeforeSaveExecutable: true,
			Trusted: TrustTierPolicy{
				AutoDownload:        true,
				MaxAutoDownloadMB:   50,
				InlineVideoPlayback: true,
				VideoAutoplay:       false,
				AllowSaveOriginal:   true,
				AllowExecutables:    true,
			},
			Groups: TrustTierPolicy{
				AutoDownload:        true,
				MaxAutoDownloadMB:   25,
				InlineVideoPlayback: true,
				VideoAutoplay:       false,
				AllowSaveOriginal:   true,
				AllowExecutables:    false,
			},
			Strangers: TrustTierPolicy{
				AutoDownload:        false,
				MaxAutoDownloadMB:   10,
				InlineVideoPlayback: false,
				VideoAutoplay:       false,
				AllowSaveOriginal:   false,
				AllowExecutables:    false,
			},
		}
	default: // Balanced
		return ContentSecurityConfig{
			Preset:                   ContentSecurityPresetBalanced,
			ImageCDR:                 true,
			KeepSafeEXIF:             false,
			StripOutboundMetadata:    true,
			VideoRemux:               true,
			SanitizePDF:              true,
			SanitizeOffice:           true,
			BlockUnverifiedPDF:       true,
			WarnBeforeSaveExecutable: true,
			Trusted: TrustTierPolicy{
				AutoDownload:        true,
				MaxAutoDownloadMB:   10,
				InlineVideoPlayback: true,
				VideoAutoplay:       false,
				AllowSaveOriginal:   true,
				AllowExecutables:    true,
			},
			Groups: TrustTierPolicy{
				AutoDownload:        false,
				MaxAutoDownloadMB:   10,
				InlineVideoPlayback: false,
				VideoAutoplay:       false,
				AllowSaveOriginal:   false,
				AllowExecutables:    false,
			},
			Strangers: TrustTierPolicy{
				AutoDownload:        false,
				MaxAutoDownloadMB:   0,
				InlineVideoPlayback: false,
				VideoAutoplay:       false,
				AllowSaveOriginal:   false,
				AllowExecutables:    false,
			},
		}
	}
}

// DefaultContentSecurityConfig returns Paranoid in secret (Tor) mode and Balanced otherwise.
func DefaultContentSecurityConfig(secretMode bool) ContentSecurityConfig {
	if secretMode {
		return ContentSecurityPresetConfig(ContentSecurityPresetParanoid)
	}
	return ContentSecurityPresetConfig(ContentSecurityPresetBalanced)
}

// NormalizeContentSecurityConfig clamps invalid values and normalizes preset names.
func NormalizeContentSecurityConfig(cfg ContentSecurityConfig) ContentSecurityConfig {
	switch strings.ToLower(strings.TrimSpace(cfg.Preset)) {
	case ContentSecurityPresetParanoid, ContentSecurityPresetBalanced, ContentSecurityPresetPermissive, ContentSecurityPresetCustom:
		cfg.Preset = strings.ToLower(strings.TrimSpace(cfg.Preset))
	default:
		cfg.Preset = ContentSecurityPresetBalanced
	}
	clampTier := func(t *TrustTierPolicy) {
		if t.MaxAutoDownloadMB < 0 {
			t.MaxAutoDownloadMB = 0
		}
		if t.MaxAutoDownloadMB > 2048 {
			t.MaxAutoDownloadMB = 2048
		}
	}
	clampTier(&cfg.Trusted)
	clampTier(&cfg.Groups)
	clampTier(&cfg.Strangers)
	return cfg
}

// PolicyForTier returns the effective policy for the given trust tier.
func (c ContentSecurityConfig) PolicyForTier(tier string) TrustTierPolicy {
	switch strings.ToLower(strings.TrimSpace(tier)) {
	case TrustTierTrusted:
		return c.Trusted
	case TrustTierGroups:
		return c.Groups
	default:
		return c.Strangers
	}
}
