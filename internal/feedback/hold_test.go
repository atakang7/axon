package feedback

import (
	"net/http/httptest"
	"testing"
	"time"

	"github.com/atakang7/axon/v2/internal/control"
)

// Another process that dies while it tells the user something does not take the
// news with it.
func TestHeldNewsComesBackWhenItsTellerIsGone(t *testing.T) {
	r := New(nil)
	srv := httptest.NewServer(r)
	defer srv.Close()
	c := Client{BaseURL: srv.URL}

	heard := r.Tell(control.WorkCard{ID: "1", Headline: "The blog has tags"})
	if !c.Hold(t.Context(), heard.ID) || c.Hold(t.Context(), heard.ID) || c.Claim(t.Context(), heard.ID) {
		t.Fatal("news must be told exactly once")
	}
	c.Told(heard.ID, true)
	c.Told(heard.ID, false) // too late to change that
	r.mu.Lock()
	still := len(r.held)
	r.holdMost = 40 * time.Millisecond // for the next one
	r.mu.Unlock()
	if still != 0 || r.Latest() != heard.ID {
		t.Fatal("it is told twice")
	}

	lost := r.Tell(control.WorkCard{ID: "2", Headline: "The cart is blue"})
	if !c.Hold(t.Context(), lost.ID) {
		t.Fatal("not free")
	}
	for end := time.Now().Add(2 * time.Second); r.Latest() == lost.ID; time.Sleep(time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("it is lost with the one that was telling it")
		}
	}
	if !c.Claim(t.Context(), r.Latest()) {
		t.Error("nobody else can tell it")
	}
}
