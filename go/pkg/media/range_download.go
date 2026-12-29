package media

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"nostr_bbs/pkg/tor"
)

var (
	// Sub12KBRangeSliceBytes is the per-request byte slice size (11 KiB) chosen to keep each
	// fresh TCP connection safely below ~16 KiB per-flow DPI cutoffs (including TLS + HTTP overhead).
	Sub12KBRangeSliceBytes int64 = 11 * 1024
	// Sub12KBRangeWorkers is the number of concurrent fresh-TCP Range workers (4-6).
	Sub12KBRangeWorkers = 5
	// Sub12KBRangeSliceTimeout bounds each individual 11 KiB Range slice request.
	Sub12KBRangeSliceTimeout = 8 * time.Second
)

// canUseSub12KBRangeFallback returns true ONLY in normal direct mode.
// Strictly disabled in secret mode and whenever Tor routing is active.
func canUseSub12KBRangeFallback(torMgr *tor.TorManager) bool {
	if torMgr != nil && (torMgr.IsStrictTorOnly() || torMgr.IsActive()) {
		return false
	}
	return true
}

// buildRangeHTTPClient clones baseClient's transport (preserving TorManager SSRF public-IP
// DialContext and CheckRedirect guards) with fresh TCP connections per request (DisableKeepAlives)
// and a TLS client session cache for fast TLS 1.3 session resumption across Range slices.
// Fails closed if baseClient or its *http.Transport is missing so SSRF/Tor guards are never bypassed.
func buildRangeHTTPClient(baseClient *http.Client, sliceTimeout time.Duration) (*http.Client, error) {
	if sliceTimeout <= 0 {
		sliceTimeout = Sub12KBRangeSliceTimeout
	}
	if baseClient == nil {
		return nil, errors.New("range download requires a non-nil base HTTP client")
	}
	origTr, ok := baseClient.Transport.(*http.Transport)
	if !ok || origTr == nil {
		return nil, errors.New("range download requires a base client backed by *http.Transport")
	}
	tr := origTr.Clone()
	tr.DisableKeepAlives = true
	tr.ForceAttemptHTTP2 = false
	tr.MaxIdleConns = 0
	tr.MaxIdleConnsPerHost = -1
	tr.ResponseHeaderTimeout = sliceTimeout

	var tlsCfg *tls.Config
	if tr.TLSClientConfig != nil {
		tlsCfg = tr.TLSClientConfig.Clone()
	} else {
		tlsCfg = &tls.Config{}
	}
	if tlsCfg.MinVersion < tls.VersionTLS12 {
		tlsCfg.MinVersion = tls.VersionTLS12
	}
	tlsCfg.ClientSessionCache = tls.NewLRUClientSessionCache(64)
	tr.TLSClientConfig = tlsCfg

	out := &http.Client{
		Transport:     tr,
		CheckRedirect: baseClient.CheckRedirect,
	}
	return out, nil
}

// parseContentRange parses an RFC 9110 Content-Range header of the form "bytes start-end/total".
func parseContentRange(hdr string) (start, end, total int64, ok bool) {
	hdr = strings.TrimSpace(hdr)
	if !strings.HasPrefix(strings.ToLower(hdr), "bytes ") {
		return 0, 0, 0, false
	}
	rest := strings.TrimSpace(hdr[6:])
	slash := strings.IndexByte(rest, '/')
	if slash <= 0 || slash >= len(rest)-1 {
		return 0, 0, 0, false
	}
	rangePart := strings.TrimSpace(rest[:slash])
	totalPart := strings.TrimSpace(rest[slash+1:])
	if totalPart == "*" {
		return 0, 0, 0, false
	}
	dash := strings.IndexByte(rangePart, '-')
	if dash <= 0 || dash >= len(rangePart)-1 {
		return 0, 0, 0, false
	}
	s, err1 := strconv.ParseInt(strings.TrimSpace(rangePart[:dash]), 10, 64)
	e, err2 := strconv.ParseInt(strings.TrimSpace(rangePart[dash+1:]), 10, 64)
	tot, err3 := strconv.ParseInt(totalPart, 10, 64)
	if err1 != nil || err2 != nil || err3 != nil || s < 0 || e < s || tot <= 0 || e >= tot {
		return 0, 0, 0, false
	}
	return s, e, tot, true
}

