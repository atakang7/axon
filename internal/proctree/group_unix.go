//go:build !windows

package proctree

import (
	"os/exec"
	"syscall"
)

// A Group is a command and everything it started.
type Group struct{ pid int }

// Start starts a command as a group of its own.
func Start(cmd *exec.Cmd) (*Group, error) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	return &Group{pid: cmd.Process.Pid}, nil
}

// Terminate ends the whole group, at once when forced.
func (g *Group) Terminate(force bool) error {
	signal := syscall.SIGTERM
	if force {
		signal = syscall.SIGKILL
	}
	return syscall.Kill(-g.pid, signal)
}

// Close lets go of a group that has ended.
func (g *Group) Close() {}
