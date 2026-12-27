package core

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"nostr_bbs/pkg/client"
	"nostr_bbs/pkg/models"
	"nostr_bbs/pkg/storage"
)

var imgURLRegex = regexp.MustCompile(`(?i)(https?://[^\s<>"'\)]+\.(?:png|jpe?g|gif|webp|bmp)(?:\?[^\s<>"'\)]*)?|data:image/[a-z0-9.+_-]+;base64,[a-z0-9+/=]+)`)

func DetermineSecurityBadge(m *models.Message, c *client.NostrClient) string {
	return models.DetermineSecurityBadge(m)
}

func ExtractImageAndAttachment(m *models.Message) (bool, string, string, string) {
	if m == nil {
		return false, "", "", ""
	}
	hasAtt := m.ImageAttachment != nil
	attName := ""
	imgURL := ""
	attPath := ""
	rawPath := ""

	if hasAtt {
		if n, ok := m.ImageAttachment["name"].(string); ok && n != "" {
			attName = strings.TrimSpace(n)
		}
		if p, ok := m.ImageAttachment["path"].(string); ok && p != "" {
			rawPath = strings.TrimSpace(p)
			if fi, err := os.Stat(rawPath); err == nil && fi.Size() > 0 && !fi.IsDir() {
				attPath = rawPath
			}
		}
		if d, ok := m.ImageAttachment["data"].(string); ok && d != "" {
			imgURL = strings.TrimSpace(d)
		}
		if imgURL == "" {
			if rb, ok := m.ImageAttachment["raw_bytes"].([]byte); ok && len(rb) > 0 {
				b64 := base64.StdEncoding.EncodeToString(rb)
				imgURL = "data:image/jpeg;base64," + b64
			}
		}
	}

	if imgURL == "" && m.Tags != nil {
		for _, t := range m.Tags {
			if len(t) >= 2 && (t[0] == "image" || t[0] == "attachment" || t[0] == "imeta") {
				imgURL = t[1]
				if len(t) >= 3 && t[2] != "" {
					attName = strings.TrimPrefix(t[2], "name:")
				}
				hasAtt = true
				break
			}
		}
	}

	if !hasAtt && m.MediaAttachment != nil {
		hasAtt = true
		imgURL = m.MediaAttachment.URL
		attName = m.MediaAttachment.FileName
		if attName == "" {
			attName = "media_file"
		}
	}

	if imgURL == "" && strings.Contains(m.Body, "image_data") {
		var pData map[string]interface{}
		if json.Unmarshal([]byte(m.Body), &pData) == nil {
			if d, ok := pData["image_data"].(string); ok && d != "" {
				imgURL = d
				if n, ok := pData["image_name"].(string); ok && n != "" {
					attName = n
				}
				hasAtt = true
			}
		}
	}

	if imgURL == "" {
		imgURL = imgURLRegex.FindString(m.Body)
	}

	// Resolve local file if attPath is not yet valid
	if attPath == "" {
		candidateNames := make([]string, 0, 3)
		if attName != "" {
			candidateNames = append(candidateNames, attName)
		}
		if rawPath != "" {
			base := filepath.Base(rawPath)
			if base != "" && base != "." && base != "/" && base != attName {
				candidateNames = append(candidateNames, base)
			}
		}

		searchBases := storage.GetAllSearchBases()
		if curBase := storage.GetBaseDataDir(); curBase != "" {
			searchBases = append([]string{curBase}, searchBases...)
		}

	SearchLoop:
		for _, name := range candidateNames {
			for _, baseDir := range searchBases {
				if baseDir == "" {
					continue
				}
				for _, tryP := range []string{
					filepath.Join(baseDir, "attachments", name),
					filepath.Join(baseDir, "downloads", name),
					filepath.Join(baseDir, name),
				} {
					if fi, err := os.Stat(tryP); err == nil && fi.Size() > 0 && !fi.IsDir() {
						absP, _ := filepath.Abs(tryP)
						attPath = absP
						if attName == "" {
							attName = name
						}
						hasAtt = true
						break SearchLoop
					}
				}
			}
		}
	}

	// If we have a local image file and no imgURL, generate base64 data URL for small thumbnails only (< 512KB)
	if imgURL == "" && attPath != "" {
		ext := strings.ToLower(filepath.Ext(attPath))
		if isImageFile(ext) {
			if fi, err := os.Stat(attPath); err == nil && fi.Size() > 0 && fi.Size() < 512*1024 {
				if b, err := os.ReadFile(attPath); err == nil && len(b) > 0 {
					mime := "image/jpeg"
					switch ext {
					case ".png":
						mime = "image/png"
					case ".gif":
						mime = "image/gif"
					case ".webp":
						mime = "image/webp"
					case ".svg":
						mime = "image/svg+xml"
					case ".bmp":
						mime = "image/bmp"
					case ".ico":
						mime = "image/x-icon"
					case ".tiff", ".tif":
						mime = "image/tiff"
					}
					b64 := base64.StdEncoding.EncodeToString(b)
					imgURL = fmt.Sprintf("data:%s;base64,%s", mime, b64)
					hasAtt = true
				}
			}
		}
	}

	if imgURL != "" {
		hasAtt = true
		if !strings.HasPrefix(imgURL, "data:") && !strings.HasPrefix(imgURL, "http://") && !strings.HasPrefix(imgURL, "https://") {
			imgURL = "data:image/jpeg;base64," + imgURL
		}
		if attName == "" {
			attName = "image.jpg"
		}
	}

	if hasAtt && (attPath != "" || attName != "") {
		if m.ImageAttachment == nil {
			m.ImageAttachment = make(map[string]interface{})
		}
		if attPath != "" {
			m.ImageAttachment["path"] = attPath
		}
		if attName != "" {
			m.ImageAttachment["name"] = attName
		}
	}

	return hasAtt, attName, imgURL, attPath
}

func isImageFile(ext string) bool {
	ext = strings.ToLower(ext)
	if !strings.HasPrefix(ext, ".") {
		ext = filepath.Ext(ext)
	}
	return ext == ".jpg" || ext == ".jpeg" || ext == ".png" || ext == ".gif" || ext == ".webp" || ext == ".bmp" || ext == ".svg" || ext == ".ico" || ext == ".tiff" || ext == ".tif"
}

func IsVideoFile(name, mime string) bool {
	if strings.HasPrefix(strings.ToLower(mime), "video/") {
		return true
	}
	ext := strings.ToLower(filepath.Ext(name))
	return ext == ".mp4" || ext == ".webm" || ext == ".mov" || ext == ".mkv" || ext == ".avi" || ext == ".m4v"
}

func IsAudioFile(name, mime string) bool {
	if strings.HasPrefix(strings.ToLower(mime), "audio/") {
		return true
	}
	ext := strings.ToLower(filepath.Ext(name))
	return ext == ".mp3" || ext == ".ogg" || ext == ".opus" || ext == ".wav" || ext == ".m4a" || ext == ".flac" || ext == ".aac"
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}


