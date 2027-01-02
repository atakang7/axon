//go:build windows

package pchelper

import "testing"

// Go allows about 2000 callbacks in a program's life and then crashes it.
func TestWindowsCanBeListedAllDay(t *testing.T) {
	d := &winDesktop{}
	for range 2500 {
		if _, err := d.ListWindows(); err != nil {
			t.Fatal(err)
		}
	}
}
