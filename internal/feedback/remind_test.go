package feedback

import (
	"context"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/atakang7/axon/v2/internal/control"
)

func TestAReminderWaitsForAListenerAndIsNotWhatItMeans(t *testing.T) {
	r := New(nil)
	r.Claim(r.Tell(control.WorkCard{ID: "shop", Headline: "The shop is ready"}).ID)
	told := 0
	n := r.Remind("Time's up: tea.", time.Now().Add(-time.Hour), func() { told++ }, nil)
	later := r.Tell(control.WorkCard{ID: "blog", Headline: "The blog is ready"})

	// The voice starts only now: it hears what nobody was there to tell.
	srv := httptest.NewServer(r)
	defer srv.Close()
	ctx, cancel := context.WithCancel(context.Background())
	got, ended := make(chan News, 4), make(chan struct{})
	defer func() { cancel(); <-ended }()
	c := Client{BaseURL: srv.URL}
	go func() { c.Listen(ctx, func(n News) { got <- n }); close(ended) }()
	next := func() News {
		t.Helper()
		select {
		case n := <-got:
			return n
		case <-time.After(5 * time.Second):
			t.Fatal("nothing came")
			return News{}
		}
	}
	if g := next(); g.ID != n.ID || !g.Asked {
		t.Fatalf("got %+v", g)
	}
	if !c.Claim(ctx, n.ID) || c.Claim(ctx, n.ID) || told != 1 {
		t.Fatalf("told %d times", told)
	}
	if it, _ := r.it(); it.ID != "shop" {
		t.Fatalf("it now means %q", it.ID)
	}
	if g := next(); g.ID != later.ID {
		t.Fatalf("got %+v", g)
	}
	fresh := r.Tell(control.WorkCard{ID: "docs", Headline: "The docs are ready"})
	if g := next(); g.ID != fresh.ID || g.ID <= later.ID {
		t.Fatalf("an old result came again: %+v", g)
	}
}

// A reminder taken back before anybody heard it stays silent.
func TestAReminderTakenBackIsNotTold(t *testing.T) {
	wanted := true
	r := New(&fakeWork{})
	n := r.Remind("Time's up: pay the rent.", time.Now(), func() { t.Error("told") }, func() bool { return wanted })
	wanted = false
	if r.Hold(n.ID) || r.Claim(n.ID) {
		t.Error("it was given to somebody")
	}
}