func shouldAttemptRangeFallback(err error, stalled bool) bool {
	if stalled || errors.Is(err, ErrTransferStalled) {
		return true
	}
	if err == nil {
		return false
	}
	if errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	low := strings.ToLower(err.Error())
	return strings.Contains(low, "timeout") ||
		strings.Contains(low, "connection reset") ||
		strings.Contains(low, "unexpected eof") ||
		strings.Contains(low, "broken pipe") ||
		strings.Contains(low, "stalled")
}

// downloadBlobViaSub12KBRange fetches a Blossom blob in <=11 KiB HTTP Range slices over fresh
// TCP connections (with TLS session resumption) and writes them directly into destFile via WriteAt.
// Returns wrapped ErrBlossomBlocked if the server does not support HTTP 206 Partial Content Range requests.
func downloadBlobViaSub12KBRange(
	ctx context.Context,
	baseClient *http.Client,
	downloadURL string,
	destFile *os.File,
	effectiveSpoolLimit int64,
	hardSpoolCeiling int64,
	defaultLimit int64,
	confirmLarge bool,
	onProgress func(downloaded, total int64),
) (int64, error) {
	sliceSize := Sub12KBRangeSliceBytes
	if sliceSize <= 0 || sliceSize > 12*1024 {
		sliceSize = 11 * 1024
	}
	workers := Sub12KBRangeWorkers
	if workers < 1 {
		workers = 4
	}
	if workers > 6 {
		workers = 6
	}
	sliceTimeout := Sub12KBRangeSliceTimeout
	if sliceTimeout <= 0 {
		sliceTimeout = 8 * time.Second
	}

	rangeClient, err := buildRangeHTTPClient(baseClient, sliceTimeout)
	if err != nil {
		return 0, err
	}
	defer rangeClient.CloseIdleConnections()

	fetchSlice := func(parentCtx context.Context, start, end, expectedTotal int64) ([]byte, int64, int64, error) {
		var lastErr error
		for attempt := 0; attempt < 3; attempt++ {
			if parentCtx.Err() != nil {
				return nil, 0, 0, parentCtx.Err()
			}
			reqCtx, reqCancel := context.WithTimeout(parentCtx, sliceTimeout)
			wd := NewStallWatchdog(sliceTimeout, reqCancel, nil)

			req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, downloadURL, nil)
			if err != nil {
				wd.Stop()
				reqCancel()
				return nil, 0, 0, err
			}
			req.Close = true
			req.Header.Set("Connection", "close")
			req.Header.Set("User-Agent", "NostrBBS/2.0 (Anonymous; Tor)")
			req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", start, end))

			resp, err := rangeClient.Do(req)
			if err != nil {
				wd.Stop()
				reqCancel()
				if parentCtx.Err() != nil {
					return nil, 0, 0, parentCtx.Err()
				}
				lastErr = err
				continue
			}

			if resp.StatusCode != http.StatusPartialContent {
				code := resp.StatusCode
				resp.Body.Close()
				wd.Stop()
				reqCancel()
				// Server returned 200 OK (ignored Range) or 4xx/5xx -> Range is unsupported; fail promptly.
				return nil, 0, 0, fmt.Errorf("%w: server does not support Range requests (HTTP %d)", ErrBlossomBlocked, code)
			}

			crStart, crEnd, crTotal, ok := parseContentRange(resp.Header.Get("Content-Range"))
			if !ok || crStart != start || crEnd > end || (expectedTotal > 0 && (crTotal != expectedTotal || crEnd != end)) {
				resp.Body.Close()
				wd.Stop()
				reqCancel()
				return nil, 0, 0, fmt.Errorf("%w: invalid Content-Range header %q", ErrBlossomBlocked, resp.Header.Get("Content-Range"))
			}

			expectedLen := crEnd - crStart + 1
			wd.SetCloser(resp.Body)
			wd.Reset()
			data, rErr := io.ReadAll(io.LimitReader(wd.WrapReader(resp.Body), expectedLen+1))
			resp.Body.Close()
			tripped := wd.Tripped()
			wd.Stop()
			reqCancel()

			if rErr != nil || tripped || int64(len(data)) != expectedLen {
				if parentCtx.Err() != nil {
					return nil, 0, 0, parentCtx.Err()
				}
				if rErr != nil {
					lastErr = rErr
				} else if tripped {
					lastErr = ErrTransferStalled
				} else {
					lastErr = fmt.Errorf("short range slice read: got %d, want %d", len(data), expectedLen)
				}
				continue
			}
			return data, crEnd, crTotal, nil
		}
		if parentCtx.Err() != nil {
			return nil, 0, 0, parentCtx.Err()
		}
		if lastErr == nil {
			lastErr = ErrTransferStalled
		}
		return nil, 0, 0, fmt.Errorf("%w: range slice %d-%d failed: %v", ErrBlossomBlocked, start, end, lastErr)
	}

	reportProgress := makeMonotonicProgress(onProgress)

	// Step 1: Probe & download first <=11 KiB slice to confirm 206 Partial Content and total blob length.
	firstData, firstEnd, totalSize, err := fetchSlice(ctx, 0, sliceSize-1, 0)
	if err != nil {
		return 0, err
	}
	if totalSize > hardSpoolCeiling {
		return 0, fmt.Errorf("%w: response length %d exceeds %d bytes", ErrMediaExceedsAbsoluteLimit, totalSize, hardSpoolCeiling)
	}
	if !confirmLarge && totalSize > effectiveSpoolLimit {
		return 0, &MediaSizeConfirmationError{DeclaredSize: totalSize, DefaultLimit: defaultLimit}
	}

	if err := destFile.Truncate(0); err != nil {
		return 0, fmt.Errorf("failed to reset spool file for range download: %w", err)
	}
	if _, err := destFile.WriteAt(firstData, 0); err != nil {
		return 0, fmt.Errorf("failed to write initial range slice: %w", err)
	}

	var downloaded atomic.Int64
	downloaded.Store(int64(len(firstData)))
	if reportProgress != nil {
		reportProgress(downloaded.Load(), totalSize)
	}

	if firstEnd+1 >= totalSize {
		return totalSize, nil
	}

	// Step 2: Download remaining <=11 KiB slices concurrently using a lock-free atomic offset cursor
	// (avoids allocating ~190k slice job structs upfront for multi-GiB files).
	remainingBytes := totalSize - (firstEnd + 1)
	remainingSlices := (remainingBytes + sliceSize - 1) / sliceSize
	var nextOffset atomic.Int64
	nextOffset.Store(firstEnd + 1)

	workCtx, workCancel := context.WithCancel(ctx)
	defer workCancel()

	var firstErrMu sync.Mutex
	var firstErr error
	setErr := func(e error) {
		firstErrMu.Lock()
		if firstErr == nil {
			firstErr = e
			workCancel()
		}
		firstErrMu.Unlock()
	}

	workerCount := workers
	if remainingSlices < int64(workerCount) {
		workerCount = int(remainingSlices)
	}
	var wg sync.WaitGroup
	for i := 0; i < workerCount; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				if workCtx.Err() != nil {
					return
				}
				start := nextOffset.Add(sliceSize) - sliceSize
				if start >= totalSize {
					return
				}
				end := start + sliceSize - 1
				if end >= totalSize {
					end = totalSize - 1
				}
				data, _, _, sErr := fetchSlice(workCtx, start, end, totalSize)
				if sErr != nil {
					setErr(sErr)
					return
				}
				if _, wErr := destFile.WriteAt(data, start); wErr != nil {
					setErr(fmt.Errorf("failed to write range slice at offset %d: %w", start, wErr))
					return
				}
				done := downloaded.Add(int64(len(data)))
				if reportProgress != nil {
					reportProgress(done, totalSize)
				}
			}
		}()
	}
	wg.Wait()

	if firstErr != nil {
		return 0, firstErr
	}
	if ctx.Err() != nil {
		return 0, ctx.Err()
	}
	if downloaded.Load() != totalSize {
		return 0, fmt.Errorf("%w: incomplete range assembly (%d/%d bytes)", ErrBlossomBlocked, downloaded.Load(), totalSize)
	}
	return totalSize, nil
}
