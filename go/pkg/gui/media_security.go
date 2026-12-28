package gui

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"nostr_bbs/pkg/core"
	"nostr_bbs/pkg/logger"
	"nostr_bbs/pkg/media"
)

var (
	allowedLocalMediaMu    sync.RWMutex
	allowedLocalMediaFiles = make(map[string]bool)
)

// registerAllowedLocalMediaFile registers a specific canonical file path (e.g. a user-selected
// outgoing attachment) so the loopback /media endpoint can stream it inline without opening
// arbitrary directories outside allowed download roots.
func registerAllowedLocalMediaFile(rawPath string) {
	if rawPath == "" {
		return
	}
	p := strings.TrimPrefix(rawPath, "file://")
	p = strings.TrimPrefix(p, "file:")
	clean := filepath.Clean(p)
	abs, err := filepath.Abs(clean)
	if err != nil {
		return
	}
	if eval, err := filepath.EvalSymlinks(abs); err == nil {
		abs = eval
	}
	allowedLocalMediaMu.Lock()
	if len(allowedLocalMediaFiles) >= 256 && !allowedLocalMediaFiles[abs] {
		for k := range allowedLocalMediaFiles {
			delete(allowedLocalMediaFiles, k)
			break
		}
	}
	allowedLocalMediaFiles[abs] = true
	allowedLocalMediaMu.Unlock()
}

func isAllowedLocalMediaFile(resolved string) bool {
	allowedLocalMediaMu.RLock()
	ok := allowedLocalMediaFiles[resolved]
	allowedLocalMediaMu.RUnlock()
	return ok
}

func generateSessionMediaToken() string {
	b := make([]byte, 24)
	if _, err := rand.Read(b); err != nil {
		return fmt.Sprintf("fallback-%d", os.Getpid())
	}
	return hex.EncodeToString(b)
}

func defaultAllowedDownloadRoots() []string {
	return core.GetAllowedDownloadRoots()
}

func isPathWithinRoot(target, root string) bool {
	if target == root {
		return false
	}
	return strings.HasPrefix(target, root+string(filepath.Separator))
}

func resolveAllowedDownloadFile(rawPath string, allowedRoots []string) (string, bool, error) {
	if rawPath == "" {
		return "", false, fmt.Errorf("missing path")
	}
	p := strings.TrimPrefix(rawPath, "file://")
	p = strings.TrimPrefix(p, "file:")
	if unescaped, err := url.QueryUnescape(p); err == nil && unescaped != "" {
		p = unescaped
	}
	clean := filepath.Clean(p)

	var tryPaths []string
	if abs, err := filepath.Abs(clean); err == nil {
		tryPaths = append(tryPaths, abs)
	}
	if !filepath.IsAbs(clean) && clean != ".." && !strings.HasPrefix(clean, ".."+string(filepath.Separator)) && !strings.HasPrefix(clean, "../") {
		base := filepath.Base(clean)
		for _, root := range allowedRoots {
			tryPaths = append(tryPaths, filepath.Join(root, base))
		}
	}

	normalizedRoots := make([]string, 0, len(allowedRoots))
	for _, root := range allowedRoots {
		rAbs, err := filepath.Abs(root)
		if err != nil {
			continue
		}
		if rEval, err := filepath.EvalSymlinks(rAbs); err == nil {
			rAbs = rEval
		}
		normalizedRoots = append(normalizedRoots, rAbs)
	}

	anyInScope := false
	for _, cand := range tryPaths {
		resolved := cand
		if eval, err := filepath.EvalSymlinks(cand); err == nil {
			resolved = eval
		} else {
			// Also check parent dir symlink resolution for non-existent check
			if evalParent, pErr := filepath.EvalSymlinks(filepath.Dir(cand)); pErr == nil {
				resolved = filepath.Join(evalParent, filepath.Base(cand))
			}
		}

		inRoot := isAllowedLocalMediaFile(resolved)
		if !inRoot {
			for _, root := range normalizedRoots {
				if isPathWithinRoot(resolved, root) {
					inRoot = true
					break
				}
			}
		}
		if !inRoot {
			continue
		}
		anyInScope = true
		if fi, err := os.Stat(resolved); err == nil && !fi.IsDir() {
			return resolved, true, nil
		}
	}

	if !anyInScope {
		return "", false, fmt.Errorf("path outside allowed download directories")
	}
	return "", true, os.ErrNotExist
}

