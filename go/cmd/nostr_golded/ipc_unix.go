//go:build !windows

package main

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"
)

func ipcSocketPath(dataDir string) string {
	clean := strings.TrimSpace(dataDir)
	if clean == "" {
		return filepath.Join(os.TempDir(), "voq-ipc.sock")
	}
	candidate := filepath.Join(clean, "ipc.sock")
	if len(candidate) <= 96 {
		return candidate
	}
	sum := sha256.Sum256([]byte(clean))
	return filepath.Join("/tmp", "voq-ipc-"+hex.EncodeToString(sum[:6])+".sock")
}

// tryForwardDeepLinkToRunningInstance attempts to send uri to an already-running
// VOQ instance listening on the user-private Unix domain socket.
func tryForwardDeepLinkToRunningInstance(dataDir, uri string) bool {
	sockPath := ipcSocketPath(dataDir)
	conn, err := net.DialTimeout("unix", sockPath, 600*time.Millisecond)
	if err != nil {
		return false
	}
	defer conn.Close()
	_ = conn.SetWriteDeadline(time.Now().Add(1 * time.Second))
	_, err = conn.Write([]byte(strings.TrimSpace(uri) + "\n"))
	return err == nil
}

// startDeepLinkIPCListener binds a user-private Unix domain socket (mode 0600)
// to receive deep links from secondary launches. Stale sockets are recovered cleanly.
func startDeepLinkIPCListener(dataDir string, onURI func(string)) func() {
	sockPath := ipcSocketPath(dataDir)

	// Recover from stale socket left behind after SIGKILL/crash.
	if _, err := os.Stat(sockPath); err == nil {
		if testConn, dialErr := net.DialTimeout("unix", sockPath, 200*time.Millisecond); dialErr == nil {
			testConn.Close()
			// Another active instance is already listening; do not steal its socket.
			return func() {}
		}
		_ = os.Remove(sockPath)
	}

	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		return func() {}
	}
	_ = os.Chmod(sockPath, 0600)

	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				_ = c.SetReadDeadline(time.Now().Add(2 * time.Second))
				reader := bufio.NewReader(c)
				line, err := reader.ReadString('\n')
				if err != nil && strings.TrimSpace(line) == "" {
					return
				}
				uri := strings.TrimSpace(line)
				if uri != "" && onURI != nil {
					onURI(uri)
				}
			}(conn)
		}
	}()

	return func() {
		_ = ln.Close()
		_ = os.Remove(sockPath)
	}
}
