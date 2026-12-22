package main

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/atakang7/axon/v2/internal/control"
	"github.com/atakang7/axon/v2/internal/feedback"
)

type noWork struct{ feedback.Work }

type routerSource struct{ *feedback.Router }

func (s routerSource) Listen(ctx context.Context, each func(feedback.News)) {
	_ = s.Router.Listen(ctx, 0, func(n feedback.News) error { each(n); return nil })
}
func (s routerSource) Claim(_ context.Context, id int64) bool { return s.Router.Claim(id) }

type fakeDesk struct {
	here   atomic.Bool
	mu     sync.Mutex
	opened []string
}

func (d *fakeDesk) Present() bool { return d.here.Load() }
func (d *fakeDesk) Open(u string) { d.mu.Lock(); d.opened = append(d.opened, u); d.mu.Unlock() }

func TestVoiceTellsNewsOnceAndOnlyToSomeoneWhoIsThere(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	presenceEvery = 5 * time.Millisecond
	w, c := newWorld(t)
	r := feedback.New(noWork{})
	d := &fakeDesk{}
	j := &voiceHub{ctl: c}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { j.tellNews(ctx, routerSource{r}, d); close(done) }()
	defer func() { cancel(); <-done }()

	page := control.WorkCard{ID: "card-1", Headline: "The cart is blue", LiveURL: "http://localhost:4000"}
	r.Tell(page)
	time.Sleep(30 * time.Millisecond)
	if w.ttsCalls.Load() != 0 {
		t.Fatal("spoke to an empty room")
	}
	d.here.Store(true)
	eventually(t, func() bool { return w.ttsCalls.Load() == 1 })

	// Another plugin was faster: silence.
	d.here.Store(false)
	time.Sleep(10 * time.Millisecond)
	n := r.Tell(control.WorkCard{ID: "card-2", Headline: "The blog has tags"})
	r.Claim(n.ID)
	page.Headline = "The cart is darker"
	r.Tell(page)
	d.here.Store(true)
	eventually(t, func() bool { return w.ttsCalls.Load() == 2 })
	time.Sleep(30 * time.Millisecond)
	d.mu.Lock()
	defer d.mu.Unlock()
	if w.ttsCalls.Load() != 2 || len(d.opened) != 1 {
		t.Fatalf("spoke %d times and opened %v, want 2 and the page once", w.ttsCalls.Load(), d.opened)
	}
}

// A computer without a speaker leaves the news to the phone, and says what
// nobody took once there is a speaker.
func TestNewsIsNotTakenWithoutASpeaker(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	every := speakerEvery
	speakerEvery = 5 * time.Millisecond
	w, c := newWorld(t)
	open := c.p.newPlayer
	var deaf atomic.Bool
	var asked atomic.Int32
	deaf.Store(true)
	c.p.newPlayer = func(rate int) (voicePlayer, error) {
		if deaf.Load() {
			asked.Add(1)
			return nil, errors.New("no speaker")
		}
		return open(rate)
	}
	r := feedback.New(noWork{})
	d := &fakeDesk{}
	d.here.Store(true)
	j := &voiceHub{ctl: c}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { j.tellNews(ctx, routerSource{r}, d); close(done) }()
	defer func() { cancel(); <-done; speakerEvery = every }()

	n := r.Tell(control.WorkCard{ID: "card-1", Headline: "The blog has tags"})
	eventually(t, func() bool { return asked.Load() > 1 })
	if !r.Claim(n.ID) {
		t.Fatal("taken from the phone by a computer that cannot say it")
	}
	n = r.Tell(control.WorkCard{ID: "card-2", Headline: "The cart is blue"})
	deaf.Store(false)
	eventually(t, func() bool { return w.ttsCalls.Load() == 1 })
	if r.Claim(n.ID) {
		t.Fatal("it is told twice")
	}
}

func eventually(t *testing.T, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(2 * time.Second); !ok(); time.Sleep(2 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("did not happen within 2 s")
		}
	}
}
