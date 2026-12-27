package storage

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"nostr_bbs/pkg/models"
)

// ResolveDesktopDataDir determines the canonical user data directory for desktop platforms.
//
// Resolution precedence:
//  1. NOSTR_BBS_DATA_DIR (all desktop OSes)
//  2. NOSTR_GOLDED_HOME (Windows legacy/custom override)
//  3. Windows: %LOCALAPPDATA%\VOQ (prod) or %LOCALAPPDATA%\VOQ-Test (test)
//  4. Linux / macOS: ~/.voq (prod) or ~/.voq-test (test)
func ResolveDesktopDataDir(goos string, isTestChannel bool) (string, error) {
	if envDir := strings.TrimSpace(os.Getenv("NOSTR_BBS_DATA_DIR")); envDir != "" {
		return filepath.Clean(envDir), nil
	}

	if goos == "windows" {
		if envDir := strings.TrimSpace(os.Getenv("NOSTR_GOLDED_HOME")); envDir != "" {
			return filepath.Clean(envDir), nil
		}
		dirName := "VOQ"
		if isTestChannel {
			dirName = "VOQ-Test"
		}
		if localAppData := strings.TrimSpace(os.Getenv("LOCALAPPDATA")); localAppData != "" {
			return filepath.Join(localAppData, dirName), nil
		}
		if homeDir, err := os.UserHomeDir(); err == nil && homeDir != "" {
			return filepath.Join(homeDir, "AppData", "Local", dirName), nil
		}
		if cfgDir, err := os.UserConfigDir(); err == nil && cfgDir != "" {
			return filepath.Join(cfgDir, dirName), nil
		}
		return "", fmt.Errorf("cannot determine Windows LOCALAPPDATA or home directory")
	}

	dirName := ".voq"
	if isTestChannel {
		dirName = ".voq-test"
	}
	homeDir, err := os.UserHomeDir()
	if err != nil || strings.TrimSpace(homeDir) == "" {
		return "", fmt.Errorf("cannot determine user home directory: %w", err)
	}
	return filepath.Join(homeDir, dirName), nil
}

// ResolveDefaultDesktopDataDir resolves the canonical desktop data directory for the
// current runtime.GOOS and models.BuildChannel.
func ResolveDefaultDesktopDataDir() (string, error) {
	isTest := strings.EqualFold(strings.TrimSpace(models.BuildChannel), models.BuildChannelTest)
	return ResolveDesktopDataDir(runtime.GOOS, isTest)
}

// EnsureDesktopDataDir creates the desktop data directory with private permissions (0700).
func EnsureDesktopDataDir(dir string) error {
	if strings.TrimSpace(dir) == "" {
		return fmt.Errorf("empty desktop data directory")
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	if runtime.GOOS != "windows" {
		_ = os.Chmod(dir, 0700)
	}
	return nil
}
