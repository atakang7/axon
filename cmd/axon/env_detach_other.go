//go:build !windows

package main

import (
	"os/exec"
	"syscall"
)

// detach gives the program its own session, so closing the terminal that
// started it does not take it along.
func detach(cmd *exec.Cmd) { cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true} }

func detachNoBreakaway(cmd *exec.Cmd) { detach(cmd) }
