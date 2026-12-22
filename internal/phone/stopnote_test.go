package phone

import (
	"context"
	"sync/atomic"
	"testing"

	"github.com/atakang7/axon/v2/internal/feedback"
	"github.com/atakang7/axon/v2/internal/stream"
)

func TestASpokenStopCountsAtOnce(t *testing.T) {
	fast(t)
	g, f := newPlace(), &fakeFeedback{news: make(chan feedback.News), said: make(chan feedback.Words, 9)}
	known := stream.New()
	if err := known.Say(chatKey, pairing); err != nil {
		t.Fatal(err)
	}
	var heard atomic.Int32
	asked, says := make(chan string, 9), make(chan string, 9)
	go func() { says <- "and the footer"; says <- "Stop."; says <- "hello" }()
	start(t, &Phone{Feedback: f, Kinds: g.kinds(), Known: known, Away: func() bool { return true },
		Hear: func(context.Context, []byte) (string, error) { heard.Add(1); return <-says, nil },
		Ask: func(ctx context.Context, s string) (string, error) {
			if asked <- s; s == "a long job" {
				<-ctx.Done() // until the user stops it
				return "", ctx.Err()
			}
			return "You said " + s, nil
		}})

	g.ups <- Event{Mark: 1, ID: "5", Text: "a long job"}
	<-asked
	g.want(t, "Typing")
	g.ups <- Event{Mark: 2, ID: "6", Voice: "v2"}
	g.want(t, "Fetch v2")
	g.ups <- Event{Mark: 3, ID: "7", Voice: "v3"}
	g.want(t, "Fetch v3")
	g.want(t, "Say Stopped.")

	g.ups <- Event{Mark: 4, ID: "8", Voice: "v4"}
	g.want(t, "Fetch v4")
	if s := <-asked; s != "hello" {
		t.Errorf("after the stop it is asked %q", s)
	}
	if n := heard.Load(); n != 3 {
		t.Errorf("3 notes were listened to %d times", n)
	}
}
