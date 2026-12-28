package tools

import (
	"testing"

	"golang.org/x/sys/windows"
)

// holdFile opens p sharing it with nobody, as a scan or a backup does.
func holdFile(t *testing.T, p string) (release func()) {
	t.Helper()
	name, err := windows.UTF16PtrFromString(p)
	if err != nil {
		t.Fatal(err)
	}
	h, err := windows.CreateFile(name, windows.GENERIC_READ, 0, nil, windows.OPEN_EXISTING, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	return func() { _ = windows.CloseHandle(h) }
}
