package media

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"nostr_bbs/pkg/tor"
)

func TestCheckBlossomAvailability(t *testing.T) {
	origTimeout := BlossomProbeTimeout
	t.Cleanup(func() { BlossomProbeTimeout = origTimeout })
	BlossomProbeTimeout = 300 * time.Millisecond

	okSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Real Blossom servers commonly reply 401 to unauthenticated HEAD /upload
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer okSrv.Close()

	err503Srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer err503Srv.Close()

	tarpitRelease := make(chan struct{})
	tarpitSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-tarpitRelease:
		case <-r.Context().Done():
		}
	}))
	defer func() {
		close(tarpitRelease)
		tarpitSrv.Close()
	}()

	// 1. All reachable
	repAll := CheckBlossomAvailability(context.Background(), &tor.TorManager{}, []string{okSrv.URL})
	if repAll.Status != "reachable" || repAll.ReachableCount != 1 || repAll.TotalCount != 1 {
		t.Fatalf("expected reachable 1/1, got %+v", repAll)
	}

	// 2. Degraded (1 reachable, 1 tarpit) — must complete in bounded parallel time
	start := time.Now()
	repDeg := CheckBlossomAvailability(context.Background(), &tor.TorManager{}, []string{okSrv.URL, tarpitSrv.URL})
	elapsed := time.Since(start)
	if repDeg.Status != "degraded" || repDeg.ReachableCount != 1 || repDeg.TotalCount != 2 {
		t.Fatalf("expected degraded 1/2, got %+v", repDeg)
	}
	if elapsed > 2*time.Second {
		t.Fatalf("expected bounded parallel probe < 2s, took %v", elapsed)
	}

	// 3. Blocked (tarpit + 503)
	start = time.Now()
	repBlk := CheckBlossomAvailability(context.Background(), &tor.TorManager{}, []string{tarpitSrv.URL, err503Srv.URL})
	elapsed = time.Since(start)
	if repBlk.Status != "blocked" || repBlk.ReachableCount != 0 || repBlk.TotalCount != 2 {
		t.Fatalf("expected blocked 0/2, got %+v", repBlk)
	}
	if elapsed > 2*time.Second {
		t.Fatalf("expected bounded blocked probe < 2s, took %v", elapsed)
	}
}
