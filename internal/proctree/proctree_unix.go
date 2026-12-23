//go:build !windows

package proctree

import (
	"errors"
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
			finish(pid)
		})
	}
	_ = cmd.Process.Kill()
}

// end ends the group pid leads, and returns once it is gone.
func end(pid int) bool {
	_ = syscall.Kill(-pid, syscall.SIGTERM)
	for until := time.Now().Add(leftBehind); time.Now().Before(until); time.Sleep(20 * time.Millisecond) {
		if errors.Is(syscall.Kill(-pid, 0), syscall.ESRCH) {
			return true
		}
	}
	return finish(pid)
}

// finish kills the group pid leads until nobody is left in it: a program that
// is only just being started can miss a signal. It says if anyone was there.
func finish(pid int) bool {
	there := false
	for until := time.Now().Add(leftBehind); time.Now().Before(until); time.Sleep(20 * time.Millisecond) {
		if syscall.Kill(-pid, syscall.SIGKILL) != nil {
			break
		}
		there = true
	}
	return there
}
