package piece

import (
	"os/exec"
	"syscall"
)

const (
	noWindow     = 0x08000000
	newGroup     = 0x00000200
	breakFromJob = 0x01000000
)

// hide keeps a console window from flashing up.
func hide(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: noWindow}
}

// detach lets cmd outlive this program: a terminal that closes its job must not
// take it along.
func detach(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: noWindow | newGroup | breakFromJob}
}

// detachInJob is for a job that forbids breaking away.
func detachInJob(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: noWindow | newGroup}
}

// Alive reports whether a program with this process id runs on this machine.
func Alive(pid int) bool {
	const mayAsk, stillRuns = 0x1000, 259
	h, err := syscall.OpenProcess(mayAsk, false, uint32(pid))
	if err != nil {
		return false
	}
	defer syscall.CloseHandle(h)
	var code uint32
	return syscall.GetExitCodeProcess(h, &code) != nil || code == stillRuns
}
