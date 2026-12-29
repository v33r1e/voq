package media

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"nostr_bbs/pkg/tor"
)

func TestCheckBlossomAvailability(t *testing.T) {
	origTimeout := BlossomProbeTimeout
	t.Cleanup(func() {
		BlossomProbeTimeout = origTimeout
		ResetBlossomHealthCache()
	})
	BlossomProbeTimeout = 300 * time.Millisecond
	ResetBlossomHealthCache()

	var sawBud11Auth atomic.Bool
	okSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.Header.Get("Authorization"), "Nostr ") &&
			r.Header.Get("X-SHA-256") != "" &&
			r.Header.Get("X-Content-Type") == "application/octet-stream" {
			sawBud11Auth.Store(true)
			w.WriteHeader(http.StatusOK)
			return
		}
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer okSrv.Close()

	reject401Srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer reject401Srv.Close()

	reject403Srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
	}))
	defer reject403Srv.Close()

	reject415Srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnsupportedMediaType)
	}))
	defer reject415Srv.Close()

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

	// 1. Authenticated ephemeral BUD-11 probe succeeds against server accepting anonymous uploads.
	repAll := CheckBlossomAvailability(context.Background(), &tor.TorManager{}, []string{okSrv.URL})
	if !sawBud11Auth.Load() {
		t.Fatal("expected CheckBlossomAvailability to send valid ephemeral BUD-11 Authorization + X-SHA-256 + X-Content-Type headers")
	}
	if repAll.Status != "reachable" || repAll.ReachableCount != 1 || repAll.TotalCount != 1 {
		t.Fatalf("expected reachable 1/1, got %+v", repAll)
	}

	// 2. Servers rejecting ephemeral BUD-11 auth with 401/403/415 MUST NOT be reported healthy!
	repRejected := CheckBlossomAvailability(context.Background(), &tor.TorManager{}, []string{reject401Srv.URL, reject403Srv.URL, reject415Srv.URL})
	if repRejected.Status != "blocked" || repRejected.ReachableCount != 0 || repRejected.TotalCount != 3 {
		t.Fatalf("expected blocked 0/3 for 401/403/415 rejecting servers, got %+v", repRejected)
	}

	// 3. Degraded (1 reachable, 1 tarpit) — must complete in bounded parallel time.
	start := time.Now()
	repDeg := CheckBlossomAvailability(context.Background(), &tor.TorManager{}, []string{okSrv.URL, tarpitSrv.URL})
	elapsed := time.Since(start)
	if repDeg.Status != "degraded" || repDeg.ReachableCount != 1 || repDeg.TotalCount != 2 {
		t.Fatalf("expected degraded 1/2, got %+v", repDeg)
	}
	if elapsed > 2*time.Second {
		t.Fatalf("expected bounded parallel probe < 2s, took %v", elapsed)
	}

	// 4. Server currently under active blossomHealthCache stall cooldown MUST NOT be reported healthy.
	RecordBlossomStall(okSrv.URL, "upload_stalled")
	repCooled := CheckBlossomAvailability(context.Background(), &tor.TorManager{}, []string{okSrv.URL})
	if repCooled.Status != "blocked" || repCooled.ReachableCount != 0 {
		t.Fatalf("expected stall-penalized server to report blocked 0/1, got %+v", repCooled)
	}
	if len(repCooled.Servers) != 1 || !strings.Contains(repCooled.Servers[0].Error, "cooldown") {
		t.Fatalf("expected cooldown reason in probe report, got %+v", repCooled.Servers)
	}

	// 5. Blocked (tarpit + 503)
	repBlk := CheckBlossomAvailability(context.Background(), &tor.TorManager{}, []string{tarpitSrv.URL, err503Srv.URL})
	if repBlk.Status != "blocked" || repBlk.ReachableCount != 0 || repBlk.TotalCount != 2 {
		t.Fatalf("expected blocked 0/2, got %+v", repBlk)
	}
}
