package client

import (
	"crypto/tls"
	"crypto/x509"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestRelayTLS_RejectsUntrustedAndAcceptsTestCA(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	wssURL := "wss://" + strings.TrimPrefix(srv.URL, "https://")

	// 1. Default strict TLS must reject the self-signed test server certificate.
	rcStrict := NewRelayConnection(wssURL, nil, nil)
	if err := rcStrict.connectAndServe(); err == nil {
		if rcStrict.WS != nil {
			rcStrict.WS.Close()
		}
		t.Fatalf("expected strict TLS verification to reject untrusted self-signed cert, but connectAndServe() succeeded")
	} else if !strings.Contains(err.Error(), "tls handshake failed") {
		t.Fatalf("expected tls handshake failure, got: %v", err)
	}

	// 2. With test-only RootCAs override, TLS handshake succeeds (and fails only at WS upgrade if handler didn't hijack).
	cert := srv.Certificate()
	pool := x509.NewCertPool()
	pool.AddCert(cert)

	rcTestCA := NewRelayConnection(wssURL, nil, nil)
	rcTestCA.SetTestTLSConfig(&tls.Config{
		RootCAs: pool,
	})
	err := rcTestCA.connectAndServe()
	if rcTestCA.WS != nil {
		rcTestCA.WS.Close()
	}
	// The TLS handshake succeeded if err is nil or is a WebSocket upgrade error (not a TLS handshake error).
	if err != nil && strings.Contains(err.Error(), "tls handshake failed") {
		t.Fatalf("expected TLS handshake to succeed with test CA, got: %v", err)
	}
}
