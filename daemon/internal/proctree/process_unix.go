//go:build !windows

package proctree

import (
	"errors"
	"os/exec"
	"syscall"
)

// Detach gives the program its own session, so closing the terminal that
// started it does not take it along.
func Detach(cmd *exec.Cmd) { cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true} }

// DetachNoBreakaway is identical to Detach on Unix platforms.
func DetachNoBreakaway(cmd *exec.Cmd) { Detach(cmd) }

// PIDAlive reports whether a process with this id is running on this machine.
func PIDAlive(pid int) bool {
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}
