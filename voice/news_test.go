package voice

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/atakang7/axon/v2/daemon/control"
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
	mgr := control.NewManager("local", nil)
	d := &fakeDesk{}
	j := &voiceHub{ctl: c}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { j.tellNews(ctx, mgr, d); close(done) }()
	defer func() { cancel(); <-done }()

	// Give tellNews a moment to subscribe before announcing.
	time.Sleep(20 * time.Millisecond)

	mgr.Announce("Time's up: pasta.")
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
