//go:build !windows

package piece

import (
	"errors"
	"os/exec"
	"syscall"
)

func hide(*exec.Cmd) {}

// detach lets cmd outlive this program and its terminal.
func detach(cmd *exec.Cmd) { cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true} }

func detachInJob(cmd *exec.Cmd) { detach(cmd) }

// Alive reports whether a program with this process id runs on this machine.
func Alive(pid int) bool {
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}
