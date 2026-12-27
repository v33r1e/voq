package media

import (
	"fmt"
	"io"
	"os"
	"path/filepath"

	"nostr_bbs/pkg/models"
)

// IncomingAttachmentResult describes the outcome of running an incoming payload
// through the Content Security pipeline.
type IncomingAttachmentResult struct {
	Data           []byte
	FileName       string
	Classification FileClassification
	MimeType       string
	Sanitized      bool
	UnverifiedPDF  bool
	Blocked        bool
	BlockedReason  string
}

// ApplyOSQuarantine strips execute bits (0644) and applies OS internet-quarantine
// attributes to an already-written file on disk.
func ApplyOSQuarantine(path string) error {
	if err := os.Chmod(path, 0644); err != nil {
		return err
	}
	return applyOSQuarantine(path)
}

// ProcessIncomingAttachment classifies an incoming file by magic bytes, sanitizes
// its filename, enforces trust-tier executable policies, and runs CDR sanitizers
// unless saveOriginal is explicitly requested for a Trusted Contact.
func ProcessIncomingAttachment(data []byte, filename string, cfg models.ContentSecurityConfig, tier string, saveOriginal bool) (*IncomingAttachmentResult, error) {
	cleanName := SanitizeFilename(filename)
	cls := ClassifyBytes(data, cleanName)
	policy := cfg.PolicyForTier(tier)

	res := &IncomingAttachmentResult{
		Data:           data,
		FileName:       cleanName,
		Classification: cls,
		MimeType:       cls.MimeType,
	}

	if cls.IsExecutable && !policy.AllowExecutables {
		res.Blocked = true
		res.BlockedReason = fmt.Sprintf("executable attachments are blocked for %s tier", tier)
		return res, fmt.Errorf("%s", res.BlockedReason)
	}

	// Trusted Contact "Save Original" preserves raw bytes without CDR re-encoding.
	if saveOriginal && tier == models.TrustTierTrusted && policy.AllowSaveOriginal {
		return res, nil
	}

	switch cls.Kind {
	case KindImage:
		if cfg.ImageCDR {
			cleanImg, mime, err := SanitizeImage(data, cfg.KeepSafeEXIF)
			if err != nil {
				return res, fmt.Errorf("image CDR rejected attachment: %w", err)
			}
			res.Data = cleanImg
			res.MimeType = mime
			res.Sanitized = true
		}
	case KindPDF:
		if cfg.SanitizePDF {
			cleanPDF, verified, err := SanitizePDF(data)
			if err != nil || !verified {
				res.UnverifiedPDF = true
				if cfg.BlockUnverifiedPDF {
					res.Blocked = true
					res.BlockedReason = "encrypted or unparseable PDF blocked by policy"
					return res, fmt.Errorf("%s", res.BlockedReason)
				}
			} else {
				res.Data = cleanPDF
				res.Sanitized = true
			}
		}
	case KindOfficeZIP:
		if cfg.SanitizeOffice {
			cleanZip, err := SanitizeOfficeZIP(data)
			if err != nil {
				return res, fmt.Errorf("office sanitization rejected attachment: %w", err)
			}
			res.Data = cleanZip
			res.Sanitized = true
		}
	case KindVideo:
		if cfg.VideoRemux {
			cleanVid, mime, err := SanitizeVideoContainer(data)
			if err != nil {
				// Reject unsupported codecs or malformed containers from inline playback
				return res, fmt.Errorf("video container sanitization failed: %w", err)
			}
			res.Data = cleanVid
			res.MimeType = mime
			res.Sanitized = true
		}
	case KindArchive:
		if err := ValidateZipArchive(data, DefaultMaxArchiveUncompressedBytes); err != nil {
			return res, fmt.Errorf("archive validation failed: %w", err)
		}
	}

	return res, nil
}

// ProcessOutboundAttachment strips GPS/identifying metadata from outbound images
// when StripOutboundMetadata is enabled.
func ProcessOutboundAttachment(data []byte, filename string, cfg models.ContentSecurityConfig) ([]byte, string) {
	cleanName := SanitizeFilename(filename)
	if !cfg.StripOutboundMetadata {
		return data, cleanName
	}
	cls := ClassifyBytes(data, cleanName)
	if cls.Kind == KindImage {
		if cleanImg, _, err := SanitizeImage(data, cfg.KeepSafeEXIF); err == nil {
			return cleanImg, cleanName
		}
	}
	return data, cleanName
}

