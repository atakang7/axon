//go:build windows

package runner

import (
	"os/exec"
	"strconv"
)

func configureCmdGroup(_ *exec.Cmd) {}

func killCmdTree(cmd *exec.Cmd) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	pid := cmd.Process.Pid
	if pid > 0 {
		_ = exec.Command("taskkill", "/T", "/F", "/PID", strconv.Itoa(pid)).Run()
	}
	_ = cmd.Process.Kill()
}
