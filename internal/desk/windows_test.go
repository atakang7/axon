//go:build windows

package desk

import (
	"image/png"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"testing"

	"golang.org/x/sys/windows"
)

// Go allows about 2000 callbacks in a program's life and then crashes it.
func TestWindowsCanBeListedAllDay(t *testing.T) {
	d := &winDesktop{}
	for range 2500 {
		if _, err := d.ListWindows(); err != nil {
			t.Fatal(err)
		}
	}
}

// Every picture of the screen gives back what it took from Windows, also when
// Go moves the work between threads, and shows the whole screen.
func TestRealDesktopPicturesLeakNothing(t *testing.T) {
	if os.Getenv("AXON_REAL_DESKTOP") == "" {
		t.Skip("set AXON_REAL_DESKTOP=1 to drive this machine's desktop")
	}
	held := func() int {
		n, _, _ := u32.NewProc("GetGuiResources").Call(uintptr(windows.CurrentProcess()), 0)
		return int(n)
	}
	d, dir := &winDesktop{}, t.TempDir()
	shoot := func(i int) string {
		p, err := d.CaptureScreenPNG(filepath.Join(dir, strconv.Itoa(i)+".png"))
		if err != nil {
			t.Error(err)
		}
		return p
	}
	first := shoot(0)
	before := held()
	var all sync.WaitGroup
	for i := 1; i <= 24; i++ {
		all.Go(func() { shoot(i) })
		if i%4 == 0 {
			all.Wait()
		}
	}
	if after := held(); after > before+4 {
		t.Errorf("Windows handles went from %d to %d", before, after)
	}

	const realWidth, realHeight = 118, 117
	dc, _, _ := procGetDC.Call(0)
	caps := g32.NewProc("GetDeviceCaps")
	w, _, _ := caps.Call(dc, realWidth)
	h, _, _ := caps.Call(dc, realHeight)
	f, err := os.Open(first)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if c, err := png.DecodeConfig(f); err != nil || c.Width != int(w) || c.Height != int(h) {
		t.Errorf("the picture is %dx%d of a %dx%d screen, %v", c.Width, c.Height, w, h, err)
	}
}
