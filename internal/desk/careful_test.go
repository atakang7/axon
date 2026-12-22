package desk

import (
	"context"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/atakang7/axon/v2/internal/tool"
)

func TestOnlyTheWindowMeantIsClosed(t *testing.T) {
	list := []WindowInfo{{Handle: 1, Title: "notes - draft"}, {Handle: 2, Title: "Notes"}, {Handle: 3, Title: "Mail"}, {Handle: 4, Title: "Chat"}, {Handle: 5, Title: "Chat"}}
	for q, want := range map[string]uintptr{"notes": 2, "draft": 1, "mai": 3} {
		if w, err := windowToClose(list, q); err != nil || uintptr(w.Handle) != want {
			t.Errorf("%q would close %+v %v", q, w, err)
		}
	}
	for _, q := range []string{"note", "chat", "", "nothing"} {
		if w, err := windowToClose(list, q); err == nil {
			t.Errorf("%q would close %+v", q, w)
		}
	}
	if w, err := findWindow(list, "notes"); err != nil || w.Handle != 2 {
		t.Errorf("focus prefers the exact title, got %+v %v", w, err)
	}
}

// opener counts what the system's own browser was asked to open.
type opener struct {
	DesktopController
	opened int
}

func (o *opener) OpenTarget(string) error { o.opened++; return nil }

func TestAPageIsNotOpenedTwice(t *testing.T) {
	for reply, want := range map[string]int{
		`{"ok":false,"error":"Extension command 'new_page' timed out after 10000ms"}`:       0,
		`{"ok":false,"error":"Axon Browser Bridge Chrome extension is not connected yet."}`: 1,
	} {
		o := &opener{}
		b := &BrowserBridge{HubURL: "http://hub", Desktop: o, HTTP: &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(reply))}, nil
		})}}
		_, err := b.OpenURL(context.Background(), "example.com")
		if o.opened != want || (err == nil) != (want == 1) {
			t.Errorf("%s: opened again %d times, %v", reply, o.opened, err)
		}
	}
	o := &opener{}
	b := &BrowserBridge{HubURL: "http://hub", Desktop: o, HTTP: &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		return nil, context.DeadlineExceeded
	})}}
	if _, err := b.OpenURL(context.Background(), "example.com"); err == nil || o.opened != 0 {
		t.Errorf("a silent hub: opened again %d times, %v", o.opened, err)
	}
}

// untouched fails the test when the volume is changed.
type untouched struct {
	AudioController
	t *testing.T
}

func (u untouched) SetVolume(v int) error { u.t.Errorf("volume set to %d", v); return nil }

func TestAnUnclearSoundOrderChangesNothing(t *testing.T) {
	ts := &Toolset{Audio: untouched{t: t}}
	for _, args := range []string{`{"action":"set_volume"}`, `{"action":"louder"}`, `{}`} {
		if out, _ := ts.Execute(context.Background(), "pc_audio", args); !strings.Contains(out, "error") {
			t.Errorf("%s answered %s", args, out)
		}
	}
}

// "Send me my screen" exists only where the user is on the phone.
func TestSendingToThePhone(t *testing.T) {
	has := func(ts *Toolset) bool {
		return slices.ContainsFunc(ts.Definitions(), func(d tool.Def) bool { return d.Name == "send_to_phone" })
	}
	sent := ""
	here, away := &Toolset{}, &Toolset{Send: func(_ context.Context, p string) error { sent = p; return nil }}
	if has(here) || !has(away) || has(here) {
		t.Error("offered in the wrong place")
	}
	if out, _ := here.Execute(context.Background(), "send_to_phone", `{"path":"/x"}`); !strings.Contains(out, "error") {
		t.Error(out)
	}
	if out, _ := away.Execute(context.Background(), "send_to_phone", `{"path":"/x/plan.pdf"}`); sent != "/x/plan.pdf" || !strings.Contains(out, `"sent":true`) {
		t.Errorf("sent %q: %s", sent, out)
	}
	if out, _ := away.Execute(context.Background(), "send_to_phone", `{"path":"screen"}`); !strings.Contains(out, "no screen") {
		t.Error(out)
	}
}
