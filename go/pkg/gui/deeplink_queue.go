package gui

import (
	"strings"
	"sync"
)

var (
	deepLinkMu      sync.Mutex
	pendingDeepLink string
	deepLinkHandler func(uri string)
)

// EnqueueDeepLink stores an incoming deep-link URI (from CLI, IPC, or macOS Apple Events).
// If the GUI handler is already registered and ready, it is dispatched immediately.
func EnqueueDeepLink(uri string) {
	clean := strings.TrimSpace(uri)
	if clean == "" {
		return
	}
	deepLinkMu.Lock()
	h := deepLinkHandler
	if h == nil {
		pendingDeepLink = clean
		deepLinkMu.Unlock()
		return
	}
	deepLinkMu.Unlock()
	h(clean)
}

// PeekPendingDeepLink returns the queued deep link without clearing it.
func PeekPendingDeepLink() string {
	deepLinkMu.Lock()
	defer deepLinkMu.Unlock()
	return pendingDeepLink
}

// ConsumePendingDeepLink returns and clears the currently queued deep link.
func ConsumePendingDeepLink() string {
	deepLinkMu.Lock()
	defer deepLinkMu.Unlock()
	u := pendingDeepLink
	pendingDeepLink = ""
	return u
}

// SetDeepLinkHandler registers the active GUI callback for live deep-link dispatch
// and immediately delivers any queued URI.
func SetDeepLinkHandler(fn func(uri string)) {
	deepLinkMu.Lock()
	deepLinkHandler = fn
	queued := pendingDeepLink
	if fn != nil && queued != "" {
		pendingDeepLink = ""
	}
	deepLinkMu.Unlock()
	if fn != nil && queued != "" {
		fn(queued)
	}
}
