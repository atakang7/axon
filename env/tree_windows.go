package env

import (
	"os/exec"
	"strconv"
	"syscall"
)

// startTree starts cmd without a window of its own.
func startTree(cmd *exec.Cmd) error {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	return cmd.Start()
}

// endTree ends cmd and what it started. Windows has no way to ask a program
// without a window, so it always forces. Once cmd is gone Windows no longer
// knows what it started.
func endTree(cmd *exec.Cmd, _ bool) {
	if cmd.ProcessState != nil {
		return
	}
	kill := exec.Command("taskkill", "/T", "/F", "/PID", strconv.Itoa(cmd.Process.Pid))
	kill.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	if kill.Run() != nil {
		_ = cmd.Process.Kill()
	}
}
