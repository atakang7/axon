// Package proctree runs commands that end when they are told to, together with
// every program they started.
package proctree

import (
	"context"
	"os/exec"
	"time"
)

// leftBehind is how long the output of an ended command may stay open. A
// program it left running holds it, and must not hold the caller.
const leftBehind = time.Second

// Command is exec.CommandContext, except that the end of ctx also ends what the
// command started, and that waiting for it never hangs. When the command ended
// well but left a program running, Wait reports exec.ErrWaitDelay.
func Command(ctx context.Context, name string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.WaitDelay = leftBehind
	cmd.Cancel = func() error { Kill(cmd); return nil }
	group(cmd)
	return cmd
}
