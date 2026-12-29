//go:build cgo && !nogui

package gui

import (
	"context"
	"crypto/rand"
	"embed"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	webview "github.com/webview/webview_go"

	"nostr_bbs/pkg/client"
	"nostr_bbs/pkg/core"
	"nostr_bbs/pkg/logger"
	"nostr_bbs/pkg/media"
	"nostr_bbs/pkg/models"
	"nostr_bbs/pkg/tui"
)

var (
	mediaHttpServer *http.Server
	mediaHttpPort   int
	mediaHttpToken  string
	mediaHttpOnce   sync.Once
)

func IsGUISupported() bool {
	return true
}

func startMediaHttpServer() int {
	mediaHttpOnce.Do(func() {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			logger.Log("GUI_MEDIA", "Failed to start media HTTP listener: %v", err)
			return
		}
		mediaHttpPort = ln.Addr().(*net.TCPAddr).Port
		mediaHttpToken = generateSessionMediaToken()
		mediaHttpServer = &http.Server{
			Handler: newMediaHTTPHandler(mediaHttpToken, defaultAllowedDownloadRoots),
		}
		go func() {
			if err := mediaHttpServer.Serve(ln); err != nil && err != http.ErrServerClosed {
				logger.Log("GUI_MEDIA", "Media HTTP server stopped: %v", err)
			}
		}()
		logger.Log("GUI_MEDIA", "Local media streaming server running on http://127.0.0.1:%d/media", mediaHttpPort)
	})
	return mediaHttpPort
}

func cleanP2PBody(body string) string {
	trimmed := strings.TrimSpace(body)
	if strings.HasPrefix(trimmed, "{") && strings.Contains(trimmed, "p2p_chat") {
		var pData map[string]interface{}
		if json.Unmarshal([]byte(trimmed), &pData) == nil {
			if txt, ok := pData["text"].(string); ok && txt != "" {
				return txt
			}
			if imgName, ok := pData["image_name"].(string); ok && imgName != "" {
				return fmt.Sprintf("📎 %s", imgName)
			}
		}
	}
	return body
}

var imgURLRegex = regexp.MustCompile(`(?i)(https?://[^\s<>"'\)]+\.(?:png|jpe?g|gif|webp|bmp)(?:\?[^\s<>"'\)]*)?|data:image/[a-z0-9.+_-]+;base64,[a-z0-9+/=]+)`)

//go:embed web/*
var webFS embed.FS

type AppInfo = core.AppInfo
type IncomingFileOfferItem = core.IncomingFileOfferItem
type FileTransferProgressItem = core.FileTransferProgressItem
type AreaItem = core.AreaItem
type ContactItem = core.ContactItem
type MessageItem = core.MessageItem
type ThreadItem = core.ThreadItem
type TreeRowItem = core.TreeRowItem
type CallInfoItem = core.CallInfoItem
type IncomingCallItem = core.IncomingCallItem
type IncomingDirectMessageItem = core.IncomingDirectMessageItem
type APIResponse = core.APIResponse

type PostJobState struct {
	ID        string `json:"id"`
	Running   bool   `json:"running"`
	Done      bool   `json:"done"`
	OK        bool   `json:"ok"`
	Error     string `json:"error,omitempty"`
	Percent   int    `json:"percent"`
	FileName  string `json:"file_name,omitempty"`
	BytesDone int64  `json:"bytes_done,omitempty"`
	FileSize  int64  `json:"file_size,omitempty"`
	SpeedStr  string `json:"speed_str,omitempty"`
}

var (
	postJobsMu sync.RWMutex
	postJobs   = make(map[string]*PostJobState)
)

type FileBrowserItem struct {
	Name          string `json:"name"`
	Path          string `json:"path"`
	IsDir         bool   `json:"is_dir"`
	Size          int64  `json:"size"`
	SizeFormatted string `json:"size_formatted"`
	Icon          string `json:"icon"`
	TypeName      string `json:"type_name"`
	IsImage       bool   `json:"is_image"`
	ModTime       string `json:"mod_time"`
}

type QuickPathItem struct {
	Name string `json:"name"`
	Path string `json:"path"`
	Icon string `json:"icon"`
}

type FileBrowserResponse struct {
	OK         bool              `json:"ok"`
	Error      string            `json:"error,omitempty"`
	CurrentDir string            `json:"current_dir"`
	ParentDir  string            `json:"parent_dir"`
	QuickPaths []QuickPathItem   `json:"quick_paths"`
	Items      []FileBrowserItem `json:"items"`
}

type FilePreviewResponse struct {
	OK        bool   `json:"ok"`
	Error     string `json:"error,omitempty"`
	FilePath  string `json:"file_path"`
	FileName  string `json:"file_name"`
	SizeStr   string `json:"size_str"`
	SizeBytes int64  `json:"size_bytes"`
	IsImage   bool   `json:"is_image"`
	DataURI   string `json:"data_uri,omitempty"`
}

type ChatMessageItem = core.ChatMessageItem
type ChatHistoryResponse = core.ChatHistoryResponse

func getFileBrowserTypeInfo(name string, isDir bool) (icon string, typeName string, isImage bool) {
	if isDir {
		return "📁", "FOLDER", false
	}
	ext := strings.ToLower(filepath.Ext(name))
	switch ext {
	case ".jpg", ".jpeg", ".png", ".gif", ".webp", ".bmp", ".ico", ".svg":
		return "🖼️", "IMAGE", true
	case ".txt", ".md", ".log", ".ini", ".cfg", ".conf":
		return "📄", "TEXT", false
	case ".pdf", ".doc", ".docx", ".odt", ".rtf":
		return "📑", "DOCUMENT", false
	case ".zip", ".rar", ".7z", ".tar", ".gz", ".bz2", ".xz", ".tgz":
		return "📦", "ARCHIVE", false
	case ".mp3", ".wav", ".ogg", ".flac", ".m4a", ".aac":
		return "🎵", "AUDIO", false
	case ".mp4", ".mkv", ".avi", ".mov", ".webm":
		return "🎬", "VIDEO", false
	case ".go", ".c", ".cpp", ".py", ".js", ".ts", ".html", ".css", ".json", ".sh", ".rs":
		return "💻", "CODE", false
	default:
		return "📎", "FILE", false
	}
}

var callStartTime time.Time

func RunGUI(c *client.NostrClient) error {
	return RunGUIWithOptions(c, false)
}

