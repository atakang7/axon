package phone

import (
	"context"
	"errors"
	"testing"

	"github.com/atakang7/axon/v2/internal/feedback"
	"github.com/atakang7/axon/v2/internal/stream"
)

// away is a worker's machine that is off: what is said waits for it.
type away struct{ *fakeFeedback }

func (a away) Say(ctx context.Context, w feedback.Words) (feedback.Receipt, error) {
	_, _ = a.fakeFeedback.Say(ctx, w)
	return feedback.Receipt{Line: "I'll pass it on.", Tell: true}, nil
}

func thumbs(t *testing.T) (*place, *fakeFeedback, *Phone) {
	fast(t)
	g, f := newPlace(), &fakeFeedback{news: make(chan feedback.News), said: make(chan feedback.Words, 9)}
	p := &Phone{Feedback: f, Known: stream.New(), Name: "pc", Kinds: g.kinds(), Away: func() bool { return true }}
	if err := Connect(t.Context(), g.kinds()[1], "T", p.Known, func(string) {}); err != nil {
		t.Fatal(err)
	}
	g.want(t, "This is Axon")
	p.remember("r1", result{Card: "card-1", Machine: "lab"})
	return g, f, p
}

func TestAThumbDownIsAskedAboutAlsoWhenTheNetworkBlinks(t *testing.T) {
	g, _, p := thumbs(t)
	start(t, p)
	g.mu.Lock()
	g.fail["Say"] = errors.New("no network")
	g.mu.Unlock()
	g.ups <- Event{Mark: 9, ID: "r1", Feel: -1}
	g.want(t, "Say What should change? >r1")
}

func TestAThumbUpOutlivesTheAxonThatSawIt(t *testing.T) {
	g, f, p := thumbs(t)
	ctx, off := context.WithCancel(t.Context())
	p.Feedback = &cutOff{fakeFeedback: f, off: off}
	done := make(chan struct{})
	go func() { p.Run(ctx); close(done) }()
	g.ups <- Event{Mark: 9, ID: "r1", Feel: 1}
	<-done
	first := <-f.said

	start(t, &Phone{Feedback: f, Known: p.Known, Name: "pc", Kinds: p.Kinds})
	if first.Key == "" {
		t.Fatal("no key")
	}
	f.want(t, first)
}

func TestAThumbUpThatHasToWaitSaysSo(t *testing.T) {
	g, f, p := thumbs(t)
	p.Feedback = away{f}
	start(t, p)
	g.ups <- Event{Mark: 9, ID: "r1", Feel: 1}
	g.want(t, "Say I'll pass it on. >r1")
}
