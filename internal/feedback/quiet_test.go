package feedback

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/atakang7/axon/v2/internal/control"
)

// What came while the user wanted quiet is told once they no longer do, also by
// a voice that starts meanwhile. What they asked for comes at once, and what
// they answered or heard already does not come.
func TestQuietPutsNewsOffAndLosesNone(t *testing.T) {
	for name, again := range map[string]bool{"the same listener": false, "one that starts later": true} {
		t.Run(name, func(t *testing.T) {
			card := func(id, line string) control.WorkCard {
				return control.WorkCard{ID: id, Machine: "pc", Headline: line, Status: control.CardOpen}
			}
			done := card("2", "The blog is done")
			done.Status = control.CardResolved
			r := New(&fakeWork{cards: []control.WorkCard{card("1", "The shop is done"), done, card("3", "The app is done")}})
			var quiet atomic.Bool
			quiet.Store(true)
			r.Quiet = quiet.Load

			got := make(chan News, 20)
			listen := func(after int64) (stop func()) {
				ctx, cancel := context.WithCancel(context.Background())
				over := make(chan struct{})
				go func() {
					_ = r.Listen(ctx, after, func(n News) error { got <- n; return nil })
					close(over)
				}()
				for r.Listeners() == 0 {
					time.Sleep(time.Millisecond)
				}
				return func() { cancel(); <-over }
			}
			next := func() string {
				select {
				case n := <-got:
					return n.Line
				case <-time.After(10 * time.Second):
					return "nothing"
				}
			}
			stop := listen(0)
			shop := r.Tell(card("1", "The shop is done"))
			r.Tell(card("2", "The blog is done"))
			app := r.Tell(card("3", "The app is done"))
			r.Remind("Tea.", time.Now(), nil, nil)
			if line := next(); line != "Tea." {
				t.Fatalf("during the quiet: %q", line)
			}
			r.Claim(r.Latest())
			if again {
				stop()
				stop = listen(r.Latest())
			}
			r.Claim(app.ID)
			quiet.Store(false)
			if line := next(); line != "The shop is done." {
				t.Fatalf("after the quiet: %q", line)
			}
			r.Tell(card("4", "The end"))
			if line := next(); line != "The end." {
				t.Errorf("then: %q", line)
			}
			r.Claim(r.Latest())
			r.Claim(shop.ID)
			stop()
			stop = listen(r.Latest())
			time.Sleep(20 * time.Millisecond)
			stop()
			if len(got) > 0 {
				t.Errorf("%d more", len(got))
			}
		})
	}
}
