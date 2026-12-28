//go:build windows

package main

import (
	"runtime"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// testHUD is the real overlay, off the visible screen.
func testHUD(t testing.TB) *hudWindow {
	t.Helper()
	runtime.LockOSThread() // a window belongs to its thread
	w := newHUD(nil)
	if w.hwnd == 0 || len(w.bits) == 0 {
		t.Skip("no desktop here")
	}
	w.x = -32000
	old := hud
	hud = &hudState{}
	t.Cleanup(func() {
		hud = old
		w.trayRemove()
		if ok, _, err := user32.NewProc("DestroyWindow").Call(w.hwnd); ok == 0 {
			t.Errorf("the overlay's window stays: %v", err)
		}
		// Else the next test's window would still answer to this one.
		name, _ := windows.UTF16PtrFromString("AxonAxon VoiceHUD")
		if ok, _, err := user32.NewProc("UnregisterClassW").Call(uintptr(unsafe.Pointer(name)), 0); ok == 0 {
			t.Errorf("the overlay's window class stays: %v", err)
		}
		runtime.UnlockOSThread()
	})
	return w
}

// The overlay draws all day: a frame must give back all it takes from Windows,
// which ends a program's drawing at 10,000 objects.
func TestTheOverlayGivesBackWhatEachFrameTakes(t *testing.T) {
	w := testHUD(t)
	held := func() (n [2]uintptr) {
		for kind := range n { // drawing objects, then window objects
			n[kind], _, _ = user32.NewProc("GetGuiResources").Call(uintptr(windows.CurrentProcess()), uintptr(kind))
		}
		return n
	}
	w.push(1)
	before := held()
	for range 3000 {
		w.push(1)
	}
	if after := held(); after[0] > before[0]+10 || after[1] > before[1]+10 {
		t.Errorf("3000 frames: %v objects became %v", before, after)
	}
}

// Every state can be told apart from the resting one, without a word.
func TestTheOverlayShowsEachState(t *testing.T) {
	w := testHUD(t)
	draw := func(st int) (r, g, b int) {
		hud.set(st, time.Hour)
		if st == hudListen {
			hud.setMic(0.2, 0.4, [6]float64{0.5, 0.2, 0.4, 0.1, 0.3, 0.2})
		}
		w.cur = lookOf(st)
		w.last = time.Now().Add(-50 * time.Millisecond)
		w.frame()
		for i := 0; i < len(w.bits); i += 4 {
			b, g, r = b+int(w.bits[i]), g+int(w.bits[i+1]), r+int(w.bits[i+2])
		}
		return r, g, b
	}
	w.vis = 1
	_, rest, _ := draw(hudWork)
	if rest == 0 {
		t.Fatal("nothing is drawn")
	}
	for name, st := range map[string]int{"listen": hudListen, "think": hudThink, "speak": hudSpeak, "sent": hudSent} {
		if _, g, _ := draw(st); g <= rest {
			t.Errorf("%s is not brighter than working: %d, %d", name, g, rest)
		}
	}
	if r, g, _ := draw(hudError); r <= g {
		t.Errorf("an error is not red: %d red, %d green", r, g)
	}
}

func BenchmarkOverlayFrame(b *testing.B) {
	w := testHUD(b)
	hud.set(hudSpeak, time.Hour)
	for b.Loop() {
		w.frame()
	}
}

// At rest the overlay costs nothing, and the first sign of life wakes it.
func TestTheOverlaySleepsAtRestAndWakes(t *testing.T) {
	w := testHUD(t)
	settle := func() {
		for range 120 {
			w.last = time.Now().Add(-50 * time.Millisecond)
			w.frame()
		}
	}
	came := 0
	deliver := func() { // what the message loop does
		var msg [48]byte
		at := uintptr(unsafe.Pointer(&msg[0]))
		for {
			if got, _, _ := peekMsg.Call(at, w.hwnd, wmWakeHUD, wmWakeHUD, 1); got == 0 {
				return
			}
			came++
			dispatchMsg.Call(at)
		}
	}
	for name, wake := range map[string]func(){
		"talking":           func() { hud.set(hudListen, 0) },
		"an agent starting": func() { hud.setWorking(1) },
		"a passing error":   func() { hud.set(hudError, 10*time.Millisecond) },
	} {
		hud = &hudState{}
		settle()
		deliver()
		settle()
		if w.timerMS != 0 {
			t.Fatalf("before %s: awake at rest, every %d ms", name, w.timerMS)
		}
		came = 0
		wake()
		deliver()
		if w.timerMS != 16 {
			t.Errorf("%s did not wake it: %d ms, %d messages came, window %#x, wakes %#x", name, w.timerMS, came, w.hwnd, hudWakeHwnd.Load())
		}
	}
	hud.setWorking(1)
	hud.set(hudWork, 0)
	settle()
	if w.timerMS != 100 {
		t.Errorf("while agents work: every %d ms, want 100", w.timerMS)
	}
}
