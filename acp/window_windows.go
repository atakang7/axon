package acp

import (
	"os/exec"
	"syscall"
)

// noWindow keeps a console program started by one without a console from
// opening a window of its own.
func noWindow(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000} // CREATE_NO_WINDOW
}
