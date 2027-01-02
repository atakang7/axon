//go:build windows

package proctree

import (
	"os/exec"
	"strconv"
)

func group(_ *exec.Cmd) {}

// Kill ends a running command and every program it started.
func Kill(cmd *exec.Cmd) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	pid := cmd.Process.Pid
	if pid > 0 {
		_ = exec.Command("taskkill", "/T", "/F", "/PID", strconv.Itoa(pid)).Run()
	}
	_ = cmd.Process.Kill()
}