func newMediaHTTPHandler(token string, rootsFn func() []string) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/media", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Cache-Control", "no-store")

		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}

		// Reject untrusted cross-origin browser requests (allow loopback & WebView SetHtml "null" origin)
		if origin := r.Header.Get("Origin"); origin != "" {
			if origin == "null" ||
				strings.HasPrefix(origin, "http://127.0.0.1:") ||
				strings.HasPrefix(origin, "http://localhost:") {
				w.Header().Set("Access-Control-Allow-Origin", origin)
				w.Header().Set("Vary", "Origin")
			} else {
				logger.Log("GUI_MEDIA", "Rejected /media request: forbidden origin %q", origin)
				http.Error(w, "forbidden origin", http.StatusForbidden)
				return
			}
		}

		reqToken := r.URL.Query().Get("token")
		if reqToken == "" {
			reqToken = r.Header.Get("X-Media-Token")
		}
		if token == "" || subtle.ConstantTimeCompare([]byte(reqToken), []byte(token)) != 1 {
			logger.Log("GUI_MEDIA", "Rejected /media request: unauthorized")
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}

		filePath := r.URL.Query().Get("path")
		if filePath == "" {
			http.Error(w, "missing path", http.StatusBadRequest)
			return
		}

		foundPath, inScope, err := resolveAllowedDownloadFile(filePath, rootsFn())
		if err != nil {
			if !inScope {
				logger.Log("GUI_MEDIA", "Rejected /media request: forbidden path %q", filePath)
				http.Error(w, "forbidden path", http.StatusForbidden)
				return
			}
			logger.Log("GUI_MEDIA", "Rejected /media request: file not found %q", filePath)
			http.Error(w, "file not found", http.StatusNotFound)
			return
		}

		// Sniff magic bytes to prevent serving HTML/SVG/EXE as safe media
		head := make([]byte, 4096)
		if f, err := os.Open(foundPath); err == nil {
			n, _ := io.ReadFull(f, head)
			head = head[:n]
			_ = f.Close()
		} else {
			head = nil
		}
		isExec, isActiveWeb, spoofed, _ := core.ClassifyAttachmentHead(head, foundPath)

		ext := strings.ToLower(filepath.Ext(foundPath))
		safeInline := false
		if !isExec && !isActiveWeb && !spoofed {
			switch ext {
			case ".mp4", ".m4v":
				w.Header().Set("Content-Type", "video/mp4")
				safeInline = true
			case ".webm":
				w.Header().Set("Content-Type", "video/webm")
				safeInline = true
			case ".mov":
				w.Header().Set("Content-Type", "video/quicktime")
				safeInline = true
			case ".mkv":
				w.Header().Set("Content-Type", "video/mp4")
				safeInline = true
			case ".mp3":
				w.Header().Set("Content-Type", "audio/mpeg")
				safeInline = true
			case ".ogg", ".opus":
				w.Header().Set("Content-Type", "audio/ogg")
				safeInline = true
			case ".wav":
				w.Header().Set("Content-Type", "audio/wav")
				safeInline = true
			case ".m4a", ".aac":
				w.Header().Set("Content-Type", "audio/aac")
				safeInline = true
			case ".png":
				w.Header().Set("Content-Type", "image/png")
				safeInline = true
			case ".jpg", ".jpeg":
				w.Header().Set("Content-Type", "image/jpeg")
				safeInline = true
			case ".gif":
				w.Header().Set("Content-Type", "image/gif")
				safeInline = true
			case ".webp":
				w.Header().Set("Content-Type", "image/webp")
				safeInline = true
			}
		}

		if !safeInline {
			w.Header().Set("Content-Type", "application/octet-stream")
			w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", core.SanitizeAttachmentFilename(filepath.Base(foundPath))))
		}

		w.Header().Set("Accept-Ranges", "bytes")
		http.ServeFile(w, r, foundPath)
	})

	// One-shot volatile RAM endpoint for burn-after-unblur images.
	// Strictly never reads from or writes to disk; returns 410 Gone on replay/expiry.
	mux.HandleFunc("/burn-media", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Cache-Control", "no-store, no-cache, must-revalidate, max-age=0")
		w.Header().Set("Pragma", "no-cache")
		w.Header().Set("Expires", "0")

		origin := r.Header.Get("Origin")
		if origin != "" {
			if origin == "null" ||
				strings.HasPrefix(origin, "http://127.0.0.1:") ||
				strings.HasPrefix(origin, "http://localhost:") {
				w.Header().Set("Access-Control-Allow-Origin", origin)
				w.Header().Set("Vary", "Origin")
			} else {
				http.Error(w, "forbidden origin", http.StatusForbidden)
				return
			}
		}

		if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}

		burnID := strings.TrimSpace(r.URL.Query().Get("id"))
		reqToken := strings.TrimSpace(r.URL.Query().Get("token"))
		if burnID == "" || reqToken == "" {
			http.Error(w, "missing burn id or token", http.StatusBadRequest)
			return
		}

		plaintext, mimeType, err := media.DefaultBurnVault.ConsumeOneShot(burnID, reqToken)
		if err != nil || len(plaintext) == 0 {
			http.Error(w, "burn media gone", http.StatusGone)
			return
		}
		defer clear(plaintext)

		switch strings.ToLower(strings.TrimSpace(mimeType)) {
		case "image/png":
			w.Header().Set("Content-Type", "image/png")
		case "image/webp":
			w.Header().Set("Content-Type", "image/webp")
		case "image/gif":
			w.Header().Set("Content-Type", "image/gif")
		default:
			w.Header().Set("Content-Type", "image/jpeg")
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(plaintext)
	})

	return mux
}

func validateOpenFileTarget(rawPath string, rootsFn func() []string, allowExec bool) (string, error) {
	foundPath, inScope, err := resolveAllowedDownloadFile(rawPath, rootsFn())
	if err != nil {
		if !inScope {
			return "", fmt.Errorf("access denied: file outside downloads directory")
		}
		return "", fmt.Errorf("file not found")
	}

	head := make([]byte, 4096)
	if f, err := os.Open(foundPath); err == nil {
		n, _ := io.ReadFull(f, head)
		head = head[:n]
		_ = f.Close()
	} else {
		return "", err
	}

	isExec, isActiveWeb, _, mimeType := core.ClassifyAttachmentHead(head, foundPath)
	if isExec || isActiveWeb {
		if !allowExec {
			return "", fmt.Errorf("execution of executable and active web files (%s) is blocked by security policy", mimeType)
		}
	}
	return foundPath, nil
}
