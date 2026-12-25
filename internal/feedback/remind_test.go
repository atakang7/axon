package feedback

import (
	"context"
	"errors"
	"fmt"
	"net/http/httptest"
	"slices"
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

// However much finished while the user was away, a question, an answer and a
// reminder that came before it still reach them.
func TestManyResultsDoNotPushOutWhatWaitsForTheUser(t *testing.T) {
	r := New(&fakeWork{})
	reminded, wanted := false, true
	told := r.Tell(control.WorkCard{ID: "told", Headline: "Which font", Question: "Serif?"})
	r.Claim(told.ID)
	r.Remind("Time's up: tea.", time.Now(), nil, func() bool { return wanted })
	want := []int64{
		r.Tell(control.WorkCard{ID: "asks", Headline: "Which logo", Question: "The old one?"}).ID,
		r.Tell(control.WorkCard{ID: "looked", Headline: "Looked", Summary: "12 pages", Look: true}).ID,
		r.Remind("Time's up: pay the rent.", time.Now(), func() { reminded = true }, nil).ID,
	}
	wanted = false
	for i := range 3 * keepNews {
		r.Tell(control.WorkCard{ID: fmt.Sprint("done-", i), Headline: "Done"})
	}
	var got []int64
	stop := errors.New("all heard")
	err := r.Listen(t.Context(), 0, func(n News) error {
		if got = append(got, n.ID); !r.Claim(n.ID) {
			t.Errorf("%q could not be told", n.Line)
		}
		if n.ID == r.Latest() {
			return stop
		}
		return nil
	})
	if err != stop || len(got) != len(want)+keepNews || !slices.Equal(got[:len(want)], want) || !reminded {
		t.Errorf("heard %d, first %v, want %v and the last %d; reminded: %v", len(got), got[:min(3, len(got))], want, keepNews, reminded)
	}
	if n := len(r.claimed); n > keepNews+len(want)+1 {
		t.Errorf("%d are remembered as told", n)
	}
}
