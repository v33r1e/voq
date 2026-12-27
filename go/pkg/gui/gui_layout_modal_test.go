package gui

import (
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

func TestDesktopRedesignLayoutAndDeduplication(t *testing.T) {
	htmlBytes, err := os.ReadFile("web/index.html")
	if err != nil {
		t.Fatalf("read web/index.html: %v", err)
	}
	html := string(htmlBytes)

	requiredIDs := []string{
		`class="app-topbar`,
		`id="global-search-input"`,
		`id="tor-status"`,
		`id="btn-switch-network"`,
		`id="relay-status-dot"`,
		`id="current-user-pill"`,
		`id="btn-my-qr"`,
		`id="btn-open-accounts"`,
		`id="btn-new-menu"`,
		`id="sidebar-filter-tabs"`,
		`id="unified-conversations-list"`,
		`class="cyber-dock five-dock"`,
		`id="btn-open-address-book"`,
		`id="btn-open-groups-dir"`,
		`id="btn-open-conferences-dir"`,
		`id="btn-open-file-transfers"`,
		`id="btn-open-settings"`,
		`id="stage-dm-view"`,
		`id="stage-sg-view"`,
		`id="btn-reader-more"`,
		`id="btn-chat-security-info"`,
		`id="btn-chat-privacy-toggle"`,
		`id="modal-address-book"`,
		`id="modal-groups-directory"`,
		`id="modal-conferences-directory"`,
		`id="modal-voice-call"`,
		`id="btn-minimize-call"`,
		`id="minimized-call-bar"`,
		`id="btn-expand-call"`,
	}
	for _, needle := range requiredIDs {
		if !strings.Contains(html, needle) {
			t.Errorf("expected %s in web/index.html", needle)
		}
	}

	// Verify 5-button dock order: Contacts -> Groups -> Conferences -> Files -> Settings
	dockOrder := []string{
		`id="btn-open-address-book"`,
		`id="btn-open-groups-dir"`,
		`id="btn-open-conferences-dir"`,
		`id="btn-open-file-transfers"`,
		`id="btn-open-settings"`,
	}
	prevIdx := -1
	for _, btn := range dockOrder {
		idx := strings.Index(html, btn)
		if idx <= prevIdx {
			t.Errorf("five-button dock order broken at %s", btn)
		}
		prevIdx = idx
	}

	removedDuplicates := []string{
		`class="app-statusbar"`,
		`id="select-lang-column"`,
		`id="btn-open-settings-top"`,
		`id="modal-chat"`,
		`id="modal-secret-group-chat"`,
		`id="btn-sidebar-transfers"`,
		`id="btn-contacts-directory"`,
		`id="btn-contacts-cleanup-text"`,
	}
	for _, forbidden := range removedDuplicates {
		if strings.Contains(html, forbidden) {
			t.Errorf("removed/duplicate element %s must not exist in web/index.html", forbidden)
		}
	}
}

func TestModalOverlayNoInlineZIndexAndOutsideAppContainer(t *testing.T) {
	htmlBytes, err := os.ReadFile("web/index.html")
	if err != nil {
		t.Fatalf("read web/index.html: %v", err)
	}
	html := string(htmlBytes)

	inlineZRe := regexp.MustCompile(`<div[^>]*class="[^"]*modal-overlay[^"]*"[^>]*style="[^"]*z-index`)
	if loc := inlineZRe.FindString(html); loc != "" {
		t.Fatalf("found conflicting inline z-index on modal-overlay: %s", loc)
	}

	appContainerIdx := strings.Index(html, `id="app-container"`)
	miniCallIdx := strings.Index(html, `id="minimized-call-bar"`)
	if appContainerIdx == -1 || miniCallIdx == -1 {
		t.Fatalf("could not locate #app-container or #minimized-call-bar in index.html")
	}

	modalRe := regexp.MustCompile(`id="(modal-[^"]+)"[^>]*class="[^"]*modal-overlay`)
	matches := modalRe.FindAllStringSubmatchIndex(html, -1)
	if len(matches) == 0 {
		t.Fatal("expected modal-overlay elements in index.html")
	}
	for _, m := range matches {
		pos := m[0]
		id := html[m[2]:m[3]]
		if pos > appContainerIdx && pos < miniCallIdx {
			t.Errorf("modal %s is inside .app-container; must be top-level under <body>", id)
		}
	}
}

func TestModalDepthZIndexHierarchy(t *testing.T) {
	cssBytes, err := os.ReadFile("web/style.css")
	if err != nil {
		t.Fatalf("read web/style.css: %v", err)
	}
	css := string(cssBytes)

	layerSectionIdx := strings.Index(css, "/* Modals & Centralized Z-Index Layering Hierarchy */")
	if layerSectionIdx == -1 {
		t.Fatal("missing centralized modal layering section in web/style.css")
	}
	layerCSS := css[layerSectionIdx:]

	getZIndex := func(selector string) int {
		t.Helper()
		ruleRe := regexp.MustCompile(`(?s)` + regexp.QuoteMeta(selector) + `[^{]*\{[^}]*z-index:\s*(\d+)`)
		m := ruleRe.FindStringSubmatch(layerCSS)
		if len(m) < 2 {
			t.Fatalf("could not find z-index for %s in centralized modal section", selector)
		}
		v, err := strconv.Atoi(m[1])
		if err != nil {
			t.Fatalf("invalid z-index for %s: %v", selector, err)
		}
		return v
	}

	orderedPairs := [][2]string{
		{"#modal-compose", "#modal-settings"},
		{"#modal-network", "#modal-address-book"},
		{"#modal-address-book", "#modal-add-contact"},
		{"#modal-address-book", "#modal-network-directory"},
		{"#modal-address-book", "#modal-kill-list"},
		{"#modal-groups-directory", "#modal-create-secret-group"},
		{"#modal-conferences-directory", "#modal-create-area"},
		{"#modal-settings", "#modal-purge-messages"},
		{"#modal-purge-messages", "#modal-dm-secret-invite"},
		{"#modal-dm-secret-invite", "#modal-incoming-dm"},
		{"#modal-incoming-dm", "#modal-voice-call"},
		{"#modal-voice-call", "#modal-call-peer"},
		{"#modal-call-peer", "#modal-incoming-file-offer"},
		{"#modal-incoming-file-offer", "#modal-incoming-call"},
		{"#modal-incoming-call", ".image-lightbox-overlay"},
		{".image-lightbox-overlay", "#modal-file-manager"},
		{"#modal-file-manager", "#modal-camera-recorder"},
		{"#modal-camera-recorder", "#modal-qr-scanner"},
		{"#modal-qr-scanner", "#modal-qr-code"},
		{"#modal-qr-code", "#modal-confirm"},
		{"#modal-confirm", "#modal-link-confirm"},
		{"#modal-link-confirm", "#modal-alert"},
		{"#modal-alert", "#modal-db-key-mismatch"},
		{"#modal-db-key-mismatch", "#modal-profile-loading"},
	}

	for _, pair := range orderedPairs {
		low := getZIndex(pair[0])
		high := getZIndex(pair[1])
		if low >= high {
			t.Errorf("modal depth order broken: %s (%d) must be < %s (%d)", pair[0], low, pair[1], high)
		}
	}

	// Verify .app-container and .sidebar do not introduce stacking-context traps.
	for _, shellSel := range []string{".app-container {", ".sidebar {"} {
		idx := strings.Index(css, shellSel)
		if idx == -1 {
			t.Fatalf("missing %s in style.css", shellSel)
		}
		end := strings.Index(css[idx:], "}")
		block := css[idx : idx+end]
		for _, trap := range []string{"transform:", "filter:", "backdrop-filter:", "isolation:"} {
			if strings.Contains(block, trap) {
				t.Errorf("stacking-context trap %q found inside %s", trap, shellSel)
			}
		}
	}
}

func TestResponsiveLayoutSplittersAndModals(t *testing.T) {
	htmlBytes, err := os.ReadFile("web/index.html")
	if err != nil {
		t.Fatalf("read web/index.html: %v", err)
	}
	html := string(htmlBytes)

	for _, needle := range []string{
		`id="btn-sidebar-drawer"`,
		`id="sidebar-drawer-backdrop"`,
		`id="splitter-sidebar"`,
		`id="splitter-messages"`,
		`id="btn-reader-back"`,
	} {
		if !strings.Contains(html, needle) {
			t.Errorf("expected responsive control %s in web/index.html", needle)
		}
	}

	cssBytes, err := os.ReadFile("web/style.css")
	if err != nil {
		t.Fatalf("read web/style.css: %v", err)
	}
	css := string(cssBytes)

	for _, needle := range []string{
		`--sidebar-width:`,
		`--messages-width:`,
		`overflow-x: auto;`,
		`scrollbar-width: thin;`,
		`.col-splitter`,
		`body.col-resizing`,
		`.sidebar.sidebar-compact`,
		`@media (max-width: 1079px)`,
		`@media (max-width: 900px)`,
		`@media (max-width: 819px)`,
		`@media (max-width: 699px)`,
		`max-height: calc(100vh - 24px)`,
		`max-width: calc(100vw - 24px)`,
	} {
		if !strings.Contains(css, needle) {
			t.Errorf("expected responsive CSS rule %q in web/style.css", needle)
		}
	}

	jsBytes, err := os.ReadFile("web/app.js")
	if err != nil {
		t.Fatalf("read web/app.js: %v", err)
	}
	js := string(jsBytes)
	for _, needle := range []string{
		`openSidebarDrawer`,
		`closeSidebarDrawer`,
		`applyResponsiveColumnWidths`,
		`l33_col_sidebar_w`,
		`l33_col_messages_w`,
		`narrow-reader-open`,
		`sidebar-compact`,
	} {
		if !strings.Contains(js, needle) {
			t.Errorf("expected responsive controller symbol %q in web/app.js", needle)
		}
	}

	cgoBytes, err := os.ReadFile("gui_cgo.go")
	if err != nil {
		t.Fatalf("read gui_cgo.go: %v", err)
	}
	cgoSrc := string(cgoBytes)
	for _, needle := range []string{
		`webview.HintMin`,
		`computeInitialWindowSize`,
	} {
		if !strings.Contains(cgoSrc, needle) {
			t.Errorf("expected %q in gui_cgo.go", needle)
		}
	}
}

func TestClampWindowSize(t *testing.T) {
	cases := []struct {
		name                         string
		targetW, targetH             int
		workW, workH                 int
		wantW, wantH                 int
	}{
		{"wide display keeps target", 1200, 800, 1920, 1040, 1200, 800},
		{"800x600 work area clamps safely", 1200, 800, 800, 560, 784, 524},
		{"640x480 display fits within screen", 1200, 800, 640, 480, 640, 480},
		{"tiny display never overflows", 1200, 800, 600, 420, 600, 420},
		{"unknown work area preserves target", 1200, 800, 0, 0, 1200, 800},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gotW, gotH := clampWindowSize(tc.targetW, tc.targetH, tc.workW, tc.workH)
			if gotW != tc.wantW || gotH != tc.wantH {
				t.Errorf("clampWindowSize(%d,%d,%d,%d) = (%d,%d), want (%d,%d)",
					tc.targetW, tc.targetH, tc.workW, tc.workH, gotW, gotH, tc.wantW, tc.wantH)
			}
		})
	}
}

