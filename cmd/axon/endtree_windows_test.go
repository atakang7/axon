package main

import (
	"os/exec"
	"strconv"
)

// endTree ends a program and everything it started.
func endTree(pid int) {
	_ = exec.Command(`C:\Windows\System32\taskkill.exe`, "/T", "/F", "/PID", strconv.Itoa(pid)).Run()
}
