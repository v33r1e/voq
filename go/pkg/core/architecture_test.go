package core_test

import (
	"encoding/json"
	"os/exec"
	"strings"
	"testing"
)

type PackageInfo struct {
	ImportPath string   `json:"ImportPath"`
	Imports    []string `json:"Imports"`
}

type layerRule struct {
	match    func(shortName string) bool
	label    string
	forbid   []string
	leafOnly bool
}

func isPkgPrefix(name, prefix string) bool {
	return name == prefix || strings.HasPrefix(name, prefix+"/")
}

// TestArchitectureLayerBoundaries enforces strict domain and UI layer isolation rules across packages.
func TestArchitectureLayerBoundaries(t *testing.T) {
	cmd := exec.Command("go", "list", "-json", "nostr_bbs/pkg/...")
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("go list failed: %v", err)
	}

	rules := []layerRule{
		{
			match:    func(s string) bool { return s == "models" || s == "logger" },
			label:    "leaf package (models/logger)",
			leafOnly: true,
		},
		{
			match:  func(s string) bool { return isPkgPrefix(s, "crypto") },
			label:  "crypto",
			forbid: []string{"storage", "client", "gui", "tui", "mobile", "voice", "media", "p2pfile", "secretgroups", "updater", "onboarding", "tor", "core", "testenv"},
		},
		{
			match:  func(s string) bool { return isPkgPrefix(s, "storage") },
			label:  "storage",
			forbid: []string{"gui", "tui", "mobile", "client", "core", "onboarding", "updater", "secretgroups", "voice", "media", "testenv"},
		},
		{
			match: func(s string) bool {
				return isPkgPrefix(s, "tor") || isPkgPrefix(s, "voice") || isPkgPrefix(s, "media") ||
					isPkgPrefix(s, "p2pfile") || isPkgPrefix(s, "updater") || isPkgPrefix(s, "secretgroups")
			},
			label:  "low-level domain service",
			forbid: []string{"gui", "tui", "mobile", "core", "client", "onboarding", "testenv"},
		},
		{
			match:  func(s string) bool { return isPkgPrefix(s, "onboarding") },
			label:  "onboarding",
			forbid: []string{"gui", "tui", "mobile", "core", "testenv"},
		},
		{
			match:  func(s string) bool { return isPkgPrefix(s, "client") },
			label:  "client",
			forbid: []string{"gui", "tui", "mobile", "core", "onboarding", "testenv"},
		},
		{
			match:  func(s string) bool { return isPkgPrefix(s, "mobile") || isPkgPrefix(s, "gui") || isPkgPrefix(s, "tui") },
			label:  "UI package",
			forbid: []string{"crypto", "storage", "tor", "voice", "media", "p2pfile", "secretgroups", "updater", "onboarding", "testenv"},
		},
	}

	dec := json.NewDecoder(strings.NewReader(string(out)))
	pkgMap := make(map[string][]string)

	for dec.More() {
		var p PackageInfo
		if err := dec.Decode(&p); err == nil {
			pkgMap[p.ImportPath] = p.Imports
		}
	}

	if len(pkgMap) == 0 {
		t.Fatal("go list returned zero packages")
	}

	for path, imports := range pkgMap {
		shortName := strings.TrimPrefix(path, "nostr_bbs/pkg/")
		for _, imp := range imports {
			if !strings.HasPrefix(imp, "nostr_bbs/pkg/") {
				continue // Standard library or external dependency
			}
			impShort := strings.TrimPrefix(imp, "nostr_bbs/pkg/")

			for _, r := range rules {
				if !r.match(shortName) {
					continue
				}
				if r.leafOnly {
					t.Errorf("ARCHITECTURE VIOLATION: %s '%s' must not import internal package '%s'", r.label, shortName, impShort)
					continue
				}
				for _, f := range r.forbid {
					if isPkgPrefix(impShort, f) {
						t.Errorf("ARCHITECTURE VIOLATION: %s '%s' directly imports restricted package '%s' (must route through core/client facade)", r.label, shortName, impShort)
					}
				}
			}
		}
	}
}
