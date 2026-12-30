//go:build windows

package voice

import (
	"runtime"
	"testing"
	"time"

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
		user32.NewProc("DestroyWindow").Call(w.hwnd)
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

func TestTheOverlaySleepsOnceIdleSettles(t *testing.T) {
	w := testHUD(t)
	hud.set(hudListen, 0)
	w.last = time.Now().Add(-16 * time.Millisecond)
	w.frame()
	if w.timerMS != 16 {
		t.Fatalf("active listen timerMS = %d, want 16", w.timerMS)
	}

	hud.set(hudIdle, 0)
	for range 120 {
		w.last = time.Now().Add(-50 * time.Millisecond)
		w.frame()
	}
	if w.timerMS != 0 {
		t.Fatalf("settled idle timerMS = %d, want 0 (timer killed at rest)", w.timerMS)
	}
}
