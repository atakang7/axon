//go:build windows

package proctree

import (
	"os/exec"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

func group(_ *exec.Cmd) {}

// Kill ends a running command and every program it started. Each one is ended
// before its children are looked for, so none can start another unseen, and
// when Kill returns they have let go of their files.
func Kill(cmd *exec.Cmd) {
	if cmd == nil || cmd.Process == nil || cmd.Process.Pid <= 0 {
		return
	}
	began := map[uint32]int64{} // the ended ones, by when they started
	var ended []windows.Handle
	end := func(pid uint32, after int64) bool {
		h, err := windows.OpenProcess(windows.PROCESS_TERMINATE|windows.PROCESS_QUERY_LIMITED_INFORMATION|windows.SYNCHRONIZE, false, pid)
		if err != nil {
			return false
		}
		var born, exit, kernel, user windows.Filetime
		// Older than its parent: the parent's number was someone else's before.
		if windows.GetProcessTimes(h, &born, &exit, &kernel, &user) != nil || born.Nanoseconds() < after {
			_ = windows.CloseHandle(h)
			return false
		}
		_ = windows.TerminateProcess(h, 1)
		began[pid] = born.Nanoseconds()
		ended = append(ended, h) // held open, so the number stays theirs
		return true
	}
	if !end(uint32(cmd.Process.Pid), 0) {
		_ = cmd.Process.Kill()
		return
	}
	for more := true; more; {
		more = false
		for pid, parent := range parents() {
			after, ours := began[parent]
			if _, done := began[pid]; ours && !done && end(pid, after) {
				more = true
			}
		}
	}
	until := time.Now().Add(leftBehind)
	for _, h := range ended {
		_, _ = windows.WaitForSingleObject(h, uint32(max(0, time.Until(until).Milliseconds())))
		_ = windows.CloseHandle(h)
	}
}

// parents maps every process to the one that started it.
func parents() map[uint32]uint32 {
	all := map[uint32]uint32{}
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return all
	}
	defer func() { _ = windows.CloseHandle(snap) }()
	var p windows.ProcessEntry32
	p.Size = uint32(unsafe.Sizeof(p))
	for err = windows.Process32First(snap, &p); err == nil; err = windows.Process32Next(snap, &p) {
		all[p.ProcessID] = p.ParentProcessID
	}
	return all
}
