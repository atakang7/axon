//go:build unix

package serve

import (
	"os/signal"
	"syscall"
)

// outliveWindow keeps a job going when its window is gone: writing to the
// closed pipe is then an error like any other, not the end of the process.
func outliveWindow() { signal.Ignore(syscall.SIGPIPE) }
