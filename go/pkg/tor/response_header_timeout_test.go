package tor

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestTorManagerBuildHTTPClient_ResponseHeaderTimeout(t *testing.T) {
	origDirect := ResponseHeaderTimeoutDirect
	origTor := ResponseHeaderTimeoutTor
	ResponseHeaderTimeoutDirect = 120 * time.Millisecond
	ResponseHeaderTimeoutTor = 240 * time.Millisecond
	defer func() {
		ResponseHeaderTimeoutDirect = origDirect
		ResponseHeaderTimeoutTor = origTor
	}()

	// 1. Verify direct client configures ResponseHeaderTimeoutDirect and aborts delayed response headers.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(2 * time.Second):
			w.WriteHeader(http.StatusOK)
		}
	}))
	defer srv.Close()

	directTM := &TorManager{IsEnabled: false, IsTorRunning: false}
	client := directTM.GetHTTPClient(0)
	tr, ok := client.Transport.(*http.Transport)
	if !ok || tr.ResponseHeaderTimeout != 120*time.Millisecond {
		t.Fatalf("expected direct ResponseHeaderTimeout=120ms, got %v", tr.ResponseHeaderTimeout)
	}

	start := time.Now()
	resp, err := client.Get(srv.URL)
	if resp != nil {
		resp.Body.Close()
	}
	elapsed := time.Since(start)
	if err == nil {
		t.Fatal("expected delayed response headers to time out")
	}
	if elapsed > 1*time.Second {
		t.Fatalf("delayed response headers took too long to abort: %v", elapsed)
	}

	// 2. Verify Tor-active / strict-secret client configures ResponseHeaderTimeoutTor.
	torTM := &TorManager{IsEnabled: true, IsTorRunning: true}
	torClient := torTM.GetHTTPClient(0)
	torTr, ok := torClient.Transport.(*http.Transport)
	if !ok || torTr.ResponseHeaderTimeout != 240*time.Millisecond {
		t.Fatalf("expected Tor ResponseHeaderTimeout=240ms, got %v", torTr.ResponseHeaderTimeout)
	}
}
