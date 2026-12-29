package media

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"testing"
	"time"
)

func TestStallWatchdog_HungReadAndWriteAbortWithErrTransferStalled(t *testing.T) {
	// 1. Hung TCP read aborts promptly with ErrTransferStalled.
	c1, c2 := net.Pipe()
	defer c2.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	wd := NewStallWatchdog(80*time.Millisecond, cancel, nil)
	wd.SetCloser(c1)
	defer wd.Stop()

	wrappedReader := wd.WrapReader(c1)
	start := time.Now()
	buf := make([]byte, 1024)
	_, err := wrappedReader.Read(buf)
	elapsed := time.Since(start)
	if !errors.Is(err, ErrTransferStalled) {
		t.Fatalf("expected ErrTransferStalled on hung read, got: %v", err)
	}
	if !wd.Tripped() || ctx.Err() == nil {
		t.Fatalf("expected watchdog tripped and ctx canceled")
	}
	if elapsed > 1*time.Second {
		t.Fatalf("hung read took too long to abort: %v", elapsed)
	}

	// 2. Hung TCP write aborts promptly with ErrTransferStalled.
	w1, w2 := net.Pipe()
	defer w2.Close()

	wCtx, wCancel := context.WithCancel(context.Background())
	defer wCancel()

	wdW := NewStallWatchdog(80*time.Millisecond, wCancel, nil)
	wdW.SetCloser(w1)
	defer wdW.Stop()

	wrappedWriter := wdW.WrapWriter(w1)
	start = time.Now()
	_, wErr := wrappedWriter.Write([]byte("blocked-write-no-reader"))
	elapsed = time.Since(start)
	if !errors.Is(wErr, ErrTransferStalled) {
		t.Fatalf("expected ErrTransferStalled on hung write, got: %v", wErr)
	}
	if !wdW.Tripped() || wCtx.Err() == nil {
		t.Fatalf("expected write watchdog tripped and ctx canceled")
	}
	if elapsed > 1*time.Second {
		t.Fatalf("hung write took too long to abort: %v", elapsed)
	}
}

func TestStallWatchdog_ActiveSlowStreamCompletesWithoutTripping(t *testing.T) {
	pr, pw := io.Pipe()
	payload := bytes.Repeat([]byte("ACTIVE-STREAM-CHUNK-"), 100)

	go func() {
		defer pw.Close()
		step := len(payload) / 6
		for off := 0; off < len(payload); off += step {
			end := off + step
			if end > len(payload) {
				end = len(payload)
			}
			_, _ = pw.Write(payload[off:end])
			time.Sleep(35 * time.Millisecond)
		}
	}()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// Watchdog timeout is 120ms, while total stream runs ~210ms across 6 ticks.
	wd := NewStallWatchdog(120*time.Millisecond, cancel, nil)
	wd.SetCloser(pr)
	defer wd.Stop()

	got, err := io.ReadAll(wd.WrapReader(pr))
	if err != nil {
		t.Fatalf("expected active stream to succeed without stall error, got: %v", err)
	}
	if wd.Tripped() || ctx.Err() != nil {
		t.Fatal("watchdog must not trip or cancel ctx during continuous progress")
	}
	if !bytes.Equal(got, payload) {
		t.Fatal("payload mismatch from active stream")
	}
}
