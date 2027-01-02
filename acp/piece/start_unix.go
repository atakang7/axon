//go:build !windows

package piece

import (
	"os/exec"
	"syscall"
)

func hide(*exec.Cmd) {}

// detach lets cmd outlive this program and its terminal.
func detach(cmd *exec.Cmd) { cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true} }

func detachInJob(cmd *exec.Cmd) { detach(cmd) }
