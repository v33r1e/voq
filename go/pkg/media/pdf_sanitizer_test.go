package media

import (
	"bytes"
	"compress/zlib"
	"errors"
	"fmt"
	"testing"
)

func TestSanitizePDFStripsWeaponizedAndHexEscapedAndObjStm(t *testing.T) {
	// Build a compressed /ObjStm containing object 4 with /URI and /J#53 (hex-escaped /JS)
	inner := "<< /Type /Action /S /URI /URI (https://evil.example/leak) /J#53 (app.alert(1)) >>"
	header := "4 0 "
	plainStm := append([]byte(header), []byte(inner)...)

	var comp bytes.Buffer
	zw := zlib.NewWriter(&comp)
	_, _ = zw.Write(plainStm)
	_ = zw.Close()

	var pdf bytes.Buffer
	pdf.WriteString("%PDF-1.7\n")
	pdf.WriteString("1 0 obj\n<< /Type /Catalog /Pages 2 0 R /OpenAction << /S /Launch /F (cmd.exe) >> /AA << /O 4 0 R >> >>\nendobj\n")
	pdf.WriteString("2 0 obj\n<< /Type /Pages /Kids [3 0 R] /Count 1 >>\nendobj\n")
	pdf.WriteString("3 0 obj\n<< /Type /Page /Parent 2 0 R /Resources << /Font << /F1 << /Type /Font /Subtype /Type1 /BaseFont /Helvetica >> >> >> >>\nendobj\n")
	fmt.Fprintf(&pdf, "5 0 obj\n<< /Type /ObjStm /N 1 /First %d /Filter /FlateDecode /Length %d >>\nstream\n", len(header), comp.Len())
	pdf.Write(comp.Bytes())
	pdf.WriteString("\nendstream\nendobj\n")
	pdf.WriteString("trailer\n<< /Size 6 /Root 1 0 R >>\nstartxref\n0\n%%EOF\n")

	cleaned, verified, err := SanitizePDF(pdf.Bytes())
	if err != nil || !verified {
		t.Fatalf("SanitizePDF failed: verified=%v err=%v", verified, err)
	}

	// Verify dangerous keys and payloads are gone
	for _, forbidden := range []string{"/OpenAction", "/Launch", "/AA", "/URI", "evil.example", "app.alert", "/J#53"} {
		if bytes.Contains(cleaned, []byte(forbidden)) {
			t.Fatalf("expected %q stripped from sanitized PDF, got:\n%s", forbidden, string(cleaned))
		}
	}

	// Verify fonts and catalog preserved
	if !bytes.Contains(cleaned, []byte("/BaseFont /Helvetica")) || !bytes.Contains(cleaned, []byte("/Type /Catalog")) {
		t.Fatalf("expected fonts and catalog preserved in sanitized PDF")
	}
}

func TestSanitizePDFMarksEncryptedAsUnverified(t *testing.T) {
	encrypted := []byte("%PDF-1.7\n1 0 obj\n<< /Type /Catalog >>\nendobj\ntrailer\n<< /Size 2 /Root 1 0 R /Encrypt 2 0 R >>\nstartxref\n0\n%%EOF\n")
	_, verified, err := SanitizePDF(encrypted)
	if !errors.Is(err, ErrEncryptedPDF) || verified {
		t.Fatalf("expected ErrEncryptedPDF and verified=false, got verified=%v err=%v", verified, err)
	}
}