// IncomingAttachmentFileResult describes the outcome of file-backed Content Security processing.
type IncomingAttachmentFileResult struct {
	SavedPath      string
	FileName       string
	FileSize       int64
	Classification FileClassification
	MimeType       string
	Sanitized      bool
	UnverifiedPDF  bool
	Blocked        bool
	BlockedReason  string
}

// ProcessIncomingAttachmentFile enforces magic-byte executable blocking using only the leading 512 bytes,
// runs bounded in-memory CDR only for files <= MaxInMemoryCDRBytes (64 MiB), and moves/copies larger
// streaming v2 files directly to targetDir with ApplyOSQuarantine in O(1) RAM.
func ProcessIncomingAttachmentFile(srcPath, targetDir, filename string, cfg models.ContentSecurityConfig, tier string, saveOriginal bool) (*IncomingAttachmentFileResult, error) {
	fi, err := os.Stat(srcPath)
	if err != nil {
		return nil, fmt.Errorf("failed to stat incoming file: %w", err)
	}
	fileSize := fi.Size()

	// Read only the leading 512 bytes for magic-byte executable guard & classification.
	f, err := os.Open(srcPath)
	if err != nil {
		return nil, fmt.Errorf("failed to open incoming file: %w", err)
	}
	header := make([]byte, 512)
	hn, hErr := f.Read(header)
	_ = f.Close()
	if hErr != nil && hn == 0 {
		header = nil
	} else {
		header = header[:hn]
	}

	cleanName := SanitizeFilename(filename)
	cls := ClassifyBytes(header, cleanName)
	policy := cfg.PolicyForTier(tier)

	res := &IncomingAttachmentFileResult{
		FileName:       cleanName,
		FileSize:       fileSize,
		Classification: cls,
		MimeType:       cls.MimeType,
	}

	if cls.IsExecutable && !policy.AllowExecutables {
		res.Blocked = true
		res.BlockedReason = fmt.Sprintf("executable attachments are blocked for %s tier", tier)
		return res, fmt.Errorf("%s", res.BlockedReason)
	}

	if err := os.MkdirAll(targetDir, 0755); err != nil {
		return res, fmt.Errorf("failed to create download directory: %w", err)
	}
	targetPath := filepath.Join(targetDir, cleanName)

	skipCDR := (saveOriginal && tier == models.TrustTierTrusted && policy.AllowSaveOriginal) || fileSize > MaxInMemoryCDRBytes
	if !skipCDR {
		data, rErr := os.ReadFile(srcPath)
		if rErr != nil {
			return res, fmt.Errorf("failed to read file for CDR: %w", rErr)
		}
		procRes, procErr := ProcessIncomingAttachment(data, cleanName, cfg, tier, saveOriginal)
		if procErr != nil {
			if procRes != nil {
				res.Blocked = procRes.Blocked
				res.BlockedReason = procRes.BlockedReason
				res.UnverifiedPDF = procRes.UnverifiedPDF
			}
			return res, procErr
		}
		res.FileName = procRes.FileName
		res.MimeType = procRes.MimeType
		res.Sanitized = procRes.Sanitized
		res.UnverifiedPDF = procRes.UnverifiedPDF
		res.FileSize = int64(len(procRes.Data))
		targetPath = filepath.Join(targetDir, procRes.FileName)
		if wErr := WriteSafeFile(targetPath, procRes.Data); wErr != nil {
			return res, fmt.Errorf("failed to write sanitized attachment: %w", wErr)
		}
		res.SavedPath = targetPath
		return res, nil
	}

	// O(1) RAM streaming move/copy + OS quarantine for large v2 files (> 64 MiB) or Save Original.
	if err := moveOrStreamCopyFile(srcPath, targetPath); err != nil {
		return res, fmt.Errorf("failed to place incoming attachment: %w", err)
	}
	_ = ApplyOSQuarantine(targetPath)
	res.SavedPath = targetPath
	return res, nil
}

func moveOrStreamCopyFile(srcPath, dstPath string) error {
	if err := os.Rename(srcPath, dstPath); err == nil {
		return nil
	}
	in, err := os.Open(srcPath)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dstPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0644)
	if err != nil {
		return err
	}
	_, cpErr := io.Copy(out, in)
	closeErr := out.Close()
	if cpErr != nil {
		_ = os.Remove(dstPath)
		return cpErr
	}
	if closeErr != nil {
		_ = os.Remove(dstPath)
		return closeErr
	}
	_ = os.Remove(srcPath)
	return nil
}

