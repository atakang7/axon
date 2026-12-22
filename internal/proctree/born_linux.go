package proctree

import (
	"bytes"
	"fmt"
	"os"
)

// born tells a process from a later one with the same number: the boot, and
// the tick of it the process started at.
func born(pid int) string {
	stat, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	boot, _ := os.ReadFile("/proc/sys/kernel/random/boot_id")
	if err != nil {
		return ""
	}
	// The name, in brackets, may hold anything.
	f := bytes.Fields(stat[bytes.LastIndexByte(stat, ')')+1:])
	if len(f) < 20 || f[0][0] == 'Z' {
		return ""
	}
	return string(bytes.TrimSpace(boot)) + " " + string(f[19])
}
