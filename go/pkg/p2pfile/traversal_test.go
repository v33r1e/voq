package p2pfile

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestPathTraversalSanitization(t *testing.T) {
	maliciousNames := []struct {
		input    string
		expected string
	}{
		{"../../../../etc/passwd", "passwd"},
		{"..\\..\\windows\\system32\\cmd.exe", "cmd.exe"},
		{"/root/.ssh/id_rsa", "id_rsa"},
		{"nested/path/to/file.txt", "file.txt"},
		{".", ""},
		{"/", ""},
	}

	for _, tc := range maliciousNames {
		raw := strings.ReplaceAll(tc.input, "\\", "/")
		safeName := filepath.Base(filepath.Clean(raw))
		if safeName == "." || safeName == "/" {
			safeName = ""
		}
		if safeName != tc.expected {
			t.Errorf("input %q: expected %q, got %q", tc.input, tc.expected, safeName)
		}
	}
}