func RunGUIWithOptions(c *client.NostrClient, startupAccountPicker bool) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	logger.Log("GUI", "Initializing WebKit WebView (startupPicker=%v)...", startupAccountPicker)

	// Start local HTTP media streamer for video and audio playback
	startMediaHttpServer()

	// Apply persisted privacy mode before starting relays so Secret mode never leaks clearnet on startup
	if c != nil && c.TorMgr != nil {
		if core.GetGlobalEngine().GetPrivacyMode() == core.PrivacyModeSecret {
			c.TorMgr.SetStrictTorOnly(true)
			c.TorMgr.ProbeTor()
		}
	}

	// Start relays in background only once a valid user profile is loaded
	if c.Storage != nil {
		go c.StartRelays()
	}

	w := webview.New(models.BuildChannel == "test")
	if w == nil {
		return fmt.Errorf("failed to create native webview window")
	}
	defer w.Destroy()

	if lang := strings.TrimSpace(os.Getenv("NOSTR_BBS_LANG")); lang != "" {
		code := strings.ToLower(lang)
		w.Init(fmt.Sprintf(`try { localStorage.setItem('nostr_golded_lang', %q); localStorage.setItem('nostr_bbs_lang', %q); window.__DEFAULT_LANG__ = %q; } catch(_) {}`, code, code, code))
	}

	w.SetTitle("VOQ // Voice Over Quantum")
	w.SetSize(minWindowWidth, minWindowHeight, webview.HintMin)
	initW, initH := computeInitialWindowSize(defaultWindowWidth, defaultWindowHeight)
	w.SetSize(initW, initH, webview.HintNone)

	initMacMenu()
	initMacWebview(w.Window())

	// Set up real-time signaling handlers for incoming voice calls & hangup
	c.OnIncomingCall = func(callerNick, callerPK, mode string) {
		logger.Log("GUI_CALL", "Incoming call alert: Caller=<%s> (%s), Mode=%s", callerNick, callerPK, mode)
		// 1. Play native looping ringtone immediately (afplay / powershell / system player)
		tui.StartRingtone()

		isPQC := false
		if inc := c.GetIncomingCall(); inc != nil {
			if pq, ok := inc["is_pqc"].(bool); ok {
				isPQC = pq
			} else if inc["pq_ek"] != nil && inc["pq_ek"] != "" {
				isPQC = true
			}
		}

		// 2. Dispatch immediately to WebKit to wake up UI & show incoming call dialog
		safeNick, _ := json.Marshal(callerNick)
		safePK, _ := json.Marshal(callerPK)
		safeMode, _ := json.Marshal(mode)
		jsCmd := fmt.Sprintf("if (typeof showIncomingCallDirect === 'function') { showIncomingCallDirect(%s, %s, %s, %t); } else if (typeof syncStateWithBackend === 'function') { syncStateWithBackend(); }", string(safeNick), string(safePK), string(safeMode), isPQC)
		w.Dispatch(func() {
			w.Eval(jsCmd)
		})
	}

	c.OnCallAnswered = func(peerNick string) {
		logger.Log("GUI_CALL", "Call answered by <%s> - stopping ringtone and refreshing UI", peerNick)
		tui.StopRingtone()
		callStartTime = time.Now()
		w.Dispatch(func() {
			w.Eval("if (typeof onCallAnsweredDirect === 'function') { onCallAnsweredDirect(); } if (typeof callGo === 'function') { callGo('goGetCallStatus').then(st => { if (st && st.is_active && typeof showCallBar === 'function') showCallBar(st); }); }")
		})
	}

	c.OnCallHangup = func() {
		logger.Log("GUI_CALL", "Call hung up or cancelled - stopping ringtone and refreshing UI")
		tui.StopRingtone()
		w.Dispatch(func() {
			w.Eval("if (typeof hideCallBar === 'function') hideCallBar(); if (typeof hideIncomingCallDirect === 'function') { hideIncomingCallDirect(); } else if (typeof syncStateWithBackend === 'function') { syncStateWithBackend(); }")
		})
	}

	c.OnIncomingDM = func(dm *models.IncomingDMNotification) {
		if dm == nil {
			return
		}
		dmNick := dm.FromNick
		if dmNick == "" || len(dmNick) == 64 || strings.HasPrefix(dmNick, "npub1") || dmNick == dm.FromPK {
			if r := c.ResolveNick(dm.FromPK); r != "" && len(r) != 64 && !strings.HasPrefix(r, "npub1") {
				dmNick = r
			}
		}
		safeNick, _ := json.Marshal(dmNick)
		safePK, _ := json.Marshal(dm.FromPK)
		safeSubj, _ := json.Marshal(dm.Subject)
		safeBody, _ := json.Marshal(dm.Body)
		safeSnip, _ := json.Marshal(dm.Snippet)
		safeID, _ := json.Marshal(dm.ID)
		safeDate, _ := json.Marshal(dm.DateStr)

		jsCmd := fmt.Sprintf("if (typeof window.showIncomingDMDirect === 'function') { window.showIncomingDMDirect(%s, %s, %s, %s, %s, %s, %s); } else if (typeof showIncomingDMDirect === 'function') { showIncomingDMDirect(%s, %s, %s, %s, %s, %s, %s); } else if (typeof syncStateWithBackend === 'function') { syncStateWithBackend(); }",
			string(safeNick), string(safePK), string(safeSubj), string(safeBody), string(safeSnip), string(safeID), string(safeDate),
			string(safeNick), string(safePK), string(safeSubj), string(safeBody), string(safeSnip), string(safeID), string(safeDate))

		w.Dispatch(func() {
			w.Eval(jsCmd)
		})
	}

	var msgSyncMu sync.Mutex
	var msgSyncTimer *time.Timer
	c.OnMessageReceived = func(area string, msg *models.Message) {
		w.Dispatch(func() {
			w.Eval("if (typeof chatState !== 'undefined' && chatState.active && chatState.chatType === 'e2e' && typeof loadChatHistory === 'function') { loadChatHistory(false); }")
		})
		msgSyncMu.Lock()
		if msgSyncTimer != nil {
			msgSyncTimer.Stop()
		}
		msgSyncTimer = time.AfterFunc(150*time.Millisecond, func() {
			w.Dispatch(func() {
				w.Eval("if (typeof syncStateWithBackend === 'function') syncStateWithBackend();")
			})
		})
		msgSyncMu.Unlock()
	}

	c.OnDirectoryUpdated = func() {
		w.Dispatch(func() {
			w.Eval("if (typeof onDirectoryUpdated === 'function') onDirectoryUpdated();")
		})
	}

	if c.SecretGroups != nil {
		c.SecretGroups.SetCallbacks(
			func(msg *core.SecretGroupMessage) {
				w.Dispatch(func() {
					w.Eval("if (typeof onSecretGroupMessage === 'function') onSecretGroupMessage(); if (typeof syncSecretGroups === 'function') syncSecretGroups();")
				})
			},
			func() {
				c.ResubscribeRelays()
				w.Dispatch(func() {
					w.Eval("if (typeof onSecretGroupsUpdated === 'function') onSecretGroupsUpdated(); if (typeof syncSecretGroups === 'function') syncSecretGroups();")
				})
			},
			func(st core.SecretGroupVoiceRoomState) {
				b, _ := json.Marshal(core.SanitizeSecretGroupVoiceStateForUI(c, st))
				js := fmt.Sprintf("if (typeof onSecretGroupVoiceState === 'function') onSecretGroupVoiceState(%s);", string(b))
				w.Dispatch(func() {
					w.Eval(js)
				})
			},
		)
	}

	c.OnUpdateAvailable = func(m *core.UpdateManifest, signers []string) {
		curCode, curName := core.GetCurrentAppVersion()
		if m == nil || !m.IsNewerThan(curCode, curName) {
			return
		}
		st := c.GetUpdateStatus()
		if hasUpd, _ := st["has_update"].(bool); !hasUpd {
			return
		}
		b, _ := json.Marshal(st)
		w.Dispatch(func() {
			w.Eval(fmt.Sprintf("if (typeof onUpdateAvailableDirect === 'function') onUpdateAvailableDirect(%s); else if (typeof syncStateWithBackend === 'function') syncStateWithBackend();", string(b)))
		})
	}

	isStartupPickerActive := startupAccountPicker

	media.CleanupStagedImages()

	_ = w.Bind("goClipboardGet", func() string {
		text := getSystemClipboard()
		res := map[string]string{"text": text}
		b, _ := json.Marshal(res)
		return string(b)
	})

	_ = w.Bind("goClipboardSet", func(text string) string {
		setSystemClipboard(text)
		return `{"ok": true}`
	})

	_ = w.Bind("goClipboardGetImage", func() string {
		res := stageImageFromSystemClipboard()
		b, _ := json.Marshal(res)
		return string(b)
	})

	_ = w.Bind("goStageImageDataURL", func(dataURL, fileName string) string {
		res := stageImageFromDataURL(dataURL, fileName)
		b, _ := json.Marshal(res)
		return string(b)
	})

	_ = w.Bind("goDiscardStagedImage", func(path string) string {
		media.DiscardStagedImage(path)
		return `{"ok": true}`
	})

	_ = w.Bind("goClipboardSetImage", func(source string, isBurn bool) string {
		if err := copyImageSourceToClipboard(source, isBurn, defaultAllowedDownloadRoots()); err != nil {
			b, _ := json.Marshal(map[string]interface{}{"ok": false, "error": err.Error()})
			return string(b)
		}
		return `{"ok": true}`
	})

	_ = w.Bind("goSendChatMessageWithReply", func(chatType, target, text, attachPath, replyToID, replyNick, replySnippet string, replyPartial bool) string {
		if attachPath != "" {
			defer media.DiscardStagedImage(attachPath)
		}
		eng := core.NewEngineWithClient(c)
		if err := eng.SendChatMessageWithReply(chatType, target, text, attachPath, replyToID, replyNick, replySnippet, replyPartial); err != nil {
			b, _ := json.Marshal(map[string]interface{}{"ok": false, "error": err.Error()})
			return string(b)
		}
		return `{"ok": true}`
	})

	_ = w.Bind("goForwardEchoToDM", func(target, area, eventID, author, subject, originalBody, commentary, attachRef string) string {
		eng := core.NewEngineWithClient(c)
		if err := eng.ForwardEchoMessageToDM(target, area, eventID, author, subject, originalBody, commentary, attachRef); err != nil {
			b, _ := json.Marshal(map[string]interface{}{"ok": false, "error": err.Error()})
			return string(b)
		}
		return `{"ok": true}`
	})

	_ = w.Bind("goSecretGroupSendMessageWithReply", func(groupID, text, replyToID, replyNick, replySnippet string, replyPartial bool) string {
		eng := core.NewEngineWithClient(c)
		return eng.SecretGroupSendMessageWithReply(groupID, text, replyToID, replyNick, replySnippet, replyPartial)
	})

	_ = w.Bind("goSendBurnImageDM", func(target, imagePath string, ttlSeconds int) string {
		if imagePath != "" {
			defer media.DiscardStagedImage(imagePath)
		}
		eng := core.NewEngineWithClient(c)
		if err := eng.SendBurnImageDM(target, imagePath, ttlSeconds); err != nil {
			b, _ := json.Marshal(map[string]interface{}{"ok": false, "error": err.Error()})
			return string(b)
		}
		return `{"ok": true}`
	})

	_ = w.Bind("goSecretGroupSendBurnImage", func(groupID, imagePath string, ttlSeconds int) string {
		if imagePath != "" {
			defer media.DiscardStagedImage(imagePath)
		}
		eng := core.NewEngineWithClient(c)
		return eng.SecretGroupSendBurnImage(groupID, imagePath, ttlSeconds)
	})

	_ = w.Bind("goUnblurBurnImage", func(scope, targetOrGroupID, msgID string) string {
		eng := core.NewEngineWithClient(c)
		var (
			burnID, token, mimeType string
			ttlSeconds              int
			plain                   []byte
			err                     error
		)
		if strings.EqualFold(strings.TrimSpace(scope), "sg") || strings.EqualFold(strings.TrimSpace(scope), "secret_group") {
			burnID, token, mimeType, ttlSeconds, plain, err = eng.SecretGroupUnblurImage(targetOrGroupID, msgID)
		} else {
			burnID, token, mimeType, ttlSeconds, plain, err = eng.UnblurDMImage(msgID)
		}
		if len(plain) > 0 {
			defer clear(plain)
		}
		if err != nil {
			b, _ := json.Marshal(map[string]interface{}{"ok": false, "error": err.Error()})
			return string(b)
		}
		burnURL := fmt.Sprintf("http://127.0.0.1:%d/burn-media?id=%s&token=%s", mediaHttpPort, url.QueryEscape(burnID), url.QueryEscape(token))
		imgB64 := base64.StdEncoding.EncodeToString(plain)
		b, _ := json.Marshal(map[string]interface{}{
			"ok":          true,
			"burn_id":     burnID,
			"token":       token,
			"mime_type":   mimeType,
			"ttl_seconds": ttlSeconds,
			"url":         burnURL,
			"image_b64":   imgB64,
		})
		return string(b)
	})

	_ = w.Bind("goBurnImageNow", func(scope, targetOrGroupID, msgID, burnID string) string {
		eng := core.NewEngineWithClient(c)
		var ok bool
		if strings.EqualFold(strings.TrimSpace(scope), "sg") || strings.EqualFold(strings.TrimSpace(scope), "secret_group") {
			ok = eng.SecretGroupBurnImageNow(targetOrGroupID, msgID, burnID)
		} else {
			ok = eng.BurnDMImageNow(msgID, burnID)
		}
		b, _ := json.Marshal(map[string]interface{}{"ok": ok})
		return string(b)
	})

	_ = w.Bind("goSetBurnCaptureProtection", func(enabled bool) string {
		applied := setBurnCaptureProtection(w.Window(), enabled)
		b, _ := json.Marshal(map[string]interface{}{"ok": true, "applied": applied, "enabled": enabled})
		return string(b)
	})

	_ = w.Bind("goLogJS", func(msg string) string {
		logger.Log("GUI_JS", "%s", msg)
		return `{"ok": true}`
	})

	// Bind Go API functions to JavaScript
	_ = w.Bind("goGetAppInfo", func(clientTreeVer ...interface{}) string {
		var clientTreeVersion int64
		if len(clientTreeVer) > 0 && clientTreeVer[0] != nil {
			switch v := clientTreeVer[0].(type) {
			case float64:
				clientTreeVersion = int64(v)
			case int64:
				clientTreeVersion = v
			case int:
				clientTreeVersion = int64(v)
			}
		}
		info := collectAppInfo(c, clientTreeVersion)
		info.StartupAccountPicker = isStartupPickerActive
		if isStartupPickerActive {
			info.IncomingDM = nil
			// Never suppress incoming call - voice calls take immediate priority
			info.IncomingFileOffer = nil
		}
		data, err := json.Marshal(info)
		if err != nil {
			logger.Log("GUI_API", "goGetAppInfo JSON marshal error: %v", err)
			return `{"error": "marshal failed"}`
		}
		return string(data)
	})

	_ = w.Bind("goDismissStartupPicker", func() string {
		if c != nil && c.Storage != nil && c.Storage.ProfileName != "" && !models.IsReservedProfileName(c.Storage.ProfileName) {
			isStartupPickerActive = false
			return `{"ok": true}`
		}
		return `{"ok": false, "error": "select or create a user profile first"}`
	})

	_ = w.Bind("goCheckClockSkew", func() string {
		return core.GetGlobalEngine().CheckClockSkewJSON()
	})

	_ = w.Bind("goDismissIncomingDM", func() string {
		c.ClearIncomingDMNotification()
		return `{"ok": true}`
	})

	_ = w.Bind("goAcceptFileOffer", func(sessionID string) string {
		var err error
		if sessionID != "" {
			err = c.AcceptTransfer(sessionID)
		} else {
			err = c.AcceptFileOffer()
		}
		if err != nil {
			return fmt.Sprintf(`{"ok": false, "error": %q}`, err.Error())
		}
		return `{"ok": true}`
	})

	_ = w.Bind("goRejectFileOffer", func(sessionID string) string {
		if sessionID != "" {
			c.CancelTransfer(sessionID)
		} else {
			c.RejectFileOffer()
		}
		return `{"ok": true}`
	})

	_ = w.Bind("goCancelTransfer", func(sessionID string) string {
		if sessionID != "" {
			c.CancelTransfer(sessionID)
		} else {
			c.RejectFileOffer()
		}
		return `{"ok": true}`
	})

	_ = w.Bind("goClearActiveTransferProgress", func() string {
		c.ClearActiveFileProgress()
		return `{"ok": true}`
	})

	_ = w.Bind("goRetryTransfer", func(sessionID string) string {
		err := c.RetryTransfer(sessionID)
		if err != nil {
			return fmt.Sprintf(`{"ok": false, "error": %q}`, err.Error())
		}
		return `{"ok": true}`
	})

	_ = w.Bind("goGetFileTransfers", func(direction string) string {
		return c.GetTransfersJSON(direction)
	})

	_ = w.Bind("goDeleteTransfer", func(sessionID string) string {
		err := c.DeleteTransfer(sessionID)
		if err != nil {
			return fmt.Sprintf(`{"ok": false, "error": %q}`, err.Error())
		}
		return `{"ok": true}`
	})

	_ = w.Bind("goCloseChat", func() string {
		c.SetActiveChatPeer("")
		c.ClearIncomingDMNotification()
		return `{"ok": true}`
	})

	_ = w.Bind("goSelectArea", func(areaName string) string {
		c.SwitchArea(areaName)
		return `{"ok": true}`
	})

	_ = w.Bind("goToggleThreadFold", func(threadKey string) string {
		c.ToggleThreadFold(threadKey)
		return `{"ok": true}`
	})

	_ = w.Bind("goSetThreadFold", func(threadKey string, folded bool) string {
		c.SetThreadFold(threadKey, folded)
		return `{"ok": true}`
	})

	_ = w.Bind("goMarkMessageRead", func(msgID string) string {
		c.MarkMessageAsRead(msgID)
		return `{"ok": true}`
	})

	_ = w.Bind("goMarkThreadRead", func(area, threadKey string) string {
		c.MarkThreadAsRead(area, threadKey)
		return `{"ok": true}`
	})

	_ = w.Bind("goCreateArea", func(name, desc string) string {
		ea, err := c.CreateEchoArea(name, desc)
		if err != nil {
			return fmt.Sprintf(`{"ok": false, "error": %q}`, err.Error())
		}
		c.SwitchArea(ea.Name)
		return `{"ok": true}`
	})

	_ = w.Bind("goRefreshArea", func() string {
		c.ReloadAreaFromStorage(c.Area)
		c.ForceReconnectRelays()
		c.RefreshAreaMessages()
		time.Sleep(600 * time.Millisecond)
		c.ReloadAreaFromStorage(c.Area)

		info := collectAppInfo(c, 0)
		data, _ := json.Marshal(info)
		return string(data)
	})

	_ = w.Bind("goPostMessage", func(target, subject, body string, isE2E bool, replyToID, attachPath string) string {
		body = strings.ReplaceAll(body, "\r\n", "\n")
		body = strings.ReplaceAll(body, "\r", "\n")
		areaName := c.Area
		if !isE2E && target != "" && target != "All" {
			if _, exists := c.AreasMap[strings.ToUpper(target)]; exists {
				areaName = strings.ToUpper(target)
			}
		}
		sigCfg := core.GetGlobalEngine().GetEchoSignatureSettings()
		signedBody := models.AppendConfiguredEchoSignature(body, areaName, c.GetNpub(), sigCfg.RandomEnabled, sigCfg.CustomText)
		ok, msg := c.PostMessage(target, subject, signedBody, isE2E, replyToID, attachPath)
		res := APIResponse{OK: ok, Error: msg}
		data, _ := json.Marshal(res)
		return string(data)
	})

	_ = w.Bind("goPostMessageAsync", func(target, subject, body string, isE2E bool, replyToID, attachPath string) string {
		jobID := fmt.Sprintf("post_%d", time.Now().UnixNano())
		job := &PostJobState{
			ID:       jobID,
			Running:  true,
			FileName: filepath.Base(attachPath),
		}
		postJobsMu.Lock()
		postJobs[jobID] = job
		postJobsMu.Unlock()

		go func() {
			bodyClean := strings.ReplaceAll(body, "\r\n", "\n")
			bodyClean = strings.ReplaceAll(bodyClean, "\r", "\n")
			areaName := c.Area
			if !isE2E && target != "" && target != "All" {
				if _, exists := c.AreasMap[strings.ToUpper(target)]; exists {
					areaName = strings.ToUpper(target)
				}
			}
			sigCfg := core.GetGlobalEngine().GetEchoSignatureSettings()
			signedBody := models.AppendConfiguredEchoSignature(bodyClean, areaName, c.GetNpub(), sigCfg.RandomEnabled, sigCfg.CustomText)
			ok, msg := c.PostMessage(target, subject, signedBody, isE2E, replyToID, attachPath)

			postJobsMu.Lock()
			if j, exists := postJobs[jobID]; exists {
				j.Running = false
				j.Done = true
				j.OK = ok
				j.Error = msg
				if ok {
					j.Percent = 100
				}
			}
			postJobsMu.Unlock()
		}()

		data, _ := json.Marshal(map[string]interface{}{"ok": true, "job_id": jobID})
		return string(data)
	})

	_ = w.Bind("goGetPostJobStatus", func(jobID string) string {
		postJobsMu.RLock()
		job, exists := postJobs[jobID]
		if !exists {
			postJobsMu.RUnlock()
			return `{"ok": false, "error": "Job not found"}`
		}
		st := *job
		postJobsMu.RUnlock()

		if st.Running {
			if prog := c.GetActiveFileProgress(); prog != nil {
				st.Percent = prog.Percent
				st.BytesDone = prog.BytesDone
				st.FileSize = prog.FileSize
				if prog.SpeedBytesSec > 0 {
					st.SpeedStr = fmt.Sprintf("%s/s", client.FormatFileSize(prog.SpeedBytesSec))
				}
			}
		}

		data, _ := json.Marshal(map[string]interface{}{
			"ok":         true,
			"job_id":     st.ID,
			"running":    st.Running,
			"done":       st.Done,
			"status_ok":  st.OK,
			"error":      st.Error,
			"file_name":  st.FileName,
			"percent":    st.Percent,
			"bytes_done": st.BytesDone,
			"file_size":  st.FileSize,
			"speed_str":  st.SpeedStr,
		})
		return string(data)
	})

	_ = w.Bind("goAddContact", func(nick, addr string) string {
		ok, msg := c.Storage.AddContact(nick, addr, "contact")
		res := APIResponse{OK: ok, Error: msg}
		data, _ := json.Marshal(res)
		return string(data)
	})

	_ = w.Bind("goDeleteContact", func(pubkey string) string {
		ok, msg := c.Storage.DeletePeerByPubKey(pubkey)
		res := APIResponse{OK: ok, Error: msg}
		data, _ := json.Marshal(res)
		return string(data)
	})

	_ = w.Bind("goCleanupContactsWithoutChat", func() string {
		count := c.CleanupContactsWithoutChat()
		res := map[string]interface{}{
			"ok":            true,
			"deleted_count": count,
			"message":       fmt.Sprintf("Removed %d contacts without chats", count),
		}
		data, _ := json.Marshal(res)
		return string(data)
	})

	_ = w.Bind("goGetDirectoryEntries", func() string {
		entries := c.GetDirectoryEntries()
		if entries == nil {
			entries = make([]models.DirectoryEntry, 0)
		}
		data, _ := json.Marshal(entries)
		return string(data)
	})

	_ = w.Bind("goIsSelfInDirectory", func() string {
		isSelf := c.IsSelfInDirectory()
		res := map[string]interface{}{"is_self": isSelf}
		data, _ := json.Marshal(res)
		return string(data)
	})

	_ = w.Bind("goPublishToDirectory", func(nick, about string) string {
		ok, msg := c.PublishToDirectory(nick, about)
		res := APIResponse{OK: ok, Error: msg}
		data, _ := json.Marshal(res)
		return string(data)
	})

	_ = w.Bind("goRemoveFromDirectory", func() string {
		ok, msg := c.RemoveFromDirectory()
		res := APIResponse{OK: ok, Error: msg}
		data, _ := json.Marshal(res)
		return string(data)
	})

	_ = w.Bind("goFetchDirectory", func() string {
		c.FetchDirectory()
		return `{"ok": true}`
	})

	_ = w.Bind("goProbePeerCaps", func(nick string) string {
		c.ProbePeerCapabilities(nick)
		return `{"ok": true}`
	})

	_ = w.Bind("goGetCallCompatibilityMatrix", func(nick string) string {
		return c.GetCallCompatibilityMatrixJSON(nick)
	})

	_ = w.Bind("goStartCall", func(nick, mode string) string {
		if mode == "" {
			mode = "relay"
		}
		ok := c.StartCall(nick, mode)
		if ok {
			callStartTime = time.Now()
			w.Dispatch(func() {
				w.Eval("if (typeof callGo === 'function') { callGo('goGetCallStatus').then(st => { if (st && st.is_active && typeof showCallBar === 'function') showCallBar(st); }); }")
			})
		}
		res := APIResponse{OK: ok}
		if !ok {
			res.Error = fmt.Sprintf("Failed to start call (contact '%s' not found or audio error)", nick)
		}
		data, _ := json.Marshal(res)
		return string(data)
	})

	_ = w.Bind("goAcceptCall", func() string {
		tui.StopRingtone()
		tui.StopDialingTone()
		c.AcceptIncomingCall()
		callStartTime = time.Now()
		w.Dispatch(func() {
			w.Eval("if (typeof callGo === 'function') { callGo('goGetCallStatus').then(st => { if (st && st.is_active && typeof showCallBar === 'function') showCallBar(st); }); }")
		})
		return `{"ok": true}`
	})

	_ = w.Bind("goHangupCall", func() string {
		tui.StopRingtone()
		tui.StopDialingTone()
		c.HangupCall()
		callStartTime = time.Time{}
		w.Dispatch(func() {
			w.Eval("if (typeof hideCallBar === 'function') hideCallBar(); if (typeof hideIncomingCallDirect === 'function') hideIncomingCallDirect();")
		})
		return `{"ok": true}`
	})

	_ = w.Bind("goToggleEchoMode", func() string {
		enabled := c.ToggleEchoMode()
		data, _ := json.Marshal(map[string]interface{}{"ok": true, "echo_mode": enabled})
		return string(data)
	})

	_ = w.Bind("goListDirectory", func(dirPath string) string {
		if dirPath == "" {
			if wd, err := os.Getwd(); err == nil {
				dirPath = wd
			} else {
				dirPath = "."
			}
		}
		if strings.HasPrefix(dirPath, "~") {
			if h, err := os.UserHomeDir(); err == nil {
				dirPath = filepath.Join(h, strings.TrimPrefix(dirPath, "~"))
			}
		}
		absPath, err := filepath.Abs(dirPath)
		if err != nil {
			absPath = dirPath
		}

		entries, err := os.ReadDir(absPath)
		if err != nil {
			res := FileBrowserResponse{OK: false, Error: err.Error(), CurrentDir: absPath}
			b, _ := json.Marshal(res)
			return string(b)
		}

		parentDir := filepath.Dir(absPath)
		if parentDir == absPath {
			parentDir = ""
		}

		var items []FileBrowserItem
		var dirItems []FileBrowserItem
		var fileItems []FileBrowserItem

		for _, e := range entries {
			name := e.Name()
			if strings.HasPrefix(name, ".") {
				continue
			}
			fPath := filepath.Join(absPath, name)
			info, iErr := e.Info()
			var sz int64
			modTimeStr := ""
			if iErr == nil {
				sz = info.Size()
				modTimeStr = info.ModTime().Format("02.01 15:04")
			}
			isDir := e.IsDir()
			icon, typeName, isImage := getFileBrowserTypeInfo(name, isDir)

			item := FileBrowserItem{
				Name:          name,
				Path:          fPath,
				IsDir:         isDir,
				Size:          sz,
				SizeFormatted: client.FormatFileSize(sz),
				Icon:          icon,
				TypeName:      typeName,
				IsImage:       isImage,
				ModTime:       modTimeStr,
			}
			if isDir {
				dirItems = append(dirItems, item)
			} else {
				fileItems = append(fileItems, item)
			}
		}

		sort.Slice(dirItems, func(i, j int) bool {
			return strings.ToLower(dirItems[i].Name) < strings.ToLower(dirItems[j].Name)
		})
		sort.Slice(fileItems, func(i, j int) bool {
			return strings.ToLower(fileItems[i].Name) < strings.ToLower(fileItems[j].Name)
		})

		items = append(items, dirItems...)
		items = append(items, fileItems...)

		// Quick paths
		var quickPaths []QuickPathItem
		if wd, err := os.Getwd(); err == nil {
			quickPaths = append(quickPaths, QuickPathItem{Name: "Project", Path: wd, Icon: "⚡"})
		}
		if home, err := os.UserHomeDir(); err == nil {
			quickPaths = append(quickPaths, QuickPathItem{Name: "Home (~)", Path: home, Icon: "🏠"})
			desktop := filepath.Join(home, "Desktop")
			if _, err := os.Stat(desktop); err == nil {
				quickPaths = append(quickPaths, QuickPathItem{Name: "Desktop", Path: desktop, Icon: "🖥️"})
			}
			downloads := filepath.Join(home, "Downloads")
			if _, err := os.Stat(downloads); err == nil {
				quickPaths = append(quickPaths, QuickPathItem{Name: "Downloads", Path: downloads, Icon: "📥"})
			}
			documents := filepath.Join(home, "Documents")
			if _, err := os.Stat(documents); err == nil {
				quickPaths = append(quickPaths, QuickPathItem{Name: "Documents", Path: documents, Icon: "📑"})
			} else {
				docEng := filepath.Join(home, "Documents")
				if _, err := os.Stat(docEng); err == nil {
					quickPaths = append(quickPaths, QuickPathItem{Name: "Documents", Path: docEng, Icon: "📑"})
				}
			}
		}

		res := FileBrowserResponse{
			OK:         true,
			CurrentDir: absPath,
			ParentDir:  parentDir,
			QuickPaths: quickPaths,
			Items:      items,
		}
		data, _ := json.Marshal(res)
		return string(data)
	})

	_ = w.Bind("goGetFilePreview", func(filePath string) string {
		fi, err := os.Stat(filePath)
		if err != nil || fi.IsDir() {
			return `{"ok": false, "error": "Not a file"}`
		}

		fName := filepath.Base(filePath)
		sz := fi.Size()
		szStr := client.FormatFileSize(sz)
		_, _, isImg := getFileBrowserTypeInfo(fName, false)

		dataURI := ""
		if isImg && sz < 10*1024*1024 {
			if b, err := os.ReadFile(filePath); err == nil {
				ext := strings.ToLower(filepath.Ext(filePath))
				compBytes, mime := client.CompressImageAttachmentToBudget(b, ext, 180*1024)
				if len(compBytes) > 0 {
					b64 := base64.StdEncoding.EncodeToString(compBytes)
					dataURI = fmt.Sprintf("data:%s;base64,%s", mime, b64)
				}
			}
		}

		res := FilePreviewResponse{
			OK:        true,
			FilePath:  filePath,
			FileName:  fName,
			SizeStr:   szStr,
			SizeBytes: sz,
			IsImage:   isImg,
			DataURI:   dataURI,
		}
		data, _ := json.Marshal(res)
		return string(data)
	})

	_ = w.Bind("goGetMediaDataURI", func(filePath string) string {
		if filePath == "" {
			return `{"ok": false, "error": "empty path"}`
		}
		fi, err := os.Stat(filePath)
		if err != nil || fi.IsDir() {
			return `{"ok": false, "error": "file not found"}`
		}
		// Refuse to Base64 encode files larger than 5MB to prevent WebKit IPC memory exhaustion and crash
		if fi.Size() > 5*1024*1024 {
			return fmt.Sprintf(`{"ok": false, "too_large": true, "size": %d, "error": "File exceeds 5 MB for inline Base64. Use the system player."}`, fi.Size())
		}
		b, err := os.ReadFile(filePath)
		if err != nil {
			return fmt.Sprintf(`{"ok": false, "error": %q}`, err.Error())
		}
		ext := strings.ToLower(filepath.Ext(filePath))
		mime := "video/mp4"
		switch ext {
		case ".webm":
			mime = "video/webm"
		case ".mov":
			mime = "video/quicktime"
		case ".mkv":
			mime = "video/x-matroska"
		case ".mp3":
			mime = "audio/mpeg"
		case ".ogg", ".opus":
			mime = "audio/ogg"
		case ".wav":
			mime = "audio/wav"
		default:
			if isImageFileName(filePath) {
				mime = "image/jpeg"
			}
		}
		b64 := base64.StdEncoding.EncodeToString(b)
		dataURI := fmt.Sprintf("data:%s;base64,%s", mime, b64)
		res := map[string]interface{}{
			"ok":       true,
			"data_uri": dataURI,
			"mime":     mime,
			"size":     fi.Size(),
			"name":     filepath.Base(filePath),
		}
		data, _ := json.Marshal(res)
		return string(data)
	})

	_ = w.Bind("goGetMediaURL", func(filePath string) string {
		if filePath == "" || mediaHttpPort == 0 {
			return `{"ok": false, "url": ""}`
		}
		filePath = strings.TrimPrefix(filePath, "file://")
		filePath = strings.TrimPrefix(filePath, "file:")
		cleanPath := filepath.Clean(filePath)
		if !filepath.IsAbs(cleanPath) {
			if abs, err := filepath.Abs(cleanPath); err == nil && abs != "" {
				cleanPath = abs
			} else {
				cleanPath = filepath.Join(".", cleanPath)
			}
		}
		if isKnownClientAttachmentPath(c, cleanPath) {
			registerAllowedLocalMediaFile(cleanPath)
		}
		mediaURL := fmt.Sprintf("http://127.0.0.1:%d/media?path=%s&token=%s", mediaHttpPort, url.QueryEscape(cleanPath), url.QueryEscape(mediaHttpToken))
		b, _ := json.Marshal(map[string]interface{}{
			"ok":  true,
			"url": mediaURL,
		})
		return string(b)
	})

	_ = w.Bind("goDownloadAndDecryptMedia", func(mediaURL string, allowDirect bool) string {
		go func() {
			_, _ = c.DownloadAndDecryptMedia(mediaURL, allowDirect)
		}()
		return `{"ok": true, "in_progress": true, "message": "Downloading media file in background..."}`
	})

	_ = w.Bind("goDownloadAndDecryptMediaConfirmed", func(mediaURL string, allowDirect bool, confirmLarge bool) string {
		go func() {
			_, _ = c.DownloadAndDecryptMediaWithConfirm(mediaURL, allowDirect, confirmLarge, "", false)
		}()
		return `{"ok": true, "in_progress": true, "message": "Downloading large media file in background..."}`
	})

	_ = w.Bind("goTouchUserActivity", func() {
		if c != nil {
			c.TouchUserActivity()
		}
	})
	if c != nil {
		c.OnMaintenanceStateChanged = func(active bool, msg string) {
			w.Dispatch(func() {
				w.Eval(fmt.Sprintf("window.onMaintenanceState && window.onMaintenanceState(%v, %q);", active, msg))
			})
		}
	}

	_ = w.Bind("goOpenFile", func(filePath string) string {
		if filePath == "" {
			return `{"ok": false, "error": "empty path"}`
		}
		safePath, err := validateOpenFileTarget(filePath, defaultAllowedDownloadRoots, false)
		if err != nil {
			return fmt.Sprintf(`{"ok": false, "error": %q}`, err.Error())
		}
		var cmd *exec.Cmd
		switch runtime.GOOS {
		case "darwin":
			cmd = exec.Command("open", safePath)
		case "windows":
			cmd = exec.Command("cmd", "/c", "start", "", safePath)
		default:
			cmd = exec.Command("xdg-open", safePath)
		}
		if err := cmd.Start(); err != nil {
			return fmt.Sprintf(`{"ok": false, "error": %q}`, err.Error())
		}
		return `{"ok": true}`
	})

	_ = w.Bind("goOpenURL", func(rawURL string) string {
		rawURL = strings.TrimSpace(rawURL)
		if rawURL == "" {
			return `{"ok": false, "error": "empty url"}`
		}
		lower := strings.ToLower(rawURL)
		if !strings.HasPrefix(lower, "http://") && !strings.HasPrefix(lower, "https://") && !strings.HasPrefix(lower, "gemini://") && !strings.HasPrefix(lower, "magnet:") {
			return `{"ok": false, "error": "unsupported url scheme"}`
		}
		var cmd *exec.Cmd
		switch runtime.GOOS {
		case "darwin":
			cmd = exec.Command("open", rawURL)
		case "windows":
			cmd = exec.Command("cmd", "/c", "start", "", rawURL)
		default:
			cmd = exec.Command("xdg-open", rawURL)
		}
		if err := cmd.Start(); err != nil {
			return fmt.Sprintf(`{"ok": false, "error": %q}`, err.Error())
		}
		return `{"ok": true}`
	})

	_ = w.Bind("goShowInFolder", func(filePath string) string {
		if filePath == "" {
			return `{"ok": false, "error": "empty path"}`
		}
		var cmd *exec.Cmd
		switch runtime.GOOS {
		case "darwin":
			cmd = exec.Command("open", "-R", filePath)
		case "windows":
			cmd = exec.Command("explorer.exe", "/select,", filePath)
		default:
			dir := filepath.Dir(filePath)
			cmd = exec.Command("xdg-open", dir)
		}
		if err := cmd.Start(); err != nil {
			return fmt.Sprintf(`{"ok": false, "error": %q}`, err.Error())
		}
		return `{"ok": true}`
	})

	_ = w.Bind("goSaveRecordedMedia", func(fileName, base64Data string) string {
		if fileName == "" {
			fileName = fmt.Sprintf("recorded_%d.webm", time.Now().Unix())
		}
		cleanB64 := base64Data
		if idx := strings.Index(cleanB64, ","); idx != -1 {
			cleanB64 = cleanB64[idx+1:]
		}
		rawBytes, err := base64.StdEncoding.DecodeString(cleanB64)
		if err != nil {
			return fmt.Sprintf(`{"ok": false, "error": "base64 decode error: %s"}`, err.Error())
		}
		targetDir := filepath.Join(models.DOWNLOAD_DIR, c.Nickname)
		_ = os.MkdirAll(targetDir, 0755)
		savePath := filepath.Join(targetDir, fileName)
		if err := os.WriteFile(savePath, rawBytes, 0644); err != nil {
			return fmt.Sprintf(`{"ok": false, "error": "file write error: %s"}`, err.Error())
		}
		absPath, _ := filepath.Abs(savePath)
		return fmt.Sprintf(`{"ok": true, "path": %q, "file_name": %q, "size": %d}`, absPath, fileName, len(rawBytes))
	})

	_ = w.Bind("goGetRingtoneDataURI", func() string {
		execPath, _ := os.Executable()
		execDir := filepath.Dir(execPath)
		home, _ := os.UserHomeDir()
		candidates := []string{
			"music/ringtone.mp3",
			"./music/ringtone.mp3",
			"../music/ringtone.mp3",
			filepath.Join(execDir, "music", "ringtone.mp3"),
			filepath.Join(execDir, "ringtone.mp3"),
			filepath.Join(execDir, "sounds", "ringtone.mp3"),
			filepath.Join(home, ".nostr_golded", "sounds", "ringtone.mp3"),
			filepath.Join(home, ".nostr_golded", "music", "ringtone.mp3"),
			filepath.Join(home, ".nostr_golded", "ringtone.mp3"),
			"go/pkg/gui/web/sounds/ringtone.mp3",
			"sounds/ringtone.mp3",
			"assets/ringtone.mp3",
			"ringtone.mp3",
		}
		for _, path := range candidates {
			if data, err := os.ReadFile(path); err == nil && len(data) > 0 {
				b64 := base64.StdEncoding.EncodeToString(data)
				return fmt.Sprintf("data:audio/mpeg;base64,%s", b64)
			}
		}
		if data, err := webFS.ReadFile("web/sounds/ringtone.mp3"); err == nil && len(data) > 0 {
			b64 := base64.StdEncoding.EncodeToString(data)
			return fmt.Sprintf("data:audio/mpeg;base64,%s", b64)
		}
		return ""
	})

	_ = w.Bind("goStartRingtone", func() string {
		tui.StartRingtone()
		return `{"ok": true}`
	})

	_ = w.Bind("goStopRingtone", func() string {
		tui.StopRingtone()
		return `{"ok": true}`
	})

	_ = w.Bind("goStartDialingTone", func() string {
		tui.StartDialingTone()
		return `{"ok": true}`
	})

	_ = w.Bind("goStopDialingTone", func() string {
		tui.StopDialingTone()
		return `{"ok": true}`
	})

	_ = w.Bind("goSetTorAllowDirectFallback", func(allow bool) string {
		if c.TorMgr != nil {
			c.TorMgr.SetAllowDirectFallback(allow)
		}
		return `{"ok": true}`
	})

	_ = w.Bind("goGetPrivacyModeState", func() string {
		eng := core.GetGlobalEngine()
		mode := eng.GetPrivacyMode()
		configured := eng.IsPrivacyModeConfigured()
		if c != nil && c.Storage != nil {
			if pol, err := c.Storage.GetProfileSecurityPolicy(); err == nil {
				mode = pol.PrivacyMode
				configured = pol.PrivacyModeConfigured
			}
		}
		torRunning := c.TorMgr != nil && (c.TorMgr.IsTorRunning || c.TorMgr.CheckTorAvailability())
		canSend := mode != core.PrivacyModeSecret || torRunning
		out, _ := json.Marshal(map[string]interface{}{
			"mode":       mode,
			"configured": configured,
			"torRunning": torRunning,
			"canSend":    canSend,
		})
		return string(out)
	})

	_ = w.Bind("goSetPrivacyMode", func(mode string) string {
		eng := core.GetGlobalEngine()
		if err := eng.SetPrivacyMode(mode); err != nil {
			out, _ := json.Marshal(map[string]interface{}{"ok": false, "error": err.Error()})
			return string(out)
		}
		trimmed := strings.ToLower(strings.TrimSpace(mode))
		if c != nil && c.Storage != nil {
			if pol, pErr := c.Storage.GetProfileSecurityPolicy(); pErr == nil {
				pol.PrivacyMode = trimmed
				pol.PrivacyModeConfigured = true
				_ = c.Storage.SaveProfileSecurityPolicy(pol)
			}
		}
		isSecret := trimmed == core.PrivacyModeSecret
		if c.TorMgr != nil {
			c.TorMgr.SetStrictTorOnly(isSecret)
			if isSecret {
				c.TorMgr.ProbeTor()
			}
			c.ReconnectAllRelays()
		}
		torRunning := c.TorMgr != nil && c.TorMgr.IsTorRunning
		out, _ := json.Marshal(map[string]interface{}{
			"ok":         true,
			"mode":       trimmed,
			"configured": true,
			"torRunning": torRunning,
			"canSend":    !isSecret || torRunning,
		})
		return string(out)
	})

	_ = w.Bind("goGetEchoSignatureSettings", func() string {
		eng := core.GetGlobalEngine()
		return eng.GetEchoSignatureSettingsJSON()
	})

	_ = w.Bind("goSetEchoSignatureSettings", func(randomEnabled bool, customText string) string {
		eng := core.GetGlobalEngine()
		if err := eng.SetEchoSignatureSettings(randomEnabled, customText); err != nil {
			out, _ := json.Marshal(map[string]interface{}{"ok": false, "error": err.Error()})
			return string(out)
		}
		cfg := eng.GetEchoSignatureSettings()
		out, _ := json.Marshal(map[string]interface{}{
			"ok":                      true,
			"echo_sig_random_enabled": cfg.RandomEnabled,
			"echo_sig_custom_text":    cfg.CustomText,
		})
		return string(out)
	})

	_ = w.Bind("goGetContentSecuritySettings", func() string {
		if c != nil && c.Storage != nil {
			if pol, err := c.Storage.GetProfileSecurityPolicy(); err == nil {
				raw, _ := json.Marshal(pol.ContentSecurity)
				return string(raw)
			}
		}
		eng := core.GetGlobalEngine()
		return eng.GetContentSecuritySettingsJSON()
	})

	_ = w.Bind("goSetContentSecuritySettings", func(rawJSON string) string {
		var csCfg models.ContentSecurityConfig
		if err := json.Unmarshal([]byte(rawJSON), &csCfg); err != nil {
			out, _ := json.Marshal(map[string]interface{}{"ok": false, "error": err.Error()})
			return string(out)
		}
		csCfg = models.NormalizeContentSecurityConfig(csCfg)
		if c != nil && c.Storage != nil {
			if pol, err := c.Storage.GetProfileSecurityPolicy(); err == nil {
				pol.ContentSecurity = csCfg
				if sErr := c.Storage.SaveProfileSecurityPolicy(pol); sErr != nil {
					out, _ := json.Marshal(map[string]interface{}{"ok": false, "error": sErr.Error()})
					return string(out)
				}
				out, _ := json.Marshal(map[string]interface{}{"ok": true, "config": csCfg})
				return string(out)
			}
		}
		eng := core.GetGlobalEngine()
		if err := eng.SetContentSecuritySettingsJSON(rawJSON); err != nil {
			out, _ := json.Marshal(map[string]interface{}{"ok": false, "error": err.Error()})
			return string(out)
		}
		out, _ := json.Marshal(map[string]interface{}{
			"ok":     true,
			"config": eng.GetContentSecuritySettings(),
		})
		return string(out)
	})

	_ = w.Bind("goApplyContentSecurityPreset", func(preset string) string {
		csCfg := models.ContentSecurityPresetConfig(preset)
		if c != nil && c.Storage != nil {
			if pol, err := c.Storage.GetProfileSecurityPolicy(); err == nil {
				pol.ContentSecurity = csCfg
				if sErr := c.Storage.SaveProfileSecurityPolicy(pol); sErr != nil {
					out, _ := json.Marshal(map[string]interface{}{"ok": false, "error": sErr.Error()})
					return string(out)
				}
				out, _ := json.Marshal(map[string]interface{}{"ok": true, "config": csCfg})
				return string(out)
			}
		}
		eng := core.GetGlobalEngine()
		cfg, err := eng.ApplyContentSecurityPreset(preset)
		if err != nil {
			out, _ := json.Marshal(map[string]interface{}{"ok": false, "error": err.Error()})
			return string(out)
		}
		out, _ := json.Marshal(map[string]interface{}{
			"ok":     true,
			"config": cfg,
		})
		return string(out)
	})

	_ = w.Bind("goGetProfileSecurityPolicy", func() string {
		if c != nil && c.Storage != nil {
			if pol, err := c.Storage.GetProfileSecurityPolicy(); err == nil {
				raw, _ := json.Marshal(pol)
				return string(raw)
			}
		}
		return core.GetGlobalEngine().GetProfileSecurityPolicyJSON()
	})

	_ = w.Bind("goSetProfileSecurityPolicy", func(rawJSON string) string {
		var pol models.ProfileSecurityPolicy
		if err := json.Unmarshal([]byte(rawJSON), &pol); err != nil {
			out, _ := json.Marshal(map[string]interface{}{"ok": false, "error": err.Error()})
			return string(out)
		}
		pol = models.NormalizeProfileSecurityPolicy(pol)
		if c != nil && c.Storage != nil {
			if err := c.Storage.SaveProfileSecurityPolicy(pol); err != nil {
				out, _ := json.Marshal(map[string]interface{}{"ok": false, "error": err.Error()})
				return string(out)
			}
			isSecret := strings.EqualFold(pol.PrivacyMode, core.PrivacyModeSecret)
			if c.TorMgr != nil {
				c.TorMgr.SetStrictTorOnly(isSecret)
				if isSecret {
					c.TorMgr.ProbeTor()
				}
				c.ReconnectAllRelays()
			}
			c.SetCoverTrafficEnabled(pol.CoverTrafficEnabled)
			out, _ := json.Marshal(map[string]interface{}{"ok": true, "policy": pol})
			return string(out)
		}
		out, _ := json.Marshal(map[string]interface{}{"ok": false, "error": "no active profile"})
		return string(out)
	})

	_ = w.Bind("goGetProfileLockInfo", func(profileName, networkKey string) string {
		return core.GetGlobalEngine().GetProfileLockInfoJSON(profileName, networkKey)
	})

	_ = w.Bind("goLockActiveProfile", func() string {
		core.GetGlobalEngine().LockActiveProfile()
		if c != nil {
			c.DestroyPrivKey()
			for _, rc := range c.RelayConns {
				if rc != nil {
					rc.Close()
				}
			}
			c.StopCoverTraffic()
		}
		isStartupPickerActive = true
		return `{"ok": true}`
	})

	_ = w.Bind("goUnlockProfileWithPassphrase", func(profileName, networkKey, passphrase string) string {
		if err := core.GetGlobalEngine().UnlockProfileDEKWithPassphrase(profileName, networkKey, passphrase); err != nil {
			b, _ := json.Marshal(APIResponse{OK: false, Error: err.Error()})
			return string(b)
		}
		sanKey := models.SanitizeNetworkKey(networkKey)
		if sanKey == "" {
			sanKey = models.BBS_NETWORK_TAG
		}
		if err := c.SwitchProfile(profileName, sanKey); err != nil {
			b, _ := json.Marshal(APIResponse{OK: false, Error: err.Error()})
			return string(b)
		}
		isStartupPickerActive = false
		core.SaveLastSession(profileName, sanKey)
		b, _ := json.Marshal(APIResponse{OK: true})
		return string(b)
	})

	_ = w.Bind("goUnlockProfileWithRecovery", func(profileName, networkKey, recoveryPassphrase string) string {
		if err := core.GetGlobalEngine().UnlockProfileDEKWithRecovery(profileName, networkKey, recoveryPassphrase); err != nil {
			b, _ := json.Marshal(APIResponse{OK: false, Error: err.Error()})
			return string(b)
		}
		sanKey := models.SanitizeNetworkKey(networkKey)
		if sanKey == "" {
			sanKey = models.BBS_NETWORK_TAG
		}
		if err := c.SwitchProfile(profileName, sanKey); err != nil {
			b, _ := json.Marshal(APIResponse{OK: false, Error: err.Error()})
			return string(b)
		}
		isStartupPickerActive = false
		core.SaveLastSession(profileName, sanKey)
		b, _ := json.Marshal(APIResponse{OK: true})
		return string(b)
	})

	_ = w.Bind("goToggleTor", func() string {
		if c.TorMgr != nil {
			c.ToggleTor()
		}
		info := collectAppInfo(c, 0)
		data, _ := json.Marshal(info)
		return string(data)
	})

	_ = w.Bind("goGetChatHistory", func(chatType, target string) string {
		myPKHex := strings.ToLower(hex.EncodeToString(c.PubKeyBytes))
		var msgs []*models.Message
		title := ""
		subtitle := ""
		targetPK := ""
		targetNpub := ""
		peerOnline := ""
		peerNick := ""

		if chatType == "e2e" {
			cleanTarget := strings.TrimSpace(target)
			targetPK = cleanTarget
			if len(targetPK) != 64 || strings.HasPrefix(targetPK, "npub1") {
				targetPK = c.ResolveTargetPubkey(cleanTarget)
			} else {
				targetPK = strings.ToLower(targetPK)
			}
			if targetPK == "" && c.Storage != nil {
				targetPK = c.Storage.ResolveNickToPubkey(cleanTarget)
			}
			if targetPK == "" {
				errMsg := fmt.Sprintf("Contact '%s' not found", target)
				res := ChatHistoryResponse{
					OK:         false,
					Error:      errMsg,
					ChatType:   "e2e",
					Target:     cleanTarget,
					TargetNick: cleanTarget,
					Title:      fmt.Sprintf("🔒 <%s>", cleanTarget),
					Subtitle:   errMsg,
					Messages:   []ChatMessageItem{},
				}
				b, _ := json.Marshal(res)
				return string(b)
			}
			targetNpub = c.GetNpubForPK(targetPK)
			c.SetActiveChatPeer(targetPK)
			c.ClearIncomingDMNotification()
			// Get all chat messages for this peer, ensuring ONLY E2E messages
			rawChatMsgs := c.GetChatMessages(targetPK)
			for _, m := range rawChatMsgs {
				if m != nil && m.IsE2E {
					msgs = append(msgs, m)
				}
			}

			peerNick = ""
			if r := c.ResolveNick(targetPK); r != "" && len(r) != 64 && !strings.HasPrefix(r, "npub1") && (len(targetPK) < 8 || r != targetPK[:8]) {
				peerNick = r
			}
			if peerNick == "" {
				for _, m := range msgs {
					if m != nil && !strings.EqualFold(m.FromPK, myPKHex) {
						if m.From != "" && len(m.From) != 64 && !strings.HasPrefix(m.From, "npub1") && (len(targetPK) < 8 || m.From != targetPK[:8]) {
							peerNick = m.From
							break
						}
						if m.PeerNick != "" && len(m.PeerNick) != 64 && !strings.HasPrefix(m.PeerNick, "npub1") && (len(targetPK) < 8 || m.PeerNick != targetPK[:8]) {
							peerNick = m.PeerNick
							break
						}
					}
				}
			}
			if peerNick == "" {
				if target != "" && len(target) != 64 && !strings.HasPrefix(target, "npub1") && (len(targetPK) < 8 || target != targetPK[:8]) {
					peerNick = target
				} else {
					peerNick = targetPK[:min(8, len(targetPK))]
				}
			}

			st, _, _ := c.GetPeerPresence(targetPK)
			peerOnline = st
			title = fmt.Sprintf("🔒 Private E2E chat: <%s>", peerNick)
			subtitle = fmt.Sprintf("E2E NIP-04 (Encrypted P2P) • Status: %s", st)
		} else {
			c.SetActiveChatPeer("")
			// Group Chat in current conference (PUBLIC Nostr Channel Kind 42)
			currentArea := c.Area
			if currentArea == "" || currentArea == "NETMAIL" {
				if len(c.AreasList) > 1 {
					currentArea = c.AreasList[1].Name
				} else if len(c.AreasList) > 0 {
					currentArea = c.AreasList[0].Name
				} else {
					currentArea = models.DefaultGeneralArea(os.Getenv("NOSTR_BBS_LANG"))
				}
			}

			// If target matches a known area name, switch to that area
			targetUpper := strings.ToUpper(strings.TrimSpace(target))
			if _, isArea := c.AreasMap[targetUpper]; isArea && targetUpper != "NETMAIL" {
				currentArea = targetUpper
			}

			isAreaWide := target == "" ||
				strings.EqualFold(target, "General Chat") ||
				strings.EqualFold(target, "Chat") ||
				strings.EqualFold(target, "all") ||
				strings.EqualFold(target, "All") ||
				strings.EqualFold(target, "Direct Messages") ||
				strings.EqualFold(target, "Direct Message (E2E)") ||
				strings.EqualFold(target, currentArea)

			if isAreaWide {
				// Load all messages of current conference
				rawAreaMsgs := c.AreaRawMessages[currentArea]
				if len(rawAreaMsgs) == 0 && c.Area == currentArea {
					rawAreaMsgs = c.RawMessages
				}
				if len(rawAreaMsgs) == 0 {
					for _, th := range c.AreaThreadsMap[currentArea] {
						if th != nil {
							rawAreaMsgs = append(rawAreaMsgs, th.GetMessages()...)
						}
					}
				}
				for _, m := range rawAreaMsgs {
					if m != nil && !m.IsE2E {
						msgs = append(msgs, m)
					}
				}
				title = fmt.Sprintf("👥 Conference chat: %s", currentArea)
				subtitle = fmt.Sprintf("Public channel (Kind 42) • Total messages: %d", len(msgs))
			} else {
				// Specific topic / thread chat
				topic := target
				normKey := fmt.Sprintf("echo_%s", strings.ToLower(models.NormalizeTopicKey(topic)))
				rawEchoMsgs := c.GetThreadMessages(normKey)
				for _, m := range rawEchoMsgs {
					if m != nil && !m.IsE2E {
						msgs = append(msgs, m)
					}
				}

				// If specific topic has no messages yet, fall back to area messages so the window is never blank
				if len(msgs) == 0 {
					rawAreaMsgs := c.AreaRawMessages[currentArea]
					if len(rawAreaMsgs) == 0 && c.Area == currentArea {
						rawAreaMsgs = c.RawMessages
					}
					if len(rawAreaMsgs) == 0 {
						for _, th := range c.AreaThreadsMap[currentArea] {
							if th != nil {
								rawAreaMsgs = append(rawAreaMsgs, th.GetMessages()...)
							}
						}
					}
					for _, m := range rawAreaMsgs {
						if m != nil && !m.IsE2E {
							msgs = append(msgs, m)
						}
					}
					title = fmt.Sprintf("👥 Conference chat: %s", currentArea)
					subtitle = fmt.Sprintf("Topic: %s • Total messages: %d", topic, len(msgs))
				} else {
					title = fmt.Sprintf("👥 Topic chat: %s", topic)
					subtitle = fmt.Sprintf("Conference: %s • Messages in topic: %d", currentArea, len(msgs))
				}
			}
		}

		chatItems := make([]ChatMessageItem, 0, len(msgs))
		seenIDs := make(map[string]bool)
		for _, m := range msgs {
			if m == nil || (m.ID != "" && seenIDs[m.ID]) {
				continue
			}
			// STRICT SECURITY CHECK
			if chatType == "e2e" && !m.IsE2E {
				continue
			}
			if chatType != "e2e" && m.IsE2E {
				continue
			}
			if m.ID != "" {
				seenIDs[m.ID] = true
			}

			hasAtt, attName, imgURL := extractImageAndAttachment(m)
			attPath := ""
			if hasAtt {
				if m.ImageAttachment != nil {
					if p, ok := m.ImageAttachment["path"].(string); ok && p != "" {
						if fi, err := os.Stat(p); err == nil && !fi.IsDir() {
							attPath = p
						}
					}
				}
				if attPath == "" && attName != "" {
					for _, tryP := range []string{
						filepath.Join(c.Nickname, "downloads", attName),
						filepath.Join("downloads", c.Nickname, attName),
						filepath.Join("downloads", attName),
						filepath.Join(c.Storage.DataDir, "downloads", attName),
						filepath.Join(c.Storage.DataDir, attName),
					} {
						if fi, err := os.Stat(tryP); err == nil && fi.Size() > 0 && !fi.IsDir() {
							absP, _ := filepath.Abs(tryP)
							attPath = absP
							if m.ImageAttachment == nil {
								m.ImageAttachment = make(map[string]interface{})
							}
							m.ImageAttachment["path"] = absP
							if c.Storage != nil {
								_ = c.Storage.UpdateMessageAttachmentPath(c.Storage.ProfileName, m.ID, absP)
							}
							break
						}
					}
				}
			}

			isMine := strings.EqualFold(m.FromPK, myPKHex) || strings.EqualFold(m.From, c.Nickname)
			status := m.Status
			if status == "" {
				status = "sent"
			}

			fromNick := m.From
			if chatType == "e2e" && !isMine && peerNick != "" && (len(targetPK) < 8 || peerNick != targetPK[:8]) {
				if fromNick == "" || fromNick == m.FromPK || len(fromNick) == 64 || strings.HasPrefix(fromNick, "npub1") || (len(m.FromPK) >= 8 && fromNick == m.FromPK[:8]) {
					fromNick = peerNick
				}
			}
			if fromNick == "" || fromNick == m.FromPK || len(fromNick) == 64 || strings.HasPrefix(fromNick, "npub1") || (len(m.FromPK) >= 8 && fromNick == m.FromPK[:8]) {
				if r := c.ResolveNick(m.FromPK); r != "" && len(r) != 64 && !strings.HasPrefix(r, "npub1") && (len(m.FromPK) < 8 || r != m.FromPK[:8]) {
					fromNick = r
				}
			}
			fromNpub := c.GetNpubForPK(m.FromPK)

			cleanedBody := cleanP2PBody(m.Body)
			burnMeta := core.ExtractBurnMediaMeta(m, func(bid string) bool {
				return c.Storage != nil && c.Storage.IsMediaBurned(c.Storage.ProfileName, bid)
			})
			if !isMine && burnMeta != nil && burnMeta.Burned {
				continue
			}
			chatItems = append(chatItems, ChatMessageItem{
				ID:             m.ID,
				TS:             m.TS,
				From:           fromNick,
				FromPK:         m.FromPK,
				FromNpub:       fromNpub,
				To:             m.To,
				Subject:        m.Subj,
				Body:           cleanedBody,
				FormattedDate:  time.Unix(m.TS, 0).Format("15:04:05"),
				IsE2E:          m.IsE2E,
				SecurityBadge:  models.DetermineSecurityBadge(m),
				Status:         status,
				IsMine:         isMine,
				HasAttachment:  hasAtt,
				AttachmentName: attName,
				AttachmentPath: attPath,
				ImageURL:       imgURL,
				ReplyTo:        core.ExtractAndVerifyDMReplyQuote(m, msgs, c, myPKHex, peerNick),
				ForwardMeta:    core.ExtractForwardMeta(m, cleanedBody),
				BurnMedia:      burnMeta,
			})
		}

		sort.SliceStable(chatItems, func(i, j int) bool {
			if chatItems[i].TS != chatItems[j].TS {
				return chatItems[i].TS < chatItems[j].TS
			}
			return chatItems[i].ID < chatItems[j].ID
		})

		res := ChatHistoryResponse{
			OK:         true,
			ChatType:   chatType,
			Title:      title,
			Subtitle:   subtitle,
			Target:     target,
			TargetNick: peerNick,
			TargetPK:   targetPK,
			TargetNpub: targetNpub,
			PeerOnline: peerOnline,
			Messages:   chatItems,
		}
		data, _ := json.Marshal(res)
		return string(data)
	})

	_ = w.Bind("goSendChatMessage", func(chatType, target, text, attachPath string) string {
		text = strings.ReplaceAll(text, "\r\n", "\n")
		text = strings.ReplaceAll(text, "\r", "\n")
		var ok bool
		var msg string
		if chatType == "e2e" {
			cleanTarget := strings.TrimSpace(target)
			targetPK := cleanTarget
			if len(targetPK) != 64 || strings.HasPrefix(targetPK, "npub1") {
				targetPK = c.ResolveTargetPubkey(cleanTarget)
			} else {
				targetPK = strings.ToLower(targetPK)
			}
			if targetPK == "" && c.Storage != nil {
				targetPK = c.Storage.ResolveNickToPubkey(cleanTarget)
			}
			if targetPK == "" {
				res := APIResponse{OK: false, Error: fmt.Sprintf("Contact '%s' not found", target)}
				b, _ := json.Marshal(res)
				return string(b)
			}
			ok, msg = c.PostMessage(targetPK, "Direct Message (E2E)", text, true, "", attachPath)
		} else {
			currentArea := c.Area
			if currentArea == "" || currentArea == "NETMAIL" {
				if len(c.AreasList) > 1 {
					currentArea = c.AreasList[1].Name
				} else if len(c.AreasList) > 0 {
					currentArea = c.AreasList[0].Name
				} else {
					currentArea = models.DefaultGeneralArea(os.Getenv("NOSTR_BBS_LANG"))
				}
			}

			targetUpper := strings.ToUpper(strings.TrimSpace(target))
			if _, isArea := c.AreasMap[targetUpper]; isArea && targetUpper != "NETMAIL" {
				currentArea = targetUpper
			}

			if c.Area != currentArea {
				c.SwitchArea(currentArea)
			}

			topic := target
			if topic == "" ||
				strings.EqualFold(topic, "Direct Messages") ||
				strings.EqualFold(topic, "Direct Message (E2E)") ||
				strings.EqualFold(topic, "General Chat") ||
				strings.EqualFold(topic, "all") ||
				strings.EqualFold(topic, "All") ||
				strings.EqualFold(topic, currentArea) {
				topic = "Chat"
			}

			sigCfg := core.GetGlobalEngine().GetEchoSignatureSettings()
			signedBody := models.AppendConfiguredEchoSignature(text, currentArea, c.GetNpub(), sigCfg.RandomEnabled, sigCfg.CustomText)
			ok, msg = c.PostMessage("All", topic, signedBody, false, "", attachPath)
		}
		res := APIResponse{OK: ok}
		if !ok {
			res.Error = msg
		}
		data, _ := json.Marshal(res)
		return string(data)
	})

	_ = w.Bind("goSendChatMessageAsync", func(chatType, target, text, attachPath string) string {
		jobID := fmt.Sprintf("chat_%d", time.Now().UnixNano())
		job := &PostJobState{
			ID:       jobID,
			Running:  true,
			FileName: filepath.Base(attachPath),
		}
		postJobsMu.Lock()
		postJobs[jobID] = job
		postJobsMu.Unlock()

		go func() {
			textClean := strings.ReplaceAll(text, "\r\n", "\n")
			textClean = strings.ReplaceAll(textClean, "\r", "\n")
			var ok bool
			var msg string
			if chatType == "e2e" {
				cleanTarget := strings.TrimSpace(target)
				targetPK := cleanTarget
				if len(targetPK) != 64 || strings.HasPrefix(targetPK, "npub1") {
					targetPK = c.ResolveTargetPubkey(cleanTarget)
				} else {
					targetPK = strings.ToLower(targetPK)
				}
				if targetPK == "" && c.Storage != nil {
					targetPK = c.Storage.ResolveNickToPubkey(cleanTarget)
				}
				if targetPK == "" {
					ok = false
					msg = fmt.Sprintf("Contact '%s' not found", target)
				} else {
					ok, msg = c.PostMessage(targetPK, "Direct Message (E2E)", textClean, true, "", attachPath)
				}
			} else {
				currentArea := c.Area
				if currentArea == "" || currentArea == "NETMAIL" {
					if len(c.AreasList) > 1 {
						currentArea = c.AreasList[1].Name
					} else if len(c.AreasList) > 0 {
						currentArea = c.AreasList[0].Name
					} else {
						currentArea = models.DefaultGeneralArea(os.Getenv("NOSTR_BBS_LANG"))
					}
				}

				targetUpper := strings.ToUpper(strings.TrimSpace(target))
				if _, isArea := c.AreasMap[targetUpper]; isArea && targetUpper != "NETMAIL" {
					currentArea = targetUpper
				}

				if c.Area != currentArea {
					c.SwitchArea(currentArea)
				}

				topic := target
				if topic == "" ||
					strings.EqualFold(topic, "Direct Messages") ||
					strings.EqualFold(topic, "Direct Message (E2E)") ||
					strings.EqualFold(topic, "General Chat") ||
					strings.EqualFold(topic, "all") ||
					strings.EqualFold(topic, "All") ||
					strings.EqualFold(topic, currentArea) {
					topic = "Chat"
				}

				sigCfg := core.GetGlobalEngine().GetEchoSignatureSettings()
				signedBody := models.AppendConfiguredEchoSignature(textClean, currentArea, c.GetNpub(), sigCfg.RandomEnabled, sigCfg.CustomText)
				ok, msg = c.PostMessage("All", topic, signedBody, false, "", attachPath)
			}

			postJobsMu.Lock()
			if j, exists := postJobs[jobID]; exists {
				j.Running = false
				j.Done = true
				j.OK = ok
				j.Error = msg
				if ok {
					j.Percent = 100
				}
			}
			postJobsMu.Unlock()
		}()

		data, _ := json.Marshal(map[string]interface{}{"ok": true, "job_id": jobID})
		return string(data)
	})

	type attachmentDownloadState struct {
		inProgress      bool
		savedPath       string
		errMsg          string
		blossomBlocked  bool
		canRequestRelay bool
		startedAt       time.Time
	}
	var attDlMu sync.Mutex
	attDownloads := make(map[string]*attachmentDownloadState)

	saveAttachmentImpl := func(msgID string, confirmLarge bool) string {
		foundMsg := c.FindMessageByID(msgID)
		if foundMsg == nil {
			return `{"ok": false, "error": "Message not found"}`
		}

		var rawBytes []byte
		var fileName string
		if foundMsg.MediaAttachment != nil && foundMsg.MediaAttachment.FileName != "" {
			fileName = foundMsg.MediaAttachment.FileName
		}
		if fileName == "" {
			_, extractedName, _ := extractImageAndAttachment(foundMsg)
			if extractedName != "" {
				fileName = extractedName
			}
		}
		if fileName == "" && foundMsg.ImageAttachment != nil {
			if n, ok := foundMsg.ImageAttachment["name"].(string); ok && n != "" {
				fileName = n
			}
		}

		userNick := c.Nickname
		if userNick == "" {
			userNick = "user"
		}
		resolveDownloadDir := func() string {
			if c.Storage != nil && c.Storage.DataDir != "" {
				return filepath.Join(c.Storage.DataDir, models.DOWNLOAD_DIR)
			}
			if home, err := os.UserHomeDir(); err == nil && home != "" {
				return filepath.Join(home, "Downloads")
			}
			return filepath.Join(userNick, models.DOWNLOAD_DIR)
		}

		onSuccess := func(savedPath string, fName string) string {
			attDlMu.Lock()
			delete(attDownloads, msgID)
			attDlMu.Unlock()

			downloadDir := resolveDownloadDir()
			_ = os.MkdirAll(downloadDir, 0755)
			if fName == "" {
				fName = filepath.Base(savedPath)
			}
			fName = filepath.Base(filepath.Clean(strings.ReplaceAll(fName, "\\", "/")))
			if fName == "" || fName == "." || fName == "/" {
				fName = filepath.Base(savedPath)
			}
			destPath := filepath.Join(downloadDir, fName)
			absSrc, _ := filepath.Abs(savedPath)
			absDest, _ := filepath.Abs(destPath)
			finalPath := absSrc
			if absSrc != "" && absSrc != absDest {
				if data, err := os.ReadFile(savedPath); err == nil && len(data) > 0 {
					if wErr := os.WriteFile(destPath, data, 0644); wErr == nil {
						finalPath = absDest
					}
				}
			}
			c.UpdateMessageAttachmentLocalPath(foundMsg.ID, finalPath, fName)
			res := map[string]interface{}{
				"ok":       true,
				"path":     finalPath,
				"filename": fName,
				"message":  fmt.Sprintf("Saved: %s", finalPath),
			}
			b, _ := json.Marshal(res)
			return string(b)
		}

		// 1. FAST PATH: Check if file already exists locally in message attachment, attachments/ or downloads/
		if foundMsg.ImageAttachment != nil {
			if p, ok := foundMsg.ImageAttachment["path"].(string); ok && p != "" {
				if fi, err := os.Stat(p); err == nil && fi.Size() > 0 && !fi.IsDir() {
					return onSuccess(p, fileName)
				}
				if c.Storage != nil && c.Storage.DataDir != "" {
					altP := filepath.Join(c.Storage.DataDir, p)
					if fi, err := os.Stat(altP); err == nil && fi.Size() > 0 && !fi.IsDir() {
						return onSuccess(altP, fileName)
					}
				}
			}
		}

		if fileName != "" {
			downloadDir := resolveDownloadDir()
			possiblePaths := []string{
				filepath.Join(downloadDir, fileName),
				filepath.Join(userNick, "downloads", fileName),
				filepath.Join(userNick, "attachments", fileName),
				filepath.Join("downloads", userNick, fileName),
				filepath.Join("downloads", fileName),
				filepath.Join("attachments", fileName),
			}
			if c.Storage != nil && c.Storage.DataDir != "" {
				possiblePaths = append(possiblePaths,
					filepath.Join(c.Storage.DataDir, "downloads", fileName),
					filepath.Join(c.Storage.DataDir, "attachments", fileName),
					filepath.Join(c.Storage.DataDir, fileName),
				)
			}
			for _, p := range possiblePaths {
				if fi, err := os.Stat(p); err == nil && fi.Size() > 0 && !fi.IsDir() {
					return onSuccess(p, fileName)
				}
			}
		}

		// 1b. Check in-flight / recently completed async download state for this msgID
		attDlMu.Lock()
		if st, exists := attDownloads[msgID]; exists {
			if st.inProgress {
				if time.Since(st.startedAt) > 15*time.Minute {
					delete(attDownloads, msgID)
				} else {
					attDlMu.Unlock()
					res := map[string]interface{}{
						"ok":          true,
						"in_progress": true,
						"filename":    fileName,
					}
					b, _ := json.Marshal(res)
					return string(b)
				}
			} else if st.errMsg != "" {
				errMsg := st.errMsg
				blossomBlocked := st.blossomBlocked
				canRequestRelay := st.canRequestRelay
				delete(attDownloads, msgID)
				attDlMu.Unlock()
				return BuildAttachmentErrorJSON(errMsg, blossomBlocked, canRequestRelay)
			} else if st.savedPath != "" {
				sp := st.savedPath
				delete(attDownloads, msgID)
				attDlMu.Unlock()
				return onSuccess(sp, fileName)
			}
		}
		attDlMu.Unlock()

		allowDirect := true
		if c.TorMgr != nil {
			if c.TorMgr.IsStrictTorOnly() {
				allowDirect = false
			} else {
				allowDirect = c.TorMgr.IsDirectFallbackAllowed() || !c.TorMgr.IsTorRunning
			}
		}

		// 2. Blossom or Nostr relay (nostr-media://) encrypted media attachment
		blossomURL, extractedName := ExtractEncryptedMediaURL(foundMsg)
		if fileName == "" && extractedName != "" {
			fileName = extractedName
		}

		if blossomURL != "" {
			attDlMu.Lock()
			attDownloads[msgID] = &attachmentDownloadState{
				inProgress: true,
				startedAt:  time.Now(),
			}
			attDlMu.Unlock()

			// Single deduplicated background download so WebKit UI thread is NEVER blocked!
			isGroupOrEcho := foundMsg.IsGroupChat || strings.EqualFold(foundMsg.Type, "ECHOMAIL")
			fromPK := foundMsg.FromPK
			msgSnapshot := foundMsg
			go func(id, urlStr, fName string, direct bool, confirmed bool, senderPK string, groupOrEcho bool, msgRef *models.Message) {
				savedPath, err := c.DownloadAndDecryptMediaWithConfirm(urlStr, direct, confirmed, senderPK, groupOrEcho)
				attDlMu.Lock()
				if err != nil || savedPath == "" {
					errText := "Download failed"
					if err != nil {
						errText = err.Error()
					}
					blossomBlocked, canReq := ClassifyBlossomDownloadError(err, msgRef)
					logger.Log("MEDIA_DL_ERR", "goSaveAttachment(%s) failed: %s", id[:min(8, len(id))], errText)
					attDownloads[id] = &attachmentDownloadState{
						inProgress:      false,
						errMsg:          errText,
						blossomBlocked:  blossomBlocked,
						canRequestRelay: canReq,
						startedAt:       time.Now(),
					}
				} else {
					attDownloads[id] = &attachmentDownloadState{
						inProgress: false,
						savedPath:  savedPath,
						startedAt:  time.Now(),
					}
				}
				attDlMu.Unlock()
			}(msgID, blossomURL, fileName, allowDirect, confirmLarge, fromPK, isGroupOrEcho, msgSnapshot)

			res := map[string]interface{}{
				"ok":          true,
				"in_progress": true,
				"filename":    fileName,
			}
			b, _ := json.Marshal(res)
			return string(b)
		}

		// 3. Check if this is a P2P file session transfer offer
		if strings.HasPrefix(foundMsg.ID, "file_sess_") || strings.Contains(foundMsg.Type, "FILE") || strings.Contains(foundMsg.Type, "VIDEO") || strings.Contains(foundMsg.Type, "AUDIO") || strings.Contains(foundMsg.Body, "📁 File:") || strings.Contains(foundMsg.Body, "🎬 Video:") || strings.Contains(foundMsg.Body, "🎵 Audio:") {
			sessID := strings.TrimPrefix(foundMsg.ID, "file_sess_")
			if sessID != "" {
				err := c.AcceptTransfer(sessID)
				if err == nil {
					attDlMu.Lock()
					attDownloads[msgID] = &attachmentDownloadState{
						inProgress: true,
						startedAt:  time.Now(),
					}
					attDlMu.Unlock()
					res := map[string]interface{}{
						"ok":          true,
						"in_progress": true,
						"filename":    fileName,
					}
					b, _ := json.Marshal(res)
					return string(b)
				}
			}
		}

		// 6. Check for inline image or raw attachment bytes
		if foundMsg.ImageAttachment != nil {
			att := foundMsg.ImageAttachment
			if n, ok := att["name"].(string); ok && n != "" {
				fileName = n
			}
			if rb, ok := att["raw_bytes"].([]byte); ok && len(rb) > 0 {
				rawBytes = rb
			} else if dataURI, ok := att["data"].(string); ok && strings.Contains(dataURI, "base64,") {
				parts := strings.SplitN(dataURI, "base64,", 2)
				if len(parts) == 2 {
					rawBytes, _ = base64.StdEncoding.DecodeString(parts[1])
				}
			}
		}

		if len(rawBytes) == 0 {
			// Check if body has a base64 data URI
			if strings.Contains(foundMsg.Body, "data:") && strings.Contains(foundMsg.Body, "base64,") {
				uri := imgURLRegex.FindString(foundMsg.Body)
				if uri != "" && strings.Contains(uri, "base64,") {
					parts := strings.SplitN(uri, "base64,", 2)
					if len(parts) == 2 {
						rawBytes, _ = base64.StdEncoding.DecodeString(parts[1])
						if fileName == "" {
							fileName = "image.jpg"
						}
					}
				}
			}
		}

		if len(rawBytes) == 0 {
			return `{"ok": false, "error": "No attachment data in this message"}`
		}

		if fileName == "" {
			fileName = fmt.Sprintf("attachment_%s.bin", foundMsg.ID[:min(8, len(foundMsg.ID))])
		}
		fileName = filepath.Base(filepath.Clean(strings.ReplaceAll(fileName, "\\", "/")))

		downloadDir := resolveDownloadDir()
		_ = os.MkdirAll(downloadDir, 0755)

		destPath := filepath.Join(downloadDir, fileName)
		if _, err := os.Stat(destPath); err == nil {
			ext := filepath.Ext(fileName)
			base := strings.TrimSuffix(fileName, ext)
			destPath = filepath.Join(downloadDir, fmt.Sprintf("%s_%d%s", base, time.Now().Unix()%10000, ext))
		}

		err := os.WriteFile(destPath, rawBytes, 0644)
		if err != nil {
			b, _ := json.Marshal(map[string]interface{}{
				"ok":    false,
				"error": fmt.Sprintf("Failed to save file: %v", err),
			})
			return string(b)
		}

		return onSuccess(destPath, fileName)
	}

	_ = w.Bind("goSaveAttachment", func(msgID string) string {
		return saveAttachmentImpl(msgID, false)
	})
	_ = w.Bind("goSaveAttachmentConfirmed", func(msgID string, confirmLarge bool) string {
		return saveAttachmentImpl(msgID, confirmLarge)
	})
	_ = w.Bind("goCheckBlossomAvailability", func() string {
		return CheckBlossomAvailabilityJSON(c)
	})
	_ = w.Bind("goGetMediaTransportMode", func() string {
		return GetMediaTransportModeJSON(c)
	})
	_ = w.Bind("goSetMediaTransportMode", func(mode string) string {
		return SetMediaTransportModeJSON(c, mode)
	})
	_ = w.Bind("goRequestMediaViaRelays", func(msgID string) string {
		return RequestMediaViaRelaysJSON(c, msgID)
	})

	_ = w.Bind("goToggleMute", func() string {
		activeCall, _, _ := c.GetActiveCallInfo()
		if activeCall != nil {
			activeCall.Muted = !activeCall.Muted
		}
		return `{"ok": true}`
	})

	_ = w.Bind("goGetCallStatus", func() string {
		activeCall, callPeer, callAnswered := c.GetActiveCallInfo()
		if activeCall == nil {
			return `{"is_active": false}`
		}
		durationSec := 0
		if callAnswered {
			if callStartTime.IsZero() && activeCall != nil && !activeCall.StartTime.IsZero() {
				callStartTime = activeCall.StartTime
			}
			if !callStartTime.IsZero() {
				durationSec = int(time.Since(callStartTime).Seconds())
			}
		}
		peerNick := "Peer"
		if callPeer != nil && callPeer["nick"] != "" {
			peerNick = callPeer["nick"]
		}
		if callPeer != nil && callPeer["pk"] != "" {
			if r := c.ResolveNick(callPeer["pk"]); r != "" && len(r) != 64 && !strings.HasPrefix(r, "npub1") && (len(peerNick) == 64 || peerNick == "Peer" || peerNick == "Unknown" || peerNick == callPeer["pk"][:min(8, len(callPeer["pk"]))]) {
				peerNick = r
			}
		}
		isMeSpeaking, myLevel, _ := activeCall.GetMicActivity()
		isPeerSpeaking, peerLevel, _ := activeCall.GetIncomingActivity()
		if activeCall.Muted || (activeCall.IsCaller && !callAnswered) {
			isMeSpeaking = false
			myLevel = 0
		}
		if activeCall.IsCaller && !callAnswered {
			isPeerSpeaking = false
			peerLevel = 0
		}
		relayName := ""
		if callPeer != nil {
			relayName = callPeer["primary_relay"]
		}
		if relayName == "" && activeCall != nil {
			activeCall.RLock()
			relayName = activeCall.PrimaryRelay
			activeCall.RUnlock()
		}
		isPQC := activeCall.IsPQC
		if callPeer != nil && (callPeer["is_pqc"] == "true" || callPeer["is_pqc"] == "1") {
			isPQC = true
		}
		item := CallInfoItem{
			IsActive:       true,
			IsCaller:       activeCall.IsCaller,
			CallAnswered:   callAnswered,
			MyNick:         c.Nickname,
			PeerNick:       peerNick,
			PeerPK:         activeCall.PeerPK,
			PeerNpub:       c.GetNpubForPK(activeCall.PeerPK),
			Mode:           activeCall.Mode,
			RouteSchema:    c.GetCallRouteSchema(),
			Relay:          relayName,
			Duration:       durationSec,
			IsMeSpeaking:   isMeSpeaking,
			IsPeerSpeaking: isPeerSpeaking,
			MyLevel:        myLevel,
			PeerLevel:      peerLevel,
			IsMuted:        activeCall.Muted,
			MicAmp:         myLevel,
			ScramblerMode:  c.GetVoiceScrambler(),
			IsPQC:          isPQC,
			TxCodec:        activeCall.GetCodecMode(),
			RxCodec:        activeCall.GetIncomingCodec(),
			ForcedCodec:    activeCall.ForcedCodec,
		}
		b, _ := json.Marshal(item)
		return string(b)
	})

	_ = w.Bind("goGetAccounts", func() string {
		rawAccs, _ := core.ListLocalAccounts()
		accs := make([]models.LocalAccount, 0, len(rawAccs))
		for _, a := range rawAccs {
			if !models.IsReservedProfileName(a.ProfileName) {
				accs = append(accs, a)
			}
		}
		curProf := ""
		if c != nil && c.Storage != nil {
			curProf = c.Storage.ProfileName
		}
		res := map[string]interface{}{
			"ok":              true,
			"accounts":        accs,
			"current_profile": curProf,
			"current_net":     c.NetworkKey,
		}
		b, _ := json.Marshal(res)
		return string(b)
	})

	_ = w.Bind("goSwitchProfile", func(profileName, networkKey string) string {
		if err := models.ValidateProfileName(profileName); err != nil {
			b, _ := json.Marshal(APIResponse{OK: false, Error: err.Error()})
			return string(b)
		}
		err := c.SwitchProfile(profileName, networkKey)
		if err == nil {
			isStartupPickerActive = false
			core.SaveLastSession(profileName, networkKey)
		}
		res := APIResponse{OK: err == nil}
		if err != nil {
			res.Error = err.Error()
		}
		b, _ := json.Marshal(res)
		return string(b)
	})

	type ProfileSwitchJob struct {
		ID      string `json:"id"`
		Running bool   `json:"running"`
		Done    bool   `json:"done"`
		OK      bool   `json:"ok"`
		Error   string `json:"error"`
		Status  string `json:"status"`
	}

	var (
		switchJobs   = make(map[string]*ProfileSwitchJob)
		switchJobsMu sync.Mutex
	)

	_ = w.Bind("goSwitchProfileAsync", func(profileName, networkKey string) string {
		if err := models.ValidateProfileName(profileName); err != nil {
			b, _ := json.Marshal(APIResponse{OK: false, Error: err.Error()})
			return string(b)
		}
		jobID := fmt.Sprintf("switch_%d", time.Now().UnixNano())
		job := &ProfileSwitchJob{
			ID:      jobID,
			Running: true,
			Status:  "Loading local profile database...",
		}
		switchJobsMu.Lock()
		switchJobs[jobID] = job
		switchJobsMu.Unlock()

		go func() {
			err := c.SwitchProfile(profileName, networkKey)
			if err == nil {
				isStartupPickerActive = false
				core.SaveLastSession(profileName, networkKey)
			}
			switchJobsMu.Lock()
			if j, exists := switchJobs[jobID]; exists {
				j.Running = false
				j.Done = true
				j.OK = (err == nil)
				if err != nil {
					j.Error = err.Error()
					j.Status = "Profile load error"
				} else {
					j.Status = "Profile loaded successfully"
				}
			}
			switchJobsMu.Unlock()
		}()

		data, _ := json.Marshal(map[string]interface{}{"ok": true, "job_id": jobID})
		return string(data)
	})

	_ = w.Bind("goGetSwitchProfileStatus", func(jobID string) string {
		switchJobsMu.Lock()
		job, exists := switchJobs[jobID]
		if !exists {
			switchJobsMu.Unlock()
			return `{"ok": false, "error": "job not found"}`
		}
		jobCopy := *job
		switchJobsMu.Unlock()

		data, _ := json.Marshal(map[string]interface{}{
			"ok":      true,
			"job_id":  jobCopy.ID,
			"running": jobCopy.Running,
			"done":    jobCopy.Done,
			"success": jobCopy.OK,
			"error":   jobCopy.Error,
			"status":  jobCopy.Status,
		})
		return string(data)
	})

	_ = w.Bind("goRecreateDatabase", func(profileName, networkKey string) string {
		err := core.RecreateProfileDatabase(profileName, networkKey)
		res := APIResponse{OK: err == nil}
		if err != nil {
			res.Error = err.Error()
		} else {
			if swErr := c.SwitchProfile(profileName, networkKey); swErr != nil {
				res.OK = false
				res.Error = swErr.Error()
			} else {
				isStartupPickerActive = false
				core.SaveLastSession(profileName, networkKey)
			}
		}
		b, _ := json.Marshal(res)
		return string(b)
	})

	_ = w.Bind("goResetDatabaseMasterKey", func(profileName, networkKey string) string {
		newKey, err := core.ResetDatabaseMasterKey(profileName, networkKey)
		res := map[string]interface{}{"ok": err == nil}
		if err != nil {
			res["error"] = err.Error()
		} else {
			res["key"] = newKey
			if swErr := c.SwitchProfile(profileName, networkKey); swErr != nil {
				res["ok"] = false
				res["error"] = swErr.Error()
			} else {
				isStartupPickerActive = false
				core.SaveLastSession(profileName, networkKey)
			}
		}
		b, _ := json.Marshal(res)
		return string(b)
	})

	var (
		cachedBBSUsers     map[string]core.DiscoveredUser
		cachedBBSUsersTime time.Time
		cachedBBSUsersMu   sync.Mutex
	)

	getKnownBBSUsers := func() map[string]core.DiscoveredUser {
		cachedBBSUsersMu.Lock()
		if cachedBBSUsers != nil && time.Since(cachedBBSUsersTime) < 3*time.Second {
			res := make(map[string]core.DiscoveredUser, len(cachedBBSUsers))
			for k, v := range cachedBBSUsers {
				res[k] = v
			}
			cachedBBSUsersMu.Unlock()
			return res
		}
		cachedBBSUsersMu.Unlock()

		users := make(map[string]core.DiscoveredUser)
		if accs, err := core.ListLocalAccounts(); err == nil {
			for _, acc := range accs {
				clean := strings.ToLower(strings.TrimSpace(acc.Nickname))
				if clean != "" && clean != "default" {
					users[clean] = core.DiscoveredUser{
						Nick:   acc.Nickname,
						PubKey: acc.PubKey,
						Npub:   acc.Npub,
						Source: "Local profile",
					}
				}
			}
		}
		if c != nil {
			for _, p := range c.GetDiscoveredBBSUsers() {
				clean := strings.ToLower(strings.TrimSpace(p.Nick))
				if clean != "" && clean != "default" {
					pubBytes, _ := hex.DecodeString(p.PubKey)
					npub := p.PubKey
					if len(pubBytes) == 32 {
						npub = core.GetNpub(pubBytes)
					}
					users[clean] = core.DiscoveredUser{
						Nick:   p.Nick,
						PubKey: p.PubKey,
						Npub:   npub,
						Source: p.Source,
					}
				}
			}
			if c.Storage != nil {
				for _, p := range c.Storage.GetPeersList() {
					clean := strings.ToLower(strings.TrimSpace(p.Nick))
					if clean != "" && clean != "default" {
						if _, exists := users[clean]; !exists {
							users[clean] = core.DiscoveredUser{
								Nick:   p.Nick,
								PubKey: p.PubKey,
								Npub:   p.PubKey,
								Source: "Address book",
							}
						}
					}
				}
			}
		}
		cachedBBSUsersMu.Lock()
		cachedBBSUsers = users
		cachedBBSUsersTime = time.Now()
		cachedBBSUsersMu.Unlock()
		return users
	}

	_ = w.Bind("goCreateAccount", func(nickname, networkKey, networkName string) string {
		cleanNick := strings.TrimSpace(nickname)
		if err := models.ValidateProfileName(cleanNick); err != nil {
			b, _ := json.Marshal(APIResponse{OK: false, Error: err.Error()})
			return string(b)
		}

		useTor := c.TorMgr != nil && c.TorMgr.IsEnabled
		existingUsers := getKnownBBSUsers()
		if isCollision, existing := core.CheckNicknameCollision(cleanNick, existingUsers); isCollision {
			ownerInfo := ""
			if existing != nil {
				ownerInfo = fmt.Sprintf(" (%s)", existing.Nick)
			}
			b, _ := json.Marshal(APIResponse{OK: false, Error: fmt.Sprintf("Nickname '%s' is already taken%s", cleanNick, ownerInfo)})
			return string(b)
		}

		profName, netKey, _, err := core.CreateProfileWithKeys(cleanNick, networkKey, networkName, existingUsers, useTor)
		if err != nil {
			b, _ := json.Marshal(APIResponse{OK: false, Error: err.Error()})
			return string(b)
		}

		cachedBBSUsersMu.Lock()
		cachedBBSUsers = nil
		cachedBBSUsersMu.Unlock()

		if swErr := c.SwitchProfile(profName, netKey); swErr != nil {
			b, _ := json.Marshal(APIResponse{OK: false, Error: swErr.Error()})
			return string(b)
		}
		isStartupPickerActive = false
		core.SaveLastSession(profName, netKey)
		b, _ := json.Marshal(APIResponse{OK: true, Message: fmt.Sprintf("Account <%s> created successfully!", cleanNick)})
		return string(b)
	})

	_ = w.Bind("goCreateAccountDeferred", func(nickname, privKeyOrNsec, networkKey, networkName string) string {
		cleanNick := strings.TrimSpace(nickname)
		if err := models.ValidateProfileName(cleanNick); err != nil {
			b, _ := json.Marshal(APIResponse{OK: false, Error: err.Error()})
			return string(b)
		}
		resJSON, err := core.GetGlobalEngine().CreateAccountDeferred(cleanNick, privKeyOrNsec, networkName, networkKey)
		if err != nil {
			b, _ := json.Marshal(APIResponse{OK: false, Error: err.Error()})
			return string(b)
		}
		cachedBBSUsersMu.Lock()
		cachedBBSUsers = nil
		cachedBBSUsersMu.Unlock()
		b, _ := json.Marshal(map[string]interface{}{
			"ok":           true,
			"profile_name": cleanNick,
			"network_key":  models.SanitizeNetworkKey(networkKey),
			"config_json":  resJSON,
		})
		return string(b)
	})

	_ = w.Bind("goFinalizeProfileSecuritySetup", func(profileName, networkKey, rawPolicyJSON, passphrase, recoveryPassphrase string) string {
		if c != nil && c.Storage != nil && strings.EqualFold(c.Nickname, profileName) {
			_ = c.Storage.Close()
			c.Storage = nil
		}
		if err := core.GetGlobalEngine().FinalizeProfileSecuritySetupWithoutStart(profileName, networkKey, rawPolicyJSON, passphrase, recoveryPassphrase); err != nil {
			b, _ := json.Marshal(APIResponse{OK: false, Error: err.Error()})
			return string(b)
		}
		sanKey := models.SanitizeNetworkKey(networkKey)
		if sanKey == "" {
			sanKey = models.BBS_NETWORK_TAG
		}
		if err := c.SwitchProfile(profileName, sanKey); err != nil {
			b, _ := json.Marshal(APIResponse{OK: false, Error: err.Error()})
			return string(b)
		}
		isStartupPickerActive = false
		core.SaveLastSession(profileName, sanKey)
		b, _ := json.Marshal(APIResponse{OK: true, Message: fmt.Sprintf("Account <%s> configured and ready!", profileName)})
		return string(b)
	})

	_ = w.Bind("goDeleteAccount", func(profileName string) string {
		err := core.DeleteLocalProfile(profileName)
		cachedBBSUsersMu.Lock()
		cachedBBSUsers = nil
		cachedBBSUsersMu.Unlock()
		res := APIResponse{OK: err == nil}
		if err != nil {
			res.Error = err.Error()
		}
		b, _ := json.Marshal(res)
		return string(b)
	})

	_ = w.Bind("goValidateNickname", func(nickname string) string {
		cleanNick := strings.TrimSpace(nickname)
		if cleanNick == "" {
			b, _ := json.Marshal(map[string]interface{}{"valid": false, "error": "Enter nickname"})
			return string(b)
		}
		if err := models.ValidateProfileName(cleanNick); err != nil {
			b, _ := json.Marshal(map[string]interface{}{"valid": false, "error": err.Error()})
			return string(b)
		}
		existingUsers := getKnownBBSUsers()
		if isCollision, existing := core.CheckNicknameCollision(cleanNick, existingUsers); isCollision {
			owner := "Unknown"
			if existing != nil {
				owner = fmt.Sprintf("%s (%s)", existing.Nick, existing.Source)
			}
			b, _ := json.Marshal(map[string]interface{}{"valid": false, "error": "Nickname is already taken", "owner": owner})
			return string(b)
		}
		b, _ := json.Marshal(map[string]interface{}{"valid": true})
		return string(b)
	})

	_ = w.Bind("goGetDiscoveredUsers", func() string {
		users := getKnownBBSUsers()
		type UserItem struct {
			Nick   string `json:"nickname"`
			PubKey string `json:"pubkey"`
			Npub   string `json:"npub"`
			Source string `json:"source"`
		}
		list := make([]UserItem, 0, len(users))
		for _, u := range users {
			list = append(list, UserItem{
				Nick:   u.Nick,
				PubKey: u.PubKey,
				Npub:   u.Npub,
				Source: u.Source,
			})
		}
		sort.Slice(list, func(i, j int) bool {
			return strings.ToLower(list[i].Nick) < strings.ToLower(list[j].Nick)
		})
		b, _ := json.Marshal(map[string]interface{}{
			"ok":    true,
			"users": list,
		})
		return string(b)
	})

	_ = w.Bind("goSwitchNetwork", func(networkKey string) string {
		err := c.SwitchNetwork(networkKey)
		res := APIResponse{OK: err == nil}
		if err != nil {
			res.Error = err.Error()
		}
		b, _ := json.Marshal(res)
		return string(b)
	})

	_ = w.Bind("goAddNetwork", func(name, key string) string {
		sanKey := models.SanitizeNetworkKey(key)
		if sanKey == "" {
			b, _ := json.Marshal(map[string]interface{}{"ok": false, "error": "Invalid network key"})
			return string(b)
		}
		creatorPK := ""
		if c != nil && len(c.PubKeyBytes) == 32 && core.GetNetworkCreatorPK(sanKey) == "" {
			creatorPK = hex.EncodeToString(c.PubKeyBytes)
		}
		core.SaveNetworkGlobalWithCreator(name, sanKey, creatorPK)
		if c != nil && c.Storage != nil {
			c.Storage.AddSavedNetworkWithCreator(name, sanKey, creatorPK)
		}
		if c != nil {
			if err := c.SwitchNetwork(sanKey); err != nil {
				logger.Log("GUI_NET", "SwitchNetwork error: %v", err)
				b, _ := json.Marshal(map[string]interface{}{"ok": false, "error": fmt.Sprintf("Network switch error: %v", err)})
				return string(b)
			}
			core.SaveLastSession(c.Storage.ProfileName, sanKey)
			if c.CanCreateArea() {
				_, _ = c.EnsureNetworkGeneralArea(name)
			}
		}
		core.InvalidateSavedNetworksCache()
		b, _ := json.Marshal(map[string]interface{}{
			"ok":       true,
			"key":      sanKey,
			"name":     name,
			"networks": core.ListSavedNetworksGlobal(),
		})
		return string(b)
	})

	_ = w.Bind("goGetNetworks", func() string {
		nets := core.ListSavedNetworksGlobal()
		b, _ := json.Marshal(nets)
		return string(b)
	})

	_ = w.Bind("goGetSavedNetworksGlobal", func() string {
		nets := core.ListSavedNetworksGlobal()
		b, _ := json.Marshal(nets)
		return string(b)
	})

	_ = w.Bind("goSaveNetworkGlobal", func(name, key string) string {
		sanKey := models.SanitizeNetworkKey(key)
		if sanKey == "" {
			b, _ := json.Marshal(map[string]interface{}{"ok": false, "error": "Invalid network key"})
			return string(b)
		}
		creatorPK := ""
		if c != nil && len(c.PubKeyBytes) == 32 && core.GetNetworkCreatorPK(sanKey) == "" {
			creatorPK = hex.EncodeToString(c.PubKeyBytes)
		}
		core.SaveNetworkGlobalWithCreator(name, sanKey, creatorPK)
		core.InvalidateSavedNetworksCache()
		nets := core.ListSavedNetworksGlobal()
		b, _ := json.Marshal(map[string]interface{}{
			"ok":       true,
			"san_key":  sanKey,
			"name":     name,
			"networks": nets,
		})
		return string(b)
	})

	_ = w.Bind("goRemoveSavedNetwork", func(netKey string) string {
		sanKey := models.SanitizeNetworkKey(netKey)
		if sanKey == "" || models.IsDefaultNetwork(sanKey) {
			nets := core.ListSavedNetworksGlobal()
			b, _ := json.Marshal(nets)
			return string(b)
		}
		// If the removed network was the currently active network, switch back to default BBS network!
		if c != nil && strings.EqualFold(c.NetworkKey, sanKey) {
			_ = c.SwitchNetwork(models.DefaultNetworkKey())
		}
		core.RemoveSavedNetworkGlobal(sanKey)
		if c != nil && c.Storage != nil {
			c.Storage.RemoveSavedNetwork(sanKey)
		}
		core.InvalidateSavedNetworksCache()
		nets := core.ListSavedNetworksGlobal()
		b, _ := json.Marshal(nets)
		return string(b)
	})

	_ = w.Bind("goGetDefaultNetworkConfig", func(lang string) string {
		if lang == "" {
			lang = os.Getenv("NOSTR_BBS_LANG")
		}
		return GetDefaultNetworkConfig(lang)
	})

	_ = w.Bind("goBuildSecretNetworkInvite", func(name, key string) string {
		uri, err := ValidateAndBuildSecretNetworkInvite(c, name, key)
		if err != nil {
			b, _ := json.Marshal(map[string]interface{}{"ok": false, "error": err.Error()})
			return string(b)
		}
		b, _ := json.Marshal(map[string]interface{}{"ok": true, "uri": uri})
		return string(b)
	})

	_ = w.Bind("goJoinSecretNetworkFromLink", func(uri string) string {
		inv, err := ParseSecretNetworkInvite(uri)
		if err != nil {
			b, _ := json.Marshal(map[string]interface{}{"ok": false, "error": err.Error()})
			return string(b)
		}
		sanKey := models.SanitizeNetworkKey(inv.Key)
		creatorPK := core.GetNetworkCreatorPK(sanKey)
		core.SaveNetworkGlobalWithCreator(inv.Name, sanKey, creatorPK)
		if c != nil && c.Storage != nil {
			c.Storage.AddSavedNetworkWithCreator(inv.Name, sanKey, creatorPK)
		}
		core.InvalidateSavedNetworksCache()
		if c != nil {
			if err := c.SwitchNetwork(sanKey); err != nil {
				b, _ := json.Marshal(map[string]interface{}{"ok": false, "error": err.Error()})
				return string(b)
			}
		}
		b, _ := json.Marshal(map[string]interface{}{"ok": true, "name": inv.Name, "key": sanKey, "uri": inv.URI})
		return string(b)
	})

	_ = w.Bind("goGetBlockedUsers", func() string {
		list := c.GetBlockedUsers()
		b, _ := json.Marshal(map[string]interface{}{
			"ok":                   true,
			"users":                list,
			"apply_moderator_bans": c.ApplyModeratorBans,
		})
		return string(b)
	})

	_ = w.Bind("goBlockAuthor", func(pubkey, nick, reason, area string, asModerator bool) string {
		err := c.BlockAuthor(pubkey, nick, reason, area, asModerator)
		if err != nil {
			b, _ := json.Marshal(APIResponse{OK: false, Error: err.Error()})
			return string(b)
		}
		b, _ := json.Marshal(APIResponse{OK: true})
		return string(b)
	})

	_ = w.Bind("goUnblockAuthor", func(pubkey string) string {
		err := c.UnblockAuthor(pubkey)
		if err != nil {
			b, _ := json.Marshal(APIResponse{OK: false, Error: err.Error()})
			return string(b)
		}
		b, _ := json.Marshal(APIResponse{OK: true})
		return string(b)
	})

	_ = w.Bind("goToggleModeratorBans", func() string {
		res := c.ToggleApplyModeratorBans()
		b, _ := json.Marshal(map[string]interface{}{
			"ok":                   true,
			"apply_moderator_bans": res,
		})
		return string(b)
	})

	_ = w.Bind("goDeleteMessage", func(msgID string) string {
		ok, msg := c.DeleteMessage(msgID)
		if !ok {
			b, _ := json.Marshal(APIResponse{OK: false, Error: msg})
			return string(b)
		}
		b, _ := json.Marshal(APIResponse{OK: true, Message: msg})
		return string(b)
	})

	_ = w.Bind("goDeleteMessageBranch", func(msgID string) string {
		ok, msg, _ := c.DeleteMessageBranch(msgID)
		if !ok {
			b, _ := json.Marshal(APIResponse{OK: false, Error: msg})
			return string(b)
		}
		b, _ := json.Marshal(APIResponse{OK: true, Message: msg})
		return string(b)
	})

	_ = w.Bind("goDeleteChatHistory", func(peerPK string) string {
		ok, msg, _ := c.DeleteChatHistory(peerPK)
		if !ok {
			b, _ := json.Marshal(APIResponse{OK: false, Error: msg})
			return string(b)
		}
		b, _ := json.Marshal(APIResponse{OK: true, Message: msg})
		return string(b)
	})

	_ = w.Bind("goResetRatchetSession", func(peerPK string) string {
		err := c.ResetRatchetSession(peerPK)
		if err != nil {
			b, _ := json.Marshal(APIResponse{OK: false, Error: err.Error()})
			return string(b)
		}
		b, _ := json.Marshal(APIResponse{OK: true, Message: "Double Ratchet encryption session reset"})
		return string(b)
	})

	_ = w.Bind("goDeleteThread", func(threadKey string) string {
		var targetTh *models.MessageThread
		for _, th := range c.Threads {
			if th.Key == threadKey {
				targetTh = th
				break
			}
		}
		if targetTh == nil {
			b, _ := json.Marshal(APIResponse{OK: false, Error: "Thread not found"})
			return string(b)
		}
		ok, msg := c.DeleteThread(targetTh)
		if !ok {
			b, _ := json.Marshal(APIResponse{OK: false, Error: msg})
			return string(b)
		}
		b, _ := json.Marshal(APIResponse{OK: true, Message: msg})
		return string(b)
	})

	_ = w.Bind("goPurgeMessages", func(args ...interface{}) string {
		area := ""
		days := 7
		keepOwn := true
		if len(args) > 0 && args[0] != nil {
			area = fmt.Sprintf("%v", args[0])
		}
		if len(args) > 1 && args[1] != nil {
			switch v := args[1].(type) {
			case float64:
				days = int(v)
			case int:
				days = v
			case int64:
				days = int(v)
			case string:
				_, _ = fmt.Sscanf(v, "%d", &days)
			}
		}
		if len(args) > 2 && args[2] != nil {
			switch v := args[2].(type) {
			case bool:
				keepOwn = v
			case string:
				keepOwn = (strings.ToLower(v) == "true" || v == "1")
			}
		}
		logger.Log("GUI", "goPurgeMessages called area=%q days=%d keepOwn=%v", area, days, keepOwn)
		cnt, err := c.PurgeMessages(area, days, keepOwn)
		if err != nil {
			logger.Log("GUI", "goPurgeMessages error: %v", err)
			b, _ := json.Marshal(APIResponse{OK: false, Error: err.Error()})
			return string(b)
		}
		logger.Log("GUI", "goPurgeMessages success: purged %d messages", cnt)
		b, _ := json.Marshal(map[string]interface{}{
			"ok":      true,
			"count":   cnt,
			"message": fmt.Sprintf("Deleted messages: %d", cnt),
		})
		return string(b)
	})

	_ = w.Bind("goPinMessage", func(area, msgID string) string {
		err := c.PinMessage(area, msgID)
		if err != nil {
			b, _ := json.Marshal(APIResponse{OK: false, Error: err.Error()})
			return string(b)
		}
		b, _ := json.Marshal(APIResponse{OK: true, Message: "Message pinned"})
		return string(b)
	})

	_ = w.Bind("goUnpinMessage", func(area string) string {
		err := c.UnpinMessage(area)
		if err != nil {
			b, _ := json.Marshal(APIResponse{OK: false, Error: err.Error()})
			return string(b)
		}
		b, _ := json.Marshal(APIResponse{OK: true, Message: "Message unpinned"})
		return string(b)
	})

	_ = w.Bind("goToggleGiftWrap", func() string {
		newVal := c.ToggleGiftWrapMode()
		gw, burn, eph := c.GetPrivacyOptions()
		b, _ := json.Marshal(map[string]interface{}{
			"ok":            true,
			"gift_wrap":     gw,
			"burn_on_read":  burn,
			"ephemeral_p2p": eph,
			"value":         newVal,
		})
		return string(b)
	})

	_ = w.Bind("goToggleEphemeral", func() string {
		newVal := c.ToggleEphemeralMode()
		gw, burn, eph := c.GetPrivacyOptions()
		b, _ := json.Marshal(map[string]interface{}{
			"ok":            true,
			"gift_wrap":     gw,
			"burn_on_read":  burn,
			"ephemeral_p2p": eph,
			"value":         newVal,
		})
		return string(b)
	})

	_ = w.Bind("goToggleBurnOnRead", func() string {
		newVal := c.ToggleBurnOnReadMode()
		gw, burn, eph := c.GetPrivacyOptions()
		b, _ := json.Marshal(map[string]interface{}{
			"ok":            true,
			"gift_wrap":     gw,
			"burn_on_read":  burn,
			"ephemeral_p2p": eph,
			"value":         newVal,
		})
		return string(b)
	})

	_ = w.Bind("goGetPrivacyOptions", func() string {
		gw, burn, eph := c.GetPrivacyOptions()
		b, _ := json.Marshal(map[string]interface{}{
			"ok":            true,
			"gift_wrap":     gw,
			"burn_on_read":  burn,
			"ephemeral_p2p": eph,
		})
		return string(b)
	})

	_ = w.Bind("goSetPrivacyOptions", func(args ...interface{}) string {
		gw, burn, eph := c.GetPrivacyOptions()
		if len(args) > 0 && args[0] != nil {
			if v, ok := args[0].(bool); ok {
				gw = v
			}
		}
		if len(args) > 1 && args[1] != nil {
			if v, ok := args[1].(bool); ok {
				burn = v
			}
		}
		if len(args) > 2 && args[2] != nil {
			if v, ok := args[2].(bool); ok {
				eph = v
			}
		}
		c.SetPrivacyOptions(gw, burn, eph)
		gw, burn, eph = c.GetPrivacyOptions()
		b, _ := json.Marshal(map[string]interface{}{
			"ok":            true,
			"gift_wrap":     gw,
			"burn_on_read":  burn,
			"ephemeral_p2p": eph,
		})
		return string(b)
	})

	_ = w.Bind("goIsContactOrHasChat", func(peerPK string) bool {
		if c == nil || c.Storage == nil {
			return false
		}
		return c.Storage.IsContactOrHasChat(peerPK)
	})

	// --- Deep-Link WebKit Bindings ---
	_ = w.Bind("goConsumePendingDeepLink", func() string {
		return ConsumePendingDeepLink()
	})

	_ = w.Bind("goResolveDeepLink", func(rawURI string) string {
		if c == nil {
			return `{"ok": false, "error": "client not initialized"}`
		}
		res, err := c.ResolveDeepLink(rawURI)
		if err != nil {
			payload := map[string]interface{}{
				"ok":            false,
				"error":         err.Error(),
				"access_denied": res != nil && res.AccessDenied,
			}
			if res != nil {
				payload["resolution"] = res
			}
			b, _ := json.Marshal(payload)
			return string(b)
		}
		b, _ := json.Marshal(map[string]interface{}{
			"ok":         true,
			"resolution": res,
		})
		return string(b)
	})

	_ = w.Bind("goFetchPostByID", func(eventID string) bool {
		if c == nil {
			return false
		}
		return c.FetchPostByID(eventID)
	})

	_ = w.Bind("goBuildShareDeepLink", func(kind, targetID, areaOrHint string) string {
		if c == nil {
			return `{"ok": false, "error": "client not initialized"}`
		}
		kindNorm := strings.ToLower(strings.TrimSpace(kind))
		if (kindNorm == models.DeepLinkTypeEcho || kindNorm == models.DeepLinkTypePost) && !models.IsDefaultNetwork(c.NetworkKey) {
			var subj, body string
			if kindNorm == models.DeepLinkTypePost {
				if msg := c.FindCachedPost(targetID, areaOrHint); msg != nil {
					subj = msg.Subj
					body = msg.Body
				}
			}
			shareText := models.BuildSecretShareText(subj, body, c.ActiveDeepLinkWebURL())
			b, _ := json.Marshal(map[string]interface{}{
				"ok":                      true,
				"voq_uri":                 "",
				"web_url":                 shareText,
				"share_text":              shareText,
				"secret_network_redacted": true,
			})
			return string(b)
		}
		var voqURI string
		var err error
		switch kindNorm {
		case models.DeepLinkTypeUser:
			voqURI, err = models.BuildUserDeepLink(targetID, areaOrHint)
		case models.DeepLinkTypeEcho:
			voqURI, err = models.BuildEchoDeepLink(targetID, c.NetworkKey)
		case models.DeepLinkTypePost:
			voqURI, err = models.BuildPostDeepLink(targetID, areaOrHint, c.NetworkKey)
		default:
			err = fmt.Errorf("unsupported share link type: %s", kind)
		}
		if err != nil {
			b, _ := json.Marshal(map[string]interface{}{"ok": false, "error": err.Error()})
			return string(b)
		}
		webURL, _ := c.BuildShareableDeepLink(voqURI, true)
		b, _ := json.Marshal(map[string]interface{}{
			"ok":      true,
			"voq_uri": voqURI,
			"web_url": webURL,
		})
		return string(b)
	})

	// --- Secret Groups WebKit Bindings ---
	_ = w.Bind("goSecretGroupsList", func() string {
		if c.SecretGroups == nil {
			return `{"ok": false, "error": "secret groups not initialized"}`
		}
		list := core.SanitizeSecretGroupsForUI(c, c.SecretGroups.ListGroups())
		b, _ := json.Marshal(map[string]interface{}{"ok": true, "groups": list})
		return string(b)
	})

	_ = w.Bind("goSecretGroupCreate", func(title string) string {
		if c.SecretGroups == nil {
			return `{"ok": false, "error": "secret groups not initialized"}`
		}
		g, err := c.SecretGroups.CreateGroupV2(title)
		if err != nil {
			b, _ := json.Marshal(map[string]interface{}{"ok": false, "error": err.Error()})
			return string(b)
		}
		b, _ := json.Marshal(map[string]interface{}{"ok": true, "group": g})
		return string(b)
	})

	_ = w.Bind("goSecretGroupCreateV1", func(title string) string {
		if c.SecretGroups == nil {
			return `{"ok": false, "error": "secret groups not initialized"}`
		}
		g, err := c.SecretGroups.CreateGroup(title)
		if err != nil {
			b, _ := json.Marshal(map[string]interface{}{"ok": false, "error": err.Error()})
			return string(b)
		}
		b, _ := json.Marshal(map[string]interface{}{"ok": true, "group": g})
		return string(b)
	})

	_ = w.Bind("goSecretGroupUpgradeToV2", func(groupID string) string {
		if c.SecretGroups == nil {
			return `{"ok": false, "error": "secret groups not initialized"}`
		}
		if err := c.SecretGroups.UpgradeGroupToV2(groupID); err != nil {
			b, _ := json.Marshal(map[string]interface{}{"ok": false, "error": err.Error()})
			return string(b)
		}
		return `{"ok": true}`
	})

	_ = w.Bind("goSecretGroupEnableEnvSig", func(groupID string) string {
		if c.SecretGroups == nil {
			return `{"ok": false, "error": "secret groups not initialized"}`
		}
		if err := c.SecretGroups.EnableGroupEnvSig(groupID); err != nil {
			b, _ := json.Marshal(map[string]interface{}{"ok": false, "error": err.Error()})
			return string(b)
		}
		return `{"ok": true}`
	})

	_ = w.Bind("goSecretGroupPromoteAdmin", func(groupID, memberPK string) string {
		if c.SecretGroups == nil {
			return `{"ok": false, "error": "secret groups not initialized"}`
		}
		if err := c.SecretGroups.PromoteAdmin(groupID, memberPK); err != nil {
			b, _ := json.Marshal(map[string]interface{}{"ok": false, "error": err.Error()})
			return string(b)
		}
		return `{"ok": true}`
	})

	_ = w.Bind("goSecretGroupDemoteAdmin", func(groupID, memberPK string) string {
		if c.SecretGroups == nil {
			return `{"ok": false, "error": "secret groups not initialized"}`
		}
		if err := c.SecretGroups.DemoteAdmin(groupID, memberPK); err != nil {
			b, _ := json.Marshal(map[string]interface{}{"ok": false, "error": err.Error()})
			return string(b)
		}
		return `{"ok": true}`
	})

	_ = w.Bind("goSecretGroupRemoveMember", func(groupID, memberPK string) string {
		if c.SecretGroups == nil {
			return `{"ok": false, "error": "secret groups not initialized"}`
		}
		if err := c.SecretGroups.RemoveMember(groupID, memberPK); err != nil {
			b, _ := json.Marshal(map[string]interface{}{"ok": false, "error": err.Error()})
			return string(b)
		}
		return `{"ok": true}`
	})

	_ = w.Bind("goSecretGroupInvite", func(groupID, contactPK string) string {
		if c.SecretGroups == nil {
			return `{"ok": false, "error": "secret groups not initialized"}`
		}
		err := c.SecretGroups.InviteMember(groupID, contactPK)
		if err != nil {
			b, _ := json.Marshal(map[string]interface{}{"ok": false, "error": err.Error()})
			return string(b)
		}
		return `{"ok": true}`
	})

	_ = w.Bind("goSecretGroupIsLastAdmin", func(groupID string) string {
		if c.SecretGroups == nil {
			return `{"ok": false, "last_admin": false}`
		}
		b, _ := json.Marshal(map[string]interface{}{"ok": true, "last_admin": c.SecretGroups.IsLastAdmin(groupID)})
		return string(b)
	})

	_ = w.Bind("goSecretGroupLeave", func(groupID string) string {
		if c.SecretGroups == nil {
			return `{"ok": false, "error": "secret groups not initialized"}`
		}
		err := c.SecretGroups.LeaveGroup(groupID)
		if err != nil {
			resp := map[string]interface{}{"ok": false, "error": err.Error()}
			if err == core.ErrSecretGroupLastAdminHandoverRequired {
				resp["last_admin"] = true
			}
			b, _ := json.Marshal(resp)
			return string(b)
		}
		return `{"ok": true}`
	})

	_ = w.Bind("goSecretGroupForceLeave", func(groupID string) string {
		if c.SecretGroups == nil {
			return `{"ok": false, "error": "secret groups not initialized"}`
		}
		if err := c.SecretGroups.ForceLeaveGroup(groupID); err != nil {
			b, _ := json.Marshal(map[string]interface{}{"ok": false, "error": err.Error()})
			return string(b)
		}
		return `{"ok": true}`
	})

	_ = w.Bind("goSecretGroupMessages", func(groupID string) string {
		if c.SecretGroups == nil {
			return `{"ok": false, "error": "secret groups not initialized"}`
		}
		c.SecretGroups.MarkAsRead(groupID)
		msgs := core.SanitizeSecretGroupMessagesForUI(c, c.SecretGroups.GetMessages(groupID))
		b, _ := json.Marshal(map[string]interface{}{"ok": true, "messages": msgs})
		return string(b)
	})

	_ = w.Bind("goSecretGroupSendMessage", func(groupID, text string) string {
		if c.SecretGroups == nil {
			return `{"ok": false, "error": "secret groups not initialized"}`
		}
		msg, err := c.SecretGroups.SendMessage(groupID, text)
		if err != nil {
			b, _ := json.Marshal(map[string]interface{}{"ok": false, "error": err.Error()})
			return string(b)
		}
		b, _ := json.Marshal(map[string]interface{}{"ok": true, "message": msg})
		return string(b)
	})

	_ = w.Bind("goSecretGroupSendFile", func(groupID, filePath string) string {
		if c.SecretGroups == nil {
			return `{"ok": false, "error": "secret groups not initialized"}`
		}
		msg, err := c.SecretGroups.SendFile(groupID, filePath, nil)
		if err != nil {
			b, _ := json.Marshal(map[string]interface{}{"ok": false, "error": err.Error()})
			return string(b)
		}
		b, _ := json.Marshal(map[string]interface{}{"ok": true, "message": msg})
		return string(b)
	})

	_ = w.Bind("goSecretGroupDownloadFile", func(groupID, streamID string) string {
		if c.SecretGroups == nil {
			return `{"ok": false, "error": "secret groups not initialized"}`
		}
		home, _ := os.UserHomeDir()
		downloadsDir := filepath.Join(home, "Downloads")
		outPath, err := c.SecretGroups.DownloadFile(groupID, streamID, downloadsDir)
		if err != nil {
			b, _ := json.Marshal(map[string]interface{}{"ok": false, "error": err.Error()})
			return string(b)
		}
		b, _ := json.Marshal(map[string]interface{}{"ok": true, "path": outPath})
		return string(b)
	})

	_ = w.Bind("goSecretGroupJoinVoice", func(groupID string) string {
		if c.SecretGroups == nil {
			return `{"ok": false, "error": "secret groups not initialized"}`
		}
		if c.ActiveCall != nil {
			c.HangupCall()
		}
		sess, err := c.SecretGroups.JoinVoice(groupID)
		if err != nil {
			b, _ := json.Marshal(map[string]interface{}{"ok": false, "error": err.Error()})
			return string(b)
		}
		b, _ := json.Marshal(map[string]interface{}{"ok": true, "state": core.SanitizeSecretGroupVoiceStateForUI(c, sess.GetState())})
		return string(b)
	})

	_ = w.Bind("goSecretGroupJoinVoiceWithOptions", func(groupID string, forceCodec2 bool) string {
		if c.SecretGroups == nil {
			return `{"ok": false, "error": "secret groups not initialized"}`
		}
		if c.ActiveCall != nil {
			c.HangupCall()
		}
		sess, err := c.SecretGroups.JoinVoiceWithOptions(groupID, forceCodec2)
		if err != nil {
			b, _ := json.Marshal(map[string]interface{}{"ok": false, "error": err.Error()})
			return string(b)
		}
		b, _ := json.Marshal(map[string]interface{}{"ok": true, "state": core.SanitizeSecretGroupVoiceStateForUI(c, sess.GetState())})
		return string(b)
	})

	_ = w.Bind("goSecretGroupToggleForcedCodec", func() string {
		if c.SecretGroups == nil {
			return `{"ok": false, "error": "secret groups not initialized"}`
		}
		sess := c.SecretGroups.GetActiveVoice()
		if sess == nil {
			return `{"ok": false, "error": "no active voice session"}`
		}
		if sess.InitialForcedCodec {
			b, _ := json.Marshal(map[string]interface{}{"ok": true, "state": core.SanitizeSecretGroupVoiceStateForUI(c, sess.GetState()), "locked": true})
			return string(b)
		}
		sess.SetForcedCodec(!sess.ForcedCodec)
		fc := ""
		if sess.ForcedCodec {
			fc = "codec2_1200"
		}
		c.SecretGroups.BroadcastVoiceRoomRoute(sess.GroupID, sess.PrimaryRelay, sess.BackupRelay, false, "", fc)
		b, _ := json.Marshal(map[string]interface{}{"ok": true, "state": core.SanitizeSecretGroupVoiceStateForUI(c, sess.GetState())})
		return string(b)
	})

	_ = w.Bind("goSecretGroupLeaveVoice", func() string {
		if c.SecretGroups == nil {
			return `{"ok": false, "error": "secret groups not initialized"}`
		}
		c.SecretGroups.LeaveVoice()
		return `{"ok": true}`
	})

	_ = w.Bind("goSecretGroupVoiceState", func() string {
		if c.SecretGroups == nil {
			return `{"ok": false, "state": null}`
		}
		sess := c.SecretGroups.GetActiveVoice()
		if sess == nil || !sess.IsConnected {
			return `{"ok": true, "state": {"is_connected": false}}`
		}
		b, _ := json.Marshal(map[string]interface{}{"ok": true, "state": core.SanitizeSecretGroupVoiceStateForUI(c, sess.GetState())})
		return string(b)
	})

	_ = w.Bind("goSecretGroupToggleVoiceMute", func() string {
		if c.SecretGroups == nil {
			return `{"ok": false, "error": "secret groups not initialized"}`
		}
		sess := c.SecretGroups.GetActiveVoice()
		if sess == nil || !sess.IsConnected {
			return `{"ok": false, "error": "not connected to group voice"}`
		}
		isMuted := sess.ToggleMute()
		b, _ := json.Marshal(map[string]interface{}{"ok": true, "is_muted": isMuted})
		return string(b)
	})

	_ = w.Bind("goSecretGroupSetVoicePTT", func(active bool) string {
		if c.SecretGroups == nil {
			return `{"ok": false, "error": "secret groups not initialized"}`
		}
		sess := c.SecretGroups.GetActiveVoice()
		if sess != nil && sess.IsConnected {
			sess.SetPTT(active)
		}
		return `{"ok": true}`
	})

	_ = w.Bind("goSetVoiceScrambler", func(mode string) string {
		c.SetVoiceScrambler(mode)
		b, _ := json.Marshal(map[string]interface{}{"ok": true, "mode": c.GetVoiceScrambler()})
		return string(b)
	})

	_ = w.Bind("goGetVoiceScrambler", func() string {
		b, _ := json.Marshal(map[string]interface{}{"ok": true, "mode": c.GetVoiceScrambler()})
		return string(b)
	})

	_ = w.Bind("goCycleVoiceScrambler", func() string {
		mode := c.CycleVoiceScrambler()
		b, _ := json.Marshal(map[string]interface{}{"ok": true, "mode": mode})
		return string(b)
	})

	_ = w.Bind("goCycleVoiceRelay", func() string {
		newRelay, err := c.CycleVoiceRelay()
		if err != nil {
			b, _ := json.Marshal(map[string]interface{}{"ok": false, "error": err.Error()})
			return string(b)
		}
		b, _ := json.Marshal(map[string]interface{}{"ok": true, "relay": newRelay})
		return string(b)
	})

	_ = w.Bind("goCallToggleForcedCodec", func() string {
		forced, err := c.ToggleCallForcedCodec()
		if err != nil {
			b, _ := json.Marshal(map[string]interface{}{"ok": false, "error": err.Error()})
			return string(b)
		}
		b, _ := json.Marshal(map[string]interface{}{"ok": true, "forced_codec": forced})
		return string(b)
	})

	_ = w.Bind("goToggleASCIIVideo", func(enabled bool) string {
		on, err := c.ToggleASCIIVideo(enabled)
		if err != nil {
			b, _ := json.Marshal(map[string]interface{}{"ok": false, "error": err.Error()})
			return string(b)
		}
		b, _ := json.Marshal(map[string]interface{}{"ok": true, "ascii_video": on})
		return string(b)
	})

	_ = w.Bind("goGetASCIIVideoState", func() string {
		enabled, peerSupported, receiving := c.GetASCIIVideoState()
		b, _ := json.Marshal(map[string]interface{}{
			"enabled":        enabled,
			"peer_supported": peerSupported,
			"receiving":      receiving,
		})
		return string(b)
	})

	_ = w.Bind("goGetASCIIFrame", func() string {
		b, _ := json.Marshal(map[string]interface{}{
			"lines":      c.GetASCIIFrame(),
			"self_lines": c.GetASCIISelfFrame(),
		})
		return string(b)
	})

	_ = w.Bind("goPushASCIIFrame", func(text string) string {
		if text != "" {
			c.PushASCIILines(strings.Split(text, "\n"))
		}
		return `{"ok": true}`
	})

	_ = w.Bind("goStartNativeCamera", func() string {
		if err := startNativeCamera(c); err != nil {
			b, _ := json.Marshal(map[string]interface{}{"ok": false, "error": err.Error()})
			return string(b)
		}
		return `{"ok": true}`
	})

	_ = w.Bind("goStopNativeCamera", func() string {
		stopNativeCamera()
		return `{"ok": true}`
	})

	_ = w.Bind("goGetUpdateStatus", func() string {
		st := c.GetUpdateStatus()
		b, _ := json.Marshal(st)
		return string(b)
	})

	_ = w.Bind("goCheckForUpdates", func() string {
		c.CheckForUpdates()
		return `{"ok": true}`
	})

	_ = w.Bind("goDismissUpdate", func(vCode float64) string {
		c.DismissUpdate(int(vCode))
		return `{"ok": true}`
	})

	var guiInstallInProgress atomic.Bool
	_ = w.Bind("goInstallUpdate", func() string {
		if !guiInstallInProgress.CompareAndSwap(false, true) {
			logger.Log("UPDATER", "GUI goInstallUpdate skipped: installation already in progress")
			return `{"ok": false, "error": "Update installation already in progress"}`
		}
		logger.Log("UPDATER", "GUI goInstallUpdate invoked by user")
		manifest := c.GetLatestUpdateManifest()
		if manifest == nil {
			guiInstallInProgress.Store(false)
			logger.Log("UPDATER", "GUI goInstallUpdate failed: no update manifest available from Nostr relays")
			return `{"ok": false, "error": "No update manifest available"}`
		}
		platform := c.GetTargetPlatform()
		art := manifest.FindArtifact(platform)
		if art == nil {
			guiInstallInProgress.Store(false)
			logger.Log("UPDATER", "GUI goInstallUpdate failed: no artifact for platform %s", platform)
			return fmt.Sprintf(`{"ok": false, "error": "No artifact for platform %s"}`, platform)
		}

		go func() {
			defer guiInstallInProgress.Store(false)
			stagingDir, stageErr := core.DesktopUpdatesStagingDir(core.GetBaseDataDir())
			if stageErr != nil || stagingDir == "" {
				stagingDir = os.TempDir()
			}
			downloadDest := filepath.Join(stagingDir, fmt.Sprintf("voq_upd_%d_%s", manifest.VersionCode, art.FileName))
			_ = os.Remove(downloadDest)
			logger.Log("UPDATER", "GUI starting download of v%s (code %d) artifact %s (%d bytes) to %s",
				manifest.VersionName, manifest.VersionCode, art.FileName, art.Size, downloadDest)

			chunkFetcher := c.NewRelayChunkFetcher(art.SHA256, art.NostrChunkCount, 20)
			lastLoggedPct := -10
			progressWrapper := func(done, total int64) {
				pct := 0
				if total > 0 {
					pct = int((done * 100) / total)
				}
				if pct >= lastLoggedPct+20 || pct == 100 {
					lastLoggedPct = pct
					logger.Log("UPDATER", "GUI download progress: %d%% (%d/%d bytes)", pct, done, total)
				}
				w.Dispatch(func() {
					w.Eval(fmt.Sprintf("if (typeof onUpdateProgressDirect === 'function') onUpdateProgressDirect(%d, %d, %d, %q);", done, total, pct, fmt.Sprintf("Downloading %s (%d%%)", art.FileName, pct)))
				})
			}

			w.Dispatch(func() {
				w.Eval("if (typeof onUpdateProgressDirect === 'function') onUpdateProgressDirect(0, 100, 0, 'Downloading...');")
			})

			ctx := context.Background()
			var updHTTPClient *http.Client
			var dlOpts core.UpdateDownloadOptions
			if c != nil {
				dlOpts = c.BuildUpdateDownloadOptions(manifest, art)
				if c.TorMgr != nil {
					updHTTPClient = c.TorMgr.GetUntrustedHTTPClient(0)
				}
			}
			if err := core.DownloadArtifactToFileWithOptions(ctx, art, downloadDest, updHTTPClient, dlOpts, chunkFetcher, progressWrapper); err != nil {
				logger.Log("UPDATER", "GUI DownloadArtifactToFile error: %v", err)
				w.Dispatch(func() {
					w.Eval(fmt.Sprintf("if (typeof onUpdateProgressDirect === 'function') onUpdateProgressDirect(0, 0, -1, %q);", err.Error()))
				})
				return
			}

			logger.Log("UPDATER", "GUI artifact downloaded and cryptographically verified: %s", downloadDest)
			w.Dispatch(func() {
				w.Eval("if (typeof onUpdateProgressDirect === 'function') onUpdateProgressDirect(100, 100, 100, 'Applying update...');")
			})

			targetExecPath, _ := os.Executable()
			if resolved, rErr := filepath.EvalSymlinks(targetExecPath); rErr == nil && resolved != "" {
				targetExecPath = resolved
			}

			if err := core.ApplyDesktopBinaryReplacementWithHash(targetExecPath, downloadDest, art.SHA256); err != nil {
				logger.Log("UPDATER", "GUI ApplyDesktopBinaryReplacement error: %v", err)
				w.Dispatch(func() {
					w.Eval(fmt.Sprintf("if (typeof onUpdateProgressDirect === 'function') onUpdateProgressDirect(0, 0, -1, %q);", err.Error()))
				})
				return
			}

			if manifest.ReleasedAt > 0 {
				c.AdvanceUpdateSince(manifest.ReleasedAt)
			} else {
				c.AdvanceUpdateSince(time.Now().Unix())
			}
			c.DismissUpdate(manifest.VersionCode)

			logger.Log("UPDATER", "GUI binary replaced successfully at %s! Scheduling restart in 800ms...", targetExecPath)
			w.Dispatch(func() {
				w.Eval("if (typeof onUpdateProgressDirect === 'function') onUpdateProgressDirect(100, 100, 100, 'Update applied! Restarting...');")
			})

			time.AfterFunc(800*time.Millisecond, func() {
				if err := core.RestartDesktopApplication(targetExecPath, os.Args[1:]); err != nil {
					logger.Log("UPDATER", "GUI RestartDesktopApplication error: %v", err)
				}
			})
		}()

		return `{"ok": true, "status": "started"}`
	})


	htmlStr, _, err := buildInlinedWebHTML(strings.ToLower(strings.TrimSpace(os.Getenv("NOSTR_BBS_LANG"))))
	if err != nil {
		return err
	}

	w.SetHtml(htmlStr)
	SetDeepLinkHandler(func(uri string) {
		rawJSON, _ := json.Marshal(uri)
		w.Dispatch(func() {
			w.Eval(fmt.Sprintf("window.voqHandleIncomingDeepLink && window.voqHandleIncomingDeepLink(%s);", string(rawJSON)))
		})
	})
	defer SetDeepLinkHandler(nil)
	logger.Log("GUI", "Starting main w.Run() loop...")
	w.Run()
	setBurnCaptureProtection(w.Window(), false)
	media.DefaultBurnVault.BurnAll()
	stopNativeCamera()
	return nil
}

