package feedback

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/atakang7/axon/v2/internal/control"
)

// What was to be done every day is tried at its time by the background part
// itself. When it cannot start, the user hears why, and it stays for tomorrow.
func TestWorkStartsByItselfAtItsTime(t *testing.T) {
	tried := make(chan string, 9)
	m := control.NewManager("pc", func(_ context.Context, s control.SpawnSpec, _ string) (control.WorkerHandle, error) {
		tried <- s.InitialPrompt
		return nil, errors.New("the folder is gone")
	})
	if err := m.KeepLater(filepath.Join(t.TempDir(), "later.json")); err != nil {
		t.Fatal(err)
	}
	mesh := Mesh{Manager: m}
	r := New(mesh)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	done := make(chan struct{})
	go func() { mesh.Follow(ctx, r); close(done) }()
	defer func() { cancel(); <-done }()

	st, err := m.Spawn(ctx, control.SpawnSpec{Kind: control.KindLater, Name: "the news", Seconds: 1, Every: "day",
		InitialPrompt: "sum up the news", Runner: "claude", Cwd: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	begin, heard := time.Now(), ""
	_ = r.Listen(ctx, 0, func(n News) error { heard = n.Line; cancel(); return nil })
	if !strings.Contains(heard, "the news couldn't start") || !strings.Contains(heard, "sum up the news") || !strings.Contains(heard, "(the folder is gone)") || !strings.Contains(heard, "It tries again ") {
		t.Errorf("heard %q", heard)
	}
	if late := time.Since(begin); late > 3*time.Second {
		t.Errorf("started after %v", late)
	}
	if len(tried) != 1 {
		t.Errorf("tried %d times", len(tried))
	}
	left, _ := m.List(context.Background())
	if len(left) != 1 || !left[0].FiresAt.After(st.FiresAt.Add(20*time.Hour)) {
		t.Errorf("for tomorrow: %+v", left)
	}
}

// Whoever hears that work couldn't start also hears whether they have to do
// anything about it.
func TestWhatHappensNextIsSaid(t *testing.T) {
	for then, w := range map[string]control.NotTaken{
		"It starts by itself once the project is there.":  {Waits: true, Err: fmt.Errorf("no disk%w", control.ErrNoFolder)},
		"I keep trying, it starts by itself once it can.": {Waits: true},
		"It tries again ":                {Waits: true, Next: time.Now().Add(time.Hour)},
		"Say it again as something new.": {},
	} {
		w.Machine, w.Name, w.Prompt = "lab", "my shop", "fix the cart"
		if w.Err == nil {
			w.Err = errors.New("no disk")
		}
		work, _ := shopAndBlog(t)
		r, heard := New(work), ""
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		r.notStarted("lab is back", w)
		_ = r.Listen(ctx, 0, func(n News) error { heard = n.Line; cancel(); return nil })
		cancel()
		if !strings.Contains(heard, `"fix the cart". `+then) || !strings.Contains(heard, "my shop couldn't start (no disk") {
			t.Errorf("want %q, heard %q", then, heard)
		}
	}
}
