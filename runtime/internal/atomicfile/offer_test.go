package atomicfile

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func TestAnUnreadMessageIsNeverReplaced(t *testing.T) {
	path := filepath.Join(t.TempDir(), "in.json")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	var writers sync.WaitGroup
	for i := range 10 {
		writers.Go(func() {
			if err := Offer(ctx, path, []byte(fmt.Sprint(i)), 0o600); err != nil {
				t.Error(err)
			}
		})
	}
	got := map[string]bool{}
	for len(got) < 10 && ctx.Err() == nil {
		if b, err := os.ReadFile(path); err == nil && os.Remove(path) == nil {
			got[string(b)] = true
		}
	}
	writers.Wait()
	if len(got) != 10 {
		t.Fatalf("only %v arrived", got)
	}

	if err := Offer(ctx, path, []byte("first"), 0o600); err != nil {
		t.Fatal(err)
	}
	short, stop := context.WithTimeout(ctx, 30*time.Millisecond)
	defer stop()
	if err := Offer(short, path, []byte("second"), 0o600); !errors.Is(err, ErrWaiting) {
		t.Fatalf("err = %v", err)
	}
	if b, _ := os.ReadFile(path); string(b) != "first" {
		t.Fatalf("the waiting message became %q", b)
	}
}
