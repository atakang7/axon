package pchelper

import (
	"testing"
	"time"
)

func TestReadingWhatTheSystemsPrint(t *testing.T) {
	list := parseWmctrl("0x03000007  0 4242   box  Notes  -  two spaces\n0x03a00001 -1 0      box Desktop\nbroken line\n", 0x03000007)
	if len(list) != 2 || list[0].Title != "Notes  -  two spaces" || list[0].PID != 4242 || !list[0].Active || list[1].Active || list[1].Title != "Desktop" {
		t.Fatalf("wmctrl: %+v", list)
	}
	if w, err := findWindow(list, " NOTES "); err != nil || w.PID != 4242 {
		t.Fatalf("find: %+v %v", w, err)
	}
	if _, err := findWindow(list, ""); err == nil {
		t.Fatal("an empty title matched a window")
	}
	if n, err := parsePercent("Volume: front-left: 26214 /  40% / -23.88 dB,   front-right: 26214 /  40%"); err != nil || n != 40 {
		t.Fatalf("pactl volume: %d %v", n, err)
	}
	if st, err := parseMacVolume("56,true\n"); err != nil || st.VolumePercent != 56 || !st.Muted {
		t.Fatalf("mac volume: %+v %v", st, err)
	}
	if _, err := parseMacVolume("missing value,missing value"); err == nil {
		t.Fatal("a device without volume reported one")
	}
	if d, err := parseHIDIdle(`  "HIDIdleTime" = 2500000000`); err != nil || d != 2500*time.Millisecond {
		t.Fatalf("idle: %v %v", d, err)
	}
	if l, err := parseMacWindows(`[{"handle":1,"pid":7,"title":"a","active":true}]`); err != nil || len(l) != 1 || l[0].Handle != 1 || !l[0].Active {
		t.Fatalf("mac windows: %+v %v", l, err)
	}
	for _, bad := range []string{"", " ", "-a Terminal"} {
		if _, err := openable(bad); err == nil {
			t.Fatalf("%q would have been opened", bad)
		}
	}
}