func collectAppInfo(c *client.NostrClient, clientTreeVersion int64) AppInfo {
	torRunning := c.TorMgr != nil && c.TorMgr.CheckTorAvailability()
	torEnabled := c.TorMgr != nil && c.TorMgr.IsEnabled && torRunning
	proxyAddr := "127.0.0.1:9050"
	if c.TorMgr != nil && c.TorMgr.ProxyAddr != "" {
		proxyAddr = c.TorMgr.ProxyAddr
	}
	myPubHex := hex.EncodeToString(c.PubKeyBytes)
	myNpub := c.GetNpub()
	netDisp := ""
	if c.Storage != nil {
		netDisp = c.Storage.GetNetworkDisplayName(c.NetworkKey)
	}
	var availNets []string
	if c.Storage != nil {
		availNets = c.Storage.GetSavedNetworks()
	}
	var savedNets []models.SavedNetwork
	if c.Storage != nil {
		savedNets = c.Storage.GetSavedNetworkList()
	}
	areaDisp := c.GetDisplayArea(c.Area)
	connRelays := c.GetConnectedRelaysCount()
	blockedCount := len(c.GetBlockedUsers())
	isMod := c.IsAreaModerator(c.Area)

	profileName := ""
	totalRelays := 0
	if c.Storage != nil {
		profileName = c.Storage.ProfileName
		totalRelays = len(c.Storage.Config.Relays)
	}

	info := AppInfo{
		Nickname:               c.Nickname,
		ProfileName:            profileName,
		MyPubKey:               myPubHex,
		MyNpub:                 myNpub,
		NetworkKey:             c.NetworkKey,
		NetworkDisplayName:     netDisp,
		AvailableNetworks:      availNets,
		SavedNetworks:          savedNets,
		CurrentArea:            c.Area,
		CurrentAreaDisplayName: areaDisp,
		ConnectedRelays:        connRelays,
		TotalRelays:            totalRelays,
		TorEnabled:             torEnabled,
		TorRunning:             torRunning,
		TorProxyAddr:           proxyAddr,
		Areas:                  make([]AreaItem, 0),
		Contacts:               make([]ContactItem, 0),
		Threads:                make([]ThreadItem, 0),
		BlockedCount:           blockedCount,
		IsAreaModerator:        isMod,
		NetworkCreatorPK:       c.GetNetworkCreatorPK(),
		CanCreateArea:          c.CanCreateArea(),
		SoundTestAllowed:       c.SoundTestAllowed,
		EchoMode:               c.EchoMode,
		MediaHttpPort:          mediaHttpPort,
		MediaServerURL:         fmt.Sprintf("http://127.0.0.1:%d", mediaHttpPort),
		SecurityMigrationNotice: core.GetAndClearSecurityUpgradeNotice(),
		DatabaseResetNotice:    core.GetAndClearDatabaseResetNotice(),
		UpdateStatus:           c.GetUpdateStatus(),
	}

	// 1. Areas
	areasWithCounts := c.GetEchoAreasWithCounts()
	areasCountsMap := make(map[string]*models.EchoArea)
	for _, ea := range areasWithCounts {
		areasCountsMap[ea.Name] = ea
	}

	for _, a := range c.AreasList {
		unread := 0
		unreadToMe := 0
		total := 0
		if ea, ok := areasCountsMap[a.Name]; ok && ea != nil {
			unread = ea.UnreadCount
			unreadToMe = ea.UnreadReplyToMeCount
			total = ea.TotalCount
		}
		info.Areas = append(info.Areas, AreaItem{
			Name:                 a.Name,
			DisplayName:          c.GetDisplayArea(a.Name),
			UnreadCount:          unread,
			UnreadReplyToMeCount: unreadToMe,
			TotalCount:           total,
		})
	}

	if ea, ok := areasCountsMap[c.Area]; ok && ea != nil {
		info.TotalMessages = ea.TotalCount
	}
	info.TotalThreads = len(c.Threads)

	// 2. Contacts with live presence statuses (Lock-free snapshot & sort)
	type contactTemp struct {
		peer   models.Peer
		status string
		label  string
	}

	var rawPeers []models.Peer
	if c != nil {
		rawPeers = c.GetContactsList()
	}

	contactTemps := make([]contactTemp, 0, len(rawPeers))
	nickCounts := make(map[string]int)

	for _, p := range rawPeers {
		cleanNick := strings.ToLower(strings.TrimSpace(p.Nick))
		cleanPK := strings.ToLower(strings.TrimSpace(p.PubKey))
		if cleanPK == "" || strings.EqualFold(cleanPK, myPubHex) || cleanPK == "9212842070fcd2d2e12c4fdd648b0f968ea6c892c15d3857737a68ab03a9f1d1" || cleanNick == "anonymous" || cleanNick == "anon" {
			continue
		}
		st, label, _ := c.GetPeerPresence(p.PubKey)
		contactTemps = append(contactTemps, contactTemp{
			peer:   p,
			status: st,
			label:  label,
		})
		nickCounts[strings.ToLower(p.Nick)]++
	}

	// Deterministic lock-free sorting
	sort.Slice(contactTemps, func(i, j int) bool {
		rank := func(st string) int {
			switch st {
			case "ONLINE":
				return 0
			case "AWAY":
				return 1
			default:
				return 2
			}
		}
		rI, rJ := rank(contactTemps[i].status), rank(contactTemps[j].status)
		if rI != rJ {
			return rI < rJ
		}
		ni, nj := strings.ToLower(contactTemps[i].peer.Nick), strings.ToLower(contactTemps[j].peer.Nick)
		if ni != nj {
			return ni < nj
		}
		return contactTemps[i].peer.PubKey < contactTemps[j].peer.PubKey
	})

	for _, ct := range contactTemps {
		displayNick := ct.peer.Nick
		if displayNick == "" || len(displayNick) == 64 || strings.HasPrefix(displayNick, "npub1") || (len(ct.peer.PubKey) >= 8 && displayNick == ct.peer.PubKey[:8]) {
			if r := c.ResolveNick(ct.peer.PubKey); r != "" && len(r) != 64 && !strings.HasPrefix(r, "npub1") && (len(ct.peer.PubKey) < 8 || r != ct.peer.PubKey[:8]) {
				displayNick = r
			} else if len(ct.peer.PubKey) >= 8 {
				displayNick = ct.peer.PubKey[:8]
			}
		}
		if nickCounts[strings.ToLower(displayNick)] > 1 {
			shortPK := ct.peer.PubKey
			if len(shortPK) > 4 {
				shortPK = shortPK[:4]
			}
			displayNick = fmt.Sprintf("%s (%s)", displayNick, shortPK)
		}

		info.Contacts = append(info.Contacts, ContactItem{
			Nick:   displayNick,
			PubKey: ct.peer.PubKey,
			Npub:   c.GetNpubForPK(ct.peer.PubKey),
			Status: ct.status,
			Label:  ct.label,
		})
	}

	// 3. Threads and Tree items in current area
	currentTreeVersion := c.GetVisibleTreeVersion()
	info.TreeVersion = currentTreeVersion
	if clientTreeVersion > 0 && clientTreeVersion == currentTreeVersion {
		info.TreeUnchanged = true
		info.TreeItems = nil
	} else {

		myPKHex := ""
		if len(c.PubKeyBytes) == 32 {
			myPKHex = strings.ToLower(fmt.Sprintf("%x", c.PubKeyBytes))
		}
		myNpub := c.GetNpub()
		myNick := c.Nickname
		var readMap map[string]bool
		if c.Storage != nil {
			readMap = c.Storage.ReadEvents
		}
		visibleItems := c.GetVisibleItems()
		info.TreeItems = make([]TreeRowItem, 0, len(visibleItems))

		for _, item := range visibleItems {
			m := item.Msg
			if m != nil {
				thKey := ""
				if item.Thread != nil {
					thKey = item.Thread.Key
				}

				firstLine := m.FirstMeaningfulLine()

				author := m.From
				if author == "" || author == m.FromPK || len(author) == 64 || strings.HasPrefix(author, "npub1") {
					author = c.ResolveNick(m.FromPK)
				} else {
					if r := c.ResolveNick(m.FromPK); r != "" && len(r) != 64 && !strings.HasPrefix(r, "npub1") && (len(m.FromPK) < 8 || r != m.FromPK[:8]) {
						author = r
					}
				}
				fromNpub := c.GetNpubForPK(m.FromPK)

				toNick := m.To
				toPK := m.To
				toNpub := ""
				if len(toPK) == 64 || strings.HasPrefix(toPK, "npub1") {
					toNpub = c.GetNpubForPK(toPK)
					if resolvedTo := c.ResolveNick(toPK); resolvedTo != "" && len(resolvedTo) != 64 && !strings.HasPrefix(resolvedTo, "npub1") {
						toNick = resolvedTo
					}
				} else if toNick != "" {
					if tpk := c.ResolveTargetPubkey(toNick); tpk != "" {
						toPK = tpk
						toNpub = c.GetNpubForPK(tpk)
					}
				}

				dispText := m.Subj
				if item.ItemType == "peer_root" {
					if item.Thread != nil && item.Thread.Title != "" {
						author = item.Thread.Title
						if len(author) == 64 || strings.HasPrefix(author, "npub1") {
							if r := c.ResolveNick(author); r != "" && len(r) != 64 && !strings.HasPrefix(r, "npub1") {
								author = r
							}
						}
					}
					dispText = fmt.Sprintf("🔒 Direct Messages (%d)", item.Count)
				} else if item.ItemType == "subthread_root" {
					if item.SubThread != nil && item.SubThread.Title != "" {
						dispText = item.SubThread.Title
					}
				} else if item.ItemType == "thread_root" {
					if item.Thread != nil && item.Thread.Title != "" {
						dispText = item.Thread.Title
					}
				} else if item.ItemType == "thread_reply" {
					if firstLine != "" && (dispText == "" || strings.HasPrefix(strings.ToLower(dispText), "re:")) {
						dispText = firstLine
					}
				}
				if dispText == "" {
					if firstLine != "" {
						dispText = firstLine
					} else {
						dispText = "(No subject)"
					}
				}

				hasAtt, attName, imgURL := extractImageAndAttachment(m)
				secBadge := models.DetermineSecurityBadge(m)
				msgStatus := m.Status
				if msgStatus == "" {
					msgStatus = "sent"
				}
				attSize := ""
				attPath := ""
				if hasAtt {
					if m.ImageAttachment != nil {
						if p, ok := m.ImageAttachment["path"].(string); ok && p != "" {
							attPath = p
							if fi, err := os.Stat(p); err == nil {
								attSize = client.FormatFileSize(fi.Size())
							}
						}
					}
					if attPath == "" && attName != "" {
						searchDirs := []string{
							filepath.Join(c.Nickname, "downloads", attName),
							filepath.Join("downloads", c.Nickname, attName),
							filepath.Join("downloads", attName),
						}
						if c.Storage != nil && c.Storage.DataDir != "" {
							searchDirs = append(searchDirs,
								filepath.Join(c.Storage.DataDir, "downloads", attName),
								filepath.Join(c.Storage.DataDir, attName),
							)
						}
						if globMatches, err := filepath.Glob(filepath.Join("networks", "*", "downloads", attName)); err == nil {
							searchDirs = append(searchDirs, globMatches...)
						}
						for _, tryP := range searchDirs {
							if fi, err := os.Stat(tryP); err == nil && fi.Size() > 0 && !fi.IsDir() {
								absP, _ := filepath.Abs(tryP)
								attPath = absP
								if attSize == "" {
									attSize = client.FormatFileSize(fi.Size())
								}
								if m.ImageAttachment == nil {
									m.ImageAttachment = make(map[string]interface{})
								}
								m.ImageAttachment["path"] = absP
								if c.Storage != nil {
									_ = c.Storage.UpdateMessageAttachmentPath(c.Storage.ProfileName, m.ID, absP)
								}
								break
							}
						}
					}
					if attSize == "" && m.MediaAttachment != nil && m.MediaAttachment.Size > 0 {
						attSize = client.FormatFileSize(m.MediaAttachment.Size)
					}
				}

				bodyText := m.Body
				if len(bodyText) > 200000 {
					bodyText = bodyText[:200000] + "\n\n[...Message text truncated due to size limit (200 KB)...]"
				}

				rootTS := m.TS
				var ownIDs map[string]bool
				hasOwn := false
				unreadToMe := 0
				anyToMe := false
				lastReplyFrom := ""
				lastReplyTo := ""
				lastReplyText := ""
				lastReplyDate := ""
				lastReplyIsToMe := false
				var threadMsgs []*models.Message

				if item.Thread != nil {
					if rootM := item.Thread.GetRootMessage(); rootM != nil {
						rootTS = rootM.TS
					}
					unreadToMe, anyToMe, hasOwn = item.Thread.GetUnreadReplyToMeCount(readMap, myPKHex, myNpub, myNick)
					ownIDs, _ = item.Thread.BuildOwnMsgIDMap(myPKHex, myNick)
					threadMsgs = item.Thread.GetMessages()
					if item.ItemType == "thread_root" || item.ItemType == "peer_root" {
						if lastMsg := item.Thread.GetLastMessage(); lastMsg != nil && len(threadMsgs) > 1 {
							lastReplyFrom = lastMsg.From
							if lastReplyFrom == "" || len(lastReplyFrom) == 64 || strings.HasPrefix(lastReplyFrom, "npub1") {
								if r := c.ResolveNick(lastMsg.FromPK); r != "" {
									lastReplyFrom = r
								}
							}
							lastReplyTo = lastMsg.To
							lastReplyText = lastMsg.FirstMeaningfulLine()
							lastReplyDate = time.Unix(lastMsg.TS, 0).Format("02.01 15:04")
							lastReplyIsToMe = lastMsg.IsReplyToUser(myPKHex, myNpub, myNick, ownIDs)
						}
					}
				}

				isOwn := myPKHex != "" && strings.EqualFold(m.FromPK, myPKHex)
				if isOwn {
					hasOwn = true
				}
				isReplyToMe := m.IsReplyToUser(myPKHex, myNpub, myNick, ownIDs)
				if item.ItemType == "thread_root" && item.IsFolded && (unreadToMe > 0 || anyToMe) {
					isReplyToMe = true
				}

				repID := m.GetReplyToID()
				repAuthor := ""
				repSnippet := ""
				repIndex := 0
				if len(threadMsgs) > 1 {
					msgIdx := -1
					for i, tm := range threadMsgs {
						if tm != nil && tm.ID == m.ID {
							msgIdx = i
							break
						}
					}
					if msgIdx > 0 {
						if repID != "" {
							for i, cand := range threadMsgs {
								if cand != nil && cand.ID == repID {
									repAuthor = cand.From
									repSnippet = cand.FirstMeaningfulLine()
									repIndex = i + 1
									break
								}
							}
						}
						if repAuthor == "" && toNick != "" && !strings.EqualFold(toNick, "All") && !strings.EqualFold(toNick, "Everyone") {
							for i := msgIdx - 1; i >= 0; i-- {
								cand := threadMsgs[i]
								if cand != nil && cand.ID != m.ID && strings.EqualFold(cand.From, toNick) {
									repID = cand.ID
									repAuthor = cand.From
									repSnippet = cand.FirstMeaningfulLine()
									repIndex = i + 1
									break
								}
							}
						}
					}
				}

				mItem := &MessageItem{
					ID:              m.ID,
					From:            author,
					FromPK:          m.FromPK,
					FromNpub:        fromNpub,
					To:              toNick,
					ToPK:            toPK,
					ToNpub:          toNpub,
					Subject:         m.Subj,
					Body:            bodyText,
					FormattedDate:   time.Unix(m.TS, 0).Format("02.01.2006 15:04"),
					TS:              m.TS,
					IsE2E:           m.IsE2E,
					SecurityBadge:   secBadge,
					Status:          msgStatus,
					HasAttachment:   hasAtt,
					AttachmentName:  attName,
					AttachmentSize:  attSize,
					AttachmentPath:  attPath,
					ImageURL:        imgURL,
					MediaAttachment: m.MediaAttachment,
					CanDelete:       c.CanDeleteMessage(m),
					IsOwn:           isOwn,
					IsPinned:        item.IsPinned || m.IsPinned,
					IsReplyToMe:     isReplyToMe,
					ReplyToID:       repID,
					ReplyToAuthor:   repAuthor,
					ReplyToSnippet:  repSnippet,
					ReplyToIndex:    repIndex,
				}

				rowID := m.ID
				if item.ItemType == "peer_root" {
					rowID = fmt.Sprintf("peer_%s", thKey)
				} else if item.ItemType == "subthread_root" && item.SubThread != nil {
					rowID = fmt.Sprintf("sub_%s_%s", thKey, item.SubThread.Key)
				} else if item.ItemType == "thread_root" && thKey != "" {
					rowID = fmt.Sprintf("root_%s_%s", thKey, m.ID)
				} else if item.ItemType == "thread_reply" {
					rowID = fmt.Sprintf("reply_%s", m.ID)
				}

				subjectVal := m.Subj
				if item.ItemType == "thread_root" && item.Thread != nil && item.Thread.Title != "" {
					subjectVal = item.Thread.Title
				}

				info.TreeItems = append(info.TreeItems, TreeRowItem{
					ID:                   rowID,
					MessageID:            m.ID,
					ThreadKey:            thKey,
					ItemType:             item.ItemType,
					Depth:                item.Depth,
					IsFolded:             item.IsFolded,
					HasChildren:          item.HasChildren || item.Count > 1,
					Count:                item.Count,
					ReplyCount:           item.Count,
					UnreadCount:          item.UnreadCount,
					UnreadReplyToMeCount: unreadToMe,
					IsLastReply:          item.IsLastReply,
					IsUnread:             item.IsUnread,
					IsPinned:             item.IsPinned || m.IsPinned,
					IsOwn:                isOwn,
					HasOwnMessages:       hasOwn,
					IsReplyToMe:          isReplyToMe,
					From:                 author,
					FromPK:               m.FromPK,
					FromNpub:             fromNpub,
					To:                   toNick,
					ToPK:                 toPK,
					ToNpub:               toNpub,
					FormattedDate:        time.Unix(m.TS, 0).Format("02.01 15:04"),
					TS:                   m.TS,
					RootTS:               rootTS,
					Subject:              subjectVal,
					FirstLine:            firstLine,
					DisplayText:          dispText,
					SecurityBadge:        secBadge,
					Status:               msgStatus,
					HasAttachment:        hasAtt,
					IsVideo:              (m.MediaAttachment != nil && m.MediaAttachment.IsVideo) || core.IsVideoFile(attName, ""),
					IsAudio:              (m.MediaAttachment != nil && m.MediaAttachment.IsAudio) || core.IsAudioFile(attName, ""),
					AttachmentName:       attName,
					AttachmentSize:       attSize,
					AttachmentPath:       attPath,
					ImageURL:             imgURL,
					MediaAttachment:      m.MediaAttachment,
					ReplyToID:            repID,
					ReplyToAuthor:        repAuthor,
					ReplyToSnippet:       repSnippet,
					ReplyToIndex:         repIndex,
					LastReplyFrom:        lastReplyFrom,
					LastReplyTo:          lastReplyTo,
					LastReplyText:        lastReplyText,
					LastReplyDate:        lastReplyDate,
					LastReplyIsToMe:      lastReplyIsToMe,
					Message:              mItem,
				})
			}
		}
	}

	// 4. Active Call
	activeCall, callPeer, callAnswered := c.GetActiveCallInfo()
	if activeCall != nil {
		durationSec := 0
		if callAnswered {
			if callStartTime.IsZero() && activeCall != nil && !activeCall.StartTime.IsZero() {
				callStartTime = activeCall.StartTime
			}
			if !callStartTime.IsZero() {
				durationSec = int(time.Since(callStartTime).Seconds())
			}
		}
		peerNick := "Peer"
		if callPeer != nil && callPeer["nick"] != "" {
			peerNick = callPeer["nick"]
		}
		if callPeer != nil && callPeer["pk"] != "" {
			if r := c.ResolveNick(callPeer["pk"]); r != "" && len(r) != 64 && !strings.HasPrefix(r, "npub1") && (len(peerNick) == 64 || peerNick == "Peer" || peerNick == "Unknown" || peerNick == callPeer["pk"][:min(8, len(callPeer["pk"]))]) {
				peerNick = r
			}
		}
		isMeSpeaking, myLevel, _ := activeCall.GetMicActivity()
		isPeerSpeaking, peerLevel, _ := activeCall.GetIncomingActivity()
		if activeCall.Muted || (activeCall.IsCaller && !callAnswered) {
			isMeSpeaking = false
			myLevel = 0
		}
		if activeCall.IsCaller && !callAnswered {
			isPeerSpeaking = false
			peerLevel = 0
		}
		relayName := ""
		if callPeer != nil {
			relayName = callPeer["primary_relay"]
		}
		if relayName == "" && activeCall != nil {
			activeCall.RLock()
			relayName = activeCall.PrimaryRelay
			activeCall.RUnlock()
		}
		info.ActiveCall = &CallInfoItem{
			IsActive:       true,
			IsCaller:       activeCall.IsCaller,
			CallAnswered:   callAnswered,
			MyNick:         c.Nickname,
			PeerNick:       peerNick,
			Mode:           activeCall.Mode,
			RouteSchema:    c.GetCallRouteSchema(),
			Relay:          relayName,
			Duration:       durationSec,
			IsMeSpeaking:   isMeSpeaking,
			IsPeerSpeaking: isPeerSpeaking,
			MyLevel:        myLevel,
			PeerLevel:      peerLevel,
			IsMuted:        activeCall.Muted,
			MicAmp:         myLevel,
			IsPQC:          activeCall.IsPQC,
			TxCodec:        activeCall.GetCodecMode(),
			RxCodec:        activeCall.GetIncomingCodec(),
			ForcedCodec:    activeCall.ForcedCodec,
		}
	}

	// 5. Incoming Call
	incCall := c.GetIncomingCall()
	if incCall != nil && (activeCall == nil || !activeCall.Running) {
		caller := "Unknown"
		if n, ok := incCall["caller_nick"].(string); ok && n != "" {
			caller = n
		} else if n, ok := incCall["from_nick"].(string); ok && n != "" {
			caller = n
		}
		callerPK := ""
		if pk, ok := incCall["caller_pk"].(string); ok && pk != "" {
			callerPK = pk
		} else if pk, ok := incCall["from_pk"].(string); ok && pk != "" {
			callerPK = pk
		}
		callerNick := caller
		if callerPK != "" {
			if r := c.ResolveNick(callerPK); r != "" && len(r) != 64 && !strings.HasPrefix(r, "npub1") && (len(callerNick) == 64 || callerNick == "Unknown" || callerNick == "Peer" || callerNick == callerPK[:min(8, len(callerPK))]) {
				callerNick = r
				caller = r
			}
		}
		mode := "relay"
		if m, ok := incCall["mode"].(string); ok && m != "" {
			mode = m
		}
		isPQC := false
		if pq, ok := incCall["is_pqc"].(bool); ok {
			isPQC = pq
		} else if incCall["pq_ek"] != nil && incCall["pq_ek"] != "" {
			isPQC = true
		}
		info.IncomingCall = &IncomingCallItem{
			Caller:     caller,
			CallerNick: callerNick,
			CallerPK:   callerPK,
			CallerNpub: c.GetNpubForPK(callerPK),
			Mode:       mode,
			IsPQC:      isPQC,
		}
		logger.Log("GUI_COLLECT", "Dispatching incoming call to UI: Caller=<%s> Mode=%s PQC=%t", callerNick, mode, isPQC)
	}

	// 6. Incoming Direct Message / E2E Notification
	incDM := c.GetIncomingDMNotification()
	if incDM != nil {
		dmNick := incDM.FromNick
		if dmNick == "" || len(dmNick) == 64 || strings.HasPrefix(dmNick, "npub1") || dmNick == incDM.FromPK {
			if r := c.ResolveNick(incDM.FromPK); r != "" && len(r) != 64 && !strings.HasPrefix(r, "npub1") {
				dmNick = r
			}
		}
		info.IncomingDM = &IncomingDirectMessageItem{
			ID:        incDM.ID,
			FromNick:  dmNick,
			FromPK:    incDM.FromPK,
			FromNpub:  c.GetNpubForPK(incDM.FromPK),
			Subject:   incDM.Subject,
			Body:      incDM.Body,
			Snippet:   incDM.Snippet,
			Timestamp: incDM.TS,
			DateStr:   incDM.DateStr,
			IsLive:    incDM.IsLive,
		}
	}

	gw, burn, eph := c.GetPrivacyOptions()
	info.GiftWrapMode = gw
	info.GiftWrap = gw
	info.BurnOnReadMode = burn
	info.BurnOnRead = burn
	info.EphemeralP2PMode = eph
	info.EphemeralP2P = eph

	// 7. Incoming File Offer (>10 MB manual confirmation)
	if offer := c.GetIncomingFileOffer(); offer != nil {
		sNick := offer.SenderNick
		if sNick == "" || len(sNick) == 64 || strings.HasPrefix(sNick, "npub1") {
			if r := c.ResolveNick(offer.SenderPK); r != "" {
				sNick = r
			}
		}
		info.IncomingFileOffer = &IncomingFileOfferItem{
			SessionID:  offer.SessionID,
			FileName:   offer.FileName,
			FileSize:   offer.FileSize,
			SenderNick: sNick,
			SenderPK:   offer.SenderPK,
			SenderNpub: c.GetNpubForPK(offer.SenderPK),
			Text:       offer.Text,
		}
	}

	// 8. Active File Transfer Progress
	if prog := c.GetActiveFileProgress(); prog != nil {
		info.ActiveTransfer = &FileTransferProgressItem{
			SessionID:     prog.SessionID,
			FileName:      prog.FileName,
			FileSize:      prog.FileSize,
			BytesDone:     prog.BytesDone,
			Percent:       prog.Percent,
			SpeedBytesSec: prog.SpeedBytesSec,
			IsComplete:    prog.IsComplete,
			IsError:       prog.IsError,
			ErrorMsg:      prog.ErrorMsg,
			SavedPath:     prog.SavedPath,
			IsSender:      prog.IsSender,
		}
	}

	return info
}

