package tailscale

import (
	"os/exec"
	"syscall"
)

// hideWindow keeps a daemon without a console from flashing one.
func hideWindow(cmd *exec.Cmd) { cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true} }
