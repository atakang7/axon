package voice

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/atakang7/axon/v2/acp/home"
)

type fakeDesk struct {
	here   atomic.Bool
	mu     sync.Mutex
	opened []string
}

func (d *fakeDesk) Present() bool { return d.here.Load() }
func (d *fakeDesk) Open(u string) { d.mu.Lock(); d.opened = append(d.opened, u); d.mu.Unlock() }

func TestVoiceTellsNewsOnlyToSomeoneWhoIsThere(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	presenceEvery = 5 * time.Millisecond
	w, c := newWorld(t)
	plane := &workingPlane{events: make(chan home.FleetEvent, 1)}
	d := &fakeDesk{}
	j := newHub("", Launcher{})
	j.ctl = c
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { j.tellNews(ctx, plane, d); close(done) }()
	defer func() { cancel(); close(plane.events); <-done }()

	plane.events <- home.FleetEvent{Kind: home.EventTimerDone, Summary: "Time's up: pasta."}
	time.Sleep(30 * time.Millisecond)
	if w.ttsCalls.Load() != 0 {
		t.Fatal("spoke to an empty room")
	}
	d.here.Store(true)
	eventually(t, func() bool { return w.ttsCalls.Load() == 1 })
}

func eventually(t *testing.T, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(2 * time.Second); !ok(); time.Sleep(2 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("did not happen within 2 s")
		}
	}
}