func isImageFileName(name string) bool {
	ext := strings.ToLower(filepath.Ext(name))
	switch ext {
	case ".jpg", ".jpeg", ".png", ".gif", ".webp", ".bmp", ".ico", ".svg":
		return true
	default:
		return false
	}
}

func extractImageAndAttachment(m *models.Message) (bool, string, string) {
	if m == nil {
		return false, "", ""
	}
	hasAtt := m.ImageAttachment != nil
	attName := ""
	imgURL := ""
	if hasAtt {
		if n, ok := m.ImageAttachment["name"].(string); ok && n != "" {
			attName = n
		}
		if d, ok := m.ImageAttachment["data"].(string); ok && d != "" {
			imgURL = d
		}
		if imgURL == "" {
			if rb, ok := m.ImageAttachment["raw_bytes"].([]byte); ok && len(rb) > 0 {
				if isImageFileName(attName) {
					b64 := base64.StdEncoding.EncodeToString(rb)
					imgURL = "data:image/jpeg;base64," + b64
				}
			}
		}
		if imgURL == "" {
			var filePath string
			if p, ok := m.ImageAttachment["path"].(string); ok && p != "" {
				filePath = p
			}
			candidates := make([]string, 0, 8)
			if filePath != "" {
				candidates = append(candidates, filePath)
			}
			if attName != "" {
				candidates = append(candidates,
					filepath.Join("attachments", attName),
					filepath.Join("downloads", attName),
				)
				if base := core.GetBaseDataDir(); base != "" {
					candidates = append(candidates,
						filepath.Join(base, "attachments", attName),
						filepath.Join(base, "downloads", attName),
						filepath.Join(base, attName),
					)
				}
			}
			for _, cand := range candidates {
				if fi, err := os.Stat(cand); err == nil && !fi.IsDir() && fi.Size() > 0 {
					if b, err := os.ReadFile(cand); err == nil && len(b) > 0 {
						if isImageFileName(cand) || isImageFileName(attName) {
							ext := strings.ToLower(filepath.Ext(cand))
							if ext == "" {
								ext = strings.ToLower(filepath.Ext(attName))
							}
							mime := "image/jpeg"
							if ext == ".png" {
								mime = "image/png"
							} else if ext == ".gif" {
								mime = "image/gif"
							} else if ext == ".webp" {
								mime = "image/webp"
							} else if ext == ".svg" {
								mime = "image/svg+xml"
							}
							b64 := base64.StdEncoding.EncodeToString(b)
							imgURL = fmt.Sprintf("data:%s;base64,%s", mime, b64)
							if m.ImageAttachment != nil {
								if abs, aErr := filepath.Abs(cand); aErr == nil {
									m.ImageAttachment["path"] = abs
								}
							}
							break
						}
					}
				}
			}
		}
	}
	if m.Tags != nil {
		for _, t := range m.Tags {
			if len(t) >= 2 {
				if t[0] == "image" || t[0] == "imeta" {
					if imgURL == "" {
						imgURL = t[1]
					}
					if attName == "" && len(t) >= 3 && t[2] != "" {
						attName = strings.TrimPrefix(t[2], "name:")
					}
					hasAtt = true
					break
				} else if t[0] == "attachment" {
					hasAtt = true
					if attName == "" && len(t) >= 3 && t[2] != "" {
						attName = strings.TrimPrefix(t[2], "name:")
					}
					if isImageFileName(attName) || isImageFileName(t[1]) {
						if imgURL == "" {
							imgURL = t[1]
						}
					}
					break
				}
			}
		}
	}
	if m.MediaAttachment != nil {
		hasAtt = true
		if attName == "" {
			attName = m.MediaAttachment.FileName
		}
		if attName == "" {
			attName = "media_file"
		}
		if imgURL == "" && (isImageFileName(attName) || strings.HasPrefix(m.MediaAttachment.MimeType, "image/")) {
			imgURL = m.MediaAttachment.URL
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
		candidate := imgURLRegex.FindString(m.Body)
		if candidate != "" && isImageFileName(candidate) {
			imgURL = candidate
		}
	}
	if !hasAtt && strings.Contains(m.Body, "📁 File:") {
		for _, l := range strings.Split(m.Body, "\n") {
			l = strings.TrimSpace(l)
			if strings.HasPrefix(l, "📁 File:") {
				rest := strings.TrimSpace(strings.TrimPrefix(l, "📁 File:"))
				if idx := strings.LastIndex(rest, " ("); idx != -1 {
					attName = strings.TrimSpace(rest[:idx])
					hasAtt = true
					break
				} else if rest != "" {
					attName = rest
					hasAtt = true
					break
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
	return hasAtt, attName, imgURL
}

// generateCSPNonce generates a cryptographically random 128-bit base64 nonce for CSP.
func generateCSPNonce() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("failed to generate CSP nonce: %w", err)
	}
	return base64.StdEncoding.EncodeToString(b), nil
}

// buildInlinedWebHTML reads embedded web assets, injects a per-launch CSP nonce into
// script-src (removing 'unsafe-inline'), and inlines CSS and JS with matching nonce attributes.
func buildInlinedWebHTML(forceLang string) (string, string, error) {
	htmlBytes, err := webFS.ReadFile("web/index.html")
	if err != nil {
		return "", "", fmt.Errorf("failed to read web/index.html: %w", err)
	}
	nonce, err := generateCSPNonce()
	if err != nil {
		return "", "", err
	}

	cssBytes, _ := webFS.ReadFile("web/style.css")
	qrBytes, _ := webFS.ReadFile("web/qrcode.js")
	jsqrBytes, _ := webFS.ReadFile("web/jsqr.min.js")
	i18nBytes, _ := webFS.ReadFile("web/i18n.js")
	asciiBytes, _ := webFS.ReadFile("web/asciivideo.js")
	jsBytes, _ := webFS.ReadFile("web/app.js")
	chatEnhBytes, _ := webFS.ReadFile("web/chat_enhancements.js")

	htmlStr := string(htmlBytes)
	htmlStr = strings.Replace(htmlStr, "script-src 'self' 'unsafe-inline'", fmt.Sprintf("script-src 'self' 'nonce-%s'", nonce), 1)

	cssStr := fmt.Sprintf("<style>\n%s\n</style>", string(cssBytes))
	wrapScript := func(src []byte) string {
		return fmt.Sprintf("<script nonce=%q>\n%s\n</script>", nonce, string(src))
	}

	var langScript string
	if forceLang != "" {
		langScript = fmt.Sprintf("<script nonce=%q>\nwindow.__DEFAULT_LANG__ = %q;\ntry {\n  localStorage.setItem('nostr_golded_lang', %q);\n  localStorage.setItem('nostr_bbs_lang', %q);\n} catch(_) {}\n</script>\n", nonce, forceLang, forceLang, forceLang)
	}

	htmlStr = strings.Replace(htmlStr, `<link rel="stylesheet" href="style.css">`, cssStr, 1)
	htmlStr = strings.Replace(htmlStr, `<script src="qrcode.js"></script>`, wrapScript(qrBytes), 1)
	htmlStr = strings.Replace(htmlStr, `<script src="jsqr.min.js"></script>`, wrapScript(jsqrBytes), 1)
	htmlStr = strings.Replace(htmlStr, `<script src="i18n.js"></script>`, langScript+wrapScript(i18nBytes), 1)
	htmlStr = strings.Replace(htmlStr, `<script src="asciivideo.js"></script>`, wrapScript(asciiBytes), 1)
	htmlStr = strings.Replace(htmlStr, `<script src="app.js"></script>`, wrapScript(jsBytes), 1)
	htmlStr = strings.Replace(htmlStr, `<script src="chat_enhancements.js"></script>`, wrapScript(chatEnhBytes), 1)

	return htmlStr, nonce, nil
}
