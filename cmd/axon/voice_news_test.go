package main

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/atakang7/axon/v2/internal/control"
	"github.com/atakang7/axon/v2/internal/feedback"
	"github.com/atakang7/axon/v2/internal/timers"
)

type noWork struct{ feedback.Work }

type routerSource struct{ *feedback.Router }

func (s routerSource) Listen(ctx context.Context, each func(feedback.News)) {
	_ = s.Router.Listen(ctx, 0, func(n feedback.News) error { each(n); return nil })
}
func (s routerSource) Hold(_ context.Context, id int64) bool { return s.Router.Hold(id) }
func (s routerSource) Told(id int64, reached bool)           { s.Router.Let(id, reached) }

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
	t.Run("none", func(t *testing.T) { newsWaitsForASpeaker(t, false) })
	t.Run("muted", func(t *testing.T) { newsWaitsForASpeaker(t, true) })
}

func newsWaitsForASpeaker(t *testing.T, muted bool) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	every := speakerEvery
	speakerEvery = 5 * time.Millisecond
	w, c := newWorld(t)
	open := c.p.newPlayer
	var deaf atomic.Bool
	var asked atomic.Int32
	deaf.Store(true)
	c.p.newPlayer = func(rate int) (voicePlayer, error) {
		if deaf.Load() && !muted {
			asked.Add(1)
			return nil, errors.New("no speaker")
		}
		return open(rate)
	}
	c.p.muted = func() bool {
		if muted && deaf.Load() {
			asked.Add(1)
			return true
		}
		return false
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

// A result counts as told once it was heard. Otherwise it is news again, for
// whoever can reach the user next.
func TestNewsIsToldOnceItWasHeard(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	for name, x := range map[string]struct {
		silent bool // the first sound never comes
		after  time.Duration
		then   int // what the user or the computer does meanwhile
		again  bool
	}{
		"to the end":                      {then: -1},
		"stopped by the user":             {then: evStop},
		"paused by the user":              {then: evPlayPause},
		"answered by the user":            {after: glimpse, then: evKeyDown},
		"talked over as it began":         {then: evKeyDown, again: true},
		"the voice ends":                  {then: evQuit, again: true},
		"talked over before it was heard": {silent: true, then: evKeyDown, again: true},
	} {
		t.Run(name, func(t *testing.T) {
			w, c := newWorld(t)
			if x.then >= 0 {
				w.playFor = time.Hour
			}
			started := make(chan struct{}, 9)
			tts := c.p.tts
			c.p.tts = func(ctx context.Context, text string, out func([]byte)) error {
				started <- struct{}{}
				if x.silent {
					<-ctx.Done()
					return ctx.Err()
				}
				return tts(ctx, text, out)
			}
			r := feedback.New(noWork{})
			first := r.Tell(control.WorkCard{ID: "card-1", Headline: "The blog has tags"})
			d := &fakeDesk{}
			d.here.Store(true)
			ctx, cancel := context.WithCancel(context.Background())
			done := make(chan struct{})
			go func() { (&voiceHub{ctl: c}).tellNews(ctx, onlyOne{routerSource{r}}, d); close(done) }()
			defer func() { cancel(); <-done }()

			<-started
			if x.then >= 0 {
				if !x.silent {
					waitState(t, c, vPlaying)
				}
				time.Sleep(x.after)
				c.post(vevent{kind: x.then})
			} else {
				eventually(t, func() bool { return w.ttsCalls.Load() == 1 && c.get() == vIdle })
			}
			if x.again {
				eventually(t, func() bool { return r.Latest() != first.ID && r.Claim(r.Latest()) })
				return
			}
			time.Sleep(30 * time.Millisecond)
			if r.Latest() != first.ID {
				t.Error("it is told twice")
			}
		})
	}
}

// onlyOne hears of the first news only, as if the voice was gone after it.
type onlyOne struct{ routerSource }

func (s onlyOne) Listen(ctx context.Context, each func(feedback.News)) {
	_ = s.Router.Listen(ctx, 0, func(n feedback.News) error { each(n); return errors.New("gone") })
}

// Work that finished at night is told in the morning, and a reminder says when
// it was due.
func TestTheMorningTellsWhatTheNightDid(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	night := time.Now().Add(-9 * time.Hour)
	for name, x := range map[string]struct {
		n    feedback.News
		said string
	}{
		"a result":            {feedback.News{ID: 1, Line: "The blog has tags.", At: night}, "The blog has tags."},
		"a reminder":          {feedback.News{ID: 1, Line: "Call mom.", At: night, Asked: true}, "Call mom. That was " + timers.When(night, time.Now()) + "."},
		"asked for, days ago": {feedback.News{ID: 1, Line: "Time's up: rent.", At: night.Add(-9 * 24 * time.Hour), Asked: true}, "Time's up: rent. That was " + night.Add(-9*24*time.Hour).Format("on 2 January at 15:04") + "."},
		"an old result":       {feedback.News{ID: 1, Line: "The blog has tags.", At: night.Add(-feedback.StillNews)}, ""},
	} {
		t.Run(name, func(t *testing.T) {
			_, c := newWorld(t)
			said := make(chan string, 9)
			tts := c.p.tts
			c.p.tts = func(ctx context.Context, text string, out func([]byte)) error {
				said <- text
				return tts(ctx, text, out)
			}
			d := &fakeDesk{}
			d.here.Store(true)
			(&voiceHub{ctl: c}).tellNews(t.Context(), oldNews{x.n}, d)
			select {
			case got := <-said:
				if got != x.said {
					t.Errorf("said %q", got)
				}
			case <-time.After(200 * time.Millisecond):
				if x.said != "" {
					t.Error("silent")
				}
			}
			waitFor(t, c, vIdle)
		})
	}
}

type oldNews struct{ n feedback.News }

func (o oldNews) Listen(_ context.Context, each func(feedback.News)) { each(o.n) }
func (oldNews) Hold(context.Context, int64) bool                     { return true }
func (oldNews) Told(int64, bool)                                     {}

// After a meeting the user hears how much is done and where, in one breath, and
// in full only what they have to act on or wanted to know.
func TestMuchThatFinishedIsToldInOneSentence(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	_, c := newWorld(t)
	var mu sync.Mutex
	var said []string
	tts, busy := c.p.tts, make(chan struct{})
	c.p.tts = func(ctx context.Context, text string, out func([]byte)) error {
		mu.Lock()
		said = append(said, text)
		mu.Unlock()
		<-busy // all of it has come before the first is over
		return tts(ctx, text, out)
	}
	r := feedback.New(noWork{})
	var ids []int64
	tell := func(card control.WorkCard) int64 {
		card.ID = fmt.Sprint("card-", len(ids))
		ids = append(ids, r.Tell(card).ID)
		return ids[len(ids)-1]
	}
	tell(control.WorkCard{Headline: "The blog has tags", Project: "blog"})
	tell(control.WorkCard{Headline: "The cart is blue", Project: "shop", LiveURL: "http://localhost:1"})
	tell(control.WorkCard{Headline: "Which logo", Project: "shop", Question: "The old or the new one?"})
	tell(control.WorkCard{Headline: "The cart is fast", Project: "shop", LiveURL: "http://localhost:2"})
	r.Claim(tell(control.WorkCard{Headline: "The phone told this", Project: "wiki"}))
	tell(control.WorkCard{Headline: "Looked", Summary: "The docs have 12 pages", Project: "docs", Look: true})
	tell(control.WorkCard{Headline: "The docs are shorter", Project: "docs"})
	tell(control.WorkCard{Headline: "The blog is dark", Project: "blog"})

	d := &fakeDesk{}
	d.here.Store(true)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { (&voiceHub{ctl: c}).tellNews(ctx, routerSource{r}, d); close(done) }()
	defer func() { cancel(); <-done }()
	eventually(t, func() bool { return c.queued.Load() == int32(len(ids)-1) })
	close(busy)
	heard := func() []string { mu.Lock(); defer mu.Unlock(); return slices.Clone(said) }
	eventually(t, func() bool { return len(heard()) >= 4 && c.get() == vIdle && c.queued.Load() == 0 })
	got := heard()
	if len(got) != 4 || !strings.Contains(got[0], "tags") || got[1] != "4 things are done in shop, docs and blog." ||
		!strings.Contains(got[2], "old or the new") || !strings.Contains(got[3], "12 pages") {
		t.Errorf("said %q", got)
	}
	for _, id := range ids {
		if r.Claim(id) {
			t.Errorf("%d would be told again", id)
		}
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if len(d.opened) != 0 {
		t.Errorf("pages opened in their face: %v", d.opened)
	}
}
