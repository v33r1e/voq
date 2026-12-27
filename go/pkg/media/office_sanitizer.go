package media

import (
	"archive/zip"
	"bytes"
	"fmt"
	"io"
	"path/filepath"
	"regexp"
	"strings"
)

var externalRelTagRe = regexp.MustCompile(`(?is)<Relationship\b[^>]*\bTargetMode\s*=\s*["']External["'][^>]*?(?:/>|>\s*</Relationship>)`)

// SanitizeOfficeZIP strips VBA macros (vbaProject.bin, etc.) and external .rels links
// from Office OpenXML ZIP packages (.docx, .xlsx, .pptx) while enforcing Zip Slip
// and total decompressed size limits.
func SanitizeOfficeZIP(data []byte) ([]byte, error) {
	if err := ValidateZipArchive(data, DefaultMaxArchiveUncompressedBytes); err != nil {
		return nil, err
	}
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, fmt.Errorf("invalid office zip: %w", err)
	}

	var out bytes.Buffer
	zw := zip.NewWriter(&out)

	for _, f := range zr.File {
		lowerName := strings.ToLower(strings.ReplaceAll(f.Name, "\\", "/"))
		base := filepath.Base(lowerName)

		// Strip VBA macro binaries and ActiveX controls
		if strings.Contains(lowerName, "vbaproject.bin") ||
			strings.Contains(lowerName, "vbadata.xml") ||
			strings.Contains(lowerName, "/activex/") ||
			strings.HasSuffix(base, ".bin") && strings.Contains(lowerName, "vba") {
			continue
		}

		rc, err := f.Open()
		if err != nil {
			_ = zw.Close()
			return nil, err
		}
		entryBytes, err := io.ReadAll(io.LimitReader(rc, DefaultMaxArchiveUncompressedBytes+1))
		_ = rc.Close()
		if err != nil {
			_ = zw.Close()
			return nil, err
		}

		if strings.HasSuffix(lowerName, ".rels") {
			entryBytes = externalRelTagRe.ReplaceAll(entryBytes, nil)
		}

		hdr := f.FileHeader
		hdr.CompressedSize64 = 0
		hdr.UncompressedSize64 = uint64(len(entryBytes))
		w, err := zw.CreateHeader(&hdr)
		if err != nil {
			_ = zw.Close()
			return nil, err
		}
		if _, err := w.Write(entryBytes); err != nil {
			_ = zw.Close()
			return nil, err
		}
	}

	if err := zw.Close(); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}
