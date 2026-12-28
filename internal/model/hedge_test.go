package model

import (
	"context"
	"io"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// A first request that only sends keep-alives loses to a second one that
// answers; the slow one is cancelled.
func TestHedgedTakesFirstToken(t *testing.T) {
	var n atomic.Int32
	var slowCancelled atomic.Bool
	open := func(ctx context.Context) (io.ReadCloser, error) {
		pr, pw := io.Pipe()
		i := n.Add(1)
		go func() {
			if i == 1 {
				pw.Write([]byte(": PROCESSING\n\n"))
				<-ctx.Done()
				slowCancelled.Store(true)
				pw.CloseWithError(ctx.Err())
				return
			}
			pw.Write([]byte(`data: {"choices":[{"delta":{"role":"assistant","content":""}}]}` + "\n"))
			pw.Write([]byte(`data: {"choices":[{"delta":{"content":"hi"}}]}` + "\n"))
			pw.Write([]byte("data: [DONE]\n"))
			pw.Close()
		}()
		return pr, nil
	}
	start := time.Now()
	a := hedged(context.Background(), 50*time.Millisecond, open)
	if a.err != nil {
		t.Fatal(a.err)
	}
	defer a.cancel()
	b, _ := io.ReadAll(a.r)
	if !strings.Contains(string(b), `"content":"hi"`) || strings.Contains(string(b), "PROCESSING") {
		t.Fatalf("wrong stream: %q", b)
	}
	if time.Since(start) > time.Second {
		t.Fatal("hedge did not fire")
	}
	time.Sleep(50 * time.Millisecond)
	if !slowCancelled.Load() {
		t.Fatal("slow request not cancelled")
	}
}

// A fast request is never duplicated.
func TestHedgedNoDuplicateWhenFast(t *testing.T) {
	var n atomic.Int32
	open := func(ctx context.Context) (io.ReadCloser, error) {
		n.Add(1)
		return io.NopCloser(strings.NewReader(`data: {"choices":[{"delta":{"content":"x"}}]}` + "\ndata: [DONE]\n")), nil
	}
	a := hedged(context.Background(), 200*time.Millisecond, open)
	if a.err != nil {
		t.Fatal(a.err)
	}
	a.cancel()
	time.Sleep(250 * time.Millisecond)
	if n.Load() != 1 {
		t.Fatalf("requests = %d", n.Load())
	}
}
