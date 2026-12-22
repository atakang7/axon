//go:build !windows

package main

import (
	"os/exec"
	"strconv"
	"syscall"
)

// endTree ends a program and everything it started.
func endTree(pid int) {
	kids, _ := exec.Command("/usr/bin/pgrep", "-P", strconv.Itoa(pid)).Output()
	_ = syscall.Kill(pid, syscall.SIGKILL) // first, or it would start another
	for start, i := 0, 0; i < len(kids); i++ {
		if kids[i] == '\n' {
			if kid, err := strconv.Atoi(string(kids[start:i])); err == nil {
				endTree(kid)
			}
			start = i + 1
		}
	}
}
