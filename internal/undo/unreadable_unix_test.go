//go:build !windows

package undo

import (
	"os"
	"testing"
)

// unreadable keeps a file from being read until the returned func is called.
func unreadable(t *testing.T, path string) func() {
	t.Helper()
	if os.Geteuid() == 0 {
		t.Skip("root reads everything")
	}
	if err := os.Chmod(path, 0); err != nil {
		t.Fatal(err)
	}
	return func() { _ = os.Chmod(path, 0o644) }
}
