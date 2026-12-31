package filelock

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

func TestOneHolderAtATime(t *testing.T) {
	path := filepath.Join(t.TempDir(), "lock")
	unlock, err := Lock(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if _, err := Lock(ctx, path); err == nil {
		t.Fatal("two holders at once")
	}
	unlock()
	unlock, err = Lock(context.Background(), path)
	if err != nil {
		t.Fatalf("the lock was not given back: %v", err)
	}
	unlock()
}
