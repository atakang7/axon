package undo

import (
	"sync"
	"syscall"
	"testing"
)

// unreadable keeps a file from being read, as a program that has it open for
// itself does, until the returned func is called.
func unreadable(t *testing.T, path string) func() {
	t.Helper()
	p, _ := syscall.UTF16PtrFromString(path)
	h, err := syscall.CreateFile(p, syscall.GENERIC_READ, 0, nil, syscall.OPEN_EXISTING, syscall.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		t.Fatal(err)
	}
	free := sync.OnceFunc(func() { _ = syscall.CloseHandle(h) })
	t.Cleanup(free)
	return free
}
