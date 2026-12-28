//go:build !windows

package helpers

import (
	"context"
	"os/exec"
	"syscall"
	"testing"
	"time"
)

func leave(cmd *exec.Cmd) { cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true} }

// Something a helper left behind may hold its output open; closing does not
// wait for that.
func TestClosingDoesNotWaitForWhatAHelperLeftBehind(t *testing.T) {
	h, use := begin(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	ended := make(chan struct{})
	go func() { defer close(ended); _, _ = use(ctx, "child_tool", "") }()
	soon(t, "closing", func() {
		time.Sleep(500 * time.Millisecond) // the helper is gone, its child is not
		_ = h.Close()
	})
	soon(t, "the call", func() { <-ended })
}
