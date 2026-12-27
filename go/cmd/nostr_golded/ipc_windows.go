//go:build windows

package main

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"syscall"
	"unsafe"
)

const (
	pipeAccessInbound      = 0x00000001
	pipeTypeMessage        = 0x00000004
	pipeReadmodeMessage    = 0x00000002
	pipeWait               = 0x00000000
	pipeUnlimitedInstances = 255
	errorPipeConnected     = 535
)

var (
	ipcKernel32            = syscall.NewLazyDLL("kernel32.dll")
	procCreateNamedPipeW   = ipcKernel32.NewProc("CreateNamedPipeW")
	procConnectNamedPipe   = ipcKernel32.NewProc("ConnectNamedPipe")
	procDisconnectNamedPipe = ipcKernel32.NewProc("DisconnectNamedPipe")
)

func ipcPipeName(dataDir string) string {
	sum := sha256.Sum256([]byte(strings.ToLower(strings.TrimSpace(dataDir))))
	return `\\.\pipe\VOQ_Desktop_IPC_` + hex.EncodeToString(sum[:8])
}

// tryForwardDeepLinkToRunningInstance connects to the primary instance's Named Pipe
// and sends the incoming deep-link URI.
func tryForwardDeepLinkToRunningInstance(dataDir, uri string) bool {
	pipePath, err := syscall.UTF16PtrFromString(ipcPipeName(dataDir))
	if err != nil {
		return false
	}
	h, err := syscall.CreateFile(
		pipePath,
		syscall.GENERIC_WRITE,
		0,
		nil,
		syscall.OPEN_EXISTING,
		0,
		0,
	)
	if err != nil || h == syscall.InvalidHandle {
		return false
	}
	defer syscall.CloseHandle(h)

	payload := []byte(strings.TrimSpace(uri) + "\n")
	var written uint32
	if err := syscall.WriteFile(h, payload, &written, nil); err != nil {
		return false
	}
	return written > 0
}

// startDeepLinkIPCListener starts a per-user Windows Named Pipe server to receive
// deep links from secondary launches.
func startDeepLinkIPCListener(dataDir string, onURI func(string)) func() {
	pipeName := ipcPipeName(dataDir)
	stopCh := make(chan struct{})

	go func() {
		pipePath, err := syscall.UTF16PtrFromString(pipeName)
		if err != nil {
			return
		}
		for {
			select {
			case <-stopCh:
				return
			default:
			}
			r1, _, _ := procCreateNamedPipeW.Call(
				uintptr(unsafe.Pointer(pipePath)),
				pipeAccessInbound,
				pipeTypeMessage|pipeReadmodeMessage|pipeWait,
				pipeUnlimitedInstances,
				4096,
				4096,
				0,
				0,
			)
			h := syscall.Handle(r1)
			if h == syscall.InvalidHandle {
				return
			}
			ok, _, err := procConnectNamedPipe.Call(uintptr(h), 0)
			if ok == 0 && err != syscall.Errno(errorPipeConnected) {
				_ = syscall.CloseHandle(h)
				continue
			}
			buf := make([]byte, 4096)
			var n uint32
			if rErr := syscall.ReadFile(h, buf, &n, nil); rErr == nil && n > 0 {
				uri := strings.TrimSpace(string(buf[:n]))
				if uri != "" && onURI != nil {
					onURI(uri)
				}
			}
			_, _, _ = procDisconnectNamedPipe.Call(uintptr(h))
			_ = syscall.CloseHandle(h)
		}
	}()

	return func() {
		close(stopCh)
	}
}
