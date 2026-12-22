package desk

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"
)

// stubborn is a desktop where nothing has to happen when it is asked for.
type stubborn struct {
	DesktopController
	works   bool
	windows []WindowInfo
	clip    string
}

func (d *stubborn) ListWindows() ([]WindowInfo, error) {
	return append([]WindowInfo(nil), d.windows...), nil
}
func (d *stubborn) CloseWindow(string) (WindowInfo, error) {
	w := d.windows[0]
	if d.works {
		d.windows = d.windows[1:]
	}
	return w, nil
}
func (d *stubborn) OpenTarget(s string) error {
	if d.works {
		d.windows = append(d.windows, WindowInfo{Handle: 9, Title: "Now open: " + s})
	}
	return nil
}
func (d *stubborn) GetClipboard() (string, error) { return d.clip, nil }
func (d *stubborn) SetClipboard(s string) error {
	if d.works {
		d.clip = strings.ReplaceAll(s, "\n", "\r\n") + "\r\n" // as Windows gives it back
	}
	return nil
}

type stubbornSound struct {
	AudioController
	works bool
	vol   int
}

func (a *stubbornSound) Status() (AudioStatus, error) { return AudioStatus{VolumePercent: a.vol}, nil }
func (a *stubbornSound) SetVolume(v int) error {
	if a.works {
		a.vol = min(v, 100)
	}
	return nil
}

func TestNothingIsSaidToHaveHappenedThatDidNot(t *testing.T) {
	a, b, c := closesFor, opensFor, lookAgain
	closesFor, opensFor, lookAgain = 20*time.Millisecond, 20*time.Millisecond, time.Millisecond
	defer func() { closesFor, opensFor, lookAgain = a, b, c }()
	for _, works := range []bool{true, false} {
		ts := &Toolset{Desktop: &stubborn{works: works, windows: []WindowInfo{{Handle: 1, Title: "Letter"}, {Handle: 2, Title: "Mail"}}}, Audio: &stubbornSound{works: works, vol: 50}}
		for _, x := range []struct{ tool, args, yes, no string }{
			{"pc_apps", `{"action":"close_window","target":"letter"}`, `"closed":true`, `"closed":false`},
			{"pc_apps", `{"action":"open","target":"notes"}`, `"window":"Now open: notes"`, `"seen":false`},
			{"pc_apps", `{"action":"set_clipboard","target":"a\nb"}`, `"ok":true`, "error"},
			{"pc_audio", `{"action":"set_volume","volume_percent":130}`, `"volume_percent":100`, "still 50%"},
		} {
			want := x.no
			if works {
				want = x.yes
			}
			if out, _ := ts.Execute(context.Background(), x.tool, x.args); !strings.Contains(out, want) {
				t.Error(fmt.Sprintf("works=%v %s", works, x.args), out)
			}
		}
	}
	// A browser that is open already gets a new tab, not a new window.
	d := &stubborn{windows: []WindowInfo{{Handle: 1, Title: "Mail"}}}
	before, _ := d.ListWindows()
	d.windows[0].Title = "News"
	if w, ok := (&Toolset{Desktop: d}).newInFront(context.Background(), before, nil); !ok || w.Title != "News" {
		t.Error("a new tab was not seen")
	}
}

func TestWhatIsInFrontOfTheUser(t *testing.T) {
	for title, want := range map[string]string{
		"style.css - shop - Visual Studio Code": "style.css - shop - Visual Studio Code",
		"My bank - Google Chrome (Incognito)":   "",
	} {
		d := &stubborn{windows: []WindowInfo{{Title: "behind"}, {Title: title, Active: true}}}
		if got := InFront(d); got != want {
			t.Errorf("%q: got %q", title, got)
		}
	}
	if got := InFront(&stubborn{windows: []WindowInfo{{Title: "behind"}}}); got != "" {
		t.Errorf("nothing is in front, got %q", got)
	}
}
