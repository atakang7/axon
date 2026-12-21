//go:build !windows

package runner

import (
	"os/exec"
	"syscall"
	"time"
)

func configureCmdGroup(cmd *exec.Cmd) {
	if cmd == nil {
		return
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

func killCmdTree(cmd *exec.Cmd) {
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
