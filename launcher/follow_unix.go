//go:build !windows

package launcher

import (
	"os"
	"os/exec"
	"syscall"
)

// follow becomes the program at exe: the same process, so whoever started this
// one holds the right one.
func follow(exe string, args []string) error {
	return syscall.Exec(exe, append([]string{exe}, args...), os.Environ())
}

// askToEnd asks a program to end by itself.
func askToEnd(cmd *exec.Cmd) error { return cmd.Process.Signal(os.Interrupt) }
