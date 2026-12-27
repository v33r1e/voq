package tor

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"testing"
	"time"
)

func TestIsNonPublicIP_CoversAllReservedAndMappedRanges(t *testing.T) {
	nonPublic := []string{
		"127.0.0.1",
		"::1",
		"::ffff:127.0.0.1",
		"10.0.0.1",
		"172.16.5.4",
		"192.168.1.1",
		"169.254.169.254",
		"fe80::1",
		"0.0.0.0",
		"::",
		"100.64.0.1",   // RFC 6598 CGNAT / Tailscale
		"100.127.255.1",
		"224.0.0.1",    // Multicast
		"fc00::1",      // IPv6 ULA
	}
	for _, s := range nonPublic {
		addr := netip.MustParseAddr(s)
		if !IsNonPublicIP(addr) {
			t.Errorf("expected %s to be classified as non-public", s)
		}
	}

	public := []string{"93.184.216.34", "1.1.1.1", "2606:4700:4700::1111"}
	for _, s := range public {
		addr := netip.MustParseAddr(s)
		if IsNonPublicIP(addr) {
			t.Errorf("expected %s to be classified as public", s)
		}
	}
}

func TestUntrustedHTTPClient_BlocksLoopbackAndRedirects(t *testing.T) {
	localSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("secret-local-service"))
	}))
	defer localSrv.Close()

	tm := &TorManager{
		IsEnabled:           false,
		AllowDirectFallback: true,
	}
	client := tm.GetUntrustedHTTPClient(5 * time.Second)

	// 1. Direct request to loopback must be blocked
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, localSrv.URL, nil)
	resp, err := client.Do(req)
	if err == nil {
		resp.Body.Close()
		t.Fatal("expected GetUntrustedHTTPClient to block loopback target")
	}
	if !errors.Is(err, ErrNonPublicTargetBlocked) {
		t.Fatalf("expected ErrNonPublicTargetBlocked, got: %v", err)
	}

	// 2. Redirect check rejects redirect to loopback
	redirReq, _ := http.NewRequest(http.MethodGet, localSrv.URL, nil)
	if err := checkUntrustedRedirect(redirReq, nil); !errors.Is(err, ErrNonPublicTargetBlocked) {
		t.Fatalf("expected checkUntrustedRedirect to block loopback, got: %v", err)
	}

	// 3. Explicit trusted-local context permits local test service
	trustedReq, _ := http.NewRequestWithContext(WithTrustedLocalService(context.Background()), http.MethodGet, localSrv.URL, nil)
	resp2, err := client.Do(trustedReq)
	if err != nil {
		t.Fatalf("expected trusted-local context to allow local server, got: %v", err)
	}
	resp2.Body.Close()
}

func TestStrictTorOnly_IgnoresPerRequestAllowDirectAndClosesIdle(t *testing.T) {
	tm := &TorManager{
		ProxyAddr:           "127.0.0.1:1", // unreachable SOCKS5 port
		IsEnabled:           true,
		IsTorRunning:        false,
		AllowDirectFallback: true,
	}
	_ = tm.GetHTTPClient(2 * time.Second) // register tracked transport

	// Switch normal -> secret: closes idle connections & ignores per-request AllowDirectFallback(true)
	tm.SetStrictTorOnly(true)

	ctx := WithAllowDirectFallback(context.Background(), true)
	if _, err := tm.DialContext(ctx, "tcp", "example.com:443"); err == nil {
		t.Fatal("expected DialContext to fail closed in secret mode even with WithAllowDirectFallback(true)")
	}
}
