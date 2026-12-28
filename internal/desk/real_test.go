package desk

import (
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// TestRealDesktop drives the machine it runs on: it changes the volume and the
// clipboard (and puts them back). CI runs it on a Mac and on Linux with a
// virtual screen and speaker.
func TestRealDesktop(t *testing.T) {
	if os.Getenv("AXON_REAL_DESKTOP") == "" {
		t.Skip("set AXON_REAL_DESKTOP=1 to drive this machine's desktop")
	}
	d, a := NewPlatformDesktop(), NewPlatformAudio()

	t.Run("volume", func(t *testing.T) {
		was, err := a.Status()
		if err != nil {
			if os.Getenv("AXON_NO_SPEAKER") != "" {
				t.Skipf("no speaker here: %v", err)
			}
			t.Fatal(err)
		}
		defer func() { _ = a.SetVolume(was.VolumePercent); _ = a.SetMuted(was.Muted) }()
		if err := a.SetVolume(40); err != nil {
			t.Fatal(err)
		}
		if err := a.SetMuted(true); err != nil {
			t.Fatal(err)
		}
		if st, err := a.Status(); err != nil || st.VolumePercent < 38 || st.VolumePercent > 42 || !st.Muted {
			t.Fatalf("asked for 40%% and muted, got %+v %v", st, err)
		}
	})

	t.Run("clipboard", func(t *testing.T) {
		was, _ := d.GetClipboard()
		defer func() { _ = d.SetClipboard(was) }()
		const text = "merhaba dünya ✓\nsecond line"
		if err := d.SetClipboard(text); err != nil {
			t.Fatal(err)
		}
		if got, err := d.GetClipboard(); err != nil || got != text {
			t.Fatalf("clipboard gave back %q, %v", got, err)
		}
	})

	t.Run("screen", func(t *testing.T) {
		path, err := d.CaptureScreenPNG(filepath.Join(t.TempDir(), "s.png"))
		if err != nil {
			t.Fatal(err)
		}
		f, err := os.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if c, err := png.DecodeConfig(f); err != nil || c.Width < 300 {
			t.Fatalf("not a picture of the screen: %+v %v", c, err)
		}
	})

	t.Run("idle", func(t *testing.T) {
		if idle, err := d.IdleFor(); err != nil || idle < 0 || idle > 30*24*time.Hour {
			t.Fatalf("idle: %v %v", idle, err)
		}
	})

	t.Run("windows", func(t *testing.T) {
		title := os.Getenv("AXON_TEST_WINDOW") // a window CI opened
		if title == "" {
			if _, err := d.ListWindows(); err != nil {
				t.Fatal(err)
			}
			return
		}
		// A busy machine takes a while to open it.
		for end := time.Now().Add(20 * time.Second); time.Now().Before(end); time.Sleep(100 * time.Millisecond) {
			list, err := d.ListWindows()
			if err != nil {
				t.Fatal(err)
			}
			if _, err := findWindow(list, title); err == nil {
				break
			}
		}
		if w, err := d.FocusWindow(title); err != nil || !w.Active {
			t.Fatalf("focus: %+v %v", w, err)
		}
		if _, err := d.CloseWindow(title); err != nil {
			t.Fatal(err)
		}
		for end := time.Now().Add(5 * time.Second); ; time.Sleep(100 * time.Millisecond) {
			list, err := d.ListWindows()
			if err != nil {
				t.Fatal(err)
			}
			if _, err := findWindow(list, title); err != nil {
				return
			}
			if time.Now().After(end) {
				t.Fatalf("%q is still open: %+v", title, list)
			}
		}
	})
}
