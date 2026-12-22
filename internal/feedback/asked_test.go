package feedback

import (
	"context"
	"testing"

	"github.com/atakang7/axon/v2/internal/control"
)

// A yes is about the question the user was told, and about nothing else.
func TestAYesIsAboutWhatWasAsked(t *testing.T) {
	r := New(nil)
	is := func(n News, want string) {
		t.Helper()
		c, err := r.Subject(context.Background(), Words{Text: "yes", Asked: n.Line})
		if c.ID != want || (err == nil) != (want != "") {
			t.Errorf("%q is about %q (%v), want %q", n.Line, c.ID, err, want)
		}
	}
	ask := r.Tell(control.WorkCard{ID: "card-1", Headline: "The shop was cut off", Question: "Shall I go on?"})
	is(ask, "") // not told yet
	r.Claim(ask.ID)
	done := r.Tell(control.WorkCard{ID: "card-2", Headline: "The blog is ready"})
	r.Claim(done.ID)
	is(ask, "card-1")
	is(done, "") // it asked nothing
	is(News{Line: "Shall I order it?"}, "")
}
