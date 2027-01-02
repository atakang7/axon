//go:build !windows

package proctree

import (
	"os/exec"
	"syscall"
)

// Group owns a started command and its process group.
type Group struct{ pid int }

// StartManaged starts cmd in its own process group so Terminate can end the
// command and every child process it spawned.
func StartManaged(cmd *exec.Cmd) (*Group, error) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	return &Group{pid: cmd.Process.Pid}, nil
}

// Terminate sends SIGTERM (or SIGKILL when force is true) to the process group.
func (g *Group) Terminate(force bool) error {
	signal := syscall.SIGTERM
	if force {
		signal = syscall.SIGKILL
	}
	return syscall.Kill(-g.pid, signal)
}

// Close releases any OS resources held for the process group.
func (g *Group) Close() {}
