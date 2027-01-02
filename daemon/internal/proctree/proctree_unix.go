//go:build !windows

package proctree

import (
	"os/exec"
	"syscall"
	"time"
)

func group(cmd *exec.Cmd) {
	if cmd == nil {
		return
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

// Kill ends a running command and every program it started.
func Kill(cmd *exec.Cmd) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	pid := cmd.Process.Pid
	if pid > 0 {
		_ = syscall.Kill(-pid, syscall.SIGTERM)
		time.AfterFunc(250*time.Millisecond, func() {
			_ = syscall.Kill(-pid, syscall.SIGKILL)
		})
	}
	_ = cmd.Process.Kill()
}
