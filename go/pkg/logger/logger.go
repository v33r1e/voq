package logger

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
)

const (
	maxLogFileSize = 10 * 1024 * 1024 // 10 MB maximum log file size
	maxMemLines    = 100
)

var (
	logMu          sync.Mutex
	logFile        *os.File
	currentLogSize int64
	lastLogs       []string
	consoleOutput  = true
)

func getLogFilePath(name string) string {
	if dir := os.Getenv("NOSTR_BBS_LOG_DIR"); dir != "" {
		_ = os.MkdirAll(dir, 0755)
		return filepath.Join(dir, name)
	}
	return name
}

func EnableConsole(enable bool) {
	logMu.Lock()
	defer logMu.Unlock()
	consoleOutput = enable
}

func IsConsoleEnabled() bool {
	logMu.Lock()
	defer logMu.Unlock()
	return consoleOutput
}

func Init(nick string) {
	logMu.Lock()
	defer logMu.Unlock()

	if logFile == nil {
		targetPath := getLogFilePath("call_debug.log")
		f, err := os.OpenFile(targetPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0644)
		if err == nil {
			logFile = f
			if fi, err := f.Stat(); err == nil {
				currentLogSize = fi.Size()
			}
			checkRotateLocked()
			startHeader := fmt.Sprintf("=== Session started for <%s> [%s] ===\n", nick, time.Now().Format("2006-01-02 15:04:05.000"))
			n, _ := logFile.WriteString(startHeader)
			currentLogSize += int64(n)
			_ = logFile.Sync()
		}
	}
}

func Close() {
	logMu.Lock()
	defer logMu.Unlock()
	if logFile != nil {
		_ = logFile.Sync()
		_ = logFile.Close()
		logFile = nil
	}
	currentLogSize = 0
	lastLogs = nil
}

func checkRotateLocked() {
	if logFile == nil || currentLogSize < maxLogFileSize {
		return
	}
	_ = logFile.Close()
	logFile = nil
	oldPath := getLogFilePath("call_debug.old.log")
	curPath := getLogFilePath("call_debug.log")
	_ = os.Remove(oldPath)
	_ = os.Rename(curPath, oldPath)
	f, err := os.OpenFile(curPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0644)
	if err == nil {
		logFile = f
		currentLogSize = 0
		header := fmt.Sprintf("=== Log rotated [%s] ===\n", time.Now().Format("2006-01-02 15:04:05.000"))
		n, _ := logFile.WriteString(header)
		currentLogSize = int64(n)
	}
}

func Log(tag, format string, args ...interface{}) {
	logMu.Lock()
	defer logMu.Unlock()

	msg := fmt.Sprintf(format, args...)
	ts := time.Now().Format("15:04:05.000")
	line := fmt.Sprintf("[%s] [%-10s] %s", ts, tag, msg)

	lastLogs = append(lastLogs, line)
	if len(lastLogs) > maxMemLines {
		lastLogs = lastLogs[len(lastLogs)-maxMemLines:]
	}

	if consoleOutput {
		fmt.Println(line)
	}

	if logFile != nil {
		checkRotateLocked()
		if logFile != nil {
			n, _ := logFile.WriteString(line + "\n")
			currentLogSize += int64(n)
		}
	}
}

func GetRecentLogs() []string {
	logMu.Lock()
	defer logMu.Unlock()

	result := make([]string, len(lastLogs))
	copy(result, lastLogs)
	return result
}
