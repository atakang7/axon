//go:build !windows

package main

import (
	"errors"
	"syscall"
)

// pidAlive reports whether a process with this id is running on this machine.
func pidAlive(pid int) bool {
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}
