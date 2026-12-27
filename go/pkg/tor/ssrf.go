package tor

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
)

var (
	// ErrNonPublicTargetBlocked is returned when an untrusted remote URL, redirect,
	// or resolved IP targets a loopback, private, link-local, unspecified, multicast,
	// or RFC 6598 CGNAT address.
	ErrNonPublicTargetBlocked = errors.New("non-public network target blocked by SSRF policy")

	// RFC 6598 Shared Address Space (CGNAT / Tailscale / mesh VPNs).
	cgnatPrefix = netip.MustParsePrefix("100.64.0.0/10")
)

type ctxKey int

const (
	ctxKeyAllowDirectFallback ctxKey = iota + 1
	ctxKeyBlockNonPublicTargets
	ctxKeyTrustedLocalService
)

// WithAllowDirectFallback sets a per-request direct-fallback override in ctx.
// When TorManager.StrictTorOnly is active (secret mode), this override is ignored.
func WithAllowDirectFallback(ctx context.Context, allow bool) context.Context {
	return context.WithValue(ctx, ctxKeyAllowDirectFallback, allow)
}

func allowDirectFallbackFromContext(ctx context.Context) (bool, bool) {
	if ctx == nil {
		return false, false
	}
	v, ok := ctx.Value(ctxKeyAllowDirectFallback).(bool)
	return v, ok
}

// WithBlockNonPublicTargets marks ctx as dialing an untrusted remote target
// (e.g. media URL from a message, P2P offer, deep-link, or redirect) so loopback,
// private, link-local, unspecified, multicast, and CGNAT targets are blocked.
func WithBlockNonPublicTargets(ctx context.Context) context.Context {
	return context.WithValue(ctx, ctxKeyBlockNonPublicTargets, true)
}

func blockNonPublicTargetsFromContext(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	v, _ := ctx.Value(ctxKeyBlockNonPublicTargets).(bool)
	return v
}

// WithTrustedLocalService marks ctx as an explicit trusted local service
// (e.g. Tor SOCKS5, local GUI media server, or test-only fake relay / httptest server).
func WithTrustedLocalService(ctx context.Context) context.Context {
	return context.WithValue(ctx, ctxKeyTrustedLocalService, true)
}

func trustedLocalServiceFromContext(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	v, _ := ctx.Value(ctxKeyTrustedLocalService).(bool)
	return v
}

// IsNonPublicIP reports whether addr is not a globally routable public IP address.
// It unmaps IPv4-mapped IPv6 addresses (e.g. ::ffff:127.0.0.1) and blocks loopback,
// private (RFC 1918 / ULA), link-local (RFC 3927 / fe80::/10), unspecified (0.0.0.0 / ::),
// multicast, and RFC 6598 CGNAT (100.64.0.0/10).
func IsNonPublicIP(addr netip.Addr) bool {
	if !addr.IsValid() {
		return true
	}
	addr = addr.Unmap()
	if addr.IsLoopback() ||
		addr.IsPrivate() ||
		addr.IsLinkLocalUnicast() ||
		addr.IsLinkLocalMulticast() ||
		addr.IsUnspecified() ||
		addr.IsMulticast() ||
		cgnatPrefix.Contains(addr) {
		return true
	}
	return false
}

// IsNonPublicHost reports whether host is a literal non-public IP or local hostname.
func IsNonPublicHost(host string) bool {
	h := strings.ToLower(strings.TrimSpace(host))
	h = strings.TrimPrefix(h, "[")
	h = strings.TrimSuffix(h, "]")
	h = strings.TrimSuffix(h, ".")
	if h == "" {
		return true
	}
	if h == "localhost" || strings.HasSuffix(h, ".localhost") || strings.HasSuffix(h, ".local") {
		return true
	}
	if addr, err := netip.ParseAddr(h); err == nil {
		return IsNonPublicIP(addr)
	}
	return false
}

// ValidateUntrustedURL checks that rawURL uses an http/https scheme and does not
// target a literal non-public host or IP address.
func ValidateUntrustedURL(rawURL string) error {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return fmt.Errorf("invalid url: %w", err)
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return fmt.Errorf("unsupported url scheme %q", u.Scheme)
	}
	if IsNonPublicHost(u.Hostname()) {
		return fmt.Errorf("%w: %s", ErrNonPublicTargetBlocked, u.Hostname())
	}
	return nil
}

// dialVerifiedPublicTCP resolves host, verifies every resolved IP is public (preventing
// DNS-rebinding SSRF), and dials the first verified public IP directly without TOCTOU.
func dialVerifiedPublicTCP(ctx context.Context, network, addr string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	if IsNonPublicHost(host) {
		return nil, fmt.Errorf("%w: %s", ErrNonPublicTargetBlocked, host)
	}
	if ipAddr, err := netip.ParseAddr(strings.Trim(host, "[]")); err == nil {
		if IsNonPublicIP(ipAddr) {
			return nil, fmt.Errorf("%w: %s", ErrNonPublicTargetBlocked, ipAddr)
		}
		var d net.Dialer
		return d.DialContext(ctx, network, net.JoinHostPort(ipAddr.Unmap().String(), port))
	}

	ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	if err != nil {
		return nil, err
	}
	if len(ips) == 0 {
		return nil, fmt.Errorf("no IP addresses resolved for %s", host)
	}
	for _, ip := range ips {
		if IsNonPublicIP(ip) {
			return nil, fmt.Errorf("%w: %s resolved to %s", ErrNonPublicTargetBlocked, host, ip.Unmap())
		}
	}
	var d net.Dialer
	return d.DialContext(ctx, network, net.JoinHostPort(ips[0].Unmap().String(), port))
}

// checkUntrustedRedirect blocks HTTP redirects to non-public hosts/IPs or non-HTTP schemes.
func checkUntrustedRedirect(req *http.Request, via []*http.Request) error {
	if len(via) >= 10 {
		return errors.New("stopped after 10 redirects")
	}
	if req == nil || req.URL == nil {
		return errors.New("invalid redirect target")
	}
	if trustedLocalServiceFromContext(req.Context()) {
		return nil
	}
	return ValidateUntrustedURL(req.URL.String())
}
