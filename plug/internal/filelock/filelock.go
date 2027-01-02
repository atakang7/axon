// Package filelock is a lock between processes that the system frees when its
// holder dies.
package filelock

import (
	"context"
	"os"
	"time"
)

// Lock waits for the lock file at path until ctx ends.
func Lock(ctx context.Context, path string) (unlock func(), err error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	for {
		if tryLock(f) == nil {
			return func() { _ = f.Close() }, nil // closing frees it
		}
		select {
		case <-ctx.Done():
			_ = f.Close()
			return nil, ctx.Err()
		case <-time.After(20 * time.Millisecond):
		}
	}
}
