package atomicfile

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"time"
)

// ErrWaiting means the file offered before was not taken yet.
var ErrWaiting = errors.New("the last message has not been read yet")

// Offer puts data at path for one reader that removes the file once read. It
// never replaces a file still waiting there: it waits for the reader until ctx
// ends, and then says ErrWaiting.
func Offer(ctx context.Context, path string, data []byte, perm fs.FileMode) error {
	tmp, err := writeTemp(path, data, perm)
	if err != nil {
		return err
	}
	defer os.Remove(tmp)
	for {
		// A link appears whole or not at all, and fails if path exists.
		if err = os.Link(tmp, path); err == nil {
			return nil
		}
		if !errors.Is(err, fs.ErrExist) {
			// Some disks (exFAT, Android) have no links: move it if path is free.
			if _, serr := os.Lstat(path); errors.Is(serr, fs.ErrNotExist) {
				return os.Rename(tmp, path)
			}
		}
		select {
		case <-ctx.Done():
			return ErrWaiting
		case <-time.After(20 * time.Millisecond):
		}
	}
}
