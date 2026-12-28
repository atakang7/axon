//go:build !windows

package atomicfile

import (
	"errors"
	"os"
	"syscall"
)

// Lock waits until no other process has f, and takes it.
func Lock(f *os.File) error {
	for {
		if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); !errors.Is(err, syscall.EINTR) {
			return err
		}
	}
}

// Unlock lets the next one have f; closing f does too.
func Unlock(f *os.File) { _ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN) }
