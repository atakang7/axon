//go:build !windows

package tools

import (
	"os"
	"testing"
)

// holdFile makes p unreadable until released.
func holdFile(t *testing.T, p string) (release func()) {
	t.Helper()
	if os.Geteuid() == 0 {
		t.Skip("root reads every file")
	}
	if err := os.Chmod(p, 0); err != nil {
		t.Fatal(err)
	}
	return func() { _ = os.Chmod(p, 0o600) }
}
